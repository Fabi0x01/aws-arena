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

	case "AddListenerCertificates":
		arn := f.Get("ListenerArn")
		s.tgMu.Lock()
		defer s.tgMu.Unlock()
		var ls Listener
		if ok, _ := s.store.Get(ctx, sid, "listener", arn, &ls); !ok || !ownsAccount(ls.AccountID, acct) || (reg != "" && ls.Region != "" && ls.Region != reg) {
			writeELBError(w, http.StatusBadRequest, "ListenerNotFound", "listener not found")
			return true
		}
		added := parseListenerCerts(f)
		var outXML strings.Builder
		for _, nc := range added {
			exists := false
			for _, ex := range ls.Certificates {
				if ex.CertificateARN == nc.CertificateARN {
					exists = true
					break
				}
			}
			if !exists {
				ls.Certificates = append(ls.Certificates, nc)
			}
			fmt.Fprintf(&outXML, `<member><CertificateArn>%s</CertificateArn><IsDefault>%t</IsDefault></member>`, xmlEsc(nc.CertificateARN), nc.IsDefault)
		}
		_ = s.store.Put(ctx, sid, acct, ls.Region, "listener", ls.ARN, ls)
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<AddListenerCertificatesResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><AddListenerCertificatesResult><Certificates>%s</Certificates></AddListenerCertificatesResult></AddListenerCertificatesResponse>`, outXML.String()))
		return true

	case "DescribeListenerCertificates":
		arn := f.Get("ListenerArn")
		var ls Listener
		if ok, _ := s.store.Get(ctx, sid, "listener", arn, &ls); !ok || !ownsAccount(ls.AccountID, acct) || (reg != "" && ls.Region != "" && ls.Region != reg) {
			writeELBError(w, http.StatusBadRequest, "ListenerNotFound", "listener not found")
			return true
		}
		var outXML strings.Builder
		for _, c := range ls.Certificates {
			fmt.Fprintf(&outXML, `<member><CertificateArn>%s</CertificateArn><IsDefault>%t</IsDefault></member>`, xmlEsc(c.CertificateARN), c.IsDefault)
		}
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<DescribeListenerCertificatesResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><DescribeListenerCertificatesResult><Certificates>%s</Certificates></DescribeListenerCertificatesResult></DescribeListenerCertificatesResponse>`, outXML.String()))
		return true

	case "RemoveListenerCertificates":
		arn := f.Get("ListenerArn")
		s.tgMu.Lock()
		defer s.tgMu.Unlock()
		var ls Listener
		if ok, _ := s.store.Get(ctx, sid, "listener", arn, &ls); !ok || !ownsAccount(ls.AccountID, acct) || (reg != "" && ls.Region != "" && ls.Region != reg) {
			writeELBError(w, http.StatusBadRequest, "ListenerNotFound", "listener not found")
			return true
		}
		rem := map[string]bool{}
		for _, c := range parseListenerCerts(f) {
			rem[c.CertificateARN] = true
		}
		kept := make([]ListenerCertificate, 0, len(ls.Certificates))
		for _, ex := range ls.Certificates {
			if !rem[ex.CertificateARN] {
				kept = append(kept, ex)
			}
		}
		ls.Certificates = kept
		_ = s.store.Put(ctx, sid, acct, ls.Region, "listener", ls.ARN, ls)
		writeELBXML(w, http.StatusOK, `<RemoveListenerCertificatesResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><RemoveListenerCertificatesResult/></RemoveListenerCertificatesResponse>`)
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
		if sp := f.Get("SslPolicy"); sp != "" {
			ls.SslPolicy = sp
		}
		if ap := parseAlpnPolicy(f); ap != "" {
			ls.AlpnPolicy = ap
		}
		if certs := parseListenerCerts(f); len(certs) > 0 {
			ls.Certificates = certs
		}
		if f.Get("DefaultActions.member.1.Type") != "" {
			acts, errStatus, errCode, errMsg := s.parseActions(ctx, sid, acct, reg, f, "DefaultActions")
			if errCode != "" {
				writeELBError(w, errStatus, errCode, errMsg)
				return true
			}
			ls.DefaultActions = acts
		}
		if err := s.store.Put(ctx, sid, acct, ls.Region, "listener", ls.ARN, ls); err != nil {
			writeELBError(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		if s.nlb != nil {
			var lb LoadBalancer
			if foundLB, _ := s.store.Get(ctx, sid, "lb", ls.LoadBalancerARN, &lb); foundLB && isNLBTCPListener(lb.Type, ls.Protocol) {
				_, _ = s.nlb.StartListener(context.Background(), sid, lb.DNSName, ls.ARN, "127.0.0.1:0", ls.Port)
			} else {
				s.nlb.StopListener(sid, ls.ARN)
			}
		}
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<ModifyListenerResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><ModifyListenerResult><Listeners>%s</Listeners></ModifyListenerResult></ModifyListenerResponse>`, formatListenerXML(ls)))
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
		if conds := parseConditions(f, "Conditions"); len(conds) > 0 {
			rl.Conditions = conds
		}
		if f.Get("Actions.member.1.Type") != "" {
			acts, errStatus, errCode, errMsg := s.parseActions(ctx, sid, acct, reg, f, "Actions")
			if errCode != "" {
				writeELBError(w, errStatus, errCode, errMsg)
				return true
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

func parseListenerCerts(f url.Values) []ListenerCertificate {
	var out []ListenerCertificate
	for i := 1; i <= 10; i++ {
		arn := f.Get(fmt.Sprintf("Certificates.member.%d.CertificateArn", i))
		if arn == "" {
			break
		}
		isDef := strings.EqualFold(f.Get(fmt.Sprintf("Certificates.member.%d.IsDefault", i)), "true")
		out = append(out, ListenerCertificate{CertificateARN: arn, IsDefault: isDef})
	}
	return out
}

func parseAlpnPolicy(f url.Values) string {
	if v := f.Get("AlpnPolicy.PolicyName.member.1"); v != "" {
		return v
	}
	return f.Get("AlpnPolicy")
}

func (s *Service) validateTGOwnership(ctx context.Context, sid, acct, reg, tgARN string) (int, string, string) {
	var tg TargetGroup
	ok, err := s.store.Get(ctx, sid, "tg", tgARN, &tg)
	if err != nil {
		return http.StatusInternalServerError, "InternalFailure", err.Error()
	}
	if !ok || !ownsAccount(tg.AccountID, acct) || !sameRegion(tg.Region, reg) {
		return http.StatusBadRequest, "TargetGroupNotFound", "target group not found or unauthorized"
	}
	return 0, "", ""
}

func (s *Service) parseActions(ctx context.Context, sid, acct, reg string, f url.Values, prefix string) ([]ListenerAction, int, string, string) {
	var acts []ListenerAction
	for i := 1; i <= 5; i++ {
		base := fmt.Sprintf("%s.member.%d.", prefix, i)
		typ := f.Get(base + "Type")
		if typ == "" {
			break
		}
		tgARN := f.Get(base + "TargetGroupArn")
		if tgARN != "" {
			if st, code, msg := s.validateTGOwnership(ctx, sid, acct, reg, tgARN); code != "" {
				return nil, st, code, msg
			}
		}
		a := ListenerAction{
			Type:           typ,
			TargetGroupARN: tgARN,
			MessageBody:    f.Get(base + "FixedResponseConfig.MessageBody"),
			ContentType:    f.Get(base + "FixedResponseConfig.ContentType"),
		}
		if sc, err := strconv.Atoi(f.Get(base + "FixedResponseConfig.StatusCode")); err == nil {
			a.StatusCode = sc
		}
		// Weighted multi-TG ForwardConfig
		var tuples []TargetGroupTuple
		for j := 1; j <= 10; j++ {
			tBase := fmt.Sprintf("%sForwardConfig.TargetGroups.member.%d.", base, j)
			tARN := f.Get(tBase + "TargetGroupArn")
			if tARN == "" {
				break
			}
			if st, code, msg := s.validateTGOwnership(ctx, sid, acct, reg, tARN); code != "" {
				return nil, st, code, msg
			}
			w, _ := strconv.Atoi(f.Get(tBase + "Weight"))
			if w <= 0 {
				w = 1
			}
			tuples = append(tuples, TargetGroupTuple{TargetGroupARN: tARN, Weight: w})
		}
		stickEn := strings.EqualFold(f.Get(base+"ForwardConfig.TargetGroupStickinessConfig.Enabled"), "true")
		stickDur, _ := strconv.Atoi(f.Get(base + "ForwardConfig.TargetGroupStickinessConfig.DurationSeconds"))
		if len(tuples) > 0 || stickEn || stickDur > 0 {
			a.ForwardConfig = &ForwardConfig{
				TargetGroups:          tuples,
				StickinessEnabled:     stickEn,
				StickinessDurationSec: stickDur,
			}
			if a.TargetGroupARN == "" && len(tuples) > 0 {
				a.TargetGroupARN = tuples[0].TargetGroupARN
			}
		}
		// RedirectConfig
		if strings.EqualFold(typ, "redirect") || f.Get(base+"RedirectConfig.StatusCode") != "" {
			rc := &RedirectConfig{
				Protocol:   f.Get(base + "RedirectConfig.Protocol"),
				Host:       f.Get(base + "RedirectConfig.Host"),
				Port:       f.Get(base + "RedirectConfig.Port"),
				Path:       f.Get(base + "RedirectConfig.Path"),
				Query:      f.Get(base + "RedirectConfig.Query"),
				StatusCode: f.Get(base + "RedirectConfig.StatusCode"),
			}
			if err := validateRedirectConfig(rc); err != nil {
				return nil, http.StatusBadRequest, "ValidationError", err.Error()
			}
			a.RedirectConfig = rc
		}
		acts = append(acts, a)
	}
	return acts, 0, "", ""
}

func parseConditions(f url.Values, prefix string) []RuleCondition {
	var conds []RuleCondition
	for i := 1; i <= 10; i++ {
		base := fmt.Sprintf("%s.member.%d.", prefix, i)
		field := f.Get(base + "Field")
		if field == "" {
			break
		}
		c := RuleCondition{Field: field}
		readValues := func(vp string) {
			for j := 1; j <= 10; j++ {
				if v := f.Get(fmt.Sprintf("%sValues.member.%d", vp, j)); v != "" {
					c.Values = append(c.Values, v)
				}
			}
		}
		readValues(base)
		switch strings.ToLower(field) {
		case "path-pattern":
			readValues(base + "PathPatternConfig.")
		case "host-header":
			readValues(base + "HostHeaderConfig.")
		case "http-request-method":
			readValues(base + "HttpRequestMethodConfig.")
		case "http-header":
			c.HTTPHeaderName = f.Get(base + "HttpHeaderConfig.HttpHeaderName")
			readValues(base + "HttpHeaderConfig.")
		case "source-ip":
			readValues(base + "SourceIpConfig.")
		case "query-string":
			for j := 1; j <= 10; j++ {
				qp := fmt.Sprintf("%sQueryStringConfig.Values.member.%d.", base, j)
				k := f.Get(qp + "Key")
				v := f.Get(qp + "Value")
				if k == "" && v == "" {
					break
				}
				c.QueryString = append(c.QueryString, QueryStringPair{Key: k, Value: v})
			}
		}
		conds = append(conds, c)
	}
	return conds
}

func formatListenerXML(ls Listener) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<member><ListenerArn>%s</ListenerArn><LoadBalancerArn>%s</LoadBalancerArn><Port>%d</Port><Protocol>%s</Protocol>`,
		xmlEsc(ls.ARN), xmlEsc(ls.LoadBalancerARN), ls.Port, xmlEsc(ls.Protocol))
	if ls.SslPolicy != "" {
		fmt.Fprintf(&b, `<SslPolicy>%s</SslPolicy>`, xmlEsc(ls.SslPolicy))
	}
	if ls.AlpnPolicy != "" {
		fmt.Fprintf(&b, `<AlpnPolicy><PolicyName><member>%s</member></PolicyName></AlpnPolicy>`, xmlEsc(ls.AlpnPolicy))
	}
	if len(ls.Certificates) > 0 {
		b.WriteString(`<Certificates>`)
		for _, cert := range ls.Certificates {
			fmt.Fprintf(&b, `<member><CertificateArn>%s</CertificateArn>`, xmlEsc(cert.CertificateARN))
			if cert.IsDefault {
				b.WriteString(`<IsDefault>true</IsDefault>`)
			}
			b.WriteString(`</member>`)
		}
		b.WriteString(`</Certificates>`)
	}
	if len(ls.DefaultActions) > 0 {
		fmt.Fprintf(&b, `<DefaultActions>%s</DefaultActions>`, formatActionsXML(ls.DefaultActions))
	}
	b.WriteString(`</member>`)
	return b.String()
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
		if a.ForwardConfig != nil {
			b.WriteString("<ForwardConfig>")
			if len(a.ForwardConfig.TargetGroups) > 0 {
				b.WriteString("<TargetGroups>")
				for _, t := range a.ForwardConfig.TargetGroups {
					fmt.Fprintf(&b, "<member><TargetGroupArn>%s</TargetGroupArn><Weight>%d</Weight></member>", xmlEsc(t.TargetGroupARN), t.Weight)
				}
				b.WriteString("</TargetGroups>")
			}
			if a.ForwardConfig.StickinessEnabled {
				fmt.Fprintf(&b, "<TargetGroupStickinessConfig><Enabled>true</Enabled><DurationSeconds>%d</DurationSeconds></TargetGroupStickinessConfig>", a.ForwardConfig.StickinessDurationSec)
			}
			b.WriteString("</ForwardConfig>")
		}
		if a.StatusCode > 0 {
			ctXML := ""
			if a.ContentType != "" {
				ctXML = fmt.Sprintf("<ContentType>%s</ContentType>", xmlEsc(a.ContentType))
			}
			fmt.Fprintf(&b, "<FixedResponseConfig><StatusCode>%d</StatusCode>%s<MessageBody>%s</MessageBody></FixedResponseConfig>", a.StatusCode, ctXML, xmlEsc(a.MessageBody))
		}
		if a.RedirectConfig != nil {
			fmt.Fprintf(&b, "<RedirectConfig><Protocol>%s</Protocol><Host>%s</Host><Port>%s</Port><Path>%s</Path><Query>%s</Query><StatusCode>%s</StatusCode></RedirectConfig>",
				xmlEsc(a.RedirectConfig.Protocol), xmlEsc(a.RedirectConfig.Host), xmlEsc(a.RedirectConfig.Port),
				xmlEsc(a.RedirectConfig.Path), xmlEsc(a.RedirectConfig.Query), xmlEsc(a.RedirectConfig.StatusCode))
		}
		b.WriteString("</member>")
	}
	return b.String()
}

func formatConditionsXML(conds []RuleCondition) string {
	var b strings.Builder
	for _, c := range conds {
		fmt.Fprintf(&b, "<member><Field>%s</Field>", xmlEsc(c.Field))
		if len(c.Values) > 0 {
			b.WriteString("<Values>")
			for _, v := range c.Values {
				fmt.Fprintf(&b, "<member>%s</member>", xmlEsc(v))
			}
			b.WriteString("</Values>")
		}
		if c.HTTPHeaderName != "" {
			fmt.Fprintf(&b, "<HttpHeaderConfig><HttpHeaderName>%s</HttpHeaderName><Values>", xmlEsc(c.HTTPHeaderName))
			for _, v := range c.Values {
				fmt.Fprintf(&b, "<member>%s</member>", xmlEsc(v))
			}
			b.WriteString("</Values></HttpHeaderConfig>")
		}
		if len(c.QueryString) > 0 {
			b.WriteString("<QueryStringConfig><Values>")
			for _, q := range c.QueryString {
				fmt.Fprintf(&b, "<member><Key>%s</Key><Value>%s</Value></member>", xmlEsc(q.Key), xmlEsc(q.Value))
			}
			b.WriteString("</Values></QueryStringConfig>")
		}
		b.WriteString("</member>")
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
