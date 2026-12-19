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

	// Remediation: callerResolver returning nil must return 401 (never fail open).
	h.SetCallerResolver(func(_ *http.Request, _ string) *sts.CallerIdentity { return nil })
	req3 := httptest.NewRequest(http.MethodGet, "/ws/terminal/ecs/t-enabled", nil)
	req3.Host = sess.ID + ".console.localhost:8080"
	req3.Header.Set("Origin", "http://"+sess.ID+".console.localhost:8080")
	rr3 := httptest.NewRecorder()
	h.ServeECSExec(rr3, req3, "t-enabled")
	if rr3.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when callerResolver returns nil, got %d %s", rr3.Code, rr3.Body.String())
	}

	// Remediation: wrong ?region= -> 404, unknown ?container= -> 400, SessionPolicy deny -> 403.
	h.SetCallerResolver(func(_ *http.Request, _ string) *sts.CallerIdentity {
		return &sts.CallerIdentity{
			SessionID:    sess.ID,
			AccountID:    "111111111111",
			PrincipalARN: "arn:aws:iam::111111111111:role/ArenaAdmin",
		}
	})
	reqReg := httptest.NewRequest(http.MethodGet, "/ws/terminal/ecs/t-enabled?region=us-west-2", nil)
	reqReg.Host = sess.ID + ".console.localhost:8080"
	reqReg.Header.Set("Origin", "http://"+sess.ID+".console.localhost:8080")
	rrReg := httptest.NewRecorder()
	h.ServeECSExec(rrReg, reqReg, "t-enabled")
	if rrReg.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for wrong region, got %d %s", rrReg.Code, rrReg.Body.String())
	}
	reqCtr := httptest.NewRequest(http.MethodGet, "/ws/terminal/ecs/t-enabled?container=missing", nil)
	reqCtr.Host = sess.ID + ".console.localhost:8080"
	reqCtr.Header.Set("Origin", "http://"+sess.ID+".console.localhost:8080")
	rrCtr := httptest.NewRecorder()
	h.ServeECSExec(rrCtr, reqCtr, "t-enabled")
	if rrCtr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown container, got %d %s", rrCtr.Code, rrCtr.Body.String())
	}
	h.SetCallerResolver(func(_ *http.Request, _ string) *sts.CallerIdentity {
		return &sts.CallerIdentity{
			SessionID:    sess.ID,
			AccountID:    "111111111111",
			PrincipalARN: "arn:aws:iam::111111111111:user/dev",
			SessionPolicy: &iam.PolicyDoc{
				Version:   "2012-10-17",
				Statement: []iam.Statement{{Effect: "Deny", Action: iam.StringOrSlice{"ecs:ExecuteCommand"}, Resource: iam.StringOrSlice{"*"}}},
			},
		}
	})
	reqPol := httptest.NewRequest(http.MethodGet, "/ws/terminal/ecs/t-enabled", nil)
	reqPol.Host = sess.ID + ".console.localhost:8080"
	reqPol.Header.Set("Origin", "http://"+sess.ID+".console.localhost:8080")
	rrPol := httptest.NewRecorder()
	h.ServeECSExec(rrPol, reqPol, "t-enabled")
	if rrPol.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when SessionPolicy denies ecs:ExecuteCommand, got %d %s", rrPol.Code, rrPol.Body.String())
	}
}
