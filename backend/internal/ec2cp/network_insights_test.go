package ec2cp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func newNITestEnv(t *testing.T) (*Store, *Service, string, *sts.CallerIdentity, func(string, url.Values) *httptest.ResponseRecorder) {
	t.Helper()
	st, err := db.Open(filepath.Join(t.TempDir(), "ni.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	store := NewStore(st)
	svc := NewService(store, nil, nil, nil)
	sid := "s-ni"
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: "111111111111"}
	call := func(op string, vals url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		if !svc.HandleAWS(rec, req, &gateway.ParsedRequest{Service: "ec2", Operation: op, Region: "us-east-1"}, caller) {
			rec.WriteHeader(http.StatusNotImplemented)
		}
		return rec
	}
	return store, svc, sid, caller, call
}

func seedBasicVPC(ctx context.Context, store *Store, sid, acct, reg, vpcID, cidr, subID, subCIDR, rtbID, naclID string) {
	_ = store.Put(ctx, sid, acct, reg, "vpc", vpcID, VPC{ID: vpcID, AccountID: acct, Region: reg, CidrBlock: cidr, State: "available"})
	_ = store.Put(ctx, sid, acct, reg, "subnet", subID, Subnet{ID: subID, VpcID: vpcID, AccountID: acct, Region: reg, CidrBlock: subCIDR})
	_ = store.Put(ctx, sid, acct, reg, "rtb", rtbID, RouteTable{
		ID: rtbID, VpcID: vpcID, AccountID: acct, Region: reg, IsMain: true,
		Routes:    []Route{{DestinationCidrBlock: cidr, GatewayID: "local"}},
		SubnetIDs: []string{subID},
	})
	_ = store.Put(ctx, sid, acct, reg, "nacl", naclID, NetworkAcl{
		ID: naclID, VpcID: vpcID, AccountID: acct, Region: reg, IsDefault: true, SubnetIDs: []string{subID},
		Entries: []NACLEntry{
			{RuleNumber: 100, Protocol: "-1", Action: "allow", Egress: false, CidrBlock: "0.0.0.0/0"},
			{RuleNumber: 100, Protocol: "-1", Action: "allow", Egress: true, CidrBlock: "0.0.0.0/0"},
		},
	})
}

func TestReachabilitySameVPCHappyPath(t *testing.T) {
	ctx := context.Background()
	store, _, sid, c, call := newNITestEnv(t)
	seedBasicVPC(ctx, store, sid, c.AccountID, "us-east-1", "vpc-1", "10.0.0.0/16", "subnet-1", "10.0.1.0/24", "rtb-1", "acl-1")
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "sg", "sg-src", SecurityGroup{
		ID: "sg-src", VpcID: "vpc-1", AccountID: c.AccountID, Region: "us-east-1",
		Egress: []SGRule{{Protocol: "-1", CidrIP: "0.0.0.0/0"}},
	})
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "sg", "sg-dst", SecurityGroup{
		ID: "sg-dst", VpcID: "vpc-1", AccountID: c.AccountID, Region: "us-east-1",
		Ingress: []SGRule{{Protocol: "tcp", FromPort: 443, ToPort: 443, CidrIP: "10.0.0.0/16"}},
	})
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "instance", "i-src", Instance{ID: "i-src", AccountID: c.AccountID, Region: "us-east-1", VpcID: "vpc-1", SubnetID: "subnet-1", PrivateIP: "10.0.1.10", SecurityGroupIDs: []string{"sg-src"}, State: "running"})
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "instance", "i-dst", Instance{ID: "i-dst", AccountID: c.AccountID, Region: "us-east-1", VpcID: "vpc-1", SubnetID: "subnet-1", PrivateIP: "10.0.1.20", SecurityGroupIDs: []string{"sg-dst"}, State: "running"})

	rec := call("CreateNetworkInsightsPath", url.Values{"Source": {"i-src"}, "Destination": {"i-dst"}, "Protocol": {"tcp"}, "DestinationPort": {"443"}})
	if rec.Code != 200 {
		t.Fatalf("CreateNetworkInsightsPath failed: %d %s", rec.Code, rec.Body.String())
	}
	nipID := extractTag(rec.Body.String(), "networkInsightsPathId")
	if !strings.HasPrefix(nipID, "nip-") {
		t.Fatalf("expected nip- ID, got %q", nipID)
	}
	aRec := call("StartNetworkInsightsAnalysis", url.Values{"NetworkInsightsPathId": {nipID}})
	if aRec.Code != 200 {
		t.Fatalf("StartNetworkInsightsAnalysis failed: %d %s", aRec.Code, aRec.Body.String())
	}
	body := aRec.Body.String()
	if extractTag(body, "networkPathFound") != "true" {
		t.Fatalf("expected networkPathFound=true, got: %s", body)
	}
	if !strings.Contains(body, "forwardPathComponentSet") || !strings.Contains(body, "returnPathComponentSet") {
		t.Fatalf("expected forward and return path component sets, got: %s", body)
	}
}

func TestReachabilityBlockedBySGAndFixed(t *testing.T) {
	ctx := context.Background()
	store, _, sid, c, call := newNITestEnv(t)
	seedBasicVPC(ctx, store, sid, c.AccountID, "us-east-1", "vpc-1", "10.0.0.0/16", "subnet-1", "10.0.1.0/24", "rtb-1", "acl-1")
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "sg", "sg-src", SecurityGroup{ID: "sg-src", VpcID: "vpc-1", AccountID: c.AccountID, Region: "us-east-1", Egress: []SGRule{{Protocol: "-1", CidrIP: "0.0.0.0/0"}}})
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "sg", "sg-dst", SecurityGroup{ID: "sg-dst", VpcID: "vpc-1", AccountID: c.AccountID, Region: "us-east-1"})
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "instance", "i-src", Instance{ID: "i-src", AccountID: c.AccountID, Region: "us-east-1", VpcID: "vpc-1", SubnetID: "subnet-1", PrivateIP: "10.0.1.10", SecurityGroupIDs: []string{"sg-src"}, State: "running"})
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "instance", "i-dst", Instance{ID: "i-dst", AccountID: c.AccountID, Region: "us-east-1", VpcID: "vpc-1", SubnetID: "subnet-1", PrivateIP: "10.0.1.20", SecurityGroupIDs: []string{"sg-dst"}, State: "running"})

	nipID := extractTag(call("CreateNetworkInsightsPath", url.Values{"Source": {"i-src"}, "Destination": {"i-dst"}, "Protocol": {"tcp"}, "DestinationPort": {"443"}}).Body.String(), "networkInsightsPathId")
	body := call("StartNetworkInsightsAnalysis", url.Values{"NetworkInsightsPathId": {nipID}}).Body.String()
	if extractTag(body, "networkPathFound") != "false" || !strings.Contains(body, "SECURITY_GROUP_DENIES") {
		t.Fatalf("expected SG block, got: %s", body)
	}
	// Fix SG and re-run.
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "sg", "sg-dst", SecurityGroup{
		ID: "sg-dst", VpcID: "vpc-1", AccountID: c.AccountID, Region: "us-east-1",
		Ingress: []SGRule{{Protocol: "tcp", FromPort: 443, ToPort: 443, SourceSecurityGroupID: "sg-src"}},
	})
	body2 := call("StartNetworkInsightsAnalysis", url.Values{"NetworkInsightsPathId": {nipID}}).Body.String()
	if extractTag(body2, "networkPathFound") != "true" {
		t.Fatalf("expected reachable after SG fix, got: %s", body2)
	}
}

func TestReachabilityBlockedByNACLOutboundAndReturnEphemeral(t *testing.T) {
	ctx := context.Background()
	store, _, sid, c, call := newNITestEnv(t)
	seedBasicVPC(ctx, store, sid, c.AccountID, "us-east-1", "vpc-1", "10.0.0.0/16", "subnet-a", "10.0.1.0/24", "rtb-1", "acl-a")
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "subnet", "subnet-b", Subnet{ID: "subnet-b", VpcID: "vpc-1", AccountID: c.AccountID, Region: "us-east-1", CidrBlock: "10.0.2.0/24"})
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "nacl", "acl-b", NetworkAcl{
		ID: "acl-b", VpcID: "vpc-1", AccountID: c.AccountID, Region: "us-east-1", SubnetIDs: []string{"subnet-b"},
		Entries: []NACLEntry{
			{RuleNumber: 100, Protocol: "tcp", Action: "allow", Egress: false, CidrBlock: "0.0.0.0/0", FromPort: 443, ToPort: 443},
			// Missing outbound ephemeral 1024-65535!
		},
	})
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "sg", "sg-all", SecurityGroup{
		ID: "sg-all", VpcID: "vpc-1", AccountID: c.AccountID, Region: "us-east-1",
		Ingress: []SGRule{{Protocol: "-1", CidrIP: "0.0.0.0/0"}},
		Egress:  []SGRule{{Protocol: "-1", CidrIP: "0.0.0.0/0"}},
	})
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "instance", "i-a", Instance{ID: "i-a", AccountID: c.AccountID, Region: "us-east-1", VpcID: "vpc-1", SubnetID: "subnet-a", PrivateIP: "10.0.1.10", SecurityGroupIDs: []string{"sg-all"}, State: "running"})
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "instance", "i-b", Instance{ID: "i-b", AccountID: c.AccountID, Region: "us-east-1", VpcID: "vpc-1", SubnetID: "subnet-b", PrivateIP: "10.0.2.20", SecurityGroupIDs: []string{"sg-all"}, State: "running"})

	nipID := extractTag(call("CreateNetworkInsightsPath", url.Values{"Source": {"i-a"}, "Destination": {"i-b"}, "Protocol": {"tcp"}, "DestinationPort": {"443"}}).Body.String(), "networkInsightsPathId")
	body := call("StartNetworkInsightsAnalysis", url.Values{"NetworkInsightsPathId": {nipID}}).Body.String()
	if extractTag(body, "networkPathFound") != "false" || !strings.Contains(body, "RETURN_ACL_RULE_DENIES") {
		t.Fatalf("expected RETURN_ACL_RULE_DENIES, got: %s", body)
	}

	// Now block outbound directly on acl-a.
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "nacl", "acl-a", NetworkAcl{
		ID: "acl-a", VpcID: "vpc-1", AccountID: c.AccountID, Region: "us-east-1", SubnetIDs: []string{"subnet-a"},
		Entries: []NACLEntry{{RuleNumber: 50, Protocol: "-1", Action: "deny", Egress: true, CidrBlock: "0.0.0.0/0"}},
	})
	body2 := call("StartNetworkInsightsAnalysis", url.Values{"NetworkInsightsPathId": {nipID}}).Body.String()
	if extractTag(body2, "networkPathFound") != "false" || !strings.Contains(body2, "ACL_RULE_DENIES") {
		t.Fatalf("expected ACL_RULE_DENIES, got: %s", body2)
	}
}

func TestReachabilityPeeringTGWIGWAndNAT(t *testing.T) {
	ctx := context.Background()
	store, _, sid, c, call := newNITestEnv(t)
	seedBasicVPC(ctx, store, sid, c.AccountID, "us-east-1", "vpc-a", "10.1.0.0/16", "subnet-a", "10.1.1.0/24", "rtb-a", "acl-a")
	seedBasicVPC(ctx, store, sid, c.AccountID, "us-east-1", "vpc-b", "10.2.0.0/16", "subnet-b", "10.2.1.0/24", "rtb-b", "acl-b")
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "sg", "sg-a", SecurityGroup{ID: "sg-a", VpcID: "vpc-a", AccountID: c.AccountID, Region: "us-east-1", Egress: []SGRule{{Protocol: "-1", CidrIP: "0.0.0.0/0"}}, Ingress: []SGRule{{Protocol: "-1", CidrIP: "0.0.0.0/0"}}})
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "sg", "sg-b", SecurityGroup{ID: "sg-b", VpcID: "vpc-b", AccountID: c.AccountID, Region: "us-east-1", Egress: []SGRule{{Protocol: "-1", CidrIP: "0.0.0.0/0"}}, Ingress: []SGRule{{Protocol: "-1", CidrIP: "0.0.0.0/0"}}})
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "instance", "i-a", Instance{ID: "i-a", AccountID: c.AccountID, Region: "us-east-1", VpcID: "vpc-a", SubnetID: "subnet-a", PrivateIP: "10.1.1.10", SecurityGroupIDs: []string{"sg-a"}, State: "running"})
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "instance", "i-b", Instance{ID: "i-b", AccountID: c.AccountID, Region: "us-east-1", VpcID: "vpc-b", SubnetID: "subnet-b", PrivateIP: "10.2.1.20", SecurityGroupIDs: []string{"sg-b"}, State: "running"})

	// Peering pending vs active.
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "peering", "pcx-1", VpcPeering{ID: "pcx-1", AccountID: c.AccountID, Region: "us-east-1", RequesterVpcID: "vpc-a", AccepterVpcID: "vpc-b", Status: "pending-acceptance"})
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "rtb", "rtb-a", RouteTable{ID: "rtb-a", VpcID: "vpc-a", AccountID: c.AccountID, Region: "us-east-1", IsMain: true, SubnetIDs: []string{"subnet-a"}, Routes: []Route{{DestinationCidrBlock: "10.1.0.0/16", GatewayID: "local"}, {DestinationCidrBlock: "10.2.0.0/16", VpcPeeringConnectionID: "pcx-1"}}})
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "rtb", "rtb-b", RouteTable{ID: "rtb-b", VpcID: "vpc-b", AccountID: c.AccountID, Region: "us-east-1", IsMain: true, SubnetIDs: []string{"subnet-b"}, Routes: []Route{{DestinationCidrBlock: "10.2.0.0/16", GatewayID: "local"}, {DestinationCidrBlock: "10.1.0.0/16", VpcPeeringConnectionID: "pcx-1"}}})
	nipPcx := extractTag(call("CreateNetworkInsightsPath", url.Values{"Source": {"i-a"}, "Destination": {"i-b"}, "Protocol": {"tcp"}, "DestinationPort": {"80"}}).Body.String(), "networkInsightsPathId")
	if b := call("StartNetworkInsightsAnalysis", url.Values{"NetworkInsightsPathId": {nipPcx}}).Body.String(); !strings.Contains(b, "PEERING_NOT_ACTIVE") {
		t.Fatalf("expected PEERING_NOT_ACTIVE, got: %s", b)
	}
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "peering", "pcx-1", VpcPeering{ID: "pcx-1", AccountID: c.AccountID, Region: "us-east-1", RequesterVpcID: "vpc-a", AccepterVpcID: "vpc-b", Status: "active"})
	if b := call("StartNetworkInsightsAnalysis", url.Values{"NetworkInsightsPathId": {nipPcx}}).Body.String(); extractTag(b, "networkPathFound") != "true" {
		t.Fatalf("expected peering active reachable, got: %s", b)
	}

	// TGW blackhole vs active route.
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "tgw", "tgw-1", TransitGateway{ID: "tgw-1", AccountID: c.AccountID, Region: "us-east-1", State: "available", AssociationDefaultRouteTableID: "tgw-rtb-1", PropagationDefaultRouteTableID: "tgw-rtb-1"})
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "tgw_attach", "tgw-attach-a", TransitGatewayVpcAttachment{ID: "tgw-attach-a", TransitGatewayID: "tgw-1", VpcID: "vpc-a", AccountID: c.AccountID, Region: "us-east-1", State: "available", AssociationRouteTableID: "tgw-rtb-1"})
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "tgw_attach", "tgw-attach-b", TransitGatewayVpcAttachment{ID: "tgw-attach-b", TransitGatewayID: "tgw-1", VpcID: "vpc-b", AccountID: c.AccountID, Region: "us-east-1", State: "available", AssociationRouteTableID: "tgw-rtb-1"})
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "tgw_rtb", "tgw-rtb-1", TransitGatewayRouteTable{ID: "tgw-rtb-1", TransitGatewayID: "tgw-1", AccountID: c.AccountID, Region: "us-east-1", State: "available", AssociatedAttachmentIDs: []string{"tgw-attach-a", "tgw-attach-b"}, StaticRoutes: []TransitGatewayRoute{{DestinationCidrBlock: "10.2.0.0/16", State: "blackhole", Type: "static"}}})
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "rtb", "rtb-a", RouteTable{ID: "rtb-a", VpcID: "vpc-a", AccountID: c.AccountID, Region: "us-east-1", IsMain: true, SubnetIDs: []string{"subnet-a"}, Routes: []Route{{DestinationCidrBlock: "10.1.0.0/16", GatewayID: "local"}, {DestinationCidrBlock: "10.2.0.0/16", TransitGatewayID: "tgw-1"}}})
	if b := call("StartNetworkInsightsAnalysis", url.Values{"NetworkInsightsPathId": {nipPcx}}).Body.String(); !strings.Contains(b, "TGW_BLACKHOLE_ROUTE") {
		t.Fatalf("expected TGW_BLACKHOLE_ROUTE, got: %s", b)
	}
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "tgw_rtb", "tgw-rtb-1", TransitGatewayRouteTable{ID: "tgw-rtb-1", TransitGatewayID: "tgw-1", AccountID: c.AccountID, Region: "us-east-1", State: "available", AssociatedAttachmentIDs: []string{"tgw-attach-a", "tgw-attach-b"}, PropagatedAttachmentIDs: []string{"tgw-attach-a", "tgw-attach-b"}})
	if b := call("StartNetworkInsightsAnalysis", url.Values{"NetworkInsightsPathId": {nipPcx}}).Body.String(); extractTag(b, "networkPathFound") != "true" {
		t.Fatalf("expected TGW propagated reachable, got: %s", b)
	}

	// IGW / NAT path check.
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "igw", "igw-1", InternetGateway{ID: "igw-1", VpcID: "vpc-a", AccountID: c.AccountID, Region: "us-east-1"})
	nipInternet := extractTag(call("CreateNetworkInsightsPath", url.Values{"Source": {"i-a"}, "Destination": {"igw-1"}, "DestinationIp": {"1.1.1.1"}, "Protocol": {"tcp"}, "DestinationPort": {"443"}}).Body.String(), "networkInsightsPathId")
	if b := call("StartNetworkInsightsAnalysis", url.Values{"NetworkInsightsPathId": {nipInternet}}).Body.String(); !strings.Contains(b, "NO_ROUTE") {
		t.Fatalf("expected NO_ROUTE without NAT/IGW route, got: %s", b)
	}
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "subnet", "subnet-pub", Subnet{ID: "subnet-pub", VpcID: "vpc-a", AccountID: c.AccountID, Region: "us-east-1", CidrBlock: "10.1.2.0/24"})
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "rtb", "rtb-pub", RouteTable{ID: "rtb-pub", VpcID: "vpc-a", AccountID: c.AccountID, Region: "us-east-1", SubnetIDs: []string{"subnet-pub"}, Routes: []Route{{DestinationCidrBlock: "10.1.0.0/16", GatewayID: "local"}, {DestinationCidrBlock: "0.0.0.0/0", GatewayID: "igw-1"}}})
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "nat", "nat-1", NatGateway{ID: "nat-1", VpcID: "vpc-a", SubnetID: "subnet-pub", AccountID: c.AccountID, Region: "us-east-1", State: "available"})
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "rtb", "rtb-a", RouteTable{ID: "rtb-a", VpcID: "vpc-a", AccountID: c.AccountID, Region: "us-east-1", IsMain: true, SubnetIDs: []string{"subnet-a"}, Routes: []Route{{DestinationCidrBlock: "10.1.0.0/16", GatewayID: "local"}, {DestinationCidrBlock: "0.0.0.0/0", NatGatewayID: "nat-1"}}})
	if b := call("StartNetworkInsightsAnalysis", url.Values{"NetworkInsightsPathId": {nipInternet}}).Body.String(); extractTag(b, "networkPathFound") != "true" {
		t.Fatalf("expected reachable via NAT->IGW, got: %s", b)
	}
}

func TestDescribeTagsSupportsTGWAndLaunchTemplate(t *testing.T) {
	ctx := context.Background()
	store, _, sid, c, call := newNITestEnv(t)
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "tgw", "tgw-tag1", TransitGateway{ID: "tgw-tag1", AccountID: c.AccountID, Region: "us-east-1", State: "available"})
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "tgw_attach", "tgw-attach-tag1", TransitGatewayVpcAttachment{ID: "tgw-attach-tag1", AccountID: c.AccountID, Region: "us-east-1", State: "available"})
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "tgw_rtb", "tgw-rtb-tag1", TransitGatewayRouteTable{ID: "tgw-rtb-tag1", AccountID: c.AccountID, Region: "us-east-1", State: "available"})
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "launch_template", "lt-tag1", LaunchTemplate{ID: "lt-tag1", Name: "web", AccountID: c.AccountID, Region: "us-east-1"})

	for _, id := range []string{"tgw-tag1", "tgw-attach-tag1", "tgw-rtb-tag1", "lt-tag1"} {
		rec := call("CreateTags", url.Values{"ResourceId.1": {id}, "Tag.1.Key": {"Env"}, "Tag.1.Value": {"prod"}})
		if rec.Code != 200 {
			t.Fatalf("CreateTags(%s) failed: %d %s", id, rec.Code, rec.Body.String())
		}
	}
	desc := call("DescribeTags", url.Values{})
	body := desc.Body.String()
	for _, id := range []string{"tgw-tag1", "tgw-attach-tag1", "tgw-rtb-tag1", "lt-tag1"} {
		if !strings.Contains(body, id) {
			t.Fatalf("DescribeTags missing %s: %s", id, body)
		}
	}
}

func TestReachabilityCrossAccountAndTGWDstAttachment(t *testing.T) {
	ctx := context.Background()
	store, svc, sid, cA, callA := newNITestEnv(t)
	cB := &sts.CallerIdentity{SessionID: sid, AccountID: "222222222222"}
	callB := func(op string, vals url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		svc.HandleAWS(rec, req, &gateway.ParsedRequest{Service: "ec2", Operation: op, Region: "us-east-1"}, cB)
		return rec
	}

	seedBasicVPC(ctx, store, sid, cA.AccountID, "us-east-1", "vpc-a", "10.1.0.0/16", "subnet-a", "10.1.1.0/24", "rtb-a", "acl-a")
	seedBasicVPC(ctx, store, sid, cA.AccountID, "us-east-1", "vpc-b", "10.2.0.0/16", "subnet-b", "10.2.1.0/24", "rtb-b", "acl-b")
	_ = store.Put(ctx, sid, cA.AccountID, "us-east-1", "sg", "sg-a", SecurityGroup{ID: "sg-a", VpcID: "vpc-a", AccountID: cA.AccountID, Region: "us-east-1", Egress: []SGRule{{Protocol: "-1", CidrIP: "0.0.0.0/0"}}})
	_ = store.Put(ctx, sid, cA.AccountID, "us-east-1", "sg", "sg-b", SecurityGroup{ID: "sg-b", VpcID: "vpc-b", AccountID: cA.AccountID, Region: "us-east-1", Ingress: []SGRule{{Protocol: "-1", CidrIP: "0.0.0.0/0"}}})
	_ = store.Put(ctx, sid, cA.AccountID, "us-east-1", "instance", "i-a", Instance{ID: "i-a", AccountID: cA.AccountID, Region: "us-east-1", VpcID: "vpc-a", SubnetID: "subnet-a", PrivateIP: "10.1.1.10", SecurityGroupIDs: []string{"sg-a"}, State: "running"})
	_ = store.Put(ctx, sid, cA.AccountID, "us-east-1", "instance", "i-b", Instance{ID: "i-b", AccountID: cA.AccountID, Region: "us-east-1", VpcID: "vpc-b", SubnetID: "subnet-b", PrivateIP: "10.2.1.20", SecurityGroupIDs: []string{"sg-b"}, State: "running"})

	// Account A path cannot be started or deleted by Account B.
	nipA := extractTag(callA("CreateNetworkInsightsPath", url.Values{"Source": {"i-a"}, "Destination": {"i-b"}, "Protocol": {"tcp"}, "DestinationPort": {"443"}}).Body.String(), "networkInsightsPathId")
	if rec := callB("StartNetworkInsightsAnalysis", url.Values{"NetworkInsightsPathId": {nipA}}); rec.Code != 400 {
		t.Fatalf("expected 400 for cross-account StartNetworkInsightsAnalysis, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := callB("DeleteNetworkInsightsPath", url.Values{"NetworkInsightsPathId": {nipA}}); rec.Code != 400 {
		t.Fatalf("expected 400 for cross-account DeleteNetworkInsightsPath, got %d %s", rec.Code, rec.Body.String())
	}

	// Account B creating a path referencing Account A's instance returns RESOURCE_NOT_FOUND.
	nipB := extractTag(callB("CreateNetworkInsightsPath", url.Values{"Source": {"i-a"}, "Destination": {"i-b"}, "Protocol": {"tcp"}, "DestinationPort": {"443"}}).Body.String(), "networkInsightsPathId")
	bodyB := callB("StartNetworkInsightsAnalysis", url.Values{"NetworkInsightsPathId": {nipB}}).Body.String()
	if extractTag(bodyB, "networkPathFound") != "false" || !strings.Contains(bodyB, "RESOURCE_NOT_FOUND") {
		t.Fatalf("expected RESOURCE_NOT_FOUND for cross-account endpoint, got: %s", bodyB)
	}

	// TGW hop with src attached but dstVPC NOT attached returns TGW_ATTACHMENT_MISSING.
	_ = store.Put(ctx, sid, cA.AccountID, "us-east-1", "tgw", "tgw-x", TransitGateway{ID: "tgw-x", AccountID: cA.AccountID, Region: "us-east-1", State: "available", AssociationDefaultRouteTableID: "tgw-rtb-x"})
	_ = store.Put(ctx, sid, cA.AccountID, "us-east-1", "tgw_attach", "tgw-att-a", TransitGatewayVpcAttachment{ID: "tgw-att-a", TransitGatewayID: "tgw-x", VpcID: "vpc-a", AccountID: cA.AccountID, Region: "us-east-1", State: "available", AssociationRouteTableID: "tgw-rtb-x"})
	_ = store.Put(ctx, sid, cA.AccountID, "us-east-1", "tgw_rtb", "tgw-rtb-x", TransitGatewayRouteTable{ID: "tgw-rtb-x", TransitGatewayID: "tgw-x", AccountID: cA.AccountID, Region: "us-east-1", State: "available", StaticRoutes: []TransitGatewayRoute{{DestinationCidrBlock: "10.2.0.0/16", State: "active", Type: "static"}}})
	_ = store.Put(ctx, sid, cA.AccountID, "us-east-1", "rtb", "rtb-a", RouteTable{ID: "rtb-a", VpcID: "vpc-a", AccountID: cA.AccountID, Region: "us-east-1", IsMain: true, SubnetIDs: []string{"subnet-a"}, Routes: []Route{{DestinationCidrBlock: "10.1.0.0/16", GatewayID: "local"}, {DestinationCidrBlock: "10.2.0.0/16", TransitGatewayID: "tgw-x"}}})
	bodyTGW := callA("StartNetworkInsightsAnalysis", url.Values{"NetworkInsightsPathId": {nipA}}).Body.String()
	if extractTag(bodyTGW, "networkPathFound") != "false" || !strings.Contains(bodyTGW, "TGW_ATTACHMENT_MISSING") {
		t.Fatalf("expected TGW_ATTACHMENT_MISSING when dstVPC unattached, got: %s", bodyTGW)
	}
}
