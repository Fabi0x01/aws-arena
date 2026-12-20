package iam

import (
	"path"
	"sort"
	"strings"
)

const awsManagedPolicyPrefix = "arn:aws:iam::aws:policy/"

func IsAWSManagedPolicyARN(arn string) bool {
	return strings.HasPrefix(arn, awsManagedPolicyPrefix)
}

func AWSManagedPolicyPath(arn string) string {
	if !IsAWSManagedPolicyARN(arn) {
		return "/"
	}
	rel := strings.TrimPrefix(arn, awsManagedPolicyPrefix)
	dir := path.Dir(rel)
	if dir == "." || dir == "/" || dir == "" {
		return "/"
	}
	return "/" + strings.Trim(dir, "/") + "/"
}

func awsManaged(relPath string, stmts ...Statement) ManagedPolicy {
	arn := awsManagedPolicyPrefix + relPath
	name := path.Base(relPath)
	return ManagedPolicy{
		ARN:       arn,
		AccountID: "aws",
		Name:      name,
		Document: PolicyDoc{
			Version:   "2012-10-17",
			Statement: stmts,
		},
	}
}

func allowStmt(actions ...string) Statement {
	return Statement{Effect: "Allow", Action: StringOrSlice(actions), Resource: StringOrSlice{"*"}}
}

var awsManagedPolicies = []ManagedPolicy{
	awsManaged("AdministratorAccess", allowStmt("*")),
	awsManaged("ReadOnlyAccess", allowStmt(
		"s3:Get*", "s3:List*", "s3:Describe*",
		"ec2:Describe*", "ec2:Get*", "ec2:List*",
		"iam:Get*", "iam:List*", "iam:Generate*",
		"organizations:Describe*", "organizations:List*",
		"dynamodb:BatchGetItem", "dynamodb:Describe*", "dynamodb:Get*", "dynamodb:List*", "dynamodb:Query", "dynamodb:Scan",
		"sqs:ReceiveMessage", "sqs:GetQueueAttributes", "sqs:GetQueueUrl", "sqs:List*",
		"sns:Get*", "sns:List*",
		"lambda:Get*", "lambda:List*",
		"logs:FilterLogEvents", "logs:Get*", "logs:Describe*", "logs:List*", "logs:StartQuery",
		"cloudwatch:Describe*", "cloudwatch:Get*", "cloudwatch:List*",
		"ecr:BatchGetImage", "ecr:BatchCheckLayerAvailability", "ecr:GetDownloadUrlForLayer", "ecr:GetAuthorizationToken", "ecr:GetRepositoryPolicy", "ecr:Describe*", "ecr:List*",
		"ecs:Describe*", "ecs:List*",
		"eks:Describe*", "eks:List*",
		"rds:Describe*", "rds:List*",
		"elasticloadbalancing:Describe*", "autoscaling:Describe*",
		"route53:Get*", "route53:List*",
		"wafv2:Get*", "wafv2:List*",
		"events:Describe*", "events:List*",
		"kms:Describe*", "kms:List*", "kms:GetKeyPolicy", "kms:GetKeyRotationStatus", "kms:GetPublicKey",
		"secretsmanager:DescribeSecret", "secretsmanager:ListSecrets", "secretsmanager:ListSecretVersionIds", "secretsmanager:GetResourcePolicy",
		"ssm:Describe*", "ssm:List*",
		"sts:GetCallerIdentity",
		"cloudtrail:Describe*", "cloudtrail:Get*", "cloudtrail:List*", "cloudtrail:LookupEvents",
		"elasticfilesystem:Describe*", "elasticfilesystem:List*",
		"config:Describe*", "config:Get*", "config:List*",
		"acm:Describe*", "acm:Get*", "acm:List*",
	)),
	awsManaged("PowerUserAccess",
		Statement{
			Effect:    "Allow",
			NotAction: StringOrSlice{"iam:*", "organizations:*", "account:*"},
			Resource:  StringOrSlice{"*"},
		},
		allowStmt("organizations:DescribeOrganization", "account:ListRegions"),
	),
	awsManaged("IAMReadOnlyAccess", allowStmt("iam:GenerateCredentialReport", "iam:GenerateServiceLastAccessedDetails", "iam:Get*", "iam:List*", "iam:SimulateCustomPolicy", "iam:SimulatePrincipalPolicy")),
	awsManaged("IAMFullAccess", allowStmt("iam:*")),
	awsManaged("AmazonS3ReadOnlyAccess", allowStmt("s3:Get*", "s3:List*", "s3:Describe*", "s3-object-lambda:Get*", "s3-object-lambda:List*")),
	awsManaged("AmazonS3FullAccess", allowStmt("s3:*", "s3-object-lambda:*")),
	awsManaged("AmazonEC2ReadOnlyAccess", allowStmt("ec2:Describe*", "ec2:Get*", "ec2:List*", "elasticloadbalancing:Describe*", "cloudwatch:ListMetrics", "cloudwatch:GetMetricStatistics", "cloudwatch:Describe*", "autoscaling:Describe*")),
	awsManaged("AmazonEC2FullAccess", allowStmt("ec2:*", "elasticloadbalancing:*", "cloudwatch:*", "autoscaling:*")),
	awsManaged("AmazonVPCReadOnlyAccess", allowStmt("ec2:DescribeVpc*", "ec2:DescribeSubnet*", "ec2:DescribeRouteTable*", "ec2:DescribeInternetGateway*", "ec2:DescribeNatGateway*", "ec2:DescribeNetworkAcl*", "ec2:DescribeSecurityGroup*", "ec2:DescribeAddresses", "ec2:DescribeAvailabilityZones", "ec2:DescribeNetworkInterface*")),
	awsManaged("AmazonVPCFullAccess", allowStmt("ec2:*Vpc*", "ec2:*Subnet*", "ec2:*Route*", "ec2:*InternetGateway*", "ec2:*NatGateway*", "ec2:*NetworkAcl*", "ec2:*SecurityGroup*", "ec2:*Address*", "ec2:*NetworkInterface*", "ec2:Describe*")),
	awsManaged("AmazonDynamoDBReadOnlyAccess", allowStmt("dynamodb:BatchGetItem", "dynamodb:Describe*", "dynamodb:Get*", "dynamodb:List*", "dynamodb:Query", "dynamodb:Scan")),
	awsManaged("AmazonDynamoDBFullAccess", allowStmt("dynamodb:*")),
	awsManaged("AmazonSQSReadOnlyAccess", allowStmt("sqs:GetQueueAttributes", "sqs:GetQueueUrl", "sqs:ListDeadLetterSourceQueues", "sqs:ListQueues", "sqs:ListQueueTags", "sqs:ReceiveMessage")),
	awsManaged("AmazonSQSFullAccess", allowStmt("sqs:*")),
	awsManaged("AmazonSNSReadOnlyAccess", allowStmt("sns:Get*", "sns:List*")),
	awsManaged("AmazonSNSFullAccess", allowStmt("sns:*")),
	awsManaged("AWSLambda_FullAccess", allowStmt("lambda:*", "logs:DescribeLogGroups", "logs:DescribeLogStreams", "logs:GetLogEvents", "logs:FilterLogEvents", "iam:PassRole")),
	awsManaged("AWSLambda_ReadOnlyAccess", allowStmt("lambda:Get*", "lambda:List*", "logs:Describe*", "logs:Get*", "logs:FilterLogEvents")),
	awsManaged("service-role/AWSLambdaBasicExecutionRole", allowStmt("logs:CreateLogGroup", "logs:CreateLogStream", "logs:PutLogEvents")),
	awsManaged("service-role/AWSLambdaVPCAccessExecutionRole", allowStmt("logs:CreateLogGroup", "logs:CreateLogStream", "logs:PutLogEvents", "ec2:CreateNetworkInterface", "ec2:DescribeNetworkInterfaces", "ec2:DescribeSubnets", "ec2:DeleteNetworkInterface", "ec2:AssignPrivateIpAddresses", "ec2:UnassignPrivateIpAddresses")),
	awsManaged("AmazonRDSReadOnlyAccess", allowStmt("rds:Describe*", "rds:ListTagsForResource", "cloudwatch:GetMetricStatistics", "cloudwatch:ListMetrics")),
	awsManaged("AmazonRDSFullAccess", allowStmt("rds:*")),
	awsManaged("AmazonEKSClusterPolicy", allowStmt("ec2:Describe*", "ec2:CreateNetworkInterface", "ec2:DeleteNetworkInterface", "ec2:ModifyNetworkInterfaceAttribute", "ec2:CreateSecurityGroup", "ec2:AuthorizeSecurityGroupIngress", "ec2:AuthorizeSecurityGroupEgress", "ec2:RevokeSecurityGroupIngress", "ec2:RevokeSecurityGroupEgress", "elasticloadbalancing:*", "logs:CreateLogGroup", "logs:PutLogEvents")),
	awsManaged("AmazonEKSWorkerNodePolicy", allowStmt("ec2:DescribeInstances", "ec2:DescribeInstanceStatus", "ec2:DescribeRouteTables", "ec2:DescribeSecurityGroups", "ec2:DescribeSubnets", "ec2:DescribeVolumes", "ec2:DescribeVpcs", "eks:DescribeCluster", "ecr:GetAuthorizationToken", "ecr:BatchCheckLayerAvailability", "ecr:GetDownloadUrlForLayer", "ecr:BatchGetImage")),
	awsManaged("AmazonEKS_CNI_Policy", allowStmt("ec2:AssignPrivateIpAddresses", "ec2:AttachNetworkInterface", "ec2:CreateNetworkInterface", "ec2:DeleteNetworkInterface", "ec2:DescribeInstances", "ec2:DescribeTags", "ec2:DescribeNetworkInterfaces", "ec2:DescribeInstanceTypes", "ec2:DetachNetworkInterface", "ec2:ModifyNetworkInterfaceAttribute", "ec2:UnassignPrivateIpAddresses", "ec2:CreateTags")),
	awsManaged("AmazonEC2ContainerRegistryReadOnly", allowStmt("ecr:GetAuthorizationToken", "ecr:BatchCheckLayerAvailability", "ecr:GetDownloadUrlForLayer", "ecr:GetRepositoryPolicy", "ecr:DescribeRepositories", "ecr:ListImages", "ecr:DescribeImages", "ecr:BatchGetImage")),
	awsManaged("AmazonEC2ContainerRegistryPowerUser", allowStmt("ecr:GetAuthorizationToken", "ecr:BatchCheckLayerAvailability", "ecr:GetDownloadUrlForLayer", "ecr:GetRepositoryPolicy", "ecr:DescribeRepositories", "ecr:ListImages", "ecr:DescribeImages", "ecr:BatchGetImage", "ecr:InitiateLayerUpload", "ecr:UploadLayerPart", "ecr:CompleteLayerUpload", "ecr:PutImage")),
	awsManaged("service-role/AmazonECSTaskExecutionRolePolicy", allowStmt("ecr:GetAuthorizationToken", "ecr:BatchCheckLayerAvailability", "ecr:GetDownloadUrlForLayer", "ecr:BatchGetImage", "logs:CreateLogStream", "logs:PutLogEvents")),
	awsManaged("AmazonSSMManagedInstanceCore", allowStmt("ssm:DescribeAssociation", "ssm:GetDeployablePatchSnapshotForInstance", "ssm:GetDocument", "ssm:DescribeDocument", "ssm:GetManifest", "ssm:ListAssociations", "ssm:ListInstanceAssociations", "ssm:PutInventory", "ssm:PutComplianceItems", "ssm:PutConfigurePackageResult", "ssm:UpdateAssociationStatus", "ssm:UpdateInstanceAssociationStatus", "ssm:UpdateInstanceInformation", "ssmmessages:*", "ec2messages:*")),
	awsManaged("CloudWatchReadOnlyAccess", allowStmt("cloudwatch:Describe*", "cloudwatch:Get*", "cloudwatch:List*", "logs:Describe*", "logs:Get*", "logs:List*", "logs:FilterLogEvents", "logs:StartQuery", "logs:GetQueryResults")),
	awsManaged("CloudWatchFullAccess", allowStmt("cloudwatch:*", "logs:*", "sns:CreateTopic", "sns:ListTopics", "sns:Subscribe")),
	awsManaged("SecretsManagerReadWrite", allowStmt("secretsmanager:*")),
}

var awsManagedPolicyByARN = func() map[string]ManagedPolicy {
	m := make(map[string]ManagedPolicy, len(awsManagedPolicies))
	for _, p := range awsManagedPolicies {
		m[p.ARN] = p
	}
	return m
}()

func LookupAWSManagedPolicy(arn string) (*ManagedPolicy, bool) {
	p, ok := awsManagedPolicyByARN[arn]
	if !ok {
		return nil, false
	}
	cp := p
	return &cp, true
}

func ListAWSManagedPolicies() []ManagedPolicy {
	out := make([]ManagedPolicy, len(awsManagedPolicies))
	copy(out, awsManagedPolicies)
	sort.Slice(out, func(i, j int) bool {
		return out[i].ARN < out[j].ARN
	})
	return out
}
