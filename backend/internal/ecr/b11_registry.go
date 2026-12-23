package ecr

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type PullThroughCacheRule struct {
	EcrRepositoryPrefix string  `json:"ecrRepositoryPrefix"`
	UpstreamRegistryUrl string  `json:"upstreamRegistryUrl"`
	CredentialArn       string  `json:"credentialArn,omitempty"`
	UpstreamRegistry    string  `json:"upstreamRegistry,omitempty"`
	CreatedAt           float64 `json:"createdAt"`
	RegistryId          string  `json:"registryId"`
	UpdatedAt           float64 `json:"updatedAt,omitempty"`
}

type ScanningRepositoryFilter struct {
	Filter     string `json:"filter"`
	FilterType string `json:"filterType"`
}

type RegistryScanningRule struct {
	ScanFrequency     string                     `json:"scanFrequency"`
	RepositoryFilters []ScanningRepositoryFilter `json:"repositoryFilters"`
}

type RegistryScanningConfig struct {
	ScanType string                 `json:"scanType"`
	Rules    []RegistryScanningRule `json:"rules"`
}

func (s *Store) putExtra(ctx context.Context, sid, acct, reg, kind, id string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err = s.db.DB().ExecContext(ctx, `
		INSERT INTO extra_services_resources (session_id, account_id, region, kind, id, data_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, account_id, region, kind, id) DO UPDATE SET
			data_json=excluded.data_json,
			updated_at=excluded.updated_at`,
		sid, acct, reg, kind, id, string(raw), now,
	)
	return err
}

func (s *Store) getExtra(ctx context.Context, sid, acct, reg, kind, id string, out any) (bool, error) {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx, `
		SELECT data_json FROM extra_services_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id,
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(raw), out)
}

func (s *Store) deleteExtra(ctx context.Context, sid, acct, reg, kind, id string) (int64, error) {
	res, err := s.db.DB().ExecContext(ctx, `
		DELETE FROM extra_services_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id,
	)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func (s *Store) listExtras(ctx context.Context, sid, acct, reg, kind string) ([]string, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx, `
		SELECT data_json FROM extra_services_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? ORDER BY id`,
		sid, acct, reg, kind,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		out = append(out, raw)
	}
	return out, rows.Err()
}

func (s *Service) handleRegistryExtras(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	reg := p.Region
	if reg == "" {
		reg = "us-east-1"
	}

	switch p.Operation {
	case "CreatePullThroughCacheRule":
		var req struct {
			EcrRepositoryPrefix string `json:"ecrRepositoryPrefix"`
			UpstreamRegistryUrl string `json:"upstreamRegistryUrl"`
			CredentialArn       string `json:"credentialArn"`
			UpstreamRegistry    string `json:"upstreamRegistry"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeECRError(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
			return true
		}
		prefix := strings.TrimSpace(req.EcrRepositoryPrefix)
		upstream := strings.TrimSpace(req.UpstreamRegistryUrl)
		if prefix == "" || upstream == "" {
			writeECRError(w, http.StatusBadRequest, "InvalidParameterException", "ecrRepositoryPrefix and upstreamRegistryUrl are required")
			return true
		}
		var existing PullThroughCacheRule
		if ok, _ := s.store.getExtra(ctx, sid, acct, reg, "ecr_ptc_rule", prefix, &existing); ok {
			writeECRError(w, http.StatusBadRequest, "PullThroughCacheRuleAlreadyExistsException", "pull-through cache rule already exists for prefix: "+prefix)
			return true
		}
		now := float64(time.Now().UTC().Unix())
		rule := PullThroughCacheRule{
			EcrRepositoryPrefix: prefix,
			UpstreamRegistryUrl: upstream,
			CredentialArn:       req.CredentialArn,
			UpstreamRegistry:    req.UpstreamRegistry,
			CreatedAt:           now,
			UpdatedAt:           now,
			RegistryId:          acct,
		}
		if err := s.store.putExtra(ctx, sid, acct, reg, "ecr_ptc_rule", prefix, rule); err != nil {
			writeECRError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		writeECRJSON(w, http.StatusOK, rule)
		return true

	case "DescribePullThroughCacheRules":
		var req struct {
			EcrRepositoryPrefixes []string `json:"ecrRepositoryPrefixes"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		raws, err := s.store.listExtras(ctx, sid, acct, reg, "ecr_ptc_rule")
		if err != nil {
			writeECRError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		filterSet := map[string]bool{}
		for _, pf := range req.EcrRepositoryPrefixes {
			filterSet[pf] = true
		}
		rules := make([]PullThroughCacheRule, 0, len(raws))
		for _, raw := range raws {
			var rule PullThroughCacheRule
			if json.Unmarshal([]byte(raw), &rule) == nil {
				if len(filterSet) > 0 && !filterSet[rule.EcrRepositoryPrefix] {
					continue
				}
				rules = append(rules, rule)
			}
		}
		if len(filterSet) > 0 && len(rules) == 0 {
			writeECRError(w, http.StatusBadRequest, "PullThroughCacheRuleNotFoundException", "pull-through cache rule not found")
			return true
		}
		sort.Slice(rules, func(i, j int) bool { return rules[i].EcrRepositoryPrefix < rules[j].EcrRepositoryPrefix })
		writeECRJSON(w, http.StatusOK, map[string]any{"pullThroughCacheRules": rules})
		return true

	case "DeletePullThroughCacheRule":
		var req struct {
			EcrRepositoryPrefix string `json:"ecrRepositoryPrefix"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeECRError(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
			return true
		}
		prefix := strings.TrimSpace(req.EcrRepositoryPrefix)
		var existing PullThroughCacheRule
		ok, _ := s.store.getExtra(ctx, sid, acct, reg, "ecr_ptc_rule", prefix, &existing)
		if !ok {
			writeECRError(w, http.StatusBadRequest, "PullThroughCacheRuleNotFoundException", "pull-through cache rule not found: "+prefix)
			return true
		}
		_, _ = s.store.deleteExtra(ctx, sid, acct, reg, "ecr_ptc_rule", prefix)
		writeECRJSON(w, http.StatusOK, existing)
		return true

	case "PutRegistryScanningConfiguration":
		var req RegistryScanningConfig
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeECRError(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
			return true
		}
		st := strings.ToUpper(strings.TrimSpace(req.ScanType))
		if st == "" {
			st = "BASIC"
		}
		if st != "BASIC" && st != "ENHANCED" {
			writeECRError(w, http.StatusBadRequest, "InvalidParameterException", "scanType must be BASIC or ENHANCED")
			return true
		}
		cfg := RegistryScanningConfig{ScanType: st, Rules: req.Rules}
		if cfg.Rules == nil {
			cfg.Rules = []RegistryScanningRule{}
		}
		if err := s.store.putExtra(ctx, sid, acct, reg, "ecr_registry_scanning", "default", cfg); err != nil {
			writeECRError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		writeECRJSON(w, http.StatusOK, map[string]any{"registryScanningConfiguration": cfg})
		return true

	case "GetRegistryScanningConfiguration":
		cfg := RegistryScanningConfig{ScanType: "BASIC", Rules: []RegistryScanningRule{}}
		var stored RegistryScanningConfig
		if ok, _ := s.store.getExtra(ctx, sid, acct, reg, "ecr_registry_scanning", "default", &stored); ok {
			cfg = stored
			if cfg.Rules == nil {
				cfg.Rules = []RegistryScanningRule{}
			}
		}
		writeECRJSON(w, http.StatusOK, map[string]any{
			"registryId":            acct,
			"scanningConfiguration": cfg,
		})
		return true
	}
	return false
}

// tryPullThroughCache attempts to satisfy a missing manifest pull from a matching
// PullThroughCacheRule upstream OCI v2 registry, caching manifest + blobs locally.
func (s *Service) tryPullThroughCache(ctx context.Context, sid, acct, reg, repoName, ref string) (manifestBytes []byte, mediaType string, digest string, ok bool) {
	raws, err := s.store.listExtras(ctx, sid, acct, reg, "ecr_ptc_rule")
	if err != nil || len(raws) == 0 {
		return nil, "", "", false
	}
	var matched *PullThroughCacheRule
	for _, raw := range raws {
		var rule PullThroughCacheRule
		if json.Unmarshal([]byte(raw), &rule) == nil {
			pfx := strings.TrimSuffix(rule.EcrRepositoryPrefix, "/") + "/"
			if strings.HasPrefix(repoName, pfx) {
				cp := rule
				matched = &cp
				break
			}
		}
	}
	if matched == nil {
		return nil, "", "", false
	}
	upstreamRepo := strings.TrimPrefix(repoName, strings.TrimSuffix(matched.EcrRepositoryPrefix, "/")+"/")
	upstreamBase := strings.TrimRight(strings.TrimSpace(matched.UpstreamRegistryUrl), "/")
	if !strings.HasPrefix(upstreamBase, "http://") && !strings.HasPrefix(upstreamBase, "https://") {
		upstreamBase = "https://" + upstreamBase
	}
	client := s.getHTTPClient()
	mURL := fmt.Sprintf("%s/v2/%s/manifests/%s", upstreamBase, upstreamRepo, ref)
	mReq, err := http.NewRequestWithContext(ctx, http.MethodGet, mURL, nil)
	if err != nil {
		return nil, "", "", false
	}
	mReq.Header.Set("Accept", "application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json")
	resp, err := client.Do(mReq)
	if err != nil {
		return nil, "", "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", "", false
	}
	manifestBytes, err = io.ReadAll(io.LimitReader(resp.Body, maxManifestBytes+1))
	if err != nil || len(manifestBytes) > maxManifestBytes {
		return nil, "", "", false
	}
	sum := sha256.Sum256(manifestBytes)
	digest = "sha256:" + hex.EncodeToString(sum[:])
	mediaType = sanitizeManifestMediaType(resp.Header.Get("Content-Type"))

	// Cache referenced config & layer blobs.
	var parsed struct {
		Config struct {
			Digest string `json:"digest"`
		} `json:"config"`
		Layers []struct {
			Digest string `json:"digest"`
		} `json:"layers"`
	}
	if json.Unmarshal(manifestBytes, &parsed) == nil {
		var digests []string
		if parsed.Config.Digest != "" {
			digests = append(digests, parsed.Config.Digest)
		}
		for _, l := range parsed.Layers {
			if l.Digest != "" {
				digests = append(digests, l.Digest)
			}
		}
		for _, bd := range digests {
			if !digestRe.MatchString(bd) {
				continue
			}
			dst := s.blobPath(sid, acct, bd)
			if _, statErr := os.Stat(dst); statErr == nil {
				continue
			}
			bReq, bErr := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/v2/%s/blobs/%s", upstreamBase, upstreamRepo, bd), nil)
			if bErr != nil {
				continue
			}
			bResp, bDoErr := client.Do(bReq)
			if bDoErr != nil {
				continue
			}
			if bResp.StatusCode == http.StatusOK {
				if data, rErr := io.ReadAll(io.LimitReader(bResp.Body, maxBlobBytes+1)); rErr == nil && len(data) <= maxBlobBytes {
					if err := os.MkdirAll(filepath.Dir(dst), 0o755); err == nil {
						_ = os.WriteFile(dst, data, 0o644)
					}
				}
			}
			_ = bResp.Body.Close()
		}
	}

	// Auto-create local cached repo if it does not exist yet.
	if _, exists, _ := s.store.GetRepo(ctx, sid, acct, reg, repoName); !exists {
		repo := Repository{
			RepositoryArn:      repoARN(reg, acct, repoName),
			RegistryId:         acct,
			RepositoryName:     repoName,
			RepositoryUri:      fmt.Sprintf("%s/%s/%s", s.endpoint, acct, repoName),
			CreatedAt:          float64(time.Now().UTC().Unix()),
			ImageTagMutability: "MUTABLE",
			AccountID:          acct,
			Region:             reg,
		}
		_ = s.store.PutRepo(ctx, sid, repo)
	}
	if err := s.writeManifestFile(sid, acct, digest, mediaType, manifestBytes); err != nil {
		return nil, "", "", false
	}
	tag := ""
	if !strings.HasPrefix(ref, "sha256:") {
		tag = ref
	}
	sz := s.manifestTotalSize(sid, manifestBytes)
	_ = s.store.PutImage(ctx, sid, acct, reg, repoName, digest, tag, mediaType, sz, float64(time.Now().UTC().Unix()))
	return manifestBytes, mediaType, digest, true
}
