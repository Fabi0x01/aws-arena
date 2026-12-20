package bff

import (
	"bytes"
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

func TestM19ReviewRegressions(t *testing.T) {
	// 1. isAWSErrorCode must not fall back to substring matching on valid JSON error payloads.
	t.Run("isAWSErrorCode_json_no_false_positive", func(t *testing.T) {
		body := `{"__type":"AccessDeniedException","message":"User is not authorized to perform ecr:GetRepositoryPolicy; not RepositoryPolicyNotFoundException"}`
		if isAWSErrorCode(body, "RepositoryPolicyNotFoundException") {
			t.Fatalf("expected false for AccessDeniedException mentioning RepositoryPolicyNotFoundException in message")
		}
		if !isAWSErrorCode(body, "AccessDeniedException") {
			t.Fatalf("expected true for matching __type")
		}
		codeBody := `{"Code":"LifecyclePolicyNotFoundException","message":"not found"}`
		if !isAWSErrorCode(codeBody, "LifecyclePolicyNotFoundException") {
			t.Fatalf("expected true for matching Code")
		}
		xmlBody := `<ErrorResponse><Error><Code>LoadBalancerNotFound</Code><Message>not found</Message></Error></ErrorResponse>`
		if !isAWSErrorCode(xmlBody, "LoadBalancerNotFound") {
			t.Fatalf("expected true for non-JSON XML body")
		}
	})

	// 2. gateway.ClassifyRequest extracts full task ARNs from ecs:DescribeTasks payload["tasks"].
	t.Run("gateway_ecs_describe_tasks_arns", func(t *testing.T) {
		taskARN := "arn:aws:ecs:us-east-1:111111111111:task/m19-cl/abc123"
		body := []byte(`{"cluster":"m19-cl","tasks":["` + taskARN + `","short-id"]}`)
		req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		req.Header.Set("X-Amz-Target", "AmazonEC2ContainerServiceV20141113.DescribeTasks")
		gateway.SignRequestV4(req, body, "AKIAEXAMPLE", "SECRETEXAMPLE", "us-east-1", "ecs", time.Now().UTC())
		parsed, err := gateway.ClassifyRequest(req, body)
		if err != nil {
			t.Fatalf("ClassifyRequest: %v", err)
		}
		found := false
		for _, arn := range parsed.ResourceARNs {
			if arn == taskARN {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected task ARN %q in ResourceARNs, got: %v", taskARN, parsed.ResourceARNs)
		}
	})

	dir := t.TempDir()
	d, err := db.Open(filepath.Join(dir, "bff-m19-reg.db"))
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
	elbStore := elbv2.NewStore(d)
	elbSvc := elbv2.NewService(elbStore, ec2Store, rec, fake)
	ecrSvc := ecr.NewService(ecr.NewStore(d), iamStore, eval, dir, "127.0.0.1:5000", func() string { return sess.ID })
	ecsSvc := ecs.NewService(ecs.NewStore(d), fake, ec2Store, rec, stsSvc, iamStore, eval, ecrSvc, elbSvc)

	_, _ = iamStore.CreateRole(ctx, sess.ID, "111111111111", "ArenaAdmin", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"AWS": "*"}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
	})
	_ = iamStore.PutInlinePolicy(ctx, sess.ID, sess.StartingPrincipalARN, "AdminFull", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	noFamRoleARN, err := iamStore.CreateRole(ctx, sess.ID, "111111111111", "NoECSFamilies", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"AWS": sess.StartingPrincipalARN}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
	})
	if err != nil {
		t.Fatalf("CreateRole NoECSFamilies: %v", err)
	}
	_ = iamStore.PutInlinePolicy(ctx, sess.ID, noFamRoleARN, "AllowTDNoFam", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{
			{Effect: "Allow", Action: iam.StringOrSlice{"ecs:ListTaskDefinitions", "ecs:DescribeTaskDefinition"}, Resource: iam.StringOrSlice{"*"}},
			{Effect: "Deny", Action: iam.StringOrSlice{"ecs:ListTaskDefinitionFamilies"}, Resource: iam.StringOrSlice{"*"}},
		},
	})
	eval.Invalidate(sess.ID)
	adminCaller, _ := stsSvc.SeedPrincipal(ctx, sess.ID, "111111111111", sess.StartingPrincipalARN, false)
	noFamCaller, err := stsSvc.AssumeRoleInternal(ctx, adminCaller, noFamRoleARN, "nofam", "", "", 3600)
	if err != nil {
		t.Fatalf("AssumeRoleInternal: %v", err)
	}

	// Seed VPC/subnet/LB/TG with full metadata + attributes + tags.
	_ = ec2Store.Put(ctx, sess.ID, "111111111111", "us-east-1", "vpc", "vpc-reg", ec2cp.VPC{
		ID: "vpc-reg", AccountID: "111111111111", Region: "us-east-1", CidrBlock: "10.30.0.0/16", State: "available",
	})
	_ = ec2Store.Put(ctx, sess.ID, "111111111111", "us-east-1", "subnet", "sub-reg-1", ec2cp.Subnet{
		ID: "sub-reg-1", VpcID: "vpc-reg", AccountID: "111111111111", Region: "us-east-1", CidrBlock: "10.30.1.0/24", AvailabilityZone: "us-east-1a",
	})
	lbARN := "arn:aws:elasticloadbalancing:us-east-1:111111111111:loadbalancer/app/reg-lb/1234"
	tgARN := "arn:aws:elasticloadbalancing:us-east-1:111111111111:targetgroup/reg-tg/5678"
	_ = elbStore.Put(ctx, sess.ID, "111111111111", "us-east-1", "lb", lbARN, elbv2.LoadBalancer{
		ARN: lbARN, Name: "reg-lb", AccountID: "111111111111", Region: "us-east-1", Type: "application", Scheme: "internet-facing",
		VpcID: "vpc-reg", SubnetIDs: []string{"sub-reg-1"}, SecurityGroupIDs: []string{"sg-reg-1"}, State: "active",
		Attributes: map[string]string{"idle_timeout.timeout_seconds": "90"},
		Tags:       map[string]string{"env": "test"},
	})
	_ = elbStore.Put(ctx, sess.ID, "111111111111", "us-east-1", "tg", tgARN, elbv2.TargetGroup{
		ARN: tgARN, Name: "reg-tg", AccountID: "111111111111", Region: "us-east-1", Protocol: "HTTP", Port: 8080,
		VpcID: "vpc-reg", TargetType: "ip", HealthCheckPath: "/ready", HealthCheckPort: 8081,
		HealthCheckIntervalSeconds: 15, HealthCheckTimeoutSeconds: 4,
		HealthyThresholdCount: 2, UnhealthyThresholdCount: 3, MatcherHTTPCode: "200-299",
		Attributes: map[string]string{"deregistration_delay.timeout_seconds": "120"},
		Tags:       map[string]string{"tier": "api"},
	})

	// Seed ECS cluster, task definition, and tasks with private IP in Containers[].NetworkInterfaces[] and Attachments[].Details[].
	clARN := "arn:aws:ecs:us-east-1:111111111111:cluster/reg-cl"
	tdARN := "arn:aws:ecs:us-east-1:111111111111:task-definition/reg-fam:1"
	_ = ecsSvc.Store().Put(ctx, sess.ID, "111111111111", "us-east-1", "cluster", clARN, ecs.Cluster{
		ClusterArn: clARN, ClusterName: "reg-cl", Status: "ACTIVE", AccountID: "111111111111", Region: "us-east-1",
	})
	_ = ecsSvc.Store().Put(ctx, sess.ID, "111111111111", "us-east-1", "taskdef", tdARN, ecs.TaskDefinition{
		TaskDefinitionArn: tdARN, Family: "reg-fam", Revision: 1, Status: "ACTIVE", NetworkMode: "awsvpc",
		AccountID: "111111111111", Region: "us-east-1",
	})
	_ = ecsSvc.Store().PutTask(ctx, sess.ID, ecs.Task{
		TaskArn:           "arn:aws:ecs:us-east-1:111111111111:task/reg-cl/t-ni",
		ClusterArn:        clARN,
		TaskDefinitionArn: tdARN,
		LastStatus:        "RUNNING",
		AccountID:         "111111111111",
		Region:            "us-east-1",
		Containers: []ecs.TaskContainer{{
			Name:              "app",
			NetworkInterfaces: []ecs.NetworkInterface{{PrivateIpv4Address: "10.30.1.42"}},
		}},
	})
	_ = ecsSvc.Store().PutTask(ctx, sess.ID, ecs.Task{
		TaskArn:           "arn:aws:ecs:us-east-1:111111111111:task/reg-cl/t-att",
		ClusterArn:        clARN,
		TaskDefinitionArn: tdARN,
		LastStatus:        "RUNNING",
		AccountID:         "111111111111",
		Region:            "us-east-1",
		Attachments: []ecs.TaskAttachment{{
			Type:    "ElasticNetworkInterface",
			Status:  "ATTACHED",
			Details: []ecs.KeyValuePair{{Name: "privateIPv4Address", Value: "10.30.1.99"}},
		}},
	})

	gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, d, map[string]gateway.ServiceHandler{
		"ec2":                  ec2Svc,
		"elasticloadbalancing": elbSvc,
		"ecs":                  ecsSvc,
	})
	reg, _ := registry.Load(filepath.Join("..", "..", "..", "registry", "capabilities.yaml"))
	h := New(Deps{
		Sessions:      sm,
		Registry:      reg,
		IAMStore:      iamStore,
		STS:           stsSvc,
		EC2Store:      ec2Store,
		Gateway:       gw,
		ELBv2:         elbSvc,
		TCPProxies:    elbSvc.TCPProxies(),
		ECS:           ecsSvc,
		DefaultCaller: func(string) *sts.CallerIdentity { return adminCaller },
	})
	doReq := func(handler *Handler, caller *sts.CallerIdentity, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = sess.ID + ".console.localhost:8080"
		if caller != nil {
			req.AddCookie(&http.Cookie{Name: consoleCookieName, Value: caller.AccessKeyID})
		}
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr
	}

	// 3. elbv2/overview preserves LB subnets/SGs/attrs/tags and TG health check metadata/attrs/tags.
	t.Run("elbv2_overview_metadata", func(t *testing.T) {
		rr := doReq(h, adminCaller, http.MethodGet, "/api/console/elbv2/overview?region=us-east-1", "")
		if rr.Code != http.StatusOK {
			t.Fatalf("elbv2/overview: %d %s", rr.Code, rr.Body.String())
		}
		var resp struct {
			LoadBalancers []elbv2.LoadBalancer `json:"load_balancers"`
			TargetGroups  []elbv2.TargetGroup  `json:"target_groups"`
			Errors        map[string]string    `json:"errors"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(resp.Errors) > 0 {
			t.Fatalf("unexpected errors: %+v", resp.Errors)
		}
		if len(resp.LoadBalancers) != 1 {
			t.Fatalf("expected 1 LB, got %d", len(resp.LoadBalancers))
		}
		lb := resp.LoadBalancers[0]
		if len(lb.SubnetIDs) != 1 || lb.SubnetIDs[0] != "sub-reg-1" {
			t.Fatalf("expected subnet_ids [sub-reg-1], got %v", lb.SubnetIDs)
		}
		if len(lb.SecurityGroupIDs) != 1 || lb.SecurityGroupIDs[0] != "sg-reg-1" {
			t.Fatalf("expected security_group_ids [sg-reg-1], got %v", lb.SecurityGroupIDs)
		}
		if lb.Attributes["idle_timeout.timeout_seconds"] != "90" {
			t.Fatalf("expected LB attribute idle_timeout=90, got %v", lb.Attributes)
		}
		if lb.Tags["env"] != "test" {
			t.Fatalf("expected LB tag env=test, got %v", lb.Tags)
		}
		if len(resp.TargetGroups) != 1 {
			t.Fatalf("expected 1 TG, got %d", len(resp.TargetGroups))
		}
		tg := resp.TargetGroups[0]
		if tg.HealthCheckPort != 8081 || tg.HealthCheckIntervalSeconds != 15 || tg.HealthCheckTimeoutSeconds != 4 ||
			tg.HealthyThresholdCount != 2 || tg.UnhealthyThresholdCount != 3 || tg.MatcherHTTPCode != "200-299" {
			t.Fatalf("unexpected TG health check fields: %+v", tg)
		}
		if tg.Attributes["deregistration_delay.timeout_seconds"] != "120" {
			t.Fatalf("expected TG attribute deregistration_delay=120, got %v", tg.Attributes)
		}
		if tg.Tags["tier"] != "api" {
			t.Fatalf("expected TG tag tier=api, got %v", tg.Tags)
		}
	})

	// 4. ecs/overview derives privateIp from Containers[].NetworkInterfaces[] and Attachments[].Details[].
	t.Run("ecs_overview_private_ip", func(t *testing.T) {
		rr := doReq(h, adminCaller, http.MethodGet, "/api/console/ecs/overview?region=us-east-1", "")
		if rr.Code != http.StatusOK {
			t.Fatalf("ecs/overview: %d %s", rr.Code, rr.Body.String())
		}
		var resp struct {
			Tasks []struct {
				TaskArn   string `json:"taskArn"`
				PrivateIP string `json:"privateIp"`
			} `json:"tasks"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		ips := map[string]string{}
		for _, tk := range resp.Tasks {
			ips[tk.TaskArn] = tk.PrivateIP
		}
		if got := ips["arn:aws:ecs:us-east-1:111111111111:task/reg-cl/t-ni"]; got != "10.30.1.42" {
			t.Fatalf("expected NI privateIp 10.30.1.42, got %q (all: %v)", got, ips)
		}
		if got := ips["arn:aws:ecs:us-east-1:111111111111:task/reg-cl/t-att"]; got != "10.30.1.99" {
			t.Fatalf("expected Attachment privateIp 10.30.1.99, got %q (all: %v)", got, ips)
		}
	})

	// 5. ecs/overview leaves families empty when ecs:ListTaskDefinitionFamilies is denied.
	t.Run("ecs_overview_families_denied", func(t *testing.T) {
		rr := doReq(h, noFamCaller, http.MethodGet, "/api/console/ecs/overview?region=us-east-1", "")
		if rr.Code != http.StatusOK {
			t.Fatalf("ecs/overview: %d %s", rr.Code, rr.Body.String())
		}
		var resp struct {
			TaskDefinitions []ecs.TaskDefinition `json:"task_definitions"`
			Families        []string             `json:"families"`
			Errors          map[string]string    `json:"errors"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if strings.TrimSpace(resp.Errors["families"]) == "" {
			t.Fatalf("expected errors[families] when denied, got: %v", resp.Errors)
		}
		if len(resp.TaskDefinitions) != 1 {
			t.Fatalf("expected 1 task definition, got %d", len(resp.TaskDefinitions))
		}
		if len(resp.Families) != 0 {
			t.Fatalf("expected empty families when ListTaskDefinitionFamilies is denied, got %v", resp.Families)
		}
	})

	// 6. data/tcp-proxy/attach and host-port fail closed with 503 when Gateway == nil.
	t.Run("tcp_proxy_fails_closed_without_gateway", func(t *testing.T) {
		noGWHandler := New(Deps{
			Sessions:      sm,
			Registry:      reg,
			IAMStore:      iamStore,
			STS:           stsSvc,
			EC2Store:      ec2Store,
			TCPProxies:    elbSvc.TCPProxies(),
			DefaultCaller: func(string) *sts.CallerIdentity { return adminCaller },
		})
		for _, tc := range []struct{ path, body string }{
			{"/api/console/data/tcp-proxy/attach?region=us-east-1", `{"kind":"rds","resource_id":"db-1","subnet_id":"sub-reg-1","listen_port":5432,"upstream_addr":"127.0.0.1:5432"}`},
			{"/api/console/data/tcp-proxy/host-port?region=us-east-1", `{"id":"px-1","host_port":15432}`},
		} {
			rr := doReq(noGWHandler, adminCaller, http.MethodPost, tc.path, tc.body)
			if rr.Code != http.StatusServiceUnavailable {
				t.Fatalf("expected 503 for %s with Gateway==nil, got %d: %s", tc.path, rr.Code, rr.Body.String())
			}
		}
	})
}
