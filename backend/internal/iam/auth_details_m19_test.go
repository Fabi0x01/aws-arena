package iam

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

func TestGetAccountAuthorizationDetailsScopedAndHydrated(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "iam-auth-details.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	st := NewStore(d)
	eval := NewEvaluator(st)
	svc := NewService(st, eval)
	ctx := context.Background()
	sid := "sess-1"
	acctA := "111111111111"
	acctB := "222222222222"

	// Account A entities
	gARN, err := st.CreateGroup(ctx, sid, acctA, "devs")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	uARN, err := st.CreateUser(ctx, sid, acctA, "alice")
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if err := st.AddUserToGroup(ctx, sid, uARN, gARN); err != nil {
		t.Fatalf("AddUserToGroup: %v", err)
	}
	if err := st.PutInlinePolicy(ctx, sid, uARN, "AliceInline", PolicyDoc{
		Version:   "2012-10-17",
		Statement: []Statement{{Effect: "Allow", Action: StringOrSlice{"s3:GetObject"}, Resource: StringOrSlice{"*"}}},
	}); err != nil {
		t.Fatalf("PutInlinePolicy: %v", err)
	}
	if err := st.TagPrincipal(ctx, sid, uARN, map[string]string{"Team": "Core<1>"}); err != nil {
		t.Fatalf("TagPrincipal: %v", err)
	}
	if err := st.RecordAccessKey(ctx, sid, uARN, "AKIAALICE123"); err != nil {
		t.Fatalf("RecordAccessKey: %v", err)
	}
	polARN, err := st.CreatePolicy(ctx, sid, acctA, "BoundaryPol", PolicyDoc{
		Version:   "2012-10-17",
		Statement: []Statement{{Effect: "Allow", Action: StringOrSlice{"s3:*"}, Resource: StringOrSlice{"*"}}},
	})
	if err != nil {
		t.Fatalf("CreatePolicy: %v", err)
	}
	if err := st.SetPermissionsBoundary(ctx, sid, uARN, polARN); err != nil {
		t.Fatalf("SetPermissionsBoundary: %v", err)
	}
	if err := st.AttachManagedPolicy(ctx, sid, uARN, polARN); err != nil {
		t.Fatalf("AttachManagedPolicy: %v", err)
	}
	if _, err := st.CreateRole(ctx, sid, acctA, "AppRole", PolicyDoc{
		Version:   "2012-10-17",
		Statement: []Statement{{Effect: "Allow", Principal: map[string]any{"Service": "ec2.amazonaws.com"}, Action: StringOrSlice{"sts:AssumeRole"}}},
	}); err != nil {
		t.Fatalf("CreateRole: %v", err)
	}

	// Account B & different session entities (must NOT leak)
	_, _ = st.CreateUser(ctx, sid, acctB, "bob-other-acct")
	_, _ = st.CreatePolicy(ctx, sid, acctB, "OtherAcctPol", PolicyDoc{})
	_, _ = st.CreateUser(ctx, "sess-2", acctA, "charlie-other-sess")

	call := func(form url.Values) *httptest.ResponseRecorder {
		form.Set("Action", "GetAccountAuthorizationDetails")
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Arena-Session", sid)
		_ = req.ParseForm()
		rec := httptest.NewRecorder()
		handled := svc.ServeQuery(rec, req, acctA, "arn:aws:iam::"+acctA+":root")
		if !handled {
			t.Fatalf("expected GetAccountAuthorizationDetails handled")
		}
		return rec
	}

	// Default (no filter): all local entities in (sid, acctA)
	rec := call(url.Values{})
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		"<GetAccountAuthorizationDetailsResponse",
		"<UserName>alice</UserName>",
		"<GroupList><member>devs</member></GroupList>",
		"<PolicyName>AliceInline</PolicyName>",
		"<PermissionsBoundaryArn>" + polARN + "</PermissionsBoundaryArn>",
		"<AccessKeyId>AKIAALICE123</AccessKeyId>",
		"Core&lt;1&gt;",
		"<GroupName>devs</GroupName>",
		"<RoleName>AppRole</RoleName>",
		"<AssumeRolePolicyDocument>",
		"<PolicyName>BoundaryPol</PolicyName>",
		"<PolicyVersionList>",
		"<IsTruncated>false</IsTruncated>",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected %q in response, got:\n%s", want, body)
		}
	}
	for _, forbid := range []string{"bob-other-acct", "OtherAcctPol", "charlie-other-sess", "AdministratorAccess"} {
		if strings.Contains(body, forbid) {
			t.Fatalf("unexpected leaked entity %q in response:\n%s", forbid, body)
		}
	}

	// Filter.member.1=User returns only users
	recUsers := call(url.Values{"Filter.member.1": {"User"}})
	uBody := recUsers.Body.String()
	if !strings.Contains(uBody, "<UserName>alice</UserName>") ||
		!strings.Contains(uBody, "<GroupDetailList></GroupDetailList>") ||
		!strings.Contains(uBody, "<RoleDetailList></RoleDetailList>") ||
		!strings.Contains(uBody, "<Policies></Policies>") {
		t.Fatalf("Filter=User failed: %s", uBody)
	}

	// Filter.member.1=AWSManagedPolicy includes AWS managed policies
	recAWS := call(url.Values{"Filter.member.1": {"AWSManagedPolicy"}})
	if !strings.Contains(recAWS.Body.String(), "AdministratorAccess") {
		t.Fatalf("Filter=AWSManagedPolicy expected AdministratorAccess, got: %s", recAWS.Body.String())
	}
}
