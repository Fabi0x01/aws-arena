package cicd

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestCodeDeployAppSpecEngines(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "cd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	st := NewStore(d)
	cd := NewCodeDeployService(st)
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}

	call := func(op string, body map[string]any) map[string]any {
		raw, _ := json.Marshal(body)
		rr := httptest.NewRecorder()
		p := &gateway.ParsedRequest{Service: "codedeploy", Operation: op, Region: "us-east-1", RawBody: raw}
		if !cd.HandleAWS(rr, httptest.NewRequest(http.MethodPost, "/", nil), p, caller) {
			t.Fatalf("%s not handled", op)
		}
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return out
	}

	// 1. Lambda canary shift + rollback when AfterAllowTraffic hook fails
	var updatedVersions []string
	cd.SetLambdaAliasUpdater(func(_ context.Context, _, _, _, _, _, targetVer string, _ map[string]float64) error {
		updatedVersions = append(updatedVersions, targetVer)
		return nil
	})
	cd.SetLambdaInvoker(func(_ context.Context, _, _, _, fnName string, _ []byte) ([]byte, error) {
		if fnName == "after-hook-fail" {
			return nil, errors.New("smoke test failed")
		}
		return []byte(`{"ok":true}`), nil
	})
	call("CreateApplication", map[string]any{"applicationName": "lam-app", "computePlatform": "Lambda"})
	call("CreateDeploymentGroup", map[string]any{
		"applicationName":      "lam-app",
		"deploymentGroupName":  "prod",
		"deploymentConfigName": "CodeDeployDefault.LambdaCanary10Percent5Minutes",
	})
	depResp := call("CreateDeployment", map[string]any{
		"applicationName":     "lam-app",
		"deploymentGroupName": "prod",
		"revision": map[string]any{
			"revisionType": "AppSpecContent",
			"appSpecContent": map[string]any{
				"content": `
version: 0.0
Resources:
  - myFn:
      Type: AWS::Lambda::Function
      Properties:
        Name: "api-fn"
        Alias: "live"
        CurrentVersion: "1"
        TargetVersion: "2"
Hooks:
  - AfterAllowTraffic: "after-hook-fail"
`,
			},
		},
	})
	info := call("GetDeployment", map[string]any{"deploymentId": depResp["deploymentId"]})["deploymentInfo"].(map[string]any)
	if info["status"] != "Failed" {
		t.Fatalf("expected Failed due to AfterAllowTraffic hook, got %+v", info)
	}
	if len(updatedVersions) < 3 || updatedVersions[len(updatedVersions)-1] != "1" {
		t.Fatalf("expected canary->v2->rollback v1, got %+v", updatedVersions)
	}

	// 2. ECS UpdateService
	var ecsUpdated string
	cd.SetECSUpdater(func(_ context.Context, _, _, _, cluster, service, taskDef string) error {
		ecsUpdated = cluster + "/" + service + "=" + taskDef
		return nil
	})
	call("CreateApplication", map[string]any{"applicationName": "ecs-app", "computePlatform": "ECS"})
	call("CreateDeploymentGroup", map[string]any{
		"applicationName":     "ecs-app",
		"deploymentGroupName": "ecs-dg",
		"ecsServices":         []map[string]string{{"clusterName": "core", "serviceName": "web"}},
	})
	ecsDep := call("CreateDeployment", map[string]any{
		"applicationName":     "ecs-app",
		"deploymentGroupName": "ecs-dg",
		"revision": map[string]any{
			"appSpecContent": map[string]any{
				"content": `
version: 0.0
Resources:
  - TargetService:
      Type: AWS::ECS::Service
      Properties:
        TaskDefinition: "arn:aws:ecs:us-east-1:111111111111:task-definition/web:2"
`,
			},
		},
	})
	ecsInfo := call("GetDeployment", map[string]any{"deploymentId": ecsDep["deploymentId"]})["deploymentInfo"].(map[string]any)
	if ecsInfo["status"] != "Succeeded" || ecsUpdated != "core/web=arn:aws:ecs:us-east-1:111111111111:task-definition/web:2" {
		t.Fatalf("ECS deploy failed: info=%+v updated=%q", ecsInfo, ecsUpdated)
	}

	// 3. Server (EC2) docker.Exec lifecycle hooks
	ec2St := ec2cp.NewStore(d)
	_ = ec2St.Put(t.Context(), "s1", "111111111111", "us-east-1", "instance", "i-1", ec2cp.Instance{
		ID: "i-1", AccountID: "111111111111", State: "running", ContainerID: "ctr-1",
		Tags: map[string]string{"env": "prod"},
	})
	fake := dockerctl.NewFakeClient()
	var execCount int
	fake.ExecFn = func(_ context.Context, _ string, _ []string) (string, string, int, error) {
		execCount++
		return "started", "", 0, nil
	}
	cd.SetDocker(fake)
	cd.SetEC2Store(ec2St)
	call("CreateApplication", map[string]any{"applicationName": "srv-app", "computePlatform": "Server"})
	call("CreateDeploymentGroup", map[string]any{
		"applicationName":     "srv-app",
		"deploymentGroupName": "srv-dg",
		"ec2TagFilters":       []map[string]string{{"Key": "env", "Value": "prod"}},
	})
	srvDep := call("CreateDeployment", map[string]any{
		"applicationName":     "srv-app",
		"deploymentGroupName": "srv-dg",
		"revision": map[string]any{
			"appSpecContent": map[string]any{
				"content": `
version: 0.0
os: linux
hooks:
  ApplicationStart:
    - location: echo started
`,
			},
		},
	})
	srvInfo := call("GetDeployment", map[string]any{"deploymentId": srvDep["deploymentId"]})["deploymentInfo"].(map[string]any)
	if srvInfo["status"] != "Succeeded" || execCount == 0 {
		t.Fatalf("Server deploy failed: info=%+v execCount=%d", srvInfo, execCount)
	}
}
