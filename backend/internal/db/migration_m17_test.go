package db

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestMigrateLegacySchemaPreservesDataAndIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open legacy sqlite: %v", err)
	}
	// Create legacy tables matching pre-M17 schema.
	_, err = raw.Exec(`
		CREATE TABLE eks_resources (
			session_id TEXT NOT NULL,
			account_id TEXT NOT NULL,
			region TEXT NOT NULL,
			kind TEXT NOT NULL,
			id TEXT NOT NULL,
			data_json TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			PRIMARY KEY (session_id, kind, id)
		);
		INSERT INTO eks_resources (session_id, account_id, region, kind, id, data_json, updated_at)
		VALUES ('s-1', '111111111111', 'us-east-1', 'cluster', 'prod', '{"name":"prod"}', '2026-01-01T00:00:00Z');

		CREATE TABLE lambda_event_sources (
			session_id TEXT NOT NULL,
			account_id TEXT NOT NULL,
			uuid TEXT NOT NULL,
			data_json TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			PRIMARY KEY (session_id, uuid)
		);
		INSERT INTO lambda_event_sources (session_id, account_id, uuid, data_json, updated_at)
		VALUES ('s-1', '111111111111', 'esm-legacy', '{"UUID":"esm-legacy"}', '2026-01-01T00:00:00Z');
	`)
	if err != nil {
		t.Fatalf("seed legacy schema: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close legacy db: %v", err)
	}

	// Open with db.Open -> must migrate cleanly preserving rows.
	st, err := Open(path)
	if err != nil {
		t.Fatalf("db.Open (first): %v", err)
	}

	// Existing EKS row preserved.
	var data string
	if err := st.DB().QueryRow(`SELECT data_json FROM eks_resources WHERE session_id='s-1' AND account_id='111111111111' AND region='us-east-1' AND kind='cluster' AND id='prod'`).Scan(&data); err != nil {
		t.Fatalf("legacy eks row missing after migration: %v", err)
	}
	if data != `{"name":"prod"}` {
		t.Fatalf("unexpected eks row data: %s", data)
	}

	// New PK must allow same cluster name in 2 regions and 2 accounts.
	inserts := []struct {
		acct, reg string
	}{
		{"111111111111", "eu-west-1"},
		{"222222222222", "us-east-1"},
		{"222222222222", "eu-west-1"},
	}
	for _, in := range inserts {
		if _, err := st.DB().Exec(`
			INSERT INTO eks_resources (session_id, account_id, region, kind, id, data_json, updated_at)
			VALUES ('s-1', ?, ?, 'cluster', 'prod', '{"name":"prod"}', '2026-01-02T00:00:00Z')
		`, in.acct, in.reg); err != nil {
			t.Fatalf("expected insert for acct=%s reg=%s to succeed with new PK, got: %v", in.acct, in.reg, err)
		}
	}

	// lambda_event_sources.region must exist and default to 'us-east-1'.
	var region string
	if err := st.DB().QueryRow(`SELECT region FROM lambda_event_sources WHERE session_id='s-1' AND uuid='esm-legacy'`).Scan(&region); err != nil {
		t.Fatalf("select lambda_event_sources.region: %v", err)
	}
	if region != "us-east-1" {
		t.Fatalf("expected default region 'us-east-1', got %q", region)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("close migrated db: %v", err)
	}

	// Re-opening must be idempotent and preserve all 4 eks_resources rows.
	st2, err := Open(path)
	if err != nil {
		t.Fatalf("db.Open (second): %v", err)
	}
	defer st2.Close()

	var count int
	if err := st2.DB().QueryRow(`SELECT COUNT(*) FROM eks_resources WHERE session_id='s-1' AND kind='cluster' AND id='prod'`).Scan(&count); err != nil {
		t.Fatalf("count eks_resources: %v", err)
	}
	if count != 4 {
		t.Fatalf("expected 4 eks rows preserved after reopen, got %d", count)
	}
}
