package emulator

import (
	"context"
	"slices"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
)

func TestEmulatorStartHardeningFlags(t *testing.T) {
	fake := dockerctl.NewFakeClient()
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("-----BEGIN CERTIFICATE-----\nFAKE\n-----END CERTIFICATE-----\n")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AKIAEMU123\naws_secret_access_key = SECRETEMU456\n")

	mgr := NewManager(fake, "aws-arena/aws-emulator:local")
	inst, err := mgr.Start(context.Background(), "sess-abc", "111111111111", "us-east-1")
	if err != nil {
		t.Fatalf("Start() unexpected error: %v", err)
	}

	if inst.AccessKeyID != "AKIAEMU123" || inst.SecretAccessKey != "SECRETEMU456" {
		t.Fatalf("unexpected creds: %+v", inst)
	}
	if len(inst.CAPEM) == 0 {
		t.Fatalf("expected CAPEM to be populated")
	}

	spec, ok := fake.Containers[inst.ContainerID]
	if !ok {
		t.Fatalf("container %q not found in fake client", inst.ContainerID)
	}
	if !slices.Contains(spec.CapDrop, "ALL") {
		t.Errorf("expected CapDrop to contain ALL, got %v", spec.CapDrop)
	}
	if !slices.Contains(spec.SecurityOpt, "no-new-privileges") {
		t.Errorf("expected SecurityOpt to contain no-new-privileges, got %v", spec.SecurityOpt)
	}
	if !spec.ReadOnly {
		t.Errorf("expected ReadOnly=true")
	}
	if !slices.Contains(spec.Env, "EMULATOR_TELEMETRY=off") {
		t.Errorf("expected Env to contain EMULATOR_TELEMETRY=off, got %v", spec.Env)
	}
	if spec.Labels["aws-arena.session"] != "sess-abc" {
		t.Errorf("expected label aws-arena.session=sess-abc, got %q", spec.Labels["aws-arena.session"])
	}
}
