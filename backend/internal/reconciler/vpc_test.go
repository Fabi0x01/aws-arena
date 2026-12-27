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

func TestBuildNACLScriptPreservesStatelessOrderAndEphemeralRule(t *testing.T) {
	r := New(dockerctl.NewFakeClient(), nil, Config{})
	nacl := ec2cp.NetworkAcl{
		ID: "acl-1",
		Entries: []ec2cp.NACLEntry{
			{RuleNumber: 32767, Protocol: "-1", Action: "deny", Egress: false, CidrBlock: "0.0.0.0/0"},
			{RuleNumber: 100, Protocol: "6", Action: "allow", Egress: false, CidrBlock: "0.0.0.0/0", FromPort: 80, ToPort: 80},
			{RuleNumber: 32767, Protocol: "-1", Action: "deny", Egress: true, CidrBlock: "0.0.0.0/0"},
		},
	}
	script := r.BuildNACLScript(nacl, "10.0.1.0/24")
	if strings.Contains(script, "ct state established,related") {
		t.Fatalf("stateless NACL must NOT contain stateful conntrack rule:\n%s", script)
	}
	idx100 := strings.Index(script, "dport 80")
	idxDrop := strings.Index(script, "counter drop")
	if idx100 < 0 || idxDrop < 0 || idx100 > idxDrop {
		t.Fatalf("expected rule 100 allow tcp 80 before drop:\n%s", script)
	}
}

func TestVPCRouterReconcileAirGapAndPrivateSubnetVPCE(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "rec.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	store := ec2cp.NewStore(d)
	ctx := context.Background()
	sid := "s-rec"

	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", CidrBlock: "10.0.0.0/16", Region: "us-east-1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "subnet", "subnet-priv", ec2cp.Subnet{ID: "subnet-priv", VpcID: "vpc-1", CidrBlock: "10.0.1.0/24", RouterIP: "10.0.1.1", DNSIP: "10.0.1.2", Region: "us-east-1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "subnet", "subnet-iso", ec2cp.Subnet{ID: "subnet-iso", VpcID: "vpc-1", CidrBlock: "10.0.2.0/24", RouterIP: "10.0.2.1", DNSIP: "10.0.2.2", Region: "us-east-1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "rtb", "rtb-priv", ec2cp.RouteTable{
		ID: "rtb-priv", VpcID: "vpc-1", SubnetIDs: []string{"subnet-priv"},
		Routes: []ec2cp.Route{{DestinationCidrBlock: "10.0.0.0/16", GatewayID: "local"}, {DestinationPrefixList: "com.amazonaws.us-east-1.s3", VpcEndpointID: "vpce-s3"}},
	})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "vpce", "vpce-s3", ec2cp.VpcEndpoint{
		ID: "vpce-s3", VpcID: "vpc-1", Region: "us-east-1", ServiceName: "com.amazonaws.us-east-1.s3", Type: "Gateway", RouteTableIDs: []string{"rtb-priv"},
	})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "vpce", "vpce-kms", ec2cp.VpcEndpoint{
		ID: "vpce-kms", VpcID: "vpc-1", Region: "us-east-1", ServiceName: "com.amazonaws.us-east-1.kms", Type: "Interface", SubnetIDs: []string{"subnet-priv"}, PrivateDNSEnabled: true, ENIIP: "10.0.1.25",
	})

	var execLog []string
	fake := dockerctl.NewFakeClient()
	_, _ = fake.EnsureNetwork(ctx, "aws-arena-mgmt", "172.30.0.0/24", false, nil)
	fake.ExecFn = func(_ context.Context, _ string, cmd []string) (string, string, int, error) {
		execLog = append(execLog, strings.Join(cmd, " "))
		return "", "", 0, nil
	}

	r := New(fake, store, Config{
		RouterImage:         "aws-arena/vpc-router:local",
		GatewayInternalAddr: "172.30.0.2:4568",
		AirGapped:           true,
	})
	if err := r.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("ReconcileNow error: %v", err)
	}

	// Air-gapped must NOT attach external egress bridge.
	if _, ok := fake.Networks["aws-arena-egress-"+sid]; ok {
		t.Fatalf("air-gapped session must NOT create external egress network")
	}

	joined := strings.Join(execLog, "\n")
	if !strings.Contains(joined, `"bind_ip":"169.254.169.253","port":4568,"vpce_id":"vpce-s3"`) {
		t.Errorf("expected Gateway VPCE S3 route in vpce-routes.json:\n%s", joined)
	}
	if !strings.Contains(joined, "address=/kms.us-east-1.amazonaws.com/10.0.1.25") {
		t.Errorf("expected dnsmasq PrivateLink DNS record for KMS:\n%s", joined)
	}
	if strings.Contains(joined, "10.0.2.0/24 via 172.30.0.2") || strings.Contains(joined, "subnet-iso-gw") {
		t.Errorf("isolated private subnet must NOT get a route to GatewayInternalAddr:\n%s", joined)
	}
	if !strings.Contains(joined, `"bind_ip":"10.0.1.1","port":4568`) {
		t.Errorf("expected VPCE proxy bound on VPCE-associated subnet router 10.0.1.1 in vpce-routes.json:\n%s", joined)
	}
	if strings.Contains(joined, `"bind_ip":"10.0.2.1"`) {
		t.Errorf("isolated private subnet router 10.0.2.1 must NOT bind VPCE proxy:\n%s", joined)
	}
}

func TestReconcileNowIgnoredAfterTeardownSession(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "rec-stop.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	store := ec2cp.NewStore(d)
	ctx := context.Background()
	sid := "s-stopped"

	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", CidrBlock: "10.50.0.0/16", Region: "us-east-1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "subnet", "subnet-1", ec2cp.Subnet{ID: "subnet-1", VpcID: "vpc-1", CidrBlock: "10.50.1.0/24", RouterIP: "10.50.1.1", DNSIP: "10.50.1.2", Region: "us-east-1"})

	fake := dockerctl.NewFakeClient()
	r := New(fake, store, Config{
		RouterImage:         "aws-arena/vpc-router:local",
		GatewayInternalAddr: "172.30.0.2:4568",
	})
	if err := r.TeardownSession(ctx, sid); err != nil {
		t.Fatalf("TeardownSession: %v", err)
	}
	if err := r.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("ReconcileNow: %v", err)
	}
	if len(fake.Containers) != 0 || len(fake.Networks) != 0 {
		t.Fatalf("expected 0 containers and 0 networks after teardown+reconcile, got containers=%d networks=%d", len(fake.Containers), len(fake.Networks))
	}
}

func TestVPCRouterUsesInternalNetworkAndBlocksInjection(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "rec-iso.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	store := ec2cp.NewStore(d)
	ctx := context.Background()
	sid := "s-iso"

	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", CidrBlock: "10.60.0.0/16", Region: "us-east-1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "subnet", "subnet-1", ec2cp.Subnet{ID: "subnet-1", VpcID: "vpc-1", CidrBlock: "10.60.1.0/24", RouterIP: "10.60.1.1", DNSIP: "10.60.1.2", Region: "us-east-1"})
	// Unattached IGW must NOT trigger egress network creation for vpc-1.
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "igw", "igw-other", ec2cp.InternetGateway{ID: "igw-other", VpcID: "vpc-other"})

	fake := dockerctl.NewFakeClient()
	_, _ = fake.EnsureNetwork(ctx, "aws-arena-mgmt", "172.30.0.0/24", false, nil)
	r := New(fake, store, Config{RouterImage: "aws-arena/vpc-router:local", AirGapped: false})
	if err := r.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("ReconcileNow: %v", err)
	}
	if _, hasEgress := fake.Networks["aws-arena-egress-"+sid]; hasEgress {
		t.Fatalf("unattached IGW must NOT create egress network")
	}
	rSpec := fake.Containers["aws-arena-router-"+sid+"-vpc-1"]
	if rSpec.Network != "aws-arena-"+sid+"-subnet-1" {
		t.Fatalf("expected vpc-router launched on internal subnet network, got %q", rSpec.Network)
	}

	// Injectable NACL CIDR must be skipped in BuildNACLScript.
	script := r.BuildNACLScript(ec2cp.NetworkAcl{
		ID:      "acl-x",
		Entries: []ec2cp.NACLEntry{{RuleNumber: 100, Protocol: "6", Action: "allow", CidrBlock: "0.0.0.0/0; touch /pwn", FromPort: 80, ToPort: 80}},
	}, "10.60.1.0/24")
	if strings.Contains(script, "touch /pwn") {
		t.Fatalf("command injection leaked into NACL script:\n%s", script)
	}
}

func TestVPCEServicePrivateDNSForECR(t *testing.T) {
	api := VPCEServicePrivateDNS("com.amazonaws.us-east-1.ecr.api", "us-east-1")
	if len(api) != 1 || api[0] != "api.ecr.us-east-1.amazonaws.com" {
		t.Fatalf("unexpected ecr.api private DNS: %v", api)
	}
	dkr := VPCEServicePrivateDNS("com.amazonaws.us-east-1.ecr.dkr", "us-east-1")
	if len(dkr) != 1 || dkr[0] != "dkr.ecr.us-east-1.amazonaws.com" {
		t.Fatalf("unexpected ecr.dkr private DNS: %v", dkr)
	}
	s3 := VPCEServicePrivateDNS("com.amazonaws.sa-east-1.s3", "sa-east-1")
	if len(s3) != 1 || s3[0] != "s3.sa-east-1.amazonaws.com" {
		t.Fatalf("unexpected s3 private DNS: %v", s3)
	}
}

func TestVPCFlowLogsAndVPCETLSPort443(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "rec-fl.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	store := ec2cp.NewStore(d)
	ctx := context.Background()
	sid := "s-fl"

	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "vpc", "vpc-fl", ec2cp.VPC{ID: "vpc-fl", AccountID: "111111111111", CidrBlock: "10.20.0.0/16", Region: "us-east-1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "subnet", "subnet-fl", ec2cp.Subnet{ID: "subnet-fl", VpcID: "vpc-fl", AccountID: "111111111111", CidrBlock: "10.20.1.0/24", RouterIP: "10.20.1.1", DNSIP: "10.20.1.2", Region: "us-east-1"})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "vpce", "vpce-s3m", ec2cp.VpcEndpoint{
		ID: "vpce-s3m", VpcID: "vpc-fl", Region: "us-east-1", ServiceName: "com.amazonaws.us-east-1.ssm", Type: "Interface", SubnetIDs: []string{"subnet-fl"}, PrivateDNSEnabled: true, ENIIP: "10.20.1.30",
	})
	_ = store.Put(ctx, sid, "111111111111", "us-east-1", "flowlog", "fl-1", ec2cp.FlowLog{
		ID: "fl-1", AccountID: "111111111111", Region: "us-east-1", ResourceID: "vpc-fl", ResourceType: "VPC", TrafficType: "ALL", LogGroupName: "/aws/vpc/fl", Status: "ACTIVE",
	})

	var execLog []string
	var emitted []string
	fake := dockerctl.NewFakeClient()
	_, _ = fake.EnsureNetwork(ctx, "aws-arena-mgmt", "172.30.0.0/24", false, nil)
	fake.ExecFn = func(_ context.Context, _ string, cmd []string) (string, string, int, error) {
		execLog = append(execLog, strings.Join(cmd, " "))
		return "", "", 0, nil
	}
	r := New(fake, store, Config{RouterImage: "aws-arena/vpc-router:local", GatewayInternalAddr: "172.30.0.2:4568", AirGapped: true})
	r.SetFlowLogSink(func(_ context.Context, _, _, _, logGroup, line string) {
		emitted = append(emitted, logGroup+"|"+line)
	})
	if err := r.ReconcileNow(ctx, sid); err != nil {
		t.Fatalf("ReconcileNow: %v", err)
	}
	joined := strings.Join(execLog, "\n")
	if !strings.Contains(joined, `"bind_ip":"10.20.1.30","port":443,"vpce_id":"vpce-s3m","upstream":"http://172.30.0.2:4568"`) {
		t.Errorf("expected Interface VPCE TLS port 443 route:\n%s", joined)
	}
	if !strings.Contains(joined, `arena_flowlogs`) || !strings.Contains(joined, `arena-fl:`) {
		t.Errorf("expected nftables flowlog logging rule:\n%s", joined)
	}
	if len(emitted) != 1 || !strings.HasPrefix(emitted[0], "/aws/vpc/fl|2 111111111111 eni-vpc-fl ") {
		t.Errorf("expected v2 flow log record emitted, got %v", emitted)
	}
}
