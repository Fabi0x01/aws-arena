package cloudtrail

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestBeforeReadHookAndDenyMetadata(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "ct_m19.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()

	writer := gateway.NewAuditWriter(store, gateway.WithAuditFlushInterval(10*time.Second))
	defer func() { _ = writer.Close(context.Background()) }()

	svc := NewService(store)
	var hookCalls atomic.Int32
	svc.SetBeforeReadHook(func(ctx context.Context) error {
		hookCalls.Add(1)
		return writer.Flush(ctx)
	})

	// Enqueue an event without calling Flush manually.
	writer.Enqueue(context.Background(), gateway.AuditEvent{
		SessionID:     "s1",
		AccountID:     "111111111111",
		Region:        "us-east-1",
		Service:       "s3",
		Action:        "s3:GetObject",
		PrincipalARN:  "arn:aws:iam::111111111111:role/Reader",
		ResourceARNs:  []string{"arn:aws:s3:::secret-bucket/key.txt"},
		Allowed:       false,
		ErrorCode:     "AccessDenied",
		DenyReason:    "Explicit deny in identity policy",
		MatchedSource: "identity_policy",
		Timestamp:     time.Now().UTC(),
	})

	// CountAuditEvents must invoke before-read hook and see the newly enqueued event.
	if got := svc.CountAuditEvents(context.Background(), "s1", "111111111111"); got != 1 {
		t.Fatalf("expected CountAuditEvents=1 via before-read hook, got %d", got)
	}

	// Enqueue a second event and verify LookupEvents sees both immediately.
	writer.Enqueue(context.Background(), gateway.AuditEvent{
		SessionID:     "s1",
		AccountID:     "111111111111",
		Region:        "us-east-1",
		Service:       "kms",
		Action:        "kms:Decrypt",
		PrincipalARN:  "arn:aws:iam::111111111111:role/Reader",
		ResourceARNs:  []string{"arn:aws:kms:us-east-1:111111111111:key/k1"},
		Allowed:       false,
		ErrorCode:     "AccessDeniedException",
		DenyReason:    "Blocked by SCP",
		MatchedSource: "scp",
		Timestamp:     time.Now().UTC(),
	})

	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader([]byte(`{}`)))
	rr := httptest.NewRecorder()
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}
	if !svc.HandleAWS(rr, req, &gateway.ParsedRequest{Service: "cloudtrail", Operation: "LookupEvents"}, caller) {
		t.Fatal("expected LookupEvents handled")
	}
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var resp struct {
		Events []struct {
			EventName string `json:"EventName"`
		} `json:"Events"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal LookupEvents: %v", err)
	}
	if len(resp.Events) != 2 {
		t.Fatalf("expected 2 events from LookupEvents, got %d: %+v", len(resp.Events), resp.Events)
	}
	if hookCalls.Load() < 2 {
		t.Fatalf("expected before-read hook called at least twice, got %d", hookCalls.Load())
	}

	// Verify DenyReason and MatchedSource round-trip in AuditEventRecord.
	recs, _, err := svc.QueryAuditEventsFilteredWithCursor(context.Background(), "s1", "111111111111", AuditQueryFilter{Limit: 10})
	if err != nil {
		t.Fatalf("QueryAuditEventsFilteredWithCursor: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("expected 2 records, got %d", len(recs))
	}
	if recs[0].DenyReason != "Blocked by SCP" || recs[0].MatchedSource != "scp" {
		t.Fatalf("unexpected deny metadata on newest record: %+v", recs[0])
	}
	if recs[1].DenyReason != "Explicit deny in identity policy" || recs[1].MatchedSource != "identity_policy" {
		t.Fatalf("unexpected deny metadata on older record: %+v", recs[1])
	}
}

func TestDeliveryManagerBeforeReadHook(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "ct_dm_m19.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()

	var calls atomic.Int32
	dm := NewDeliveryManager(DeliveryConfig{
		Store:          store,
		Gateway:        &gateway.Gateway{},
		CallerProvider: func(string) *sts.CallerIdentity { return nil },
	})
	dm.SetBeforeReadHook(func(context.Context) error {
		calls.Add(1)
		return nil
	})
	if err := dm.FlushNow(context.Background(), "s1"); err != nil {
		t.Fatalf("FlushNow: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected DeliveryManager before-read hook invoked once, got %d", calls.Load())
	}
}
