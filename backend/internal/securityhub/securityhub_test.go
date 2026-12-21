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

func TestSecurityHubInsightsAndActionTargets(t *testing.T) {
	st, err := db.Open(filepath.Join(t.TempDir(), "sh-ins.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := NewService(st, nil, nil)
	caller := &sts.CallerIdentity{SessionID: "s-ins", AccountID: "111111111111", PrincipalARN: "arn:aws:iam::111111111111:role/ArenaAdmin", IsRoot: true}
	callSH(t, svc, http.MethodPost, "/accounts", map[string]any{"EnableDefaultStandards": true}, caller)
	callSH(t, svc, http.MethodPost, "/findings/import", map[string]any{
		"Findings": []map[string]any{
			{"Id": "f1", "ProductArn": "arn:aws:securityhub:us-east-1:111111111111:product/custom", "GeneratorId": "G1", "Title": "T1", "Severity": map[string]any{"Label": "HIGH"}, "Compliance": map[string]any{"Status": "FAILED"}},
		},
	}, caller)

	code, insResp := callSH(t, svc, http.MethodPost, "/insights", map[string]any{"Name": "BySev", "GroupByAttribute": "SeverityLabel"}, caller)
	if code != 200 || insResp["InsightArn"] == "" {
		t.Fatalf("CreateInsight failed: %d %+v", code, insResp)
	}
	insARN := insResp["InsightArn"].(string)
	rCode, rResp := callSH(t, svc, http.MethodGet, "/insights/results/"+insARN, nil, caller)
	if rCode != 200 || rResp["InsightResults"] == nil {
		t.Fatalf("GetInsightResults failed: %d %+v", rCode, rResp)
	}
	if atCode, atResp := callSH(t, svc, http.MethodPost, "/actionTargets", map[string]any{"Name": "Notify", "Id": "notify", "Description": "send"}, caller); atCode != 200 || atResp["ActionTargetArn"] == "" {
		t.Fatalf("CreateActionTarget failed: %d %+v", atCode, atResp)
	}
	if dCode, dResp := callSH(t, svc, http.MethodPost, "/actionTargets/get", map[string]any{}, caller); dCode != 200 || len(dResp["ActionTargets"].([]any)) != 1 {
		t.Fatalf("DescribeActionTargets failed: %d %+v", dCode, dResp)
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

func TestSecurityHubRealSchemaControlsRoutesOverrideMergeAndSummary(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "sh3.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ec2Store := ec2cp.NewStore(st)
	iamStore := iam.NewStore(st)
	eval := iam.NewEvaluator(iamStore)
	svc := NewService(st, iamStore, eval)
	sid, acct, reg := "s-sh3", "111111111111", "us-east-1"
	now := "2026-12-10T00:00:00Z"
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: acct, PrincipalARN: "arn:aws:iam::" + acct + ":role/ArenaAdmin", IsRoot: true}

	// EC2 real-schema rows: IMDSv1 instance, unencrypted volume, VPC without flowlog or S3 VPCE
	_ = ec2Store.Put(ctx, sid, acct, reg, "instance", "i-imds1", ec2cp.Instance{ID: "i-imds1", AccountID: acct, Region: reg, HttpTokens: "optional", State: "running"})
	_ = ec2Store.Put(ctx, sid, acct, reg, "volume", "vol-plain", ec2cp.Volume{ID: "vol-plain", AccountID: acct, Region: reg, Encrypted: false, State: "available"})
	_ = ec2Store.Put(ctx, sid, acct, reg, "vpc", "vpc-noflow", ec2cp.VPC{ID: "vpc-noflow", AccountID: acct, Region: reg, CidrBlock: "10.0.0.0/16", State: "available"})
	_ = ec2Store.Put(ctx, sid, acct, reg, "vpc", "vpc-ok", ec2cp.VPC{ID: "vpc-ok", AccountID: acct, Region: reg, CidrBlock: "10.1.0.0/16", State: "available"})
	_ = ec2Store.Put(ctx, sid, acct, reg, "flowlog", "fl-ok", ec2cp.FlowLog{ID: "fl-ok", AccountID: acct, Region: reg, ResourceID: "vpc-ok"})
	_ = ec2Store.Put(ctx, sid, acct, reg, "vpce", "vpce-s3", ec2cp.VpcEndpoint{ID: "vpce-s3", AccountID: acct, Region: reg, VpcID: "vpc-ok", ServiceName: "com.amazonaws.us-east-1.s3"})

	// EKS real-schema camelCase row (public-only)
	eksRaw, _ := json.Marshal(map[string]any{"resourcesVpcConfig": map[string]any{"endpointPublicAccess": true, "endpointPrivateAccess": false}})
	_, _ = st.WriteDB().ExecContext(ctx,
		`INSERT INTO eks_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, ?, ?, 'cluster', 'eks-pub', ?, ?)`,
		sid, acct, reg, string(eksRaw), now)

	// ECR real-schema camelCase row (no scan on push, mutable)
	ecrRaw, _ := json.Marshal(map[string]any{"imageTagMutability": "MUTABLE", "imageScanningConfiguration": map[string]any{"scanOnPush": false}})
	_, _ = st.WriteDB().ExecContext(ctx,
		`INSERT INTO ecr_repositories (session_id, account_id, region, name, data_json, updated_at) VALUES (?, ?, ?, 'repo-weak', ?, ?)`,
		sid, acct, reg, string(ecrRaw), now)

	// ELBv2 real-schema snake_case lb + separate listener (one HTTP-only, one HTTPS)
	lbHTTP := "arn:aws:elasticloadbalancing:" + reg + ":" + acct + ":loadbalancer/app/http/1"
	lbTLS := "arn:aws:elasticloadbalancing:" + reg + ":" + acct + ":loadbalancer/app/tls/2"
	lbHTTPRaw, _ := json.Marshal(map[string]any{"arn": lbHTTP, "scheme": "internet-facing"})
	lbTLSRaw, _ := json.Marshal(map[string]any{"arn": lbTLS, "scheme": "internet-facing"})
	lisTLSRaw, _ := json.Marshal(map[string]any{"load_balancer_arn": lbTLS, "protocol": "HTTPS"})
	_, _ = st.WriteDB().ExecContext(ctx, `INSERT INTO elbv2_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, ?, ?, 'lb', 'lb-http', ?, ?)`, sid, acct, reg, string(lbHTTPRaw), now)
	_, _ = st.WriteDB().ExecContext(ctx, `INSERT INTO elbv2_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, ?, ?, 'lb', 'lb-tls', ?, ?)`, sid, acct, reg, string(lbTLSRaw), now)
	_, _ = st.WriteDB().ExecContext(ctx, `INSERT INTO elbv2_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, ?, ?, 'listener', 'lis-tls', ?, ?)`, sid, acct, reg, string(lisTLSRaw), now)

	// IAM roles: one anonymous Principal:"*", one benign with Action:"*" (must PASS IAM.4)
	_, _ = iamStore.CreateRole(ctx, sid, acct, "AnonRole", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"AWS": "*"}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
	})
	_, _ = iamStore.CreateRole(ctx, sid, acct, "BenignStarAction", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"Service": "ec2.amazonaws.com"}, Action: iam.StringOrSlice{"*"}}},
	})

	// Enable hub and verify POST /standards/get and POST /standards/controls/<arn>
	_, _ = callSH(t, svc, http.MethodPost, "/accounts", map[string]any{"EnableDefaultStandards": true}, caller)
	code, stdResp := callSH(t, svc, http.MethodPost, "/standards/get", map[string]any{}, caller)
	if code != 200 || len(stdResp["StandardsSubscriptions"].([]any)) < 2 {
		t.Fatalf("POST /standards/get failed: %d %+v", code, stdResp)
	}
	fsbpARN := url.PathEscape("arn:aws:securityhub:" + reg + "::standards/aws-foundational-security-best-practices/v/1.0.0")
	code, ctrlResp := callSH(t, svc, http.MethodPost, "/standards/controls/"+fsbpARN, map[string]any{}, caller)
	if code != 200 || len(ctrlResp["Controls"].([]any)) < 10 {
		t.Fatalf("POST /standards/controls failed: %d %+v", code, ctrlResp)
	}

	_, fResp := callSH(t, svc, http.MethodPost, "/findings", map[string]any{}, caller)
	statusOf := func(gen, resSuffix string) string {
		for _, item := range fResp["Findings"].([]any) {
			f := item.(map[string]any)
			if f["GeneratorId"] != gen {
				continue
			}
			res := f["Resources"].([]any)[0].(map[string]any)["Id"].(string)
			if resSuffix == "" || res == resSuffix || len(res) >= len(resSuffix) && res[len(res)-len(resSuffix):] == resSuffix {
				return f["Compliance"].(map[string]any)["Status"].(string)
			}
		}
		return "MISSING"
	}
	for _, tc := range []struct {
		gen, res, want string
	}{
		{"EC2.8", "i-imds1", "FAILED"},
		{"EC2.3", "vol-plain", "FAILED"},
		{"EC2.6", "vpc-noflow", "FAILED"},
		{"EC2.6", "vpc-ok", "PASSED"},
		{"EC2.10", "vpc-noflow", "FAILED"},
		{"EC2.10", "vpc-ok", "PASSED"},
		{"EKS.1", "eks-pub", "FAILED"},
		{"ECR.1", "repo-weak", "FAILED"},
		{"ECR.2", "repo-weak", "FAILED"},
		{"ELB.2", "lb-http", "FAILED"},
		{"ELB.2", "lb-tls", "PASSED"},
		{"IAM.4", "AnonRole", "FAILED"},
		{"IAM.4", "BenignStarAction", "PASSED"},
	} {
		if got := statusOf(tc.gen, tc.res); got != tc.want {
			t.Fatalf("control %s (%s): got %s, want %s", tc.gen, tc.res, got, tc.want)
		}
	}

	// Override merge: set Workflow first, then update only Note -> Workflow stays SUPPRESSED.
	var targetID, targetProd string
	for _, item := range fResp["Findings"].([]any) {
		f := item.(map[string]any)
		if f["GeneratorId"] == "EC2.8" {
			targetID = f["Id"].(string)
			targetProd = f["ProductArn"].(string)
			break
		}
	}
	_, _ = callSH(t, svc, http.MethodPatch, "/findings/batchupdate", map[string]any{
		"FindingIdentifiers": []map[string]string{{"Id": targetID, "ProductArn": targetProd}},
		"Workflow":           map[string]string{"Status": "SUPPRESSED"},
	}, caller)
	_, _ = callSH(t, svc, http.MethodPatch, "/findings/batchupdate", map[string]any{
		"FindingIdentifiers": []map[string]string{{"Id": targetID, "ProductArn": targetProd}},
		"Note":               map[string]string{"Text": "tracked", "UpdatedBy": "ops"},
	}, caller)
	_, fResp = callSH(t, svc, http.MethodPost, "/findings", map[string]any{}, caller)
	for _, item := range fResp["Findings"].([]any) {
		f := item.(map[string]any)
		if f["Id"] == targetID {
			if f["Workflow"].(map[string]any)["Status"] != "SUPPRESSED" || f["Note"].(map[string]any)["Text"] != "tracked" {
				t.Fatalf("expected override merge to preserve Workflow & Note, got %+v", f)
			}
		}
	}

	score, failed, total, _, _, enabled := svc.Summary(ctx, sid, acct, reg)
	if !enabled || total != 8 || failed != 8 || score != 0 {
		t.Fatalf("unexpected Summary(): score=%d failed=%d total=%d enabled=%t (want score=0 failed=8 total=8 enabled=true)", score, failed, total, enabled)
	}
}
