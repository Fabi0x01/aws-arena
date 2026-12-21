package billing

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func seedBillingFixture(t *testing.T, st *db.Store, sid, acct, reg string) {
	t.Helper()
	ctx := context.Background()
	now := "2026-12-10T00:00:00Z"

	// EC2 m5.xlarge running with tag env=prod
	instJSON, _ := json.Marshal(map[string]any{
		"InstanceId":   "i-bill1",
		"InstanceType": "m5.xlarge",
		"State":        "running",
		"Tags":         map[string]string{"env": "prod"},
	})
	if _, err := st.WriteDB().ExecContext(ctx,
		`INSERT INTO ec2_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, ?, ?, 'instance', 'i-bill1', ?, ?)`,
		sid, acct, reg, string(instJSON), now); err != nil {
		t.Fatalf("seed ec2 instance: %v", err)
	}

	// EBS gp3 100GB
	volJSON, _ := json.Marshal(map[string]any{
		"VolumeId":   "vol-bill1",
		"VolumeType": "gp3",
		"Size":       100,
		"State":      "in-use",
		"Tags":       map[string]string{"env": "prod"},
	})
	if _, err := st.WriteDB().ExecContext(ctx,
		`INSERT INTO ec2_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, ?, ?, 'volume', 'vol-bill1', ?, ?)`,
		sid, acct, reg, string(volJSON), now); err != nil {
		t.Fatalf("seed volume: %v", err)
	}

	// NAT Gateway
	natJSON, _ := json.Marshal(map[string]any{
		"NatGatewayId": "nat-bill1",
		"State":        "available",
		"Tags":         map[string]string{"env": "shared"},
	})
	if _, err := st.WriteDB().ExecContext(ctx,
		`INSERT INTO ec2_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, ?, ?, 'natgw', 'nat-bill1', ?, ?)`,
		sid, acct, reg, string(natJSON), now); err != nil {
		t.Fatalf("seed natgw: %v", err)
	}

	// EKS Cluster
	eksJSON, _ := json.Marshal(map[string]any{
		"Name":   "prod-eks",
		"Status": "ACTIVE",
		"Tags":   map[string]string{"env": "prod"},
	})
	if _, err := st.WriteDB().ExecContext(ctx,
		`INSERT INTO eks_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, ?, ?, 'cluster', 'prod-eks', ?, ?)`,
		sid, acct, reg, string(eksJSON), now); err != nil {
		t.Fatalf("seed eks: %v", err)
	}

	// Running ECS Task
	taskJSON, _ := json.Marshal(map[string]any{
		"TaskArn":    "arn:aws:ecs:" + reg + ":" + acct + ":task/c1/t1",
		"LastStatus": "RUNNING",
		"Cpu":        "512",
		"Memory":     "1024",
	})
	if _, err := st.WriteDB().ExecContext(ctx,
		`INSERT INTO ecs_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, ?, ?, 'task', 't1', ?, ?)`,
		sid, acct, reg, string(taskJSON), now); err != nil {
		t.Fatalf("seed ecs task: %v", err)
	}
}

func invokeJSON(t *testing.T, svc *Service, service, target string, payload map[string]any, caller *sts.CallerIdentity, region string) (int, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/x-amz-json-1.1")
	req.Header.Set("X-Amz-Target", target)
	rec := httptest.NewRecorder()
	op := target
	if idx := len(target) - 1; idx >= 0 {
		for i := idx; i >= 0; i-- {
			if target[i] == '.' {
				op = target[i+1:]
				break
			}
		}
	}
	handled := svc.HandleAWS(rec, req, &gateway.ParsedRequest{
		Service:   service,
		Operation: op,
		RawBody:   raw,
		Region:    region,
	}, caller)
	if !handled {
		t.Fatalf("service %s operation %s not handled", service, op)
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestCostExplorerGroupsByServiceRegionAccountAndTag(t *testing.T) {
	st, err := db.Open(filepath.Join(t.TempDir(), "bill.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	sid, acct := "s-bill", "111111111111"
	seedBillingFixture(t, st, sid, acct, "us-east-1")
	svc := NewService(st, NewEstimator(st))
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: acct, PrincipalARN: "arn:aws:iam::111111111111:role/ArenaAdmin", IsRoot: true}

	for _, groupBy := range []map[string]string{
		{"Type": "DIMENSION", "Key": "SERVICE"},
		{"Type": "DIMENSION", "Key": "REGION"},
		{"Type": "DIMENSION", "Key": "LINKED_ACCOUNT"},
		{"Type": "TAG", "Key": "env"},
	} {
		code, resp := invokeJSON(t, svc, "ce", "AWSInsightsIndexService.GetCostAndUsage", map[string]any{
			"TimePeriod":  map[string]string{"Start": "2026-12-01", "End": "2026-12-31"},
			"Granularity": "MONTHLY",
			"Metrics":     []string{"BlendedCost", "UnblendedCost"},
			"GroupBy":     []map[string]string{groupBy},
		}, caller, "us-east-1")
		if code != 200 {
			t.Fatalf("GetCostAndUsage(%v): %d %+v", groupBy, code, resp)
		}
		rb := resp["ResultsByTime"].([]any)
		if len(rb) == 0 {
			t.Fatalf("empty ResultsByTime for %v", groupBy)
		}
		groups := rb[0].(map[string]any)["Groups"].([]any)
		if len(groups) == 0 {
			t.Fatalf("expected non-empty Groups for %v", groupBy)
		}
		first := groups[0].(map[string]any)
		metrics := first["Metrics"].(map[string]any)
		blended, _ := strconv.ParseFloat(metrics["BlendedCost"].(map[string]any)["Amount"].(string), 64)
		if blended <= 0 {
			t.Fatalf("expected positive BlendedCost for %v, got %+v", groupBy, first)
		}
		if groupBy["Key"] == "env" {
			foundProd := false
			for _, g := range groups {
				keys := g.(map[string]any)["Keys"].([]any)
				if len(keys) > 0 && keys[0].(string) == "env$prod" {
					foundProd = true
				}
			}
			if !foundProd {
				t.Fatalf("expected TAG env$prod group, got %+v", groups)
			}
		}
	}
}

func TestCostForecastAndBudgetsCalculatedSpend(t *testing.T) {
	st, err := db.Open(filepath.Join(t.TempDir(), "bill2.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	sid, acct := "s-bill2", "111111111111"
	seedBillingFixture(t, st, sid, acct, "us-east-1")
	est := NewEstimator(st)
	svc := NewService(st, est)
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: acct, PrincipalARN: "arn:aws:iam::111111111111:role/ArenaAdmin", IsRoot: true}

	_, summary := est.EstimateSession(context.Background(), sid)
	code, fResp := invokeJSON(t, svc, "ce", "AWSInsightsIndexService.GetCostForecast", map[string]any{
		"TimePeriod":  map[string]string{"Start": "2026-12-20", "End": "2026-12-31"},
		"Metric":      "UNBLENDED_COST",
		"Granularity": "MONTHLY",
	}, caller, "us-east-1")
	if code != 200 {
		t.Fatalf("GetCostForecast: %d %+v", code, fResp)
	}
	forecastAmt, _ := strconv.ParseFloat(fResp["Total"].(map[string]any)["Amount"].(string), 64)
	if forecastAmt < summary.CurrentMonthUSD {
		t.Fatalf("expected forecast %.2f >= mtd %.2f", forecastAmt, summary.CurrentMonthUSD)
	}

	// CreateBudget $10.00 -> ActualSpend exceeds $10.00
	code, _ = invokeJSON(t, svc, "budgets", "AWSBudgetServiceGateway.CreateBudget", map[string]any{
		"AccountId": acct,
		"Budget": map[string]any{
			"BudgetName":  "MonthlyCap",
			"BudgetType":  "COST",
			"TimeUnit":    "MONTHLY",
			"BudgetLimit": map[string]string{"Amount": "10.00", "Unit": "USD"},
		},
	}, caller, "us-east-1")
	if code != 200 {
		t.Fatalf("CreateBudget: %d", code)
	}

	code, dResp := invokeJSON(t, svc, "budgets", "AWSBudgetServiceGateway.DescribeBudgets", map[string]any{
		"AccountId": acct,
	}, caller, "us-east-1")
	if code != 200 {
		t.Fatalf("DescribeBudgets: %d %+v", code, dResp)
	}
	budgets := dResp["Budgets"].([]any)
	if len(budgets) != 1 {
		t.Fatalf("expected 1 budget, got %d", len(budgets))
	}
	actual, _ := strconv.ParseFloat(budgets[0].(map[string]any)["CalculatedSpend"].(map[string]any)["ActualSpend"].(map[string]any)["Amount"].(string), 64)
	if actual <= 10.0 {
		t.Fatalf("expected ActualSpend > 10.00, got %.2f", actual)
	}

	// Update + Delete
	code, _ = invokeJSON(t, svc, "budgets", "AWSBudgetServiceGateway.UpdateBudget", map[string]any{
		"AccountId": acct,
		"NewBudget": map[string]any{
			"BudgetName":  "MonthlyCap",
			"BudgetType":  "COST",
			"TimeUnit":    "MONTHLY",
			"BudgetLimit": map[string]string{"Amount": "500.00", "Unit": "USD"},
		},
	}, caller, "us-east-1")
	if code != 200 {
		t.Fatalf("UpdateBudget: %d", code)
	}
	code, _ = invokeJSON(t, svc, "budgets", "AWSBudgetServiceGateway.DeleteBudget", map[string]any{
		"AccountId":  acct,
		"BudgetName": "MonthlyCap",
	}, caller, "us-east-1")
	if code != 200 {
		t.Fatalf("DeleteBudget: %d", code)
	}
	code, dResp = invokeJSON(t, svc, "budgets", "AWSBudgetServiceGateway.DescribeBudgets", map[string]any{"AccountId": acct}, caller, "us-east-1")
	if len(dResp["Budgets"].([]any)) != 0 {
		t.Fatalf("expected 0 budgets after delete, got %+v", dResp)
	}
}

func TestBillingGlobalServiceFromNonUsEast1Session(t *testing.T) {
	st, err := db.Open(filepath.Join(t.TempDir(), "bill3.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	sid, acct := "s-eu", "111111111111"
	seedBillingFixture(t, st, sid, acct, "eu-west-1")
	svc := NewService(st, NewEstimator(st))
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: acct, PrincipalARN: "arn:aws:iam::111111111111:role/ArenaAdmin", IsRoot: true}

	code, _ := invokeJSON(t, svc, "ce", "AWSInsightsIndexService.GetCostAndUsage", map[string]any{
		"TimePeriod":  map[string]string{"Start": "2026-12-01", "End": "2026-12-31"},
		"Granularity": "MONTHLY",
		"Metrics":     []string{"UnblendedCost"},
	}, caller, "us-east-1")
	if code != 200 {
		t.Fatalf("ce from eu-west-1 session failed: %d", code)
	}
	code, _ = invokeJSON(t, svc, "budgets", "AWSBudgetServiceGateway.DescribeBudgets", map[string]any{
		"AccountId": acct,
	}, caller, "us-east-1")
	if code != 200 {
		t.Fatalf("budgets from eu-west-1 session failed: %d", code)
	}
	code, _ = invokeJSON(t, svc, "billing", "AWSBilling.ListBillingViews", map[string]any{}, caller, "us-east-1")
	if code != 200 {
		t.Fatalf("billing:ListBillingViews failed: %d", code)
	}
	code, _ = invokeJSON(t, svc, "freetier", "AWSFreeTierService.GetFreeTierUsage", map[string]any{}, caller, "us-east-1")
	if code != 200 {
		t.Fatalf("freetier:GetFreeTierUsage failed: %d", code)
	}
}

func TestBillingSnakeCaseEstimatorAndCrossAccountBudgetIsolation(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "bill4.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	sid, acctA, acctB, reg := "s-bill4", "111111111111", "222222222222", "us-east-1"
	now := "2026-12-10T00:00:00Z"

	// Stopped EC2 instance (snake_case) -> excluded
	stoppedRaw, _ := json.Marshal(map[string]any{"instance_type": "m5.xlarge", "state": "stopped"})
	_, _ = st.WriteDB().ExecContext(ctx, `INSERT INTO ec2_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, ?, ?, 'instance', 'i-stopped', ?, ?)`, sid, acctA, reg, string(stoppedRaw), now)

	// EBS gp3 100GB (snake_case) -> billed
	volRaw, _ := json.Marshal(map[string]any{"volume_type": "gp3", "size_gb": 100, "state": "available"})
	_, _ = st.WriteDB().ExecContext(ctx, `INSERT INTO ec2_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, ?, ?, 'volume', 'vol-snake', ?, ?)`, sid, acctA, reg, string(volRaw), now)

	// Gateway VPC endpoint (snake_case) -> excluded
	vpceRaw, _ := json.Marshal(map[string]any{"type": "Gateway", "state": "available"})
	_, _ = st.WriteDB().ExecContext(ctx, `INSERT INTO ec2_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, ?, ?, 'vpce', 'vpce-gw', ?, ?)`, sid, acctA, reg, string(vpceRaw), now)

	est := NewEstimator(st)
	items, _ := est.EstimateFiltered(ctx, sid, acctA, "")
	ids := map[string]bool{}
	for _, it := range items {
		ids[it.ResourceID] = true
	}
	if ids["i-stopped"] {
		t.Fatalf("stopped snake_case instance must not be billed: %+v", items)
	}
	if !ids["vol-snake"] {
		t.Fatalf("snake_case volume vol-snake must be billed: %+v", items)
	}
	if ids["vpce-gw"] {
		t.Fatalf("Gateway snake_case vpce must not be billed: %+v", items)
	}

	svc := NewService(st, est)
	nonRootB := &sts.CallerIdentity{SessionID: sid, AccountID: acctB, PrincipalARN: "arn:aws:iam::" + acctB + ":role/DevRole", IsRoot: false}
	if code, _ := invokeJSON(t, svc, "budgets", "AWSBudgetServiceGateway.CreateBudget", map[string]any{
		"AccountId": acctA,
		"Budget":    map[string]any{"BudgetName": "Sneaky", "BudgetType": "COST", "TimeUnit": "MONTHLY", "BudgetLimit": map[string]string{"Amount": "1.00", "Unit": "USD"}},
	}, nonRootB, "us-east-1"); code != http.StatusForbidden {
		t.Fatalf("expected 403 on cross-account CreateBudget, got %d", code)
	}
	if code, _ := invokeJSON(t, svc, "budgets", "AWSBudgetServiceGateway.DescribeBudgets", map[string]any{
		"AccountId": acctA,
	}, nonRootB, "us-east-1"); code != http.StatusForbidden {
		t.Fatalf("expected 403 on cross-account DescribeBudgets, got %d", code)
	}
	if code, resp := invokeJSON(t, svc, "budgets", "AWSBudgetServiceGateway.UpdateBudget", map[string]any{
		"AccountId": acctB,
		"NewBudget": map[string]any{"BudgetName": "DoesNotExist", "BudgetType": "COST", "TimeUnit": "MONTHLY", "BudgetLimit": map[string]string{"Amount": "10.00", "Unit": "USD"}},
	}, nonRootB, "us-east-1"); code != http.StatusNotFound || resp["__type"] != "NotFoundException" {
		t.Fatalf("expected 404 NotFoundException on missing UpdateBudget, got %d %+v", code, resp)
	}
}

func TestBillingCEFiltersAnomaliesAndSubscribers(t *testing.T) {
	st, err := db.Open(filepath.Join(t.TempDir(), "bill_b10.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	sid, acct := "s-bill-b10", "111111111111"
	seedBillingFixture(t, st, sid, acct, "us-east-1")
	svc := NewService(st, NewEstimator(st))
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: acct, IsRoot: true}

	// Filter strictly by SERVICE=EC2.
	code, resp := invokeJSON(t, svc, "ce", "AWSInsightsIndexService.GetCostAndUsage", map[string]any{
		"TimePeriod":  map[string]string{"Start": "2026-12-01", "End": "2026-12-31"},
		"Granularity": "MONTHLY",
		"Metrics":     []string{"UnblendedCost"},
		"GroupBy":     []map[string]string{{"Type": "DIMENSION", "Key": "SERVICE"}},
		"Filter": map[string]any{
			"Dimensions": map[string]any{"Key": "SERVICE", "Values": []string{"EC2"}},
		},
	}, caller, "us-east-1")
	if code != 200 {
		t.Fatalf("GetCostAndUsage filtered: %d %+v", code, resp)
	}
	groups := resp["ResultsByTime"].([]any)[0].(map[string]any)["Groups"].([]any)
	if len(groups) != 1 || groups[0].(map[string]any)["Keys"].([]any)[0].(string) != "Amazon EC2" {
		t.Fatalf("expected only Amazon EC2 after filter, got %+v", groups)
	}

	// Anomaly monitor + subscription + GetAnomalies.
	code, mon := invokeJSON(t, svc, "ce", "AWSInsightsIndexService.CreateAnomalyMonitor", map[string]any{
		"AnomalyMonitor": map[string]any{"MonitorName": "svc-mon", "MonitorType": "DIMENSIONAL", "MonitorDimension": "SERVICE"},
	}, caller, "us-east-1")
	if code != 200 || mon["MonitorArn"] == nil {
		t.Fatalf("CreateAnomalyMonitor: %d %+v", code, mon)
	}
	monARN := mon["MonitorArn"].(string)
	if code, mons := invokeJSON(t, svc, "ce", "AWSInsightsIndexService.GetAnomalyMonitors", map[string]any{}, caller, "us-east-1"); code != 200 || len(mons["AnomalyMonitors"].([]any)) != 1 {
		t.Fatalf("GetAnomalyMonitors: %d %+v", code, mons)
	}
	if code, anoms := invokeJSON(t, svc, "ce", "AWSInsightsIndexService.GetAnomalies", map[string]any{"MonitorArn": monARN}, caller, "us-east-1"); code != 200 || len(anoms["Anomalies"].([]any)) == 0 {
		t.Fatalf("expected real anomalies for seeded spend > $25, got %d %+v", code, anoms)
	}
	if code, _ := invokeJSON(t, svc, "ce", "AWSInsightsIndexService.DeleteAnomalyMonitor", map[string]any{"MonitorArn": monARN}, caller, "us-east-1"); code != 200 {
		t.Fatalf("DeleteAnomalyMonitor: %d", code)
	}

	// Budget notification + DescribeSubscribersForNotification.
	_, _ = invokeJSON(t, svc, "budgets", "AWSBudgetServiceGateway.CreateBudget", map[string]any{
		"AccountId": acct,
		"Budget":    map[string]any{"BudgetName": "SubBud", "BudgetType": "COST", "TimeUnit": "MONTHLY", "BudgetLimit": map[string]string{"Amount": "100.00", "Unit": "USD"}},
	}, caller, "us-east-1")
	notif := map[string]any{"NotificationType": "ACTUAL", "ComparisonOperator": "GREATER_THAN", "Threshold": 80.0, "ThresholdType": "PERCENTAGE"}
	_, _ = invokeJSON(t, svc, "budgets", "AWSBudgetServiceGateway.CreateNotification", map[string]any{
		"AccountId":    acct,
		"BudgetName":   "SubBud",
		"Notification": notif,
		"Subscribers":  []map[string]string{{"SubscriptionType": "EMAIL", "Address": "ops@arena.local"}},
	}, caller, "us-east-1")
	code, subResp := invokeJSON(t, svc, "budgets", "AWSBudgetServiceGateway.DescribeSubscribersForNotification", map[string]any{
		"AccountId":    acct,
		"BudgetName":   "SubBud",
		"Notification": notif,
	}, caller, "us-east-1")
	if code != 200 || len(subResp["Subscribers"].([]any)) != 1 {
		t.Fatalf("DescribeSubscribersForNotification unexpected: %d %+v", code, subResp)
	}
}
