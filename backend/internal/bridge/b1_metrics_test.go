package bridge

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
)

func TestBridgeB1RealLambdaDurationAndSendMessageBatch(t *testing.T) {
	m := NewManager(Config{})
	req := httptest.NewRequest(http.MethodPost, "/2015-03-31/functions/my-fn/invocations", nil)
	m.handleMetricsPostResponse(gateway.PostResponseEvent{
		SessionID: "s1", AccountID: "111111111111", Region: "us-east-1",
		Service: "lambda", Operation: "Invoke", Request: req,
		Status: 200, Duration: 42 * time.Millisecond,
	})
	m.handleMetricsPostResponse(gateway.PostResponseEvent{
		SessionID: "s1", AccountID: "111111111111", Region: "us-east-1",
		Service: "sqs", Operation: "SendMessageBatch",
		ReqBody: []byte(`{"QueueUrl":"http://127.0.0.1:4566/111111111111/jobs","Entries":[{"Id":"1","MessageBody":"a"},{"Id":"2","MessageBody":"b"},{"Id":"3","MessageBody":"c"}]}`),
		Status:  200,
	})

	m.mu.Lock()
	defer m.mu.Unlock()
	lPts := m.metricsBuf[metricBufKey("s1", "111111111111", "us-east-1", "AWS/Lambda")]
	var gotDur float64
	for _, p := range lPts {
		if p.MetricName == "Duration" {
			gotDur = p.Value
		}
	}
	if gotDur < 41.0 || gotDur > 43.0 {
		t.Fatalf("expected real ~42ms Lambda Duration metric, got %v", gotDur)
	}
	sPts := m.metricsBuf[metricBufKey("s1", "111111111111", "us-east-1", "AWS/SQS")]
	if len(sPts) != 1 || sPts[0].Value != 3 {
		t.Fatalf("expected SendMessageBatch metric count=3, got %+v", sPts)
	}
}
