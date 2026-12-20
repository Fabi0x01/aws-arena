package ec2cp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type NetworkInsightsPath struct {
	ID              string            `json:"id"`
	Arn             string            `json:"arn"`
	AccountID       string            `json:"account_id"`
	Region          string            `json:"region"`
	Source          string            `json:"source"`
	Destination     string            `json:"destination"`
	SourceIP        string            `json:"source_ip,omitempty"`
	DestinationIP   string            `json:"destination_ip,omitempty"`
	Protocol        string            `json:"protocol"`
	DestinationPort int               `json:"destination_port,omitempty"`
	CreatedDate     string            `json:"created_date"`
	Tags            map[string]string `json:"tags,omitempty"`
}

type PathComponent struct {
	SequenceNumber int    `json:"sequence_number"`
	ComponentID    string `json:"component_id"`
	ComponentArn   string `json:"component_arn,omitempty"`
	VPCID          string `json:"vpc_id,omitempty"`
	SubnetID       string `json:"subnet_id,omitempty"`
	Summary        string `json:"summary,omitempty"`
}

type PathExplanation struct {
	Direction       string `json:"direction"`
	ExplanationCode string `json:"explanation_code"`
	ComponentID     string `json:"component_id,omitempty"`
	Message         string `json:"message"`
}

type NetworkInsightsAnalysis struct {
	ID                    string            `json:"id"`
	Arn                   string            `json:"arn"`
	NetworkInsightsPathID string            `json:"network_insights_path_id"`
	AccountID             string            `json:"account_id"`
	Region                string            `json:"region"`
	Status                string            `json:"status"`
	NetworkPathFound      bool              `json:"network_path_found"`
	ForwardPathComponents []PathComponent   `json:"forward_path_components,omitempty"`
	ReturnPathComponents  []PathComponent   `json:"return_path_components,omitempty"`
	Explanations          []PathExplanation `json:"explanations,omitempty"`
	StartDate             string            `json:"start_date"`
	Tags                  map[string]string `json:"tags,omitempty"`
}

func (s *Service) handleNetworkInsights(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	reg := p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	q := r.Form

	switch p.Operation {
	case "CreateNetworkInsightsPath":
		src := strings.TrimSpace(q.Get("Source"))
		dst := strings.TrimSpace(q.Get("Destination"))
		proto := strings.ToLower(strings.TrimSpace(q.Get("Protocol")))
		if src == "" || dst == "" || proto == "" {
			writeEC2Error(w, http.StatusBadRequest, "MissingParameter", "Source, Destination, and Protocol are required")
			return true
		}
		port, _ := strconv.Atoi(strings.TrimSpace(q.Get("DestinationPort")))
		id := newNIID("nip")
		path := NetworkInsightsPath{
			ID:              id,
			Arn:             fmt.Sprintf("arn:aws:ec2:%s:%s:network-insights-path/%s", reg, acct, id),
			AccountID:       acct,
			Region:          reg,
			Source:          src,
			Destination:     dst,
			SourceIP:        strings.TrimSpace(q.Get("SourceIp")),
			DestinationIP:   strings.TrimSpace(q.Get("DestinationIp")),
			Protocol:        proto,
			DestinationPort: port,
			CreatedDate:     time.Now().UTC().Format(time.RFC3339),
			Tags:            parseTagSpecs(q),
		}
		if err := s.store.Put(ctx, sid, acct, reg, "nip", id, path); err != nil {
			writeEC2Error(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateNetworkInsightsPathResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-nip</requestId><networkInsightsPath>%s</networkInsightsPath></CreateNetworkInsightsPathResponse>`, renderNIPXML(path)))
		return true

	case "DescribeNetworkInsightsPaths":
		list, _ := ListTypedByAccount[NetworkInsightsPath](ctx, s.store, sid, acct, "nip")
		wanted := parseIndexedParams(q, "NetworkInsightsPathId.")
		wantSet := map[string]bool{}
		for _, id := range wanted {
			wantSet[id] = true
		}
		var b strings.Builder
		for _, x := range list {
			if x.Region != reg && reg != "" {
				continue
			}
			if len(wantSet) > 0 && !wantSet[x.ID] {
				continue
			}
			b.WriteString("<item>" + renderNIPXML(x) + "</item>")
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeNetworkInsightsPathsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-nip</requestId><networkInsightsPathSet>%s</networkInsightsPathSet></DescribeNetworkInsightsPathsResponse>`, b.String()))
		return true

	case "DeleteNetworkInsightsPath":
		id := strings.TrimSpace(q.Get("NetworkInsightsPathId"))
		var existing NetworkInsightsPath
		if ok, _ := s.store.Get(ctx, sid, "nip", id, &existing); !ok || !ownsAccount(existing.AccountID, acct) || !sameRegion(existing.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidNetworkInsightsPathId.NotFound", "network insights path not found")
			return true
		}
		_ = s.store.Delete(ctx, sid, "nip", id)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DeleteNetworkInsightsPathResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-nip</requestId><networkInsightsPathId>%s</networkInsightsPathId></DeleteNetworkInsightsPathResponse>`, xmlEsc(id)))
		return true

	case "StartNetworkInsightsAnalysis":
		pathID := strings.TrimSpace(q.Get("NetworkInsightsPathId"))
		var path NetworkInsightsPath
		if ok, _ := s.store.Get(ctx, sid, "nip", pathID, &path); !ok || !ownsAccount(path.AccountID, acct) || !sameRegion(path.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidNetworkInsightsPathId.NotFound", "network insights path not found")
			return true
		}
		analysis := s.analyzeReachability(ctx, sid, acct, reg, path)
		if err := s.store.Put(ctx, sid, acct, reg, "nia", analysis.ID, analysis); err != nil {
			writeEC2Error(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<StartNetworkInsightsAnalysisResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-nia</requestId><networkInsightsAnalysis>%s</networkInsightsAnalysis></StartNetworkInsightsAnalysisResponse>`, renderNIAXML(analysis)))
		return true

	case "DescribeNetworkInsightsAnalyses":
		list, _ := ListTypedByAccount[NetworkInsightsAnalysis](ctx, s.store, sid, acct, "nia")
		wanted := parseIndexedParams(q, "NetworkInsightsAnalysisId.")
		pathFilter := strings.TrimSpace(q.Get("NetworkInsightsPathId"))
		wantSet := map[string]bool{}
		for _, id := range wanted {
			wantSet[id] = true
		}
		var b strings.Builder
		for _, x := range list {
			if x.Region != reg && reg != "" {
				continue
			}
			if len(wantSet) > 0 && !wantSet[x.ID] {
				continue
			}
			if pathFilter != "" && x.NetworkInsightsPathID != pathFilter {
				continue
			}
			b.WriteString("<item>" + renderNIAXML(x) + "</item>")
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeNetworkInsightsAnalysesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-nia</requestId><networkInsightsAnalysisSet>%s</networkInsightsAnalysisSet></DescribeNetworkInsightsAnalysesResponse>`, b.String()))
		return true

	case "DeleteNetworkInsightsAnalysis":
		id := strings.TrimSpace(q.Get("NetworkInsightsAnalysisId"))
		var existing NetworkInsightsAnalysis
		if ok, _ := s.store.Get(ctx, sid, "nia", id, &existing); !ok || !ownsAccount(existing.AccountID, acct) || !sameRegion(existing.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidNetworkInsightsAnalysisId.NotFound", "network insights analysis not found")
			return true
		}
		_ = s.store.Delete(ctx, sid, "nia", id)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DeleteNetworkInsightsAnalysisResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-nia</requestId><networkInsightsAnalysisId>%s</networkInsightsAnalysisId></DeleteNetworkInsightsAnalysisResponse>`, xmlEsc(id)))
		return true
	}
	return false
}

func (s *Service) analyzeReachability(ctx context.Context, sid, acct, reg string, path NetworkInsightsPath) NetworkInsightsAnalysis {
	id := newNIID("nia")
	out := NetworkInsightsAnalysis{
		ID:                    id,
		Arn:                   fmt.Sprintf("arn:aws:ec2:%s:%s:network-insights-analysis/%s", reg, acct, id),
		NetworkInsightsPathID: path.ID,
		AccountID:             acct,
		Region:                reg,
		Status:                "succeeded",
		StartDate:             time.Now().UTC().Format(time.RFC3339),
	}

	addFwd := func(compID, vpcID, subID, summary string) {
		out.ForwardPathComponents = append(out.ForwardPathComponents, PathComponent{
			SequenceNumber: len(out.ForwardPathComponents) + 1,
			ComponentID:    compID,
			VPCID:          vpcID,
			SubnetID:       subID,
			Summary:        summary,
		})
	}
	addRet := func(compID, vpcID, subID, summary string) {
		out.ReturnPathComponents = append(out.ReturnPathComponents, PathComponent{
			SequenceNumber: len(out.ReturnPathComponents) + 1,
			ComponentID:    compID,
			VPCID:          vpcID,
			SubnetID:       subID,
			Summary:        summary,
		})
	}
	fail := func(dir, code, compID, msg string) NetworkInsightsAnalysis {
		out.NetworkPathFound = false
		out.Explanations = append(out.Explanations, PathExplanation{
			Direction:       dir,
			ExplanationCode: code,
			ComponentID:     compID,
			Message:         msg,
		})
		return out
	}

	proto := normalizeProto(path.Protocol)
	dstPort := path.DestinationPort
	srcIP := path.SourceIP
	dstIP := path.DestinationIP

	var srcInst, dstInst *Instance
	var srcSub, dstSub *Subnet
	var srcVPC, dstVPC string

	if strings.HasPrefix(path.Source, "i-") {
		var inst Instance
		if ok, _ := s.store.Get(ctx, sid, "instance", path.Source, &inst); !ok || !ownsAccount(inst.AccountID, acct) || !sameRegion(inst.Region, reg) {
			return fail("ingress", "RESOURCE_NOT_FOUND", path.Source, "source instance not found")
		}
		srcInst = &inst
		srcVPC = inst.VpcID
		if srcIP == "" {
			srcIP = inst.PrivateIP
		}
		if inst.State != "running" {
			return fail("egress", "INSTANCE_STOPPED", inst.ID, fmt.Sprintf("source instance %s is %s", inst.ID, inst.State))
		}
		var sub Subnet
		if ok, _ := s.store.Get(ctx, sid, "subnet", inst.SubnetID, &sub); ok && (ownsAccount(sub.AccountID, acct) || s.isResourceSharedWith(ctx, sid, fmt.Sprintf("arn:aws:ec2:%s:%s:subnet/%s", sub.Region, sub.AccountID, sub.ID), acct)) && sameRegion(sub.Region, reg) {
			srcSub = &sub
		}
		addFwd(inst.ID, inst.VpcID, inst.SubnetID, "Source EC2 instance")
	} else {
		addFwd(path.Source, "", "", "Source endpoint")
	}

	if strings.HasPrefix(path.Destination, "i-") {
		var inst Instance
		if ok, _ := s.store.Get(ctx, sid, "instance", path.Destination, &inst); !ok || !ownsAccount(inst.AccountID, acct) || !sameRegion(inst.Region, reg) {
			return fail("ingress", "RESOURCE_NOT_FOUND", path.Destination, "destination instance not found")
		}
		dstInst = &inst
		dstVPC = inst.VpcID
		if dstIP == "" {
			dstIP = inst.PrivateIP
		}
		if inst.State != "running" {
			return fail("ingress", "INSTANCE_STOPPED", inst.ID, fmt.Sprintf("destination instance %s is %s", inst.ID, inst.State))
		}
		var sub Subnet
		if ok, _ := s.store.Get(ctx, sid, "subnet", inst.SubnetID, &sub); ok && (ownsAccount(sub.AccountID, acct) || s.isResourceSharedWith(ctx, sid, fmt.Sprintf("arn:aws:ec2:%s:%s:subnet/%s", sub.Region, sub.AccountID, sub.ID), acct)) && sameRegion(sub.Region, reg) {
			dstSub = &sub
		}
	} else if strings.HasPrefix(path.Destination, "igw-") && dstIP == "" {
		dstIP = "1.1.1.1"
	} else if strings.HasPrefix(path.Destination, "nat-") && dstIP == "" {
		dstIP = "1.1.1.1"
	} else if strings.HasPrefix(path.Destination, "vpce-") {
		var vpce VpcEndpoint
		if ok, _ := s.store.Get(ctx, sid, "vpce", path.Destination, &vpce); !ok || !ownsAccount(vpce.AccountID, acct) || !sameRegion(vpce.Region, reg) {
			return fail("ingress", "RESOURCE_NOT_FOUND", path.Destination, "VPC endpoint not found")
		}
		dstVPC = vpce.VpcID
		if dstIP == "" {
			dstIP = vpce.ENIIP
		}
		if vpce.State != "" && vpce.State != "available" {
			return fail("ingress", "VPCE_NOT_AVAILABLE", vpce.ID, "VPC endpoint is not available")
		}
	}

	if srcIP == "" {
		srcIP = "0.0.0.0"
	}
	if dstIP == "" {
		dstIP = "0.0.0.0"
	}

	// 1. Source Security Group egress.
	if srcInst != nil {
		sgs := s.loadSGs(ctx, sid, srcInst.SecurityGroupIDs)
		dstSGIDs := []string{}
		if dstInst != nil {
			dstSGIDs = dstInst.SecurityGroupIDs
		}
		if !sgsAllow(sgs, true, proto, dstPort, dstIP, dstSGIDs) {
			return fail("egress", "SECURITY_GROUP_DENIES", strings.Join(srcInst.SecurityGroupIDs, ","), "source security group egress does not permit traffic")
		}
		addFwd(strings.Join(srcInst.SecurityGroupIDs, ","), srcVPC, srcInst.SubnetID, "Source security group egress allowed")
	}

	// 2. Source Subnet NACL outbound.
	if srcSub != nil {
		nacl := s.effectiveNACL(ctx, sid, srcSub.VpcID, srcSub.ID)
		if nacl != nil {
			if !naclAllows(nacl, true, proto, dstPort, dstIP) {
				return fail("egress", "ACL_RULE_DENIES", nacl.ID, fmt.Sprintf("source NACL %s denies outbound traffic to %s", nacl.ID, dstIP))
			}
			addFwd(nacl.ID, srcSub.VpcID, srcSub.ID, "Source NACL outbound allowed")
		}
	}

	// 3. Route Table longest-prefix match & intermediate hop validation.
	if srcSub != nil {
		rtb := s.effectiveRTB(ctx, sid, srcSub.VpcID, srcSub.ID)
		if rtb == nil {
			return fail("egress", "NO_ROUTE", srcSub.ID, "no route table associated with source subnet")
		}
		rt, ok := longestPrefixRoute(rtb.Routes, dstIP)
		if !ok {
			return fail("egress", "NO_ROUTE", rtb.ID, fmt.Sprintf("route table %s has no route to %s", rtb.ID, dstIP))
		}
		addFwd(rtb.ID, srcSub.VpcID, srcSub.ID, fmt.Sprintf("Matched route %s", rt.DestinationCidrBlock))

		sameVPC := srcVPC != "" && dstVPC != "" && srcVPC == dstVPC && rt.GatewayID == "local"
		if !sameVPC {
			switch {
			case rt.GatewayID == "local":
				if dstVPC != "" && dstVPC != srcVPC {
					return fail("egress", "NO_ROUTE", rtb.ID, "local route cannot reach destination in another VPC")
				}
			case strings.HasPrefix(rt.GatewayID, "igw-"):
				var igw InternetGateway
				if found, _ := s.store.Get(ctx, sid, "igw", rt.GatewayID, &igw); !found || igw.VpcID != srcVPC {
					return fail("egress", "IGW_NOT_ATTACHED", rt.GatewayID, "internet gateway is not attached to source VPC")
				}
				addFwd(igw.ID, srcVPC, "", "Internet gateway")
			case strings.HasPrefix(rt.NatGatewayID, "nat-"):
				var nat NatGateway
				if found, _ := s.store.Get(ctx, sid, "nat", rt.NatGatewayID, &nat); !found || nat.State != "available" {
					return fail("egress", "NAT_NOT_AVAILABLE", rt.NatGatewayID, "NAT gateway is not available")
				}
				natRTB := s.effectiveRTB(ctx, sid, nat.VpcID, nat.SubnetID)
				if natRTB == nil {
					return fail("egress", "NO_ROUTE", nat.ID, "NAT gateway subnet has no route table")
				}
				natRT, natOK := longestPrefixRoute(natRTB.Routes, dstIP)
				if !natOK || !strings.HasPrefix(natRT.GatewayID, "igw-") {
					return fail("egress", "NO_ROUTE", nat.ID, "NAT gateway subnet lacks route to an internet gateway")
				}
				addFwd(nat.ID, nat.VpcID, nat.SubnetID, "NAT gateway")
				addFwd(natRT.GatewayID, nat.VpcID, "", "Internet gateway via NAT")
			case strings.HasPrefix(rt.VpcPeeringConnectionID, "pcx-"):
				var pcx VpcPeering
				if found, _ := s.store.Get(ctx, sid, "peering", rt.VpcPeeringConnectionID, &pcx); !found {
					return fail("egress", "PEERING_NOT_ACTIVE", rt.VpcPeeringConnectionID, "VPC peering connection not found")
				}
				if pcx.Status != "active" {
					return fail("egress", "PEERING_NOT_ACTIVE", pcx.ID, fmt.Sprintf("VPC peering %s is %s", pcx.ID, pcx.Status))
				}
				addFwd(pcx.ID, srcVPC, "", "VPC peering connection (active)")
			case strings.HasPrefix(rt.TransitGatewayID, "tgw-"):
				if exp := s.checkTGWHop(ctx, sid, acct, reg, srcVPC, dstVPC, rt.TransitGatewayID, dstIP); exp != nil {
					return fail(exp.Direction, exp.ExplanationCode, exp.ComponentID, exp.Message)
				}
				addFwd(rt.TransitGatewayID, srcVPC, "", "Transit Gateway route active")
			case strings.HasPrefix(rt.VpcEndpointID, "vpce-"):
				var vpce VpcEndpoint
				if found, _ := s.store.Get(ctx, sid, "vpce", rt.VpcEndpointID, &vpce); !found || (vpce.State != "" && vpce.State != "available") {
					return fail("egress", "VPCE_NOT_AVAILABLE", rt.VpcEndpointID, "VPC endpoint is not available")
				}
				addFwd(vpce.ID, vpce.VpcID, "", "VPC endpoint")
			default:
				return fail("egress", "NO_ROUTE", rtb.ID, fmt.Sprintf("unusable route target for %s", dstIP))
			}
		}
	}

	// 4. Destination Subnet NACL inbound.
	if dstSub != nil {
		nacl := s.effectiveNACL(ctx, sid, dstSub.VpcID, dstSub.ID)
		if nacl != nil {
			if !naclAllows(nacl, false, proto, dstPort, srcIP) {
				return fail("ingress", "ACL_RULE_DENIES", nacl.ID, fmt.Sprintf("destination NACL %s denies inbound traffic from %s", nacl.ID, srcIP))
			}
			addFwd(nacl.ID, dstSub.VpcID, dstSub.ID, "Destination NACL inbound allowed")
		}
	}

	// 5. Destination Security Group ingress.
	if dstInst != nil {
		sgs := s.loadSGs(ctx, sid, dstInst.SecurityGroupIDs)
		srcSGIDs := []string{}
		if srcInst != nil {
			srcSGIDs = srcInst.SecurityGroupIDs
		}
		if !sgsAllow(sgs, false, proto, dstPort, srcIP, srcSGIDs) {
			return fail("ingress", "SECURITY_GROUP_DENIES", strings.Join(dstInst.SecurityGroupIDs, ","), "destination security group ingress does not permit traffic")
		}
		addFwd(strings.Join(dstInst.SecurityGroupIDs, ","), dstVPC, dstInst.SubnetID, "Destination security group ingress allowed")
		addFwd(dstInst.ID, dstVPC, dstInst.SubnetID, "Destination EC2 instance")
	} else {
		addFwd(path.Destination, dstVPC, "", "Destination endpoint")
	}

	// 6. Reverse path stateless NACL ephemeral port check (1024-65535).
	const ephemeralPort = 49152
	if dstInst != nil {
		addRet(dstInst.ID, dstVPC, dstInst.SubnetID, "Return from destination instance")
	}
	if dstSub != nil {
		nacl := s.effectiveNACL(ctx, sid, dstSub.VpcID, dstSub.ID)
		if nacl != nil {
			if !naclAllows(nacl, true, proto, ephemeralPort, srcIP) {
				return fail("egress", "RETURN_ACL_RULE_DENIES", nacl.ID, fmt.Sprintf("destination NACL %s denies return ephemeral port outbound to %s", nacl.ID, srcIP))
			}
			addRet(nacl.ID, dstSub.VpcID, dstSub.ID, "Destination NACL return outbound allowed")
		}
	}
	if srcSub != nil {
		nacl := s.effectiveNACL(ctx, sid, srcSub.VpcID, srcSub.ID)
		if nacl != nil {
			if !naclAllows(nacl, false, proto, ephemeralPort, dstIP) {
				return fail("ingress", "RETURN_ACL_RULE_DENIES", nacl.ID, fmt.Sprintf("source NACL %s denies return ephemeral port inbound from %s", nacl.ID, dstIP))
			}
			addRet(nacl.ID, srcSub.VpcID, srcSub.ID, "Source NACL return inbound allowed")
		}
	}
	if srcInst != nil {
		addRet(srcInst.ID, srcVPC, srcInst.SubnetID, "Return to source instance")
	}

	out.NetworkPathFound = true
	return out
}

func (s *Service) checkTGWHop(ctx context.Context, sid, acct, reg, srcVPC, dstVPC, tgwID, dstIP string) *PathExplanation {
	var tgw TransitGateway
	if ok, _ := s.store.Get(ctx, sid, "tgw", tgwID, &tgw); !ok || tgw.State != "available" || !sameRegion(tgw.Region, reg) || (!ownsAccount(tgw.AccountID, acct) && !s.isResourceSharedWith(ctx, sid, fmt.Sprintf("arn:aws:ec2:%s:%s:transit-gateway/%s", tgw.Region, tgw.AccountID, tgw.ID), acct)) {
		return &PathExplanation{Direction: "egress", ExplanationCode: "TGW_NOT_AVAILABLE", ComponentID: tgwID, Message: "transit gateway is not available"}
	}
	atts, _ := ListTyped[TransitGatewayVpcAttachment](ctx, s.store, sid, "tgw_attach")
	var srcAtt *TransitGatewayVpcAttachment
	var dstAtt *TransitGatewayVpcAttachment
	for i := range atts {
		if atts[i].TransitGatewayID == tgwID && atts[i].VpcID == srcVPC && atts[i].State == "available" {
			srcAtt = &atts[i]
		}
		if dstVPC != "" && atts[i].TransitGatewayID == tgwID && atts[i].VpcID == dstVPC && atts[i].State == "available" {
			dstAtt = &atts[i]
		}
	}
	if srcAtt == nil {
		return &PathExplanation{Direction: "egress", ExplanationCode: "TGW_ATTACHMENT_MISSING", ComponentID: tgwID, Message: "source VPC has no available attachment to transit gateway"}
	}
	if dstVPC != "" && dstVPC != srcVPC && dstAtt == nil {
		return &PathExplanation{Direction: "ingress", ExplanationCode: "TGW_ATTACHMENT_MISSING", ComponentID: tgwID, Message: "destination VPC has no available attachment to transit gateway"}
	}
	rtbID := srcAtt.AssociationRouteTableID
	if rtbID == "" {
		rtbID = tgw.AssociationDefaultRouteTableID
	}
	var rt TransitGatewayRouteTable
	if ok, _ := s.store.Get(ctx, sid, "tgw_rtb", rtbID, &rt); !ok {
		return &PathExplanation{Direction: "egress", ExplanationCode: "NO_ROUTE", ComponentID: tgwID, Message: "transit gateway route table not found"}
	}
	resolved := ResolveTGWRoutes(ctx, s.store, sid, rt)
	ip, err := netip.ParseAddr(dstIP)
	if err != nil {
		return &PathExplanation{Direction: "egress", ExplanationCode: "NO_ROUTE", ComponentID: rt.ID, Message: "invalid destination IP"}
	}
	bestLen := -1
	var best *TransitGatewayRoute
	for i := range resolved {
		pfx, pErr := netip.ParsePrefix(resolved[i].DestinationCidrBlock)
		if pErr != nil || !pfx.Contains(ip) {
			continue
		}
		if pfx.Bits() > bestLen {
			bestLen = pfx.Bits()
			best = &resolved[i]
		}
	}
	if best == nil {
		return &PathExplanation{Direction: "egress", ExplanationCode: "NO_ROUTE", ComponentID: rt.ID, Message: fmt.Sprintf("no TGW route to %s", dstIP)}
	}
	if best.State == "blackhole" {
		return &PathExplanation{Direction: "egress", ExplanationCode: "TGW_BLACKHOLE_ROUTE", ComponentID: rt.ID, Message: fmt.Sprintf("TGW route %s is blackhole", best.DestinationCidrBlock)}
	}
	return nil
}

func (s *Service) loadSGs(ctx context.Context, sid string, ids []string) []SecurityGroup {
	var out []SecurityGroup
	for _, id := range ids {
		var sg SecurityGroup
		if ok, _ := s.store.Get(ctx, sid, "sg", id, &sg); ok {
			out = append(out, sg)
		}
	}
	return out
}

func (s *Service) effectiveNACL(ctx context.Context, sid, vpcID, subID string) *NetworkAcl {
	list, _ := ListTyped[NetworkAcl](ctx, s.store, sid, "nacl")
	var def *NetworkAcl
	for i := range list {
		if list[i].VpcID != vpcID {
			continue
		}
		for _, sidRef := range list[i].SubnetIDs {
			if sidRef == subID {
				return &list[i]
			}
		}
		if list[i].IsDefault {
			def = &list[i]
		}
	}
	return def
}

func (s *Service) effectiveRTB(ctx context.Context, sid, vpcID, subID string) *RouteTable {
	list, _ := ListTyped[RouteTable](ctx, s.store, sid, "rtb")
	var main *RouteTable
	for i := range list {
		if list[i].VpcID != vpcID {
			continue
		}
		for _, sidRef := range list[i].SubnetIDs {
			if sidRef == subID {
				return &list[i]
			}
		}
		if list[i].IsMain {
			main = &list[i]
		}
	}
	return main
}

func normalizeProto(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "6", "tcp":
		return "tcp"
	case "17", "udp":
		return "udp"
	case "1", "icmp":
		return "icmp"
	case "-1", "all", "":
		return "-1"
	default:
		return strings.ToLower(p)
	}
}

func sgsAllow(sgs []SecurityGroup, egress bool, proto string, port int, peerIP string, peerSGIDs []string) bool {
	peerAddr, hasIP := parseIPAddr(peerIP)
	peerSGSet := map[string]bool{}
	for _, id := range peerSGIDs {
		peerSGSet[id] = true
	}
	for _, sg := range sgs {
		rules := sg.Ingress
		if egress {
			rules = sg.Egress
		}
		for _, r := range rules {
			rp := normalizeProto(r.Protocol)
			if rp != "-1" && rp != proto {
				continue
			}
			if rp != "-1" && proto != "icmp" && (r.FromPort > 0 || r.ToPort > 0) {
				if port < r.FromPort || port > r.ToPort {
					continue
				}
			}
			if r.SourceSecurityGroupID != "" {
				if peerSGSet[r.SourceSecurityGroupID] {
					return true
				}
				continue
			}
			if r.CidrIP != "" && hasIP {
				if pfx, err := netip.ParsePrefix(r.CidrIP); err == nil && pfx.Contains(peerAddr) {
					return true
				}
			}
		}
	}
	return false
}

func naclAllows(nacl *NetworkAcl, egress bool, proto string, port int, peerIP string) bool {
	peerAddr, hasIP := parseIPAddr(peerIP)
	entries := make([]NACLEntry, 0, len(nacl.Entries))
	for _, e := range nacl.Entries {
		if e.Egress == egress {
			entries = append(entries, e)
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].RuleNumber < entries[j].RuleNumber })
	for _, e := range entries {
		ep := normalizeProto(e.Protocol)
		if ep != "-1" && ep != proto {
			continue
		}
		if ep != "-1" && proto != "icmp" && (e.FromPort > 0 || e.ToPort > 0) {
			if port < e.FromPort || port > e.ToPort {
				continue
			}
		}
		if e.CidrBlock != "" && hasIP {
			if pfx, err := netip.ParsePrefix(e.CidrBlock); err != nil || !pfx.Contains(peerAddr) {
				continue
			}
		}
		return strings.EqualFold(e.Action, "allow")
	}
	return false
}

func longestPrefixRoute(routes []Route, dstIP string) (Route, bool) {
	ip, hasIP := parseIPAddr(dstIP)
	if !hasIP {
		return Route{}, false
	}
	bestLen := -1
	var best Route
	for _, rt := range routes {
		if rt.DestinationCidrBlock == "" {
			continue
		}
		pfx, err := netip.ParsePrefix(rt.DestinationCidrBlock)
		if err != nil || !pfx.Contains(ip) {
			continue
		}
		if pfx.Bits() > bestLen {
			bestLen = pfx.Bits()
			best = rt
		}
	}
	return best, bestLen >= 0
}

func parseIPAddr(s string) (netip.Addr, bool) {
	if s == "" {
		return netip.Addr{}, false
	}
	addr, err := netip.ParseAddr(s)
	return addr, err == nil
}

func newNIID(prefix string) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return prefix + "-" + hex.EncodeToString(b[:])
}

func parseIndexedParams(q url.Values, prefix string) []string {
	var out []string
	for k, vs := range q {
		if strings.HasPrefix(k, prefix) {
			for _, v := range vs {
				if v = strings.TrimSpace(v); v != "" {
					out = append(out, v)
				}
			}
		}
	}
	return out
}

func renderNIPXML(p NetworkInsightsPath) string {
	var tags strings.Builder
	for k, v := range p.Tags {
		tags.WriteString(fmt.Sprintf(`<item><key>%s</key><value>%s</value></item>`, xmlEsc(k), xmlEsc(v)))
	}
	return fmt.Sprintf(
		`<networkInsightsPathId>%s</networkInsightsPathId><networkInsightsPathArn>%s</networkInsightsPathArn><createdDate>%s</createdDate><source>%s</source><destination>%s</destination><sourceIp>%s</sourceIp><destinationIp>%s</destinationIp><protocol>%s</protocol><destinationPort>%d</destinationPort><tagSet>%s</tagSet>`,
		xmlEsc(p.ID), xmlEsc(p.Arn), xmlEsc(p.CreatedDate), xmlEsc(p.Source), xmlEsc(p.Destination), xmlEsc(p.SourceIP), xmlEsc(p.DestinationIP), xmlEsc(p.Protocol), p.DestinationPort, tags.String(),
	)
}

func renderNIAXML(a NetworkInsightsAnalysis) string {
	var fwd, ret, exp strings.Builder
	for _, c := range a.ForwardPathComponents {
		fwd.WriteString(fmt.Sprintf(`<item><sequenceNumber>%d</sequenceNumber><component><id>%s</id></component><vpc><id>%s</id></vpc><subnet><id>%s</id></subnet><additionalDetails><additionalDetailType>%s</additionalDetailType></additionalDetails></item>`,
			c.SequenceNumber, xmlEsc(c.ComponentID), xmlEsc(c.VPCID), xmlEsc(c.SubnetID), xmlEsc(c.Summary)))
	}
	for _, c := range a.ReturnPathComponents {
		ret.WriteString(fmt.Sprintf(`<item><sequenceNumber>%d</sequenceNumber><component><id>%s</id></component><vpc><id>%s</id></vpc><subnet><id>%s</id></subnet><additionalDetails><additionalDetailType>%s</additionalDetailType></additionalDetails></item>`,
			c.SequenceNumber, xmlEsc(c.ComponentID), xmlEsc(c.VPCID), xmlEsc(c.SubnetID), xmlEsc(c.Summary)))
	}
	for _, e := range a.Explanations {
		exp.WriteString(fmt.Sprintf(`<item><direction>%s</direction><explanationCode>%s</explanationCode><component><id>%s</id></component><additionalDetails>%s</additionalDetails></item>`,
			xmlEsc(e.Direction), xmlEsc(e.ExplanationCode), xmlEsc(e.ComponentID), xmlEsc(e.Message)))
	}
	found := "false"
	if a.NetworkPathFound {
		found = "true"
	}
	return fmt.Sprintf(
		`<networkInsightsAnalysisId>%s</networkInsightsAnalysisId><networkInsightsAnalysisArn>%s</networkInsightsAnalysisArn><networkInsightsPathId>%s</networkInsightsPathId><startDate>%s</startDate><status>%s</status><networkPathFound>%s</networkPathFound><forwardPathComponentSet>%s</forwardPathComponentSet><returnPathComponentSet>%s</returnPathComponentSet><explanationSet>%s</explanationSet>`,
		xmlEsc(a.ID), xmlEsc(a.Arn), xmlEsc(a.NetworkInsightsPathID), xmlEsc(a.StartDate), xmlEsc(a.Status), found, fwd.String(), ret.String(), exp.String(),
	)
}
