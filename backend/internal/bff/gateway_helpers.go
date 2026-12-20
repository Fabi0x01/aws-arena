package bff

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/elbv2"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	orgsTargetPrefix = "AWSOrganizationsV20161128."
	ctEventsTarget   = "CloudTrail_20131101.LookupEvents"
	ecrTargetPrefix  = "AmazonEC2ContainerRegistry_V20150921."
	ecsTargetPrefix  = "AmazonEC2ContainerServiceV20141113."
)

func gwFormHeaders() map[string]string {
	return map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
}

func gwJSONHeaders(target string) map[string]string {
	return map[string]string{
		"Content-Type": "application/x-amz-json-1.1",
		"X-Amz-Target": target,
	}
}

func gwRESTJSONHeaders() map[string]string {
	return map[string]string{"Content-Type": "application/json"}
}

func (h *Handler) orgsCall(ctx context.Context, caller *sts.CallerIdentity, reg, op string, payload any) (int, string) {
	if payload == nil {
		payload = map[string]any{}
	}
	raw, _ := json.Marshal(payload)
	return h.callGateway(ctx, caller, reg, "organizations", http.MethodPost, "/", gwJSONHeaders(orgsTargetPrefix+op), raw)
}

func (h *Handler) ctCall(ctx context.Context, caller *sts.CallerIdentity, reg, path string, payload any) (int, string) {
	if payload == nil {
		payload = map[string]any{}
	}
	raw, _ := json.Marshal(payload)
	return h.callGateway(ctx, caller, reg, "controltower", http.MethodPost, path, gwRESTJSONHeaders(), raw)
}

func (h *Handler) ec2Call(ctx context.Context, caller *sts.CallerIdentity, reg, action string, extra url.Values) (int, string) {
	form := url.Values{}
	for k, vs := range extra {
		for _, v := range vs {
			form.Add(k, v)
		}
	}
	form.Set("Action", action)
	form.Set("Version", "2016-11-15")
	return h.callGateway(ctx, caller, reg, "ec2", http.MethodPost, "/", gwFormHeaders(), []byte(form.Encode()))
}

func (h *Handler) iamCall(ctx context.Context, caller *sts.CallerIdentity, reg, action string, extra url.Values) (int, string) {
	form := url.Values{}
	for k, vs := range extra {
		for _, v := range vs {
			form.Add(k, v)
		}
	}
	form.Set("Action", action)
	form.Set("Version", "2010-05-08")
	return h.callGateway(ctx, caller, reg, "iam", http.MethodPost, "/", gwFormHeaders(), []byte(form.Encode()))
}

func (h *Handler) elbCall(ctx context.Context, caller *sts.CallerIdentity, reg, action string) (int, string) {
	return h.elbCallForm(ctx, caller, reg, action, nil)
}

func (h *Handler) elbCallForm(ctx context.Context, caller *sts.CallerIdentity, reg, action string, extra url.Values) (int, string) {
	form := url.Values{}
	for k, vs := range extra {
		for _, v := range vs {
			form.Add(k, v)
		}
	}
	form.Set("Action", action)
	form.Set("Version", "2015-12-01")
	return h.callGateway(ctx, caller, reg, "elasticloadbalancing", http.MethodPost, "/", gwFormHeaders(), []byte(form.Encode()))
}

func (h *Handler) ecrCall(ctx context.Context, caller *sts.CallerIdentity, reg, op string, payload any) (int, string) {
	if payload == nil {
		payload = map[string]any{}
	}
	raw, _ := json.Marshal(payload)
	return h.callGateway(ctx, caller, reg, "ecr", http.MethodPost, "/", gwJSONHeaders(ecrTargetPrefix+op), raw)
}

func (h *Handler) ecsCall(ctx context.Context, caller *sts.CallerIdentity, reg, op string, payload any) (int, string) {
	if payload == nil {
		payload = map[string]any{}
	}
	raw, _ := json.Marshal(payload)
	return h.callGateway(ctx, caller, reg, "ecs", http.MethodPost, "/", gwJSONHeaders(ecsTargetPrefix+op), raw)
}

func isAWSErrorCode(body, errCode string) bool {
	if errCode == "" {
		return false
	}
	var parsed struct {
		Type    string `json:"__type"`
		Code    string `json:"Code"`
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(body), &parsed) == nil {
		return strings.Contains(parsed.Type, errCode) || strings.Contains(parsed.Code, errCode)
	}
	return strings.Contains(body, errCode)
}

func decodeIAMDoc(encoded string) (iam.PolicyDoc, bool) {
	if encoded == "" {
		return iam.PolicyDoc{}, false
	}
	decoded, err := url.QueryUnescape(encoded)
	if err != nil {
		decoded = encoded
	}
	var doc iam.PolicyDoc
	if err := json.Unmarshal([]byte(decoded), &doc); err != nil {
		return iam.PolicyDoc{}, false
	}
	return doc, true
}

func groupARNFor(acct, g string) string {
	if strings.HasPrefix(g, "arn:") {
		return g
	}
	return "arn:aws:iam::" + acct + ":group/" + g
}

func policyNameFromARN(arn string) string {
	if idx := strings.LastIndex(arn, "/"); idx >= 0 {
		return arn[idx+1:]
	}
	return arn
}

type xmlTagItem struct {
	Key   string `xml:"key"`
	Value string `xml:"value"`
}

func tagsMapFromEC2(items []xmlTagItem) map[string]string {
	if len(items) == 0 {
		return nil
	}
	m := make(map[string]string, len(items))
	for _, it := range items {
		if it.Key != "" {
			m[it.Key] = it.Value
		}
	}
	if len(m) == 0 {
		return nil
	}
	return m
}

type xmlIAMTag struct {
	Key   string `xml:"Key"`
	Value string `xml:"Value"`
}

func tagsMapFromIAM(items []xmlIAMTag) map[string]string {
	if len(items) == 0 {
		return nil
	}
	m := make(map[string]string, len(items))
	for _, it := range items {
		if it.Key != "" {
			m[it.Key] = it.Value
		}
	}
	if len(m) == 0 {
		return nil
	}
	return m
}

func parseEC2VPCs(body, reg string) []ec2cp.VPC {
	var resp struct {
		Items []struct {
			VpcID     string       `xml:"vpcId"`
			OwnerID   string       `xml:"ownerId"`
			State     string       `xml:"state"`
			CidrBlock string       `xml:"cidrBlock"`
			Tags      []xmlTagItem `xml:"tagSet>item"`
		} `xml:"vpcSet>item"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	out := make([]ec2cp.VPC, 0, len(resp.Items))
	for _, it := range resp.Items {
		out = append(out, ec2cp.VPC{
			ID:        it.VpcID,
			AccountID: it.OwnerID,
			Region:    reg,
			CidrBlock: it.CidrBlock,
			State:     it.State,
			Tags:      tagsMapFromEC2(it.Tags),
		})
	}
	return out
}

func parseEC2VPCAttributeBool(body, attrTag string) (bool, bool) {
	switch attrTag {
	case "enableDnsSupport":
		var resp struct {
			Val *bool `xml:"enableDnsSupport>value"`
		}
		if xml.Unmarshal([]byte(body), &resp) == nil && resp.Val != nil {
			return *resp.Val, true
		}
	case "enableDnsHostnames":
		var resp struct {
			Val *bool `xml:"enableDnsHostnames>value"`
		}
		if xml.Unmarshal([]byte(body), &resp) == nil && resp.Val != nil {
			return *resp.Val, true
		}
	}
	return false, false
}

func parseEC2Subnets(body, reg string) []ec2cp.Subnet {
	var resp struct {
		Items []struct {
			SubnetID            string       `xml:"subnetId"`
			OwnerID             string       `xml:"ownerId"`
			VpcID               string       `xml:"vpcId"`
			CidrBlock           string       `xml:"cidrBlock"`
			AvailabilityZone    string       `xml:"availabilityZone"`
			MapPublicIPOnLaunch bool         `xml:"mapPublicIpOnLaunch"`
			Tags                []xmlTagItem `xml:"tagSet>item"`
		} `xml:"subnetSet>item"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	out := make([]ec2cp.Subnet, 0, len(resp.Items))
	for _, it := range resp.Items {
		routerIP, dnsIP, _ := ec2cp.SubnetReservedIPs(it.CidrBlock)
		out = append(out, ec2cp.Subnet{
			ID:                  it.SubnetID,
			VpcID:               it.VpcID,
			AccountID:           it.OwnerID,
			Region:              reg,
			CidrBlock:           it.CidrBlock,
			AvailabilityZone:    it.AvailabilityZone,
			MapPublicIPOnLaunch: it.MapPublicIPOnLaunch,
			RouterIP:            routerIP,
			DNSIP:               dnsIP,
			Tags:                tagsMapFromEC2(it.Tags),
		})
	}
	return out
}

func parseEC2RouteTables(body, reg string) []ec2cp.RouteTable {
	var resp struct {
		Items []struct {
			RouteTableID string `xml:"routeTableId"`
			OwnerID      string `xml:"ownerId"`
			VpcID        string `xml:"vpcId"`
			Routes       []struct {
				DestinationCidrBlock   string `xml:"destinationCidrBlock"`
				DestinationPrefixList  string `xml:"destinationPrefixListId"`
				GatewayID              string `xml:"gatewayId"`
				NatGatewayID           string `xml:"natGatewayId"`
				VpcPeeringConnectionID string `xml:"vpcPeeringConnectionId"`
				VpcEndpointID          string `xml:"vpcEndpointId"`
				TransitGatewayID       string `xml:"transitGatewayId"`
			} `xml:"routeSet>item"`
			Assocs []struct {
				SubnetID string `xml:"subnetId"`
				Main     bool   `xml:"main"`
			} `xml:"associationSet>item"`
			Tags []xmlTagItem `xml:"tagSet>item"`
		} `xml:"routeTableSet>item"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	out := make([]ec2cp.RouteTable, 0, len(resp.Items))
	for _, it := range resp.Items {
		routes := make([]ec2cp.Route, 0, len(it.Routes))
		for _, rt := range it.Routes {
			routes = append(routes, ec2cp.Route{
				DestinationCidrBlock:   rt.DestinationCidrBlock,
				DestinationPrefixList:  rt.DestinationPrefixList,
				GatewayID:              rt.GatewayID,
				NatGatewayID:           rt.NatGatewayID,
				VpcPeeringConnectionID: rt.VpcPeeringConnectionID,
				VpcEndpointID:          rt.VpcEndpointID,
				TransitGatewayID:       rt.TransitGatewayID,
			})
		}
		var subIDs []string
		isMain := false
		for _, a := range it.Assocs {
			if a.Main {
				isMain = true
			}
			if a.SubnetID != "" {
				subIDs = append(subIDs, a.SubnetID)
			}
		}
		out = append(out, ec2cp.RouteTable{
			ID:        it.RouteTableID,
			VpcID:     it.VpcID,
			AccountID: it.OwnerID,
			Region:    reg,
			Routes:    routes,
			SubnetIDs: subIDs,
			IsMain:    isMain,
			Tags:      tagsMapFromEC2(it.Tags),
		})
	}
	return out
}

func parseEC2IGWs(body, reg string) []ec2cp.InternetGateway {
	var resp struct {
		Items []struct {
			ID          string `xml:"internetGatewayId"`
			OwnerID     string `xml:"ownerId"`
			Attachments []struct {
				VpcID string `xml:"vpcId"`
			} `xml:"attachmentSet>item"`
			Tags []xmlTagItem `xml:"tagSet>item"`
		} `xml:"internetGatewaySet>item"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	out := make([]ec2cp.InternetGateway, 0, len(resp.Items))
	for _, it := range resp.Items {
		vpcID := ""
		if len(it.Attachments) > 0 {
			vpcID = it.Attachments[0].VpcID
		}
		out = append(out, ec2cp.InternetGateway{
			ID:        it.ID,
			VpcID:     vpcID,
			AccountID: it.OwnerID,
			Region:    reg,
			Tags:      tagsMapFromEC2(it.Tags),
		})
	}
	return out
}

func parseEC2NATs(body, acct, reg string) []ec2cp.NatGateway {
	var resp struct {
		Items []struct {
			ID       string       `xml:"natGatewayId"`
			VpcID    string       `xml:"vpcId"`
			SubnetID string       `xml:"subnetId"`
			State    string       `xml:"state"`
			Tags     []xmlTagItem `xml:"tagSet>item"`
		} `xml:"natGatewaySet>item"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	out := make([]ec2cp.NatGateway, 0, len(resp.Items))
	for _, it := range resp.Items {
		out = append(out, ec2cp.NatGateway{
			ID:        it.ID,
			AccountID: acct,
			Region:    reg,
			VpcID:     it.VpcID,
			SubnetID:  it.SubnetID,
			State:     it.State,
			Tags:      tagsMapFromEC2(it.Tags),
		})
	}
	return out
}

func parseEC2EIPs(body, acct, reg string) []ec2cp.ElasticIP {
	var resp struct {
		Items []struct {
			AllocationID  string       `xml:"allocationId"`
			AssociationID string       `xml:"associationId"`
			PublicIP      string       `xml:"publicIp"`
			InstanceID    string       `xml:"instanceId"`
			Tags          []xmlTagItem `xml:"tagSet>item"`
		} `xml:"addressesSet>item"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	out := make([]ec2cp.ElasticIP, 0, len(resp.Items))
	for _, it := range resp.Items {
		out = append(out, ec2cp.ElasticIP{
			AllocationID:  it.AllocationID,
			AssociationID: it.AssociationID,
			PublicIP:      it.PublicIP,
			AccountID:     acct,
			Region:        reg,
			InstanceID:    it.InstanceID,
			Tags:          tagsMapFromEC2(it.Tags),
		})
	}
	return out
}

func parseEC2Peerings(body, acct, reg string) []ec2cp.VpcPeering {
	var resp struct {
		Items []struct {
			ID             string       `xml:"vpcPeeringConnectionId"`
			RequesterVpcID string       `xml:"requesterVpcInfo>vpcId"`
			AccepterVpcID  string       `xml:"accepterVpcInfo>vpcId"`
			Status         string       `xml:"status>code"`
			Tags           []xmlTagItem `xml:"tagSet>item"`
		} `xml:"vpcPeeringConnectionSet>item"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	out := make([]ec2cp.VpcPeering, 0, len(resp.Items))
	for _, it := range resp.Items {
		out = append(out, ec2cp.VpcPeering{
			ID:             it.ID,
			AccountID:      acct,
			Region:         reg,
			RequesterVpcID: it.RequesterVpcID,
			AccepterVpcID:  it.AccepterVpcID,
			Status:         it.Status,
			Tags:           tagsMapFromEC2(it.Tags),
		})
	}
	return out
}

type xmlSGRule struct {
	Protocol string `xml:"ipProtocol"`
	FromPort int    `xml:"fromPort"`
	ToPort   int    `xml:"toPort"`
	IPRanges []struct {
		CidrIP string `xml:"cidrIp"`
	} `xml:"ipRanges>item"`
	Groups []struct {
		GroupID string `xml:"groupId"`
	} `xml:"groups>item"`
}

func expandSGRules(raw []xmlSGRule) []ec2cp.SGRule {
	out := make([]ec2cp.SGRule, 0, len(raw))
	for _, r := range raw {
		if len(r.IPRanges) == 0 && len(r.Groups) == 0 {
			out = append(out, ec2cp.SGRule{Protocol: r.Protocol, FromPort: r.FromPort, ToPort: r.ToPort})
			continue
		}
		for _, ip := range r.IPRanges {
			out = append(out, ec2cp.SGRule{Protocol: r.Protocol, FromPort: r.FromPort, ToPort: r.ToPort, CidrIP: ip.CidrIP})
		}
		for _, g := range r.Groups {
			out = append(out, ec2cp.SGRule{Protocol: r.Protocol, FromPort: r.FromPort, ToPort: r.ToPort, SourceSecurityGroupID: g.GroupID})
		}
	}
	return out
}

func parseEC2SGs(body, reg string) []ec2cp.SecurityGroup {
	var resp struct {
		Items []struct {
			ID          string       `xml:"groupId"`
			OwnerID     string       `xml:"ownerId"`
			Name        string       `xml:"groupName"`
			VpcID       string       `xml:"vpcId"`
			Description string       `xml:"groupDescription"`
			Ingress     []xmlSGRule  `xml:"ipPermissions>item"`
			Egress      []xmlSGRule  `xml:"ipPermissionsEgress>item"`
			Tags        []xmlTagItem `xml:"tagSet>item"`
		} `xml:"securityGroupInfo>item"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	out := make([]ec2cp.SecurityGroup, 0, len(resp.Items))
	for _, it := range resp.Items {
		out = append(out, ec2cp.SecurityGroup{
			ID:          it.ID,
			VpcID:       it.VpcID,
			AccountID:   it.OwnerID,
			Region:      reg,
			Name:        it.Name,
			Description: it.Description,
			Ingress:     expandSGRules(it.Ingress),
			Egress:      expandSGRules(it.Egress),
			Tags:        tagsMapFromEC2(it.Tags),
		})
	}
	return out
}

func parseEC2NACLs(body, reg string) []ec2cp.NetworkAcl {
	var resp struct {
		Items []struct {
			ID        string `xml:"networkAclId"`
			OwnerID   string `xml:"ownerId"`
			VpcID     string `xml:"vpcId"`
			IsDefault bool   `xml:"default"`
			Entries   []struct {
				RuleNumber int    `xml:"ruleNumber"`
				Protocol   string `xml:"protocol"`
				Action     string `xml:"ruleAction"`
				Egress     bool   `xml:"egress"`
				CidrBlock  string `xml:"cidrBlock"`
				FromPort   int    `xml:"portRange>from"`
				ToPort     int    `xml:"portRange>to"`
			} `xml:"entrySet>item"`
			Assocs []struct {
				SubnetID string `xml:"subnetId"`
			} `xml:"associationSet>item"`
			Tags []xmlTagItem `xml:"tagSet>item"`
		} `xml:"networkAclSet>item"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	out := make([]ec2cp.NetworkAcl, 0, len(resp.Items))
	for _, it := range resp.Items {
		entries := make([]ec2cp.NACLEntry, 0, len(it.Entries))
		for _, e := range it.Entries {
			entries = append(entries, ec2cp.NACLEntry{
				RuleNumber: e.RuleNumber,
				Protocol:   e.Protocol,
				Action:     e.Action,
				Egress:     e.Egress,
				CidrBlock:  e.CidrBlock,
				FromPort:   e.FromPort,
				ToPort:     e.ToPort,
			})
		}
		var subIDs []string
		for _, a := range it.Assocs {
			if a.SubnetID != "" {
				subIDs = append(subIDs, a.SubnetID)
			}
		}
		out = append(out, ec2cp.NetworkAcl{
			ID:        it.ID,
			VpcID:     it.VpcID,
			AccountID: it.OwnerID,
			Region:    reg,
			Entries:   entries,
			SubnetIDs: subIDs,
			IsDefault: it.IsDefault,
			Tags:      tagsMapFromEC2(it.Tags),
		})
	}
	return out
}

func parseEC2VPCEs(body, acct, reg string) []ec2cp.VpcEndpoint {
	var resp struct {
		Items []struct {
			ID                string   `xml:"vpcEndpointId"`
			VpcID             string   `xml:"vpcId"`
			Type              string   `xml:"vpcEndpointType"`
			ServiceName       string   `xml:"serviceName"`
			State             string   `xml:"state"`
			PrivateDNSEnabled bool     `xml:"privateDnsEnabled"`
			ENIIP             string   `xml:"eniIp"`
			PolicyDocument    string   `xml:"policyDocument"`
			SubnetIDs         []string `xml:"subnetIdSet>item"`
			RouteTableIDs     []string `xml:"routeTableIdSet>item"`
			Groups            []struct {
				GroupID string `xml:"groupId"`
			} `xml:"groupSet>item"`
			Tags []xmlTagItem `xml:"tagSet>item"`
		} `xml:"vpcEndpointSet>item"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	out := make([]ec2cp.VpcEndpoint, 0, len(resp.Items))
	for _, it := range resp.Items {
		var sgIDs []string
		for _, g := range it.Groups {
			if g.GroupID != "" {
				sgIDs = append(sgIDs, g.GroupID)
			}
		}
		out = append(out, ec2cp.VpcEndpoint{
			ID:                it.ID,
			VpcID:             it.VpcID,
			AccountID:         acct,
			Region:            reg,
			ServiceName:       it.ServiceName,
			Type:              it.Type,
			SubnetIDs:         it.SubnetIDs,
			RouteTableIDs:     it.RouteTableIDs,
			SecurityGroupIDs:  sgIDs,
			PrivateDNSEnabled: it.PrivateDNSEnabled,
			ENIIP:             it.ENIIP,
			PolicyDocument:    it.PolicyDocument,
			State:             it.State,
			Tags:              tagsMapFromEC2(it.Tags),
		})
	}
	return out
}

func parseEC2FlowLogs(body, acct, reg string) []ec2cp.FlowLog {
	var resp struct {
		Items []struct {
			ID                 string       `xml:"flowLogId"`
			Status             string       `xml:"flowLogStatus"`
			ResourceID         string       `xml:"resourceId"`
			TrafficType        string       `xml:"trafficType"`
			LogDestinationType string       `xml:"logDestinationType"`
			LogGroupName       string       `xml:"logGroupName"`
			LogDestination     string       `xml:"logDestination"`
			CreatedAt          string       `xml:"creationTime"`
			Tags               []xmlTagItem `xml:"tagSet>item"`
		} `xml:"flowLogSet>item"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	out := make([]ec2cp.FlowLog, 0, len(resp.Items))
	for _, it := range resp.Items {
		out = append(out, ec2cp.FlowLog{
			ID:                 it.ID,
			AccountID:          acct,
			Region:             reg,
			ResourceID:         it.ResourceID,
			TrafficType:        it.TrafficType,
			LogDestinationType: it.LogDestinationType,
			LogGroupName:       it.LogGroupName,
			LogDestination:     it.LogDestination,
			Status:             it.Status,
			CreatedAt:          it.CreatedAt,
			Tags:               tagsMapFromEC2(it.Tags),
		})
	}
	return out
}

func parseEC2Instances(body, acct, reg string) []ec2cp.Instance {
	var resp struct {
		Reservations []struct {
			Instances []struct {
				ID                    string `xml:"instanceId"`
				ImageID               string `xml:"imageId"`
				InstanceType          string `xml:"instanceType"`
				KeyName               string `xml:"keyName"`
				LaunchTime            string `xml:"launchTime"`
				VpcID                 string `xml:"vpcId"`
				SubnetID              string `xml:"subnetId"`
				AvailabilityZone      string `xml:"placement>availabilityZone"`
				PrivateIP             string `xml:"privateIpAddress"`
				PublicIP              string `xml:"ipAddress"`
				State                 string `xml:"instanceState>name"`
				IamInstanceProfileARN string `xml:"iamInstanceProfile>arn"`
				HttpTokens            string `xml:"metadataOptions>httpTokens"`
				Groups                []struct {
					GroupID string `xml:"groupId"`
				} `xml:"groupSet>item"`
				Tags []xmlTagItem `xml:"tagSet>item"`
			} `xml:"instancesSet>item"`
		} `xml:"reservationSet>item"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	out := make([]ec2cp.Instance, 0)
	for _, res := range resp.Reservations {
		for _, it := range res.Instances {
			sgs := make([]string, 0, len(it.Groups))
			for _, g := range it.Groups {
				if g.GroupID != "" {
					sgs = append(sgs, g.GroupID)
				}
			}
			out = append(out, ec2cp.Instance{
				ID:                    it.ID,
				AccountID:             acct,
				Region:                reg,
				VpcID:                 it.VpcID,
				SubnetID:              it.SubnetID,
				AvailabilityZone:      it.AvailabilityZone,
				ImageID:               it.ImageID,
				InstanceType:          it.InstanceType,
				KeyName:               it.KeyName,
				PrivateIP:             it.PrivateIP,
				PublicIP:              it.PublicIP,
				SecurityGroupIDs:      sgs,
				IamInstanceProfileARN: it.IamInstanceProfileARN,
				HttpTokens:            it.HttpTokens,
				State:                 it.State,
				LaunchTime:            it.LaunchTime,
				Tags:                  tagsMapFromEC2(it.Tags),
			})
		}
	}
	return out
}

func parseEC2KeyPairs(body, acct, reg string) []ec2cp.KeyPair {
	var resp struct {
		Items []struct {
			ID          string       `xml:"keyPairId"`
			Name        string       `xml:"keyName"`
			Fingerprint string       `xml:"keyFingerprint"`
			KeyType     string       `xml:"keyType"`
			Tags        []xmlTagItem `xml:"tagSet>item"`
		} `xml:"keySet>item"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	out := make([]ec2cp.KeyPair, 0, len(resp.Items))
	for _, it := range resp.Items {
		out = append(out, ec2cp.KeyPair{
			ID:          it.ID,
			AccountID:   acct,
			Region:      reg,
			Name:        it.Name,
			KeyType:     it.KeyType,
			Fingerprint: it.Fingerprint,
			Tags:        tagsMapFromEC2(it.Tags),
		})
	}
	return out
}

func parseEC2Images(body, acct, reg string) []ec2cp.Image {
	var resp struct {
		Items []struct {
			ID           string       `xml:"imageId"`
			Name         string       `xml:"name"`
			Description  string       `xml:"description"`
			State        string       `xml:"imageState"`
			Architecture string       `xml:"architecture"`
			OwnerID      string       `xml:"imageOwnerId"`
			CreatedAt    string       `xml:"creationDate"`
			Tags         []xmlTagItem `xml:"tagSet>item"`
		} `xml:"imagesSet>item"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	out := make([]ec2cp.Image, 0, len(resp.Items))
	for _, it := range resp.Items {
		imgAcct := it.OwnerID
		if imgAcct == "" {
			imgAcct = acct
		}
		out = append(out, ec2cp.Image{
			ID:           it.ID,
			AccountID:    imgAcct,
			Region:       reg,
			Name:         it.Name,
			Description:  it.Description,
			State:        it.State,
			Architecture: it.Architecture,
			OwnerID:      it.OwnerID,
			BuiltIn:      it.OwnerID == "amazon",
			CreatedAt:    it.CreatedAt,
			Tags:         tagsMapFromEC2(it.Tags),
		})
	}
	return out
}

func parseEC2AZs(body string) []string {
	var resp struct {
		Items []struct {
			ZoneName string `xml:"zoneName"`
		} `xml:"availabilityZoneInfo>item"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	out := make([]string, 0, len(resp.Items))
	for _, it := range resp.Items {
		if it.ZoneName != "" {
			out = append(out, it.ZoneName)
		}
	}
	return out
}

func parseEC2Volumes(body, acct, reg string) []ec2cp.Volume {
	var resp struct {
		Items []struct {
			ID               string `xml:"volumeId"`
			SizeGB           int    `xml:"size"`
			VolumeType       string `xml:"volumeType"`
			Iops             int    `xml:"iops"`
			AvailabilityZone string `xml:"availabilityZone"`
			State            string `xml:"status"`
			Encrypted        bool   `xml:"encrypted"`
			KmsKeyID         string `xml:"kmsKeyId"`
			Attachments      []struct {
				InstanceID string `xml:"instanceId"`
				Device     string `xml:"device"`
			} `xml:"attachmentSet>item"`
			Tags []xmlTagItem `xml:"tagSet>item"`
		} `xml:"volumeSet>item"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	out := make([]ec2cp.Volume, 0, len(resp.Items))
	for _, it := range resp.Items {
		instID, dev := "", ""
		if len(it.Attachments) > 0 {
			instID = it.Attachments[0].InstanceID
			dev = it.Attachments[0].Device
		}
		out = append(out, ec2cp.Volume{
			ID:               it.ID,
			AccountID:        acct,
			Region:           reg,
			AvailabilityZone: it.AvailabilityZone,
			SizeGB:           it.SizeGB,
			VolumeType:       it.VolumeType,
			Iops:             it.Iops,
			Encrypted:        it.Encrypted,
			KmsKeyID:         it.KmsKeyID,
			State:            it.State,
			InstanceID:       instID,
			Device:           dev,
			Tags:             tagsMapFromEC2(it.Tags),
		})
	}
	return out
}

func parseEC2Snapshots(body, acct, reg string) []ec2cp.Snapshot {
	var resp struct {
		Items []struct {
			ID          string       `xml:"snapshotId"`
			VolumeID    string       `xml:"volumeId"`
			SizeGB      int          `xml:"volumeSize"`
			State       string       `xml:"status"`
			Encrypted   bool         `xml:"encrypted"`
			Description string       `xml:"description"`
			Tags        []xmlTagItem `xml:"tagSet>item"`
		} `xml:"snapshotSet>item"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	out := make([]ec2cp.Snapshot, 0, len(resp.Items))
	for _, it := range resp.Items {
		out = append(out, ec2cp.Snapshot{
			ID:          it.ID,
			VolumeID:    it.VolumeID,
			AccountID:   acct,
			Region:      reg,
			SizeGB:      it.SizeGB,
			Encrypted:   it.Encrypted,
			Description: it.Description,
			State:       it.State,
			Tags:        tagsMapFromEC2(it.Tags),
		})
	}
	return out
}

func parseIAMAuthDetails(body, acct string) (users, groups, roles []iam.Principal, policies []iam.ManagedPolicy) {
	type inlinePol struct {
		Name string `xml:"PolicyName"`
		Doc  string `xml:"PolicyDocument"`
	}
	type attachedPol struct {
		ARN string `xml:"PolicyArn"`
	}
	type accessKey struct {
		ID        string `xml:"AccessKeyId"`
		Status    string `xml:"Status"`
		CreatedAt string `xml:"CreateDate"`
	}
	var resp struct {
		Users []struct {
			UserName string        `xml:"UserName"`
			ARN      string        `xml:"Arn"`
			Groups   []string      `xml:"GroupList>member"`
			Inline   []inlinePol   `xml:"UserPolicyList>member"`
			Attached []attachedPol `xml:"AttachedManagedPolicies>member"`
			Boundary string        `xml:"PermissionsBoundary>PermissionsBoundaryArn"`
			Keys     []accessKey   `xml:"AccessKeyMetadata>member"`
			Tags     []xmlIAMTag   `xml:"Tags>member"`
		} `xml:"GetAccountAuthorizationDetailsResult>UserDetailList>member"`
		Groups []struct {
			GroupName string        `xml:"GroupName"`
			ARN       string        `xml:"Arn"`
			Inline    []inlinePol   `xml:"GroupPolicyList>member"`
			Attached  []attachedPol `xml:"AttachedManagedPolicies>member"`
		} `xml:"GetAccountAuthorizationDetailsResult>GroupDetailList>member"`
		Roles []struct {
			RoleName string        `xml:"RoleName"`
			ARN      string        `xml:"Arn"`
			Trust    string        `xml:"AssumeRolePolicyDocument"`
			Inline   []inlinePol   `xml:"RolePolicyList>member"`
			Attached []attachedPol `xml:"AttachedManagedPolicies>member"`
			Boundary string        `xml:"PermissionsBoundary>PermissionsBoundaryArn"`
			Tags     []xmlIAMTag   `xml:"Tags>member"`
		} `xml:"GetAccountAuthorizationDetailsResult>RoleDetailList>member"`
		Policies []struct {
			Name       string `xml:"PolicyName"`
			ARN        string `xml:"Arn"`
			DefaultVer string `xml:"DefaultVersionId"`
			Versions   []struct {
				VersionID string `xml:"VersionId"`
				IsDefault bool   `xml:"IsDefaultVersion"`
				Doc       string `xml:"Document"`
			} `xml:"PolicyVersionList>member"`
		} `xml:"GetAccountAuthorizationDetailsResult>Policies>member"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)

	toInlineMap := func(list []inlinePol) map[string]iam.PolicyDoc {
		if len(list) == 0 {
			return nil
		}
		m := make(map[string]iam.PolicyDoc, len(list))
		for _, it := range list {
			if doc, ok := decodeIAMDoc(it.Doc); ok {
				m[it.Name] = doc
			}
		}
		return m
	}
	toAttached := func(list []attachedPol) []string {
		if len(list) == 0 {
			return nil
		}
		out := make([]string, 0, len(list))
		for _, it := range list {
			if it.ARN != "" {
				out = append(out, it.ARN)
			}
		}
		return out
	}

	users = make([]iam.Principal, 0, len(resp.Users))
	for _, u := range resp.Users {
		grps := make([]string, 0, len(u.Groups))
		for _, g := range u.Groups {
			if g != "" {
				grps = append(grps, groupARNFor(acct, g))
			}
		}
		keys := make([]iam.AccessKeyMeta, 0, len(u.Keys))
		for _, k := range u.Keys {
			keys = append(keys, iam.AccessKeyMeta{AccessKeyID: k.ID, Status: k.Status, CreatedAt: k.CreatedAt})
		}
		users = append(users, iam.Principal{
			ARN:                 u.ARN,
			AccountID:           acct,
			Kind:                "user",
			Name:                u.UserName,
			InlinePolicies:      toInlineMap(u.Inline),
			AttachedPolicies:    toAttached(u.Attached),
			PermissionsBoundary: u.Boundary,
			Groups:              grps,
			Tags:                tagsMapFromIAM(u.Tags),
			AccessKeys:          keys,
		})
	}
	groups = make([]iam.Principal, 0, len(resp.Groups))
	for _, g := range resp.Groups {
		groups = append(groups, iam.Principal{
			ARN:              g.ARN,
			AccountID:        acct,
			Kind:             "group",
			Name:             g.GroupName,
			InlinePolicies:   toInlineMap(g.Inline),
			AttachedPolicies: toAttached(g.Attached),
		})
	}
	roles = make([]iam.Principal, 0, len(resp.Roles))
	for _, r := range resp.Roles {
		var trust *iam.PolicyDoc
		if doc, ok := decodeIAMDoc(r.Trust); ok {
			trust = &doc
		}
		roles = append(roles, iam.Principal{
			ARN:                 r.ARN,
			AccountID:           acct,
			Kind:                "role",
			Name:                r.RoleName,
			TrustPolicy:         trust,
			InlinePolicies:      toInlineMap(r.Inline),
			AttachedPolicies:    toAttached(r.Attached),
			PermissionsBoundary: r.Boundary,
			Tags:                tagsMapFromIAM(r.Tags),
		})
	}
	policies = make([]iam.ManagedPolicy, 0, len(resp.Policies))
	for _, p := range resp.Policies {
		var doc iam.PolicyDoc
		for _, v := range p.Versions {
			if v.IsDefault || (p.DefaultVer != "" && v.VersionID == p.DefaultVer) {
				if d, ok := decodeIAMDoc(v.Doc); ok {
					doc = d
					break
				}
			}
		}
		if len(doc.Statement) == 0 && len(p.Versions) > 0 {
			if d, ok := decodeIAMDoc(p.Versions[0].Doc); ok {
				doc = d
			}
		}
		policies = append(policies, iam.ManagedPolicy{
			ARN:       p.ARN,
			AccountID: acct,
			Name:      p.Name,
			Document:  doc,
		})
	}
	return users, groups, roles, policies
}

func parseIAMAccountSummary(body string) map[string]int {
	var resp struct {
		Entries []struct {
			Key   string `xml:"key"`
			Value int    `xml:"value"`
		} `xml:"GetAccountSummaryResult>SummaryMap>entry"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	out := make(map[string]int, len(resp.Entries))
	for _, e := range resp.Entries {
		out[e.Key] = e.Value
	}
	return out
}

func parseIAMInstanceProfiles(body, acct string) []iam.Principal {
	var resp struct {
		Items []struct {
			Name  string `xml:"InstanceProfileName"`
			ARN   string `xml:"Arn"`
			Roles []struct {
				ARN string `xml:"Arn"`
			} `xml:"Roles>member"`
		} `xml:"ListInstanceProfilesResult>InstanceProfiles>member"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	out := make([]iam.Principal, 0, len(resp.Items))
	for _, it := range resp.Items {
		roles := make([]string, 0, len(it.Roles))
		for _, r := range it.Roles {
			if r.ARN != "" {
				roles = append(roles, r.ARN)
			}
		}
		out = append(out, iam.Principal{
			ARN:       it.ARN,
			AccountID: acct,
			Kind:      "instance-profile",
			Name:      it.Name,
			Roles:     roles,
		})
	}
	return out
}

func parseIAMOIDCArnList(body string) []string {
	var resp struct {
		Items []struct {
			ARN string `xml:"Arn"`
		} `xml:"ListOpenIDConnectProvidersResult>OpenIDConnectProviderList>member"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	out := make([]string, 0, len(resp.Items))
	for _, it := range resp.Items {
		if it.ARN != "" {
			out = append(out, it.ARN)
		}
	}
	return out
}

func parseIAMOIDCProvider(body, arn, acct string) iam.Principal {
	var resp struct {
		URL            string   `xml:"GetOpenIDConnectProviderResult>Url"`
		ClientIDList   []string `xml:"GetOpenIDConnectProviderResult>ClientIDList>member"`
		ThumbprintList []string `xml:"GetOpenIDConnectProviderResult>ThumbprintList>member"`
		CreateDate     string   `xml:"GetOpenIDConnectProviderResult>CreateDate"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	return iam.Principal{
		ARN:       arn,
		AccountID: acct,
		Kind:      "oidc-provider",
		Name:      policyNameFromARN(arn),
		OIDC: &iam.OIDCProviderData{
			URL:            resp.URL,
			ClientIDList:   resp.ClientIDList,
			ThumbprintList: resp.ThumbprintList,
			CreatedAt:      resp.CreateDate,
		},
	}
}

func parseIAMGetPolicy(body, acct string) (iam.ManagedPolicy, string) {
	var resp struct {
		Name       string `xml:"GetPolicyResult>Policy>PolicyName"`
		ARN        string `xml:"GetPolicyResult>Policy>Arn"`
		DefaultVer string `xml:"GetPolicyResult>Policy>DefaultVersionId"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	return iam.ManagedPolicy{ARN: resp.ARN, AccountID: acct, Name: resp.Name}, resp.DefaultVer
}

func parseIAMPolicyVersions(body string) []iam.PolicyVersion {
	var resp struct {
		Items []struct {
			VersionID string `xml:"VersionId"`
			IsDefault bool   `xml:"IsDefaultVersion"`
			CreatedAt string `xml:"CreateDate"`
		} `xml:"ListPolicyVersionsResult>Versions>member"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	out := make([]iam.PolicyVersion, 0, len(resp.Items))
	for _, it := range resp.Items {
		out = append(out, iam.PolicyVersion{
			VersionID: it.VersionID,
			IsDefault: it.IsDefault,
			CreatedAt: it.CreatedAt,
		})
	}
	return out
}

func parseIAMGetPolicyVersion(body string) (iam.PolicyDoc, bool) {
	var resp struct {
		Document string `xml:"GetPolicyVersionResult>PolicyVersion>Document"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	return decodeIAMDoc(resp.Document)
}

func parseIAMEntitiesForPolicy(body, acct string) (users, groups, roles []iam.Principal) {
	var resp struct {
		Users []struct {
			Name string `xml:"UserName"`
		} `xml:"ListEntitiesForPolicyResult>PolicyUsers>member"`
		Groups []struct {
			Name string `xml:"GroupName"`
		} `xml:"ListEntitiesForPolicyResult>PolicyGroups>member"`
		Roles []struct {
			Name string `xml:"RoleName"`
		} `xml:"ListEntitiesForPolicyResult>PolicyRoles>member"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	users = make([]iam.Principal, 0, len(resp.Users))
	for _, u := range resp.Users {
		users = append(users, iam.Principal{ARN: "arn:aws:iam::" + acct + ":user/" + u.Name, AccountID: acct, Kind: "user", Name: u.Name})
	}
	groups = make([]iam.Principal, 0, len(resp.Groups))
	for _, g := range resp.Groups {
		groups = append(groups, iam.Principal{ARN: "arn:aws:iam::" + acct + ":group/" + g.Name, AccountID: acct, Kind: "group", Name: g.Name})
	}
	roles = make([]iam.Principal, 0, len(resp.Roles))
	for _, r := range resp.Roles {
		roles = append(roles, iam.Principal{ARN: "arn:aws:iam::" + acct + ":role/" + r.Name, AccountID: acct, Kind: "role", Name: r.Name})
	}
	return users, groups, roles
}

func parseELBLoadBalancers(body, reg string) []elbv2.LoadBalancer {
	var resp struct {
		Items []struct {
			ARN               string `xml:"LoadBalancerArn"`
			DNSName           string `xml:"DNSName"`
			Name              string `xml:"LoadBalancerName"`
			Scheme            string `xml:"Scheme"`
			VpcID             string `xml:"VpcId"`
			Type              string `xml:"Type"`
			State             string `xml:"State>Code"`
			AvailabilityZones []struct {
				SubnetID string `xml:"SubnetId"`
			} `xml:"AvailabilityZones>member"`
			SecurityGroups []string `xml:"SecurityGroups>member"`
		} `xml:"DescribeLoadBalancersResult>LoadBalancers>member"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	out := make([]elbv2.LoadBalancer, 0, len(resp.Items))
	for _, it := range resp.Items {
		var subIDs []string
		for _, az := range it.AvailabilityZones {
			if az.SubnetID != "" {
				subIDs = append(subIDs, az.SubnetID)
			}
		}
		var sgIDs []string
		for _, sg := range it.SecurityGroups {
			if sg != "" {
				sgIDs = append(sgIDs, sg)
			}
		}
		out = append(out, elbv2.LoadBalancer{
			ARN:              it.ARN,
			DNSName:          it.DNSName,
			Name:             it.Name,
			Scheme:           it.Scheme,
			VpcID:            it.VpcID,
			SubnetIDs:        subIDs,
			SecurityGroupIDs: sgIDs,
			Type:             it.Type,
			State:            it.State,
			Region:           reg,
		})
	}
	return out
}

func parseELBTargetGroups(body, reg string) []elbv2.TargetGroup {
	var resp struct {
		Items []struct {
			ARN                        string `xml:"TargetGroupArn"`
			Name                       string `xml:"TargetGroupName"`
			Protocol                   string `xml:"Protocol"`
			Port                       int    `xml:"Port"`
			VpcID                      string `xml:"VpcId"`
			TargetType                 string `xml:"TargetType"`
			HealthCheckPath            string `xml:"HealthCheckPath"`
			HealthCheckPort            string `xml:"HealthCheckPort"`
			HealthCheckIntervalSeconds int    `xml:"HealthCheckIntervalSeconds"`
			HealthCheckTimeoutSeconds  int    `xml:"HealthCheckTimeoutSeconds"`
			HealthyThresholdCount      int    `xml:"HealthyThresholdCount"`
			UnhealthyThresholdCount    int    `xml:"UnhealthyThresholdCount"`
			MatcherHTTPCode            string `xml:"Matcher>HttpCode"`
		} `xml:"DescribeTargetGroupsResult>TargetGroups>member"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	out := make([]elbv2.TargetGroup, 0, len(resp.Items))
	for _, it := range resp.Items {
		hcPort, _ := strconv.Atoi(strings.TrimSpace(it.HealthCheckPort))
		out = append(out, elbv2.TargetGroup{
			ARN:                        it.ARN,
			Name:                       it.Name,
			Protocol:                   it.Protocol,
			Port:                       it.Port,
			VpcID:                      it.VpcID,
			TargetType:                 it.TargetType,
			HealthCheckPath:            it.HealthCheckPath,
			HealthCheckPort:            hcPort,
			HealthCheckIntervalSeconds: it.HealthCheckIntervalSeconds,
			HealthCheckTimeoutSeconds:  it.HealthCheckTimeoutSeconds,
			HealthyThresholdCount:      it.HealthyThresholdCount,
			UnhealthyThresholdCount:    it.UnhealthyThresholdCount,
			MatcherHTTPCode:            it.MatcherHTTPCode,
			Region:                     reg,
		})
	}
	return out
}

func parseELBAttributes(body string) map[string]string {
	var resp struct {
		LBAttrs []struct {
			Key   string `xml:"Key"`
			Value string `xml:"Value"`
		} `xml:"DescribeLoadBalancerAttributesResult>Attributes>member"`
		TGAttrs []struct {
			Key   string `xml:"Key"`
			Value string `xml:"Value"`
		} `xml:"DescribeTargetGroupAttributesResult>Attributes>member"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	items := resp.LBAttrs
	if len(items) == 0 {
		items = resp.TGAttrs
	}
	if len(items) == 0 {
		return nil
	}
	out := make(map[string]string, len(items))
	for _, it := range items {
		if it.Key != "" {
			out[it.Key] = it.Value
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func parseELBTags(body string) map[string]map[string]string {
	var resp struct {
		Items []struct {
			ResourceARN string `xml:"ResourceArn"`
			Tags        []struct {
				Key   string `xml:"Key"`
				Value string `xml:"Value"`
			} `xml:"Tags>member"`
		} `xml:"DescribeTagsResult>TagDescriptions>member"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	out := make(map[string]map[string]string, len(resp.Items))
	for _, it := range resp.Items {
		if it.ResourceARN == "" || len(it.Tags) == 0 {
			continue
		}
		tm := make(map[string]string, len(it.Tags))
		for _, t := range it.Tags {
			if t.Key != "" {
				tm[t.Key] = t.Value
			}
		}
		if len(tm) > 0 {
			out[it.ResourceARN] = tm
		}
	}
	return out
}

type xmlELBAction struct {
	Type           string `xml:"Type"`
	TargetGroupARN string `xml:"TargetGroupArn"`
	ForwardConfig  *struct {
		TargetGroups []struct {
			TargetGroupARN string `xml:"TargetGroupArn"`
			Weight         int    `xml:"Weight"`
		} `xml:"TargetGroups>member"`
		Stickiness struct {
			Enabled         bool `xml:"Enabled"`
			DurationSeconds int  `xml:"DurationSeconds"`
		} `xml:"TargetGroupStickinessConfig"`
	} `xml:"ForwardConfig"`
	FixedResponseConfig *struct {
		StatusCode  int    `xml:"StatusCode"`
		ContentType string `xml:"ContentType"`
		MessageBody string `xml:"MessageBody"`
	} `xml:"FixedResponseConfig"`
	RedirectConfig *struct {
		Protocol   string `xml:"Protocol"`
		Host       string `xml:"Host"`
		Port       string `xml:"Port"`
		Path       string `xml:"Path"`
		Query      string `xml:"Query"`
		StatusCode string `xml:"StatusCode"`
	} `xml:"RedirectConfig"`
}

func convertELBActions(raw []xmlELBAction) []elbv2.ListenerAction {
	out := make([]elbv2.ListenerAction, 0, len(raw))
	for _, a := range raw {
		act := elbv2.ListenerAction{
			Type:           a.Type,
			TargetGroupARN: a.TargetGroupARN,
		}
		if a.ForwardConfig != nil {
			fc := &elbv2.ForwardConfig{
				StickinessEnabled:     a.ForwardConfig.Stickiness.Enabled,
				StickinessDurationSec: a.ForwardConfig.Stickiness.DurationSeconds,
			}
			for _, t := range a.ForwardConfig.TargetGroups {
				fc.TargetGroups = append(fc.TargetGroups, elbv2.TargetGroupTuple{
					TargetGroupARN: t.TargetGroupARN,
					Weight:         t.Weight,
				})
			}
			act.ForwardConfig = fc
		}
		if a.FixedResponseConfig != nil {
			act.StatusCode = a.FixedResponseConfig.StatusCode
			act.ContentType = a.FixedResponseConfig.ContentType
			act.MessageBody = a.FixedResponseConfig.MessageBody
		}
		if a.RedirectConfig != nil {
			act.RedirectConfig = &elbv2.RedirectConfig{
				Protocol:   a.RedirectConfig.Protocol,
				Host:       a.RedirectConfig.Host,
				Port:       a.RedirectConfig.Port,
				Path:       a.RedirectConfig.Path,
				Query:      a.RedirectConfig.Query,
				StatusCode: a.RedirectConfig.StatusCode,
			}
		}
		out = append(out, act)
	}
	return out
}

func parseELBListeners(body, reg string) []elbv2.Listener {
	var resp struct {
		Items []struct {
			ARN             string   `xml:"ListenerArn"`
			LoadBalancerARN string   `xml:"LoadBalancerArn"`
			Port            int      `xml:"Port"`
			Protocol        string   `xml:"Protocol"`
			SslPolicy       string   `xml:"SslPolicy"`
			AlpnPolicies    []string `xml:"AlpnPolicy>PolicyName>member"`
			Certificates    []struct {
				CertificateARN string `xml:"CertificateArn"`
				IsDefault      bool   `xml:"IsDefault"`
			} `xml:"Certificates>member"`
			DefaultActions []xmlELBAction `xml:"DefaultActions>member"`
		} `xml:"DescribeListenersResult>Listeners>member"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	out := make([]elbv2.Listener, 0, len(resp.Items))
	for _, it := range resp.Items {
		var alpn string
		if len(it.AlpnPolicies) > 0 {
			alpn = it.AlpnPolicies[0]
		}
		var certs []elbv2.ListenerCertificate
		for _, c := range it.Certificates {
			certs = append(certs, elbv2.ListenerCertificate{
				CertificateARN: c.CertificateARN,
				IsDefault:      c.IsDefault,
			})
		}
		out = append(out, elbv2.Listener{
			ARN:             it.ARN,
			LoadBalancerARN: it.LoadBalancerARN,
			Region:          reg,
			Protocol:        it.Protocol,
			Port:            it.Port,
			SslPolicy:       it.SslPolicy,
			AlpnPolicy:      alpn,
			Certificates:    certs,
			DefaultActions:  convertELBActions(it.DefaultActions),
		})
	}
	return out
}

func parseELBRules(body, listenerARN, reg string) []elbv2.Rule {
	var resp struct {
		Items []struct {
			ARN        string `xml:"RuleArn"`
			Priority   int    `xml:"Priority"`
			Conditions []struct {
				Field            string   `xml:"Field"`
				Values           []string `xml:"Values>member"`
				HTTPHeaderConfig *struct {
					Name   string   `xml:"HttpHeaderName"`
					Values []string `xml:"Values>member"`
				} `xml:"HttpHeaderConfig"`
				QueryStringConfig *struct {
					Values []struct {
						Key   string `xml:"Key"`
						Value string `xml:"Value"`
					} `xml:"Values>member"`
				} `xml:"QueryStringConfig"`
			} `xml:"Conditions>member"`
			Actions []xmlELBAction `xml:"Actions>member"`
		} `xml:"DescribeRulesResult>Rules>member"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	out := make([]elbv2.Rule, 0, len(resp.Items))
	for _, it := range resp.Items {
		conds := make([]elbv2.RuleCondition, 0, len(it.Conditions))
		for _, c := range it.Conditions {
			rc := elbv2.RuleCondition{
				Field:  c.Field,
				Values: c.Values,
			}
			if c.HTTPHeaderConfig != nil {
				rc.HTTPHeaderName = c.HTTPHeaderConfig.Name
				if len(rc.Values) == 0 {
					rc.Values = c.HTTPHeaderConfig.Values
				}
			}
			if c.QueryStringConfig != nil {
				for _, q := range c.QueryStringConfig.Values {
					rc.QueryString = append(rc.QueryString, elbv2.QueryStringPair{Key: q.Key, Value: q.Value})
				}
			}
			conds = append(conds, rc)
		}
		out = append(out, elbv2.Rule{
			ARN:         it.ARN,
			ListenerARN: listenerARN,
			Region:      reg,
			Priority:    it.Priority,
			Conditions:  conds,
			Actions:     convertELBActions(it.Actions),
		})
	}
	return out
}

func parseELBTargetHealth(body string) []elbv2.TargetHealthDesc {
	var resp struct {
		Items []struct {
			TargetID    string `xml:"Target>Id"`
			Port        int    `xml:"Target>Port"`
			State       string `xml:"TargetHealth>State"`
			Reason      string `xml:"TargetHealth>Reason"`
			Description string `xml:"TargetHealth>Description"`
		} `xml:"DescribeTargetHealthResult>TargetHealthDescriptions>member"`
	}
	_ = xml.Unmarshal([]byte(body), &resp)
	out := make([]elbv2.TargetHealthDesc, 0, len(resp.Items))
	for _, it := range resp.Items {
		out = append(out, elbv2.TargetHealthDesc{
			TargetID:    it.TargetID,
			Port:        it.Port,
			State:       it.State,
			Reason:      it.Reason,
			Description: it.Description,
		})
	}
	return out
}

func parseAuditEventID(evID string) int64 {
	s := strings.TrimPrefix(evID, "evt-")
	id, _ := strconv.ParseInt(s, 10, 64)
	return id
}
