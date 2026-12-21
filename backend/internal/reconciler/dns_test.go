package reconciler

import (
	"strings"
	"testing"
)

func TestBuildRoute53DNSScript(t *testing.T) {
	script := buildRoute53DNSScript([]Route53Record{
		{Name: "api.arena.internal.", Type: "A", Values: []string{"10.0.1.10", "not-an-ip"}},
		{Name: "v6.arena.internal.", Type: "AAAA", Values: []string{"fd00::1"}},
		{Name: "www.arena.internal.", Type: "CNAME", Values: []string{"api.arena.internal."}},
		{Name: "txt.arena.internal.", Type: "TXT", Values: []string{`"hello $(id) world"`}},
		{Name: "corp.example.com.", Type: "FORWARD", Values: []string{"192.168.10.53", "192.168.10.54#5353"}},
		{Name: "bad;rm -rf /", Type: "A", Values: []string{"10.0.1.20"}},
		{Name: "evil.internal.", Type: "CNAME", Values: []string{"foo\naddress=/google.com/1.2.3.4"}},
	})
	for _, want := range []string{
		"host-record=api.arena.internal,10.0.1.10",
		"host-record=v6.arena.internal,fd00::1",
		"cname=www.arena.internal,api.arena.internal",
		`txt-record=txt.arena.internal,"hello (id) world"`,
		"server=/corp.example.com/192.168.10.53",
		"server=/corp.example.com/192.168.10.54#5353",
		"cmp -s /etc/dnsmasq.d/arena-route53.conf.new /etc/dnsmasq.d/arena-route53.conf",
		"dnsmasq --test --conf-dir=",
		"pgrep -x dnsmasq",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("expected %q in script:\n%s", want, script)
		}
	}
	for _, bad := range []string{"not-an-ip", "bad;rm -rf /", "address=/google.com", "$(id)"} {
		if strings.Contains(script, bad) {
			t.Fatalf("unexpected injected token %q in script:\n%s", bad, script)
		}
	}
	empty := buildRoute53DNSScript(nil)
	if !strings.Contains(empty, "arena-route53.conf.new") {
		t.Fatalf("expected cleanup script for empty records")
	}
}
