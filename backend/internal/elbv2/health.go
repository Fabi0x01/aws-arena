package elbv2

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"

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

func (s *Service) EvaluateTargetHealth(ctx context.Context, sid string, tg TargetGroup) []TargetHealthDesc {
	out := make([]TargetHealthDesc, 0, len(tg.Targets))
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
			if a.TargetGroupARN == tg.ARN {
				lbTargetsTG[ls.LoadBalancerARN] = true
			}
		}
	}
	for _, rl := range rules {
		for _, a := range rl.Actions {
			if a.TargetGroupARN == tg.ARN {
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
						out = append(out, TargetHealthDesc{
							TargetID: t.ID, Port: port, State: "unhealthy",
							Reason: "Target.InvalidState", Description: "Target task is not running",
						})
						continue
					}
					if !sgAllowsPort(sgIDs, sgByID, lbSGs, hcPort) {
						out = append(out, TargetHealthDesc{
							TargetID: t.ID, Port: port, State: "unhealthy",
							Reason: "Target.Timeout", Description: fmt.Sprintf("Security group blocks TCP/%d health check", hcPort),
						})
						continue
					}
				}
			}
			if s.rec != nil && s.docker != nil {
				if router := s.rec.RouterForVPC(tg.VpcID); router != "" {
					hp := tg.HealthCheckPath
					if hp == "" || !validHealthCheckPath(hp) {
						hp = "/"
					}
					probeURL := fmt.Sprintf("http://%s:%d%s", addr.String(), hcPort, hp)
					stdout, _, code, execErr := s.docker.Exec(ctx, router, []string{
						"curl", "-sS", "-m", "2", "-o", "/dev/null", "-w", "%{http_code}", probeURL,
					})
					status, _ := strconv.Atoi(strings.TrimSpace(stdout))
					if execErr != nil || code != 0 || status < 200 || status >= 400 {
						out = append(out, TargetHealthDesc{
							TargetID: t.ID, Port: port, State: "unhealthy",
							Reason: "Target.FailedHealthChecks", Description: fmt.Sprintf("Health check returned HTTP %d", status),
						})
						continue
					}
				}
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
			out = append(out, TargetHealthDesc{
				TargetID: t.ID, Port: port, State: "unhealthy",
				Reason: "Target.InvalidState", Description: "Target instance is not running",
			})
			continue
		}
		if !sgAllowsPort(inst.SecurityGroupIDs, sgByID, lbSGs, hcPort) {
			out = append(out, TargetHealthDesc{
				TargetID: t.ID, Port: port, State: "unhealthy",
				Reason: "Target.Timeout", Description: fmt.Sprintf("Security group blocks TCP/%d health check", hcPort),
			})
			continue
		}
		// Live probe through vpc-router when reconciled.
		if s.rec != nil && s.docker != nil && inst.PrivateIP != "" {
			if router := s.rec.RouterForVPC(inst.VpcID); router != "" {
				if addr, err := netip.ParseAddr(inst.PrivateIP); err == nil && addr.Is4() {
					hp := tg.HealthCheckPath
					if hp == "" || !validHealthCheckPath(hp) {
						hp = "/"
					}
					probeURL := fmt.Sprintf("http://%s:%d%s", addr.String(), hcPort, hp)
					stdout, _, code, execErr := s.docker.Exec(ctx, router, []string{
						"curl", "-sS", "-m", "2", "-o", "/dev/null", "-w", "%{http_code}", probeURL,
					})
					status, _ := strconv.Atoi(strings.TrimSpace(stdout))
					if execErr != nil || code != 0 || status < 200 || status >= 400 {
						out = append(out, TargetHealthDesc{
							TargetID: t.ID, Port: port, State: "unhealthy",
							Reason: "Target.FailedHealthChecks", Description: fmt.Sprintf("Health check returned HTTP %d", status),
						})
						continue
					}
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

// RouteHTTP resolves <name>.alb.ingress.localhost / <name>.nlb.ingress.localhost to a healthy target
// behind the matching Listener & highest-priority Rule.
func (s *Service) RouteHTTP(ctx context.Context, sid, host, path string) (routerName, targetIP string, targetPort int, fixedStatus int, fixedBody string, ok bool) {
	cleanHost := host
	if idx := strings.IndexByte(cleanHost, ':'); idx >= 0 {
		cleanHost = cleanHost[:idx]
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
		return "", "", 0, 0, "", false
	}

	listeners, _ := ListByAccount[Listener](ctx, s.store, sid, matched.AccountID, "listener")
	var chosen *Listener
	for i := range listeners {
		if listeners[i].LoadBalancerARN == matched.ARN {
			chosen = &listeners[i]
			break
		}
	}
	if chosen == nil {
		return "", "", 0, 503, "no listener configured", true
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
	for _, r := range lRules {
		if ruleMatches(r, cleanHost, path) && len(r.Actions) > 0 {
			actions = r.Actions
			break
		}
	}
	if len(actions) == 0 {
		return "", "", 0, 503, "no matching listener action", true
	}
	act := actions[0]
	if act.Type == "fixed-response" {
		st := act.StatusCode
		if st == 0 {
			st = 200
		}
		return "", "", 0, st, act.MessageBody, true
	}

	var tg TargetGroup
	found, _ := s.store.Get(ctx, sid, "tg", act.TargetGroupARN, &tg)
	if !found || !ownsAccount(tg.AccountID, matched.AccountID) {
		return "", "", 0, 503, "target group not found", true
	}
	healths := s.EvaluateTargetHealth(ctx, sid, tg)
	var healthy []TargetHealthDesc
	for _, h := range healths {
		if h.State == "healthy" {
			healthy = append(healthy, h)
		}
	}
	if len(healthy) == 0 {
		return "", "", 0, 503, "no healthy targets in target group " + tg.Name, true
	}

	s.rrMu.Lock()
	idx := s.rrIdx[tg.ARN] % len(healthy)
	s.rrIdx[tg.ARN] = idx + 1
	s.rrMu.Unlock()

	picked := healthy[idx]
	if tg.TargetType == "ip" {
		router := ""
		if s.rec != nil {
			router = s.rec.RouterForVPC(tg.VpcID)
		}
		return router, picked.TargetID, picked.Port, 0, "", true
	}
	if addr, err := netip.ParseAddr(picked.TargetID); err == nil && addr.Is4() {
		router := ""
		if s.rec != nil {
			router = s.rec.RouterForVPC(tg.VpcID)
		}
		return router, addr.String(), picked.Port, 0, "", true
	}
	var inst ec2cp.Instance
	if ok, _ := s.ec2Store.Get(ctx, sid, "instance", picked.TargetID, &inst); !ok {
		return "", "", 0, 503, "target instance missing", true
	}
	router := ""
	if s.rec != nil {
		router = s.rec.RouterForVPC(inst.VpcID)
	}
	return router, inst.PrivateIP, picked.Port, 0, "", true
}

func ruleMatches(r Rule, host, path string) bool {
	if len(r.Conditions) == 0 {
		return true
	}
	for _, c := range r.Conditions {
		hit := false
		for _, v := range c.Values {
			if c.Field == "path-pattern" && wildcardMatch(v, path) {
				hit = true
			} else if c.Field == "host-header" && wildcardMatch(v, host) {
				hit = true
			}
		}
		if !hit {
			return false
		}
	}
	return true
}
