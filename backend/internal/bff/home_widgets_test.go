package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/cloudtrail"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func newHomeWidgetsTestEnv(t *testing.T) (*db.Store, *arena.Session, *ec2cp.Store, *iam.Store, *sts.Service, *Handler) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "bff-home-widgets.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })

	fake := dockerctl.NewFakeClient()
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("CA")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AK\naws_secret_access_key = SK\n")
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(d, fake, emu, nil)
	sess, err := sm.StartSession(context.Background(), arena.StartSessionRequest{
		AccountID: "111111111111",
		Regions:   []string{"us-east-1", "us-west-2"},
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	iamSvc := iam.NewService(iamStore, eval)
	stsSvc := sts.NewService(d, iamStore, eval)
	_, _ = iamStore.CreateRole(context.Background(), sess.ID, "111111111111", "ArenaAdmin", iam.PolicyDoc{})
	_ = iamStore.PutInlinePolicy(context.Background(), sess.ID, sess.StartingPrincipalARN, "Admin", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sess.ID)
	defaultCaller, err := stsSvc.SeedPrincipal(context.Background(), sess.ID, "111111111111", sess.StartingPrincipalARN, false)
	if err != nil {
		t.Fatalf("SeedPrincipal: %v", err)
	}
	ec2Store := ec2cp.NewStore(d)
	ec2Svc := ec2cp.NewService(ec2Store, iamStore, eval, nil)
	ctSvc := cloudtrail.NewService(d)
	noopHandler := bffHandlerFunc(func(w http.ResponseWriter, _ *http.Request, _ *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
		return true
	})
	gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, d, map[string]gateway.ServiceHandler{
		"ec2":                  ec2Svc,
		"cloudtrail":           ctSvc,
		"elasticloadbalancing": noopHandler,
		"rds":                  noopHandler,
		"elasticache":          noopHandler,
		"monitoring":           noopHandler,
		"controltower":         noopHandler,
	})

	h := New(Deps{
		Sessions:   sm,
		Store:      d,
		EC2Store:   ec2Store,
		IAMStore:   iamStore,
		STS:        stsSvc,
		CloudTrail: ctSvc,
		Gateway:    gw,
		DefaultCaller: func(sessionID string) *sts.CallerIdentity {
			if sessionID == sess.ID {
				return defaultCaller
			}
			return nil
		},
	})
	return d, sess, ec2Store, iamStore, stsSvc, h
}

func TestHomeWidgetsSeededResourcesAndDeniedEvents(t *testing.T) {
	d, sess, ec2Store, _, _, h := newHomeWidgetsTestEnv(t)
	ctx := context.Background()

	// Seed VPC + running t3.small EC2 instance + NAT Gateway + 20 GiB EBS volume.
	if err := ec2Store.Put(ctx, sess.ID, "111111111111", "us-east-1", "vpc", "vpc-1", ec2cp.VPC{
		ID:        "vpc-1",
		AccountID: "111111111111",
		Region:    "us-east-1",
		CidrBlock: "10.0.0.0/16",
		State:     "available",
	}); err != nil {
		t.Fatalf("put vpc: %v", err)
	}
	if err := ec2Store.Put(ctx, sess.ID, "111111111111", "us-east-1", "instance", "i-1", ec2cp.Instance{
		ID:           "i-1",
		AccountID:    "111111111111",
		Region:       "us-east-1",
		VpcID:        "vpc-1",
		InstanceType: "t3.small",
		State:        "running",
	}); err != nil {
		t.Fatalf("put instance: %v", err)
	}
	if err := ec2Store.Put(ctx, sess.ID, "111111111111", "us-east-1", "nat", "nat-1", ec2cp.NatGateway{
		ID:        "nat-1",
		AccountID: "111111111111",
		Region:    "us-east-1",
		VpcID:     "vpc-1",
		State:     "available",
	}); err != nil {
		t.Fatalf("put nat: %v", err)
	}
	if err := ec2Store.Put(ctx, sess.ID, "111111111111", "us-east-1", "volume", "vol-1", ec2cp.Volume{
		ID:         "vol-1",
		AccountID:  "111111111111",
		Region:     "us-east-1",
		SizeGB:     20,
		VolumeType: "gp3",
		State:      "in-use",
	}); err != nil {
		t.Fatalf("put volume: %v", err)
	}

	// Seed 1 denied and 1 allowed audit_events row.
	_, err := d.DB().ExecContext(ctx,
		`INSERT INTO audit_events (session_id, account_id, region, service, action, principal_arn, source_ip, source_vpce, allowed, error_code, timestamp)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?), (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sess.ID, "111111111111", "us-east-1", "s3", "DeleteBucket", sess.StartingPrincipalARN, "10.0.0.5", "", 0, "AccessDenied", time.Now().UTC().Format(time.RFC3339),
		sess.ID, "111111111111", "us-east-1", "ec2", "DescribeInstances", sess.StartingPrincipalARN, "10.0.0.5", "", 1, "", time.Now().UTC().Format(time.RFC3339),
	)
	if err != nil {
		t.Fatalf("insert audit_events: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/console/home-widgets?region=us-east-1", nil)
	req.Host = sess.ID + ".console.localhost:8080"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Region string `json:"region"`
		Cost   struct {
			CurrentMonthUSD float64 `json:"current_month_usd"`
			ForecastedUSD   float64 `json:"forecasted_usd"`
			ByService       []struct {
				Service string  `json:"service"`
				USD     float64 `json:"usd"`
			} `json:"by_service"`
		} `json:"cost"`
		Health struct {
			OpenIssues         int   `json:"open_issues"`
			ScheduledChanges   int   `json:"scheduled_changes"`
			OtherNotifications int   `json:"other_notifications"`
			Items              []any `json:"items"`
		} `json:"health"`
		Security struct {
			ScorePercent     int `json:"score_percent"`
			FailedControls   int `json:"failed_controls"`
			TotalControls    int `json:"total_controls"`
			HighFindings     int `json:"high_findings"`
			CriticalFindings int `json:"critical_findings"`
		} `json:"security"`
		Alarms struct {
			Alarm            int `json:"alarm"`
			OK               int `json:"ok"`
			InsufficientData int `json:"insufficient_data"`
		} `json:"alarms"`
		DeniedEvents []struct {
			Service   string `json:"service"`
			Action    string `json:"action"`
			ErrorCode string `json:"error_code"`
		} `json:"denied_events"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}

	if resp.Region != "us-east-1" {
		t.Fatalf("expected region=us-east-1, got %q", resp.Region)
	}
	if resp.Cost.CurrentMonthUSD <= 0 {
		t.Fatalf("expected current_month_usd > 0, got %v", resp.Cost.CurrentMonthUSD)
	}
	if resp.Cost.ForecastedUSD < resp.Cost.CurrentMonthUSD {
		t.Fatalf("expected forecasted_usd (%v) >= current_month_usd (%v)", resp.Cost.ForecastedUSD, resp.Cost.CurrentMonthUSD)
	}

	svcs := map[string]float64{}
	for _, s := range resp.Cost.ByService {
		svcs[s.Service] = s.USD
	}
	if svcs["EC2"] <= 0 {
		t.Fatalf("expected EC2 cost > 0 in by_service: %+v", resp.Cost.ByService)
	}
	if svcs["VPC"] <= 0 {
		t.Fatalf("expected VPC cost > 0 in by_service: %+v", resp.Cost.ByService)
	}
	if len(resp.DeniedEvents) != 1 {
		t.Fatalf("expected 1 denied event, got %d: %+v", len(resp.DeniedEvents), resp.DeniedEvents)
	}
	if resp.DeniedEvents[0].Service != "s3" || resp.DeniedEvents[0].Action != "DeleteBucket" {
		t.Fatalf("unexpected denied event: %+v", resp.DeniedEvents[0])
	}
	if resp.Security.ScorePercent != 100 {
		t.Fatalf("expected score_percent=100 without controltower findings, got %d", resp.Security.ScorePercent)
	}
}

func TestHomeWidgetsEmptySession(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "bff-home-empty.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	fake := dockerctl.NewFakeClient()
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("CA")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AK\naws_secret_access_key = SK\n")
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(d, fake, emu, nil)
	sess, err := sm.StartSession(context.Background(), arena.StartSessionRequest{
		AccountID: "111111111111",
		Regions:   []string{"us-east-1"},
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	// All optional deps nil.
	h := New(Deps{Sessions: sm})

	req := httptest.NewRequest(http.MethodGet, "/api/console/home-widgets?region=us-east-1", nil)
	req.Host = sess.ID + ".console.localhost:8080"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	sec := resp["security"].(map[string]any)
	if sec["score_percent"] != float64(100) {
		t.Fatalf("expected score_percent=100, got %v", sec["score_percent"])
	}
	cost := resp["cost"].(map[string]any)
	if cost["current_month_usd"] != float64(0) || cost["forecasted_usd"] != float64(0) {
		t.Fatalf("expected zeroed cost, got %+v", cost)
	}
	if _, ok := cost["by_service"].([]any); !ok {
		t.Fatalf("expected by_service to be an array, got %T", cost["by_service"])
	}
	health := resp["health"].(map[string]any)
	if _, ok := health["items"].([]any); !ok {
		t.Fatalf("expected health.items to be an array, got %T", health["items"])
	}
	if _, ok := resp["denied_events"].([]any); !ok {
		t.Fatalf("expected denied_events to be an array, got %T", resp["denied_events"])
	}
}

func TestSwitchRoleDurationSeconds(t *testing.T) {
	_, sess, _, iamStore, _, h := newHomeWidgetsTestEnv(t)
	roleARN, err := iamStore.CreateRole(context.Background(), sess.ID, "111111111111", "DurRole", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"AWS": sess.StartingPrincipalARN},
			Action:    iam.StringOrSlice{"sts:AssumeRole"},
		}},
	})
	if err != nil {
		t.Fatalf("CreateRole: %v", err)
	}

	cases := []struct {
		name     string
		body     string
		wantSecs int
	}{
		{"default omitted", `{"role_arn":"` + roleARN + `","session_name":"d1"}`, 3600},
		{"explicit 1800", `{"role_arn":"` + roleARN + `","session_name":"d2","duration_seconds":1800}`, 1800},
		{"clamp low to 900", `{"role_arn":"` + roleARN + `","session_name":"d3","duration_seconds":120}`, 900},
		{"clamp high to 43200", `{"role_arn":"` + roleARN + `","session_name":"d4","duration_seconds":99999}`, 43200},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := time.Now().UTC()
			req := httptest.NewRequest(http.MethodPost, "/api/console/switch-role", strings.NewReader(tc.body))
			req.Host = sess.ID + ".console.localhost:8080"
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
			}
			var out struct {
				ExpiresAt string `json:"expires_at"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			exp, err := time.Parse(time.RFC3339, out.ExpiresAt)
			if err != nil {
				t.Fatalf("parse expires_at %q: %v", out.ExpiresAt, err)
			}
			delta := exp.Sub(before).Seconds()
			if delta < float64(tc.wantSecs-10) || delta > float64(tc.wantSecs+10) {
				t.Fatalf("expected expires_at ~%ds from now, got %.1fs (expires_at=%s)", tc.wantSecs, delta, out.ExpiresAt)
			}
		})
	}
}

func TestHomeWidgetsExcludesBenignHTTP404And400DeniedEvents(t *testing.T) {
	d, sess, _, _, _, h := newHomeWidgetsTestEnv(t)
	ctx := context.Background()
	now := time.Now().UTC()

	insert := func(svc, action, errCode string, offsetSec int) {
		t.Helper()
		ts := now.Add(time.Duration(offsetSec) * time.Second).Format(time.RFC3339)
		_, err := d.DB().ExecContext(ctx,
			`INSERT INTO audit_events (session_id, account_id, region, service, action, principal_arn, source_ip, source_vpce, allowed, error_code, timestamp)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			sess.ID, "111111111111", "us-east-1", svc, action, sess.StartingPrincipalARN, "10.0.0.5", "", 0, errCode, ts,
		)
		if err != nil {
			t.Fatalf("insert audit event %s/%s: %v", svc, errCode, err)
		}
	}

	// Seed 12 real denials plus benign HTTP_404 and HTTP_400 noise (more recent timestamps).
	for i := 0; i < 12; i++ {
		code := "AccessDenied"
		if i%2 == 0 {
			code = "HTTP_403"
		}
		insert("iam", fmt.Sprintf("Action%02d", i), code, i)
	}
	for i := 0; i < 8; i++ {
		code := "HTTP_404"
		if i%2 == 0 {
			code = "HTTP_400"
		}
		insert("lambda", "lambda:GetFunctionUrlConfig", code, 100+i)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/console/home-widgets?region=us-east-1", nil)
	req.Host = sess.ID + ".console.localhost:8080"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		DeniedEvents []struct {
			Service   string `json:"service"`
			Action    string `json:"action"`
			ErrorCode string `json:"error_code"`
		} `json:"denied_events"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.DeniedEvents) != 10 {
		t.Fatalf("expected 10 real denied events after filtering noise, got %d: %+v", len(resp.DeniedEvents), resp.DeniedEvents)
	}
	for _, ev := range resp.DeniedEvents {
		if ev.ErrorCode == "HTTP_404" || ev.ErrorCode == "HTTP_400" {
			t.Fatalf("expected HTTP_404/HTTP_400 excluded, got %+v", ev)
		}
		if ev.ErrorCode != "AccessDenied" && ev.ErrorCode != "HTTP_403" {
			t.Fatalf("unexpected error code: %+v", ev)
		}
	}
}
