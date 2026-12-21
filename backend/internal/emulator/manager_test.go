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

func TestFlociSingleContainerPerSessionAcrossAccountsAndRegions(t *testing.T) {
	fake := dockerctl.NewFakeClient()
	mgr := NewManager(fake, "floci/floci:2.7.0")

	a1, err := mgr.Ensure(context.Background(), "s-multi", "111111111111", "us-east-1")
	if err != nil {
		t.Fatalf("Ensure acct1 us-east-1: %v", err)
	}
	if a1.AccessKeyID != "111111111111" || a1.SecretAccessKey != DefaultFlociSecret {
		t.Fatalf("unexpected creds for acct1: %+v", a1)
	}
	if len(a1.CAPEM) != 0 || a1.BaseURL == "" {
		t.Fatalf("expected plain HTTP Floci BaseURL with empty CAPEM, got %+v", a1)
	}

	a2, err := mgr.Ensure(context.Background(), "s-multi", "222222222222", "eu-west-1")
	if err != nil {
		t.Fatalf("Ensure acct2 eu-west-1: %v", err)
	}
	if a2.ContainerID != a1.ContainerID {
		t.Fatalf("expected single Floci container per session, got %s vs %s", a2.ContainerID, a1.ContainerID)
	}
	if a2.AccessKeyID != "222222222222" || a2.Region != "eu-west-1" {
		t.Fatalf("expected logical instance bound to acct2/eu-west-1, got %+v", a2)
	}
	if len(fake.Containers) != 1 {
		t.Fatalf("expected exactly 1 Floci container, got %d", len(fake.Containers))
	}
}

func TestFlociStartEphemeralHardeningFlags(t *testing.T) {
	fake := dockerctl.NewFakeClient()
	mgr := NewManager(fake, "floci/floci:2.7.0")

	inst, err := mgr.Start(context.Background(), "sess-eph", "111111111111", "us-east-1")
	if err != nil {
		t.Fatalf("Start() unexpected error: %v", err)
	}
	spec, ok := fake.Containers[inst.ContainerID]
	if !ok {
		t.Fatalf("container %q not found in fake client", inst.ContainerID)
	}
	if !slices.Contains(spec.CapDrop, "ALL") || len(spec.CapAdd) != 0 {
		t.Errorf("expected strict CapDrop=[ALL] and no CapAdd, got drop=%v add=%v", spec.CapDrop, spec.CapAdd)
	}
	if !slices.Contains(spec.SecurityOpt, "no-new-privileges") {
		t.Errorf("expected SecurityOpt to contain no-new-privileges, got %v", spec.SecurityOpt)
	}
	if !spec.ReadOnly {
		t.Errorf("expected ReadOnly=true")
	}
	if !slices.Equal(spec.Entrypoint, []string{"/app/application"}) {
		t.Errorf("expected Entrypoint=[/app/application], got %v", spec.Entrypoint)
	}
	if !slices.Contains(spec.Env, "FLOCI_STORAGE_MODE=memory") {
		t.Errorf("expected FLOCI_STORAGE_MODE=memory, got %v", spec.Env)
	}
	if !slices.Contains(spec.Env, "FLOCI_DEFAULT_ACCOUNT_ID=111111111111") {
		t.Errorf("expected FLOCI_DEFAULT_ACCOUNT_ID=111111111111, got %v", spec.Env)
	}
	if !slices.Contains(spec.Env, "FLOCI_SERVICES_ATHENA_MOCK=true") {
		t.Errorf("expected FLOCI_SERVICES_ATHENA_MOCK=true when duck image unset, got %v", spec.Env)
	}
	if spec.Labels["aws-arena.session"] != "sess-eph" || spec.Labels["aws-arena.engine"] != "floci" || spec.Labels["aws-arena.persistent"] != "false" {
		t.Errorf("unexpected labels: %+v", spec.Labels)
	}
}

func TestFlociStartPersistentVolumeAndCleanup(t *testing.T) {
	fake := dockerctl.NewFakeClient()
	mgr := NewManager(fake, "floci/floci:2.7.0")

	inst, err := mgr.StartWithOptions(context.Background(), "sess-pers", "111111111111", "us-west-2", true)
	if err != nil {
		t.Fatalf("StartWithOptions persistent: %v", err)
	}
	spec := fake.Containers[inst.ContainerID]
	if !slices.Contains(spec.Env, "FLOCI_STORAGE_MODE=persistent") {
		t.Errorf("expected FLOCI_STORAGE_MODE=persistent, got %v", spec.Env)
	}
	if !slices.Contains(spec.CapAdd, "SYS_CHROOT") || !slices.Contains(spec.CapAdd, "SETUID") || !slices.Contains(spec.CapAdd, "CHOWN") {
		t.Errorf("expected persistent entrypoint caps, got %v", spec.CapAdd)
	}
	volName := "aws-arena-floci-sess-pers"
	if _, ok := fake.Volumes[volName]; !ok {
		t.Fatalf("expected volume %q created, got %v", volName, fake.Volumes)
	}
	if !slices.Contains(spec.Binds, volName+":/app/data") {
		t.Errorf("expected bind %s:/app/data, got %v", volName, spec.Binds)
	}
	if err := mgr.StopSession(context.Background(), "sess-pers"); err != nil {
		t.Fatalf("StopSession: %v", err)
	}
	if len(fake.Containers) != 0 || len(fake.Volumes) != 0 {
		t.Fatalf("expected container and volume cleaned up, got c=%d v=%d", len(fake.Containers), len(fake.Volumes))
	}
}

func TestFlociHealthCheckFailureCleansUp(t *testing.T) {
	fake := dockerctl.NewFakeClient()
	mgr := NewManager(fake, "floci/floci:2.7.0")
	mgr.SetHealthCheck(func(ctx context.Context, _ string) error {
		return fmt.Errorf("not ready")
	})

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	if _, err := mgr.StartWithOptions(ctx, "sess-fail", "111111111111", "us-east-1", true); err == nil {
		t.Fatalf("expected StartWithOptions to fail when health check fails")
	}
	if len(fake.Containers) != 0 || len(fake.Volumes) != 0 {
		t.Fatalf("expected cleanup on health check failure, got c=%d v=%d", len(fake.Containers), len(fake.Volumes))
	}
}

func TestFlociEnsureRacingWithStopSessionLeaksZeroContainers(t *testing.T) {
	fake := dockerctl.NewFakeClient()
	mgr := NewManager(fake, "floci/floci:2.7.0")
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	mgr.SetHealthCheck(func(_ context.Context, _ string) error {
		once.Do(func() { close(started) })
		<-release
		return nil
	})

	var wg sync.WaitGroup
	var ensureErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, ensureErr = mgr.Ensure(context.Background(), "s-race", "222222222222", "us-east-1")
	}()

	<-started
	stopDone := make(chan struct{})
	go func() {
		_ = mgr.StopSession(context.Background(), "s-race")
		close(stopDone)
	}()
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()
	<-stopDone

	if ensureErr == nil {
		t.Fatalf("expected Ensure racing with StopSession to return error")
	}
	if len(fake.Containers) != 0 {
		t.Fatalf("expected 0 leaked containers after StopSession, got %d", len(fake.Containers))
	}
	mgr.startingMu.Lock()
	remaining := len(mgr.starting)
	mgr.startingMu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected m.starting cleaned up, got %d entries", remaining)
	}
}
