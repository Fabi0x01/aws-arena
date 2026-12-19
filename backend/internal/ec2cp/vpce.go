package ec2cp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func (s *Service) handleVPCE(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	reg := p.Region
	f := r.Form

	switch p.Operation {
	case "CreateVpcEndpoint":
		svcName := f.Get("ServiceName")
		if err := ValidateVPCEServiceName(svcName); err != nil {
			writeEC2Error(w, http.StatusBadRequest, "InvalidParameterValue", err.Error())
			return true
		}
		typ := f.Get("VpcEndpointType")
		if typ == "" {
			typ = "Gateway"
		}
		vpcID := f.Get("VpcId")
		var v VPC
		if ok, _ := s.store.Get(ctx, sid, "vpc", vpcID, &v); !ok || !ownsAccount(v.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVpcID.NotFound", "vpc not found: "+vpcID)
			return true
		}
		vpce := VpcEndpoint{
			ID:                newID("vpce"),
			VpcID:             vpcID,
			AccountID:         acct,
			Region:            reg,
			ServiceName:       svcName,
			Type:              typ,
			PrivateDNSEnabled: f.Get("PrivateDnsEnabled") != "false" && typ == "Interface",
			PolicyDocument:    f.Get("PolicyDocument"),
			State:             "available",
		}
		for i := 1; i <= 20; i++ {
			if subID := f.Get(fmt.Sprintf("SubnetId.%d", i)); subID != "" {
				vpce.SubnetIDs = append(vpce.SubnetIDs, subID)
			}
			if rtbID := f.Get(fmt.Sprintf("RouteTableId.%d", i)); rtbID != "" {
				vpce.RouteTableIDs = append(vpce.RouteTableIDs, rtbID)
			}
			if sgID := f.Get(fmt.Sprintf("SecurityGroupId.%d", i)); sgID != "" {
				vpce.SecurityGroupIDs = append(vpce.SecurityGroupIDs, sgID)
			}
		}
		if typ == "Interface" && len(vpce.SubnetIDs) > 0 {
			var sub Subnet
			if ok, _ := s.store.Get(ctx, sid, "subnet", vpce.SubnetIDs[0], &sub); !ok || !ownsAccount(sub.AccountID, acct) {
				writeEC2Error(w, http.StatusBadRequest, "InvalidSubnetID.NotFound", "subnet not found: "+vpce.SubnetIDs[0])
				return true
			}
			vpce.ENIIP, _ = AllocateNextIP(sub.CidrBlock, s.store.UsedSubnetIPs(ctx, sid, sub.ID))
		}
		if vpce.Type == "Gateway" {
			for _, rtbID := range vpce.RouteTableIDs {
				var rtb RouteTable
				if ok, _ := s.store.Get(ctx, sid, "rtb", rtbID, &rtb); !ok || !ownsAccount(rtb.AccountID, acct) {
					writeEC2Error(w, http.StatusBadRequest, "InvalidRouteTableID.NotFound", "route table not found: "+rtbID)
					return true
				}
				rtb.Routes = append(rtb.Routes, Route{
					DestinationPrefixList: vpce.ServiceName,
					VpcEndpointID:         vpce.ID,
				})
				_ = s.store.Put(ctx, sid, acct, reg, "rtb", rtb.ID, rtb)
			}
		}
		if vpce.PolicyDocument != "" && s.iamStore != nil {
			var doc iam.PolicyDoc
			if err := json.Unmarshal([]byte(vpce.PolicyDocument), &doc); err != nil {
				writeEC2Error(w, http.StatusBadRequest, "MalformedPolicyDocument", err.Error())
				return true
			}
			arn := fmt.Sprintf("arn:aws:ec2:%s:%s:vpc-endpoint/%s", reg, acct, vpce.ID)
			_ = s.iamStore.SetResourcePolicy(ctx, sid, arn, doc)
			if s.eval != nil {
				s.eval.Invalidate(sid)
			}
		}
		_ = s.store.Put(ctx, sid, acct, reg, "vpce", vpce.ID, vpce)
		s.emit(sid, "vpce", vpce.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateVpcEndpointResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><vpcEndpoint><vpcEndpointId>%s</vpcEndpointId><vpcEndpointType>%s</vpcEndpointType><vpcId>%s</vpcId><serviceName>%s</serviceName><state>available</state></vpcEndpoint></CreateVpcEndpointResponse>`, vpce.ID, vpce.Type, vpce.VpcID, xmlEsc(vpce.ServiceName)))
		return true

	case "ModifyVpcEndpoint":
		var vpce VpcEndpoint
		if ok, _ := s.store.Get(ctx, sid, "vpce", f.Get("VpcEndpointId"), &vpce); !ok || !ownsAccount(vpce.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVpcEndpointId.NotFound", "vpc endpoint not found: "+f.Get("VpcEndpointId"))
			return true
		}
		if f.Get("ResetPolicy") == "true" {
			vpce.PolicyDocument = ""
			if s.iamStore != nil {
				arn := fmt.Sprintf("arn:aws:ec2:%s:%s:vpc-endpoint/%s", vpce.Region, acct, vpce.ID)
				_ = s.iamStore.DeleteResourcePolicy(ctx, sid, arn)
				if s.eval != nil {
					s.eval.Invalidate(sid)
				}
			}
		} else if pol := f.Get("PolicyDocument"); pol != "" {
			var doc iam.PolicyDoc
			if err := json.Unmarshal([]byte(pol), &doc); err != nil {
				writeEC2Error(w, http.StatusBadRequest, "MalformedPolicyDocument", err.Error())
				return true
			}
			vpce.PolicyDocument = pol
			if s.iamStore != nil {
				arn := fmt.Sprintf("arn:aws:ec2:%s:%s:vpc-endpoint/%s", vpce.Region, acct, vpce.ID)
				_ = s.iamStore.SetResourcePolicy(ctx, sid, arn, doc)
				if s.eval != nil {
					s.eval.Invalidate(sid)
				}
			}
		}
		if dnsStr := f.Get("PrivateDnsEnabled"); dnsStr != "" {
			vpce.PrivateDNSEnabled = strings.EqualFold(dnsStr, "true")
		}
		addUnique := func(dst []string, vals []string) []string {
			for _, v := range vals {
				exists := false
				for _, cur := range dst {
					if cur == v {
						exists = true
						break
					}
				}
				if !exists {
					dst = append(dst, v)
				}
			}
			return dst
		}
		removeItems := func(dst []string, vals []string) []string {
			drop := make(map[string]bool, len(vals))
			for _, v := range vals {
				drop[v] = true
			}
			kept := make([]string, 0, len(dst))
			for _, cur := range dst {
				if !drop[cur] {
					kept = append(kept, cur)
				}
			}
			return kept
		}
		if addSubs := parseListParams(f, "AddSubnetId"); len(addSubs) > 0 {
			for _, sidItem := range addSubs {
				var sub Subnet
				if ok, _ := s.store.Get(ctx, sid, "subnet", sidItem, &sub); !ok || !ownsAccount(sub.AccountID, acct) {
					writeEC2Error(w, http.StatusBadRequest, "InvalidSubnetID.NotFound", "subnet not found: "+sidItem)
					return true
				}
			}
			vpce.SubnetIDs = addUnique(vpce.SubnetIDs, addSubs)
		}
		if remSubs := parseListParams(f, "RemoveSubnetId"); len(remSubs) > 0 {
			vpce.SubnetIDs = removeItems(vpce.SubnetIDs, remSubs)
		}
		if addSGs := parseListParams(f, "AddSecurityGroupId"); len(addSGs) > 0 {
			for _, sgID := range addSGs {
				var sg SecurityGroup
				if ok, _ := s.store.Get(ctx, sid, "sg", sgID, &sg); !ok || !ownsAccount(sg.AccountID, acct) {
					writeEC2Error(w, http.StatusBadRequest, "InvalidGroup.NotFound", "security group not found: "+sgID)
					return true
				}
			}
			vpce.SecurityGroupIDs = addUnique(vpce.SecurityGroupIDs, addSGs)
		}
		if remSGs := parseListParams(f, "RemoveSecurityGroupId"); len(remSGs) > 0 {
			vpce.SecurityGroupIDs = removeItems(vpce.SecurityGroupIDs, remSGs)
		}
		if addRtbs := parseListParams(f, "AddRouteTableId"); len(addRtbs) > 0 {
			for _, rtbID := range addRtbs {
				var rtb RouteTable
				if ok, _ := s.store.Get(ctx, sid, "rtb", rtbID, &rtb); !ok || !ownsAccount(rtb.AccountID, acct) {
					writeEC2Error(w, http.StatusBadRequest, "InvalidRouteTableID.NotFound", "route table not found: "+rtbID)
					return true
				}
				if vpce.Type == "Gateway" {
					has := false
					for _, rt := range rtb.Routes {
						if rt.VpcEndpointID == vpce.ID {
							has = true
							break
						}
					}
					if !has {
						rtb.Routes = append(rtb.Routes, Route{DestinationPrefixList: vpce.ServiceName, VpcEndpointID: vpce.ID})
						_ = s.store.Put(ctx, sid, acct, rtb.Region, "rtb", rtb.ID, rtb)
					}
				}
			}
			vpce.RouteTableIDs = addUnique(vpce.RouteTableIDs, addRtbs)
		}
		if remRtbs := parseListParams(f, "RemoveRouteTableId"); len(remRtbs) > 0 {
			if vpce.Type == "Gateway" {
				for _, rtbID := range remRtbs {
					var rtb RouteTable
					if ok, _ := s.store.Get(ctx, sid, "rtb", rtbID, &rtb); ok && ownsAccount(rtb.AccountID, acct) {
						kept := make([]Route, 0, len(rtb.Routes))
						for _, rt := range rtb.Routes {
							if rt.VpcEndpointID != vpce.ID {
								kept = append(kept, rt)
							}
						}
						rtb.Routes = kept
						_ = s.store.Put(ctx, sid, acct, rtb.Region, "rtb", rtb.ID, rtb)
					}
				}
			}
			vpce.RouteTableIDs = removeItems(vpce.RouteTableIDs, remRtbs)
		}
		vpceReg := vpce.Region
		if vpceReg == "" {
			vpceReg = reg
		}
		_ = s.store.Put(ctx, sid, acct, vpceReg, "vpce", vpce.ID, vpce)
		s.emit(sid, "vpce", vpce.ID)
		writeEC2XML(w, http.StatusOK, `<ModifyVpcEndpointResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></ModifyVpcEndpointResponse>`)
		return true

	case "DescribeVpcEndpoints":
		list, _ := ListTypedByAccount[VpcEndpoint](ctx, s.store, sid, acct, "vpce")
		var items strings.Builder
		for _, v := range list {
			if reg != "" && v.Region != "" && v.Region != reg {
				continue
			}
			var subSet, rtbSet, sgSet strings.Builder
			for _, id := range v.SubnetIDs {
				fmt.Fprintf(&subSet, `<item>%s</item>`, xmlEsc(id))
			}
			for _, id := range v.RouteTableIDs {
				fmt.Fprintf(&rtbSet, `<item>%s</item>`, xmlEsc(id))
			}
			for _, id := range v.SecurityGroupIDs {
				fmt.Fprintf(&sgSet, `<item><groupId>%s</groupId></item>`, xmlEsc(id))
			}
			polXML := ""
			if v.PolicyDocument != "" {
				polXML = fmt.Sprintf(`<policyDocument>%s</policyDocument>`, xmlEsc(v.PolicyDocument))
			}
			fmt.Fprintf(&items, `<item><vpcEndpointId>%s</vpcEndpointId><vpcId>%s</vpcId><vpcEndpointType>%s</vpcEndpointType><serviceName>%s</serviceName><state>%s</state><privateDnsEnabled>%t</privateDnsEnabled><subnetIdSet>%s</subnetIdSet><routeTableIdSet>%s</routeTableIdSet><groupSet>%s</groupSet>%s%s</item>`,
				v.ID, v.VpcID, v.Type, xmlEsc(v.ServiceName), v.State, v.PrivateDNSEnabled, subSet.String(), rtbSet.String(), sgSet.String(), polXML, formatTagSet(v.Tags))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeVpcEndpointsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><vpcEndpointSet>%s</vpcEndpointSet></DescribeVpcEndpointsResponse>`, items.String()))
		return true

	case "DeleteVpcEndpoints":
		for i := 1; i <= 20; i++ {
			id := f.Get(fmt.Sprintf("VpcEndpointId.%d", i))
			if id == "" {
				break
			}
			var vpce VpcEndpoint
			ok, _ := s.store.Get(ctx, sid, "vpce", id, &vpce)
			if !ok || !ownsAccount(vpce.AccountID, acct) {
				writeEC2Error(w, http.StatusBadRequest, "InvalidVpcEndpointId.NotFound", "vpc endpoint not found: "+id)
				return true
			}
			// Remove routes referencing this VPCE.
			rtbs, _ := ListTypedByAccount[RouteTable](ctx, s.store, sid, acct, "rtb")
			for _, rtb := range rtbs {
				kept := make([]Route, 0, len(rtb.Routes))
				changed := false
				for _, rt := range rtb.Routes {
					if rt.VpcEndpointID == id {
						changed = true
						continue
					}
					kept = append(kept, rt)
				}
				if changed {
					rtb.Routes = kept
					_ = s.store.Put(ctx, sid, acct, reg, "rtb", rtb.ID, rtb)
				}
			}
			if s.iamStore != nil {
				arn := fmt.Sprintf("arn:aws:ec2:%s:%s:vpc-endpoint/%s", vpce.Region, vpce.AccountID, vpce.ID)
				_ = s.iamStore.DeleteResourcePolicy(ctx, sid, arn)
				if s.eval != nil {
					s.eval.Invalidate(sid)
				}
			}
			_ = s.store.Delete(ctx, sid, "vpce", id)
			s.emit(sid, "vpce", id)
		}
		writeEC2XML(w, http.StatusOK, `<DeleteVpcEndpointsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><unsuccessful/></DeleteVpcEndpointsResponse>`)
		return true
	}
	return false
}
