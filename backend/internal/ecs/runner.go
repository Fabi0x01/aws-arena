package ecs

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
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

func validateSafeMountPath(p string) (string, error) {
	if p == "" || !strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("containerPath must be an absolute path")
	}
	if strings.ContainsAny(p, "\\:\x00") {
		return "", fmt.Errorf("containerPath contains invalid characters")
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return "", fmt.Errorf("containerPath must not contain '..'")
		}
	}
	cleaned := path.Clean(p)
	if !strings.HasPrefix(cleaned, "/") || strings.Contains(cleaned, "..") {
		return "", fmt.Errorf("containerPath is invalid")
	}
	return cleaned, nil
}

func validateRootDirectory(rootDir string) error {
	if rootDir == "" {
		return nil
	}
	if strings.ContainsAny(rootDir, "\\:\x00") {
		return fmt.Errorf("efsVolumeConfiguration.rootDirectory contains invalid characters")
	}
	for _, seg := range strings.Split(rootDir, "/") {
		if seg == ".." {
			return fmt.Errorf("efsVolumeConfiguration.rootDirectory must not contain '..'")
		}
	}
	return nil
}

func (s *Service) efsExistsInStore(ctx context.Context, sid, acct, reg, fsID string) bool {
	if s.ec2Store == nil || !strings.HasPrefix(fsID, "fs-") || ec2cp.ValidateSafeID(fsID) != nil {
		return false
	}
	type efsMT struct {
		FileSystemId string `json:"FileSystemId"`
		OwnerId      string `json:"OwnerId"`
		Region       string `json:"_region"`
	}
	mts, err := ec2cp.ListTypedByAccount[efsMT](ctx, s.ec2Store, sid, acct, "efs_mount_target")
	if err != nil {
		return false
	}
	for _, mt := range mts {
		if mt.FileSystemId == fsID && mt.OwnerId == acct && mt.Region == reg {
			return true
		}
	}
	return false
}

func allocateECSPublicIP(used map[string]bool) string {
	for i := 2; i < 255; i++ {
		cand := fmt.Sprintf("198.51.100.%d", i)
		if !used[cand] {
			return cand
		}
	}
	return ""
}

func (s *Service) allocateUniquePublicIPLocked(ctx context.Context, sid string, existingTasks []Task) string {
	usedPub := map[string]bool{}
	for _, t := range existingTasks {
		if t.LastStatus != "STOPPED" && t.PublicIP != "" {
			usedPub[t.PublicIP] = true
		}
	}
	if s.ec2Store != nil {
		eips, _ := ec2cp.ListTyped[ec2cp.ElasticIP](ctx, s.ec2Store, sid, "eip")
		for _, e := range eips {
			if e.PublicIP != "" {
				usedPub[e.PublicIP] = true
			}
		}
		insts, _ := ec2cp.ListTyped[ec2cp.Instance](ctx, s.ec2Store, sid, "instance")
		for _, inst := range insts {
			if inst.State != "terminated" && inst.PublicIP != "" {
				usedPub[inst.PublicIP] = true
			}
		}
	}
	return allocateECSPublicIP(usedPub)
}

func validateSecretEnvName(name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("secret entry missing name")
	}
	if strings.ContainsAny(name, "=\x00\r\n") {
		return fmt.Errorf("invalid secret env var name %q", name)
	}
	switch strings.ToUpper(strings.TrimSpace(name)) {
	case "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "ECS_CONTAINER_METADATA_URI_V4":
		return fmt.Errorf("secret cannot override protected env var %s", name)
	}
	return nil
}

func (s *Service) callGatewaySigned(ctx context.Context, gw *gateway.Gateway, creds *sts.CallerIdentity, reg, service, target string, body []byte) (int, []byte, error) {
	req, err := http.NewRequestWithContext(gateway.WithInternalCall(ctx), http.MethodPost, "/", bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/x-amz-json-1.1")
	req.Header.Set("X-Amz-Target", target)
	if creds.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", creds.SessionToken)
	}
	gateway.SignRequestV4(req, body, creds.AccessKeyID, creds.SecretAccessKey, reg, service, time.Now().UTC())
	rr := httptest.NewRecorder()
	gw.ServeHTTP(rr, req)
	return rr.Code, rr.Body.Bytes(), nil
}

func (s *Service) resolveContainerSecrets(ctx context.Context, sid, acct, reg, taskID string, td TaskDefinition, secrets []Secret) ([]string, error) {
	if len(secrets) == 0 {
		return nil, nil
	}
	if td.ExecutionRoleArn == "" {
		return nil, fmt.Errorf("executionRoleArn is required to resolve container secrets")
	}
	if !roleBelongsToAccount(td.ExecutionRoleArn, acct) {
		return nil, fmt.Errorf("executionRoleArn must belong to account %s", acct)
	}
	gw := s.getGateway()
	if gw == nil {
		return nil, fmt.Errorf("gateway unavailable to resolve secrets")
	}
	if s.stsSvc == nil {
		return nil, fmt.Errorf("STS unavailable to assume executionRoleArn")
	}
	svcCaller := &sts.CallerIdentity{
		SessionID:    sid,
		AccountID:    acct,
		PrincipalARN: "ecs-tasks.amazonaws.com",
	}
	execCreds, err := s.stsSvc.AssumeRoleInternal(ctx, svcCaller, td.ExecutionRoleArn, taskID+"-exec", "", "", 900)
	if err != nil || execCreds == nil {
		return nil, fmt.Errorf("unable to assume executionRoleArn for secrets")
	}

	out := make([]string, 0, len(secrets))
	for _, sec := range secrets {
		if err := validateSecretEnvName(sec.Name); err != nil {
			return nil, err
		}
		if strings.TrimSpace(sec.ValueFrom) == "" {
			return nil, fmt.Errorf("secret entry missing name or valueFrom")
		}
		vf := strings.TrimSpace(sec.ValueFrom)
		if strings.HasPrefix(vf, "arn:aws:secretsmanager:") || strings.HasPrefix(vf, "arn:aws-us-gov:secretsmanager:") {
			parts := strings.Split(vf, ":")
			if len(parts) < 7 || len(parts) > 10 || parts[5] != "secret" || strings.TrimSpace(parts[6]) == "" {
				return nil, fmt.Errorf("invalid Secrets Manager ARN for secret %s", sec.Name)
			}
			secReg := parts[3]
			secAcct := parts[4]
			if secAcct != acct {
				return nil, fmt.Errorf("cross-account secret denied for secret %s", sec.Name)
			}
			if secReg == "" {
				secReg = reg
			}
			secretARN := strings.Join(parts[:7], ":")
			var jsonKey, versionStage, versionID string
			if len(parts) >= 8 {
				jsonKey = parts[7]
			}
			if len(parts) >= 9 {
				versionStage = parts[8]
			}
			if len(parts) >= 10 {
				versionID = parts[9]
			}
			if err := s.evalActions(ctx, sid, acct, secAcct, secReg, td.ExecutionRoleArn, []string{"secretsmanager:GetSecretValue"}, secretARN); err != nil {
				return nil, fmt.Errorf("access denied resolving secret %s", sec.Name)
			}
			payload := map[string]any{"SecretId": secretARN}
			if versionStage != "" {
				payload["VersionStage"] = versionStage
			}
			if versionID != "" {
				payload["VersionId"] = versionID
			}
			rawReq, _ := json.Marshal(payload)
			code, rawResp, err := s.callGatewaySigned(ctx, gw, execCreds, secReg, "secretsmanager", "secretsmanager.GetSecretValue", rawReq)
			if err != nil || code < 200 || code >= 300 {
				return nil, fmt.Errorf("failed fetching secret %s (status %d)", sec.Name, code)
			}
			var smResp struct {
				SecretString string `json:"SecretString"`
				SecretBinary string `json:"SecretBinary"`
			}
			if err := json.Unmarshal(rawResp, &smResp); err != nil {
				return nil, fmt.Errorf("invalid Secrets Manager response for secret %s", sec.Name)
			}
			val := smResp.SecretString
			if val == "" && smResp.SecretBinary != "" {
				decoded, decErr := base64.StdEncoding.DecodeString(smResp.SecretBinary)
				if decErr != nil {
					return nil, fmt.Errorf("invalid SecretBinary for secret %s", sec.Name)
				}
				val = string(decoded)
			}
			if jsonKey != "" {
				var obj map[string]any
				if err := json.Unmarshal([]byte(val), &obj); err != nil {
					return nil, fmt.Errorf("secret %s is not valid JSON for key extraction", sec.Name)
				}
				rawField, exists := obj[jsonKey]
				if !exists {
					return nil, fmt.Errorf("json key missing for secret %s", sec.Name)
				}
				switch v := rawField.(type) {
				case string:
					val = v
				default:
					enc, _ := json.Marshal(v)
					val = string(enc)
				}
			}
			out = append(out, sec.Name+"="+val)
		} else {
			// SSM Parameter Store: full ARN or plain parameter name.
			secReg := reg
			secAcct := acct
			paramName := vf
			paramARN := fmt.Sprintf("arn:aws:ssm:%s:%s:parameter/%s", secReg, secAcct, strings.TrimPrefix(paramName, "/"))
			if strings.HasPrefix(vf, "arn:") {
				parts := strings.SplitN(vf, ":", 6)
				if len(parts) < 6 || parts[2] != "ssm" || !strings.HasPrefix(parts[5], "parameter/") {
					return nil, fmt.Errorf("invalid SSM parameter ARN for secret %s", sec.Name)
				}
				secReg = parts[3]
				secAcct = parts[4]
				if secAcct != acct {
					return nil, fmt.Errorf("cross-account SSM parameter denied for secret %s", sec.Name)
				}
				if secReg == "" {
					secReg = reg
					paramARN = fmt.Sprintf("%s:%s:%s:%s:%s:%s", parts[0], parts[1], parts[2], secReg, secAcct, parts[5])
				} else {
					paramARN = vf
				}
				paramName = strings.TrimPrefix(parts[5], "parameter/")
				if !strings.HasPrefix(paramName, "/") && strings.Contains(paramName, "/") {
					paramName = "/" + paramName
				}
			}
			if err := s.evalActions(ctx, sid, acct, secAcct, secReg, td.ExecutionRoleArn, []string{"ssm:GetParameter"}, paramARN); err != nil {
				return nil, fmt.Errorf("access denied resolving secret %s", sec.Name)
			}
			fetchSSM := func(name string) (int, []byte, error) {
				rawReq, _ := json.Marshal(map[string]any{"Name": name, "WithDecryption": true})
				return s.callGatewaySigned(ctx, gw, execCreds, secReg, "ssm", "AmazonSSM.GetParameter", rawReq)
			}
			code, rawResp, err := fetchSSM(paramName)
			if err == nil && code == http.StatusBadRequest && strings.HasPrefix(vf, "arn:") && !strings.HasPrefix(paramName, "/") && strings.Contains(string(rawResp), "ParameterNotFound") {
				code, rawResp, err = fetchSSM("/" + paramName)
			}
			if err != nil || code < 200 || code >= 300 {
				return nil, fmt.Errorf("failed fetching SSM parameter for secret %s (status %d)", sec.Name, code)
			}
			var ssmResp struct {
				Parameter struct {
					Value string `json:"Value"`
				} `json:"Parameter"`
			}
			if err := json.Unmarshal(rawResp, &ssmResp); err != nil {
				return nil, fmt.Errorf("invalid SSM response for secret %s", sec.Name)
			}
			out = append(out, sec.Name+"="+ssmResp.Parameter.Value)
		}
	}
	return out, nil
}

func (s *Service) launchTask(ctx context.Context, sid, acct, reg string, cluster Cluster, td TaskDefinition, netCfg NetworkConfiguration, svcName string, lbs []LoadBalancerConfig, group string, enableExec bool) (Task, error) {
	if s.isStopped(sid) {
		return Task{}, fmt.Errorf("session %s stopped", sid)
	}
	now := float64(time.Now().UTC().Unix())
	taskID := randHex(16)
	taskARN := fmt.Sprintf("arn:aws:ecs:%s:%s:task/%s/%s", reg, acct, cluster.ClusterName, taskID)
	task := Task{
		TaskArn:              taskARN,
		ClusterArn:           cluster.ClusterArn,
		TaskDefinitionArn:    td.TaskDefinitionArn,
		Group:                group,
		LaunchType:           "FARGATE",
		LastStatus:           "PROVISIONING",
		DesiredStatus:        "RUNNING",
		EnableExecuteCommand: enableExec,
		CreatedAt:            now,
		AccountID:            acct,
		Region:               reg,
		ServiceName:          svcName,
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

	// Resolve VPC subnet & allocate private IP (and optional public IP).
	network := "aws-arena-mgmt"
	var ip, pubIP, routerIP, vpcID, subID string
	var dns, sgIDs []string
	if netCfg.AwsvpcConfiguration != nil && len(netCfg.AwsvpcConfiguration.Subnets) > 0 && s.ec2Store != nil {
		subID = pickSubnetRoundRobin(netCfg.AwsvpcConfiguration.Subnets)
		sgIDs = append([]string(nil), netCfg.AwsvpcConfiguration.SecurityGroups...)
		var sub ec2cp.Subnet
		ok, err := s.ec2Store.Get(ctx, sid, "subnet", subID, &sub)
		if err != nil || !ok || (sub.AccountID != "" && sub.AccountID != acct) {
			return failTask("ResourceInitializationError: subnet not found or unauthorized: " + subID)
		}
		vpcID = sub.VpcID
		routerIP = sub.RouterIP
		task.AvailabilityZone = sub.AvailabilityZone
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
		if s.rec != nil && s.rec.RouterForVPCSession(sid, vpcID) == "" {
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
		if err == nil && strings.EqualFold(netCfg.AwsvpcConfiguration.AssignPublicIp, "ENABLED") {
			pubIP = s.allocateUniquePublicIPLocked(ctx, sid, existingTasks)
		}
		s.ipMu.Unlock()
		if err != nil {
			return failTask("ResourceInitializationError: " + err.Error())
		}
		ip = allocIP
		network = fmt.Sprintf("aws-arena-%s-%s", sid, subID)
		task.PrivateIP = ip
		task.PublicIP = pubIP
		task.SubnetID = subID
		task.VpcID = vpcID
		task.SecurityGroupIDs = sgIDs
		attDetails := []KeyValuePair{
			{Name: "subnetId", Value: subID},
			{Name: "networkInterfaceId", Value: "eni-" + taskID[:8]},
			{Name: "privateIPv4Address", Value: ip},
		}
		if pubIP != "" {
			attDetails = append(attDetails, KeyValuePair{Name: "publicIPv4Address", Value: pubIP})
		}
		task.Attachments = []TaskAttachment{{
			ID:      "att-" + taskID[:8],
			Type:    "ElasticNetworkInterface",
			Status:  "ATTACHED",
			Details: attDetails,
		}}
	} else if netCfg.AwsvpcConfiguration != nil && strings.EqualFold(netCfg.AwsvpcConfiguration.AssignPublicIp, "ENABLED") {
		s.ipMu.Lock()
		existingTasks, _ := s.store.ListTasks(ctx, sid, "")
		pubIP = s.allocateUniquePublicIPLocked(ctx, sid, existingTasks)
		s.ipMu.Unlock()
		task.PublicIP = pubIP
		if pubIP != "" {
			task.Attachments = []TaskAttachment{{
				ID:     "att-" + taskID[:8],
				Type:   "ElasticNetworkInterface",
				Status: "ATTACHED",
				Details: []KeyValuePair{
					{Name: "networkInterfaceId", Value: "eni-" + taskID[:8]},
					{Name: "publicIPv4Address", Value: pubIP},
				},
			}}
		}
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

	// Build volume lookup and validate EFS volumes & mount points before launching any container.
	volByName := make(map[string]Volume, len(td.Volumes))
	for _, v := range td.Volumes {
		if v.Name != "" {
			volByName[v.Name] = v
		}
	}
	containerBinds := make([][]string, len(td.ContainerDefinitions))
	ensuredVols := map[string]bool{}
	for i, cd := range td.ContainerDefinitions {
		for _, mp := range cd.MountPoints {
			vol, ok := volByName[mp.SourceVolume]
			if !ok {
				return failTask("ResourceInitializationError: mountPoint references unknown volume: " + mp.SourceVolume)
			}
			if vol.EFSVolumeConfiguration == nil {
				continue
			}
			cPath, err := validateSafeMountPath(mp.ContainerPath)
			if err != nil {
				return failTask("ResourceInitializationError: " + err.Error())
			}
			efsCfg := vol.EFSVolumeConfiguration
			if err := validateRootDirectory(efsCfg.RootDirectory); err != nil {
				return failTask("ResourceInitializationError: " + err.Error())
			}
			if !s.efsExistsInStore(ctx, sid, acct, reg, efsCfg.FileSystemId) {
				return failTask("ResourceInitializationError: EFS file system not found in account/region: " + efsCfg.FileSystemId)
			}
			volName := fmt.Sprintf("aws-arena-efs-%s-%s", sid, efsCfg.FileSystemId)
			if s.docker != nil && !ensuredVols[volName] {
				if err := s.docker.EnsureVolume(ctx, volName, map[string]string{
					"aws-arena.session": sid,
					"aws-arena.role":    "efs",
					"aws-arena.efs":     efsCfg.FileSystemId,
				}); err != nil {
					return failTask("ResourceInitializationError: failed to prepare EFS volume " + efsCfg.FileSystemId)
				}
				ensuredVols[volName] = true
			}
			bind := volName + ":" + cPath
			if mp.ReadOnly {
				bind += ":ro"
			}
			containerBinds[i] = append(containerBinds[i], bind)
		}
	}

	// Resolve ContainerDefinition.Secrets via ExecutionRoleArn before launching containers.
	// Resolved secret values are NEVER logged or persisted in task state.
	resolvedSecrets := make([][]string, len(td.ContainerDefinitions))
	for i, cd := range td.ContainerDefinitions {
		if len(cd.Secrets) == 0 {
			continue
		}
		secEnv, err := s.resolveContainerSecrets(ctx, sid, acct, reg, taskID, td, cd.Secrets)
		if err != nil {
			return failTask("ResourceInitializationError: " + err.Error())
		}
		resolvedSecrets[i] = secEnv
	}

	// Build shared environment, metadata v4 token, & taskRoleArn temporary ASIA credentials.
	metaToken := randHex(16)
	baseEnv := []string{
		"AWS_REGION=" + reg,
		"AWS_DEFAULT_REGION=" + reg,
		"ECS_CONTAINER_METADATA_URI_V4=http://169.254.170.2/v4/" + metaToken,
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
		exp := time.Now().UTC().Add(time.Hour)
		s.credsMu.Lock()
		s.taskCreds[credToken] = taskCredEntry{
			SessionID:  sid,
			TaskARN:    taskARN,
			TaskIP:     ip,
			RoleARN:    td.TaskRoleArn,
			Creds:      creds,
			Expiration: exp.Format(time.RFC3339),
			ExpiresAt:  exp,
		}
		s.taskCredToken[taskARN] = credToken
		s.credsMu.Unlock()
		// Omit static AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY / AWS_SESSION_TOKEN so SDKs use 169.254.170.2.
		baseEnv = append(baseEnv, "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI=/v2/credentials/"+credToken)
	}
	s.credsMu.Lock()
	s.taskMeta[metaToken] = taskMetaEntry{
		SessionID:        sid,
		TaskARN:          taskARN,
		TaskIP:           ip,
		Cluster:          cluster.ClusterArn,
		Family:           td.Family,
		Revision:         td.Revision,
		AvailabilityZone: task.AvailabilityZone,
		LaunchType:       task.LaunchType,
	}
	s.taskMetaToken[taskARN] = metaToken
	s.credsMu.Unlock()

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
	task.MetaToken = metaToken
	task.CredToken = credToken
	task.TaskRoleArn = td.TaskRoleArn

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

	orderedDefs, depErr := sortContainersByDependsOn(td.ContainerDefinitions)
	if depErr != nil {
		s.dropCredToken(taskARN, credToken)
		return failTask("ResourceInitializationError: " + depErr.Error())
	}
	origIdxByName := make(map[string]int, len(td.ContainerDefinitions))
	for idx, d := range td.ContainerDefinitions {
		origIdxByName[d.Name] = idx
	}
	for i, cd := range orderedDefs {
		origIdx := origIdxByName[cd.Name]
		env := append([]string(nil), baseEnv...)
		for _, kv := range cd.Environment {
			env = append(env, kv.Name+"="+kv.Value)
		}
		if len(resolvedSecrets[origIdx]) > 0 {
			env = append(env, resolvedSecrets[origIdx]...)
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
			Entrypoint:  cd.EntryPoint,
			Cmd:         cd.Command,
			Env:         env,
			Binds:       containerBinds[origIdx],
			CapDrop:     []string{"ALL"},
			CapAdd:      []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "SETGID", "SETUID", "NET_BIND_SERVICE"},
			SecurityOpt: []string{"no-new-privileges"},
			CPUs:        ecsCPUToDocker(cd.Cpu, td.Cpu),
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
		// Wait for declared dependsOn containers (COMPLETE/SUCCESS/HEALTHY/START) before launching.
		if len(cd.DependsOn) > 0 {
			cidByName := make(map[string]string, len(task.Containers))
			for idx, tc := range task.Containers {
				if idx < len(task.ContainerIDs) {
					cidByName[tc.Name] = task.ContainerIDs[idx]
				}
			}
			for _, dep := range cd.DependsOn {
				depCID := cidByName[dep.ContainerName]
				if depCID == "" {
					continue
				}
				cond := strings.ToUpper(strings.TrimSpace(dep.Condition))
				if cond == "COMPLETE" || cond == "SUCCESS" {
					waitCtx, waitCancel := context.WithTimeout(ctx, 60*time.Second)
					code, wErr := s.docker.WaitContainer(waitCtx, depCID)
					waitCancel()
					if wErr != nil || (cond == "SUCCESS" && code != 0) {
						for _, old := range task.ContainerIDs {
							_ = s.docker.StopRemoveContainer(context.Background(), old)
						}
						s.dropCredToken(taskARN, credToken)
						return failTask(fmt.Sprintf("Dependency %s failed condition %s (exit=%d err=%v)", dep.ContainerName, cond, code, wErr))
					}
				}
			}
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
				if err := s.rec.ApplyECSTaskSecurityGroups(ctx, sid, acct, cid, routerIP, sgIDs, allowRouterPorts); err != nil {
					log.Printf("ecs: failed applying security groups for task %s: %v", taskID, err)
					for _, old := range task.ContainerIDs {
						_ = s.docker.StopRemoveContainer(context.Background(), old)
					}
					_ = s.docker.StopRemoveContainer(context.Background(), cid)
					s.dropCredToken(taskARN, credToken)
					return failTask("CannotStartContainerError: failed applying security groups: " + err.Error())
				}
			}
		}
		task.ContainerIDs = append(task.ContainerIDs, cid)
		var nis []NetworkInterface
		if ip != "" || pubIP != "" {
			nis = []NetworkInterface{{AttachmentId: "eni-" + taskID[:8], PrivateIpv4Address: ip, PublicIpv4Address: pubIP}}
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

	s.credsMu.Lock()
	if ce, ok := s.taskCreds[credToken]; ok {
		ce.TaskIP = ip
		s.taskCreds[credToken] = ce
	}
	if me, ok := s.taskMeta[metaToken]; ok {
		me.TaskIP = ip
		me.DockerID = primaryCID
		if len(td.ContainerDefinitions) > 0 {
			me.ContainerName = td.ContainerDefinitions[0].Name
			me.Image = td.ContainerDefinitions[0].Image
		}
		me.Labels = map[string]string{
			"com.amazonaws.ecs.cluster":                 cluster.ClusterArn,
			"com.amazonaws.ecs.task-arn":                taskARN,
			"com.amazonaws.ecs.task-definition-family":  td.Family,
			"com.amazonaws.ecs.task-definition-version": fmt.Sprintf("%d", td.Revision),
		}
		me.Containers = append([]TaskContainer(nil), task.Containers...)
		s.taskMeta[metaToken] = me
	}
	s.credsMu.Unlock()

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
	s.notifyStateChange(sid, task.AccountID, task.Region, "RunTask")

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
	// Register instance in Cloud Map when serviceRegistries are configured.
	s.mu.RLock()
	cm := s.cloudMap
	s.mu.RUnlock()
	if cm != nil && task.ServiceName != "" && task.PrivateIP != "" {
		svARN := fmt.Sprintf("arn:aws:ecs:%s:%s:service/%s/%s", reg, acct, cluster.ClusterName, task.ServiceName)
		var sv ServiceDef
		if ok, _ := s.store.Get(ctx, sid, "service", svARN, &sv); ok {
			for _, sr := range sv.ServiceRegistries {
				if sr.RegistryArn == "" {
					continue
				}
				port := sr.Port
				if port <= 0 {
					port = sr.ContainerPort
				}
				if port <= 0 && len(td.ContainerDefinitions) > 0 && len(td.ContainerDefinitions[0].PortMappings) > 0 {
					port = td.ContainerDefinitions[0].PortMappings[0].ContainerPort
				}
				attrs := map[string]string{"AWS_INSTANCE_IPV4": task.PrivateIP}
				if port > 0 {
					attrs["AWS_INSTANCE_PORT"] = fmt.Sprintf("%d", port)
				}
				_ = cm.RegisterInstanceInternal(ctx, sid, acct, reg, sr.RegistryArn, taskID, attrs)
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
	var lbs []LoadBalancerConfig
	if s.elbv2 != nil && task.ServiceName != "" && task.PrivateIP != "" {
		svcs, _ := ListTyped[ServiceDef](ctx, s.store, sid, task.AccountID, "service")
		for _, sv := range svcs {
			if sv.ClusterArn == task.ClusterArn && sv.ServiceName == task.ServiceName {
				lbs = append(lbs, sv.LoadBalancers...)
			}
		}
	}
	return s.stopTaskInternalWithLBs(ctx, sid, task, reason, lbs)
}

func (s *Service) stopTaskInternalWithLBs(ctx context.Context, sid string, task *Task, reason string, lbs []LoadBalancerConfig) error {
	if task.LastStatus == "STOPPED" {
		return nil
	}
	s.stopLogShipper(task.TaskArn)
	s.dropCredToken(task.TaskArn, "")
	for _, cid := range task.ContainerIDs {
		_ = s.docker.StopRemoveContainer(ctx, cid)
	}
	if s.elbv2 != nil && task.ServiceName != "" && task.PrivateIP != "" {
		for _, lb := range lbs {
			if lb.TargetGroupArn != "" {
				_ = s.elbv2.DeregisterIPTarget(ctx, sid, task.AccountID, task.Region, lb.TargetGroupArn, task.PrivateIP)
			}
		}
	}
	s.mu.RLock()
	cm := s.cloudMap
	s.mu.RUnlock()
	if cm != nil && task.ServiceName != "" {
		svcs, _ := ListTyped[ServiceDef](ctx, s.store, sid, task.AccountID, "service")
		instID := task.TaskArn
		if idx := strings.LastIndex(instID, "/"); idx >= 0 {
			instID = instID[idx+1:]
		}
		for _, sv := range svcs {
			if sv.ClusterArn == task.ClusterArn && sv.ServiceName == task.ServiceName {
				for _, sr := range sv.ServiceRegistries {
					if sr.RegistryArn != "" {
						_ = cm.DeregisterInstanceInternal(ctx, sid, task.AccountID, task.Region, sr.RegistryArn, instID)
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
	err := s.store.PutTask(ctx, sid, *task)
	if err == nil {
		s.notifyStateChange(sid, task.AccountID, task.Region, "StopTask")
	}
	return err
}

func containsStr(slice []string, target string) bool {
	for _, s := range slice {
		if s == target {
			return true
		}
	}
	return false
}
