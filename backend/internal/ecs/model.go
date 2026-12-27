package ecs

type CapacityProviderStrategyItem struct {
	CapacityProvider string `json:"capacityProvider"`
	Weight           int    `json:"weight,omitempty"`
	Base             int    `json:"base,omitempty"`
}

type CapacityProvider struct {
	CapacityProviderArn string `json:"capacityProviderArn"`
	Name                string `json:"name"`
	Status              string `json:"status"`
	UpdateStatus        string `json:"updateStatus,omitempty"`
	Tags                []Tag  `json:"tags,omitempty"`
	AccountID           string `json:"-"`
	Region              string `json:"-"`
}

type Cluster struct {
	ClusterArn                        string                         `json:"clusterArn"`
	ClusterName                       string                         `json:"clusterName"`
	Status                            string                         `json:"status"`
	RegisteredContainerInstancesCount int                            `json:"registeredContainerInstancesCount"`
	RunningTasksCount                 int                            `json:"runningTasksCount"`
	PendingTasksCount                 int                            `json:"pendingTasksCount"`
	ActiveServicesCount               int                            `json:"activeServicesCount"`
	CapacityProviders                 []string                       `json:"capacityProviders,omitempty"`
	DefaultCapacityProviderStrategy   []CapacityProviderStrategyItem `json:"defaultCapacityProviderStrategy,omitempty"`
	Tags                              []Tag                          `json:"tags,omitempty"`
	AccountID                         string                         `json:"-"`
	Region                            string                         `json:"-"`
}

type Tag struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type ServiceEvent struct {
	ID        string  `json:"id"`
	CreatedAt float64 `json:"createdAt"`
	Message   string  `json:"message"`
}

type KeyValuePair struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type Secret struct {
	Name      string `json:"name"`
	ValueFrom string `json:"valueFrom"`
}

type PortMapping struct {
	ContainerPort int    `json:"containerPort"`
	HostPort      int    `json:"hostPort,omitempty"`
	Protocol      string `json:"protocol,omitempty"`
}

type LogConfiguration struct {
	LogDriver string            `json:"logDriver"`
	Options   map[string]string `json:"options,omitempty"`
}

type MountPoint struct {
	SourceVolume  string `json:"sourceVolume"`
	ContainerPath string `json:"containerPath"`
	ReadOnly      bool   `json:"readOnly,omitempty"`
}

type EFSAuthorizationConfig struct {
	AccessPointId string `json:"accessPointId,omitempty"`
	Iam           string `json:"iam,omitempty"`
}

type EFSVolumeConfiguration struct {
	FileSystemId          string                  `json:"fileSystemId"`
	RootDirectory         string                  `json:"rootDirectory,omitempty"`
	TransitEncryption     string                  `json:"transitEncryption,omitempty"`
	TransitEncryptionPort int                     `json:"transitEncryptionPort,omitempty"`
	AuthorizationConfig   *EFSAuthorizationConfig `json:"authorizationConfig,omitempty"`
}

type Volume struct {
	Name                   string                  `json:"name"`
	EFSVolumeConfiguration *EFSVolumeConfiguration `json:"efsVolumeConfiguration,omitempty"`
}

type ContainerDefinition struct {
	Name             string                `json:"name"`
	Image            string                `json:"image"`
	Cpu              int                   `json:"cpu,omitempty"`
	Memory           int                   `json:"memory,omitempty"`
	Essential        *bool                 `json:"essential,omitempty"`
	Command          []string              `json:"command,omitempty"`
	EntryPoint       []string              `json:"entryPoint,omitempty"`
	Environment      []KeyValuePair        `json:"environment,omitempty"`
	Secrets          []Secret              `json:"secrets,omitempty"`
	MountPoints      []MountPoint          `json:"mountPoints,omitempty"`
	PortMappings     []PortMapping         `json:"portMappings,omitempty"`
	DependsOn        []ContainerDependency `json:"dependsOn,omitempty"`
	LogConfiguration *LogConfiguration     `json:"logConfiguration,omitempty"`
}

type TaskDefinition struct {
	TaskDefinitionArn       string                `json:"taskDefinitionArn"`
	Family                  string                `json:"family"`
	Revision                int                   `json:"revision"`
	Status                  string                `json:"status"`
	NetworkMode             string                `json:"networkMode"`
	RequiresCompatibilities []string              `json:"requiresCompatibilities,omitempty"`
	Cpu                     string                `json:"cpu,omitempty"`
	Memory                  string                `json:"memory,omitempty"`
	TaskRoleArn             string                `json:"taskRoleArn,omitempty"`
	ExecutionRoleArn        string                `json:"executionRoleArn,omitempty"`
	Volumes                 []Volume              `json:"volumes,omitempty"`
	ContainerDefinitions    []ContainerDefinition `json:"containerDefinitions"`
	Tags                    []Tag                 `json:"tags,omitempty"`
	AccountID               string                `json:"-"`
	Region                  string                `json:"-"`
}

type AwsvpcConfiguration struct {
	Subnets        []string `json:"subnets"`
	SecurityGroups []string `json:"securityGroups,omitempty"`
	AssignPublicIp string   `json:"assignPublicIp,omitempty"`
}

type NetworkConfiguration struct {
	AwsvpcConfiguration *AwsvpcConfiguration `json:"awsvpcConfiguration,omitempty"`
}

type LoadBalancerConfig struct {
	TargetGroupArn string `json:"targetGroupArn,omitempty"`
	ContainerName  string `json:"containerName,omitempty"`
	ContainerPort  int    `json:"containerPort,omitempty"`
}

type ServiceRegistry struct {
	RegistryArn   string `json:"registryArn,omitempty"`
	Port          int    `json:"port,omitempty"`
	ContainerName string `json:"containerName,omitempty"`
	ContainerPort int    `json:"containerPort,omitempty"`
}

type ServiceDef struct {
	ServiceArn           string               `json:"serviceArn"`
	ServiceName          string               `json:"serviceName"`
	ClusterArn           string               `json:"clusterArn"`
	TaskDefinition       string               `json:"taskDefinition"`
	DesiredCount         int                  `json:"desiredCount"`
	RunningCount         int                  `json:"runningCount"`
	PendingCount         int                  `json:"pendingCount"`
	LaunchType           string               `json:"launchType"`
	Status               string               `json:"status"`
	NetworkConfiguration NetworkConfiguration `json:"networkConfiguration"`
	LoadBalancers        []LoadBalancerConfig `json:"loadBalancers,omitempty"`
	ServiceRegistries    []ServiceRegistry    `json:"serviceRegistries,omitempty"`
	EnableExecuteCommand bool                 `json:"enableExecuteCommand,omitempty"`
	Events               []ServiceEvent       `json:"events,omitempty"`
	Tags                 []Tag                `json:"tags,omitempty"`
	CreatedAt            float64              `json:"createdAt"`
	AccountID            string               `json:"-"`
	Region               string               `json:"-"`
}

type NetworkInterface struct {
	AttachmentId       string `json:"attachmentId,omitempty"`
	PrivateIpv4Address string `json:"privateIpv4Address,omitempty"`
	PublicIpv4Address  string `json:"publicIpv4Address,omitempty"`
}

type TaskAttachment struct {
	ID      string         `json:"id"`
	Type    string         `json:"type"`
	Status  string         `json:"status"`
	Details []KeyValuePair `json:"details,omitempty"`
}

type TaskContainer struct {
	ContainerArn      string             `json:"containerArn"`
	TaskArn           string             `json:"taskArn"`
	Name              string             `json:"name"`
	Image             string             `json:"image"`
	LastStatus        string             `json:"lastStatus"`
	ExitCode          *int               `json:"exitCode,omitempty"`
	NetworkInterfaces []NetworkInterface `json:"networkInterfaces,omitempty"`
}

type Task struct {
	TaskArn              string           `json:"taskArn"`
	ClusterArn           string           `json:"clusterArn"`
	TaskDefinitionArn    string           `json:"taskDefinitionArn"`
	Group                string           `json:"group,omitempty"`
	LaunchType           string           `json:"launchType"`
	LastStatus           string           `json:"lastStatus"`
	DesiredStatus        string           `json:"desiredStatus"`
	StoppedReason        string           `json:"stoppedReason,omitempty"`
	EnableExecuteCommand bool             `json:"enableExecuteCommand,omitempty"`
	AvailabilityZone     string           `json:"availabilityZone,omitempty"`
	Attachments          []TaskAttachment `json:"attachments,omitempty"`
	Tags                 []Tag            `json:"tags,omitempty"`
	Containers           []TaskContainer  `json:"containers"`
	CreatedAt            float64          `json:"createdAt"`
	StartedAt            float64          `json:"startedAt,omitempty"`
	StoppedAt            float64          `json:"stoppedAt,omitempty"`
	// Internal metadata stored in SQLite (not serialized to AWS JSON).
	AccountID        string   `json:"-"`
	Region           string   `json:"-"`
	ContainerIDs     []string `json:"-"`
	PrivateIP        string   `json:"-"`
	PublicIP         string   `json:"-"`
	SubnetID         string   `json:"-"`
	VpcID            string   `json:"-"`
	SecurityGroupIDs []string `json:"-"`
	ServiceName      string   `json:"-"`
	LogGroup         string   `json:"-"`
	LogStream        string   `json:"-"`
	CredToken        string   `json:"-"`
	MetaToken        string   `json:"-"`
	TaskRoleArn      string   `json:"-"`
}

// persistedTask wraps Task with its internal runtime fields for SQLite round-tripping.
type persistedTask struct {
	Task
	InternalAccountID        string   `json:"_account_id"`
	InternalRegion           string   `json:"_region"`
	InternalContainerIDs     []string `json:"_container_ids,omitempty"`
	InternalPrivateIP        string   `json:"_private_ip,omitempty"`
	InternalPublicIP         string   `json:"_public_ip,omitempty"`
	InternalSubnetID         string   `json:"_subnet_id,omitempty"`
	InternalVpcID            string   `json:"_vpc_id,omitempty"`
	InternalSecurityGroupIDs []string `json:"_security_group_ids,omitempty"`
	InternalServiceName      string   `json:"_service_name,omitempty"`
	InternalLogGroup         string   `json:"_log_group,omitempty"`
	InternalLogStream        string   `json:"_log_stream,omitempty"`
	InternalCredToken        string   `json:"_cred_token,omitempty"`
	InternalMetaToken        string   `json:"_meta_token,omitempty"`
	InternalTaskRoleArn      string   `json:"_task_role_arn,omitempty"`
}

func (p persistedTask) toTask() Task {
	t := p.Task
	t.AccountID = p.InternalAccountID
	t.Region = p.InternalRegion
	t.ContainerIDs = p.InternalContainerIDs
	t.PrivateIP = p.InternalPrivateIP
	t.PublicIP = p.InternalPublicIP
	t.SubnetID = p.InternalSubnetID
	t.VpcID = p.InternalVpcID
	t.SecurityGroupIDs = p.InternalSecurityGroupIDs
	t.ServiceName = p.InternalServiceName
	t.LogGroup = p.InternalLogGroup
	t.LogStream = p.InternalLogStream
	t.CredToken = p.InternalCredToken
	t.MetaToken = p.InternalMetaToken
	t.TaskRoleArn = p.InternalTaskRoleArn
	return t
}

func fromTask(t Task) persistedTask {
	return persistedTask{
		Task:                     t,
		InternalAccountID:        t.AccountID,
		InternalRegion:           t.Region,
		InternalContainerIDs:     t.ContainerIDs,
		InternalPrivateIP:        t.PrivateIP,
		InternalPublicIP:         t.PublicIP,
		InternalSubnetID:         t.SubnetID,
		InternalVpcID:            t.VpcID,
		InternalSecurityGroupIDs: t.SecurityGroupIDs,
		InternalServiceName:      t.ServiceName,
		InternalLogGroup:         t.LogGroup,
		InternalLogStream:        t.LogStream,
		InternalCredToken:        t.CredToken,
		InternalMetaToken:        t.MetaToken,
		InternalTaskRoleArn:      t.TaskRoleArn,
	}
}
