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
		s.tgMu.Lock()
		defer s.tgMu.Unlock()
		var lb LoadBalancer
		ok, err := s.store.Get(ctx, sid, "lb", lbARN, &lb)
		if err != nil {
			writeELBError(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		if !ok || !ownsAccount(lb.AccountID, acct) || (reg != "" && lb.Region != "" && lb.Region != reg) {
			writeELBError(w, http.StatusBadRequest, "LoadBalancerNotFound", "load balancer not found")
			return true
		}
		if lb.Attributes == nil {
			lb.Attributes = map[string]string{}
		}
		for k, v := range parseAttrMap(f) {
			lb.Attributes[k] = v
		}
		if err := s.store.Put(ctx, sid, acct, lb.Region, "lb", lb.ARN, lb); err != nil {
			writeELBError(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<ModifyLoadBalancerAttributesResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><ModifyLoadBalancerAttributesResult><Attributes>%s</Attributes></ModifyLoadBalancerAttributesResult></ModifyLoadBalancerAttributesResponse>`, formatAttrXML(lb.Attributes)))
		return true

	case "DescribeLoadBalancerAttributes":
		lbARN := f.Get("LoadBalancerArn")
		var lb LoadBalancer
		ok, err := s.store.Get(ctx, sid, "lb", lbARN, &lb)
		if err != nil {
			writeELBError(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		if !ok || !ownsAccount(lb.AccountID, acct) || (reg != "" && lb.Region != "" && lb.Region != reg) {
			writeELBError(w, http.StatusBadRequest, "LoadBalancerNotFound", "load balancer not found")
			return true
		}
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<DescribeLoadBalancerAttributesResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><DescribeLoadBalancerAttributesResult><Attributes>%s</Attributes></DescribeLoadBalancerAttributesResult></DescribeLoadBalancerAttributesResponse>`, formatAttrXML(lb.Attributes)))
		return true

	case "ModifyTargetGroup":
		tgARN := f.Get("TargetGroupArn")
		s.tgMu.Lock()
		defer s.tgMu.Unlock()
		var tg TargetGroup
		ok, err := s.store.Get(ctx, sid, "tg", tgARN, &tg)
		if err != nil {
			writeELBError(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		if !ok || !ownsAccount(tg.AccountID, acct) || (reg != "" && tg.Region != "" && tg.Region != reg) {
			writeELBError(w, http.StatusBadRequest, "TargetGroupNotFound", "target group not found")
			return true
		}
		if p := f.Get("HealthCheckPath"); p != "" {
			if !validHealthCheckPath(p) {
				writeELBError(w, http.StatusBadRequest, "ValidationError", "invalid HealthCheckPath: must start with / and contain no @ or whitespace")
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
		if err := s.store.Put(ctx, sid, acct, tg.Region, "tg", tg.ARN, tg); err != nil {
			writeELBError(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		matcherXML := ""
		if tg.MatcherHTTPCode != "" {
			matcherXML = fmt.Sprintf(`<Matcher><HttpCode>%s</HttpCode></Matcher>`, xmlEsc(tg.MatcherHTTPCode))
		}
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<ModifyTargetGroupResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><ModifyTargetGroupResult><TargetGroups><member><TargetGroupArn>%s</TargetGroupArn><TargetGroupName>%s</TargetGroupName><Protocol>%s</Protocol><Port>%d</Port><VpcId>%s</VpcId><HealthCheckPath>%s</HealthCheckPath><HealthCheckIntervalSeconds>%d</HealthCheckIntervalSeconds><HealthCheckTimeoutSeconds>%d</HealthCheckTimeoutSeconds><HealthyThresholdCount>%d</HealthyThresholdCount><UnhealthyThresholdCount>%d</UnhealthyThresholdCount>%s</member></TargetGroups></ModifyTargetGroupResult></ModifyTargetGroupResponse>`,
			xmlEsc(tg.ARN), xmlEsc(tg.Name), xmlEsc(tg.Protocol), tg.Port, xmlEsc(tg.VpcID), xmlEsc(tg.HealthCheckPath),
			tg.HealthCheckIntervalSeconds, tg.HealthCheckTimeoutSeconds, tg.HealthyThresholdCount, tg.UnhealthyThresholdCount, matcherXML))
		return true

	case "ModifyTargetGroupAttributes":
		tgARN := f.Get("TargetGroupArn")
		s.tgMu.Lock()
		defer s.tgMu.Unlock()
		var tg TargetGroup
		ok, err := s.store.Get(ctx, sid, "tg", tgARN, &tg)
		if err != nil {
			writeELBError(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		if !ok || !ownsAccount(tg.AccountID, acct) || (reg != "" && tg.Region != "" && tg.Region != reg) {
			writeELBError(w, http.StatusBadRequest, "TargetGroupNotFound", "target group not found")
			return true
		}
		if tg.Attributes == nil {
			tg.Attributes = map[string]string{}
		}
		for k, v := range parseAttrMap(f) {
			tg.Attributes[k] = v
		}
		if err := s.store.Put(ctx, sid, acct, tg.Region, "tg", tg.ARN, tg); err != nil {
			writeELBError(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<ModifyTargetGroupAttributesResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><ModifyTargetGroupAttributesResult><Attributes>%s</Attributes></ModifyTargetGroupAttributesResult></ModifyTargetGroupAttributesResponse>`, formatAttrXML(tg.Attributes)))
		return true

	case "DescribeTargetGroupAttributes":
		tgARN := f.Get("TargetGroupArn")
		var tg TargetGroup
		ok, err := s.store.Get(ctx, sid, "tg", tgARN, &tg)
		if err != nil {
			writeELBError(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		if !ok || !ownsAccount(tg.AccountID, acct) || (reg != "" && tg.Region != "" && tg.Region != reg) {
			writeELBError(w, http.StatusBadRequest, "TargetGroupNotFound", "target group not found")
			return true
		}
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<DescribeTargetGroupAttributesResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><DescribeTargetGroupAttributesResult><Attributes>%s</Attributes></DescribeTargetGroupAttributesResult></DescribeTargetGroupAttributesResponse>`, formatAttrXML(tg.Attributes)))
		return true

	case "ModifyListener":
		arn := f.Get("ListenerArn")
		s.tgMu.Lock()
		defer s.tgMu.Unlock()
		var ls Listener
		ok, err := s.store.Get(ctx, sid, "listener", arn, &ls)
		if err != nil {
			writeELBError(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		if !ok || !ownsAccount(ls.AccountID, acct) || (reg != "" && ls.Region != "" && ls.Region != reg) {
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
					tgOK, tgErr := s.store.Get(ctx, sid, "tg", tgARN, &tg)
					if tgErr != nil {
						writeELBError(w, http.StatusInternalServerError, "InternalFailure", tgErr.Error())
						return true
					}
					if !tgOK || !ownsAccount(tg.AccountID, acct) || (reg != "" && tg.Region != "" && tg.Region != reg) {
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
		if err := s.store.Put(ctx, sid, acct, ls.Region, "listener", ls.ARN, ls); err != nil {
			writeELBError(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<ModifyListenerResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><ModifyListenerResult><Listeners><member><ListenerArn>%s</ListenerArn><LoadBalancerArn>%s</LoadBalancerArn><Port>%d</Port><Protocol>%s</Protocol><DefaultActions>%s</DefaultActions></member></Listeners></ModifyListenerResult></ModifyListenerResponse>`, xmlEsc(ls.ARN), xmlEsc(ls.LoadBalancerARN), ls.Port, xmlEsc(ls.Protocol), formatActionsXML(ls.DefaultActions)))
		return true

	case "ModifyRule":
		arn := f.Get("RuleArn")
		s.tgMu.Lock()
		defer s.tgMu.Unlock()
		var rl Rule
		ok, err := s.store.Get(ctx, sid, "rule", arn, &rl)
		if err != nil {
			writeELBError(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		if !ok || !ownsAccount(rl.AccountID, acct) || (reg != "" && rl.Region != "" && rl.Region != reg) {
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
					tgOK, tgErr := s.store.Get(ctx, sid, "tg", tgARN, &tg)
					if tgErr != nil {
						writeELBError(w, http.StatusInternalServerError, "InternalFailure", tgErr.Error())
						return true
					}
					if !tgOK || !ownsAccount(tg.AccountID, acct) || (reg != "" && tg.Region != "" && tg.Region != reg) {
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
		if err := s.store.Put(ctx, sid, acct, rl.Region, "rule", rl.ARN, rl); err != nil {
			writeELBError(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<ModifyRuleResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><ModifyRuleResult><Rules><member><RuleArn>%s</RuleArn><Priority>%d</Priority><Conditions>%s</Conditions><Actions>%s</Actions><IsDefault>false</IsDefault></member></Rules></ModifyRuleResult></ModifyRuleResponse>`, xmlEsc(rl.ARN), rl.Priority, formatConditionsXML(rl.Conditions), formatActionsXML(rl.Actions)))
		return true

	case "SetSecurityGroups":
		lbARN := f.Get("LoadBalancerArn")
		s.tgMu.Lock()
		defer s.tgMu.Unlock()
		var lb LoadBalancer
		ok, err := s.store.Get(ctx, sid, "lb", lbARN, &lb)
		if err != nil {
			writeELBError(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		if !ok || !ownsAccount(lb.AccountID, acct) || (reg != "" && lb.Region != "" && lb.Region != reg) {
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
			if sgOK, _ := s.ec2Store.Get(ctx, sid, "sg", id, &sg); !sgOK || !ownsAccount(sg.AccountID, acct) || (lb.VpcID != "" && sg.VpcID != lb.VpcID) {
				writeELBError(w, http.StatusBadRequest, "SecurityGroupNotFound", "security group not found in load balancer VPC: "+id)
				return true
			}
			sgIDs = append(sgIDs, id)
			fmt.Fprintf(&sgXML, `<member>%s</member>`, xmlEsc(id))
		}
		if len(sgIDs) == 0 {
			writeELBError(w, http.StatusBadRequest, "ValidationError", "at least one security group is required")
			return true
		}
		lb.SecurityGroupIDs = sgIDs
		if err := s.store.Put(ctx, sid, acct, lb.Region, "lb", lb.ARN, lb); err != nil {
			writeELBError(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<SetSecurityGroupsResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><SetSecurityGroupsResult><SecurityGroupIds>%s</SecurityGroupIds></SetSecurityGroupsResult></SetSecurityGroupsResponse>`, sgXML.String()))
		return true

	case "SetSubnets":
		lbARN := f.Get("LoadBalancerArn")
		s.tgMu.Lock()
		defer s.tgMu.Unlock()
		var lb LoadBalancer
		ok, err := s.store.Get(ctx, sid, "lb", lbARN, &lb)
		if err != nil {
			writeELBError(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		if !ok || !ownsAccount(lb.AccountID, acct) || (reg != "" && lb.Region != "" && lb.Region != reg) {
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
			if subOK, _ := s.ec2Store.Get(ctx, sid, "subnet", id, &sub); !subOK || !ownsAccount(sub.AccountID, acct) || (lb.VpcID != "" && sub.VpcID != lb.VpcID) {
				writeELBError(w, http.StatusBadRequest, "SubnetNotFound", "subnet not found in load balancer VPC: "+id)
				return true
			}
			subIDs = append(subIDs, id)
			fmt.Fprintf(&azXML, `<member><ZoneName>%s</ZoneName><SubnetId>%s</SubnetId></member>`, xmlEsc(sub.AvailabilityZone), xmlEsc(id))
		}
		if len(subIDs) == 0 {
			writeELBError(w, http.StatusBadRequest, "ValidationError", "at least one subnet is required")
			return true
		}
		lb.SubnetIDs = subIDs
		if err := s.store.Put(ctx, sid, acct, lb.Region, "lb", lb.ARN, lb); err != nil {
			writeELBError(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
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

func formatActionsXML(acts []ListenerAction) string {
	var b strings.Builder
	for _, a := range acts {
		b.WriteString("<member><Type>")
		b.WriteString(xmlEsc(a.Type))
		b.WriteString("</Type>")
		if a.TargetGroupARN != "" {
			fmt.Fprintf(&b, "<TargetGroupArn>%s</TargetGroupArn>", xmlEsc(a.TargetGroupARN))
		}
		if a.StatusCode > 0 {
			fmt.Fprintf(&b, "<FixedResponseConfig><StatusCode>%d</StatusCode><MessageBody>%s</MessageBody></FixedResponseConfig>", a.StatusCode, xmlEsc(a.MessageBody))
		}
		b.WriteString("</member>")
	}
	return b.String()
}

func formatConditionsXML(conds []RuleCondition) string {
	var b strings.Builder
	for _, c := range conds {
		fmt.Fprintf(&b, "<member><Field>%s</Field><Values>", xmlEsc(c.Field))
		for _, v := range c.Values {
			fmt.Fprintf(&b, "<member>%s</member>", xmlEsc(v))
		}
		b.WriteString("</Values></member>")
	}
	return b.String()
}

func (s *Service) mutateELBTags(ctx context.Context, sid, acct, reg, resARN string, add map[string]string, removeKeys []string) bool {
	s.tgMu.Lock()
	defer s.tgMu.Unlock()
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
