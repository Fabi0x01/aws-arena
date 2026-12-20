package elbv2

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

func TestM19TCPProxyPauseAndResume(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(filepath.Join(t.TempDir(), "elb_m19.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	fake := dockerctl.NewFakeClient()
	_, _ = fake.EnsureNetwork(ctx, "aws-arena-mgmt", "172.30.0.0/24", true, nil)
	ec2Store := ec2cp.NewStore(d)
	sid := "s-elb-m19"
	acct := "111111111111"
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "subnet", "sub-1", ec2cp.Subnet{
		ID: "sub-1", VpcID: "vpc-1", AccountID: acct, Region: "us-east-1", CidrBlock: "10.0.1.0/24", RouterIP: "10.0.1.1",
	})

	mgr := NewTCPProxyManager(fake, NewStore(d), ec2Store, nil, "aws-arena/vpc-router:local")
	rec, err := mgr.Attach(ctx, sid, acct, "us-east-1", "rds", "db-1", "sub-1", nil, 5432, "10.0.2.10:5432", 0)
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}

	if err := mgr.PauseSession(ctx, sid); err != nil {
		t.Fatalf("PauseSession: %v", err)
	}
	if len(fake.Removed) != 0 {
		t.Fatalf("expected no container removal on PauseSession, got %v", fake.Removed)
	}
	if info, err := fake.InspectContainer(ctx, rec.ContainerID); err != nil || !info.Paused {
		t.Fatalf("expected proxy container paused, got info=%+v err=%v", info, err)
	}
	if _, err := mgr.Attach(ctx, sid, acct, "us-east-1", "rds", "db-2", "sub-1", nil, 5432, "10.0.2.11:5432", 0); err == nil {
		t.Fatalf("expected Attach to fail while paused")
	}

	if err := mgr.ResumeSession(ctx, sid); err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	if info, err := fake.InspectContainer(ctx, rec.ContainerID); err != nil || info.Paused {
		t.Fatalf("expected proxy container unpaused, got info=%+v err=%v", info, err)
	}
}
