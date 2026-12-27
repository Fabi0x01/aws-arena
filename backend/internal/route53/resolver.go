package route53

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	resEndpointKind = "r53_res_ep"
	resRuleKind     = "r53_res_rule"
	resAssocKind    = "r53_res_assoc"
)

type ResolverIPAddress struct {
	IpId     string `json:"IpId"`
	SubnetId string `json:"SubnetId"`
	Ip       string `json:"Ip,omitempty"`
	Status   string `json:"Status"`
}

type ResolverEndpoint struct {
	Id               string              `json:"Id"`
	Arn              string              `json:"Arn"`
	Name             string              `json:"Name"`
	Direction        string              `json:"Direction"` // INBOUND | OUTBOUND
	SecurityGroupIds []string            `json:"SecurityGroupIds,omitempty"`
	IpAddresses      []ResolverIPAddress `json:"IpAddresses,omitempty"`
	HostVPCId        string              `json:"HostVPCId,omitempty"`
	Status           string              `json:"Status"`
	StatusMessage    string              `json:"StatusMessage"`
	CreationTime     string              `json:"CreationTime"`
	AccountID        string              `json:"-"`
	Region           string              `json:"-"`
}

type ResolverTargetAddress struct {
	Ip   string `json:"Ip"`
	Port int    `json:"Port,omitempty"`
}

type ResolverRule struct {
	Id                 string                  `json:"Id"`
	Arn                string                  `json:"Arn"`
	Name               string                  `json:"Name"`
	DomainName         string                  `json:"DomainName"`
	RuleType           string                  `json:"RuleType"` // FORWARD | SYSTEM | RECURSIVE
	ResolverEndpointId string                  `json:"ResolverEndpointId,omitempty"`
	TargetIps          []ResolverTargetAddress `json:"TargetIps,omitempty"`
	OwnerId            string                  `json:"OwnerId"`
	Status             string                  `json:"Status"`
	CreationTime       string                  `json:"CreationTime"`
	AccountID          string                  `json:"-"`
	Region             string                  `json:"-"`
}

type ResolverRuleAssociation struct {
	Id             string `json:"Id"`
	ResolverRuleId string `json:"ResolverRuleId"`
	Name           string `json:"Name,omitempty"`
	VPCId          string `json:"VPCId"`
	Status         string `json:"Status"`
	AccountID      string `json:"-"`
	Region         string `json:"-"`
}

func resRandID(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return prefix + "-" + hex.EncodeToString(b[:])
}

func writeResJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeResErr(w http.ResponseWriter, code int, typ, msg string) {
	writeResJSON(w, code, map[string]string{"__type": typ, "message": msg})
}

type resolverHandler struct {
	s *Service
}

// ResolverHandler returns a Go-authoritative gateway.ServiceHandler for route53resolver.
func (s *Service) ResolverHandler() gateway.ServiceHandler {
	return &resolverHandler{s: s}
}

func (h *resolverHandler) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if h.s == nil || h.s.ec2Store == nil || caller == nil {
		return false
	}
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	reg := p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	now := time.Now().UTC().Format(time.RFC3339)

	switch p.Operation {
	case "CreateResolverEndpoint":
		var req struct {
			Name             string   `json:"Name"`
			Direction        string   `json:"Direction"`
			SecurityGroupIds []string `json:"SecurityGroupIds"`
			IpAddresses      []struct {
				SubnetId string `json:"SubnetId"`
				Ip       string `json:"Ip"`
			} `json:"IpAddresses"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeResErr(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
			return true
		}
		dir := strings.ToUpper(strings.TrimSpace(req.Direction))
		if dir != "INBOUND" && dir != "OUTBOUND" {
			dir = "OUTBOUND"
		}
		id := resRandID("rslvr-out")
		if dir == "INBOUND" {
			id = resRandID("rslvr-in")
		}
		ips := make([]ResolverIPAddress, 0, len(req.IpAddresses))
		hostVPC := ""
		for _, ip := range req.IpAddresses {
			addr := strings.TrimSpace(ip.Ip)
			if ip.SubnetId != "" {
				var sub ec2cp.Subnet
				if ok, _ := h.s.ec2Store.Get(ctx, sid, "subnet", ip.SubnetId, &sub); ok {
					if hostVPC == "" {
						hostVPC = sub.VpcID
					}
					if addr == "" {
						addr = sub.DNSIP
					}
				}
			}
			ips = append(ips, ResolverIPAddress{
				IpId:     resRandID("rni"),
				SubnetId: ip.SubnetId,
				Ip:       addr,
				Status:   "ATTACHED",
			})
		}
		ep := ResolverEndpoint{
			Id:               id,
			Arn:              fmt.Sprintf("arn:aws:route53resolver:%s:%s:resolver-endpoint/%s", reg, acct, id),
			Name:             req.Name,
			Direction:        dir,
			SecurityGroupIds: req.SecurityGroupIds,
			IpAddresses:      ips,
			HostVPCId:        hostVPC,
			Status:           "OPERATIONAL",
			StatusMessage:    "This Resolver Endpoint is operational.",
			CreationTime:     now,
			AccountID:        acct,
			Region:           reg,
		}
		_ = h.s.ec2Store.Put(ctx, sid, acct, reg, resEndpointKind, ep.Id, ep)
		writeResJSON(w, http.StatusOK, map[string]any{"ResolverEndpoint": ep})
		return true

	case "ListResolverEndpoints":
		list, _ := ec2cp.ListTypedByAccount[ResolverEndpoint](ctx, h.s.ec2Store, sid, acct, resEndpointKind)
		out := make([]ResolverEndpoint, 0, len(list))
		for _, ep := range list {
			if ep.Region == "" || ep.Region == reg {
				out = append(out, ep)
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Id < out[j].Id })
		writeResJSON(w, http.StatusOK, map[string]any{"ResolverEndpoints": out})
		return true

	case "GetResolverEndpoint":
		var req struct {
			ResolverEndpointId string `json:"ResolverEndpointId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var ep ResolverEndpoint
		if ok, _ := h.s.ec2Store.Get(ctx, sid, resEndpointKind, req.ResolverEndpointId, &ep); !ok || (ep.AccountID != "" && ep.AccountID != acct) {
			writeResErr(w, http.StatusBadRequest, "ResourceNotFoundException", "Resolver endpoint not found: "+req.ResolverEndpointId)
			return true
		}
		writeResJSON(w, http.StatusOK, map[string]any{"ResolverEndpoint": ep})
		return true

	case "DeleteResolverEndpoint":
		var req struct {
			ResolverEndpointId string `json:"ResolverEndpointId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var ep ResolverEndpoint
		if ok, _ := h.s.ec2Store.Get(ctx, sid, resEndpointKind, req.ResolverEndpointId, &ep); !ok || (ep.AccountID != "" && ep.AccountID != acct) {
			writeResErr(w, http.StatusBadRequest, "ResourceNotFoundException", "Resolver endpoint not found: "+req.ResolverEndpointId)
			return true
		}
		_ = h.s.ec2Store.Delete(ctx, sid, resEndpointKind, ep.Id)
		ep.Status = "DELETING"
		writeResJSON(w, http.StatusOK, map[string]any{"ResolverEndpoint": ep})
		return true

	case "CreateResolverRule":
		var req struct {
			Name               string                  `json:"Name"`
			DomainName         string                  `json:"DomainName"`
			RuleType           string                  `json:"RuleType"`
			ResolverEndpointId string                  `json:"ResolverEndpointId"`
			TargetIps          []ResolverTargetAddress `json:"TargetIps"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeResErr(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
			return true
		}
		rt := strings.ToUpper(strings.TrimSpace(req.RuleType))
		if rt == "" {
			rt = "FORWARD"
		}
		id := resRandID("rslvr-rr")
		rule := ResolverRule{
			Id:                 id,
			Arn:                fmt.Sprintf("arn:aws:route53resolver:%s:%s:resolver-rule/%s", reg, acct, id),
			Name:               req.Name,
			DomainName:         normalizeDomain(req.DomainName),
			RuleType:           rt,
			ResolverEndpointId: req.ResolverEndpointId,
			TargetIps:          req.TargetIps,
			OwnerId:            acct,
			Status:             "COMPLETE",
			CreationTime:       now,
			AccountID:          acct,
			Region:             reg,
		}
		_ = h.s.ec2Store.Put(ctx, sid, acct, reg, resRuleKind, rule.Id, rule)
		h.s.notifyChange(sid)
		writeResJSON(w, http.StatusOK, map[string]any{"ResolverRule": rule})
		return true

	case "ListResolverRules":
		list, _ := ec2cp.ListTypedByAccount[ResolverRule](ctx, h.s.ec2Store, sid, acct, resRuleKind)
		seen := map[string]bool{}
		out := make([]ResolverRule, 0, len(list))
		for _, rr := range list {
			if rr.Region == "" || rr.Region == reg {
				out = append(out, rr)
				seen[rr.Id] = true
			}
		}
		if res := h.s.ramResolver(); res != nil {
			for _, sharedARN := range res.SharedResourceARNs(ctx, sid, acct, reg, "resolver-rule") {
				idx := strings.LastIndex(sharedARN, "/")
				if idx < 0 || idx+1 >= len(sharedARN) {
					continue
				}
				rid := sharedARN[idx+1:]
				if seen[rid] {
					continue
				}
				var rr ResolverRule
				if ok, _ := h.s.ec2Store.Get(ctx, sid, resRuleKind, rid, &rr); ok {
					out = append(out, rr)
					seen[rid] = true
				}
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Id < out[j].Id })
		writeResJSON(w, http.StatusOK, map[string]any{"ResolverRules": out})
		return true

	case "GetResolverRule":
		var req struct {
			ResolverRuleId string `json:"ResolverRuleId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var rr ResolverRule
		if ok, _ := h.s.ec2Store.Get(ctx, sid, resRuleKind, req.ResolverRuleId, &rr); !ok {
			writeResErr(w, http.StatusBadRequest, "ResourceNotFoundException", "Resolver rule not found: "+req.ResolverRuleId)
			return true
		}
		if rr.AccountID != "" && rr.AccountID != acct {
			res := h.s.ramResolver()
			if res == nil || !res.IsSharedWith(ctx, sid, rr.Arn, acct) {
				writeResErr(w, http.StatusBadRequest, "ResourceNotFoundException", "Resolver rule not found: "+req.ResolverRuleId)
				return true
			}
		}
		writeResJSON(w, http.StatusOK, map[string]any{"ResolverRule": rr})
		return true

	case "DeleteResolverRule":
		var req struct {
			ResolverRuleId string `json:"ResolverRuleId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var rr ResolverRule
		if ok, _ := h.s.ec2Store.Get(ctx, sid, resRuleKind, req.ResolverRuleId, &rr); !ok || (rr.AccountID != "" && rr.AccountID != acct) {
			writeResErr(w, http.StatusBadRequest, "ResourceNotFoundException", "Resolver rule not found: "+req.ResolverRuleId)
			return true
		}
		_ = h.s.ec2Store.Delete(ctx, sid, resRuleKind, rr.Id)
		h.s.notifyChange(sid)
		rr.Status = "DELETING"
		writeResJSON(w, http.StatusOK, map[string]any{"ResolverRule": rr})
		return true

	case "AssociateResolverRule":
		var req struct {
			ResolverRuleId string `json:"ResolverRuleId"`
			Name           string `json:"Name"`
			VPCId          string `json:"VPCId"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil || req.ResolverRuleId == "" || req.VPCId == "" {
			writeResErr(w, http.StatusBadRequest, "InvalidParameterException", "ResolverRuleId and VPCId are required")
			return true
		}
		assoc := ResolverRuleAssociation{
			Id:             resRandID("rslvr-rrassoc"),
			ResolverRuleId: req.ResolverRuleId,
			Name:           req.Name,
			VPCId:          req.VPCId,
			Status:         "COMPLETE",
			AccountID:      acct,
			Region:         reg,
		}
		_ = h.s.ec2Store.Put(ctx, sid, acct, reg, resAssocKind, assoc.Id, assoc)
		h.s.notifyChange(sid)
		writeResJSON(w, http.StatusOK, map[string]any{"ResolverRuleAssociation": assoc})
		return true

	case "DisassociateResolverRule":
		var req struct {
			ResolverRuleId string `json:"ResolverRuleId"`
			VPCId          string `json:"VPCId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		list, _ := ec2cp.ListTypedByAccount[ResolverRuleAssociation](ctx, h.s.ec2Store, sid, acct, resAssocKind)
		var removed ResolverRuleAssociation
		for _, a := range list {
			if a.ResolverRuleId == req.ResolverRuleId && a.VPCId == req.VPCId {
				removed = a
				_ = h.s.ec2Store.Delete(ctx, sid, resAssocKind, a.Id)
				break
			}
		}
		h.s.notifyChange(sid)
		removed.Status = "DELETING"
		writeResJSON(w, http.StatusOK, map[string]any{"ResolverRuleAssociation": removed})
		return true

	case "ListResolverRuleAssociations":
		list, _ := ec2cp.ListTypedByAccount[ResolverRuleAssociation](ctx, h.s.ec2Store, sid, acct, resAssocKind)
		out := make([]ResolverRuleAssociation, 0, len(list))
		for _, a := range list {
			if a.Region == "" || a.Region == reg {
				out = append(out, a)
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Id < out[j].Id })
		writeResJSON(w, http.StatusOK, map[string]any{"ResolverRuleAssociations": out})
		return true

	// --- DNS Firewall ---
	case "CreateFirewallDomainList":
		var req struct {
			Name string `json:"Name"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		dl := FirewallDomainList{
			Id:      resRandID("rslvr-fdl"),
			Arn:     fmt.Sprintf("arn:aws:route53resolver:%s:%s:firewall-domain-list/%s", reg, acct, req.Name),
			Name:    req.Name,
			Status:  "COMPLETE",
			Domains: []string{},
			Region:  reg,
		}
		_ = h.s.ec2Store.Put(ctx, sid, acct, reg, fwDomainListKind, dl.Id, dl)
		writeResJSON(w, http.StatusOK, map[string]any{"FirewallDomainList": dl})
		return true

	case "UpdateFirewallDomains":
		var req struct {
			FirewallDomainListId string   `json:"FirewallDomainListId"`
			Operation            string   `json:"Operation"` // ADD | REMOVE | REPLACE
			Domains              []string `json:"Domains"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var dl FirewallDomainList
		if ok, _ := h.s.ec2Store.Get(ctx, sid, fwDomainListKind, req.FirewallDomainListId, &dl); !ok {
			writeResErr(w, http.StatusBadRequest, "ResourceNotFoundException", "Domain list not found")
			return true
		}
		switch strings.ToUpper(req.Operation) {
		case "REPLACE":
			dl.Domains = append([]string(nil), req.Domains...)
		case "REMOVE":
			rm := map[string]bool{}
			for _, d := range req.Domains {
				rm[strings.ToLower(strings.TrimSuffix(d, "."))] = true
			}
			var next []string
			for _, d := range dl.Domains {
				if !rm[strings.ToLower(strings.TrimSuffix(d, "."))] {
					next = append(next, d)
				}
			}
			dl.Domains = next
		default: // ADD
			dl.Domains = append(dl.Domains, req.Domains...)
		}
		dl.DomainCount = len(dl.Domains)
		_ = h.s.ec2Store.Put(ctx, sid, acct, reg, fwDomainListKind, dl.Id, dl)
		writeResJSON(w, http.StatusOK, map[string]any{"Id": dl.Id, "Name": dl.Name, "Status": dl.Status})
		return true

	case "ListFirewallDomainLists":
		list, _ := ec2cp.ListTypedByAccount[FirewallDomainList](ctx, h.s.ec2Store, sid, acct, fwDomainListKind)
		writeResJSON(w, http.StatusOK, map[string]any{"FirewallDomainLists": list})
		return true

	case "DeleteFirewallDomainList":
		var req struct {
			FirewallDomainListId string `json:"FirewallDomainListId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		_ = h.s.ec2Store.Delete(ctx, sid, fwDomainListKind, req.FirewallDomainListId)
		writeResJSON(w, http.StatusOK, map[string]any{"FirewallDomainList": map[string]any{"Id": req.FirewallDomainListId, "Status": "DELETING"}})
		return true

	case "CreateFirewallRuleGroup":
		var req struct {
			Name string `json:"Name"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		rg := FirewallRuleGroup{
			Id:     resRandID("rslvr-frg"),
			Arn:    fmt.Sprintf("arn:aws:route53resolver:%s:%s:firewall-rule-group/%s", reg, acct, req.Name),
			Name:   req.Name,
			Status: "COMPLETE",
			Region: reg,
		}
		_ = h.s.ec2Store.Put(ctx, sid, acct, reg, fwRuleGroupKind, rg.Id, rg)
		writeResJSON(w, http.StatusOK, map[string]any{"FirewallRuleGroup": rg})
		return true

	case "CreateFirewallRule":
		var req struct {
			FirewallRuleGroupId  string `json:"FirewallRuleGroupId"`
			FirewallDomainListId string `json:"FirewallDomainListId"`
			Name                 string `json:"Name"`
			Priority             int    `json:"Priority"`
			Action               string `json:"Action"` // ALLOW | BLOCK | ALERT
		}
		_ = json.Unmarshal(p.RawBody, &req)
		rule := FirewallRule{
			FirewallRuleGroupId:  req.FirewallRuleGroupId,
			FirewallDomainListId: req.FirewallDomainListId,
			Name:                 req.Name,
			Priority:             req.Priority,
			Action:               strings.ToUpper(req.Action),
		}
		var rg FirewallRuleGroup
		if ok, _ := h.s.ec2Store.Get(ctx, sid, fwRuleGroupKind, req.FirewallRuleGroupId, &rg); ok {
			rg.Rules = append(rg.Rules, rule)
			sort.Slice(rg.Rules, func(i, j int) bool { return rg.Rules[i].Priority < rg.Rules[j].Priority })
			_ = h.s.ec2Store.Put(ctx, sid, acct, reg, fwRuleGroupKind, rg.Id, rg)
		}
		writeResJSON(w, http.StatusOK, map[string]any{"FirewallRule": rule})
		return true

	case "AssociateFirewallRuleGroup":
		var req struct {
			FirewallRuleGroupId string `json:"FirewallRuleGroupId"`
			VpcId               string `json:"VpcId"`
			Name                string `json:"Name"`
			Priority            int    `json:"Priority"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		a := FirewallRuleGroupAssociation{
			Id:                  resRandID("rslvr-frgassoc"),
			FirewallRuleGroupId: req.FirewallRuleGroupId,
			VpcId:               req.VpcId,
			Name:                req.Name,
			Priority:            req.Priority,
			Status:              "COMPLETE",
		}
		_ = h.s.ec2Store.Put(ctx, sid, acct, reg, fwAssocKind, a.Id, a)
		writeResJSON(w, http.StatusOK, map[string]any{"FirewallRuleGroupAssociation": a})
		return true

	case "ListFirewallRuleGroupAssociations":
		list, _ := ec2cp.ListTypedByAccount[FirewallRuleGroupAssociation](ctx, h.s.ec2Store, sid, acct, fwAssocKind)
		writeResJSON(w, http.StatusOK, map[string]any{"FirewallRuleGroupAssociations": list})
		return true
	}
	return false
}

// ForwardRecordsForVPC returns FORWARD Resolver rules associated with vpcID as VPCPrivateRecord
// entries with Type="FORWARD" so reconciler/dns.go emits dnsmasq server=/<domain>/<ip> directives.
func (s *Service) ForwardRecordsForVPC(ctx context.Context, sessionID, accountID, vpcID string) []VPCPrivateRecord {
	if s == nil || s.ec2Store == nil || vpcID == "" {
		return nil
	}
	assocs, _ := ec2cp.ListTypedByAccount[ResolverRuleAssociation](ctx, s.ec2Store, sessionID, accountID, resAssocKind)
	wantRules := map[string]bool{}
	for _, a := range assocs {
		if a.VPCId == vpcID && a.ResolverRuleId != "" {
			wantRules[a.ResolverRuleId] = true
		}
	}
	if len(wantRules) == 0 {
		return nil
	}
	rules, _ := ec2cp.ListTypedByAccount[ResolverRule](ctx, s.ec2Store, sessionID, accountID, resRuleKind)
	var out []VPCPrivateRecord
	for _, rr := range rules {
		if !wantRules[rr.Id] || !strings.EqualFold(rr.RuleType, "FORWARD") || rr.DomainName == "" {
			continue
		}
		var vals []string
		for _, t := range rr.TargetIps {
			if ip := strings.TrimSpace(t.Ip); ip != "" {
				if t.Port > 0 && t.Port != 53 {
					vals = append(vals, fmt.Sprintf("%s#%d", ip, t.Port))
				} else {
					vals = append(vals, ip)
				}
			}
		}
		if len(vals) > 0 {
			out = append(out, VPCPrivateRecord{Name: rr.DomainName, Type: "FORWARD", Values: vals})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
