package bff

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/events"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/registry"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type sseFrame struct {
	Event string
	Data  string
}

func readSSEFrame(t *testing.T, br *bufio.Reader) sseFrame {
	t.Helper()
	var f sseFrame
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("readSSEFrame error: %v", err)
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if f.Event != "" || f.Data != "" {
				return f
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "event: ") {
			f.Event = strings.TrimPrefix(line, "event: ")
		} else if strings.HasPrefix(line, "data: ") {
			f.Data = strings.TrimPrefix(line, "data: ")
		}
	}
}

func newTestSSEHandler(t *testing.T, broker *events.Broker) (*Handler, *arena.Session, *sts.Service) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "bff-sse.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	fake := dockerctl.NewFakeClient()
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("CA")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AK\naws_secret_access_key = SK\n")
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(d, fake, emu, nil)
	reg, err := registry.Load(filepath.Join("..", "..", "..", "registry", "capabilities.yaml"))
	if err != nil {
		t.Fatalf("registry.Load: %v", err)
	}
	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	stsSvc := sts.NewService(d, iamStore, eval)
	sess, err := sm.StartSession(context.Background(), arena.StartSessionRequest{AccountID: "111111111111", Regions: []string{"us-east-1"}})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	caller, err := stsSvc.SeedPrincipal(context.Background(), sess.ID, "111111111111", sess.StartingPrincipalARN, false)
	if err != nil {
		t.Fatalf("SeedPrincipal: %v", err)
	}
	h := New(Deps{
		Sessions: sm,
		Registry: reg,
		IAMStore: iamStore,
		STS:      stsSvc,
		Events:   broker,
		DefaultCaller: func(string) *sts.CallerIdentity {
			return caller
		},
	})
	return h, sess, stsSvc
}

func TestEventsSSEStreamLifecycle(t *testing.T) {
	broker := events.NewBroker()
	h, sess, _ := newTestSSEHandler(t, broker)

	srv := httptest.NewServer(h)
	defer srv.Close()

	// Stale session host must return 410.
	staleReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/console/events", nil)
	staleReq.Host = "stale-sid.console.localhost:8080"
	staleResp, err := http.DefaultClient.Do(staleReq)
	if err != nil {
		t.Fatalf("stale request failed: %v", err)
	}
	_ = staleResp.Body.Close()
	if staleResp.StatusCode != http.StatusGone {
		t.Fatalf("expected 410 for stale session host, got %d", staleResp.StatusCode)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/console/events", nil)
	req.Host = sess.ID + ".console.localhost:8080"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("SSE connect failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("unexpected Content-Type: %q", ct)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("unexpected Cache-Control: %q", cc)
	}

	br := bufio.NewReader(resp.Body)

	// 1. Immediate connected event.
	conn := readSSEFrame(t, br)
	if conn.Event != "connected" {
		t.Fatalf("first event=%q, want connected", conn.Event)
	}
	var connData map[string]string
	if err := json.Unmarshal([]byte(conn.Data), &connData); err != nil {
		t.Fatalf("unmarshal connected: %v", err)
	}
	if connData["session_id"] != sess.ID || connData["account_id"] != "111111111111" {
		t.Fatalf("unexpected connected payload: %+v", connData)
	}

	// 2. Audit frame including deny_reason.
	broker.PublishAudit(events.AuditEvent{
		SessionID:    sess.ID,
		AccountID:    "111111111111",
		Region:       "us-east-1",
		Service:      "iam",
		Action:       "iam:PassRole",
		PrincipalARN: sess.StartingPrincipalARN,
		Allowed:      false,
		ErrorCode:    "AccessDenied",
		DenyReason:   "missing iam:PassRole",
	})
	aud := readSSEFrame(t, br)
	if aud.Event != events.KindAudit {
		t.Fatalf("expected audit event, got %q", aud.Event)
	}
	var audData events.AuditEvent
	if err := json.Unmarshal([]byte(aud.Data), &audData); err != nil {
		t.Fatalf("unmarshal audit: %v", err)
	}
	if audData.DenyReason != "missing iam:PassRole" || audData.Allowed {
		t.Fatalf("unexpected audit data: %+v", audData)
	}

	// 3. Cross-account event must NOT leak to this subscriber.
	broker.PublishResourceChanged(events.ResourceChangedEvent{
		SessionID: sess.ID,
		AccountID: "222222222222",
		Service:   "s3",
		Operation: "PutObject",
	})

	// 4. Matching resource_changed frame.
	broker.PublishResourceChanged(events.ResourceChangedEvent{
		SessionID: sess.ID,
		AccountID: "111111111111",
		Region:    "us-east-1",
		Service:   "ec2",
		Operation: "RunInstances",
	})
	rc := readSSEFrame(t, br)
	if rc.Event != events.KindResourceChanged {
		t.Fatalf("expected resource_changed, got %q (%s)", rc.Event, rc.Data)
	}
	var rcData events.ResourceChangedEvent
	if err := json.Unmarshal([]byte(rc.Data), &rcData); err != nil {
		t.Fatalf("unmarshal resource_changed: %v", err)
	}
	if rcData.Service != "ec2" || rcData.Operation != "RunInstances" {
		t.Fatalf("unexpected resource_changed data: %+v", rcData)
	}

	// 5. session_expired closes stream cleanly.
	broker.BroadcastSessionExpired(sess.ID, "stopped")
	exp := readSSEFrame(t, br)
	if exp.Event != events.KindSessionExpired {
		t.Fatalf("expected session_expired, got %q", exp.Event)
	}
	if _, err := io.ReadAll(br); err != nil {
		t.Fatalf("expected clean EOF after session_expired, got %v", err)
	}

	// Wait briefly for server defer unsub to run.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if broker.SubscriberCount(sess.ID) == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := broker.SubscriberCount(sess.ID); got != 0 {
		t.Fatalf("expected 0 subscribers after close, got %d", got)
	}
}

func TestEventsSSEUnsubOnClientDisconnectAndNilBroker(t *testing.T) {
	// Nil broker returns 503.
	hNil, sessNil, _ := newTestSSEHandler(t, nil)
	srvNil := httptest.NewServer(hNil)
	defer srvNil.Close()
	reqNil, _ := http.NewRequest(http.MethodGet, srvNil.URL+"/api/console/events", nil)
	reqNil.Host = sessNil.ID + ".console.localhost:8080"
	respNil, err := http.DefaultClient.Do(reqNil)
	if err != nil {
		t.Fatalf("nil broker request failed: %v", err)
	}
	_ = respNil.Body.Close()
	if respNil.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when Events broker is nil, got %d", respNil.StatusCode)
	}

	// Client disconnect unsubscribes cleanly.
	broker := events.NewBroker()
	h, sess, _ := newTestSSEHandler(t, broker)
	srv := httptest.NewServer(h)
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/console/events", nil)
	req.Host = sess.ID + ".console.localhost:8080"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("SSE connect failed: %v", err)
	}
	br := bufio.NewReader(resp.Body)
	_ = readSSEFrame(t, br)
	if got := broker.SubscriberCount(sess.ID); got != 1 {
		t.Fatalf("expected 1 subscriber while connected, got %d", got)
	}
	cancel()
	_ = resp.Body.Close()

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if broker.SubscriberCount(sess.ID) == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected 0 subscribers after client disconnect, got %d", broker.SubscriberCount(sess.ID))
}
