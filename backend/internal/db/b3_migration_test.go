package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestMigrateV4ToV5AndPurgeSessionData(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "b3-v4.db")

	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	_, err = raw.Exec(`
		CREATE TABLE sessions (
			id TEXT PRIMARY KEY,
			scenario_id TEXT NOT NULL DEFAULT '',
			account_id TEXT NOT NULL,
			regions_json TEXT NOT NULL,
			air_gapped INTEGER NOT NULL DEFAULT 0,
			status TEXT NOT NULL,
			console_url TEXT NOT NULL,
			gateway_url TEXT NOT NULL,
			starting_principal_arn TEXT NOT NULL,
			started_at TEXT NOT NULL,
			ended_at TEXT,
			name TEXT NOT NULL DEFAULT '',
			persistent INTEGER NOT NULL DEFAULT 0,
			paused_at TEXT NOT NULL DEFAULT '',
			tunnel_token TEXT NOT NULL DEFAULT '',
			default_access_key_id TEXT NOT NULL DEFAULT '',
			runner_vars_json TEXT NOT NULL DEFAULT '{}',
			bootstrap_org INTEGER NOT NULL DEFAULT 0
		);
		INSERT INTO sessions (id, account_id, regions_json, status, console_url, gateway_url, starting_principal_arn, started_at)
		VALUES ('s-v4', '111111111111', '["us-east-1"]', 'ready', 'http://localhost', 'http://localhost:4566', 'arn:aws:iam::111111111111:role/ArenaAdmin', '2026-12-21T00:00:00Z');
		PRAGMA user_version = 4;
	`)
	_ = raw.Close()
	if err != nil {
		t.Fatalf("seed v4 db: %v", err)
	}

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open v4->v5: %v", err)
	}
	defer func() { _ = st.Close() }()

	var ver int
	if err := st.ReadDB().QueryRowContext(ctx, `PRAGMA user_version;`).Scan(&ver); err != nil {
		t.Fatalf("read user_version: %v", err)
	}
	if ver != CurrentSchemaVersion || CurrentSchemaVersion < 5 {
		t.Fatalf("expected user_version=CurrentSchemaVersion>=5, got ver=%d const=%d", ver, CurrentSchemaVersion)
	}
	for _, tbl := range []string{"rds_resources", "elasticache_resources", "redshift_resources"} {
		var name string
		if err := st.ReadDB().QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&name); err != nil {
			t.Fatalf("expected v5 table %s: %v", tbl, err)
		}
		if _, err := st.WriteDB().ExecContext(ctx, `INSERT INTO `+tbl+` (session_id, account_id, region, kind, id, data_json, tags_json, updated_at) VALUES ('s-v4','111111111111','us-east-1','instance','x1','{}','{}','2026-12-21T00:00:00Z')`); err != nil {
			t.Fatalf("insert %s: %v", tbl, err)
		}
	}
	if err := st.PurgeSessionData(ctx, "s-v4"); err != nil {
		t.Fatalf("PurgeSessionData: %v", err)
	}
	for _, tbl := range []string{"rds_resources", "elasticache_resources", "redshift_resources"} {
		var cnt int
		if err := st.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM `+tbl+` WHERE session_id='s-v4'`).Scan(&cnt); err != nil || cnt != 0 {
			t.Fatalf("expected %s purged, got cnt=%d err=%v", tbl, cnt, err)
		}
	}
}
