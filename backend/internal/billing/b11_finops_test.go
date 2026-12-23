package billing

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestB11UnifiedFinOps(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "finops.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	sid, acct := "s-finops", "111111111111"
	now := "2026-12-10T00:00:00Z"

	// Seed one free-tier eligible t3.micro AND one non-eligible m5.xlarge.
	t3JSON, _ := json.Marshal(map[string]any{"InstanceId": "i-ft", "InstanceType": "t3.micro", "State": "running", "Tags": map[string]string{"env": "dev"}})
	m5JSON, _ := json.Marshal(map[string]any{"InstanceId": "i-big", "InstanceType": "m5.xlarge", "State": "running", "Tags": map[string]string{"env": "prod"}})
	_, _ = st.WriteDB().ExecContext(ctx, `INSERT INTO ec2_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, ?, 'us-east-1', 'instance', 'i-ft', ?, ?)`, sid, acct, string(t3JSON), now)
	_, _ = st.WriteDB().ExecContext(ctx, `INSERT INTO ec2_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, ?, 'us-east-1', 'instance', 'i-big', ?, ?)`, sid, acct, string(m5JSON), now)

	svc := NewService(st, NewEstimator(st))
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: acct, AccessKeyID: "AKIA1234567890123456", SecretAccessKey: "secret", IsRoot: true}

	// Capture S3 PUTs for CUR delivery.
	var mu sync.Mutex
	s3Objects := map[string][]byte{}
	mockGW := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			s3Objects[r.URL.Path] = b
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})
	svc.SetGateway(mockGW, func(string) *sts.CallerIdentity { return caller })

	// Capture Budget alert dispatches.
	var alerts []string
	svc.SetAlertDispatcher(func(_ context.Context, _, _, _, subType, addr, subj, _ string) {
		alerts = append(alerts, subType+":"+addr+":"+subj)
	})

	// 1. Pricing catalog consistency with Estimator.
	code, svcResp := invokeJSON(t, svc, "pricing", "AWSPriceListService.DescribeServices", map[string]any{}, caller, "us-east-1")
	if code != 200 || len(svcResp["Services"].([]any)) < 5 {
		t.Fatalf("DescribeServices unexpected: %d %+v", code, svcResp)
	}
	code, attrResp := invokeJSON(t, svc, "pricing", "AWSPriceListService.GetAttributeValues", map[string]any{
		"ServiceCode": "AmazonEC2", "AttributeName": "instanceType",
	}, caller, "us-east-1")
	if code != 200 || len(attrResp["AttributeValues"].([]any)) < 10 {
		t.Fatalf("GetAttributeValues unexpected: %d %+v", code, attrResp)
	}
	code, prodResp := invokeJSON(t, svc, "pricing", "AWSPriceListService.GetProducts", map[string]any{
		"ServiceCode": "AmazonEC2",
		"Filters":     []map[string]string{{"Type": "TERM_MATCH", "Field": "instanceType", "Value": "t4g.micro"}},
	}, caller, "us-east-1")
	if code != 200 || len(prodResp["PriceList"].([]any)) != 1 {
		t.Fatalf("GetProducts t4g.micro unexpected: %d %+v", code, prodResp)
	}
	plStr := prodResp["PriceList"].([]any)[0].(string)
	if !strings.Contains(plStr, `"0.008400"`) {
		t.Fatalf("expected t4g.micro USD 0.008400 in PriceList, got %s", plStr)
	}
	if EC2HourlyRate("t4g.micro") != 0.0084 {
		t.Fatalf("expected shared catalog rate 0.0084, got %f", EC2HourlyRate("t4g.micro"))
	}

	// 2. CUR CRUD + real S3 CSV.gz & Manifest.json delivery.
	code, _ = invokeJSON(t, svc, "cur", "AWSOrigamiServiceGatewayService.PutReportDefinition", map[string]any{
		"ReportDefinition": map[string]any{
			"ReportName":  "org-cur",
			"TimeUnit":    "HOURLY",
			"Format":      "textORcsv",
			"Compression": "GZIP",
			"S3Bucket":    "billing-bucket",
			"S3Prefix":    "exports",
			"S3Region":    "us-east-1",
		},
	}, caller, "us-east-1")
	if code != 200 {
		t.Fatalf("PutReportDefinition failed: %d", code)
	}
	code, defs := invokeJSON(t, svc, "cur", "AWSOrigamiServiceGatewayService.DescribeReportDefinitions", map[string]any{}, caller, "us-east-1")
	if code != 200 || len(defs["ReportDefinitions"].([]any)) != 1 {
		t.Fatalf("DescribeReportDefinitions unexpected: %d %+v", code, defs)
	}
	mu.Lock()
	var csvBytes, manifestBytes []byte
	for k, v := range s3Objects {
		if strings.HasSuffix(k, ".csv.gz") {
			csvBytes = v
		}
		if strings.HasSuffix(k, "-Manifest.json") {
			manifestBytes = v
		}
	}
	mu.Unlock()
	if len(csvBytes) == 0 || len(manifestBytes) == 0 {
		t.Fatalf("expected both .csv.gz and -Manifest.json uploaded to S3, got keys: %v", s3Objects)
	}
	gr, err := gzip.NewReader(bytes.NewReader(csvBytes))
	if err != nil {
		t.Fatalf("gzip CUR invalid: %v", err)
	}
	rawCSV, _ := io.ReadAll(gr)
	_ = gr.Close()
	if !strings.Contains(string(rawCSV), "i-ft") || !strings.Contains(string(rawCSV), "i-big") {
		t.Fatalf("CUR CSV missing resources: %s", string(rawCSV))
	}
	if !strings.Contains(string(manifestBytes), `"reportName": "org-cur"`) {
		t.Fatalf("CUR manifest invalid: %s", string(manifestBytes))
	}
	code, _ = invokeJSON(t, svc, "cur", "AWSOrigamiServiceGatewayService.ModifyReportDefinition", map[string]any{
		"ReportName":       "org-cur",
		"ReportDefinition": map[string]any{"TimeUnit": "DAILY", "S3Bucket": "billing-bucket"},
	}, caller, "us-east-1")
	if code != 200 {
		t.Fatalf("ModifyReportDefinition failed: %d", code)
	}
	code, _ = invokeJSON(t, svc, "cur", "AWSOrigamiServiceGatewayService.DeleteReportDefinition", map[string]any{"ReportName": "org-cur"}, caller, "us-east-1")
	if code != 200 {
		t.Fatalf("DeleteReportDefinition failed: %d", code)
	}

	// 3. Cost Explorer DAILY granularity emits one bucket per day.
	code, ceResp := invokeJSON(t, svc, "ce", "AWSInsightsIndexService.GetCostAndUsage", map[string]any{
		"TimePeriod":  map[string]string{"Start": "2026-12-01", "End": "2026-12-05"},
		"Granularity": "DAILY",
		"Metrics":     []string{"UnblendedCost"},
	}, caller, "us-east-1")
	if code != 200 {
		t.Fatalf("CE DAILY failed: %d %+v", code, ceResp)
	}
	if got := len(ceResp["ResultsByTime"].([]any)); got != 4 {
		t.Fatalf("expected 4 DAILY buckets, got %d", got)
	}

	// 4. Budgets CostFilters + Alert dispatch + Budget Actions CRUD.
	_, _ = invokeJSON(t, svc, "budgets", "AWSBudgetServiceGateway.CreateBudget", map[string]any{
		"AccountId": acct,
		"Budget": map[string]any{
			"BudgetName":  "DevOnly",
			"BudgetType":  "COST",
			"TimeUnit":    "MONTHLY",
			"BudgetLimit": map[string]string{"Amount": "1.00", "Unit": "USD"},
			"CostFilters": map[string]any{"TagKeyValue": []string{"user:env$dev"}},
		},
		"NotificationsWithSubscribers": []map[string]any{{
			"Notification": map[string]any{"NotificationType": "ACTUAL", "ComparisonOperator": "GREATER_THAN", "Threshold": 50.0, "ThresholdType": "PERCENTAGE"},
			"Subscribers":  []map[string]string{{"SubscriptionType": "EMAIL", "Address": "finops@arena.local"}},
		}},
	}, caller, "us-east-1")
	if len(alerts) == 0 {
		t.Fatalf("expected budget alert dispatch on breached DevOnly budget")
	}
	code, actCreated := invokeJSON(t, svc, "budgets", "AWSBudgetServiceGateway.CreateBudgetAction", map[string]any{
		"AccountId":        acct,
		"BudgetName":       "DevOnly",
		"NotificationType": "ACTUAL",
		"ActionType":       "APPLY_IAM_POLICY",
		"ExecutionRoleArn": "arn:aws:iam::111111111111:role/BudgetRole",
	}, caller, "us-east-1")
	if code != 200 {
		t.Fatalf("CreateBudgetAction failed: %d %+v", code, actCreated)
	}
	actID := actCreated["ActionId"].(string)
	if code, _ = invokeJSON(t, svc, "budgets", "AWSBudgetServiceGateway.ExecuteBudgetAction", map[string]any{"AccountId": acct, "BudgetName": "DevOnly", "ActionId": actID, "ExecutionType": "EXECUTE_BUDGET_ACTION"}, caller, "us-east-1"); code != 200 {
		t.Fatalf("ExecuteBudgetAction failed: %d", code)
	}
	if code, list := invokeJSON(t, svc, "budgets", "AWSBudgetServiceGateway.DescribeBudgetActionsForBudget", map[string]any{"AccountId": acct, "BudgetName": "DevOnly"}, caller, "us-east-1"); code != 200 || len(list["Actions"].([]any)) != 1 {
		t.Fatalf("DescribeBudgetActionsForBudget unexpected: %d %+v", code, list)
	}
	if code, _ = invokeJSON(t, svc, "budgets", "AWSBudgetServiceGateway.DeleteBudgetAction", map[string]any{"AccountId": acct, "BudgetName": "DevOnly", "ActionId": actID}, caller, "us-east-1"); code != 200 {
		t.Fatalf("DeleteBudgetAction failed: %d", code)
	}

	// 5. Free Tier excludes m5.xlarge and counts only t3.micro.
	code, ftResp := invokeJSON(t, svc, "freetier", "AWSFreeTierService.GetFreeTierUsage", map[string]any{}, caller, "us-east-1")
	if code != 200 {
		t.Fatalf("GetFreeTierUsage failed: %d", code)
	}
	ftEC2 := ftResp["freeTierUsages"].([]any)[0].(map[string]any)["actualUsageAmount"].(float64)
	hrs, _, _ := MonthClock(time.Now().UTC())
	if ftEC2 != hrs {
		t.Fatalf("expected only 1 eligible instance (%v hrs), got %v hrs (m5.xlarge leaked?)", hrs, ftEC2)
	}
}
