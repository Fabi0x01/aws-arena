package gateway

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func signedRESTReq(t *testing.T, method, target, service, region string, body []byte) *http.Request {
	t.Helper()
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	SignRequestV4(req, body, "AKIA1234567890123456", "secret", region, service, time.Now().UTC())
	return req
}

func TestClassifyFlociPackREST(t *testing.T) {
	cases := []struct {
		name       string
		method     string
		target     string
		service    string
		wantOp     string
		wantAction string
	}{
		{"bedrock list models", http.MethodGet, "/foundation-models", "bedrock", "ListFoundationModels", "bedrock:ListFoundationModels"},
		{"bedrock create guardrail", http.MethodPost, "/guardrails", "bedrock", "CreateGuardrail", "bedrock:CreateGuardrail"},
		{"bedrock runtime converse", http.MethodPost, "/model/anthropic.claude-3-5-sonnet-20241022-v2:0/converse", "bedrock", "Converse", "bedrock:Converse"},
		{"bedrock runtime invoke", http.MethodPost, "/model/meta.llama3/invoke", "bedrock-runtime", "InvokeModel", "bedrock:InvokeModel"},
		{"iot list things", http.MethodGet, "/things", "iot", "ListThings", "iot:ListThings"},
		{"iot create thing", http.MethodPost, "/things/sensor-1", "iot", "CreateThing", "iot:CreateThing"},
		{"iot create cert", http.MethodPost, "/keys-and-certificate", "iot", "CreateKeysAndCertificate", "iot:CreateKeysAndCertificate"},
		{"iot create policy", http.MethodPost, "/policies/dev-pol", "iot", "CreatePolicy", "iot:CreatePolicy"},
		{"iot create rule", http.MethodPost, "/rules/temp_alert", "iot", "CreateTopicRule", "iot:CreateTopicRule"},
		{"iotdata update shadow", http.MethodPost, "/things/sensor-1/shadow", "iotdata", "UpdateThingShadow", "iot:UpdateThingShadow"},
		{"iotdata publish", http.MethodPost, "/topics/sensors/temp", "iot-data", "Publish", "iot:Publish"},
		{"iotdata retained", http.MethodGet, "/retainedMessage", "iotdata", "ListRetainedMessages", "iot:ListRetainedMessages"},
		{"codeartifact list domains", http.MethodPost, "/v1/domains", "codeartifact", "ListDomains", "codeartifact:ListDomains"},
		{"codeartifact create repo", http.MethodPost, "/v1/repository?domain=d&repository=r", "codeartifact", "CreateRepository", "codeartifact:CreateRepository"},
		{"codeartifact auth token", http.MethodPost, "/v1/authorization-token?domain=d", "codeartifact", "GetAuthorizationToken", "codeartifact:GetAuthorizationToken"},
		{"lakeformation settings", http.MethodPost, "/GetDataLakeSettings", "lakeformation", "GetDataLakeSettings", "lakeformation:GetDataLakeSettings"},
		{"lakeformation grant", http.MethodPost, "/GrantPermissions", "lakeformation", "GrantPermissions", "lakeformation:GrantPermissions"},
		{"s3vectors query", http.MethodPost, "/QueryVectors", "s3vectors", "QueryVectors", "s3vectors:QueryVectors"},
		{"s3vectors tag", http.MethodPost, "/tags/arn%3Aaws%3As3vectors", "s3vectors", "TagResource", "s3vectors:TagResource"},
		{"s3tables list buckets", http.MethodGet, "/buckets", "s3tables", "ListTableBuckets", "s3tables:ListTableBuckets"},
		{"s3tables create table", http.MethodPut, "/tables/arn1/ns1", "s3tables", "CreateTable", "s3tables:CreateTable"},
		{"rds-data execute", http.MethodPost, "/Execute", "rds-data", "ExecuteStatement", "rds-data:ExecuteStatement"},
		{"rds-data begin tx", http.MethodPost, "/BeginTransaction", "rds-data", "BeginTransaction", "rds-data:BeginTransaction"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := signedRESTReq(t, tc.method, tc.target, tc.service, "us-east-1", []byte("{}"))
			p, err := ClassifyRequest(r, []byte("{}"))
			if err != nil {
				t.Fatalf("ClassifyRequest error: %v", err)
			}
			if p.Operation != tc.wantOp {
				t.Fatalf("op = %q, want %q", p.Operation, tc.wantOp)
			}
			if p.Action != tc.wantAction {
				t.Fatalf("action = %q, want %q", p.Action, tc.wantAction)
			}
			if p.Protocol != "rest-json" {
				t.Fatalf("protocol = %q, want rest-json", p.Protocol)
			}
		})
	}
}

func TestElasticBeanstalkOperationAlias(t *testing.T) {
	body := []byte("Operation=DescribeApplications&Version=2010-12-01")
	r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	SignRequestV4(r, body, "AKIA1234567890123456", "secret", "us-east-1", "elasticbeanstalk", time.Now().UTC())
	p, err := ClassifyRequest(r, body)
	if err != nil {
		t.Fatalf("ClassifyRequest error: %v", err)
	}
	if p.Operation != "DescribeApplications" {
		t.Fatalf("got op %q, want DescribeApplications", p.Operation)
	}
}

func TestIsGlobalServiceFlociPack(t *testing.T) {
	for _, svc := range []string{"globalaccelerator", "cur", "pricing", "bcm-data-exports", "bcm-pricing-calculator"} {
		if !isGlobalService(svc) {
			t.Errorf("expected %s to be global service", svc)
		}
	}
}

func TestExtractExecutionRoleARNsFlociPack(t *testing.T) {
	cases := []struct {
		service string
		op      string
		body    string
		want    string
	}{
		{"lakeformation", "RegisterResource", `{"RoleArn":"arn:aws:iam::111111111111:role/LFRole"}`, "arn:aws:iam::111111111111:role/LFRole"},
		{"iot", "CreateTopicRule", `{"roleArn":"arn:aws:iam::111111111111:role/IoTRole"}`, "arn:aws:iam::111111111111:role/IoTRole"},
		{"datasync", "CreateLocationS3", `{"S3Config":{"BucketAccessRoleArn":"arn:aws:iam::111111111111:role/DSRole"}}`, "arn:aws:iam::111111111111:role/DSRole"},
		{"transfer", "CreateUser", `{"Role":"arn:aws:iam::111111111111:role/TFRole"}`, "arn:aws:iam::111111111111:role/TFRole"},
		{"servicecatalog", "CreateConstraint", `{"RoleArn":"arn:aws:iam::111111111111:role/SCRole"}`, "arn:aws:iam::111111111111:role/SCRole"},
	}
	for _, tc := range cases {
		p := &ParsedRequest{Service: tc.service, Operation: tc.op}
		got := extractExecutionRoleARNs(nil, p, "111111111111", []byte(tc.body))
		if len(got) != 1 || got[0] != tc.want {
			t.Errorf("%s:%s got %v, want [%s]", tc.service, tc.op, got, tc.want)
		}
	}
}

func TestCodeArtifactUnsignedPassthrough(t *testing.T) {
	var gotPath, gotAuth string
	mockFloci := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.RequestURI()
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"name":"@demo/pkg"}`)
	}))
	defer mockFloci.Close()

	gw, _, sess, _, _, _ := setupTestGateway(t)
	gw.emu.SetBaseURL(sess.ID, mockFloci.URL)

	req := httptest.NewRequest(http.MethodGet, "/codeartifact/npm/my-domain/npm-store/@demo/pkg", nil)
	req.Header.Set("Authorization", "Bearer ca-tok-123")
	rr := httptest.NewRecorder()
	gw.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	if gotPath != "/codeartifact/npm/my-domain/npm-store/@demo/pkg" {
		t.Fatalf("got path %q", gotPath)
	}
	if gotAuth != "Bearer ca-tok-123" {
		t.Fatalf("got auth %q", gotAuth)
	}
	if !bytes.Contains(rr.Body.Bytes(), []byte("@demo/pkg")) {
		t.Fatalf("unexpected body: %s", rr.Body.String())
	}
}

func TestExtractS3ExtAndDynamoDBARNs(t *testing.T) {
	if got := extractS3ExtARNs("s3vectors", "us-east-1", "/CreateIndex", []byte(`{"vectorBucketName":"rag","indexName":"docs"}`)); len(got) != 1 || got[0] != "arn:aws:s3vectors:us-east-1:*:bucket/rag/index/docs" {
		t.Fatalf("s3vectors ARN mismatch: %v", got)
	}
	if got := extractS3ExtARNs("s3tables", "us-east-1", "/tables/analytics-tb", nil); len(got) != 1 || got[0] != "arn:aws:s3tables:us-east-1:*:bucket/analytics-tb" {
		t.Fatalf("s3tables ARN mismatch: %v", got)
	}
	pBatch := &ParsedRequest{Service: "dynamodb", Operation: "BatchGetItem", Region: "us-east-1"}
	extractJSONPayloadARNs(pBatch, "dynamodb", "us-east-1", map[string]any{"RequestItems": map[string]any{"Orders": map[string]any{}, "Users": map[string]any{}}})
	if len(pBatch.ResourceARNs) != 2 {
		t.Fatalf("expected 2 DynamoDB BatchGetItem ARNs, got %v", pBatch.ResourceARNs)
	}
	pTx := &ParsedRequest{Service: "dynamodb", Operation: "TransactWriteItems", Region: "us-east-1"}
	extractJSONPayloadARNs(pTx, "dynamodb", "us-east-1", map[string]any{"TransactItems": []any{map[string]any{"Put": map[string]any{"TableName": "Ledger"}}}})
	if len(pTx.ResourceARNs) != 1 || pTx.ResourceARNs[0] != "arn:aws:dynamodb:us-east-1:*:table/Ledger" {
		t.Fatalf("expected DynamoDB TransactWriteItems ARN, got %v", pTx.ResourceARNs)
	}
	pRest := &ParsedRequest{Service: "dynamodb", Operation: "RestoreTableFromBackup", Region: "us-east-1"}
	extractJSONPayloadARNs(pRest, "dynamodb", "us-east-1", map[string]any{"TargetTableName": "OrdersRestored"})
	if len(pRest.ResourceARNs) != 1 || pRest.ResourceARNs[0] != "arn:aws:dynamodb:us-east-1:*:table/OrdersRestored" {
		t.Fatalf("expected DynamoDB RestoreTableFromBackup ARN, got %v", pRest.ResourceARNs)
	}
}
