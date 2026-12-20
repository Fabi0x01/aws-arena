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
	"github.com/Fabi0x01/aws-arena/backend/internal/cloudtrail"
	"github.com/Fabi0x01/aws-arena/backend/internal/controltower"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/elbv2"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/orgs"
	"github.com/Fabi0x01/aws-arena/backend/internal/reconciler"
	"github.com/Fabi0x01/aws-arena/backend/internal/registry"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestBFFM19RestrictedRoleDeniesAndVPCEEniIP(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "bff-m19.db"))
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
	rec := reconciler.New(fake, ec2Store, reconciler.Config{})
	ec2Svc := ec2cp.NewService(ec2Store, iamStore, eval, nil)
	elbSvc := elbv2.NewService(elbv2.NewStore(d), ec2Store, rec, fake)
	orgsSvc := orgs.NewService(orgs.NewStore(d), eval)
	ctSvc := controltower.NewService(d, orgsSvc, ec2Store)
	trailSvc := cloudtrail.NewService(d)

	ctx := context.Background()
	sess, _ := sm.StartSession(ctx, arena.StartSessionRequest{AccountID: "111111111111", Regions: []string{"us-east-1", "us-west-2"}})

	// Admin caller
	_, _ = iamStore.CreateRole(ctx, sess.ID, "111111111111", "ArenaAdmin", iam.PolicyDoc{})
	_ = iamStore.PutInlinePolicy(ctx, sess.ID, sess.StartingPrincipalARN, "Admin", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	// Restricted role with explicit Deny on all migrated services (except sts:AssumeRole)
	deniedRoleARN, err := iamStore.CreateRole(ctx, sess.ID, "111111111111", "RestrictedRole", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"AWS": sess.StartingPrincipalARN}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
	})
	if err != nil {
		t.Fatalf("CreateRole RestrictedRole: %v", err)
	}
	eval.Invalidate(sess.ID)
	adminCaller, _ := stsSvc.SeedPrincipal(ctx, sess.ID, "111111111111", sess.StartingPrincipalARN, false)
	restrictedCaller, err := stsSvc.AssumeRoleInternal(ctx, adminCaller, deniedRoleARN, "restricted-test", "", "", 3600)
	if err != nil {
		t.Fatalf("AssumeRoleInternal: %v", err)
	}

	// Seed VPC + subnet + interface VPCE with ENIIP
	_ = ec2Store.Put(ctx, sess.ID, "111111111111", "us-east-1", "vpc", "vpc-m19", ec2cp.VPC{
		ID: "vpc-m19", AccountID: "111111111111", Region: "us-east-1", CidrBlock: "10.10.0.0/16", State: "available",
	})
	_ = ec2Store.Put(ctx, sess.ID, "111111111111", "us-east-1", "subnet", "subnet-m19", ec2cp.Subnet{
		ID: "subnet-m19", VpcID: "vpc-m19", AccountID: "111111111111", Region: "us-east-1", CidrBlock: "10.10.1.0/24", AvailabilityZone: "us-east-1a",
	})
	_ = ec2Store.Put(ctx, sess.ID, "111111111111", "us-east-1", "vpce", "vpce-m19", ec2cp.VpcEndpoint{
		ID: "vpce-m19", VpcID: "vpc-m19", AccountID: "111111111111", Region: "us-east-1", ServiceName: "com.amazonaws.us-east-1.kms", Type: "Interface", ENIIP: "10.10.1.42", State: "available",
	})

	noopH := bffHandlerFunc(func(w http.ResponseWriter, _ *http.Request, _ *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
		return true
	})
	gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, d, map[string]gateway.ServiceHandler{
		"ec2":                  ec2Svc,
		"elasticloadbalancing": elbSvc,
		"organizations":        orgsSvc,
		"controltower":         ctSvc,
		"cloudtrail":           trailSvc,
		"s3":                   noopH,
		"kms":                  noopH,
		"lambda":               noopH,
		"ecr":                  noopH,
		"ecs":                  noopH,
		"eks":                  noopH,
	})
	h := New(Deps{
		Sessions: sm, Registry: reg, IAMStore: iamStore, STS: stsSvc, EC2Store: ec2Store,
		Orgs: orgsSvc, ControlTower: ctSvc, CloudTrail: trailSvc, Gateway: gw,
		DefaultCaller: func(string) *sts.CallerIdentity { return adminCaller },
	})

	// 1. Admin VPC overview derives router_ip (.1), dns_ip (.2), and reads eni_ip from DescribeVpcEndpoints XML.
	vpcReq := httptest.NewRequest(http.MethodGet, "/api/console/vpc/overview?region=us-east-1", nil)
	vpcReq.Host = sess.ID + ".console.localhost:8080"
	vpcRec := httptest.NewRecorder()
	h.ServeHTTP(vpcRec, vpcReq)
	if vpcRec.Code != http.StatusOK {
		t.Fatalf("admin vpc/overview: %d %s", vpcRec.Code, vpcRec.Body.String())
	}
	vpcBody := vpcRec.Body.String()
	for _, want := range []string{`"router_ip":"10.10.1.1"`, `"dns_ip":"10.10.1.2"`, `"eni_ip":"10.10.1.42"`} {
		if !strings.Contains(vpcBody, want) {
			t.Fatalf("expected %s in vpc/overview, got: %s", want, vpcBody)
		}
	}

	// 2. Restricted role receives 403 on governance mutations + overviews & policy detail.
	doRestricted := func(method, target, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.Host = sess.ID + ".console.localhost:8080"
		req.AddCookie(&http.Cookie{Name: consoleCookieName, Value: restrictedCaller.AccessKeyID})
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}
	for _, tc := range []struct {
		method, path, body string
	}{
		{http.MethodGet, "/api/console/organizations/overview", ""},
		{http.MethodPost, "/api/console/organizations/setup", `{}`},
		{http.MethodPost, "/api/console/controltower/landing-zone", `{}`},
		{http.MethodGet, "/api/console/controltower/overview", ""},
		{http.MethodGet, "/api/console/iam/policy/detail?arn=arn:aws:iam::111111111111:policy/Foo", ""},
	} {
		rr := doRestricted(tc.method, tc.path, tc.body)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for restricted %s %s, got %d: %s", tc.method, tc.path, rr.Code, rr.Body.String())
		}
	}

	// 3. Restricted role receives decoded IAM deny errors inside errors map on overviews & home.
	for _, path := range []string{
		"/api/console/iam/overview",
		"/api/console/vpc/overview?region=us-east-1",
		"/api/console/ec2/instances?region=us-east-1",
		"/api/console/ec2/volumes?region=us-east-1",
		"/api/console/home?region=us-east-1",
	} {
		rr := doRestricted(http.MethodGet, path, "")
		if rr.Code != http.StatusOK {
			t.Fatalf("expected 200 partial response for %s, got %d: %s", path, rr.Code, rr.Body.String())
		}
		var parsed struct {
			Errors map[string]string `json:"errors"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &parsed); err != nil {
			t.Fatalf("unmarshal %s: %v", path, err)
		}
		if len(parsed.Errors) == 0 {
			t.Fatalf("expected non-empty errors map for restricted %s, got: %s", path, rr.Body.String())
		}
	}

	// 4. Verify real denied audit_events rows were recorded in SQLite.
	var deniedCount int
	if err := d.ReadDB().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM audit_events WHERE session_id=? AND principal_arn=? AND allowed=0`,
		sess.ID, restrictedCaller.PrincipalARN,
	).Scan(&deniedCount); err != nil {
		t.Fatalf("query audit_events: %v", err)
	}
	if deniedCount == 0 {
		t.Fatalf("expected denied audit_events rows for restricted role %s, got 0", restrictedCaller.PrincipalARN)
	}
}
