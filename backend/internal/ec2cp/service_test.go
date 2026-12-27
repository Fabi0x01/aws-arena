package ec2cp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func newTestEC2(t *testing.T, hostCIDRs []string) (*Service, *Store, *iam.Store, *iam.Evaluator, *sts.CallerIdentity) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "ec2.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	store := NewStore(d)
	svc := NewService(store, iamStore, eval, func(context.Context) ([]string, error) {
		return hostCIDRs, nil
	})
	caller := &sts.CallerIdentity{
		SessionID:    "s-ec2",
		AccountID:    "111111111111",
		PrincipalARN: "arn:aws:iam::111111111111:role/Dev",
	}
	return svc, store, iamStore, eval, caller
}

func callEC2(t *testing.T, svc *Service, caller *sts.CallerIdentity, vals url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(vals.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Arena-Session", caller.SessionID)
	rec := httptest.NewRecorder()
	parsed := &gateway.ParsedRequest{Service: "ec2", Operation: vals.Get("Action"), Action: "ec2:" + vals.Get("Action"), Region: "us-east-1"}
	if !svc.HandleAWS(rec, req, parsed, caller) {
		t.Fatalf("HandleAWS returned false for %s", vals.Get("Action"))
	}
	return rec
}

func extractXMLTag(body, tag string) string {
	re := regexp.MustCompile(`<` + tag + `>([^<]+)</` + tag + `>`)
	m := re.FindStringSubmatch(body)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

func TestCreateVpcRejectsHostCIDROverlap(t *testing.T) {
	svc, _, _, _, caller := newTestEC2(t, []string{"172.17.0.0/16"})
	for _, cidr := range []string{"172.17.0.0/16", "172.17.1.0/24"} {
		rec := callEC2(t, svc, caller, url.Values{"Action": {"CreateVpc"}, "CidrBlock": {cidr}})
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "<Code>InvalidVpcRange</Code>") {
			t.Fatalf("expected 400 InvalidVpcRange for %s, got %d: %s", cidr, rec.Code, rec.Body.String())
		}
	}
}

func TestVPCSubnetRouteTableSGAndNACLCRUD(t *testing.T) {
	svc, _, _, _, caller := newTestEC2(t, []string{"172.17.0.0/16"})

	vpcRec := callEC2(t, svc, caller, url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.0.0.0/16"}})
	vpcID := extractXMLTag(vpcRec.Body.String(), "vpcId")
	if !strings.HasPrefix(vpcID, "vpc-") {
		t.Fatalf("expected vpc- prefix, got %s", vpcRec.Body.String())
	}

	subRec := callEC2(t, svc, caller, url.Values{"Action": {"CreateSubnet"}, "VpcId": {vpcID}, "CidrBlock": {"10.0.1.0/24"}})
	subID := extractXMLTag(subRec.Body.String(), "subnetId")
	if !strings.HasPrefix(subID, "subnet-") {
		t.Fatalf("expected subnet- prefix, got %s", subRec.Body.String())
	}

	rtbRec := callEC2(t, svc, caller, url.Values{"Action": {"CreateRouteTable"}, "VpcId": {vpcID}})
	rtbID := extractXMLTag(rtbRec.Body.String(), "routeTableId")
	if !strings.HasPrefix(rtbID, "rtb-") {
		t.Fatalf("expected rtb- prefix, got %s", rtbRec.Body.String())
	}

	sgRec := callEC2(t, svc, caller, url.Values{"Action": {"CreateSecurityGroup"}, "VpcId": {vpcID}, "GroupName": {"web"}, "GroupDescription": {"web sg"}})
	sgID := extractXMLTag(sgRec.Body.String(), "groupId")
	if !strings.HasPrefix(sgID, "sg-") {
		t.Fatalf("expected sg- prefix, got %s", sgRec.Body.String())
	}

	aclRec := callEC2(t, svc, caller, url.Values{"Action": {"CreateNetworkAcl"}, "VpcId": {vpcID}})
	aclID := extractXMLTag(aclRec.Body.String(), "networkAclId")
	if !strings.HasPrefix(aclID, "acl-") {
		t.Fatalf("expected acl- prefix, got %s", aclRec.Body.String())
	}

	authRec := callEC2(t, svc, caller, url.Values{
		"Action":                            {"AuthorizeSecurityGroupIngress"},
		"GroupId":                           {sgID},
		"IpPermissions.1.IpProtocol":        {"tcp"},
		"IpPermissions.1.FromPort":          {"80"},
		"IpPermissions.1.ToPort":            {"80"},
		"IpPermissions.1.IpRanges.1.CidrIp": {"0.0.0.0/0"},
	})
	if authRec.Code != http.StatusOK {
		t.Fatalf("AuthorizeSecurityGroupIngress failed: %d %s", authRec.Code, authRec.Body.String())
	}

	// Drain events and verify kinds emitted.
	kinds := map[string]bool{}
	for len(svc.Events()) > 0 {
		ev := <-svc.Events()
		kinds[ev.Kind] = true
	}
	for _, want := range []string{"vpc", "subnet", "rtb", "sg", "nacl"} {
		if !kinds[want] {
			t.Errorf("expected reconcile event kind %q, got %v", want, kinds)
		}
	}
}

func TestCreateVpcEndpointStoresPolicy(t *testing.T) {
	svc, _, iamStore, _, caller := newTestEC2(t, nil)
	vpcRec := callEC2(t, svc, caller, url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.10.0.0/16"}})
	vpcID := extractXMLTag(vpcRec.Body.String(), "vpcId")

	pol := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::allowed/*"}]}`
	rec := callEC2(t, svc, caller, url.Values{
		"Action":          {"CreateVpcEndpoint"},
		"VpcId":           {vpcID},
		"ServiceName":     {"com.amazonaws.us-east-1.s3"},
		"VpcEndpointType": {"Gateway"},
		"PolicyDocument":  {pol},
	})
	vpceID := extractXMLTag(rec.Body.String(), "vpcEndpointId")
	if !strings.HasPrefix(vpceID, "vpce-") {
		t.Fatalf("expected vpce- id, got %s", rec.Body.String())
	}
	arn := "arn:aws:ec2:us-east-1:111111111111:vpc-endpoint/" + vpceID
	doc, err := iamStore.GetResourcePolicy(context.Background(), caller.SessionID, arn)
	if err != nil || doc == nil || len(doc.Statement) != 1 {
		t.Fatalf("expected stored VPCE policy at %s, got doc=%+v err=%v", arn, doc, err)
	}

	// Interface endpoint for KMS.
	subRec := callEC2(t, svc, caller, url.Values{"Action": {"CreateSubnet"}, "VpcId": {vpcID}, "CidrBlock": {"10.10.1.0/24"}})
	subID := extractXMLTag(subRec.Body.String(), "subnetId")
	ifRec := callEC2(t, svc, caller, url.Values{
		"Action":          {"CreateVpcEndpoint"},
		"VpcId":           {vpcID},
		"ServiceName":     {"com.amazonaws.us-east-1.kms"},
		"VpcEndpointType": {"Interface"},
		"SubnetId.1":      {subID},
	})
	if !strings.Contains(ifRec.Body.String(), "vpce-") {
		t.Fatalf("expected interface vpce created, got %s", ifRec.Body.String())
	}
}

func TestCreateEncryptedEBSVolumeRequiresKMSPermission(t *testing.T) {
	svc, _, iamStore, eval, caller := newTestEC2(t, nil)
	_, _ = iamStore.CreateRole(context.Background(), caller.SessionID, caller.AccountID, "Dev", iam.PolicyDoc{})
	eval.Invalidate(caller.SessionID)

	rec := callEC2(t, svc, caller, url.Values{
		"Action":           {"CreateVolume"},
		"AvailabilityZone": {"us-east-1a"},
		"Size":             {"10"},
		"Encrypted":        {"true"},
		"KmsKeyId":         {"arn:aws:kms:us-east-1:111111111111:key/k-1"},
	})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "UnauthorizedOperation") {
		t.Fatalf("expected 403 UnauthorizedOperation without KMS permission, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestAuthorizeSecurityGroupIngressFlatCLIParams(t *testing.T) {
	svc, store, _, _, caller := newTestEC2(t, nil)
	vpcRec := callEC2(t, svc, caller, url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.20.0.0/16"}})
	vpcID := extractXMLTag(vpcRec.Body.String(), "vpcId")
	sgRec := callEC2(t, svc, caller, url.Values{"Action": {"CreateSecurityGroup"}, "VpcId": {vpcID}, "GroupName": {"web-sg"}, "GroupDescription": {"web"}})
	sgID := extractXMLTag(sgRec.Body.String(), "groupId")

	rec := callEC2(t, svc, caller, url.Values{
		"Action":     {"AuthorizeSecurityGroupIngress"},
		"GroupId":    {sgID},
		"IpProtocol": {"tcp"},
		"FromPort":   {"80"},
		"ToPort":     {"80"},
		"CidrIp":     {"0.0.0.0/0"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("AuthorizeSecurityGroupIngress flat failed: %d %s", rec.Code, rec.Body.String())
	}
	var sg SecurityGroup
	if ok, err := store.Get(context.Background(), caller.SessionID, "sg", sgID, &sg); err != nil || !ok {
		t.Fatalf("store.Get sg: ok=%v err=%v", ok, err)
	}
	if len(sg.Ingress) != 1 || sg.Ingress[0].Protocol != "tcp" || sg.Ingress[0].FromPort != 80 || sg.Ingress[0].ToPort != 80 || sg.Ingress[0].CidrIP != "0.0.0.0/0" {
		t.Fatalf("expected flat ingress rule tcp/80 0.0.0.0/0, got %+v", sg.Ingress)
	}
}

func TestDefaultSecurityGroupSelfReferencingIngress(t *testing.T) {
	svc, store, _, _, caller := newTestEC2(t, nil)
	vpcRec := callEC2(t, svc, caller, url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.55.0.0/16"}})
	vpcID := extractXMLTag(vpcRec.Body.String(), "vpcId")
	sgs, err := ListTypedByAccount[SecurityGroup](context.Background(), store, caller.SessionID, caller.AccountID, "sg")
	if err != nil {
		t.Fatal(err)
	}
	var def *SecurityGroup
	for i := range sgs {
		if sgs[i].VpcID == vpcID && sgs[i].Name == "default" {
			def = &sgs[i]
			break
		}
	}
	if def == nil {
		t.Fatal("default security group not created with VPC")
	}
	if len(def.Ingress) != 1 || def.Ingress[0].Protocol != "-1" || def.Ingress[0].SourceSecurityGroupID != def.ID {
		t.Fatalf("expected self-referencing all-traffic ingress on default SG %s, got %+v", def.ID, def.Ingress)
	}
}

func TestEC2ValidationNACLAssociationDescribeAndVPCECleanup(t *testing.T) {
	svc, store, iamStore, _, caller := newTestEC2(t, []string{"172.17.0.0/16"})

	// 1. Reject invalid/injectable CIDR, protocol, and VPCE service name.
	badCIDR := callEC2(t, svc, caller, url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.0.0.0/16; id"}})
	if badCIDR.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on injectable CIDR, got %d: %s", badCIDR.Code, badCIDR.Body.String())
	}
	vpcRec := callEC2(t, svc, caller, url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.40.0.0/16"}})
	vpcID := extractXMLTag(vpcRec.Body.String(), "vpcId")
	subRec := callEC2(t, svc, caller, url.Values{"Action": {"CreateSubnet"}, "VpcId": {vpcID}, "CidrBlock": {"10.40.1.0/24"}})
	subID := extractXMLTag(subRec.Body.String(), "subnetId")
	sgRec := callEC2(t, svc, caller, url.Values{"Action": {"CreateSecurityGroup"}, "VpcId": {vpcID}, "GroupName": {"g"}, "GroupDescription": {"d"}})
	sgID := extractXMLTag(sgRec.Body.String(), "groupId")

	badProto := callEC2(t, svc, caller, url.Values{"Action": {"AuthorizeSecurityGroupIngress"}, "GroupId": {sgID}, "IpProtocol": {"tcp;id"}, "FromPort": {"80"}, "ToPort": {"80"}, "CidrIp": {"0.0.0.0/0"}})
	if badProto.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on injectable protocol, got %d: %s", badProto.Code, badProto.Body.String())
	}
	badSvc := callEC2(t, svc, caller, url.Values{"Action": {"CreateVpcEndpoint"}, "VpcId": {vpcID}, "ServiceName": {"com.amazonaws.us-east-1.s3;id"}})
	if badSvc.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on injectable ServiceName, got %d: %s", badSvc.Code, badSvc.Body.String())
	}

	// 2. ReplaceNetworkAclAssociation removes subnet from prior NACL.
	a1 := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateNetworkAcl"}, "VpcId": {vpcID}}).Body.String(), "networkAclId")
	a2 := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateNetworkAcl"}, "VpcId": {vpcID}}).Body.String(), "networkAclId")
	callEC2(t, svc, caller, url.Values{"Action": {"ReplaceNetworkAclAssociation"}, "NetworkAclId": {a1}, "SubnetId": {subID}})
	callEC2(t, svc, caller, url.Values{"Action": {"ReplaceNetworkAclAssociation"}, "NetworkAclId": {a2}, "SubnetId": {subID}})
	var nacl1, nacl2 NetworkAcl
	_, _ = store.Get(context.Background(), caller.SessionID, "nacl", a1, &nacl1)
	_, _ = store.Get(context.Background(), caller.SessionID, "nacl", a2, &nacl2)
	if len(nacl1.SubnetIDs) != 0 || len(nacl2.SubnetIDs) != 1 || nacl2.SubnetIDs[0] != subID {
		t.Fatalf("expected subnet moved from a1 to a2, got a1=%v a2=%v", nacl1.SubnetIDs, nacl2.SubnetIDs)
	}

	// 3. Describe* includes rules/entries/associations/groups/attachments.
	callEC2(t, svc, caller, url.Values{"Action": {"AuthorizeSecurityGroupIngress"}, "GroupId": {sgID}, "IpProtocol": {"tcp"}, "FromPort": {"443"}, "ToPort": {"443"}, "CidrIp": {"0.0.0.0/0"}})
	dsg := callEC2(t, svc, caller, url.Values{"Action": {"DescribeSecurityGroups"}}).Body.String()
	if !strings.Contains(dsg, "<ipPermissions>") || !strings.Contains(dsg, "<fromPort>443</fromPort>") {
		t.Fatalf("DescribeSecurityGroups missing rules: %s", dsg)
	}
	dacl := callEC2(t, svc, caller, url.Values{"Action": {"DescribeNetworkAcls"}}).Body.String()
	if !strings.Contains(dacl, "<entrySet>") || !strings.Contains(dacl, "<associationSet>") {
		t.Fatalf("DescribeNetworkAcls missing entries/associations: %s", dacl)
	}

	// 4. RunInstances without SecurityGroupId attaches default SG.
	instRec := callEC2(t, svc, caller, url.Values{"Action": {"RunInstances"}, "SubnetId": {subID}})
	instID := extractXMLTag(instRec.Body.String(), "instanceId")
	var inst Instance
	_, _ = store.Get(context.Background(), caller.SessionID, "instance", instID, &inst)
	if len(inst.SecurityGroupIDs) != 1 {
		t.Fatalf("expected default SG attached on RunInstances, got %v", inst.SecurityGroupIDs)
	}
	if _, err := time.Parse(time.RFC3339Nano, inst.LaunchTime); err != nil {
		t.Fatalf("expected valid RFC3339Nano LaunchTime on RunInstances, got %q (err=%v)", inst.LaunchTime, err)
	}
	di := callEC2(t, svc, caller, url.Values{"Action": {"DescribeInstances"}}).Body.String()
	if !strings.Contains(di, "<groupSet>") || !strings.Contains(di, "<metadataOptions>") {
		t.Fatalf("DescribeInstances missing groupSet/metadataOptions: %s", di)
	}

	// 5. DeleteVpcEndpoints removes RTB route and IAM resource policy.
	rtbID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateRouteTable"}, "VpcId": {vpcID}}).Body.String(), "routeTableId")
	pol := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:*","Resource":"*"}]}`
	vpceID := extractXMLTag(callEC2(t, svc, caller, url.Values{
		"Action": {"CreateVpcEndpoint"}, "VpcId": {vpcID}, "ServiceName": {"com.amazonaws.us-east-1.s3"},
		"VpcEndpointType": {"Gateway"}, "RouteTableId.1": {rtbID}, "PolicyDocument": {pol},
	}).Body.String(), "vpcEndpointId")
	callEC2(t, svc, caller, url.Values{"Action": {"DeleteVpcEndpoints"}, "VpcEndpointId.1": {vpceID}})
	var rtb RouteTable
	_, _ = store.Get(context.Background(), caller.SessionID, "rtb", rtbID, &rtb)
	for _, rt := range rtb.Routes {
		if rt.VpcEndpointID == vpceID {
			t.Fatalf("expected route for deleted VPCE %s removed", vpceID)
		}
	}
	vpceARN := "arn:aws:ec2:us-east-1:111111111111:vpc-endpoint/" + vpceID
	if doc, _ := iamStore.GetResourcePolicy(context.Background(), caller.SessionID, vpceARN); doc != nil {
		t.Fatalf("expected VPCE resource policy deleted, got %+v", doc)
	}
}

func TestEC2DescribeScopedByAccountID(t *testing.T) {
	svc, _, _, _, caller1 := newTestEC2(t, nil)
	caller2 := &sts.CallerIdentity{
		SessionID:    caller1.SessionID,
		AccountID:    "222222222222",
		PrincipalARN: "arn:aws:iam::222222222222:role/Admin",
	}
	vpc1 := extractXMLTag(callEC2(t, svc, caller1, url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.1.0.0/16"}}).Body.String(), "vpcId")
	vpc2 := extractXMLTag(callEC2(t, svc, caller2, url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.2.0.0/16"}}).Body.String(), "vpcId")

	d1 := callEC2(t, svc, caller1, url.Values{"Action": {"DescribeVpcs"}}).Body.String()
	d2 := callEC2(t, svc, caller2, url.Values{"Action": {"DescribeVpcs"}}).Body.String()
	if !strings.Contains(d1, vpc1) || strings.Contains(d1, vpc2) {
		t.Fatalf("account 1 should only see %s, got %s", vpc1, d1)
	}
	if !strings.Contains(d2, vpc2) || strings.Contains(d2, vpc1) {
		t.Fatalf("account 2 should only see %s, got %s", vpc2, d2)
	}
}

func TestEC2CrossAccountMutationIsolationAndUniqueIPs(t *testing.T) {
	svc, store, _, _, caller1 := newTestEC2(t, nil)
	caller2 := &sts.CallerIdentity{
		SessionID:    caller1.SessionID,
		AccountID:    "222222222222",
		PrincipalARN: "arn:aws:iam::222222222222:role/Admin",
	}
	ctx := context.Background()

	// Account 1 creates VPC, Subnet, SG, Volume, Instance with public IP, EIP.
	vpc1 := extractXMLTag(callEC2(t, svc, caller1, url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.1.0.0/16"}}).Body.String(), "vpcId")
	sub1 := extractXMLTag(callEC2(t, svc, caller1, url.Values{"Action": {"CreateSubnet"}, "VpcId": {vpc1}, "CidrBlock": {"10.1.1.0/24"}}).Body.String(), "subnetId")
	sg1 := extractXMLTag(callEC2(t, svc, caller1, url.Values{"Action": {"CreateSecurityGroup"}, "VpcId": {vpc1}, "GroupName": {"a1-sg"}, "GroupDescription": {"d"}}).Body.String(), "groupId")
	vol1 := extractXMLTag(callEC2(t, svc, caller1, url.Values{"Action": {"CreateVolume"}, "Size": {"8"}, "AvailabilityZone": {"us-east-1a"}}).Body.String(), "volumeId")
	inst1Rec := callEC2(t, svc, caller1, url.Values{"Action": {"RunInstances"}, "SubnetId": {sub1}, "AssociatePublicIpAddress": {"true"}})
	inst1 := extractXMLTag(inst1Rec.Body.String(), "instanceId")
	ip1 := extractXMLTag(inst1Rec.Body.String(), "ipAddress")
	eip1 := extractXMLTag(callEC2(t, svc, caller1, url.Values{"Action": {"AllocateAddress"}}).Body.String(), "publicIp")

	// Account 2 creates its own VPC & Subnet & Instance & EIP -> Public IP and EIP MUST differ from Account 1.
	vpc2 := extractXMLTag(callEC2(t, svc, caller2, url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.2.0.0/16"}}).Body.String(), "vpcId")
	sub2 := extractXMLTag(callEC2(t, svc, caller2, url.Values{"Action": {"CreateSubnet"}, "VpcId": {vpc2}, "CidrBlock": {"10.2.1.0/24"}}).Body.String(), "subnetId")
	inst2Rec := callEC2(t, svc, caller2, url.Values{"Action": {"RunInstances"}, "SubnetId": {sub2}, "AssociatePublicIpAddress": {"true"}})
	ip2 := extractXMLTag(inst2Rec.Body.String(), "ipAddress")
	eip2 := extractXMLTag(callEC2(t, svc, caller2, url.Values{"Action": {"AllocateAddress"}}).Body.String(), "publicIp")
	if ip1 == "" || ip2 == "" || ip1 == ip2 {
		t.Fatalf("expected distinct session-wide public IPs across accounts, got %q and %q", ip1, ip2)
	}
	if eip1 == "" || eip2 == "" || eip1 == eip2 {
		t.Fatalf("expected distinct session-wide EIPs across accounts, got %q and %q", eip1, eip2)
	}

	// Account 2 MUST NOT be able to delete/terminate/mutate Account 1's resources.
	if rec := callEC2(t, svc, caller2, url.Values{"Action": {"DeleteVpc"}, "VpcId": {vpc1}}); rec.Code < 400 {
		t.Fatalf("expected cross-account DeleteVpc denied, got %d", rec.Code)
	}
	if rec := callEC2(t, svc, caller2, url.Values{"Action": {"TerminateInstances"}, "InstanceId.1": {inst1}}); rec.Code < 400 {
		t.Fatalf("expected cross-account TerminateInstances denied, got %d", rec.Code)
	}
	var chkInst Instance
	if ok, _ := store.Get(ctx, caller1.SessionID, "instance", inst1, &chkInst); !ok || chkInst.State != "running" {
		t.Fatalf("expected account 1 instance still running, got ok=%v inst=%+v", ok, chkInst)
	}
	if rec := callEC2(t, svc, caller2, url.Values{"Action": {"AuthorizeSecurityGroupIngress"}, "GroupId": {sg1}, "IpProtocol": {"tcp"}, "FromPort": {"22"}, "ToPort": {"22"}, "CidrIp": {"0.0.0.0/0"}}); rec.Code < 400 {
		t.Fatalf("expected cross-account AuthorizeSecurityGroupIngress denied, got %d", rec.Code)
	}
	if rec := callEC2(t, svc, caller2, url.Values{"Action": {"CreateSnapshot"}, "VolumeId": {vol1}}); rec.Code < 400 {
		t.Fatalf("expected cross-account CreateSnapshot denied, got %d", rec.Code)
	}
	if rec := callEC2(t, svc, caller2, url.Values{"Action": {"CreateSubnet"}, "VpcId": {vpc1}, "CidrBlock": {"10.1.9.0/24"}}); rec.Code < 400 {
		t.Fatalf("expected cross-account CreateSubnet in foreign VPC denied, got %d", rec.Code)
	}
	if rec := callEC2(t, svc, caller2, url.Values{"Action": {"CreateVpcEndpoint"}, "VpcId": {vpc1}, "ServiceName": {"com.amazonaws.us-east-1.s3"}}); rec.Code < 400 {
		t.Fatalf("expected cross-account CreateVpcEndpoint in foreign VPC denied, got %d", rec.Code)
	}
}

func TestEC2DeleteAndDisassociateOperations(t *testing.T) {
	svc, store, _, _, caller := newTestEC2(t, []string{"192.168.0.0/16"})

	vpcID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.20.0.0/16"}}).Body.String(), "vpcId")
	subID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateSubnet"}, "VpcId": {vpcID}, "CidrBlock": {"10.20.1.0/24"}}).Body.String(), "subnetId")
	igwID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateInternetGateway"}}).Body.String(), "internetGatewayId")
	_ = callEC2(t, svc, caller, url.Values{"Action": {"AttachInternetGateway"}, "InternetGatewayId": {igwID}, "VpcId": {vpcID}})
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"DeleteInternetGateway"}, "InternetGatewayId": {igwID}}); rec.Code < 400 {
		t.Fatalf("expected attached IGW delete rejected, got %d", rec.Code)
	}
	_ = callEC2(t, svc, caller, url.Values{"Action": {"DetachInternetGateway"}, "InternetGatewayId": {igwID}, "VpcId": {vpcID}})
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"DeleteInternetGateway"}, "InternetGatewayId": {igwID}}); rec.Code != 200 {
		t.Fatalf("expected detached IGW delete 200, got %d %s", rec.Code, rec.Body.String())
	}

	rtbID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateRouteTable"}, "VpcId": {vpcID}}).Body.String(), "routeTableId")
	assocID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"AssociateRouteTable"}, "RouteTableId": {rtbID}, "SubnetId": {subID}}).Body.String(), "associationId")
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"DeleteRouteTable"}, "RouteTableId": {rtbID}}); rec.Code < 400 {
		t.Fatalf("expected associated RTB delete rejected, got %d", rec.Code)
	}
	descRTB := callEC2(t, svc, caller, url.Values{"Action": {"DescribeRouteTables"}}).Body.String()
	if !strings.Contains(descRTB, "<routeTableAssociationId>"+assocID+"</routeTableAssociationId>") {
		t.Fatalf("expected DescribeRouteTables to emit routeTableAssociationId %s, got: %s", assocID, descRTB)
	}
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"DisassociateRouteTable"}, "AssociationId": {"rtbassoc-" + rtbID + "-subnet-missing"}}); rec.Code < 400 {
		t.Fatalf("expected bogus DisassociateRouteTable rejected, got %d", rec.Code)
	}
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"DisassociateRouteTable"}, "AssociationId": {assocID}}); rec.Code != 200 {
		t.Fatalf("expected disassociate 200, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"DeleteRouteTable"}, "RouteTableId": {rtbID}}); rec.Code != 200 {
		t.Fatalf("expected unassociated RTB delete 200, got %d %s", rec.Code, rec.Body.String())
	}

	sgID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateSecurityGroup"}, "VpcId": {vpcID}, "GroupName": {"tmp-sg"}, "GroupDescription": {"tmp"}}).Body.String(), "groupId")
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"DeleteSecurityGroup"}, "GroupId": {sgID}}); rec.Code != 200 {
		t.Fatalf("expected DeleteSecurityGroup 200, got %d", rec.Code)
	}
	naclID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateNetworkAcl"}, "VpcId": {vpcID}}).Body.String(), "networkAclId")
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"DeleteNetworkAcl"}, "NetworkAclId": {naclID}}); rec.Code != 200 {
		t.Fatalf("expected DeleteNetworkAcl 200, got %d", rec.Code)
	}
	allocID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"AllocateAddress"}}).Body.String(), "allocationId")
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"ReleaseAddress"}, "AllocationId": {allocID}}); rec.Code != 200 {
		t.Fatalf("expected ReleaseAddress 200, got %d", rec.Code)
	}
	natID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateNatGateway"}, "SubnetId": {subID}}).Body.String(), "natGatewayId")
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"DeleteNatGateway"}, "NatGatewayId": {natID}}); rec.Code != 200 {
		t.Fatalf("expected DeleteNatGateway 200, got %d", rec.Code)
	}
	pcxID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateVpcPeeringConnection"}, "VpcId": {vpcID}, "PeerVpcId": {vpcID}}).Body.String(), "vpcPeeringConnectionId")
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"DeleteVpcPeeringConnection"}, "VpcPeeringConnectionId": {pcxID}}); rec.Code != 200 {
		t.Fatalf("expected DeleteVpcPeeringConnection 200, got %d", rec.Code)
	}

	// EBS volume & snapshot delete + CreateTags persistence
	instID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"RunInstances"}, "SubnetId": {subID}}).Body.String(), "instanceId")
	_ = callEC2(t, svc, caller, url.Values{"Action": {"CreateTags"}, "ResourceId.1": {instID}, "Tag.1.Key": {"Name"}, "Tag.1.Value": {"web-1"}})
	var inst Instance
	if ok, _ := store.Get(context.Background(), caller.SessionID, "instance", instID, &inst); !ok || inst.Tags["Name"] != "web-1" {
		t.Fatalf("expected Name tag persisted on instance, got %+v", inst.Tags)
	}
	volID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateVolume"}, "AvailabilityZone": {"us-east-1a"}, "Size": {"10"}}).Body.String(), "volumeId")
	snapID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateSnapshot"}, "VolumeId": {volID}}).Body.String(), "snapshotId")
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"DeleteSnapshot"}, "SnapshotId": {snapID}}); rec.Code != 200 {
		t.Fatalf("expected DeleteSnapshot 200, got %d", rec.Code)
	}
	_ = callEC2(t, svc, caller, url.Values{"Action": {"AttachVolume"}, "VolumeId": {volID}, "InstanceId": {instID}, "Device": {"/dev/xvdf"}})
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"DeleteVolume"}, "VolumeId": {volID}}); rec.Code < 400 {
		t.Fatalf("expected in-use DeleteVolume rejected, got %d", rec.Code)
	}
	_ = callEC2(t, svc, caller, url.Values{"Action": {"DetachVolume"}, "VolumeId": {volID}})
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"DeleteVolume"}, "VolumeId": {volID}}); rec.Code != 200 {
		t.Fatalf("expected available DeleteVolume 200, got %d", rec.Code)
	}
}

func TestEC2TerraformCompatAndFilters(t *testing.T) {
	svc, _, _, _, caller := newTestEC2(t, nil)

	vpc1 := extractXMLTag(callEC2(t, svc, caller, url.Values{
		"Action":                          {"CreateVpc"},
		"CidrBlock":                       {"10.50.0.0/16"},
		"TagSpecification.1.ResourceType": {"vpc"},
		"TagSpecification.1.Tag.1.Key":    {"Env"},
		"TagSpecification.1.Tag.1.Value":  {"prod"},
	}).Body.String(), "vpcId")
	vpc2 := extractXMLTag(callEC2(t, svc, caller, url.Values{
		"Action":    {"CreateVpc"},
		"CidrBlock": {"10.51.0.0/16"},
	}).Body.String(), "vpcId")

	// Filter by tag and direct VpcId.
	byTag := callEC2(t, svc, caller, url.Values{"Action": {"DescribeVpcs"}, "Filter.1.Name": {"tag:Env"}, "Filter.1.Value.1": {"prod"}}).Body.String()
	if !strings.Contains(byTag, vpc1) || strings.Contains(byTag, vpc2) || !strings.Contains(byTag, "<ownerId>111111111111</ownerId>") {
		t.Fatalf("unexpected DescribeVpcs tag filter output: %s", byTag)
	}
	byID := callEC2(t, svc, caller, url.Values{"Action": {"DescribeVpcs"}, "VpcId.1": {vpc2}}).Body.String()
	if !strings.Contains(byID, vpc2) || strings.Contains(byID, vpc1) {
		t.Fatalf("unexpected DescribeVpcs VpcId filter output: %s", byID)
	}

	// Describe/ModifyVpcAttribute & DescribeAccountAttributes.
	mod := callEC2(t, svc, caller, url.Values{"Action": {"ModifyVpcAttribute"}, "VpcId": {vpc1}, "EnableDnsHostnames.Value": {"false"}})
	if mod.Code != 200 {
		t.Fatalf("ModifyVpcAttribute failed: %d %s", mod.Code, mod.Body.String())
	}
	attr := callEC2(t, svc, caller, url.Values{"Action": {"DescribeVpcAttribute"}, "VpcId": {vpc1}, "Attribute": {"enableDnsHostnames"}}).Body.String()
	if !strings.Contains(attr, "<value>false</value>") {
		t.Fatalf("expected enableDnsHostnames=false, got %s", attr)
	}
	accAttr := callEC2(t, svc, caller, url.Values{"Action": {"DescribeAccountAttributes"}}).Body.String()
	if !strings.Contains(accAttr, "<attributeValue>VPC</attributeValue>") {
		t.Fatalf("expected VPC supported-platform, got %s", accAttr)
	}

	// DescribeSecurityGroups filter by group-name (prevents flaky default SG match!).
	sg1 := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateSecurityGroup"}, "VpcId": {vpc1}, "GroupName": {"ecs-web-sg"}, "GroupDescription": {"web"}}).Body.String(), "groupId")
	_ = callEC2(t, svc, caller, url.Values{"Action": {"AuthorizeSecurityGroupIngress"}, "GroupId": {sg1}, "IpProtocol": {"tcp"}, "FromPort": {"80"}, "ToPort": {"80"}, "CidrIp": {"0.0.0.0/0"}})
	dsg := callEC2(t, svc, caller, url.Values{"Action": {"DescribeSecurityGroups"}, "Filter.1.Name": {"group-name"}, "Filter.1.Value.1": {"ecs-web-sg"}}).Body.String()
	if !strings.Contains(dsg, sg1) || strings.Contains(dsg, "<groupName>default</groupName>") {
		t.Fatalf("expected only ecs-web-sg in filtered DescribeSecurityGroups, got %s", dsg)
	}
	rules := callEC2(t, svc, caller, url.Values{"Action": {"DescribeSecurityGroupRules"}, "Filter.1.Name": {"group-id"}, "Filter.1.Value.1": {sg1}}).Body.String()
	if !strings.Contains(rules, "<securityGroupRuleId>sgr-") || !strings.Contains(rules, "<cidrIpv4>0.0.0.0/0</cidrIpv4>") || !strings.Contains(rules, "<groupOwnerId>111111111111</groupOwnerId>") {
		t.Fatalf("unexpected DescribeSecurityGroupRules output: %s", rules)
	}
	rulesByOwner := callEC2(t, svc, caller, url.Values{"Action": {"DescribeSecurityGroupRules"}, "Filter.1.Name": {"group-owner-id"}, "Filter.1.Value.1": {"999999999999"}}).Body.String()
	if strings.Contains(rulesByOwner, "<securityGroupRuleId>") {
		t.Fatalf("expected group-owner-id filter to exclude rules, got %s", rulesByOwner)
	}
	byCidrBlock := callEC2(t, svc, caller, url.Values{"Action": {"DescribeVpcs"}, "Filter.1.Name": {"cidr-block"}, "Filter.1.Value.1": {"10.50.0.0/16"}, "Filter.2.Name": {"is-default"}, "Filter.2.Value.1": {"false"}}).Body.String()
	if !strings.Contains(byCidrBlock, vpc1) || strings.Contains(byCidrBlock, vpc2) {
		t.Fatalf("unexpected DescribeVpcs cidr-block/is-default filter output: %s", byCidrBlock)
	}
	sub := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateSubnet"}, "VpcId": {vpc1}, "CidrBlock": {"10.50.1.0/24"}}).Body.String(), "subnetId")
	subByCidr := callEC2(t, svc, caller, url.Values{"Action": {"DescribeSubnets"}, "Filter.1.Name": {"cidr-block"}, "Filter.1.Value.1": {"10.50.1.0/24"}}).Body.String()
	if !strings.Contains(subByCidr, sub) {
		t.Fatalf("expected DescribeSubnets cidr-block filter to return %s, got %s", sub, subByCidr)
	}
	nacl := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateNetworkAcl"}, "VpcId": {vpc1}}).Body.String(), "networkAclId")
	_ = callEC2(t, svc, caller, url.Values{"Action": {"ReplaceNetworkAclAssociation"}, "NetworkAclId": {nacl}, "SubnetId": {sub}})
	naclBySub := callEC2(t, svc, caller, url.Values{"Action": {"DescribeNetworkAcls"}, "Filter.1.Name": {"association.subnet-id"}, "Filter.1.Value.1": {sub}}).Body.String()
	if !strings.Contains(naclBySub, nacl) {
		t.Fatalf("expected DescribeNetworkAcls association.subnet-id filter to return %s, got %s", nacl, naclBySub)
	}
}

func TestM7CoreParityOps(t *testing.T) {
	svc, store, _, _, caller := newTestEC2(t, nil)

	// AZs
	azResp := callEC2(t, svc, caller, url.Values{"Action": {"DescribeAvailabilityZones"}}).Body.String()
	if !strings.Contains(azResp, "us-east-1a") || !strings.Contains(azResp, "us-east-1c") {
		t.Fatalf("unexpected AZs: %s", azResp)
	}

	// KeyPairs: RSA + duplicate rejected + Ed25519 + private key NOT stored + Delete
	kpRec := callEC2(t, svc, caller, url.Values{"Action": {"CreateKeyPair"}, "KeyName": {"m7-key"}, "KeyType": {"rsa"}})
	if kpRec.Code != 200 || !strings.Contains(kpRec.Body.String(), "RSA PRIVATE KEY") {
		t.Fatalf("CreateKeyPair failed: %d %s", kpRec.Code, kpRec.Body.String())
	}
	dup := callEC2(t, svc, caller, url.Values{"Action": {"CreateKeyPair"}, "KeyName": {"m7-key"}})
	if dup.Code != 400 || !strings.Contains(dup.Body.String(), "InvalidKeyPair.Duplicate") {
		t.Fatalf("expected duplicate keypair 400, got %d %s", dup.Code, dup.Body.String())
	}
	kps, _ := ListTypedByAccount[KeyPair](context.Background(), store, caller.SessionID, caller.AccountID, "keypair")
	if len(kps) != 1 {
		t.Fatalf("expected 1 stored keypair, got %d", len(kps))
	}
	kpED := callEC2(t, svc, caller, url.Values{"Action": {"CreateKeyPair"}, "KeyName": {"m7-ed"}, "KeyType": {"ed25519"}})
	if kpED.Code != 200 || !strings.Contains(kpED.Body.String(), "PRIVATE KEY") {
		t.Fatalf("CreateKeyPair ed25519 failed: %d %s", kpED.Code, kpED.Body.String())
	}
	kpID := extractXMLTag(kpRec.Body.String(), "keyPairId")
	_ = callEC2(t, svc, caller, url.Values{"Action": {"DeleteKeyPair"}, "KeyName": {"m7-ed"}})
	dkp := callEC2(t, svc, caller, url.Values{"Action": {"DescribeKeyPairs"}}).Body.String()
	if !strings.Contains(dkp, "m7-key") || strings.Contains(dkp, "m7-ed") {
		t.Fatalf("unexpected DescribeKeyPairs: %s", dkp)
	}

	// VPC + Subnet + SG + FlowLog + Instance + Reboot + ModifyInstanceAttribute + IAM profile
	vpcID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.77.0.0/16"}}).Body.String(), "vpcId")
	subID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateSubnet"}, "VpcId": {vpcID}, "CidrBlock": {"10.77.1.0/24"}}).Body.String(), "subnetId")
	sg2 := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateSecurityGroup"}, "VpcId": {vpcID}, "GroupName": {"sg2"}, "GroupDescription": {"sg2"}}).Body.String(), "groupId")
	igwID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateInternetGateway"}}).Body.String(), "internetGatewayId")
	flRec := callEC2(t, svc, caller, url.Values{"Action": {"CreateFlowLogs"}, "ResourceType": {"VPC"}, "ResourceId.1": {vpcID}, "TrafficType": {"ALL"}, "LogGroupName": {"/vpc/flow"}})
	flID := extractXMLTag(flRec.Body.String(), "item")
	if flRec.Code != 200 || !strings.HasPrefix(flID, "fl-") {
		t.Fatalf("CreateFlowLogs failed: %d %s", flRec.Code, flRec.Body.String())
	}
	if !strings.Contains(callEC2(t, svc, caller, url.Values{"Action": {"DescribeFlowLogs"}}).Body.String(), flID) {
		t.Fatalf("expected flow log in DescribeFlowLogs")
	}

	instID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"RunInstances"}, "SubnetId": {subID}, "KeyName": {"m7-key"}, "InstanceType": {"t3.micro"}}).Body.String(), "instanceId")
	if instID == "" {
		t.Fatalf("RunInstances with keypair failed")
	}
	if r := callEC2(t, svc, caller, url.Values{"Action": {"RebootInstances"}, "InstanceId.1": {instID}}); r.Code != 200 {
		t.Fatalf("RebootInstances running failed: %d %s", r.Code, r.Body.String())
	}
	// Modifying instance type while running must fail.
	if r := callEC2(t, svc, caller, url.Values{"Action": {"ModifyInstanceAttribute"}, "InstanceId": {instID}, "InstanceType.Value": {"t3.small"}}); r.Code != 400 {
		t.Fatalf("expected 400 modifying running instance type, got %d", r.Code)
	}
	// Changing SG while running works.
	if r := callEC2(t, svc, caller, url.Values{"Action": {"ModifyInstanceAttribute"}, "InstanceId": {instID}, "GroupId.1": {sg2}}); r.Code != 200 {
		t.Fatalf("ModifyInstanceAttribute SG failed: %d %s", r.Code, r.Body.String())
	}
	// IAM instance profile assoc/disassoc.
	assoc := callEC2(t, svc, caller, url.Values{"Action": {"AssociateIamInstanceProfile"}, "InstanceId": {instID}, "IamInstanceProfile.Name": {"AppProfile"}})
	if assoc.Code != 200 || !strings.Contains(assoc.Body.String(), "iip-assoc-") {
		t.Fatalf("AssociateIamInstanceProfile failed: %d %s", assoc.Code, assoc.Body.String())
	}
	assocID := extractXMLTag(assoc.Body.String(), "associationId")
	if r := callEC2(t, svc, caller, url.Values{"Action": {"DisassociateIamInstanceProfile"}, "AssociationId": {assocID}}); r.Code != 200 {
		t.Fatalf("DisassociateIamInstanceProfile failed: %d %s", r.Code, r.Body.String())
	}
	// Stop -> Modify instance type succeeds.
	_ = callEC2(t, svc, caller, url.Values{"Action": {"StopInstances"}, "InstanceId.1": {instID}})
	if r := callEC2(t, svc, caller, url.Values{"Action": {"ModifyInstanceAttribute"}, "InstanceId": {instID}, "InstanceType.Value": {"t3.small"}}); r.Code != 200 {
		t.Fatalf("ModifyInstanceAttribute stopped type failed: %d %s", r.Code, r.Body.String())
	}

	// Images: built-in + CreateImage + DeregisterImage.
	imgID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateImage"}, "InstanceId": {instID}, "Name": {"m7-custom-ami"}}).Body.String(), "imageId")
	imgs := callEC2(t, svc, caller, url.Values{"Action": {"DescribeImages"}}).Body.String()
	if !strings.Contains(imgs, "ami-arena-al2023") || !strings.Contains(imgs, imgID) {
		t.Fatalf("unexpected DescribeImages: %s", imgs)
	}
	_ = callEC2(t, svc, caller, url.Values{"Action": {"DeregisterImage"}, "ImageId": {imgID}})

	// Elastic IP lifecycle + in-use ReleaseAddress guard.
	allocID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"AllocateAddress"}}).Body.String(), "allocationId")
	eipAssoc := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"AssociateAddress"}, "AllocationId": {allocID}, "InstanceId": {instID}}).Body.String(), "associationId")
	if r := callEC2(t, svc, caller, url.Values{"Action": {"ReleaseAddress"}, "AllocationId": {allocID}}); r.Code != 400 || !strings.Contains(r.Body.String(), "InUse") {
		t.Fatalf("expected 400 InUse releasing associated EIP, got %d %s", r.Code, r.Body.String())
	}
	if !strings.Contains(callEC2(t, svc, caller, url.Values{"Action": {"DescribeAddresses"}}).Body.String(), eipAssoc) {
		t.Fatalf("expected associationId in DescribeAddresses")
	}
	_ = callEC2(t, svc, caller, url.Values{"Action": {"DisassociateAddress"}, "AssociationId": {eipAssoc}})
	if r := callEC2(t, svc, caller, url.Values{"Action": {"ReleaseAddress"}, "AllocationId": {allocID}}); r.Code != 200 {
		t.Fatalf("ReleaseAddress after disassociate failed: %d %s", r.Code, r.Body.String())
	}

	// EBS ModifyVolume (grow OK, shrink 400) + CopySnapshot.
	volID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateVolume"}, "AvailabilityZone": {"us-east-1a"}, "Size": {"10"}, "VolumeType": {"gp3"}}).Body.String(), "volumeId")
	if r := callEC2(t, svc, caller, url.Values{"Action": {"ModifyVolume"}, "VolumeId": {volID}, "Size": {"5"}}); r.Code != 400 {
		t.Fatalf("expected 400 shrinking volume, got %d", r.Code)
	}
	if r := callEC2(t, svc, caller, url.Values{"Action": {"ModifyVolume"}, "VolumeId": {volID}, "Size": {"20"}, "Iops": {"4000"}}); r.Code != 200 || !strings.Contains(r.Body.String(), "<targetSize>20</targetSize>") {
		t.Fatalf("ModifyVolume grow failed: %d %s", r.Code, r.Body.String())
	}
	snapID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateSnapshot"}, "VolumeId": {volID}, "Description": {"src"}}).Body.String(), "snapshotId")
	snapCopy := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CopySnapshot"}, "SourceSnapshotId": {snapID}}).Body.String(), "snapshotId")
	if !strings.HasPrefix(snapCopy, "snap-") || snapCopy == snapID {
		t.Fatalf("CopySnapshot failed: %s", snapCopy)
	}

	// VPCE ModifyVpcEndpoint: invalid JSON 400 + Add/Remove RTB + ResetPolicy.
	rtbID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateRouteTable"}, "VpcId": {vpcID}}).Body.String(), "routeTableId")
	vpceID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateVpcEndpoint"}, "VpcId": {vpcID}, "ServiceName": {"com.amazonaws.us-east-1.s3"}, "VpcEndpointType": {"Gateway"}}).Body.String(), "vpcEndpointId")
	if r := callEC2(t, svc, caller, url.Values{"Action": {"ModifyVpcEndpoint"}, "VpcEndpointId": {vpceID}, "PolicyDocument": {"{bad"}}); r.Code != 400 {
		t.Fatalf("expected 400 invalid VPCE policy JSON, got %d", r.Code)
	}
	if r := callEC2(t, svc, caller, url.Values{"Action": {"ModifyVpcEndpoint"}, "VpcEndpointId": {vpceID}, "AddRouteTableId.1": {rtbID}, "PolicyDocument": {`{"Version":"2012-10-17","Statement":[]}`}}); r.Code != 200 {
		t.Fatalf("ModifyVpcEndpoint AddRouteTableId failed: %d %s", r.Code, r.Body.String())
	}
	if !strings.Contains(callEC2(t, svc, caller, url.Values{"Action": {"DescribeVpcEndpoints"}}).Body.String(), rtbID) {
		t.Fatalf("expected rtbID in DescribeVpcEndpoints")
	}
	_ = callEC2(t, svc, caller, url.Values{"Action": {"ModifyVpcEndpoint"}, "VpcEndpointId": {vpceID}, "RemoveRouteTableId.1": {rtbID}, "ResetPolicy": {"true"}})

	// Full tagging across igw, kp, fl, vpce + DescribeTags + DeleteTags.
	_ = callEC2(t, svc, caller, url.Values{"Action": {"CreateTags"}, "ResourceId.1": {igwID}, "ResourceId.2": {kpID}, "ResourceId.3": {flID}, "Tag.1.Key": {"Team"}, "Tag.1.Value": {"core"}})
	dt := callEC2(t, svc, caller, url.Values{"Action": {"DescribeTags"}, "Filter.1.Name": {"key"}, "Filter.1.Value.1": {"Team"}}).Body.String()
	if !strings.Contains(dt, igwID) || !strings.Contains(dt, kpID) || !strings.Contains(dt, flID) {
		t.Fatalf("expected igw/kp/fl tags in DescribeTags, got %s", dt)
	}
	_ = callEC2(t, svc, caller, url.Values{"Action": {"DeleteTags"}, "ResourceId.1": {igwID}, "Tag.1.Key": {"Team"}})
	dt2 := callEC2(t, svc, caller, url.Values{"Action": {"DescribeTags"}, "Filter.1.Name": {"resource-id"}, "Filter.1.Value.1": {igwID}}).Body.String()
	if strings.Contains(dt2, "Team") {
		t.Fatalf("expected Team tag deleted from igw, got %s", dt2)
	}
	_ = callEC2(t, svc, caller, url.Values{"Action": {"DeleteFlowLogs"}, "FlowLogId.1": {flID}})

	// Cross-region isolation guards & NAT-held EIP AssociateAddress guard.
	callEC2Region := func(region string, vals url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Arena-Session", caller.SessionID)
		rec := httptest.NewRecorder()
		parsed := &gateway.ParsedRequest{Service: "ec2", Operation: vals.Get("Action"), Action: "ec2:" + vals.Get("Action"), Region: region}
		if !svc.HandleAWS(rec, req, parsed, caller) {
			t.Fatalf("HandleAWS returned false for %s", vals.Get("Action"))
		}
		return rec
	}
	if r := callEC2Region("us-west-2", url.Values{"Action": {"ModifyInstanceAttribute"}, "InstanceId": {instID}, "DisableApiTermination.Value": {"true"}}); r.Code != 400 {
		t.Fatalf("expected 400 cross-region ModifyInstanceAttribute, got %d %s", r.Code, r.Body.String())
	}
	if r := callEC2Region("us-west-2", url.Values{"Action": {"ModifyVolume"}, "VolumeId": {volID}, "Size": {"30"}}); r.Code != 400 {
		t.Fatalf("expected 400 cross-region ModifyVolume, got %d %s", r.Code, r.Body.String())
	}
	if r := callEC2Region("us-west-2", url.Values{"Action": {"CopySnapshot"}, "SourceSnapshotId": {snapID}, "SourceRegion": {"us-west-2"}}); r.Code != 400 {
		t.Fatalf("expected 400 mismatched SourceRegion CopySnapshot, got %d %s", r.Code, r.Body.String())
	}
	natAlloc := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"AllocateAddress"}}).Body.String(), "allocationId")
	_ = callEC2(t, svc, caller, url.Values{"Action": {"CreateNatGateway"}, "SubnetId": {subID}, "AllocationId": {natAlloc}})
	if r := callEC2(t, svc, caller, url.Values{"Action": {"AssociateAddress"}, "AllocationId": {natAlloc}, "InstanceId": {instID}}); r.Code != 400 || !strings.Contains(r.Body.String(), "InUse") {
		t.Fatalf("expected 400 InUse associating NAT-held EIP, got %d %s", r.Code, r.Body.String())
	}
	if r := callEC2Region("us-west-2", url.Values{"Action": {"ReleaseAddress"}, "AllocationId": {natAlloc}}); r.Code != 400 {
		t.Fatalf("expected 400 cross-region ReleaseAddress, got %d %s", r.Code, r.Body.String())
	}
	// Cross-region DeleteKeyPair by ID, DisableApiTermination, ModifyVolume invalid Iops, CreateFlowLogs validation, atomic ModifyVpcEndpoint.
	if r := callEC2Region("us-west-2", url.Values{"Action": {"DeleteKeyPair"}, "KeyPairId": {kpID}}); r.Code != 200 {
		t.Fatalf("unexpected DeleteKeyPair status: %d", r.Code)
	}
	if dkp2 := callEC2(t, svc, caller, url.Values{"Action": {"DescribeKeyPairs"}, "KeyPairId.1": {kpID}}).Body.String(); !strings.Contains(dkp2, kpID) {
		t.Fatalf("expected us-east-1 keypair %s preserved after us-west-2 DeleteKeyPair by ID", kpID)
	}
	if dkpRaw := callEC2(t, svc, caller, url.Values{"Action": {"DescribeKeyPairs"}}).Body.String(); strings.Contains(dkpRaw, "PRIVATE KEY") {
		t.Fatalf("DescribeKeyPairs must never expose private key material")
	}
	_ = callEC2(t, svc, caller, url.Values{"Action": {"ModifyInstanceAttribute"}, "InstanceId": {instID}, "DisableApiTermination.Value": {"true"}})
	if r := callEC2(t, svc, caller, url.Values{"Action": {"TerminateInstances"}, "InstanceId.1": {instID}}); r.Code != 400 || !strings.Contains(r.Body.String(), "OperationNotPermitted") {
		t.Fatalf("expected OperationNotPermitted terminating protected instance, got %d %s", r.Code, r.Body.String())
	}
	if r := callEC2(t, svc, caller, url.Values{"Action": {"ModifyVolume"}, "VolumeId": {volID}, "Iops": {"-5"}}); r.Code != 400 {
		t.Fatalf("expected 400 for negative Iops, got %d %s", r.Code, r.Body.String())
	}
	if r := callEC2(t, svc, caller, url.Values{"Action": {"CreateFlowLogs"}, "ResourceType": {"BOGUS"}, "ResourceId.1": {vpcID}}); r.Code != 400 {
		t.Fatalf("expected 400 for invalid FlowLog ResourceType, got %d %s", r.Code, r.Body.String())
	}
	if r := callEC2(t, svc, caller, url.Values{"Action": {"CreateFlowLogs"}, "ResourceType": {"VPC"}, "ResourceId.1": {vpcID}, "TrafficType": {"BOGUS"}}); r.Code != 400 {
		t.Fatalf("expected 400 for invalid FlowLog TrafficType, got %d %s", r.Code, r.Body.String())
	}
	// ModifyVpcEndpoint rejects Gateway + subnet and cross-VPC route table atomically.
	vpc2 := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.88.0.0/16"}}).Body.String(), "vpcId")
	rtb2 := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateRouteTable"}, "VpcId": {vpc2}}).Body.String(), "routeTableId")
	if r := callEC2(t, svc, caller, url.Values{"Action": {"ModifyVpcEndpoint"}, "VpcEndpointId": {vpceID}, "AddRouteTableId.1": {rtb2}, "PolicyDocument": {`{"Version":"2012-10-17","Statement":[{"Effect":"Deny","Action":"s3:*","Resource":"*"}]}`}}); r.Code != 400 {
		t.Fatalf("expected 400 for cross-VPC RTB in ModifyVpcEndpoint, got %d %s", r.Code, r.Body.String())
	}
	if r := callEC2(t, svc, caller, url.Values{"Action": {"ModifyVpcEndpoint"}, "VpcEndpointId": {vpceID}, "AddSubnetId.1": {subID}}); r.Code != 400 {
		t.Fatalf("expected 400 for AddSubnetId on Gateway VPCE, got %d %s", r.Code, r.Body.String())
	}
	// Ensure rejected ModifyVpcEndpoint did not persist the policy document.
	if desc := callEC2(t, svc, caller, url.Values{"Action": {"DescribeVpcEndpoints"}}).Body.String(); strings.Contains(desc, "Deny") {
		t.Fatalf("rejected ModifyVpcEndpoint must not mutate policy: %s", desc)
	}
}
