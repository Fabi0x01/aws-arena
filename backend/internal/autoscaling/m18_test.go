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

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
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

	// Decrementing when already at MinSize returns 400 ValidationError and keeps the instance.
	remID := g.InstanceIDs[0]
	minRec := callASGAs(t, svc, c1, "TerminateInstanceInAutoScalingGroup", url.Values{
		"InstanceId":                     {remID},
		"ShouldDecrementDesiredCapacity": {"true"},
	})
	if minRec.Code != http.StatusBadRequest || !strings.Contains(minRec.Body.String(), "ValidationError") {
		t.Fatalf("expected 400 ValidationError when decrementing at MinSize, got %d %s", minRec.Code, minRec.Body.String())
	}
	g, _ = svc.loadOwnedGroup(ctx, sid, c1.AccountID, "us-east-1", "ops-asg")
	if g.DesiredCapacity != 1 || len(g.InstanceIDs) != 1 || g.InstanceIDs[0] != remID {
		t.Fatalf("expected group unchanged after MinSize ValidationError, got desired=%d ids=%v", g.DesiredCapacity, g.InstanceIDs)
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

type funcMonHandler func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool

func (f funcMonHandler) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	return f(w, r, p, caller)
}

func TestM18ASGAlarmFailureDeleteAndTerminatePersistOnReconcileErr(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "asg-m18-alarm.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	store := ec2cp.NewStore(st)
	iamStore := iam.NewStore(st)
	eval := iam.NewEvaluator(iamStore)
	iamSvc := iam.NewService(iamStore, eval)
	stsSvc := sts.NewService(st, iamStore, eval)
	fake := dockerctl.NewFakeClient()
	fake.ExecFn = func(_ context.Context, _ string, cmd []string) (string, string, int, error) {
		line := strings.Join(cmd, " ")
		if strings.Contains(line, "ca.pem") {
			return "FAKECA", "", 0, nil
		}
		if strings.Contains(line, "emulator_credentials") {
			return "[default]\naws_access_key_id = emuak\naws_secret_access_key = emusk\n", "", 0, nil
		}
		return "200", "", 0, nil
	}
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(st, fake, emu, nil)
	acct := "111111111111"
	reg := "us-east-1"
	sess, err := sm.StartSession(ctx, arena.StartSessionRequest{
		AccountID:            acct,
		Regions:              []string{reg},
		StartingPrincipalARN: "arn:aws:iam::" + acct + ":role/Admin",
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	sid := sess.ID

	putStatus := http.StatusForbidden
	var deletedAlarms []string
	monHandler := funcMonHandler(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
		_ = r.ParseForm()
		switch p.Operation {
		case "PutMetricAlarm":
			w.WriteHeader(putStatus)
			if putStatus >= 400 {
				_, _ = w.Write([]byte(`<ErrorResponse><Error><Code>AccessDenied</Code><Message>denied</Message></Error></ErrorResponse>`))
			} else {
				_, _ = w.Write([]byte(`<PutMetricAlarmResponse/>`))
			}
			return true
		case "DeleteAlarms":
			if n := r.Form.Get("AlarmNames.member.1"); n != "" {
				deletedAlarms = append(deletedAlarms, n)
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<DeleteAlarmsResponse/>`))
			return true
		}
		return false
	})
	gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, st, map[string]gateway.ServiceHandler{
		"monitoring": monHandler,
	})
	svc := NewService(store, &fakeTGReg{})
	svc.SetGateway(gw)

	_, _ = iamStore.CreateRole(ctx, sid, acct, "Admin", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"AWS": "arn:aws:iam::" + acct + ":root"},
			Action:    iam.StringOrSlice{"sts:AssumeRole"},
		}},
	})
	_ = iamStore.PutInlinePolicy(ctx, sid, "arn:aws:iam::"+acct+":role/Admin", "AllowCW", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"cloudwatch:*", "sts:AssumeRole"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sid)
	caller, err := stsSvc.AssumeRoleInternal(ctx, &sts.CallerIdentity{SessionID: sid, AccountID: acct, PrincipalARN: "arn:aws:iam::" + acct + ":root"}, "arn:aws:iam::"+acct+":role/Admin", "asg-test", "", "", 3600)
	if err != nil {
		t.Fatalf("AssumeRoleInternal: %v", err)
	}

	_ = store.Put(ctx, sid, acct, reg, "subnet", "sub-1", ec2cp.Subnet{
		ID: "sub-1", VpcID: "vpc-1", AccountID: acct, Region: reg, CidrBlock: "10.0.1.0/24", AvailabilityZone: "us-east-1a",
	})
	_ = store.Put(ctx, sid, acct, reg, "launch_template", "lt-1", ec2cp.LaunchTemplate{
		ID: "lt-1", Name: "web-lt", AccountID: acct, Region: reg, DefaultVersionNumber: 1, LatestVersionNumber: 1,
		Versions: []ec2cp.LaunchTemplateVersion{{VersionNumber: 1, ImageID: "ami-arena-al2023", InstanceType: "t3.micro"}},
	})
	callASGAs(t, svc, caller, "CreateAutoScalingGroup", url.Values{
		"AutoScalingGroupName":            {"alarm-asg"},
		"LaunchTemplate.LaunchTemplateId": {"lt-1"},
		"VPCZoneIdentifier":               {"sub-1"},
		"MinSize":                         {"1"},
		"MaxSize":                         {"3"},
		"DesiredCapacity":                 {"1"},
	})

	// 1. ensureTargetTrackingAlarm returns error and PutScalingPolicy omits phantom AlarmARN on 403.
	g, _ := svc.loadOwnedGroup(ctx, sid, acct, reg, "alarm-asg")
	pol := ScalingPolicy{
		PolicyName: "tt-403",
		PolicyARN:  "arn:aws:autoscaling:" + reg + ":" + acct + ":scalingPolicy:p1:autoScalingGroupName/alarm-asg:policyName/tt-403",
		PolicyType: "TargetTrackingScaling",
		TargetTrackingConfiguration: &TargetTrackingConfig{
			TargetValue:                   60,
			PredefinedMetricSpecification: &TargetTrackingMetricSpec{PredefinedMetricType: "ASGAverageCPUUtilization"},
		},
	}
	if gotARN, err := svc.ensureTargetTrackingAlarm(ctx, sid, acct, reg, caller, g, &pol); err == nil || gotARN != "" {
		t.Fatalf("expected error and empty ARN on 403 PutMetricAlarm, got arn=%q err=%v", gotARN, err)
	}
	ttFail := callASGAs(t, svc, caller, "PutScalingPolicy", url.Values{
		"AutoScalingGroupName": {"alarm-asg"},
		"PolicyName":           {"tt-403"},
		"PolicyType":           {"TargetTrackingScaling"},
		"TargetTrackingConfiguration.TargetValue":                                      {"60"},
		"TargetTrackingConfiguration.PredefinedMetricSpecification.PredefinedMetricType": {"ASGAverageCPUUtilization"},
	})
	if ttFail.Code != http.StatusOK || strings.Contains(ttFail.Body.String(), "<Alarms>") {
		t.Fatalf("expected PutScalingPolicy to omit phantom <Alarms> on 403, got %d %s", ttFail.Code, ttFail.Body.String())
	}

	// 2. When PutMetricAlarm returns 200, AlarmARN is stored and DeletePolicy best-effort deletes it.
	putStatus = http.StatusOK
	ttOK := callASGAs(t, svc, caller, "PutScalingPolicy", url.Values{
		"AutoScalingGroupName": {"alarm-asg"},
		"PolicyName":           {"tt-ok"},
		"PolicyType":           {"TargetTrackingScaling"},
		"TargetTrackingConfiguration.TargetValue":                                      {"70"},
		"TargetTrackingConfiguration.PredefinedMetricSpecification.PredefinedMetricType": {"ASGAverageCPUUtilization"},
	})
	if ttOK.Code != http.StatusOK || !strings.Contains(ttOK.Body.String(), "<AlarmARN>") {
		t.Fatalf("expected AlarmARN on 200 PutMetricAlarm, got %d %s", ttOK.Code, ttOK.Body.String())
	}
	callASGAs(t, svc, caller, "DeletePolicy", url.Values{
		"AutoScalingGroupName": {"alarm-asg"},
		"PolicyName":           {"tt-ok"},
	})
	if len(deletedAlarms) != 1 || deletedAlarms[0] != "TargetTracking-alarm-asg-AlarmHigh-tt-ok" {
		t.Fatalf("expected DeleteAlarms called for managed alarm, got %v", deletedAlarms)
	}

	// 3. TerminateInstanceInAutoScalingGroup(false) persists removed instance even if reconcileCapacity fails.
	g, _ = svc.loadOwnedGroup(ctx, sid, acct, reg, "alarm-asg")
	instID := g.InstanceIDs[0]
	_ = store.Delete(ctx, sid, "launch_template", "lt-1")
	tFail := callASGAs(t, svc, caller, "TerminateInstanceInAutoScalingGroup", url.Values{
		"InstanceId":                     {instID},
		"ShouldDecrementDesiredCapacity": {"false"},
	})
	if tFail.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when reconcileCapacity fails, got %d %s", tFail.Code, tFail.Body.String())
	}
	g, _ = svc.loadOwnedGroup(ctx, sid, acct, reg, "alarm-asg")
	if len(g.InstanceIDs) != 0 {
		t.Fatalf("expected terminated instance %s removed from persisted group even on reconcile failure, got %v", instID, g.InstanceIDs)
	}
}
