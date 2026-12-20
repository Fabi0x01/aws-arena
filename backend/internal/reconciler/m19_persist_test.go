package reconciler

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

func TestM19ReconcilerPauseResumeTunnelTokenAndIPAM(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(filepath.Join(t.TempDir(), "rec_m19.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	store := ec2cp.NewStore(d)
	fake := dockerctl.NewFakeClient()
	_, _ = fake.EnsureNetwork(ctx, "aws-arena-mgmt", "172.30.0.0/24", true, nil)
	r := New(fake, store, Config{RouterImage: "aws-arena/vpc-router:local", EC2AL2023Image: "aws-arena/ec2:local"})

	sid := "s-rec-m19"
	acct := "111111111111"
	r.SetTunnelToken(sid, "fixed-token-123")
	if got := r.TunnelToken(sid); got != "fixed-token-123" {
		t.Fatalf("expected fixed tunnel token, got %q", got)
	}

	_ = store.Put(ctx, sid, acct, "us-east-1", "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", AccountID: acct, Region: "us-east-1", CidrBlock: "10.0.0.0/16"})
	_ = store.Put(ctx, sid, acct, "us-east-1", "subnet", "sub-1", ec2cp.Subnet{ID: "sub-1", VpcID: "vpc-1", AccountID: acct, Region: "us-east-1", CidrBlock: "10.0.1.0/24", RouterIP: "10.0.1.1"})
	_ = store.Put(ctx, sid, acct, "us-east-1", "vpc", "vpc-2", ec2cp.VPC{ID: "vpc-2", AccountID: acct, Region: "us-east-1", CidrBlock: "10.1.0.0/16"})
	_ = store.Put(ctx, sid, acct, "us-east-1", "subnet", "sub-2", ec2cp.Subnet{ID: "sub-2", VpcID: "vpc-2", AccountID: acct, Region: "us-east-1", CidrBlock: "10.1.1.0/24", RouterIP: "10.1.1.1"})
	_ = store.Put(ctx, sid, acct, "us-east-1", "instance", "i-1", ec2cp.Instance{
		ID: "i-1", AccountID: acct, Region: "us-east-1", VpcID: "vpc-1", SubnetID: "sub-1", PrivateIP: "10.0.1.10", State: "running",
	})
	_ = store.Put(ctx, sid, acct, "us-east-1", "peering", "pcx-1", ec2cp.VpcPeering{
		ID: "pcx-1", RequesterVpcID: "vpc-1", AccepterVpcID: "vpc-2", Status: "active",
	})
	_ = store.Put(ctx, sid, acct, "us-east-1", "tgw", "tgw-1", ec2cp.TransitGateway{
		ID: "tgw-1", AccountID: acct, Region: "us-east-1", State: "available",
	})
	_ = store.Put(ctx, sid, acct, "us-east-1", "tgw_attach", "tgw-attach-1", ec2cp.TransitGatewayVpcAttachment{
		ID: "tgw-attach-1", TransitGatewayID: "tgw-1", VpcID: "vpc-1", State: "available",
	})

	if err := r.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("ReconcileNow: %v", err)
	}

	router1 := "aws-arena-router-" + sid + "-vpc-1"
	inst1 := instanceContainerName(sid, "i-1")
	pcxNet := "aws-arena-pcx-" + sid + "-pcx-1"
	tgwNet := "aws-arena-tgw-" + sid + "-tgw-1"

	// Pre-populate non-default slots in a fresh reconciler to prove existing subnets are preserved.
	r2 := New(fake, store, Config{RouterImage: "aws-arena/vpc-router:local", EC2AL2023Image: "aws-arena/ec2:local"})
	fake.Networks[pcxNet] = dockerctl.FakeNetwork{Name: pcxNet, Subnet: "100.65.42.0/30", Labels: map[string]string{"aws-arena.session": sid}, Containers: map[string]string{}}
	fake.Networks[tgwNet] = dockerctl.FakeNetwork{Name: tgwNet, Subnet: "100.64.17.0/24", Labels: map[string]string{"aws-arena.session": sid}, Containers: map[string]string{}}

	fake.Removed = nil
	if err := r.PauseSession(ctx, sid); err != nil {
		t.Fatalf("PauseSession: %v", err)
	}
	if len(fake.Removed) != 0 {
		t.Fatalf("expected no removals on PauseSession, got %v", fake.Removed)
	}
	for _, cid := range []string{router1, inst1} {
		info, err := fake.InspectContainer(ctx, cid)
		if err != nil || !info.Paused {
			t.Fatalf("expected %s paused, got info=%+v err=%v", cid, info, err)
		}
	}

	// ReconcileInstance on a paused EC2 container must unpause it.
	if err := r2.ReconcileInstance(ctx, sid, ec2cp.Instance{
		ID: "i-1", AccountID: acct, Region: "us-east-1", VpcID: "vpc-1", SubnetID: "sub-1", PrivateIP: "10.0.1.10", State: "running",
	}); err != nil {
		t.Fatalf("ReconcileInstance paused: %v", err)
	}
	if info, _ := fake.InspectContainer(ctx, inst1); info.Paused {
		t.Fatalf("expected ReconcileInstance to unpause %s", inst1)
	}

	// ResumeSession must unpause router1 and preserve pcx/tgw slots on reconcile.
	if err := r2.ResumeSession(ctx, sid); err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	if info, _ := fake.InspectContainer(ctx, router1); info.Paused {
		t.Fatalf("expected router %s unpaused after ResumeSession", router1)
	}
	if err := r2.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("ReconcileNow r2: %v", err)
	}
	if got := r2.pcxSlot[sid+"|pcx-1"]; got != 42 {
		t.Fatalf("expected pcx slot 42 preserved from existing network, got %d", got)
	}
	if got := r2.tgwSlot[sid+"|tgw-1"]; got != 17 {
		t.Fatalf("expected tgw slot 17 preserved from existing network, got %d", got)
	}
}

func TestM19ReconcilerIPAMPreScanCrossAndIntraSession(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(filepath.Join(t.TempDir(), "rec_ipam.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	store := ec2cp.NewStore(d)
	fake := dockerctl.NewFakeClient()
	_, _ = fake.EnsureNetwork(ctx, "aws-arena-mgmt", "172.30.0.0/24", true, nil)

	otherSID := "s-other"
	sid := "s-main"
	acct := "111111111111"

	// Cross-session networks occupying slot 1 for both peering and TGW.
	_, _ = fake.EnsureNetwork(ctx, "aws-arena-pcx-"+otherSID+"-pcx-other", "100.65.1.0/30", true, map[string]string{
		"aws-arena.session": otherSID,
		"aws-arena.role":    "vpc",
	})
	_, _ = fake.EnsureNetwork(ctx, "aws-arena-tgw-"+otherSID+"-tgw-other", "100.64.1.0/24", true, map[string]string{
		"aws-arena.session": otherSID,
		"aws-arena.role":    "tgw",
	})

	// Intra-session existing networks for pcx-2 (slot 2) and tgw-2 (slot 2), while pcx-1 and tgw-1 are brand new.
	_, _ = fake.EnsureNetwork(ctx, "aws-arena-pcx-"+sid+"-pcx-2", "100.65.2.0/30", true, map[string]string{
		"aws-arena.session": sid,
		"aws-arena.role":    "vpc",
	})
	_, _ = fake.EnsureNetwork(ctx, "aws-arena-tgw-"+sid+"-tgw-2", "100.64.2.0/24", true, map[string]string{
		"aws-arena.session": sid,
		"aws-arena.role":    "tgw",
	})

	_ = store.Put(ctx, sid, acct, "us-east-1", "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", AccountID: acct, Region: "us-east-1", CidrBlock: "10.0.0.0/16"})
	_ = store.Put(ctx, sid, acct, "us-east-1", "subnet", "sub-1", ec2cp.Subnet{ID: "sub-1", VpcID: "vpc-1", AccountID: acct, Region: "us-east-1", CidrBlock: "10.0.1.0/24", RouterIP: "10.0.1.1"})
	_ = store.Put(ctx, sid, acct, "us-east-1", "vpc", "vpc-2", ec2cp.VPC{ID: "vpc-2", AccountID: acct, Region: "us-east-1", CidrBlock: "10.1.0.0/16"})
	_ = store.Put(ctx, sid, acct, "us-east-1", "subnet", "sub-2", ec2cp.Subnet{ID: "sub-2", VpcID: "vpc-2", AccountID: acct, Region: "us-east-1", CidrBlock: "10.1.1.0/24", RouterIP: "10.1.1.1"})

	// Note: pcx-1 and tgw-1 sort BEFORE pcx-2 and tgw-2.
	_ = store.Put(ctx, sid, acct, "us-east-1", "peering", "pcx-1", ec2cp.VpcPeering{ID: "pcx-1", RequesterVpcID: "vpc-1", AccepterVpcID: "vpc-2", Status: "active"})
	_ = store.Put(ctx, sid, acct, "us-east-1", "peering", "pcx-2", ec2cp.VpcPeering{ID: "pcx-2", RequesterVpcID: "vpc-1", AccepterVpcID: "vpc-2", Status: "active"})
	_ = store.Put(ctx, sid, acct, "us-east-1", "tgw", "tgw-1", ec2cp.TransitGateway{ID: "tgw-1", AccountID: acct, Region: "us-east-1", State: "available"})
	_ = store.Put(ctx, sid, acct, "us-east-1", "tgw", "tgw-2", ec2cp.TransitGateway{ID: "tgw-2", AccountID: acct, Region: "us-east-1", State: "available"})
	_ = store.Put(ctx, sid, acct, "us-east-1", "tgw_attach", "tgw-attach-1", ec2cp.TransitGatewayVpcAttachment{ID: "tgw-attach-1", TransitGatewayID: "tgw-1", VpcID: "vpc-1", State: "available"})
	_ = store.Put(ctx, sid, acct, "us-east-1", "tgw_attach", "tgw-attach-2", ec2cp.TransitGatewayVpcAttachment{ID: "tgw-attach-2", TransitGatewayID: "tgw-2", VpcID: "vpc-2", State: "available"})

	r := New(fake, store, Config{RouterImage: "aws-arena/vpc-router:local", EC2AL2023Image: "aws-arena/ec2:local"})
	if err := r.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("ReconcileNow: %v", err)
	}

	if got := r.pcxSlot[sid+"|pcx-2"]; got != 2 {
		t.Fatalf("expected existing pcx-2 to preserve slot 2, got %d", got)
	}
	if got := r.pcxSlot[sid+"|pcx-1"]; got != 3 {
		t.Fatalf("expected new pcx-1 to skip cross-session slot 1 and intra-session slot 2 and allocate slot 3, got %d", got)
	}
	if got := r.tgwSlot[sid+"|tgw-2"]; got != 2 {
		t.Fatalf("expected existing tgw-2 to preserve slot 2, got %d", got)
	}
	if got := r.tgwSlot[sid+"|tgw-1"]; got != 3 {
		t.Fatalf("expected new tgw-1 to skip cross-session slot 1 and intra-session slot 2 and allocate slot 3, got %d", got)
	}
}

func TestM19ReconcileInstanceRespectsStopped(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(filepath.Join(t.TempDir(), "rec_stopped.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	store := ec2cp.NewStore(d)
	fake := dockerctl.NewFakeClient()
	_, _ = fake.EnsureNetwork(ctx, "aws-arena-mgmt", "172.30.0.0/24", true, nil)
	r := New(fake, store, Config{RouterImage: "aws-arena/vpc-router:local", EC2AL2023Image: "aws-arena/ec2:local"})

	sid := "s-stop-guard"
	acct := "111111111111"
	_ = store.Put(ctx, sid, acct, "us-east-1", "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", AccountID: acct, Region: "us-east-1", CidrBlock: "10.0.0.0/16"})
	_ = store.Put(ctx, sid, acct, "us-east-1", "subnet", "sub-1", ec2cp.Subnet{ID: "sub-1", VpcID: "vpc-1", AccountID: acct, Region: "us-east-1", CidrBlock: "10.0.1.0/24", RouterIP: "10.0.1.1"})
	inst := ec2cp.Instance{ID: "i-1", AccountID: acct, Region: "us-east-1", VpcID: "vpc-1", SubnetID: "sub-1", PrivateIP: "10.0.1.10", State: "running"}
	_ = store.Put(ctx, sid, acct, "us-east-1", "instance", "i-1", inst)

	if err := r.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("ReconcileNow: %v", err)
	}
	if err := r.PauseSession(ctx, sid); err != nil {
		t.Fatalf("PauseSession: %v", err)
	}

	// ReconcileInstance while stopped must NOT unpause the EC2 container.
	if err := r.ReconcileInstance(ctx, sid, inst); err != nil {
		t.Fatalf("ReconcileInstance while stopped: %v", err)
	}
	if info, err := fake.InspectContainer(ctx, instanceContainerName(sid, "i-1")); err != nil || !info.Paused {
		t.Fatalf("expected container to remain paused while stopped, got info=%+v err=%v", info, err)
	}
}
