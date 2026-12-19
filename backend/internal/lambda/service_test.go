package lambda

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/reconciler"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func makeZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestZipToTarRejectsZipSlip(t *testing.T) {
	bad := makeZip(t, map[string]string{"../../etc/passwd": "nope"})
	if _, err := zipToTar(bad); err == nil {
		t.Fatalf("expected zip-slip path rejected")
	}
	good := makeZip(t, map[string]string{"index.py": "def handler(e,c): return {'ok': True}"})
	tarBytes, err := zipToTar(good)
	if err != nil || len(tarBytes) == 0 {
		t.Fatalf("expected valid tar from good zip, got len=%d err=%v", len(tarBytes), err)
	}
}

func TestLambdaCRUDAccountIsolationResourcePolicyAndWarmPoolLifecycle(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "lambda.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	fake := dockerctl.NewFakeClient()
	ec2Store := ec2cp.NewStore(d)
	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	stsSvc := sts.NewService(d, iamStore, eval)
	rec := reconciler.New(fake, ec2Store, reconciler.Config{RouterImage: "aws-arena/vpc-router:local"})
	pool := NewPool(fake, ec2Store, rec, stsSvc, "aws-arena/lambda-runtime:local")
	store := NewStore(d)
	svc := NewService(store, pool, iamStore, eval, ec2Store)

	ctx := context.Background()
	sid := "s-lam"
	acct1 := "111111111111"
	acct2 := "222222222222"
	caller1 := &sts.CallerIdentity{SessionID: sid, AccountID: acct1, PrincipalARN: "arn:aws:iam::" + acct1 + ":role/Admin"}
	caller2 := &sts.CallerIdentity{SessionID: sid, AccountID: acct2, PrincipalARN: "arn:aws:iam::" + acct2 + ":role/Admin"}

	// Seed execution role trusting lambda.amazonaws.com.
	roleARN, _ := iamStore.CreateRole(ctx, sid, acct1, "LambdaExec", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"Service": "lambda.amazonaws.com"}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
	})
	eval.Invalidate(sid)

	call := func(c *sts.CallerIdentity, method, path, op string, body any) *httptest.ResponseRecorder {
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(raw))
		rec := httptest.NewRecorder()
		p := &gateway.ParsedRequest{Service: "lambda", Operation: op, Region: "us-east-1", RawBody: raw, Protocol: "rest-json"}
		if !svc.HandleAWS(rec, req, p, c) {
			t.Fatalf("HandleAWS returned false for %s", op)
		}
		return rec
	}

	zipB64 := base64.StdEncoding.EncodeToString(makeZip(t, map[string]string{"index.py": "def handler(e,c): return e"}))
	createRec := call(caller1, http.MethodPost, "/2015-03-31/functions", "CreateFunction", map[string]any{
		"FunctionName": "hello",
		"Runtime":      "python3.12",
		"Role":         roleARN,
		"Handler":      "index.handler",
		"Code":         map[string]any{"ZipFile": zipB64},
	})
	if createRec.Code != http.StatusCreated {
		t.Fatalf("CreateFunction failed: %d %s", createRec.Code, createRec.Body.String())
	}

	// Account 2 MUST NOT see or delete Account 1's function.
	list2 := call(caller2, http.MethodGet, "/2015-03-31/functions", "ListFunctions", nil)
	if strings.Contains(list2.Body.String(), "hello") {
		t.Fatalf("account isolation breach: acct2 saw hello: %s", list2.Body.String())
	}
	if del2 := call(caller2, http.MethodDelete, "/2015-03-31/functions/hello", "DeleteFunction", nil); del2.Code != http.StatusNotFound {
		t.Fatalf("expected 404 deleting foreign lambda, got %d", del2.Code)
	}
	// Cross-account Execution Role MUST be rejected (prevents confused-deputy AssumeRoleInternal).
	crossRoleRec := call(caller2, http.MethodPost, "/2015-03-31/functions", "CreateFunction", map[string]any{
		"FunctionName": "evil",
		"Runtime":      "python3.12",
		"Role":         roleARN, // owned by acct1
		"Handler":      "index.handler",
		"Code":         map[string]any{"ZipFile": zipB64},
	})
	if crossRoleRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting cross-account Lambda role, got %d: %s", crossRoleRec.Code, crossRoleRec.Body.String())
	}
	// Cross-account EventSourceArn MUST be rejected.
	crossESM := call(caller1, http.MethodPost, "/2015-03-31/event-source-mappings", "CreateEventSourceMapping", map[string]any{
		"EventSourceArn": "arn:aws:sqs:us-east-1:222222222222:foreign-jobs",
		"FunctionName":   "hello",
	})
	if crossESM.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting cross-account EventSourceArn, got %d", crossESM.Code)
	}

	// AddPermission & GetPolicy store in iamStore overlay.
	addRec := call(caller1, http.MethodPost, "/2015-03-31/functions/hello/policy", "AddPermission", map[string]any{
		"StatementId": "AllowAPIGW",
		"Action":      "lambda:InvokeFunction",
		"Principal":   "apigateway.amazonaws.com",
	})
	if addRec.Code != http.StatusCreated {
		t.Fatalf("AddPermission failed: %d %s", addRec.Code, addRec.Body.String())
	}
	polRec := call(caller1, http.MethodGet, "/2015-03-31/functions/hello/policy", "GetPolicy", nil)
	if polRec.Code != http.StatusOK || !strings.Contains(polRec.Body.String(), "AllowAPIGW") {
		t.Fatalf("GetPolicy failed: %d %s", polRec.Code, polRec.Body.String())
	}

	// EventSourceMapping CRUD + isolation.
	esmRec := call(caller1, http.MethodPost, "/2015-03-31/event-source-mappings", "CreateEventSourceMapping", map[string]any{
		"EventSourceArn": "arn:aws:sqs:us-east-1:111111111111:jobs",
		"FunctionName":   "hello",
		"BatchSize":      5,
	})
	if esmRec.Code != http.StatusAccepted {
		t.Fatalf("CreateEventSourceMapping failed: %d %s", esmRec.Code, esmRec.Body.String())
	}
	esmList2 := call(caller2, http.MethodGet, "/2015-03-31/event-source-mappings", "ListEventSourceMappings", nil)
	if strings.Contains(esmList2.Body.String(), "jobs") {
		t.Fatalf("account isolation breach: acct2 saw acct1 event source mapping")
	}

	// Warm pool creates container with Execution Role ASIA credentials and tears down cleanly.
	fn, zb, _ := store.GetFunction(ctx, sid, acct1, "us-east-1", "hello")
	e1, err := pool.ensure(ctx, sid, *fn, zb)
	if err != nil {
		t.Fatalf("pool.ensure: %v", err)
	}
	e2, err := pool.ensure(ctx, sid, *fn, zb)
	if err != nil || e2.containerID != e1.containerID {
		t.Fatalf("expected warm pool reuse, got %v vs %v err=%v", e1, e2, err)
	}
	spec := fake.Containers[e1.containerID]
	hasASIA := false
	for _, ev := range spec.Env {
		if strings.HasPrefix(ev, "AWS_ACCESS_KEY_ID=ASIA") {
			hasASIA = true
		}
	}
	if !hasASIA {
		t.Fatalf("expected temporary ASIA Execution Role credentials injected, env=%v", spec.Env)
	}

	// VPC-attached Lambda MUST NOT attach to aws-arena-mgmt.
	_ = ec2Store.Put(ctx, sid, acct1, "us-east-1", "subnet", "subnet-priv", ec2cp.Subnet{
		ID: "subnet-priv", VpcID: "vpc-1", AccountID: acct1, Region: "us-east-1", CidrBlock: "10.9.1.0/24", RouterIP: "10.9.1.1", DNSIP: "10.9.1.2",
	})
	vpcZipB64 := base64.StdEncoding.EncodeToString(makeZip(t, map[string]string{"index.py": "def handler(e,c): return e"}))
	vpcRec := call(caller1, http.MethodPost, "/2015-03-31/functions", "CreateFunction", map[string]any{
		"FunctionName": "vpc-fn",
		"Runtime":      "python3.12",
		"Role":         roleARN,
		"Handler":      "index.handler",
		"Code":         map[string]any{"ZipFile": vpcZipB64},
		"VpcConfig":    map[string]any{"SubnetIds": []string{"subnet-priv"}},
	})
	if vpcRec.Code != http.StatusCreated {
		t.Fatalf("CreateFunction VPC failed: %d %s", vpcRec.Code, vpcRec.Body.String())
	}
	vfn, vzb, _ := store.GetFunction(ctx, sid, acct1, "us-east-1", "vpc-fn")
	ve, err := pool.ensure(ctx, sid, *vfn, vzb)
	if err != nil {
		t.Fatalf("pool.ensure VPC: %v", err)
	}
	expectedNet := "aws-arena-" + sid + "-subnet-priv"
	if fake.Containers[ve.containerID].Network != expectedNet {
		t.Fatalf("expected VPC Lambda isolated to %s, got %q", expectedNet, fake.Containers[ve.containerID].Network)
	}
	hasRouterEP := false
	for _, ev := range fake.Containers[ve.containerID].Env {
		if ev == "AWS_ENDPOINT_URL=http://10.9.1.1:4568" {
			hasRouterEP = true
		}
	}
	if !hasRouterEP {
		t.Fatalf("expected VPC Lambda AWS_ENDPOINT_URL pointing to router 10.9.1.1:4568, got env=%v", fake.Containers[ve.containerID].Env)
	}

	// parseCurlHTTPResponse handles 100 Continue preamble + headers.
	parsedResp := parseCurlHTTPResponse("HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 200 OK\r\nX-Amz-Function-Error: Unhandled\r\nX-Arena-Lambda-Log: bG9n\r\n\r\n{\"error\":\"boom\"}")
	if parsedResp.StatusCode != 200 || parsedResp.FunctionError != "Unhandled" || parsedResp.LogTail != "bG9n" || string(parsedResp.Payload) != `{"error":"boom"}` {
		t.Fatalf("unexpected parseCurlHTTPResponse result: %+v", parsedResp)
	}

	// UpdateFunctionConfiguration invalidates cached warm container.
	updRec := call(caller1, http.MethodPut, "/2015-03-31/functions/hello/configuration", "UpdateFunctionConfiguration", map[string]any{"Timeout": 45})
	if updRec.Code != http.StatusOK {
		t.Fatalf("UpdateFunctionConfiguration failed: %d %s", updRec.Code, updRec.Body.String())
	}
	if _, stillCached := fake.Containers[e1.containerID]; stillCached {
		t.Fatalf("expected warm container invalidated after UpdateFunctionConfiguration")
	}

	if err := pool.StopSession(ctx, sid); err != nil {
		t.Fatalf("StopSession: %v", err)
	}
	if len(fake.Containers) != 0 {
		t.Fatalf("expected 0 leaked lambda containers after StopSession, got %d", len(fake.Containers))
	}
}
