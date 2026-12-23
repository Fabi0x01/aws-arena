package billing

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type Service struct {
	store           *Store
	est             *Estimator
	mgmtAccountFn   func(ctx context.Context, sid string) string
	mu              sync.Mutex
	gw              http.Handler
	seedCaller      func(sid string) *sts.CallerIdentity
	alertDispatcher func(ctx context.Context, sid, acct, reg, subType, addr, subject, body string)
	monitors        map[string]*AnomalyMonitor
	anomalySubs     map[string]*AnomalySubscription
}

func (s *Service) SetManagementAccountFunc(fn func(ctx context.Context, sid string) string) {
	s.mgmtAccountFn = fn
}

func (s *Service) estimateForCaller(ctx context.Context, caller *sts.CallerIdentity) ([]LineItem, CostSummary) {
	if s.mgmtAccountFn != nil {
		if mgmt := s.mgmtAccountFn(ctx, caller.SessionID); mgmt != "" && caller.AccountID != "" && caller.AccountID != mgmt {
			return s.est.EstimateFiltered(ctx, caller.SessionID, caller.AccountID, "")
		}
	}
	return s.est.EstimateSession(ctx, caller.SessionID)
}

func NewService(d *db.Store, est *Estimator) *Service {
	if est == nil {
		est = NewEstimator(d)
	}
	return &Service{
		store:       NewStore(d),
		est:         est,
		monitors:    make(map[string]*AnomalyMonitor),
		anomalySubs: make(map[string]*AnomalySubscription),
	}
}

func (s *Service) Store() *Store         { return s.store }
func (s *Service) Estimator() *Estimator { return s.est }

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, errType, msg string) {
	writeJSON(w, code, map[string]string{"__type": errType, "message": msg})
}

func (s *Service) HandleAWS(w http.ResponseWriter, _ *http.Request, pr *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || pr == nil {
		return false
	}
	switch pr.Service {
	case "ce":
		return s.handleCE(w, pr, caller)
	case "budgets":
		return s.handleBudgets(w, pr, caller)
	case "billing":
		return s.handleBilling(w, pr, caller)
	case "freetier":
		return s.handleFreeTier(w, pr, caller)
	case "pricing":
		return s.handlePricing(w, pr, caller)
	case "cur":
		return s.handleCUR(w, pr, caller)
	default:
		return false
	}
}

func (s *Service) handleCE(w http.ResponseWriter, pr *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	ctx := context.Background()
	switch pr.Operation {
	case "GetCostAndUsage":
		var req struct {
			TimePeriod struct {
				Start string `json:"Start"`
				End   string `json:"End"`
			} `json:"TimePeriod"`
			Granularity string   `json:"Granularity"`
			Metrics     []string `json:"Metrics"`
			GroupBy     []struct {
				Type string `json:"Type"`
				Key  string `json:"Key"`
			} `json:"GroupBy"`
			Filter *CostFilter `json:"Filter"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		if req.TimePeriod.Start == "" {
			now := time.Now().UTC()
			req.TimePeriod.Start = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).Format("2006-01-02")
			req.TimePeriod.End = now.AddDate(0, 0, 1).Format("2006-01-02")
		}
		if len(req.Metrics) == 0 {
			req.Metrics = []string{"UnblendedCost"}
		}

		items, summary := s.estimateForCaller(ctx, caller)
		if req.Filter != nil {
			filtered := make([]LineItem, 0, len(items))
			totalUSD := 0.0
			for _, it := range items {
				if matchCostFilter(it, req.Filter) {
					filtered = append(filtered, it)
					totalUSD += it.CurrentUSD
				}
			}
			items = filtered
			summary.CurrentMonthUSD = RoundUSD(totalUSD)
		}
		buildBucket := func(startStr, endStr string, scale float64) map[string]any {
			res := map[string]any{
				"TimePeriod": map[string]string{"Start": startStr, "End": endStr},
				"Estimated":  true,
			}
			if len(req.GroupBy) == 0 {
				total := map[string]any{}
				for _, m := range req.Metrics {
					amt := summary.CurrentMonthUSD * scale
					unit := "USD"
					if m == "UsageQuantity" {
						amt = 0
						for _, it := range items {
							amt += it.UsageQty * scale
						}
						unit = "Hrs"
					}
					total[m] = map[string]string{"Amount": fmt.Sprintf("%.2f", amt), "Unit": unit}
				}
				res["Total"] = total
				res["Groups"] = []any{}
				return res
			}
			grouped := map[string]float64{}
			usageGrouped := map[string]float64{}
			for _, it := range items {
				keys := make([]string, 0, len(req.GroupBy))
				for _, gb := range req.GroupBy {
					if strings.EqualFold(gb.Type, "TAG") {
						val := it.Tags[gb.Key]
						keys = append(keys, fmt.Sprintf("%s$%s", gb.Key, val))
					} else {
						switch strings.ToUpper(gb.Key) {
						case "SERVICE":
							keys = append(keys, "Amazon "+it.Service)
						case "REGION":
							keys = append(keys, it.Region)
						case "LINKED_ACCOUNT":
							keys = append(keys, it.AccountID)
						case "USAGE_TYPE":
							keys = append(keys, fmt.Sprintf("%s-%s", it.Region, it.UsageUnit))
						default:
							keys = append(keys, it.Service)
						}
					}
				}
				gk := strings.Join(keys, "\x00")
				grouped[gk] += it.CurrentUSD * scale
				usageGrouped[gk] += it.UsageQty * scale
			}
			groupKeys := make([]string, 0, len(grouped))
			for k := range grouped {
				groupKeys = append(groupKeys, k)
			}
			sort.Slice(groupKeys, func(i, j int) bool {
				if grouped[groupKeys[i]] != grouped[groupKeys[j]] {
					return grouped[groupKeys[i]] > grouped[groupKeys[j]]
				}
				return groupKeys[i] < groupKeys[j]
			})
			groups := make([]map[string]any, 0, len(groupKeys))
			for _, gk := range groupKeys {
				metrics := map[string]any{}
				for _, m := range req.Metrics {
					if m == "UsageQuantity" {
						metrics[m] = map[string]string{"Amount": fmt.Sprintf("%.2f", usageGrouped[gk]), "Unit": "Hrs"}
					} else {
						metrics[m] = map[string]string{"Amount": fmt.Sprintf("%.2f", RoundUSD(grouped[gk])), "Unit": "USD"}
					}
				}
				groups = append(groups, map[string]any{
					"Keys":    strings.Split(gk, "\x00"),
					"Metrics": metrics,
				})
			}
			res["Total"] = map[string]any{}
			res["Groups"] = groups
			return res
		}

		resultsByTime := make([]any, 0)
		startT, errS := time.Parse("2006-01-02", req.TimePeriod.Start)
		endT, errE := time.Parse("2006-01-02", req.TimePeriod.End)
		if errS == nil && errE == nil && endT.After(startT) {
			if strings.EqualFold(req.Granularity, "DAILY") {
				days := int(endT.Sub(startT).Hours() / 24)
				if days > 1 {
					if days > 31 {
						days = 31
					}
					scale := 1.0 / float64(days)
					for i := 0; i < days; i++ {
						d0 := startT.AddDate(0, 0, i)
						d1 := d0.AddDate(0, 0, 1)
						resultsByTime = append(resultsByTime, buildBucket(d0.Format("2006-01-02"), d1.Format("2006-01-02"), scale))
					}
				}
			} else if strings.EqualFold(req.Granularity, "MONTHLY") {
				mStart := time.Date(startT.Year(), startT.Month(), 1, 0, 0, 0, 0, time.UTC)
				months := make([][2]string, 0)
				for cur := mStart; cur.Before(endT) && len(months) < 12; cur = cur.AddDate(0, 1, 0) {
					next := cur.AddDate(0, 1, 0)
					s0 := cur
					if s0.Before(startT) {
						s0 = startT
					}
					e0 := next
					if e0.After(endT) {
						e0 = endT
					}
					months = append(months, [2]string{s0.Format("2006-01-02"), e0.Format("2006-01-02")})
				}
				if len(months) > 1 {
					scale := 1.0 / float64(len(months))
					for _, mp := range months {
						resultsByTime = append(resultsByTime, buildBucket(mp[0], mp[1], scale))
					}
				}
			}
		}
		if len(resultsByTime) == 0 {
			resultsByTime = append(resultsByTime, buildBucket(req.TimePeriod.Start, req.TimePeriod.End, 1.0))
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"GroupDefinitions": req.GroupBy,
			"ResultsByTime":    resultsByTime,
		})
		return true

	case "GetCostForecast":
		var req struct {
			TimePeriod struct {
				Start string `json:"Start"`
				End   string `json:"End"`
			} `json:"TimePeriod"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		_, summary := s.estimateForCaller(ctx, caller)
		if req.TimePeriod.Start == "" {
			now := time.Now().UTC()
			req.TimePeriod.Start = now.Format("2006-01-02")
			req.TimePeriod.End = time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, time.UTC).Format("2006-01-02")
		}
		mean := fmt.Sprintf("%.2f", summary.ForecastedUSD)
		writeJSON(w, http.StatusOK, map[string]any{
			"Total": map[string]string{"Amount": mean, "Unit": "USD"},
			"ForecastResultsByTime": []map[string]any{{
				"TimePeriod": map[string]string{"Start": req.TimePeriod.Start, "End": req.TimePeriod.End},
				"MeanValue":  mean,
			}},
		})
		return true

	case "GetDimensionValues":
		var req struct {
			Dimension string `json:"Dimension"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		items, _ := s.estimateForCaller(ctx, caller)
		seen := map[string]bool{}
		vals := []map[string]any{}
		for _, it := range items {
			var v string
			switch strings.ToUpper(req.Dimension) {
			case "REGION":
				v = it.Region
			case "LINKED_ACCOUNT":
				v = it.AccountID
			default:
				v = "Amazon " + it.Service
			}
			if v != "" && !seen[v] {
				seen[v] = true
				vals = append(vals, map[string]any{"Value": v, "Attributes": map[string]string{}})
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"DimensionValues": vals,
			"ReturnSize":      len(vals),
			"TotalSize":       len(vals),
		})
		return true

	case "GetTags":
		items, _ := s.estimateForCaller(ctx, caller)
		seen := map[string]bool{}
		keys := []string{}
		for _, it := range items {
			for k := range it.Tags {
				if !seen[k] {
					seen[k] = true
					keys = append(keys, k)
				}
			}
		}
		sort.Strings(keys)
		writeJSON(w, http.StatusOK, map[string]any{
			"Tags":       keys,
			"ReturnSize": len(keys),
			"TotalSize":  len(keys),
		})
		return true

	case "CreateAnomalyMonitor":
		var req struct {
			AnomalyMonitor struct {
				MonitorName      string `json:"MonitorName"`
				MonitorType      string `json:"MonitorType"`
				MonitorDimension string `json:"MonitorDimension"`
			} `json:"AnomalyMonitor"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		if strings.TrimSpace(req.AnomalyMonitor.MonitorName) == "" {
			writeErr(w, http.StatusBadRequest, "ValidationException", "MonitorName is required")
			return true
		}
		mt := req.AnomalyMonitor.MonitorType
		if mt == "" {
			mt = "DIMENSIONAL"
		}
		md := req.AnomalyMonitor.MonitorDimension
		if md == "" {
			md = "SERVICE"
		}
		arn := fmt.Sprintf("arn:aws:ce::%s:anomalymonitor/%s", caller.AccountID, strings.TrimSpace(req.AnomalyMonitor.MonitorName))
		mon := &AnomalyMonitor{
			MonitorArn:       arn,
			MonitorName:      strings.TrimSpace(req.AnomalyMonitor.MonitorName),
			MonitorType:      mt,
			MonitorDimension: md,
			CreationDate:     time.Now().UTC().Format(time.RFC3339),
		}
		s.mu.Lock()
		if s.monitors == nil {
			s.monitors = make(map[string]*AnomalyMonitor)
		}
		s.monitors[caller.SessionID+"|"+caller.AccountID+"|"+arn] = mon
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"MonitorArn": arn})
		return true

	case "GetAnomalyMonitors":
		pfx := caller.SessionID + "|" + caller.AccountID + "|"
		s.mu.Lock()
		out := make([]AnomalyMonitor, 0)
		for k, m := range s.monitors {
			if strings.HasPrefix(k, pfx) {
				out = append(out, *m)
			}
		}
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"AnomalyMonitors": out})
		return true

	case "DeleteAnomalyMonitor":
		var req struct {
			MonitorArn string `json:"MonitorArn"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		s.mu.Lock()
		delete(s.monitors, caller.SessionID+"|"+caller.AccountID+"|"+req.MonitorArn)
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "CreateAnomalySubscription":
		var req struct {
			AnomalySubscription AnomalySubscription `json:"AnomalySubscription"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		sub := req.AnomalySubscription
		if strings.TrimSpace(sub.SubscriptionName) == "" {
			writeErr(w, http.StatusBadRequest, "ValidationException", "SubscriptionName is required")
			return true
		}
		if sub.Frequency == "" {
			sub.Frequency = "DAILY"
		}
		sub.SubscriptionArn = fmt.Sprintf("arn:aws:ce::%s:anomalysubscription/%s", caller.AccountID, strings.TrimSpace(sub.SubscriptionName))
		s.mu.Lock()
		if s.anomalySubs == nil {
			s.anomalySubs = make(map[string]*AnomalySubscription)
		}
		s.anomalySubs[caller.SessionID+"|"+caller.AccountID+"|"+sub.SubscriptionArn] = &sub
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"SubscriptionArn": sub.SubscriptionArn})
		return true

	case "GetAnomalySubscriptions":
		pfx := caller.SessionID + "|" + caller.AccountID + "|"
		s.mu.Lock()
		out := make([]AnomalySubscription, 0)
		for k, sub := range s.anomalySubs {
			if strings.HasPrefix(k, pfx) {
				out = append(out, *sub)
			}
		}
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"AnomalySubscriptions": out})
		return true

	case "DeleteAnomalySubscription":
		var req struct {
			SubscriptionArn string `json:"SubscriptionArn"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		s.mu.Lock()
		delete(s.anomalySubs, caller.SessionID+"|"+caller.AccountID+"|"+req.SubscriptionArn)
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "GetAnomalies":
		var req struct {
			MonitorArn string `json:"MonitorArn"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		items, _ := s.estimateForCaller(ctx, caller)
		bySvc := map[string]float64{}
		for _, it := range items {
			bySvc[it.Service] += it.CurrentUSD
		}
		out := make([]map[string]any, 0)
		for svc, spend := range bySvc {
			if spend > 25.0 {
				impact := RoundUSD(spend - 25.0)
				out = append(out, map[string]any{
					"AnomalyId":  "anom-" + strings.ToLower(svc),
					"MonitorArn": req.MonitorArn,
					"Impact": map[string]any{
						"TotalImpact":      impact,
						"MaxImpact":        impact,
						"TotalActualSpend": RoundUSD(spend),
					},
					"RootCauses": []map[string]any{{
						"Service": "Amazon " + svc,
					}},
				})
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"Anomalies": out})
		return true

	default:
		writeErr(w, http.StatusBadRequest, "UnsupportedOperation", "unsupported Cost Explorer operation: "+pr.Operation)
		return true
	}
}

func matchCostFilter(it LineItem, f *CostFilter) bool {
	if f == nil {
		return true
	}
	if len(f.And) > 0 {
		for _, sub := range f.And {
			if !matchCostFilter(it, sub) {
				return false
			}
		}
		return true
	}
	if len(f.Or) > 0 {
		for _, sub := range f.Or {
			if matchCostFilter(it, sub) {
				return true
			}
		}
		return false
	}
	if f.Not != nil {
		return !matchCostFilter(it, f.Not)
	}
	if f.Dimensions != nil {
		switch strings.ToUpper(f.Dimensions.Key) {
		case "SERVICE":
			for _, v := range f.Dimensions.Values {
				if strings.EqualFold(v, it.Service) || strings.EqualFold(v, "Amazon "+it.Service) {
					return true
				}
			}
			return false
		case "REGION":
			return slices.Contains(f.Dimensions.Values, it.Region)
		case "LINKED_ACCOUNT":
			return slices.Contains(f.Dimensions.Values, it.AccountID)
		}
	}
	if f.Tags != nil {
		val, ok := it.Tags[f.Tags.Key]
		return ok && (len(f.Tags.Values) == 0 || slices.Contains(f.Tags.Values, val))
	}
	return true
}

func matchBudgetCostFilters(it LineItem, filters map[string][]any) bool {
	if len(filters) == 0 {
		return true
	}
	for k, vals := range filters {
		if len(vals) == 0 {
			continue
		}
		want := make([]string, 0, len(vals))
		for _, v := range vals {
			if s, ok := v.(string); ok && s != "" {
				want = append(want, s)
			}
		}
		if len(want) == 0 {
			continue
		}
		switch strings.ToLower(k) {
		case "service":
			ok := false
			for _, w := range want {
				if strings.EqualFold(w, it.Service) || strings.EqualFold(w, "Amazon "+it.Service) {
					ok = true
					break
				}
			}
			if !ok {
				return false
			}
		case "region":
			if !slices.Contains(want, it.Region) {
				return false
			}
		case "linkedaccount":
			if !slices.Contains(want, it.AccountID) {
				return false
			}
		case "tagkeyvalue":
			ok := false
			for _, w := range want {
				parts := strings.SplitN(w, "$", 2)
				key := strings.TrimPrefix(parts[0], "user:")
				if len(parts) == 2 {
					if val, exists := it.Tags[key]; exists && val == parts[1] {
						ok = true
						break
					}
				} else if _, exists := it.Tags[key]; exists {
					ok = true
					break
				}
			}
			if !ok {
				return false
			}
		}
	}
	return true
}

func (s *Service) decorateBudgetSpend(ctx context.Context, sid, acct string, isRoot bool, b Budget) Budget {
	var items []LineItem
	if isRoot {
		items, _ = s.est.EstimateSession(ctx, sid)
	} else {
		items, _ = s.est.EstimateFiltered(ctx, sid, acct, "")
	}
	if len(b.CostFilters) > 0 {
		filtered := make([]LineItem, 0, len(items))
		for _, it := range items {
			if matchBudgetCostFilters(it, b.CostFilters) {
				filtered = append(filtered, it)
			}
		}
		items = filtered
	}
	summary := summarizeItems(items)
	b.CalculatedSpend = &CalculatedSpend{
		ActualSpend:     BudgetAmount{Amount: fmt.Sprintf("%.2f", summary.CurrentMonthUSD), Unit: "USD"},
		ForecastedSpend: BudgetAmount{Amount: fmt.Sprintf("%.2f", summary.ForecastedUSD), Unit: "USD"},
	}
	return b
}

// EvaluateBudgetAlerts checks budget notifications against CalculatedSpend and dispatches
// alerts to subscribers via the configured alertDispatcher when thresholds are breached.
func (s *Service) EvaluateBudgetAlerts(ctx context.Context, sid, acct, reg string, b Budget, notifs []NotificationEntry) {
	if len(notifs) == 0 || b.CalculatedSpend == nil {
		return
	}
	s.mu.Lock()
	disp := s.alertDispatcher
	s.mu.Unlock()
	if disp == nil {
		return
	}
	limitUSD := 0.0
	if b.BudgetLimit != nil {
		limitUSD, _ = strconv.ParseFloat(strings.TrimSpace(b.BudgetLimit.Amount), 64)
	}
	actualUSD, _ := strconv.ParseFloat(b.CalculatedSpend.ActualSpend.Amount, 64)
	forecastUSD, _ := strconv.ParseFloat(b.CalculatedSpend.ForecastedSpend.Amount, 64)

	for _, entry := range notifs {
		n := entry.Notification
		spend := actualUSD
		if strings.EqualFold(n.NotificationType, "FORECASTED") {
			spend = forecastUSD
		}
		metric := spend
		if strings.EqualFold(n.ThresholdType, "PERCENTAGE") {
			if limitUSD <= 0 {
				continue
			}
			metric = (spend / limitUSD) * 100.0
		}
		breached := false
		switch strings.ToUpper(n.ComparisonOperator) {
		case "GREATER_THAN":
			breached = metric > n.Threshold
		case "LESS_THAN":
			breached = metric < n.Threshold
		case "EQUAL_TO":
			breached = metric == n.Threshold
		default:
			breached = metric >= n.Threshold
		}
		if !breached {
			continue
		}
		subj := fmt.Sprintf("AWS Budgets Alert: %s (%s)", b.BudgetName, n.NotificationType)
		body := fmt.Sprintf("Budget %s %s spend is $%.2f (limit $%.2f, threshold %.2f %s %s).",
			b.BudgetName, n.NotificationType, spend, limitUSD, n.Threshold, n.ThresholdType, n.ComparisonOperator)
		for _, sub := range entry.Subscribers {
			disp(ctx, sid, acct, reg, sub.SubscriptionType, sub.Address, subj, body)
		}
	}
}

func resolveBudgetAccount(w http.ResponseWriter, reqAcct string, caller *sts.CallerIdentity) (string, bool) {
	acct := strings.TrimSpace(reqAcct)
	if acct == "" {
		return caller.AccountID, true
	}
	if acct != caller.AccountID && !caller.IsRoot {
		writeErr(w, http.StatusForbidden, "AccessDeniedException", "Cannot access budgets for another account: "+acct)
		return "", false
	}
	return acct, true
}

func (s *Service) handleBudgets(w http.ResponseWriter, pr *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	ctx := context.Background()
	switch pr.Operation {
	case "CreateBudget":
		var req struct {
			AccountId                    string              `json:"AccountId"`
			Budget                       Budget              `json:"Budget"`
			NotificationsWithSubscribers []NotificationEntry `json:"NotificationsWithSubscribers"`
		}
		if err := json.Unmarshal(pr.RawBody, &req); err != nil || req.Budget.BudgetName == "" {
			writeErr(w, http.StatusBadRequest, "InvalidParameterException", "Budget.BudgetName is required")
			return true
		}
		acct, ok := resolveBudgetAccount(w, req.AccountId, caller)
		if !ok {
			return true
		}
		req.Budget.LastUpdatedTime = float64(time.Now().UTC().Unix())
		if req.Budget.BudgetType == "" {
			req.Budget.BudgetType = "COST"
		}
		if req.Budget.TimeUnit == "" {
			req.Budget.TimeUnit = "MONTHLY"
		}
		if err := s.store.PutBudget(ctx, caller.SessionID, acct, req.Budget, req.NotificationsWithSubscribers); err != nil {
			writeErr(w, http.StatusInternalServerError, "InternalErrorException", err.Error())
			return true
		}
		if len(req.NotificationsWithSubscribers) > 0 {
			decorated := s.decorateBudgetSpend(ctx, caller.SessionID, acct, caller.IsRoot, req.Budget)
			s.EvaluateBudgetAlerts(ctx, caller.SessionID, acct, pr.Region, decorated, req.NotificationsWithSubscribers)
		}
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "DescribeBudget":
		var req struct {
			AccountId  string `json:"AccountId"`
			BudgetName string `json:"BudgetName"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		acct, ok := resolveBudgetAccount(w, req.AccountId, caller)
		if !ok {
			return true
		}
		b, notifs, err := s.store.GetBudget(ctx, caller.SessionID, acct, req.BudgetName)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "InternalErrorException", err.Error())
			return true
		}
		if b == nil {
			writeErr(w, http.StatusNotFound, "NotFoundException", "Budget not found: "+req.BudgetName)
			return true
		}
		decorated := s.decorateBudgetSpend(ctx, caller.SessionID, acct, caller.IsRoot, *b)
		s.EvaluateBudgetAlerts(ctx, caller.SessionID, acct, pr.Region, decorated, notifs)
		writeJSON(w, http.StatusOK, map[string]any{"Budget": decorated})
		return true

	case "DescribeBudgets":
		var req struct {
			AccountId string `json:"AccountId"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		acct, ok := resolveBudgetAccount(w, req.AccountId, caller)
		if !ok {
			return true
		}
		list, err := s.store.ListBudgets(ctx, caller.SessionID, acct)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "InternalErrorException", err.Error())
			return true
		}
		out := make([]Budget, 0, len(list))
		for _, b := range list {
			out = append(out, s.decorateBudgetSpend(ctx, caller.SessionID, acct, caller.IsRoot, b))
		}
		writeJSON(w, http.StatusOK, map[string]any{"Budgets": out})
		return true

	case "UpdateBudget":
		var req struct {
			AccountId string `json:"AccountId"`
			NewBudget Budget `json:"NewBudget"`
		}
		if err := json.Unmarshal(pr.RawBody, &req); err != nil || req.NewBudget.BudgetName == "" {
			writeErr(w, http.StatusBadRequest, "InvalidParameterException", "NewBudget.BudgetName is required")
			return true
		}
		acct, ok := resolveBudgetAccount(w, req.AccountId, caller)
		if !ok {
			return true
		}
		existing, existingNotifs, _ := s.store.GetBudget(ctx, caller.SessionID, acct, req.NewBudget.BudgetName)
		if existing == nil {
			writeErr(w, http.StatusNotFound, "NotFoundException", "Budget not found: "+req.NewBudget.BudgetName)
			return true
		}
		req.NewBudget.LastUpdatedTime = float64(time.Now().UTC().Unix())
		if err := s.store.PutBudget(ctx, caller.SessionID, acct, req.NewBudget, existingNotifs); err != nil {
			writeErr(w, http.StatusInternalServerError, "InternalErrorException", err.Error())
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "DeleteBudget":
		var req struct {
			AccountId  string `json:"AccountId"`
			BudgetName string `json:"BudgetName"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		acct, ok := resolveBudgetAccount(w, req.AccountId, caller)
		if !ok {
			return true
		}
		_ = s.store.DeleteBudget(ctx, caller.SessionID, acct, req.BudgetName)
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "CreateNotification":
		var req struct {
			AccountId    string       `json:"AccountId"`
			BudgetName   string       `json:"BudgetName"`
			Notification Notification `json:"Notification"`
			Subscribers  []Subscriber `json:"Subscribers"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		acct, ok := resolveBudgetAccount(w, req.AccountId, caller)
		if !ok {
			return true
		}
		b, notifs, _ := s.store.GetBudget(ctx, caller.SessionID, acct, req.BudgetName)
		if b == nil {
			writeErr(w, http.StatusNotFound, "NotFoundException", "Budget not found: "+req.BudgetName)
			return true
		}
		notifs = append(notifs, NotificationEntry{Notification: req.Notification, Subscribers: req.Subscribers})
		_ = s.store.PutBudget(ctx, caller.SessionID, acct, *b, notifs)
		decorated := s.decorateBudgetSpend(ctx, caller.SessionID, acct, caller.IsRoot, *b)
		s.EvaluateBudgetAlerts(ctx, caller.SessionID, acct, pr.Region, decorated, []NotificationEntry{{Notification: req.Notification, Subscribers: req.Subscribers}})
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "DescribeNotificationsForBudget":
		var req struct {
			AccountId  string `json:"AccountId"`
			BudgetName string `json:"BudgetName"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		acct, ok := resolveBudgetAccount(w, req.AccountId, caller)
		if !ok {
			return true
		}
		_, notifs, _ := s.store.GetBudget(ctx, caller.SessionID, acct, req.BudgetName)
		out := make([]Notification, 0, len(notifs))
		for _, n := range notifs {
			out = append(out, n.Notification)
		}
		writeJSON(w, http.StatusOK, map[string]any{"Notifications": out})
		return true

	case "DeleteNotification":
		var req struct {
			AccountId    string       `json:"AccountId"`
			BudgetName   string       `json:"BudgetName"`
			Notification Notification `json:"Notification"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		acct, ok := resolveBudgetAccount(w, req.AccountId, caller)
		if !ok {
			return true
		}
		b, notifs, _ := s.store.GetBudget(ctx, caller.SessionID, acct, req.BudgetName)
		if b == nil {
			writeErr(w, http.StatusNotFound, "NotFoundException", "Budget not found: "+req.BudgetName)
			return true
		}
		kept := make([]NotificationEntry, 0, len(notifs))
		for _, n := range notifs {
			if n.Notification.NotificationType == req.Notification.NotificationType &&
				n.Notification.Threshold == req.Notification.Threshold {
				continue
			}
			kept = append(kept, n)
		}
		_ = s.store.PutBudget(ctx, caller.SessionID, acct, *b, kept)
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "DescribeSubscribersForNotification":
		var req struct {
			AccountId    string       `json:"AccountId"`
			BudgetName   string       `json:"BudgetName"`
			Notification Notification `json:"Notification"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		acct, ok := resolveBudgetAccount(w, req.AccountId, caller)
		if !ok {
			return true
		}
		b, notifs, _ := s.store.GetBudget(ctx, caller.SessionID, acct, req.BudgetName)
		if b == nil {
			writeErr(w, http.StatusNotFound, "NotFoundException", "Budget not found: "+req.BudgetName)
			return true
		}
		subs := make([]Subscriber, 0)
		for _, n := range notifs {
			if n.Notification.NotificationType == req.Notification.NotificationType &&
				n.Notification.Threshold == req.Notification.Threshold {
				subs = append(subs, n.Subscribers...)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"Subscribers": subs})
		return true

	case "CreateBudgetAction":
		var req struct {
			AccountId        string         `json:"AccountId"`
			BudgetName       string         `json:"BudgetName"`
			NotificationType string         `json:"NotificationType"`
			ActionType       string         `json:"ActionType"`
			ActionThreshold  map[string]any `json:"ActionThreshold"`
			Definition       map[string]any `json:"Definition"`
			ExecutionRoleArn string         `json:"ExecutionRoleArn"`
			ApprovalModel    string         `json:"ApprovalModel"`
			Subscribers      []Subscriber   `json:"Subscribers"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		acct, ok := resolveBudgetAccount(w, req.AccountId, caller)
		if !ok {
			return true
		}
		if req.BudgetName == "" {
			writeErr(w, http.StatusBadRequest, "InvalidParameterException", "BudgetName is required")
			return true
		}
		actionID := fmt.Sprintf("act-%d", time.Now().UnixNano())
		act := BudgetAction{
			ActionId:         actionID,
			BudgetName:       req.BudgetName,
			NotificationType: req.NotificationType,
			ActionType:       req.ActionType,
			ActionThreshold:  req.ActionThreshold,
			Definition:       req.Definition,
			ExecutionRoleArn: req.ExecutionRoleArn,
			ApprovalModel:    req.ApprovalModel,
			Subscribers:      req.Subscribers,
			Status:           "STANDBY",
		}
		if err := s.putExtra(ctx, caller.SessionID, acct, "us-east-1", kindBudgetAction, actionID, act); err != nil {
			writeErr(w, http.StatusInternalServerError, "InternalErrorException", err.Error())
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"AccountId":  acct,
			"BudgetName": req.BudgetName,
			"ActionId":   actionID,
		})
		return true

	case "DescribeBudgetActionsForBudget":
		var req struct {
			AccountId  string `json:"AccountId"`
			BudgetName string `json:"BudgetName"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		acct, ok := resolveBudgetAccount(w, req.AccountId, caller)
		if !ok {
			return true
		}
		all := listExtras[BudgetAction](ctx, s, caller.SessionID, acct, "us-east-1", kindBudgetAction)
		out := make([]BudgetAction, 0)
		for _, act := range all {
			if req.BudgetName == "" || act.BudgetName == req.BudgetName {
				out = append(out, act)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"Actions": out})
		return true

	case "DescribeBudgetAction":
		var req struct {
			AccountId  string `json:"AccountId"`
			BudgetName string `json:"BudgetName"`
			ActionId   string `json:"ActionId"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		acct, ok := resolveBudgetAccount(w, req.AccountId, caller)
		if !ok {
			return true
		}
		var act BudgetAction
		if found, _ := s.getExtra(ctx, caller.SessionID, acct, "us-east-1", kindBudgetAction, req.ActionId, &act); !found {
			writeErr(w, http.StatusNotFound, "NotFoundException", "Budget action not found: "+req.ActionId)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"AccountId":  acct,
			"BudgetName": act.BudgetName,
			"Action":     act,
		})
		return true

	case "DeleteBudgetAction":
		var req struct {
			AccountId  string `json:"AccountId"`
			BudgetName string `json:"BudgetName"`
			ActionId   string `json:"ActionId"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		acct, ok := resolveBudgetAccount(w, req.AccountId, caller)
		if !ok {
			return true
		}
		var act BudgetAction
		if found, _ := s.getExtra(ctx, caller.SessionID, acct, "us-east-1", kindBudgetAction, req.ActionId, &act); !found {
			writeErr(w, http.StatusNotFound, "NotFoundException", "Budget action not found: "+req.ActionId)
			return true
		}
		_ = s.deleteExtra(ctx, caller.SessionID, acct, "us-east-1", kindBudgetAction, req.ActionId)
		writeJSON(w, http.StatusOK, map[string]any{
			"AccountId":  acct,
			"BudgetName": act.BudgetName,
			"Action":     act,
		})
		return true

	case "ExecuteBudgetAction":
		var req struct {
			AccountId     string `json:"AccountId"`
			BudgetName    string `json:"BudgetName"`
			ActionId      string `json:"ActionId"`
			ExecutionType string `json:"ExecutionType"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		acct, ok := resolveBudgetAccount(w, req.AccountId, caller)
		if !ok {
			return true
		}
		var act BudgetAction
		if found, _ := s.getExtra(ctx, caller.SessionID, acct, "us-east-1", kindBudgetAction, req.ActionId, &act); !found {
			writeErr(w, http.StatusNotFound, "NotFoundException", "Budget action not found: "+req.ActionId)
			return true
		}
		if strings.EqualFold(req.ExecutionType, "RESET_BUDGET_ACTION") {
			act.Status = "STANDBY"
			act.LastExecutionResult = "RESET"
		} else {
			act.Status = "EXECUTION_SUCCESS"
			act.LastExecutionResult = "SUCCEEDED"
		}
		_ = s.putExtra(ctx, caller.SessionID, acct, "us-east-1", kindBudgetAction, req.ActionId, act)
		writeJSON(w, http.StatusOK, map[string]any{
			"AccountId":     acct,
			"BudgetName":    act.BudgetName,
			"ActionId":      act.ActionId,
			"ExecutionType": req.ExecutionType,
		})
		return true

	default:
		writeErr(w, http.StatusBadRequest, "UnsupportedOperation", "unsupported Budgets operation: "+pr.Operation)
		return true
	}
}

func (s *Service) handleBilling(w http.ResponseWriter, pr *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if pr.Operation == "ListBillingViews" {
		writeJSON(w, http.StatusOK, map[string]any{
			"billingViews": []map[string]any{{
				"arn":             fmt.Sprintf("arn:aws:billing::%s:billingview/primary", caller.AccountID),
				"name":            "Primary view",
				"description":     "Default organization billing view",
				"ownerAccountId":  caller.AccountID,
				"billingViewType": "PRIMARY",
			}},
		})
		return true
	}
	writeErr(w, http.StatusBadRequest, "UnsupportedOperation", "unsupported Billing operation: "+pr.Operation)
	return true
}

func (s *Service) handleFreeTier(w http.ResponseWriter, pr *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if pr.Operation == "GetFreeTierUsage" {
		var items []LineItem
		if caller.IsRoot {
			items, _ = s.est.EstimateSession(context.Background(), caller.SessionID)
		} else {
			items, _ = s.est.EstimateFiltered(context.Background(), caller.SessionID, caller.AccountID, "")
		}
		ec2Hrs := 0.0
		ebsGB := 0.0
		for _, it := range items {
			if it.Service == "EC2" && it.UsageUnit == "Hrs" && (it.InstanceType == "" || IsFreeTierEligibleInstanceType(it.InstanceType)) {
				ec2Hrs += it.UsageQty
			}
			if it.Service == "EC2" && it.UsageUnit == "GB-Mo" {
				ebsGB += it.UsageQty
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"freeTierUsages": []map[string]any{
				{
					"service":               "Amazon Elastic Compute Cloud",
					"operation":             "RunInstances",
					"usageType":             "BoxUsage:t2.micro",
					"region":                pr.Region,
					"actualUsageAmount":     ec2Hrs,
					"forecastedUsageAmount": ec2Hrs,
					"limit":                 750.0,
					"unit":                  "Hrs",
					"description":           "750 hours per month of Linux/RHEL/SLES t2.micro or t3.micro",
					"freeTierType":          "12 Months Free",
				},
				{
					"service":               "Amazon Elastic Block Store",
					"operation":             "CreateVolume",
					"usageType":             "EBS:VolumeUsage.gp3",
					"region":                pr.Region,
					"actualUsageAmount":     ebsGB,
					"forecastedUsageAmount": ebsGB,
					"limit":                 30.0,
					"unit":                  "GB-Mo",
					"description":           "30 GB of Amazon EBS General Purpose (SSD) storage",
					"freeTierType":          "12 Months Free",
				},
			},
		})
		return true
	}
	writeErr(w, http.StatusBadRequest, "UnsupportedOperation", "unsupported Free Tier operation: "+pr.Operation)
	return true
}
