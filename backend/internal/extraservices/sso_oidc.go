package extraservices

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindOIDCClient = "sso_oidc_client"
	kindOIDCToken  = "sso_oidc_token"
)

type SSOOIDCService struct {
	store *Store
}

func NewSSOOIDCService(store *Store) *SSOOIDCService { return &SSOOIDCService{store: store} }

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
		exp := time.Now().UTC().Add(24 * time.Hour).Unix()
		rec := map[string]any{"clientId": cid, "clientSecret": sec, "clientIdIssuedAt": time.Now().UTC().Unix(), "clientSecretExpiresAt": exp}
		_ = s.store.Put(ctx, sid, acct, reg, kindOIDCClient, cid, rec)
		writeRESTJSON(w, http.StatusOK, rec)
		return true

	case "StartDeviceAuthorization":
		var req struct {
			StartUrl string `json:"startUrl"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		dc := "dc-" + randHex(12)
		uc := "ARNA-" + randHex(2)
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
		tok := "sso-tok-" + randHex(16)
		_ = s.store.Put(ctx, sid, acct, reg, kindOIDCToken, tok, map[string]any{"accountId": acct, "issuedAt": time.Now().UTC().Unix()})
		writeRESTJSON(w, http.StatusOK, map[string]any{
			"accessToken":  tok,
			"tokenType":    "Bearer",
			"expiresIn":    3600,
			"refreshToken": "sso-ref-" + randHex(12),
		})
		return true

	case "ListAccounts":
		writeRESTJSON(w, http.StatusOK, map[string]any{
			"accountList": []map[string]any{
				{"accountId": acct, "accountName": "Arena Account", "emailAddress": "arena@example.com"},
			},
		})
		return true

	case "ListAccountRoles":
		targetAcct := r.URL.Query().Get("account_id")
		if targetAcct == "" {
			targetAcct = acct
		}
		writeRESTJSON(w, http.StatusOK, map[string]any{
			"roleList": []map[string]any{
				{"roleName": "ArenaAdmin", "accountId": targetAcct},
			},
		})
		return true

	case "GetRoleCredentials":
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
		writeRESTJSON(w, http.StatusOK, map[string]any{})
		return true
	}
	return false
}
