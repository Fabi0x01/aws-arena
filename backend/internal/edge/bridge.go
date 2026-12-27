package edge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/elbv2"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/lambda"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type APIGWRoute struct {
	AccountID    string
	Region       string
	FunctionName string
}

type CFOrigin struct {
	AccountID string
	Region    string
	Kind      string // "s3", "alb", "http"
	Target    string // bucket name, LB DNS name, or http URL
}

type cacheEntry struct {
	status      int
	contentType string
	body        []byte
	expiresAt   time.Time
}

type ALBProxyFunc func(ctx context.Context, routerName, targetIP string, port int, method, reqURI string) (status int, contentType string, body []byte, err error)

// Bridge routes *.apigw.ingress.localhost and *.lambda-url.ingress.localhost requests
// to Go Lambda functions and *.cf.ingress.localhost requests to S3/ALB origins with an
// in-memory edge cache.
type Bridge struct {
	lambdaSvc           *lambda.Service
	elbv2Svc            *elbv2.Service
	gw                  *gateway.Gateway
	stsSvc              *sts.Service
	eval                *iam.Evaluator
	scpLookup           func(ctx context.Context, sessionID, accountID string) (mgmtAcct string, levels [][]iam.PolicyDoc, err error)
	albProxy            ALBProxyFunc
	albReqProxy         ALBRequestProxyFunc
	apigwFetcher        APIGWFetcher
	lambdaPolicyCheck   LambdaPolicyChecker
	wafEval             WAFEvaluator
	cfFetcher           CFFetcher
	s3PolicyEval        S3PolicyEvaluator
	s3FetchOverride     func(ctx context.Context, sess *arena.Session, bucket, path string) (int, http.Header, []byte, error)
	albOriginOverride   func(ctx context.Context, sess *arena.Session, target string, r *http.Request, body []byte, reqURI string) (int, http.Header, []byte, error)
	getCaller           func(sessionID string) *sts.CallerIdentity
	assumeAccountCaller func(ctx context.Context, sessionID, accountID string) (*sts.CallerIdentity, error)
	sm                  *arena.SessionManager
	ttl                 time.Duration

	mu          sync.RWMutex
	apigwRoutes map[string]APIGWRoute   // key: sessionID|apiID (legacy fallback)
	apigwCache  map[string]cachedAPIGW  // key: sessionID|apiID
	cfOrigins   map[string]CFOrigin     // key: sessionID|distID (legacy fallback)
	cfDistCache map[string]cachedCFDist // key: sessionID|distID
	cache       map[string]cacheEntry   // key: sessionID|distID|path

	wsMu         sync.Mutex
	wsConns      map[string]*wsConn
	rateMu       sync.Mutex
	apigwRates   map[string]*tokenBucket
	authInvokeFn APIGWAuthorizerInvoker
}

func NewBridge(lambdaSvc *lambda.Service, elbv2Svc *elbv2.Service, gw *gateway.Gateway, getCaller func(string) *sts.CallerIdentity, sm *arena.SessionManager) *Bridge {
	return &Bridge{
		lambdaSvc:   lambdaSvc,
		elbv2Svc:    elbv2Svc,
		gw:          gw,
		getCaller:   getCaller,
		sm:          sm,
		ttl:         60 * time.Second,
		apigwRoutes: make(map[string]APIGWRoute),
		apigwCache:  make(map[string]cachedAPIGW),
		cfOrigins:   make(map[string]CFOrigin),
		cfDistCache: make(map[string]cachedCFDist),
		cache:       make(map[string]cacheEntry),
		wsConns:     make(map[string]*wsConn),
		apigwRates:  make(map[string]*tokenBucket),
	}
}

func (b *Bridge) SetAuth(stsSvc *sts.Service, eval *iam.Evaluator) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stsSvc = stsSvc
	b.eval = eval
}

func (b *Bridge) SetSCPLookup(fn func(ctx context.Context, sessionID, accountID string) (mgmtAcct string, levels [][]iam.PolicyDoc, err error)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.scpLookup = fn
}

func (b *Bridge) SetAssumeAccountCaller(fn func(ctx context.Context, sessionID, accountID string) (*sts.CallerIdentity, error)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.assumeAccountCaller = fn
}

func (b *Bridge) callerForAccount(ctx context.Context, sid, sessionAcct, targetAcct string) (*sts.CallerIdentity, error) {
	if targetAcct != "" && targetAcct != sessionAcct {
		b.mu.RLock()
		assumeFn := b.assumeAccountCaller
		b.mu.RUnlock()
		if assumeFn == nil {
			return nil, fmt.Errorf("cross-account caller unavailable for account %s", targetAcct)
		}
		caller, err := assumeFn(ctx, sid, targetAcct)
		if err != nil || caller == nil {
			return nil, fmt.Errorf("assume caller for account %s: %w", targetAcct, err)
		}
		return caller, nil
	}
	if b.getCaller == nil {
		return nil, fmt.Errorf("caller provider unavailable")
	}
	caller := b.getCaller(sid)
	if caller == nil {
		return nil, fmt.Errorf("no caller for session %s", sid)
	}
	return caller, nil
}

func (b *Bridge) SetALBProxy(fn ALBProxyFunc) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.albProxy = fn
}

func (b *Bridge) RegisterAPIGWRoute(sid, apiID, acct, reg, fnName string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.apigwRoutes[sid+"|"+strings.ToLower(apiID)] = APIGWRoute{AccountID: acct, Region: reg, FunctionName: fnName}
}

func (b *Bridge) RemoveAPIGWRoute(sid, apiID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.apigwRoutes, sid+"|"+strings.ToLower(apiID))
	delete(b.apigwCache, sid+"|"+strings.ToLower(apiID))
}

func (b *Bridge) RegisterCFOrigin(sid, distID string, origin CFOrigin) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cfOrigins[sid+"|"+strings.ToLower(distID)] = origin
}

func (b *Bridge) RemoveCFOrigin(sid, distID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.cfOrigins, sid+"|"+strings.ToLower(distID))
	delete(b.cfDistCache, sid+"|"+strings.ToLower(distID))
}

func (b *Bridge) Invalidate(sid, distID, pathPrefix string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	prefix := sid + "|" + strings.ToLower(distID) + "|" + pathPrefix
	removed := 0
	for k := range b.cache {
		if strings.HasPrefix(k, prefix) {
			delete(b.cache, k)
			removed++
		}
	}
	return removed
}

func (b *Bridge) ClearSession(sid string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	prefix := sid + "|"
	for k := range b.apigwRoutes {
		if strings.HasPrefix(k, prefix) {
			delete(b.apigwRoutes, k)
		}
	}
	for k := range b.apigwCache {
		if strings.HasPrefix(k, prefix) {
			delete(b.apigwCache, k)
		}
	}
	for k := range b.cfOrigins {
		if strings.HasPrefix(k, prefix) {
			delete(b.cfOrigins, k)
		}
	}
	for k := range b.cfDistCache {
		if strings.HasPrefix(k, prefix) {
			delete(b.cfDistCache, k)
		}
	}
	for k := range b.cache {
		if strings.HasPrefix(k, prefix) {
			delete(b.cache, k)
		}
	}
}

func cleanHost(host string) string {
	if idx := strings.IndexByte(host, ':'); idx >= 0 {
		return host[:idx]
	}
	return host
}

func isValidRedirectHost(h string) bool {
	if h == "" || strings.ContainsAny(h, "\r\n\x00/\\@ \t") {
		return false
	}
	host := h
	if strings.Contains(h, ":") {
		var err error
		host, _, err = net.SplitHostPort(h)
		if err != nil || host == "" {
			return false
		}
	}
	for i := 0; i < len(host); i++ {
		c := host[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '-') {
			return false
		}
	}
	return true
}

func (b *Bridge) ServeAPIGW(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/@connections/") {
		b.HandleAPIGWManagement(w, r)
		return
	}
	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		sess := b.sm.Active()
		host := strings.ToLower(cleanHost(r.Host))
		sub := strings.TrimSuffix(host, ".apigw.ingress.localhost")
		apiID := sub
		if idx := strings.IndexByte(sub, '-'); idx > 0 {
			apiID = sub[:idx]
		}
		var cfg *APIGWConfig
		if sess != nil {
			cfg, _ = b.resolveAPIGWConfig(r.Context(), sess, apiID)
		}
		b.ServeAPIGWWebSocket(w, r, func(wctx context.Context, connID, routeKey string, msgBody []byte) {
			if sess == nil || cfg == nil || b.lambdaSvc == nil {
				return
			}
			var matched *APIGWRouteDef
			for i := range cfg.Routes {
				rk := cfg.Routes[i].Path
				if rk == routeKey || (routeKey == "$default" && rk == "$default") {
					matched = &cfg.Routes[i]
					break
				}
			}
			if matched == nil {
				for i := range cfg.Routes {
					if cfg.Routes[i].Path == "$default" {
						matched = &cfg.Routes[i]
						break
					}
				}
			}
			if matched == nil || matched.Integration == nil {
				return
			}
			fnARN, fnName := ExtractLambdaARNOrName(matched.Integration.URI)
			if fnName == "" {
				return
			}
			fnReg, fnAcct := extractARNRegionAccount(fnARN)
			if fnReg == "" {
				fnReg = cfg.Region
			}
			if fnAcct == "" {
				fnAcct = cfg.AccountID
			}
			ev, _ := json.Marshal(map[string]any{
				"requestContext": map[string]any{
					"routeKey":     routeKey,
					"connectionId": connID,
					"apiId":        cfg.APIID,
					"eventType":    strings.ToUpper(strings.TrimPrefix(routeKey, "$")),
				},
				"body": string(msgBody),
			})
			_, _ = b.lambdaSvc.Invoke(wctx, sess.ID, fnAcct, fnReg, fnName, ev, "RequestResponse", "")
		})
		return
	}
	sess := b.sm.Active()
	if sess == nil {
		http.Error(w, "no active session", http.StatusServiceUnavailable)
		return
	}
	host := strings.ToLower(cleanHost(r.Host))
	sub := strings.TrimSuffix(host, ".apigw.ingress.localhost")
	apiID := sub
	if idx := strings.IndexByte(sub, '-'); idx > 0 {
		apiID = sub[:idx]
	}

	// Prefer multi-route control-plane resolution when configured.
	if cfg, ok := b.resolveAPIGWConfig(r.Context(), sess, apiID); ok && cfg != nil {
		b.serveAPIGWWithConfig(w, r, sess, sub, apiID, cfg)
		return
	}

	if b.lambdaSvc == nil {
		http.Error(w, "lambda service unavailable", http.StatusServiceUnavailable)
		return
	}

	b.mu.RLock()
	route, ok := b.apigwRoutes[sess.ID+"|"+sub]
	if !ok {
		route, ok = b.apigwRoutes[sess.ID+"|"+apiID]
	}
	wafFn := b.wafEval
	polFn := b.lambdaPolicyCheck
	b.mu.RUnlock()

	acct := sess.AccountID
	reg := ""
	if len(sess.Regions) > 0 {
		reg = sess.Regions[0]
	}
	fnName := ""
	if ok {
		if route.AccountID != "" {
			acct = route.AccountID
		}
		if route.Region != "" {
			reg = route.Region
		}
		fnName = route.FunctionName
	}
	if fnName == "" {
		http.Error(w, "no Lambda integration configured for API "+apiID, http.StatusNotFound)
		return
	}

	var rawBody []byte
	if r.Body != nil {
		rawBody, _ = io.ReadAll(io.LimitReader(r.Body, 4<<20))
	}
	stage, routePath := splitAPIGWStage(sub, r.URL.Path, nil)
	if wafFn != nil {
		stageARN := "arn:aws:apigateway:" + reg + "::/restapis/" + apiID + "/stages/" + stage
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
	if polFn != nil {
		fnARN := fmt.Sprintf("arn:aws:lambda:%s:%s:function:%s", reg, acct, fnName)
		sourceARN := fmt.Sprintf("arn:aws:execute-api:%s:%s:%s/%s/%s%s", reg, acct, apiID, stage, strings.ToUpper(r.Method), routePath)
		if !polFn(r.Context(), sess.ID, acct, reg, fnARN, sourceARN, acct) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"Internal server error"}`))
			return
		}
	}

	headers := make(map[string]string, len(r.Header))
	for k, vs := range r.Header {
		if len(vs) > 0 {
			headers[k] = vs[0]
		}
	}
	query := make(map[string]string, len(r.URL.Query()))
	for k, vs := range r.URL.Query() {
		if len(vs) > 0 {
			query[k] = vs[0]
		}
	}
	event, _ := json.Marshal(map[string]any{
		"httpMethod":            r.Method,
		"path":                  r.URL.Path,
		"headers":               headers,
		"queryStringParameters": query,
		"body":                  string(rawBody),
		"requestContext": map[string]any{
			"apiId":     apiID,
			"accountId": acct,
		},
	})
	res, err := b.lambdaSvc.Invoke(r.Context(), sess.ID, acct, reg, fnName, event, "RequestResponse", "")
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

// ServeLambdaURL handles *.lambda-url.ingress.localhost requests using the Lambda Function URL v2 envelope.
func (b *Bridge) ServeLambdaURL(w http.ResponseWriter, r *http.Request) {
	sess := b.sm.Active()
	if sess == nil {
		http.Error(w, "no active session", http.StatusServiceUnavailable)
		return
	}
	if b.lambdaSvc == nil {
		http.Error(w, "lambda service unavailable", http.StatusServiceUnavailable)
		return
	}
	host := strings.ToLower(cleanHost(r.Host))
	urlID := strings.TrimSuffix(host, ".lambda-url.ingress.localhost")
	cfg, err := b.lambdaSvc.Store().GetFunctionUrlByID(r.Context(), sess.ID, urlID)
	if err != nil || cfg == nil {
		http.Error(w, "lambda function URL not found", http.StatusNotFound)
		return
	}
	if cfg.Cors != nil {
		if origin := r.Header.Get("Origin"); origin != "" {
			for _, ao := range cfg.Cors.AllowOrigins {
				if ao == "*" || strings.EqualFold(ao, origin) {
					w.Header().Set("Access-Control-Allow-Origin", ao)
					break
				}
			}
		}
		if len(cfg.Cors.AllowMethods) > 0 {
			w.Header().Set("Access-Control-Allow-Methods", strings.Join(cfg.Cors.AllowMethods, ", "))
		}
		if len(cfg.Cors.AllowHeaders) > 0 {
			w.Header().Set("Access-Control-Allow-Headers", strings.Join(cfg.Cors.AllowHeaders, ", "))
		}
		if len(cfg.Cors.ExposeHeaders) > 0 {
			w.Header().Set("Access-Control-Expose-Headers", strings.Join(cfg.Cors.ExposeHeaders, ", "))
		}
		if cfg.Cors.AllowCredentials {
			w.Header().Set("Access-Control-Allow-Credentials", "true")
		}
		if cfg.Cors.MaxAge > 0 {
			w.Header().Set("Access-Control-Max-Age", strconv.Itoa(cfg.Cors.MaxAge))
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}

	var rawBody []byte
	if r.Body != nil {
		rawBody, _ = io.ReadAll(io.LimitReader(r.Body, 4<<20))
	}
	if strings.EqualFold(cfg.AuthType, "AWS_IAM") {
		b.mu.RLock()
		stsSvc := b.stsSvc
		eval := b.eval
		scpFn := b.scpLookup
		b.mu.RUnlock()
		if stsSvc == nil || eval == nil {
			http.Error(w, "IAM auth unavailable for function URL", http.StatusForbidden)
			return
		}
		ak, sigRegion, sigSvc, _, _, err := gateway.ParseSigV4(r)
		if err != nil {
			http.Error(w, "Forbidden: "+err.Error(), http.StatusForbidden)
			return
		}
		if !strings.EqualFold(sigSvc, "lambda") || (cfg.Region != "" && !strings.EqualFold(sigRegion, cfg.Region)) {
			http.Error(w, "Forbidden: SigV4 credential scope must match lambda/"+cfg.Region, http.StatusForbidden)
			return
		}
		caller, ok := stsSvc.ResolveAccessKey(ak)
		if !ok || caller.SessionID != sess.ID {
			http.Error(w, "Forbidden: invalid credentials", http.StatusForbidden)
			return
		}
		if err := gateway.VerifySigV4(r, rawBody, caller); err != nil {
			http.Error(w, "Forbidden: "+err.Error(), http.StatusForbidden)
			return
		}
		var mgmtAcct string
		var scpLevels [][]iam.PolicyDoc
		if scpFn != nil {
			var scpErr error
			mgmtAcct, scpLevels, scpErr = scpFn(r.Context(), sess.ID, caller.AccountID)
			if scpErr != nil {
				http.Error(w, "InternalError: failed resolving organization SCP chain", http.StatusInternalServerError)
				return
			}
		}
		sourceIP, _, _ := net.SplitHostPort(r.RemoteAddr)
		evalCtx := map[string]string{"aws:RequestedRegion": cfg.Region}
		if sourceIP != "" {
			evalCtx["aws:SourceIp"] = sourceIP
		}
		// AccountID MUST be the resource owner's account (cfg.AccountID) so cross-account
		// root/IAM principals require an explicit resource-based policy allow on Account A.
		dec := eval.Evaluate(r.Context(), sess.ID, iam.EvalRequest{
			AccountID:           cfg.AccountID,
			ManagementAccountID: mgmtAcct,
			PrincipalARN:        caller.PrincipalARN,
			ParentPrincipalARN:  caller.ParentPrincipalARN,
			Action:              "lambda:InvokeFunctionUrl",
			Resource:            cfg.FunctionArn,
			Context:             evalCtx,
			SessionPolicy:       caller.SessionPolicy,
			SCPLevels:           scpLevels,
		})
		if !dec.Allowed {
			http.Error(w, "Forbidden: "+dec.Reason, http.StatusForbidden)
			return
		}
	}

	headers := make(map[string]string, len(r.Header))
	for k, vs := range r.Header {
		if len(vs) > 0 {
			headers[strings.ToLower(k)] = vs[0]
		}
	}
	query := make(map[string]string, len(r.URL.Query()))
	for k, vs := range r.URL.Query() {
		if len(vs) > 0 {
			query[k] = vs[0]
		}
	}
	event, _ := json.Marshal(map[string]any{
		"version":               "2.0",
		"routeKey":              "$default",
		"rawPath":               r.URL.Path,
		"rawQueryString":        r.URL.RawQuery,
		"headers":               headers,
		"queryStringParameters": query,
		"body":                  string(rawBody),
		"isBase64Encoded":       false,
		"requestContext": map[string]any{
			"accountId":  cfg.AccountID,
			"apiId":      cfg.URLID,
			"domainName": host,
			"http": map[string]any{
				"method": r.Method,
				"path":   r.URL.Path,
			},
		},
	})
	res, err := b.lambdaSvc.Invoke(r.Context(), sess.ID, cfg.AccountID, cfg.Region, cfg.FunctionName, event, "RequestResponse", "")
	if err != nil {
		status := http.StatusBadGateway
		if strings.Contains(err.Error(), "TooManyRequestsException") {
			status = http.StatusTooManyRequests
		} else if strings.Contains(err.Error(), "ResourceNotFoundException") {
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
	var proxyResp struct {
		StatusCode int               `json:"statusCode"`
		Headers    map[string]string `json:"headers"`
		Body       string            `json:"body"`
	}
	if err := json.Unmarshal(res.Payload, &proxyResp); err == nil && proxyResp.StatusCode >= 100 && proxyResp.StatusCode <= 599 {
		for k, v := range proxyResp.Headers {
			w.Header().Set(k, v)
		}
		if w.Header().Get("Content-Type") == "" {
			w.Header().Set("Content-Type", "application/json")
		}
		w.WriteHeader(proxyResp.StatusCode)
		_, _ = w.Write([]byte(proxyResp.Body))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(res.Payload)
}

func (b *Bridge) ServeCloudFront(w http.ResponseWriter, r *http.Request) {
	sess := b.sm.Active()
	if sess == nil {
		http.Error(w, "no active session", http.StatusServiceUnavailable)
		return
	}
	if !hasSafeEdgePath(r.URL.EscapedPath()) || !hasSafeEdgePath(r.URL.Path) {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	host := strings.ToLower(cleanHost(r.Host))
	distID := strings.TrimSuffix(host, ".cf.ingress.localhost")
	cachePath := r.URL.EscapedPath()
	if r.URL.RawQuery != "" {
		cachePath += "?" + r.URL.RawQuery
	}
	cacheKey := sess.ID + "|" + distID + "|" + cachePath
	var rawBody []byte
	if r.Body != nil {
		rawBody, _ = io.ReadAll(io.LimitReader(r.Body, 4<<20))
	}

	b.mu.RLock()
	wafFn := b.wafEval
	legacyOrigin, hasLegacyOrigin := b.cfOrigins[sess.ID+"|"+distID]
	b.mu.RUnlock()

	var dist *CFDistribution
	var behavior CFCacheBehavior
	var originDef CFOriginDef
	hasDist := false
	if !hasLegacyOrigin {
		if resolved, ok := b.resolveCFDistribution(r.Context(), sess, distID); ok && resolved != nil {
			dist = resolved
			hasDist = true
			if bh, od, ok := selectCFBehaviorAndOrigin(dist, r.URL.Path); ok {
				behavior = bh
				originDef = od
			} else {
				http.Error(w, "distribution has no origins", http.StatusNotFound)
				return
			}
		} else {
			http.Error(w, "distribution not found", http.StatusNotFound)
			return
		}
	} else {
		originDef = CFOriginDef{
			Kind:   legacyOrigin.Kind,
			Target: legacyOrigin.Target,
		}
		reg := legacyOrigin.Region
		if reg == "" && len(sess.Regions) > 0 {
			reg = sess.Regions[0]
		}
		acct := legacyOrigin.AccountID
		if acct == "" {
			acct = sess.AccountID
		}
		dist = &CFDistribution{
			ID:        strings.ToUpper(distID),
			ARN:       "arn:aws:cloudfront::" + acct + ":distribution/" + strings.ToUpper(distID),
			AccountID: acct,
			Region:    reg,
		}
	}

	// WAFv2 evaluation against CloudFront distribution ARN using the distribution owner's account ID.
	if wafFn != nil {
		ownerAcct := sess.AccountID
		if dist != nil && dist.AccountID != "" {
			ownerAcct = dist.AccountID
		}
		distARN := "arn:aws:cloudfront::" + ownerAcct + ":distribution/" + strings.ToUpper(distID)
		if dist != nil && dist.ARN != "" {
			distARN = dist.ARN
		}
		if blocked, st, hdrs, rb := wafFn(r.Context(), sess.ID, ownerAcct, distARN, r, rawBody); blocked {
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

	// Enforce ViewerProtocolPolicy: redirect-to-https & https-only, AllowedMethods, Signed URLs/Cookies.
	if hasDist && !checkCFHTTPSOnly(behavior, r) {
		http.Error(w, "Forbidden: HTTPS required", http.StatusForbidden)
		return
	}
	if hasDist && !checkCFMethodAllowed(behavior, r.Method) {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if hasDist && behavior.TrustedSigners && !ValidateCFSignedRequest(r, time.Now().UTC()) {
		http.Error(w, "Forbidden: valid CloudFront signature required", http.StatusForbidden)
		return
	}
	if hasDist && strings.EqualFold(behavior.ViewerProtocolPolicy, "redirect-to-https") {
		if r.TLS == nil {
			if !isValidRedirectHost(r.Host) {
				http.Error(w, "invalid Host header", http.StatusBadRequest)
				return
			}
			target := "https://" + r.Host + r.URL.RequestURI()
			http.Redirect(w, r, target, http.StatusMovedPermanently)
			return
		}
	}

	cacheable := r.Method == http.MethodGet || r.Method == http.MethodHead
	if cacheable {
		b.mu.RLock()
		ent, ok := b.cache[cacheKey]
		b.mu.RUnlock()
		if ok && time.Now().Before(ent.expiresAt) {
			if ent.contentType != "" {
				w.Header().Set("Content-Type", ent.contentType)
			}
			w.Header().Set("X-Cache", "Hit from cloudfront")
			w.WriteHeader(ent.status)
			if r.Method != http.MethodHead {
				_, _ = w.Write(ent.body)
			}
			return
		}
	}

	status, originHdrs, body, err := b.fetchCFOrigin(r.Context(), sess, dist, originDef, r, rawBody, cachePath)
	// OriginGroup failover: if target is an origin group and primary failed or matched failover codes, try secondary.
	if hasDist && len(dist.OriginGroups) > 0 {
		for _, g := range dist.OriginGroups {
			if g.ID == behavior.TargetOriginID && g.SecondaryOriginID != "" && (err != nil || shouldFailoverStatus(g, status)) {
				for _, o := range dist.Origins {
					if o.ID == g.SecondaryOriginID {
						status, originHdrs, body, err = b.fetchCFOrigin(r.Context(), sess, dist, o, r, rawBody, cachePath)
						break
					}
				}
				break
			}
		}
	}
	if err != nil {
		http.Error(w, "cloudfront origin error: "+err.Error(), http.StatusBadGateway)
		return
	}

	// Apply CustomErrorResponses when origin returns a configured error status.
	if hasDist && status >= 400 && len(dist.CustomErrorResponses) > 0 {
		for _, cer := range dist.CustomErrorResponses {
			if cer.ErrorCode == status && cer.ResponsePagePath != "" {
				_, errOrigin, ok := selectCFBehaviorAndOrigin(dist, cer.ResponsePagePath)
				if !ok {
					errOrigin = originDef
				}
				errReq := r.Clone(r.Context())
				errReq.Method = http.MethodGet
				eStatus, eHdrs, eBody, eErr := b.fetchCFOrigin(r.Context(), sess, dist, errOrigin, errReq, nil, cer.ResponsePagePath)
				if eErr == nil && eStatus < 400 {
					status = cer.ErrorCode
					if cer.ResponseCode > 0 {
						status = cer.ResponseCode
					}
					originHdrs = eHdrs
					body = eBody
				}
				break
			}
		}
	}

	ct := ""
	if originHdrs != nil {
		ct = originHdrs.Get("Content-Type")
	}
	if cacheable && status >= 200 && status < 400 {
		ttl := computeCFTTL(behavior, originHdrs, b.ttl)
		if ttl > 0 {
			b.mu.Lock()
			b.cache[cacheKey] = cacheEntry{
				status:      status,
				contentType: ct,
				body:        body,
				expiresAt:   time.Now().Add(ttl),
			}
			b.mu.Unlock()
		}
	}
	copyRespHeaders(w.Header(), originHdrs)
	if ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("X-Cache", "Miss from cloudfront")
	outBody, compressed := gzipIfRequested(behavior, r, body)
	if compressed {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Add("Vary", "Accept-Encoding")
		w.Header().Del("Content-Length")
	}
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(outBody)
	}
}

func hasSafeEdgePath(raw string) bool {
	if strings.Contains(raw, "\\") || strings.Contains(strings.ToLower(raw), "%2e%2e") {
		return false
	}
	for _, seg := range strings.Split(raw, "/") {
		if seg == ".." {
			return false
		}
	}
	return true
}

func (b *Bridge) resolveCFOriginFromGateway(ctx context.Context, sess *arena.Session, distID string) (CFOrigin, bool) {
	if b.gw == nil || b.getCaller == nil {
		return CFOrigin{}, false
	}
	caller := b.getCaller(sess.ID)
	if caller == nil {
		return CFOrigin{}, false
	}
	path := "/2020-05-31/distribution/" + strings.ToUpper(distID)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, path, bytes.NewReader(nil))
	if strings.HasPrefix(caller.AccessKeyID, "ASIA") && caller.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", caller.SessionToken)
	}
	gateway.SignRequestV4(req, nil, caller.AccessKeyID, caller.SecretAccessKey, sess.Regions[0], "cloudfront", time.Now().UTC())
	rec := httptest.NewRecorder()
	b.gw.ServeHTTP(rec, req)
	if rec.Code >= 400 {
		return CFOrigin{}, false
	}
	return parseCFOriginDomain(sess.AccountID, sess.Regions[0], rec.Body.String())
}

func parseCFOriginDomain(acct, reg, xmlBody string) (CFOrigin, bool) {
	dist, ok := parseCFDistributionConfig(acct, reg, xmlBody)
	if !ok || len(dist.Origins) == 0 {
		return CFOrigin{}, false
	}
	o := dist.Origins[0]
	return CFOrigin{AccountID: acct, Region: reg, Kind: o.Kind, Target: o.Target}, true
}

func (b *Bridge) fetchOrigin(ctx context.Context, sess *arena.Session, origin CFOrigin, reqPath string) (int, string, []byte, error) {
	p := reqPath
	if p == "" || p == "/" {
		p = "/index.html"
	}
	switch origin.Kind {
	case "s3":
		if b.gw == nil || b.getCaller == nil {
			return http.StatusOK, "text/plain", []byte("origin:" + origin.Target + p), nil
		}
		caller := b.getCaller(sess.ID)
		if caller == nil {
			return http.StatusForbidden, "text/plain", nil, nil
		}
		s3Path := "/" + strings.TrimPrefix(origin.Target, "/") + p
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, s3Path, bytes.NewReader(nil))
		if strings.HasPrefix(caller.AccessKeyID, "ASIA") && caller.SessionToken != "" {
			req.Header.Set("X-Amz-Security-Token", caller.SessionToken)
		}
		gateway.SignRequestV4(req, nil, caller.AccessKeyID, caller.SecretAccessKey, origin.Region, "s3", time.Now().UTC())
		rec := httptest.NewRecorder()
		b.gw.ServeHTTP(rec, req)
		return rec.Code, rec.Header().Get("Content-Type"), rec.Body.Bytes(), nil
	case "alb":
		if b.elbv2Svc == nil {
			return http.StatusServiceUnavailable, "text/plain", []byte("elbv2 unavailable"), nil
		}
		routerName, targetIP, port, fixedStatus, fixedBody, ok := b.elbv2Svc.RouteHTTP(ctx, sess.ID, origin.Target, p)
		if !ok {
			return http.StatusBadGateway, "text/plain", []byte("alb origin not found"), nil
		}
		if fixedStatus > 0 {
			return fixedStatus, "text/plain", []byte(fixedBody), nil
		}
		b.mu.RLock()
		proxyFn := b.albProxy
		b.mu.RUnlock()
		if proxyFn != nil && routerName != "" && targetIP != "" {
			return proxyFn(ctx, routerName, targetIP, port, http.MethodGet, p)
		}
		return http.StatusOK, "text/plain", []byte("alb-origin-ok"), nil
	default:
		return http.StatusOK, "text/plain", []byte("origin:" + origin.Target + p), nil
	}
}
