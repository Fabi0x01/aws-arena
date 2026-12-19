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
		if pol := f.Get("PolicyDocument"); pol != "" {
			vpce.PolicyDocument = pol
			var doc iam.PolicyDoc
			if err := json.Unmarshal([]byte(pol), &doc); err == nil && s.iamStore != nil {
				arn := fmt.Sprintf("arn:aws:ec2:%s:%s:vpc-endpoint/%s", reg, acct, vpce.ID)
				_ = s.iamStore.SetResourcePolicy(ctx, sid, arn, doc)
				if s.eval != nil {
					s.eval.Invalidate(sid)
				}
			}
		}
		_ = s.store.Put(ctx, sid, acct, reg, "vpce", vpce.ID, vpce)
		s.emit(sid, "vpce", vpce.ID)
		writeEC2XML(w, http.StatusOK, `<ModifyVpcEndpointResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></ModifyVpcEndpointResponse>`)
		return true

	case "DescribeVpcEndpoints":
		list, _ := ListTypedByAccount[VpcEndpoint](ctx, s.store, sid, acct, "vpce")
		var items strings.Builder
		for _, v := range list {
			fmt.Fprintf(&items, `<item><vpcEndpointId>%s</vpcEndpointId><vpcId>%s</vpcId><vpcEndpointType>%s</vpcEndpointType><serviceName>%s</serviceName><state>%s</state></item>`, v.ID, v.VpcID, v.Type, xmlEsc(v.ServiceName), v.State)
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
