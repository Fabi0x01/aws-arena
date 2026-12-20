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
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/route53"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestM13RoutesNilSessionReturn410(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "bff-m13.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	fake := dockerctl.NewFakeClient()
	sm := arena.NewSessionManager(d, fake, emulator.NewManager(fake, "img"), nil)
	h := New(Deps{Sessions: sm})

	routes := []struct {
		method, path, body string
	}{
		{http.MethodGet, "/api/console/route53/overview", ""},
		{http.MethodGet, "/api/console/route53/records?zoneId=Z1", ""},
		{http.MethodGet, "/api/console/acm/overview", ""},
		{http.MethodPost, "/api/console/acm/validate-route53", `{"certificateArn":"a","hostedZoneId":"Z1"}`},
		{http.MethodGet, "/api/console/wafv2/overview", ""},
		{http.MethodGet, "/api/console/autoscaling/overview", ""},
		{http.MethodGet, "/api/console/tgw/overview", ""},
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

func TestM13RejectsInvalidZoneID(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(filepath.Join(t.TempDir(), "bff-m13-z.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	fake := dockerctl.NewFakeClient()
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("CA")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AK\naws_secret_access_key = SK\n")
	sm := arena.NewSessionManager(d, fake, emulator.NewManager(fake, "img"), nil)
	sess, err := sm.StartSession(ctx, arena.StartSessionRequest{AccountID: "111111111111", Regions: []string{"eu-west-1"}})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	h := New(Deps{Sessions: sm})
	req := httptest.NewRequest(http.MethodGet, "/api/console/route53/records?zoneId=Z123/bypass", nil)
	req.Host = sess.ID + ".console.localhost:8080"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid zoneId, got %d %s", rec.Code, rec.Body.String())
	}
}

type fakeACMHandler struct {
	r53 *route53.Service
}

func (f fakeACMHandler) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if p.Operation == "DescribeCertificate" {
		raw := []byte(`{"Certificate":{"CertificateArn":"arn:aws:acm:us-east-1:111111111111:certificate/c1","Status":"PENDING_VALIDATION","DomainValidationOptions":[{"DomainName":"app.arena.example.com","ValidationStatus":"PENDING_VALIDATION","ResourceRecord":{"Name":"_v.app.arena.example.com.","Type":"CNAME","Value":"_t.acm-validations.aws."}}]}}`)
		out := route53.TransformACMResponse(r.Context(), f.r53, p, caller.SessionID, caller.AccountID, 200, raw)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
		return true
	}
	return false
}

func TestM13ACMOneClickRoute53Validation(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(filepath.Join(t.TempDir(), "bff-m13-acm.db"))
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
	ec2Store := ec2cp.NewStore(d)
	r53Svc := route53.NewService(ec2Store)

	sess, err := sm.StartSession(ctx, arena.StartSessionRequest{AccountID: "111111111111", Regions: []string{"us-east-1"}})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	caller, err := stsSvc.SeedPrincipal(ctx, sess.ID, "111111111111", sess.StartingPrincipalARN, false)
	if err != nil {
		t.Fatalf("SeedPrincipal: %v", err)
	}
	_, _ = iamStore.CreateRole(ctx, sess.ID, "111111111111", "ArenaAdmin", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"AWS": "*"}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
	})
	_ = iamStore.PutInlinePolicy(ctx, sess.ID, caller.PrincipalARN, "AllowAll", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sess.ID)
	_ = ec2Store.Put(ctx, sess.ID, "111111111111", "global", "r53_zone", "Z1234567890123", route53.HostedZone{
		ID: "Z1234567890123", AccountID: "111111111111", Name: "arena.example.com.",
	})

	gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, d, map[string]gateway.ServiceHandler{
		"route53": r53Svc,
		"acm":     fakeACMHandler{r53: r53Svc},
	})
	h := New(Deps{Sessions: sm, IAMStore: iamStore, STS: stsSvc, Gateway: gw, DefaultCaller: func(string) *sts.CallerIdentity { return caller }})

	body := `{"certificateArn":"arn:aws:acm:us-east-1:111111111111:certificate/c1","hostedZoneId":"Z1234567890123","region":"us-east-1"}`
	req := httptest.NewRequest(http.MethodPost, "/api/console/acm/validate-route53", strings.NewReader(body))
	req.Host = sess.ID + ".console.localhost:8080"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ISSUED"`) {
		t.Fatalf("expected 200 ISSUED after 1-click validation, got %d %s", rec.Code, rec.Body.String())
	}
}
