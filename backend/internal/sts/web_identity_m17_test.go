package sts

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
)

func makeJWT(t *testing.T, header, payload map[string]any, priv *rsa.PrivateKey) string {
	t.Helper()
	hb, _ := json.Marshal(header)
	pb, _ := json.Marshal(payload)
	msg := base64.RawURLEncoding.EncodeToString(hb) + "." + base64.RawURLEncoding.EncodeToString(pb)
	if priv == nil {
		return msg + ".sig"
	}
	sum := sha256.Sum256([]byte(msg))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatalf("rsa.SignPKCS1v15: %v", err)
	}
	return msg + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestM17WebIdentityHardeningAndRS256(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "sts-wi-m17.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	ist := iam.NewStore(d)
	ev := iam.NewEvaluator(ist)
	svc := NewService(d, ist, ev)
	ctx := context.Background()
	sid, acct := "s-wi17", "111111111111"
	caller := &CallerIdentity{SessionID: sid, AccountID: acct}

	// Register HTTPS OIDC provider and an HTTP OIDC provider.
	oidcHTTPS, err := ist.CreateOIDCProvider(ctx, sid, acct, "https://token.example.com", []string{"sts.amazonaws.com"}, []string{"aa"})
	if err != nil {
		t.Fatalf("CreateOIDCProvider https: %v", err)
	}
	oidcHTTP, err := ist.CreateOIDCProvider(ctx, sid, acct, "http://insecure.example.com", []string{"sts.amazonaws.com"}, []string{"aa"})
	if err != nil {
		t.Fatalf("CreateOIDCProvider http: %v", err)
	}
	roleHTTPS, _ := ist.CreateRole(ctx, sid, acct, "FedHTTPS", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"Federated": oidcHTTPS},
			Action:    iam.StringOrSlice{"sts:AssumeRoleWithWebIdentity"},
		}},
	})
	roleHTTP, _ := ist.CreateRole(ctx, sid, acct, "FedHTTP", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"Federated": oidcHTTP},
			Action:    iam.StringOrSlice{"sts:AssumeRoleWithWebIdentity"},
		}},
	})

	callWI := func(roleARN, sessName, token string) *httptest.ResponseRecorder {
		form := url.Values{
			"Action":           {"AssumeRoleWithWebIdentity"},
			"RoleArn":          {roleARN},
			"RoleSessionName":  {sessName},
			"WebIdentityToken": {token},
		}.Encode()
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		svc.ServeQuery(rec, req, caller)
		return rec
	}

	now := time.Now().UTC().Unix()

	// 1. http:// issuer MUST be rejected (400).
	httpTok := makeJWT(t, map[string]any{"alg": "none"}, map[string]any{
		"iss": "http://insecure.example.com", "sub": "u", "aud": "sts.amazonaws.com", "exp": now + 3600,
	}, nil)
	if rec := callWI(roleHTTP, "ok-session", httpTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for http:// issuer, got %d %s", rec.Code, rec.Body.String())
	}

	// 2. Future nbf (> 60s skew) MUST be rejected (403).
	nbfTok := makeJWT(t, map[string]any{"alg": "none"}, map[string]any{
		"iss": "https://token.example.com", "sub": "u", "aud": "sts.amazonaws.com",
		"nbf": now + 600, "exp": now + 3600,
	}, nil)
	if rec := callWI(roleHTTPS, "ok-session", nbfTok); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for future nbf, got %d %s", rec.Code, rec.Body.String())
	}

	// 3. Future iat (> 60s skew) MUST be rejected (403).
	iatTok := makeJWT(t, map[string]any{"alg": "none"}, map[string]any{
		"iss": "https://token.example.com", "sub": "u", "aud": "sts.amazonaws.com",
		"iat": now + 600, "exp": now + 3600,
	}, nil)
	if rec := callWI(roleHTTPS, "ok-session", iatTok); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for future iat, got %d %s", rec.Code, rec.Body.String())
	}

	// 4. Invalid RoleSessionName rejected (400).
	validUnsigned := makeJWT(t, map[string]any{"alg": "none"}, map[string]any{
		"iss": "https://token.example.com", "sub": "u", "aud": "sts.amazonaws.com", "exp": now + 3600,
	}, nil)
	for _, badName := range []string{"a", "bad space", "bad/slash", strings.Repeat("a", 65)} {
		if rec := callWI(roleHTTPS, badName, validUnsigned); rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for invalid RoleSessionName %q, got %d %s", badName, rec.Code, rec.Body.String())
		}
	}

	// 5. RS256 verification when public key is registered on the OIDC provider.
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	pubDER, _ := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	pubPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}))
	if err := ist.SetOIDCPublicKeyPEM(ctx, sid, oidcHTTPS, pubPEM); err != nil {
		t.Fatalf("SetOIDCPublicKeyPEM: %v", err)
	}

	signed := makeJWT(t, map[string]any{"alg": "RS256", "typ": "JWT"}, map[string]any{
		"iss": "https://token.example.com", "sub": "ci", "aud": "sts.amazonaws.com",
		"iat": now - 10, "nbf": now - 10, "exp": now + 3600,
	}, priv)
	if rec := callWI(roleHTTPS, "ci-session", signed); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid RS256 JWT, got %d %s", rec.Code, rec.Body.String())
	}

	// Tampered signature MUST be rejected (403).
	parts := strings.Split(signed, ".")
	tamperedSig := "AAAA" + parts[2][4:]
	if tamperedSig == parts[2] {
		tamperedSig = "BBBB" + parts[2][4:]
	}
	if rec := callWI(roleHTTPS, "ci-session", parts[0]+"."+parts[1]+"."+tamperedSig); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for tampered RS256 signature, got %d %s", rec.Code, rec.Body.String())
	}
	// alg:none downgrade when public key is registered MUST be rejected (403).
	if rec := callWI(roleHTTPS, "ci-session", validUnsigned); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for alg:none downgrade with registered key, got %d %s", rec.Code, rec.Body.String())
	}

	// 6. Suspended target account rejected in AssumeRole & AssumeRoleWithWebIdentity.
	svc.SetAccountValidator(func(_ context.Context, _, a string) bool {
		return a != acct
	})
	if _, err := svc.AssumeRoleInternal(ctx, caller, roleHTTPS, "s1", "", "", 3600); err == nil {
		t.Fatalf("expected AssumeRoleInternal rejected when target account inactive")
	}
	if rec := callWI(roleHTTPS, "ci-session", signed); rec.Code != http.StatusForbidden {
		t.Fatalf("expected AssumeRoleWithWebIdentity 403 when target account inactive, got %d %s", rec.Code, rec.Body.String())
	}
}
