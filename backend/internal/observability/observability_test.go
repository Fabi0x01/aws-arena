package observability

import (
	"context"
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

func TestB6ObservabilityAndComplianceEngines(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(filepath.Join(t.TempDir(), "obs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "123456789012", PrincipalARN: "arn:aws:iam::123456789012:root"}

	// GuardDuty (AWS Config and AWS Backup now proxy directly to Floci).
	gd := NewGuardDutyService(d)
	rrDet := httptest.NewRecorder()
	gd.HandleAWS(rrDet, httptest.NewRequest(http.MethodPost, "/detector", nil), &gateway.ParsedRequest{Service: "guardduty", Operation: "CreateDetector", Region: "us-east-1", RawBody: []byte(`{"enable":true}`)}, caller)
	var detResp struct {
		DetectorId string `json:"detectorId"`
	}
	_ = json.Unmarshal(rrDet.Body.Bytes(), &detResp)
	gd.AnalyzeAuditEvent(ctx, "s1", "123456789012", "us-east-1", caller.PrincipalARN, "iam", "CreateAccessKey", true)
	rrLF := httptest.NewRecorder()
	gd.HandleAWS(rrLF, httptest.NewRequest(http.MethodPost, "/detector/"+detResp.DetectorId+"/findings", nil), &gateway.ParsedRequest{Service: "guardduty", Operation: "ListFindings", Region: "us-east-1", RawBody: []byte(`{}`)}, caller)
	if !strings.Contains(rrLF.Body.String(), `"findingIds":["`) {
		t.Fatalf("expected GuardDuty finding emitted, got %s", rrLF.Body.String())
	}

	// Composite Alarms, VPC Flow Log, CloudTrail Digest
	if !EvaluateCompositeAlarmRule(`ALARM("cpu") AND OK("mem")`, map[string]string{"cpu": "ALARM", "mem": "OK"}) {
		t.Fatal("expected composite alarm rule TRUE")
	}
	if EvaluateCompositeAlarmRule(`ALARM("cpu") AND ALARM("mem")`, map[string]string{"cpu": "ALARM", "mem": "OK"}) {
		t.Fatal("expected composite alarm rule FALSE")
	}
	line := FormatFlowLogRecord("123456789012", "eni-1", "10.0.1.5", "10.0.2.9", 12345, 443, 6, 4, 512, 100, 105, "ACCEPT")
	if !strings.HasPrefix(line, "2 123456789012 eni-1 10.0.1.5 10.0.2.9") {
		t.Fatalf("bad flow log line: %s", line)
	}
	digest, h := BuildCloudTrailDigest("123456789012", "us-east-1", "ct-bucket", "AWSLogs/log.gz", []byte("records"), "prev")
	if len(h) != 64 || !strings.Contains(string(digest), h) {
		t.Fatalf("bad cloudtrail digest: %s", digest)
	}

	// GuardDuty multi-service detection, UpdateDetector, Archive/Unarchive + service.archived schema
	rrUpd := httptest.NewRecorder()
	gd.HandleAWS(rrUpd, httptest.NewRequest(http.MethodPost, "/detector/"+detResp.DetectorId, nil), &gateway.ParsedRequest{Service: "guardduty", Operation: "UpdateDetector", Region: "us-east-1", RawBody: []byte(`{"enable":true,"findingPublishingFrequency":"FIFTEEN_MINUTES"}`)}, caller)
	gd.AnalyzeAuditEvent(ctx, "s1", "123456789012", "us-east-1", caller.PrincipalARN, "cloudtrail", "StopLogging", true)
	rrLF2 := httptest.NewRecorder()
	gd.HandleAWS(rrLF2, httptest.NewRequest(http.MethodPost, "/detector/"+detResp.DetectorId+"/findings", nil), &gateway.ParsedRequest{Service: "guardduty", Operation: "ListFindings", Region: "us-east-1", RawBody: []byte(`{}`)}, caller)
	var lf2 struct{ FindingIds []string `json:"findingIds"` }
	_ = json.Unmarshal(rrLF2.Body.Bytes(), &lf2)
	if len(lf2.FindingIds) < 2 {
		t.Fatalf("expected >=2 findings incl CloudTrailLoggingDisabled, got %+v", lf2)
	}
	archBody, _ := json.Marshal(map[string]any{"findingIds": []string{lf2.FindingIds[0]}})
	gd.HandleAWS(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/detector/"+detResp.DetectorId+"/findings/archive", nil), &gateway.ParsedRequest{Service: "guardduty", Operation: "ArchiveFindings", Region: "us-east-1", RawBody: archBody}, caller)
	rrGF := httptest.NewRecorder()
	gd.HandleAWS(rrGF, httptest.NewRequest(http.MethodPost, "/detector/"+detResp.DetectorId+"/findings/get", nil), &gateway.ParsedRequest{Service: "guardduty", Operation: "GetFindings", Region: "us-east-1", RawBody: archBody}, caller)
	if !strings.Contains(rrGF.Body.String(), `"archived":true`) {
		t.Fatalf("expected service.archived=true, got %s", rrGF.Body.String())
	}
	gd.HandleAWS(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/detector/"+detResp.DetectorId+"/findings/unarchive", nil), &gateway.ParsedRequest{Service: "guardduty", Operation: "UnarchiveFindings", Region: "us-east-1", RawBody: archBody}, caller)
	rrGF2 := httptest.NewRecorder()
	gd.HandleAWS(rrGF2, httptest.NewRequest(http.MethodPost, "/detector/"+detResp.DetectorId+"/findings/get", nil), &gateway.ParsedRequest{Service: "guardduty", Operation: "GetFindings", Region: "us-east-1", RawBody: archBody}, caller)
	if !strings.Contains(rrGF2.Body.String(), `"archived":false`) {
		t.Fatalf("expected service.archived=false after unarchive, got %s", rrGF2.Body.String())
	}
}

func TestXRayTraceIngestionAndServiceGraph(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "xray.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	xs := NewXRayService(d)
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "123456789012"}

	parent := `{"id":"1111111111111111","trace_id":"1-67000000-aaaaaaaaaaaaaaaaaaaaaaaa","name":"api-gw","origin":"AWS::ApiGateway::Stage","start_time":100.0,"end_time":100.5}`
	child := `{"id":"2222222222222222","parent_id":"1111111111111111","trace_id":"1-67000000-aaaaaaaaaaaaaaaaaaaaaaaa","name":"orders-fn","origin":"AWS::Lambda::Function","start_time":100.1,"end_time":100.4}`
	body, _ := json.Marshal(map[string]any{"TraceSegmentDocuments": []string{parent, child}})
	xs.HandleAWS(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/TraceSegments", nil), &gateway.ParsedRequest{Service: "xray", Operation: "PutTraceSegments", Region: "us-east-1", RawBody: body}, caller)

	rrSum := httptest.NewRecorder()
	xs.HandleAWS(rrSum, httptest.NewRequest(http.MethodPost, "/TraceSummaries", nil), &gateway.ParsedRequest{Service: "xray", Operation: "GetTraceSummaries", Region: "us-east-1", RawBody: []byte(`{}`)}, caller)
	if !strings.Contains(rrSum.Body.String(), "1-67000000-aaaaaaaaaaaaaaaaaaaaaaaa") {
		t.Fatalf("expected trace summary, got %s", rrSum.Body.String())
	}

	rrSG := httptest.NewRecorder()
	xs.HandleAWS(rrSG, httptest.NewRequest(http.MethodPost, "/ServiceGraph", nil), &gateway.ParsedRequest{Service: "xray", Operation: "GetServiceGraph", Region: "us-east-1", RawBody: []byte(`{}`)}, caller)
	if !strings.Contains(rrSG.Body.String(), "orders-fn") || !strings.Contains(rrSG.Body.String(), "api-gw") {
		t.Fatalf("expected service graph nodes, got %s", rrSG.Body.String())
	}
}

func TestCompositeAlarmNestedASTAndXRaySubsegmentsAndSampling(t *testing.T) {
	states := map[string]string{"a": "OK", "b": "ALARM", "c": "ALARM", "d": "INSUFFICIENT_DATA"}
	if !EvaluateCompositeAlarmRule(`(ALARM("a") OR ALARM("b")) AND NOT OK("c")`, states) {
		t.Fatal("expected nested parenthesized rule TRUE")
	}
	if EvaluateCompositeAlarmRule(`NOT (ALARM("b") AND NOT OK("c"))`, states) {
		t.Fatal("expected negated parenthesized rule FALSE")
	}
	if !EvaluateCompositeAlarmRule(`INSUFFICIENT_DATA("d") AND NOT FALSE`, states) {
		t.Fatal("expected INSUFFICIENT_DATA rule TRUE")
	}

	d, err := db.Open(filepath.Join(t.TempDir(), "xray2.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	xs := NewXRayService(d)
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "123456789012"}

	nested := `{"id":"aaa111","trace_id":"1-67000000-bbbbbbbbbbbbbbbbbbbbbbbb","name":"checkout","origin":"AWS::Lambda::Function","start_time":10.0,"end_time":10.4,"subsegments":[{"id":"bbb222","name":"OrdersTable","namespace":"aws","start_time":10.1,"end_time":10.2}]}`
	body, _ := json.Marshal(map[string]any{"TraceSegmentDocuments": []string{nested}})
	xs.HandleAWS(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/TraceSegments", nil), &gateway.ParsedRequest{Service: "xray", Operation: "PutTraceSegments", Region: "us-east-1", RawBody: body}, caller)

	rrSG := httptest.NewRecorder()
	xs.HandleAWS(rrSG, httptest.NewRequest(http.MethodPost, "/ServiceGraph", nil), &gateway.ParsedRequest{Service: "xray", Operation: "GetServiceGraph", Region: "us-east-1", RawBody: []byte(`{}`)}, caller)
	if !strings.Contains(rrSG.Body.String(), "OrdersTable") {
		t.Fatalf("expected nested subsegment node OrdersTable in ServiceGraph, got %s", rrSG.Body.String())
	}

	rrCr := httptest.NewRecorder()
	xs.HandleAWS(rrCr, httptest.NewRequest(http.MethodPost, "/CreateSamplingRule", nil), &gateway.ParsedRequest{Service: "xray", Operation: "CreateSamplingRule", Region: "us-east-1", RawBody: []byte(`{"SamplingRule":{"RuleName":"custom","FixedRate":0.5}}`)}, caller)
	if rrCr.Code != http.StatusOK || !strings.Contains(rrCr.Body.String(), "custom") {
		t.Fatalf("CreateSamplingRule failed: %d %s", rrCr.Code, rrCr.Body.String())
	}
	rrList := httptest.NewRecorder()
	xs.HandleAWS(rrList, httptest.NewRequest(http.MethodPost, "/GetSamplingRules", nil), &gateway.ParsedRequest{Service: "xray", Operation: "GetSamplingRules", Region: "us-east-1", RawBody: []byte(`{}`)}, caller)
	if !strings.Contains(rrList.Body.String(), "custom") {
		t.Fatalf("GetSamplingRules missing custom: %s", rrList.Body.String())
	}
	xs.HandleAWS(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/DeleteSamplingRule", nil), &gateway.ParsedRequest{Service: "xray", Operation: "DeleteSamplingRule", Region: "us-east-1", RawBody: []byte(`{"RuleName":"custom"}`)}, caller)
	rrAfter := httptest.NewRecorder()
	xs.HandleAWS(rrAfter, httptest.NewRequest(http.MethodPost, "/GetSamplingRules", nil), &gateway.ParsedRequest{Service: "xray", Operation: "GetSamplingRules", Region: "us-east-1", RawBody: []byte(`{}`)}, caller)
	if strings.Contains(rrAfter.Body.String(), `"RuleName":"custom"`) {
		t.Fatalf("expected custom rule deleted: %s", rrAfter.Body.String())
	}
}
