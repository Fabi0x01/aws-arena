package sts

import (
	"context"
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

func TestSTSAssumeRoleEnforcesTrustAndExternalId(t *testing.T) {
	storeDB, err := db.Open(filepath.Join(t.TempDir(), "sts.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer storeDB.Close()

	iamStore := iam.NewStore(storeDB)
	eval := iam.NewEvaluator(iamStore)
	svc := NewService(storeDB, iamStore, eval)

	ctx := context.Background()
	sid := "s-sts"
	caller, err := svc.SeedPrincipal(ctx, sid, "111111111111", "arn:aws:iam::111111111111:user/bob", false)
	if err != nil {
		t.Fatalf("SeedPrincipal: %v", err)
	}

	roleARN, _ := iamStore.CreateRole(ctx, sid, "111111111111", "TargetRole", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"AWS": caller.PrincipalARN},
			Action:    iam.StringOrSlice{"sts:AssumeRole"},
			Condition: map[string]map[string]any{
				"StringEquals": {"sts:ExternalId": "ext-999"},
			},
		}},
	})
	eval.Invalidate(sid)

	callAssume := func(extID string) *httptest.ResponseRecorder {
		form := url.Values{
			"Action":          {"AssumeRole"},
			"RoleArn":         {roleARN},
			"RoleSessionName": {"test-sess"},
			"ExternalId":      {extID},
		}
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		if !svc.ServeQuery(rec, req, caller) {
			t.Fatalf("expected ServeQuery to handle AssumeRole")
		}
		return rec
	}

	badRec := callAssume("wrong-ext")
	if badRec.Code != http.StatusForbidden || !strings.Contains(badRec.Body.String(), "AccessDenied") {
		t.Fatalf("expected 403 AccessDenied for wrong ExternalId, got %d: %s", badRec.Code, badRec.Body.String())
	}

	okRec := callAssume("ext-999")
	if okRec.Code != http.StatusOK || !strings.Contains(okRec.Body.String(), "<AccessKeyId>ASIA") {
		t.Fatalf("expected 200 with ASIA temp key, got %d: %s", okRec.Code, okRec.Body.String())
	}

	// Extract AccessKeyId and verify ResolveAccessKey works and honors expiration.
	body := okRec.Body.String()
	start := strings.Index(body, "<AccessKeyId>") + len("<AccessKeyId>")
	end := strings.Index(body, "</AccessKeyId>")
	ak := body[start:end]

	resolved, ok := svc.ResolveAccessKey(ak)
	if !ok || !strings.Contains(resolved.PrincipalARN, "assumed-role/TargetRole/test-sess") {
		t.Fatalf("expected resolved assumed role, got ok=%v id=%+v", ok, resolved)
	}

	svc.SetExpiryForTest(ak, time.Now().Add(-time.Minute))
	if _, ok := svc.ResolveAccessKey(ak); ok {
		t.Fatalf("expected expired access key to fail ResolveAccessKey")
	}
}

func TestSTSPurgeSessionEscapesXMLAndClampsSessionToken(t *testing.T) {
	storeDB, err := db.Open(filepath.Join(t.TempDir(), "sts2.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer storeDB.Close()

	iamStore := iam.NewStore(storeDB)
	eval := iam.NewEvaluator(iamStore)
	svc := NewService(storeDB, iamStore, eval)
	ctx := context.Background()

	caller, _ := svc.SeedPrincipal(ctx, "s-a", "111111111111", "arn:aws:iam::111111111111:user/alice", false)
	caller.SessionPolicy = &iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"s3:GetObject"}, Resource: iam.StringOrSlice{"*"}}},
	}
	_, _ = iamStore.CreateRole(ctx, "s-a", "111111111111", "EscRole", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"AWS": caller.PrincipalARN}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
	})
	eval.Invalidate("s-a")

	// Special XML chars in RoleSessionName must be escaped.
	form := url.Values{
		"Action":          {"AssumeRole"},
		"RoleArn":         {"arn:aws:iam::111111111111:role/EscRole"},
		"RoleSessionName": {"a<b>&c"},
	}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	svc.ServeQuery(rec, req, caller)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "a&lt;b&gt;&amp;c") {
		t.Fatalf("expected XML-escaped RoleSessionName, got %d: %s", rec.Code, rec.Body.String())
	}

	// GetSessionToken preserves SessionPolicy and clamps huge DurationSeconds.
	stForm := url.Values{"Action": {"GetSessionToken"}, "DurationSeconds": {"999999999999"}}
	stReq := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(stForm.Encode()))
	stReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	stRec := httptest.NewRecorder()
	svc.ServeQuery(stRec, stReq, caller)
	if stRec.Code != http.StatusOK {
		t.Fatalf("expected 200 GetSessionToken, got %d: %s", stRec.Code, stRec.Body.String())
	}
	body := stRec.Body.String()
	akStart := strings.Index(body, "<AccessKeyId>") + len("<AccessKeyId>")
	ak := body[akStart:strings.Index(body, "</AccessKeyId>")]
	tokID, ok := svc.ResolveAccessKey(ak)
	if !ok || tokID.SessionPolicy == nil {
		t.Fatalf("expected SessionToken to preserve SessionPolicy, got ok=%v id=%+v", ok, tokID)
	}
	if time.Until(tokID.ExpiresAt) > 129601*time.Second {
		t.Fatalf("expected DurationSeconds clamped to <=129600s, got %v", time.Until(tokID.ExpiresAt))
	}

	// PurgeSession invalidates all keys for s-a.
	svc.PurgeSession("s-a")
	if _, ok := svc.ResolveAccessKey(caller.AccessKeyID); ok {
		t.Fatalf("expected caller key purged")
	}
	if _, ok := svc.ResolveAccessKey(ak); ok {
		t.Fatalf("expected session token purged")
	}
}

func TestSTSAssumeRoleCrossAccountRootTrust(t *testing.T) {
	storeDB, err := db.Open(filepath.Join(t.TempDir(), "sts-xacct.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer storeDB.Close()

	iamStore := iam.NewStore(storeDB)
	eval := iam.NewEvaluator(iamStore)
	svc := NewService(storeDB, iamStore, eval)
	ctx := context.Background()
	sid := "s-xacct"

	caller, err := svc.SeedPrincipal(ctx, sid, "111111111111", "arn:aws:iam::111111111111:role/ArenaAdmin", false)
	if err != nil {
		t.Fatalf("SeedPrincipal: %v", err)
	}
	roleARN, _ := iamStore.CreateRole(ctx, sid, "222222222222", "AuditReadRole", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect: "Allow", Principal: map[string]any{"AWS": "arn:aws:iam::111111111111:root"}, Action: iam.StringOrSlice{"sts:AssumeRole"},
		}},
	})
	eval.Invalidate(sid)

	assumed, err := svc.AssumeRoleInternal(ctx, caller, roleARN, "audit", "", "", 3600)
	if err != nil || assumed.AccountID != "222222222222" {
		t.Fatalf("expected cross-account :root trust to allow ArenaAdmin, got err=%v id=%+v", err, assumed)
	}
}
