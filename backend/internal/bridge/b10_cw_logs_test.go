package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestB10CompositeAlarmAndLogsInsights(t *testing.T) {
	var publishedTopic string
	env := newBridgeTestEnv(t, map[string]gateway.ServiceHandler{
		"monitoring": funcServiceHandler(func(w http.ResponseWriter, _ *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
			switch p.Operation {
			case "DescribeAlarms":
				w.Header().Set("Content-Type", "application/x-amz-json-1.0")
				_, _ = w.Write([]byte(`{"MetricAlarms":[{"AlarmName":"cpu-high","StateValue":"ALARM"},{"AlarmName":"mem-high","StateValue":"ALARM"}]}`))
				return true
			case "GetMetricStatistics":
				w.Header().Set("Content-Type", "application/x-amz-json-1.0")
				_, _ = w.Write([]byte(`{"Datapoints":[]}`))
				return true
			case "SetAlarmState":
				w.Header().Set("Content-Type", "application/x-amz-json-1.0")
				_, _ = w.Write([]byte(`{}`))
				return true
			}
			return false
		}),
		"sns": funcServiceHandler(func(w http.ResponseWriter, r *http.Request, _ *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
			_ = r.ParseForm()
			publishedTopic = r.FormValue("TopicArn")
			w.WriteHeader(http.StatusOK)
			return true
		}),
		"logs": funcServiceHandler(func(w http.ResponseWriter, _ *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
			if p.Operation == "FilterLogEvents" {
				w.Header().Set("Content-Type", "application/x-amz-json-1.1")
				_, _ = w.Write([]byte(`{"events":[
					{"timestamp":1700000001000,"message":"INFO started","logStreamName":"s1"},
					{"timestamp":1700000002000,"message":"ERROR boom 1","logStreamName":"s1"},
					{"timestamp":1700000003000,"message":"ERROR boom 2","logStreamName":"s2"}
				]}`))
				return true
			}
			return false
		}),
	})

	mgr := NewManager(Config{
		Gateway:        env.gw,
		CallerProvider: func(string) *sts.CallerIdentity { return env.caller },
		AccountRegions: func(string) []string { return []string{env.reg} },
		Now:            func() time.Time { return time.Unix(1700000010, 0).UTC() },
	})

	// PutCompositeAlarm
	cwH := mgr.CloudWatchCompositeHandler()
	putBody, _ := json.Marshal(map[string]any{
		"AlarmName":    "all-hot",
		"AlarmRule":    `ALARM("cpu-high") AND ALARM("mem-high")`,
		"AlarmActions": []string{"arn:aws:sns:us-east-1:111111111111:alerts"},
	})
	rr := httptest.NewRecorder()
	if !cwH.HandleAWS(rr, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(putBody)), &gateway.ParsedRequest{
		Service: "monitoring", Operation: "PutCompositeAlarm", Region: env.reg, RawBody: putBody,
	}, env.caller) || rr.Code != 200 {
		t.Fatalf("PutCompositeAlarm failed: %d %s", rr.Code, rr.Body.String())
	}

	// EvaluateAlarmsNow transitions composite alarm OK -> ALARM and notifies SNS.
	mgr.EvaluateAlarmsNow(context.Background(), env.sid)
	if publishedTopic != "arn:aws:sns:us-east-1:111111111111:alerts" {
		t.Fatalf("expected composite alarm SNS action fired, got %q", publishedTopic)
	}

	// DescribeAlarms with AlarmTypes=["CompositeAlarm"] returns ALARM state.
	descBody, _ := json.Marshal(map[string]any{"AlarmTypes": []string{"CompositeAlarm"}})
	dRR := httptest.NewRecorder()
	if !cwH.HandleAWS(dRR, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(descBody)), &gateway.ParsedRequest{
		Service: "monitoring", Operation: "DescribeAlarms", Region: env.reg, RawBody: descBody,
	}, env.caller) || !strings.Contains(dRR.Body.String(), `"StateValue":"ALARM"`) {
		t.Fatalf("DescribeAlarms composite unexpected: %d %s", dRR.Code, dRR.Body.String())
	}
	// Standard DescribeAlarms MUST return false to fall through to Floci.
	if cwH.HandleAWS(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil), &gateway.ParsedRequest{
		Service: "monitoring", Operation: "DescribeAlarms", Region: env.reg, RawBody: []byte(`{}`),
	}, env.caller) {
		t.Fatalf("expected standard DescribeAlarms to fall through")
	}

	// Logs Insights StartQuery / GetQueryResults
	liH := mgr.LogsInsightsHandler()
	sqBody, _ := json.Marshal(map[string]any{
		"logGroupName": "/aws/lambda/demo",
		"queryString":  `fields @timestamp, @message | filter @message like /ERROR/ | limit 5`,
	})
	sqRR := httptest.NewRecorder()
	if !liH.HandleAWS(sqRR, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(sqBody)), &gateway.ParsedRequest{
		Service: "logs", Operation: "StartQuery", Region: env.reg, RawBody: sqBody,
	}, env.caller) || sqRR.Code != 200 {
		t.Fatalf("StartQuery failed: %d %s", sqRR.Code, sqRR.Body.String())
	}
	var sqResp struct {
		QueryID string `json:"queryId"`
	}
	_ = json.Unmarshal(sqRR.Body.Bytes(), &sqResp)
	qrBody, _ := json.Marshal(map[string]any{"queryId": sqResp.QueryID})
	qrRR := httptest.NewRecorder()
	if !liH.HandleAWS(qrRR, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(qrBody)), &gateway.ParsedRequest{
		Service: "logs", Operation: "GetQueryResults", Region: env.reg, RawBody: qrBody,
	}, env.caller) || !strings.Contains(qrRR.Body.String(), "ERROR boom 1") || !strings.Contains(qrRR.Body.String(), `"recordsMatched":2`) {
		t.Fatalf("GetQueryResults unexpected: %d %s", qrRR.Code, qrRR.Body.String())
	}
}
