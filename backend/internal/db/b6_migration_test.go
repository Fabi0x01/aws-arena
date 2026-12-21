package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestMigrateV7ToV8AndPurgeB6Tables(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "b6-v7.db")
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	_, _ = raw.Exec(`CREATE TABLE sessions (id TEXT PRIMARY KEY, scenario_id TEXT NOT NULL DEFAULT '', account_id TEXT NOT NULL, regions_json TEXT NOT NULL, air_gapped INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL, console_url TEXT NOT NULL, gateway_url TEXT NOT NULL, starting_principal_arn TEXT NOT NULL, started_at TEXT NOT NULL, ended_at TEXT, name TEXT NOT NULL DEFAULT '', persistent INTEGER NOT NULL DEFAULT 0, paused_at TEXT NOT NULL DEFAULT '', tunnel_token TEXT NOT NULL DEFAULT '', default_access_key_id TEXT NOT NULL DEFAULT '', runner_vars_json TEXT NOT NULL DEFAULT '{}', bootstrap_org INTEGER NOT NULL DEFAULT 0); PRAGMA user_version = 7;`)
	_ = raw.Close()

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open v7->v8: %v", err)
	}
	defer func() { _ = st.Close() }()

	var ver int
	_ = st.ReadDB().QueryRowContext(ctx, `PRAGMA user_version;`).Scan(&ver)
	if ver != CurrentSchemaVersion || CurrentSchemaVersion < 8 {
		t.Fatalf("expected user_version==%d (>=8), got %d", CurrentSchemaVersion, ver)
	}
	tables := []string{"config_resources", "guardduty_resources", "backup_resources", "extra_services_resources"}
	for _, tbl := range tables {
		if _, err := st.WriteDB().ExecContext(ctx, `INSERT INTO `+tbl+` (session_id, account_id, region, kind, id, data_json, updated_at) VALUES ('s1','111111111111','us-east-1','k','i1','{}','2026-12-21T00:00:00Z')`); err != nil {
			t.Fatalf("insert %s: %v", tbl, err)
		}
	}
	if err := st.PurgeSessionData(ctx, "s1"); err != nil {
		t.Fatalf("PurgeSessionData: %v", err)
	}
	for _, tbl := range tables {
		var cnt int
		_ = st.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM `+tbl+` WHERE session_id='s1'`).Scan(&cnt)
		if cnt != 0 {
			t.Fatalf("expected %s purged, got %d", tbl, cnt)
		}
	}
}
