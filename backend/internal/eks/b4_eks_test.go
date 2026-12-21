package eks

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestB4OIDCDiscoveryAndJWKS(t *testing.T) {
	svc := NewService(nil, nil, nil, nil, nil)
	h := svc.OIDCHandler()

	// Discovery document
	req := httptest.NewRequest(http.MethodGet, "/eks-oidc/my-cluster/.well-known/openid-configuration", nil)
	req.Host = "127.0.0.1:4566"
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var doc map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &doc); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if doc["issuer"] != "http://127.0.0.1:4566/eks-oidc/my-cluster" {
		t.Fatalf("unexpected issuer: %v", doc["issuer"])
	}
	if doc["jwks_uri"] != "http://127.0.0.1:4566/eks-oidc/my-cluster/keys.json" {
		t.Fatalf("unexpected jwks_uri: %v", doc["jwks_uri"])
	}

	// JWKS keys.json — stable across calls
	getKID := func() string {
		r := httptest.NewRequest(http.MethodGet, "/eks-oidc/my-cluster/keys.json", nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", w.Code)
		}
		var jwks struct {
			Keys []map[string]string `json:"keys"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &jwks); err != nil || len(jwks.Keys) != 1 {
			t.Fatalf("bad jwks: %v %s", err, w.Body.String())
		}
		if jwks.Keys[0]["kty"] != "RSA" || jwks.Keys[0]["alg"] != "RS256" {
			t.Fatalf("unexpected key metadata: %+v", jwks.Keys[0])
		}
		return jwks.Keys[0]["kid"]
	}
	if getKID() != getKID() {
		t.Fatalf("expected cached JWKS key with stable kid")
	}

	// Pause/Resume no-op without docker client
	if err := svc.PauseSession(context.Background(), "s1"); err != nil {
		t.Fatalf("PauseSession: %v", err)
	}
	if err := svc.ResumeSession(context.Background(), "s1"); err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
}
