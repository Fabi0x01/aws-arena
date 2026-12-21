package extraservices

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestB6ExtraServicesEndToEnd(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "extra.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	st := NewStore(d)
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "123456789012"}

	// SSO OIDC + Portal login flow
	ssoSvc := NewSSOOIDCService(st)
	call := func(h gateway.ServiceHandler, svc, op, path, body string) string {
		rr := httptest.NewRecorder()
		h.HandleAWS(rr, httptest.NewRequest(http.MethodPost, path, nil), &gateway.ParsedRequest{Service: svc, Operation: op, Region: "us-east-1", RawBody: []byte(body)}, caller)
		if rr.Code != http.StatusOK && rr.Code != http.StatusCreated {
			t.Fatalf("%s.%s failed: %d %s", svc, op, rr.Code, rr.Body.String())
		}
		return rr.Body.String()
	}
	call(ssoSvc, "sso-oidc", "RegisterClient", "/client/register", `{"clientName":"cli","clientType":"public"}`)
	if out := call(ssoSvc, "sso-oidc", "CreateToken", "/token", `{}`); !strings.Contains(out, "accessToken") {
		t.Fatalf("expected accessToken: %s", out)
	}
	if out := call(ssoSvc, "portal.sso", "GetRoleCredentials", "/federation/credentials", `{}`); !strings.Contains(out, "ASIA") {
		t.Fatalf("expected ASIA creds: %s", out)
	}

	// ACM-PCA real self-signed X.509 cert (delegated services cognito-identity, appconfigdata,
	// accessanalyzer, network-firewall, and dms now proxy directly to Floci).
	svc := NewService(st)
	caOut := call(svc, "acm-pca", "CreateCertificateAuthority", "/", `{"CertificateAuthorityType":"ROOT"}`)
	var caResp struct{ CertificateAuthorityArn string }
	_ = json.Unmarshal([]byte(caOut), &caResp)
	certOut := call(svc, "acm-pca", "IssueCertificate", "/", `{"CertificateAuthorityArn":"`+caResp.CertificateAuthorityArn+`"}`)
	var certResp struct{ CertificateArn string }
	_ = json.Unmarshal([]byte(certOut), &certResp)
	if pemOut := call(svc, "acm-pca", "GetCertificate", "/", `{"CertificateArn":"`+certResp.CertificateArn+`"}`); !strings.Contains(pemOut, "BEGIN CERTIFICATE") {
		t.Fatalf("acm-pca missing PEM cert: %s", pemOut)
	}
	// Organizations RCP evaluator
	if EvaluateRCP(`{"Statement":[{"Effect":"Deny","Action":"s3:DeleteBucket"}]}`, "s3:DeleteBucket") {
		t.Fatal("expected RCP deny")
	}
	if !EvaluateRCP(`{"Statement":[{"Effect":"Deny","Action":"s3:DeleteBucket"}]}`, "s3:GetObject") {
		t.Fatal("expected RCP allow")
	}
}
