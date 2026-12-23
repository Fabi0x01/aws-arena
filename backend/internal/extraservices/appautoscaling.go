package extraservices

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindAASTarget   = "aas_target"
	kindAASPolicy   = "aas_policy"
	kindAASSchedule = "aas_schedule"
	kindAASActivity = "aas_activity"
	kindAASTags     = "aas_tags"
)

func aasKey(ns, resID, dim string) string {
	return ns + "|" + resID + "|" + dim
}

func (s *Service) handleAppAutoScaling(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, c *sts.CallerIdentity) bool {
	ctx, sid, acct, reg := r.Context(), c.SessionID, c.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	now := float64(time.Now().UTC().Unix())

	recordActivity := func(ns, resID, dim, desc, cause string) {
		id := randHex(8)
		_ = s.store.Put(ctx, sid, acct, reg, kindAASActivity, id, map[string]any{
			"ActivityId":        id,
			"ServiceNamespace":  ns,
			"ResourceId":        resID,
			"ScalableDimension": dim,
			"Description":       desc,
			"Cause":             cause,
			"StartTime":         now,
			"EndTime":           now,
			"StatusCode":        "Successful",
			"StatusMessage":     "Successfully completed scaling operation.",
		})
	}

	switch p.Operation {
	case "RegisterScalableTarget":
		var req map[string]any
		_ = json.Unmarshal(p.RawBody, &req)
		ns, _ := req["ServiceNamespace"].(string)
		resID, _ := req["ResourceId"].(string)
		dim, _ := req["ScalableDimension"].(string)
		if ns == "" || resID == "" || dim == "" {
			writeErr(w, http.StatusBadRequest, "ValidationException", "ServiceNamespace, ResourceId, and ScalableDimension are required")
			return true
		}
		arn := fmt.Sprintf("arn:aws:application-autoscaling:%s:%s:scalable-target/%s", reg, acct, randHex(8))
		rec := map[string]any{
			"ServiceNamespace":  ns,
			"ResourceId":        resID,
			"ScalableDimension": dim,
			"MinCapacity":       req["MinCapacity"],
			"MaxCapacity":       req["MaxCapacity"],
			"RoleARN":           req["RoleARN"],
			"CreationTime":      now,
			"ScalableTargetARN": arn,
			"SuspendedState":    req["SuspendedState"],
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindAASTarget, aasKey(ns, resID, dim), rec)
		recordActivity(ns, resID, dim, "Registered scalable target", "RegisterScalableTarget API call")
		writeJSON11(w, http.StatusOK, map[string]any{"ScalableTargetARN": arn})
		return true

	case "DeregisterScalableTarget":
		var req struct {
			ServiceNamespace  string `json:"ServiceNamespace"`
			ResourceId        string `json:"ResourceId"`
			ScalableDimension string `json:"ScalableDimension"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		_ = s.store.Delete(ctx, sid, acct, reg, kindAASTarget, aasKey(req.ServiceNamespace, req.ResourceId, req.ScalableDimension))
		recordActivity(req.ServiceNamespace, req.ResourceId, req.ScalableDimension, "Deregistered scalable target", "DeregisterScalableTarget API call")
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "DescribeScalableTargets":
		var req struct {
			ServiceNamespace  string   `json:"ServiceNamespace"`
			ResourceIds       []string `json:"ResourceIds"`
			ScalableDimension string   `json:"ScalableDimension"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all, _ := ListTyped[map[string]any](ctx, s.store, sid, acct, reg, kindAASTarget)
		resFilter := map[string]bool{}
		for _, rid := range req.ResourceIds {
			resFilter[rid] = true
		}
		out := make([]map[string]any, 0, len(all))
		for _, t := range all {
			if req.ServiceNamespace != "" && t["ServiceNamespace"] != req.ServiceNamespace {
				continue
			}
			if req.ScalableDimension != "" && t["ScalableDimension"] != req.ScalableDimension {
				continue
			}
			if len(resFilter) > 0 {
				if rid, _ := t["ResourceId"].(string); !resFilter[rid] {
					continue
				}
			}
			out = append(out, t)
		}
		writeJSON11(w, http.StatusOK, map[string]any{"ScalableTargets": out})
		return true

	case "PutScalingPolicy":
		var req map[string]any
		_ = json.Unmarshal(p.RawBody, &req)
		name, _ := req["PolicyName"].(string)
		ns, _ := req["ServiceNamespace"].(string)
		resID, _ := req["ResourceId"].(string)
		dim, _ := req["ScalableDimension"].(string)
		if name == "" || ns == "" || resID == "" || dim == "" {
			writeErr(w, http.StatusBadRequest, "ValidationException", "PolicyName, ServiceNamespace, ResourceId, and ScalableDimension are required")
			return true
		}
		policyType, _ := req["PolicyType"].(string)
		if policyType == "" {
			policyType = "TargetTrackingScaling"
		}
		arn := fmt.Sprintf("arn:aws:autoscaling:%s:%s:scalingPolicy:%s:resource/%s/%s:policyName/%s", reg, acct, randHex(6), ns, resID, name)
		rec := map[string]any{
			"PolicyARN":                                arn,
			"PolicyName":                               name,
			"ServiceNamespace":                         ns,
			"ResourceId":                               resID,
			"ScalableDimension":                        dim,
			"PolicyType":                               policyType,
			"StepScalingPolicyConfiguration":           req["StepScalingPolicyConfiguration"],
			"TargetTrackingScalingPolicyConfiguration": req["TargetTrackingScalingPolicyConfiguration"],
			"Alarms":                                   []any{},
			"CreationTime":                             now,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindAASPolicy, aasKey(ns, resID, dim)+"|"+name, rec)
		recordActivity(ns, resID, dim, "Updated scaling policy "+name, "PutScalingPolicy API call")
		writeJSON11(w, http.StatusOK, map[string]any{"PolicyARN": arn, "Alarms": []any{}})
		return true

	case "DeleteScalingPolicy":
		var req struct {
			PolicyName        string `json:"PolicyName"`
			ServiceNamespace  string `json:"ServiceNamespace"`
			ResourceId        string `json:"ResourceId"`
			ScalableDimension string `json:"ScalableDimension"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		_ = s.store.Delete(ctx, sid, acct, reg, kindAASPolicy, aasKey(req.ServiceNamespace, req.ResourceId, req.ScalableDimension)+"|"+req.PolicyName)
		recordActivity(req.ServiceNamespace, req.ResourceId, req.ScalableDimension, "Deleted scaling policy "+req.PolicyName, "DeleteScalingPolicy API call")
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "DescribeScalingPolicies":
		var req struct {
			ServiceNamespace  string   `json:"ServiceNamespace"`
			PolicyNames       []string `json:"PolicyNames"`
			ResourceId        string   `json:"ResourceId"`
			ScalableDimension string   `json:"ScalableDimension"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all, _ := ListTyped[map[string]any](ctx, s.store, sid, acct, reg, kindAASPolicy)
		names := map[string]bool{}
		for _, n := range req.PolicyNames {
			names[n] = true
		}
		out := make([]map[string]any, 0, len(all))
		for _, pol := range all {
			if req.ServiceNamespace != "" && pol["ServiceNamespace"] != req.ServiceNamespace {
				continue
			}
			if req.ResourceId != "" && pol["ResourceId"] != req.ResourceId {
				continue
			}
			if req.ScalableDimension != "" && pol["ScalableDimension"] != req.ScalableDimension {
				continue
			}
			if len(names) > 0 {
				if n, _ := pol["PolicyName"].(string); !names[n] {
					continue
				}
			}
			out = append(out, pol)
		}
		writeJSON11(w, http.StatusOK, map[string]any{"ScalingPolicies": out})
		return true

	case "PutScheduledAction":
		var req map[string]any
		_ = json.Unmarshal(p.RawBody, &req)
		name, _ := req["ScheduledActionName"].(string)
		ns, _ := req["ServiceNamespace"].(string)
		resID, _ := req["ResourceId"].(string)
		dim, _ := req["ScalableDimension"].(string)
		if name == "" || ns == "" || resID == "" || dim == "" {
			writeErr(w, http.StatusBadRequest, "ValidationException", "ScheduledActionName, ServiceNamespace, ResourceId, and ScalableDimension are required")
			return true
		}
		arn := fmt.Sprintf("arn:aws:autoscaling:%s:%s:scheduledUpdateGroupAction:%s:resource/%s/%s:scheduledActionName/%s", reg, acct, randHex(6), ns, resID, name)
		rec := map[string]any{
			"ScheduledActionName":  name,
			"ScheduledActionARN":   arn,
			"ServiceNamespace":     ns,
			"ResourceId":           resID,
			"ScalableDimension":    dim,
			"Schedule":             req["Schedule"],
			"Timezone":             req["Timezone"],
			"ScalableTargetAction": req["ScalableTargetAction"],
			"CreationTime":         now,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindAASSchedule, aasKey(ns, resID, dim)+"|"+name, rec)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "DeleteScheduledAction":
		var req struct {
			ScheduledActionName string `json:"ScheduledActionName"`
			ServiceNamespace    string `json:"ServiceNamespace"`
			ResourceId          string `json:"ResourceId"`
			ScalableDimension   string `json:"ScalableDimension"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		_ = s.store.Delete(ctx, sid, acct, reg, kindAASSchedule, aasKey(req.ServiceNamespace, req.ResourceId, req.ScalableDimension)+"|"+req.ScheduledActionName)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "DescribeScheduledActions":
		var req struct {
			ServiceNamespace  string `json:"ServiceNamespace"`
			ResourceId        string `json:"ResourceId"`
			ScalableDimension string `json:"ScalableDimension"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all, _ := ListTyped[map[string]any](ctx, s.store, sid, acct, reg, kindAASSchedule)
		out := make([]map[string]any, 0, len(all))
		for _, sc := range all {
			if req.ServiceNamespace != "" && sc["ServiceNamespace"] != req.ServiceNamespace {
				continue
			}
			if req.ResourceId != "" && sc["ResourceId"] != req.ResourceId {
				continue
			}
			if req.ScalableDimension != "" && sc["ScalableDimension"] != req.ScalableDimension {
				continue
			}
			out = append(out, sc)
		}
		writeJSON11(w, http.StatusOK, map[string]any{"ScheduledActions": out})
		return true

	case "DescribeScalingActivities":
		var req struct {
			ServiceNamespace string `json:"ServiceNamespace"`
			ResourceId       string `json:"ResourceId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all, _ := ListTyped[map[string]any](ctx, s.store, sid, acct, reg, kindAASActivity)
		out := make([]map[string]any, 0, len(all))
		for _, act := range all {
			if req.ServiceNamespace != "" && act["ServiceNamespace"] != req.ServiceNamespace {
				continue
			}
			if req.ResourceId != "" && act["ResourceId"] != req.ResourceId {
				continue
			}
			out = append(out, act)
		}
		writeJSON11(w, http.StatusOK, map[string]any{"ScalingActivities": out})
		return true

	case "TagResource":
		var req struct {
			ResourceARN string            `json:"ResourceARN"`
			Tags        map[string]string `json:"Tags"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		tags := map[string]string{}
		_, _ = s.store.Get(ctx, sid, acct, reg, kindAASTags, req.ResourceARN, &tags)
		for k, v := range req.Tags {
			tags[k] = v
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindAASTags, req.ResourceARN, tags)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "UntagResource":
		var req struct {
			ResourceARN string   `json:"ResourceARN"`
			TagKeys     []string `json:"TagKeys"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		tags := map[string]string{}
		_, _ = s.store.Get(ctx, sid, acct, reg, kindAASTags, req.ResourceARN, &tags)
		for _, k := range req.TagKeys {
			delete(tags, strings.TrimSpace(k))
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindAASTags, req.ResourceARN, tags)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "ListTagsForResource":
		var req struct {
			ResourceARN string `json:"ResourceARN"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		tags := map[string]string{}
		_, _ = s.store.Get(ctx, sid, acct, reg, kindAASTags, req.ResourceARN, &tags)
		writeJSON11(w, http.StatusOK, map[string]any{"Tags": tags})
		return true
	}
	return false
}
