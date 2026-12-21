package edge

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
)

type CFOriginDef struct {
	ID                    string
	DomainName            string
	OriginPath            string
	Kind                  string // "s3", "alb", "http"
	Target                string // bucket name, ALB DNS name, or URL/domain
	OriginAccessControlID string
	OriginAccessIdentity  string
	HTTPPort              int
	HTTPSPort             int
	OriginProtocolPolicy  string
	IsCustomHTTP          bool
}

type CFCacheBehavior struct {
	PathPattern          string
	TargetOriginID       string
	ViewerProtocolPolicy string // allow-all, redirect-to-https, https-only
	MinTTL               int64
	DefaultTTL           int64
	MaxTTL               int64
	HasMaxTTL            bool
	AllowedMethods       []string
	TrustedSigners       bool
	Compress             bool
}

type CFOriginGroup struct {
	ID                  string
	PrimaryOriginID     string
	SecondaryOriginID   string
	FailoverStatusCodes []int
}

type CFCustomErrorResponse struct {
	ErrorCode        int
	ResponsePagePath string
	ResponseCode     int
}

type CFDistribution struct {
	ID                   string
	ARN                  string
	AccountID            string
	Region               string
	DefaultRootObject    string
	Origins              []CFOriginDef
	OriginGroups         []CFOriginGroup
	DefaultCacheBehavior CFCacheBehavior
	CacheBehaviors       []CFCacheBehavior
	CustomErrorResponses []CFCustomErrorResponse
}

type cachedCFDist struct {
	dist      *CFDistribution
	expiresAt time.Time
}

type CFFetcher func(ctx context.Context, sessionID, accountID, region, distID string) (*CFDistribution, bool)
type S3PolicyEvaluator func(ctx context.Context, sessionID, ownerAcct, bucket, key, distARN string, hasOACOrOAI bool) (allowed bool, reason string)
type ALBRequestProxyFunc func(ctx context.Context, routerName, targetIP string, port int, r *http.Request, body []byte, reqURI string) (status int, hdrs http.Header, respBody []byte, err error)

func (b *Bridge) SetCFFetcher(fn CFFetcher) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cfFetcher = fn
}

func (b *Bridge) SetS3PolicyEvaluator(fn S3PolicyEvaluator) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.s3PolicyEval = fn
}

func (b *Bridge) SetALBRequestProxy(fn ALBRequestProxyFunc) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.albReqProxy = fn
}

func (b *Bridge) InvalidateCFDistribution(sid, distID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if distID == "" {
		prefix := sid + "|"
		for k := range b.cfDistCache {
			if strings.HasPrefix(k, prefix) {
				delete(b.cfDistCache, k)
			}
		}
		return
	}
	delete(b.cfDistCache, sid+"|"+strings.ToLower(distID))
}

func parseCFDistributionConfig(acct, reg, xmlBody string) (*CFDistribution, bool) {
	type xmlOrigin struct {
		ID                    string `xml:"Id"`
		DomainName            string `xml:"DomainName"`
		OriginPath            string `xml:"OriginPath"`
		OriginAccessControlID string `xml:"OriginAccessControlId"`
		S3OriginConfig        *struct {
			OriginAccessIdentity string `xml:"OriginAccessIdentity"`
		} `xml:"S3OriginConfig"`
		CustomOriginConfig *struct {
			HTTPPort             int    `xml:"HTTPPort"`
			HTTPSPort            int    `xml:"HTTPSPort"`
			OriginProtocolPolicy string `xml:"OriginProtocolPolicy"`
		} `xml:"CustomOriginConfig"`
	}
	type xmlBehavior struct {
		PathPattern          string `xml:"PathPattern"`
		TargetOriginID       string `xml:"TargetOriginId"`
		ViewerProtocolPolicy string `xml:"ViewerProtocolPolicy"`
		MinTTL               int64  `xml:"MinTTL"`
		DefaultTTL           int64  `xml:"DefaultTTL"`
		MaxTTL               *int64 `xml:"MaxTTL"`
		Compress             bool   `xml:"Compress"`
		TrustedSigners       *struct {
			Enabled bool `xml:"Enabled"`
		} `xml:"TrustedSigners"`
		TrustedKeyGroups *struct {
			Quantity int      `xml:"Quantity"`
			Items    []string `xml:"Items>KeyGroup"`
		} `xml:"TrustedKeyGroups"`
		AllowedMethods struct {
			Items []string `xml:"Items>Method"`
		} `xml:"AllowedMethods"`
	}
	type xmlOriginGroup struct {
		ID               string `xml:"Id"`
		FailoverCriteria struct {
			StatusCodes struct {
				Items []int `xml:"Items>StatusCode"`
			} `xml:"StatusCodes"`
		} `xml:"FailoverCriteria"`
		Members struct {
			Items []struct {
				OriginID string `xml:"OriginId"`
			} `xml:"Items>OriginGroupMember"`
		} `xml:"Members"`
	}
	type xmlCustomErr struct {
		ErrorCode        int    `xml:"ErrorCode"`
		ResponsePagePath string `xml:"ResponsePagePath"`
		ResponseCode     int    `xml:"ResponseCode"`
	}
	type xmlDistConfig struct {
		DefaultRootObject string `xml:"DefaultRootObject"`
		Origins           struct {
			Items  []xmlOrigin `xml:"Items>Origin"`
			Direct []xmlOrigin `xml:"Origin"`
		} `xml:"Origins"`
		OriginGroups struct {
			Items  []xmlOriginGroup `xml:"Items>OriginGroup"`
			Direct []xmlOriginGroup `xml:"OriginGroup"`
		} `xml:"OriginGroups"`
		DefaultCacheBehavior xmlBehavior `xml:"DefaultCacheBehavior"`
		CacheBehaviors       struct {
			Items  []xmlBehavior `xml:"Items>CacheBehavior"`
			Direct []xmlBehavior `xml:"CacheBehavior"`
		} `xml:"CacheBehaviors"`
		CustomErrorResponses struct {
			Items  []xmlCustomErr `xml:"Items>CustomErrorResponse"`
			Direct []xmlCustomErr `xml:"CustomErrorResponse"`
		} `xml:"CustomErrorResponses"`
	}
	var env struct {
		ID     string         `xml:"Id"`
		ARN    string         `xml:"ARN"`
		Config *xmlDistConfig `xml:"DistributionConfig"`
	}
	var cfg *xmlDistConfig
	if err := xml.Unmarshal([]byte(xmlBody), &env); err == nil && env.Config != nil {
		cfg = env.Config
	} else {
		var direct xmlDistConfig
		if err := xml.Unmarshal([]byte(xmlBody), &direct); err != nil {
			return nil, false
		}
		cfg = &direct
	}

	rawOrigins := cfg.Origins.Items
	if len(rawOrigins) == 0 {
		rawOrigins = cfg.Origins.Direct
	}
	if len(rawOrigins) == 0 {
		return nil, false
	}

	dist := &CFDistribution{
		ID:                strings.TrimSpace(env.ID),
		ARN:               strings.TrimSpace(env.ARN),
		AccountID:         acct,
		Region:            reg,
		DefaultRootObject: strings.TrimSpace(cfg.DefaultRootObject),
		Origins:           make([]CFOriginDef, 0, len(rawOrigins)),
	}
	if dist.ARN == "" && dist.ID != "" && acct != "" {
		dist.ARN = fmt.Sprintf("arn:aws:cloudfront::%s:distribution/%s", acct, dist.ID)
	}
	for _, o := range rawOrigins {
		domain := strings.TrimSpace(o.DomainName)
		if domain == "" {
			continue
		}
		od := CFOriginDef{
			ID:                    strings.TrimSpace(o.ID),
			DomainName:            domain,
			OriginPath:            strings.TrimSpace(o.OriginPath),
			OriginAccessControlID: strings.TrimSpace(o.OriginAccessControlID),
		}
		if o.S3OriginConfig != nil {
			od.OriginAccessIdentity = strings.TrimSpace(o.S3OriginConfig.OriginAccessIdentity)
		}
		if o.CustomOriginConfig != nil {
			od.HTTPPort = o.CustomOriginConfig.HTTPPort
			od.HTTPSPort = o.CustomOriginConfig.HTTPSPort
			od.OriginProtocolPolicy = strings.TrimSpace(o.CustomOriginConfig.OriginProtocolPolicy)
		}
		lower := strings.ToLower(domain)
		switch {
		case strings.HasSuffix(lower, ".alb.ingress.localhost") || strings.HasSuffix(lower, ".nlb.ingress.localhost"):
			od.Kind = "alb"
			od.Target = domain
		case strings.Contains(lower, ".s3") && strings.Contains(lower, "amazonaws.com"):
			od.Kind = "s3"
			od.Target = domain[:strings.Index(lower, ".s3")]
		case o.CustomOriginConfig != nil || strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://"):
			od.Kind = "http"
			od.Target = domain
			od.IsCustomHTTP = true
		default:
			od.Kind = "s3"
			od.Target = domain
		}
		dist.Origins = append(dist.Origins, od)
	}
	if len(dist.Origins) == 0 {
		return nil, false
	}

	toBehavior := func(b xmlBehavior) CFCacheBehavior {
		bh := CFCacheBehavior{
			PathPattern:          strings.TrimSpace(b.PathPattern),
			TargetOriginID:       strings.TrimSpace(b.TargetOriginID),
			ViewerProtocolPolicy: strings.TrimSpace(b.ViewerProtocolPolicy),
			MinTTL:               b.MinTTL,
			DefaultTTL:           b.DefaultTTL,
			AllowedMethods:       b.AllowedMethods.Items,
			Compress:             b.Compress,
			TrustedSigners:       (b.TrustedSigners != nil && b.TrustedSigners.Enabled) || (b.TrustedKeyGroups != nil && (b.TrustedKeyGroups.Quantity > 0 || len(b.TrustedKeyGroups.Items) > 0)),
		}
		if b.MaxTTL != nil {
			bh.MaxTTL = *b.MaxTTL
			bh.HasMaxTTL = true
		}
		return bh
	}
	rawGroups := cfg.OriginGroups.Items
	if len(rawGroups) == 0 {
		rawGroups = cfg.OriginGroups.Direct
	}
	for _, g := range rawGroups {
		if len(g.Members.Items) >= 2 {
			dist.OriginGroups = append(dist.OriginGroups, CFOriginGroup{
				ID:                  strings.TrimSpace(g.ID),
				PrimaryOriginID:     strings.TrimSpace(g.Members.Items[0].OriginID),
				SecondaryOriginID:   strings.TrimSpace(g.Members.Items[1].OriginID),
				FailoverStatusCodes: g.FailoverCriteria.StatusCodes.Items,
			})
		}
	}
	dist.DefaultCacheBehavior = toBehavior(cfg.DefaultCacheBehavior)
	rawBehaviors := cfg.CacheBehaviors.Items
	if len(rawBehaviors) == 0 {
		rawBehaviors = cfg.CacheBehaviors.Direct
	}
	for _, bh := range rawBehaviors {
		dist.CacheBehaviors = append(dist.CacheBehaviors, toBehavior(bh))
	}
	rawErrs := cfg.CustomErrorResponses.Items
	if len(rawErrs) == 0 {
		rawErrs = cfg.CustomErrorResponses.Direct
	}
	for _, er := range rawErrs {
		if er.ErrorCode > 0 {
			dist.CustomErrorResponses = append(dist.CustomErrorResponses, CFCustomErrorResponse{
				ErrorCode:        er.ErrorCode,
				ResponsePagePath: strings.TrimSpace(er.ResponsePagePath),
				ResponseCode:     er.ResponseCode,
			})
		}
	}
	return dist, true
}

func (b *Bridge) resolveCFDistribution(ctx context.Context, sess *arena.Session, distID string) (*CFDistribution, bool) {
	key := sess.ID + "|" + strings.ToLower(distID)
	now := time.Now()
	b.mu.RLock()
	ent, ok := b.cfDistCache[key]
	fetcher := b.cfFetcher
	b.mu.RUnlock()
	if ok && now.Before(ent.expiresAt) {
		return ent.dist, ent.dist != nil
	}
	if fetcher != nil {
		reg := "us-east-1"
		if len(sess.Regions) > 0 {
			reg = sess.Regions[0]
		}
		if dist, found := fetcher(ctx, sess.ID, sess.AccountID, reg, distID); found && dist != nil {
			b.mu.Lock()
			b.cfDistCache[key] = cachedCFDist{dist: dist, expiresAt: now.Add(10 * time.Second)}
			b.mu.Unlock()
			return dist, true
		}
	}
	if b.gw == nil || b.getCaller == nil {
		return nil, false
	}
	caller := b.getCaller(sess.ID)
	if caller == nil {
		return nil, false
	}
	path := "/2020-05-31/distribution/" + strings.ToUpper(distID)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, path, bytes.NewReader(nil))
	if strings.HasPrefix(caller.AccessKeyID, "ASIA") && caller.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", caller.SessionToken)
	}
	reg := "us-east-1"
	if len(sess.Regions) > 0 {
		reg = sess.Regions[0]
	}
	gateway.SignRequestV4(req, nil, caller.AccessKeyID, caller.SecretAccessKey, reg, "cloudfront", time.Now().UTC())
	rec := httptest.NewRecorder()
	b.gw.ServeHTTP(rec, req)
	if rec.Code >= 400 {
		return nil, false
	}
	dist, ok := parseCFDistributionConfig(sess.AccountID, reg, rec.Body.String())
	if !ok {
		return nil, false
	}
	if dist.ID == "" {
		dist.ID = strings.ToUpper(distID)
	}
	if dist.ARN == "" {
		dist.ARN = fmt.Sprintf("arn:aws:cloudfront::%s:distribution/%s", sess.AccountID, dist.ID)
	}
	b.mu.Lock()
	b.cfDistCache[key] = cachedCFDist{dist: dist, expiresAt: now.Add(10 * time.Second)}
	b.mu.Unlock()
	return dist, true
}

func matchCFPathPattern(pattern, path string) bool {
	if pattern == "" || pattern == "*" {
		return true
	}
	return globMatch(pattern, path)
}

func globMatch(pat, s string) bool {
	pi, si := 0, 0
	starIdx, matchIdx := -1, 0
	for si < len(s) {
		if pi < len(pat) && (pat[pi] == '?' || pat[pi] == s[si]) {
			pi++
			si++
		} else if pi < len(pat) && pat[pi] == '*' {
			starIdx = pi
			matchIdx = si
			pi++
		} else if starIdx != -1 {
			pi = starIdx + 1
			matchIdx++
			si = matchIdx
		} else {
			return false
		}
	}
	for pi < len(pat) && pat[pi] == '*' {
		pi++
	}
	return pi == len(pat)
}

func selectCFBehaviorAndOrigin(dist *CFDistribution, reqPath string) (CFCacheBehavior, CFOriginDef, bool) {
	bh := dist.DefaultCacheBehavior
	for _, c := range dist.CacheBehaviors {
		if c.PathPattern != "" && matchCFPathPattern(c.PathPattern, reqPath) {
			bh = c
			break
		}
	}
	if bh.TargetOriginID != "" {
		for _, g := range dist.OriginGroups {
			if g.ID == bh.TargetOriginID {
				for _, o := range dist.Origins {
					if o.ID == g.PrimaryOriginID {
						return bh, o, true
					}
				}
			}
		}
		for _, o := range dist.Origins {
			if o.ID == bh.TargetOriginID {
				return bh, o, true
			}
		}
	}
	if len(dist.Origins) > 0 {
		return bh, dist.Origins[0], true
	}
	return bh, CFOriginDef{}, false
}

func parseCacheControlMaxAge(hdr string) (time.Duration, bool) {
	if hdr == "" {
		return 0, false
	}
	var sMaxAge, maxAge int64
	hasSMax, hasMax := false, false
	for _, part := range strings.Split(hdr, ",") {
		p := strings.ToLower(strings.TrimSpace(part))
		if p == "no-store" || p == "no-cache" {
			return 0, true
		}
		if strings.HasPrefix(p, "s-maxage=") {
			if n, err := strconv.ParseInt(strings.TrimPrefix(p, "s-maxage="), 10, 64); err == nil && n >= 0 {
				sMaxAge = n
				hasSMax = true
			}
		} else if strings.HasPrefix(p, "max-age=") {
			if n, err := strconv.ParseInt(strings.TrimPrefix(p, "max-age="), 10, 64); err == nil && n >= 0 {
				maxAge = n
				hasMax = true
			}
		}
	}
	if hasSMax {
		return time.Duration(sMaxAge) * time.Second, true
	}
	if hasMax {
		return time.Duration(maxAge) * time.Second, true
	}
	return 0, false
}

func computeCFTTL(bh CFCacheBehavior, originHeaders http.Header, fallback time.Duration) time.Duration {
	if bh.MinTTL == 0 && bh.DefaultTTL == 0 && bh.MaxTTL == 0 && !bh.HasMaxTTL {
		if d, ok := parseCacheControlMaxAge(originHeaders.Get("Cache-Control")); ok {
			return d
		}
		return fallback
	}
	ttl := time.Duration(bh.DefaultTTL) * time.Second
	if d, ok := parseCacheControlMaxAge(originHeaders.Get("Cache-Control")); ok {
		ttl = d
	}
	if bh.MinTTL > 0 {
		minD := time.Duration(bh.MinTTL) * time.Second
		if ttl < minD {
			ttl = minD
		}
	}
	if (bh.HasMaxTTL && bh.MaxTTL >= 0) || bh.MaxTTL > 0 {
		maxD := time.Duration(bh.MaxTTL) * time.Second
		if ttl > maxD {
			ttl = maxD
		}
	}
	return ttl
}

func (b *Bridge) fetchCFOrigin(ctx context.Context, sess *arena.Session, dist *CFDistribution, origin CFOriginDef, r *http.Request, body []byte, reqPath string) (int, http.Header, []byte, error) {
	p := reqPath
	if p == "" || p == "/" {
		if dist != nil && dist.DefaultRootObject != "" {
			p = "/" + strings.TrimPrefix(dist.DefaultRootObject, "/")
		} else {
			p = "/index.html"
		}
	}
	if origin.OriginPath != "" {
		prefix := "/" + strings.Trim(origin.OriginPath, "/")
		if prefix != "/" {
			p = prefix + "/" + strings.TrimPrefix(p, "/")
		}
	}

	switch origin.Kind {
	case "s3":
		bucket := strings.TrimSpace(origin.Target)
		if bucket == "" || strings.ContainsAny(bucket, `/\`) || strings.Contains(bucket, "..") {
			h := http.Header{"Content-Type": {"application/xml"}}
			return http.StatusBadRequest, h, []byte(`<Error><Code>InvalidRequest</Code><Message>invalid S3 origin bucket</Message></Error>`), nil
		}
		rawKeyPath, rawQuery, hasQuery := strings.Cut(p, "?")
		if hasTraversalOrBackslash(rawKeyPath) {
			h := http.Header{"Content-Type": {"application/xml"}}
			return http.StatusBadRequest, h, []byte(`<Error><Code>InvalidRequest</Code><Message>invalid S3 object path</Message></Error>`), nil
		}
		hadTrailingSlash := strings.HasSuffix(rawKeyPath, "/")
		cleanKey := path.Clean("/" + rawKeyPath)
		if hadTrailingSlash && cleanKey != "/" {
			cleanKey += "/"
		}
		normP := cleanKey
		if hasQuery {
			normP += "?" + rawQuery
		}
		ownerAcct := sess.AccountID
		distARN := ""
		if dist != nil {
			distARN = dist.ARN
			if dist.AccountID != "" {
				ownerAcct = dist.AccountID
			}
		}
		// Enforce real OAC/OAI or anonymous bucket policy when S3PolicyEvaluator is wired.
		b.mu.RLock()
		s3Eval := b.s3PolicyEval
		s3Override := b.s3FetchOverride
		b.mu.RUnlock()
		if s3Eval != nil {
			hasOACOrOAI := origin.OriginAccessControlID != "" || origin.OriginAccessIdentity != ""
			allowed, reason := s3Eval(ctx, sess.ID, ownerAcct, bucket, cleanKey, distARN, hasOACOrOAI)
			if !allowed {
				var esc bytes.Buffer
				_ = xml.EscapeText(&esc, []byte(reason))
				h := http.Header{"Content-Type": {"application/xml"}}
				msg := fmt.Sprintf(`<Error><Code>AccessDenied</Code><Message>%s</Message></Error>`, esc.String())
				return http.StatusForbidden, h, []byte(msg), nil
			}
		}
		if s3Override != nil {
			return s3Override(ctx, sess, bucket, normP)
		}
		if b.gw == nil || b.getCaller == nil {
			return http.StatusOK, http.Header{"Content-Type": {"text/plain"}}, []byte("origin:" + bucket + normP), nil
		}
		caller, err := b.callerForAccount(ctx, sess.ID, sess.AccountID, ownerAcct)
		if err != nil || caller == nil {
			return http.StatusForbidden, http.Header{"Content-Type": {"text/plain"}}, []byte("cross-account origin read denied"), nil
		}
		reg := "us-east-1"
		if dist != nil && dist.Region != "" {
			reg = dist.Region
		}
		s3Path := "/" + bucket + normP
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, s3Path, bytes.NewReader(nil))
		if strings.HasPrefix(caller.AccessKeyID, "ASIA") && caller.SessionToken != "" {
			req.Header.Set("X-Amz-Security-Token", caller.SessionToken)
		}
		gateway.SignRequestV4(req, nil, caller.AccessKeyID, caller.SecretAccessKey, reg, "s3", time.Now().UTC())
		rec := httptest.NewRecorder()
		b.gw.ServeHTTP(rec, req)
		return rec.Code, rec.Header().Clone(), rec.Body.Bytes(), nil

	case "alb":
		b.mu.RLock()
		albOverride := b.albOriginOverride
		albReqProxy := b.albReqProxy
		proxyFn := b.albProxy
		b.mu.RUnlock()
		if albOverride != nil {
			return albOverride(ctx, sess, origin.Target, r, body, p)
		}
		if b.elbv2Svc == nil {
			return http.StatusServiceUnavailable, http.Header{"Content-Type": {"text/plain"}}, []byte("elbv2 unavailable"), nil
		}
		routerName, targetIP, port, fixedStatus, fixedBody, ok := b.elbv2Svc.RouteHTTP(ctx, sess.ID, origin.Target, p)
		if !ok {
			return http.StatusBadGateway, http.Header{"Content-Type": {"text/plain"}}, []byte("alb origin not found"), nil
		}
		if fixedStatus > 0 {
			return fixedStatus, http.Header{"Content-Type": {"text/plain"}}, []byte(fixedBody), nil
		}
		if albReqProxy != nil && routerName != "" && targetIP != "" {
			return albReqProxy(ctx, routerName, targetIP, port, r, body, p)
		}
		if proxyFn != nil && routerName != "" && targetIP != "" {
			st, ct, rb, err := proxyFn(ctx, routerName, targetIP, port, r.Method, p)
			h := http.Header{}
			if ct != "" {
				h.Set("Content-Type", ct)
			}
			return st, h, rb, err
		}
		return http.StatusOK, http.Header{"Content-Type": {"text/plain"}}, []byte("alb-origin-ok"), nil

	case "http":
		if origin.IsCustomHTTP || strings.HasPrefix(strings.ToLower(origin.Target), "http://") || strings.HasPrefix(strings.ToLower(origin.Target), "https://") {
			targetURL := buildCustomOriginURL(origin, r, p)
			return proxyExternalHTTP(ctx, r, targetURL, body)
		}
		return http.StatusOK, http.Header{"Content-Type": {"text/plain"}}, []byte("origin:" + origin.Target + p), nil

	default:
		return http.StatusOK, http.Header{"Content-Type": {"text/plain"}}, []byte("origin:" + origin.Target + p), nil
	}
}

func buildCustomOriginURL(origin CFOriginDef, r *http.Request, p string) string {
	target := strings.TrimSuffix(origin.Target, "/")
	if strings.HasPrefix(strings.ToLower(target), "http://") || strings.HasPrefix(strings.ToLower(target), "https://") {
		return target + p
	}
	scheme := "https"
	port := origin.HTTPSPort
	switch strings.ToLower(origin.OriginProtocolPolicy) {
	case "http-only":
		scheme = "http"
		port = origin.HTTPPort
	case "match-viewer":
		if r.TLS == nil && !strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			scheme = "http"
			port = origin.HTTPPort
		}
	}
	host := target
	if port > 0 && !((scheme == "http" && port == 80) || (scheme == "https" && port == 443)) {
		host = fmt.Sprintf("%s:%d", target, port)
	}
	return scheme + "://" + host + p
}

func hasTraversalOrBackslash(rawPath string) bool {
	check := func(s string) bool {
		if strings.ContainsRune(s, '\\') {
			return true
		}
		for _, seg := range strings.Split(s, "/") {
			if seg == ".." {
				return true
			}
		}
		return false
	}
	if check(rawPath) {
		return true
	}
	if dec, err := url.PathUnescape(rawPath); err == nil && dec != rawPath {
		if check(dec) {
			return true
		}
	}
	return false
}
