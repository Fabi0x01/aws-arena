package autoscaling

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type fakeHealthChecker struct {
	mu     sync.Mutex
	health map[string]string // targetID -> state
}

func (f *fakeHealthChecker) CheckTargetGroupHealth(_ context.Context, _, _, _, _ string) ([]TargetHealth, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []TargetHealth
	for id, st := range f.health {
		out = append(out, TargetHealth{TargetID: id, State: st})
	}
	return out, nil
}

func setupASGM18(t *testing.T) (*Service, *ec2cp.Store, *fakeTGReg, *fakeHealthChecker, *sts.CallerIdentity, *sts.CallerIdentity) {
	t.Helper()
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "asg-m18.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	store := ec2cp.NewStore(st)
	tgr := &fakeTGReg{}
	hc := &fakeHealthChecker{health: map[string]string{}}
	svc := NewService(store, tgr)
	svc.SetTargetHealthChecker(hc)

	sid := "s-asg-m18"
	c1 := &sts.CallerIdentity{SessionID: sid, AccountID: "111111111111"}
	c2 := &sts.CallerIdentity{SessionID: sid, AccountID: "222222222222"}
	_ = store.Put(ctx, sid, c1.AccountID, "us-east-1", "subnet", "sub-1", ec2cp.Subnet{
		ID: "sub-1", VpcID: "vpc-1", AccountID: c1.AccountID, Region: "us-east-1", CidrBlock: "10.0.1.0/24", AvailabilityZone: "us-east-1a",
	})
	_ = store.Put(ctx, sid, c1.AccountID, "us-east-1", "launch_template", "lt-1", ec2cp.LaunchTemplate{
		ID: "lt-1", Name: "web-lt", AccountID: c1.AccountID, Region: "us-east-1", DefaultVersionNumber: 1, LatestVersionNumber: 1,
		Versions: []ec2cp.LaunchTemplateVersion{{VersionNumber: 1, ImageID: "ami-arena-al2023", InstanceType: "t3.micro"}},
	})
	return svc, store, tgr, hc, c1, c2
}

func callASGAs(t *testing.T, svc *Service, c *sts.CallerIdentity, op string, vals url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(vals.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	if !svc.HandleAWS(rec, req, &gateway.ParsedRequest{Service: "autoscaling", Operation: op, Region: "us-east-1"}, c) {
		t.Fatalf("HandleAWS false for %s", op)
	}
	return rec
}

func TestM18ASGSelfHealingGracePeriodAndELBHealth(t *testing.T) {
	ctx := context.Background()
	svc, store, tgr, hc, c1, _ := setupASGM18(t)
	sid := c1.SessionID
	tgARN := "arn:aws:elasticloadbalancing:us-east-1:" + c1.AccountID + ":targetgroup/web/1"

	r := callASGAs(t, svc, c1, "CreateAutoScalingGroup", url.Values{
		"AutoScalingGroupName":            {"heal-asg"},
		"LaunchTemplate.LaunchTemplateId": {"lt-1"},
		"VPCZoneIdentifier":               {"sub-1"},
		"MinSize":                         {"1"},
		"MaxSize":                         {"3"},
		"DesiredCapacity":                 {"2"},
		"HealthCheckType":                 {"ELB"},
		"HealthCheckGracePeriod":          {"300"},
		"TargetGroupARNs.member.1":        {tgARN},
	})
	if r.Code != http.StatusOK {
		t.Fatalf("CreateAutoScalingGroup: %d %s", r.Code, r.Body.String())
	}

	g, ok := svc.loadOwnedGroup(ctx, sid, c1.AccountID, "us-east-1", "heal-asg")
	if !ok || len(g.InstanceIDs) != 2 {
		t.Fatalf("expected 2 instances, got %+v", g)
	}
	orig0, orig1 := g.InstanceIDs[0], g.InstanceIDs[1]

	// 1. Mark orig0 unhealthy in ELB while still INSIDE HealthCheckGracePeriod -> MUST NOT replace.
	hc.mu.Lock()
	hc.health[orig0] = "unhealthy"
	hc.health[orig1] = "healthy"
	hc.mu.Unlock()
	svc.ReconcileNow(ctx, sid)

	g, _ = svc.loadOwnedGroup(ctx, sid, c1.AccountID, "us-east-1", "heal-asg")
	if len(g.InstanceIDs) != 2 || g.InstanceIDs[0] != orig0 {
		t.Fatalf("expected orig0 preserved during grace period, got %v", g.InstanceIDs)
	}

	// 2. Backdate orig0 LaunchTime beyond 300s grace period -> ReconcileNow MUST replace orig0.
	var inst0 ec2cp.Instance
	_, _ = store.Get(ctx, sid, "instance", orig0, &inst0)
	inst0.LaunchTime = time.Now().UTC().Add(-10 * time.Minute).Format(time.RFC3339Nano)
	_ = store.Put(ctx, sid, c1.AccountID, "us-east-1", "instance", orig0, inst0)

	svc.ReconcileNow(ctx, sid)
	g, _ = svc.loadOwnedGroup(ctx, sid, c1.AccountID, "us-east-1", "heal-asg")
	if len(g.InstanceIDs) != 2 {
		t.Fatalf("expected 2 instances after ELB replacement, got %v", g.InstanceIDs)
	}
	for _, id := range g.InstanceIDs {
		if id == orig0 {
			t.Fatalf("expected orig0 replaced after grace period, still present: %v", g.InstanceIDs)
		}
	}
	if tgr.deregistered < 1 {
		t.Fatalf("expected ELB target deregistered on replacement, got %d", tgr.deregistered)
	}

	// 3. Stop orig1 -> ReconcileNow MUST replace stopped EC2 instance immediately.
	var inst1 ec2cp.Instance
	_, _ = store.Get(ctx, sid, "instance", orig1, &inst1)
	inst1.State = "stopped"
	_ = store.Put(ctx, sid, c1.AccountID, "us-east-1", "instance", orig1, inst1)
	svc.ReconcileNow(ctx, sid)

	g, _ = svc.loadOwnedGroup(ctx, sid, c1.AccountID, "us-east-1", "heal-asg")
	if len(g.InstanceIDs) != 2 {
		t.Fatalf("expected 2 instances after stopped replacement, got %v", g.InstanceIDs)
	}
	for _, id := range g.InstanceIDs {
		if id == orig1 {
			t.Fatalf("expected stopped orig1 replaced, still present: %v", g.InstanceIDs)
		}
	}
}

func TestM18ASGTerminateSetHealthCooldownAndTargetTracking(t *testing.T) {
	ctx := context.Background()
	svc, _, _, _, c1, c2 := setupASGM18(t)
	sid := c1.SessionID

	var capturedAlarmName string
	svc.SetAlarmHook(func(_ context.Context, _, _, _, alarmName string, _ *Group, pol *ScalingPolicy) (string, error) {
		capturedAlarmName = alarmName
		return "arn:aws:cloudwatch:us-east-1:" + c1.AccountID + ":alarm:" + alarmName, nil
	})

	callASGAs(t, svc, c1, "CreateAutoScalingGroup", url.Values{
		"AutoScalingGroupName":            {"ops-asg"},
		"LaunchTemplate.LaunchTemplateId": {"lt-1"},
		"VPCZoneIdentifier":               {"sub-1"},
		"MinSize":                         {"1"},
		"MaxSize":                         {"5"},
		"DesiredCapacity":                 {"2"},
		"DefaultCooldown":                 {"120"},
	})
	g, _ := svc.loadOwnedGroup(ctx, sid, c1.AccountID, "us-east-1", "ops-asg")
	instA, instB := g.InstanceIDs[0], g.InstanceIDs[1]

	// Cross-account SetInstanceHealth & TerminateInstanceInAutoScalingGroup rejected.
	if rec := callASGAs(t, svc, c2, "SetInstanceHealth", url.Values{"InstanceId": {instA}, "HealthStatus": {"Unhealthy"}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 cross-account SetInstanceHealth, got %d", rec.Code)
	}
	if rec := callASGAs(t, svc, c2, "TerminateInstanceInAutoScalingGroup", url.Values{"InstanceId": {instA}, "ShouldDecrementDesiredCapacity": {"true"}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 cross-account TerminateInstance, got %d", rec.Code)
	}

	// SetInstanceHealth(Unhealthy) -> ReconcileNow replaces instA.
	if rec := callASGAs(t, svc, c1, "SetInstanceHealth", url.Values{"InstanceId": {instA}, "HealthStatus": {"Unhealthy"}}); rec.Code != http.StatusOK {
		t.Fatalf("SetInstanceHealth failed: %d %s", rec.Code, rec.Body.String())
	}
	svc.ReconcileNow(ctx, sid)
	g, _ = svc.loadOwnedGroup(ctx, sid, c1.AccountID, "us-east-1", "ops-asg")
	for _, id := range g.InstanceIDs {
		if id == instA {
			t.Fatalf("expected Unhealthy instA replaced, got %v", g.InstanceIDs)
		}
	}

	// TerminateInstanceInAutoScalingGroup with ShouldDecrementDesiredCapacity=true -> desired 2->1.
	tRec := callASGAs(t, svc, c1, "TerminateInstanceInAutoScalingGroup", url.Values{
		"InstanceId":                     {instB},
		"ShouldDecrementDesiredCapacity": {"true"},
	})
	if tRec.Code != http.StatusOK || !strings.Contains(tRec.Body.String(), "<Activity>") {
		t.Fatalf("TerminateInstanceInAutoScalingGroup(true) failed: %d %s", tRec.Code, tRec.Body.String())
	}
	g, _ = svc.loadOwnedGroup(ctx, sid, c1.AccountID, "us-east-1", "ops-asg")
	if g.DesiredCapacity != 1 || len(g.InstanceIDs) != 1 {
		t.Fatalf("expected desired=1 len=1, got desired=%d ids=%v", g.DesiredCapacity, g.InstanceIDs)
	}

	// Decrementing when already at MinSize clamps desired at MinSize (1).
	remID := g.InstanceIDs[0]
	callASGAs(t, svc, c1, "TerminateInstanceInAutoScalingGroup", url.Values{
		"InstanceId":                     {remID},
		"ShouldDecrementDesiredCapacity": {"true"},
	})
	g, _ = svc.loadOwnedGroup(ctx, sid, c1.AccountID, "us-east-1", "ops-asg")
	if g.DesiredCapacity != 1 {
		t.Fatalf("expected DesiredCapacity clamped at MinSize=1, got %d", g.DesiredCapacity)
	}
	// Self-healing restores MinSize=1 instance.
	svc.ReconcileNow(ctx, sid)
	g, _ = svc.loadOwnedGroup(ctx, sid, c1.AccountID, "us-east-1", "ops-asg")
	if len(g.InstanceIDs) != 1 {
		t.Fatalf("expected MinSize=1 restored, got %v", g.InstanceIDs)
	}

	// ShouldDecrementDesiredCapacity=false replaces immediately without decrementing desired.
	curID := g.InstanceIDs[0]
	callASGAs(t, svc, c1, "TerminateInstanceInAutoScalingGroup", url.Values{
		"InstanceId":                     {curID},
		"ShouldDecrementDesiredCapacity": {"false"},
	})
	g, _ = svc.loadOwnedGroup(ctx, sid, c1.AccountID, "us-east-1", "ops-asg")
	if g.DesiredCapacity != 1 || len(g.InstanceIDs) != 1 || g.InstanceIDs[0] == curID {
		t.Fatalf("expected immediate replacement keeping desired=1, got desired=%d ids=%v", g.DesiredCapacity, g.InstanceIDs)
	}

	// PutScalingPolicy TargetTrackingScaling.
	ttRec := callASGAs(t, svc, c1, "PutScalingPolicy", url.Values{
		"AutoScalingGroupName": {"ops-asg"},
		"PolicyName":           {"cpu-target"},
		"PolicyType":           {"TargetTrackingScaling"},
		"Cooldown":             {"60"},
		"TargetTrackingConfiguration.TargetValue":                                      {"70"},
		"TargetTrackingConfiguration.PredefinedMetricSpecification.PredefinedMetricType": {"ASGAverageCPUUtilization"},
	})
	if ttRec.Code != http.StatusOK || capturedAlarmName == "" || !strings.Contains(ttRec.Body.String(), "<Alarms>") {
		t.Fatalf("PutScalingPolicy TargetTracking failed: %d %s (alarm=%q)", ttRec.Code, ttRec.Body.String(), capturedAlarmName)
	}
	dpRec := callASGAs(t, svc, c1, "DescribePolicies", url.Values{"AutoScalingGroupName": {"ops-asg"}})
	if !strings.Contains(dpRec.Body.String(), "ASGAverageCPUUtilization") || !strings.Contains(dpRec.Body.String(), "<TargetValue>70</TargetValue>") {
		t.Fatalf("expected TargetTrackingConfiguration in DescribePolicies, got %s", dpRec.Body.String())
	}

	// First ExecutePolicyByARN succeeds (1->2) and sets cooldown; second call within cooldown is suppressed.
	g, _ = svc.loadOwnedGroup(ctx, sid, c1.AccountID, "us-east-1", "ops-asg")
	polARN := g.Policies[0].PolicyARN
	if err := svc.ExecutePolicyByARN(ctx, sid, c1.AccountID, "us-east-1", polARN, "alarm high"); err != nil {
		t.Fatalf("first ExecutePolicyByARN failed: %v", err)
	}
	if err := svc.ExecutePolicyByARN(ctx, sid, c1.AccountID, "us-east-1", polARN, "alarm high again"); err == nil || !strings.Contains(err.Error(), "cooldown") {
		t.Fatalf("expected cooldown suppression on second ExecutePolicyByARN, got %v", err)
	}
}

func TestM18ASGStopSessionDrainNoLeak(t *testing.T) {
	svc, _, _, _, _, _ := setupASGM18(t)
	svc.SetHealInterval(20 * time.Millisecond)

	base := runtime.NumGoroutine()
	sid := "s-drain"
	svc.StartSession(sid)
	svc.StartSession(sid) // idempotent

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); svc.StopSession(sid) }()
	go func() { defer wg.Done(); svc.StopSession(sid) }()
	wg.Wait()

	// Wait briefly for scheduler to settle and ensure no leaked goroutine.
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= base {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := runtime.NumGoroutine(); got > base {
		t.Fatalf("expected goroutines drained to <=%d, got %d", base, got)
	}
}
