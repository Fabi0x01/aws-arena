package elbv2

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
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

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/reconciler"
	"github.com/Fabi0x01/aws-arena/backend/internal/route53"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

// startMockConnectServer spins up a mock vpc-agent HTTP CONNECT server validating token
// and piping raw TCP to the requested target host:port.
func startMockConnectServer(t *testing.T, expectedToken string) (addr string, closeFn func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock connect: %v", err)
	}
	var wg sync.WaitGroup
	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(client net.Conn) {
				defer wg.Done()
				defer client.Close()
				br := bufio.NewReader(client)
				req, err := http.ReadRequest(br)
				if err != nil {
					return
				}
				if req.Method != http.MethodConnect {
					_, _ = io.WriteString(client, "HTTP/1.1 405 Method Not Allowed\r\nContent-Length: 0\r\n\r\n")
					return
				}
				if req.Header.Get(TunnelTokenHeader) != expectedToken {
					_, _ = io.WriteString(client, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n")
					return
				}
				target := req.Host
				if target == "" {
					target = req.URL.Host
				}
				up, err := net.DialTimeout("tcp", target, 2*time.Second)
				if err != nil {
					_, _ = io.WriteString(client, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
					return
				}
				defer up.Close()
				_, _ = io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n")
				var cr io.Reader = client
				if br.Buffered() > 0 {
					cr = io.MultiReader(io.LimitReader(br, int64(br.Buffered())), client)
				}
				var pwg sync.WaitGroup
				pwg.Add(2)
				go func() {
					defer pwg.Done()
					_, _ = io.Copy(up, cr)
					closeWrite(up)
				}()
				go func() {
					defer pwg.Done()
					_, _ = io.Copy(client, up)
					closeWrite(client)
				}()
				pwg.Wait()
			}(c)
		}
	}()
	return ln.Addr().String(), func() {
		_ = ln.Close()
		<-acceptDone
		wg.Wait()
	}
}

func TestTunnelDialerAndStreamingALBProxy(t *testing.T) {
	const tok = "m18-secret-token"
	tunnelAddr, stopTunnel := startMockConnectServer(t, tok)
	defer stopTunnel()

	// Bad token rejected cleanly without panic.
	badDial := TunnelDialer(tunnelAddr, "wrong-token")
	if _, err := badDial(context.Background(), "tcp", "127.0.0.1:80"); err == nil {
		t.Fatalf("expected error for wrong tunnel token")
	}
	// Empty routerMgmtIP fails cleanly without panic.
	emptyDial := TunnelDialer("", tok)
	if _, err := emptyDial(context.Background(), "tcp", "127.0.0.1:80"); err == nil {
		t.Fatalf("expected error for empty routerMgmtIP")
	}

	// Upstream server echoes method, headers, cookies, body, and supports streaming + exact status.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/echo":
			body, _ := io.ReadAll(r.Body)
			w.Header().Set("X-Upstream-Custom", "resp-val")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"method":            r.Method,
				"custom_header":     r.Header.Get("X-Client-Header"),
				"cookie":            r.Header.Get("Cookie"),
				"body":              string(body),
				"x_forwarded_for":   r.Header.Get("X-Forwarded-For"),
				"x_forwarded_proto": r.Header.Get("X-Forwarded-Proto"),
				"x_forwarded_port":  r.Header.Get("X-Forwarded-Port"),
			})
		case "/missing":
			w.Header().Set("X-Err", "not-here")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("custom-404"))
		case "/stream":
			w.Header().Set("Content-Type", "text/plain")
			fl, _ := w.(http.Flusher)
			for i := 1; i <= 3; i++ {
				fmt.Fprintf(w, "chunk-%d\n", i)
				if fl != nil {
					fl.Flush()
				}
			}
		}
	}))
	defer upstream.Close()
	upHost, upPortStr, _ := net.SplitHostPort(upstream.Listener.Addr().String())
	var upPort int
	_, _ = fmt.Sscanf(upPortStr, "%d", &upPort)

	proxy := NewStreamingReverseProxy(tunnelAddr, tok, upHost, upPort, "https", 8443)

	// 1. POST with custom header, cookie, body -> 201 + X-Forwarded-* + custom response header.
	req := httptest.NewRequest(http.MethodPost, "https://app.alb.ingress.localhost/echo?a=1", strings.NewReader(`{"hello":"world"}`))
	req.RemoteAddr = "203.0.113.7:54321"
	req.Header.Set("X-Client-Header", "abc-123")
	req.AddCookie(&http.Cookie{Name: "session", Value: "s42"})
	rr := httptest.NewRecorder()
	proxy.ServeHTTP(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d body=%s", rr.Code, rr.Body.String())
	}
	if rr.Header().Get("X-Upstream-Custom") != "resp-val" {
		t.Fatalf("missing X-Upstream-Custom header: %+v", rr.Header())
	}
	var echoed map[string]string
	if err := json.Unmarshal(rr.Body.Bytes(), &echoed); err != nil {
		t.Fatalf("unmarshal echo: %v", err)
	}
	if echoed["method"] != "POST" || echoed["custom_header"] != "abc-123" || !strings.Contains(echoed["cookie"], "session=s42") || echoed["body"] != `{"hello":"world"}` {
		t.Fatalf("echo mismatch: %+v", echoed)
	}
	if !strings.Contains(echoed["x_forwarded_for"], "203.0.113.7") || echoed["x_forwarded_proto"] != "https" || echoed["x_forwarded_port"] != "8443" {
		t.Fatalf("X-Forwarded-* mismatch: %+v", echoed)
	}

	// 2. Exact 404 preserved.
	req404 := httptest.NewRequest(http.MethodGet, "http://app.alb.ingress.localhost/missing", nil)
	rr404 := httptest.NewRecorder()
	proxy.ServeHTTP(rr404, req404)
	if rr404.Code != http.StatusNotFound || rr404.Header().Get("X-Err") != "not-here" || rr404.Body.String() != "custom-404" {
		t.Fatalf("404 mismatch: code=%d headers=%+v body=%q", rr404.Code, rr404.Header(), rr404.Body.String())
	}

	// 3. Streaming chunks preserved.
	reqStr := httptest.NewRequest(http.MethodGet, "http://app.alb.ingress.localhost/stream", nil)
	rrStr := httptest.NewRecorder()
	proxy.ServeHTTP(rrStr, reqStr)
	if rrStr.Code != http.StatusOK || rrStr.Body.String() != "chunk-1\nchunk-2\nchunk-3\n" {
		t.Fatalf("stream mismatch: code=%d body=%q", rrStr.Code, rrStr.Body.String())
	}

	// 4. Unreachable upstream returns 502 Bad Gateway.
	badProxy := NewStreamingReverseProxy(tunnelAddr, "wrong", upHost, upPort, "http", 8080)
	rr502 := httptest.NewRecorder()
	badProxy.ServeHTTP(rr502, httptest.NewRequest(http.MethodGet, "http://app.alb.ingress.localhost/", nil))
	if rr502.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on dial failure, got %d", rr502.Code)
	}
}

func TestProxyNLBTCPBidirectional(t *testing.T) {
	const tok = "nlb-tok"
	tunnelAddr, stopTunnel := startMockConnectServer(t, tok)
	defer stopTunnel()

	// Raw TCP echo server simulating an NLB backend.
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo: %v", err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf, _ := io.ReadAll(conn)
				_, _ = conn.Write(append([]byte("ECHO:"), buf...))
			}(c)
		}
	}()
	echoHost, echoPortStr, _ := net.SplitHostPort(echoLn.Addr().String())
	var echoPort int
	_, _ = fmt.Sscanf(echoPortStr, "%d", &echoPort)

	payload := []byte("raw-tcp-payload-12345")

	// Real TCP half-close verification.
	frontLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen front: %v", err)
	}
	defer frontLn.Close()
	done := make(chan error, 1)
	go func() {
		c, err := frontLn.Accept()
		if err != nil {
			done <- err
			return
		}
		defer c.Close()
		done <- ProxyNLBTCP(context.Background(), c, tunnelAddr, tok, echoHost, echoPort)
	}()

	dialed, err := net.Dial("tcp", frontLn.Addr().String())
	if err != nil {
		t.Fatalf("dial front: %v", err)
	}
	defer dialed.Close()
	if _, err := dialed.Write(payload); err != nil {
		t.Fatalf("write: %v", err)
	}
	closeWrite(dialed)
	got, err := io.ReadAll(dialed)
	if err != nil {
		t.Fatalf("readAll: %v", err)
	}
	if !bytes.Equal(got, append([]byte("ECHO:"), payload...)) {
		t.Fatalf("NLB TCP echo mismatch: got %q", string(got))
	}
	if err := <-done; err != nil {
		t.Fatalf("ProxyNLBTCP returned error: %v", err)
	}
}

func TestELBv2RichRulesActionsLambdaStickyCertsAndHealthThresholds(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "elb-m18.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	fake := dockerctl.NewFakeClient()
	ec2Store := ec2cp.NewStore(d)
	rec := reconciler.New(fake, ec2Store, reconciler.Config{RouterImage: "aws-arena/vpc-router:local"})
	svc := NewService(NewStore(d), ec2Store, rec, fake)

	ctx := context.Background()
	sid := "s-m18"
	acct := "111111111111"
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: acct}

	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", AccountID: acct, Region: "us-east-1", CidrBlock: "10.0.0.0/16"})
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "subnet", "sub-1", ec2cp.Subnet{ID: "sub-1", VpcID: "vpc-1", AccountID: acct, Region: "us-east-1", CidrBlock: "10.0.1.0/24"})
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "sg", "sg-1", ec2cp.SecurityGroup{
		ID: "sg-1", VpcID: "vpc-1", AccountID: acct, Region: "us-east-1",
		Ingress: []ec2cp.SGRule{{Protocol: "tcp", FromPort: 80, ToPort: 80, CidrIP: "0.0.0.0/0"}},
	})
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "instance", "i-a", ec2cp.Instance{
		ID: "i-a", AccountID: acct, Region: "us-east-1", VpcID: "vpc-1", SubnetID: "sub-1",
		PrivateIP: "10.0.1.10", State: "running", SecurityGroupIDs: []string{"sg-1"},
	})
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "instance", "i-b", ec2cp.Instance{
		ID: "i-b", AccountID: acct, Region: "us-east-1", VpcID: "vpc-1", SubnetID: "sub-1",
		PrivateIP: "10.0.1.11", State: "running", SecurityGroupIDs: []string{"sg-1"},
	})

	call := func(vals url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rr := httptest.NewRecorder()
		p := &gateway.ParsedRequest{Service: "elasticloadbalancing", Operation: vals.Get("Action"), Region: "us-east-1", Protocol: "query"}
		svc.HandleAWS(rr, req, p, caller)
		return rr
	}

	lbRec := call(url.Values{"Action": {"CreateLoadBalancer"}, "Name": {"rich"}, "Subnets.member.1": {"sub-1"}, "SecurityGroups.member.1": {"sg-1"}})
	lbARN := extractTag(lbRec.Body.String(), "LoadBalancerArn")
	tgARec := call(url.Values{"Action": {"CreateTargetGroup"}, "Name": {"tg-a"}, "VpcId": {"vpc-1"}, "Port": {"80"}})
	tgA := extractTag(tgARec.Body.String(), "TargetGroupArn")
	tgBRec := call(url.Values{"Action": {"CreateTargetGroup"}, "Name": {"tg-b"}, "VpcId": {"vpc-1"}, "Port": {"80"}})
	tgB := extractTag(tgBRec.Body.String(), "TargetGroupArn")
	tgLamRec := call(url.Values{"Action": {"CreateTargetGroup"}, "Name": {"tg-lam"}, "VpcId": {"vpc-1"}, "TargetType": {"lambda"}})
	tgLam := extractTag(tgLamRec.Body.String(), "TargetGroupArn")
	if tgLam == "" {
		t.Fatalf("expected lambda TG created, got %d %s", tgLamRec.Code, tgLamRec.Body.String())
	}

	call(url.Values{"Action": {"RegisterTargets"}, "TargetGroupArn": {tgA}, "Targets.member.1.Id": {"i-a"}, "Targets.member.1.Port": {"80"}})
	call(url.Values{"Action": {"RegisterTargets"}, "TargetGroupArn": {tgB}, "Targets.member.1.Id": {"i-b"}, "Targets.member.1.Port": {"80"}})
	lamARN := "arn:aws:lambda:us-east-1:111111111111:function:alb-fn"
	if r := call(url.Values{"Action": {"RegisterTargets"}, "TargetGroupArn": {tgLam}, "Targets.member.1.Id": {lamARN}}); r.Code != http.StatusOK {
		t.Fatalf("expected lambda target registered, got %d %s", r.Code, r.Body.String())
	}

	// HTTP listener (port 80) + HTTPS listener (port 443) with Certificates/SslPolicy/AlpnPolicy.
	lsHTTP := extractTag(call(url.Values{
		"Action":                                           {"CreateListener"},
		"LoadBalancerArn":                                  {lbARN},
		"Port":                                             {"80"},
		"Protocol":                                         {"HTTP"},
		"DefaultActions.member.1.Type":                     {"redirect"},
		"DefaultActions.member.1.RedirectConfig.Protocol":  {"HTTPS"},
		"DefaultActions.member.1.RedirectConfig.Port":      {"443"},
		"DefaultActions.member.1.RedirectConfig.Path":      {"/secure"},
		"DefaultActions.member.1.RedirectConfig.StatusCode": {"HTTP_301"},
	}).Body.String(), "ListenerArn")
	if lsHTTP == "" {
		t.Fatalf("HTTP CreateListener failed")
	}
	certARN := "arn:aws:acm:us-east-1:111111111111:certificate/abc-123"
	lsHTTPSRec := call(url.Values{
		"Action":                                {"CreateListener"},
		"LoadBalancerArn":                       {lbARN},
		"Port":                                  {"443"},
		"Protocol":                              {"HTTPS"},
		"SslPolicy":                             {"ELBSecurityPolicy-TLS13-1-2-2021-06"},
		"AlpnPolicy.PolicyName.member.1":        {"HTTP2Optional"},
		"Certificates.member.1.CertificateArn":  {certARN},
		"DefaultActions.member.1.Type":          {"fixed-response"},
		"DefaultActions.member.1.FixedResponseConfig.StatusCode":  {"200"},
		"DefaultActions.member.1.FixedResponseConfig.ContentType": {"application/json"},
		"DefaultActions.member.1.FixedResponseConfig.MessageBody": {`{"tls":true}`},
	})
	lsHTTPS := extractTag(lsHTTPSRec.Body.String(), "ListenerArn")
	if lsHTTPS == "" {
		t.Fatalf("HTTPS CreateListener failed: %s", lsHTTPSRec.Body.String())
	}
	descLs := call(url.Values{"Action": {"DescribeListeners"}, "LoadBalancerArn": {lbARN}}).Body.String()
	if !strings.Contains(descLs, certARN) || !strings.Contains(descLs, "ELBSecurityPolicy-TLS13-1-2-2021-06") {
		t.Fatalf("DescribeListeners missing cert/sslPolicy: %s", descLs)
	}

	// Port 80 matches redirect 301.
	rr80 := svc.RouteRequest(ctx, sid, RouteReq{Host: "rich.alb.ingress.localhost", Port: 80, Protocol: "HTTP", Method: "GET", Path: "/"})
	if !rr80.Matched || rr80.RedirectStatus != 301 || rr80.RedirectLocation != "https://rich.alb.ingress.localhost:443/secure" {
		t.Fatalf("expected 301 redirect, got %+v", rr80)
	}

	// Port 443 matches fixed-response ContentType.
	rr443 := svc.RouteRequest(ctx, sid, RouteReq{Host: "rich.alb.ingress.localhost", Port: 443, Protocol: "HTTPS", Method: "GET", Path: "/"})
	if !rr443.Matched || rr443.FixedStatus != 200 || rr443.FixedContentType != "application/json" || rr443.FixedBody != `{"tls":true}` {
		t.Fatalf("expected HTTPS fixed-response JSON, got %+v", rr443)
	}

	// Rule 10: http-request-method + http-header + query-string + source-ip -> lambda target.
	call(url.Values{
		"Action":                                                        {"CreateRule"},
		"ListenerArn":                                                   {lsHTTPS},
		"Priority":                                                      {"10"},
		"Conditions.member.1.Field":                                     {"http-request-method"},
		"Conditions.member.1.HttpRequestMethodConfig.Values.member.1":   {"POST"},
		"Conditions.member.2.Field":                                     {"http-header"},
		"Conditions.member.2.HttpHeaderConfig.HttpHeaderName":           {"X-Env"},
		"Conditions.member.2.HttpHeaderConfig.Values.member.1":          {"canary"},
		"Conditions.member.3.Field":                                     {"query-string"},
		"Conditions.member.3.QueryStringConfig.Values.member.1.Key":     {"mode"},
		"Conditions.member.3.QueryStringConfig.Values.member.1.Value":   {"fast"},
		"Conditions.member.4.Field":                                     {"source-ip"},
		"Conditions.member.4.SourceIpConfig.Values.member.1":            {"198.51.100.0/24"},
		"Actions.member.1.Type":                                         {"forward"},
		"Actions.member.1.TargetGroupArn":                               {tgLam},
	})

	// Non-matching source-ip falls through to fixed-response.
	noMatch := svc.RouteRequest(ctx, sid, RouteReq{
		Host: "rich.alb.ingress.localhost", Port: 443, Protocol: "HTTPS", Method: "POST", Path: "/fn",
		Query: url.Values{"mode": {"fast"}}, Headers: http.Header{"X-Env": {"canary"}}, SourceIP: "203.0.113.5",
	})
	if noMatch.TargetType == "lambda" {
		t.Fatalf("expected source-ip mismatch to fall through, got %+v", noMatch)
	}

	// Matching all 4 conditions routes to lambda target and builds standard ALB event envelope.
	matchLam := svc.RouteRequest(ctx, sid, RouteReq{
		Host: "rich.alb.ingress.localhost", Port: 443, Protocol: "HTTPS", Method: "POST", Path: "/fn",
		Query: url.Values{"mode": {"fast"}}, Headers: http.Header{"X-Env": {"canary"}}, SourceIP: "198.51.100.42",
	})
	if matchLam.TargetType != "lambda" || matchLam.LambdaARN != lamARN {
		t.Fatalf("expected lambda target route, got %+v", matchLam)
	}
	var gotEvent LambdaEvent
	svc.SetLambdaInvoker(func(_ context.Context, _, _, _, fnARN string, event []byte) ([]byte, error) {
		if fnARN != lamARN {
			t.Fatalf("unexpected lambda ARN: %s", fnARN)
		}
		if err := json.Unmarshal(event, &gotEvent); err != nil {
			t.Fatalf("unmarshal lambda event: %v", err)
		}
		return json.Marshal(LambdaResponse{
			StatusCode: 202, Headers: map[string]string{"Content-Type": "text/plain"},
			Body: base64.StdEncoding.EncodeToString([]byte("hi-lambda")), IsBase64Encoded: true,
		})
	})
	httpReq := httptest.NewRequest(http.MethodPost, "/fn?mode=fast", strings.NewReader("req-body"))
	httpReq.Header.Set("X-Env", "canary")
	lamResp, err := svc.InvokeLambdaTarget(ctx, sid, matchLam, httpReq)
	if err != nil {
		t.Fatalf("InvokeLambdaTarget: %v", err)
	}
	if gotEvent.RequestContext.ELB.TargetGroupARN != tgLam || gotEvent.HTTPMethod != "POST" || gotEvent.Path != "/fn" || gotEvent.QueryStringParameters["mode"] != "fast" || gotEvent.Headers["x-env"] != "canary" || gotEvent.Body != "req-body" {
		t.Fatalf("unexpected lambda event envelope: %+v", gotEvent)
	}
	if lamResp.StatusCode != 202 || !lamResp.IsBase64Encoded {
		t.Fatalf("unexpected lambda response: %+v", lamResp)
	}

	// Rule 20: weighted multi-TG forward (weight 3 on tgA, weight 1 on tgB).
	call(url.Values{
		"Action":      {"CreateRule"},
		"ListenerArn": {lsHTTPS},
		"Priority":    {"20"},
		"Conditions.member.1.Field":                                        {"path-pattern"},
		"Conditions.member.1.PathPatternConfig.Values.member.1":            {"/weighted/*"},
		"Actions.member.1.Type":                                            {"forward"},
		"Actions.member.1.ForwardConfig.TargetGroups.member.1.TargetGroupArn": {tgA},
		"Actions.member.1.ForwardConfig.TargetGroups.member.1.Weight":         {"3"},
		"Actions.member.1.ForwardConfig.TargetGroups.member.2.TargetGroupArn": {tgB},
		"Actions.member.1.ForwardConfig.TargetGroups.member.2.Weight":         {"1"},
	})
	counts := map[string]int{}
	for i := 0; i < 8; i++ {
		res := svc.RouteRequest(ctx, sid, RouteReq{Host: "rich.alb.ingress.localhost", Port: 443, Protocol: "HTTPS", Method: "GET", Path: "/weighted/x"})
		counts[res.TargetIP]++
	}
	if counts["10.0.1.10"] != 6 || counts["10.0.1.11"] != 2 {
		t.Fatalf("expected 3:1 weighted split (6:2), got %+v", counts)
	}

	// Sticky sessions (AWSALB cookie) on tgA with two healthy targets.
	call(url.Values{"Action": {"RegisterTargets"}, "TargetGroupArn": {tgA}, "Targets.member.1.Id": {"i-b"}, "Targets.member.1.Port": {"80"}})
	call(url.Values{
		"Action":                    {"ModifyTargetGroupAttributes"},
		"TargetGroupArn":            {tgA},
		"Attributes.member.1.Key":   {"stickiness.enabled"},
		"Attributes.member.1.Value": {"true"},
	})
	call(url.Values{
		"Action":                              {"CreateRule"},
		"ListenerArn":                         {lsHTTPS},
		"Priority":                            {"30"},
		"Conditions.member.1.Field":           {"path-pattern"},
		"Conditions.member.1.Values.member.1": {"/sticky/*"},
		"Actions.member.1.Type":               {"forward"},
		"Actions.member.1.TargetGroupArn":     {tgA},
	})
	first := svc.RouteRequest(ctx, sid, RouteReq{Host: "rich.alb.ingress.localhost", Port: 443, Protocol: "HTTPS", Method: "GET", Path: "/sticky/1"})
	if first.SetCookie == nil || first.SetCookie.Name != "AWSALB" {
		t.Fatalf("expected AWSALB cookie set, got %+v", first.SetCookie)
	}
	for i := 0; i < 5; i++ {
		next := svc.RouteRequest(ctx, sid, RouteReq{
			Host: "rich.alb.ingress.localhost", Port: 443, Protocol: "HTTPS", Method: "GET", Path: "/sticky/next",
			Cookies: []*http.Cookie{first.SetCookie},
		})
		if next.TargetIP != first.TargetIP {
			t.Fatalf("sticky session drifted from %s to %s on iter %d", first.TargetIP, next.TargetIP, i)
		}
	}

	// Real TunnelDialer health check + MatcherHTTPCode ("200-204") + consecutive thresholds (2 healthy / 2 unhealthy).
	const hcTok = "hc-tok"
	hcTunnelAddr, stopHCTunnel := startMockConnectServer(t, hcTok)
	defer stopHCTunnel()
	var hcStatus atomic.Int32
	hcStatus.Store(201)
	hcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(int(hcStatus.Load()))
	}))
	defer hcSrv.Close()
	hcHost, hcPortStr, _ := net.SplitHostPort(hcSrv.Listener.Addr().String())
	var hcPort int
	_, _ = fmt.Sscanf(hcPortStr, "%d", &hcPort)

	tgHCRec := call(url.Values{"Action": {"CreateTargetGroup"}, "Name": {"tg-hc"}, "VpcId": {"vpc-1"}, "Port": {hcPortStr}, "TargetType": {"ip"}})
	tgHC := extractTag(tgHCRec.Body.String(), "TargetGroupArn")
	// Add VPC CIDR covering 127.0.0.1 for local test target via direct store put.
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "vpc", "vpc-hc", ec2cp.VPC{ID: "vpc-hc", AccountID: acct, Region: "us-east-1", CidrBlock: "127.0.0.0/8"})
	tgHCModel := TargetGroup{
		ARN: tgHC, Name: "tg-hc", AccountID: acct, Region: "us-east-1", Protocol: "HTTP", Port: hcPort,
		VpcID: "vpc-hc", TargetType: "ip", HealthCheckPath: "/hc", HealthCheckPort: hcPort,
		HealthCheckTimeoutSeconds: 2, HealthyThresholdCount: 2, UnhealthyThresholdCount: 2,
		MatcherHTTPCode: "200-204", Targets: []Target{{ID: hcHost, Port: hcPort}},
	}
	_ = svc.Store().Put(ctx, sid, acct, "us-east-1", "tg", tgHC, tgHCModel)
	svc.SetTunnelDialer(func(_, _ string) DialContextFunc {
		return TunnelDialer(hcTunnelAddr, hcTok)
	})
	svc.SetRouterMgmtIPResolver(func(_, _ string) (string, string) {
		return hcTunnelAddr, hcTok
	})

	// Probe 1: 201 matches 200-204, consecOK=1 < 2 -> still unhealthy (initial).
	h1 := svc.EvaluateTargetHealth(ctx, sid, tgHCModel)
	if len(h1) != 1 || h1[0].State == "healthy" {
		t.Fatalf("probe 1 expected pending/unhealthy with threshold=2, got %+v", h1)
	}
	// Probe 2: consecOK=2 >= 2 -> healthy!
	h2 := svc.EvaluateTargetHealth(ctx, sid, tgHCModel)
	if len(h2) != 1 || h2[0].State != "healthy" {
		t.Fatalf("probe 2 expected healthy, got %+v", h2)
	}
	// Probe 3: 500 fails, consecFail=1 < 2 -> stays healthy.
	hcStatus.Store(500)
	h3 := svc.EvaluateTargetHealth(ctx, sid, tgHCModel)
	if len(h3) != 1 || h3[0].State != "healthy" {
		t.Fatalf("probe 3 expected still healthy with unhealthy threshold=2, got %+v", h3)
	}
	// Probe 4: 500 fails, consecFail=2 >= 2 -> unhealthy!
	h4 := svc.EvaluateTargetHealth(ctx, sid, tgHCModel)
	if len(h4) != 1 || h4[0].State != "unhealthy" {
		t.Fatalf("probe 4 expected unhealthy, got %+v", h4)
	}

	// Cascade delete LB deletes its listeners & rules.
	if r := call(url.Values{"Action": {"DeleteLoadBalancer"}, "LoadBalancerArn": {lbARN}}); r.Code != http.StatusOK {
		t.Fatalf("DeleteLoadBalancer failed: %d %s", r.Code, r.Body.String())
	}
	if lss, _ := ListByAccount[Listener](ctx, svc.Store(), sid, acct, "listener"); len(lss) != 0 {
		t.Fatalf("expected listeners cascade-deleted, got %+v", lss)
	}
	if rls, _ := ListByAccount[Rule](ctx, svc.Store(), sid, acct, "rule"); len(rls) != 0 {
		t.Fatalf("expected rules cascade-deleted, got %+v", rls)
	}
}

func TestIssueLeafCertACMDomainsAndSNIHandshake(t *testing.T) {
	tlsDir := t.TempDir()
	_, _, caCertPath, err := gateway.EnsureLocalTLS(tlsDir)
	if err != nil {
		t.Fatalf("EnsureLocalTLS: %v", err)
	}
	caKeyPath := filepath.Join(tlsDir, "ca-key.pem")
	caPEM, err := os.ReadFile(caCertPath)
	if err != nil {
		t.Fatalf("read CA: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)

	// Verify route53.IssuedCertDomains returns domains after DNS validation.
	d, err := db.Open(filepath.Join(t.TempDir(), "r53-acm.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	ec2Store := ec2cp.NewStore(d)
	r53 := route53.NewService(ec2Store)
	ctx := context.Background()
	sid, acct := "s-acm", "111111111111"
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: acct}

	// Create public hosted zone and validation CNAME.
	hzBody := `<CreateHostedZoneRequest xmlns="https://route53.amazonaws.com/doc/2013-04-01/"><Name>example.test.</Name><CallerReference>c1</CallerReference></CreateHostedZoneRequest>`
	hzReq := httptest.NewRequest(http.MethodPost, "/2013-04-01/hostedzone", strings.NewReader(hzBody))
	hzRR := httptest.NewRecorder()
	r53.HandleAWS(hzRR, hzReq, &gateway.ParsedRequest{Service: "route53", Operation: "CreateHostedZone", Protocol: "rest-xml", RawBody: []byte(hzBody)}, caller)
	hzID := strings.TrimPrefix(hzRR.Header().Get("Location"), "/2013-04-01/hostedzone/")
	rrsBody := `<ChangeResourceRecordSetsRequest xmlns="https://route53.amazonaws.com/doc/2013-04-01/"><ChangeBatch><Changes><Change><Action>UPSERT</Action><ResourceRecordSet><Name>_abc.app.example.test.</Name><Type>CNAME</Type><TTL>60</TTL><ResourceRecords><ResourceRecord><Value>_xyz.acm-validations.aws.</Value></ResourceRecord></ResourceRecords></ResourceRecordSet></Change></Changes></ChangeBatch></ChangeResourceRecordSetsRequest>`
	rrsReq := httptest.NewRequest(http.MethodPost, "/2013-04-01/hostedzone/"+hzID+"/rrset", strings.NewReader(rrsBody))
	rrsRR := httptest.NewRecorder()
	r53.HandleAWS(rrsRR, rrsReq, &gateway.ParsedRequest{Service: "route53", Operation: "ChangeResourceRecordSets", Protocol: "rest-xml", RawBody: []byte(rrsBody)}, caller)
	if rrsRR.Code != http.StatusOK {
		t.Fatalf("ChangeResourceRecordSets failed: %d %s", rrsRR.Code, rrsRR.Body.String())
	}

	acmBody := []byte(`{"Certificate":{"CertificateArn":"arn:aws:acm:us-east-1:111111111111:certificate/c1","DomainName":"app.example.test","SubjectAlternativeNames":["app.example.test","*.app.example.test"],"Status":"PENDING_VALIDATION","DomainValidationOptions":[{"DomainName":"app.example.test","ValidationStatus":"PENDING_VALIDATION","ResourceRecord":{"Type":"CNAME","Name":"_abc.app.example.test.","Value":"_xyz.acm-validations.aws."}}]}}`)
	out := route53.TransformACMResponse(ctx, r53, &gateway.ParsedRequest{Service: "acm", Operation: "DescribeCertificate"}, sid, acct, http.StatusOK, acmBody)
	if !strings.Contains(string(out), `"ISSUED"`) {
		t.Fatalf("expected ACM upgraded to ISSUED, got %s", string(out))
	}
	domains := r53.IssuedCertDomains(sid)
	if len(domains) != 2 {
		t.Fatalf("expected 2 issued cert domains, got %+v", domains)
	}

	// Issue leaf cert via gateway.IssueLeafCert and verify TLS handshake with CA pool.
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("tls-ok:" + r.TLS.ServerName))
	}))
	srv.TLS = &tls.Config{
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			cert, err := gateway.IssueLeafCert(caCertPath, caKeyPath, append([]string{hello.ServerName}, domains...))
			if err != nil {
				return nil, err
			}
			return &cert, nil
		},
	}
	srv.StartTLS()
	defer srv.Close()

	client := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:    pool,
				ServerName: "app.example.test",
			},
		},
	}
	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatalf("TLS GET failed: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "tls-ok:app.example.test" {
		t.Fatalf("unexpected TLS body: %q", string(body))
	}
}

func TestM18ReviewFixes(t *testing.T) {
	// 1. TunnelDialer rejects CR/LF in addr and tunnelToken.
	d1 := TunnelDialer("127.0.0.1:15001", "tok")
	if _, err := d1(context.Background(), "tcp", "127.0.0.1:80\r\nX-Injected: 1"); err == nil {
		t.Fatalf("expected error for CRLF in CONNECT addr")
	}
	d2 := TunnelDialer("127.0.0.1:15001", "tok\r\nEvil: 1")
	if _, err := d2(context.Background(), "tcp", "127.0.0.1:80"); err == nil {
		t.Fatalf("expected error for CRLF in tunnelToken")
	}

	// 2. bufferedConn preserves pipelined bytes written right after HTTP/1.1 200 Connection Established.
	pipeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen pipeLn: %v", err)
	}
	defer pipeLn.Close()
	go func() {
		c, err := pipeLn.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		br := bufio.NewReader(c)
		_, _ = http.ReadRequest(br)
		_, _ = io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\nPIPELINED-PAYLOAD")
	}()
	pd := TunnelDialer(pipeLn.Addr().String(), "tok")
	pconn, err := pd(context.Background(), "tcp", "10.0.0.1:9000")
	if err != nil {
		t.Fatalf("TunnelDialer pipelined: %v", err)
	}
	defer pconn.Close()
	piped, err := io.ReadAll(pconn)
	if err != nil {
		t.Fatalf("read pipelined: %v", err)
	}
	if string(piped) != "PIPELINED-PAYLOAD" {
		t.Fatalf("expected pipelined bytes preserved, got %q", string(piped))
	}

	// 3. Redirect validation rejects javascript: and CRLF injection.
	if _, _, err := buildRedirectLocation(&RedirectConfig{Protocol: "javascript", Path: "/alert(1)", StatusCode: "HTTP_301"}, RouteReq{Host: "a.test"}, "a.test"); err == nil {
		t.Fatalf("expected javascript: redirect rejected")
	}
	if _, _, err := buildRedirectLocation(&RedirectConfig{Protocol: "HTTPS", Host: "a.test\r\nSet-Cookie: x=1", StatusCode: "HTTP_301"}, RouteReq{Host: "a.test"}, "a.test"); err == nil {
		t.Fatalf("expected CRLF redirect rejected")
	}
	if _, _, err := buildRedirectLocation(nil, RouteReq{Host: "a.test"}, "a.test"); err == nil {
		t.Fatalf("expected nil RedirectConfig error without panic")
	}

	// Setup ELBv2 service for caching, rrIdx cleanup, redirect API validation, and NLB StopListener tests.
	d, err := db.Open(filepath.Join(t.TempDir(), "elb-rev.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	fake := dockerctl.NewFakeClient()
	ec2Store := ec2cp.NewStore(d)
	rec := reconciler.New(fake, ec2Store, reconciler.Config{RouterImage: "aws-arena/vpc-router:local"})
	svc := NewService(NewStore(d), ec2Store, rec, fake)

	ctx := context.Background()
	sid := "s-rev"
	acct := "111111111111"
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: acct}
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", AccountID: acct, Region: "us-east-1", CidrBlock: "10.0.0.0/16"})
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "subnet", "sub-1", ec2cp.Subnet{ID: "sub-1", VpcID: "vpc-1", AccountID: acct, Region: "us-east-1", CidrBlock: "10.0.1.0/24"})

	call := func(vals url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rr := httptest.NewRecorder()
		p := &gateway.ParsedRequest{Service: "elasticloadbalancing", Operation: vals.Get("Action"), Region: "us-east-1", Protocol: "query"}
		svc.HandleAWS(rr, req, p, caller)
		return rr
	}

	lbARN := extractTag(call(url.Values{"Action": {"CreateLoadBalancer"}, "Name": {"rev"}, "Subnets.member.1": {"sub-1"}}).Body.String(), "LoadBalancerArn")
	if r := call(url.Values{
		"Action":                                           {"CreateListener"},
		"LoadBalancerArn":                                  {lbARN},
		"Port":                                             {"80"},
		"Protocol":                                         {"HTTP"},
		"DefaultActions.member.1.Type":                     {"redirect"},
		"DefaultActions.member.1.RedirectConfig.Protocol":  {"javascript"},
		"DefaultActions.member.1.RedirectConfig.StatusCode": {"HTTP_301"},
	}); r.Code != http.StatusBadRequest {
		t.Fatalf("expected API CreateListener to reject javascript: redirect, got %d %s", r.Code, r.Body.String())
	}

	// 4. RouteRequest caches target health and does NOT advance threshold counters on every request.
	var probeHits atomic.Int32
	hcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probeHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer hcSrv.Close()
	hcHost, hcPortStr, _ := net.SplitHostPort(hcSrv.Listener.Addr().String())
	var hcPort int
	_, _ = fmt.Sscanf(hcPortStr, "%d", &hcPort)

	const tok = "rev-tok"
	tunnelAddr, stopTunnel := startMockConnectServer(t, tok)
	defer stopTunnel()
	svc.SetTunnelDialer(func(_, _ string) DialContextFunc { return TunnelDialer(tunnelAddr, tok) })
	svc.SetRouterMgmtIPResolver(func(_, _ string) (string, string) { return tunnelAddr, tok })

	tgARN := "arn:aws:elasticloadbalancing:us-east-1:111111111111:targetgroup/tg-cache/1234"
	tgModel := TargetGroup{
		ARN: tgARN, Name: "tg-cache", AccountID: acct, Region: "us-east-1", Protocol: "HTTP", Port: hcPort,
		VpcID: "vpc-1", TargetType: "ip", HealthCheckPath: "/hc", HealthCheckPort: hcPort,
		HealthCheckIntervalSeconds: 30, HealthCheckTimeoutSeconds: 2,
		HealthyThresholdCount: 2, UnhealthyThresholdCount: 2,
		Targets: []Target{{ID: hcHost, Port: hcPort}},
	}
	_ = svc.Store().Put(ctx, sid, acct, "us-east-1", "tg", tgARN, tgModel)
	_ = call(url.Values{
		"Action":                                                              {"CreateListener"},
		"LoadBalancerArn":                                                     {lbARN},
		"Port":                                                                {"80"},
		"Protocol":                                                            {"HTTP"},
		"DefaultActions.member.1.Type":                                        {"forward"},
		"DefaultActions.member.1.ForwardConfig.TargetGroups.member.1.TargetGroupArn": {tgARN},
		"DefaultActions.member.1.ForwardConfig.TargetGroups.member.1.Weight":  {"1"},
	})
	for i := 0; i < 4; i++ {
		_ = svc.RouteRequest(ctx, sid, RouteReq{Host: "rev.alb.ingress.localhost", Port: 80, Protocol: "HTTP", Method: "GET", Path: "/"})
	}
	if got := probeHits.Load(); got != 1 {
		t.Fatalf("expected RouteRequest to reuse cached health (1 probe), got %d probes", got)
	}

	// Verify fwd rrIdx key exists and ClearSession cleans it completely.
	svc.rrMu.Lock()
	beforeRR := len(svc.rrIdx)
	svc.rrMu.Unlock()
	if beforeRR == 0 {
		t.Fatalf("expected rrIdx populated by weighted forward")
	}
	svc.ClearSession(sid)
	svc.rrMu.Lock()
	afterRR := len(svc.rrIdx)
	svc.rrMu.Unlock()
	if afterRR != 0 {
		t.Fatalf("expected ClearSession to clear all rrIdx entries including fwd|, remaining=%d", afterRR)
	}

	// 5. StopListener cancels active NLB relayed TCP connections promptly.
	nlbHoldLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen nlbHoldLn: %v", err)
	}
	defer nlbHoldLn.Close()
	go func() {
		for {
			c, err := nlbHoldLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(io.Discard, conn)
			}(c)
		}
	}()
	holdHost, holdPortStr, _ := net.SplitHostPort(nlbHoldLn.Addr().String())
	var holdPort int
	_, _ = fmt.Sscanf(holdPortStr, "%d", &holdPort)

	nlbARN := extractTag(call(url.Values{"Action": {"CreateLoadBalancer"}, "Name": {"nlbrev"}, "Type": {"network"}, "Subnets.member.1": {"sub-1"}}).Body.String(), "LoadBalancerArn")
	tgTCPARN := "arn:aws:elasticloadbalancing:us-east-1:111111111111:targetgroup/tg-tcp/5678"
	tgTCP := TargetGroup{
		ARN: tgTCPARN, Name: "tg-tcp", AccountID: acct, Region: "us-east-1", Protocol: "TCP", Port: holdPort,
		VpcID: "vpc-1", TargetType: "ip", HealthCheckPort: holdPort, HealthCheckIntervalSeconds: 30,
		Targets: []Target{{ID: holdHost, Port: holdPort}},
	}
	_ = svc.Store().Put(ctx, sid, acct, "us-east-1", "tg", tgTCPARN, tgTCP)
	lsTCP := extractTag(call(url.Values{
		"Action":                                 {"CreateListener"},
		"LoadBalancerArn":                        {nlbARN},
		"Port":                                   {holdPortStr},
		"Protocol":                               {"TCP"},
		"DefaultActions.member.1.Type":           {"forward"},
		"DefaultActions.member.1.TargetGroupArn": {tgTCPARN},
	}).Body.String(), "ListenerArn")
	// Prime health cache.
	_ = svc.EvaluateTargetHealth(ctx, sid, tgTCP)

	nlbAddr, err := svc.NLBListeners().StartListener(ctx, sid, "nlbrev.nlb.ingress.localhost", lsTCP, "127.0.0.1:0", holdPort)
	if err != nil {
		t.Fatalf("StartListener: %v", err)
	}
	activeConn, err := net.Dial("tcp", nlbAddr)
	if err != nil {
		t.Fatalf("dial NLB listener: %v", err)
	}
	defer activeConn.Close()
	if _, err := activeConn.Write([]byte("hello")); err != nil {
		t.Fatalf("write to NLB conn: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	svc.NLBListeners().StopListener(sid, lsTCP)
	_ = activeConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 16)
	if _, err := activeConn.Read(buf); err == nil {
		t.Fatalf("expected active NLB connection closed after StopListener")
	}
}
