package arena

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

func TestSnapshotV3RestoresOntoV4AndV4RoundTrip(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "snap-b2.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	if SnapshotSchemaVersion < 4 {
		t.Fatalf("expected SnapshotSchemaVersion>=4, got %d", SnapshotSchemaVersion)
	}
	if len(snapshotControlPlaneTables) < 47 {
		t.Fatalf("expected at least 47 snapshotControlPlaneTables, got %d", len(snapshotControlPlaneTables))
	}

	sm := NewSessionManager(st, nil, nil, nil)
	now := time.Now().UTC().Format(time.RFC3339)
	sid := "s-b2snap"
	if _, err := st.WriteDB().ExecContext(ctx, `
		INSERT INTO sessions (id, account_id, regions_json, status, persistent, console_url, gateway_url, starting_principal_arn, started_at, paused_at)
		VALUES (?, '111111111111', '["us-east-1"]', 'paused', 1, 'http://localhost', 'http://localhost:4566', 'arn:aws:iam::111111111111:role/ArenaAdmin', ?, ?)
	`, sid, now, now); err != nil {
		t.Fatalf("insert session: %v", err)
	}

	if _, err := st.WriteDB().ExecContext(ctx, `INSERT INTO sfn_state_machines (session_id, account_id, region, arn, name, data_json, tags_json, created_at, updated_at) VALUES (?, '111111111111', 'us-east-1', 'arn:aws:states:us-east-1:111111111111:stateMachine:sm1', 'sm1', '{"name":"sm1"}', '{}', ?, ?)`, sid, now, now); err != nil {
		t.Fatalf("insert sfn_state_machines: %v", err)
	}
	if _, err := st.WriteDB().ExecContext(ctx, `INSERT INTO cfn_stacks (session_id, account_id, region, stack_id, stack_name, status, data_json, template_body, created_at, updated_at) VALUES (?, '111111111111', 'us-east-1', 'arn:aws:cloudformation:us-east-1:111111111111:stack/st1/1', 'st1', 'CREATE_COMPLETE', '{}', '{}', ?, ?)`, sid, now, now); err != nil {
		t.Fatalf("insert cfn_stacks: %v", err)
	}
	if _, err := st.WriteDB().ExecContext(ctx, `INSERT INTO eb_pipes (session_id, account_id, region, name, arn, state, data_json, tags_json, updated_at) VALUES (?, '111111111111', 'us-east-1', 'p1', 'arn:aws:pipes:us-east-1:111111111111:pipe/p1', 'RUNNING', '{}', '{}', ?)`, sid, now); err != nil {
		t.Fatalf("insert eb_pipes: %v", err)
	}

	v4Meta, err := sm.CreateSnapshot(ctx, sid, "v4-baseline", "with b2 rows")
	if err != nil {
		t.Fatalf("CreateSnapshot v4: %v", err)
	}
	if v4Meta.SchemaVersion != SnapshotSchemaVersion {
		t.Fatalf("expected meta schema_version=%d, got %d", SnapshotSchemaVersion, v4Meta.SchemaVersion)
	}

	// Restore an older v3 snapshot (lacking v4 tables) -> clears v4 tables.
	v3Bundle := snapshotBundle{
		SchemaVersion: 3,
		Scope:         SnapshotScope,
		CreatedAt:     now,
		Tables:        map[string]snapshotTableData{},
	}
	rawV3, _ := json.Marshal(v3Bundle)
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write(rawV3)
	_ = zw.Close()
	if _, err := st.WriteDB().ExecContext(ctx, `
		INSERT INTO session_snapshots (id, session_id, name, description, created_at, schema_version, payload_gz, resource_counts_json, size_bytes)
		VALUES ('snap-v3', ?, 'v3-old', '', ?, 3, ?, '{}', ?)
	`, sid, now, gz.Bytes(), gz.Len()); err != nil {
		t.Fatalf("insert v3 snapshot: %v", err)
	}
	if _, err := sm.RestoreSnapshot(ctx, sid, "snap-v3"); err != nil {
		t.Fatalf("RestoreSnapshot v3 onto v4: %v", err)
	}
	for _, tbl := range []string{"sfn_state_machines", "cfn_stacks", "eb_pipes"} {
		var cnt int
		if err := st.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM `+tbl+` WHERE session_id=?`, sid).Scan(&cnt); err != nil || cnt != 0 {
			t.Fatalf("expected v3 restore to clear %s, got cnt=%d err=%v", tbl, cnt, err)
		}
	}

	// Restore v4 snapshot -> v4 rows return.
	if _, err := sm.RestoreSnapshot(ctx, sid, v4Meta.ID); err != nil {
		t.Fatalf("RestoreSnapshot v4: %v", err)
	}
	for _, tbl := range []string{"sfn_state_machines", "cfn_stacks", "eb_pipes"} {
		var cnt int
		if err := st.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM `+tbl+` WHERE session_id=?`, sid).Scan(&cnt); err != nil || cnt != 1 {
			t.Fatalf("expected %s=1 after v4 restore, got cnt=%d err=%v", tbl, cnt, err)
		}
	}
}
