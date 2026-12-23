package bridge

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fxamacker/cbor/v2"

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

func TestLogsSubscriptionMetricFiltersAndCBORCompositeAlarm(t *testing.T) {
	var (
		mu             sync.Mutex
		metricPutCount int
		lambdaFn       string
		lambdaPayload  []byte
	)
	lambdaCh := make(chan struct{}, 1)
	env := newBridgeTestEnv(t, map[string]gateway.ServiceHandler{
		"monitoring": funcServiceHandler(func(w http.ResponseWriter, _ *http.Request, p *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
			if p.Operation == "PutMetricData" {
				mu.Lock()
				metricPutCount++
				mu.Unlock()
				w.WriteHeader(http.StatusOK)
				return true
			}
			return false
		}),
	})

	mgr := NewManager(Config{
		Gateway:        env.gw,
		CallerProvider: func(string) *sts.CallerIdentity { return env.caller },
		AccountRegions: func(string) []string { return []string{env.reg} },
		LambdaInvoker: func(_ context.Context, _, _, _, fnName string, payload []byte, async bool) error {
			mu.Lock()
			lambdaFn = fnName
			lambdaPayload = append([]byte(nil), payload...)
			mu.Unlock()
			select {
			case lambdaCh <- struct{}{}:
			default:
			}
			return nil
		},
		Now: func() time.Time { return time.Unix(1700000010, 0).UTC() },
	})
	mgr.StartSession(env.sid)
	defer mgr.StopSession(env.sid)

	liH := mgr.LogsInsightsHandler()
	subBody, _ := json.Marshal(map[string]any{
		"logGroupName":   "/aws/app/api",
		"filterName":     "errors-to-lambda",
		"filterPattern":  "ERROR",
		"destinationArn": "arn:aws:lambda:us-east-1:111111111111:function:log-sink",
	})
	subRR := httptest.NewRecorder()
	if !liH.HandleAWS(subRR, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(subBody)), &gateway.ParsedRequest{
		Service: "logs", Operation: "PutSubscriptionFilter", Region: env.reg, RawBody: subBody,
	}, env.caller) || subRR.Code != http.StatusOK {
		t.Fatalf("PutSubscriptionFilter failed: %d %s", subRR.Code, subRR.Body.String())
	}

	dsBody, _ := json.Marshal(map[string]any{"logGroupName": "/aws/app/api"})
	dsRR := httptest.NewRecorder()
	if !liH.HandleAWS(dsRR, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(dsBody)), &gateway.ParsedRequest{
		Service: "logs", Operation: "DescribeSubscriptionFilters", Region: env.reg, RawBody: dsBody,
	}, env.caller) || !strings.Contains(dsRR.Body.String(), "errors-to-lambda") {
		t.Fatalf("DescribeSubscriptionFilters unexpected: %d %s", dsRR.Code, dsRR.Body.String())
	}

	mfBody, _ := json.Marshal(map[string]any{
		"logGroupName":  "/aws/app/api",
		"filterName":    "error-count",
		"filterPattern": "ERROR",
		"metricTransformations": []map[string]any{{
			"metricName":      "ErrorCount",
			"metricNamespace": "Custom/App",
			"metricValue":     "1",
		}},
	})
	mfRR := httptest.NewRecorder()
	if !liH.HandleAWS(mfRR, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(mfBody)), &gateway.ParsedRequest{
		Service: "logs", Operation: "PutMetricFilter", Region: env.reg, RawBody: mfBody,
	}, env.caller) || mfRR.Code != http.StatusOK {
		t.Fatalf("PutMetricFilter failed: %d %s", mfRR.Code, mfRR.Body.String())
	}

	dmRR := httptest.NewRecorder()
	if !liH.HandleAWS(dmRR, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(dsBody)), &gateway.ParsedRequest{
		Service: "logs", Operation: "DescribeMetricFilters", Region: env.reg, RawBody: dsBody,
	}, env.caller) || !strings.Contains(dmRR.Body.String(), "error-count") {
		t.Fatalf("DescribeMetricFilters unexpected: %d %s", dmRR.Code, dmRR.Body.String())
	}

	// PutLogEvents must dispatch filters asynchronously AND return false to fall through to Floci.
	putLogsBody, _ := json.Marshal(map[string]any{
		"logGroupName":  "/aws/app/api",
		"logStreamName": "stream-1",
		"logEvents": []map[string]any{
			{"timestamp": 1700000001000, "message": "INFO ok"},
			{"timestamp": 1700000002000, "message": "ERROR database down"},
		},
	})
	if liH.HandleAWS(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(putLogsBody)), &gateway.ParsedRequest{
		Service: "logs", Operation: "PutLogEvents", Region: env.reg, RawBody: putLogsBody,
	}, env.caller) {
		t.Fatal("expected PutLogEvents to return false for Floci fall-through")
	}

	select {
	case <-lambdaCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for subscription filter Lambda dispatch")
	}
	mu.Lock()
	gotFn, gotPayload, gotMetrics := lambdaFn, lambdaPayload, metricPutCount
	mu.Unlock()
	if gotFn != "log-sink" {
		t.Fatalf("expected Lambda target log-sink, got %q", gotFn)
	}
	var envPayload struct {
		AWSLogs struct {
			Data string `json:"data"`
		} `json:"awslogs"`
	}
	if err := json.Unmarshal(gotPayload, &envPayload); err != nil || envPayload.AWSLogs.Data == "" {
		t.Fatalf("expected awslogs.data envelope, got %s err=%v", gotPayload, err)
	}
	gzBytes, err := base64.StdEncoding.DecodeString(envPayload.AWSLogs.Data)
	if err != nil {
		t.Fatalf("invalid base64 awslogs.data: %v", err)
	}
	gzr, err := gzip.NewReader(bytes.NewReader(gzBytes))
	if err != nil {
		t.Fatalf("invalid gzip awslogs.data: %v", err)
	}
	unzipped, _ := io.ReadAll(gzr)
	_ = gzr.Close()
	if !strings.Contains(string(unzipped), "ERROR database down") || strings.Contains(string(unzipped), "INFO ok") {
		t.Fatalf("unexpected decoded subscription payload: %s", unzipped)
	}
	if gotMetrics == 0 {
		t.Fatal("expected metric filter PutMetricData call")
	}

	// CloudWatch PutCompositeAlarm CBOR RPC-v2 round-trip.
	cwH := mgr.CloudWatchCompositeHandler()
	cborReq, err := cbor.Marshal(map[string]any{
		"AlarmName": "cbor-comp",
		"AlarmRule": `ALARM("a") OR ALARM("b")`,
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(cborReq))
	req.Header.Set("Content-Type", "application/cbor")
	req.Header.Set("Smithy-Protocol", "rpc-v2-cbor")
	cborRR := httptest.NewRecorder()
	if !cwH.HandleAWS(cborRR, req, &gateway.ParsedRequest{
		Service: "monitoring", Operation: "PutCompositeAlarm", Protocol: "rpc-v2-cbor", Region: env.reg, RawBody: cborReq,
	}, env.caller) {
		t.Fatal("expected CBOR PutCompositeAlarm handled")
	}
	if cborRR.Code != http.StatusOK || cborRR.Header().Get("Content-Type") != "application/cbor" || cborRR.Header().Get("Smithy-Protocol") != "rpc-v2-cbor" {
		t.Fatalf("unexpected CBOR response code=%d ct=%q sp=%q", cborRR.Code, cborRR.Header().Get("Content-Type"), cborRR.Header().Get("Smithy-Protocol"))
	}
	var cborOut map[string]any
	if err := cbor.Unmarshal(cborRR.Body.Bytes(), &cborOut); err != nil {
		t.Fatalf("failed to decode CBOR response: %v", err)
	}
}
