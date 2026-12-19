package controltower

import (
	"context"
	"fmt"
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
				findings = append(findings, s.checkPublicSSH(ctx, sessionID, a.ID, ec.TargetOUID, def)...)
			case ControlDetectUnencryptEBS:
				findings = append(findings, s.checkUnencryptedEBS(ctx, sessionID, a.ID, ec.TargetOUID, def)...)
			case ControlDetectMissingS3VPCE:
				findings = append(findings, s.checkMissingS3VPCE(ctx, sessionID, a.ID, ec.TargetOUID, def)...)
			}
		}
	}
	return findings, nil
}

func (s *Service) checkPublicSSH(ctx context.Context, sid, accountID, ouID string, def ControlDefinition) []ComplianceFinding {
	if s.ec2Store == nil {
		return nil
	}
	sgs, _ := ec2cp.ListTypedByAccount[ec2cp.SecurityGroup](ctx, s.ec2Store, sid, accountID, "sg")
	var out []ComplianceFinding
	for _, g := range sgs {
		bad := false
		for _, r := range g.Ingress {
			proto := strings.ToLower(r.Protocol)
			openSSH := (proto == "tcp" || proto == "6" || proto == "-1") &&
				((r.FromPort == 0 && r.ToPort == 0) || (r.FromPort <= 22 && r.ToPort >= 22)) &&
				r.CidrIP == "0.0.0.0/0"
			if openSSH {
				bad = true
				break
			}
		}
		status := "COMPLIANT"
		msg := "no unrestricted SSH ingress"
		if bad {
			status = "NON_COMPLIANT"
			msg = "Security Group allows inbound TCP/22 from 0.0.0.0/0"
		}
		out = append(out, ComplianceFinding{
			ControlIdentifier: def.Identifier, ControlName: def.Name, TargetOUID: ouID,
			AccountID: accountID, ResourceID: g.ID, Status: status, Message: msg,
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
