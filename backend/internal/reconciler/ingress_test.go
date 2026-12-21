package reconciler

import (
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

func TestParseAndResolveIngressTarget(t *testing.T) {
	rec := New(nil, nil, Config{})
	rec.routerByVPC["s1|vpc-1"] = "router-1"
	rec.updateIngressMap("s1", nil, []ec2cp.Instance{
		{ID: "i-1", VpcID: "vpc-1", State: "running", PublicIP: "203.0.113.10", PrivateIP: "10.0.1.5"},
	})

	cases := []struct {
		host     string
		wantOK   bool
		wantPort int
		wantIP   string
	}{
		{"203-0-113-10.ingress.localhost:8080", true, 80, "10.0.1.5"},
		{"203.0.113.10.ingress.localhost:8080", true, 80, "10.0.1.5"},
		{"203-0-113-10-p8080.ingress.localhost:8080", true, 8080, "10.0.1.5"},
		{"p3000.203-0-113-10.ingress.localhost:8080", true, 3000, "10.0.1.5"},
		{"203-0-113-10-p0.ingress.localhost:8080", false, 0, ""},
		{"203-0-113-10-p99999.ingress.localhost:8080", false, 0, ""},
		{"p0.203-0-113-10.ingress.localhost:8080", false, 0, ""},
		{"203-0-113-99.ingress.localhost:8080", false, 0, ""},
		{"example.com", false, 0, ""},
	}
	for _, tc := range cases {
		rn, ip, port, ok := rec.ResolveIngressTargetForSession("s1", tc.host)
		if ok != tc.wantOK || port != tc.wantPort || (ok && (ip != tc.wantIP || rn != "router-1")) {
			t.Errorf("ResolveIngressTargetForSession(%q) = (%q, %q, %d, %v), want (router-1, %q, %d, %v)",
				tc.host, rn, ip, port, ok, tc.wantIP, tc.wantPort, tc.wantOK)
		}
		_, ip2, port2, ok2 := rec.ResolveIngressTarget(tc.host)
		if ok2 != tc.wantOK || port2 != tc.wantPort || (ok2 && ip2 != tc.wantIP) {
			t.Errorf("ResolveIngressTarget(%q) = (%q, %d, %v), want (%q, %d, %v)",
				tc.host, ip2, port2, ok2, tc.wantIP, tc.wantPort, tc.wantOK)
		}
	}
}

func TestBuildPublicIPScript(t *testing.T) {
	empty := buildPublicIPScript("10.0.0.0/16", nil, true, "aws-arena-core")
	if !strings.Contains(empty, "nft delete table ip arena_public_ip") {
		t.Fatalf("expected cleanup when empty, got: %s", empty)
	}

	script := buildPublicIPScript("10.0.0.0/16", []publicIPMapping{
		{PublicIP: "203.0.113.10", PrivateIP: "10.0.1.5", InPublicSubnet: true},
		{PublicIP: "203.0.113.11", PrivateIP: "10.0.2.5", InPublicSubnet: false},
	}, true, "aws-arena-core")

	want := []string{
		"nft add rule ip arena_public_ip prerouting ip daddr 203.0.113.10 dnat to 10.0.1.5",
		"nft add rule ip arena_public_ip postrouting ip saddr 10.0.0.0/16 ip daddr 10.0.1.5 masquerade",
		"nft add rule ip arena_public_ip prerouting ip daddr 203.0.113.11 dnat to 10.0.2.5",
		"ip saddr 10.0.1.5/32 masquerade",
	}
	for _, w := range want {
		if !strings.Contains(script, w) {
			t.Errorf("expected script to contain %q, got:\n%s", w, script)
		}
	}
	if strings.Contains(script, "ip saddr 10.0.2.5/32 masquerade") {
		t.Errorf("private subnet instance must NOT get direct IGW egress masquerade:\n%s", script)
	}
}
