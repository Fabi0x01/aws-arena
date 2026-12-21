package sfn

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func newTestSFN(t *testing.T) (*Service, *sts.CallerIdentity) {
	t.Helper()
	st, err := db.Open(filepath.Join(t.TempDir(), "sfn.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := NewService(st, nil, nil, nil, nil)
	caller := &sts.CallerIdentity{
		SessionID:    "s1",
		AccountID:    "111111111111",
		PrincipalARN: "arn:aws:iam::111111111111:role/ArenaAdmin",
	}
	return svc, caller
}

func callSFN(t *testing.T, svc *Service, caller *sts.CallerIdentity, op string, payload any) (int, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw))
	rr := httptest.NewRecorder()
	ok := svc.HandleAWS(rr, req, &gateway.ParsedRequest{
		Service:   "states",
		Operation: op,
		Region:    "us-east-1",
		RawBody:   raw,
	}, caller)
	if !ok {
		t.Fatalf("HandleAWS returned false for %s", op)
	}
	var out map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	return rr.Code, out
}

func TestSFNPassChoiceParallelMapIntrinsics(t *testing.T) {
	svc, caller := newTestSFN(t)

	def := `{
		"StartAt": "Prepare",
		"States": {
			"Prepare": {
				"Type": "Pass",
				"Parameters": {
					"greeting.$": "States.Format('hello {}', $.name)",
					"items.$": "$.items",
					"count.$": "States.ArrayLength($.items)",
					"sum.$": "States.MathAdd(2, 3)"
				},
				"Next": "CheckCount"
			},
			"CheckCount": {
				"Type": "Choice",
				"Choices": [
					{
						"And": [
							{"Variable": "$.count", "NumericGreaterThan": 1},
							{"Variable": "$.greeting", "StringMatches": "hello *"}
						],
						"Next": "FanOut"
					}
				],
				"Default": "TooSmall"
			},
			"TooSmall": {"Type": "Fail", "Error": "SmallInput", "Cause": "need >1 item"},
			"FanOut": {
				"Type": "Parallel",
				"Branches": [
					{
						"StartAt": "MapItems",
						"States": {
							"MapItems": {
								"Type": "Map",
								"ItemsPath": "$.items",
								"MaxConcurrency": 2,
								"ItemProcessor": {
									"StartAt": "Echo",
									"States": {
										"Echo": {
											"Type": "Pass",
											"Parameters": {"val.$": "$"},
											"End": true
										}
									}
								},
								"End": true
							}
						}
					},
					{
						"StartAt": "Meta",
						"States": {
							"Meta": {
								"Type": "Pass",
								"Parameters": {"msg.$": "$.greeting", "total.$": "$.sum"},
								"End": true
							}
						}
					}
				],
				"End": true
			}
		}
	}`

	code, sm := callSFN(t, svc, caller, "CreateStateMachine", map[string]any{
		"name":       "workflow-1",
		"definition": def,
		"roleArn":    "arn:aws:iam::111111111111:role/SFNRole",
		"tags":       []map[string]string{{"key": "env", "value": "test"}},
	})
	if code != 200 {
		t.Fatalf("CreateStateMachine failed: %d %v", code, sm)
	}
	smARN := sm["stateMachineArn"].(string)

	code, ex := callSFN(t, svc, caller, "StartSyncExecution", map[string]any{
		"stateMachineArn": smARN,
		"input":           `{"name":"world","items":["a","b","c"]}`,
	})
	if code != 200 || ex["status"] != "SUCCEEDED" {
		t.Fatalf("StartSyncExecution failed: %d %v", code, ex)
	}
	outStr := ex["output"].(string)
	if !strings.Contains(outStr, "hello world") || !strings.Contains(outStr, `"val":"b"`) || !strings.Contains(outStr, `"total":5`) {
		t.Fatalf("unexpected output: %s", outStr)
	}

	// Verify execution history
	code, hist := callSFN(t, svc, caller, "GetExecutionHistory", map[string]any{"executionArn": ex["executionArn"]})
	if code != 200 {
		t.Fatalf("GetExecutionHistory failed: %d %v", code, hist)
	}
	events := hist["events"].([]any)
	if len(events) < 4 {
		t.Fatalf("expected >=4 history events, got %d", len(events))
	}

	// Verify Tags
	code, tags := callSFN(t, svc, caller, "ListTagsForResource", map[string]any{"resourceArn": smARN})
	if code != 200 || len(tags["tags"].([]any)) != 1 {
		t.Fatalf("unexpected tags: %d %v", code, tags)
	}
}

func TestSFNLambdaRetryCatchAndTaskToken(t *testing.T) {
	svc, caller := newTestSFN(t)
	var attempts atomic.Int32
	svc.SetLambdaInvokerSync(func(_ context.Context, _, _, _, fn string, payload []byte) ([]byte, error) {
		if fn == "flaky" {
			if attempts.Add(1) < 2 {
				return nil, errors.New("boom")
			}
			return []byte(`{"ok":true}`), nil
		}
		if fn == "always-fail" {
			return nil, errors.New("permanent")
		}
		return []byte(`{"sent":true}`), nil
	})

	def := `{
		"StartAt": "RetryStep",
		"States": {
			"RetryStep": {
				"Type": "Task",
				"Resource": "arn:aws:states:::lambda:invoke",
				"Parameters": {"FunctionName": "flaky", "Payload": {"x": 1}},
				"Retry": [{"ErrorEquals": ["States.ALL"], "IntervalSeconds": 0.01, "MaxAttempts": 2}],
				"ResultPath": "$.flaky",
				"Next": "CatchStep"
			},
			"CatchStep": {
				"Type": "Task",
				"Resource": "arn:aws:lambda:us-east-1:111111111111:function:always-fail",
				"Catch": [{"ErrorEquals": ["States.ALL"], "ResultPath": "$.err", "Next": "Done"}],
				"End": true
			},
			"Done": {"Type": "Succeed"}
		}
	}`
	_, sm := callSFN(t, svc, caller, "CreateStateMachine", map[string]any{
		"name": "retry-catch", "definition": def, "roleArn": "arn:aws:iam::111111111111:role/r",
	})
	_, ex := callSFN(t, svc, caller, "StartSyncExecution", map[string]any{
		"stateMachineArn": sm["stateMachineArn"], "input": `{}`,
	})
	if ex["status"] != "SUCCEEDED" {
		t.Fatalf("expected SUCCEEDED, got %v", ex)
	}
	if attempts.Load() != 2 {
		t.Fatalf("expected 2 attempts on flaky, got %d", attempts.Load())
	}
	if !strings.Contains(ex["output"].(string), `"permanent"`) {
		t.Fatalf("expected caught error in output, got %s", ex["output"].(string))
	}

	// Test .waitForTaskToken callback
	tokenCh := make(chan string, 1)
	svc.SetLambdaInvokerSync(func(_ context.Context, _, _, _, fn string, payload []byte) ([]byte, error) {
		var m map[string]any
		_ = json.Unmarshal(payload, &m)
		if tok, ok := m["token"].(string); ok {
			tokenCh <- tok
		}
		return []byte(`{}`), nil
	})
	cbDef := `{
		"StartAt": "WaitCallback",
		"States": {
			"WaitCallback": {
				"Type": "Task",
				"Resource": "arn:aws:states:::lambda:invoke.waitForTaskToken",
				"Parameters": {"FunctionName": "starter", "Payload": {"token.$": "$$.Task.Token"}},
				"End": true
			}
		}
	}`
	_, cbSM := callSFN(t, svc, caller, "CreateStateMachine", map[string]any{
		"name": "cb", "definition": cbDef, "roleArn": "arn:aws:iam::111111111111:role/r",
	})
	_, start := callSFN(t, svc, caller, "StartExecution", map[string]any{
		"stateMachineArn": cbSM["stateMachineArn"], "input": `{}`,
	})
	execARN := start["executionArn"].(string)

	var tok string
	select {
	case tok = <-tokenCh:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for task token")
	}
	code, _ := callSFN(t, svc, caller, "SendTaskSuccess", map[string]any{
		"taskToken": tok,
		"output":    `{"approved":true}`,
	})
	if code != 200 {
		t.Fatalf("SendTaskSuccess failed: %d", code)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_, d := callSFN(t, svc, caller, "DescribeExecution", map[string]any{"executionArn": execARN})
		if d["status"] == "SUCCEEDED" {
			if !strings.Contains(d["output"].(string), `"approved":true`) {
				t.Fatalf("unexpected callback output: %v", d["output"])
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("callback execution did not reach SUCCEEDED")
}

func TestSFNResultSelector(t *testing.T) {
	svc, caller := newTestSFN(t)
	svc.SetLambdaInvokerSync(func(_ context.Context, _, _, _, _ string, _ []byte) ([]byte, error) {
		return []byte(`{"orderId":"ord-99","total":42,"internal":"secret"}`), nil
	})
	def := `{
		"StartAt": "FetchOrder",
		"States": {
			"FetchOrder": {
				"Type": "Task",
				"Resource": "arn:aws:lambda:us-east-1:111111111111:function:fetch",
				"ResultSelector": {
					"id.$": "$.orderId",
					"summary.$": "States.Format('total={}', $.total)"
				},
				"ResultPath": "$.selected",
				"End": true
			}
		}
	}`
	_, sm := callSFN(t, svc, caller, "CreateStateMachine", map[string]any{
		"name": "result-selector", "definition": def, "roleArn": "arn:aws:iam::111111111111:role/r",
	})
	_, ex := callSFN(t, svc, caller, "StartSyncExecution", map[string]any{
		"stateMachineArn": sm["stateMachineArn"], "input": `{"user":"alice"}`,
	})
	if ex["status"] != "SUCCEEDED" {
		t.Fatalf("expected SUCCEEDED, got %v", ex)
	}
	out := ex["output"].(string)
	if !strings.Contains(out, `"id":"ord-99"`) || !strings.Contains(out, `"summary":"total=42"`) || strings.Contains(out, "secret") {
		t.Fatalf("unexpected ResultSelector output: %s", out)
	}
}
