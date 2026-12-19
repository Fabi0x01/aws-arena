package db

import (
	"path/filepath"
	"testing"
)

func TestDBOpenWALAndMigrations(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "aws_arena.db")
	store, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open() unexpected error: %v", err)
	}
	defer store.Close()

	var mode string
	if err := store.DB().QueryRow("PRAGMA journal_mode;").Scan(&mode); err != nil {
		t.Fatalf("query journal_mode: %v", err)
	}
	if mode != "wal" {
		t.Fatalf("expected journal_mode=wal, got %q", mode)
	}

	required := []string{
		"sessions",
		"iam_principals",
		"iam_policies",
		"resource_policies",
		"sts_sessions",
		"ec2_resources",
		"audit_events",
		"scenario_runs",
		"org_entities",
		"org_policies",
		"org_policy_attachments",
		"ct_state",
		"lambda_functions",
		"lambda_event_sources",
		"elbv2_resources",
	}
	for _, tbl := range required {
		var name string
		err := store.DB().QueryRow(
			"SELECT name FROM sqlite_master WHERE type='table' AND name=?;", tbl,
		).Scan(&name)
		if err != nil || name != tbl {
			t.Errorf("expected table %q to exist, err=%v", tbl, err)
		}
	}

	if err := store.Close(); err != nil {
		t.Fatalf("Close(): %v", err)
	}

	// Re-open must be idempotent.
	store2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("re-Open() unexpected error: %v", err)
	}
	defer store2.Close()
}
