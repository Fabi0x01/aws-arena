package securityhub

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

func TestB3RDSControlsEvaluateLiveFindings(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "sh-b3.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	_, err = st.WriteDB().ExecContext(ctx, `
		INSERT INTO rds_resources (session_id, account_id, region, kind, id, data_json, tags_json, updated_at)
		VALUES ('s1','111111111111','us-east-1','instance','db-bad','{"publicly_accessible":true,"storage_encrypted":false,"backup_retention_period":1}','{}','2026-12-21T00:00:00Z')
	`)
	if err != nil {
		t.Fatalf("insert rds_resources: %v", err)
	}
	findings := evaluateLiveControls(ctx, st, nil, nil, "s1", "111111111111", "us-east-1", nil)
	seen := map[string]string{}
	for _, f := range findings {
		seen[f.GeneratorId] = f.Compliance.Status
	}
	for _, ctrl := range []string{"RDS.2", "RDS.3", "RDS.11"} {
		if seen[ctrl] != "FAILED" {
			t.Fatalf("expected %s=FAILED, got %q (all=%v)", ctrl, seen[ctrl], seen)
		}
	}
}
