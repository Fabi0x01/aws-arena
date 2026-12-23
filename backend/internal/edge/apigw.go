package edge

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
)

type APIGWCORSConfig struct {
	AllowOrigins     []string
	AllowMethods     []string
	AllowHeaders     []string
	ExposeHeaders    []string
	AllowCredentials bool
	MaxAge           int
}

type APIGWIntegration struct {
	Type                 string
	URI                  string
	PayloadFormatVersion string
	StatusCode           int
	ResponseBody         string
	ResponseHeaders      map[string]string
}

type APIGWRouteDef struct {
	Method         string
	Path           string
	Integration    *APIGWIntegration
	AuthorizerType string // NONE | AWS_IAM | JWT | TOKEN | REQUEST
	AuthorizerURI  string
	IdentitySource string
	JWTAudience    []string
	JWTIssuer      string
	APIKeyRequired bool
}

type APIGWConfig struct {
	APIID          string
	AccountID      string
	Region         string
	Version        string // "v1" or "v2"
	Stages         map[string]bool
	Routes         []APIGWRouteDef
	CORS           *APIGWCORSConfig
	StageVariables map[string]string
	APIKeys        map[string]bool
	RateLimit      float64
	BurstLimit     int
	ProtocolType   string // HTTP | WEBSOCKET
}

type APIGWFetcher func(ctx context.Context, sessionID, accountID, region, apiID string) (*APIGWConfig, error)
type LambdaPolicyChecker func(ctx context.Context, sessionID, accountID, region, fnARN, sourceARN, sourceAccount string) bool
type WAFEvaluator func(ctx context.Context, sessionID, accountID, resourceARN string, r *http.Request, body []byte) (blocked bool, status int, headers map[string]string, respBody string)

type cachedAPIGW struct {
	cfg       *APIGWConfig
	expiresAt time.Time
}

func (b *Bridge) SetAPIGWFetcher(fn APIGWFetcher) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.apigwFetcher = fn
}

func (b *Bridge) SetLambdaPolicyChecker(fn LambdaPolicyChecker) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lambdaPolicyCheck = fn
}

func (b *Bridge) SetWAFEvaluator(fn WAFEvaluator) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.wafEval = fn
}

func (b *Bridge) InvalidateAPIGW(sid, apiID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if apiID == "" {
		prefix := sid + "|"
		for k := range b.apigwCache {
			if strings.HasPrefix(k, prefix) {
				delete(b.apigwCache, k)
			}
		}
		return
	}
	delete(b.apigwCache, sid+"|"+strings.ToLower(apiID))
}

func (b *Bridge) DeleteAPIGWRoute(sid, apiID string) {
	b.RemoveAPIGWRoute(sid, apiID)
	b.InvalidateAPIGW(sid, apiID)
}

func (b *Bridge) resolveAPIGWConfig(ctx context.Context, sess *arena.Session, apiID string) (*APIGWConfig, bool) {
	key := sess.ID + "|" + strings.ToLower(apiID)
	now := time.Now()
	b.mu.RLock()
	ent, ok := b.apigwCache[key]
	fetcher := b.apigwFetcher
	b.mu.RUnlock()
	if ok && now.Before(ent.expiresAt) {
		return ent.cfg, ent.cfg != nil
	}
	if fetcher == nil {
		return nil, false
	}
	regions := sess.Regions
	if len(regions) == 0 {
		regions = []string{"us-east-1"}
	}
	var cfg *APIGWConfig
	var err error
	for _, reg := range regions {
		cfg, err = fetcher(ctx, sess.ID, sess.AccountID, reg, apiID)
		if err == nil && cfg != nil {
			break
		}
	}
	if cfg == nil {
		return nil, false
	}
	b.mu.Lock()
	b.apigwCache[key] = cachedAPIGW{cfg: cfg, expiresAt: now.Add(10 * time.Second)}
	b.mu.Unlock()
	return cfg, true
}

func splitAPIGWStage(sub, rawPath string, cfg *APIGWConfig) (stage, routePath string) {
	p := rawPath
	if p == "" {
		p = "/"
	}
	if idx := strings.IndexByte(sub, '-'); idx > 0 {
		return sub[idx+1:], p
	}
	trimmed := strings.TrimPrefix(p, "/")
	if trimmed != "" {
		first, rest, hasRest := strings.Cut(trimmed, "/")
		if cfg != nil && cfg.Stages != nil && cfg.Stages[first] {
			if hasRest {
				return first, "/" + rest
			}
			return first, "/"
		}
		if cfg != nil && cfg.Version == "v2" && cfg.Stages["$default"] {
			return "$default", p
		}
		// Fallback for legacy single-route registrations or APIs without returned stages.
		if cfg == nil && hasRest {
			return first, "/" + rest
		}
		if cfg == nil {
			return first, "/"
		}
		if cfg.Stages == nil || len(cfg.Stages) == 0 {
			if cfg.Version == "v2" {
				return "$default", p
			}
			if hasRest {
				return first, "/" + rest
			}
		}
	}
	if cfg != nil && cfg.Version == "v2" && cfg.Stages["$default"] {
		return "$default", p
	}
	return "prod", p
}

func matchAPIGWRoute(cfg *APIGWConfig, method, reqPath string) (*APIGWRouteDef, map[string]string, bool) {
	if cfg == nil || len(cfg.Routes) == 0 {
		return nil, nil, false
	}
	reqMethod := strings.ToUpper(strings.TrimSpace(method))
	reqSegs := splitPathSegments(reqPath)

	var bestRoute *APIGWRouteDef
	var bestParams map[string]string
	bestScore := -1

	for i := range cfg.Routes {
		rt := &cfg.Routes[i]
		rtMethod := strings.ToUpper(strings.TrimSpace(rt.Method))
		methodScore := 0
		if rtMethod == reqMethod {
			methodScore = 2
		} else if rtMethod == "ANY" || rt.Path == "$default" {
			methodScore = 1
		} else {
			continue
		}

		if rt.Path == "$default" {
			score := methodScore
			if score > bestScore {
				bestScore = score
				bestRoute = rt
				bestParams = map[string]string{}
			}
			continue
		}

		params, pathScore, ok := matchAPIGWPath(rt.Path, reqSegs)
		if !ok {
			continue
		}
		score := pathScore*10 + methodScore
		if score > bestScore {
			bestScore = score
			bestRoute = rt
			bestParams = params
		}
	}
	if bestRoute == nil {
		return nil, nil, false
	}
	return bestRoute, bestParams, true
}

func splitPathSegments(p string) []string {
	trimmed := strings.Trim(p, "/")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "/")
}

func matchAPIGWPath(pattern string, reqSegs []string) (map[string]string, int, bool) {
	patSegs := splitPathSegments(pattern)
	params := map[string]string{}
	score := 1
	for i, ps := range patSegs {
		if strings.HasPrefix(ps, "{") && strings.HasSuffix(ps, "+}") {
			name := strings.TrimSuffix(strings.TrimPrefix(ps, "{"), "+}")
			if i >= len(reqSegs) {
				params[name] = ""
			} else {
				params[name] = strings.Join(reqSegs[i:], "/")
			}
			// Lower weight than literal or single param.
			score = score*4 + 1
			return params, score, true
		}
		if i >= len(reqSegs) {
			return nil, 0, false
		}
		if strings.HasPrefix(ps, "{") && strings.HasSuffix(ps, "}") {
			name := strings.TrimSuffix(strings.TrimPrefix(ps, "{"), "}")
			params[name] = reqSegs[i]
			score = score*4 + 2
			continue
		}
		if ps != reqSegs[i] {
			return nil, 0, false
		}
		score = score*4 + 3
	}
	if len(patSegs) != len(reqSegs) {
		return nil, 0, false
	}
	return params, score, true
}

func applyAPIGWCORS(w http.ResponseWriter, r *http.Request, cors *APIGWCORSConfig) {
	if cors == nil {
		return
	}
	origin := r.Header.Get("Origin")
	if origin == "" || !isValidHeaderKV("Origin", origin) {
		return
	}
	matchedOrigin := ""
	for _, ao := range cors.AllowOrigins {
		if ao == "*" {
			// Never emit Access-Control-Allow-Origin: * together with Allow-Credentials: true.
			if cors.AllowCredentials {
				continue
			}
			matchedOrigin = "*"
			break
		}
		if strings.EqualFold(ao, origin) {
			matchedOrigin = origin
			break
		}
	}
	if matchedOrigin == "" {
		return
	}
	w.Header().Add("Vary", "Origin")
	w.Header().Set("Access-Control-Allow-Origin", matchedOrigin)
	if len(cors.AllowMethods) > 0 {
		w.Header().Set("Access-Control-Allow-Methods", strings.Join(cors.AllowMethods, ", "))
	}
	if len(cors.AllowHeaders) > 0 {
		w.Header().Set("Access-Control-Allow-Headers", strings.Join(cors.AllowHeaders, ", "))
	}
	if len(cors.ExposeHeaders) > 0 {
		w.Header().Set("Access-Control-Expose-Headers", strings.Join(cors.ExposeHeaders, ", "))
	}
	if cors.AllowCredentials && matchedOrigin != "*" {
		w.Header().Set("Access-Control-Allow-Credentials", "true")
	}
	if cors.MaxAge > 0 {
		w.Header().Set("Access-Control-Max-Age", strconv.Itoa(cors.MaxAge))
	}
}

func buildAPIGWEvent(formatVer, apiID, acct, stage, resourcePath, reqPath string, r *http.Request, rawBody []byte, pathParams map[string]string) []byte {
	headers := make(map[string]string, len(r.Header))
	for k, vs := range r.Header {
		if len(vs) > 0 {
			if formatVer == "2.0" {
				headers[strings.ToLower(k)] = vs[0]
			} else {
				headers[k] = vs[0]
			}
		}
	}
	query := make(map[string]string, len(r.URL.Query()))
	for k, vs := range r.URL.Query() {
		if len(vs) > 0 {
			query[k] = vs[0]
		}
	}
	sourceIP, _, _ := net.SplitHostPort(r.RemoteAddr)
	if sourceIP == "" {
		sourceIP = r.RemoteAddr
	}
	if pathParams == nil {
		pathParams = map[string]string{}
	}
	if formatVer == "2.0" {
		routeKey := r.Method + " " + resourcePath
		if resourcePath == "$default" {
			routeKey = "$default"
		}
		ev, _ := json.Marshal(map[string]any{
			"version":               "2.0",
			"routeKey":              routeKey,
			"rawPath":               reqPath,
			"rawQueryString":        r.URL.RawQuery,
			"headers":               headers,
			"queryStringParameters": query,
			"pathParameters":        pathParams,
			"body":                  string(rawBody),
			"isBase64Encoded":       false,
			"requestContext": map[string]any{
				"accountId": acct,
				"apiId":     apiID,
				"stage":     stage,
				"http": map[string]any{
					"method":    r.Method,
					"path":      reqPath,
					"sourceIp":  sourceIP,
					"userAgent": r.UserAgent(),
				},
			},
		})
		return ev
	}
	ev, _ := json.Marshal(map[string]any{
		"httpMethod":            r.Method,
		"path":                  reqPath,
		"resource":              resourcePath,
		"headers":               headers,
		"queryStringParameters": query,
		"pathParameters":        pathParams,
		"body":                  string(rawBody),
		"isBase64Encoded":       false,
		"requestContext": map[string]any{
			"apiId":        apiID,
			"accountId":    acct,
			"stage":        stage,
			"httpMethod":   r.Method,
			"resourcePath": resourcePath,
			"identity": map[string]any{
				"sourceIp":  sourceIP,
				"userAgent": r.UserAgent(),
			},
		},
	})
	return ev
}

func ExtractLambdaARNOrName(uri string) (fnARN, fnName string) {
	if idx := strings.Index(uri, "arn:aws:lambda:"); idx >= 0 {
		rest := uri[idx:]
		if j := strings.Index(rest, "/invocations"); j >= 0 {
			rest = rest[:j]
		}
		fnARN = strings.TrimSpace(rest)
	}
	idx := strings.Index(uri, ":function:")
	if idx >= 0 {
		rest := uri[idx+len(":function:"):]
		for _, sep := range []string{"/", ":"} {
			if j := strings.Index(rest, sep); j >= 0 {
				rest = rest[:j]
			}
		}
		fnName = strings.TrimSpace(rest)
	}
	return fnARN, fnName
}

func extractARNRegionAccount(arn string) (reg, acct string) {
	parts := strings.Split(arn, ":")
	if len(parts) >= 5 && parts[0] == "arn" {
		return parts[3], parts[4]
	}
	return "", ""
}

func isValidHeaderKV(k, v string) bool {
	if strings.TrimSpace(k) == "" {
		return false
	}
	return !strings.ContainsAny(k, "\r\n\x00") && !strings.ContainsAny(v, "\r\n\x00")
}

func writeLambdaProxyResponse(w http.ResponseWriter, payload []byte) {
	var proxyResp struct {
		StatusCode        int                 `json:"statusCode"`
		Headers           map[string]string   `json:"headers"`
		MultiValueHeaders map[string][]string `json:"multiValueHeaders"`
		Body              string              `json:"body"`
		IsBase64Encoded   bool                `json:"isBase64Encoded"`
	}
	if err := json.Unmarshal(payload, &proxyResp); err == nil && proxyResp.StatusCode >= 100 && proxyResp.StatusCode <= 599 {
		body := []byte(proxyResp.Body)
		if proxyResp.IsBase64Encoded {
			dec, dErr := base64.StdEncoding.DecodeString(proxyResp.Body)
			if dErr != nil {
				http.Error(w, "invalid base64 response body from Lambda", http.StatusBadGateway)
				return
			}
			body = dec
		}
		for k, v := range proxyResp.Headers {
			if isHopByHopHeader(k) || !isValidHeaderKV(k, v) {
				continue
			}
			w.Header().Set(k, v)
		}
		for k, vs := range proxyResp.MultiValueHeaders {
			if isHopByHopHeader(k) {
				continue
			}
			for _, v := range vs {
				if !isValidHeaderKV(k, v) {
					continue
				}
				w.Header().Add(k, v)
			}
		}
		if w.Header().Get("Content-Type") == "" {
			w.Header().Set("Content-Type", "application/json")
		}
		w.WriteHeader(proxyResp.StatusCode)
		_, _ = w.Write(body)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)
}

func (b *Bridge) serveAPIGWWithConfig(w http.ResponseWriter, r *http.Request, sess *arena.Session, sub, apiID string, cfg *APIGWConfig) {
	var rawBody []byte
	if r.Body != nil {
		rawBody, _ = io.ReadAll(io.LimitReader(r.Body, 4<<20))
	}
	acct := cfg.AccountID
	if acct == "" {
		acct = sess.AccountID
	}
	reg := cfg.Region
	if reg == "" && len(sess.Regions) > 0 {
		reg = sess.Regions[0]
	}
	stage, routePath := splitAPIGWStage(sub, r.URL.Path, cfg)

	// WAFv2 evaluation against API Gateway stage ARN.
	b.mu.RLock()
	wafFn := b.wafEval
	polFn := b.lambdaPolicyCheck
	b.mu.RUnlock()
	if wafFn != nil {
		resKind := "restapis"
		if cfg.Version == "v2" {
			resKind = "apis"
		}
		stageARN := fmt.Sprintf("arn:aws:apigateway:%s::/%s/%s/stages/%s", reg, resKind, apiID, stage)
		if blocked, st, hdrs, rb := wafFn(r.Context(), sess.ID, acct, stageARN, r, rawBody); blocked {
			for k, v := range hdrs {
				if isHopByHopHeader(k) || !isValidHeaderKV(k, v) {
					continue
				}
				w.Header().Set(k, v)
			}
			w.WriteHeader(st)
			_, _ = w.Write([]byte(rb))
			return
		}
	}

	rt, params, ok := matchAPIGWRoute(cfg, r.Method, routePath)
	if !ok || (r.Method == http.MethodOptions && cfg.CORS != nil && !strings.EqualFold(rt.Method, http.MethodOptions)) {
		if r.Method == http.MethodOptions && cfg.CORS != nil {
			applyAPIGWCORS(w, r, cfg.CORS)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if !ok {
			http.Error(w, "Not Found", http.StatusNotFound)
			return
		}
	}
	if rt.Integration == nil {
		http.Error(w, "no integration configured for route", http.StatusNotFound)
		return
	}
	if thCode, thBody := b.checkAPIKeyAndThrottle(sess.ID, cfg, *rt, r); thCode != 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(thCode)
		_, _ = w.Write([]byte(thBody))
		return
	}
	okAuth, authCode, authCtx := b.evaluateAPIGWAuthorizer(r.Context(), sess, cfg, *rt, stage, r)
	if !okAuth {
		if authCode == 0 {
			authCode = http.StatusUnauthorized
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(authCode)
		_, _ = w.Write([]byte(`{"message":"Unauthorized"}`))
		return
	}
	applyAPIGWCORS(w, r, cfg.CORS)
	integCopy := *rt.Integration
	integCopy.URI = substituteStageVariables(integCopy.URI, cfg.StageVariables)
	integ := &integCopy
	switch strings.ToUpper(strings.TrimSpace(integ.Type)) {
	case "AWS":
		stCode, respBody, err := b.dispatchAWSServiceIntegration(r.Context(), sess, cfg, integ, rawBody)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(stCode)
		_, _ = w.Write([]byte(respBody))
		return

	case "MOCK":
		status, mockBody := renderMockResponse(integ, r, rawBody)
		if status < 100 || status > 599 {
			status = http.StatusOK
		}
		for k, v := range integ.ResponseHeaders {
			if isHopByHopHeader(k) || !isValidHeaderKV(k, v) {
				continue
			}
			w.Header().Set(k, v)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(mockBody))
		return

	case "HTTP_PROXY", "HTTP":
		targetURL, err := buildAPIGWProxyURL(integ.URI, params, r.URL.RawQuery)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		status, hdrs, body, err := proxyExternalHTTP(r.Context(), r, targetURL, rawBody)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		copyRespHeaders(w.Header(), hdrs)
		w.WriteHeader(status)
		_, _ = w.Write(body)
		return

	default: // AWS_PROXY / AWS (Lambda)
		if b.lambdaSvc == nil {
			http.Error(w, "lambda service unavailable", http.StatusServiceUnavailable)
			return
		}
		fnARN, fnName := ExtractLambdaARNOrName(integ.URI)
		if fnName == "" {
			http.Error(w, "invalid Lambda integration URI", http.StatusBadGateway)
			return
		}
		if fnARN == "" {
			fnARN = fmt.Sprintf("arn:aws:lambda:%s:%s:function:%s", reg, acct, fnName)
		}
		fnReg, fnAcct := extractARNRegionAccount(fnARN)
		if fnReg == "" {
			fnReg = reg
		}
		if fnAcct == "" {
			fnAcct = acct
		}
		if polFn != nil {
			sourceARN := fmt.Sprintf("arn:aws:execute-api:%s:%s:%s/%s/%s%s", reg, acct, apiID, stage, strings.ToUpper(r.Method), routePath)
			if !polFn(r.Context(), sess.ID, fnAcct, fnReg, fnARN, sourceARN, acct) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"message":"Internal server error"}`))
				return
			}
		}
		formatVer := integ.PayloadFormatVersion
		if formatVer == "" {
			if cfg.Version == "v2" {
				formatVer = "2.0"
			} else {
				formatVer = "1.0"
			}
		}
		event := buildAPIGWEvent(formatVer, apiID, acct, stage, rt.Path, routePath, r, rawBody, params)
		if len(authCtx) > 0 {
			var evMap map[string]any
			if json.Unmarshal(event, &evMap) == nil {
				if rc, ok := evMap["requestContext"].(map[string]any); ok {
					rc["authorizer"] = authCtx
					if merged, mErr := json.Marshal(evMap); mErr == nil {
						event = merged
					}
				}
			}
		}
		res, err := b.lambdaSvc.Invoke(r.Context(), sess.ID, fnAcct, fnReg, fnName, event, "RequestResponse", "")
		if err != nil {
			status := http.StatusBadGateway
			if strings.Contains(err.Error(), "ResourceNotFoundException") {
				status = http.StatusNotFound
			}
			http.Error(w, err.Error(), status)
			return
		}
		if res.FunctionError != "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write(res.Payload)
			return
		}
		writeLambdaProxyResponse(w, res.Payload)
	}
}

func buildAPIGWProxyURL(baseURI string, params map[string]string, rawQuery string) (string, error) {
	baseURL, err := url.Parse(baseURI)
	if err != nil || (baseURL.Scheme != "http" && baseURL.Scheme != "https") || baseURL.Host == "" {
		return "", fmt.Errorf("invalid integration URI: %s", baseURI)
	}
	targetURL := baseURI
	for k, v := range params {
		singlePH := "{" + k + "}"
		greedyPH := "{" + k + "+}"
		if strings.Contains(targetURL, singlePH) {
			if !isSafeProxyParam(v, false) {
				return "", fmt.Errorf("invalid path parameter %q", k)
			}
			targetURL = strings.ReplaceAll(targetURL, singlePH, url.PathEscape(v))
		}
		if strings.Contains(targetURL, greedyPH) {
			if !isSafeProxyParam(v, true) {
				return "", fmt.Errorf("invalid proxy path parameter %q", k)
			}
			segs := strings.Split(v, "/")
			for i, seg := range segs {
				segs[i] = url.PathEscape(seg)
			}
			targetURL = strings.ReplaceAll(targetURL, greedyPH, strings.Join(segs, "/"))
		}
	}
	if rawQuery != "" {
		if strings.Contains(targetURL, "?") {
			targetURL += "&" + rawQuery
		} else {
			targetURL += "?" + rawQuery
		}
	}
	finalURL, err := url.Parse(targetURL)
	if err != nil {
		return "", fmt.Errorf("invalid resolved integration URL")
	}
	if !strings.EqualFold(finalURL.Scheme, baseURL.Scheme) || !strings.EqualFold(finalURL.Host, baseURL.Host) {
		return "", fmt.Errorf("resolved integration URL changed scheme or host")
	}
	return finalURL.String(), nil
}

func isSafeProxyParam(v string, multi bool) bool {
	check := func(s string) bool {
		if strings.ContainsAny(s, "?#\\") {
			return false
		}
		if !multi && strings.Contains(s, "/") {
			return false
		}
		for _, seg := range strings.Split(s, "/") {
			if seg == ".." {
				return false
			}
		}
		return true
	}
	if !check(v) {
		return false
	}
	if dec, err := url.PathUnescape(v); err == nil && dec != v {
		if !check(dec) {
			return false
		}
	}
	return true
}

var blockedEdgePrefixes = []netip.Prefix{
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("fc00::/7"),
}

func isBlockedEdgeHost(host string) bool {
	h := strings.TrimRight(strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]")), ".")
	if h == "" || h == "localhost" || strings.HasSuffix(h, ".localhost") || h == "aws-arena-core" || strings.HasPrefix(h, "aws-arena-") {
		return true
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		return isBlockedEdgeAddr(addr)
	}
	return false
}

func isBlockedEdgeAddr(addr netip.Addr) bool {
	addr = addr.Unmap().WithZone("")
	if !addr.IsValid() {
		return true
	}
	for _, pfx := range blockedEdgePrefixes {
		if pfx.Contains(addr) {
			return true
		}
	}
	return addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsPrivate() || addr.IsUnspecified()
}

func sameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

func newSSRFSafeHTTPClient() *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, fmt.Errorf("blocked invalid target address: %w", err)
			}
			if isBlockedEdgeHost(host) {
				return nil, fmt.Errorf("blocked upstream host %q", host)
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil || len(ips) == 0 {
				return nil, fmt.Errorf("failed resolving upstream host %q", host)
			}
			for _, ip := range ips {
				if isBlockedEdgeAddr(ip) {
					return nil, fmt.Errorf("blocked upstream IP %s", ip)
				}
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
		},
	}
	return &http.Client{
		Timeout:   15 * time.Second,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("too many redirects")
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return fmt.Errorf("blocked redirect scheme %q", req.URL.Scheme)
			}
			if isBlockedEdgeHost(req.URL.Hostname()) {
				return fmt.Errorf("blocked redirect host %q", req.URL.Hostname())
			}
			if len(via) > 0 && !sameOrigin(via[0].URL, req.URL) {
				req.Header.Del("Authorization")
				req.Header.Del("Cookie")
				req.Header.Del("Proxy-Authorization")
				for k := range req.Header {
					if strings.HasPrefix(strings.ToLower(k), "x-amz-") {
						req.Header.Del(k)
					}
				}
			}
			return nil
		},
	}
}

func proxyExternalHTTP(ctx context.Context, inReq *http.Request, targetURL string, rawBody []byte) (int, http.Header, []byte, error) {
	u, err := url.Parse(targetURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return 0, nil, nil, fmt.Errorf("invalid upstream URL: %s", targetURL)
	}
	if isBlockedEdgeHost(u.Hostname()) {
		return 0, nil, nil, fmt.Errorf("upstream host %q blocked by SSRF guard", u.Hostname())
	}
	outReq, err := http.NewRequestWithContext(ctx, inReq.Method, u.String(), bytes.NewReader(rawBody))
	if err != nil {
		return 0, nil, nil, err
	}
	copyReqHeaders(outReq.Header, inReq.Header)
	client := newSSRFSafeHTTPClient()
	if tr, ok := client.Transport.(*http.Transport); ok {
		defer tr.CloseIdleConnections()
	}
	resp, err := client.Do(outReq)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return 0, nil, nil, err
	}
	return resp.StatusCode, resp.Header.Clone(), body, nil
}

func isHopByHopHeader(k string) bool {
	switch strings.ToLower(strings.TrimSpace(k)) {
	case "connection", "keep-alive", "proxy-authenticate", "proxy-authorization",
		"te", "trailer", "transfer-encoding", "upgrade", "host", "content-length":
		return true
	}
	return false
}

func copyReqHeaders(dst, src http.Header) {
	for k, vs := range src {
		if isHopByHopHeader(k) {
			continue
		}
		for _, v := range vs {
			if !isValidHeaderKV(k, v) {
				continue
			}
			dst.Add(k, v)
		}
	}
}

func copyRespHeaders(dst, src http.Header) {
	for k, vs := range src {
		if isHopByHopHeader(k) {
			continue
		}
		dst.Del(k)
		for _, v := range vs {
			if !isValidHeaderKV(k, v) {
				continue
			}
			dst.Add(k, v)
		}
	}
}
