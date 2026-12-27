package wafassoc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"html"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

type EmptyStruct struct{}

type CustomHTTPHeader struct {
	Name  string `json:"Name"`
	Value string `json:"Value"`
}

type CustomResponse struct {
	ResponseCode          int                `json:"ResponseCode"`
	CustomResponseBodyKey string             `json:"CustomResponseBodyKey"`
	ResponseHeaders       []CustomHTTPHeader `json:"ResponseHeaders"`
}

type CustomResponseBody struct {
	ContentType string `json:"ContentType"`
	Content     string `json:"Content"`
}

type BlockAction struct {
	CustomResponse *CustomResponse `json:"CustomResponse"`
}

type AllowAction struct{}
type CountAction struct{}
type NoneAction struct{}

type DefaultAction struct {
	Allow *AllowAction `json:"Allow"`
	Block *BlockAction `json:"Block"`
}

type RuleAction struct {
	Allow *AllowAction `json:"Allow"`
	Block *BlockAction `json:"Block"`
	Count *CountAction `json:"Count"`
}

type OverrideAction struct {
	None  *NoneAction  `json:"None"`
	Count *CountAction `json:"Count"`
}

type SingleHeader struct {
	Name string `json:"Name"`
}

type SingleQueryArgument struct {
	Name string `json:"Name"`
}

type FieldToMatch struct {
	UriPath             *EmptyStruct         `json:"UriPath"`
	QueryString         *EmptyStruct         `json:"QueryString"`
	AllQueryArguments   *EmptyStruct         `json:"AllQueryArguments"`
	SingleHeader        *SingleHeader        `json:"SingleHeader"`
	SingleQueryArgument *SingleQueryArgument `json:"SingleQueryArgument"`
	Body                *EmptyStruct         `json:"Body"`
	JsonBody            *EmptyStruct         `json:"JsonBody"`
	Cookies             *EmptyStruct         `json:"Cookies"`
	Headers             *EmptyStruct         `json:"Headers"`
	Method              *EmptyStruct         `json:"Method"`
}

type TextTransformation struct {
	Priority int    `json:"Priority"`
	Type     string `json:"Type"`
}

type ForwardedIPConfig struct {
	HeaderName       string `json:"HeaderName"`
	Position         string `json:"Position"`         // FIRST | LAST
	FallbackBehavior string `json:"FallbackBehavior"` // MATCH | NO_MATCH
}

type IPSetReferenceStatement struct {
	ARN                    string             `json:"ARN"`
	IPSetForwardedIPConfig *ForwardedIPConfig `json:"IPSetForwardedIPConfig,omitempty"`
}

type RegexPatternSetReferenceStatement struct {
	ARN                 string               `json:"ARN"`
	FieldToMatch        FieldToMatch         `json:"FieldToMatch"`
	TextTransformations []TextTransformation `json:"TextTransformations"`
}

type RuleGroupReferenceStatement struct {
	ARN string `json:"ARN"`
}

type ByteMatchStatement struct {
	SearchString         string               `json:"SearchString"`
	FieldToMatch         FieldToMatch         `json:"FieldToMatch"`
	TextTransformations  []TextTransformation `json:"TextTransformations"`
	PositionalConstraint string               `json:"PositionalConstraint"`
}

type RegexMatchStatement struct {
	RegexString         string               `json:"RegexString"`
	FieldToMatch        FieldToMatch         `json:"FieldToMatch"`
	TextTransformations []TextTransformation `json:"TextTransformations"`
}

type SizeConstraintStatement struct {
	FieldToMatch        FieldToMatch         `json:"FieldToMatch"`
	ComparisonOperator  string               `json:"ComparisonOperator"`
	Size                int64                `json:"Size"`
	TextTransformations []TextTransformation `json:"TextTransformations"`
}

type SqliMatchStatement struct {
	FieldToMatch        FieldToMatch         `json:"FieldToMatch"`
	TextTransformations []TextTransformation `json:"TextTransformations"`
}

type XssMatchStatement struct {
	FieldToMatch        FieldToMatch         `json:"FieldToMatch"`
	TextTransformations []TextTransformation `json:"TextTransformations"`
}

type RateBasedStatement struct {
	Limit               int64              `json:"Limit"`
	EvaluationWindowSec int64              `json:"EvaluationWindowSec"`
	ScopeDownStatement  *Statement         `json:"ScopeDownStatement"`
	ForwardedIPConfig   *ForwardedIPConfig `json:"ForwardedIPConfig,omitempty"`
}

type AndStatement struct {
	Statements []Statement `json:"Statements"`
}

type OrStatement struct {
	Statements []Statement `json:"Statements"`
}

type NotStatement struct {
	Statement Statement `json:"Statement"`
}

type Statement struct {
	IPSetReferenceStatement           *IPSetReferenceStatement           `json:"IPSetReferenceStatement"`
	ByteMatchStatement                *ByteMatchStatement                `json:"ByteMatchStatement"`
	RegexMatchStatement               *RegexMatchStatement               `json:"RegexMatchStatement"`
	SizeConstraintStatement           *SizeConstraintStatement           `json:"SizeConstraintStatement"`
	SqliMatchStatement                *SqliMatchStatement                `json:"SqliMatchStatement"`
	XssMatchStatement                 *XssMatchStatement                 `json:"XssMatchStatement"`
	RateBasedStatement                *RateBasedStatement                `json:"RateBasedStatement"`
	ManagedRuleGroupStatement         *ManagedRuleGroupStatement         `json:"ManagedRuleGroupStatement"`
	GeoMatchStatement                 *GeoMatchStatement                 `json:"GeoMatchStatement"`
	RegexPatternSetReferenceStatement *RegexPatternSetReferenceStatement `json:"RegexPatternSetReferenceStatement"`
	RuleGroupReferenceStatement       *RuleGroupReferenceStatement       `json:"RuleGroupReferenceStatement"`
	AndStatement                      *AndStatement                      `json:"AndStatement"`
	OrStatement                       *OrStatement                       `json:"OrStatement"`
	NotStatement                      *NotStatement                      `json:"NotStatement"`
}

type Rule struct {
	Name           string          `json:"Name"`
	Priority       int             `json:"Priority"`
	Statement      Statement       `json:"Statement"`
	Action         *RuleAction     `json:"Action"`
	OverrideAction *OverrideAction `json:"OverrideAction"`
}

type WebACLData struct {
	ARN                  string                        `json:"ARN"`
	Name                 string                        `json:"Name"`
	ID                   string                        `json:"Id"`
	Scope                string                        `json:"Scope"`
	DefaultAction        DefaultAction                 `json:"DefaultAction"`
	Rules                []Rule                        `json:"Rules"`
	CustomResponseBodies map[string]CustomResponseBody `json:"CustomResponseBodies"`
}

type IPSetData struct {
	ARN              string   `json:"ARN"`
	Name             string   `json:"Name"`
	ID               string   `json:"Id"`
	Scope            string   `json:"Scope"`
	IPAddressVersion string   `json:"IPAddressVersion"`
	Addresses        []string `json:"Addresses"`
}

type WAFDataFetcher func(ctx context.Context, sessionID, accountID, region, webACLARN string) (*WebACLData, map[string]*IPSetData, error)

type cachedACL struct {
	acl       *WebACLData
	ipSets    map[string]*IPSetData
	expiresAt time.Time
}

type cachedRegex struct {
	re  *regexp.Regexp
	err error
}

type rateBucket struct {
	timestamps []time.Time
	expiresAt  time.Time
}

const (
	maxRateWindowKeys       = 10000
	maxRateTimestampsPerKey = 4096
)

func (s *Service) SetWAFDataFetcher(fn WAFDataFetcher) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	s.fetcher = fn
}

func (s *Service) InvalidateWebACL(sessionID, webACLARN string) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if webACLARN == "" {
		prefix := sessionID + "|"
		for k := range s.aclCache {
			if strings.HasPrefix(k, prefix) {
				delete(s.aclCache, k)
			}
		}
		return
	}
	delete(s.aclCache, sessionID+"|"+webACLARN)
}

func (s *Service) InvalidateIPSet(sessionID string) {
	s.InvalidateWebACL(sessionID, "")
}

func (s *Service) ClearSession(sessionID string) {
	prefix := sessionID + "|"
	s.cacheMu.Lock()
	for k := range s.aclCache {
		if strings.HasPrefix(k, prefix) {
			delete(s.aclCache, k)
		}
	}
	s.cacheMu.Unlock()

	s.rateMu.Lock()
	for k := range s.rateWindows {
		if strings.HasPrefix(k, prefix) {
			delete(s.rateWindows, k)
		}
	}
	s.rateMu.Unlock()
}

// ParseWAFARN parses scope ("REGIONAL" or "CLOUDFRONT"), resource type ("webacl", "ipset", etc.),
// name, id, account, and region from a WAFv2 ARN.
func ParseWAFARN(arn string) (account, region, scope, kind, name, id string, ok bool) {
	parts := strings.Split(arn, ":")
	if len(parts) < 6 || parts[0] != "arn" || parts[2] != "wafv2" {
		return "", "", "", "", "", "", false
	}
	region = parts[3]
	account = parts[4]
	res := strings.Join(parts[5:], ":")
	segs := strings.Split(res, "/")
	if len(segs) < 4 {
		return "", "", "", "", "", "", false
	}
	switch strings.ToLower(segs[0]) {
	case "global":
		scope = "CLOUDFRONT"
	case "regional":
		scope = "REGIONAL"
	default:
		return "", "", "", "", "", "", false
	}
	kind = segs[1]
	name = segs[2]
	id = segs[3]
	return account, region, scope, kind, name, id, name != "" && id != ""
}

// ParseWebACLJSON parses a GetWebACL response envelope or raw WebACL object and decodes
// base64-encoded ByteMatchStatement.SearchString values from the WAFv2 wire format.
func ParseWebACLJSON(raw []byte) (*WebACLData, error) {
	var env struct {
		WebACL *WebACLData `json:"WebACL"`
	}
	var acl WebACLData
	if err := json.Unmarshal(raw, &env); err == nil && env.WebACL != nil {
		acl = *env.WebACL
	} else {
		if err := json.Unmarshal(raw, &acl); err != nil {
			return nil, err
		}
	}
	for i := range acl.Rules {
		decodeStatementWire(&acl.Rules[i].Statement)
	}
	return &acl, nil
}

func decodeStatementWire(st *Statement) {
	if st == nil {
		return
	}
	if st.ByteMatchStatement != nil && st.ByteMatchStatement.SearchString != "" {
		if decoded, err := base64.StdEncoding.DecodeString(st.ByteMatchStatement.SearchString); err == nil {
			st.ByteMatchStatement.SearchString = string(decoded)
		}
	}
	if st.RateBasedStatement != nil && st.RateBasedStatement.ScopeDownStatement != nil {
		decodeStatementWire(st.RateBasedStatement.ScopeDownStatement)
	}
	if st.AndStatement != nil {
		for i := range st.AndStatement.Statements {
			decodeStatementWire(&st.AndStatement.Statements[i])
		}
	}
	if st.OrStatement != nil {
		for i := range st.OrStatement.Statements {
			decodeStatementWire(&st.OrStatement.Statements[i])
		}
	}
	if st.NotStatement != nil {
		decodeStatementWire(&st.NotStatement.Statement)
	}
}

// ParseIPSetJSON parses a GetIPSet response envelope or raw IPSet object.
func ParseIPSetJSON(raw []byte) (*IPSetData, error) {
	var env struct {
		IPSet *IPSetData `json:"IPSet"`
	}
	if err := json.Unmarshal(raw, &env); err == nil && env.IPSet != nil {
		return env.IPSet, nil
	}
	var set IPSetData
	if err := json.Unmarshal(raw, &set); err != nil {
		return nil, err
	}
	return &set, nil
}

// CollectReferencedIPSetARNs returns unique IPSet ARNs referenced by a WebACL.
func CollectReferencedIPSetARNs(acl *WebACLData) []string {
	if acl == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	var walk func(st *Statement)
	walk = func(st *Statement) {
		if st == nil {
			return
		}
		if st.IPSetReferenceStatement != nil && st.IPSetReferenceStatement.ARN != "" {
			if !seen[st.IPSetReferenceStatement.ARN] {
				seen[st.IPSetReferenceStatement.ARN] = true
				out = append(out, st.IPSetReferenceStatement.ARN)
			}
		}
		if st.RateBasedStatement != nil && st.RateBasedStatement.ScopeDownStatement != nil {
			walk(st.RateBasedStatement.ScopeDownStatement)
		}
		if st.AndStatement != nil {
			for i := range st.AndStatement.Statements {
				walk(&st.AndStatement.Statements[i])
			}
		}
		if st.OrStatement != nil {
			for i := range st.OrStatement.Statements {
				walk(&st.OrStatement.Statements[i])
			}
		}
		if st.NotStatement != nil {
			walk(&st.NotStatement.Statement)
		}
	}
	for i := range acl.Rules {
		walk(&acl.Rules[i].Statement)
	}
	return out
}

func (s *Service) lookupAssociation(ctx context.Context, sessionID, accountID, resourceARN string) (Association, bool) {
	if s.ec2Store == nil || sessionID == "" || resourceARN == "" {
		return Association{}, false
	}
	acct, reg, ok := parseARNAccountRegion(resourceARN)
	if !ok {
		return Association{}, false
	}
	if acct != "" {
		if accountID != "" && acct != accountID {
			return Association{}, false
		}
		var assoc Association
		if found, _ := s.ec2Store.Get(ctx, sessionID, assocKind, assocID(acct, reg, resourceARN), &assoc); found {
			return assoc, true
		}
		// Global CloudFront ARNs may have been associated in us-east-1.
		if reg == "" {
			if found, _ := s.ec2Store.Get(ctx, sessionID, assocKind, assocID(acct, "us-east-1", resourceARN), &assoc); found {
				return assoc, true
			}
		}
		return Association{}, false
	}
	// Empty-account APIGW stage ARN: scope strictly by accountID when provided.
	if accountID != "" {
		if reg != "" {
			var assoc Association
			if found, _ := s.ec2Store.Get(ctx, sessionID, assocKind, assocID(accountID, reg, resourceARN), &assoc); found && assoc.AccountID == accountID {
				return assoc, true
			}
			return Association{}, false
		}
		all, err := ec2cp.ListTypedByAccount[Association](ctx, s.ec2Store, sessionID, accountID, assocKind)
		if err != nil {
			return Association{}, false
		}
		for _, a := range all {
			if a.AccountID == accountID && a.ResourceARN == resourceARN {
				return a, true
			}
		}
		return Association{}, false
	}
	// Backward-compatible fallback when caller omits accountID: fail closed on cross-account ambiguity.
	all, err := ec2cp.ListTyped[Association](ctx, s.ec2Store, sessionID, assocKind)
	if err != nil {
		return Association{}, false
	}
	var match Association
	matched := false
	for _, a := range all {
		if a.ResourceARN == resourceARN && (reg == "" || a.Region == reg) {
			if matched && a.AccountID != match.AccountID {
				return Association{}, false
			}
			match = a
			matched = true
		}
	}
	return match, matched
}

func (s *Service) getWebACL(ctx context.Context, sessionID, accountID, region, webACLARN string) (*WebACLData, map[string]*IPSetData) {
	key := sessionID + "|" + webACLARN
	now := time.Now()
	s.cacheMu.RLock()
	ent, ok := s.aclCache[key]
	fetcher := s.fetcher
	ttl := s.cacheTTL
	s.cacheMu.RUnlock()
	if ok && now.Before(ent.expiresAt) {
		return ent.acl, ent.ipSets
	}
	if fetcher == nil {
		if ok && ent.acl != nil {
			return ent.acl, ent.ipSets
		}
		return nil, nil
	}
	acl, ipSets, err := fetcher(ctx, sessionID, accountID, region, webACLARN)
	if err != nil || acl == nil {
		if err != nil {
			log.Printf("wafassoc: failed fetching WebACL %s (session=%s account=%s region=%s): %v", webACLARN, sessionID, accountID, region, err)
		} else {
			log.Printf("wafassoc: empty WebACL returned for %s (session=%s account=%s region=%s)", webACLARN, sessionID, accountID, region)
		}
		if ok && ent.acl != nil {
			return ent.acl, ent.ipSets
		}
		return nil, nil
	}
	if ttl <= 0 {
		ttl = 5 * time.Second
	}
	s.cacheMu.Lock()
	s.aclCache[key] = cachedACL{acl: acl, ipSets: ipSets, expiresAt: now.Add(ttl)}
	s.cacheMu.Unlock()
	return acl, ipSets
}

// HasAssociation returns true when a WAFv2 WebACL is associated with resourceARN in sessionID.
func (s *Service) HasAssociation(ctx context.Context, sessionID, resourceARN string) bool {
	return s.HasAssociationForAccount(ctx, sessionID, "", resourceARN)
}

// HasAssociationForAccount returns true when a WAFv2 WebACL is associated with resourceARN
// in sessionID, scoped to accountID when provided.
func (s *Service) HasAssociationForAccount(ctx context.Context, sessionID, accountID, resourceARN string) bool {
	if s == nil {
		return false
	}
	assoc, ok := s.lookupAssociation(ctx, sessionID, accountID, resourceARN)
	return ok && assoc.WebACLARN != ""
}

// EvaluateRequest evaluates any WAFv2 WebACL associated with resourceARN against the HTTP request.
func (s *Service) EvaluateRequest(ctx context.Context, sessionID, resourceARN string, r *http.Request, body []byte) (blocked bool, status int, headers map[string]string, respBody string) {
	return s.EvaluateRequestForAccount(ctx, sessionID, "", resourceARN, r, body)
}

// EvaluateRequestForAccount evaluates any WAFv2 WebACL associated with resourceARN against the
// HTTP request, scoping empty-account ARNs (such as API Gateway stages) to accountID.
func (s *Service) EvaluateRequestForAccount(ctx context.Context, sessionID, accountID, resourceARN string, r *http.Request, body []byte) (blocked bool, status int, headers map[string]string, respBody string) {
	if s == nil || r == nil {
		return false, 0, nil, ""
	}
	assoc, ok := s.lookupAssociation(ctx, sessionID, accountID, resourceARN)
	if !ok || assoc.WebACLARN == "" {
		return false, 0, nil, ""
	}
	acl, ipSets := s.getWebACL(ctx, sessionID, assoc.AccountID, assoc.Region, assoc.WebACLARN)
	if acl == nil {
		log.Printf("wafassoc: failing closed for %s (webACL=%s session=%s account=%s region=%s): WebACL unavailable", resourceARN, assoc.WebACLARN, sessionID, assoc.AccountID, assoc.Region)
		return true, http.StatusServiceUnavailable, map[string]string{"Content-Type": "text/plain"}, "Service Unavailable: WAF evaluation unavailable"
	}
	rules := make([]Rule, len(acl.Rules))
	copy(rules, acl.Rules)
	sort.SliceStable(rules, func(i, j int) bool {
		return rules[i].Priority < rules[j].Priority
	})
	clientIP := extractRemoteIP(r.RemoteAddr)
	rateScope := sessionID + "|" + assoc.AccountID + "|" + assoc.WebACLARN
	for _, rule := range rules {
		matched, err := s.evalStatement(rateScope, rule.Name, &rule.Statement, r, body, clientIP, ipSets)
		if err != nil {
			log.Printf("wafassoc: skipping rule %q on %s due to evaluation error: %v", rule.Name, assoc.WebACLARN, err)
			continue
		}
		if !matched {
			continue
		}
		if rule.Action != nil {
			if rule.Action.Allow != nil {
				s.recordSample(sessionID, assoc.WebACLARN, rule.Name, "ALLOW", clientIP, r)
				s.emitEvalMetric(sessionID, assoc.AccountID, assoc.Region, acl.Name, rule.Name, "ALLOW")
				return false, 0, nil, ""
			}
			if rule.Action.Block != nil {
				s.recordSample(sessionID, assoc.WebACLARN, rule.Name, "BLOCK", clientIP, r)
				s.emitEvalMetric(sessionID, assoc.AccountID, assoc.Region, acl.Name, rule.Name, "BLOCK")
				st, hdrs, rb := buildBlockResponse(rule.Action.Block.CustomResponse, acl.CustomResponseBodies)
				return true, st, hdrs, rb
			}
			s.recordSample(sessionID, assoc.WebACLARN, rule.Name, "COUNT", clientIP, r)
			s.emitEvalMetric(sessionID, assoc.AccountID, assoc.Region, acl.Name, rule.Name, "COUNT")
			// Count action falls through to next rule.
			continue
		}
		if rule.Statement.ManagedRuleGroupStatement != nil || rule.Statement.RuleGroupReferenceStatement != nil {
			if rule.OverrideAction != nil && rule.OverrideAction.Count != nil {
				s.recordSample(sessionID, assoc.WebACLARN, rule.Name, "COUNT", clientIP, r)
				s.emitEvalMetric(sessionID, assoc.AccountID, assoc.Region, acl.Name, rule.Name, "COUNT")
				continue
			}
			s.recordSample(sessionID, assoc.WebACLARN, rule.Name, "BLOCK", clientIP, r)
			s.emitEvalMetric(sessionID, assoc.AccountID, assoc.Region, acl.Name, rule.Name, "BLOCK")
			st, hdrs, rb := buildBlockResponse(nil, acl.CustomResponseBodies)
			return true, st, hdrs, rb
		}
	}
	if acl.DefaultAction.Block != nil {
		s.recordSample(sessionID, assoc.WebACLARN, "Default_Action", "BLOCK", clientIP, r)
		s.emitEvalMetric(sessionID, assoc.AccountID, assoc.Region, acl.Name, "Default_Action", "BLOCK")
		st, hdrs, rb := buildBlockResponse(acl.DefaultAction.Block.CustomResponse, acl.CustomResponseBodies)
		return true, st, hdrs, rb
	}
	s.recordSample(sessionID, assoc.WebACLARN, "Default_Action", "ALLOW", clientIP, r)
	s.emitEvalMetric(sessionID, assoc.AccountID, assoc.Region, acl.Name, "Default_Action", "ALLOW")
	return false, 0, nil, ""
}

func (s *Service) emitEvalMetric(sid, acct, reg, webACLName, ruleName, action string) {
	s.cacheMu.RLock()
	fn := s.onEvaluate
	s.cacheMu.RUnlock()
	if fn != nil {
		fn(sid, acct, reg, webACLName, ruleName, action)
	}
}

func resolveClientIP(r *http.Request, fallback string, cfg *ForwardedIPConfig) string {
	if cfg == nil || strings.TrimSpace(cfg.HeaderName) == "" || r == nil {
		return fallback
	}
	raw := strings.TrimSpace(r.Header.Get(cfg.HeaderName))
	if raw == "" {
		return fallback
	}
	parts := strings.Split(raw, ",")
	if strings.EqualFold(cfg.Position, "LAST") {
		return strings.TrimSpace(parts[len(parts)-1])
	}
	return strings.TrimSpace(parts[0])
}

func isForbiddenWAFResponseHeader(k string) bool {
	lk := strings.ToLower(strings.TrimSpace(k))
	if lk == "" || strings.HasPrefix(lk, "proxy-") {
		return true
	}
	switch lk {
	case "content-length", "transfer-encoding", "host", "connection",
		"keep-alive", "te", "trailer", "upgrade":
		return true
	}
	return false
}

func isCleanHeaderPair(k, v string) bool {
	return !strings.ContainsAny(k, "\r\n\x00") && !strings.ContainsAny(v, "\r\n\x00")
}

func buildBlockResponse(cr *CustomResponse, bodies map[string]CustomResponseBody) (int, map[string]string, string) {
	hdrs := map[string]string{"Content-Type": "text/plain"}
	if cr == nil {
		return http.StatusForbidden, hdrs, "Forbidden: blocked by AWS WAF"
	}
	status := cr.ResponseCode
	if status < 200 || status > 599 {
		status = http.StatusForbidden
	}
	for _, h := range cr.ResponseHeaders {
		name := strings.TrimSpace(h.Name)
		if name == "" || !isCleanHeaderPair(name, h.Value) || isForbiddenWAFResponseHeader(name) {
			continue
		}
		hdrs[http.CanonicalHeaderKey(name)] = h.Value
	}
	body := "Forbidden: blocked by AWS WAF"
	if cr.CustomResponseBodyKey != "" && bodies != nil {
		if cb, ok := bodies[cr.CustomResponseBodyKey]; ok {
			body = cb.Content
			if cb.ContentType != "" && isCleanHeaderPair("Content-Type", cb.ContentType) {
				hdrs["Content-Type"] = cb.ContentType
			}
		}
	}
	return status, hdrs, body
}

func extractRemoteIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(remoteAddr))
	if err == nil {
		return host
	}
	return strings.TrimSpace(remoteAddr)
}

func (s *Service) evalStatement(rateScope, ruleName string, st *Statement, r *http.Request, body []byte, clientIP string, ipSets map[string]*IPSetData) (bool, error) {
	if st == nil {
		return false, nil
	}
	switch {
	case st.IPSetReferenceStatement != nil:
		ip := resolveClientIP(r, clientIP, st.IPSetReferenceStatement.IPSetForwardedIPConfig)
		return evalIPSet(st.IPSetReferenceStatement.ARN, ip, ipSets), nil
	case st.RegexPatternSetReferenceStatement != nil:
		return s.evalRegexPatternSet(rateScope, st.RegexPatternSetReferenceStatement, r, body)
	case st.RuleGroupReferenceStatement != nil:
		return s.evalRuleGroupRef(rateScope, st.RuleGroupReferenceStatement, r, body, clientIP, ipSets)
	case st.ByteMatchStatement != nil:
		return s.evalByteMatch(st.ByteMatchStatement, r, body)
	case st.RegexMatchStatement != nil:
		return s.evalRegexMatch(st.RegexMatchStatement, r, body)
	case st.SizeConstraintStatement != nil:
		return evalSizeConstraint(st.SizeConstraintStatement, r, body), nil
	case st.SqliMatchStatement != nil:
		return evalSqliMatch(st.SqliMatchStatement, r, body), nil
	case st.XssMatchStatement != nil:
		return evalXssMatch(st.XssMatchStatement, r, body), nil
	case st.ManagedRuleGroupStatement != nil:
		return evalManagedRuleGroup(st.ManagedRuleGroupStatement, r, body, clientIP), nil
	case st.GeoMatchStatement != nil:
		return evalGeoMatch(st.GeoMatchStatement, r), nil
	case st.RateBasedStatement != nil:
		rb := st.RateBasedStatement
		if rb.ScopeDownStatement != nil {
			matched, err := s.evalStatement(rateScope, ruleName, rb.ScopeDownStatement, r, body, clientIP, ipSets)
			if err != nil || !matched {
				return false, err
			}
		}
		ip := resolveClientIP(r, clientIP, rb.ForwardedIPConfig)
		return s.evalRateLimit(rateScope, ruleName, ip, rb.Limit, rb.EvaluationWindowSec), nil
	case st.AndStatement != nil:
		if len(st.AndStatement.Statements) == 0 {
			return false, nil
		}
		for i := range st.AndStatement.Statements {
			matched, err := s.evalStatement(rateScope, ruleName, &st.AndStatement.Statements[i], r, body, clientIP, ipSets)
			if err != nil {
				return false, err
			}
			if !matched {
				return false, nil
			}
		}
		return true, nil
	case st.OrStatement != nil:
		var firstErr error
		for i := range st.OrStatement.Statements {
			matched, err := s.evalStatement(rateScope, ruleName, &st.OrStatement.Statements[i], r, body, clientIP, ipSets)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			if matched {
				return true, nil
			}
		}
		return false, firstErr
	case st.NotStatement != nil:
		matched, err := s.evalStatement(rateScope, ruleName, &st.NotStatement.Statement, r, body, clientIP, ipSets)
		if err != nil {
			return false, err
		}
		return !matched, nil
	default:
		return false, nil
	}
}

func evalIPSet(ipSetARN, clientIP string, ipSets map[string]*IPSetData) bool {
	if ipSetARN == "" || clientIP == "" || ipSets == nil {
		return false
	}
	set := ipSets[ipSetARN]
	if set == nil {
		return false
	}
	addr, err := netip.ParseAddr(clientIP)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, cidr := range set.Addresses {
		pfx, err := netip.ParsePrefix(strings.TrimSpace(cidr))
		if err != nil {
			continue
		}
		if pfx.Contains(addr) {
			return true
		}
	}
	return false
}

func extractField(ftm FieldToMatch, r *http.Request, body []byte) string {
	switch {
	case ftm.UriPath != nil:
		if raw := r.URL.EscapedPath(); raw != "" {
			return raw
		}
		return r.URL.Path
	case ftm.QueryString != nil:
		return r.URL.RawQuery
	case ftm.AllQueryArguments != nil:
		return r.URL.RawQuery
	case ftm.SingleHeader != nil:
		return r.Header.Get(ftm.SingleHeader.Name)
	case ftm.SingleQueryArgument != nil:
		vals, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			return ""
		}
		for k, vs := range vals {
			if strings.EqualFold(k, ftm.SingleQueryArgument.Name) && len(vs) > 0 {
				return vs[0]
			}
		}
		return ""
	case ftm.Body != nil:
		return string(body)
	case ftm.JsonBody != nil:
		return string(body)
	case ftm.Cookies != nil:
		return r.Header.Get("Cookie")
	case ftm.Headers != nil:
		var b strings.Builder
		for k, vs := range r.Header {
			for _, v := range vs {
				b.WriteString(strings.ToLower(k))
				b.WriteString(": ")
				b.WriteString(v)
				b.WriteByte('\n')
			}
		}
		return b.String()
	case ftm.Method != nil:
		return r.Method
	default:
		return ""
	}
}

func (s *Service) evalRegexPatternSet(rateScope string, stmt *RegexPatternSetReferenceStatement, r *http.Request, body []byte) (bool, error) {
	if s.ec2Store == nil || stmt == nil || stmt.ARN == "" {
		return false, nil
	}
	sid, _, _ := strings.Cut(rateScope, "|")
	var set RegexPatternSet
	if ok, _ := s.ec2Store.Get(context.Background(), sid, regexSetKind, stmt.ARN, &set); !ok {
		return false, nil
	}
	val := applyTextTransforms(extractField(stmt.FieldToMatch, r, body), stmt.TextTransformations)
	for _, pat := range set.RegularExpressionList {
		if pat.RegexString == "" {
			continue
		}
		re, err := s.compileRegex(pat.RegexString)
		if err != nil {
			continue
		}
		if re.MatchString(val) {
			return true, nil
		}
	}
	return false, nil
}

func (s *Service) evalRuleGroupRef(rateScope string, stmt *RuleGroupReferenceStatement, r *http.Request, body []byte, clientIP string, ipSets map[string]*IPSetData) (bool, error) {
	if s.ec2Store == nil || stmt == nil || stmt.ARN == "" {
		return false, nil
	}
	sid, _, _ := strings.Cut(rateScope, "|")
	var rg RuleGroupRecord
	if ok, _ := s.ec2Store.Get(context.Background(), sid, ruleGroupKind, stmt.ARN, &rg); !ok {
		return false, nil
	}
	for i := range rg.Rules {
		matched, err := s.evalStatement(rateScope, rg.Rules[i].Name, &rg.Rules[i].Statement, r, body, clientIP, ipSets)
		if err != nil {
			continue
		}
		if matched {
			return true, nil
		}
	}
	return false, nil
}

func applyTextTransforms(val string, transforms []TextTransformation) string {
	if len(transforms) == 0 {
		return val
	}
	sorted := make([]TextTransformation, len(transforms))
	copy(sorted, transforms)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].Priority < sorted[j].Priority
	})
	for _, tr := range sorted {
		switch strings.ToUpper(strings.TrimSpace(tr.Type)) {
		case "LOWERCASE":
			val = strings.ToLower(val)
		case "URL_DECODE", "URL_DECODE_UNI":
			if dec, err := url.QueryUnescape(val); err == nil {
				val = dec
			}
		case "HTML_ENTITY_DECODE":
			val = html.UnescapeString(val)
		case "BASE64_DECODE":
			if dec, err := base64.StdEncoding.DecodeString(strings.TrimSpace(val)); err == nil {
				val = string(dec)
			}
		case "COMPRESS_WHITE_SPACE":
			val = strings.Join(strings.Fields(val), " ")
		case "CMD_LINE":
			val = strings.ToLower(strings.Join(strings.Fields(val), " "))
		}
	}
	return val
}

func (s *Service) evalByteMatch(bm *ByteMatchStatement, r *http.Request, body []byte) (bool, error) {
	val := applyTextTransforms(extractField(bm.FieldToMatch, r, body), bm.TextTransformations)
	needle := bm.SearchString
	switch strings.ToUpper(strings.TrimSpace(bm.PositionalConstraint)) {
	case "EXACTLY":
		return val == needle, nil
	case "STARTS_WITH":
		return strings.HasPrefix(val, needle), nil
	case "ENDS_WITH":
		return strings.HasSuffix(val, needle), nil
	case "CONTAINS":
		return strings.Contains(val, needle), nil
	case "CONTAINS_WORD":
		if needle == "" {
			return false, nil
		}
		pat := `(?:\A|[^a-zA-Z0-9_])` + regexp.QuoteMeta(needle) + `(?:\z|[^a-zA-Z0-9_])`
		re, err := s.compileRegex(pat)
		if err != nil {
			return false, err
		}
		return re.MatchString(val), nil
	default:
		return false, nil
	}
}

func (s *Service) compileRegex(pattern string) (*regexp.Regexp, error) {
	s.regexMu.RLock()
	ent, ok := s.regexCache[pattern]
	s.regexMu.RUnlock()
	if ok {
		return ent.re, ent.err
	}
	compiled, err := regexp.Compile(pattern)
	s.regexMu.Lock()
	if len(s.regexCache) >= 512 {
		s.regexCache = make(map[string]cachedRegex)
	}
	s.regexCache[pattern] = cachedRegex{re: compiled, err: err}
	s.regexMu.Unlock()
	return compiled, err
}

func (s *Service) evalRegexMatch(rm *RegexMatchStatement, r *http.Request, body []byte) (bool, error) {
	re, err := s.compileRegex(rm.RegexString)
	if err != nil {
		return false, err
	}
	val := applyTextTransforms(extractField(rm.FieldToMatch, r, body), rm.TextTransformations)
	return re.MatchString(val), nil
}

func evalSizeConstraint(sc *SizeConstraintStatement, r *http.Request, body []byte) bool {
	val := applyTextTransforms(extractField(sc.FieldToMatch, r, body), sc.TextTransformations)
	n := int64(len(val))
	switch strings.ToUpper(strings.TrimSpace(sc.ComparisonOperator)) {
	case "EQ":
		return n == sc.Size
	case "NE":
		return n != sc.Size
	case "LE":
		return n <= sc.Size
	case "LT":
		return n < sc.Size
	case "GE":
		return n >= sc.Size
	case "GT":
		return n > sc.Size
	default:
		return false
	}
}

var (
	sqliPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bunion\s+(all\s+)?select\b`),
		regexp.MustCompile(`(?i)\bselect\b.+\bfrom\b`),
		regexp.MustCompile(`(?i)('\s*or\s+'?1'?\s*=\s*'?1|\bor\s+1\s*=\s*1\b|\band\s+1\s*=\s*1\b)`),
		regexp.MustCompile(`(?i);\s*(drop|delete|insert|update|alter|exec|truncate)\b`),
		regexp.MustCompile(`(?i)(--\s*$|/\*.*\*/)`),
		regexp.MustCompile(`(?i)\b(sleep\s*\(|benchmark\s*\(|waitfor\s+delay|information_schema)\b`),
	}
	xssPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)<\s*script\b`),
		regexp.MustCompile(`(?i)javascript\s*:`),
		regexp.MustCompile(`(?i)\bon(error|load|click|mouseover|focus|blur|submit|change|input)\s*=`),
		regexp.MustCompile(`(?i)<\s*(iframe|object|embed|svg)\b`),
		regexp.MustCompile(`(?i)\bdocument\s*\.\s*(cookie|write|location)\b`),
		regexp.MustCompile(`(?i)\b(eval|alert)\s*\(`),
	}
)

func evalSqliMatch(sq *SqliMatchStatement, r *http.Request, body []byte) bool {
	val := applyTextTransforms(extractField(sq.FieldToMatch, r, body), sq.TextTransformations)
	if val == "" {
		return false
	}
	for _, re := range sqliPatterns {
		if re.MatchString(val) {
			return true
		}
	}
	return false
}

func evalXssMatch(xs *XssMatchStatement, r *http.Request, body []byte) bool {
	val := applyTextTransforms(extractField(xs.FieldToMatch, r, body), xs.TextTransformations)
	if val == "" {
		return false
	}
	for _, re := range xssPatterns {
		if re.MatchString(val) {
			return true
		}
	}
	return false
}

func (s *Service) evalRateLimit(rateScope, ruleName, clientIP string, limit, windowSec int64) bool {
	if limit <= 0 {
		return false
	}
	if windowSec <= 0 {
		windowSec = 300
	}
	now := time.Now()
	window := time.Duration(windowSec) * time.Second
	cutoff := now.Add(-window)
	key := rateScope + "|" + ruleName + "|" + clientIP

	s.rateMu.Lock()
	defer s.rateMu.Unlock()
	if len(s.rateWindows) >= maxRateWindowKeys || now.Sub(s.rateLastSweep) >= time.Minute {
		for k, b := range s.rateWindows {
			if !b.expiresAt.After(now) {
				delete(s.rateWindows, k)
			}
		}
		s.rateLastSweep = now
	}
	prev, exists := s.rateWindows[key]
	if !exists && len(s.rateWindows) >= maxRateWindowKeys {
		// Evict the soonest-to-expire key to keep rateWindows strictly bounded.
		var evictKey string
		var evictTime time.Time
		for k, b := range s.rateWindows {
			if evictKey == "" || b.expiresAt.Before(evictTime) {
				evictKey = k
				evictTime = b.expiresAt
			}
		}
		if evictKey != "" {
			delete(s.rateWindows, evictKey)
		}
	}
	kept := prev.timestamps[:0]
	for _, ts := range prev.timestamps {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	kept = append(kept, now)
	if len(kept) > maxRateTimestampsPerKey {
		kept = append([]time.Time(nil), kept[len(kept)-maxRateTimestampsPerKey:]...)
	}
	s.rateWindows[key] = rateBucket{
		timestamps: kept,
		expiresAt:  now.Add(window),
	}
	return int64(len(kept)) > limit
}
