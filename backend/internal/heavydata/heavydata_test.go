package heavydata

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/smtp"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestB5HeavyDataEngines(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "hd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	st := NewStore(d)
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "123456789012"}

	// MSK
	msk := NewMSKService(st, nil, nil)
	crBody, _ := json.Marshal(map[string]any{"clusterName": "events"})
	rr := httptest.NewRecorder()
	msk.HandleAWS(rr, httptest.NewRequest(http.MethodPost, "/v1/clusters", nil), &gateway.ParsedRequest{Service: "kafka", Operation: "CreateCluster", Region: "us-east-1", RawBody: crBody}, caller)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "ACTIVE") {
		t.Fatalf("MSK CreateCluster failed: %d %s", rr.Code, rr.Body.String())
	}

	// MQ
	mq := NewMQService(st, nil, nil)
	mqBody, _ := json.Marshal(map[string]any{"brokerName": "jobs", "engineType": "RABBITMQ"})
	rrMQ := httptest.NewRecorder()
	mq.HandleAWS(rrMQ, httptest.NewRequest(http.MethodPost, "/v1/brokers", nil), &gateway.ParsedRequest{Service: "mq", Operation: "CreateBroker", Region: "us-east-1", RawBody: mqBody}, caller)
	if rrMQ.Code != http.StatusOK || !strings.Contains(rrMQ.Body.String(), "brokerId") {
		t.Fatalf("MQ CreateBroker failed: %d %s", rrMQ.Code, rrMQ.Body.String())
	}

	// OpenSearch control plane + HTTP index/search
	osSvc := NewOpenSearchService(st)
	osBody, _ := json.Marshal(map[string]any{"DomainName": "logs"})
	rrOS := httptest.NewRecorder()
	osSvc.HandleAWS(rrOS, httptest.NewRequest(http.MethodPost, "/2021-01-01/opensearch/domain", nil), &gateway.ParsedRequest{Service: "es", Operation: "CreateDomain", Region: "us-east-1", RawBody: osBody}, caller)
	if rrOS.Code != http.StatusOK {
		t.Fatalf("OpenSearch CreateDomain failed: %d %s", rrOS.Code, rrOS.Body.String())
	}
	putReq := httptest.NewRequest(http.MethodPut, "/app/_doc/1", bytes.NewBufferString(`{"msg":"arena searchable text"}`))
	putReq.Host = "logs.opensearch.ingress.localhost"
	rrPut := httptest.NewRecorder()
	osSvc.ServeOpenSearch(rrPut, putReq)
	if rrPut.Code != http.StatusCreated {
		t.Fatalf("OpenSearch PUT doc failed: %d %s", rrPut.Code, rrPut.Body.String())
	}
	srchReq := httptest.NewRequest(http.MethodGet, "/app/_search?q=searchable", nil)
	srchReq.Host = "logs.opensearch.ingress.localhost"
	rrSrch := httptest.NewRecorder()
	osSvc.ServeOpenSearch(rrSrch, srchReq)
	if !strings.Contains(rrSrch.Body.String(), "arena searchable text") {
		t.Fatalf("OpenSearch search missed doc: %s", rrSrch.Body.String())
	}

	// AppSync live GraphQL with Lambda resolver
	as := NewAppSyncService(st)
	as.SetActiveSessionFunc(func() string { return "s1" })
	as.SetLambdaInvoker(func(_ context.Context, _, _, _, fnName string, payload []byte) ([]byte, error) {
		return []byte(`{"greeting":"hi from ` + fnName + `"}`), nil
	})
	rrAPI := httptest.NewRecorder()
	as.HandleAWS(rrAPI, httptest.NewRequest(http.MethodPost, "/v1/apis", nil), &gateway.ParsedRequest{Service: "appsync", Operation: "CreateGraphqlApi", Region: "us-east-1", RawBody: []byte(`{"name":"gql","authenticationType":"API_KEY"}`)}, caller)
	var apiResp struct {
		GraphqlApi AppSyncAPI `json:"graphqlApi"`
	}
	_ = json.Unmarshal(rrAPI.Body.Bytes(), &apiResp)
	apiID := apiResp.GraphqlApi.ApiId

	rrKey := httptest.NewRecorder()
	as.HandleAWS(rrKey, httptest.NewRequest(http.MethodPost, "/v1/apis/"+apiID+"/apikeys", nil), &gateway.ParsedRequest{Service: "appsync", Operation: "CreateApiKey", Region: "us-east-1", RawBody: []byte(`{}`)}, caller)
	var keyResp struct {
		ApiKey AppSyncKey `json:"apiKey"`
	}
	_ = json.Unmarshal(rrKey.Body.Bytes(), &keyResp)

	rrDS := httptest.NewRecorder()
	as.HandleAWS(rrDS, httptest.NewRequest(http.MethodPost, "/v1/apis/"+apiID+"/datasources", nil), &gateway.ParsedRequest{Service: "appsync", Operation: "CreateDataSource", Region: "us-east-1", RawBody: []byte(`{"name":"lam","type":"AWS_LAMBDA","lambdaConfig":{"lambdaFunctionArn":"arn:aws:lambda:us-east-1:123456789012:function:hello"}}`)}, caller)

	rrRes := httptest.NewRecorder()
	as.HandleAWS(rrRes, httptest.NewRequest(http.MethodPost, "/v1/apis/"+apiID+"/types/Query/resolvers", nil), &gateway.ParsedRequest{Service: "appsync", Operation: "CreateResolver", Region: "us-east-1", RawBody: []byte(`{"fieldName":"hello","dataSourceName":"lam"}`)}, caller)

	gqlReq := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewBufferString(`{"query":"query { hello }"}`))
	gqlReq.Host = apiID + ".appsync.ingress.localhost"
	gqlReq.Header.Set("x-api-key", keyResp.ApiKey.Id)
	rrGQL := httptest.NewRecorder()
	as.ServeGraphQL(rrGQL, gqlReq)
	if !strings.Contains(rrGQL.Body.String(), "hi from hello") {
		t.Fatalf("AppSync GraphQL unexpected response: %d %s", rrGQL.Code, rrGQL.Body.String())
	}

	// SES Inbox capture
	inbox := NewSESInbox(st)
	inbox.CaptureFromRequest(t.Context(), "s1", "123456789012", "us-east-1", []byte(`{"FromEmailAddress":"a@b.com","Destination":{"ToAddresses":["c@d.com"]},"Content":{"Simple":{"Subject":{"Data":"Welcome"},"Body":{"Text":{"Data":"Hi"}}}}}`))
	msgs, _ := inbox.ListMessages(t.Context(), "s1", "123456789012")
	if len(msgs) != 1 || msgs[0].Subject != "Welcome" {
		t.Fatalf("SES inbox failed: %+v", msgs)
	}
}

func TestAppSyncMultiAccountHTTPAndCognitoAuth(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "as.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	st := NewStore(d)
	as := NewAppSyncService(st)
	as.SetActiveSessionFunc(func() string { return "s1" })
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "987654321098"} // non-default account

	httpBackend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		_ = json.NewEncoder(w).Encode(map[string]any{"echo": body["arguments"]})
	}))
	defer httpBackend.Close()

	rrAPI := httptest.NewRecorder()
	as.HandleAWS(rrAPI, httptest.NewRequest(http.MethodPost, "/v1/apis", nil), &gateway.ParsedRequest{Service: "appsync", Operation: "CreateGraphqlApi", Region: "us-west-2", RawBody: []byte(`{"name":"cognito-api","authenticationType":"AMAZON_COGNITO_USER_POOLS"}`)}, caller)
	var apiResp struct {
		GraphqlApi AppSyncAPI `json:"graphqlApi"`
	}
	_ = json.Unmarshal(rrAPI.Body.Bytes(), &apiResp)
	apiID := apiResp.GraphqlApi.ApiId

	dsBody, _ := json.Marshal(map[string]any{"name": "httpDS", "type": "HTTP", "httpConfig": map[string]string{"endpoint": httpBackend.URL}})
	as.HandleAWS(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/apis/"+apiID+"/datasources", nil), &gateway.ParsedRequest{Service: "appsync", Operation: "CreateDataSource", Region: "us-west-2", RawBody: dsBody}, caller)
	as.HandleAWS(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/apis/"+apiID+"/types/Query/resolvers", nil), &gateway.ParsedRequest{Service: "appsync", Operation: "CreateResolver", Region: "us-west-2", RawBody: []byte(`{"fieldName":"ping","dataSourceName":"httpDS"}`)}, caller)

	// Missing JWT -> 401
	unauth := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewBufferString(`{"query":"query { ping(msg: \"hi\") }"}`))
	unauth.Host = apiID + ".appsync.ingress.localhost"
	rrU := httptest.NewRecorder()
	as.ServeGraphQL(rrU, unauth)
	if rrU.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without JWT, got %d", rrU.Code)
	}

	// Valid JWT + inline argument + alias
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256"}`))
	pl, _ := json.Marshal(map[string]any{"sub": "u1", "exp": time.Now().Unix() + 60})
	tok := hdr + "." + base64.RawURLEncoding.EncodeToString(pl) + ".sig"
	okReq := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewBufferString(`{"query":"query { myAlias: ping(msg: \"hello\") }"}`))
	okReq.Host = apiID + ".appsync.ingress.localhost"
	okReq.Header.Set("Authorization", "Bearer "+tok)
	rrOK := httptest.NewRecorder()
	as.ServeGraphQL(rrOK, okReq)
	if !strings.Contains(rrOK.Body.String(), `"hello"`) {
		t.Fatalf("expected inline arg echoed from HTTP datasource for non-default account, got %d %s", rrOK.Code, rrOK.Body.String())
	}
}

func TestOpenSearchSessionIsolationAndCatIndices(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "os.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	st := NewStore(d)
	osSvc := NewOpenSearchService(st)
	curSID := "sess-a"
	osSvc.SetActiveSessionFunc(func() string { return curSID })

	put := httptest.NewRequest(http.MethodPut, "/logs/_doc/1", bytes.NewBufferString(`{"msg":"secret-a"}`))
	put.Host = "d1.opensearch.ingress.localhost"
	osSvc.ServeOpenSearch(httptest.NewRecorder(), put)

	// Session B must NOT see session A docs
	curSID = "sess-b"
	get := httptest.NewRequest(http.MethodGet, "/logs/_doc/1", nil)
	get.Host = "d1.opensearch.ingress.localhost"
	rrB := httptest.NewRecorder()
	osSvc.ServeOpenSearch(rrB, get)
	if rrB.Code != http.StatusNotFound {
		t.Fatalf("expected cross-session isolation (404), got %d %s", rrB.Code, rrB.Body.String())
	}

	curSID = "sess-a"
	cat := httptest.NewRequest(http.MethodGet, "/_cat/indices?format=json", nil)
	cat.Host = "d1.opensearch.ingress.localhost"
	rrCat := httptest.NewRecorder()
	osSvc.ServeOpenSearch(rrCat, cat)
	if !strings.Contains(rrCat.Body.String(), `"index":"logs"`) {
		t.Fatalf("expected logs index in _cat/indices, got %s", rrCat.Body.String())
	}
	osSvc.StopSession("sess-a")
	rrGone := httptest.NewRecorder()
	osSvc.ServeOpenSearch(rrGone, get)
	if rrGone.Code != http.StatusNotFound {
		t.Fatalf("expected docs purged on StopSession, got %d", rrGone.Code)
	}
}

func TestSESInboxV1MIMEAndSMTP(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "ses.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	st := NewStore(d)
	inbox := NewSESInbox(st)
	inbox.SetActiveSessionFunc(func() string { return "s1" })
	var gotEventType string
	inbox.SetEventPublisher(func(_ context.Context, _, _, _, eventType string, _ SESMessage) {
		gotEventType = eventType
	})

	// SES v1 Query with bounce simulator
	inbox.CaptureFromRequest(t.Context(), "s1", "111111111111", "us-east-1", []byte("Action=SendEmail&Source=sender@test.local&Destination.ToAddresses.member.1=bounce@simulator.amazonses.com&Message.Subject.Data=BounceTest&Message.Body.Text.Data=Hello"))
	if gotEventType != "Bounce" {
		t.Fatalf("expected Bounce event publisher callback, got %q", gotEventType)
	}

	// Embedded SMTP delivery
	srv, err := inbox.StartSMTP("127.0.0.1:0", func() string { return "111111111111" })
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	if err := smtp.SendMail(srv.Addr(), nil, "a@arena.local", []string{"b@arena.local"}, []byte("From: a@arena.local\r\nTo: b@arena.local\r\nSubject: SMTP Hello\r\n\r\nBody here")); err != nil {
		t.Fatalf("smtp.SendMail failed: %v", err)
	}

	msgs, _ := inbox.ListMessages(t.Context(), "s1", "111111111111")
	if len(msgs) != 2 {
		t.Fatalf("expected 2 captured messages (v1 + smtp), got %+v", msgs)
	}
	foundBounce, foundSMTP := false, false
	for _, m := range msgs {
		if m.Subject == "BounceTest" && m.EventType == "Bounce" {
			foundBounce = true
		}
		if m.Subject == "SMTP Hello" && m.Source == "smtp" {
			foundSMTP = true
		}
	}
	if !foundBounce || !foundSMTP {
		t.Fatalf("missing expected messages: bounce=%v smtp=%v msgs=%+v", foundBounce, foundSMTP, msgs)
	}
}

func TestOpenSearchBoolRangeMappingAndAppSyncJSGoja(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "hd2.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	st := NewStore(d)
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}

	// OpenSearch _mapping + bool/range/size query
	osSvc := NewOpenSearchService(st)
	osSvc.SetActiveSessionFunc(func() string { return "s1" })
	putMap := httptest.NewRequest(http.MethodPut, "/orders/_mapping", strings.NewReader(`{"properties":{"amount":{"type":"double"}}}`))
	putMap.Host = "shop.opensearch.ingress.localhost"
	rrMap := httptest.NewRecorder()
	osSvc.ServeOpenSearch(rrMap, putMap)
	if rrMap.Code != http.StatusOK {
		t.Fatalf("PUT _mapping failed: %d", rrMap.Code)
	}
	for id, doc := range map[string]string{
		"1": `{"status":"paid","amount":120}`,
		"2": `{"status":"paid","amount":20}`,
		"3": `{"status":"cancelled","amount":200}`,
	} {
		req := httptest.NewRequest(http.MethodPut, "/orders/_doc/"+id, strings.NewReader(doc))
		req.Host = "shop.opensearch.ingress.localhost"
		osSvc.ServeOpenSearch(httptest.NewRecorder(), req)
	}
	qReq := httptest.NewRequest(http.MethodPost, "/orders/_search", strings.NewReader(`{"size":5,"query":{"bool":{"must":[{"term":{"status":"paid"}}],"filter":[{"range":{"amount":{"gte":100}}}]}}}`))
	qReq.Host = "shop.opensearch.ingress.localhost"
	rrQ := httptest.NewRecorder()
	osSvc.ServeOpenSearch(rrQ, qReq)
	if !strings.Contains(rrQ.Body.String(), `"value":1`) || !strings.Contains(rrQ.Body.String(), "120") {
		t.Fatalf("expected exactly 1 paid order >= 100, got %s", rrQ.Body.String())
	}

	// AppSync gqlparser alias+variables + APPSYNC_JS via goja
	as := NewAppSyncService(st)
	as.SetActiveSessionFunc(func() string { return "s1" })
	rrAPI := httptest.NewRecorder()
	as.HandleAWS(rrAPI, httptest.NewRequest(http.MethodPost, "/v1/apis", nil), &gateway.ParsedRequest{Service: "appsync", Operation: "CreateGraphqlApi", Region: "us-east-1", RawBody: []byte(`{"name":"jsapi","authenticationType":"API_KEY"}`)}, caller)
	var apiResp struct {
		GraphqlApi AppSyncAPI `json:"graphqlApi"`
	}
	_ = json.Unmarshal(rrAPI.Body.Bytes(), &apiResp)
	apiID := apiResp.GraphqlApi.ApiId

	rrKey := httptest.NewRecorder()
	as.HandleAWS(rrKey, httptest.NewRequest(http.MethodPost, "/v1/apis/"+apiID+"/apikeys", nil), &gateway.ParsedRequest{Service: "appsync", Operation: "CreateApiKey", Region: "us-east-1", RawBody: []byte(`{}`)}, caller)
	var keyResp struct {
		ApiKey AppSyncKey `json:"apiKey"`
	}
	_ = json.Unmarshal(rrKey.Body.Bytes(), &keyResp)

	as.HandleAWS(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/apis/"+apiID+"/datasources", nil), &gateway.ParsedRequest{Service: "appsync", Operation: "CreateDataSource", Region: "us-east-1", RawBody: []byte(`{"name":"noneDS","type":"NONE"}`)}, caller)
	resBody, _ := json.Marshal(map[string]any{
		"fieldName":      "greet",
		"dataSourceName": "noneDS",
		"runtime":        map[string]string{"name": "APPSYNC_JS", "runtimeVersion": "1.0.0"},
		"code":           `export function request(ctx) { return { payload: { msg: "hi " + ctx.arguments.who } }; } export function response(ctx) { return ctx.result.msg.toUpperCase(); }`,
	})
	as.HandleAWS(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/apis/"+apiID+"/types/Query/resolvers", nil), &gateway.ParsedRequest{Service: "appsync", Operation: "CreateResolver", Region: "us-east-1", RawBody: resBody}, caller)

	gqlReq := httptest.NewRequest(http.MethodPost, "/graphql", strings.NewReader(`{"query":"query($w: String!) { hello: greet(who: $w) }","variables":{"w":"arena"}}`))
	gqlReq.Host = apiID + ".appsync.ingress.localhost"
	gqlReq.Header.Set("x-api-key", keyResp.ApiKey.Id)
	rrGQL := httptest.NewRecorder()
	as.ServeGraphQL(rrGQL, gqlReq)
	if !strings.Contains(rrGQL.Body.String(), `"hello":"HI ARENA"`) {
		t.Fatalf("expected APPSYNC_JS alias+var output HI ARENA, got %s", rrGQL.Body.String())
	}
}

func TestAppSyncHTTPEndpointSSRFGuard(t *testing.T) {
	blocked := []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://127.0.0.1:8080/api/arena/scenarios",
		"http://127.0.0.1:4569/latest/meta-data/",
		"http://localhost:4566/",
		"https://example.com/hook",
		"file:///etc/passwd",
		"http://user:pass@127.0.0.1:19999/",
	}
	for _, ep := range blocked {
		if err := validateAppSyncHTTPEndpoint(ep); err == nil {
			t.Fatalf("expected endpoint %q blocked, got nil", ep)
		}
	}
	allowed := []string{
		"http://127.0.0.1:54321/graphql",
		"http://myapi.alb.ingress.localhost:8080/hook",
	}
	for _, ep := range allowed {
		if err := validateAppSyncHTTPEndpoint(ep); err != nil {
			t.Fatalf("expected endpoint %q allowed, got %v", ep, err)
		}
	}
}
