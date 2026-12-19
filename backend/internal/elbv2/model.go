package elbv2

type LoadBalancer struct {
	ARN              string   `json:"arn"`
	Name             string   `json:"name"`
	AccountID        string   `json:"account_id"`
	Region           string   `json:"region"`
	Type             string   `json:"type"`   // application | network
	Scheme           string   `json:"scheme"` // internet-facing | internal
	DNSName          string   `json:"dns_name"`
	VpcID            string   `json:"vpc_id"`
	SubnetIDs        []string          `json:"subnet_ids"`
	SecurityGroupIDs []string          `json:"security_group_ids"`
	State            string            `json:"state"`
	CreatedTime      string            `json:"created_time"`
	Attributes       map[string]string `json:"attributes,omitempty"`
	Tags             map[string]string `json:"tags,omitempty"`
}

type Target struct {
	ID   string `json:"id"`
	Port int    `json:"port"`
}

type TargetGroup struct {
	ARN                string   `json:"arn"`
	Name               string   `json:"name"`
	AccountID          string   `json:"account_id"`
	Region             string   `json:"region"`
	Protocol           string   `json:"protocol"`
	Port               int      `json:"port"`
	VpcID              string   `json:"vpc_id"`
	TargetType         string   `json:"target_type,omitempty"` // instance | ip
	HealthCheckPath            string            `json:"health_check_path"`
	HealthCheckPort            int               `json:"health_check_port"`
	HealthCheckIntervalSeconds int               `json:"health_check_interval_seconds,omitempty"`
	HealthCheckTimeoutSeconds  int               `json:"health_check_timeout_seconds,omitempty"`
	HealthyThresholdCount      int               `json:"healthy_threshold_count,omitempty"`
	UnhealthyThresholdCount    int               `json:"unhealthy_threshold_count,omitempty"`
	MatcherHTTPCode            string            `json:"matcher_http_code,omitempty"`
	Targets                    []Target          `json:"targets,omitempty"`
	Attributes                 map[string]string `json:"attributes,omitempty"`
	Tags                       map[string]string `json:"tags,omitempty"`
}

type TargetHealthDesc struct {
	TargetID    string `json:"target_id"`
	Port        int    `json:"port"`
	State       string `json:"state"` // healthy | unhealthy | unused
	Reason      string `json:"reason"`
	Description string `json:"description"`
}

type ListenerAction struct {
	Type           string `json:"type"` // forward | fixed-response
	TargetGroupARN string `json:"target_group_arn,omitempty"`
	StatusCode     int    `json:"status_code,omitempty"`
	MessageBody    string `json:"message_body,omitempty"`
}

type Listener struct {
	ARN             string            `json:"arn"`
	LoadBalancerARN string            `json:"load_balancer_arn"`
	AccountID       string            `json:"account_id"`
	Region          string            `json:"region"`
	Protocol        string            `json:"protocol"`
	Port            int               `json:"port"`
	DefaultActions  []ListenerAction  `json:"default_actions"`
	Tags            map[string]string `json:"tags,omitempty"`
}

type RuleCondition struct {
	Field  string   `json:"field"` // path-pattern | host-header
	Values []string `json:"values"`
}

type Rule struct {
	ARN         string            `json:"arn"`
	ListenerARN string            `json:"listener_arn"`
	AccountID   string            `json:"account_id"`
	Region      string            `json:"region"`
	Priority    int               `json:"priority"`
	Conditions  []RuleCondition   `json:"conditions"`
	Actions     []ListenerAction  `json:"actions"`
	Tags        map[string]string `json:"tags,omitempty"`
}

type TCPProxyRecord struct {
	ID               string   `json:"id"`
	ServiceKind      string   `json:"service_kind"` // rds | elasticache
	ResourceID       string   `json:"resource_id"`
	AccountID        string   `json:"account_id"`
	Region           string   `json:"region"`
	VpcID            string   `json:"vpc_id"`
	SubnetID         string   `json:"subnet_id"`
	SecurityGroupIDs []string `json:"security_group_ids"`
	PrivateIP        string   `json:"private_ip"`
	ListenPort       int      `json:"listen_port"`
	UpstreamAddr     string   `json:"upstream_addr"`
	HostPort         int      `json:"host_port"`
	ContainerID      string   `json:"container_id,omitempty"`
}
