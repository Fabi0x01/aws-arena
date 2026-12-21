package terminal

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/ecs"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
	"github.com/coder/websocket"
)

const (
	wsReadLimitBytes       = 64 * 1024
	defaultPTYRows         = 24
	defaultPTYCols         = 80
	maxPTYRows             = 500
	maxPTYCols             = 1000
	defaultCloudShellImage = "aws-arena/cloudshell:local"
)

func cloudShellImage() string {
	if img := strings.TrimSpace(os.Getenv("ARENA_CLOUDSHELL_IMAGE")); img != "" {
		return img
	}
	return defaultCloudShellImage
}

type resizeControlMsg struct {
	Type string `json:"type"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func initialPTYSize(r *http.Request) (rows, cols int) {
	rows, cols = defaultPTYRows, defaultPTYCols
	if v, err := strconv.Atoi(r.URL.Query().Get("rows")); err == nil && v > 0 {
		rows = clampInt(v, 1, maxPTYRows)
	}
	if v, err := strconv.Atoi(r.URL.Query().Get("cols")); err == nil && v > 0 {
		cols = clampInt(v, 1, maxPTYCols)
	}
	return rows, cols
}

// parseResizeMessage parses a JSON resize control frame.
// Returns isResize=true when type=="resize"; if cols<=0 or rows<=0, ok is false
// so the invalid control frame is ignored rather than clamped or sent to stdin.
func parseResizeMessage(data []byte) (cols, rows int, ok bool, isResize bool) {
	var msg resizeControlMsg
	if err := json.Unmarshal(data, &msg); err != nil || msg.Type != "resize" {
		return 0, 0, false, false
	}
	if msg.Cols <= 0 || msg.Rows <= 0 {
		return 0, 0, false, true
	}
	return clampInt(msg.Cols, 1, maxPTYCols), clampInt(msg.Rows, 1, maxPTYRows), true, true
}

func bridgePTY(ctx context.Context, conn *websocket.Conn, ptySess dockerctl.PTYSession) {
	conn.SetReadLimit(wsReadLimitBytes)
	bridgeCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Unblock any pending ptySess.Read when the WebSocket or request context terminates.
	stopClose := context.AfterFunc(bridgeCtx, func() {
		_ = ptySess.Close()
	})
	defer func() {
		stopClose()
		_ = ptySess.Close()
	}()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer cancel()
		buf := make([]byte, 4096)
		for {
			n, err := ptySess.Read(buf)
			if n > 0 {
				if wErr := conn.Write(bridgeCtx, websocket.MessageBinary, buf[:n]); wErr != nil {
					return
				}
			}
			if err != nil {
				if bridgeCtx.Err() == nil {
					_ = conn.Close(websocket.StatusNormalClosure, "bye")
				}
				return
			}
		}
	}()

	for {
		msgType, data, err := conn.Read(bridgeCtx)
		if err != nil {
			break
		}
		if msgType == websocket.MessageText {
			if cols, rows, ok, isResize := parseResizeMessage(data); isResize {
				if ok {
					rctx, rcancel := context.WithTimeout(bridgeCtx, 3*time.Second)
					_ = ptySess.Resize(rctx, rows, cols)
					rcancel()
				}
				continue
			}
			// Backward compatibility: non-resize text frames are forwarded as raw stdin.
		}
		if len(data) > 0 {
			if _, err := ptySess.Write(data); err != nil {
				break
			}
		}
	}

	cancel()
	_ = ptySess.Close()
	wg.Wait()
}

type Handler struct {
	docker         dockerctl.Client
	ec2Store       *ec2cp.Store
	ecsSvc         *ecs.Service
	sm             *arena.SessionManager
	iamStore       *iam.Store
	eval           *iam.Evaluator
	defaultCaller  func(sessionID string) *sts.CallerIdentity
	callerResolver func(r *http.Request, sessionID string) *sts.CallerIdentity
	scpLookup      func(ctx context.Context, sid, acct string) (string, [][]iam.PolicyDoc, error)
}

func NewHandler(docker dockerctl.Client, ec2Store *ec2cp.Store, sm *arena.SessionManager) *Handler {
	return &Handler{docker: docker, ec2Store: ec2Store, sm: sm}
}

func (h *Handler) SetIAM(iamStore *iam.Store, eval *iam.Evaluator) {
	h.iamStore = iamStore
	h.eval = eval
}

func (h *Handler) SetECS(ecsSvc *ecs.Service) {
	h.ecsSvc = ecsSvc
}

func (h *Handler) SetSCPLookup(fn func(ctx context.Context, sid, acct string) (string, [][]iam.PolicyDoc, error)) {
	h.scpLookup = fn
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
	region := ""
	if len(sess.Regions) > 0 {
		region = sess.Regions[0]
	}
	if qReg := strings.TrimSpace(r.URL.Query().Get("region")); qReg != "" && slices.Contains(sess.Regions, qReg) {
		region = qReg
	}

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

	homeVol := "aws-arena-cs-home-" + sess.ID
	homeVolLabels := map[string]string{
		"aws-arena.session": sess.ID,
		"aws-arena.role":    "cloudshell-home",
	}
	if err := h.docker.EnsureVolume(ctx, homeVol, homeVolLabels); err != nil {
		_ = conn.Write(ctx, websocket.MessageText, []byte("CloudShell volume failed: "+err.Error()+"\r\n"))
		return
	}

	var caller *sts.CallerIdentity
	if h.callerResolver != nil {
		caller = h.callerResolver(r, sess.ID)
	} else if h.defaultCaller != nil {
		caller = h.defaultCaller(sess.ID)
	}
	// Keep container base env free of caller credentials so role switches never inherit stale tokens.
	baseEnv := []string{
		"AWS_ENDPOINT_URL=http://aws-arena-core:4566",
		"TERM=xterm-256color",
		"HOME=/root",
	}
	if _, err := h.docker.RunContainer(ctx, dockerctl.ContainerSpec{
		Name:        csName,
		Image:       cloudShellImage(),
		Network:     csNet,
		CapDrop:     []string{"ALL"},
		SecurityOpt: []string{"no-new-privileges"},
		PidsLimit:   256,
		Binds:       []string{homeVol + ":/root"},
		Env:         baseEnv,
		Labels:      labels,
	}); err != nil && !strings.Contains(err.Error(), "already in use") {
		_ = conn.Write(ctx, websocket.MessageText, []byte("CloudShell failed to start: "+err.Error()+"\r\n"))
		return
	}

	execEnv := []string{
		"AWS_ENDPOINT_URL=http://aws-arena-core:4566",
		"AWS_DEFAULT_REGION=" + region,
		"AWS_REGION=" + region,
		"TERM=xterm-256color",
		"HOME=/root",
	}
	if caller != nil {
		execEnv = append(execEnv,
			"AWS_ACCESS_KEY_ID="+caller.AccessKeyID,
			"AWS_SECRET_ACCESS_KEY="+caller.SecretAccessKey,
			"AWS_SESSION_TOKEN="+caller.SessionToken,
		)
	} else {
		execEnv = append(execEnv,
			"AWS_ACCESS_KEY_ID=",
			"AWS_SECRET_ACCESS_KEY=",
			"AWS_SESSION_TOKEN=",
		)
	}

	rows, cols := initialPTYSize(r)
	ptySess, err := h.docker.ExecInteractive(ctx, csName, []string{"/bin/bash", "-l"}, execEnv, rows, cols)
	if err != nil {
		_ = conn.Write(ctx, websocket.MessageText, []byte("CloudShell PTY failed: "+err.Error()+"\r\n"))
		return
	}
	bridgePTY(ctx, conn, ptySess)
}

func (h *Handler) ServeEC2(w http.ResponseWriter, r *http.Request, instanceID string) {
	sess, ok := h.validateRequest(w, r)
	if !ok {
		return
	}
	var inst ec2cp.Instance
	found, err := h.ec2Store.Get(r.Context(), sess.ID, "instance", instanceID, &inst)
	if err != nil || !found {
		http.Error(w, "instance not found", http.StatusNotFound)
		return
	}
	var caller *sts.CallerIdentity
	if h.callerResolver != nil {
		caller = h.callerResolver(r, sess.ID)
		if caller == nil {
			http.Error(w, "no active caller identity", http.StatusUnauthorized)
			return
		}
	} else if h.defaultCaller != nil {
		caller = h.defaultCaller(sess.ID)
	}
	if caller != nil && inst.AccountID != "" && caller.AccountID != "" && inst.AccountID != caller.AccountID {
		http.Error(w, "forbidden: instance belongs to another account", http.StatusForbidden)
		return
	}
	if inst.State != "running" || inst.ContainerID == "" {
		http.Error(w, "instance not running", http.StatusConflict)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "bye")

	ctx := r.Context()
	rows, cols := initialPTYSize(r)
	ptySess, err := h.docker.ExecInteractive(ctx, inst.ContainerID, []string{"/bin/bash", "-l"}, []string{"TERM=xterm-256color"}, rows, cols)
	if err != nil {
		_ = conn.Write(ctx, websocket.MessageText, []byte("EC2 PTY failed: "+err.Error()+"\r\n"))
		return
	}
	bridgePTY(ctx, conn, ptySess)
}

// CheckSSMReadiness verifies that instanceID belongs to callerAcct, has an Instance Profile
// authorized for ssm:StartSession & ssmmessages:CreateControlChannel, and has a VPC path to SSM
// (0.0.0.0/0 -> IGW/NAT or Interface VPC Endpoints for ssm, ssmmessages, and ec2messages).
func (h *Handler) CheckSSMReadiness(ctx context.Context, sid, callerAcct, instanceID string) (int, string) {
	var inst ec2cp.Instance
	found, err := h.ec2Store.Get(ctx, sid, "instance", instanceID, &inst)
	if err != nil || !found || (inst.AccountID != "" && callerAcct != "" && inst.AccountID != callerAcct) {
		return http.StatusNotFound, "instance not found"
	}
	if inst.State != "running" {
		return http.StatusBadRequest, "instance is not running"
	}
	if inst.IamInstanceProfileARN == "" {
		return http.StatusForbidden, "instance has no IAM instance profile attached"
	}
	roleARN := inst.IamInstanceProfileARN
	if h.iamStore != nil {
		if prof, err := h.iamStore.GetPrincipal(ctx, sid, inst.IamInstanceProfileARN); err == nil && prof != nil && (prof.AccountID == "" || prof.AccountID == inst.AccountID) && len(prof.Roles) > 0 {
			roleARN = prof.Roles[0]
		}
	}
	if h.eval != nil {
		var mgmt string
		var levels [][]iam.PolicyDoc
		if h.scpLookup != nil {
			var scpErr error
			mgmt, levels, scpErr = h.scpLookup(ctx, sid, inst.AccountID)
			if scpErr != nil {
				return http.StatusInternalServerError, "failed resolving SCP chain"
			}
		}
		// Real AWS checks ssmmessages:CreateControlChannel + ssm:UpdateInstanceInformation on the instance role
		// (AmazonSSMManagedInstanceCore). Accept ssm:StartSession as well for backward compatibility with M3 labs.
		ctrlDec := h.eval.Evaluate(ctx, sid, iam.EvalRequest{
			AccountID: inst.AccountID, ManagementAccountID: mgmt,
			PrincipalARN: roleARN, Action: "ssmmessages:CreateControlChannel", Resource: "*", SCPLevels: levels,
		})
		if !ctrlDec.Allowed {
			return http.StatusForbidden, fmt.Sprintf("instance profile denied ssmmessages:CreateControlChannel: %s", ctrlDec.Reason)
		}
		updateDec := h.eval.Evaluate(ctx, sid, iam.EvalRequest{
			AccountID: inst.AccountID, ManagementAccountID: mgmt,
			PrincipalARN: roleARN, Action: "ssm:UpdateInstanceInformation", Resource: "*", SCPLevels: levels,
		})
		startDec := h.eval.Evaluate(ctx, sid, iam.EvalRequest{
			AccountID: inst.AccountID, ManagementAccountID: mgmt,
			PrincipalARN: roleARN, Action: "ssm:StartSession", Resource: "*", SCPLevels: levels,
		})
		if !updateDec.Allowed && !startDec.Allowed {
			return http.StatusForbidden, fmt.Sprintf("instance profile denied ssm:UpdateInstanceInformation / ssm:StartSession: %s", updateDec.Reason)
		}
	}

	// Verify real VPC connectivity: default route to IGW/NAT OR Interface VPCEs for ssm/ssmmessages/ec2messages.
	rtbs, _ := ec2cp.ListTypedByAccount[ec2cp.RouteTable](ctx, h.ec2Store, sid, inst.AccountID, "rtb")
	var chosenRTB *ec2cp.RouteTable
	for i := range rtbs {
		if rtbs[i].VpcID == inst.VpcID && slices.Contains(rtbs[i].SubnetIDs, inst.SubnetID) {
			chosenRTB = &rtbs[i]
			break
		}
	}
	if chosenRTB == nil {
		for i := range rtbs {
			if rtbs[i].VpcID == inst.VpcID && rtbs[i].IsMain {
				chosenRTB = &rtbs[i]
				break
			}
		}
	}
	hasEgress := false
	if chosenRTB != nil {
		for _, rt := range chosenRTB.Routes {
			if rt.DestinationCidrBlock == "0.0.0.0/0" && (strings.HasPrefix(rt.GatewayID, "igw-") || strings.HasPrefix(rt.NatGatewayID, "nat-")) {
				hasEgress = true
			}
		}
	}
	if !hasEgress {
		vpces, _ := ec2cp.ListTypedByAccount[ec2cp.VpcEndpoint](ctx, h.ec2Store, sid, inst.AccountID, "vpce")
		have := map[string]bool{}
		for _, v := range vpces {
			if v.VpcID != inst.VpcID || v.State != "available" || v.Type != "Interface" {
				continue
			}
			for _, suffix := range []string{".ssm", ".ssmmessages", ".ec2messages"} {
				if strings.HasSuffix(v.ServiceName, suffix) {
					have[suffix] = true
				}
			}
		}
		if !have[".ssm"] || !have[".ssmmessages"] || !have[".ec2messages"] {
			return http.StatusBadGateway, "no route to SSM: add NAT/IGW or Interface VPC Endpoints for ssm, ssmmessages, and ec2messages"
		}
	}
	return http.StatusOK, ""
}

func (h *Handler) ServeSSM(w http.ResponseWriter, r *http.Request, instanceID string) {
	sess, ok := h.validateRequest(w, r)
	if !ok {
		return
	}
	acct := sess.AccountID
	var callerPrincipal string
	if h.callerResolver != nil {
		c := h.callerResolver(r, sess.ID)
		if c == nil {
			http.Error(w, "no active caller identity", http.StatusUnauthorized)
			return
		}
		acct = c.AccountID
		callerPrincipal = c.PrincipalARN
	}
	if status, msg := h.CheckSSMReadiness(r.Context(), sess.ID, acct, instanceID); status != http.StatusOK {
		http.Error(w, msg, status)
		return
	}
	if callerPrincipal != "" && h.eval != nil {
		var inst ec2cp.Instance
		if found, _ := h.ec2Store.Get(r.Context(), sess.ID, "instance", instanceID, &inst); found {
			var mgmt string
			var levels [][]iam.PolicyDoc
			if h.scpLookup != nil {
				var scpErr error
				mgmt, levels, scpErr = h.scpLookup(r.Context(), sess.ID, acct)
				if scpErr != nil {
					http.Error(w, "failed resolving SCP chain", http.StatusInternalServerError)
					return
				}
			}
			instARN := fmt.Sprintf("arn:aws:ec2:%s:%s:instance/%s", inst.Region, inst.AccountID, instanceID)
			dec := h.eval.Evaluate(r.Context(), sess.ID, iam.EvalRequest{
				AccountID: acct, ManagementAccountID: mgmt,
				PrincipalARN: callerPrincipal, Action: "ssm:StartSession", Resource: instARN, SCPLevels: levels,
			})
			if !dec.Allowed {
				http.Error(w, fmt.Sprintf("caller denied ssm:StartSession: %s", dec.Reason), http.StatusForbidden)
				return
			}
		}
	}
	h.ServeEC2(w, r, instanceID)
}

func (h *Handler) ServeECSExec(w http.ResponseWriter, r *http.Request, taskID string) {
	sess, ok := h.validateRequest(w, r)
	if !ok {
		return
	}
	if h.ecsSvc == nil {
		http.Error(w, "ECS unavailable", http.StatusServiceUnavailable)
		return
	}
	var caller *sts.CallerIdentity
	if h.callerResolver != nil {
		caller = h.callerResolver(r, sess.ID)
		if caller == nil {
			http.Error(w, "no active caller identity", http.StatusUnauthorized)
			return
		}
	} else if h.defaultCaller != nil {
		caller = h.defaultCaller(sess.ID)
	}
	acct := sess.AccountID
	prinARN := sess.StartingPrincipalARN
	parentARN := ""
	var sessPolicy *iam.PolicyDoc
	if caller != nil {
		acct = caller.AccountID
		prinARN = caller.PrincipalARN
		parentARN = caller.ParentPrincipalARN
		sessPolicy = caller.SessionPolicy
	}
	task, err := h.ecsSvc.ResolveTaskForExec(r.Context(), sess.ID, acct, taskID)
	if err != nil {
		http.Error(w, "task not found", http.StatusNotFound)
		return
	}
	if qReg := strings.TrimSpace(r.URL.Query().Get("region")); qReg != "" && task.Region != "" && task.Region != qReg {
		http.Error(w, "task not found in region "+qReg, http.StatusNotFound)
		return
	}
	if !task.EnableExecuteCommand {
		http.Error(w, "ECS Exec is not enabled for this task", http.StatusForbidden)
		return
	}
	if task.LastStatus != "RUNNING" || len(task.ContainerIDs) == 0 {
		http.Error(w, "task is not running", http.StatusBadRequest)
		return
	}
	targetIdx := 0
	if qContainer := strings.TrimSpace(r.URL.Query().Get("container")); qContainer != "" {
		foundIdx := -1
		for i, c := range task.Containers {
			if c.Name == qContainer {
				foundIdx = i
				break
			}
		}
		if foundIdx < 0 || foundIdx >= len(task.ContainerIDs) {
			http.Error(w, "container not found in task", http.StatusBadRequest)
			return
		}
		targetIdx = foundIdx
	}
	if h.eval != nil {
		var mgmt string
		var levels [][]iam.PolicyDoc
		if h.scpLookup != nil {
			var scpErr error
			mgmt, levels, scpErr = h.scpLookup(r.Context(), sess.ID, acct)
			if scpErr != nil {
				http.Error(w, "failed resolving SCP chain", http.StatusInternalServerError)
				return
			}
		}
		dec := h.eval.Evaluate(r.Context(), sess.ID, iam.EvalRequest{
			AccountID:           acct,
			ManagementAccountID: mgmt,
			PrincipalARN:        prinARN,
			ParentPrincipalARN:  parentARN,
			SessionPolicy:       sessPolicy,
			Action:              "ecs:ExecuteCommand",
			Resource:            task.TaskArn,
			Context:             map[string]string{"aws:RequestedRegion": task.Region},
			SCPLevels:           levels,
		})
		if !dec.Allowed {
			http.Error(w, "ecs:ExecuteCommand denied: "+dec.Reason, http.StatusForbidden)
			return
		}
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "bye")

	ctx := r.Context()
	rows, cols := initialPTYSize(r)
	ptySess, err := h.docker.ExecInteractive(ctx, task.ContainerIDs[targetIdx], []string{"/bin/sh", "-i"}, []string{"TERM=xterm-256color"}, rows, cols)
	if err != nil {
		_ = conn.Write(ctx, websocket.MessageText, []byte("ECS Exec PTY failed: "+err.Error()+"\r\n"))
		return
	}
	bridgePTY(ctx, conn, ptySess)
}
