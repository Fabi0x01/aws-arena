package ecs

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestM11ECSFamiliesEventsTagsAndExecuteCommand(t *testing.T) {
	svc, fake, _, _, iamStore, _, caller := setupECS(t)
	_ = iamStore.PutInlinePolicy(context.Background(), caller.SessionID, caller.PrincipalARN, "AllowECSExec", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"ecs:ExecuteCommand"}, Resource: iam.StringOrSlice{"*"}}},
	})
	fake.ExecFn = func(_ context.Context, _ string, cmd []string) (string, string, int, error) {
		if len(cmd) >= 3 && cmd[0] == "sh" && cmd[1] == "-c" {
			return "exec-ok:" + cmd[2], "", 0, nil
		}
		return "200", "", 0, nil
	}
	call := func(op string, body map[string]any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw))
		rec := httptest.NewRecorder()
		p := &gateway.ParsedRequest{Service: "ecs", Operation: op, Region: "us-east-1", RawBody: raw}
		if !svc.HandleAWS(rec, req, p, caller) {
			t.Fatalf("ECS did not handle %s", op)
		}
		return rec
	}

	cr := call("CreateCluster", map[string]any{"clusterName": "m11-cl"})
	if cr.Code != 200 {
		t.Fatalf("CreateCluster: %d %s", cr.Code, cr.Body.String())
	}
	var clOut struct {
		Cluster Cluster `json:"cluster"`
	}
	_ = json.Unmarshal(cr.Body.Bytes(), &clOut)

	// Register task defs (same family + another family) and a secrets-fam to verify valueFrom round-trip persistence.
	call("RegisterTaskDefinition", map[string]any{
		"family": "web-fam",
		"containerDefinitions": []map[string]any{{
			"name":  "app",
			"image": "alpine:3.21",
		}},
	})
	call("RegisterTaskDefinition", map[string]any{
		"family": "secrets-fam",
		"containerDefinitions": []map[string]any{{
			"name":    "app",
			"image":   "alpine:3.21",
			"secrets": []map[string]string{{"name": "DB_PASS", "valueFrom": "arn:aws:secretsmanager:us-east-1:111111111111:secret:db"}},
		}},
	})
	call("RegisterTaskDefinition", map[string]any{
		"family":               "worker-fam",
		"containerDefinitions": []map[string]any{{"name": "w", "image": "alpine:3.21"}},
	})
	famRec := call("ListTaskDefinitionFamilies", map[string]any{"familyPrefix": "web"})
	if famRec.Code != 200 || !strings.Contains(famRec.Body.String(), "web-fam") || strings.Contains(famRec.Body.String(), "worker-fam") {
		t.Fatalf("ListTaskDefinitionFamilies: %d %s", famRec.Code, famRec.Body.String())
	}

	// CreateService records events and propagates EnableExecuteCommand.
	svcRec := call("CreateService", map[string]any{
		"cluster":              "m11-cl",
		"serviceName":          "api",
		"taskDefinition":       "web-fam",
		"desiredCount":         1,
		"enableExecuteCommand": true,
	})
	if svcRec.Code != 200 || !strings.Contains(svcRec.Body.String(), "created with desiredCount=1") {
		t.Fatalf("CreateService expected events: %d %s", svcRec.Code, svcRec.Body.String())
	}

	// Tags CRUD on cluster.
	if rec := call("TagResource", map[string]any{"resourceArn": clOut.Cluster.ClusterArn, "tags": []Tag{{Key: "env", Value: "m11"}}}); rec.Code != 200 {
		t.Fatalf("TagResource: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call("ListTagsForResource", map[string]any{"resourceArn": clOut.Cluster.ClusterArn}); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"m11"`) {
		t.Fatalf("ListTagsForResource: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call("UntagResource", map[string]any{"resourceArn": clOut.Cluster.ClusterArn, "tagKeys": []string{"env"}}); rec.Code != 200 {
		t.Fatalf("UntagResource: %d %s", rec.Code, rec.Body.String())
	}

	// RunTask with execute-command disabled -> ExecuteCommand rejected.
	rtOff := call("RunTask", map[string]any{"cluster": "m11-cl", "taskDefinition": "web-fam", "count": 1, "enableExecuteCommand": false})
	var offOut struct {
		Tasks []Task `json:"tasks"`
	}
	_ = json.Unmarshal(rtOff.Body.Bytes(), &offOut)
	if len(offOut.Tasks) != 1 {
		t.Fatalf("RunTask off failed: %s", rtOff.Body.String())
	}
	if rec := call("ExecuteCommand", map[string]any{"cluster": "m11-cl", "task": offOut.Tasks[0].TaskArn, "command": "id"}); rec.Code != 400 {
		t.Fatalf("expected 400 when enableExecuteCommand=false, got %d %s", rec.Code, rec.Body.String())
	}

	// RunTask with execute-command enabled -> ExecuteCommand returns command output.
	rtOn := call("RunTask", map[string]any{"cluster": "m11-cl", "taskDefinition": "web-fam", "count": 1, "enableExecuteCommand": true})
	var onOut struct {
		Tasks []Task `json:"tasks"`
	}
	_ = json.Unmarshal(rtOn.Body.Bytes(), &onOut)
	if len(onOut.Tasks) != 1 {
		t.Fatalf("RunTask on failed: %s", rtOn.Body.String())
	}
	exRec := call("ExecuteCommand", map[string]any{"cluster": "m11-cl", "task": onOut.Tasks[0].TaskArn, "command": "echo hi"})
	if exRec.Code != 200 || !strings.Contains(exRec.Body.String(), "exec-ok:echo hi") {
		t.Fatalf("ExecuteCommand failed: %d %s", exRec.Code, exRec.Body.String())
	}
	if !strings.Contains(exRec.Body.String(), "ws://"+caller.SessionID+".console.localhost:8080/ws/terminal/ecs/") {
		t.Fatalf("expected ws://<sid>.console.localhost:8080 streamUrl, got %s", exRec.Body.String())
	}

	// Remediation: secrets valueFrom round-trip persisted.
	tdRec := call("DescribeTaskDefinition", map[string]any{"taskDefinition": "secrets-fam"})
	if !strings.Contains(tdRec.Body.String(), `"valueFrom":"arn:aws:secretsmanager:us-east-1:111111111111:secret:db"`) {
		t.Fatalf("expected secret valueFrom persisted, got %s", tdRec.Body.String())
	}

	// Remediation: ExecuteCommand cluster mismatch rejected.
	call("CreateCluster", map[string]any{"clusterName": "m11-other"})
	if rec := call("ExecuteCommand", map[string]any{"cluster": "m11-other", "task": onOut.Tasks[0].TaskArn[strings.LastIndex(onOut.Tasks[0].TaskArn, "/")+1:], "command": "id"}); rec.Code != 400 {
		t.Fatalf("expected 400 on cluster mismatch, got %d %s", rec.Code, rec.Body.String())
	}
	// Remediation: ExecuteCommand enforces task-ARN IAM deny even when called with bare task ID.
	shortTask := onOut.Tasks[0].TaskArn[strings.LastIndex(onOut.Tasks[0].TaskArn, "/")+1:]
	restricted := &sts.CallerIdentity{
		SessionID:    caller.SessionID,
		AccountID:    caller.AccountID,
		PrincipalARN: "arn:aws:iam::111111111111:user/dev",
		SessionPolicy: &iam.PolicyDoc{
			Version:   "2012-10-17",
			Statement: []iam.Statement{{Effect: "Deny", Action: iam.StringOrSlice{"ecs:ExecuteCommand"}, Resource: iam.StringOrSlice{onOut.Tasks[0].TaskArn}}},
		},
	}
	raw, _ := json.Marshal(map[string]any{"cluster": "m11-cl", "task": shortTask, "command": "id"})
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw))
	rec := httptest.NewRecorder()
	p := &gateway.ParsedRequest{Service: "ecs", Operation: "ExecuteCommand", Region: "us-east-1", RawBody: raw}
	if !svc.HandleAWS(rec, req, p, restricted) || rec.Code != 403 {
		t.Fatalf("expected 403 for bare task ID denied by session policy, got %d %s", rec.Code, rec.Body.String())
	}
	// Remediation: ExecuteCommand unknown container rejected.
	if rec := call("ExecuteCommand", map[string]any{"cluster": "m11-cl", "task": onOut.Tasks[0].TaskArn, "container": "nope", "command": "id"}); rec.Code != 400 {
		t.Fatalf("expected 400 for unknown container, got %d %s", rec.Code, rec.Body.String())
	}
}
