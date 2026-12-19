package terminal

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
	"github.com/coder/websocket"
)

type Handler struct {
	docker         dockerctl.Client
	ec2Store       *ec2cp.Store
	sm             *arena.SessionManager
	defaultCaller  func(sessionID string) *sts.CallerIdentity
	callerResolver func(r *http.Request, sessionID string) *sts.CallerIdentity
}

func NewHandler(docker dockerctl.Client, ec2Store *ec2cp.Store, sm *arena.SessionManager) *Handler {
	return &Handler{docker: docker, ec2Store: ec2Store, sm: sm}
}

func (h *Handler) SetDefaultCaller(fn func(sessionID string) *sts.CallerIdentity) {
	h.defaultCaller = fn
}

func (h *Handler) SetCallerResolver(fn func(r *http.Request, sessionID string) *sts.CallerIdentity) {
	h.callerResolver = fn
}

func (h *Handler) validateRequest(w http.ResponseWriter, r *http.Request) (*arena.Session, bool) {
	sess := h.sm.Active()
	host := r.Host
	if idx := strings.IndexByte(host, ':'); idx >= 0 {
		host = host[:idx]
	}
	reqSID := strings.TrimSuffix(host, ".console.localhost")
	if sess == nil || reqSID == host || reqSID != sess.ID {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusGone)
		_, _ = w.Write([]byte(`{"error":"session_expired"}`))
		return nil, false
	}

	origin := r.Header.Get("Origin")
	if origin == "" {
		http.Error(w, "missing Origin", http.StatusForbidden)
		return nil, false
	}
	u, err := url.Parse(origin)
	if err != nil || !strings.EqualFold(u.Host, r.Host) {
		http.Error(w, "origin mismatch", http.StatusForbidden)
		return nil, false
	}
	return sess, true
}

func (h *Handler) ServeCloudShell(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.validateRequest(w, r)
	if !ok {
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "bye")

	ctx := r.Context()
	csName := "aws-arena-cloudshell-" + sess.ID
	csNet := "aws-arena-cs-" + sess.ID
	labels := map[string]string{
		"aws-arena.session": sess.ID,
		"aws-arena.role":    "cloudshell",
	}
	if _, err := h.docker.EnsureNetwork(ctx, csNet, "", true, labels); err == nil {
		_ = h.docker.ConnectNetwork(ctx, csNet, "aws-arena-core", "")
	} else {
		csNet = "aws-arena-mgmt"
	}
	var caller *sts.CallerIdentity
	if h.callerResolver != nil {
		caller = h.callerResolver(r, sess.ID)
	} else if h.defaultCaller != nil {
		caller = h.defaultCaller(sess.ID)
	}
	env := []string{
		"AWS_ENDPOINT_URL=http://aws-arena-core:4566",
		"AWS_DEFAULT_REGION=" + sess.Regions[0],
	}
	if caller != nil {
		env = append(env, "AWS_ACCESS_KEY_ID="+caller.AccessKeyID, "AWS_SECRET_ACCESS_KEY="+caller.SecretAccessKey)
		if caller.SessionToken != "" {
			env = append(env, "AWS_SESSION_TOKEN="+caller.SessionToken)
		}
	}
	if _, err := h.docker.RunContainer(ctx, dockerctl.ContainerSpec{
		Name:        csName,
		Image:       "aws-arena/ec2-al2023:local",
		Network:     csNet,
		CapDrop:     []string{"ALL"},
		SecurityOpt: []string{"no-new-privileges"},
		PidsLimit:   256,
		Env:         env,
		Labels:      labels,
	}); err != nil && !strings.Contains(err.Error(), "already in use") {
		_ = conn.Write(ctx, websocket.MessageText, []byte("CloudShell failed to start: "+err.Error()+"\r\n"))
		return
	}

	execEnvCmd := []string{"env"}
	if caller == nil || caller.SessionToken == "" {
		execEnvCmd = append(execEnvCmd, "-u", "AWS_SESSION_TOKEN")
	}
	execEnvCmd = append(execEnvCmd, "AWS_ENDPOINT_URL=http://aws-arena-core:4566", "AWS_DEFAULT_REGION="+sess.Regions[0])
	welcomePrin := ""
	if caller != nil {
		execEnvCmd = append(execEnvCmd, "AWS_ACCESS_KEY_ID="+caller.AccessKeyID, "AWS_SECRET_ACCESS_KEY="+caller.SecretAccessKey)
		if caller.SessionToken != "" {
			execEnvCmd = append(execEnvCmd, "AWS_SESSION_TOKEN="+caller.SessionToken)
		}
		welcomePrin = " [" + caller.PrincipalARN + " @ " + caller.AccountID + "]"
	}
	welcome := "AWS Arena CloudShell — session " + sess.ID + " (" + sess.Regions[0] + ")" + welcomePrin + "\r\n$ "
	_ = conn.Write(ctx, websocket.MessageText, []byte(welcome))
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		line := strings.TrimSpace(string(data))
		if line == "" {
			_ = conn.Write(ctx, websocket.MessageText, []byte("\r\n$ "))
			continue
		}
		execCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		cmd := append(append([]string(nil), execEnvCmd...), "bash", "-c", line)
		stdout, stderr, _, execErr := h.docker.Exec(execCtx, csName, cmd)
		cancel()
		out := stdout + stderr
		if execErr != nil {
			out += "\r\nerror: " + execErr.Error()
		}
		_ = conn.Write(ctx, websocket.MessageText, []byte("\r\n"+out+"\r\n$ "))
	}
}

func (h *Handler) ServeEC2(w http.ResponseWriter, r *http.Request, instanceID string) {
	sess, ok := h.validateRequest(w, r)
	if !ok {
		return
	}
	var inst ec2cp.Instance
	found, err := h.ec2Store.Get(r.Context(), sess.ID, "instance", instanceID, &inst)
	if err != nil || !found || inst.ContainerID == "" {
		http.Error(w, "instance not running", http.StatusNotFound)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "bye")

	ctx := r.Context()
	_ = conn.Write(ctx, websocket.MessageText, []byte("Connected to "+instanceID+" ("+inst.PrivateIP+")\r\n$ "))
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		cmd := strings.TrimSpace(string(data))
		if cmd == "" {
			_ = conn.Write(ctx, websocket.MessageText, []byte("\r\n$ "))
			continue
		}
		execCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		stdout, stderr, _, execErr := h.docker.Exec(execCtx, inst.ContainerID, []string{"bash", "-c", cmd})
		cancel()
		out := stdout + stderr
		if execErr != nil {
			out += "\r\nerror: " + execErr.Error()
		}
		_ = conn.Write(ctx, websocket.MessageText, []byte("\r\n"+out+"\r\n$ "))
	}
}
