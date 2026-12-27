package main

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/autoscaling"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/route53"
)

type gwCheckCaller func(ctx context.Context, sess *arena.Session, acctID, svc, method, path string, hdrs map[string]string, body []byte) (int, string, error)

func stripHostedZonePrefix(id string) string {
	id = strings.TrimSpace(id)
	id = strings.TrimPrefix(id, "/hostedzone/")
	return strings.Trim(id, "/")
}

func jsonCheckHeaders(target string, v10 bool) map[string]string {
	ct := "application/x-amz-json-1.1"
	if v10 {
		ct = "application/x-amz-json-1.0"
	}
	return map[string]string{
		"X-Amz-Target": target,
		"Content-Type": ct,
	}
}

func boolParam(params map[string]any, key string, def bool) bool {
	v, ok := params[key]
	if !ok || v == nil {
		return def
	}
	if b, ok := v.(bool); ok {
		return b
	}
	s := strings.ToLower(strings.TrimSpace(fmt.Sprint(v)))
	if s == "true" || s == "1" {
		return true
	}
	if s == "false" || s == "0" {
		return false
	}
	return def
}

func xmlEscapeStr(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// buildM15ActionRequest builds HTTP requests for M15 services executed by the Arena setup/solution runner.
// Returns (req, body, signService, signRegion, handled, err).
func buildM15ActionRequest(ctx context.Context, step arena.ActionStep, defaultReg string) (*http.Request, []byte, string, string, bool, error) {
	signSvc := step.Service
	signReg := defaultReg

	switch step.Service {
	case "monitoring":
		b, err := json.Marshal(step.Params)
		if err != nil {
			return nil, nil, signSvc, signReg, true, err
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/", strings.NewReader(string(b)))
		req.Header.Set("X-Amz-Target", "GraniteServiceVersion20100801."+step.Action)
		req.Header.Set("Content-Type", "application/x-amz-json-1.0")
		req.Header.Set("X-Amzn-Query-Mode", "true")
		return req, b, signSvc, signReg, true, nil

	case "cloudtrail":
		b, _ := json.Marshal(step.Params)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/", strings.NewReader(string(b)))
		req.Header.Set("X-Amz-Target", "CloudTrail_20131101."+step.Action)
		req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		return req, b, signSvc, signReg, true, nil

	case "config":
		b, _ := json.Marshal(step.Params)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/", strings.NewReader(string(b)))
		req.Header.Set("X-Amz-Target", "StarlingDoveService."+step.Action)
		req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		return req, b, signSvc, signReg, true, nil

	case "acm":
		b, _ := json.Marshal(step.Params)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/", strings.NewReader(string(b)))
		req.Header.Set("X-Amz-Target", "CertificateManager."+step.Action)
		req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		return req, b, signSvc, signReg, true, nil

	case "wafv2":
		b, _ := json.Marshal(step.Params)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/", strings.NewReader(string(b)))
		req.Header.Set("X-Amz-Target", "AWSWAF_20190729."+step.Action)
		req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		return req, b, signSvc, signReg, true, nil

	case "firehose":
		b, _ := json.Marshal(step.Params)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/", strings.NewReader(string(b)))
		req.Header.Set("X-Amz-Target", "Firehose_20150804."+step.Action)
		req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		return req, b, signSvc, signReg, true, nil

	case "glue":
		b, _ := json.Marshal(step.Params)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/", strings.NewReader(string(b)))
		req.Header.Set("X-Amz-Target", "AWSGlue."+step.Action)
		req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		return req, b, signSvc, signReg, true, nil

	case "athena":
		b, _ := json.Marshal(step.Params)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/", strings.NewReader(string(b)))
		req.Header.Set("X-Amz-Target", "AmazonAthena."+step.Action)
		req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		return req, b, signSvc, signReg, true, nil

	case "codecommit":
		b, _ := json.Marshal(step.Params)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/", strings.NewReader(string(b)))
		req.Header.Set("X-Amz-Target", "CodeCommit_20150413."+step.Action)
		req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		return req, b, signSvc, signReg, true, nil

	case "codebuild":
		b, _ := json.Marshal(step.Params)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/", strings.NewReader(string(b)))
		req.Header.Set("X-Amz-Target", "CodeBuild_20161006."+step.Action)
		req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		return req, b, signSvc, signReg, true, nil

	case "codepipeline":
		b, _ := json.Marshal(step.Params)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/", strings.NewReader(string(b)))
		req.Header.Set("X-Amz-Target", "CodePipeline_20150709."+step.Action)
		req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		return req, b, signSvc, signReg, true, nil

	case "guardduty":
		params := cloneParams(step.Params)
		path := "/detector"
		switch step.Action {
		case "CreateDetector":
			path = "/detector"
		case "UpdateDetector":
			id := paramStr(params, "DetectorId")
			if id == "" {
				return nil, nil, signSvc, signReg, true, fmt.Errorf("guardduty:UpdateDetector requires DetectorId")
			}
			delete(params, "DetectorId")
			path = "/detector/" + url.PathEscape(id)
		default:
			return nil, nil, signSvc, signReg, true, fmt.Errorf("unsupported guardduty action %q", step.Action)
		}
		b, _ := json.Marshal(params)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(string(b)))
		req.Header.Set("Content-Type", "application/json")
		return req, b, signSvc, signReg, true, nil

	case "xray":
		b, _ := json.Marshal(step.Params)
		path := "/" + step.Action
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(string(b)))
		req.Header.Set("Content-Type", "application/json")
		return req, b, signSvc, signReg, true, nil

	case "scheduler":
		params := cloneParams(step.Params)
		name := paramStr(params, "Name")
		delete(params, "Name")
		var path string
		switch step.Action {
		case "CreateSchedule":
			path = "/schedules/" + url.PathEscape(name)
		case "CreateScheduleGroup":
			path = "/schedule-groups/" + url.PathEscape(name)
		default:
			return nil, nil, signSvc, signReg, true, fmt.Errorf("unsupported scheduler action %q", step.Action)
		}
		b, _ := json.Marshal(params)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(string(b)))
		req.Header.Set("Content-Type", "application/json")
		return req, b, signSvc, signReg, true, nil

	case "es":
		params := cloneParams(step.Params)
		var path string
		switch step.Action {
		case "CreateDomain":
			path = "/2021-01-01/opensearch/domain"
		case "UpdateDomainConfig":
			dn := paramStr(params, "DomainName")
			delete(params, "DomainName")
			path = "/2021-01-01/opensearch/domain/" + url.PathEscape(dn) + "/config"
		default:
			return nil, nil, signSvc, signReg, true, fmt.Errorf("unsupported es action %q", step.Action)
		}
		b, _ := json.Marshal(params)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(string(b)))
		req.Header.Set("Content-Type", "application/json")
		return req, b, signSvc, signReg, true, nil

	case "backup":
		params := cloneParams(step.Params)
		method := http.MethodPut
		path := "/backup/plans/"
		switch step.Action {
		case "CreateBackupVault":
			vn := paramStr(params, "BackupVaultName")
			delete(params, "BackupVaultName")
			path = "/backup-vaults/" + url.PathEscape(vn)
		case "CreateBackupPlan":
			path = "/backup/plans/"
		case "CreateBackupSelection":
			pid := paramStr(params, "BackupPlanId")
			delete(params, "BackupPlanId")
			path = "/backup/plans/" + url.PathEscape(pid) + "/selections/"
		default:
			return nil, nil, signSvc, signReg, true, fmt.Errorf("unsupported backup action %q", step.Action)
		}
		b, _ := json.Marshal(params)
		req, _ := http.NewRequestWithContext(ctx, method, path, strings.NewReader(string(b)))
		req.Header.Set("Content-Type", "application/json")
		return req, b, signSvc, signReg, true, nil

	case "elasticfilesystem":
		params := cloneParams(step.Params)
		method := http.MethodPost
		path := "/2015-02-01/file-systems"
		switch step.Action {
		case "CreateFileSystem":
			path = "/2015-02-01/file-systems"
		case "CreateMountTarget":
			path = "/2015-02-01/mount-targets"
		case "ModifyMountTargetSecurityGroups":
			method = http.MethodPut
			mtID := paramStr(params, "MountTargetId")
			delete(params, "MountTargetId")
			path = "/2015-02-01/mount-targets/" + url.PathEscape(mtID) + "/security-groups"
		case "CreateAccessPoint":
			path = "/2015-02-01/access-points"
		default:
			return nil, nil, signSvc, signReg, true, fmt.Errorf("unsupported elasticfilesystem action %q", step.Action)
		}
		b, _ := json.Marshal(params)
		req, _ := http.NewRequestWithContext(ctx, method, path, strings.NewReader(string(b)))
		req.Header.Set("Content-Type", "application/json")
		return req, b, signSvc, signReg, true, nil

	case "route53":
		signReg = "us-east-1"
		var bodyStr string
		path := "/2013-04-01/hostedzone"
		switch step.Action {
		case "CreateHostedZone":
			name := paramStr(step.Params, "Name")
			callerRef := paramStr(step.Params, "CallerReference")
			if callerRef == "" {
				callerRef = "arena-" + name
			}
			priv := boolParam(step.Params, "PrivateZone", false)
			vpcID := paramStr(step.Params, "VPCId")
			vpcReg := paramStr(step.Params, "VPCRegion")
			if vpcReg == "" {
				vpcReg = defaultReg
			}
			var vpcXML string
			if vpcID != "" {
				vpcXML = fmt.Sprintf("<VPC><VPCRegion>%s</VPCRegion><VPCId>%s</VPCId></VPC>", xmlEscapeStr(vpcReg), xmlEscapeStr(vpcID))
			}
			bodyStr = fmt.Sprintf(`<CreateHostedZoneRequest xmlns="https://route53.amazonaws.com/doc/2013-04-01/"><Name>%s</Name><CallerReference>%s</CallerReference>%s<HostedZoneConfig><PrivateZone>%t</PrivateZone></HostedZoneConfig></CreateHostedZoneRequest>`,
				xmlEscapeStr(name), xmlEscapeStr(callerRef), vpcXML, priv)
		case "ChangeResourceRecordSets":
			zID := stripHostedZonePrefix(paramStr(step.Params, "HostedZoneId"))
			path = "/2013-04-01/hostedzone/" + url.PathEscape(zID) + "/rrset"
			rrAction := paramStr(step.Params, "ChangeAction")
			if rrAction == "" {
				rrAction = "UPSERT"
			}
			rrName := paramStr(step.Params, "Name")
			rrType := paramStr(step.Params, "Type")
			if rrType == "" {
				rrType = "A"
			}
			ttl := paramStr(step.Params, "TTL")
			if ttl == "" {
				ttl = "300"
			}
			val := paramStr(step.Params, "Value")
			bodyStr = fmt.Sprintf(`<ChangeResourceRecordSetsRequest xmlns="https://route53.amazonaws.com/doc/2013-04-01/"><ChangeBatch><Changes><Change><Action>%s</Action><ResourceRecordSet><Name>%s</Name><Type>%s</Type><TTL>%s</TTL><ResourceRecords><ResourceRecord><Value>%s</Value></ResourceRecord></ResourceRecords></ResourceRecordSet></Change></Changes></ChangeBatch></ChangeResourceRecordSetsRequest>`,
				xmlEscapeStr(rrAction), xmlEscapeStr(rrName), xmlEscapeStr(rrType), xmlEscapeStr(ttl), xmlEscapeStr(val))
		case "AssociateVPCWithHostedZone":
			zID := stripHostedZonePrefix(paramStr(step.Params, "HostedZoneId"))
			path = "/2013-04-01/hostedzone/" + url.PathEscape(zID) + "/associatevpc"
			vpcID := paramStr(step.Params, "VPCId")
			vpcReg := paramStr(step.Params, "VPCRegion")
			if vpcReg == "" {
				vpcReg = defaultReg
			}
			bodyStr = fmt.Sprintf(`<AssociateVPCWithHostedZoneRequest xmlns="https://route53.amazonaws.com/doc/2013-04-01/"><VPC><VPCRegion>%s</VPCRegion><VPCId>%s</VPCId></VPC></AssociateVPCWithHostedZoneRequest>`,
				xmlEscapeStr(vpcReg), xmlEscapeStr(vpcID))
		default:
			return nil, nil, signSvc, signReg, true, fmt.Errorf("unsupported route53 action %q", step.Action)
		}
		b := []byte(bodyStr)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(bodyStr))
		req.Header.Set("Content-Type", "application/xml")
		return req, b, signSvc, signReg, true, nil
	}

	return nil, nil, signSvc, signReg, false, nil
}

func cloneParams(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// evaluateM15ResourceAssert checks all M15 aws_resource_assert kinds.
// Returns (ok, evidence, handled).
func evaluateM15ResourceAssert(ctx context.Context, sess *arena.Session, acctID string, spec arena.CheckSpec, ec2Store *ec2cp.Store, route53Svc *route53.Service, doCall gwCheckCaller) (bool, string, bool) {
	kind := paramStr(spec.Params, "kind")
	name := paramStr(spec.Params, "name")

	switch kind {
	case "route53_record":
		zID := stripHostedZonePrefix(paramStr(spec.Params, "hosted_zone_id"))
		wantName := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
		wantType := strings.ToUpper(strings.TrimSpace(paramStr(spec.Params, "record_type")))
		wantVal := strings.TrimSpace(paramStr(spec.Params, "value"))
		wantValNorm := strings.TrimSuffix(strings.ToLower(wantVal), ".")
		code, body, err := doCall(ctx, sess, acctID, "route53", http.MethodGet, "/2013-04-01/hostedzone/"+url.PathEscape(zID)+"/rrset", nil, nil)
		if err != nil {
			return false, err.Error(), true
		}
		if code != 200 {
			return false, fmt.Sprintf("ListResourceRecordSets HTTP %d", code), true
		}
		var out struct {
			Records []struct {
				Name    string   `xml:"Name"`
				Type    string   `xml:"Type"`
				Records []string `xml:"ResourceRecords>ResourceRecord>Value"`
			} `xml:"ResourceRecordSets>ResourceRecordSet"`
		}
		if err := xml.Unmarshal([]byte(body), &out); err != nil {
			return false, "invalid route53 XML", true
		}
		for _, rr := range out.Records {
			rn := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(rr.Name)), ".")
			if rn != wantName {
				continue
			}
			if wantType != "" && !strings.EqualFold(rr.Type, wantType) {
				continue
			}
			if wantVal != "" {
				matched := false
				for _, rv := range rr.Records {
					if rv == wantVal || (strings.EqualFold(rr.Type, "CNAME") && strings.TrimSuffix(strings.ToLower(strings.TrimSpace(rv)), ".") == wantValNorm) {
						matched = true
						break
					}
				}
				if !matched {
					continue
				}
			}
			return true, fmt.Sprintf("Route 53 %s %s found in zone %s", rr.Type, rr.Name, zID), true
		}
		return false, fmt.Sprintf("Route 53 record %s (%s) not found in zone %s", name, wantType, zID), true

	case "route53_vpc_assoc":
		zID := stripHostedZonePrefix(paramStr(spec.Params, "hosted_zone_id"))
		wantVPC := paramStr(spec.Params, "vpc_id")
		zones, err := ec2cp.ListTypedByAccount[route53.HostedZone](ctx, ec2Store, sess.ID, acctID, "r53_zone")
		if err != nil {
			return false, err.Error(), true
		}
		for _, z := range zones {
			if z.ID == zID {
				for _, va := range z.VPCs {
					if va.VPCId == wantVPC {
						return true, fmt.Sprintf("VPC %s associated with zone %s", wantVPC, zID), true
					}
				}
			}
		}
		return false, fmt.Sprintf("VPC %s not associated with zone %s", wantVPC, zID), true

	case "tgw_route":
		rtbID := paramStr(spec.Params, "tgw_route_table_id")
		dst := paramStr(spec.Params, "destination_cidr")
		wantType := strings.ToLower(paramStr(spec.Params, "route_type")) // blackhole | active | static
		wantAttach := paramStr(spec.Params, "attachment_id")
		rtbs, err := ec2cp.ListTypedByAccount[ec2cp.TransitGatewayRouteTable](ctx, ec2Store, sess.ID, acctID, "tgw_rtb")
		if err != nil {
			return false, fmt.Sprintf("list TGW route tables failed: %v", err), true
		}
		for _, rt := range rtbs {
			if rtbID != "" && rt.ID != rtbID {
				continue
			}
			for _, sr := range rt.StaticRoutes {
				if dst != "" && sr.DestinationCidrBlock != dst {
					continue
				}
				if wantAttach != "" && (sr.AttachmentID != wantAttach || sr.State == "blackhole") {
					continue
				}
				switch wantType {
				case "blackhole":
					if sr.State != "blackhole" {
						continue
					}
				case "active":
					if sr.State != "active" {
						continue
					}
				case "static":
					if sr.Type != "static" {
						continue
					}
				case "":
				default:
					return false, fmt.Sprintf("unsupported tgw_route route_type %q", wantType), true
				}
				return true, fmt.Sprintf("TGW route %s state=%s type=%s on %s", sr.DestinationCidrBlock, sr.State, sr.Type, rt.ID), true
			}
		}
		return false, fmt.Sprintf("matching TGW route %s not found", dst), true

	case "acm_cert":
		certARN := paramStr(spec.Params, "certificate_arn")
		wantStatus := strings.ToUpper(paramStr(spec.Params, "status"))
		if wantStatus == "" {
			wantStatus = "ISSUED"
		}
		b, _ := json.Marshal(map[string]string{"CertificateArn": certARN})
		code, body, err := doCall(ctx, sess, acctID, "acm", http.MethodPost, "/", jsonCheckHeaders("CertificateManager.DescribeCertificate", false), b)
		if err != nil {
			return false, err.Error(), true
		}
		var out struct {
			Certificate struct {
				Status string `json:"Status"`
			} `json:"Certificate"`
		}
		if code == 200 && json.Unmarshal([]byte(body), &out) == nil && strings.EqualFold(out.Certificate.Status, wantStatus) {
			return true, fmt.Sprintf("ACM certificate status is %s", out.Certificate.Status), true
		}
		return false, fmt.Sprintf("ACM certificate not %s (HTTP %d, got %q)", wantStatus, code, out.Certificate.Status), true

	case "waf_association":
		resARN := paramStr(spec.Params, "resource_arn")
		wantACL := paramStr(spec.Params, "web_acl_arn")
		b, _ := json.Marshal(map[string]string{"ResourceArn": resARN})
		code, body, err := doCall(ctx, sess, acctID, "wafv2", http.MethodPost, "/", jsonCheckHeaders("AWSWAF_20190729.GetWebACLForResource", false), b)
		if err != nil {
			return false, err.Error(), true
		}
		var out struct {
			WebACL struct {
				ARN  string `json:"ARN"`
				Name string `json:"Name"`
			} `json:"WebACL"`
		}
		if code == 200 && json.Unmarshal([]byte(body), &out) == nil && out.WebACL.ARN != "" {
			if wantACL == "" || out.WebACL.ARN == wantACL {
				return true, fmt.Sprintf("WAFv2 WebACL %s associated with %s", out.WebACL.Name, resARN), true
			}
		}
		return false, fmt.Sprintf("no matching WAFv2 association for %s", resARN), true

	case "asg":
		minDesired := 0
		if raw := paramStr(spec.Params, "min_desired"); raw != "" {
			_, _ = fmt.Sscanf(raw, "%d", &minDesired)
		}
		wantTG := paramStr(spec.Params, "target_group_arn")
		groups, err := ec2cp.ListTypedByAccount[autoscaling.Group](ctx, ec2Store, sess.ID, acctID, "asg")
		if err != nil {
			return false, fmt.Sprintf("list ASGs failed: %v", err), true
		}
		for _, g := range groups {
			if g.Name != name {
				continue
			}
			if g.DesiredCapacity < minDesired {
				return false, fmt.Sprintf("ASG %s desired capacity %d < %d", g.Name, g.DesiredCapacity, minDesired), true
			}
			if wantTG != "" && !slices.Contains(g.TargetGroupARNs, wantTG) {
				return false, fmt.Sprintf("ASG %s missing target group %s", g.Name, wantTG), true
			}
			return true, fmt.Sprintf("ASG %s desired=%d tgs=%d", g.Name, g.DesiredCapacity, len(g.TargetGroupARNs)), true
		}
		return false, fmt.Sprintf("ASG %s not found", name), true

	case "launch_template":
		minVer := int64(1)
		if raw := paramStr(spec.Params, "min_version"); raw != "" {
			_, _ = fmt.Sscanf(raw, "%d", &minVer)
		}
		lts, err := ec2cp.ListTypedByAccount[ec2cp.LaunchTemplate](ctx, ec2Store, sess.ID, acctID, "launch_template")
		if err != nil {
			return false, fmt.Sprintf("list launch templates failed: %v", err), true
		}
		for _, lt := range lts {
			if lt.Name == name && lt.LatestVersionNumber >= minVer {
				return true, fmt.Sprintf("Launch template %s at version %d", lt.Name, lt.LatestVersionNumber), true
			}
		}
		return false, fmt.Sprintf("launch template %s not at version >= %d", name, minVer), true

	case "s3_versioning":
		code, body, err := doCall(ctx, sess, acctID, "s3", http.MethodGet, "/"+url.PathEscape(name)+"?versioning=", nil, nil)
		if err != nil {
			return false, err.Error(), true
		}
		if code == 200 && strings.Contains(body, "<Status>Enabled</Status>") {
			return true, "S3 versioning Enabled on " + name, true
		}
		return false, fmt.Sprintf("S3 versioning not Enabled on %s (HTTP %d)", name, code), true

	case "s3_public_access_block":
		code, body, err := doCall(ctx, sess, acctID, "s3", http.MethodGet, "/"+url.PathEscape(name)+"?publicAccessBlock=", nil, nil)
		if err != nil {
			return false, err.Error(), true
		}
		if code == 200 &&
			strings.Contains(body, "<BlockPublicAcls>true</BlockPublicAcls>") &&
			strings.Contains(body, "<IgnorePublicAcls>true</IgnorePublicAcls>") &&
			strings.Contains(body, "<BlockPublicPolicy>true</BlockPublicPolicy>") &&
			strings.Contains(body, "<RestrictPublicBuckets>true</RestrictPublicBuckets>") {
			return true, "S3 Block Public Access enabled on " + name, true
		}
		return false, fmt.Sprintf("S3 Block Public Access incomplete on %s (HTTP %d)", name, code), true

	case "efs_mount_target_sg":
		mtID := paramStr(spec.Params, "mount_target_id")
		wantSG := paramStr(spec.Params, "security_group_id")
		code, body, err := doCall(ctx, sess, acctID, "elasticfilesystem", http.MethodGet, "/2015-02-01/mount-targets/"+url.PathEscape(mtID)+"/security-groups", nil, nil)
		if err != nil {
			return false, err.Error(), true
		}
		var out struct {
			SecurityGroups []string `json:"SecurityGroups"`
		}
		if code == 200 && json.Unmarshal([]byte(body), &out) == nil && slices.Contains(out.SecurityGroups, wantSG) {
			return true, fmt.Sprintf("EFS mount target %s has SG %s", mtID, wantSG), true
		}
		return false, fmt.Sprintf("EFS mount target %s missing SG %s", mtID, wantSG), true

	case "efs_access_point":
		fsID := paramStr(spec.Params, "file_system_id")
		code, body, err := doCall(ctx, sess, acctID, "elasticfilesystem", http.MethodGet, "/2015-02-01/access-points?FileSystemId="+url.QueryEscape(fsID), nil, nil)
		if err != nil {
			return false, err.Error(), true
		}
		var out struct {
			AccessPoints []struct {
				AccessPointId string `json:"AccessPointId"`
			} `json:"AccessPoints"`
		}
		if code == 200 && json.Unmarshal([]byte(body), &out) == nil && len(out.AccessPoints) > 0 {
			return true, fmt.Sprintf("EFS %s has access point %s", fsID, out.AccessPoints[0].AccessPointId), true
		}
		return false, fmt.Sprintf("EFS %s has no access points", fsID), true

	case "backup_plan":
		code, body, err := doCall(ctx, sess, acctID, "backup", http.MethodGet, "/backup/plans/", nil, nil)
		if err != nil {
			return false, err.Error(), true
		}
		var out struct {
			BackupPlansList []struct {
				BackupPlanName string `json:"BackupPlanName"`
			} `json:"BackupPlansList"`
		}
		if code == 200 && json.Unmarshal([]byte(body), &out) == nil {
			for _, p := range out.BackupPlansList {
				if p.BackupPlanName == name {
					return true, "Backup plan exists: " + name, true
				}
			}
		}
		return false, "Backup plan not found: " + name, true

	case "backup_selection":
		planID := paramStr(spec.Params, "backup_plan_id")
		code, body, err := doCall(ctx, sess, acctID, "backup", http.MethodGet, "/backup/plans/"+url.PathEscape(planID)+"/selections/", nil, nil)
		if err != nil {
			return false, err.Error(), true
		}
		var out struct {
			BackupSelectionsList []struct {
				SelectionName string `json:"SelectionName"`
			} `json:"BackupSelectionsList"`
		}
		if code == 200 && json.Unmarshal([]byte(body), &out) == nil {
			for _, sel := range out.BackupSelectionsList {
				if name == "" || sel.SelectionName == name {
					return true, "Backup selection exists: " + sel.SelectionName, true
				}
			}
		}
		return false, "Backup selection not found for plan " + planID, true

	case "cfn_stack":
		wantStatus := paramStr(spec.Params, "status")
		if wantStatus == "" {
			wantStatus = "CREATE_COMPLETE"
		}
		form := url.Values{"Action": {"DescribeStacks"}, "StackName": {name}}.Encode()
		code, body, err := doCall(ctx, sess, acctID, "cloudformation", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(form))
		if err != nil {
			return false, err.Error(), true
		}
		var out struct {
			Stacks []struct {
				StackName   string `xml:"StackName"`
				StackStatus string `xml:"StackStatus"`
			} `xml:"DescribeStacksResult>Stacks>member"`
		}
		if code == 200 && xml.Unmarshal([]byte(body), &out) == nil {
			for _, st := range out.Stacks {
				okStatus := st.StackStatus == wantStatus || (wantStatus == "COMPLETE" && (st.StackStatus == "CREATE_COMPLETE" || st.StackStatus == "UPDATE_COMPLETE" || st.StackStatus == "IMPORT_COMPLETE"))
				if st.StackName == name && okStatus {
					return true, fmt.Sprintf("CloudFormation stack %s is %s", st.StackName, st.StackStatus), true
				}
			}
		}
		return false, fmt.Sprintf("CloudFormation stack %s not in status %s", name, wantStatus), true

	case "cw_alarm":
		wantMetric := paramStr(spec.Params, "metric_name")
		wantNS := paramStr(spec.Params, "namespace")
		wantComp := paramStr(spec.Params, "comparison_operator")
		wantThreshRaw, hasThresh := spec.Params["threshold"]
		var wantThresh float64
		if hasThresh {
			_, _ = fmt.Sscanf(fmt.Sprint(wantThreshRaw), "%f", &wantThresh)
		}
		b, _ := json.Marshal(map[string]any{"AlarmNames": []string{name}})
		hdrs := jsonCheckHeaders("GraniteServiceVersion20100801.DescribeAlarms", true)
		hdrs["X-Amzn-Query-Mode"] = "true"
		code, body, err := doCall(ctx, sess, acctID, "monitoring", http.MethodPost, "/", hdrs, b)
		if err != nil {
			return false, err.Error(), true
		}
		var out struct {
			MetricAlarms []struct {
				AlarmName          string  `json:"AlarmName"`
				MetricName         string  `json:"MetricName"`
				Namespace          string  `json:"Namespace"`
				Threshold          float64 `json:"Threshold"`
				ComparisonOperator string  `json:"ComparisonOperator"`
			} `json:"MetricAlarms"`
		}
		if code == 200 && json.Unmarshal([]byte(body), &out) == nil {
			for _, a := range out.MetricAlarms {
				if a.AlarmName != name {
					continue
				}
				if wantMetric != "" && a.MetricName != wantMetric {
					return false, fmt.Sprintf("alarm %s MetricName=%q want %q", name, a.MetricName, wantMetric), true
				}
				if wantNS != "" && a.Namespace != wantNS {
					return false, fmt.Sprintf("alarm %s Namespace=%q want %q", name, a.Namespace, wantNS), true
				}
				if wantComp != "" && a.ComparisonOperator != wantComp {
					return false, fmt.Sprintf("alarm %s ComparisonOperator=%q want %q", name, a.ComparisonOperator, wantComp), true
				}
				if hasThresh && a.Threshold != wantThresh {
					return false, fmt.Sprintf("alarm %s Threshold=%v want %v", name, a.Threshold, wantThresh), true
				}
				return true, fmt.Sprintf("CloudWatch alarm %s matches configuration", name), true
			}
		}
		return false, "CloudWatch alarm not found: " + name, true

	case "log_group_retention":
		minDays := 1
		if raw := paramStr(spec.Params, "retention_days"); raw != "" {
			_, _ = fmt.Sscanf(raw, "%d", &minDays)
		}
		b, _ := json.Marshal(map[string]string{"logGroupNamePrefix": name})
		code, body, err := doCall(ctx, sess, acctID, "logs", http.MethodPost, "/", jsonCheckHeaders("Logs_20140328.DescribeLogGroups", false), b)
		if err != nil {
			return false, err.Error(), true
		}
		var out struct {
			LogGroups []struct {
				LogGroupName    string `json:"logGroupName"`
				RetentionInDays int    `json:"retentionInDays"`
			} `json:"logGroups"`
		}
		if code == 200 && json.Unmarshal([]byte(body), &out) == nil {
			for _, g := range out.LogGroups {
				if g.LogGroupName == name && g.RetentionInDays >= minDays {
					return true, fmt.Sprintf("log group %s retention=%dd", g.LogGroupName, g.RetentionInDays), true
				}
			}
		}
		return false, fmt.Sprintf("log group %s does not have retention=%dd", name, minDays), true

	case "log_metric_filter":
		lg := paramStr(spec.Params, "log_group_name")
		b, _ := json.Marshal(map[string]string{"logGroupName": lg})
		code, body, err := doCall(ctx, sess, acctID, "logs", http.MethodPost, "/", jsonCheckHeaders("Logs_20140328.DescribeMetricFilters", false), b)
		if err != nil {
			return false, err.Error(), true
		}
		var out struct {
			MetricFilters []struct {
				FilterName string `json:"filterName"`
			} `json:"metricFilters"`
		}
		if code == 200 && json.Unmarshal([]byte(body), &out) == nil {
			for _, f := range out.MetricFilters {
				if name == "" || f.FilterName == name {
					return true, "metric filter exists: " + f.FilterName, true
				}
			}
		}
		return false, "metric filter not found on " + lg, true

	case "cloudtrail_logging":
		b, _ := json.Marshal(map[string]string{"Name": name})
		code, body, err := doCall(ctx, sess, acctID, "cloudtrail", http.MethodPost, "/", jsonCheckHeaders("CloudTrail_20131101.GetTrailStatus", false), b)
		if err != nil {
			return false, err.Error(), true
		}
		var out struct {
			IsLogging bool `json:"IsLogging"`
		}
		if code == 200 && json.Unmarshal([]byte(body), &out) == nil && out.IsLogging {
			return true, "CloudTrail trail logging active: " + name, true
		}
		return false, "CloudTrail trail not logging: " + name, true

	case "config_rule":
		b, _ := json.Marshal(map[string]any{"ConfigRuleNames": []string{name}})
		code, body, err := doCall(ctx, sess, acctID, "config", http.MethodPost, "/", jsonCheckHeaders("StarlingDoveService.DescribeConfigRules", false), b)
		if err != nil {
			return false, err.Error(), true
		}
		var out struct {
			ConfigRules []struct {
				ConfigRuleName string `json:"ConfigRuleName"`
			} `json:"ConfigRules"`
		}
		if code == 200 && json.Unmarshal([]byte(body), &out) == nil {
			for _, r := range out.ConfigRules {
				if r.ConfigRuleName == name {
					return true, "AWS Config rule exists: " + name, true
				}
			}
		}
		return false, "AWS Config rule not found: " + name, true

	case "guardduty_detector":
		detID := paramStr(spec.Params, "detector_id")
		code, body, err := doCall(ctx, sess, acctID, "guardduty", http.MethodGet, "/detector/"+url.PathEscape(detID), nil, nil)
		if err != nil {
			return false, err.Error(), true
		}
		var out struct {
			Status string `json:"status"`
		}
		if code == 200 && json.Unmarshal([]byte(body), &out) == nil && strings.EqualFold(out.Status, "ENABLED") {
			return true, "GuardDuty detector ENABLED: " + detID, true
		}
		return false, fmt.Sprintf("GuardDuty detector %s status=%q", detID, out.Status), true

	case "xray_group":
		code, body, err := doCall(ctx, sess, acctID, "xray", http.MethodPost, "/Groups", map[string]string{"Content-Type": "application/json"}, []byte("{}"))
		if err != nil {
			return false, err.Error(), true
		}
		var out struct {
			Groups []struct {
				GroupName string `json:"GroupName"`
			} `json:"Groups"`
		}
		if code == 200 && json.Unmarshal([]byte(body), &out) == nil {
			for _, g := range out.Groups {
				if g.GroupName == name {
					return true, "X-Ray group exists: " + name, true
				}
			}
		}
		return false, "X-Ray group not found: " + name, true

	case "kms_rotation":
		keyID := paramStr(spec.Params, "key_id")
		b, _ := json.Marshal(map[string]string{"KeyId": keyID})
		code, body, err := doCall(ctx, sess, acctID, "kms", http.MethodPost, "/", jsonCheckHeaders("TrentService.GetKeyRotationStatus", false), b)
		if err != nil {
			return false, err.Error(), true
		}
		var out struct {
			KeyRotationEnabled bool `json:"KeyRotationEnabled"`
		}
		if code == 200 && json.Unmarshal([]byte(body), &out) == nil && out.KeyRotationEnabled {
			return true, "KMS key rotation enabled for " + keyID, true
		}
		return false, "KMS key rotation disabled for " + keyID, true

	case "kms_alias":
		code, body, err := doCall(ctx, sess, acctID, "kms", http.MethodPost, "/", jsonCheckHeaders("TrentService.ListAliases", false), []byte("{}"))
		if err != nil {
			return false, err.Error(), true
		}
		var out struct {
			Aliases []struct {
				AliasName string `json:"AliasName"`
			} `json:"Aliases"`
		}
		if code == 200 && json.Unmarshal([]byte(body), &out) == nil {
			for _, a := range out.Aliases {
				if a.AliasName == name {
					return true, "KMS alias exists: " + name, true
				}
			}
		}
		return false, "KMS alias not found: " + name, true

	case "lambda_alias":
		fn := paramStr(spec.Params, "function_name")
		code, body, err := doCall(ctx, sess, acctID, "lambda", http.MethodGet, "/2015-03-31/functions/"+url.PathEscape(fn)+"/aliases/"+url.PathEscape(name), nil, nil)
		if err != nil {
			return false, err.Error(), true
		}
		var out struct {
			Name string `json:"Name"`
		}
		if code == 200 && json.Unmarshal([]byte(body), &out) == nil && out.Name == name {
			return true, fmt.Sprintf("Lambda alias %s exists on %s", name, fn), true
		}
		return false, fmt.Sprintf("Lambda alias %s not found on %s (HTTP %d)", name, fn, code), true

	case "lambda_concurrency":
		fn := paramStr(spec.Params, "function_name")
		code, body, err := doCall(ctx, sess, acctID, "lambda", http.MethodGet, "/2017-10-31/functions/"+url.PathEscape(fn)+"/concurrency", nil, nil)
		if err != nil {
			return false, err.Error(), true
		}
		var out struct {
			ReservedConcurrentExecutions *int `json:"ReservedConcurrentExecutions"`
		}
		if code == 200 && json.Unmarshal([]byte(body), &out) == nil && out.ReservedConcurrentExecutions != nil {
			return true, fmt.Sprintf("Lambda %s reserved concurrency=%d", fn, *out.ReservedConcurrentExecutions), true
		}
		return false, fmt.Sprintf("Lambda %s reserved concurrency not set", fn), true

	case "lambda_url":
		fn := paramStr(spec.Params, "function_name")
		wantAuth := paramStr(spec.Params, "auth_type")
		code, body, err := doCall(ctx, sess, acctID, "lambda", http.MethodGet, "/2021-10-31/functions/"+url.PathEscape(fn)+"/url", nil, nil)
		if err != nil {
			return false, err.Error(), true
		}
		var out struct {
			FunctionUrl string `json:"FunctionUrl"`
			AuthType    string `json:"AuthType"`
		}
		if code == 200 && json.Unmarshal([]byte(body), &out) == nil && out.FunctionUrl != "" {
			if wantAuth != "" && !strings.EqualFold(out.AuthType, wantAuth) {
				return false, fmt.Sprintf("Lambda Function URL AuthType=%q, want %q", out.AuthType, wantAuth), true
			}
			return true, fmt.Sprintf("Lambda Function URL active (%s): %s", out.AuthType, out.FunctionUrl), true
		}
		return false, "Lambda Function URL missing for " + fn, true

	case "schedule":
		code, body, err := doCall(ctx, sess, acctID, "scheduler", http.MethodGet, "/schedules/"+url.PathEscape(name), nil, nil)
		if err != nil {
			return false, err.Error(), true
		}
		var out struct {
			Name string `json:"Name"`
		}
		if code == 200 && json.Unmarshal([]byte(body), &out) == nil && out.Name == name {
			return true, "EventBridge Schedule exists: " + name, true
		}
		return false, "EventBridge Schedule not found: " + name, true

	case "firehose_stream":
		b, _ := json.Marshal(map[string]string{"DeliveryStreamName": name})
		code, _, err := doCall(ctx, sess, acctID, "firehose", http.MethodPost, "/", jsonCheckHeaders("Firehose_20150804.DescribeDeliveryStream", false), b)
		if err != nil {
			return false, err.Error(), true
		}
		if code == 200 {
			return true, "Firehose delivery stream exists: " + name, true
		}
		return false, "Firehose delivery stream not found: " + name, true

	case "state_machine":
		code, body, err := doCall(ctx, sess, acctID, "states", http.MethodPost, "/", jsonCheckHeaders("AWSStepFunctions.ListStateMachines", true), []byte("{}"))
		if err != nil {
			return false, err.Error(), true
		}
		var out struct {
			StateMachines []struct {
				Name string `json:"name"`
			} `json:"stateMachines"`
		}
		if code == 200 && json.Unmarshal([]byte(body), &out) == nil {
			for _, sm := range out.StateMachines {
				if sm.Name == name {
					return true, "Step Functions state machine exists: " + name, true
				}
			}
		}
		return false, "Step Functions state machine not found: " + name, true

	case "glue_table":
		dbName := paramStr(spec.Params, "database_name")
		b, _ := json.Marshal(map[string]string{"DatabaseName": dbName})
		code, body, err := doCall(ctx, sess, acctID, "glue", http.MethodPost, "/", jsonCheckHeaders("AWSGlue.GetTables", false), b)
		if err != nil {
			return false, err.Error(), true
		}
		var out struct {
			TableList []struct {
				Name string `json:"Name"`
			} `json:"TableList"`
		}
		if code == 200 && json.Unmarshal([]byte(body), &out) == nil {
			for _, tb := range out.TableList {
				if tb.Name == name {
					return true, fmt.Sprintf("Glue table %s.%s exists", dbName, name), true
				}
			}
		}
		return false, fmt.Sprintf("Glue table %s.%s not found", dbName, name), true

	case "athena_workgroup":
		code, body, err := doCall(ctx, sess, acctID, "athena", http.MethodPost, "/", jsonCheckHeaders("AmazonAthena.ListWorkGroups", false), []byte("{}"))
		if err != nil {
			return false, err.Error(), true
		}
		var out struct {
			WorkGroups []struct {
				Name string `json:"Name"`
			} `json:"WorkGroups"`
		}
		if code == 200 && json.Unmarshal([]byte(body), &out) == nil {
			for _, wg := range out.WorkGroups {
				if wg.Name == name {
					return true, "Athena workgroup exists: " + name, true
				}
			}
		}
		return false, "Athena workgroup not found: " + name, true

	case "opensearch_domain":
		code, body, err := doCall(ctx, sess, acctID, "es", http.MethodGet, "/2021-01-01/opensearch/domain/"+url.PathEscape(name), nil, nil)
		if err != nil {
			return false, err.Error(), true
		}
		var out struct {
			DomainStatus struct {
				DomainName string `json:"DomainName"`
			} `json:"DomainStatus"`
		}
		if code == 200 && json.Unmarshal([]byte(body), &out) == nil && out.DomainStatus.DomainName == name {
			return true, "OpenSearch domain exists: " + name, true
		}
		return false, "OpenSearch domain not found: " + name, true

	case "codecommit_branch":
		repo := paramStr(spec.Params, "repository_name")
		b, _ := json.Marshal(map[string]string{"repositoryName": repo})
		code, body, err := doCall(ctx, sess, acctID, "codecommit", http.MethodPost, "/", jsonCheckHeaders("CodeCommit_20150413.ListBranches", false), b)
		if err != nil {
			return false, err.Error(), true
		}
		var out struct {
			Branches []string `json:"branches"`
		}
		if code == 200 && json.Unmarshal([]byte(body), &out) == nil && slices.Contains(out.Branches, name) {
			return true, fmt.Sprintf("CodeCommit branch %s exists in %s", name, repo), true
		}
		return false, fmt.Sprintf("CodeCommit branch %s not found in %s", name, repo), true

	case "codebuild_project":
		code, body, err := doCall(ctx, sess, acctID, "codebuild", http.MethodPost, "/", jsonCheckHeaders("CodeBuild_20161006.ListProjects", false), []byte("{}"))
		if err != nil {
			return false, err.Error(), true
		}
		var out struct {
			Projects []string `json:"projects"`
		}
		if code == 200 && json.Unmarshal([]byte(body), &out) == nil && slices.Contains(out.Projects, name) {
			return true, "CodeBuild project exists: " + name, true
		}
		return false, "CodeBuild project not found: " + name, true

	case "codepipeline":
		code, body, err := doCall(ctx, sess, acctID, "codepipeline", http.MethodPost, "/", jsonCheckHeaders("CodePipeline_20150709.ListPipelines", false), []byte("{}"))
		if err != nil {
			return false, err.Error(), true
		}
		var out struct {
			Pipelines []struct {
				Name string `json:"name"`
			} `json:"pipelines"`
		}
		if code == 200 && json.Unmarshal([]byte(body), &out) == nil {
			for _, pl := range out.Pipelines {
				if pl.Name == name {
					return true, "CodePipeline exists: " + name, true
				}
			}
		}
		return false, "CodePipeline not found: " + name, true
	}

	return false, "", false
}
