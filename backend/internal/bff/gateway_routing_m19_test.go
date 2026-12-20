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
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/ecr"
	"github.com/Fabi0x01/aws-arena/backend/internal/ecs"
	"github.com/Fabi0x01/aws-arena/backend/internal/eks"
	"github.com/Fabi0x01/aws-arena/backend/internal/elbv2"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/lambda"
	"github.com/Fabi0x01/aws-arena/backend/internal/reconciler"
	"github.com/Fabi0x01/aws-arena/backend/internal/registry"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
	"github.com/Fabi0x01/aws-arena/backend/internal/terminal"
)

func TestBFFGatewayRoutingM19PartB(t *testing.T) {
	dir := t.TempDir()
	d, err := db.Open(filepath.Join(dir, "bff-m19-partb.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	fake := dockerctl.NewFakeClient()
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("FAKE-CA")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AK\naws_secret_access_key = SK\n")
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(d, fake, emu, nil)
	ctx := context.Background()
	sess, err := sm.StartSession(ctx, arena.StartSessionRequest{
		AccountID:            "111111111111",
		Regions:              []string{"us-east-1"},
		StartingPrincipalARN: "arn:aws:iam::111111111111:role/ArenaAdmin",
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	iamSvc := iam.NewService(iamStore, eval)
	stsSvc := sts.NewService(d, iamStore, eval)
	ec2Store := ec2cp.NewStore(d)
	ec2Svc := ec2cp.NewService(ec2Store, iamStore, eval, nil)
	rec := reconciler.New(fake, ec2Store, reconciler.Config{})
	lamStore := lambda.NewStore(d)
	lamPool := lambda.NewPool(fake, ec2Store, nil, stsSvc, "aws-arena/lambda-runtime:local")
	lamSvc := lambda.NewService(lamStore, lamPool, iamStore, eval, ec2Store)
	elbStore := elbv2.NewStore(d)
	elbSvc := elbv2.NewService(elbStore, ec2Store, rec, fake)
	ctSvc := cloudtrail.NewService(d)
	ecrSvc := ecr.NewService(ecr.NewStore(d), iamStore, eval, dir, "127.0.0.1:5000", func() string { return sess.ID })
	ecsSvc := ecs.NewService(ecs.NewStore(d), fake, ec2Store, rec, stsSvc, iamStore, eval, ecrSvc, elbSvc)
	eksSvc := eks.NewService(eks.NewStore(d), eks.NewFakeDriver(), fake, ec2Store, stsSvc)
	termH := terminal.NewHandler(fake, ec2Store, sm)
	termH.SetIAM(iamStore, eval)

	_, _ = iamStore.CreateRole(ctx, sess.ID, "111111111111", "ArenaAdmin", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"AWS": "*"}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
	})
	_ = iamStore.PutInlinePolicy(ctx, sess.ID, sess.StartingPrincipalARN, "AdminFull", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	denyRoleARN, err := iamStore.CreateRole(ctx, sess.ID, "111111111111", "DenyAllM19", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"AWS": sess.StartingPrincipalARN}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
	})
	if err != nil {
		t.Fatalf("CreateRole DenyAllM19: %v", err)
	}
	eval.Invalidate(sess.ID)
	adminCaller, _ := stsSvc.SeedPrincipal(ctx, sess.ID, "111111111111", sess.StartingPrincipalARN, false)
	deniedCaller, err := stsSvc.AssumeRoleInternal(ctx, adminCaller, denyRoleARN, "deny-m19", "", "", 3600)
	if err != nil {
		t.Fatalf("AssumeRoleInternal: %v", err)
	}

	gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, d, map[string]gateway.ServiceHandler{
		"ec2":                  ec2Svc,
		"lambda":               lamSvc,
		"elasticloadbalancing": elbSvc,
		"cloudtrail":           ctSvc,
		"ecr":                  ecrSvc,
		"ecs":                  ecsSvc,
		"eks":                  eksSvc,
		"secretsmanager":       stubServiceHandler{contentType: "application/x-amz-json-1.1", body: `{"SecretList":[]}`},
		"ssm":                  stubServiceHandler{contentType: "application/x-amz-json-1.1", body: `{"Parameters":[]}`},
		"logs":                 stubServiceHandler{contentType: "application/x-amz-json-1.1", body: `{"logGroups":[]}`},
		"monitoring":           stubServiceHandler{contentType: "application/xml", body: `<ListMetricsResponse><ListMetricsResult><Metrics/></ListMetricsResult></ListMetricsResponse>`},
		"rds":                  stubServiceHandler{contentType: "application/xml", body: `<DescribeDBInstancesResponse/>`},
	})

	// Seed resources so admin sees real data (including ELBv2 target health) and restricted role cannot leak them.
	_ = ec2Store.Put(ctx, sess.ID, "111111111111", "us-east-1", "vpc", "vpc-m19b", ec2cp.VPC{
		ID: "vpc-m19b", AccountID: "111111111111", Region: "us-east-1", CidrBlock: "10.20.0.0/16", State: "available",
	})
	_ = ec2Store.Put(ctx, sess.ID, "111111111111", "us-east-1", "subnet", "sub-m19b", ec2cp.Subnet{
		ID: "sub-m19b", VpcID: "vpc-m19b", AccountID: "111111111111", Region: "us-east-1", CidrBlock: "10.20.1.0/24", AvailabilityZone: "us-east-1a",
	})
	_ = ec2Store.Put(ctx, sess.ID, "111111111111", "us-east-1", "instance", "i-m19b", ec2cp.Instance{
		ID: "i-m19b", AccountID: "111111111111", Region: "us-east-1", State: "running", SubnetID: "sub-m19b", VpcID: "vpc-m19b", PrivateIP: "10.20.1.10",
	})
	_, _ = lamSvc.CreateFunction(ctx, sess.ID, "111111111111", "us-east-1", map[string]any{
		"FunctionName": "m19-fn",
		"Runtime":      "python3.12",
		"Handler":      "index.handler",
		"Role":         sess.StartingPrincipalARN,
	})
	lbARN := "arn:aws:elasticloadbalancing:us-east-1:111111111111:loadbalancer/app/m19-lb/1234"
	tgARN := "arn:aws:elasticloadbalancing:us-east-1:111111111111:targetgroup/m19-tg/5678"
	lsARN := lbARN + "/listener/1"
	rlARN := lsARN + "/rule/1"
	_ = elbStore.Put(ctx, sess.ID, "111111111111", "us-east-1", "lb", lbARN, elbv2.LoadBalancer{
		ARN: lbARN, Name: "m19-lb", AccountID: "111111111111", Region: "us-east-1", Type: "application", Scheme: "internet-facing", VpcID: "vpc-m19b", State: "active",
	})
	_ = elbStore.Put(ctx, sess.ID, "111111111111", "us-east-1", "tg", tgARN, elbv2.TargetGroup{
		ARN: tgARN, Name: "m19-tg", AccountID: "111111111111", Region: "us-east-1", Protocol: "HTTP", Port: 80, VpcID: "vpc-m19b", TargetType: "instance", HealthCheckPath: "/health",
		Targets: []elbv2.Target{{ID: "i-m19b", Port: 80}},
	})
	_ = elbStore.Put(ctx, sess.ID, "111111111111", "us-east-1", "listener", lsARN, elbv2.Listener{
		ARN: lsARN, LoadBalancerARN: lbARN, AccountID: "111111111111", Region: "us-east-1", Protocol: "HTTP", Port: 80,
		DefaultActions: []elbv2.ListenerAction{{Type: "forward", TargetGroupARN: tgARN}},
	})
	_ = elbStore.Put(ctx, sess.ID, "111111111111", "us-east-1", "rule", rlARN, elbv2.Rule{
		ARN: rlARN, ListenerARN: lsARN, AccountID: "111111111111", Region: "us-east-1", Priority: 10,
		Conditions: []elbv2.RuleCondition{{Field: "path-pattern", Values: []string{"/api/*"}}},
		Actions:    []elbv2.ListenerAction{{Type: "forward", TargetGroupARN: tgARN}},
	})
	_ = ecrSvc.Store().PutRepo(ctx, sess.ID, ecr.Repository{
		RepositoryArn: "arn:aws:ecr:us-east-1:111111111111:repository/m19-repo",
		RegistryId:    "111111111111", RepositoryName: "m19-repo",
		AccountID: "111111111111", Region: "us-east-1",
	})
	_ = ecsSvc.Store().Put(ctx, sess.ID, "111111111111", "us-east-1", "cluster", "arn:aws:ecs:us-east-1:111111111111:cluster/m19-cl", ecs.Cluster{
		ClusterArn: "arn:aws:ecs:us-east-1:111111111111:cluster/m19-cl", ClusterName: "m19-cl", Status: "ACTIVE",
		AccountID: "111111111111", Region: "us-east-1",
	})
	_ = eksSvc.Store().PutCluster(ctx, sess.ID, eks.Cluster{
		Name: "m19-eks", Status: "ACTIVE", Endpoint: "https://127.0.0.1:64431",
		AccountID: "111111111111", Region: "us-east-1",
	})

	reg, _ := registry.Load(filepath.Join("..", "..", "..", "registry", "capabilities.yaml"))
	h := New(Deps{
		Sessions:      sm,
		Registry:      reg,
		IAMStore:      iamStore,
		STS:           stsSvc,
		EC2Store:      ec2Store,
		Gateway:       gw,
		Lambda:        lamSvc,
		ELBv2:         elbSvc,
		TCPProxies:    elbSvc.TCPProxies(),
		CloudTrail:    ctSvc,
		ECR:           ecrSvc,
		ECS:           ecsSvc,
		EKS:           eksSvc,
		Terminal:      termH,
		DefaultCaller: func(string) *sts.CallerIdentity { return adminCaller },
	})

	doReq := func(caller *sts.CallerIdentity, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = sess.ID + ".console.localhost:8080"
		if caller != nil {
			req.AddCookie(&http.Cookie{Name: consoleCookieName, Value: caller.AccessKeyID})
		}
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}

	// 1. Admin ELBv2 overview returns parsed target_groups with health, listeners, and rules.
	rrELB := doReq(adminCaller, http.MethodGet, "/api/console/elbv2/overview?region=us-east-1", "")
	if rrELB.Code != http.StatusOK {
		t.Fatalf("admin elbv2/overview: %d %s", rrELB.Code, rrELB.Body.String())
	}
	elbBody := rrELB.Body.String()
	for _, want := range []string{`"m19-lb"`, `"m19-tg"`, `"health_check_path":"/health"`, `"health":[`, `"i-m19b"`, `"/api/*"`} {
		if !strings.Contains(elbBody, want) {
			t.Fatalf("expected %s in admin elbv2/overview, got: %s", want, elbBody)
		}
	}

	// 2. Restricted role gets HTTP 403 on direct action/resource endpoints (no 404 leak on ecs/tasks/{id}/logs!).
	for _, tc := range []struct {
		method, path, body string
	}{
		{http.MethodPost, "/api/console/lambda/functions/m19-fn/code?region=us-east-1", `{"files":{"index.py":"print(1)"}}`},
		{http.MethodGet, "/api/console/ecs/tasks/does-not-exist/logs?region=us-east-1", ""},
		{http.MethodPost, "/api/console/data/tcp-proxy/attach?region=us-east-1", `{"kind":"rds","resource_id":"db-1","subnet_id":"sub-m19b","listen_port":5432,"upstream_addr":"127.0.0.1:5432"}`},
		{http.MethodPost, "/api/console/data/tcp-proxy/host-port?region=us-east-1", `{"id":"px-1","host_port":15432}`},
	} {
		rr := doReq(deniedCaller, tc.method, tc.path, tc.body)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for denied %s %s, got %d: %s", tc.method, tc.path, rr.Code, rr.Body.String())
		}
	}

	// 3. Restricted role receives decoded IAM deny errors inside errors map on overview endpoints (and no leaked data).
	for _, tc := range []struct {
		path      string
		forbidStr string
		wantKey   string
	}{
		{"/api/console/lambda/functions?region=us-east-1", "m19-fn", "functions"},
		{"/api/console/elbv2/overview?region=us-east-1", "m19-lb", "load_balancers"},
		{"/api/console/ops/overview?region=us-east-1", "i-m19b", "cloudtrail"},
		{"/api/console/ecr/overview?region=us-east-1", "m19-repo", "repositories"},
		{"/api/console/ecs/overview?region=us-east-1", "m19-cl", "clusters"},
		{"/api/console/eks/overview?region=us-east-1", "m19-eks", "clusters"},
	} {
		rr := doReq(deniedCaller, http.MethodGet, tc.path, "")
		if rr.Code != http.StatusOK {
			t.Fatalf("expected 200 partial response for %s, got %d: %s", tc.path, rr.Code, rr.Body.String())
		}
		var parsed struct {
			Errors      map[string]string `json:"errors"`
			AuditEvents []any             `json:"audit_events"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &parsed); err != nil {
			t.Fatalf("unmarshal %s: %v", tc.path, err)
		}
		if strings.TrimSpace(parsed.Errors[tc.wantKey]) == "" {
			t.Fatalf("expected errors[%q] for denied %s, got: %s", tc.wantKey, tc.path, rr.Body.String())
		}
		if strings.Contains(rr.Body.String(), tc.forbidStr) {
			t.Fatalf("leaked resource %q to denied caller on %s: %s", tc.forbidStr, tc.path, rr.Body.String())
		}
		if tc.path == "/api/console/ops/overview?region=us-east-1" && len(parsed.AuditEvents) > 0 {
			t.Fatalf("expected empty audit_events when cloudtrail:LookupEvents is denied, got %d", len(parsed.AuditEvents))
		}
	}

	// 4. Verify real denied audit_events rows were persisted in SQLite for the restricted role across services.
	rows, err := d.ReadDB().QueryContext(ctx,
		`SELECT DISTINCT service FROM audit_events WHERE session_id=? AND principal_arn=? AND allowed=0`,
		sess.ID, deniedCaller.PrincipalARN,
	)
	if err != nil {
		t.Fatalf("query audit_events: %v", err)
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var svc string
		if err := rows.Scan(&svc); err == nil {
			seen[svc] = true
		}
	}
	for _, wantSvc := range []string{"lambda", "elasticloadbalancing", "ec2", "cloudtrail", "ecr", "ecs", "eks"} {
		if !seen[wantSvc] {
			t.Fatalf("expected denied audit_events row for service %q, got services: %v", wantSvc, seen)
		}
	}
}
