package bridge

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestB10EventBridgeArchiveReplayAndAPIDestination(t *testing.T) {
	var gotAuth, gotBody string
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("X-Test-Key")
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(r.Body)
		gotBody = buf.String()
		w.WriteHeader(http.StatusOK)
	}))
	defer webhook.Close()

	env := newBridgeTestEnv(t, nil)
	mgr := NewManager(Config{
		Gateway:        env.gw,
		CallerProvider: func(string) *sts.CallerIdentity { return env.caller },
		AccountRegions: func(string) []string { return []string{env.reg} },
		Now:            func() time.Time { return time.Unix(1700000100, 0).UTC() },
	})
	exH := mgr.EventBridgeExtrasHandler()
	call := func(op string, body map[string]any) (int, map[string]any) {
		raw, _ := json.Marshal(body)
		rr := httptest.NewRecorder()
		exH.HandleAWS(rr, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw)), &gateway.ParsedRequest{
			Service: "events", Operation: op, Region: env.reg, RawBody: raw,
		}, env.caller)
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return rr.Code, out
	}

	// Create Connection + API Destination
	code, cOut := call("CreateConnection", map[string]any{
		"Name":              "hook-conn",
		"AuthorizationType": "API_KEY",
		"AuthParameters": map[string]any{
			"ApiKeyAuthParameters": map[string]any{"ApiKeyName": "X-Test-Key", "ApiKeyValue": "secret-123"},
		},
	})
	if code != 200 {
		t.Fatalf("CreateConnection failed: %d %+v", code, cOut)
	}
	code, dOut := call("CreateApiDestination", map[string]any{
		"Name":               "hook-dest",
		"ConnectionArn":      cOut["ConnectionArn"],
		"InvocationEndpoint": webhook.URL,
		"HttpMethod":         "POST",
	})
	if code != 200 {
		t.Fatalf("CreateApiDestination failed: %d %+v", code, dOut)
	}
	destARN := dOut["ApiDestinationArn"].(string)

	// Create Archive on default bus
	busARN := "arn:aws:events:" + env.reg + ":" + env.caller.AccountID + ":event-bus/default"
	code, aOut := call("CreateArchive", map[string]any{
		"ArchiveName":    "orders-arch",
		"EventSourceArn": busARN,
	})
	if code != 200 {
		t.Fatalf("CreateArchive failed: %d %+v", code, aOut)
	}
	archARN := aOut["ArchiveArn"].(string)

	// Register rule targeting API Destination directly on Manager
	mgr.mu.Lock()
	mgr.ebRules[env.sid+"|"+env.caller.AccountID+"|"+env.reg+"|default|to-hook"] = &ebRule{
		Name:         "to-hook",
		ARN:          "arn:aws:events:" + env.reg + ":" + env.caller.AccountID + ":rule/to-hook",
		EventBusName: "default",
		EventPattern: `{"source":["demo.app"]}`,
		State:        "ENABLED",
		Targets:      map[string]ebTarget{"t1": {ID: "t1", ARN: destARN}},
	}
	mgr.mu.Unlock()

	// Capture event into Archive & verify API destination dispatch
	ev := map[string]any{"source": "demo.app", "detail-type": "OrderCreated", "detail": map[string]any{"id": "42"}}
	mgr.archiveEvent(env.sid, env.caller.AccountID, env.reg, "default", ev)
	if err := mgr.dispatchAPIDestination(t.Context(), env.sid, env.caller.AccountID, env.reg, destARN, []byte(`{"id":"42"}`)); err != nil {
		t.Fatalf("dispatchAPIDestination failed: %v", err)
	}
	if gotAuth != "secret-123" || !strings.Contains(gotBody, `"id":"42"`) {
		t.Fatalf("unexpected webhook call: auth=%q body=%q", gotAuth, gotBody)
	}

	_, descA := call("DescribeArchive", map[string]any{"ArchiveName": "orders-arch"})
	if descA["EventCount"].(float64) != 1 {
		t.Fatalf("expected archived EventCount=1, got %+v", descA)
	}

	// StartReplay re-dispatches archived event
	_, repOut := call("StartReplay", map[string]any{
		"ReplayName":     "replay-1",
		"EventSourceArn": archARN,
	})
	if repOut["ReplayedCount"].(float64) != 1 {
		t.Fatalf("expected ReplayedCount=1, got %+v", repOut)
	}
}
