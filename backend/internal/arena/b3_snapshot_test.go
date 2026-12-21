package arena

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

func TestSnapshotV4RestoresOntoV5AndV5RoundTrip(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "snap-b3.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	if SnapshotSchemaVersion < 5 || len(snapshotControlPlaneTables) < 50 {
		t.Fatalf("unexpected SnapshotSchemaVersion=%d tables=%d", SnapshotSchemaVersion, len(snapshotControlPlaneTables))
	}

	sm := NewSessionManager(st, nil, nil, nil)
	now := time.Now().UTC().Format(time.RFC3339)
	sid := "s-b3snap"
	if _, err := st.WriteDB().ExecContext(ctx, `
		INSERT INTO sessions (id, account_id, regions_json, status, persistent, console_url, gateway_url, starting_principal_arn, started_at, paused_at)
		VALUES (?, '111111111111', '["us-east-1"]', 'paused', 1, 'http://localhost', 'http://localhost:4566', 'arn:aws:iam::111111111111:role/ArenaAdmin', ?, ?)
	`, sid, now, now); err != nil {
		t.Fatalf("insert session: %v", err)
	}

	for _, tbl := range []string{"rds_resources", "elasticache_resources", "redshift_resources"} {
		if _, err := st.WriteDB().ExecContext(ctx, `INSERT INTO `+tbl+` (session_id, account_id, region, kind, id, data_json, tags_json, updated_at) VALUES (?, '111111111111', 'us-east-1', 'instance', 'r1', '{}', '{}', ?)`, sid, now); err != nil {
			t.Fatalf("insert %s: %v", tbl, err)
		}
	}

	meta, err := sm.CreateSnapshot(ctx, sid, "v5-base", "with b3 rows")
	if err != nil {
		t.Fatalf("CreateSnapshot: %v", err)
	}

	v4Bundle := snapshotBundle{SchemaVersion: 4, Scope: SnapshotScope, CreatedAt: now, Tables: map[string]snapshotTableData{}}
	rawV4, _ := json.Marshal(v4Bundle)
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write(rawV4)
	_ = zw.Close()
	if _, err := st.WriteDB().ExecContext(ctx, `
		INSERT INTO session_snapshots (id, session_id, name, description, created_at, schema_version, payload_gz, resource_counts_json, size_bytes)
		VALUES ('snap-v4', ?, 'v4-old', '', ?, 4, ?, '{}', ?)
	`, sid, now, gz.Bytes(), gz.Len()); err != nil {
		t.Fatalf("insert v4 snapshot: %v", err)
	}
	if _, err := sm.RestoreSnapshot(ctx, sid, "snap-v4"); err != nil {
		t.Fatalf("RestoreSnapshot v4 onto v5: %v", err)
	}
	for _, tbl := range []string{"rds_resources", "elasticache_resources", "redshift_resources"} {
		var cnt int
		if err := st.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM `+tbl+` WHERE session_id=?`, sid).Scan(&cnt); err != nil || cnt != 0 {
			t.Fatalf("expected v4 restore to clear %s, got cnt=%d err=%v", tbl, cnt, err)
		}
	}
	if _, err := sm.RestoreSnapshot(ctx, sid, meta.ID); err != nil {
		t.Fatalf("RestoreSnapshot v5: %v", err)
	}
	for _, tbl := range []string{"rds_resources", "elasticache_resources", "redshift_resources"} {
		var cnt int
		if err := st.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM `+tbl+` WHERE session_id=?`, sid).Scan(&cnt); err != nil || cnt != 1 {
			t.Fatalf("expected %s=1 after v5 restore, got cnt=%d err=%v", tbl, cnt, err)
		}
	}
}
