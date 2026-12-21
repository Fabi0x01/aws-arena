package heavydata

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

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
