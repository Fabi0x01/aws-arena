package securityhub

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func callSH(t *testing.T, svc *Service, method, rawPath string, body map[string]any, caller *sts.CallerIdentity) (int, map[string]any) {
	t.Helper()
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	req := httptest.NewRequest(method, rawPath, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	svc.HandleAWS(rec, req, &gateway.ParsedRequest{Service: "securityhub", Operation: rawPath, RawBody: raw, Region: "us-east-1"}, caller)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestSecurityHubNotSubscribedReturnsInvalidAccessException(t *testing.T) {
	st, err := db.Open(filepath.Join(t.TempDir(), "sh0.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	svc := NewService(st, nil, nil)
	caller := &sts.CallerIdentity{SessionID: "s-sh0", AccountID: "111111111111", PrincipalARN: "arn:aws:iam::111111111111:role/ArenaAdmin", IsRoot: true}
	code, resp := callSH(t, svc, http.MethodGet, "/accounts", nil, caller)
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 InvalidAccessException before EnableSecurityHub, got %d %+v", code, resp)
	}
	if resp["Code"] != "InvalidAccessException" {
		t.Fatalf("expected Code=InvalidAccessException, got %+v", resp)
	}
}

func TestSecurityHubEnableEvaluateAndRemediateSG(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "sh1.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ec2Store := ec2cp.NewStore(st)
	iamStore := iam.NewStore(st)
	eval := iam.NewEvaluator(iamStore)
	svc := NewService(st, iamStore, eval)
	sid, acct, reg := "s-sh1", "111111111111", "us-east-1"
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: acct, PrincipalARN: "arn:aws:iam::" + acct + ":role/ArenaAdmin", IsRoot: true}

	// Seed SG with TCP/22 open to 0.0.0.0/0
	_ = ec2Store.Put(ctx, sid, acct, reg, "sg", "sg-open", ec2cp.SecurityGroup{
		ID: "sg-open", AccountID: acct, Region: reg, VpcID: "vpc-1", Name: "open-ssh",
		Ingress: []ec2cp.SGRule{{Protocol: "tcp", FromPort: 22, ToPort: 22, CidrIP: "0.0.0.0/0"}},
	})

	// EnableSecurityHub auto-enables FSBP & CIS standards
	code, _ := callSH(t, svc, http.MethodPost, "/accounts", map[string]any{"EnableDefaultStandards": true}, caller)
	if code != 200 {
		t.Fatalf("EnableSecurityHub failed: %d", code)
	}
	code, stds := callSH(t, svc, http.MethodGet, "/standards/subscriptions", nil, caller)
	if code != 200 || len(stds["StandardsSubscriptions"].([]any)) < 2 {
		t.Fatalf("expected >= 2 default standards enabled, got %d %+v", code, stds)
	}

	// GetFindings shows FAILED HIGH finding for open SSH
	code, fResp := callSH(t, svc, http.MethodPost, "/findings", map[string]any{}, caller)
	if code != 200 {
		t.Fatalf("GetFindings failed: %d %+v", code, fResp)
	}
	foundSSH := false
	for _, item := range fResp["Findings"].([]any) {
		f := item.(map[string]any)
		if f["GeneratorId"] == "EC2.19" && f["Compliance"].(map[string]any)["Status"] == "FAILED" {
			foundSSH = true
			if f["Severity"].(map[string]any)["Label"] != "HIGH" {
				t.Fatalf("expected HIGH severity for EC2.19, got %+v", f)
			}
		}
	}
	if !foundSSH {
		t.Fatalf("expected FAILED EC2.19 finding for open SSH SG, got %+v", fResp["Findings"])
	}

	// Remediate SG -> EC2.19 passes
	_ = ec2Store.Put(ctx, sid, acct, reg, "sg", "sg-open", ec2cp.SecurityGroup{
		ID: "sg-open", AccountID: acct, Region: reg, VpcID: "vpc-1", Name: "open-ssh",
		Ingress: []ec2cp.SGRule{{Protocol: "tcp", FromPort: 22, ToPort: 22, CidrIP: "10.0.0.0/8"}},
	})
	_, fResp = callSH(t, svc, http.MethodPost, "/findings", map[string]any{}, caller)
	for _, item := range fResp["Findings"].([]any) {
		f := item.(map[string]any)
		if f["GeneratorId"] == "EC2.19" && f["Compliance"].(map[string]any)["Status"] == "FAILED" {
			t.Fatalf("expected EC2.19 remediated (not FAILED), got %+v", f)
		}
	}
}

func TestSecurityHubDisableControlSuppressFindingAndImport(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "sh2.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ec2Store := ec2cp.NewStore(st)
	svc := NewService(st, nil, nil)
	sid, acct, reg := "s-sh2", "111111111111", "us-east-1"
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: acct, PrincipalARN: "arn:aws:iam::" + acct + ":role/ArenaAdmin", IsRoot: true}
	_ = ec2Store.Put(ctx, sid, acct, reg, "sg", "sg-rdp", ec2cp.SecurityGroup{
		ID: "sg-rdp", AccountID: acct, Region: reg, VpcID: "vpc-1", Name: "open-rdp",
		Ingress: []ec2cp.SGRule{{Protocol: "tcp", FromPort: 3389, ToPort: 3389, CidrIP: "0.0.0.0/0"}},
	})
	_, _ = callSH(t, svc, http.MethodPost, "/accounts", map[string]any{"EnableDefaultStandards": true}, caller)

	// Suppress finding via BatchUpdateFindings
	_, fResp := callSH(t, svc, http.MethodPost, "/findings", map[string]any{}, caller)
	var rdpID, rdpProd string
	for _, item := range fResp["Findings"].([]any) {
		f := item.(map[string]any)
		if f["GeneratorId"] == "EC2.19" {
			rdpID = f["Id"].(string)
			rdpProd = f["ProductArn"].(string)
			break
		}
	}
	if rdpID == "" {
		t.Fatalf("expected EC2.19 finding for RDP")
	}
	code, _ := callSH(t, svc, http.MethodPatch, "/findings/batchupdate", map[string]any{
		"FindingIdentifiers": []map[string]string{{"Id": rdpID, "ProductArn": rdpProd}},
		"Workflow":           map[string]string{"Status": "SUPPRESSED"},
		"Note":               map[string]string{"Text": "Accepted risk", "UpdatedBy": "secops"},
	}, caller)
	if code != 200 {
		t.Fatalf("BatchUpdateFindings failed: %d", code)
	}
	_, fResp = callSH(t, svc, http.MethodPost, "/findings", map[string]any{}, caller)
	for _, item := range fResp["Findings"].([]any) {
		f := item.(map[string]any)
		if f["Id"] == rdpID {
			if f["Workflow"].(map[string]any)["Status"] != "SUPPRESSED" || f["Note"].(map[string]any)["Text"] != "Accepted risk" {
				t.Fatalf("expected SUPPRESSED workflow & note persisted, got %+v", f)
			}
		}
	}

	// Disable control via URL-escaped control ARN
	ctrlARN := "arn:aws:securityhub:us-east-1:111111111111:control/aws-foundational-security-best-practices/v/1.0.0/EC2.19"
	code, _ = callSH(t, svc, http.MethodPatch, "/standards/control/"+url.PathEscape(ctrlARN), map[string]any{
		"ControlStatus":  "DISABLED",
		"DisabledReason": "Covered by firewall",
	}, caller)
	if code != 200 {
		t.Fatalf("UpdateStandardsControl failed: %d", code)
	}
	_, fResp = callSH(t, svc, http.MethodPost, "/findings", map[string]any{}, caller)
	for _, item := range fResp["Findings"].([]any) {
		if item.(map[string]any)["GeneratorId"] == "EC2.19" {
			t.Fatalf("disabled control EC2.19 should be omitted from findings")
		}
	}

	// Import custom ASFF finding & verify GetInsights
	code, imp := callSH(t, svc, http.MethodPost, "/findings/import", map[string]any{
		"Findings": []map[string]any{{
			"Id":          "custom-1",
			"ProductArn":  "arn:aws:securityhub:us-east-1:111111111111:product/111111111111/default",
			"GeneratorId": "custom-scanner",
			"Title":       "Custom Critical Alert",
			"Severity":    map[string]any{"Label": "CRITICAL"},
			"Compliance":  map[string]any{"Status": "FAILED"},
		}},
	}, caller)
	if code != 200 || imp["SuccessCount"].(float64) != 1 {
		t.Fatalf("BatchImportFindings failed: %d %+v", code, imp)
	}
	_, ins := callSH(t, svc, http.MethodPost, "/insights/get", map[string]any{}, caller)
	if len(ins["Insights"].([]any)) == 0 {
		t.Fatalf("expected non-empty Insights, got %+v", ins)
	}
}
