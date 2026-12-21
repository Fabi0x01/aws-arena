package datasync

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

func TestDataSyncS3Transfer(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "ds.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	svc := NewService(d)
	dst := map[string]string{}
	fakeGW := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.Contains(r.URL.RawQuery, "list-type=2") {
			_, _ = w.Write([]byte(`<ListBucketResult><Contents><Key>in/file1.txt</Key></Contents></ListBucketResult>`))
			return
		}
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/in/file1.txt") {
			_, _ = w.Write([]byte("synced-data"))
			return
		}
		if r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/dst-bkt/") {
			buf := make([]byte, 64)
			n, _ := r.Body.Read(buf)
			dst[strings.TrimPrefix(r.URL.Path, "/dst-bkt/")] = string(buf[:n])
			w.WriteHeader(200)
			return
		}
		w.WriteHeader(200)
	})
	svc.SetGateway(fakeGW, func(sid string) *sts.CallerIdentity {
		return &sts.CallerIdentity{SessionID: sid, AccountID: "111111111111", AccessKeyID: "AKIA", SecretAccessKey: "SEC"}
	})
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}
	call := func(op string, body map[string]any) map[string]any {
		raw, _ := json.Marshal(body)
		rr := httptest.NewRecorder()
		svc.HandleAWS(rr, httptest.NewRequest(http.MethodPost, "/", nil), &gateway.ParsedRequest{Service: "datasync", Operation: op, Region: "us-east-1", RawBody: raw}, caller)
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return out
	}

	l1 := call("CreateLocationS3", map[string]any{"S3BucketArn": "arn:aws:s3:::src-bkt", "Subdirectory": "/in"})["LocationArn"].(string)
	l2 := call("CreateLocationS3", map[string]any{"S3BucketArn": "arn:aws:s3:::dst-bkt", "Subdirectory": "/out"})["LocationArn"].(string)
	tk := call("CreateTask", map[string]any{"Name": "copy-task", "SourceLocationArn": l1, "DestinationLocationArn": l2})["TaskArn"].(string)
	ex := call("StartTaskExecution", map[string]any{"TaskArn": tk})["TaskExecutionArn"].(string)
	desc := call("DescribeTaskExecution", map[string]any{"TaskExecutionArn": ex})
	if desc["Status"] != "SUCCESS" || desc["FilesTransferred"].(float64) != 1 || dst["out/file1.txt"] != "synced-data" {
		t.Fatalf("DataSync transfer failed: desc=%+v dst=%+v", desc, dst)
	}
}
