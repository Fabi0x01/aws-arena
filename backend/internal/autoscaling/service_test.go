package autoscaling

import (
	"context"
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
}

func (f *fakeTGReg) RegisterIPTarget(_ context.Context, _, _, _, _, _ string, _ int) error {
	f.registered++
	return nil
}
func (f *fakeTGReg) DeregisterIPTarget(_ context.Context, _, _, _, _, _ string) error {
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
	_ = store.Put(ctx, sid, c1.AccountID, "us-east-1", "subnet", "sub-1", ec2cp.Subnet{ID: "sub-1", VpcID: "vpc-1", AccountID: c1.AccountID, Region: "us-east-1", CidrBlock: "10.0.1.0/24", AvailabilityZone: "us-east-1a"})
	_ = store.Put(ctx, sid, c1.AccountID, "us-east-1", "launch_template", "lt-1", ec2cp.LaunchTemplate{
		ID: "lt-1", Name: "web-lt", AccountID: c1.AccountID, Region: "us-east-1", DefaultVersionNumber: 1, LatestVersionNumber: 1,
		Versions: []ec2cp.LaunchTemplateVersion{{VersionNumber: 1, ImageID: "ami-al2023", InstanceType: "t3.micro"}},
	})

	call := func(op string, vals url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		if !svc.HandleAWS(rec, req, &gateway.ParsedRequest{Service: "autoscaling", Operation: op, Region: "us-east-1"}, c1) {
			t.Fatalf("HandleAWS false for %s", op)
		}
		return rec
	}

	// Reject MaxSize > 20.
	if r := call("CreateAutoScalingGroup", url.Values{"AutoScalingGroupName": {"big"}, "LaunchTemplate.LaunchTemplateId": {"lt-1"}, "VPCZoneIdentifier": {"sub-1"}, "MinSize": {"1"}, "MaxSize": {"50"}}); r.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for MaxSize>20, got %d", r.Code)
	}

	// Create ASG with DesiredCapacity=2 + TargetGroup.
	r := call("CreateAutoScalingGroup", url.Values{
		"AutoScalingGroupName":            {"web-asg"},
		"LaunchTemplate.LaunchTemplateId": {"lt-1"},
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

	// Delete without ForceDelete must fail.
	if d := call("DeleteAutoScalingGroup", url.Values{"AutoScalingGroupName": {"web-asg"}}); d.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 ResourceInUse without ForceDelete, got %d", d.Code)
	}
	// Delete with ForceDelete terminates all 3 instances.
	if d := call("DeleteAutoScalingGroup", url.Values{"AutoScalingGroupName": {"web-asg"}, "ForceDelete": {"true"}}); d.Code != http.StatusOK {
		t.Fatalf("DeleteAutoScalingGroup ForceDelete: %d %s", d.Code, d.Body.String())
	}
	if tgr.deregistered != 3 || reconciles < 3 {
		t.Fatalf("expected 3 deregistrations & >=3 reconciles, got dereg=%d rec=%d", tgr.deregistered, reconciles)
	}
}
