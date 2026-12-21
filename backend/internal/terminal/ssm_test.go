package terminal

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
)

func TestCheckSSMReadinessGatesProfileIAMAndVPCPath(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "ssm.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	ec2Store := ec2cp.NewStore(d)
	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	h := NewHandler(dockerctl.NewFakeClient(), ec2Store, nil)
	h.SetIAM(iamStore, eval)

	ctx := context.Background()
	sid := "s-ssm"
	acct := "111111111111"

	// 1. Missing instance profile -> 403.
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "instance", "i-1", ec2cp.Instance{
		ID: "i-1", AccountID: acct, VpcID: "vpc-1", SubnetID: "sub-priv", State: "running",
	})
	if code, _ := h.CheckSSMReadiness(ctx, sid, acct, "i-1"); code != http.StatusForbidden {
		t.Fatalf("expected 403 without instance profile, got %d", code)
	}

	// 2. Profile attached, no IAM permission -> 403.
	roleARN, _ := iamStore.CreateRole(ctx, sid, acct, "SSMRole", iam.PolicyDoc{})
	eval.Invalidate(sid)
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "instance", "i-1", ec2cp.Instance{
		ID: "i-1", AccountID: acct, VpcID: "vpc-1", SubnetID: "sub-priv", State: "running", IamInstanceProfileARN: roleARN,
	})
	if code, _ := h.CheckSSMReadiness(ctx, sid, acct, "i-1"); code != http.StatusForbidden {
		t.Fatalf("expected 403 without SSM IAM permissions, got %d", code)
	}

	// 3. IAM allowed, isolated private subnet (no IGW/NAT/VPCE) -> 502.
	_ = iamStore.PutInlinePolicy(ctx, sid, roleARN, "SSM", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"ssm:StartSession", "ssmmessages:CreateControlChannel"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sid)
	if code, _ := h.CheckSSMReadiness(ctx, sid, acct, "i-1"); code != http.StatusBadGateway {
		t.Fatalf("expected 502 for isolated subnet missing SSM VPCEs, got %d", code)
	}

	// 4. Add all 3 Interface VPCEs -> 200 OK.
	for _, svc := range []string{"ssm", "ssmmessages", "ec2messages"} {
		_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "vpce", "vpce-"+svc, ec2cp.VpcEndpoint{
			ID: "vpce-" + svc, AccountID: acct, VpcID: "vpc-1", Type: "Interface",
			ServiceName: "com.amazonaws.us-east-1." + svc, State: "available",
		})
	}
	if code, msg := h.CheckSSMReadiness(ctx, sid, acct, "i-1"); code != http.StatusOK {
		t.Fatalf("expected 200 with IAM + 3 SSM VPCEs, got %d: %s", code, msg)
	}

	// 5. AWS-managed AmazonSSMManagedInstanceCore passes readiness (ssmmessages:CreateControlChannel + ssm:UpdateInstanceInformation).
	managedRole, _ := iamStore.CreateRole(ctx, sid, acct, "ManagedSSMRole", iam.PolicyDoc{})
	_ = iamStore.AttachManagedPolicy(ctx, sid, managedRole, "arn:aws:iam::aws:policy/AmazonSSMManagedInstanceCore")
	eval.Invalidate(sid)
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "instance", "i-managed", ec2cp.Instance{
		ID: "i-managed", AccountID: acct, VpcID: "vpc-1", SubnetID: "sub-priv", State: "running", IamInstanceProfileARN: managedRole,
	})
	if code, msg := h.CheckSSMReadiness(ctx, sid, acct, "i-managed"); code != http.StatusOK {
		t.Fatalf("expected 200 for AmazonSSMManagedInstanceCore, got %d: %s", code, msg)
	}

	// 6. Cross-account caller denied -> 404.
	if code, _ := h.CheckSSMReadiness(ctx, sid, "222222222222", "i-1"); code != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-account SSM access, got %d", code)
	}
}
