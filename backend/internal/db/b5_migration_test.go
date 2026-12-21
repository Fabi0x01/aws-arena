package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestMigrateV6ToV7AndPurgeB5Tables(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "b5-v6.db")
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	_, _ = raw.Exec(`CREATE TABLE sessions (id TEXT PRIMARY KEY, scenario_id TEXT NOT NULL DEFAULT '', account_id TEXT NOT NULL, regions_json TEXT NOT NULL, air_gapped INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL, console_url TEXT NOT NULL, gateway_url TEXT NOT NULL, starting_principal_arn TEXT NOT NULL, started_at TEXT NOT NULL, ended_at TEXT, name TEXT NOT NULL DEFAULT '', persistent INTEGER NOT NULL DEFAULT 0, paused_at TEXT NOT NULL DEFAULT '', tunnel_token TEXT NOT NULL DEFAULT '', default_access_key_id TEXT NOT NULL DEFAULT '', runner_vars_json TEXT NOT NULL DEFAULT '{}', bootstrap_org INTEGER NOT NULL DEFAULT 0); PRAGMA user_version = 6;`)
	_ = raw.Close()

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open v6->v7: %v", err)
	}
	defer func() { _ = st.Close() }()

	var ver int
	_ = st.ReadDB().QueryRowContext(ctx, `PRAGMA user_version;`).Scan(&ver)
	if ver != CurrentSchemaVersion || CurrentSchemaVersion < 7 {
		t.Fatalf("expected user_version==%d (>=7), got %d", CurrentSchemaVersion, ver)
	}
	if _, err := st.WriteDB().ExecContext(ctx, `INSERT INTO cicd_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES ('s1','111111111111','us-east-1','cc_repo','r1','{}','2026-12-21T00:00:00Z')`); err != nil {
		t.Fatalf("insert cicd_resources: %v", err)
	}
	if _, err := st.WriteDB().ExecContext(ctx, `INSERT INTO dataplane_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES ('s1','111111111111','us-east-1','msk_cluster','c1','{}','2026-12-21T00:00:00Z')`); err != nil {
		t.Fatalf("insert dataplane_resources: %v", err)
	}
	if err := st.PurgeSessionData(ctx, "s1"); err != nil {
		t.Fatalf("PurgeSessionData: %v", err)
	}
	for _, tbl := range []string{"cicd_resources", "dataplane_resources"} {
		var cnt int
		_ = st.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM `+tbl+` WHERE session_id='s1'`).Scan(&cnt)
		if cnt != 0 {
			t.Fatalf("expected %s purged, got %d", tbl, cnt)
		}
	}
}
