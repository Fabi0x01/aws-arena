package elbv2

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

func parseAttrMap(f url.Values) map[string]string {
	out := map[string]string{}
	for i := 1; i <= 50; i++ {
		k := f.Get(fmt.Sprintf("Attributes.member.%d.Key", i))
		if k == "" {
			break
		}
		out[k] = f.Get(fmt.Sprintf("Attributes.member.%d.Value", i))
	}
	return out
}

func formatAttrXML(attrs map[string]string) string {
	keys := make([]string, 0, len(attrs))
	for k := range attrs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, `<member><Key>%s</Key><Value>%s</Value></member>`, xmlEsc(k), xmlEsc(attrs[k]))
	}
	return b.String()
}

func parseTagsMap(f url.Values) map[string]string {
	out := map[string]string{}
	for i := 1; i <= 50; i++ {
		k := f.Get(fmt.Sprintf("Tags.member.%d.Key", i))
		if k == "" {
			break
		}
		out[k] = f.Get(fmt.Sprintf("Tags.member.%d.Value", i))
	}
	return out
}

func (s *Service) handleM9Op(w http.ResponseWriter, r *http.Request, sid, acct, reg, op string, f url.Values) bool {
	ctx := r.Context()

	switch op {
	case "ModifyLoadBalancerAttributes":
		lbARN := f.Get("LoadBalancerArn")
		var lb LoadBalancer
		if ok, _ := s.store.Get(ctx, sid, "lb", lbARN, &lb); !ok || !ownsAccount(lb.AccountID, acct) || (reg != "" && lb.Region != "" && lb.Region != reg) {
			writeELBError(w, http.StatusBadRequest, "LoadBalancerNotFound", "load balancer not found")
			return true
		}
		if lb.Attributes == nil {
			lb.Attributes = map[string]string{}
		}
		for k, v := range parseAttrMap(f) {
			lb.Attributes[k] = v
		}
		_ = s.store.Put(ctx, sid, acct, reg, "lb", lb.ARN, lb)
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<ModifyLoadBalancerAttributesResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><ModifyLoadBalancerAttributesResult><Attributes>%s</Attributes></ModifyLoadBalancerAttributesResult></ModifyLoadBalancerAttributesResponse>`, formatAttrXML(lb.Attributes)))
		return true

	case "DescribeLoadBalancerAttributes":
		lbARN := f.Get("LoadBalancerArn")
		var lb LoadBalancer
		if ok, _ := s.store.Get(ctx, sid, "lb", lbARN, &lb); !ok || !ownsAccount(lb.AccountID, acct) || (reg != "" && lb.Region != "" && lb.Region != reg) {
			writeELBError(w, http.StatusBadRequest, "LoadBalancerNotFound", "load balancer not found")
			return true
		}
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<DescribeLoadBalancerAttributesResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><DescribeLoadBalancerAttributesResult><Attributes>%s</Attributes></DescribeLoadBalancerAttributesResult></DescribeLoadBalancerAttributesResponse>`, formatAttrXML(lb.Attributes)))
		return true

	case "ModifyTargetGroup":
		tgARN := f.Get("TargetGroupArn")
		s.tgMu.Lock()
		var tg TargetGroup
		ok, _ := s.store.Get(ctx, sid, "tg", tgARN, &tg)
		if !ok || !ownsAccount(tg.AccountID, acct) || (reg != "" && tg.Region != "" && tg.Region != reg) {
			s.tgMu.Unlock()
			writeELBError(w, http.StatusBadRequest, "TargetGroupNotFound", "target group not found")
			return true
		}
		if p := f.Get("HealthCheckPath"); p != "" {
			if !strings.HasPrefix(p, "/") {
				s.tgMu.Unlock()
				writeELBError(w, http.StatusBadRequest, "ValidationError", "HealthCheckPath must start with /")
				return true
			}
			tg.HealthCheckPath = p
		}
		if v, err := strconv.Atoi(f.Get("HealthCheckIntervalSeconds")); err == nil && v > 0 {
			tg.HealthCheckIntervalSeconds = v
		}
		if v, err := strconv.Atoi(f.Get("HealthCheckTimeoutSeconds")); err == nil && v > 0 {
			tg.HealthCheckTimeoutSeconds = v
		}
		if v, err := strconv.Atoi(f.Get("HealthyThresholdCount")); err == nil && v > 0 {
			tg.HealthyThresholdCount = v
		}
		if v, err := strconv.Atoi(f.Get("UnhealthyThresholdCount")); err == nil && v > 0 {
			tg.UnhealthyThresholdCount = v
		}
		if m := f.Get("Matcher.HttpCode"); m != "" {
			tg.MatcherHTTPCode = m
		}
		_ = s.store.Put(ctx, sid, acct, reg, "tg", tg.ARN, tg)
		s.tgMu.Unlock()
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<ModifyTargetGroupResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><ModifyTargetGroupResult><TargetGroups><member><TargetGroupArn>%s</TargetGroupArn><TargetGroupName>%s</TargetGroupName><Protocol>%s</Protocol><Port>%d</Port><VpcId>%s</VpcId><HealthCheckPath>%s</HealthCheckPath><HealthCheckIntervalSeconds>%d</HealthCheckIntervalSeconds><HealthCheckTimeoutSeconds>%d</HealthCheckTimeoutSeconds><HealthyThresholdCount>%d</HealthyThresholdCount><UnhealthyThresholdCount>%d</UnhealthyThresholdCount></member></TargetGroups></ModifyTargetGroupResult></ModifyTargetGroupResponse>`,
			xmlEsc(tg.ARN), xmlEsc(tg.Name), xmlEsc(tg.Protocol), tg.Port, xmlEsc(tg.VpcID), xmlEsc(tg.HealthCheckPath),
			tg.HealthCheckIntervalSeconds, tg.HealthCheckTimeoutSeconds, tg.HealthyThresholdCount, tg.UnhealthyThresholdCount))
		return true

	case "ModifyTargetGroupAttributes":
		tgARN := f.Get("TargetGroupArn")
		s.tgMu.Lock()
		var tg TargetGroup
		ok, _ := s.store.Get(ctx, sid, "tg", tgARN, &tg)
		if !ok || !ownsAccount(tg.AccountID, acct) || (reg != "" && tg.Region != "" && tg.Region != reg) {
			s.tgMu.Unlock()
			writeELBError(w, http.StatusBadRequest, "TargetGroupNotFound", "target group not found")
			return true
		}
		if tg.Attributes == nil {
			tg.Attributes = map[string]string{}
		}
		for k, v := range parseAttrMap(f) {
			tg.Attributes[k] = v
		}
		_ = s.store.Put(ctx, sid, acct, reg, "tg", tg.ARN, tg)
		s.tgMu.Unlock()
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<ModifyTargetGroupAttributesResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><ModifyTargetGroupAttributesResult><Attributes>%s</Attributes></ModifyTargetGroupAttributesResult></ModifyTargetGroupAttributesResponse>`, formatAttrXML(tg.Attributes)))
		return true

	case "DescribeTargetGroupAttributes":
		tgARN := f.Get("TargetGroupArn")
		var tg TargetGroup
		if ok, _ := s.store.Get(ctx, sid, "tg", tgARN, &tg); !ok || !ownsAccount(tg.AccountID, acct) || (reg != "" && tg.Region != "" && tg.Region != reg) {
			writeELBError(w, http.StatusBadRequest, "TargetGroupNotFound", "target group not found")
			return true
		}
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<DescribeTargetGroupAttributesResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><DescribeTargetGroupAttributesResult><Attributes>%s</Attributes></DescribeTargetGroupAttributesResult></DescribeTargetGroupAttributesResponse>`, formatAttrXML(tg.Attributes)))
		return true

	case "ModifyListener":
		arn := f.Get("ListenerArn")
		var ls Listener
		if ok, _ := s.store.Get(ctx, sid, "listener", arn, &ls); !ok || !ownsAccount(ls.AccountID, acct) || (reg != "" && ls.Region != "" && ls.Region != reg) {
			writeELBError(w, http.StatusBadRequest, "ListenerNotFound", "listener not found")
			return true
		}
		if p, err := strconv.Atoi(f.Get("Port")); err == nil && p > 0 && p <= 65535 {
			ls.Port = p
		}
		if pr := f.Get("Protocol"); pr != "" {
			ls.Protocol = pr
		}
		if f.Get("DefaultActions.member.1.Type") != "" {
			var acts []ListenerAction
			for i := 1; i <= 5; i++ {
				typ := f.Get(fmt.Sprintf("DefaultActions.member.%d.Type", i))
				if typ == "" {
					break
				}
				tgARN := f.Get(fmt.Sprintf("DefaultActions.member.%d.TargetGroupArn", i))
				if tgARN != "" {
					var tg TargetGroup
					if ok, _ := s.store.Get(ctx, sid, "tg", tgARN, &tg); !ok || !ownsAccount(tg.AccountID, acct) {
						writeELBError(w, http.StatusBadRequest, "TargetGroupNotFound", "target group not found or unauthorized")
						return true
					}
				}
				a := ListenerAction{
					Type:           typ,
					TargetGroupARN: tgARN,
					MessageBody:    f.Get(fmt.Sprintf("DefaultActions.member.%d.FixedResponseConfig.MessageBody", i)),
				}
				if sc, err := strconv.Atoi(f.Get(fmt.Sprintf("DefaultActions.member.%d.FixedResponseConfig.StatusCode", i))); err == nil {
					a.StatusCode = sc
				}
				acts = append(acts, a)
			}
			ls.DefaultActions = acts
		}
		_ = s.store.Put(ctx, sid, acct, reg, "listener", ls.ARN, ls)
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<ModifyListenerResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><ModifyListenerResult><Listeners><member><ListenerArn>%s</ListenerArn><LoadBalancerArn>%s</LoadBalancerArn><Port>%d</Port><Protocol>%s</Protocol></member></Listeners></ModifyListenerResult></ModifyListenerResponse>`, xmlEsc(ls.ARN), xmlEsc(ls.LoadBalancerARN), ls.Port, xmlEsc(ls.Protocol)))
		return true

	case "ModifyRule":
		arn := f.Get("RuleArn")
		var rl Rule
		if ok, _ := s.store.Get(ctx, sid, "rule", arn, &rl); !ok || !ownsAccount(rl.AccountID, acct) || (reg != "" && rl.Region != "" && rl.Region != reg) {
			writeELBError(w, http.StatusBadRequest, "RuleNotFound", "rule not found")
			return true
		}
		if f.Get("Conditions.member.1.Field") != "" {
			var conds []RuleCondition
			for i := 1; i <= 5; i++ {
				field := f.Get(fmt.Sprintf("Conditions.member.%d.Field", i))
				if field == "" {
					break
				}
				var vals []string
				for j := 1; j <= 5; j++ {
					if v := f.Get(fmt.Sprintf("Conditions.member.%d.Values.member.%d", i, j)); v != "" {
						vals = append(vals, v)
					}
				}
				conds = append(conds, RuleCondition{Field: field, Values: vals})
			}
			rl.Conditions = conds
		}
		if f.Get("Actions.member.1.Type") != "" {
			var acts []ListenerAction
			for i := 1; i <= 5; i++ {
				typ := f.Get(fmt.Sprintf("Actions.member.%d.Type", i))
				if typ == "" {
					break
				}
				tgARN := f.Get(fmt.Sprintf("Actions.member.%d.TargetGroupArn", i))
				if tgARN != "" {
					var tg TargetGroup
					if ok, _ := s.store.Get(ctx, sid, "tg", tgARN, &tg); !ok || !ownsAccount(tg.AccountID, acct) {
						writeELBError(w, http.StatusBadRequest, "TargetGroupNotFound", "target group not found or unauthorized")
						return true
					}
				}
				a := ListenerAction{
					Type:           typ,
					TargetGroupARN: tgARN,
					MessageBody:    f.Get(fmt.Sprintf("Actions.member.%d.FixedResponseConfig.MessageBody", i)),
				}
				if sc, err := strconv.Atoi(f.Get(fmt.Sprintf("Actions.member.%d.FixedResponseConfig.StatusCode", i))); err == nil {
					a.StatusCode = sc
				}
				acts = append(acts, a)
			}
			rl.Actions = acts
		}
		_ = s.store.Put(ctx, sid, acct, reg, "rule", rl.ARN, rl)
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<ModifyRuleResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><ModifyRuleResult><Rules><member><RuleArn>%s</RuleArn><Priority>%d</Priority></member></Rules></ModifyRuleResult></ModifyRuleResponse>`, xmlEsc(rl.ARN), rl.Priority))
		return true

	case "SetSecurityGroups":
		lbARN := f.Get("LoadBalancerArn")
		var lb LoadBalancer
		if ok, _ := s.store.Get(ctx, sid, "lb", lbARN, &lb); !ok || !ownsAccount(lb.AccountID, acct) || (reg != "" && lb.Region != "" && lb.Region != reg) {
			writeELBError(w, http.StatusBadRequest, "LoadBalancerNotFound", "load balancer not found")
			return true
		}
		var sgIDs []string
		var sgXML strings.Builder
		for i := 1; i <= 10; i++ {
			id := f.Get(fmt.Sprintf("SecurityGroups.member.%d", i))
			if id == "" {
				break
			}
			var sg ec2cp.SecurityGroup
			if ok, _ := s.ec2Store.Get(ctx, sid, "sg", id, &sg); !ok || !ownsAccount(sg.AccountID, acct) || (lb.VpcID != "" && sg.VpcID != lb.VpcID) {
				writeELBError(w, http.StatusBadRequest, "SecurityGroupNotFound", "security group not found in load balancer VPC: "+id)
				return true
			}
			sgIDs = append(sgIDs, id)
			fmt.Fprintf(&sgXML, `<member>%s</member>`, xmlEsc(id))
		}
		lb.SecurityGroupIDs = sgIDs
		_ = s.store.Put(ctx, sid, acct, reg, "lb", lb.ARN, lb)
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<SetSecurityGroupsResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><SetSecurityGroupsResult><SecurityGroupIds>%s</SecurityGroupIds></SetSecurityGroupsResult></SetSecurityGroupsResponse>`, sgXML.String()))
		return true

	case "SetSubnets":
		lbARN := f.Get("LoadBalancerArn")
		var lb LoadBalancer
		if ok, _ := s.store.Get(ctx, sid, "lb", lbARN, &lb); !ok || !ownsAccount(lb.AccountID, acct) || (reg != "" && lb.Region != "" && lb.Region != reg) {
			writeELBError(w, http.StatusBadRequest, "LoadBalancerNotFound", "load balancer not found")
			return true
		}
		var subIDs []string
		var azXML strings.Builder
		for i := 1; i <= 10; i++ {
			id := f.Get(fmt.Sprintf("Subnets.member.%d", i))
			if id == "" {
				break
			}
			var sub ec2cp.Subnet
			if ok, _ := s.ec2Store.Get(ctx, sid, "subnet", id, &sub); !ok || !ownsAccount(sub.AccountID, acct) || (lb.VpcID != "" && sub.VpcID != lb.VpcID) {
				writeELBError(w, http.StatusBadRequest, "SubnetNotFound", "subnet not found in load balancer VPC: "+id)
				return true
			}
			subIDs = append(subIDs, id)
			fmt.Fprintf(&azXML, `<member><ZoneName>%s</ZoneName><SubnetId>%s</SubnetId></member>`, xmlEsc(sub.AvailabilityZone), xmlEsc(id))
		}
		lb.SubnetIDs = subIDs
		_ = s.store.Put(ctx, sid, acct, reg, "lb", lb.ARN, lb)
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<SetSubnetsResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><SetSubnetsResult><AvailabilityZones>%s</AvailabilityZones></SetSubnetsResult></SetSubnetsResponse>`, azXML.String()))
		return true

	case "AddTags":
		tags := parseTagsMap(f)
		for i := 1; i <= 20; i++ {
			resARN := f.Get(fmt.Sprintf("ResourceArns.member.%d", i))
			if resARN == "" {
				break
			}
			if !s.mutateELBTags(ctx, sid, acct, reg, resARN, tags, nil) {
				writeELBError(w, http.StatusBadRequest, "LoadBalancerNotFound", "resource not found: "+resARN)
				return true
			}
		}
		writeELBXML(w, http.StatusOK, `<AddTagsResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><AddTagsResult/></AddTagsResponse>`)
		return true

	case "RemoveTags":
		var keys []string
		for i := 1; i <= 50; i++ {
			k := f.Get(fmt.Sprintf("TagKeys.member.%d", i))
			if k == "" {
				break
			}
			keys = append(keys, k)
		}
		for i := 1; i <= 20; i++ {
			resARN := f.Get(fmt.Sprintf("ResourceArns.member.%d", i))
			if resARN == "" {
				break
			}
			if !s.mutateELBTags(ctx, sid, acct, reg, resARN, nil, keys) {
				writeELBError(w, http.StatusBadRequest, "LoadBalancerNotFound", "resource not found: "+resARN)
				return true
			}
		}
		writeELBXML(w, http.StatusOK, `<RemoveTagsResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><RemoveTagsResult/></RemoveTagsResponse>`)
		return true

	case "DescribeTags":
		var descXML strings.Builder
		for i := 1; i <= 20; i++ {
			resARN := f.Get(fmt.Sprintf("ResourceArns.member.%d", i))
			if resARN == "" {
				break
			}
			tags, ok := s.readELBTags(ctx, sid, acct, reg, resARN)
			if !ok {
				writeELBError(w, http.StatusBadRequest, "LoadBalancerNotFound", "resource not found: "+resARN)
				return true
			}
			tKeys := make([]string, 0, len(tags))
			for k := range tags {
				tKeys = append(tKeys, k)
			}
			sort.Strings(tKeys)
			var tXML strings.Builder
			for _, k := range tKeys {
				fmt.Fprintf(&tXML, `<member><Key>%s</Key><Value>%s</Value></member>`, xmlEsc(k), xmlEsc(tags[k]))
			}
			fmt.Fprintf(&descXML, `<member><ResourceArn>%s</ResourceArn><Tags>%s</Tags></member>`, xmlEsc(resARN), tXML.String())
		}
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<DescribeTagsResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><DescribeTagsResult><TagDescriptions>%s</TagDescriptions></DescribeTagsResult></DescribeTagsResponse>`, descXML.String()))
		return true
	}
	return false
}

func (s *Service) mutateELBTags(ctx context.Context, sid, acct, reg, resARN string, add map[string]string, removeKeys []string) bool {
	apply := func(tags map[string]string) map[string]string {
		if tags == nil {
			tags = map[string]string{}
		}
		for k, v := range add {
			tags[k] = v
		}
		for _, k := range removeKeys {
			delete(tags, k)
		}
		return tags
	}
	switch {
	case strings.Contains(resARN, ":targetgroup/"):
		s.tgMu.Lock()
		defer s.tgMu.Unlock()
		var tg TargetGroup
		if ok, _ := s.store.Get(ctx, sid, "tg", resARN, &tg); !ok || !ownsAccount(tg.AccountID, acct) || (reg != "" && tg.Region != "" && tg.Region != reg) {
			return false
		}
		tg.Tags = apply(tg.Tags)
		return s.store.Put(ctx, sid, acct, tg.Region, "tg", tg.ARN, tg) == nil
	case strings.Contains(resARN, "/rule/"):
		var rl Rule
		if ok, _ := s.store.Get(ctx, sid, "rule", resARN, &rl); !ok || !ownsAccount(rl.AccountID, acct) || (reg != "" && rl.Region != "" && rl.Region != reg) {
			return false
		}
		rl.Tags = apply(rl.Tags)
		return s.store.Put(ctx, sid, acct, rl.Region, "rule", rl.ARN, rl) == nil
	case strings.Contains(resARN, "/listener/"):
		var ls Listener
		if ok, _ := s.store.Get(ctx, sid, "listener", resARN, &ls); !ok || !ownsAccount(ls.AccountID, acct) || (reg != "" && ls.Region != "" && ls.Region != reg) {
			return false
		}
		ls.Tags = apply(ls.Tags)
		return s.store.Put(ctx, sid, acct, ls.Region, "listener", ls.ARN, ls) == nil
	case strings.Contains(resARN, ":loadbalancer/"):
		var lb LoadBalancer
		if ok, _ := s.store.Get(ctx, sid, "lb", resARN, &lb); !ok || !ownsAccount(lb.AccountID, acct) || (reg != "" && lb.Region != "" && lb.Region != reg) {
			return false
		}
		lb.Tags = apply(lb.Tags)
		return s.store.Put(ctx, sid, acct, lb.Region, "lb", lb.ARN, lb) == nil
	default:
		return false
	}
}

func (s *Service) readELBTags(ctx context.Context, sid, acct, reg, resARN string) (map[string]string, bool) {
	switch {
	case strings.Contains(resARN, ":targetgroup/"):
		var tg TargetGroup
		if ok, _ := s.store.Get(ctx, sid, "tg", resARN, &tg); !ok || !ownsAccount(tg.AccountID, acct) || (reg != "" && tg.Region != "" && tg.Region != reg) {
			return nil, false
		}
		return tg.Tags, true
	case strings.Contains(resARN, "/rule/"):
		var rl Rule
		if ok, _ := s.store.Get(ctx, sid, "rule", resARN, &rl); !ok || !ownsAccount(rl.AccountID, acct) || (reg != "" && rl.Region != "" && rl.Region != reg) {
			return nil, false
		}
		return rl.Tags, true
	case strings.Contains(resARN, "/listener/"):
		var ls Listener
		if ok, _ := s.store.Get(ctx, sid, "listener", resARN, &ls); !ok || !ownsAccount(ls.AccountID, acct) || (reg != "" && ls.Region != "" && ls.Region != reg) {
			return nil, false
		}
		return ls.Tags, true
	case strings.Contains(resARN, ":loadbalancer/"):
		var lb LoadBalancer
		if ok, _ := s.store.Get(ctx, sid, "lb", resARN, &lb); !ok || !ownsAccount(lb.AccountID, acct) || (reg != "" && lb.Region != "" && lb.Region != reg) {
			return nil, false
		}
		return lb.Tags, true
	default:
		return nil, false
	}
}
