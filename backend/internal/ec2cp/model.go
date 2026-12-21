package ec2cp

import "time"

type ReconcileEvent struct {
	SessionID  string
	Kind       string // vpc, subnet, rtb, igw, nat, peering, sg, nacl, vpce, instance, volume
	ResourceID string
	Timestamp  time.Time
}

type VPC struct {
	ID                 string            `json:"id"`
	AccountID          string            `json:"account_id"`
	Region             string            `json:"region"`
	CidrBlock          string            `json:"cidr_block"`
	State              string            `json:"state"`
	EnableDnsSupport   *bool             `json:"enable_dns_support,omitempty"`
	EnableDnsHostnames *bool             `json:"enable_dns_hostnames,omitempty"`
	Tags               map[string]string `json:"tags,omitempty"`
}

type Subnet struct {
	ID                  string            `json:"id"`
	VpcID               string            `json:"vpc_id"`
	AccountID           string            `json:"account_id"`
	Region              string            `json:"region"`
	CidrBlock           string            `json:"cidr_block"`
	AvailabilityZone    string            `json:"availability_zone"`
	MapPublicIPOnLaunch bool              `json:"map_public_ip_on_launch"`
	RouterIP            string            `json:"router_ip"` // .1
	DNSIP               string            `json:"dns_ip"`    // .2
	Tags                map[string]string `json:"tags,omitempty"`
}

type InternetGateway struct {
	ID        string            `json:"id"`
	VpcID     string            `json:"vpc_id"`
	AccountID string            `json:"account_id"`
	Region    string            `json:"region"`
	Tags      map[string]string `json:"tags,omitempty"`
}

type ElasticIP struct {
	AllocationID  string            `json:"allocation_id"`
	AssociationID string            `json:"association_id,omitempty"`
	PublicIP      string            `json:"public_ip"`
	AccountID     string            `json:"account_id"`
	Region        string            `json:"region"`
	InstanceID    string            `json:"instance_id,omitempty"`
	Tags          map[string]string `json:"tags,omitempty"`
}

type NatGateway struct {
	ID           string            `json:"id"`
	AccountID    string            `json:"account_id,omitempty"`
	Region       string            `json:"region,omitempty"`
	VpcID        string            `json:"vpc_id"`
	SubnetID     string            `json:"subnet_id"`
	AllocationID string            `json:"allocation_id,omitempty"`
	PrivateIP    string            `json:"private_ip"`
	State        string            `json:"state"`
	Tags         map[string]string `json:"tags,omitempty"`
}

type Route struct {
	DestinationCidrBlock   string `json:"destination_cidr_block"`
	DestinationPrefixList  string `json:"destination_prefix_list,omitempty"`
	GatewayID              string `json:"gateway_id,omitempty"`
	NatGatewayID           string `json:"nat_gateway_id,omitempty"`
	VpcPeeringConnectionID string `json:"vpc_peering_connection_id,omitempty"`
	VpcEndpointID          string `json:"vpc_endpoint_id,omitempty"`
	TransitGatewayID       string `json:"transit_gateway_id,omitempty"`
}

type RouteTable struct {
	ID                string            `json:"id"`
	VpcID             string            `json:"vpc_id"`
	AccountID         string            `json:"account_id"`
	Region            string            `json:"region"`
	Routes            []Route           `json:"routes"`
	SubnetIDs         []string          `json:"subnet_ids,omitempty"`
	PropagatingVgwIDs []string          `json:"propagating_vgw_ids,omitempty"`
	IsMain            bool              `json:"is_main"`
	Tags              map[string]string `json:"tags,omitempty"`
}

type VpcPeering struct {
	ID             string            `json:"id"`
	AccountID      string            `json:"account_id,omitempty"`
	Region         string            `json:"region,omitempty"`
	RequesterVpcID string            `json:"requester_vpc_id"`
	AccepterVpcID  string            `json:"accepter_vpc_id"`
	Status         string            `json:"status"` // pending-acceptance, active
	Tags           map[string]string `json:"tags,omitempty"`
}

type SGRule struct {
	Protocol              string `json:"protocol"` // tcp, udp, icmp, -1
	FromPort              int    `json:"from_port"`
	ToPort                int    `json:"to_port"`
	CidrIP                string `json:"cidr_ip,omitempty"`
	SourceSecurityGroupID string `json:"source_security_group_id,omitempty"`
}

type SecurityGroup struct {
	ID          string            `json:"id"`
	VpcID       string            `json:"vpc_id"`
	AccountID   string            `json:"account_id"`
	Region      string            `json:"region"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Ingress     []SGRule          `json:"ingress"`
	Egress      []SGRule          `json:"egress"`
	Tags        map[string]string `json:"tags,omitempty"`
}

type NACLEntry struct {
	RuleNumber int    `json:"rule_number"`
	Protocol   string `json:"protocol"` // -1, 6 (tcp), 17 (udp), 1 (icmp)
	Action     string `json:"action"`   // allow, deny
	Egress     bool   `json:"egress"`
	CidrBlock  string `json:"cidr_block"`
	FromPort   int    `json:"from_port"`
	ToPort     int    `json:"to_port"`
}

type NetworkAcl struct {
	ID        string            `json:"id"`
	VpcID     string            `json:"vpc_id"`
	AccountID string            `json:"account_id"`
	Region    string            `json:"region"`
	Entries   []NACLEntry       `json:"entries"`
	SubnetIDs []string          `json:"subnet_ids,omitempty"`
	IsDefault bool              `json:"is_default"`
	Tags      map[string]string `json:"tags,omitempty"`
}

type VpcEndpoint struct {
	ID                string            `json:"id"`
	VpcID             string            `json:"vpc_id"`
	AccountID         string            `json:"account_id"`
	Region            string            `json:"region"`
	ServiceName       string            `json:"service_name"` // com.amazonaws.us-east-1.s3 / kms / sts
	Type              string            `json:"type"`         // Gateway | Interface
	SubnetIDs         []string          `json:"subnet_ids,omitempty"`
	RouteTableIDs     []string          `json:"route_table_ids,omitempty"`
	SecurityGroupIDs  []string          `json:"security_group_ids,omitempty"`
	PrivateDNSEnabled bool              `json:"private_dns_enabled"`
	ENIIP             string            `json:"eni_ip,omitempty"`
	PolicyDocument    string            `json:"policy_document,omitempty"`
	State             string            `json:"state"`
	Tags              map[string]string `json:"tags,omitempty"`
}

type Instance struct {
	ID                    string            `json:"id"`
	AccountID             string            `json:"account_id"`
	Region                string            `json:"region"`
	VpcID                 string            `json:"vpc_id"`
	SubnetID              string            `json:"subnet_id"`
	AvailabilityZone      string            `json:"availability_zone"`
	ImageID               string            `json:"image_id"`
	InstanceType          string            `json:"instance_type"`
	KeyName               string            `json:"key_name,omitempty"`
	PrivateIP             string            `json:"private_ip"`
	PublicIP              string            `json:"public_ip,omitempty"`
	SecurityGroupIDs      []string          `json:"security_group_ids"`
	IamInstanceProfileARN string            `json:"iam_instance_profile_arn,omitempty"`
	UserData              string            `json:"user_data,omitempty"` // base64
	HttpTokens            string            `json:"http_tokens"`         // required | optional
	DisableApiTermination bool              `json:"disable_api_termination,omitempty"`
	State                 string            `json:"state"`               // running, stopped, terminated
	ContainerID           string            `json:"container_id,omitempty"`
	LaunchTime            string            `json:"launch_time,omitempty"`
	Tags                  map[string]string `json:"tags,omitempty"`
}

type Volume struct {
	ID                  string            `json:"id"`
	AccountID           string            `json:"account_id"`
	Region              string            `json:"region"`
	AvailabilityZone    string            `json:"availability_zone"`
	SizeGB              int               `json:"size_gb"`
	VolumeType          string            `json:"volume_type,omitempty"`
	Iops                int               `json:"iops,omitempty"`
	Encrypted           bool              `json:"encrypted"`
	KmsKeyID            string            `json:"kms_key_id,omitempty"`
	SnapshotID          string            `json:"snapshot_id,omitempty"`
	DeleteOnTermination bool              `json:"delete_on_termination,omitempty"`
	State               string            `json:"state"` // available, in-use
	InstanceID          string            `json:"instance_id,omitempty"`
	Device              string            `json:"device,omitempty"`
	Tags                map[string]string `json:"tags,omitempty"`
}

type BlockDeviceMapping struct {
	DeviceName          string `json:"device_name"`
	VolumeSize          int    `json:"volume_size,omitempty"`
	VolumeType          string `json:"volume_type,omitempty"`
	Iops                int    `json:"iops,omitempty"`
	SnapshotID          string `json:"snapshot_id,omitempty"`
	Encrypted           bool   `json:"encrypted,omitempty"`
	KmsKeyID            string `json:"kms_key_id,omitempty"`
	DeleteOnTermination bool   `json:"delete_on_termination,omitempty"`
}

type Snapshot struct {
	ID          string            `json:"id"`
	VolumeID    string            `json:"volume_id"`
	AccountID   string            `json:"account_id"`
	Region      string            `json:"region"`
	SizeGB      int               `json:"size_gb"`
	Encrypted   bool              `json:"encrypted"`
	KmsKeyID    string            `json:"kms_key_id,omitempty"`
	Description string            `json:"description,omitempty"`
	State       string            `json:"state"`
	Tags        map[string]string `json:"tags,omitempty"`
}

type KeyPair struct {
	ID          string            `json:"id"`
	AccountID   string            `json:"account_id"`
	Region      string            `json:"region"`
	Name        string            `json:"name"`
	KeyType     string            `json:"key_type"` // rsa | ed25519
	Fingerprint string            `json:"fingerprint"`
	PublicKey   string            `json:"public_key,omitempty"`
	CreatedAt   string            `json:"created_at"`
	Tags        map[string]string `json:"tags,omitempty"`
}

type Image struct {
	ID               string            `json:"id"`
	AccountID        string            `json:"account_id"`
	Region           string            `json:"region"`
	Name             string            `json:"name"`
	Description      string            `json:"description,omitempty"`
	State            string            `json:"state"`
	Architecture     string            `json:"architecture"`
	OwnerID          string            `json:"owner_id"`
	RootSnapshotID   string            `json:"root_snapshot_id,omitempty"`
	DockerImage      string            `json:"docker_image,omitempty"`
	SourceInstanceID string            `json:"source_instance_id,omitempty"`
	BuiltIn          bool              `json:"built_in,omitempty"`
	CreatedAt        string            `json:"created_at"`
	Tags             map[string]string `json:"tags,omitempty"`
}

type FlowLog struct {
	ID                 string            `json:"id"`
	AccountID          string            `json:"account_id"`
	Region             string            `json:"region"`
	ResourceID         string            `json:"resource_id"`
	ResourceType       string            `json:"resource_type"` // VPC | Subnet
	TrafficType        string            `json:"traffic_type"`  // ACCEPT | REJECT | ALL
	LogDestinationType string            `json:"log_destination_type"`
	LogGroupName       string            `json:"log_group_name,omitempty"`
	LogDestination     string            `json:"log_destination,omitempty"`
	Status             string            `json:"status"`
	CreatedAt          string            `json:"created_at"`
	Tags               map[string]string `json:"tags,omitempty"`
}

type LaunchTemplateVersion struct {
	VersionNumber       int64                `json:"version_number"`
	VersionDescription  string               `json:"version_description,omitempty"`
	ImageID             string               `json:"image_id,omitempty"`
	InstanceType        string               `json:"instance_type,omitempty"`
	KeyName             string               `json:"key_name,omitempty"`
	SecurityGroupIDs    []string             `json:"security_group_ids,omitempty"`
	UserData            string               `json:"user_data,omitempty"`
	IamInstanceProfile  string               `json:"iam_instance_profile,omitempty"`
	BlockDeviceMappings []BlockDeviceMapping `json:"block_device_mappings,omitempty"`
	Tags                map[string]string    `json:"tags,omitempty"`
	CreatedAt           string               `json:"created_at"`
}

type LaunchTemplate struct {
	ID                   string                  `json:"id"`
	Name                 string                  `json:"name"`
	AccountID            string                  `json:"account_id"`
	Region               string                  `json:"region"`
	DefaultVersionNumber int64                   `json:"default_version_number"`
	LatestVersionNumber  int64                   `json:"latest_version_number"`
	Versions             []LaunchTemplateVersion `json:"versions"`
	CreatedAt            string                  `json:"created_at"`
	Tags                 map[string]string       `json:"tags,omitempty"`
}

type TransitGateway struct {
	ID                             string            `json:"id"`
	AccountID                      string            `json:"account_id"`
	Region                         string            `json:"region"`
	Description                    string            `json:"description,omitempty"`
	AmazonSideAsn                  int64             `json:"amazon_side_asn"`
	State                          string            `json:"state"`
	AutoAcceptSharedAttachments    string            `json:"auto_accept_shared_attachments"`
	DefaultRouteTableAssociation   string            `json:"default_route_table_association"`
	DefaultRouteTablePropagation   string            `json:"default_route_table_propagation"`
	AssociationDefaultRouteTableID string            `json:"association_default_route_table_id,omitempty"`
	PropagationDefaultRouteTableID string            `json:"propagation_default_route_table_id,omitempty"`
	Tags                           map[string]string `json:"tags,omitempty"`
	CreatedAt                      string            `json:"created_at"`
}

type TransitGatewayVpcAttachment struct {
	ID                      string            `json:"id"`
	TransitGatewayID        string            `json:"transit_gateway_id"`
	VpcID                   string            `json:"vpc_id"`
	SubnetIDs               []string          `json:"subnet_ids,omitempty"`
	AccountID               string            `json:"account_id"`
	Region                  string            `json:"region"`
	State                   string            `json:"state"`
	AssociationRouteTableID string            `json:"association_route_table_id,omitempty"`
	Tags                    map[string]string `json:"tags,omitempty"`
	CreatedAt               string            `json:"created_at"`
}

type TransitGatewayPeeringAttachment struct {
	ID                     string            `json:"id"`
	RequesterTGWID         string            `json:"requester_tgw_id"`
	RequesterOwnerID       string            `json:"requester_owner_id"`
	RequesterRegion        string            `json:"requester_region"`
	AccepterTGWID          string            `json:"accepter_tgw_id"`
	AccepterOwnerID        string            `json:"accepter_owner_id"`
	AccepterRegion         string            `json:"accepter_region"`
	State                  string            `json:"state"` // pendingAcceptance | available | rejected | deleted
	Tags                   map[string]string `json:"tags,omitempty"`
	CreatedAt              string            `json:"created_at"`
}

type TransitGatewayRoute struct {
	DestinationCidrBlock string `json:"destination_cidr_block"`
	AttachmentID         string `json:"attachment_id,omitempty"`
	Type                 string `json:"type"`  // static | propagated
	State                string `json:"state"` // active | blackhole
}

type TransitGatewayRouteTable struct {
	ID                           string                `json:"id"`
	TransitGatewayID             string                `json:"transit_gateway_id"`
	AccountID                    string                `json:"account_id"`
	Region                       string                `json:"region"`
	DefaultAssociationRouteTable bool                  `json:"default_association_route_table"`
	DefaultPropagationRouteTable bool                  `json:"default_propagation_route_table"`
	State                        string                `json:"state"`
	AssociatedAttachmentIDs      []string              `json:"associated_attachment_ids,omitempty"`
	PropagatedAttachmentIDs      []string              `json:"propagated_attachment_ids,omitempty"`
	StaticRoutes                 []TransitGatewayRoute `json:"static_routes,omitempty"`
	Tags                         map[string]string     `json:"tags,omitempty"`
	CreatedAt                    string                `json:"created_at"`
}
