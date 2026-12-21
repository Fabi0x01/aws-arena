package emulator

import (
	"context"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
)

func TestM19EmulatorPauseReattachAndRecreate(t *testing.T) {
	ctx := context.Background()
	fake := dockerctl.NewFakeClient()

	mgr := NewManager(fake, "floci/floci:2.7.0")
	inst, err := mgr.StartWithOptions(ctx, "s-m19", "111111111111", "us-east-1", true)
	if err != nil {
		t.Fatalf("StartWithOptions: %v", err)
	}

	// Pause must freeze without deleting the container or persistent volume.
	if err := mgr.PauseSession(ctx, "s-m19"); err != nil {
		t.Fatalf("PauseSession: %v", err)
	}
	if len(fake.Removed) != 0 {
		t.Fatalf("expected no container removal on PauseSession, got %v", fake.Removed)
	}
	if _, ok := fake.Volumes["aws-arena-floci-s-m19"]; !ok {
		t.Fatalf("expected persistent volume preserved on PauseSession")
	}
	info, err := fake.InspectContainer(ctx, inst.ContainerID)
	if err != nil || !info.Paused {
		t.Fatalf("expected paused container, got info=%+v err=%v", info, err)
	}
	if _, ok := mgr.Get("s-m19", "111111111111", "us-east-1"); ok {
		t.Fatalf("expected paused instance removed from active in-memory map")
	}

	// New launches must be blocked while paused.
	if _, err := mgr.Ensure(ctx, "s-m19", "111111111111", "us-west-2"); err == nil {
		t.Fatalf("expected Ensure to fail while paused")
	}

	// Reattach paused container: recreated=false.
	recreated, err := mgr.ResumeOrReattachSession(ctx, "s-m19")
	if err != nil {
		t.Fatalf("ResumeOrReattachSession (paused): %v", err)
	}
	if recreated {
		t.Fatalf("expected recreated=false when reattaching paused container")
	}
	reattached, ok := mgr.Get("s-m19", "111111111111", "us-east-1")
	if !ok || reattached.ContainerID != inst.ContainerID || reattached.AccessKeyID != "111111111111" {
		t.Fatalf("unexpected reattached instance: ok=%v inst=%+v", ok, reattached)
	}
	info, _ = fake.InspectContainer(ctx, inst.ContainerID)
	if info.Paused {
		t.Fatalf("expected container unpaused after ResumeOrReattachSession")
	}

	// Simulate exited container after Docker daemon reboot: recreated=true and persistent volume kept.
	fake.Running[inst.ContainerID] = false
	fake.ExitCodes[inst.ContainerID] = 137
	recreated, err = mgr.ResumeOrReattachSession(ctx, "s-m19")
	if err != nil {
		t.Fatalf("ResumeOrReattachSession (exited): %v", err)
	}
	if !recreated {
		t.Fatalf("expected recreated=true when container exited")
	}
	if len(fake.Removed) == 0 {
		t.Fatalf("expected dead container removed before recreation")
	}
	if _, ok := fake.Volumes["aws-arena-floci-s-m19"]; !ok {
		t.Fatalf("expected persistent volume preserved across exited-container recreate")
	}
}
