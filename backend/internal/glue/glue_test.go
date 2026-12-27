package glue

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestGlueCrawlerSchemaInferenceAndJobRun(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "glue.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	fake := dockerctl.NewFakeClient()
	var captured dockerctl.ContainerSpec
	fake.WaitFn = func(_ context.Context, id string) (int, error) {
		if sp, ok := fake.Containers[id]; ok {
			captured = sp
		}
		return 0, nil
	}
	svc := NewService(d, fake)
	fakeGW := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.RawQuery, "list-type=2") {
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<ListBucketResult><Contents><Key>sales/data.csv</Key></Contents></ListBucketResult>`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/sales/data.csv") {
			_, _ = w.Write([]byte("id,amount,active\n42,19.99,true\n"))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/scripts/etl.py") {
			_, _ = w.Write([]byte("print('etl ok')"))
			return
		}
		w.WriteHeader(404)
	})
	svc.SetGateway(fakeGW, func(sid string) *sts.CallerIdentity {
		return &sts.CallerIdentity{SessionID: sid, AccountID: "111111111111", AccessKeyID: "AKIA", SecretAccessKey: "SEC"}
	})
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}

	call := func(op string, body map[string]any) map[string]any {
		raw, _ := json.Marshal(body)
		rr := httptest.NewRecorder()
		p := &gateway.ParsedRequest{Service: "glue", Operation: op, Region: "us-east-1", RawBody: raw}
		if !svc.HandleAWS(rr, httptest.NewRequest(http.MethodPost, "/", nil), p, caller) {
			t.Fatalf("%s not handled", op)
		}
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return out
	}

	call("CreateDatabase", map[string]any{"DatabaseInput": map[string]string{"Name": "analytics"}})
	call("CreateCrawler", map[string]any{
		"Name":         "sales-crawler",
		"DatabaseName": "analytics",
		"Targets":      map[string]any{"S3Targets": []map[string]string{{"Path": "s3://lake/sales"}}},
	})
	call("StartCrawler", map[string]any{"Name": "sales-crawler"})

	tbls := call("GetTables", map[string]any{"DatabaseName": "analytics"})["TableList"].([]any)
	if len(tbls) != 1 {
		t.Fatalf("expected 1 inferred table, got %+v", tbls)
	}
	cols := tbls[0].(map[string]any)["StorageDescriptor"].(map[string]any)["Columns"].([]any)
	if len(cols) != 3 {
		t.Fatalf("expected 3 inferred CSV columns, got %+v", cols)
	}

	call("CreateJob", map[string]any{"Name": "etl-job", "Command": map[string]string{"ScriptLocation": "s3://lake/scripts/etl.py"}})
	runID := call("StartJobRun", map[string]any{"JobName": "etl-job"})["JobRunId"].(string)
	run := call("GetJobRun", map[string]any{"JobName": "etl-job", "RunId": runID})["JobRun"].(map[string]any)
	if run["JobRunState"] != "SUCCEEDED" {
		t.Fatalf("expected SUCCEEDED job run, got %+v", run)
	}
	sp := captured
	if sp.Labels["aws-arena.session"] != "s1" || sp.Labels["aws-arena.role"] != "glue" {
		t.Fatalf("expected aws-arena.session teardown labels, got %+v", sp.Labels)
	}
	if len(sp.CapDrop) != 1 || sp.CapDrop[0] != "ALL" || !sp.ReadOnly || sp.PidsLimit <= 0 || sp.MemoryBytes <= 0 || len(sp.SecurityOpt) == 0 {
		t.Fatalf("expected hardened Glue container spec, got %+v", sp)
	}
}
