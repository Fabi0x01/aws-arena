package edge

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/lambda"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func makeSimpleZip(t *testing.T) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("index.py")
	_, _ = w.Write([]byte("def handler(e,c): return {'statusCode': 200, 'body': 'ok'}"))
	_ = zw.Close()
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestEdgeAPIGWAndCloudFrontCacheLifecycle(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "edge.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	fake := dockerctl.NewFakeClient()
	fake.Files["aws-arena-emu-"] = []byte("")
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
		t.Fatalf("sm.Start: %v", err)
	}

	// Stand up a tiny HTTP mock acting as the warm Lambda RIE container.
	rie := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"statusCode":201,"headers":{"X-Edge":"apigw"},"body":"hello-from-lambda"}`))
	}))
	defer rie.Close()
	// Strip scheme for fake container IP only when running localhost port; instead test via CF cache + APIGW 404/wiring.
	ec2Store := ec2cp.NewStore(d)
	stsSvc := sts.NewService(d, nil, nil)
	pool := lambda.NewPool(fake, ec2Store, nil, stsSvc, "aws-arena/lambda-runtime:local")
	lamStore := lambda.NewStore(d)
	lamSvc := lambda.NewService(lamStore, pool, nil, nil, ec2Store)
	_, err = lamSvc.CreateFunction(context.Background(), sess.ID, sess.AccountID, "us-east-1", map[string]any{
		"FunctionName": "api-fn",
		"Runtime":      "python3.12",
		"Handler":      "index.handler",
		"Role":         "arn:aws:iam::111111111111:role/Exec",
		"Code":         map[string]any{"ZipFile": makeSimpleZip(t)},
	})
	if err != nil {
		t.Fatalf("CreateFunction: %v", err)
	}

	br := NewBridge(lamSvc, nil, nil, nil, sm)
	br.RegisterAPIGWRoute(sess.ID, "abc123", sess.AccountID, "us-east-1", "missing-fn")
	reqAPI := httptest.NewRequest(http.MethodGet, "http://abc123.apigw.ingress.localhost/prod/items", nil)
	reqAPI.Host = "abc123.apigw.ingress.localhost:8080"
	rrAPI := httptest.NewRecorder()
	br.ServeAPIGW(rrAPI, reqAPI)
	if rrAPI.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unregistered lambda target, got %d: %s", rrAPI.Code, rrAPI.Body.String())
	}
	// Unregistered API ID MUST fail closed even with X-Arena-Lambda-Function header.
	reqSpoof := httptest.NewRequest(http.MethodGet, "http://unknown.apigw.ingress.localhost/prod/api-fn", nil)
	reqSpoof.Host = "unknown.apigw.ingress.localhost:8080"
	reqSpoof.Header.Set("X-Arena-Lambda-Function", "api-fn")
	rrSpoof := httptest.NewRecorder()
	br.ServeAPIGW(rrSpoof, reqSpoof)
	if rrSpoof.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unregistered APIGW fallback header, got %d", rrSpoof.Code)
	}
	// CloudFront path traversal and unknown distribution MUST fail closed.
	reqTrav := httptest.NewRequest(http.MethodGet, "http://d123.cf.ingress.localhost/../../secret", nil)
	reqTrav.Host = "d123.cf.ingress.localhost:8080"
	rrTrav := httptest.NewRecorder()
	br.ServeCloudFront(rrTrav, reqTrav)
	if rrTrav.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting CloudFront path traversal, got %d", rrTrav.Code)
	}
	reqUnknownDist := httptest.NewRequest(http.MethodGet, "http://unknown.cf.ingress.localhost/index.html", nil)
	reqUnknownDist.Host = "unknown.cf.ingress.localhost:8080"
	rrUnknownDist := httptest.NewRecorder()
	br.ServeCloudFront(rrUnknownDist, reqUnknownDist)
	if rrUnknownDist.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown CloudFront distribution, got %d", rrUnknownDist.Code)
	}

	// CloudFront cache: Miss -> Hit -> Invalidate -> Miss.
	br.RegisterCFOrigin(sess.ID, "d123", CFOrigin{Kind: "http", Target: "static-bucket"})
	cfReq := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "http://d123.cf.ingress.localhost/app.js", nil)
		req.Host = "d123.cf.ingress.localhost:8080"
		rr := httptest.NewRecorder()
		br.ServeCloudFront(rr, req)
		return rr
	}
	r1 := cfReq()
	if r1.Code != http.StatusOK || r1.Header().Get("X-Cache") != "Miss from cloudfront" {
		t.Fatalf("expected first CF request Miss, got %d X-Cache=%q", r1.Code, r1.Header().Get("X-Cache"))
	}
	r2 := cfReq()
	if r2.Code != http.StatusOK || r2.Header().Get("X-Cache") != "Hit from cloudfront" {
		t.Fatalf("expected second CF request Hit, got %d X-Cache=%q", r2.Code, r2.Header().Get("X-Cache"))
	}
	if n := br.Invalidate(sess.ID, "d123", "/app"); n != 1 {
		t.Fatalf("expected 1 cache entry invalidated, got %d", n)
	}
	r3 := cfReq()
	if r3.Header().Get("X-Cache") != "Miss from cloudfront" || !strings.Contains(r3.Body.String(), "static-bucket") {
		t.Fatalf("expected Miss after invalidation, got X-Cache=%q body=%q", r3.Header().Get("X-Cache"), r3.Body.String())
	}

	br.ClearSession(sess.ID)
	if n := br.Invalidate(sess.ID, "d123", ""); n != 0 {
		t.Fatalf("expected 0 cache entries after ClearSession, got %d", n)
	}

	// Verify CloudFront XML origin extraction maps S3 bucket and ALB hostnames cleanly.
	xmlS3 := `<Distribution><DomainName>d123.cloudfront.net</DomainName><DistributionConfig><Origins><Items><Origin><Id>o1</Id><DomainName>my-site.s3.us-east-1.amazonaws.com</DomainName></Origin></Items></Origins></DistributionConfig></Distribution>`
	gotS3, ok := parseCFOriginDomain("111111111111", "us-east-1", xmlS3)
	if !ok || gotS3.Kind != "s3" || gotS3.Target != "my-site" {
		t.Fatalf("expected s3 origin my-site, got ok=%v origin=%+v", ok, gotS3)
	}
	xmlALB := `<Distribution><Origins><Items><Origin><Id>o2</Id><DomainName>web.alb.ingress.localhost</DomainName></Origin></Items></Origins></Distribution>`
	gotALB, ok := parseCFOriginDomain("111111111111", "us-east-1", xmlALB)
	if !ok || gotALB.Kind != "alb" || gotALB.Target != "web.alb.ingress.localhost" {
		t.Fatalf("expected alb origin web.alb.ingress.localhost, got ok=%v origin=%+v", ok, gotALB)
	}
}

func TestEdgeServeLambdaURLAndALBProxy(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "edge_url.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	fake := dockerctl.NewFakeClient()
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("CA")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AK\naws_secret_access_key = SK\n")
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(d, fake, emu, nil)
	sess, err := sm.StartSession(context.Background(), arena.StartSessionRequest{
		AccountID: "111111111111", Regions: []string{"us-east-1"}, StartingPrincipalARN: "arn:aws:iam::111111111111:role/ArenaAdmin",
	})
	if err != nil {
		t.Fatal(err)
	}
	ec2Store := ec2cp.NewStore(d)
	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	stsSvc := sts.NewService(d, iamStore, eval)
	pool := lambda.NewPool(fake, ec2Store, nil, stsSvc, "aws-arena/lambda-runtime:local")
	lamStore := lambda.NewStore(d)
	lamSvc := lambda.NewService(lamStore, pool, iamStore, eval, ec2Store)
	_, err = lamSvc.CreateFunction(context.Background(), sess.ID, sess.AccountID, "us-east-1", map[string]any{
		"FunctionName": "url-fn",
		"Runtime":      "python3.12",
		"Handler":      "index.handler",
		"Role":         "arn:aws:iam::111111111111:role/Exec",
		"Code":         map[string]any{"ZipFile": makeSimpleZip(t)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := lamStore.PutFunctionUrl(context.Background(), sess.ID, sess.AccountID, "us-east-1", "url-fn", lambda.FunctionUrlConfig{
		URLID: "u123", FunctionName: "url-fn", FunctionArn: "arn:aws:lambda:us-east-1:111111111111:function:url-fn",
		AccountID: sess.AccountID, Region: "us-east-1", AuthType: "AWS_IAM",
		Cors: &lambda.FunctionUrlCors{AllowOrigins: []string{"*"}, AllowMethods: []string{"GET", "POST"}},
	}); err != nil {
		t.Fatal(err)
	}

	br := NewBridge(lamSvc, nil, nil, nil, sm)
	br.SetAuth(stsSvc, eval)

	// Missing URL returns 404.
	reqMiss := httptest.NewRequest(http.MethodGet, "http://missing.lambda-url.ingress.localhost/", nil)
	reqMiss.Host = "missing.lambda-url.ingress.localhost:8080"
	rrMiss := httptest.NewRecorder()
	br.ServeLambdaURL(rrMiss, reqMiss)
	if rrMiss.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown function URL, got %d", rrMiss.Code)
	}

	// OPTIONS preflight returns CORS headers and 204.
	reqOpt := httptest.NewRequest(http.MethodOptions, "http://u123.lambda-url.ingress.localhost/", nil)
	reqOpt.Host = "u123.lambda-url.ingress.localhost:8080"
	reqOpt.Header.Set("Origin", "http://example.com")
	rrOpt := httptest.NewRecorder()
	br.ServeLambdaURL(rrOpt, reqOpt)
	if rrOpt.Code != http.StatusNoContent || rrOpt.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("expected 204 with CORS header, got %d hdr=%q", rrOpt.Code, rrOpt.Header().Get("Access-Control-Allow-Origin"))
	}

	// AWS_IAM URL rejects unsigned request with 403.
	reqUnsigned := httptest.NewRequest(http.MethodGet, "http://u123.lambda-url.ingress.localhost/hello", nil)
	reqUnsigned.Host = "u123.lambda-url.ingress.localhost:8080"
	rrUnsigned := httptest.NewRecorder()
	br.ServeLambdaURL(rrUnsigned, reqUnsigned)
	if rrUnsigned.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unsigned AWS_IAM function URL, got %d", rrUnsigned.Code)
	}

	// Signed caller without lambda:InvokeFunctionUrl is rejected 403.
	_, _ = iamStore.CreateUser(context.Background(), sess.ID, sess.AccountID, "noperm")
	denied, err := stsSvc.SeedPrincipal(context.Background(), sess.ID, sess.AccountID, "arn:aws:iam::"+sess.AccountID+":user/noperm", false)
	if err != nil {
		t.Fatal(err)
	}
	reqDenied := httptest.NewRequest(http.MethodGet, "http://u123.lambda-url.ingress.localhost/hello", nil)
	reqDenied.Host = "u123.lambda-url.ingress.localhost:8080"
	gateway.SignRequestV4(reqDenied, nil, denied.AccessKeyID, denied.SecretAccessKey, "us-east-1", "lambda", time.Now().UTC())
	rrDenied := httptest.NewRecorder()
	br.ServeLambdaURL(rrDenied, reqDenied)
	if rrDenied.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for denied AWS_IAM function URL, got %d: %s", rrDenied.Code, rrDenied.Body.String())
	}

	// Verify ServeLambdaURL enforces SCP explicit Deny.
	br.SetSCPLookup(func(context.Context, string, string) (string, [][]iam.PolicyDoc, error) {
		return "999999999999", [][]iam.PolicyDoc{{{
			Version:   "2012-10-17",
			Statement: []iam.Statement{{Effect: "Deny", Action: iam.StringOrSlice{"lambda:InvokeFunctionUrl"}, Resource: iam.StringOrSlice{"*"}}},
		}}}, nil
	})
	_, _ = iamStore.CreateUser(context.Background(), sess.ID, sess.AccountID, "allowed-user")
	_ = iamStore.PutInlinePolicy(context.Background(), sess.ID, "arn:aws:iam::"+sess.AccountID+":user/allowed-user", "AllowAll", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"lambda:*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sess.ID)
	scpUser, err := stsSvc.SeedPrincipal(context.Background(), sess.ID, sess.AccountID, "arn:aws:iam::"+sess.AccountID+":user/allowed-user", false)
	if err != nil {
		t.Fatal(err)
	}
	reqSCP := httptest.NewRequest(http.MethodGet, "http://u123.lambda-url.ingress.localhost/hello", nil)
	reqSCP.Host = "u123.lambda-url.ingress.localhost:8080"
	gateway.SignRequestV4(reqSCP, nil, scpUser.AccessKeyID, scpUser.SecretAccessKey, "us-east-1", "lambda", time.Now().UTC())
	rrSCP := httptest.NewRecorder()
	br.ServeLambdaURL(rrSCP, reqSCP)
	if rrSCP.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for SCP-denied AWS_IAM function URL, got %d: %s", rrSCP.Code, rrSCP.Body.String())
	}

	// Cross-account :root user from Account B MUST be denied on Account A's AWS_IAM Function URL.
	crossRoot, err := stsSvc.SeedPrincipal(context.Background(), sess.ID, "222222222222", "arn:aws:iam::222222222222:root", true)
	if err != nil {
		t.Fatal(err)
	}
	br.SetSCPLookup(nil)
	reqCross := httptest.NewRequest(http.MethodGet, "http://u123.lambda-url.ingress.localhost/hello", nil)
	reqCross.Host = "u123.lambda-url.ingress.localhost:8080"
	gateway.SignRequestV4(reqCross, nil, crossRoot.AccessKeyID, crossRoot.SecretAccessKey, "us-east-1", "lambda", time.Now().UTC())
	rrCross := httptest.NewRecorder()
	br.ServeLambdaURL(rrCross, reqCross)
	if rrCross.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-account :root on AWS_IAM function URL, got %d: %s", rrCross.Code, rrCross.Body.String())
	}

	// Wrong SigV4 service (s3) and wrong region (us-west-2) MUST be rejected with 403.
	reqBadSvc := httptest.NewRequest(http.MethodGet, "http://u123.lambda-url.ingress.localhost/hello", nil)
	reqBadSvc.Host = "u123.lambda-url.ingress.localhost:8080"
	gateway.SignRequestV4(reqBadSvc, nil, scpUser.AccessKeyID, scpUser.SecretAccessKey, "us-east-1", "s3", time.Now().UTC())
	rrBadSvc := httptest.NewRecorder()
	br.ServeLambdaURL(rrBadSvc, reqBadSvc)
	if rrBadSvc.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for wrong SigV4 service on function URL, got %d", rrBadSvc.Code)
	}
	reqBadReg := httptest.NewRequest(http.MethodGet, "http://u123.lambda-url.ingress.localhost/hello", nil)
	reqBadReg.Host = "u123.lambda-url.ingress.localhost:8080"
	gateway.SignRequestV4(reqBadReg, nil, scpUser.AccessKeyID, scpUser.SecretAccessKey, "us-west-2", "lambda", time.Now().UTC())
	rrBadReg := httptest.NewRecorder()
	br.ServeLambdaURL(rrBadReg, reqBadReg)
	if rrBadReg.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for wrong SigV4 region on function URL, got %d", rrBadReg.Code)
	}

	// Verify ALB proxy hook reports 503 when elbv2 service is nil.
	albCalled := false
	br.SetALBProxy(func(_ context.Context, _, targetIP string, port int, method, reqURI string) (int, string, []byte, error) {
		albCalled = true
		return http.StatusOK, "text/plain", []byte(method + " " + targetIP + reqURI), nil
	})
	status, ct, body, err := br.fetchOrigin(context.Background(), sess, CFOrigin{Kind: "alb", Target: "missing.alb.ingress.localhost"}, "/health")
	if err != nil || status != http.StatusServiceUnavailable || ct != "text/plain" || len(body) == 0 || albCalled {
		t.Fatalf("expected 503 when elbv2Svc nil, got status=%d err=%v called=%v", status, err, albCalled)
	}
}
