package datasync

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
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

func TestDataSyncEFSToS3AndS3ToEFS(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "ds-efs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	efsRoot := t.TempDir()
	svc := NewService(d)
	svc.SetFSRoot(efsRoot)

	s3Objs := map[string]string{}
	fakeGW := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/lake-bkt/") {
			buf := make([]byte, 256)
			n, _ := r.Body.Read(buf)
			s3Objs[strings.TrimPrefix(r.URL.Path, "/lake-bkt/")] = string(buf[:n])
			w.WriteHeader(200)
			return
		}
		if r.Method == http.MethodGet && strings.Contains(r.URL.RawQuery, "list-type=2") {
			_, _ = w.Write([]byte(`<ListBucketResult><Contents><Key>exports/a.txt</Key></Contents></ListBucketResult>`))
			return
		}
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/exports/a.txt") {
			_, _ = w.Write([]byte(s3Objs["exports/a.txt"]))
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

	// Seed EFS source file
	srcDir := filepath.Join(efsRoot, "s1", "fs-111", "data")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "a.txt"), []byte("hello-efs"), 0o644); err != nil {
		t.Fatal(err)
	}

	locEFS := call("CreateLocationEfs", map[string]any{"EfsFilesystemArn": "arn:aws:elasticfilesystem:us-east-1:111111111111:file-system/fs-111", "Subdirectory": "/data"})["LocationArn"].(string)
	locS3 := call("CreateLocationS3", map[string]any{"S3BucketArn": "arn:aws:s3:::lake-bkt", "Subdirectory": "/exports"})["LocationArn"].(string)
	locEFS2 := call("CreateLocationEfs", map[string]any{"EfsFilesystemArn": "arn:aws:elasticfilesystem:us-east-1:111111111111:file-system/fs-222", "Subdirectory": "/restore"})["LocationArn"].(string)

	// EFS -> S3
	t1 := call("CreateTask", map[string]any{"Name": "efs2s3", "SourceLocationArn": locEFS, "DestinationLocationArn": locS3})["TaskArn"].(string)
	ex1 := call("StartTaskExecution", map[string]any{"TaskArn": t1})["TaskExecutionArn"].(string)
	d1 := call("DescribeTaskExecution", map[string]any{"TaskExecutionArn": ex1})
	if d1["FilesTransferred"].(float64) != 1 || s3Objs["exports/a.txt"] != "hello-efs" {
		t.Fatalf("EFS->S3 failed: desc=%+v s3=%+v", d1, s3Objs)
	}

	// S3 -> EFS
	t2 := call("CreateTask", map[string]any{"Name": "s32efs", "SourceLocationArn": locS3, "DestinationLocationArn": locEFS2})["TaskArn"].(string)
	ex2 := call("StartTaskExecution", map[string]any{"TaskArn": t2})["TaskExecutionArn"].(string)
	d2 := call("DescribeTaskExecution", map[string]any{"TaskExecutionArn": ex2})
	got, err := os.ReadFile(filepath.Join(efsRoot, "s1", "fs-222", "restore", "a.txt"))
	if err != nil || d2["FilesTransferred"].(float64) != 1 || string(got) != "hello-efs" {
		t.Fatalf("S3->EFS failed: desc=%+v got=%q err=%v", d2, string(got), err)
	}
}
