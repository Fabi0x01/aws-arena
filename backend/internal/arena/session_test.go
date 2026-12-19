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
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("FAKECA")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AKIAEMU\naws_secret_access_key = SECEMU\n")
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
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

func TestSessionManagerCleansUpFirstRegionWhenSecondRegionFails(t *testing.T) {
	fake := dockerctl.NewFakeClient()
	sm := newTestSessionManager(t, fake)
	// Fail on second emulator container start.
	fake.ExecFn = func(_ context.Context, _ string, _ []string) (string, string, int, error) {
		return "", "", 0, nil
	}
	sm2 := &failingSecondEmulatorFake{FakeClient: fake}
	emu := newFailingEmulatorManager(sm2)
	sm = NewSessionManager(sm.store, sm2, emu, nil)
	_, err := sm.StartSession(context.Background(), StartSessionRequest{
		AccountID: "111111111111",
		Regions:   []string{"us-east-1", "us-west-2"},
	})
	if err == nil {
		t.Fatalf("expected error on second region failure")
	}
	if len(sm2.Containers) != 0 {
		t.Fatalf("expected region 1 emulator cleaned up on region 2 failure, got %v", sm2.Containers)
	}
}

type failingSecondEmulatorFake struct {
	*dockerctl.FakeClient
	runs int
}

func (f *failingSecondEmulatorFake) RunContainer(ctx context.Context, spec dockerctl.ContainerSpec) (string, error) {
	f.runs++
	if f.runs == 2 {
		return "", errors.New("boom region 2")
	}
	return f.FakeClient.RunContainer(ctx, spec)
}

func newFailingEmulatorManager(d dockerctl.Client) *emulator.Manager {
	return emulator.NewManager(d, "aws-arena/aws-emulator:local")
}
