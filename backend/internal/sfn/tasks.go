package sfn

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func (s *Service) resolveTaskCaller(ctx context.Context, sm *StateMachine) *sts.CallerIdentity {
	if s.callerProvider == nil {
		return nil
	}
	caller := s.callerProvider(sm.SessionID)
	if caller == nil {
		return nil
	}
	if sm.AccountID != "" && sm.AccountID != caller.AccountID && s.assumeAccountCaller != nil {
		if assumed, err := s.assumeAccountCaller(ctx, sm.SessionID, sm.AccountID); err == nil && assumed != nil {
			caller = assumed
		}
	}
	if sm.RoleArn != "" && s.stsSvc != nil {
		if assumed, err := s.stsSvc.AssumeRoleInternal(ctx, caller, sm.RoleArn, "sfn-"+sm.Name, "", "", 900); err == nil && assumed != nil {
			return assumed
		}
	}
	return caller
}

func (s *Service) callGW(ctx context.Context, caller *sts.CallerIdentity, reg, svc, method, path string, headers map[string]string, body []byte) (int, []byte, error) {
	if s.gw == nil || caller == nil {
		return 0, nil, fmt.Errorf("gateway or caller not configured")
	}
	req, err := http.NewRequestWithContext(ctx, method, path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if strings.HasPrefix(caller.AccessKeyID, "ASIA") && caller.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", caller.SessionToken)
	}
	gateway.SignRequestV4(req, body, caller.AccessKeyID, caller.SecretAccessKey, reg, svc, time.Now().UTC())
	rr := httptest.NewRecorder()
	s.gw.ServeHTTP(rr, req)
	return rr.Code, rr.Body.Bytes(), nil
}

func (s *Service) runTask(ctx context.Context, sm *StateMachine, resource string, input any, taskToken string) (any, error) {
	if taskToken != "" {
		ch := s.registerTaskToken(taskToken)
		defer s.removeTaskToken(taskToken)

		baseRes := strings.TrimSuffix(resource, ".waitForTaskToken")
		if _, err := s.dispatchTaskResource(ctx, sm, baseRes, input); err != nil {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, &aslError{Code: "States.Timeout", Cause: ctx.Err().Error()}
		case res := <-ch:
			if res.err != nil {
				return nil, res.err
			}
			return res.output, nil
		}
	}
	return s.dispatchTaskResource(ctx, sm, resource, input)
}

func (s *Service) dispatchTaskResource(ctx context.Context, sm *StateMachine, resource string, input any) (any, error) {
	caller := s.resolveTaskCaller(ctx, sm)
	inputMap, _ := input.(map[string]any)

	// Direct Lambda ARN.
	if strings.HasPrefix(resource, "arn:aws:lambda:") {
		parts := strings.Split(resource, ":")
		if len(parts) < 7 {
			return nil, &aslError{Code: "States.Runtime", Cause: "invalid Lambda ARN"}
		}
		fnReg, fnAcct, fnName := parts[3], parts[4], parts[6]
		payload, _ := json.Marshal(input)
		var out []byte
		var err error
		if s.lambdaInvokerSync != nil {
			out, err = s.lambdaInvokerSync(ctx, sm.SessionID, fnAcct, fnReg, fnName, payload)
		} else {
			var code int
			code, out, err = s.callGW(ctx, caller, fnReg, "lambda", http.MethodPost, "/2015-03-31/functions/"+url.PathEscape(fnName)+"/invocations", map[string]string{
				"Content-Type": "application/json",
			}, payload)
			if err == nil && code >= 400 {
				err = fmt.Errorf("HTTP %d: %s", code, string(out))
			}
		}
		if err != nil {
			return nil, &aslError{Code: "Lambda.ServiceException", Cause: err.Error()}
		}
		var decoded any
		if json.Unmarshal(out, &decoded) == nil {
			return decoded, nil
		}
		return string(out), nil
	}

	switch resource {
	case "arn:aws:states:::lambda:invoke":
		fnName, _ := inputMap["FunctionName"].(string)
		if fnName == "" {
			return nil, &aslError{Code: "States.Runtime", Cause: "lambda:invoke missing FunctionName"}
		}
		fnReg, fnAcct := sm.Region, sm.AccountID
		if strings.HasPrefix(fnName, "arn:aws:lambda:") {
			parts := strings.Split(fnName, ":")
			if len(parts) >= 7 {
				fnReg, fnAcct, fnName = parts[3], parts[4], parts[6]
			}
		}
		var payload []byte
		if p, exists := inputMap["Payload"]; exists {
			payload, _ = json.Marshal(p)
		} else {
			payload, _ = json.Marshal(input)
		}
		var out []byte
		var err error
		if s.lambdaInvokerSync != nil {
			out, err = s.lambdaInvokerSync(ctx, sm.SessionID, fnAcct, fnReg, fnName, payload)
		} else {
			var code int
			code, out, err = s.callGW(ctx, caller, fnReg, "lambda", http.MethodPost, "/2015-03-31/functions/"+url.PathEscape(fnName)+"/invocations", map[string]string{
				"Content-Type": "application/json",
			}, payload)
			if err == nil && code >= 400 {
				err = fmt.Errorf("HTTP %d: %s", code, string(out))
			}
		}
		if err != nil {
			return nil, &aslError{Code: "Lambda.ServiceException", Cause: err.Error()}
		}
		var decoded any = string(out)
		var tmp any
		if json.Unmarshal(out, &tmp) == nil {
			decoded = tmp
		}
		return map[string]any{
			"ExecutedVersion": "$LATEST",
			"Payload":         decoded,
			"StatusCode":      200,
		}, nil

	case "arn:aws:states:::dynamodb:putItem",
		"arn:aws:states:::dynamodb:getItem",
		"arn:aws:states:::dynamodb:updateItem",
		"arn:aws:states:::dynamodb:deleteItem":
		op := strings.TrimPrefix(resource, "arn:aws:states:::dynamodb:")
		op = strings.ToUpper(op[:1]) + op[1:]
		raw, _ := json.Marshal(input)
		code, body, err := s.callGW(ctx, caller, sm.Region, "dynamodb", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.0",
			"X-Amz-Target": "DynamoDB_20120810." + op,
		}, raw)
		if err != nil || code >= 400 {
			return nil, &aslError{Code: "DynamoDB.ServiceException", Cause: fmt.Sprintf("code=%d err=%v body=%s", code, err, string(body))}
		}
		var out any
		_ = json.Unmarshal(body, &out)
		return out, nil

	case "arn:aws:states:::sqs:sendMessage":
		raw, _ := json.Marshal(input)
		code, body, err := s.callGW(ctx, caller, sm.Region, "sqs", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.0",
			"X-Amz-Target": "AmazonSQS.SendMessage",
		}, raw)
		if err != nil || code >= 400 {
			return nil, &aslError{Code: "SQS.ServiceException", Cause: fmt.Sprintf("code=%d err=%v body=%s", code, err, string(body))}
		}
		var out any
		_ = json.Unmarshal(body, &out)
		return out, nil

	case "arn:aws:states:::sns:publish":
		topicARN, _ := inputMap["TopicArn"].(string)
		msg, _ := inputMap["Message"].(string)
		subj, _ := inputMap["Subject"].(string)
		form := url.Values{"Action": {"Publish"}, "TopicArn": {topicARN}, "Message": {msg}}
		if subj != "" {
			form.Set("Subject", subj)
		}
		code, body, err := s.callGW(ctx, caller, sm.Region, "sns", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-www-form-urlencoded",
		}, []byte(form.Encode()))
		if err != nil || code >= 400 {
			return nil, &aslError{Code: "SNS.ServiceException", Cause: fmt.Sprintf("code=%d err=%v body=%s", code, err, string(body))}
		}
		return map[string]any{"Response": string(body)}, nil

	case "arn:aws:states:::events:putEvents":
		raw, _ := json.Marshal(input)
		code, body, err := s.callGW(ctx, caller, sm.Region, "events", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.1",
			"X-Amz-Target": "AWSEvents.PutEvents",
		}, raw)
		if err != nil || code >= 400 {
			return nil, &aslError{Code: "Events.ServiceException", Cause: fmt.Sprintf("code=%d err=%v body=%s", code, err, string(body))}
		}
		var out any
		_ = json.Unmarshal(body, &out)
		return out, nil

	case "arn:aws:states:::ecs:runTask", "arn:aws:states:::ecs:runTask.sync":
		raw, _ := json.Marshal(input)
		code, body, err := s.callGW(ctx, caller, sm.Region, "ecs", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.1",
			"X-Amz-Target": "AmazonEC2ContainerServiceV20141113.RunTask",
		}, raw)
		if err != nil || code >= 400 {
			return nil, &aslError{Code: "ECS.ServiceException", Cause: fmt.Sprintf("code=%d err=%v body=%s", code, err, string(body))}
		}
		var out map[string]any
		_ = json.Unmarshal(body, &out)
		if strings.HasSuffix(resource, ".sync") {
			cluster, _ := inputMap["cluster"].(string)
			if tasks, ok := out["tasks"].([]any); ok && len(tasks) > 0 {
				var arns []string
				for _, t := range tasks {
					if tm, ok := t.(map[string]any); ok {
						if a, ok := tm["taskArn"].(string); ok && a != "" {
							arns = append(arns, a)
						}
					}
				}
				for len(arns) > 0 {
					select {
					case <-ctx.Done():
						return nil, &aslError{Code: "States.Timeout", Cause: ctx.Err().Error()}
					case <-time.After(500 * time.Millisecond):
					}
					dReq, _ := json.Marshal(map[string]any{"cluster": cluster, "tasks": arns})
					dc, db, derr := s.callGW(ctx, caller, sm.Region, "ecs", http.MethodPost, "/", map[string]string{
						"Content-Type": "application/x-amz-json-1.1",
						"X-Amz-Target": "AmazonEC2ContainerServiceV20141113.DescribeTasks",
					}, dReq)
					if derr != nil || dc >= 400 {
						break
					}
					var dr struct {
						Tasks []map[string]any `json:"tasks"`
					}
					if json.Unmarshal(db, &dr) != nil {
						break
					}
					allStopped := true
					for _, dt := range dr.Tasks {
						if st, _ := dt["lastStatus"].(string); st != "STOPPED" {
							allStopped = false
							break
						}
					}
					if allStopped {
						out["tasks"] = dr.Tasks
						break
					}
				}
			}
		}
		return out, nil

	case "arn:aws:states:::states:startExecution", "arn:aws:states:::states:startExecution.sync":
		childARN, _ := inputMap["StateMachineArn"].(string)
		if childARN == "" {
			childARN, _ = inputMap["stateMachineArn"].(string)
		}
		childName, _ := inputMap["Name"].(string)
		childInput := "{}"
		if rawIn, ok := inputMap["Input"]; ok {
			if sIn, ok := rawIn.(string); ok {
				childInput = sIn
			} else {
				b, _ := json.Marshal(rawIn)
				childInput = string(b)
			}
		}
		syncMode := strings.HasSuffix(resource, ".sync")
		ex, err := s.startExecutionInternal(ctx, sm.SessionID, sm.AccountID, sm.Region, childARN, childName, childInput, syncMode)
		if err != nil {
			return nil, &aslError{Code: "StepFunctions.ExecutionDoesNotExist", Cause: err.Error()}
		}
		if syncMode && ex.Status != "SUCCEEDED" {
			return nil, &aslError{Code: ex.Error, Cause: ex.Cause}
		}
		return map[string]any{
			"ExecutionArn": ex.ExecutionArn,
			"StartDate":    ex.StartDate,
			"Output":       ex.Output,
			"Status":       ex.Status,
		}, nil
	}

	if strings.HasPrefix(resource, "arn:aws:states:::aws-sdk:") {
		rest := strings.TrimPrefix(resource, "arn:aws:states:::aws-sdk:")
		svc, op, ok := strings.Cut(rest, ":")
		if !ok || svc == "" || op == "" {
			return nil, &aslError{Code: "States.Runtime", Cause: "invalid aws-sdk integration resource"}
		}
		capOp := strings.ToUpper(op[:1]) + op[1:]
		raw, _ := json.Marshal(input)
		var target string
		ct := "application/x-amz-json-1.1"
		switch svc {
		case "ssm":
			target = "AmazonSSM." + capOp
		case "secretsmanager":
			target = "secretsmanager." + capOp
		case "dynamodb":
			ct = "application/x-amz-json-1.0"
			target = "DynamoDB_20120810." + capOp
		case "sqs":
			ct = "application/x-amz-json-1.0"
			target = "AmazonSQS." + capOp
		case "events":
			target = "AWSEvents." + capOp
		case "kinesis":
			target = "Kinesis_20131202." + capOp
		case "logs":
			target = "Logs_20140328." + capOp
		default:
			return nil, &aslError{Code: "States.Runtime", Cause: fmt.Sprintf("unsupported aws-sdk integration %s:%s", svc, op)}
		}
		code, body, err := s.callGW(ctx, caller, sm.Region, svc, http.MethodPost, "/", map[string]string{
			"Content-Type": ct,
			"X-Amz-Target": target,
		}, raw)
		if err != nil || code >= 400 {
			return nil, &aslError{Code: svc + ".ServiceException", Cause: fmt.Sprintf("code=%d err=%v body=%s", code, err, string(body))}
		}
		var out any
		_ = json.Unmarshal(body, &out)
		return out, nil
	}

	return nil, &aslError{Code: "States.Runtime", Cause: fmt.Sprintf("unsupported task resource %q", resource)}
}
