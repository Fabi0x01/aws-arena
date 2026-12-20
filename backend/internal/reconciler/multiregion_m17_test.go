package reconciler

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

func TestReconcilerSessionScopedMapsAndTGWSlotCollision(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "rec-mr.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	store := ec2cp.NewStore(st)
	fake := dockerctl.NewFakeClient()
	_, _ = fake.EnsureNetwork(ctx, "aws-arena-mgmt", "172.30.0.0/24", false, nil)
	// Pre-occupy 100.64.1.0/24 and 100.64.2.0/24 on host Docker bridges so TGW must pick slot 3.
	fake.BridgeCIDRs = []string{"100.64.1.0/24"}
	rec := New(fake, store, Config{RouterImage: "router:local"})

	s1, s2 := "sess-1", "sess-2"
	// Session 1 and Session 2 share the same VPC ID "vpc-same" and EIP "198.51.100.10".
	_ = store.Put(ctx, s1, "111111111111", "us-east-1", "vpc", "vpc-same", ec2cp.VPC{ID: "vpc-same", AccountID: "111111111111", Region: "us-east-1", CidrBlock: "100.64.2.0/24", State: "available"})
	_ = store.Put(ctx, s1, "111111111111", "us-east-1", "subnet", "sub-1", ec2cp.Subnet{ID: "sub-1", VpcID: "vpc-same", AccountID: "111111111111", Region: "us-east-1", CidrBlock: "10.10.1.0/24", RouterIP: "10.10.1.1"})
	_ = store.Put(ctx, s1, "111111111111", "us-east-1", "instance", "i-same", ec2cp.Instance{ID: "i-same", AccountID: "111111111111", Region: "us-east-1", VpcID: "vpc-same", SubnetID: "sub-1", PrivateIP: "10.10.1.10", PublicIP: "198.51.100.10", State: "running"})
	_ = store.Put(ctx, s1, "111111111111", "us-east-1", "tgw", "tgw-1", ec2cp.TransitGateway{ID: "tgw-1", State: "available"})
	_ = store.Put(ctx, s1, "111111111111", "us-east-1", "tgw_attach", "att-1", ec2cp.TransitGatewayVpcAttachment{ID: "att-1", TransitGatewayID: "tgw-1", VpcID: "vpc-same", State: "available"})

	_ = store.Put(ctx, s2, "111111111111", "us-east-1", "vpc", "vpc-same", ec2cp.VPC{ID: "vpc-same", AccountID: "111111111111", Region: "us-east-1", CidrBlock: "10.20.0.0/16", State: "available"})
	_ = store.Put(ctx, s2, "111111111111", "us-east-1", "subnet", "sub-2", ec2cp.Subnet{ID: "sub-2", VpcID: "vpc-same", AccountID: "111111111111", Region: "us-east-1", CidrBlock: "10.20.1.0/24", RouterIP: "10.20.1.1"})
	_ = store.Put(ctx, s2, "111111111111", "us-east-1", "instance", "i-same", ec2cp.Instance{ID: "i-same", AccountID: "111111111111", Region: "us-east-1", VpcID: "vpc-same", SubnetID: "sub-2", PrivateIP: "10.20.1.10", PublicIP: "198.51.100.10", State: "running"})

	if err := rec.ReconcileNow(ctx, s1); err != nil {
		t.Fatalf("ReconcileNow s1: %v", err)
	}
	if err := rec.ReconcileNow(ctx, s2); err != nil {
		t.Fatalf("ReconcileNow s2: %v", err)
	}

	// TGW slot must have skipped 1 (BridgeCIDRs) and 2 (VPC CIDR) -> picked 3.
	if got := fake.Networks["aws-arena-tgw-"+s1+"-tgw-1"].Subnet; got != "100.64.3.0/24" {
		t.Fatalf("expected TGW subnet to skip colliding slots 1 & 2 and pick 100.64.3.0/24, got %q", got)
	}

	// Session-scoped router lookup must distinguish s1 and s2.
	if r1 := rec.RouterForVPCSession(s1, "vpc-same"); r1 != "aws-arena-router-"+s1+"-vpc-same" {
		t.Fatalf("unexpected router for s1: %q", r1)
	}
	if r2 := rec.RouterForVPCSession(s2, "vpc-same"); r2 != "aws-arena-router-"+s2+"-vpc-same" {
		t.Fatalf("unexpected router for s2: %q", r2)
	}

	// Tearing down s1 MUST NOT wipe s2's maps.
	if err := rec.TeardownSession(ctx, s1); err != nil {
		t.Fatalf("TeardownSession s1: %v", err)
	}
	if r1 := rec.RouterForVPCSession(s1, "vpc-same"); r1 != "" {
		t.Fatalf("expected s1 router cleared after teardown, got %q", r1)
	}
	if r2 := rec.RouterForVPCSession(s2, "vpc-same"); r2 != "aws-arena-router-"+s2+"-vpc-same" {
		t.Fatalf("expected s2 router preserved after s1 teardown, got %q", r2)
	}
}
