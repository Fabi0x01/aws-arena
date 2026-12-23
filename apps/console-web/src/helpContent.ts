export interface HelpSection {
  heading: string;
  body: string;
}

export interface HelpLink {
  label: string;
  href: string;
}

export interface HelpPanelSpec {
  title: string;
  summary: string;
  sections: HelpSection[];
  links: HelpLink[];
}

const VIEW_HELP: Record<string, HelpPanelSpec> = {
  "home": {
    title: "AWS Arena Console Home",
    summary: "Central overview of your emulated AWS account, active region, recently visited services, and quick navigation.",
    sections: [
      {
        heading: "Navigation shortcuts",
        body: "Press Alt+S (or /) anywhere to jump to Unified Search. Star services inside the Services menu to pin them to the favorites bar.",
      },
      {
        heading: "AWS CLI parity",
        body: "Open the account menu to copy pre-configured AWS_ENDPOINT_URL environment exports for running awscli commands against the same session.",
      },
    ],
    links: [
      { label: "AWS Management Console Guide", href: "https://docs.aws.amazon.com/awsconsolehelpdocs/latest/gsg/getting-started.html" },
    ],
  },
  "ec2/instances": {
    title: "EC2 Instances",
    summary: "Launch, inspect, start, stop, reboot, and terminate virtual compute instances in the active region.",
    sections: [
      {
        heading: "Lifecycle states",
        body: "Instances transition through pending, running, stopping, stopped, and terminated. Stop preserves root EBS volumes; terminate removes ephemeral state.",
      },
      {
        heading: "CLI equivalent",
        body: "aws ec2 describe-instances --query 'Reservations[].Instances[].[InstanceId,State.Name,PrivateIpAddress]'",
      },
    ],
    links: [
      { label: "Amazon EC2 User Guide", href: "https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/concepts.html" },
      { label: "EC2 CLI Reference", href: "https://docs.aws.amazon.com/cli/latest/reference/ec2/" },
    ],
  },
  "ec2/launch": {
    title: "Launch an EC2 Instance",
    summary: "Configure an AMI, instance type, VPC subnet, security group, IAM instance profile, and user data script.",
    sections: [
      {
        heading: "Networking tip",
        body: "Place public-facing workloads in subnets with a route to an Internet Gateway (0.0.0.0/0 -> igw-*) and restrict inbound security group rules to required ports.",
      },
      {
        heading: "CLI equivalent",
        body: "aws ec2 run-instances --image-id ami-12345678 --instance-type t3.micro --subnet-id subnet-12345678",
      },
    ],
    links: [
      { label: "Launch an instance", href: "https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/LaunchingAndUsingInstances.html" },
    ],
  },
  "vpc/vpcs": {
    title: "Your VPCs",
    summary: "Virtual Private Clouds provide logically isolated IP networks with subnets, route tables, gateways, and firewall controls.",
    sections: [
      {
        heading: "CIDR & routing",
        body: "Assign non-overlapping RFC 1918 CIDR blocks (such as 10.0.0.0/16) so VPC peering and Transit Gateway routing remain conflict-free.",
      },
      {
        heading: "CLI equivalent",
        body: "aws ec2 describe-vpcs --output table",
      },
    ],
    links: [
      { label: "Amazon VPC User Guide", href: "https://docs.aws.amazon.com/vpc/latest/userguide/what-is-amazon-vpc.html" },
    ],
  },
  "vpc/security-groups": {
    title: "Security Groups",
    summary: "Stateful instance- and ENI-level virtual firewalls controlling allowed inbound and outbound traffic.",
    sections: [
      {
        heading: "Least privilege rules",
        body: "Security groups are allow-only and stateful. Reference source security group IDs for tier-to-tier traffic instead of broad CIDR ranges.",
      },
      {
        heading: "CLI equivalent",
        body: "aws ec2 authorize-security-group-ingress --group-id sg-12345678 --protocol tcp --port 443 --cidr 10.0.0.0/16",
      },
    ],
    links: [
      { label: "Security groups for your VPC", href: "https://docs.aws.amazon.com/vpc/latest/userguide/vpc-security-groups.html" },
    ],
  },
  "s3/buckets": {
    title: "S3 General Purpose Buckets",
    summary: "Durable object storage organized into globally unique bucket names with policies, versioning, and prefixes.",
    sections: [
      {
        heading: "Access control",
        body: "Combine bucket policies with IAM identity policies to grant least-privilege s3:GetObject, s3:PutObject, and s3:ListBucket permissions.",
      },
      {
        heading: "CLI equivalent",
        body: "aws s3 ls && aws s3api list-objects-v2 --bucket my-bucket",
      },
    ],
    links: [
      { label: "Amazon S3 User Guide", href: "https://docs.aws.amazon.com/AmazonS3/latest/userguide/Welcome.html" },
    ],
  },
  "iam/roles": {
    title: "IAM Roles",
    summary: "Temporary credential identities assumed by AWS services, federated users, or cross-account principals.",
    sections: [
      {
        heading: "Trust vs. permission policies",
        body: "A role requires both a trust policy (who may call sts:AssumeRole) and attached identity policies (what the assumed session can do).",
      },
      {
        heading: "CLI equivalent",
        body: "aws iam list-roles --query 'Roles[].[RoleName,Arn]'",
      },
    ],
    links: [
      { label: "IAM Roles Documentation", href: "https://docs.aws.amazon.com/IAM/latest/UserGuide/id_roles.html" },
    ],
  },
  "iam/policies": {
    title: "IAM Policies",
    summary: "JSON permission documents defining Allow and explicit Deny statements across actions, resources, and conditions.",
    sections: [
      {
        heading: "Evaluation logic",
        body: "Requests are denied by default. Any matching explicit Deny overrides all Allow statements across identity, resource, boundary, and SCP policies.",
      },
      {
        heading: "CLI equivalent",
        body: "aws iam list-policies --scope Local",
      },
    ],
    links: [
      { label: "Policy evaluation logic", href: "https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_policies_evaluation-logic.html" },
    ],
  },
  "iam/simulator": {
    title: "IAM Policy Simulator",
    summary: "Evaluate whether a principal is allowed or denied specific API actions against target ARNs before deploying changes.",
    sections: [
      {
        heading: "Debugging AccessDenied",
        body: "Test actions alongside resource ARNs and condition context keys to isolate missing Allows or blocking SCPs/boundaries.",
      },
      {
        heading: "CLI equivalent",
        body: "aws iam simulate-principal-policy --policy-source-arn <principal-arn> --action-names s3:GetObject --resource-arns '*'",
      },
    ],
    links: [
      { label: "Testing IAM policies", href: "https://docs.aws.amazon.com/IAM/latest/UserGuide/access_policies_testing-policies.html" },
    ],
  },
  "cloudwatch/log-groups": {
    title: "CloudWatch Log Groups",
    summary: "Centralized log ingestion, retention settings, stream tailing, and metric filters for application and service logs.",
    sections: [
      {
        heading: "Retention & queries",
        body: "Set explicit retention periods to manage storage and use Logs Insights to filter JSON or text events across log streams.",
      },
      {
        heading: "CLI equivalent",
        body: "aws logs describe-log-groups && aws logs filter-log-events --log-group-name /aws/lambda/my-fn",
      },
    ],
    links: [
      { label: "Amazon CloudWatch Logs Guide", href: "https://docs.aws.amazon.com/AmazonCloudWatch/latest/logs/WhatIsCloudWatchLogs.html" },
    ],
  },
  "cloudwatch/alarms": {
    title: "CloudWatch Alarms",
    summary: "Monitor metrics against numeric thresholds and trigger notifications or remediation actions when states change.",
    sections: [
      {
        heading: "Alarm states",
        body: "Alarms transition between OK, ALARM, and INSUFFICIENT_DATA based on the configured statistic, period, and evaluation periods.",
      },
      {
        heading: "CLI equivalent",
        body: "aws cloudwatch describe-alarms --state-value ALARM",
      },
    ],
    links: [
      { label: "Using CloudWatch alarms", href: "https://docs.aws.amazon.com/AmazonCloudWatch/latest/monitoring/AlarmThatSendsEmail.html" },
    ],
  },
  "settings": {
    title: "Console Display Settings",
    summary: "Customize visual theme mode (Light, Dark, or System) and information density (Comfortable or Compact).",
    sections: [
      {
        heading: "Theme persistence",
        body: "Selections are stored locally in your browser. System mode automatically tracks your OS prefers-color-scheme setting.",
      },
    ],
    links: [
      { label: "Cloudscape Design System", href: "https://cloudscape.design/" },
    ],
  },
};

const SERVICE_HELP: Record<string, HelpPanelSpec> = {
  home: VIEW_HELP.home,
  settings: VIEW_HELP.settings,
  ec2: {
    title: "Amazon EC2",
    summary: "Elastic Compute Cloud provides resizable virtual machines, AMIs, EBS volumes, snapshots, and networking controls.",
    sections: [
      {
        heading: "Working with resources",
        body: "Use the left navigation to switch between Instances, AMIs, Volumes, Snapshots, Security Groups, Elastic IPs, and Load Balancers.",
      },
      {
        heading: "CLI equivalent",
        body: "aws ec2 describe-instances --region <active-region>",
      },
    ],
    links: [{ label: "Amazon EC2 Documentation", href: "https://docs.aws.amazon.com/ec2/" }],
  },
  vpc: {
    title: "Amazon VPC",
    summary: "Provision isolated private networks with subnets, route tables, Internet/NAT gateways, VPC peering, endpoints, and flow logs.",
    sections: [
      {
        heading: "Connectivity checks",
        body: "Confirm subnet route tables, NACLs (stateless), and security groups (stateful) all permit both request and return paths.",
      },
      {
        heading: "CLI equivalent",
        body: "aws ec2 describe-vpcs && aws ec2 describe-subnets",
      },
    ],
    links: [{ label: "Amazon VPC Documentation", href: "https://docs.aws.amazon.com/vpc/" }],
  },
  s3: {
    title: "Amazon S3",
    summary: "Store and retrieve objects in buckets with prefix filtering, policies, encryption, and lifecycle management.",
    sections: [
      {
        heading: "Global namespace",
        body: "S3 bucket names are globally unique, though objects are accessed through your configured session endpoint.",
      },
      {
        heading: "CLI equivalent",
        body: "aws s3 ls",
      },
    ],
    links: [{ label: "Amazon S3 Documentation", href: "https://docs.aws.amazon.com/s3/" }],
  },
  iam: {
    title: "AWS IAM",
    summary: "Manage users, groups, roles, customer-managed policies, instance profiles, OIDC providers, and access simulation.",
    sections: [
      {
        heading: "Global scope",
        body: "IAM entities are global across regions in the account. Follow least privilege and prefer IAM roles over static access keys.",
      },
      {
        heading: "CLI equivalent",
        body: "aws sts get-caller-identity",
      },
    ],
    links: [{ label: "AWS IAM Documentation", href: "https://docs.aws.amazon.com/iam/" }],
  },
  lambda: {
    title: "AWS Lambda",
    summary: "Run serverless functions in response to direct invocations, API Gateway requests, SQS queues, and EventBridge rules.",
    sections: [
      {
        heading: "Invocation & logs",
        body: "Verify the execution role grants logs:CreateLogStream and logs:PutLogEvents so stdout/stderr appear in CloudWatch Logs.",
      },
      {
        heading: "CLI equivalent",
        body: "aws lambda list-functions && aws lambda invoke --function-name <name> out.json",
      },
    ],
    links: [{ label: "AWS Lambda Documentation", href: "https://docs.aws.amazon.com/lambda/" }],
  },
  cloudwatch: {
    title: "Amazon CloudWatch",
    summary: "Collect and inspect application logs, custom metrics, metric alarms, Logs Insights queries, and dashboards.",
    sections: [
      {
        heading: "Observability workflow",
        body: "Publish custom metrics with PutMetricData, verify series on All metrics, then attach threshold alarms for automated checks.",
      },
      {
        heading: "CLI equivalent",
        body: "aws cloudwatch list-metrics",
      },
    ],
    links: [{ label: "Amazon CloudWatch Documentation", href: "https://docs.aws.amazon.com/cloudwatch/" }],
  },
  cloudformation: {
    title: "AWS CloudFormation",
    summary: "Model, preview with change sets, and deploy infrastructure stacks declaratively from JSON or YAML templates.",
    sections: [
      {
        heading: "Stack events",
        body: "Inspect stack events in reverse chronological order to diagnose resource creation failures or rollback reasons.",
      },
      {
        heading: "CLI equivalent",
        body: "aws cloudformation list-stacks --stack-status-filter CREATE_COMPLETE UPDATE_COMPLETE",
      },
    ],
    links: [{ label: "AWS CloudFormation Documentation", href: "https://docs.aws.amazon.com/cloudformation/" }],
  },
  route53: {
    title: "Amazon Route 53",
    summary: "Manage public and private DNS hosted zones, resource record sets, alias records, and endpoint health checks.",
    sections: [
      {
        heading: "Record management",
        body: "Keep TTLs low during testing so updates propagate quickly; associate private hosted zones with the target VPC.",
      },
      {
        heading: "CLI equivalent",
        body: "aws route53 list-hosted-zones",
      },
    ],
    links: [{ label: "Amazon Route 53 Documentation", href: "https://docs.aws.amazon.com/route53/" }],
  },
  rds: {
    title: "Amazon RDS",
    summary: "Provision and operate managed relational databases with parameter groups, subnet groups, snapshots, and VPC TCP proxies.",
    sections: [
      {
        heading: "Connectivity",
        body: "Ensure the database security group allows inbound traffic from application subnets on the engine port (5432 or 3306).",
      },
      {
        heading: "CLI equivalent",
        body: "aws rds describe-db-instances",
      },
    ],
    links: [{ label: "Amazon RDS Documentation", href: "https://docs.aws.amazon.com/rds/" }],
  },
  elasticache: {
    title: "Amazon ElastiCache",
    summary: "Manage Redis and Valkey clusters, replication groups, snapshots, and VPC TCP proxy endpoints.",
    sections: [
      {
        heading: "Cache topology",
        body: "Use replication groups for primary/replica failover and keep cache subnet groups private within the VPC.",
      },
      {
        heading: "CLI equivalent",
        body: "aws elasticache describe-cache-clusters",
      },
    ],
    links: [{ label: "Amazon ElastiCache Documentation", href: "https://docs.aws.amazon.com/elasticache/" }],
  },
  dynamodb: {
    title: "Amazon DynamoDB",
    summary: "NoSQL key-value and document tables with item explorer, queries/scans, and point-in-time backups.",
    sections: [
      {
        heading: "Query vs. Scan",
        body: "Prefer Query with the table partition key (and optional sort key condition) instead of full-table Scan operations.",
      },
      {
        heading: "CLI equivalent",
        body: "aws dynamodb list-tables",
      },
    ],
    links: [{ label: "Amazon DynamoDB Documentation", href: "https://docs.aws.amazon.com/dynamodb/" }],
  },
  ecs: {
    title: "Amazon ECS",
    summary: "Orchestrate containerized services and tasks across ECS clusters using versioned JSON task definitions.",
    sections: [
      {
        heading: "Task debugging",
        body: "Review stopped task exit codes, container image tags, IAM task roles, and awslogs output when services fail to stabilize.",
      },
      {
        heading: "CLI equivalent",
        body: "aws ecs list-clusters && aws ecs list-task-definitions",
      },
    ],
    links: [{ label: "Amazon ECS Documentation", href: "https://docs.aws.amazon.com/ecs/" }],
  },
  eks: {
    title: "Amazon EKS",
    summary: "Manage Kubernetes clusters, node groups, access entries, pod logs, and kubeconfig downloads.",
    sections: [
      {
        heading: "Cluster access",
        body: "Download kubeconfig or inspect pod logs directly from the cluster detail view to troubleshoot scheduling and image pulls.",
      },
      {
        heading: "CLI equivalent",
        body: "aws eks list-clusters && aws eks update-kubeconfig --name <cluster-name>",
      },
    ],
    links: [{ label: "Amazon EKS Documentation", href: "https://docs.aws.amazon.com/eks/" }],
  },
  ecr: {
    title: "Amazon ECR",
    summary: "Store, inspect, and manage Docker container image repositories and repository access policies.",
    sections: [
      {
        heading: "Image lifecycle",
        body: "Reference immutable image digests or explicit tags in ECS task definitions and EKS deployments for reproducible rollouts.",
      },
      {
        heading: "CLI equivalent",
        body: "aws ecr describe-repositories",
      },
    ],
    links: [{ label: "Amazon ECR Documentation", href: "https://docs.aws.amazon.com/ecr/" }],
  },
  organizations: {
    title: "AWS Organizations",
    summary: "Centralize multi-account governance with organizational units (OUs), member accounts, and Service Control Policies (SCPs).",
    sections: [
      {
        heading: "SCP guardrails",
        body: "SCPs set the maximum permissions boundary for member accounts in an OU; they never grant permissions by themselves.",
      },
      {
        heading: "CLI equivalent",
        body: "aws organizations list-accounts && aws organizations list-policies --filter SERVICE_CONTROL_POLICY",
      },
    ],
    links: [{ label: "AWS Organizations Documentation", href: "https://docs.aws.amazon.com/organizations/" }],
  },
  controltower: {
    title: "AWS Control Tower",
    summary: "Operate a multi-account landing zone with preventive and detective controls (guardrails) and compliance findings.",
    sections: [
      {
        heading: "Guardrail behavior",
        body: "Preventive controls block non-compliant actions via SCPs; detective controls continuously evaluate resources and emit findings.",
      },
      {
        heading: "CLI equivalent",
        body: "aws controltower list-enabled-controls",
      },
    ],
    links: [{ label: "AWS Control Tower Documentation", href: "https://docs.aws.amazon.com/controltower/" }],
  },
  ssm: {
    title: "AWS Systems Manager",
    summary: "Manage instances via Session Manager and Run Command, and store configuration/secrets in Parameter Store.",
    sections: [
      {
        heading: "SecureString parameters",
        body: "Pass --with-decryption when reading SecureString parameters; values remain masked in the console until explicitly revealed.",
      },
      {
        heading: "CLI equivalent",
        body: "aws ssm get-parameter --name /app/config --with-decryption",
      },
    ],
    links: [{ label: "AWS Systems Manager Documentation", href: "https://docs.aws.amazon.com/systems-manager/" }],
  },
  kms: {
    title: "AWS KMS",
    summary: "Create and administer customer managed encryption keys, key policies, and cryptographic operations.",
    sections: [
      {
        heading: "Key policies",
        body: "Key policies are the primary access control for KMS keys. Always keep an administrative statement to avoid key lockouts.",
      },
      {
        heading: "CLI equivalent",
        body: "aws kms list-keys",
      },
    ],
    links: [{ label: "AWS KMS Documentation", href: "https://docs.aws.amazon.com/kms/" }],
  },
  secretsmanager: {
    title: "AWS Secrets Manager",
    summary: "Store, rotate, and audit database credentials, API tokens, and encrypted runtime secrets.",
    sections: [
      {
        heading: "Rotation & versions",
        body: "Applications should fetch secrets using the AWSCURRENT staging label and handle automatic rotation gracefully.",
      },
      {
        heading: "CLI equivalent",
        body: "aws secretsmanager list-secrets",
      },
    ],
    links: [{ label: "AWS Secrets Manager Documentation", href: "https://docs.aws.amazon.com/secretsmanager/" }],
  },
  cognito: {
    title: "Amazon Cognito",
    summary: "Configure user pools, app clients, and authentication flows for web and mobile applications.",
    sections: [
      {
        heading: "User pools",
        body: "Use user pools as an OIDC identity directory to issue JWT access and ID tokens to authenticated clients.",
      },
      {
        heading: "CLI equivalent",
        body: "aws cognito-idp list-user-pools --max-results 20",
      },
    ],
    links: [{ label: "Amazon Cognito Documentation", href: "https://docs.aws.amazon.com/cognito/" }],
  },
  apigateway: {
    title: "Amazon API Gateway",
    summary: "Build, stage, and deploy REST APIs (v1), HTTP APIs (v2), routes, integrations, and usage plans.",
    sections: [
      {
        heading: "Deployments",
        body: "Changes to REST API resources or methods require deploying a stage before becoming active on the invoke URL.",
      },
      {
        heading: "CLI equivalent",
        body: "aws apigateway get-rest-apis && aws apigatewayv2 get-apis",
      },
    ],
    links: [{ label: "Amazon API Gateway Documentation", href: "https://docs.aws.amazon.com/apigateway/" }],
  },
  cloudfront: {
    title: "Amazon CloudFront",
    summary: "Configure global CDN distributions, cache behaviors, origins, and Origin Access Control (OAC).",
    sections: [
      {
        heading: "Origin protection",
        body: "Pair private S3 origins with Origin Access Control so clients only retrieve content through CloudFront.",
      },
      {
        heading: "CLI equivalent",
        body: "aws cloudfront list-distributions",
      },
    ],
    links: [{ label: "Amazon CloudFront Documentation", href: "https://docs.aws.amazon.com/cloudfront/" }],
  },
  elbv2: {
    title: "Elastic Load Balancing (ELBv2)",
    summary: "Route application and network traffic across healthy targets using ALB/NLB listeners, rules, and target groups.",
    sections: [
      {
        heading: "Health checks",
        body: "Ensure target group health check paths return HTTP 200 and security groups permit traffic from the load balancer.",
      },
      {
        heading: "CLI equivalent",
        body: "aws elbv2 describe-load-balancers && aws elbv2 describe-target-groups",
      },
    ],
    links: [{ label: "ELBv2 Documentation", href: "https://docs.aws.amazon.com/elasticloadbalancing/" }],
  },
  sqs: {
    title: "Amazon SQS",
    summary: "Decouple distributed systems with standard and FIFO message queues, visibility timeouts, and dead-letter queues.",
    sections: [
      {
        heading: "DLQ best practices",
        body: "Attach a dead-letter queue with a maxReceiveCount redrive policy to inspect poison messages without blocking consumers.",
      },
      {
        heading: "CLI equivalent",
        body: "aws sqs list-queues",
      },
    ],
    links: [{ label: "Amazon SQS Documentation", href: "https://docs.aws.amazon.com/sqs/" }],
  },
  sns: {
    title: "Amazon SNS",
    summary: "Fan out notifications and events to subscribed SQS queues, Lambda functions, or HTTP endpoints via pub/sub topics.",
    sections: [
      {
        heading: "Fan-out pattern",
        body: "Publish once to an SNS topic with multiple SQS subscriptions to decouple independent downstream processors.",
      },
      {
        heading: "CLI equivalent",
        body: "aws sns list-topics",
      },
    ],
    links: [{ label: "Amazon SNS Documentation", href: "https://docs.aws.amazon.com/sns/" }],
  },
  eventbridge: {
    title: "Amazon EventBridge",
    summary: "Route application and AWS service events using custom event buses, pattern rules, and cron/rate schedules.",
    sections: [
      {
        heading: "Pattern matching",
        body: "Rules filter incoming JSON events with event patterns before fanning them out to configured targets.",
      },
      {
        heading: "CLI equivalent",
        body: "aws events list-rules",
      },
    ],
    links: [{ label: "Amazon EventBridge Documentation", href: "https://docs.aws.amazon.com/eventbridge/" }],
  },
  stepfunctions: {
    title: "AWS Step Functions",
    summary: "Orchestrate multi-step serverless workflows using Amazon States Language (ASL) state machines.",
    sections: [
      {
        heading: "Execution history",
        body: "Trace input/output payloads at each state transition and configure Retry/Catch blocks for transient errors.",
      },
      {
        heading: "CLI equivalent",
        body: "aws stepfunctions list-state-machines",
      },
    ],
    links: [{ label: "AWS Step Functions Documentation", href: "https://docs.aws.amazon.com/step-functions/" }],
  },
  kinesis: {
    title: "Amazon Kinesis",
    summary: "Ingest and fan out real-time streaming data across Kinesis Data Streams and Firehose delivery streams.",
    sections: [
      {
        heading: "Shard throughput",
        body: "Distribute partition keys evenly to prevent hot shards and monitor iterator age for consumer lag.",
      },
      {
        heading: "CLI equivalent",
        body: "aws kinesis list-streams",
      },
    ],
    links: [{ label: "Amazon Kinesis Documentation", href: "https://docs.aws.amazon.com/kinesis/" }],
  },
  cloudtrail: {
    title: "AWS CloudTrail",
    summary: "Audit API calls, identity activity, and AccessDenied events across the account and manage audit trails.",
    sections: [
      {
        heading: "Investigation tip",
        body: "Filter Event history by error code or event source to quickly locate IAM denials or unexpected resource changes.",
      },
      {
        heading: "CLI equivalent",
        body: "aws cloudtrail lookup-events --max-results 20",
      },
    ],
    links: [{ label: "AWS CloudTrail Documentation", href: "https://docs.aws.amazon.com/cloudtrail/" }],
  },
  config: {
    title: "AWS Config",
    summary: "Record resource configuration snapshots and evaluate compliance continuously against managed or custom rules.",
    sections: [
      {
        heading: "Compliance evaluation",
        body: "Review non-compliant rules on the dashboard and ensure the configuration recorder is active for the region.",
      },
      {
        heading: "CLI equivalent",
        body: "aws configservice describe-config-rules",
      },
    ],
    links: [{ label: "AWS Config Documentation", href: "https://docs.aws.amazon.com/config/" }],
  },
  guardduty: {
    title: "Amazon GuardDuty",
    summary: "Detect suspicious activity and review prioritized security findings by severity across your detectors.",
    sections: [
      {
        heading: "Triage workflow",
        body: "Focus on High severity findings first, verify affected resource ARNs, and archive confirmed false positives.",
      },
      {
        heading: "CLI equivalent",
        body: "aws guardduty list-detectors",
      },
    ],
    links: [{ label: "Amazon GuardDuty Documentation", href: "https://docs.aws.amazon.com/guardduty/" }],
  },
  xray: {
    title: "AWS X-Ray",
    summary: "Visualize distributed service maps, trace waterfalls, latency bottlenecks, and filter groups.",
    sections: [
      {
        heading: "Trace inspection",
        body: "Drill from the service map into slow or errored traces to pinpoint downstream segment latency.",
      },
      {
        heading: "CLI equivalent",
        body: "aws xray get-groups",
      },
    ],
    links: [{ label: "AWS X-Ray Documentation", href: "https://docs.aws.amazon.com/xray/" }],
  },
  transitgateway: {
    title: "AWS Transit Gateway",
    summary: "Connect multiple VPCs in a hub-and-spoke L3 topology with attachments and dedicated route tables.",
    sections: [
      {
        heading: "Isolation & routing",
        body: "Associate attachments with separate TGW route tables to segment environments while sharing central egress or inspection VPCs.",
      },
      {
        heading: "CLI equivalent",
        body: "aws ec2 describe-transit-gateways",
      },
    ],
    links: [{ label: "Transit Gateway Documentation", href: "https://docs.aws.amazon.com/vpc/latest/tgw/" }],
  },
  acm: {
    title: "AWS Certificate Manager",
    summary: "Request, DNS-validate, and track TLS/SSL certificates for load balancers and CloudFront distributions.",
    sections: [
      {
        heading: "Validation records",
        body: "Create the required CNAME validation record in Route 53 so certificate status transitions from PENDING_VALIDATION to ISSUED.",
      },
      {
        heading: "CLI equivalent",
        body: "aws acm list-certificates",
      },
    ],
    links: [{ label: "ACM Documentation", href: "https://docs.aws.amazon.com/acm/" }],
  },
  wafv2: {
    title: "AWS WAF",
    summary: "Protect web applications with Web ACLs, IP sets, rule priorities, and Application Load Balancer associations.",
    sections: [
      {
        heading: "Rule evaluation",
        body: "Rules execute in ascending priority order; start new rules in Count mode to verify traffic before switching to Block.",
      },
      {
        heading: "CLI equivalent",
        body: "aws wafv2 list-web-acls --scope REGIONAL",
      },
    ],
    links: [{ label: "AWS WAF Documentation", href: "https://docs.aws.amazon.com/waf/" }],
  },
  autoscaling: {
    title: "EC2 Auto Scaling",
    summary: "Maintain fleet capacity and high availability with launch templates, Auto Scaling groups, and scaling policies.",
    sections: [
      {
        heading: "Capacity bounds",
        body: "Desired capacity is always constrained between MinSize and MaxSize across the selected VPC subnets.",
      },
      {
        heading: "CLI equivalent",
        body: "aws autoscaling describe-auto-scaling-groups",
      },
    ],
    links: [{ label: "EC2 Auto Scaling Documentation", href: "https://docs.aws.amazon.com/autoscaling/" }],
  },
  glue: {
    title: "AWS Glue",
    summary: "Manage Data Catalog databases, table schemas, crawlers, and ETL jobs for S3 analytics pipelines.",
    sections: [
      {
        heading: "Catalog alignment",
        body: "Ensure table S3 locations and column types match your source datasets so Athena queries parse partitions accurately.",
      },
      {
        heading: "CLI equivalent",
        body: "aws glue get-databases",
      },
    ],
    links: [{ label: "AWS Glue Documentation", href: "https://docs.aws.amazon.com/glue/" }],
  },
  athena: {
    title: "Amazon Athena",
    summary: "Run interactive SQL queries over S3 datasets cataloged in AWS Glue with saved queries and workgroups.",
    sections: [
      {
        heading: "Query output",
        body: "Every workgroup should configure an S3 output location to store query result CSVs and metadata.",
      },
      {
        heading: "CLI equivalent",
        body: "aws athena list-work-groups",
      },
    ],
    links: [{ label: "Amazon Athena Documentation", href: "https://docs.aws.amazon.com/athena/" }],
  },
  opensearch: {
    title: "Amazon OpenSearch Service",
    summary: "Operate search and log analytics domains with cluster configuration and index health visibility.",
    sections: [
      {
        heading: "Domain security",
        body: "Restrict access policies to trusted VPC CIDRs or IAM principals and enable encryption at rest for sensitive logs.",
      },
      {
        heading: "CLI equivalent",
        body: "aws opensearch list-domain-names",
      },
    ],
    links: [{ label: "OpenSearch Service Documentation", href: "https://docs.aws.amazon.com/opensearch-service/" }],
  },
  codecommit: {
    title: "AWS CodeCommit",
    summary: "Host managed Git source repositories, inspect branches, browse files, and review commit history.",
    sections: [
      {
        heading: "Branching",
        body: "Connect repository branches directly to CodeBuild projects and CodePipeline source stages.",
      },
      {
        heading: "CLI equivalent",
        body: "aws codecommit list-repositories",
      },
    ],
    links: [{ label: "AWS CodeCommit Documentation", href: "https://docs.aws.amazon.com/codecommit/" }],
  },
  codebuild: {
    title: "AWS CodeBuild",
    summary: "Configure CI build projects, buildspec commands, and inspect historical build phases and logs.",
    sections: [
      {
        heading: "Build failures",
        body: "Open the failed build execution and inspect phase durations and log output to isolate failing commands.",
      },
      {
        heading: "CLI equivalent",
        body: "aws codebuild list-projects",
      },
    ],
    links: [{ label: "AWS CodeBuild Documentation", href: "https://docs.aws.amazon.com/codebuild/" }],
  },
  codepipeline: {
    title: "AWS CodePipeline",
    summary: "Automate continuous delivery pipelines across source, build, test, and deploy stages.",
    sections: [
      {
        heading: "Stage transitions",
        body: "Verify artifact stores and stage IAM role permissions whenever an action fails during execution.",
      },
      {
        heading: "CLI equivalent",
        body: "aws codepipeline list-pipelines",
      },
    ],
    links: [{ label: "AWS CodePipeline Documentation", href: "https://docs.aws.amazon.com/codepipeline/" }],
  },
  backup: {
    title: "AWS Backup",
    summary: "Centralize backup vaults, scheduled backup plans, recovery points, and on-demand backup/restore jobs.",
    sections: [
      {
        heading: "Recovery readiness",
        body: "Test restore jobs regularly into isolated subnets or target resource IDs to validate recovery point integrity.",
      },
      {
        heading: "CLI equivalent",
        body: "aws backup list-backup-vaults",
      },
    ],
    links: [{ label: "AWS Backup Documentation", href: "https://docs.aws.amazon.com/aws-backup/" }],
  },
  efs: {
    title: "Amazon EFS",
    summary: "Provision Elastic File System volumes with VPC mount targets and POSIX access points.",
    sections: [
      {
        heading: "Mount target networking",
        body: "Create mount targets in each Availability Zone where compute workloads run, allowing inbound TCP port 2049.",
      },
      {
        heading: "CLI equivalent",
        body: "aws efs describe-file-systems",
      },
    ],
    links: [{ label: "Amazon EFS Documentation", href: "https://docs.aws.amazon.com/efs/" }],
  },
  appsync: {
    title: "AWS AppSync",
    summary: "Build managed GraphQL APIs with schemas, API keys, and data sources.",
    sections: [{ heading: "CLI equivalent", body: "aws appsync list-graphql-apis" }],
    links: [{ label: "AWS AppSync Documentation", href: "https://docs.aws.amazon.com/appsync/" }],
  },
  ses: {
    title: "Amazon SES",
    summary: "Verify email identities, configure configuration sets, and send outbound messages.",
    sections: [{ heading: "CLI equivalent", body: "aws sesv2 list-email-identities" }],
    links: [{ label: "Amazon SES Documentation", href: "https://docs.aws.amazon.com/ses/" }],
  },
  msk: {
    title: "Amazon MSK",
    summary: "Manage Apache Kafka clusters with IAM authentication.",
    sections: [{ heading: "CLI equivalent", body: "aws kafka list-clusters-v2" }],
    links: [{ label: "Amazon MSK Documentation", href: "https://docs.aws.amazon.com/msk/" }],
  },
  mq: {
    title: "Amazon MQ",
    summary: "Provision managed ActiveMQ and RabbitMQ message brokers.",
    sections: [{ heading: "CLI equivalent", body: "aws mq list-brokers" }],
    links: [{ label: "Amazon MQ Documentation", href: "https://docs.aws.amazon.com/amazon-mq/" }],
  },
  codedeploy: {
    title: "AWS CodeDeploy",
    summary: "Automate application deployments across compute platforms.",
    sections: [{ heading: "CLI equivalent", body: "aws deploy list-applications" }],
    links: [{ label: "AWS CodeDeploy Documentation", href: "https://docs.aws.amazon.com/codedeploy/" }],
  },
  batch: {
    title: "AWS Batch",
    summary: "Run batch compute jobs using compute environments, queues, and job definitions.",
    sections: [{ heading: "CLI equivalent", body: "aws batch describe-compute-environments" }],
    links: [{ label: "AWS Batch Documentation", href: "https://docs.aws.amazon.com/batch/" }],
  },
  redshift: {
    title: "Amazon Redshift",
    summary: "Deploy and manage cloud data warehouse clusters.",
    sections: [{ heading: "CLI equivalent", body: "aws redshift describe-clusters" }],
    links: [{ label: "Amazon Redshift Documentation", href: "https://docs.aws.amazon.com/redshift/" }],
  },
  appconfig: {
    title: "AWS AppConfig",
    summary: "Manage dynamic application configuration and feature flag rollouts.",
    sections: [{ heading: "CLI equivalent", body: "aws appconfig list-applications" }],
    links: [{ label: "AWS AppConfig Documentation", href: "https://docs.aws.amazon.com/appconfig/" }],
  },
  sso: {
    title: "IAM Identity Center",
    summary: "Manage multi-account SSO users, groups, permission sets, and account assignments.",
    sections: [{ heading: "CLI equivalent", body: "aws sso-admin list-instances" }],
    links: [{ label: "IAM Identity Center Documentation", href: "https://docs.aws.amazon.com/singlesignon/" }],
  },
  billing: {
    title: "Billing & Cost Management",
    summary: "Inspect live estimated spend in Cost Explorer, set Budgets, and check Free Tier usage.",
    sections: [{ heading: "Global service", body: "Cost Explorer and Budgets always evaluate in us-east-1." }],
    links: [{ label: "AWS Billing Documentation", href: "https://docs.aws.amazon.com/cost-management/" }],
  },
  "resource-groups": {
    title: "Resource Groups & Tag Editor",
    summary: "Query and tag resources across services from a single control plane.",
    sections: [{ heading: "CLI equivalent", body: "aws resourcegroupstaggingapi get-resources" }],
    links: [{ label: "AWS Resource Groups Documentation", href: "https://docs.aws.amazon.com/ARG/" }],
  },
  ram: {
    title: "AWS RAM",
    summary: "Share subnets and Transit Gateways across accounts, OUs, or the entire Organization.",
    sections: [{ heading: "CLI equivalent", body: "aws ram get-resource-shares --resource-owner SELF" }],
    links: [{ label: "AWS RAM Documentation", href: "https://docs.aws.amazon.com/ram/" }],
  },
  securityhub: {
    title: "AWS Security Hub",
    summary: "Evaluate live FSBP and CIS controls, suppress findings, and track posture score.",
    sections: [{ heading: "CLI equivalent", body: "aws securityhub get-findings" }],
    links: [{ label: "AWS Security Hub Documentation", href: "https://docs.aws.amazon.com/securityhub/" }],
  },
  bedrock: {
    title: "Amazon Bedrock",
    summary: "Browse foundation models, manage guardrails and inference profiles, and test prompts via Converse.",
    sections: [{ heading: "CLI equivalent", body: "aws bedrock list-foundation-models" }],
    links: [{ label: "Amazon Bedrock Documentation", href: "https://docs.aws.amazon.com/bedrock/" }],
  },
  iot: {
    title: "AWS IoT Core",
    summary: "Manage IoT things, device shadows, X.509 certificates, policies, SQL topic rules, and MQTT publishing.",
    sections: [{ heading: "CLI equivalent", body: "aws iot list-things" }],
    links: [{ label: "AWS IoT Core Documentation", href: "https://docs.aws.amazon.com/iot/" }],
  },
  codeartifact: {
    title: "AWS CodeArtifact",
    summary: "Manage domains, repositories, authorization tokens, and packages for npm, pip, and maven.",
    sections: [{ heading: "CLI equivalent", body: "aws codeartifact list-domains" }],
    links: [{ label: "AWS CodeArtifact Documentation", href: "https://docs.aws.amazon.com/codeartifact/" }],
  },
  verifiedpermissions: {
    title: "Amazon Verified Permissions",
    summary: "Author Cedar policies and schemas in policy stores and evaluate decisions live with IsAuthorized.",
    sections: [{ heading: "CLI equivalent", body: "aws verifiedpermissions list-policy-stores" }],
    links: [{ label: "Amazon Verified Permissions Documentation", href: "https://docs.aws.amazon.com/verifiedpermissions/" }],
  },
  lakeformation: {
    title: "AWS Lake Formation",
    summary: "Configure data lake settings, register S3 locations, manage permissions, and define LF-Tags over Glue.",
    sections: [{ heading: "CLI equivalent", body: "aws lakeformation get-data-lake-settings" }],
    links: [{ label: "AWS Lake Formation Documentation", href: "https://docs.aws.amazon.com/lake-formation/" }],
  },
  globalaccelerator: {
    title: "AWS Global Accelerator",
    summary: "Create global static IP accelerators, listeners, and regional endpoint groups.",
    sections: [{ heading: "CLI equivalent", body: "aws globalaccelerator list-accelerators --region us-west-2" }],
    links: [{ label: "AWS Global Accelerator Documentation", href: "https://docs.aws.amazon.com/global-accelerator/" }],
  },
  datasync: {
    title: "AWS DataSync",
    summary: "Configure automated data transfer tasks, S3/EFS locations, and DataSync agents.",
    sections: [{ heading: "CLI equivalent", body: "aws datasync list-tasks" }],
    links: [{ label: "AWS DataSync Documentation", href: "https://docs.aws.amazon.com/datasync/" }],
  },
  transfer: {
    title: "AWS Transfer Family",
    summary: "Manage SFTP, FTPS, and FTP file transfer servers, users, and SSH public keys.",
    sections: [{ heading: "CLI equivalent", body: "aws transfer list-servers" }],
    links: [{ label: "AWS Transfer Family Documentation", href: "https://docs.aws.amazon.com/transfer/" }],
  },
  servicecatalog: {
    title: "AWS Service Catalog",
    summary: "Organize portfolios, products, and provisioned products for self-service governance.",
    sections: [{ heading: "CLI equivalent", body: "aws servicecatalog list-portfolios" }],
    links: [{ label: "AWS Service Catalog Documentation", href: "https://docs.aws.amazon.com/servicecatalog/" }],
  },
  elasticbeanstalk: {
    title: "AWS Elastic Beanstalk",
    summary: "Create and manage PaaS applications and environments.",
    sections: [{ heading: "CLI equivalent", body: "aws elasticbeanstalk describe-applications" }],
    links: [{ label: "AWS Elastic Beanstalk Documentation", href: "https://docs.aws.amazon.com/elasticbeanstalk/" }],
  },
  cloudhsmv2: {
    title: "AWS CloudHSM",
    summary: "Manage dedicated hardware security module clusters and backups.",
    sections: [{ heading: "CLI equivalent", body: "aws cloudhsmv2 describe-clusters" }],
    links: [{ label: "AWS CloudHSM Documentation", href: "https://docs.aws.amazon.com/cloudhsm/" }],
  },
  docdb: {
    title: "Amazon DocumentDB",
    summary: "Launch MongoDB-compatible document database clusters backed by real Docker containers.",
    sections: [{ heading: "CLI equivalent", body: "aws docdb describe-db-clusters" }],
    links: [{ label: "Amazon DocumentDB Documentation", href: "https://docs.aws.amazon.com/documentdb/" }],
  },
  memorydb: {
    title: "Amazon MemoryDB",
    summary: "Launch durable Valkey/Redis-compatible clusters with ACLs, users, and snapshots.",
    sections: [{ heading: "CLI equivalent", body: "aws memorydb describe-clusters" }],
    links: [{ label: "Amazon MemoryDB Documentation", href: "https://docs.aws.amazon.com/memorydb/" }],
  },
  acmpca: {
    title: "AWS Private Certificate Authority",
    summary: "Create and manage private root and subordinate certificate authorities, issue end-entity X.509 certificates, and track revocation lists.",
    sections: [{ heading: "CLI equivalent", body: "aws acm-pca list-certificate-authorities" }],
    links: [{ label: "AWS Private CA User Guide", href: "https://docs.aws.amazon.com/privateca/latest/userguide/PcaWelcome.html" }],
  },
  accessanalyzer: {
    title: "IAM Access Analyzer",
    summary: "Identify unintended external access to resources using automated policy reasoning and validate IAM policy syntax and best practices.",
    sections: [{ heading: "CLI equivalent", body: "aws accessanalyzer list-analyzers" }],
    links: [{ label: "IAM Access Analyzer Guide", href: "https://docs.aws.amazon.com/IAM/latest/UserGuide/what-is-access-analyzer.html" }],
  },
  cloudmap: {
    title: "AWS Cloud Map",
    summary: "Register application resources such as microservice instances under custom names and discover healthy endpoints via DNS or API.",
    sections: [{ heading: "CLI equivalent", body: "aws servicediscovery list-namespaces" }],
    links: [{ label: "AWS Cloud Map Developer Guide", href: "https://docs.aws.amazon.com/cloud-map/latest/dg/what-is-cloud-map.html" }],
  },
  dms: {
    title: "AWS Database Migration Service",
    summary: "Create replication instances, configure source and target endpoints, test connectivity, and run full-load or CDC migration tasks.",
    sections: [{ heading: "CLI equivalent", body: "aws dms describe-replication-tasks" }],
    links: [{ label: "AWS DMS User Guide", href: "https://docs.aws.amazon.com/dms/latest/userguide/Welcome.html" }],
  },
  networkfirewall: {
    title: "AWS Network Firewall",
    summary: "Deploy stateful and stateless network inspection firewalls, policies, and rule groups to protect traffic across your Amazon VPCs.",
    sections: [{ heading: "CLI equivalent", body: "aws network-firewall list-firewalls" }],
    links: [{ label: "AWS Network Firewall Developer Guide", href: "https://docs.aws.amazon.com/network-firewall/latest/developerguide/what-is-aws-network-firewall.html" }],
  },
  "application-autoscaling": {
    title: "AWS Application Auto Scaling",
    summary: "Configure scalable targets, target tracking or step scaling policies, and scheduled actions across ECS, DynamoDB, RDS, and Lambda.",
    sections: [{ heading: "CLI equivalent", body: "aws application-autoscaling describe-scalable-targets --service-namespace ecs" }],
    links: [{ label: "Application Auto Scaling User Guide", href: "https://docs.aws.amazon.com/autoscaling/application/userguide/what-is-application-autoscaling.html" }],
  },
  neptune: {
    title: "Amazon Neptune",
    summary: "Create and manage graph database clusters, writer and reader instances, cluster snapshots, and DB subnet groups.",
    sections: [{ heading: "CLI equivalent", body: "aws neptune describe-db-clusters" }],
    links: [{ label: "Amazon Neptune User Guide", href: "https://docs.aws.amazon.com/neptune/latest/userguide/intro.html" }],
  },
  swf: {
    title: "Amazon Simple Workflow Service",
    summary: "Register workflow domains and types, start executions, and inspect decision and activity event histories.",
    sections: [{ heading: "CLI equivalent", body: "aws swf list-domains --registration-status REGISTERED" }],
    links: [{ label: "Amazon SWF Developer Guide", href: "https://docs.aws.amazon.com/amazonswf/latest/developerguide/swf-welcome.html" }],
  },
  kinesisanalyticsv2: {
    title: "Amazon Managed Service for Apache Flink",
    summary: "Build, run, monitor, and snapshot Apache Flink streaming analytics applications.",
    sections: [{ heading: "CLI equivalent", body: "aws kinesisanalyticsv2 list-applications" }],
    links: [{ label: "Managed Service for Apache Flink Guide", href: "https://docs.aws.amazon.com/managed-flink/latest/java/what-is.html" }],
  },
  account: {
    title: "AWS Account Management",
    summary: "Manage your AWS account name, primary and alternate contacts, and opt-in AWS Region status.",
    sections: [{ heading: "CLI equivalent", body: "aws account list-regions" }],
    links: [{ label: "AWS Account Management Reference", href: "https://docs.aws.amazon.com/accounts/latest/reference/welcome-account-management.html" }],
  },
};

function humanize(value: string): string {
  return value
    .split("-")
    .filter(Boolean)
    .map((part) => part[0].toUpperCase() + part.slice(1))
    .join(" ");
}

export function getHelpContent(service: string, view: string): HelpPanelSpec {
  const svc = service.toLowerCase().trim();
  const vw = view.toLowerCase().trim();
  const exactKey = `${svc}/${vw}`;
  const exact = Object.hasOwn(VIEW_HELP, exactKey) ? VIEW_HELP[exactKey] : undefined;
  if (exact) return exact;

  const byService = Object.hasOwn(SERVICE_HELP, svc) ? SERVICE_HELP[svc] : undefined;
  if (byService) return byService;

  const label = svc && svc !== "unknown" ? `${humanize(svc)} (${humanize(vw || "overview")})` : "AWS Arena Console Help";
  return {
    title: label,
    summary: "Contextual documentation and CLI hints for the active console view.",
    sections: [
      {
        heading: "Quick navigation",
        body: "Use the Services menu or press Alt+S to search across services, views, and live resources in your active region.",
      },
      {
        heading: "Troubleshooting with CLI",
        body: "Copy the session environment exports from the account menu to inspect resources directly with the AWS CLI or open CloudShell from the top bar.",
      },
    ],
    links: [
      { label: "AWS Documentation Home", href: "https://docs.aws.amazon.com/" },
    ],
  };
}
