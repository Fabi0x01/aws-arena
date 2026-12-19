package edge

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/elbv2"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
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

// Bridge routes *.apigw.ingress.localhost requests to Go Lambda functions
// and *.cf.ingress.localhost requests to S3/ALB origins with an in-memory edge cache.
type Bridge struct {
	lambdaSvc *lambda.Service
	elbv2Svc  *elbv2.Service
	gw        *gateway.Gateway
	getCaller func(sessionID string) *sts.CallerIdentity
	sm        *arena.SessionManager
	ttl       time.Duration

	mu          sync.RWMutex
	apigwRoutes map[string]APIGWRoute // key: sessionID|apiID
	cfOrigins   map[string]CFOrigin   // key: sessionID|distID
	cache       map[string]cacheEntry // key: sessionID|distID|path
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
		cfOrigins:   make(map[string]CFOrigin),
		cache:       make(map[string]cacheEntry),
	}
}

func (b *Bridge) RegisterAPIGWRoute(sid, apiID, acct, reg, fnName string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.apigwRoutes[sid+"|"+strings.ToLower(apiID)] = APIGWRoute{AccountID: acct, Region: reg, FunctionName: fnName}
}

func (b *Bridge) RegisterCFOrigin(sid, distID string, origin CFOrigin) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cfOrigins[sid+"|"+strings.ToLower(distID)] = origin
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
	for k := range b.cfOrigins {
		if strings.HasPrefix(k, prefix) {
			delete(b.cfOrigins, k)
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

func (b *Bridge) ServeAPIGW(w http.ResponseWriter, r *http.Request) {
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
	sub := strings.TrimSuffix(host, ".apigw.ingress.localhost")
	apiID := sub
	if idx := strings.IndexByte(sub, '-'); idx > 0 {
		apiID = sub[:idx]
	}

	b.mu.RLock()
	route, ok := b.apigwRoutes[sess.ID+"|"+sub]
	if !ok {
		route, ok = b.apigwRoutes[sess.ID+"|"+apiID]
	}
	b.mu.RUnlock()

	acct := sess.AccountID
	reg := sess.Regions[0]
	fnName := ""
	if ok {
		acct = route.AccountID
		if route.Region != "" {
			reg = route.Region
		}
		fnName = route.FunctionName
	}
	if fnName == "" {
		if h := strings.TrimSpace(r.Header.Get("X-Arena-Lambda-Function")); h != "" {
			fnName = h
		}
	}
	if fnName == "" {
		// Fallback convention: /<stage>/<fnName>
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) >= 2 && parts[1] != "" {
			fnName = parts[1]
		} else if len(parts) == 1 && parts[0] != "" {
			fnName = parts[0]
		}
	}
	if fnName == "" {
		http.Error(w, "no Lambda integration configured for API "+apiID, http.StatusNotFound)
		return
	}

	rawBody, _ := io.ReadAll(io.LimitReader(r.Body, 4<<20))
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
	// Interpret API Gateway Lambda proxy integration envelope when present.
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
	host := strings.ToLower(cleanHost(r.Host))
	distID := strings.TrimSuffix(host, ".cf.ingress.localhost")
	cacheKey := sess.ID + "|" + distID + "|" + r.URL.Path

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

	b.mu.RLock()
	origin, hasOrigin := b.cfOrigins[sess.ID+"|"+distID]
	b.mu.RUnlock()
	if !hasOrigin {
		if resolved, ok := b.resolveCFOriginFromGateway(r.Context(), sess, distID); ok {
			origin = resolved
		} else {
			// Default fallback: treat distID as an S3 bucket when caller exists on gateway.
			origin = CFOrigin{
				AccountID: sess.AccountID,
				Region:    sess.Regions[0],
				Kind:      "s3",
				Target:    distID,
			}
		}
	}

	status, ct, body, err := b.fetchOrigin(r.Context(), sess, origin, r.URL.Path)
	if err != nil {
		http.Error(w, "cloudfront origin error: "+err.Error(), http.StatusBadGateway)
		return
	}
	if cacheable && status >= 200 && status < 400 {
		b.mu.Lock()
		b.cache[cacheKey] = cacheEntry{
			status:      status,
			contentType: ct,
			body:        body,
			expiresAt:   time.Now().Add(b.ttl),
		}
		b.mu.Unlock()
	}
	if ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("X-Cache", "Miss from cloudfront")
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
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
	// Scope search inside <Origins> / <Origin> when present to avoid matching <DomainName> of the distribution itself.
	scope := xmlBody
	if i := strings.Index(scope, "<Origin>"); i >= 0 {
		scope = scope[i:]
	} else if i := strings.Index(scope, "<Origins>"); i >= 0 {
		scope = scope[i:]
	}
	open := "<DomainName>"
	closeTag := "</DomainName>"
	i := strings.Index(scope, open)
	if i < 0 {
		return CFOrigin{}, false
	}
	scope = scope[i+len(open):]
	j := strings.Index(scope, closeTag)
	if j < 0 {
		return CFOrigin{}, false
	}
	domain := strings.TrimSpace(scope[:j])
	if domain == "" {
		return CFOrigin{}, false
	}
	lower := strings.ToLower(domain)
	if strings.HasSuffix(lower, ".alb.ingress.localhost") || strings.HasSuffix(lower, ".nlb.ingress.localhost") {
		return CFOrigin{AccountID: acct, Region: reg, Kind: "alb", Target: domain}, true
	}
	if idx := strings.Index(lower, ".s3"); idx > 0 && strings.Contains(lower, "amazonaws.com") {
		return CFOrigin{AccountID: acct, Region: reg, Kind: "s3", Target: domain[:idx]}, true
	}
	return CFOrigin{AccountID: acct, Region: reg, Kind: "s3", Target: domain}, true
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
		_, _, _, fixedStatus, fixedBody, ok := b.elbv2Svc.RouteHTTP(ctx, sess.ID, origin.Target, p)
		if !ok {
			return http.StatusBadGateway, "text/plain", []byte("alb origin not found"), nil
		}
		if fixedStatus > 0 {
			return fixedStatus, "text/plain", []byte(fixedBody), nil
		}
		return http.StatusOK, "text/plain", []byte("alb-origin-ok"), nil
	default:
		return http.StatusOK, "text/plain", []byte("origin:" + origin.Target + p), nil
	}
}
