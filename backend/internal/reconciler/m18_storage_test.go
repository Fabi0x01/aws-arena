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

func TestM18PersistentStopStartRebootCustomAMIAndHotAttach(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "m18r.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	store := ec2cp.NewStore(d)
	ctx := context.Background()
	sid := "s-m18"
	acct := "111111111111"
	reg := "us-east-1"

	_ = store.Put(ctx, sid, acct, reg, "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", AccountID: acct, Region: reg, CidrBlock: "10.0.0.0/16"})
	_ = store.Put(ctx, sid, acct, reg, "subnet", "subnet-1", ec2cp.Subnet{ID: "subnet-1", VpcID: "vpc-1", AccountID: acct, Region: reg, CidrBlock: "10.0.1.0/24", RouterIP: "10.0.1.1"})
	inst := ec2cp.Instance{
		ID: "i-1", AccountID: acct, Region: reg, VpcID: "vpc-1", SubnetID: "subnet-1",
		InstanceType: "t3.micro", ImageID: "ami-arena-al2023", PrivateIP: "10.0.1.10",
		UserData: "IyEvYmluL3NoCmVjaG8gaGk=", State: "running",
	}
	_ = store.Put(ctx, sid, acct, reg, "instance", inst.ID, inst)

	fake := dockerctl.NewFakeClient()
	r := New(fake, store, Config{
		EC2AL2023Image: "aws-arena/ec2-al2023:local",
		EC2UbuntuImage: "aws-arena/ec2-ubuntu:local",
		RouterImage:    "aws-arena/vpc-router:local",
	})

	// 1. First launch creates container.
	if err := r.ReconcileInstance(ctx, sid, inst); err != nil {
		t.Fatalf("initial ReconcileInstance: %v", err)
	}
	ctrName := instanceContainerName(sid, inst.ID)
	if _, ok := fake.Containers[ctrName]; !ok {
		t.Fatalf("expected container %s created", ctrName)
	}

	// 2. Persistent stop calls StopContainer, NOT StopRemoveContainer.
	inst.State = "stopped"
	_ = store.Put(ctx, sid, acct, reg, "instance", inst.ID, inst)
	if err := r.ReconcileInstance(ctx, sid, inst); err != nil {
		t.Fatalf("stop ReconcileInstance: %v", err)
	}
	if !slices.Contains(fake.Stopped, ctrName) {
		t.Fatalf("expected StopContainer called for %s, got %v", ctrName, fake.Stopped)
	}
	if slices.Contains(fake.Removed, "container:"+ctrName) {
		t.Fatalf("stopped instance must NOT be removed: %v", fake.Removed)
	}

	// 3. Start calls StartContainer (no recreate, no re-run of user-data).
	execCalls := 0
	fake.ExecFn = func(_ context.Context, _ string, _ []string) (string, string, int, error) {
		execCalls++
		return "", "", 0, nil
	}
	inst.State = "running"
	_ = store.Put(ctx, sid, acct, reg, "instance", inst.ID, inst)
	if err := r.ReconcileInstance(ctx, sid, inst); err != nil {
		t.Fatalf("start ReconcileInstance: %v", err)
	}
	if !slices.Contains(fake.Started, ctrName) {
		t.Fatalf("expected StartContainer called for %s, got %v", ctrName, fake.Started)
	}
	if execCalls != 0 {
		t.Fatalf("expected no user-data exec on persistent start, got %d", execCalls)
	}

	// 4. RebootInstance calls RestartContainer.
	if err := r.RebootInstance(ctx, sid, inst); err != nil {
		t.Fatalf("RebootInstance: %v", err)
	}
	if !slices.Contains(fake.Restarted, ctrName) {
		t.Fatalf("expected RestartContainer called for %s, got %v", ctrName, fake.Restarted)
	}

	// 5. Hot-attach EBS volume commits rootfs, removes old container, recreates from temp image, and cleans up temp image.
	_ = store.Put(ctx, sid, acct, reg, "volume", "vol-hot", ec2cp.Volume{
		ID: "vol-hot", AccountID: acct, Region: reg, State: "in-use", InstanceID: inst.ID, Device: "/dev/xvdf",
	})
	if err := r.ReconcileInstance(ctx, sid, inst); err != nil {
		t.Fatalf("hot-attach ReconcileInstance: %v", err)
	}
	if len(fake.Commits) != 1 || fake.Commits[0].Labels["aws-arena.role"] != "temp-rebind" {
		t.Fatalf("expected temp-rebind commit on hot-attach, got %+v", fake.Commits)
	}
	tmpImg := fake.Commits[0].ImageID
	if !slices.Contains(fake.RemovedImages, tmpImg) {
		t.Fatalf("expected temp-rebind image %s removed after hot-attach, got %v", tmpImg, fake.RemovedImages)
	}
	recreated := fake.Containers[ctrName]
	if recreated.Image != tmpImg || recreated.IP != "10.0.1.10" || !slices.Contains(recreated.Binds, ebsVolumeName(sid, "vol-hot")+":/mnt/arena-ebs/vol-hot") {
		t.Fatalf("unexpected recreated container spec: %+v", recreated)
	}

	// 6. CreateImage commits session-labeled AMI image and new instance boots from it.
	amiDocker, err := r.CreateImageFromInstance(ctx, sid, inst, "ami-custom1")
	if err != nil {
		t.Fatalf("CreateImageFromInstance: %v", err)
	}
	_ = store.Put(ctx, sid, acct, reg, "image", "ami-custom1", ec2cp.Image{
		ID: "ami-custom1", AccountID: acct, Region: reg, DockerImage: amiDocker, State: "available",
	})
	inst2 := ec2cp.Instance{
		ID: "i-2", AccountID: acct, Region: reg, VpcID: "vpc-1", SubnetID: "subnet-1",
		InstanceType: "t3.micro", ImageID: "ami-custom1", PrivateIP: "10.0.1.11", State: "running",
	}
	_ = store.Put(ctx, sid, acct, reg, "instance", inst2.ID, inst2)
	if err := r.ReconcileInstance(ctx, sid, inst2); err != nil {
		t.Fatalf("custom AMI launch: %v", err)
	}
	if got := fake.Containers[instanceContainerName(sid, inst2.ID)].Image; got != amiDocker {
		t.Fatalf("expected i-2 booted from custom AMI %s, got %s", amiDocker, got)
	}

	// 7. Terminate removes container completely.
	inst2.State = "terminated"
	_ = store.Put(ctx, sid, acct, reg, "instance", inst2.ID, inst2)
	if err := r.ReconcileInstance(ctx, sid, inst2); err != nil {
		t.Fatalf("terminate ReconcileInstance: %v", err)
	}
	if _, ok := fake.Containers[instanceContainerName(sid, inst2.ID)]; ok {
		t.Fatalf("expected terminated container removed")
	}

	// 8. TeardownSession removes session-labeled images with 0 leaks.
	if err := r.TeardownSession(ctx, sid); err != nil {
		t.Fatalf("TeardownSession: %v", err)
	}
	if left, _ := fake.ListImagesByLabel(ctx, "aws-arena.session", sid); len(left) != 0 {
		t.Fatalf("expected 0 session images after TeardownSession, got %v", left)
	}
}

func TestM18EFSSGGatingAndDNSRecords(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "m18efs.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	store := ec2cp.NewStore(d)
	ctx := context.Background()
	sid := "s-efs"
	acct := "111111111111"
	reg := "us-east-1"

	_ = store.Put(ctx, sid, acct, reg, "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", AccountID: acct, Region: reg, CidrBlock: "10.1.0.0/16"})
	_ = store.Put(ctx, sid, acct, reg, "subnet", "subnet-1", ec2cp.Subnet{ID: "subnet-1", VpcID: "vpc-1", AccountID: acct, Region: reg, CidrBlock: "10.1.1.0/24", RouterIP: "10.1.1.1"})
	_ = store.Put(ctx, sid, acct, reg, "sg", "sg-app", ec2cp.SecurityGroup{ID: "sg-app", VpcID: "vpc-1", AccountID: acct, Region: reg, Name: "app"})
	_ = store.Put(ctx, sid, acct, reg, "sg", "sg-nfs-deny", ec2cp.SecurityGroup{
		ID: "sg-nfs-deny", VpcID: "vpc-1", AccountID: acct, Region: reg, Name: "nfs-deny",
		Ingress: []ec2cp.SGRule{{Protocol: "tcp", FromPort: 80, ToPort: 80, CidrIP: "0.0.0.0/0"}},
	})
	_ = store.Put(ctx, sid, acct, reg, "sg", "sg-nfs-allow", ec2cp.SecurityGroup{
		ID: "sg-nfs-allow", VpcID: "vpc-1", AccountID: acct, Region: reg, Name: "nfs-allow",
		Ingress: []ec2cp.SGRule{{Protocol: "tcp", FromPort: 2049, ToPort: 2049, SourceSecurityGroupID: "sg-app"}},
	})

	mt := efsMountTargetRecord{
		OwnerId: acct, MountTargetId: "fsmt-1", FileSystemId: "fs-1111aaaa",
		SubnetId: "subnet-1", IpAddress: "10.1.1.50", VpcId: "vpc-1", Region: reg,
		SecurityGroups: []string{"sg-nfs-deny"},
	}
	_ = store.Put(ctx, sid, acct, reg, "efs_mount_target", acct+"|"+reg+"|fsmt-1", mt)

	inst := ec2cp.Instance{
		ID: "i-app", AccountID: acct, Region: reg, VpcID: "vpc-1", SubnetID: "subnet-1",
		InstanceType: "t3.micro", ImageID: "ami-arena-al2023", PrivateIP: "10.1.1.10",
		SecurityGroupIDs: []string{"sg-app"}, State: "running",
	}
	_ = store.Put(ctx, sid, acct, reg, "instance", inst.ID, inst)

	fake := dockerctl.NewFakeClient()
	r := New(fake, store, Config{EC2AL2023Image: "aws-arena/ec2-al2023:local", RouterImage: "aws-arena/vpc-router:local"})

	// DNS record emission (deduplicated).
	recs := efsDNSRecordsForVPC("vpc-1", acct, reg, []efsMountTargetRecord{mt, mt})
	if len(recs) != 1 || recs[0].Name != "fs-1111aaaa.efs.us-east-1.amazonaws.com" || recs[0].Type != "A" || recs[0].Values[0] != "10.1.1.50" {
		t.Fatalf("unexpected EFS DNS records: %+v", recs)
	}
	script := buildRoute53DNSScript(recs)
	if !strings.Contains(script, "host-record=fs-1111aaaa.efs.us-east-1.amazonaws.com,10.1.1.50") {
		t.Fatalf("expected EFS host-record in dnsmasq script:\n%s", script)
	}

	// Denied when MT SG does not permit TCP/2049.
	if err := r.ReconcileInstance(ctx, sid, inst); err != nil {
		t.Fatalf("ReconcileInstance (denied): %v", err)
	}
	if len(fake.Containers[instanceContainerName(sid, inst.ID)].Binds) != 0 {
		t.Fatalf("expected EFS NOT mounted when SG blocks 2049, got %v", fake.Containers[instanceContainerName(sid, inst.ID)].Binds)
	}

	// Allowed when MT SG permits TCP/2049 from sg-app -> hot-attaches EFS volume.
	mt.SecurityGroups = []string{"sg-nfs-allow"}
	_ = store.Put(ctx, sid, acct, reg, "efs_mount_target", acct+"|"+reg+"|fsmt-1", mt)
	if err := r.ReconcileInstance(ctx, sid, inst); err != nil {
		t.Fatalf("ReconcileInstance (allowed): %v", err)
	}
	wantBind := efsVolumeName(sid, "fs-1111aaaa") + ":/mnt/arena-efs/fs-1111aaaa"
	if !slices.Contains(fake.Containers[instanceContainerName(sid, inst.ID)].Binds, wantBind) {
		t.Fatalf("expected EFS bind %s when SG allows 2049, got %v", wantBind, fake.Containers[instanceContainerName(sid, inst.ID)].Binds)
	}
}
