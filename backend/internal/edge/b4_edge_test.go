package edge

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
)

func TestB4APIGWJWTAuthorizerKeyThrottleMockVTL(t *testing.T) {
	br := NewBridge(nil, nil, nil, nil, nil)
	now := time.Now().Unix()
	makeJWT := func(claims map[string]any) string {
		hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256"}`))
		b, _ := json.Marshal(claims)
		return hdr + "." + base64.RawURLEncoding.EncodeToString(b) + ".sig"
	}
	route := APIGWRouteDef{
		Method: "GET", Path: "/items",
		AuthorizerType: "JWT", JWTIssuer: "https://idp.test", JWTAudience: []string{"api-1"},
		APIKeyRequired: true,
	}
	cfg := &APIGWConfig{
		APIID: "a1", AccountID: "111111111111", Region: "us-east-1",
		APIKeys:   map[string]bool{"secret-key": true},
		RateLimit: 2, BurstLimit: 2,
		StageVariables: map[string]string{"env": "prod"},
	}
	sess := &arena.Session{ID: "s1", AccountID: "111111111111"}

	// Valid JWT passes, expired fails
	reqOK := httptest.NewRequest(http.MethodGet, "/items?name=alice", nil)
	reqOK.Header.Set("Authorization", "Bearer "+makeJWT(map[string]any{"iss": "https://idp.test", "aud": "api-1", "exp": now + 60}))
	reqOK.Header.Set("x-api-key", "secret-key")
	if ok, _, _ := br.evaluateAPIGWAuthorizer(context.Background(), sess, cfg, route, "prod", reqOK); !ok {
		t.Fatalf("expected valid JWT to pass")
	}
	reqExp := httptest.NewRequest(http.MethodGet, "/items", nil)
	reqExp.Header.Set("Authorization", "Bearer "+makeJWT(map[string]any{"iss": "https://idp.test", "aud": "api-1", "exp": now - 10}))
	if ok, st, _ := br.evaluateAPIGWAuthorizer(context.Background(), sess, cfg, route, "prod", reqExp); ok || st != 401 {
		t.Fatalf("expected expired JWT 401, got ok=%v st=%d", ok, st)
	}

	// COGNITO_USER_POOLS authorizer accepts client_id claim
	cogRoute := route
	cogRoute.AuthorizerType = "COGNITO_USER_POOLS"
	reqCog := httptest.NewRequest(http.MethodGet, "/items", nil)
	reqCog.Header.Set("Authorization", "Bearer "+makeJWT(map[string]any{"iss": "https://idp.test", "client_id": "api-1", "exp": now + 60}))
	if ok, _, _ := br.evaluateAPIGWAuthorizer(context.Background(), sess, cfg, cogRoute, "prod", reqCog); !ok {
		t.Fatalf("expected valid COGNITO_USER_POOLS JWT with client_id to pass")
	}

	// API Key & Throttle
	if code, _ := br.checkAPIKeyAndThrottle("s1", cfg, route, httptest.NewRequest(http.MethodGet, "/items", nil)); code != 403 {
		t.Fatalf("expected 403 without x-api-key, got %d", code)
	}
	if code, _ := br.checkAPIKeyAndThrottle("s1", cfg, route, reqOK); code != 0 {
		t.Fatalf("expected 1st throttled call allowed, got %d", code)
	}
	if code, _ := br.checkAPIKeyAndThrottle("s1", cfg, route, reqOK); code != 0 {
		t.Fatalf("expected 2nd throttled call allowed, got %d", code)
	}
	if code, _ := br.checkAPIKeyAndThrottle("s1", cfg, route, reqOK); code != 429 {
		t.Fatalf("expected 3rd call 429, got %d", code)
	}

	// Stage variables & MOCK VTL
	if got := substituteStageVariables("fn-${stageVariables.env}", cfg.StageVariables); got != "fn-prod" {
		t.Fatalf("unexpected stage var sub: %s", got)
	}
	st, body := renderMockResponse(&APIGWIntegration{StatusCode: 201, ResponseBody: `{"user":"$input.params('name')","raw":$input.json('$')}`}, reqOK, []byte(`{"ok":true}`))
	if st != 201 || body != `{"user":"alice","raw":{"ok":true}}` {
		t.Fatalf("unexpected mock VTL response: %d %s", st, body)
	}
}

func TestB4APIGWWebSocketAndManagement(t *testing.T) {
	br := NewBridge(nil, nil, nil, nil, nil)
	connIDCh := make(chan string, 1)
	msgCh := make(chan string, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/@connections/") {
			br.HandleAPIGWManagement(w, r)
			return
		}
		br.ServeAPIGWWebSocket(w, r, func(_ context.Context, connID, routeKey string, body []byte) {
			if routeKey == "$connect" {
				connIDCh <- connID
			} else if routeKey == "ping" {
				msgCh <- string(body)
			}
		})
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.Dial(context.Background(), wsURL, nil)
	if err != nil {
		t.Fatalf("websocket dial: %v", err)
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

	connID := <-connIDCh
	_ = conn.Write(context.Background(), websocket.MessageText, []byte(`{"action":"ping"}`))
	if got := <-msgCh; !strings.Contains(got, `"ping"`) {
		t.Fatalf("unexpected ws message: %s", got)
	}

	// Push back via @connections POST
	resp, err := http.Post(srv.URL+"/@connections/"+connID, "text/plain", bytes.NewBufferString("pong"))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("@connections POST failed: err=%v resp=%v", err, resp)
	}
	_ = resp.Body.Close()
	_, data, err := conn.Read(context.Background())
	if err != nil || string(data) != "pong" {
		t.Fatalf("expected pong from @connections, got %q err=%v", string(data), err)
	}
}

func TestB4CloudFrontSignedHTTPSOnlyFailoverGzip(t *testing.T) {
	now := time.Now().UTC()
	bh := CFCacheBehavior{ViewerProtocolPolicy: "https-only", AllowedMethods: []string{"GET", "HEAD"}, Compress: true}
	reqHTTP := httptest.NewRequest(http.MethodGet, "/a?Expires="+fmt.Sprintf("%d", now.Unix()+60)+"&Signature=x&Key-Pair-Id=K1", nil)
	if checkCFHTTPSOnly(bh, reqHTTP) {
		t.Fatalf("expected https-only to reject plain HTTP")
	}
	reqHTTP.Header.Set("X-Forwarded-Proto", "https")
	if !checkCFHTTPSOnly(bh, reqHTTP) {
		t.Fatalf("expected https-only to accept X-Forwarded-Proto=https")
	}
	if checkCFMethodAllowed(bh, http.MethodDelete) {
		t.Fatalf("expected DELETE rejected")
	}
	if !ValidateCFSignedRequest(reqHTTP, now) {
		t.Fatalf("expected valid signed URL")
	}
	if ValidateCFSignedRequest(reqHTTP, now.Add(2*time.Minute)) {
		t.Fatalf("expected expired signed URL rejected")
	}
	reqHTTP.Header.Set("Accept-Encoding", "gzip")
	if gz, ok := gzipIfRequested(bh, reqHTTP, []byte("hello world")); !ok || len(gz) == 0 {
		t.Fatalf("expected gzip compression")
	}
	// Parse OriginGroups, Compress, and TrustedSigners from CloudFront XML
	cfXML := `<Distribution><Id>EDIST1</Id><DistributionConfig>
		<Origins><Items>
			<Origin><Id>primary</Id><DomainName>p.example.com</DomainName><CustomOriginConfig><HTTPPort>80</HTTPPort><OriginProtocolPolicy>http-only</OriginProtocolPolicy></CustomOriginConfig></Origin>
			<Origin><Id>secondary</Id><DomainName>s.example.com</DomainName><CustomOriginConfig><HTTPPort>80</HTTPPort><OriginProtocolPolicy>http-only</OriginProtocolPolicy></CustomOriginConfig></Origin>
		</Items></Origins>
		<OriginGroups><Items><OriginGroup>
			<Id>og-1</Id>
			<FailoverCriteria><StatusCodes><Items><StatusCode>503</StatusCode></Items></StatusCodes></FailoverCriteria>
			<Members><Items><OriginGroupMember><OriginId>primary</OriginId></OriginGroupMember><OriginGroupMember><OriginId>secondary</OriginId></OriginGroupMember></Items></Members>
		</OriginGroup></Items></OriginGroups>
		<DefaultCacheBehavior><TargetOriginId>og-1</TargetOriginId><ViewerProtocolPolicy>allow-all</ViewerProtocolPolicy><Compress>true</Compress><TrustedSigners><Enabled>true</Enabled></TrustedSigners></DefaultCacheBehavior>
	</DistributionConfig></Distribution>`
	dist, ok := parseCFDistributionConfig("111111111111", "us-east-1", cfXML)
	if !ok || len(dist.OriginGroups) != 1 || !dist.DefaultCacheBehavior.Compress || !dist.DefaultCacheBehavior.TrustedSigners {
		t.Fatalf("unexpected parsed CF distribution: ok=%v dist=%+v", ok, dist)
	}
	if !shouldFailoverStatus(dist.OriginGroups[0], 503) {
		t.Fatalf("expected failover on 503")
	}
	_ = io.Discard
	if !shouldFailoverStatus(CFOriginGroup{}, 503) || shouldFailoverStatus(CFOriginGroup{}, 200) {
		t.Fatalf("unexpected failover status evaluation")
	}

	// Real RSA-SHA1 CloudFront Signed URL verification
	priv, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	exp := time.Now().Add(10 * time.Minute).Unix()
	policy := fmt.Sprintf(`{"Statement":[{"Resource":"https://d123.cloudfront.net/private.txt","Condition":{"DateLessThan":{"AWS:EpochTime":%d}}}]}`, exp)
	sum := sha1.Sum([]byte(policy))
	sigRaw, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA1, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	urlSafeSig := strings.NewReplacer("+", "-", "=", "_", "/", "~").Replace(base64.StdEncoding.EncodeToString(sigRaw))
	signedReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("https://d123.cloudfront.net/private.txt?Expires=%d&Signature=%s&Key-Pair-Id=K123", exp, urlSafeSig), nil)
	signedReq.Host = "d123.cloudfront.net"
	if !ValidateCFSignedRequestWithKey(signedReq, time.Now(), &priv.PublicKey) {
		t.Fatal("expected valid RSA-signed CloudFront URL to pass")
	}
	tampered := httptest.NewRequest(http.MethodGet, fmt.Sprintf("https://d123.cloudfront.net/other.txt?Expires=%d&Signature=%s&Key-Pair-Id=K123", exp, urlSafeSig), nil)
	tampered.Host = "d123.cloudfront.net"
	if ValidateCFSignedRequestWithKey(tampered, time.Now(), &priv.PublicKey) {
		t.Fatal("expected tampered CloudFront URL rejected")
	}

	// CloudFront Function evaluation via goja
	outEvt, err := EvalCloudFrontFunction(`function handler(event) { event.request.headers["x-edge"] = { value: "arena" }; event.request.uri = "/rewritten"; return event.request; }`, map[string]any{
		"request": map[string]any{"uri": "/orig", "headers": map[string]any{}},
	})
	if err != nil || outEvt["uri"] != "/rewritten" {
		t.Fatalf("EvalCloudFrontFunction failed: err=%v out=%+v", err, outEvt)
	}
}
