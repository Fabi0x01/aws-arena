package lambda

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	maxS3ZipBytes        = 50 << 20 // 50 MiB bounded download
	defaultAsyncRetries  = 2
	defaultAsyncRetryGap = 25 * time.Millisecond
	asyncSideEffectLimit = 15 * time.Second
)

var (
	validS3BucketRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	validAWSRegionRe = regexp.MustCompile(`^[a-z0-9-]+$`)
)

func (s *Service) acquireSessionAsync(sid string) (context.Context, *sync.WaitGroup, bool) {
	s.asyncMu.Lock()
	defer s.asyncMu.Unlock()
	if s.stoppedSessions != nil && s.stoppedSessions[sid] {
		return nil, nil, false
	}
	if s.sessionCtxs == nil {
		s.sessionCtxs = make(map[string]context.Context)
		s.sessionKills = make(map[string]context.CancelFunc)
		s.sessionWGs = make(map[string]*sync.WaitGroup)
	}
	ctx, ok := s.sessionCtxs[sid]
	if !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(context.Background())
		s.sessionCtxs[sid] = ctx
		s.sessionKills[sid] = cancel
		s.sessionWGs[sid] = &sync.WaitGroup{}
	}
	return ctx, s.sessionWGs[sid], true
}

// ClearStopped clears the stopped guard for sid on both the service and its warm container pool.
func (s *Service) ClearStopped(sid string) {
	s.asyncMu.Lock()
	delete(s.stoppedSessions, sid)
	s.asyncMu.Unlock()
	if s.pool != nil {
		s.pool.ClearStopped(sid)
	}
}

// StopSession cancels all in-flight async Lambda invocations and waits for them to drain.
func (s *Service) StopSession(sid string) {
	s.asyncMu.Lock()
	if s.stoppedSessions == nil {
		s.stoppedSessions = make(map[string]bool)
	}
	s.stoppedSessions[sid] = true
	if cancel, ok := s.sessionKills[sid]; ok {
		cancel()
		delete(s.sessionKills, sid)
	}
	delete(s.sessionCtxs, sid)
	wg := s.sessionWGs[sid]
	delete(s.sessionWGs, sid)
	s.asyncMu.Unlock()
	if wg != nil {
		wg.Wait()
	}
}

func (s *Service) SetGateway(gw *gateway.Gateway) {
	s.gw = gw
}

func (s *Service) SetSTS(stsSvc *sts.Service) {
	s.stsSvc = stsSvc
}

func (s *Service) loadFunctionLayers(ctx context.Context, sid string, fn FunctionConfig) ([]LayerCode, error) {
	if len(fn.Layers) == 0 {
		return nil, nil
	}
	out := make([]LayerCode, 0, len(fn.Layers))
	for _, ref := range fn.Layers {
		if strings.TrimSpace(ref.Arn) == "" {
			continue
		}
		lv, zipBytes, err := s.store.GetLayerVersionByARN(ctx, sid, fn.AccountID, fn.Region, ref.Arn)
		if err != nil {
			return nil, fmt.Errorf("load layer %s: %w", ref.Arn, err)
		}
		if lv == nil {
			return nil, fmt.Errorf("ResourceNotFoundException: layer version not found: %s", ref.Arn)
		}
		sha := lv.CodeSha256
		if sha == "" && len(zipBytes) > 0 {
			sum := sha256.Sum256(zipBytes)
			sha = base64.StdEncoding.EncodeToString(sum[:])
		}
		out = append(out, LayerCode{
			Arn:      ref.Arn,
			ZipBytes: zipBytes,
			Sha256:   sha,
		})
	}
	return out, nil
}

func concurrencyKey(sid, acct, reg, fnName string) string {
	return sid + "|" + acct + "|" + reg + "|" + fnName
}

// acquireConcurrency checks ReservedConcurrentExecutions atomically and reserves one in-flight slot.
func (s *Service) acquireConcurrency(sid, acct, reg, fnName string, limit *int) (func(), bool) {
	key := concurrencyKey(sid, acct, reg, fnName)
	s.concMu.Lock()
	defer s.concMu.Unlock()
	if s.inFlight == nil {
		s.inFlight = make(map[string]int)
	}
	if limit != nil {
		if *limit <= 0 || s.inFlight[key] >= *limit {
			return nil, false
		}
	}
	s.inFlight[key]++
	released := false
	return func() {
		s.concMu.Lock()
		defer s.concMu.Unlock()
		if released {
			return
		}
		released = true
		if s.inFlight[key] <= 1 {
			delete(s.inFlight, key)
		} else {
			s.inFlight[key]--
		}
	}, true
}

func (s *Service) fetchS3Zip(ctx context.Context, caller *sts.CallerIdentity, reg, bucket, key, versionID string) ([]byte, error) {
	if s.gw == nil {
		return nil, fmt.Errorf("ServiceException: S3 code fetch unavailable (gateway not configured)")
	}
	if caller == nil || caller.AccessKeyID == "" || caller.SecretAccessKey == "" {
		return nil, fmt.Errorf("AccessDeniedException: missing caller credentials for S3 code fetch")
	}
	bucket = strings.TrimSpace(bucket)
	key = strings.TrimLeft(strings.TrimSpace(key), "/")
	if bucket == "" || key == "" {
		return nil, fmt.Errorf("InvalidParameterValueException: S3Bucket and S3Key are required")
	}
	if !validS3BucketRe.MatchString(bucket) || strings.Contains(bucket, "..") {
		return nil, fmt.Errorf("InvalidParameterValueException: invalid S3Bucket name: %q", bucket)
	}
	if strings.Contains(key, `\`) {
		return nil, fmt.Errorf("InvalidParameterValueException: invalid S3Key: %q", key)
	}
	for _, seg := range strings.Split(key, "/") {
		if seg == ".." {
			return nil, fmt.Errorf("InvalidParameterValueException: invalid S3Key path segment: %q", key)
		}
	}
	if reg == "" {
		reg = "us-east-1"
	}
	if !validAWSRegionRe.MatchString(reg) {
		return nil, fmt.Errorf("InvalidParameterValueException: invalid region: %q", reg)
	}
	escKey := strings.ReplaceAll(url.PathEscape(key), "%2F", "/")
	rawURL := fmt.Sprintf("http://%s.s3.%s.localhost:4566/%s", bucket, reg, escKey)
	if versionID != "" {
		rawURL += "?versionId=" + url.QueryEscape(versionID)
	}
	req, err := http.NewRequestWithContext(gateway.WithInternalCall(ctx), http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	if caller.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", caller.SessionToken)
	}
	gateway.SignRequestV4(req, nil, caller.AccessKeyID, caller.SecretAccessKey, reg, "s3", time.Now().UTC())
	rr := httptest.NewRecorder()
	s.gw.ServeHTTP(rr, req)
	if rr.Code == http.StatusForbidden {
		return nil, fmt.Errorf("InvalidParameterValueException: Error occurred while GetObject. S3 Error Code: AccessDenied (bucket=%s key=%s)", bucket, key)
	}
	if rr.Code == http.StatusNotFound {
		return nil, fmt.Errorf("InvalidParameterValueException: Error occurred while GetObject. S3 Error Code: NoSuchKey (bucket=%s key=%s)", bucket, key)
	}
	if rr.Code != http.StatusOK {
		return nil, fmt.Errorf("InvalidParameterValueException: Error occurred while GetObject (status=%d bucket=%s key=%s)", rr.Code, bucket, key)
	}
	body, err := io.ReadAll(io.LimitReader(rr.Body, maxS3ZipBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > maxS3ZipBytes {
		return nil, fmt.Errorf("InvalidParameterValueException: S3 deployment package exceeds %d byte limit", maxS3ZipBytes)
	}
	if _, err := zipToTar(body); err != nil {
		return nil, fmt.Errorf("InvalidParameterValueException: %w", err)
	}
	return body, nil
}

func parseTargetARN(arn string) (svc, reg, acct, resource string, ok bool) {
	parts := strings.SplitN(arn, ":", 6)
	if len(parts) < 6 || parts[0] != "arn" || parts[1] != "aws" || strings.TrimSpace(parts[5]) == "" {
		return "", "", "", "", false
	}
	return parts[2], parts[3], parts[4], parts[5], true
}

func validateDLQARN(arn, acct, reg string) bool {
	svc, r, a, _, ok := parseTargetARN(arn)
	if !ok || a != acct || r != reg {
		return false
	}
	return svc == "sqs" || svc == "sns"
}

func validateDestinationARN(arn, acct, reg string) bool {
	svc, r, a, _, ok := parseTargetARN(arn)
	if !ok || a != acct || r != reg {
		return false
	}
	return svc == "sqs" || svc == "sns" || svc == "lambda" || svc == "events"
}

func (s *Service) effectiveEventInvokeConfig(ctx context.Context, sid, acct, reg, fnName, qualifier string) *EventInvokeConfig {
	if qualifier != "" && qualifier != "$LATEST" {
		if cfg, _ := s.store.GetEventInvokeConfig(ctx, sid, acct, reg, fnName, qualifier); cfg != nil {
			return cfg
		}
	}
	cfg, _ := s.store.GetEventInvokeConfig(ctx, sid, acct, reg, fnName, "$LATEST")
	return cfg
}

func (s *Service) runAsyncInvoke(sid, acct, reg, name, qualifier string, fn FunctionConfig, zipBytes, payload []byte, release func()) {
	s.runAsyncInvokeWithCtx(context.Background(), sid, acct, reg, name, qualifier, fn, zipBytes, payload, release)
}

func (s *Service) runAsyncInvokeWithCtx(sessCtx context.Context, sid, acct, reg, name, qualifier string, fn FunctionConfig, zipBytes, payload []byte, release func()) {
	defer release()
	if sessCtx.Err() != nil || s.pool == nil || s.pool.isStopped(sid) {
		return
	}
	if len(payload) == 0 {
		payload = []byte("{}")
	}
	enqueuedAt := time.Now().UTC()
	cfg := s.effectiveEventInvokeConfig(sessCtx, sid, acct, reg, name, qualifier)

	maxRetries := defaultAsyncRetries
	var maxAge time.Duration
	if cfg != nil {
		if cfg.MaximumRetryAttempts != nil {
			maxRetries = *cfg.MaximumRetryAttempts
			if maxRetries < 0 {
				maxRetries = 0
			} else if maxRetries > 2 {
				maxRetries = 2
			}
		}
		if cfg.MaximumEventAgeInSeconds != nil && *cfg.MaximumEventAgeInSeconds > 0 {
			maxAge = time.Duration(*cfg.MaximumEventAgeInSeconds) * time.Second
		}
	}

	reqID := shortRand(16)
	var (
		lastRes     *InvokeResult
		lastErr     error
		errMsg      string
		errType     string
		approxCount int
		condition   string
	)
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if sessCtx.Err() != nil || s.pool.isStopped(sid) {
			return
		}
		if maxAge > 0 && time.Since(enqueuedAt) > maxAge {
			condition = "EventAgeExceeded"
			if errMsg == "" {
				errMsg = "Maximum event age exceeded"
			}
			break
		}
		approxCount = attempt + 1
		attemptCtx, cancel := context.WithTimeout(sessCtx, time.Duration(max(fn.Timeout, 10))*time.Second)
		res, err := s.pool.Invoke(attemptCtx, sid, fn, zipBytes, payload)
		cancel()
		if sessCtx.Err() != nil || s.pool.isStopped(sid) {
			return
		}
		if err == nil && s.logSink != nil && res.LogTail != "" {
			if raw, e := base64.StdEncoding.DecodeString(res.LogTail); e == nil && len(raw) > 0 {
				logCtx, logCancel := context.WithTimeout(sessCtx, asyncSideEffectLimit)
				s.logSink(logCtx, sid, acct, reg, "/aws/lambda/"+name, string(raw))
				logCancel()
			}
		}
		if err == nil && res.FunctionError == "" {
			if cfg != nil && cfg.DestinationConfig != nil && cfg.DestinationConfig.OnSuccess != nil && cfg.DestinationConfig.OnSuccess.Destination != "" {
				env := buildAsyncEnvelope(reqID, fn.FunctionArn, fn.Version, "Success", "", approxCount, payload, res.Payload)
				destCtx, destCancel := context.WithTimeout(sessCtx, asyncSideEffectLimit)
				s.deliverDestination(destCtx, sid, fn, cfg.DestinationConfig.OnSuccess.Destination, env)
				destCancel()
			}
			return
		}
		lastRes = res
		lastErr = err
		if err != nil {
			errType = "ServiceException"
			errMsg = err.Error()
		} else {
			errType = res.FunctionError
			errMsg = string(res.Payload)
		}
		condition = "RetriesExhausted"
		if attempt < maxRetries {
			delay := s.asyncRetryDelay
			if delay <= 0 {
				delay = defaultAsyncRetryGap
			}
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-sessCtx.Done():
				timer.Stop()
				return
			}
		}
	}

	if sessCtx.Err() != nil || s.pool.isStopped(sid) {
		return
	}
	// Deliver to DLQ and/or OnFailure destination on final failure.
	if fn.DeadLetterConfig != nil && fn.DeadLetterConfig.TargetArn != "" {
		dlqCtx, dlqCancel := context.WithTimeout(sessCtx, asyncSideEffectLimit)
		s.deliverDLQ(dlqCtx, sid, fn, fn.DeadLetterConfig.TargetArn, payload, errMsg)
		dlqCancel()
	}
	if sessCtx.Err() != nil || s.pool.isStopped(sid) {
		return
	}
	if cfg != nil && cfg.DestinationConfig != nil && cfg.DestinationConfig.OnFailure != nil && cfg.DestinationConfig.OnFailure.Destination != "" {
		var respPayload []byte
		if lastRes != nil && len(lastRes.Payload) > 0 {
			respPayload = lastRes.Payload
		} else if lastErr != nil {
			respPayload, _ = json.Marshal(map[string]string{"errorMessage": lastErr.Error(), "errorType": errType})
		}
		env := buildAsyncEnvelope(reqID, fn.FunctionArn, fn.Version, condition, errType, approxCount, payload, respPayload)
		destCtx, destCancel := context.WithTimeout(sessCtx, asyncSideEffectLimit)
		s.deliverDestination(destCtx, sid, fn, cfg.DestinationConfig.OnFailure.Destination, env)
		destCancel()
	}
}

func buildAsyncEnvelope(reqID, fnARN, version, condition, funcErr string, attemptCount int, reqPayload, respPayload []byte) map[string]any {
	var reqObj any = string(reqPayload)
	if json.Valid(reqPayload) {
		var tmp any
		if json.Unmarshal(reqPayload, &tmp) == nil {
			reqObj = tmp
		}
	}
	var respObj any = string(respPayload)
	if len(respPayload) == 0 {
		respObj = nil
	} else if json.Valid(respPayload) {
		var tmp any
		if json.Unmarshal(respPayload, &tmp) == nil {
			respObj = tmp
		}
	}
	if version == "" {
		version = "$LATEST"
	}
	respCtx := map[string]any{
		"statusCode":      200,
		"executedVersion": version,
	}
	if condition != "Success" && funcErr != "" {
		respCtx["functionError"] = funcErr
	}
	return map[string]any{
		"version":   "1.0",
		"timestamp": time.Now().UTC().Format(time.RFC3339Nano),
		"requestContext": map[string]any{
			"requestId":              reqID,
			"functionArn":            fnARN,
			"condition":              condition,
			"approximateInvokeCount": attemptCount,
		},
		"requestPayload":  reqObj,
		"responseContext": respCtx,
		"responsePayload": respObj,
	}
}

func (s *Service) invokeCreds(ctx context.Context, sid string, fn FunctionConfig) *sts.CallerIdentity {
	if s.pool != nil {
		if creds := s.pool.assumeCreds(ctx, sid, fn); creds != nil {
			return creds
		}
	}
	return nil
}

func (s *Service) callGatewayAsFn(ctx context.Context, sid string, fn FunctionConfig, service, method, path string, headers map[string]string, body []byte) (int, []byte, error) {
	if s.gw == nil {
		return 0, nil, fmt.Errorf("gateway not configured")
	}
	creds := s.invokeCreds(ctx, sid, fn)
	if creds == nil {
		return 0, nil, fmt.Errorf("missing execution role credentials for %s", fn.FunctionName)
	}
	req, err := http.NewRequestWithContext(gateway.WithInternalCall(ctx), method, path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if creds.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", creds.SessionToken)
	}
	gateway.SignRequestV4(req, body, creds.AccessKeyID, creds.SecretAccessKey, fn.Region, service, time.Now().UTC())
	rr := httptest.NewRecorder()
	s.gw.ServeHTTP(rr, req)
	return rr.Code, rr.Body.Bytes(), nil
}

func (s *Service) deliverDLQ(ctx context.Context, sid string, fn FunctionConfig, targetARN string, payload []byte, errMsg string) {
	if !validateDLQARN(targetARN, fn.AccountID, fn.Region) {
		return
	}
	svc, reg, acct, res, ok := parseTargetARN(targetARN)
	if !ok {
		return
	}
	if len(errMsg) > 1024 {
		errMsg = errMsg[:1024]
	}
	switch svc {
	case "sqs":
		qURL := fmt.Sprintf("http://127.0.0.1:4566/%s/%s", acct, res)
		body, _ := json.Marshal(map[string]any{
			"QueueUrl":    qURL,
			"MessageBody": string(payload),
			"MessageAttributes": map[string]any{
				"ErrorMessage": map[string]string{"DataType": "String", "StringValue": errMsg},
				"ErrorCode":    map[string]string{"DataType": "String", "StringValue": "200"},
				"RequestID":    map[string]string{"DataType": "String", "StringValue": shortRand(8)},
			},
		})
		status, _, err := s.callGatewayAsFn(ctx, sid, fn, "sqs", http.MethodPost, "/", map[string]string{
			"X-Amz-Target": "AmazonSQS.SendMessage",
			"Content-Type": "application/x-amz-json-1.0",
		}, body)
		if err != nil || status >= 400 {
			log.Printf("lambda deliverDLQ(%s) failed for %s: status=%d err=%v", targetARN, fn.FunctionName, status, err)
		}
	case "sns":
		form := url.Values{}
		form.Set("Action", "Publish")
		form.Set("Version", "2010-03-31")
		form.Set("TopicArn", targetARN)
		form.Set("Message", string(payload))
		form.Set("MessageAttributes.entry.1.Name", "ErrorMessage")
		form.Set("MessageAttributes.entry.1.Value.DataType", "String")
		form.Set("MessageAttributes.entry.1.Value.StringValue", errMsg)
		form.Set("MessageAttributes.entry.2.Name", "Region")
		form.Set("MessageAttributes.entry.2.Value.DataType", "String")
		form.Set("MessageAttributes.entry.2.Value.StringValue", reg)
		status, _, err := s.callGatewayAsFn(ctx, sid, fn, "sns", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-www-form-urlencoded",
		}, []byte(form.Encode()))
		if err != nil || status >= 400 {
			log.Printf("lambda deliverDLQ(%s) failed for %s: status=%d err=%v", targetARN, fn.FunctionName, status, err)
		}
	}
}

func (s *Service) deliverDestination(ctx context.Context, sid string, fn FunctionConfig, destARN string, envelope map[string]any) {
	if !validateDestinationARN(destARN, fn.AccountID, fn.Region) {
		return
	}
	svc, _, acct, res, ok := parseTargetARN(destARN)
	if !ok {
		return
	}
	raw, err := json.Marshal(envelope)
	if err != nil {
		return
	}
	switch svc {
	case "sqs":
		qURL := fmt.Sprintf("http://127.0.0.1:4566/%s/%s", acct, res)
		body, _ := json.Marshal(map[string]any{
			"QueueUrl":    qURL,
			"MessageBody": string(raw),
		})
		status, _, err := s.callGatewayAsFn(ctx, sid, fn, "sqs", http.MethodPost, "/", map[string]string{
			"X-Amz-Target": "AmazonSQS.SendMessage",
			"Content-Type": "application/x-amz-json-1.0",
		}, body)
		if err != nil || status >= 400 {
			log.Printf("lambda deliverDestination(%s) failed for %s: status=%d err=%v", destARN, fn.FunctionName, status, err)
		}
	case "sns":
		form := url.Values{}
		form.Set("Action", "Publish")
		form.Set("Version", "2010-03-31")
		form.Set("TopicArn", destARN)
		form.Set("Message", string(raw))
		status, _, err := s.callGatewayAsFn(ctx, sid, fn, "sns", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-www-form-urlencoded",
		}, []byte(form.Encode()))
		if err != nil || status >= 400 {
			log.Printf("lambda deliverDestination(%s) failed for %s: status=%d err=%v", destARN, fn.FunctionName, status, err)
		}
	case "events":
		busName := strings.TrimPrefix(res, "event-bus/")
		if busName == "" {
			busName = "default"
		}
		detailType := "Lambda Function Invocation Result - Success"
		if rc, ok := envelope["requestContext"].(map[string]any); ok && rc["condition"] != "Success" {
			detailType = "Lambda Function Invocation Result - Failure"
		}
		body, _ := json.Marshal(map[string]any{
			"Entries": []map[string]any{{
				"EventBusName": busName,
				"Source":       "lambda",
				"DetailType":   detailType,
				"Resources":    []string{fn.FunctionArn},
				"Detail":       string(raw),
			}},
		})
		status, _, err := s.callGatewayAsFn(ctx, sid, fn, "events", http.MethodPost, "/", map[string]string{
			"X-Amz-Target": "AWSEvents.PutEvents",
			"Content-Type": "application/x-amz-json-1.1",
		}, body)
		if err != nil || status >= 400 {
			log.Printf("lambda deliverDestination(%s) failed for %s: status=%d err=%v", destARN, fn.FunctionName, status, err)
		}
	case "lambda":
		afterFn := strings.TrimPrefix(res, "function:")
		targetName, qualifier, _ := strings.Cut(afterFn, ":")
		if targetName == "" || targetName == fn.FunctionName {
			// Avoid infinite self-invocation destination loops.
			return
		}
		invPath := "/2015-03-31/functions/" + url.PathEscape(targetName) + "/invocations"
		if qualifier != "" {
			invPath += "?Qualifier=" + url.QueryEscape(qualifier)
		}
		status, _, err := s.callGatewayAsFn(ctx, sid, fn, "lambda", http.MethodPost, invPath, map[string]string{
			"Content-Type":          "application/json",
			"X-Amz-Invocation-Type": "RequestResponse",
		}, raw)
		if err != nil || status >= 400 {
			log.Printf("lambda deliverDestination(%s) failed for %s: status=%d err=%v", destARN, fn.FunctionName, status, err)
		}
	}
}
