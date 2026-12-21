package ec2cp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type VpnGateway struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	State     string `json:"state"`
	VpcID     string `json:"vpcId,omitempty"`
	AccountID string `json:"accountId"`
	Region    string `json:"region"`
}

type CustomerGateway struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	IpAddress string `json:"ipAddress"`
	BgpAsn    string `json:"bgpAsn"`
	State     string `json:"state"`
	AccountID string `json:"accountId"`
	Region    string `json:"region"`
}

type VpnConnection struct {
	ID                string   `json:"id"`
	Type              string   `json:"type"`
	State             string   `json:"state"`
	VpnGatewayID      string   `json:"vpnGatewayId,omitempty"`
	TransitGatewayID  string   `json:"transitGatewayId,omitempty"`
	CustomerGatewayID string   `json:"customerGatewayId"`
	StaticRoutes      []string `json:"staticRoutes,omitempty"`
	AccountID         string   `json:"accountId"`
	Region            string   `json:"region"`
}

func vpnRandID(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return prefix + "-" + hex.EncodeToString(b)
}

func (s *Service) syncVgwPropagatedRoutes(ctx context.Context, sid, acct, reg, vgwID string) {
	if s.store == nil || vgwID == "" {
		return
	}
	var vgw VpnGateway
	vgwFound, _ := s.store.Get(ctx, sid, "vgw", vgwID, &vgw)
	conns, _ := ListTypedByAccount[VpnConnection](ctx, s.store, sid, acct, "vpn")
	var desired []string
	if vgwFound && vgw.VpcID != "" {
		for _, vc := range conns {
			if vc.VpnGatewayID != vgwID {
				continue
			}
			for _, cidr := range vc.StaticRoutes {
				if cidr != "" && !slices.Contains(desired, cidr) {
					desired = append(desired, cidr)
				}
			}
		}
		if len(desired) == 0 {
			for _, vc := range conns {
				if vc.VpnGatewayID == vgwID {
					desired = []string{"192.168.0.0/16"}
					break
				}
			}
		}
	}
	rtbs, _ := ListTypedByAccount[RouteTable](ctx, s.store, sid, acct, "rtb")
	for _, rtb := range rtbs {
		propagating := slices.Contains(rtb.PropagatingVgwIDs, vgwID)
		kept := make([]Route, 0, len(rtb.Routes))
		changed := false
		for _, rt := range rtb.Routes {
			if rt.GatewayID == vgwID {
				if !propagating || !slices.Contains(desired, rt.DestinationCidrBlock) {
					changed = true
					continue
				}
			}
			kept = append(kept, rt)
		}
		if propagating {
			for _, cidr := range desired {
				exists := false
				for _, rt := range kept {
					if rt.GatewayID == vgwID && rt.DestinationCidrBlock == cidr {
						exists = true
						break
					}
				}
				if !exists {
					kept = append(kept, Route{DestinationCidrBlock: cidr, GatewayID: vgwID})
					changed = true
				}
			}
		}
		if changed {
			rtb.Routes = kept
			rReg := rtb.Region
			if rReg == "" {
				rReg = reg
			}
			_ = s.store.Put(ctx, sid, acct, rReg, "rtb", rtb.ID, rtb)
			s.emit(sid, "rtb", rtb.ID)
		}
	}
}

func (s *Service) handleVPN(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || s.store == nil {
		return false
	}
	ctx := r.Context()
	sid, acct, reg := caller.SessionID, caller.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}

	switch p.Operation {
	case "CreateVpnGateway":
		typ := r.FormValue("Type")
		if typ == "" {
			typ = "ipsec.1"
		}
		v := VpnGateway{ID: vpnRandID("vgw"), Type: typ, State: "available", AccountID: acct, Region: reg}
		_ = s.store.Put(ctx, sid, acct, reg, "vgw", v.ID, v)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateVpnGatewayResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-vpn</requestId><vpnGateway><vpnGatewayId>%s</vpnGatewayId><state>%s</state><type>%s</type></vpnGateway></CreateVpnGatewayResponse>`, xmlEsc(v.ID), xmlEsc(v.State), xmlEsc(v.Type)))
		return true

	case "DescribeVpnGateways":
		list, _ := ListTypedByAccount[VpnGateway](ctx, s.store, sid, acct, "vgw")
		var items strings.Builder
		for _, v := range list {
			items.WriteString(fmt.Sprintf(`<item><vpnGatewayId>%s</vpnGatewayId><state>%s</state><type>%s</type>`, xmlEsc(v.ID), xmlEsc(v.State), xmlEsc(v.Type)))
			if v.VpcID != "" {
				items.WriteString(fmt.Sprintf(`<attachments><item><vpcId>%s</vpcId><state>attached</state></item></attachments>`, xmlEsc(v.VpcID)))
			}
			items.WriteString(`</item>`)
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeVpnGatewaysResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-vpn</requestId><vpnGatewaySet>%s</vpnGatewaySet></DescribeVpnGatewaysResponse>`, items.String()))
		return true

	case "AttachVpnGateway":
		vgwID := r.FormValue("VpnGatewayId")
		vpcID := r.FormValue("VpcId")
		var v VpnGateway
		if ok, _ := s.store.Get(ctx, sid, "vgw", vgwID, &v); !ok {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVpnGatewayID.NotFound", "VPN gateway not found: "+vgwID)
			return true
		}
		v.VpcID = vpcID
		_ = s.store.Put(ctx, sid, acct, reg, "vgw", vgwID, v)
		s.syncVgwPropagatedRoutes(ctx, sid, acct, reg, vgwID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<AttachVpnGatewayResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-vpn</requestId><attachment><vpcId>%s</vpcId><state>attached</state></attachment></AttachVpnGatewayResponse>`, xmlEsc(vpcID)))
		return true

	case "DetachVpnGateway":
		vgwID := r.FormValue("VpnGatewayId")
		var v VpnGateway
		if ok, _ := s.store.Get(ctx, sid, "vgw", vgwID, &v); !ok {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVpnGatewayID.NotFound", "VPN gateway not found: "+vgwID)
			return true
		}
		v.VpcID = ""
		_ = s.store.Put(ctx, sid, acct, reg, "vgw", vgwID, v)
		s.syncVgwPropagatedRoutes(ctx, sid, acct, reg, vgwID)
		writeEC2XML(w, http.StatusOK, `<DetachVpnGatewayResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-vpn</requestId><return>true</return></DetachVpnGatewayResponse>`)
		return true

	case "DeleteVpnGateway":
		vgwID := r.FormValue("VpnGatewayId")
		_ = s.store.Delete(ctx, sid, "vgw", vgwID)
		s.syncVgwPropagatedRoutes(ctx, sid, acct, reg, vgwID)
		writeEC2XML(w, http.StatusOK, `<DeleteVpnGatewayResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-vpn</requestId><return>true</return></DeleteVpnGatewayResponse>`)
		return true

	case "EnableVgwRoutePropagation":
		rtbID := r.FormValue("RouteTableId")
		vgwID := r.FormValue("GatewayId")
		var rtb RouteTable
		if ok, _ := s.store.Get(ctx, sid, "rtb", rtbID, &rtb); !ok || !ownsAccount(rtb.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidRouteTableID.NotFound", "route table not found: "+rtbID)
			return true
		}
		if vgwID == "" {
			writeEC2Error(w, http.StatusBadRequest, "MissingParameter", "GatewayId is required")
			return true
		}
		if !slices.Contains(rtb.PropagatingVgwIDs, vgwID) {
			rtb.PropagatingVgwIDs = append(rtb.PropagatingVgwIDs, vgwID)
			_ = s.store.Put(ctx, sid, acct, rtb.Region, "rtb", rtb.ID, rtb)
		}
		s.syncVgwPropagatedRoutes(ctx, sid, acct, reg, vgwID)
		s.emit(sid, "rtb", rtb.ID)
		writeEC2XML(w, http.StatusOK, `<EnableVgwRoutePropagationResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-vpn</requestId><return>true</return></EnableVgwRoutePropagationResponse>`)
		return true

	case "DisableVgwRoutePropagation":
		rtbID := r.FormValue("RouteTableId")
		vgwID := r.FormValue("GatewayId")
		var rtb RouteTable
		if ok, _ := s.store.Get(ctx, sid, "rtb", rtbID, &rtb); !ok || !ownsAccount(rtb.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidRouteTableID.NotFound", "route table not found: "+rtbID)
			return true
		}
		kept := make([]string, 0, len(rtb.PropagatingVgwIDs))
		for _, id := range rtb.PropagatingVgwIDs {
			if id != vgwID {
				kept = append(kept, id)
			}
		}
		rtb.PropagatingVgwIDs = kept
		_ = s.store.Put(ctx, sid, acct, rtb.Region, "rtb", rtb.ID, rtb)
		s.syncVgwPropagatedRoutes(ctx, sid, acct, reg, vgwID)
		s.emit(sid, "rtb", rtb.ID)
		writeEC2XML(w, http.StatusOK, `<DisableVgwRoutePropagationResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-vpn</requestId><return>true</return></DisableVgwRoutePropagationResponse>`)
		return true

	case "CreateVpnConnectionRoute":
		vpnID := r.FormValue("VpnConnectionId")
		cidr := strings.TrimSpace(r.FormValue("DestinationCidrBlock"))
		var vc VpnConnection
		if ok, _ := s.store.Get(ctx, sid, "vpn", vpnID, &vc); !ok || !ownsAccount(vc.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVpnConnectionID.NotFound", "VPN connection not found: "+vpnID)
			return true
		}
		if cidr != "" && !slices.Contains(vc.StaticRoutes, cidr) {
			vc.StaticRoutes = append(vc.StaticRoutes, cidr)
			_ = s.store.Put(ctx, sid, acct, vc.Region, "vpn", vc.ID, vc)
			if vc.VpnGatewayID != "" {
				s.syncVgwPropagatedRoutes(ctx, sid, acct, reg, vc.VpnGatewayID)
			}
		}
		writeEC2XML(w, http.StatusOK, `<CreateVpnConnectionRouteResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-vpn</requestId><return>true</return></CreateVpnConnectionRouteResponse>`)
		return true

	case "DeleteVpnConnectionRoute":
		vpnID := r.FormValue("VpnConnectionId")
		cidr := strings.TrimSpace(r.FormValue("DestinationCidrBlock"))
		var vc VpnConnection
		if ok, _ := s.store.Get(ctx, sid, "vpn", vpnID, &vc); !ok || !ownsAccount(vc.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVpnConnectionID.NotFound", "VPN connection not found: "+vpnID)
			return true
		}
		kept := make([]string, 0, len(vc.StaticRoutes))
		for _, rCidr := range vc.StaticRoutes {
			if rCidr != cidr {
				kept = append(kept, rCidr)
			}
		}
		vc.StaticRoutes = kept
		_ = s.store.Put(ctx, sid, acct, vc.Region, "vpn", vc.ID, vc)
		if vc.VpnGatewayID != "" {
			s.syncVgwPropagatedRoutes(ctx, sid, acct, reg, vc.VpnGatewayID)
		}
		writeEC2XML(w, http.StatusOK, `<DeleteVpnConnectionRouteResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-vpn</requestId><return>true</return></DeleteVpnConnectionRouteResponse>`)
		return true

	case "CreateCustomerGateway":
		typ := r.FormValue("Type")
		if typ == "" {
			typ = "ipsec.1"
		}
		ip := r.FormValue("IpAddress")
		if ip == "" {
			ip = r.FormValue("PublicIp")
		}
		asn := r.FormValue("BgpAsn")
		if asn == "" {
			asn = "65000"
		}
		c := CustomerGateway{ID: vpnRandID("cgw"), Type: typ, IpAddress: ip, BgpAsn: asn, State: "available", AccountID: acct, Region: reg}
		_ = s.store.Put(ctx, sid, acct, reg, "cgw", c.ID, c)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateCustomerGatewayResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-vpn</requestId><customerGateway><customerGatewayId>%s</customerGatewayId><state>%s</state><type>%s</type><ipAddress>%s</ipAddress><bgpAsn>%s</bgpAsn></customerGateway></CreateCustomerGatewayResponse>`, xmlEsc(c.ID), xmlEsc(c.State), xmlEsc(c.Type), xmlEsc(c.IpAddress), xmlEsc(c.BgpAsn)))
		return true

	case "DescribeCustomerGateways":
		list, _ := ListTypedByAccount[CustomerGateway](ctx, s.store, sid, acct, "cgw")
		var items strings.Builder
		for _, c := range list {
			items.WriteString(fmt.Sprintf(`<item><customerGatewayId>%s</customerGatewayId><state>%s</state><type>%s</type><ipAddress>%s</ipAddress><bgpAsn>%s</bgpAsn></item>`, xmlEsc(c.ID), xmlEsc(c.State), xmlEsc(c.Type), xmlEsc(c.IpAddress), xmlEsc(c.BgpAsn)))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeCustomerGatewaysResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-vpn</requestId><customerGatewaySet>%s</customerGatewaySet></DescribeCustomerGatewaysResponse>`, items.String()))
		return true

	case "DeleteCustomerGateway":
		_ = s.store.Delete(ctx, sid, "cgw", r.FormValue("CustomerGatewayId"))
		writeEC2XML(w, http.StatusOK, `<DeleteCustomerGatewayResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-vpn</requestId><return>true</return></DeleteCustomerGatewayResponse>`)
		return true

	case "CreateVpnConnection":
		typ := r.FormValue("Type")
		if typ == "" {
			typ = "ipsec.1"
		}
		tgwID := strings.TrimSpace(r.FormValue("TransitGatewayId"))
		vgwID := strings.TrimSpace(r.FormValue("VpnGatewayId"))
		vc := VpnConnection{
			ID:                vpnRandID("vpn"),
			Type:              typ,
			State:             "available",
			VpnGatewayID:      vgwID,
			TransitGatewayID:  tgwID,
			CustomerGatewayID: r.FormValue("CustomerGatewayId"),
			AccountID:         acct,
			Region:            reg,
		}
		if cidr := strings.TrimSpace(r.FormValue("DestinationCidrBlock")); cidr != "" {
			vc.StaticRoutes = append(vc.StaticRoutes, cidr)
		}
		_ = s.store.Put(ctx, sid, acct, reg, "vpn", vc.ID, vc)
		if vgwID != "" {
			s.syncVgwPropagatedRoutes(ctx, sid, acct, reg, vgwID)
		}
		// Automatically record a TGW VPN attachment when TransitGatewayId is supplied (T48).
		if tgwID != "" {
			att := TransitGatewayVpcAttachment{
				ID:               vpnRandID("tgw-attach"),
				TransitGatewayID: tgwID,
				VpcID:            vc.ID,
				AccountID:        acct,
				Region:           reg,
				State:            "available",
			}
			_ = s.store.Put(ctx, sid, acct, reg, "tgw_vpn_attach", att.ID, att)
			s.emit(sid, "tgw", tgwID)
		}
		attached := s.isVPNAttached(ctx, sid, vc)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateVpnConnectionResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-vpn</requestId><vpnConnection>%s</vpnConnection></CreateVpnConnectionResponse>`, formatVPNConnXML(vc, attached)))
		return true

	case "DescribeVpnConnections":
		list, _ := ListTypedByAccount[VpnConnection](ctx, s.store, sid, acct, "vpn")
		var items strings.Builder
		for _, vc := range list {
			items.WriteString("<item>" + formatVPNConnXML(vc, s.isVPNAttached(ctx, sid, vc)) + "</item>")
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeVpnConnectionsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-vpn</requestId><vpnConnectionSet>%s</vpnConnectionSet></DescribeVpnConnectionsResponse>`, items.String()))
		return true

	case "DeleteVpnConnection":
		vpnID := r.FormValue("VpnConnectionId")
		var vc VpnConnection
		had := false
		if ok, _ := s.store.Get(ctx, sid, "vpn", vpnID, &vc); ok {
			had = true
		}
		_ = s.store.Delete(ctx, sid, "vpn", vpnID)
		if had && vc.VpnGatewayID != "" {
			s.syncVgwPropagatedRoutes(ctx, sid, acct, reg, vc.VpnGatewayID)
		}
		writeEC2XML(w, http.StatusOK, `<DeleteVpnConnectionResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-vpn</requestId><return>true</return></DeleteVpnConnectionResponse>`)
		return true
	}
	return false
}

func (s *Service) isVPNAttached(ctx context.Context, sid string, vc VpnConnection) bool {
	if vc.TransitGatewayID != "" {
		return true
	}
	if vc.VpnGatewayID == "" {
		return false
	}
	var vgw VpnGateway
	if ok, _ := s.store.Get(ctx, sid, "vgw", vc.VpnGatewayID, &vgw); ok {
		return vgw.VpcID != ""
	}
	// Backwards-compatible default when referencing an external/synthetic VGW ID not stored locally.
	return true
}

func formatVPNConnXML(vc VpnConnection, attached bool) string {
	status := "DOWN"
	msg := "VGW NOT ATTACHED"
	if attached {
		status = "UP"
		msg = "IPSEC IS UP"
	}
	routeCount := len(vc.StaticRoutes)
	if routeCount == 0 && attached {
		routeCount = 1
	}
	var routesXML strings.Builder
	for _, cidr := range vc.StaticRoutes {
		fmt.Fprintf(&routesXML, `<item><destinationCidrBlock>%s</destinationCidrBlock><state>available</state></item>`, xmlEsc(cidr))
	}
	tgwXML := ""
	if vc.TransitGatewayID != "" {
		tgwXML = fmt.Sprintf(`<transitGatewayId>%s</transitGatewayId>`, xmlEsc(vc.TransitGatewayID))
	}
	return fmt.Sprintf(`<vpnConnectionId>%s</vpnConnectionId><state>%s</state><type>%s</type><vpnGatewayId>%s</vpnGatewayId>%s<customerGatewayId>%s</customerGatewayId><routes>%s</routes><vgwTelemetry><item><outsideIpAddress>198.51.100.10</outsideIpAddress><status>%s</status><statusMessage>%s</statusMessage><acceptedRouteCount>%d</acceptedRouteCount></item><item><outsideIpAddress>198.51.100.11</outsideIpAddress><status>%s</status><statusMessage>%s</statusMessage><acceptedRouteCount>%d</acceptedRouteCount></item></vgwTelemetry>`,
		xmlEsc(vc.ID), xmlEsc(vc.State), xmlEsc(vc.Type), xmlEsc(vc.VpnGatewayID), tgwXML, xmlEsc(vc.CustomerGatewayID), routesXML.String(), status, msg, routeCount, status, msg, routeCount)
}
