package networkfirewall

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindFirewall  = "nfw_firewall"
	kindPolicy    = "nfw_policy"
	kindRuleGroup = "nfw_rulegroup"
	kindLogging   = "nfw_logging"
)

type Firewall struct {
	FirewallName      string           `json:"FirewallName"`
	FirewallArn       string           `json:"FirewallArn"`
	FirewallId        string           `json:"FirewallId"`
	VpcId             string           `json:"VpcId"`
	FirewallPolicyArn string           `json:"FirewallPolicyArn"`
	SubnetMappings    []map[string]any `json:"SubnetMappings,omitempty"`
	FirewallStatus    map[string]any   `json:"FirewallStatus"`
}

type FirewallPolicy struct {
	FirewallPolicyName string         `json:"FirewallPolicyName"`
	FirewallPolicyArn  string         `json:"FirewallPolicyArn"`
	FirewallPolicyId   string         `json:"FirewallPolicyId"`
	FirewallPolicy     map[string]any `json:"FirewallPolicy"`
}

type RuleGroup struct {
	RuleGroupName string         `json:"RuleGroupName"`
	RuleGroupArn  string         `json:"RuleGroupArn"`
	RuleGroupId   string         `json:"RuleGroupId"`
	Type          string         `json:"Type"` // STATEFUL or STATELESS
	Capacity      int            `json:"Capacity"`
	RuleGroup     map[string]any `json:"RuleGroup"`
}

type LogSinkFunc func(ctx context.Context, sid, acct, reg, group, stream, msg string)

type Service struct {
	db      *db.Store
	mu      sync.RWMutex
	logSink LogSinkFunc
	ram     ec2cp.RAMShareResolver
}

func NewService(d *db.Store) *Service { return &Service{db: d} }

func (s *Service) SetLogSink(fn LogSinkFunc) {
	s.mu.Lock()
	s.logSink = fn
	s.mu.Unlock()
}

func (s *Service) SetRAMShareResolver(r ec2cp.RAMShareResolver) {
	s.mu.Lock()
	s.ram = r
	s.mu.Unlock()
}

func (s *Service) ramResolver() ec2cp.RAMShareResolver {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.ram
}

func (s *Service) getShared(ctx context.Context, sid, callerAcct, reg, kind, name string, out any) bool {
	res := s.ramResolver()
	if res == nil || name == "" {
		return false
	}
	rows, err := s.db.ReadDB().QueryContext(ctx, `SELECT account_id, data_json FROM dataplane_resources WHERE session_id=? AND region=? AND kind=? AND id=?`, sid, reg, kind, name)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var ownerAcct, raw string
		if rows.Scan(&ownerAcct, &raw) != nil {
			continue
		}
		var arn string
		switch kind {
		case kindPolicy:
			arn = fmt.Sprintf("arn:aws:network-firewall:%s:%s:firewall-policy/%s", reg, ownerAcct, name)
		case kindRuleGroup:
			arn = fmt.Sprintf("arn:aws:network-firewall:%s:%s:stateful-rulegroup/%s", reg, ownerAcct, name)
			if !res.IsSharedWith(ctx, sid, arn, callerAcct) {
				arn = fmt.Sprintf("arn:aws:network-firewall:%s:%s:stateless-rulegroup/%s", reg, ownerAcct, name)
			}
		}
		if arn != "" && res.IsSharedWith(ctx, sid, arn, callerAcct) {
			return json.Unmarshal([]byte(raw), out) == nil
		}
	}
	return false
}

func (s *Service) put(ctx context.Context, sid, acct, reg, kind, id string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	_, err = s.db.DB().ExecContext(ctx, `
		INSERT INTO dataplane_resources (session_id, account_id, region, kind, id, data_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, account_id, region, kind, id) DO UPDATE SET data_json=excluded.data_json, updated_at=excluded.updated_at`,
		sid, acct, reg, kind, id, string(raw), time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

func (s *Service) get(ctx context.Context, sid, acct, reg, kind, id string, out any) bool {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx, `SELECT data_json FROM dataplane_resources WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`, sid, acct, reg, kind, id).Scan(&raw)
	if err != nil || errors.Is(err, sql.ErrNoRows) {
		return false
	}
	return json.Unmarshal([]byte(raw), out) == nil
}

func (s *Service) del(ctx context.Context, sid, acct, reg, kind, id string) {
	_, _ = s.db.DB().ExecContext(ctx, `DELETE FROM dataplane_resources WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`, sid, acct, reg, kind, id)
}

func list[T any](ctx context.Context, s *Service, sid, acct, reg, kind string) []T {
	rows, err := s.db.ReadDB().QueryContext(ctx, `SELECT data_json FROM dataplane_resources WHERE session_id=? AND account_id=? AND region=? AND kind=? ORDER BY id`, sid, acct, reg, kind)
	if err != nil {
		return []T{}
	}
	defer rows.Close()
	out := make([]T, 0)
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) == nil {
			var v T
			if json.Unmarshal([]byte(raw), &v) == nil {
				out = append(out, v)
			}
		}
	}
	return out
}

func buildSyncStates(mappings []map[string]any) map[string]any {
	syncStates := map[string]any{}
	if len(mappings) == 0 {
		syncStates["us-east-1a"] = map[string]any{
			"Attachment": map[string]any{"EndpointId": "vpce-nfw-" + randID(6), "Status": "READY"},
		}
		return syncStates
	}
	for i, m := range mappings {
		subID, _ := m["SubnetId"].(string)
		syncStates[fmt.Sprintf("az-%d", i+1)] = map[string]any{
			"Attachment": map[string]any{"SubnetId": subID, "EndpointId": "vpce-nfw-" + randID(6), "Status": "READY"},
		}
	}
	return syncStates
}

// EvaluateHost checks domain-list stateful rule groups attached to a VPC firewall.
// Returns ("ALLOW"|"DROP", matchedRuleGroup).
func (s *Service) EvaluateHost(ctx context.Context, sid, acct, reg, vpcID, host string) (string, string) {
	fws := list[Firewall](ctx, s, sid, acct, reg, kindFirewall)
	host = strings.ToLower(strings.TrimSpace(host))
	for _, fw := range fws {
		if fw.VpcId != vpcID {
			continue
		}
		polName := lastSeg(fw.FirewallPolicyArn, "/")
		var pol FirewallPolicy
		if !s.get(ctx, sid, acct, reg, kindPolicy, polName, &pol) && !s.getShared(ctx, sid, acct, reg, kindPolicy, polName, &pol) {
			continue
		}
		refs, _ := pol.FirewallPolicy["StatefulRuleGroupReferences"].([]any)
		for _, r := range refs {
			rm, _ := r.(map[string]any)
			rgARN, _ := rm["ResourceArn"].(string)
			rgName := lastSeg(rgARN, "/")
			var rg RuleGroup
			if !s.get(ctx, sid, acct, reg, kindRuleGroup, rgName, &rg) && !s.getShared(ctx, sid, acct, reg, kindRuleGroup, rgName, &rg) {
				continue
			}
			rs, _ := rg.RuleGroup["RulesSource"].(map[string]any)
			if rs == nil {
				continue
			}
			if listSrc, ok := rs["RulesSourceList"].(map[string]any); ok {
				targets, _ := listSrc["Targets"].([]any)
				genType, _ := listSrc["GeneratedRulesType"].(string)
				matched := false
				for _, t := range targets {
					ts, _ := t.(string)
					ts = strings.ToLower(strings.TrimSpace(ts))
					if ts == "" {
						continue
					}
					if (strings.HasPrefix(ts, ".") && (strings.HasSuffix(host, ts) || host == ts[1:])) || host == ts {
						matched = true
						break
					}
				}
				if strings.EqualFold(genType, "DENYLIST") && matched {
					s.emitAlert(ctx, sid, acct, reg, fw.FirewallName, host, "DROP", rg.RuleGroupName)
					return "DROP", rg.RuleGroupName
				}
				if strings.EqualFold(genType, "ALLOWLIST") && !matched {
					s.emitAlert(ctx, sid, acct, reg, fw.FirewallName, host, "DROP", rg.RuleGroupName)
					return "DROP", rg.RuleGroupName
				}
			}
		}
	}
	return "ALLOW", ""
}

func (s *Service) emitAlert(ctx context.Context, sid, acct, reg, fwName, host, action, rgName string) {
	s.mu.RLock()
	sink := s.logSink
	s.mu.RUnlock()
	if sink == nil {
		return
	}
	var lc map[string]any
	if !s.get(ctx, sid, acct, reg, kindLogging, fwName, &lc) {
		return
	}
	msg, _ := json.Marshal(map[string]any{"firewall": fwName, "host": host, "action": action, "ruleGroup": rgName, "ts": time.Now().UTC().Format(time.RFC3339)})
	go sink(context.WithoutCancel(ctx), sid, acct, reg, "/aws/network-firewall/"+fwName, "alerts", string(msg))
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || s.db == nil {
		return false
	}
	ctx, sid, acct, reg := r.Context(), caller.SessionID, caller.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	switch p.Operation {
	case "CreateFirewall":
		var req struct {
			FirewallName      string           `json:"FirewallName"`
			VpcId             string           `json:"VpcId"`
			FirewallPolicyArn string           `json:"FirewallPolicyArn"`
			SubnetMappings    []map[string]any `json:"SubnetMappings"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		id := randID(8)
		fw := Firewall{
			FirewallName:      req.FirewallName,
			FirewallId:        id,
			FirewallArn:       fmt.Sprintf("arn:aws:network-firewall:%s:%s:firewall/%s", reg, acct, req.FirewallName),
			VpcId:             req.VpcId,
			FirewallPolicyArn: req.FirewallPolicyArn,
			SubnetMappings:    req.SubnetMappings,
			FirewallStatus: map[string]any{
				"Status":                        "READY",
				"ConfigurationSyncStateSummary": "IN_SYNC",
				"SyncStates":                    buildSyncStates(req.SubnetMappings),
			},
		}
		_ = s.put(ctx, sid, acct, reg, kindFirewall, req.FirewallName, fw)
		writeJSON(w, 200, map[string]any{"Firewall": fw, "FirewallStatus": fw.FirewallStatus})
		return true

	case "DescribeFirewall":
		var req struct{ FirewallName, FirewallArn string }
		_ = json.Unmarshal(p.RawBody, &req)
		name := req.FirewallName
		if name == "" {
			name = lastSeg(req.FirewallArn, "/")
		}
		var fw Firewall
		if !s.get(ctx, sid, acct, reg, kindFirewall, name, &fw) {
			writeErr(w, 404, "ResourceNotFoundException", "Firewall not found")
			return true
		}
		writeJSON(w, 200, map[string]any{"Firewall": fw, "FirewallStatus": fw.FirewallStatus})
		return true

	case "ListFirewalls":
		fws := list[Firewall](ctx, s, sid, acct, reg, kindFirewall)
		writeJSON(w, 200, map[string]any{"Firewalls": fws})
		return true

	case "DeleteFirewall":
		var req struct{ FirewallName, FirewallArn string }
		_ = json.Unmarshal(p.RawBody, &req)
		name := req.FirewallName
		if name == "" {
			name = lastSeg(req.FirewallArn, "/")
		}
		s.del(ctx, sid, acct, reg, kindFirewall, name)
		writeJSON(w, 200, map[string]any{"Firewall": map[string]any{"FirewallName": name}})
		return true

	case "AssociateSubnets", "DisassociateSubnets":
		var req struct {
			FirewallName   string           `json:"FirewallName"`
			SubnetMappings []map[string]any `json:"SubnetMappings"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var fw Firewall
		if s.get(ctx, sid, acct, reg, kindFirewall, req.FirewallName, &fw) {
			if p.Operation == "AssociateSubnets" {
				fw.SubnetMappings = append(fw.SubnetMappings, req.SubnetMappings...)
			}
			fw.FirewallStatus["SyncStates"] = buildSyncStates(fw.SubnetMappings)
			_ = s.put(ctx, sid, acct, reg, kindFirewall, fw.FirewallName, fw)
		}
		writeJSON(w, 200, map[string]any{"FirewallArn": fw.FirewallArn, "FirewallName": fw.FirewallName, "SubnetMappings": fw.SubnetMappings})
		return true

	case "CreateFirewallPolicy":
		var req struct {
			FirewallPolicyName string         `json:"FirewallPolicyName"`
			FirewallPolicy     map[string]any `json:"FirewallPolicy"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		pol := FirewallPolicy{
			FirewallPolicyName: req.FirewallPolicyName,
			FirewallPolicyId:   randID(8),
			FirewallPolicyArn:  fmt.Sprintf("arn:aws:network-firewall:%s:%s:firewall-policy/%s", reg, acct, req.FirewallPolicyName),
			FirewallPolicy:     req.FirewallPolicy,
		}
		if pol.FirewallPolicy == nil {
			pol.FirewallPolicy = map[string]any{"StatelessDefaultActions": []string{"aws:forward_to_sfe"}, "StatelessFragmentDefaultActions": []string{"aws:forward_to_sfe"}}
		}
		_ = s.put(ctx, sid, acct, reg, kindPolicy, pol.FirewallPolicyName, pol)
		writeJSON(w, 200, map[string]any{"FirewallPolicyResponse": map[string]any{"FirewallPolicyName": pol.FirewallPolicyName, "FirewallPolicyArn": pol.FirewallPolicyArn, "FirewallPolicyId": pol.FirewallPolicyId, "FirewallPolicyStatus": "ACTIVE"}})
		return true

	case "UpdateFirewallPolicy":
		var req struct {
			FirewallPolicyName string         `json:"FirewallPolicyName"`
			FirewallPolicy     map[string]any `json:"FirewallPolicy"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var pol FirewallPolicy
		if s.get(ctx, sid, acct, reg, kindPolicy, req.FirewallPolicyName, &pol) {
			pol.FirewallPolicy = req.FirewallPolicy
			_ = s.put(ctx, sid, acct, reg, kindPolicy, pol.FirewallPolicyName, pol)
		}
		writeJSON(w, 200, map[string]any{"FirewallPolicyResponse": map[string]any{"FirewallPolicyName": pol.FirewallPolicyName, "FirewallPolicyArn": pol.FirewallPolicyArn}})
		return true

	case "DescribeFirewallPolicy":
		var req struct{ FirewallPolicyName, FirewallPolicyArn string }
		_ = json.Unmarshal(p.RawBody, &req)
		name := req.FirewallPolicyName
		if name == "" {
			name = lastSeg(req.FirewallPolicyArn, "/")
		}
		var pol FirewallPolicy
		if !s.get(ctx, sid, acct, reg, kindPolicy, name, &pol) && !s.getShared(ctx, sid, acct, reg, kindPolicy, name, &pol) {
			writeErr(w, 404, "ResourceNotFoundException", "Policy not found")
			return true
		}
		writeJSON(w, 200, map[string]any{"FirewallPolicy": pol.FirewallPolicy, "FirewallPolicyResponse": map[string]any{"FirewallPolicyName": pol.FirewallPolicyName, "FirewallPolicyArn": pol.FirewallPolicyArn}})
		return true

	case "ListFirewallPolicies":
		pols := list[FirewallPolicy](ctx, s, sid, acct, reg, kindPolicy)
		seen := map[string]bool{}
		out := make([]map[string]any, 0, len(pols))
		for _, pl := range pols {
			out = append(out, map[string]any{"Name": pl.FirewallPolicyName, "Arn": pl.FirewallPolicyArn})
			seen[pl.FirewallPolicyArn] = true
		}
		if res := s.ramResolver(); res != nil {
			for _, arn := range res.SharedResourceARNs(ctx, sid, acct, reg, "firewall-policy") {
				if !seen[arn] {
					out = append(out, map[string]any{"Name": lastSeg(arn, "/"), "Arn": arn})
					seen[arn] = true
				}
			}
		}
		writeJSON(w, 200, map[string]any{"FirewallPolicies": out})
		return true

	case "DeleteFirewallPolicy":
		var req struct{ FirewallPolicyName, FirewallPolicyArn string }
		_ = json.Unmarshal(p.RawBody, &req)
		name := req.FirewallPolicyName
		if name == "" {
			name = lastSeg(req.FirewallPolicyArn, "/")
		}
		s.del(ctx, sid, acct, reg, kindPolicy, name)
		writeJSON(w, 200, map[string]any{})
		return true

	case "CreateRuleGroup":
		var req struct {
			RuleGroupName string         `json:"RuleGroupName"`
			Type          string         `json:"Type"`
			Capacity      int            `json:"Capacity"`
			RuleGroup     map[string]any `json:"RuleGroup"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.Type == "" {
			req.Type = "STATEFUL"
		}
		if req.Capacity <= 0 {
			req.Capacity = 100
		}
		sub := "stateful-rulegroup"
		if strings.EqualFold(req.Type, "STATELESS") {
			sub = "stateless-rulegroup"
		}
		rg := RuleGroup{
			RuleGroupName: req.RuleGroupName,
			RuleGroupId:   randID(8),
			RuleGroupArn:  fmt.Sprintf("arn:aws:network-firewall:%s:%s:%s/%s", reg, acct, sub, req.RuleGroupName),
			Type:          strings.ToUpper(req.Type),
			Capacity:      req.Capacity,
			RuleGroup:     req.RuleGroup,
		}
		_ = s.put(ctx, sid, acct, reg, kindRuleGroup, rg.RuleGroupName, rg)
		writeJSON(w, 200, map[string]any{"RuleGroupResponse": map[string]any{"RuleGroupName": rg.RuleGroupName, "RuleGroupArn": rg.RuleGroupArn, "Type": rg.Type, "Capacity": rg.Capacity, "RuleGroupStatus": "ACTIVE"}})
		return true

	case "DescribeRuleGroup":
		var req struct{ RuleGroupName, RuleGroupArn string }
		_ = json.Unmarshal(p.RawBody, &req)
		name := req.RuleGroupName
		if name == "" {
			name = lastSeg(req.RuleGroupArn, "/")
		}
		var rg RuleGroup
		if !s.get(ctx, sid, acct, reg, kindRuleGroup, name, &rg) && !s.getShared(ctx, sid, acct, reg, kindRuleGroup, name, &rg) {
			writeErr(w, 404, "ResourceNotFoundException", "RuleGroup not found")
			return true
		}
		writeJSON(w, 200, map[string]any{"RuleGroup": rg.RuleGroup, "RuleGroupResponse": map[string]any{"RuleGroupName": rg.RuleGroupName, "RuleGroupArn": rg.RuleGroupArn, "Type": rg.Type, "Capacity": rg.Capacity}})
		return true

	case "ListRuleGroups":
		rgs := list[RuleGroup](ctx, s, sid, acct, reg, kindRuleGroup)
		seen := map[string]bool{}
		out := make([]map[string]any, 0, len(rgs))
		for _, rg := range rgs {
			out = append(out, map[string]any{"Name": rg.RuleGroupName, "Arn": rg.RuleGroupArn})
			seen[rg.RuleGroupArn] = true
		}
		if res := s.ramResolver(); res != nil {
			for _, rt := range []string{"stateful-rulegroup", "stateless-rulegroup"} {
				for _, arn := range res.SharedResourceARNs(ctx, sid, acct, reg, rt) {
					if !seen[arn] {
						out = append(out, map[string]any{"Name": lastSeg(arn, "/"), "Arn": arn})
						seen[arn] = true
					}
				}
			}
		}
		writeJSON(w, 200, map[string]any{"RuleGroups": out})
		return true

	case "DeleteRuleGroup":
		var req struct{ RuleGroupName, RuleGroupArn string }
		_ = json.Unmarshal(p.RawBody, &req)
		name := req.RuleGroupName
		if name == "" {
			name = lastSeg(req.RuleGroupArn, "/")
		}
		s.del(ctx, sid, acct, reg, kindRuleGroup, name)
		writeJSON(w, 200, map[string]any{})
		return true

	case "UpdateLoggingConfiguration":
		var req struct {
			FirewallName         string         `json:"FirewallName"`
			LoggingConfiguration map[string]any `json:"LoggingConfiguration"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		_ = s.put(ctx, sid, acct, reg, kindLogging, req.FirewallName, req.LoggingConfiguration)
		writeJSON(w, 200, map[string]any{"FirewallName": req.FirewallName, "LoggingConfiguration": req.LoggingConfiguration})
		return true

	case "DescribeLoggingConfiguration":
		var req struct {
			FirewallName string `json:"FirewallName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var lc map[string]any
		s.get(ctx, sid, acct, reg, kindLogging, req.FirewallName, &lc)
		writeJSON(w, 200, map[string]any{"LoggingConfiguration": lc})
		return true
	}
	return false
}

func lastSeg(s, sep string) string {
	if idx := strings.LastIndex(s, sep); idx >= 0 {
		return s[idx+len(sep):]
	}
	return s
}

func randID(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]string{"__type": code, "message": msg})
}
