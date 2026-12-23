package route53

import (
	"context"
	"math/rand"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

const (
	fwDomainListKind = "r53_fw_domain_list"
	fwRuleGroupKind  = "r53_fw_rule_group"
	fwAssocKind      = "r53_fw_assoc"
)

type FirewallDomainList struct {
	Id          string   `json:"Id"`
	Arn         string   `json:"Arn"`
	Name        string   `json:"Name"`
	DomainCount int      `json:"DomainCount"`
	Status      string   `json:"Status"`
	Domains     []string `json:"domains,omitempty"`
	Region      string   `json:"-"`
}

type FirewallRule struct {
	FirewallRuleGroupId  string `json:"FirewallRuleGroupId"`
	FirewallDomainListId string `json:"FirewallDomainListId"`
	Name                 string `json:"Name"`
	Priority             int    `json:"Priority"`
	Action               string `json:"Action"`
}

type FirewallRuleGroup struct {
	Id     string         `json:"Id"`
	Arn    string         `json:"Arn"`
	Name   string         `json:"Name"`
	Status string         `json:"Status"`
	Rules  []FirewallRule `json:"rules,omitempty"`
	Region string         `json:"-"`
}

type FirewallRuleGroupAssociation struct {
	Id                  string `json:"Id"`
	FirewallRuleGroupId string `json:"FirewallRuleGroupId"`
	VpcId               string `json:"VpcId"`
	Name                string `json:"Name"`
	Priority            int    `json:"Priority"`
	Status              string `json:"Status"`
}

// IsDomainBlockedForVPC evaluates DNS Firewall rule groups associated with vpcID in priority order.
func (s *Service) IsDomainBlockedForVPC(ctx context.Context, sid, acct, vpcID, qname string) (bool, string) {
	if s == nil || s.ec2Store == nil || vpcID == "" || qname == "" {
		return false, ""
	}
	normQ := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(qname), "."))
	assocs, _ := ec2cp.ListTypedByAccount[FirewallRuleGroupAssociation](ctx, s.ec2Store, sid, acct, fwAssocKind)
	for _, a := range assocs {
		if a.VpcId != vpcID {
			continue
		}
		var rg FirewallRuleGroup
		if ok, _ := s.ec2Store.Get(ctx, sid, fwRuleGroupKind, a.FirewallRuleGroupId, &rg); !ok {
			continue
		}
		for _, rule := range rg.Rules {
			var dl FirewallDomainList
			if ok, _ := s.ec2Store.Get(ctx, sid, fwDomainListKind, rule.FirewallDomainListId, &dl); !ok {
				continue
			}
			for _, pat := range dl.Domains {
				normP := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(pat), "."))
				if normP == normQ || (strings.HasPrefix(normP, "*.") && strings.HasSuffix(normQ, normP[1:])) {
					return rule.Action == "BLOCK", rule.Action
				}
			}
		}
	}
	return false, ""
}

// SelectWeightedRecord selects one RecordSet among weighted candidates matching (name, typ).
// Records with Weight == 0 are disabled; when no weights are set, the first match is returned.
func SelectWeightedRecord(candidates []RecordSet, rng *rand.Rand) (RecordSet, bool) {
	if len(candidates) == 0 {
		return RecordSet{}, false
	}
	var total int64
	hasWeights := false
	for _, r := range candidates {
		if r.Weight != nil {
			hasWeights = true
			if *r.Weight > 0 {
				total += *r.Weight
			}
		}
	}
	if !hasWeights {
		return candidates[0], true
	}
	if total <= 0 {
		return RecordSet{}, false
	}
	var pick int64
	if rng != nil {
		pick = rng.Int63n(total)
	}
	var acc int64
	for _, r := range candidates {
		if r.Weight == nil || *r.Weight <= 0 {
			continue
		}
		acc += *r.Weight
		if pick < acc {
			return r, true
		}
	}
	return candidates[0], true
}
