package redshift

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestRedshiftClusterDataAPIAndCopyUnload(t *testing.T) {
	st, err := db.Open(filepath.Join(t.TempDir(), "rs.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	svc := NewService(st, nil, nil, nil, nil, nil)
	s3Objects := map[string][]byte{
		"raw/users.csv": []byte("1,alice\n2,bob\n"),
	}
	svc.s3Fetcher = func(_ context.Context, _, _, bucket, key string) ([]byte, error) {
		return s3Objects[bucket+"/"+key], nil
	}
	svc.s3Putter = func(_ context.Context, _, _, bucket, key string, data []byte) error {
		s3Objects[bucket+"/"+key] = data
		return nil
	}
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}

	callRS := func(op string, params url.Values) (int, string) {
		params.Set("Action", op)
		body := params.Encode()
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		rr := httptest.NewRecorder()
		svc.HandleAWS(rr, req, &gateway.ParsedRequest{Service: "redshift", Operation: op, Region: "us-east-1", RawBody: []byte(body)}, caller)
		return rr.Code, rr.Body.String()
	}
	callData := func(op string, payload any) (int, map[string]any) {
		raw, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw))
		rr := httptest.NewRecorder()
		svc.HandleAWS(rr, req, &gateway.ParsedRequest{Service: "redshift-data", Operation: op, Region: "us-east-1", RawBody: raw}, caller)
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return rr.Code, out
	}

	code, clXML := callRS("CreateCluster", url.Values{"ClusterIdentifier": {"dw1"}, "DBName": {"analytics"}, "MasterUsername": {"admin"}})
	if code != 200 || !strings.Contains(clXML, "<Port>5439</Port>") {
		t.Fatalf("CreateCluster failed: %d %s", code, clXML)
	}

	// Create table, COPY from S3, SELECT, UNLOAD to S3
	callData("ExecuteStatement", map[string]string{"ClusterIdentifier": "dw1", "Sql": "CREATE TABLE users (id TEXT, name TEXT)"})
	_, cpRes := callData("ExecuteStatement", map[string]string{"ClusterIdentifier": "dw1", "Sql": "COPY users FROM 's3://raw/users.csv'"})
	_, cpDesc := callData("DescribeStatement", map[string]any{"Id": cpRes["Id"]})
	if cpDesc["Status"] != "FINISHED" {
		t.Fatalf("COPY failed: %v", cpDesc)
	}

	_, selRes := callData("ExecuteStatement", map[string]string{"ClusterIdentifier": "dw1", "Sql": "SELECT id, name FROM users ORDER BY id"})
	_, resData := callData("GetStatementResult", map[string]any{"Id": selRes["Id"]})
	if resData["TotalNumRows"].(float64) != 2 {
		t.Fatalf("expected 2 rows from SELECT, got %v", resData)
	}

	_, ulRes := callData("ExecuteStatement", map[string]string{"ClusterIdentifier": "dw1", "Sql": "UNLOAD ('SELECT id, name FROM users ORDER BY id') TO 's3://out/users.psv'"})
	_, ulDesc := callData("DescribeStatement", map[string]any{"Id": ulRes["Id"]})
	if ulDesc["Status"] != "FINISHED" {
		t.Fatalf("UNLOAD failed: %v", ulDesc)
	}
	if !strings.Contains(string(s3Objects["out/users.psv"]), "1|alice") || !strings.Contains(string(s3Objects["out/users.psv"]), "2|bob") {
		t.Fatalf("unexpected UNLOAD S3 object: %q", string(s3Objects["out/users.psv"]))
	}

	// ListTables
	ltCode, ltRes := callData("ListTables", map[string]string{"ClusterIdentifier": "dw1", "Database": "analytics"})
	if ltCode != 200 || ltRes["Tables"] == nil {
		t.Fatalf("ListTables failed: %d %v", ltCode, ltRes)
	}

	// Snapshot + RestoreFromClusterSnapshot
	snCode, _ := callRS("CreateClusterSnapshot", url.Values{"SnapshotIdentifier": {"dw1-snap"}, "ClusterIdentifier": {"dw1"}})
	if snCode != 200 {
		t.Fatalf("CreateClusterSnapshot failed: %d", snCode)
	}
	rsCode, rsXML := callRS("RestoreFromClusterSnapshot", url.Values{"ClusterIdentifier": {"dw1-restored"}, "SnapshotIdentifier": {"dw1-snap"}})
	if rsCode != 200 || !strings.Contains(rsXML, "dw1-restored") {
		t.Fatalf("RestoreFromClusterSnapshot failed: %d %s", rsCode, rsXML)
	}

	// Pause / Resume
	code, pXML := callRS("PauseCluster", url.Values{"ClusterIdentifier": {"dw1"}})
	if code != 200 || !strings.Contains(pXML, "<ClusterStatus>paused</ClusterStatus>") {
		t.Fatalf("PauseCluster failed: %d %s", code, pXML)
	}
	code, rXML := callRS("ResumeCluster", url.Values{"ClusterIdentifier": {"dw1"}})
	if code != 200 || !strings.Contains(rXML, "<ClusterStatus>available</ClusterStatus>") {
		t.Fatalf("ResumeCluster failed: %d %s", code, rXML)
	}
}
