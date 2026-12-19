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
