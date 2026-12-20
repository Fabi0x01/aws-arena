package lambda

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

func TestLambdaEventSourceRegionIsolation(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "lambda-mr.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	st := NewStore(d)
	ctx := context.Background()
	sid := "s-lam-mr"
	acct := "111111111111"

	east := EventSourceMapping{
		UUID: "esm-east", AccountID: acct, Region: "us-east-1",
		FunctionName: "fn-east", State: "Enabled",
	}
	west := EventSourceMapping{
		UUID: "esm-west", AccountID: acct, Region: "eu-west-1",
		FunctionName: "fn-west", State: "Enabled",
	}
	if err := st.PutEventSource(ctx, sid, acct, east); err != nil {
		t.Fatalf("PutEventSource east: %v", err)
	}
	if err := st.PutEventSource(ctx, sid, acct, west); err != nil {
		t.Fatalf("PutEventSource west: %v", err)
	}

	// List scoped by region.
	eastList, err := st.ListEventSources(ctx, sid, acct, "us-east-1")
	if err != nil || len(eastList) != 1 || eastList[0].UUID != "esm-east" {
		t.Fatalf("expected only esm-east, got %+v err=%v", eastList, err)
	}
	allList, err := st.ListEventSources(ctx, sid, acct, "")
	if err != nil || len(allList) != 2 {
		t.Fatalf("expected both ESMs when region empty, got %+v err=%v", allList, err)
	}

	// Get and Delete scoped by region.
	if got, err := st.GetEventSource(ctx, sid, acct, "eu-west-1", "esm-east"); err != nil || got != nil {
		t.Fatalf("expected cross-region GetEventSource nil, got %+v err=%v", got, err)
	}
	if err := st.DeleteEventSource(ctx, sid, acct, "eu-west-1", "esm-east"); err != nil {
		t.Fatalf("DeleteEventSource cross-region: %v", err)
	}
	if got, err := st.GetEventSource(ctx, sid, acct, "us-east-1", "esm-east"); err != nil || got == nil {
		t.Fatalf("expected esm-east intact after cross-region delete, got %+v err=%v", got, err)
	}

	// PutEventSource must reject cross-account or cross-region overwrite of existing UUID.
	if err := st.PutEventSource(ctx, sid, "222222222222", EventSourceMapping{
		UUID: "esm-east", AccountID: "222222222222", Region: "us-east-1",
		FunctionName: "fn-evil", State: "Enabled",
	}); err == nil {
		t.Fatalf("expected cross-account PutEventSource overwrite denied")
	}
	if err := st.PutEventSource(ctx, sid, acct, EventSourceMapping{
		UUID: "esm-east", AccountID: acct, Region: "eu-west-1",
		FunctionName: "fn-evil", State: "Enabled",
	}); err == nil {
		t.Fatalf("expected cross-region PutEventSource overwrite denied")
	}
}
