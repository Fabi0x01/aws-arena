package heavydata

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestMQAndMSKDockerContainersAndLifecycle(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "mqmsk.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	st := NewStore(d)
	fake := dockerctl.NewFakeClient()
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}

	// MQ RabbitMQ
	mq := NewMQService(st, fake, nil)
	mqBody, _ := json.Marshal(map[string]any{
		"brokerName": "orders-rmq",
		"engineType": "RABBITMQ",
		"users":      []map[string]string{{"username": "app", "password": "secret"}},
	})
	rr := httptest.NewRecorder()
	mq.HandleAWS(rr, httptest.NewRequest(http.MethodPost, "/v1/brokers", nil), &gateway.ParsedRequest{Service: "mq", Operation: "CreateBroker", Region: "us-east-1", RawBody: mqBody}, caller)
	if rr.Code != 200 {
		t.Fatalf("MQ CreateBroker failed: %d %s", rr.Code, rr.Body.String())
	}
	var mqResp map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &mqResp)
	brokerID := mqResp["brokerId"].(string)

	hasRMQ := false
	for _, sp := range fake.Containers {
		if strings.Contains(sp.Image, "rabbitmq") {
			hasRMQ = true
		}
	}
	if !hasRMQ {
		t.Fatalf("expected rabbitmq container launched, got %+v", fake.Containers)
	}

	// Reboot calls RestartContainer
	rrReb := httptest.NewRecorder()
	mq.HandleAWS(rrReb, httptest.NewRequest(http.MethodPost, "/v1/brokers/"+brokerID+"/reboot", nil), &gateway.ParsedRequest{Service: "mq", Operation: "RebootBroker", Region: "us-east-1"}, caller)
	if rrReb.Code != 200 {
		t.Fatalf("MQ RebootBroker failed: %d %s", rrReb.Code, rrReb.Body.String())
	}

	// Describe never leaks password
	rrDesc := httptest.NewRecorder()
	mq.HandleAWS(rrDesc, httptest.NewRequest(http.MethodGet, "/v1/brokers/"+brokerID, nil), &gateway.ParsedRequest{Service: "mq", Operation: "DescribeBroker", Region: "us-east-1"}, caller)
	if strings.Contains(rrDesc.Body.String(), `"secret"`) {
		t.Fatalf("MQ DescribeBroker leaked password: %s", rrDesc.Body.String())
	}

	// MSK Serverless V2
	msk := NewMSKService(st, fake, nil)
	mskBody, _ := json.Marshal(map[string]any{
		"ClusterName": "events-sl",
		"Serverless": map[string]any{
			"VpcConfigs": []map[string]any{{"SubnetIds": []string{"sub-1"}, "SecurityGroupIds": []string{"sg-1"}}},
		},
	})
	rrMSK := httptest.NewRecorder()
	msk.HandleAWS(rrMSK, httptest.NewRequest(http.MethodPost, "/api/v2/clusters", nil), &gateway.ParsedRequest{Service: "kafka", Operation: "CreateClusterV2", Region: "us-east-1", RawBody: mskBody}, caller)
	if rrMSK.Code != 200 {
		t.Fatalf("MSK CreateClusterV2 failed: %d %s", rrMSK.Code, rrMSK.Body.String())
	}
	var mskResp map[string]any
	_ = json.Unmarshal(rrMSK.Body.Bytes(), &mskResp)
	if mskResp["clusterType"] != "SERVERLESS" {
		t.Fatalf("expected SERVERLESS, got %+v", mskResp)
	}
	clARN := mskResp["clusterArn"].(string)

	// Redpanda container launched
	hasRP := false
	for _, sp := range fake.Containers {
		if strings.Contains(sp.Image, "redpanda") {
			hasRP = true
		}
	}
	if !hasRP {
		t.Fatalf("expected redpanda container launched, got %+v", fake.Containers)
	}

	// GetBootstrapBrokers
	rrBB := httptest.NewRecorder()
	msk.HandleAWS(rrBB, httptest.NewRequest(http.MethodGet, "/v1/clusters/"+url.PathEscape(clARN)+"/bootstrap-brokers", nil), &gateway.ParsedRequest{Service: "kafka", Operation: "GetBootstrapBrokers", Region: "us-east-1"}, caller)
	if rrBB.Code != 200 || !strings.Contains(rrBB.Body.String(), "bootstrapBrokerString") {
		t.Fatalf("GetBootstrapBrokers failed: %d %s", rrBB.Code, rrBB.Body.String())
	}

	// Lifecycle Pause/Resume/Stop
	if err := mq.PauseSession(t.Context(), "s1"); err != nil {
		t.Fatal(err)
	}
	if err := msk.PauseSession(t.Context(), "s1"); err != nil {
		t.Fatal(err)
	}
	if err := mq.ResumeSession(t.Context(), "s1"); err != nil {
		t.Fatal(err)
	}
	if err := msk.ResumeSession(t.Context(), "s1"); err != nil {
		t.Fatal(err)
	}
	if err := mq.StopSession(t.Context(), "s1"); err != nil {
		t.Fatal(err)
	}
	if err := msk.StopSession(t.Context(), "s1"); err != nil {
		t.Fatal(err)
	}
}
