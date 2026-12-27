package ec2cp

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
)

func TestM18RunInstancesFullLifecycleAndHooks(t *testing.T) {
	svc, store, _, _, caller := newTestEC2(t, nil)
	ctx := context.Background()

	var rebooted []string
	var createdImgs []string
	var removedImgs []string
	var ensuredVols []string
	var removedVols []string
	var snapCreated []string
	var snapRestored []string
	var snapRemoved []string

	svc.SetRebootHook(func(_ context.Context, _ string, inst Instance) error {
		rebooted = append(rebooted, inst.ID)
		return nil
	})
	svc.SetCreateImageHook(func(_ context.Context, sid string, inst Instance, amiID string) (string, error) {
		createdImgs = append(createdImgs, inst.ID+"->"+amiID)
		return "aws-arena/ami-" + sid + "-" + amiID + ":latest", nil
	})
	svc.SetRemoveImageHook(func(_ context.Context, dockerImage string) error {
		removedImgs = append(removedImgs, dockerImage)
		return nil
	})
	svc.SetVolumeEnsureHook(func(_ context.Context, _, volID string) error {
		ensuredVols = append(ensuredVols, volID)
		return nil
	})
	svc.SetVolumeRemoveHook(func(_ context.Context, _, volID string) error {
		removedVols = append(removedVols, volID)
		return nil
	})
	svc.SetSnapshotCreateHook(func(_ context.Context, _, volID, snapID string) error {
		snapCreated = append(snapCreated, volID+"->"+snapID)
		return nil
	})
	svc.SetSnapshotRestoreHook(func(_ context.Context, _, snapID, volID string) error {
		snapRestored = append(snapRestored, snapID+"->"+volID)
		return nil
	})
	svc.SetSnapshotRemoveHook(func(_ context.Context, _, snapID string) error {
		snapRemoved = append(snapRemoved, snapID)
		return nil
	})

	vpcID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.88.0.0/16"}}).Body.String(), "vpcId")
	subA := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateSubnet"}, "VpcId": {vpcID}, "CidrBlock": {"10.88.1.0/24"}, "AvailabilityZone": {"us-east-1a"}}).Body.String(), "subnetId")
	sg1 := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateSecurityGroup"}, "VpcId": {vpcID}, "GroupName": {"lt-sg"}, "GroupDescription": {"lt"}}).Body.String(), "groupId")

	// Launch template with v1 defaults.
	ltID := extractXMLTag(callEC2(t, svc, caller, url.Values{
		"Action":                                     {"CreateLaunchTemplate"},
		"LaunchTemplateName":                         {"m18-lt"},
		"LaunchTemplateData.ImageId":                 {"ami-arena-ubuntu2404"},
		"LaunchTemplateData.InstanceType":            {"t3.small"},
		"LaunchTemplateData.SecurityGroupId.1":       {sg1},
		"LaunchTemplateData.IamInstanceProfile.Name": {"lt-profile"},
	}).Body.String(), "launchTemplateId")

	// MinCount > MaxCount rejected.
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"RunInstances"}, "SubnetId": {subA}, "MinCount": {"3"}, "MaxCount": {"2"}}); rec.Code != 400 {
		t.Fatalf("expected 400 for MinCount > MaxCount, got %d", rec.Code)
	}
	// MaxCount > 50 rejected.
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"RunInstances"}, "SubnetId": {subA}, "MaxCount": {"51"}}); rec.Code != 400 {
		t.Fatalf("expected 400 for MaxCount > 50, got %d", rec.Code)
	}

	// Create source volume + snapshot for BDM restore test.
	srcVol := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateVolume"}, "AvailabilityZone": {"us-east-1a"}, "Size": {"12"}}).Body.String(), "volumeId")
	snapID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateSnapshot"}, "VolumeId": {srcVol}}).Body.String(), "snapshotId")
	if len(snapCreated) != 1 || snapCreated[0] != srcVol+"->"+snapID {
		t.Fatalf("expected snapshotCreateHook called for %s->%s, got %v", srcVol, snapID, snapCreated)
	}

	// RunInstances with omitted SubnetId (default VPC fallback), LaunchTemplate, override InstanceType, MinCount/MaxCount=2, BDM from snapshot, IamInstanceProfile.Name.
	runRec := callEC2(t, svc, caller, url.Values{
		"Action":                                       {"RunInstances"},
		"LaunchTemplate.LaunchTemplateId":              {ltID},
		"LaunchTemplate.Version":                       {"$Default"},
		"InstanceType":                                 {"t3.nano"},
		"IamInstanceProfile.Name":                      {"override-profile"},
		"MinCount":                                     {"1"},
		"MaxCount":                                     {"2"},
		"BlockDeviceMapping.1.DeviceName":              {"/dev/xvdf"},
		"BlockDeviceMapping.1.Ebs.SnapshotId":          {snapID},
		"BlockDeviceMapping.1.Ebs.DeleteOnTermination": {"true"},
		"BlockDeviceMapping.2.DeviceName":              {"/dev/xvdg"},
		"BlockDeviceMapping.2.Ebs.VolumeSize":          {"20"},
		"BlockDeviceMapping.2.Ebs.DeleteOnTermination": {"false"},
	})
	if runRec.Code != 200 {
		t.Fatalf("RunInstances failed: %d %s", runRec.Code, runRec.Body.String())
	}
	instIDs := extractAllXMLTags(runRec.Body.String(), "instanceId")
	if len(instIDs) != 2 {
		t.Fatalf("expected 2 launched instances, got %v (%s)", instIDs, runRec.Body.String())
	}
	var inst0 Instance
	if ok, _ := store.Get(ctx, caller.SessionID, "instance", instIDs[0], &inst0); !ok {
		t.Fatalf("instance %s not found", instIDs[0])
	}
	if inst0.SubnetID != subA {
		t.Fatalf("expected default subnet %s, got %s", subA, inst0.SubnetID)
	}
	if inst0.ImageID != "ami-arena-ubuntu2404" || inst0.InstanceType != "t3.nano" {
		t.Fatalf("expected LT image + explicit type override, got image=%s type=%s", inst0.ImageID, inst0.InstanceType)
	}
	if inst0.IamInstanceProfileARN != "arn:aws:iam::111111111111:instance-profile/override-profile" {
		t.Fatalf("unexpected profile ARN: %s", inst0.IamInstanceProfileARN)
	}
	if len(snapRestored) != 2 {
		t.Fatalf("expected 2 snapshot restores for 2 instances, got %v", snapRestored)
	}

	// RebootInstances invokes hook.
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"RebootInstances"}, "InstanceId.1": {instIDs[0]}}); rec.Code != 200 {
		t.Fatalf("RebootInstances failed: %d %s", rec.Code, rec.Body.String())
	}
	if len(rebooted) != 1 || rebooted[0] != instIDs[0] {
		t.Fatalf("expected reboot hook for %s, got %v", instIDs[0], rebooted)
	}

	// CreateImage commits via hook and stores DockerImage; DescribeImages OwnedBy=self shows it; DeregisterImage removes it.
	imgID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateImage"}, "InstanceId": {instIDs[0]}, "Name": {"custom-m18"}}).Body.String(), "imageId")
	if len(createdImgs) != 1 {
		t.Fatalf("expected createImageHook called, got %v", createdImgs)
	}
	var img Image
	if ok, _ := store.Get(ctx, caller.SessionID, "image", imgID, &img); !ok || img.DockerImage == "" || img.SourceInstanceID != instIDs[0] {
		t.Fatalf("unexpected stored custom image: ok=%v img=%+v", ok, img)
	}
	dImgs := callEC2(t, svc, caller, url.Values{"Action": {"DescribeImages"}, "Owner.1": {"self"}}).Body.String()
	if !strings.Contains(dImgs, imgID) || strings.Contains(dImgs, "ami-arena-al2023") {
		t.Fatalf("expected only self custom image in DescribeImages, got %s", dImgs)
	}
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"DeregisterImage"}, "ImageId": {imgID}}); rec.Code != 200 {
		t.Fatalf("DeregisterImage failed: %d %s", rec.Code, rec.Body.String())
	}
	if len(removedImgs) != 1 || removedImgs[0] != img.DockerImage {
		t.Fatalf("expected removeImageHook called with %s, got %v", img.DockerImage, removedImgs)
	}

	// AttachVolume AZ mismatch and already-attached checks.
	volB := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateVolume"}, "AvailabilityZone": {"us-east-1b"}, "Size": {"5"}}).Body.String(), "volumeId")
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"AttachVolume"}, "VolumeId": {volB}, "InstanceId": {instIDs[0]}, "Device": {"/dev/xvdh"}}); rec.Code != 400 || !strings.Contains(rec.Body.String(), "ZoneMismatch") {
		t.Fatalf("expected ZoneMismatch, got %d %s", rec.Code, rec.Body.String())
	}
	volA := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateVolume"}, "AvailabilityZone": {"us-east-1a"}, "Size": {"5"}}).Body.String(), "volumeId")
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"AttachVolume"}, "VolumeId": {volA}, "InstanceId": {instIDs[0]}, "Device": {"/dev/xvdh"}}); rec.Code != 200 {
		t.Fatalf("AttachVolume failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"AttachVolume"}, "VolumeId": {volA}, "InstanceId": {instIDs[1]}, "Device": {"/dev/xvdh"}}); rec.Code != 400 || !strings.Contains(rec.Body.String(), "VolumeInUse") {
		t.Fatalf("expected VolumeInUse on double attach, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"DeleteVolume"}, "VolumeId": {volA}}); rec.Code != 400 || !strings.Contains(rec.Body.String(), "VolumeInUse") {
		t.Fatalf("expected VolumeInUse on delete, got %d %s", rec.Code, rec.Body.String())
	}

	// TerminateInstances deletes DeleteOnTermination=true volume and detaches DeleteOnTermination=false volume.
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"TerminateInstances"}, "InstanceId.1": {instIDs[0]}}); rec.Code != 200 {
		t.Fatalf("TerminateInstances failed: %d %s", rec.Code, rec.Body.String())
	}
	if len(removedVols) != 1 {
		t.Fatalf("expected 1 DeleteOnTermination volume removed, got %v", removedVols)
	}
	allVols, _ := ListTypedByAccount[Volume](ctx, store, caller.SessionID, caller.AccountID, "volume")
	detachedKeep := false
	for _, v := range allVols {
		if v.Device == "" && v.SizeGB == 20 && v.State == "available" && v.InstanceID == "" {
			detachedKeep = true
		}
	}
	if !detachedKeep {
		t.Fatalf("expected 20GB non-DeleteOnTermination volume detached and available, got %+v", allVols)
	}

	// DeleteSnapshot triggers hook.
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"DeleteSnapshot"}, "SnapshotId": {snapID}}); rec.Code != 200 {
		t.Fatalf("DeleteSnapshot failed: %d %s", rec.Code, rec.Body.String())
	}
	if len(snapRemoved) != 1 || snapRemoved[0] != snapID {
		t.Fatalf("expected snapshotRemoveHook called for %s, got %v", snapID, snapRemoved)
	}

	// CreateImage on terminated instance rejected.
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"CreateImage"}, "InstanceId": {instIDs[0]}, "Name": {"bad-ami"}}); rec.Code != 400 || !strings.Contains(rec.Body.String(), "IncorrectInstanceState") {
		t.Fatalf("expected IncorrectInstanceState on CreateImage of terminated instance, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestM18AMIValidationTerminatedStopAndRollbackEmits(t *testing.T) {
	svc, store, _, _, caller := newTestEC2(t, nil)
	events := svc.Events()
	ctx := context.Background()

	vpcID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.89.0.0/16"}}).Body.String(), "vpcId")
	subA := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateSubnet"}, "VpcId": {vpcID}, "CidrBlock": {"10.89.1.0/24"}, "AvailabilityZone": {"us-east-1a"}}).Body.String(), "subnetId")

	// Drain setup events.
drainSetup:
	for {
		select {
		case <-events:
		default:
			break drainSetup
		}
	}

	// Unknown custom AMI rejected.
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"RunInstances"}, "SubnetId": {subA}, "ImageId": {"ami-does-not-exist"}}); rec.Code != 400 || !strings.Contains(rec.Body.String(), "InvalidAMIID.NotFound") {
		t.Fatalf("expected InvalidAMIID.NotFound for unknown AMI, got %d %s", rec.Code, rec.Body.String())
	}
	// Cross-account AMI rejected.
	_ = store.Put(ctx, caller.SessionID, "222222222222", "us-east-1", "image", "ami-otheracct", Image{
		ID: "ami-otheracct", AccountID: "222222222222", Region: "us-east-1", State: "available",
	})
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"RunInstances"}, "SubnetId": {subA}, "ImageId": {"ami-otheracct"}}); rec.Code != 400 || !strings.Contains(rec.Body.String(), "InvalidAMIID.NotFound") {
		t.Fatalf("expected InvalidAMIID.NotFound for cross-account AMI, got %d %s", rec.Code, rec.Body.String())
	}
	// Deregistered same-account AMI rejected.
	_ = store.Put(ctx, caller.SessionID, caller.AccountID, "us-east-1", "image", "ami-dereg", Image{
		ID: "ami-dereg", AccountID: caller.AccountID, Region: "us-east-1", State: "deregistered",
	})
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"RunInstances"}, "SubnetId": {subA}, "ImageId": {"ami-dereg"}}); rec.Code != 400 || !strings.Contains(rec.Body.String(), "InvalidAMIID.NotFound") {
		t.Fatalf("expected InvalidAMIID.NotFound for deregistered AMI, got %d %s", rec.Code, rec.Body.String())
	}

	// Launch valid instance, terminate it, verify StopInstances rejects terminated.
	runRec := callEC2(t, svc, caller, url.Values{"Action": {"RunInstances"}, "SubnetId": {subA}})
	if runRec.Code != 200 {
		t.Fatalf("RunInstances failed: %d %s", runRec.Code, runRec.Body.String())
	}
	instID := extractXMLTag(runRec.Body.String(), "instanceId")
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"TerminateInstances"}, "InstanceId.1": {instID}}); rec.Code != 200 {
		t.Fatalf("TerminateInstances failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := callEC2(t, svc, caller, url.Values{"Action": {"StopInstances"}, "InstanceId.1": {instID}}); rec.Code != 400 || !strings.Contains(rec.Body.String(), "IncorrectInstanceState") {
		t.Fatalf("expected IncorrectInstanceState stopping terminated instance, got %d %s", rec.Code, rec.Body.String())
	}

	// RunInstances rollback emits 0 events.
	srcVol := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateVolume"}, "AvailabilityZone": {"us-east-1a"}, "Size": {"4"}}).Body.String(), "volumeId")
	snapID := extractXMLTag(callEC2(t, svc, caller, url.Values{"Action": {"CreateSnapshot"}, "VolumeId": {srcVol}}).Body.String(), "snapshotId")
drainBeforeRollback:
	for {
		select {
		case <-events:
		default:
			break drainBeforeRollback
		}
	}
	svc.SetSnapshotRestoreHook(func(_ context.Context, _, _, _ string) error {
		return errors.New("restore boom")
	})
	rec := callEC2(t, svc, caller, url.Values{
		"Action":                              {"RunInstances"},
		"SubnetId":                            {subA},
		"MinCount":                            {"1"},
		"MaxCount":                            {"2"},
		"BlockDeviceMapping.1.DeviceName":     {"/dev/xvdf"},
		"BlockDeviceMapping.1.Ebs.SnapshotId": {snapID},
	})
	if rec.Code != 500 {
		t.Fatalf("expected 500 on snapshot restore failure, got %d %s", rec.Code, rec.Body.String())
	}
	select {
	case ev := <-events:
		t.Fatalf("expected 0 reconcile events on rolled-back RunInstances, got %+v", ev)
	default:
	}

	// Whitespace-only DeleteOnTermination defaults to true.
	bdms := parseBlockDeviceMappings(url.Values{
		"BlockDeviceMapping.1.DeviceName":              {"/dev/xvdg"},
		"BlockDeviceMapping.1.Ebs.VolumeSize":          {"10"},
		"BlockDeviceMapping.1.Ebs.DeleteOnTermination": {"   "},
	}, "BlockDeviceMapping")
	if len(bdms) != 1 || !bdms[0].DeleteOnTermination {
		t.Fatalf("expected whitespace-only DeleteOnTermination to default true, got %+v", bdms)
	}
}
