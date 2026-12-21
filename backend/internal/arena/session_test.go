package arena

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
)

func newTestSessionManager(t *testing.T, fake *dockerctl.FakeClient) *SessionManager {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "arena.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	emu := emulator.NewManager(fake, "floci/floci:2.7.0")
	return NewSessionManager(store, fake, emu, nil)
}

func TestSessionManagerSingleActiveLockAndTeardown(t *testing.T) {
	fake := dockerctl.NewFakeClient()
	sm := newTestSessionManager(t, fake)

	ch, unsub := sm.Subscribe()
	defer unsub()

	sessA, err := sm.StartSession(context.Background(), StartSessionRequest{
		ScenarioID: "smoke-1",
		AccountID:  "111111111111",
		Regions:    []string{"us-east-1"},
	})
	if err != nil {
		t.Fatalf("StartSession A failed: %v", err)
	}
	if sessA.Status != StatusReady {
		t.Fatalf("expected status ready, got %s", sessA.Status)
	}

	_, err = sm.StartSession(context.Background(), StartSessionRequest{
		ScenarioID: "smoke-2",
		AccountID:  "111111111111",
		Regions:    []string{"us-east-1"},
	})
	if !errors.Is(err, ErrSessionActive) {
		t.Fatalf("expected ErrSessionActive, got %v", err)
	}

	var steps []string
	for len(ch) > 0 {
		ev := <-ch
		steps = append(steps, ev.Step)
	}
	for _, want := range []string{"sweep", "emulator", "ready"} {
		if !slices.Contains(steps, want) {
			t.Errorf("expected SSE step %q in %v", want, steps)
		}
	}

	if err := sm.StopSession(context.Background()); err != nil {
		t.Fatalf("StopSession failed: %v", err)
	}
	if sm.Active() != nil {
		t.Fatalf("expected Active() == nil after StopSession")
	}
}

func TestSessionManagerSweepOrphansOnStartup(t *testing.T) {
	fake := dockerctl.NewFakeClient()
	orphan := map[string]string{"aws-arena.session": "crashed-123"}
	fake.Containers["c1"] = dockerctl.ContainerSpec{Name: "c1", Labels: orphan}
	fake.Containers["c2"] = dockerctl.ContainerSpec{Name: "c2", Labels: orphan}
	fake.Networks["n1"] = dockerctl.FakeNetwork{Name: "n1", Labels: orphan}
	fake.Networks["n2"] = dockerctl.FakeNetwork{Name: "n2", Labels: orphan}
	fake.Volumes["v1"] = orphan

	sm := newTestSessionManager(t, fake)
	count, err := sm.SweepOrphans(context.Background())
	if err != nil {
		t.Fatalf("SweepOrphans error: %v", err)
	}
	if count != 5 {
		t.Fatalf("expected 5 removed resources, got %d (removed=%v)", count, fake.Removed)
	}
	if len(fake.Containers) != 0 || len(fake.Networks) != 0 || len(fake.Volumes) != 0 {
		t.Fatalf("expected zero leftover resources, got c=%d n=%d v=%d", len(fake.Containers), len(fake.Networks), len(fake.Volumes))
	}
}

func TestSessionManagerSingleFlociContainerForMultiRegionAndCleanupOnFail(t *testing.T) {
	fake := dockerctl.NewFakeClient()
	sm := newTestSessionManager(t, fake)
	sess, err := sm.StartSession(context.Background(), StartSessionRequest{
		AccountID: "111111111111",
		Regions:   []string{"us-east-1", "us-west-2"},
	})
	if err != nil {
		t.Fatalf("StartSession multi-region failed: %v", err)
	}
	if len(fake.Containers) != 1 {
		t.Fatalf("expected 1 Floci container for multi-region session, got %d", len(fake.Containers))
	}
	_ = sm.StopSession(context.Background())

	sm2 := &failingSecondEmulatorFake{FakeClient: dockerctl.NewFakeClient()}
	emu := newFailingEmulatorManager(sm2)
	smFail := NewSessionManager(sm.store, sm2, emu, nil)
	smFail.active = nil
	_ = sess
	_, err = smFail.StartSession(context.Background(), StartSessionRequest{
		AccountID: "111111111111",
		Regions:   []string{"us-east-1", "us-west-2"},
	})
	if err == nil {
		t.Fatalf("expected error on Floci start failure")
	}
	if len(sm2.Containers) != 0 {
		t.Fatalf("expected 0 leftover containers on start failure, got %v", sm2.Containers)
	}
}

type failingSecondEmulatorFake struct {
	*dockerctl.FakeClient
	runs int
}

func (f *failingSecondEmulatorFake) RunContainer(ctx context.Context, spec dockerctl.ContainerSpec) (string, error) {
	f.runs++
	return "", errors.New("boom floci start")
}

func newFailingEmulatorManager(d dockerctl.Client) *emulator.Manager {
	return emulator.NewManager(d, "floci/floci:2.7.0")
}
