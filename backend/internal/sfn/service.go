package sfn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type LambdaInvokerSync func(ctx context.Context, sid, acct, reg, fnName string, payload []byte) ([]byte, error)
type AccountCallerProvider func(ctx context.Context, sid, acct string) (*sts.CallerIdentity, error)

type taskCallbackResult struct {
	output any
	err    error
}

// Service implements Go-authoritative AWS Step Functions (AWSStepFunctions.* json-1.0).
type Service struct {
	store               *Store
	gw                  *gateway.Gateway
	stsSvc              *sts.Service
	callerProvider      func(sid string) *sts.CallerIdentity
	assumeAccountCaller AccountCallerProvider
	lambdaInvokerSync   LambdaInvokerSync

	mu         sync.Mutex
	activeExec map[string]context.CancelFunc // executionArn -> cancel
	execBySess map[string]map[string]bool    // sid -> set of executionArn
	taskTokens map[string]chan taskCallbackResult
}

func NewService(d *db.Store, gw *gateway.Gateway, stsSvc *sts.Service, callerProvider func(sid string) *sts.CallerIdentity, assume AccountCallerProvider) *Service {
	return &Service{
		store:               NewStore(d),
		gw:                  gw,
		stsSvc:              stsSvc,
		callerProvider:      callerProvider,
		assumeAccountCaller: assume,
		activeExec:          make(map[string]context.CancelFunc),
		execBySess:          make(map[string]map[string]bool),
		taskTokens:          make(map[string]chan taskCallbackResult),
	}
}

func (s *Service) SetLambdaInvokerSync(fn LambdaInvokerSync) {
	s.lambdaInvokerSync = fn
}

func (s *Service) registerTaskToken(token string) chan taskCallbackResult {
	ch := make(chan taskCallbackResult, 1)
	s.mu.Lock()
	s.taskTokens[token] = ch
	s.mu.Unlock()
	return ch
}

func (s *Service) removeTaskToken(token string) {
	s.mu.Lock()
	delete(s.taskTokens, token)
	s.mu.Unlock()
}

func (s *Service) PauseSession(sid string) {
	s.mu.Lock()
	execs := s.execBySess[sid]
	for arn := range execs {
		if cancel, ok := s.activeExec[arn]; ok {
			cancel()
			delete(s.activeExec, arn)
		}
	}
	delete(s.execBySess, sid)
	s.mu.Unlock()
}

func (s *Service) StopSession(sid string) {
	s.PauseSession(sid)
}

func writeSFNJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.0")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeSFNErr(w http.ResponseWriter, code int, errType, msg string) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.0")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"__type":  errType,
		"message": msg,
	})
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, parsed *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if parsed == nil || caller == nil {
		return false
	}
	ctx := r.Context()
	sid, acct, reg := caller.SessionID, caller.AccountID, parsed.Region
	if reg == "" {
		reg = "us-east-1"
	}

	switch parsed.Operation {
	case "CreateStateMachine":
		var req struct {
			Name       string `json:"name"`
			Definition string `json:"definition"`
			RoleArn    string `json:"roleArn"`
			Type       string `json:"type"`
			Tags       []struct {
				Key   string `json:"key"`
				Value string `json:"value"`
			} `json:"tags"`
		}
		if err := json.Unmarshal(parsed.RawBody, &req); err != nil {
			writeSFNErr(w, http.StatusBadRequest, "ValidationException", err.Error())
			return true
		}
		if req.Name == "" || req.Definition == "" || req.RoleArn == "" {
			writeSFNErr(w, http.StatusBadRequest, "ValidationException", "name, definition, and roleArn are required")
			return true
		}
		if _, err := parseDefinition(req.Definition); err != nil {
			writeSFNErr(w, http.StatusBadRequest, "InvalidDefinition", err.Error())
			return true
		}
		smARN := fmt.Sprintf("arn:aws:states:%s:%s:stateMachine:%s", reg, acct, req.Name)
		if _, err := s.store.GetStateMachine(ctx, sid, smARN); err == nil {
			writeSFNErr(w, http.StatusConflict, "StateMachineAlreadyExists", "State Machine already exists: "+smARN)
			return true
		}
		smType := strings.ToUpper(strings.TrimSpace(req.Type))
		if smType == "" {
			smType = "STANDARD"
		}
		tags := map[string]string{}
		for _, tg := range req.Tags {
			tags[tg.Key] = tg.Value
		}
		now := float64(time.Now().UTC().UnixNano()) / 1e9
		sm := &StateMachine{
			StateMachineArn: smARN,
			Name:            req.Name,
			Status:          "ACTIVE",
			Definition:      req.Definition,
			RoleArn:         req.RoleArn,
			Type:            smType,
			CreationDate:    now,
			Tags:            tags,
			SessionID:       sid,
			AccountID:       acct,
			Region:          reg,
		}
		if err := s.store.PutStateMachine(ctx, sm); err != nil {
			writeSFNErr(w, http.StatusInternalServerError, "InternalError", err.Error())
			return true
		}
		writeSFNJSON(w, http.StatusOK, map[string]any{
			"stateMachineArn": sm.StateMachineArn,
			"creationDate":    sm.CreationDate,
		})
		return true

	case "DescribeStateMachine":
		var req struct {
			StateMachineArn string `json:"stateMachineArn"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		sm, err := s.store.GetStateMachine(ctx, sid, req.StateMachineArn)
		if errors.Is(err, ErrStateMachineNotFound) {
			writeSFNErr(w, http.StatusBadRequest, "StateMachineDoesNotExist", "State Machine does not exist: "+req.StateMachineArn)
			return true
		}
		if err != nil {
			writeSFNErr(w, http.StatusInternalServerError, "InternalError", err.Error())
			return true
		}
		writeSFNJSON(w, http.StatusOK, sm)
		return true

	case "ListStateMachines":
		sms, err := s.store.ListStateMachines(ctx, sid, acct, reg)
		if err != nil {
			writeSFNErr(w, http.StatusInternalServerError, "InternalError", err.Error())
			return true
		}
		out := make([]map[string]any, 0, len(sms))
		for _, sm := range sms {
			out = append(out, map[string]any{
				"stateMachineArn": sm.StateMachineArn,
				"name":            sm.Name,
				"type":            sm.Type,
				"creationDate":    sm.CreationDate,
			})
		}
		writeSFNJSON(w, http.StatusOK, map[string]any{"stateMachines": out})
		return true

	case "UpdateStateMachine":
		var req struct {
			StateMachineArn string `json:"stateMachineArn"`
			Definition      string `json:"definition"`
			RoleArn         string `json:"roleArn"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		sm, err := s.store.GetStateMachine(ctx, sid, req.StateMachineArn)
		if errors.Is(err, ErrStateMachineNotFound) {
			writeSFNErr(w, http.StatusBadRequest, "StateMachineDoesNotExist", "State Machine does not exist")
			return true
		}
		if req.Definition != "" {
			if _, err := parseDefinition(req.Definition); err != nil {
				writeSFNErr(w, http.StatusBadRequest, "InvalidDefinition", err.Error())
				return true
			}
			sm.Definition = req.Definition
		}
		if req.RoleArn != "" {
			sm.RoleArn = req.RoleArn
		}
		if err := s.store.PutStateMachine(ctx, sm); err != nil {
			writeSFNErr(w, http.StatusInternalServerError, "InternalError", err.Error())
			return true
		}
		writeSFNJSON(w, http.StatusOK, map[string]any{"updateDate": float64(time.Now().UTC().UnixNano()) / 1e9})
		return true

	case "DeleteStateMachine":
		var req struct {
			StateMachineArn string `json:"stateMachineArn"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		_ = s.store.DeleteStateMachine(ctx, sid, req.StateMachineArn)
		writeSFNJSON(w, http.StatusOK, map[string]any{})
		return true

	case "StartExecution":
		var req struct {
			StateMachineArn string `json:"stateMachineArn"`
			Name            string `json:"name"`
			Input           string `json:"input"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		ex, err := s.startExecutionInternal(ctx, sid, acct, reg, req.StateMachineArn, req.Name, req.Input, false)
		if errors.Is(err, ErrStateMachineNotFound) {
			writeSFNErr(w, http.StatusBadRequest, "StateMachineDoesNotExist", "State Machine does not exist: "+req.StateMachineArn)
			return true
		}
		if err != nil {
			writeSFNErr(w, http.StatusBadRequest, "InvalidExecutionInput", err.Error())
			return true
		}
		writeSFNJSON(w, http.StatusOK, map[string]any{
			"executionArn": ex.ExecutionArn,
			"startDate":    ex.StartDate,
		})
		return true

	case "StartSyncExecution":
		var req struct {
			StateMachineArn string `json:"stateMachineArn"`
			Name            string `json:"name"`
			Input           string `json:"input"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		ex, err := s.startExecutionInternal(ctx, sid, acct, reg, req.StateMachineArn, req.Name, req.Input, true)
		if errors.Is(err, ErrStateMachineNotFound) {
			writeSFNErr(w, http.StatusBadRequest, "StateMachineDoesNotExist", "State Machine does not exist")
			return true
		}
		if err != nil {
			writeSFNErr(w, http.StatusBadRequest, "InvalidExecutionInput", err.Error())
			return true
		}
		writeSFNJSON(w, http.StatusOK, ex)
		return true

	case "DescribeExecution":
		var req struct {
			ExecutionArn string `json:"executionArn"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		ex, err := s.store.GetExecution(ctx, sid, req.ExecutionArn)
		if errors.Is(err, ErrExecutionNotFound) {
			writeSFNErr(w, http.StatusBadRequest, "ExecutionDoesNotExist", "Execution does not exist: "+req.ExecutionArn)
			return true
		}
		if err != nil {
			writeSFNErr(w, http.StatusInternalServerError, "InternalError", err.Error())
			return true
		}
		writeSFNJSON(w, http.StatusOK, ex)
		return true

	case "ListExecutions":
		var req struct {
			StateMachineArn string `json:"stateMachineArn"`
			StatusFilter    string `json:"statusFilter"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		exs, err := s.store.ListExecutions(ctx, sid, req.StateMachineArn, req.StatusFilter)
		if err != nil {
			writeSFNErr(w, http.StatusInternalServerError, "InternalError", err.Error())
			return true
		}
		out := make([]map[string]any, 0, len(exs))
		for _, ex := range exs {
			m := map[string]any{
				"executionArn":    ex.ExecutionArn,
				"stateMachineArn": ex.StateMachineArn,
				"name":            ex.Name,
				"status":          ex.Status,
				"startDate":       ex.StartDate,
			}
			if ex.StopDate > 0 {
				m["stopDate"] = ex.StopDate
			}
			out = append(out, m)
		}
		writeSFNJSON(w, http.StatusOK, map[string]any{"executions": out})
		return true

	case "StopExecution":
		var req struct {
			ExecutionArn string `json:"executionArn"`
			Error        string `json:"error"`
			Cause        string `json:"cause"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		s.mu.Lock()
		if cancel, ok := s.activeExec[req.ExecutionArn]; ok {
			cancel()
			delete(s.activeExec, req.ExecutionArn)
		}
		s.mu.Unlock()
		now := float64(time.Now().UTC().UnixNano()) / 1e9
		if ex, err := s.store.GetExecution(ctx, sid, req.ExecutionArn); err == nil && ex.Status == "RUNNING" {
			ex.Status = "ABORTED"
			ex.StopDate = now
			ex.Error = req.Error
			ex.Cause = req.Cause
			_ = s.store.PutExecution(ctx, ex)
		}
		writeSFNJSON(w, http.StatusOK, map[string]any{"stopDate": now})
		return true

	case "GetExecutionHistory":
		var req struct {
			ExecutionArn string `json:"executionArn"`
			ReverseOrder bool   `json:"reverseOrder"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		events, err := s.store.GetHistory(ctx, sid, req.ExecutionArn, req.ReverseOrder)
		if err != nil {
			writeSFNErr(w, http.StatusInternalServerError, "InternalError", err.Error())
			return true
		}
		writeSFNJSON(w, http.StatusOK, map[string]any{"events": events})
		return true

	case "SendTaskSuccess":
		var req struct {
			TaskToken string `json:"taskToken"`
			Output    string `json:"output"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		var outObj any = req.Output
		var parsedOut any
		if json.Unmarshal([]byte(req.Output), &parsedOut) == nil {
			outObj = parsedOut
		}
		s.mu.Lock()
		ch, ok := s.taskTokens[req.TaskToken]
		s.mu.Unlock()
		if !ok {
			writeSFNErr(w, http.StatusBadRequest, "InvalidToken", "Task token not found or expired")
			return true
		}
		select {
		case ch <- taskCallbackResult{output: outObj}:
		default:
		}
		writeSFNJSON(w, http.StatusOK, map[string]any{})
		return true

	case "SendTaskFailure":
		var req struct {
			TaskToken string `json:"taskToken"`
			Error     string `json:"error"`
			Cause     string `json:"cause"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		s.mu.Lock()
		ch, ok := s.taskTokens[req.TaskToken]
		s.mu.Unlock()
		if !ok {
			writeSFNErr(w, http.StatusBadRequest, "InvalidToken", "Task token not found or expired")
			return true
		}
		errCode := req.Error
		if errCode == "" {
			errCode = "States.TaskFailed"
		}
		select {
		case ch <- taskCallbackResult{err: &aslError{Code: errCode, Cause: req.Cause}}:
		default:
		}
		writeSFNJSON(w, http.StatusOK, map[string]any{})
		return true

	case "SendTaskHeartbeat":
		var req struct {
			TaskToken string `json:"taskToken"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		s.mu.Lock()
		_, ok := s.taskTokens[req.TaskToken]
		s.mu.Unlock()
		if !ok {
			writeSFNErr(w, http.StatusBadRequest, "InvalidToken", "Task token not found")
			return true
		}
		writeSFNJSON(w, http.StatusOK, map[string]any{})
		return true

	case "TagResource":
		var req struct {
			ResourceArn string `json:"resourceArn"`
			Tags        []struct {
				Key   string `json:"key"`
				Value string `json:"value"`
			} `json:"tags"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		sm, err := s.store.GetStateMachine(ctx, sid, req.ResourceArn)
		if err != nil {
			writeSFNErr(w, http.StatusBadRequest, "ResourceNotFound", "Resource not found")
			return true
		}
		if sm.Tags == nil {
			sm.Tags = map[string]string{}
		}
		for _, tg := range req.Tags {
			sm.Tags[tg.Key] = tg.Value
		}
		_ = s.store.PutStateMachine(ctx, sm)
		writeSFNJSON(w, http.StatusOK, map[string]any{})
		return true

	case "UntagResource":
		var req struct {
			ResourceArn string   `json:"resourceArn"`
			TagKeys     []string `json:"tagKeys"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		sm, err := s.store.GetStateMachine(ctx, sid, req.ResourceArn)
		if err != nil {
			writeSFNErr(w, http.StatusBadRequest, "ResourceNotFound", "Resource not found")
			return true
		}
		for _, k := range req.TagKeys {
			delete(sm.Tags, k)
		}
		_ = s.store.PutStateMachine(ctx, sm)
		writeSFNJSON(w, http.StatusOK, map[string]any{})
		return true

	case "ListTagsForResource":
		var req struct {
			ResourceArn string `json:"resourceArn"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		sm, err := s.store.GetStateMachine(ctx, sid, req.ResourceArn)
		if err != nil {
			writeSFNErr(w, http.StatusBadRequest, "ResourceNotFound", "Resource not found")
			return true
		}
		tags := make([]map[string]string, 0, len(sm.Tags))
		for k, v := range sm.Tags {
			tags = append(tags, map[string]string{"key": k, "value": v})
		}
		writeSFNJSON(w, http.StatusOK, map[string]any{"tags": tags})
		return true
	}
	return false
}

func (s *Service) startExecutionInternal(ctx context.Context, sid, acct, reg, smARN, name, inputStr string, syncMode bool) (*Execution, error) {
	sm, err := s.store.GetStateMachine(ctx, sid, smARN)
	if err != nil {
		return nil, err
	}
	def, err := parseDefinition(sm.Definition)
	if err != nil {
		return nil, err
	}
	if name == "" {
		name = randomUUID()
	}
	if strings.TrimSpace(inputStr) == "" {
		inputStr = "{}"
	}
	var inputObj any
	if err := json.Unmarshal([]byte(inputStr), &inputObj); err != nil {
		return nil, fmt.Errorf("input must be valid JSON: %w", err)
	}
	execARN := fmt.Sprintf("arn:aws:states:%s:%s:execution:%s:%s", reg, acct, sm.Name, name)
	now := float64(time.Now().UTC().UnixNano()) / 1e9
	ex := &Execution{
		ExecutionArn:    execARN,
		StateMachineArn: smARN,
		Name:            name,
		Status:          "RUNNING",
		StartDate:       now,
		Input:           inputStr,
		SessionID:       sid,
		AccountID:       acct,
		Region:          reg,
	}
	if err := s.store.PutExecution(ctx, ex); err != nil {
		return nil, err
	}

	runCtx, cancel := context.WithCancel(context.Background())
	if syncMode {
		runCtx, cancel = context.WithTimeout(ctx, 5*time.Minute)
	}
	s.mu.Lock()
	s.activeExec[execARN] = cancel
	if s.execBySess[sid] == nil {
		s.execBySess[sid] = map[string]bool{}
	}
	s.execBySess[sid][execARN] = true
	s.mu.Unlock()

	ec := &execContext{
		execARN:   execARN,
		execName:  name,
		execInput: inputObj,
		sm:        sm,
		runTask:   s.runTask,
	}
	ec.record = func(evType, detailsKey string, details map[string]any, prevID int64) int64 {
		id := ec.eventSeq.Add(1)
		_ = s.store.AppendHistory(context.Background(), sid, execARN, HistoryEvent{
			ID:              id,
			Type:            evType,
			Timestamp:       float64(time.Now().UTC().UnixNano()) / 1e9,
			PreviousEventID: prevID,
			DetailsKey:      detailsKey,
			Details:         details,
		})
		return id
	}

	execute := func() {
		defer func() {
			cancel()
			s.mu.Lock()
			delete(s.activeExec, execARN)
			if m := s.execBySess[sid]; m != nil {
				delete(m, execARN)
			}
			s.mu.Unlock()
		}()
		startID := ec.record("ExecutionStarted", "executionStartedEventDetails", map[string]any{
			"input":   inputStr,
			"roleArn": sm.RoleArn,
		}, 0)
		out, prevID, runErr := ec.runDef(runCtx, def, inputObj, startID, 0, nil, false)
		stopTS := float64(time.Now().UTC().UnixNano()) / 1e9
		ex.StopDate = stopTS
		if runErr != nil {
			ae := asASLError(runErr)
			if ae.Code == "States.Aborted" {
				ex.Status = "ABORTED"
				ec.record("ExecutionAborted", "executionAbortedEventDetails", map[string]any{"error": ae.Code, "cause": ae.Cause}, prevID)
			} else if ae.Code == "States.Timeout" {
				ex.Status = "TIMED_OUT"
				ex.Error = ae.Code
				ex.Cause = ae.Cause
				ec.record("ExecutionTimedOut", "executionTimedOutEventDetails", map[string]any{"error": ae.Code, "cause": ae.Cause}, prevID)
			} else {
				ex.Status = "FAILED"
				ex.Error = ae.Code
				ex.Cause = ae.Cause
				ec.record("ExecutionFailed", "executionFailedEventDetails", map[string]any{"error": ae.Code, "cause": ae.Cause}, prevID)
			}
		} else {
			ex.Status = "SUCCEEDED"
			ex.Output = mustJSONString(out)
			ec.record("ExecutionSucceeded", "executionSucceededEventDetails", map[string]any{"output": ex.Output}, prevID)
		}
		_ = s.store.PutExecution(context.Background(), ex)
	}

	if syncMode {
		execute()
		return ex, nil
	}
	go execute()
	return ex, nil
}
