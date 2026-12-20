package gateway

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestAuditWriterBatchedFlushAndReadDB(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "audit.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()

	w := NewAuditWriter(store,
		WithAuditBufferSize(256),
		WithAuditBatchSize(16),
		WithAuditFlushInterval(10*time.Second), // rely on explicit Flush
	)
	defer func() { _ = w.Close(context.Background()) }()

	const total = 40
	for i := 0; i < total; i++ {
		w.Enqueue(context.Background(), AuditEvent{
			SessionID:     "sess-batch",
			AccountID:     "111111111111",
			Region:        "us-east-1",
			Service:       "s3",
			Action:        "s3:GetObject",
			PrincipalARN:  "arn:aws:iam::111111111111:role/Dev",
			SourceIP:      "10.0.0.1",
			ResourceARNs:  []string{fmt.Sprintf("arn:aws:s3:::b/obj-%d", i), "*", fmt.Sprintf("arn:aws:s3:::b/obj-%d", i)},
			Allowed:       i%2 == 0,
			ErrorCode:     map[bool]string{true: "", false: "AccessDenied"}[i%2 == 0],
			DenyReason:    map[bool]string{true: "", false: "implicit deny"}[i%2 == 0],
			MatchedSource: map[bool]string{true: "", false: "implicit_deny"}[i%2 == 0],
		})
	}

	if err := w.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	var count int
	if err := store.ReadDB().QueryRow(`SELECT COUNT(*) FROM audit_events WHERE session_id = ?`, "sess-batch").Scan(&count); err != nil {
		t.Fatalf("query count: %v", err)
	}
	if count != total {
		t.Fatalf("expected %d rows in ReadDB after Flush, got %d", total, count)
	}

	var denyReason, matchedSource, arns string
	if err := store.ReadDB().QueryRow(
		`SELECT deny_reason, matched_source, resource_arns FROM audit_events WHERE session_id = ? AND allowed = 0 LIMIT 1`,
		"sess-batch",
	).Scan(&denyReason, &matchedSource, &arns); err != nil {
		t.Fatalf("query denied row: %v", err)
	}
	if denyReason != "implicit deny" || matchedSource != "implicit_deny" {
		t.Fatalf("unexpected deny metadata: reason=%q source=%q", denyReason, matchedSource)
	}
	if strings.Contains(arns, "*") {
		t.Fatalf("expected wildcard ARN stripped, got %s", arns)
	}
	if w.Dropped() != 0 {
		t.Fatalf("expected 0 dropped events, got %d", w.Dropped())
	}
}

func TestAuditWriterInternalCallSkipped(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "audit_internal.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()

	w := NewAuditWriter(store)
	defer func() { _ = w.Close(context.Background()) }()

	var mu sync.Mutex
	var got []AuditEvent
	w.SetOnAudit(func(ev AuditEvent) {
		mu.Lock()
		got = append(got, ev)
		mu.Unlock()
	})

	internalCtx := WithInternalCall(context.Background())
	w.Enqueue(internalCtx, AuditEvent{
		SessionID: "sess-int",
		AccountID: "111111111111",
		Service:   "s3",
		Action:    "s3:PutObject",
		Allowed:   true,
	})
	w.Enqueue(context.Background(), AuditEvent{
		SessionID: "sess-int",
		AccountID: "111111111111",
		Service:   "s3",
		Action:    "s3:GetObject",
		Allowed:   true,
	})

	if err := w.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0].Action != "s3:GetObject" {
		t.Fatalf("expected only non-internal event in OnAudit, got %+v", got)
	}
	var count int
	if err := store.ReadDB().QueryRow(`SELECT COUNT(*) FROM audit_events WHERE session_id = ?`, "sess-int").Scan(&count); err != nil {
		t.Fatalf("query count: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected 1 persisted row, got %d", count)
	}
}

func TestAuditWriterOverflowDropsWithoutBlocking(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "audit_drop.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()

	// Use a tiny buffer and large batch interval to force buffer saturation under burst.
	w := NewAuditWriter(store,
		WithAuditBufferSize(1),
		WithAuditBatchSize(1024),
		WithAuditFlushInterval(10*time.Second),
	)
	defer func() { _ = w.Close(context.Background()) }()

	// Lock the SQLite writer connection briefly so the worker cannot drain into DB.
	tx, err := store.WriteDB().Begin()
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	_, _ = tx.Exec(`INSERT INTO audit_events (session_id, account_id, region, service, action, principal_arn, allowed, timestamp) VALUES ('lock','111111111111','us-east-1','s3','s3:ListBuckets','arn:aws:iam::111111111111:root',1,'2026-01-01T00:00:00Z')`)

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			w.Enqueue(context.Background(), AuditEvent{
				SessionID: "sess-drop",
				AccountID: "111111111111",
				Region:    "us-east-1",
				Service:   "s3",
				Action:    "s3:GetObject",
				Allowed:   true,
			})
		}
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		_ = tx.Rollback()
		t.Fatal("Enqueue blocked under buffer overflow")
	}

	_ = tx.Rollback()
	if w.Dropped() == 0 {
		t.Log("warning: worker drained fast enough not to drop; verifying non-blocking succeeded")
	}
}

func TestAuditWriterOverflowDeterministicDropOnClosed(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "audit_closed_drop.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()

	w := NewAuditWriter(store,
		WithAuditBufferSize(8),
		WithAuditFlushInterval(10*time.Second),
	)
	w.Enqueue(context.Background(), AuditEvent{
		SessionID: "sess-close",
		AccountID: "111111111111",
		Region:    "us-east-1",
		Service:   "s3",
		Action:    "s3:PutObject",
		Allowed:   true,
	})

	if err := w.Close(context.Background()); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	// Close must be idempotent.
	if err := w.Close(context.Background()); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	// Flush after Close is a safe no-op returning nil.
	if err := w.Flush(context.Background()); err != nil {
		t.Fatalf("Flush after Close: %v", err)
	}

	var count int
	if err := store.ReadDB().QueryRow(`SELECT COUNT(*) FROM audit_events WHERE session_id = ?`, "sess-close").Scan(&count); err != nil {
		t.Fatalf("query count: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected buffered event flushed on Close, got %d", count)
	}

	// Enqueue after Close increments Dropped without blocking or panicking.
	w.Enqueue(context.Background(), AuditEvent{
		SessionID: "sess-close",
		AccountID: "111111111111",
		Region:    "us-east-1",
		Service:   "s3",
		Action:    "s3:DeleteObject",
		Allowed:   true,
	})
	if w.Dropped() != 1 {
		t.Fatalf("expected Dropped() == 1 after Enqueue on closed writer, got %d", w.Dropped())
	}
}

type noopHandler struct{}

func (noopHandler) HandleAWS(w http.ResponseWriter, r *http.Request, p *ParsedRequest, caller *sts.CallerIdentity) bool {
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{}`))
	return true
}

func TestGatewayOnAuditAndDenyMetadataAndPassRoleEncoding(t *testing.T) {
	gw, store, sess, caller, iamStore, eval := setupTestGateway(t)
	gw.RegisterService("firehose", noopHandler{})
	gw.RegisterService("secretsmanager", noopHandler{})

	// Allow firehose:CreateDeliveryStream (not iam:PassRole) and secretsmanager:GetSecretValue denied.
	_ = iamStore.PutInlinePolicy(context.Background(), sess.ID, caller.PrincipalARN, "AllowFirehoseNoPass", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:   "Allow",
			Action:   iam.StringOrSlice{"firehose:CreateDeliveryStream"},
			Resource: iam.StringOrSlice{"*"},
		}},
	})
	eval.Invalidate(sess.ID)

	w := NewAuditWriter(store, WithAuditFlushInterval(10*time.Second))
	defer func() { _ = w.Close(context.Background()) }()
	gw.SetAuditWriter(w)

	var mu sync.Mutex
	var seen []AuditEvent
	w.SetOnAudit(func(ev AuditEvent) {
		mu.Lock()
		seen = append(seen, ev)
		mu.Unlock()
	})

	// 1. Allowed sts:GetCallerIdentity (skipped IAM).
	reqSTS := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("Action=GetCallerIdentity&Version=2011-06-15"))
	reqSTS.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	SignRequestV4(reqSTS, []byte("Action=GetCallerIdentity&Version=2011-06-15"), caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "sts", time.Now().UTC())
	recSTS := httptest.NewRecorder()
	gw.ServeHTTP(recSTS, reqSTS)
	if recSTS.Code != http.StatusOK {
		t.Fatalf("sts:GetCallerIdentity expected 200, got %d: %s", recSTS.Code, recSTS.Body.String())
	}

	// 2. Undeclared region deny.
	reqReg := httptest.NewRequest(http.MethodGet, "/my-bucket", nil)
	SignRequestV4(reqReg, nil, caller.AccessKeyID, caller.SecretAccessKey, "eu-west-1", "s3", time.Now().UTC())
	recReg := httptest.NewRecorder()
	gw.ServeHTTP(recReg, reqReg)
	if recReg.Code != http.StatusBadRequest {
		t.Fatalf("undeclared region expected 400, got %d", recReg.Code)
	}

	// 3. Early IAM deny.
	secBody := []byte(`{"SecretId":"db/pass"}`)
	reqIAM := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(secBody))
	reqIAM.Header.Set("Content-Type", "application/x-amz-json-1.1")
	reqIAM.Header.Set("X-Amz-Target", "secretsmanager.GetSecretValue")
	SignRequestV4(reqIAM, secBody, caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "secretsmanager", time.Now().UTC())
	recIAM := httptest.NewRecorder()
	gw.ServeHTTP(recIAM, reqIAM)
	if recIAM.Code != http.StatusForbidden {
		t.Fatalf("IAM deny expected 403, got %d: %s", recIAM.Code, recIAM.Body.String())
	}

	// 4. iam:PassRole deny with encoded authorization failure message.
	roleARN := "arn:aws:iam::111111111111:role/FirehoseExec"
	fhBody := []byte(fmt.Sprintf(`{"DeliveryStreamName":"s1","S3DestinationConfiguration":{"RoleARN":%q,"BucketARN":"arn:aws:s3:::logs"}}`, roleARN))
	reqPass := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(fhBody))
	reqPass.Header.Set("Content-Type", "application/x-amz-json-1.1")
	reqPass.Header.Set("X-Amz-Target", "Firehose_20150804.CreateDeliveryStream")
	SignRequestV4(reqPass, fhBody, caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "firehose", time.Now().UTC())
	recPass := httptest.NewRecorder()
	gw.ServeHTTP(recPass, reqPass)
	if recPass.Code != http.StatusForbidden {
		t.Fatalf("iam:PassRole deny expected 403, got %d: %s", recPass.Code, recPass.Body.String())
	}
	var errResp struct {
		Type    string `json:"__type"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(recPass.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("unmarshal passrole error: %v (%s)", err, recPass.Body.String())
	}
	const marker = "Encoded authorization failure message: "
	idx := strings.Index(errResp.Message, marker)
	if idx < 0 {
		t.Fatalf("expected %q in iam:PassRole error message, got: %s", marker, errResp.Message)
	}
	encoded := strings.TrimSpace(errResp.Message[idx+len(marker):])
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("base64 decode failure payload: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(decoded, &payload); err != nil {
		t.Fatalf("json decode failure payload: %v (%s)", err, string(decoded))
	}
	if payload["action"] != "iam:PassRole" || payload["resource"] != roleARN || payload["allowed"] != false {
		t.Fatalf("unexpected encoded failure payload: %+v", payload)
	}
	if payload["reason"] == "" || payload["source"] == "" {
		t.Fatalf("expected reason and source in encoded payload: %+v", payload)
	}

	// OnAudit must have fired immediately BEFORE Flush().
	mu.Lock()
	gotSeen := append([]AuditEvent(nil), seen...)
	mu.Unlock()
	if len(gotSeen) != 4 {
		t.Fatalf("expected 4 OnAudit events before Flush, got %d: %+v", len(gotSeen), gotSeen)
	}
	if !gotSeen[0].Allowed || gotSeen[0].Action != "sts:GetCallerIdentity" {
		t.Fatalf("unexpected event[0]: %+v", gotSeen[0])
	}
	if gotSeen[1].Allowed || gotSeen[1].ErrorCode != "InvalidRegion" || gotSeen[1].MatchedSource != "session_policy" || gotSeen[1].DenyReason == "" {
		t.Fatalf("unexpected event[1]: %+v", gotSeen[1])
	}
	if gotSeen[2].Allowed || gotSeen[2].Action != "secretsmanager:GetSecretValue" || gotSeen[2].DenyReason == "" || gotSeen[2].MatchedSource == "" {
		t.Fatalf("unexpected event[2]: %+v", gotSeen[2])
	}
	if gotSeen[3].Allowed || gotSeen[3].Action != "iam:PassRole" || gotSeen[3].DenyReason == "" || gotSeen[3].MatchedSource == "" {
		t.Fatalf("unexpected event[3]: %+v", gotSeen[3])
	}

	if err := w.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	var passReason, passSource string
	if err := store.ReadDB().QueryRow(
		`SELECT deny_reason, matched_source FROM audit_events WHERE session_id = ? AND action = 'iam:PassRole'`,
		sess.ID,
	).Scan(&passReason, &passSource); err != nil {
		t.Fatalf("query passrole row: %v", err)
	}
	if passReason == "" || passSource == "" {
		t.Fatalf("expected persisted passrole deny metadata, got reason=%q source=%q", passReason, passSource)
	}
}
