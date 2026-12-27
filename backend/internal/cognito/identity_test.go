package cognito

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestCognitoIdentityMintsSTSCredentials(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "cog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	svc := NewIdentityService(d)
	svc.SetRoleAssumer(func(_ context.Context, _, _, roleARN, _ string) (*sts.CallerIdentity, error) {
		return &sts.CallerIdentity{
			AccessKeyID:     "ASIATEST1234567890",
			SecretAccessKey: "secret",
			SessionToken:    "tok-" + roleARN,
		}, nil
	})
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}

	call := func(op string, body map[string]any) (int, map[string]any) {
		raw, _ := json.Marshal(body)
		rr := httptest.NewRecorder()
		p := &gateway.ParsedRequest{Service: "cognito-identity", Operation: op, Region: "us-east-1", RawBody: raw}
		if !svc.HandleAWS(rr, httptest.NewRequest(http.MethodPost, "/", nil), p, caller) {
			t.Fatalf("%s not handled", op)
		}
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return rr.Code, out
	}

	_, pool := call("CreateIdentityPool", map[string]any{"IdentityPoolName": "app-pool", "AllowUnauthenticatedIdentities": true})
	poolID := pool["IdentityPoolId"].(string)
	call("SetIdentityPoolRoles", map[string]any{
		"IdentityPoolId": poolID,
		"Roles": map[string]string{
			"authenticated":   "arn:aws:iam::111111111111:role/AuthRole",
			"unauthenticated": "arn:aws:iam::111111111111:role/UnauthRole",
		},
	})
	_, idResp := call("GetId", map[string]any{"IdentityPoolId": poolID})
	id := idResp["IdentityId"].(string)

	code, creds := call("GetCredentialsForIdentity", map[string]any{"IdentityId": id, "Logins": map[string]string{"cognito-idp.us-east-1.amazonaws.com/pool": "jwt"}})
	if code != 200 {
		t.Fatalf("expected 200, got %d %+v", code, creds)
	}
	c := creds["Credentials"].(map[string]any)
	if c["AccessKeyId"] != "ASIATEST1234567890" || c["SessionToken"] != "tok-arn:aws:iam::111111111111:role/AuthRole" {
		t.Fatalf("unexpected STS creds: %+v", c)
	}

	// Empty login token rejected
	if badCode, _ := call("GetCredentialsForIdentity", map[string]any{"IdentityId": id, "Logins": map[string]string{"cognito-idp.us-east-1.amazonaws.com/pool": "   "}}); badCode != 400 {
		t.Fatalf("expected 400 for blank login token, got %d", badCode)
	}

	// Pool disallowing unauthenticated rejects empty Logins
	_, strictPool := call("CreateIdentityPool", map[string]any{
		"IdentityPoolName":               "strict-pool",
		"AllowUnauthenticatedIdentities": false,
		"CognitoIdentityProviders":       []map[string]any{{"ProviderName": "cognito-idp.us-east-1.amazonaws.com/strict"}},
	})
	strictPoolID := strictPool["IdentityPoolId"].(string)
	call("SetIdentityPoolRoles", map[string]any{
		"IdentityPoolId": strictPoolID,
		"Roles":          map[string]string{"authenticated": "arn:aws:iam::111111111111:role/AuthRole"},
	})
	_, strictIDResp := call("GetId", map[string]any{"IdentityPoolId": strictPoolID, "Logins": map[string]string{"cognito-idp.us-east-1.amazonaws.com/strict": "jwt"}})
	strictID := strictIDResp["IdentityId"].(string)
	if badCode, _ := call("GetCredentialsForIdentity", map[string]any{"IdentityId": strictID}); badCode != 400 {
		t.Fatalf("expected 400 for unauthenticated call on strict pool, got %d", badCode)
	}
	if badCode, _ := call("GetCredentialsForIdentity", map[string]any{"IdentityId": strictID, "Logins": map[string]string{"evil.example.com": "jwt"}}); badCode != 400 {
		t.Fatalf("expected 400 for unconfigured login provider, got %d", badCode)
	}
}
