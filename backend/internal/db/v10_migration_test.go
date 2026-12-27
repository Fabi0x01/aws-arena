package db

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestMigrateV9ToV10OptionOrders(t *testing.T) {
	p := filepath.Join(t.TempDir(), "v9.db")
	raw, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`
		CREATE TABLE exam_attempts (
			id TEXT PRIMARY KEY,
			track TEXT NOT NULL,
			variant INTEGER NOT NULL DEFAULT 0,
			mode TEXT NOT NULL,
			time_limit_minutes INTEGER NOT NULL,
			question_ids_json TEXT NOT NULL,
			answers_json TEXT NOT NULL,
			status TEXT NOT NULL,
			score_percent REAL NOT NULL DEFAULT 0,
			correct_count INTEGER NOT NULL DEFAULT 0,
			total_count INTEGER NOT NULL DEFAULT 0,
			passed INTEGER NOT NULL DEFAULT 0,
			domain_scores_json TEXT NOT NULL DEFAULT '{}',
			started_at TEXT NOT NULL,
			submitted_at TEXT NOT NULL DEFAULT ''
		);
		INSERT INTO exam_attempts (id, track, variant, mode, time_limit_minutes, question_ids_json, answers_json, status, started_at)
		VALUES ('ex-legacy', 'SAA-C03', 1, 'timed', 15, '["eq-saa-01"]', '{}', 'in_progress', '2026-12-27T00:00:00Z');
		PRAGMA user_version = 9;
	`); err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()

	st, err := Open(p)
	if err != nil {
		t.Fatalf("Open v9->v10 failed: %v", err)
	}
	defer st.Close()

	var ver int
	if err := st.ReadDB().QueryRow(`PRAGMA user_version;`).Scan(&ver); err != nil {
		t.Fatal(err)
	}
	if ver != CurrentSchemaVersion || CurrentSchemaVersion != 10 {
		t.Fatalf("expected user_version=10 (CurrentSchemaVersion=%d), got %d", CurrentSchemaVersion, ver)
	}
	var orders string
	if err := st.ReadDB().QueryRow(`SELECT option_orders_json FROM exam_attempts WHERE id='ex-legacy'`).Scan(&orders); err != nil {
		t.Fatalf("read migrated option_orders_json: %v", err)
	}
	if orders != "{}" {
		t.Fatalf("expected default '{}', got %q", orders)
	}
}
