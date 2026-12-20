package reconciler

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

func openTestStore(t *testing.T, name string) *ec2cp.Store {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), name))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return ec2cp.NewStore(d)
}

func TestM18MultiSubnetNACLIndependentTablesAndCleanup(t *testing.T) {
	store := openTestStore(t, "m18-nacl.db")
	ctx := context.Background()
	sid := "s-m18-nacl"

	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", CidrBlock: "10.0.0.0/16", Region: "us-east-1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "subnet", "subnet-a", ec2cp.Subnet{ID: "subnet-a", VpcID: "vpc-1", CidrBlock: "10.0.1.0/24", RouterIP: "10.0.1.1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "subnet", "subnet-b", ec2cp.Subnet{ID: "subnet-b", VpcID: "vpc-1", CidrBlock: "10.0.2.0/24", RouterIP: "10.0.2.1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "nacl", "acl-shared", ec2cp.NetworkAcl{
		ID:        "acl-shared",
		VpcID:     "vpc-1",
		SubnetIDs: []string{"subnet-a", "subnet-b"},
		Entries: []ec2cp.NACLEntry{
			{RuleNumber: 100, Protocol: "6", Action: "allow", Egress: false, CidrBlock: "0.0.0.0/0", FromPort: 443, ToPort: 443},
			{RuleNumber: 32767, Protocol: "-1", Action: "deny", Egress: false, CidrBlock: "0.0.0.0/0"},
		},
	})

	var execs []string
	fake := dockerctl.NewFakeClient()
	_, _ = fake.EnsureNetwork(ctx, "aws-arena-mgmt", "172.30.0.0/24", false, nil)
	fake.ExecFn = func(_ context.Context, _ string, cmd []string) (string, string, int, error) {
		execs = append(execs, strings.Join(cmd, " "))
		return "", "", 0, nil
	}
	r := New(fake, store, Config{RouterImage: "aws-arena/vpc-router:local"})
	if err := r.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("ReconcileNow: %v", err)
	}

	joined := strings.Join(execs, "\n")
	if !strings.Contains(joined, "nft flush table ip arena_nacl_subnet_a") {
		t.Fatalf("expected dedicated table arena_nacl_subnet_a:\n%s", joined)
	}
	if !strings.Contains(joined, "nft flush table ip arena_nacl_subnet_b") {
		t.Fatalf("expected dedicated table arena_nacl_subnet_b:\n%s", joined)
	}
	if !strings.Contains(joined, "ip daddr 10.0.1.0/24") || !strings.Contains(joined, "ip daddr 10.0.2.0/24") {
		t.Fatalf("expected both subnet CIDRs preserved independently:\n%s", joined)
	}

	// Disassociate subnet-b -> its table must be deleted while subnet-a stays intact.
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "nacl", "acl-shared", ec2cp.NetworkAcl{
		ID:        "acl-shared",
		VpcID:     "vpc-1",
		SubnetIDs: []string{"subnet-a"},
		Entries: []ec2cp.NACLEntry{
			{RuleNumber: 100, Protocol: "6", Action: "allow", Egress: false, CidrBlock: "0.0.0.0/0", FromPort: 443, ToPort: 443},
		},
	})
	execs = nil
	if err := r.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("ReconcileNow disassoc: %v", err)
	}
	joined = strings.Join(execs, "\n")
	if !strings.Contains(joined, "nft delete table ip arena_nacl_subnet_b") {
		t.Fatalf("expected stale table arena_nacl_subnet_b deleted:\n%s", joined)
	}
	if strings.Contains(joined, "nft delete table ip arena_nacl_subnet_a") {
		t.Fatalf("active table arena_nacl_subnet_a must NOT be deleted:\n%s", joined)
	}
}

func TestM18NATGatewayScopedToEgressRequiresIGWRouteAndCleansUp(t *testing.T) {
	store := openTestStore(t, "m18-nat.db")
	ctx := context.Background()
	sid := "s-m18-nat"

	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", CidrBlock: "10.1.0.0/16", Region: "us-east-1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "subnet", "sub-pub", ec2cp.Subnet{ID: "sub-pub", VpcID: "vpc-1", CidrBlock: "10.1.1.0/24", RouterIP: "10.1.1.1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "subnet", "sub-priv", ec2cp.Subnet{ID: "sub-priv", VpcID: "vpc-1", CidrBlock: "10.1.2.0/24", RouterIP: "10.1.2.1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "igw", "igw-1", ec2cp.InternetGateway{ID: "igw-1", VpcID: "vpc-1"})
	// Only sub-pub has a 0.0.0.0/0 -> igw-1 route.
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "rtb", "rtb-pub", ec2cp.RouteTable{
		ID: "rtb-pub", VpcID: "vpc-1", SubnetIDs: []string{"sub-pub"},
		Routes: []ec2cp.Route{{DestinationCidrBlock: "0.0.0.0/0", GatewayID: "igw-1"}},
	})

	// Case 1: NAT GW in private subnet (no IGW route) must NOT configure masquerade.
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "nat", "nat-bad", ec2cp.NatGateway{
		ID: "nat-bad", VpcID: "vpc-1", SubnetID: "sub-priv", State: "available",
	})
	var execs []string
	fake := dockerctl.NewFakeClient()
	_, _ = fake.EnsureNetwork(ctx, "aws-arena-mgmt", "172.30.0.0/24", false, nil)
	fake.ExecFn = func(_ context.Context, _ string, cmd []string) (string, string, int, error) {
		execs = append(execs, strings.Join(cmd, " "))
		return "", "", 0, nil
	}
	r := New(fake, store, Config{RouterImage: "aws-arena/vpc-router:local", AirGapped: false})
	if err := r.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("ReconcileNow bad NAT: %v", err)
	}
	joined := strings.Join(execs, "\n")
	if strings.Contains(joined, "masquerade") {
		t.Fatalf("NAT GW in subnet lacking IGW route must NOT add masquerade:\n%s", joined)
	}
	if !strings.Contains(joined, "nft delete table ip arena_nat") {
		t.Fatalf("expected arena_nat deleted when zero valid NAT GWs exist:\n%s", joined)
	}

	// Case 2: Valid NAT GW in sub-pub (state available + IGW route) -> scoped to egress iface, never oifname != lo.
	_ = store.Delete(ctx, sid, "nat", "nat-bad")
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "nat", "nat-good", ec2cp.NatGateway{
		ID: "nat-good", VpcID: "vpc-1", SubnetID: "sub-pub", State: "available",
	})
	execs = nil
	if err := r.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("ReconcileNow good NAT: %v", err)
	}
	joined = strings.Join(execs, "\n")
	if strings.Contains(joined, "oifname != lo") {
		t.Fatalf("NAT masquerade must NEVER use oifname != lo:\n%s", joined)
	}
	if !strings.Contains(joined, "nft flush table ip arena_nat") || !strings.Contains(joined, "ip saddr 10.1.0.0/16 masquerade") {
		t.Fatalf("expected flushed arena_nat with egress-scoped masquerade:\n%s", joined)
	}

	// Case 3: Deleting NAT GW flushes/deletes arena_nat.
	_ = store.Delete(ctx, sid, "nat", "nat-good")
	execs = nil
	if err := r.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("ReconcileNow deleted NAT: %v", err)
	}
	joined = strings.Join(execs, "\n")
	if !strings.Contains(joined, "nft delete table ip arena_nat") {
		t.Fatalf("expected arena_nat deleted after NAT GW removal:\n%s", joined)
	}
}

func TestM18VPCPeeringDeterministicIPsBothRoutesAndCleanup(t *testing.T) {
	store := openTestStore(t, "m18-pcx.db")
	ctx := context.Background()
	sid := "s-m18-pcx"

	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "vpc", "vpc-a", ec2cp.VPC{ID: "vpc-a", CidrBlock: "10.10.0.0/16", Region: "us-east-1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "vpc", "vpc-b", ec2cp.VPC{ID: "vpc-b", CidrBlock: "10.20.0.0/16", Region: "us-east-1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "subnet", "sub-a", ec2cp.Subnet{ID: "sub-a", VpcID: "vpc-a", CidrBlock: "10.10.1.0/24", RouterIP: "10.10.1.1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "subnet", "sub-b", ec2cp.Subnet{ID: "sub-b", VpcID: "vpc-b", CidrBlock: "10.20.1.0/24", RouterIP: "10.20.1.1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "peering", "pcx-1", ec2cp.VpcPeering{
		ID: "pcx-1", RequesterVpcID: "vpc-a", AccepterVpcID: "vpc-b", Status: "active",
	})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "rtb", "rtb-a", ec2cp.RouteTable{
		ID: "rtb-a", VpcID: "vpc-a", IsMain: true,
		Routes: []ec2cp.Route{{DestinationCidrBlock: "10.20.0.0/16", VpcPeeringConnectionID: "pcx-1"}},
	})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "rtb", "rtb-b", ec2cp.RouteTable{
		ID: "rtb-b", VpcID: "vpc-b", IsMain: true,
		Routes: []ec2cp.Route{{DestinationCidrBlock: "10.10.0.0/16", VpcPeeringConnectionID: "pcx-1"}},
	})

	execByRouter := map[string][]string{}
	fake := dockerctl.NewFakeClient()
	_, _ = fake.EnsureNetwork(ctx, "aws-arena-mgmt", "172.30.0.0/24", false, nil)
	fake.ExecFn = func(_ context.Context, ctr string, cmd []string) (string, string, int, error) {
		execByRouter[ctr] = append(execByRouter[ctr], strings.Join(cmd, " "))
		return "", "", 0, nil
	}
	r := New(fake, store, Config{RouterImage: "aws-arena/vpc-router:local"})
	if err := r.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("ReconcileNow: %v", err)
	}

	peerNet := "aws-arena-pcx-" + sid + "-pcx-1"
	netSpec, ok := fake.Networks[peerNet]
	if !ok {
		t.Fatalf("expected peering network %s created", peerNet)
	}
	if netSpec.Subnet != "100.65.1.0/30" {
		t.Fatalf("expected peering subnet 100.65.1.0/30, got %q", netSpec.Subnet)
	}
	rA := "aws-arena-router-" + sid + "-vpc-a"
	rB := "aws-arena-router-" + sid + "-vpc-b"
	if netSpec.Containers[rA] != "100.65.1.1" || netSpec.Containers[rB] != "100.65.1.2" {
		t.Fatalf("expected deterministic /30 peering IPs (.1 / .2), got %v", netSpec.Containers)
	}
	if !strings.Contains(strings.Join(execByRouter[rA], "\n"), "ip route replace 10.20.0.0/16 via 100.65.1.2") {
		t.Fatalf("expected route to vpc-b via 100.65.1.2 on rA:\n%s", strings.Join(execByRouter[rA], "\n"))
	}
	if !strings.Contains(strings.Join(execByRouter[rB], "\n"), "ip route replace 10.10.0.0/16 via 100.65.1.1") {
		t.Fatalf("expected route to vpc-a via 100.65.1.1 on rB:\n%s", strings.Join(execByRouter[rB], "\n"))
	}

	// Delete peering -> routes removed and peering network disconnected & deleted.
	_ = store.Delete(ctx, sid, "peering", "pcx-1")
	execByRouter = map[string][]string{}
	if err := r.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("ReconcileNow delete pcx: %v", err)
	}
	if _, stillExists := fake.Networks[peerNet]; stillExists {
		t.Fatalf("expected peering network %s deleted after peering removal", peerNet)
	}
	if !strings.Contains(strings.Join(execByRouter[rA], "\n"), "ip route del 10.20.0.0/16") {
		t.Fatalf("expected route 10.20.0.0/16 deleted on rA:\n%s", strings.Join(execByRouter[rA], "\n"))
	}
	if !strings.Contains(strings.Join(execByRouter[rB], "\n"), "ip route del 10.10.0.0/16") {
		t.Fatalf("expected route 10.10.0.0/16 deleted on rB:\n%s", strings.Join(execByRouter[rB], "\n"))
	}
}

func TestM18TGWDefaultRouteUsesPolicyRoutingTable100(t *testing.T) {
	store := openTestStore(t, "m18-tgw.db")
	ctx := context.Background()
	sid := "s-m18-tgw"

	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "vpc", "vpc-spoke", ec2cp.VPC{ID: "vpc-spoke", CidrBlock: "10.10.0.0/16", Region: "us-east-1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "vpc", "vpc-egress", ec2cp.VPC{ID: "vpc-egress", CidrBlock: "10.20.0.0/16", Region: "us-east-1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "subnet", "sub-priv", ec2cp.Subnet{ID: "sub-priv", VpcID: "vpc-spoke", CidrBlock: "10.10.1.0/24", RouterIP: "10.10.1.1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "subnet", "sub-egress", ec2cp.Subnet{ID: "sub-egress", VpcID: "vpc-egress", CidrBlock: "10.20.1.0/24", RouterIP: "10.20.1.1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "rtb", "rtb-spoke", ec2cp.RouteTable{
		ID: "rtb-spoke", VpcID: "vpc-spoke", SubnetIDs: []string{"sub-priv"},
		Routes: []ec2cp.Route{{DestinationCidrBlock: "0.0.0.0/0", TransitGatewayID: "tgw-1"}},
	})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw", "tgw-1", ec2cp.TransitGateway{ID: "tgw-1", State: "available"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw_attach", "att-spoke", ec2cp.TransitGatewayVpcAttachment{ID: "att-spoke", TransitGatewayID: "tgw-1", VpcID: "vpc-spoke", State: "available", AssociationRouteTableID: "tgw-rtb-1", CreatedAt: "2026-12-20T00:00:01Z"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw_attach", "att-egress", ec2cp.TransitGatewayVpcAttachment{ID: "att-egress", TransitGatewayID: "tgw-1", VpcID: "vpc-egress", State: "available", AssociationRouteTableID: "tgw-rtb-1", CreatedAt: "2026-12-20T00:00:02Z"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw_rtb", "tgw-rtb-1", ec2cp.TransitGatewayRouteTable{
		ID: "tgw-rtb-1", TransitGatewayID: "tgw-1", State: "available",
		AssociatedAttachmentIDs: []string{"att-spoke", "att-egress"},
		StaticRoutes:            []ec2cp.TransitGatewayRoute{{DestinationCidrBlock: "0.0.0.0/0", AttachmentID: "att-egress", Type: "static", State: "active"}},
	})

	var execs []string
	fake := dockerctl.NewFakeClient()
	_, _ = fake.EnsureNetwork(ctx, "aws-arena-mgmt", "172.30.0.0/24", false, nil)
	fake.ExecFn = func(_ context.Context, _ string, cmd []string) (string, string, int, error) {
		execs = append(execs, strings.Join(cmd, " "))
		return "", "", 0, nil
	}
	r := New(fake, store, Config{RouterImage: "aws-arena/vpc-router:local"})
	if err := r.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("ReconcileNow: %v", err)
	}
	joined := strings.Join(execs, "\n")
	if strings.Contains(joined, "ip route replace 0.0.0.0/0 via") {
		t.Fatalf("must NOT clobber main table default route:\n%s", joined)
	}
	idxPref100 := strings.Index(joined, "ip rule add pref 100 from 10.10.1.0/24 lookup main suppress_prefixlength 0")
	idxPref200 := strings.Index(joined, "ip rule add pref 200 from 10.10.1.0/24 lookup 100")
	if idxPref100 < 0 || idxPref200 < 0 || idxPref100 > idxPref200 {
		t.Fatalf("expected pref 100 suppress_prefixlength 0 before pref 200 lookup 100:\n%s", joined)
	}
	if !strings.Contains(joined, "ip route replace default via 100.64.1.11 table 100") {
		t.Fatalf("expected default route via 100.64.1.11 in table 100:\n%s", joined)
	}

	// Remove static 0.0.0.0/0 route -> both pref 100 and pref 200 rules & table 100 default route must be cleaned up.
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw_rtb", "tgw-rtb-1", ec2cp.TransitGatewayRouteTable{
		ID: "tgw-rtb-1", TransitGatewayID: "tgw-1", State: "available",
		AssociatedAttachmentIDs: []string{"att-spoke", "att-egress"},
	})
	execs = nil
	if err := r.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("ReconcileNow cleanup: %v", err)
	}
	joined = strings.Join(execs, "\n")
	if !strings.Contains(joined, "ip rule del pref 100 from 10.10.1.0/24") || !strings.Contains(joined, "ip rule del pref 200 from 10.10.1.0/24") {
		t.Fatalf("expected pref 100 and pref 200 policy rule cleanup:\n%s", joined)
	}
	if !strings.Contains(joined, "ip route del default table 100") {
		t.Fatalf("expected table 100 default route cleanup:\n%s", joined)
	}
}

func TestM18AlwaysMgmtWithGuardAndTunnelTokenAndVPCERoutesJSON(t *testing.T) {
	store := openTestStore(t, "m18-mgmt.db")
	ctx := context.Background()
	sid := "s-m18-mgmt"

	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", CidrBlock: "10.0.0.0/16", Region: "us-east-1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "subnet", "sub-1", ec2cp.Subnet{ID: "sub-1", VpcID: "vpc-1", CidrBlock: "10.0.1.0/24", RouterIP: "10.0.1.1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "sg", "sg-vpce", ec2cp.SecurityGroup{
		ID: "sg-vpce", VpcID: "vpc-1",
		Ingress: []ec2cp.SGRule{{Protocol: "tcp", FromPort: 4568, ToPort: 4568, CidrIP: "10.0.1.0/24"}},
	})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "vpce", "vpce-kms", ec2cp.VpcEndpoint{
		ID: "vpce-kms", VpcID: "vpc-1", Region: "us-east-1", ServiceName: "com.amazonaws.us-east-1.kms",
		Type: "Interface", SubnetIDs: []string{"sub-1"}, SecurityGroupIDs: []string{"sg-vpce"},
		PrivateDNSEnabled: true, ENIIP: "10.0.1.25",
	})

	var execs []string
	fake := dockerctl.NewFakeClient()
	_, _ = fake.EnsureNetwork(ctx, "aws-arena-mgmt", "172.30.0.0/24", false, nil)
	fake.ExecFn = func(_ context.Context, _ string, cmd []string) (string, string, int, error) {
		s := strings.Join(cmd, " ")
		execs = append(execs, s)
		if strings.Contains(s, "ARENA_MGMT_IP=") {
			return "ARENA_MGMT_IP=172.30.0.9\n", "", 0, nil
		}
		return "", "", 0, nil
	}
	r := New(fake, store, Config{
		RouterImage:         "aws-arena/vpc-router:local",
		GatewayInternalAddr: "aws-arena-core:4568",
		AirGapped:           true,
	})
	if err := r.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("ReconcileNow: %v", err)
	}

	routerName := "aws-arena-router-" + sid + "-vpc-1"
	tok := r.TunnelToken(sid)
	if len(tok) < 32 {
		t.Fatalf("expected cryptographically random hex TunnelToken, got %q", tok)
	}
	if gotIP := r.RouterMgmtIP(sid, "vpc-1"); gotIP != "172.30.0.9" {
		t.Fatalf("expected RouterMgmtIP 172.30.0.9, got %q", gotIP)
	}
	if _, attached := fake.Networks["aws-arena-mgmt"].Containers[routerName]; !attached {
		t.Fatalf("expected router attached to aws-arena-mgmt")
	}
	spec := fake.Containers[routerName]
	joinedEnv := strings.Join(spec.Env, "\n")
	if !strings.Contains(joinedEnv, "ARENA_TUNNEL_TOKEN="+tok) {
		t.Fatalf("expected ARENA_TUNNEL_TOKEN in router env: %v", spec.Env)
	}
	if !strings.Contains(joinedEnv, "ARENA_GATEWAY_INTERNAL_URL=http://aws-arena-core:4568") {
		t.Fatalf("expected ARENA_GATEWAY_INTERNAL_URL in router env: %v", spec.Env)
	}
	if !strings.Contains(joinedEnv, "ARENA_IMDS_UPSTREAM=http://aws-arena-core:4569") {
		t.Fatalf("expected ARENA_IMDS_UPSTREAM in router env: %v", spec.Env)
	}

	joined := strings.Join(execs, "\n")
	for _, want := range []string{
		"arena_mgmt_guard",
		"hook forward",
		"vpce-routes.json.tmp",
		"mv /var/run/arena/vpce-routes.json.tmp /var/run/arena/vpce-routes.json",
		`"vpce_id":"vpce-kms"`,
		`"bind_ip":"10.0.1.25"`,
		"ip addr replace 10.0.1.25/32 dev lo",
		"kill -HUP $(cat /var/run/arena/vpc-agent.pid",
		"rm -f /etc/dnsmasq.d/vpce-*.conf",
		"pkill -x dnsmasq",
		"setsid dnsmasq",
		"arena_vpce_sg",
		"ip daddr 10.0.1.25",
		"ip daddr 10.0.1.1 tcp dport 4568",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q in reconciler execs:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "pkill -HUP dnsmasq") {
		t.Fatalf("must restart dnsmasq, NOT SIGHUP:\n%s", joined)
	}
	if strings.Contains(joined, "socat TCP-LISTEN:4568") {
		t.Fatalf("must NOT run legacy socat VPCE forwarder:\n%s", joined)
	}

	// Remove all VPCEs -> router MUST STAY attached to aws-arena-mgmt, clear arena-vpce.conf, and write empty routes.
	_ = store.Delete(ctx, sid, "vpce", "vpce-kms")
	execs = nil
	if err := r.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("ReconcileNow no VPCE: %v", err)
	}
	if _, attached := fake.Networks["aws-arena-mgmt"].Containers[routerName]; !attached {
		t.Fatalf("router MUST stay attached to aws-arena-mgmt even with zero VPCEs")
	}
	joined = strings.Join(execs, "\n")
	if !strings.Contains(joined, ": > /etc/dnsmasq.d/arena-vpce.conf") {
		t.Fatalf("expected arena-vpce.conf cleared when no VPCEs remain:\n%s", joined)
	}
	if !strings.Contains(joined, `{"routes":[]}`) {
		t.Fatalf("expected empty vpce-routes.json when no VPCEs remain:\n%s", joined)
	}
}

func TestM18TGWDistinctPolicyTablesPerNextHop(t *testing.T) {
	store := openTestStore(t, "m18-tgw-multi.db")
	ctx := context.Background()
	sid := "s-m18-tgw-multi"

	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "vpc", "vpc-spoke", ec2cp.VPC{ID: "vpc-spoke", CidrBlock: "10.10.0.0/16", Region: "us-east-1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "vpc", "vpc-e1", ec2cp.VPC{ID: "vpc-e1", CidrBlock: "10.20.0.0/16", Region: "us-east-1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "vpc", "vpc-e2", ec2cp.VPC{ID: "vpc-e2", CidrBlock: "10.30.0.0/16", Region: "us-east-1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "subnet", "sub-a", ec2cp.Subnet{ID: "sub-a", VpcID: "vpc-spoke", CidrBlock: "10.10.1.0/24", RouterIP: "10.10.1.1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "subnet", "sub-b", ec2cp.Subnet{ID: "sub-b", VpcID: "vpc-spoke", CidrBlock: "10.10.2.0/24", RouterIP: "10.10.2.1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "subnet", "sub-e1", ec2cp.Subnet{ID: "sub-e1", VpcID: "vpc-e1", CidrBlock: "10.20.1.0/24", RouterIP: "10.20.1.1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "subnet", "sub-e2", ec2cp.Subnet{ID: "sub-e2", VpcID: "vpc-e2", CidrBlock: "10.30.1.0/24", RouterIP: "10.30.1.1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "rtb", "rtb-a", ec2cp.RouteTable{
		ID: "rtb-a", VpcID: "vpc-spoke", SubnetIDs: []string{"sub-a"},
		Routes: []ec2cp.Route{{DestinationCidrBlock: "0.0.0.0/0", TransitGatewayID: "tgw-1"}},
	})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "rtb", "rtb-b", ec2cp.RouteTable{
		ID: "rtb-b", VpcID: "vpc-spoke", SubnetIDs: []string{"sub-b"},
		Routes: []ec2cp.Route{{DestinationCidrBlock: "0.0.0.0/0", TransitGatewayID: "tgw-2"}},
	})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw", "tgw-1", ec2cp.TransitGateway{ID: "tgw-1", State: "available", CreatedAt: "2026-12-20T00:00:01Z"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw", "tgw-2", ec2cp.TransitGateway{ID: "tgw-2", State: "available", CreatedAt: "2026-12-20T00:00:02Z"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw_attach", "att-s1", ec2cp.TransitGatewayVpcAttachment{ID: "att-s1", TransitGatewayID: "tgw-1", VpcID: "vpc-spoke", State: "available", AssociationRouteTableID: "tgw-rtb-1", CreatedAt: "2026-12-20T00:00:01Z"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw_attach", "att-e1", ec2cp.TransitGatewayVpcAttachment{ID: "att-e1", TransitGatewayID: "tgw-1", VpcID: "vpc-e1", State: "available", AssociationRouteTableID: "tgw-rtb-1", CreatedAt: "2026-12-20T00:00:02Z"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw_attach", "att-s2", ec2cp.TransitGatewayVpcAttachment{ID: "att-s2", TransitGatewayID: "tgw-2", VpcID: "vpc-spoke", State: "available", AssociationRouteTableID: "tgw-rtb-2", CreatedAt: "2026-12-20T00:00:01Z"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw_attach", "att-e2", ec2cp.TransitGatewayVpcAttachment{ID: "att-e2", TransitGatewayID: "tgw-2", VpcID: "vpc-e2", State: "available", AssociationRouteTableID: "tgw-rtb-2", CreatedAt: "2026-12-20T00:00:02Z"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw_rtb", "tgw-rtb-1", ec2cp.TransitGatewayRouteTable{
		ID: "tgw-rtb-1", TransitGatewayID: "tgw-1", State: "available",
		AssociatedAttachmentIDs: []string{"att-s1", "att-e1"},
		StaticRoutes:            []ec2cp.TransitGatewayRoute{{DestinationCidrBlock: "0.0.0.0/0", AttachmentID: "att-e1", Type: "static", State: "active"}},
	})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "tgw_rtb", "tgw-rtb-2", ec2cp.TransitGatewayRouteTable{
		ID: "tgw-rtb-2", TransitGatewayID: "tgw-2", State: "available",
		AssociatedAttachmentIDs: []string{"att-s2", "att-e2"},
		StaticRoutes:            []ec2cp.TransitGatewayRoute{{DestinationCidrBlock: "0.0.0.0/0", AttachmentID: "att-e2", Type: "static", State: "active"}},
	})

	var execs []string
	fake := dockerctl.NewFakeClient()
	_, _ = fake.EnsureNetwork(ctx, "aws-arena-mgmt", "172.30.0.0/24", false, nil)
	fake.ExecFn = func(_ context.Context, _ string, cmd []string) (string, string, int, error) {
		execs = append(execs, strings.Join(cmd, " "))
		return "", "", 0, nil
	}
	r := New(fake, store, Config{RouterImage: "aws-arena/vpc-router:local"})
	if err := r.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("ReconcileNow: %v", err)
	}
	joined := strings.Join(execs, "\n")
	for _, want := range []string{
		"ip route replace default via 100.64.1.11 table 100",
		"ip route replace default via 100.64.2.11 table 101",
		"ip rule add pref 100 from 10.10.1.0/24 lookup main suppress_prefixlength 0",
		"ip rule add pref 200 from 10.10.1.0/24 lookup 100",
		"ip rule add pref 100 from 10.10.2.0/24 lookup main suppress_prefixlength 0",
		"ip rule add pref 200 from 10.10.2.0/24 lookup 101",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q in TGW policy routing cmds:\n%s", want, joined)
		}
	}
}

func TestM18MgmtGuardFailClosed(t *testing.T) {
	script := buildMgmtGuardScript("aws-arena-core")
	for _, want := range []string{
		`if [ -z "$DEV" ]; then`,
		"nft add rule inet arena_mgmt_guard forward tcp dport 15001 drop",
		`nft add rule inet arena_mgmt_guard input iifname != "lo" tcp dport 15001 drop`,
		"exit 1",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("expected fail-closed %q in buildMgmtGuardScript:\n%s", want, script)
		}
	}

	store := openTestStore(t, "m18-guard-fail.db")
	ctx := context.Background()
	sid := "s-m18-guard"
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", CidrBlock: "10.0.0.0/16", Region: "us-east-1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "subnet", "sub-1", ec2cp.Subnet{ID: "sub-1", VpcID: "vpc-1", CidrBlock: "10.0.1.0/24", RouterIP: "10.0.1.1"})

	// Missing aws-arena-mgmt network must fail ReconcileNow.
	fake := dockerctl.NewFakeClient()
	r := New(fake, store, Config{RouterImage: "aws-arena/vpc-router:local"})
	if err := r.ReconcileNow(ctx, sid); err == nil {
		t.Fatalf("expected ReconcileNow error when aws-arena-mgmt network is missing")
	}

	// Non-zero exit from guard script must fail ReconcileNow.
	_, _ = fake.EnsureNetwork(ctx, "aws-arena-mgmt", "172.30.0.0/24", false, nil)
	fake.ExecFn = func(_ context.Context, _ string, cmd []string) (string, string, int, error) {
		if strings.Contains(strings.Join(cmd, " "), "arena_mgmt_guard") {
			return "", "failed to resolve mgmt iface", 1, nil
		}
		return "", "", 0, nil
	}
	if err := r.ReconcileNow(ctx, sid); err == nil {
		t.Fatalf("expected ReconcileNow error when arena_mgmt_guard exits non-zero")
	}
}

func TestM18MalformedGatewayURLPortRangeRegionAndSelfPeering(t *testing.T) {
	// Malformed GatewayInternalAddr ("http://") must be rejected cleanly.
	rBad := New(dockerctl.NewFakeClient(), nil, Config{GatewayInternalAddr: "http://"})
	script, active := rBad.buildVPCEScript(
		ec2cp.VPC{ID: "vpc-1", Region: "us-east-1"},
		[]ec2cp.Subnet{{ID: "sub-1", VpcID: "vpc-1", CidrBlock: "10.0.1.0/24", RouterIP: "10.0.1.1"}},
		nil,
		[]ec2cp.VpcEndpoint{{ID: "vpce-1", VpcID: "vpc-1", Region: "us-east-1", ServiceName: "com.amazonaws.us-east-1.kms", Type: "Interface", SubnetIDs: []string{"sub-1"}, ENIIP: "10.0.1.25"}},
		nil,
		nil,
	)
	if active || !strings.Contains(script, `{"routes":[]}`) {
		t.Fatalf("expected malformed GatewayInternalAddr rejected with empty routes, active=%v:\n%s", active, script)
	}

	// FromPort: 0, ToPort: 443 must render 0-443 in both NACL and VPCE SG rules.
	naclScript := rBad.BuildNACLScript(ec2cp.NetworkAcl{
		ID: "acl-0",
		Entries: []ec2cp.NACLEntry{
			{RuleNumber: 100, Protocol: "6", Action: "allow", CidrBlock: "0.0.0.0/0", FromPort: 0, ToPort: 443},
		},
	}, "10.0.1.0/24")
	if !strings.Contains(naclScript, "tcp dport 0-443 ") {
		t.Fatalf("expected tcp dport 0-443 in NACL script:\n%s", naclScript)
	}
	rGood := New(dockerctl.NewFakeClient(), nil, Config{GatewayInternalAddr: "aws-arena-core:4568"})
	sgScript, _ := rGood.buildVPCEScript(
		ec2cp.VPC{ID: "vpc-1", Region: "us-east-1\ninjected"},
		[]ec2cp.Subnet{{ID: "sub-1", VpcID: "vpc-1", CidrBlock: "10.0.1.0/24", RouterIP: "10.0.1.1"}},
		nil,
		[]ec2cp.VpcEndpoint{{ID: "vpce-1", VpcID: "vpc-1", ServiceName: "com.amazonaws.us-east-1.kms", Type: "Interface", SubnetIDs: []string{"sub-1"}, SecurityGroupIDs: []string{"sg-1"}, PrivateDNSEnabled: true, ENIIP: "10.0.1.25"}},
		[]ec2cp.SecurityGroup{{ID: "sg-1", Ingress: []ec2cp.SGRule{{Protocol: "tcp", FromPort: 0, ToPort: 443, CidrIP: "10.0.1.0/24"}}}},
		nil,
	)
	if !strings.Contains(sgScript, "ip daddr 10.0.1.25 ip saddr 10.0.1.0/24 tcp dport 0-443 accept") {
		t.Fatalf("expected tcp dport 0-443 on ENI IP in VPCE SG script:\n%s", sgScript)
	}
	if strings.Contains(sgScript, "injected") {
		t.Fatalf("invalid vpc.Region must not be interpolated into dnsmasq config:\n%s", sgScript)
	}

	// Self-peering (RequesterVpcID == AccepterVpcID) must be ignored.
	store := openTestStore(t, "m18-self-pcx.db")
	ctx := context.Background()
	sid := "s-self-pcx"
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "vpc", "vpc-a", ec2cp.VPC{ID: "vpc-a", CidrBlock: "10.10.0.0/16", Region: "us-east-1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "subnet", "sub-a", ec2cp.Subnet{ID: "sub-a", VpcID: "vpc-a", CidrBlock: "10.10.1.0/24", RouterIP: "10.10.1.1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "peering", "pcx-self", ec2cp.VpcPeering{ID: "pcx-self", RequesterVpcID: "vpc-a", AccepterVpcID: "vpc-a", Status: "active"})
	fake := dockerctl.NewFakeClient()
	_, _ = fake.EnsureNetwork(ctx, "aws-arena-mgmt", "172.30.0.0/24", false, nil)
	r := New(fake, store, Config{RouterImage: "aws-arena/vpc-router:local"})
	if err := r.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("ReconcileNow self-peering: %v", err)
	}
	if _, exists := fake.Networks["aws-arena-pcx-"+sid+"-pcx-self"]; exists {
		t.Fatalf("self-peering network must NOT be created")
	}
}

func TestM18VPCE443MappingAndSharedRouterIPCollision(t *testing.T) {
	r := New(dockerctl.NewFakeClient(), nil, Config{GatewayInternalAddr: "aws-arena-core:4568"})
	vpc := ec2cp.VPC{ID: "vpc-1", Region: "us-east-1"}
	subs := []ec2cp.Subnet{{ID: "sub-1", VpcID: "vpc-1", CidrBlock: "10.0.1.0/24", RouterIP: "10.0.1.1"}}
	rtbs := []ec2cp.RouteTable{{ID: "rtb-1", VpcID: "vpc-1", IsMain: true, Routes: []ec2cp.Route{{DestinationCidrBlock: "pl-1", VpcEndpointID: "vpce-gw"}}}}
	sgs := []ec2cp.SecurityGroup{
		{ID: "sg-a", Ingress: []ec2cp.SGRule{{Protocol: "tcp", FromPort: 443, ToPort: 443, CidrIP: "10.0.1.0/24"}}},
		{ID: "sg-b", Ingress: []ec2cp.SGRule{{Protocol: "tcp", FromPort: 443, ToPort: 443, CidrIP: "10.0.2.0/24"}}},
	}

	// Gateway VPCE + single Interface VPCE with TCP/443 SG must NOT mask the Interface VPCE SG,
	// and TCP/443 rule must map to RouterIP:4568.
	script, _ := r.buildVPCEScript(vpc, subs, rtbs, []ec2cp.VpcEndpoint{
		{ID: "vpce-gw", VpcID: "vpc-1", ServiceName: "com.amazonaws.us-east-1.s3", Type: "Gateway"},
		{ID: "vpce-if1", VpcID: "vpc-1", ServiceName: "com.amazonaws.us-east-1.kms", Type: "Interface", SubnetIDs: []string{"sub-1"}, SecurityGroupIDs: []string{"sg-a"}, ENIIP: "10.0.1.25"},
	}, sgs, nil)
	if !strings.Contains(script, "ip daddr 10.0.1.1 tcp dport 4568 ip saddr 10.0.1.0/24 accept") {
		t.Fatalf("expected TCP/443 SG rule mapped to RouterIP:4568 without Gateway masking:\n%s", script)
	}

	// Two Interface VPCEs with distinct SGs sharing RouterIP:4568 must fail closed (drop without accept).
	collScript, _ := r.buildVPCEScript(vpc, subs, nil, []ec2cp.VpcEndpoint{
		{ID: "vpce-if1", VpcID: "vpc-1", ServiceName: "com.amazonaws.us-east-1.kms", Type: "Interface", SubnetIDs: []string{"sub-1"}, SecurityGroupIDs: []string{"sg-a"}, ENIIP: "10.0.1.25"},
		{ID: "vpce-if2", VpcID: "vpc-1", ServiceName: "com.amazonaws.us-east-1.sqs", Type: "Interface", SubnetIDs: []string{"sub-1"}, SecurityGroupIDs: []string{"sg-b"}, ENIIP: "10.0.1.26"},
	}, sgs, nil)
	if strings.Contains(collScript, "ip daddr 10.0.1.1 tcp dport 4568 ip saddr") || !strings.Contains(collScript, "ip daddr 10.0.1.1 tcp dport 4568 drop") {
		t.Fatalf("expected shared RouterIP:4568 with distinct SGs to fail closed:\n%s", collScript)
	}
}
