package arena

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

func TestSnapshotV7RoundTripB5Tables(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "snap-b5.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	if SnapshotSchemaVersion < 7 || len(snapshotControlPlaneTables) < 53 {
		t.Fatalf("unexpected SnapshotSchemaVersion=%d tables=%d", SnapshotSchemaVersion, len(snapshotControlPlaneTables))
	}
	sm := NewSessionManager(st, nil, nil, nil)
	now := time.Now().UTC().Format(time.RFC3339)
	sid := "s-b5snap"
	_, _ = st.WriteDB().ExecContext(ctx, `INSERT INTO sessions (id, account_id, regions_json, status, persistent, console_url, gateway_url, starting_principal_arn, started_at, paused_at) VALUES (?, '111111111111', '["us-east-1"]', 'paused', 1, 'http://localhost', 'http://localhost:4566', 'arn:aws:iam::111111111111:role/ArenaAdmin', ?, ?)`, sid, now, now)
	_, _ = st.WriteDB().ExecContext(ctx, `INSERT INTO cicd_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, '111111111111', 'us-east-1', 'cc_repo', 'r1', '{}', ?)`, sid, now)
	_, _ = st.WriteDB().ExecContext(ctx, `INSERT INTO dataplane_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, '111111111111', 'us-east-1', 'msk_cluster', 'c1', '{}', ?)`, sid, now)

	meta, err := sm.CreateSnapshot(ctx, sid, "v7", "b5")
	if err != nil {
		t.Fatalf("CreateSnapshot: %v", err)
	}
	_, _ = st.WriteDB().ExecContext(ctx, `DELETE FROM cicd_resources WHERE session_id=?`, sid)
	_, _ = st.WriteDB().ExecContext(ctx, `DELETE FROM dataplane_resources WHERE session_id=?`, sid)
	if _, err := sm.RestoreSnapshot(ctx, sid, meta.ID); err != nil {
		t.Fatalf("RestoreSnapshot: %v", err)
	}
	for _, tbl := range []string{"cicd_resources", "dataplane_resources"} {
		var cnt int
		_ = st.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM `+tbl+` WHERE session_id=?`, sid).Scan(&cnt)
		if cnt != 1 {
			t.Fatalf("expected %s=1 after restore, got %d", tbl, cnt)
		}
	}
}
