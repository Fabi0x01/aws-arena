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
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

var (
	clusterNameRe = regexp.MustCompile(`^[0-9A-Za-z][A-Za-z0-9-_]{0,99}$`)
	k8sNSRe       = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
)

type Service struct {
	store         *Store
	driver        ClusterDriver
	docker        dockerctl.Client
	ec2Store      *ec2cp.Store
	stsSvc        *sts.Service
	activeSession func() string
	mu            sync.RWMutex
	stopped       map[string]bool
}

func (s *Service) SetActiveSessionFunc(fn func() string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.activeSession = fn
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

func (s *Service) syncClusterRBAC(ctx context.Context, sid, acct, clusterName, internalKC string) {
	if s.driver == nil || strings.TrimSpace(internalKC) == "" {
		return
	}
	entries, _ := ListTyped[AccessEntry](ctx, s.store, sid, acct, "access_entry")
	policies, _ := ListTyped[AssociatedAccessPolicy](ctx, s.store, sid, acct, "access_policy")
	var combined []AccessEntryWithPolicies
	for _, e := range entries {
		if e.ClusterName != clusterName {
			continue
		}
		var matched []AssociatedAccessPolicy
		for _, p := range policies {
			if p.ClusterName == clusterName && canonicalIAMPrincipal(p.PrincipalArn) == canonicalIAMPrincipal(e.PrincipalArn) {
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
		if _, exists, _ := s.store.GetCluster(ctx, sid, req.Name); exists {
			writeEKSError(w, http.StatusConflict, "ResourceInUseException", "Cluster already exists with name: "+req.Name)
			return true
		}
		vpcID := ""
		if s.ec2Store != nil {
			for _, subID := range req.ResourcesVpcConfig.SubnetIds {
				var sub ec2cp.Subnet
				ok, _ := s.ec2Store.Get(ctx, sid, "subnet", subID, &sub)
				if !ok || (sub.AccountID != "" && sub.AccountID != acct) {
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
				if !ok || (sg.AccountID != "" && sg.AccountID != acct) {
					writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "security group not found or unauthorized: "+sgID)
					return true
				}
			}
		}
		ver := req.Version
		if ver == "" {
			ver = "1.32"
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
			s.syncClusterRBAC(ctx, sid, acct, req.Name, cl.InternalKubeconfig)
		}

		writeEKSJSON(w, http.StatusOK, map[string]any{"cluster": cl})
		return true

	case "DescribeCluster":
		if len(segs) < 2 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster name required")
			return true
		}
		cl, ok, _ := s.store.GetCluster(ctx, sid, segs[1])
		if !ok || cl.AccountID != acct || (p.Region != "" && cl.Region != "" && cl.Region != p.Region) {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "No cluster found for name: "+segs[1])
			return true
		}
		writeEKSJSON(w, http.StatusOK, map[string]any{"cluster": cl})
		return true

	case "ListClusters":
		all, _ := s.store.ListClusters(ctx, sid, acct)
		names := make([]string, 0, len(all))
		for _, c := range all {
			names = append(names, c.Name)
		}
		writeEKSJSON(w, http.StatusOK, map[string]any{"clusters": names})
		return true

	case "DeleteCluster":
		if len(segs) < 2 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster name required")
			return true
		}
		cl, ok, _ := s.store.GetCluster(ctx, sid, segs[1])
		if !ok || cl.AccountID != acct || (p.Region != "" && cl.Region != "" && cl.Region != p.Region) {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "No cluster found for name: "+segs[1])
			return true
		}
		if cl.KindClusterName != "" && s.driver != nil {
			_ = s.driver.DeleteCluster(ctx, cl.KindClusterName)
		}
		ngs, _ := ListTyped[Nodegroup](ctx, s.store, sid, acct, "nodegroup")
		for _, ng := range ngs {
			if ng.ClusterName == cl.Name {
				_ = s.store.Delete(ctx, sid, "nodegroup", nodegroupID(cl.Name, ng.NodegroupName))
			}
		}
		aes, _ := ListTyped[AccessEntry](ctx, s.store, sid, acct, "access_entry")
		for _, ae := range aes {
			if ae.ClusterName == cl.Name {
				_ = s.store.Delete(ctx, sid, "access_entry", accessEntryID(cl.Name, ae.PrincipalArn))
			}
		}
		aps, _ := ListTyped[AssociatedAccessPolicy](ctx, s.store, sid, acct, "access_policy")
		for _, ap := range aps {
			if ap.ClusterName == cl.Name {
				_ = s.store.Delete(ctx, sid, "access_policy", accessPolicyID(cl.Name, ap.PrincipalArn, ap.PolicyArn))
			}
		}
		_ = s.store.Delete(ctx, sid, "cluster", cl.Name)
		cl.Status = "DELETING"
		writeEKSJSON(w, http.StatusOK, map[string]any{"cluster": cl})
		return true

	case "CreateNodegroup":
		if len(segs) < 2 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster name required")
			return true
		}
		cl, ok, _ := s.store.GetCluster(ctx, sid, segs[1])
		if !ok || cl.AccountID != acct || (p.Region != "" && cl.Region != "" && cl.Region != p.Region) {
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
			if ng.ClusterName == segs[1] {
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
		a, _, ok, _ := s.store.GetJSON(ctx, sid, "nodegroup", nodegroupID(segs[1], segs[3]), &ng)
		if !ok || a != acct {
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
		a, _, ok, _ := s.store.GetJSON(ctx, sid, "nodegroup", nodegroupID(segs[1], segs[3]), &ng)
		if !ok || a != acct {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "nodegroup not found")
			return true
		}
		_ = s.store.Delete(ctx, sid, "nodegroup", nodegroupID(segs[1], segs[3]))
		ng.Status = "DELETING"
		writeEKSJSON(w, http.StatusOK, map[string]any{"nodegroup": ng})
		return true

	case "CreateAccessEntry":
		if len(segs) < 2 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster name required")
			return true
		}
		cl, ok, _ := s.store.GetCluster(ctx, sid, segs[1])
		if !ok || cl.AccountID != acct {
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
		s.syncClusterRBAC(ctx, sid, acct, cl.Name, cl.InternalKubeconfig)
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
			if ae.ClusterName == segs[1] {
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
		a, _, ok, _ := s.store.GetJSON(ctx, sid, "access_entry", accessEntryID(segs[1], segs[3]), &ae)
		if !ok || a != acct {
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
		cl, ok, _ := s.store.GetCluster(ctx, sid, segs[1])
		if !ok || cl.AccountID != acct {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "cluster not found")
			return true
		}
		_ = s.store.Delete(ctx, sid, "access_entry", accessEntryID(segs[1], segs[3]))
		aps, _ := ListTyped[AssociatedAccessPolicy](ctx, s.store, sid, acct, "access_policy")
		for _, ap := range aps {
			if ap.ClusterName == segs[1] && ap.PrincipalArn == segs[3] {
				_ = s.store.Delete(ctx, sid, "access_policy", accessPolicyID(ap.ClusterName, ap.PrincipalArn, ap.PolicyArn))
			}
		}
		s.syncClusterRBAC(ctx, sid, acct, cl.Name, cl.InternalKubeconfig)
		writeEKSJSON(w, http.StatusOK, map[string]any{})
		return true

	case "AssociateAccessPolicy":
		if len(segs) < 5 {
			writeEKSError(w, http.StatusBadRequest, "InvalidParameterException", "cluster and principalArn required")
			return true
		}
		cl, ok, _ := s.store.GetCluster(ctx, sid, segs[1])
		if !ok || cl.AccountID != acct {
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
		s.syncClusterRBAC(ctx, sid, acct, cl.Name, cl.InternalKubeconfig)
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
			if ap.ClusterName == segs[1] && ap.PrincipalArn == segs[3] {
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
		cl, ok, _ := s.store.GetCluster(ctx, sid, segs[1])
		if !ok || cl.AccountID != acct {
			writeEKSError(w, http.StatusNotFound, "ResourceNotFoundException", "cluster not found")
			return true
		}
		_ = s.store.Delete(ctx, sid, "access_policy", accessPolicyID(segs[1], segs[3], segs[5]))
		s.syncClusterRBAC(ctx, sid, acct, cl.Name, cl.InternalKubeconfig)
		writeEKSJSON(w, http.StatusOK, map[string]any{})
		return true
	}
	return false
}

// GetClusterKubeconfig returns an IAM exec-plugin kubeconfig (never static admin client cert/key)
// and aws eks update-kubeconfig command for BFF.
func (s *Service) GetClusterKubeconfig(ctx context.Context, sid, acct, name string) (execKC, endpoint, cmd string, err error) {
	cl, ok, err := s.store.GetCluster(ctx, sid, name)
	if err != nil {
		return "", "", "", err
	}
	if !ok || cl.AccountID != acct {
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
	cl, ok, err := s.store.GetCluster(ctx, sid, name)
	if err != nil {
		return nil, err
	}
	if !ok || cl.AccountID != acct {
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

// StopSession deletes every kind cluster belonging to sid and removes its kind Docker network.
func (s *Service) StopSession(ctx context.Context, sid string) error {
	s.mu.Lock()
	s.stopped[sid] = true
	s.mu.Unlock()
	clusters, _ := s.store.ListClusters(ctx, sid, "")
	var firstErr error
	for _, cl := range clusters {
		if cl.KindClusterName != "" && s.driver != nil {
			if err := s.driver.DeleteCluster(ctx, cl.KindClusterName); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	shortSID := sanitizeDNSLabel(sid)
	if len(shortSID) > 8 {
		shortSID = shortSID[:8]
	}
	if s.driver != nil {
		if managed, err := s.driver.ListManagedClusters(ctx); err == nil {
			prefix := "arena-" + shortSID + "-"
			for _, k := range managed {
				if strings.HasPrefix(k, prefix) {
					_ = s.driver.DeleteCluster(ctx, k)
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
