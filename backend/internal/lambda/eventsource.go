package lambda

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/bridge"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

// Poller polls enabled SQS, Kinesis, and DynamoDB Streams event-source mappings
// using the function's Execution Role via the Go Gateway so IAM/SCP permissions are genuinely enforced.
type Poller struct {
	svc    *Service
	gw     *gateway.Gateway
	stsSvc *sts.Service

	mu            sync.Mutex
	onStateChange func(sessionID, accountID, region, op string)
	cancels       map[string]context.CancelFunc
	dones         map[string]chan struct{}
	stopped       map[string]bool
	credCache     map[string]*sts.CallerIdentity
	shardIter     map[string]string
}

func NewPoller(svc *Service, gw *gateway.Gateway, stsSvc *sts.Service) *Poller {
	return &Poller{
		svc:       svc,
		gw:        gw,
		stsSvc:    stsSvc,
		cancels:   make(map[string]context.CancelFunc),
		dones:     make(map[string]chan struct{}),
		stopped:   make(map[string]bool),
		credCache: make(map[string]*sts.CallerIdentity),
		shardIter: make(map[string]string),
	}
}

func (p *Poller) SetOnStateChange(fn func(sessionID, accountID, region, op string)) {
	p.mu.Lock()
	p.onStateChange = fn
	p.mu.Unlock()
}

func (p *Poller) notifyStateChange(sid, acct, reg, op string) {
	p.mu.Lock()
	fn := p.onStateChange
	p.mu.Unlock()
	if fn != nil {
		fn(sid, acct, reg, op)
	}
}

func (p *Poller) StartSession(sessionID string) {
	p.mu.Lock()
	if _, ok := p.cancels[sessionID]; ok {
		p.mu.Unlock()
		return
	}
	delete(p.stopped, sessionID)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	p.cancels[sessionID] = cancel
	p.dones[sessionID] = done
	p.mu.Unlock()

	go func() {
		defer close(done)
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
	p.stopped[sessionID] = true
	if cancel, ok := p.cancels[sessionID]; ok {
		cancel()
		delete(p.cancels, sessionID)
	}
	done := p.dones[sessionID]
	delete(p.dones, sessionID)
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
	if done != nil {
		<-done
	}
}

// ForgetEventSource removes cached shard iterators for a deleted event source mapping.
func (p *Poller) ForgetEventSource(sid, uuid string) {
	prefix := sid + "|" + uuid + "|"
	p.mu.Lock()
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
	if p.stopped[sessionID] {
		p.mu.Unlock()
		return nil, false
	}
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
	if !p.stopped[sessionID] {
		p.credCache[key] = creds
	}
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
		var fn *FunctionConfig
		var zipBytes []byte
		var err error
		if base, qual, hasQual := strings.Cut(fnName, ":"); hasQual && qual != "" && qual != "$LATEST" {
			if vNum, atoiErr := strconv.Atoi(qual); atoiErr == nil {
				fn, zipBytes, err = p.svc.store.GetVersion(ctx, sessionID, esm.AccountID, esm.Region, base, vNum)
			} else if al, aErr := p.svc.store.GetAlias(ctx, sessionID, esm.AccountID, esm.Region, base, qual); aErr == nil && al != nil {
				if al.FunctionVersion == "$LATEST" || al.FunctionVersion == "" {
					fn, zipBytes, err = p.svc.store.GetFunction(ctx, sessionID, esm.AccountID, esm.Region, base)
				} else if vNum, vErr := strconv.Atoi(al.FunctionVersion); vErr == nil {
					fn, zipBytes, err = p.svc.store.GetVersion(ctx, sessionID, esm.AccountID, esm.Region, base, vNum)
				}
			}
		}
		if fn == nil {
			base, _, _ := strings.Cut(fnName, ":")
			fn, zipBytes, err = p.svc.store.GetFunction(ctx, sessionID, esm.AccountID, esm.Region, base)
		}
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

func reportsBatchItemFailures(esm EventSourceMapping) bool {
	return slices.Contains(esm.FunctionResponseTypes, "ReportBatchItemFailures")
}

// parseBatchItemFailures parses {"batchItemFailures":[{"itemIdentifier":"..."}]}.
// ok=false means the response did not contain a valid partial-failure payload.
func parseBatchItemFailures(payload []byte) (failed map[string]bool, ok bool) {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, true
	}
	var resp struct {
		BatchItemFailures []struct {
			ItemIdentifier string `json:"itemIdentifier"`
		} `json:"batchItemFailures"`
	}
	if err := json.Unmarshal(trimmed, &resp); err != nil {
		return nil, false
	}
	if len(resp.BatchItemFailures) == 0 {
		return nil, true
	}
	failed = make(map[string]bool, len(resp.BatchItemFailures))
	for _, f := range resp.BatchItemFailures {
		if f.ItemIdentifier == "" {
			return nil, false
		}
		failed[f.ItemIdentifier] = true
	}
	return failed, true
}

// matchesFilterCriteria evaluates AWS Lambda EventSourceMapping FilterCriteria against a record.
func matchesFilterCriteria(criteria *FilterCriteria, kind string, record map[string]any) bool {
	if criteria == nil || len(criteria.Filters) == 0 {
		return true
	}
	candidate := make(map[string]any, len(record))
	for k, v := range record {
		candidate[k] = v
	}
	switch kind {
	case "sqs":
		if bodyStr, ok := record["body"].(string); ok {
			var parsed map[string]any
			if json.Unmarshal([]byte(bodyStr), &parsed) == nil {
				candidate["body"] = parsed
			}
		}
	case "kinesis":
		if kin, ok := record["kinesis"].(map[string]any); ok {
			kinCopy := make(map[string]any, len(kin))
			for k, v := range kin {
				kinCopy[k] = v
			}
			if dataB64, ok := kin["data"].(string); ok {
				if raw, err := base64.StdEncoding.DecodeString(dataB64); err == nil {
					var parsed map[string]any
					if json.Unmarshal(raw, &parsed) == nil {
						kinCopy["data"] = parsed
					}
				}
			}
			candidate["kinesis"] = kinCopy
		}
	}
	for _, f := range criteria.Filters {
		if strings.TrimSpace(f.Pattern) == "" {
			continue
		}
		if bridge.MatchEventPattern(f.Pattern, candidate) {
			return true
		}
	}
	return false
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
	req, err := http.NewRequestWithContext(gateway.WithInternalCall(ctx), http.MethodPost, "/", bytes.NewReader(body))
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
	deleteMsg := func(receiptHandle string) {
		delBody, _ := json.Marshal(map[string]string{"QueueUrl": qURL, "ReceiptHandle": receiptHandle})
		dReq, _ := http.NewRequestWithContext(gateway.WithInternalCall(ctx), http.MethodPost, "/", bytes.NewReader(delBody))
		dReq.Header.Set("X-Amz-Target", "AmazonSQS.DeleteMessage")
		dReq.Header.Set("Content-Type", "application/x-amz-json-1.0")
		dReq.Header.Set("X-Amz-Security-Token", creds.SessionToken)
		gateway.SignRequestV4(dReq, delBody, creds.AccessKeyID, creds.SecretAccessKey, fn.Region, "sqs", time.Now().UTC())
		p.gw.ServeHTTP(httptest.NewRecorder(), dReq)
	}

	records := make([]map[string]any, 0, len(resp.Messages))
	matchedMsgs := make([]struct {
		MessageId     string
		ReceiptHandle string
	}, 0, len(resp.Messages))
	for _, m := range resp.Messages {
		r := map[string]any{
			"messageId":      m.MessageId,
			"receiptHandle":  m.ReceiptHandle,
			"body":           m.Body,
			"eventSource":    "aws:sqs",
			"eventSourceARN": esm.EventSourceArn,
			"awsRegion":      fn.Region,
		}
		if !matchesFilterCriteria(esm.FilterCriteria, "sqs", r) {
			deleteMsg(m.ReceiptHandle)
			continue
		}
		records = append(records, r)
		matchedMsgs = append(matchedMsgs, struct {
			MessageId     string
			ReceiptHandle string
		}{MessageId: m.MessageId, ReceiptHandle: m.ReceiptHandle})
	}
	if len(records) == 0 {
		return
	}

	eventBytes, _ := json.Marshal(map[string]any{"Records": records})
	res, err := p.svc.pool.Invoke(ctx, sid, fn, zipBytes, eventBytes)
	if err != nil {
		return
	}
	p.notifyStateChange(sid, fn.AccountID, fn.Region, "Invoke")
	if p.svc.logSink != nil && res.LogTail != "" {
		p.shipDecodedLogs(sid, fn, res.LogTail)
	}
	if res.FunctionError != "" {
		return
	}
	var failed map[string]bool
	if reportsBatchItemFailures(esm) {
		var ok bool
		failed, ok = parseBatchItemFailures(res.Payload)
		if !ok {
			return
		}
	}
	for _, m := range matchedMsgs {
		if failed != nil && failed[m.MessageId] {
			continue
		}
		deleteMsg(m.ReceiptHandle)
	}
}

func (p *Poller) signedJSONCall(ctx context.Context, creds *sts.CallerIdentity, region, service, target, ver string, payload any) (int, []byte) {
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(gateway.WithInternalCall(ctx), http.MethodPost, "/", bytes.NewReader(body))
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

func (p *Poller) setShardIter(sid, iterKey, iter string) {
	if iter == "" {
		return
	}
	p.mu.Lock()
	if !p.stopped[sid] {
		p.shardIter[iterKey] = iter
	}
	p.mu.Unlock()
}

func shardIterType(esm EventSourceMapping) (string, *float64) {
	sp := strings.ToUpper(strings.TrimSpace(esm.StartingPosition))
	switch sp {
	case "LATEST":
		return "LATEST", nil
	case "AT_TIMESTAMP":
		if esm.StartingPositionTimestamp != nil {
			return "AT_TIMESTAMP", esm.StartingPositionTimestamp
		}
		return "TRIM_HORIZON", nil
	default:
		return "TRIM_HORIZON", nil
	}
}

func (p *Poller) shipDecodedLogs(sid string, fn FunctionConfig, logTail string) {
	if p.svc.logSink == nil || logTail == "" {
		return
	}
	logMsg := logTail
	if decoded, decErr := base64.StdEncoding.DecodeString(logTail); decErr == nil {
		logMsg = string(decoded)
	}
	go func() {
		logCtx, cancel := context.WithTimeout(context.Background(), asyncSideEffectLimit)
		defer cancel()
		p.svc.logSink(logCtx, sid, fn.AccountID, fn.Region, "/aws/lambda/"+fn.FunctionName, logMsg)
	}()
}

func (p *Poller) pollKinesis(ctx context.Context, sid string, fn FunctionConfig, zipBytes []byte, esm EventSourceMapping, creds *sts.CallerIdentity) {
	parts := strings.Split(esm.EventSourceArn, ":stream/")
	if len(parts) < 2 {
		return
	}
	streamName := parts[1]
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
	limit := esm.BatchSize
	if limit <= 0 {
		limit = 10
	}
	iterType, iterTS := shardIterType(esm)
	for _, shard := range ds.StreamDescription.Shards {
		if ctx.Err() != nil {
			return
		}
		p.pollKinesisShard(ctx, sid, fn, zipBytes, esm, creds, streamName, shard.ShardId, iterType, iterTS, limit)
	}
}

func (p *Poller) pollKinesisShard(ctx context.Context, sid string, fn FunctionConfig, zipBytes []byte, esm EventSourceMapping, creds *sts.CallerIdentity, streamName, shardID, iterType string, iterTS *float64, limit int) {
	iterKey := sid + "|" + esm.UUID + "|" + shardID
	p.mu.Lock()
	iter := p.shardIter[iterKey]
	p.mu.Unlock()
	if iter == "" {
		reqBody := map[string]any{
			"StreamName":        streamName,
			"ShardId":           shardID,
			"ShardIteratorType": iterType,
		}
		if iterType == "AT_TIMESTAMP" && iterTS != nil {
			reqBody["Timestamp"] = *iterTS
		}
		code, body := p.signedJSONCall(ctx, creds, fn.Region, "kinesis", "Kinesis_20131202.GetShardIterator", "1.1", reqBody)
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
		p.setShardIter(sid, iterKey, iter)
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
	if len(gr.Records) == 0 {
		if gr.NextShardIterator != "" && ctx.Err() == nil {
			p.setShardIter(sid, iterKey, gr.NextShardIterator)
		}
		return
	}
	records := make([]map[string]any, 0, len(gr.Records))
	matchedSeqs := make([]string, 0, len(gr.Records))
	for _, r := range gr.Records {
		recObj := map[string]any{
			"eventSource":    "aws:kinesis",
			"eventSourceARN": esm.EventSourceArn,
			"awsRegion":      fn.Region,
			"kinesis": map[string]any{
				"sequenceNumber": r.SequenceNumber,
				"partitionKey":   r.PartitionKey,
				"data":           r.Data,
			},
		}
		if !matchesFilterCriteria(esm.FilterCriteria, "kinesis", recObj) {
			continue
		}
		records = append(records, recObj)
		matchedSeqs = append(matchedSeqs, r.SequenceNumber)
	}
	if len(records) == 0 {
		if gr.NextShardIterator != "" && ctx.Err() == nil {
			p.setShardIter(sid, iterKey, gr.NextShardIterator)
		}
		return
	}
	eventBytes, _ := json.Marshal(map[string]any{"Records": records})
	res, err := p.svc.pool.Invoke(ctx, sid, fn, zipBytes, eventBytes)
	if err != nil {
		return
	}
	p.notifyStateChange(sid, fn.AccountID, fn.Region, "Invoke")
	p.shipDecodedLogs(sid, fn, res.LogTail)
	if res.FunctionError != "" {
		return
	}
	if reportsBatchItemFailures(esm) {
		failed, ok := parseBatchItemFailures(res.Payload)
		if !ok {
			return
		}
		if len(failed) > 0 {
			firstFail := -1
			for i, seq := range matchedSeqs {
				if failed[seq] {
					firstFail = i
					break
				}
			}
			if firstFail == 0 {
				// Retry from the very start of this batch.
				return
			}
			if firstFail > 0 {
				prevSeq := matchedSeqs[firstFail-1]
				code, giBody := p.signedJSONCall(ctx, creds, fn.Region, "kinesis", "Kinesis_20131202.GetShardIterator", "1.1", map[string]any{
					"StreamName":             streamName,
					"ShardId":                shardID,
					"ShardIteratorType":      "AFTER_SEQUENCE_NUMBER",
					"StartingSequenceNumber": prevSeq,
				})
				if code == http.StatusOK {
					var gi struct {
						ShardIterator string `json:"ShardIterator"`
					}
					if json.Unmarshal(giBody, &gi) == nil && gi.ShardIterator != "" {
						p.setShardIter(sid, iterKey, gi.ShardIterator)
					}
				}
				return
			}
		}
	}
	if gr.NextShardIterator != "" && ctx.Err() == nil {
		p.setShardIter(sid, iterKey, gr.NextShardIterator)
	}
}

func (p *Poller) pollDynamoDBStream(ctx context.Context, sid string, fn FunctionConfig, zipBytes []byte, esm EventSourceMapping, creds *sts.CallerIdentity) {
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
	limit := esm.BatchSize
	if limit <= 0 {
		limit = 10
	}
	iterType, _ := shardIterType(esm)
	if iterType == "AT_TIMESTAMP" {
		// DynamoDB Streams only supports TRIM_HORIZON / LATEST (not AT_TIMESTAMP).
		iterType = "TRIM_HORIZON"
	}
	for _, shard := range ds.StreamDescription.Shards {
		if ctx.Err() != nil {
			return
		}
		p.pollDynamoDBShard(ctx, sid, fn, zipBytes, esm, creds, shard.ShardId, iterType, limit)
	}
}

func extractDDBRecordID(r map[string]any) (eventID, seqNum string) {
	if id, ok := r["eventID"].(string); ok {
		eventID = id
	}
	if ddb, ok := r["dynamodb"].(map[string]any); ok {
		if s, ok := ddb["SequenceNumber"].(string); ok {
			seqNum = s
		}
	}
	return eventID, seqNum
}

func (p *Poller) pollDynamoDBShard(ctx context.Context, sid string, fn FunctionConfig, zipBytes []byte, esm EventSourceMapping, creds *sts.CallerIdentity, shardID, iterType string, limit int) {
	iterKey := sid + "|" + esm.UUID + "|" + shardID
	p.mu.Lock()
	iter := p.shardIter[iterKey]
	p.mu.Unlock()
	if iter == "" {
		code, body := p.signedJSONCall(ctx, creds, fn.Region, "dynamodbstreams", "DynamoDBStreams_20120810.GetShardIterator", "1.0", map[string]any{
			"StreamArn":         esm.EventSourceArn,
			"ShardId":           shardID,
			"ShardIteratorType": iterType,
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
		p.setShardIter(sid, iterKey, iter)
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
	if len(gr.Records) == 0 {
		if gr.NextShardIterator != "" && ctx.Err() == nil {
			p.setShardIter(sid, iterKey, gr.NextShardIterator)
		}
		return
	}
	matched := make([]map[string]any, 0, len(gr.Records))
	matchedSeqs := make([]string, 0, len(gr.Records))
	matchedIDs := make([]string, 0, len(gr.Records))
	for _, r := range gr.Records {
		if !matchesFilterCriteria(esm.FilterCriteria, "dynamodb", r) {
			continue
		}
		evID, seq := extractDDBRecordID(r)
		matched = append(matched, r)
		matchedIDs = append(matchedIDs, evID)
		matchedSeqs = append(matchedSeqs, seq)
	}
	if len(matched) == 0 {
		if gr.NextShardIterator != "" && ctx.Err() == nil {
			p.setShardIter(sid, iterKey, gr.NextShardIterator)
		}
		return
	}
	eventBytes, _ := json.Marshal(map[string]any{"Records": matched})
	res, err := p.svc.pool.Invoke(ctx, sid, fn, zipBytes, eventBytes)
	if err != nil {
		return
	}
	p.notifyStateChange(sid, fn.AccountID, fn.Region, "Invoke")
	p.shipDecodedLogs(sid, fn, res.LogTail)
	if res.FunctionError != "" {
		return
	}
	if reportsBatchItemFailures(esm) {
		failed, ok := parseBatchItemFailures(res.Payload)
		if !ok {
			return
		}
		if len(failed) > 0 {
			firstFail := -1
			for i := range matched {
				if (matchedSeqs[i] != "" && failed[matchedSeqs[i]]) || (matchedIDs[i] != "" && failed[matchedIDs[i]]) {
					firstFail = i
					break
				}
			}
			if firstFail == 0 {
				return
			}
			if firstFail > 0 && matchedSeqs[firstFail-1] != "" {
				code, giBody := p.signedJSONCall(ctx, creds, fn.Region, "dynamodbstreams", "DynamoDBStreams_20120810.GetShardIterator", "1.0", map[string]any{
					"StreamArn":         esm.EventSourceArn,
					"ShardId":           shardID,
					"ShardIteratorType": "AFTER_SEQUENCE_NUMBER",
					"SequenceNumber":    matchedSeqs[firstFail-1],
				})
				if code == http.StatusOK {
					var gi struct {
						ShardIterator string `json:"ShardIterator"`
					}
					if json.Unmarshal(giBody, &gi) == nil && gi.ShardIterator != "" {
						p.setShardIter(sid, iterKey, gi.ShardIterator)
					}
				}
				return
			}
			if firstFail > 0 {
				return
			}
		}
	}
	if gr.NextShardIterator != "" && ctx.Err() == nil {
		p.setShardIter(sid, iterKey, gr.NextShardIterator)
	}
}
