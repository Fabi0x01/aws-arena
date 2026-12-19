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

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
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
