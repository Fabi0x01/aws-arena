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
	"github.com/Fabi0x01/aws-arena/backend/internal/ssm"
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
	iamSvc := iam.NewService(iamStore, eval)
	stsSvc := sts.NewService(d, iamStore, eval)
	ec2Store := ec2cp.NewStore(d)
	orgsStore := orgs.NewStore(d)
	orgsSvc := orgs.NewService(orgsStore, eval)
	ctSvc := controltower.NewService(d, orgsSvc, ec2Store)
	sess, _ := sm.StartSession(context.Background(), arena.StartSessionRequest{AccountID: "111111111111", Regions: []string{"us-east-1", "us-west-2"}})
	_, _ = iamStore.CreateRole(context.Background(), sess.ID, "111111111111", "ArenaAdmin", iam.PolicyDoc{})
	_ = iamStore.PutInlinePolicy(context.Background(), sess.ID, sess.StartingPrincipalARN, "Admin", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sess.ID)
	caller, _ := stsSvc.SeedPrincipal(context.Background(), sess.ID, "111111111111", sess.StartingPrincipalARN, false)
	gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, d, map[string]gateway.ServiceHandler{
		"organizations": orgsSvc,
		"controltower":  ctSvc,
	})

	h := New(Deps{
		Sessions: sm, Registry: reg, IAMStore: iamStore, STS: stsSvc, EC2Store: ec2Store,
		Orgs: orgsSvc, ControlTower: ctSvc, Gateway: gw,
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
	sess, _ := sm.StartSession(context.Background(), arena.StartSessionRequest{AccountID: "111111111111", Regions: []string{"us-east-1", "us-west-2"}})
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
	req2 := httptest.NewRequest(http.MethodPost, "/api/console/proxy", strings.NewReader(`{"service":"eks","action":"CreateCluster","path":"/"}`))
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

type bffHandlerFunc func(http.ResponseWriter, *http.Request, *gateway.ParsedRequest, *sts.CallerIdentity) bool

func (f bffHandlerFunc) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, c *sts.CallerIdentity) bool {
	return f(w, r, p, c)
}

func TestBFFSwitchRoleForwardsASIATokenAndRoutesViaGateway(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "bff-asia.db"))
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
	ec2Store := ec2cp.NewStore(d)
	ctx := context.Background()

	sess, _ := sm.StartSession(ctx, arena.StartSessionRequest{AccountID: "111111111111", Regions: []string{"us-east-1"}})
	_, _ = iamStore.CreateRole(ctx, sess.ID, "111111111111", "ArenaAdmin", iam.PolicyDoc{})
	_ = iamStore.PutInlinePolicy(ctx, sess.ID, sess.StartingPrincipalARN, "Admin", iam.PolicyDoc{
		Version: "2012-10-17", Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	// Member A (222222222222) and Member B (333333333333) trusting only mgmt :root.
	trustMgmt := iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"AWS": "arn:aws:iam::111111111111:root"}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
	}
	allowAll := iam.PolicyDoc{
		Version: "2012-10-17", Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	}
	roleA, _ := iamStore.CreateRole(ctx, sess.ID, "222222222222", "OrganizationAccountAccessRole", trustMgmt)
	_ = iamStore.PutInlinePolicy(ctx, sess.ID, roleA, "Admin", allowAll)
	roleB, _ := iamStore.CreateRole(ctx, sess.ID, "333333333333", "OrganizationAccountAccessRole", trustMgmt)
	_ = iamStore.PutInlinePolicy(ctx, sess.ID, roleB, "Admin", allowAll)
	eval.Invalidate(sess.ID)

	mgmtCaller, _ := stsSvc.SeedPrincipal(ctx, sess.ID, "111111111111", sess.StartingPrincipalARN, false)
	extra := map[string]gateway.ServiceHandler{
		"s3": bffHandlerFunc(func(w http.ResponseWriter, _ *http.Request, _ *gateway.ParsedRequest, c *sts.CallerIdentity) bool {
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte("<ListAllMyBucketsResult><Buckets><Bucket><Name>acct-" + c.AccountID + "</Name></Bucket></Buckets></ListAllMyBucketsResult>"))
			return true
		}),
		"kms": bffHandlerFunc(func(w http.ResponseWriter, _ *http.Request, _ *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Keys":[{"KeyId":"k-1"}]}`))
			return true
		}),
	}
	gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, d, extra)
	h := New(Deps{
		Sessions: sm, Registry: reg, IAMStore: iamStore, STS: stsSvc, EC2Store: ec2Store, Gateway: gw,
		DefaultCaller: func(string) *sts.CallerIdentity { return mgmtCaller },
	})

	// 1. Switch to Member A through Gateway.
	swA := httptest.NewRequest(http.MethodPost, "/api/console/switch-role", strings.NewReader(`{"role_arn":"`+roleA+`","session_name":"sa"}`))
	swA.Host = sess.ID + ".console.localhost:8080"
	swARec := httptest.NewRecorder()
	h.ServeHTTP(swARec, swA)
	if swARec.Code != http.StatusOK || len(swARec.Result().Cookies()) == 0 {
		t.Fatalf("switch-role to A failed: %d %s", swARec.Code, swARec.Body.String())
	}
	cookieA := swARec.Result().Cookies()[0]

	// 2. S3, KMS, Home, and Proxy must all succeed with ASIA token.
	for _, tc := range []struct {
		method, path, body, want string
	}{
		{http.MethodGet, "/api/console/s3/buckets", "", "acct-222222222222"},
		{http.MethodGet, "/api/console/kms/keys", "", "k-1"},
		{http.MethodGet, "/api/console/home", "", `"s3":1`},
		{http.MethodPost, "/api/console/proxy", `{"service":"s3","action":"ListBuckets","method":"GET","path":"/"}`, "acct-222222222222"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Host = sess.ID + ".console.localhost:8080"
		req.AddCookie(cookieA)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), tc.want) {
			t.Fatalf("%s %s with ASIA cookie failed: code=%d body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 3. Switch directly from Member A to Member B with from_management=true.
	swB := httptest.NewRequest(http.MethodPost, "/api/console/switch-role", strings.NewReader(`{"role_arn":"`+roleB+`","session_name":"sb","from_management":true}`))
	swB.Host = sess.ID + ".console.localhost:8080"
	swB.AddCookie(cookieA)
	swBRec := httptest.NewRecorder()
	h.ServeHTTP(swBRec, swB)
	if swBRec.Code != http.StatusOK || !strings.Contains(swBRec.Body.String(), `"account_id":"333333333333"`) {
		t.Fatalf("expected from_management switch A->B to succeed, got %d: %s", swBRec.Code, swBRec.Body.String())
	}

	// 4. Switch-role denied by SCP on Gateway returns 403.
	denyAssume := iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Deny", Action: iam.StringOrSlice{"sts:AssumeRole"}, Resource: iam.StringOrSlice{"*"}}},
	}
	gw.SetSCPLookup(func(context.Context, string, string) (string, [][]iam.PolicyDoc, error) {
		return "111111111111", [][]iam.PolicyDoc{{allowAll, denyAssume}}, nil
	})
	swDeny := httptest.NewRequest(http.MethodPost, "/api/console/switch-role", strings.NewReader(`{"role_arn":"`+roleB+`","session_name":"deny"}`))
	swDeny.Host = sess.ID + ".console.localhost:8080"
	swDeny.AddCookie(cookieA)
	swDenyRec := httptest.NewRecorder()
	h.ServeHTTP(swDenyRec, swDeny)
	if swDenyRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when SCP blocks sts:AssumeRole, got %d: %s", swDenyRec.Code, swDenyRec.Body.String())
	}
}

func TestBFFEnrichedOverviewsAndProxyAliases(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "bff-enrich.db"))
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
	sess, _ := sm.StartSession(context.Background(), arena.StartSessionRequest{AccountID: "111111111111", Regions: []string{"us-east-1", "us-west-2"}})
	caller, _ := stsSvc.SeedPrincipal(context.Background(), sess.ID, "111111111111", sess.StartingPrincipalARN, false)
	iamSvc := iam.NewService(iamStore, eval)
	_, _ = iamStore.CreateRole(context.Background(), sess.ID, "111111111111", "ArenaAdmin", iam.PolicyDoc{})
	_ = iamStore.PutInlinePolicy(context.Background(), sess.ID, sess.StartingPrincipalARN, "Admin", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sess.ID)
	ec2Svc := ec2cp.NewService(ec2Store, iamStore, eval, nil)
	noopH := bffHandlerFunc(func(w http.ResponseWriter, _ *http.Request, _ *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
		return true
	})
	gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, d, map[string]gateway.ServiceHandler{
		"ec2":                  ec2Svc,
		"lambda":               noopH,
		"elasticloadbalancing": noopH,
		"ecr":                  noopH,
		"ecs":                  noopH,
		"eks":                  noopH,
		"s3":                   noopH,
	})
	h := New(Deps{
		Sessions: sm, Registry: reg, IAMStore: iamStore, STS: stsSvc, EC2Store: ec2Store, Gateway: gw,
		DefaultCaller: func(string) *sts.CallerIdentity { return caller },
	})
	ctx := context.Background()

	// Seed IAM group & instance profile
	_, _ = iamStore.CreateGroup(ctx, sess.ID, sess.AccountID, "engineers")
	_, _ = iamStore.CreateInstanceProfile(ctx, sess.ID, sess.AccountID, "ec2-prof")

	req := httptest.NewRequest(http.MethodGet, "/api/console/iam/overview", nil)
	req.Host = sess.ID + ".console.localhost:8080"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("iam overview failed: %d %s", rec.Code, rec.Body.String())
	}
	for _, field := range []string{`"groups"`, `"instance_profiles"`, `"users"`, `"roles"`, `"policies"`} {
		if !strings.Contains(rec.Body.String(), field) {
			t.Fatalf("expected iam overview to include %s, got: %s", field, rec.Body.String())
		}
	}

	vreq := httptest.NewRequest(http.MethodGet, "/api/console/vpc/overview", nil)
	vreq.Host = sess.ID + ".console.localhost:8080"
	vrec := httptest.NewRecorder()
	h.ServeHTTP(vrec, vreq)
	if vrec.Code != http.StatusOK {
		t.Fatalf("vpc overview failed: %d %s", vrec.Code, vrec.Body.String())
	}
	for _, field := range []string{`"internet_gateways"`, `"nat_gateways"`, `"elastic_ips"`, `"vpc_peerings"`} {
		if !strings.Contains(vrec.Body.String(), field) {
			t.Fatalf("expected vpc overview to include %s, got: %s", field, vrec.Body.String())
		}
	}

	if got := mapSigV4Service("apigatewayv2"); got != "apigateway" {
		t.Fatalf("expected apigatewayv2->apigateway, got %s", got)
	}
	if got := mapSigV4Service("elbv2"); got != "elasticloadbalancing" {
		t.Fatalf("expected elbv2->elasticloadbalancing, got %s", got)
	}
	if got := mapSigV4Service("vpce"); got != "ec2" {
		t.Fatalf("expected vpce->ec2, got %s", got)
	}
	if _, err := escapeS3Key("../other-bucket/secret"); err == nil {
		t.Fatalf("expected escapeS3Key to reject .. path traversal")
	}
	if vals := extractAllXMLValues("<ListTopicsResult/>", "TopicArn"); vals == nil {
		t.Fatalf("expected non-nil empty slice from extractAllXMLValues")
	}
	blks := parseXMLBlocks("<Contents><Key>a&amp;b.txt</Key></Contents>", "Contents", []string{"Key"})
	if len(blks) != 1 || blks[0]["Key"] != "a&b.txt" {
		t.Fatalf("expected HTML-unescaped XML key a&b.txt, got %+v", blks)
	}
}

func TestBFFMultiRegionAndSearch(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "bff-m6.db"))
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
	sess, _ := sm.StartSession(context.Background(), arena.StartSessionRequest{AccountID: "111111111111", Regions: []string{"us-east-1", "us-west-2"}})
	caller, _ := stsSvc.SeedPrincipal(context.Background(), sess.ID, "111111111111", sess.StartingPrincipalARN, false)
	_, _ = iamStore.CreateRole(context.Background(), sess.ID, "111111111111", "SearchMeRole", iam.PolicyDoc{})
	_, _ = iamStore.CreateRole(context.Background(), sess.ID, "222222222222", "OtherAcctRole", iam.PolicyDoc{})

	_ = ec2Store.Put(context.Background(), sess.ID, "111111111111", "us-east-1", "vpc", "vpc-east1", ec2cp.VPC{
		ID: "vpc-east1", AccountID: "111111111111", Region: "us-east-1", CidrBlock: "10.1.0.0/16", State: "available", Tags: map[string]string{"Name": "EastVPC"},
	})
	_ = ec2Store.Put(context.Background(), sess.ID, "111111111111", "us-west-2", "vpc", "vpc-west2", ec2cp.VPC{
		ID: "vpc-west2", AccountID: "111111111111", Region: "us-west-2", CidrBlock: "10.2.0.0/16", State: "available", Tags: map[string]string{"Name": "WestVPC"},
	})
	_ = ec2Store.Put(context.Background(), sess.ID, "222222222222", "us-east-1", "vpc", "vpc-other", ec2cp.VPC{
		ID: "vpc-other", AccountID: "222222222222", Region: "us-east-1", CidrBlock: "10.9.0.0/16", State: "available", Tags: map[string]string{"Name": "EastOther"},
	})

	iamSvc := iam.NewService(iamStore, eval)
	_, _ = iamStore.CreateRole(context.Background(), sess.ID, "111111111111", "ArenaAdmin", iam.PolicyDoc{})
	_ = iamStore.PutInlinePolicy(context.Background(), sess.ID, sess.StartingPrincipalARN, "Admin", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sess.ID)
	ec2Svc := ec2cp.NewService(ec2Store, iamStore, eval, nil)
	noopH := bffHandlerFunc(func(w http.ResponseWriter, _ *http.Request, _ *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
		return true
	})
	gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, d, map[string]gateway.ServiceHandler{
		"ec2":                  ec2Svc,
		"lambda":               noopH,
		"elasticloadbalancing": noopH,
		"ecr":                  noopH,
		"ecs":                  noopH,
		"eks":                  noopH,
		"s3":                   noopH,
	})
	h := New(Deps{
		Sessions: sm, Registry: reg, IAMStore: iamStore, STS: stsSvc, EC2Store: ec2Store, Gateway: gw,
		DefaultCaller: func(string) *sts.CallerIdentity { return caller },
	})

	// resolveRegion rejects invalid, overly long, or undeclared regions, and accepts declared session regions.
	if got := h.resolveRegion(httptest.NewRequest(http.MethodGet, "/?region=../evil", nil), sess); got != "us-east-1" {
		t.Fatalf("expected invalid region fallback to us-east-1, got %s", got)
	}
	if got := h.resolveRegion(httptest.NewRequest(http.MethodGet, "/?region=us-east-1-"+strings.Repeat("a", 40), nil), sess); got != "us-east-1" {
		t.Fatalf("expected overlong region fallback to us-east-1, got %s", got)
	}
	if got := h.resolveRegion(httptest.NewRequest(http.MethodGet, "/?region=eu-west-1", nil), sess); got != "us-east-1" {
		t.Fatalf("expected undeclared region eu-west-1 fallback to us-east-1, got %s", got)
	}
	if got := h.resolveRegion(httptest.NewRequest(http.MethodGet, "/?region=us-west-2", nil), sess); got != "us-west-2" {
		t.Fatalf("expected declared region us-west-2, got %s", got)
	}

	// Overlong search query must return 400.
	longReq := httptest.NewRequest(http.MethodGet, "/api/console/search?q="+strings.Repeat("a", 260), nil)
	longReq.Host = sess.ID + ".console.localhost:8080"
	longRec := httptest.NewRecorder()
	h.ServeHTTP(longRec, longReq)
	if longRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for overlong search query, got %d", longRec.Code)
	}

	// Peering connections and empty-VPC NAT gateways must not leak across regions.
	_ = ec2Store.Put(context.Background(), sess.ID, "111111111111", "us-east-1", "nat", "nat-novpc", ec2cp.NatGateway{
		ID: "nat-novpc", VpcID: "", State: "available",
	})
	_ = ec2Store.Put(context.Background(), sess.ID, "111111111111", "us-east-1", "peering", "pcx-east1", ec2cp.VpcPeering{
		ID: "pcx-east1", RequesterVpcID: "vpc-east1", AccepterVpcID: "vpc-east9", Status: "active",
	})

	// VPC overview filters strictly by region.
	reqEast := httptest.NewRequest(http.MethodGet, "/api/console/vpc/overview?region=us-east-1", nil)
	reqEast.Host = sess.ID + ".console.localhost:8080"
	recEast := httptest.NewRecorder()
	h.ServeHTTP(recEast, reqEast)
	if !strings.Contains(recEast.Body.String(), "vpc-east1") || strings.Contains(recEast.Body.String(), "vpc-west2") || strings.Contains(recEast.Body.String(), "vpc-other") || !strings.Contains(recEast.Body.String(), "pcx-east1") || strings.Contains(recEast.Body.String(), "nat-novpc") {
		t.Fatalf("unexpected us-east-1 vpc overview: %s", recEast.Body.String())
	}

	reqWest := httptest.NewRequest(http.MethodGet, "/api/console/vpc/overview?region=us-west-2", nil)
	reqWest.Host = sess.ID + ".console.localhost:8080"
	recWest := httptest.NewRecorder()
	h.ServeHTTP(recWest, reqWest)
	if !strings.Contains(recWest.Body.String(), "vpc-west2") || strings.Contains(recWest.Body.String(), "vpc-east1") || strings.Contains(recWest.Body.String(), "pcx-east1") || strings.Contains(recWest.Body.String(), "nat-novpc") {
		t.Fatalf("unexpected us-west-2 vpc overview: %s", recWest.Body.String())
	}

	// Explicit undeclared region on /api/console/proxy must return 400 InvalidRegion.
	badProxyReq := httptest.NewRequest(http.MethodPost, "/api/console/proxy", strings.NewReader(`{"service":"ec2","action":"DescribeVpcs","region":"eu-west-1","path":"/"}`))
	badProxyReq.Host = sess.ID + ".console.localhost:8080"
	badProxyRec := httptest.NewRecorder()
	h.ServeHTTP(badProxyRec, badProxyReq)
	if badProxyRec.Code != http.StatusBadRequest || !strings.Contains(badProxyRec.Body.String(), "InvalidRegion") {
		t.Fatalf("expected 400 InvalidRegion for undeclared proxy region, got %d: %s", badProxyRec.Code, badProxyRec.Body.String())
	}

	// Search returns active-account regional VPC + global IAM role, never other accounts.
	sReq := httptest.NewRequest(http.MethodGet, "/api/console/search?q=east&region=us-east-1", nil)
	sReq.Host = sess.ID + ".console.localhost:8080"
	sRec := httptest.NewRecorder()
	h.ServeHTTP(sRec, sReq)
	if !strings.Contains(sRec.Body.String(), "vpc-east1") || strings.Contains(sRec.Body.String(), "vpc-other") || strings.Contains(sRec.Body.String(), "vpc-west2") {
		t.Fatalf("unexpected search response for 'east': %s", sRec.Body.String())
	}

	rReq := httptest.NewRequest(http.MethodGet, "/api/console/search?q=role&region=us-west-2", nil)
	rReq.Host = sess.ID + ".console.localhost:8080"
	rRec := httptest.NewRecorder()
	h.ServeHTTP(rRec, rReq)
	if !strings.Contains(rRec.Body.String(), "SearchMeRole") || strings.Contains(rRec.Body.String(), "OtherAcctRole") {
		t.Fatalf("unexpected search response for 'role': %s", rRec.Body.String())
	}

	// Empty query returns empty list.
	eReq := httptest.NewRequest(http.MethodGet, "/api/console/search?q=", nil)
	eReq.Host = sess.ID + ".console.localhost:8080"
	eRec := httptest.NewRecorder()
	h.ServeHTTP(eRec, eReq)
	if !strings.Contains(eRec.Body.String(), `"items":[]`) {
		t.Fatalf("expected empty items for empty query, got %s", eRec.Body.String())
	}
}

func TestM7BFFEndpoints(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "bff-m7.db"))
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
	ec2Store := ec2cp.NewStore(d)
	ctx := context.Background()

	sess, _ := sm.StartSession(ctx, arena.StartSessionRequest{AccountID: "111111111111", Regions: []string{"us-east-1", "us-west-2"}})
	_, _ = iamStore.CreateRole(ctx, sess.ID, "111111111111", "ArenaAdmin", iam.PolicyDoc{})
	_ = iamStore.PutInlinePolicy(ctx, sess.ID, sess.StartingPrincipalARN, "Admin", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sess.ID)
	caller, _ := stsSvc.SeedPrincipal(ctx, sess.ID, "111111111111", sess.StartingPrincipalARN, false)

	// Seed regional flow logs, key pairs, and custom AMIs.
	_ = ec2Store.Put(ctx, sess.ID, "111111111111", "us-east-1", "flowlog", "fl-east1", ec2cp.FlowLog{
		ID: "fl-east1", AccountID: "111111111111", Region: "us-east-1", ResourceID: "vpc-1", TrafficType: "ALL", Status: "ACTIVE",
	})
	_ = ec2Store.Put(ctx, sess.ID, "111111111111", "us-west-2", "flowlog", "fl-west2", ec2cp.FlowLog{
		ID: "fl-west2", AccountID: "111111111111", Region: "us-west-2", ResourceID: "vpc-2", TrafficType: "ALL", Status: "ACTIVE",
	})
	_ = ec2Store.Put(ctx, sess.ID, "111111111111", "us-east-1", "keypair", "key-east1", ec2cp.KeyPair{
		ID: "key-east1", AccountID: "111111111111", Region: "us-east-1", Name: "kp-east", KeyType: "rsa",
	})
	_ = ec2Store.Put(ctx, sess.ID, "111111111111", "us-east-1", "image", "ami-custom1", ec2cp.Image{
		ID: "ami-custom1", AccountID: "111111111111", Region: "us-east-1", Name: "custom-east", State: "available", OwnerID: "111111111111",
	})

	var sawContentMD5 bool
	extra := map[string]gateway.ServiceHandler{
		"ec2": ec2cp.NewService(ec2Store, iamStore, eval, nil),
		"s3": bffHandlerFunc(func(w http.ResponseWriter, r *http.Request, _ *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
			q := r.URL.Query()
			if r.Method == http.MethodPut && q.Has("cors") {
				if r.Header.Get("Content-MD5") != "" {
					sawContentMD5 = true
				}
				w.WriteHeader(http.StatusOK)
				return true
			}
			if r.Method == http.MethodHead {
				w.Header().Set("Content-Type", "text/plain")
				w.Header().Set("Content-Length", "5")
				w.Header().Set("ETag", `"abc"`)
				w.WriteHeader(http.StatusOK)
				return true
			}
			w.Header().Set("Content-Type", "application/xml")
			switch {
			case q.Has("versioning"):
				_, _ = w.Write([]byte(`<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>`))
			case q.Has("versions"):
				_, _ = w.Write([]byte(`<ListVersionsResult><Version><Key>logs/app.txt</Key><VersionId>v1</VersionId><IsLatest>true</IsLatest><Size>5</Size></Version></ListVersionsResult>`))
			case q.Has("encryption"):
				_, _ = w.Write([]byte(`<ServerSideEncryptionConfiguration><Rule><ApplyServerSideEncryptionByDefault><SSEAlgorithm>AES256</SSEAlgorithm></ApplyServerSideEncryptionByDefault></Rule></ServerSideEncryptionConfiguration>`))
			case q.Has("publicAccessBlock"):
				_, _ = w.Write([]byte(`<PublicAccessBlockConfiguration><BlockPublicAcls>true</BlockPublicAcls></PublicAccessBlockConfiguration>`))
			case q.Has("cors"):
				_, _ = w.Write([]byte(`<CORSConfiguration/>`))
			case q.Has("lifecycle"):
				_, _ = w.Write([]byte(`<LifecycleConfiguration/>`))
			case q.Has("tagging"):
				_, _ = w.Write([]byte(`<Tagging><TagSet><Tag><Key>Env</Key><Value>Dev</Value></Tag></TagSet></Tagging>`))
			default:
				w.WriteHeader(http.StatusOK)
			}
			return true
		}),
		"kms": bffHandlerFunc(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
			w.Header().Set("Content-Type", "application/json")
			switch p.Operation {
			case "ListKeys":
				_, _ = w.Write([]byte(`{"Keys":[{"KeyId":"k-m7"}]}`))
			case "ListAliases":
				_, _ = w.Write([]byte(`{"Aliases":[{"AliasName":"alias/m7","TargetKeyId":"k-m7"}]}`))
			case "DescribeKey":
				_, _ = w.Write([]byte(`{"KeyMetadata":{"KeyId":"k-m7","KeyState":"Enabled"}}`))
			case "GetKeyPolicy":
				_, _ = w.Write([]byte(`{"Policy":"{\"Version\":\"2012-10-17\",\"Statement\":[]}"}`))
			case "GetKeyRotationStatus":
				_, _ = w.Write([]byte(`{"KeyRotationEnabled":true}`))
			case "ListGrants":
				_, _ = w.Write([]byte(`{"Grants":[{"GrantId":"g-1"}]}`))
			case "ListResourceTags":
				_, _ = w.Write([]byte(`{"Tags":[{"TagKey":"Env","TagValue":"Dev"}]}`))
			default:
				_, _ = w.Write([]byte(`{}`))
			}
			return true
		}),
	}
	gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, d, extra)
	h := New(Deps{
		Sessions: sm, Registry: reg, IAMStore: iamStore, STS: stsSvc, EC2Store: ec2Store, Gateway: gw,
		DefaultCaller: func(string) *sts.CallerIdentity { return caller },
	})

	do := func(method, target, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.Host = sess.ID + ".console.localhost:8080"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. vpc/overview returns flow_logs filtered by region.
	vRec := do(http.MethodGet, "/api/console/vpc/overview?region=us-east-1", "")
	if vRec.Code != 200 || !strings.Contains(vRec.Body.String(), "fl-east1") || strings.Contains(vRec.Body.String(), "fl-west2") {
		t.Fatalf("unexpected vpc/overview flow_logs: %d %s", vRec.Code, vRec.Body.String())
	}

	// 2. ec2/instances returns key_pairs, built-in + custom images, and availability_zones.
	eRec := do(http.MethodGet, "/api/console/ec2/instances?region=us-east-1", "")
	if eRec.Code != 200 || !strings.Contains(eRec.Body.String(), "kp-east") || !strings.Contains(eRec.Body.String(), "ami-arena-al2023") || !strings.Contains(eRec.Body.String(), "ami-custom1") || !strings.Contains(eRec.Body.String(), "us-east-1a") {
		t.Fatalf("unexpected ec2/instances response: %d %s", eRec.Code, eRec.Body.String())
	}

	// 3. Presign validation + clamping + VerifySigV4 round-trip.
	if rec := do(http.MethodPost, "/api/console/s3/buckets/my-bkt/presign", `{"key":""}`); rec.Code != 400 {
		t.Fatalf("expected 400 for empty presign key, got %d", rec.Code)
	}
	if rec := do(http.MethodPost, "/api/console/s3/buckets/my-bkt/presign", `{"key":"../escape"}`); rec.Code != 400 {
		t.Fatalf("expected 400 for traversal presign key, got %d", rec.Code)
	}
	for _, tc := range []struct {
		in, want int
	}{{0, 3600}, {10, 60}, {999999, 604800}} {
		rec := do(http.MethodPost, "/api/console/s3/buckets/my-bkt/presign", `{"key":"logs/app.txt","expires_in":`+itoa(tc.in)+`}`)
		if rec.Code != 200 {
			t.Fatalf("presign %d failed: %d %s", tc.in, rec.Code, rec.Body.String())
		}
		var out struct {
			URL       string `json:"url"`
			ExpiresIn int    `json:"expires_in"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal presign: %v", err)
		}
		if out.ExpiresIn != tc.want {
			t.Fatalf("expected expires_in %d clamped to %d, got %d", tc.in, tc.want, out.ExpiresIn)
		}
		if err := gateway.VerifySigV4(httptest.NewRequest(http.MethodGet, out.URL, nil), nil, caller); err != nil {
			t.Fatalf("presigned URL failed VerifySigV4: %v", err)
		}
	}

	// Presign with temporary ASIA credentials includes X-Amz-Security-Token and verifies.
	asiaCaller := &sts.CallerIdentity{
		SessionID: sess.ID, AccountID: "111111111111", PrincipalARN: sess.StartingPrincipalARN,
		AccessKeyID: "ASIATEST123456", SecretAccessKey: "SECRETASIA", SessionToken: "TOKASIA",
	}
	hAsia := New(Deps{
		Sessions: sm, Registry: reg, IAMStore: iamStore, STS: stsSvc, EC2Store: ec2Store, Gateway: gw,
		DefaultCaller: func(string) *sts.CallerIdentity { return asiaCaller },
	})
	asiaReq := httptest.NewRequest(http.MethodPost, "/api/console/s3/buckets/my-bkt/presign", strings.NewReader(`{"key":"logs/app.txt","expires_in":120}`))
	asiaReq.Host = sess.ID + ".console.localhost:8080"
	asiaRec := httptest.NewRecorder()
	hAsia.ServeHTTP(asiaRec, asiaReq)
	if asiaRec.Code != http.StatusOK {
		t.Fatalf("ASIA presign failed: %d %s", asiaRec.Code, asiaRec.Body.String())
	}
	var asiaOut struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(asiaRec.Body.Bytes(), &asiaOut); err != nil {
		t.Fatalf("unmarshal ASIA presign: %v", err)
	}
	if !strings.Contains(asiaOut.URL, "X-Amz-Security-Token=TOKASIA") {
		t.Fatalf("expected X-Amz-Security-Token in ASIA presigned URL, got %s", asiaOut.URL)
	}
	if err := gateway.VerifySigV4(httptest.NewRequest(http.MethodGet, asiaOut.URL, nil), nil, asiaCaller); err != nil {
		t.Fatalf("ASIA presigned URL failed VerifySigV4: %v", err)
	}
	// Reject "/" key and traversal bucket names.
	if rec := do(http.MethodPost, "/api/console/s3/buckets/my-bkt/presign", `{"key":"/"}`); rec.Code != 400 {
		t.Fatalf("expected 400 for '/' presign key, got %d", rec.Code)
	}
	// Case-insensitive PUT Content-MD5 computation.
	sawContentMD5 = false
	lpRec := do(http.MethodPost, "/api/console/proxy", `{"service":"s3","action":"PutBucketCors","method":"put","path":"/my-bkt?cors","headers":{"Content-Type":"application/xml"},"body":"<CORSConfiguration/>"}`)
	if lpRec.Code != 200 || !sawContentMD5 {
		t.Fatalf("expected lowercase put proxy to compute Content-MD5, code=%d sawMD5=%v", lpRec.Code, sawContentMD5)
	}

	// 4. S3 config, versions, and object/meta.
	if cRec := do(http.MethodGet, "/api/console/s3/buckets/my-bkt/config", ""); cRec.Code != 200 || !strings.Contains(cRec.Body.String(), "Enabled") || !strings.Contains(cRec.Body.String(), "AES256") || !strings.Contains(cRec.Body.String(), "BlockPublicAcls") {
		t.Fatalf("unexpected s3 config: %d %s", cRec.Code, cRec.Body.String())
	}
	if verRec := do(http.MethodGet, "/api/console/s3/buckets/my-bkt/versions", ""); verRec.Code != 200 || !strings.Contains(verRec.Body.String(), "logs/app.txt") {
		t.Fatalf("unexpected s3 versions: %d %s", verRec.Code, verRec.Body.String())
	}
	if mRec := do(http.MethodGet, "/api/console/s3/buckets/my-bkt/object/meta?key=logs/app.txt", ""); mRec.Code != 200 || !strings.Contains(mRec.Body.String(), "text/plain") || !strings.Contains(mRec.Body.String(), "Env") {
		t.Fatalf("unexpected s3 object/meta: %d %s", mRec.Code, mRec.Body.String())
	}

	// 5. KMS keys + key detail enrichment.
	if kRec := do(http.MethodGet, "/api/console/kms/keys?region=us-east-1", ""); kRec.Code != 200 || !strings.Contains(kRec.Body.String(), "alias/m7") {
		t.Fatalf("unexpected kms/keys: %d %s", kRec.Code, kRec.Body.String())
	}
	if kdRec := do(http.MethodGet, "/api/console/kms/key?keyId=k-m7&region=us-east-1", ""); kdRec.Code != 200 || !strings.Contains(kdRec.Body.String(), `"rotation_enabled":true`) || !strings.Contains(kdRec.Body.String(), "g-1") || !strings.Contains(kdRec.Body.String(), "alias/m7") {
		t.Fatalf("unexpected kms/key: %d %s", kdRec.Code, kdRec.Body.String())
	}

	// 6. Proxy auto-computes Content-MD5 for S3 PUT XML subresources.
	pRec := do(http.MethodPost, "/api/console/proxy", `{"service":"s3","action":"PutBucketCors","method":"PUT","path":"/my-bkt?cors","headers":{"Content-Type":"application/xml"},"body":"<CORSConfiguration/>"}`)
	if pRec.Code != 200 || !sawContentMD5 {
		t.Fatalf("expected proxy to compute Content-MD5 for S3 PUT ?cors, code=%d sawMD5=%v body=%s", pRec.Code, sawContentMD5, pRec.Body.String())
	}
}

func TestM8BFFEndpoints(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "bff-m8.db"))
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
	ec2Store := ec2cp.NewStore(d)
	ctx := context.Background()

	sess, _ := sm.StartSession(ctx, arena.StartSessionRequest{AccountID: "111111111111", Regions: []string{"us-east-1", "us-west-2"}})
	_, _ = iamStore.CreateRole(ctx, sess.ID, "111111111111", "ArenaAdmin", iam.PolicyDoc{})
	_ = iamStore.PutInlinePolicy(ctx, sess.ID, sess.StartingPrincipalARN, "Admin", iam.PolicyDoc{
		Version: "2012-10-17", Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	polARN, err := iamStore.CreatePolicy(ctx, sess.ID, "111111111111", "M8Pol", iam.PolicyDoc{
		Version: "2012-10-17", Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"s3:GetObject"}, Resource: iam.StringOrSlice{"*"}}},
	})
	if err != nil {
		t.Fatalf("CreatePolicy: %v", err)
	}
	_, _ = iamStore.CreatePolicyVersion(ctx, sess.ID, polARN, iam.PolicyDoc{
		Version: "2012-10-17", Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"s3:*"}, Resource: iam.StringOrSlice{"*"}}},
	}, true)
	_, _ = iamStore.CreateOIDCProvider(ctx, sess.ID, "111111111111", "https://token.actions.githubusercontent.com", []string{"sts.amazonaws.com"}, []string{"aa"})
	_, _ = iamStore.CreateUser(ctx, sess.ID, "111111111111", "alice")
	_ = iamStore.AttachManagedPolicy(ctx, sess.ID, "arn:aws:iam::111111111111:user/alice", polARN)
	eval.Invalidate(sess.ID)

	caller, _ := stsSvc.SeedPrincipal(ctx, sess.ID, "111111111111", sess.StartingPrincipalARN, false)
	ssmSvc := ssm.NewService(d, fake, ec2Store, nil)
	extra := map[string]gateway.ServiceHandler{
		"secretsmanager": bffHandlerFunc(func(w http.ResponseWriter, _ *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
			w.Header().Set("Content-Type", "application/x-amz-json-1.1")
			switch p.Operation {
			case "DescribeSecret":
				_, _ = w.Write([]byte(`{"ARN":"arn:sm:db","Name":"db","Description":"prod"}`))
			case "ListSecretVersionIds":
				_, _ = w.Write([]byte(`{}`))
			case "GetResourcePolicy":
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"__type":"ResourceNotFoundException","message":"no policy"}`))
			}
			return true
		}),
		"ssm": bffHandlerFunc(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, c *sts.CallerIdentity) bool {
			if ssmSvc.HandleAWS(w, r, p, c) {
				return true
			}
			w.Header().Set("Content-Type", "application/x-amz-json-1.1")
			if p.Operation == "GetParameterHistory" {
				_, _ = w.Write([]byte(`{"Parameters":[{"Name":"/m8/k","Value":"v2","Version":2}]}`))
				return true
			}
			if p.Operation == "ListTagsForResource" {
				_, _ = w.Write([]byte(`{}`))
				return true
			}
			return false
		}),
	}
	gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, d, extra)
	h := New(Deps{
		Sessions: sm, Registry: reg, IAMStore: iamStore, STS: stsSvc, EC2Store: ec2Store, SSM: ssmSvc, Gateway: gw,
		DefaultCaller: func(string) *sts.CallerIdentity { return caller },
	})
	do := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = sess.ID + ".console.localhost:8080"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	if rec := do("/api/console/iam/overview"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"oidc_providers"`) || !strings.Contains(rec.Body.String(), `"account_summary"`) {
		t.Fatalf("unexpected iam/overview: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do("/api/console/iam/policy/detail?arn=" + polARN); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"v2"`) || !strings.Contains(rec.Body.String(), `"alice"`) {
		t.Fatalf("unexpected iam/policy/detail: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do("/api/console/secrets/detail?secretId=db&region=us-east-1"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"versions":[]`) || !strings.Contains(rec.Body.String(), `"policy_error":""`) {
		t.Fatalf("unexpected secrets/detail: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do("/api/console/ssm/parameter/history?name=/m8/k&region=us-east-1"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"v2"`) || !strings.Contains(rec.Body.String(), `"tags":[]`) {
		t.Fatalf("unexpected ssm/parameter/history: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do("/api/console/ssm/commands?region=us-east-1"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"commands":[]`) {
		t.Fatalf("unexpected ssm/commands: %d %s", rec.Code, rec.Body.String())
	}

	// Verify Control Tower M8 REST-JSON paths parse to expected operations.
	for path, wantOp := range map[string]string{
		"/update-landing-zone":    "UpdateLandingZone",
		"/reset-landing-zone":     "ResetLandingZone",
		"/update-enabled-control": "UpdateEnabledControl",
	} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
		req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKIA1234/20261219/us-east-1/controltower/aws4_request, SignedHeaders=host, Signature=deadbeef")
		p, err := gateway.ClassifyRequest(req, []byte(`{}`))
		if err != nil || p.Operation != wantOp {
			t.Fatalf("ClassifyRequest(%s) = op=%q err=%v; want %s", path, p.Operation, err, wantOp)
		}
	}
}

func TestM9BFFEndpoints(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "bff_m9.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	reg, err := registry.Load(filepath.Join("..", "..", "..", "registry", "capabilities.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	fake := dockerctl.NewFakeClient()
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("CA")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AK\naws_secret_access_key = SK\n")
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(d, fake, emu, nil)
	sess, err := sm.StartSession(context.Background(), arena.StartSessionRequest{
		AccountID: "111111111111", Regions: []string{"us-east-1"}, StartingPrincipalARN: "arn:aws:iam::111111111111:root",
	})
	if err != nil {
		t.Fatal(err)
	}
	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	iamSvc := iam.NewService(iamStore, eval)
	stsSvc := sts.NewService(d, iamStore, eval)
	caller, _ := stsSvc.SeedPrincipal(context.Background(), sess.ID, sess.AccountID, sess.StartingPrincipalARN, true)
	extra := map[string]gateway.ServiceHandler{
		"lambda": bffHandlerFunc(func(w http.ResponseWriter, _ *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
			w.Header().Set("Content-Type", "application/json")
			switch p.Operation {
			case "ListLayers":
				_, _ = w.Write([]byte(`{"Layers":[{"LayerName":"l1"}]}`))
			case "GetFunction":
				_, _ = w.Write([]byte(`{"Configuration":{"FunctionName":"f1","FunctionArn":"arn:aws:lambda:us-east-1:111111111111:function:f1"}}`))
			case "ListVersionsByFunction":
				_, _ = w.Write([]byte(`{"Versions":[{"Version":"$LATEST"}]}`))
			case "ListAliases":
				_, _ = w.Write([]byte(`{"Aliases":[{"Name":"prod"}]}`))
			case "GetFunctionUrlConfig":
				_, _ = w.Write([]byte(`{"FunctionUrl":"http://u1.lambda-url.ingress.localhost:8080/"}`))
			case "GetFunctionConcurrency":
				_, _ = w.Write([]byte(`{"ReservedConcurrentExecutions":5}`))
			case "ListTags":
				_, _ = w.Write([]byte(`{"Tags":{"env":"dev"}}`))
			default:
				_, _ = w.Write([]byte(`{}`))
			}
			return true
		}),
		"apigateway": bffHandlerFunc(func(w http.ResponseWriter, _ *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
			w.Header().Set("Content-Type", "application/json")
			switch p.Operation {
			case "GetRestApi":
				_, _ = w.Write([]byte(`{"id":"r1","name":"rest1"}`))
			case "GetResources", "GetStages", "GetAuthorizers", "GetDeployments":
				_, _ = w.Write([]byte(`{"item":[]}`))
			case "GetApi":
				_, _ = w.Write([]byte(`{"apiId":"h1","name":"http1"}`))
			default:
				_, _ = w.Write([]byte(`{"items":[]}`))
			}
			return true
		}),
		"cloudfront": bffHandlerFunc(func(w http.ResponseWriter, _ *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
			w.Header().Set("Content-Type", "application/xml")
			switch p.Operation {
			case "ListInvalidations":
				_, _ = w.Write([]byte(`<InvalidationList><Items><InvalidationSummary><Id>I1</Id><Status>Completed</Status></InvalidationSummary></Items></InvalidationList>`))
			case "GetDistributionConfig":
				w.Header().Set("ETag", "ETAG123")
				_, _ = w.Write([]byte(`<DistributionConfig><Logging><Enabled>false</Enabled></Logging><Comment>test</Comment><Enabled>true</Enabled></DistributionConfig>`))
			default:
				_, _ = w.Write([]byte(`<Distribution><Id>D1</Id><DomainName>d1.cf.ingress.localhost</DomainName><Status>Deployed</Status><Enabled>true</Enabled></Distribution>`))
			}
			return true
		}),
		"cognito-idp": bffHandlerFunc(func(w http.ResponseWriter, _ *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
			w.Header().Set("Content-Type", "application/x-amz-json-1.1")
			switch p.Operation {
			case "DescribeUserPool":
				_, _ = w.Write([]byte(`{"UserPool":{"Id":"us-east-1_abc","Name":"p1"}}`))
			case "ListUsers":
				_, _ = w.Write([]byte(`{"Users":[{"Username":"alice"}]}`))
			case "ListGroups":
				_, _ = w.Write([]byte(`{"Groups":[{"GroupName":"admins"}]}`))
			case "ListUserPoolClients":
				_, _ = w.Write([]byte(`{"UserPoolClients":[{"ClientId":"c1"}]}`))
			}
			return true
		}),
	}
	gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, d, extra)
	h := New(Deps{Sessions: sm, Registry: reg, IAMStore: iamStore, STS: stsSvc, Gateway: gw, DefaultCaller: func(string) *sts.CallerIdentity { return caller }})
	do := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = sess.ID + ".console.localhost:8080"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	if rec := do("/api/console/lambda/layers"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"l1"`) {
		t.Fatalf("lambda/layers failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do("/api/console/lambda/functions/f1/detail"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"prod"`) || !strings.Contains(rec.Body.String(), `"ReservedConcurrentExecutions":5`) || !strings.Contains(rec.Body.String(), `"env":"dev"`) {
		t.Fatalf("lambda/detail failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do("/api/console/apigateway/rest/r1/detail"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"rest1"`) || !strings.Contains(rec.Body.String(), `"stages":[]`) {
		t.Fatalf("apigateway/rest/detail failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do("/api/console/apigateway/http/h1/detail"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"http1"`) || !strings.Contains(rec.Body.String(), `"routes":[]`) {
		t.Fatalf("apigateway/http/detail failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do("/api/console/cloudfront/distributions/D1/detail"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"I1"`) || !strings.Contains(rec.Body.String(), `"d1.cf.ingress.localhost"`) || !strings.Contains(rec.Body.String(), `"etag":"ETAG123"`) || !strings.Contains(rec.Body.String(), `"enabled":"true"`) {
		t.Fatalf("cloudfront/detail failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do("/api/console/cognito/pools/us-east-1_abc/detail"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"alice"`) || !strings.Contains(rec.Body.String(), `"admins"`) {
		t.Fatalf("cognito/detail failed: %d %s", rec.Code, rec.Body.String())
	}
}

func TestM10BFFEndpoints(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "bff_m10.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	reg, err := registry.Load(filepath.Join("..", "..", "..", "registry", "capabilities.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	fake := dockerctl.NewFakeClient()
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("CA")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AK\naws_secret_access_key = SK\n")
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(d, fake, emu, nil)
	sess, err := sm.StartSession(context.Background(), arena.StartSessionRequest{
		AccountID: "111111111111", Regions: []string{"us-east-1"}, StartingPrincipalARN: "arn:aws:iam::111111111111:root",
	})
	if err != nil {
		t.Fatal(err)
	}
	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	iamSvc := iam.NewService(iamStore, eval)
	stsSvc := sts.NewService(d, iamStore, eval)
	caller, _ := stsSvc.SeedPrincipal(context.Background(), sess.ID, sess.AccountID, sess.StartingPrincipalARN, true)
	extra := map[string]gateway.ServiceHandler{
		"dynamodb": bffHandlerFunc(func(w http.ResponseWriter, _ *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
			w.Header().Set("Content-Type", "application/x-amz-json-1.0")
			switch p.Operation {
			case "DescribeTable":
				_, _ = w.Write([]byte(`{"Table":{"TableName":"t1","TableArn":"arn:aws:dynamodb:us-east-1:111111111111:table/t1"}}`))
			case "DescribeTimeToLive":
				_, _ = w.Write([]byte(`{"TimeToLiveDescription":{"TimeToLiveStatus":"ENABLED"}}`))
			case "DescribeContinuousBackups":
				_, _ = w.Write([]byte(`{"ContinuousBackupsDescription":{"ContinuousBackupsStatus":"ENABLED"}}`))
			case "ListBackups":
				_, _ = w.Write([]byte(`{"BackupSummaries":[{"BackupName":"b1"}]}`))
			case "ListTagsOfResource":
				_, _ = w.Write([]byte(`{"Tags":[{"Key":"env","Value":"m10"}]}`))
			}
			return true
		}),
		"sqs": bffHandlerFunc(func(w http.ResponseWriter, _ *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
			w.Header().Set("Content-Type", "application/x-amz-json-1.0")
			if p.Operation == "GetQueueAttributes" {
				_, _ = w.Write([]byte(`{"Attributes":{"QueueArn":"arn:aws:sqs:us-east-1:111111111111:q1"}}`))
			} else {
				_, _ = w.Write([]byte(`{"Tags":{"tier":"core"}}`))
			}
			return true
		}),
		"sns": bffHandlerFunc(func(w http.ResponseWriter, _ *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
			w.Header().Set("Content-Type", "text/xml")
			switch p.Operation {
			case "GetTopicAttributes":
				_, _ = w.Write([]byte(`<Response><Attributes><entry><key>DisplayName</key><value>orders</value></entry></Attributes></Response>`))
			case "ListSubscriptionsByTopic":
				_, _ = w.Write([]byte(`<Response><Subscriptions><memberExtra><Protocol>bad</Protocol></memberExtra><member xmlns="http://sns.amazonaws.com/doc/2010-03-31/"><Protocol>sqs</Protocol><SubscriptionArn>sub1</SubscriptionArn></member></Subscriptions></Response>`))
			default:
				_, _ = w.Write([]byte(`<Response><Tags><member xmlns="http://sns.amazonaws.com/doc/2010-03-31/"><Key>env</Key><Value>m10</Value></member></Tags></Response>`))
			}
			return true
		}),
		"events": bffHandlerFunc(func(w http.ResponseWriter, _ *http.Request, _ *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
			_, _ = w.Write([]byte(`{"Targets":[{"Id":"t1","Arn":"arn:aws:sqs:us-east-1:111111111111:q1"}]}`))
			return true
		}),
		"scheduler": bffHandlerFunc(func(w http.ResponseWriter, _ *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
			if p.Operation == "ListScheduleGroups" {
				_, _ = w.Write([]byte(`{"ScheduleGroups":[{"Name":"default"}]}`))
			} else {
				_, _ = w.Write([]byte(`{"Schedules":[{"Name":"nightly"}]}`))
			}
			return true
		}),
		"states": bffHandlerFunc(func(w http.ResponseWriter, _ *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
			switch p.Operation {
			case "DescribeStateMachine":
				_, _ = w.Write([]byte(`{"name":"sm1","definition":"{\"StartAt\":\"A\",\"States\":{\"A\":{\"Type\":\"Pass\",\"End\":true}}}"}`))
			case "ListExecutions":
				_, _ = w.Write([]byte(`{"executions":[{"executionArn":"ex1","status":"SUCCEEDED"}]}`))
			case "ListTagsForResource":
				_, _ = w.Write([]byte(`{"tags":[{"key":"env","value":"m10"}]}`))
			case "DescribeExecution":
				_, _ = w.Write([]byte(`{"executionArn":"ex1","status":"SUCCEEDED"}`))
			case "GetExecutionHistory":
				_, _ = w.Write([]byte(`{"events":[{"id":1,"type":"ExecutionStarted"}]}`))
			}
			return true
		}),
		"kinesis": bffHandlerFunc(func(w http.ResponseWriter, _ *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
			if p.Operation == "DescribeStream" {
				_, _ = w.Write([]byte(`{"StreamDescription":{"StreamName":"ks1","Shards":[{"ShardId":"shardId-0"}]}}`))
			} else {
				_, _ = w.Write([]byte(`{"Tags":[{"Key":"env","Value":"m10"}]}`))
			}
			return true
		}),
		"firehose": bffHandlerFunc(func(w http.ResponseWriter, _ *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
			if p.Operation == "ListDeliveryStreams" {
				_, _ = w.Write([]byte(`{"DeliveryStreamNames":["fh1"]}`))
			} else {
				_, _ = w.Write([]byte(`{"DeliveryStreamDescription":{"DeliveryStreamName":"fh1","DeliveryStreamStatus":"ACTIVE"}}`))
			}
			return true
		}),
		"rds": bffHandlerFunc(func(w http.ResponseWriter, _ *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
			w.Header().Set("Content-Type", "text/xml")
			switch p.Operation {
			case "DescribeDBSnapshots":
				_, _ = w.Write([]byte(`<R><DBSnapshot><DBSnapshotIdentifier>snap1</DBSnapshotIdentifier></DBSnapshot></R>`))
			case "DescribeDBSubnetGroups":
				_, _ = w.Write([]byte(`<R><DBSubnetGroup><DBSubnetGroupName>sng1</DBSubnetGroupName></DBSubnetGroup></R>`))
			default:
				_, _ = w.Write([]byte(`<R><DBParameterGroup><DBParameterGroupName>pg1</DBParameterGroupName></DBParameterGroup></R>`))
			}
			return true
		}),
		"elasticache": bffHandlerFunc(func(w http.ResponseWriter, _ *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
			w.Header().Set("Content-Type", "text/xml")
			switch p.Operation {
			case "DescribeReplicationGroups":
				_, _ = w.Write([]byte(`<DescribeReplicationGroupsResponse><DescribeReplicationGroupsResult><ReplicationGroupsList><ReplicationGroup><ReplicationGroupId>rg1</ReplicationGroupId><Description>desc</Description><Status>available</Status><NodeGroups><NodeGroup><PrimaryEndpoint><Address>rg1.local</Address><Port>6379</Port></PrimaryEndpoint></NodeGroup></NodeGroups></ReplicationGroup></ReplicationGroupsList></DescribeReplicationGroupsResult></DescribeReplicationGroupsResponse>`))
			case "DescribeSnapshots":
				_, _ = w.Write([]byte(`<R><Snapshot><SnapshotName>esnap1</SnapshotName></Snapshot></R>`))
			default:
				_, _ = w.Write([]byte(`<R><CacheSubnetGroup><CacheSubnetGroupName>csng1</CacheSubnetGroupName></CacheSubnetGroup></R>`))
			}
			return true
		}),
	}
	gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, d, extra)
	h := New(Deps{Sessions: sm, Registry: reg, IAMStore: iamStore, STS: stsSvc, Gateway: gw, DefaultCaller: func(string) *sts.CallerIdentity { return caller }})
	do := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = sess.ID + ".console.localhost:8080"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	checks := []struct {
		path string
		want string
	}{
		{"/api/console/dynamodb/tables/t1/detail", `"b1"`},
		{"/api/console/sqs/queues/detail?url=http://localhost/q1", `"tier":"core"`},
		{"/api/console/sns/topics/detail?arn=arn:aws:sns:us-east-1:111111111111:t1", `"sub1"`},
		{"/api/console/sns/topics/detail?arn=arn:aws:sns:us-east-1:111111111111:t1", `"Value":"m10"`},
		{"/api/console/events/rules/r1/targets?bus=default", `"t1"`},
		{"/api/console/scheduler/overview", `"nightly"`},
		{"/api/console/states/machines/detail?arn=arn:aws:states:us-east-1:111111111111:stateMachine:sm1", `"ex1"`},
		{"/api/console/states/executions/history?arn=ex1", `"ExecutionStarted"`},
		{"/api/console/kinesis/streams/ks1/detail", `"shardId-0"`},
		{"/api/console/firehose/overview", `"fh1"`},
		{"/api/console/firehose/overview", `"truncated":false`},
		{"/api/console/firehose/overview", `"errors":{}`},
		{"/api/console/rds/extras", `"snap1"`},
		{"/api/console/elasticache/extras", `"PrimaryEndpoint":"rg1.local:6379"`},
	}
	for _, tc := range checks {
		rec := do(tc.path)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), tc.want) {
			t.Fatalf("GET %s -> %d %s (want %s)", tc.path, rec.Code, rec.Body.String(), tc.want)
		}
	}
}

func TestXMLHelpersHandleAttributesAndSelfClosing(t *testing.T) {
	sample := `<Response><Subscriptions><member attr="x"/><member xmlns="http://sns.amazonaws.com/doc/2010-03-31/"><Protocol xmlns="ns">sqs</Protocol><SubscriptionArn>sub-ok</SubscriptionArn></member></Subscriptions></Response>`
	blocks := parseXMLBlocks(sample, "member", []string{"Protocol", "SubscriptionArn"})
	if len(blocks) != 1 || blocks[0]["Protocol"] != "sqs" || blocks[0]["SubscriptionArn"] != "sub-ok" {
		t.Fatalf("unexpected parseXMLBlocks result: %+v", blocks)
	}
}
