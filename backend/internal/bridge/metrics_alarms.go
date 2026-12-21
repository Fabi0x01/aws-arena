package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
)

func truncateBody(b []byte, max int) string {
	if len(b) <= max {
		return string(b)
	}
	return string(b[:max]) + "..."
}

type metricDimension struct {
	Name  string `json:"Name"`
	Value string `json:"Value"`
}

type metricPoint struct {
	MetricName string            `json:"MetricName"`
	Dimensions []metricDimension `json:"Dimensions,omitempty"`
	Timestamp  float64           `json:"Timestamp"`
	Value      float64           `json:"Value"`
	Unit       string            `json:"Unit,omitempty"`
}

func metricBufKey(sid, acct, reg, namespace string) string {
	return sid + "|" + acct + "|" + reg + "|" + namespace
}

// RecordALBMetric queues automatic AWS/ApplicationELB metrics for an ALB request.
func (m *Manager) RecordALBMetric(sid, acct, reg, lbARN string, statusCode int, latencyMs float64) {
	if sid == "" || acct == "" || reg == "" {
		return
	}
	lbDim := lbARN
	if idx := strings.Index(lbARN, ":loadbalancer/"); idx >= 0 {
		lbDim = lbARN[idx+len(":loadbalancer/"):]
	}
	var dims []metricDimension
	if lbDim != "" {
		dims = []metricDimension{{Name: "LoadBalancer", Value: lbDim}}
	}
	ts := float64(m.now().Unix())
	pts := []metricPoint{
		{MetricName: "RequestCount", Dimensions: dims, Timestamp: ts, Value: 1, Unit: "Count"},
		{MetricName: "TargetResponseTime", Dimensions: dims, Timestamp: ts, Value: latencyMs, Unit: "Milliseconds"},
	}
	switch {
	case statusCode >= 200 && statusCode < 300:
		pts = append(pts, metricPoint{MetricName: "HTTPCode_Target_2XX_Count", Dimensions: dims, Timestamp: ts, Value: 1, Unit: "Count"})
	case statusCode >= 400 && statusCode < 500:
		pts = append(pts, metricPoint{MetricName: "HTTPCode_Target_4XX_Count", Dimensions: dims, Timestamp: ts, Value: 1, Unit: "Count"})
	case statusCode >= 500:
		pts = append(pts, metricPoint{MetricName: "HTTPCode_Target_5XX_Count", Dimensions: dims, Timestamp: ts, Value: 1, Unit: "Count"})
	}
	m.appendMetricPoints(sid, acct, reg, "AWS/ApplicationELB", pts)
}

// RecordLambdaMetric queues automatic AWS/Lambda metrics for a Lambda invocation.
func (m *Manager) RecordLambdaMetric(sid, acct, reg, fnName string, isError bool, durationMs float64) {
	if sid == "" || acct == "" || reg == "" || fnName == "" {
		return
	}
	dims := []metricDimension{{Name: "FunctionName", Value: fnName}}
	ts := float64(m.now().Unix())
	pts := []metricPoint{
		{MetricName: "Invocations", Dimensions: dims, Timestamp: ts, Value: 1, Unit: "Count"},
		{MetricName: "Duration", Dimensions: dims, Timestamp: ts, Value: durationMs, Unit: "Milliseconds"},
	}
	if isError {
		pts = append(pts, metricPoint{MetricName: "Errors", Dimensions: dims, Timestamp: ts, Value: 1, Unit: "Count"})
	}
	m.appendMetricPoints(sid, acct, reg, "AWS/Lambda", pts)
}

// RecordSQSMetric queues automatic AWS/SQS NumberOfMessagesSent metric.
func (m *Manager) RecordSQSMetric(sid, acct, reg, queueName string) {
	m.RecordSQSMetricCount(sid, acct, reg, queueName, 1)
}

// RecordSQSMetricCount queues automatic AWS/SQS NumberOfMessagesSent metric with an explicit count.
func (m *Manager) RecordSQSMetricCount(sid, acct, reg, queueName string, count float64) {
	if sid == "" || acct == "" || reg == "" || queueName == "" || count <= 0 {
		return
	}
	dims := []metricDimension{{Name: "QueueName", Value: queueName}}
	ts := float64(m.now().Unix())
	m.appendMetricPoints(sid, acct, reg, "AWS/SQS", []metricPoint{
		{MetricName: "NumberOfMessagesSent", Dimensions: dims, Timestamp: ts, Value: count, Unit: "Count"},
	})
}

func (m *Manager) appendMetricPoints(sid, acct, reg, namespace string, pts []metricPoint) {
	k := metricBufKey(sid, acct, reg, namespace)
	m.mu.Lock()
	m.metricsBuf[k] = append(m.metricsBuf[k], pts...)
	// Bound buffer growth in case monitoring endpoint is unavailable.
	if len(m.metricsBuf[k]) > 1000 {
		m.metricsBuf[k] = m.metricsBuf[k][len(m.metricsBuf[k])-1000:]
	}
	m.mu.Unlock()
}

func (m *Manager) handleMetricsPostResponse(ev gateway.PostResponseEvent) {
	switch ev.Service {
	case "lambda":
		if ev.Operation != "Invoke" || ev.Request == nil {
			return
		}
		rest := strings.TrimPrefix(ev.Request.URL.Path, "/2015-03-31/functions/")
		fnName, _, _ := strings.Cut(rest, "/")
		if unesc, err := url.PathUnescape(fnName); err == nil {
			fnName = unesc
		}
		if strings.HasPrefix(fnName, "arn:") {
			if _, _, parsedName, ok := parseLambdaARN(fnName); ok {
				fnName = parsedName
			}
		}
		if base, _, hasQual := strings.Cut(fnName, ":"); hasQual {
			fnName = base
		}
		isErr := ev.Status >= 400
		if !isErr && ev.RespHeader != nil && ev.RespHeader.Get("X-Amz-Function-Error") != "" {
			isErr = true
		}
		durMs := float64(ev.Duration.Microseconds()) / 1000.0
		if durMs < 0.1 {
			durMs = 0.1
		}
		m.RecordLambdaMetric(ev.SessionID, ev.AccountID, ev.Region, fnName, isErr, durMs)

	case "sqs":
		if (ev.Operation != "SendMessage" && ev.Operation != "SendMessageBatch") || ev.Status >= 400 {
			return
		}
		qName := ""
		count := 1.0
		var body struct {
			QueueUrl string            `json:"QueueUrl"`
			Entries  []json.RawMessage `json:"Entries"`
		}
		if json.Unmarshal(ev.ReqBody, &body) == nil {
			if body.QueueUrl != "" {
				if idx := strings.LastIndex(body.QueueUrl, "/"); idx >= 0 {
					qName = body.QueueUrl[idx+1:]
				}
			}
			if ev.Operation == "SendMessageBatch" && len(body.Entries) > 0 {
				count = float64(len(body.Entries))
			}
		}
		if (qName == "" || (ev.Operation == "SendMessageBatch" && count == 1.0)) && len(ev.ReqBody) > 0 {
			if vals, err := url.ParseQuery(string(ev.ReqBody)); err == nil {
				if qName == "" {
					if q := vals.Get("QueueUrl"); q != "" {
						if idx := strings.LastIndex(q, "/"); idx >= 0 {
							qName = q[idx+1:]
						}
					}
				}
				if ev.Operation == "SendMessageBatch" {
					n := 0
					for i := 1; i <= 10; i++ {
						if vals.Get(fmt.Sprintf("SendMessageBatchRequestEntry.%d.Id", i)) != "" {
							n++
						}
					}
					if n > 0 {
						count = float64(n)
					}
				}
			}
		}
		if qName == "" && ev.Request != nil {
			if q := ev.Request.URL.Query().Get("QueueUrl"); q != "" {
				if idx := strings.LastIndex(q, "/"); idx >= 0 {
					qName = q[idx+1:]
				}
			}
		}
		if qName != "" {
			m.RecordSQSMetricCount(ev.SessionID, ev.AccountID, ev.Region, qName, count)
		}
	}
}

// FlushMetrics pushes all queued automatic metrics for sid to CloudWatch via PutMetricData.
func (m *Manager) FlushMetrics(ctx context.Context, sid string) {
	if m.gw == nil || m.callerProvider == nil {
		return
	}
	prefix := sid + "|"
	type batch struct {
		acct string
		reg  string
		ns   string
		pts  []metricPoint
	}
	var batches []batch

	m.mu.Lock()
	for k, pts := range m.metricsBuf {
		if !strings.HasPrefix(k, prefix) || len(pts) == 0 {
			continue
		}
		rest := strings.TrimPrefix(k, prefix)
		parts := strings.SplitN(rest, "|", 3)
		if len(parts) != 3 {
			delete(m.metricsBuf, k)
			continue
		}
		batches = append(batches, batch{acct: parts[0], reg: parts[1], ns: parts[2], pts: pts})
		delete(m.metricsBuf, k)
	}
	m.mu.Unlock()

	for _, b := range batches {
		// CloudWatch accepts up to 20 MetricData items per call (safe chunk size).
		for i := 0; i < len(b.pts); i += 20 {
			end := i + 20
			if end > len(b.pts) {
				end = len(b.pts)
			}
			code, respBody, err := m.callMonitoringJSON(ctx, sid, b.acct, b.reg, "PutMetricData", map[string]any{
				"Namespace":  b.ns,
				"MetricData": b.pts[i:end],
			})
			if err != nil || code >= 400 {
				log.Printf("bridge metrics: PutMetricData failed (%s/%s/%s status=%d): %v %s", b.acct, b.ns, b.reg, code, err, truncateBody(respBody, 256))
			}
		}
	}
}

type cwMetricAlarm struct {
	AlarmName          string            `json:"AlarmName"`
	AlarmArn           string            `json:"AlarmArn"`
	StateValue         string            `json:"StateValue"`
	Namespace          string            `json:"Namespace"`
	MetricName         string            `json:"MetricName"`
	Dimensions         []metricDimension `json:"Dimensions"`
	Statistic          string            `json:"Statistic"`
	Period             int               `json:"Period"`
	EvaluationPeriods  int               `json:"EvaluationPeriods"`
	DatapointsToAlarm  int               `json:"DatapointsToAlarm"`
	Threshold          float64           `json:"Threshold"`
	ComparisonOperator string            `json:"ComparisonOperator"`
	TreatMissingData   string            `json:"TreatMissingData"`
	ActionsEnabled     *bool             `json:"ActionsEnabled"`
	AlarmActions       []string          `json:"AlarmActions"`
	OKActions          []string          `json:"OKActions"`
}

type cwDatapoint struct {
	Timestamp   any      `json:"Timestamp"`
	Average     *float64 `json:"Average"`
	Sum         *float64 `json:"Sum"`
	Maximum     *float64 `json:"Maximum"`
	Minimum     *float64 `json:"Minimum"`
	SampleCount *float64 `json:"SampleCount"`
}

func (dp cwDatapoint) timestampUnix() (float64, bool) {
	switch t := dp.Timestamp.(type) {
	case float64:
		return t, true
	case int64:
		return float64(t), true
	case string:
		if ts, err := time.Parse(time.RFC3339, t); err == nil {
			return float64(ts.Unix()), true
		}
	}
	return 0, false
}

func (dp cwDatapoint) valueFor(stat string) (float64, bool) {
	switch stat {
	case "Average":
		if dp.Average != nil {
			return *dp.Average, true
		}
	case "Sum":
		if dp.Sum != nil {
			return *dp.Sum, true
		}
	case "Maximum":
		if dp.Maximum != nil {
			return *dp.Maximum, true
		}
	case "Minimum":
		if dp.Minimum != nil {
			return *dp.Minimum, true
		}
	case "SampleCount":
		if dp.SampleCount != nil {
			return *dp.SampleCount, true
		}
	}
	return 0, false
}

func isKnownStatistic(stat string) bool {
	switch stat {
	case "Average", "Sum", "Maximum", "Minimum", "SampleCount":
		return true
	default:
		return false
	}
}

func isSupportedComparisonOperator(op string) bool {
	switch op {
	case "GreaterThanThreshold", "GreaterThanOrEqualToThreshold", "LessThanThreshold", "LessThanOrEqualToThreshold":
		return true
	default:
		return false
	}
}

func compareThreshold(val float64, op string, threshold float64) bool {
	switch op {
	case "GreaterThanThreshold":
		return val > threshold
	case "GreaterThanOrEqualToThreshold":
		return val >= threshold
	case "LessThanThreshold":
		return val < threshold
	case "LessThanOrEqualToThreshold":
		return val <= threshold
	default:
		return false
	}
}

func evaluateAlarmState(alarm cwMetricAlarm, dps []cwDatapoint) (nextState string, reason string, change bool) {
	stat := alarm.Statistic
	if stat == "" {
		stat = "Average"
	}
	if !isKnownStatistic(stat) || !isSupportedComparisonOperator(alarm.ComparisonOperator) {
		return alarm.StateValue, "", false
	}
	evalPeriods := alarm.EvaluationPeriods
	if evalPeriods <= 0 {
		evalPeriods = 1
	}
	reqBreach := alarm.DatapointsToAlarm
	if reqBreach <= 0 {
		reqBreach = evalPeriods
	}
	treatMissing := strings.ToLower(strings.TrimSpace(alarm.TreatMissingData))
	if treatMissing == "" {
		treatMissing = "missing"
	}

	if len(dps) == 0 {
		switch treatMissing {
		case "breaching":
			return "ALARM", "Threshold Crossed: missing data treated as breaching.", alarm.StateValue != "ALARM"
		case "notbreaching":
			return "OK", "Threshold Crossed: missing data treated as not breaching.", alarm.StateValue != "OK"
		case "ignore":
			return alarm.StateValue, "", false
		default:
			return "INSUFFICIENT_DATA", "Insufficient Data: no datapoints in evaluation window.", alarm.StateValue != "INSUFFICIENT_DATA"
		}
	}

	// Retain state when evaluation window is partially populated and missing data is ignored.
	if len(dps) < evalPeriods && treatMissing == "ignore" {
		return alarm.StateValue, "", false
	}

	// Sort by timestamp if available and cap to the latest evalPeriods points.
	evalDps := append([]cwDatapoint(nil), dps...)
	allHaveTS := len(evalDps) > 1
	for _, dp := range evalDps {
		if _, ok := dp.timestampUnix(); !ok {
			allHaveTS = false
			break
		}
	}
	if allHaveTS {
		sort.SliceStable(evalDps, func(i, j int) bool {
			ti, _ := evalDps[i].timestampUnix()
			tj, _ := evalDps[j].timestampUnix()
			return ti < tj
		})
	}
	if len(evalDps) > evalPeriods {
		evalDps = evalDps[len(evalDps)-evalPeriods:]
	}

	breaching := 0
	for _, dp := range evalDps {
		v, ok := dp.valueFor(stat)
		if !ok {
			continue
		}
		if compareThreshold(v, alarm.ComparisonOperator, alarm.Threshold) {
			breaching++
		}
	}
	missing := evalPeriods - len(evalDps)
	if missing > 0 && treatMissing == "breaching" {
		breaching += missing
	}

	if breaching >= reqBreach {
		return "ALARM", "Threshold Crossed: datapoints breached alarm threshold.", alarm.StateValue != "ALARM"
	}
	return "OK", "Threshold Crossed: datapoints within normal range.", alarm.StateValue != "OK"
}

// EvaluateAlarmsNow evaluates all CloudWatch MetricAlarms for sid across known (account, region) pairs,
// transitioning state on change and invoking ASG scaling policies or SNS topics.
func (m *Manager) EvaluateAlarmsNow(ctx context.Context, sid string) {
	if m.gw == nil || m.callerProvider == nil {
		return
	}
	m.FlushMetrics(ctx, sid)
	now := m.now()

	for _, pair := range m.sessionAcctRegions(sid) {
		acct, reg := pair[0], pair[1]
		code, body, err := m.callMonitoringJSON(ctx, sid, acct, reg, "DescribeAlarms", map[string]any{})
		if err != nil || code >= 400 || len(body) == 0 {
			continue
		}
		var desc struct {
			MetricAlarms []cwMetricAlarm `json:"MetricAlarms"`
		}
		if json.Unmarshal(body, &desc) != nil || len(desc.MetricAlarms) == 0 {
			continue
		}

		for _, alarm := range desc.MetricAlarms {
			period := alarm.Period
			if period <= 0 {
				period = 60
			}
			evalPeriods := alarm.EvaluationPeriods
			if evalPeriods <= 0 {
				evalPeriods = 1
			}
			stat := alarm.Statistic
			if stat == "" {
				stat = "Average"
			}
			startTime := now.Add(-time.Duration(period*evalPeriods) * time.Second)
			statCode, statBody, sErr := m.callMonitoringJSON(ctx, sid, acct, reg, "GetMetricStatistics", map[string]any{
				"Namespace":  alarm.Namespace,
				"MetricName": alarm.MetricName,
				"Dimensions": alarm.Dimensions,
				"StartTime":  float64(startTime.Unix()),
				"EndTime":    float64(now.Unix()),
				"Period":     period,
				"Statistics": []string{stat},
			})
			if sErr != nil || statCode >= 400 {
				continue
			}
			var statResp struct {
				Datapoints []cwDatapoint `json:"Datapoints"`
			}
			_ = json.Unmarshal(statBody, &statResp)

			nextState, reason, changed := evaluateAlarmState(alarm, statResp.Datapoints)
			if !changed {
				continue
			}
			setCode, setBody, setErr := m.callMonitoringJSON(ctx, sid, acct, reg, "SetAlarmState", map[string]any{
				"AlarmName":   alarm.AlarmName,
				"StateValue":  nextState,
				"StateReason": reason,
			})
			if setErr != nil || setCode >= 400 {
				log.Printf("bridge alarms: SetAlarmState failed (%s/%s/%s alarm=%s status=%d): %v %s", acct, reg, sid, alarm.AlarmName, setCode, setErr, truncateBody(setBody, 256))
				continue
			}
			m.notifyStateChange(sid, acct, reg, "cloudwatch", "SetAlarmState")

			actionsEnabled := true
			if alarm.ActionsEnabled != nil {
				actionsEnabled = *alarm.ActionsEnabled
			}
			if !actionsEnabled {
				continue
			}
			var actions []string
			switch nextState {
			case "ALARM":
				actions = alarm.AlarmActions
			case "OK":
				actions = alarm.OKActions
			}
			for _, actARN := range actions {
				m.executeAlarmAction(ctx, sid, acct, reg, alarm, nextState, reason, actARN, now)
			}
		}
		m.evaluateCompositeAlarms(ctx, sid, acct, reg, desc.MetricAlarms, now)
	}
}

func (m *Manager) executeAlarmAction(ctx context.Context, sid, acct, reg string, alarm cwMetricAlarm, newState, reason, actionARN string, now time.Time) {
	switch {
	case strings.HasPrefix(actionARN, "arn:aws:autoscaling:") && strings.Contains(actionARN, ":policyName/"):
		parts := strings.Split(actionARN, ":")
		if len(parts) < 8 || parts[0] != "arn" || parts[2] != "autoscaling" {
			log.Printf("bridge alarms: invalid ASG scaling policy ARN %s", actionARN)
			return
		}
		policyReg, policyAcct := parts[3], parts[4]
		if policyAcct != acct || policyReg != reg {
			log.Printf("bridge alarms: denied cross-account/region ASG scaling policy %s from alarm in %s/%s", actionARN, acct, reg)
			return
		}
		if m.asgScaler == nil {
			log.Printf("bridge alarms: ASG scaler not configured for action %s", actionARN)
			return
		}
		if err := m.asgScaler(ctx, sid, acct, reg, actionARN, "At "+now.Format(time.RFC3339)+" alarm "+alarm.AlarmName+" entered "+newState); err != nil {
			log.Printf("bridge alarms: ASG scaling policy %s failed: %v", actionARN, err)
		}

	case strings.HasPrefix(actionARN, "arn:aws:sns:"):
		parts := strings.Split(actionARN, ":")
		if len(parts) < 6 || parts[0] != "arn" || parts[2] != "sns" {
			log.Printf("bridge alarms: invalid SNS topic ARN %s", actionARN)
			return
		}
		snsReg, snsAcct := parts[3], parts[4]
		if snsAcct != acct || snsReg != reg {
			log.Printf("bridge alarms: denied cross-account/region SNS target %s from alarm in %s/%s", actionARN, acct, reg)
			return
		}
		msgBytes, _ := json.Marshal(map[string]any{
			"AlarmName":       alarm.AlarmName,
			"AlarmArn":        alarm.AlarmArn,
			"AWSAccountId":    acct,
			"NewStateValue":   newState,
			"OldStateValue":   alarm.StateValue,
			"NewStateReason":  reason,
			"StateChangeTime": now.Format(time.RFC3339),
			"Region":          reg,
			"Trigger": map[string]any{
				"MetricName":         alarm.MetricName,
				"Namespace":          alarm.Namespace,
				"Statistic":          alarm.Statistic,
				"Period":             alarm.Period,
				"EvaluationPeriods":  alarm.EvaluationPeriods,
				"ComparisonOperator": alarm.ComparisonOperator,
				"Threshold":          alarm.Threshold,
			},
		})
		form := url.Values{}
		form.Set("Action", "Publish")
		form.Set("Version", "2010-03-31")
		form.Set("TopicArn", actionARN)
		form.Set("Subject", newState+": \""+alarm.AlarmName+"\" in "+reg)
		form.Set("Message", string(msgBytes))
		code, respBody, err := m.callGateway(ctx, sid, snsAcct, snsReg, "sns", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-www-form-urlencoded",
		}, []byte(form.Encode()))
		if err != nil || code >= 400 {
			log.Printf("bridge alarms: SNS publish to %s failed (%d): %v %s", actionARN, code, err, truncateBody(respBody, 256))
		}
	}
}
