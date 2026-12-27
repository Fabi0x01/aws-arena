package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestM17CrossAccountKMSAndS3EvalAccountID(t *testing.T) {
	gw, _, sess, _, iamStore, eval := setupTestGateway(t)
	ctx := context.Background()

	acctA := "111111111111"
	acctB := "222222222222"
	roleBWithPol := "arn:aws:iam::" + acctB + ":role/Reader"
	roleBNoPol := "arn:aws:iam::" + acctB + ":role/NoPol"
	_, _ = iamStore.CreateRole(ctx, sess.ID, acctB, "Reader", iam.PolicyDoc{})
	_, _ = iamStore.CreateRole(ctx, sess.ID, acctB, "NoPol", iam.PolicyDoc{})
	_ = iamStore.PutInlinePolicy(ctx, sess.ID, roleBWithPol, "AllowAll", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"kms:Decrypt", "s3:GetObject"}, Resource: iam.StringOrSlice{"*"}}},
	})
	callerB, _ := gw.stsSvc.SeedPrincipal(ctx, sess.ID, acctB, roleBWithPol, false)
	callerBNoPol, _ := gw.stsSvc.SeedPrincipal(ctx, sess.ID, acctB, roleBNoPol, false)

	// 1. KMS key owned by acctA allowing roleBWithPol AND roleBNoPol.
	keyA := "arn:aws:kms:us-east-1:" + acctA + ":key/shared-k"
	_ = iamStore.SetResourcePolicy(ctx, sess.ID, keyA, iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"AWS": []string{roleBWithPol, roleBNoPol}},
			Action:    iam.StringOrSlice{"kms:Decrypt"},
			Resource:  iam.StringOrSlice{"*"},
		}},
	})
	// 2. KMS key owned by acctA without resource policy allowing acctB.
	privateKeyA := "arn:aws:kms:us-east-1:" + acctA + ":key/private-k"
	// 3. S3 bucket owned by acctA allowing acctB Reader, denying acctB on secret bucket.
	_ = iamStore.SetResourcePolicy(ctx, sess.ID, "arn:aws:s3::"+acctA+":cross-shared", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"AWS": roleBWithPol},
			Action:    iam.StringOrSlice{"s3:GetObject"},
			Resource:  iam.StringOrSlice{"arn:aws:s3:::cross-shared/*"},
		}},
	})
	_ = iamStore.SetResourcePolicy(ctx, sess.ID, "arn:aws:s3::"+acctA+":cross-deny", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Deny",
			Principal: map[string]any{"AWS": roleBWithPol},
			Action:    iam.StringOrSlice{"s3:GetObject"},
			Resource:  iam.StringOrSlice{"arn:aws:s3:::cross-deny/*"},
		}},
	})
	eval.Invalidate(sess.ID)

	gw.RegisterService("kms", handlerFunc(func(w http.ResponseWriter, _ *http.Request, _ *ParsedRequest, _ *sts.CallerIdentity) bool {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
		return true
	}))
	gw.RegisterService("s3", handlerFunc(func(w http.ResponseWriter, _ *http.Request, _ *ParsedRequest, _ *sts.CallerIdentity) bool {
		w.WriteHeader(http.StatusOK)
		return true
	}))

	callKMS := func(c *sts.CallerIdentity, keyARN string) int {
		body := `{"KeyId":"` + keyARN + `","CiphertextBlob":"AAAA"}`
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		req.Header.Set("X-Amz-Target", "TrentService.Decrypt")
		req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		SignRequestV4(req, []byte(body), c.AccessKeyID, c.SecretAccessKey, "us-east-1", "kms", time.Now().UTC())
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		return rec.Code
	}
	callS3Get := func(c *sts.CallerIdentity, bucket string) int {
		req := httptest.NewRequest(http.MethodGet, "/"+bucket+"/obj.txt", nil)
		SignRequestV4(req, nil, c.AccessKeyID, c.SecretAccessKey, "us-east-1", "s3", time.Now().UTC())
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		return rec.Code
	}

	if code := callKMS(callerB, keyA); code != http.StatusOK {
		t.Fatalf("expected cross-account KMS Decrypt with both policies allowed (200), got %d", code)
	}
	if code := callKMS(callerBNoPol, keyA); code != http.StatusForbidden {
		t.Fatalf("expected cross-account KMS Decrypt without identity policy denied (403), got %d", code)
	}
	if code := callKMS(callerB, privateKeyA); code != http.StatusForbidden {
		t.Fatalf("expected cross-account KMS Decrypt without resource policy denied (403), got %d", code)
	}
	if code := callS3Get(callerB, "cross-shared"); code != http.StatusOK {
		t.Fatalf("expected cross-account S3 GetObject allowed (200), got %d", code)
	}
	if code := callS3Get(callerB, "cross-deny"); code != http.StatusForbidden {
		t.Fatalf("expected cross-account S3 GetObject denied by owner bucket policy (403), got %d", code)
	}
}

func TestM17ResourcePolicyInterceptionBugsAndPostSuccessCommit(t *testing.T) {
	gw, _, sess, caller, iamStore, eval := setupTestGateway(t)
	ctx := context.Background()

	_ = iamStore.PutInlinePolicy(ctx, sess.ID, caller.PrincipalARN, "AllowAll", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"sqs:*", "sns:*", "kms:*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	// Allow cross-account SQS/SNS target resource policy evaluation for this test.
	_ = iamStore.SetResourcePolicy(ctx, sess.ID, "arn:aws:sqs:us-west-2:222222222222:attr12", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"AWS": caller.PrincipalARN}, Action: iam.StringOrSlice{"sqs:SetQueueAttributes"}, Resource: iam.StringOrSlice{"*"}}},
	})
	_ = iamStore.SetResourcePolicy(ctx, sess.ID, "arn:aws:sns:us-east-1:222222222222:alerts", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"AWS": caller.PrincipalARN}, Action: iam.StringOrSlice{"sns:SetTopicAttributes"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sess.ID)

	var sqsStatus, snsStatus int = http.StatusOK, http.StatusOK
	gw.RegisterService("sqs", handlerFunc(func(w http.ResponseWriter, _ *http.Request, _ *ParsedRequest, _ *sts.CallerIdentity) bool {
		w.WriteHeader(sqsStatus)
		return true
	}))
	gw.RegisterService("sns", handlerFunc(func(w http.ResponseWriter, _ *http.Request, _ *ParsedRequest, _ *sts.CallerIdentity) bool {
		w.WriteHeader(snsStatus)
		return true
	}))

	polJSON := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"sqs:SendMessage","Resource":"*"}]}`

	// 1. SQS SetQueueAttributes with Attribute.12 (beyond old limit of 10) and QueueUrl carrying target region/account.
	sqsForm := url.Values{
		"Action":             {"SetQueueAttributes"},
		"QueueUrl":           {"https://sqs.us-west-2.amazonaws.com/222222222222/attr12"},
		"Attribute.12.Name":  {"Policy"},
		"Attribute.12.Value": {polJSON},
	}.Encode()
	sqsReq := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(sqsForm))
	sqsReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	SignRequestV4(sqsReq, []byte(sqsForm), caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "sqs", time.Now().UTC())
	sqsRec := httptest.NewRecorder()
	gw.ServeHTTP(sqsRec, sqsReq)
	if sqsRec.Code != http.StatusOK {
		t.Fatalf("expected SQS SetQueueAttributes 200, got %d: %s", sqsRec.Code, sqsRec.Body.String())
	}
	if pol, _ := iamStore.GetResourcePolicy(ctx, sess.ID, "arn:aws:sqs:us-west-2:222222222222:attr12"); pol == nil || len(pol.Statement) != 1 || pol.Statement[0].Action[0] != "sqs:SendMessage" {
		t.Fatalf("expected SQS Attribute.12 policy stored under target region/account ARN, got %+v", pol)
	}

	// 2. SQS failure (400) MUST NOT overwrite/persist a ghost policy.
	sqsStatus = http.StatusBadRequest
	failForm := url.Values{
		"Action":            {"SetQueueAttributes"},
		"QueueUrl":          {"http://127.0.0.1:4566/111111111111/ghost-q"},
		"Attribute.1.Name":  {"Policy"},
		"Attribute.1.Value": {polJSON},
	}.Encode()
	failReq := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(failForm))
	failReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	SignRequestV4(failReq, []byte(failForm), caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "sqs", time.Now().UTC())
	failRec := httptest.NewRecorder()
	gw.ServeHTTP(failRec, failReq)
	if failRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 from mock SQS, got %d", failRec.Code)
	}
	if pol, _ := iamStore.GetResourcePolicy(ctx, sess.ID, "arn:aws:sqs:us-east-1:111111111111:ghost-q"); pol != nil {
		t.Fatalf("expected failed SQS SetQueueAttributes NOT to persist ghost policy, got %+v", pol)
	}

	// 3. SNS SetTopicAttributes preserves target account ID in TopicArn.
	snsPolJSON := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"sns:Publish","Resource":"*"}]}`
	snsForm := url.Values{
		"Action":         {"SetTopicAttributes"},
		"TopicArn":       {"arn:aws:sns:us-east-1:222222222222:alerts"},
		"AttributeName":  {"Policy"},
		"AttributeValue": {snsPolJSON},
	}.Encode()
	snsReq := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(snsForm))
	snsReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	SignRequestV4(snsReq, []byte(snsForm), caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "sns", time.Now().UTC())
	snsRec := httptest.NewRecorder()
	gw.ServeHTTP(snsRec, snsReq)
	if snsRec.Code != http.StatusOK {
		t.Fatalf("expected SNS SetTopicAttributes 200, got %d: %s", snsRec.Code, snsRec.Body.String())
	}
	if pol, _ := iamStore.GetResourcePolicy(ctx, sess.ID, "arn:aws:sns:us-east-1:222222222222:alerts"); pol == nil || len(pol.Statement) != 1 || pol.Statement[0].Action[0] != "sns:Publish" {
		t.Fatalf("expected SNS policy stored under target account 222222222222, got %+v", pol)
	}

	// 4. SNS failure (404) MUST NOT persist ghost policy.
	snsStatus = http.StatusNotFound
	snsFailForm := url.Values{
		"Action":         {"SetTopicAttributes"},
		"TopicArn":       {"arn:aws:sns:us-east-1:111111111111:ghost-topic"},
		"AttributeName":  {"Policy"},
		"AttributeValue": {snsPolJSON},
	}.Encode()
	snsFailReq := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(snsFailForm))
	snsFailReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	SignRequestV4(snsFailReq, []byte(snsFailForm), caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "sns", time.Now().UTC())
	snsFailRec := httptest.NewRecorder()
	gw.ServeHTTP(snsFailRec, snsFailReq)
	if snsFailRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 from mock SNS, got %d", snsFailRec.Code)
	}
	if pol, _ := iamStore.GetResourcePolicy(ctx, sess.ID, "arn:aws:sns:us-east-1:111111111111:ghost-topic"); pol != nil {
		t.Fatalf("expected failed SNS SetTopicAttributes NOT to persist ghost policy, got %+v", pol)
	}

	// 5. KMS empty-account ARN MUST be rejected with 403 on PutKeyPolicy and GetKeyPolicy.
	for _, target := range []string{"TrentService.PutKeyPolicy", "TrentService.GetKeyPolicy"} {
		body := `{"KeyId":"arn:aws:kms:us-east-1::key/k-1","Policy":"{\"Version\":\"2012-10-17\",\"Statement\":[]}"}`
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		req.Header.Set("X-Amz-Target", target)
		req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		SignRequestV4(req, []byte(body), caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "kms", time.Now().UTC())
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected %s with empty-account KMS ARN rejected (403), got %d: %s", target, rec.Code, rec.Body.String())
		}
	}

	// 6. SQS/SNS query-string fallback (empty body, params in URL query).
	sqsStatus = http.StatusOK
	snsStatus = http.StatusOK
	qsSQS := url.Values{
		"Action":            {"SetQueueAttributes"},
		"QueueUrl":          {"http://127.0.0.1:4566/111111111111/qs-q"},
		"Attribute.1.Name":  {"Policy"},
		"Attribute.1.Value": {polJSON},
	}.Encode()
	qsSQSReq := httptest.NewRequest(http.MethodGet, "/?"+qsSQS, nil)
	SignRequestV4(qsSQSReq, nil, caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "sqs", time.Now().UTC())
	qsSQSRec := httptest.NewRecorder()
	gw.ServeHTTP(qsSQSRec, qsSQSReq)
	if qsSQSRec.Code != http.StatusOK {
		t.Fatalf("expected GET SQS SetQueueAttributes 200, got %d: %s", qsSQSRec.Code, qsSQSRec.Body.String())
	}
	if pol, _ := iamStore.GetResourcePolicy(ctx, sess.ID, "arn:aws:sqs:us-east-1:111111111111:qs-q"); pol == nil || len(pol.Statement) != 1 {
		t.Fatalf("expected SQS query-string policy persisted, got %+v", pol)
	}

	qsSNS := url.Values{
		"Action":         {"SetTopicAttributes"},
		"TopicArn":       {"arn:aws:sns:us-east-1:111111111111:qs-topic"},
		"AttributeName":  {"Policy"},
		"AttributeValue": {snsPolJSON},
	}.Encode()
	qsSNSReq := httptest.NewRequest(http.MethodGet, "/?"+qsSNS, nil)
	SignRequestV4(qsSNSReq, nil, caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "sns", time.Now().UTC())
	qsSNSRec := httptest.NewRecorder()
	gw.ServeHTTP(qsSNSRec, qsSNSReq)
	if qsSNSRec.Code != http.StatusOK {
		t.Fatalf("expected GET SNS SetTopicAttributes 200, got %d: %s", qsSNSRec.Code, qsSNSRec.Body.String())
	}
	if pol, _ := iamStore.GetResourcePolicy(ctx, sess.ID, "arn:aws:sns:us-east-1:111111111111:qs-topic"); pol == nil || len(pol.Statement) != 1 {
		t.Fatalf("expected SNS query-string policy persisted, got %+v", pol)
	}
}

func TestM17CrossAccountMemberToManagementSCPDenied(t *testing.T) {
	gw, _, sess, _, iamStore, eval := setupTestGateway(t)
	ctx := context.Background()

	mgmtAcct := "111111111111"
	memberAcct := "222222222222"
	memberRole := "arn:aws:iam::" + memberAcct + ":role/MemberAdmin"
	_, _ = iamStore.CreateRole(ctx, sess.ID, memberAcct, "MemberAdmin", iam.PolicyDoc{})
	_ = iamStore.PutInlinePolicy(ctx, sess.ID, memberRole, "All", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	// Management account KMS key explicitly allows memberRole.
	mgmtKey := "arn:aws:kms:us-east-1:" + mgmtAcct + ":key/mgmt-shared"
	_ = iamStore.SetResourcePolicy(ctx, sess.ID, mgmtKey, iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"AWS": memberRole},
			Action:    iam.StringOrSlice{"kms:Decrypt"},
			Resource:  iam.StringOrSlice{"*"},
		}},
	})
	eval.Invalidate(sess.ID)
	memberCaller, _ := gw.stsSvc.SeedPrincipal(ctx, sess.ID, memberAcct, memberRole, false)

	allowAll := iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	}
	denyKMS := iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Deny", Action: iam.StringOrSlice{"kms:Decrypt"}, Resource: iam.StringOrSlice{"*"}}},
	}
	gw.SetSCPLookup(func(_ context.Context, _, acctID string) (string, [][]iam.PolicyDoc, error) {
		if acctID == memberAcct {
			return mgmtAcct, [][]iam.PolicyDoc{{allowAll, denyKMS}}, nil
		}
		return mgmtAcct, nil, nil
	})
	gw.RegisterService("kms", handlerFunc(func(w http.ResponseWriter, _ *http.Request, _ *ParsedRequest, _ *sts.CallerIdentity) bool {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
		return true
	}))

	body := `{"KeyId":"` + mgmtKey + `","CiphertextBlob":"AAAA"}`
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	req.Header.Set("X-Amz-Target", "TrentService.Decrypt")
	req.Header.Set("Content-Type", "application/x-amz-json-1.1")
	SignRequestV4(req, []byte(body), memberCaller.AccessKeyID, memberCaller.SecretAccessKey, "us-east-1", "kms", time.Now().UTC())
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected member→mgmt cross-account KMS Decrypt DENIED by member SCP (403), got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestM17ExtraResourcePoliciesSQSQueryAndSuspendedAccount(t *testing.T) {
	gw, _, sess, caller, iamStore, eval := setupTestGateway(t)
	ctx := context.Background()

	acctA := caller.AccountID // 111111111111
	acctB := "222222222222"
	_ = iamStore.PutInlinePolicy(ctx, sess.ID, caller.PrincipalARN, "AllowAll", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	roleB := "arn:aws:iam::" + acctB + ":role/Member"
	_, _ = iamStore.CreateRole(ctx, sess.ID, acctB, "Member", iam.PolicyDoc{})
	_ = iamStore.PutInlinePolicy(ctx, sess.ID, roleB, "AllowAll", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	callerB, _ := gw.stsSvc.SeedPrincipal(ctx, sess.ID, acctB, roleB, false)
	// Resource policy on cross-account SQS queue owned by acctB, accessed via GET query string.
	crossQARN := "arn:aws:sqs:us-west-2:" + acctB + ":qs-cross"
	_ = iamStore.SetResourcePolicy(ctx, sess.ID, crossQARN, iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"AWS": caller.PrincipalARN},
			Action:    iam.StringOrSlice{"sqs:SendMessage"},
			Resource:  iam.StringOrSlice{"*"},
		}},
	})
	eval.Invalidate(sess.ID)

	smStatus, evStatus, lgStatus := http.StatusOK, http.StatusOK, http.StatusOK
	gw.RegisterService("secretsmanager", handlerFunc(func(w http.ResponseWriter, _ *http.Request, _ *ParsedRequest, _ *sts.CallerIdentity) bool {
		w.WriteHeader(smStatus)
		_, _ = w.Write([]byte(`{}`))
		return true
	}))
	gw.RegisterService("events", handlerFunc(func(w http.ResponseWriter, _ *http.Request, _ *ParsedRequest, _ *sts.CallerIdentity) bool {
		w.WriteHeader(evStatus)
		_, _ = w.Write([]byte(`{}`))
		return true
	}))
	gw.RegisterService("logs", handlerFunc(func(w http.ResponseWriter, _ *http.Request, _ *ParsedRequest, _ *sts.CallerIdentity) bool {
		w.WriteHeader(lgStatus)
		_, _ = w.Write([]byte(`{}`))
		return true
	}))
	gw.RegisterService("sqs", handlerFunc(func(w http.ResponseWriter, _ *http.Request, _ *ParsedRequest, _ *sts.CallerIdentity) bool {
		w.WriteHeader(http.StatusOK)
		return true
	}))
	gw.RegisterService("organizations", handlerFunc(func(w http.ResponseWriter, _ *http.Request, _ *ParsedRequest, _ *sts.CallerIdentity) bool {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
		return true
	}))

	postJSON := func(c *sts.CallerIdentity, svc, target, body string) int {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		req.Header.Set("X-Amz-Target", target)
		req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		SignRequestV4(req, []byte(body), c.AccessKeyID, c.SecretAccessKey, "us-east-1", svc, time.Now().UTC())
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		return rec.Code
	}

	// 1. secretsmanager PutResourcePolicy (success + failure no-ghost) + DeleteResourcePolicy.
	smARN := "arn:aws:secretsmanager:us-east-1:" + acctA + ":secret:db-pass"
	smBody := `{"SecretId":"db-pass","ResourcePolicy":"{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Principal\":\"*\",\"Action\":\"secretsmanager:GetSecretValue\",\"Resource\":\"*\"}]}"}`
	if code := postJSON(caller, "secretsmanager", "secretsmanager.PutResourcePolicy", smBody); code != http.StatusOK {
		t.Fatalf("secretsmanager PutResourcePolicy failed: %d", code)
	}
	if pol, _ := iamStore.GetResourcePolicy(ctx, sess.ID, smARN); pol == nil || len(pol.Statement) != 1 {
		t.Fatalf("expected secretsmanager resource policy persisted, got %+v", pol)
	}
	smStatus = http.StatusBadRequest
	smGhost := `{"SecretId":"ghost-sec","ResourcePolicy":"{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Principal\":\"*\",\"Action\":\"secretsmanager:GetSecretValue\",\"Resource\":\"*\"}]}"}`
	_ = postJSON(caller, "secretsmanager", "secretsmanager.PutResourcePolicy", smGhost)
	if pol, _ := iamStore.GetResourcePolicy(ctx, sess.ID, "arn:aws:secretsmanager:us-east-1:"+acctA+":secret:ghost-sec"); pol != nil {
		t.Fatalf("expected failed secretsmanager PutResourcePolicy NOT to persist ghost policy")
	}
	smStatus = http.StatusOK
	if code := postJSON(caller, "secretsmanager", "secretsmanager.DeleteResourcePolicy", `{"SecretId":"db-pass"}`); code != http.StatusOK {
		t.Fatalf("secretsmanager DeleteResourcePolicy failed: %d", code)
	}
	if pol, _ := iamStore.GetResourcePolicy(ctx, sess.ID, smARN); pol != nil {
		t.Fatalf("expected secretsmanager resource policy deleted, got %+v", pol)
	}

	// 2. events PutPermission (StatementId + Policy) + RemovePermission.
	busARN := "arn:aws:events:us-east-1:" + acctA + ":event-bus/app-bus"
	evPut := `{"EventBusName":"app-bus","StatementId":"allow-b","Action":"events:PutEvents","Principal":"222222222222"}`
	if code := postJSON(caller, "events", "AWSEvents.PutPermission", evPut); code != http.StatusOK {
		t.Fatalf("events PutPermission failed: %d", code)
	}
	if pol, _ := iamStore.GetResourcePolicy(ctx, sess.ID, busARN); pol == nil || len(pol.Statement) != 1 || pol.Statement[0].Sid != "allow-b" {
		t.Fatalf("expected events bus policy persisted, got %+v", pol)
	}
	evStatus = http.StatusBadRequest
	_ = postJSON(caller, "events", "AWSEvents.PutPermission", `{"EventBusName":"ghost-bus","StatementId":"g","Action":"events:PutEvents","Principal":"222222222222"}`)
	if pol, _ := iamStore.GetResourcePolicy(ctx, sess.ID, "arn:aws:events:us-east-1:"+acctA+":event-bus/ghost-bus"); pol != nil {
		t.Fatalf("expected failed events PutPermission NOT to persist ghost policy")
	}
	evStatus = http.StatusOK
	if code := postJSON(caller, "events", "AWSEvents.RemovePermission", `{"EventBusName":"app-bus","StatementId":"allow-b"}`); code != http.StatusOK {
		t.Fatalf("events RemovePermission failed: %d", code)
	}
	if pol, _ := iamStore.GetResourcePolicy(ctx, sess.ID, busARN); pol != nil {
		t.Fatalf("expected events bus policy removed, got %+v", pol)
	}

	// 3. logs PutResourcePolicy + DeleteResourcePolicy.
	lgARN := "arn:aws:logs:us-east-1:" + acctA + ":resource-policy:cw-pol"
	lgPut := `{"policyName":"cw-pol","policyDocument":"{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Principal\":\"*\",\"Action\":\"logs:PutLogEvents\",\"Resource\":\"*\"}]}"}`
	if code := postJSON(caller, "logs", "Logs_20140328.PutResourcePolicy", lgPut); code != http.StatusOK {
		t.Fatalf("logs PutResourcePolicy failed: %d", code)
	}
	if pol, _ := iamStore.GetResourcePolicy(ctx, sess.ID, lgARN); pol == nil || len(pol.Statement) != 1 {
		t.Fatalf("expected logs resource policy persisted, got %+v", pol)
	}
	lgStatus = http.StatusBadRequest
	_ = postJSON(caller, "logs", "Logs_20140328.PutResourcePolicy", `{"policyName":"ghost-pol","policyDocument":"{\"Version\":\"2012-10-17\",\"Statement\":[]}"}`)
	if pol, _ := iamStore.GetResourcePolicy(ctx, sess.ID, "arn:aws:logs:us-east-1:"+acctA+":resource-policy:ghost-pol"); pol != nil {
		t.Fatalf("expected failed logs PutResourcePolicy NOT to persist ghost policy")
	}
	lgStatus = http.StatusOK
	if code := postJSON(caller, "logs", "Logs_20140328.DeleteResourcePolicy", `{"policyName":"cw-pol"}`); code != http.StatusOK {
		t.Fatalf("logs DeleteResourcePolicy failed: %d", code)
	}
	if pol, _ := iamStore.GetResourcePolicy(ctx, sess.ID, lgARN); pol != nil {
		t.Fatalf("expected logs resource policy deleted, got %+v", pol)
	}

	// 4. SQS GET/query-string QueueUrl resolves target account/region into ResourceARNs.
	qsSend := url.Values{
		"Action":      {"SendMessage"},
		"QueueUrl":    {"https://sqs.us-west-2.amazonaws.com/" + acctB + "/qs-cross"},
		"MessageBody": {"hi"},
	}.Encode()
	qsReq := httptest.NewRequest(http.MethodGet, "/?"+qsSend, nil)
	SignRequestV4(qsReq, nil, caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "sqs", time.Now().UTC())
	qsRec := httptest.NewRecorder()
	gw.ServeHTTP(qsRec, qsReq)
	if qsRec.Code != http.StatusOK {
		t.Fatalf("expected cross-account SQS GET SendMessage allowed via resolved QueueUrl resource policy (200), got %d: %s", qsRec.Code, qsRec.Body.String())
	}
	qsDenied := url.Values{
		"Action":      {"SendMessage"},
		"QueueUrl":    {"https://sqs.us-west-2.amazonaws.com/" + acctB + "/qs-private"},
		"MessageBody": {"hi"},
	}.Encode()
	qdReq := httptest.NewRequest(http.MethodGet, "/?"+qsDenied, nil)
	SignRequestV4(qdReq, nil, caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "sqs", time.Now().UTC())
	qdRec := httptest.NewRecorder()
	gw.ServeHTTP(qdRec, qdReq)
	if qdRec.Code != http.StatusForbidden {
		t.Fatalf("expected cross-account SQS GET SendMessage to unshared queue denied (403), got %d: %s", qdRec.Code, qdRec.Body.String())
	}

	// 5. Suspended account enforcement in gateway: block suspended caller & suspended cross-account target,
	//    while preserving organizations:DescribeAccount from management account.
	gw.SetAccountValidator(func(_ context.Context, _, a string) bool {
		return a != acctB
	})
	if code := postJSON(callerB, "secretsmanager", "secretsmanager.ListSecrets", `{}`); code != http.StatusForbidden {
		t.Fatalf("expected 403 for SUSPENDED caller account, got %d", code)
	}
	qSuspReq := httptest.NewRequest(http.MethodGet, "/?"+qsSend, nil)
	SignRequestV4(qSuspReq, nil, caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "sqs", time.Now().UTC())
	qSuspRec := httptest.NewRecorder()
	gw.ServeHTTP(qSuspRec, qSuspReq)
	if qSuspRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 targeting SUSPENDED cross-account resource, got %d", qSuspRec.Code)
	}
	if code := postJSON(caller, "organizations", "AWSOrganizationsV20161128.DescribeAccount", `{"AccountId":"`+acctB+`"}`); code != http.StatusOK {
		t.Fatalf("expected management account organizations:DescribeAccount allowed (200) on suspended member, got %d", code)
	}

	// 6. Cross-account and empty-account ARN guards on secretsmanager & events overlays, plus empty Principal rejection.
	gw.SetAccountValidator(nil)
	_ = iamStore.SetResourcePolicy(ctx, sess.ID, "arn:aws:secretsmanager:us-east-1:"+acctB+":secret:other", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"AWS": caller.PrincipalARN},
			Action:    iam.StringOrSlice{"secretsmanager:*"},
			Resource:  iam.StringOrSlice{"*"},
		}},
	})
	_ = iamStore.SetResourcePolicy(ctx, sess.ID, "arn:aws:events:us-east-1:"+acctB+":event-bus/other", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"AWS": caller.PrincipalARN},
			Action:    iam.StringOrSlice{"events:*"},
			Resource:  iam.StringOrSlice{"*"},
		}},
	})
	eval.Invalidate(sess.ID)
	for _, tc := range []struct {
		svc, target, body string
		want              int
	}{
		{"secretsmanager", "secretsmanager.PutResourcePolicy", `{"SecretId":"arn:aws:secretsmanager:us-east-1:` + acctB + `:secret:other","ResourcePolicy":"{\"Version\":\"2012-10-17\",\"Statement\":[]}"}`, http.StatusForbidden},
		{"secretsmanager", "secretsmanager.PutResourcePolicy", `{"SecretId":"arn:aws:secretsmanager:us-east-1::secret:empty","ResourcePolicy":"{\"Version\":\"2012-10-17\",\"Statement\":[]}"}`, http.StatusForbidden},
		{"secretsmanager", "secretsmanager.DeleteResourcePolicy", `{"SecretId":"arn:aws:secretsmanager:us-east-1:` + acctB + `:secret:other"}`, http.StatusForbidden},
		{"secretsmanager", "secretsmanager.DeleteResourcePolicy", `{"SecretId":"arn:aws:secretsmanager:us-east-1::secret:empty"}`, http.StatusForbidden},
		{"events", "AWSEvents.PutPermission", `{"EventBusName":"arn:aws:events:us-east-1:` + acctB + `:event-bus/other","StatementId":"x","Action":"events:PutEvents","Principal":"` + acctA + `"}`, http.StatusForbidden},
		{"events", "AWSEvents.PutPermission", `{"EventBusName":"arn:aws:events:us-east-1::event-bus/empty","StatementId":"x","Action":"events:PutEvents","Principal":"` + acctA + `"}`, http.StatusForbidden},
		{"events", "AWSEvents.RemovePermission", `{"EventBusName":"arn:aws:events:us-east-1:` + acctB + `:event-bus/other","StatementId":"x"}`, http.StatusForbidden},
		{"events", "AWSEvents.RemovePermission", `{"EventBusName":"arn:aws:events:us-east-1::event-bus/empty","RemoveAllPermissions":true}`, http.StatusForbidden},
		{"events", "AWSEvents.PutPermission", `{"EventBusName":"app-bus","StatementId":"no-prin","Action":"events:PutEvents"}`, http.StatusBadRequest},
	} {
		if code := postJSON(caller, tc.svc, tc.target, tc.body); code != tc.want {
			t.Fatalf("%s (%s) expected %d, got %d", tc.target, tc.body, tc.want, code)
		}
	}
}
