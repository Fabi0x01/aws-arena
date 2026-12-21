package reconciler

import (
	"context"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

func TestReconcilerB1CopySnapshotScopedNATAndDNSMXSRV(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	fake := dockerctl.NewFakeClient()
	st := ec2cp.NewStore(d)
	rec := New(fake, st, Config{RouterImage: "aws-arena/vpc-router:local"})

	// 1. CopyEBSSnapshot creates destination volume and runs CopyVolume.
	sid := "sess-rec-b1"
	_ = fake.EnsureVolume(ctx, ebsSnapshotVolumeName(sid, "snap-1"), map[string]string{"aws-arena.session": sid})
	if err := rec.CopyEBSSnapshot(ctx, sid, "snap-1", "snap-2"); err != nil {
		t.Fatalf("CopyEBSSnapshot failed: %v", err)
	}

	// 2. Scoped NAT script masquerades only listed CIDRs, not unrelated subnets.
	nat := buildNATScriptScoped([]string{"10.0.2.0/24"}, nil, true, "aws-arena-core")
	if !strings.Contains(nat, "ip saddr 10.0.2.0/24 masquerade") || strings.Contains(nat, "ip saddr 10.0.0.0/16") {
		t.Fatalf("expected scoped NAT masquerade rule, got:\n%s", nat)
	}

	// 3. DNS config emits mx-host, srv-host, ptr-record safely.
	script := buildRoute53DNSScript([]Route53Record{
		{Name: "app.local.", Type: "MX", Values: []string{"10 mx.app.local."}},
		{Name: "_http._tcp.app.local.", Type: "SRV", Values: []string{"10 5 8080 web.app.local."}},
		{Name: "1.0.0.10.in-addr.arpa.", Type: "PTR", Values: []string{"web.app.local."}},
	})
	for _, want := range []string{
		"mx-host=app.local,mx.app.local,10",
		"srv-host=_http._tcp.app.local,web.app.local,8080,10,5",
		"ptr-record=1.0.0.10.in-addr.arpa,web.app.local",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("expected dnsmasq script to contain %q, got:\n%s", want, script)
		}
	}
}
