package billing

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type Service struct {
	store         *Store
	est           *Estimator
	mgmtAccountFn func(ctx context.Context, sid string) string
	mu            sync.Mutex
	monitors      map[string]*AnomalyMonitor
	anomalySubs   map[string]*AnomalySubscription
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
		result := map[string]any{
			"TimePeriod": map[string]string{"Start": req.TimePeriod.Start, "End": req.TimePeriod.End},
			"Estimated":  true,
		}
		if len(req.GroupBy) == 0 {
			total := map[string]any{}
			for _, m := range req.Metrics {
				amt := summary.CurrentMonthUSD
				unit := "USD"
				if m == "UsageQuantity" {
					amt = 0
					for _, it := range items {
						amt += it.UsageQty
					}
					unit = "Hrs"
				}
				total[m] = map[string]string{"Amount": fmt.Sprintf("%.2f", amt), "Unit": unit}
			}
			result["Total"] = total
			result["Groups"] = []any{}
		} else {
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
				grouped[gk] += it.CurrentUSD
				usageGrouped[gk] += it.UsageQty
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
			result["Total"] = map[string]any{}
			result["Groups"] = groups
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"GroupDefinitions": req.GroupBy,
			"ResultsByTime":    []any{result},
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

func (s *Service) decorateBudgetSpend(ctx context.Context, sid, acct string, isRoot bool, b Budget) Budget {
	var summary CostSummary
	if isRoot {
		_, summary = s.est.EstimateSession(ctx, sid)
	} else {
		_, summary = s.est.EstimateFiltered(ctx, sid, acct, "")
	}
	b.CalculatedSpend = &CalculatedSpend{
		ActualSpend:     BudgetAmount{Amount: fmt.Sprintf("%.2f", summary.CurrentMonthUSD), Unit: "USD"},
		ForecastedSpend: BudgetAmount{Amount: fmt.Sprintf("%.2f", summary.ForecastedUSD), Unit: "USD"},
	}
	return b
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
		b, _, err := s.store.GetBudget(ctx, caller.SessionID, acct, req.BudgetName)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "InternalErrorException", err.Error())
			return true
		}
		if b == nil {
			writeErr(w, http.StatusNotFound, "NotFoundException", "Budget not found: "+req.BudgetName)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"Budget": s.decorateBudgetSpend(ctx, caller.SessionID, acct, caller.IsRoot, *b)})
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
			if it.Service == "EC2" && it.UsageUnit == "Hrs" {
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
