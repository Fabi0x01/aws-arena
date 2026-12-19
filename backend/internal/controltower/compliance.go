package controltower

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

func (s *Service) EvaluateCompliance(ctx context.Context, sessionID string) ([]ComplianceFinding, error) {
	enabled, err := s.ListEnabledControls(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	var findings []ComplianceFinding
	for _, ec := range enabled {
		if ec.Behavior != "DETECTIVE" {
			continue
		}
		def, ok := FindControl(ec.ControlIdentifier)
		if !ok {
			continue
		}
		accts, err := s.orgs.Store().ListAccountsUnderTarget(ctx, sessionID, ec.TargetOUID)
		if err != nil {
			continue
		}
		for _, a := range accts {
			switch ec.ControlIdentifier {
			case ControlDetectPublicSGSSH:
				findings = append(findings, s.checkPublicPort(ctx, sessionID, a.ID, ec.TargetOUID, def, 22, "SSH")...)
			case ControlDetectPublicSGRDP:
				findings = append(findings, s.checkPublicPort(ctx, sessionID, a.ID, ec.TargetOUID, def, 3389, "RDP")...)
			case ControlDetectUnencryptEBS:
				findings = append(findings, s.checkUnencryptedEBS(ctx, sessionID, a.ID, ec.TargetOUID, def)...)
			case ControlDetectMissingS3VPCE:
				findings = append(findings, s.checkMissingS3VPCE(ctx, sessionID, a.ID, ec.TargetOUID, def)...)
			case ControlDetectIMDSv1:
				findings = append(findings, s.checkIMDSv1(ctx, sessionID, a.ID, ec.TargetOUID, def)...)
			case ControlDetectVPCNoFlowLogs:
				findings = append(findings, s.checkVPCNoFlowLogs(ctx, sessionID, a.ID, ec.TargetOUID, def)...)
			case ControlDetectIAMAdminNoBound:
				findings = append(findings, s.checkIAMAdminNoBoundary(ctx, sessionID, a.ID, ec.TargetOUID, def)...)
			}
		}
	}
	return findings, nil
}

func (s *Service) checkPublicPort(ctx context.Context, sid, accountID, ouID string, def ControlDefinition, port int, label string) []ComplianceFinding {
	if s.ec2Store == nil {
		return nil
	}
	sgs, _ := ec2cp.ListTypedByAccount[ec2cp.SecurityGroup](ctx, s.ec2Store, sid, accountID, "sg")
	var out []ComplianceFinding
	for _, g := range sgs {
		bad := false
		for _, r := range g.Ingress {
			proto := strings.ToLower(r.Protocol)
			openPort := (proto == "tcp" || proto == "6" || proto == "-1") &&
				((r.FromPort == 0 && r.ToPort == 0) || (r.FromPort <= port && r.ToPort >= port)) &&
				r.CidrIP == "0.0.0.0/0"
			if openPort {
				bad = true
				break
			}
		}
		status := "COMPLIANT"
		msg := fmt.Sprintf("no unrestricted %s ingress", label)
		if bad {
			status = "NON_COMPLIANT"
			msg = fmt.Sprintf("Security Group allows inbound TCP/%d from 0.0.0.0/0", port)
		}
		out = append(out, ComplianceFinding{
			ControlIdentifier: def.Identifier, ControlName: def.Name, TargetOUID: ouID,
			AccountID: accountID, ResourceID: g.ID, Status: status, Message: msg,
		})
	}
	return out
}

func (s *Service) checkIMDSv1(ctx context.Context, sid, accountID, ouID string, def ControlDefinition) []ComplianceFinding {
	if s.ec2Store == nil {
		return nil
	}
	insts, _ := ec2cp.ListTypedByAccount[ec2cp.Instance](ctx, s.ec2Store, sid, accountID, "instance")
	var out []ComplianceFinding
	for _, inst := range insts {
		if inst.State == "terminated" {
			continue
		}
		status := "COMPLIANT"
		msg := "IMDSv2 required"
		if inst.HttpTokens != "required" {
			status = "NON_COMPLIANT"
			msg = fmt.Sprintf("EC2 instance allows IMDSv1 (HttpTokens=%q)", inst.HttpTokens)
		}
		out = append(out, ComplianceFinding{
			ControlIdentifier: def.Identifier, ControlName: def.Name, TargetOUID: ouID,
			AccountID: accountID, ResourceID: inst.ID, Status: status, Message: msg,
		})
	}
	return out
}

func (s *Service) checkVPCNoFlowLogs(ctx context.Context, sid, accountID, ouID string, def ControlDefinition) []ComplianceFinding {
	if s.ec2Store == nil {
		return nil
	}
	vpcs, _ := ec2cp.ListTypedByAccount[ec2cp.VPC](ctx, s.ec2Store, sid, accountID, "vpc")
	fls, _ := ec2cp.ListTypedByAccount[ec2cp.FlowLog](ctx, s.ec2Store, sid, accountID, "flowlog")
	var out []ComplianceFinding
	for _, v := range vpcs {
		hasActive := false
		for _, fl := range fls {
			if fl.ResourceID == v.ID && fl.Status == "ACTIVE" {
				hasActive = true
				break
			}
		}
		status := "COMPLIANT"
		msg := "active VPC Flow Log attached"
		if !hasActive {
			status = "NON_COMPLIANT"
			msg = "VPC has no ACTIVE Flow Log"
		}
		out = append(out, ComplianceFinding{
			ControlIdentifier: def.Identifier, ControlName: def.Name, TargetOUID: ouID,
			AccountID: accountID, ResourceID: v.ID, Status: status, Message: msg,
		})
	}
	return out
}

func (s *Service) checkIAMAdminNoBoundary(ctx context.Context, sid, accountID, ouID string, def ControlDefinition) []ComplianceFinding {
	if s.iamStore == nil {
		return nil
	}
	princs, _ := s.iamStore.ListPrincipalsByAccount(ctx, sid, accountID, "")
	pols, _ := s.iamStore.ListPoliciesByAccount(ctx, sid, accountID)
	polMap := make(map[string]bool, len(pols))
	for _, pol := range pols {
		for _, st := range pol.Document.Statement {
			if strings.EqualFold(st.Effect, "Allow") && slices.Contains(st.Action, "*") && slices.Contains(st.Resource, "*") {
				polMap[pol.ARN] = true
				break
			}
		}
	}
	groupWild := map[string]bool{}
	for _, g := range princs {
		if g.Kind != "group" {
			continue
		}
		for _, doc := range g.InlinePolicies {
			for _, st := range doc.Statement {
				if strings.EqualFold(st.Effect, "Allow") && slices.Contains(st.Action, "*") && slices.Contains(st.Resource, "*") {
					groupWild[g.ARN] = true
				}
			}
		}
		for _, pa := range g.AttachedPolicies {
			if polMap[pa] {
				groupWild[g.ARN] = true
			}
		}
	}
	var out []ComplianceFinding
	for _, p := range princs {
		if p.Kind != "user" && p.Kind != "role" {
			continue
		}
		hasWildcard := false
		for _, doc := range p.InlinePolicies {
			for _, st := range doc.Statement {
				if strings.EqualFold(st.Effect, "Allow") && slices.Contains(st.Action, "*") && slices.Contains(st.Resource, "*") {
					hasWildcard = true
					break
				}
			}
		}
		if !hasWildcard {
			for _, pa := range p.AttachedPolicies {
				if polMap[pa] {
					hasWildcard = true
					break
				}
			}
		}
		if !hasWildcard {
			for _, ga := range p.Groups {
				if groupWild[ga] {
					hasWildcard = true
					break
				}
			}
		}
		if !hasWildcard {
			continue
		}
		status := "COMPLIANT"
		msg := "permissions boundary set"
		if p.PermissionsBoundary == "" {
			status = "NON_COMPLIANT"
			msg = fmt.Sprintf("IAM %s grants wildcard Allow without a Permissions Boundary", p.Kind)
		}
		out = append(out, ComplianceFinding{
			ControlIdentifier: def.Identifier, ControlName: def.Name, TargetOUID: ouID,
			AccountID: accountID, ResourceID: p.ARN, Status: status, Message: msg,
		})
	}
	return out
}

func (s *Service) checkUnencryptedEBS(ctx context.Context, sid, accountID, ouID string, def ControlDefinition) []ComplianceFinding {
	if s.ec2Store == nil {
		return nil
	}
	vols, _ := ec2cp.ListTypedByAccount[ec2cp.Volume](ctx, s.ec2Store, sid, accountID, "volume")
	var out []ComplianceFinding
	for _, v := range vols {
		status := "COMPLIANT"
		msg := "volume encrypted"
		if !v.Encrypted {
			status = "NON_COMPLIANT"
			msg = "EBS volume is not encrypted"
		}
		out = append(out, ComplianceFinding{
			ControlIdentifier: def.Identifier, ControlName: def.Name, TargetOUID: ouID,
			AccountID: accountID, ResourceID: v.ID, Status: status, Message: msg,
		})
	}
	return out
}

func (s *Service) checkMissingS3VPCE(ctx context.Context, sid, accountID, ouID string, def ControlDefinition) []ComplianceFinding {
	if s.ec2Store == nil {
		return nil
	}
	vpcs, _ := ec2cp.ListTypedByAccount[ec2cp.VPC](ctx, s.ec2Store, sid, accountID, "vpc")
	vpces, _ := ec2cp.ListTypedByAccount[ec2cp.VpcEndpoint](ctx, s.ec2Store, sid, accountID, "vpce")
	var out []ComplianceFinding
	for _, v := range vpcs {
		wantSvc := fmt.Sprintf("com.amazonaws.%s.s3", v.Region)
		found := false
		for _, ep := range vpces {
			if ep.VpcID == v.ID && ep.ServiceName == wantSvc && ep.State == "available" && ep.Type == "Gateway" {
				found = true
				break
			}
		}
		status := "COMPLIANT"
		msg := "S3 Gateway VPCE attached"
		if !found {
			status = "NON_COMPLIANT"
			msg = "VPC is missing an available S3 Gateway VPC Endpoint"
		}
		out = append(out, ComplianceFinding{
			ControlIdentifier: def.Identifier, ControlName: def.Name, TargetOUID: ouID,
			AccountID: accountID, ResourceID: v.ID, Status: status, Message: msg,
		})
	}
	return out
}
