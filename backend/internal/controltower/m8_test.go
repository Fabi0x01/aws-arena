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

func TestM8ControlTower14GuardrailsAndDetectiveChecks(t *testing.T) {
	if got := len(BuiltInCatalog()); got != 14 {
		t.Fatalf("expected 14 guardrails in BuiltInCatalog, got %d", got)
	}
	d, err := db.Open(filepath.Join(t.TempDir(), "ct-m8.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	ist := iam.NewStore(d)
	ev := iam.NewEvaluator(ist)
	osvc := orgs.NewService(orgs.NewStore(d), ev)
	ec2st := ec2cp.NewStore(d)
	svc := NewService(d, osvc, ec2st)
	svc.SetIAMStore(ist)
	ctx := context.Background()
	sid, mgmt := "s-ct8", "111111111111"

	lz, _, err := svc.CreateLandingZone(ctx, sid, mgmt, []string{"us-east-1"})
	if err != nil {
		t.Fatalf("CreateLandingZone: %v", err)
	}
	a, err := svc.ProvisionAccount(ctx, sid, mgmt, "App", "app@arena.local", lz.SandboxOU, "us-east-1")
	if err != nil {
		t.Fatalf("ProvisionAccount: %v", err)
	}

	// Seed violations: open RDP SG, IMDSv1 instance, VPC without flow log, IAM wildcard role without boundary.
	_ = ec2st.Put(ctx, sid, a.ID, "us-east-1", "vpc", "vpc-nofl", ec2cp.VPC{ID: "vpc-nofl", AccountID: a.ID, Region: "us-east-1", CidrBlock: "10.0.0.0/16", State: "available"})
	_ = ec2st.Put(ctx, sid, a.ID, "us-east-1", "sg", "sg-rdp", ec2cp.SecurityGroup{ID: "sg-rdp", AccountID: a.ID, Region: "us-east-1", Ingress: []ec2cp.SGRule{{Protocol: "tcp", FromPort: 3389, ToPort: 3389, CidrIP: "0.0.0.0/0"}}})
	_ = ec2st.Put(ctx, sid, a.ID, "us-east-1", "instance", "i-v1", ec2cp.Instance{ID: "i-v1", AccountID: a.ID, Region: "us-east-1", State: "running", HttpTokens: "optional"})
	roleARN, _ := ist.CreateRole(ctx, sid, a.ID, "OpenAdmin", iam.PolicyDoc{})
	_ = ist.PutInlinePolicy(ctx, sid, roleARN, "All", iam.PolicyDoc{Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}}})

	for _, cid := range []string{ControlDetectPublicSGRDP, ControlDetectIMDSv1, ControlDetectVPCNoFlowLogs, ControlDetectIAMAdminNoBound} {
		if _, _, err := svc.EnableControl(ctx, sid, mgmt, cid, lz.SandboxOU); err != nil {
			t.Fatalf("EnableControl %s: %v", cid, err)
		}
	}

	findings, err := svc.EvaluateCompliance(ctx, sid)
	if err != nil {
		t.Fatalf("EvaluateCompliance: %v", err)
	}
	nonComp := map[string]bool{}
	for _, f := range findings {
		if f.Status == "NON_COMPLIANT" {
			nonComp[f.ControlIdentifier] = true
		}
	}
	for _, cid := range []string{ControlDetectPublicSGRDP, ControlDetectIMDSv1, ControlDetectVPCNoFlowLogs, ControlDetectIAMAdminNoBound} {
		if !nonComp[cid] {
			t.Fatalf("expected NON_COMPLIANT finding for %s, got %+v", cid, findings)
		}
	}

	// Managed wildcard policy without boundary must also trigger DETECT_IAM_ADMIN_NO_BOUNDARY.
	polARN, _ := ist.CreatePolicy(ctx, sid, a.ID, "FullAdmin", iam.PolicyDoc{Statement: []iam.Statement{{Effect: "allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}}})
	uARN, _ := ist.CreateUser(ctx, sid, a.ID, "managed-admin")
	_ = ist.AttachManagedPolicy(ctx, sid, uARN, polARN)
	findings2, _ := svc.EvaluateCompliance(ctx, sid)
	sawManaged := false
	for _, f := range findings2 {
		if f.ControlIdentifier == ControlDetectIAMAdminNoBound && f.ResourceID == uARN && f.Status == "NON_COMPLIANT" {
			sawManaged = true
		}
	}
	if !sawManaged {
		t.Fatalf("expected NON_COMPLIANT finding for managed-admin user %s, got %+v", uARN, findings2)
	}
}
