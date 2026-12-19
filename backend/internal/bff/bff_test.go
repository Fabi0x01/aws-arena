package bff

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/controltower"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/orgs"
	"github.com/Fabi0x01/aws-arena/backend/internal/registry"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestBFFMultiAccountGovernanceAndSwitchBack(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "bff-m2.db"))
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
	stsSvc := sts.NewService(d, iamStore, eval)
	ec2Store := ec2cp.NewStore(d)
	orgsStore := orgs.NewStore(d)
	orgsSvc := orgs.NewService(orgsStore, eval)
	ctSvc := controltower.NewService(d, orgsSvc, ec2Store)
	sess, _ := sm.StartSession(context.Background(), arena.StartSessionRequest{AccountID: "111111111111", Regions: []string{"us-east-1"}})
	caller, _ := stsSvc.SeedPrincipal(context.Background(), sess.ID, "111111111111", sess.StartingPrincipalARN, false)

	h := New(Deps{
		Sessions: sm, Registry: reg, IAMStore: iamStore, STS: stsSvc, EC2Store: ec2Store,
		Orgs: orgsSvc, ControlTower: ctSvc,
		DefaultCaller: func(string) *sts.CallerIdentity { return caller },
	})

	// Setup Landing Zone via BFF.
	lzReq := httptest.NewRequest(http.MethodPost, "/api/console/controltower/landing-zone", nil)
	lzReq.Host = sess.ID + ".console.localhost:8080"
	lzRec := httptest.NewRecorder()
	h.ServeHTTP(lzRec, lzReq)
	if lzRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 landing zone, got %d: %s", lzRec.Code, lzRec.Body.String())
	}

	// Organizations overview includes core accounts & OUs.
	orgReq := httptest.NewRequest(http.MethodGet, "/api/console/organizations/overview", nil)
	orgReq.Host = sess.ID + ".console.localhost:8080"
	orgRec := httptest.NewRecorder()
	h.ServeHTTP(orgRec, orgReq)
	if orgRec.Code != http.StatusOK || !strings.Contains(orgRec.Body.String(), "Security") || !strings.Contains(orgRec.Body.String(), "Log Archive") {
		t.Fatalf("expected Security OU & Log Archive in org overview, got %d: %s", orgRec.Code, orgRec.Body.String())
	}

	// Switch-back clears cookie.
	sbReq := httptest.NewRequest(http.MethodPost, "/api/console/switch-back", nil)
	sbReq.Host = sess.ID + ".console.localhost:8080"
	sbRec := httptest.NewRecorder()
	h.ServeHTTP(sbRec, sbReq)
	if sbRec.Code != http.StatusOK || len(sbRec.Result().Cookies()) == 0 {
		t.Fatalf("expected switch-back 200 clearing cookie, got %d", sbRec.Code)
	}
}

func TestBFFProxyRequiresActionAndValidatesPath(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "bffp.db"))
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
	sess, _ := sm.StartSession(context.Background(), arena.StartSessionRequest{AccountID: "111111111111", Regions: []string{"us-east-1"}})
	caller, _ := stsSvc.SeedPrincipal(context.Background(), sess.ID, "111111111111", sess.StartingPrincipalARN, false)
	gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, d, nil)
	h := New(Deps{Sessions: sm, Registry: reg, IAMStore: iamStore, STS: stsSvc, EC2Store: ec2cp.NewStore(d), Gateway: gw, DefaultCaller: func(string) *sts.CallerIdentity { return caller }})

	// Empty action must return 400.
	req := httptest.NewRequest(http.MethodPost, "/api/console/proxy", strings.NewReader(`{"service":"s3","action":"","path":"/"}`))
	req.Host = sess.ID + ".console.localhost:8080"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty action, got %d: %s", rec.Code, rec.Body.String())
	}

	// Unsupported action must return 501.
	req2 := httptest.NewRequest(http.MethodPost, "/api/console/proxy", strings.NewReader(`{"service":"lambda","action":"CreateFunction","path":"/"}`))
	req2.Host = sess.ID + ".console.localhost:8080"
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusNotImplemented {
		t.Fatalf("expected 501 for unsupported op, got %d: %s", rec2.Code, rec2.Body.String())
	}

	// Malformed URL path must return 400 (no panic).
	req3 := httptest.NewRequest(http.MethodPost, "/api/console/proxy", strings.NewReader(`{"service":"s3","action":"ListBuckets","path":"://bad"}`))
	req3.Host = sess.ID + ".console.localhost:8080"
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for malformed path, got %d: %s", rec3.Code, rec3.Body.String())
	}
}

func setupTestBFF(t *testing.T) (*Handler, *arena.Session, *iam.Store, *iam.Evaluator, *sts.Service) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "bff.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })

	fake := dockerctl.NewFakeClient()
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("CA")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AK\naws_secret_access_key = SK\n")
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(d, fake, emu, nil)
	reg, err := registry.Load(filepath.Join("..", "..", "..", "registry", "capabilities.yaml"))
	if err != nil {
		t.Fatalf("registry.Load: %v", err)
	}
	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	stsSvc := sts.NewService(d, iamStore, eval)
	ec2Store := ec2cp.NewStore(d)

	sess, err := sm.StartSession(context.Background(), arena.StartSessionRequest{AccountID: "111111111111", Regions: []string{"us-east-1"}})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	_, _ = iamStore.CreateRole(context.Background(), sess.ID, "111111111111", "ArenaAdmin", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"AWS": "*"}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
	})
	_ = iamStore.PutInlinePolicy(context.Background(), sess.ID, "arn:aws:iam::111111111111:role/ArenaAdmin", "Admin", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sess.ID)
	caller, _ := stsSvc.SeedPrincipal(context.Background(), sess.ID, "111111111111", sess.StartingPrincipalARN, false)

	h := New(Deps{
		Sessions: sm,
		Registry: reg,
		IAMStore: iamStore,
		STS:      stsSvc,
		EC2Store: ec2Store,
		DefaultCaller: func(string) *sts.CallerIdentity {
			return caller
		},
	})
	return h, sess, iamStore, eval, stsSvc
}

func TestBFFStaleSessionReturns410Gone(t *testing.T) {
	h, _, _, _, _ := setupTestBFF(t)
	req := httptest.NewRequest(http.MethodGet, "/api/console/home", nil)
	req.Host = "old-session-99.console.localhost:8080"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusGone || !strings.Contains(rec.Body.String(), `"session_expired"`) {
		t.Fatalf("expected 410 session_expired, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestBFFHomeAggregatesInParallelAndSwitchRoleUsesRealSTS(t *testing.T) {
	h, sess, iamStore, eval, _ := setupTestBFF(t)

	// /home returns counts for all 6 M1 services.
	req := httptest.NewRequest(http.MethodGet, "/api/console/home", nil)
	req.Host = sess.ID + ".console.localhost:8080"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 /home, got %d: %s", rec.Code, rec.Body.String())
	}
	var home map[string]int
	if err := json.Unmarshal(rec.Body.Bytes(), &home); err != nil {
		t.Fatalf("unmarshal /home: %v", err)
	}
	for _, k := range []string{"iam", "vpc", "ec2", "ebs", "s3", "kms"} {
		if _, ok := home[k]; !ok {
			t.Errorf("expected key %q in /home response: %+v", k, home)
		}
	}

	// SwitchRole with denied trust policy -> 403.
	deniedRole, _ := iamStore.CreateRole(context.Background(), sess.ID, "111111111111", "LockedRole", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"AWS": "arn:aws:iam::999999999999:root"},
			Action:    iam.StringOrSlice{"sts:AssumeRole"},
		}},
	})
	eval.Invalidate(sess.ID)
	badReq := httptest.NewRequest(http.MethodPost, "/api/console/switch-role", strings.NewReader(`{"role_arn":"`+deniedRole+`","session_name":"try1"}`))
	badReq.Host = sess.ID + ".console.localhost:8080"
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for denied AssumeRole, got %d: %s", badRec.Code, badRec.Body.String())
	}

	// SwitchRole with valid trust policy -> 200 + updated cookie.
	goodRole, _ := iamStore.CreateRole(context.Background(), sess.ID, "111111111111", "ReadRole", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"AWS": sess.StartingPrincipalARN},
			Action:    iam.StringOrSlice{"sts:AssumeRole"},
		}},
	})
	eval.Invalidate(sess.ID)
	okReq := httptest.NewRequest(http.MethodPost, "/api/console/switch-role", strings.NewReader(`{"role_arn":"`+goodRole+`","session_name":"reader"}`))
	okReq.Host = sess.ID + ".console.localhost:8080"
	okRec := httptest.NewRecorder()
	h.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK || !strings.Contains(okRec.Body.String(), "assumed-role/ReadRole/reader") {
		t.Fatalf("expected 200 assumed-role/ReadRole/reader, got %d: %s", okRec.Code, okRec.Body.String())
	}
	if len(okRec.Result().Cookies()) == 0 {
		t.Fatalf("expected HttpOnly console session cookie set")
	}
}
