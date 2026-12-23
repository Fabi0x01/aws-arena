package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type stubServiceHandler struct {
	fn func(w http.ResponseWriter, r *http.Request, p *ParsedRequest, c *sts.CallerIdentity) bool
}

func (s stubServiceHandler) HandleAWS(w http.ResponseWriter, r *http.Request, p *ParsedRequest, c *sts.CallerIdentity) bool {
	return s.fn(w, r, p, c)
}

func TestUnsignedPublicEndpointsAndSecurityBoundary(t *testing.T) {
	gw, _, _, _, _, _ := setupTestGateway(t)

	gw.RegisterService("sso-oidc", stubServiceHandler{fn: func(w http.ResponseWriter, _ *http.Request, p *ParsedRequest, _ *sts.CallerIdentity) bool {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"op":"` + p.Operation + `"}`))
		return true
	}})
	gw.RegisterService("portal.sso", stubServiceHandler{fn: func(w http.ResponseWriter, _ *http.Request, p *ParsedRequest, _ *sts.CallerIdentity) bool {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"op":"` + p.Operation + `"}`))
		return true
	}})
	gw.RegisterService("cognito-identity", stubServiceHandler{fn: func(w http.ResponseWriter, _ *http.Request, p *ParsedRequest, _ *sts.CallerIdentity) bool {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"op":"` + p.Operation + `","region":"` + p.Region + `"}`))
		return true
	}})

	// Unsigned sso-oidc RegisterClient -> 200
	rr := httptest.NewRecorder()
	gw.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/client/register", strings.NewReader(`{"clientName":"cli"}`)))
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "RegisterClient") {
		t.Fatalf("expected sso-oidc RegisterClient 200, got %d: %s", rr.Code, rr.Body.String())
	}

	// Unsigned portal.sso ListAccounts -> 200
	rr = httptest.NewRecorder()
	gw.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/assignment/accounts", nil))
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "ListAccounts") {
		t.Fatalf("expected portal.sso ListAccounts 200, got %d: %s", rr.Code, rr.Body.String())
	}

	// Unsigned cognito-identity GetId -> 200 with region extracted from IdentityPoolId
	rr = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"IdentityPoolId":"eu-west-1:abc-123"}`))
	req.Header.Set("X-Amz-Target", "AWSCognitoIdentityService.GetId")
	gw.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"eu-west-1"`) {
		t.Fatalf("expected cognito-identity GetId 200 eu-west-1, got %d: %s", rr.Code, rr.Body.String())
	}

	// Unsigned normal AWS call must still be rejected with 403 InvalidSignature.
	rr = httptest.NewRecorder()
	gw.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/some-bucket", nil))
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected unsigned S3 call 403, got %d: %s", rr.Code, rr.Body.String())
	}
}

func TestExtractSQLTableRefs(t *testing.T) {
	refs := extractSQLTableRefs("SELECT * FROM `secret_db`.`secret_tbl` a JOIN other_tbl b ON a.id = b.id", "analytics")
	if len(refs) != 2 {
		t.Fatalf("expected 2 refs, got %+v", refs)
	}
	if refs[0].db != "secret_db" || refs[0].table != "secret_tbl" {
		t.Fatalf("unexpected ref[0]: %+v", refs[0])
	}
	if refs[1].db != "analytics" || refs[1].table != "other_tbl" {
		t.Fatalf("unexpected ref[1]: %+v", refs[1])
	}
}

func TestP0ProtocolAndKMSGrantIsolation(t *testing.T) {
	// dynamodbstreams -> dynamodb IAM action prefix + StreamArn extraction
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.Header.Set("X-Amz-Target", "DynamoDBStreams_20120810.GetRecords")
	body := []byte(`{"StreamArn":"arn:aws:dynamodb:us-east-1:111111111111:table/orders/stream/2026"}`)
	SignRequestV4(req, body, "AKIAEXAMPLE", "SECRETEXAMPLE", "us-east-1", "dynamodbstreams", time.Now().UTC())
	parsed, err := ClassifyRequest(req, body)
	if err != nil {
		t.Fatalf("ClassifyRequest dynamodbstreams: %v", err)
	}
	if parsed.Action != "dynamodb:GetRecords" {
		t.Fatalf("expected dynamodb:GetRecords, got %s", parsed.Action)
	}
	if len(parsed.ResourceARNs) == 0 || !strings.Contains(parsed.ResourceARNs[0], "/stream/") {
		t.Fatalf("expected StreamArn extracted, got %+v", parsed.ResourceARNs)
	}

	// SecurityHub, ResourceGroups, RAM, X-Ray classifications
	if got := classifySecurityHubOp(http.MethodPost, "/insights"); got != "CreateInsight" {
		t.Fatalf("expected CreateInsight, got %s", got)
	}
	if got := classifyResourceGroupsOp(http.MethodPost, "/group-resources"); got != "GroupResources" {
		t.Fatalf("expected GroupResources, got %s", got)
	}
	if got := classifyRAMOp(http.MethodPost, "/getresourcepolicies"); got != "GetResourcePolicies" {
		t.Fatalf("expected GetResourcePolicies, got %s", got)
	}
	xr := httptest.NewRequest(http.MethodPost, "/TelemetryRecords", nil)
	xp := &ParsedRequest{Region: "us-east-1"}
	classifyXRay(xr, xp)
	if xp.Operation != "PutTelemetryRecords" {
		t.Fatalf("expected PutTelemetryRecords, got %s", xp.Operation)
	}

	// KMS PutKeyPolicy preserves grants; GetKeyPolicy filters synthetic grant statements; aliases persist in SQLite.
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "kmsg-p0.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	iamStore := iam.NewStore(st)
	eval := iam.NewEvaluator(iamStore)
	gw1 := New(Config{}, nil, nil, nil, iamStore, eval, nil, st, nil)

	sid, acct, reg := "s1", "111111111111", "us-east-1"
	keyARN := "arn:aws:kms:us-east-1:111111111111:key/k-1234"
	gw1.applyKMSPostResponse(ctx, sid, acct, &ParsedRequest{
		Service: "kms", Operation: "CreateAlias", Region: reg,
		RawBody: []byte(`{"AliasName":"alias/persist","TargetKeyId":"k-1234"}`),
	}, nil)
	// Fresh Gateway instance reads alias back from SQLite.
	gw2 := New(Config{}, nil, nil, nil, iamStore, eval, nil, st, nil)
	if got := gw2.resolveKMSAlias(sid, acct, reg, "alias/persist"); got != keyARN {
		t.Fatalf("expected persisted alias -> %s, got %s", keyARN, got)
	}

	gw2.applyKMSPostResponse(ctx, sid, acct, &ParsedRequest{
		Service: "kms", Operation: "CreateGrant", Region: reg,
		RawBody: []byte(`{"KeyId":"k-1234","GranteePrincipal":"arn:aws:iam::111111111111:role/r1","Operations":["Decrypt"]}`),
	}, []byte(`{"GrantId":"g-999"}`))

	// PutKeyPolicy must keep arena-kms-grant-g-999 in iamStore.
	putBody, _ := json.Marshal(map[string]string{
		"KeyId":  keyARN,
		"Policy": `{"Version":"2012-10-17","Statement":[{"Sid":"Admin","Effect":"Allow","Principal":{"AWS":"arn:aws:iam::111111111111:root"},"Action":"kms:*","Resource":"*"}]}`,
	})
	rr := httptest.NewRecorder()
	gw2.interceptResourcePolicy(rr, httptest.NewRequest(http.MethodPost, "/", nil), &ParsedRequest{
		Service: "kms", Operation: "PutKeyPolicy", Region: reg, RawBody: putBody,
	}, sid, acct)
	stored, _ := iamStore.GetResourcePolicy(ctx, sid, keyARN)
	hasGrant := false
	for _, s := range stored.Statement {
		if s.Sid == "arena-kms-grant-g-999" {
			hasGrant = true
		}
	}
	if !hasGrant {
		t.Fatalf("expected PutKeyPolicy to preserve active grant, got %+v", stored.Statement)
	}

	// GetKeyPolicy must hide synthetic arena-kms-grant-* statements.
	getBody, _ := json.Marshal(map[string]string{"KeyId": keyARN})
	rr = httptest.NewRecorder()
	gw2.interceptResourcePolicy(rr, httptest.NewRequest(http.MethodPost, "/", nil), &ParsedRequest{
		Service: "kms", Operation: "GetKeyPolicy", Region: reg, RawBody: getBody,
	}, sid, acct)
	if strings.Contains(rr.Body.String(), "arena-kms-grant-") {
		t.Fatalf("expected GetKeyPolicy to hide synthetic grant statement, got %s", rr.Body.String())
	}
}
