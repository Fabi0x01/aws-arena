package lambda

import (
	"context"
	"encoding/base64"
	"sync"
	"testing"
	"time"
)

func TestLambdaB1ShipDecodedLogs(t *testing.T) {
	var mu sync.Mutex
	var got string
	done := make(chan struct{}, 1)
	svc := &Service{
		logSink: func(_ context.Context, _, _, _, _, msg string) {
			mu.Lock()
			got = msg
			mu.Unlock()
			select {
			case done <- struct{}{}:
			default:
			}
		},
	}
	p := &Poller{svc: svc}
	raw := "hello from sqs lambda"
	b64 := base64.StdEncoding.EncodeToString([]byte(raw))
	p.shipDecodedLogs("sess-l1", FunctionConfig{AccountID: "111111111111", Region: "us-east-1", FunctionName: "fn-sqs"}, b64)

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for logSink")
	}
	mu.Lock()
	defer mu.Unlock()
	if got != raw {
		t.Fatalf("expected decoded log %q, got %q", raw, got)
	}
}
