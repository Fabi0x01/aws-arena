package ecs

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func roleBelongsToAccount(roleARN, accountID string) bool {
	if roleARN == "" {
		return true
	}
	parts := strings.Split(roleARN, ":")
	return len(parts) >= 6 && parts[0] == "arn" && parts[2] == "iam" && parts[4] == accountID
}

// parseECRImage checks whether imageRef points at the local AWS Arena ECR registry
// (including alternate loopback addresses such as 127.0.0.2, [::1], 0.0.0.0, or aws-arena-core).
func parseECRImage(imageRef, ecrEndpoint string) (repoAcct, repoName string, isECR bool) {
	ep := strings.TrimPrefix(strings.TrimPrefix(ecrEndpoint, "http://"), "https://")
	ep = strings.TrimRight(ep, "/")
	epPort := "5000"
	if _, p, err := net.SplitHostPort(ep); err == nil && p != "" {
		epPort = p
	}
	hostPart, rest, hasSlash := strings.Cut(imageRef, "/")
	if !hasSlash || hostPart == "" {
		return "", "", false
	}
	h, port, err := net.SplitHostPort(hostPart)
	if err != nil {
		return "", "", false
	}
	matchedHost := hostPart == ep || (port == epPort && (strings.EqualFold(h, "localhost") || strings.EqualFold(h, "aws-arena-core")))
	if !matchedHost && port == epPort {
		if ip := net.ParseIP(h); ip != nil && (ip.IsLoopback() || ip.IsUnspecified()) {
			matchedHost = true
		}
	}
	if !matchedHost {
		return "", "", false
	}
	// Strip digest or tag suffix.
	if idx := strings.IndexByte(rest, '@'); idx >= 0 {
		rest = rest[:idx]
	} else if idx := strings.LastIndexByte(rest, ':'); idx >= 0 {
		rest = rest[:idx]
	}
	acct, repo, ok := strings.Cut(rest, "/")
	if ok && acct != "" && repo != "" {
		return acct, repo, true
	}
	return "", "", false
}

func (s *Service) checkVPCReachabilityForECR(ctx context.Context, sid, vpcID, subnetID, region string) error {
	if s.ec2Store == nil || vpcID == "" {
		return nil
	}
	// Public/NAT route (when session is not air-gapped) allows ECR access.
	if !s.isAirGapped() {
		rtbs, _ := ec2cp.ListTyped[ec2cp.RouteTable](ctx, s.ec2Store, sid, "rtb")
		associated := false
		for _, rtb := range rtbs {
			if rtb.VpcID != vpcID {
				continue
			}
			for _, sub := range rtb.SubnetIDs {
				if sub == subnetID {
					associated = true
					for _, rt := range rtb.Routes {
						if rt.DestinationCidrBlock == "0.0.0.0/0" && (strings.HasPrefix(rt.GatewayID, "igw-") || rt.NatGatewayID != "") {
							return nil
						}
					}
				}
			}
		}
		if !associated {
			for _, rtb := range rtbs {
				if rtb.VpcID == vpcID && rtb.IsMain {
					for _, rt := range rtb.Routes {
						if rt.DestinationCidrBlock == "0.0.0.0/0" && (strings.HasPrefix(rt.GatewayID, "igw-") || rt.NatGatewayID != "") {
							return nil
						}
					}
				}
			}
		}
	}
	// Otherwise require both ecr.api and ecr.dkr Interface VPC endpoints in available state.
	vpces, _ := ec2cp.ListTyped[ec2cp.VpcEndpoint](ctx, s.ec2Store, sid, "vpce")
	hasAPI, hasDKR := false, false
	wantAPI := "com.amazonaws." + region + ".ecr.api"
	wantDKR := "com.amazonaws." + region + ".ecr.dkr"
	for _, v := range vpces {
		if v.VpcID != vpcID || v.State != "available" {
			continue
		}
		if v.ServiceName == wantAPI {
			hasAPI = true
		}
		if v.ServiceName == wantDKR {
			hasDKR = true
		}
	}
	if hasAPI && hasDKR {
		return nil
	}
	return fmt.Errorf("CannotPullContainerError: private subnet %s has no route or ECR VPC endpoints (%s & %s)", subnetID, wantAPI, wantDKR)
}

func (s *Service) evalActions(ctx context.Context, sid, callerAcct, resourceAcct, reg, principalARN string, actions []string, resource string) error {
	if s.eval == nil || principalARN == "" {
		return nil
	}
	if resourceAcct == "" {
		resourceAcct = callerAcct
	}
	var mgmtAcct string
	var scpLevels [][]iam.PolicyDoc
	if fn := s.getSCPLookup(); fn != nil {
		var err error
		mgmtAcct, scpLevels, err = fn(ctx, sid, callerAcct)
		if err != nil {
			return fmt.Errorf("failed resolving SCP chain: %w", err)
		}
	}
	for _, act := range actions {
		dec := s.eval.Evaluate(ctx, sid, iam.EvalRequest{
			AccountID:           resourceAcct,
			ManagementAccountID: mgmtAcct,
			PrincipalARN:        principalARN,
			Action:              act,
			Resource:            resource,
			Context:             map[string]string{"aws:RequestedRegion": reg},
			SCPLevels:           scpLevels,
		})
		if !dec.Allowed {
			return fmt.Errorf("AccessDeniedException: %s on %s (%s)", act, resource, dec.Reason)
		}
	}
	return nil
}

func computeAllowRouterPorts(sgs []ec2cp.SecurityGroup, sgIDs []string) []int {
	seenPort := map[int]bool{}
	var out []int
	for _, g := range sgs {
		if !containsStr(sgIDs, g.ID) {
			continue
		}
		for _, r := range g.Ingress {
			p := strings.ToLower(r.Protocol)
			if p != "tcp" && p != "6" && p != "-1" && p != "all" {
				continue
			}
			if r.CidrIP == "" && r.SourceSecurityGroupID == "" {
				continue
			}
			if r.FromPort > 0 && r.ToPort >= r.FromPort && r.ToPort-r.FromPort <= 16 {
				for port := r.FromPort; port <= r.ToPort; port++ {
					if !seenPort[port] {
						seenPort[port] = true
						out = append(out, port)
					}
				}
			}
		}
	}
	return out
}

func (s *Service) launchTask(ctx context.Context, sid, acct, reg string, cluster Cluster, td TaskDefinition, netCfg NetworkConfiguration, svcName string, lbs []LoadBalancerConfig, group string, enableExec bool) (Task, error) {
	if s.isStopped(sid) {
		return Task{}, fmt.Errorf("session %s stopped", sid)
	}
	now := float64(time.Now().UTC().Unix())
	taskID := randHex(16)
	taskARN := fmt.Sprintf("arn:aws:ecs:%s:%s:task/%s/%s", reg, acct, cluster.ClusterName, taskID)
	task := Task{
		TaskArn:           taskARN,
		ClusterArn:        cluster.ClusterArn,
		TaskDefinitionArn: td.TaskDefinitionArn,
		Group:             group,
		LaunchType:        "FARGATE",
		LastStatus:        "PROVISIONING",
		DesiredStatus:        "RUNNING",
		EnableExecuteCommand: enableExec,
		CreatedAt:            now,
		AccountID:         acct,
		Region:            reg,
		ServiceName:       svcName,
	}

	failTask := func(reason string) (Task, error) {
		task.LastStatus = "STOPPED"
		task.DesiredStatus = "STOPPED"
		task.StoppedReason = reason
		task.StoppedAt = float64(time.Now().UTC().Unix())
		_ = s.store.PutTask(ctx, sid, task)
		return task, nil
	}

	if td.ExecutionRoleArn != "" && !roleBelongsToAccount(td.ExecutionRoleArn, acct) {
		return failTask("ResourceInitializationError: executionRoleArn must belong to account " + acct)
	}
	if td.TaskRoleArn != "" && !roleBelongsToAccount(td.TaskRoleArn, acct) {
		return failTask("ResourceInitializationError: taskRoleArn must belong to account " + acct)
	}

	// Resolve VPC subnet & allocate private IP.
	network := "aws-arena-mgmt"
	var ip, routerIP, vpcID, subID string
	var dns, sgIDs []string
	if netCfg.AwsvpcConfiguration != nil && len(netCfg.AwsvpcConfiguration.Subnets) > 0 && s.ec2Store != nil {
		subID = netCfg.AwsvpcConfiguration.Subnets[0]
		sgIDs = append([]string(nil), netCfg.AwsvpcConfiguration.SecurityGroups...)
		var sub ec2cp.Subnet
		ok, err := s.ec2Store.Get(ctx, sid, "subnet", subID, &sub)
		if err != nil || !ok || (sub.AccountID != "" && sub.AccountID != acct) {
			return failTask("ResourceInitializationError: subnet not found or unauthorized: " + subID)
		}
		vpcID = sub.VpcID
		routerIP = sub.RouterIP
		if routerIP != "" {
			dns = []string{routerIP}
		}
		if s.ec2Store != nil && len(sgIDs) > 0 {
			for _, sgID := range sgIDs {
				var sg ec2cp.SecurityGroup
				ok, _ := s.ec2Store.Get(ctx, sid, "sg", sgID, &sg)
				if !ok || (sg.AccountID != "" && sg.AccountID != acct) || sg.VpcID != vpcID {
					return failTask("ResourceInitializationError: security group not found or mismatched VPC: " + sgID)
				}
			}
		}
		if s.rec != nil && s.rec.RouterForVPC(vpcID) == "" {
			_ = s.rec.ReconcileNow(ctx, sid)
		}
		s.ipMu.Lock()
		used := s.ec2Store.UsedSubnetIPs(ctx, sid, subID)
		existingTasks, _ := s.store.ListTasks(ctx, sid, "")
		for _, t := range existingTasks {
			if t.SubnetID == subID && t.LastStatus != "STOPPED" && t.PrivateIP != "" {
				used[t.PrivateIP] = true
			}
		}
		allocIP, err := ec2cp.AllocateNextIP(sub.CidrBlock, used)
		s.ipMu.Unlock()
		if err != nil {
			return failTask("ResourceInitializationError: " + err.Error())
		}
		ip = allocIP
		network = fmt.Sprintf("aws-arena-%s-%s", sid, subID)
		task.PrivateIP = ip
		task.SubnetID = subID
		task.VpcID = vpcID
		task.SecurityGroupIDs = sgIDs
	}

	// Validate ECR pull permissions & reachability before launching containers.
	ecrEndpoint := ""
	if s.ecr != nil {
		ecrEndpoint = s.ecr.Endpoint()
	}
	for _, cd := range td.ContainerDefinitions {
		repoAcct, repoName, isECR := parseECRImage(cd.Image, ecrEndpoint)
		if !isECR {
			continue
		}
		if td.ExecutionRoleArn == "" {
			return failTask("ResourceInitializationError: executionRoleArn is required to pull images from ECR")
		}
		if vpcID != "" {
			if err := s.checkVPCReachabilityForECR(ctx, sid, vpcID, subID, reg); err != nil {
				return failTask(err.Error())
			}
		}
		resRegion := reg
		if s.ecr != nil {
			if repo, ok, _ := s.ecr.Store().FindRepoByAccountAndName(ctx, sid, repoAcct, reg, repoName); ok && repo.Region != "" {
				resRegion = repo.Region
			}
		}
		resARN := fmt.Sprintf("arn:aws:ecr:%s:%s:repository/%s", resRegion, repoAcct, repoName)
		if err := s.evalActions(ctx, sid, acct, repoAcct, resRegion, td.ExecutionRoleArn, []string{"ecr:GetAuthorizationToken", "ecr:BatchGetImage", "ecr:GetDownloadUrlForLayer"}, resARN); err != nil {
			return failTask("CannotPullContainerError: " + err.Error())
		}
		if s.docker != nil && !s.docker.ImageExists(ctx, cd.Image) {
			var authB64 string
			if s.ecr != nil {
				tok := s.ecr.IssueInternalToken(sid, acct, reg, td.ExecutionRoleArn)
				cfgJSON, _ := json.Marshal(map[string]string{"username": "AWS", "password": tok})
				authB64 = base64.StdEncoding.EncodeToString(cfgJSON)
			}
			if err := s.docker.PullImage(ctx, cd.Image, authB64); err != nil {
				return failTask("CannotPullContainerError: " + err.Error())
			}
		}
	}

	// Build shared environment & taskRoleArn temporary ASIA credentials.
	baseEnv := []string{
		"AWS_REGION=" + reg,
		"AWS_DEFAULT_REGION=" + reg,
	}
	if routerIP != "" {
		baseEnv = append(baseEnv, "AWS_ENDPOINT_URL=http://"+routerIP+":4568")
	} else {
		baseEnv = append(baseEnv, "AWS_ENDPOINT_URL=http://aws-arena-core:4566")
	}
	var credToken string
	if td.TaskRoleArn != "" && s.stsSvc != nil {
		svcCaller := &sts.CallerIdentity{
			SessionID:    sid,
			AccountID:    acct,
			PrincipalARN: "ecs-tasks.amazonaws.com",
		}
		creds, err := s.stsSvc.AssumeRoleInternal(ctx, svcCaller, td.TaskRoleArn, taskID, "", "", 3600)
		if err != nil || creds == nil {
			return failTask(fmt.Sprintf("ResourceInitializationError: unable to assume taskRoleArn %s: %v", td.TaskRoleArn, err))
		}
		credToken = randHex(16)
		s.credsMu.Lock()
		s.taskCreds[credToken] = taskCredEntry{
			SessionID:  sid,
			RoleARN:    td.TaskRoleArn,
			Creds:      creds,
			Expiration: time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
			ExpiresAt:  time.Now().UTC().Add(time.Hour),
		}
		s.taskCredToken[taskARN] = credToken
		s.credsMu.Unlock()
		baseEnv = append(baseEnv,
			"AWS_ACCESS_KEY_ID="+creds.AccessKeyID,
			"AWS_SECRET_ACCESS_KEY="+creds.SecretAccessKey,
			"AWS_SESSION_TOKEN="+creds.SessionToken,
			"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI=/internal/ecs/credentials/"+credToken,
		)
	}

	// Determine log configuration permission if awslogs is requested.
	var logGroup, logStream string
	for _, cd := range td.ContainerDefinitions {
		if cd.LogConfiguration != nil && cd.LogConfiguration.LogDriver == "awslogs" {
			grp := cd.LogConfiguration.Options["awslogs-group"]
			if grp != "" {
				if td.ExecutionRoleArn == "" {
					s.dropCredToken(taskARN, credToken)
					return failTask("ResourceInitializationError: executionRoleArn is required for awslogs log driver")
				}
				logRes := fmt.Sprintf("arn:aws:logs:%s:%s:log-group:%s:*", reg, acct, grp)
				if err := s.evalActions(ctx, sid, acct, acct, reg, td.ExecutionRoleArn, []string{"logs:CreateLogGroup", "logs:CreateLogStream", "logs:PutLogEvents"}, logRes); err != nil {
					s.dropCredToken(taskARN, credToken)
					return failTask("ResourceInitializationError: executionRoleArn denied CloudWatch Logs: " + err.Error())
				}
				prefix := cd.LogConfiguration.Options["awslogs-stream-prefix"]
				if prefix == "" {
					prefix = "ecs"
				}
				logGroup = grp
				logStream = fmt.Sprintf("%s/%s/%s", prefix, cd.Name, taskID[:8])
				break
			}
		}
	}
	task.LogGroup = logGroup
	task.LogStream = logStream

	// Compute ports permitted from vpc-router into this task container by attached SGs.
	var allowRouterPorts []int
	if vpcID != "" && s.ec2Store != nil && len(sgIDs) > 0 {
		sgs, _ := ec2cp.ListTypedByAccount[ec2cp.SecurityGroup](ctx, s.ec2Store, sid, acct, "sg")
		allowRouterPorts = computeAllowRouterPorts(sgs, sgIDs)
	}

	var primaryCID string
	var taskMem int64
	if td.Memory != "" {
		if m, err := strconv.ParseInt(td.Memory, 10, 64); err == nil && m > 0 {
			taskMem = m * 1024 * 1024
		}
	}

	for i, cd := range td.ContainerDefinitions {
		env := append([]string(nil), baseEnv...)
		for _, kv := range cd.Environment {
			env = append(env, kv.Name+"="+kv.Value)
		}
		mem := taskMem
		if cd.Memory > 0 {
			mem = int64(cd.Memory) * 1024 * 1024
		}
		if mem == 0 {
			mem = 256 * 1024 * 1024
		}
		name := fmt.Sprintf("aws-arena-ecs-%s-%s-%d", sid, taskID[:8], i)
		spec := dockerctl.ContainerSpec{
			Name:        name,
			Image:       cd.Image,
			Cmd:         cd.Command,
			Env:         env,
			CapDrop:     []string{"ALL"},
			CapAdd:      []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "SETGID", "SETUID", "NET_BIND_SERVICE"},
			SecurityOpt: []string{"no-new-privileges"},
			MemoryBytes: mem,
			PidsLimit:   256,
			Labels: map[string]string{
				"aws-arena.session":     sid,
				"aws-arena.role":        "ecs-task",
				"aws-arena.account":     acct,
				"aws-arena.ecs.cluster": cluster.ClusterName,
				"aws-arena.ecs.task":    taskID,
			},
		}
		if i == 0 {
			spec.Network = network
			spec.IP = ip
			spec.DNS = dns
		} else {
			spec.NetworkMode = "container:" + primaryCID
		}
		if s.isStopped(sid) {
			for _, old := range task.ContainerIDs {
				_ = s.docker.StopRemoveContainer(context.Background(), old)
			}
			s.dropCredToken(taskARN, credToken)
			return Task{}, fmt.Errorf("session %s stopped", sid)
		}
		cid, err := s.docker.RunContainer(ctx, spec)
		if err != nil {
			for _, old := range task.ContainerIDs {
				_ = s.docker.StopRemoveContainer(context.Background(), old)
			}
			s.dropCredToken(taskARN, credToken)
			return failTask("CannotStartContainerError: " + err.Error())
		}
		if i == 0 {
			primaryCID = cid
			if ip == "" {
				if cip, err := s.docker.ContainerIP(ctx, cid); err == nil && cip != "" {
					ip = cip
					task.PrivateIP = ip
				}
			}
			if vpcID != "" && s.rec != nil && len(sgIDs) > 0 {
				_ = s.rec.ApplyECSTaskSecurityGroups(ctx, sid, acct, cid, routerIP, sgIDs, allowRouterPorts)
			}
		}
		task.ContainerIDs = append(task.ContainerIDs, cid)
		var nis []NetworkInterface
		if ip != "" {
			nis = []NetworkInterface{{AttachmentId: "eni-" + taskID[:8], PrivateIpv4Address: ip}}
		}
		task.Containers = append(task.Containers, TaskContainer{
			ContainerArn:      fmt.Sprintf("arn:aws:ecs:%s:%s:container/%s/%s/%d", reg, acct, cluster.ClusterName, taskID, i),
			TaskArn:           taskARN,
			Name:              cd.Name,
			Image:             cd.Image,
			LastStatus:        "RUNNING",
			NetworkInterfaces: nis,
		})
	}

	if s.isStopped(sid) {
		for _, cid := range task.ContainerIDs {
			_ = s.docker.StopRemoveContainer(context.Background(), cid)
		}
		s.dropCredToken(taskARN, credToken)
		return Task{}, fmt.Errorf("session %s stopped", sid)
	}
	task.LastStatus = "RUNNING"
	task.StartedAt = float64(time.Now().UTC().Unix())
	if err := s.store.PutTask(ctx, sid, task); err != nil {
		for _, cid := range task.ContainerIDs {
			_ = s.docker.StopRemoveContainer(context.Background(), cid)
		}
		s.dropCredToken(taskARN, credToken)
		return Task{}, err
	}

	// Register IP target with ELBv2 Target Groups when launched for a service.
	if s.elbv2 != nil && task.PrivateIP != "" {
		for _, lb := range lbs {
			if lb.TargetGroupArn != "" {
				port := lb.ContainerPort
				if port <= 0 && len(td.ContainerDefinitions) > 0 && len(td.ContainerDefinitions[0].PortMappings) > 0 {
					port = td.ContainerDefinitions[0].PortMappings[0].ContainerPort
				}
				_ = s.elbv2.RegisterIPTarget(ctx, sid, acct, reg, lb.TargetGroupArn, task.PrivateIP, port)
			}
		}
	}

	// Start CloudWatch Logs shipping goroutine if configured.
	if logGroup != "" && len(task.ContainerIDs) > 0 && s.getLogSink() != nil {
		s.startLogShipper(sid, task)
	}
	return task, nil
}

func (s *Service) stopTaskInternal(ctx context.Context, sid string, task *Task, reason string) error {
	if task.LastStatus == "STOPPED" {
		return nil
	}
	s.stopLogShipper(task.TaskArn)
	s.dropCredToken(task.TaskArn, "")
	for _, cid := range task.ContainerIDs {
		_ = s.docker.StopRemoveContainer(ctx, cid)
	}
	if s.elbv2 != nil && task.ServiceName != "" && task.PrivateIP != "" {
		svcs, _ := ListTyped[ServiceDef](ctx, s.store, sid, task.AccountID, "service")
		for _, sv := range svcs {
			if sv.ClusterArn == task.ClusterArn && sv.ServiceName == task.ServiceName {
				for _, lb := range sv.LoadBalancers {
					if lb.TargetGroupArn != "" {
						_ = s.elbv2.DeregisterIPTarget(ctx, sid, task.AccountID, task.Region, lb.TargetGroupArn, task.PrivateIP)
					}
				}
			}
		}
	}
	task.LastStatus = "STOPPED"
	task.DesiredStatus = "STOPPED"
	task.StoppedReason = reason
	task.StoppedAt = float64(time.Now().UTC().Unix())
	for i := range task.Containers {
		task.Containers[i].LastStatus = "STOPPED"
	}
	return s.store.PutTask(ctx, sid, *task)
}

func containsStr(slice []string, target string) bool {
	for _, s := range slice {
		if s == target {
			return true
		}
	}
	return false
}
