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

func extractTag(body, tag string) string {
	open := "<" + tag + ">"
	close := "</" + tag + ">"
	i := strings.Index(body, open)
	if i < 0 {
		return ""
	}
	j := strings.Index(body[i+len(open):], close)
	if j < 0 {
		return ""
	}
	return body[i+len(open) : i+len(open)+j]
}

func TestLaunchTemplatesAndTransitGateway(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "tgw.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	store := NewStore(st)
	svc := NewService(store, nil, nil, nil)
	sid := "s-tgw"
	c1 := &sts.CallerIdentity{SessionID: sid, AccountID: "111111111111"}
	c2 := &sts.CallerIdentity{SessionID: sid, AccountID: "222222222222"}

	call := func(c *sts.CallerIdentity, op string, vals url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		ok := svc.HandleAWS(rec, req, &gateway.ParsedRequest{Service: "ec2", Operation: op, Region: "us-east-1"}, c)
		if !ok {
			t.Fatalf("HandleAWS false for %s", op)
		}
		return rec
	}

	// Seed SG for Launch Template validation.
	_ = store.Put(ctx, sid, c1.AccountID, "us-east-1", "sg", "sg-1", SecurityGroup{ID: "sg-1", AccountID: c1.AccountID, Region: "us-east-1", VpcID: "vpc-a", Name: "web"})

	// 1. Launch Template CRUD + versioning.
	rec := call(c1, "CreateLaunchTemplate", url.Values{
		"LaunchTemplateName":                        {"web-lt"},
		"LaunchTemplateData.ImageId":                {"ami-ubuntu"},
		"LaunchTemplateData.InstanceType":           {"t3.small"},
		"LaunchTemplateData.SecurityGroupId.1":      {"sg-1"},
		"LaunchTemplateData.IamInstanceProfile.Arn": {"arn:aws:iam::111111111111:instance-profile/web"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("CreateLaunchTemplate: %d %s", rec.Code, rec.Body.String())
	}
	ltID := extractTag(rec.Body.String(), "launchTemplateId")
	if dup := call(c1, "CreateLaunchTemplate", url.Values{"LaunchTemplateName": {"web-lt"}}); dup.Code != http.StatusBadRequest {
		t.Fatalf("expected duplicate LT 400, got %d", dup.Code)
	}
	if v2 := call(c1, "CreateLaunchTemplateVersion", url.Values{"LaunchTemplateId": {ltID}, "LaunchTemplateData.InstanceType": {"t3.micro"}}); v2.Code != http.StatusOK || extractTag(v2.Body.String(), "versionNumber") != "2" {
		t.Fatalf("CreateLaunchTemplateVersion: %d %s", v2.Code, v2.Body.String())
	}
	// Verify $Latest returns ONLY v2 (not v1) and version 1 retains sg-1 + iamInstanceProfile.
	if dv := call(c1, "DescribeLaunchTemplateVersions", url.Values{"LaunchTemplateId": {ltID}, "LaunchTemplateVersion.1": {"$Latest"}}); dv.Code != http.StatusOK || !strings.Contains(dv.Body.String(), "t3.micro") || strings.Contains(dv.Body.String(), "t3.small") {
		t.Fatalf("DescribeLaunchTemplateVersions $Latest filter failed: %d %s", dv.Code, dv.Body.String())
	}
	if dv1 := call(c1, "DescribeLaunchTemplateVersions", url.Values{"LaunchTemplateId": {ltID}, "LaunchTemplateVersion.1": {"1"}}); dv1.Code != http.StatusOK || !strings.Contains(dv1.Body.String(), "<item>sg-1</item>") || !strings.Contains(dv1.Body.String(), "instance-profile/web") {
		t.Fatalf("DescribeLaunchTemplateVersions v1 missing SG/profile: %d %s", dv1.Code, dv1.Body.String())
	}
	if x := call(c2, "DeleteLaunchTemplate", url.Values{"LaunchTemplateId": {ltID}}); x.Code != http.StatusBadRequest {
		t.Fatalf("expected cross-account DeleteLaunchTemplate 400, got %d", x.Code)
	}
	if d := call(c1, "DeleteLaunchTemplate", url.Values{"LaunchTemplateId": {ltID}}); d.Code != http.StatusOK {
		t.Fatalf("DeleteLaunchTemplate: %d %s", d.Code, d.Body.String())
	}

	// 2. Seed two VPCs + subnets + route tables in acct1.
	_ = store.Put(ctx, sid, c1.AccountID, "us-east-1", "vpc", "vpc-a", VPC{ID: "vpc-a", AccountID: c1.AccountID, Region: "us-east-1", CidrBlock: "10.10.0.0/16", State: "available"})
	_ = store.Put(ctx, sid, c1.AccountID, "us-east-1", "vpc", "vpc-b", VPC{ID: "vpc-b", AccountID: c1.AccountID, Region: "us-east-1", CidrBlock: "10.20.0.0/16", State: "available"})
	_ = store.Put(ctx, sid, c1.AccountID, "us-east-1", "subnet", "sub-a", Subnet{ID: "sub-a", VpcID: "vpc-a", AccountID: c1.AccountID, Region: "us-east-1", CidrBlock: "10.10.1.0/24", RouterIP: "10.10.1.1"})
	_ = store.Put(ctx, sid, c1.AccountID, "us-east-1", "subnet", "sub-b", Subnet{ID: "sub-b", VpcID: "vpc-b", AccountID: c1.AccountID, Region: "us-east-1", CidrBlock: "10.20.1.0/24", RouterIP: "10.20.1.1"})
	_ = store.Put(ctx, sid, c1.AccountID, "us-east-1", "rtb", "rtb-a", RouteTable{ID: "rtb-a", VpcID: "vpc-a", AccountID: c1.AccountID, Region: "us-east-1", IsMain: true})

	// 3. Create TGW (auto-creates default RTB).
	tgwRec := call(c1, "CreateTransitGateway", url.Values{"Description": {"hub"}})
	if tgwRec.Code != http.StatusOK {
		t.Fatalf("CreateTransitGateway: %d %s", tgwRec.Code, tgwRec.Body.String())
	}
	tgwID := extractTag(tgwRec.Body.String(), "transitGatewayId")
	rtbID := extractTag(tgwRec.Body.String(), "associationDefaultRouteTableId")
	if tgwID == "" || rtbID == "" {
		t.Fatalf("missing tgw/rtb IDs: %s", tgwRec.Body.String())
	}

	// Attach requires SubnetIds and rejects duplicates.
	if bad := call(c1, "CreateTransitGatewayVpcAttachment", url.Values{"TransitGatewayId": {tgwID}, "VpcId": {"vpc-a"}}); bad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 missing SubnetIds, got %d", bad.Code)
	}
	// Attach both VPCs (auto-associates & auto-propagates into default RTB).
	attARec := call(c1, "CreateTransitGatewayVpcAttachment", url.Values{"TransitGatewayId": {tgwID}, "VpcId": {"vpc-a"}, "SubnetIds.1": {"sub-a"}})
	attBRec := call(c1, "CreateTransitGatewayVpcAttachment", url.Values{"TransitGatewayId": {tgwID}, "VpcId": {"vpc-b"}, "SubnetIds.1": {"sub-b"}})
	attA := extractTag(attARec.Body.String(), "transitGatewayAttachmentId")
	attB := extractTag(attBRec.Body.String(), "transitGatewayAttachmentId")
	if attARec.Code != 200 || attBRec.Code != 200 || !strings.Contains(attARec.Body.String(), "<item>sub-a</item>") {
		t.Fatalf("attachments failed or missing subnetIds: %s / %s", attARec.Body.String(), attBRec.Body.String())
	}
	if dup := call(c1, "CreateTransitGatewayVpcAttachment", url.Values{"TransitGatewayId": {tgwID}, "VpcId": {"vpc-a"}, "SubnetIds.1": {"sub-a"}}); dup.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 duplicate VPC attachment, got %d", dup.Code)
	}

	// VPC CreateRoute targeting TGW.
	cr := call(c1, "CreateRoute", url.Values{"RouteTableId": {"rtb-a"}, "DestinationCidrBlock": {"10.20.0.0/16"}, "TransitGatewayId": {tgwID}})
	if cr.Code != http.StatusOK {
		t.Fatalf("CreateRoute TGW: %d %s", cr.Code, cr.Body.String())
	}

	// Search routes shows both propagated CIDRs.
	sr := call(c1, "SearchTransitGatewayRoutes", url.Values{"TransitGatewayRouteTableId": {rtbID}})
	if !strings.Contains(sr.Body.String(), "10.10.0.0/16") || !strings.Contains(sr.Body.String(), "10.20.0.0/16") {
		t.Fatalf("expected propagated CIDRs in SearchTransitGatewayRoutes: %s", sr.Body.String())
	}

	// Static blackhole overrides propagated route for 10.20.0.0/16.
	bh := call(c1, "CreateTransitGatewayRoute", url.Values{"TransitGatewayRouteTableId": {rtbID}, "DestinationCidrBlock": {"10.20.0.0/16"}, "Blackhole": {"true"}})
	if bh.Code != http.StatusOK {
		t.Fatalf("CreateTransitGatewayRoute blackhole: %d %s", bh.Code, bh.Body.String())
	}
	sr2 := call(c1, "SearchTransitGatewayRoutes", url.Values{"TransitGatewayRouteTableId": {rtbID}})
	if !strings.Contains(sr2.Body.String(), "<state>blackhole</state>") {
		t.Fatalf("expected blackhole override in SearchTransitGatewayRoutes: %s", sr2.Body.String())
	}

	// Cannot delete TGW with active attachments.
	if del := call(c1, "DeleteTransitGateway", url.Values{"TransitGatewayId": {tgwID}}); del.Code != http.StatusBadRequest {
		t.Fatalf("expected DeleteTransitGateway 400 with active attachments, got %d", del.Code)
	}
	_ = call(c1, "DeleteTransitGatewayVpcAttachment", url.Values{"TransitGatewayAttachmentId": {attA}})
	_ = call(c1, "DeleteTransitGatewayVpcAttachment", url.Values{"TransitGatewayAttachmentId": {attB}})
	if del := call(c1, "DeleteTransitGateway", url.Values{"TransitGatewayId": {tgwID}}); del.Code != http.StatusOK {
		t.Fatalf("DeleteTransitGateway after detach: %d %s", del.Code, del.Body.String())
	}
}

func TestTransitGatewayPeeringVPNAndModify(t *testing.T) {
	st, err := db.Open(filepath.Join(t.TempDir(), "tgw-peer.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	store := NewStore(st)
	svc := NewService(store, nil, nil, nil)
	c1 := &sts.CallerIdentity{SessionID: "s-peer", AccountID: "111111111111"}
	call := func(op string, vals url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		svc.HandleAWS(rec, req, &gateway.ParsedRequest{Service: "ec2", Operation: op, Region: "us-east-1"}, c1)
		return rec
	}

	tgw1 := extractTag(call("CreateTransitGateway", url.Values{"Description": {"hub-1"}}).Body.String(), "transitGatewayId")
	tgw2 := extractTag(call("CreateTransitGateway", url.Values{"Description": {"hub-2"}}).Body.String(), "transitGatewayId")
	mod := call("ModifyTransitGateway", url.Values{"TransitGatewayId": {tgw1}, "Description": {"hub-1-updated"}})
	if mod.Code != 200 || !strings.Contains(mod.Body.String(), "hub-1-updated") {
		t.Fatalf("ModifyTransitGateway failed: %d %s", mod.Code, mod.Body.String())
	}
	peerRec := call("CreateTransitGatewayPeeringAttachment", url.Values{"TransitGatewayId": {tgw1}, "PeerTransitGatewayId": {tgw2}})
	peerID := extractTag(peerRec.Body.String(), "transitGatewayAttachmentId")
	if peerRec.Code != 200 || !strings.Contains(peerRec.Body.String(), "pendingAcceptance") {
		t.Fatalf("CreateTransitGatewayPeeringAttachment failed: %d %s", peerRec.Code, peerRec.Body.String())
	}
	acc := call("AcceptTransitGatewayPeeringAttachment", url.Values{"TransitGatewayAttachmentId": {peerID}})
	if acc.Code != 200 || !strings.Contains(acc.Body.String(), "<state>available</state>") {
		t.Fatalf("AcceptTransitGatewayPeeringAttachment failed: %d %s", acc.Code, acc.Body.String())
	}
	// VPN connection targeting TGW auto-creates a VPN attachment.
	_ = call("CreateVpnConnection", url.Values{"Type": {"ipsec.1"}, "TransitGatewayId": {tgw1}, "CustomerGatewayId": {"cgw-1"}})
	allAtts := call("DescribeTransitGatewayAttachments", url.Values{}).Body.String()
	if !strings.Contains(allAtts, "<resourceType>peering</resourceType>") || !strings.Contains(allAtts, "<resourceType>vpn</resourceType>") {
		t.Fatalf("expected peering and vpn attachments in DescribeTransitGatewayAttachments: %s", allAtts)
	}
	if del := call("DeleteTransitGatewayPeeringAttachment", url.Values{"TransitGatewayAttachmentId": {peerID}}); del.Code != 200 {
		t.Fatalf("DeleteTransitGatewayPeeringAttachment failed: %d %s", del.Code, del.Body.String())
	}
}
