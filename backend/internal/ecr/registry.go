package ecr

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
)

const (
	maxBlobBytes     = 512 << 20 // 512 MB
	maxManifestBytes = 10 << 20  // 10 MB
)

type registryHandler struct {
	svc *Service
}

func (h *registryHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Docker-Distribution-Api-Version", "registry/2.0")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	entry, ok := h.authenticate(r)
	if !ok {
		w.Header().Set("WWW-Authenticate", `Basic realm="AWS Arena ECR"`)
		writeOCIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "authentication required")
		return
	}

	if r.URL.Path == "/v2" || r.URL.Path == "/v2/" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/v2/") {
		writeOCIError(w, http.StatusNotFound, "UNSUPPORTED", "unsupported registry path")
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/v2/")

	// Parse repository path (<acct>/<repoName>) + OCI operation suffix.
	var repoPath, op, ref string
	switch {
	case strings.Contains(rest, "/blobs/uploads/"):
		repoPath, ref, _ = strings.Cut(rest, "/blobs/uploads/")
		op = "upload"
	case strings.HasSuffix(rest, "/blobs/uploads"):
		repoPath = strings.TrimSuffix(rest, "/blobs/uploads")
		op = "upload"
	case strings.Contains(rest, "/blobs/"):
		repoPath, ref, _ = strings.Cut(rest, "/blobs/")
		op = "blob"
	case strings.Contains(rest, "/manifests/"):
		repoPath, ref, _ = strings.Cut(rest, "/manifests/")
		op = "manifest"
	case strings.HasSuffix(rest, "/tags/list"):
		repoPath = strings.TrimSuffix(rest, "/tags/list")
		op = "tags"
	default:
		writeOCIError(w, http.StatusNotFound, "UNSUPPORTED", "unsupported registry endpoint")
		return
	}

	repoAcct, repoName, hasAcct := strings.Cut(repoPath, "/")
	if !hasAcct || repoAcct == "" || !validateRepoName(repoName) {
		writeOCIError(w, http.StatusBadRequest, "NAME_INVALID", "repository must be <account-id>/<name>")
		return
	}

	ctx := r.Context()
	repo, exists, err := h.svc.store.FindRepoByAccountAndName(ctx, entry.SessionID, repoAcct, entry.Region, repoName)
	if err != nil {
		writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
		return
	}

	// Enforce IAM + SCP + ECR Repository Policy on every registry operation (exact action mapping).
	var actions []string
	switch op {
	case "tags":
		actions = []string{"ecr:ListImages"}
	case "manifest":
		switch r.Method {
		case http.MethodDelete:
			actions = []string{"ecr:BatchDeleteImage"}
		case http.MethodPut:
			actions = []string{"ecr:PutImage"}
		default:
			actions = []string{"ecr:BatchGetImage", "ecr:GetDownloadUrlForLayer"}
		}
	case "upload":
		switch r.Method {
		case http.MethodPost:
			actions = []string{"ecr:InitiateLayerUpload"}
		case http.MethodPatch:
			actions = []string{"ecr:UploadLayerPart"}
		case http.MethodPut:
			actions = []string{"ecr:CompleteLayerUpload"}
		case http.MethodDelete:
			actions = []string{"ecr:InitiateLayerUpload"}
		default:
			actions = []string{"ecr:InitiateLayerUpload"}
		}
	default:
		actions = []string{"ecr:GetDownloadUrlForLayer"}
	}
	resRegion := entry.Region
	if exists && repo.Region != "" {
		resRegion = repo.Region
	}
	resARN := repoARN(resRegion, repoAcct, repoName)
	if h.svc.eval != nil {
		var mgmtAcct string
		var scpLevels [][]iam.PolicyDoc
		if scpFn := h.svc.getSCPLookup(); scpFn != nil {
			var scpErr error
			mgmtAcct, scpLevels, scpErr = scpFn(ctx, entry.SessionID, entry.AccountID)
			if scpErr != nil {
				writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", "failed resolving SCP chain")
				return
			}
		}
		for _, act := range actions {
			dec := h.svc.eval.Evaluate(ctx, entry.SessionID, iam.EvalRequest{
				AccountID:           repoAcct,
				ManagementAccountID: mgmtAcct,
				PrincipalARN:        entry.PrincipalARN,
				Action:              act,
				Resource:            resARN,
				Context:             map[string]string{"aws:RequestedRegion": resRegion},
				SCPLevels:           scpLevels,
			})
			if !dec.Allowed {
				writeOCIError(w, http.StatusForbidden, "DENIED", dec.Reason)
				return
			}
		}
	}

	if !exists {
		if op == "manifest" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			if raw, mt, digest, ok := h.svc.tryPullThroughCache(ctx, entry.SessionID, repoAcct, resRegion, repoName, ref); ok {
				w.Header().Set("Content-Type", mt)
				w.Header().Set("Docker-Content-Digest", digest)
				w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
				w.WriteHeader(http.StatusOK)
				if r.Method == http.MethodGet {
					_, _ = w.Write(raw)
				}
				return
			}
		}
		writeOCIError(w, http.StatusNotFound, "NAME_UNKNOWN", "repository name not known to registry: "+repoPath)
		return
	}

	switch op {
	case "upload":
		h.handleUpload(w, r, entry.SessionID, repoAcct, repoName, repoPath, ref)
	case "blob":
		h.handleBlob(w, r, entry.SessionID, repoAcct, ref)
	case "manifest":
		h.handleManifest(w, r, entry.SessionID, repo, ref)
	case "tags":
		h.handleTagsList(w, r, entry.SessionID, repoPath, repo)
	}
}

func (h *registryHandler) authenticate(r *http.Request) (authTokenEntry, bool) {
	hdr := r.Header.Get("Authorization")
	if !strings.HasPrefix(hdr, "Basic ") {
		return authTokenEntry{}, false
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(hdr, "Basic "))
	if err != nil {
		return authTokenEntry{}, false
	}
	user, tok, ok := strings.Cut(string(raw), ":")
	if !ok || user != "AWS" || tok == "" {
		return authTokenEntry{}, false
	}
	entry, found := h.svc.lookupToken(tok)
	if !found {
		return authTokenEntry{}, false
	}
	if h.svc.activeSession != nil {
		active := h.svc.activeSession()
		if active == "" || active != entry.SessionID {
			return authTokenEntry{}, false
		}
	}
	return entry, true
}

func (s *Service) blobPath(sid, acct, digest string) string {
	return filepath.Join(s.dataDir, sid, acct, "blobs", strings.TrimPrefix(digest, "sha256:"))
}

func (s *Service) uploadPath(sid, acct, uuid string) string {
	return filepath.Join(s.dataDir, sid, acct, "uploads", uuid)
}

func (s *Service) manifestPath(sid, acct, digest string) string {
	return filepath.Join(s.dataDir, sid, acct, "manifests", strings.TrimPrefix(digest, "sha256:"))
}

func (s *Service) writeManifestFile(sid, acct, digest, mediaType string, data []byte) error {
	if !digestRe.MatchString(digest) {
		return fmt.Errorf("invalid digest: %s", digest)
	}
	p := s.manifestPath(sid, acct, digest)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		return err
	}
	return os.WriteFile(p+".mediatype", []byte(sanitizeManifestMediaType(mediaType)), 0o644)
}

func (s *Service) readManifestFile(sid, acct, digest string) ([]byte, string, error) {
	if !digestRe.MatchString(digest) {
		return nil, "", fmt.Errorf("invalid digest: %s", digest)
	}
	p := s.manifestPath(sid, acct, digest)
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, "", err
	}
	mtRaw, _ := os.ReadFile(p + ".mediatype")
	return raw, sanitizeManifestMediaType(string(mtRaw)), nil
}

func (s *Service) manifestTotalSize(sid string, raw []byte) int64 {
	total := int64(len(raw))
	var parsed struct {
		Config struct {
			Size int64 `json:"size"`
		} `json:"config"`
		Layers []struct {
			Size int64 `json:"size"`
		} `json:"layers"`
	}
	if json.Unmarshal(raw, &parsed) == nil {
		total += parsed.Config.Size
		for _, l := range parsed.Layers {
			total += l.Size
		}
	}
	return total
}

func (h *registryHandler) handleBlob(w http.ResponseWriter, r *http.Request, sid, repoAcct, digest string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "method not allowed")
		return
	}
	if !digestRe.MatchString(digest) {
		writeOCIError(w, http.StatusBadRequest, "DIGEST_INVALID", "invalid digest format")
		return
	}
	p := h.svc.blobPath(sid, repoAcct, digest)
	st, err := os.Stat(p)
	if err != nil || st.IsDir() {
		writeOCIError(w, http.StatusNotFound, "BLOB_UNKNOWN", "blob unknown to registry")
		return
	}
	w.Header().Set("Docker-Content-Digest", digest)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(st.Size(), 10))
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	f, err := os.Open(p)
	if err != nil {
		writeOCIError(w, http.StatusNotFound, "BLOB_UNKNOWN", err.Error())
		return
	}
	defer f.Close()
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}

func (h *registryHandler) handleUpload(w http.ResponseWriter, r *http.Request, sid, repoAcct, repoName, repoPath, uuid string) {
	ownerKey := sid + "|" + repoAcct + "|" + repoName
	switch r.Method {
	case http.MethodPost:
		// Monolithic upload if ?digest= is supplied.
		if digest := r.URL.Query().Get("digest"); digest != "" {
			if !digestRe.MatchString(digest) {
				writeOCIError(w, http.StatusBadRequest, "DIGEST_INVALID", "invalid digest")
				return
			}
			if err := h.saveAndVerifyBlob(sid, repoAcct, digest, r.Body); err != nil {
				writeOCIError(w, http.StatusBadRequest, "DIGEST_INVALID", err.Error())
				return
			}
			w.Header().Set("Location", "/v2/"+repoPath+"/blobs/"+digest)
			w.Header().Set("Docker-Content-Digest", digest)
			w.WriteHeader(http.StatusCreated)
			return
		}
		// Start chunked upload session bound to this repository.
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		id := hex.EncodeToString(b)
		up := h.svc.uploadPath(sid, repoAcct, id)
		if err := os.MkdirAll(filepath.Dir(up), 0o755); err != nil {
			writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
			return
		}
		if err := os.WriteFile(up, nil, 0o644); err != nil {
			writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
			return
		}
		h.svc.uploadMu.Lock()
		h.svc.uploadOwners[id] = ownerKey
		h.svc.uploadMu.Unlock()
		w.Header().Set("Location", "/v2/"+repoPath+"/blobs/uploads/"+id)
		w.Header().Set("Docker-Upload-UUID", id)
		w.Header().Set("Range", "0-0")
		w.WriteHeader(http.StatusAccepted)

	case http.MethodPatch:
		if !uploadIDRe.MatchString(uuid) {
			writeOCIError(w, http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN", "unknown upload id")
			return
		}
		h.svc.uploadMu.Lock()
		defer h.svc.uploadMu.Unlock()
		if h.svc.uploadOwners[uuid] != ownerKey {
			writeOCIError(w, http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN", "upload not found for repository")
			return
		}
		up := h.svc.uploadPath(sid, repoAcct, uuid)
		f, err := os.OpenFile(up, os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			writeOCIError(w, http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN", "upload not found")
			return
		}
		st, statErr := f.Stat()
		if statErr != nil {
			_ = f.Close()
			writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", statErr.Error())
			return
		}
		existing := st.Size()
		n, copyErr := io.Copy(f, io.LimitReader(r.Body, maxBlobBytes-existing+1))
		_ = f.Close()
		if copyErr != nil || existing+n > maxBlobBytes {
			_ = os.Remove(up)
			delete(h.svc.uploadOwners, uuid)
			writeOCIError(w, http.StatusRequestEntityTooLarge, "SIZE_INVALID", "blob exceeds 512MB limit")
			return
		}
		end := existing + n - 1
		if end < 0 {
			end = 0
		}
		w.Header().Set("Location", "/v2/"+repoPath+"/blobs/uploads/"+uuid)
		w.Header().Set("Docker-Upload-UUID", uuid)
		w.Header().Set("Range", fmt.Sprintf("0-%d", end))
		w.WriteHeader(http.StatusAccepted)

	case http.MethodPut:
		if !uploadIDRe.MatchString(uuid) {
			writeOCIError(w, http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN", "unknown upload id")
			return
		}
		digest := r.URL.Query().Get("digest")
		if !digestRe.MatchString(digest) {
			writeOCIError(w, http.StatusBadRequest, "DIGEST_INVALID", "invalid digest")
			return
		}
		h.svc.uploadMu.Lock()
		defer h.svc.uploadMu.Unlock()
		if h.svc.uploadOwners[uuid] != ownerKey {
			writeOCIError(w, http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN", "upload not found for repository")
			return
		}
		up := h.svc.uploadPath(sid, repoAcct, uuid)
		f, err := os.OpenFile(up, os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			writeOCIError(w, http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN", "upload not found")
			return
		}
		st, statErr := f.Stat()
		if statErr != nil {
			_ = f.Close()
			writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", statErr.Error())
			return
		}
		if _, err := io.Copy(f, io.LimitReader(r.Body, maxBlobBytes-st.Size()+1)); err != nil {
			_ = f.Close()
			writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
			return
		}
		_ = f.Close()
		defer func() {
			_ = os.Remove(up)
			delete(h.svc.uploadOwners, uuid)
		}()

		checkF, err := os.Open(up)
		if err != nil {
			writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
			return
		}
		hasher := sha256.New()
		sz, err := io.Copy(hasher, checkF)
		_ = checkF.Close()
		if err != nil || sz > maxBlobBytes {
			writeOCIError(w, http.StatusBadRequest, "SIZE_INVALID", "blob exceeds limit")
			return
		}
		got := "sha256:" + hex.EncodeToString(hasher.Sum(nil))
		if got != digest {
			writeOCIError(w, http.StatusBadRequest, "DIGEST_INVALID", fmt.Sprintf("expected %s, got %s", digest, got))
			return
		}
		dst := h.svc.blobPath(sid, repoAcct, digest)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
			return
		}
		if err := os.Rename(up, dst); err != nil {
			writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
			return
		}
		w.Header().Set("Location", "/v2/"+repoPath+"/blobs/"+digest)
		w.Header().Set("Docker-Content-Digest", digest)
		w.WriteHeader(http.StatusCreated)

	case http.MethodDelete:
		if !uploadIDRe.MatchString(uuid) {
			writeOCIError(w, http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN", "unknown upload id")
			return
		}
		h.svc.uploadMu.Lock()
		if h.svc.uploadOwners[uuid] == ownerKey {
			_ = os.Remove(h.svc.uploadPath(sid, repoAcct, uuid))
			delete(h.svc.uploadOwners, uuid)
		}
		h.svc.uploadMu.Unlock()
		w.WriteHeader(http.StatusNoContent)

	default:
		writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "method not allowed")
	}
}

func (h *registryHandler) saveAndVerifyBlob(sid, repoAcct, digest string, r io.Reader) error {
	dst := h.svc.blobPath(sid, repoAcct, digest)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(dst), ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	hasher := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, hasher), io.LimitReader(r, maxBlobBytes+1))
	_ = f.Close()
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	got := "sha256:" + hex.EncodeToString(hasher.Sum(nil))
	if got != digest {
		_ = os.Remove(tmp)
		return fmt.Errorf("digest mismatch: expected %s got %s", digest, got)
	}
	return os.Rename(tmp, dst)
}

func (h *registryHandler) handleManifest(w http.ResponseWriter, r *http.Request, sid string, repo Repository, ref string) {
	ctx := r.Context()
	switch r.Method {
	case http.MethodPut:
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxManifestBytes+1))
		if err != nil || len(raw) > maxManifestBytes {
			writeOCIError(w, http.StatusBadRequest, "MANIFEST_INVALID", "manifest too large or unreadable")
			return
		}
		sum := sha256.Sum256(raw)
		digest := "sha256:" + hex.EncodeToString(sum[:])
		tag := ""
		if strings.HasPrefix(ref, "sha256:") {
			if ref != digest {
				writeOCIError(w, http.StatusBadRequest, "DIGEST_INVALID", "manifest digest mismatch")
				return
			}
		} else {
			tag = ref
		}
		h.svc.tagMu.Lock()
		defer h.svc.tagMu.Unlock()
		if latest, lOk, _ := h.svc.store.GetRepo(ctx, sid, repo.AccountID, repo.Region, repo.RepositoryName); lOk {
			repo = latest
		}
		if tag != "" && repo.ImageTagMutability == "IMMUTABLE" {
			if existing, _, exists, _ := h.svc.store.LookupImageDigestByTag(ctx, sid, repo.AccountID, repo.Region, repo.RepositoryName, tag); exists && existing != digest {
				writeOCIError(w, http.StatusBadRequest, "TAG_IMMUTABLE", "repository image tag is immutable")
				return
			}
		}
		mt := sanitizeManifestMediaType(r.Header.Get("Content-Type"))
		if err := h.svc.writeManifestFile(sid, repo.AccountID, digest, mt, raw); err != nil {
			writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
			return
		}
		sz := h.svc.manifestTotalSize(sid, raw)
		now := float64(time.Now().UTC().Unix())
		if err := h.svc.store.PutImage(ctx, sid, repo.AccountID, repo.Region, repo.RepositoryName, digest, tag, mt, sz, now); err != nil {
			writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
			return
		}
		if repo.ImageScanningConfiguration.ScanOnPush {
			if _, err := h.svc.runImageScan(ctx, sid, repo.AccountID, repo.Region, repo.RepositoryName, digest, tag); err != nil {
				log.Printf("ecr oci scan-on-push failed for %s:%s: %v", repo.RepositoryName, tag, err)
			}
		}
		w.Header().Set("Location", fmt.Sprintf("/v2/%s/%s/manifests/%s", repo.AccountID, repo.RepositoryName, digest))
		w.Header().Set("Docker-Content-Digest", digest)
		w.WriteHeader(http.StatusCreated)

	case http.MethodGet, http.MethodHead:
		var digest string
		var found bool
		if strings.HasPrefix(ref, "sha256:") {
			_, found, _ = h.svc.store.LookupImageByDigest(ctx, sid, repo.AccountID, repo.Region, repo.RepositoryName, ref)
			digest = ref
		} else {
			digest, _, found, _ = h.svc.store.LookupImageDigestByTag(ctx, sid, repo.AccountID, repo.Region, repo.RepositoryName, ref)
		}
		if !found {
			if raw, mt, d, ok := h.svc.tryPullThroughCache(ctx, sid, repo.AccountID, repo.Region, repo.RepositoryName, ref); ok {
				w.Header().Set("Content-Type", mt)
				w.Header().Set("Docker-Content-Digest", d)
				w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
				w.WriteHeader(http.StatusOK)
				if r.Method == http.MethodGet {
					_, _ = w.Write(raw)
				}
				return
			}
			writeOCIError(w, http.StatusNotFound, "MANIFEST_UNKNOWN", "manifest unknown: "+ref)
			return
		}
		raw, mt, err := h.svc.readManifestFile(sid, repo.AccountID, digest)
		if err != nil {
			writeOCIError(w, http.StatusNotFound, "MANIFEST_UNKNOWN", err.Error())
			return
		}
		w.Header().Set("Content-Type", mt)
		w.Header().Set("Docker-Content-Digest", digest)
		w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(raw)
		}

	case http.MethodDelete:
		if strings.HasPrefix(ref, "sha256:") {
			ok, _ := h.svc.store.DeleteImageDigest(ctx, sid, repo.AccountID, repo.Region, repo.RepositoryName, ref)
			if !ok {
				writeOCIError(w, http.StatusNotFound, "MANIFEST_UNKNOWN", "manifest unknown")
				return
			}
		} else {
			_, ok, _ := h.svc.store.DeleteImageTag(ctx, sid, repo.AccountID, repo.Region, repo.RepositoryName, ref)
			if !ok {
				writeOCIError(w, http.StatusNotFound, "MANIFEST_UNKNOWN", "manifest unknown")
				return
			}
		}
		w.WriteHeader(http.StatusAccepted)

	default:
		writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "method not allowed")
	}
}

func (h *registryHandler) handleTagsList(w http.ResponseWriter, r *http.Request, sid, repoPath string, repo Repository) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "method not allowed")
		return
	}
	ids, err := h.svc.store.ListImageIdentifiers(r.Context(), sid, repo.AccountID, repo.Region, repo.RepositoryName)
	if err != nil {
		writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
		return
	}
	seen := map[string]bool{}
	tags := make([]string, 0)
	for _, id := range ids {
		if id.ImageTag != "" && !seen[id.ImageTag] {
			seen[id.ImageTag] = true
			tags = append(tags, id.ImageTag)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"name": repoPath, "tags": tags})
}

func writeOCIError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"errors": []map[string]any{{
			"code":    code,
			"message": msg,
		}},
	})
}
