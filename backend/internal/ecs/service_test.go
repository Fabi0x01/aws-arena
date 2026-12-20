package ecs

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/ecr"
	"github.com/Fabi0x01/aws-arena/backend/internal/elbv2"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/reconciler"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func setupECS(t *testing.T) (*Service, *dockerctl.FakeClient, *ec2cp.Store, *elbv2.Service, *iam.Store, *iam.Evaluator, *sts.CallerIdentity) {
	t.Helper()
	dir := t.TempDir()
	d, err := db.Open(filepath.Join(dir, "ecs.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	fake := dockerctl.NewFakeClient()
	fake.ExecFn = func(_ context.Context, _ string, cmd []string) (string, string, int, error) {
		if len(cmd) > 0 && cmd[0] == "curl" {
			return "200", "", 0, nil
		}
		return "", "", 0, nil
	}
	ec2Store := ec2cp.NewStore(d)
	rec := reconciler.New(fake, ec2Store, reconciler.Config{RouterImage: "aws-arena/vpc-router:local"})
	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	stsSvc := sts.NewService(d, iamStore, eval)
	sid := "s-ecs-1"
	acct := "111111111111"
	ecrSvc := ecr.NewService(ecr.NewStore(d), iamStore, eval, dir, "127.0.0.1:5000", func() string { return sid })
	elbSvc := elbv2.NewService(elbv2.NewStore(d), ec2Store, rec, fake)
	ecsSvc := NewService(NewStore(d), fake, ec2Store, rec, stsSvc, iamStore, eval, ecrSvc, elbSvc)
	elbSvc.SetIPTargetResolver(ecsSvc.ResolveIPTarget)

	ctx := context.Background()
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", AccountID: acct, Region: "us-east-1", CidrBlock: "10.0.0.0/16"})
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "subnet", "sub-1", ec2cp.Subnet{ID: "sub-1", VpcID: "vpc-1", AccountID: acct, Region: "us-east-1", CidrBlock: "10.0.1.0/24", RouterIP: "10.0.1.1"})
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "sg", "sg-app", ec2cp.SecurityGroup{
		ID: "sg-app", VpcID: "vpc-1", AccountID: acct, Region: "us-east-1",
		Ingress: []ec2cp.SGRule{{Protocol: "tcp", FromPort: 80, ToPort: 80, CidrIP: "0.0.0.0/0"}},
	})
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "rtb", "rtb-main", ec2cp.RouteTable{
		ID: "rtb-main", VpcID: "vpc-1", IsMain: true,
		Routes: []ec2cp.Route{{DestinationCidrBlock: "10.0.0.0/16", GatewayID: "local"}},
	})

	caller := &sts.CallerIdentity{SessionID: sid, AccountID: acct, PrincipalARN: "arn:aws:iam::" + acct + ":role/Admin"}
	_, _ = iamStore.CreateRole(ctx, sid, acct, "Admin", iam.PolicyDoc{})
	_ = iamStore.PutInlinePolicy(ctx, sid, caller.PrincipalARN, "AllowPassRole", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"iam:PassRole"}, Resource: iam.StringOrSlice{"*"}}},
	})
	_, _ = iamStore.CreateRole(ctx, sid, acct, "ExecRole", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"Service": "ecs-tasks.amazonaws.com"}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
	})
	_, _ = iamStore.CreateRole(ctx, sid, acct, "TaskRole", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"Service": "ecs-tasks.amazonaws.com"}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
	})
	_ = iamStore.PutInlinePolicy(ctx, sid, "arn:aws:iam::"+acct+":role/TaskRole", "AllowS3", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"s3:GetObject"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sid)
	return ecsSvc, fake, ec2Store, elbSvc, iamStore, eval, caller
}

func callECS(svc *Service, caller *sts.CallerIdentity, op string, body any) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw))
	req.Header.Set("X-Amz-Target", "AmazonEC2ContainerServiceV20141113."+op)
	req.Header.Set("Content-Type", "application/x-amz-json-1.1")
	p := &gateway.ParsedRequest{Service: "ecs", Operation: op, Action: "ecs:" + op, Region: "us-east-1", Protocol: "json-1.1", RawBody: raw}
	rr := httptest.NewRecorder()
	svc.HandleAWS(rr, req, p, caller)
	return rr
}

func TestECSServiceALBLogsAndRoles(t *testing.T) {
	svc, fake, ec2Store, elbSvc, iamStore, eval, caller := setupECS(t)
	ctx := context.Background()
	sid := caller.SessionID
	acct := caller.AccountID

	// Capture shipped logs.
	var mu sync.Mutex
	var logMsgs []string
	svc.SetLogSink(func(_ context.Context, _, _, _, grp, stream, msg string) {
		mu.Lock()
		logMsgs = append(logMsgs, grp+":"+stream+":"+msg)
		mu.Unlock()
	})

	// Create cluster + IP target group.
	clRes := callECS(svc, caller, "CreateCluster", map[string]any{"clusterName": "web"})
	if clRes.Code != http.StatusOK {
		t.Fatalf("CreateCluster failed: %d %s", clRes.Code, clRes.Body.String())
	}
	tgARN := "arn:aws:elasticloadbalancing:us-east-1:" + acct + ":targetgroup/ecs-tg/abc123"
	_ = elbSvc.Store().Put(ctx, sid, acct, "us-east-1", "tg", tgARN, elbv2.TargetGroup{
		ARN: tgARN, Name: "ecs-tg", AccountID: acct, Region: "us-east-1",
		Protocol: "HTTP", Port: 80, VpcID: "vpc-1", TargetType: "ip", HealthCheckPath: "/", HealthCheckPort: 80,
	})

	// Register ECR task def without executionRoleArn -> RunTask stops with error.
	callECS(svc, caller, "RegisterTaskDefinition", map[string]any{
		"family": "ecr-no-exec",
		"containerDefinitions": []map[string]any{{
			"name": "app", "image": "127.0.0.1:5000/" + acct + "/demo:v1",
		}},
	})
	rtFail := callECS(svc, caller, "RunTask", map[string]any{
		"cluster": "web", "taskDefinition": "ecr-no-exec",
		"networkConfiguration": map[string]any{"awsvpcConfiguration": map[string]any{"subnets": []string{"sub-1"}}},
	})
	if !strings.Contains(rtFail.Body.String(), "executionRoleArn is required") {
		t.Fatalf("expected missing executionRoleArn error, got %s", rtFail.Body.String())
	}

	// Register ECR task def WITH executionRoleArn on isolated private subnet (no IGW, no VPCE) -> fails pull.
	_ = iamStore.PutInlinePolicy(ctx, sid, "arn:aws:iam::"+acct+":role/ExecRole", "AllowECRAndLogs", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"ecr:*", "logs:*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sid)
	callECS(svc, caller, "RegisterTaskDefinition", map[string]any{
		"family":           "ecr-app",
		"executionRoleArn": "arn:aws:iam::" + acct + ":role/ExecRole",
		"taskRoleArn":      "arn:aws:iam::" + acct + ":role/TaskRole",
		"containerDefinitions": []map[string]any{{
			"name": "app", "image": "127.0.0.1:5000/" + acct + "/demo:v1",
			"portMappings":     []map[string]any{{"containerPort": 80}},
			"logConfiguration": map[string]any{"logDriver": "awslogs", "options": map[string]string{"awslogs-group": "/ecs/web"}},
		}},
	})
	rtNoVPCE := callECS(svc, caller, "RunTask", map[string]any{
		"cluster": "web", "taskDefinition": "ecr-app",
		"networkConfiguration": map[string]any{"awsvpcConfiguration": map[string]any{"subnets": []string{"sub-1"}, "securityGroups": []string{"sg-app"}}},
	})
	if !strings.Contains(rtNoVPCE.Body.String(), "ECR VPC endpoints") {
		t.Fatalf("expected private subnet missing VPCE error, got %s", rtNoVPCE.Body.String())
	}

	// Add both ecr.api and ecr.dkr Interface VPCEs -> CreateService launches task, registers IP target, injects ASIA creds!
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "vpce", "vpce-api", ec2cp.VpcEndpoint{ID: "vpce-api", VpcID: "vpc-1", ServiceName: "com.amazonaws.us-east-1.ecr.api", Type: "Interface", State: "available"})
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "vpce", "vpce-dkr", ec2cp.VpcEndpoint{ID: "vpce-dkr", VpcID: "vpc-1", ServiceName: "com.amazonaws.us-east-1.ecr.dkr", Type: "Interface", State: "available"})

	csRes := callECS(svc, caller, "CreateService", map[string]any{
		"cluster": "web", "serviceName": "web-svc", "taskDefinition": "ecr-app", "desiredCount": 1,
		"networkConfiguration": map[string]any{"awsvpcConfiguration": map[string]any{"subnets": []string{"sub-1"}, "securityGroups": []string{"sg-app"}}},
		"loadBalancers":        []map[string]any{{"targetGroupArn": tgARN, "containerName": "app", "containerPort": 80}},
	})
	if csRes.Code != http.StatusOK || !strings.Contains(csRes.Body.String(), `"runningCount":1`) {
		t.Fatalf("CreateService expected runningCount=1, got %d %s", csRes.Code, csRes.Body.String())
	}

	// Verify ELBv2 TargetGroup received the task's private IP.
	var tg elbv2.TargetGroup
	_, _ = elbSvc.Store().Get(ctx, sid, "tg", tgARN, &tg)
	if len(tg.Targets) != 1 || tg.Targets[0].Port != 80 {
		t.Fatalf("expected 1 registered IP target on port 80, got %+v", tg.Targets)
	}
	th := elbSvc.EvaluateTargetHealth(ctx, sid, tg)
	if len(th) != 1 || th[0].State != "healthy" {
		t.Fatalf("expected healthy ECS task IP target, got %+v", th)
	}

	// Verify ASIA TaskRole credentials injected & served on /internal/ecs/credentials/<tok>.
	var credURI string
	for _, spec := range fake.Containers {
		if spec.Labels["aws-arena.role"] == "ecs-task" {
			for _, e := range spec.Env {
				if strings.HasPrefix(e, "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI=") {
					credURI = strings.TrimPrefix(e, "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI=")
				}
			}
		}
	}
	if credURI == "" {
		t.Fatalf("expected AWS_CONTAINER_CREDENTIALS_RELATIVE_URI injected into ECS task container")
	}
	credReq := httptest.NewRequest(http.MethodGet, credURI, nil)
	credReq.RemoteAddr = tg.Targets[0].ID + ":12345"
	credRec := httptest.NewRecorder()
	svc.HandleContainerCredentials(credRec, credReq)
	if credRec.Code != http.StatusOK || !strings.Contains(credRec.Body.String(), `"AccessKeyId":"ASIA`) {
		t.Fatalf("container credentials endpoint failed: %d %s", credRec.Code, credRec.Body.String())
	}

	// Scale service to 0 -> stops task and deregisters IP target.
	zero := 0
	upRes := callECS(svc, caller, "UpdateService", map[string]any{"cluster": "web", "service": "web-svc", "desiredCount": zero})
	if upRes.Code != http.StatusOK || !strings.Contains(upRes.Body.String(), `"runningCount":0`) {
		t.Fatalf("UpdateService scale-down failed: %d %s", upRes.Code, upRes.Body.String())
	}
	var tg2 elbv2.TargetGroup
	_, _ = elbSvc.Store().Get(ctx, sid, "tg", tgARN, &tg2)
	if len(tg2.Targets) != 0 {
		t.Fatalf("expected IP target deregistered after scale-down, got %+v", tg2.Targets)
	}

	// StopSession cleans all containers.
	_ = svc.StopSession(ctx, sid)
	ctrs, _, _, _ := fake.ListByLabel(ctx, "aws-arena.role", "ecs-task")
	if len(ctrs) != 0 {
		t.Fatalf("expected 0 ECS task containers after StopSession, got %v", ctrs)
	}
}

func TestECSRemediationSecurityChecks(t *testing.T) {
	svc, _, ec2Store, _, iamStore, eval, caller := setupECS(t)
	ctx := context.Background()
	sid := caller.SessionID
	acct := caller.AccountID

	// parseECRImage matches alternate loopback and internal DNS names.
	for _, img := range []string{
		"127.0.0.1:5000/" + acct + "/app:v1",
		"127.0.0.2:5000/" + acct + "/app:v1",
		"[::1]:5000/" + acct + "/app:v1",
		"0.0.0.0:5000/" + acct + "/app:v1",
		"aws-arena-core:5000/" + acct + "/app:v1",
	} {
		ra, rn, ok := parseECRImage(img, "127.0.0.1:5000")
		if !ok || ra != acct || rn != "app" {
			t.Fatalf("parseECRImage(%q) = (%q, %q, %v), want (%q, app, true)", img, ra, rn, ok, acct)
		}
	}

	// RegisterTaskDefinition denies caller without iam:PassRole.
	noPass := &sts.CallerIdentity{SessionID: sid, AccountID: acct, PrincipalARN: "arn:aws:iam::" + acct + ":role/NoPass"}
	_, _ = iamStore.CreateRole(ctx, sid, acct, "NoPass", iam.PolicyDoc{})
	_ = iamStore.PutInlinePolicy(ctx, sid, noPass.PrincipalARN, "ECSOnly", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"ecs:*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sid)
	denied := callECS(svc, noPass, "RegisterTaskDefinition", map[string]any{
		"family":           "denied-td",
		"executionRoleArn": "arn:aws:iam::" + acct + ":role/ExecRole",
		"containerDefinitions": []map[string]any{{
			"name": "app", "image": "nginx:1.25-alpine",
		}},
	})
	if denied.Code != http.StatusForbidden {
		t.Fatalf("expected RegisterTaskDefinition 403 without iam:PassRole, got %d %s", denied.Code, denied.Body.String())
	}

	// awslogs requires executionRoleArn.
	callECS(svc, caller, "CreateCluster", map[string]any{"clusterName": "sec"})
	callECS(svc, caller, "RegisterTaskDefinition", map[string]any{
		"family": "logs-no-exec",
		"containerDefinitions": []map[string]any{{
			"name": "app", "image": "nginx:1.25-alpine",
			"logConfiguration": map[string]any{"logDriver": "awslogs", "options": map[string]string{"awslogs-group": "/ecs/sec"}},
		}},
	})
	logsFail := callECS(svc, caller, "RunTask", map[string]any{
		"cluster": "sec", "taskDefinition": "logs-no-exec",
		"networkConfiguration": map[string]any{"awsvpcConfiguration": map[string]any{"subnets": []string{"sub-1"}}},
	})
	if !strings.Contains(logsFail.Body.String(), "executionRoleArn is required for awslogs") {
		t.Fatalf("expected awslogs executionRoleArn error, got %s", logsFail.Body.String())
	}

	// Cross-account ECR pull denied without repo policy on target account.
	otherAcct := "222222222222"
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "vpce", "vpce-api", ec2cp.VpcEndpoint{ID: "vpce-api", VpcID: "vpc-1", ServiceName: "com.amazonaws.us-east-1.ecr.api", Type: "Interface", State: "available"})
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "vpce", "vpce-dkr", ec2cp.VpcEndpoint{ID: "vpce-dkr", VpcID: "vpc-1", ServiceName: "com.amazonaws.us-east-1.ecr.dkr", Type: "Interface", State: "available"})
	_ = iamStore.PutInlinePolicy(ctx, sid, "arn:aws:iam::"+acct+":role/ExecRole", "AllowECR", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"ecr:*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sid)
	callECS(svc, caller, "RegisterTaskDefinition", map[string]any{
		"family":           "x-acct-ecr",
		"executionRoleArn": "arn:aws:iam::" + acct + ":role/ExecRole",
		"containerDefinitions": []map[string]any{{
			"name": "app", "image": "127.0.0.1:5000/" + otherAcct + "/secret:v1",
		}},
	})
	xFail := callECS(svc, caller, "RunTask", map[string]any{
		"cluster": "sec", "taskDefinition": "x-acct-ecr",
		"networkConfiguration": map[string]any{"awsvpcConfiguration": map[string]any{"subnets": []string{"sub-1"}}},
	})
	if !strings.Contains(xFail.Body.String(), "AccessDeniedException") {
		t.Fatalf("expected cross-account ECR pull denied, got %s", xFail.Body.String())
	}

	// HandleContainerCredentials rejects expired tokens and inactive sessions.
	svc.credsMu.Lock()
	svc.taskCreds["tok-exp"] = taskCredEntry{
		SessionID:  sid,
		RoleARN:    "arn:aws:iam::" + acct + ":role/TaskRole",
		Creds:      &sts.CallerIdentity{SessionID: sid, AccountID: acct, AccessKeyID: "ASIAEXP", SecretAccessKey: "SEC", SessionToken: "TOK"},
		Expiration: "2000-01-01T00:00:00Z",
		ExpiresAt:  time.Now().UTC().Add(-1 * time.Hour),
	}
	svc.taskCreds["tok-ok"] = taskCredEntry{
		SessionID:  sid,
		RoleARN:    "arn:aws:iam::" + acct + ":role/TaskRole",
		Creds:      &sts.CallerIdentity{SessionID: sid, AccountID: acct, AccessKeyID: "ASIAOK", SecretAccessKey: "SEC", SessionToken: "TOK"},
		Expiration: "2099-01-01T00:00:00Z",
		ExpiresAt:  time.Now().UTC().Add(1 * time.Hour),
	}
	svc.credsMu.Unlock()

	expRR := httptest.NewRecorder()
	svc.HandleContainerCredentials(expRR, httptest.NewRequest(http.MethodGet, "/internal/ecs/credentials/tok-exp", nil))
	if expRR.Code != http.StatusNotFound && expRR.Code != http.StatusUnauthorized && expRR.Code != http.StatusForbidden {
		t.Fatalf("expected expired cred rejected, got %d %s", expRR.Code, expRR.Body.String())
	}
	svc.SetActiveSessionFunc(func() string { return "other-session" })
	inactRR := httptest.NewRecorder()
	svc.HandleContainerCredentials(inactRR, httptest.NewRequest(http.MethodGet, "/internal/ecs/credentials/tok-ok", nil))
	if inactRR.Code != http.StatusNotFound && inactRR.Code != http.StatusUnauthorized && inactRR.Code != http.StatusForbidden {
		t.Fatalf("expected inactive session cred rejected, got %d %s", inactRR.Code, inactRR.Body.String())
	}

	// RunTaskFromBridge rejects stopped sessions.
	if err := svc.StopSession(ctx, sid); err != nil {
		t.Fatalf("StopSession: %v", err)
	}
	if _, err := svc.RunTaskFromBridge(ctx, sid, acct, "us-east-1", RunTaskRequest{Cluster: "sec", TaskDefinition: "x-acct-ecr", Count: 1}); err == nil || !strings.Contains(err.Error(), "session stopped") {
		t.Fatalf("expected RunTaskFromBridge to reject stopped session, got %v", err)
	}
}
