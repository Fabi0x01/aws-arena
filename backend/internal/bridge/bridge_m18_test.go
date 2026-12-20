package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ecs"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type funcServiceHandler func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool

func (f funcServiceHandler) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	return f(w, r, p, caller)
}

type bridgeTestEnv struct {
	store    *db.Store
	iamStore *iam.Store
	eval     *iam.Evaluator
	stsSvc   *sts.Service
	sm       *arena.SessionManager
	gw       *gateway.Gateway
	caller   *sts.CallerIdentity
	sid      string
	acct     string
	reg      string
}

func newBridgeTestEnv(t *testing.T, extra map[string]gateway.ServiceHandler) *bridgeTestEnv {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "bridge_m18.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	acct := "111111111111"
	reg := "us-east-1"

	iamStore := iam.NewStore(store)
	eval := iam.NewEvaluator(iamStore)
	iamSvc := iam.NewService(iamStore, eval)
	stsSvc := sts.NewService(store, iamStore, eval)
	fake := dockerctl.NewFakeClient()
	fake.ExecFn = func(_ context.Context, _ string, cmd []string) (string, string, int, error) {
		line := strings.Join(cmd, " ")
		if strings.Contains(line, "ca.pem") {
			return "FAKECA", "", 0, nil
		}
		if strings.Contains(line, "emulator_credentials") {
			return "[default]\naws_access_key_id = emuak\naws_secret_access_key = emusk\n", "", 0, nil
		}
		return "", "", 0, nil
	}
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(store, fake, emu, nil)

	ctx := context.Background()
	sess, err := sm.StartSession(ctx, arena.StartSessionRequest{
		AccountID:            acct,
		Regions:              []string{reg},
		StartingPrincipalARN: "arn:aws:iam::" + acct + ":role/Admin",
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	sid := sess.ID
	roleARN, _ := iamStore.CreateRole(ctx, sid, acct, "Admin", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"AWS": "*"}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
	})
	_ = iamStore.PutInlinePolicy(ctx, sid, roleARN, "AllowAll", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sid)
	caller, err := stsSvc.SeedPrincipal(ctx, sid, acct, roleARN, false)
	if err != nil {
		t.Fatalf("SeedPrincipal: %v", err)
	}

	gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, store, extra)
	return &bridgeTestEnv{
		store:    store,
		iamStore: iamStore,
		eval:     eval,
		stsSvc:   stsSvc,
		sm:       sm,
		gw:       gw,
		caller:   caller,
		sid:      sid,
		acct:     acct,
		reg:      reg,
	}
}

func (e *bridgeTestEnv) doSigned(t *testing.T, svc, method, path string, headers map[string]string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if strings.HasPrefix(e.caller.AccessKeyID, "ASIA") && e.caller.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", e.caller.SessionToken)
	}
	gateway.SignRequestV4(req, body, e.caller.AccessKeyID, e.caller.SecretAccessKey, e.reg, svc, time.Now().UTC())
	rr := httptest.NewRecorder()
	e.gw.ServeHTTP(rr, req)
	return rr
}

func (e *bridgeTestEnv) makePolicyChecker() LambdaPolicyChecker {
	return func(ctx context.Context, sid, acct, reg, fnARN, servicePrincipal, sourceARN, sourceAccount string) bool {
		dec := e.eval.Evaluate(ctx, sid, iam.EvalRequest{
			AccountID:    acct,
			PrincipalARN: servicePrincipal,
			Action:       "lambda:InvokeFunction",
			Resource:     fnARN,
			Context: map[string]string{
				"aws:SourceArn":     sourceARN,
				"aws:SourceAccount": sourceAccount,
			},
		})
		return dec.Allowed
	}
}

func TestGatewayMultiHookAndBoundedCapture(t *testing.T) {
	largeBody := bytes.Repeat([]byte("A"), (1<<20)+1024)
	s3Handler := funcServiceHandler(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(largeBody)
		return true
	})
	evHandler := funcServiceHandler(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(largeBody)
		return true
	})
	env := newBridgeTestEnv(t, map[string]gateway.ServiceHandler{
		"s3":     s3Handler,
		"events": evHandler,
	})

	var mu sync.Mutex
	var order []string
	var captured []gateway.PostResponseEvent

	env.gw.SetPostResponseHook(func(_, _, _, _, _ string, _ *http.Request, _ []byte, _ int) {
		mu.Lock()
		order = append(order, "legacy")
		mu.Unlock()
	})
	env.gw.AddPostResponseHook(func(_, _, _, _, _ string, _ *http.Request, _ []byte, _ int) {
		mu.Lock()
		order = append(order, "hook1")
		mu.Unlock()
		panic("boom")
	})
	env.gw.AddPostResponseHook(func(_, _, _, _, _ string, _ *http.Request, _ []byte, _ int) {
		mu.Lock()
		order = append(order, "hook2")
		mu.Unlock()
	})
	env.gw.AddPostResponseHookFull(func(ev gateway.PostResponseEvent) {
		mu.Lock()
		order = append(order, "full")
		captured = append(captured, ev)
		mu.Unlock()
	})

	// 1. Control-plane JSON op: response captured up to 1 MiB cap with truncated=true.
	rr := env.doSigned(t, "events", http.MethodPost, "/", map[string]string{
		"Content-Type": "application/x-amz-json-1.1",
		"X-Amz-Target": "AWSEvents.ListRules",
	}, []byte(`{}`))
	if rr.Code != http.StatusOK {
		t.Fatalf("events ListRules failed: %d", rr.Code)
	}
	wantOrder := "legacy,hook1,hook2,full"
	if got := strings.Join(order, ","); got != wantOrder {
		t.Fatalf("hook order = %q, want %q", got, wantOrder)
	}
	if len(captured) != 1 || len(captured[0].RespBody) != 1<<20 || !captured[0].RespTruncated {
		t.Fatalf("expected 1 MiB truncated capture, got len=%d truncated=%v", len(captured[0].RespBody), captured[0].RespTruncated)
	}

	// 2. s3:GetObject skips response body capture.
	rr = env.doSigned(t, "s3", http.MethodGet, "/my-bucket/big.bin", nil, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("s3 GetObject failed: %d", rr.Code)
	}
	if len(captured) != 2 || len(captured[1].RespBody) != 0 || captured[1].RespTruncated {
		t.Fatalf("expected s3:GetObject capture skipped, got len=%d truncated=%v", len(captured[1].RespBody), captured[1].RespTruncated)
	}
}

func TestS3EventsMatchAndResourcePolicyEnforced(t *testing.T) {
	s3Stub := funcServiceHandler(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
		w.Header().Set("ETag", `"abc123"`)
		w.WriteHeader(http.StatusOK)
		return true
	})
	env := newBridgeTestEnv(t, map[string]gateway.ServiceHandler{"s3": s3Stub})

	var mu sync.Mutex
	type inv struct {
		fn      string
		payload []byte
	}
	var invokes []inv
	bm := NewManager(Config{
		Gateway:             env.gw,
		CallerProvider:      func(string) *sts.CallerIdentity { return env.caller },
		LambdaPolicyChecker: env.makePolicyChecker(),
		LambdaInvoker: func(_ context.Context, _, _, _, fnName string, payload []byte, async bool) error {
			mu.Lock()
			invokes = append(invokes, inv{fn: fnName, payload: payload})
			mu.Unlock()
			return nil
		},
	})
	env.gw.AddPostResponseHookFull(bm.HandlePostResponse)

	fnAllowedARN := "arn:aws:lambda:" + env.reg + ":" + env.acct + ":function:fn-allowed"
	fnDeniedARN := "arn:aws:lambda:" + env.reg + ":" + env.acct + ":function:fn-denied"

	// Grant s3.amazonaws.com permission ONLY on fn-allowed for bucket "uploads".
	_ = env.iamStore.SetResourcePolicy(context.Background(), env.sid, fnAllowedARN, iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"Service": "s3.amazonaws.com"},
			Action:    iam.StringOrSlice{"lambda:InvokeFunction"},
			Resource:  iam.StringOrSlice{fnAllowedARN},
			Condition: map[string]map[string]any{
				"ArnLike":      {"AWS:SourceArn": "arn:aws:s3:::uploads"},
				"StringEquals": {"AWS:SourceAccount": env.acct},
			},
		}},
	})
	env.eval.Invalidate(env.sid)

	notifXML := `<NotificationConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
		<CloudFunctionConfiguration>
			<Id>ok-cfg</Id>
			<CloudFunction>` + fnAllowedARN + `</CloudFunction>
			<Event>s3:ObjectCreated:*</Event>
			<Event>s3:ObjectRemoved:Delete</Event>
			<Filter><S3Key>
				<FilterRule><Name>prefix</Name><Value>images/</Value></FilterRule>
				<FilterRule><Name>suffix</Name><Value>.png</Value></FilterRule>
			</S3Key></Filter>
		</CloudFunctionConfiguration>
		<CloudFunctionConfiguration>
			<Id>denied-cfg</Id>
			<CloudFunction>` + fnDeniedARN + `</CloudFunction>
			<Event>s3:ObjectCreated:*</Event>
		</CloudFunctionConfiguration>
	</NotificationConfiguration>`
	if rr := env.doSigned(t, "s3", http.MethodPut, "/uploads?notification", nil, []byte(notifXML)); rr.Code != http.StatusOK {
		t.Fatalf("PutBucketNotificationConfiguration failed: %d", rr.Code)
	}

	// Non-matching prefix/suffix -> no invocation.
	env.doSigned(t, "s3", http.MethodPut, "/uploads/docs/a.txt", nil, []byte("hi"))
	// Matching put -> invokes fn-allowed ONLY (fn-denied blocked by resource policy).
	env.doSigned(t, "s3", http.MethodPut, "/uploads/images/cat.png", nil, []byte("pngdata"))
	// Matching copy -> ObjectCreated:Copy.
	env.doSigned(t, "s3", http.MethodPut, "/uploads/images/dog.png", map[string]string{"X-Amz-Copy-Source": "/uploads/images/cat.png"}, nil)
	// Matching delete -> ObjectRemoved:Delete.
	env.doSigned(t, "s3", http.MethodDelete, "/uploads/images/cat.png", nil, nil)

	mu.Lock()
	defer mu.Unlock()
	if len(invokes) != 3 {
		t.Fatalf("expected 3 allowed invocations (fn-denied blocked), got %d: %+v", len(invokes), invokes)
	}
	wantEvents := []string{"ObjectCreated:Put", "ObjectCreated:Copy", "ObjectRemoved:Delete"}
	for i, want := range wantEvents {
		if invokes[i].fn != "fn-allowed" {
			t.Fatalf("invoke[%d] fn = %q, want fn-allowed", i, invokes[i].fn)
		}
		var evt struct {
			Records []struct {
				EventSource string `json:"eventSource"`
				EventName   string `json:"eventName"`
				S3          struct {
					Bucket struct{ Name string } `json:"bucket"`
					Object struct {
						Key  string `json:"key"`
						ETag string `json:"eTag"`
					} `json:"object"`
				} `json:"s3"`
			} `json:"Records"`
		}
		if err := json.Unmarshal(invokes[i].payload, &evt); err != nil || len(evt.Records) != 1 {
			t.Fatalf("bad S3 event payload: %s", string(invokes[i].payload))
		}
		rec := evt.Records[0]
		if rec.EventSource != "aws:s3" || rec.EventName != want || rec.S3.Bucket.Name != "uploads" {
			t.Fatalf("unexpected S3 event[%d]: %+v", i, rec)
		}
	}
}

func TestEventBridgePatternMatchingAndTargetsAndSchedulerTeardown(t *testing.T) {
	eventsStub := funcServiceHandler(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		w.WriteHeader(http.StatusOK)
		switch p.Operation {
		case "PutRule":
			_, _ = w.Write([]byte(`{"RuleArn":"arn:aws:events:us-east-1:111111111111:rule/order-rule"}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
		return true
	})
	schedStub := funcServiceHandler(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ScheduleArn":"arn:aws:scheduler:us-east-1:111111111111:schedule/default/tick-sched"}`))
		return true
	})
	env := newBridgeTestEnv(t, map[string]gateway.ServiceHandler{
		"events":    eventsStub,
		"scheduler": schedStub,
	})

	var mu sync.Mutex
	var lambdaCalls []string
	var ecsCalls []ecs.RunTaskRequest
	var schedCalls int

	baseTime := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	now := baseTime

	bm := NewManager(Config{
		Gateway:             env.gw,
		CallerProvider:      func(string) *sts.CallerIdentity { return env.caller },
		LambdaPolicyChecker: env.makePolicyChecker(),
		LambdaInvoker: func(_ context.Context, _, _, _, fnName string, payload []byte, _ bool) error {
			mu.Lock()
			if strings.Contains(string(payload), "aws.scheduler") {
				schedCalls++
			} else {
				lambdaCalls = append(lambdaCalls, fnName)
			}
			mu.Unlock()
			return nil
		},
		ECSRunner: func(_ context.Context, _, _, _ string, req ecs.RunTaskRequest) error {
			mu.Lock()
			ecsCalls = append(ecsCalls, req)
			mu.Unlock()
			return nil
		},
		ScheduleInterval: 20 * time.Millisecond,
		AlarmInterval:    1 * time.Hour,
		MetricFlushInterval: 1 * time.Hour,
		Now: func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		},
	})
	env.gw.AddPostResponseHookFull(bm.HandlePostResponse)

	// Pattern matcher unit checks.
	sampleEvt := map[string]any{
		"source":      "app.orders",
		"detail-type": "OrderCreated",
		"resources":   []string{"arn:aws:s3:::orders"},
		"detail": map[string]any{
			"region": "us-east-1",
			"amount": float64(150),
			"tier":   "gold",
		},
	}
	if !MatchEventPattern(`{"source":[{"prefix":"app."}],"detail-type":["OrderCreated"],"detail":{"amount":[{"numeric":[">",100,"<=",200]}],"tier":[{"anything-but":["bronze"]}],"note":[{"exists":false}]}}`, sampleEvt) {
		t.Fatal("expected EventBridge pattern to match")
	}
	if MatchEventPattern(`{"detail":{"amount":[{"numeric":[">",500]}]}}`, sampleEvt) {
		t.Fatal("expected EventBridge numeric mismatch")
	}

	fnAllowARN := "arn:aws:lambda:" + env.reg + ":" + env.acct + ":function:eb-allow"
	fnDenyARN := "arn:aws:lambda:" + env.reg + ":" + env.acct + ":function:eb-deny"
	fnSchedARN := "arn:aws:lambda:" + env.reg + ":" + env.acct + ":function:sched-fn"
	ecsClusterARN := "arn:aws:ecs:" + env.reg + ":" + env.acct + ":cluster/batch-cluster"

	_ = env.iamStore.SetResourcePolicy(context.Background(), env.sid, fnAllowARN, iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"Service": "events.amazonaws.com"},
			Action:    iam.StringOrSlice{"lambda:InvokeFunction"},
			Resource:  iam.StringOrSlice{fnAllowARN},
			Condition: map[string]map[string]any{"ArnEquals": {"AWS:SourceArn": "arn:aws:events:us-east-1:111111111111:rule/order-rule"}},
		}},
	})
	_ = env.iamStore.SetResourcePolicy(context.Background(), env.sid, fnSchedARN, iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"Service": "scheduler.amazonaws.com"},
			Action:    iam.StringOrSlice{"lambda:InvokeFunction"},
			Resource:  iam.StringOrSlice{fnSchedARN},
			Condition: map[string]map[string]any{"ArnEquals": {"AWS:SourceArn": "arn:aws:scheduler:us-east-1:111111111111:schedule/default/tick-sched"}},
		}},
	})
	env.eval.Invalidate(env.sid)

	callEB := func(op string, payload any) {
		raw, _ := json.Marshal(payload)
		rr := env.doSigned(t, "events", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.1",
			"X-Amz-Target": "AWSEvents." + op,
		}, raw)
		if rr.Code != http.StatusOK {
			t.Fatalf("events.%s failed: %d %s", op, rr.Code, rr.Body.String())
		}
	}

	callEB("PutRule", map[string]any{
		"Name":         "order-rule",
		"EventPattern": `{"source":[{"prefix":"app."}],"detail-type":["OrderCreated"]}`,
		"State":        "ENABLED",
	})
	callEB("PutTargets", map[string]any{
		"Rule": "order-rule",
		"Targets": []map[string]any{
			{"Id": "t-allow", "Arn": fnAllowARN},
			{"Id": "t-deny", "Arn": fnDenyARN},
			{
				"Id":  "t-ecs",
				"Arn": ecsClusterARN,
				"EcsParameters": map[string]any{
					"TaskDefinitionArn": "arn:aws:ecs:us-east-1:111111111111:task-definition/worker:1",
					"TaskCount":         2,
				},
			},
		},
	})
	callEB("PutEvents", map[string]any{
		"Entries": []map[string]any{
			{"Source": "app.orders", "DetailType": "OrderCreated", "Detail": `{"id":1}`},
			{"Source": "other.svc", "DetailType": "Ignored", "Detail": `{}`},
		},
	})

	mu.Lock()
	if len(lambdaCalls) != 1 || lambdaCalls[0] != "eb-allow" {
		t.Fatalf("expected only eb-allow Lambda call, got %v", lambdaCalls)
	}
	if len(ecsCalls) != 1 || ecsCalls[0].Cluster != "batch-cluster" || ecsCalls[0].Count != 2 {
		t.Fatalf("unexpected ECS RunTask calls: %+v", ecsCalls)
	}
	mu.Unlock()

	// Scheduler rate(1 second) fires when clock advances, and stops cleanly on StopSession.
	beforeG := runtime.NumGoroutine()
	bm.StartSession(env.sid)
	schedBody, _ := json.Marshal(map[string]any{
		"ScheduleExpression": "rate(1 second)",
		"State":              "ENABLED",
		"Target":             map[string]any{"Arn": fnSchedARN},
	})
	if rr := env.doSigned(t, "scheduler", http.MethodPost, "/schedules/tick-sched", map[string]string{"Content-Type": "application/json"}, schedBody); rr.Code != http.StatusOK {
		t.Fatalf("CreateSchedule failed: %d", rr.Code)
	}
	clockMu.Lock()
	now = baseTime.Add(2 * time.Second)
	clockMu.Unlock()

	deadline := time.Now().Add(1 * time.Second)
	for {
		mu.Lock()
		n := schedCalls
		mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for Scheduler rate(1 second) to fire")
		}
		time.Sleep(15 * time.Millisecond)
	}

	bm.StopSession(env.sid)
	time.Sleep(50 * time.Millisecond)
	afterG := runtime.NumGoroutine()
	if afterG > beforeG+2 {
		t.Fatalf("possible goroutine leak after StopSession: before=%d after=%d", beforeG, afterG)
	}
}

func TestCloudWatchMetricsAndAlarmEvaluatorASGAndSNS(t *testing.T) {
	var mu sync.Mutex
	putMetricCalls := 0
	alarmState := "OK"
	var stateTransitions []string
	var snsMsgs []string
	var asgScalings []string
	var currentDatapoints []map[string]any
	var treatMissing = "missing"

	cwStub := funcServiceHandler(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
		w.Header().Set("Content-Type", "application/x-amz-json-1.0")
		w.WriteHeader(http.StatusOK)
		mu.Lock()
		defer mu.Unlock()
		switch p.Operation {
		case "PutMetricData":
			putMetricCalls++
			_, _ = w.Write([]byte(`{}`))
		case "DescribeAlarms":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"MetricAlarms": []map[string]any{{
					"AlarmName":          "high-cpu",
					"AlarmArn":           "arn:aws:cloudwatch:us-east-1:111111111111:alarm:high-cpu",
					"StateValue":         alarmState,
					"Namespace":          "AWS/ApplicationELB",
					"MetricName":         "RequestCount",
					"Statistic":          "Sum",
					"Period":             60,
					"EvaluationPeriods":  1,
					"Threshold":          10,
					"ComparisonOperator": "GreaterThanThreshold",
					"TreatMissingData":   treatMissing,
					"ActionsEnabled":     true,
					"AlarmActions": []string{
						"arn:aws:autoscaling:us-east-1:111111111111:scalingPolicy:pol-1:autoScalingGroupName/web:policyName/scale-out",
						"arn:aws:sns:us-east-1:111111111111:alerts",
					},
					"OKActions": []string{
						"arn:aws:sns:us-east-1:111111111111:alerts",
					},
				}},
			})
		case "GetMetricStatistics":
			_ = json.NewEncoder(w).Encode(map[string]any{"Datapoints": currentDatapoints})
		case "SetAlarmState":
			var req struct {
				StateValue string `json:"StateValue"`
			}
			_ = json.Unmarshal(p.RawBody, &req)
			alarmState = req.StateValue
			stateTransitions = append(stateTransitions, req.StateValue)
			_, _ = w.Write([]byte(`{}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
		return true
	})
	snsStub := funcServiceHandler(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
		vals, _ := url.ParseQuery(string(p.RawBody))
		mu.Lock()
		snsMsgs = append(snsMsgs, vals.Get("Message"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`<PublishResponse><PublishResult><MessageId>m1</MessageId></PublishResult></PublishResponse>`))
		return true
	})

	env := newBridgeTestEnv(t, map[string]gateway.ServiceHandler{
		"monitoring": cwStub,
		"sns":        snsStub,
	})

	bm := NewManager(Config{
		Gateway:        env.gw,
		CallerProvider: func(string) *sts.CallerIdentity { return env.caller },
		ASGScaler: func(_ context.Context, _, _, _, policyARN, _ string) error {
			mu.Lock()
			asgScalings = append(asgScalings, policyARN)
			mu.Unlock()
			return nil
		},
	})
	bm.RecordALBMetric(env.sid, env.acct, env.reg, "arn:aws:elasticloadbalancing:us-east-1:111111111111:loadbalancer/app/my-alb/1234", 200, 12.5)
	bm.RecordLambdaMetric(env.sid, env.acct, env.reg, "my-fn", true, 42.0)
	bm.RecordSQSMetric(env.sid, env.acct, env.reg, "my-q")

	ctx := context.Background()
	// 1. Breaching datapoint -> OK -> ALARM, executes ASG scaling policy + SNS publish.
	currentDatapoints = []map[string]any{{"Sum": 25.0}}
	bm.EvaluateAlarmsNow(ctx, env.sid)

	mu.Lock()
	if putMetricCalls < 3 {
		t.Fatalf("expected >= 3 PutMetricData calls (ALB, Lambda, SQS), got %d", putMetricCalls)
	}
	if len(stateTransitions) != 1 || stateTransitions[0] != "ALARM" {
		t.Fatalf("expected OK->ALARM transition, got %v", stateTransitions)
	}
	if len(asgScalings) != 1 || !strings.Contains(asgScalings[0], "policyName/scale-out") {
		t.Fatalf("expected ASG scaling policy executed, got %v", asgScalings)
	}
	if len(snsMsgs) != 1 || !strings.Contains(snsMsgs[0], `"NewStateValue":"ALARM"`) {
		t.Fatalf("expected SNS ALARM message, got %v", snsMsgs)
	}
	// 2. Same state -> no duplicate transition or action.
	mu.Unlock()
	bm.EvaluateAlarmsNow(ctx, env.sid)
	mu.Lock()
	if len(stateTransitions) != 1 || len(asgScalings) != 1 {
		t.Fatalf("expected no duplicate transitions/actions, got %v %v", stateTransitions, asgScalings)
	}
	// 3. Missing data with TreatMissingData=ignore -> stays ALARM.
	currentDatapoints = nil
	treatMissing = "ignore"
	mu.Unlock()
	bm.EvaluateAlarmsNow(ctx, env.sid)
	mu.Lock()
	if alarmState != "ALARM" {
		t.Fatalf("expected TreatMissingData=ignore to retain ALARM, got %s", alarmState)
	}
	// 4. Missing data with TreatMissingData=notBreaching -> ALARM -> OK, SNS OKAction fires.
	treatMissing = "notBreaching"
	mu.Unlock()
	bm.EvaluateAlarmsNow(ctx, env.sid)
	mu.Lock()
	if alarmState != "OK" || len(snsMsgs) != 2 || !strings.Contains(snsMsgs[1], `"NewStateValue":"OK"`) {
		t.Fatalf("expected TreatMissingData=notBreaching -> OK + SNS OK msg, got state=%s msgs=%v", alarmState, snsMsgs)
	}
	// 5. Missing data with TreatMissingData=missing -> OK -> INSUFFICIENT_DATA.
	treatMissing = "missing"
	mu.Unlock()
	bm.EvaluateAlarmsNow(ctx, env.sid)
	mu.Lock()
	if alarmState != "INSUFFICIENT_DATA" {
		t.Fatalf("expected TreatMissingData=missing -> INSUFFICIENT_DATA, got %s", alarmState)
	}
	mu.Unlock()

	bm.StopSession(env.sid)
}

func TestBridgeCrossAccountCallerAndFailClosed(t *testing.T) {
	var seenAcct string
	var mu sync.Mutex
	cwStub := funcServiceHandler(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
		mu.Lock()
		seenAcct = caller.AccountID
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
		return true
	})
	env := newBridgeTestEnv(t, map[string]gateway.ServiceHandler{"monitoring": cwStub})
	ctx := context.Background()

	memberAcct := "222222222222"
	roleARN, err := env.iamStore.CreateRole(ctx, env.sid, memberAcct, "OrganizationAccountAccessRole", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"AWS": "*"},
			Action:    iam.StringOrSlice{"sts:AssumeRole"},
		}},
	})
	if err != nil {
		t.Fatalf("CreateRole: %v", err)
	}
	if err := env.iamStore.PutInlinePolicy(ctx, env.sid, roleARN, "AllowAll", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	}); err != nil {
		t.Fatalf("PutInlinePolicy: %v", err)
	}
	env.eval.Invalidate(env.sid)

	// 1. Without AssumeAccountCaller, cross-account callGateway must fail closed (never fall back to seed account).
	bmNoAssume := NewManager(Config{
		Gateway:        env.gw,
		CallerProvider: func(string) *sts.CallerIdentity { return env.caller },
	})
	if _, _, err := bmNoAssume.callGateway(ctx, env.sid, memberAcct, env.reg, "monitoring", http.MethodPost, "/", nil, []byte(`{}`)); err == nil {
		t.Fatal("expected cross-account callGateway without AssumeAccountCaller to fail closed")
	}

	// 2. With AssumeAccountCaller returning error, must fail closed.
	bmErr := NewManager(Config{
		Gateway:        env.gw,
		CallerProvider: func(string) *sts.CallerIdentity { return env.caller },
		AssumeAccountCaller: func(context.Context, string, string) (*sts.CallerIdentity, error) {
			return nil, context.DeadlineExceeded
		},
	})
	if _, _, err := bmErr.callGateway(ctx, env.sid, memberAcct, env.reg, "monitoring", http.MethodPost, "/", nil, []byte(`{}`)); err == nil {
		t.Fatal("expected cross-account callGateway with failing AssumeAccountCaller to fail closed")
	}

	// 3. With AssumeAccountCaller succeeding, request executes as the member account caller.
	bmOK := NewManager(Config{
		Gateway:        env.gw,
		CallerProvider: func(string) *sts.CallerIdentity { return env.caller },
		AssumeAccountCaller: func(actx context.Context, _ string, acct string) (*sts.CallerIdentity, error) {
			return env.stsSvc.AssumeRoleInternal(actx, env.caller, "arn:aws:iam::"+acct+":role/OrganizationAccountAccessRole", "bridge-test", "", "", 900)
		},
	})
	code, _, err := bmOK.callGateway(ctx, env.sid, memberAcct, env.reg, "monitoring", http.MethodPost, "/", map[string]string{
		"Content-Type": "application/x-amz-json-1.0",
		"X-Amz-Target": "GraniteServiceVersion20100801.DescribeAlarms",
	}, []byte(`{}`))
	if err != nil || code != http.StatusOK {
		t.Fatalf("expected member-account callGateway 200, got code=%d err=%v", code, err)
	}
	mu.Lock()
	got := seenAcct
	mu.Unlock()
	if got != memberAcct {
		t.Fatalf("expected gateway caller account %s, got %s", memberAcct, got)
	}
}

func TestBridgeRejectsCrossAccountECSASGSNS(t *testing.T) {
	var ecsCalled, asgCalled, snsCalled int
	snsStub := funcServiceHandler(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
		snsCalled++
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`<PublishResponse/>`))
		return true
	})
	env := newBridgeTestEnv(t, map[string]gateway.ServiceHandler{"sns": snsStub})
	bm := NewManager(Config{
		Gateway:        env.gw,
		CallerProvider: func(string) *sts.CallerIdentity { return env.caller },
		ECSRunner: func(context.Context, string, string, string, ecs.RunTaskRequest) error {
			ecsCalled++
			return nil
		},
		ASGScaler: func(context.Context, string, string, string, string, string) error {
			asgCalled++
			return nil
		},
	})
	ctx := context.Background()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	// Cross-account and cross-region ECS targets must be denied.
	bm.dispatchTarget(ctx, env.sid, env.acct, env.reg, "events.amazonaws.com", "arn:aws:events:us-east-1:111111111111:rule/r", env.acct, ebTarget{
		ID:            "xacct",
		ARN:           "arn:aws:ecs:us-east-1:222222222222:cluster/other",
		EcsParameters: &ebEcsParameters{TaskDefinitionArn: "arn:aws:ecs:us-east-1:222222222222:task-definition/td:1"},
	}, []byte(`{}`))
	bm.dispatchTarget(ctx, env.sid, env.acct, env.reg, "events.amazonaws.com", "arn:aws:events:us-east-1:111111111111:rule/r", env.acct, ebTarget{
		ID:            "xreg",
		ARN:           "arn:aws:ecs:us-west-2:111111111111:cluster/other",
		EcsParameters: &ebEcsParameters{TaskDefinitionArn: "arn:aws:ecs:us-west-2:111111111111:task-definition/td:1"},
	}, []byte(`{}`))
	if ecsCalled != 0 {
		t.Fatalf("expected cross-account/region ECS targets rejected, got %d calls", ecsCalled)
	}

	// Cross-account and cross-region ASG & SNS alarm actions must be denied.
	alarm := cwMetricAlarm{AlarmName: "a1", StateValue: "OK"}
	bm.executeAlarmAction(ctx, env.sid, env.acct, env.reg, alarm, "ALARM", "r",
		"arn:aws:autoscaling:us-east-1:222222222222:scalingPolicy:p1:autoScalingGroupName/g:policyName/out", now)
	bm.executeAlarmAction(ctx, env.sid, env.acct, env.reg, alarm, "ALARM", "r",
		"arn:aws:autoscaling:us-west-2:111111111111:scalingPolicy:p1:autoScalingGroupName/g:policyName/out", now)
	bm.executeAlarmAction(ctx, env.sid, env.acct, env.reg, alarm, "ALARM", "r",
		"arn:aws:sns:us-east-1:222222222222:alerts", now)
	bm.executeAlarmAction(ctx, env.sid, env.acct, env.reg, alarm, "ALARM", "r",
		"arn:aws:sns:us-west-2:111111111111:alerts", now)
	if asgCalled != 0 || snsCalled != 0 {
		t.Fatalf("expected cross-account/region ASG/SNS rejected, got asg=%d sns=%d", asgCalled, snsCalled)
	}
}

func TestBridgeSetAlarmStateErrorSkipsActions(t *testing.T) {
	var asgCalled, snsCalled int
	cwStub := funcServiceHandler(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
		w.Header().Set("Content-Type", "application/x-amz-json-1.0")
		switch p.Operation {
		case "PutMetricData":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"boom"}`))
		case "DescribeAlarms":
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"MetricAlarms": []map[string]any{{
					"AlarmName":          "high-err",
					"StateValue":         "OK",
					"Namespace":          "AWS/Lambda",
					"MetricName":         "Errors",
					"Statistic":          "Sum",
					"Period":             60,
					"EvaluationPeriods":  1,
					"Threshold":          1,
					"ComparisonOperator": "GreaterThanThreshold",
					"ActionsEnabled":     true,
					"AlarmActions": []string{
						"arn:aws:autoscaling:us-east-1:111111111111:scalingPolicy:pol-1:autoScalingGroupName/web:policyName/out",
						"arn:aws:sns:us-east-1:111111111111:alerts",
					},
				}},
			})
		case "GetMetricStatistics":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"Datapoints":[{"Sum":5}]}`))
		case "SetAlarmState":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"cannot transition"}`))
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		}
		return true
	})
	snsStub := funcServiceHandler(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
		snsCalled++
		w.WriteHeader(http.StatusOK)
		return true
	})
	env := newBridgeTestEnv(t, map[string]gateway.ServiceHandler{"monitoring": cwStub, "sns": snsStub})
	bm := NewManager(Config{
		Gateway:        env.gw,
		CallerProvider: func(string) *sts.CallerIdentity { return env.caller },
		ASGScaler: func(context.Context, string, string, string, string, string) error {
			asgCalled++
			return nil
		},
	})
	bm.RecordLambdaMetric(env.sid, env.acct, env.reg, "fn", true, 10)
	bm.EvaluateAlarmsNow(context.Background(), env.sid)
	if asgCalled != 0 || snsCalled != 0 {
		t.Fatalf("expected AlarmActions skipped when SetAlarmState returns >=400, got asg=%d sns=%d", asgCalled, snsCalled)
	}
}

func TestEventBridgeAnythingButSliceSuffixAndCronNames(t *testing.T) {
	evt := map[string]any{
		"tags":   []string{"prod", "internal"},
		"items":  []any{"alpha", "beta"},
		"path":   "/assets/app.tmp",
		"source": "svc.api",
	}
	if MatchEventPattern(`{"tags":[{"anything-but":["internal"]}]}`, evt) {
		t.Fatal("expected anything-but to fail when []string contains excluded value")
	}
	if !MatchEventPattern(`{"tags":[{"anything-but":["staging"]}]}`, evt) {
		t.Fatal("expected anything-but to pass when []string omits excluded value")
	}
	if MatchEventPattern(`{"items":[{"anything-but":["beta"]}]}`, evt) {
		t.Fatal("expected anything-but to fail when []any contains excluded value")
	}
	if MatchEventPattern(`{"path":[{"anything-but":{"suffix":".tmp"}}]}`, evt) {
		t.Fatal("expected anything-but suffix to reject .tmp")
	}
	if !MatchEventPattern(`{"path":[{"anything-but":{"suffix":".log"}}]}`, evt) {
		t.Fatal("expected anything-but suffix to allow .tmp when excluding .log")
	}
	if !MatchEventPattern(`{"tags":[{"anything-but":{"prefix":"dev"}}]}`, evt) {
		t.Fatal("expected anything-but prefix on []string to pass")
	}

	// AWS cron month/day-of-week name tokens (2026-12-20 is Sunday=1, DEC=12).
	sunDec := time.Date(2026, 12, 20, 10, 30, 0, 0, time.UTC)
	if due, _ := shouldFireSchedule("cron(30 10 ? DEC SUN 2026)", time.Time{}, false, sunDec); !due {
		t.Fatal("expected cron(30 10 ? DEC SUN 2026) to match Sunday Dec 20 2026")
	}
	if due, _ := shouldFireSchedule("cron(30 10 ? JAN MON-FRI 2026)", time.Time{}, false, sunDec); due {
		t.Fatal("expected cron(30 10 ? JAN MON-FRI 2026) not to match Sunday Dec 20 2026")
	}
}

func TestUpdateSchedulePreservesFiredOnce(t *testing.T) {
	schedStub := funcServiceHandler(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ScheduleArn":"arn:aws:scheduler:us-east-1:111111111111:schedule/default/once"}`))
		return true
	})
	env := newBridgeTestEnv(t, map[string]gateway.ServiceHandler{"scheduler": schedStub})
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	var calls int
	bm := NewManager(Config{
		Gateway:             env.gw,
		CallerProvider:      func(string) *sts.CallerIdentity { return env.caller },
		LambdaPolicyChecker: func(context.Context, string, string, string, string, string, string, string) bool { return true },
		LambdaInvoker: func(context.Context, string, string, string, string, []byte, bool) error {
			calls++
			return nil
		},
		Now: func() time.Time { return now },
	})
	env.gw.AddPostResponseHookFull(bm.HandlePostResponse)

	makeBody := func(expr, input string) []byte {
		b, _ := json.Marshal(map[string]any{
			"ScheduleExpression": expr,
			"State":              "ENABLED",
			"Target": map[string]any{
				"Arn":   "arn:aws:lambda:us-east-1:111111111111:function:fn",
				"Input": input,
			},
		})
		return b
	}

	env.doSigned(t, "scheduler", http.MethodPost, "/schedules/once", map[string]string{"Content-Type": "application/json"}, makeBody("at(2026-12-20T12:00:00)", `{"v":1}`))
	bm.TickSchedules(context.Background(), env.sid, now.Add(time.Second))
	if calls != 1 {
		t.Fatalf("expected 1 one-shot fire, got %d", calls)
	}

	// UpdateSchedule with SAME expression preserves firedOnce -> does not re-fire.
	env.doSigned(t, "scheduler", http.MethodPut, "/schedules/once", map[string]string{"Content-Type": "application/json"}, makeBody("at(2026-12-20T12:00:00)", `{"v":2}`))
	bm.TickSchedules(context.Background(), env.sid, now.Add(2*time.Second))
	if calls != 1 {
		t.Fatalf("expected UpdateSchedule with unchanged expr to preserve firedOnce, got %d calls", calls)
	}

	// UpdateSchedule with NEW expression resets firedOnce -> fires again.
	env.doSigned(t, "scheduler", http.MethodPut, "/schedules/once", map[string]string{"Content-Type": "application/json"}, makeBody("at(2026-12-20T12:00:01)", `{"v":3}`))
	bm.TickSchedules(context.Background(), env.sid, now.Add(3*time.Second))
	if calls != 2 {
		t.Fatalf("expected UpdateSchedule with changed expr to reset firedOnce, got %d calls", calls)
	}
}

func TestGatewayRespHeaderIsolationPerHook(t *testing.T) {
	stub := funcServiceHandler(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
		w.Header().Set("X-Test", "original")
		w.WriteHeader(http.StatusOK)
		return true
	})
	env := newBridgeTestEnv(t, map[string]gateway.ServiceHandler{"events": stub})

	var secondSaw string
	env.gw.AddPostResponseHookFull(func(ev gateway.PostResponseEvent) {
		ev.RespHeader.Set("X-Test", "mutated")
	})
	env.gw.AddPostResponseHookFull(func(ev gateway.PostResponseEvent) {
		secondSaw = ev.RespHeader.Get("X-Test")
	})
	env.doSigned(t, "events", http.MethodPost, "/", map[string]string{
		"Content-Type": "application/x-amz-json-1.1",
		"X-Amz-Target": "AWSEvents.ListRules",
	}, []byte(`{}`))
	if secondSaw != "original" {
		t.Fatalf("expected per-hook cloned RespHeader, second hook saw %q", secondSaw)
	}
}

func TestBridgeMetricsNormalizationAndAlarmEdgeCases(t *testing.T) {
	bm := NewManager(Config{})
	// Lambda ARN with alias should normalize to bare function name.
	bm.handleMetricsPostResponse(gateway.PostResponseEvent{
		SessionID: "s1", AccountID: "111111111111", Region: "us-east-1",
		Service: "lambda", Operation: "Invoke", Status: 200,
		Request: httptest.NewRequest(http.MethodPost, "/2015-03-31/functions/arn%3Aaws%3Alambda%3Aus-east-1%3A111111111111%3Afunction%3Amy-fn%3Alive/invocations", nil),
	})
	// SQS form-urlencoded SendMessage body.
	form := url.Values{"Action": {"SendMessage"}, "QueueUrl": {"https://sqs.us-east-1.amazonaws.com/111111111111/jobs"}}
	bm.handleMetricsPostResponse(gateway.PostResponseEvent{
		SessionID: "s1", AccountID: "111111111111", Region: "us-east-1",
		Service: "sqs", Operation: "SendMessage", Status: 200,
		ReqBody: []byte(form.Encode()),
	})

	bm.mu.Lock()
	lPts := bm.metricsBuf[metricBufKey("s1", "111111111111", "us-east-1", "AWS/Lambda")]
	sPts := bm.metricsBuf[metricBufKey("s1", "111111111111", "us-east-1", "AWS/SQS")]
	bm.mu.Unlock()
	if len(lPts) == 0 || len(lPts[0].Dimensions) == 0 || lPts[0].Dimensions[0].Value != "my-fn" {
		t.Fatalf("expected normalized Lambda FunctionName=my-fn, got %+v", lPts)
	}
	if len(sPts) != 1 || len(sPts[0].Dimensions) == 0 || sPts[0].Dimensions[0].Value != "jobs" {
		t.Fatalf("expected SQS QueueName=jobs from form body, got %+v", sPts)
	}

	// Unknown Statistic / ComparisonOperator must not transition to OK.
	if _, _, changed := evaluateAlarmState(cwMetricAlarm{StateValue: "ALARM", Statistic: "p99", ComparisonOperator: "GreaterThanThreshold", Threshold: 1}, []cwDatapoint{{Sum: ptrFloat(10)}}); changed {
		t.Fatal("expected unknown statistic to skip transition")
	}
	if _, _, changed := evaluateAlarmState(cwMetricAlarm{StateValue: "ALARM", Statistic: "Sum", ComparisonOperator: "GreaterThanUpperThreshold", Threshold: 1}, []cwDatapoint{{Sum: ptrFloat(10)}}); changed {
		t.Fatal("expected unsupported comparison operator to skip transition")
	}
	// Partial window with treatMissing=ignore retains state.
	if _, _, changed := evaluateAlarmState(cwMetricAlarm{
		StateValue: "ALARM", Statistic: "Sum", ComparisonOperator: "GreaterThanThreshold",
		EvaluationPeriods: 3, Threshold: 10, TreatMissingData: "ignore",
	}, []cwDatapoint{{Sum: ptrFloat(1)}}); changed {
		t.Fatal("expected partial window with ignore to retain ALARM state")
	}
	// Latest evalPeriods points are used when more datapoints are returned.
	next, _, changed := evaluateAlarmState(cwMetricAlarm{
		StateValue: "OK", Statistic: "Sum", ComparisonOperator: "GreaterThanThreshold",
		EvaluationPeriods: 1, Threshold: 10,
	}, []cwDatapoint{
		{Timestamp: float64(200), Sum: ptrFloat(50)},
		{Timestamp: float64(100), Sum: ptrFloat(1)},
	})
	if !changed || next != "ALARM" {
		t.Fatalf("expected latest datapoint (ts=200, Sum=50) to trigger ALARM, got next=%s changed=%v", next, changed)
	}
}

func ptrFloat(v float64) *float64 { return &v }
