package extraservices

import (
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

func TestB11FiveNewServicesEndToEnd(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "b11-extras.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	svc := NewService(NewStore(d))
	caller := &sts.CallerIdentity{SessionID: "s-b11", AccountID: "111111111111"}

	callJSON := func(service, op string, body map[string]any) (int, map[string]any) {
		raw, _ := json.Marshal(body)
		rr := httptest.NewRecorder()
		p := &gateway.ParsedRequest{Service: service, Operation: op, Region: "us-east-1", RawBody: raw}
		if !svc.HandleAWS(rr, httptest.NewRequest(http.MethodPost, "/", nil), p, caller) {
			t.Fatalf("%s:%s not handled", service, op)
		}
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return rr.Code, out
	}

	// 1. Application Auto Scaling
	if code, res := callJSON("application-autoscaling", "RegisterScalableTarget", map[string]any{
		"ServiceNamespace": "ecs", "ResourceId": "service/c1/web", "ScalableDimension": "ecs:service:DesiredCount", "MinCapacity": 1, "MaxCapacity": 5,
	}); code != 200 || res["ScalableTargetARN"] == nil {
		t.Fatalf("RegisterScalableTarget failed: %d %+v", code, res)
	}
	if code, res := callJSON("application-autoscaling", "PutScalingPolicy", map[string]any{
		"PolicyName": "cpu-target", "ServiceNamespace": "ecs", "ResourceId": "service/c1/web", "ScalableDimension": "ecs:service:DesiredCount", "PolicyType": "TargetTrackingScaling",
	}); code != 200 || res["PolicyARN"] == nil {
		t.Fatalf("PutScalingPolicy failed: %d %+v", code, res)
	}
	if code, acts := callJSON("application-autoscaling", "DescribeScalingActivities", map[string]any{"ServiceNamespace": "ecs"}); code != 200 || len(acts["ScalingActivities"].([]any)) < 2 {
		t.Fatalf("DescribeScalingActivities unexpected: %d %+v", code, acts)
	}

	// 2. Amazon Neptune (Query XML)
	neptuneCall := func(op, form string) (int, string) {
		rr := httptest.NewRecorder()
		p := &gateway.ParsedRequest{Service: "neptune", Operation: op, Region: "us-east-1", RawBody: []byte(form)}
		if !svc.HandleAWS(rr, httptest.NewRequest(http.MethodPost, "/", nil), p, caller) {
			t.Fatalf("neptune:%s not handled", op)
		}
		return rr.Code, rr.Body.String()
	}
	if code, xmlBody := neptuneCall("CreateDBCluster", "DBClusterIdentifier=graph-prod&EngineVersion=1.3.2.1"); code != 200 || !strings.Contains(xmlBody, "<Port>8182</Port>") || !strings.Contains(xmlBody, "neptune.amazonaws.com") {
		t.Fatalf("Neptune CreateDBCluster failed: %d %s", code, xmlBody)
	}
	if code, xmlBody := neptuneCall("CreateDBInstance", "DBInstanceIdentifier=graph-node-1&DBClusterIdentifier=graph-prod"); code != 200 || !strings.Contains(xmlBody, "graph-node-1") {
		t.Fatalf("Neptune CreateDBInstance failed: %d %s", code, xmlBody)
	}
	if code, xmlBody := neptuneCall("CreateDBClusterSnapshot", "DBClusterSnapshotIdentifier=graph-snap-1&DBClusterIdentifier=graph-prod"); code != 200 || !strings.Contains(xmlBody, "graph-snap-1") {
		t.Fatalf("Neptune CreateDBClusterSnapshot failed: %d %s", code, xmlBody)
	}

	// 3. AWS SWF full decision + activity execution loop
	callJSON("swf", "RegisterDomain", map[string]any{"name": "orders", "workflowExecutionRetentionPeriodInDays": "7"})
	callJSON("swf", "RegisterWorkflowType", map[string]any{"domain": "orders", "name": "fulfill", "version": "1.0"})
	_, started := callJSON("swf", "StartWorkflowExecution", map[string]any{"domain": "orders", "workflowId": "wf-1", "workflowType": map[string]string{"name": "fulfill", "version": "1.0"}, "input": "{}"})
	runID := started["runId"].(string)
	_, dt1 := callJSON("swf", "PollForDecisionTask", map[string]any{"domain": "orders"})
	callJSON("swf", "RespondDecisionTaskCompleted", map[string]any{
		"taskToken": dt1["taskToken"],
		"decisions": []map[string]any{{
			"decisionType":                           "ScheduleActivityTask",
			"scheduleActivityTaskDecisionAttributes": map[string]any{"activityId": "a1", "activityType": map[string]string{"name": "charge", "version": "1.0"}, "input": "{}"},
		}},
	})
	_, at := callJSON("swf", "PollForActivityTask", map[string]any{"domain": "orders"})
	callJSON("swf", "RespondActivityTaskCompleted", map[string]any{"taskToken": at["taskToken"], "result": "ok"})
	_, dt2 := callJSON("swf", "PollForDecisionTask", map[string]any{"domain": "orders"})
	callJSON("swf", "RespondDecisionTaskCompleted", map[string]any{
		"taskToken": dt2["taskToken"],
		"decisions": []map[string]any{{"decisionType": "CompleteWorkflowExecution", "completeWorkflowExecutionDecisionAttributes": map[string]any{"result": "done"}}},
	})
	_, hist := callJSON("swf", "GetWorkflowExecutionHistory", map[string]any{"domain": "orders", "execution": map[string]string{"workflowId": "wf-1", "runId": runID}})
	if len(hist["events"].([]any)) < 6 {
		t.Fatalf("expected full SWF history, got %+v", hist)
	}

	// 4. Managed Service for Apache Flink (kinesisanalyticsv2)
	if code, res := callJSON("kinesisanalyticsv2", "CreateApplication", map[string]any{"ApplicationName": "clickstream", "RuntimeEnvironment": "FLINK-1_20"}); code != 200 || res["ApplicationDetail"].(map[string]any)["ApplicationStatus"] != "READY" {
		t.Fatalf("Flink CreateApplication failed: %d %+v", code, res)
	}
	callJSON("kinesisanalyticsv2", "StartApplication", map[string]any{"ApplicationName": "clickstream"})
	if _, d1 := callJSON("kinesisanalyticsv2", "DescribeApplication", map[string]any{"ApplicationName": "clickstream"}); d1["ApplicationDetail"].(map[string]any)["ApplicationStatus"] != "RUNNING" {
		t.Fatalf("expected RUNNING Flink app, got %+v", d1)
	}
	callJSON("kinesisanalyticsv2", "CreateApplicationSnapshot", map[string]any{"ApplicationName": "clickstream", "SnapshotName": "snap1"})
	callJSON("kinesisanalyticsv2", "StopApplication", map[string]any{"ApplicationName": "clickstream"})
	callJSON("kinesisanalyticsv2", "DeleteApplication", map[string]any{"ApplicationName": "clickstream"})

	// 5. AWS Account Management
	callJSON("account", "PutAccountName", map[string]any{"AccountName": "Prod Platform"})
	if _, info := callJSON("account", "GetAccountInformation", map[string]any{}); info["AccountName"] != "Prod Platform" {
		t.Fatalf("expected Prod Platform account name, got %+v", info)
	}
	callJSON("account", "PutAlternateContact", map[string]any{"AlternateContactType": "SECURITY", "Name": "SecOps", "EmailAddress": "sec@arena.local", "PhoneNumber": "+1555", "Title": "Lead"})
	if code, alt := callJSON("account", "GetAlternateContact", map[string]any{"AlternateContactType": "SECURITY"}); code != 200 || alt["AlternateContact"].(map[string]any)["EmailAddress"] != "sec@arena.local" {
		t.Fatalf("GetAlternateContact failed: %d %+v", code, alt)
	}
	callJSON("account", "EnableRegion", map[string]any{"RegionName": "af-south-1"})
	if _, rs := callJSON("account", "GetRegionOptStatus", map[string]any{"RegionName": "af-south-1"}); rs["RegionOptStatus"] != "ENABLED" {
		t.Fatalf("expected af-south-1 ENABLED, got %+v", rs)
	}
}
