package cicd

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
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
	cb := NewCodeBuildService(st, nil)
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
		"token":        "tok",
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
