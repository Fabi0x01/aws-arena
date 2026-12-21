package sts

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
)

func TestGetFederationTokenWithoutPolicyImplicitlyDenies(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	ist := iam.NewStore(d)
	eval := iam.NewEvaluator(ist)
	svc := NewService(d, ist, eval)

	sid, acct := "s-fed-b1", "111111111111"
	userARN, _ := ist.CreateUser(ctx, sid, acct, "dev")
	_ = ist.PutInlinePolicy(ctx, sid, userARN, "Admin", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	caller, _ := svc.SeedPrincipal(ctx, sid, acct, userARN, false)

	form := url.Values{"Action": {"GetFederationToken"}, "Name": {"no-pol"}}.Encode()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	if !svc.ServeQuery(rec, req, caller) || rec.Code != 200 {
		t.Fatalf("GetFederationToken failed: %d %s", rec.Code, rec.Body.String())
	}
	ak := extractSTSXML(rec.Body.String(), "AccessKeyId")
	fed, ok := svc.ResolveAccessKey(ak)
	if !ok {
		t.Fatalf("expected federated creds resolvable")
	}
	dec := eval.Evaluate(ctx, sid, iam.EvalRequest{
		AccountID: acct, PrincipalARN: fed.PrincipalARN, ParentPrincipalARN: fed.ParentPrincipalARN,
		Action: "s3:ListBuckets", Resource: "*", SessionPolicy: fed.SessionPolicy,
	})
	if dec.Allowed || dec.MatchedSource != "session_deny" {
		t.Fatalf("expected session_deny when Policy omitted on GetFederationToken, got %+v", dec)
	}
}

func extractSTSXML(s, tag string) string {
	o, c := "<"+tag+">", "</"+tag+">"
	i := strings.Index(s, o)
	if i < 0 {
		return ""
	}
	r := s[i+len(o):]
	j := strings.Index(r, c)
	if j < 0 {
		return ""
	}
	return r[:j]
}
