package ecs

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
