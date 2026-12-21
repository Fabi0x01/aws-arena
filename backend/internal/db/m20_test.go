package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestMigrateV2ToV3AndRejectsFutureVersion(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "m20-v2.db")

	// Seed a synthetic v2 database (without v3 tables or sessions.bootstrap_org).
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
			runner_vars_json TEXT NOT NULL DEFAULT '{}'
		);
		INSERT INTO sessions (id, account_id, regions_json, status, console_url, gateway_url, starting_principal_arn, started_at)
		VALUES ('s-legacy', '111111111111', '["us-east-1"]', 'ready', 'http://localhost', 'http://localhost:4566', 'arn:aws:iam::111111111111:role/ArenaAdmin', '2026-12-20T00:00:00Z');
		PRAGMA user_version = 2;
	`)
	_ = raw.Close()
	if err != nil {
		t.Fatalf("seed v2 db: %v", err)
	}

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open v2->v3: %v", err)
	}
	defer func() { _ = st.Close() }()

	var ver int
	if err := st.ReadDB().QueryRowContext(ctx, `PRAGMA user_version;`).Scan(&ver); err != nil {
		t.Fatalf("read user_version: %v", err)
	}
	if ver != CurrentSchemaVersion || CurrentSchemaVersion < 3 {
		t.Fatalf("expected user_version=CurrentSchemaVersion>=3, got ver=%d const=%d", ver, CurrentSchemaVersion)
	}
	if len(sessionScopedEphemeralTables) < 41 {
		t.Fatalf("expected at least 41 sessionScopedEphemeralTables, got %d", len(sessionScopedEphemeralTables))
	}

	var bootstrapOrg int
	if err := st.ReadDB().QueryRowContext(ctx, `SELECT bootstrap_org FROM sessions WHERE id='s-legacy'`).Scan(&bootstrapOrg); err != nil {
		t.Fatalf("read sessions.bootstrap_org: %v", err)
	}
	if bootstrapOrg != 0 {
		t.Fatalf("expected default bootstrap_org=0, got %d", bootstrapOrg)
	}

	wantTables := []string{
		"sso_instances", "sso_identities", "sso_memberships", "sso_permission_sets", "sso_account_assignments",
		"billing_budgets", "resource_groups", "resource_tags_overlay", "ram_resource_shares", "ram_associations", "sechub_state",
	}
	for _, tbl := range wantTables {
		var name string
		if err := st.ReadDB().QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&name); err != nil {
			t.Fatalf("expected v3 table %s to exist: %v", tbl, err)
		}
	}

	// Verify PurgeSessionData clears new v3 tables.
	if _, err := st.WriteDB().ExecContext(ctx,
		`INSERT INTO billing_budgets (session_id, account_id, budget_name, data_json, notifications_json, updated_at) VALUES ('s-legacy','111111111111','b1','{}','[]','2026-12-20T00:00:00Z')`); err != nil {
		t.Fatalf("insert budget: %v", err)
	}
	if err := st.PurgeSessionData(ctx, "s-legacy"); err != nil {
		t.Fatalf("PurgeSessionData: %v", err)
	}
	var cnt int
	if err := st.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM billing_budgets WHERE session_id='s-legacy'`).Scan(&cnt); err != nil || cnt != 0 {
		t.Fatalf("expected billing_budgets purged, got cnt=%d err=%v", cnt, err)
	}
	_ = st.Close()

	// Verify future version (>3) is rejected before DDL.
	futurePath := filepath.Join(t.TempDir(), "future.db")
	raw2, err := sql.Open("sqlite", futurePath)
	if err != nil {
		t.Fatalf("open future db: %v", err)
	}
	_, _ = raw2.Exec(`PRAGMA user_version = 99;`)
	_ = raw2.Close()
	if _, err := Open(futurePath); err == nil {
		t.Fatalf("expected Open to reject user_version=99")
	}
}
