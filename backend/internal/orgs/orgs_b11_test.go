package orgs

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestOrgsServiceAccessRenameOUAndCloseAccount(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "orgs-b11.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	ist := iam.NewStore(d)
	ev := iam.NewEvaluator(ist)
	st := NewStore(d)
	svc := NewService(st, ev)
	mgmt := &sts.CallerIdentity{SessionID: "s-o11", AccountID: "111111111111", PrincipalARN: "arn:aws:iam::111111111111:role/ArenaAdmin"}
	member := &sts.CallerIdentity{SessionID: "s-o11", AccountID: "222222222222", PrincipalARN: "arn:aws:iam::222222222222:role/Admin"}

	if r := callOrgsM8(t, svc, mgmt, "CreateOrganization", map[string]any{}); r.Code != http.StatusOK {
		t.Fatalf("CreateOrganization failed: %d %s", r.Code, r.Body.String())
	}
	if r := callOrgsM8(t, svc, mgmt, "EnableAWSServiceAccess", map[string]any{"ServicePrincipal": "cloudtrail.amazonaws.com"}); r.Code != http.StatusOK {
		t.Fatalf("EnableAWSServiceAccess failed: %d %s", r.Code, r.Body.String())
	}
	if r := callOrgsM8(t, svc, member, "EnableAWSServiceAccess", map[string]any{"ServicePrincipal": "config.amazonaws.com"}); r.Code == http.StatusOK {
		t.Fatalf("expected non-mgmt EnableAWSServiceAccess denied")
	}
	lst := callOrgsM8(t, svc, mgmt, "ListAWSServiceAccessForOrganization", map[string]any{})
	if lst.Code != http.StatusOK || !strings.Contains(lst.Body.String(), "cloudtrail.amazonaws.com") {
		t.Fatalf("ListAWSServiceAccessForOrganization failed: %d %s", lst.Code, lst.Body.String())
	}
	if r := callOrgsM8(t, svc, mgmt, "DisableAWSServiceAccess", map[string]any{"ServicePrincipal": "cloudtrail.amazonaws.com"}); r.Code != http.StatusOK {
		t.Fatalf("DisableAWSServiceAccess failed: %d %s", r.Code, r.Body.String())
	}
	lst2 := callOrgsM8(t, svc, mgmt, "ListAWSServiceAccessForOrganization", map[string]any{})
	if strings.Contains(lst2.Body.String(), "cloudtrail.amazonaws.com") {
		t.Fatalf("expected cloudtrail removed after disable, got %s", lst2.Body.String())
	}
}

func TestB11RCPAndPrincipalOrgPaths(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(filepath.Join(t.TempDir(), "orgs-rcp.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	ist := iam.NewStore(d)
	ev := iam.NewEvaluator(ist)
	st := NewStore(d)
	svc := NewService(st, ev)
	sid := "s-rcp"
	mgmtAcct := "111111111111"

	org, err := svc.CreateOrganization(ctx, sid, mgmtAcct, "ALL")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	root, _ := st.GetRoot(ctx, sid)
	ou, err := svc.CreateOrganizationalUnit(ctx, sid, mgmtAcct, root.ID, "Prod")
	if err != nil {
		t.Fatalf("CreateOU: %v", err)
	}
	_, mem, err := svc.CreateAccount(ctx, sid, mgmtAcct, "ProdApp", "prod@arena.local", "OrganizationAccountAccessRole")
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if err := svc.MoveAccount(ctx, sid, mgmtAcct, mem.ID, ou.ID); err != nil {
		t.Fatalf("MoveAccount: %v", err)
	}

	orgPath := st.ResolveOrgPath(ctx, sid, mem.ID)
	wantPath := org.ID + "/" + root.ID + "/" + ou.ID + "/"
	if orgPath != wantPath {
		t.Fatalf("ResolveOrgPath = %q, want %q", orgPath, wantPath)
	}

	// Enable RESOURCE_CONTROL_POLICY on Root via API.
	mgmtCaller := &sts.CallerIdentity{SessionID: sid, AccountID: mgmtAcct, PrincipalARN: "arn:aws:iam::" + mgmtAcct + ":role/ArenaAdmin"}
	if r := callOrgsM8(t, svc, mgmtCaller, "EnablePolicyType", map[string]any{"RootId": root.ID, "PolicyType": "RESOURCE_CONTROL_POLICY"}); r.Code != http.StatusOK {
		t.Fatalf("EnablePolicyType RCP failed: %d %s", r.Code, r.Body.String())
	}

	// Create and attach an RCP that denies s3:* for principals NOT in this org.
	rcpDoc := `{"Version":"2012-10-17","Statement":[{"Effect":"Deny","Principal":"*","Action":"s3:*","Resource":"*","Condition":{"StringNotEqualsIfExists":{"aws:PrincipalOrgID":"` + org.ID + `"}}}]}`
	pol, err := svc.CreatePolicy(ctx, sid, mgmtAcct, "RestrictToOrg", "Only org principals", "RESOURCE_CONTROL_POLICY", rcpDoc)
	if err != nil {
		t.Fatalf("CreatePolicy RCP: %v", err)
	}
	if !strings.Contains(pol.PolicySummary.Arn, "/resource_control_policy/") {
		t.Fatalf("expected resource_control_policy ARN slug, got %s", pol.PolicySummary.Arn)
	}
	if err := svc.AttachPolicy(ctx, sid, mgmtAcct, pol.PolicySummary.ID, ou.ID); err != nil {
		t.Fatalf("AttachPolicy RCP: %v", err)
	}

	_, rcpLevels, err := st.ResolveRCPChain(ctx, sid, mem.ID)
	if err != nil || len(rcpLevels) == 0 {
		t.Fatalf("ResolveRCPChain failed: levels=%v err=%v", rcpLevels, err)
	}

	// External principal accessing member account bucket -> denied by explicit deny in RCP.
	extDec := ev.Evaluate(ctx, sid, iam.EvalRequest{
		AccountID:           mem.ID,
		ManagementAccountID: mgmtAcct,
		PrincipalARN:        "arn:aws:iam::999999999999:root",
		Action:              "s3:GetObject",
		Resource:            "arn:aws:s3:::prod-bucket/secret",
		Context:             map[string]string{"aws:PrincipalOrgID": "o-other"},
		RCPLevels:           rcpLevels,
	})
	if extDec.Allowed || !strings.Contains(extDec.Reason, "RCP") {
		t.Fatalf("expected external caller denied by RCP, got %+v", extDec)
	}

	// Member account root caller with matching PrincipalOrgID & PrincipalOrgPaths -> allowed.
	intDec := ev.Evaluate(ctx, sid, iam.EvalRequest{
		AccountID:           mem.ID,
		ManagementAccountID: mgmtAcct,
		PrincipalARN:        "arn:aws:iam::" + mem.ID + ":root",
		Action:              "s3:GetObject",
		Resource:            "arn:aws:s3:::prod-bucket/ok",
		Context:             map[string]string{"aws:PrincipalOrgID": org.ID, "aws:PrincipalOrgPaths": orgPath},
		RCPLevels:           rcpLevels,
	})
	if !intDec.Allowed {
		t.Fatalf("expected org caller allowed, got %+v", intDec)
	}

	// Management account bypasses RCP.
	_, mgmtLevels, _ := st.ResolveRCPChain(ctx, sid, mgmtAcct)
	if len(mgmtLevels) != 0 {
		t.Fatalf("expected management account to bypass RCP, got %v", mgmtLevels)
	}
}
