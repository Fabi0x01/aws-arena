package ec2cp

import (
	"context"
	"encoding/base64"
	"encoding/xml"
	"net/url"
	"strings"
	"testing"
)

func TestEC2TerminationProtectionAndConsoleOutput(t *testing.T) {
	svc, _, _, _, caller := newTestEC2(t, nil)
	svc.SetConsoleOutputHook(func(_ context.Context, _ string, inst Instance) (string, error) {
		return "boot ok: " + inst.ID + "\nready\n", nil
	})

	vpcRec := callEC2(t, svc, caller, url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.11.0.0/16"}})
	vpcID := xmlExtract(vpcRec.Body.String(), "vpcId")
	subRec := callEC2(t, svc, caller, url.Values{"Action": {"CreateSubnet"}, "VpcId": {vpcID}, "CidrBlock": {"10.11.1.0/24"}})
	subID := xmlExtract(subRec.Body.String(), "subnetId")
	runRec := callEC2(t, svc, caller, url.Values{
		"Action":       {"RunInstances"},
		"ImageId":      {"ami-arena-al2023"},
		"InstanceType": {"t3.micro"},
		"SubnetId":     {subID},
		"MinCount":     {"1"},
		"MaxCount":     {"1"},
	})
	instID := xmlExtract(runRec.Body.String(), "instanceId")

	if r := callEC2(t, svc, caller, url.Values{"Action": {"ModifyInstanceAttribute"}, "InstanceId": {instID}, "DisableApiTermination.Value": {"true"}}); r.Code != 200 {
		t.Fatalf("ModifyInstanceAttribute enable failed: %d %s", r.Code, r.Body.String())
	}
	daRec := callEC2(t, svc, caller, url.Values{"Action": {"DescribeInstanceAttribute"}, "InstanceId": {instID}, "Attribute": {"disableApiTermination"}})
	if daRec.Code != 200 || !strings.Contains(daRec.Body.String(), "<value>true</value>") {
		t.Fatalf("DescribeInstanceAttribute expected true, got %d %s", daRec.Code, daRec.Body.String())
	}
	if r := callEC2(t, svc, caller, url.Values{"Action": {"TerminateInstances"}, "InstanceId.1": {instID}}); r.Code != 400 || !strings.Contains(r.Body.String(), "OperationNotPermitted") {
		t.Fatalf("expected OperationNotPermitted when protected, got %d %s", r.Code, r.Body.String())
	}
	coRec := callEC2(t, svc, caller, url.Values{"Action": {"GetConsoleOutput"}, "InstanceId": {instID}})
	if coRec.Code != 200 {
		t.Fatalf("GetConsoleOutput failed: %d %s", coRec.Code, coRec.Body.String())
	}
	var parsed struct {
		Output string `xml:"output"`
	}
	if err := xml.Unmarshal(coRec.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("unmarshal console output: %v", err)
	}
	raw, err := base64.StdEncoding.DecodeString(parsed.Output)
	if err != nil || !strings.Contains(string(raw), "boot ok: "+instID) {
		t.Fatalf("unexpected decoded console output: %q err=%v", string(raw), err)
	}
	if r := callEC2(t, svc, caller, url.Values{"Action": {"ModifyInstanceAttribute"}, "InstanceId": {instID}, "DisableApiTermination.Value": {"false"}}); r.Code != 200 {
		t.Fatalf("ModifyInstanceAttribute disable failed: %d %s", r.Code, r.Body.String())
	}
	if r := callEC2(t, svc, caller, url.Values{"Action": {"TerminateInstances"}, "InstanceId.1": {instID}}); r.Code != 200 {
		t.Fatalf("TerminateInstances after disabling protection failed: %d %s", r.Code, r.Body.String())
	}
}
