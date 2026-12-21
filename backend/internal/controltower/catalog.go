package controltower

const (
	ControlRegionDeny              = "arn:aws:controltower:us-east-1::control/AWS-GR_REGION_DENY"
	ControlDisallowDeleteVPC       = "arn:aws:controltower:us-east-1::control/AWS-GR_DISALLOW_DELETE_VPC"
	ControlDisallowPublicS3        = "arn:aws:controltower:us-east-1::control/AWS-GR_DISALLOW_PUBLIC_S3_POLICY"
	ControlDisallowRootAccess      = "arn:aws:controltower:us-east-1::control/AWS-GR_DISALLOW_ROOT_ACCESS"
	ControlDisallowIAMUserCreation = "arn:aws:controltower:us-east-1::control/AWS-GR_DISALLOW_IAM_USER_CREATION"
	ControlDisallowDeleteTrail     = "arn:aws:controltower:us-east-1::control/AWS-GR_DISALLOW_DELETE_CLOUDTRAIL"
	ControlDisallowIGW             = "arn:aws:controltower:us-east-1::control/AWS-GR_DISALLOW_INTERNET_GATEWAY"
	ControlDetectPublicSGSSH       = "arn:aws:controltower:us-east-1::control/AWS-GR_DETECT_PUBLIC_SG_SSH"
	ControlDetectPublicSGRDP       = "arn:aws:controltower:us-east-1::control/AWS-GR_DETECT_PUBLIC_SG_RDP"
	ControlDetectUnencryptEBS      = "arn:aws:controltower:us-east-1::control/AWS-GR_DETECT_UNENCRYPTED_EBS"
	ControlDetectMissingS3VPCE     = "arn:aws:controltower:us-east-1::control/AWS-GR_DETECT_MISSING_S3_VPCE"
	ControlDetectIMDSv1            = "arn:aws:controltower:us-east-1::control/AWS-GR_DETECT_EC2_IMDSV1"
	ControlDetectVPCNoFlowLogs     = "arn:aws:controltower:us-east-1::control/AWS-GR_DETECT_VPC_NO_FLOW_LOGS"
	ControlDetectIAMAdminNoBound   = "arn:aws:controltower:us-east-1::control/AWS-GR_DETECT_IAM_ADMIN_NO_BOUNDARY"
)

func BuiltInCatalog() []ControlDefinition {
	return []ControlDefinition{
		{
			Identifier:  ControlRegionDeny,
			Name:        "Region Deny Guardrail",
			Behavior:    "PREVENTIVE",
			Severity:    "HIGH",
			Description: "Denies non-global AWS actions outside the allowed region (us-east-1).",
			SCPDocument: `{"Version":"2012-10-17","Statement":[{"Sid":"GRRegionDeny","Effect":"Deny","NotAction":["iam:*","sts:*","organizations:*","controltower:*","s3:ListAllMyBuckets"],"Resource":"*","Condition":{"StringNotEquals":{"aws:RequestedRegion":"us-east-1"}}}]}`,
		},
		{
			Identifier:  ControlDisallowDeleteVPC,
			Name:        "Disallow VPC/Subnet Deletion",
			Behavior:    "PREVENTIVE",
			Severity:    "HIGH",
			Description: "Prevents member accounts from deleting VPCs, subnets, or detaching Internet Gateways.",
			SCPDocument: `{"Version":"2012-10-17","Statement":[{"Sid":"GRDisallowDeleteVPC","Effect":"Deny","Action":["ec2:DeleteVpc","ec2:DeleteSubnet","ec2:DetachInternetGateway"],"Resource":"*"}]}`,
		},
		{
			Identifier:  ControlDisallowPublicS3,
			Name:        "Disallow S3 Bucket Policy Modification",
			Behavior:    "PREVENTIVE",
			Severity:    "HIGH",
			Description: "Prevents member accounts from modifying S3 bucket policies directly.",
			SCPDocument: `{"Version":"2012-10-17","Statement":[{"Sid":"GRDisallowPublicS3","Effect":"Deny","Action":["s3:PutBucketPolicy"],"Resource":"*"}]}`,
		},
		{
			Identifier:  ControlDisallowRootAccess,
			Name:        "Disallow Root User Actions",
			Behavior:    "PREVENTIVE",
			Severity:    "HIGH",
			Description: "Denies all actions performed by a member account root principal.",
			SCPDocument: `{"Version":"2012-10-17","Statement":[{"Sid":"GRDisallowRoot","Effect":"Deny","Action":"*","Resource":"*","Condition":{"StringLike":{"aws:PrincipalArn":"arn:aws:iam::*:root"}}}]}`,
		},
		{
			Identifier:  ControlDisallowIAMUserCreation,
			Name:        "Disallow IAM User & Access Key Creation",
			Behavior:    "PREVENTIVE",
			Severity:    "HIGH",
			Description: "Prevents member accounts from creating static IAM users or long-lived access keys.",
			SCPDocument: `{"Version":"2012-10-17","Statement":[{"Sid":"GRDisallowIAMUsers","Effect":"Deny","Action":["iam:CreateUser","iam:CreateAccessKey"],"Resource":"*"}]}`,
		},
		{
			Identifier:  ControlDisallowDeleteTrail,
			Name:        "Disallow CloudTrail Tampering",
			Behavior:    "PREVENTIVE",
			Severity:    "HIGH",
			Description: "Prevents member accounts from stopping, deleting, or updating CloudTrail audit trails.",
			SCPDocument: `{"Version":"2012-10-17","Statement":[{"Sid":"GRDisallowTrailTamper","Effect":"Deny","Action":["cloudtrail:DeleteTrail","cloudtrail:StopLogging","cloudtrail:UpdateTrail"],"Resource":"*"}]}`,
		},
		{
			Identifier:  ControlDisallowIGW,
			Name:        "Disallow Internet Gateway Creation",
			Behavior:    "PREVENTIVE",
			Severity:    "MEDIUM",
			Description: "Prevents member accounts from creating or attaching new Internet Gateways.",
			SCPDocument: `{"Version":"2012-10-17","Statement":[{"Sid":"GRDisallowIGW","Effect":"Deny","Action":["ec2:CreateInternetGateway","ec2:AttachInternetGateway"],"Resource":"*"}]}`,
		},
		{
			Identifier:  ControlDetectPublicSGSSH,
			Name:        "Detect Unrestricted SSH (TCP/22)",
			Behavior:    "DETECTIVE",
			Severity:    "HIGH",
			Description: "Flags any Security Group allowing inbound TCP port 22 from 0.0.0.0/0.",
		},
		{
			Identifier:  ControlDetectPublicSGRDP,
			Name:        "Detect Unrestricted RDP (TCP/3389)",
			Behavior:    "DETECTIVE",
			Severity:    "HIGH",
			Description: "Flags any Security Group allowing inbound TCP port 3389 from 0.0.0.0/0.",
		},
		{
			Identifier:  ControlDetectUnencryptEBS,
			Name:        "Detect Unencrypted EBS Volumes",
			Behavior:    "DETECTIVE",
			Severity:    "MEDIUM",
			Description: "Flags any EBS volume in governed accounts where encryption is disabled.",
		},
		{
			Identifier:  ControlDetectMissingS3VPCE,
			Name:        "Detect VPCs Missing S3 Gateway Endpoint",
			Behavior:    "DETECTIVE",
			Severity:    "MEDIUM",
			Description: "Flags any VPC in governed accounts lacking an available S3 Gateway VPC Endpoint.",
		},
		{
			Identifier:  ControlDetectIMDSv1,
			Name:        "Detect EC2 Instances Allowing IMDSv1",
			Behavior:    "DETECTIVE",
			Severity:    "HIGH",
			Description: "Flags running EC2 instances where IMDSv2 HttpTokens is not set to required.",
		},
		{
			Identifier:  ControlDetectVPCNoFlowLogs,
			Name:        "Detect VPCs Missing Active Flow Logs",
			Behavior:    "DETECTIVE",
			Severity:    "MEDIUM",
			Description: "Flags any VPC in governed accounts without an ACTIVE VPC Flow Log.",
		},
		{
			Identifier:  ControlDetectIAMAdminNoBound,
			Name:        "Detect IAM Wildcard Admin Without Boundary",
			Behavior:    "DETECTIVE",
			Severity:    "HIGH",
			Description: "Flags IAM users or roles granting wildcard (*) inline permissions without a Permissions Boundary.",
		},
	}
}

func FindControl(identifier string) (ControlDefinition, bool) {
	for _, c := range BuiltInCatalog() {
		if c.Identifier == identifier {
			return c, true
		}
	}
	return ControlDefinition{}, false
}

func BuiltInBaselines(region string) []BaselineDefinition {
	if region == "" {
		region = "us-east-1"
	}
	return []BaselineDefinition{
		{
			Arn:         "arn:aws:controltower:" + region + "::baseline/AWSControlTowerBaseline",
			Name:        "AWSControlTowerBaseline",
			Description: "Configures AWS Control Tower governance, Config recorder, and CloudTrail guardrails on target OUs.",
		},
		{
			Arn:         "arn:aws:controltower:" + region + "::baseline/IdentityCenterBaseline",
			Name:        "IdentityCenterBaseline",
			Description: "Enables IAM Identity Center integration and standard permission sets across accounts in target OUs.",
		},
	}
}

func FindBaseline(region, identifier string) (BaselineDefinition, bool) {
	for _, b := range BuiltInBaselines(region) {
		if b.Arn == identifier || b.Name == identifier {
			return b, true
		}
	}
	return BaselineDefinition{}, false
}
