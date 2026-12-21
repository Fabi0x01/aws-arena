package elbv2

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

func validHealthCheckPath(p string) bool {
	if !strings.HasPrefix(p, "/") {
		return false
	}
	if strings.ContainsAny(p, "@ \t\r\n\\") {
		return false
	}
	return true
}

func matchHTTPCode(matcher string, status int) bool {
	m := strings.TrimSpace(matcher)
	if m == "" {
		return status >= 200 && status < 400
	}
	for _, part := range strings.Split(m, ",") {
		tok := strings.TrimSpace(part)
		if tok == "" {
			continue
		}
		if loStr, hiStr, ok := strings.Cut(tok, "-"); ok {
			lo, err1 := strconv.Atoi(strings.TrimSpace(loStr))
			hi, err2 := strconv.Atoi(strings.TrimSpace(hiStr))
			if err1 == nil && err2 == nil && status >= lo && status <= hi {
				return true
			}
			continue
		}
		if code, err := strconv.Atoi(tok); err == nil && status == code {
			return true
		}
	}
	return false
}

func (s *Service) hcKey(sid, tgARN, targetID string, port int) string {
	return sid + "|" + tgARN + "|" + targetID + ":" + strconv.Itoa(port)
}

func (s *Service) deleteTargetHealthState(sid, tgARN, targetID string, port int) {
	s.hcMu.Lock()
	delete(s.hcState, s.hcKey(sid, tgARN, targetID, port))
	s.hcMu.Unlock()
}

func (s *Service) clearTGHealthState(sid, tgARN string) {
	prefix := sid + "|" + tgARN + "|"
	s.hcMu.Lock()
	for k := range s.hcState {
		if strings.HasPrefix(k, prefix) {
			delete(s.hcState, k)
		}
	}
	s.hcMu.Unlock()
}

// recordProbeResult applies consecutive HealthyThresholdCount / UnhealthyThresholdCount tracking.
func (s *Service) recordProbeResult(sid string, tg TargetGroup, targetID string, port int, probeOK bool, failReason, failDesc string) TargetHealthDesc {
	healthyThresh := tg.HealthyThresholdCount
	if healthyThresh <= 0 {
		healthyThresh = 1
	}
	unhealthyThresh := tg.UnhealthyThresholdCount
	if unhealthyThresh <= 0 {
		unhealthyThresh = 1
	}
	key := s.hcKey(sid, tg.ARN, targetID, port)
	s.hcMu.Lock()
	st := s.hcState[key]
	if st == nil {
		st = &targetHCState{}
		s.hcState[key] = st
	}
	if probeOK {
		st.consecOK++
		st.consecFail = 0
		if st.consecOK >= healthyThresh {
			st.healthy = true
			st.initialized = true
		}
	} else {
		st.consecFail++
		st.consecOK = 0
		if st.consecFail >= unhealthyThresh {
			st.healthy = false
			st.initialized = true
		}
	}
	healthy := st.healthy
	initialized := st.initialized
	consecOK := st.consecOK

	var desc TargetHealthDesc
	if healthy {
		desc = TargetHealthDesc{
			TargetID: targetID, Port: port, State: "healthy",
			Reason: "", Description: "Target is healthy",
		}
	} else if !initialized && probeOK {
		desc = TargetHealthDesc{
			TargetID: targetID, Port: port, State: "initial",
			Reason:      "Elb.RegistrationInProgress",
			Description: fmt.Sprintf("Health check pending (%d/%d consecutive successes)", consecOK, healthyThresh),
		}
	} else {
		if failReason == "" {
			failReason = "Target.FailedHealthChecks"
		}
		if failDesc == "" {
			failDesc = "Target failed health checks"
		}
		desc = TargetHealthDesc{
			TargetID: targetID, Port: port, State: "unhealthy",
			Reason: failReason, Description: failDesc,
		}
	}
	st.lastChecked = time.Now()
	st.desc = desc
	s.hcMu.Unlock()
	return desc
}

func (s *Service) probeTarget(ctx context.Context, sid string, tg TargetGroup, targetIP string, hcPort int) (ok bool, reason, desc string, probed bool) {
	timeout := time.Duration(tg.HealthCheckTimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	dialFactory := s.getTunnelDialer()
	mgmtIP, token := s.resolveRouterTunnel(sid, tg.VpcID)
	proto := strings.ToUpper(strings.TrimSpace(tg.Protocol))
	isTCP := proto == "TCP" || proto == "TLS" || proto == "TCP_UDP"

	if dialFactory != nil && mgmtIP != "" {
		dial := dialFactory(mgmtIP, token)
		pctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		addr := net.JoinHostPort(targetIP, strconv.Itoa(hcPort))
		if isTCP {
			conn, err := dial(pctx, "tcp", addr)
			if err != nil {
				return false, "Target.Timeout", "TCP health check failed: " + err.Error(), true
			}
			_ = conn.Close()
			return true, "", "", true
		}
		hp := tg.HealthCheckPath
		if hp == "" || !validHealthCheckPath(hp) {
			hp = "/"
		}
		tr := &http.Transport{
			DialContext:       dial,
			DisableKeepAlives: true,
		}
		client := &http.Client{Transport: tr, Timeout: timeout}
		req, err := http.NewRequestWithContext(pctx, http.MethodGet, "http://"+addr+hp, nil)
		if err != nil {
			return false, "Target.FailedHealthChecks", err.Error(), true
		}
		resp, err := client.Do(req)
		if err != nil {
			return false, "Target.Timeout", "Health check probe failed: " + err.Error(), true
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		if !matchHTTPCode(tg.MatcherHTTPCode, resp.StatusCode) {
			return false, "Target.FailedHealthChecks", fmt.Sprintf("Health check returned HTTP %d", resp.StatusCode), true
		}
		return true, "", "", true
	}

	// Legacy docker.Exec fallback only when tunnelDialer == nil.
	if dialFactory == nil && s.rec != nil && s.docker != nil {
		if router := s.rec.RouterForVPCSession(sid, tg.VpcID); router != "" {
			hp := tg.HealthCheckPath
			if hp == "" || !validHealthCheckPath(hp) {
				hp = "/"
			}
			probeURL := fmt.Sprintf("http://%s:%d%s", targetIP, hcPort, hp)
			secs := strconv.Itoa(max(1, int(timeout.Seconds())))
			stdout, _, code, execErr := s.docker.Exec(ctx, router, []string{
				"curl", "-sS", "-m", secs, "-o", "/dev/null", "-w", "%{http_code}", probeURL,
			})
			status, _ := strconv.Atoi(strings.TrimSpace(stdout))
			if execErr != nil || code != 0 || !matchHTTPCode(tg.MatcherHTTPCode, status) {
				return false, "Target.FailedHealthChecks", fmt.Sprintf("Health check returned HTTP %d", status), true
			}
			return true, "", "", true
		}
	}
	return true, "", "", false
}

func (s *Service) EvaluateTargetHealth(ctx context.Context, sid string, tg TargetGroup) []TargetHealthDesc {
	out := make([]TargetHealthDesc, 0, len(tg.Targets))
	if tg.TargetType == "lambda" {
		for _, t := range tg.Targets {
			out = append(out, TargetHealthDesc{
				TargetID: t.ID, Port: 0, State: "healthy",
				Reason: "", Description: "Lambda target is registered",
			})
		}
		return out
	}

	sgs, _ := ec2cp.ListTypedByAccount[ec2cp.SecurityGroup](ctx, s.ec2Store, sid, tg.AccountID, "sg")
	sgByID := make(map[string]ec2cp.SecurityGroup, len(sgs))
	for _, g := range sgs {
		sgByID[g.ID] = g
	}
	lbs, _ := ListByAccount[LoadBalancer](ctx, s.store, sid, tg.AccountID, "lb")
	listeners, _ := ListByAccount[Listener](ctx, s.store, sid, tg.AccountID, "listener")
	rules, _ := ListByAccount[Rule](ctx, s.store, sid, tg.AccountID, "rule")
	lbTargetsTG := map[string]bool{}
	listenerToLB := map[string]string{}
	for _, ls := range listeners {
		listenerToLB[ls.ARN] = ls.LoadBalancerARN
		for _, a := range ls.DefaultActions {
			if actionTargetsTG(a, tg.ARN) {
				lbTargetsTG[ls.LoadBalancerARN] = true
			}
		}
	}
	for _, rl := range rules {
		for _, a := range rl.Actions {
			if actionTargetsTG(a, tg.ARN) {
				if lbARN, ok := listenerToLB[rl.ListenerARN]; ok {
					lbTargetsTG[lbARN] = true
				}
			}
		}
	}
	var lbSGs []string
	for _, lb := range lbs {
		if lb.VpcID == tg.VpcID && (lbTargetsTG[lb.ARN] || len(lbTargetsTG) == 0) {
			lbSGs = append(lbSGs, lb.SecurityGroupIDs...)
		}
	}

	for _, t := range tg.Targets {
		port := t.Port
		if port <= 0 {
			port = tg.Port
		}
		hcPort := tg.HealthCheckPort
		if hcPort <= 0 {
			hcPort = port
		}
		isIPTarget := tg.TargetType == "ip"
		if !isIPTarget {
			if addr, err := netip.ParseAddr(t.ID); err == nil && addr.Is4() {
				isIPTarget = true
			}
		}
		if isIPTarget {
			addr, err := netip.ParseAddr(t.ID)
			if err != nil || !addr.Is4() {
				out = append(out, TargetHealthDesc{
					TargetID: t.ID, Port: port, State: "unhealthy",
					Reason: "Target.InvalidState", Description: "Invalid IPv4 target address",
				})
				continue
			}
			if resolver := s.getIPTargetResolver(); resolver != nil {
				running, sgIDs, managed := resolver(ctx, sid, tg.AccountID, tg.VpcID, addr.String())
				if managed {
					if !running {
						s.deleteTargetHealthState(sid, tg.ARN, t.ID, port)
						out = append(out, TargetHealthDesc{
							TargetID: t.ID, Port: port, State: "unhealthy",
							Reason: "Target.InvalidState", Description: "Target task is not running",
						})
						continue
					}
					if !sgAllowsPort(sgIDs, sgByID, lbSGs, hcPort) {
						s.deleteTargetHealthState(sid, tg.ARN, t.ID, port)
						out = append(out, TargetHealthDesc{
							TargetID: t.ID, Port: port, State: "unhealthy",
							Reason: "Target.Timeout", Description: fmt.Sprintf("Security group blocks TCP/%d health check", hcPort),
						})
						continue
					}
				}
			}
			ok, reason, desc, probed := s.probeTarget(ctx, sid, tg, addr.String(), hcPort)
			if probed {
				out = append(out, s.recordProbeResult(sid, tg, t.ID, port, ok, reason, desc))
				continue
			}
			out = append(out, TargetHealthDesc{
				TargetID: t.ID, Port: port, State: "healthy",
				Reason: "", Description: "Target is healthy",
			})
			continue
		}
		var inst ec2cp.Instance
		ok, _ := s.ec2Store.Get(ctx, sid, "instance", t.ID, &inst)
		if !ok || !ownsAccount(inst.AccountID, tg.AccountID) || inst.State != "running" {
			s.deleteTargetHealthState(sid, tg.ARN, t.ID, port)
			out = append(out, TargetHealthDesc{
				TargetID: t.ID, Port: port, State: "unhealthy",
				Reason: "Target.InvalidState", Description: "Target instance is not running",
			})
			continue
		}
		if !sgAllowsPort(inst.SecurityGroupIDs, sgByID, lbSGs, hcPort) {
			s.deleteTargetHealthState(sid, tg.ARN, t.ID, port)
			out = append(out, TargetHealthDesc{
				TargetID: t.ID, Port: port, State: "unhealthy",
				Reason: "Target.Timeout", Description: fmt.Sprintf("Security group blocks TCP/%d health check", hcPort),
			})
			continue
		}
		if inst.PrivateIP != "" {
			if addr, err := netip.ParseAddr(inst.PrivateIP); err == nil && addr.Is4() {
				tgForInst := tg
				tgForInst.VpcID = inst.VpcID
				okProbe, reason, desc, probed := s.probeTarget(ctx, sid, tgForInst, addr.String(), hcPort)
				if probed {
					out = append(out, s.recordProbeResult(sid, tg, t.ID, port, okProbe, reason, desc))
					continue
				}
			}
		}
		out = append(out, TargetHealthDesc{
			TargetID: t.ID, Port: port, State: "healthy",
			Reason: "", Description: "Target is healthy",
		})
	}
	return out
}

func actionTargetsTG(a ListenerAction, tgARN string) bool {
	if a.TargetGroupARN == tgARN {
		return true
	}
	if a.ForwardConfig != nil {
		for _, t := range a.ForwardConfig.TargetGroups {
			if t.TargetGroupARN == tgARN {
				return true
			}
		}
	}
	return false
}

func sgAllowsPort(instSGIDs []string, sgByID map[string]ec2cp.SecurityGroup, lbSGs []string, port int) bool {
	for _, sgID := range instSGIDs {
		g, ok := sgByID[sgID]
		if !ok {
			continue
		}
		for _, r := range g.Ingress {
			proto := strings.ToLower(r.Protocol)
			if proto != "tcp" && proto != "6" && proto != "-1" && proto != "all" {
				continue
			}
			portMatch := proto == "-1" || proto == "all" || (r.FromPort == 0 && r.ToPort == 0) || (r.FromPort <= port && r.ToPort >= port)
			if !portMatch {
				continue
			}
			if r.CidrIP != "" || (r.SourceSecurityGroupID != "" && slices.Contains(lbSGs, r.SourceSecurityGroupID)) {
				return true
			}
		}
	}
	return false
}

func wildcardMatch(pattern, s string) bool {
	p := strings.ToLower(pattern)
	t := strings.ToLower(s)
	if p == "*" {
		return true
	}
	parts := strings.Split(p, "*")
	if len(parts) == 1 {
		return p == t
	}
	if !strings.HasPrefix(t, parts[0]) {
		return false
	}
	t = t[len(parts[0]):]
	for i := 1; i < len(parts)-1; i++ {
		idx := strings.Index(t, parts[i])
		if idx < 0 {
			return false
		}
		t = t[idx+len(parts[i]):]
	}
	return strings.HasSuffix(t, parts[len(parts)-1])
}

func stickyToken(tgARN, targetID string, port int) string {
	sum := sha256.Sum256([]byte(tgARN + "|" + targetID + ":" + strconv.Itoa(port)))
	return hex.EncodeToString(sum[:8])
}

func findCookie(cookies []*http.Cookie, name string) string {
	for _, c := range cookies {
		if c != nil && c.Name == name {
			return c.Value
		}
	}
	return ""
}

func validateRedirectConfig(rc *RedirectConfig) error {
	if rc == nil {
		return fmt.Errorf("redirect config missing")
	}
	for _, field := range []struct {
		name, val string
	}{
		{"Protocol", rc.Protocol},
		{"Host", rc.Host},
		{"Port", rc.Port},
		{"Path", rc.Path},
		{"Query", rc.Query},
		{"StatusCode", rc.StatusCode},
	} {
		if strings.ContainsAny(field.val, "\r\n") {
			return fmt.Errorf("RedirectConfig.%s must not contain CR/LF", field.name)
		}
	}
	if rc.Protocol != "" && rc.Protocol != "#{protocol}" {
		if !strings.EqualFold(rc.Protocol, "http") && !strings.EqualFold(rc.Protocol, "https") {
			return fmt.Errorf("RedirectConfig.Protocol must be HTTP or HTTPS")
		}
	}
	if rc.StatusCode != "" && !strings.EqualFold(rc.StatusCode, "HTTP_301") && !strings.EqualFold(rc.StatusCode, "HTTP_302") {
		return fmt.Errorf("RedirectConfig.StatusCode must be HTTP_301 or HTTP_302")
	}
	return nil
}

func buildRedirectLocation(rc *RedirectConfig, req RouteReq, cleanHost string) (int, string, error) {
	if err := validateRedirectConfig(rc); err != nil {
		return 0, "", err
	}
	status := http.StatusMovedPermanently
	if strings.EqualFold(rc.StatusCode, "HTTP_302") {
		status = http.StatusFound
	}
	inProto := strings.ToLower(req.Protocol)
	if inProto == "" {
		inProto = "http"
	}
	inPort := ""
	if req.Port > 0 {
		inPort = strconv.Itoa(req.Port)
	}
	inPath := req.Path
	if inPath == "" {
		inPath = "/"
	}
	inQuery := ""
	if req.Query != nil {
		inQuery = req.Query.Encode()
	}

	repl := func(v, def string) string {
		if v == "" {
			return def
		}
		switch v {
		case "#{protocol}":
			return inProto
		case "#{host}":
			return cleanHost
		case "#{port}":
			return inPort
		case "#{path}":
			return inPath
		case "#{query}":
			return inQuery
		default:
			return v
		}
	}
	proto := strings.ToLower(repl(rc.Protocol, inProto))
	if proto != "http" && proto != "https" {
		return 0, "", fmt.Errorf("invalid redirect scheme %q", proto)
	}
	host := repl(rc.Host, cleanHost)
	port := repl(rc.Port, "")
	path := repl(rc.Path, inPath)
	if path != "" && !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	query := repl(rc.Query, "")

	loc := proto + "://" + host
	if port != "" {
		loc += ":" + port
	}
	loc += path
	if query != "" {
		loc += "?" + query
	}
	if strings.ContainsAny(loc, "\r\n") {
		return 0, "", fmt.Errorf("redirect location contains CR/LF")
	}
	return status, loc, nil
}

// cachedTargetHealth returns cached target health snapshots for RouteRequest so
// routed client traffic does not run a live probe or advance threshold counters
// on every request. When no fresh live probe is cached, it delegates to EvaluateTargetHealth.
func (s *Service) cachedTargetHealth(ctx context.Context, sid string, tg TargetGroup) []TargetHealthDesc {
	if tg.TargetType == "lambda" {
		return s.EvaluateTargetHealth(ctx, sid, tg)
	}
	dialFactory := s.getTunnelDialer()
	mgmtIP, _ := s.resolveRouterTunnel(sid, tg.VpcID)
	hasLiveProbe := (dialFactory != nil && mgmtIP != "") || (dialFactory == nil && s.rec != nil && s.docker != nil && s.rec.RouterForVPCSession(sid, tg.VpcID) != "")
	if !hasLiveProbe {
		return s.EvaluateTargetHealth(ctx, sid, tg)
	}
	ttl := time.Duration(tg.HealthCheckIntervalSeconds) * time.Second
	if ttl <= 0 {
		ttl = 5 * time.Second
	}
	now := time.Now()
	out := make([]TargetHealthDesc, 0, len(tg.Targets))
	s.hcMu.Lock()
	for _, t := range tg.Targets {
		port := t.Port
		if port <= 0 {
			port = tg.Port
		}
		st := s.hcState[s.hcKey(sid, tg.ARN, t.ID, port)]
		if st == nil || st.lastChecked.IsZero() || now.Sub(st.lastChecked) >= ttl {
			s.hcMu.Unlock()
			return s.EvaluateTargetHealth(ctx, sid, tg)
		}
		out = append(out, st.desc)
	}
	s.hcMu.Unlock()
	return out
}

// RouteRequest resolves an incoming HTTP/HTTPS/TCP request against ELBv2 listeners, rules,
// weighted target groups, sticky sessions, redirects, fixed responses, and Lambda targets.
func (s *Service) RouteRequest(ctx context.Context, sid string, req RouteReq) RouteResult {
	cleanHost := req.Host
	hostPort := req.Port
	if h, pStr, err := net.SplitHostPort(cleanHost); err == nil {
		cleanHost = h
		if hostPort <= 0 {
			if p, pErr := strconv.Atoi(pStr); pErr == nil {
				hostPort = p
			}
		}
	}
	lbs, _ := ListByAccount[LoadBalancer](ctx, s.store, sid, "", "lb")
	var matched *LoadBalancer
	for i := range lbs {
		if strings.EqualFold(lbs[i].DNSName, cleanHost) {
			matched = &lbs[i]
			break
		}
	}
	if matched == nil {
		return RouteResult{}
	}
	if req.External && strings.EqualFold(matched.Scheme, "internal") {
		return RouteResult{
			Matched:         true,
			InternalBlocked: true,
			LoadBalancer:    matched,
			FixedStatus:     http.StatusForbidden,
			FixedBody:       "internal load balancer is not accessible externally",
		}
	}

	listeners, _ := ListByAccount[Listener](ctx, s.store, sid, matched.AccountID, "listener")
	var lbListeners []Listener
	for _, ls := range listeners {
		if ls.LoadBalancerARN == matched.ARN {
			lbListeners = append(lbListeners, ls)
		}
	}
	if len(lbListeners) == 0 {
		return RouteResult{Matched: true, LoadBalancer: matched, FixedStatus: 503, FixedBody: "no listener configured"}
	}

	var chosen *Listener
	// 1. Exact (port, protocol) match.
	if hostPort > 0 && req.Protocol != "" {
		for i := range lbListeners {
			if lbListeners[i].Port == hostPort && strings.EqualFold(lbListeners[i].Protocol, req.Protocol) {
				chosen = &lbListeners[i]
				break
			}
		}
	}
	// 2. Port-only match.
	if chosen == nil && hostPort > 0 {
		for i := range lbListeners {
			if lbListeners[i].Port == hostPort {
				chosen = &lbListeners[i]
				break
			}
		}
	}
	// 3. Protocol-only match.
	if chosen == nil && req.Protocol != "" {
		for i := range lbListeners {
			if strings.EqualFold(lbListeners[i].Protocol, req.Protocol) {
				chosen = &lbListeners[i]
				break
			}
		}
	}
	// 4. Legacy fallback: first listener when port/protocol unspecified or unmatched by local ingress port (8080/8443).
	if chosen == nil {
		chosen = &lbListeners[0]
	}

	rules, _ := ListByAccount[Rule](ctx, s.store, sid, matched.AccountID, "rule")
	var lRules []Rule
	for _, r := range rules {
		if r.ListenerARN == chosen.ARN {
			lRules = append(lRules, r)
		}
	}
	sort.Slice(lRules, func(i, j int) bool { return lRules[i].Priority < lRules[j].Priority })

	actions := chosen.DefaultActions
	fwdKey := sid + "|fwd|ls|" + chosen.ARN
	for _, r := range lRules {
		if ruleMatchesReq(r, req, cleanHost) && len(r.Actions) > 0 {
			actions = r.Actions
			fwdKey = sid + "|fwd|rl|" + r.ARN
			break
		}
	}
	if len(actions) == 0 {
		return RouteResult{Matched: true, LoadBalancer: matched, Listener: chosen, FixedStatus: 503, FixedBody: "no matching listener action"}
	}
	act := actions[0]
	switch strings.ToLower(act.Type) {
	case "fixed-response":
		st := act.StatusCode
		if st == 0 {
			st = 200
		}
		return RouteResult{
			Matched: true, LoadBalancer: matched, Listener: chosen,
			FixedStatus: st, FixedContentType: act.ContentType, FixedBody: act.MessageBody,
		}
	case "redirect":
		st, loc, err := buildRedirectLocation(act.RedirectConfig, req, cleanHost)
		if err != nil {
			return RouteResult{Matched: true, LoadBalancer: matched, Listener: chosen, FixedStatus: 500, FixedBody: err.Error()}
		}
		return RouteResult{
			Matched: true, LoadBalancer: matched, Listener: chosen,
			RedirectStatus: st, RedirectLocation: loc,
		}
	}

	// Select target group (supports weighted ForwardConfig + AWSALBTG stickiness).
	tgARN := act.TargetGroupARN
	var tgCookie *http.Cookie
	if act.ForwardConfig != nil && len(act.ForwardConfig.TargetGroups) > 0 {
		tuples := act.ForwardConfig.TargetGroups
		pickedTG := ""
		if act.ForwardConfig.StickinessEnabled {
			if tok := findCookie(req.Cookies, "AWSALBTG"); tok != "" {
				for _, t := range tuples {
					if stickyToken(fwdKey, t.TargetGroupARN, 0) == tok {
						pickedTG = t.TargetGroupARN
						break
					}
				}
			}
		}
		if pickedTG == "" {
			total := 0
			for _, t := range tuples {
				w := t.Weight
				if w <= 0 {
					w = 1
				}
				total += w
			}
			s.rrMu.Lock()
			slot := s.rrIdx[fwdKey] % total
			s.rrIdx[fwdKey] = slot + 1
			s.rrMu.Unlock()
			cum := 0
			for _, t := range tuples {
				w := t.Weight
				if w <= 0 {
					w = 1
				}
				cum += w
				if slot < cum {
					pickedTG = t.TargetGroupARN
					break
				}
			}
		}
		if pickedTG != "" {
			tgARN = pickedTG
			if act.ForwardConfig.StickinessEnabled {
				maxAge := act.ForwardConfig.StickinessDurationSec
				if maxAge <= 0 {
					maxAge = 86400
				}
				tgCookie = &http.Cookie{
					Name: "AWSALBTG", Value: stickyToken(fwdKey, tgARN, 0),
					Path: "/", HttpOnly: true, MaxAge: maxAge,
				}
			}
		}
	}

	var tg TargetGroup
	found, _ := s.store.Get(ctx, sid, "tg", tgARN, &tg)
	if !found || !ownsAccount(tg.AccountID, matched.AccountID) {
		return RouteResult{Matched: true, LoadBalancer: matched, Listener: chosen, FixedStatus: 503, FixedBody: "target group not found"}
	}
	healths := s.cachedTargetHealth(ctx, sid, tg)
	var healthy []TargetHealthDesc
	for _, h := range healths {
		if h.State == "healthy" {
			healthy = append(healthy, h)
		}
	}
	if len(healthy) == 0 {
		return RouteResult{Matched: true, LoadBalancer: matched, Listener: chosen, FixedStatus: 503, FixedBody: "no healthy targets in target group " + tg.Name}
	}

	// Sticky session (AWSALB) if enabled on target group.
	stickyEnabled := strings.EqualFold(tg.Attributes["stickiness.enabled"], "true")
	var picked TargetHealthDesc
	pickedSticky := false
	if stickyEnabled {
		if tok := findCookie(req.Cookies, "AWSALB"); tok != "" {
			for _, h := range healthy {
				if stickyToken(tg.ARN, h.TargetID, h.Port) == tok {
					picked = h
					pickedSticky = true
					break
				}
			}
		}
	}
	if !pickedSticky {
		s.rrMu.Lock()
		key := sid + "|tg|" + tg.ARN
		idx := s.rrIdx[key] % len(healthy)
		s.rrIdx[key] = idx + 1
		s.rrMu.Unlock()
		picked = healthy[idx]
	}

	var outCookie *http.Cookie
	if stickyEnabled {
		maxAge := 86400
		if d, err := strconv.Atoi(tg.Attributes["stickiness.lb_cookie.duration_seconds"]); err == nil && d > 0 {
			maxAge = d
		}
		outCookie = &http.Cookie{
			Name: "AWSALB", Value: stickyToken(tg.ARN, picked.TargetID, picked.Port),
			Path: "/", HttpOnly: true, MaxAge: maxAge,
		}
	} else {
		outCookie = tgCookie
	}

	if tg.TargetType == "lambda" {
		return RouteResult{
			Matched: true, LoadBalancer: matched, Listener: chosen,
			TargetGroupARN: tg.ARN, TargetType: "lambda", LambdaARN: picked.TargetID,
			SetCookie: outCookie,
		}
	}

	res := RouteResult{
		Matched: true, LoadBalancer: matched, Listener: chosen,
		TargetGroupARN: tg.ARN, TargetType: tg.TargetType, VpcID: tg.VpcID,
		TargetPort: picked.Port, SetCookie: outCookie,
	}
	if tg.TargetType == "ip" {
		res.TargetIP = picked.TargetID
	} else if addr, err := netip.ParseAddr(picked.TargetID); err == nil && addr.Is4() {
		res.TargetIP = addr.String()
	} else {
		var inst ec2cp.Instance
		if ok, _ := s.ec2Store.Get(ctx, sid, "instance", picked.TargetID, &inst); !ok {
			return RouteResult{Matched: true, LoadBalancer: matched, Listener: chosen, FixedStatus: 503, FixedBody: "target instance missing"}
		}
		res.VpcID = inst.VpcID
		res.TargetIP = inst.PrivateIP
	}
	if s.rec != nil && res.VpcID != "" {
		res.RouterName = s.rec.RouterForVPCSession(sid, res.VpcID)
	}
	res.RouterMgmtIP, res.TunnelToken = s.resolveRouterTunnel(sid, res.VpcID)
	return res
}

// RouteHTTP resolves <name>.alb.ingress.localhost / <name>.nlb.ingress.localhost to a healthy target
// behind the matching Listener & highest-priority Rule.
func (s *Service) RouteHTTP(ctx context.Context, sid, host, path string) (routerName, targetIP string, targetPort int, fixedStatus int, fixedBody string, ok bool) {
	res := s.RouteRequest(ctx, sid, RouteReq{Host: host, Path: path, Method: http.MethodGet})
	if !res.Matched {
		return "", "", 0, 0, "", false
	}
	if res.RedirectStatus > 0 {
		return "", "", 0, res.RedirectStatus, res.RedirectLocation, true
	}
	if res.FixedStatus > 0 {
		return "", "", 0, res.FixedStatus, res.FixedBody, true
	}
	return res.RouterName, res.TargetIP, res.TargetPort, 0, "", true
}

func ruleMatchesReq(r Rule, req RouteReq, cleanHost string) bool {
	if len(r.Conditions) == 0 {
		return true
	}
	for _, c := range r.Conditions {
		hit := false
		switch strings.ToLower(c.Field) {
		case "path-pattern":
			for _, v := range c.Values {
				if wildcardMatch(v, req.Path) {
					hit = true
					break
				}
			}
		case "host-header":
			for _, v := range c.Values {
				if wildcardMatch(v, cleanHost) {
					hit = true
					break
				}
			}
		case "http-request-method":
			for _, v := range c.Values {
				if strings.EqualFold(v, req.Method) {
					hit = true
					break
				}
			}
		case "http-header":
			if c.HTTPHeaderName != "" && req.Headers != nil {
				hdrVals := req.Headers.Values(c.HTTPHeaderName)
				for _, hv := range hdrVals {
					for _, pattern := range c.Values {
						if wildcardMatch(pattern, hv) {
							hit = true
							break
						}
					}
					if hit {
						break
					}
				}
			}
		case "query-string":
			if req.Query != nil {
				for _, qp := range c.QueryString {
					if qp.Key == "" {
						for _, vals := range req.Query {
							for _, v := range vals {
								if wildcardMatch(qp.Value, v) {
									hit = true
									break
								}
							}
							if hit {
								break
							}
						}
					} else {
						for _, v := range req.Query[qp.Key] {
							if wildcardMatch(qp.Value, v) {
								hit = true
								break
							}
						}
					}
					if hit {
						break
					}
				}
			}
		case "source-ip":
			rawIP := strings.TrimSpace(req.SourceIP)
			if h, _, err := net.SplitHostPort(rawIP); err == nil {
				rawIP = h
			}
			if addr, err := netip.ParseAddr(rawIP); err == nil {
				addr = addr.Unmap()
				for _, v := range c.Values {
					if pfx, pErr := netip.ParsePrefix(strings.TrimSpace(v)); pErr == nil && pfx.Contains(addr) {
						hit = true
						break
					}
				}
			}
		}
		if !hit {
			return false
		}
	}
	return true
}

// InvokeLambdaTarget invokes a routed Lambda target with a standard ALB JSON event envelope.
func (s *Service) InvokeLambdaTarget(ctx context.Context, sid string, res RouteResult, r *http.Request) (*LambdaResponse, error) {
	invoker := s.getLambdaInvoker()
	if invoker == nil {
		return nil, fmt.Errorf("lambda invoker not configured")
	}
	var bodyBytes []byte
	if r != nil && r.Body != nil {
		bodyBytes, _ = io.ReadAll(io.LimitReader(r.Body, 6<<20))
	}
	isB64 := !utf8.Valid(bodyBytes)
	bodyStr := string(bodyBytes)
	if isB64 {
		bodyStr = base64.StdEncoding.EncodeToString(bodyBytes)
	}
	qp := map[string]string{}
	hdrs := map[string]string{}
	method := http.MethodGet
	path := "/"
	if r != nil {
		method = r.Method
		if r.URL != nil {
			path = r.URL.Path
			for k, vals := range r.URL.Query() {
				if len(vals) > 0 {
					qp[k] = vals[0]
				}
			}
		}
		for k, vals := range r.Header {
			if len(vals) > 0 {
				hdrs[strings.ToLower(k)] = strings.Join(vals, ",")
			}
		}
	}
	ev := LambdaEvent{
		RequestContext:        LambdaRequestContext{ELB: LambdaELBContext{TargetGroupARN: res.TargetGroupARN}},
		HTTPMethod:            method,
		Path:                  path,
		QueryStringParameters: qp,
		Headers:               hdrs,
		Body:                  bodyStr,
		IsBase64Encoded:       isB64,
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		return nil, err
	}
	acct, reg := "", ""
	if res.LoadBalancer != nil {
		acct = res.LoadBalancer.AccountID
		reg = res.LoadBalancer.Region
	}
	raw, err := invoker(ctx, sid, acct, reg, res.LambdaARN, payload)
	if err != nil {
		return nil, err
	}
	var resp LambdaResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("decode lambda ALB response: %w", err)
	}
	if resp.StatusCode == 0 {
		resp.StatusCode = http.StatusOK
	}
	return &resp, nil
}
