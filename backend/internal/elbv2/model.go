package elbv2

import (
	"context"
	"net/http"
	"net/url"
)

type LoadBalancer struct {
	ARN              string            `json:"arn"`
	Name             string            `json:"name"`
	AccountID        string            `json:"account_id"`
	Region           string            `json:"region"`
	Type             string            `json:"type"`   // application | network
	Scheme           string            `json:"scheme"` // internet-facing | internal
	DNSName          string            `json:"dns_name"`
	VpcID            string            `json:"vpc_id"`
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
	ARN                        string            `json:"arn"`
	Name                       string            `json:"name"`
	AccountID                  string            `json:"account_id"`
	Region                     string            `json:"region"`
	Protocol                   string            `json:"protocol"`
	Port                       int               `json:"port"`
	VpcID                      string            `json:"vpc_id"`
	TargetType                 string            `json:"target_type,omitempty"` // instance | ip | lambda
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

type TargetGroupTuple struct {
	TargetGroupARN string `json:"target_group_arn"`
	Weight         int    `json:"weight"`
}

type ForwardConfig struct {
	TargetGroups          []TargetGroupTuple `json:"target_groups,omitempty"`
	StickinessEnabled     bool               `json:"stickiness_enabled,omitempty"`
	StickinessDurationSec int                `json:"stickiness_duration_sec,omitempty"`
}

type RedirectConfig struct {
	Protocol   string `json:"protocol,omitempty"`
	Host       string `json:"host,omitempty"`
	Port       string `json:"port,omitempty"`
	Path       string `json:"path,omitempty"`
	Query      string `json:"query,omitempty"`
	StatusCode string `json:"status_code,omitempty"` // HTTP_301 | HTTP_302
}

type ListenerAction struct {
	Type           string          `json:"type"` // forward | fixed-response | redirect
	TargetGroupARN string          `json:"target_group_arn,omitempty"`
	StatusCode     int             `json:"status_code,omitempty"`
	ContentType    string          `json:"content_type,omitempty"`
	MessageBody    string          `json:"message_body,omitempty"`
	ForwardConfig  *ForwardConfig  `json:"forward_config,omitempty"`
	RedirectConfig *RedirectConfig `json:"redirect_config,omitempty"`
}

type ListenerCertificate struct {
	CertificateARN string `json:"certificate_arn"`
	IsDefault      bool   `json:"is_default,omitempty"`
}

type Listener struct {
	ARN             string                `json:"arn"`
	LoadBalancerARN string                `json:"load_balancer_arn"`
	AccountID       string                `json:"account_id"`
	Region          string                `json:"region"`
	Protocol        string                `json:"protocol"`
	Port            int                   `json:"port"`
	SslPolicy       string                `json:"ssl_policy,omitempty"`
	AlpnPolicy      string                `json:"alpn_policy,omitempty"`
	Certificates    []ListenerCertificate `json:"certificates,omitempty"`
	DefaultActions  []ListenerAction      `json:"default_actions"`
	Tags            map[string]string     `json:"tags,omitempty"`
}

type QueryStringPair struct {
	Key   string `json:"key,omitempty"`
	Value string `json:"value"`
}

type RuleCondition struct {
	Field          string            `json:"field"` // path-pattern | host-header | http-request-method | http-header | query-string | source-ip
	Values         []string          `json:"values,omitempty"`
	HTTPHeaderName string            `json:"http_header_name,omitempty"`
	QueryString    []QueryStringPair `json:"query_string,omitempty"`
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

type RouteReq struct {
	Host     string
	Port     int
	Protocol string
	Method   string
	Path     string
	Query    url.Values
	Headers  http.Header
	SourceIP string
	Cookies  []*http.Cookie
	External bool
}

type RouteResult struct {
	Matched          bool
	InternalBlocked  bool
	LoadBalancer     *LoadBalancer
	Listener         *Listener
	RouterName       string
	VpcID            string
	RouterMgmtIP     string
	TunnelToken      string
	TargetIP         string
	TargetPort       int
	TargetGroupARN   string
	TargetType       string // instance | ip | lambda
	LambdaARN        string
	FixedStatus      int
	FixedContentType string
	FixedBody        string
	RedirectStatus   int
	RedirectLocation string
	SetCookie        *http.Cookie
}

type LambdaELBContext struct {
	TargetGroupARN string `json:"targetGroupArn"`
}

type LambdaRequestContext struct {
	ELB LambdaELBContext `json:"elb"`
}

type LambdaEvent struct {
	RequestContext        LambdaRequestContext `json:"requestContext"`
	HTTPMethod            string               `json:"httpMethod"`
	Path                  string               `json:"path"`
	QueryStringParameters map[string]string    `json:"queryStringParameters"`
	Headers               map[string]string    `json:"headers"`
	Body                  string               `json:"body"`
	IsBase64Encoded       bool                 `json:"isBase64Encoded"`
}

type LambdaResponse struct {
	StatusCode      int               `json:"statusCode"`
	Headers         map[string]string `json:"headers,omitempty"`
	Body            string            `json:"body"`
	IsBase64Encoded bool              `json:"isBase64Encoded"`
}

// LambdaInvoker invokes a Lambda target with a standard ALB JSON event envelope.
type LambdaInvoker func(ctx context.Context, sid, acct, reg, fnARN string, event []byte) ([]byte, error)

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
