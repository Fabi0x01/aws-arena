package wafassoc

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func newTestWAFService(t *testing.T) (*Service, *sts.CallerIdentity) {
	t.Helper()
	st, err := db.Open(filepath.Join(t.TempDir(), "waf_m18.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := NewService(ec2cp.NewStore(st))
	caller := &sts.CallerIdentity{SessionID: "s-m18", AccountID: "111111111111"}
	return svc, caller
}

func associate(t *testing.T, svc *Service, caller *sts.CallerIdentity, aclARN, resARN, region string) *httptest.ResponseRecorder {
	t.Helper()
	body := `{"WebACLArn":"` + aclARN + `","ResourceArn":"` + resARN + `"}`
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	rec := httptest.NewRecorder()
	ok := svc.HandleAWS(rec, req, &gateway.ParsedRequest{Service: "wafv2", Operation: "AssociateWebACL", Region: region, RawBody: []byte(body)}, caller)
	if !ok {
		t.Fatalf("AssociateWebACL returned false")
	}
	return rec
}

func TestEmptyAccountAPIGWStageARN(t *testing.T) {
	svc, caller := newTestWAFService(t)
	aclARN := "arn:aws:wafv2:us-east-1:111111111111:regional/webacl/api-acl/1"
	apigwARN := "arn:aws:apigateway:us-east-1::/restapis/abc123/stages/prod"
	apigwWrongReg := "arn:aws:apigateway:eu-west-1::/restapis/abc123/stages/prod"
	albEmpty := "arn:aws:elasticloadbalancing:us-east-1::loadbalancer/app/empty/1"

	if rec := associate(t, svc, caller, aclARN, apigwARN, "us-east-1"); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for empty-account APIGW stage ARN, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := associate(t, svc, caller, aclARN, apigwWrongReg, "us-east-1"); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for wrong-region APIGW stage ARN, got %d", rec.Code)
	}
	if rec := associate(t, svc, caller, aclARN, albEmpty, "us-east-1"); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty-account ALB ARN, got %d", rec.Code)
	}

	// EvaluateRequest finds association for empty-account APIGW stage ARN.
	svc.SetWAFDataFetcher(func(_ context.Context, _, _, _, _ string) (*WebACLData, map[string]*IPSetData, error) {
		return &WebACLData{
			ARN:           aclARN,
			DefaultAction: DefaultAction{Block: &BlockAction{}},
		}, nil, nil
	})
	req := httptest.NewRequest(http.MethodGet, "http://abc123.apigw.ingress.localhost/prod/hello", nil)
	blocked, status, _, _ := svc.EvaluateRequest(context.Background(), caller.SessionID, apigwARN, req, nil)
	if !blocked || status != http.StatusForbidden {
		t.Fatalf("expected blocked 403 on empty-account APIGW stage ARN, got blocked=%v status=%d", blocked, status)
	}
}

func TestWAFv2StatementsAndActions(t *testing.T) {
	svc, caller := newTestWAFService(t)
	ctx := context.Background()
	aclARN := "arn:aws:wafv2:us-east-1:111111111111:regional/webacl/rules-acl/2"
	albARN := "arn:aws:elasticloadbalancing:us-east-1:111111111111:loadbalancer/app/web/1"
	ipSetARN := "arn:aws:wafv2:us-east-1:111111111111:regional/ipset/bad-ips/1"
	if rec := associate(t, svc, caller, aclARN, albARN, "us-east-1"); rec.Code != http.StatusOK {
		t.Fatalf("associate: %d %s", rec.Code, rec.Body.String())
	}

	acl := &WebACLData{
		ARN:           aclARN,
		DefaultAction: DefaultAction{Allow: &AllowAction{}},
		CustomResponseBodies: map[string]CustomResponseBody{
			"denied-body": {ContentType: "application/json", Content: `{"error":"waf-blocked"}`},
		},
		Rules: []Rule{
			{
				Name:     "allow-health",
				Priority: 1,
				Action:   &RuleAction{Allow: &AllowAction{}},
				Statement: Statement{
					ByteMatchStatement: &ByteMatchStatement{
						FieldToMatch:         FieldToMatch{UriPath: &EmptyStruct{}},
						PositionalConstraint: "EXACTLY",
						SearchString:         "/health",
					},
				},
			},
			{
				Name:     "block-ip",
				Priority: 2,
				Action: &RuleAction{Block: &BlockAction{
					CustomResponse: &CustomResponse{
						ResponseCode:            429,
						CustomResponseBodyKey:   "denied-body",
						ResponseHeaders:         []CustomHTTPHeader{{Name: "X-WAF-Rule", Value: "block-ip"}},
					},
				}},
				Statement: Statement{
					IPSetReferenceStatement: &IPSetReferenceStatement{ARN: ipSetARN},
				},
			},
			{
				Name:     "block-admin-path",
				Priority: 3,
				Action:   &RuleAction{Block: &BlockAction{}},
				Statement: Statement{
					ByteMatchStatement: &ByteMatchStatement{
						FieldToMatch:         FieldToMatch{UriPath: &EmptyStruct{}},
						PositionalConstraint: "STARTS_WITH",
						SearchString:         "/admin",
						TextTransformations: []TextTransformation{
							{Priority: 0, Type: "URL_DECODE"},
							{Priority: 1, Type: "LOWERCASE"},
						},
					},
				},
			},
			{
				Name:     "block-regex-header",
				Priority: 4,
				Action:   &RuleAction{Block: &BlockAction{}},
				Statement: Statement{
					RegexMatchStatement: &RegexMatchStatement{
						FieldToMatch: FieldToMatch{SingleHeader: &SingleHeader{Name: "User-Agent"}},
						RegexString:  `(?i)sqlmap|nikto`,
					},
				},
			},
			{
				Name:     "block-large-body",
				Priority: 5,
				Action:   &RuleAction{Block: &BlockAction{}},
				Statement: Statement{
					SizeConstraintStatement: &SizeConstraintStatement{
						FieldToMatch:       FieldToMatch{Body: &EmptyStruct{}},
						ComparisonOperator: "GT",
						Size:               20,
					},
				},
			},
			{
				Name:     "block-sqli",
				Priority: 6,
				Action:   &RuleAction{Block: &BlockAction{}},
				Statement: Statement{
					SqliMatchStatement: &SqliMatchStatement{
						FieldToMatch:        FieldToMatch{QueryString: &EmptyStruct{}},
						TextTransformations: []TextTransformation{{Priority: 0, Type: "URL_DECODE"}},
					},
				},
			},
			{
				Name:     "block-xss",
				Priority: 7,
				Action:   &RuleAction{Block: &BlockAction{}},
				Statement: Statement{
					XssMatchStatement: &XssMatchStatement{
						FieldToMatch:        FieldToMatch{SingleQueryArgument: &SingleQueryArgument{Name: "q"}},
						TextTransformations: []TextTransformation{{Priority: 0, Type: "URL_DECODE"}},
					},
				},
			},
			{
				Name:     "and-or-not",
				Priority: 8,
				Action:   &RuleAction{Block: &BlockAction{}},
				Statement: Statement{
					AndStatement: &AndStatement{
						Statements: []Statement{
							{
								OrStatement: &OrStatement{
									Statements: []Statement{
										{ByteMatchStatement: &ByteMatchStatement{FieldToMatch: FieldToMatch{Method: &EmptyStruct{}}, PositionalConstraint: "EXACTLY", SearchString: "DELETE"}},
										{ByteMatchStatement: &ByteMatchStatement{FieldToMatch: FieldToMatch{Method: &EmptyStruct{}}, PositionalConstraint: "EXACTLY", SearchString: "PUT"}},
									},
								},
							},
							{
								NotStatement: &NotStatement{
									Statement: Statement{
										ByteMatchStatement: &ByteMatchStatement{FieldToMatch: FieldToMatch{SingleHeader: &SingleHeader{Name: "X-Confirm"}}, PositionalConstraint: "EXACTLY", SearchString: "yes"},
									},
								},
							},
						},
					},
				},
			},
		},
	}
	ipSets := map[string]*IPSetData{
		ipSetARN: {ARN: ipSetARN, Addresses: []string{"203.0.113.10/32"}},
	}
	svc.SetWAFDataFetcher(func(_ context.Context, _, _, _, _ string) (*WebACLData, map[string]*IPSetData, error) {
		return acl, ipSets, nil
	})

	// 1. Priority 1 Allow overrides IP block for /health.
	rHealth := httptest.NewRequest(http.MethodGet, "http://web.alb.ingress.localhost/health", nil)
	rHealth.RemoteAddr = "203.0.113.10:5555"
	if blocked, _, _, _ := svc.EvaluateRequest(ctx, caller.SessionID, albARN, rHealth, nil); blocked {
		t.Fatalf("expected /health allowed by priority-1 rule")
	}

	// 2. IPSet blocks RemoteAddr with CustomResponse; spoofed X-Forwarded-For does NOT bypass!
	rIP := httptest.NewRequest(http.MethodGet, "http://web.alb.ingress.localhost/ok", nil)
	rIP.RemoteAddr = "203.0.113.10:5555"
	rIP.Header.Set("X-Forwarded-For", "198.51.100.1")
	blocked, status, hdrs, body := svc.EvaluateRequest(ctx, caller.SessionID, albARN, rIP, nil)
	if !blocked || status != 429 || hdrs["X-Waf-Rule"] != "block-ip" || body != `{"error":"waf-blocked"}` {
		t.Fatalf("expected custom 429 block for bad IP, got blocked=%v status=%d hdrs=%v body=%q", blocked, status, hdrs, body)
	}
	// Spoofed X-Forwarded-For from clean RemoteAddr is NOT blocked.
	rSpoof := httptest.NewRequest(http.MethodGet, "http://web.alb.ingress.localhost/ok", nil)
	rSpoof.RemoteAddr = "198.51.100.1:5555"
	rSpoof.Header.Set("X-Forwarded-For", "203.0.113.10")
	if blocked, _, _, _ := svc.EvaluateRequest(ctx, caller.SessionID, albARN, rSpoof, nil); blocked {
		t.Fatalf("must not trust spoofable X-Forwarded-For for IPSet evaluation")
	}

	// 3. ByteMatch with URL_DECODE + LOWERCASE.
	rAdmin := httptest.NewRequest(http.MethodGet, "http://web.alb.ingress.localhost/%41DMIN/secret", nil)
	rAdmin.RemoteAddr = "198.51.100.2:1234"
	if blocked, status, _, _ := svc.EvaluateRequest(ctx, caller.SessionID, albARN, rAdmin, nil); !blocked || status != 403 {
		t.Fatalf("expected URL-decoded uppercase admin path blocked, got blocked=%v status=%d", blocked, status)
	}

	// 4. RegexMatch on header.
	rRegex := httptest.NewRequest(http.MethodGet, "http://web.alb.ingress.localhost/ok", nil)
	rRegex.RemoteAddr = "198.51.100.2:1234"
	rRegex.Header.Set("User-Agent", "sqlmap/1.8")
	if blocked, _, _, _ := svc.EvaluateRequest(ctx, caller.SessionID, albARN, rRegex, nil); !blocked {
		t.Fatalf("expected sqlmap User-Agent blocked")
	}

	// 5. SizeConstraint on body.
	rSize := httptest.NewRequest(http.MethodPost, "http://web.alb.ingress.localhost/ok", nil)
	rSize.RemoteAddr = "198.51.100.2:1234"
	if blocked, _, _, _ := svc.EvaluateRequest(ctx, caller.SessionID, albARN, rSize, []byte("012345678901234567891")); !blocked {
		t.Fatalf("expected oversized body blocked")
	}
	if blocked, _, _, _ := svc.EvaluateRequest(ctx, caller.SessionID, albARN, rSize, []byte("short")); blocked {
		t.Fatalf("expected short body allowed")
	}

	// 6. SQLi detection.
	rSQL := httptest.NewRequest(http.MethodGet, "http://web.alb.ingress.localhost/items?id=1%20UNION%20SELECT%20password", nil)
	rSQL.RemoteAddr = "198.51.100.2:1234"
	if blocked, _, _, _ := svc.EvaluateRequest(ctx, caller.SessionID, albARN, rSQL, nil); !blocked {
		t.Fatalf("expected SQLi query blocked")
	}

	// 7. XSS detection.
	rXSS := httptest.NewRequest(http.MethodGet, "http://web.alb.ingress.localhost/search?q=%3Cscript%3Ealert(1)%3C/script%3E", nil)
	rXSS.RemoteAddr = "198.51.100.2:1234"
	if blocked, _, _, _ := svc.EvaluateRequest(ctx, caller.SessionID, albARN, rXSS, nil); !blocked {
		t.Fatalf("expected XSS query arg blocked")
	}

	// 8. And/Or/Not combinators.
	rDel := httptest.NewRequest(http.MethodDelete, "http://web.alb.ingress.localhost/item", nil)
	rDel.RemoteAddr = "198.51.100.2:1234"
	if blocked, _, _, _ := svc.EvaluateRequest(ctx, caller.SessionID, albARN, rDel, nil); !blocked {
		t.Fatalf("expected DELETE without X-Confirm blocked")
	}
	rDel.Header.Set("X-Confirm", "yes")
	if blocked, _, _, _ := svc.EvaluateRequest(ctx, caller.SessionID, albARN, rDel, nil); blocked {
		t.Fatalf("expected DELETE with X-Confirm: yes allowed")
	}
}

func TestWAFv2RateBasedAndClearSessionAndWireJSON(t *testing.T) {
	svc, caller := newTestWAFService(t)
	ctx := context.Background()
	aclARN := "arn:aws:wafv2:us-east-1:111111111111:regional/webacl/rate-acl/3"
	albARN := "arn:aws:elasticloadbalancing:us-east-1:111111111111:loadbalancer/app/rate/1"
	if rec := associate(t, svc, caller, aclARN, albARN, "us-east-1"); rec.Code != http.StatusOK {
		t.Fatalf("associate: %d", rec.Code)
	}

	// Verify ParseWebACLJSON decodes base64 SearchString properly.
	b64 := base64.StdEncoding.EncodeToString([]byte("/secret"))
	wire := `{"WebACL":{"ARN":"` + aclARN + `","DefaultAction":{"Allow":{}},"Rules":[{"Name":"byte-rule","Priority":1,"Action":{"Block":{}},"Statement":{"ByteMatchStatement":{"SearchString":"` + b64 + `","FieldToMatch":{"UriPath":{}},"PositionalConstraint":"STARTS_WITH","TextTransformations":[{"Priority":0,"Type":"LOWERCASE"}]}}},{"Name":"rate-rule","Priority":2,"Action":{"Block":{}},"Statement":{"RateBasedStatement":{"Limit":3,"EvaluationWindowSec":60}}}]}}`
	parsed, err := ParseWebACLJSON([]byte(wire))
	if err != nil {
		t.Fatalf("ParseWebACLJSON: %v", err)
	}
	svc.SetWAFDataFetcher(func(_ context.Context, _, _, _, _ string) (*WebACLData, map[string]*IPSetData, error) {
		return parsed, nil, nil
	})

	// Secret path blocked via decoded base64 SearchString.
	rSecret := httptest.NewRequest(http.MethodGet, "http://rate.alb.ingress.localhost/SECRET/x", nil)
	rSecret.RemoteAddr = "198.51.100.9:1000"
	if blocked, _, _, _ := svc.EvaluateRequest(ctx, caller.SessionID, albARN, rSecret, nil); !blocked {
		t.Fatalf("expected /SECRET/x blocked by parsed wire ByteMatchStatement")
	}

	// Rate limit 3: first 3 allowed, 4th blocked.
	for i := 1; i <= 3; i++ {
		r := httptest.NewRequest(http.MethodGet, "http://rate.alb.ingress.localhost/ok", nil)
		r.RemoteAddr = "198.51.100.5:1000"
		if blocked, _, _, _ := svc.EvaluateRequest(ctx, caller.SessionID, albARN, r, nil); blocked {
			t.Fatalf("request %d should be allowed under limit 3", i)
		}
	}
	r4 := httptest.NewRequest(http.MethodGet, "http://rate.alb.ingress.localhost/ok", nil)
	r4.RemoteAddr = "198.51.100.5:1000"
	if blocked, status, _, _ := svc.EvaluateRequest(ctx, caller.SessionID, albARN, r4, nil); !blocked || status != 403 {
		t.Fatalf("request 4 should be blocked over limit 3, got blocked=%v status=%d", blocked, status)
	}

	// ClearSession resets rate counter and cache.
	svc.ClearSession(caller.SessionID)
	rReset := httptest.NewRequest(http.MethodGet, "http://rate.alb.ingress.localhost/ok", nil)
	rReset.RemoteAddr = "198.51.100.5:1000"
	if blocked, _, _, _ := svc.EvaluateRequest(ctx, caller.SessionID, albARN, rReset, nil); blocked {
		t.Fatalf("expected request allowed after ClearSession reset")
	}
}

func TestM18WAFSecurityHardening(t *testing.T) {
	svc, callerA := newTestWAFService(t)
	callerB := &sts.CallerIdentity{SessionID: callerA.SessionID, AccountID: "222222222222"}
	ctx := context.Background()

	// 1. Cross-account isolation for empty-account APIGW stage ARN.
	aclA := "arn:aws:wafv2:us-east-1:111111111111:regional/webacl/acl-a/1"
	aclB := "arn:aws:wafv2:us-east-1:222222222222:regional/webacl/acl-b/2"
	stageARN := "arn:aws:apigateway:us-east-1::/restapis/shared/stages/prod"
	if rec := associate(t, svc, callerA, aclA, stageARN, "us-east-1"); rec.Code != http.StatusOK {
		t.Fatalf("associate A: %d", rec.Code)
	}
	if rec := associate(t, svc, callerB, aclB, stageARN, "us-east-1"); rec.Code != http.StatusOK {
		t.Fatalf("associate B: %d", rec.Code)
	}
	svc.SetWAFDataFetcher(func(_ context.Context, _, acctID, _, webACLARN string) (*WebACLData, map[string]*IPSetData, error) {
		if webACLARN == aclA {
			return &WebACLData{
				ARN: aclA,
				DefaultAction: DefaultAction{Block: &BlockAction{
					CustomResponse: &CustomResponse{
						ResponseCode: 418,
						ResponseHeaders: []CustomHTTPHeader{
							{Name: "content-type", Value: "application/json"},
							{Name: "X-CRLF", Value: "bad\r\nInjected: 1"},
							{Name: "Transfer-Encoding", Value: "chunked"},
							{Name: "Proxy-Authenticate", Value: "Basic"},
							{Name: "Host", Value: "evil"},
							{Name: "X-Good", Value: "ok"},
						},
					},
				}},
			}, nil, nil
		}
		return &WebACLData{ARN: aclB, DefaultAction: DefaultAction{Allow: &AllowAction{}}}, nil, nil
	})
	req := httptest.NewRequest(http.MethodGet, "http://shared.apigw.ingress.localhost/prod/x", nil)
	req.RemoteAddr = "198.51.100.1:1000"
	blockedA, statusA, hdrsA, _ := svc.EvaluateRequestForAccount(ctx, callerA.SessionID, callerA.AccountID, stageARN, req, nil)
	if !blockedA || statusA != 418 {
		t.Fatalf("expected account A blocked with DefaultAction custom 418, got blocked=%v status=%d", blockedA, statusA)
	}
	if hdrsA["Content-Type"] != "application/json" || hdrsA["X-Good"] != "ok" {
		t.Fatalf("expected canonical Content-Type override and X-Good=ok, got %v", hdrsA)
	}
	for _, bad := range []string{"X-Crlf", "X-CRLF", "Transfer-Encoding", "Proxy-Authenticate", "Host"} {
		if _, exists := hdrsA[bad]; exists {
			t.Fatalf("expected forbidden header %q stripped, got %v", bad, hdrsA)
		}
	}
	if blockedB, _, _, _ := svc.EvaluateRequestForAccount(ctx, callerB.SessionID, callerB.AccountID, stageARN, req, nil); blockedB {
		t.Fatalf("account B must NOT inherit account A's WAF block on empty-account APIGW stage ARN")
	}
	if blockedAmb, _, _, _ := svc.EvaluateRequest(ctx, callerA.SessionID, stageARN, req, nil); blockedAmb {
		t.Fatalf("ambiguous unscoped lookup across accounts must fail closed (not leak A to B)")
	}

	// 2. rateWindows scoped per WebACL ARN (same rule name does not share counters).
	alb1 := "arn:aws:elasticloadbalancing:us-east-1:111111111111:loadbalancer/app/r1/1"
	alb2 := "arn:aws:elasticloadbalancing:us-east-1:111111111111:loadbalancer/app/r2/2"
	aclR1 := "arn:aws:wafv2:us-east-1:111111111111:regional/webacl/r1/1"
	aclR2 := "arn:aws:wafv2:us-east-1:111111111111:regional/webacl/r2/2"
	_ = associate(t, svc, callerA, aclR1, alb1, "us-east-1")
	_ = associate(t, svc, callerA, aclR2, alb2, "us-east-1")
	svc.SetWAFDataFetcher(func(_ context.Context, _, _, _, arn string) (*WebACLData, map[string]*IPSetData, error) {
		return &WebACLData{
			ARN:           arn,
			DefaultAction: DefaultAction{Allow: &AllowAction{}},
			Rules: []Rule{{
				Name:     "shared-rate-name",
				Priority: 1,
				Action:   &RuleAction{Block: &BlockAction{}},
				Statement: Statement{
					RateBasedStatement: &RateBasedStatement{Limit: 1, EvaluationWindowSec: 60},
				},
			}},
		}, nil, nil
	})
	if b, _, _, _ := svc.EvaluateRequestForAccount(ctx, callerA.SessionID, callerA.AccountID, alb1, req, nil); b {
		t.Fatalf("first request on alb1 should pass")
	}
	if b, _, _, _ := svc.EvaluateRequestForAccount(ctx, callerA.SessionID, callerA.AccountID, alb2, req, nil); b {
		t.Fatalf("first request on alb2 must NOT share rate counter with alb1")
	}
	if b, _, _, _ := svc.EvaluateRequestForAccount(ctx, callerA.SessionID, callerA.AccountID, alb1, req, nil); !b {
		t.Fatalf("second request on alb1 should be rate-limited")
	}

	// 3. Invalid regex is negatively cached and NotStatement does NOT invert the error into a block.
	albBad := "arn:aws:elasticloadbalancing:us-east-1:111111111111:loadbalancer/app/badre/3"
	aclBad := "arn:aws:wafv2:us-east-1:111111111111:regional/webacl/badre/3"
	_ = associate(t, svc, callerA, aclBad, albBad, "us-east-1")
	svc.SetWAFDataFetcher(func(_ context.Context, _, _, _, arn string) (*WebACLData, map[string]*IPSetData, error) {
		return &WebACLData{
			ARN:           arn,
			DefaultAction: DefaultAction{Allow: &AllowAction{}},
			Rules: []Rule{
				{
					Name:     "not-invalid-regex",
					Priority: 1,
					Action:   &RuleAction{Block: &BlockAction{}},
					Statement: Statement{
						NotStatement: &NotStatement{
							Statement: Statement{
								RegexMatchStatement: &RegexMatchStatement{
									FieldToMatch: FieldToMatch{UriPath: &EmptyStruct{}},
									RegexString:  "[unclosed",
								},
							},
						},
					},
				},
				{
					Name:     "unknown-pos",
					Priority: 2,
					Action:   &RuleAction{Block: &BlockAction{}},
					Statement: Statement{
						ByteMatchStatement: &ByteMatchStatement{
							FieldToMatch:         FieldToMatch{UriPath: &EmptyStruct{}},
							PositionalConstraint: "BOGUS_CONSTRAINT",
							SearchString:         "/",
						},
					},
				},
			},
		}, nil, nil
	})
	if b, _, _, _ := svc.EvaluateRequestForAccount(ctx, callerA.SessionID, callerA.AccountID, albBad, req, nil); b {
		t.Fatalf("NotStatement over invalid regex and unknown PositionalConstraint must NOT block")
	}
	svc.regexMu.RLock()
	ent, cached := svc.regexCache["[unclosed"]
	svc.regexMu.RUnlock()
	if !cached || ent.err == nil {
		t.Fatalf("expected invalid regex negatively cached")
	}

	// 4. Stale ACL cache preserved on transient fetch error.
	albStale := "arn:aws:elasticloadbalancing:us-east-1:111111111111:loadbalancer/app/stale/4"
	aclStale := "arn:aws:wafv2:us-east-1:111111111111:regional/webacl/stale/4"
	_ = associate(t, svc, callerA, aclStale, albStale, "us-east-1")
	failFetch := false
	svc.SetWAFDataFetcher(func(_ context.Context, _, _, _, arn string) (*WebACLData, map[string]*IPSetData, error) {
		if failFetch {
			return nil, nil, errors.New("transient error")
		}
		return &WebACLData{ARN: arn, DefaultAction: DefaultAction{Block: &BlockAction{}}}, nil, nil
	})
	if b, _, _, _ := svc.EvaluateRequestForAccount(ctx, callerA.SessionID, callerA.AccountID, albStale, req, nil); !b {
		t.Fatalf("expected initial block on stale test ACL")
	}
	failFetch = true
	svc.cacheMu.Lock()
	if e, ok := svc.aclCache[callerA.SessionID+"|"+aclStale]; ok {
		e.expiresAt = e.expiresAt.Add(-time.Hour)
		svc.aclCache[callerA.SessionID+"|"+aclStale] = e
	}
	svc.cacheMu.Unlock()
	if b, _, _, _ := svc.EvaluateRequestForAccount(ctx, callerA.SessionID, callerA.AccountID, albStale, req, nil); !b {
		t.Fatalf("expected stale cached ACL preserved on transient fetch error")
	}

	// 5. Cold cache + fetch failure fails closed with 503.
	albCold := "arn:aws:elasticloadbalancing:us-east-1:111111111111:loadbalancer/app/cold/5"
	aclCold := "arn:aws:wafv2:us-east-1:111111111111:regional/webacl/cold/5"
	_ = associate(t, svc, callerA, aclCold, albCold, "us-east-1")
	blockedCold, statusCold, _, _ := svc.EvaluateRequestForAccount(ctx, callerA.SessionID, callerA.AccountID, albCold, req, nil)
	if !blockedCold || statusCold != http.StatusServiceUnavailable {
		t.Fatalf("expected cold-cache fetch failure to fail closed with 503, got blocked=%v status=%d", blockedCold, statusCold)
	}
}
