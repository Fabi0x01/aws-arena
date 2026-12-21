package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestMigrateV3ToV4AndPurgeSessionData(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "b2-v3.db")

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
		VALUES ('s-v3', '111111111111', '["us-east-1"]', 'ready', 'http://localhost', 'http://localhost:4566', 'arn:aws:iam::111111111111:role/ArenaAdmin', '2026-12-21T00:00:00Z');
		PRAGMA user_version = 3;
	`)
	_ = raw.Close()
	if err != nil {
		t.Fatalf("seed v3 db: %v", err)
	}

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open v3->v4: %v", err)
	}
	defer func() { _ = st.Close() }()

	var ver int
	if err := st.ReadDB().QueryRowContext(ctx, `PRAGMA user_version;`).Scan(&ver); err != nil {
		t.Fatalf("read user_version: %v", err)
	}
	if ver != CurrentSchemaVersion || CurrentSchemaVersion < 4 {
		t.Fatalf("expected user_version=CurrentSchemaVersion>=4, got ver=%d const=%d", ver, CurrentSchemaVersion)
	}
	if len(sessionScopedEphemeralTables) < 49 {
		t.Fatalf("expected at least 49 sessionScopedEphemeralTables, got %d", len(sessionScopedEphemeralTables))
	}

	wantTables := []string{
		"sfn_state_machines", "sfn_executions", "sfn_execution_history",
		"cfn_stacks", "cfn_stack_resources", "cfn_stack_events", "cfn_change_sets",
		"eb_pipes",
	}
	for _, tbl := range wantTables {
		var name string
		if err := st.ReadDB().QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&name); err != nil {
			t.Fatalf("expected v4 table %s to exist: %v", tbl, err)
		}
	}

	if _, err := st.WriteDB().ExecContext(ctx, `INSERT INTO sfn_state_machines (session_id, account_id, region, arn, name, data_json, tags_json, created_at, updated_at) VALUES ('s-v3','111111111111','us-east-1','arn:aws:states:us-east-1:111111111111:stateMachine:sm1','sm1','{}','{}','2026-12-21T00:00:00Z','2026-12-21T00:00:00Z')`); err != nil {
		t.Fatalf("insert sfn_state_machines: %v", err)
	}
	if _, err := st.WriteDB().ExecContext(ctx, `INSERT INTO cfn_stacks (session_id, account_id, region, stack_id, stack_name, status, data_json, template_body, created_at, updated_at) VALUES ('s-v3','111111111111','us-east-1','arn:aws:cloudformation:us-east-1:111111111111:stack/st1/1','st1','CREATE_COMPLETE','{}','{}','2026-12-21T00:00:00Z','2026-12-21T00:00:00Z')`); err != nil {
		t.Fatalf("insert cfn_stacks: %v", err)
	}
	if _, err := st.WriteDB().ExecContext(ctx, `INSERT INTO eb_pipes (session_id, account_id, region, name, arn, state, data_json, tags_json, updated_at) VALUES ('s-v3','111111111111','us-east-1','p1','arn:aws:pipes:us-east-1:111111111111:pipe/p1','RUNNING','{}','{}','2026-12-21T00:00:00Z')`); err != nil {
		t.Fatalf("insert eb_pipes: %v", err)
	}

	if err := st.PurgeSessionData(ctx, "s-v3"); err != nil {
		t.Fatalf("PurgeSessionData: %v", err)
	}
	for _, tbl := range []string{"sfn_state_machines", "cfn_stacks", "eb_pipes"} {
		var cnt int
		if err := st.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM `+tbl+` WHERE session_id='s-v3'`).Scan(&cnt); err != nil || cnt != 0 {
			t.Fatalf("expected %s purged, got cnt=%d err=%v", tbl, cnt, err)
		}
	}
}
