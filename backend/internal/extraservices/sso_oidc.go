package extraservices

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindOIDCClient     = "sso_oidc_client"
	kindOIDCDeviceCode = "sso_oidc_device_code"
	kindOIDCToken      = "sso_oidc_token"
)

// SSOAccountInfo describes an account visible in the IAM Identity Center portal.
type SSOAccountInfo struct {
	AccountID    string `json:"accountId"`
	AccountName  string `json:"accountName"`
	EmailAddress string `json:"emailAddress"`
}

// SSORoleInfo describes an account role/permission set assignable in the portal.
type SSORoleInfo struct {
	RoleName  string `json:"roleName"`
	AccountID string `json:"accountId"`
}

// SSOAccountLister returns accounts assigned in the session (from Organizations).
type SSOAccountLister func(ctx context.Context, sid string) []SSOAccountInfo

// SSORoleLister returns provisioned roles/permission sets for targetAcct.
type SSORoleLister func(ctx context.Context, sid, targetAcct string) []SSORoleInfo

// SSORoleAssumer assumes a provisioned SSO role via STS and returns real gateway-valid credentials.
type SSORoleAssumer func(ctx context.Context, sid, targetAcct, roleName string) (*sts.CallerIdentity, error)

type SSOOIDCService struct {
	store         *Store
	mu            sync.RWMutex
	accountLister SSOAccountLister
	roleLister    SSORoleLister
	roleAssumer   SSORoleAssumer
}

func NewSSOOIDCService(store *Store) *SSOOIDCService { return &SSOOIDCService{store: store} }

func (s *SSOOIDCService) SetAccountLister(fn SSOAccountLister) {
	s.mu.Lock()
	s.accountLister = fn
	s.mu.Unlock()
}

func (s *SSOOIDCService) SetRoleLister(fn SSORoleLister) {
	s.mu.Lock()
	s.roleLister = fn
	s.mu.Unlock()
}

func (s *SSOOIDCService) SetRoleAssumer(fn SSORoleAssumer) {
	s.mu.Lock()
	s.roleAssumer = fn
	s.mu.Unlock()
}

func (s *SSOOIDCService) validateBearerIfPresent(ctx context.Context, sid, acct, reg string, r *http.Request) bool {
	tok := strings.TrimSpace(r.Header.Get("x-amz-sso_bearer_token"))
	if tok == "" {
		return true
	}
	var rec map[string]any
	if ok, err := s.store.Get(ctx, sid, acct, reg, kindOIDCToken, tok, &rec); err != nil || !ok {
		return false
	}
	if exp, ok := rec["expiresAt"].(float64); ok && int64(exp) > 0 && time.Now().UTC().Unix() > int64(exp) {
		return false
	}
	return true
}

// HandleAWS handles both sso-oidc and portal.sso (aws sso login flow).
func (s *SSOOIDCService) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || s.store == nil {
		return false
	}
	ctx := r.Context()
	sid, acct, reg := caller.SessionID, caller.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}

	switch p.Operation {
	case "RegisterClient":
		var req struct {
			ClientName string `json:"clientName"`
			ClientType string `json:"clientType"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		cid := "client-" + randHex(8)
		sec := randHex(16)
		now := time.Now().UTC().Unix()
		exp := time.Now().UTC().Add(24 * time.Hour).Unix()
		rec := map[string]any{
			"clientId":              cid,
			"clientSecret":          sec,
			"clientIdIssuedAt":      now,
			"clientSecretExpiresAt": exp,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindOIDCClient, cid, rec)
		writeRESTJSON(w, http.StatusOK, rec)
		return true

	case "StartDeviceAuthorization":
		var req struct {
			ClientId     string `json:"clientId"`
			ClientSecret string `json:"clientSecret"`
			StartUrl     string `json:"startUrl"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		dc := "dc-" + randHex(12)
		uc := "ARNA-" + randHex(2)
		_ = s.store.Put(ctx, sid, acct, reg, kindOIDCDeviceCode, dc, map[string]any{
			"deviceCode": dc,
			"userCode":   uc,
			"clientId":   req.ClientId,
			"startUrl":   req.StartUrl,
			"expiresAt":  time.Now().UTC().Add(10 * time.Minute).Unix(),
			"approved":   true,
		})
		writeRESTJSON(w, http.StatusOK, map[string]any{
			"deviceCode":              dc,
			"userCode":                uc,
			"verificationUri":         req.StartUrl,
			"verificationUriComplete": req.StartUrl + "?user_code=" + uc,
			"expiresIn":               600,
			"interval":                1,
		})
		return true

	case "CreateToken":
		var req struct {
			ClientId     string `json:"clientId"`
			ClientSecret string `json:"clientSecret"`
			GrantType    string `json:"grantType"`
			DeviceCode   string `json:"deviceCode"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.DeviceCode != "" {
			var dcRec map[string]any
			if ok, err := s.store.Get(ctx, sid, acct, reg, kindOIDCDeviceCode, req.DeviceCode, &dcRec); err != nil || !ok {
				writeRESTJSON(w, http.StatusBadRequest, map[string]any{
					"error":             "invalid_grant",
					"error_description": "Invalid or expired device code",
				})
				return true
			}
		}
		tok := "sso-tok-" + randHex(16)
		exp := time.Now().UTC().Add(time.Hour).Unix()
		_ = s.store.Put(ctx, sid, acct, reg, kindOIDCToken, tok, map[string]any{
			"accountId": acct,
			"clientId":  req.ClientId,
			"issuedAt":  time.Now().UTC().Unix(),
			"expiresAt": exp,
		})
		writeRESTJSON(w, http.StatusOK, map[string]any{
			"accessToken":  tok,
			"tokenType":    "Bearer",
			"expiresIn":    3600,
			"refreshToken": "sso-ref-" + randHex(12),
		})
		return true

	case "ListAccounts":
		if !s.validateBearerIfPresent(ctx, sid, acct, reg, r) {
			writeRESTJSON(w, http.StatusUnauthorized, map[string]any{"message": "Invalid or expired SSO bearer token"})
			return true
		}
		s.mu.RLock()
		lister := s.accountLister
		s.mu.RUnlock()
		if lister != nil {
			if accts := lister(ctx, sid); len(accts) > 0 {
				writeRESTJSON(w, http.StatusOK, map[string]any{"accountList": accts})
				return true
			}
		}
		writeRESTJSON(w, http.StatusOK, map[string]any{
			"accountList": []SSOAccountInfo{
				{AccountID: acct, AccountName: "Arena Account", EmailAddress: "arena@example.com"},
			},
		})
		return true

	case "ListAccountRoles":
		if !s.validateBearerIfPresent(ctx, sid, acct, reg, r) {
			writeRESTJSON(w, http.StatusUnauthorized, map[string]any{"message": "Invalid or expired SSO bearer token"})
			return true
		}
		targetAcct := r.URL.Query().Get("account_id")
		if targetAcct == "" {
			targetAcct = acct
		}
		s.mu.RLock()
		lister := s.roleLister
		s.mu.RUnlock()
		if lister != nil {
			if roles := lister(ctx, sid, targetAcct); len(roles) > 0 {
				writeRESTJSON(w, http.StatusOK, map[string]any{"roleList": roles})
				return true
			}
		}
		writeRESTJSON(w, http.StatusOK, map[string]any{
			"roleList": []SSORoleInfo{
				{RoleName: "ArenaAdmin", AccountID: targetAcct},
			},
		})
		return true

	case "GetRoleCredentials":
		if !s.validateBearerIfPresent(ctx, sid, acct, reg, r) {
			writeRESTJSON(w, http.StatusUnauthorized, map[string]any{"message": "Invalid or expired SSO bearer token"})
			return true
		}
		targetAcct := strings.TrimSpace(r.URL.Query().Get("account_id"))
		if targetAcct == "" {
			targetAcct = acct
		}
		roleName := strings.TrimSpace(r.URL.Query().Get("role_name"))
		if roleName == "" {
			roleName = "ArenaAdmin"
		}
		s.mu.RLock()
		assumer := s.roleAssumer
		s.mu.RUnlock()
		if assumer != nil {
			if id, err := assumer(ctx, sid, targetAcct, roleName); err == nil && id != nil {
				expMs := id.ExpiresAt.UnixMilli()
				if expMs <= 0 {
					expMs = time.Now().UTC().Add(time.Hour).UnixMilli()
				}
				writeRESTJSON(w, http.StatusOK, map[string]any{
					"roleCredentials": map[string]any{
						"accessKeyId":     id.AccessKeyID,
						"secretAccessKey": id.SecretAccessKey,
						"sessionToken":    id.SessionToken,
						"expiration":      expMs,
					},
				})
				return true
			}
		}
		nowMs := time.Now().UTC().Add(time.Hour).UnixMilli()
		writeRESTJSON(w, http.StatusOK, map[string]any{
			"roleCredentials": map[string]any{
				"accessKeyId":     "ASIA" + randHex(8),
				"secretAccessKey": randHex(20),
				"sessionToken":    "arena-sso-" + randHex(16),
				"expiration":      nowMs,
			},
		})
		return true

	case "Logout":
		if tok := strings.TrimSpace(r.Header.Get("x-amz-sso_bearer_token")); tok != "" {
			_ = s.store.Delete(ctx, sid, acct, reg, kindOIDCToken, tok)
		}
		writeRESTJSON(w, http.StatusOK, map[string]any{})
		return true
	}
	return false
}
