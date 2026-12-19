package bff

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/cloudtrail"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/registry"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestM12RoutesNilSessionReturn410(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "bff-m12.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	fake := dockerctl.NewFakeClient()
	sm := arena.NewSessionManager(d, fake, emulator.NewManager(fake, "img"), nil)
	h := New(Deps{
		Sessions:   sm,
		CloudTrail: cloudtrail.NewService(d),
	})

	routes := []struct {
		method, path string
		body         string
	}{
		{http.MethodGet, "/api/console/cloudwatch/overview", ""},
		{http.MethodGet, "/api/console/cloudwatch/dashboard?name=d1", ""},
		{http.MethodGet, "/api/console/cloudwatch/metric-stats?namespace=N&metricName=M", ""},
		{http.MethodGet, "/api/console/logs/metric-filters?logGroupName=/a", ""},
		{http.MethodPost, "/api/console/logs/filter", `{"logGroupName":"/a"}`},
		{http.MethodPost, "/api/console/logs/insights-query", `{"logGroupName":"/a","queryString":"fields @message"}`},
		{http.MethodGet, "/api/console/cloudtrail/events", ""},
		{http.MethodGet, "/api/console/cloudtrail/trail-detail?name=t1", ""},
		{http.MethodGet, "/api/console/config/overview", ""},
		{http.MethodGet, "/api/console/guardduty/overview", ""},
		{http.MethodGet, "/api/console/xray/overview", ""},
		{http.MethodGet, "/api/console/xray/trace?id=1-abc-def", ""},
	}
	for _, rt := range routes {
		req := httptest.NewRequest(rt.method, rt.path, bytes.NewReader([]byte(rt.body)))
		req.Host = "s-expired.console.localhost:8080"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusGone {
			t.Fatalf("%s %s: expected 410 on nil session, got %d %s", rt.method, rt.path, rec.Code, rec.Body.String())
		}
	}
}

func TestM12CloudTrailEventsEnforcesIAM(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(filepath.Join(t.TempDir(), "bff-m12-iam.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	fake := dockerctl.NewFakeClient()
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("CA")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AK\naws_secret_access_key = SK\n")
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(d, fake, emu, nil)
	reg, _ := registry.Load(filepath.Join("..", "..", "..", "registry", "capabilities.yaml"))
	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	iamSvc := iam.NewService(iamStore, eval)
	stsSvc := sts.NewService(d, iamStore, eval)
	ctSvc := cloudtrail.NewService(d)
	sess, err := sm.StartSession(ctx, arena.StartSessionRequest{AccountID: "111111111111", Regions: []string{"us-east-1"}})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	caller, err := stsSvc.SeedPrincipal(ctx, sess.ID, "111111111111", "arn:aws:iam::111111111111:user/dev", false)
	if err != nil {
		t.Fatalf("SeedPrincipal: %v", err)
	}
	_, _ = iamStore.CreateUser(ctx, sess.ID, "111111111111", "dev")
	_ = iamStore.PutInlinePolicy(ctx, sess.ID, caller.PrincipalARN, "AllowLookup", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"cloudtrail:LookupEvents"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sess.ID)
	gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, d, map[string]gateway.ServiceHandler{"cloudtrail": ctSvc})
	h := New(Deps{
		Sessions:      sm,
		Registry:      reg,
		IAMStore:      iamStore,
		STS:           stsSvc,
		CloudTrail:    ctSvc,
		Gateway:       gw,
		DefaultCaller: func(string) *sts.CallerIdentity { return caller },
	})

	req := httptest.NewRequest(http.MethodGet, "/api/console/cloudtrail/events", nil)
	req.Host = sess.ID + ".console.localhost:8080"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 when LookupEvents allowed, got %d %s", rec.Code, rec.Body.String())
	}

	_ = iamStore.PutInlinePolicy(ctx, sess.ID, caller.PrincipalARN, "DenyLookup", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Deny", Action: iam.StringOrSlice{"cloudtrail:LookupEvents"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sess.ID)

	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req.Clone(ctx))
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when LookupEvents denied, got %d %s", rec2.Code, rec2.Body.String())
	}
}

type staticAWSHandler struct {
	fn func(http.ResponseWriter, *http.Request, *gateway.ParsedRequest) bool
}

func (s staticAWSHandler) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
	return s.fn(w, r, p)
}

func TestM12GuardDutyOverviewHandlesNullPayloads(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(filepath.Join(t.TempDir(), "bff-m12-gd.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	fake := dockerctl.NewFakeClient()
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("CA")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AK\naws_secret_access_key = SK\n")
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(d, fake, emu, nil)
	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	iamSvc := iam.NewService(iamStore, eval)
	stsSvc := sts.NewService(d, iamStore, eval)
	sess, err := sm.StartSession(ctx, arena.StartSessionRequest{AccountID: "111111111111", Regions: []string{"us-east-1"}})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	caller, err := stsSvc.SeedPrincipal(ctx, sess.ID, "111111111111", sess.StartingPrincipalARN, false)
	if err != nil {
		t.Fatalf("SeedPrincipal: %v", err)
	}
	_ = iamStore.PutInlinePolicy(ctx, sess.ID, caller.PrincipalARN, "AllowAll", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sess.ID)
	gd := staticAWSHandler{fn: func(w http.ResponseWriter, _ *http.Request, p *gateway.ParsedRequest) bool {
		w.Header().Set("Content-Type", "application/json")
		switch p.Operation {
		case "ListDetectors":
			_, _ = w.Write([]byte(`{"detectorIds":["det-1"]}`))
		case "GetDetector":
			_, _ = w.Write([]byte(`null`))
		case "ListFindings":
			_, _ = w.Write([]byte(`{"findingIds":["f-1"]}`))
		case "GetFindings":
			_, _ = w.Write([]byte(`{"findings":[null]}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
		return true
	}}
	gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, d, map[string]gateway.ServiceHandler{"guardduty": gd})
	h := New(Deps{Sessions: sm, IAMStore: iamStore, STS: stsSvc, Gateway: gw, DefaultCaller: func(string) *sts.CallerIdentity { return caller }})

	req := httptest.NewRequest(http.MethodGet, "/api/console/guardduty/overview", nil)
	req.Host = sess.ID + ".console.localhost:8080"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on null GuardDuty payloads, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestM12LogsFilterRejectsOversizedBody(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(filepath.Join(t.TempDir(), "bff-m12-size.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	fake := dockerctl.NewFakeClient()
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("CA")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AK\naws_secret_access_key = SK\n")
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(d, fake, emu, nil)
	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	iamSvc := iam.NewService(iamStore, eval)
	stsSvc := sts.NewService(d, iamStore, eval)
	sess, err := sm.StartSession(ctx, arena.StartSessionRequest{AccountID: "111111111111", Regions: []string{"us-east-1"}})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	caller, err := stsSvc.SeedPrincipal(ctx, sess.ID, "111111111111", sess.StartingPrincipalARN, false)
	if err != nil {
		t.Fatalf("SeedPrincipal: %v", err)
	}
	gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, d, nil)
	h := New(Deps{Sessions: sm, IAMStore: iamStore, STS: stsSvc, Gateway: gw, DefaultCaller: func(string) *sts.CallerIdentity { return caller }})

	big := `{"logGroupName":"/a","filterPattern":"` + strings.Repeat("x", (1<<20)+1024) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/console/logs/filter", strings.NewReader(big))
	req.Host = sess.ID + ".console.localhost:8080"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on oversized logs/filter body, got %d %s", rec.Code, rec.Body.String())
	}
}
