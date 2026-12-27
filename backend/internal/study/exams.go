package study

// ExamQuestion holds a canonical question with authoritative answer and explanation (never sent before submit).
type ExamQuestion struct {
	ID                string   `json:"id"`
	Track             string   `json:"track"`
	Variant           int      `json:"variant,omitempty"`
	Domain            string   `json:"domain"`
	Stem              string   `json:"stem"`
	Options           []string `json:"options"`
	CorrectIndex      int      `json:"correct_index"`
	Explanation       string   `json:"explanation"`
	RelatedScenarioID string   `json:"related_scenario_id,omitempty"`
}

// ExamVariantInfo describes a distinct exam variant inside a certification track.
type ExamVariantInfo struct {
	Variant       int    `json:"variant"`
	Name          string `json:"name"`
	QuestionCount int    `json:"question_count"`
}

var examVariantNames = map[int]string{
	1: "Exam 1 — Core Foundations",
	2: "Exam 2 — Production Architecture & Operations",
	3: "Exam 3 — Security, Resilience & Edge Cases",
	4: "Exam 4 — Advanced Troubleshooting & Multi-Account",
}

// PublicQuestion omits CorrectIndex and Explanation while an exam attempt is in progress.
type PublicQuestion struct {
	ID                string   `json:"id"`
	Track             string   `json:"track"`
	Domain            string   `json:"domain"`
	Stem              string   `json:"stem"`
	Options           []string `json:"options"`
	RelatedScenarioID string   `json:"related_scenario_id,omitempty"`
}

// GradedQuestion is returned only after an exam attempt has been submitted.
type GradedQuestion struct {
	ID                string   `json:"id"`
	Track             string   `json:"track"`
	Domain            string   `json:"domain"`
	Stem              string   `json:"stem"`
	Options           []string `json:"options"`
	UserAnswer        *int     `json:"user_answer"`
	CorrectIndex      int      `json:"correct_index"`
	IsCorrect         bool     `json:"is_correct"`
	Explanation       string   `json:"explanation"`
	RelatedScenarioID string   `json:"related_scenario_id,omitempty"`
}

func (q ExamQuestion) ToPublic() PublicQuestion {
	opts := make([]string, len(q.Options))
	copy(opts, q.Options)
	return PublicQuestion{
		ID:                q.ID,
		Track:             q.Track,
		Domain:            q.Domain,
		Stem:              q.Stem,
		Options:           opts,
		RelatedScenarioID: q.RelatedScenarioID,
	}
}

var curatedQuestions = []ExamQuestion{
	// --- SAA-C03 (12) ---
	{
		ID: "eq-saa-01", Track: "SAA-C03", Domain: "Networking",
		Stem: "A web server in a public subnet has an inbound Security Group rule for TCP/80 and an inbound NACL rule allowing TCP/80 from 0.0.0.0/0, yet HTTP clients time out. What is the most likely cause?",
		Options: []string{
			"The Security Group is missing an outbound TCP/80 rule.",
			"The subnet NACL is missing an outbound allow rule for ephemeral ports 1024-65535.",
			"The VPC requires an Interface Endpoint for HTTP responses.",
			"EC2 requires a public Elastic IP instead of an auto-assigned public IP.",
		},
		CorrectIndex:      1,
		Explanation:       "NACLs are stateless. Return packets target client ephemeral ports (1024-65535) and are dropped unless explicitly allowed outbound.",
		RelatedScenarioID: "m1-broken-nacl-sg-web",
	},
	{
		ID: "eq-saa-02", Track: "SAA-C03", Domain: "Networking",
		Stem: "An application running in an isolated private subnet needs to download large objects from Amazon S3 with zero data-processing fees and no internet access. Which solution fits best?",
		Options: []string{
			"Attach an Internet Gateway directly to the private subnet.",
			"Provision a NAT Gateway in the private subnet.",
			"Create an S3 Gateway VPC Endpoint and associate it with the private subnet route table.",
			"Enable S3 Transfer Acceleration.",
		},
		CorrectIndex:      2,
		Explanation:       "An S3 Gateway VPC Endpoint is free, route-table driven, and keeps traffic strictly inside the AWS private network.",
		RelatedScenarioID: "m1-private-s3-vpce",
	},
	{
		ID: "eq-saa-03", Track: "SAA-C03", Domain: "Networking",
		Stem: "VPC A peers with VPC B, and VPC B peers with VPC C. Resources in VPC A cannot reach VPC C even though all Security Groups allow traffic. Why?",
		Options: []string{
			"VPC Peering connections only support UDP.",
			"VPC Peering is non-transitive; direct peering or Transit Gateway is required.",
			"Security Groups cannot pass traffic over peered VPCs.",
			"Only one peering connection is permitted per account.",
		},
		CorrectIndex:      1,
		Explanation:       "AWS VPC Peering does not support transitive routing. Use a direct A-C peering connection or migrate to AWS Transit Gateway.",
		RelatedScenarioID: "m5-saa-vpc-peering-blackhole",
	},
	{
		ID: "eq-saa-04", Track: "SAA-C03", Domain: "Storage",
		Stem: "An IAM role has s3:GetObject Allow on arn:aws:s3:::fin-reports/*, but reading objects still returns AccessDenied. What should you inspect first?",
		Options: []string{
			"Whether the bucket has S3 Versioning suspended.",
			"Whether the S3 bucket policy contains an explicit Deny matching s3:GetObject.",
			"Whether the EC2 instance has a public IP address.",
			"Whether the IAM role has an inline tag named Public.",
		},
		CorrectIndex:      1,
		Explanation:       "An explicit Deny inside a resource-based S3 bucket policy always overrides identity-based Allow policies.",
		RelatedScenarioID: "m5-saa-s3-kms-decrypt-policy",
	},
	{
		ID: "eq-saa-05", Track: "SAA-C03", Domain: "Storage",
		Stem: "A team needs shared POSIX storage across EC2 instances in three Availability Zones with strict per-application UID/GID isolation. Which design should you choose?",
		Options: []string{
			"Attach a single gp3 EBS volume to all three instances concurrently.",
			"Create an Amazon EFS filesystem with mount targets in each AZ and EFS Access Points defining POSIX identities.",
			"Store files in SQS FIFO queues.",
			"Mount Amazon Athena result buckets as NFS.",
		},
		CorrectIndex:      1,
		Explanation:       "EFS provides elastic multi-AZ NFSv4 POSIX storage; Access Points enforce application-specific POSIX UID/GID and root directory.",
		RelatedScenarioID: "m15-saa-efs-access-point-posix",
	},
	{
		ID: "eq-saa-06", Track: "SAA-C03", Domain: "Storage",
		Stem: "Which S3 configuration protects against BOTH unintended public bucket policies AND accidental object deletion?",
		Options: []string{
			"CORS configuration and static website hosting.",
			"S3 Block Public Access enabled alongside S3 Versioning.",
			"S3 Transfer Acceleration and Requester Pays.",
			"Lifecycle expiration set to 1 day.",
		},
		CorrectIndex:      1,
		Explanation:       "Block Public Access overrides public policies/ACLs while Versioning preserves overwritten or deleted objects.",
		RelatedScenarioID: "m15-saa-s3-public-access-block-versioning",
	},
	{
		ID: "eq-saa-07", Track: "SAA-C03", Domain: "Storage",
		Stem: "EC2 instances cannot mount an EFS Mount Target even though both reside in the same VPC. What is the most likely missing rule?",
		Options: []string{
			"EFS Mount Target Security Group must allow inbound TCP port 2049.",
			"EFS requires an Internet Gateway route.",
			"EC2 requires port 443 inbound from the Internet.",
			"The subnet must be marked as a public subnet.",
		},
		CorrectIndex:      0,
		Explanation:       "NFSv4 traffic to EFS Mount Targets uses TCP port 2049 and must be permitted by the mount target's Security Group.",
		RelatedScenarioID: "m15-saa-efs-mount-target-sg",
	},
	{
		ID: "eq-saa-08", Track: "SAA-C03", Domain: "Compute",
		Stem: "A web fleet behind an ALB needs requests matching /api/* routed to one target group and all other traffic routed to a default target group. Which feature implements this?",
		Options: []string{
			"Network Load Balancer UDP listener.",
			"ALB path-pattern listener rule forwarding /api/* to the API target group.",
			"Route 53 failover record.",
			"S3 Gateway Endpoint policy.",
		},
		CorrectIndex:      1,
		Explanation:       "Application Load Balancers evaluate Layer 7 listener rules such as path-pattern conditions in priority order.",
		RelatedScenarioID: "m5-saa-alb-path-routing-rule",
	},
	{
		ID: "eq-saa-09", Track: "SAA-C03", Domain: "Compute",
		Stem: "How do you guarantee an Auto Scaling Group automatically adds newly launched EC2 instances to an Application Load Balancer?",
		Options: []string{
			"Enable CloudTrail data events on the ALB.",
			"Attach the ALB's Target Group ARN to the Auto Scaling Group.",
			"Create a VPC Peering connection between the ASG and ALB.",
			"Configure an S3 bucket notification.",
		},
		CorrectIndex:      1,
		Explanation:       "Attaching the ELBv2 target group ARN to the Auto Scaling Group registers newly launched EC2 instances and deregisters terminating ones automatically.",
		RelatedScenarioID: "m15-saa-asg-scale-and-tg-attach",
	},
	{
		ID: "eq-saa-10", Track: "SAA-C03", Domain: "Networking",
		Stem: "You requested a public TLS certificate in ACM for app.example.com and need automated DNS validation. What must exist in Route 53?",
		Options: []string{
			"An MX record pointing to acm.amazonaws.com.",
			"The exact validation CNAME record provided by ACM inside the hosted zone.",
			"A PTR reverse lookup zone.",
			"A NAT Gateway in us-east-1.",
		},
		CorrectIndex:      1,
		Explanation:       "ACM DNS validation confirms domain control when the expected CNAME record resolves inside DNS.",
		RelatedScenarioID: "m15-saa-acm-route53-dns-validation",
	},
	{
		ID: "eq-saa-11", Track: "SAA-C03", Domain: "Analytics",
		Stem: "A team wants to ingest high-volume JSON telemetry directly into an S3 data lake with buffering and zero consumer server management. Which service fits best?",
		Options: []string{
			"Amazon Data Firehose (Kinesis Firehose) targeting S3.",
			"Amazon ElastiCache Redis cluster.",
			"AWS CodeBuild project.",
			"EC2 Auto Scaling Group polling SQS.",
		},
		CorrectIndex:      0,
		Explanation:       "Firehose is a fully managed streaming ingestion pipeline that buffers, optionally transforms, and delivers records to S3.",
		RelatedScenarioID: "m15-saa-firehose-s3-delivery",
	},
	{
		ID: "eq-saa-12", Track: "SAA-C03", Domain: "Analytics",
		Stem: "Analysts need to run ad-hoc SQL queries directly over CSV/Parquet files in S3 while isolating query output locations per team. Which combination should you use?",
		Options: []string{
			"RDS MySQL with manual CSV imports.",
			"AWS Glue Data Catalog tables paired with dedicated Amazon Athena Workgroups.",
			"Amazon SQS with DynamoDB Streams.",
			"AWS Backup Vaults with SNS topics.",
		},
		CorrectIndex:      1,
		Explanation:       "Glue defines table schemas over S3 prefixes; Athena Workgroups enforce per-team output buckets and scan limits.",
		RelatedScenarioID: "m15-saa-athena-workgroup-query",
	},

	// --- SOA-C03 (12) ---
	{
		ID: "eq-soa-01", Track: "SOA-C03", Domain: "Monitoring",
		Stem: "CloudWatch Logs storage costs have grown steadily for two years. Which change automatically expires logs older than 30 days?",
		Options: []string{
			"Attach an S3 Lifecycle policy to the EC2 instance.",
			"Apply PutRetentionPolicy with retentionInDays = 30 on each log group.",
			"Restart the CloudWatch Logs agent.",
			"Create a CloudWatch Metric Alarm.",
		},
		CorrectIndex:      1,
		Explanation:       "Log groups default to Never Expire; PutRetentionPolicy automatically prunes events older than the configured days.",
		RelatedScenarioID: "m15-soa-logs-retention-metric-filter",
	},
	{
		ID: "eq-soa-02", Track: "SOA-C03", Domain: "Monitoring",
		Stem: "An ops team wants to emit a numeric metric whenever 'CRITICAL' appears in /aws/app/orders logs and alert if count >= 1. What should they configure?",
		Options: []string{
			"A CloudWatch Logs Metric Filter linked to a CloudWatch Metric Alarm.",
			"A Route 53 Health Check.",
			"An EBS Snapshot lifecycle rule.",
			"A VPC Flow Log rejection rule.",
		},
		CorrectIndex:      0,
		Explanation:       "Metric Filters parse log events into numeric CloudWatch metrics that alarms can continuously evaluate.",
		RelatedScenarioID: "m15-soa-logs-retention-metric-filter",
	},
	{
		ID: "eq-soa-03", Track: "SOA-C03", Domain: "Monitoring",
		Stem:              "Which CloudWatch Alarm state indicates the alarm has not yet collected enough datapoints to evaluate its threshold?",
		Options:           []string{"PENDING", "INSUFFICIENT_DATA", "THROTTLED", "DEGRADED"},
		CorrectIndex:      1,
		Explanation:       "Alarms report OK, ALARM, or INSUFFICIENT_DATA when datapoints are missing or evaluation just started.",
		RelatedScenarioID: "m15-soa-cloudwatch-metric-alarm",
	},
	{
		ID: "eq-soa-04", Track: "SOA-C03", Domain: "Provisioning",
		Stem: "You want to preview exactly which resources CloudFormation will add, modify, or replace before altering a production stack. What workflow should you use?",
		Options: []string{
			"Delete and recreate the stack in place.",
			"Create a Change Set, inspect DescribeChangeSet, and then call ExecuteChangeSet.",
			"Run ValidateTemplate on the running stack.",
			"Use EC2 ModifyInstanceAttribute.",
		},
		CorrectIndex:      1,
		Explanation:       "Change Sets generate a safe, reviewable execution plan before mutating live stack resources.",
		RelatedScenarioID: "m15-soa-cloudformation-changeset-execute",
	},
	{
		ID: "eq-soa-05", Track: "SOA-C03", Domain: "Provisioning",
		Stem:              "An EC2 Launch Template has versions 1, 2, and 3, with DefaultVersionNumber set to 1. Which version does an ASG configured with '$Default' launch?",
		Options:           []string{"Version 3", "Version 1", "Version 2", "Whichever AMI is newest"},
		CorrectIndex:      1,
		Explanation:       "$Default always resolves to the explicitly pinned DefaultVersionNumber (1), while $Latest resolves to version 3.",
		RelatedScenarioID: "m15-soa-ec2-launch-template-version",
	},
	{
		ID: "eq-soa-06", Track: "SOA-C03", Domain: "Provisioning",
		Stem: "A finance audit flags an orphaned 100 GiB gp3 EBS volume in state 'available'. What does that state mean?",
		Options: []string{
			"It is encrypted with KMS.",
			"It is unattached to any EC2 instance and still incurring monthly storage charges.",
			"It is actively mounted to an EKS node.",
			"It is pending deletion and free of charge.",
		},
		CorrectIndex:      1,
		Explanation:       "EBS volumes in state 'available' are detached from EC2 instances yet remain billed until attached or deleted.",
		RelatedScenarioID: "m5-soa-ebs-unattached-volume",
	},
	{
		ID: "eq-soa-07", Track: "SOA-C03", Domain: "Backup",
		Stem: "After creating an AWS Backup Vault and Backup Plan, no recovery points are being created. What resource is most likely missing?",
		Options: []string{
			"An AWS Backup Selection associating target resources and an IAM role with the plan.",
			"A Route 53 Alias record.",
			"A CloudFront Origin Access Control.",
			"An API Gateway Stage.",
		},
		CorrectIndex:      0,
		Explanation:       "A Backup Plan defines when/how to back up; a Backup Selection tells AWS Backup which resources to protect and which IAM role to assume.",
		RelatedScenarioID: "m15-soa-backup-vault-plan-selection",
	},
	{
		ID: "eq-soa-08", Track: "SOA-C03", Domain: "Security",
		Stem: "Developers can create IAM roles, but security requires that none of those roles can ever perform iam:DeleteTrail even if the developer attaches AdministratorAccess. Which control enforces this?",
		Options: []string{
			"Tagging the role with Environment=Dev.",
			"Attaching an IAM Permissions Boundary that omits iam:DeleteTrail.",
			"Setting a CloudWatch Logs retention policy.",
			"Using an S3 Gateway Endpoint.",
		},
		CorrectIndex:      1,
		Explanation:       "A Permissions Boundary caps maximum effective permissions regardless of broader identity policies attached to the role.",
		RelatedScenarioID: "m5-soa-iam-permissions-boundary",
	},
	{
		ID: "eq-soa-09", Track: "SOA-C03", Domain: "Security",
		Stem:              "An operator gets AccessDenied when configuring a Backup Selection with a backup service role. Which IAM permission is missing?",
		Options:           []string{"iam:PassRole", "kms:ScheduleKeyDeletion", "route53:CreateHostedZone", "ec2:RunInstances"},
		CorrectIndex:      0,
		Explanation:       "Assigning an IAM role to another AWS service requires iam:PassRole on that role ARN.",
		RelatedScenarioID: "m15-soa-backup-vault-plan-selection",
	},
	{
		ID: "eq-soa-10", Track: "SOA-C03", Domain: "Security",
		Stem:              "Which service is ideal for storing hierarchical non-rotating app config strings like /prod/app/feature-flag at low cost?",
		Options:           []string{"AWS Systems Manager Parameter Store", "Amazon OpenSearch Service", "AWS Glue Data Catalog", "Amazon Kinesis Data Streams"},
		CorrectIndex:      0,
		Explanation:       "SSM Parameter Store supports hierarchical paths, Standard free tier, and SecureString KMS encryption.",
		RelatedScenarioID: "m5-soa-ssm-parameter-secret-access",
	},
	{
		ID: "eq-soa-11", Track: "SOA-C03", Domain: "Operations",
		Stem: "An EC2 instance in a private subnet has no SSH port 22 open and needs interactive shell access via SSM Session Manager. Which requirement is essential?",
		Options: []string{
			"Attach an IAM instance profile permitting SSM and provide network reachability to SSM endpoints.",
			"Assign an Elastic IP and open TCP 22 to 0.0.0.0/0.",
			"Enable S3 static website hosting.",
			"Move the instance to a different AWS region.",
		},
		CorrectIndex:      0,
		Explanation:       "SSM Session Manager relies on outbound agent connectivity (IGW/NAT/VPCE) and IAM permissions—no inbound port 22 is needed.",
		RelatedScenarioID: "m3-rds-secrets-ssm-audit",
	},
	{
		ID: "eq-soa-12", Track: "SOA-C03", Domain: "Monitoring",
		Stem: "What happens if an ALB target group health check returns HTTP 404 while the web server returns 200 only on /health?",
		Options: []string{
			"ALB marks targets unhealthy until the target group health check path is set to /health.",
			"ALB automatically probes /health after 5 retries.",
			"Route 53 rewrites / to /health.",
			"EBS snapshots fail.",
		},
		CorrectIndex:      0,
		Explanation:       "Target groups mark instances unhealthy when responses fail the configured matcher (default HTTP 200) on the configured path.",
		RelatedScenarioID: "m3-alb-unhealthy-target-sg",
	},

	// --- DVA-C03 (12) ---
	{
		ID: "eq-dva-01", Track: "DVA-C03", Domain: "Serverless",
		Stem: "An API Gateway REST API integrates with a Lambda function, but every call returns 500 Internal Server Error with no Lambda invocation logged. What is missing?",
		Options: []string{
			"A Lambda resource-based policy granting apigateway.amazonaws.com lambda:InvokeFunction.",
			"A VPC Peering connection between API Gateway and Lambda.",
			"An EBS snapshot.",
			"A CloudWatch Metric Alarm.",
		},
		CorrectIndex:      0,
		Explanation:       "API Gateway requires explicit invocation permission in the target Lambda function's resource-based policy.",
		RelatedScenarioID: "m5-dva-apigw-lambda-permission",
	},
	{
		ID: "eq-dva-02", Track: "DVA-C03", Domain: "Serverless",
		Stem:              "You need a stable ARN named 'prod' pointing to immutable Lambda version 1 so callers don't break during updates. What should you create?",
		Options:           []string{"A Lambda Alias named 'prod' pointing to version 1", "A second IAM user", "An S3 bucket alias", "A Route 53 PTR record"},
		CorrectIndex:      0,
		Explanation:       "Lambda aliases provide stable ARNs that point to specific immutable published versions.",
		RelatedScenarioID: "m15-dva-lambda-alias-concurrency",
	},
	{
		ID: "eq-dva-03", Track: "DVA-C03", Domain: "Serverless",
		Stem: "During a DDoS event, you want to immediately throttle a specific Lambda function to zero concurrent executions without deleting it. Which setting achieves this?",
		Options: []string{
			"Set Reserved Concurrent Executions to 0.",
			"Set MemorySize to 128 MB.",
			"Delete its CloudWatch Log Group.",
			"Change its runtime to Node.js.",
		},
		CorrectIndex:      0,
		Explanation:       "Setting reserved concurrency to 0 blocks all new invocations immediately with HTTP 429 TooManyRequests.",
		RelatedScenarioID: "m15-dva-lambda-alias-concurrency",
	},
	{
		ID: "eq-dva-04", Track: "DVA-C03", Domain: "Serverless",
		Stem:              "A developer needs a lightweight HTTPS endpoint directly on a Lambda function secured with SigV4 authentication and no API Gateway resources. Which feature should they use?",
		Options:           []string{"Lambda Function URL with AuthType AWS_IAM", "SQS Dead-Letter Queue", "SNS FIFO Topic", "Glue Connection"},
		CorrectIndex:      0,
		Explanation:       "Lambda Function URLs expose direct HTTPS endpoints supporting AWS_IAM (SigV4) or NONE auth.",
		RelatedScenarioID: "m15-dva-lambda-function-url",
	},
	{
		ID: "eq-dva-05", Track: "DVA-C03", Domain: "Serverless",
		Stem:              "After creating an Amazon Cognito User Pool, what additional resource is required before your SPA can initiate user authentication?",
		Options:           []string{"A Cognito User Pool App Client", "An EFS Mount Target", "A Transit Gateway", "A CloudFormation Change Set"},
		CorrectIndex:      0,
		Explanation:       "An App Client defines client ID, auth flows, and callback URLs for applications authenticating against the User Pool.",
		RelatedScenarioID: "m5-dva-cognito-app-client",
	},
	{
		ID: "eq-dva-06", Track: "DVA-C03", Domain: "Integration",
		Stem: "An order service publishes JSON events that must be processed independently by both billing and fulfillment microservices. Which architecture decouples them cleanly?",
		Options: []string{
			"One SNS topic fanning out to two separate SQS queues.",
			"Both services polling the same single SQS queue.",
			"Direct EC2 SSH commands.",
			"One S3 bucket policy.",
		},
		CorrectIndex:      0,
		Explanation:       "SNS-to-SQS fan-out ensures every subscribing queue receives a full copy of each published message.",
		RelatedScenarioID: "m5-dva-sqs-sns-fanout",
	},
	{
		ID: "eq-dva-07", Track: "DVA-C03", Domain: "Integration",
		Stem:              "A Lambda SQS Event Source Mapping fails with AccessDenied. Where must sqs:ReceiveMessage, sqs:DeleteMessage, and sqs:GetQueueAttributes be granted?",
		Options:           []string{"In the Lambda function's execution IAM role.", "Inside the API Gateway stage variables.", "In the VPC NACL.", "In a Route 53 TXT record."},
		CorrectIndex:      0,
		Explanation:       "Lambda polls SQS using the function's execution role credentials.",
		RelatedScenarioID: "m3-sqs-lambda-trigger-iam",
	},
	{
		ID: "eq-dva-08", Track: "DVA-C03", Domain: "Integration",
		Stem:              "You need a serverless recurring job running every hour with an explicit IAM role to invoke a target service. Which service is purpose-built for this?",
		Options:           []string{"Amazon EventBridge Scheduler", "AWS CodeCommit", "Amazon Athena", "AWS Backup"},
		CorrectIndex:      0,
		Explanation:       "EventBridge Scheduler manages cron, rate, and one-time schedules with target IAM roles and schedule groups.",
		RelatedScenarioID: "m15-dva-eventbridge-scheduler-cron",
	},
	{
		ID: "eq-dva-09", Track: "DVA-C03", Domain: "Integration",
		Stem:              "Which service visually orchestrates multi-step workflows with Retry, Catch, and Choice branching defined in JSON?",
		Options:           []string{"AWS Step Functions", "Amazon OpenSearch", "AWS Config", "Amazon ECR"},
		CorrectIndex:      0,
		Explanation:       "Step Functions executes Amazon States Language (ASL) state machines with durable history and retries.",
		RelatedScenarioID: "m15-dva-stepfunctions-workflow",
	},
	{
		ID: "eq-dva-10", Track: "DVA-C03", Domain: "Observability",
		Stem:              "To isolate a focused AWS X-Ray service map containing only traces that returned errors (fault = true), what should you create?",
		Options:           []string{"An AWS X-Ray Group with filter expression 'fault = true'.", "A CloudTrail trail.", "An SNS filter policy.", "A Kinesis shard split."},
		CorrectIndex:      0,
		Explanation:       "X-Ray Groups partition traces by filter expression and produce dedicated service maps and CloudWatch metrics.",
		RelatedScenarioID: "m15-dva-xray-trace-group",
	},
	{
		ID: "eq-dva-11", Track: "DVA-C03", Domain: "DevOps",
		Stem:              "Which AWS service compiles source code, runs unit tests, and produces build artifacts inside managed containers?",
		Options:           []string{"AWS CodeBuild", "Amazon Cognito", "Amazon EFS", "AWS WAFv2"},
		CorrectIndex:      0,
		Explanation:       "CodeBuild executes buildspec.yml phases in isolated managed build environments.",
		RelatedScenarioID: "m15-dva-codebuild-project-iam",
	},
	{
		ID: "eq-dva-12", Track: "DVA-C03", Domain: "Containers",
		Stem: "An ECS task in an isolated private subnet cannot pull images from Amazon ECR. Which endpoints must be provisioned?",
		Options: []string{
			"ecr.api and ecr.dkr Interface Endpoints plus an S3 Gateway Endpoint for layers.",
			"Only a CloudFront distribution.",
			"A Route 53 public hosted zone.",
			"An Elastic IP on the ALB.",
		},
		CorrectIndex:      0,
		Explanation:       "ECR control API uses ecr.api, registry auth/manifest calls use ecr.dkr, and image layers are served from S3.",
		RelatedScenarioID: "m4-ecr-private-vpce-pull",
	},

	// --- SAP-C03 (12) ---
	{
		ID: "eq-sap-01", Track: "SAP-C03", Domain: "Governance",
		Stem: "A company attaches a Deny ec2:* SCP to the AWS Organizations Root. A DevOps engineer in the Management Account can still launch EC2 instances. Why?",
		Options: []string{
			"SCPs never apply to principals inside the Management Account.",
			"SCPs take 24 hours to propagate.",
			"EC2 actions are exempt from SCPs.",
			"Only IAM users are restricted by SCPs, not roles.",
		},
		CorrectIndex:      0,
		Explanation:       "By design, SCPs only restrict member accounts—the management account is never governed by SCPs.",
		RelatedScenarioID: "m2-scp-locks-out-workload",
	},
	{
		ID: "eq-sap-02", Track: "SAP-C03", Domain: "Governance",
		Stem: "A member account belongs to OU 'Prod', which has an SCP allowing only S3 and EC2, while Root has FullAWSAccess. Can a member account IAM admin call kms:CreateKey?",
		Options: []string{
			"Yes, because Root allows FullAWSAccess.",
			"No, because effective permissions require an explicit Allow at EVERY level in the SCP hierarchy.",
			"Yes, because IAM admins bypass SCPs.",
			"Only if called from us-east-1.",
		},
		CorrectIndex:      1,
		Explanation:       "SCPs are intersected across Root → OU → Account. Since OU 'Prod' omits KMS, kms:CreateKey is implicitly denied.",
		RelatedScenarioID: "m5-sap-org-ou-move-scp-quarantine",
	},
	{
		ID: "eq-sap-03", Track: "SAP-C03", Domain: "Governance",
		Stem: "What is the recommended pattern for central security engineers in Account A to audit IAM settings inside member Account B without long-lived static credentials?",
		Options: []string{
			"Create an IAM Role in Account B trusting Account A and assume it via STS.",
			"Share Account B's root access keys in Slack.",
			"Duplicate IAM users across all accounts.",
			"Store static passwords inside EC2 UserData environment variables.",
		},
		CorrectIndex:      0,
		Explanation:       "Cross-account IAM role assumption via STS issues short-lived temporary credentials with centralized CloudTrail auditing.",
		RelatedScenarioID: "m2-cross-account-assume-role",
	},
	{
		ID: "eq-sap-04", Track: "SAP-C03", Domain: "Governance",
		Stem: "A platform team needs to block creation of unapproved resources immediately while continuously flagging pre-existing violations across OUs. Which pair of Control Tower controls fits?",
		Options: []string{
			"Preventive (SCP-backed) and Detective (Config-backed) controls.",
			"Route 53 Health Checks and S3 CORS.",
			"EFS Access Points and Athena Workgroups.",
			"GuardDuty and Lambda Layers.",
		},
		CorrectIndex:      0,
		Explanation:       "Control Tower combines Preventive SCP guardrails to deny new violations and Detective Config controls to report drift.",
		RelatedScenarioID: "m2-control-tower-guardrails",
	},
	{
		ID: "eq-sap-05", Track: "SAP-C03", Domain: "Governance",
		Stem: "A member account shows anomalous API activity and must be isolated immediately while keeping CloudTrail evidence intact. What Organizations action isolates it fastest?",
		Options: []string{
			"Move the account into a Quarantine OU with a restrictive Deny-mutating-calls SCP.",
			"Delete the VPC in the management account.",
			"Increase the CloudWatch Logs retention period.",
			"Remove all S3 bucket policies.",
		},
		CorrectIndex:      0,
		Explanation:       "Moving the account to a Quarantine OU immediately imposes the OU's restrictive SCP without deleting forensic evidence.",
		RelatedScenarioID: "m5-sap-org-ou-move-scp-quarantine",
	},
	{
		ID: "eq-sap-06", Track: "SAP-C03", Domain: "IaC",
		Stem:              "Which AWS service lets enterprises declare baseline VPCs, IAM roles, and S3 buckets in version-controlled templates with drift-aware updates?",
		Options:           []string{"AWS CloudFormation", "Amazon Kinesis", "AWS X-Ray", "Amazon Cognito"},
		CorrectIndex:      0,
		Explanation:       "CloudFormation manages declarative infrastructure stacks, events, and safe change-set updates.",
		RelatedScenarioID: "m15-sap-cloudformation-stack-deploy",
	},
	{
		ID: "eq-sap-07", Track: "SAP-C03", Domain: "DevOps",
		Stem:              "A multi-stage CI/CD pipeline pulls code from CodeCommit, runs builds in CodeBuild, and deploys automatically. Which service orchestrates these stages?",
		Options:           []string{"AWS CodePipeline", "AWS Glue", "AWS Config", "Amazon Route 53"},
		CorrectIndex:      0,
		Explanation:       "CodePipeline coordinates Source, Build, Test, and Deploy stages using an S3 artifact store.",
		RelatedScenarioID: "m15-sap-codepipeline-delivery",
	},
	{
		ID: "eq-sap-08", Track: "SAP-C03", Domain: "Containers",
		Stem:              "An EKS platform team wants to grant an IAM role AmazonEKSClusterAdminPolicy cleanly via AWS APIs without hand-editing aws-auth ConfigMaps. Which feature should they use?",
		Options:           []string{"EKS Access Entries + AssociateAccessPolicy", "EC2 Key Pairs", "S3 ACLs", "CloudFront OAC"},
		CorrectIndex:      0,
		Explanation:       "EKS Access Entries map IAM principals directly to managed EKS access policies with full API auditability.",
		RelatedScenarioID: "m4-eks-access-entry-rbac",
	},
	{
		ID: "eq-sap-09", Track: "SAP-C03", Domain: "Containers",
		Stem: "In ECS with an Application Load Balancer, why do you configure target-type=ip with awsvpc mode?",
		Options: []string{
			"Each task receives its own ENI IP address and Security Group for direct ALB routing.",
			"ECS tasks cannot expose TCP ports otherwise.",
			"It bypasses VPC routing completely.",
			"It eliminates the need for a task definition.",
		},
		CorrectIndex:      0,
		Explanation:       "awsvpc gives every task an isolated ENI IP inside the VPC subnet, enabling ALB IP-mode target registration.",
		RelatedScenarioID: "m4-ecs-alb-task-health",
	},
	{
		ID: "eq-sap-10", Track: "SAP-C03", Domain: "Networking",
		Stem: "An enterprise connects 40 VPCs across production, staging, and shared services. Which topology minimizes routing complexity while supporting strict segmentation?",
		Options: []string{
			"Full-mesh VPC Peering (780 connections).",
			"AWS Transit Gateway with separate route tables per environment.",
			"Exposing every database over public Elastic IPs.",
			"Manual SSH tunnels between bastions.",
		},
		CorrectIndex:      1,
		Explanation:       "Transit Gateway centralizes hub-and-spoke connectivity and enforces isolation with dedicated route tables.",
		RelatedScenarioID: "m15-ans-tgw-vpc-return-route",
	},
	{
		ID: "eq-sap-11", Track: "SAP-C03", Domain: "DevOps",
		Stem: "When restricting who can create or update CodePipeline pipelines, which IAM condition prevents privilege escalation through the pipeline's execution role?",
		Options: []string{
			"Restrict iam:PassRole with iam:PassedToService = codepipeline.amazonaws.com and explicit role ARN allowlist.",
			"Allow iam:* on *.",
			"Disable KMS key rotation.",
			"Attach an egress-only NACL.",
		},
		CorrectIndex:      0,
		Explanation:       "Scoping iam:PassRole prevents users from passing arbitrary privileged roles to CodePipeline.",
		RelatedScenarioID: "m15-sap-codepipeline-delivery",
	},
	{
		ID: "eq-sap-12", Track: "SAP-C03", Domain: "Governance",
		Stem:              "A multi-OU landing zone must onboard new sandbox accounts with baseline compliance checks automatically. Which service provides Account Factory?",
		Options:           []string{"AWS Control Tower", "Amazon SQS", "AWS Athena", "Amazon EFS"},
		CorrectIndex:      0,
		Explanation:       "Control Tower Account Factory automates member account provisioning inside governed OUs.",
		RelatedScenarioID: "m5-sap-control-tower-multi-ou",
	},

	// --- SCS-C03 (12) ---
	{
		ID: "eq-scs-01", Track: "SCS-C03", Domain: "IAM",
		Stem:              "An IAM user belongs to an Admins group with AdministratorAccess (*:*), yet receives AccessDenied for s3:DeleteBucket due to an inline Deny statement. What is the effective decision?",
		Options:           []string{"Allow (group wins)", "Explicit Deny (always wins)", "Conditional Allow", "Escalates to root"},
		CorrectIndex:      1,
		Explanation:       "In AWS IAM policy evaluation, an explicit Deny in any applicable policy overrides every Allow.",
		RelatedScenarioID: "m1-iam-explicit-deny",
	},
	{
		ID: "eq-scs-02", Track: "SCS-C03", Domain: "KMS",
		Stem:              "A compliance rule requires that KMS requests traversing a VPC Interface Endpoint can only invoke Encrypt/Decrypt on one specific CMK. Where is that restriction enforced?",
		Options:           []string{"In the KMS VPC Endpoint Policy.", "In the EC2 Instance UserData.", "In an SQS queue attribute.", "In CloudFront behaviors."},
		CorrectIndex:      0,
		Explanation:       "Interface VPC Endpoint policies restrict which principals, actions, and KMS key ARNs may traverse the endpoint.",
		RelatedScenarioID: "m5-scs-kms-vpce-policy-restrict",
	},
	{
		ID: "eq-scs-03", Track: "SCS-C03", Domain: "KMS",
		Stem: "After enabling automatic annual rotation on a customer-managed KMS key, must applications re-encrypt historical S3 objects to remain readable?",
		Options: []string{
			"Yes, within 30 days.",
			"No, AWS retains previous key material internally to decrypt older ciphertexts transparently.",
			"Yes, only for SSE-S3.",
			"Old ciphertexts are permanently unrecoverable.",
		},
		CorrectIndex:      1,
		Explanation:       "KMS keeps all historical backing key versions so decrypt calls continue working seamlessly after rotation.",
		RelatedScenarioID: "m15-scs-kms-alias-key-rotation",
	},
	{
		ID: "eq-scs-04", Track: "SCS-C03", Domain: "Auditing",
		Stem:              "A security team created a CloudTrail trail pointing to an S3 bucket, but LookupEvents shows no delivery and GetTrailStatus reports IsLogging: false. What fixes this?",
		Options:           []string{"Call CloudTrail StartLogging on the trail.", "Delete the S3 bucket.", "Create an OpenSearch domain.", "Attach an ALB listener."},
		CorrectIndex:      0,
		Explanation:       "A trail does not record/deliver API events until StartLogging enables IsLogging = true.",
		RelatedScenarioID: "m15-scs-cloudtrail-logging-enabled",
	},
	{
		ID: "eq-scs-05", Track: "SCS-C03", Domain: "Compliance",
		Stem:              "You want continuous automated checks verifying that no S3 bucket permits public read access and recording historical config diffs. Which service delivers this?",
		Options:           []string{"AWS Config (Configuration Recorder + Config Rule)", "Amazon Athena", "AWS CodeCommit", "Amazon Route 53"},
		CorrectIndex:      0,
		Explanation:       "AWS Config records resource snapshots over time and evaluates managed or custom compliance rules continuously.",
		RelatedScenarioID: "m15-scs-config-recorder-compliance-rule",
	},
	{
		ID: "eq-scs-06", Track: "SCS-C03", Domain: "ThreatDetection",
		Stem:              "Which service provides agentless threat detection by analyzing CloudTrail, VPC Flow Logs, and DNS logs for anomalous behavior?",
		Options:           []string{"Amazon GuardDuty", "AWS Systems Manager", "Amazon EFS", "AWS Step Functions"},
		CorrectIndex:      0,
		Explanation:       "GuardDuty ingests AWS telemetry natively with zero host agents and produces severity-ranked security findings.",
		RelatedScenarioID: "m15-scs-guardduty-enable-detector",
	},
	{
		ID: "eq-scs-07", Track: "SCS-C03", Domain: "Edge",
		Stem: "You created a WAFv2 Web ACL with an IPSet blocking attacker CIDRs, yet malicious requests still reach your public ALB. What step was missed?",
		Options: []string{
			"Calling AssociateWebACL to bind the Web ACL to the ALB ARN.",
			"Attaching the IPSet to an S3 bucket.",
			"Enabling KMS rotation.",
			"Creating an ECR repository.",
		},
		CorrectIndex:      0,
		Explanation:       "A WAFv2 Web ACL only filters traffic after being explicitly associated with a protected resource.",
		RelatedScenarioID: "m15-scs-wafv2-alb-association",
	},
	{
		ID: "eq-scs-08", Track: "SCS-C03", Domain: "Edge",
		Stem:              "In which AWS region must a WAFv2 Web ACL with Scope=CLOUDFRONT be created?",
		Options:           []string{"us-west-2", "eu-west-1", "us-east-1", "ap-southeast-1"},
		CorrectIndex:      2,
		Explanation:       "Global CloudFront WAFv2 Web ACLs must always be created in us-east-1.",
		RelatedScenarioID: "m15-scs-wafv2-alb-association",
	},
	{
		ID: "eq-scs-09", Track: "SCS-C03", Domain: "Data",
		Stem:              "Which S3 control guarantees that even a rogue administrator putting a public-read bucket policy cannot expose objects publicly?",
		Options:           []string{"S3 Block Public Access", "S3 Transfer Acceleration", "S3 Intelligent-Tiering", "S3 Inventory"},
		CorrectIndex:      0,
		Explanation:       "Block Public Access overrides permissive bucket policies and ACLs to prevent accidental or unauthorized exposure.",
		RelatedScenarioID: "m15-saa-s3-public-access-block-versioning",
	},
	{
		ID: "eq-scs-10", Track: "SCS-C03", Domain: "KMS",
		Stem:              "What naming prefix is mandatory when creating a customer-managed KMS alias?",
		Options:           []string{"kms/", "alias/", "key/", "arn:"},
		CorrectIndex:      1,
		Explanation:       "Every KMS alias name must start with 'alias/'.",
		RelatedScenarioID: "m15-scs-kms-alias-key-rotation",
	},
	{
		ID: "eq-scs-11", Track: "SCS-C03", Domain: "Governance",
		Stem:              "Which IAM entity caps the maximum effective permissions a role can exercise without granting any permissions itself?",
		Options:           []string{"IAM Permissions Boundary", "IAM Instance Profile", "OIDC Provider", "STS Session Name"},
		CorrectIndex:      0,
		Explanation:       "Permissions Boundaries intersect with identity policies to enforce a hard upper bound on privileges.",
		RelatedScenarioID: "m5-soa-iam-permissions-boundary",
	},
	{
		ID: "eq-scs-12", Track: "SCS-C03", Domain: "Auditing",
		Stem:              "When investigating who deleted a Security Group rule 2 hours ago, which API lets you query management events directly?",
		Options:           []string{"cloudtrail:LookupEvents", "s3:ListBuckets", "ec2:DescribeImages", "glue:GetDatabase"},
		CorrectIndex:      0,
		Explanation:       "CloudTrail LookupEvents searches recorded management API activity by service, action, user, or resource.",
		RelatedScenarioID: "m15-scs-cloudtrail-logging-enabled",
	},

	// --- ANS-C01 (12) ---
	{
		ID: "eq-ans-01", Track: "ANS-C01", Domain: "TransitGateway",
		Stem: "Security mandates that spoke VPC 'prod' (10.10.0.0/16) must drop all traffic addressed to 'quarantine' (10.99.0.0/16) at the Transit Gateway even if broader routes exist. What route should you add?",
		Options: []string{
			"A static blackhole route for 10.99.0.0/16 in the prod TGW route table.",
			"A VPC Peering connection between prod and quarantine.",
			"An S3 Gateway Endpoint.",
			"An inbound SSH rule on the bastion.",
		},
		CorrectIndex:      0,
		Explanation:       "A blackhole route in a TGW route table explicitly drops matching traffic at the hub layer.",
		RelatedScenarioID: "m15-ans-tgw-blackhole-route",
	},
	{
		ID: "eq-ans-02", Track: "ANS-C01", Domain: "TransitGateway",
		Stem: "Both VPC A and VPC B are attached to a Transit Gateway and the TGW route table propagates both CIDRs. VPC A has a route to VPC B via TGW, yet TCP handshakes fail. What is missing?",
		Options: []string{
			"VPC B's subnet route table needs a return route pointing VPC A's CIDR to the Transit Gateway.",
			"A CloudFront distribution.",
			"An ACM certificate.",
			"A WAFv2 Web ACL.",
		},
		CorrectIndex:      0,
		Explanation:       "Routing must be symmetric/bidirectional: VPC B must route return packets for VPC A's CIDR back through the TGW.",
		RelatedScenarioID: "m15-ans-tgw-vpc-return-route",
	},
	{
		ID: "eq-ans-03", Track: "ANS-C01", Domain: "DNS",
		Stem: "An internal API record api.internal.arena resolves inside VPC 1, but instances in VPC 2 get NXDOMAIN for the same name. Both VPCs are in the same account. Why?",
		Options: []string{
			"VPC 2 has not been associated with the Route 53 Private Hosted Zone.",
			"Private Hosted Zones only work for one VPC.",
			"Route 53 requires public IPs for private zones.",
			"A NAT Gateway is required to resolve Route 53 records.",
		},
		CorrectIndex:      0,
		Explanation:       "Private Hosted Zones only answer queries originating from explicitly associated VPCs.",
		RelatedScenarioID: "m15-ans-route53-vpc-association",
	},
	{
		ID: "eq-ans-04", Track: "ANS-C01", Domain: "DNS",
		Stem:              "Which Route 53 API action atomically inserts or updates an A record inside a hosted zone?",
		Options:           []string{"ChangeResourceRecordSets", "CreateHealthCheck", "DeleteHostedZone", "ListHostedZones"},
		CorrectIndex:      0,
		Explanation:       "ChangeResourceRecordSets applies CREATE, UPSERT, and DELETE record batches atomically.",
		RelatedScenarioID: "m15-ans-route53-private-dns-record",
	},
	{
		ID: "eq-ans-05", Track: "ANS-C01", Domain: "Security",
		Stem: "In a 3-tier VPC design, how should the app tier Security Group allow HTTP traffic ONLY from the web tier Auto Scaling fleet?",
		Options: []string{
			"Reference the web tier Security Group ID as the inbound source.",
			"Allow 0.0.0.0/0 on port 8080.",
			"Hardcode one instance's private IP.",
			"Disable Security Groups completely.",
		},
		CorrectIndex:      0,
		Explanation:       "Security Group referencing adapts automatically as instances scale up, replace, or change IPs.",
		RelatedScenarioID: "m5-ans-sg-chaining-tiered",
	},
	{
		ID: "eq-ans-06", Track: "ANS-C01", Domain: "Security",
		Stem: "A NACL has Rule 100 DENY TCP/80 from 0.0.0.0/0 and Rule 200 ALLOW TCP/80 from 10.0.1.5/32. Will traffic from 10.0.1.5 pass?",
		Options: []string{
			"Yes, because /32 is more specific.",
			"No, because NACLs stop at the lowest matching rule number (Rule 100 DENY).",
			"Yes, because ALLOW always beats DENY in NACLs.",
			"Depends on the EC2 instance type.",
		},
		CorrectIndex:      1,
		Explanation:       "Unlike route tables (longest prefix match), NACLs evaluate rules strictly in ascending rule number order.",
		RelatedScenarioID: "m1-broken-nacl-sg-web",
	},
	{
		ID: "eq-ans-07", Track: "ANS-C01", Domain: "Peering",
		Stem: "A requester created a VPC peering connection with an accepter VPC, and requester route tables already point to pcx-1234. Status is still 'pending-acceptance'. What must happen next?",
		Options: []string{
			"Accept the peering connection in the accepter VPC and add the return route in the accepter route table.",
			"Create an Internet Gateway.",
			"Attach an EBS volume.",
			"Restart the VPC router container.",
		},
		CorrectIndex:      0,
		Explanation:       "Peering traffic flows only after the accepter accepts the connection AND both VPC route tables carry routes to the peer CIDR.",
		RelatedScenarioID: "m5-saa-vpc-peering-blackhole",
	},
	{
		ID: "eq-ans-08", Track: "ANS-C01", Domain: "Endpoints",
		Stem: "An EC2 instance in a private subnet has a route table with ONLY the local VPC route. It must reach S3 over the AWS backbone. What is required?",
		Options: []string{
			"An S3 Gateway VPC Endpoint attached to that route table.",
			"A public IP address on the EC2 instance.",
			"A Route 53 CNAME pointing to s3.amazonaws.com.",
			"An open NACL rule for port 22.",
		},
		CorrectIndex:      0,
		Explanation:       "Adding an S3 Gateway Endpoint injects the S3 prefix-list route pointing to the vpce-xxx target.",
		RelatedScenarioID: "m1-private-s3-vpce",
	},
	{
		ID: "eq-ans-09", Track: "ANS-C01", Domain: "LoadBalancing",
		Stem: "Which network misconfiguration most frequently causes healthy web containers behind an ALB to appear 'unhealthy'?",
		Options: []string{
			"The backend Security Group blocks inbound health check traffic on the target port.",
			"The VPC has DNS hostnames enabled.",
			"The ALB is in a public subnet.",
			"S3 Versioning is disabled.",
		},
		CorrectIndex:      0,
		Explanation:       "Targets must allow inbound connections on the health-check port from the ALB's Security Group or subnet.",
		RelatedScenarioID: "m3-alb-unhealthy-target-sg",
	},
	{
		ID: "eq-ans-10", Track: "ANS-C01", Domain: "Egress",
		Stem: "How do you enable private subnet EC2 instances to pull OS security patches from the internet without allowing unsolicited inbound internet traffic?",
		Options: []string{
			"Route 0.0.0.0/0 from the private subnet to a NAT Gateway in a public subnet.",
			"Attach an Internet Gateway directly to the private subnet.",
			"Create an S3 Gateway Endpoint.",
			"Add a blackhole route for 0.0.0.0/0.",
		},
		CorrectIndex:      0,
		Explanation:       "NAT Gateway allows outbound-initiated internet egress while dropping unsolicited inbound connections.",
		RelatedScenarioID: "m5-saa-nat-private-egress",
	},
	{
		ID: "eq-ans-11", Track: "ANS-C01", Domain: "TransitGateway",
		Stem:              "How many pairwise VPC Peering connections are required to fully mesh 10 VPCs without a Transit Gateway?",
		Options:           []string{"10", "20", "45", "100"},
		CorrectIndex:      2,
		Explanation:       "A full mesh of N VPCs requires N*(N-1)/2 = 10*9/2 = 45 peering connections, whereas TGW needs only 10 attachments.",
		RelatedScenarioID: "m15-ans-tgw-vpc-return-route",
	},
	{
		ID: "eq-ans-12", Track: "ANS-C01", Domain: "DNS",
		Stem: "What makes a Route 53 Alias record preferable to a CNAME at the root apex domain (example.com)?",
		Options: []string{
			"CNAME is forbidden at the DNS zone apex by RFC standards, while Alias records are supported natively.",
			"Alias records disable TLS encryption.",
			"CNAME records only work for IPv6.",
			"Alias records bypass Security Groups.",
		},
		CorrectIndex:      0,
		Explanation:       "DNS forbids CNAME records at the zone apex; Route 53 Alias records map the apex directly to ALBs, CloudFront, or S3.",
		RelatedScenarioID: "m15-ans-route53-private-dns-record",
	},
}

func questionsForTrack(track string) []ExamQuestion {
	return questionsForTrackVariant(track, 0)
}

func questionsForTrackVariant(track string, variant int) []ExamQuestion {
	norm := NormalizeTrackCode(track)
	var out []ExamQuestion
	for _, q := range curatedQuestions {
		if norm != "" && norm != "All" && q.Track != norm {
			continue
		}
		if variant > 0 && q.Variant != variant {
			continue
		}
		out = append(out, q)
	}
	return out
}

func variantsForTrack(track string) []ExamVariantInfo {
	norm := NormalizeTrackCode(track)
	counts := map[int]int{}
	for _, q := range curatedQuestions {
		if q.Track == norm && q.Variant > 0 {
			counts[q.Variant]++
		}
	}
	out := make([]ExamVariantInfo, 0, len(examVariantNames))
	for v := 1; v <= 4; v++ {
		if counts[v] == 0 {
			continue
		}
		out = append(out, ExamVariantInfo{
			Variant:       v,
			Name:          examVariantNames[v],
			QuestionCount: counts[v],
		})
	}
	return out
}

func questionByID(id string) (ExamQuestion, bool) {
	for _, q := range curatedQuestions {
		if q.ID == id {
			return q, true
		}
	}
	return ExamQuestion{}, false
}

func init() {
	// Mark baseline curatedQuestions as Variant 1 before appending Variants 2-4.
	for i := range curatedQuestions {
		if curatedQuestions[i].Variant == 0 {
			curatedQuestions[i].Variant = 1
		}
	}
	curatedQuestions = append(curatedQuestions, extraSAAQuestions...)
	curatedQuestions = append(curatedQuestions, extraSOAQuestions...)
	curatedQuestions = append(curatedQuestions, extraDVAQuestions...)
	curatedQuestions = append(curatedQuestions, extraSAPQuestions...)
	curatedQuestions = append(curatedQuestions, extraSCSQuestions...)
	curatedQuestions = append(curatedQuestions, extraANSQuestions...)
}
