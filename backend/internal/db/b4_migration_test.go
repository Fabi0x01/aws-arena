package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestMigrateV5ToV6AndPurgeCloudMap(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "b4-v5.db")
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	_, _ = raw.Exec(`CREATE TABLE sessions (id TEXT PRIMARY KEY, scenario_id TEXT NOT NULL DEFAULT '', account_id TEXT NOT NULL, regions_json TEXT NOT NULL, air_gapped INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL, console_url TEXT NOT NULL, gateway_url TEXT NOT NULL, starting_principal_arn TEXT NOT NULL, started_at TEXT NOT NULL, ended_at TEXT, name TEXT NOT NULL DEFAULT '', persistent INTEGER NOT NULL DEFAULT 0, paused_at TEXT NOT NULL DEFAULT '', tunnel_token TEXT NOT NULL DEFAULT '', default_access_key_id TEXT NOT NULL DEFAULT '', runner_vars_json TEXT NOT NULL DEFAULT '{}', bootstrap_org INTEGER NOT NULL DEFAULT 0); PRAGMA user_version = 5;`)
	_ = raw.Close()

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open v5->v6: %v", err)
	}
	defer func() { _ = st.Close() }()

	var ver int
	_ = st.ReadDB().QueryRowContext(ctx, `PRAGMA user_version;`).Scan(&ver)
	if ver != CurrentSchemaVersion || CurrentSchemaVersion < 6 {
		t.Fatalf("expected user_version>=6, got %d", ver)
	}
	if _, err := st.WriteDB().ExecContext(ctx, `INSERT INTO cloudmap_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES ('s1','111111111111','us-east-1','namespace','ns-1','{}','2026-12-21T00:00:00Z')`); err != nil {
		t.Fatalf("insert cloudmap_resources: %v", err)
	}
	if err := st.PurgeSessionData(ctx, "s1"); err != nil {
		t.Fatalf("PurgeSessionData: %v", err)
	}
	var cnt int
	_ = st.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM cloudmap_resources WHERE session_id='s1'`).Scan(&cnt)
	if cnt != 0 {
		t.Fatalf("expected cloudmap_resources purged, got %d", cnt)
	}
}
