package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestMigrateV8ToV9AddsExamAttemptVariantColumn(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "v8_to_v9.db")
	raw, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	_, err = raw.Exec(`
		CREATE TABLE exam_attempts (
			id TEXT PRIMARY KEY,
			track TEXT NOT NULL,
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
		INSERT INTO exam_attempts (id, track, mode, time_limit_minutes, question_ids_json, answers_json, status, started_at)
		VALUES ('ex-legacy', 'SAA-C03', 'timed', 15, '[]', '{}', 'submitted', '2026-12-20T00:00:00Z');
		PRAGMA user_version = 8;
	`)
	if err != nil {
		_ = raw.Close()
		t.Fatalf("seed v8 db: %v", err)
	}
	_ = raw.Close()

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open v8->v9: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	var ver int
	if err := st.ReadDB().QueryRowContext(ctx, `PRAGMA user_version;`).Scan(&ver); err != nil {
		t.Fatalf("read user_version: %v", err)
	}
	if ver != CurrentSchemaVersion || CurrentSchemaVersion != 9 {
		t.Fatalf("expected user_version=9 (CurrentSchemaVersion=%d), got %d", CurrentSchemaVersion, ver)
	}

	var variant int
	if err := st.ReadDB().QueryRowContext(ctx, `SELECT variant FROM exam_attempts WHERE id='ex-legacy'`).Scan(&variant); err != nil {
		t.Fatalf("select variant from legacy row: %v", err)
	}
	if variant != 0 {
		t.Fatalf("expected default variant=0 for pre-existing row, got %d", variant)
	}
}
