package ecs

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
)

func TestM19ECSPauseResumeRehydratesTokens(t *testing.T) {
	svc, fake, _, _, _, _, caller := setupECS(t)
	ctx := context.Background()
	sid := caller.SessionID

	callECS(svc, caller, "CreateCluster", map[string]any{"clusterName": "app"})
	rr := callECS(svc, caller, "RegisterTaskDefinition", map[string]any{
		"family":           "web",
		"networkMode":      "awsvpc",
		"executionRoleArn": "arn:aws:iam::" + caller.AccountID + ":role/ExecRole",
		"taskRoleArn":      "arn:aws:iam::" + caller.AccountID + ":role/TaskRole",
		"containerDefinitions": []map[string]any{
			{"name": "nginx", "image": "nginx:alpine"},
		},
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("RegisterTaskDefinition failed: %d %s", rr.Code, rr.Body.String())
	}
	rr = callECS(svc, caller, "RunTask", map[string]any{
		"cluster":        "app",
		"taskDefinition": "web:1",
		"networkConfiguration": map[string]any{
			"awsvpcConfiguration": map[string]any{
				"subnets":        []string{"sub-1"},
				"securityGroups": []string{"sg-app"},
			},
		},
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("RunTask failed: %d %s", rr.Code, rr.Body.String())
	}
	var runResp struct {
		Tasks []Task `json:"tasks"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &runResp); err != nil || len(runResp.Tasks) != 1 {
		t.Fatalf("unexpected RunTask resp: %s", rr.Body.String())
	}
	tasks, err := svc.store.ListTasks(ctx, sid, caller.AccountID)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("ListTasks: len=%d err=%v", len(tasks), err)
	}
	task := tasks[0]
	if task.CredToken == "" || task.MetaToken == "" || !strings.HasSuffix(task.TaskRoleArn, ":role/TaskRole") {
		t.Fatalf("expected persisted cred/meta/role on task, got cred=%q meta=%q role=%q", task.CredToken, task.MetaToken, task.TaskRoleArn)
	}

	fake.Removed = nil
	if err := svc.PauseSession(ctx, sid); err != nil {
		t.Fatalf("PauseSession: %v", err)
	}
	if len(fake.Removed) != 0 {
		t.Fatalf("expected no container removal on PauseSession, got %v", fake.Removed)
	}
	if info, err := fake.InspectContainer(ctx, task.ContainerIDs[0]); err != nil || !info.Paused {
		t.Fatalf("expected task container paused, got info=%+v err=%v", info, err)
	}

	if err := svc.ResumeSession(ctx, sid); err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	t.Cleanup(func() { _ = svc.StopSession(ctx, sid) })
	if info, err := fake.InspectContainer(ctx, task.ContainerIDs[0]); err != nil || info.Paused {
		t.Fatalf("expected task container unpaused, got info=%+v err=%v", info, err)
	}

	// Verify rehydrated credential endpoint returns fresh temporary credentials.
	credReq := httptest.NewRequest(http.MethodGet, "/v2/credentials/"+task.CredToken, nil)
	credReq.RemoteAddr = task.PrivateIP + ":44444"
	credRR := httptest.NewRecorder()
	svc.HandleContainerCredentials(credRR, credReq)
	if credRR.Code != http.StatusOK {
		t.Fatalf("expected 200 from rehydrated cred endpoint, got %d %s", credRR.Code, credRR.Body.String())
	}

	// Verify rehydrated metadata v4 endpoint.
	metaReq := httptest.NewRequest(http.MethodGet, "/v4/"+task.MetaToken+"/task", nil)
	metaReq.RemoteAddr = task.PrivateIP + ":44444"
	metaRR := httptest.NewRecorder()
	svc.HandleTaskMetadataV4(metaRR, metaReq)
	if metaRR.Code != http.StatusOK {
		t.Fatalf("expected 200 from rehydrated metadata endpoint, got %d %s", metaRR.Code, metaRR.Body.String())
	}
}

func TestM19ECSResumeSkipsMetaAndShipperWhenAssumeRoleFails(t *testing.T) {
	svc, _, _, _, iamStore, eval, caller := setupECS(t)
	ctx := context.Background()
	sid := caller.SessionID

	_ = iamStore.PutInlinePolicy(ctx, sid, "arn:aws:iam::"+caller.AccountID+":role/ExecRole", "AllowLogs", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"logs:*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sid)

	var logCalls int
	svc.SetLogSink(func(context.Context, string, string, string, string, string, string) {
		logCalls++
	})

	callECS(svc, caller, "CreateCluster", map[string]any{"clusterName": "app"})
	rr := callECS(svc, caller, "RegisterTaskDefinition", map[string]any{
		"family":           "web",
		"networkMode":      "awsvpc",
		"executionRoleArn": "arn:aws:iam::" + caller.AccountID + ":role/ExecRole",
		"taskRoleArn":      "arn:aws:iam::" + caller.AccountID + ":role/TaskRole",
		"containerDefinitions": []map[string]any{
			{
				"name":  "nginx",
				"image": "nginx:alpine",
				"logConfiguration": map[string]any{
					"logDriver": "awslogs",
					"options": map[string]any{
						"awslogs-group":         "/ecs/web",
						"awslogs-stream-prefix": "ecs",
					},
				},
			},
		},
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("RegisterTaskDefinition failed: %d %s", rr.Code, rr.Body.String())
	}
	rr = callECS(svc, caller, "RunTask", map[string]any{
		"cluster":        "app",
		"taskDefinition": "web:1",
		"networkConfiguration": map[string]any{
			"awsvpcConfiguration": map[string]any{
				"subnets":        []string{"sub-1"},
				"securityGroups": []string{"sg-app"},
			},
		},
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("RunTask failed: %d %s", rr.Code, rr.Body.String())
	}
	tasks, err := svc.store.ListTasks(ctx, sid, caller.AccountID)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("ListTasks: len=%d err=%v", len(tasks), err)
	}
	task := tasks[0]
	if task.LastStatus != "RUNNING" || task.LogGroup == "" || task.CredToken == "" {
		t.Fatalf("expected RUNNING task with log group and cred token, got status=%q logGroup=%q cred=%q reason=%q",
			task.LastStatus, task.LogGroup, task.CredToken, task.StoppedReason)
	}
	if err := svc.PauseSession(ctx, sid); err != nil {
		t.Fatalf("PauseSession: %v", err)
	}

	// Delete the task role so AssumeRoleInternal fails on resume.
	if err := iamStore.DeletePrincipal(ctx, sid, task.TaskRoleArn); err != nil {
		t.Fatalf("DeletePrincipal: %v", err)
	}

	if err := svc.ResumeSession(ctx, sid); err == nil {
		t.Fatalf("expected ResumeSession to return error when AssumeRoleInternal fails")
	}
	t.Cleanup(func() { _ = svc.StopSession(ctx, sid) })

	svc.credsMu.RLock()
	_, hasMeta := svc.taskMeta[task.MetaToken]
	_, hasCred := svc.taskCreds[task.CredToken]
	svc.credsMu.RUnlock()
	if hasMeta {
		t.Fatalf("expected taskMeta to be skipped/deleted when AssumeRoleInternal fails")
	}
	if hasCred {
		t.Fatalf("expected taskCreds to be absent when AssumeRoleInternal fails")
	}

	svc.mu.RLock()
	_, hasShipper := svc.shippers[sid+"|"+task.TaskArn]
	svc.mu.RUnlock()
	if hasShipper {
		t.Fatalf("expected log shipper not to be started when AssumeRoleInternal fails")
	}
}

func TestM19ECSResumeHandlesPendingAndProvisioningTasks(t *testing.T) {
	svc, fake, _, _, _, _, caller := setupECS(t)
	ctx := context.Background()
	sid := caller.SessionID

	// Seed a PENDING task with a paused container and a PROVISIONING task with no container.
	cid := "ctr-pending-1"
	fake.Containers[cid] = dockerctl.ContainerSpec{Name: "pending-ctr"}
	fake.Running[cid] = true
	if err := fake.PauseContainer(ctx, cid); err != nil {
		t.Fatalf("PauseContainer: %v", err)
	}
	pendingARN := "arn:aws:ecs:us-east-1:" + caller.AccountID + ":task/app/pending-with-ctr"
	provARN := "arn:aws:ecs:us-east-1:" + caller.AccountID + ":task/app/prov-no-ctr"
	if err := svc.store.PutTask(ctx, sid, Task{
		TaskArn:      pendingARN,
		ClusterArn:   "arn:aws:ecs:us-east-1:" + caller.AccountID + ":cluster/app",
		AccountID:    caller.AccountID,
		Region:       "us-east-1",
		LastStatus:   "PENDING",
		ContainerIDs: []string{cid},
	}); err != nil {
		t.Fatalf("seed pending task: %v", err)
	}
	if err := svc.store.PutTask(ctx, sid, Task{
		TaskArn:    provARN,
		ClusterArn: "arn:aws:ecs:us-east-1:" + caller.AccountID + ":cluster/app",
		AccountID:  caller.AccountID,
		Region:     "us-east-1",
		LastStatus: "PROVISIONING",
	}); err != nil {
		t.Fatalf("seed provisioning task: %v", err)
	}

	if err := svc.ResumeSession(ctx, sid); err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	t.Cleanup(func() { _ = svc.StopSession(ctx, sid) })

	info, err := fake.InspectContainer(ctx, cid)
	if err != nil {
		t.Fatalf("InspectContainer: %v", err)
	}
	if info.Paused {
		t.Fatalf("expected PENDING task container to be unpaused on ResumeSession")
	}

	gotProv, ok, err := svc.store.GetTask(ctx, sid, provARN)
	if err != nil || !ok {
		t.Fatalf("load provisioning task: ok=%v err=%v", ok, err)
	}
	if gotProv.LastStatus != "STOPPED" {
		t.Fatalf("expected containerless PROVISIONING task to be marked STOPPED, got %s", gotProv.LastStatus)
	}
}
