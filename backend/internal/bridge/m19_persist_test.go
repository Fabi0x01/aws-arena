package bridge

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
)

func TestM19BridgePersistsRulesAndSchedulesAcrossPauseReload(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "bridge_m19.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	sid := "s-bridge-m19"
	acct := "111111111111"
	reg := "us-east-1"

	var mu sync.Mutex
	var invoked []string

	m1 := NewManager(Config{
		ScheduleInterval: 10 * time.Second,
		AlarmInterval:    10 * time.Second,
		LambdaPolicyChecker: func(context.Context, string, string, string, string, string, string, string) bool {
			return true
		},
		LambdaInvoker: func(_ context.Context, _, _, _, fnName string, _ []byte, _ bool) error {
			mu.Lock()
			invoked = append(invoked, fnName)
			mu.Unlock()
			return nil
		},
	})
	m1.SetStore(d)
	m1.StartSession(sid)

	m1.HandlePostResponse(gateway.PostResponseEvent{
		SessionID: sid,
		AccountID: acct,
		Region:    reg,
		Service:   "events",
		Operation: "PutRule",
		Status:    http.StatusOK,
		ReqBody:   []byte(`{"Name":"on-order","EventPattern":"{\"source\":[\"app.orders\"]}"}`),
	})
	m1.HandlePostResponse(gateway.PostResponseEvent{
		SessionID: sid,
		AccountID: acct,
		Region:    reg,
		Service:   "events",
		Operation: "PutTargets",
		Status:    http.StatusOK,
		ReqBody:   []byte(`{"Rule":"on-order","Targets":[{"Id":"t1","Arn":"arn:aws:lambda:us-east-1:111111111111:function:order-fn"}]}`),
	})

	schedReq := httptest.NewRequest(http.MethodPost, "/schedules/every-min?groupName=default", nil)
	m1.HandlePostResponse(gateway.PostResponseEvent{
		SessionID: sid,
		AccountID: acct,
		Region:    reg,
		Service:   "scheduler",
		Operation: "CreateSchedule",
		Request:   schedReq,
		Status:    http.StatusOK,
		ReqBody: []byte(`{
			"GroupName":"default",
			"ScheduleExpression":"rate(1 minute)",
			"Target":{"Arn":"arn:aws:lambda:us-east-1:111111111111:function:sched-fn"}
		}`),
	})

	m1.PauseSession(sid)

	// Fresh Manager reloading from bridge_state.
	m2 := NewManager(Config{
		ScheduleInterval: 10 * time.Second,
		AlarmInterval:    10 * time.Second,
		LambdaPolicyChecker: func(context.Context, string, string, string, string, string, string, string) bool {
			return true
		},
		LambdaInvoker: func(_ context.Context, _, _, _, fnName string, _ []byte, _ bool) error {
			mu.Lock()
			invoked = append(invoked, fnName)
			mu.Unlock()
			return nil
		},
	})
	m2.SetStore(d)
	m2.StartSession(sid)
	defer m2.StopSession(sid)

	m2.HandlePostResponse(gateway.PostResponseEvent{
		SessionID: sid,
		AccountID: acct,
		Region:    reg,
		Service:   "events",
		Operation: "PutEvents",
		Status:    http.StatusOK,
		ReqBody:   []byte(`{"Entries":[{"Source":"app.orders","DetailType":"Created","Detail":"{\"id\":1}"}]}`),
	})
	m2.TickSchedules(context.Background(), sid, time.Now().UTC().Add(2*time.Minute))

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(invoked)
		mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	mu.Lock()
	got := append([]string(nil), invoked...)
	mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("expected 2 invocations after PauseSession + reload (order-fn & sched-fn), got %v", got)
	}

	// Verify StopSession clears bridge_state rows.
	m2.StopSession(sid)
	var cnt int
	if err := d.ReadDB().QueryRow(`SELECT COUNT(*) FROM bridge_state WHERE session_id = ?`, sid).Scan(&cnt); err != nil {
		t.Fatalf("count bridge_state: %v", err)
	}
	if cnt != 0 {
		t.Fatalf("expected bridge_state cleared on StopSession, got %d rows", cnt)
	}
}

func TestM19BridgeStalePersistAndLoadDoNotResurrectAfterStop(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "bridge_stale.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	sid := "s-bridge-stale"
	m := NewManager(Config{ScheduleInterval: 10 * time.Second, AlarmInterval: 10 * time.Second})
	m.SetStore(d)
	m.StartSession(sid)

	m.mu.Lock()
	ss := m.sessions[sid]
	oldGen := m.sessionGen[sid]
	key := ebRuleKey(sid, "111111111111", "us-east-1", "default", "ghost")
	oldKGen := m.bumpKeyGenLocked("eb_rule", key)
	m.mu.Unlock()

	m.StopSession(sid)

	// Stale write captured before StopSession must not resurrect row in bridge_state.
	m.persistBridgeState(sid, oldGen, oldKGen, "eb_rule", key, persistedEBRule{Name: "ghost", State: "ENABLED"})

	// Stale loadSessionState with old ss/gen must not populate m.ebRules.
	m.loadSessionState(sid, ss, oldGen)

	var cnt int
	if err := d.ReadDB().QueryRow(`SELECT COUNT(*) FROM bridge_state WHERE session_id = ?`, sid).Scan(&cnt); err != nil {
		t.Fatalf("count bridge_state: %v", err)
	}
	if cnt != 0 {
		t.Fatalf("expected 0 rows after stale persistBridgeState, got %d", cnt)
	}
	m.mu.Lock()
	_, exists := m.ebRules[key]
	m.mu.Unlock()
	if exists {
		t.Fatalf("expected stopped session rule not to be resurrected by stale loadSessionState")
	}
}
