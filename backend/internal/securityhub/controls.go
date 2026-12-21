package securityhub

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
)

const (
	FSBPStandardARN = "arn:aws:securityhub:::ruleset/aws-foundational-security-best-practices/v/1.0.0"
	CISStandardARN  = "arn:aws:securityhub:::ruleset/cis-aws-foundations-benchmark/v/1.4.0"
)

func BuiltInControls() []ControlDef {
	return []ControlDef{
		{ID: "EC2.19", Title: "Security groups should not allow unrestricted incoming traffic to high-risk ports", Description: "SSH (22) and RDP (3389) should not allow 0.0.0.0/0", Severity: "HIGH", Standard: "fsbp"},
		{ID: "EC2.2", Title: "VPC default security group should not allow inbound or outbound traffic", Description: "Restrict default SG rules", Severity: "MEDIUM", Standard: "fsbp"},
		{ID: "EC2.8", Title: "EC2 instances should use IMDSv2", Description: "Require HttpTokens=required", Severity: "HIGH", Standard: "fsbp"},
		{ID: "EC2.3", Title: "Attached EBS volumes should be encrypted", Description: "Enable EBS encryption", Severity: "MEDIUM", Standard: "fsbp"},
		{ID: "EC2.6", Title: "VPC flow logging should be enabled in all VPCs", Description: "Enable flow logs", Severity: "MEDIUM", Standard: "fsbp"},
		{ID: "EC2.10", Title: "VPC should have S3 Gateway endpoint", Description: "Private S3 access via Gateway VPCE", Severity: "LOW", Standard: "fsbp"},
		{ID: "IAM.1", Title: "IAM policies should not allow full '*:*' administrative privileges", Description: "Follow least privilege", Severity: "CRITICAL", Standard: "fsbp"},
		{ID: "IAM.4", Title: "IAM role trust policies should not allow anonymous Principal '*'", Description: "Restrict assume-role principals", Severity: "CRITICAL", Standard: "fsbp"},
		{ID: "EKS.1", Title: "EKS endpoint public access should be restricted", Description: "Disable unrestricted public endpoint", Severity: "HIGH", Standard: "fsbp"},
		{ID: "ECR.1", Title: "ECR private repositories should have image scanning enabled", Description: "Enable scanOnPush", Severity: "MEDIUM", Standard: "fsbp"},
		{ID: "ECR.2", Title: "ECR private repositories should have immutable image tags", Description: "Set imageTagMutability=IMMUTABLE", Severity: "MEDIUM", Standard: "fsbp"},
		{ID: "ELB.2", Title: "Internet-facing ALBs should redirect HTTP to HTTPS", Description: "Use HTTPS listeners", Severity: "MEDIUM", Standard: "fsbp"},
		{ID: "RDS.2", Title: "RDS DB instances should prohibit public access", Description: "Set PubliclyAccessible=false", Severity: "CRITICAL", Standard: "fsbp"},
		{ID: "RDS.3", Title: "RDS DB instances should have encryption at rest enabled", Description: "Set StorageEncrypted=true", Severity: "MEDIUM", Standard: "fsbp"},
		{ID: "RDS.11", Title: "RDS instances should have automated backups enabled (>=7 days)", Description: "Set BackupRetentionPeriod>=7", Severity: "MEDIUM", Standard: "fsbp"},
		{ID: "CIS.1.16", Title: "Ensure IAM policies with full admin privileges are reviewed", Description: "CIS 1.16 admin policy check", Severity: "HIGH", Standard: "cis"},
		{ID: "CIS.3.1", Title: "Ensure CloudTrail multi-region trail is enabled", Description: "CIS 3.1 CloudTrail active trail", Severity: "HIGH", Standard: "cis"},
	}
}

func severityNorm(label string) int {
	switch strings.ToUpper(label) {
	case "CRITICAL":
		return 90
	case "HIGH":
		return 70
	case "MEDIUM":
		return 40
	case "LOW":
		return 20
	default:
		return 0
	}
}

func evaluateLiveControls(ctx context.Context, d *db.Store, iamStore *iam.Store, _ *iam.Evaluator, sid, acct, reg string, extraCheck func(context.Context, string, string, string) (bool, []Finding)) []Finding {
	now := nowStr()
	prodARN := fmt.Sprintf("arn:aws:securityhub:%s:%s:product/aws/securityhub", reg, acct)
	findings := make([]Finding, 0)
	add := func(ctrl ControlDef, resType, resID string, failed bool, detail string) {
		status := "PASSED"
		if failed {
			status = "FAILED"
		}
		findings = append(findings, Finding{
			SchemaVersion: "2018-10-08",
			ID:            fmt.Sprintf("%s/%s/%s/%s", reg, acct, ctrl.ID, resID),
			ProductArn:    prodARN,
			GeneratorId:   ctrl.ID,
			AwsAccountId:  acct,
			Region:        reg,
			Title:         ctrl.Title,
			Description:   detail,
			Severity:      Severity{Label: ctrl.Severity, Normalized: severityNorm(ctrl.Severity)},
			Compliance:    Compliance{Status: status},
			Workflow:      Workflow{Status: "NEW"},
			Resources:     []Resource{{Type: resType, ID: resID, Region: reg}},
			RecordState:   "ACTIVE",
			CreatedAt:     now,
			UpdatedAt:     now,
		})
	}

	ctrlByID := map[string]ControlDef{}
	for _, c := range BuiltInControls() {
		ctrlByID[c.ID] = c
	}

	// EC2 Security Groups, VPCs, FlowLogs, Instances, Volumes, VPCEs
	if rows, err := d.ReadDB().QueryContext(ctx,
		`SELECT kind, id, data_json FROM ec2_resources WHERE session_id=? AND account_id=? AND (region='' OR region=?)`,
		sid, acct, reg); err == nil {
		hasS3VPCE := map[string]bool{}
		hasFlowLog := map[string]bool{}
		vpcs := []string{}
		for rows.Next() {
			var kind, id, raw string
			if rows.Scan(&kind, &id, &raw) != nil {
				continue
			}
			switch kind {
			case "sg":
				var sg ec2cp.SecurityGroup
				if json.Unmarshal([]byte(raw), &sg) != nil {
					continue
				}
				openHighRisk := false
				for _, r := range sg.Ingress {
					if r.CidrIP == "0.0.0.0/0" || r.CidrIP == "::/0" {
						if r.Protocol == "-1" || (r.FromPort <= 22 && r.ToPort >= 22) || (r.FromPort <= 3389 && r.ToPort >= 3389) {
							openHighRisk = true
						}
					}
				}
				add(ctrlByID["EC2.19"], "AwsEc2SecurityGroup", sg.ID, openHighRisk, fmt.Sprintf("Security group %s (%s) ingress check for ports 22/3389/all", sg.ID, sg.Name))
				if sg.Name == "default" {
					add(ctrlByID["EC2.2"], "AwsEc2SecurityGroup", sg.ID, len(sg.Ingress) > 0, fmt.Sprintf("Default security group %s rule count=%d", sg.ID, len(sg.Ingress)))
				}
			case "instance":
				var inst ec2cp.Instance
				if json.Unmarshal([]byte(raw), &inst) == nil && inst.State != "terminated" {
					imdsv1 := !strings.EqualFold(inst.HttpTokens, "required")
					add(ctrlByID["EC2.8"], "AwsEc2Instance", id, imdsv1, fmt.Sprintf("Instance %s http_tokens=%s", id, inst.HttpTokens))
				}
			case "volume":
				var vol ec2cp.Volume
				if json.Unmarshal([]byte(raw), &vol) == nil {
					add(ctrlByID["EC2.3"], "AwsEc2Volume", id, !vol.Encrypted, fmt.Sprintf("EBS volume %s encrypted=%t", id, vol.Encrypted))
				}
			case "vpc":
				vpcs = append(vpcs, id)
			case "flowlog":
				var fl ec2cp.FlowLog
				if json.Unmarshal([]byte(raw), &fl) == nil && fl.ResourceID != "" {
					hasFlowLog[fl.ResourceID] = true
				}
			case "vpce":
				var ep ec2cp.VpcEndpoint
				if json.Unmarshal([]byte(raw), &ep) == nil {
					if strings.HasSuffix(ep.ServiceName, ".s3") {
						hasS3VPCE[ep.VpcID] = true
					}
				}
			}
		}
		rows.Close()
		for _, vID := range vpcs {
			add(ctrlByID["EC2.6"], "AwsEc2Vpc", vID, !hasFlowLog[vID], fmt.Sprintf("VPC %s flow logs enabled=%t", vID, hasFlowLog[vID]))
			add(ctrlByID["EC2.10"], "AwsEc2Vpc", vID, !hasS3VPCE[vID], fmt.Sprintf("VPC %s S3 Gateway endpoint=%t", vID, hasS3VPCE[vID]))
		}
	}

	// IAM checks
	if iamStore != nil {
		if roles, err := iamStore.ListPrincipalsByAccount(ctx, sid, acct, "role"); err == nil {
			for _, role := range roles {
				if strings.EqualFold(role.Name, "ArenaAdmin") || strings.EqualFold(role.Name, "OrganizationAccountAccessRole") {
					continue
				}
				anonTrust := false
				if role.TrustPolicy != nil {
					for _, st := range role.TrustPolicy.Statement {
						if !strings.EqualFold(st.Effect, "Allow") {
							continue
						}
						if s, ok := st.Principal.(string); ok && s == "*" {
							anonTrust = true
						} else if pm, ok := st.Principal.(map[string]any); ok {
							for _, v := range pm {
								if sv, ok := v.(string); ok && sv == "*" {
									anonTrust = true
								} else if lv, ok := v.([]any); ok {
									for _, elem := range lv {
										if es, ok := elem.(string); ok && es == "*" {
											anonTrust = true
										}
									}
								}
							}
						}
					}
				}
				add(ctrlByID["IAM.4"], "AwsIamRole", role.ARN, anonTrust, fmt.Sprintf("Role %s trust policy anonymous principal check", role.Name))

				hasAdmin := false
				for _, ap := range role.AttachedPolicies {
					if strings.HasSuffix(ap, "/AdministratorAccess") {
						hasAdmin = true
					}
				}
				if !hasAdmin {
					for _, doc := range role.InlinePolicies {
						for _, st := range doc.Statement {
							if !strings.EqualFold(st.Effect, "Allow") {
								continue
							}
							wildAct := false
							for _, a := range st.Action {
								if a == "*" {
									wildAct = true
								}
							}
							wildRes := false
							for _, r := range st.Resource {
								if r == "*" {
									wildRes = true
								}
							}
							if wildAct && wildRes {
								hasAdmin = true
							}
						}
					}
				}
				if hasAdmin && role.PermissionsBoundary == "" {
					add(ctrlByID["IAM.1"], "AwsIamRole", role.ARN, true, fmt.Sprintf("Role %s has full admin privileges without permissions boundary", role.Name))
					add(ctrlByID["CIS.1.16"], "AwsIamRole", role.ARN, true, fmt.Sprintf("Role %s grants full admin privileges", role.Name))
				}
			}
		}
	}

	// EKS public endpoint check (camelCase per eks.Cluster)
	if rows, err := d.ReadDB().QueryContext(ctx,
		`SELECT id, data_json FROM eks_resources WHERE session_id=? AND account_id=? AND region=? AND kind='cluster'`,
		sid, acct, reg); err == nil {
		for rows.Next() {
			var id, raw string
			if rows.Scan(&id, &raw) != nil {
				continue
			}
			var m struct {
				ResourcesVpcConfig struct {
					EndpointPublicAccess  bool `json:"endpointPublicAccess"`
					EndpointPrivateAccess bool `json:"endpointPrivateAccess"`
				} `json:"resourcesVpcConfig"`
			}
			if json.Unmarshal([]byte(raw), &m) == nil {
				pubOnly := m.ResourcesVpcConfig.EndpointPublicAccess && !m.ResourcesVpcConfig.EndpointPrivateAccess
				add(ctrlByID["EKS.1"], "AwsEksCluster", id, pubOnly, fmt.Sprintf("EKS cluster %s endpoint public-only=%t", id, pubOnly))
			}
		}
		rows.Close()
	}

	// ECR scan on push & immutable tags (camelCase per ecr.Repository)
	if rows, err := d.ReadDB().QueryContext(ctx,
		`SELECT name, data_json FROM ecr_repositories WHERE session_id=? AND account_id=? AND region=?`,
		sid, acct, reg); err == nil {
		for rows.Next() {
			var name, raw string
			if rows.Scan(&name, &raw) != nil {
				continue
			}
			var m struct {
				ImageTagMutability         string `json:"imageTagMutability"`
				ImageScanningConfiguration struct {
					ScanOnPush bool `json:"scanOnPush"`
				} `json:"imageScanningConfiguration"`
			}
			if json.Unmarshal([]byte(raw), &m) == nil {
				add(ctrlByID["ECR.1"], "AwsEcrRepository", name, !m.ImageScanningConfiguration.ScanOnPush, fmt.Sprintf("ECR repo %s scanOnPush=%t", name, m.ImageScanningConfiguration.ScanOnPush))
				add(ctrlByID["ECR.2"], "AwsEcrRepository", name, !strings.EqualFold(m.ImageTagMutability, "IMMUTABLE"), fmt.Sprintf("ECR repo %s imageTagMutability=%s", name, m.ImageTagMutability))
			}
		}
		rows.Close()
	}

	// ELBv2 HTTP-only internet-facing ALB (snake_case per elbv2.LoadBalancer & elbv2.Listener)
	if rows, err := d.ReadDB().QueryContext(ctx,
		`SELECT kind, id, data_json FROM elbv2_resources WHERE session_id=? AND account_id=? AND region=? AND kind IN ('lb','listener')`,
		sid, acct, reg); err == nil {
		type lbEntry struct {
			id     string
			arn    string
			scheme string
		}
		lbs := []lbEntry{}
		hasTLS := map[string]bool{}
		for rows.Next() {
			var kind, id, raw string
			if rows.Scan(&kind, &id, &raw) != nil {
				continue
			}
			if kind == "lb" {
				var lb struct {
					ARN    string `json:"arn"`
					Scheme string `json:"scheme"`
				}
				if json.Unmarshal([]byte(raw), &lb) == nil {
					lbs = append(lbs, lbEntry{id: id, arn: lb.ARN, scheme: lb.Scheme})
				}
			} else if kind == "listener" {
				var lis struct {
					LoadBalancerARN string `json:"load_balancer_arn"`
					Protocol        string `json:"protocol"`
				}
				if json.Unmarshal([]byte(raw), &lis) == nil {
					if strings.EqualFold(lis.Protocol, "HTTPS") || strings.EqualFold(lis.Protocol, "TLS") {
						hasTLS[lis.LoadBalancerARN] = true
					}
				}
			}
		}
		rows.Close()
		for _, lb := range lbs {
			if strings.EqualFold(lb.scheme, "internet-facing") {
				add(ctrlByID["ELB.2"], "AwsElbv2LoadBalancer", lb.id, !hasTLS[lb.arn], fmt.Sprintf("Internet-facing LB %s TLS listener=%t", lb.id, hasTLS[lb.arn]))
			}
		}
	}

	// RDS live security controls (RDS.2, RDS.3, RDS.11)
	if rows, err := d.ReadDB().QueryContext(ctx,
		`SELECT id, data_json FROM rds_resources WHERE session_id=? AND account_id=? AND region=? AND kind='instance'`,
		sid, acct, reg); err == nil {
		for rows.Next() {
			var id, raw string
			if rows.Scan(&id, &raw) != nil {
				continue
			}
			var inst struct {
				PubliclyAccessible    bool `json:"publicly_accessible"`
				StorageEncrypted      bool `json:"storage_encrypted"`
				BackupRetentionPeriod int  `json:"backup_retention_period"`
			}
			if json.Unmarshal([]byte(raw), &inst) == nil {
				add(ctrlByID["RDS.2"], "AwsRdsDbInstance", id, inst.PubliclyAccessible, fmt.Sprintf("RDS %s publicly_accessible=%t", id, inst.PubliclyAccessible))
				add(ctrlByID["RDS.3"], "AwsRdsDbInstance", id, !inst.StorageEncrypted, fmt.Sprintf("RDS %s storage_encrypted=%t", id, inst.StorageEncrypted))
				add(ctrlByID["RDS.11"], "AwsRdsDbInstance", id, inst.BackupRetentionPeriod < 7, fmt.Sprintf("RDS %s backup_retention_period=%d", id, inst.BackupRetentionPeriod))
			}
		}
		rows.Close()
	}

	if extraCheck != nil {
		trailActive, extraFindings := extraCheck(ctx, sid, acct, reg)
		add(ctrlByID["CIS.3.1"], "AwsAccount", acct, !trailActive, fmt.Sprintf("Account %s CloudTrail active trail=%t", acct, trailActive))
		findings = append(findings, extraFindings...)
	}

	return findings
}
