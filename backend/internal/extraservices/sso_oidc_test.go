package extraservices

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestSSOOIDCDeviceFlowAndRoleAssumer(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "sso-oidc.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer d.Close()

	svc := NewSSOOIDCService(NewStore(d))
	svc.SetAccountLister(func(_ context.Context, _ string) []SSOAccountInfo {
		return []SSOAccountInfo{{AccountID: "222222222222", AccountName: "Prod", EmailAddress: "prod@example.com"}}
	})
	svc.SetRoleLister(func(_ context.Context, _, targetAcct string) []SSORoleInfo {
		return []SSORoleInfo{{RoleName: "AWSReservedSSO_Admin", AccountID: targetAcct}}
	})
	svc.SetRoleAssumer(func(_ context.Context, _, targetAcct, roleName string) (*sts.CallerIdentity, error) {
		return &sts.CallerIdentity{
			AccountID:       targetAcct,
			AccessKeyID:     "ASIAREALTESTKEY1234",
			SecretAccessKey: "real-secret-value",
			SessionToken:    "real-session-token-" + roleName,
			ExpiresAt:       time.Now().UTC().Add(time.Hour),
		}, nil
	})

	caller := &sts.CallerIdentity{SessionID: "sess-sso", AccountID: "111111111111"}
	call := func(service, op, target, body, bearer string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
		if bearer != "" {
			req.Header.Set("x-amz-sso_bearer_token", bearer)
		}
		rr := httptest.NewRecorder()
		p := &gateway.ParsedRequest{
			Service:   service,
			Operation: op,
			Region:    "us-east-1",
			RawBody:   []byte(body),
		}
		if !svc.HandleAWS(rr, req, p, caller) {
			t.Fatalf("unhandled op %s/%s", service, op)
		}
		return rr
	}

	// Start device authorization
	da := call("sso-oidc", "StartDeviceAuthorization", "/device_authorization", `{"clientId":"c1","startUrl":"https://sso.local"}`, "")
	if da.Code != http.StatusOK {
		t.Fatalf("StartDeviceAuthorization: %d %s", da.Code, da.Body.String())
	}
	var daResp struct {
		DeviceCode string `json:"deviceCode"`
	}
	_ = json.Unmarshal(da.Body.Bytes(), &daResp)
	if daResp.DeviceCode == "" {
		t.Fatal("expected deviceCode")
	}

	// Bad device code rejected
	bad := call("sso-oidc", "CreateToken", "/token", `{"clientId":"c1","deviceCode":"dc-invalid"}`, "")
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid deviceCode, got %d %s", bad.Code, bad.Body.String())
	}

	// Valid device code returns token
	tokRR := call("sso-oidc", "CreateToken", "/token", `{"clientId":"c1","deviceCode":"`+daResp.DeviceCode+`"}`, "")
	if tokRR.Code != http.StatusOK {
		t.Fatalf("CreateToken: %d %s", tokRR.Code, tokRR.Body.String())
	}
	var tokResp struct {
		AccessToken string `json:"accessToken"`
	}
	_ = json.Unmarshal(tokRR.Body.Bytes(), &tokResp)
	if tokResp.AccessToken == "" {
		t.Fatal("expected accessToken")
	}

	// GetRoleCredentials uses injected STS role assumer
	credsRR := call("sso", "GetRoleCredentials", "/federation/credentials?account_id=222222222222&role_name=AWSReservedSSO_Admin", "", tokResp.AccessToken)
	if credsRR.Code != http.StatusOK || !strings.Contains(credsRR.Body.String(), "ASIAREALTESTKEY1234") {
		t.Fatalf("GetRoleCredentials unexpected: %d %s", credsRR.Code, credsRR.Body.String())
	}

	// Logout invalidates token
	if lo := call("sso", "Logout", "/logout", "", tokResp.AccessToken); lo.Code != http.StatusOK {
		t.Fatalf("Logout failed: %d %s", lo.Code, lo.Body.String())
	}
	after := call("sso", "GetRoleCredentials", "/federation/credentials?account_id=222222222222&role_name=AWSReservedSSO_Admin", "", tokResp.AccessToken)
	if after.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after Logout, got %d %s", after.Code, after.Body.String())
	}

	// Missing bearer token fails closed (401)
	if noTok := call("sso", "ListAccounts", "/assignment/accounts", "", ""); noTok.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for missing bearer on ListAccounts, got %d", noTok.Code)
	}
	if noTok := call("sso", "ListAccountRoles", "/assignment/roles", "", ""); noTok.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for missing bearer on ListAccountRoles, got %d", noTok.Code)
	}
	if noTok := call("sso", "GetRoleCredentials", "/federation/credentials", "", ""); noTok.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for missing bearer on GetRoleCredentials, got %d", noTok.Code)
	}

	// Valid token with failing or nil roleAssumer fails closed (403, no fake ASIA creds)
	da2 := call("sso-oidc", "StartDeviceAuthorization", "/device_authorization", `{"clientId":"c1","startUrl":"https://sso.local"}`, "")
	var da2Resp struct {
		DeviceCode string `json:"deviceCode"`
	}
	_ = json.Unmarshal(da2.Body.Bytes(), &da2Resp)
	tok2 := call("sso-oidc", "CreateToken", "/token", `{"clientId":"c1","deviceCode":"`+da2Resp.DeviceCode+`"}`, "")
	var tok2Resp struct {
		AccessToken string `json:"accessToken"`
	}
	_ = json.Unmarshal(tok2.Body.Bytes(), &tok2Resp)

	svc.SetRoleAssumer(nil)
	if denied := call("sso", "GetRoleCredentials", "/federation/credentials?account_id=222222222222&role_name=Admin", "", tok2Resp.AccessToken); denied.Code != http.StatusForbidden || strings.Contains(denied.Body.String(), "ASIA") {
		t.Fatalf("expected 403 without fake creds when roleAssumer is nil, got %d %s", denied.Code, denied.Body.String())
	}
	svc.SetRoleAssumer(func(_ context.Context, _, _, _ string) (*sts.CallerIdentity, error) {
		return nil, context.DeadlineExceeded
	})
	if denied := call("sso", "GetRoleCredentials", "/federation/credentials?account_id=222222222222&role_name=Admin", "", tok2Resp.AccessToken); denied.Code != http.StatusForbidden || strings.Contains(denied.Body.String(), "ASIA") {
		t.Fatalf("expected 403 without fake creds when roleAssumer fails, got %d %s", denied.Code, denied.Body.String())
	}
}
