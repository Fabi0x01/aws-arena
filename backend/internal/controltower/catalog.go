package controltower

const (
	ControlRegionDeny          = "arn:aws:controltower:us-east-1::control/AWS-GR_REGION_DENY"
	ControlDisallowDeleteVPC   = "arn:aws:controltower:us-east-1::control/AWS-GR_DISALLOW_DELETE_VPC"
	ControlDisallowPublicS3    = "arn:aws:controltower:us-east-1::control/AWS-GR_DISALLOW_PUBLIC_S3_POLICY"
	ControlDisallowRootAccess  = "arn:aws:controltower:us-east-1::control/AWS-GR_DISALLOW_ROOT_ACCESS"
	ControlDetectPublicSGSSH   = "arn:aws:controltower:us-east-1::control/AWS-GR_DETECT_PUBLIC_SG_SSH"
	ControlDetectUnencryptEBS  = "arn:aws:controltower:us-east-1::control/AWS-GR_DETECT_UNENCRYPTED_EBS"
	ControlDetectMissingS3VPCE = "arn:aws:controltower:us-east-1::control/AWS-GR_DETECT_MISSING_S3_VPCE"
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
			Identifier:  ControlDetectPublicSGSSH,
			Name:        "Detect Unrestricted SSH (TCP/22)",
			Behavior:    "DETECTIVE",
			Severity:    "HIGH",
			Description: "Flags any Security Group allowing inbound TCP port 22 from 0.0.0.0/0.",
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
