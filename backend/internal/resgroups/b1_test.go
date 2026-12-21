package resgroups

import (
	"context"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
)

func TestResGroupsB1IAMTagsMapConsistency(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	ist := iam.NewStore(d)
	agg := NewAggregator(d, nil)

	sid, acct := "sess-rg-b1", "111111111111"
	roleARN, _ := ist.CreateRole(ctx, sid, acct, "AppRole", iam.PolicyDoc{})
	_ = ist.TagPrincipal(ctx, sid, roleARN, map[string]string{"env": "prod"})

	// ListAll must see IAM's lowercase "tags" map.
	all, err := agg.ListAll(ctx, sid, acct)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range all {
		if r.ARN == roleARN && r.Tags["env"] == "prod" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected ListAll to read IAM lowercase tags map, got %+v", all)
	}

	// TagARN must write back into canonical lowercase "tags" map visible to iam.Store.
	if err := agg.TagARN(ctx, sid, acct, roleARN, map[string]string{"team": "platform"}); err != nil {
		t.Fatalf("TagARN failed: %v", err)
	}
	p, err := ist.GetPrincipal(ctx, sid, roleARN)
	if err != nil || p == nil || p.Tags["env"] != "prod" || p.Tags["team"] != "platform" {
		t.Fatalf("expected iam.Store to see both env=prod and team=platform, got %+v (err=%v)", p, err)
	}
}
