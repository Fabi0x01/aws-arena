package config

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindRecorder        = "recorder"
	kindChannel         = "channel"
	kindRule            = "rule"
	kindEval            = "evaluation"
	kindRemediation     = "remediation"
	kindRemediationExec = "remediation_exec"
	kindHistory         = "history"
)

type Recorder struct {
	Name           string         `json:"name"`
	RoleARN        string         `json:"roleARN"`
	RecordingGroup map[string]any `json:"recordingGroup,omitempty"`
	Recording      bool           `json:"_recording"`
	LastStartTime  float64        `json:"_lastStartTime,omitempty"`
	LastStopTime   float64        `json:"_lastStopTime,omitempty"`
	LastStatus     string         `json:"_lastStatus,omitempty"`
}

type DeliveryChannel struct {
	Name         string `json:"name"`
	S3BucketName string `json:"s3BucketName"`
	S3KeyPrefix  string `json:"s3KeyPrefix,omitempty"`
	SnsTopicARN  string `json:"snsTopicARN,omitempty"`
}

type ConfigRule struct {
	ConfigRuleName  string         `json:"ConfigRuleName"`
	ConfigRuleArn   string         `json:"ConfigRuleArn"`
	ConfigRuleId    string         `json:"ConfigRuleId"`
	ConfigRuleState string         `json:"ConfigRuleState"`
	Description     string         `json:"Description,omitempty"`
	Source          map[string]any `json:"Source"`
}

type EvaluationResult struct {
	ResourceType          string  `json:"ResourceType"`
	ResourceId            string  `json:"ResourceId"`
	ComplianceType        string  `json:"ComplianceType"`
	Annotation            string  `json:"Annotation,omitempty"`
	ResultRecordedTime    float64 `json:"ResultRecordedTime"`
	ConfigRuleInvokedTime float64 `json:"ConfigRuleInvokedTime"`
}

type RuleEvaluation struct {
	ConfigRuleName string             `json:"ConfigRuleName"`
	ComplianceType string             `json:"ComplianceType"`
	Results        []EvaluationResult `json:"Results"`
	EvaluatedAt    float64            `json:"EvaluatedAt"`
}

type CallerFunc func(sid string) *sts.CallerIdentity

type AccountAssumerFunc func(ctx context.Context, sid, acct string) (*sts.CallerIdentity, error)

type Service struct {
	db            *db.Store
	ec2Store      *ec2cp.Store
	iamStore      *iam.Store
	mu            sync.RWMutex
	gw            http.Handler
	seedCaller    CallerFunc
	accountAssume AccountAssumerFunc
}

func NewService(d *db.Store, ec2Store *ec2cp.Store, iamStore *iam.Store) *Service {
	return &Service{db: d, ec2Store: ec2Store, iamStore: iamStore}
}

func (s *Service) SetGateway(gw http.Handler, seedCaller CallerFunc) {
	s.mu.Lock()
	s.gw = gw
	s.seedCaller = seedCaller
	s.mu.Unlock()
}

func (s *Service) SetAccountAssumer(fn AccountAssumerFunc) {
	s.mu.Lock()
	s.accountAssume = fn
	s.mu.Unlock()
}

func (s *Service) callGW(ctx context.Context, sid, acct, reg, svc, method, path string, body []byte) (int, []byte, error) {
	s.mu.RLock()
	gw := s.gw
	sc := s.seedCaller
	assumeFn := s.accountAssume
	s.mu.RUnlock()
	if gw == nil || sc == nil {
		return 0, nil, errors.New("gateway not configured")
	}
	caller := sc(sid)
	if caller == nil {
		return 0, nil, errors.New("caller not found")
	}
	if acct != "" && acct != caller.AccountID && assumeFn != nil {
		if assumed, err := assumeFn(ctx, sid, acct); err == nil && assumed != nil {
			caller = assumed
		}
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req = req.WithContext(ctx)
	if method == http.MethodPost && svc == "rds" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if strings.HasPrefix(caller.AccessKeyID, "ASIA") && caller.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", caller.SessionToken)
	}
	gateway.SignRequestV4(req, body, caller.AccessKeyID, caller.SecretAccessKey, reg, svc, time.Now().UTC())
	rr := httptest.NewRecorder()
	gw.ServeHTTP(rr, req)
	return rr.Code, rr.Body.Bytes(), nil
}

func (s *Service) put(ctx context.Context, sid, acct, reg, kind, id string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	_, err = s.db.DB().ExecContext(ctx, `
		INSERT INTO config_resources (session_id, account_id, region, kind, id, data_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, account_id, region, kind, id) DO UPDATE SET data_json=excluded.data_json, updated_at=excluded.updated_at`,
		sid, acct, reg, kind, id, string(raw), time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

func (s *Service) get(ctx context.Context, sid, acct, reg, kind, id string, out any) bool {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx, `
		SELECT data_json FROM config_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id).Scan(&raw)
	if err != nil || errors.Is(err, sql.ErrNoRows) {
		return false
	}
	return json.Unmarshal([]byte(raw), out) == nil
}

func (s *Service) del(ctx context.Context, sid, acct, reg, kind, id string) {
	_, _ = s.db.DB().ExecContext(ctx, `
		DELETE FROM config_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id)
}

func listTyped[T any](ctx context.Context, s *Service, sid, acct, reg, kind string) []T {
	rows, err := s.db.ReadDB().QueryContext(ctx, `
		SELECT data_json FROM config_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? ORDER BY id`,
		sid, acct, reg, kind)
	if err != nil {
		return []T{}
	}
	defer rows.Close()
	out := make([]T, 0)
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) == nil {
			var v T
			if json.Unmarshal([]byte(raw), &v) == nil {
				out = append(out, v)
			}
		}
	}
	return out
}

func (s *Service) deliverSnapshot(ctx context.Context, sid, acct, reg string) (string, error) {
	channels := listTyped[DeliveryChannel](ctx, s, sid, acct, reg, kindChannel)
	if len(channels) == 0 || channels[0].S3BucketName == "" {
		return "", errors.New("no delivery channel configured")
	}
	ch := channels[0]
	items := s.discoverResources(ctx, sid, acct, reg, "")
	payload, _ := json.MarshalIndent(map[string]any{
		"accountId":          acct,
		"region":             reg,
		"snapshotTime":       time.Now().UTC().Format(time.RFC3339),
		"configurationItems": items,
	}, "", "  ")
	prefix := strings.Trim(ch.S3KeyPrefix, "/")
	if prefix != "" {
		prefix += "/"
	}
	key := fmt.Sprintf("%sAWSLogs/%s/Config/%s/ConfigSnapshot/%s.json",
		prefix, acct, reg, time.Now().UTC().Format("20060102T150405Z"))
	code, body, err := s.callGW(ctx, sid, acct, reg, "s3", http.MethodPut, "/"+url.PathEscape(ch.S3BucketName)+"/"+escapeKey(key), payload)
	if err != nil {
		return "", err
	}
	if code >= 400 {
		return "", fmt.Errorf("S3 PutObject snapshot failed (%d): %s", code, string(body))
	}
	return key, nil
}

func (s *Service) listS3Buckets(ctx context.Context, sid, acct, reg string) []string {
	code, body, err := s.callGW(ctx, sid, acct, reg, "s3", http.MethodGet, "/", nil)
	if err != nil || code >= 400 {
		return nil
	}
	var resp struct {
		Buckets []struct {
			Name string `xml:"Name"`
		} `xml:"Buckets>Bucket"`
	}
	_ = xml.Unmarshal(body, &resp)
	out := make([]string, 0, len(resp.Buckets))
	for _, b := range resp.Buckets {
		if b.Name != "" {
			out = append(out, b.Name)
		}
	}
	return out
}

func (s *Service) discoverResources(ctx context.Context, sid, acct, reg, filterType string) []map[string]string {
	out := make([]map[string]string, 0)
	want := func(t string) bool { return filterType == "" || filterType == t }

	if s.ec2Store != nil {
		if want("AWS::EC2::Volume") {
			if vols, err := ec2cp.ListTypedByAccount[ec2cp.Volume](ctx, s.ec2Store, sid, acct, "volume"); err == nil {
				for _, v := range vols {
					if v.Region == "" || v.Region == reg {
						out = append(out, map[string]string{"resourceType": "AWS::EC2::Volume", "resourceId": v.ID})
					}
				}
			}
		}
		if want("AWS::EC2::SecurityGroup") {
			if sgs, err := ec2cp.ListTypedByAccount[ec2cp.SecurityGroup](ctx, s.ec2Store, sid, acct, "sg"); err == nil {
				for _, sg := range sgs {
					if sg.Region == "" || sg.Region == reg {
						out = append(out, map[string]string{"resourceType": "AWS::EC2::SecurityGroup", "resourceId": sg.ID, "resourceName": sg.Name})
					}
				}
			}
		}
		if want("AWS::EC2::Instance") {
			if insts, err := ec2cp.ListTypedByAccount[ec2cp.Instance](ctx, s.ec2Store, sid, acct, "instance"); err == nil {
				for _, in := range insts {
					if in.Region == "" || in.Region == reg {
						out = append(out, map[string]string{"resourceType": "AWS::EC2::Instance", "resourceId": in.ID})
					}
				}
			}
		}
	}
	if s.iamStore != nil && want("AWS::IAM::User") {
		if users, err := s.iamStore.ListPrincipalsByAccount(ctx, sid, acct, "user"); err == nil {
			for _, u := range users {
				out = append(out, map[string]string{"resourceType": "AWS::IAM::User", "resourceId": u.Name, "resourceName": u.Name})
			}
		}
	}
	if want("AWS::S3::Bucket") {
		for _, b := range s.listS3Buckets(ctx, sid, acct, reg) {
			out = append(out, map[string]string{"resourceType": "AWS::S3::Bucket", "resourceId": b, "resourceName": b})
		}
	}
	return out
}

func (s *Service) evaluateRule(ctx context.Context, sid, acct, reg string, rule ConfigRule) RuleEvaluation {
	ident, _ := rule.Source["SourceIdentifier"].(string)
	now := float64(time.Now().UTC().Unix())
	var results []EvaluationResult

	add := func(rType, rID, comp, note string) {
		results = append(results, EvaluationResult{
			ResourceType:          rType,
			ResourceId:            rID,
			ComplianceType:        comp,
			Annotation:            note,
			ResultRecordedTime:    now,
			ConfigRuleInvokedTime: now,
		})
	}

	switch ident {
	case "ENCRYPTED_VOLUMES":
		if s.ec2Store != nil {
			if vols, err := ec2cp.ListTypedByAccount[ec2cp.Volume](ctx, s.ec2Store, sid, acct, "volume"); err == nil {
				for _, v := range vols {
					if v.Region != "" && v.Region != reg {
						continue
					}
					if v.Encrypted {
						add("AWS::EC2::Volume", v.ID, "COMPLIANT", "Volume is encrypted")
					} else {
						add("AWS::EC2::Volume", v.ID, "NON_COMPLIANT", "EBS volume is not encrypted at rest")
					}
				}
			}
		}

	case "RESTRICTED_SSH":
		if s.ec2Store != nil {
			if sgs, err := ec2cp.ListTypedByAccount[ec2cp.SecurityGroup](ctx, s.ec2Store, sid, acct, "sg"); err == nil {
				for _, sg := range sgs {
					if sg.Region != "" && sg.Region != reg {
						continue
					}
					openSSH := false
					for _, r := range sg.Ingress {
						if (r.CidrIP == "0.0.0.0/0" || r.CidrIP == "::/0") &&
							(r.Protocol == "-1" || strings.EqualFold(r.Protocol, "tcp") || r.Protocol == "6") &&
							(r.Protocol == "-1" || (r.FromPort <= 22 && r.ToPort >= 22)) {
							openSSH = true
							break
						}
					}
					if openSSH {
						add("AWS::EC2::SecurityGroup", sg.ID, "NON_COMPLIANT", "Security group allows unrestricted SSH (port 22) from 0.0.0.0/0")
					} else {
						add("AWS::EC2::SecurityGroup", sg.ID, "COMPLIANT", "SSH port 22 is restricted")
					}
				}
			}
		}

	case "S3_BUCKET_PUBLIC_READ_PROHIBITED":
		for _, bucket := range s.listS3Buckets(ctx, sid, acct, reg) {
			public := false
			note := "Public access blocked"
			code, body, err := s.callGW(ctx, sid, acct, reg, "s3", http.MethodGet, "/"+url.PathEscape(bucket)+"?publicAccessBlock", nil)
			if err == nil && code >= 400 {
				note = "No PublicAccessBlock configured"
			} else if err == nil && !strings.Contains(string(body), "<BlockPublicPolicy>true</BlockPublicPolicy>") {
				note = "BlockPublicPolicy is not enabled"
			}
			if s.iamStore != nil {
				doc, _ := s.iamStore.GetResourcePolicy(ctx, sid, fmt.Sprintf("arn:aws:s3::%s:%s", acct, bucket))
				if doc == nil {
					doc, _ = s.iamStore.GetResourcePolicy(ctx, sid, "arn:aws:s3:::"+bucket)
				}
				if doc != nil {
					for _, st := range doc.Statement {
						if strings.EqualFold(st.Effect, "Allow") && isWildcardPrincipal(st.Principal) {
							public = true
							note = "Bucket policy allows Principal *"
						}
					}
				}
			}
			if public {
				add("AWS::S3::Bucket", bucket, "NON_COMPLIANT", note)
			} else {
				add("AWS::S3::Bucket", bucket, "COMPLIANT", note)
			}
		}

	case "S3_BUCKET_SERVER_SIDE_ENCRYPTION_ENABLED":
		for _, bucket := range s.listS3Buckets(ctx, sid, acct, reg) {
			code, body, err := s.callGW(ctx, sid, acct, reg, "s3", http.MethodGet, "/"+url.PathEscape(bucket)+"?encryption", nil)
			if err == nil && code < 300 && strings.Contains(string(body), "SSEAlgorithm") {
				add("AWS::S3::Bucket", bucket, "COMPLIANT", "Default server-side encryption enabled")
			} else {
				add("AWS::S3::Bucket", bucket, "NON_COMPLIANT", "Bucket does not have default encryption configured")
			}
		}

	case "IAM_USER_MFA_ENABLED":
		if s.iamStore != nil {
			if users, err := s.iamStore.ListPrincipalsByAccount(ctx, sid, acct, "user"); err == nil {
				for _, u := range users {
					if u.Tags["mfa_enabled"] == "true" {
						add("AWS::IAM::User", u.Name, "COMPLIANT", "MFA enabled")
					} else {
						add("AWS::IAM::User", u.Name, "NON_COMPLIANT", "IAM user does not have an MFA device configured")
					}
				}
			}
		}

	case "ROOT_ACCOUNT_MFA_ENABLED":
		add("AWS::::Account", acct, "NON_COMPLIANT", "Root account virtual/hardware MFA is not enabled in local sandbox")

	case "RDS_STORAGE_ENCRYPTED":
		form := url.Values{"Action": {"DescribeDBInstances"}, "Version": {"2014-10-31"}}
		code, body, err := s.callGW(ctx, sid, acct, reg, "rds", http.MethodPost, "/", []byte(form.Encode()))
		if err == nil && code < 300 {
			var resp struct {
				DBInstances []struct {
					ID        string `xml:"DBInstanceIdentifier"`
					Encrypted bool   `xml:"StorageEncrypted"`
				} `xml:"DescribeDBInstancesResult>DBInstances>DBInstance"`
			}
			_ = xml.Unmarshal(body, &resp)
			for _, db := range resp.DBInstances {
				if db.Encrypted {
					add("AWS::RDS::DBInstance", db.ID, "COMPLIANT", "RDS storage is encrypted")
				} else {
					add("AWS::RDS::DBInstance", db.ID, "NON_COMPLIANT", "RDS instance storage encryption is disabled")
				}
			}
		}
	}

	overall := "INSUFFICIENT_DATA"
	if len(results) > 0 {
		overall = "COMPLIANT"
		for _, res := range results {
			if res.ComplianceType == "NON_COMPLIANT" {
				overall = "NON_COMPLIANT"
				break
			}
		}
	}
	eval := RuleEvaluation{
		ConfigRuleName: rule.ConfigRuleName,
		ComplianceType: overall,
		Results:        results,
		EvaluatedAt:    now,
	}
	_ = s.put(ctx, sid, acct, reg, kindEval, rule.ConfigRuleName, eval)
	for _, res := range results {
		histID := fmt.Sprintf("%s|%s|%d", res.ResourceType, res.ResourceId, time.Now().UnixNano())
		_ = s.put(ctx, sid, acct, reg, kindHistory, histID, map[string]any{
			"version":                       "1.3",
			"accountId":                     acct,
			"configurationItemCaptureTime":  now,
			"configurationItemStatus":       "OK",
			"resourceType":                  res.ResourceType,
			"resourceId":                    res.ResourceId,
			"awsRegion":                     reg,
			"configuration":                 map[string]any{"complianceType": res.ComplianceType, "configRuleName": rule.ConfigRuleName, "annotation": res.Annotation},
		})
	}
	return eval
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || s.db == nil {
		return false
	}
	ctx, sid, acct, reg := r.Context(), caller.SessionID, caller.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}

	switch p.Operation {
	case "PutConfigurationRecorder":
		var req struct {
			ConfigurationRecorder Recorder `json:"ConfigurationRecorder"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.ConfigurationRecorder.Name == "" {
			req.ConfigurationRecorder.Name = "default"
		}
		var prev Recorder
		if s.get(ctx, sid, acct, reg, kindRecorder, req.ConfigurationRecorder.Name, &prev) {
			req.ConfigurationRecorder.Recording = prev.Recording
			req.ConfigurationRecorder.LastStartTime = prev.LastStartTime
			req.ConfigurationRecorder.LastStopTime = prev.LastStopTime
			req.ConfigurationRecorder.LastStatus = prev.LastStatus
		}
		_ = s.put(ctx, sid, acct, reg, kindRecorder, req.ConfigurationRecorder.Name, req.ConfigurationRecorder)
		writeJSON(w, 200, map[string]any{})
		return true

	case "DescribeConfigurationRecorders":
		writeJSON(w, 200, map[string]any{"ConfigurationRecorders": listTyped[Recorder](ctx, s, sid, acct, reg, kindRecorder)})
		return true

	case "DescribeConfigurationRecorderStatus":
		recs := listTyped[Recorder](ctx, s, sid, acct, reg, kindRecorder)
		statuses := make([]map[string]any, 0, len(recs))
		for _, rec := range recs {
			st := rec.LastStatus
			if st == "" {
				st = "PENDING"
			}
			statuses = append(statuses, map[string]any{
				"name":          rec.Name,
				"recording":     rec.Recording,
				"lastStartTime": rec.LastStartTime,
				"lastStopTime":  rec.LastStopTime,
				"lastStatus":    st,
			})
		}
		writeJSON(w, 200, map[string]any{"ConfigurationRecordersStatus": statuses})
		return true

	case "StartConfigurationRecorder":
		var req struct {
			ConfigurationRecorderName string `json:"ConfigurationRecorderName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var rec Recorder
		if !s.get(ctx, sid, acct, reg, kindRecorder, req.ConfigurationRecorderName, &rec) {
			writeErr(w, 400, "NoSuchConfigurationRecorderException", "Recorder not found")
			return true
		}
		rec.Recording = true
		rec.LastStartTime = float64(time.Now().UTC().Unix())
		rec.LastStatus = "SUCCESS"
		_ = s.put(ctx, sid, acct, reg, kindRecorder, rec.Name, rec)
		_, _ = s.deliverSnapshot(ctx, sid, acct, reg)
		for _, rule := range listTyped[ConfigRule](ctx, s, sid, acct, reg, kindRule) {
			s.evaluateRule(ctx, sid, acct, reg, rule)
		}
		writeJSON(w, 200, map[string]any{})
		return true

	case "StopConfigurationRecorder":
		var req struct {
			ConfigurationRecorderName string `json:"ConfigurationRecorderName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var rec Recorder
		if !s.get(ctx, sid, acct, reg, kindRecorder, req.ConfigurationRecorderName, &rec) {
			writeErr(w, 400, "NoSuchConfigurationRecorderException", "Recorder not found")
			return true
		}
		rec.Recording = false
		rec.LastStopTime = float64(time.Now().UTC().Unix())
		_ = s.put(ctx, sid, acct, reg, kindRecorder, rec.Name, rec)
		writeJSON(w, 200, map[string]any{})
		return true

	case "PutDeliveryChannel":
		var req struct {
			DeliveryChannel DeliveryChannel `json:"DeliveryChannel"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.DeliveryChannel.Name == "" {
			req.DeliveryChannel.Name = "default"
		}
		_ = s.put(ctx, sid, acct, reg, kindChannel, req.DeliveryChannel.Name, req.DeliveryChannel)
		writeJSON(w, 200, map[string]any{})
		return true

	case "DescribeDeliveryChannels":
		writeJSON(w, 200, map[string]any{"DeliveryChannels": listTyped[DeliveryChannel](ctx, s, sid, acct, reg, kindChannel)})
		return true

	case "DeleteDeliveryChannel":
		var req struct {
			DeliveryChannelName string `json:"DeliveryChannelName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		s.del(ctx, sid, acct, reg, kindChannel, req.DeliveryChannelName)
		writeJSON(w, 200, map[string]any{})
		return true

	case "DeliverConfigSnapshot":
		key, err := s.deliverSnapshot(ctx, sid, acct, reg)
		if err != nil {
			writeErr(w, 400, "NoAvailableDeliveryChannelException", err.Error())
			return true
		}
		writeJSON(w, 200, map[string]any{"configSnapshotId": key})
		return true

	case "PutConfigRule":
		var req struct {
			ConfigRule ConfigRule `json:"ConfigRule"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		name := req.ConfigRule.ConfigRuleName
		if name == "" {
			writeErr(w, 400, "InvalidParameterValueException", "ConfigRuleName is required")
			return true
		}
		req.ConfigRule.ConfigRuleState = "ACTIVE"
		req.ConfigRule.ConfigRuleId = "config-rule-" + name
		req.ConfigRule.ConfigRuleArn = fmt.Sprintf("arn:aws:config:%s:%s:config-rule/%s", reg, acct, name)
		_ = s.put(ctx, sid, acct, reg, kindRule, name, req.ConfigRule)
		s.evaluateRule(ctx, sid, acct, reg, req.ConfigRule)
		writeJSON(w, 200, map[string]any{})
		return true

	case "DescribeConfigRules":
		writeJSON(w, 200, map[string]any{"ConfigRules": listTyped[ConfigRule](ctx, s, sid, acct, reg, kindRule)})
		return true

	case "DeleteConfigRule":
		var req struct {
			ConfigRuleName string `json:"ConfigRuleName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		s.del(ctx, sid, acct, reg, kindRule, req.ConfigRuleName)
		s.del(ctx, sid, acct, reg, kindEval, req.ConfigRuleName)
		writeJSON(w, 200, map[string]any{})
		return true

	case "StartConfigRulesEvaluation":
		var req struct {
			ConfigRuleNames []string `json:"ConfigRuleNames"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		rules := listTyped[ConfigRule](ctx, s, sid, acct, reg, kindRule)
		filter := map[string]bool{}
		for _, n := range req.ConfigRuleNames {
			filter[n] = true
		}
		for _, rule := range rules {
			if len(filter) == 0 || filter[rule.ConfigRuleName] {
				s.evaluateRule(ctx, sid, acct, reg, rule)
			}
		}
		writeJSON(w, 200, map[string]any{})
		return true

	case "DescribeComplianceByConfigRule":
		rules := listTyped[ConfigRule](ctx, s, sid, acct, reg, kindRule)
		out := make([]map[string]any, 0, len(rules))
		for _, rule := range rules {
			var eval RuleEvaluation
			if !s.get(ctx, sid, acct, reg, kindEval, rule.ConfigRuleName, &eval) {
				eval = s.evaluateRule(ctx, sid, acct, reg, rule)
			}
			out = append(out, map[string]any{
				"ConfigRuleName": rule.ConfigRuleName,
				"Compliance": map[string]any{
					"ComplianceType": eval.ComplianceType,
				},
			})
		}
		writeJSON(w, 200, map[string]any{"ComplianceByConfigRules": out})
		return true

	case "GetComplianceSummaryByConfigRule":
		rules := listTyped[ConfigRule](ctx, s, sid, acct, reg, kindRule)
		comp, nonComp := 0, 0
		for _, rule := range rules {
			var eval RuleEvaluation
			if !s.get(ctx, sid, acct, reg, kindEval, rule.ConfigRuleName, &eval) {
				eval = s.evaluateRule(ctx, sid, acct, reg, rule)
			}
			switch eval.ComplianceType {
			case "COMPLIANT":
				comp++
			case "NON_COMPLIANT":
				nonComp++
			}
		}
		writeJSON(w, 200, map[string]any{
			"ComplianceSummary": map[string]any{
				"CompliantResourceCount":    map[string]any{"CappedCount": comp, "CapExceeded": false},
				"NonCompliantResourceCount": map[string]any{"CappedCount": nonComp, "CapExceeded": false},
				"ComplianceSummaryTimestamp": float64(time.Now().UTC().Unix()),
			},
		})
		return true

	case "GetComplianceDetailsByConfigRule":
		var req struct {
			ConfigRuleName string `json:"ConfigRuleName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var rule ConfigRule
		if !s.get(ctx, sid, acct, reg, kindRule, req.ConfigRuleName, &rule) {
			writeErr(w, 404, "NoSuchConfigRuleException", "Rule not found")
			return true
		}
		var eval RuleEvaluation
		if !s.get(ctx, sid, acct, reg, kindEval, req.ConfigRuleName, &eval) {
			eval = s.evaluateRule(ctx, sid, acct, reg, rule)
		}
		out := make([]map[string]any, 0, len(eval.Results))
		for _, res := range eval.Results {
			out = append(out, map[string]any{
				"EvaluationResultIdentifier": map[string]any{
					"EvaluationResultQualifier": map[string]any{
						"ConfigRuleName": req.ConfigRuleName,
						"ResourceType":   res.ResourceType,
						"ResourceId":     res.ResourceId,
					},
				},
				"ComplianceType":        res.ComplianceType,
				"Annotation":            res.Annotation,
				"ResultRecordedTime":    res.ResultRecordedTime,
				"ConfigRuleInvokedTime": res.ConfigRuleInvokedTime,
			})
		}
		writeJSON(w, 200, map[string]any{"EvaluationResults": out})
		return true

	case "ListDiscoveredResources":
		var req struct {
			ResourceType string `json:"resourceType"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		writeJSON(w, 200, map[string]any{"resourceIdentifiers": s.discoverResources(ctx, sid, acct, reg, req.ResourceType)})
		return true

	case "PutRemediationConfigurations":
		var req struct {
			RemediationConfigurations []map[string]any `json:"RemediationConfigurations"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		for _, cfg := range req.RemediationConfigurations {
			rn, _ := cfg["ConfigRuleName"].(string)
			if rn != "" {
				_ = s.put(ctx, sid, acct, reg, kindRemediation, rn, cfg)
			}
		}
		writeJSON(w, 200, map[string]any{"FailedBatches": []any{}})
		return true

	case "DescribeRemediationConfigurations":
		var req struct {
			ConfigRuleNames []string `json:"ConfigRuleNames"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		filter := map[string]bool{}
		for _, n := range req.ConfigRuleNames {
			filter[n] = true
		}
		all := listTyped[map[string]any](ctx, s, sid, acct, reg, kindRemediation)
		out := make([]map[string]any, 0)
		for _, cfg := range all {
			rn, _ := cfg["ConfigRuleName"].(string)
			if len(filter) == 0 || filter[rn] {
				out = append(out, cfg)
			}
		}
		writeJSON(w, 200, map[string]any{"RemediationConfigurations": out})
		return true

	case "DeleteRemediationConfiguration":
		var req struct {
			ConfigRuleName string `json:"ConfigRuleName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		s.del(ctx, sid, acct, reg, kindRemediation, req.ConfigRuleName)
		writeJSON(w, 200, map[string]any{})
		return true

	case "StartRemediationExecution":
		var req struct {
			ConfigRuleName string `json:"ConfigRuleName"`
			ResourceKeys   []struct {
				ResourceType string `json:"resourceType"`
				ResourceId   string `json:"resourceId"`
			} `json:"ResourceKeys"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		now := float64(time.Now().UTC().Unix())
		for _, rk := range req.ResourceKeys {
			execID := fmt.Sprintf("%s|%s|%s", req.ConfigRuleName, rk.ResourceType, rk.ResourceId)
			_ = s.put(ctx, sid, acct, reg, kindRemediationExec, execID, map[string]any{
				"ConfigRuleName": req.ConfigRuleName,
				"ResourceKey":    map[string]string{"resourceType": rk.ResourceType, "resourceId": rk.ResourceId},
				"State":          "SUCCEEDED",
				"StepDetails":    []map[string]any{{"Name": "RemediationStep", "State": "SUCCEEDED", "StartTime": now, "StopTime": now}},
				"InvocationTime": now,
				"LastUpdatedTime": now,
			})
		}
		writeJSON(w, 200, map[string]any{"FailedItems": []any{}})
		return true

	case "DescribeRemediationExecutionStatus":
		var req struct {
			ConfigRuleName string `json:"ConfigRuleName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all := listTyped[map[string]any](ctx, s, sid, acct, reg, kindRemediationExec)
		out := make([]map[string]any, 0)
		for _, st := range all {
			if req.ConfigRuleName == "" || st["ConfigRuleName"] == req.ConfigRuleName {
				out = append(out, st)
			}
		}
		writeJSON(w, 200, map[string]any{"RemediationExecutionStatuses": out})
		return true

	case "GetResourceConfigHistory":
		var req struct {
			ResourceType string `json:"resourceType"`
			ResourceId   string `json:"resourceId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all := listTyped[map[string]any](ctx, s, sid, acct, reg, kindHistory)
		out := make([]map[string]any, 0)
		for _, item := range all {
			rt, _ := item["resourceType"].(string)
			rid, _ := item["resourceId"].(string)
			if req.ResourceType != "" && rt != req.ResourceType {
				continue
			}
			if req.ResourceId != "" && rid != req.ResourceId {
				continue
			}
			out = append(out, item)
		}
		writeJSON(w, 200, map[string]any{"configurationItems": out})
		return true
	}
	return false
}

func isWildcardPrincipal(p any) bool {
	if s, ok := p.(string); ok && strings.TrimSpace(s) == "*" {
		return true
	}
	if m, ok := p.(map[string]any); ok {
		if awsP, ok := m["AWS"]; ok {
			if s, ok := awsP.(string); ok && strings.TrimSpace(s) == "*" {
				return true
			}
			if list, ok := awsP.([]any); ok {
				for _, it := range list {
					if s, ok := it.(string); ok && strings.TrimSpace(s) == "*" {
						return true
					}
				}
			}
		}
	}
	return false
}

func escapeKey(key string) string {
	parts := strings.Split(strings.TrimPrefix(key, "/"), "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"__type": code, "message": msg})
}
