package cognito

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindIdentityPool = "cog_idpool"
	kindIdentity     = "cog_identity"
)

type IdentityPool struct {
	IdentityPoolId                 string            `json:"IdentityPoolId"`
	IdentityPoolName               string            `json:"IdentityPoolName"`
	AllowUnauthenticatedIdentities bool              `json:"AllowUnauthenticatedIdentities"`
	CognitoIdentityProviders       []map[string]any  `json:"CognitoIdentityProviders,omitempty"`
	Roles                          map[string]string `json:"_roles,omitempty"`
	IdentityPoolTags               map[string]string `json:"IdentityPoolTags,omitempty"`
}

type IdentityRecord struct {
	IdentityId     string `json:"IdentityId"`
	IdentityPoolId string `json:"IdentityPoolId"`
	CreatedAt      string `json:"CreatedAt"`
}

type AssumeRoleFunc func(ctx context.Context, sid, acct, roleARN, sessionName string) (*sts.CallerIdentity, error)

type IdentityService struct {
	db      *db.Store
	mu      sync.RWMutex
	assumer AssumeRoleFunc
}

func NewIdentityService(d *db.Store) *IdentityService { return &IdentityService{db: d} }

func (s *IdentityService) SetRoleAssumer(fn AssumeRoleFunc) {
	s.mu.Lock()
	s.assumer = fn
	s.mu.Unlock()
}

func (s *IdentityService) put(ctx context.Context, sid, acct, reg, kind, id string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	_, err = s.db.DB().ExecContext(ctx, `
		INSERT INTO dataplane_resources (session_id, account_id, region, kind, id, data_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, account_id, region, kind, id) DO UPDATE SET data_json=excluded.data_json, updated_at=excluded.updated_at`,
		sid, acct, reg, kind, id, string(raw), time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

func (s *IdentityService) get(ctx context.Context, sid, acct, reg, kind, id string, out any) bool {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx, `
		SELECT data_json FROM dataplane_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id).Scan(&raw)
	if err != nil || errors.Is(err, sql.ErrNoRows) {
		return false
	}
	return json.Unmarshal([]byte(raw), out) == nil
}

func (s *IdentityService) del(ctx context.Context, sid, acct, reg, kind, id string) {
	_, _ = s.db.DB().ExecContext(ctx, `
		DELETE FROM dataplane_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id)
}

func listTyped[T any](ctx context.Context, s *IdentityService, sid, acct, reg, kind string) []T {
	rows, err := s.db.ReadDB().QueryContext(ctx, `
		SELECT data_json FROM dataplane_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? ORDER BY id`,
		sid, acct, reg, kind)
	if err != nil {
		return []T{}
	}
	defer rows.Close()
	out := make([]T, 0)
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) == nil {
			var v T
			if json.Unmarshal([]byte(raw), &v) == nil {
				out = append(out, v)
			}
		}
	}
	return out
}

func (s *IdentityService) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || s.db == nil {
		return false
	}
	ctx, sid, acct, reg := r.Context(), caller.SessionID, caller.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}

	switch p.Operation {
	case "CreateIdentityPool":
		var req IdentityPool
		_ = json.Unmarshal(p.RawBody, &req)
		if req.IdentityPoolName == "" {
			writeErr(w, 400, "InvalidParameterException", "IdentityPoolName is required")
			return true
		}
		req.IdentityPoolId = fmt.Sprintf("%s:%s-%s-%s-%s-%s", reg, randHex(4), randHex(2), randHex(2), randHex(2), randHex(6))
		if req.Roles == nil {
			req.Roles = map[string]string{}
		}
		_ = s.put(ctx, sid, acct, reg, kindIdentityPool, req.IdentityPoolId, req)
		writeJSON(w, 200, req)
		return true

	case "ListIdentityPools":
		pools := listTyped[IdentityPool](ctx, s, sid, acct, reg, kindIdentityPool)
		out := make([]map[string]string, 0, len(pools))
		for _, pool := range pools {
			out = append(out, map[string]string{"IdentityPoolId": pool.IdentityPoolId, "IdentityPoolName": pool.IdentityPoolName})
		}
		writeJSON(w, 200, map[string]any{"IdentityPools": out})
		return true

	case "DescribeIdentityPool":
		var req struct {
			IdentityPoolId string `json:"IdentityPoolId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var pool IdentityPool
		if !s.get(ctx, sid, acct, reg, kindIdentityPool, req.IdentityPoolId, &pool) {
			writeErr(w, 404, "ResourceNotFoundException", "Identity pool not found")
			return true
		}
		writeJSON(w, 200, pool)
		return true

	case "UpdateIdentityPool":
		var req IdentityPool
		_ = json.Unmarshal(p.RawBody, &req)
		var pool IdentityPool
		if !s.get(ctx, sid, acct, reg, kindIdentityPool, req.IdentityPoolId, &pool) {
			writeErr(w, 404, "ResourceNotFoundException", "Identity pool not found")
			return true
		}
		req.Roles = pool.Roles
		_ = s.put(ctx, sid, acct, reg, kindIdentityPool, req.IdentityPoolId, req)
		writeJSON(w, 200, req)
		return true

	case "DeleteIdentityPool":
		var req struct {
			IdentityPoolId string `json:"IdentityPoolId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		s.del(ctx, sid, acct, reg, kindIdentityPool, req.IdentityPoolId)
		writeJSON(w, 200, map[string]any{})
		return true

	case "SetIdentityPoolRoles":
		var req struct {
			IdentityPoolId string            `json:"IdentityPoolId"`
			Roles          map[string]string `json:"Roles"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var pool IdentityPool
		if !s.get(ctx, sid, acct, reg, kindIdentityPool, req.IdentityPoolId, &pool) {
			writeErr(w, 404, "ResourceNotFoundException", "Identity pool not found")
			return true
		}
		pool.Roles = req.Roles
		_ = s.put(ctx, sid, acct, reg, kindIdentityPool, req.IdentityPoolId, pool)
		writeJSON(w, 200, map[string]any{})
		return true

	case "GetIdentityPoolRoles":
		var req struct {
			IdentityPoolId string `json:"IdentityPoolId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var pool IdentityPool
		if !s.get(ctx, sid, acct, reg, kindIdentityPool, req.IdentityPoolId, &pool) {
			writeErr(w, 404, "ResourceNotFoundException", "Identity pool not found")
			return true
		}
		if pool.Roles == nil {
			pool.Roles = map[string]string{}
		}
		writeJSON(w, 200, map[string]any{"IdentityPoolId": pool.IdentityPoolId, "Roles": pool.Roles})
		return true

	case "GetId":
		var req struct {
			IdentityPoolId string            `json:"IdentityPoolId"`
			Logins         map[string]string `json:"Logins"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var pool IdentityPool
		if !s.get(ctx, sid, acct, reg, kindIdentityPool, req.IdentityPoolId, &pool) {
			writeErr(w, 404, "ResourceNotFoundException", "Identity pool not found")
			return true
		}
		if len(req.Logins) == 0 && !pool.AllowUnauthenticatedIdentities {
			writeErr(w, 400, "NotAuthorizedException", "Unauthenticated access is not supported for this identity pool")
			return true
		}
		id := fmt.Sprintf("%s:%s-%s-%s-%s-%s", reg, randHex(4), randHex(2), randHex(2), randHex(2), randHex(6))
		_ = s.put(ctx, sid, acct, reg, kindIdentity, id, IdentityRecord{
			IdentityId:     id,
			IdentityPoolId: pool.IdentityPoolId,
			CreatedAt:      time.Now().UTC().Format(time.RFC3339),
		})
		writeJSON(w, 200, map[string]any{"IdentityId": id})
		return true

	case "GetCredentialsForIdentity":
		var req struct {
			IdentityId string            `json:"IdentityId"`
			Logins     map[string]string `json:"Logins"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var rec IdentityRecord
		if !s.get(ctx, sid, acct, reg, kindIdentity, req.IdentityId, &rec) {
			writeErr(w, 404, "ResourceNotFoundException", "Identity not found")
			return true
		}
		var pool IdentityPool
		if !s.get(ctx, sid, acct, reg, kindIdentityPool, rec.IdentityPoolId, &pool) {
			writeErr(w, 404, "ResourceNotFoundException", "Identity pool not found")
			return true
		}
		roleARN := pool.Roles["unauthenticated"]
		if len(req.Logins) == 0 {
			if !pool.AllowUnauthenticatedIdentities {
				writeErr(w, 400, "NotAuthorizedException", "Unauthenticated access is not supported for this identity pool")
				return true
			}
		} else {
			allowedProviders := map[string]bool{}
			for _, prov := range pool.CognitoIdentityProviders {
				if pn, _ := prov["ProviderName"].(string); strings.TrimSpace(pn) != "" {
					allowedProviders[strings.TrimSpace(pn)] = true
				}
			}
			for provider, tok := range req.Logins {
				if strings.TrimSpace(provider) == "" || strings.TrimSpace(tok) == "" {
					writeErr(w, 400, "NotAuthorizedException", "Invalid login provider or empty token")
					return true
				}
				if len(allowedProviders) > 0 && !allowedProviders[strings.TrimSpace(provider)] {
					writeErr(w, 400, "NotAuthorizedException", "Login provider is not configured for this identity pool")
					return true
				}
			}
			if pool.Roles["authenticated"] != "" {
				roleARN = pool.Roles["authenticated"]
			}
		}
		s.mu.RLock()
		assumer := s.assumer
		s.mu.RUnlock()
		exp := float64(time.Now().UTC().Add(time.Hour).Unix())
		if roleARN != "" && assumer != nil {
			if creds, err := assumer(ctx, sid, acct, roleARN, "CognitoIdentityCredentials"); err == nil && creds != nil {
				writeJSON(w, 200, map[string]any{
					"IdentityId": rec.IdentityId,
					"Credentials": map[string]any{
						"AccessKeyId":  creds.AccessKeyID,
						"SecretKey":    creds.SecretAccessKey,
						"SessionToken": creds.SessionToken,
						"Expiration":   exp,
					},
				})
				return true
			}
		}
		writeErr(w, 400, "InvalidIdentityPoolConfigurationException", "No assumable IAM role configured for identity pool")
		return true
	}
	return false
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"__type": code, "message": msg})
}
