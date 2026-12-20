package emulator

import (
	"context"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
)

func TestM19EmulatorPauseReattachAndRecreate(t *testing.T) {
	ctx := context.Background()
	fake := dockerctl.NewFakeClient()
	fake.ExecFn = func(_ context.Context, _ string, cmd []string) (string, string, int, error) {
		line := strings.Join(cmd, " ")
		if strings.Contains(line, "ca.pem") {
			return "PEM-CA-DATA", "", 0, nil
		}
		if strings.Contains(line, "emulator_credentials") {
			return "[default]\naws_access_key_id = emuak1\naws_secret_access_key = emusk1\n", "", 0, nil
		}
		return "", "", 0, nil
	}

	mgr := NewManager(fake, "aws-arena/aws-emulator:local")
	inst, err := mgr.Start(ctx, "s-m19", "111111111111", "us-east-1")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	// Pause must freeze without deleting the container.
	if err := mgr.PauseSession(ctx, "s-m19"); err != nil {
		t.Fatalf("PauseSession: %v", err)
	}
	if len(fake.Removed) != 0 {
		t.Fatalf("expected no container removal on PauseSession, got %v", fake.Removed)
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
	if !ok || reattached.ContainerID != inst.ContainerID || reattached.AccessKeyID != "emuak1" {
		t.Fatalf("unexpected reattached instance: ok=%v inst=%+v", ok, reattached)
	}
	info, _ = fake.InspectContainer(ctx, inst.ContainerID)
	if info.Paused {
		t.Fatalf("expected container unpaused after ResumeOrReattachSession")
	}

	// Simulate exited container after Docker daemon reboot: recreated=true.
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
}
