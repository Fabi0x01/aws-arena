import type { SideNavigationProps } from "@cloudscape-design/components/side-navigation";
import { supportedServices, type CapabilityManifest } from "./capabilities";

export interface ServiceDef {
  id: string;
  name: string;
  shortName: string;
  code: string; // 2-3 char tile badge
  category: string;
  color: string;
  description: string;
  isGlobal?: boolean;
  defaultView: string;
  requiredServices: string[];
  sidebar: SideNavigationProps.Item[];
}

export interface FeatureSearchItem {
  serviceId: string;
  view: string;
  title: string;
  keywords: string;
}

export const REGION_LABELS: Record<string, string> = {
  "us-east-1": "United States (N. Virginia)",
  "us-east-2": "United States (Ohio)",
  "us-west-1": "United States (N. California)",
  "us-west-2": "United States (Oregon)",
  "sa-east-1": "South America (São Paulo)",
  "eu-west-1": "Europe (Ireland)",
  "eu-central-1": "Europe (Frankfurt)",
  "ap-southeast-1": "Asia Pacific (Singapore)",
  "ap-northeast-1": "Asia Pacific (Tokyo)",
};

export function regionDisplayName(region: string): string {
  return REGION_LABELS[region] || region;
}

export const SERVICE_CATEGORIES = [
  "Compute",
  "Storage",
  "Database",
  "Networking & Content Delivery",
  "Security, Identity, & Compliance",
  "Application Integration",
  "Analytics",
  "Management & Governance",
  "Front-end Web & Mobile",
] as const;

export const SERVICE_CATALOG: ServiceDef[] = [
  {
    id: "ec2",
    name: "EC2",
    shortName: "EC2",
    code: "EC2",
    category: "Compute",
    color: "#ed7100",
    description: "Virtual Servers in the Cloud",
    defaultView: "instances",
    requiredServices: ["ec2"],
    sidebar: [
      { type: "link", text: "EC2 Dashboard", href: "#ec2/dashboard" },
      {
        type: "section",
        text: "Instances",
        items: [
          { type: "link", text: "Instances", href: "#ec2/instances" },
          { type: "link", text: "Launch an instance", href: "#ec2/launch" },
        ],
      },
      {
        type: "section",
        text: "Elastic Block Store",
        items: [
          { type: "link", text: "Volumes", href: "#ec2/volumes" },
          { type: "link", text: "Snapshots", href: "#ec2/snapshots" },
        ],
      },
      {
        type: "section",
        text: "Network & Security",
        items: [
          { type: "link", text: "Security Groups", href: "#ec2/security-groups" },
          { type: "link", text: "Elastic IPs", href: "#ec2/eips" },
        ],
      },
      {
        type: "section",
        text: "Load Balancing",
        items: [
          { type: "link", text: "Load Balancers", href: "#ec2/load-balancers" },
          { type: "link", text: "Target Groups", href: "#ec2/target-groups" },
        ],
      },
    ],
  },
  {
    id: "lambda",
    name: "Lambda",
    shortName: "Lambda",
    code: "λ",
    category: "Compute",
    color: "#ed7100",
    description: "Run code without thinking about servers",
    defaultView: "functions",
    requiredServices: ["lambda"],
    sidebar: [
      { type: "link", text: "Dashboard", href: "#lambda/dashboard" },
      { type: "link", text: "Functions", href: "#lambda/functions" },
      {
        type: "section",
        text: "Additional resources",
        items: [{ type: "link", text: "Event source mappings", href: "#lambda/event-sources" }],
      },
    ],
  },
  {
    id: "s3",
    name: "S3",
    shortName: "S3",
    code: "S3",
    category: "Storage",
    color: "#3f8624",
    description: "Scalable Storage in the Cloud",
    isGlobal: true,
    defaultView: "buckets",
    requiredServices: ["s3"],
    sidebar: [{ type: "link", text: "General purpose buckets", href: "#s3/buckets" }],
  },
  {
    id: "dynamodb",
    name: "DynamoDB",
    shortName: "DynamoDB",
    code: "DDB",
    category: "Database",
    color: "#3b48cc",
    description: "Managed NoSQL Database",
    defaultView: "tables",
    requiredServices: ["dynamodb"],
    sidebar: [
      { type: "link", text: "Dashboard", href: "#dynamodb/dashboard" },
      { type: "link", text: "Tables", href: "#dynamodb/tables" },
      { type: "link", text: "Explore items", href: "#dynamodb/explore" },
    ],
  },
  {
    id: "rds",
    name: "RDS",
    shortName: "RDS",
    code: "RDS",
    category: "Database",
    color: "#3b48cc",
    description: "Managed Relational Database Service",
    defaultView: "databases",
    requiredServices: ["rds"],
    sidebar: [
      { type: "link", text: "Databases", href: "#rds/databases" },
      { type: "link", text: "VPC TCP Proxies", href: "#rds/proxies" },
    ],
  },
  {
    id: "elasticache",
    name: "ElastiCache",
    shortName: "ElastiCache",
    code: "EC",
    category: "Database",
    color: "#3b48cc",
    description: "In-memory cache service (Redis / Valkey)",
    defaultView: "clusters",
    requiredServices: ["elasticache"],
    sidebar: [
      { type: "link", text: "Caches", href: "#elasticache/clusters" },
      { type: "link", text: "VPC TCP Proxies", href: "#elasticache/proxies" },
    ],
  },
  {
    id: "vpc",
    name: "VPC",
    shortName: "VPC",
    code: "VPC",
    category: "Networking & Content Delivery",
    color: "#8c4fff",
    description: "Isolated Cloud Resources",
    defaultView: "vpcs",
    requiredServices: ["vpc", "ec2"],
    sidebar: [
      { type: "link", text: "VPC dashboard", href: "#vpc/dashboard" },
      {
        type: "section",
        text: "Virtual private cloud",
        items: [
          { type: "link", text: "Your VPCs", href: "#vpc/vpcs" },
          { type: "link", text: "Subnets", href: "#vpc/subnets" },
          { type: "link", text: "Route tables", href: "#vpc/route-tables" },
          { type: "link", text: "Internet gateways", href: "#vpc/igws" },
          { type: "link", text: "NAT gateways", href: "#vpc/nats" },
          { type: "link", text: "Elastic IPs", href: "#vpc/eips" },
          { type: "link", text: "Peering connections", href: "#vpc/peerings" },
          { type: "link", text: "Endpoints", href: "#vpc/endpoints" },
        ],
      },
      {
        type: "section",
        text: "Security",
        items: [
          { type: "link", text: "Network ACLs", href: "#vpc/nacls" },
          { type: "link", text: "Security groups", href: "#vpc/security-groups" },
        ],
      },
    ],
  },
  {
    id: "elbv2",
    name: "Load Balancing (ELBv2)",
    shortName: "ELB",
    code: "ELB",
    category: "Networking & Content Delivery",
    color: "#8c4fff",
    description: "Application & Network Load Balancers",
    defaultView: "load-balancers",
    requiredServices: ["elbv2", "elasticloadbalancing"],
    sidebar: [
      { type: "link", text: "Load Balancers", href: "#elbv2/load-balancers" },
      { type: "link", text: "Target Groups", href: "#elbv2/target-groups" },
    ],
  },
  {
    id: "apigateway",
    name: "API Gateway",
    shortName: "API Gateway",
    code: "API",
    category: "Networking & Content Delivery",
    color: "#8c4fff",
    description: "Build, deploy, and manage REST & HTTP APIs",
    defaultView: "rest",
    requiredServices: ["apigateway", "apigatewayv2"],
    sidebar: [
      { type: "link", text: "REST APIs (v1)", href: "#apigateway/rest" },
      { type: "link", text: "HTTP APIs (v2)", href: "#apigateway/http" },
    ],
  },
  {
    id: "cloudfront",
    name: "CloudFront",
    shortName: "CloudFront",
    code: "CF",
    category: "Networking & Content Delivery",
    color: "#8c4fff",
    description: "Global Content Delivery Network",
    isGlobal: true,
    defaultView: "distributions",
    requiredServices: ["cloudfront"],
    sidebar: [{ type: "link", text: "Distributions", href: "#cloudfront/distributions" }],
  },
  {
    id: "iam",
    name: "IAM",
    shortName: "IAM",
    code: "IAM",
    category: "Security, Identity, & Compliance",
    color: "#dd344c",
    description: "Manage access to resources",
    isGlobal: true,
    defaultView: "dashboard",
    requiredServices: ["iam"],
    sidebar: [
      { type: "link", text: "Dashboard", href: "#iam/dashboard" },
      {
        type: "section",
        text: "Access management",
        items: [
          { type: "link", text: "User groups", href: "#iam/groups" },
          { type: "link", text: "Users", href: "#iam/users" },
          { type: "link", text: "Roles", href: "#iam/roles" },
          { type: "link", text: "Policies", href: "#iam/policies" },
          { type: "link", text: "Instance profiles", href: "#iam/instance-profiles" },
        ],
      },
      {
        type: "section",
        text: "Access reports",
        items: [{ type: "link", text: "Policy simulator", href: "#iam/simulator" }],
      },
    ],
  },
  {
    id: "kms",
    name: "Key Management Service (KMS)",
    shortName: "KMS",
    code: "KMS",
    category: "Security, Identity, & Compliance",
    color: "#dd344c",
    description: "Create and control encryption keys",
    defaultView: "keys",
    requiredServices: ["kms"],
    sidebar: [{ type: "link", text: "Customer managed keys", href: "#kms/keys" }],
  },
  {
    id: "secretsmanager",
    name: "Secrets Manager",
    shortName: "Secrets",
    code: "SM",
    category: "Security, Identity, & Compliance",
    color: "#dd344c",
    description: "Rotate, manage, and retrieve secrets",
    defaultView: "secrets",
    requiredServices: ["secretsmanager"],
    sidebar: [{ type: "link", text: "Secrets", href: "#secretsmanager/secrets" }],
  },
  {
    id: "cognito",
    name: "Cognito",
    shortName: "Cognito",
    code: "COG",
    category: "Security, Identity, & Compliance",
    color: "#dd344c",
    description: "User pools and authentication",
    defaultView: "user-pools",
    requiredServices: ["cognito-idp"],
    sidebar: [{ type: "link", text: "User pools", href: "#cognito/user-pools" }],
  },
  {
    id: "sqs",
    name: "Simple Queue Service (SQS)",
    shortName: "SQS",
    code: "SQS",
    category: "Application Integration",
    color: "#e7157b",
    description: "Managed message queues",
    defaultView: "queues",
    requiredServices: ["sqs"],
    sidebar: [{ type: "link", text: "Queues", href: "#sqs/queues" }],
  },
  {
    id: "sns",
    name: "Simple Notification Service (SNS)",
    shortName: "SNS",
    code: "SNS",
    category: "Application Integration",
    color: "#e7157b",
    description: "Pub/sub messaging and topics",
    defaultView: "topics",
    requiredServices: ["sns"],
    sidebar: [{ type: "link", text: "Topics", href: "#sns/topics" }],
  },
  {
    id: "eventbridge",
    name: "EventBridge",
    shortName: "EventBridge",
    code: "EB",
    category: "Application Integration",
    color: "#e7157b",
    description: "Serverless event bus",
    defaultView: "buses",
    requiredServices: ["events"],
    sidebar: [
      { type: "link", text: "Event buses", href: "#eventbridge/buses" },
      { type: "link", text: "Rules", href: "#eventbridge/rules" },
    ],
  },
  {
    id: "stepfunctions",
    name: "Step Functions",
    shortName: "Step Functions",
    code: "SFN",
    category: "Application Integration",
    color: "#e7157b",
    description: "Coordinate distributed applications",
    defaultView: "machines",
    requiredServices: ["states"],
    sidebar: [{ type: "link", text: "State machines", href: "#stepfunctions/machines" }],
  },
  {
    id: "kinesis",
    name: "Kinesis",
    shortName: "Kinesis",
    code: "KIN",
    category: "Analytics",
    color: "#8c4fff",
    description: "Real-time data streaming",
    defaultView: "streams",
    requiredServices: ["kinesis"],
    sidebar: [{ type: "link", text: "Data streams", href: "#kinesis/streams" }],
  },
  {
    id: "organizations",
    name: "Organizations",
    shortName: "Organizations",
    code: "ORG",
    category: "Management & Governance",
    color: "#e7157b",
    description: "Central governance and multi-account management",
    isGlobal: true,
    defaultView: "accounts",
    requiredServices: ["organizations"],
    sidebar: [
      { type: "link", text: "AWS accounts", href: "#organizations/accounts" },
      { type: "link", text: "Policies (SCPs)", href: "#organizations/policies" },
    ],
  },
  {
    id: "controltower",
    name: "Control Tower",
    shortName: "Control Tower",
    code: "CT",
    category: "Management & Governance",
    color: "#e7157b",
    description: "Landing zone and guardrails",
    defaultView: "dashboard",
    requiredServices: ["controltower"],
    sidebar: [
      { type: "link", text: "Dashboard", href: "#controltower/dashboard" },
      { type: "link", text: "Controls library", href: "#controltower/controls" },
      { type: "link", text: "Landing zone settings", href: "#controltower/landing-zone" },
      { type: "link", text: "Compliance findings", href: "#controltower/findings" },
    ],
  },
  {
    id: "ssm",
    name: "Systems Manager",
    shortName: "SSM",
    code: "SSM",
    category: "Management & Governance",
    color: "#e7157b",
    description: "Session Manager & Parameter Store",
    defaultView: "session-manager",
    requiredServices: ["ssm"],
    sidebar: [
      {
        type: "section",
        text: "Node Management",
        items: [{ type: "link", text: "Session Manager", href: "#ssm/session-manager" }],
      },
      {
        type: "section",
        text: "Application Management",
        items: [{ type: "link", text: "Parameter Store", href: "#ssm/parameter-store" }],
      },
    ],
  },
  {
    id: "cloudwatch",
    name: "CloudWatch",
    shortName: "CloudWatch",
    code: "CW",
    category: "Management & Governance",
    color: "#e7157b",
    description: "Logs and metrics observability",
    defaultView: "log-groups",
    requiredServices: ["logs", "monitoring"],
    sidebar: [
      {
        type: "section",
        text: "Logs",
        items: [{ type: "link", text: "Log groups", href: "#cloudwatch/log-groups" }],
      },
      {
        type: "section",
        text: "Metrics",
        items: [{ type: "link", text: "All metrics", href: "#cloudwatch/metrics" }],
      },
    ],
  },
  {
    id: "cloudtrail",
    name: "CloudTrail",
    shortName: "CloudTrail",
    code: "TRL",
    category: "Management & Governance",
    color: "#e7157b",
    description: "Track user activity and API usage",
    defaultView: "events",
    requiredServices: ["cloudtrail"],
    sidebar: [
      { type: "link", text: "Event history", href: "#cloudtrail/events" },
      { type: "link", text: "Trails", href: "#cloudtrail/trails" },
    ],
  },
];

export const FEATURE_SEARCH_INDEX: FeatureSearchItem[] = [
  { serviceId: "iam", view: "users", title: "IAM > Users", keywords: "user access key credential" },
  { serviceId: "iam", view: "groups", title: "IAM > User groups", keywords: "group member" },
  { serviceId: "iam", view: "roles", title: "IAM > Roles", keywords: "role trust policy assume permissions boundary" },
  { serviceId: "iam", view: "policies", title: "IAM > Policies", keywords: "managed policy json" },
  { serviceId: "iam", view: "instance-profiles", title: "IAM > Instance profiles", keywords: "ec2 profile role" },
  { serviceId: "iam", view: "simulator", title: "IAM > Policy simulator", keywords: "simulate test permission deny allow" },
  { serviceId: "vpc", view: "vpcs", title: "VPC > Your VPCs", keywords: "vpc cidr network" },
  { serviceId: "vpc", view: "subnets", title: "VPC > Subnets", keywords: "subnet public private az" },
  { serviceId: "vpc", view: "route-tables", title: "VPC > Route tables", keywords: "route table association igw nat" },
  { serviceId: "vpc", view: "igws", title: "VPC > Internet gateways", keywords: "igw internet gateway" },
  { serviceId: "vpc", view: "nats", title: "VPC > NAT gateways", keywords: "nat gateway" },
  { serviceId: "vpc", view: "eips", title: "VPC > Elastic IPs", keywords: "eip elastic ip public address" },
  { serviceId: "vpc", view: "peerings", title: "VPC > Peering connections", keywords: "peering pcx" },
  { serviceId: "vpc", view: "endpoints", title: "VPC > Endpoints (VPCE)", keywords: "endpoint vpce privatelink gateway interface policy" },
  { serviceId: "vpc", view: "nacls", title: "VPC > Network ACLs", keywords: "nacl acl stateless rule" },
  { serviceId: "vpc", view: "security-groups", title: "VPC > Security groups", keywords: "security group sg firewall inbound outbound" },
  { serviceId: "ec2", view: "instances", title: "EC2 > Instances", keywords: "ec2 vm instance connect start stop terminate" },
  { serviceId: "ec2", view: "launch", title: "EC2 > Launch an instance", keywords: "launch wizard ami userdata" },
  { serviceId: "ec2", view: "volumes", title: "EC2 > EBS Volumes", keywords: "ebs volume disk encrypted attach" },
  { serviceId: "ec2", view: "snapshots", title: "EC2 > Snapshots", keywords: "snapshot backup" },
  { serviceId: "ec2", view: "security-groups", title: "EC2 > Security Groups", keywords: "security group sg inbound outbound" },
  { serviceId: "ec2", view: "load-balancers", title: "EC2 > Load Balancers", keywords: "alb nlb elbv2 listener rule" },
  { serviceId: "ec2", view: "target-groups", title: "EC2 > Target Groups", keywords: "target group health register" },
  { serviceId: "s3", view: "buckets", title: "S3 > General purpose buckets", keywords: "s3 bucket object upload policy" },
  { serviceId: "kms", view: "keys", title: "KMS > Customer managed keys", keywords: "kms key encrypt decrypt policy" },
  { serviceId: "lambda", view: "functions", title: "Lambda > Functions", keywords: "lambda serverless invoke code trigger" },
  { serviceId: "lambda", view: "event-sources", title: "Lambda > Event source mappings", keywords: "esm trigger sqs kinesis" },
  { serviceId: "organizations", view: "policies", title: "Organizations > Service Control Policies (SCP)", keywords: "scp policy guardrail ou" },
  { serviceId: "controltower", view: "controls", title: "Control Tower > Controls library", keywords: "control guardrail preventive detective" },
  { serviceId: "controltower", view: "findings", title: "Control Tower > Compliance findings", keywords: "compliance finding non-compliant" },
  { serviceId: "ssm", view: "session-manager", title: "Systems Manager > Session Manager", keywords: "ssm session shell connect" },
  { serviceId: "ssm", view: "parameter-store", title: "Systems Manager > Parameter Store", keywords: "ssm parameter securestring" },
  { serviceId: "cloudwatch", view: "log-groups", title: "CloudWatch > Log groups", keywords: "logs stream events tail" },
  { serviceId: "cloudwatch", view: "metrics", title: "CloudWatch > Metrics", keywords: "metric putmetricdata" },
  { serviceId: "cloudtrail", view: "events", title: "CloudTrail > Event history", keywords: "audit trail events denied" },
  { serviceId: "cloudtrail", view: "trails", title: "CloudTrail > Trails", keywords: "trail logging s3" },
  { serviceId: "apigateway", view: "rest", title: "API Gateway > REST APIs (v1)", keywords: "rest api stage deployment" },
  { serviceId: "apigateway", view: "http", title: "API Gateway > HTTP APIs (v2)", keywords: "http api route integration" },
  { serviceId: "dynamodb", view: "explore", title: "DynamoDB > Explore items", keywords: "dynamodb scan query putitem" },
  { serviceId: "rds", view: "proxies", title: "RDS > VPC TCP Proxies", keywords: "rds postgres mysql host port proxy" },
  { serviceId: "elasticache", view: "proxies", title: "ElastiCache > VPC TCP Proxies", keywords: "redis valkey cache host port proxy" },
];

export function availableServices(manifest: CapabilityManifest): ServiceDef[] {
  const activeIds = new Set(supportedServices(manifest).map((s) => s.id.toLowerCase()));
  return SERVICE_CATALOG.filter((s) => s.requiredServices.some((req) => activeIds.has(req.toLowerCase())));
}

export function findService(id: string): ServiceDef | undefined {
  return SERVICE_CATALOG.find((s) => s.id === id);
}
