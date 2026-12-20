package ec2cp

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func callEC2Region(svc *Service, caller *sts.CallerIdentity, region string, vals url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(vals.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	_ = req.ParseForm()
	p := &gateway.ParsedRequest{Service: "ec2", Operation: vals.Get("Action"), Region: region, Protocol: "query"}
	rr := httptest.NewRecorder()
	svc.HandleAWS(rr, req, p, caller)
	return rr
}

func TestEC2MultiRegionIsolationAndCIDRCollision(t *testing.T) {
	svc, _, _, _, caller := newTestEC2(t, nil)

	// Create VPC in us-east-1 with 10.1.0.0/16.
	vEastRec := callEC2Region(svc, caller, "us-east-1", url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.1.0.0/16"}})
	if vEastRec.Code != 200 {
		t.Fatalf("CreateVpc us-east-1: %d %s", vEastRec.Code, vEastRec.Body.String())
	}
	vEast := extractXMLTag(vEastRec.Body.String(), "vpcId")

	// Overlapping DB VPC CIDR in eu-west-1 must be rejected with InvalidVpcRange.
	dupRec := callEC2Region(svc, caller, "eu-west-1", url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.1.0.0/16"}})
	if dupRec.Code != 400 || !strings.Contains(dupRec.Body.String(), "InvalidVpcRange") {
		t.Fatalf("expected InvalidVpcRange for overlapping DB VPC CIDR, got %d: %s", dupRec.Code, dupRec.Body.String())
	}

	// Non-overlapping VPC in eu-west-1 succeeds.
	vWestRec := callEC2Region(svc, caller, "eu-west-1", url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.2.0.0/16"}})
	if vWestRec.Code != 200 {
		t.Fatalf("CreateVpc eu-west-1: %d %s", vWestRec.Code, vWestRec.Body.String())
	}
	vWest := extractXMLTag(vWestRec.Body.String(), "vpcId")

	// Create subnet, IGW, SG, RTB in us-east-1.
	subEast := extractXMLTag(callEC2Region(svc, caller, "us-east-1", url.Values{"Action": {"CreateSubnet"}, "VpcId": {vEast}, "CidrBlock": {"10.1.1.0/24"}}).Body.String(), "subnetId")
	igwEast := extractXMLTag(callEC2Region(svc, caller, "us-east-1", url.Values{"Action": {"CreateInternetGateway"}}).Body.String(), "internetGatewayId")
	sgEast := extractXMLTag(callEC2Region(svc, caller, "us-east-1", url.Values{"Action": {"CreateSecurityGroup"}, "VpcId": {vEast}, "GroupName": {"east-sg"}, "GroupDescription": {"east"}}).Body.String(), "groupId")
	rtbEast := extractXMLTag(callEC2Region(svc, caller, "us-east-1", url.Values{"Action": {"CreateRouteTable"}, "VpcId": {vEast}}).Body.String(), "routeTableId")
	aclEast := extractXMLTag(callEC2Region(svc, caller, "us-east-1", url.Values{"Action": {"CreateNetworkAcl"}, "VpcId": {vEast}}).Body.String(), "networkAclId")

	// Create subnet in eu-west-1.
	subWest := extractXMLTag(callEC2Region(svc, caller, "eu-west-1", url.Values{"Action": {"CreateSubnet"}, "VpcId": {vWest}, "CidrBlock": {"10.2.1.0/24"}}).Body.String(), "subnetId")

	// Read isolation: eu-west-1 must NOT see us-east-1 resources.
	if body := callEC2Region(svc, caller, "eu-west-1", url.Values{"Action": {"DescribeVpcs"}}).Body.String(); strings.Contains(body, vEast) || !strings.Contains(body, vWest) {
		t.Fatalf("DescribeVpcs eu-west-1 leaked us-east-1 VPC: %s", body)
	}
	if body := callEC2Region(svc, caller, "eu-west-1", url.Values{"Action": {"DescribeSubnets"}}).Body.String(); strings.Contains(body, subEast) || !strings.Contains(body, subWest) {
		t.Fatalf("DescribeSubnets eu-west-1 leaked us-east-1 subnet: %s", body)
	}
	if body := callEC2Region(svc, caller, "eu-west-1", url.Values{"Action": {"DescribeInternetGateways"}}).Body.String(); strings.Contains(body, igwEast) {
		t.Fatalf("DescribeInternetGateways eu-west-1 leaked us-east-1 IGW: %s", body)
	}
	if body := callEC2Region(svc, caller, "eu-west-1", url.Values{"Action": {"DescribeRouteTables"}}).Body.String(); strings.Contains(body, rtbEast) {
		t.Fatalf("DescribeRouteTables eu-west-1 leaked us-east-1 RTB: %s", body)
	}
	if body := callEC2Region(svc, caller, "eu-west-1", url.Values{"Action": {"DescribeSecurityGroups"}}).Body.String(); strings.Contains(body, sgEast) {
		t.Fatalf("DescribeSecurityGroups eu-west-1 leaked us-east-1 SG: %s", body)
	}
	if body := callEC2Region(svc, caller, "eu-west-1", url.Values{"Action": {"DescribeSecurityGroupRules"}}).Body.String(); strings.Contains(body, sgEast) {
		t.Fatalf("DescribeSecurityGroupRules eu-west-1 leaked us-east-1 SG rule: %s", body)
	}
	if body := callEC2Region(svc, caller, "eu-west-1", url.Values{"Action": {"DescribeNetworkAcls"}}).Body.String(); strings.Contains(body, aclEast) {
		t.Fatalf("DescribeNetworkAcls eu-west-1 leaked us-east-1 NACL: %s", body)
	}

	// Write isolation: cross-region targets must be rejected.
	if r := callEC2Region(svc, caller, "eu-west-1", url.Values{"Action": {"CreateSubnet"}, "VpcId": {vEast}, "CidrBlock": {"10.1.2.0/24"}}); r.Code != 400 {
		t.Fatalf("expected cross-region CreateSubnet rejected, got %d: %s", r.Code, r.Body.String())
	}
	if r := callEC2Region(svc, caller, "eu-west-1", url.Values{"Action": {"AttachInternetGateway"}, "InternetGatewayId": {igwEast}, "VpcId": {vWest}}); r.Code != 400 {
		t.Fatalf("expected cross-region AttachInternetGateway rejected, got %d: %s", r.Code, r.Body.String())
	}
	if r := callEC2Region(svc, caller, "eu-west-1", url.Values{"Action": {"CreateRoute"}, "RouteTableId": {rtbEast}, "DestinationCidrBlock": {"0.0.0.0/0"}, "GatewayId": {"igw-x"}}); r.Code != 400 {
		t.Fatalf("expected cross-region CreateRoute rejected, got %d: %s", r.Code, r.Body.String())
	}
	if r := callEC2Region(svc, caller, "eu-west-1", url.Values{"Action": {"RunInstances"}, "SubnetId": {subEast}}); r.Code != 400 {
		t.Fatalf("expected cross-region RunInstances subnet rejected, got %d: %s", r.Code, r.Body.String())
	}
	if r := callEC2Region(svc, caller, "eu-west-1", url.Values{"Action": {"RunInstances"}, "SubnetId": {subWest}, "SecurityGroupId.1": {sgEast}}); r.Code != 400 {
		t.Fatalf("expected cross-region RunInstances SG rejected, got %d: %s", r.Code, r.Body.String())
	}

	// Single-region mutation/delete handlers must reject cross-region targets.
	for _, tc := range []struct {
		name string
		vals url.Values
	}{
		{"DeleteVpc", url.Values{"Action": {"DeleteVpc"}, "VpcId": {vEast}}},
		{"DeleteSubnet", url.Values{"Action": {"DeleteSubnet"}, "SubnetId": {subEast}}},
		{"DeleteSecurityGroup", url.Values{"Action": {"DeleteSecurityGroup"}, "GroupId": {sgEast}}},
		{"AuthorizeSecurityGroupIngress", url.Values{"Action": {"AuthorizeSecurityGroupIngress"}, "GroupId": {sgEast}, "IpProtocol": {"tcp"}, "FromPort": {"80"}, "ToPort": {"80"}, "CidrIp": {"0.0.0.0/0"}}},
		{"DeleteRouteTable", url.Values{"Action": {"DeleteRouteTable"}, "RouteTableId": {rtbEast}}},
		{"ModifyVpcAttribute", url.Values{"Action": {"ModifyVpcAttribute"}, "VpcId": {vEast}, "EnableDnsHostnames.Value": {"false"}}},
	} {
		if r := callEC2Region(svc, caller, "eu-west-1", tc.vals); r.Code != 400 {
			t.Fatalf("expected cross-region %s rejected with 400, got %d: %s", tc.name, r.Code, r.Body.String())
		}
	}
}
