package dms

import (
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

func TestDMSTestConnectionAndS3Migration(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "dms.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	svc := NewService(d)
	copied := map[string]string{}
	fakeGW := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(200)
			return
		}
		if r.Method == http.MethodGet && strings.Contains(r.URL.RawQuery, "list-type=2") {
			_, _ = w.Write([]byte(`<ListBucketResult><Contents><Key>users.csv</Key></Contents></ListBucketResult>`))
			return
		}
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/users.csv") {
			_, _ = w.Write([]byte("id,name\n1,alice\n"))
			return
		}
		if r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/dst/") {
			buf := make([]byte, 128)
			n, _ := r.Body.Read(buf)
			copied[strings.TrimPrefix(r.URL.Path, "/dst/")] = string(buf[:n])
			w.WriteHeader(200)
			return
		}
	})
	svc.SetGateway(fakeGW, func(sid string) *sts.CallerIdentity {
		return &sts.CallerIdentity{SessionID: sid, AccountID: "111111111111", AccessKeyID: "AKIA", SecretAccessKey: "SEC"}
	})
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}
	call := func(op string, body map[string]any) map[string]any {
		raw, _ := json.Marshal(body)
		rr := httptest.NewRecorder()
		svc.HandleAWS(rr, httptest.NewRequest(http.MethodPost, "/", nil), &gateway.ParsedRequest{Service: "dms", Operation: op, Region: "us-east-1", RawBody: raw}, caller)
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return out
	}

	rep := call("CreateReplicationInstance", map[string]any{"ReplicationInstanceIdentifier": "rep-1"})["ReplicationInstance"].(map[string]any)
	src := call("CreateEndpoint", map[string]any{"EndpointIdentifier": "src-s3", "EndpointType": "SOURCE", "EngineName": "s3", "S3Settings": map[string]any{"BucketName": "src"}})["Endpoint"].(map[string]any)
	dst := call("CreateEndpoint", map[string]any{"EndpointIdentifier": "dst-s3", "EndpointType": "TARGET", "EngineName": "s3", "S3Settings": map[string]any{"BucketName": "dst"}})["Endpoint"].(map[string]any)
	conn := call("TestConnection", map[string]any{"ReplicationInstanceArn": rep["ReplicationInstanceArn"], "EndpointArn": src["EndpointArn"]})["Connection"].(map[string]any)
	if conn["Status"] != "successful" {
		t.Fatalf("expected successful connection, got %+v", conn)
	}
	task := call("CreateReplicationTask", map[string]any{"ReplicationTaskIdentifier": "t1", "ReplicationInstanceArn": rep["ReplicationInstanceArn"], "SourceEndpointArn": src["EndpointArn"], "TargetEndpointArn": dst["EndpointArn"]})["ReplicationTask"].(map[string]any)
	call("StartReplicationTask", map[string]any{"ReplicationTaskArn": task["ReplicationTaskArn"]})
	if copied["users.csv"] != "id,name\n1,alice\n" {
		t.Fatalf("expected users.csv replicated, got %+v", copied)
	}
	stats := call("DescribeTableStatistics", map[string]any{"ReplicationTaskArn": task["ReplicationTaskArn"]})["TableStatistics"].([]any)
	if len(stats) == 0 || stats[0].(map[string]any)["FullLoadRows"].(float64) != 1 {
		t.Fatalf("expected 1 row in table stats, got %+v", stats)
	}

	// With TableMappings selection matching only orders.csv (excluding users.csv)
	mappings := `{"rules":[{"rule-type":"selection","rule-id":"1","rule-name":"sel","rule-action":"include","object-locator":{"schema-name":"src","table-name":"orders"}}]}`
	t2 := call("CreateReplicationTask", map[string]any{
		"ReplicationTaskIdentifier": "t2",
		"ReplicationInstanceArn":    rep["ReplicationInstanceArn"],
		"SourceEndpointArn":         src["EndpointArn"],
		"TargetEndpointArn":         dst["EndpointArn"],
		"TableMappings":             mappings,
	})["ReplicationTask"].(map[string]any)
	call("StartReplicationTask", map[string]any{"ReplicationTaskArn": t2["ReplicationTaskArn"]})
	s2 := call("DescribeTableStatistics", map[string]any{"ReplicationTaskArn": t2["ReplicationTaskArn"]})["TableStatistics"].([]any)
	if len(s2) != 1 || s2[0].(map[string]any)["TableName"] != "migrated_data" {
		t.Fatalf("expected non-matching selection to yield 0 copied rows, got %+v", s2)
	}
}
