package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestM9ProtocolRoutesAndPostResponseHook(t *testing.T) {
	sign := func(req *http.Request, svc string) *http.Request {
		req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKIA1234/20261219/us-east-1/"+svc+"/aws4_request, SignedHeaders=host, Signature=deadbeef")
		return req
	}
	arn := url.PathEscape("arn:aws:lambda:us-east-1:111111111111:function:my-fn")
	cases := []struct {
		method string
		path   string
		svc    string
		wantOp string
	}{
		{http.MethodPost, "/2015-03-31/functions/my-fn/versions", "lambda", "PublishVersion"},
		{http.MethodGet, "/2015-03-31/functions/my-fn/versions", "lambda", "ListVersionsByFunction"},
		{http.MethodPost, "/2015-03-31/functions/my-fn/aliases", "lambda", "CreateAlias"},
		{http.MethodGet, "/2015-03-31/functions/my-fn/aliases/", "lambda", "ListAliases"},
		{http.MethodPut, "/2015-03-31/functions/my-fn/aliases/prod", "lambda", "UpdateAlias"},
		{http.MethodGet, "/2018-10-31/layers/shared/versions/", "lambda", "ListLayerVersions"},
		{http.MethodPost, "/2021-10-31/functions/my-fn/url", "lambda", "CreateFunctionUrlConfig"},
		{http.MethodGet, "/2021-10-31/functions/my-fn/urls", "lambda", "ListFunctionUrlConfigs"},
		{http.MethodPut, "/2017-10-31/functions/my-fn/concurrency", "lambda", "PutFunctionConcurrency"},
		{http.MethodPost, "/2018-10-31/layers/shared/versions", "lambda", "PublishLayerVersion"},
		{http.MethodGet, "/2018-10-31/layers", "lambda", "ListLayers"},
		{http.MethodPost, "/2017-03-31/tags/" + arn, "lambda", "TagResource"},
		{http.MethodGet, "/2017-03-31/tags/" + arn, "lambda", "ListTags"},
		{http.MethodPost, "/restapis/a1/stages", "apigateway", "CreateStage"},
		{http.MethodPost, "/restapis/a1/authorizers", "apigateway", "CreateAuthorizer"},
		{http.MethodPost, "/apikeys", "apigateway", "CreateApiKey"},
		{http.MethodPost, "/usageplans", "apigateway", "CreateUsagePlan"},
		{http.MethodPost, "/restapis/a1/resources/r1/methods/GET", "apigateway", "TestInvokeMethod"},
		{http.MethodDelete, "/restapis/a1/resources/r1/methods/GET", "apigateway", "DeleteMethod"},
		{http.MethodDelete, "/restapis/a1/resources/r1", "apigateway", "DeleteResource"},
		{http.MethodPatch, "/v2/apis/h1", "apigateway", "UpdateApi"},
		{http.MethodPatch, "/v2/apis/h1/routes/rt1", "apigateway", "UpdateRoute"},
		{http.MethodDelete, "/v2/apis/h1/routes/rt1", "apigateway", "DeleteRoute"},
		{http.MethodGet, "/v2/apis/h1/routes/rt1", "apigateway", "GetRoute"},
		{http.MethodGet, "/v2/apis/h1/routes/rt1/routeresponses", "apigateway", "GET"},
		{http.MethodGet, "/v2/apis/h1/deployments", "apigateway", "GetDeployments"},
		{http.MethodGet, "/restapis/a1/deployments/d1", "apigateway", "GetDeployment"},
		{http.MethodDelete, "/v2/apis/h1/integrations/i1", "apigateway", "DeleteIntegration"},
		{http.MethodDelete, "/v2/apis/h1/stages/prod", "apigateway", "DeleteStage"},
		{http.MethodPost, "/v2/apis/h1/authorizers", "apigateway", "CreateAuthorizer"},
		{http.MethodGet, "/2020-05-31/distribution/D1/config", "cloudfront", "GetDistributionConfig"},
		{http.MethodPut, "/2020-05-31/distribution/D1/config", "cloudfront", "UpdateDistribution"},
		{http.MethodGet, "/2020-05-31/distribution/D1/invalidation", "cloudfront", "ListInvalidations"},
		{http.MethodGet, "/2020-05-31/distribution/D1/invalidation/I1", "cloudfront", "GetInvalidation"},
		{http.MethodPost, "/2020-05-31/origin-access-control", "cloudfront", "CreateOriginAccessControl"},
		{http.MethodDelete, "/2020-05-31/origin-access-control/OAC1", "cloudfront", "DeleteOriginAccessControl"},
	}
	for _, tc := range cases {
		req := sign(httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`)), tc.svc)
		p, err := ClassifyRequest(req, []byte(`{}`))
		if err != nil || p.Operation != tc.wantOp {
			t.Fatalf("%s %s (%s) -> op=%q err=%v; want %q", tc.method, tc.path, tc.svc, p.Operation, err, tc.wantOp)
		}
	}

	// Verify mixed-case StreamArn (DynamoDB Streams) extracts ResourceARNs cleanly.
	ddbReq := sign(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"StreamArn":"arn:aws:dynamodb:us-east-1:111111111111:table/t/stream/1"}`)), "dynamodbstreams")
	ddbReq.Header.Set("X-Amz-Target", "DynamoDBStreams_20120810.DescribeStream")
	dp, err := ClassifyRequest(ddbReq, []byte(`{"StreamArn":"arn:aws:dynamodb:us-east-1:111111111111:table/t/stream/1"}`))
	if err != nil || len(dp.ResourceARNs) != 1 || !strings.Contains(dp.ResourceARNs[0], ":table/t/stream/1") {
		t.Fatalf("expected StreamArn extracted, got %+v err=%v", dp.ResourceARNs, err)
	}

	// Verify SetPostResponseHook fires on successful calls.
	d, err := db.Open(filepath.Join(t.TempDir(), "gw_m9.db"))
	if err != nil {
		t.Fatal(err)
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
		AccountID: "111111111111", Regions: []string{"us-east-1"}, StartingPrincipalARN: "arn:aws:iam::111111111111:root",
	})
	if err != nil {
		t.Fatal(err)
	}
	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	iamSvc := iam.NewService(iamStore, eval)
	stsSvc := sts.NewService(d, iamStore, eval)
	caller, _ := stsSvc.SeedPrincipal(context.Background(), sess.ID, sess.AccountID, sess.StartingPrincipalARN, true)
	hookCalled := ""
	gw := New(Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, d, map[string]ServiceHandler{
		"cloudfront": handlerFunc(func(w http.ResponseWriter, _ *http.Request, _ *ParsedRequest, _ *sts.CallerIdentity) bool {
			w.WriteHeader(http.StatusCreated)
			return true
		}),
	})
	gw.SetPostResponseHook(func(_, _, _, svc, op string, _ *http.Request, _ []byte, status int) {
		if status == http.StatusCreated {
			hookCalled = svc + ":" + op
		}
	})
	req := httptest.NewRequest(http.MethodPost, "/2020-05-31/distribution/D1/invalidation", strings.NewReader(`<InvalidationBatch/>`))
	SignRequestV4(req, []byte(`<InvalidationBatch/>`), caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "cloudfront", time.Now().UTC())
	rr := httptest.NewRecorder()
	gw.ServeHTTP(rr, req)
	if hookCalled != "cloudfront:CreateInvalidation" {
		t.Fatalf("expected postResponseHook called with cloudfront:CreateInvalidation, got %q (code=%d)", hookCalled, rr.Code)
	}
}
