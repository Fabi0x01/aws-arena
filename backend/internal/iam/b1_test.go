package iam

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

func TestIAMB1BoundaryVsDirectResourcePolicyAndUserBoundary(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	store := NewStore(d)
	eval := NewEvaluator(store)
	svc := NewService(store, eval)

	sid, acct := "sess-iam-b1", "111111111111"
	userARN, _ := store.CreateUser(ctx, sid, acct, "alice")
	boundARN := "arn:aws:iam::111111111111:policy/OnlyReadLogs"
	_, _ = store.CreatePolicy(ctx, sid, acct, "OnlyReadLogs", PolicyDoc{
		Version:   "2012-10-17",
		Statement: []Statement{{Effect: "Allow", Action: StringOrSlice{"logs:GetLogEvents"}, Resource: StringOrSlice{"*"}}},
	})
	_ = store.PutInlinePolicy(ctx, sid, userARN, "AdminAll", PolicyDoc{
		Version:   "2012-10-17",
		Statement: []Statement{{Effect: "Allow", Action: StringOrSlice{"*"}, Resource: StringOrSlice{"*"}}},
	})

	// PutUserPermissionsBoundary via API.
	form := url.Values{"Action": {"PutUserPermissionsBoundary"}, "UserName": {"alice"}, "PermissionsBoundary": {boundARN}}.Encode()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Arena-Session", sid)
	rec := httptest.NewRecorder()
	if !svc.ServeQuery(rec, req, acct, "arn:aws:iam::"+acct+":root") || rec.Code != 200 {
		t.Fatalf("PutUserPermissionsBoundary failed: %d %s", rec.Code, rec.Body.String())
	}

	// Identity-only s3:GetObject must be blocked by boundary.
	dec := eval.Evaluate(ctx, sid, EvalRequest{
		AccountID: acct, PrincipalARN: userARN, Action: "s3:GetObject", Resource: "arn:aws:s3:::private-bkt/obj",
	})
	if dec.Allowed || dec.MatchedSource != "boundary_deny" {
		t.Fatalf("expected boundary_deny, got %+v", dec)
	}

	// Same-account direct resource policy MUST allow even when boundary omits s3:GetObject.
	_ = store.SetResourcePolicy(ctx, sid, "arn:aws:s3::"+acct+":direct-bkt", PolicyDoc{
		Version: "2012-10-17",
		Statement: []Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"AWS": userARN},
			Action:    StringOrSlice{"s3:GetObject"},
			Resource:  StringOrSlice{"arn:aws:s3:::direct-bkt/*"},
		}},
	})
	eval.Invalidate(sid)
	dec = eval.Evaluate(ctx, sid, EvalRequest{
		AccountID: acct, PrincipalARN: userARN, Action: "s3:GetObject", Resource: "arn:aws:s3:::direct-bkt/obj",
	})
	if !dec.Allowed || dec.MatchedSource != "resource_policy" {
		t.Fatalf("expected direct same-account resource policy to allow past boundary, got %+v", dec)
	}

	// aws:CurrentTime / aws:EpochTime must be populated by default.
	vars := buildVars(EvalRequest{PrincipalARN: userARN}, nil)
	if vars["aws:currenttime"] == "" || vars["aws:epochtime"] == "" {
		t.Fatalf("expected default aws:currenttime and aws:epochtime vars, got %+v", vars)
	}

	// DeleteUserPermissionsBoundary via API restores s3:GetObject via identity policy.
	form = url.Values{"Action": {"DeleteUserPermissionsBoundary"}, "UserName": {"alice"}}.Encode()
	req = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Arena-Session", sid)
	rec = httptest.NewRecorder()
	if !svc.ServeQuery(rec, req, acct, "arn:aws:iam::"+acct+":root") || rec.Code != 200 {
		t.Fatalf("DeleteUserPermissionsBoundary failed: %d %s", rec.Code, rec.Body.String())
	}
	dec = eval.Evaluate(ctx, sid, EvalRequest{
		AccountID: acct, PrincipalARN: userARN, Action: "s3:GetObject", Resource: "arn:aws:s3:::private-bkt/obj",
	})
	if !dec.Allowed {
		t.Fatalf("expected allow after removing user boundary, got %+v", dec)
	}
}
