package lambda

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

// Poller polls enabled SQS event-source mappings using the function's Execution Role
// via the Go Gateway so IAM/SCP permissions are genuinely enforced.
type Poller struct {
	svc    *Service
	gw     *gateway.Gateway
	stsSvc *sts.Service

	mu        sync.Mutex
	cancels   map[string]context.CancelFunc
	credCache map[string]*sts.CallerIdentity
	shardIter map[string]string
}

func NewPoller(svc *Service, gw *gateway.Gateway, stsSvc *sts.Service) *Poller {
	return &Poller{
		svc:       svc,
		gw:        gw,
		stsSvc:    stsSvc,
		cancels:   make(map[string]context.CancelFunc),
		credCache: make(map[string]*sts.CallerIdentity),
		shardIter: make(map[string]string),
	}
}

func (p *Poller) StartSession(sessionID string) {
	p.mu.Lock()
	if _, ok := p.cancels[sessionID]; ok {
		p.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.cancels[sessionID] = cancel
	p.mu.Unlock()

	go func() {
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				p.PollOnce(ctx, sessionID)
			}
		}
	}()
}

func (p *Poller) StopSession(sessionID string) {
	p.mu.Lock()
	if cancel, ok := p.cancels[sessionID]; ok {
		cancel()
		delete(p.cancels, sessionID)
	}
	prefix := sessionID + "|"
	for k := range p.credCache {
		if strings.HasPrefix(k, prefix) {
			delete(p.credCache, k)
		}
	}
	for k := range p.shardIter {
		if strings.HasPrefix(k, prefix) {
			delete(p.shardIter, k)
		}
	}
	p.mu.Unlock()
}

func (p *Poller) cachedCreds(ctx context.Context, sessionID string, fn FunctionConfig) (*sts.CallerIdentity, bool) {
	if !roleBelongsToAccount(fn.Role, fn.AccountID) {
		return nil, false
	}
	key := sessionID + "|" + fn.AccountID + "|" + fn.Role
	p.mu.Lock()
	if c, ok := p.credCache[key]; ok && time.Now().Add(60*time.Second).Before(c.ExpiresAt) {
		p.mu.Unlock()
		return c, true
	}
	p.mu.Unlock()

	svcCaller := &sts.CallerIdentity{SessionID: sessionID, AccountID: fn.AccountID, PrincipalARN: "lambda.amazonaws.com"}
	creds, err := p.stsSvc.AssumeRoleInternal(ctx, svcCaller, fn.Role, "esm-"+fn.FunctionName, "", "", 900)
	if err != nil || creds == nil {
		return nil, false
	}
	p.mu.Lock()
	p.credCache[key] = creds
	p.mu.Unlock()
	return creds, true
}

func (p *Poller) PollOnce(ctx context.Context, sessionID string) {
	if p.svc == nil || p.gw == nil || p.stsSvc == nil {
		return
	}
	esms, err := p.svc.store.ListEventSources(ctx, sessionID, "", "")
	if err != nil {
		return
	}
	for _, esm := range esms {
		if esm.State != "Enabled" {
			continue
		}
		fnName := esm.FunctionName
		if fnName == "" {
			if idx := strings.LastIndex(esm.FunctionArn, ":function:"); idx >= 0 {
				fnName = esm.FunctionArn[idx+len(":function:"):]
			}
		}
		fn, zipBytes, err := p.svc.store.GetFunction(ctx, sessionID, esm.AccountID, esm.Region, fnName)
		if err != nil || fn == nil {
			continue
		}
		creds, ok := p.cachedCreds(ctx, sessionID, *fn)
		if !ok {
			continue
		}
		if strings.Contains(esm.EventSourceArn, ":sqs:") {
			p.pollSQS(ctx, sessionID, *fn, zipBytes, esm, creds)
		} else if strings.Contains(esm.EventSourceArn, ":kinesis:") {
			p.pollKinesis(ctx, sessionID, *fn, zipBytes, esm, creds)
		} else if strings.Contains(esm.EventSourceArn, ":dynamodb:") && strings.Contains(esm.EventSourceArn, "/stream/") {
			p.pollDynamoDBStream(ctx, sessionID, *fn, zipBytes, esm, creds)
		}
	}
}

func (p *Poller) pollSQS(ctx context.Context, sid string, fn FunctionConfig, zipBytes []byte, esm EventSourceMapping, creds *sts.CallerIdentity) {
	parts := strings.Split(esm.EventSourceArn, ":")
	if len(parts) < 6 {
		return
	}
	qName := parts[5]
	qURL := "http://127.0.0.1:4566/" + fn.AccountID + "/" + qName
	maxMsgs := esm.BatchSize
	if maxMsgs <= 0 || maxMsgs > 10 {
		maxMsgs = 1
	}
	body, _ := json.Marshal(map[string]any{
		"QueueUrl":            qURL,
		"MaxNumberOfMessages": maxMsgs,
		"WaitTimeSeconds":     0,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("X-Amz-Target", "AmazonSQS.ReceiveMessage")
	req.Header.Set("Content-Type", "application/x-amz-json-1.0")
	req.Header.Set("X-Amz-Security-Token", creds.SessionToken)
	gateway.SignRequestV4(req, body, creds.AccessKeyID, creds.SecretAccessKey, fn.Region, "sqs", time.Now().UTC())
	rec := httptest.NewRecorder()
	p.gw.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		return
	}
	var resp struct {
		Messages []struct {
			MessageId     string `json:"MessageId"`
			ReceiptHandle string `json:"ReceiptHandle"`
			Body          string `json:"Body"`
		} `json:"Messages"`
	}
	if json.Unmarshal(rec.Body.Bytes(), &resp) != nil || len(resp.Messages) == 0 {
		return
	}
	records := make([]map[string]any, 0, len(resp.Messages))
	for _, m := range resp.Messages {
		records = append(records, map[string]any{
			"messageId":      m.MessageId,
			"receiptHandle":  m.ReceiptHandle,
			"body":           m.Body,
			"eventSource":    "aws:sqs",
			"eventSourceARN": esm.EventSourceArn,
			"awsRegion":      fn.Region,
		})
	}
	eventBytes, _ := json.Marshal(map[string]any{"Records": records})
	res, err := p.svc.pool.Invoke(ctx, sid, fn, zipBytes, eventBytes)
	if err != nil {
		return
	}
	if p.svc.logSink != nil && res.LogTail != "" {
		go p.svc.logSink(context.Background(), sid, fn.AccountID, fn.Region, "/aws/lambda/"+fn.FunctionName, res.LogTail)
	}
	if res.FunctionError != "" {
		return
	}
	for _, m := range resp.Messages {
		delBody, _ := json.Marshal(map[string]string{"QueueUrl": qURL, "ReceiptHandle": m.ReceiptHandle})
		dReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(delBody))
		dReq.Header.Set("X-Amz-Target", "AmazonSQS.DeleteMessage")
		dReq.Header.Set("Content-Type", "application/x-amz-json-1.0")
		dReq.Header.Set("X-Amz-Security-Token", creds.SessionToken)
		gateway.SignRequestV4(dReq, delBody, creds.AccessKeyID, creds.SecretAccessKey, fn.Region, "sqs", time.Now().UTC())
		p.gw.ServeHTTP(httptest.NewRecorder(), dReq)
	}
}

func (p *Poller) signedJSONCall(ctx context.Context, creds *sts.CallerIdentity, region, service, target, ver string, payload any) (int, []byte) {
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(body))
	if err != nil {
		return 0, nil
	}
	req.Header.Set("X-Amz-Target", target)
	req.Header.Set("Content-Type", "application/x-amz-json-"+ver)
	req.Header.Set("X-Amz-Security-Token", creds.SessionToken)
	gateway.SignRequestV4(req, body, creds.AccessKeyID, creds.SecretAccessKey, region, service, time.Now().UTC())
	rec := httptest.NewRecorder()
	p.gw.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

func (p *Poller) pollKinesis(ctx context.Context, sid string, fn FunctionConfig, zipBytes []byte, esm EventSourceMapping, creds *sts.CallerIdentity) {
	parts := strings.Split(esm.EventSourceArn, ":stream/")
	if len(parts) < 2 {
		return
	}
	streamName := parts[1]
	iterKey := sid + "|" + esm.UUID
	p.mu.Lock()
	iter := p.shardIter[iterKey]
	p.mu.Unlock()
	if iter == "" {
		code, body := p.signedJSONCall(ctx, creds, fn.Region, "kinesis", "Kinesis_20131202.DescribeStream", "1.1", map[string]any{"StreamName": streamName})
		if code != http.StatusOK {
			return
		}
		var ds struct {
			StreamDescription struct {
				Shards []struct {
					ShardId string `json:"ShardId"`
				} `json:"Shards"`
			} `json:"StreamDescription"`
		}
		if json.Unmarshal(body, &ds) != nil || len(ds.StreamDescription.Shards) == 0 {
			return
		}
		code, body = p.signedJSONCall(ctx, creds, fn.Region, "kinesis", "Kinesis_20131202.GetShardIterator", "1.1", map[string]any{
			"StreamName":        streamName,
			"ShardId":           ds.StreamDescription.Shards[0].ShardId,
			"ShardIteratorType": "TRIM_HORIZON",
		})
		if code != http.StatusOK {
			return
		}
		var gi struct {
			ShardIterator string `json:"ShardIterator"`
		}
		if json.Unmarshal(body, &gi) != nil || gi.ShardIterator == "" {
			return
		}
		iter = gi.ShardIterator
	}
	limit := esm.BatchSize
	if limit <= 0 {
		limit = 10
	}
	code, body := p.signedJSONCall(ctx, creds, fn.Region, "kinesis", "Kinesis_20131202.GetRecords", "1.1", map[string]any{"ShardIterator": iter, "Limit": limit})
	if code != http.StatusOK {
		p.mu.Lock()
		delete(p.shardIter, iterKey)
		p.mu.Unlock()
		return
	}
	var gr struct {
		NextShardIterator string `json:"NextShardIterator"`
		Records           []struct {
			SequenceNumber string `json:"SequenceNumber"`
			PartitionKey   string `json:"PartitionKey"`
			Data           string `json:"Data"`
		} `json:"Records"`
	}
	if json.Unmarshal(body, &gr) != nil {
		return
	}
	advance := func() {
		if gr.NextShardIterator == "" || ctx.Err() != nil {
			return
		}
		p.mu.Lock()
		if _, active := p.cancels[sid]; active {
			p.shardIter[iterKey] = gr.NextShardIterator
		}
		p.mu.Unlock()
	}
	if len(gr.Records) == 0 {
		advance()
		return
	}
	records := make([]map[string]any, 0, len(gr.Records))
	for _, r := range gr.Records {
		records = append(records, map[string]any{
			"eventSource":    "aws:kinesis",
			"eventSourceARN": esm.EventSourceArn,
			"awsRegion":      fn.Region,
			"kinesis": map[string]any{
				"sequenceNumber": r.SequenceNumber,
				"partitionKey":   r.PartitionKey,
				"data":           r.Data,
			},
		})
	}
	eventBytes, _ := json.Marshal(map[string]any{"Records": records})
	res, err := p.svc.pool.Invoke(ctx, sid, fn, zipBytes, eventBytes)
	if err == nil && res.FunctionError == "" {
		advance()
	}
	if err == nil && p.svc.logSink != nil && res.LogTail != "" {
		logMsg := res.LogTail
		if decoded, decErr := base64.StdEncoding.DecodeString(res.LogTail); decErr == nil {
			logMsg = string(decoded)
		}
		go p.svc.logSink(context.Background(), sid, fn.AccountID, fn.Region, "/aws/lambda/"+fn.FunctionName, logMsg)
	}
}

func (p *Poller) pollDynamoDBStream(ctx context.Context, sid string, fn FunctionConfig, zipBytes []byte, esm EventSourceMapping, creds *sts.CallerIdentity) {
	iterKey := sid + "|" + esm.UUID
	p.mu.Lock()
	iter := p.shardIter[iterKey]
	p.mu.Unlock()
	if iter == "" {
		code, body := p.signedJSONCall(ctx, creds, fn.Region, "dynamodbstreams", "DynamoDBStreams_20120810.DescribeStream", "1.0", map[string]any{"StreamArn": esm.EventSourceArn})
		if code != http.StatusOK {
			return
		}
		var ds struct {
			StreamDescription struct {
				Shards []struct {
					ShardId string `json:"ShardId"`
				} `json:"Shards"`
			} `json:"StreamDescription"`
		}
		if json.Unmarshal(body, &ds) != nil || len(ds.StreamDescription.Shards) == 0 {
			return
		}
		code, body = p.signedJSONCall(ctx, creds, fn.Region, "dynamodbstreams", "DynamoDBStreams_20120810.GetShardIterator", "1.0", map[string]any{
			"StreamArn":         esm.EventSourceArn,
			"ShardId":           ds.StreamDescription.Shards[0].ShardId,
			"ShardIteratorType": "TRIM_HORIZON",
		})
		if code != http.StatusOK {
			return
		}
		var gi struct {
			ShardIterator string `json:"ShardIterator"`
		}
		if json.Unmarshal(body, &gi) != nil || gi.ShardIterator == "" {
			return
		}
		iter = gi.ShardIterator
	}
	limit := esm.BatchSize
	if limit <= 0 {
		limit = 10
	}
	code, body := p.signedJSONCall(ctx, creds, fn.Region, "dynamodbstreams", "DynamoDBStreams_20120810.GetRecords", "1.0", map[string]any{"ShardIterator": iter, "Limit": limit})
	if code != http.StatusOK {
		p.mu.Lock()
		delete(p.shardIter, iterKey)
		p.mu.Unlock()
		return
	}
	var gr struct {
		NextShardIterator string           `json:"NextShardIterator"`
		Records           []map[string]any `json:"Records"`
	}
	if json.Unmarshal(body, &gr) != nil {
		return
	}
	advance := func() {
		if gr.NextShardIterator == "" || ctx.Err() != nil {
			return
		}
		p.mu.Lock()
		if _, active := p.cancels[sid]; active {
			p.shardIter[iterKey] = gr.NextShardIterator
		}
		p.mu.Unlock()
	}
	if len(gr.Records) == 0 {
		advance()
		return
	}
	eventBytes, _ := json.Marshal(map[string]any{"Records": gr.Records})
	res, err := p.svc.pool.Invoke(ctx, sid, fn, zipBytes, eventBytes)
	if err == nil && res.FunctionError == "" {
		advance()
	}
	if err == nil && p.svc.logSink != nil && res.LogTail != "" {
		logMsg := res.LogTail
		if decoded, decErr := base64.StdEncoding.DecodeString(res.LogTail); decErr == nil {
			logMsg = string(decoded)
		}
		go p.svc.logSink(context.Background(), sid, fn.AccountID, fn.Region, "/aws/lambda/"+fn.FunctionName, logMsg)
	}
}
