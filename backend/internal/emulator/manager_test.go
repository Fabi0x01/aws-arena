package emulator

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
)

type execOnlyFakeClient struct {
	*dockerctl.FakeClient
	execFiles map[string][]byte
}

func (f *execOnlyFakeClient) CopyFromContainer(context.Context, string, string) ([]byte, error) {
	return nil, fmt.Errorf("archive 404 on tmpfs")
}

func (f *execOnlyFakeClient) Exec(_ context.Context, _ string, cmd []string) (string, string, int, error) {
	if len(cmd) == 2 && cmd[0] == "cat" {
		if b, ok := f.execFiles[cmd[1]]; ok {
			return string(b), "", 0, nil
		}
	}
	return "", "no such file", 1, nil
}

func TestEmulatorStartReads9297SubdirViaExecFallback(t *testing.T) {
	base := dockerctl.NewFakeClient()
	fake := &execOnlyFakeClient{
		FakeClient: base,
		execFiles: map[string][]byte{
			"/home/emulator/.aws/emulator/9297/ca.pem":               []byte("-----BEGIN CERTIFICATE-----\nFAKE9297\n-----END CERTIFICATE-----\n"),
			"/home/emulator/.aws/emulator/9297/emulator_credentials": []byte("[default]\naws_access_key_id = AKIA9297\naws_secret_access_key = SECRET9297\n"),
		},
	}

	mgr := NewManager(fake, "aws-arena/aws-emulator:local")
	inst, err := mgr.Start(context.Background(), "sess-9297", "111111111111", "us-east-1")
	if err != nil {
		t.Fatalf("Start() unexpected error: %v", err)
	}
	if inst.AccessKeyID != "AKIA9297" || inst.SecretAccessKey != "SECRET9297" {
		t.Fatalf("unexpected creds: %+v", inst)
	}
	if string(inst.CAPEM) == "" {
		t.Fatalf("expected CAPEM to be populated from 9297/ca.pem")
	}
}

func TestEmulatorEnsureIsIdempotentPerAccount(t *testing.T) {
	fake := dockerctl.NewFakeClient()
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("-----BEGIN CERTIFICATE-----\nFAKE\n-----END CERTIFICATE-----\n")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AKIAEMU\naws_secret_access_key = SECEMU\n")

	mgr := NewManager(fake, "aws-arena/aws-emulator:local")
	a1, err := mgr.Ensure(context.Background(), "s-multi", "111111111111", "us-east-1")
	if err != nil {
		t.Fatalf("Ensure acct1: %v", err)
	}
	a1Again, err := mgr.Ensure(context.Background(), "s-multi", "111111111111", "us-east-1")
	if err != nil || a1Again.ContainerID != a1.ContainerID {
		t.Fatalf("expected idempotent Ensure for acct1, got %v vs %v err=%v", a1Again, a1, err)
	}
	a2, err := mgr.Ensure(context.Background(), "s-multi", "222222222222", "us-east-1")
	if err != nil || a2.ContainerID == a1.ContainerID {
		t.Fatalf("expected distinct container for acct2, got a1=%s a2=%s err=%v", a1.ContainerID, a2.ContainerID, err)
	}
	if len(fake.Containers) != 2 {
		t.Fatalf("expected 2 emulator containers, got %d", len(fake.Containers))
	}
}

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

type slowCopyFakeClient struct {
	*dockerctl.FakeClient
	started chan struct{}
	release chan struct{}
}

func (f *slowCopyFakeClient) CopyFromContainer(ctx context.Context, cid, path string) ([]byte, error) {
	select {
	case <-f.started:
	default:
		close(f.started)
	}
	<-f.release
	return f.FakeClient.CopyFromContainer(ctx, cid, path)
}

func TestEmulatorEnsureRacingWithStopSessionLeaksZeroContainers(t *testing.T) {
	base := dockerctl.NewFakeClient()
	base.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("-----BEGIN CERTIFICATE-----\nFAKE\n-----END CERTIFICATE-----\n")
	base.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AKIA\naws_secret_access_key = SEC\n")
	fake := &slowCopyFakeClient{
		FakeClient: base,
		started:    make(chan struct{}),
		release:    make(chan struct{}),
	}

	mgr := NewManager(fake, "aws-arena/aws-emulator:local")
	var wg sync.WaitGroup
	var ensureErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, ensureErr = mgr.Ensure(context.Background(), "s-race", "222222222222", "us-east-1")
	}()

	<-fake.started
	stopDone := make(chan struct{})
	go func() {
		_ = mgr.StopSession(context.Background(), "s-race")
		close(stopDone)
	}()
	time.Sleep(20 * time.Millisecond)
	close(fake.release)
	wg.Wait()
	<-stopDone

	if ensureErr == nil {
		t.Fatalf("expected Ensure racing with StopSession to return error")
	}
	if len(base.Containers) != 0 {
		t.Fatalf("expected 0 leaked containers after StopSession, got %d", len(base.Containers))
	}
	mgr.startingMu.Lock()
	remaining := len(mgr.starting)
	mgr.startingMu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected m.starting cleaned up, got %d entries", remaining)
	}
}
