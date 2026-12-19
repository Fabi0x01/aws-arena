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
	if !strings.Contains(joined, "X-Arena-Source-Vpce: vpce-s3") {
		t.Errorf("expected Gateway VPCE S3 header injection in router config:\n%s", joined)
	}
	if !strings.Contains(joined, "address=/kms.us-east-1.amazonaws.com/10.0.1.25") {
		t.Errorf("expected dnsmasq PrivateLink DNS record for KMS:\n%s", joined)
	}
	if strings.Contains(joined, "10.0.2.0/24 via 172.30.0.2") || strings.Contains(joined, "subnet-iso-gw") {
		t.Errorf("isolated private subnet must NOT get a route to GatewayInternalAddr:\n%s", joined)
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
