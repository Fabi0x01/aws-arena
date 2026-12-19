package terminal

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/ecs"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
	"github.com/coder/websocket"
)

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
		for _, act := range []string{"ssm:StartSession", "ssmmessages:CreateControlChannel"} {
			dec := h.eval.Evaluate(ctx, sid, iam.EvalRequest{
				AccountID: inst.AccountID, ManagementAccountID: mgmt,
				PrincipalARN: roleARN, Action: act, Resource: "*", SCPLevels: levels,
			})
			if !dec.Allowed {
				return http.StatusForbidden, fmt.Sprintf("instance profile denied %s: %s", act, dec.Reason)
			}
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
	if h.callerResolver != nil {
		if c := h.callerResolver(r, sess.ID); c != nil {
			acct = c.AccountID
		}
	}
	if status, msg := h.CheckSSMReadiness(r.Context(), sess.ID, acct, instanceID); status != http.StatusOK {
		http.Error(w, msg, status)
		return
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
	shortID := task.TaskArn[strings.LastIndex(task.TaskArn, "/")+1:]
	_ = conn.Write(ctx, websocket.MessageText, []byte("Connected to ECS task "+shortID+"\r\n$ "))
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
		stdout, stderr, _, execErr := h.docker.Exec(execCtx, task.ContainerIDs[targetIdx], []string{"sh", "-c", cmd})
		cancel()
		out := stdout + stderr
		if execErr != nil {
			out += "\r\nerror: " + execErr.Error()
		}
		_ = conn.Write(ctx, websocket.MessageText, []byte("\r\n"+out+"\r\n$ "))
	}
}
