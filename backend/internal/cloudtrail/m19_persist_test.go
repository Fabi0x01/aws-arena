package cloudtrail

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestM19DeliveryWatermarksSurvivePauseAndReload(t *testing.T) {
	ctx := context.Background()
	acct := "111111111111"
	reg := "us-east-1"

	var mu sync.Mutex
	var putCount int

	s3Handler := funcHandler(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
		if r.Method == http.MethodGet && strings.Contains(r.URL.RawQuery, "location") {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<LocationConstraint></LocationConstraint>`))
			return true
		}
		if r.Method == http.MethodPut {
			mu.Lock()
			putCount++
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			return true
		}
		return false
	})

	ctHandler := funcHandler(func(w http.ResponseWriter, _ *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		switch p.Operation {
		case "DescribeTrails":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"trailList": []map[string]any{{
					"Name":                       "main",
					"TrailARN":                   "arn:aws:cloudtrail:" + reg + ":" + acct + ":trail/main",
					"HomeRegion":                 reg,
					"S3BucketName":               "ct-logs",
					"IsMultiRegionTrail":         true,
					"IncludeGlobalServiceEvents": true,
				}},
			})
			return true
		case "GetTrailStatus":
			_ = json.NewEncoder(w).Encode(map[string]any{"IsLogging": true})
			return true
		}
		return false
	})

	env := newCTTestEnv(t, acct, []string{reg}, s3Handler, ctHandler)

	// Seed one audit event.
	_, err := env.store.DB().ExecContext(ctx,
		`INSERT INTO audit_events (session_id, account_id, region, service, action, principal_arn, allowed, timestamp)
		 VALUES (?, ?, ?, 's3', 's3:PutObject', 'arn:aws:iam::111111111111:role/Admin', 1, ?)`,
		env.sid, acct, reg, time.Now().UTC().Format(time.RFC3339),
	)
	if err != nil {
		t.Fatalf("insert audit_events: %v", err)
	}

	newMgr := func() *DeliveryManager {
		return NewDeliveryManager(DeliveryConfig{
			Store:          env.store,
			Gateway:        env.gw,
			CallerProvider: func(string) *sts.CallerIdentity { return env.caller },
			AccountRegions: func(string) []string { return []string{reg} },
			S3PutPolicyEval: func(context.Context, string, string, string, string, string) (bool, string, string) {
				return true, acct, ""
			},
			Interval: 10 * time.Second,
		})
	}

	m1 := newMgr()
	m1.StartSession(env.sid)
	if err := m1.FlushNow(ctx, env.sid); err != nil {
		t.Fatalf("m1.FlushNow: %v", err)
	}
	m1.PauseSession(env.sid)

	mu.Lock()
	c1 := putCount
	mu.Unlock()
	if c1 != 1 {
		t.Fatalf("expected exactly 1 S3 PutObject from m1, got %d", c1)
	}

	// Fresh DeliveryManager must load watermark from cloudtrail_delivery_watermarks and deliver zero duplicates.
	m2 := newMgr()
	m2.StartSession(env.sid)
	defer m2.StopSession(env.sid)
	if err := m2.FlushNow(ctx, env.sid); err != nil {
		t.Fatalf("m2.FlushNow: %v", err)
	}

	mu.Lock()
	c2 := putCount
	mu.Unlock()
	if c2 != 1 {
		t.Fatalf("expected zero duplicate deliveries after PauseSession + reload, got %d total", c2)
	}
}

func TestM19DeliveryStopClearsWatermarksAndBlocksStalePersist(t *testing.T) {
	ctx := context.Background()
	acct := "111111111111"
	reg := "us-east-1"

	env := newCTTestEnv(t, acct, []string{reg}, nil, nil)
	m := NewDeliveryManager(DeliveryConfig{
		Store:          env.store,
		Gateway:        env.gw,
		CallerProvider: func(string) *sts.CallerIdentity { return env.caller },
		AccountRegions: func(string) []string { return []string{reg} },
		Interval:       10 * time.Second,
	})
	m.StartSession(env.sid)

	tKey := "arn:aws:cloudtrail:" + reg + ":" + acct + ":trail/main"
	fullKey := env.sid + "|" + tKey
	m.mu.Lock()
	ss := m.sessions[env.sid]
	oldGen := m.sessionGen[env.sid]
	m.wmKeyGen[fullKey]++
	oldKGen := m.wmKeyGen[fullKey]
	m.mu.Unlock()

	// Seed a persisted watermark, then StopSession.
	m.persistWatermark(env.sid, tKey, 42, oldGen, oldKGen)
	m.StopSession(env.sid)

	var cnt int
	if err := env.store.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM cloudtrail_delivery_watermarks WHERE session_id = ?`, env.sid).Scan(&cnt); err != nil {
		t.Fatalf("count watermarks: %v", err)
	}
	if cnt != 0 {
		t.Fatalf("expected watermarks deleted on StopSession, got %d", cnt)
	}

	// Stale persistWatermark and loadWatermarks captured before StopSession must be no-ops.
	m.persistWatermark(env.sid, tKey, 99, oldGen, oldKGen)
	m.loadWatermarks(ctx, env.sid, ss, nil, oldGen)

	if err := env.store.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM cloudtrail_delivery_watermarks WHERE session_id = ?`, env.sid).Scan(&cnt); err != nil {
		t.Fatalf("count watermarks after stale persist: %v", err)
	}
	if cnt != 0 {
		t.Fatalf("expected 0 watermarks after stale persistWatermark, got %d", cnt)
	}
	m.mu.Lock()
	gotWM := m.watermarks[fullKey]
	m.mu.Unlock()
	if gotWM != 0 {
		t.Fatalf("expected in-memory watermark 0 after stale loadWatermarks, got %d", gotWM)
	}
}
