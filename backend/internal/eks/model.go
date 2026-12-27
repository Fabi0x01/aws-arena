package eks

type ResourcesVpcConfig struct {
	SubnetIds              []string `json:"subnetIds,omitempty"`
	SecurityGroupIds       []string `json:"securityGroupIds,omitempty"`
	ClusterSecurityGroupId string   `json:"clusterSecurityGroupId,omitempty"`
	VpcId                  string   `json:"vpcId,omitempty"`
	EndpointPublicAccess   bool     `json:"endpointPublicAccess"`
	EndpointPrivateAccess  bool     `json:"endpointPrivateAccess"`
}

type CertificateAuthority struct {
	Data string `json:"data"`
}

type OIDCIdentity struct {
	Issuer string `json:"issuer"`
}

type ClusterIdentity struct {
	OIDC OIDCIdentity `json:"oidc"`
}

type AccessConfig struct {
	AuthenticationMode                      string `json:"authenticationMode,omitempty"`
	BootstrapClusterCreatorAdminPermissions *bool  `json:"bootstrapClusterCreatorAdminPermissions,omitempty"`
}

type Cluster struct {
	Name                 string               `json:"name"`
	Arn                  string               `json:"arn"`
	CreatedAt            float64              `json:"createdAt"`
	Version              string               `json:"version"`
	Endpoint             string               `json:"endpoint"`
	RoleArn              string               `json:"roleArn"`
	ResourcesVpcConfig   ResourcesVpcConfig   `json:"resourcesVpcConfig"`
	Status               string               `json:"status"`
	CertificateAuthority CertificateAuthority `json:"certificateAuthority"`
	Identity             ClusterIdentity      `json:"identity"`
	AccessConfig         AccessConfig         `json:"accessConfig"`
	Tags                 map[string]string    `json:"tags,omitempty"`
	// Internal fields excluded from AWS API JSON responses.
	AccountID          string   `json:"-"`
	Region             string   `json:"-"`
	KindClusterName    string   `json:"-"`
	WebhookSecret      string   `json:"-"`
	InternalKubeconfig string   `json:"-"`
	HostKubeconfig     string   `json:"-"`
	NodeContainerIDs   []string `json:"-"`
	NodeVPCIPs         []string `json:"-"`
}

type persistedCluster struct {
	Cluster
	InternalAccountID        string   `json:"_account_id"`
	InternalRegion           string   `json:"_region"`
	InternalKindClusterName  string   `json:"_kind_cluster_name"`
	InternalWebhookSecret    string   `json:"_webhook_secret,omitempty"`
	InternalKubeconfig       string   `json:"_internal_kubeconfig"`
	InternalHostKubeconfig   string   `json:"_host_kubeconfig"`
	InternalNodeContainerIDs []string `json:"_node_container_ids,omitempty"`
	InternalNodeVPCIPs       []string `json:"_node_vpc_ips,omitempty"`
}

func (p persistedCluster) toCluster() Cluster {
	c := p.Cluster
	c.AccountID = p.InternalAccountID
	c.Region = p.InternalRegion
	c.KindClusterName = p.InternalKindClusterName
	c.WebhookSecret = p.InternalWebhookSecret
	c.InternalKubeconfig = p.InternalKubeconfig
	c.HostKubeconfig = p.InternalHostKubeconfig
	c.NodeContainerIDs = p.InternalNodeContainerIDs
	c.NodeVPCIPs = p.InternalNodeVPCIPs
	return c
}

func fromCluster(c Cluster) persistedCluster {
	return persistedCluster{
		Cluster:                  c,
		InternalAccountID:        c.AccountID,
		InternalRegion:           c.Region,
		InternalKindClusterName:  c.KindClusterName,
		InternalWebhookSecret:    c.WebhookSecret,
		InternalKubeconfig:       c.InternalKubeconfig,
		InternalHostKubeconfig:   c.HostKubeconfig,
		InternalNodeContainerIDs: c.NodeContainerIDs,
		InternalNodeVPCIPs:       c.NodeVPCIPs,
	}
}

type ScalingConfig struct {
	MinSize     int `json:"minSize"`
	MaxSize     int `json:"maxSize"`
	DesiredSize int `json:"desiredSize"`
}

type Nodegroup struct {
	NodegroupName string            `json:"nodegroupName"`
	NodegroupArn  string            `json:"nodegroupArn"`
	ClusterName   string            `json:"clusterName"`
	Version       string            `json:"version"`
	Status        string            `json:"status"`
	ScalingConfig ScalingConfig     `json:"scalingConfig"`
	InstanceTypes []string          `json:"instanceTypes,omitempty"`
	Subnets       []string          `json:"subnets,omitempty"`
	NodeRole      string            `json:"nodeRole"`
	Tags          map[string]string `json:"tags,omitempty"`
	CreatedAt     float64           `json:"createdAt"`
	AccountID     string            `json:"-"`
	Region        string            `json:"-"`
}

type AccessEntry struct {
	ClusterName      string   `json:"clusterName"`
	PrincipalArn     string   `json:"principalArn"`
	KubernetesGroups []string `json:"kubernetesGroups,omitempty"`
	AccessEntryArn   string   `json:"accessEntryArn"`
	Username         string   `json:"username"`
	Type             string   `json:"type"`
	CreatedAt        float64  `json:"createdAt"`
	ModifiedAt       float64  `json:"modifiedAt"`
	AccountID        string   `json:"-"`
	Region           string   `json:"-"`
}

type AccessScope struct {
	Type       string   `json:"type"` // cluster | namespace
	Namespaces []string `json:"namespaces,omitempty"`
}

type AssociatedAccessPolicy struct {
	PolicyArn    string      `json:"policyArn"`
	AccessScope  AccessScope `json:"accessScope"`
	AssociatedAt float64     `json:"associatedAt"`
	ModifiedAt   float64     `json:"modifiedAt"`
	ClusterName  string      `json:"clusterName,omitempty"`
	PrincipalArn string      `json:"principalArn,omitempty"`
	AccountID    string      `json:"-"`
	Region       string      `json:"-"`
}

type AccessEntryWithPolicies struct {
	Entry    AccessEntry              `json:"entry"`
	Policies []AssociatedAccessPolicy `json:"policies"`
}

type K8sNodeSummary struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Roles   string `json:"roles"`
	Version string `json:"version"`
}

type K8sPodSummary struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	Ready     string `json:"ready"`
	Node      string `json:"node"`
}

type K8sServiceSummary struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Type      string `json:"type"`
	ClusterIP string `json:"cluster_ip"`
	Ports     string `json:"ports"`
}

type Addon struct {
	AddonName             string            `json:"addonName"`
	ClusterName           string            `json:"clusterName"`
	AddonVersion          string            `json:"addonVersion"`
	Status                string            `json:"status"`
	AddonArn              string            `json:"addonArn"`
	ServiceAccountRoleArn string            `json:"serviceAccountRoleArn,omitempty"`
	ConfigurationValues   string            `json:"configurationValues,omitempty"`
	Tags                  map[string]string `json:"tags,omitempty"`
	CreatedAt             float64           `json:"createdAt"`
	ModifiedAt            float64           `json:"modifiedAt"`
	AccountID             string            `json:"-"`
	Region                string            `json:"-"`
}

type FargateSelector struct {
	Namespace string            `json:"namespace"`
	Labels    map[string]string `json:"labels,omitempty"`
}

type FargateProfile struct {
	FargateProfileName  string            `json:"fargateProfileName"`
	FargateProfileArn   string            `json:"fargateProfileArn"`
	ClusterName         string            `json:"clusterName"`
	PodExecutionRoleArn string            `json:"podExecutionRoleArn"`
	Subnets             []string          `json:"subnets,omitempty"`
	Selectors           []FargateSelector `json:"selectors,omitempty"`
	Status              string            `json:"status"`
	CreatedAt           float64           `json:"createdAt"`
	Tags                map[string]string `json:"tags,omitempty"`
	AccountID           string            `json:"-"`
	Region              string            `json:"-"`
}

type PodIdentityAssociation struct {
	AssociationArn string            `json:"associationArn"`
	AssociationId  string            `json:"associationId"`
	ClusterName    string            `json:"clusterName"`
	Namespace      string            `json:"namespace"`
	ServiceAccount string            `json:"serviceAccount"`
	RoleArn        string            `json:"roleArn"`
	CreatedAt      float64           `json:"createdAt"`
	ModifiedAt     float64           `json:"modifiedAt"`
	Tags           map[string]string `json:"tags,omitempty"`
	AccountID      string            `json:"-"`
	Region         string            `json:"-"`
}

type WorkloadsSnapshot struct {
	Nodes    []K8sNodeSummary    `json:"nodes"`
	Pods     []K8sPodSummary     `json:"pods"`
	Services []K8sServiceSummary `json:"services"`
}
