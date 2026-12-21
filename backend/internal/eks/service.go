package eks

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

var (
	clusterNameRe = regexp.MustCompile(`^[0-9A-Za-z][A-Za-z0-9-_]{0,99}$`)
	k8sNSRe       = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
)

type SCPLookupFunc func(ctx context.Context, sessionID, accountID string) (mgmtAcct string, levels [][]iam.PolicyDoc, err error)

type Service struct {
	store         *Store
	driver        ClusterDriver
	docker        dockerctl.Client
	ec2Store      *ec2cp.Store
	stsSvc        *sts.Service
	eval          *iam.Evaluator
	scpLookup     SCPLookupFunc
	activeSession func() string
	onStateChange func(sessionID, accountID, region, op string)
	mu            sync.RWMutex
	stopped       map[string]bool
}

func (s *Service) SetActiveSessionFunc(fn func() string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.activeSession = fn
}

func (s *Service) SetIAM(eval *iam.Evaluator) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.eval = eval
}

func (s *Service) SetSCPLookup(fn SCPLookupFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scpLookup = fn
}

// SetOnStateChange registers an optional callback invoked outside locks when EKS cluster/nodegroup/addon status transitions.
func (s *Service) SetOnStateChange(fn func(sessionID, accountID, region, op string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onStateChange = fn
}

func (s *Service) notifyStateChange(sid, acct, reg, op string) {
	s.mu.RLock()
	fn := s.onStateChange
	s.mu.RUnlock()
	if fn != nil {
		fn(sid, acct, reg, op)
	}
}

func (s *Service) checkPassRole(ctx context.Context, sid, acct, reg string, caller *sts.CallerIdentity, roleARN string) (int, string, string) {
	if !roleBelongsToAccount(roleARN, acct) {
		return http.StatusBadRequest, "InvalidParameterException", "serviceAccountRoleArn must belong to account " + acct
	}
	s.mu.RLock()
	eval := s.eval
	scpFn := s.scpLookup
	s.mu.RUnlock()
	if eval == nil {
		return 0, "", ""
	}
	if caller == nil {
		return http.StatusForbidden, "AccessDeniedException", "iam:PassRole denied: missing caller identity"
	}
	var mgmt string
	var levels [][]iam.PolicyDoc
	if scpFn != nil {
		var err error
		mgmt, levels, err = scpFn(ctx, sid, acct)
		if err != nil {
			return http.StatusInternalServerError, "ServerException", "failed resolving SCP chain"
		}
	}
	dec := eval.Evaluate(ctx, sid, iam.EvalRequest{
		AccountID:           acct,
		ManagementAccountID: mgmt,
		PrincipalARN:        caller.PrincipalARN,
		ParentPrincipalARN:  caller.ParentPrincipalARN,
		SessionPolicy:       caller.SessionPolicy,
		Action:              "iam:PassRole",
		Resource:            roleARN,
		Context: map[string]string{
			"aws:RequestedRegion": reg,
			"iam:PassedToService": "eks.amazonaws.com",
		},
		SCPLevels: levels,
	})
	if !dec.Allowed {
		return http.StatusForbidden, "AccessDeniedException", "iam:PassRole denied: " + dec.Reason
	}
	return 0, "", ""
}

func validAddonName(name string) bool {
	if name == "" || len(name) > 100 || strings.Contains(name, "/") {
		return false
	}
	for _, r := range name {
		if r <= 32 || r == 127 {
			return false
		}
	}
	return true
}

func (s *Service) isStopped(sid string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.stopped[sid]
}

func NewService(store *Store, driver ClusterDriver, docker dockerctl.Client, ec2Store *ec2cp.Store, stsSvc *sts.Service) *Service {
	return &Service{
		store:    store,
		driver:   driver,
		docker:   docker,
		ec2Store: ec2Store,
		stsSvc:   stsSvc,
		stopped:  make(map[string]bool),
	}
}

func (s *Service) Store() *Store { return s.store }

func accessEntryID(clusterName, principalARN string) string {
	return clusterName + "|" + principalARN
}

func accessPolicyID(clusterName, principalARN, policyARN string) string {
	return clusterName + "|" + principalARN + "|" + policyARN
}

func nodegroupID(clusterName, ngName string) string {
	return clusterName + "|" + ngName
}

func roleBelongsToAccount(roleARN, accountID string) bool {
	if roleARN == "" {
		return false
	}
	parts := strings.Split(roleARN, ":")
	return len(parts) >= 6 && parts[0] == "arn" && parts[2] == "iam" && parts[4] == accountID
}

func splitEscapedSegments(r *http.Request) []string {
	escaped := strings.Trim(r.URL.EscapedPath(), "/")
	if escaped == "" {
		return nil
	}
	raw := strings.Split(escaped, "/")
	out := make([]string, len(raw))
	for i, seg := range raw {
		if unesc, err := url.PathUnescape(seg); err == nil {
			out[i] = unesc
		} else {
			out[i] = seg
		}
	}
	return out
}

func (s *Service) syncClusterRBAC(ctx context.Context, sid, acct, reg, clusterName, internalKC string) {
	if s.driver == nil || strings.TrimSpace(internalKC) == "" {
		return
	}
	entries, _ := ListTyped[AccessEntry](ctx, s.store, sid, acct, "access_entry")
	policies, _ := ListTyped[AssociatedAccessPolicy](ctx, s.store, sid, acct, "access_policy")
	var combined []AccessEntryWithPolicies
	for _, e := range entries {
		if e.ClusterName != clusterName || (reg != "" && e.Region != "" && e.Region != reg) {
			continue
		}
		var matched []AssociatedAccessPolicy
		for _, p := range policies {
			if p.ClusterName == clusterName && (reg == "" || p.Region == "" || p.Region == reg) && canonicalIAMPrincipal(p.PrincipalArn) == canonicalIAMPrincipal(e.PrincipalArn) {
				matched = append(matched, p)
			}
		}
		combined = append(combined, AccessEntryWithPolicies{Entry: e, Policies: matched})
	}
	_ = s.driver.ApplyRBAC(ctx, internalKC, combined)
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	reg := p.Region
	segs := splitEscapedSegments(r)

	switch p.Operation {
	case "CreateCluster":
		var req struct {
			Name               string             `json:"name"`
			Version            string             `json:"version"`
			RoleArn            string             `json:"roleArn"`
			ResourcesVpcConfig ResourcesVpcConfig `json:"resourcesVpcConfig"`
			AccessConfig       *AccessConfig      `json:"accessConfig"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
			return true
		}
		if !clusterNameRe.MatchString(req.Name) {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "invalid cluster name: "+req.Name)
			return true
		}
		if !roleBelongsToAccount(req.RoleArn, acct) {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "roleArn must be a valid IAM role in account "+acct)
			return true
		}
		if _, exists, _ := s.store.GetCluster(ctx, sid, acct, reg, req.Name); exists {
			writeEKSError(w, http.StatusConflict, "ResourceInUseException", "Cluster already exists with name: "+req.Name)
			return true
		}
		vpcID := ""
		if s.ec2Store != nil {
			for _, subID := range req.ResourcesVpcConfig.SubnetIds {
				var sub ec2cp.Subnet
				ok, _ := s.ec2Store.Get(ctx, sid, "subnet", subID, &sub)
				if !ok || (sub.AccountID != "" && sub.AccountID != acct) || (reg != "" && sub.Region != "" && sub.Region != reg) {
					writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "subnet not found or unauthorized: "+subID)
					return true
				}
				if vpcID == "" {
					vpcID = sub.VpcID
				}
			}
			for _, sgID := range req.ResourcesVpcConfig.SecurityGroupIds {
				var sg ec2cp.SecurityGroup
				ok, _ := s.ec2Store.Get(ctx, sid, "sg", sgID, &sg)
				if !ok || (sg.AccountID != "" && sg.AccountID != acct) || (reg != "" && sg.Region != "" && sg.Region != reg) {
					writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "security group not found or unauthorized: "+sgID)
					return true
				}
			}
		}
		ver := req.Version
		if ver == "" {
			ver = DefaultEKSVersion
		}
		if s.isStopped(sid) {
			writeEKSError(w, http.StatusServiceUnavailable, "ServerException", "session stopped")
			return true
		}
		sb := make([]byte, 16)
		_, _ = rand.Read(sb)
		webhookSecret := hex.EncodeToString(sb)
		kindName := makeKindClusterName(sid, req.Name)
		created, err := s.driver.CreateCluster(ctx, CreateKindClusterReq{
			SessionID:     sid,
			AccountID:     acct,
			ClusterName:   req.Name,
			KindName:      kindName,
			WebhookSecret: webhookSecret,
			NodeImage:     NodeImageForVersion(ver),
			SubnetIDs:     req.ResourcesVpcConfig.SubnetIds,
			SGIDs:         req.ResourcesVpcConfig.SecurityGroupIds,
		})
		if err != nil {
			writeEKSError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		if s.isStopped(sid) {
			_ = s.driver.DeleteCluster(context.Background(), created.KindName)
			writeEKSError(w, http.StatusServiceUnavailable, "ServerException", "session stopped during cluster creation")
			return true
		}
		bootstrap := true
		authMode := "API_AND_CONFIG_MAP"
		if req.AccessConfig != nil {
			if req.AccessConfig.AuthenticationMode != "" {
				authMode = req.AccessConfig.AuthenticationMode
			}
			if req.AccessConfig.BootstrapClusterCreatorAdminPermissions != nil {
				bootstrap = *req.AccessConfig.BootstrapClusterCreatorAdminPermissions
			}
		}
		vpcCfg := req.ResourcesVpcConfig
		vpcCfg.VpcId = vpcID
		vpcCfg.EndpointPublicAccess = true
		if len(vpcCfg.SecurityGroupIds) > 0 {
			vpcCfg.ClusterSecurityGroupId = vpcCfg.SecurityGroupIds[0]
		}
		now := float64(time.Now().UTC().Unix())
		oidcID := strings.ToUpper(randHex(16))
		cl := Cluster{
			Name:                 req.Name,
			Arn:                  fmt.Sprintf("arn:aws:eks:%s:%s:cluster/%s", reg, acct, req.Name),
			CreatedAt:            now,
			Version:              ver,
			Endpoint:             created.Endpoint,
			RoleArn:              req.RoleArn,
			ResourcesVpcConfig:   vpcCfg,
			Status:               "ACTIVE",
			CertificateAuthority: CertificateAuthority{Data: created.CAData},
			Identity:             ClusterIdentity{OIDC: OIDCIdentity{Issuer: fmt.Sprintf("https://oidc.eks.%s.amazonaws.com/id/%s", reg, oidcID)}},
			AccessConfig:         AccessConfig{AuthenticationMode: authMode, BootstrapClusterCreatorAdminPermissions: &bootstrap},
			AccountID:            acct,
			Region:               reg,
			KindClusterName:      created.KindName,
			WebhookSecret:        webhookSecret,
			InternalKubeconfig:   created.InternalKubeconfig,
			HostKubeconfig:       created.HostKubeconfig,
			NodeContainerIDs:     created.NodeContainerIDs,
			NodeVPCIPs:           created.NodeVPCIPs,
		}
		if err := s.store.PutCluster(ctx, sid, cl); err != nil {
			_ = s.driver.DeleteCluster(context.Background(), created.KindName)
			writeEKSError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		s.notifyStateChange(sid, acct, reg, "CreateCluster")

		// Bootstrap cluster creator as cluster-admin unless explicitly disabled.
		if bootstrap {
			creatorARN := canonicalIAMPrincipal(caller.PrincipalARN)
			entry := AccessEntry{
				ClusterName:    req.Name,
				PrincipalArn:   creatorARN,
				AccessEntryArn: fmt.Sprintf("arn:aws:eks:%s:%s:access-entry/%s/%s", reg, acct, req.Name, creatorARN),
				Username:       creatorARN,
				Type:           "STANDARD",
				CreatedAt:      now,
				ModifiedAt:     now,
				AccountID:      acct,
				Region:         reg,
			}
			_ = s.store.Put(ctx, sid, acct, reg, "access_entry", accessEntryID(req.Name, creatorARN), entry)
			pol := AssociatedAccessPolicy{
				PolicyArn:    "arn:aws:eks::aws:cluster-access-policy/AmazonEKSClusterAdminPolicy",
				AccessScope:  AccessScope{Type: "cluster"},
				AssociatedAt: now,
				ModifiedAt:   now,
				ClusterName:  req.Name,
				PrincipalArn: creatorARN,
				AccountID:    acct,
				Region:       reg,
			}
			_ = s.store.Put(ctx, sid, acct, reg, "access_policy", accessPolicyID(req.Name, creatorARN, pol.PolicyArn), pol)
			s.syncClusterRBAC(ctx, sid, acct, reg, req.Name, cl.InternalKubeconfig)
		}

		writeEKSJSON(w, http.StatusOK, map[string]any{"cluster": cl})
		return true

	case "DescribeCluster":
		if len(segs) < 2 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster name required")
			return true
		}
		cl, ok, _ := s.store.GetCluster(ctx, sid, acct, reg, segs[1])
		if !ok {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "No cluster found for name: "+segs[1])
			return true
		}
		writeEKSJSON(w, http.StatusOK, map[string]any{"cluster": cl})
		return true

	case "ListClusters":
		all, _ := s.store.ListClusters(ctx, sid, acct)
		names := make([]string, 0, len(all))
		for _, c := range all {
			if reg != "" && c.Region != "" && c.Region != reg {
				continue
			}
			names = append(names, c.Name)
		}
		writeEKSJSON(w, http.StatusOK, map[string]any{"clusters": names})
		return true

	case "DeleteCluster":
		if len(segs) < 2 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster name required")
			return true
		}
		cl, ok, _ := s.store.GetCluster(ctx, sid, acct, reg, segs[1])
		if !ok {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "No cluster found for name: "+segs[1])
			return true
		}
		if cl.KindClusterName != "" && s.driver != nil {
			_ = s.driver.DeleteCluster(ctx, cl.KindClusterName)
		}
		ngs, _ := ListTyped[Nodegroup](ctx, s.store, sid, acct, "nodegroup")
		for _, ng := range ngs {
			if ng.ClusterName == cl.Name && ng.Region == cl.Region {
				_ = s.store.Delete(ctx, sid, acct, cl.Region, "nodegroup", nodegroupID(cl.Name, ng.NodegroupName))
			}
		}
		aes, _ := ListTyped[AccessEntry](ctx, s.store, sid, acct, "access_entry")
		for _, ae := range aes {
			if ae.ClusterName == cl.Name && ae.Region == cl.Region {
				_ = s.store.Delete(ctx, sid, acct, cl.Region, "access_entry", accessEntryID(cl.Name, ae.PrincipalArn))
			}
		}
		aps, _ := ListTyped[AssociatedAccessPolicy](ctx, s.store, sid, acct, "access_policy")
		for _, ap := range aps {
			if ap.ClusterName == cl.Name && ap.Region == cl.Region {
				_ = s.store.Delete(ctx, sid, acct, cl.Region, "access_policy", accessPolicyID(cl.Name, ap.PrincipalArn, ap.PolicyArn))
			}
		}
		addons, _ := ListTyped[Addon](ctx, s.store, sid, acct, "addon")
		for _, ad := range addons {
			if ad.ClusterName == cl.Name && ad.Region == cl.Region {
				_ = s.store.Delete(ctx, sid, acct, cl.Region, "addon", cl.Name+"/"+ad.AddonName)
			}
		}
		_ = s.store.Delete(ctx, sid, acct, cl.Region, "cluster", cl.Name)
		cl.Status = "DELETING"
		s.notifyStateChange(sid, acct, cl.Region, "DeleteCluster")
		writeEKSJSON(w, http.StatusOK, map[string]any{"cluster": cl})
		return true

	case "CreateNodegroup":
		if len(segs) < 2 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster name required")
			return true
		}
		cl, ok, _ := s.store.GetCluster(ctx, sid, acct, reg, segs[1])
		if !ok {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "No cluster found for name: "+segs[1])
			return true
		}
		var req struct {
			NodegroupName string        `json:"nodegroupName"`
			NodeRole      string        `json:"nodeRole"`
			Subnets       []string      `json:"subnets"`
			InstanceTypes []string      `json:"instanceTypes"`
			ScalingConfig ScalingConfig `json:"scalingConfig"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
			return true
		}
		if req.NodegroupName == "" || !roleBelongsToAccount(req.NodeRole, acct) {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "nodegroupName and valid same-account nodeRole are required")
			return true
		}
		if req.ScalingConfig.DesiredSize <= 0 {
			req.ScalingConfig = ScalingConfig{MinSize: 1, MaxSize: 2, DesiredSize: 1}
		}
		if len(req.InstanceTypes) == 0 {
			req.InstanceTypes = []string{"t3.medium"}
		}
		ng := Nodegroup{
			NodegroupName: req.NodegroupName,
			NodegroupArn:  fmt.Sprintf("arn:aws:eks:%s:%s:nodegroup/%s/%s/arena", reg, acct, cl.Name, req.NodegroupName),
			ClusterName:   cl.Name,
			Version:       cl.Version,
			Status:        "ACTIVE",
			ScalingConfig: req.ScalingConfig,
			InstanceTypes: req.InstanceTypes,
			Subnets:       req.Subnets,
			NodeRole:      req.NodeRole,
			CreatedAt:     float64(time.Now().UTC().Unix()),
			AccountID:     acct,
			Region:        reg,
		}
		_ = s.store.Put(ctx, sid, acct, reg, "nodegroup", nodegroupID(cl.Name, ng.NodegroupName), ng)
		if s.driver != nil {
			_ = s.driver.LabelNodegroup(ctx, cl.InternalKubeconfig, ng.NodegroupName)
		}
		s.notifyStateChange(sid, acct, reg, "CreateNodegroup")
		writeEKSJSON(w, http.StatusOK, map[string]any{"nodegroup": ng})
		return true

	case "ListNodegroups":
		if len(segs) < 2 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster name required")
			return true
		}
		all, _ := ListTyped[Nodegroup](ctx, s.store, sid, acct, "nodegroup")
		names := make([]string, 0)
		for _, ng := range all {
			if ng.ClusterName == segs[1] && (reg == "" || ng.Region == "" || ng.Region == reg) {
				names = append(names, ng.NodegroupName)
			}
		}
		writeEKSJSON(w, http.StatusOK, map[string]any{"nodegroups": names})
		return true

	case "DescribeNodegroup":
		if len(segs) < 4 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster and nodegroup required")
			return true
		}
		var ng Nodegroup
		_, _, ok, _ := s.store.GetJSON(ctx, sid, acct, reg, "nodegroup", nodegroupID(segs[1], segs[3]), &ng)
		if !ok {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "nodegroup not found")
			return true
		}
		writeEKSJSON(w, http.StatusOK, map[string]any{"nodegroup": ng})
		return true

	case "DeleteNodegroup":
		if len(segs) < 4 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster and nodegroup required")
			return true
		}
		var ng Nodegroup
		_, _, ok, _ := s.store.GetJSON(ctx, sid, acct, reg, "nodegroup", nodegroupID(segs[1], segs[3]), &ng)
		if !ok {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "nodegroup not found")
			return true
		}
		_ = s.store.Delete(ctx, sid, acct, reg, "nodegroup", nodegroupID(segs[1], segs[3]))
		ng.Status = "DELETING"
		s.notifyStateChange(sid, acct, reg, "DeleteNodegroup")
		writeEKSJSON(w, http.StatusOK, map[string]any{"nodegroup": ng})
		return true

	case "CreateAccessEntry":
		if len(segs) < 2 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster name required")
			return true
		}
		cl, ok, _ := s.store.GetCluster(ctx, sid, acct, reg, segs[1])
		if !ok {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "cluster not found")
			return true
		}
		var req struct {
			PrincipalArn     string   `json:"principalArn"`
			KubernetesGroups []string `json:"kubernetesGroups"`
			Username         string   `json:"username"`
			Type             string   `json:"type"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil || req.PrincipalArn == "" {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "principalArn is required")
			return true
		}
		if strings.ContainsAny(req.PrincipalArn, "\r\n\t ") || !strings.HasPrefix(req.PrincipalArn, "arn:aws:") {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "invalid principalArn format")
			return true
		}
		for _, g := range req.KubernetesGroups {
			if strings.HasPrefix(g, "system:") || strings.HasPrefix(g, "aws:") || strings.HasPrefix(g, "eks:") || strings.ContainsAny(g, "\r\n") {
				writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "forbidden kubernetesGroups entry: "+g)
				return true
			}
		}
		if strings.ContainsAny(req.Username, "\r\n") {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "username cannot contain newlines")
			return true
		}
		now := float64(time.Now().UTC().Unix())
		typ := req.Type
		if typ == "" {
			typ = "STANDARD"
		}
		username := req.Username
		if username == "" {
			username = req.PrincipalArn
		}
		ae := AccessEntry{
			ClusterName:      cl.Name,
			PrincipalArn:     req.PrincipalArn,
			KubernetesGroups: req.KubernetesGroups,
			AccessEntryArn:   fmt.Sprintf("arn:aws:eks:%s:%s:access-entry/%s/%s", reg, acct, cl.Name, req.PrincipalArn),
			Username:         username,
			Type:             typ,
			CreatedAt:        now,
			ModifiedAt:       now,
			AccountID:        acct,
			Region:           reg,
		}
		_ = s.store.Put(ctx, sid, acct, reg, "access_entry", accessEntryID(cl.Name, ae.PrincipalArn), ae)
		s.syncClusterRBAC(ctx, sid, acct, reg, cl.Name, cl.InternalKubeconfig)
		writeEKSJSON(w, http.StatusOK, map[string]any{"accessEntry": ae})
		return true

	case "ListAccessEntries":
		if len(segs) < 2 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster name required")
			return true
		}
		all, _ := ListTyped[AccessEntry](ctx, s.store, sid, acct, "access_entry")
		arns := make([]string, 0)
		for _, ae := range all {
			if ae.ClusterName == segs[1] && (reg == "" || ae.Region == "" || ae.Region == reg) {
				arns = append(arns, ae.PrincipalArn)
			}
		}
		writeEKSJSON(w, http.StatusOK, map[string]any{"accessEntries": arns})
		return true

	case "DescribeAccessEntry":
		if len(segs) < 4 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster and principalArn required")
			return true
		}
		var ae AccessEntry
		_, _, ok, _ := s.store.GetJSON(ctx, sid, acct, reg, "access_entry", accessEntryID(segs[1], segs[3]), &ae)
		if !ok {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "access entry not found")
			return true
		}
		writeEKSJSON(w, http.StatusOK, map[string]any{"accessEntry": ae})
		return true

	case "DeleteAccessEntry":
		if len(segs) < 4 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster and principalArn required")
			return true
		}
		cl, ok, _ := s.store.GetCluster(ctx, sid, acct, reg, segs[1])
		if !ok {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "cluster not found")
			return true
		}
		_ = s.store.Delete(ctx, sid, acct, reg, "access_entry", accessEntryID(segs[1], segs[3]))
		aps, _ := ListTyped[AssociatedAccessPolicy](ctx, s.store, sid, acct, "access_policy")
		for _, ap := range aps {
			if ap.ClusterName == segs[1] && ap.PrincipalArn == segs[3] && (reg == "" || ap.Region == "" || ap.Region == reg) {
				_ = s.store.Delete(ctx, sid, acct, ap.Region, "access_policy", accessPolicyID(ap.ClusterName, ap.PrincipalArn, ap.PolicyArn))
			}
		}
		s.syncClusterRBAC(ctx, sid, acct, reg, cl.Name, cl.InternalKubeconfig)
		writeEKSJSON(w, http.StatusOK, map[string]any{})
		return true

	case "AssociateAccessPolicy":
		if len(segs) < 5 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster and principalArn required")
			return true
		}
		cl, ok, _ := s.store.GetCluster(ctx, sid, acct, reg, segs[1])
		if !ok {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "cluster not found")
			return true
		}
		var req struct {
			PolicyArn   string      `json:"policyArn"`
			AccessScope AccessScope `json:"accessScope"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil || req.PolicyArn == "" {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "policyArn is required")
			return true
		}
		if req.AccessScope.Type == "" {
			req.AccessScope.Type = "cluster"
		}
		if req.AccessScope.Type != "cluster" && req.AccessScope.Type != "namespace" {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "accessScope.type must be cluster or namespace")
			return true
		}
		if req.AccessScope.Type == "namespace" {
			if len(req.AccessScope.Namespaces) == 0 {
				writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "accessScope.namespaces is required when type is namespace")
				return true
			}
			for _, ns := range req.AccessScope.Namespaces {
				if !k8sNSRe.MatchString(ns) {
					writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "invalid Kubernetes namespace: "+ns)
					return true
				}
			}
		}
		now := float64(time.Now().UTC().Unix())
		pol := AssociatedAccessPolicy{
			PolicyArn:    req.PolicyArn,
			AccessScope:  req.AccessScope,
			AssociatedAt: now,
			ModifiedAt:   now,
			ClusterName:  cl.Name,
			PrincipalArn: segs[3],
			AccountID:    acct,
			Region:       reg,
		}
		_ = s.store.Put(ctx, sid, acct, reg, "access_policy", accessPolicyID(cl.Name, segs[3], req.PolicyArn), pol)
		s.syncClusterRBAC(ctx, sid, acct, reg, cl.Name, cl.InternalKubeconfig)
		writeEKSJSON(w, http.StatusOK, map[string]any{
			"clusterName":            cl.Name,
			"principalArn":           segs[3],
			"associatedAccessPolicy": pol,
		})
		return true

	case "ListAssociatedAccessPolicies":
		if len(segs) < 5 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster and principalArn required")
			return true
		}
		all, _ := ListTyped[AssociatedAccessPolicy](ctx, s.store, sid, acct, "access_policy")
		out := make([]AssociatedAccessPolicy, 0)
		for _, ap := range all {
			if ap.ClusterName == segs[1] && ap.PrincipalArn == segs[3] && (reg == "" || ap.Region == "" || ap.Region == reg) {
				out = append(out, ap)
			}
		}
		writeEKSJSON(w, http.StatusOK, map[string]any{
			"clusterName":              segs[1],
			"principalArn":             segs[3],
			"associatedAccessPolicies": out,
		})
		return true

	case "DisassociateAccessPolicy":
		if len(segs) < 6 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster, principalArn, and policyArn required")
			return true
		}
		cl, ok, _ := s.store.GetCluster(ctx, sid, acct, reg, segs[1])
		if !ok {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "cluster not found")
			return true
		}
		_ = s.store.Delete(ctx, sid, acct, reg, "access_policy", accessPolicyID(segs[1], segs[3], segs[5]))
		s.syncClusterRBAC(ctx, sid, acct, reg, cl.Name, cl.InternalKubeconfig)
		writeEKSJSON(w, http.StatusOK, map[string]any{})
		return true

	case "UpdateClusterVersion":
		if len(segs) < 2 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster name required")
			return true
		}
		var req struct {
			Version string `json:"version"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil || strings.TrimSpace(req.Version) == "" {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "version is required")
			return true
		}
		cl, ok, _ := s.store.GetCluster(ctx, sid, acct, reg, segs[1])
		if !ok {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "cluster not found")
			return true
		}
		cl.Version = strings.TrimSpace(req.Version)
		if err := s.store.PutCluster(ctx, sid, cl); err != nil {
			writeEKSError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		now := float64(time.Now().UTC().Unix())
		writeEKSJSON(w, http.StatusOK, map[string]any{
			"update": map[string]any{
				"id":        "upd-" + randHex(8),
				"status":    "Successful",
				"type":      "VersionUpdate",
				"createdAt": now,
				"params":    []map[string]string{{"type": "Version", "value": cl.Version}},
			},
		})
		return true

	case "UpdateClusterConfig":
		if len(segs) < 2 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster name required")
			return true
		}
		var req struct {
			ResourcesVpcConfig *struct {
				EndpointPublicAccess  *bool `json:"endpointPublicAccess"`
				EndpointPrivateAccess *bool `json:"endpointPrivateAccess"`
			} `json:"resourcesVpcConfig"`
			AccessConfig *struct {
				AuthenticationMode string `json:"authenticationMode"`
			} `json:"accessConfig"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
			return true
		}
		cl, ok, _ := s.store.GetCluster(ctx, sid, acct, reg, segs[1])
		if !ok {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "cluster not found")
			return true
		}
		if req.ResourcesVpcConfig != nil {
			if req.ResourcesVpcConfig.EndpointPublicAccess != nil {
				cl.ResourcesVpcConfig.EndpointPublicAccess = *req.ResourcesVpcConfig.EndpointPublicAccess
			}
			if req.ResourcesVpcConfig.EndpointPrivateAccess != nil {
				cl.ResourcesVpcConfig.EndpointPrivateAccess = *req.ResourcesVpcConfig.EndpointPrivateAccess
			}
		}
		if req.AccessConfig != nil && req.AccessConfig.AuthenticationMode != "" {
			cl.AccessConfig.AuthenticationMode = req.AccessConfig.AuthenticationMode
		}
		if err := s.store.PutCluster(ctx, sid, cl); err != nil {
			writeEKSError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		now := float64(time.Now().UTC().Unix())
		writeEKSJSON(w, http.StatusOK, map[string]any{
			"update": map[string]any{
				"id":        "upd-" + randHex(8),
				"status":    "Successful",
				"type":      "EndpointAccessUpdate",
				"createdAt": now,
				"params":    []map[string]string{},
			},
		})
		return true

	case "UpdateNodegroupConfig":
		if len(segs) < 4 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster and nodegroup name required")
			return true
		}
		var req struct {
			ScalingConfig *struct {
				MinSize     *int `json:"minSize"`
				MaxSize     *int `json:"maxSize"`
				DesiredSize *int `json:"desiredSize"`
			} `json:"scalingConfig"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
			return true
		}
		var ng Nodegroup
		id := nodegroupID(segs[1], segs[3])
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "nodegroup", id, &ng); !ok {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "nodegroup not found")
			return true
		}
		if req.ScalingConfig != nil {
			sc := ng.ScalingConfig
			if req.ScalingConfig.MinSize != nil {
				sc.MinSize = *req.ScalingConfig.MinSize
			}
			if req.ScalingConfig.MaxSize != nil {
				sc.MaxSize = *req.ScalingConfig.MaxSize
			}
			if req.ScalingConfig.DesiredSize != nil {
				sc.DesiredSize = *req.ScalingConfig.DesiredSize
			}
			if sc.MinSize < 0 || sc.MaxSize < sc.MinSize || sc.DesiredSize < sc.MinSize || sc.DesiredSize > sc.MaxSize {
				writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "invalid scalingConfig: require 0 <= minSize <= desiredSize <= maxSize")
				return true
			}
			ng.ScalingConfig = sc
		}
		if err := s.store.Put(ctx, sid, acct, reg, "nodegroup", id, ng); err != nil {
			writeEKSError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		now := float64(time.Now().UTC().Unix())
		writeEKSJSON(w, http.StatusOK, map[string]any{
			"update": map[string]any{"id": "upd-" + randHex(8), "status": "Successful", "type": "ConfigUpdate", "createdAt": now, "params": []map[string]string{}},
		})
		return true

	case "UpdateNodegroupVersion":
		if len(segs) < 4 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster and nodegroup name required")
			return true
		}
		var req struct {
			Version string `json:"version"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var ng Nodegroup
		id := nodegroupID(segs[1], segs[3])
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "nodegroup", id, &ng); !ok {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "nodegroup not found")
			return true
		}
		if strings.TrimSpace(req.Version) != "" {
			ng.Version = strings.TrimSpace(req.Version)
		}
		if err := s.store.Put(ctx, sid, acct, reg, "nodegroup", id, ng); err != nil {
			writeEKSError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		now := float64(time.Now().UTC().Unix())
		writeEKSJSON(w, http.StatusOK, map[string]any{
			"update": map[string]any{"id": "upd-" + randHex(8), "status": "Successful", "type": "VersionUpdate", "createdAt": now, "params": []map[string]string{}},
		})
		return true

	case "CreateAddon":
		if len(segs) < 2 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster name required")
			return true
		}
		cl, ok, _ := s.store.GetCluster(ctx, sid, acct, reg, segs[1])
		if !ok {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "cluster not found")
			return true
		}
		var req struct {
			AddonName             string            `json:"addonName"`
			AddonVersion          string            `json:"addonVersion"`
			ServiceAccountRoleArn string            `json:"serviceAccountRoleArn"`
			ConfigurationValues   string            `json:"configurationValues"`
			Tags                  map[string]string `json:"tags"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil || !validAddonName(req.AddonName) {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "valid addonName is required (no '/', whitespace, or control chars)")
			return true
		}
		addonKey := cl.Name + "/" + req.AddonName
		var existing Addon
		if exists, _ := s.store.Get(ctx, sid, acct, reg, "addon", addonKey, &existing); exists {
			writeEKSError(w, http.StatusConflict, "ResourceInUseException", "Addon already exists: "+req.AddonName)
			return true
		}
		if req.ServiceAccountRoleArn != "" {
			if status, code, msg := s.checkPassRole(ctx, sid, acct, reg, caller, req.ServiceAccountRoleArn); status != 0 {
				writeEKSError(w, status, code, msg)
				return true
			}
		}
		ver := strings.TrimSpace(req.AddonVersion)
		if ver == "" {
			switch req.AddonName {
			case "vpc-cni":
				ver = "v1.19.3-eksbuild.1"
			case "coredns":
				ver = "v1.12.1-eksbuild.2"
			case "kube-proxy":
				ver = "v1.35.0-eksbuild.1"
			case "aws-ebs-csi-driver":
				ver = "v1.41.0-eksbuild.1"
			default:
				ver = "v1.0.0-eksbuild.1"
			}
		}
		now := float64(time.Now().UTC().Unix())
		addon := Addon{
			AddonName:             req.AddonName,
			ClusterName:           cl.Name,
			AddonVersion:          ver,
			Status:                "ACTIVE",
			AddonArn:              fmt.Sprintf("arn:aws:eks:%s:%s:addon/%s/%s/%s", reg, acct, cl.Name, req.AddonName, randHex(6)),
			ServiceAccountRoleArn: req.ServiceAccountRoleArn,
			ConfigurationValues:   req.ConfigurationValues,
			Tags:                  req.Tags,
			CreatedAt:             now,
			ModifiedAt:            now,
			AccountID:             acct,
			Region:                reg,
		}
		if err := s.store.Put(ctx, sid, acct, reg, "addon", addonKey, addon); err != nil {
			writeEKSError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		s.notifyStateChange(sid, acct, reg, "CreateAddon")
		writeEKSJSON(w, http.StatusOK, map[string]any{"addon": addon})
		return true

	case "ListAddons":
		if len(segs) < 2 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster name required")
			return true
		}
		cl, ok, _ := s.store.GetCluster(ctx, sid, acct, reg, segs[1])
		if !ok {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "cluster not found")
			return true
		}
		all, _ := ListTyped[Addon](ctx, s.store, sid, acct, "addon")
		names := make([]string, 0)
		for _, a := range all {
			if a.ClusterName == cl.Name && (reg == "" || a.Region == "" || a.Region == reg) {
				names = append(names, a.AddonName)
			}
		}
		writeEKSJSON(w, http.StatusOK, map[string]any{"addons": names})
		return true

	case "DescribeAddon":
		if len(segs) < 4 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster and addon name required")
			return true
		}
		var addon Addon
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "addon", segs[1]+"/"+segs[3], &addon); !ok {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "addon not found")
			return true
		}
		writeEKSJSON(w, http.StatusOK, map[string]any{"addon": addon})
		return true

	case "UpdateAddon":
		if len(segs) < 4 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster and addon name required")
			return true
		}
		var addon Addon
		id := segs[1] + "/" + segs[3]
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "addon", id, &addon); !ok {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "addon not found")
			return true
		}
		var req struct {
			AddonVersion          string `json:"addonVersion"`
			ServiceAccountRoleArn string `json:"serviceAccountRoleArn"`
			ConfigurationValues   string `json:"configurationValues"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.ServiceAccountRoleArn != "" {
			if status, code, msg := s.checkPassRole(ctx, sid, acct, reg, caller, req.ServiceAccountRoleArn); status != 0 {
				writeEKSError(w, status, code, msg)
				return true
			}
		}
		if req.AddonVersion != "" {
			addon.AddonVersion = req.AddonVersion
		}
		if req.ServiceAccountRoleArn != "" {
			addon.ServiceAccountRoleArn = req.ServiceAccountRoleArn
		}
		if req.ConfigurationValues != "" {
			addon.ConfigurationValues = req.ConfigurationValues
		}
		addon.ModifiedAt = float64(time.Now().UTC().Unix())
		if err := s.store.Put(ctx, sid, acct, reg, "addon", id, addon); err != nil {
			writeEKSError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		writeEKSJSON(w, http.StatusOK, map[string]any{
			"update": map[string]any{"id": "upd-" + randHex(8), "status": "Successful", "type": "AddonUpdate", "createdAt": addon.ModifiedAt, "params": []map[string]string{}},
		})
		return true

	case "DeleteAddon":
		if len(segs) < 4 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster and addon name required")
			return true
		}
		var addon Addon
		id := segs[1] + "/" + segs[3]
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "addon", id, &addon); !ok {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "addon not found")
			return true
		}
		if err := s.store.Delete(ctx, sid, acct, reg, "addon", id); err != nil {
			writeEKSError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		addon.Status = "DELETING"
		s.notifyStateChange(sid, acct, reg, "DeleteAddon")
		writeEKSJSON(w, http.StatusOK, map[string]any{"addon": addon})
		return true

	case "CreateFargateProfile":
		if len(segs) < 2 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster name required")
			return true
		}
		clusterName := segs[1]
		if _, ok, _ := s.store.GetCluster(ctx, sid, acct, reg, clusterName); !ok {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "cluster not found: "+clusterName)
			return true
		}
		var req struct {
			FargateProfileName  string            `json:"fargateProfileName"`
			PodExecutionRoleArn string            `json:"podExecutionRoleArn"`
			Subnets             []string          `json:"subnets"`
			Selectors           []FargateSelector `json:"selectors"`
			Tags                map[string]string `json:"tags"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil || strings.TrimSpace(req.FargateProfileName) == "" {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "fargateProfileName is required")
			return true
		}
		if strings.TrimSpace(req.PodExecutionRoleArn) == "" {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "podExecutionRoleArn is required")
			return true
		}
		if len(req.Selectors) == 0 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "at least one selector is required")
			return true
		}
		fp := FargateProfile{
			FargateProfileName:  req.FargateProfileName,
			FargateProfileArn:   fmt.Sprintf("arn:aws:eks:%s:%s:fargateprofile/%s/%s/%s", reg, acct, clusterName, req.FargateProfileName, randHex(6)),
			ClusterName:         clusterName,
			PodExecutionRoleArn: req.PodExecutionRoleArn,
			Subnets:             req.Subnets,
			Selectors:           req.Selectors,
			Status:              "ACTIVE",
			CreatedAt:           float64(time.Now().UTC().Unix()),
			Tags:                req.Tags,
			AccountID:           acct,
			Region:              reg,
		}
		if err := s.store.Put(ctx, sid, acct, reg, "fargate_profile", clusterName+"/"+fp.FargateProfileName, fp); err != nil {
			writeEKSError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		s.notifyStateChange(sid, acct, reg, "CreateFargateProfile")
		writeEKSJSON(w, http.StatusOK, map[string]any{"fargateProfile": fp})
		return true

	case "ListFargateProfiles":
		if len(segs) < 2 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster name required")
			return true
		}
		clusterName := segs[1]
		list, _ := ListTyped[FargateProfile](ctx, s.store, sid, acct, "fargate_profile")
		names := make([]string, 0)
		for _, fp := range list {
			if fp.Region == reg && fp.ClusterName == clusterName {
				names = append(names, fp.FargateProfileName)
			}
		}
		writeEKSJSON(w, http.StatusOK, map[string]any{"fargateProfileNames": names})
		return true

	case "DescribeFargateProfile":
		if len(segs) < 4 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster and profile name required")
			return true
		}
		var fp FargateProfile
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "fargate_profile", segs[1]+"/"+segs[3], &fp); !ok {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "fargate profile not found")
			return true
		}
		writeEKSJSON(w, http.StatusOK, map[string]any{"fargateProfile": fp})
		return true

	case "DeleteFargateProfile":
		if len(segs) < 4 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster and profile name required")
			return true
		}
		id := segs[1] + "/" + segs[3]
		var fp FargateProfile
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "fargate_profile", id, &fp); !ok {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "fargate profile not found")
			return true
		}
		if err := s.store.Delete(ctx, sid, acct, reg, "fargate_profile", id); err != nil {
			writeEKSError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		fp.Status = "DELETING"
		s.notifyStateChange(sid, acct, reg, "DeleteFargateProfile")
		writeEKSJSON(w, http.StatusOK, map[string]any{"fargateProfile": fp})
		return true

	case "CreatePodIdentityAssociation":
		if len(segs) < 2 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster name required")
			return true
		}
		clusterName := segs[1]
		if _, ok, _ := s.store.GetCluster(ctx, sid, acct, reg, clusterName); !ok {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "cluster not found: "+clusterName)
			return true
		}
		var req struct {
			Namespace      string            `json:"namespace"`
			ServiceAccount string            `json:"serviceAccount"`
			RoleArn        string            `json:"roleArn"`
			Tags           map[string]string `json:"tags"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil || strings.TrimSpace(req.Namespace) == "" || strings.TrimSpace(req.ServiceAccount) == "" || strings.TrimSpace(req.RoleArn) == "" {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "namespace, serviceAccount, and roleArn are required")
			return true
		}
		now := float64(time.Now().UTC().Unix())
		assocID := "a-" + randHex(8)
		assoc := PodIdentityAssociation{
			AssociationArn: fmt.Sprintf("arn:aws:eks:%s:%s:podidentityassociation/%s/%s", reg, acct, clusterName, assocID),
			AssociationId:  assocID,
			ClusterName:    clusterName,
			Namespace:      req.Namespace,
			ServiceAccount: req.ServiceAccount,
			RoleArn:        req.RoleArn,
			CreatedAt:      now,
			ModifiedAt:     now,
			Tags:           req.Tags,
			AccountID:      acct,
			Region:         reg,
		}
		if err := s.store.Put(ctx, sid, acct, reg, "pod_identity", clusterName+"/"+assocID, assoc); err != nil {
			writeEKSError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		s.notifyStateChange(sid, acct, reg, "CreatePodIdentityAssociation")
		writeEKSJSON(w, http.StatusOK, map[string]any{"association": assoc})
		return true

	case "ListPodIdentityAssociations":
		if len(segs) < 2 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster name required")
			return true
		}
		clusterName := segs[1]
		nsFilter := r.URL.Query().Get("namespace")
		saFilter := r.URL.Query().Get("serviceAccount")
		list, _ := ListTyped[PodIdentityAssociation](ctx, s.store, sid, acct, "pod_identity")
		out := make([]PodIdentityAssociation, 0)
		for _, a := range list {
			if a.Region != reg || a.ClusterName != clusterName {
				continue
			}
			if nsFilter != "" && a.Namespace != nsFilter {
				continue
			}
			if saFilter != "" && a.ServiceAccount != saFilter {
				continue
			}
			out = append(out, a)
		}
		writeEKSJSON(w, http.StatusOK, map[string]any{"associations": out})
		return true

	case "DescribePodIdentityAssociation":
		if len(segs) < 4 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster and association id required")
			return true
		}
		var assoc PodIdentityAssociation
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "pod_identity", segs[1]+"/"+segs[3], &assoc); !ok {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "pod identity association not found")
			return true
		}
		writeEKSJSON(w, http.StatusOK, map[string]any{"association": assoc})
		return true

	case "DeletePodIdentityAssociation":
		if len(segs) < 4 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster and association id required")
			return true
		}
		id := segs[1] + "/" + segs[3]
		var assoc PodIdentityAssociation
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "pod_identity", id, &assoc); !ok {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "pod identity association not found")
			return true
		}
		if err := s.store.Delete(ctx, sid, acct, reg, "pod_identity", id); err != nil {
			writeEKSError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		s.notifyStateChange(sid, acct, reg, "DeletePodIdentityAssociation")
		writeEKSJSON(w, http.StatusOK, map[string]any{"association": assoc})
		return true

	case "TagResource":
		if len(segs) < 2 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "resourceArn required")
			return true
		}
		var req struct {
			Tags map[string]string `json:"tags"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
			return true
		}
		if err := s.updateTags(ctx, sid, acct, reg, segs[1], req.Tags, nil); err != nil {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", err.Error())
			return true
		}
		writeEKSJSON(w, http.StatusOK, map[string]any{})
		return true

	case "UntagResource":
		if len(segs) < 2 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "resourceArn required")
			return true
		}
		keys := r.URL.Query()["tagKeys"]
		if err := s.updateTags(ctx, sid, acct, reg, segs[1], nil, keys); err != nil {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", err.Error())
			return true
		}
		writeEKSJSON(w, http.StatusOK, map[string]any{})
		return true

	case "ListTagsForResource":
		if len(segs) < 2 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "resourceArn required")
			return true
		}
		tags, err := s.getTags(ctx, sid, acct, reg, segs[1])
		if err != nil {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", err.Error())
			return true
		}
		writeEKSJSON(w, http.StatusOK, map[string]any{"tags": tags})
		return true
	}
	return false
}

func (s *Service) updateTags(ctx context.Context, sid, acct, reg, arn string, add map[string]string, remove []string) error {
	apply := func(cur map[string]string) map[string]string {
		if cur == nil {
			cur = map[string]string{}
		}
		for k, v := range add {
			cur[k] = v
		}
		for _, k := range remove {
			delete(cur, k)
		}
		return cur
	}
	clusters, _ := s.store.ListClusters(ctx, sid, acct)
	for _, cl := range clusters {
		if cl.Arn == arn && cl.Region == reg {
			cl.Tags = apply(cl.Tags)
			return s.store.PutCluster(ctx, sid, cl)
		}
	}
	ngs, _ := ListTyped[Nodegroup](ctx, s.store, sid, acct, "nodegroup")
	for _, ng := range ngs {
		if ng.NodegroupArn == arn && ng.Region == reg {
			ng.Tags = apply(ng.Tags)
			return s.store.Put(ctx, sid, acct, reg, "nodegroup", nodegroupID(ng.ClusterName, ng.NodegroupName), ng)
		}
	}
	addons, _ := ListTyped[Addon](ctx, s.store, sid, acct, "addon")
	for _, a := range addons {
		if a.AddonArn == arn && a.Region == reg {
			a.Tags = apply(a.Tags)
			return s.store.Put(ctx, sid, acct, reg, "addon", a.ClusterName+"/"+a.AddonName, a)
		}
	}
	return fmt.Errorf("resource not found: %s", arn)
}

func (s *Service) getTags(ctx context.Context, sid, acct, reg, arn string) (map[string]string, error) {
	clusters, _ := s.store.ListClusters(ctx, sid, acct)
	for _, cl := range clusters {
		if cl.Arn == arn && cl.Region == reg {
			if cl.Tags == nil {
				return map[string]string{}, nil
			}
			return cl.Tags, nil
		}
	}
	ngs, _ := ListTyped[Nodegroup](ctx, s.store, sid, acct, "nodegroup")
	for _, ng := range ngs {
		if ng.NodegroupArn == arn && ng.Region == reg {
			if ng.Tags == nil {
				return map[string]string{}, nil
			}
			return ng.Tags, nil
		}
	}
	addons, _ := ListTyped[Addon](ctx, s.store, sid, acct, "addon")
	for _, a := range addons {
		if a.AddonArn == arn && a.Region == reg {
			if a.Tags == nil {
				return map[string]string{}, nil
			}
			return a.Tags, nil
		}
	}
	return nil, fmt.Errorf("resource not found: %s", arn)
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Service) GetPodLogs(ctx context.Context, sid, acct, clusterName, namespace, pod string, tail int) (string, error) {
	return s.GetPodLogsInRegion(ctx, sid, acct, "", clusterName, namespace, pod, tail)
}

func (s *Service) GetPodLogsInRegion(ctx context.Context, sid, acct, reg, clusterName, namespace, pod string, tail int) (string, error) {
	cl, ok, err := s.findCluster(ctx, sid, acct, reg, clusterName)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("cluster not found: %s", clusterName)
	}
	if s.driver == nil {
		return "", fmt.Errorf("EKS driver unavailable")
	}
	return s.driver.GetPodLogs(ctx, cl.InternalKubeconfig, namespace, pod, tail)
}

func (s *Service) findCluster(ctx context.Context, sid, acct, reg, name string) (Cluster, bool, error) {
	if reg != "" {
		return s.store.GetCluster(ctx, sid, acct, reg, name)
	}
	clusters, err := s.store.ListClusters(ctx, sid, acct)
	if err != nil {
		return Cluster{}, false, err
	}
	for _, c := range clusters {
		if c.Name == name {
			return c, true, nil
		}
	}
	return Cluster{}, false, nil
}

// GetClusterKubeconfig returns an IAM exec-plugin kubeconfig (never static admin client cert/key)
// and aws eks update-kubeconfig command for BFF.
func (s *Service) GetClusterKubeconfig(ctx context.Context, sid, acct, name string) (execKC, endpoint, cmd string, err error) {
	return s.GetClusterKubeconfigInRegion(ctx, sid, acct, "", name)
}

func (s *Service) GetClusterKubeconfigInRegion(ctx context.Context, sid, acct, reg, name string) (execKC, endpoint, cmd string, err error) {
	cl, ok, err := s.findCluster(ctx, sid, acct, reg, name)
	if err != nil {
		return "", "", "", err
	}
	if !ok {
		return "", "", "", fmt.Errorf("cluster not found: %s", name)
	}
	cmd = fmt.Sprintf("aws --endpoint-url http://127.0.0.1:4566 eks update-kubeconfig --name %s --region %s", cl.Name, cl.Region)
	execKC = fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: %s
  cluster:
    server: %s
    certificate-authority-data: %s
contexts:
- name: %s
  context:
    cluster: %s
    user: %s
current-context: %s
users:
- name: %s
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1beta1
      command: aws
      args:
      - --region
      - %s
      - eks
      - get-token
      - --cluster-name
      - %s
      - --output
      - json
`, cl.Arn, cl.Endpoint, cl.CertificateAuthority.Data, cl.Arn, cl.Arn, cl.Arn, cl.Arn, cl.Arn, cl.Region, cl.Name)
	return execKC, cl.Endpoint, cmd, nil
}

// GetClusterWorkloads queries live Kubernetes nodes/pods/services for Console UI.
func (s *Service) GetClusterWorkloads(ctx context.Context, sid, acct, name string) (*WorkloadsSnapshot, error) {
	return s.GetClusterWorkloadsInRegion(ctx, sid, acct, "", name)
}

func (s *Service) GetClusterWorkloadsInRegion(ctx context.Context, sid, acct, reg, name string) (*WorkloadsSnapshot, error) {
	cl, ok, err := s.findCluster(ctx, sid, acct, reg, name)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("cluster not found: %s", name)
	}
	if s.driver == nil {
		return &WorkloadsSnapshot{}, nil
	}
	return s.driver.GetWorkloads(ctx, cl.InternalKubeconfig)
}

// ActiveSGMembers supplies EKS node VPC IPs for SG-to-SG nftables sets.
func (s *Service) ActiveSGMembers(ctx context.Context, sid, acctID string) map[string][]string {
	clusters, _ := s.store.ListClusters(ctx, sid, acctID)
	out := map[string][]string{}
	for _, cl := range clusters {
		for _, ip := range cl.NodeVPCIPs {
			for _, sgID := range cl.ResourcesVpcConfig.SecurityGroupIds {
				out[sgID] = append(out[sgID], ip)
			}
		}
	}
	return out
}

// ClearStopped clears the stopped guard for sid so EKS operations can resume.
func (s *Service) ClearStopped(sid string) {
	s.mu.Lock()
	delete(s.stopped, sid)
	s.mu.Unlock()
}

// SweepOrphansProtected deletes any arena-* kind clusters that do not belong to any session ID in protectedSIDs.
func (s *Service) SweepOrphansProtected(ctx context.Context, protectedSIDs map[string]bool) error {
	if s.driver == nil {
		return nil
	}
	managed, err := s.driver.ListManagedClusters(ctx)
	if err != nil {
		return err
	}
	keepExact := make(map[string]bool)
	if s.store != nil {
		for sid, keep := range protectedSIDs {
			if !keep || sid == "" {
				continue
			}
			clusters, err := s.store.ListClusters(ctx, sid, "")
			if err != nil {
				return fmt.Errorf("list clusters for protected session %s: %w", sid, err)
			}
			for _, cl := range clusters {
				if cl.KindClusterName != "" {
					keepExact[cl.KindClusterName] = true
				}
			}
		}
	}
	var firstErr error
	for _, k := range managed {
		if keepExact[k] {
			continue
		}
		if dErr := s.driver.DeleteCluster(ctx, k); dErr != nil && firstErr == nil {
			firstErr = dErr
		}
	}
	return firstErr
}

// StopSession deletes every kind cluster belonging to sid and removes its kind Docker network.
func (s *Service) StopSession(ctx context.Context, sid string) error {
	s.mu.Lock()
	s.stopped[sid] = true
	s.mu.Unlock()
	var firstErr error
	if s.store != nil {
		clusters, err := s.store.ListClusters(ctx, sid, "")
		if err != nil {
			firstErr = err
		}
		for _, cl := range clusters {
			if cl.KindClusterName != "" && s.driver != nil {
				if err := s.driver.DeleteCluster(ctx, cl.KindClusterName); err != nil && firstErr == nil {
					firstErr = err
				}
			}
		}
	}
	if s.docker != nil {
		kindNet := "aws-arena-kind-" + sid
		_ = s.docker.DisconnectNetwork(ctx, kindNet, "aws-arena-core")
		_ = s.docker.RemoveNetwork(ctx, kindNet)
	}
	return firstErr
}

// SweepOrphans deletes any arena-* kind clusters not matching activeSessionID.
func (s *Service) SweepOrphans(ctx context.Context, activeSessionID string) int {
	if s.driver == nil {
		return 0
	}
	managed, err := s.driver.ListManagedClusters(ctx)
	if err != nil {
		return 0
	}
	keepPrefix := ""
	if activeSessionID != "" {
		shortSID := sanitizeDNSLabel(activeSessionID)
		if len(shortSID) > 8 {
			shortSID = shortSID[:8]
		}
		keepPrefix = "arena-" + shortSID + "-"
	}
	deleted := 0
	for _, k := range managed {
		if keepPrefix != "" && strings.HasPrefix(k, keepPrefix) {
			continue
		}
		if err := s.driver.DeleteCluster(ctx, k); err == nil {
			deleted++
		}
	}
	return deleted
}

func writeEKSJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeEKSError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Amzn-Errortype", code)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"message": msg,
	})
}
