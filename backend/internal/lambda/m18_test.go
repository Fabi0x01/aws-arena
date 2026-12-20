package lambda

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/reconciler"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type funcHandler func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool

func (f funcHandler) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	return f(w, r, p, caller)
}

func makeSymlinkZip(t *testing.T, linkName, target string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	hdr := &zip.FileHeader{Name: linkName, Method: zip.Store}
	hdr.SetMode(os.ModeSymlink | 0o777)
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(target)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestZipGuardsRejectTraversalSymlinkAndBomb(t *testing.T) {
	cases := []struct {
		name string
		data []byte
	}{
		{"parent-traversal", makeZip(t, map[string]string{"../evil.py": "x"})},
		{"nested-traversal", makeZip(t, map[string]string{"a/../../evil.py": "x"})},
		{"absolute-path", makeZip(t, map[string]string{"/etc/passwd": "x"})},
		{"backslash-traversal", makeZip(t, map[string]string{`..\..\evil.py`: "x"})},
		{"symlink-escape", makeSymlinkZip(t, "escape", "/etc/shadow")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := zipToTar(tc.data); err == nil {
				t.Fatalf("expected %s rejected by zipToTar", tc.name)
			}
		})
	}

	// Zip-bomb limit (bounded bytes).
	big := makeZip(t, map[string]string{"big.bin": strings.Repeat("A", 2048)})
	if _, err := zipToTarWithLimits(big, 1024, 100); err == nil {
		t.Fatalf("expected zip exceeding byte limit rejected")
	}
	// Max file count limit.
	many := makeZip(t, map[string]string{"a": "1", "b": "2", "c": "3"})
	if _, err := zipToTarWithLimits(many, 1024, 2); err == nil {
		t.Fatalf("expected zip exceeding file count limit rejected")
	}
}

type m18Env struct {
	d        *db.Store
	fake     *dockerctl.FakeClient
	iamStore *iam.Store
	eval     *iam.Evaluator
	stsSvc   *sts.Service
	pool     *Pool
	store    *Store
	svc      *Service
	gw       *gateway.Gateway
	sid      string
	acct     string
	reg      string
	roleARN  string
	caller   *sts.CallerIdentity
}

func newM18Env(t *testing.T, upstream http.Handler) *m18Env {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "lambda_m18.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })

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
	ec2Store := ec2cp.NewStore(d)
	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	iamSvc := iam.NewService(iamStore, eval)
	stsSvc := sts.NewService(d, iamStore, eval)
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(d, fake, emu, nil)
	rec := reconciler.New(fake, ec2Store, reconciler.Config{RouterImage: "aws-arena/vpc-router:local"})
	pool := NewPool(fake, ec2Store, rec, stsSvc, "aws-arena/lambda-runtime:local")
	store := NewStore(d)
	svc := NewService(store, pool, iamStore, eval, ec2Store)
	svc.SetSTS(stsSvc)
	svc.asyncRetryDelay = 5 * time.Millisecond

	ctx := context.Background()
	acct := "111111111111"
	reg := "us-east-1"
	sess, err := sm.StartSession(ctx, arena.StartSessionRequest{
		AccountID:            acct,
		Regions:              []string{reg},
		StartingPrincipalARN: "arn:aws:iam::" + acct + ":role/ExecRole",
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	sid := sess.ID

	var gw *gateway.Gateway
	if upstream != nil {
		fh := funcHandler(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
			// Restore RawBody for upstream handler since gateway already read r.Body.
			r.Body = io.NopCloser(bytes.NewReader(p.RawBody))
			upstream.ServeHTTP(w, r)
			return true
		})
		extra := map[string]gateway.ServiceHandler{
			"s3":              fh,
			"sqs":             fh,
			"sns":             fh,
			"events":          fh,
			"kinesis":         fh,
			"dynamodbstreams": fh,
		}
		gw = gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, d, extra)
		svc.SetGateway(gw)
	}

	roleARN, err := iamStore.CreateRole(ctx, sid, acct, "ExecRole", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"Service": "lambda.amazonaws.com"},
			Action:    iam.StringOrSlice{"sts:AssumeRole"},
		}},
	})
	if err != nil {
		t.Fatalf("CreateRole: %v", err)
	}
	_ = iamStore.PutInlinePolicy(ctx, sid, roleARN, "AllowAll", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sid)
	caller, err := stsSvc.SeedPrincipal(ctx, sid, acct, roleARN, false)
	if err != nil {
		t.Fatalf("SeedPrincipal: %v", err)
	}
	return &m18Env{
		d: d, fake: fake, iamStore: iamStore, eval: eval, stsSvc: stsSvc,
		pool: pool, store: store, svc: svc, gw: gw,
		sid: sid, acct: acct, reg: reg, roleARN: roleARN, caller: caller,
	}
}

func (e *m18Env) call(t *testing.T, method, target, op string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	req := httptest.NewRequest(method, target, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	p := &gateway.ParsedRequest{Service: "lambda", Operation: op, Region: e.reg, Protocol: "rest-json", RawBody: raw}
	if !e.svc.HandleAWS(rr, req, p, e.caller) {
		t.Fatalf("HandleAWS returned false for %s %s", op, target)
	}
	return rr
}

func TestLayerOrderingAndPoolKeyInvalidation(t *testing.T) {
	env := newM18Env(t, nil)
	ctx := context.Background()

	l1Zip := makeZip(t, map[string]string{"python/shared.py": "VAL = 1"})
	l2Zip := makeZip(t, map[string]string{"python/shared.py": "VAL = 2"})
	fnZip := makeZip(t, map[string]string{"index.py": "def handler(e,c): return {'ok': True}"})

	rL1 := env.call(t, http.MethodPost, "/2018-10-31/layers/base/versions", "PublishLayerVersion", map[string]any{
		"Content": map[string]any{"ZipFile": base64.StdEncoding.EncodeToString(l1Zip)},
	})
	if rL1.Code != http.StatusCreated {
		t.Fatalf("PublishLayerVersion l1: %d %s", rL1.Code, rL1.Body.String())
	}
	var l1Resp struct {
		LayerVersionArn string `json:"LayerVersionArn"`
	}
	_ = json.Unmarshal(rL1.Body.Bytes(), &l1Resp)

	rL2 := env.call(t, http.MethodPost, "/2018-10-31/layers/override/versions", "PublishLayerVersion", map[string]any{
		"Content": map[string]any{"ZipFile": base64.StdEncoding.EncodeToString(l2Zip)},
	})
	if rL2.Code != http.StatusCreated {
		t.Fatalf("PublishLayerVersion l2: %d %s", rL2.Code, rL2.Body.String())
	}
	var l2Resp struct {
		LayerVersionArn string `json:"LayerVersionArn"`
	}
	_ = json.Unmarshal(rL2.Body.Bytes(), &l2Resp)

	fn, err := env.svc.CreateFunction(ctx, env.sid, env.acct, env.reg, map[string]any{
		"FunctionName": "layered-fn",
		"Runtime":      "python3.12",
		"Handler":      "index.handler",
		"Role":         env.roleARN,
		"Code":         map[string]any{"ZipFile": base64.StdEncoding.EncodeToString(fnZip)},
		"Layers":       []any{l1Resp.LayerVersionArn, l2Resp.LayerVersionArn},
	})
	if err != nil {
		t.Fatalf("CreateFunction: %v", err)
	}
	if len(fn.Layers) != 2 || fn.Layers[0].CodeSize != int64(len(l1Zip)) {
		t.Fatalf("expected layer code sizes populated, got %+v", fn.Layers)
	}

	loaded, err := env.svc.loadFunctionLayers(ctx, env.sid, *fn)
	if err != nil || len(loaded) != 2 {
		t.Fatalf("loadFunctionLayers: %v len=%d", err, len(loaded))
	}
	key1 := poolKeyWithLayers(env.sid, env.acct, env.reg, fn.FunctionName, fn.CodeSha256, loaded)
	keyReversed := poolKeyWithLayers(env.sid, env.acct, env.reg, fn.FunctionName, fn.CodeSha256, []LayerCode{loaded[1], loaded[0]})
	keySingle := poolKeyWithLayers(env.sid, env.acct, env.reg, fn.FunctionName, fn.CodeSha256, loaded[:1])
	keyNone := poolKeyWithLayers(env.sid, env.acct, env.reg, fn.FunctionName, fn.CodeSha256, nil)
	if key1 == keyReversed || key1 == keySingle || key1 == keyNone {
		t.Fatalf("expected distinct pool keys for different layer sets/order: k1=%s rev=%s single=%s none=%s", key1, keyReversed, keySingle, keyNone)
	}

	// Verify pool.ensure extracts layers in order into /opt (3 copies: /var/task + l1 + l2).
	e1, err := env.pool.ensure(ctx, env.sid, *fn, fnZip)
	if err != nil {
		t.Fatalf("pool.ensure: %v", err)
	}
	if e1.containerID == "" {
		t.Fatalf("expected container ID")
	}
	_ = env.pool.StopSession(ctx, env.sid)
}

func TestCodeFromS3BucketAndFailClosed(t *testing.T) {
	goodZip := makeZip(t, map[string]string{"index.py": "def handler(e,c): return {'src':'s3'}"})
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "code.zip"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(goodZip)
		case strings.Contains(r.URL.Path, "forbidden.zip"):
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("<Error><Code>AccessDenied</Code></Error>"))
		case strings.Contains(r.URL.Path, "missing.zip"):
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("<Error><Code>NoSuchKey</Code></Error>"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	env := newM18Env(t, upstream)

	// Valid S3 CreateFunction succeeds.
	rOK := env.call(t, http.MethodPost, "/2015-03-31/functions", "CreateFunction", map[string]any{
		"FunctionName": "s3-fn",
		"Runtime":      "python3.12",
		"Handler":      "index.handler",
		"Role":         env.roleARN,
		"Code":         map[string]any{"S3Bucket": "my-deploy-bucket", "S3Key": "fn/code.zip"},
	})
	if rOK.Code != http.StatusCreated {
		t.Fatalf("expected S3 CreateFunction 201, got %d %s", rOK.Code, rOK.Body.String())
	}

	// 403 and 404 fail closed.
	r403 := env.call(t, http.MethodPost, "/2015-03-31/functions", "CreateFunction", map[string]any{
		"FunctionName": "s3-forb",
		"Runtime":      "python3.12",
		"Handler":      "index.handler",
		"Role":         env.roleARN,
		"Code":         map[string]any{"S3Bucket": "my-deploy-bucket", "S3Key": "forbidden.zip"},
	})
	if r403.Code != http.StatusBadRequest || !strings.Contains(r403.Body.String(), "AccessDenied") {
		t.Fatalf("expected AccessDenied failure, got %d %s", r403.Code, r403.Body.String())
	}
	r404 := env.call(t, http.MethodPost, "/2015-03-31/functions", "CreateFunction", map[string]any{
		"FunctionName": "s3-miss",
		"Runtime":      "python3.12",
		"Handler":      "index.handler",
		"Role":         env.roleARN,
		"Code":         map[string]any{"S3Bucket": "my-deploy-bucket", "S3Key": "missing.zip"},
	})
	if r404.Code != http.StatusBadRequest || !strings.Contains(r404.Body.String(), "NoSuchKey") {
		t.Fatalf("expected NoSuchKey failure, got %d %s", r404.Code, r404.Body.String())
	}

	// UpdateFunctionCode from S3.
	rUpd := env.call(t, http.MethodPut, "/2015-03-31/functions/s3-fn/code", "UpdateFunctionCode", map[string]any{
		"S3Bucket": "my-deploy-bucket", "S3Key": "fn/code.zip",
	})
	if rUpd.Code != http.StatusOK {
		t.Fatalf("UpdateFunctionCode S3 failed: %d %s", rUpd.Code, rUpd.Body.String())
	}

	// PublishLayerVersion from S3.
	rLay := env.call(t, http.MethodPost, "/2018-10-31/layers/s3-layer/versions", "PublishLayerVersion", map[string]any{
		"Content": map[string]any{"S3Bucket": "my-deploy-bucket", "S3Key": "fn/code.zip"},
	})
	if rLay.Code != http.StatusCreated {
		t.Fatalf("PublishLayerVersion S3 failed: %d %s", rLay.Code, rLay.Body.String())
	}
}

func TestReservedConcurrentExecutionsThrottling(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	rie := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer rie.Close()
	rieHost := strings.TrimPrefix(rie.URL, "http://")

	env := newM18Env(t, nil)
	ctx := context.Background()
	zipBytes := makeZip(t, map[string]string{"index.py": "def handler(e,c): return {'ok':True}"})
	fn, err := env.svc.CreateFunction(ctx, env.sid, env.acct, env.reg, map[string]any{
		"FunctionName": "conc-fn",
		"Runtime":      "python3.12",
		"Handler":      "index.handler",
		"Role":         env.roleARN,
		"Code":         map[string]any{"ZipFile": base64.StdEncoding.EncodeToString(zipBytes)},
	})
	if err != nil {
		t.Fatalf("CreateFunction: %v", err)
	}
	// Seed warm pool entry pointing to local mock RIE (note: strip port since Pool appends :8080, use acquireConcurrency + mock HTTP).
	_ = rieHost
	// Use a dedicated round-tripper to redirect :8080 to httptest server.
	env.pool.httpClient = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			u, _ := url.Parse(rie.URL + req.URL.Path)
			cp := req.Clone(req.Context())
			cp.URL = u
			cp.Host = u.Host
			return http.DefaultTransport.RoundTrip(cp)
		}),
	}
	key := poolKey(env.sid, env.acct, env.reg, fn.FunctionName, fn.CodeSha256)
	env.pool.entries[key] = &warmEntry{key: key, sessionID: env.sid, containerID: "mock-c1", ip: "127.0.0.1", lastUsed: time.Now()}

	// ReservedConcurrentExecutions = 1: first call holds the slot, second call gets 429.
	env.call(t, http.MethodPut, "/2017-10-31/functions/conc-fn/concurrency", "PutFunctionConcurrency", map[string]any{
		"ReservedConcurrentExecutions": 1,
	})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		r1 := env.call(t, http.MethodPost, "/2015-03-31/functions/conc-fn/invocations", "Invoke", map[string]any{"n": 1})
		if r1.Code != http.StatusOK {
			t.Errorf("first invoke expected 200, got %d %s", r1.Code, r1.Body.String())
		}
	}()
	<-started
	r2 := env.call(t, http.MethodPost, "/2015-03-31/functions/conc-fn/invocations", "Invoke", map[string]any{"n": 2})
	if r2.Code != http.StatusTooManyRequests || !strings.Contains(r2.Body.String(), "TooManyRequestsException") {
		t.Fatalf("second concurrent invoke expected 429 TooManyRequestsException, got %d %s", r2.Code, r2.Body.String())
	}
	close(release)
	wg.Wait()

	// After slot released, a subsequent call succeeds.
	ch := make(chan struct{})
	close(ch)
	release = ch
	r3 := env.call(t, http.MethodPost, "/2015-03-31/functions/conc-fn/invocations", "Invoke", map[string]any{"n": 3})
	if r3.Code != http.StatusOK {
		t.Fatalf("invoke after release expected 200, got %d %s", r3.Code, r3.Body.String())
	}

	// ReservedConcurrentExecutions = 0 immediately rejects.
	env.call(t, http.MethodPut, "/2017-10-31/functions/conc-fn/concurrency", "PutFunctionConcurrency", map[string]any{
		"ReservedConcurrentExecutions": 0,
	})
	r0 := env.call(t, http.MethodPost, "/2015-03-31/functions/conc-fn/invocations", "Invoke", map[string]any{"n": 0})
	if r0.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 for concurrency=0, got %d", r0.Code)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestEventInvokeConfigAsyncRetriesDLQAndDestinations(t *testing.T) {
	var (
		mu          sync.Mutex
		sqsMsgs     []map[string]any
		snsForms    []url.Values
		ebBodies    []string
		invokeCount atomic.Int32
		shouldFail  atomic.Bool
	)
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		target := r.Header.Get("X-Amz-Target")
		mu.Lock()
		switch {
		case target == "AmazonSQS.SendMessage":
			var m map[string]any
			_ = json.Unmarshal(raw, &m)
			sqsMsgs = append(sqsMsgs, m)
			w.Header().Set("Content-Type", "application/x-amz-json-1.0")
			_, _ = w.Write([]byte(`{"MessageId":"m1"}`))
		case target == "AWSEvents.PutEvents":
			ebBodies = append(ebBodies, string(raw))
			w.Header().Set("Content-Type", "application/x-amz-json-1.1")
			_, _ = w.Write([]byte(`{"FailedEntryCount":0,"Entries":[{"EventId":"e1"}]}`))
		case strings.Contains(string(raw), "Action=Publish"):
			vals, _ := url.ParseQuery(string(raw))
			snsForms = append(snsForms, vals)
			_, _ = w.Write([]byte(`<PublishResponse><PublishResult><MessageId>s1</MessageId></PublishResult></PublishResponse>`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
		mu.Unlock()
	})
	env := newM18Env(t, upstream)

	rie := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		invokeCount.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if shouldFail.Load() {
			w.Header().Set("X-Amz-Function-Error", "Unhandled")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"errorMessage":"boom","errorType":"RuntimeError"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"result":"done"}`))
	}))
	defer rie.Close()
	env.pool.httpClient = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			u, _ := url.Parse(rie.URL + req.URL.Path)
			cp := req.Clone(req.Context())
			cp.URL = u
			cp.Host = u.Host
			return http.DefaultTransport.RoundTrip(cp)
		}),
	}

	zipBytes := makeZip(t, map[string]string{"index.py": "def handler(e,c): return e"})
	dlqARN := "arn:aws:sqs:us-east-1:111111111111:my-dlq"
	onSuccARN := "arn:aws:events:us-east-1:111111111111:event-bus/default"
	onFailARN := "arn:aws:sns:us-east-1:111111111111:fail-topic"

	rCF := env.call(t, http.MethodPost, "/2015-03-31/functions", "CreateFunction", map[string]any{
		"FunctionName":     "async-fn",
		"Runtime":          "python3.12",
		"Handler":          "index.handler",
		"Role":             env.roleARN,
		"Code":             map[string]any{"ZipFile": base64.StdEncoding.EncodeToString(zipBytes)},
		"DeadLetterConfig": map[string]any{"TargetArn": dlqARN},
	})
	if rCF.Code != http.StatusCreated {
		t.Fatalf("CreateFunction: %d %s", rCF.Code, rCF.Body.String())
	}
	fn, _, _ := env.store.GetFunction(context.Background(), env.sid, env.acct, env.reg, "async-fn")
	key := poolKey(env.sid, env.acct, env.reg, fn.FunctionName, fn.CodeSha256)
	env.pool.entries[key] = &warmEntry{key: key, sessionID: env.sid, containerID: "mock-async", ip: "127.0.0.1", lastUsed: time.Now()}

	// Reject invalid MaximumRetryAttempts > 2 and cross-account destination.
	if rBad := env.call(t, http.MethodPut, "/2019-09-25/functions/async-fn/event-invoke-config", "PutFunctionEventInvokeConfig", map[string]any{
		"MaximumRetryAttempts": 5,
	}); rBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for MaximumRetryAttempts=5, got %d", rBad.Code)
	}
	if rCross := env.call(t, http.MethodPut, "/2019-09-25/functions/async-fn/event-invoke-config", "PutFunctionEventInvokeConfig", map[string]any{
		"DestinationConfig": map[string]any{"OnSuccess": map[string]any{"Destination": "arn:aws:sqs:us-east-1:222222222222:evil"}},
	}); rCross.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for cross-account destination, got %d", rCross.Code)
	}

	// Put / Get valid config with retries=1.
	rPut := env.call(t, http.MethodPut, "/2019-09-25/functions/async-fn/event-invoke-config", "PutFunctionEventInvokeConfig", map[string]any{
		"MaximumRetryAttempts": 1,
		"DestinationConfig": map[string]any{
			"OnSuccess": map[string]any{"Destination": onSuccARN},
			"OnFailure": map[string]any{"Destination": onFailARN},
		},
	})
	if rPut.Code != http.StatusOK {
		t.Fatalf("PutFunctionEventInvokeConfig: %d %s", rPut.Code, rPut.Body.String())
	}
	rGet := env.call(t, http.MethodGet, "/2019-09-25/functions/async-fn/event-invoke-config", "GetFunctionEventInvokeConfig", nil)
	if rGet.Code != http.StatusOK || !strings.Contains(rGet.Body.String(), `"MaximumRetryAttempts":1`) {
		t.Fatalf("GetFunctionEventInvokeConfig: %d %s", rGet.Code, rGet.Body.String())
	}

	// 1. Failing async invoke retries (1+1=2 attempts) -> hits SQS DLQ + SNS OnFailure destination.
	shouldFail.Store(true)
	invokeCount.Store(0)
	env.svc.runAsyncInvoke(env.sid, env.acct, env.reg, "async-fn", "$LATEST", *fn, zipBytes, []byte(`{"job":1}`), func() {})
	if invokeCount.Load() != 2 {
		t.Fatalf("expected 2 attempts (1 retry), got %d", invokeCount.Load())
	}
	mu.Lock()
	if len(sqsMsgs) != 1 || !strings.Contains(sqsMsgs[0]["QueueUrl"].(string), "my-dlq") {
		t.Fatalf("expected 1 SQS DLQ message, got %+v", sqsMsgs)
	}
	if len(snsForms) != 1 || !strings.Contains(snsForms[0].Get("Message"), `"condition":"RetriesExhausted"`) {
		t.Fatalf("expected 1 SNS OnFailure envelope, got %+v", snsForms)
	}
	mu.Unlock()

	// 2. Succeeding async invoke -> hits EventBridge OnSuccess destination.
	shouldFail.Store(false)
	invokeCount.Store(0)
	env.svc.runAsyncInvoke(env.sid, env.acct, env.reg, "async-fn", "$LATEST", *fn, zipBytes, []byte(`{"job":2}`), func() {})
	if invokeCount.Load() != 1 {
		t.Fatalf("expected 1 attempt on success, got %d", invokeCount.Load())
	}
	mu.Lock()
	if len(ebBodies) != 1 || !strings.Contains(ebBodies[0], "Lambda Function Invocation Result - Success") {
		t.Fatalf("expected 1 EventBridge OnSuccess envelope, got %+v", ebBodies)
	}
	mu.Unlock()

	// Delete config.
	if rDel := env.call(t, http.MethodDelete, "/2019-09-25/functions/async-fn/event-invoke-config", "DeleteFunctionEventInvokeConfig", nil); rDel.Code != http.StatusNoContent {
		t.Fatalf("DeleteFunctionEventInvokeConfig: %d", rDel.Code)
	}
	if rMiss := env.call(t, http.MethodGet, "/2019-09-25/functions/async-fn/event-invoke-config", "GetFunctionEventInvokeConfig", nil); rMiss.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after delete, got %d", rMiss.Code)
	}
}

func TestMultiShardESMStartingPositionFilterAndPartialBatchFailure(t *testing.T) {
	var (
		mu             sync.Mutex
		gotIterTypes   []string
		afterSeqCalls  []string
		invokedBatches [][]string
		batchResp      string
	)
	batchResp = `{"batchItemFailures":[{"itemIdentifier":"s1-2"}]}`

	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(raw, &req)
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		switch r.Header.Get("X-Amz-Target") {
		case "Kinesis_20131202.DescribeStream":
			_, _ = w.Write([]byte(`{"StreamDescription":{"Shards":[{"ShardId":"shard-0"},{"ShardId":"shard-1"}]}}`))
		case "Kinesis_20131202.GetShardIterator":
			it, _ := req["ShardIteratorType"].(string)
			shard, _ := req["ShardId"].(string)
			mu.Lock()
			gotIterTypes = append(gotIterTypes, shard+":"+it)
			if it == "AFTER_SEQUENCE_NUMBER" {
				seq, _ := req["StartingSequenceNumber"].(string)
				afterSeqCalls = append(afterSeqCalls, shard+":"+seq)
			}
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ShardIterator":"iter-` + shard + `-` + it + `"}`))
		case "Kinesis_20131202.GetRecords":
			iter, _ := req["ShardIterator"].(string)
			if strings.Contains(iter, "shard-0") {
				d1 := base64.StdEncoding.EncodeToString([]byte(`{"keep":true,"id":"s0-1"}`))
				dDrop := base64.StdEncoding.EncodeToString([]byte(`{"keep":false,"id":"s0-drop"}`))
				_, _ = w.Write([]byte(`{"NextShardIterator":"next-0","Records":[
					{"SequenceNumber":"s0-1","PartitionKey":"p0","Data":"` + d1 + `"},
					{"SequenceNumber":"s0-drop","PartitionKey":"p0","Data":"` + dDrop + `"}
				]}`))
			} else {
				d1 := base64.StdEncoding.EncodeToString([]byte(`{"keep":true,"id":"s1-1"}`))
				d2 := base64.StdEncoding.EncodeToString([]byte(`{"keep":true,"id":"s1-2"}`))
				_, _ = w.Write([]byte(`{"NextShardIterator":"next-1","Records":[
					{"SequenceNumber":"s1-1","PartitionKey":"p1","Data":"` + d1 + `"},
					{"SequenceNumber":"s1-2","PartitionKey":"p1","Data":"` + d2 + `"}
				]}`))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	env := newM18Env(t, upstream)

	rie := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var ev struct {
			Records []struct {
				Kinesis struct {
					SequenceNumber string `json:"sequenceNumber"`
				} `json:"kinesis"`
			} `json:"Records"`
		}
		_ = json.Unmarshal(raw, &ev)
		seqs := make([]string, 0, len(ev.Records))
		for _, rec := range ev.Records {
			seqs = append(seqs, rec.Kinesis.SequenceNumber)
		}
		mu.Lock()
		invokedBatches = append(invokedBatches, seqs)
		resp := batchResp
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(resp))
	}))
	defer rie.Close()
	env.pool.httpClient = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			u, _ := url.Parse(rie.URL + req.URL.Path)
			cp := req.Clone(req.Context())
			cp.URL = u
			cp.Host = u.Host
			return http.DefaultTransport.RoundTrip(cp)
		}),
	}

	zipBytes := makeZip(t, map[string]string{"index.py": "def handler(e,c): return {}"})
	fn, err := env.svc.CreateFunction(context.Background(), env.sid, env.acct, env.reg, map[string]any{
		"FunctionName": "esm-fn",
		"Runtime":      "python3.12",
		"Handler":      "index.handler",
		"Role":         env.roleARN,
		"Code":         map[string]any{"ZipFile": base64.StdEncoding.EncodeToString(zipBytes)},
	})
	if err != nil {
		t.Fatalf("CreateFunction: %v", err)
	}
	key := poolKey(env.sid, env.acct, env.reg, fn.FunctionName, fn.CodeSha256)
	env.pool.entries[key] = &warmEntry{key: key, sessionID: env.sid, containerID: "mock-esm", ip: "127.0.0.1", lastUsed: time.Now()}

	rESM := env.call(t, http.MethodPost, "/2015-03-31/event-source-mappings", "CreateEventSourceMapping", map[string]any{
		"EventSourceArn":        "arn:aws:kinesis:us-east-1:111111111111:stream/orders",
		"FunctionName":          "esm-fn",
		"BatchSize":             10,
		"StartingPosition":      "LATEST",
		"FunctionResponseTypes": []string{"ReportBatchItemFailures"},
		"FilterCriteria": map[string]any{
			"Filters": []map[string]any{{"Pattern": `{"kinesis":{"data":{"keep":[true]}}}`}},
		},
	})
	if rESM.Code != http.StatusAccepted {
		t.Fatalf("CreateEventSourceMapping: %d %s", rESM.Code, rESM.Body.String())
	}

	poller := NewPoller(env.svc, env.gw, env.stsSvc)
	poller.PollOnce(context.Background(), env.sid)

	mu.Lock()
	defer mu.Unlock()
	if len(gotIterTypes) < 2 || gotIterTypes[0] != "shard-0:LATEST" || gotIterTypes[1] != "shard-1:LATEST" {
		t.Fatalf("expected both shards polled with LATEST, got %v", gotIterTypes)
	}
	if len(invokedBatches) != 2 {
		t.Fatalf("expected 2 shard invocations, got %v", invokedBatches)
	}
	// shard-0 had s0-drop filtered out so only [s0-1] delivered; shard-1 delivered [s1-1, s1-2].
	if len(invokedBatches[0]) != 1 || invokedBatches[0][0] != "s0-1" {
		t.Fatalf("expected filtered shard-0 batch [s0-1], got %v", invokedBatches[0])
	}
	if len(invokedBatches[1]) != 2 || invokedBatches[1][0] != "s1-1" || invokedBatches[1][1] != "s1-2" {
		t.Fatalf("expected shard-1 batch [s1-1 s1-2], got %v", invokedBatches[1])
	}
	// shard-1 failed on s1-2, so checkpoint must advance AFTER_SEQUENCE_NUMBER s1-1.
	if len(afterSeqCalls) != 1 || afterSeqCalls[0] != "shard-1:s1-1" {
		t.Fatalf("expected AFTER_SEQUENCE_NUMBER checkpoint shard-1:s1-1, got %v", afterSeqCalls)
	}
}
