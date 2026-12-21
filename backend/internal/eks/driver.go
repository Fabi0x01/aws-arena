package eks

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/reconciler"
	"gopkg.in/yaml.v3"
)

var nonDNSRe = regexp.MustCompile(`[^a-z0-9-]+`)
var k8sNameRe = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)

type CreateKindClusterReq struct {
	SessionID     string
	AccountID     string
	ClusterName   string
	KindName      string
	WebhookSecret string
	NodeImage     string
	SubnetIDs     []string
	SGIDs         []string
}

type CreatedKindCluster struct {
	KindName           string
	Endpoint           string
	CAData             string
	HostKubeconfig     string
	InternalKubeconfig string
	NodeContainerIDs   []string
	NodeVPCIPs         []string
}

type ClusterDriver interface {
	CreateCluster(ctx context.Context, req CreateKindClusterReq) (*CreatedKindCluster, error)
	DeleteCluster(ctx context.Context, kindName string) error
	ListManagedClusters(ctx context.Context) ([]string, error)
	ApplyRBAC(ctx context.Context, internalKubeconfig string, entries []AccessEntryWithPolicies) error
	LabelNodegroup(ctx context.Context, internalKubeconfig, ngName string) error
	GetWorkloads(ctx context.Context, internalKubeconfig string) (*WorkloadsSnapshot, error)
	GetPodLogs(ctx context.Context, internalKubeconfig, namespace, pod string, tailLines int) (string, error)
}

func sanitizeDNSLabel(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = nonDNSRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if s == "" {
		s = "eks"
	}
	return s
}

func makeKindClusterName(sid, clusterName string) string {
	shortSID := sanitizeDNSLabel(sid)
	if len(shortSID) > 8 {
		shortSID = shortSID[:8]
	}
	cn := sanitizeDNSLabel(clusterName)
	maxCN := 40 - len("arena--") - len(shortSID)
	if maxCN < 4 {
		maxCN = 4
	}
	if len(cn) > maxCN {
		cn = strings.Trim(cn[:maxCN], "-")
	}
	return fmt.Sprintf("arena-%s-%s", shortSID, cn)
}

// KindDriver manages real Kubernetes clusters using kind + kubectl over /var/run/docker.sock.
type KindDriver struct {
	docker      dockerctl.Client
	ec2Store    *ec2cp.Store
	rec         *reconciler.Reconciler
	kindBin     string
	kubectlBin  string
	nodeImage   string
	webhookBase string // e.g. "http://aws-arena-core:4568"
}

const (
	// DefaultEKSVersion is the default Kubernetes minor version for new EKS clusters.
	DefaultEKSVersion = "1.35"
	// DefaultNodeImage is the default kindest/node image matching DefaultEKSVersion.
	DefaultNodeImage = "kindest/node:v1.35.0"
)

// NodeImageForVersion maps an EKS minor version (e.g. "1.35") to its matching kindest/node image.
func NodeImageForVersion(version string) string {
	v := strings.TrimPrefix(strings.TrimSpace(version), "v")
	parts := strings.Split(v, ".")
	if len(parts) >= 2 {
		v = parts[0] + "." + parts[1]
	}
	switch v {
	case "1.35":
		return "kindest/node:v1.35.0"
	case "1.34":
		return "kindest/node:v1.34.0"
	case "1.33":
		return "kindest/node:v1.33.1"
	case "1.32":
		return "kindest/node:v1.32.2"
	case "1.31":
		return "kindest/node:v1.31.4"
	default:
		return ""
	}
}

func NewKindDriver(docker dockerctl.Client, ec2Store *ec2cp.Store, rec *reconciler.Reconciler, nodeImage, webhookBase string) *KindDriver {
	if nodeImage == "" {
		nodeImage = DefaultNodeImage
	}
	if webhookBase == "" {
		webhookBase = "http://aws-arena-core:4568"
	}
	return &KindDriver{
		docker:      docker,
		ec2Store:    ec2Store,
		rec:         rec,
		kindBin:     "kind",
		kubectlBin:  "kubectl",
		nodeImage:   nodeImage,
		webhookBase: strings.TrimRight(webhookBase, "/"),
	}
}

func (d *KindDriver) runCmd(ctx context.Context, env []string, stdin []byte, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), env...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		return stdout.String(), fmt.Errorf("%s %s failed: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func (d *KindDriver) CreateCluster(ctx context.Context, req CreateKindClusterReq) (*CreatedKindCluster, error) {
	kindNet := "aws-arena-kind-" + req.SessionID
	if _, err := d.docker.EnsureNetwork(ctx, kindNet, "", false, map[string]string{
		"aws-arena.session": req.SessionID,
		"aws-arena.role":    "eks-net",
	}); err != nil {
		return nil, fmt.Errorf("ensure kind network: %w", err)
	}
	_ = d.docker.ConnectNetwork(ctx, kindNet, "aws-arena-core", "")

	img := req.NodeImage
	if img == "" {
		img = d.nodeImage
	}
	if d.docker != nil && !d.docker.ImageExists(ctx, img) {
		pullCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Minute)
		err := d.docker.PullImage(pullCtx, img, "")
		cancel()
		if err != nil {
			return nil, fmt.Errorf("pull EKS node image %s: %w", img, err)
		}
	}
	cfgYAML := fmt.Sprintf(`kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
networking:
  apiServerAddress: "127.0.0.1"
nodes:
  - role: control-plane
    image: %s
`, img)
	cfgFile, err := os.CreateTemp("", "kind-"+req.KindName+"-*.yaml")
	if err != nil {
		return nil, err
	}
	cfgPath := cfgFile.Name()
	if _, err := cfgFile.WriteString(cfgYAML); err != nil {
		_ = cfgFile.Close()
		_ = os.Remove(cfgPath)
		return nil, err
	}
	_ = cfgFile.Close()
	defer os.Remove(cfgPath)

	if _, err := d.runCmd(ctx, []string{"KIND_EXPERIMENTAL_DOCKER_NETWORK=" + kindNet}, nil,
		d.kindBin, "create", "cluster", "--name", req.KindName, "--config", cfgPath, "--wait", "120s"); err != nil {
		_ = d.DeleteCluster(context.Background(), req.KindName)
		return nil, err
	}
	retOK := false
	defer func() {
		if !retOK {
			_ = d.DeleteCluster(context.Background(), req.KindName)
		}
	}()

	hostKC, err := d.runCmd(ctx, nil, nil, d.kindBin, "get", "kubeconfig", "--name", req.KindName)
	if err != nil {
		return nil, err
	}
	internalKC, err := d.runCmd(ctx, nil, nil, d.kindBin, "get", "kubeconfig", "--name", req.KindName, "--internal")
	if err != nil {
		return nil, err
	}
	endpoint, caData, err := parseKubeconfigEndpointCA(hostKC)
	if err != nil {
		return nil, err
	}

	cpName := req.KindName + "-control-plane"
	// Install IAM TokenReview webhook config into /etc/kubernetes/pki (already mounted in kube-apiserver).
	// Encode session, cluster, and webhook secret in the URL path because client-go strips query parameters.
	secretSeg := req.WebhookSecret
	if secretSeg == "" {
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		secretSeg = hex.EncodeToString(b)
	}
	webhookURL := fmt.Sprintf("%s/internal/eks/authenticate/%s/%s/%s",
		d.webhookBase, url.PathEscape(req.SessionID), url.PathEscape(req.ClusterName), url.PathEscape(secretSeg))
	webhookYAML := fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
  - name: aws-arena-iam
    cluster:
      server: %s
users:
  - name: kube-apiserver
contexts:
  - name: webhook
    context:
      cluster: aws-arena-iam
      user: kube-apiserver
current-context: webhook
`, webhookURL)
	whTar, err := singleFileTar("arena-webhook.yaml", []byte(webhookYAML), 0o644)
	if err != nil {
		return nil, err
	}
	if err := d.docker.CopyToContainer(ctx, cpName, "/etc/kubernetes/pki", whTar); err != nil {
		return nil, fmt.Errorf("copy webhook config to %s: %w", cpName, err)
	}

	manifestRaw, err := d.docker.CopyFromContainer(ctx, cpName, "/etc/kubernetes/manifests/kube-apiserver.yaml")
	if err != nil {
		return nil, fmt.Errorf("read kube-apiserver manifest: %w", err)
	}
	patched := patchAPIServerManifest(string(manifestRaw))
	mTar, err := singleFileTar("kube-apiserver.yaml", []byte(patched), 0o600)
	if err != nil {
		return nil, err
	}
	if err := d.docker.CopyToContainer(ctx, cpName, "/etc/kubernetes/manifests", mTar); err != nil {
		return nil, fmt.Errorf("write patched kube-apiserver manifest: %w", err)
	}

	// Wait for kube-apiserver to reload with the TokenReview webhook flag.
	if err := d.waitAPIServerReady(ctx, internalKC, 60*time.Second); err != nil {
		return nil, fmt.Errorf("kube-apiserver failed readyz after webhook patch: %w", err)
	}

	// Optional node-level VPC subnet & SG attachment.
	var nodeVPCIPs []string
	if len(req.SubnetIDs) > 0 && d.ec2Store != nil {
		subID := req.SubnetIDs[0]
		var sub ec2cp.Subnet
		if ok, _ := d.ec2Store.Get(ctx, req.SessionID, "subnet", subID, &sub); ok && (sub.AccountID == "" || sub.AccountID == req.AccountID) {
			if d.rec != nil {
				_ = d.rec.ReconcileNow(ctx, req.SessionID)
			}
			used := d.ec2Store.UsedSubnetIPs(ctx, req.SessionID, subID)
			if allocIP, err := ec2cp.AllocateNextIP(sub.CidrBlock, used); err == nil {
				subNet := fmt.Sprintf("aws-arena-%s-%s", req.SessionID, subID)
				if err := d.docker.ConnectNetwork(ctx, subNet, cpName, allocIP); err == nil {
					nodeVPCIPs = append(nodeVPCIPs, allocIP)
					if d.rec != nil && len(req.SGIDs) > 0 {
						var vpc ec2cp.VPC
						if vok, _ := d.ec2Store.Get(ctx, req.SessionID, "vpc", sub.VpcID, &vpc); vok && vpc.CidrBlock != "" {
							_ = d.rec.ApplyEKSNodeSecurityGroups(ctx, req.SessionID, req.AccountID, cpName, vpc.CidrBlock, req.SGIDs)
						}
					}
				}
			}
		}
	}

	retOK = true
	return &CreatedKindCluster{
		KindName:           req.KindName,
		Endpoint:           endpoint,
		CAData:             caData,
		HostKubeconfig:     hostKC,
		InternalKubeconfig: internalKC,
		NodeContainerIDs:   []string{cpName},
		NodeVPCIPs:         nodeVPCIPs,
	}, nil
}

func (d *KindDriver) waitAPIServerReady(ctx context.Context, internalKC string, timeout time.Duration) error {
	kcPath, cleanup, err := writeTempKubeconfig(internalKC)
	if err != nil {
		return err
	}
	defer cleanup()
	// Give kubelet a moment to notice the modified static pod manifest.
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(2 * time.Second):
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		out, err := d.runCmd(ctx, nil, nil, d.kubectlBin, "--kubeconfig", kcPath, "--request-timeout=3s", "get", "--raw", "/readyz")
		if err == nil && strings.TrimSpace(out) == "ok" {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(1500 * time.Millisecond):
		}
	}
	return fmt.Errorf("timed out waiting for /readyz ok")
}

func (d *KindDriver) DeleteCluster(ctx context.Context, kindName string) error {
	_, err := d.runCmd(ctx, nil, nil, d.kindBin, "delete", "cluster", "--name", kindName)
	return err
}

func (d *KindDriver) ListManagedClusters(ctx context.Context) ([]string, error) {
	out, err := d.runCmd(ctx, nil, nil, d.kindBin, "get", "clusters")
	if err != nil {
		return nil, err
	}
	var managed []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "arena-") {
			managed = append(managed, line)
		}
	}
	return managed, nil
}

func (d *KindDriver) ApplyRBAC(ctx context.Context, internalKubeconfig string, entries []AccessEntryWithPolicies) error {
	if strings.TrimSpace(internalKubeconfig) == "" {
		return nil
	}
	kcPath, cleanup, err := writeTempKubeconfig(internalKubeconfig)
	if err != nil {
		return err
	}
	defer cleanup()

	// Prune previously managed bindings first so revoked policies/entries never linger in Kubernetes.
	_, _ = d.runCmd(ctx, nil, nil, d.kubectlBin, "--kubeconfig", kcPath, "delete", "clusterrolebinding", "-l", "aws-arena.eks/managed=true", "--ignore-not-found")
	_, _ = d.runCmd(ctx, nil, nil, d.kubectlBin, "--kubeconfig", kcPath, "delete", "rolebinding", "-A", "-l", "aws-arena.eks/managed=true", "--ignore-not-found")

	items := make([]map[string]any, 0)
	type awsAuthRole struct {
		RoleARN  string   `yaml:"rolearn"`
		Username string   `yaml:"username"`
		Groups   []string `yaml:"groups"`
	}
	mapRoles := make([]awsAuthRole, 0)

	for _, ep := range entries {
		user := ep.Entry.Username
		if user == "" {
			user = ep.Entry.PrincipalArn
		}
		h := principalHash(ep.Entry.PrincipalArn)
		groups := append([]string(nil), ep.Entry.KubernetesGroups...)
		for _, pol := range ep.Policies {
			role := k8sRoleForPolicy(pol.PolicyArn)
			if role == "" {
				continue
			}
			bindingName := fmt.Sprintf("arena-eks-%s-%s", h, role)
			if pol.AccessScope.Type == "namespace" && len(pol.AccessScope.Namespaces) > 0 {
				for _, ns := range pol.AccessScope.Namespaces {
					nsSafe := sanitizeDNSLabel(ns)
					items = append(items, map[string]any{
						"apiVersion": "rbac.authorization.k8s.io/v1",
						"kind":       "RoleBinding",
						"metadata": map[string]any{
							"name":      bindingName + "-" + nsSafe,
							"namespace": ns,
							"labels":    map[string]string{"aws-arena.eks/managed": "true"},
						},
						"subjects": []map[string]any{{
							"kind":     "User",
							"name":     user,
							"apiGroup": "rbac.authorization.k8s.io",
						}},
						"roleRef": map[string]any{
							"kind":     "ClusterRole",
							"name":     role,
							"apiGroup": "rbac.authorization.k8s.io",
						},
					})
				}
			} else if pol.AccessScope.Type == "cluster" {
				items = append(items, map[string]any{
					"apiVersion": "rbac.authorization.k8s.io/v1",
					"kind":       "ClusterRoleBinding",
					"metadata": map[string]any{
						"name":   bindingName,
						"labels": map[string]string{"aws-arena.eks/managed": "true"},
					},
					"subjects": []map[string]any{{
						"kind":     "User",
						"name":     user,
						"apiGroup": "rbac.authorization.k8s.io",
					}},
					"roleRef": map[string]any{
						"kind":     "ClusterRole",
						"name":     role,
						"apiGroup": "rbac.authorization.k8s.io",
					},
				})
				if pol.PolicyArn == "arn:aws:eks::aws:cluster-access-policy/AmazonEKSClusterAdminPolicy" {
					groups = append(groups, "system:masters")
				}
			}
		}
		if strings.Contains(ep.Entry.PrincipalArn, ":role/") {
			if groups == nil {
				groups = []string{}
			}
			mapRoles = append(mapRoles, awsAuthRole{
				RoleARN:  ep.Entry.PrincipalArn,
				Username: user,
				Groups:   groups,
			})
		}
	}

	mapRolesYAML, _ := yaml.Marshal(mapRoles)
	items = append(items, map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata": map[string]any{
			"name":      "aws-auth",
			"namespace": "kube-system",
		},
		"data": map[string]string{
			"mapRoles": string(mapRolesYAML),
		},
	})

	// Emit Kubernetes v1.List JSON (eliminates YAML injection completely).
	payload, err := json.Marshal(map[string]any{
		"apiVersion": "v1",
		"kind":       "List",
		"items":      items,
	})
	if err != nil {
		return err
	}
	_, err = d.runCmd(ctx, nil, payload, d.kubectlBin, "--kubeconfig", kcPath, "apply", "-f", "-")
	return err
}

func (d *KindDriver) LabelNodegroup(ctx context.Context, internalKubeconfig, ngName string) error {
	if strings.TrimSpace(internalKubeconfig) == "" {
		return nil
	}
	kcPath, cleanup, err := writeTempKubeconfig(internalKubeconfig)
	if err != nil {
		return err
	}
	defer cleanup()
	_, err = d.runCmd(ctx, nil, nil, d.kubectlBin, "--kubeconfig", kcPath, "label", "nodes", "--all", "eks.amazonaws.com/nodegroup="+sanitizeDNSLabel(ngName), "--overwrite")
	return err
}

func (d *KindDriver) GetWorkloads(ctx context.Context, internalKubeconfig string) (*WorkloadsSnapshot, error) {
	kcPath, cleanup, err := writeTempKubeconfig(internalKubeconfig)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	snap := &WorkloadsSnapshot{
		Nodes:    []K8sNodeSummary{},
		Pods:     []K8sPodSummary{},
		Services: []K8sServiceSummary{},
	}
	if out, err := d.runCmd(ctx, nil, nil, d.kubectlBin, "--kubeconfig", kcPath, "get", "nodes", "-o", "json"); err == nil {
		var list struct {
			Items []struct {
				Metadata struct {
					Name   string            `json:"name"`
					Labels map[string]string `json:"labels"`
				} `json:"metadata"`
				Status struct {
					NodeInfo struct {
						KubeletVersion string `json:"kubeletVersion"`
					} `json:"nodeInfo"`
					Conditions []struct {
						Type   string `json:"type"`
						Status string `json:"status"`
					} `json:"conditions"`
				} `json:"status"`
			} `json:"items"`
		}
		if json.Unmarshal([]byte(out), &list) == nil {
			for _, it := range list.Items {
				status := "NotReady"
				for _, c := range it.Status.Conditions {
					if c.Type == "Ready" && c.Status == "True" {
						status = "Ready"
					}
				}
				var roles []string
				for k := range it.Metadata.Labels {
					if strings.HasPrefix(k, "node-role.kubernetes.io/") {
						roles = append(roles, strings.TrimPrefix(k, "node-role.kubernetes.io/"))
					}
				}
				roleStr := strings.Join(roles, ",")
				if roleStr == "" {
					roleStr = "worker"
				}
				snap.Nodes = append(snap.Nodes, K8sNodeSummary{
					Name:    it.Metadata.Name,
					Status:  status,
					Roles:   roleStr,
					Version: it.Status.NodeInfo.KubeletVersion,
				})
			}
		}
	}
	if out, err := d.runCmd(ctx, nil, nil, d.kubectlBin, "--kubeconfig", kcPath, "get", "pods", "-A", "-o", "json"); err == nil {
		var list struct {
			Items []struct {
				Metadata struct {
					Name      string `json:"name"`
					Namespace string `json:"namespace"`
				} `json:"metadata"`
				Spec struct {
					NodeName string `json:"nodeName"`
				} `json:"spec"`
				Status struct {
					Phase             string `json:"phase"`
					ContainerStatuses []struct {
						Ready bool `json:"ready"`
					} `json:"containerStatuses"`
				} `json:"status"`
			} `json:"items"`
		}
		if json.Unmarshal([]byte(out), &list) == nil {
			for _, it := range list.Items {
				ready := 0
				for _, cs := range it.Status.ContainerStatuses {
					if cs.Ready {
						ready++
					}
				}
				snap.Pods = append(snap.Pods, K8sPodSummary{
					Namespace: it.Metadata.Namespace,
					Name:      it.Metadata.Name,
					Status:    it.Status.Phase,
					Ready:     fmt.Sprintf("%d/%d", ready, len(it.Status.ContainerStatuses)),
					Node:      it.Spec.NodeName,
				})
			}
		}
	}
	if out, err := d.runCmd(ctx, nil, nil, d.kubectlBin, "--kubeconfig", kcPath, "get", "services", "-A", "-o", "json"); err == nil {
		var list struct {
			Items []struct {
				Metadata struct {
					Name      string `json:"name"`
					Namespace string `json:"namespace"`
				} `json:"metadata"`
				Spec struct {
					Type      string `json:"type"`
					ClusterIP string `json:"clusterIP"`
					Ports     []struct {
						Port     int    `json:"port"`
						Protocol string `json:"protocol"`
					} `json:"ports"`
				} `json:"spec"`
			} `json:"items"`
		}
		if json.Unmarshal([]byte(out), &list) == nil {
			for _, it := range list.Items {
				var ps []string
				for _, p := range it.Spec.Ports {
					ps = append(ps, fmt.Sprintf("%d/%s", p.Port, p.Protocol))
				}
				snap.Services = append(snap.Services, K8sServiceSummary{
					Namespace: it.Metadata.Namespace,
					Name:      it.Metadata.Name,
					Type:      it.Spec.Type,
					ClusterIP: it.Spec.ClusterIP,
					Ports:     strings.Join(ps, ","),
				})
			}
		}
	}
	return snap, nil
}

func k8sRoleForPolicy(policyARN string) string {
	switch policyARN {
	case "arn:aws:eks::aws:cluster-access-policy/AmazonEKSClusterAdminPolicy":
		return "cluster-admin"
	case "arn:aws:eks::aws:cluster-access-policy/AmazonEKSAdminPolicy":
		return "admin"
	case "arn:aws:eks::aws:cluster-access-policy/AmazonEKSEditPolicy":
		return "edit"
	case "arn:aws:eks::aws:cluster-access-policy/AmazonEKSViewPolicy":
		return "view"
	default:
		return ""
	}
}

func principalHash(arn string) string {
	sum := sha256.Sum256([]byte(arn))
	return hex.EncodeToString(sum[:8])
}

func parseKubeconfigEndpointCA(kcYAML string) (endpoint, caData string, err error) {
	var parsed struct {
		Clusters []struct {
			Cluster struct {
				Server                   string `yaml:"server"`
				CertificateAuthorityData string `yaml:"certificate-authority-data"`
			} `yaml:"cluster"`
		} `yaml:"clusters"`
	}
	if err := yaml.Unmarshal([]byte(kcYAML), &parsed); err != nil {
		return "", "", fmt.Errorf("parse kubeconfig: %w", err)
	}
	if len(parsed.Clusters) == 0 || parsed.Clusters[0].Cluster.Server == "" {
		return "", "", fmt.Errorf("kubeconfig missing cluster server endpoint")
	}
	return parsed.Clusters[0].Cluster.Server, parsed.Clusters[0].Cluster.CertificateAuthorityData, nil
}

func patchAPIServerManifest(manifest string) string {
	if strings.Contains(manifest, "--authentication-token-webhook-config-file=") {
		return manifest
	}
	lines := strings.Split(manifest, "\n")
	out := make([]string, 0, len(lines)+2)
	for _, line := range lines {
		out = append(out, line)
		if strings.TrimSpace(line) == "- kube-apiserver" {
			indent := line[:strings.Index(line, "- kube-apiserver")]
			out = append(out,
				indent+"- --authentication-token-webhook-config-file=/etc/kubernetes/pki/arena-webhook.yaml",
				indent+"- --authentication-token-webhook-version=v1",
				indent+"- --authentication-token-webhook-cache-ttl=2s",
			)
		}
	}
	return strings.Join(out, "\n")
}

func singleFileTar(name string, content []byte, mode int64) ([]byte, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{
		Name:     name,
		Mode:     mode,
		Size:     int64(len(content)),
		Typeflag: tar.TypeReg,
	}); err != nil {
		return nil, err
	}
	if _, err := tw.Write(content); err != nil {
		return nil, err
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeTempKubeconfig(kc string) (string, func(), error) {
	f, err := os.CreateTemp("", "arena-kc-*.yaml")
	if err != nil {
		return "", nil, err
	}
	name := f.Name()
	if _, err := f.WriteString(kc); err != nil {
		_ = f.Close()
		_ = os.Remove(name)
		return "", nil, err
	}
	_ = f.Close()
	return name, func() { _ = os.Remove(name) }, nil
}

// FakeDriver is an in-memory ClusterDriver for fast deterministic unit tests.
type FakeDriver struct {
	mu          sync.Mutex
	Clusters    map[string]CreateKindClusterReq
	Deleted     []string
	AppliedRBAC map[string][]AccessEntryWithPolicies
	CreateErr   error
}

func NewFakeDriver() *FakeDriver {
	return &FakeDriver{
		Clusters:    make(map[string]CreateKindClusterReq),
		AppliedRBAC: make(map[string][]AccessEntryWithPolicies),
	}
}

func (f *FakeDriver) CreateCluster(_ context.Context, req CreateKindClusterReq) (*CreatedKindCluster, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.CreateErr != nil {
		return nil, f.CreateErr
	}
	f.Clusters[req.KindName] = req
	kc := "apiVersion: v1\nclusters:\n- cluster:\n    certificate-authority-data: ZmFrZS1jYQ==\n    server: https://127.0.0.1:64431\n  name: " + req.KindName + "\n"
	return &CreatedKindCluster{
		KindName:           req.KindName,
		Endpoint:           "https://127.0.0.1:64431",
		CAData:             "ZmFrZS1jYQ==",
		HostKubeconfig:     kc,
		InternalKubeconfig: kc,
		NodeContainerIDs:   []string{req.KindName + "-control-plane"},
	}, nil
}

func (f *FakeDriver) DeleteCluster(_ context.Context, kindName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.Clusters, kindName)
	f.Deleted = append(f.Deleted, kindName)
	return nil
}

func (f *FakeDriver) ListManagedClusters(_ context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.Clusters))
	for k := range f.Clusters {
		out = append(out, k)
	}
	return out, nil
}

func (f *FakeDriver) ApplyRBAC(_ context.Context, internalKC string, entries []AccessEntryWithPolicies) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.AppliedRBAC[internalKC] = entries
	return nil
}

func (f *FakeDriver) LabelNodegroup(_ context.Context, _, _ string) error {
	return nil
}

func (f *FakeDriver) GetWorkloads(_ context.Context, _ string) (*WorkloadsSnapshot, error) {
	return &WorkloadsSnapshot{
		Nodes:    []K8sNodeSummary{{Name: "fake-control-plane", Status: "Ready", Roles: "control-plane", Version: "v1.35.0"}},
		Pods:     []K8sPodSummary{{Namespace: "kube-system", Name: "coredns-1", Status: "Running", Ready: "1/1", Node: "fake-control-plane"}},
		Services: []K8sServiceSummary{{Namespace: "default", Name: "kubernetes", Type: "ClusterIP", ClusterIP: "10.96.0.1", Ports: "443/TCP"}},
	}, nil
}

func (f *FakeDriver) GetPodLogs(_ context.Context, _, namespace, pod string, tailLines int) (string, error) {
	if len(namespace) > 253 || len(pod) > 253 || !k8sNameRe.MatchString(namespace) || !k8sNameRe.MatchString(pod) {
		return "", fmt.Errorf("invalid namespace or pod name")
	}
	return fmt.Sprintf("[fake-logs %s/%s tail=%d]\nready\n", namespace, pod, tailLines), nil
}

type tailBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.max <= 0 {
		return len(p), nil
	}
	if len(p) >= b.max {
		b.buf = append(b.buf[:0], p[len(p)-b.max:]...)
		return len(p), nil
	}
	overflow := len(b.buf) + len(p) - b.max
	if overflow > 0 {
		b.buf = append(b.buf[:0], b.buf[overflow:]...)
	}
	b.buf = append(b.buf, p...)
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}

func (d *KindDriver) GetPodLogs(ctx context.Context, internalKubeconfig, namespace, pod string, tailLines int) (string, error) {
	if len(namespace) > 253 || len(pod) > 253 || !k8sNameRe.MatchString(namespace) || !k8sNameRe.MatchString(pod) {
		return "", fmt.Errorf("invalid namespace or pod name")
	}
	if tailLines < 1 {
		tailLines = 200
	}
	if tailLines > 1000 {
		tailLines = 1000
	}
	tmp, err := os.CreateTemp("", "eks-kc-logs-*.yaml")
	if err != nil {
		return "", fmt.Errorf("failed preparing kubeconfig")
	}
	defer os.Remove(tmp.Name())
	_, _ = tmp.WriteString(internalKubeconfig)
	_ = tmp.Close()
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	bin := d.kubectlBin
	if bin == "" {
		bin = "kubectl"
	}
	cmd := exec.CommandContext(cctx, bin, "--kubeconfig", tmp.Name(), "logs", "-n", namespace, pod, fmt.Sprintf("--tail=%d", tailLines))
	tb := &tailBuffer{max: 256 * 1024}
	cmd.Stdout = tb
	cmd.Stderr = tb
	err = cmd.Run()
	out := tb.String()
	if err != nil {
		detail := strings.TrimSpace(out)
		if len(detail) > 512 {
			detail = detail[len(detail)-512:]
		}
		if detail != "" {
			return out, fmt.Errorf("kubectl logs failed: %s", detail)
		}
		return out, fmt.Errorf("kubectl logs failed: %w", err)
	}
	return out, nil
}
