package study

// DecisionRow represents a concise architecture tradeoff row in a Study Guide chapter.
type DecisionRow struct {
	Scenario string `json:"scenario"`
	Choice   string `json:"choice"`
	Why      string `json:"why"`
}

// GuideChapter covers a single exam domain with key concepts, decision table, CLI cheatsheet, and linked labs.
type GuideChapter struct {
	ID                 string        `json:"id"`
	Title              string        `json:"title"`
	WeightPercent      int           `json:"weight_percent"`
	Summary            string        `json:"summary"`
	KeyConcepts        []string      `json:"key_concepts"`
	DecisionTable      []DecisionRow `json:"decision_table"`
	CLICheatsheet      []string      `json:"cli_cheatsheet"`
	RelatedScenarioIDs []string      `json:"related_scenario_ids"`
}

// TrackGuide holds metadata and chapters for an AWS certification track.
type TrackGuide struct {
	Code           string         `json:"code"`
	Title          string         `json:"title"`
	Level          string         `json:"level"`
	PassingScore   int            `json:"passing_score"`
	PassingPercent float64        `json:"passing_percent"`
	ExamMinutes    int            `json:"exam_minutes"`
	Overview       string         `json:"overview"`
	Chapters       []GuideChapter `json:"chapters"`
}

var curatedGuides = []TrackGuide{
	{
		Code:           "SAA-C03",
		Title:          "Solutions Architect – Associate",
		Level:          "Associate",
		PassingScore:   720,
		PassingPercent: 72,
		ExamMinutes:    130,
		Overview:       "Design resilient, secure, high-performing, and cost-optimized distributed systems across VPC networking, storage, compute, data analytics, and decoupling services.",
		Chapters: []GuideChapter{
			{
				ID:            "saa-networking",
				Title:         "Resilient VPC Networking & Edge Access",
				WeightPercent: 30,
				Summary:       "Master subnet routing, stateless NACLs vs stateful Security Groups, private API reachability via VPC Endpoints, NAT egress, VPC Peering, Route 53 private DNS, and ACM validation.",
				KeyConcepts: []string{
					"Security Groups are stateful (return traffic automatically allowed); NACLs are stateless and require explicit ephemeral return ports (1024-65535).",
					"Gateway VPC Endpoints (S3, DynamoDB) inject prefix-list routes into route tables at zero data-processing cost; Interface Endpoints use ENIs with Private DNS.",
					"VPC Peering is non-transitive and requires explicit route table entries on BOTH sides plus acceptor approval.",
					"ACM public certificates auto-validate via Route 53 CNAME records and bind natively to ALB/CloudFront.",
				},
				DecisionTable: []DecisionRow{
					{Scenario: "Private EC2 needs S3 without internet", Choice: "S3 Gateway VPC Endpoint", Why: "Free, route-table driven, keeps traffic on the AWS backbone."},
					{Scenario: "Block a specific malicious IP at subnet boundary", Choice: "Network ACL Deny Rule", Why: "Security Groups only support Allow rules; NACLs evaluate Deny rules in ascending order."},
					{Scenario: "Internal app-to-app discovery across VPCs", Choice: "Route 53 Private Hosted Zone", Why: "Resolves internal DNS names only within associated VPCs."},
				},
				CLICheatsheet: []string{
					"aws ec2 create-vpc-endpoint --vpc-id vpc-xxx --service-name com.amazonaws.us-east-1.s3 --route-table-ids rtb-xxx",
					"aws ec2 replace-network-acl-entry --network-acl-id acl-xxx --rule-number 100 --protocol tcp --port-range From=1024,To=65535 --rule-action allow --egress --cidr-block 0.0.0.0/0",
					"aws route53 associate-vpc-with-hosted-zone --hosted-zone-id ZXXX --vpc VPCRegion=us-east-1,VPCId=vpc-xxx",
				},
				RelatedScenarioIDs: []string{
					"m1-broken-nacl-sg-web",
					"m1-private-s3-vpce",
					"m5-saa-nat-private-egress",
					"m5-saa-vpc-peering-blackhole",
					"m15-saa-acm-route53-dns-validation",
				},
			},
			{
				ID:            "saa-storage",
				Title:         "Storage Durability, Encryption & Shared Access",
				WeightPercent: 26,
				Summary:       "Choose the right storage tier among S3, EBS, and EFS while enforcing Block Public Access, Versioning, KMS encryption policies, and POSIX access points.",
				KeyConcepts: []string{
					"S3 Block Public Access overrides permissive bucket policies and ACLs at account or bucket scope.",
					"S3 Versioning protects against accidental overwrites and deletes by retaining immutable object versions and delete markers.",
					"Amazon EFS provides multi-AZ POSIX NFS storage accessible via subnet Mount Targets protected by Security Groups (TCP 2049) and Access Points.",
					"An explicit Deny in an S3 bucket policy or KMS key policy overrides every IAM Allow in the same account.",
				},
				DecisionTable: []DecisionRow{
					{Scenario: "Shared POSIX filesystem across EC2/ECS in multiple AZs", Choice: "Amazon EFS + Access Points", Why: "NFSv4 elastic filesystem with per-app POSIX UID/GID enforcement."},
					{Scenario: "Prevent accidental deletion of versioned backups", Choice: "S3 Versioning + Block Public Access", Why: "Retains object history and blocks unintended public exposure."},
					{Scenario: "Fine-grained key rotation and decrypt auditing", Choice: "Customer-managed KMS Key", Why: "Supports key policies, aliases, automatic rotation, and CloudTrail logging."},
				},
				CLICheatsheet: []string{
					"aws s3api put-public-access-block --bucket my-bucket --public-access-block-configuration BlockPublicAcls=true,IgnorePublicAcls=true,BlockPublicPolicy=true,RestrictPublicBuckets=true",
					"aws s3api put-bucket-versioning --bucket my-bucket --versioning-configuration Status=Enabled",
					"aws efs modify-mount-target-security-groups --mount-target-id fsmt-xxx --security-groups sg-xxx",
				},
				RelatedScenarioIDs: []string{
					"m5-saa-s3-kms-decrypt-policy",
					"m15-saa-s3-public-access-block-versioning",
					"m15-saa-efs-mount-target-sg",
					"m15-saa-efs-access-point-posix",
				},
			},
			{
				ID:            "saa-compute-ha",
				Title:         "High-Performing Compute, Load Balancing & Scaling",
				WeightPercent: 24,
				Summary:       "Combine Application Load Balancers, path-based routing, Auto Scaling Groups, and Launch Templates to build self-healing multi-AZ web tiers.",
				KeyConcepts: []string{
					"ALB operates at Layer 7 supporting host/path routing rules, fixed responses, and target group health checks.",
					"Auto Scaling Groups reference versioned Launch Templates ($Latest, $Default, or numeric) and automatically register instances with ELBv2 target groups.",
					"Target group health check failures mark targets unhealthy if either the EC2 Security Group blocks the ALB or the listener/path returns non-2xx.",
				},
				DecisionTable: []DecisionRow{
					{Scenario: "Route /api/* and /static/* to separate backends", Choice: "ALB Path-Based Listener Rules", Why: "Single ingress endpoint with L7 content routing and health checks."},
					{Scenario: "Maintain minimum fleet capacity after instance failure", Choice: "Auto Scaling Group + Launch Template", Why: "Replaces unhealthy instances automatically and registers with target group."},
				},
				CLICheatsheet: []string{
					"aws elbv2 create-rule --listener-arn arn:... --priority 10 --conditions Field=path-pattern,Values='/api/*' --actions Type=forward,TargetGroupArn=arn:...",
					"aws autoscaling set-desired-capacity --auto-scaling-group-name web-asg --desired-capacity 2",
				},
				RelatedScenarioIDs: []string{
					"m3-alb-unhealthy-target-sg",
					"m5-saa-alb-path-routing-rule",
					"m15-saa-asg-scale-and-tg-attach",
				},
			},
			{
				ID:            "saa-analytics",
				Title:         "Streaming Ingestion & Serverless Data Analytics",
				WeightPercent: 20,
				Summary:       "Build zero-ops data pipelines using Kinesis Data Firehose, AWS Glue Data Catalog, Amazon Athena SQL over S3, and OpenSearch for log and search analytics.",
				KeyConcepts: []string{
					"Kinesis Data Firehose buffers and delivers streaming records directly to S3, OpenSearch, or HTTP destinations without managing shard consumers.",
					"AWS Glue Data Catalog stores table schemas and S3 locations so Athena can query raw data in-place with standard SQL.",
					"Amazon Athena workgroups isolate query output locations, byte-scan limits, and team cost attribution.",
				},
				DecisionTable: []DecisionRow{
					{Scenario: "Zero-code delivery of streaming events to S3", Choice: "Kinesis Data Firehose", Why: "Fully managed buffering, compression, and S3 batch delivery."},
					{Scenario: "Ad-hoc SQL analytics over S3 parquet/CSV without servers", Choice: "Glue Data Catalog + Athena", Why: "Schema-on-read serverless Presto/Trino engine paying per TB scanned."},
					{Scenario: "Full-text search and real-time operational dashboards", Choice: "Amazon OpenSearch Service", Why: "Inverted indexing and aggregations across high-volume event logs."},
				},
				CLICheatsheet: []string{
					"aws glue create-table --database-name analytics --table-input '{...}'",
					"aws athena start-query-execution --query-string 'SELECT * FROM logs LIMIT 10' --work-group analytics-wg",
					"aws opensearch list-domain-names",
				},
				RelatedScenarioIDs: []string{
					"m15-saa-firehose-s3-delivery",
					"m15-saa-glue-catalog-database-table",
					"m15-saa-athena-workgroup-query",
					"m15-saa-opensearch-domain-provision",
				},
			},
		},
	},
	{
		Code:           "SOA-C03",
		Title:          "CloudOps Engineer – Associate",
		Level:          "Associate",
		PassingScore:   720,
		PassingPercent: 72,
		ExamMinutes:    130,
		Overview:       "Operate, monitor, remediate, automate, and protect production AWS workloads with CloudWatch, Systems Manager, IAM boundaries, Backup, Launch Templates, and CloudFormation.",
		Chapters: []GuideChapter{
			{
				ID:            "soa-monitoring",
				Title:         "Monitoring, Logging & Metric Filters",
				WeightPercent: 32,
				Summary:       "Establish proactive alerting using CloudWatch Log Groups, retention policies, metric filters, and metric alarms backed by SNS notifications.",
				KeyConcepts: []string{
					"Log groups default to Never Expire; set explicit retention policies to control storage cost and compliance.",
					"CloudWatch Logs Metric Filters extract numeric metrics from structured/unstructured log patterns (e.g., ERROR counts) and feed CloudWatch Alarms.",
					"Alarms transition across OK, INSUFFICIENT_DATA, and ALARM based on evaluation periods and threshold comparisons.",
				},
				DecisionTable: []DecisionRow{
					{Scenario: "Alert when application logs emit >5 HTTP 5xx in 5 minutes", Choice: "Metric Filter + CloudWatch Alarm", Why: "Turns log streams into time-series metrics with threshold notifications."},
					{Scenario: "Cut CloudWatch Logs storage costs automatically", Choice: "PutRetentionPolicy (e.g. 30 days)", Why: "Automatically expires log events older than retention window."},
				},
				CLICheatsheet: []string{
					"aws logs put-retention-policy --log-group-name /aws/app/api --retention-in-days 30",
					"aws logs put-metric-filter --log-group-name /aws/app/api --filter-name ErrorCount --filter-pattern ERROR --metric-transformations metricName=Errors,metricNamespace=App,metricValue=1",
					"aws cloudwatch put-metric-alarm --alarm-name HighCPU --namespace AWS/EC2 --metric-name CPUUtilization --statistic Average --period 300 --evaluation-periods 2 --threshold 80 --comparison-operator GreaterThanOrEqualToThreshold",
				},
				RelatedScenarioIDs: []string{
					"m5-soa-cloudwatch-logs-group-audit",
					"m15-soa-cloudwatch-metric-alarm",
					"m15-soa-logs-retention-metric-filter",
				},
			},
			{
				ID:            "soa-provisioning",
				Title:         "Provisioning, Launch Templates & CloudFormation",
				WeightPercent: 28,
				Summary:       "Eliminate manual drift using EC2 Launch Template versions, EBS lifecycle hygiene, and safe CloudFormation Change Sets before applying stack updates.",
				KeyConcepts: []string{
					"Launch Templates support immutable numbered versions and dynamic pointers ($Latest and $Default).",
					"CloudFormation Change Sets preview resource additions, modifications, and replacements before executing updates on production stacks.",
					"Unattached EBS volumes incur ongoing storage billing and should be snapshotted or re-attached cleanly.",
				},
				DecisionTable: []DecisionRow{
					{Scenario: "Preview impact of template change before updating live stack", Choice: "CloudFormation Change Set", Why: "Generates explicit resource diff and requires deliberate ExecuteChangeSet."},
					{Scenario: "Standardize EC2 AMI/SG/instance profile across updates", Choice: "EC2 Launch Template Version", Why: "Versioned configuration consumed by Auto Scaling and RunInstances."},
				},
				CLICheatsheet: decisionRowCLI(),
				RelatedScenarioIDs: []string{
					"m5-soa-ebs-unattached-volume",
					"m15-soa-ec2-launch-template-version",
					"m15-soa-cloudformation-changeset-execute",
				},
			},
			{
				ID:            "soa-backup-security",
				Title:         "Backup, IAM Boundaries & Operational Access",
				WeightPercent: 40,
				Summary:       "Implement centralized AWS Backup plans and selections, enforce least-privilege IAM permissions boundaries, and manage runtime config via SSM Parameter Store and Secrets Manager.",
				KeyConcepts: []string{
					"AWS Backup separates Vault (encrypted recovery point storage), Plan (schedule/retention rules), and Selection (IAM role + resource ARNs/tags).",
					"An IAM Permissions Boundary caps maximum effective permissions of a role/user without granting permissions by itself.",
					"Use SSM Parameter Store for hierarchical app config and Secrets Manager for credentials requiring rotation.",
				},
				DecisionTable: []DecisionRow{
					{Scenario: "Allow developers to create roles that cannot escalate to admin", Choice: "IAM Permissions Boundary", Why: "Intersects identity policy with boundary so max privilege is capped."},
					{Scenario: "Automated daily backups across EBS, EFS, DynamoDB, RDS", Choice: "AWS Backup Plan + Vault", Why: "Single policy engine for cross-service recovery point retention."},
				},
				CLICheatsheet: []string{
					"aws backup create-backup-vault --backup-vault-name prod-vault",
					"aws ssm get-parameter --name /prod/app/db-host --with-decryption",
					"aws iam put-role-permissions-boundary --role-name app-role --permissions-boundary arn:aws:iam::111111111111:policy/DevBoundary",
				},
				RelatedScenarioIDs: []string{
					"m3-rds-secrets-ssm-audit",
					"m5-soa-iam-permissions-boundary",
					"m5-soa-ssm-parameter-secret-access",
					"m15-soa-backup-vault-plan-selection",
				},
			},
		},
	},
	{
		Code:           "DVA-C03",
		Title:          "Developer – Associate",
		Level:          "Associate",
		PassingScore:   720,
		PassingPercent: 72,
		ExamMinutes:    130,
		Overview:       "Develop, deploy, instrument, and debug serverless, event-driven, containerized, and CI/CD applications on AWS using Lambda, API Gateway, DynamoDB, Step Functions, X-Ray, and Code* tools.",
		Chapters: []GuideChapter{
			{
				ID:            "dva-serverless",
				Title:         "Lambda, API Gateway & Cognito",
				WeightPercent: 32,
				Summary:       "Ship resilient serverless APIs using Lambda versions, aliases, reserved concurrency, Function URLs, resource-based invocation policies, and Cognito app clients.",
				KeyConcepts: []string{
					"API Gateway requires an explicit lambda:InvokeFunction resource-based policy on the target Lambda function.",
					"Lambda Aliases (e.g., prod) point to immutable published versions, enabling instant rollback and traffic shifting.",
					"Reserved concurrency guarantees capacity for a critical function and prevents runaway invocations (0 throttles all invokes).",
					"Function URLs expose an HTTPS endpoint directly on Lambda with either AWS_IAM or NONE auth.",
				},
				DecisionTable: []DecisionRow{
					{Scenario: "Stable invocation ARN with zero-downtime version rollback", Choice: "Lambda Version + Alias", Why: "Callers reference the alias while pointer switches between immutable versions."},
					{Scenario: "Dedicated HTTPS endpoint for a webhook without API Gateway", Choice: "Lambda Function URL", Why: "Built-in HTTPS URL with CORS and IAM or public auth."},
				},
				CLICheatsheet: []string{
					"aws lambda publish-version --function-name orders-fn",
					"aws lambda create-alias --function-name orders-fn --name prod --function-version 1",
					"aws lambda create-function-url-config --function-name orders-fn --auth-type AWS_IAM",
				},
				RelatedScenarioIDs: []string{
					"m3-lambda-vpc-vpce-s3",
					"m5-dva-apigw-lambda-permission",
					"m5-dva-cognito-app-client",
					"m15-dva-lambda-alias-concurrency",
					"m15-dva-lambda-function-url",
				},
			},
			{
				ID:            "dva-integration",
				Title:         "Messaging, Orchestration & Event Scheduling",
				WeightPercent: 28,
				Summary:       "Decouple microservices with SNS-to-SQS fan-out, Lambda Event Source Mappings, Kinesis streams, DynamoDB VPCEs, Step Functions, and EventBridge Scheduler.",
				KeyConcepts: []string{
					"SNS-to-SQS fan-out delivers one event to multiple independent consumer queues with built-in retry and DLQ isolation.",
					"EventBridge Scheduler supports cron, rate, and one-time schedules with flexible time windows and target IAM roles.",
					"Step Functions orchestrates multi-step ASL workflows with Retry, Catch, Choice, and Parallel states.",
				},
				DecisionTable: []DecisionRow{
					{Scenario: "Deliver one order event to billing, shipping, and analytics", Choice: "SNS Topic + SQS Subscriptions", Why: "Fan-out decouples consumers so slow queues never block publishers."},
					{Scenario: "Coordinate stateful retries across Lambda and SQS steps", Choice: "AWS Step Functions", Why: "Visual state machine with execution history and per-state error handling."},
					{Scenario: "Trigger a recurring cron job with target IAM role", Choice: "EventBridge Scheduler", Why: "Dedicated schedule groups, timezone support, and automatic retry."},
				},
				CLICheatsheet: []string{
					"aws sns subscribe --topic-arn arn:... --protocol sqs --notification-endpoint arn:aws:sqs:us-east-1:111111111111:orders-billing",
					"aws scheduler create-schedule --name nightly-sync --schedule-expression 'rate(1 hour)' --flexible-time-window Mode=OFF --target '{...}'",
					"aws stepfunctions list-state-machines",
				},
				RelatedScenarioIDs: []string{
					"m3-sqs-lambda-trigger-iam",
					"m5-dva-sqs-sns-fanout",
					"m5-dva-dynamodb-vpce-gateway",
					"m5-dva-kinesis-stream-iam",
					"m15-dva-eventbridge-scheduler-cron",
					"m15-dva-stepfunctions-workflow",
				},
			},
			{
				ID:            "dva-cicd-xray",
				Title:         "CI/CD Pipelines, Containers & X-Ray Tracing",
				WeightPercent: 40,
				Summary:       "Automate builds and releases using CodeCommit, CodeBuild, and CodePipeline, deploy private ECR images to ECS, and group distributed traces in AWS X-Ray.",
				KeyConcepts: []string{
					"CodeBuild requires an IAM service role with CloudWatch Logs and S3 artifact permissions; iam:PassRole is enforced on overrides.",
					"AWS X-Ray trace groups filter segments by expression (e.g., fault = true) to isolate latency spikes and errors.",
					"ECR repositories support IMMUTABLE tags to prevent accidental overwrites of production container digests.",
				},
				DecisionTable: []DecisionRow{
					{Scenario: "Filter failing distributed microservice traces", Choice: "AWS X-Ray Group", Why: "Applies filter expressions to generate focused service maps and metrics."},
					{Scenario: "Compile and run unit tests on source commits", Choice: "AWS CodeBuild Project", Why: "Managed ephemeral build environments with buildspec.yml."},
				},
				CLICheatsheet: []string{
					"aws xray create-group --group-name PaymentErrors --filter-expression 'fault = true'",
					"aws codecommit create-branch --repository-name orders-svc --branch-name release-v1 --commit-id <commit>",
					"aws codebuild list-projects",
				},
				RelatedScenarioIDs: []string{
					"m4-ecr-private-vpce-pull",
					"m15-dva-xray-trace-group",
					"m15-dva-codecommit-repo-branch",
					"m15-dva-codebuild-project-iam",
				},
			},
		},
	},
	{
		Code:           "SAP-C03",
		Title:          "Solutions Architect – Professional",
		Level:          "Professional",
		PassingScore:   750,
		PassingPercent: 75,
		ExamMinutes:    180,
		Overview:       "Architect complex multi-account landing zones, enterprise governance with SCPs and Control Tower, automated IaC deployments, and end-to-end delivery pipelines at organizational scale.",
		Chapters: []GuideChapter{
			{
				ID:            "sap-multi-account",
				Title:         "Multi-Account Landing Zones & Governance",
				WeightPercent: 35,
				Summary:       "Structure AWS Organizations OUs, Service Control Policies (SCPs), Control Tower preventive/detective guardrails, and cross-account IAM AssumeRole patterns.",
				KeyConcepts: []string{
					"SCPs act as guardrails capping the maximum effective permissions of member accounts; management accounts are exempt.",
					"An OU inherits SCPs from every ancestor up to Root; a single Deny at any level overrides Allow everywhere below it.",
					"Control Tower Account Factory provisions baseline-compliant member accounts with detective compliance evaluation.",
				},
				DecisionTable: []DecisionRow{
					{Scenario: "Immediately isolate a compromised member account", Choice: "Move Account to Quarantine OU", Why: "Inherited quarantine SCP immediately denies mutating API calls."},
					{Scenario: "Grant central security auditors read-only access", Choice: "Cross-Account IAM Role Trust", Why: "Eliminates long-lived IAM user keys across member accounts."},
				},
				CLICheatsheet: []string{
					"aws organizations move-account --account-id 222222222222 --source-parent-id r-root --destination-parent-id ou-quarantine",
					"aws controltower list-enabled-controls --target-identifier arn:aws:organizations::...",
				},
				RelatedScenarioIDs: []string{
					"m2-cross-account-assume-role",
					"m2-scp-locks-out-workload",
					"m2-control-tower-guardrails",
					"m5-sap-control-tower-multi-ou",
					"m5-sap-org-ou-move-scp-quarantine",
				},
			},
			{
				ID:            "sap-iac-cicd",
				Title:         "Enterprise IaC & Automated Delivery Pipelines",
				WeightPercent: 35,
				Summary:       "Codify repeatable infrastructure using CloudFormation stacks and orchestrate multi-stage release workflows with AWS CodePipeline.",
				KeyConcepts: []string{
					"CloudFormation tracks stack resources, events, and drift declaratively so environments remain identical across accounts.",
					"CodePipeline models Source → Build → Deploy stages with artifact buckets and an execution IAM role.",
					"Use iam:PassRole restrictions to enforce separation of duties between pipeline authors and privileged deployment roles.",
				},
				DecisionTable: []DecisionRow{
					{Scenario: "Repeatable multi-account VPC/baseline provisioning", Choice: "CloudFormation Stacks & ChangeSets", Why: "Declarative, auditable state with rollback guarantees."},
					{Scenario: "Automate source-to-deploy promotion gates", Choice: "AWS CodePipeline", Why: "Coordinates CodeCommit, CodeBuild, and deployment actions with IAM isolation."},
				},
				CLICheatsheet: []string{
					"aws cloudformation describe-stacks --stack-name core-platform",
					"aws codepipeline list-pipelines",
				},
				RelatedScenarioIDs: []string{
					"m15-sap-cloudformation-stack-deploy",
					"m15-sap-codepipeline-delivery",
				},
			},
			{
				ID:            "sap-hybrid-containers",
				Title:         "Hybrid Containers & Platform Networking",
				WeightPercent: 30,
				Summary:       "Operate production ECS and EKS platforms connected cleanly to Transit Gateway, ALB ingress, and private VPC Endpoints.",
				KeyConcepts: []string{
					"EKS Access Entries replace manual aws-auth edits with API-driven IAM principal-to-Kubernetes RBAC policy binding.",
					"ECS awsvpc networking assigns each task its own ENI and Security Group, enabling micro-segmentation behind ALB IP target groups.",
				},
				DecisionTable: []DecisionRow{
					{Scenario: "Grant an IAM role cluster-admin on EKS without editing ConfigMaps", Choice: "EKS Access Entry + Access Policy", Why: "Centralized IAM-backed authorization with auditability."},
					{Scenario: "Per-task Security Group isolation behind an ALB", Choice: "ECS awsvpc Network Mode", Why: "Dedicated ENI per task registered directly as IP targets."},
				},
				CLICheatsheet: []string{
					"aws eks create-access-entry --cluster-name prod-eks --principal-arn arn:aws:iam::111111111111:role/PlatformAdmin",
					"aws ecs describe-services --cluster prod --services web-svc",
				},
				RelatedScenarioIDs: []string{
					"m4-ecs-alb-task-health",
					"m4-eks-access-entry-rbac",
					"m15-ans-tgw-vpc-return-route",
				},
			},
		},
	},
	{
		Code:           "SCS-C03",
		Title:          "Security – Specialty",
		Level:          "Specialty",
		PassingScore:   750,
		PassingPercent: 75,
		ExamMinutes:    170,
		Overview:       "Defend AWS environments with defense-in-depth IAM, KMS, WAFv2 edge protection, CloudTrail auditing, AWS Config detective rules, GuardDuty threat detection, and Control Tower guardrails.",
		Chapters: []GuideChapter{
			{
				ID:            "scs-detection",
				Title:         "Detection, Threat Monitoring & Incident Response",
				WeightPercent: 30,
				Summary:       "Official SCS-C03 domains: Detection (16%) + Security Incident Response (14%). Combine CloudTrail API auditing, AWS Config compliance evaluation, and Amazon GuardDuty threat detection.",
				KeyConcepts: []string{
					"CloudTrail records control-plane API calls (who, what, when, source IP); always verify IsLogging is true on the trail.",
					"AWS Config captures resource configuration history and evaluates compliance rules continuously (e.g., S3_BUCKET_PUBLIC_READ_PROHIBITED).",
					"Amazon GuardDuty analyzes CloudTrail, VPC Flow Logs, and DNS logs without installing agents on EC2 instances.",
				},
				DecisionTable: []DecisionRow{
					{Scenario: "Investigate which IAM role modified a Security Group", Choice: "AWS CloudTrail LookupEvents", Why: "Immutable audit log of management API calls with caller ARN."},
					{Scenario: "Flag non-compliant resources drifting from policy", Choice: "AWS Config Rules", Why: "Continuous configuration recorder and rule evaluator."},
					{Scenario: "Detect anomalous API calls or cryptomining activity", Choice: "Amazon GuardDuty", Why: "Managed threat detection with severity-ranked findings."},
				},
				CLICheatsheet: []string{
					"aws cloudtrail start-logging --name org-trail",
					"aws configservice put-config-rule --config-rule '{\"ConfigRuleName\":\"s3-no-public\",\"Source\":{\"Owner\":\"AWS\",\"SourceIdentifier\":\"S3_BUCKET_PUBLIC_READ_PROHIBITED\"}}'",
					"aws guardduty create-detector --enable",
				},
				RelatedScenarioIDs: []string{
					"m15-scs-cloudtrail-logging-enabled",
					"m15-scs-config-recorder-compliance-rule",
					"m15-scs-guardduty-enable-detector",
				},
			},
			{
				ID:            "scs-iam-kms",
				Title:         "Identity & Access Management, Data Protection & Governance",
				WeightPercent: 52,
				Summary:       "Official SCS-C03 domains: IAM (20%) + Data Protection (18%) + Security Foundations & Governance (14%). Debug complex IAM policy evaluations, restrict VPC Endpoint policies, manage KMS key rotation and aliases, and enforce least-privilege access.",
				KeyConcepts: []string{
					"AWS IAM evaluates: Explicit Deny → SCP → Resource Policy → Identity Policy → Permissions Boundary → Session Policy → Default Deny.",
					"KMS VPC Endpoint policies restrict which principals or keys can be called through a private endpoint.",
					"Automatic KMS key rotation generates new backing key material yearly while preserving the same key ID/alias and old decrypt capability.",
				},
				DecisionTable: []DecisionRow{
					{Scenario: "Restrict KMS calls from a private subnet to one key", Choice: "KMS VPCE Endpoint Policy", Why: "Controls access at the network path boundary in addition to IAM."},
					{Scenario: "Rotate cryptographic material transparently every year", Choice: "Enable KMS Key Rotation + Alias", Why: "Apps reference the stable alias while AWS retains prior versions for decrypt."},
				},
				CLICheatsheet: []string{
					"aws kms enable-key-rotation --key-id <key-id>",
					"aws kms create-alias --alias-name alias/prod-data --target-key-id <key-id>",
				},
				RelatedScenarioIDs: []string{
					"m1-iam-explicit-deny",
					"m5-scs-kms-vpce-policy-restrict",
					"m5-saa-s3-kms-decrypt-policy",
					"m15-scs-kms-alias-key-rotation",
				},
			},
			{
				ID:            "scs-edge",
				Title:         "Infrastructure Security & Edge Protection",
				WeightPercent: 18,
				Summary:       "Official SCS-C03 domain: Infrastructure Security (18%). Protect public Application Load Balancers and CloudFront distributions using AWS WAFv2 Web ACLs, IP Sets, and rate/signature rules.",
				KeyConcepts: []string{
					"WAFv2 REGIONAL scope protects ALBs, API Gateways, and Cognito; CLOUDFRONT scope must be created in us-east-1.",
					"A Web ACL does nothing until explicitly associated with a target resource ARN via AssociateWebACL.",
				},
				DecisionTable: []DecisionRow{
					{Scenario: "Block malicious client IP ranges before requests hit ALB targets", Choice: "WAFv2 IPSet + Web ACL Association", Why: "Drops unauthorized traffic at the ALB listener layer with zero backend load."},
				},
				CLICheatsheet: []string{
					"aws wafv2 associate-web-acl --web-acl-arn arn:... --resource-arn arn:aws:elasticloadbalancing:...",
				},
				RelatedScenarioIDs: []string{
					"m15-scs-wafv2-alb-association",
				},
			},
		},
	},
	{
		Code:           "ANS-C01",
		Title:          "Advanced Networking – Specialty (Retiring Dec 2026 · Deep Networking Track)",
		Level:          "Specialty",
		PassingScore:   750,
		PassingPercent: 75,
		ExamMinutes:    170,
		Overview:       "Design, troubleshoot, and optimize enterprise-grade AWS networking including Transit Gateway hub-and-spoke routing, Route 53 private DNS, VPC peering, SG chaining, and blackhole isolation.",
		Chapters: []GuideChapter{
			{
				ID:            "ans-tgw",
				Title:         "Transit Gateway Hub-and-Spoke Architecture",
				WeightPercent: 38,
				Summary:       "Connect multiple VPCs centrally through Transit Gateway attachments and route tables, diagnose missing return routes, and isolate traffic using explicit blackhole routes.",
				KeyConcepts: []string{
					"Unlike VPC Peering, Transit Gateway acts as a transitive L3 hub supporting segmented route tables per environment (prod, dev, egress).",
					"Every spoke VPC subnet route table needs a route targeting tgw-xxx for remote CIDRs, AND the TGW route table needs routes targeting each attachment.",
					"A blackhole route in a TGW route table explicitly drops packets matching a CIDR without falling back to a broader route.",
				},
				DecisionTable: []DecisionRow{
					{Scenario: "Block prod-to-dev traffic on a shared Transit Gateway", Choice: "TGW Blackhole Route", Why: "Explicitly drops matching CIDR traffic at the hub route table."},
					{Scenario: "Reachability across 10+ VPCs without N*(N-1)/2 mesh", Choice: "Transit Gateway Hub-and-Spoke", Why: "Scales linearly with central route table segmentation."},
				},
				CLICheatsheet: []string{
					"aws ec2 create-transit-gateway-route --transit-gateway-route-table-id tgw-rtb-xxx --destination-cidr-block 10.2.0.0/16 --transit-gateway-attachment-id tgw-attach-xxx",
					"aws ec2 create-transit-gateway-route --transit-gateway-route-table-id tgw-rtb-xxx --destination-cidr-block 10.99.0.0/16 --blackhole",
				},
				RelatedScenarioIDs: []string{
					"m15-ans-tgw-blackhole-route",
					"m15-ans-tgw-vpc-return-route",
					"m5-saa-vpc-peering-blackhole",
				},
			},
			{
				ID:            "ans-dns",
				Title:         "Route 53 Private Hosted Zones & Hybrid DNS",
				WeightPercent: 32,
				Summary:       "Configure authoritative private DNS zones, resource record sets (A, CNAME, Alias), and cross-VPC zone associations for seamless internal name resolution.",
				KeyConcepts: []string{
					"A Private Hosted Zone only resolves inside VPCs explicitly associated with that zone.",
					"Removing or omitting a VPC association causes NXDOMAIN inside that VPC even when the A record exists in the zone.",
				},
				DecisionTable: []DecisionRow{
					{Scenario: "Share internal.corp records with a newly attached spoke VPC", Choice: "AssociateVPCWithHostedZone", Why: "Extends private DNS resolution without duplicating records."},
				},
				CLICheatsheet: []string{
					"aws route53 list-resource-record-sets --hosted-zone-id ZXXX",
					"aws route53 change-resource-record-sets --hosted-zone-id ZXXX --change-batch file://change.json",
				},
				RelatedScenarioIDs: []string{
					"m15-ans-route53-private-dns-record",
					"m15-ans-route53-vpc-association",
				},
			},
			{
				ID:            "ans-segmentation",
				Title:         "Tiered Security Group Chaining & Stateless NACLs",
				WeightPercent: 30,
				Summary:       "Eliminate fragile CIDR allowlists between application tiers by referencing upstream Security Group IDs and validating bidirectional NACL ephemeral port flows.",
				KeyConcepts: []string{
					"SG-to-SG referencing automatically tracks elastic ENIs as Auto Scaling replaces instances.",
					"Always verify both inbound rule on target SG and stateful/stateless return path through subnet NACLs.",
				},
				DecisionTable: []DecisionRow{
					{Scenario: "Allow only web tier instances to reach app tier on TCP 8080", Choice: "Security Group Source Referencing", Why: "Ties authorization to tier identity rather than mutable IP addresses."},
				},
				CLICheatsheet: []string{
					"aws ec2 authorize-security-group-ingress --group-id sg-app --protocol tcp --port 8080 --source-group sg-web",
				},
				RelatedScenarioIDs: []string{
					"m5-ans-sg-chaining-tiered",
					"m1-broken-nacl-sg-web",
				},
			},
		},
	},
}

func decisionRowCLI() []string {
	return []string{
		"aws ec2 create-launch-template-version --launch-template-id lt-xxx --source-version 1 --launch-template-data '{\"InstanceType\":\"t3.small\"}'",
		"aws cloudformation create-change-set --stack-name my-stack --change-set-name cs-1 --template-body file://tpl.json",
		"aws cloudformation execute-change-set --stack-name my-stack --change-set-name cs-1",
	}
}

var trackAliases = map[string]string{
	"SOA-C02": "SOA-C03",
	"DVA-C02": "DVA-C03",
	"SAP-C02": "SAP-C03",
	"SCS-C02": "SCS-C03",
}

// NormalizeTrackCode maps retired certification codes to their current active equivalents.
func NormalizeTrackCode(track string) string {
	if mapped, ok := trackAliases[track]; ok {
		return mapped
	}
	return track
}

// ListGuides returns all curated guides, optionally filtered by certification track code.
func ListGuides(track string) []TrackGuide {
	if track == "" || track == "All" {
		out := make([]TrackGuide, len(curatedGuides))
		copy(out, curatedGuides)
		return out
	}
	norm := NormalizeTrackCode(track)
	for _, g := range curatedGuides {
		if g.Code == norm {
			return []TrackGuide{g}
		}
	}
	return []TrackGuide{}
}

// PassingPercentForTrack returns the official AWS certification passing threshold.
func PassingPercentForTrack(track string) float64 {
	norm := NormalizeTrackCode(track)
	for _, g := range curatedGuides {
		if g.Code == norm {
			return g.PassingPercent
		}
	}
	return 72.0
}

// ValidTrack reports whether track is a known AWS certification code (or legacy alias).
func ValidTrack(track string) bool {
	norm := NormalizeTrackCode(track)
	for _, g := range curatedGuides {
		if g.Code == norm {
			return true
		}
	}
	return false
}
