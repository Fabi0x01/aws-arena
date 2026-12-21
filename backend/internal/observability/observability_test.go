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

	// AWS Config
	cfg := NewConfigService(d)
	cfg.SetEvaluator(func(_ context.Context, _, _, _ string, rule ConfigRule) []ConfigEvaluation {
		return []ConfigEvaluation{{ComplianceResourceType: "AWS::S3::Bucket", ComplianceResourceId: "b1", ComplianceType: "NON_COMPLIANT", Annotation: "public"}}
	})
	callCfg := func(op string, body string) string {
		rr := httptest.NewRecorder()
		cfg.HandleAWS(rr, httptest.NewRequest(http.MethodPost, "/", nil), &gateway.ParsedRequest{Service: "config", Operation: op, Region: "us-east-1", RawBody: []byte(body)}, caller)
		if rr.Code != http.StatusOK {
			t.Fatalf("config.%s: %d %s", op, rr.Code, rr.Body.String())
		}
		return rr.Body.String()
	}
	callCfg("PutConfigurationRecorder", `{"ConfigurationRecorder":{"name":"default","roleARN":"arn:aws:iam::123456789012:role/r"}}`)
	callCfg("PutConfigRule", `{"ConfigRule":{"ConfigRuleName":"s3-no-public"}}`)
	callCfg("StartConfigRulesEvaluation", `{"ConfigRuleNames":["s3-no-public"]}`)
	if out := callCfg("DescribeComplianceByConfigRule", `{}`); !strings.Contains(out, "NON_COMPLIANT") {
		t.Fatalf("expected NON_COMPLIANT, got %s", out)
	}

	// GuardDuty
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

	// AWS Backup
	bk := NewBackupService(d)
	rrV := httptest.NewRecorder()
	bk.HandleAWS(rrV, httptest.NewRequest(http.MethodPut, "/backup-vaults/default", nil), &gateway.ParsedRequest{Service: "backup", Operation: "CreateBackupVault", Region: "us-east-1", RawBody: []byte(`{}`)}, caller)
	rrJob := httptest.NewRecorder()
	bk.HandleAWS(rrJob, httptest.NewRequest(http.MethodPut, "/backup-jobs", nil), &gateway.ParsedRequest{Service: "backup", Operation: "StartBackupJob", Region: "us-east-1", RawBody: []byte(`{"BackupVaultName":"default","ResourceArn":"arn:aws:rds:us-east-1:123456789012:db:db1"}`)}, caller)
	if !strings.Contains(rrJob.Body.String(), "COMPLETED") {
		t.Fatalf("expected backup job COMPLETED, got %s", rrJob.Body.String())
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
