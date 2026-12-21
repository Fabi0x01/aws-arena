package sso

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/orgs"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func callJSON(t *testing.T, svc gateway.ServiceHandler, service, prefix, op string, caller *sts.CallerIdentity, payload any) *httptest.ResponseRecorder {
	t.Helper()
	b, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/x-amz-json-1.1")
	req.Header.Set("X-Amz-Target", prefix+"."+op)
	rec := httptest.NewRecorder()
	ok := svc.HandleAWS(rec, req, &gateway.ParsedRequest{
		Service:      service,
		TargetPrefix: prefix,
		Operation:    op,
		Action:       service + ":" + op,
		Region:       "us-east-1",
		Protocol:     "json-1.1",
		RawBody:      b,
	}, caller)
	if !ok {
		t.Fatalf("HandleAWS returned false for %s:%s", service, op)
	}
	return rec
}

func TestSSOEndToEndProvisionAssumeAndDeprovision(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "sso.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	iamStore := iam.NewStore(st)
	eval := iam.NewEvaluator(iamStore)
	orgsStore := orgs.NewStore(st)
	orgsSvc := orgs.NewService(orgsStore, eval)
	stsSvc := sts.NewService(st, iamStore, eval)
	stsSvc.SetAccountValidator(orgsStore.AccountActive)
	ssoSvc := NewService(st, iamStore, eval, orgsStore)

	sid := "s-sso"
	mgmt := "111111111111"
	if _, err := orgsSvc.CreateOrganization(ctx, sid, mgmt, "ALL"); err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	_, member, err := orgsSvc.CreateAccount(ctx, sid, mgmt, "Dev", "dev@arena.local", "OrganizationAccountAccessRole")
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: mgmt, PrincipalARN: "arn:aws:iam::" + mgmt + ":role/ArenaAdmin"}

	// 1. ListInstances auto-bootstraps a default instance + identity store.
	rec := callJSON(t, ssoSvc, "sso", "SWBExternalService", "ListInstances", caller, map[string]any{})
	if rec.Code != 200 {
		t.Fatalf("ListInstances: %d %s", rec.Code, rec.Body.String())
	}
	var li struct {
		Instances []Instance `json:"Instances"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &li)
	if len(li.Instances) != 1 || !strings.HasPrefix(li.Instances[0].IdentityStoreID, "d-") {
		t.Fatalf("expected 1 auto-bootstrapped instance, got %+v", li.Instances)
	}
	instARN := li.Instances[0].InstanceArn
	idStoreID := li.Instances[0].IdentityStoreID

	// 2. Identity Store: CreateUser, CreateGroup, CreateGroupMembership.
	uRec := callJSON(t, ssoSvc, "identitystore", "AWSIdentityStore", "CreateUser", caller, map[string]any{
		"IdentityStoreId": idStoreID, "UserName": "alice", "DisplayName": "Alice Dev",
	})
	var uOut struct{ UserId string }
	_ = json.Unmarshal(uRec.Body.Bytes(), &uOut)
	if uRec.Code != 200 || uOut.UserId == "" {
		t.Fatalf("CreateUser failed: %d %s", uRec.Code, uRec.Body.String())
	}
	gRec := callJSON(t, ssoSvc, "identitystore", "AWSIdentityStore", "CreateGroup", caller, map[string]any{
		"IdentityStoreId": idStoreID, "DisplayName": "Developers",
	})
	var gOut struct{ GroupId string }
	_ = json.Unmarshal(gRec.Body.Bytes(), &gOut)
	if gRec.Code != 200 || gOut.GroupId == "" {
		t.Fatalf("CreateGroup failed: %d %s", gRec.Code, gRec.Body.String())
	}
	mRec := callJSON(t, ssoSvc, "identitystore", "AWSIdentityStore", "CreateGroupMembership", caller, map[string]any{
		"IdentityStoreId": idStoreID, "GroupId": gOut.GroupId, "MemberId": map[string]string{"UserId": uOut.UserId},
	})
	if mRec.Code != 200 {
		t.Fatalf("CreateGroupMembership failed: %d %s", mRec.Code, mRec.Body.String())
	}

	// 3. CreatePermissionSet + attach ReadOnlyAccess + put inline policy.
	psRec := callJSON(t, ssoSvc, "sso", "SWBExternalService", "CreatePermissionSet", caller, map[string]any{
		"InstanceArn": instARN, "Name": "ReadOnlyDev", "SessionDuration": "PT1H",
	})
	var psOut struct {
		PermissionSet PermissionSet `json:"PermissionSet"`
	}
	_ = json.Unmarshal(psRec.Body.Bytes(), &psOut)
	psARN := psOut.PermissionSet.PermissionSetArn
	if psRec.Code != 200 || psARN == "" {
		t.Fatalf("CreatePermissionSet failed: %d %s", psRec.Code, psRec.Body.String())
	}
	if r := callJSON(t, ssoSvc, "sso", "SWBExternalService", "AttachManagedPolicyToPermissionSet", caller, map[string]any{
		"InstanceArn": instARN, "PermissionSetArn": psARN, "ManagedPolicyArn": "arn:aws:iam::aws:policy/ReadOnlyAccess",
	}); r.Code != 200 {
		t.Fatalf("AttachManagedPolicyToPermissionSet: %d %s", r.Code, r.Body.String())
	}

	// 4. CreateAccountAssignment -> provisions real AWSReservedSSO_ReadOnlyDev_* role in member account.
	asRec := callJSON(t, ssoSvc, "sso", "SWBExternalService", "CreateAccountAssignment", caller, map[string]any{
		"InstanceArn": instARN, "TargetId": member.ID, "TargetType": "AWS_ACCOUNT",
		"PermissionSetArn": psARN, "PrincipalType": "USER", "PrincipalId": uOut.UserId,
	})
	if asRec.Code != 200 {
		t.Fatalf("CreateAccountAssignment: %d %s", asRec.Code, asRec.Body.String())
	}
	roles, _ := iamStore.ListPrincipalsByAccount(ctx, sid, member.ID, "role")
	var ssoRole *iam.Principal
	for i := range roles {
		if strings.HasPrefix(roles[i].Name, "AWSReservedSSO_ReadOnlyDev_") {
			ssoRole = &roles[i]
		}
	}
	if ssoRole == nil || !strings.Contains(ssoRole.ARN, "/aws-reserved/sso.amazonaws.com/") {
		t.Fatalf("expected provisioned AWSReservedSSO role at /aws-reserved/sso.amazonaws.com/, got %+v", roles)
	}

	// 5. Assume provisioned role via STS and evaluate IAM permissions.
	assumed, err := stsSvc.AssumeRoleInternal(ctx, caller, ssoRole.ARN, "alice", "", "", 3600)
	if err != nil {
		t.Fatalf("AssumeRoleInternal(%s): %v", ssoRole.ARN, err)
	}
	if d := eval.Evaluate(ctx, sid, iam.EvalRequest{AccountID: member.ID, PrincipalARN: assumed.PrincipalARN, Action: "s3:ListAllMyBuckets", Resource: "*"}); !d.Allowed {
		t.Fatalf("expected read allowed via SSO role, got denied: %+v", d)
	}
	if d := eval.Evaluate(ctx, sid, iam.EvalRequest{AccountID: member.ID, PrincipalARN: assumed.PrincipalARN, Action: "s3:PutObject", Resource: "arn:aws:s3:::b/k"}); d.Allowed {
		t.Fatalf("expected write denied via ReadOnlyDev SSO role")
	}

	// 6. DeleteAccountAssignment deprovisions the role once last assignment is removed.
	delRec := callJSON(t, ssoSvc, "sso", "SWBExternalService", "DeleteAccountAssignment", caller, map[string]any{
		"InstanceArn": instARN, "TargetId": member.ID, "TargetType": "AWS_ACCOUNT",
		"PermissionSetArn": psARN, "PrincipalType": "USER", "PrincipalId": uOut.UserId,
	})
	if delRec.Code != 200 {
		t.Fatalf("DeleteAccountAssignment: %d %s", delRec.Code, delRec.Body.String())
	}
	if p, _ := iamStore.GetPrincipal(ctx, sid, ssoRole.ARN); p != nil {
		t.Fatalf("expected SSO role %s deprovisioned after deleting last assignment", ssoRole.ARN)
	}

	// 7. DeleteUser / DeleteGroup clean up referencing assignments & orphaned IAM roles,
	// while keeping roles still referenced by another assignment.
	u2 := callJSON(t, ssoSvc, "identitystore", "AWSIdentityStore", "CreateUser", caller, map[string]any{"IdentityStoreId": idStoreID, "UserName": "bob"})
	var u2Out struct{ UserId string }
	_ = json.Unmarshal(u2.Body.Bytes(), &u2Out)

	callJSON(t, ssoSvc, "sso", "SWBExternalService", "CreateAccountAssignment", caller, map[string]any{
		"InstanceArn": instARN, "TargetId": member.ID, "TargetType": "AWS_ACCOUNT",
		"PermissionSetArn": psARN, "PrincipalType": "USER", "PrincipalId": u2Out.UserId,
	})
	callJSON(t, ssoSvc, "sso", "SWBExternalService", "CreateAccountAssignment", caller, map[string]any{
		"InstanceArn": instARN, "TargetId": member.ID, "TargetType": "AWS_ACCOUNT",
		"PermissionSetArn": psARN, "PrincipalType": "GROUP", "PrincipalId": gOut.GroupId,
	})

	// Delete user bob -> assignment removed, but role stays because GROUP still holds an assignment.
	callJSON(t, ssoSvc, "identitystore", "AWSIdentityStore", "DeleteUser", caller, map[string]any{
		"IdentityStoreId": idStoreID, "UserId": u2Out.UserId,
	})
	if p, _ := iamStore.GetPrincipal(ctx, sid, ssoRole.ARN); p == nil {
		t.Fatalf("expected SSO role %s kept while GROUP assignment still references it", ssoRole.ARN)
	}
	if assigns, _ := ssoSvc.Store().ListAssignments(ctx, sid, instARN, member.ID, psARN); len(assigns) != 1 || assigns[0].PrincipalType != "GROUP" {
		t.Fatalf("expected only GROUP assignment remaining, got %+v", assigns)
	}

	// Delete group Developers -> last assignment removed and role deprovisioned.
	callJSON(t, ssoSvc, "identitystore", "AWSIdentityStore", "DeleteGroup", caller, map[string]any{
		"IdentityStoreId": idStoreID, "GroupId": gOut.GroupId,
	})
	if p, _ := iamStore.GetPrincipal(ctx, sid, ssoRole.ARN); p != nil {
		t.Fatalf("expected SSO role %s deprovisioned after DeleteGroup removed last assignment", ssoRole.ARN)
	}
	if assigns, _ := ssoSvc.Store().ListAssignments(ctx, sid, instARN, member.ID, psARN); len(assigns) != 0 {
		t.Fatalf("expected 0 assignments remaining after DeleteGroup, got %+v", assigns)
	}
}

func TestSSOPermissionsBoundaryAndProvisioningSync(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "sso-pb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	iamStore := iam.NewStore(st)
	eval := iam.NewEvaluator(iamStore)
	orgsStore := orgs.NewStore(st)
	ssoSvc := NewService(st, iamStore, eval, orgsStore)
	sid, mgmt := "s-pb", "111111111111"
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: mgmt, PrincipalARN: "arn:aws:iam::" + mgmt + ":role/ArenaAdmin"}

	li := callJSON(t, ssoSvc, "sso", "SWBExternalService", "ListInstances", caller, map[string]any{})
	var liOut struct{ Instances []Instance }
	_ = json.Unmarshal(li.Body.Bytes(), &liOut)
	instARN := liOut.Instances[0].InstanceArn

	psRec := callJSON(t, ssoSvc, "sso", "SWBExternalService", "CreatePermissionSet", caller, map[string]any{"InstanceArn": instARN, "Name": "BoundedDev"})
	var psOut struct{ PermissionSet PermissionSet }
	_ = json.Unmarshal(psRec.Body.Bytes(), &psOut)
	psARN := psOut.PermissionSet.PermissionSetArn
	boundaryARN := "arn:aws:iam::aws:policy/ReadOnlyAccess"

	if r := callJSON(t, ssoSvc, "sso", "SWBExternalService", "PutPermissionsBoundaryToPermissionSet", caller, map[string]any{
		"InstanceArn": instARN, "PermissionSetArn": psARN,
		"PermissionsBoundary": map[string]string{"ManagedPolicyArn": boundaryARN},
	}); r.Code != 200 {
		t.Fatalf("PutPermissionsBoundary failed: %d %s", r.Code, r.Body.String())
	}
	got := callJSON(t, ssoSvc, "sso", "SWBExternalService", "GetPermissionsBoundaryForPermissionSet", caller, map[string]any{
		"InstanceArn": instARN, "PermissionSetArn": psARN,
	})
	if got.Code != 200 || !strings.Contains(got.Body.String(), boundaryARN) {
		t.Fatalf("GetPermissionsBoundary unexpected: %d %s", got.Code, got.Body.String())
	}
	if _, err := ssoSvc.provisionRole(ctx, sid, mgmt, mgmt, PermissionSet{
		PermissionSetArn: psARN, Name: "BoundedDev", PermissionsBoundary: boundaryARN,
	}); err != nil {
		t.Fatalf("provisionRole: %v", err)
	}
	roleARN := "arn:aws:iam::" + mgmt + ":role/aws-reserved/sso.amazonaws.com/" + ssoRoleName("BoundedDev", psARN)
	if p, _ := iamStore.GetPrincipal(ctx, sid, roleARN); p == nil || p.PermissionsBoundary != boundaryARN {
		t.Fatalf("expected IAM role permissions boundary %s, got %+v", boundaryARN, p)
	}
	if r := callJSON(t, ssoSvc, "sso", "SWBExternalService", "DeletePermissionsBoundaryFromPermissionSet", caller, map[string]any{
		"InstanceArn": instARN, "PermissionSetArn": psARN,
	}); r.Code != 200 {
		t.Fatalf("DeletePermissionsBoundary failed: %d %s", r.Code, r.Body.String())
	}
}
