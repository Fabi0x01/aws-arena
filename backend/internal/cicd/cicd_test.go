package cicd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestB5CICDAndBatchEndToEnd(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "cicd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	st := NewStore(d)
	cc := NewCodeCommitService(st, t.TempDir(), "http://127.0.0.1:4566")
	fakeCB := dockerctl.NewFakeClient()
	fakeCB.WaitFn = func(_ context.Context, id string) (int, error) {
		fakeCB.Logs[id] = "[Container] Phase BUILD SUCCEEDED\nbuild-ok\n"
		return 0, nil
	}
	cb := NewCodeBuildService(st, fakeCB)
	cd := NewCodeDeployService(st)
	cp := NewCodePipelineService(st, cb, cd)
	bt := NewBatchService(st, nil)
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "123456789012"}

	invoke := func(svc gateway.ServiceHandler, svcName, op string, body map[string]any) map[string]any {
		raw, _ := json.Marshal(body)
		p := &gateway.ParsedRequest{Service: svcName, Operation: op, Region: "us-east-1", RawBody: raw}
		req := httptest.NewRequest(http.MethodPost, "/", nil)
		rr := httptest.NewRecorder()
		if !svc.HandleAWS(rr, req, p, caller) {
			t.Fatalf("%s.%s not handled", svcName, op)
		}
		if rr.Code != http.StatusOK {
			t.Fatalf("%s.%s status %d: %s", svcName, op, rr.Code, rr.Body.String())
		}
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return out
	}

	// CodeCommit
	invoke(cc, "codecommit", "CreateRepository", map[string]any{"repositoryName": "demo"})
	putRes := invoke(cc, "codecommit", "PutFile", map[string]any{
		"repositoryName": "demo",
		"branchName":     "main",
		"filePath":       "README.md",
		"fileContent":    base64.StdEncoding.EncodeToString([]byte("hello arena")),
		"commitMessage":  "init",
	})
	getRes := invoke(cc, "codecommit", "GetFile", map[string]any{
		"repositoryName":  "demo",
		"commitSpecifier": putRes["commitId"],
		"filePath":        "README.md",
	})
	dec, _ := base64.StdEncoding.DecodeString(getRes["fileContent"].(string))
	if string(dec) != "hello arena" {
		t.Fatalf("unexpected file content: %q", dec)
	}

	// CodeBuild
	spec := "version: 0.2\nphases:\n  build:\n    commands:\n      - echo build-ok\n"
	invoke(cb, "codebuild", "CreateProject", map[string]any{
		"name":   "my-proj",
		"source": map[string]any{"type": "NO_SOURCE", "buildspec": spec},
	})
	// CodeDeploy
	invoke(cd, "codedeploy", "CreateApplication", map[string]any{"applicationName": "my-app", "computePlatform": "ECS"})
	invoke(cd, "codedeploy", "CreateDeploymentGroup", map[string]any{"applicationName": "my-app", "deploymentGroupName": "prod"})

	// CodePipeline: Build -> Manual Approval -> Deploy
	invoke(cp, "codepipeline", "CreatePipeline", map[string]any{
		"pipeline": map[string]any{
			"name": "pipe-1",
			"stages": []map[string]any{
				{"name": "Build", "actions": []map[string]any{{"name": "Build", "actionTypeId": map[string]string{"category": "Build", "provider": "CodeBuild"}, "configuration": map[string]any{"ProjectName": "my-proj"}}}},
				{"name": "Approve", "actions": []map[string]any{{"name": "Manual", "actionTypeId": map[string]string{"category": "Approval", "provider": "Manual"}}}},
				{"name": "Deploy", "actions": []map[string]any{{"name": "Deploy", "actionTypeId": map[string]string{"category": "Deploy", "provider": "CodeDeploy"}, "configuration": map[string]any{"ApplicationName": "my-app", "DeploymentGroupName": "prod"}}}},
			},
		},
	})
	start := invoke(cp, "codepipeline", "StartPipelineExecution", map[string]any{"name": "pipe-1"})
	execID := start["pipelineExecutionId"].(string)
	exec1 := invoke(cp, "codepipeline", "GetPipelineExecution", map[string]any{"pipelineName": "pipe-1", "pipelineExecutionId": execID})
	if exec1["pipelineExecution"].(map[string]any)["status"] != "InProgress" {
		t.Fatalf("expected InProgress waiting on approval, got %+v", exec1)
	}
	invoke(cp, "codepipeline", "PutApprovalResult", map[string]any{
		"pipelineName": "pipe-1",
		"stageName":    "Approve",
		"actionName":   "Manual",
		"token":        "",
		"result":       map[string]string{"summary": "lgtm", "status": "Approved"},
	})
	exec2 := invoke(cp, "codepipeline", "GetPipelineExecution", map[string]any{"pipelineName": "pipe-1", "pipelineExecutionId": execID})
	if exec2["pipelineExecution"].(map[string]any)["status"] != "Succeeded" {
		t.Fatalf("expected Succeeded after approval, got %+v", exec2)
	}

	// Verify buildspec log capture
	builds := invoke(cb, "codebuild", "ListBuildsForProject", map[string]any{"projectName": "my-proj"})
	ids := builds["ids"].([]any)
	if len(ids) == 0 {
		t.Fatal("expected build created by pipeline")
	}
	var b CBBuild
	if ok, _ := st.Get(t.Context(), "s1", "123456789012", "us-east-1", kindCBBuild, ids[0].(string), &b); !ok || !strings.Contains(b.LogOutput, "build-ok") {
		t.Fatalf("expected build-ok log output, got ok=%v out=%q", ok, b.LogOutput)
	}

	// Batch
	invoke(bt, "batch", "CreateComputeEnvironment", map[string]any{"computeEnvironmentName": "ce1", "type": "MANAGED"})
	invoke(bt, "batch", "CreateJobQueue", map[string]any{"jobQueueName": "q1", "priority": 1})
	invoke(bt, "batch", "RegisterJobDefinition", map[string]any{"jobDefinitionName": "jd1", "type": "container"})
	j1 := invoke(bt, "batch", "SubmitJob", map[string]any{"jobName": "j1", "jobQueue": "q1", "jobDefinition": "jd1:1"})
	j2 := invoke(bt, "batch", "SubmitJob", map[string]any{"jobName": "j2", "jobQueue": "q1", "jobDefinition": "jd1:1", "dependsOn": []map[string]string{{"jobId": j1["jobId"].(string)}}})
	desc := invoke(bt, "batch", "DescribeJobs", map[string]any{"jobs": []string{j2["jobId"].(string)}})
	if desc["jobs"].([]any)[0].(map[string]any)["status"] != "SUCCEEDED" {
		t.Fatalf("expected j2 SUCCEEDED, got %+v", desc)
	}
}

func TestCodeCommitDeleteAndBareGitSync(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "cc.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	st := NewStore(d)
	cc := NewCodeCommitService(st, t.TempDir(), "http://127.0.0.1:4566")
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "222233334444"}
	call := func(op string, body map[string]any) (int, map[string]any) {
		raw, _ := json.Marshal(body)
		rr := httptest.NewRecorder()
		p := &gateway.ParsedRequest{Service: "codecommit", Operation: op, Region: "us-east-1", RawBody: raw}
		if !cc.HandleAWS(rr, httptest.NewRequest(http.MethodPost, "/", nil), p, caller) {
			t.Fatalf("%s not handled", op)
		}
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return rr.Code, out
	}

	call("CreateRepository", map[string]any{"repositoryName": "sync-repo"})
	call("PutFile", map[string]any{
		"repositoryName": "sync-repo",
		"branchName":     "main",
		"filePath":       "app.txt",
		"fileContent":    base64.StdEncoding.EncodeToString([]byte("v1")),
	})
	if gitBin, err := exec.LookPath("git"); err == nil {
		repo, _ := cc.getRepo(context.Background(), "s1", "222233334444", "us-east-1", "sync-repo")
		cmd := exec.Command(gitBin, "--git-dir="+repo.BarePath, "ls-tree", "-r", "--name-only", "main")
		out, err := cmd.Output()
		if err != nil || !strings.Contains(string(out), "app.txt") {
			t.Fatalf("expected app.txt in bare git repo, err=%v out=%q", err, string(out))
		}
	}
	if code, _ := call("DeleteFile", map[string]any{"repositoryName": "sync-repo", "branchName": "main", "filePath": "app.txt"}); code != 200 {
		t.Fatalf("DeleteFile failed: %d", code)
	}
	if code, _ := call("GetFile", map[string]any{"repositoryName": "sync-repo", "commitSpecifier": "main", "filePath": "app.txt"}); code != 400 {
		t.Fatalf("expected FileDoesNotExistException (400), got %d", code)
	}
}

func TestCodeBuildWaitContainerExitCodes(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "cb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	st := NewStore(d)
	fake := dockerctl.NewFakeClient()
	fake.WaitFn = func(_ context.Context, _ string) (int, error) { return 1, nil }
	cb := NewCodeBuildService(st, fake)

	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "222233334444"}
	rawProj, _ := json.Marshal(map[string]any{
		"name":        "fail-proj",
		"environment": map[string]any{"image": "aws/codebuild/standard:7.0"},
		"source":      map[string]any{"type": "NO_SOURCE", "buildspec": "version: 0.2\nphases:\n  build:\n    commands:\n      - exit 1\n"},
	})
	cb.HandleAWS(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil), &gateway.ParsedRequest{Service: "codebuild", Operation: "CreateProject", Region: "us-east-1", RawBody: rawProj}, caller)

	b, err := cb.StartBuildSyncOrAsync(context.Background(), "s1", "222233334444", "us-east-1", "fail-proj", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if b.BuildStatus != "FAILED" || !strings.Contains(b.LogOutput, "exited with code 1") {
		t.Fatalf("expected FAILED with exit code 1 log, got status=%s log=%q", b.BuildStatus, b.LogOutput)
	}
}

func TestCodePipelineApprovalTokenAndActionExecutions(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "cp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	st := NewStore(d)
	cp := NewCodePipelineService(st, nil, nil)
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "222233334444"}
	call := func(op string, body map[string]any) (int, map[string]any) {
		raw, _ := json.Marshal(body)
		rr := httptest.NewRecorder()
		cp.HandleAWS(rr, httptest.NewRequest(http.MethodPost, "/", nil), &gateway.ParsedRequest{Service: "codepipeline", Operation: op, Region: "us-east-1", RawBody: raw}, caller)
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return rr.Code, out
	}

	call("CreatePipeline", map[string]any{
		"pipeline": map[string]any{
			"name": "tok-pipe",
			"stages": []map[string]any{
				{"name": "Gate", "actions": []map[string]any{{"name": "Approve", "actionTypeId": map[string]string{"category": "Approval", "provider": "Manual"}}}},
			},
		},
	})
	call("StartPipelineExecution", map[string]any{"name": "tok-pipe"})
	_, acts := call("ListActionExecutions", map[string]any{"pipelineName": "tok-pipe"})
	tok := acts["actionExecutionDetails"].([]any)[0].(map[string]any)["token"].(string)
	if tok == "" {
		t.Fatal("expected approval token from ListActionExecutions")
	}
	if code, _ := call("PutApprovalResult", map[string]any{
		"pipelineName": "tok-pipe", "stageName": "Gate", "actionName": "Approve", "token": "wrong-token",
		"result": map[string]string{"status": "Approved"},
	}); code != 400 {
		t.Fatalf("expected 400 on wrong token, got %d", code)
	}
	if code, _ := call("PutApprovalResult", map[string]any{
		"pipelineName": "tok-pipe", "stageName": "Gate", "actionName": "Approve", "token": tok,
		"result": map[string]string{"status": "Approved", "summary": "ok"},
	}); code != 200 {
		t.Fatalf("expected 200 on valid token, got %d", code)
	}
}

func TestCodePipelineArtifactStoreAndECRCFNECS(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "cp-ext.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	st := NewStore(d)
	cp := NewCodePipelineService(st, nil, nil)
	caller := &sts.CallerIdentity{
		SessionID:       "s1",
		AccountID:       "222233334444",
		AccessKeyID:     "AKIAEXAMPLE",
		SecretAccessKey: "SECRETEXAMPLE",
	}

	var calls []string
	var uploadedS3Path string
	fakeGW := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target := r.Header.Get("X-Amz-Target")
		switch {
		case target == "AmazonEC2ContainerRegistry_V20150921.DescribeImages":
			calls = append(calls, "ECR.DescribeImages")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"imageDetails":[{"imageTags":["latest"]}]}`))
		case target == "AmazonEC2ContainerServiceV20141113.UpdateService":
			calls = append(calls, "ECS.UpdateService")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		case r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/my-artifacts/"):
			calls = append(calls, "S3.PutArtifact")
			uploadedS3Path = r.URL.Path
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && strings.Contains(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded"):
			_ = r.ParseForm()
			calls = append(calls, "CFN."+r.FormValue("Action"))
			if r.FormValue("Action") == "DescribeStacks" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<CreateStackResponse/>`))
		default:
			w.WriteHeader(http.StatusOK)
		}
	})
	cp.SetGateway(fakeGW, func(sid string) *sts.CallerIdentity { return caller })

	call := func(op string, body map[string]any) (int, map[string]any) {
		raw, _ := json.Marshal(body)
		rr := httptest.NewRecorder()
		cp.HandleAWS(rr, httptest.NewRequest(http.MethodPost, "/", nil), &gateway.ParsedRequest{
			Service: "codepipeline", Operation: op, Region: "us-east-1", RawBody: raw,
		}, caller)
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return rr.Code, out
	}

	if code, out := call("CreatePipeline", map[string]any{
		"pipeline": map[string]any{
			"name":          "ext-pipe",
			"artifactStore": map[string]any{"type": "S3", "location": "my-artifacts"},
			"stages": []map[string]any{
				{
					"name": "Source",
					"actions": []map[string]any{{
						"name":            "Image",
						"actionTypeId":    map[string]string{"category": "Source", "provider": "ECR"},
						"configuration":   map[string]any{"RepositoryName": "web-app"},
						"outputArtifacts": []map[string]any{{"name": "SourceOut"}},
					}},
				},
				{
					"name": "Infra",
					"actions": []map[string]any{{
						"name":          "DeployStack",
						"actionTypeId":  map[string]string{"category": "Deploy", "provider": "CloudFormation"},
						"configuration": map[string]any{"StackName": "app-stack", "TemplateBody": "{}"},
					}},
				},
				{
					"name": "Service",
					"actions": []map[string]any{{
						"name":          "RollECS",
						"actionTypeId":  map[string]string{"category": "Deploy", "provider": "ECS"},
						"configuration": map[string]any{"ClusterName": "prod", "ServiceName": "api"},
					}},
				},
			},
		},
	}); code != 200 {
		t.Fatalf("CreatePipeline failed: %d %+v", code, out)
	}

	code, start := call("StartPipelineExecution", map[string]any{"name": "ext-pipe"})
	if code != 200 {
		t.Fatalf("StartPipelineExecution failed: %d %+v", code, start)
	}
	execID := start["pipelineExecutionId"].(string)
	_, execResp := call("GetPipelineExecution", map[string]any{"pipelineName": "ext-pipe", "pipelineExecutionId": execID})
	if stVal := execResp["pipelineExecution"].(map[string]any)["status"]; stVal != "Succeeded" {
		t.Fatalf("expected Succeeded, got %v (calls=%v)", stVal, calls)
	}
	joined := strings.Join(calls, ",")
	for _, want := range []string{"ECR.DescribeImages", "S3.PutArtifact", "CFN.DescribeStacks", "CFN.CreateStack", "ECS.UpdateService"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %s in gateway calls, got %s", want, joined)
		}
	}
	if !strings.Contains(uploadedS3Path, "ext-pipe") {
		t.Fatalf("expected artifact uploaded under pipeline path, got %q", uploadedS3Path)
	}
}

func TestCodeBuildHardeningAndNoHostFallback(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "cb_sec.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	st := NewStore(d)
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "123456789012"}

	// Nil docker client must fail closed without executing host shell commands.
	cbNoDocker := NewCodeBuildService(st, nil)
	rrCr := httptest.NewRecorder()
	cbNoDocker.HandleAWS(rrCr, httptest.NewRequest(http.MethodPost, "/", nil), &gateway.ParsedRequest{
		Service: "codebuild", Operation: "CreateProject", Region: "us-east-1",
		RawBody: []byte(`{"name":"no-docker","source":{"type":"NO_SOURCE","buildspec":"version: 0.2\nphases:\n  build:\n    commands:\n      - echo should-not-run\n"}}`),
	}, caller)
	b, err := cbNoDocker.StartBuildSyncOrAsync(t.Context(), "s1", "123456789012", "us-east-1", "no-docker", "", true)
	if err != nil {
		t.Fatalf("StartBuildSyncOrAsync error: %v", err)
	}
	if b.BuildStatus != "FAILED" || !strings.Contains(b.LogOutput, "docker runtime unavailable") {
		t.Fatalf("expected FAILED without docker runtime, got status=%s log=%q", b.BuildStatus, b.LogOutput)
	}

	// With docker client, verify hardening flags.
	fake := dockerctl.NewFakeClient()
	var captured dockerctl.ContainerSpec
	fake.WaitFn = func(_ context.Context, id string) (int, error) {
		if sp, ok := fake.Containers[id]; ok {
			captured = sp
		}
		return 0, nil
	}
	cb := NewCodeBuildService(st, fake)
	b2, err := cb.StartBuildSyncOrAsync(t.Context(), "s1", "123456789012", "us-east-1", "no-docker", "", true)
	if err != nil {
		t.Fatalf("StartBuildSyncOrAsync fake docker: %v", err)
	}
	if b2.BuildStatus != "SUCCEEDED" {
		t.Fatalf("expected SUCCEEDED, got %s log=%q", b2.BuildStatus, b2.LogOutput)
	}
	if len(captured.CapDrop) != 1 || captured.CapDrop[0] != "ALL" || len(captured.SecurityOpt) == 0 || captured.PidsLimit <= 0 || captured.MemoryBytes <= 0 {
		t.Fatalf("expected hardened CodeBuild spec, got %+v", captured)
	}

	// Symlink pointing outside workDir must be rejected by readSafeArtifactFile.
	workDir := t.TempDir()
	outsideDir := t.TempDir()
	secretPath := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(secretPath, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	goodPath := filepath.Join(workDir, "dist.zip")
	if err := os.WriteFile(goodPath, []byte("ok-artifact"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(workDir, "escape.txt")
	if err := os.Symlink(secretPath, linkPath); err != nil {
		t.Fatal(err)
	}
	workDirReal, err := filepath.EvalSymlinks(workDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := readSafeArtifactFile(workDirReal, linkPath); ok {
		t.Fatal("expected symlink escaping workDir rejected")
	}
	if raw, rel, ok := readSafeArtifactFile(workDirReal, goodPath); !ok || string(raw) != "ok-artifact" || rel != "dist.zip" {
		t.Fatalf("expected regular artifact allowed, got ok=%v raw=%q rel=%q", ok, string(raw), rel)
	}
}
