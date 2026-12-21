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
