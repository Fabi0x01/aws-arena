package billing

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

func TestB3BillingIncludesRDSCacheRedshift(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "bill-b3.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	_, _ = st.WriteDB().ExecContext(ctx, `INSERT INTO rds_resources (session_id, account_id, region, kind, id, data_json, tags_json, updated_at) VALUES ('s1','111111111111','us-east-1','instance','db1','{"db_instance_status":"available"}','{}','2026-12-21T00:00:00Z')`)
	_, _ = st.WriteDB().ExecContext(ctx, `INSERT INTO elasticache_resources (session_id, account_id, region, kind, id, data_json, tags_json, updated_at) VALUES ('s1','111111111111','us-east-1','cluster','c1','{"num_cache_nodes":2}','{}','2026-12-21T00:00:00Z')`)
	_, _ = st.WriteDB().ExecContext(ctx, `INSERT INTO redshift_resources (session_id, account_id, region, kind, id, data_json, tags_json, updated_at) VALUES ('s1','111111111111','us-east-1','cluster','dw1','{"cluster_status":"available","number_of_nodes":2}','{}','2026-12-21T00:00:00Z')`)

	est := NewEstimator(st)
	items, _ := est.EstimateSession(ctx, "s1")
	svcs := map[string]bool{}
	for _, it := range items {
		svcs[it.Service] = true
	}
	for _, want := range []string{"RDS", "ElastiCache", "Redshift"} {
		if !svcs[want] {
			t.Fatalf("expected billing line item for %s, got %+v", want, items)
		}
	}
}
