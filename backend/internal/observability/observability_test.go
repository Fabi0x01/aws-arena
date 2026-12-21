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
}
