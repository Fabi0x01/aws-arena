package edge

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/elbv2"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/lambda"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func setupM18EdgeEnv(t *testing.T) (*arena.Session, *arena.SessionManager, *iam.Store, *iam.Evaluator, *lambda.Service, *elbv2.Service, *Bridge) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "edge_m18.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })

	fake := dockerctl.NewFakeClient()
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("CA")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AK\naws_secret_access_key = SK\n")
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
	ec2Store := ec2cp.NewStore(d)
	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	stsSvc := sts.NewService(d, iamStore, eval)
	pool := lambda.NewPool(fake, ec2Store, nil, stsSvc, "aws-arena/lambda-runtime:local")
	lamStore := lambda.NewStore(d)
	lamSvc := lambda.NewService(lamStore, pool, iamStore, eval, ec2Store)
	elbSvc := elbv2.NewService(elbv2.NewStore(d), ec2Store, nil, fake)
	br := NewBridge(lamSvc, elbSvc, nil, nil, sm)
	br.SetAuth(stsSvc, eval)
	return sess, sm, iamStore, eval, lamSvc, elbSvc, br
}

func TestM18APIGWMultiRouteMatchingAndEnvelopes(t *testing.T) {
	// Test v1 route specificity: exact > {param} > {proxy+}, exact method > ANY.
	v1Cfg := &APIGWConfig{
		APIID:     "api1",
		AccountID: "111111111111",
		Region:    "us-east-1",
		Version:   "v1",
		Stages:    map[string]bool{"prod": true},
		Routes: []APIGWRouteDef{
			{Method: "GET", Path: "/items/special", Integration: &APIGWIntegration{Type: "MOCK", StatusCode: 200, ResponseBody: "exact"}},
			{Method: "GET", Path: "/items/{id}", Integration: &APIGWIntegration{Type: "MOCK", StatusCode: 200, ResponseBody: "param"}},
			{Method: "ANY", Path: "/items/{proxy+}", Integration: &APIGWIntegration{Type: "MOCK", StatusCode: 200, ResponseBody: "proxy"}},
		},
	}
	// Exact wins over {id} and {proxy+}.
	rt, params, ok := matchAPIGWRoute(v1Cfg, "GET", "/items/special")
	if !ok || rt.Integration.ResponseBody != "exact" || len(params) != 0 {
		t.Fatalf("expected exact route, got ok=%v rt=%+v params=%v", ok, rt, params)
	}
	// Param wins over {proxy+}.
	rt, params, ok = matchAPIGWRoute(v1Cfg, "GET", "/items/42")
	if !ok || rt.Integration.ResponseBody != "param" || params["id"] != "42" {
		t.Fatalf("expected param route id=42, got ok=%v rt=%+v params=%v", ok, rt, params)
	}
	// Greedy {proxy+} with ANY method.
	rt, params, ok = matchAPIGWRoute(v1Cfg, "POST", "/items/a/b/c")
	if !ok || rt.Integration.ResponseBody != "proxy" || params["proxy"] != "a/b/c" {
		t.Fatalf("expected proxy route proxy=a/b/c, got ok=%v rt=%+v params=%v", ok, rt, params)
	}
	// Unmatched path returns !ok.
	if _, _, ok := matchAPIGWRoute(v1Cfg, "GET", "/other"); ok {
		t.Fatalf("expected no match for /other")
	}

	// Stage stripping: host prefix and path prefix and v2 $default.
	stage, path := splitAPIGWStage("api1-prod", "/items/42", v1Cfg)
	if stage != "prod" || path != "/items/42" {
		t.Fatalf("expected host stage prod /items/42, got %q %q", stage, path)
	}
	stage, path = splitAPIGWStage("api1", "/prod/items/42", v1Cfg)
	if stage != "prod" || path != "/items/42" {
		t.Fatalf("expected path stage prod /items/42, got %q %q", stage, path)
	}
	v2Cfg := &APIGWConfig{APIID: "api2", Version: "v2", Stages: map[string]bool{"$default": true, "v1": true}}
	stage, path = splitAPIGWStage("api2", "/items/42", v2Cfg)
	if stage != "$default" || path != "/items/42" {
		t.Fatalf("expected v2 $default /items/42, got %q %q", stage, path)
	}
	stage, path = splitAPIGWStage("api2", "/v1/items/42", v2Cfg)
	if stage != "v1" || path != "/items/42" {
		t.Fatalf("expected v2 named stage v1 /items/42, got %q %q", stage, path)
	}

	// v1 vs v2 event envelope builders.
	r := httptest.NewRequest(http.MethodPost, "http://api1.apigw.ingress.localhost/prod/items/42?a=1", nil)
	r.Header.Set("X-Test", "yes")
	ev1 := buildAPIGWEvent("1.0", "api1", "111111111111", "prod", "/items/{id}", "/items/42", r, []byte(`{"x":1}`), map[string]string{"id": "42"})
	var m1 map[string]any
	_ = json.Unmarshal(ev1, &m1)
	if m1["httpMethod"] != "POST" || m1["path"] != "/items/42" {
		t.Fatalf("unexpected v1 event: %s", string(ev1))
	}
	ev2 := buildAPIGWEvent("2.0", "api2", "111111111111", "$default", "/items/{id}", "/items/42", r, []byte(`{"x":1}`), map[string]string{"id": "42"})
	var m2 map[string]any
	_ = json.Unmarshal(ev2, &m2)
	if m2["version"] != "2.0" || m2["rawPath"] != "/items/42" || m2["rawQueryString"] != "a=1" {
		t.Fatalf("unexpected v2 event: %s", string(ev2))
	}
}

func TestM18APIGWServeMultiRoutePolicyCORSAndWAF(t *testing.T) {
	sess, _, _, _, _, _, br := setupM18EdgeEnv(t)
	fnARN := "arn:aws:lambda:us-east-1:111111111111:function:orders-fn"
	cfg := &APIGWConfig{
		APIID:     "orders",
		AccountID: sess.AccountID,
		Region:    "us-east-1",
		Version:   "v1",
		Stages:    map[string]bool{"prod": true},
		CORS: &APIGWCORSConfig{
			AllowOrigins: []string{"https://app.example.com"},
			AllowMethods: []string{"GET", "POST", "OPTIONS"},
			AllowHeaders: []string{"Content-Type"},
		},
		Routes: []APIGWRouteDef{
			{Method: "GET", Path: "/health", Integration: &APIGWIntegration{
				Type:            "MOCK",
				StatusCode:      200,
				ResponseBody:    `{"ok":true}`,
				ResponseHeaders: map[string]string{"Content-Type": "application/json", "X-Mock": "1"},
			}},
			{Method: "GET", Path: "/orders/{id}", Integration: &APIGWIntegration{
				Type: "AWS_PROXY",
				URI:  "arn:aws:apigateway:us-east-1:lambda:path/2015-03-31/functions/" + fnARN + "/invocations",
			}},
		},
	}
	br.SetAPIGWFetcher(func(_ context.Context, _, _, _, apiID string) (*APIGWConfig, error) {
		if apiID == "orders" {
			return cfg, nil
		}
		return nil, nil
	})

	// 1. MOCK route returns 200 with headers & body.
	reqMock := httptest.NewRequest(http.MethodGet, "http://orders.apigw.ingress.localhost/prod/health", nil)
	reqMock.Host = "orders.apigw.ingress.localhost:8080"
	rrMock := httptest.NewRecorder()
	br.ServeAPIGW(rrMock, reqMock)
	if rrMock.Code != http.StatusOK || rrMock.Header().Get("X-Mock") != "1" || rrMock.Body.String() != `{"ok":true}` {
		t.Fatalf("unexpected MOCK response: %d hdr=%v body=%q", rrMock.Code, rrMock.Header(), rrMock.Body.String())
	}

	// 2. Method mismatch returns 404.
	reqMM := httptest.NewRequest(http.MethodDelete, "http://orders.apigw.ingress.localhost/prod/health", nil)
	reqMM.Host = "orders.apigw.ingress.localhost:8080"
	rrMM := httptest.NewRecorder()
	br.ServeAPIGW(rrMM, reqMM)
	if rrMM.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for method mismatch, got %d", rrMM.Code)
	}

	// 3. OPTIONS CORS preflight returns 204 with CORS header.
	reqOpt := httptest.NewRequest(http.MethodOptions, "http://orders.apigw.ingress.localhost/prod/health", nil)
	reqOpt.Host = "orders.apigw.ingress.localhost:8080"
	reqOpt.Header.Set("Origin", "https://app.example.com")
	rrOpt := httptest.NewRecorder()
	br.ServeAPIGW(rrOpt, reqOpt)
	if rrOpt.Code != http.StatusNoContent || rrOpt.Header().Get("Access-Control-Allow-Origin") != "https://app.example.com" {
		t.Fatalf("expected 204 CORS preflight, got %d hdr=%v", rrOpt.Code, rrOpt.Header())
	}

	// 4. Lambda resource policy denied returns 500.
	br.SetLambdaPolicyChecker(func(_ context.Context, _, _, _, gotFN, gotSrc string) bool {
		return gotFN == fnARN && strings.Contains(gotSrc, "allowed-only")
	})
	reqDen := httptest.NewRequest(http.MethodGet, "http://orders.apigw.ingress.localhost/prod/orders/9", nil)
	reqDen.Host = "orders.apigw.ingress.localhost:8080"
	rrDen := httptest.NewRecorder()
	br.ServeAPIGW(rrDen, reqDen)
	if rrDen.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 when Lambda resource policy denies APIGW, got %d: %s", rrDen.Code, rrDen.Body.String())
	}

	// 5. Lambda resource policy allowed passes policy check (and hits Lambda service which returns 404 for missing fn).
	br.SetLambdaPolicyChecker(func(_ context.Context, _, _, _, gotFN, gotSrc string) bool {
		return gotFN == fnARN && gotSrc == "arn:aws:execute-api:us-east-1:111111111111:orders/prod/GET/orders/9"
	})
	rrAllow := httptest.NewRecorder()
	br.ServeAPIGW(rrAllow, reqDen)
	if rrAllow.Code == http.StatusInternalServerError {
		t.Fatalf("expected policy check to pass, got 500: %s", rrAllow.Body.String())
	}

	// 6. WAFv2 blocks APIGW request with 403.
	br.SetWAFEvaluator(func(_ context.Context, _, resARN string, _ *http.Request, _ []byte) (bool, int, map[string]string, string) {
		if resARN == "arn:aws:apigateway:us-east-1::/restapis/orders/stages/prod" {
			return true, http.StatusForbidden, map[string]string{"X-WAF": "blocked"}, "blocked-apigw"
		}
		return false, 0, nil, ""
	})
	rrWAF := httptest.NewRecorder()
	br.ServeAPIGW(rrWAF, reqMock)
	if rrWAF.Code != http.StatusForbidden || rrWAF.Header().Get("X-WAF") != "blocked" {
		t.Fatalf("expected 403 WAF block on APIGW, got %d hdr=%v", rrWAF.Code, rrWAF.Header())
	}

	// 7. InvalidateAPIGW / DeleteAPIGWRoute clears cached config.
	br.DeleteAPIGWRoute(sess.ID, "orders")
	br.SetAPIGWFetcher(nil)
	br.SetWAFEvaluator(nil)
	rrGone := httptest.NewRecorder()
	br.ServeAPIGW(rrGone, reqMock)
	if rrGone.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after DeleteAPIGWRoute, got %d", rrGone.Code)
	}
}

func TestM18CloudFrontFullConfigOACBehaviorsErrorsAndWAF(t *testing.T) {
	sess, _, iamStore, eval, _, elbSvc, br := setupM18EdgeEnv(t)
	ctx := context.Background()
	distID := "E123M18"
	distARN := "arn:aws:cloudfront::" + sess.AccountID + ":distribution/" + distID

	xmlDoc := `<Distribution>
		<Id>` + distID + `</Id>
		<ARN>` + distARN + `</ARN>
		<DomainName>e123m18.cloudfront.net</DomainName>
		<DistributionConfig>
			<DefaultRootObject>index.html</DefaultRootObject>
			<Origins>
				<Items>
					<Origin>
						<Id>oac-s3</Id>
						<DomainName>private-oac.s3.us-east-1.amazonaws.com</DomainName>
						<OriginPath>/site</OriginPath>
						<OriginAccessControlId>OAC123</OriginAccessControlId>
						<S3OriginConfig><OriginAccessIdentity></OriginAccessIdentity></S3OriginConfig>
					</Origin>
					<Origin>
						<Id>pub-s3</Id>
						<DomainName>no-oac.s3.us-east-1.amazonaws.com</DomainName>
						<S3OriginConfig><OriginAccessIdentity></OriginAccessIdentity></S3OriginConfig>
					</Origin>
					<Origin>
						<Id>api-alb</Id>
						<DomainName>api.alb.ingress.localhost</DomainName>
						<CustomOriginConfig><OriginProtocolPolicy>http-only</OriginProtocolPolicy></CustomOriginConfig>
					</Origin>
				</Items>
			</Origins>
			<DefaultCacheBehavior>
				<TargetOriginId>oac-s3</TargetOriginId>
				<ViewerProtocolPolicy>allow-all</ViewerProtocolPolicy>
				<MinTTL>5</MinTTL>
				<DefaultTTL>30</DefaultTTL>
				<MaxTTL>60</MaxTTL>
			</DefaultCacheBehavior>
			<CacheBehaviors>
				<Items>
					<CacheBehavior>
						<PathPattern>/api/*</PathPattern>
						<TargetOriginId>api-alb</TargetOriginId>
						<ViewerProtocolPolicy>allow-all</ViewerProtocolPolicy>
						<DefaultTTL>0</DefaultTTL>
					</CacheBehavior>
					<CacheBehavior>
						<PathPattern>/public/*</PathPattern>
						<TargetOriginId>pub-s3</TargetOriginId>
						<ViewerProtocolPolicy>allow-all</ViewerProtocolPolicy>
					</CacheBehavior>
					<CacheBehavior>
						<PathPattern>/secure/*</PathPattern>
						<TargetOriginId>oac-s3</TargetOriginId>
						<ViewerProtocolPolicy>redirect-to-https</ViewerProtocolPolicy>
					</CacheBehavior>
				</Items>
			</CacheBehaviors>
			<CustomErrorResponses>
				<Items>
					<CustomErrorResponse>
						<ErrorCode>404</ErrorCode>
						<ResponsePagePath>/error.html</ResponsePagePath>
						<ResponseCode>200</ResponseCode>
					</CustomErrorResponse>
				</Items>
			</CustomErrorResponses>
		</DistributionConfig>
	</Distribution>`

	dist, ok := parseCFDistributionConfig(sess.AccountID, "us-east-1", xmlDoc)
	if !ok || dist == nil {
		t.Fatalf("parseCFDistributionConfig failed")
	}
	if dist.DefaultRootObject != "index.html" || len(dist.Origins) != 3 || len(dist.CacheBehaviors) != 3 || len(dist.CustomErrorResponses) != 1 {
		t.Fatalf("unexpected parsed dist: %+v", dist)
	}

	// Wire real IAM S3PolicyEvaluator matching main.go logic!
	br.SetS3PolicyEvaluator(func(pctx context.Context, sid, ownerAcct, bucket, key, gotDistARN string, hasOACOrOAI bool) (bool, string) {
		resARN := "arn:aws:s3:::" + bucket + "/" + strings.TrimPrefix(key, "/")
		if hasOACOrOAI {
			dec := eval.Evaluate(pctx, sid, iam.EvalRequest{
				AccountID:    ownerAcct,
				PrincipalARN: "cloudfront.amazonaws.com",
				Action:       "s3:GetObject",
				Resource:     resARN,
				Context: map[string]string{
					"aws:SourceArn":     gotDistARN,
					"aws:SourceAccount": ownerAcct,
				},
			})
			return dec.Allowed, dec.Reason
		}
		dec := eval.EvaluateAnonymousResource(pctx, sid, iam.EvalRequest{
			AccountID: ownerAcct,
			Action:    "s3:GetObject",
			Resource:  resARN,
		})
		return dec.Allowed, dec.Reason
	})
	br.SetCFFetcher(func(_ context.Context, _, _, _, id string) (*CFDistribution, bool) {
		if strings.EqualFold(id, distID) {
			return dist, true
		}
		return nil, false
	})

	// 1. OAC origin WITHOUT bucket policy → 403 AccessDenied!
	reqOACDeny := httptest.NewRequest(http.MethodGet, "http://e123m18.cf.ingress.localhost/", nil)
	reqOACDeny.Host = "e123m18.cf.ingress.localhost:8080"
	rrOACDeny := httptest.NewRecorder()
	br.ServeCloudFront(rrOACDeny, reqOACDeny)
	if rrOACDeny.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when OAC bucket lacks policy, got %d: %s", rrOACDeny.Code, rrOACDeny.Body.String())
	}

	// 2. Non-OAC private bucket → 403 AccessDenied!
	reqPubDeny := httptest.NewRequest(http.MethodGet, "http://e123m18.cf.ingress.localhost/public/secret.txt", nil)
	reqPubDeny.Host = "e123m18.cf.ingress.localhost:8080"
	rrPubDeny := httptest.NewRecorder()
	br.ServeCloudFront(rrPubDeny, reqPubDeny)
	if rrPubDeny.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-OAC private bucket, got %d: %s", rrPubDeny.Code, rrPubDeny.Body.String())
	}

	// 3. Grant bucket policy to cloudfront.amazonaws.com with matching aws:SourceArn → OAC allowed!
	// Also serve object bytes via a stub S3 gateway handler.
	_ = iamStore.SetResourcePolicy(ctx, sess.ID, "arn:aws:s3:::private-oac", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"Service": "cloudfront.amazonaws.com"},
			Action:    iam.StringOrSlice{"s3:GetObject"},
			Resource:  iam.StringOrSlice{"arn:aws:s3:::private-oac/*"},
			Condition: map[string]map[string]any{"StringEquals": {"AWS:SourceArn": distARN}},
		}},
	})
	eval.Invalidate(sess.ID)
	s3Obj := map[string]string{
		"/site/index.html": "<h1>home</h1>",
		"/site/error.html": "<h1>custom-404</h1>",
	}
	br.s3FetchOverride = func(_ context.Context, _ *arena.Session, bucket, p string) (int, http.Header, []byte, error) {
		if body, ok := s3Obj[p]; ok && bucket == "private-oac" {
			h := http.Header{}
			h.Set("Content-Type", "text/html")
			h.Set("Cache-Control", "max-age=120") // clamped to MaxTTL=60
			return http.StatusOK, h, []byte(body), nil
		}
		return http.StatusNotFound, http.Header{"Content-Type": {"text/plain"}}, []byte("NoSuchKey"), nil
	}
	// DefaultRootObject + OriginPath + OAC allowed + Cache-Control clamped to MaxTTL!
	rrHome := httptest.NewRecorder()
	br.ServeCloudFront(rrHome, reqOACDeny)
	if rrHome.Code != http.StatusOK || rrHome.Body.String() != "<h1>home</h1>" {
		t.Fatalf("expected 200 home from OAC S3, got %d: %s", rrHome.Code, rrHome.Body.String())
	}
	if ttl := computeCFTTL(dist.DefaultCacheBehavior, http.Header{"Cache-Control": {"max-age=120"}}, 30); ttl.Seconds() != 60 {
		t.Fatalf("expected Cache-Control max-age=120 clamped to MaxTTL 60s, got %v", ttl)
	}
	if ttl := computeCFTTL(dist.DefaultCacheBehavior, http.Header{"Cache-Control": {"max-age=1"}}, 30); ttl.Seconds() != 5 {
		t.Fatalf("expected Cache-Control max-age=1 clamped to MinTTL 5s, got %v", ttl)
	}

	// 4. CustomErrorResponses: 404 → /error.html with status 200!
	req404 := httptest.NewRequest(http.MethodGet, "http://e123m18.cf.ingress.localhost/missing.html", nil)
	req404.Host = "e123m18.cf.ingress.localhost:8080"
	rr404 := httptest.NewRecorder()
	br.ServeCloudFront(rr404, req404)
	if rr404.Code != http.StatusOK || rr404.Body.String() != "<h1>custom-404</h1>" {
		t.Fatalf("expected custom error page 200 <h1>custom-404</h1>, got %d: %s", rr404.Code, rr404.Body.String())
	}

	// 5. ViewerProtocolPolicy: redirect-to-https returns 301!
	reqHTTP := httptest.NewRequest(http.MethodGet, "http://e123m18.cf.ingress.localhost/secure/doc", nil)
	reqHTTP.Host = "e123m18.cf.ingress.localhost:8080"
	rrRedir := httptest.NewRecorder()
	br.ServeCloudFront(rrRedir, reqHTTP)
	if rrRedir.Code != http.StatusMovedPermanently || rrRedir.Header().Get("Location") != "https://e123m18.cf.ingress.localhost:8080/secure/doc" {
		t.Fatalf("expected 301 redirect-to-https, got %d loc=%q", rrRedir.Code, rrRedir.Header().Get("Location"))
	}

	// 6. POST body, method, and headers preserved to ALB origin!
	_ = elbSvc
	var gotMethod, gotBody, gotHdr string
	br.albOriginOverride = func(_ context.Context, _ *arena.Session, target string, r *http.Request, body []byte, reqURI string) (int, http.Header, []byte, error) {
		gotMethod = r.Method
		gotBody = string(body)
		gotHdr = r.Header.Get("X-Client")
		return http.StatusCreated, http.Header{"Content-Type": {"application/json"}}, []byte(`{"created":true}`), nil
	}
	reqPost := httptest.NewRequest(http.MethodPost, "http://e123m18.cf.ingress.localhost/api/items", strings.NewReader(`{"name":"widget"}`))
	reqPost.Host = "e123m18.cf.ingress.localhost:8080"
	reqPost.Header.Set("X-Client", "cf-test")
	rrPost := httptest.NewRecorder()
	br.ServeCloudFront(rrPost, reqPost)
	if rrPost.Code != http.StatusCreated || gotMethod != "POST" || gotBody != `{"name":"widget"}` || gotHdr != "cf-test" {
		t.Fatalf("ALB POST forwarding mismatch: code=%d method=%q body=%q hdr=%q", rrPost.Code, gotMethod, gotBody, gotHdr)
	}

	// 7. WAFv2 blocks CloudFront distribution request with 403!
	br.SetWAFEvaluator(func(_ context.Context, _, resARN string, _ *http.Request, _ []byte) (bool, int, map[string]string, string) {
		if resARN == distARN {
			return true, http.StatusForbidden, nil, "waf-cf-blocked"
		}
		return false, 0, nil, ""
	})
	rrWAF := httptest.NewRecorder()
	br.ServeCloudFront(rrWAF, reqOACDeny)
	if rrWAF.Code != http.StatusForbidden || !strings.Contains(rrWAF.Body.String(), "waf-cf-blocked") {
		t.Fatalf("expected 403 WAF block on CloudFront, got %d: %s", rrWAF.Code, rrWAF.Body.String())
	}
}

func TestM18EdgeSSRFGuard(t *testing.T) {
	if !isBlockedEdgeHost("169.254.169.254") {
		t.Fatalf("expected metadata IP blocked")
	}
	if !isBlockedEdgeHost("127.0.0.1") {
		t.Fatalf("expected loopback IP blocked")
	}
	if !isBlockedEdgeHost("localhost") {
		t.Fatalf("expected localhost blocked")
	}
	if !isBlockedEdgeHost("aws-arena-core") {
		t.Fatalf("expected control-plane host blocked")
	}
	_ = io.Discard
}
