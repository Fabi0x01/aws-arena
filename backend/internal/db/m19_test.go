package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestM19FileDBReaderWriterPoolsAndPragmas(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m19.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	if st.ReadDB() == nil || st.WriteDB() == nil {
		t.Fatal("expected non-nil ReadDB and WriteDB")
	}
	if st.DB() != st.WriteDB() {
		t.Fatal("expected DB() == WriteDB()")
	}
	if st.ReadDB() == st.WriteDB() {
		t.Fatal("expected distinct ReadDB() and WriteDB() for file-backed DB")
	}

	var mode string
	if err := st.WriteDB().QueryRow(`PRAGMA journal_mode;`).Scan(&mode); err != nil {
		t.Fatalf("journal_mode: %v", err)
	}
	if mode != "wal" {
		t.Fatalf("expected journal_mode=wal, got %q", mode)
	}

	var syncMode int
	if err := st.WriteDB().QueryRow(`PRAGMA synchronous;`).Scan(&syncMode); err != nil {
		t.Fatalf("synchronous: %v", err)
	}
	if syncMode != 1 {
		t.Fatalf("expected synchronous=1 (NORMAL), got %d", syncMode)
	}

	var queryOnly int
	if err := st.ReadDB().QueryRow(`PRAGMA query_only;`).Scan(&queryOnly); err != nil {
		t.Fatalf("reader query_only: %v", err)
	}
	if queryOnly != 1 {
		t.Fatalf("expected reader query_only=1, got %d", queryOnly)
	}

	var userVer int
	if err := st.ReadDB().QueryRow(`PRAGMA user_version;`).Scan(&userVer); err != nil {
		t.Fatalf("user_version: %v", err)
	}
	if userVer != CurrentSchemaVersion {
		t.Fatalf("expected user_version=%d, got %d", CurrentSchemaVersion, userVer)
	}

	// Reader must reject writes due to query_only(ON).
	_, err = st.ReadDB().Exec(`INSERT INTO console_preferences (scope, data_json, updated_at) VALUES ('ro-test', '{}', '2026-01-01T00:00:00Z')`)
	if err == nil {
		t.Fatal("expected INSERT on ReadDB() to fail due to query_only(ON), got nil")
	}

	// Writer succeeds and reader sees committed row.
	if _, err := st.WriteDB().Exec(`INSERT INTO console_preferences (scope, data_json, updated_at) VALUES ('rw-test', '{"ok":true}', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatalf("writer INSERT failed: %v", err)
	}
	var got string
	if err := st.ReadDB().QueryRow(`SELECT data_json FROM console_preferences WHERE scope='rw-test'`).Scan(&got); err != nil {
		t.Fatalf("reader SELECT failed: %v", err)
	}
	if got != `{"ok":true}` {
		t.Fatalf("expected {\"ok\":true}, got %s", got)
	}

	// Passive checkpoint succeeds.
	if err := st.Checkpoint(context.Background()); err != nil {
		t.Fatalf("Checkpoint: %v", err)
	}
}

func TestM19MemoryDBAliasesReaderAndWriter(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open(:memory:): %v", err)
	}
	defer st.Close()

	if st.ReadDB() != st.WriteDB() {
		t.Fatal("expected ReadDB() == WriteDB() for :memory: DB")
	}
	if st.DB() != st.WriteDB() {
		t.Fatal("expected DB() == WriteDB()")
	}

	var userVer int
	if err := st.ReadDB().QueryRow(`PRAGMA user_version;`).Scan(&userVer); err != nil {
		t.Fatalf("user_version: %v", err)
	}
	if userVer != CurrentSchemaVersion {
		t.Fatalf("expected user_version=%d, got %d", CurrentSchemaVersion, userVer)
	}
	if err := st.Checkpoint(context.Background()); err != nil {
		t.Fatalf("memory Checkpoint should be no-op, got: %v", err)
	}
}

func TestM19MigrationsFromLegacyV0AndRejectsFutureVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy_v0.db")
	raw, err := sql.Open("sqlite", "file:"+path)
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
			ended_at TEXT
		);
		INSERT INTO sessions (id, scenario_id, account_id, regions_json, air_gapped, status, console_url, gateway_url, starting_principal_arn, started_at)
		VALUES ('s-old', 'iam-1', '111111111111', '["us-east-1"]', 0, 'stopped', 'http://old', 'http://gw', 'arn:aws:iam::111111111111:role/Admin', '2026-01-01T00:00:00Z');

		CREATE TABLE sts_sessions (
			access_key_id TEXT PRIMARY KEY,
			session_id TEXT NOT NULL,
			account_id TEXT NOT NULL,
			principal_arn TEXT NOT NULL,
			secret_access_key TEXT NOT NULL,
			session_token TEXT NOT NULL,
			session_policy_json TEXT,
			is_root INTEGER NOT NULL DEFAULT 0,
			expires_at TEXT NOT NULL
		);
		INSERT INTO sts_sessions (access_key_id, session_id, account_id, principal_arn, secret_access_key, session_token, is_root, expires_at)
		VALUES ('AKIAOLD', 's-old', '111111111111', 'arn:aws:iam::111111111111:role/Admin', 'sec', 'tok', 0, '2027-01-01T00:00:00Z');

		CREATE TABLE audit_events (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id TEXT NOT NULL,
			account_id TEXT NOT NULL,
			region TEXT NOT NULL,
			service TEXT NOT NULL,
			action TEXT NOT NULL,
			principal_arn TEXT NOT NULL,
			source_ip TEXT NOT NULL DEFAULT '',
			source_vpce TEXT NOT NULL DEFAULT '',
			allowed INTEGER NOT NULL,
			error_code TEXT NOT NULL DEFAULT '',
			timestamp TEXT NOT NULL
		);
		INSERT INTO audit_events (session_id, account_id, region, service, action, principal_arn, allowed, timestamp)
		VALUES ('s-old', '111111111111', 'us-east-1', 's3', 's3:ListBuckets', 'arn:aws:iam::111111111111:role/Admin', 1, '2026-01-01T00:00:00Z');
	`)
	if err != nil {
		t.Fatalf("seed legacy v0: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw: %v", err)
	}

	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open legacy v0: %v", err)
	}

	var ver int
	if err := st.ReadDB().QueryRow(`PRAGMA user_version;`).Scan(&ver); err != nil {
		t.Fatalf("read user_version: %v", err)
	}
	if ver != CurrentSchemaVersion {
		t.Fatalf("expected migrated user_version=%d, got %d", CurrentSchemaVersion, ver)
	}

	// Verify preserved rows + new columns have defaults.
	var name, pausedAt, tunnelTok, defaultAK, runnerVars string
	var persistent int
	if err := st.ReadDB().QueryRow(`SELECT name, persistent, paused_at, tunnel_token, default_access_key_id, runner_vars_json FROM sessions WHERE id='s-old'`).
		Scan(&name, &persistent, &pausedAt, &tunnelTok, &defaultAK, &runnerVars); err != nil {
		t.Fatalf("select migrated sessions row: %v", err)
	}
	if persistent != 0 || runnerVars != "{}" {
		t.Fatalf("unexpected sessions defaults: persistent=%d runnerVars=%q", persistent, runnerVars)
	}

	var inactive int
	var parentARN string
	if err := st.ReadDB().QueryRow(`SELECT inactive, parent_principal_arn FROM sts_sessions WHERE access_key_id='AKIAOLD'`).Scan(&inactive, &parentARN); err != nil {
		t.Fatalf("select migrated sts_sessions row: %v", err)
	}
	if inactive != 0 || parentARN != "" {
		t.Fatalf("unexpected sts_sessions defaults: inactive=%d parent=%q", inactive, parentARN)
	}

	var resourceARNs, denyReason, matchedSource string
	if err := st.ReadDB().QueryRow(`SELECT resource_arns, deny_reason, matched_source FROM audit_events WHERE session_id='s-old'`).
		Scan(&resourceARNs, &denyReason, &matchedSource); err != nil {
		t.Fatalf("select migrated audit_events row: %v", err)
	}
	if resourceARNs != "[]" || denyReason != "" || matchedSource != "" {
		t.Fatalf("unexpected audit_events defaults: arns=%q deny=%q src=%q", resourceARNs, denyReason, matchedSource)
	}

	// Verify new v2 tables and indexes exist.
	for _, tbl := range []string{"session_snapshots", "cloudtrail_delivery_watermarks", "bridge_state"} {
		var found string
		if err := st.ReadDB().QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&found); err != nil || found != tbl {
			t.Fatalf("expected table %q after migration, err=%v", tbl, err)
		}
	}
	for _, idx := range []string{"idx_sessions_status_persistent", "idx_session_snapshots_session", "idx_audit_events_session_acct_id"} {
		var found string
		if err := st.ReadDB().QueryRow(`SELECT name FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&found); err != nil || found != idx {
			t.Fatalf("expected index %q after migration, err=%v", idx, err)
		}
	}

	// Set future user_version=99 and verify Open refuses it.
	if _, err := st.WriteDB().Exec(`PRAGMA user_version = 99;`); err != nil {
		t.Fatalf("set user_version=99: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	if _, err := Open(path); err == nil {
		t.Fatal("expected Open to reject database with user_version=99")
	} else if !strings.Contains(err.Error(), "newer than supported") {
		t.Fatalf("unexpected error for user_version=99: %v", err)
	}
}

func TestM19ExplainQueryPlanUsesIndexes(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	cases := []struct {
		name      string
		query     string
		args      []any
		wantIndex string
	}{
		{
			name:      "audit_events by session/account ordered by id desc",
			query:     `EXPLAIN QUERY PLAN SELECT id, action FROM audit_events WHERE session_id=? AND account_id=? ORDER BY id DESC LIMIT 50`,
			args:      []any{"s-1", "111111111111"},
			wantIndex: "idx_audit_events_session_acct_id",
		},
		{
			name:      "audit_events by session/account/allowed ordered by id desc",
			query:     `EXPLAIN QUERY PLAN SELECT id, action FROM audit_events WHERE session_id=? AND account_id=? AND allowed=? ORDER BY id DESC LIMIT 50`,
			args:      []any{"s-1", "111111111111", 0},
			wantIndex: "idx_audit_events_session_acct_allowed_id",
		},
		{
			name:      "ec2_resources by session/account/kind",
			query:     `EXPLAIN QUERY PLAN SELECT id, data_json FROM ec2_resources WHERE session_id=? AND account_id=? AND kind=?`,
			args:      []any{"s-1", "111111111111", "vpc"},
			wantIndex: "idx_ec2_resources_session_acct_kind",
		},
		{
			name:      "org_policy_attachments by session/target",
			query:     `EXPLAIN QUERY PLAN SELECT policy_id FROM org_policy_attachments WHERE session_id=? AND target_id=?`,
			args:      []any{"s-1", "ou-1"},
			wantIndex: "idx_org_policy_attachments_target",
		},
		{
			name:      "fsrs_review_logs range query",
			query:     `EXPLAIN QUERY PLAN SELECT COUNT(*) FROM fsrs_review_logs WHERE reviewed_at >= ? AND reviewed_at < ?`,
			args:      []any{"2026-12-20T00:00:00Z", "2026-12-21T00:00:00Z"},
			wantIndex: "idx_fsrs_review_logs_reviewed_at",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := st.ReadDB().Query(tc.query, tc.args...)
			if err != nil {
				t.Fatalf("explain query: %v", err)
			}
			defer rows.Close()
			var details []string
			for rows.Next() {
				var id, parent, notused int
				var detail string
				if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
					t.Fatalf("scan plan: %v", err)
				}
				details = append(details, detail)
			}
			joined := strings.Join(details, " | ")
			if !strings.Contains(joined, tc.wantIndex) {
				t.Fatalf("expected query plan to use %q, got: %s", tc.wantIndex, joined)
			}
		})
	}
}

func TestM19ConcurrentReadersAndWriterNoBusy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stress.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	// Seed initial rows so readers always hit populated pages.
	for i := 0; i < 20; i++ {
		if _, err := st.WriteDB().Exec(
			`INSERT INTO audit_events (session_id, account_id, region, service, action, principal_arn, allowed, timestamp)
			 VALUES ('s-stress', '111111111111', 'us-east-1', 's3', 's3:GetObject', 'arn:aws:iam::111111111111:role/Admin', ?, ?)`,
			i%2, time.Now().UTC().Format(time.RFC3339),
		); err != nil {
			t.Fatalf("seed audit_events: %v", err)
		}
	}

	errCh := make(chan error, 64)
	var wg sync.WaitGroup

	// 1 writer goroutine performing 150 inserts.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 150; i++ {
			_, err := st.WriteDB().Exec(
				`INSERT INTO audit_events (session_id, account_id, region, service, action, principal_arn, allowed, timestamp)
				 VALUES ('s-stress', '111111111111', 'us-east-1', 'ec2', ?, 'arn:aws:iam::111111111111:role/Admin', ?, ?)`,
				fmt.Sprintf("ec2:Action%d", i), i%2, time.Now().UTC().Format(time.RFC3339),
			)
			if err != nil {
				errCh <- fmt.Errorf("writer iter %d: %w", i, err)
				return
			}
		}
	}()

	// 8 concurrent reader goroutines performing 100 queries each.
	for r := 0; r < 8; r++ {
		wg.Add(1)
		go func(rid int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				var count int
				err := st.ReadDB().QueryRow(
					`SELECT COUNT(*) FROM audit_events WHERE session_id='s-stress' AND account_id='111111111111'`,
				).Scan(&count)
				if err != nil {
					errCh <- fmt.Errorf("reader %d iter %d: %w", rid, i, err)
					return
				}
				if count < 20 {
					errCh <- fmt.Errorf("reader %d iter %d saw too few rows: %d", rid, i, count)
					return
				}
			}
		}(r)
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Error(err)
	}
}

func TestM19PurgeSessionDataPreservesSessionsAndScenarioRuns(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	stmts := []string{
		`INSERT INTO sessions (id, scenario_id, account_id, regions_json, status, console_url, gateway_url, starting_principal_arn, started_at)
		 VALUES ('s-target', 'iam-1', '111111111111', '["us-east-1"]', 'stopped', 'http://c', 'http://g', 'arn:aws:iam::111111111111:role/Admin', '2026-01-01T00:00:00Z')`,
		`INSERT INTO scenario_runs (session_id, scenario_id, check_results_json, all_passed, checked_at)
		 VALUES ('s-target', 'iam-1', '[]', 1, '2026-01-01T00:05:00Z')`,
		`INSERT INTO audit_events (session_id, account_id, region, service, action, principal_arn, allowed, timestamp)
		 VALUES ('s-target', '111111111111', 'us-east-1', 's3', 's3:GetObject', 'arn:aws:iam::111111111111:role/Admin', 1, '2026-01-01T00:01:00Z')`,
		`INSERT INTO audit_events (session_id, account_id, region, service, action, principal_arn, allowed, timestamp)
		 VALUES ('s-other', '111111111111', 'us-east-1', 's3', 's3:GetObject', 'arn:aws:iam::111111111111:role/Admin', 1, '2026-01-01T00:01:00Z')`,
		`INSERT INTO ec2_resources (session_id, account_id, region, kind, id, data_json, updated_at)
		 VALUES ('s-target', '111111111111', 'us-east-1', 'vpc', 'vpc-1', '{}', '2026-01-01T00:01:00Z')`,
		`INSERT INTO session_snapshots (id, session_id, name, created_at, schema_version, payload_gz)
		 VALUES ('snap-1', 's-target', 'cp1', '2026-01-01T00:02:00Z', 2, X'1f8b')`,
		`INSERT INTO cloudtrail_delivery_watermarks (session_id, trail_key, last_event_id, updated_at)
		 VALUES ('s-target', 'trail-1', 42, '2026-01-01T00:02:00Z')`,
		`INSERT INTO bridge_state (session_id, kind, key, data_json, updated_at)
		 VALUES ('s-target', 's3', 'k1', '{}', '2026-01-01T00:02:00Z')`,
	}
	for _, s := range stmts {
		if _, err := st.WriteDB().ExecContext(ctx, s); err != nil {
			t.Fatalf("seed %q: %v", s, err)
		}
	}

	if err := st.PurgeSessionData(ctx, "s-target"); err != nil {
		t.Fatalf("PurgeSessionData: %v", err)
	}

	// Verify all ephemeral rows for s-target are gone.
	for _, tbl := range sessionScopedEphemeralTables {
		var c int
		if err := st.ReadDB().QueryRowContext(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE session_id='s-target'`, tbl)).Scan(&c); err != nil {
			t.Fatalf("count %s: %v", tbl, err)
		}
		if c != 0 {
			t.Fatalf("expected 0 rows in %s for s-target after purge, got %d", tbl, c)
		}
	}

	// Verify s-other untouched.
	var otherAudit int
	if err := st.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE session_id='s-other'`).Scan(&otherAudit); err != nil {
		t.Fatalf("count s-other audit_events: %v", err)
	}
	if otherAudit != 1 {
		t.Fatalf("expected 1 audit event for s-other, got %d", otherAudit)
	}

	// Verify sessions metadata and scenario_runs progress are preserved!
	var sessCount, runCount int
	if err := st.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE id='s-target'`).Scan(&sessCount); err != nil {
		t.Fatalf("count sessions: %v", err)
	}
	if sessCount != 1 {
		t.Fatalf("expected sessions row preserved, got %d", sessCount)
	}
	if err := st.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM scenario_runs WHERE session_id='s-target'`).Scan(&runCount); err != nil {
		t.Fatalf("count scenario_runs: %v", err)
	}
	if runCount != 1 {
		t.Fatalf("expected scenario_runs row preserved, got %d", runCount)
	}
}

func TestM19CloseTruncatesWALFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wal_trunc.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	for i := 0; i < 50; i++ {
		if _, err := st.WriteDB().Exec(
			`INSERT INTO audit_events (session_id, account_id, region, service, action, principal_arn, allowed, timestamp)
			 VALUES ('s-wal', '111111111111', 'us-east-1', 's3', 's3:PutObject', 'arn:aws:iam::111111111111:role/Admin', 1, '2026-01-01T00:00:00Z')`,
		); err != nil {
			t.Fatalf("insert: %v", err)
		}
	}

	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	walPath := path + "-wal"
	info, err := os.Stat(walPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return // WAL removed cleanly on close
		}
		t.Fatalf("stat wal: %v", err)
	}
	if info.Size() != 0 {
		t.Fatalf("expected %s to be truncated to 0 bytes after Close(), got %d bytes", walPath, info.Size())
	}
}

func TestM19OpenSpecialPathsAndMemoryDetection(t *testing.T) {
	if !isMemoryPath(":memory:") {
		t.Fatal("expected :memory: to be detected as memory")
	}
	if !isMemoryPath("file:testdb?mode=memory&cache=shared") {
		t.Fatal("expected file URI mode=memory to be detected as memory")
	}
	if isMemoryPath("/tmp/mode=memory/arena.db") {
		t.Fatal("expected filesystem path containing mode=memory NOT to be detected as memory")
	}

	base := t.TempDir()
	for _, dir := range []string{"lab#1", "q?1", "run%201", "mode=memory"} {
		t.Run(dir, func(t *testing.T) {
			p := filepath.Join(base, dir, "aws_arena.db")
			st, err := Open(p)
			if err != nil {
				t.Fatalf("Open(%q): %v", p, err)
			}
			if st.ReadDB() == st.WriteDB() {
				t.Fatalf("expected distinct reader/writer pools for file path %q", p)
			}
			if err := st.Close(); err != nil {
				t.Fatalf("Close(%q): %v", p, err)
			}
			if _, err := os.Stat(p); err != nil {
				t.Fatalf("expected db file at %q: %v", p, err)
			}
		})
	}
}
