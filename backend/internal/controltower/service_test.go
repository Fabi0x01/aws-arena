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
}
