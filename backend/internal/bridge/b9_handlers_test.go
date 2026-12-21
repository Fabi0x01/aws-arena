package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestBatch9SQSRedriveEventBridgeExtrasKinesisConsumersAndSNSDLQ(t *testing.T) {
	mgr := NewManager(Config{
		LambdaPolicyChecker: func(_ context.Context, _, _, _, _, _, _, _ string) bool { return true },
		LambdaInvoker: func(_ context.Context, _, _, _, _ string, _ []byte, _ bool) error {
			return errors.New("boom")
		},
	})
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}

	// T58: EventBridge TestEventPattern + Archive + Replay
	eb := mgr.EventBridgeExtrasHandler()
	callEB := func(op, body string) (int, string) {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		rr := httptest.NewRecorder()
		eb.HandleAWS(rr, req, &gateway.ParsedRequest{Service: "events", Operation: op, Region: "us-east-1", RawBody: []byte(body)}, caller)
		return rr.Code, rr.Body.String()
	}
	code, resp := callEB("TestEventPattern", `{"EventPattern":"{\"source\":[\"app.orders\"],\"detail\":{\"amount\":[{\"numeric\":[\">\",10]}]}}","Event":"{\"source\":\"app.orders\",\"detail\":{\"amount\":42}}"}`)
	if code != 200 || !strings.Contains(resp, `"Result":true`) {
		t.Fatalf("expected TestEventPattern true, got %d %s", code, resp)
	}
	code, resp = callEB("TestEventPattern", `{"EventPattern":"{\"source\":[\"app.orders\"]}","Event":"{\"source\":\"other\"}"}`)
	if code != 200 || !strings.Contains(resp, `"Result":false`) {
		t.Fatalf("expected TestEventPattern false, got %d %s", code, resp)
	}
	if c, r := callEB("CreateArchive", `{"ArchiveName":"orders-arc","EventSourceArn":"arn:aws:events:us-east-1:111111111111:event-bus/default"}`); c != 200 || !strings.Contains(r, "archive/orders-arc") {
		t.Fatalf("CreateArchive failed: %d %s", c, r)
	}
	if c, r := callEB("StartReplay", `{"ReplayName":"rep-1","EventSourceArn":"arn:aws:events:us-east-1:111111111111:archive/orders-arc"}`); c != 200 || !strings.Contains(r, "COMPLETED") {
		t.Fatalf("StartReplay failed: %d %s", c, r)
	}

	// T60: Kinesis Enhanced Fan-Out Consumer CRUD
	kin := mgr.KinesisConsumersHandler()
	callKin := func(op, body string) (int, string) {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		rr := httptest.NewRecorder()
		kin.HandleAWS(rr, req, &gateway.ParsedRequest{Service: "kinesis", Operation: op, Region: "us-east-1", RawBody: []byte(body)}, caller)
		return rr.Code, rr.Body.String()
	}
	code, cResp := callKin("RegisterStreamConsumer", `{"StreamARN":"arn:aws:kinesis:us-east-1:111111111111:stream/clicks","ConsumerName":"analytics"}`)
	if code != 200 || !strings.Contains(cResp, "ACTIVE") {
		t.Fatalf("RegisterStreamConsumer failed: %d %s", code, cResp)
	}
	if c, r := callKin("ListStreamConsumers", `{"StreamARN":"arn:aws:kinesis:us-east-1:111111111111:stream/clicks"}`); c != 200 || !strings.Contains(r, "analytics") {
		t.Fatalf("ListStreamConsumers failed: %d %s", c, r)
	}
	if c, _ := callKin("DeregisterStreamConsumer", `{"StreamARN":"arn:aws:kinesis:us-east-1:111111111111:stream/clicks","ConsumerName":"analytics"}`); c != 200 {
		t.Fatalf("DeregisterStreamConsumer failed: %d", c)
	}

	// T56: SQS StartMessageMoveTask / ListMessageMoveTasks / CancelMessageMoveTask
	sqsH := mgr.SQSRedriveHandler()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"SourceArn":"arn:aws:sqs:us-east-1:111111111111:dlq","DestinationArn":"arn:aws:sqs:us-east-1:111111111111:main"}`))
	rr := httptest.NewRecorder()
	sqsH.HandleAWS(rr, req, &gateway.ParsedRequest{Service: "sqs", Operation: "StartMessageMoveTask", Region: "us-east-1", RawBody: []byte(`{"SourceArn":"arn:aws:sqs:us-east-1:111111111111:dlq","DestinationArn":"arn:aws:sqs:us-east-1:111111111111:main"}`)}, caller)
	var moveRes struct {
		TaskHandle string `json:"TaskHandle"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &moveRes)
	if rr.Code != 200 || moveRes.TaskHandle == "" {
		t.Fatalf("StartMessageMoveTask failed: %d %s", rr.Code, rr.Body.String())
	}
	listReq := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{}`))
	listRR := httptest.NewRecorder()
	sqsH.HandleAWS(listRR, listReq, &gateway.ParsedRequest{Service: "sqs", Operation: "ListMessageMoveTasks", Region: "us-east-1", RawBody: []byte(`{}`)}, caller)
	if listRR.Code != 200 || !strings.Contains(listRR.Body.String(), moveRes.TaskHandle) {
		t.Fatalf("ListMessageMoveTasks failed: %d %s", listRR.Code, listRR.Body.String())
	}

	// T57: SNS MessageBody filter policy matching
	if !matchSNSFilterPolicy(`{"orderType":["priority"],"amount":[{"numeric":[">=",100]}]}`, "MessageBody", `{"orderType":"priority","amount":150}`, nil) {
		t.Fatalf("expected SNS MessageBody filter policy match")
	}
	if matchSNSFilterPolicy(`{"orderType":["priority"]}`, "MessageBody", `{"orderType":"standard"}`, nil) {
		t.Fatalf("expected SNS MessageBody filter policy NOT to match")
	}
}
