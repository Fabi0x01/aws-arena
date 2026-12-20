package gateway

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestM12GuardDutyXRayAndJSONARNs(t *testing.T) {
	sigAuth := func(svc, region string) string {
		return "AWS4-HMAC-SHA256 Credential=AKIA1234/20261219/" + region + "/" + svc + "/aws4_request, SignedHeaders=host, Signature=deadbeef"
	}

	// GuardDuty REST-JSON routes (10 ops).
	gdCases := []struct {
		method, path, wantOp, wantARN string
	}{
		{http.MethodPost, "/detector", "CreateDetector", "*"},
		{http.MethodGet, "/detector", "ListDetectors", "*"},
		{http.MethodGet, "/detector/det-1", "GetDetector", "arn:aws:guardduty:us-east-1:*:detector/det-1"},
		{http.MethodPost, "/detector/det-1", "UpdateDetector", "arn:aws:guardduty:us-east-1:*:detector/det-1"},
		{http.MethodDelete, "/detector/det-1", "DeleteDetector", "arn:aws:guardduty:us-east-1:*:detector/det-1"},
		{http.MethodPost, "/detector/det-1/findings", "ListFindings", "arn:aws:guardduty:us-east-1:*:detector/det-1"},
		{http.MethodPost, "/detector/det-1/findings/create", "CreateSampleFindings", "arn:aws:guardduty:us-east-1:*:detector/det-1"},
		{http.MethodPost, "/detector/det-1/findings/get", "GetFindings", "arn:aws:guardduty:us-east-1:*:detector/det-1"},
		{http.MethodPost, "/detector/det-1/findings/archive", "ArchiveFindings", "arn:aws:guardduty:us-east-1:*:detector/det-1"},
		{http.MethodPost, "/detector/det-1/findings/unarchive", "UnarchiveFindings", "arn:aws:guardduty:us-east-1:*:detector/det-1"},
	}
	for _, tc := range gdCases {
		req := httptest.NewRequest(tc.method, tc.path, bytes.NewReader([]byte(`{}`)))
		req.Header.Set("Authorization", sigAuth("guardduty", "us-east-1"))
		p, err := ClassifyRequest(req, []byte(`{}`))
		if err != nil {
			t.Fatalf("guardduty %s %s: %v", tc.method, tc.path, err)
		}
		if p.Operation != tc.wantOp || p.Action != "guardduty:"+tc.wantOp || p.ResourceARNs[0] != tc.wantARN {
			t.Fatalf("guardduty %s %s: got op=%s action=%s arns=%v, want %s/%s", tc.method, tc.path, p.Operation, p.Action, p.ResourceARNs, tc.wantOp, tc.wantARN)
		}
	}

	// X-Ray REST-JSON routes (7 ops).
	xrCases := []struct {
		path, body, wantOp, wantARN string
	}{
		{"/TraceSegments", `{}`, "PutTraceSegments", "*"},
		{"/TraceSummaries", `{}`, "GetTraceSummaries", "*"},
		{"/Traces", `{}`, "BatchGetTraces", "*"},
		{"/ServiceGraph", `{}`, "GetServiceGraph", "*"},
		{"/CreateGroup", `{"GroupName":"errs"}`, "CreateGroup", "arn:aws:xray:us-east-1:*:group/errs/*"},
		{"/Groups", `{}`, "GetGroups", "*"},
		{"/DeleteGroup", `{"GroupARN":"arn:aws:xray:us-east-1:111111111111:group/errs/abc"}`, "DeleteGroup", "arn:aws:xray:us-east-1:111111111111:group/errs/abc"},
	}
	for _, tc := range xrCases {
		req := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewReader([]byte(tc.body)))
		req.Header.Set("Authorization", sigAuth("xray", "us-east-1"))
		p, err := ClassifyRequest(req, []byte(tc.body))
		if err != nil {
			t.Fatalf("xray %s: %v", tc.path, err)
		}
		if p.Operation != tc.wantOp || p.Action != "xray:"+tc.wantOp || p.ResourceARNs[0] != tc.wantARN {
			t.Fatalf("xray %s: got op=%s action=%s arns=%v, want %s/%s", tc.path, p.Operation, p.Action, p.ResourceARNs, tc.wantOp, tc.wantARN)
		}
	}

	// JSON 1.0 / 1.1 ARNs for monitoring, cloudtrail, and config.
	jsonCases := []struct {
		svc, target, body, wantOp, wantARN string
	}{
		{"monitoring", "GraniteServiceVersion20100801.PutMetricAlarm", `{"AlarmName":"high-cpu"}`, "PutMetricAlarm", "arn:aws:cloudwatch:us-east-1:*:alarm:high-cpu"},
		{"monitoring", "GraniteServiceVersion20100801.DeleteAlarms", `{"AlarmNames":["a1"]}`, "DeleteAlarms", "arn:aws:cloudwatch:us-east-1:*:alarm:a1"},
		{"monitoring", "GraniteServiceVersion20100801.PutDashboard", `{"DashboardName":"main"}`, "PutDashboard", "arn:aws:cloudwatch::*:dashboard/main"},
		{"cloudtrail", "CloudTrail_20131101.StartLogging", `{"Name":"audit-trail"}`, "StartLogging", "arn:aws:cloudtrail:us-east-1:*:trail/audit-trail"},
		{"cloudtrail", "com.amazonaws.cloudtrail.v20131101.CloudTrail_20131101.CreateTrail", `{"Name":"audit-trail","S3BucketName":"audit-bkt"}`, "CreateTrail", "arn:aws:cloudtrail:us-east-1:*:trail/audit-trail"},
		{"config", "StarlingDoveService.PutConfigRule", `{"ConfigRule":{"ConfigRuleName":"s3-pub"}}`, "PutConfigRule", "arn:aws:config:us-east-1:*:config-rule/s3-pub"},
		{"config", "StarlingDoveService.PutConfigurationRecorder", `{"ConfigurationRecorder":{"name":"default"}}`, "PutConfigurationRecorder", "arn:aws:config:us-east-1:*:configuration-recorder/default"},
	}
	for _, tc := range jsonCases {
		req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader([]byte(tc.body)))
		req.Header.Set("Authorization", sigAuth(tc.svc, "us-east-1"))
		req.Header.Set("X-Amz-Target", tc.target)
		p, err := ClassifyRequest(req, []byte(tc.body))
		if err != nil {
			t.Fatalf("%s %s: %v", tc.svc, tc.target, err)
		}
		wantActionSvc := tc.svc
		if tc.svc == "monitoring" {
			wantActionSvc = "cloudwatch"
		}
		if p.Operation != tc.wantOp || p.Action != wantActionSvc+":"+tc.wantOp {
			t.Fatalf("%s %s: got op=%s action=%s, want %s/%s:%s", tc.svc, tc.target, p.Operation, p.Action, tc.wantOp, wantActionSvc, tc.wantOp)
		}
		if len(p.ResourceARNs) == 0 || p.ResourceARNs[0] != tc.wantARN {
			t.Fatalf("%s %s: got arns=%v, want %s", tc.svc, tc.target, p.ResourceARNs, tc.wantARN)
		}
	}

	// Malformed X-Amz-Target headers must be rejected to prevent empty-action IAM bypass.
	badTargets := []string{"NoDot", ".CreateTrail", "CloudTrail_20131101.", "CloudTrail_20131101.CreateTrail ", "CloudTrail_20131101.Create\tTrail"}
	for _, tgt := range badTargets {
		req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader([]byte(`{}`)))
		req.Header.Set("Authorization", sigAuth("cloudtrail", "us-east-1"))
		req.Header.Set("X-Amz-Target", tgt)
		if _, err := ClassifyRequest(req, []byte(`{}`)); err == nil {
			t.Fatalf("expected error for malformed X-Amz-Target %q", tgt)
		}
	}
}
