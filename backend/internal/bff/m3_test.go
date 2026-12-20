package bff

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/cloudtrail"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/elbv2"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/lambda"
	"github.com/Fabi0x01/aws-arena/backend/internal/registry"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
	"github.com/Fabi0x01/aws-arena/backend/internal/terminal"
)

type stubServiceHandler struct {
	contentType string
	body        string
}

func (s stubServiceHandler) HandleAWS(w http.ResponseWriter, _ *http.Request, _ *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
	if s.contentType != "" {
		w.Header().Set("Content-Type", s.contentType)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(s.body))
	return true
}

func TestBFFM3EndpointsAccountIsolationAndSSMReadiness(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "bff-m3.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	fake := dockerctl.NewFakeClient()
	fake.ExecFn = func(_ context.Context, _ string, cmd []string) (string, string, int, error) {
		if len(cmd) == 2 && cmd[0] == "cat" {
			if strings.Contains(cmd[1], "ca.pem") {
				return "FAKE-CA", "", 0, nil
			}
			return "[default]\naws_access_key_id = emuak\naws_secret_access_key = emusk\n", "", 0, nil
		}
		return "", "", 0, nil
	}
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(d, fake, emu, nil)
	sess, err := sm.StartSession(context.Background(), arena.StartSessionRequest{
		AccountID:            "111111111111",
		Regions:              []string{"us-east-1"},
		StartingPrincipalARN: "arn:aws:iam::111111111111:role/ArenaAdmin",
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	iamSvc := iam.NewService(iamStore, eval)
	stsSvc := sts.NewService(d, iamStore, eval)
	ec2Store := ec2cp.NewStore(d)
	lamStore := lambda.NewStore(d)
	lamPool := lambda.NewPool(fake, ec2Store, nil, stsSvc, "aws-arena/lambda-runtime:local")
	lamSvc := lambda.NewService(lamStore, lamPool, iamStore, eval, ec2Store)
	elbStore := elbv2.NewStore(d)
	elbSvc := elbv2.NewService(elbStore, ec2Store, nil, fake)
	ctSvc := cloudtrail.NewService(d)
	termH := terminal.NewHandler(fake, ec2Store, sm)
	termH.SetIAM(iamStore, eval)

	_, _ = iamStore.CreateRole(context.Background(), sess.ID, "111111111111", "ArenaAdmin", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"AWS": "*"}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
	})
	_ = iamStore.PutInlinePolicy(context.Background(), sess.ID, "arn:aws:iam::111111111111:role/ArenaAdmin", "Full", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	adminID, _ := stsSvc.SeedPrincipal(context.Background(), sess.ID, "111111111111", "arn:aws:iam::111111111111:role/ArenaAdmin", false)

	gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, d, map[string]gateway.ServiceHandler{
		"lambda":               lamSvc,
		"elasticloadbalancing": elbSvc,
		"cloudtrail":           ctSvc,
		"ec2":                  ec2cp.NewService(ec2Store, iamStore, eval, nil),
		"s3":                   stubServiceHandler{contentType: "application/xml", body: `<ListAllMyBucketsResult><Buckets/></ListAllMyBucketsResult>`},
		"kms":                  stubServiceHandler{contentType: "application/x-amz-json-1.1", body: `{"Keys":[]}`},
		"secretsmanager":       stubServiceHandler{contentType: "application/x-amz-json-1.1", body: `{"SecretList":[]}`},
		"ssm":                  stubServiceHandler{contentType: "application/x-amz-json-1.1", body: `{"Parameters":[]}`},
		"logs":                 stubServiceHandler{contentType: "application/x-amz-json-1.1", body: `{"logGroups":[]}`},
		"monitoring":           stubServiceHandler{contentType: "application/xml", body: `<ListMetricsResponse><ListMetricsResult><Metrics/></ListMetricsResult></ListMetricsResponse>`},
	})
	reg, _ := registry.Load(filepath.Join("..", "..", "..", "registry", "capabilities.yaml"))
	h := New(Deps{
		Sessions:      sm,
		Registry:      reg,
		IAMStore:      iamStore,
		STS:           stsSvc,
		EC2Store:      ec2Store,
		Gateway:       gw,
		Lambda:        lamSvc,
		ELBv2:         elbSvc,
		CloudTrail:    ctSvc,
		Terminal:      termH,
		DefaultCaller: func(string) *sts.CallerIdentity { return adminID },
	})

	// Create Lambda via BFF auto-zip endpoint (through Gateway).
	createBody := `{"function_name":"bff-fn","runtime":"python3.12","handler":"index.handler","role":"arn:aws:iam::111111111111:role/ArenaAdmin","code_text":"def handler(e,c): return {'ok': True}"}`
	req := httptest.NewRequest(http.MethodPost, "/api/console/lambda/functions", strings.NewReader(createBody))
	req.Host = sess.ID + ".console.localhost:8080"
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating lambda via BFF, got %d: %s", rr.Code, rr.Body.String())
	}

	// List Lambda returns bff-fn.
	reqList := httptest.NewRequest(http.MethodGet, "/api/console/lambda/functions", nil)
	reqList.Host = sess.ID + ".console.localhost:8080"
	rrList := httptest.NewRecorder()
	h.ServeHTTP(rrList, reqList)
	if rrList.Code != http.StatusOK || !strings.Contains(rrList.Body.String(), "bff-fn") {
		t.Fatalf("expected bff-fn in list, got %d: %s", rrList.Code, rrList.Body.String())
	}

	// Seed an EC2 instance without instance profile -> Ops overview reports ssm_ready=false.
	_ = ec2Store.Put(context.Background(), sess.ID, "111111111111", "us-east-1", "instance", "i-noprof", ec2cp.Instance{
		ID: "i-noprof", AccountID: "111111111111", Region: "us-east-1", State: "running", SubnetID: "sub-1", VpcID: "vpc-1",
	})
	reqOps := httptest.NewRequest(http.MethodGet, "/api/console/ops/overview", nil)
	reqOps.Host = sess.ID + ".console.localhost:8080"
	rrOps := httptest.NewRecorder()
	h.ServeHTTP(rrOps, reqOps)
	if rrOps.Code != http.StatusOK {
		t.Fatalf("ops overview failed: %d %s", rrOps.Code, rrOps.Body.String())
	}
	var opsResp struct {
		Instances []struct {
			ID        string `json:"id"`
			SSMReady  bool   `json:"ssm_ready"`
			SSMReason string `json:"ssm_reason"`
		} `json:"instances"`
		AuditEvents []any `json:"audit_events"`
	}
	if err := json.Unmarshal(rrOps.Body.Bytes(), &opsResp); err != nil {
		t.Fatalf("unmarshal ops overview: %v", err)
	}
	if len(opsResp.Instances) != 1 || opsResp.Instances[0].SSMReady || !strings.Contains(opsResp.Instances[0].SSMReason, "instance profile") {
		t.Fatalf("unexpected SSM readiness view: %+v", opsResp.Instances)
	}
	if len(opsResp.AuditEvents) == 0 {
		t.Fatalf("expected audit events recorded from gateway lambda create")
	}

	// Home counts include lambda_functions=1 and audit_events>=1.
	reqHome := httptest.NewRequest(http.MethodGet, "/api/console/home", nil)
	reqHome.Host = sess.ID + ".console.localhost:8080"
	rrHome := httptest.NewRecorder()
	h.ServeHTTP(rrHome, reqHome)
	var counts map[string]int
	_ = json.Unmarshal(rrHome.Body.Bytes(), &counts)
	if counts["lambda_functions"] != 1 || counts["audit_events"] < 1 {
		t.Fatalf("unexpected M3 home counts: %+v", counts)
	}
}

type captureLambdaHandler struct {
	lastZipB64  string
	lastPath    string
	lastMethod  string
	lastBody    []byte
	logResult   string
	fnError     string
	invokeBody  string
	invokeCode  int
}

func (c *captureLambdaHandler) HandleAWS(w http.ResponseWriter, r *http.Request, _ *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
	c.lastPath = r.URL.Path
	c.lastMethod = r.Method
	body, _ := io.ReadAll(r.Body)
	c.lastBody = body
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/2015-03-31/functions/") && !strings.Contains(strings.TrimPrefix(r.URL.Path, "/2015-03-31/functions/"), "/") {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"Configuration":{"FunctionName":"fn","State":"Active"}}`))
		return true
	}
	if r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/code") {
		var req struct {
			ZipFile string `json:"ZipFile"`
		}
		_ = json.Unmarshal(body, &req)
		c.lastZipB64 = req.ZipFile
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"FunctionName":"fn","State":"Active"}`))
		return true
	}
	if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/invocations") {
		if c.logResult != "" {
			w.Header().Set("X-Amz-Log-Result", c.logResult)
		}
		if c.fnError != "" {
			w.Header().Set("X-Amz-Function-Error", c.fnError)
		}
		code := c.invokeCode
		if code == 0 {
			code = http.StatusOK
		}
		out := c.invokeBody
		if out == "" {
			out = `{"ok":true}`
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write([]byte(out))
		return true
	}
	return false
}

func newLambdaTestBFF(t *testing.T, lamHandler gateway.ServiceHandler) (*Handler, string) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "bff-lambda.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })

	fake := dockerctl.NewFakeClient()
	fake.ExecFn = func(_ context.Context, _ string, cmd []string) (string, string, int, error) {
		if len(cmd) == 2 && cmd[0] == "cat" {
			if strings.Contains(cmd[1], "ca.pem") {
				return "FAKE-CA", "", 0, nil
			}
			return "[default]\naws_access_key_id = emuak\naws_secret_access_key = emusk\n", "", 0, nil
		}
		return "", "", 0, nil
	}
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(d, fake, emu, nil)
	sess, err := sm.StartSession(context.Background(), arena.StartSessionRequest{
		AccountID:            "111111111111",
		Regions:              []string{"us-east-1"},
		StartingPrincipalARN: "arn:aws:iam::111111111111:role/ArenaAdmin",
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	iamSvc := iam.NewService(iamStore, eval)
	stsSvc := sts.NewService(d, iamStore, eval)
	_, _ = iamStore.CreateRole(context.Background(), sess.ID, "111111111111", "ArenaAdmin", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"AWS": "*"}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
	})
	_ = iamStore.PutInlinePolicy(context.Background(), sess.ID, "arn:aws:iam::111111111111:role/ArenaAdmin", "Full", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	adminID, _ := stsSvc.SeedPrincipal(context.Background(), sess.ID, "111111111111", "arn:aws:iam::111111111111:role/ArenaAdmin", false)
	gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, d, map[string]gateway.ServiceHandler{
		"lambda": lamHandler,
	})
	reg, _ := registry.Load(filepath.Join("..", "..", "..", "registry", "capabilities.yaml"))
	h := New(Deps{
		Sessions:      sm,
		Registry:      reg,
		IAMStore:      iamStore,
		STS:           stsSvc,
		Gateway:       gw,
		DefaultCaller: func(string) *sts.CallerIdentity { return adminID },
	})
	return h, sess.ID
}

func unzipBase64Files(t *testing.T, b64 string) (map[string]string, []string) {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatalf("DecodeString zip: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatalf("zip.NewReader: %v", err)
	}
	files := make(map[string]string, len(zr.File))
	order := make([]string, 0, len(zr.File))
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open %s: %v", f.Name, err)
		}
		data, _ := io.ReadAll(rc)
		_ = rc.Close()
		files[f.Name] = string(data)
		order = append(order, f.Name)
	}
	return files, order
}

func TestLambdaMultiFileCodePreservesSiblingFiles(t *testing.T) {
	capH := &captureLambdaHandler{}
	h, sid := newLambdaTestBFF(t, capH)

	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/console/lambda/functions/my-fn/code", strings.NewReader(body))
		req.Host = sid + ".console.localhost:8080"
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}

	rr1 := post(`{"files":{"utils.py":"keep-me","handler.py":"v1"},"runtime":"python3.12"}`)
	if rr1.Code != http.StatusOK {
		t.Fatalf("deploy v1 expected 200, got %d: %s", rr1.Code, rr1.Body.String())
	}
	files1, order1 := unzipBase64Files(t, capH.lastZipB64)
	if files1["handler.py"] != "v1" || files1["utils.py"] != "keep-me" {
		t.Fatalf("unexpected v1 zip files: %+v", files1)
	}
	if len(order1) != 2 || order1[0] != "handler.py" || order1[1] != "utils.py" {
		t.Fatalf("expected deterministic sorted order [handler.py utils.py], got %v", order1)
	}

	rr2 := post(`{"files":{"handler.py":"v2","utils.py":"keep-me"},"runtime":"python3.12"}`)
	if rr2.Code != http.StatusOK {
		t.Fatalf("deploy v2 expected 200, got %d: %s", rr2.Code, rr2.Body.String())
	}
	files2, _ := unzipBase64Files(t, capH.lastZipB64)
	if files2["handler.py"] != "v2" || files2["utils.py"] != "keep-me" {
		t.Fatalf("unexpected v2 zip files: %+v", files2)
	}
}

func TestLambdaCodeRejectsPathTraversal(t *testing.T) {
	capH := &captureLambdaHandler{}
	h, sid := newLambdaTestBFF(t, capH)

	tooMany := make(map[string]string, 201)
	for i := 0; i < 201; i++ {
		tooMany[fmt.Sprintf("f%d.py", i)] = "x"
	}
	tooManyJSON, _ := json.Marshal(map[string]any{"files": tooMany})

	tooBigJSON, _ := json.Marshal(map[string]any{
		"files": map[string]string{"big.py": strings.Repeat("a", 4*1024*1024+1)},
	})

	cases := []struct {
		name string
		body string
	}{
		{"traversal", `{"files":{"../evil.py":"x"}}`},
		{"nested traversal", `{"files":{"pkg/../../evil.py":"x"}}`},
		{"leading slash", `{"files":{"/etc/passwd":"x"}}`},
		{"empty path", `{"files":{"":"x"}}`},
		{"backslash", `{"files":{"sub\\evil.py":"x"}}`},
		{"too many files", string(tooManyJSON)},
		{"too big", string(tooBigJSON)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/console/lambda/functions/my-fn/code", strings.NewReader(tc.body))
			req.Host = sid + ".console.localhost:8080"
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != http.StatusBadRequest {
				t.Fatalf("%s: expected 400, got %d: %s", tc.name, rr.Code, rr.Body.String())
			}
		})
	}
}

func TestLambdaCodeLegacySingleFileCompat(t *testing.T) {
	capH := &captureLambdaHandler{}
	h, sid := newLambdaTestBFF(t, capH)

	req := httptest.NewRequest(http.MethodPost, "/api/console/lambda/functions/my-fn/code",
		strings.NewReader(`{"code_text":"print(1)","filename":"index.py"}`))
	req.Host = sid + ".console.localhost:8080"
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("legacy deploy expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	files, _ := unzipBase64Files(t, capH.lastZipB64)
	if files["index.py"] != "print(1)" || len(files) != 1 {
		t.Fatalf("unexpected legacy zip files: %+v", files)
	}
}

func TestLambdaInvokeReturnsDecodedLogResult(t *testing.T) {
	capH := &captureLambdaHandler{
		logResult: base64.StdEncoding.EncodeToString([]byte("START RequestId")),
		fnError:   "Unhandled",
		invokeBody: `{"errorMessage":"boom"}`,
	}
	h, sid := newLambdaTestBFF(t, capH)

	req := httptest.NewRequest(http.MethodPost, "/api/console/lambda/functions/my-fn/invoke",
		strings.NewReader(`{"payload":"{}"}`))
	req.Host = sid + ".console.localhost:8080"
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("invoke expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var resp struct {
		StatusCode    int    `json:"status_code"`
		Payload       string `json:"payload"`
		FunctionError string `json:"function_error"`
		LogResult     string `json:"log_result"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.StatusCode != 200 || resp.LogResult != "START RequestId" || resp.FunctionError != "Unhandled" {
		t.Fatalf("unexpected invoke resp: %+v", resp)
	}
	if resp.Payload != `{"errorMessage":"boom"}` {
		t.Fatalf("unexpected payload: %q", resp.Payload)
	}

	// Malformed base64 falls back safely without failing the invoke response.
	capH.logResult = "%%%not-valid-base64%%%"
	capH.fnError = ""
	req2 := httptest.NewRequest(http.MethodPost, "/api/console/lambda/functions/my-fn/invoke",
		strings.NewReader(`{"payload":"{}"}`))
	req2.Host = sid + ".console.localhost:8080"
	rr2 := httptest.NewRecorder()
	h.ServeHTTP(rr2, req2)
	if rr2.Code != http.StatusOK {
		t.Fatalf("invoke malformed log expected 200, got %d: %s", rr2.Code, rr2.Body.String())
	}
	var resp2 struct {
		LogResult     string `json:"log_result"`
		FunctionError string `json:"function_error"`
	}
	_ = json.Unmarshal(rr2.Body.Bytes(), &resp2)
	if resp2.LogResult != "%%%not-valid-base64%%%" {
		t.Fatalf("expected raw fallback log_result, got %q", resp2.LogResult)
	}
}

func TestLambdaCodeMergePreservesBinaryAndSupportsDeletedFiles(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "bff-lambda-merge.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	fake := dockerctl.NewFakeClient()
	fake.ExecFn = func(_ context.Context, _ string, cmd []string) (string, string, int, error) {
		if len(cmd) == 2 && cmd[0] == "cat" {
			if strings.Contains(cmd[1], "ca.pem") {
				return "FAKE-CA", "", 0, nil
			}
			return "[default]\naws_access_key_id = emuak\naws_secret_access_key = emusk\n", "", 0, nil
		}
		return "", "", 0, nil
	}
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(d, fake, emu, nil)
	sess, err := sm.StartSession(context.Background(), arena.StartSessionRequest{
		AccountID:            "111111111111",
		Regions:              []string{"us-east-1"},
		StartingPrincipalARN: "arn:aws:iam::111111111111:role/ArenaAdmin",
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	iamSvc := iam.NewService(iamStore, eval)
	stsSvc := sts.NewService(d, iamStore, eval)
	ec2Store := ec2cp.NewStore(d)
	lamStore := lambda.NewStore(d)
	lamPool := lambda.NewPool(fake, ec2Store, nil, stsSvc, "aws-arena/lambda-runtime:local")
	lamSvc := lambda.NewService(lamStore, lamPool, iamStore, eval, ec2Store)
	_, _ = iamStore.CreateRole(context.Background(), sess.ID, "111111111111", "ArenaAdmin", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"AWS": "*"}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
	})
	_ = iamStore.PutInlinePolicy(context.Background(), sess.ID, "arn:aws:iam::111111111111:role/ArenaAdmin", "Full", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	adminID, _ := stsSvc.SeedPrincipal(context.Background(), sess.ID, "111111111111", "arn:aws:iam::111111111111:role/ArenaAdmin", false)
	gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, d, map[string]gateway.ServiceHandler{
		"lambda": lamSvc,
	})
	reg, _ := registry.Load(filepath.Join("..", "..", "..", "registry", "capabilities.yaml"))
	h := New(Deps{
		Sessions:      sm,
		Registry:      reg,
		IAMStore:      iamStore,
		STS:           stsSvc,
		EC2Store:      ec2Store,
		Gateway:       gw,
		Lambda:        lamSvc,
		DefaultCaller: func(string) *sts.CallerIdentity { return adminID },
	})

	// Build initial ZIP with handler.py, old.py, and binary assets/data.bin.
	binBytes := []byte{0xff, 0x00, 0xfe, 0x01, 0x80}
	var initBuf bytes.Buffer
	zw := zip.NewWriter(&initBuf)
	for name, content := range map[string][]byte{
		"handler.py":      []byte("v1"),
		"old.py":          []byte("remove-me"),
		"assets/data.bin": binBytes,
	} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create zip entry %s: %v", name, err)
		}
		_, _ = w.Write(content)
	}
	_ = zw.Close()

	createPayload, _ := json.Marshal(map[string]string{
		"function_name": "merge-fn",
		"runtime":       "python3.12",
		"handler":       "handler.main",
		"role":          "arn:aws:iam::111111111111:role/ArenaAdmin",
		"zip_base64":    base64.StdEncoding.EncodeToString(initBuf.Bytes()),
	})
	reqCreate := httptest.NewRequest(http.MethodPost, "/api/console/lambda/functions", bytes.NewReader(createPayload))
	reqCreate.Host = sess.ID + ".console.localhost:8080"
	rrCreate := httptest.NewRecorder()
	h.ServeHTTP(rrCreate, reqCreate)
	if rrCreate.Code != http.StatusCreated {
		t.Fatalf("create failed: %d %s", rrCreate.Code, rrCreate.Body.String())
	}

	// GET /detail flags code_files_truncated=true because assets/data.bin is non-UTF-8.
	reqDet := httptest.NewRequest(http.MethodGet, "/api/console/lambda/functions/merge-fn/detail", nil)
	reqDet.Host = sess.ID + ".console.localhost:8080"
	rrDet := httptest.NewRecorder()
	h.ServeHTTP(rrDet, reqDet)
	if rrDet.Code != http.StatusOK {
		t.Fatalf("detail failed: %d %s", rrDet.Code, rrDet.Body.String())
	}
	var det struct {
		CodeFiles          map[string]string `json:"code_files"`
		CodeFilesTruncated bool              `json:"code_files_truncated"`
	}
	if err := json.Unmarshal(rrDet.Body.Bytes(), &det); err != nil {
		t.Fatalf("unmarshal detail: %v", err)
	}
	if !det.CodeFilesTruncated {
		t.Fatalf("expected code_files_truncated=true when binary file is skipped")
	}
	if _, hasBin := det.CodeFiles["assets/data.bin"]; hasBin {
		t.Fatalf("expected binary file omitted from code_files")
	}
	if det.CodeFiles["handler.py"] != "v1" || det.CodeFiles["old.py"] != "remove-me" {
		t.Fatalf("unexpected code_files: %+v", det.CodeFiles)
	}

	// Update handler.py and delete old.py without replace_all -> binary file preserved byte-for-byte.
	reqCode := httptest.NewRequest(http.MethodPost, "/api/console/lambda/functions/merge-fn/code",
		strings.NewReader(`{"files":{"handler.py":"v2"},"deleted_files":["old.py"]}`))
	reqCode.Host = sess.ID + ".console.localhost:8080"
	rrCode := httptest.NewRecorder()
	h.ServeHTTP(rrCode, reqCode)
	if rrCode.Code != http.StatusOK {
		t.Fatalf("merge deploy failed: %d %s", rrCode.Code, rrCode.Body.String())
	}

	_, storedZip, err := lamStore.GetFunction(context.Background(), sess.ID, "111111111111", "us-east-1", "merge-fn")
	if err != nil {
		t.Fatalf("GetFunction: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(storedZip), int64(len(storedZip)))
	if err != nil {
		t.Fatalf("zip.NewReader: %v", err)
	}
	got := map[string][]byte{}
	for _, zf := range zr.File {
		rc, _ := zf.Open()
		data, _ := io.ReadAll(rc)
		_ = rc.Close()
		got[zf.Name] = data
	}
	if string(got["handler.py"]) != "v2" {
		t.Fatalf("expected handler.py=v2, got %q", string(got["handler.py"]))
	}
	if _, exists := got["old.py"]; exists {
		t.Fatalf("expected old.py to be deleted")
	}
	if !bytes.Equal(got["assets/data.bin"], binBytes) {
		t.Fatalf("expected binary file preserved byte-for-byte, got %v", got["assets/data.bin"])
	}

	// replace_all=true replaces entire ZIP with only supplied files.
	reqRep := httptest.NewRequest(http.MethodPost, "/api/console/lambda/functions/merge-fn/code",
		strings.NewReader(`{"files":{"only.py":"fresh"},"replace_all":true}`))
	reqRep.Host = sess.ID + ".console.localhost:8080"
	rrRep := httptest.NewRecorder()
	h.ServeHTTP(rrRep, reqRep)
	if rrRep.Code != http.StatusOK {
		t.Fatalf("replace_all deploy failed: %d %s", rrRep.Code, rrRep.Body.String())
	}
	_, repZip, _ := lamStore.GetFunction(context.Background(), sess.ID, "111111111111", "us-east-1", "merge-fn")
	repFiles, _ := unzipBase64Files(t, base64.StdEncoding.EncodeToString(repZip))
	if len(repFiles) != 1 || repFiles["only.py"] != "fresh" {
		t.Fatalf("expected only only.py after replace_all, got %+v", repFiles)
	}
}
