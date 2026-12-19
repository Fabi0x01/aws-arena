package iam

import (
	"context"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestIAMSimulatePrincipalPolicy(t *testing.T) {
	store, eval := newTestIAM(t)
	svc := NewService(store, eval)
	ctx := context.Background()
	sid := "s-sim"
	roleARN := "arn:aws:iam::111111111111:role/SimRole"
	_, _ = store.CreateRole(ctx, sid, "111111111111", "SimRole", PolicyDoc{})
	_ = store.PutInlinePolicy(ctx, sid, roleARN, "AllowGetDenyDel", PolicyDoc{
		Version: "2012-10-17",
		Statement: []Statement{
			{Effect: "Allow", Action: StringOrSlice{"s3:GetObject"}, Resource: StringOrSlice{"*"}},
			{Effect: "Deny", Action: StringOrSlice{"s3:DeleteObject"}, Resource: StringOrSlice{"*"}},
		},
	})
	eval.Invalidate(sid)

	form := url.Values{
		"Action":                 {"SimulatePrincipalPolicy"},
		"PolicySourceArn":        {roleARN},
		"ActionNames.member.1":   {"s3:GetObject"},
		"ActionNames.member.2":   {"s3:DeleteObject"},
		"ActionNames.member.3":   {"ec2:RunInstances"},
		"ResourceArns.member.1":  {"arn:aws:s3:::b/k"},
	}
	req := httptest.NewRequest("POST", "/", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Arena-Session", sid)
	rec := httptest.NewRecorder()

	if !svc.ServeQuery(rec, req, "111111111111", "arn:aws:iam::111111111111:root") {
		t.Fatalf("expected ServeQuery to handle SimulatePrincipalPolicy")
	}
	body := rec.Body.String()
	for _, want := range []string{"<EvalDecision>allowed</EvalDecision>", "<EvalDecision>explicitDeny</EvalDecision>", "<EvalDecision>implicitDeny</EvalDecision>"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected response to contain %q, got:\n%s", want, body)
		}
	}
}
