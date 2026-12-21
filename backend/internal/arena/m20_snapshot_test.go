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

func TestSnapshotV2RestoresOntoV3AndV3RoundTrip(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "snap-m20.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	if SnapshotSchemaVersion < 3 {
		t.Fatalf("expected SnapshotSchemaVersion>=3, got %d", SnapshotSchemaVersion)
	}
	if len(snapshotControlPlaneTables) < 39 {
		t.Fatalf("expected at least 39 snapshotControlPlaneTables, got %d", len(snapshotControlPlaneTables))
	}

	sm := NewSessionManager(st, nil, nil, nil)
	now := time.Now().UTC().Format(time.RFC3339)
	sid := "s-m20snap"
	if _, err := st.WriteDB().ExecContext(ctx, `
		INSERT INTO sessions (id, account_id, regions_json, status, persistent, console_url, gateway_url, starting_principal_arn, started_at, paused_at)
		VALUES (?, '111111111111', '["us-east-1"]', 'paused', 1, 'http://localhost', 'http://localhost:4566', 'arn:aws:iam::111111111111:role/ArenaAdmin', ?, ?)
	`, sid, now, now); err != nil {
		t.Fatalf("insert session: %v", err)
	}

	// Seed v3 rows and take a v3 snapshot.
	if _, err := st.WriteDB().ExecContext(ctx, `
		INSERT INTO sso_instances (session_id, instance_arn, identity_store_id, name, status, created_at)
		VALUES (?, 'arn:aws:sso:::instance/ssoins-1234', 'd-1234', 'default', 'ACTIVE', ?)
	`, sid, now); err != nil {
		t.Fatalf("insert sso_instance: %v", err)
	}
	if _, err := st.WriteDB().ExecContext(ctx, `
		INSERT INTO billing_budgets (session_id, account_id, budget_name, data_json, notifications_json, updated_at)
		VALUES (?, '111111111111', 'monthly-cap', '{"BudgetName":"monthly-cap"}', '[]', ?)
	`, sid, now); err != nil {
		t.Fatalf("insert budget: %v", err)
	}

	v3Meta, err := sm.CreateSnapshot(ctx, sid, "v3-baseline", "with m20 rows")
	if err != nil {
		t.Fatalf("CreateSnapshot v3: %v", err)
	}
	if v3Meta.SchemaVersion != SnapshotSchemaVersion {
		t.Fatalf("expected meta schema_version=%d, got %d", SnapshotSchemaVersion, v3Meta.SchemaVersion)
	}

	// Restore an older v2 snapshot (lacking v3 tables) -> must succeed and clear v3 tables.
	v2Bundle := snapshotBundle{
		SchemaVersion: 2,
		Scope:         SnapshotScope,
		CreatedAt:     now,
		Tables:        map[string]snapshotTableData{},
	}
	rawV2, _ := json.Marshal(v2Bundle)
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write(rawV2)
	_ = zw.Close()
	if _, err := st.WriteDB().ExecContext(ctx, `
		INSERT INTO session_snapshots (id, session_id, name, description, created_at, schema_version, payload_gz, resource_counts_json, size_bytes)
		VALUES ('snap-v2', ?, 'v2-old', '', ?, 2, ?, '{}', ?)
	`, sid, now, gz.Bytes(), gz.Len()); err != nil {
		t.Fatalf("insert v2 snapshot: %v", err)
	}
	if _, err := sm.RestoreSnapshot(ctx, sid, "snap-v2"); err != nil {
		t.Fatalf("RestoreSnapshot v2 onto v3: %v", err)
	}
	var cnt int
	if err := st.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM sso_instances WHERE session_id=?`, sid).Scan(&cnt); err != nil || cnt != 0 {
		t.Fatalf("expected v2 restore to clear sso_instances, got cnt=%d err=%v", cnt, err)
	}

	// Restore the v3 snapshot -> v3 rows return.
	if _, err := sm.RestoreSnapshot(ctx, sid, v3Meta.ID); err != nil {
		t.Fatalf("RestoreSnapshot v3: %v", err)
	}
	if err := st.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM sso_instances WHERE session_id=?`, sid).Scan(&cnt); err != nil || cnt != 1 {
		t.Fatalf("expected sso_instances=1 after v3 restore, got cnt=%d err=%v", cnt, err)
	}
	if err := st.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM billing_budgets WHERE session_id=?`, sid).Scan(&cnt); err != nil || cnt != 1 {
		t.Fatalf("expected billing_budgets=1 after v3 restore, got cnt=%d err=%v", cnt, err)
	}
}
