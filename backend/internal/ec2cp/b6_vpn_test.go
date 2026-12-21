package ec2cp

import (
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestB6SiteToSiteVPN(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "vpn.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	svc := NewService(NewStore(d), nil, nil, nil)
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "123456789012"}

	code, vgwXML := callEC2Form(t, svc, "CreateVpnGateway", url.Values{"Type": {"ipsec.1"}}, caller)
	if code != 200 || !strings.Contains(vgwXML, "vgw-") {
		t.Fatalf("CreateVpnGateway failed: %d %s", code, vgwXML)
	}
	code, cgwXML := callEC2Form(t, svc, "CreateCustomerGateway", url.Values{"Type": {"ipsec.1"}, "IpAddress": {"203.0.113.5"}, "BgpAsn": {"65000"}}, caller)
	if code != 200 || !strings.Contains(cgwXML, "cgw-") {
		t.Fatalf("CreateCustomerGateway failed: %d %s", code, cgwXML)
	}
	code, vpnXML := callEC2Form(t, svc, "CreateVpnConnection", url.Values{"Type": {"ipsec.1"}, "VpnGatewayId": {"vgw-1"}, "CustomerGatewayId": {"cgw-1"}}, caller)
	if code != 200 || !strings.Contains(vpnXML, "<status>UP</status>") {
		t.Fatalf("CreateVpnConnection failed: %d %s", code, vpnXML)
	}
	code, descXML := callEC2Form(t, svc, "DescribeVpnConnections", url.Values{}, caller)
	if code != 200 || !strings.Contains(descXML, "198.51.100.10") || !strings.Contains(descXML, "198.51.100.11") {
		t.Fatalf("DescribeVpnConnections missing telemetry: %d %s", code, descXML)
	}
}

func TestVPNVgwPropagationAndTunnelTelemetry(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "vpn-prop.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	svc := NewService(NewStore(d), nil, nil, nil)
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "123456789012"}

	_, vpcXML := callEC2Form(t, svc, "CreateVpc", url.Values{"CidrBlock": {"10.0.0.0/16"}}, caller)
	vpcID := extractXMLTag(vpcXML, "vpcId")
	_, rtbXML := callEC2Form(t, svc, "CreateRouteTable", url.Values{"VpcId": {vpcID}}, caller)
	rtbID := extractXMLTag(rtbXML, "routeTableId")
	_, vgwXML := callEC2Form(t, svc, "CreateVpnGateway", url.Values{"Type": {"ipsec.1"}}, caller)
	vgwID := extractXMLTag(vgwXML, "vpnGatewayId")
	_, cgwXML := callEC2Form(t, svc, "CreateCustomerGateway", url.Values{"Type": {"ipsec.1"}, "IpAddress": {"203.0.113.9"}, "BgpAsn": {"65010"}}, caller)
	cgwID := extractXMLTag(cgwXML, "customerGatewayId")

	// Before AttachVpnGateway, tunnel status should be DOWN.
	code, vpnXML := callEC2Form(t, svc, "CreateVpnConnection", url.Values{"Type": {"ipsec.1"}, "VpnGatewayId": {vgwID}, "CustomerGatewayId": {cgwID}}, caller)
	vpnID := extractXMLTag(vpnXML, "vpnConnectionId")
	if code != 200 || !strings.Contains(vpnXML, "<status>DOWN</status>") {
		t.Fatalf("expected DOWN when VGW detached: %d %s", code, vpnXML)
	}
	callEC2Form(t, svc, "CreateVpnConnectionRoute", url.Values{"VpnConnectionId": {vpnID}, "DestinationCidrBlock": {"192.168.10.0/24"}}, caller)
	callEC2Form(t, svc, "AttachVpnGateway", url.Values{"VpnGatewayId": {vgwID}, "VpcId": {vpcID}}, caller)
	code, upXML := callEC2Form(t, svc, "DescribeVpnConnections", url.Values{}, caller)
	if code != 200 || !strings.Contains(upXML, "<status>UP</status>") || !strings.Contains(upXML, "<acceptedRouteCount>1</acceptedRouteCount>") {
		t.Fatalf("expected UP with 1 accepted route after attach: %d %s", code, upXML)
	}
	// Enable VGW route propagation and verify route appears in RouteTable.
	code, _ = callEC2Form(t, svc, "EnableVgwRoutePropagation", url.Values{"RouteTableId": {rtbID}, "GatewayId": {vgwID}}, caller)
	if code != 200 {
		t.Fatalf("EnableVgwRoutePropagation failed: %d", code)
	}
	_, rtbDesc := callEC2Form(t, svc, "DescribeRouteTables", url.Values{"RouteTableId.1": {rtbID}}, caller)
	if !strings.Contains(rtbDesc, "192.168.10.0/24") || !strings.Contains(rtbDesc, vgwID) {
		t.Fatalf("expected propagated route in rtb: %s", rtbDesc)
	}
	// Detach removes propagated routes and sets tunnel back to DOWN.
	callEC2Form(t, svc, "DetachVpnGateway", url.Values{"VpnGatewayId": {vgwID}}, caller)
	_, rtbAfter := callEC2Form(t, svc, "DescribeRouteTables", url.Values{"RouteTableId.1": {rtbID}}, caller)
	if strings.Contains(rtbAfter, "192.168.10.0/24") {
		t.Fatalf("expected propagated route removed on detach: %s", rtbAfter)
	}
	_, downXML := callEC2Form(t, svc, "DescribeVpnConnections", url.Values{}, caller)
	if !strings.Contains(downXML, "<status>DOWN</status>") {
		t.Fatalf("expected DOWN after detach: %s", downXML)
	}
	// DisableVgwRoutePropagation cleans propagatingVgwSet.
	callEC2Form(t, svc, "DisableVgwRoutePropagation", url.Values{"RouteTableId": {rtbID}, "GatewayId": {vgwID}}, caller)
	_, rtbDis := callEC2Form(t, svc, "DescribeRouteTables", url.Values{"RouteTableId.1": {rtbID}}, caller)
	if strings.Contains(rtbDis, "<gatewayId>"+vgwID+"</gatewayId>") {
		t.Fatalf("expected vgw removed from propagatingVgwSet: %s", rtbDis)
	}
}
