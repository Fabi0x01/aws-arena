package arena

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

func TestSnapshotV6RoundTripCloudMap(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "snap-b4.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	if SnapshotSchemaVersion < 6 || len(snapshotControlPlaneTables) < 51 {
		t.Fatalf("unexpected SnapshotSchemaVersion=%d tables=%d", SnapshotSchemaVersion, len(snapshotControlPlaneTables))
	}
	sm := NewSessionManager(st, nil, nil, nil)
	now := time.Now().UTC().Format(time.RFC3339)
	sid := "s-b4snap"
	_, _ = st.WriteDB().ExecContext(ctx, `INSERT INTO sessions (id, account_id, regions_json, status, persistent, console_url, gateway_url, starting_principal_arn, started_at, paused_at) VALUES (?, '111111111111', '["us-east-1"]', 'paused', 1, 'http://localhost', 'http://localhost:4566', 'arn:aws:iam::111111111111:role/ArenaAdmin', ?, ?)`, sid, now, now)
	_, _ = st.WriteDB().ExecContext(ctx, `INSERT INTO cloudmap_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, '111111111111', 'us-east-1', 'namespace', 'ns-1', '{}', ?)`, sid, now)

	meta, err := sm.CreateSnapshot(ctx, sid, "v6", "cloudmap")
	if err != nil {
		t.Fatalf("CreateSnapshot: %v", err)
	}
	_, _ = st.WriteDB().ExecContext(ctx, `DELETE FROM cloudmap_resources WHERE session_id=?`, sid)
	if _, err := sm.RestoreSnapshot(ctx, sid, meta.ID); err != nil {
		t.Fatalf("RestoreSnapshot: %v", err)
	}
	var cnt int
	_ = st.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM cloudmap_resources WHERE session_id=?`, sid).Scan(&cnt)
	if cnt != 1 {
		t.Fatalf("expected cloudmap_resources=1 after restore, got %d", cnt)
	}
}
