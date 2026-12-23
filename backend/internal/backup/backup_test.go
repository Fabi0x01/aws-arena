package backup

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

func TestB11BackupEBSEFSAndCronScheduler(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(filepath.Join(t.TempDir(), "backup-b11.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	efsRoot := t.TempDir()
	srcEFS := filepath.Join(efsRoot, "s1", "fs-123")
	if err := os.MkdirAll(srcEFS, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcEFS, "data.txt"), []byte("efs-payload"), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := NewService(d, t.TempDir())
	svc.SetEFSRoot(efsRoot)
	var ec2Ops []string
	svc.SetGateway(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		action := r.FormValue("Action")
		ec2Ops = append(ec2Ops, action)
		switch action {
		case "CreateSnapshot":
			w.Header().Set("Content-Type", "text/xml")
			_, _ = w.Write([]byte(`<CreateSnapshotResponse><snapshotId>snap-ebs-001</snapshotId></CreateSnapshotResponse>`))
		case "CreateVolume":
			w.Header().Set("Content-Type", "text/xml")
			_, _ = w.Write([]byte(`<CreateVolumeResponse><volumeId>vol-restored-001</volumeId></CreateVolumeResponse>`))
		default:
			w.WriteHeader(200)
		}
	}), func(sid string) *sts.CallerIdentity {
		return &sts.CallerIdentity{SessionID: sid, AccountID: "111111111111", AccessKeyID: "AKIA", SecretAccessKey: "SEC"}
	})
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}
	call := func(method, path, op string, body map[string]any) map[string]any {
		raw, _ := json.Marshal(body)
		rr := httptest.NewRecorder()
		p := &gateway.ParsedRequest{Service: "backup", Operation: op, Region: "us-east-1", RawBody: raw}
		svc.HandleAWS(rr, httptest.NewRequest(method, path, nil), p, caller)
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return out
	}

	call(http.MethodPut, "/backup-vaults/v1", "CreateBackupVault", map[string]any{})

	// EBS backup & restore
	ebsJob := call(http.MethodPut, "/backup-jobs", "StartBackupJob", map[string]any{
		"BackupVaultName": "v1",
		"ResourceArn":     "arn:aws:ec2:us-east-1:111111111111:volume/vol-abc",
	})
	ebsRP := ebsJob["RecoveryPointArn"].(string)
	rj := call(http.MethodPut, "/restore-jobs", "StartRestoreJob", map[string]any{
		"RecoveryPointArn": ebsRP,
		"Metadata":         map[string]string{"AvailabilityZone": "us-east-1b"},
	})
	rjDesc := call(http.MethodGet, "/restore-jobs/"+rj["RestoreJobId"].(string), "DescribeRestoreJob", nil)
	if rjDesc["CreatedResourceArn"] != "arn:aws:ec2:us-east-1:111111111111:volume/vol-restored-001" {
		t.Fatalf("unexpected restored EBS ARN: %+v", rjDesc)
	}

	// EFS backup & restore
	efsJob := call(http.MethodPut, "/backup-jobs", "StartBackupJob", map[string]any{
		"BackupVaultName": "v1",
		"ResourceArn":     "arn:aws:elasticfilesystem:us-east-1:111111111111:file-system/fs-123",
	})
	call(http.MethodPut, "/restore-jobs", "StartRestoreJob", map[string]any{
		"RecoveryPointArn": efsJob["RecoveryPointArn"].(string),
		"Metadata":         map[string]string{"file-system-id": "fs-target"},
	})
	gotEFS, err := os.ReadFile(filepath.Join(efsRoot, "s1", "fs-target", "data.txt"))
	if err != nil || string(gotEFS) != "efs-payload" {
		t.Fatalf("expected restored EFS file, got %q err=%v", string(gotEFS), err)
	}

	// ScheduleMatchesTime + RunDuePlans
	testTime := time.Date(2026, 12, 23, 3, 15, 0, 0, time.UTC)
	if !ScheduleMatchesTime("cron(15 3 * * ? *)", testTime) {
		t.Fatal("expected cron(15 3 * * ? *) to match 03:15 UTC")
	}
	if !ScheduleMatchesTime("rate(15 minutes)", testTime) {
		t.Fatal("expected rate(15 minutes) to match :15")
	}
	if ScheduleMatchesTime("cron(0 4 * * ? *)", testTime) {
		t.Fatal("expected cron(0 4 * * ? *) NOT to match 03:15 UTC")
	}
	plan := call(http.MethodPut, "/backup/plans", "CreateBackupPlan", map[string]any{
		"BackupPlan": map[string]any{
			"BackupPlanName": "nightly",
			"Rules": []map[string]any{{
				"RuleName":              "r1",
				"TargetBackupVaultName": "v1",
				"ScheduleExpression":    "cron(15 3 * * ? *)",
			}},
		},
	})
	pid := plan["BackupPlanId"].(string)
	call(http.MethodPost, "/backup/plans/"+pid+"/selections", "CreateBackupSelection", map[string]any{
		"BackupSelection": map[string]any{
			"SelectionName": "sel1",
			"IamRoleArn":    "arn:aws:iam::111111111111:role/BackupRole",
			"Resources":     []string{"arn:aws:ec2:us-east-1:111111111111:volume/vol-sched"},
		},
	})
	if n := svc.RunDuePlans(ctx, testTime); n != 1 {
		t.Fatalf("expected 1 scheduled backup triggered, got %d", n)
	}
	if n := svc.RunDuePlans(ctx, testTime); n != 0 {
		t.Fatalf("expected dedup within same minute bucket, got %d", n)
	}
}
