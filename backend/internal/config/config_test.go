package config

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestConfigEvaluatesLiveResourcesAndDeliversSnapshot(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "config.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	ec2Store := ec2cp.NewStore(d)
	iamStore := iam.NewStore(d)
	ctx := context.Background()
	_ = ec2Store.Put(ctx, "s1", "111111111111", "us-east-1", "volume", "vol-unenc", ec2cp.Volume{ID: "vol-unenc", AccountID: "111111111111", Region: "us-east-1", Encrypted: false})
	_ = ec2Store.Put(ctx, "s1", "111111111111", "us-east-1", "sg", "sg-open", ec2cp.SecurityGroup{
		ID: "sg-open", AccountID: "111111111111", Region: "us-east-1",
		Ingress: []ec2cp.SGRule{{Protocol: "tcp", FromPort: 22, ToPort: 22, CidrIP: "0.0.0.0/0"}},
	})

	var uploadedKey string
	fakeGW := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && strings.Contains(r.URL.Path, "ConfigSnapshot") {
			uploadedKey = r.URL.Path
			w.WriteHeader(200)
			return
		}
		w.WriteHeader(200)
	})
	svc := NewService(d, ec2Store, iamStore)
	svc.SetGateway(fakeGW, func(sid string) *sts.CallerIdentity {
		return &sts.CallerIdentity{SessionID: sid, AccountID: "111111111111", AccessKeyID: "AKIA", SecretAccessKey: "SEC"}
	})
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}

	call := func(op string, body map[string]any) map[string]any {
		raw, _ := json.Marshal(body)
		rr := httptest.NewRecorder()
		p := &gateway.ParsedRequest{Service: "config", Operation: op, Region: "us-east-1", RawBody: raw}
		if !svc.HandleAWS(rr, httptest.NewRequest(http.MethodPost, "/", nil), p, caller) {
			t.Fatalf("%s not handled", op)
		}
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return out
	}

	call("PutConfigurationRecorder", map[string]any{"ConfigurationRecorder": map[string]any{"name": "default", "roleARN": "arn:aws:iam::111111111111:role/Cfg"}})
	call("PutDeliveryChannel", map[string]any{"DeliveryChannel": map[string]any{"name": "default", "s3BucketName": "cfg-bucket"}})
	call("StartConfigurationRecorder", map[string]any{"ConfigurationRecorderName": "default"})
	if !strings.Contains(uploadedKey, "AWSLogs/111111111111/Config/us-east-1/ConfigSnapshot/") {
		t.Fatalf("expected ConfigSnapshot delivered to S3, got %q", uploadedKey)
	}

	call("PutConfigRule", map[string]any{"ConfigRule": map[string]any{"ConfigRuleName": "enc-vol", "Source": map[string]any{"Owner": "AWS", "SourceIdentifier": "ENCRYPTED_VOLUMES"}}})
	call("PutConfigRule", map[string]any{"ConfigRule": map[string]any{"ConfigRuleName": "ssh-rule", "Source": map[string]any{"Owner": "AWS", "SourceIdentifier": "RESTRICTED_SSH"}}})

	summary := call("GetComplianceSummaryByConfigRule", map[string]any{})
	nonComp := summary["ComplianceSummary"].(map[string]any)["NonCompliantResourceCount"].(map[string]any)["CappedCount"].(float64)
	if nonComp != 2 {
		t.Fatalf("expected 2 non-compliant rules, got %+v", summary)
	}

	det := call("GetComplianceDetailsByConfigRule", map[string]any{"ConfigRuleName": "ssh-rule"})
	res := det["EvaluationResults"].([]any)
	if len(res) != 1 || res[0].(map[string]any)["ComplianceType"] != "NON_COMPLIANT" {
		t.Fatalf("expected sg-open NON_COMPLIANT detail, got %+v", det)
	}

	// Remediation CRUD + Execution + Status
	call("PutRemediationConfigurations", map[string]any{
		"RemediationConfigurations": []map[string]any{
			{
				"ConfigRuleName": "ssh-rule",
				"TargetType":     "SSM_DOCUMENT",
				"TargetId":       "AWS-DisablePublicAccessForSecurityGroup",
				"Automatic":      false,
			},
		},
	})
	remDesc := call("DescribeRemediationConfigurations", map[string]any{"ConfigRuleNames": []string{"ssh-rule"}})
	rems := remDesc["RemediationConfigurations"].([]any)
	if len(rems) != 1 || rems[0].(map[string]any)["TargetId"] != "AWS-DisablePublicAccessForSecurityGroup" {
		t.Fatalf("expected remediation config for ssh-rule, got %+v", remDesc)
	}
	call("StartRemediationExecution", map[string]any{
		"ConfigRuleName": "ssh-rule",
		"ResourceKeys":   []map[string]string{{"resourceType": "AWS::EC2::SecurityGroup", "resourceId": "sg-open"}},
	})
	remStatus := call("DescribeRemediationExecutionStatus", map[string]any{"ConfigRuleName": "ssh-rule"})
	statuses := remStatus["RemediationExecutionStatuses"].([]any)
	if len(statuses) != 1 || statuses[0].(map[string]any)["State"] != "SUCCEEDED" {
		t.Fatalf("expected SUCCEEDED remediation status, got %+v", remStatus)
	}
	call("DeleteRemediationConfiguration", map[string]any{"ConfigRuleName": "ssh-rule"})
	remAfter := call("DescribeRemediationConfigurations", map[string]any{"ConfigRuleNames": []string{"ssh-rule"}})
	if len(remAfter["RemediationConfigurations"].([]any)) != 0 {
		t.Fatalf("expected remediation deleted, got %+v", remAfter)
	}

	// GetResourceConfigHistory populated by evaluateRule
	hist := call("GetResourceConfigHistory", map[string]any{"resourceType": "AWS::EC2::SecurityGroup", "resourceId": "sg-open"})
	items := hist["configurationItems"].([]any)
	if len(items) == 0 {
		t.Fatalf("expected configuration history item for sg-open, got %+v", hist)
	}
}
