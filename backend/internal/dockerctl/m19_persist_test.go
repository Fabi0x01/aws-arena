package dockerctl

import (
	"context"
	"strings"
	"testing"
)

func TestM19FakeClientPauseUnpauseInspectAndLabels(t *testing.T) {
	ctx := context.Background()
	f := NewFakeClient()

	if _, err := f.EnsureNetwork(ctx, "net-a", "100.65.7.0/30", true, map[string]string{"aws-arena.session": "s1", "aws-arena.role": "vpc"}); err != nil {
		t.Fatalf("EnsureNetwork: %v", err)
	}
	if err := f.EnsureVolume(ctx, "vol-a", map[string]string{"aws-arena.session": "s1", "aws-arena.role": "ebs"}); err != nil {
		t.Fatalf("EnsureVolume: %v", err)
	}
	cid, err := f.RunContainer(ctx, ContainerSpec{
		Name:    "ctr-a",
		Image:   "alpine:latest",
		Network: "net-a",
		IP:      "100.65.7.1",
		Env:     []string{"FOO=BAR"},
		Labels:  map[string]string{"aws-arena.session": "s1", "aws-arena.role": "ec2"},
	})
	if err != nil {
		t.Fatalf("RunContainer: %v", err)
	}
	if _, err := f.CommitContainer(ctx, cid, "aws-arena/ami-s1:latest", map[string]string{"aws-arena.session": "s1", "aws-arena.role": "ami"}); err != nil {
		t.Fatalf("CommitContainer: %v", err)
	}

	if err := f.PauseContainer(ctx, cid); err != nil {
		t.Fatalf("PauseContainer: %v", err)
	}
	info, err := f.InspectContainer(ctx, cid)
	if err != nil {
		t.Fatalf("InspectContainer: %v", err)
	}
	if !info.Paused || !info.Running {
		t.Fatalf("expected paused=true running=true, got paused=%v running=%v", info.Paused, info.Running)
	}
	if info.Image != "alpine:latest" || info.Networks["net-a"] != "100.65.7.1" || info.Labels["aws-arena.role"] != "ec2" {
		t.Fatalf("unexpected inspect info: %+v", info)
	}

	// Backward-compatible ContainerRunning still returns running=true.
	if running, _, err := f.ContainerRunning(ctx, cid); err != nil || !running {
		t.Fatalf("ContainerRunning: running=%v err=%v", running, err)
	}

	if err := f.UnpauseContainer(ctx, cid); err != nil {
		t.Fatalf("UnpauseContainer: %v", err)
	}
	info, err = f.InspectContainer(ctx, cid)
	if err != nil || info.Paused {
		t.Fatalf("expected unpaused, got info=%+v err=%v", info, err)
	}

	// Tolerate non-existent container on pause, but return 404 on unpause.
	if err := f.PauseContainer(ctx, "missing"); err != nil {
		t.Fatalf("PauseContainer missing: %v", err)
	}
	if err := f.UnpauseContainer(ctx, "missing"); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("expected UnpauseContainer missing to return 404 error, got %v", err)
	}
	// Reject pausing a stopped (non-running) container.
	if err := f.StopContainer(ctx, cid); err != nil {
		t.Fatalf("StopContainer: %v", err)
	}
	if err := f.PauseContainer(ctx, cid); err == nil {
		t.Fatalf("expected PauseContainer on stopped container to fail")
	}

	ctrs, nets, vols, err := f.ListResourcesByLabel(ctx, "aws-arena.session", "s1")
	if err != nil {
		t.Fatalf("ListResourcesByLabel: %v", err)
	}
	if len(ctrs) != 1 || ctrs[0].Labels["aws-arena.role"] != "ec2" {
		t.Fatalf("unexpected containers: %+v", ctrs)
	}
	if len(nets) != 1 || nets[0].Labels["aws-arena.role"] != "vpc" {
		t.Fatalf("unexpected networks: %+v", nets)
	}
	if len(vols) != 1 || vols[0].Labels["aws-arena.role"] != "ebs" {
		t.Fatalf("unexpected volumes: %+v", vols)
	}

	imgs, err := f.ListImagesByLabelWithLabels(ctx, "aws-arena.session", "s1")
	if err != nil {
		t.Fatalf("ListImagesByLabelWithLabels: %v", err)
	}
	if len(imgs) != 1 || imgs[0].Labels["aws-arena.role"] != "ami" {
		t.Fatalf("unexpected images: %+v", imgs)
	}

	subnet, err := f.InspectNetworkSubnet(ctx, "net-a")
	if err != nil || subnet != "100.65.7.0/30" {
		t.Fatalf("InspectNetworkSubnet: subnet=%q err=%v", subnet, err)
	}
	missingSubnet, err := f.InspectNetworkSubnet(ctx, "net-missing")
	if err != nil || missingSubnet != "" {
		t.Fatalf("InspectNetworkSubnet missing: subnet=%q err=%v", missingSubnet, err)
	}
}
