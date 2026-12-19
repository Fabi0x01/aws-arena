package reconciler

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

func TestReconcileInstanceUnprivilegedLimitsAndEBS(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "ec2r.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	store := ec2cp.NewStore(d)
	ctx := context.Background()
	sid := "s-ec2r"

	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "subnet", "subnet-1", ec2cp.Subnet{ID: "subnet-1", VpcID: "vpc-1", CidrBlock: "10.0.1.0/24", RouterIP: "10.0.1.1", DNSIP: "10.0.1.2"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "volume", "vol-abc", ec2cp.Volume{ID: "vol-abc", SizeGB: 10, State: "in-use", InstanceID: "i-123", Device: "/dev/xvdf"})
	inst := ec2cp.Instance{
		ID: "i-123", VpcID: "vpc-1", SubnetID: "subnet-1", InstanceType: "t3.micro",
		ImageID: "ami-arena-al2023", PrivateIP: "10.0.1.10", State: "running",
	}
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "instance", inst.ID, inst)

	fake := dockerctl.NewFakeClient()
	r := New(fake, store, Config{
		EC2AL2023Image: "aws-arena/ec2-al2023:local",
		EC2UbuntuImage: "aws-arena/ec2-ubuntu:local",
		RouterImage:    "aws-arena/vpc-router:local",
	})

	if err := r.ReconcileInstance(ctx, sid, inst); err != nil {
		t.Fatalf("ReconcileInstance error: %v", err)
	}

	var spec dockerctl.ContainerSpec
	found := false
	for _, c := range fake.Containers {
		if c.Labels["aws-arena.instance"] == "i-123" {
			spec = c
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected EC2 container created for i-123")
	}
	if !slices.Contains(spec.CapDrop, "ALL") {
		t.Errorf("expected CapDrop ALL, got %v", spec.CapDrop)
	}
	if len(spec.CapAdd) != 0 {
		t.Errorf("expected empty CapAdd on unprivileged EC2, got %v", spec.CapAdd)
	}
	for _, b := range spec.Binds {
		if strings.Contains(b, "docker.sock") {
			t.Errorf("EC2 must never mount docker.sock, got %s", b)
		}
	}
	if spec.CPUs != 1 || spec.MemoryBytes != 1024*1024*1024 || spec.PidsLimit != 256 {
		t.Errorf("unexpected t3.micro limits: cpus=%v mem=%d pids=%d", spec.CPUs, spec.MemoryBytes, spec.PidsLimit)
	}
	if !slices.Contains(spec.Binds, "aws-arena-vol-"+sid+"-vol-abc:/mnt/arena-ebs/vol-abc") {
		t.Errorf("expected EBS bind for vol-abc, got %v", spec.Binds)
	}
}
