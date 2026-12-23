package extraservices

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindSWFDomain   = "swf_domain"
	kindSWFWorkflow = "swf_workflow"
	kindSWFActivity = "swf_activity"
	kindSWFExec     = "swf_exec"
)

type swfExec struct {
	Domain          string           `json:"domain"`
	WorkflowId      string           `json:"workflowId"`
	RunId           string           `json:"runId"`
	WorkflowType    map[string]any   `json:"workflowType"`
	TaskList        map[string]any   `json:"taskList"`
	Status          string           `json:"executionStatus"` // OPEN | CLOSED
	CloseStatus     string           `json:"closeStatus,omitempty"`
	Input           string           `json:"input,omitempty"`
	StartTimestamp  float64          `json:"startTimestamp"`
	CloseTimestamp  float64          `json:"closeTimestamp,omitempty"`
	Events          []map[string]any `json:"events"`
	PendingDecision bool             `json:"pendingDecision"`
	PendingActivity map[string]any   `json:"pendingActivity,omitempty"`
}

func (e *swfExec) addEvent(evType string, attrsKey string, attrs map[string]any) int {
	id := len(e.Events) + 1
	ev := map[string]any{
		"eventId":        id,
		"eventType":      evType,
		"eventTimestamp": float64(time.Now().UTC().Unix()),
	}
	if attrsKey != "" && attrs != nil {
		ev[attrsKey] = attrs
	}
	e.Events = append(e.Events, ev)
	return id
}

func (s *Service) handleSWF(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, c *sts.CallerIdentity) bool {
	ctx, sid, acct, reg := r.Context(), c.SessionID, c.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	var req map[string]any
	_ = json.Unmarshal(p.RawBody, &req)
	str := func(k string) string {
		v, _ := req[k].(string)
		return v
	}

	switch p.Operation {
	case "RegisterDomain":
		name := str("name")
		if name == "" {
			writeErr(w, http.StatusBadRequest, "ValidationException", "name is required")
			return true
		}
		dom := map[string]any{
			"domainInfo": map[string]any{
				"name":        name,
				"status":      "REGISTERED",
				"description": str("description"),
				"arn":         fmt.Sprintf("arn:aws:swf:%s:%s:/domain/%s", reg, acct, name),
			},
			"configuration": map[string]any{
				"workflowExecutionRetentionPeriodInDays": str("workflowExecutionRetentionPeriodInDays"),
			},
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindSWFDomain, name, dom)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "DeprecateDomain", "UndeprecateDomain":
		name := str("name")
		var dom map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindSWFDomain, name, &dom); !ok {
			writeErr(w, http.StatusBadRequest, "UnknownResourceFault", "Domain not found: "+name)
			return true
		}
		di, _ := dom["domainInfo"].(map[string]any)
		if p.Operation == "DeprecateDomain" {
			di["status"] = "DEPRECATED"
		} else {
			di["status"] = "REGISTERED"
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindSWFDomain, name, dom)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "DescribeDomain":
		var dom map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindSWFDomain, str("name"), &dom); !ok {
			writeErr(w, http.StatusBadRequest, "UnknownResourceFault", "Domain not found")
			return true
		}
		writeJSON11(w, http.StatusOK, dom)
		return true

	case "ListDomains":
		regStatus := str("registrationStatus")
		all, _ := ListTyped[map[string]any](ctx, s.store, sid, acct, reg, kindSWFDomain)
		out := make([]map[string]any, 0, len(all))
		for _, dom := range all {
			di, _ := dom["domainInfo"].(map[string]any)
			if regStatus != "" && di["status"] != regStatus {
				continue
			}
			out = append(out, di)
		}
		writeJSON11(w, http.StatusOK, map[string]any{"domainInfos": out})
		return true

	case "RegisterWorkflowType", "RegisterActivityType":
		kind := kindSWFWorkflow
		infoKey := "typeInfo"
		typeKey := "workflowType"
		if p.Operation == "RegisterActivityType" {
			kind = kindSWFActivity
			typeKey = "activityType"
		}
		dom := str("domain")
		name := str("name")
		ver := str("version")
		rec := map[string]any{
			infoKey: map[string]any{
				typeKey:        map[string]string{"name": name, "version": ver},
				"status":       "REGISTERED",
				"description":  str("description"),
				"creationDate": float64(time.Now().UTC().Unix()),
			},
			"domain": dom,
			"configuration": map[string]any{
				"defaultTaskList": req["defaultTaskList"],
			},
		}
		_ = s.store.Put(ctx, sid, acct, reg, kind, dom+"|"+name+"|"+ver, rec)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "DeprecateWorkflowType", "DeprecateActivityType":
		kind := kindSWFWorkflow
		tKey := "workflowType"
		if p.Operation == "DeprecateActivityType" {
			kind = kindSWFActivity
			tKey = "activityType"
		}
		tm, _ := req[tKey].(map[string]any)
		id := str("domain") + "|" + fmt.Sprint(tm["name"]) + "|" + fmt.Sprint(tm["version"])
		var rec map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kind, id, &rec); ok {
			ti, _ := rec["typeInfo"].(map[string]any)
			ti["status"] = "DEPRECATED"
			_ = s.store.Put(ctx, sid, acct, reg, kind, id, rec)
		}
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "DescribeWorkflowType", "DescribeActivityType":
		kind := kindSWFWorkflow
		tKey := "workflowType"
		if p.Operation == "DescribeActivityType" {
			kind = kindSWFActivity
			tKey = "activityType"
		}
		tm, _ := req[tKey].(map[string]any)
		id := str("domain") + "|" + fmt.Sprint(tm["name"]) + "|" + fmt.Sprint(tm["version"])
		var rec map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kind, id, &rec); !ok {
			writeErr(w, http.StatusBadRequest, "UnknownResourceFault", "Type not found")
			return true
		}
		writeJSON11(w, http.StatusOK, rec)
		return true

	case "ListWorkflowTypes", "ListActivityTypes":
		kind := kindSWFWorkflow
		if p.Operation == "ListActivityTypes" {
			kind = kindSWFActivity
		}
		dom := str("domain")
		regStatus := str("registrationStatus")
		all, _ := ListTyped[map[string]any](ctx, s.store, sid, acct, reg, kind)
		out := make([]map[string]any, 0, len(all))
		for _, rec := range all {
			if dom != "" && rec["domain"] != dom {
				continue
			}
			ti, _ := rec["typeInfo"].(map[string]any)
			if regStatus != "" && ti["status"] != regStatus {
				continue
			}
			out = append(out, ti)
		}
		writeJSON11(w, http.StatusOK, map[string]any{"typeInfos": out})
		return true

	case "StartWorkflowExecution":
		dom := str("domain")
		wfID := str("workflowId")
		runID := "run-" + randHex(8)
		wfType, _ := req["workflowType"].(map[string]any)
		tl, _ := req["taskList"].(map[string]any)
		if tl == nil {
			tl = map[string]any{"name": "default"}
		}
		ex := swfExec{
			Domain:          dom,
			WorkflowId:      wfID,
			RunId:           runID,
			WorkflowType:    wfType,
			TaskList:        tl,
			Status:          "OPEN",
			Input:           str("input"),
			StartTimestamp:  float64(time.Now().UTC().Unix()),
			PendingDecision: true,
		}
		ex.addEvent("WorkflowExecutionStarted", "workflowExecutionStartedEventAttributes", map[string]any{
			"input":        ex.Input,
			"workflowType": wfType,
			"taskList":     tl,
		})
		_ = s.store.Put(ctx, sid, acct, reg, kindSWFExec, dom+"|"+runID, ex)
		writeJSON11(w, http.StatusOK, map[string]any{"runId": runID})
		return true

	case "DescribeWorkflowExecution":
		dom := str("domain")
		em, _ := req["execution"].(map[string]any)
		ex := s.findSWFExec(ctx, sid, acct, reg, dom, fmt.Sprint(em["workflowId"]), fmt.Sprint(em["runId"]))
		if ex == nil {
			writeErr(w, http.StatusBadRequest, "UnknownResourceFault", "Workflow execution not found")
			return true
		}
		writeJSON11(w, http.StatusOK, map[string]any{
			"executionInfo": map[string]any{
				"execution":       map[string]string{"workflowId": ex.WorkflowId, "runId": ex.RunId},
				"workflowType":    ex.WorkflowType,
				"startTimestamp":  ex.StartTimestamp,
				"closeTimestamp":  ex.CloseTimestamp,
				"executionStatus": ex.Status,
				"closeStatus":     ex.CloseStatus,
			},
			"openCounts": map[string]int{
				"openDecisionTasks": map[bool]int{true: 1, false: 0}[ex.PendingDecision],
				"openActivityTasks": map[bool]int{true: 1, false: 0}[ex.PendingActivity != nil],
			},
		})
		return true

	case "ListOpenWorkflowExecutions", "ListClosedWorkflowExecutions":
		wantStatus := "OPEN"
		if p.Operation == "ListClosedWorkflowExecutions" {
			wantStatus = "CLOSED"
		}
		dom := str("domain")
		all, _ := ListTyped[swfExec](ctx, s.store, sid, acct, reg, kindSWFExec)
		out := make([]map[string]any, 0)
		for _, ex := range all {
			if (dom != "" && ex.Domain != dom) || ex.Status != wantStatus {
				continue
			}
			out = append(out, map[string]any{
				"execution":       map[string]string{"workflowId": ex.WorkflowId, "runId": ex.RunId},
				"workflowType":    ex.WorkflowType,
				"startTimestamp":  ex.StartTimestamp,
				"closeTimestamp":  ex.CloseTimestamp,
				"executionStatus": ex.Status,
				"closeStatus":     ex.CloseStatus,
			})
		}
		writeJSON11(w, http.StatusOK, map[string]any{"executionInfos": out})
		return true

	case "TerminateWorkflowExecution":
		ex := s.findSWFExec(ctx, sid, acct, reg, str("domain"), str("workflowId"), str("runId"))
		if ex == nil {
			writeErr(w, http.StatusBadRequest, "UnknownResourceFault", "Workflow execution not found")
			return true
		}
		ex.Status = "CLOSED"
		ex.CloseStatus = "TERMINATED"
		ex.CloseTimestamp = float64(time.Now().UTC().Unix())
		ex.PendingDecision = false
		ex.PendingActivity = nil
		ex.addEvent("WorkflowExecutionTerminated", "workflowExecutionTerminatedEventAttributes", map[string]any{"reason": str("reason")})
		_ = s.store.Put(ctx, sid, acct, reg, kindSWFExec, ex.Domain+"|"+ex.RunId, *ex)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "SignalWorkflowExecution":
		ex := s.findSWFExec(ctx, sid, acct, reg, str("domain"), str("workflowId"), str("runId"))
		if ex == nil {
			writeErr(w, http.StatusBadRequest, "UnknownResourceFault", "Workflow execution not found")
			return true
		}
		ex.addEvent("WorkflowExecutionSignaled", "workflowExecutionSignaledEventAttributes", map[string]any{
			"signalName": str("signalName"),
			"input":      str("input"),
		})
		ex.PendingDecision = true
		_ = s.store.Put(ctx, sid, acct, reg, kindSWFExec, ex.Domain+"|"+ex.RunId, *ex)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "GetWorkflowExecutionHistory":
		em, _ := req["execution"].(map[string]any)
		ex := s.findSWFExec(ctx, sid, acct, reg, str("domain"), fmt.Sprint(em["workflowId"]), fmt.Sprint(em["runId"]))
		if ex == nil {
			writeErr(w, http.StatusBadRequest, "UnknownResourceFault", "Workflow execution not found")
			return true
		}
		writeJSON11(w, http.StatusOK, map[string]any{"events": ex.Events})
		return true

	case "PollForDecisionTask":
		dom := str("domain")
		all, _ := ListTyped[swfExec](ctx, s.store, sid, acct, reg, kindSWFExec)
		for i := range all {
			ex := &all[i]
			if ex.Domain == dom && ex.Status == "OPEN" && ex.PendingDecision {
				ex.PendingDecision = false
				ex.addEvent("DecisionTaskStarted", "", nil)
				_ = s.store.Put(ctx, sid, acct, reg, kindSWFExec, ex.Domain+"|"+ex.RunId, *ex)
				writeJSON11(w, http.StatusOK, map[string]any{
					"taskToken":         ex.Domain + "|" + ex.RunId,
					"workflowExecution": map[string]string{"workflowId": ex.WorkflowId, "runId": ex.RunId},
					"workflowType":      ex.WorkflowType,
					"events":            ex.Events,
				})
				return true
			}
		}
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "RespondDecisionTaskCompleted":
		tok := str("taskToken")
		parts := strings.SplitN(tok, "|", 2)
		if len(parts) != 2 {
			writeErr(w, http.StatusBadRequest, "ValidationException", "invalid taskToken")
			return true
		}
		var ex swfExec
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindSWFExec, tok, &ex); !ok {
			writeErr(w, http.StatusBadRequest, "UnknownResourceFault", "Execution not found")
			return true
		}
		decisions, _ := req["decisions"].([]any)
		for _, dRaw := range decisions {
			d, _ := dRaw.(map[string]any)
			dt, _ := d["decisionType"].(string)
			switch dt {
			case "ScheduleActivityTask":
				attrs, _ := d["scheduleActivityTaskDecisionAttributes"].(map[string]any)
				ex.PendingActivity = attrs
				ex.addEvent("ActivityTaskScheduled", "activityTaskScheduledEventAttributes", attrs)
			case "CompleteWorkflowExecution":
				attrs, _ := d["completeWorkflowExecutionDecisionAttributes"].(map[string]any)
				ex.Status = "CLOSED"
				ex.CloseStatus = "COMPLETED"
				ex.CloseTimestamp = float64(time.Now().UTC().Unix())
				ex.addEvent("WorkflowExecutionCompleted", "workflowExecutionCompletedEventAttributes", attrs)
			case "FailWorkflowExecution":
				attrs, _ := d["failWorkflowExecutionDecisionAttributes"].(map[string]any)
				ex.Status = "CLOSED"
				ex.CloseStatus = "FAILED"
				ex.CloseTimestamp = float64(time.Now().UTC().Unix())
				ex.addEvent("WorkflowExecutionFailed", "workflowExecutionFailedEventAttributes", attrs)
			}
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindSWFExec, tok, ex)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "PollForActivityTask":
		dom := str("domain")
		all, _ := ListTyped[swfExec](ctx, s.store, sid, acct, reg, kindSWFExec)
		for i := range all {
			ex := &all[i]
			if ex.Domain == dom && ex.Status == "OPEN" && ex.PendingActivity != nil {
				pa := ex.PendingActivity
				ex.PendingActivity = nil
				ex.addEvent("ActivityTaskStarted", "", nil)
				_ = s.store.Put(ctx, sid, acct, reg, kindSWFExec, ex.Domain+"|"+ex.RunId, *ex)
				writeJSON11(w, http.StatusOK, map[string]any{
					"taskToken":         ex.Domain + "|" + ex.RunId,
					"activityId":        pa["activityId"],
					"activityType":      pa["activityType"],
					"input":             pa["input"],
					"workflowExecution": map[string]string{"workflowId": ex.WorkflowId, "runId": ex.RunId},
				})
				return true
			}
		}
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "RespondActivityTaskCompleted", "RespondActivityTaskFailed":
		tok := str("taskToken")
		var ex swfExec
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindSWFExec, tok, &ex); !ok {
			writeErr(w, http.StatusBadRequest, "UnknownResourceFault", "Execution not found")
			return true
		}
		if p.Operation == "RespondActivityTaskCompleted" {
			ex.addEvent("ActivityTaskCompleted", "activityTaskCompletedEventAttributes", map[string]any{"result": str("result")})
		} else {
			ex.addEvent("ActivityTaskFailed", "activityTaskFailedEventAttributes", map[string]any{"reason": str("reason"), "details": str("details")})
		}
		ex.PendingDecision = true
		_ = s.store.Put(ctx, sid, acct, reg, kindSWFExec, tok, ex)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true
	}
	return false
}

func (s *Service) findSWFExec(ctx context.Context, sid, acct, reg, dom, wfID, runID string) *swfExec {
	if runID != "" && runID != "<nil>" {
		var ex swfExec
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindSWFExec, dom+"|"+runID, &ex); ok {
			return &ex
		}
	}
	if wfID != "" && wfID != "<nil>" {
		all, _ := ListTyped[swfExec](ctx, s.store, sid, acct, reg, kindSWFExec)
		for i := range all {
			if all[i].Domain == dom && all[i].WorkflowId == wfID {
				return &all[i]
			}
		}
	}
	return nil
}
