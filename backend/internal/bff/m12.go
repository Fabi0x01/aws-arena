package bff

import (
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/cloudtrail"
)

func cwHeaders(op string) map[string]string {
	return map[string]string{
		"X-Amz-Target":      "GraniteServiceVersion20100801." + op,
		"Content-Type":      "application/x-amz-json-1.0",
		"X-Amzn-Query-Mode": "true",
	}
}

func logsHeaders(op string) map[string]string {
	return map[string]string{
		"X-Amz-Target": "Logs_20140328." + op,
		"Content-Type": "application/x-amz-json-1.1",
	}
}

func ctHeaders(op string) map[string]string {
	return map[string]string{
		"X-Amz-Target": "CloudTrail_20131101." + op,
		"Content-Type": "application/x-amz-json-1.1",
	}
}

func cfgHeaders(op string) map[string]string {
	return map[string]string{
		"X-Amz-Target": "StarlingDoveService." + op,
		"Content-Type": "application/x-amz-json-1.1",
	}
}

func (h *Handler) registerM12Routes() {
	// --- CloudWatch Overview ---
	h.mux.HandleFunc("GET /api/console/cloudwatch/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		errs := map[string]string{}
		out := map[string]any{
			"log_groups": []any{},
			"metrics":    []any{},
			"alarms":     []any{},
			"dashboards": []any{},
			"errors":     errs,
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, out)
			return
		}
		reg := h.resolveRegion(r, sess)

		if c, b := h.callGateway(r.Context(), caller, reg, "logs", http.MethodPost, "/", logsHeaders("DescribeLogGroups"), []byte("{}")); c < 400 {
			var p struct {
				LogGroups []any `json:"logGroups"`
			}
			if json.Unmarshal([]byte(b), &p) == nil && p.LogGroups != nil {
				out["log_groups"] = p.LogGroups
			}
		} else {
			errs["logs"] = b
		}
		if c, b := h.callGateway(r.Context(), caller, reg, "monitoring", http.MethodPost, "/", cwHeaders("ListMetrics"), []byte("{}")); c < 400 {
			var p struct {
				Metrics []any `json:"Metrics"`
			}
			if json.Unmarshal([]byte(b), &p) == nil && p.Metrics != nil {
				out["metrics"] = p.Metrics
			}
		} else {
			errs["metrics"] = b
		}
		if c, b := h.callGateway(r.Context(), caller, reg, "monitoring", http.MethodPost, "/", cwHeaders("DescribeAlarms"), []byte("{}")); c < 400 {
			var p struct {
				MetricAlarms []any `json:"MetricAlarms"`
			}
			if json.Unmarshal([]byte(b), &p) == nil && p.MetricAlarms != nil {
				out["alarms"] = p.MetricAlarms
			}
		} else {
			errs["alarms"] = b
		}
		if c, b := h.callGateway(r.Context(), caller, reg, "monitoring", http.MethodPost, "/", cwHeaders("ListDashboards"), []byte("{}")); c < 400 {
			var p struct {
				DashboardEntries []any `json:"DashboardEntries"`
			}
			if json.Unmarshal([]byte(b), &p) == nil && p.DashboardEntries != nil {
				out["dashboards"] = p.DashboardEntries
			}
		} else {
			errs["dashboards"] = b
		}
		writeJSON(w, http.StatusOK, out)
	})

	// --- CloudWatch Dashboard Detail ---
	h.mux.HandleFunc("GET /api/console/cloudwatch/dashboard", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		name := strings.TrimSpace(r.URL.Query().Get("name"))
		if name == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
			return
		}
		reg := h.resolveRegion(r, sess)
		reqBody, _ := json.Marshal(map[string]string{"DashboardName": name})
		code, body := h.callGateway(r.Context(), caller, reg, "monitoring", http.MethodPost, "/", cwHeaders("GetDashboard"), reqBody)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	})

	// --- CloudWatch Metric Statistics ---
	h.mux.HandleFunc("GET /api/console/cloudwatch/metric-stats", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		q := r.URL.Query()
		ns := strings.TrimSpace(q.Get("namespace"))
		mn := strings.TrimSpace(q.Get("metricName"))
		if ns == "" || mn == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "namespace and metricName are required"})
			return
		}
		stat := strings.TrimSpace(q.Get("stat"))
		if stat == "" {
			stat = "Average"
		}
		period, _ := strconv.Atoi(q.Get("period"))
		if period < 60 {
			period = 60
		}
		minutes, _ := strconv.Atoi(q.Get("minutes"))
		if minutes < 1 {
			minutes = 60
		}
		if minutes > 10080 {
			minutes = 10080
		}
		now := time.Now().UTC()
		start := now.Add(-time.Duration(minutes) * time.Minute)
		end := now.Add(2 * time.Minute)
		reqBody := map[string]any{
			"Namespace":  ns,
			"MetricName": mn,
			"StartTime":  start.Unix(),
			"EndTime":    end.Unix(),
			"Period":     period,
			"Statistics": []string{stat},
		}
		if rawDims := strings.TrimSpace(q.Get("dimensions")); rawDims != "" {
			var dims []struct {
				Name  string `json:"Name"`
				Value string `json:"Value"`
			}
			if err := json.Unmarshal([]byte(rawDims), &dims); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid dimensions JSON: " + err.Error()})
				return
			}
			if len(dims) > 0 {
				reqBody["Dimensions"] = dims
			}
		}
		payload, _ := json.Marshal(reqBody)
		reg := h.resolveRegion(r, sess)
		code, body := h.callGateway(r.Context(), caller, reg, "monitoring", http.MethodPost, "/", cwHeaders("GetMetricStatistics"), payload)
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		var parsed struct {
			Label      string           `json:"Label"`
			Datapoints []map[string]any `json:"Datapoints"`
		}
		_ = json.Unmarshal([]byte(body), &parsed)
		if parsed.Datapoints == nil {
			parsed.Datapoints = []map[string]any{}
		}
		sort.Slice(parsed.Datapoints, func(i, j int) bool {
			ti, _ := parsed.Datapoints[i]["Timestamp"].(float64)
			tj, _ := parsed.Datapoints[j]["Timestamp"].(float64)
			if ti != tj {
				return ti < tj
			}
			si, _ := parsed.Datapoints[i]["Timestamp"].(string)
			sj, _ := parsed.Datapoints[j]["Timestamp"].(string)
			return si < sj
		})
		writeJSON(w, http.StatusOK, map[string]any{
			"label":      parsed.Label,
			"stat":       stat,
			"datapoints": parsed.Datapoints,
		})
	})

	// --- CloudWatch Logs Metric Filters ---
	h.mux.HandleFunc("GET /api/console/logs/metric-filters", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		lg := strings.TrimSpace(r.URL.Query().Get("logGroupName"))
		reqMap := map[string]any{}
		if lg != "" {
			reqMap["logGroupName"] = lg
		}
		reqBody, _ := json.Marshal(reqMap)
		reg := h.resolveRegion(r, sess)
		code, body := h.callGateway(r.Context(), caller, reg, "logs", http.MethodPost, "/", logsHeaders("DescribeMetricFilters"), reqBody)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	})

	// --- CloudWatch Logs FilterLogEvents ---
	h.mux.HandleFunc("POST /api/console/logs/filter", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var req struct {
			LogGroupName  string `json:"logGroupName"`
			FilterPattern string `json:"filterPattern"`
			Limit         int    `json:"limit"`
			Region        string `json:"region"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.LogGroupName) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "logGroupName is required"})
			return
		}
		req.LogGroupName = strings.TrimSpace(req.LogGroupName)
		reg := strings.TrimSpace(req.Region)
		if reg == "" {
			reg = h.resolveRegion(r, sess)
		} else if !isValidSessionRegion(reg, sess) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid region"})
			return
		}
		lim := req.Limit
		if lim <= 0 || lim > 500 {
			lim = 100
		}
		payload := map[string]any{"logGroupName": req.LogGroupName, "limit": lim}
		if strings.TrimSpace(req.FilterPattern) != "" {
			payload["filterPattern"] = req.FilterPattern
		}
		b, _ := json.Marshal(payload)
		code, body := h.callGateway(r.Context(), caller, reg, "logs", http.MethodPost, "/", logsHeaders("FilterLogEvents"), b)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	})

	// --- CloudWatch Logs Insights Query (StartQuery + bounded poll) ---
	h.mux.HandleFunc("POST /api/console/logs/insights-query", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var req struct {
			LogGroupName string `json:"logGroupName"`
			QueryString  string `json:"queryString"`
			Minutes      int    `json:"minutes"`
			Region       string `json:"region"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.LogGroupName) == "" || strings.TrimSpace(req.QueryString) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "logGroupName and queryString are required"})
			return
		}
		req.LogGroupName = strings.TrimSpace(req.LogGroupName)
		req.QueryString = strings.TrimSpace(req.QueryString)
		reg := strings.TrimSpace(req.Region)
		if reg == "" {
			reg = h.resolveRegion(r, sess)
		} else if !isValidSessionRegion(reg, sess) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid region"})
			return
		}
		mins := req.Minutes
		if mins < 1 {
			mins = 60
		}
		if mins > 10080 {
			mins = 10080
		}
		now := time.Now().UTC()
		startReq, _ := json.Marshal(map[string]any{
			"logGroupName": req.LogGroupName,
			"queryString":  req.QueryString,
			"startTime":    now.Add(-time.Duration(mins) * time.Minute).Unix(),
			"endTime":      now.Add(2 * time.Minute).Unix(),
		})
		code, body := h.callGateway(r.Context(), caller, reg, "logs", http.MethodPost, "/", logsHeaders("StartQuery"), startReq)
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		var started struct {
			QueryId string `json:"queryId"`
		}
		_ = json.Unmarshal([]byte(body), &started)
		if started.QueryId == "" {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "StartQuery returned empty queryId"})
			return
		}
		getReq, _ := json.Marshal(map[string]string{"queryId": started.QueryId})
		var lastCode int
		var lastBody string
		for i := 0; i < 10; i++ {
			lastCode, lastBody = h.callGateway(r.Context(), caller, reg, "logs", http.MethodPost, "/", logsHeaders("GetQueryResults"), getReq)
			if lastCode >= 400 {
				break
			}
			var res struct {
				Status string `json:"status"`
			}
			if json.Unmarshal([]byte(lastBody), &res) == nil && res.Status != "Running" && res.Status != "Scheduled" {
				break
			}
			timer := time.NewTimer(150 * time.Millisecond)
			select {
			case <-r.Context().Done():
				timer.Stop()
				writeJSON(w, http.StatusRequestTimeout, map[string]string{"error": "query cancelled"})
				return
			case <-timer.C:
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(lastCode)
		_, _ = w.Write([]byte(lastBody))
	})

	// --- CloudTrail Filtered Events (Go-authoritative SQLite) ---
	h.mux.HandleFunc("GET /api/console/cloudtrail/events", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		acct := h.activeAccountID(r, sess)
		if h.deps.Gateway != nil {
			caller := h.resolveCaller(r, sess.ID)
			if caller == nil {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "no active caller identity"})
				return
			}
			code, errBody := h.callGateway(r.Context(), caller, h.resolveRegion(r, sess), "cloudtrail", http.MethodPost, "/", map[string]string{
				"Content-Type": "application/x-amz-json-1.1",
				"X-Amz-Target": "CloudTrail_20131101.LookupEvents",
			}, []byte(`{"MaxResults":1}`))
			if code >= 400 {
				writeJSON(w, code, map[string]string{"error": errBody})
				return
			}
			acct = caller.AccountID
		}
		if h.deps.CloudTrail == nil {
			writeJSON(w, http.StatusOK, map[string]any{"events": []any{}})
			return
		}
		q := r.URL.Query()
		lim, _ := strconv.Atoi(q.Get("limit"))
		if lim <= 0 {
			lim = 50
		}
		evs, err := h.deps.CloudTrail.QueryAuditEventsFiltered(r.Context(), sess.ID, acct, cloudtrail.AuditQueryFilter{
			Service:  q.Get("service"),
			Action:   q.Get("action"),
			Username: q.Get("username"),
			Region:   q.Get("region"),
			Status:   q.Get("status"),
			Limit:    lim,
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"events": evs})
	})

	// --- CloudTrail Trail Detail (Status + Event Selectors) ---
	h.mux.HandleFunc("GET /api/console/cloudtrail/trail-detail", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		name := strings.TrimSpace(r.URL.Query().Get("name"))
		if name == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
			return
		}
		reg := h.resolveRegion(r, sess)
		errs := map[string]string{}
		var statusObj any
		var selectors []any = []any{}
		if c, b := h.callGateway(r.Context(), caller, reg, "cloudtrail", http.MethodPost, "/", ctHeaders("GetTrailStatus"), mustJSON(map[string]string{"Name": name})); c < 400 {
			_ = json.Unmarshal([]byte(b), &statusObj)
		} else {
			errs["status"] = b
		}
		if c, b := h.callGateway(r.Context(), caller, reg, "cloudtrail", http.MethodPost, "/", ctHeaders("GetEventSelectors"), mustJSON(map[string]string{"TrailName": name})); c < 400 {
			var p struct {
				EventSelectors []any `json:"EventSelectors"`
			}
			if json.Unmarshal([]byte(b), &p) == nil && p.EventSelectors != nil {
				selectors = p.EventSelectors
			}
		} else {
			errs["selectors"] = b
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"name":            name,
			"status":          statusObj,
			"event_selectors": selectors,
			"errors":          errs,
		})
	})

	// --- AWS Config Overview ---
	h.mux.HandleFunc("GET /api/console/config/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		errs := map[string]string{}
		out := map[string]any{
			"recorders":          []any{},
			"recorder_statuses":  []any{},
			"delivery_channels":  []any{},
			"rules":              []any{},
			"rule_compliance":    []any{},
			"compliance_summary": nil,
			"errors":             errs,
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, out)
			return
		}
		reg := h.resolveRegion(r, sess)
		fetch := func(key, op, field string) {
			c, b := h.callGateway(r.Context(), caller, reg, "config", http.MethodPost, "/", cfgHeaders(op), []byte("{}"))
			if c >= 400 {
				errs[key] = b
				return
			}
			var m map[string]any
			if json.Unmarshal([]byte(b), &m) == nil {
				if v, ok := m[field]; ok && v != nil {
					out[key] = v
				}
			}
		}
		fetch("recorders", "DescribeConfigurationRecorders", "ConfigurationRecorders")
		fetch("recorder_statuses", "DescribeConfigurationRecorderStatus", "ConfigurationRecordersStatus")
		fetch("delivery_channels", "DescribeDeliveryChannels", "DeliveryChannels")
		fetch("rules", "DescribeConfigRules", "ConfigRules")
		fetch("rule_compliance", "DescribeComplianceByConfigRule", "ComplianceByConfigRules")
		fetch("compliance_summary", "GetComplianceSummaryByConfigRule", "ComplianceSummary")
		writeJSON(w, http.StatusOK, out)
	})

	// --- Amazon GuardDuty Overview ---
	h.mux.HandleFunc("GET /api/console/guardduty/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		errs := map[string]string{}
		detectors := []map[string]any{}
		findings := []map[string]any{}
		out := map[string]any{
			"detectors": detectors,
			"findings":  findings,
			"errors":    errs,
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, out)
			return
		}
		reg := h.resolveRegion(r, sess)
		code, body := h.callGateway(r.Context(), caller, reg, "guardduty", http.MethodGet, "/detector", nil, nil)
		if code >= 400 {
			errs["detectors"] = body
			writeJSON(w, http.StatusOK, out)
			return
		}
		var listRes struct {
			DetectorIds []string `json:"detectorIds"`
		}
		_ = json.Unmarshal([]byte(body), &listRes)
		ids := listRes.DetectorIds
		if len(ids) > 10 {
			ids = ids[:10]
			out["truncated"] = true
		}
		for _, id := range ids {
			if r.Context().Err() != nil {
				break
			}
			if id == "" || id == "." || id == ".." {
				continue
			}
			dc, db := h.callGateway(r.Context(), caller, reg, "guardduty", http.MethodGet, "/detector/"+url.PathEscape(id), nil, nil)
			if dc < 400 {
				var det map[string]any
				if json.Unmarshal([]byte(db), &det) == nil && det != nil {
					det["detectorId"] = id
					detectors = append(detectors, det)
				}
			} else {
				errs["detector:"+id] = db
			}
			fc, fb := h.callGateway(r.Context(), caller, reg, "guardduty", http.MethodPost, "/detector/"+url.PathEscape(id)+"/findings", map[string]string{"Content-Type": "application/json"}, []byte("{}"))
			if fc >= 400 {
				errs["findings:"+id] = fb
				continue
			}
			var fl struct {
				FindingIds []string `json:"findingIds"`
			}
			_ = json.Unmarshal([]byte(fb), &fl)
			fids := fl.FindingIds
			if len(fids) > 50 {
				fids = fids[:50]
				out["truncated"] = true
			}
			if len(fids) > 0 {
				gc, gb := h.callGateway(r.Context(), caller, reg, "guardduty", http.MethodPost, "/detector/"+url.PathEscape(id)+"/findings/get", map[string]string{"Content-Type": "application/json"}, mustJSON(map[string]any{"findingIds": fids}))
				if gc < 400 {
					var gf struct {
						Findings []map[string]any `json:"findings"`
					}
					if json.Unmarshal([]byte(gb), &gf) == nil {
						for _, f := range gf.Findings {
							if f == nil {
								continue
							}
							f["detectorId"] = id
							findings = append(findings, f)
						}
					}
				} else {
					errs["get_findings:"+id] = gb
				}
			}
		}
		out["detectors"] = detectors
		out["findings"] = findings
		writeJSON(w, http.StatusOK, out)
	})

	// --- AWS X-Ray Overview ---
	h.mux.HandleFunc("GET /api/console/xray/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		errs := map[string]string{}
		out := map[string]any{
			"service_graph":   []any{},
			"trace_summaries": []any{},
			"groups":          []any{},
			"errors":          errs,
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, out)
			return
		}
		mins, _ := strconv.Atoi(r.URL.Query().Get("minutes"))
		if mins < 1 {
			mins = 60
		}
		if mins > 1440 {
			mins = 1440
		}
		now := time.Now().UTC()
		winBody := mustJSON(map[string]any{
			"StartTime": now.Add(-time.Duration(mins) * time.Minute).Unix(),
			"EndTime":   now.Add(2 * time.Minute).Unix(),
		})
		hdrs := map[string]string{"Content-Type": "application/json"}
		reg := h.resolveRegion(r, sess)

		if c, b := h.callGateway(r.Context(), caller, reg, "xray", http.MethodPost, "/ServiceGraph", hdrs, winBody); c < 400 {
			var p struct {
				Services []any `json:"Services"`
			}
			if json.Unmarshal([]byte(b), &p) == nil && p.Services != nil {
				out["service_graph"] = p.Services
			}
		} else {
			errs["service_graph"] = b
		}
		if c, b := h.callGateway(r.Context(), caller, reg, "xray", http.MethodPost, "/TraceSummaries", hdrs, winBody); c < 400 {
			var p struct {
				TraceSummaries []any `json:"TraceSummaries"`
			}
			if json.Unmarshal([]byte(b), &p) == nil && p.TraceSummaries != nil {
				out["trace_summaries"] = p.TraceSummaries
			}
		} else {
			errs["trace_summaries"] = b
		}
		if c, b := h.callGateway(r.Context(), caller, reg, "xray", http.MethodPost, "/Groups", hdrs, []byte("{}")); c < 400 {
			var p struct {
				Groups []any `json:"Groups"`
			}
			if json.Unmarshal([]byte(b), &p) == nil && p.Groups != nil {
				out["groups"] = p.Groups
			}
		} else {
			errs["groups"] = b
		}
		writeJSON(w, http.StatusOK, out)
	})

	// --- AWS X-Ray Trace Detail ---
	h.mux.HandleFunc("GET /api/console/xray/trace", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		id := strings.TrimSpace(r.URL.Query().Get("id"))
		if id == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "id is required"})
			return
		}
		reg := h.resolveRegion(r, sess)
		code, body := h.callGateway(r.Context(), caller, reg, "xray", http.MethodPost, "/Traces",
			map[string]string{"Content-Type": "application/json"}, mustJSON(map[string]any{"TraceIds": []string{id}}))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	})
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
