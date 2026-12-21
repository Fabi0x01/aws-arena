package bridge

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/observability"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type cwCompositeAlarm struct {
	AlarmName          string   `json:"AlarmName"`
	AlarmArn           string   `json:"AlarmArn"`
	AlarmRule          string   `json:"AlarmRule"`
	AlarmDescription   string   `json:"AlarmDescription,omitempty"`
	StateValue         string   `json:"StateValue"`
	StateReason        string   `json:"StateReason,omitempty"`
	ActionsEnabled     bool     `json:"ActionsEnabled"`
	AlarmActions       []string `json:"AlarmActions,omitempty"`
	OKActions          []string `json:"OKActions,omitempty"`
	SessionID          string   `json:"-"`
	AccountID          string   `json:"-"`
	Region             string   `json:"-"`
}

type logsQueryRecord struct {
	QueryID     string                `json:"queryId"`
	Status      string                `json:"status"`
	QueryString string                `json:"queryString"`
	Results     [][]map[string]string `json:"results"`
	Matched     float64               `json:"recordsMatched"`
	Scanned     float64               `json:"recordsScanned"`
	SessionID   string                `json:"-"`
	AccountID   string                `json:"-"`
	Region      string                `json:"-"`
}

type cwCompositeHandler struct {
	m *Manager
}

type logsInsightsHandler struct {
	m       *Manager
	mu      sync.Mutex
	queries map[string]*logsQueryRecord
}

// CloudWatchCompositeHandler returns a partial gateway.ServiceHandler for CloudWatch
// Composite Alarms (PutCompositeAlarm, DescribeAlarms when AlarmTypes is strictly
// ["CompositeAlarm"], and DeleteAlarms cleanup falling through to Floci).
func (m *Manager) CloudWatchCompositeHandler() gateway.ServiceHandler {
	return &cwCompositeHandler{m: m}
}

// LogsInsightsHandler returns a partial gateway.ServiceHandler for CloudWatch Logs
// Insights (StartQuery, GetQueryResults, StopQuery, DescribeQueries), falling through
// to Floci for all standard Logs operations.
func (m *Manager) LogsInsightsHandler() gateway.ServiceHandler {
	return &logsInsightsHandler{m: m, queries: make(map[string]*logsQueryRecord)}
}

func cwXMLOrJSON(w http.ResponseWriter, p *gateway.ParsedRequest, code int, op string, xmlInner string, jsonPayload any) {
	if p.Protocol == "query" {
		w.Header().Set("Content-Type", "text/xml")
		w.WriteHeader(code)
		_, _ = fmt.Fprintf(w, `<%sResponse xmlns="http://monitoring.amazonaws.com/doc/2010-08-01/"><%sResult>%s</%sResult><ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata></%sResponse>`,
			op, op, xmlInner, op, newEventID(), op)
		return
	}
	w.Header().Set("Content-Type", "application/x-amz-json-1.0")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(jsonPayload)
}

func extractFormList(r *http.Request, prefix string) []string {
	var out []string
	for i := 1; i <= 50; i++ {
		v := strings.TrimSpace(r.FormValue(fmt.Sprintf("%s.%d", prefix, i)))
		if v == "" {
			break
		}
		out = append(out, v)
	}
	return out
}

func xmlEscBridge(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func (h *cwCompositeHandler) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || p == nil {
		return false
	}
	sid, acct, reg := caller.SessionID, caller.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	switch p.Operation {
	case "PutCompositeAlarm":
		var req struct {
			AlarmName        string   `json:"AlarmName"`
			AlarmRule        string   `json:"AlarmRule"`
			AlarmDescription string   `json:"AlarmDescription"`
			ActionsEnabled   *bool    `json:"ActionsEnabled"`
			AlarmActions     []string `json:"AlarmActions"`
			OKActions        []string `json:"OKActions"`
		}
		if p.Protocol == "query" {
			_ = r.ParseForm()
			req.AlarmName = r.FormValue("AlarmName")
			req.AlarmRule = r.FormValue("AlarmRule")
			req.AlarmDescription = r.FormValue("AlarmDescription")
			if v := r.FormValue("ActionsEnabled"); v != "" {
				b := strings.EqualFold(v, "true")
				req.ActionsEnabled = &b
			}
			req.AlarmActions = extractFormList(r, "AlarmActions.member")
			req.OKActions = extractFormList(r, "OKActions.member")
		} else {
			_ = json.Unmarshal(p.RawBody, &req)
		}
		if strings.TrimSpace(req.AlarmName) == "" || strings.TrimSpace(req.AlarmRule) == "" {
			cwXMLOrJSON(w, p, http.StatusBadRequest, "PutCompositeAlarm", "", map[string]string{"__type": "ValidationError", "message": "AlarmName and AlarmRule are required"})
			return true
		}
		actionsEnabled := true
		if req.ActionsEnabled != nil {
			actionsEnabled = *req.ActionsEnabled
		}
		ca := &cwCompositeAlarm{
			AlarmName:        strings.TrimSpace(req.AlarmName),
			AlarmArn:         fmt.Sprintf("arn:aws:cloudwatch:%s:%s:alarm:%s", reg, acct, strings.TrimSpace(req.AlarmName)),
			AlarmRule:        strings.TrimSpace(req.AlarmRule),
			AlarmDescription: req.AlarmDescription,
			StateValue:       "OK",
			ActionsEnabled:   actionsEnabled,
			AlarmActions:     req.AlarmActions,
			OKActions:        req.OKActions,
			SessionID:        sid,
			AccountID:        acct,
			Region:           reg,
		}
		key := sid + "|" + acct + "|" + reg + "|" + ca.AlarmName
		h.m.mu.Lock()
		if h.m.cwComposites == nil {
			h.m.cwComposites = make(map[string]*cwCompositeAlarm)
		}
		h.m.cwComposites[key] = ca
		h.m.mu.Unlock()
		cwXMLOrJSON(w, p, http.StatusOK, "PutCompositeAlarm", "", map[string]any{})
		return true

	case "DescribeAlarms":
		var alarmTypes []string
		var alarmNames []string
		if p.Protocol == "query" {
			_ = r.ParseForm()
			alarmTypes = extractFormList(r, "AlarmTypes.member")
			alarmNames = extractFormList(r, "AlarmNames.member")
		} else {
			var req struct {
				AlarmTypes []string `json:"AlarmTypes"`
				AlarmNames []string `json:"AlarmNames"`
			}
			_ = json.Unmarshal(p.RawBody, &req)
			alarmTypes = req.AlarmTypes
			alarmNames = req.AlarmNames
		}
		// Only intercept when caller explicitly asks strictly for CompositeAlarm.
		if len(alarmTypes) != 1 || alarmTypes[0] != "CompositeAlarm" {
			return false
		}
		nameSet := map[string]bool{}
		for _, n := range alarmNames {
			nameSet[n] = true
		}
		pfx := sid + "|" + acct + "|" + reg + "|"
		h.m.mu.Lock()
		out := make([]cwCompositeAlarm, 0)
		for k, ca := range h.m.cwComposites {
			if !strings.HasPrefix(k, pfx) {
				continue
			}
			if len(nameSet) > 0 && !nameSet[ca.AlarmName] {
				continue
			}
			out = append(out, *ca)
		}
		h.m.mu.Unlock()
		sort.Slice(out, func(i, j int) bool { return out[i].AlarmName < out[j].AlarmName })
		var xmlBuf strings.Builder
		xmlBuf.WriteString("<CompositeAlarms>")
		for _, ca := range out {
			fmt.Fprintf(&xmlBuf, `<member><AlarmName>%s</AlarmName><AlarmArn>%s</AlarmArn><AlarmRule>%s</AlarmRule><StateValue>%s</StateValue><StateReason>%s</StateReason><ActionsEnabled>%t</ActionsEnabled></member>`,
				xmlEscBridge(ca.AlarmName), xmlEscBridge(ca.AlarmArn), xmlEscBridge(ca.AlarmRule), xmlEscBridge(ca.StateValue), xmlEscBridge(ca.StateReason), ca.ActionsEnabled)
		}
		xmlBuf.WriteString("</CompositeAlarms>")
		cwXMLOrJSON(w, p, http.StatusOK, "DescribeAlarms", xmlBuf.String(), map[string]any{"CompositeAlarms": out, "MetricAlarms": []any{}})
		return true

	case "DeleteAlarms":
		var names []string
		if p.Protocol == "query" {
			_ = r.ParseForm()
			names = extractFormList(r, "AlarmNames.member")
		} else {
			var req struct {
				AlarmNames []string `json:"AlarmNames"`
			}
			_ = json.Unmarshal(p.RawBody, &req)
			names = req.AlarmNames
		}
		if len(names) > 0 {
			h.m.mu.Lock()
			for _, n := range names {
				delete(h.m.cwComposites, sid+"|"+acct+"|"+reg+"|"+n)
			}
			h.m.mu.Unlock()
		}
		// Always fall through so Floci also deletes matching MetricAlarms.
		return false
	}
	return false
}

func (m *Manager) evaluateCompositeAlarms(ctx context.Context, sid, acct, reg string, metricAlarms []cwMetricAlarm, now time.Time) {
	pfx := sid + "|" + acct + "|" + reg + "|"
	m.mu.Lock()
	var comps []*cwCompositeAlarm
	for k, ca := range m.cwComposites {
		if strings.HasPrefix(k, pfx) {
			cp := *ca
			comps = append(comps, &cp)
		}
	}
	m.mu.Unlock()
	if len(comps) == 0 {
		return
	}
	states := make(map[string]string, len(metricAlarms))
	for _, ma := range metricAlarms {
		states[ma.AlarmName] = strings.ToUpper(ma.StateValue)
	}
	for _, ca := range comps {
		matched := observability.EvaluateCompositeAlarmRule(ca.AlarmRule, states)
		nextState := "OK"
		reason := fmt.Sprintf("Composite rule %q evaluated to false.", ca.AlarmRule)
		if matched {
			nextState = "ALARM"
			reason = fmt.Sprintf("Composite rule %q evaluated to true.", ca.AlarmRule)
		}
		if nextState == ca.StateValue {
			continue
		}
		key := pfx + ca.AlarmName
		m.mu.Lock()
		if cur, ok := m.cwComposites[key]; ok {
			cur.StateValue = nextState
			cur.StateReason = reason
		}
		m.mu.Unlock()
		log.Printf("bridge alarms: composite alarm %s transitioned %s -> %s", ca.AlarmName, ca.StateValue, nextState)
		m.notifyStateChange(sid, acct, reg, "cloudwatch", "PutCompositeAlarm")
		if !ca.ActionsEnabled {
			continue
		}
		actions := ca.OKActions
		if nextState == "ALARM" {
			actions = ca.AlarmActions
		}
		synth := cwMetricAlarm{
			AlarmName:  ca.AlarmName,
			AlarmArn:   ca.AlarmArn,
			StateValue: ca.StateValue,
		}
		for _, actARN := range actions {
			m.executeAlarmAction(ctx, sid, acct, reg, synth, nextState, reason, actARN, now)
		}
	}
}

func (h *logsInsightsHandler) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || p == nil {
		return false
	}
	sid, acct, reg := caller.SessionID, caller.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	switch p.Operation {
	case "StartQuery":
		var req struct {
			LogGroupName  string   `json:"logGroupName"`
			LogGroupNames []string `json:"logGroupNames"`
			QueryString   string   `json:"queryString"`
			StartTime     int64    `json:"startTime"`
			EndTime       int64    `json:"endTime"`
			Limit         int      `json:"limit"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"__type": "InvalidParameterException", "message": err.Error()})
			return true
		}
		groups := append([]string(nil), req.LogGroupNames...)
		if req.LogGroupName != "" {
			groups = append(groups, req.LogGroupName)
		}
		type logEv struct {
			Timestamp     int64  `json:"timestamp"`
			Message       string `json:"message"`
			LogStreamName string `json:"logStreamName"`
		}
		var allEvents []logEv
		for _, lg := range groups {
			payload := map[string]any{"logGroupName": lg}
			if req.StartTime > 0 {
				payload["startTime"] = req.StartTime * 1000
			}
			if req.EndTime > 0 {
				payload["endTime"] = req.EndTime * 1000
			}
			raw, _ := json.Marshal(payload)
			code, body, err := h.m.callGateway(r.Context(), sid, acct, reg, "logs", http.MethodPost, "/", map[string]string{
				"Content-Type": "application/x-amz-json-1.1",
				"X-Amz-Target": "Logs_20140328.FilterLogEvents",
			}, raw)
			if err == nil && code < 400 {
				var resp struct {
					Events []logEv `json:"events"`
				}
				if json.Unmarshal(body, &resp) == nil {
					allEvents = append(allEvents, resp.Events...)
				}
			}
		}

		records := make([]map[string]string, 0, len(allEvents))
		for _, ev := range allEvents {
			records = append(records, map[string]string{
				"@timestamp": time.UnixMilli(ev.Timestamp).UTC().Format(time.RFC3339),
				"@message":   ev.Message,
				"@logStream": ev.LogStreamName,
			})
		}

		results := runLogsInsightsQuery(req.QueryString, records, req.Limit)
		qid := "q-" + newEventID()
		rec := &logsQueryRecord{
			QueryID:     qid,
			Status:      "Complete",
			QueryString: req.QueryString,
			Results:     results,
			Matched:     float64(len(results)),
			Scanned:     float64(len(allEvents)),
			SessionID:   sid,
			AccountID:   acct,
			Region:      reg,
		}
		h.mu.Lock()
		h.queries[qid] = rec
		h.mu.Unlock()
		writeBridgeJSON(w, http.StatusOK, map[string]any{"queryId": qid})
		return true

	case "GetQueryResults":
		var req struct {
			QueryID string `json:"queryId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		h.mu.Lock()
		rec, ok := h.queries[req.QueryID]
		h.mu.Unlock()
		if !ok || rec.SessionID != sid || rec.AccountID != acct {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"__type": "ResourceNotFoundException", "message": "query not found"})
			return true
		}
		writeBridgeJSON(w, http.StatusOK, map[string]any{
			"status":  rec.Status,
			"results": rec.Results,
			"statistics": map[string]float64{
				"recordsMatched": rec.Matched,
				"recordsScanned": rec.Scanned,
				"bytesScanned":   rec.Scanned * 64,
			},
		})
		return true

	case "StopQuery":
		var req struct {
			QueryID string `json:"queryId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		h.mu.Lock()
		rec, ok := h.queries[req.QueryID]
		if ok && rec.SessionID == sid && rec.AccountID == acct {
			rec.Status = "Cancelled"
		}
		h.mu.Unlock()
		writeBridgeJSON(w, http.StatusOK, map[string]any{"success": ok})
		return true

	case "DescribeQueries":
		h.mu.Lock()
		out := make([]map[string]any, 0)
		for _, rec := range h.queries {
			if rec.SessionID == sid && rec.AccountID == acct && rec.Region == reg {
				out = append(out, map[string]any{
					"queryId":     rec.QueryID,
					"queryString": rec.QueryString,
					"status":      rec.Status,
				})
			}
		}
		h.mu.Unlock()
		writeBridgeJSON(w, http.StatusOK, map[string]any{"queries": out})
		return true
	}
	return false
}

var (
	insightsLikeRe  = regexp.MustCompile(`(?i)filter\s+(@?\w+)\s+like\s+/([^/]+)/`)
	insightsEqRe    = regexp.MustCompile(`(?i)filter\s+(@?\w+)\s*=\s*"([^"]*)"`)
	insightsStatsRe = regexp.MustCompile(`(?i)stats\s+count\(\)\s+by\s+(@?\w+)`)
	insightsLimitRe = regexp.MustCompile(`(?i)limit\s+(\d+)`)
	insightsSortRe  = regexp.MustCompile(`(?i)sort\s+(@?\w+)(?:\s+(asc|desc))?`)
	insightsFldsRe  = regexp.MustCompile(`(?i)fields\s+(.+)`)
)

func runLogsInsightsQuery(query string, records []map[string]string, defaultLimit int) [][]map[string]string {
	clauses := strings.Split(query, "|")
	filtered := records
	fields := []string{"@timestamp", "@message"}
	statsBy := ""
	sortField := ""
	sortDesc := false
	limit := defaultLimit

	for _, raw := range clauses {
		c := strings.TrimSpace(raw)
		if c == "" {
			continue
		}
		if m := insightsLikeRe.FindStringSubmatch(c); len(m) == 3 {
			re, err := regexp.Compile(m[2])
			if err == nil {
				var next []map[string]string
				for _, rec := range filtered {
					if re.MatchString(rec[m[1]]) {
						next = append(next, rec)
					}
				}
				filtered = next
			}
		} else if m := insightsEqRe.FindStringSubmatch(c); len(m) == 3 {
			var next []map[string]string
			for _, rec := range filtered {
				if rec[m[1]] == m[2] {
					next = append(next, rec)
				}
			}
			filtered = next
		} else if m := insightsStatsRe.FindStringSubmatch(c); len(m) == 2 {
			statsBy = m[1]
		} else if m := insightsLimitRe.FindStringSubmatch(c); len(m) == 2 {
			if n, err := strconv.Atoi(m[1]); err == nil && n >= 0 {
				limit = n
			}
		} else if m := insightsSortRe.FindStringSubmatch(c); len(m) >= 2 {
			sortField = m[1]
			sortDesc = len(m) >= 3 && strings.EqualFold(m[2], "desc")
		} else if m := insightsFldsRe.FindStringSubmatch(c); len(m) == 2 {
			parts := strings.Split(m[1], ",")
			var next []string
			for _, p := range parts {
				if f := strings.TrimSpace(p); f != "" {
					next = append(next, f)
				}
			}
			if len(next) > 0 {
				fields = next
			}
		}
	}

	if statsBy != "" {
		counts := map[string]int{}
		for _, rec := range filtered {
			counts[rec[statsBy]]++
		}
		type kv struct {
			k string
			v int
		}
		var rows []kv
		for k, v := range counts {
			rows = append(rows, kv{k, v})
		}
		sort.Slice(rows, func(i, j int) bool {
			if rows[i].v != rows[j].v {
				return rows[i].v > rows[j].v
			}
			return rows[i].k < rows[j].k
		})
		if limit > 0 && len(rows) > limit {
			rows = rows[:limit]
		}
		out := make([][]map[string]string, 0, len(rows))
		for _, r := range rows {
			out = append(out, []map[string]string{
				{"field": statsBy, "value": r.k},
				{"field": "count()", "value": strconv.Itoa(r.v)},
			})
		}
		return out
	}

	if sortField != "" {
		sort.SliceStable(filtered, func(i, j int) bool {
			a, b := filtered[i][sortField], filtered[j][sortField]
			if sortDesc {
				return a > b
			}
			return a < b
		})
	}
	if limit > 0 && len(filtered) > limit {
		filtered = filtered[:limit]
	}
	out := make([][]map[string]string, 0, len(filtered))
	for _, rec := range filtered {
		var row []map[string]string
		for _, f := range fields {
			row = append(row, map[string]string{"field": f, "value": rec[f]})
		}
		out = append(out, row)
	}
	return out
}
