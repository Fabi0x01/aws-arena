package reconciler

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

func TestReconcileTransitGatewayRoutesAndBlackhole(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "tgw-rec.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	store := ec2cp.NewStore(st)
	fake := dockerctl.NewFakeClient()
	_, _ = fake.EnsureNetwork(ctx, "aws-arena-mgmt", "172.30.0.0/24", false, nil)
	var execCalls []string
	fake.ExecFn = func(_ context.Context, _ string, cmd []string) (string, string, int, error) {
		execCalls = append(execCalls, strings.Join(cmd, " "))
		return "", "", 0, nil
	}
	rec := New(fake, store, Config{RouterImage: "router:local"})
	sid := "s-tgw-rec"

	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "vpc", "vpc-a", ec2cp.VPC{ID: "vpc-a", AccountID: "111111111111", Region: "us-east-1", CidrBlock: "10.10.0.0/16", State: "available"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "vpc", "vpc-b", ec2cp.VPC{ID: "vpc-b", AccountID: "111111111111", Region: "us-east-1", CidrBlock: "10.20.0.0/16", State: "available"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "subnet", "sub-a", ec2cp.Subnet{ID: "sub-a", VpcID: "vpc-a", AccountID: "111111111111", Region: "us-east-1", CidrBlock: "10.10.1.0/24", RouterIP: "10.10.1.1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "subnet", "sub-b", ec2cp.Subnet{ID: "sub-b", VpcID: "vpc-b", AccountID: "111111111111", Region: "us-east-1", CidrBlock: "10.20.1.0/24", RouterIP: "10.20.1.1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "rtb", "rtb-a", ec2cp.RouteTable{ID: "rtb-a", VpcID: "vpc-a", IsMain: true, Routes: []ec2cp.Route{{DestinationCidrBlock: "10.20.0.0/16", TransitGatewayID: "tgw-1"}}})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw", "tgw-1", ec2cp.TransitGateway{ID: "tgw-1", State: "available"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw_attach", "att-a", ec2cp.TransitGatewayVpcAttachment{ID: "att-a", TransitGatewayID: "tgw-1", VpcID: "vpc-a", State: "available", AssociationRouteTableID: "tgw-rtb-1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw_attach", "att-b", ec2cp.TransitGatewayVpcAttachment{ID: "att-b", TransitGatewayID: "tgw-1", VpcID: "vpc-b", State: "available", AssociationRouteTableID: "tgw-rtb-1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw_rtb", "tgw-rtb-1", ec2cp.TransitGatewayRouteTable{ID: "tgw-rtb-1", TransitGatewayID: "tgw-1", State: "available", AssociatedAttachmentIDs: []string{"att-a", "att-b"}, PropagatedAttachmentIDs: []string{"att-a", "att-b"}})

	if err := rec.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("ReconcileNow: %v", err)
	}
	foundReplace := false
	for _, cmd := range execCalls {
		if strings.Contains(cmd, "ip route replace 10.20.0.0/16 via 100.64.1.11") {
			foundReplace = true
		}
	}
	if !foundReplace {
		t.Fatalf("expected ip route replace 10.20.0.0/16 via 100.64.1.11, got exec=%v", execCalls)
	}

	// Blackhole 10.20.0.0/16 -> must install explicit blackhole route on next reconcile.
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw_rtb", "tgw-rtb-1", ec2cp.TransitGatewayRouteTable{
		ID: "tgw-rtb-1", TransitGatewayID: "tgw-1", State: "available",
		AssociatedAttachmentIDs: []string{"att-a", "att-b"},
		PropagatedAttachmentIDs: []string{"att-a", "att-b"},
		StaticRoutes:            []ec2cp.TransitGatewayRoute{{DestinationCidrBlock: "10.20.0.0/16", Type: "static", State: "blackhole"}},
	})
	execCalls = nil
	if err := rec.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("ReconcileNow blackhole: %v", err)
	}
	foundBlackhole := false
	for _, cmd := range execCalls {
		if strings.Contains(cmd, "ip route replace blackhole 10.20.0.0/16") {
			foundBlackhole = true
		}
	}
	if !foundBlackhole {
		t.Fatalf("expected ip route replace blackhole 10.20.0.0/16, got exec=%v", execCalls)
	}

	// Remove propagation & static route -> route must be deleted on next reconcile.
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw_rtb", "tgw-rtb-1", ec2cp.TransitGatewayRouteTable{
		ID: "tgw-rtb-1", TransitGatewayID: "tgw-1", State: "available",
		AssociatedAttachmentIDs: []string{"att-a", "att-b"},
	})
	execCalls = nil
	if err := rec.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("ReconcileNow cleanup: %v", err)
	}
	foundDel := false
	for _, cmd := range execCalls {
		if strings.Contains(cmd, "ip route del 10.20.0.0/16") {
			foundDel = true
		}
	}
	if !foundDel {
		t.Fatalf("expected ip route del 10.20.0.0/16 after removing route, got exec=%v", execCalls)
	}
}

func TestReconcileTransitGatewayStableIPsAcrossNewAttachment(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "tgw-stable.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	store := ec2cp.NewStore(st)
	fake := dockerctl.NewFakeClient()
	_, _ = fake.EnsureNetwork(ctx, "aws-arena-mgmt", "172.30.0.0/24", false, nil)
	var execCalls []string
	fake.ExecFn = func(_ context.Context, _ string, cmd []string) (string, string, int, error) {
		execCalls = append(execCalls, strings.Join(cmd, " "))
		return "", "", 0, nil
	}
	rec := New(fake, store, Config{RouterImage: "router:local"})
	sid := "s-tgw-stable"

	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "vpc", "vpc-a", ec2cp.VPC{ID: "vpc-a", AccountID: "111111111111", Region: "us-east-1", CidrBlock: "10.10.0.0/16", State: "available"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "vpc", "vpc-b", ec2cp.VPC{ID: "vpc-b", AccountID: "111111111111", Region: "us-east-1", CidrBlock: "10.20.0.0/16", State: "available"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "subnet", "sub-a", ec2cp.Subnet{ID: "sub-a", VpcID: "vpc-a", AccountID: "111111111111", Region: "us-east-1", CidrBlock: "10.10.1.0/24", RouterIP: "10.10.1.1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "subnet", "sub-b", ec2cp.Subnet{ID: "sub-b", VpcID: "vpc-b", AccountID: "111111111111", Region: "us-east-1", CidrBlock: "10.20.1.0/24", RouterIP: "10.20.1.1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "rtb", "rtb-a", ec2cp.RouteTable{ID: "rtb-a", VpcID: "vpc-a", IsMain: true, Routes: []ec2cp.Route{{DestinationCidrBlock: "10.20.0.0/16", TransitGatewayID: "tgw-1"}}})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "rtb", "rtb-b", ec2cp.RouteTable{ID: "rtb-b", VpcID: "vpc-b", IsMain: true, Routes: []ec2cp.Route{{DestinationCidrBlock: "10.10.0.0/16", TransitGatewayID: "tgw-1"}}})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw", "tgw-1", ec2cp.TransitGateway{ID: "tgw-1", State: "available"})

	// Reconcile first with only att-z (gets 100.64.1.10).
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw_attach", "att-z", ec2cp.TransitGatewayVpcAttachment{ID: "att-z", TransitGatewayID: "tgw-1", VpcID: "vpc-a", State: "available", AssociationRouteTableID: "tgw-rtb-1", CreatedAt: "2026-12-19T00:00:01Z"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw_rtb", "tgw-rtb-1", ec2cp.TransitGatewayRouteTable{ID: "tgw-rtb-1", TransitGatewayID: "tgw-1", State: "available", AssociatedAttachmentIDs: []string{"att-z"}, PropagatedAttachmentIDs: []string{"att-z"}})
	if err := rec.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("first ReconcileNow: %v", err)
	}

	// Add att-a (lexicographically smaller than att-z!) -> att-z must stay .10, att-a must get .11.
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw_attach", "att-a", ec2cp.TransitGatewayVpcAttachment{ID: "att-a", TransitGatewayID: "tgw-1", VpcID: "vpc-b", State: "available", AssociationRouteTableID: "tgw-rtb-1", CreatedAt: "2026-12-19T00:00:02Z"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw_rtb", "tgw-rtb-1", ec2cp.TransitGatewayRouteTable{ID: "tgw-rtb-1", TransitGatewayID: "tgw-1", State: "available", AssociatedAttachmentIDs: []string{"att-z", "att-a"}, PropagatedAttachmentIDs: []string{"att-z", "att-a"}})
	execCalls = nil
	if err := rec.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("second ReconcileNow: %v", err)
	}
	foundAToB := false
	foundBToA := false
	for _, cmd := range execCalls {
		if strings.Contains(cmd, "ip route replace 10.20.0.0/16 via 100.64.1.11") {
			foundAToB = true
		}
		if strings.Contains(cmd, "ip route replace 10.10.0.0/16 via 100.64.1.10") {
			foundBToA = true
		}
	}
	if !foundAToB || !foundBToA {
		t.Fatalf("expected stable routes A->B(.11) and B->A(.10), got exec=%v", execCalls)
	}

	// Remove att-a -> router for vpc-b must be disconnected, and deleting all attachments cleans up TGW network.
	_ = store.Delete(ctx, sid, "tgw_attach", "att-a")
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw_rtb", "tgw-rtb-1", ec2cp.TransitGatewayRouteTable{ID: "tgw-rtb-1", TransitGatewayID: "tgw-1", State: "available", AssociatedAttachmentIDs: []string{"att-z"}, PropagatedAttachmentIDs: []string{"att-z"}})
	if err := rec.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("third ReconcileNow: %v", err)
	}
	if _, stillConnected := rec.tgwConnected[sid+"|tgw-1"]["aws-arena-router-"+sid+"-vpc-b"]; stillConnected {
		t.Fatalf("expected vpc-b router disconnected from tgwConnected after att-a removal")
	}
}

func TestReconcileTGWPeeringInstallsCrossTGWRoutes(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "tgw-peer.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	store := ec2cp.NewStore(st)
	fake := dockerctl.NewFakeClient()
	_, _ = fake.EnsureNetwork(ctx, "aws-arena-mgmt", "172.30.0.0/24", false, nil)
	var execCalls []string
	fake.ExecFn = func(_ context.Context, _ string, cmd []string) (string, string, int, error) {
		execCalls = append(execCalls, strings.Join(cmd, " "))
		return "", "", 0, nil
	}
	rec := New(fake, store, Config{RouterImage: "router:local"})
	sid := "s-tgw-peer"

	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "vpc", "vpc-r", ec2cp.VPC{ID: "vpc-r", AccountID: "111111111111", Region: "us-east-1", CidrBlock: "10.1.0.0/16", State: "available"})
	_ = store.Put(ctx, sid, "111111111111", "us-west-2", "vpc", "vpc-a", ec2cp.VPC{ID: "vpc-a", AccountID: "111111111111", Region: "us-west-2", CidrBlock: "10.2.0.0/16", State: "available"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "subnet", "sub-r", ec2cp.Subnet{ID: "sub-r", VpcID: "vpc-r", AccountID: "111111111111", Region: "us-east-1", CidrBlock: "10.1.1.0/24", RouterIP: "10.1.1.1"})
	_ = store.Put(ctx, sid, "111111111111", "us-west-2", "subnet", "sub-a", ec2cp.Subnet{ID: "sub-a", VpcID: "vpc-a", AccountID: "111111111111", Region: "us-west-2", CidrBlock: "10.2.1.0/24", RouterIP: "10.2.1.1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw", "tgw-req", ec2cp.TransitGateway{ID: "tgw-req", State: "available"})
	_ = store.Put(ctx, sid, "111111111111", "us-west-2", "tgw", "tgw-acc", ec2cp.TransitGateway{ID: "tgw-acc", State: "available"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw_attach", "att-r", ec2cp.TransitGatewayVpcAttachment{ID: "att-r", TransitGatewayID: "tgw-req", VpcID: "vpc-r", State: "available"})
	_ = store.Put(ctx, sid, "111111111111", "us-west-2", "tgw_attach", "att-a", ec2cp.TransitGatewayVpcAttachment{ID: "att-a", TransitGatewayID: "tgw-acc", VpcID: "vpc-a", State: "available"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw_peer", "peer-1", ec2cp.TransitGatewayPeeringAttachment{ID: "peer-1", RequesterTGWID: "tgw-req", AccepterTGWID: "tgw-acc", State: "available"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw_rtb", "rtb-req", ec2cp.TransitGatewayRouteTable{
		ID: "rtb-req", TransitGatewayID: "tgw-req", State: "available",
		StaticRoutes: []ec2cp.TransitGatewayRoute{{DestinationCidrBlock: "10.2.0.0/16", AttachmentID: "peer-1", Type: "static", State: "active"}},
	})
	_ = store.Put(ctx, sid, "111111111111", "us-west-2", "tgw_rtb", "rtb-acc", ec2cp.TransitGatewayRouteTable{
		ID: "rtb-acc", TransitGatewayID: "tgw-acc", State: "available",
		StaticRoutes: []ec2cp.TransitGatewayRoute{{DestinationCidrBlock: "10.1.0.0/16", AttachmentID: "peer-1", Type: "static", State: "active"}},
	})

	if err := rec.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("ReconcileNow: %v", err)
	}
	foundReq, foundAcc := false, false
	for _, cmd := range execCalls {
		if strings.Contains(cmd, "ip route replace 10.2.0.0/16 via 100.65.") {
			foundReq = true
		}
		if strings.Contains(cmd, "ip route replace 10.1.0.0/16 via 100.65.") {
			foundAcc = true
		}
	}
	if !foundReq || !foundAcc {
		t.Fatalf("expected cross-TGW peering routes on both sides (req=%v acc=%v), exec=%v", foundReq, foundAcc, execCalls)
	}
}
