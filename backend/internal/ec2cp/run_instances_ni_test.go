package ec2cp

import (
	"context"
	"net/url"
	"testing"
)

func TestRunInstancesNetworkInterfaceFields(t *testing.T) {
	svc, store, _, _, caller := newTestEC2(t, nil)

	vpcRec := callEC2(t, svc, caller, url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.77.0.0/16"}})
	vpcID := extractXMLTag(vpcRec.Body.String(), "vpcId")
	if vpcID == "" {
		t.Fatalf("CreateVpc failed: %s", vpcRec.Body.String())
	}
	subRec := callEC2(t, svc, caller, url.Values{"Action": {"CreateSubnet"}, "VpcId": {vpcID}, "CidrBlock": {"10.77.1.0/24"}})
	subID := extractXMLTag(subRec.Body.String(), "subnetId")
	if subID == "" {
		t.Fatalf("CreateSubnet failed: %s", subRec.Body.String())
	}
	sgRec := callEC2(t, svc, caller, url.Values{"Action": {"CreateSecurityGroup"}, "VpcId": {vpcID}, "GroupName": {"web"}, "GroupDescription": {"web"}})
	sgID := extractXMLTag(sgRec.Body.String(), "groupId")
	if sgID == "" {
		t.Fatalf("CreateSecurityGroup failed: %s", sgRec.Body.String())
	}

	// AWS CLI v2 packs SubnetId, Groups, and AssociatePublicIpAddress under NetworkInterface.1.*
	runRec := callEC2(t, svc, caller, url.Values{
		"Action":                                      {"RunInstances"},
		"ImageId":                                     {"ami-arena-al2023"},
		"InstanceType":                                {"t3.micro"},
		"NetworkInterface.1.DeviceIndex":              {"0"},
		"NetworkInterface.1.SubnetId":                 {subID},
		"NetworkInterface.1.SecurityGroupId.1":        {sgID},
		"NetworkInterface.1.AssociatePublicIpAddress": {"true"},
	})
	if runRec.Code != 200 {
		t.Fatalf("RunInstances failed (%d): %s", runRec.Code, runRec.Body.String())
	}
	instID := extractXMLTag(runRec.Body.String(), "instanceId")
	if instID == "" {
		t.Fatalf("missing instanceId in response: %s", runRec.Body.String())
	}

	var inst Instance
	ok, err := store.Get(context.Background(), caller.SessionID, "instance", instID, &inst)
	if err != nil || !ok {
		t.Fatalf("instance not stored: ok=%v err=%v", ok, err)
	}
	if inst.SubnetID != subID {
		t.Fatalf("expected SubnetID %q, got %q", subID, inst.SubnetID)
	}
	if len(inst.SecurityGroupIDs) != 1 || inst.SecurityGroupIDs[0] != sgID {
		t.Fatalf("expected SecurityGroupIDs [%q], got %v", sgID, inst.SecurityGroupIDs)
	}
	if inst.PublicIP == "" {
		t.Fatalf("expected non-empty PublicIP when NetworkInterface.1.AssociatePublicIpAddress=true")
	}
}
