package sts

import (
	"context"
	"encoding/base64"
	"fmt"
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

func TestM8STSOpsAndAccessKeyLifecycle(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "sts-m8.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	ist := iam.NewStore(d)
	ev := iam.NewEvaluator(ist)
	svc := NewService(d, ist, ev)
	ctx := context.Background()
	sid, acct := "s-sts8", "111111111111"

	caller, _ := svc.SeedPrincipal(ctx, sid, acct, "arn:aws:iam::111111111111:role/ArenaAdmin", false)

	// Access key deactivate / reactivate / delete.
	_ = svc.RegisterAccessKey(ctx, sid, acct, "arn:aws:iam::111111111111:user/bob", "AKIABOB1", "SECRETBOB")
	if _, ok := svc.ResolveAccessKey("AKIABOB1"); !ok {
		t.Fatalf("expected active key to resolve")
	}
	svc.SetAccessKeyStatus(ctx, sid, "AKIABOB1", false)
	if _, ok := svc.ResolveAccessKey("AKIABOB1"); ok {
		t.Fatalf("expected inactive key to be rejected")
	}
	svc.SetAccessKeyStatus(ctx, sid, "AKIABOB1", true)
	if _, ok := svc.ResolveAccessKey("AKIABOB1"); !ok {
		t.Fatalf("expected reactivated key to resolve")
	}
	svc.DeleteAccessKey(ctx, sid, "AKIABOB1")
	if _, ok := svc.ResolveAccessKey("AKIABOB1"); ok {
		t.Fatalf("expected deleted key to be rejected")
	}

	// DecodeAuthorizationMessage.
	enc := base64.StdEncoding.EncodeToString([]byte(`{"allowed":false,"action":"s3:PutObject"}`))
	decReq := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(url.Values{"Action": {"DecodeAuthorizationMessage"}, "EncodedMessage": {enc}}.Encode()))
	decReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	decRec := httptest.NewRecorder()
	svc.ServeQuery(decRec, decReq, caller)
	if decRec.Code != 200 || !strings.Contains(decRec.Body.String(), "s3:PutObject") {
		t.Fatalf("DecodeAuthorizationMessage failed: %d %s", decRec.Code, decRec.Body.String())
	}

	// AssumeRoleWithWebIdentity with OIDC provider & condition match.
	oidcARN, _ := ist.CreateOIDCProvider(ctx, sid, acct, "https://token.actions.githubusercontent.com", []string{"sts.amazonaws.com"}, []string{"aa"})
	roleARN, _ := ist.CreateRole(ctx, sid, acct, "GHDeploy", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"Federated": oidcARN},
			Action:    iam.StringOrSlice{"sts:AssumeRoleWithWebIdentity"},
			Condition: map[string]map[string]any{
				"StringEquals": {"token.actions.githubusercontent.com:aud": "sts.amazonaws.com"},
				"StringLike":   {"token.actions.githubusercontent.com:sub": "repo:Fabi0x01/*"},
			},
		}},
	})
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`))
	exp := time.Now().UTC().Add(time.Hour).Unix()
	validPayload := fmt.Sprintf(`{"iss":"https://token.actions.githubusercontent.com","sub":"repo:Fabi0x01/aws-arena:ref:refs/heads/main","aud":"sts.amazonaws.com","exp":%d}`, exp)
	validJWT := hdr + "." + base64.RawURLEncoding.EncodeToString([]byte(validPayload)) + ".sig"
	wiReq := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(url.Values{"Action": {"AssumeRoleWithWebIdentity"}, "RoleArn": {roleARN}, "RoleSessionName": {"gh"}, "WebIdentityToken": {validJWT}}.Encode()))
	wiReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	wiRec := httptest.NewRecorder()
	svc.ServeQuery(wiRec, wiReq, caller)
	if wiRec.Code != 200 || !strings.Contains(wiRec.Body.String(), "assumed-role/GHDeploy/gh") {
		t.Fatalf("AssumeRoleWithWebIdentity failed: %d %s", wiRec.Code, wiRec.Body.String())
	}

	// Negative test: mismatched audience must be denied.
	badAudPayload := fmt.Sprintf(`{"iss":"https://token.actions.githubusercontent.com","sub":"repo:Fabi0x01/aws-arena","aud":"wrong-aud","exp":%d}`, exp)
	badAudJWT := hdr + "." + base64.RawURLEncoding.EncodeToString([]byte(badAudPayload)) + ".sig"
	badReq := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(url.Values{"Action": {"AssumeRoleWithWebIdentity"}, "RoleArn": {roleARN}, "RoleSessionName": {"gh"}, "WebIdentityToken": {badAudJWT}}.Encode()))
	badReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	badRec := httptest.NewRecorder()
	svc.ServeQuery(badRec, badReq, caller)
	if badRec.Code != 403 {
		t.Fatalf("expected 403 for mismatched aud, got %d %s", badRec.Code, badRec.Body.String())
	}

	// Negative test: wrong Federated ARN in trust policy must be denied.
	wrongRoleARN, _ := ist.CreateRole(ctx, sid, acct, "WrongFed", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"Federated": "arn:aws:iam::111111111111:oidc-provider/other.example.com"},
			Action:    iam.StringOrSlice{"sts:AssumeRoleWithWebIdentity"},
		}},
	})
	wfReq := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(url.Values{"Action": {"AssumeRoleWithWebIdentity"}, "RoleArn": {wrongRoleARN}, "RoleSessionName": {"gh"}, "WebIdentityToken": {validJWT}}.Encode()))
	wfReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	wfRec := httptest.NewRecorder()
	svc.ServeQuery(wfRec, wfReq, caller)
	if wfRec.Code != 403 {
		t.Fatalf("expected 403 for wrong Federated ARN, got %d %s", wfRec.Code, wfRec.Body.String())
	}

	// GetFederationToken.
	fedReq := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(url.Values{"Action": {"GetFederationToken"}, "Name": {"cli-user"}}.Encode()))
	fedReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	fedRec := httptest.NewRecorder()
	svc.ServeQuery(fedRec, fedReq, caller)
	if fedRec.Code != 200 || !strings.Contains(fedRec.Body.String(), "federated-user/cli-user") {
		t.Fatalf("GetFederationToken failed: %d %s", fedRec.Code, fedRec.Body.String())
	}
}
