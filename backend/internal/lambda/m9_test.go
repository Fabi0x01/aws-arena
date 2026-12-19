package lambda

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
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

func TestLambdaM9VersionsAliasesUrlsConcurrencyLayersTags(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "lambda_m9.db"))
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
	sid := "s-lam-m9"
	acct1 := "111111111111"
	acct2 := "222222222222"
	c1 := &sts.CallerIdentity{SessionID: sid, AccountID: acct1, PrincipalARN: "arn:aws:iam::" + acct1 + ":role/Admin"}
	c2 := &sts.CallerIdentity{SessionID: sid, AccountID: acct2, PrincipalARN: "arn:aws:iam::" + acct2 + ":role/Admin"}

	roleARN, _ := iamStore.CreateRole(ctx, sid, acct1, "ExecRole", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"Service": "lambda.amazonaws.com"}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
	})
	zipB64 := base64.StdEncoding.EncodeToString(makeZip(t, map[string]string{"index.py": "def handler(e,c): return {'v': 1}"}))
	fn, err := svc.CreateFunction(ctx, sid, acct1, "us-east-1", map[string]any{
		"FunctionName": "m9-fn",
		"Runtime":      "python3.12",
		"Handler":      "index.handler",
		"Role":         roleARN,
		"Code":         map[string]any{"ZipFile": zipB64},
	})
	if err != nil {
		t.Fatalf("CreateFunction: %v", err)
	}

	call := func(c *sts.CallerIdentity, method, target, op string, body any) *httptest.ResponseRecorder {
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, target, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		p := &gateway.ParsedRequest{Service: "lambda", Operation: op, Region: "us-east-1", Protocol: "rest-json", RawBody: raw}
		if !svc.HandleAWS(rr, req, p, c) {
			t.Fatalf("HandleAWS returned false for %s %s", op, target)
		}
		return rr
	}

	// Publish version 1 and 2
	rV1 := call(c1, http.MethodPost, "/2015-03-31/functions/m9-fn/versions", "PublishVersion", map[string]any{"Description": "v1"})
	if rV1.Code != http.StatusCreated || !strings.Contains(rV1.Body.String(), `"Version":"1"`) {
		t.Fatalf("PublishVersion v1 failed: %d %s", rV1.Code, rV1.Body.String())
	}
	rV2 := call(c1, http.MethodPost, "/2015-03-31/functions/m9-fn/versions", "PublishVersion", map[string]any{"Description": "v2"})
	if rV2.Code != http.StatusCreated || !strings.Contains(rV2.Body.String(), `"Version":"2"`) {
		t.Fatalf("PublishVersion v2 failed: %d %s", rV2.Code, rV2.Body.String())
	}
	rLV := call(c1, http.MethodGet, "/2015-03-31/functions/m9-fn/versions", "ListVersionsByFunction", nil)
	if rLV.Code != http.StatusOK || !strings.Contains(rLV.Body.String(), `"$LATEST"`) || !strings.Contains(rLV.Body.String(), `"2"`) {
		t.Fatalf("ListVersionsByFunction failed: %d %s", rLV.Code, rLV.Body.String())
	}

	// Alias CRUD
	rCA := call(c1, http.MethodPost, "/2015-03-31/functions/m9-fn/aliases", "CreateAlias", map[string]any{"Name": "prod", "FunctionVersion": "1"})
	if rCA.Code != http.StatusCreated || !strings.Contains(rCA.Body.String(), `"Name":"prod"`) {
		t.Fatalf("CreateAlias failed: %d %s", rCA.Code, rCA.Body.String())
	}
	rUA := call(c1, http.MethodPut, "/2015-03-31/functions/m9-fn/aliases/prod", "UpdateAlias", map[string]any{"FunctionVersion": "2"})
	if rUA.Code != http.StatusOK || !strings.Contains(rUA.Body.String(), `"FunctionVersion":"2"`) {
		t.Fatalf("UpdateAlias failed: %d %s", rUA.Code, rUA.Body.String())
	}
	rGFQ := call(c1, http.MethodGet, "/2015-03-31/functions/m9-fn?Qualifier=prod", "GetFunction", nil)
	if rGFQ.Code != http.StatusOK || !strings.Contains(rGFQ.Body.String(), `"Version":"2"`) {
		t.Fatalf("GetFunction?Qualifier=prod failed: %d %s", rGFQ.Code, rGFQ.Body.String())
	}

	// Alias-to-alias chaining MUST be rejected.
	if rChain := call(c1, http.MethodPost, "/2015-03-31/functions/m9-fn/aliases", "CreateAlias", map[string]any{"Name": "canary", "FunctionVersion": "prod"}); rChain.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting alias-to-alias chaining, got %d %s", rChain.Code, rChain.Body.String())
	}

	// Cross-account alias access rejected
	if r := call(c2, http.MethodGet, "/2015-03-31/functions/m9-fn/aliases/prod", "GetAlias", nil); r.Code != http.StatusNotFound {
		t.Fatalf("expected cross-account GetAlias 404, got %d", r.Code)
	}

	// Function URL CRUD
	rURL := call(c1, http.MethodPost, "/2021-10-31/functions/m9-fn/url", "CreateFunctionUrlConfig", map[string]any{
		"AuthType": "NONE",
		"Cors":     map[string]any{"AllowOrigins": []string{"*"}, "AllowMethods": []string{"GET"}},
	})
	if rURL.Code != http.StatusCreated || !strings.Contains(rURL.Body.String(), ".lambda-url.ingress.localhost:8080/") {
		t.Fatalf("CreateFunctionUrlConfig failed: %d %s", rURL.Code, rURL.Body.String())
	}
	var urlCfg FunctionUrlConfig
	_ = json.Unmarshal(rURL.Body.Bytes(), &urlCfg)
	if got, err := store.GetFunctionUrlByID(ctx, sid, urlCfg.URLID); err != nil || got == nil || got.FunctionName != "m9-fn" {
		t.Fatalf("GetFunctionUrlByID failed: %+v err=%v", got, err)
	}

	// Concurrency = 0 throttles Invoke with 429
	rConc := call(c1, http.MethodPut, "/2017-10-31/functions/m9-fn/concurrency", "PutFunctionConcurrency", map[string]any{"ReservedConcurrentExecutions": 0})
	if rConc.Code != http.StatusOK {
		t.Fatalf("PutFunctionConcurrency failed: %d %s", rConc.Code, rConc.Body.String())
	}
	rInv := call(c1, http.MethodPost, "/2015-03-31/functions/m9-fn/invocations", "Invoke", map[string]any{"hi": "world"})
	if rInv.Code != http.StatusTooManyRequests || !strings.Contains(rInv.Body.String(), "TooManyRequestsException") {
		t.Fatalf("expected 429 TooManyRequestsException when ReservedConcurrentExecutions=0, got %d %s", rInv.Code, rInv.Body.String())
	}
	if rDelC := call(c1, http.MethodDelete, "/2017-10-31/functions/m9-fn/concurrency", "DeleteFunctionConcurrency", nil); rDelC.Code != http.StatusNoContent {
		t.Fatalf("DeleteFunctionConcurrency failed: %d %s", rDelC.Code, rDelC.Body.String())
	}

	// Layer CRUD
	rLay := call(c1, http.MethodPost, "/2018-10-31/layers/my-layer/versions", "PublishLayerVersion", map[string]any{
		"Description":        "helper",
		"CompatibleRuntimes": []string{"python3.12"},
		"Content":            map[string]any{"ZipFile": zipB64},
	})
	if rLay.Code != http.StatusCreated || !strings.Contains(rLay.Body.String(), `"Version":1`) {
		t.Fatalf("PublishLayerVersion failed: %d %s", rLay.Code, rLay.Body.String())
	}
	rLL := call(c1, http.MethodGet, "/2018-10-31/layers", "ListLayers", nil)
	if rLL.Code != http.StatusOK || !strings.Contains(rLL.Body.String(), "my-layer") {
		t.Fatalf("ListLayers failed: %d %s", rLL.Code, rLL.Body.String())
	}

	// Tags CRUD + isolation
	escARN := url.PathEscape(fn.FunctionArn)
	rTag := call(c1, http.MethodPost, "/2017-03-31/tags/"+escARN, "TagResource", map[string]any{"Tags": map[string]string{"env": "prod", "team": "core"}})
	if rTag.Code != http.StatusNoContent {
		t.Fatalf("TagResource failed: %d %s", rTag.Code, rTag.Body.String())
	}
	rLT := call(c1, http.MethodGet, "/2017-03-31/tags/"+escARN, "ListTags", nil)
	if rLT.Code != http.StatusOK || !strings.Contains(rLT.Body.String(), `"env":"prod"`) {
		t.Fatalf("ListTags failed: %d %s", rLT.Code, rLT.Body.String())
	}
	if rCross := call(c2, http.MethodGet, "/2017-03-31/tags/"+escARN, "ListTags", nil); rCross.Code != http.StatusNotFound {
		t.Fatalf("expected cross-account ListTags 404, got %d", rCross.Code)
	}
	missingARN := url.PathEscape("arn:aws:lambda:us-east-1:111111111111:function:does-not-exist")
	if rMissTag := call(c1, http.MethodPost, "/2017-03-31/tags/"+missingARN, "TagResource", map[string]any{"Tags": map[string]string{"k": "v"}}); rMissTag.Code != http.StatusNotFound {
		t.Fatalf("expected 404 tagging nonexistent function ARN, got %d", rMissTag.Code)
	}
	if rUT := call(c1, http.MethodDelete, "/2017-03-31/tags/"+escARN+"?tagKeys=team", "UntagResource", nil); rUT.Code != http.StatusNoContent {
		t.Fatalf("UntagResource failed: %d %s", rUT.Code, rUT.Body.String())
	}

	// DeleteFunction cleans up child records
	rDel := call(c1, http.MethodDelete, "/2015-03-31/functions/m9-fn", "DeleteFunction", nil)
	if rDel.Code != http.StatusNoContent {
		t.Fatalf("DeleteFunction failed: %d %s", rDel.Code, rDel.Body.String())
	}
	if u, _ := store.GetFunctionUrlByID(ctx, sid, urlCfg.URLID); u != nil {
		t.Fatalf("expected function URL removed on DeleteFunction")
	}
}
