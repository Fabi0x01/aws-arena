package bff

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

func TestBFFM19OrgsParentIDVpcDenyAndAuditEvents(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "bff-m19-regressions.db"))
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
	ec2Svc := ec2cp.NewService(ec2Store, iamStore, eval, nil)
	elbSvc := elbv2.NewService(elbv2.NewStore(d), ec2Store, reconciler.New(fake, ec2Store, reconciler.Config{}), fake)
	orgsSvc := orgs.NewService(orgs.NewStore(d), eval)
	ctSvc := controltower.NewService(d, orgsSvc, ec2Store)
	trailSvc := cloudtrail.NewService(d)

	ctx := context.Background()
	sess, _ := sm.StartSession(ctx, arena.StartSessionRequest{AccountID: "111111111111", Regions: []string{"us-east-1"}})

	_, _ = iamStore.CreateRole(ctx, sess.ID, "111111111111", "ArenaAdmin", iam.PolicyDoc{})
	_ = iamStore.PutInlinePolicy(ctx, sess.ID, sess.StartingPrincipalARN, "Admin", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	// Role that allows DescribeNatGateways but explicitly denies DescribeVpcs, LookupEvents, and Control Tower.
	partialRoleARN, err := iamStore.CreateRole(ctx, sess.ID, "111111111111", "PartialRole", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"AWS": sess.StartingPrincipalARN}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
	})
	if err != nil {
		t.Fatalf("CreateRole PartialRole: %v", err)
	}
	_ = iamStore.PutInlinePolicy(ctx, sess.ID, partialRoleARN, "PartialPolicy", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{
			{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}},
			{Effect: "Deny", Action: iam.StringOrSlice{"ec2:DescribeVpcs", "cloudtrail:LookupEvents", "controltower:*"}, Resource: iam.StringOrSlice{"*"}},
		},
	})
	eval.Invalidate(sess.ID)
	adminCaller, _ := stsSvc.SeedPrincipal(ctx, sess.ID, "111111111111", sess.StartingPrincipalARN, false)
	partialCaller, err := stsSvc.AssumeRoleInternal(ctx, adminCaller, partialRoleARN, "partial-test", "", "", 3600)
	if err != nil {
		t.Fatalf("AssumeRoleInternal: %v", err)
	}

	// Setup org with root, OU, and member account moved into OU.
	if _, err := orgsSvc.CreateOrganization(ctx, sess.ID, "111111111111", "ALL"); err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	root, err := orgsSvc.Store().GetRoot(ctx, sess.ID)
	if err != nil || root == nil {
		t.Fatalf("GetRoot: %v", err)
	}
	ou, err := orgsSvc.CreateOrganizationalUnit(ctx, sess.ID, "111111111111", root.ID, "Workloads")
	if err != nil {
		t.Fatalf("CreateOrganizationalUnit: %v", err)
	}
	_, memberAcct, err := orgsSvc.CreateAccount(ctx, sess.ID, "111111111111", "Workload", "wl@arena.local", "OrganizationAccountAccessRole")
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if err := orgsSvc.MoveAccount(ctx, sess.ID, "111111111111", memberAcct.ID, ou.ID); err != nil {
		t.Fatalf("MoveAccount: %v", err)
	}

	// Seed VPC and NAT gateway.
	_ = ec2Store.Put(ctx, sess.ID, "111111111111", "us-east-1", "vpc", "vpc-nat-keep", ec2cp.VPC{
		ID: "vpc-nat-keep", AccountID: "111111111111", Region: "us-east-1", CidrBlock: "10.20.0.0/16", State: "available",
	})
	_ = ec2Store.Put(ctx, sess.ID, "111111111111", "us-east-1", "nat", "nat-keep-1", ec2cp.NatGateway{
		ID: "nat-keep-1", AccountID: "111111111111", Region: "us-east-1", VpcID: "vpc-nat-keep", State: "available",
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
		"rds":                  noopH,
		"elasticache":          noopH,
		"monitoring":           noopH,
	})
	h := New(Deps{
		Sessions: sm, Registry: reg, IAMStore: iamStore, STS: stsSvc, EC2Store: ec2Store,
		Orgs: orgsSvc, ControlTower: ctSvc, CloudTrail: trailSvc, Gateway: gw,
		DefaultCaller: func(string) *sts.CallerIdentity { return adminCaller },
	})

	// 1. organizations/overview populates parent_id for accounts under Root and OUs.
	orgReq := httptest.NewRequest(http.MethodGet, "/api/console/organizations/overview", nil)
	orgReq.Host = sess.ID + ".console.localhost:8080"
	orgRec := httptest.NewRecorder()
	h.ServeHTTP(orgRec, orgReq)
	if orgRec.Code != http.StatusOK {
		t.Fatalf("organizations/overview: %d %s", orgRec.Code, orgRec.Body.String())
	}
	var orgOut struct {
		Accounts []struct {
			ID       string `json:"id"`
			ParentID string `json:"parent_id"`
		} `json:"accounts"`
	}
	if err := json.Unmarshal(orgRec.Body.Bytes(), &orgOut); err != nil {
		t.Fatalf("unmarshal organizations/overview: %v", err)
	}
	parents := map[string]string{}
	for _, a := range orgOut.Accounts {
		parents[a.ID] = a.ParentID
	}
	if parents["111111111111"] != root.ID {
		t.Fatalf("expected mgmt account parent_id=%s, got %q (all=%+v)", root.ID, parents["111111111111"], parents)
	}
	if parents[memberAcct.ID] != ou.ID {
		t.Fatalf("expected member account %s parent_id=%s, got %q (all=%+v)", memberAcct.ID, ou.ID, parents[memberAcct.ID], parents)
	}

	// 2. vpc/overview preserves NAT gateways when DescribeVpcs is denied.
	vpcReq := httptest.NewRequest(http.MethodGet, "/api/console/vpc/overview?region=us-east-1", nil)
	vpcReq.Host = sess.ID + ".console.localhost:8080"
	vpcReq.AddCookie(&http.Cookie{Name: consoleCookieName, Value: partialCaller.AccessKeyID})
	vpcRec := httptest.NewRecorder()
	h.ServeHTTP(vpcRec, vpcReq)
	if vpcRec.Code != http.StatusOK {
		t.Fatalf("vpc/overview partial: %d %s", vpcRec.Code, vpcRec.Body.String())
	}
	var vpcOut struct {
		NatGateways []ec2cp.NatGateway `json:"nat_gateways"`
		Errors      map[string]string  `json:"errors"`
	}
	if err := json.Unmarshal(vpcRec.Body.Bytes(), &vpcOut); err != nil {
		t.Fatalf("unmarshal vpc/overview: %v", err)
	}
	if vpcOut.Errors["vpcs"] == "" {
		t.Fatalf("expected vpcs error when DescribeVpcs denied, got: %+v", vpcOut.Errors)
	}
	if len(vpcOut.NatGateways) != 1 || vpcOut.NatGateways[0].ID != "nat-keep-1" {
		t.Fatalf("expected NAT gateway nat-keep-1 preserved when DescribeVpcs denied, got: %+v", vpcOut.NatGateways)
	}

	// 3. Seed 1 denied event followed by 60 allowed audit_events; verify home_widgets surfaces denied event
	//    and home reports exact audit_events count > 50, while denying LookupEvents records error.
	now := time.Now().UTC()
	if _, err := d.DB().ExecContext(ctx,
		`INSERT INTO audit_events (session_id, account_id, region, service, action, principal_arn, source_ip, source_vpce, allowed, error_code, timestamp)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sess.ID, "111111111111", "us-east-1", "s3", "s3:DeleteBucket", sess.StartingPrincipalARN, "10.0.0.5", "", 0, "AccessDenied", now.Format(time.RFC3339),
	); err != nil {
		t.Fatalf("insert denied audit event: %v", err)
	}
	for i := 0; i < 60; i++ {
		if _, err := d.DB().ExecContext(ctx,
			`INSERT INTO audit_events (session_id, account_id, region, service, action, principal_arn, source_ip, source_vpce, allowed, error_code, timestamp)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			sess.ID, "111111111111", "us-east-1", "ec2", "ec2:DescribeInstances", sess.StartingPrincipalARN, "10.0.0.5", "", 1, "", now.Add(time.Duration(i+1)*time.Second).Format(time.RFC3339),
		); err != nil {
			t.Fatalf("insert allowed audit event %d: %v", i, err)
		}
	}

	hwReq := httptest.NewRequest(http.MethodGet, "/api/console/home-widgets?region=us-east-1", nil)
	hwReq.Host = sess.ID + ".console.localhost:8080"
	hwRec := httptest.NewRecorder()
	h.ServeHTTP(hwRec, hwReq)
	if hwRec.Code != http.StatusOK {
		t.Fatalf("home-widgets: %d %s", hwRec.Code, hwRec.Body.String())
	}
	var hwOut HomeWidgetsResponse
	if err := json.Unmarshal(hwRec.Body.Bytes(), &hwOut); err != nil {
		t.Fatalf("unmarshal home-widgets: %v", err)
	}
	foundDeleteBucket := false
	for _, ev := range hwOut.DeniedEvents {
		if ev.Service == "s3" && ev.Action == "DeleteBucket" {
			foundDeleteBucket = true
			break
		}
	}
	if !foundDeleteBucket {
		t.Fatalf("expected denied event s3:DeleteBucket despite >50 allowed events, got: %+v", hwOut.DeniedEvents)
	}

	// Verify home_widgets records CT error and does not silently report ScorePercent 100 when CT is denied.
	hwDenyReq := httptest.NewRequest(http.MethodGet, "/api/console/home-widgets?region=us-east-1", nil)
	hwDenyReq.Host = sess.ID + ".console.localhost:8080"
	hwDenyReq.AddCookie(&http.Cookie{Name: consoleCookieName, Value: partialCaller.AccessKeyID})
	hwDenyRec := httptest.NewRecorder()
	h.ServeHTTP(hwDenyRec, hwDenyReq)
	var hwDenyOut HomeWidgetsResponse
	if err := json.Unmarshal(hwDenyRec.Body.Bytes(), &hwDenyOut); err != nil {
		t.Fatalf("unmarshal denied home-widgets: %v", err)
	}
	if hwDenyOut.Security.ScorePercent != 0 {
		t.Fatalf("expected score_percent=0 when controltower denied, got %d", hwDenyOut.Security.ScorePercent)
	}
	if hwDenyOut.Errors["enabled_controls"] == "" || hwDenyOut.Errors["denied_events"] == "" {
		t.Fatalf("expected CT and denied_events errors for partial role, got: %+v", hwDenyOut.Errors)
	}

	// Allowed cloudtrail:LookupEvents must NOT self-audit into audit_events.
	var lookupAllowedCount int
	if err := d.ReadDB().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM audit_events WHERE session_id=? AND service='cloudtrail' AND action LIKE '%LookupEvents%' AND allowed=1`,
		sess.ID,
	).Scan(&lookupAllowedCount); err != nil {
		t.Fatalf("query lookup audit rows: %v", err)
	}
	if lookupAllowedCount != 0 {
		t.Fatalf("expected 0 allowed LookupEvents self-audit rows, got %d", lookupAllowedCount)
	}

	// home reports exact audit_events count > 50 when allowed.
	var expectedTotal int
	_ = d.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE session_id=? AND account_id=?`, sess.ID, "111111111111").Scan(&expectedTotal)
	homeReq := httptest.NewRequest(http.MethodGet, "/api/console/home?region=us-east-1", nil)
	homeReq.Host = sess.ID + ".console.localhost:8080"
	homeRec := httptest.NewRecorder()
	h.ServeHTTP(homeRec, homeReq)
	if homeRec.Code != http.StatusOK {
		t.Fatalf("home: %d %s", homeRec.Code, homeRec.Body.String())
	}
	var homeOut map[string]any
	if err := json.Unmarshal(homeRec.Body.Bytes(), &homeOut); err != nil {
		t.Fatalf("unmarshal home: %v", err)
	}
	gotCount := int(homeOut["audit_events"].(float64))
	if gotCount <= 50 || gotCount < expectedTotal {
		t.Fatalf("expected audit_events count >= %d (>50), got %d", expectedTotal, gotCount)
	}

	// home denies audit_events when cloudtrail:LookupEvents is forbidden (count stays 0, error recorded).
	homeDenyReq := httptest.NewRequest(http.MethodGet, "/api/console/home?region=us-east-1", nil)
	homeDenyReq.Host = sess.ID + ".console.localhost:8080"
	homeDenyReq.AddCookie(&http.Cookie{Name: consoleCookieName, Value: partialCaller.AccessKeyID})
	homeDenyRec := httptest.NewRecorder()
	h.ServeHTTP(homeDenyRec, homeDenyReq)
	var homeDenyOut struct {
		AuditEvents int               `json:"audit_events"`
		Errors      map[string]string `json:"errors"`
	}
	if err := json.Unmarshal(homeDenyRec.Body.Bytes(), &homeDenyOut); err != nil {
		t.Fatalf("unmarshal denied home: %v", err)
	}
	if homeDenyOut.AuditEvents != 0 || homeDenyOut.Errors["audit_events"] == "" {
		t.Fatalf("expected audit_events=0 with error when LookupEvents forbidden, got count=%d errs=%+v", homeDenyOut.AuditEvents, homeDenyOut.Errors)
	}
}
