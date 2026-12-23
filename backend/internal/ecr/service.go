package ecr

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

var (
	repoNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{0,255}$`)
	digestRe   = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	uploadIDRe = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

type authTokenEntry struct {
	SessionID    string
	AccountID    string
	Region       string
	PrincipalARN string
	ExpiresAt    time.Time
}

type SCPLookupFunc func(ctx context.Context, sessionID, accountID string) (mgmtAcct string, levels [][]iam.PolicyDoc, err error)

type fakeClientMarker interface {
	IsFakeClient() bool
}

func isFakeDocker(d dockerctl.Client) bool {
	if d == nil {
		return false
	}
	fc, ok := d.(fakeClientMarker)
	return ok && fc.IsFakeClient()
}

type Service struct {
	store          *Store
	iamStore       *iam.Store
	eval           *iam.Evaluator
	docker         dockerctl.Client
	httpClient     *http.Client
	dataDir        string
	endpoint       string // e.g. "127.0.0.1:5000"
	activeSession  func() string
	scpLookup      SCPLookupFunc
	tokensMu       sync.RWMutex
	tokens         map[string]authTokenEntry
	uploadMu       sync.Mutex
	uploadOwners   map[string]string // uuid -> sid|repoAcct|repoName
	tagMu          sync.Mutex
	registryServer *registryHandler
}

func (s *Service) SetDocker(d dockerctl.Client) {
	s.tokensMu.Lock()
	defer s.tokensMu.Unlock()
	s.docker = d
}

func (s *Service) SetHTTPClient(c *http.Client) {
	s.tokensMu.Lock()
	defer s.tokensMu.Unlock()
	s.httpClient = c
}

func (s *Service) getHTTPClient() *http.Client {
	s.tokensMu.RLock()
	c := s.httpClient
	s.tokensMu.RUnlock()
	if c != nil {
		return c
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func NewService(store *Store, iamStore *iam.Store, eval *iam.Evaluator, dataDir, endpoint string, activeSession func() string) *Service {
	if endpoint == "" {
		endpoint = "127.0.0.1:5000"
	}
	endpoint = strings.TrimPrefix(strings.TrimPrefix(endpoint, "http://"), "https://")
	endpoint = strings.TrimRight(endpoint, "/")
	s := &Service{
		store:         store,
		iamStore:      iamStore,
		eval:          eval,
		dataDir:       filepath.Join(dataDir, "ecr"),
		endpoint:      endpoint,
		activeSession: activeSession,
		tokens:        make(map[string]authTokenEntry),
		uploadOwners:  make(map[string]string),
	}
	s.registryServer = &registryHandler{svc: s}
	return s
}

func (s *Service) Store() *Store                  { return s.store }
func (s *Service) Endpoint() string               { return s.endpoint }
func (s *Service) RegistryHandler() http.Handler  { return s.registryServer }

func (s *Service) SetSCPLookup(fn SCPLookupFunc) {
	s.tokensMu.Lock()
	defer s.tokensMu.Unlock()
	s.scpLookup = fn
}

func (s *Service) getSCPLookup() SCPLookupFunc {
	s.tokensMu.RLock()
	defer s.tokensMu.RUnlock()
	return s.scpLookup
}

func (s *Service) issueToken(sid, acct, reg, principalARN string, ttl time.Duration) (string, time.Time) {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	tok := hex.EncodeToString(b)
	exp := time.Now().UTC().Add(ttl)
	s.tokensMu.Lock()
	s.tokens[tok] = authTokenEntry{
		SessionID:    sid,
		AccountID:    acct,
		Region:       reg,
		PrincipalARN: principalARN,
		ExpiresAt:    exp,
	}
	s.tokensMu.Unlock()
	return tok, exp
}

// IssueInternalToken mints a short-lived ECR pull token bound to an IAM principal (e.g. ECS execution role).
func (s *Service) IssueInternalToken(sid, acct, reg, principalARN string) string {
	tok, _ := s.issueToken(sid, acct, reg, principalARN, 15*time.Minute)
	return tok
}

func (s *Service) lookupToken(tok string) (authTokenEntry, bool) {
	s.tokensMu.RLock()
	entry, ok := s.tokens[tok]
	s.tokensMu.RUnlock()
	if !ok || time.Now().UTC().After(entry.ExpiresAt) {
		return authTokenEntry{}, false
	}
	return entry, true
}

// PauseSession clears in-memory auth tokens and upload ownership for sid without deleting
// pushed registry blobs under data/ecr/<sid>.
func (s *Service) PauseSession(sid string) {
	s.tokensMu.Lock()
	for k, v := range s.tokens {
		if v.SessionID == sid {
			delete(s.tokens, k)
		}
	}
	s.tokensMu.Unlock()
	s.uploadMu.Lock()
	for k, v := range s.uploadOwners {
		if strings.HasPrefix(v, sid+"|") {
			delete(s.uploadOwners, k)
		}
	}
	s.uploadMu.Unlock()
}

func (s *Service) StopSession(_ context.Context, sid string) error {
	s.PauseSession(sid)
	if sid == "" || strings.Contains(sid, "..") || strings.ContainsAny(sid, `/\`) {
		return nil
	}
	return os.RemoveAll(filepath.Join(s.dataDir, sid))
}

func sanitizeManifestMediaType(mt string) string {
	mt = strings.TrimSpace(strings.Split(mt, ";")[0])
	switch mt {
	case "application/vnd.oci.image.manifest.v1+json",
		"application/vnd.oci.image.index.v1+json",
		"application/vnd.docker.distribution.manifest.v2+json",
		"application/vnd.docker.distribution.manifest.list.v2+json",
		"application/vnd.docker.distribution.manifest.v1+json",
		"application/vnd.docker.distribution.manifest.v1+prettyjws":
		return mt
	default:
		return "application/vnd.oci.image.manifest.v1+json"
	}
}

func validateRepoName(name string) bool {
	if !repoNameRe.MatchString(name) {
		return false
	}
	if strings.Contains(name, "..") || strings.Contains(name, "//") || strings.HasSuffix(name, "/") {
		return false
	}
	return true
}

func repoARN(region, acct, name string) string {
	return fmt.Sprintf("arn:aws:ecr:%s:%s:repository/%s", region, acct, name)
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	reg := p.Region

	switch p.Operation {
	case "CreateRepository":
		var req struct {
			RepositoryName             string               `json:"repositoryName"`
			ImageTagMutability         string               `json:"imageTagMutability"`
			ImageScanningConfiguration *ImageScanningConfig `json:"imageScanningConfiguration"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeECRError(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
			return true
		}
		if !validateRepoName(req.RepositoryName) {
			writeECRError(w, http.StatusBadRequest, "InvalidParameterException", "invalid repositoryName: "+req.RepositoryName)
			return true
		}
		if _, exists, _ := s.store.GetRepo(ctx, sid, acct, reg, req.RepositoryName); exists {
			writeECRError(w, http.StatusBadRequest, "RepositoryAlreadyExistsException", "The repository with name '"+req.RepositoryName+"' already exists in the registry with id '"+acct+"'")
			return true
		}
		mut := strings.ToUpper(strings.TrimSpace(req.ImageTagMutability))
		if mut == "" {
			mut = "MUTABLE"
		}
		if mut != "MUTABLE" && mut != "IMMUTABLE" {
			writeECRError(w, http.StatusBadRequest, "InvalidParameterException", "imageTagMutability must be MUTABLE or IMMUTABLE")
			return true
		}
		scan := ImageScanningConfig{}
		if req.ImageScanningConfiguration != nil {
			scan = *req.ImageScanningConfiguration
		}
		repo := Repository{
			RepositoryArn:              repoARN(reg, acct, req.RepositoryName),
			RegistryId:                 acct,
			RepositoryName:             req.RepositoryName,
			RepositoryUri:              fmt.Sprintf("%s/%s/%s", s.endpoint, acct, req.RepositoryName),
			CreatedAt:                  float64(time.Now().UTC().Unix()),
			ImageTagMutability:         mut,
			ImageScanningConfiguration: scan,
			AccountID:                  acct,
			Region:                     reg,
		}
		if err := s.store.PutRepo(ctx, sid, repo); err != nil {
			writeECRError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		writeECRJSON(w, http.StatusOK, map[string]any{"repository": repo})
		return true

	case "DescribeRepositories":
		var req struct {
			RepositoryNames []string `json:"repositoryNames"`
			RegistryId      string   `json:"registryId"`
		}
		if len(p.RawBody) > 0 {
			_ = json.Unmarshal(p.RawBody, &req)
		}
		targetAcct := acct
		if req.RegistryId != "" {
			targetAcct = req.RegistryId
		}
		if targetAcct != acct {
			// Cross-account DescribeRepositories requires resource policy allow on target repository ARNs.
			if s.eval == nil {
				writeECRError(w, http.StatusForbidden, "AccessDeniedException", "cross-account DescribeRepositories denied")
				return true
			}
			var mgmtAcct string
			var scpLevels [][]iam.PolicyDoc
			if scpFn := s.getSCPLookup(); scpFn != nil {
				var scpErr error
				mgmtAcct, scpLevels, scpErr = scpFn(ctx, sid, acct)
				if scpErr != nil {
					writeECRError(w, http.StatusInternalServerError, "ServerException", "failed resolving SCP chain")
					return true
				}
			}
			checkRepos := req.RepositoryNames
			if len(checkRepos) == 0 {
				writeECRError(w, http.StatusForbidden, "AccessDeniedException", "cross-account DescribeRepositories requires explicit repositoryNames")
				return true
			}
			for _, name := range checkRepos {
				dec := s.eval.Evaluate(ctx, sid, iam.EvalRequest{
					AccountID:           targetAcct,
					ManagementAccountID: mgmtAcct,
					PrincipalARN:        caller.PrincipalARN,
					Action:              "ecr:DescribeRepositories",
					Resource:            repoARN(reg, targetAcct, name),
					Context:             map[string]string{"aws:RequestedRegion": reg},
					SCPLevels:           scpLevels,
				})
				if !dec.Allowed {
					writeECRError(w, http.StatusForbidden, "AccessDeniedException", dec.Reason)
					return true
				}
			}
		}
		if len(req.RepositoryNames) > 0 {
			out := make([]Repository, 0, len(req.RepositoryNames))
			for _, name := range req.RepositoryNames {
				repo, ok, err := s.store.GetRepo(ctx, sid, targetAcct, reg, name)
				if err != nil {
					writeECRError(w, http.StatusInternalServerError, "ServerException", err.Error())
					return true
				}
				if !ok {
					writeECRError(w, http.StatusBadRequest, "RepositoryNotFoundException", "The repository with name '"+name+"' does not exist in the registry with id '"+targetAcct+"'")
					return true
				}
				out = append(out, repo)
			}
			writeECRJSON(w, http.StatusOK, map[string]any{"repositories": out})
			return true
		}
		repos, err := s.store.ListRepos(ctx, sid, targetAcct, reg)
		if err != nil {
			writeECRError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		writeECRJSON(w, http.StatusOK, map[string]any{"repositories": repos})
		return true

	case "DeleteRepository":
		var req struct {
			RepositoryName string `json:"repositoryName"`
			Force          bool   `json:"force"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeECRError(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
			return true
		}
		repo, ok, _ := s.store.GetRepo(ctx, sid, acct, reg, req.RepositoryName)
		if !ok {
			writeECRError(w, http.StatusBadRequest, "RepositoryNotFoundException", "repository not found: "+req.RepositoryName)
			return true
		}
		if count, _ := s.store.CountImages(ctx, sid, acct, reg, req.RepositoryName); count > 0 && !req.Force {
			writeECRError(w, http.StatusBadRequest, "RepositoryNotEmptyException", "The repository with name '"+req.RepositoryName+"' in registry with id '"+acct+"' cannot be deleted because it still contains images")
			return true
		}
		if err := s.store.DeleteRepo(ctx, sid, acct, reg, req.RepositoryName); err != nil {
			writeECRError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		if s.iamStore != nil {
			_ = s.iamStore.DeleteResourcePolicy(ctx, sid, repo.RepositoryArn)
			if s.eval != nil {
				s.eval.Invalidate(sid)
			}
		}
		writeECRJSON(w, http.StatusOK, map[string]any{"repository": repo})
		return true

	case "GetAuthorizationToken":
		tok, exp := s.issueToken(sid, acct, reg, caller.PrincipalARN, 12*time.Hour)
		b64 := base64.StdEncoding.EncodeToString([]byte("AWS:" + tok))
		writeECRJSON(w, http.StatusOK, map[string]any{
			"authorizationData": []map[string]any{{
				"authorizationToken": b64,
				"expiresAt":          float64(exp.Unix()),
				"proxyEndpoint":      "http://" + s.endpoint,
			}},
		})
		return true

	case "ListImages":
		var req struct {
			RepositoryName string `json:"repositoryName"`
			Filter         struct {
				TagStatus string `json:"tagStatus"`
			} `json:"filter"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if _, ok, _ := s.store.GetRepo(ctx, sid, acct, reg, req.RepositoryName); !ok {
			writeECRError(w, http.StatusBadRequest, "RepositoryNotFoundException", "repository not found: "+req.RepositoryName)
			return true
		}
		all, err := s.store.ListImageIdentifiers(ctx, sid, acct, reg, req.RepositoryName)
		if err != nil {
			writeECRError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		filtered := make([]ImageIdentifier, 0, len(all))
		ts := strings.ToUpper(req.Filter.TagStatus)
		for _, id := range all {
			if ts == "TAGGED" && id.ImageTag == "" {
				continue
			}
			if ts == "UNTAGGED" && id.ImageTag != "" {
				continue
			}
			filtered = append(filtered, id)
		}
		writeECRJSON(w, http.StatusOK, map[string]any{"imageIds": filtered})
		return true

	case "DescribeImages":
		var req struct {
			RepositoryName string            `json:"repositoryName"`
			ImageIds       []ImageIdentifier `json:"imageIds"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if _, ok, _ := s.store.GetRepo(ctx, sid, acct, reg, req.RepositoryName); !ok {
			writeECRError(w, http.StatusBadRequest, "RepositoryNotFoundException", "repository not found: "+req.RepositoryName)
			return true
		}
		imgs, err := s.store.ListImagesGrouped(ctx, sid, acct, reg, req.RepositoryName)
		if err != nil {
			writeECRError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		if len(req.ImageIds) > 0 {
			out := make([]ImageRecord, 0, len(req.ImageIds))
			for _, id := range req.ImageIds {
				found := false
				for _, img := range imgs {
					if id.ImageDigest != "" && img.ImageDigest == id.ImageDigest {
						out = append(out, img)
						found = true
						break
					}
					if id.ImageTag != "" {
						for _, t := range img.ImageTags {
							if t == id.ImageTag {
								out = append(out, img)
								found = true
								break
							}
						}
						if found {
							break
						}
					}
				}
				if !found {
					writeECRError(w, http.StatusBadRequest, "ImageNotFoundException", "requested image not found")
					return true
				}
			}
			imgs = out
		}
		writeECRJSON(w, http.StatusOK, map[string]any{"imageDetails": imgs})
		return true

	case "PutImage":
		var req struct {
			RepositoryName         string `json:"repositoryName"`
			ImageManifest          string `json:"imageManifest"`
			ImageManifestMediaType string `json:"imageManifestMediaType"`
			ImageTag               string `json:"imageTag"`
			ImageDigest            string `json:"imageDigest"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeECRError(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
			return true
		}
		repo, ok, _ := s.store.GetRepo(ctx, sid, acct, reg, req.RepositoryName)
		if !ok {
			writeECRError(w, http.StatusBadRequest, "RepositoryNotFoundException", "repository not found: "+req.RepositoryName)
			return true
		}
		raw := []byte(req.ImageManifest)
		sum := sha256.Sum256(raw)
		digest := "sha256:" + hex.EncodeToString(sum[:])
		if req.ImageDigest != "" && req.ImageDigest != digest {
			writeECRError(w, http.StatusBadRequest, "InvalidParameterException", "imageDigest mismatch")
			return true
		}
		s.tagMu.Lock()
		defer s.tagMu.Unlock()
		repo, ok, _ = s.store.GetRepo(ctx, sid, acct, reg, req.RepositoryName)
		if !ok {
			writeECRError(w, http.StatusBadRequest, "RepositoryNotFoundException", "repository not found: "+req.RepositoryName)
			return true
		}
		if req.ImageTag != "" && repo.ImageTagMutability == "IMMUTABLE" {
			if existing, _, exists, _ := s.store.LookupImageDigestByTag(ctx, sid, acct, reg, req.RepositoryName, req.ImageTag); exists && existing != digest {
				writeECRError(w, http.StatusBadRequest, "ImageTagAlreadyExistsException", "The image tag '"+req.ImageTag+"' already exists in the '"+req.RepositoryName+"' repository and cannot be overwritten because the repository is immutable.")
				return true
			}
		}
		mt := sanitizeManifestMediaType(req.ImageManifestMediaType)
		if err := s.writeManifestFile(sid, acct, digest, mt, raw); err != nil {
			writeECRError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		sz := s.manifestTotalSize(sid, raw)
		now := float64(time.Now().UTC().Unix())
		if err := s.store.PutImage(ctx, sid, acct, reg, req.RepositoryName, digest, req.ImageTag, mt, sz, now); err != nil {
			writeECRError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		if repo.ImageScanningConfiguration.ScanOnPush {
			if _, err := s.runImageScan(ctx, sid, acct, reg, req.RepositoryName, digest, req.ImageTag); err != nil {
				log.Printf("ecr scan-on-push failed for %s:%s: %v", req.RepositoryName, req.ImageTag, err)
			}
		}
		writeECRJSON(w, http.StatusOK, map[string]any{
			"image": map[string]any{
				"registryId":             acct,
				"repositoryName":         req.RepositoryName,
				"imageId":                ImageIdentifier{ImageDigest: digest, ImageTag: req.ImageTag},
				"imageManifest":          req.ImageManifest,
				"imageManifestMediaType": mt,
			},
		})
		return true

	case "BatchGetImage":
		var req struct {
			RepositoryName string            `json:"repositoryName"`
			ImageIds       []ImageIdentifier `json:"imageIds"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if _, ok, _ := s.store.GetRepo(ctx, sid, acct, reg, req.RepositoryName); !ok {
			writeECRError(w, http.StatusBadRequest, "RepositoryNotFoundException", "repository not found: "+req.RepositoryName)
			return true
		}
		images := make([]map[string]any, 0)
		failures := make([]map[string]any, 0)
		for _, id := range req.ImageIds {
			var digest, mt string
			var found bool
			if id.ImageDigest != "" {
				mt, found, _ = s.store.LookupImageByDigest(ctx, sid, acct, reg, req.RepositoryName, id.ImageDigest)
				digest = id.ImageDigest
			} else if id.ImageTag != "" {
				digest, mt, found, _ = s.store.LookupImageDigestByTag(ctx, sid, acct, reg, req.RepositoryName, id.ImageTag)
			}
			if !found {
				failures = append(failures, map[string]any{"imageId": id, "failureCode": "ImageNotFound", "failureReason": "Requested image not found"})
				continue
			}
			raw, _, err := s.readManifestFile(sid, acct, digest)
			if err != nil {
				failures = append(failures, map[string]any{"imageId": id, "failureCode": "ImageNotFound", "failureReason": err.Error()})
				continue
			}
			images = append(images, map[string]any{
				"registryId":             acct,
				"repositoryName":         req.RepositoryName,
				"imageId":                ImageIdentifier{ImageDigest: digest, ImageTag: id.ImageTag},
				"imageManifest":          string(raw),
				"imageManifestMediaType": mt,
			})
		}
		writeECRJSON(w, http.StatusOK, map[string]any{"images": images, "failures": failures})
		return true

	case "BatchDeleteImage":
		var req struct {
			RepositoryName string            `json:"repositoryName"`
			ImageIds       []ImageIdentifier `json:"imageIds"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if _, ok, _ := s.store.GetRepo(ctx, sid, acct, reg, req.RepositoryName); !ok {
			writeECRError(w, http.StatusBadRequest, "RepositoryNotFoundException", "repository not found: "+req.RepositoryName)
			return true
		}
		deleted := make([]ImageIdentifier, 0)
		failures := make([]map[string]any, 0)
		for _, id := range req.ImageIds {
			if id.ImageTag != "" {
				d, ok, _ := s.store.DeleteImageTag(ctx, sid, acct, reg, req.RepositoryName, id.ImageTag)
				if ok {
					deleted = append(deleted, ImageIdentifier{ImageDigest: d, ImageTag: id.ImageTag})
				} else {
					failures = append(failures, map[string]any{"imageId": id, "failureCode": "ImageNotFound", "failureReason": "Requested image not found"})
				}
			} else if id.ImageDigest != "" {
				ok, _ := s.store.DeleteImageDigest(ctx, sid, acct, reg, req.RepositoryName, id.ImageDigest)
				if ok {
					deleted = append(deleted, ImageIdentifier{ImageDigest: id.ImageDigest})
				} else {
					failures = append(failures, map[string]any{"imageId": id, "failureCode": "ImageNotFound", "failureReason": "Requested image not found"})
				}
			}
		}
		writeECRJSON(w, http.StatusOK, map[string]any{"imageIds": deleted, "failures": failures})
		return true

	case "SetRepositoryPolicy":
		var req struct {
			RepositoryName string `json:"repositoryName"`
			PolicyText     string `json:"policyText"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeECRError(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
			return true
		}
		repo, ok, _ := s.store.GetRepo(ctx, sid, acct, reg, req.RepositoryName)
		if !ok {
			writeECRError(w, http.StatusBadRequest, "RepositoryNotFoundException", "repository not found: "+req.RepositoryName)
			return true
		}
		var doc iam.PolicyDoc
		if err := json.Unmarshal([]byte(req.PolicyText), &doc); err != nil {
			writeECRError(w, http.StatusBadRequest, "InvalidParameterException", "invalid policy JSON: "+err.Error())
			return true
		}
		if s.iamStore != nil {
			if err := s.iamStore.SetResourcePolicy(ctx, sid, repo.RepositoryArn, doc); err != nil {
				writeECRError(w, http.StatusInternalServerError, "ServerException", err.Error())
				return true
			}
			if s.eval != nil {
				s.eval.Invalidate(sid)
			}
		}
		writeECRJSON(w, http.StatusOK, map[string]any{
			"registryId":     acct,
			"repositoryName": req.RepositoryName,
			"policyText":     req.PolicyText,
		})
		return true

	case "GetRepositoryPolicy":
		var req struct {
			RepositoryName string `json:"repositoryName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		repo, ok, _ := s.store.GetRepo(ctx, sid, acct, reg, req.RepositoryName)
		if !ok {
			writeECRError(w, http.StatusBadRequest, "RepositoryNotFoundException", "repository not found: "+req.RepositoryName)
			return true
		}
		if s.iamStore == nil {
			writeECRError(w, http.StatusBadRequest, "RepositoryPolicyNotFoundException", "Repository policy does not exist for the repository with name '"+req.RepositoryName+"'")
			return true
		}
		doc, _ := s.iamStore.GetResourcePolicy(ctx, sid, repo.RepositoryArn)
		if doc == nil {
			writeECRError(w, http.StatusBadRequest, "RepositoryPolicyNotFoundException", "Repository policy does not exist for the repository with name '"+req.RepositoryName+"'")
			return true
		}
		raw, _ := json.Marshal(doc)
		writeECRJSON(w, http.StatusOK, map[string]any{
			"registryId":     acct,
			"repositoryName": req.RepositoryName,
			"policyText":     string(raw),
		})
		return true

	case "DeleteRepositoryPolicy":
		var req struct {
			RepositoryName string `json:"repositoryName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		repo, ok, _ := s.store.GetRepo(ctx, sid, acct, reg, req.RepositoryName)
		if !ok {
			writeECRError(w, http.StatusBadRequest, "RepositoryNotFoundException", "repository not found: "+req.RepositoryName)
			return true
		}
		var prev string
		if s.iamStore != nil {
			if doc, _ := s.iamStore.GetResourcePolicy(ctx, sid, repo.RepositoryArn); doc != nil {
				b, _ := json.Marshal(doc)
				prev = string(b)
			}
			_ = s.iamStore.DeleteResourcePolicy(ctx, sid, repo.RepositoryArn)
			if s.eval != nil {
				s.eval.Invalidate(sid)
			}
		}
		writeECRJSON(w, http.StatusOK, map[string]any{
			"registryId":     acct,
			"repositoryName": req.RepositoryName,
			"policyText":     prev,
		})
		return true

	case "PutLifecyclePolicy":
		var req struct {
			RepositoryName      string `json:"repositoryName"`
			LifecyclePolicyText string `json:"lifecyclePolicyText"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeECRError(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
			return true
		}
		repo, ok, _ := s.store.GetRepo(ctx, sid, acct, reg, req.RepositoryName)
		if !ok {
			writeECRError(w, http.StatusBadRequest, "RepositoryNotFoundException", "repository not found: "+req.RepositoryName)
			return true
		}
		var doc struct {
			Rules []map[string]any `json:"rules"`
		}
		if err := json.Unmarshal([]byte(req.LifecyclePolicyText), &doc); err != nil || len(doc.Rules) == 0 {
			writeECRError(w, http.StatusBadRequest, "InvalidParameterException", "lifecyclePolicyText must be valid JSON with a non-empty array of rule objects")
			return true
		}
		for i, r := range doc.Rules {
			if r == nil {
				writeECRError(w, http.StatusBadRequest, "InvalidParameterException", fmt.Sprintf("lifecyclePolicyText rule[%d] must be an object", i))
				return true
			}
		}
		repo.LifecyclePolicyText = req.LifecyclePolicyText
		if err := s.store.PutRepo(ctx, sid, repo); err != nil {
			writeECRError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		writeECRJSON(w, http.StatusOK, map[string]any{
			"registryId":          acct,
			"repositoryName":      req.RepositoryName,
			"lifecyclePolicyText": req.LifecyclePolicyText,
		})
		return true

	case "GetLifecyclePolicy":
		var req struct {
			RepositoryName string `json:"repositoryName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		repo, ok, _ := s.store.GetRepo(ctx, sid, acct, reg, req.RepositoryName)
		if !ok {
			writeECRError(w, http.StatusBadRequest, "RepositoryNotFoundException", "repository not found: "+req.RepositoryName)
			return true
		}
		if strings.TrimSpace(repo.LifecyclePolicyText) == "" {
			writeECRError(w, http.StatusBadRequest, "LifecyclePolicyNotFoundException", "Lifecycle policy does not exist for the repository with name '"+req.RepositoryName+"'")
			return true
		}
		writeECRJSON(w, http.StatusOK, map[string]any{
			"registryId":          acct,
			"repositoryName":      req.RepositoryName,
			"lifecyclePolicyText": repo.LifecyclePolicyText,
		})
		return true

	case "DeleteLifecyclePolicy":
		var req struct {
			RepositoryName string `json:"repositoryName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		repo, ok, _ := s.store.GetRepo(ctx, sid, acct, reg, req.RepositoryName)
		if !ok {
			writeECRError(w, http.StatusBadRequest, "RepositoryNotFoundException", "repository not found: "+req.RepositoryName)
			return true
		}
		prev := repo.LifecyclePolicyText
		repo.LifecyclePolicyText = ""
		if err := s.store.PutRepo(ctx, sid, repo); err != nil {
			writeECRError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		writeECRJSON(w, http.StatusOK, map[string]any{
			"registryId":          acct,
			"repositoryName":      req.RepositoryName,
			"lifecyclePolicyText": prev,
		})
		return true

	case "StartLifecyclePolicyPreview":
		var req struct {
			RepositoryName      string `json:"repositoryName"`
			LifecyclePolicyText string `json:"lifecyclePolicyText"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		repo, ok, _ := s.store.GetRepo(ctx, sid, acct, reg, req.RepositoryName)
		if !ok {
			writeECRError(w, http.StatusBadRequest, "RepositoryNotFoundException", "repository not found: "+req.RepositoryName)
			return true
		}
		policyText := req.LifecyclePolicyText
		if strings.TrimSpace(policyText) == "" {
			policyText = repo.LifecyclePolicyText
		}
		if strings.TrimSpace(policyText) == "" {
			writeECRError(w, http.StatusBadRequest, "LifecyclePolicyNotFoundException", "Lifecycle policy does not exist for the repository with name '"+req.RepositoryName+"'")
			return true
		}
		imgs, _ := s.store.ListImagesGrouped(ctx, sid, acct, reg, req.RepositoryName)
		preview, err := EvaluateLifecyclePolicy(policyText, imgs, time.Now().UTC())
		if err != nil {
			writeECRError(w, http.StatusBadRequest, "InvalidParameterException", "invalid lifecyclePolicyText: "+err.Error())
			return true
		}
		writeECRJSON(w, http.StatusOK, map[string]any{
			"registryId":          acct,
			"repositoryName":      req.RepositoryName,
			"lifecyclePolicyText": policyText,
			"status":              "COMPLETE",
			"previewResults":      preview,
		})
		return true

	case "PutImageTagMutability":
		var req struct {
			RepositoryName     string `json:"repositoryName"`
			ImageTagMutability string `json:"imageTagMutability"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeECRError(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
			return true
		}
		mut := strings.ToUpper(strings.TrimSpace(req.ImageTagMutability))
		if mut != "MUTABLE" && mut != "IMMUTABLE" {
			writeECRError(w, http.StatusBadRequest, "InvalidParameterException", "imageTagMutability must be MUTABLE or IMMUTABLE")
			return true
		}
		s.tagMu.Lock()
		defer s.tagMu.Unlock()
		repo, ok, _ := s.store.GetRepo(ctx, sid, acct, reg, req.RepositoryName)
		if !ok {
			writeECRError(w, http.StatusBadRequest, "RepositoryNotFoundException", "repository not found: "+req.RepositoryName)
			return true
		}
		repo.ImageTagMutability = mut
		if err := s.store.PutRepo(ctx, sid, repo); err != nil {
			writeECRError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		writeECRJSON(w, http.StatusOK, map[string]any{
			"registryId":         acct,
			"repositoryName":     req.RepositoryName,
			"imageTagMutability": mut,
		})
		return true

	case "PutImageScanningConfiguration":
		var req struct {
			RepositoryName             string              `json:"repositoryName"`
			ImageScanningConfiguration ImageScanningConfig `json:"imageScanningConfiguration"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeECRError(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
			return true
		}
		repo, ok, _ := s.store.GetRepo(ctx, sid, acct, reg, req.RepositoryName)
		if !ok {
			writeECRError(w, http.StatusBadRequest, "RepositoryNotFoundException", "repository not found: "+req.RepositoryName)
			return true
		}
		repo.ImageScanningConfiguration = req.ImageScanningConfiguration
		if err := s.store.PutRepo(ctx, sid, repo); err != nil {
			writeECRError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		writeECRJSON(w, http.StatusOK, map[string]any{
			"registryId":                 acct,
			"repositoryName":             req.RepositoryName,
			"imageScanningConfiguration": req.ImageScanningConfiguration,
		})
		return true

	case "StartImageScan":
		var req struct {
			RepositoryName string          `json:"repositoryName"`
			ImageId        ImageIdentifier `json:"imageId"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeECRError(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
			return true
		}
		if _, ok, _ := s.store.GetRepo(ctx, sid, acct, reg, req.RepositoryName); !ok {
			writeECRError(w, http.StatusBadRequest, "RepositoryNotFoundException", "repository not found: "+req.RepositoryName)
			return true
		}
		digest, found := s.resolveImageDigest(ctx, sid, acct, reg, req.RepositoryName, req.ImageId)
		if !found {
			writeECRError(w, http.StatusBadRequest, "ImageNotFoundException", "Requested image not found")
			return true
		}
		scanTag := req.ImageId.ImageTag
		if scanTag == "" {
			if tags, err := s.store.ListTagsForDigest(ctx, sid, acct, reg, req.RepositoryName, digest); err == nil && len(tags) > 0 {
				scanTag = strings.Join(tags, ",")
			}
		}
		st, err := s.runImageScan(ctx, sid, acct, reg, req.RepositoryName, digest, scanTag)
		if err != nil {
			writeECRError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		writeECRJSON(w, http.StatusOK, map[string]any{
			"registryId":      acct,
			"repositoryName":  req.RepositoryName,
			"imageId":         ImageIdentifier{ImageDigest: digest, ImageTag: req.ImageId.ImageTag},
			"imageScanStatus": st,
		})
		return true

	case "DescribeImageScanFindings":
		var req struct {
			RepositoryName string          `json:"repositoryName"`
			ImageId        ImageIdentifier `json:"imageId"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeECRError(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
			return true
		}
		if _, ok, _ := s.store.GetRepo(ctx, sid, acct, reg, req.RepositoryName); !ok {
			writeECRError(w, http.StatusBadRequest, "RepositoryNotFoundException", "repository not found: "+req.RepositoryName)
			return true
		}
		digest, found := s.resolveImageDigest(ctx, sid, acct, reg, req.RepositoryName, req.ImageId)
		if !found {
			writeECRError(w, http.StatusBadRequest, "ImageNotFoundException", "Requested image not found")
			return true
		}
		st, fn, _, err := s.store.GetImageScan(ctx, sid, acct, reg, req.RepositoryName, digest)
		if err != nil {
			writeECRError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		if st == nil || fn == nil {
			writeECRError(w, http.StatusBadRequest, "ScanNotFoundException", "Image scan does not exist for the requested image")
			return true
		}
		writeECRJSON(w, http.StatusOK, map[string]any{
			"registryId":        acct,
			"repositoryName":    req.RepositoryName,
			"imageId":           ImageIdentifier{ImageDigest: digest, ImageTag: req.ImageId.ImageTag},
			"imageScanStatus":   st,
			"imageScanFindings": fn,
		})
		return true

	case "TagResource":
		var req struct {
			ResourceArn string `json:"resourceArn"`
			Tags        []Tag  `json:"tags"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeECRError(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
			return true
		}
		repo, ok, _ := s.store.GetRepoByARN(ctx, sid, acct, reg, req.ResourceArn)
		if !ok {
			writeECRError(w, http.StatusBadRequest, "RepositoryNotFoundException", "repository not found: "+req.ResourceArn)
			return true
		}
		if repo.Tags == nil {
			repo.Tags = map[string]string{}
		}
		for _, t := range req.Tags {
			if t.Key != "" {
				repo.Tags[t.Key] = t.Value
			}
		}
		if err := s.store.PutRepo(ctx, sid, repo); err != nil {
			writeECRError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		writeECRJSON(w, http.StatusOK, map[string]any{})
		return true

	case "UntagResource":
		var req struct {
			ResourceArn string   `json:"resourceArn"`
			TagKeys     []string `json:"tagKeys"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeECRError(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
			return true
		}
		repo, ok, _ := s.store.GetRepoByARN(ctx, sid, acct, reg, req.ResourceArn)
		if !ok {
			writeECRError(w, http.StatusBadRequest, "RepositoryNotFoundException", "repository not found: "+req.ResourceArn)
			return true
		}
		for _, k := range req.TagKeys {
			delete(repo.Tags, k)
		}
		if err := s.store.PutRepo(ctx, sid, repo); err != nil {
			writeECRError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		writeECRJSON(w, http.StatusOK, map[string]any{})
		return true

	case "ListTagsForResource":
		var req struct {
			ResourceArn string `json:"resourceArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		repo, ok, _ := s.store.GetRepoByARN(ctx, sid, acct, reg, req.ResourceArn)
		if !ok {
			writeECRError(w, http.StatusBadRequest, "RepositoryNotFoundException", "repository not found: "+req.ResourceArn)
			return true
		}
		tags := make([]Tag, 0, len(repo.Tags))
		for k, v := range repo.Tags {
			tags = append(tags, Tag{Key: k, Value: v})
		}
		sort.Slice(tags, func(i, j int) bool { return tags[i].Key < tags[j].Key })
		writeECRJSON(w, http.StatusOK, map[string]any{"tags": tags})
		return true
	}
	return s.handleRegistryExtras(w, r, p, caller)
}

func (s *Service) resolveImageDigest(ctx context.Context, sid, acct, reg, repoName string, id ImageIdentifier) (string, bool) {
	if id.ImageDigest != "" {
		if _, found, _ := s.store.LookupImageByDigest(ctx, sid, acct, reg, repoName, id.ImageDigest); found {
			return id.ImageDigest, true
		}
		return "", false
	}
	if id.ImageTag != "" {
		d, _, found, _ := s.store.LookupImageDigestByTag(ctx, sid, acct, reg, repoName, id.ImageTag)
		return d, found
	}
	return "", false
}

// parseTrivyReportJSON parses Trivy JSON output (Results[].Vulnerabilities[]) into ECR scan findings.
func parseTrivyReportJSON(raw []byte) ([]ImageScanFinding, map[string]int) {
	var rep struct {
		Results []struct {
			Vulnerabilities []struct {
				VulnerabilityID string `json:"VulnerabilityID"`
				Severity        string `json:"Severity"`
				Description     string `json:"Description"`
				Title           string `json:"Title"`
				PrimaryURL      string `json:"PrimaryURL"`
			} `json:"Vulnerabilities"`
		} `json:"Results"`
	}
	findings := []ImageScanFinding{}
	counts := map[string]int{}
	if json.Unmarshal(raw, &rep) != nil {
		return findings, counts
	}
	for _, res := range rep.Results {
		for _, v := range res.Vulnerabilities {
			sev := strings.ToUpper(strings.TrimSpace(v.Severity))
			if sev == "" {
				sev = "UNDEFINED"
			}
			desc := v.Description
			if desc == "" {
				desc = v.Title
			}
			findings = append(findings, ImageScanFinding{
				Name:        v.VulnerabilityID,
				Severity:    sev,
				Description: desc,
				Uri:         v.PrimaryURL,
			})
			counts[sev]++
		}
	}
	return findings, counts
}

func (s *Service) runImageScan(ctx context.Context, sid, acct, reg, repoName, digest, tag string) (ImageScanStatus, error) {
	now := float64(time.Now().UTC().Unix())
	status := ImageScanStatus{Status: "COMPLETE", Description: "The scan was completed successfully."}
	findings := ImageScanFindings{
		ImageScanCompletedAt:         now,
		VulnerabilitySourceUpdatedAt: now,
		Findings:                     []ImageScanFinding{},
		FindingSeverityCounts:        map[string]int{},
	}
	s.tokensMu.RLock()
	dk := s.docker
	s.tokensMu.RUnlock()
	trivyImg := strings.TrimSpace(os.Getenv("ARENA_TRIVY_IMAGE"))
	if trivyImg == "" {
		trivyImg = "aquasec/trivy:latest"
	}
	usedTrivy := false
	if dk != nil && !isFakeDocker(dk) && dk.ImageExists(ctx, trivyImg) {
		if cid, runErr := dk.RunContainer(ctx, dockerctl.ContainerSpec{
			Name:   fmt.Sprintf("aws-arena-trivy-%d", time.Now().UnixNano()),
			Image:  trivyImg,
			Cmd:    []string{"image", "--format", "json", "--quiet", fmt.Sprintf("%s/%s/%s@%s", s.endpoint, acct, repoName, digest)},
			Labels: map[string]string{"aws-arena.session": sid, "aws-arena.role": "ecr-trivy"},
		}); runErr == nil && cid != "" {
			_, _ = dk.WaitContainer(ctx, cid)
			if out, lErr := dk.ContainerLogs(ctx, cid, 5000); lErr == nil && strings.Contains(out, "{") {
				idx := strings.Index(out, "{")
				fs, cs := parseTrivyReportJSON([]byte(out[idx:]))
				findings.Findings = fs
				findings.FindingSeverityCounts = cs
				usedTrivy = true
			}
			_ = dk.StopRemoveContainer(ctx, cid)
		}
	}
	if !usedTrivy {
		tagLower := strings.ToLower(tag)
		if strings.Contains(tagLower, "vuln") || strings.Contains(tagLower, "legacy") {
			findings.Findings = []ImageScanFinding{
				{Name: "CVE-2024-0001", Severity: "MEDIUM", Description: "Outdated base library detected in local arena scan.", Uri: "https://nvd.nist.gov/vuln/detail/CVE-2024-0001"},
				{Name: "CVE-2024-0002", Severity: "LOW", Description: "Informational package hardening notice.", Uri: "https://nvd.nist.gov/vuln/detail/CVE-2024-0002"},
			}
			findings.FindingSeverityCounts["MEDIUM"] = 1
			findings.FindingSeverityCounts["LOW"] = 1
		}
	}
	if err := s.store.UpdateImageScan(ctx, sid, acct, reg, repoName, digest, status, findings); err != nil {
		return status, err
	}
	return status, nil
}

func (s *Service) GetRepositoryPolicyText(ctx context.Context, sid, repoARN string) string {
	if s.iamStore == nil {
		return ""
	}
	doc, _ := s.iamStore.GetResourcePolicy(ctx, sid, repoARN)
	if doc == nil {
		return ""
	}
	raw, _ := json.Marshal(doc)
	return string(raw)
}

func writeECRJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeECRError(w http.ResponseWriter, status int, code, msg string) {
	writeECRJSON(w, status, map[string]string{
		"__type":  code,
		"message": msg,
	})
}
