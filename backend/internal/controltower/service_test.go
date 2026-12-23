package controltower

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/orgs"
)

func TestControlTowerLandingZonePreventiveAndDetectiveGuardrails(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "ct.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	orgsStore := orgs.NewStore(d)
	orgsSvc := orgs.NewService(orgsStore, eval)
	ec2Store := ec2cp.NewStore(d)
	ct := NewService(d, orgsSvc, ec2Store)

	ctx := context.Background()
	sid := "s-ct"
	mgmt := "111111111111"

	var warmed []string
	ct.SetAccountWarmHook(func(_ context.Context, _, acct, reg string) {
		warmed = append(warmed, acct+":"+reg)
	})

	// 1. CreateLandingZone bootstraps Org, Security OU (Log Archive + Audit), and Sandbox OU.
	lz, _, err := ct.CreateLandingZone(ctx, sid, mgmt, []string{"us-east-1"})
	if err != nil {
		t.Fatalf("CreateLandingZone: %v", err)
	}
	if lz.Status != "ACTIVE" || lz.SecurityOU == "" || lz.SandboxOU == "" || len(lz.CoreAccounts) != 2 {
		t.Fatalf("unexpected landing zone: %+v", lz)
	}

	// 2. Account Factory provisions AppSandbox inside Sandbox OU and warms emulator.
	appAcct, err := ct.ProvisionAccount(ctx, sid, mgmt, "AppSandbox", "app@arena.local", lz.SandboxOU, "us-east-1")
	if err != nil {
		t.Fatalf("ProvisionAccount: %v", err)
	}
	if appAcct.ParentID != lz.SandboxOU || len(warmed) != 1 {
		t.Fatalf("expected account in Sandbox OU and warm hook called, got %+v warmed=%v", appAcct, warmed)
	}

	// 3. Preventive control creates a real SCP blocking ec2:DeleteVpc, and DisableControl removes it.
	_, _, err = ct.EnableControl(ctx, sid, mgmt, ControlDisallowDeleteVPC, lz.SandboxOU)
	if err != nil {
		t.Fatalf("EnableControl preventive: %v", err)
	}
	roleARN := "arn:aws:iam::" + appAcct.ID + ":role/OrganizationAccountAccessRole"
	_, _ = iamStore.CreateRole(ctx, sid, appAcct.ID, "OrganizationAccountAccessRole", iam.PolicyDoc{})
	_ = iamStore.PutInlinePolicy(ctx, sid, roleARN, "All", iam.PolicyDoc{
		Version: "2012-10-17", Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sid)

	_, levels, _ := orgsStore.ResolveSCPChain(ctx, sid, appAcct.ID)
	if dec := eval.Evaluate(ctx, sid, iam.EvalRequest{
		AccountID: appAcct.ID, PrincipalARN: roleARN, Action: "ec2:DeleteVpc", Resource: "*", SCPLevels: levels,
	}); dec.Allowed {
		t.Fatalf("expected preventive control to block ec2:DeleteVpc, got %+v", dec)
	}
	if _, err := ct.DisableControl(ctx, sid, mgmt, ControlDisallowDeleteVPC, lz.SandboxOU); err != nil {
		t.Fatalf("DisableControl: %v", err)
	}
	_, levelsAfter, _ := orgsStore.ResolveSCPChain(ctx, sid, appAcct.ID)
	if dec := eval.Evaluate(ctx, sid, iam.EvalRequest{
		AccountID: appAcct.ID, PrincipalARN: roleARN, Action: "ec2:DeleteVpc", Resource: "*", SCPLevels: levelsAfter,
	}); !dec.Allowed {
		t.Fatalf("expected ec2:DeleteVpc allowed after disabling control, got %+v", dec)
	}

	// 4. Detective control flags public SSH SG and unencrypted EBS, flips COMPLIANT when fixed.
	_, _, _ = ct.EnableControl(ctx, sid, mgmt, ControlDetectPublicSGSSH, lz.SandboxOU)
	_, _, _ = ct.EnableControl(ctx, sid, mgmt, ControlDetectUnencryptEBS, lz.SandboxOU)

	_ = ec2Store.Put(ctx, sid, appAcct.ID, "us-east-1", "sg", "sg-ssh", ec2cp.SecurityGroup{
		ID: "sg-ssh", AccountID: appAcct.ID, Region: "us-east-1",
		Ingress: []ec2cp.SGRule{{Protocol: "tcp", FromPort: 22, ToPort: 22, CidrIP: "0.0.0.0/0"}},
	})
	_ = ec2Store.Put(ctx, sid, appAcct.ID, "us-east-1", "volume", "vol-plain", ec2cp.Volume{
		ID: "vol-plain", AccountID: appAcct.ID, Region: "us-east-1", Encrypted: false,
	})
	findings, err := ct.EvaluateCompliance(ctx, sid)
	if err != nil || len(findings) != 2 {
		t.Fatalf("expected 2 findings, got %+v err=%v", findings, err)
	}
	for _, f := range findings {
		if f.Status != "NON_COMPLIANT" {
			t.Errorf("expected NON_COMPLIANT finding, got %+v", f)
		}
	}

	// Fix SG & volume -> both flip COMPLIANT.
	_ = ec2Store.Put(ctx, sid, appAcct.ID, "us-east-1", "sg", "sg-ssh", ec2cp.SecurityGroup{
		ID: "sg-ssh", AccountID: appAcct.ID, Region: "us-east-1", Ingress: nil,
	})
	_ = ec2Store.Put(ctx, sid, appAcct.ID, "us-east-1", "volume", "vol-plain", ec2cp.Volume{
		ID: "vol-plain", AccountID: appAcct.ID, Region: "us-east-1", Encrypted: true,
	})
	findings2, _ := ct.EvaluateCompliance(ctx, sid)
	for _, f := range findings2 {
		if f.Status != "COMPLIANT" {
			t.Errorf("expected COMPLIANT after fix, got %+v", f)
		}
	}

	// 5. Member account cannot call EnableControl (preventive or detective), DisableControl, CreateLandingZone, or DeleteLandingZone.
	if _, _, err := ct.EnableControl(ctx, sid, appAcct.ID, ControlDetectMissingS3VPCE, lz.SandboxOU); err == nil {
		t.Fatalf("expected member EnableControl detective rejected")
	}
	if _, _, err := ct.EnableControl(ctx, sid, appAcct.ID, ControlDisallowRootAccess, lz.SandboxOU); err == nil {
		t.Fatalf("expected member EnableControl preventive rejected")
	}
	if _, _, err := ct.CreateLandingZone(ctx, sid, appAcct.ID, []string{"us-east-1"}); err == nil {
		t.Fatalf("expected member CreateLandingZone rejected")
	}
	// Enable preventive guardrail as mgmt, verify member DisableControl fails and preserves ct_state.
	if _, _, err := ct.EnableControl(ctx, sid, mgmt, ControlDisallowRootAccess, lz.SandboxOU); err != nil {
		t.Fatalf("EnableControl DisallowRootAccess: %v", err)
	}
	if _, err := ct.DisableControl(ctx, sid, appAcct.ID, ControlDisallowRootAccess, lz.SandboxOU); err == nil {
		t.Fatalf("expected member DisableControl rejected")
	}
	ecs, _ := ct.ListEnabledControls(ctx, sid)
	foundRoot := false
	for _, ec := range ecs {
		if ec.ControlIdentifier == ControlDisallowRootAccess {
			foundRoot = true
		}
	}
	if !foundRoot {
		t.Fatalf("expected ControlDisallowRootAccess to remain in ct_state after rejected member disable")
	}
	// Verify ControlDisallowRootAccess blocks member :root and allows member admin role.
	_, rootLevels, _ := orgsStore.ResolveSCPChain(ctx, sid, appAcct.ID)
	if dec := eval.Evaluate(ctx, sid, iam.EvalRequest{
		AccountID: appAcct.ID, ManagementAccountID: mgmt,
		PrincipalARN: "arn:aws:iam::" + appAcct.ID + ":root", Action: "s3:ListAllMyBuckets", Resource: "*", SCPLevels: rootLevels,
	}); dec.Allowed {
		t.Fatalf("expected member :root blocked by ControlDisallowRootAccess, got %+v", dec)
	}
	if dec := eval.Evaluate(ctx, sid, iam.EvalRequest{
		AccountID: appAcct.ID, ManagementAccountID: mgmt,
		PrincipalARN: roleARN, Action: "s3:ListAllMyBuckets", Resource: "*", SCPLevels: rootLevels,
	}); !dec.Allowed {
		t.Fatalf("expected member admin role allowed despite ControlDisallowRootAccess, got %+v", dec)
	}
	if _, err := ct.DeleteLandingZone(ctx, sid, appAcct.ID); err == nil {
		t.Fatalf("expected member DeleteLandingZone rejected")
	}

	// 6. ControlRegionDeny respects non-us-east-1 Landing Zone regions.
	sidEU := "s-ct-eu"
	lzEU, _, err := ct.CreateLandingZone(ctx, sidEU, mgmt, []string{"eu-west-1"})
	if err != nil {
		t.Fatalf("CreateLandingZone EU: %v", err)
	}
	euAcct, err := ct.ProvisionAccount(ctx, sidEU, mgmt, "EUWork", "eu@arena.local", lzEU.SandboxOU, "eu-west-1")
	if err != nil {
		t.Fatalf("ProvisionAccount EU: %v", err)
	}
	ecEU, _, err := ct.EnableControl(ctx, sidEU, mgmt, ControlRegionDeny, lzEU.SandboxOU)
	if err != nil {
		t.Fatalf("EnableControl EU region deny: %v", err)
	}
	euRole := "arn:aws:iam::" + euAcct.ID + ":role/Admin"
	_, _ = iamStore.CreateRole(ctx, sidEU, euAcct.ID, "Admin", iam.PolicyDoc{})
	_ = iamStore.PutInlinePolicy(ctx, sidEU, euRole, "All", iam.PolicyDoc{
		Version: "2012-10-17", Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sidEU)
	_, euLevels, _ := orgsStore.ResolveSCPChain(ctx, sidEU, euAcct.ID)
	if dec := eval.Evaluate(ctx, sidEU, iam.EvalRequest{
		AccountID: euAcct.ID, ManagementAccountID: mgmt, PrincipalARN: euRole, Action: "ec2:DescribeVpcs", Resource: "*",
		Context: map[string]string{"aws:RequestedRegion": "eu-west-1"}, SCPLevels: euLevels,
	}); !dec.Allowed {
		t.Fatalf("expected eu-west-1 allowed under EU Landing Zone (%s), got %+v", ecEU.Arn, dec)
	}
	if dec := eval.Evaluate(ctx, sidEU, iam.EvalRequest{
		AccountID: euAcct.ID, ManagementAccountID: mgmt, PrincipalARN: euRole, Action: "ec2:DescribeVpcs", Resource: "*",
		Context: map[string]string{"aws:RequestedRegion": "us-east-1"}, SCPLevels: euLevels,
	}); dec.Allowed {
		t.Fatalf("expected us-east-1 denied under EU Landing Zone, got %+v", dec)
	}
}

func TestControlTowerBaselinesAndOperations(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "ct_b10.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	orgsSvc := orgs.NewService(orgs.NewStore(d), eval)
	ct := NewService(d, orgsSvc, ec2cp.NewStore(d))

	ctx := context.Background()
	sid, mgmt := "s-ct-b10", "111111111111"
	lz, _, err := ct.CreateLandingZone(ctx, sid, mgmt, []string{"us-east-1"})
	if err != nil {
		t.Fatalf("CreateLandingZone: %v", err)
	}

	baselines := BuiltInBaselines("us-east-1")
	if len(baselines) < 2 {
		t.Fatalf("expected >=2 built-in baselines, got %d", len(baselines))
	}
	eb, opID, err := ct.EnableBaseline(ctx, sid, mgmt, "us-east-1", baselines[0].Arn, "4.0", lz.SandboxOU)
	if err != nil || eb.Status != "SUCCEEDED" {
		t.Fatalf("EnableBaseline: %+v err=%v", eb, err)
	}
	op, err := ct.GetControlOperation(ctx, sid, opID)
	if err != nil || op == nil || op.OperationType != "ENABLE_BASELINE" || op.Status != "SUCCEEDED" {
		t.Fatalf("GetControlOperation: %+v err=%v", op, err)
	}
	list, _ := ct.ListEnabledBaselines(ctx, sid)
	if len(list) != 1 {
		t.Fatalf("expected 1 enabled baseline, got %d", len(list))
	}
	if eb.PolicyID == "" {
		t.Fatalf("expected AWSControlTowerBaseline to create & attach governance SCP, got %+v", eb)
	}
	if len(eb.EnabledControls) < 2 {
		t.Fatalf("expected AWSControlTowerBaseline to enable detective controls, got %+v", eb.EnabledControls)
	}
	disOpID, err := ct.DisableBaseline(ctx, sid, mgmt, eb.Arn)
	if err != nil {
		t.Fatalf("DisableBaseline: %v", err)
	}
	if op2, _ := ct.GetControlOperation(ctx, sid, disOpID); op2 == nil || op2.OperationType != "DISABLE_BASELINE" {
		t.Fatalf("unexpected disable op: %+v", op2)
	}
	if pol, _ := orgsSvc.Store().GetPolicy(ctx, sid, eb.PolicyID); pol != nil {
		t.Fatalf("expected baseline SCP %s deleted on DisableBaseline", eb.PolicyID)
	}
	if after, _ := ct.ListEnabledBaselines(ctx, sid); len(after) != 0 {
		t.Fatalf("expected 0 enabled baselines after disable, got %d", len(after))
	}
}
