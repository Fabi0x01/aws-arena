package iam

import (
	"context"
	"net/http"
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
		"Action":                {"SimulatePrincipalPolicy"},
		"PolicySourceArn":       {roleARN},
		"ActionNames.member.1":  {"s3:GetObject"},
		"ActionNames.member.2":  {"s3:DeleteObject"},
		"ActionNames.member.3":  {"ec2:RunInstances"},
		"ResourceArns.member.1": {"arn:aws:s3:::b/k"},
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

func TestIAMDeleteAndDetachOperations(t *testing.T) {
	store, eval := newTestIAM(t)
	svc := NewService(store, eval)
	ctx := context.Background()
	sid := "s-del"
	acct := "111111111111"

	call := func(form url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Arena-Session", sid)
		rec := httptest.NewRecorder()
		if !svc.ServeQuery(rec, req, acct, "arn:aws:iam::"+acct+":root") {
			t.Fatalf("action %s not handled", form.Get("Action"))
		}
		return rec
	}

	_, _ = store.CreateUser(ctx, sid, acct, "alice")
	_, _ = store.CreateGroup(ctx, sid, acct, "devs")
	_, _ = store.CreateRole(ctx, sid, acct, "app-role", PolicyDoc{})
	polARN, _ := store.CreatePolicy(ctx, sid, acct, "ReadS3", PolicyDoc{
		Version:   "2012-10-17",
		Statement: []Statement{{Effect: "Allow", Action: StringOrSlice{"s3:GetObject"}, Resource: StringOrSlice{"*"}}},
	})
	_, _ = store.CreateInstanceProfile(ctx, sid, acct, "app-prof")

	// Group add/remove/delete
	if rec := call(url.Values{"Action": {"AddUserToGroup"}, "UserName": {"alice"}, "GroupName": {"devs"}}); rec.Code != 200 {
		t.Fatalf("AddUserToGroup failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(url.Values{"Action": {"RemoveUserFromGroup"}, "UserName": {"alice"}, "GroupName": {"devs"}}); rec.Code != 200 {
		t.Fatalf("RemoveUserFromGroup failed: %d %s", rec.Code, rec.Body.String())
	}
	u, _ := store.GetPrincipal(ctx, sid, "arn:aws:iam::"+acct+":user/alice")
	if len(u.Groups) != 0 {
		t.Fatalf("expected user removed from group, got %v", u.Groups)
	}
	if rec := call(url.Values{"Action": {"DeleteGroup"}, "GroupName": {"devs"}}); rec.Code != 200 {
		t.Fatalf("DeleteGroup failed: %d", rec.Code)
	}

	// Managed policy attach/detach/delete
	_ = call(url.Values{"Action": {"AttachUserPolicy"}, "UserName": {"alice"}, "PolicyArn": {polARN}})
	_ = call(url.Values{"Action": {"AttachRolePolicy"}, "RoleName": {"app-role"}, "PolicyArn": {polARN}})
	if rec := call(url.Values{"Action": {"DetachUserPolicy"}, "UserName": {"alice"}, "PolicyArn": {polARN}}); rec.Code != 200 {
		t.Fatalf("DetachUserPolicy failed: %d", rec.Code)
	}
	if rec := call(url.Values{"Action": {"DetachRolePolicy"}, "RoleName": {"app-role"}, "PolicyArn": {polARN}}); rec.Code != 200 {
		t.Fatalf("DetachRolePolicy failed: %d", rec.Code)
	}

	// Inline policy put/delete + permissions boundary put/delete
	docJSON := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:ListAllMyBuckets","Resource":"*"}]}`
	_ = call(url.Values{"Action": {"PutUserPolicy"}, "UserName": {"alice"}, "PolicyName": {"inl"}, "PolicyDocument": {docJSON}})
	if rec := call(url.Values{"Action": {"DeleteUserPolicy"}, "UserName": {"alice"}, "PolicyName": {"inl"}}); rec.Code != 200 {
		t.Fatalf("DeleteUserPolicy failed: %d", rec.Code)
	}
	_ = call(url.Values{"Action": {"PutRolePolicy"}, "RoleName": {"app-role"}, "PolicyName": {"inl"}, "PolicyDocument": {docJSON}})
	if rec := call(url.Values{"Action": {"DeleteRolePolicy"}, "RoleName": {"app-role"}, "PolicyName": {"inl"}}); rec.Code != 200 {
		t.Fatalf("DeleteRolePolicy failed: %d", rec.Code)
	}
	_ = call(url.Values{"Action": {"PutRolePermissionsBoundary"}, "RoleName": {"app-role"}, "PermissionsBoundary": {polARN}})
	if rec := call(url.Values{"Action": {"DeletePolicy"}, "PolicyArn": {polARN}}); rec.Code != 409 {
		t.Fatalf("expected 409 DeleteConflict when deleting boundary policy, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(url.Values{"Action": {"DeleteRolePermissionsBoundary"}, "RoleName": {"app-role"}}); rec.Code != 200 {
		t.Fatalf("DeleteRolePermissionsBoundary failed: %d", rec.Code)
	}
	r, _ := store.GetPrincipal(ctx, sid, "arn:aws:iam::"+acct+":role/app-role")
	if r.PermissionsBoundary != "" {
		t.Fatalf("expected boundary cleared, got %q", r.PermissionsBoundary)
	}
	if rec := call(url.Values{"Action": {"DeletePolicy"}, "PolicyArn": {polARN}}); rec.Code != 200 {
		t.Fatalf("DeletePolicy failed: %d", rec.Code)
	}

	// Instance profile role remove/delete
	_ = call(url.Values{"Action": {"AddRoleToInstanceProfile"}, "InstanceProfileName": {"app-prof"}, "RoleName": {"app-role"}})
	if rec := call(url.Values{"Action": {"RemoveRoleFromInstanceProfile"}, "InstanceProfileName": {"app-prof"}, "RoleName": {"app-role"}}); rec.Code != 200 {
		t.Fatalf("RemoveRoleFromInstanceProfile failed: %d", rec.Code)
	}
	if rec := call(url.Values{"Action": {"DeleteInstanceProfile"}, "InstanceProfileName": {"app-prof"}}); rec.Code != 200 {
		t.Fatalf("DeleteInstanceProfile failed: %d", rec.Code)
	}
}

func TestIAMTerraformCompatReadOperations(t *testing.T) {
	store, eval := newTestIAM(t)
	svc := NewService(store, eval)
	ctx := context.Background()
	sid := "s-tf-iam"
	acct := "111111111111"

	call := func(form url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Arena-Session", sid)
		rec := httptest.NewRecorder()
		if !svc.ServeQuery(rec, req, acct, "arn:aws:iam::"+acct+":root") {
			t.Fatalf("action %s not handled", form.Get("Action"))
		}
		return rec
	}

	_, _ = store.CreateUser(ctx, sid, acct, "bob")
	_, _ = store.CreateGroup(ctx, sid, acct, "ops")
	_ = store.AddUserToGroup(ctx, sid, "arn:aws:iam::"+acct+":user/bob", "arn:aws:iam::"+acct+":group/ops")
	_, _ = store.CreateRole(ctx, sid, acct, "tf-role", PolicyDoc{
		Version:   "2012-10-17",
		Statement: []Statement{{Effect: "Allow", Principal: map[string]any{"Service": "ec2.amazonaws.com"}, Action: StringOrSlice{"sts:AssumeRole"}}},
	})
	_ = store.PutInlinePolicy(ctx, sid, "arn:aws:iam::"+acct+":role/tf-role", "inl", PolicyDoc{
		Version:   "2012-10-17",
		Statement: []Statement{{Effect: "Allow", Action: StringOrSlice{"s3:GetObject"}, Resource: StringOrSlice{"*"}}},
	})
	polARN, _ := store.CreatePolicy(ctx, sid, acct, "tf-pol", PolicyDoc{
		Version:   "2012-10-17",
		Statement: []Statement{{Effect: "Allow", Action: StringOrSlice{"s3:ListAllMyBuckets"}, Resource: StringOrSlice{"*"}}},
	})
	_ = store.AttachManagedPolicy(ctx, sid, "arn:aws:iam::"+acct+":role/tf-role", polARN)
	_, _ = store.CreateInstanceProfile(ctx, sid, acct, "tf-prof")
	_ = store.AddRoleToInstanceProfile(ctx, sid, "arn:aws:iam::"+acct+":instance-profile/tf-prof", "arn:aws:iam::"+acct+":role/tf-role")

	for _, tc := range []struct {
		form url.Values
		want string
	}{
		{url.Values{"Action": {"GetUser"}, "UserName": {"bob"}}, "<UserId>AIDA"},
		{url.Values{"Action": {"ListUserPolicies"}, "UserName": {"bob"}}, "<PolicyNames>"},
		{url.Values{"Action": {"ListAttachedUserPolicies"}, "UserName": {"bob"}}, "<AttachedPolicies>"},
		{url.Values{"Action": {"ListGroupsForUser"}, "UserName": {"bob"}}, "<GroupName>ops</GroupName>"},
		{url.Values{"Action": {"GetRole"}, "RoleName": {"tf-role"}}, "<MaxSessionDuration>3600</MaxSessionDuration>"},
		{url.Values{"Action": {"ListRolePolicies"}, "RoleName": {"tf-role"}}, "<member>inl</member>"},
		{url.Values{"Action": {"GetRolePolicy"}, "RoleName": {"tf-role"}, "PolicyName": {"inl"}}, "<PolicyName>inl</PolicyName>"},
		{url.Values{"Action": {"ListAttachedRolePolicies"}, "RoleName": {"tf-role"}}, "<PolicyName>tf-pol</PolicyName>"},
		{url.Values{"Action": {"ListRoleTags"}, "RoleName": {"tf-role"}}, "<Tags/>"},
		{url.Values{"Action": {"ListInstanceProfilesForRole"}, "RoleName": {"tf-role"}}, "<RoleName>tf-role</RoleName>"},
		{url.Values{"Action": {"GetPolicy"}, "PolicyArn": {polARN}}, "<AttachmentCount>1</AttachmentCount>"},
		{url.Values{"Action": {"GetPolicyVersion"}, "PolicyArn": {polARN}, "VersionId": {"v1"}}, "<IsDefaultVersion>true</IsDefaultVersion>"},
		{url.Values{"Action": {"ListPolicies"}}, "<AttachmentCount>1</AttachmentCount>"},
		{url.Values{"Action": {"ListPolicyVersions"}, "PolicyArn": {polARN}}, "<VersionId>v1</VersionId>"},
		{url.Values{"Action": {"GetInstanceProfile"}, "InstanceProfileName": {"tf-prof"}}, "<RoleName>tf-role</RoleName>"},
		{url.Values{"Action": {"ListInstanceProfiles"}}, "<InstanceProfileName>tf-prof</InstanceProfileName>"},
	} {
		rec := call(tc.form)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), tc.want) {
			t.Fatalf("%s expected 200 containing %q, got %d: %s", tc.form.Get("Action"), tc.want, rec.Code, rec.Body.String())
		}
	}

	// Regression checks: missing roles return 404 NoSuchEntity; unknown policy version returns 404.
	for _, form := range []url.Values{
		{"Action": {"ListRoleTags"}, "RoleName": {"no-such-role"}},
		{"Action": {"ListInstanceProfilesForRole"}, "RoleName": {"no-such-role"}},
		{"Action": {"GetPolicyVersion"}, "PolicyArn": {polARN}, "VersionId": {"v99"}},
	} {
		rec := call(form)
		if rec.Code != 404 {
			t.Fatalf("%s expected 404, got %d: %s", form.Get("Action"), rec.Code, rec.Body.String())
		}
	}
}

func TestIAMStrictPolicyValidation(t *testing.T) {
	store, eval := newTestIAM(t)
	svc := NewService(store, eval)
	sid := "s-pol-val"
	acct := "111111111111"

	call := func(form url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Arena-Session", sid)
		rec := httptest.NewRecorder()
		svc.ServeQuery(rec, req, acct, "arn:aws:iam::"+acct+":root")
		return rec
	}

	cases := []struct {
		name string
		doc  string
	}{
		{"lowercase allow", `{"Version":"2012-10-17","Statement":[{"Effect":"allow","Action":"s3:GetObject","Resource":"*"}]}`},
		{"empty statements", `{"Version":"2012-10-17","Statement":[]}`},
		{"missing action", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Resource":"*"}]}`},
	}
	for _, tc := range cases {
		rec := call(url.Values{"Action": {"CreatePolicy"}, "PolicyName": {"bad-" + strings.ReplaceAll(tc.name, " ", "-")}, "PolicyDocument": {tc.doc}})
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "MalformedPolicyDocument") {
			t.Fatalf("%s: expected 400 MalformedPolicyDocument, got %d %s", tc.name, rec.Code, rec.Body.String())
		}
	}
	// Valid case-sensitive policy passes
	okRec := call(url.Values{"Action": {"CreatePolicy"}, "PolicyName": {"good"}, "PolicyDocument": {`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"*"}]}`}})
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected valid policy 200, got %d %s", okRec.Code, okRec.Body.String())
	}
}
