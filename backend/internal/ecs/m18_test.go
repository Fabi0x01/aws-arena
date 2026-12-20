package ecs

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/ecr"
	"github.com/Fabi0x01/aws-arena/backend/internal/elbv2"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/reconciler"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type funcGWHandler func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool

func (f funcGWHandler) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	return f(w, r, p, caller)
}

type orderRecordingDocker struct {
	*dockerctl.FakeClient
	mu     sync.Mutex
	events []string
	failOn func(spec dockerctl.ContainerSpec) error
}

func (d *orderRecordingDocker) RunContainer(ctx context.Context, spec dockerctl.ContainerSpec) (string, error) {
	if d.failOn != nil {
		if err := d.failOn(spec); err != nil {
			return "", err
		}
	}
	id, err := d.FakeClient.RunContainer(ctx, spec)
	if err == nil {
		d.mu.Lock()
		d.events = append(d.events, "start:"+spec.Image+":"+id)
		d.mu.Unlock()
	}
	return id, err
}

func (d *orderRecordingDocker) StopRemoveContainer(ctx context.Context, idOrName string) error {
	d.mu.Lock()
	d.events = append(d.events, "stop:"+idOrName)
	d.mu.Unlock()
	return d.FakeClient.StopRemoveContainer(ctx, idOrName)
}

func setupECSM18(t *testing.T, secretHandler funcGWHandler) (*Service, *orderRecordingDocker, *db.Store, *ec2cp.Store, *elbv2.Service, *iam.Store, *iam.Evaluator, *sts.CallerIdentity, string) {
	t.Helper()
	dir := t.TempDir()
	d, err := db.Open(filepath.Join(dir, "ecs-m18.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })

	baseFake := dockerctl.NewFakeClient()
	baseFake.ExecFn = func(_ context.Context, _ string, cmd []string) (string, string, int, error) {
		line := strings.Join(cmd, " ")
		if strings.Contains(line, "ca.pem") {
			return "FAKECA", "", 0, nil
		}
		if strings.Contains(line, "emulator_credentials") {
			return "[default]\naws_access_key_id = emuak\naws_secret_access_key = emusk\n", "", 0, nil
		}
		return "200", "", 0, nil
	}
	fake := &orderRecordingDocker{FakeClient: baseFake}
	ec2Store := ec2cp.NewStore(d)
	rec := reconciler.New(fake, ec2Store, reconciler.Config{RouterImage: "aws-arena/vpc-router:local"})
	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	iamSvc := iam.NewService(iamStore, eval)
	stsSvc := sts.NewService(d, iamStore, eval)
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(d, fake, emu, nil)
	acct := "111111111111"
	reg := "us-east-1"
	ctx := context.Background()
	sess, err := sm.StartSession(ctx, arena.StartSessionRequest{
		AccountID:            acct,
		Regions:              []string{reg},
		StartingPrincipalARN: "arn:aws:iam::" + acct + ":role/Admin",
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	sid := sess.ID

	ecrSvc := ecr.NewService(ecr.NewStore(d), iamStore, eval, dir, "127.0.0.1:5000", func() string { return sid })
	elbSvc := elbv2.NewService(elbv2.NewStore(d), ec2Store, rec, fake)
	ecsSvc := NewService(NewStore(d), fake, ec2Store, rec, stsSvc, iamStore, eval, ecrSvc, elbSvc)
	ecsSvc.SetActiveSessionFunc(func() string { return sid })
	ecsSvc.SetTunnelTokenFunc(func(s string) string {
		if s == sid {
			return "tunnel-secret-tok"
		}
		return ""
	})
	if secretHandler != nil {
		extra := map[string]gateway.ServiceHandler{
			"ssm":            secretHandler,
			"secretsmanager": secretHandler,
		}
		gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, d, extra)
		ecsSvc.SetGateway(gw)
	}
	elbSvc.SetIPTargetResolver(ecsSvc.ResolveIPTarget)

	_ = ec2Store.Put(ctx, sid, acct, reg, "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", AccountID: acct, Region: reg, CidrBlock: "10.0.0.0/16"})
	_ = ec2Store.Put(ctx, sid, acct, reg, "subnet", "sub-1", ec2cp.Subnet{ID: "sub-1", VpcID: "vpc-1", AccountID: acct, Region: reg, CidrBlock: "10.0.1.0/24", AvailabilityZone: "us-east-1a", RouterIP: "10.0.1.1"})
	_ = ec2Store.Put(ctx, sid, acct, reg, "sg", "sg-app", ec2cp.SecurityGroup{
		ID: "sg-app", VpcID: "vpc-1", AccountID: acct, Region: reg,
		Ingress: []ec2cp.SGRule{{Protocol: "tcp", FromPort: 80, ToPort: 80, CidrIP: "0.0.0.0/0"}},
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
	_, _ = iamStore.CreateRole(ctx, sid, acct, "DeniedExecRole", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"Service": "ecs-tasks.amazonaws.com"}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
	})
	_, _ = iamStore.CreateRole(ctx, sid, acct, "TaskRole", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"Service": "ecs-tasks.amazonaws.com"}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
	})
	_ = iamStore.PutInlinePolicy(ctx, sid, "arn:aws:iam::"+acct+":role/ExecRole", "AllowSecrets", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"ssm:GetParameter", "secretsmanager:GetSecretValue"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sid)
	return ecsSvc, fake, d, ec2Store, elbSvc, iamStore, eval, caller, "tunnel-secret-tok"
}

func TestM18ECSEntryPointSecretsRedactionAndIAM(t *testing.T) {
	ssmSecret := "SUPER_SECRET_SSM_VALUE_987"
	smSecret := "SUPER_SECRET_JSON_PASS_456"
	var sawDecrypt bool
	var sawStage string
	handler := funcGWHandler(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
		switch p.Service {
		case "ssm":
			var req struct {
				Name           string `json:"Name"`
				WithDecryption bool   `json:"WithDecryption"`
			}
			_ = json.Unmarshal(p.RawBody, &req)
			if req.WithDecryption {
				sawDecrypt = true
			}
			if req.Name == "/app/api-key" || req.Name == "app/api-key" {
				w.Header().Set("Content-Type", "application/x-amz-json-1.1")
				_ = json.NewEncoder(w).Encode(map[string]any{"Parameter": map[string]any{"Value": ssmSecret}})
				return true
			}
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"__type":"ParameterNotFound"}`))
			return true
		case "secretsmanager":
			var req struct {
				SecretId     string `json:"SecretId"`
				VersionStage string `json:"VersionStage"`
			}
			_ = json.Unmarshal(p.RawBody, &req)
			sawStage = req.VersionStage
			w.Header().Set("Content-Type", "application/x-amz-json-1.1")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"SecretString": fmt.Sprintf(`{"password":%q,"user":"admin"}`, smSecret),
			})
			return true
		}
		return false
	})

	svc, fake, d, _, _, _, _, caller, _ := setupECSM18(t, handler)
	acct := caller.AccountID
	sid := caller.SessionID
	ctx := context.Background()

	callECS(svc, caller, "CreateCluster", map[string]any{"clusterName": "m18-cl"})

	// 1. EntryPoint + valid SSM & Secrets Manager (:json-key:version-stage:) resolution.
	callECS(svc, caller, "RegisterTaskDefinition", map[string]any{
		"family":           "sec-ok",
		"executionRoleArn": "arn:aws:iam::" + acct + ":role/ExecRole",
		"containerDefinitions": []map[string]any{{
			"name":       "app",
			"image":      "alpine:3.21",
			"entryPoint": []string{"/usr/bin/custom-init", "--serve"},
			"command":    []string{"--port", "8080"},
			"secrets": []map[string]string{
				{"name": "API_KEY", "valueFrom": "arn:aws:ssm:us-east-1:" + acct + ":parameter/app/api-key"},
				{"name": "DB_PASS", "valueFrom": "arn:aws:secretsmanager:us-east-1:" + acct + ":secret:db-AbCdEf:password:AWSCURRENT:"},
			},
		}},
	})
	rtOK := callECS(svc, caller, "RunTask", map[string]any{
		"cluster":        "m18-cl",
		"taskDefinition": "sec-ok",
		"networkConfiguration": map[string]any{
			"awsvpcConfiguration": map[string]any{"subnets": []string{"sub-1"}, "assignPublicIp": "ENABLED"},
		},
	})
	var okOut struct {
		Tasks []Task `json:"tasks"`
	}
	if err := json.Unmarshal(rtOK.Body.Bytes(), &okOut); err != nil || len(okOut.Tasks) != 1 || okOut.Tasks[0].LastStatus != "RUNNING" {
		t.Fatalf("expected RUNNING task, got %d %s", rtOK.Code, rtOK.Body.String())
	}
	if !sawDecrypt || sawStage != "AWSCURRENT" {
		t.Fatalf("expected SSM WithDecryption=true and SM VersionStage=AWSCURRENT, got decrypt=%v stage=%q", sawDecrypt, sawStage)
	}

	// Verify Entrypoint & resolved secrets injected into container spec.
	var spec dockerctl.ContainerSpec
	for _, s := range fake.Containers {
		if s.Labels["aws-arena.role"] == "ecs-task" {
			spec = s
			break
		}
	}
	if !slices.Equal(spec.Entrypoint, []string{"/usr/bin/custom-init", "--serve"}) {
		t.Fatalf("expected Entrypoint propagated, got %v", spec.Entrypoint)
	}
	if !slices.Contains(spec.Env, "API_KEY="+ssmSecret) || !slices.Contains(spec.Env, "DB_PASS="+smSecret) {
		t.Fatalf("expected resolved secrets in container env")
	}

	// CRITICAL: Neither secret value may appear in DescribeTasks OR persisted SQLite ecs_resources rows!
	descRec := callECS(svc, caller, "DescribeTasks", map[string]any{"cluster": "m18-cl", "tasks": []string{okOut.Tasks[0].TaskArn}})
	if strings.Contains(descRec.Body.String(), ssmSecret) || strings.Contains(descRec.Body.String(), smSecret) {
		t.Fatalf("secret leaked in DescribeTasks!")
	}
	rows, err := d.DB().QueryContext(ctx, `SELECT data_json FROM ecs_resources WHERE session_id=?`, sid)
	if err != nil {
		t.Fatalf("query ecs_resources: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		_ = rows.Scan(&raw)
		if strings.Contains(raw, ssmSecret) || strings.Contains(raw, smSecret) {
			t.Fatalf("secret leaked in persisted SQLite ecs_resources row!")
		}
	}

	// Verify AssignPublicIp: ENABLED attachment details.
	var foundPubIP string
	for _, att := range okOut.Tasks[0].Attachments {
		for _, kv := range att.Details {
			if kv.Name == "publicIPv4Address" {
				foundPubIP = kv.Value
			}
		}
	}
	if !strings.HasPrefix(foundPubIP, "198.51.100.") {
		t.Fatalf("expected deterministic 198.51.100.x publicIPv4Address in attachment details, got %+v", okOut.Tasks[0].Attachments)
	}

	// 2. Fail closed when ExecutionRoleArn is missing.
	callECS(svc, caller, "RegisterTaskDefinition", map[string]any{
		"family": "sec-no-exec",
		"containerDefinitions": []map[string]any{{
			"name":    "app",
			"image":   "alpine:3.21",
			"secrets": []map[string]string{{"name": "API_KEY", "valueFrom": "/app/api-key"}},
		}},
	})
	rtNoExec := callECS(svc, caller, "RunTask", map[string]any{"cluster": "m18-cl", "taskDefinition": "sec-no-exec"})
	if !strings.Contains(rtNoExec.Body.String(), "executionRoleArn is required") {
		t.Fatalf("expected fail-closed missing executionRoleArn, got %s", rtNoExec.Body.String())
	}

	// 3. Fail closed when ExecutionRoleArn is denied by IAM.
	callECS(svc, caller, "RegisterTaskDefinition", map[string]any{
		"family":           "sec-denied",
		"executionRoleArn": "arn:aws:iam::" + acct + ":role/DeniedExecRole",
		"containerDefinitions": []map[string]any{{
			"name":    "app",
			"image":   "alpine:3.21",
			"secrets": []map[string]string{{"name": "API_KEY", "valueFrom": "/app/api-key"}},
		}},
	})
	rtDenied := callECS(svc, caller, "RunTask", map[string]any{"cluster": "m18-cl", "taskDefinition": "sec-denied"})
	if !strings.Contains(rtDenied.Body.String(), `"lastStatus":"STOPPED"`) || !strings.Contains(rtDenied.Body.String(), "access denied") {
		t.Fatalf("expected fail-closed IAM denied, got %s", rtDenied.Body.String())
	}
	if strings.Contains(rtDenied.Body.String(), ssmSecret) {
		t.Fatalf("secret leaked in failure response!")
	}

	// 4. Fail closed on cross-account secret ARN.
	callECS(svc, caller, "RegisterTaskDefinition", map[string]any{
		"family":           "sec-xacct",
		"executionRoleArn": "arn:aws:iam::" + acct + ":role/ExecRole",
		"containerDefinitions": []map[string]any{{
			"name":    "app",
			"image":   "alpine:3.21",
			"secrets": []map[string]string{{"name": "OTHER", "valueFrom": "arn:aws:secretsmanager:us-east-1:222222222222:secret:other"}},
		}},
	})
	rtXAcct := callECS(svc, caller, "RunTask", map[string]any{"cluster": "m18-cl", "taskDefinition": "sec-xacct"})
	if !strings.Contains(rtXAcct.Body.String(), "cross-account secret denied") {
		t.Fatalf("expected cross-account secret denied, got %s", rtXAcct.Body.String())
	}
}

func TestM18ECSRollingUpdateService(t *testing.T) {
	svc, fake, _, _, _, _, _, caller, _ := setupECSM18(t, nil)
	callECS(svc, caller, "CreateCluster", map[string]any{"clusterName": "roll-cl"})
	callECS(svc, caller, "RegisterTaskDefinition", map[string]any{
		"family":               "app",
		"containerDefinitions": []map[string]any{{"name": "web", "image": "app:v1"}},
	})
	callECS(svc, caller, "RegisterTaskDefinition", map[string]any{
		"family":               "app",
		"containerDefinitions": []map[string]any{{"name": "web", "image": "app:v2"}},
	})
	csRec := callECS(svc, caller, "CreateService", map[string]any{
		"cluster":        "roll-cl",
		"serviceName":    "web",
		"taskDefinition": "app:1",
		"desiredCount":   1,
	})
	if csRec.Code != http.StatusOK || !strings.Contains(csRec.Body.String(), `"runningCount":1`) {
		t.Fatalf("CreateService failed: %d %s", csRec.Code, csRec.Body.String())
	}

	fake.mu.Lock()
	fake.events = nil
	fake.mu.Unlock()

	// Update to app:2 -> new v2 container MUST start before old v1 container stops!
	upRec := callECS(svc, caller, "UpdateService", map[string]any{
		"cluster":        "roll-cl",
		"service":        "web",
		"taskDefinition": "app:2",
	})
	if upRec.Code != http.StatusOK || !strings.Contains(upRec.Body.String(), `"runningCount":1`) {
		t.Fatalf("UpdateService failed: %d %s", upRec.Code, upRec.Body.String())
	}
	fake.mu.Lock()
	ev := append([]string(nil), fake.events...)
	fake.mu.Unlock()
	if len(ev) != 2 || !strings.HasPrefix(ev[0], "start:app:v2:") || !strings.HasPrefix(ev[1], "stop:") {
		t.Fatalf("expected rolling start(v2) BEFORE stop(v1), got events=%v", ev)
	}

	// forceNewDeployment replaces running v2 task with a new v2 task (start before stop).
	fake.mu.Lock()
	fake.events = nil
	fake.mu.Unlock()
	forceRec := callECS(svc, caller, "UpdateService", map[string]any{
		"cluster":            "roll-cl",
		"service":            "web",
		"forceNewDeployment": true,
	})
	if forceRec.Code != http.StatusOK || !strings.Contains(forceRec.Body.String(), `"runningCount":1`) {
		t.Fatalf("forceNewDeployment failed: %d %s", forceRec.Code, forceRec.Body.String())
	}
	fake.mu.Lock()
	ev = append([]string(nil), fake.events...)
	fake.mu.Unlock()
	if len(ev) != 2 || !strings.HasPrefix(ev[0], "start:app:v2:") || !strings.HasPrefix(ev[1], "stop:") {
		t.Fatalf("expected forceNewDeployment start BEFORE stop, got events=%v", ev)
	}
}

func TestM18ECSMetadataV4CredsAndTunnelAuth(t *testing.T) {
	svc, fake, _, _, _, _, _, caller, tunnelTok := setupECSM18(t, nil)
	acct := caller.AccountID
	callECS(svc, caller, "CreateCluster", map[string]any{"clusterName": "meta-cl"})
	callECS(svc, caller, "RegisterTaskDefinition", map[string]any{
		"family":               "meta-app",
		"taskRoleArn":          "arn:aws:iam::" + acct + ":role/TaskRole",
		"containerDefinitions": []map[string]any{{"name": "app", "image": "alpine:3.21"}},
	})
	rtRec := callECS(svc, caller, "RunTask", map[string]any{
		"cluster":        "meta-cl",
		"taskDefinition": "meta-app",
		"networkConfiguration": map[string]any{
			"awsvpcConfiguration": map[string]any{"subnets": []string{"sub-1"}},
		},
	})
	var rtOut struct {
		Tasks []Task `json:"tasks"`
	}
	_ = json.Unmarshal(rtRec.Body.Bytes(), &rtOut)
	if len(rtOut.Tasks) != 1 {
		t.Fatalf("RunTask failed: %s", rtRec.Body.String())
	}
	task := rtOut.Tasks[0]
	taskIP := task.Containers[0].NetworkInterfaces[0].PrivateIpv4Address

	var credURI, metaURI string
	for _, spec := range fake.Containers {
		if spec.Labels["aws-arena.role"] == "ecs-task" {
			for _, e := range spec.Env {
				if strings.HasPrefix(e, "AWS_ACCESS_KEY_ID=") || strings.HasPrefix(e, "AWS_SECRET_ACCESS_KEY=") || strings.HasPrefix(e, "AWS_SESSION_TOKEN=") {
					t.Fatalf("static AWS creds must be omitted when TaskRoleArn is set, found %s", e)
				}
				if strings.HasPrefix(e, "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI=") {
					credURI = strings.TrimPrefix(e, "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI=")
				}
				if strings.HasPrefix(e, "ECS_CONTAINER_METADATA_URI_V4=") {
					metaURI = strings.TrimPrefix(e, "ECS_CONTAINER_METADATA_URI_V4=")
				}
			}
		}
	}
	if !strings.HasPrefix(credURI, "/v2/credentials/") {
		t.Fatalf("expected /v2/credentials/<tok>, got %q", credURI)
	}
	metaPath := strings.TrimPrefix(metaURI, "http://169.254.170.2")
	if !strings.HasPrefix(metaPath, "/v4/") {
		t.Fatalf("expected http://169.254.170.2/v4/<tok>, got %q", metaURI)
	}

	// Spoofed X-Arena-Real-Source-IP with wrong/missing tunnel token -> 403.
	reqBadTok := httptest.NewRequest(http.MethodGet, credURI, nil)
	reqBadTok.Header.Set("X-Arena-Real-Source-IP", taskIP)
	reqBadTok.Header.Set("X-Arena-Tunnel-Token", "wrong-token")
	rrBadTok := httptest.NewRecorder()
	svc.HandleContainerCredentials(rrBadTok, reqBadTok)
	if rrBadTok.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for wrong tunnel token, got %d", rrBadTok.Code)
	}

	// Valid tunnel token but wrong source IP -> 403.
	reqBadIP := httptest.NewRequest(http.MethodGet, credURI, nil)
	reqBadIP.Header.Set("X-Arena-Real-Source-IP", "10.0.1.99")
	reqBadIP.Header.Set("X-Arena-Tunnel-Token", tunnelTok)
	rrBadIP := httptest.NewRecorder()
	svc.HandleContainerCredentials(rrBadIP, reqBadIP)
	if rrBadIP.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for mismatched source IP, got %d", rrBadIP.Code)
	}

	// Valid tunnel token + matching source IP -> 200 creds JSON.
	reqOK := httptest.NewRequest(http.MethodGet, credURI, nil)
	reqOK.Header.Set("X-Arena-Real-Source-IP", taskIP)
	reqOK.Header.Set("X-Arena-Tunnel-Token", tunnelTok)
	rrOK := httptest.NewRecorder()
	svc.HandleContainerCredentials(rrOK, reqOK)
	if rrOK.Code != http.StatusOK || !strings.Contains(rrOK.Body.String(), `"AccessKeyId":"ASIA`) {
		t.Fatalf("expected 200 ASIA creds, got %d %s", rrOK.Code, rrOK.Body.String())
	}

	// /v4/<tok> and /v4/<tok>/task with tunnel header auth.
	mReq := httptest.NewRequest(http.MethodGet, metaPath, nil)
	mReq.Header.Set("X-Arena-Real-Source-IP", taskIP)
	mReq.Header.Set("X-Arena-Tunnel-Token", tunnelTok)
	mRec := httptest.NewRecorder()
	svc.HandleTaskMetadataV4(mRec, mReq)
	if mRec.Code != http.StatusOK || !strings.Contains(mRec.Body.String(), `"KnownStatus":"RUNNING"`) || !strings.Contains(mRec.Body.String(), `"Image":"alpine:3.21"`) {
		t.Fatalf("expected v4 container metadata, got %d %s", mRec.Code, mRec.Body.String())
	}

	mtReq := httptest.NewRequest(http.MethodGet, metaPath+"/task", nil)
	mtReq.Header.Set("X-Arena-Real-Source-IP", taskIP)
	mtReq.Header.Set("X-Arena-Tunnel-Token", tunnelTok)
	mtRec := httptest.NewRecorder()
	svc.HandleTaskMetadataV4(mtRec, mtReq)
	if mtRec.Code != http.StatusOK || !strings.Contains(mtRec.Body.String(), `"Family":"meta-app"`) || !strings.Contains(mtRec.Body.String(), task.TaskArn) {
		t.Fatalf("expected v4 task metadata, got %d %s", mtRec.Code, mtRec.Body.String())
	}

	// Metadata v4 rejects wrong tunnel token.
	mtBad := httptest.NewRequest(http.MethodGet, metaPath+"/task", nil)
	mtBad.Header.Set("X-Arena-Real-Source-IP", taskIP)
	mtBad.Header.Set("X-Arena-Tunnel-Token", "bad")
	mtBadRec := httptest.NewRecorder()
	svc.HandleTaskMetadataV4(mtBadRec, mtBad)
	if mtBadRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bad tunnel token on v4 metadata, got %d", mtBadRec.Code)
	}

	// Direct calls omitting X-Arena-Real-Source-IP must fail closed on mismatched or unparseable RemoteAddr.
	directBad := httptest.NewRequest(http.MethodGet, credURI, nil)
	directBad.RemoteAddr = "10.0.1.99:54321"
	directBadRec := httptest.NewRecorder()
	svc.HandleContainerCredentials(directBadRec, directBad)
	if directBadRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for direct cred call with mismatched RemoteAddr, got %d", directBadRec.Code)
	}
	directInvalid := httptest.NewRequest(http.MethodGet, metaPath, nil)
	directInvalid.RemoteAddr = "not-an-ip"
	directInvalidRec := httptest.NewRecorder()
	svc.HandleTaskMetadataV4(directInvalidRec, directInvalid)
	if directInvalidRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for direct metadata call with unparseable RemoteAddr, got %d", directInvalidRec.Code)
	}
	directOK := httptest.NewRequest(http.MethodGet, credURI, nil)
	directOK.RemoteAddr = taskIP + ":54321"
	directOKRec := httptest.NewRecorder()
	svc.HandleContainerCredentials(directOKRec, directOK)
	if directOKRec.Code != http.StatusOK || !strings.Contains(directOKRec.Body.String(), `"AccessKeyId":"ASIA`) {
		t.Fatalf("expected 200 for direct cred call with matching RemoteAddr, got %d %s", directOKRec.Code, directOKRec.Body.String())
	}

	// StopTask cleans up both cred and metadata tokens.
	callECS(svc, caller, "StopTask", map[string]any{"cluster": "meta-cl", "task": task.TaskArn})
	rrAfter := httptest.NewRecorder()
	svc.HandleContainerCredentials(rrAfter, httptest.NewRequest(http.MethodGet, credURI, nil))
	if rrAfter.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after StopTask for creds, got %d", rrAfter.Code)
	}
	mtAfter := httptest.NewRecorder()
	svc.HandleTaskMetadataV4(mtAfter, httptest.NewRequest(http.MethodGet, metaPath, nil))
	if mtAfter.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after StopTask for v4 metadata, got %d", mtAfter.Code)
	}
}

func TestM18ECSEFSVolumesAndPathGuards(t *testing.T) {
	svc, fake, _, ec2Store, _, _, _, caller, _ := setupECSM18(t, nil)
	ctx := context.Background()
	sid := caller.SessionID
	acct := caller.AccountID
	callECS(svc, caller, "CreateCluster", map[string]any{"clusterName": "efs-cl"})

	// Seed an EFS mount target in (sid, acct, us-east-1) and another in a different region / account.
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "efs_mount_target", acct+"|us-east-1|fsmt-1111", map[string]any{
		"OwnerId": acct, "MountTargetId": "fsmt-1111", "FileSystemId": "fs-1111abcd", "_region": "us-east-1",
	})
	_ = ec2Store.Put(ctx, sid, acct, "us-west-2", "efs_mount_target", acct+"|us-west-2|fsmt-2222", map[string]any{
		"OwnerId": acct, "MountTargetId": "fsmt-2222", "FileSystemId": "fs-2222west", "_region": "us-west-2",
	})
	_ = ec2Store.Put(ctx, sid, "222222222222", "us-east-1", "efs_mount_target", "222222222222|us-east-1|fsmt-3333", map[string]any{
		"OwnerId": "222222222222", "MountTargetId": "fsmt-3333", "FileSystemId": "fs-3333xacct", "_region": "us-east-1",
	})

	// Valid EFS mount with readOnly=true.
	callECS(svc, caller, "RegisterTaskDefinition", map[string]any{
		"family": "efs-ok",
		"volumes": []map[string]any{{
			"name": "shared",
			"efsVolumeConfiguration": map[string]any{
				"fileSystemId":  "fs-1111abcd",
				"rootDirectory": "/data",
			},
		}},
		"containerDefinitions": []map[string]any{{
			"name":        "app",
			"image":       "alpine:3.21",
			"mountPoints": []map[string]any{{"sourceVolume": "shared", "containerPath": "/mnt/efs", "readOnly": true}},
		}},
	})
	rtOK := callECS(svc, caller, "RunTask", map[string]any{"cluster": "efs-cl", "taskDefinition": "efs-ok"})
	if !strings.Contains(rtOK.Body.String(), `"lastStatus":"RUNNING"`) {
		t.Fatalf("expected EFS task RUNNING, got %s", rtOK.Body.String())
	}
	wantVol := fmt.Sprintf("aws-arena-efs-%s-fs-1111abcd", sid)
	labels, ok := fake.Volumes[wantVol]
	if !ok || labels["aws-arena.session"] != sid || labels["aws-arena.role"] != "efs" || labels["aws-arena.efs"] != "fs-1111abcd" {
		t.Fatalf("expected labeled EFS volume %s, got %+v", wantVol, fake.Volumes)
	}
	var gotBinds []string
	for _, s := range fake.Containers {
		if s.Labels["aws-arena.role"] == "ecs-task" {
			gotBinds = s.Binds
		}
	}
	if !slices.Contains(gotBinds, wantVol+":/mnt/efs:ro") {
		t.Fatalf("expected bind %s:/mnt/efs:ro, got %v", wantVol, gotBinds)
	}

	// Cross-region, cross-account, and path traversal rejected.
	cases := []struct {
		name   string
		fsID   string
		root   string
		cPath  string
		expect string
	}{
		{"wrong-region", "fs-2222west", "/", "/mnt/efs", "EFS file system not found"},
		{"wrong-account", "fs-3333xacct", "/", "/mnt/efs", "EFS file system not found"},
		{"missing", "fs-deadbeef", "/", "/mnt/efs", "EFS file system not found"},
		{"traversal-container", "fs-1111abcd", "/", "/mnt/../etc", "must not contain '..'"},
		{"traversal-root", "fs-1111abcd", "/a/../b", "/mnt/efs", "must not contain '..'"},
		{"backslash-root", "fs-1111abcd", `\windows`, "/mnt/efs", "invalid characters"},
	}
	for _, tc := range cases {
		fam := "efs-bad-" + tc.name
		callECS(svc, caller, "RegisterTaskDefinition", map[string]any{
			"family": fam,
			"volumes": []map[string]any{{
				"name": "shared",
				"efsVolumeConfiguration": map[string]any{
					"fileSystemId":  tc.fsID,
					"rootDirectory": tc.root,
				},
			}},
			"containerDefinitions": []map[string]any{{
				"name":        "app",
				"image":       "alpine:3.21",
				"mountPoints": []map[string]any{{"sourceVolume": "shared", "containerPath": tc.cPath}},
			}},
		})
		res := callECS(svc, caller, "RunTask", map[string]any{"cluster": "efs-cl", "taskDefinition": fam})
		if !strings.Contains(res.Body.String(), `"lastStatus":"STOPPED"`) || !strings.Contains(res.Body.String(), tc.expect) {
			t.Fatalf("%s: expected STOPPED with %q, got %s", tc.name, tc.expect, res.Body.String())
		}
	}
}

func TestM18ECSRollingUpdateLBDeregisterRollbackAndSecretValidation(t *testing.T) {
	var sawSSMRegion string
	handler := funcGWHandler(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
		if p.Service == "ssm" {
			sawSSMRegion = p.Region
			w.Header().Set("Content-Type", "application/x-amz-json-1.1")
			_ = json.NewEncoder(w).Encode(map[string]any{"Parameter": map[string]any{"Value": "val"}})
			return true
		}
		return false
	})
	svc, fake, _, _, elbSvc, _, _, caller, _ := setupECSM18(t, handler)
	ctx := context.Background()
	sid := caller.SessionID
	acct := caller.AccountID

	callECS(svc, caller, "CreateCluster", map[string]any{"clusterName": "lb-roll"})
	tgOldARN := "arn:aws:elasticloadbalancing:us-east-1:" + acct + ":targetgroup/tg-old/111"
	tgNewARN := "arn:aws:elasticloadbalancing:us-east-1:" + acct + ":targetgroup/tg-new/222"
	_ = elbSvc.Store().Put(ctx, sid, acct, "us-east-1", "tg", tgOldARN, elbv2.TargetGroup{
		ARN: tgOldARN, Name: "tg-old", AccountID: acct, Region: "us-east-1",
		Protocol: "HTTP", Port: 80, VpcID: "vpc-1", TargetType: "ip", HealthCheckPath: "/", HealthCheckPort: 80,
	})
	_ = elbSvc.Store().Put(ctx, sid, acct, "us-east-1", "tg", tgNewARN, elbv2.TargetGroup{
		ARN: tgNewARN, Name: "tg-new", AccountID: acct, Region: "us-east-1",
		Protocol: "HTTP", Port: 80, VpcID: "vpc-1", TargetType: "ip", HealthCheckPath: "/", HealthCheckPort: 80,
	})

	callECS(svc, caller, "RegisterTaskDefinition", map[string]any{
		"family":               "lb-app",
		"containerDefinitions": []map[string]any{{"name": "web", "image": "app:v1"}},
	})
	callECS(svc, caller, "RegisterTaskDefinition", map[string]any{
		"family":               "lb-app",
		"containerDefinitions": []map[string]any{{"name": "web", "image": "app:v2"}},
	})
	callECS(svc, caller, "RegisterTaskDefinition", map[string]any{
		"family":               "lb-app",
		"containerDefinitions": []map[string]any{{"name": "web", "image": "app:broken"}},
	})

	csRec := callECS(svc, caller, "CreateService", map[string]any{
		"cluster":        "lb-roll",
		"serviceName":    "svc",
		"taskDefinition": "lb-app:1",
		"desiredCount":   1,
		"networkConfiguration": map[string]any{
			"awsvpcConfiguration": map[string]any{"subnets": []string{"sub-1"}},
		},
		"loadBalancers": []map[string]any{{"targetGroupArn": tgOldARN, "containerName": "web", "containerPort": 80}},
	})
	if csRec.Code != http.StatusOK || !strings.Contains(csRec.Body.String(), `"runningCount":1`) {
		t.Fatalf("CreateService failed: %d %s", csRec.Code, csRec.Body.String())
	}
	var tgOld elbv2.TargetGroup
	_, _ = elbSvc.Store().Get(ctx, sid, "tg", tgOldARN, &tgOld)
	if len(tgOld.Targets) != 1 {
		t.Fatalf("expected 1 target in tg-old, got %+v", tgOld.Targets)
	}
	oldIP := tgOld.Targets[0].ID

	// 1. Rolling UpdateService changing loadBalancers deregisters old task from tg-old (not tg-new).
	upRec := callECS(svc, caller, "UpdateService", map[string]any{
		"cluster":        "lb-roll",
		"service":        "svc",
		"taskDefinition": "lb-app:2",
		"loadBalancers":  []map[string]any{{"targetGroupArn": tgNewARN, "containerName": "web", "containerPort": 80}},
	})
	if upRec.Code != http.StatusOK {
		t.Fatalf("UpdateService failed: %d %s", upRec.Code, upRec.Body.String())
	}
	var tgOld2, tgNew2 elbv2.TargetGroup
	_, _ = elbSvc.Store().Get(ctx, sid, "tg", tgOldARN, &tgOld2)
	_, _ = elbSvc.Store().Get(ctx, sid, "tg", tgNewARN, &tgNew2)
	if len(tgOld2.Targets) != 0 {
		t.Fatalf("expected old task %s deregistered from tg-old, got %+v", oldIP, tgOld2.Targets)
	}
	if len(tgNew2.Targets) != 1 || tgNew2.Targets[0].ID == oldIP {
		t.Fatalf("expected new task registered in tg-new, got %+v", tgNew2.Targets)
	}

	// 2. Rolling UpdateService rollback restores prevSV.TaskDefinition in SQLite.
	fake.failOn = func(spec dockerctl.ContainerSpec) error {
		if spec.Image == "app:broken" {
			return fmt.Errorf("simulated crash")
		}
		return nil
	}
	rbRec := callECS(svc, caller, "UpdateService", map[string]any{
		"cluster":        "lb-roll",
		"service":        "svc",
		"taskDefinition": "lb-app:3",
	})
	fake.failOn = nil
	if rbRec.Code != http.StatusOK {
		t.Fatalf("rollback UpdateService returned unexpected status: %d %s", rbRec.Code, rbRec.Body.String())
	}
	svARN := fmt.Sprintf("arn:aws:ecs:us-east-1:%s:service/lb-roll/svc", acct)
	var persisted ServiceDef
	ok, _ := svc.Store().Get(ctx, sid, "service", svARN, &persisted)
	if !ok {
		t.Fatalf("expected persisted service in SQLite")
	}
	wantTD := fmt.Sprintf("arn:aws:ecs:us-east-1:%s:task-definition/lb-app:2", acct)
	if persisted.TaskDefinition != wantTD {
		t.Fatalf("expected rollback to restore TaskDefinition %s in SQLite, got %s", wantTD, persisted.TaskDefinition)
	}
	if len(persisted.Events) == 0 || !strings.Contains(persisted.Events[0].Message, "rolling deployment failed") {
		t.Fatalf("expected rollback event recorded, got %+v", persisted.Events)
	}

	// 3. resolveContainerSecrets validates malformed secret ARNs, protected env var names, and normalizes empty SSM region.
	execTD := TaskDefinition{ExecutionRoleArn: "arn:aws:iam::" + acct + ":role/ExecRole"}
	badSecrets := []struct {
		name string
		sec  Secret
	}{
		{"wrong-sm-resource", Secret{Name: "S1", ValueFrom: "arn:aws:secretsmanager:us-east-1:" + acct + ":notsecret:db"}},
		{"too-many-sm-segments", Secret{Name: "S2", ValueFrom: "arn:aws:secretsmanager:us-east-1:" + acct + ":secret:db:k:AWSCURRENT:v1:extra"}},
		{"empty-name", Secret{Name: "  ", ValueFrom: "/app/k"}},
		{"equals-in-name", Secret{Name: "FOO=BAR", ValueFrom: "/app/k"}},
		{"newline-in-name", Secret{Name: "FOO\nBAR", ValueFrom: "/app/k"}},
		{"nul-in-name", Secret{Name: "FOO\x00BAR", ValueFrom: "/app/k"}},
		{"protected-cred-uri", Secret{Name: "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", ValueFrom: "/app/k"}},
		{"protected-meta-uri", Secret{Name: "ECS_CONTAINER_METADATA_URI_V4", ValueFrom: "/app/k"}},
	}
	for _, tc := range badSecrets {
		if _, err := svc.resolveContainerSecrets(ctx, sid, acct, "us-east-1", "task-1", execTD, []Secret{tc.sec}); err == nil {
			t.Fatalf("%s: expected error for secret %+v, got nil", tc.name, tc.sec)
		}
	}
	vals, err := svc.resolveContainerSecrets(ctx, sid, acct, "us-east-1", "task-1", execTD, []Secret{
		{Name: "EMPTY_REG_SSM", ValueFrom: "arn:aws:ssm::" + acct + ":parameter/app/k"},
	})
	if err != nil || len(vals) != 1 || vals[0] != "EMPTY_REG_SSM=val" || sawSSMRegion != "us-east-1" {
		t.Fatalf("expected empty-region SSM ARN normalized to us-east-1, got vals=%v err=%v sawRegion=%q", vals, err, sawSSMRegion)
	}
}
