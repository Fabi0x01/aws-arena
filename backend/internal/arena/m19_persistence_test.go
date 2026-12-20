package arena

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
)

func newTestSMWithStore(t *testing.T, fake *dockerctl.FakeClient) (*SessionManager, *db.Store) {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "arena.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("FAKECA")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AKIAEMU\naws_secret_access_key = SECEMU\n")
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	return NewSessionManager(store, fake, emu, nil), store
}

func TestSweepOrphansProtectsPersistentAndFailsClosed(t *testing.T) {
	ctx := context.Background()
	fake := dockerctl.NewFakeClient()
	sm, store := newTestSMWithStore(t, fake)

	// Seed a persistent 'paused' session and an ephemeral 'stopped' session.
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := store.WriteDB().ExecContext(ctx, `
		INSERT INTO sessions (id, scenario_id, account_id, regions_json, status, console_url, gateway_url, starting_principal_arn, started_at, persistent, paused_at)
		VALUES ('s-pers-paused', '', '111111111111', '["us-east-1"]', 'paused', 'http://p.console.localhost:8080', 'http://127.0.0.1:4566', 'arn:aws:iam::111111111111:role/ArenaAdmin', ?, 1, ?)
	`, now, now); err != nil {
		t.Fatalf("insert persistent paused: %v", err)
	}
	if _, err := store.WriteDB().ExecContext(ctx, `
		INSERT INTO sessions (id, scenario_id, account_id, regions_json, status, console_url, gateway_url, starting_principal_arn, started_at, persistent)
		VALUES ('s-pers-ready', '', '111111111111', '["us-east-1"]', 'ready', 'http://r.console.localhost:8080', 'http://127.0.0.1:4566', 'arn:aws:iam::111111111111:role/ArenaAdmin', ?, 1)
	`, now); err != nil {
		t.Fatalf("insert persistent ready: %v", err)
	}

	lblPaused := map[string]string{"aws-arena.session": "s-pers-paused"}
	lblReady := map[string]string{"aws-arena.session": "s-pers-ready"}
	lblOrphan := map[string]string{"aws-arena.session": "s-orphan"}

	fake.Containers["c-paused"] = dockerctl.ContainerSpec{Name: "c-paused", Labels: lblPaused}
	fake.Containers["c-ready"] = dockerctl.ContainerSpec{Name: "c-ready", Labels: lblReady}
	fake.Containers["c-orphan"] = dockerctl.ContainerSpec{Name: "c-orphan", Labels: lblOrphan}
	fake.Networks["n-paused"] = dockerctl.FakeNetwork{Name: "n-paused", Labels: lblPaused}
	fake.Networks["n-orphan"] = dockerctl.FakeNetwork{Name: "n-orphan", Labels: lblOrphan}
	fake.Volumes["v-ready"] = lblReady
	fake.Volumes["v-orphan"] = lblOrphan
	_, _ = fake.CommitContainer(ctx, "c-paused", "ami-paused:1", lblPaused)
	_, _ = fake.CommitContainer(ctx, "c-orphan", "ami-orphan:1", lblOrphan)

	removed, err := sm.SweepOrphans(ctx)
	if err != nil {
		t.Fatalf("SweepOrphans: %v", err)
	}
	if removed != 4 {
		t.Fatalf("expected 4 orphan resources removed (c,n,v,img), got %d", removed)
	}
	if _, ok := fake.Containers["c-paused"]; !ok {
		t.Fatalf("persistent paused container was wrongly swept")
	}
	if _, ok := fake.Containers["c-ready"]; !ok {
		t.Fatalf("persistent ready container was wrongly swept")
	}
	if _, ok := fake.Networks["n-paused"]; !ok {
		t.Fatalf("persistent paused network was wrongly swept")
	}
	if _, ok := fake.Volumes["v-ready"]; !ok {
		t.Fatalf("persistent ready volume was wrongly swept")
	}
	if _, ok := fake.Containers["c-orphan"]; ok {
		t.Fatalf("orphan container should have been swept")
	}
	if imgs, _ := fake.ListImagesByLabelWithLabels(ctx, "aws-arena.session", "s-pers-paused"); len(imgs) != 1 {
		t.Fatalf("persistent paused image should have been preserved, got %v", imgs)
	}
	if imgs, _ := fake.ListImagesByLabelWithLabels(ctx, "aws-arena.session", "s-orphan"); len(imgs) != 0 {
		t.Fatalf("orphan image should have been swept, got %v", imgs)
	}

	// Fail closed: closing DB makes ProtectedSessionIDs fail, so SweepOrphans MUST NOT remove remaining resources.
	_ = store.Close()
	removedAfterErr, err := sm.SweepOrphans(ctx)
	if err == nil {
		t.Fatalf("expected SweepOrphans to fail closed on DB error")
	}
	if removedAfterErr != 0 {
		t.Fatalf("expected 0 resources removed when DB query fails, got %d", removedAfterErr)
	}
	if _, ok := fake.Containers["c-paused"]; !ok {
		t.Fatalf("persistent container removed despite DB error")
	}
}

func TestPauseResumeConflictAndReplace(t *testing.T) {
	ctx := context.Background()
	fake := dockerctl.NewFakeClient()
	sm, store := newTestSMWithStore(t, fake)

	var pausedIDs []string
	var resumedIDs []string
	var tornDownIDs []string
	sm.onTeardown = func(_ context.Context, sid string) error {
		tornDownIDs = append(tornDownIDs, sid)
		return nil
	}
	sm.SetOnPause(func(_ context.Context, sess Session) error {
		pausedIDs = append(pausedIDs, sess.ID)
		return nil
	})
	sm.SetOnResume(func(_ context.Context, sess Session) ([]string, error) {
		resumedIDs = append(resumedIDs, sess.ID)
		return []string{"emulator warning example"}, nil
	})

	// Ephemeral session cannot be paused.
	eph, err := sm.StartSession(ctx, StartSessionRequest{Name: "eph", Persistent: false})
	if err != nil {
		t.Fatalf("start ephemeral: %v", err)
	}
	if _, err := sm.PauseActiveSession(ctx); !errors.Is(err, ErrNotPersistent) {
		t.Fatalf("expected ErrNotPersistent, got %v", err)
	}
	_ = sm.StopSession(ctx)
	if len(tornDownIDs) != 1 || tornDownIDs[0] != eph.ID {
		t.Fatalf("expected ephemeral teardown, got %v", tornDownIDs)
	}

	// Start persistent session A and pause it.
	sessA, err := sm.StartSession(ctx, StartSessionRequest{Name: "Sandbox A", Persistent: true})
	if err != nil {
		t.Fatalf("start A: %v", err)
	}
	if err := sm.SetTunnelToken(ctx, sessA.ID, "tok-secret-A"); err != nil {
		t.Fatalf("SetTunnelToken: %v", err)
	}
	if err := sm.SetDefaultAccessKeyID(ctx, sessA.ID, "AKIA-TEST-A"); err != nil {
		t.Fatalf("SetDefaultAccessKeyID: %v", err)
	}
	// Verify JSON omits sensitive internal fields.
	if b, _ := json.Marshal(sm.Active()); strings.Contains(string(b), "tok-secret-A") || strings.Contains(string(b), "AKIA-TEST-A") {
		t.Fatalf("Session JSON leaked internal token/key: %s", string(b))
	}

	pausedA, err := sm.PauseActiveSession(ctx)
	if err != nil {
		t.Fatalf("pause A: %v", err)
	}
	if pausedA.Status != StatusPaused || pausedA.PausedAt == "" {
		t.Fatalf("expected paused status & paused_at, got %+v", pausedA)
	}
	if sm.Active() != nil {
		t.Fatalf("expected no active session after pause")
	}
	if len(pausedIDs) != 1 || pausedIDs[0] != sessA.ID {
		t.Fatalf("expected onPause(%s), got %v", sessA.ID, pausedIDs)
	}

	// Start persistent session B.
	sessB, err := sm.StartSession(ctx, StartSessionRequest{Name: "Sandbox B", Persistent: true})
	if err != nil {
		t.Fatalf("start B: %v", err)
	}

	// Resume A with replace=false -> 409 conflict.
	if _, _, err := sm.ResumeSession(ctx, sessA.ID, false); !errors.Is(err, ErrSessionActive) {
		t.Fatalf("expected ErrSessionActive, got %v", err)
	}

	// Resume A with replace=true -> pauses B (does NOT destroy B!) and resumes A with warnings.
	resumedA, warnings, err := sm.ResumeSession(ctx, sessA.ID, true)
	if err != nil {
		t.Fatalf("resume A with replace: %v", err)
	}
	if resumedA.ID != sessA.ID || resumedA.Status != StatusReady || resumedA.PausedAt != "" {
		t.Fatalf("unexpected resumed session: %+v", resumedA)
	}
	if len(warnings) != 1 || warnings[0] != "emulator warning example" {
		t.Fatalf("expected warnings from onResume, got %v", warnings)
	}
	if len(tornDownIDs) != 1 {
		t.Fatalf("persistent session B must NEVER be torn down on replace, tornDownIDs=%v", tornDownIDs)
	}
	if len(pausedIDs) != 2 || pausedIDs[1] != sessB.ID {
		t.Fatalf("expected B to be paused, pausedIDs=%v", pausedIDs)
	}
	if len(resumedIDs) != 1 || resumedIDs[0] != sessA.ID {
		t.Fatalf("expected A resumed, resumedIDs=%v", resumedIDs)
	}

	// ListPersistentSessions returns both A (ready) and B (paused).
	list, err := sm.ListPersistentSessions(ctx)
	if err != nil {
		t.Fatalf("ListPersistentSessions: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 persistent sessions, got %d", len(list))
	}

	// Verify DB row for A has tunnel_token and default_access_key_id persisted.
	var dbTok, dbAK string
	if err := store.ReadDB().QueryRowContext(ctx, `SELECT tunnel_token, default_access_key_id FROM sessions WHERE id=?`, sessA.ID).Scan(&dbTok, &dbAK); err != nil {
		t.Fatalf("query tokens: %v", err)
	}
	if dbTok != "tok-secret-A" || dbAK != "AKIA-TEST-A" {
		t.Fatalf("unexpected DB tokens: %q %q", dbTok, dbAK)
	}
}

func TestDestroySavedSessionPurgesDataButPreservesMetadataAndProgress(t *testing.T) {
	ctx := context.Background()
	fake := dockerctl.NewFakeClient()
	sm, store := newTestSMWithStore(t, fake)

	var tornDown []string
	sm.onTeardown = func(_ context.Context, sid string) error {
		tornDown = append(tornDown, sid)
		return nil
	}

	sess, err := sm.StartSession(ctx, StartSessionRequest{Name: "ToDestroy", Persistent: true})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, _ = store.WriteDB().ExecContext(ctx, `INSERT INTO ec2_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, '111111111111', 'us-east-1', 'vpc', 'vpc-1', '{}', ?)`, sess.ID, now)
	_, _ = store.WriteDB().ExecContext(ctx, `INSERT INTO audit_events (session_id, account_id, region, service, action, principal_arn, allowed, timestamp) VALUES (?, '111111111111', 'us-east-1', 'ec2', 'RunInstances', 'arn:aws:iam::111111111111:role/ArenaAdmin', 1, ?)`, sess.ID, now)
	_, _ = store.WriteDB().ExecContext(ctx, `INSERT INTO scenario_runs (session_id, scenario_id, check_results_json, all_passed, checked_at) VALUES (?, 'sc-1', '[]', 1, ?)`, sess.ID, now)
	if _, err := sm.CreateSnapshot(ctx, sess.ID, "snap-before-destroy", "desc"); err != nil {
		t.Fatalf("CreateSnapshot: %v", err)
	}

	if err := sm.DestroySavedSession(ctx, sess.ID); err != nil {
		t.Fatalf("DestroySavedSession: %v", err)
	}
	if sm.Active() != nil {
		t.Fatalf("expected Active() == nil")
	}
	if len(tornDown) != 1 || tornDown[0] != sess.ID {
		t.Fatalf("expected teardown called, got %v", tornDown)
	}
	for _, tbl := range []string{"ec2_resources", "audit_events", "session_snapshots"} {
		var cnt int
		_ = store.ReadDB().QueryRowContext(ctx, "SELECT COUNT(*) FROM "+tbl+" WHERE session_id=?", sess.ID).Scan(&cnt)
		if cnt != 0 {
			t.Fatalf("expected %s purged, got %d rows", tbl, cnt)
		}
	}
	var status string
	if err := store.ReadDB().QueryRowContext(ctx, `SELECT status FROM sessions WHERE id=?`, sess.ID).Scan(&status); err != nil || status != "stopped" {
		t.Fatalf("expected sessions row kept with status='stopped', got %q (%v)", status, err)
	}
	var progCnt int
	_ = store.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM scenario_runs WHERE session_id=?`, sess.ID).Scan(&progCnt)
	if progCnt != 1 {
		t.Fatalf("expected scenario_runs preserved, got %d", progCnt)
	}
}

func TestReattachOrPauseOnBoot(t *testing.T) {
	ctx := context.Background()
	fake := dockerctl.NewFakeClient()
	sm, store := newTestSMWithStore(t, fake)

	var reattached []string
	sm.SetOnResume(func(_ context.Context, sess Session) ([]string, error) {
		reattached = append(reattached, sess.ID)
		return nil, nil
	})

	now := time.Now().UTC().Format(time.RFC3339)
	ins := func(id string, pers int, status string) {
		_, err := store.WriteDB().ExecContext(ctx, `
			INSERT INTO sessions (id, scenario_id, account_id, regions_json, status, console_url, gateway_url, starting_principal_arn, started_at, persistent)
			VALUES (?, '', '111111111111', '["us-east-1"]', ?, 'http://x.console.localhost:8080', 'http://127.0.0.1:4566', 'arn:aws:iam::111111111111:role/ArenaAdmin', ?, ?)
		`, id, status, now, pers)
		if err != nil {
			t.Fatalf("insert %s: %v", id, err)
		}
	}
	ins("s-eph-ready", 0, "ready")
	ins("s-pers-live", 1, "ready")
	ins("s-pers-dead", 1, "ready")

	// Live paused container for s-pers-live only.
	fake.Containers["c-live"] = dockerctl.ContainerSpec{
		Name:   "c-live",
		Labels: map[string]string{"aws-arena.session": "s-pers-live"},
	}
	_ = fake.PauseContainer(ctx, "c-live")

	if err := sm.ReattachOrPauseOnBoot(ctx); err != nil {
		t.Fatalf("ReattachOrPauseOnBoot: %v", err)
	}
	if sm.Active() == nil || sm.Active().ID != "s-pers-live" {
		t.Fatalf("expected s-pers-live auto-reattached, got %+v", sm.Active())
	}
	if len(reattached) != 1 || reattached[0] != "s-pers-live" {
		t.Fatalf("expected onResume called for s-pers-live, got %v", reattached)
	}
	var stEph, stDead, pausedAtDead string
	_ = store.ReadDB().QueryRowContext(ctx, `SELECT status FROM sessions WHERE id='s-eph-ready'`).Scan(&stEph)
	_ = store.ReadDB().QueryRowContext(ctx, `SELECT status, paused_at FROM sessions WHERE id='s-pers-dead'`).Scan(&stDead, &pausedAtDead)
	if stEph != "stopped" {
		t.Fatalf("expected ephemeral ready row marked stopped, got %q", stEph)
	}
	if stDead != "paused" || pausedAtDead == "" {
		t.Fatalf("expected missing-container persistent row marked paused, got status=%q paused_at=%q", stDead, pausedAtDead)
	}
}

func TestSnapshotCreateListRestoreDeleteAndGuards(t *testing.T) {
	ctx := context.Background()
	fake := dockerctl.NewFakeClient()
	sm, store := newTestSMWithStore(t, fake)

	sessA, err := sm.StartSession(ctx, StartSessionRequest{Name: "SnapA", Persistent: true})
	if err != nil {
		t.Fatalf("start A: %v", err)
	}
	_, _ = sm.PauseActiveSession(ctx)
	sessB, err := sm.StartSession(ctx, StartSessionRequest{Name: "SnapB", Persistent: true})
	if err != nil {
		t.Fatalf("start B: %v", err)
	}

	now := time.Now().UTC().Format(time.RFC3339)
	zipBytes := []byte{0x50, 0x4b, 0x03, 0x04, 0xde, 0xad, 0xbe, 0xef}

	// Populate representative tables including BLOB code_zip, EC2 instance with ContainerID, ECS RUNNING task,
	// plus excluded audit_events and scenario_runs.
	if _, err := store.WriteDB().ExecContext(ctx, `
		INSERT INTO lambda_functions (session_id, account_id, region, name, data_json, code_zip, updated_at)
		VALUES (?, '111111111111', 'us-east-1', 'fn1', '{"FunctionName":"fn1"}', ?, ?)
	`, sessB.ID, zipBytes, now); err != nil {
		t.Fatalf("insert lambda_functions: %v", err)
	}
	if _, err := store.WriteDB().ExecContext(ctx, `
		INSERT INTO ec2_resources (session_id, account_id, region, kind, id, data_json, updated_at)
		VALUES (?, '111111111111', 'us-east-1', 'instance', 'i-123', '{"id":"i-123","state":"running","container_id":"old-ctr-99"}', ?)
	`, sessB.ID, now); err != nil {
		t.Fatalf("insert ec2 instance: %v", err)
	}
	if _, err := store.WriteDB().ExecContext(ctx, `
		INSERT INTO ecs_resources (session_id, account_id, region, kind, id, data_json, updated_at)
		VALUES (?, '111111111111', 'us-east-1', 'task', 'arn:aws:ecs:us-east-1:111111111111:task/c/t1', '{"taskArn":"t1","lastStatus":"RUNNING","_container_ids":["ecs-ctr-1"]}', ?)
	`, sessB.ID, now); err != nil {
		t.Fatalf("insert ecs task: %v", err)
	}
	_, _ = store.WriteDB().ExecContext(ctx, `INSERT INTO bridge_state (session_id, kind, key, data_json, updated_at) VALUES (?, 'rule', 'r1', '{"ok":true}', ?)`, sessB.ID, now)
	_, _ = store.WriteDB().ExecContext(ctx, `INSERT INTO cloudtrail_delivery_watermarks (session_id, trail_key, last_event_id, updated_at) VALUES (?, 'main', 42, ?)`, sessB.ID, now)
	_, _ = store.WriteDB().ExecContext(ctx, `INSERT INTO audit_events (session_id, account_id, region, service, action, principal_arn, allowed, timestamp) VALUES (?, '111111111111', 'us-east-1', 's3', 'PutObject', 'arn:aws:iam::111111111111:role/ArenaAdmin', 1, ?)`, sessB.ID, now)
	_, _ = store.WriteDB().ExecContext(ctx, `INSERT INTO scenario_runs (session_id, scenario_id, check_results_json, all_passed, checked_at) VALUES (?, 'sc-x', '[]', 1, ?)`, sessB.ID, now)

	meta, err := sm.CreateSnapshot(ctx, sessB.ID, "checkpoint-1", "initial")
	if err != nil {
		t.Fatalf("CreateSnapshot: %v", err)
	}
	if meta.Scope != "control-plane-sqlite" || len(meta.Excluded) == 0 {
		t.Fatalf("expected honest scope/excluded metadata, got %+v", meta)
	}
	if meta.ResourceCounts["lambda_functions"] != 1 || meta.ResourceCounts["ec2_resources"] != 1 || meta.ResourceCounts["ecs_resources"] != 1 {
		t.Fatalf("unexpected resource counts: %+v", meta.ResourceCounts)
	}
	if _, hasAudit := meta.ResourceCounts["audit_events"]; hasAudit {
		t.Fatalf("audit_events must be excluded from snapshots")
	}
	if _, hasRuns := meta.ResourceCounts["scenario_runs"]; hasRuns {
		t.Fatalf("scenario_runs must be excluded from snapshots")
	}

	// Mutate live DB state after snapshot.
	_, _ = store.WriteDB().ExecContext(ctx, `DELETE FROM lambda_functions WHERE session_id=?`, sessB.ID)
	_, _ = store.WriteDB().ExecContext(ctx, `INSERT INTO ec2_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, '111111111111', 'us-east-1', 'vpc', 'vpc-after', '{}', ?)`, sessB.ID, now)
	_, _ = store.WriteDB().ExecContext(ctx, `INSERT INTO audit_events (session_id, account_id, region, service, action, principal_arn, allowed, timestamp) VALUES (?, '111111111111', 'us-east-1', 'ec2', 'TerminateInstances', 'arn:aws:iam::111111111111:role/ArenaAdmin', 1, ?)`, sessB.ID, now)

	// Cross-session restore and delete must fail closed.
	if _, err := sm.RestoreSnapshot(ctx, sessA.ID, meta.ID); !errors.Is(err, ErrSnapshotNotFound) {
		t.Fatalf("expected ErrSnapshotNotFound on cross-session restore, got %v", err)
	}
	if err := sm.DeleteSnapshot(ctx, sessA.ID, meta.ID); !errors.Is(err, ErrSnapshotNotFound) {
		t.Fatalf("expected ErrSnapshotNotFound on cross-session delete, got %v", err)
	}

	var beforeCalled, afterCalled bool
	sm.SetOnBeforeRestore(func(_ context.Context, sid string) error {
		beforeCalled = sid == sessB.ID
		return nil
	})
	sm.SetOnAfterRestore(func(_ context.Context, sess Session) ([]string, error) {
		afterCalled = sess.ID == sessB.ID
		return []string{"after-hook-note"}, nil
	})

	res, err := sm.RestoreSnapshot(ctx, sessB.ID, meta.ID)
	if err != nil {
		t.Fatalf("RestoreSnapshot: %v", err)
	}
	if !beforeCalled || !afterCalled {
		t.Fatalf("expected before/after restore hooks called, got before=%v after=%v", beforeCalled, afterCalled)
	}
	if res.RestoredRows != 5 {
		t.Fatalf("expected 5 restored rows, got %d", res.RestoredRows)
	}
	if len(res.Warnings) < 2 {
		t.Fatalf("expected scope warning + after-hook warning, got %v", res.Warnings)
	}

	// Verify BLOB round-trip.
	var gotZip []byte
	if err := store.ReadDB().QueryRowContext(ctx, `SELECT code_zip FROM lambda_functions WHERE session_id=? AND name='fn1'`, sessB.ID).Scan(&gotZip); err != nil {
		t.Fatalf("read restored lambda_functions: %v", err)
	}
	if !bytes.Equal(gotZip, zipBytes) {
		t.Fatalf("code_zip BLOB mismatch: got %x want %x", gotZip, zipBytes)
	}

	// Verify stale post-snapshot VPC was removed.
	var vpcCnt int
	_ = store.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM ec2_resources WHERE session_id=? AND id='vpc-after'`, sessB.ID).Scan(&vpcCnt)
	if vpcCnt != 0 {
		t.Fatalf("expected vpc-after deleted on restore, got %d", vpcCnt)
	}

	// Verify EC2 ContainerID cleared.
	var ec2JSON string
	_ = store.ReadDB().QueryRowContext(ctx, `SELECT data_json FROM ec2_resources WHERE session_id=? AND id='i-123'`, sessB.ID).Scan(&ec2JSON)
	if strings.Contains(ec2JSON, "old-ctr-99") {
		t.Fatalf("expected EC2 container_id cleared, got %s", ec2JSON)
	}

	// Verify ECS task marked STOPPED and _container_ids cleared.
	var ecsJSON string
	_ = store.ReadDB().QueryRowContext(ctx, `SELECT data_json FROM ecs_resources WHERE session_id=? AND kind='task'`, sessB.ID).Scan(&ecsJSON)
	if !strings.Contains(ecsJSON, `"lastStatus":"STOPPED"`) || strings.Contains(ecsJSON, "ecs-ctr-1") {
		t.Fatalf("expected ECS task marked STOPPED without _container_ids, got %s", ecsJSON)
	}

	// Verify excluded tables untouched (still 2 audit_events and 1 scenario_runs).
	var auditCnt, runCnt int
	_ = store.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE session_id=?`, sessB.ID).Scan(&auditCnt)
	_ = store.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM scenario_runs WHERE session_id=?`, sessB.ID).Scan(&runCnt)
	if auditCnt != 2 || runCnt != 1 {
		t.Fatalf("expected excluded tables preserved (audit=2, runs=1), got audit=%d runs=%d", auditCnt, runCnt)
	}

	// Gzip decompression bomb (> 64 MiB uncompressed) must be rejected cleanly.
	var bomb bytes.Buffer
	gw := gzip.NewWriter(&bomb)
	chunk := bytes.Repeat([]byte("a"), 1<<20)
	for i := 0; i < 65; i++ {
		_, _ = gw.Write(chunk)
	}
	_ = gw.Close()
	if _, err := store.WriteDB().ExecContext(ctx, `
		INSERT INTO session_snapshots (id, session_id, name, description, created_at, schema_version, payload_gz, resource_counts_json, size_bytes)
		VALUES ('snap-bomb', ?, 'bomb', '', ?, 2, ?, '{}', ?)
	`, sessB.ID, now, bomb.Bytes(), bomb.Len()); err != nil {
		t.Fatalf("insert bomb snapshot: %v", err)
	}
	if _, err := sm.RestoreSnapshot(ctx, sessB.ID, "snap-bomb"); !errors.Is(err, ErrInvalidSnapshot) {
		t.Fatalf("expected ErrInvalidSnapshot for >64MiB snapshot, got %v", err)
	}

	// ListSnapshots and DeleteSnapshot via HTTP API.
	api := NewAPIHandlerWithOptions(sm, nil, nil, APIOptions{
		CLIEnv: func(s *Session) string { return "export TEST_AK=AKIA-FROM-HOOK" },
	})
	rr := httptest.NewRecorder()
	api.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/arena/sessions/"+sessB.ID+"/snapshots", nil))
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), meta.ID) || strings.Contains(rr.Body.String(), "payload_gz") {
		t.Fatalf("unexpected GET snapshots response: %d %s", rr.Code, rr.Body.String())
	}

	// Pause + Resume via HTTP API returns cli_env from APIOptions.CLIEnv.
	rr = httptest.NewRecorder()
	api.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/arena/sessions/current/pause", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("POST pause failed: %d %s", rr.Code, rr.Body.String())
	}
	rr = httptest.NewRecorder()
	api.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/arena/sessions/"+sessB.ID+"/resume", nil))
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "AKIA-FROM-HOOK") {
		t.Fatalf("POST resume failed: %d %s", rr.Code, rr.Body.String())
	}

	// DELETE snapshot via HTTP API.
	rr = httptest.NewRecorder()
	api.ServeHTTP(rr, httptest.NewRequest(http.MethodDelete, "/api/arena/sessions/"+sessB.ID+"/snapshots/"+meta.ID, nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("DELETE snapshot failed: %d %s", rr.Code, rr.Body.String())
	}
}

func TestDeleteCurrentGuardForPersistentSession(t *testing.T) {
	ctx := context.Background()
	fake := dockerctl.NewFakeClient()
	sm, _ := newTestSMWithStore(t, fake)

	sess, err := sm.StartSession(ctx, StartSessionRequest{Name: "PersistGuard", Persistent: true})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	api := NewAPIHandler(sm, nil, nil)

	// Without ?force=true -> 409 Conflict, session stays active.
	rr := httptest.NewRecorder()
	api.ServeHTTP(rr, httptest.NewRequest(http.MethodDelete, "/api/arena/sessions/current", nil))
	if rr.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for persistent DELETE /current, got %d %s", rr.Code, rr.Body.String())
	}
	if sm.Active() == nil || sm.Active().ID != sess.ID {
		t.Fatalf("persistent session must remain active after 409")
	}

	// With ?force=true -> 200 OK, session stopped.
	rr = httptest.NewRecorder()
	api.ServeHTTP(rr, httptest.NewRequest(http.MethodDelete, "/api/arena/sessions/current?force=true", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for DELETE /current?force=true, got %d %s", rr.Code, rr.Body.String())
	}
	if sm.Active() != nil {
		t.Fatalf("expected session stopped after ?force=true")
	}
}

func TestPauseFailurePathsClearActiveSession(t *testing.T) {
	ctx := context.Background()

	// Case 1: DB update fails after onPause succeeded -> sm.active cleared and recovery error returned.
	fake1 := dockerctl.NewFakeClient()
	sm1, store1 := newTestSMWithStore(t, fake1)
	if _, err := sm1.StartSession(ctx, StartSessionRequest{Name: "PauseDBFail", Persistent: true}); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	onPauseCalled := false
	sm1.SetOnPause(func(_ context.Context, _ Session) error {
		onPauseCalled = true
		return nil
	})
	_ = store1.Close()
	if _, err := sm1.PauseActiveSession(ctx); err == nil {
		t.Fatalf("expected error when DB update fails during pause")
	} else if !strings.Contains(err.Error(), "cleared from active memory") {
		t.Fatalf("expected recovery message in error, got: %v", err)
	}
	if !onPauseCalled {
		t.Fatalf("expected onPause to have been called")
	}
	if sm1.Active() != nil {
		t.Fatalf("expected sm.active cleared even when DB update fails")
	}

	// Case 2: onPause returns error -> DB marked paused, sm.active cleared, error returned.
	fake2 := dockerctl.NewFakeClient()
	sm2, store2 := newTestSMWithStore(t, fake2)
	sess2, err := sm2.StartSession(ctx, StartSessionRequest{Name: "PauseHookFail", Persistent: true})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	sm2.SetOnPause(func(_ context.Context, _ Session) error {
		return errors.New("boom pause hook")
	})
	if _, err := sm2.PauseActiveSession(ctx); err == nil || !strings.Contains(err.Error(), "boom pause hook") {
		t.Fatalf("expected pause hook error, got: %v", err)
	}
	if sm2.Active() != nil {
		t.Fatalf("expected sm.active cleared when onPause fails")
	}
	var status2, pausedAt2 string
	if err := store2.ReadDB().QueryRowContext(ctx, `SELECT status, paused_at FROM sessions WHERE id=?`, sess2.ID).Scan(&status2, &pausedAt2); err != nil {
		t.Fatalf("query status: %v", err)
	}
	if status2 != "paused" || pausedAt2 == "" {
		t.Fatalf("expected status='paused' with paused_at set, got status=%q paused_at=%q", status2, pausedAt2)
	}
}

func TestRestorePausedRemovesStaleContainersAndPreservesEmulator(t *testing.T) {
	ctx := context.Background()
	fake := dockerctl.NewFakeClient()
	sm, _ := newTestSMWithStore(t, fake)

	sess, err := sm.StartSession(ctx, StartSessionRequest{Name: "PausedRestore", Persistent: true})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	meta, err := sm.CreateSnapshot(ctx, sess.ID, "base", "")
	if err != nil {
		t.Fatalf("CreateSnapshot: %v", err)
	}
	if _, err := sm.PauseActiveSession(ctx); err != nil {
		t.Fatalf("PauseActiveSession: %v", err)
	}

	fake.Containers["emu-keep"] = dockerctl.ContainerSpec{
		Name:   "emu-keep",
		Labels: map[string]string{"aws-arena.session": sess.ID, "aws-arena.role": "emulator"},
	}
	fake.Containers["ec2-stale"] = dockerctl.ContainerSpec{
		Name:   "ec2-stale",
		Labels: map[string]string{"aws-arena.session": sess.ID, "aws-arena.role": "ec2"},
	}
	fake.Containers["ecs-stale"] = dockerctl.ContainerSpec{
		Name:   "ecs-stale",
		Labels: map[string]string{"aws-arena.session": sess.ID, "aws-arena.role": "ecs-task"},
	}

	if _, err := sm.RestoreSnapshot(ctx, sess.ID, meta.ID); err != nil {
		t.Fatalf("RestoreSnapshot on paused session: %v", err)
	}
	if _, ok := fake.Containers["ec2-stale"]; ok {
		t.Fatalf("expected stale ec2 container removed")
	}
	if _, ok := fake.Containers["ecs-stale"]; ok {
		t.Fatalf("expected stale ecs-task container removed")
	}
	if _, ok := fake.Containers["emu-keep"]; !ok {
		t.Fatalf("expected emulator container preserved")
	}
}

func TestRestoreSnapshotValidationSessionIDAndUntrustedBlobCols(t *testing.T) {
	ctx := context.Background()
	fake := dockerctl.NewFakeClient()
	sm, store := newTestSMWithStore(t, fake)

	sess, err := sm.StartSession(ctx, StartSessionRequest{Name: "ValidateSnap", Persistent: true})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	now := time.Now().UTC().Format(time.RFC3339)

	insertRawSnap := func(id string, b snapshotBundle) {
		raw, mErr := json.Marshal(b)
		if mErr != nil {
			t.Fatalf("marshal bundle: %v", mErr)
		}
		var gzBuf bytes.Buffer
		gw := gzip.NewWriter(&gzBuf)
		_, _ = gw.Write(raw)
		_ = gw.Close()
		if _, iErr := store.WriteDB().ExecContext(ctx, `
			INSERT INTO session_snapshots (id, session_id, name, description, created_at, schema_version, payload_gz, resource_counts_json, size_bytes)
			VALUES (?, ?, ?, '', ?, 2, ?, '{}', ?)
		`, id, sess.ID, id, now, gzBuf.Bytes(), gzBuf.Len()); iErr != nil {
			t.Fatalf("insert raw snap %s: %v", id, iErr)
		}
	}

	// Mismatched session_id must be rejected with ErrInvalidSnapshot.
	insertRawSnap("snap-bad-sid", snapshotBundle{
		SchemaVersion: SnapshotSchemaVersion,
		Scope:         SnapshotScope,
		CreatedAt:     now,
		Tables: map[string]snapshotTableData{
			"ec2_resources": {
				Columns: []string{"session_id", "account_id", "region", "kind", "id", "data_json", "updated_at"},
				Rows:    [][]any{{"other-session", "111111111111", "us-east-1", "vpc", "vpc-bad", "{}", now}},
			},
		},
	})
	if _, err := sm.RestoreSnapshot(ctx, sess.ID, "snap-bad-sid"); !errors.Is(err, ErrInvalidSnapshot) {
		t.Fatalf("expected ErrInvalidSnapshot for mismatched session_id, got %v", err)
	}

	// Untrusted blob_cols claiming a TEXT column (data_json) is a BLOB must be ignored.
	// Plain JSON text (invalid base64) must restore verbatim as TEXT.
	insertRawSnap("snap-fake-blob", snapshotBundle{
		SchemaVersion: SnapshotSchemaVersion,
		Scope:         SnapshotScope,
		CreatedAt:     now,
		Tables: map[string]snapshotTableData{
			"ec2_resources": {
				Columns:  []string{"session_id", "account_id", "region", "kind", "id", "data_json", "updated_at"},
				BlobCols: []string{"data_json"},
				Rows:     [][]any{{sess.ID, "111111111111", "us-east-1", "vpc", "vpc-text", `{"plain":"text"}`, now}},
			},
		},
	})
	if _, err := sm.RestoreSnapshot(ctx, sess.ID, "snap-fake-blob"); err != nil {
		t.Fatalf("expected untrusted blob_cols to be ignored for TEXT column, got %v", err)
	}
	var gotJSON string
	if err := store.ReadDB().QueryRowContext(ctx, `SELECT data_json FROM ec2_resources WHERE session_id=? AND id='vpc-text'`, sess.ID).Scan(&gotJSON); err != nil {
		t.Fatalf("read restored vpc-text: %v", err)
	}
	if gotJSON != `{"plain":"text"}` {
		t.Fatalf("expected literal TEXT preserved, got %q", gotJSON)
	}
}

func TestDestroySavedSessionPreservesDBOnCleanupFailure(t *testing.T) {
	ctx := context.Background()
	fake := dockerctl.NewFakeClient()
	sm, store := newTestSMWithStore(t, fake)

	sess, err := sm.StartSession(ctx, StartSessionRequest{Name: "DestroyFail", Persistent: true})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, _ = store.WriteDB().ExecContext(ctx, `INSERT INTO ec2_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, '111111111111', 'us-east-1', 'vpc', 'vpc-keep', '{}', ?)`, sess.ID, now)

	sm.onTeardown = func(_ context.Context, _ string) error {
		return errors.New("teardown boom")
	}
	if err := sm.DestroySavedSession(ctx, sess.ID); err == nil || !strings.Contains(err.Error(), "teardown boom") {
		t.Fatalf("expected destroy error from onTeardown, got %v", err)
	}

	var status string
	if err := store.ReadDB().QueryRowContext(ctx, `SELECT status FROM sessions WHERE id=?`, sess.ID).Scan(&status); err != nil {
		t.Fatalf("query status: %v", err)
	}
	if status == "stopped" {
		t.Fatalf("session must NOT be marked stopped when cleanup fails")
	}
	var cnt int
	_ = store.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM ec2_resources WHERE session_id=?`, sess.ID).Scan(&cnt)
	if cnt != 1 {
		t.Fatalf("SQLite data must be preserved for retry on cleanup failure, got %d rows", cnt)
	}
}

func TestRestoreOnAfterRestoreErrorMarksPausedAndClearsActive(t *testing.T) {
	ctx := context.Background()
	fake := dockerctl.NewFakeClient()
	sm, store := newTestSMWithStore(t, fake)

	sess, err := sm.StartSession(ctx, StartSessionRequest{Name: "AfterRestoreFail", Persistent: true})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	meta, err := sm.CreateSnapshot(ctx, sess.ID, "snap-1", "")
	if err != nil {
		t.Fatalf("CreateSnapshot: %v", err)
	}
	sm.SetOnAfterRestore(func(_ context.Context, _ Session) ([]string, error) {
		return nil, errors.New("restart failed")
	})

	if _, err := sm.RestoreSnapshot(ctx, sess.ID, meta.ID); err == nil || !strings.Contains(err.Error(), "marked paused for recovery") {
		t.Fatalf("expected wrapped recovery error, got %v", err)
	}
	if sm.Active() != nil {
		t.Fatalf("expected sm.active cleared when onAfterRestore fails")
	}
	var status, pausedAt string
	if err := store.ReadDB().QueryRowContext(ctx, `SELECT status, paused_at FROM sessions WHERE id=?`, sess.ID).Scan(&status, &pausedAt); err != nil {
		t.Fatalf("query status: %v", err)
	}
	if status != "paused" || pausedAt == "" {
		t.Fatalf("expected status='paused' with paused_at set, got status=%q paused_at=%q", status, pausedAt)
	}
}

func TestRestorePreHookValidationAndTxFailureRecovery(t *testing.T) {
	ctx := context.Background()
	fake := dockerctl.NewFakeClient()
	sm, store := newTestSMWithStore(t, fake)

	sess, err := sm.StartSession(ctx, StartSessionRequest{Name: "PreHook", Persistent: true})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	now := time.Now().UTC().Format(time.RFC3339)

	insertRawSnap := func(snapID string, bundle snapshotBundle) {
		t.Helper()
		raw, mErr := json.Marshal(bundle)
		if mErr != nil {
			t.Fatalf("marshal bundle: %v", mErr)
		}
		var gzBuf bytes.Buffer
		gz := gzip.NewWriter(&gzBuf)
		_, _ = gz.Write(raw)
		_ = gz.Close()
		if _, iErr := store.WriteDB().ExecContext(ctx,
			`INSERT INTO session_snapshots (id, session_id, name, description, created_at, schema_version, resource_counts_json, size_bytes, payload_gz)
			 VALUES (?, ?, ?, '', ?, ?, '{}', ?, ?)`,
			snapID, sess.ID, snapID, now, SnapshotSchemaVersion, gzBuf.Len(), gzBuf.Bytes(),
		); iErr != nil {
			t.Fatalf("insert raw snapshot %s: %v", snapID, iErr)
		}
	}

	var beforeCalls int
	sm.SetOnBeforeRestore(func(_ context.Context, _ string) error {
		beforeCalls++
		return nil
	})

	// 1. Mismatched session_id must fail BEFORE onBeforeRestore.
	insertRawSnap("snap-bad-sid", snapshotBundle{
		SchemaVersion: SnapshotSchemaVersion,
		Scope:         SnapshotScope,
		CreatedAt:     now,
		Tables: map[string]snapshotTableData{
			"ec2_resources": {
				Columns: []string{"session_id", "account_id", "region", "kind", "id", "data_json", "updated_at"},
				Rows:    [][]any{{"other-session", "111111111111", "us-east-1", "vpc", "vpc-x", "{}", now}},
			},
		},
	})
	if _, err := sm.RestoreSnapshot(ctx, sess.ID, "snap-bad-sid"); !errors.Is(err, ErrInvalidSnapshot) {
		t.Fatalf("expected ErrInvalidSnapshot for bad session_id, got %v", err)
	}

	// 2. Bad row width must fail BEFORE onBeforeRestore.
	insertRawSnap("snap-bad-width", snapshotBundle{
		SchemaVersion: SnapshotSchemaVersion,
		Scope:         SnapshotScope,
		CreatedAt:     now,
		Tables: map[string]snapshotTableData{
			"ec2_resources": {
				Columns: []string{"session_id", "account_id", "region", "kind", "id", "data_json", "updated_at"},
				Rows:    [][]any{{sess.ID, "111111111111"}},
			},
		},
	})
	if _, err := sm.RestoreSnapshot(ctx, sess.ID, "snap-bad-width"); !errors.Is(err, ErrInvalidSnapshot) {
		t.Fatalf("expected ErrInvalidSnapshot for bad row width, got %v", err)
	}

	// 3. Invalid base64 for a real BLOB column (lambda_versions.zip_bytes) must fail BEFORE onBeforeRestore.
	insertRawSnap("snap-bad-b64", snapshotBundle{
		SchemaVersion: SnapshotSchemaVersion,
		Scope:         SnapshotScope,
		CreatedAt:     now,
		Tables: map[string]snapshotTableData{
			"lambda_versions": {
				Columns: []string{"session_id", "zip_bytes"},
				Rows:    [][]any{{sess.ID, "!!!not-base64!!!"}},
			},
		},
	})
	if _, err := sm.RestoreSnapshot(ctx, sess.ID, "snap-bad-b64"); !errors.Is(err, ErrInvalidSnapshot) {
		t.Fatalf("expected ErrInvalidSnapshot for invalid base64 blob, got %v", err)
	}

	// 4. Missing session_id column must fail BEFORE onBeforeRestore.
	insertRawSnap("snap-no-sid-col", snapshotBundle{
		SchemaVersion: SnapshotSchemaVersion,
		Scope:         SnapshotScope,
		CreatedAt:     now,
		Tables: map[string]snapshotTableData{
			"ec2_resources": {
				Columns: []string{"account_id", "region", "kind", "id", "data_json", "updated_at"},
				Rows:    [][]any{{"111111111111", "us-east-1", "vpc", "vpc-x", "{}", now}},
			},
		},
	})
	if _, err := sm.RestoreSnapshot(ctx, sess.ID, "snap-no-sid-col"); !errors.Is(err, ErrInvalidSnapshot) {
		t.Fatalf("expected ErrInvalidSnapshot for missing session_id col, got %v", err)
	}

	if beforeCalls != 0 {
		t.Fatalf("expected onBeforeRestore NOT to be called on invalid snapshots, called %d times", beforeCalls)
	}
	if sm.Active() == nil {
		t.Fatalf("expected session to remain active after pre-hook validation failures")
	}

	// 5. DB write failure AFTER onBeforeRestore must mark session paused and clear sm.active.
	insertRawSnap("snap-tx-fail", snapshotBundle{
		SchemaVersion: SnapshotSchemaVersion,
		Scope:         SnapshotScope,
		CreatedAt:     now,
		Tables: map[string]snapshotTableData{
			"ec2_resources": {
				Columns: []string{"session_id", "account_id", "region", "kind", "id", "data_json", "updated_at"},
				Rows:    [][]any{{sess.ID, "111111111111", "us-east-1", "vpc", "vpc-trigger", "{}", now}},
			},
		},
	})
	if _, err := store.WriteDB().ExecContext(ctx, `
		CREATE TRIGGER fail_ec2_insert BEFORE INSERT ON ec2_resources
		WHEN NEW.id = 'vpc-trigger'
		BEGIN
			SELECT RAISE(ABORT, 'simulated tx insert failure');
		END;
	`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	if _, err := sm.RestoreSnapshot(ctx, sess.ID, "snap-tx-fail"); err == nil || !strings.Contains(err.Error(), "marked paused for recovery") {
		t.Fatalf("expected recovery error on post-hook tx failure, got %v", err)
	}
	if beforeCalls != 1 {
		t.Fatalf("expected onBeforeRestore called once, got %d", beforeCalls)
	}
	if sm.Active() != nil {
		t.Fatalf("expected sm.active cleared on post-hook tx failure")
	}
	var status, pausedAt string
	if err := store.ReadDB().QueryRowContext(ctx, `SELECT status, paused_at FROM sessions WHERE id=?`, sess.ID).Scan(&status, &pausedAt); err != nil {
		t.Fatalf("query status: %v", err)
	}
	if status != "paused" || pausedAt == "" {
		t.Fatalf("expected status='paused' with paused_at set, got status=%q paused_at=%q", status, pausedAt)
	}
}

func TestStopSessionCheckedAndAPI409(t *testing.T) {
	ctx := context.Background()
	fake := dockerctl.NewFakeClient()
	sm, _ := newTestSMWithStore(t, fake)

	sess, err := sm.StartSession(ctx, StartSessionRequest{Name: "PersistGuard", Persistent: true})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	if err := sm.StopSessionChecked(ctx, false); !errors.Is(err, ErrNotPersistent) {
		t.Fatalf("expected ErrNotPersistent for persistent session with allowPersistent=false, got %v", err)
	}
	if sm.Active() == nil || sm.Active().ID != sess.ID {
		t.Fatalf("expected active session preserved after refused StopSessionChecked")
	}

	h := NewAPIHandler(sm, nil, nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodDelete, "/api/arena/sessions/current", nil))
	if rr.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict from DELETE /api/arena/sessions/current on persistent session, got %d %s", rr.Code, rr.Body.String())
	}

	if err := sm.StopSessionChecked(ctx, true); err != nil {
		t.Fatalf("StopSessionChecked(true): %v", err)
	}
	if sm.Active() != nil {
		t.Fatalf("expected active session cleared after StopSessionChecked(true)")
	}
}

func TestStartSessionFailsAndCleansUpWhenInsertFails(t *testing.T) {
	ctx := context.Background()
	fake := dockerctl.NewFakeClient()
	sm, store := newTestSMWithStore(t, fake)

	if _, err := store.WriteDB().ExecContext(ctx, `
		CREATE TRIGGER fail_session_insert BEFORE INSERT ON sessions
		BEGIN
			SELECT RAISE(ABORT, 'simulated session insert failure');
		END;
	`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}

	if _, err := sm.StartSession(ctx, StartSessionRequest{Name: "InsertFail", Persistent: true}); err == nil || !strings.Contains(err.Error(), "simulated session insert failure") {
		t.Fatalf("expected StartSession to fail on INSERT error, got %v", err)
	}
	if sm.Active() != nil {
		t.Fatalf("expected sm.active cleared when INSERT fails")
	}
	if len(fake.Containers) != 0 {
		t.Fatalf("expected emulator containers cleaned up when INSERT fails, got %d", len(fake.Containers))
	}
}

func TestStopSessionRemovesLabeledImages(t *testing.T) {
	ctx := context.Background()
	fake := dockerctl.NewFakeClient()
	sm, _ := newTestSMWithStore(t, fake)

	sess, err := sm.StartSession(ctx, StartSessionRequest{Persistent: false})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	lbl := map[string]string{"aws-arena.session": sess.ID}
	fake.Containers["c-ephem"] = dockerctl.ContainerSpec{Name: "c-ephem", Labels: lbl}
	if _, err := fake.CommitContainer(ctx, "c-ephem", "ami-ephem:1", lbl); err != nil {
		t.Fatalf("CommitContainer: %v", err)
	}
	if imgs, _ := fake.ListImagesByLabel(ctx, "aws-arena.session", sess.ID); len(imgs) != 1 {
		t.Fatalf("expected 1 labeled image before stop, got %v", imgs)
	}

	if err := sm.StopSession(ctx); err != nil {
		t.Fatalf("StopSession: %v", err)
	}
	if imgs, _ := fake.ListImagesByLabel(ctx, "aws-arena.session", sess.ID); len(imgs) != 0 {
		t.Fatalf("expected labeled images removed on ephemeral stop, got %v", imgs)
	}
}

func TestSessionManagerCloseSubscribersUnblocks(t *testing.T) {
	fake := dockerctl.NewFakeClient()
	sm, _ := newTestSMWithStore(t, fake)

	ch, unsub := sm.Subscribe()
	defer unsub()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for range ch {
		}
	}()

	sm.CloseSubscribers()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for subscriber channel to close")
	}

	ch2, unsub2 := sm.Subscribe()
	defer unsub2()
	if _, ok := <-ch2; ok {
		t.Fatal("expected post-close Subscribe channel to be closed immediately")
	}
}
