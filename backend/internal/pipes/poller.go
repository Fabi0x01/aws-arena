package pipes

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/bridge"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

// PollOnce executes one poll cycle across all RUNNING pipes for sid.
// Exported for deterministic unit testing.
func (s *Service) PollOnce(ctx context.Context, sid string) {
	if s.gw == nil || s.callerProvider == nil {
		return
	}
	pipes, err := s.store.ListRunningBySession(ctx, sid)
	if err != nil || len(pipes) == 0 {
		return
	}
	for _, p := range pipes {
		if ctx.Err() != nil {
			return
		}
		s.pollPipe(ctx, p)
	}
}

func (s *Service) resolveCaller(ctx context.Context, p *Pipe) *sts.CallerIdentity {
	caller := s.callerProvider(p.SessionID)
	if caller == nil {
		return nil
	}
	if p.AccountID != "" && p.AccountID != caller.AccountID && s.assumeAccountCaller != nil {
		if assumed, err := s.assumeAccountCaller(ctx, p.SessionID, p.AccountID); err == nil && assumed != nil {
			caller = assumed
		}
	}
	if p.RoleArn != "" && s.stsSvc != nil {
		if assumed, err := s.stsSvc.AssumeRoleInternal(ctx, caller, p.RoleArn, "pipes-"+p.Name, "", "", 900); err == nil && assumed != nil {
			return assumed
		}
	}
	return caller
}

func (s *Service) callGW(ctx context.Context, caller *sts.CallerIdentity, reg, svc, method, path string, headers map[string]string, body []byte, internal bool) (int, []byte, error) {
	callCtx := ctx
	if internal {
		callCtx = gateway.WithInternalCall(ctx)
	}
	req, err := http.NewRequestWithContext(callCtx, method, path, bytes.NewReader(body))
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

func (s *Service) pollPipe(ctx context.Context, p *Pipe) {
	caller := s.resolveCaller(ctx, p)
	if caller == nil {
		return
	}
	switch {
	case strings.HasPrefix(p.Source, "arn:aws:sqs:"):
		s.pollSQSPipe(ctx, caller, p)
	case strings.HasPrefix(p.Source, "arn:aws:kinesis:"):
		s.pollStreamPipe(ctx, caller, p, "kinesis", "Kinesis_20131202")
	case strings.HasPrefix(p.Source, "arn:aws:dynamodb:") && strings.Contains(p.Source, ":stream/"):
		s.pollStreamPipe(ctx, caller, p, "dynamodbstreams", "DynamoDBStreams_20120810")
	}
}

func (s *Service) pollSQSPipe(ctx context.Context, caller *sts.CallerIdentity, p *Pipe) {
	parts := strings.Split(p.Source, ":")
	if len(parts) < 6 {
		return
	}
	sReg, qName := parts[3], parts[5]
	urlReq, _ := json.Marshal(map[string]string{"QueueName": qName})
	code, body, err := s.callGW(ctx, caller, sReg, "sqs", http.MethodPost, "/", map[string]string{
		"Content-Type": "application/x-amz-json-1.0",
		"X-Amz-Target": "AmazonSQS.GetQueueUrl",
	}, urlReq, true)
	if err != nil || code >= 400 {
		return
	}
	var urlResp struct {
		QueueUrl string `json:"QueueUrl"`
	}
	if json.Unmarshal(body, &urlResp) != nil || urlResp.QueueUrl == "" {
		return
	}
	batchSize := 10
	if sp, ok := p.SourceParameters["SqsQueueParameters"].(map[string]any); ok {
		if bs, ok := sp["BatchSize"].(float64); ok && bs >= 1 && bs <= 10 {
			batchSize = int(bs)
		}
	}
	recvReq, _ := json.Marshal(map[string]any{
		"QueueUrl":            urlResp.QueueUrl,
		"MaxNumberOfMessages": batchSize,
		"WaitTimeSeconds":     0,
	})
	code, body, err = s.callGW(ctx, caller, sReg, "sqs", http.MethodPost, "/", map[string]string{
		"Content-Type": "application/x-amz-json-1.0",
		"X-Amz-Target": "AmazonSQS.ReceiveMessage",
	}, recvReq, true)
	if err != nil || code >= 400 {
		return
	}
	var recvResp struct {
		Messages []struct {
			MessageId     string `json:"MessageId"`
			ReceiptHandle string `json:"ReceiptHandle"`
			Body          string `json:"Body"`
		} `json:"Messages"`
	}
	if json.Unmarshal(body, &recvResp) != nil || len(recvResp.Messages) == 0 {
		return
	}
	var records []any
	var toDelete []string
	for _, m := range recvResp.Messages {
		rec := map[string]any{
			"messageId":      m.MessageId,
			"receiptHandle":  m.ReceiptHandle,
			"body":           m.Body,
			"eventSource":    "aws:sqs",
			"eventSourceARN": p.Source,
			"awsRegion":      sReg,
		}
		if matchesPipeFilters(p.SourceParameters, rec, m.Body) {
			records = append(records, rec)
		}
		toDelete = append(toDelete, m.ReceiptHandle)
	}
	if len(records) > 0 {
		payload, _ := json.Marshal(records)
		enriched, err := s.enrich(ctx, caller, p, payload)
		if err != nil {
			log.Printf("pipes %s: enrichment failed: %v", p.Name, err)
			return
		}
		if err := s.deliverTarget(ctx, caller, p, enriched); err != nil {
			log.Printf("pipes %s: target delivery failed: %v", p.Name, err)
			return
		}
	}
	for _, rh := range toDelete {
		delReq, _ := json.Marshal(map[string]string{"QueueUrl": urlResp.QueueUrl, "ReceiptHandle": rh})
		_, _, _ = s.callGW(ctx, caller, sReg, "sqs", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.0",
			"X-Amz-Target": "AmazonSQS.DeleteMessage",
		}, delReq, true)
	}
}

func (s *Service) pollStreamPipe(ctx context.Context, caller *sts.CallerIdentity, p *Pipe, svcName, targetPrefix string) {
	parts := strings.Split(p.Source, ":")
	if len(parts) < 6 {
		return
	}
	sReg := parts[3]
	var descReq []byte
	if svcName == "kinesis" {
		stream := strings.TrimPrefix(strings.Join(parts[5:], ":"), "stream/")
		descReq, _ = json.Marshal(map[string]string{"StreamName": stream})
	} else {
		descReq, _ = json.Marshal(map[string]string{"StreamArn": p.Source})
	}
	code, body, err := s.callGW(ctx, caller, sReg, svcName, http.MethodPost, "/", map[string]string{
		"Content-Type": "application/x-amz-json-1.1",
		"X-Amz-Target": targetPrefix + ".DescribeStream",
	}, descReq, true)
	if err != nil || code >= 400 {
		return
	}
	var desc struct {
		StreamDescription struct {
			Shards []struct {
				ShardId string `json:"ShardId"`
			} `json:"Shards"`
		} `json:"StreamDescription"`
	}
	if json.Unmarshal(body, &desc) != nil {
		return
	}
	for _, sh := range desc.StreamDescription.Shards {
		shardKey := p.SessionID + "|" + p.Name + "|" + sh.ShardId
		s.mu.Lock()
		iter := s.shards[shardKey]
		s.mu.Unlock()
		if iter == "" {
			itMap := map[string]string{
				"ShardId":           sh.ShardId,
				"ShardIteratorType": "TRIM_HORIZON",
			}
			if svcName == "kinesis" {
				itMap["StreamName"] = strings.TrimPrefix(strings.Join(parts[5:], ":"), "stream/")
			} else {
				itMap["StreamArn"] = p.Source
			}
			itReq, _ := json.Marshal(itMap)
			ic, ib, ierr := s.callGW(ctx, caller, sReg, svcName, http.MethodPost, "/", map[string]string{
				"Content-Type": "application/x-amz-json-1.1",
				"X-Amz-Target": targetPrefix + ".GetShardIterator",
			}, itReq, true)
			if ierr != nil || ic >= 400 {
				continue
			}
			var itResp struct {
				ShardIterator string `json:"ShardIterator"`
			}
			if json.Unmarshal(ib, &itResp) != nil || itResp.ShardIterator == "" {
				continue
			}
			iter = itResp.ShardIterator
		}
		grReq, _ := json.Marshal(map[string]any{"ShardIterator": iter, "Limit": 10})
		gc, gb, gerr := s.callGW(ctx, caller, sReg, svcName, http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.1",
			"X-Amz-Target": targetPrefix + ".GetRecords",
		}, grReq, true)
		if gerr != nil || gc >= 400 {
			continue
		}
		var grResp struct {
			NextShardIterator string           `json:"NextShardIterator"`
			Records           []map[string]any `json:"Records"`
		}
		if json.Unmarshal(gb, &grResp) != nil {
			continue
		}
		if grResp.NextShardIterator != "" {
			s.mu.Lock()
			s.shards[shardKey] = grResp.NextShardIterator
			s.mu.Unlock()
		}
		if len(grResp.Records) == 0 {
			continue
		}
		var matched []any
		for _, rec := range grResp.Records {
			bodyStr := ""
			if b64, ok := rec["Data"].(string); ok {
				if raw, err := base64.StdEncoding.DecodeString(b64); err == nil {
					bodyStr = string(raw)
				}
			}
			if matchesPipeFilters(p.SourceParameters, rec, bodyStr) {
				matched = append(matched, rec)
			}
		}
		if len(matched) == 0 {
			continue
		}
		payload, _ := json.Marshal(matched)
		enriched, err := s.enrich(ctx, caller, p, payload)
		if err != nil {
			log.Printf("pipes %s: enrichment failed: %v", p.Name, err)
			continue
		}
		if err := s.deliverTarget(ctx, caller, p, enriched); err != nil {
			log.Printf("pipes %s: target delivery failed: %v", p.Name, err)
		}
	}
}

func matchesPipeFilters(sourceParams map[string]any, rec map[string]any, bodyStr string) bool {
	if sourceParams == nil {
		return true
	}
	fc, ok := sourceParams["FilterCriteria"].(map[string]any)
	if !ok {
		return true
	}
	filters, ok := fc["Filters"].([]any)
	if !ok || len(filters) == 0 {
		return true
	}
	// Expand JSON body for matching {"body": {...}} patterns.
	matchObj := make(map[string]any, len(rec))
	for k, v := range rec {
		matchObj[k] = v
	}
	if bodyStr != "" {
		var parsed any
		if json.Unmarshal([]byte(bodyStr), &parsed) == nil {
			matchObj["body"] = parsed
		}
	}
	for _, f := range filters {
		fm, ok := f.(map[string]any)
		if !ok {
			continue
		}
		pat, _ := fm["Pattern"].(string)
		if strings.TrimSpace(pat) == "" {
			return true
		}
		if bridge.MatchEventPattern(pat, matchObj) || bridge.MatchEventPattern(pat, rec) {
			return true
		}
	}
	return false
}

func (s *Service) enrich(ctx context.Context, caller *sts.CallerIdentity, p *Pipe, payload []byte) ([]byte, error) {
	if strings.TrimSpace(p.Enrichment) == "" {
		return payload, nil
	}
	if strings.HasPrefix(p.Enrichment, "arn:aws:lambda:") {
		parts := strings.Split(p.Enrichment, ":")
		if len(parts) < 7 {
			return nil, fmt.Errorf("invalid enrichment Lambda ARN %q", p.Enrichment)
		}
		fnReg, fnAcct, fnName := parts[3], parts[4], parts[6]
		if s.lambdaInvokerSync != nil {
			return s.lambdaInvokerSync(ctx, p.SessionID, fnAcct, fnReg, fnName, payload)
		}
		code, body, err := s.callGW(ctx, caller, fnReg, "lambda", http.MethodPost, "/2015-03-31/functions/"+url.PathEscape(fnName)+"/invocations", map[string]string{
			"Content-Type": "application/json",
		}, payload, true)
		if err != nil || code >= 400 {
			return nil, fmt.Errorf("lambda enrichment %s failed: code=%d err=%v body=%s", fnName, code, err, string(body))
		}
		return body, nil
	}
	if strings.HasPrefix(p.Enrichment, "arn:aws:states:") {
		parts := strings.Split(p.Enrichment, ":")
		if len(parts) < 7 {
			return nil, fmt.Errorf("invalid enrichment SFN ARN %q", p.Enrichment)
		}
		smReg := parts[3]
		reqBody, _ := json.Marshal(map[string]string{
			"stateMachineArn": p.Enrichment,
			"input":           string(payload),
		})
		code, body, err := s.callGW(ctx, caller, smReg, "states", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.0",
			"X-Amz-Target": "AWSStepFunctions.StartSyncExecution",
		}, reqBody, true)
		if err != nil || code >= 400 {
			return nil, fmt.Errorf("SFN enrichment failed: code=%d err=%v body=%s", code, err, string(body))
		}
		var resp struct {
			Status string `json:"status"`
			Output string `json:"output"`
			Error  string `json:"error"`
		}
		if json.Unmarshal(body, &resp) == nil {
			if resp.Status == "FAILED" {
				return nil, fmt.Errorf("SFN enrichment failed: %s", resp.Error)
			}
			if resp.Output != "" {
				return []byte(resp.Output), nil
			}
		}
		return body, nil
	}
	return payload, nil
}

func (s *Service) deliverTarget(ctx context.Context, caller *sts.CallerIdentity, p *Pipe, payload []byte) error {
	t := p.Target
	switch {
	case strings.HasPrefix(t, "arn:aws:lambda:"):
		parts := strings.Split(t, ":")
		if len(parts) < 7 {
			return fmt.Errorf("invalid target Lambda ARN %q", t)
		}
		fnReg, fnAcct, fnName := parts[3], parts[4], parts[6]
		if s.lambdaInvokerSync != nil {
			_, err := s.lambdaInvokerSync(ctx, p.SessionID, fnAcct, fnReg, fnName, payload)
			return err
		}
		code, body, err := s.callGW(ctx, caller, fnReg, "lambda", http.MethodPost, "/2015-03-31/functions/"+url.PathEscape(fnName)+"/invocations", map[string]string{
			"Content-Type": "application/json",
		}, payload, true)
		if err != nil || code >= 400 {
			return fmt.Errorf("lambda target failed: code=%d err=%v body=%s", code, err, string(body))
		}
		return nil

	case strings.HasPrefix(t, "arn:aws:sqs:"):
		parts := strings.Split(t, ":")
		if len(parts) < 6 {
			return fmt.Errorf("invalid target SQS ARN %q", t)
		}
		qReg, qName := parts[3], parts[5]
		urlReq, _ := json.Marshal(map[string]string{"QueueName": qName})
		code, body, err := s.callGW(ctx, caller, qReg, "sqs", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.0",
			"X-Amz-Target": "AmazonSQS.GetQueueUrl",
		}, urlReq, true)
		if err != nil || code >= 400 {
			return fmt.Errorf("GetQueueUrl(%s): code=%d err=%v", qName, code, err)
		}
		var urlResp struct {
			QueueUrl string `json:"QueueUrl"`
		}
		if err := json.Unmarshal(body, &urlResp); err != nil || urlResp.QueueUrl == "" {
			return fmt.Errorf("GetQueueUrl(%s): empty URL", qName)
		}
		sendReq, _ := json.Marshal(map[string]string{
			"QueueUrl":    urlResp.QueueUrl,
			"MessageBody": string(payload),
		})
		code, body, err = s.callGW(ctx, caller, qReg, "sqs", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.0",
			"X-Amz-Target": "AmazonSQS.SendMessage",
		}, sendReq, true)
		if err != nil || code >= 400 {
			return fmt.Errorf("SendMessage(%s): code=%d err=%v body=%s", qName, code, err, string(body))
		}
		return nil

	case strings.HasPrefix(t, "arn:aws:sns:"):
		parts := strings.Split(t, ":")
		if len(parts) < 6 {
			return fmt.Errorf("invalid target SNS ARN %q", t)
		}
		form := url.Values{"Action": {"Publish"}, "TopicArn": {t}, "Message": {string(payload)}}
		code, body, err := s.callGW(ctx, caller, parts[3], "sns", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-www-form-urlencoded",
		}, []byte(form.Encode()), false)
		if err != nil || code >= 400 {
			return fmt.Errorf("SNS Publish failed: code=%d err=%v body=%s", code, err, string(body))
		}
		return nil

	case strings.HasPrefix(t, "arn:aws:events:"):
		parts := strings.Split(t, ":")
		if len(parts) < 6 {
			return fmt.Errorf("invalid target EventBridge ARN %q", t)
		}
		busName := strings.TrimPrefix(strings.Join(parts[5:], ":"), "event-bus/")
		entry := map[string]any{
			"Source":       "aws.pipes",
			"DetailType":   "Pipe Event",
			"Detail":       string(payload),
			"EventBusName": busName,
		}
		reqBody, _ := json.Marshal(map[string]any{"Entries": []any{entry}})
		code, body, err := s.callGW(ctx, caller, parts[3], "events", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.1",
			"X-Amz-Target": "AWSEvents.PutEvents",
		}, reqBody, false)
		if err != nil || code >= 400 {
			return fmt.Errorf("EventBridge PutEvents failed: code=%d err=%v body=%s", code, err, string(body))
		}
		return nil

	case strings.HasPrefix(t, "arn:aws:states:"):
		parts := strings.Split(t, ":")
		if len(parts) < 7 {
			return fmt.Errorf("invalid target SFN ARN %q", t)
		}
		reqBody, _ := json.Marshal(map[string]string{
			"stateMachineArn": t,
			"input":           string(payload),
		})
		code, body, err := s.callGW(ctx, caller, parts[3], "states", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.0",
			"X-Amz-Target": "AWSStepFunctions.StartExecution",
		}, reqBody, false)
		if err != nil || code >= 400 {
			return fmt.Errorf("SFN StartExecution failed: code=%d err=%v body=%s", code, err, string(body))
		}
		return nil

	case strings.HasPrefix(t, "arn:aws:ecs:"):
		parts := strings.Split(t, ":")
		if len(parts) < 6 {
			return fmt.Errorf("invalid target ECS ARN %q", t)
		}
		cluster := strings.TrimPrefix(strings.Join(parts[5:], ":"), "cluster/")
		taskDef := ""
		if tp, ok := p.TargetParameters["EcsTaskParameters"].(map[string]any); ok {
			taskDef, _ = tp["TaskDefinitionArn"].(string)
		}
		reqBody, _ := json.Marshal(map[string]any{"cluster": cluster, "taskDefinition": taskDef})
		code, body, err := s.callGW(ctx, caller, parts[3], "ecs", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.1",
			"X-Amz-Target": "AmazonEC2ContainerServiceV20141113.RunTask",
		}, reqBody, false)
		if err != nil || code >= 400 {
			return fmt.Errorf("ECS RunTask failed: code=%d err=%v body=%s", code, err, string(body))
		}
		return nil
	}
	return fmt.Errorf("unsupported pipe target %q", t)
}
