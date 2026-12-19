package terminal

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/ecs"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/reconciler"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestTerminalWSRejectsStaleSessionAndMissingOrigin(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	fake := dockerctl.NewFakeClient()
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("CA")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AK\naws_secret_access_key = SK\n")
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(d, fake, emu, nil)
	sess, _ := sm.StartSession(context.Background(), arena.StartSessionRequest{AccountID: "111111111111", Regions: []string{"us-east-1"}})

	h := NewHandler(fake, ec2cp.NewStore(d), sm)

	// Stale session host -> 410 Gone.
	reqStale := httptest.NewRequest(http.MethodGet, "/ws/terminal/cloudshell", nil)
	reqStale.Host = "old-session.console.localhost:8080"
	reqStale.Header.Set("Origin", "http://old-session.console.localhost:8080")
	recStale := httptest.NewRecorder()
	h.ServeCloudShell(recStale, reqStale)
	if recStale.Code != http.StatusGone {
		t.Fatalf("expected 410 for stale session, got %d", recStale.Code)
	}

	// Mismatched Origin -> 403 Forbidden.
	reqBadOrigin := httptest.NewRequest(http.MethodGet, "/ws/terminal/cloudshell", nil)
	reqBadOrigin.Host = sess.ID + ".console.localhost:8080"
	reqBadOrigin.Header.Set("Origin", "http://evil.example.com")
	recBadOrigin := httptest.NewRecorder()
	h.ServeCloudShell(recBadOrigin, reqBadOrigin)
	if recBadOrigin.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bad Origin, got %d", recBadOrigin.Code)
	}
}

func TestServeECSExecGuards(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "ws-ecs.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	fake := dockerctl.NewFakeClient()
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("CA")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AK\naws_secret_access_key = SK\n")
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(d, fake, emu, nil)
	ctx := context.Background()
	sess, _ := sm.StartSession(ctx, arena.StartSessionRequest{AccountID: "111111111111", Regions: []string{"us-east-1"}})
	ec2Store := ec2cp.NewStore(d)
	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	stsSvc := sts.NewService(d, iamStore, eval)
	ecsStore := ecs.NewStore(d)
	rec := reconciler.New(fake, ec2Store, reconciler.Config{})
	ecsSvc := ecs.NewService(ecsStore, fake, ec2Store, rec, stsSvc, iamStore, eval, nil, nil)

	h := NewHandler(fake, ec2Store, sm)
	h.SetIAM(iamStore, eval)
	h.SetECS(ecsSvc)

	// Disabled execute command task -> 403.
	_ = ecsStore.PutTask(ctx, sess.ID, ecs.Task{
		TaskArn: "arn:aws:ecs:us-east-1:111111111111:task/c1/t-disabled",
		AccountID: "111111111111", Region: "us-east-1", LastStatus: "RUNNING",
		ContainerIDs: []string{"ctr-1"}, EnableExecuteCommand: false,
	})
	req1 := httptest.NewRequest(http.MethodGet, "/ws/terminal/ecs/t-disabled", nil)
	req1.Host = sess.ID + ".console.localhost:8080"
	req1.Header.Set("Origin", "http://"+sess.ID+".console.localhost:8080")
	rr1 := httptest.NewRecorder()
	h.ServeECSExec(rr1, req1, "t-disabled")
	if rr1.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when ECS Exec disabled, got %d %s", rr1.Code, rr1.Body.String())
	}

	// Enabled task, caller lacks ecs:ExecuteCommand -> 403.
	_ = ecsStore.PutTask(ctx, sess.ID, ecs.Task{
		TaskArn: "arn:aws:ecs:us-east-1:111111111111:task/c1/t-enabled",
		AccountID: "111111111111", Region: "us-east-1", LastStatus: "RUNNING",
		ContainerIDs: []string{"ctr-2"}, EnableExecuteCommand: true,
	})
	req2 := httptest.NewRequest(http.MethodGet, "/ws/terminal/ecs/t-enabled", nil)
	req2.Host = sess.ID + ".console.localhost:8080"
	req2.Header.Set("Origin", "http://"+sess.ID+".console.localhost:8080")
	rr2 := httptest.NewRecorder()
	h.ServeECSExec(rr2, req2, "t-enabled")
	if rr2.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when IAM denies ecs:ExecuteCommand, got %d %s", rr2.Code, rr2.Body.String())
	}
}
