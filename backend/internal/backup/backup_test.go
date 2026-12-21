package backup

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

func TestBackupAndRestoreS3EndToEnd(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "backup.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	svc := NewService(d, t.TempDir())
	objects := map[string][]byte{"docs/a.txt": []byte("hello backup world")}
	restored := map[string][]byte{}
	fakeGW := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.Contains(r.URL.RawQuery, "list-type=2") {
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<ListBucketResult><Contents><Key>docs/a.txt</Key></Contents></ListBucketResult>`))
			return
		}
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/docs/a.txt") {
			_, _ = w.Write(objects["docs/a.txt"])
			return
		}
		if r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/target-bucket/") {
			buf := make([]byte, 128)
			n, _ := r.Body.Read(buf)
			restored[strings.TrimPrefix(r.URL.Path, "/target-bucket/")] = buf[:n]
			w.WriteHeader(200)
			return
		}
		w.WriteHeader(200)
	})
	svc.SetGateway(fakeGW, func(sid string) *sts.CallerIdentity {
		return &sts.CallerIdentity{SessionID: sid, AccountID: "111111111111", AccessKeyID: "AKIA", SecretAccessKey: "SEC"}
	})
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}

	call := func(method, path, op string, body map[string]any) map[string]any {
		raw, _ := json.Marshal(body)
		rr := httptest.NewRecorder()
		p := &gateway.ParsedRequest{Service: "backup", Operation: op, Region: "us-east-1", RawBody: raw}
		if !svc.HandleAWS(rr, httptest.NewRequest(method, path, nil), p, caller) {
			t.Fatalf("%s not handled", op)
		}
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return out
	}

	call(http.MethodPut, "/backup-vaults/v1", "CreateBackupVault", map[string]any{})
	job := call(http.MethodPut, "/backup-jobs", "StartBackupJob", map[string]any{
		"BackupVaultName": "v1",
		"ResourceArn":     "arn:aws:s3:::src-bucket",
	})
	rpARN := job["RecoveryPointArn"].(string)

	call(http.MethodPut, "/restore-jobs", "StartRestoreJob", map[string]any{
		"RecoveryPointArn": rpARN,
		"Metadata":         map[string]string{"DestinationBucketName": "target-bucket"},
	})
	if string(restored["docs/a.txt"]) != "hello backup world" {
		t.Fatalf("expected restored object content, got %+v", restored)
	}
}
