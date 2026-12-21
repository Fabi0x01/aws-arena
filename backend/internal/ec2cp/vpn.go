package ec2cp

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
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
	ID                string `json:"id"`
	Type              string `json:"type"`
	State             string `json:"state"`
	VpnGatewayID      string `json:"vpnGatewayId"`
	CustomerGatewayID string `json:"customerGatewayId"`
	AccountID         string `json:"accountId"`
	Region            string `json:"region"`
}

func vpnRandID(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return prefix + "-" + hex.EncodeToString(b)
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
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<AttachVpnGatewayResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-vpn</requestId><attachment><vpcId>%s</vpcId><state>attached</state></attachment></AttachVpnGatewayResponse>`, xmlEsc(vpcID)))
		return true

	case "DeleteVpnGateway":
		_ = s.store.Delete(ctx, sid, "vgw", r.FormValue("VpnGatewayId"))
		writeEC2XML(w, http.StatusOK, `<DeleteVpnGatewayResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-vpn</requestId><return>true</return></DeleteVpnGatewayResponse>`)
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
		vc := VpnConnection{
			ID:                vpnRandID("vpn"),
			Type:              typ,
			State:             "available",
			VpnGatewayID:      r.FormValue("VpnGatewayId"),
			CustomerGatewayID: r.FormValue("CustomerGatewayId"),
			AccountID:         acct,
			Region:            reg,
		}
		_ = s.store.Put(ctx, sid, acct, reg, "vpn", vc.ID, vc)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateVpnConnectionResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-vpn</requestId><vpnConnection>%s</vpnConnection></CreateVpnConnectionResponse>`, formatVPNConnXML(vc)))
		return true

	case "DescribeVpnConnections":
		list, _ := ListTypedByAccount[VpnConnection](ctx, s.store, sid, acct, "vpn")
		var items strings.Builder
		for _, vc := range list {
			items.WriteString("<item>" + formatVPNConnXML(vc) + "</item>")
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeVpnConnectionsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-vpn</requestId><vpnConnectionSet>%s</vpnConnectionSet></DescribeVpnConnectionsResponse>`, items.String()))
		return true

	case "DeleteVpnConnection":
		_ = s.store.Delete(ctx, sid, "vpn", r.FormValue("VpnConnectionId"))
		writeEC2XML(w, http.StatusOK, `<DeleteVpnConnectionResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>req-vpn</requestId><return>true</return></DeleteVpnConnectionResponse>`)
		return true
	}
	return false
}

func formatVPNConnXML(vc VpnConnection) string {
	return fmt.Sprintf(`<vpnConnectionId>%s</vpnConnectionId><state>%s</state><type>%s</type><vpnGatewayId>%s</vpnGatewayId><customerGatewayId>%s</customerGatewayId><vgwTelemetry><item><outsideIpAddress>198.51.100.10</outsideIpAddress><status>UP</status><statusMessage>IPSEC IS UP</statusMessage><acceptedRouteCount>1</acceptedRouteCount></item><item><outsideIpAddress>198.51.100.11</outsideIpAddress><status>UP</status><statusMessage>IPSEC IS UP</statusMessage><acceptedRouteCount>1</acceptedRouteCount></item></vgwTelemetry>`,
		xmlEsc(vc.ID), xmlEsc(vc.State), xmlEsc(vc.Type), xmlEsc(vc.VpnGatewayID), xmlEsc(vc.CustomerGatewayID))
}
