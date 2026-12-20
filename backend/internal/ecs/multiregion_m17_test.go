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
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func callECSRegion(svc *Service, caller *sts.CallerIdentity, region, op string, body any) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/x-amz-json-1.1")
	req.Header.Set("X-Amz-Target", "AmazonEC2ContainerServiceV20141113."+op)
	rr := httptest.NewRecorder()
	svc.HandleAWS(rr, req, &gateway.ParsedRequest{Service: "ecs", Operation: op, Region: region, Protocol: "json-1.1", RawBody: raw}, caller)
	return rr
}

func TestECSMultiRegionIsolationAndStoreGuard(t *testing.T) {
	svc, _, _, _, _, _, caller := setupECS(t)
	ctx := context.Background()

	// Create cluster in us-east-1 and eu-west-1.
	if r := callECSRegion(svc, caller, "us-east-1", "CreateCluster", map[string]any{"clusterName": "east-cl"}); r.Code != 200 {
		t.Fatalf("CreateCluster east: %d %s", r.Code, r.Body.String())
	}
	if r := callECSRegion(svc, caller, "eu-west-1", "CreateCluster", map[string]any{"clusterName": "west-cl"}); r.Code != 200 {
		t.Fatalf("CreateCluster west: %d %s", r.Code, r.Body.String())
	}

	// ListClusters / DescribeClusters must only return current region.
	listWest := callECSRegion(svc, caller, "eu-west-1", "ListClusters", map[string]any{}).Body.String()
	if strings.Contains(listWest, "east-cl") || !strings.Contains(listWest, "west-cl") {
		t.Fatalf("ListClusters eu-west-1 leaked us-east-1 cluster: %s", listWest)
	}
	descWest := callECSRegion(svc, caller, "eu-west-1", "DescribeClusters", map[string]any{}).Body.String()
	if strings.Contains(descWest, "east-cl") || !strings.Contains(descWest, "west-cl") {
		t.Fatalf("DescribeClusters eu-west-1 leaked us-east-1 cluster: %s", descWest)
	}

	// TaskDefinition revision must be scoped per (account, region, family).
	tdBody := map[string]any{
		"family":               "app",
		"containerDefinitions": []map[string]any{{"name": "c", "image": "alpine:latest"}},
	}
	tdEast1 := callECSRegion(svc, caller, "us-east-1", "RegisterTaskDefinition", tdBody).Body.String()
	if !strings.Contains(tdEast1, `"revision":1`) {
		t.Fatalf("expected east revision 1, got %s", tdEast1)
	}
	tdWest1 := callECSRegion(svc, caller, "eu-west-1", "RegisterTaskDefinition", tdBody).Body.String()
	if !strings.Contains(tdWest1, `"revision":1`) {
		t.Fatalf("expected west revision 1 (scoped to region), got %s", tdWest1)
	}
	ltdWest := callECSRegion(svc, caller, "eu-west-1", "ListTaskDefinitions", map[string]any{}).Body.String()
	if strings.Contains(ltdWest, "us-east-1") || !strings.Contains(ltdWest, "eu-west-1") {
		t.Fatalf("ListTaskDefinitions eu-west-1 leaked us-east-1 taskdef: %s", ltdWest)
	}

	// Tasks must carry region from SQLite column even if JSON omitted it, and ListTasks/DescribeTasks filter by region.
	eastTaskARN := "arn:aws:ecs:us-east-1:111111111111:task/east-cl/t-east"
	westTaskARN := "arn:aws:ecs:eu-west-1:111111111111:task/west-cl/t-west"
	_ = svc.Store().PutTask(ctx, caller.SessionID, Task{TaskArn: eastTaskARN, ClusterArn: "arn:aws:ecs:us-east-1:111111111111:cluster/east-cl", AccountID: caller.AccountID, Region: "us-east-1", LastStatus: "RUNNING", DesiredStatus: "RUNNING"})
	_ = svc.Store().PutTask(ctx, caller.SessionID, Task{TaskArn: westTaskARN, ClusterArn: "arn:aws:ecs:eu-west-1:111111111111:cluster/west-cl", AccountID: caller.AccountID, Region: "eu-west-1", LastStatus: "RUNNING", DesiredStatus: "RUNNING"})
	// Corrupt _region inside JSON to verify ListTasks SELECTs the column!
	_, _ = svc.Store().db.DB().ExecContext(ctx, `UPDATE ecs_resources SET data_json=replace(data_json, '"_region":"eu-west-1"', '"_region":""') WHERE id=?`, westTaskARN)
	tasks, err := svc.Store().ListTasks(ctx, caller.SessionID, caller.AccountID)
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	foundWestReg := ""
	for _, tk := range tasks {
		if tk.TaskArn == westTaskARN {
			foundWestReg = tk.Region
		}
	}
	if foundWestReg != "eu-west-1" {
		t.Fatalf("expected ListTasks to populate region from SQL column 'eu-west-1', got %q", foundWestReg)
	}
	ltWest := callECSRegion(svc, caller, "eu-west-1", "ListTasks", map[string]any{}).Body.String()
	if strings.Contains(ltWest, "t-east") || !strings.Contains(ltWest, "t-west") {
		t.Fatalf("ListTasks eu-west-1 leaked us-east-1 task: %s", ltWest)
	}
	dtWest := callECSRegion(svc, caller, "eu-west-1", "DescribeTasks", map[string]any{"tasks": []string{eastTaskARN, westTaskARN}}).Body.String()
	if strings.Contains(dtWest, `"taskArn":"`+eastTaskARN) || !strings.Contains(dtWest, `"arn":"`+eastTaskARN) {
		t.Fatalf("DescribeTasks eu-west-1 should report east task MISSING, got: %s", dtWest)
	}

	// Store upsert must reject cross-account or cross-region overwrite.
	eastClusterARN := "arn:aws:ecs:us-east-1:111111111111:cluster/east-cl"
	if err := svc.Store().Put(ctx, caller.SessionID, "222222222222", "us-east-1", "cluster", eastClusterARN, Cluster{ClusterArn: eastClusterARN}); err == nil {
		t.Fatalf("expected cross-account ecs Store.Put overwrite denied")
	}
	if err := svc.Store().Put(ctx, caller.SessionID, caller.AccountID, "eu-west-1", "cluster", eastClusterARN, Cluster{ClusterArn: eastClusterARN}); err == nil {
		t.Fatalf("expected cross-region ecs Store.Put overwrite denied")
	}
}
