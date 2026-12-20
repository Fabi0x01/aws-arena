package terminal

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/ecs"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/reconciler"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
	"github.com/coder/websocket"
)

func setupTerminalTestEnv(t *testing.T, regions []string) (*arena.Session, *dockerctl.FakeClient, *ec2cp.Store, *Handler, *db.Store) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "pty.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })

	fake := dockerctl.NewFakeClient()
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("CA")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AK\naws_secret_access_key = SK\n")
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(d, fake, emu, nil)
	sess, err := sm.StartSession(context.Background(), arena.StartSessionRequest{
		AccountID: "111111111111",
		Regions:   regions,
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	ec2Store := ec2cp.NewStore(d)
	h := NewHandler(fake, ec2Store, sm)
	return sess, fake, ec2Store, h, d
}

func dialWS(t *testing.T, serverURL, path, host string) *websocket.Conn {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(serverURL, "http") + path
	hdr := http.Header{}
	hdr.Set("Origin", "http://"+host)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: hdr,
		Host:       host,
	})
	if err != nil {
		t.Fatalf("websocket.Dial %s: %v", wsURL, err)
	}
	return conn
}

func TestCloudShellPTYStreamingResizeRegionAndHomeVolume(t *testing.T) {
	sess, fake, _, h, _ := setupTerminalTestEnv(t, []string{"us-east-1", "eu-west-1"})
	h.SetCallerResolver(func(_ *http.Request, _ string) *sts.CallerIdentity {
		return &sts.CallerIdentity{
			SessionID:       sess.ID,
			AccountID:       "111111111111",
			AccessKeyID:     "AKIA-TEST",
			SecretAccessKey: "SECRET-TEST",
			SessionToken:    "TOK-TEST",
		}
	})

	ptySess := dockerctl.NewFakePTYSession("exec-cs-1")
	fake.ExecInteractiveFn = func(_ context.Context, containerID string, cmd, env []string, rows, cols int) (dockerctl.PTYSession, error) {
		return ptySess, nil
	}
	// Echo raw PTY input to output so we verify bidirectional streaming.
	stopEcho := make(chan struct{})
	go func() {
		defer close(stopEcho)
		buf := make([]byte, 256)
		for {
			n, err := ptySess.ReadInput(buf)
			if n > 0 {
				_, _ = ptySess.WriteOutput(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeCloudShell(w, r)
	}))
	defer srv.Close()

	goroutinesBefore := runtime.NumGoroutine()
	host := sess.ID + ".console.localhost:8080"
	conn := dialWS(t, srv.URL, "/ws/terminal/cloudshell?region=eu-west-1&rows=36&cols=132", host)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// Binary frame -> raw PTY stdin -> echoed back as binary frame (including Ctrl+C).
	want := []byte("export FOO=bar\r\n\x03")
	if err := conn.Write(ctx, websocket.MessageBinary, want); err != nil {
		t.Fatalf("conn.Write binary: %v", err)
	}
	msgType, got, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("conn.Read binary: %v", err)
	}
	if msgType != websocket.MessageBinary || !bytes.Equal(got, want) {
		t.Fatalf("expected binary %q, got type=%v data=%q", want, msgType, got)
	}

	// Text frame fallback (non-resize JSON) -> raw stdin bytes.
	fallback := []byte("pwd\n")
	if err := conn.Write(ctx, websocket.MessageText, fallback); err != nil {
		t.Fatalf("conn.Write fallback text: %v", err)
	}
	msgType, got, err = conn.Read(ctx)
	if err != nil {
		t.Fatalf("conn.Read fallback: %v", err)
	}
	if msgType != websocket.MessageBinary || !bytes.Equal(got, fallback) {
		t.Fatalf("expected binary fallback %q, got type=%v data=%q", fallback, msgType, got)
	}

	// JSON resize control frame -> triggers Resize, NOT written to PTY stdin.
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"type":"resize","cols":140,"rows":42}`)); err != nil {
		t.Fatalf("conn.Write resize: %v", err)
	}
	// Invalid resize frame (cols=0, rows=0) -> ignored (not clamped to 1x1, not written to stdin).
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"type":"resize","cols":0,"rows":0}`)); err != nil {
		t.Fatalf("conn.Write zero resize: %v", err)
	}
	// Sentinel after resize proves neither resize control frame leaked to PTY stdin.
	sentinel := []byte("SENTINEL\n")
	if err := conn.Write(ctx, websocket.MessageBinary, sentinel); err != nil {
		t.Fatalf("conn.Write sentinel: %v", err)
	}
	msgType, got, err = conn.Read(ctx)
	if err != nil {
		t.Fatalf("conn.Read sentinel: %v", err)
	}
	if msgType != websocket.MessageBinary || !bytes.Equal(got, sentinel) {
		t.Fatalf("resize control frame leaked to PTY stdin: type=%v data=%q", msgType, got)
	}
	resizes := ptySess.Resizes()
	if len(resizes) != 1 || resizes[0].Rows != 42 || resizes[0].Cols != 140 {
		t.Fatalf("expected exactly 1 PTY resize 42x140 (0x0 ignored), got %+v", resizes)
	}

	// Verify CloudShell volume, mount, label, region, and env.
	volName := "aws-arena-cs-home-" + sess.ID
	volLabels, ok := fake.Volumes[volName]
	if !ok {
		t.Fatalf("expected persistent home volume %s in %v", volName, fake.Volumes)
	}
	if volLabels["aws-arena.session"] != sess.ID || volLabels["aws-arena.role"] != "cloudshell-home" {
		t.Fatalf("unexpected volume labels: %v", volLabels)
	}
	ctrSpec := fake.Containers["aws-arena-cloudshell-"+sess.ID]
	if ctrSpec.Image != "aws-arena/cloudshell:local" {
		t.Fatalf("expected default CloudShell image aws-arena/cloudshell:local, got %q", ctrSpec.Image)
	}
	if !slices.Contains(ctrSpec.Binds, volName+":/root") {
		t.Fatalf("expected volume bind %s:/root, got %v", volName, ctrSpec.Binds)
	}
	// Container base env must NOT carry caller credentials (prevents stale token inheritance).
	for _, e := range ctrSpec.Env {
		if strings.HasPrefix(e, "AWS_ACCESS_KEY_ID=") || strings.HasPrefix(e, "AWS_SECRET_ACCESS_KEY=") || strings.HasPrefix(e, "AWS_SESSION_TOKEN=") {
			t.Fatalf("container base env must not contain caller credential %q", e)
		}
	}
	if len(fake.InteractiveExecs) != 1 {
		t.Fatalf("expected 1 interactive exec, got %d", len(fake.InteractiveExecs))
	}
	ie := fake.InteractiveExecs[0]
	if ie.Rows != 36 || ie.Cols != 132 {
		t.Fatalf("expected initial size 36x132, got %dx%d", ie.Rows, ie.Cols)
	}
	for _, wantEnv := range []string{
		"AWS_ACCESS_KEY_ID=AKIA-TEST",
		"AWS_SECRET_ACCESS_KEY=SECRET-TEST",
		"AWS_SESSION_TOKEN=TOK-TEST",
		"AWS_DEFAULT_REGION=eu-west-1",
		"AWS_REGION=eu-west-1",
		"AWS_ENDPOINT_URL=http://aws-arena-core:4566",
		"TERM=xterm-256color",
		"HOME=/root",
	} {
		if !slices.Contains(ie.Env, wantEnv) {
			t.Fatalf("expected %q in exec env, got %v", wantEnv, ie.Env)
		}
	}

	// Clean shutdown: WS close tears down PTY session without leaking goroutines.
	_ = conn.Close(websocket.StatusNormalClosure, "done")
	<-stopEcho
	time.Sleep(50 * time.Millisecond)
	if goroutinesAfter := runtime.NumGoroutine(); goroutinesAfter > goroutinesBefore+2 {
		t.Fatalf("goroutine leak suspected: before=%d after=%d", goroutinesBefore, goroutinesAfter)
	}
}

func TestCloudShellInvalidRegionFallsBackToPrimary(t *testing.T) {
	sess, fake, _, h, _ := setupTerminalTestEnv(t, []string{"us-east-1"})
	ptySess := dockerctl.NewFakePTYSession("exec-cs-fb")
	fake.ExecInteractiveFn = func(_ context.Context, _ string, _, _ []string, _, _ int) (dockerctl.PTYSession, error) {
		return ptySess, nil
	}

	srv := httptest.NewServer(http.HandlerFunc(h.ServeCloudShell))
	defer srv.Close()

	conn := dialWS(t, srv.URL, "/ws/terminal/cloudshell?region=ap-south-1", sess.ID+".console.localhost:8080")
	_ = conn.Close(websocket.StatusNormalClosure, "bye")
	time.Sleep(30 * time.Millisecond)

	if len(fake.InteractiveExecs) != 1 {
		t.Fatalf("expected 1 interactive exec, got %d", len(fake.InteractiveExecs))
	}
	if !slices.Contains(fake.InteractiveExecs[0].Env, "AWS_DEFAULT_REGION=us-east-1") {
		t.Fatalf("expected fallback to us-east-1, got %v", fake.InteractiveExecs[0].Env)
	}
}

func TestCloudShellImageEnvOverride(t *testing.T) {
	t.Setenv("ARENA_CLOUDSHELL_IMAGE", "")
	if got := cloudShellImage(); got != "aws-arena/cloudshell:local" {
		t.Fatalf("expected default image when env empty, got %q", got)
	}
	t.Setenv("ARENA_CLOUDSHELL_IMAGE", "custom-reg/cloudshell:v2")
	if got := cloudShellImage(); got != "custom-reg/cloudshell:v2" {
		t.Fatalf("expected env override image, got %q", got)
	}

	sess, fake, _, h, _ := setupTerminalTestEnv(t, []string{"us-east-1"})
	ptySess := dockerctl.NewFakePTYSession("exec-cs-img")
	fake.ExecInteractiveFn = func(_ context.Context, _ string, _, _ []string, _, _ int) (dockerctl.PTYSession, error) {
		return ptySess, nil
	}
	srv := httptest.NewServer(http.HandlerFunc(h.ServeCloudShell))
	defer srv.Close()

	conn := dialWS(t, srv.URL, "/ws/terminal/cloudshell", sess.ID+".console.localhost:8080")
	_ = conn.Close(websocket.StatusNormalClosure, "bye")
	time.Sleep(30 * time.Millisecond)

	ctrSpec := fake.Containers["aws-arena-cloudshell-"+sess.ID]
	if ctrSpec.Image != "custom-reg/cloudshell:v2" {
		t.Fatalf("expected overridden image custom-reg/cloudshell:v2, got %q", ctrSpec.Image)
	}
}

func TestCloudShellRoleSwitchClearsStaleToken(t *testing.T) {
	sess, fake, _, h, _ := setupTerminalTestEnv(t, []string{"us-east-1"})
	var curCaller atomic.Pointer[sts.CallerIdentity]
	h.SetCallerResolver(func(_ *http.Request, _ string) *sts.CallerIdentity { return curCaller.Load() })
	started := make(chan []string, 3)
	fake.ExecInteractiveFn = func(_ context.Context, _ string, _, env []string, _, _ int) (dockerctl.PTYSession, error) {
		started <- append([]string(nil), env...)
		return dockerctl.NewFakePTYSession("exec-role"), nil
	}

	srv := httptest.NewServer(http.HandlerFunc(h.ServeCloudShell))
	defer srv.Close()
	host := sess.ID + ".console.localhost:8080"

	waitExecEnv := func() []string {
		t.Helper()
		select {
		case env := <-started:
			return env
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for ExecInteractive")
			return nil
		}
	}

	// 1. Session with AWS_SESSION_TOKEN.
	curCaller.Store(&sts.CallerIdentity{
		SessionID:       sess.ID,
		AccountID:       "111111111111",
		AccessKeyID:     "ASIA-ROLE",
		SecretAccessKey: "SEC-ROLE",
		SessionToken:    "TOK-STALE",
	})
	c1 := dialWS(t, srv.URL, "/ws/terminal/cloudshell", host)
	env1 := waitExecEnv()
	_ = c1.Close(websocket.StatusNormalClosure, "bye")

	// 2. Switch to permanent IAM user without SessionToken -> must explicitly pass empty AWS_SESSION_TOKEN=.
	curCaller.Store(&sts.CallerIdentity{
		SessionID:       sess.ID,
		AccountID:       "111111111111",
		AccessKeyID:     "AKIA-USER",
		SecretAccessKey: "SEC-USER",
		SessionToken:    "",
	})
	c2 := dialWS(t, srv.URL, "/ws/terminal/cloudshell", host)
	env2 := waitExecEnv()
	_ = c2.Close(websocket.StatusNormalClosure, "bye")

	// 3. Nil caller -> all 3 credential vars explicitly cleared.
	curCaller.Store(nil)
	c3 := dialWS(t, srv.URL, "/ws/terminal/cloudshell", host)
	env3 := waitExecEnv()
	_ = c3.Close(websocket.StatusNormalClosure, "bye")

	if !slices.Contains(env1, "AWS_SESSION_TOKEN=TOK-STALE") {
		t.Fatalf("expected TOK-STALE on first exec, got %v", env1)
	}
	if !slices.Contains(env2, "AWS_SESSION_TOKEN=") {
		t.Fatalf("expected explicit empty AWS_SESSION_TOKEN= on second exec, got %v", env2)
	}
	for _, k := range []string{"AWS_ACCESS_KEY_ID=", "AWS_SECRET_ACCESS_KEY=", "AWS_SESSION_TOKEN="} {
		if !slices.Contains(env3, k) {
			t.Fatalf("expected %q on nil-caller exec, got %v", k, env3)
		}
	}
}

func TestServeEC2OwnershipAndStateGuardsAndPTY(t *testing.T) {
	sess, fake, ec2Store, h, _ := setupTerminalTestEnv(t, []string{"us-east-1"})
	ctx := context.Background()

	_ = ec2Store.Put(ctx, sess.ID, "111111111111", "us-east-1", "instance", "i-run", ec2cp.Instance{
		ID: "i-run", AccountID: "111111111111", State: "running", ContainerID: "ctr-run", PrivateIP: "10.0.0.10",
	})
	_ = ec2Store.Put(ctx, sess.ID, "111111111111", "us-east-1", "instance", "i-stop", ec2cp.Instance{
		ID: "i-stop", AccountID: "111111111111", State: "stopped", ContainerID: "ctr-stop", PrivateIP: "10.0.0.11",
	})

	host := sess.ID + ".console.localhost:8080"
	origin := "http://" + host

	// callerResolver returning nil -> 401 Unauthorized (fail closed).
	h.SetCallerResolver(func(_ *http.Request, _ string) *sts.CallerIdentity { return nil })
	reqNil := httptest.NewRequest(http.MethodGet, "/ws/terminal/ec2/i-run", nil)
	reqNil.Host = host
	reqNil.Header.Set("Origin", origin)
	recNil := httptest.NewRecorder()
	h.ServeEC2(recNil, reqNil, "i-run")
	if recNil.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when callerResolver returns nil, got %d %s", recNil.Code, recNil.Body.String())
	}

	// Cross-account caller -> 403.
	h.SetCallerResolver(func(_ *http.Request, _ string) *sts.CallerIdentity {
		return &sts.CallerIdentity{SessionID: sess.ID, AccountID: "222222222222"}
	})
	reqXAcct := httptest.NewRequest(http.MethodGet, "/ws/terminal/ec2/i-run", nil)
	reqXAcct.Host = host
	reqXAcct.Header.Set("Origin", origin)
	recXAcct := httptest.NewRecorder()
	h.ServeEC2(recXAcct, reqXAcct, "i-run")
	if recXAcct.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-account EC2, got %d %s", recXAcct.Code, recXAcct.Body.String())
	}

	// Same account, stopped instance -> 409.
	h.SetCallerResolver(func(_ *http.Request, _ string) *sts.CallerIdentity {
		return &sts.CallerIdentity{SessionID: sess.ID, AccountID: "111111111111"}
	})
	reqStop := httptest.NewRequest(http.MethodGet, "/ws/terminal/ec2/i-stop", nil)
	reqStop.Host = host
	reqStop.Header.Set("Origin", origin)
	recStop := httptest.NewRecorder()
	h.ServeEC2(recStop, reqStop, "i-stop")
	if recStop.Code != http.StatusConflict {
		t.Fatalf("expected 409 for stopped EC2, got %d %s", recStop.Code, recStop.Body.String())
	}

	// Running instance owned by caller -> persistent PTY works!
	ptySess := dockerctl.NewFakePTYSession("exec-ec2-1")
	_, _ = ptySess.WriteOutput([]byte("ec2-ready\r\n"))
	fake.ExecInteractiveFn = func(_ context.Context, containerID string, _, _ []string, _, _ int) (dockerctl.PTYSession, error) {
		if containerID != "ctr-run" {
			t.Errorf("expected container ctr-run, got %s", containerID)
		}
		return ptySess, nil
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeEC2(w, r, "i-run")
	}))
	defer srv.Close()

	conn := dialWS(t, srv.URL, "/ws/terminal/ec2/i-run", host)
	defer conn.Close(websocket.StatusNormalClosure, "bye")

	rctx, rcancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer rcancel()
	mt, data, err := conn.Read(rctx)
	if err != nil {
		t.Fatalf("Read EC2 PTY: %v", err)
	}
	if mt != websocket.MessageBinary || string(data) != "ec2-ready\r\n" {
		t.Fatalf("unexpected EC2 output: type=%v data=%q", mt, data)
	}
	// Closing PTY from shell side closes WS cleanly with StatusNormalClosure (1000).
	_ = ptySess.Close()
	_, _, err = conn.Read(rctx)
	if status := websocket.CloseStatus(err); status != websocket.StatusNormalClosure {
		t.Fatalf("expected WS StatusNormalClosure (1000) on PTY EOF, got status=%v err=%v", status, err)
	}
}

func TestServeECSExecPTY(t *testing.T) {
	sess, fake, ec2Store, h, d := setupTerminalTestEnv(t, []string{"us-east-1"})
	ctx := context.Background()
	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	roleARN, _ := iamStore.CreateRole(ctx, sess.ID, "111111111111", "ExecRole", iam.PolicyDoc{})
	_ = iamStore.PutInlinePolicy(ctx, sess.ID, roleARN, "AllowECSExec", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"ecs:ExecuteCommand"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sess.ID)
	stsSvc := sts.NewService(d, iamStore, eval)
	ecsStore := ecs.NewStore(d)
	rec := reconciler.New(fake, ec2Store, reconciler.Config{})
	ecsSvc := ecs.NewService(ecsStore, fake, ec2Store, rec, stsSvc, iamStore, eval, nil, nil)
	h.SetIAM(iamStore, eval)
	h.SetECS(ecsSvc)
	h.SetCallerResolver(func(_ *http.Request, _ string) *sts.CallerIdentity {
		return &sts.CallerIdentity{SessionID: sess.ID, AccountID: "111111111111", PrincipalARN: roleARN}
	})

	_ = ecsStore.PutTask(ctx, sess.ID, ecs.Task{
		TaskArn:              "arn:aws:ecs:us-east-1:111111111111:task/c1/t-pty",
		AccountID:            "111111111111",
		Region:               "us-east-1",
		LastStatus:           "RUNNING",
		ContainerIDs:         []string{"ctr-ecs-1"},
		EnableExecuteCommand: true,
	})

	ptySess := dockerctl.NewFakePTYSession("exec-ecs-1")
	_, _ = ptySess.WriteOutput([]byte("# "))
	fake.ExecInteractiveFn = func(_ context.Context, containerID string, cmd, _ []string, _, _ int) (dockerctl.PTYSession, error) {
		if containerID != "ctr-ecs-1" {
			t.Errorf("expected ctr-ecs-1, got %s", containerID)
		}
		if len(cmd) == 0 || !strings.Contains(cmd[0], "sh") {
			t.Errorf("expected sh command, got %v", cmd)
		}
		return ptySess, nil
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeECSExec(w, r, "t-pty")
	}))
	defer srv.Close()

	conn := dialWS(t, srv.URL, "/ws/terminal/ecs/t-pty", sess.ID+".console.localhost:8080")
	defer conn.Close(websocket.StatusNormalClosure, "bye")

	rctx, rcancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer rcancel()
	mt, data, err := conn.Read(rctx)
	if err != nil {
		t.Fatalf("Read ECS PTY: %v", err)
	}
	if mt != websocket.MessageBinary || string(data) != "# " {
		t.Fatalf("unexpected ECS output: type=%v data=%q", mt, data)
	}
}

func TestServeSSMRejectsNilCallerBeforeReadinessCheck(t *testing.T) {
	sess, _, _, h, _ := setupTerminalTestEnv(t, []string{"us-east-1"})
	h.SetCallerResolver(func(_ *http.Request, _ string) *sts.CallerIdentity { return nil })

	req := httptest.NewRequest(http.MethodGet, "/ws/terminal/ssm/i-nonexistent", nil)
	req.Host = sess.ID + ".console.localhost:8080"
	req.Header.Set("Origin", "http://"+req.Host)
	rec := httptest.NewRecorder()
	h.ServeSSM(rec, req, "i-nonexistent")

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized when callerResolver returns nil, got %d: %q", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "no active caller identity") {
		t.Fatalf("expected auth error body without readiness leak, got %q", rec.Body.String())
	}
}
