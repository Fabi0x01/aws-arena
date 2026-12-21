package autoscaling

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type fakeTGReg struct {
	registered   int
	deregistered int
	regIDs       []string
	failOnCall   int
}

func (f *fakeTGReg) ValidateTargetGroup(_ context.Context, _, _, _, tgARN string) error {
	if strings.Contains(tgARN, "missing") {
		return fmt.Errorf("target group not found: %s", tgARN)
	}
	return nil
}
func (f *fakeTGReg) RegisterASGInstance(_ context.Context, _, _, _, _, instanceID, _ string) error {
	f.registered++
	if f.failOnCall > 0 && f.registered == f.failOnCall {
		return fmt.Errorf("simulated TG registration failure")
	}
	f.regIDs = append(f.regIDs, instanceID)
	return nil
}
func (f *fakeTGReg) DeregisterASGInstance(_ context.Context, _, _, _, _, _, _ string) error {
	f.deregistered++
	return nil
}

func TestAutoScalingLifecycleAndGuards(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "asg.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	store := ec2cp.NewStore(st)
	tgr := &fakeTGReg{}
	reconciles := 0
	svc := NewService(store, tgr)
	svc.SetOnReconcile(func(string) { reconciles++ })

	sid := "s-asg"
	c1 := &sts.CallerIdentity{SessionID: sid, AccountID: "111111111111"}
	c2 := &sts.CallerIdentity{SessionID: sid, AccountID: "222222222222"}
	_ = store.Put(ctx, sid, c1.AccountID, "us-east-1", "subnet", "sub-1", ec2cp.Subnet{ID: "sub-1", VpcID: "vpc-1", AccountID: c1.AccountID, Region: "us-east-1", CidrBlock: "10.0.1.0/24", AvailabilityZone: "us-east-1a"})
	_ = store.Put(ctx, sid, c1.AccountID, "us-east-1", "subnet", "sub-v2", ec2cp.Subnet{ID: "sub-v2", VpcID: "vpc-2", AccountID: c1.AccountID, Region: "us-east-1", CidrBlock: "10.2.1.0/24", AvailabilityZone: "us-east-1a"})
	_ = store.Put(ctx, sid, c2.AccountID, "us-east-1", "subnet", "sub-b", ec2cp.Subnet{ID: "sub-b", VpcID: "vpc-b", AccountID: c2.AccountID, Region: "us-east-1", CidrBlock: "10.9.1.0/24", AvailabilityZone: "us-east-1a"})
	_ = store.Put(ctx, sid, c1.AccountID, "us-east-1", "launch_template", "lt-1", ec2cp.LaunchTemplate{
		ID: "lt-1", Name: "web-lt", AccountID: c1.AccountID, Region: "us-east-1", DefaultVersionNumber: 1, LatestVersionNumber: 2,
		Versions: []ec2cp.LaunchTemplateVersion{
			{VersionNumber: 1, ImageID: "ami-arena-al2023", InstanceType: "t3.nano", IamInstanceProfile: "arn:aws:iam::111111111111:instance-profile/web"},
			{VersionNumber: 2, ImageID: "ami-arena-ubuntu", InstanceType: "t3.small"},
		},
	})
	_ = store.Put(ctx, sid, c2.AccountID, "us-east-1", "launch_template", "lt-2", ec2cp.LaunchTemplate{
		ID: "lt-2", Name: "web-lt", AccountID: c2.AccountID, Region: "us-east-1", DefaultVersionNumber: 1, LatestVersionNumber: 1,
		Versions: []ec2cp.LaunchTemplateVersion{{VersionNumber: 1, ImageID: "ami-arena-al2023", InstanceType: "t3.micro"}},
	})

	callAs := func(c *sts.CallerIdentity, op string, vals url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		if !svc.HandleAWS(rec, req, &gateway.ParsedRequest{Service: "autoscaling", Operation: op, Region: "us-east-1"}, c) {
			t.Fatalf("HandleAWS false for %s", op)
		}
		return rec
	}
	call := func(op string, vals url.Values) *httptest.ResponseRecorder {
		return callAs(c1, op, vals)
	}

	// Reject MaxSize > 20, invalid TG ARN, and cross-VPC subnets.
	if r := call("CreateAutoScalingGroup", url.Values{"AutoScalingGroupName": {"big"}, "LaunchTemplate.LaunchTemplateId": {"lt-1"}, "VPCZoneIdentifier": {"sub-1"}, "MinSize": {"1"}, "MaxSize": {"50"}}); r.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for MaxSize>20, got %d", r.Code)
	}
	if r := call("CreateAutoScalingGroup", url.Values{"AutoScalingGroupName": {"badtg"}, "LaunchTemplate.LaunchTemplateId": {"lt-1"}, "VPCZoneIdentifier": {"sub-1"}, "MinSize": {"1"}, "MaxSize": {"2"}, "TargetGroupARNs.member.1": {"arn:aws:elasticloadbalancing:us-east-1:111111111111:targetgroup/missing/1"}}); r.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid TG ARN, got %d", r.Code)
	}
	if r := call("CreateAutoScalingGroup", url.Values{"AutoScalingGroupName": {"badsub"}, "LaunchTemplate.LaunchTemplateId": {"lt-1"}, "VPCZoneIdentifier": {"sub-1,sub-v2"}, "MinSize": {"1"}, "MaxSize": {"2"}}); r.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for cross-VPC subnets, got %d", r.Code)
	}

	// Create ASG pinned to $Default (version 1 -> t3.nano + IamInstanceProfile) + TargetGroup.
	r := call("CreateAutoScalingGroup", url.Values{
		"AutoScalingGroupName":            {"web-asg"},
		"LaunchTemplate.LaunchTemplateId": {"lt-1"},
		"LaunchTemplate.Version":          {"$Default"},
		"VPCZoneIdentifier":               {"sub-1"},
		"MinSize":                         {"1"},
		"MaxSize":                         {"4"},
		"DesiredCapacity":                 {"2"},
		"TargetGroupARNs.member.1":        {"arn:aws:elasticloadbalancing:us-east-1:111111111111:targetgroup/tg1/1"},
	})
	if r.Code != http.StatusOK {
		t.Fatalf("CreateAutoScalingGroup: %d %s", r.Code, r.Body.String())
	}
	if tgr.registered != 2 {
		t.Fatalf("expected 2 TG registrations, got %d", tgr.registered)
	}
	instsCheck, _ := ec2cp.ListTypedByAccount[ec2cp.Instance](ctx, store, sid, c1.AccountID, "instance")
	for _, i := range instsCheck {
		if i.InstanceType != "t3.nano" || i.IamInstanceProfileARN != "arn:aws:iam::111111111111:instance-profile/web" {
			t.Fatalf("expected $Default LT v1 (t3.nano + profile), got %+v", i)
		}
	}

	// Cross-account ASG with identical name must stay strictly isolated.
	if r2 := callAs(c2, "CreateAutoScalingGroup", url.Values{
		"AutoScalingGroupName":            {"web-asg"},
		"LaunchTemplate.LaunchTemplateId": {"lt-2"},
		"VPCZoneIdentifier":               {"sub-b"},
		"MinSize":                         {"1"},
		"MaxSize":                         {"2"},
		"DesiredCapacity":                 {"1"},
	}); r2.Code != http.StatusOK {
		t.Fatalf("account2 CreateAutoScalingGroup same name failed: %d %s", r2.Code, r2.Body.String())
	}
	d1 := callAs(c1, "DescribeAutoScalingGroups", nil)
	if !strings.Contains(d1.Body.String(), "sub-1") || strings.Contains(d1.Body.String(), "sub-b") {
		t.Fatalf("account1 ASG poisoned by account2: %s", d1.Body.String())
	}

	// Cross-account and cross-region ExecutePolicyByARN must be rejected.
	if err := svc.ExecutePolicyByARN(ctx, sid, c2.AccountID, "us-east-1", "arn:aws:autoscaling:us-east-1:"+c1.AccountID+":scalingPolicy:p1:autoScalingGroupName/web-asg:policyName/scale-out", "test"); err == nil {
		t.Fatal("expected cross-account ExecutePolicyByARN rejected")
	}
	if err := svc.ExecutePolicyByARN(ctx, sid, c1.AccountID, "us-west-2", "arn:aws:autoscaling:us-east-1:"+c1.AccountID+":scalingPolicy:p1:autoScalingGroupName/web-asg:policyName/scale-out", "test"); err == nil {
		t.Fatal("expected cross-region ExecutePolicyByARN rejected")
	}

	// Put + Execute scaling policy (+1 -> 3 instances).
	_ = call("PutScalingPolicy", url.Values{"AutoScalingGroupName": {"web-asg"}, "PolicyName": {"scale-out"}, "AdjustmentType": {"ChangeInCapacity"}, "ScalingAdjustment": {"1"}})
	if ex := call("ExecutePolicy", url.Values{"AutoScalingGroupName": {"web-asg"}, "PolicyName": {"scale-out"}}); ex.Code != http.StatusOK {
		t.Fatalf("ExecutePolicy: %d %s", ex.Code, ex.Body.String())
	}
	insts, _ := ec2cp.ListTypedByAccount[ec2cp.Instance](ctx, store, sid, c1.AccountID, "instance")
	running := 0
	for _, i := range insts {
		if i.State == "running" {
			running++
		}
	}
	if running != 3 {
		t.Fatalf("expected 3 running instances after scale-out, got %d", running)
	}

	// Atomic rollback on mid-scale-out TG failure.
	tgr.failOnCall = tgr.registered + 2
	if rb := call("CreateAutoScalingGroup", url.Values{
		"AutoScalingGroupName":            {"rollback-asg"},
		"LaunchTemplate.LaunchTemplateId": {"lt-1"},
		"VPCZoneIdentifier":               {"sub-1"},
		"MinSize":                         {"2"},
		"MaxSize":                         {"2"},
		"DesiredCapacity":                 {"2"},
		"TargetGroupARNs.member.1":        {"arn:aws:elasticloadbalancing:us-east-1:111111111111:targetgroup/tg1/1"},
	}); rb.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on simulated TG failure, got %d", rb.Code)
	}
	tgr.failOnCall = 0
	instsAfterRB, _ := ec2cp.ListTypedByAccount[ec2cp.Instance](ctx, store, sid, c1.AccountID, "instance")
	runningAfterRB := 0
	for _, i := range instsAfterRB {
		if i.State == "running" {
			runningAfterRB++
		}
	}
	if runningAfterRB != 3 {
		t.Fatalf("expected rollback to leave 3 running instances, got %d", runningAfterRB)
	}

	// Delete without ForceDelete must fail.
	if d := call("DeleteAutoScalingGroup", url.Values{"AutoScalingGroupName": {"web-asg"}}); d.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 ResourceInUse without ForceDelete, got %d", d.Code)
	}
	// Delete with ForceDelete terminates all 3 instances.
	if d := call("DeleteAutoScalingGroup", url.Values{"AutoScalingGroupName": {"web-asg"}, "ForceDelete": {"true"}}); d.Code != http.StatusOK {
		t.Fatalf("DeleteAutoScalingGroup ForceDelete: %d %s", d.Code, d.Body.String())
	}
	if tgr.deregistered < 3 || reconciles < 3 {
		t.Fatalf("expected >=3 deregistrations & >=3 reconciles, got dereg=%d rec=%d", tgr.deregistered, reconciles)
	}
}

func TestAutoScalingScheduledActionsSuspendAndProtection(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "asg_t61.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	store := ec2cp.NewStore(st)
	svc := NewService(store, &fakeTGReg{})
	sid := "s-asg-t61"
	c := &sts.CallerIdentity{SessionID: sid, AccountID: "111111111111"}
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "subnet", "sub-1", ec2cp.Subnet{
		ID: "sub-1", VpcID: "vpc-1", AccountID: c.AccountID, Region: "us-east-1", CidrBlock: "10.0.1.0/24", AvailabilityZone: "us-east-1a",
	})
	_ = store.Put(ctx, sid, c.AccountID, "us-east-1", "launch_template", "lt-1", ec2cp.LaunchTemplate{
		ID: "lt-1", Name: "web-lt", AccountID: c.AccountID, Region: "us-east-1", DefaultVersionNumber: 1, LatestVersionNumber: 1,
		Versions: []ec2cp.LaunchTemplateVersion{{VersionNumber: 1, ImageID: "ami-arena-al2023", InstanceType: "t3.micro"}},
	})

	call := func(op string, vals url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		if !svc.HandleAWS(rec, req, &gateway.ParsedRequest{Service: "autoscaling", Operation: op, Region: "us-east-1"}, c) {
			t.Fatalf("HandleAWS false for %s", op)
		}
		return rec
	}
	countRunning := func() []ec2cp.Instance {
		all, _ := ec2cp.ListTypedByAccount[ec2cp.Instance](ctx, store, sid, c.AccountID, "instance")
		var out []ec2cp.Instance
		for _, inst := range all {
			if inst.State == "running" {
				out = append(out, inst)
			}
		}
		return out
	}

	if r := call("CreateAutoScalingGroup", url.Values{
		"AutoScalingGroupName":            {"t61-asg"},
		"LaunchTemplate.LaunchTemplateId": {"lt-1"},
		"VPCZoneIdentifier":               {"sub-1"},
		"MinSize":                         {"0"},
		"MaxSize":                         {"5"},
		"DesiredCapacity":                 {"2"},
	}); r.Code != http.StatusOK {
		t.Fatalf("CreateAutoScalingGroup: %d %s", r.Code, r.Body.String())
	}
	if got := len(countRunning()); got != 2 {
		t.Fatalf("expected 2 initial running instances, got %d", got)
	}

	// Scheduled actions CRUD.
	if r := call("PutScheduledUpdateGroupAction", url.Values{
		"AutoScalingGroupName": {"t61-asg"},
		"ScheduledActionName":  {"scale-morning"},
		"Recurrence":           {"0 8 * * 1-5"},
		"MinSize":              {"2"},
		"MaxSize":              {"5"},
		"DesiredCapacity":      {"4"},
	}); r.Code != http.StatusOK {
		t.Fatalf("PutScheduledUpdateGroupAction: %d %s", r.Code, r.Body.String())
	}
	desc := call("DescribeScheduledActions", url.Values{"AutoScalingGroupName": {"t61-asg"}})
	if desc.Code != http.StatusOK || !strings.Contains(desc.Body.String(), "scale-morning") || !strings.Contains(desc.Body.String(), "<DesiredCapacity>4</DesiredCapacity>") {
		t.Fatalf("DescribeScheduledActions unexpected: %d %s", desc.Code, desc.Body.String())
	}
	if r := call("DeleteScheduledAction", url.Values{"AutoScalingGroupName": {"t61-asg"}, "ScheduledActionName": {"scale-morning"}}); r.Code != http.StatusOK {
		t.Fatalf("DeleteScheduledAction: %d %s", r.Code, r.Body.String())
	}
	if desc2 := call("DescribeScheduledActions", url.Values{"AutoScalingGroupName": {"t61-asg"}}); strings.Contains(desc2.Body.String(), "scale-morning") {
		t.Fatalf("expected scale-morning deleted: %s", desc2.Body.String())
	}

	// Suspend Launch blocks scale-out.
	if r := call("SuspendProcesses", url.Values{"AutoScalingGroupName": {"t61-asg"}, "ScalingProcesses.member.1": {"Launch"}}); r.Code != http.StatusOK {
		t.Fatalf("SuspendProcesses Launch: %d %s", r.Code, r.Body.String())
	}
	if d := call("DescribeAutoScalingGroups", url.Values{"AutoScalingGroupNames.member.1": {"t61-asg"}}); !strings.Contains(d.Body.String(), "<ProcessName>Launch</ProcessName>") {
		t.Fatalf("expected Launch in SuspendedProcesses XML: %s", d.Body.String())
	}
	if r := call("SetDesiredCapacity", url.Values{"AutoScalingGroupName": {"t61-asg"}, "DesiredCapacity": {"4"}}); r.Code != http.StatusOK {
		t.Fatalf("SetDesiredCapacity 4: %d %s", r.Code, r.Body.String())
	}
	if got := len(countRunning()); got != 2 {
		t.Fatalf("expected Launch suspension to hold running at 2, got %d", got)
	}
	// Resume Launch launches the pending 2 instances.
	if r := call("ResumeProcesses", url.Values{"AutoScalingGroupName": {"t61-asg"}, "ScalingProcesses.member.1": {"Launch"}}); r.Code != http.StatusOK {
		t.Fatalf("ResumeProcesses Launch: %d %s", r.Code, r.Body.String())
	}
	if r := call("SetDesiredCapacity", url.Values{"AutoScalingGroupName": {"t61-asg"}, "DesiredCapacity": {"4"}}); r.Code != http.StatusOK {
		t.Fatalf("SetDesiredCapacity 4 after resume: %d %s", r.Code, r.Body.String())
	}
	running := countRunning()
	if len(running) != 4 {
		t.Fatalf("expected 4 running after resuming Launch, got %d", len(running))
	}

	// Protect two instances from scale-in.
	p1, p2 := running[0].ID, running[1].ID
	if r := call("SetInstanceProtection", url.Values{
		"AutoScalingGroupName":   {"t61-asg"},
		"InstanceIds.member.1":   {p1},
		"InstanceIds.member.2":   {p2},
		"ProtectedFromScaleIn":   {"true"},
	}); r.Code != http.StatusOK {
		t.Fatalf("SetInstanceProtection: %d %s", r.Code, r.Body.String())
	}
	if d := call("DescribeAutoScalingGroups", url.Values{"AutoScalingGroupNames.member.1": {"t61-asg"}}); !strings.Contains(d.Body.String(), "<ProtectedFromScaleIn>true</ProtectedFromScaleIn>") {
		t.Fatalf("expected ProtectedFromScaleIn=true in XML: %s", d.Body.String())
	}

	// Scale in to 0: protected p1 and p2 must survive.
	if r := call("SetDesiredCapacity", url.Values{"AutoScalingGroupName": {"t61-asg"}, "DesiredCapacity": {"0"}}); r.Code != http.StatusOK {
		t.Fatalf("SetDesiredCapacity 0: %d %s", r.Code, r.Body.String())
	}
	after := countRunning()
	if len(after) != 2 {
		t.Fatalf("expected 2 protected instances to survive scale-in, got %d", len(after))
	}
	survivors := map[string]bool{}
	for _, inst := range after {
		survivors[inst.ID] = true
	}
	if !survivors[p1] || !survivors[p2] {
		t.Fatalf("expected protected instances %s,%s to survive, got %v", p1, p2, survivors)
	}

	// Suspend Terminate prevents remaining unprotected scale-in after removing protection.
	_ = call("SetInstanceProtection", url.Values{"AutoScalingGroupName": {"t61-asg"}, "InstanceIds.member.1": {p1}, "ProtectedFromScaleIn": {"false"}})
	_ = call("SuspendProcesses", url.Values{"AutoScalingGroupName": {"t61-asg"}, "ScalingProcesses.member.1": {"Terminate"}})
	_ = call("SetDesiredCapacity", url.Values{"AutoScalingGroupName": {"t61-asg"}, "DesiredCapacity": {"0"}})
	if got := len(countRunning()); got != 2 {
		t.Fatalf("expected Terminate suspension to hold running at 2, got %d", got)
	}
	_ = call("ResumeProcesses", url.Values{"AutoScalingGroupName": {"t61-asg"}, "ScalingProcesses.member.1": {"Terminate"}})
	_ = call("SetDesiredCapacity", url.Values{"AutoScalingGroupName": {"t61-asg"}, "DesiredCapacity": {"0"}})
	if got := len(countRunning()); got != 1 {
		t.Fatalf("expected 1 remaining protected instance (%s) after resuming Terminate, got %d", p2, got)
	}
}
