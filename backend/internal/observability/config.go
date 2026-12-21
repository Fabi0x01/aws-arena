package observability

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindConfigRecorder = "recorder"
	kindConfigRule     = "rule"
	kindConfigEval     = "evaluation"
)

type ConfigEvaluation struct {
	ComplianceResourceType string  `json:"ComplianceResourceType"`
	ComplianceResourceId   string  `json:"ComplianceResourceId"`
	ComplianceType         string  `json:"ComplianceType"` // COMPLIANT, NON_COMPLIANT, NOT_APPLICABLE
	Annotation             string  `json:"Annotation,omitempty"`
	OrderingTimestamp      float64 `json:"OrderingTimestamp"`
	ConfigRuleName         string  `json:"_ruleName,omitempty"`
}

type ConfigRule struct {
	ConfigRuleName  string         `json:"ConfigRuleName"`
	ConfigRuleArn   string         `json:"ConfigRuleArn"`
	ConfigRuleId    string         `json:"ConfigRuleId"`
	Description     string         `json:"Description,omitempty"`
	Source          map[string]any `json:"Source,omitempty"`
	ConfigRuleState string         `json:"ConfigRuleState"`
}

type ConfigRecorder struct {
	Name      string         `json:"name"`
	RoleARN   string         `json:"roleARN"`
	Recording bool           `json:"_recording,omitempty"`
	Group     map[string]any `json:"recordingGroup,omitempty"`
}

type ConfigEvaluatorFunc func(ctx context.Context, sid, acct, reg string, rule ConfigRule) []ConfigEvaluation

type ConfigService struct {
	store     *Store
	evaluator ConfigEvaluatorFunc
}

func NewConfigService(d *db.Store) *ConfigService {
	return &ConfigService{store: NewStore(d, "config_resources")}
}

func (s *ConfigService) SetEvaluator(fn ConfigEvaluatorFunc) { s.evaluator = fn }

func (s *ConfigService) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || s.store == nil {
		return false
	}
	ctx := r.Context()
	sid, acct, reg := caller.SessionID, caller.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}

	switch p.Operation {
	case "PutConfigurationRecorder":
		var req struct {
			ConfigurationRecorder ConfigRecorder `json:"ConfigurationRecorder"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.ConfigurationRecorder.Name == "" {
			req.ConfigurationRecorder.Name = "default"
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindConfigRecorder, req.ConfigurationRecorder.Name, req.ConfigurationRecorder)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "DescribeConfigurationRecorders":
		recs, _ := ListTyped[ConfigRecorder](ctx, s.store, sid, acct, reg, kindConfigRecorder)
		writeJSON11(w, http.StatusOK, map[string]any{"ConfigurationRecorders": recs})
		return true

	case "StartConfigurationRecorder":
		var req struct {
			ConfigurationRecorderName string `json:"ConfigurationRecorderName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var rec ConfigRecorder
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindConfigRecorder, req.ConfigurationRecorderName, &rec); ok {
			rec.Recording = true
			_ = s.store.Put(ctx, sid, acct, reg, kindConfigRecorder, rec.Name, rec)
		}
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "PutConfigRule":
		var req struct {
			ConfigRule ConfigRule `json:"ConfigRule"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.ConfigRule.ConfigRuleName == "" {
			writeJSON11Err(w, http.StatusBadRequest, "InvalidParameterValueException", "ConfigRuleName required")
			return true
		}
		req.ConfigRule.ConfigRuleId = "config-rule-" + randHex(6)
		req.ConfigRule.ConfigRuleArn = fmt.Sprintf("arn:aws:config:%s:%s:config-rule/%s", reg, acct, req.ConfigRule.ConfigRuleId)
		req.ConfigRule.ConfigRuleState = "ACTIVE"
		_ = s.store.Put(ctx, sid, acct, reg, kindConfigRule, req.ConfigRule.ConfigRuleName, req.ConfigRule)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "DescribeConfigRules":
		rules, _ := ListTyped[ConfigRule](ctx, s.store, sid, acct, reg, kindConfigRule)
		writeJSON11(w, http.StatusOK, map[string]any{"ConfigRules": rules})
		return true

	case "DeleteConfigRule":
		var req struct {
			ConfigRuleName string `json:"ConfigRuleName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		_ = s.store.Delete(ctx, sid, acct, reg, kindConfigRule, req.ConfigRuleName)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "PutEvaluations":
		var req struct {
			Evaluations []ConfigEvaluation `json:"Evaluations"`
			RuleName    string             `json:"ConfigRuleName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		for _, ev := range req.Evaluations {
			if ev.ConfigRuleName == "" {
				ev.ConfigRuleName = req.RuleName
			}
			if ev.OrderingTimestamp == 0 {
				ev.OrderingTimestamp = float64(time.Now().UTC().Unix())
			}
			key := ev.ConfigRuleName + "|" + ev.ComplianceResourceType + "|" + ev.ComplianceResourceId
			_ = s.store.Put(ctx, sid, acct, reg, kindConfigEval, key, ev)
		}
		writeJSON11(w, http.StatusOK, map[string]any{"FailedEvaluations": []any{}})
		return true

	case "StartConfigRulesEvaluation":
		var req struct {
			ConfigRuleNames []string `json:"ConfigRuleNames"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if s.evaluator != nil {
			for _, name := range req.ConfigRuleNames {
				var rule ConfigRule
				if ok, _ := s.store.Get(ctx, sid, acct, reg, kindConfigRule, name, &rule); ok {
					for _, ev := range s.evaluator(ctx, sid, acct, reg, rule) {
						ev.ConfigRuleName = name
						key := name + "|" + ev.ComplianceResourceType + "|" + ev.ComplianceResourceId
						_ = s.store.Put(ctx, sid, acct, reg, kindConfigEval, key, ev)
					}
				}
			}
		}
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "GetComplianceDetailsByConfigRule":
		var req struct {
			ConfigRuleName string `json:"ConfigRuleName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all, _ := ListTyped[ConfigEvaluation](ctx, s.store, sid, acct, reg, kindConfigEval)
		out := make([]map[string]any, 0)
		for _, ev := range all {
			if ev.ConfigRuleName == req.ConfigRuleName {
				out = append(out, map[string]any{
					"EvaluationResultIdentifier": map[string]any{
						"EvaluationResultQualifier": map[string]any{
							"ConfigRuleName": req.ConfigRuleName,
							"ResourceType":   ev.ComplianceResourceType,
							"ResourceId":     ev.ComplianceResourceId,
						},
						"OrderingTimestamp": ev.OrderingTimestamp,
					},
					"ComplianceType": ev.ComplianceType,
					"Annotation":     ev.Annotation,
				})
			}
		}
		writeJSON11(w, http.StatusOK, map[string]any{"EvaluationResults": out})
		return true

	case "DescribeComplianceByConfigRule":
		rules, _ := ListTyped[ConfigRule](ctx, s.store, sid, acct, reg, kindConfigRule)
		evals, _ := ListTyped[ConfigEvaluation](ctx, s.store, sid, acct, reg, kindConfigEval)
		out := make([]map[string]any, 0, len(rules))
		for _, rule := range rules {
			comp := "INSUFFICIENT_DATA"
			for _, ev := range evals {
				if ev.ConfigRuleName == rule.ConfigRuleName {
					if ev.ComplianceType == "NON_COMPLIANT" {
						comp = "NON_COMPLIANT"
						break
					}
					comp = "COMPLIANT"
				}
			}
			out = append(out, map[string]any{"ConfigRuleName": rule.ConfigRuleName, "Compliance": map[string]string{"ComplianceType": comp}})
		}
		writeJSON11(w, http.StatusOK, map[string]any{"ComplianceByConfigRules": out})
		return true
	}
	return false
}
