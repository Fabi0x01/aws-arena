package sfn

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	mrand "math/rand"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type aslError struct {
	Code  string
	Cause string
}

func (e *aslError) Error() string { return e.Code + ": " + e.Cause }

type aslDefinition struct {
	Comment        string              `json:"Comment"`
	StartAt        string              `json:"StartAt"`
	TimeoutSeconds int                 `json:"TimeoutSeconds"`
	States         map[string]aslState `json:"States"`
}

type aslState struct {
	Type           string           `json:"Type"`
	Comment        string           `json:"Comment"`
	Resource       string           `json:"Resource"`
	Next           string           `json:"Next"`
	End            bool             `json:"End"`
	Default        string           `json:"Default"`
	InputPath      *string          `json:"InputPath"`
	OutputPath     *string          `json:"OutputPath"`
	ResultPath     *string          `json:"ResultPath"`
	Result         any              `json:"Result"`
	Parameters     map[string]any   `json:"Parameters"`
	ResultSelector map[string]any   `json:"ResultSelector"`
	Choices        []aslChoiceRule  `json:"Choices"`
	Seconds        *int             `json:"Seconds"`
	SecondsPath    string           `json:"SecondsPath"`
	Timestamp      string           `json:"Timestamp"`
	TimestampPath  string           `json:"TimestampPath"`
	Branches       []aslDefinition  `json:"Branches"`
	ItemsPath      string           `json:"ItemsPath"`
	ItemSelector   map[string]any   `json:"ItemSelector"`
	ItemProcessor  *aslDefinition   `json:"ItemProcessor"`
	Iterator       *aslDefinition   `json:"Iterator"`
	MaxConcurrency int              `json:"MaxConcurrency"`
	Error          string           `json:"Error"`
	ErrorPath      string           `json:"ErrorPath"`
	Cause          string           `json:"Cause"`
	CausePath      string           `json:"CausePath"`
	TimeoutSeconds int              `json:"TimeoutSeconds"`
	Retry          []aslRetryRule   `json:"Retry"`
	Catch          []aslCatchRule   `json:"Catch"`
}

type aslRetryRule struct {
	ErrorEquals     []string `json:"ErrorEquals"`
	IntervalSeconds float64  `json:"IntervalSeconds"`
	MaxAttempts     *int     `json:"MaxAttempts"`
	BackoffRate     float64  `json:"BackoffRate"`
}

type aslCatchRule struct {
	ErrorEquals []string `json:"ErrorEquals"`
	ResultPath  *string  `json:"ResultPath"`
	Next        string   `json:"Next"`
}

type aslChoiceRule struct {
	Variable                string          `json:"Variable"`
	Next                    string          `json:"Next"`
	And                     []aslChoiceRule `json:"And"`
	Or                      []aslChoiceRule `json:"Or"`
	Not                     *aslChoiceRule  `json:"Not"`
	StringEquals            *string         `json:"StringEquals"`
	StringEqualsPath        *string         `json:"StringEqualsPath"`
	StringLessThan          *string         `json:"StringLessThan"`
	StringGreaterThan       *string         `json:"StringGreaterThan"`
	StringLessThanEquals    *string         `json:"StringLessThanEquals"`
	StringGreaterThanEquals *string         `json:"StringGreaterThanEquals"`
	StringMatches           *string         `json:"StringMatches"`
	NumericEquals           *float64        `json:"NumericEquals"`
	NumericEqualsPath       *string         `json:"NumericEqualsPath"`
	NumericLessThan         *float64        `json:"NumericLessThan"`
	NumericGreaterThan      *float64        `json:"NumericGreaterThan"`
	NumericLessThanEquals   *float64        `json:"NumericLessThanEquals"`
	NumericGreaterThanEquals *float64       `json:"NumericGreaterThanEquals"`
	BooleanEquals           *bool           `json:"BooleanEquals"`
	BooleanEqualsPath       *string         `json:"BooleanEqualsPath"`
	TimestampEquals         *string         `json:"TimestampEquals"`
	TimestampLessThan       *string         `json:"TimestampLessThan"`
	TimestampGreaterThan    *string         `json:"TimestampGreaterThan"`
	IsPresent               *bool           `json:"IsPresent"`
	IsNull                  *bool           `json:"IsNull"`
	IsString                *bool           `json:"IsString"`
	IsNumeric               *bool           `json:"IsNumeric"`
	IsBoolean               *bool           `json:"IsBoolean"`
	IsTimestamp             *bool           `json:"IsTimestamp"`
}

type execContext struct {
	execARN   string
	execName  string
	execInput any
	sm        *StateMachine
	eventSeq  atomic.Int64
	record    func(evType, detailsKey string, details map[string]any, prevID int64) int64
	runTask   func(ctx context.Context, sm *StateMachine, resource string, input any, taskToken string) (any, error)
}

func (ec *execContext) baseCtxObj(stateName, taskToken string, mapIdx int, mapVal any, hasMap bool) map[string]any {
	obj := map[string]any{
		"Execution": map[string]any{
			"Id":    ec.execARN,
			"Name":  ec.execName,
			"Input": ec.execInput,
		},
		"State": map[string]any{
			"Name": stateName,
		},
		"StateMachine": map[string]any{
			"Id":   ec.sm.StateMachineArn,
			"Name": ec.sm.Name,
		},
	}
	if taskToken != "" {
		obj["Task"] = map[string]any{"Token": taskToken}
	}
	if hasMap {
		obj["Map"] = map[string]any{"Item": map[string]any{"Index": mapIdx, "Value": mapVal}}
	}
	return obj
}

func parseDefinition(raw string) (*aslDefinition, error) {
	var def aslDefinition
	if err := json.Unmarshal([]byte(raw), &def); err != nil {
		return nil, fmt.Errorf("invalid ASL JSON: %w", err)
	}
	if def.StartAt == "" {
		return nil, errors.New("ASL definition missing StartAt")
	}
	if _, ok := def.States[def.StartAt]; !ok {
		return nil, fmt.Errorf("StartAt state %q not found", def.StartAt)
	}
	return &def, nil
}

func (ec *execContext) runDef(ctx context.Context, def *aslDefinition, input any, parentEvID int64, mapIdx int, mapVal any, hasMap bool) (any, int64, error) {
	if def.TimeoutSeconds > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(def.TimeoutSeconds)*time.Second)
		defer cancel()
	}
	curName := def.StartAt
	curData := cloneJSON(input)
	prevID := parentEvID

	for steps := 0; steps < 500; steps++ {
		if err := ctx.Err(); err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return nil, prevID, &aslError{Code: "States.Timeout", Cause: err.Error()}
			}
			return nil, prevID, &aslError{Code: "States.Aborted", Cause: err.Error()}
		}
		st, ok := def.States[curName]
		if !ok {
			return nil, prevID, &aslError{Code: "States.Runtime", Cause: fmt.Sprintf("state %q not found", curName)}
		}
		ctxObj := ec.baseCtxObj(curName, "", mapIdx, mapVal, hasMap)
		enteredID := ec.record(st.Type+"StateEntered", "stateEnteredEventDetails", map[string]any{
			"name":  curName,
			"input": mustJSONString(curData),
		}, prevID)
		prevID = enteredID

		effInput := applyPath(curData, ctxObj, st.InputPath)
		nextName := st.Next
		isEnd := st.End
		var result any
		var err error

		switch st.Type {
		case "Pass":
			if st.Result != nil {
				result = cloneJSON(st.Result)
			} else if st.Parameters != nil {
				result = evalTemplate(st.Parameters, effInput, ctxObj)
			} else {
				result = cloneJSON(effInput)
			}

		case "Succeed":
			out := applyPath(effInput, ctxObj, st.OutputPath)
			prevID = ec.record("SucceedStateExited", "stateExitedEventDetails", map[string]any{
				"name":   curName,
				"output": mustJSONString(out),
			}, prevID)
			return out, prevID, nil

		case "Fail":
			errCode := st.Error
			if st.ErrorPath != "" {
				if v, ok := evalPath(effInput, ctxObj, st.ErrorPath); ok {
					errCode = fmt.Sprint(v)
				}
			}
			cause := st.Cause
			if st.CausePath != "" {
				if v, ok := evalPath(effInput, ctxObj, st.CausePath); ok {
					cause = fmt.Sprint(v)
				}
			}
			return nil, prevID, &aslError{Code: errCode, Cause: cause}

		case "Choice":
			matched := ""
			for _, rule := range st.Choices {
				if evalChoiceRule(rule, effInput, ctxObj) {
					matched = rule.Next
					break
				}
			}
			if matched == "" {
				matched = st.Default
			}
			if matched == "" {
				return nil, prevID, &aslError{Code: "States.NoChoiceMatched", Cause: "no choice rule matched and no Default defined"}
			}
			prevID = ec.record("ChoiceStateExited", "stateExitedEventDetails", map[string]any{
				"name":   curName,
				"output": mustJSONString(effInput),
			}, prevID)
			curData = effInput
			curName = matched
			continue

		case "Wait":
			if err = ec.doWait(ctx, st, effInput, ctxObj); err != nil {
				return nil, prevID, err
			}
			result = effInput

		case "Task":
			taskInput := effInput
			taskToken := ""
			if strings.HasSuffix(st.Resource, ".waitForTaskToken") {
				taskToken = randomToken()
				ctxObj = ec.baseCtxObj(curName, taskToken, mapIdx, mapVal, hasMap)
			}
			if st.Parameters != nil {
				taskInput = evalTemplate(st.Parameters, effInput, ctxObj)
			}
			taskCtx := ctx
			var tcancel context.CancelFunc
			if st.TimeoutSeconds > 0 {
				taskCtx, tcancel = context.WithTimeout(ctx, time.Duration(st.TimeoutSeconds)*time.Second)
			}
			prevID = ec.record("TaskScheduled", "taskScheduledEventDetails", map[string]any{
				"resourceType": "states",
				"resource":     st.Resource,
				"parameters":   mustJSONString(taskInput),
			}, prevID)
			prevID = ec.record("TaskStarted", "taskStartedEventDetails", map[string]any{
				"resourceType": "states",
				"resource":     st.Resource,
			}, prevID)
			result, err = ec.execWithRetry(taskCtx, st.Retry, func() (any, error) {
				return ec.runTask(taskCtx, ec.sm, st.Resource, taskInput, taskToken)
			})
			if tcancel != nil {
				tcancel()
			}
			if err == nil {
				if st.ResultSelector != nil {
					result = evalTemplate(st.ResultSelector, result, ctxObj)
				}
				prevID = ec.record("TaskSucceeded", "taskSucceededEventDetails", map[string]any{
					"resourceType": "states",
					"resource":     st.Resource,
					"output":       mustJSONString(result),
				}, prevID)
			} else {
				ae := asASLError(err)
				prevID = ec.record("TaskFailed", "taskFailedEventDetails", map[string]any{
					"error": ae.Code,
					"cause": ae.Cause,
				}, prevID)
			}

		case "Parallel":
			result, err = ec.execWithRetry(ctx, st.Retry, func() (any, error) {
				return ec.runParallel(ctx, st.Branches, effInput, prevID, mapIdx, mapVal, hasMap)
			})
			if err == nil && st.ResultSelector != nil {
				result = evalTemplate(st.ResultSelector, result, ctxObj)
			}

		case "Map":
			result, err = ec.execWithRetry(ctx, st.Retry, func() (any, error) {
				return ec.runMap(ctx, st, effInput, ctxObj, prevID)
			})
			if err == nil && st.ResultSelector != nil {
				result = evalTemplate(st.ResultSelector, result, ctxObj)
			}

		default:
			return nil, prevID, &aslError{Code: "States.Runtime", Cause: fmt.Sprintf("unsupported state type %q", st.Type)}
		}

		if err != nil {
			ae := asASLError(err)
			if caught := matchCatch(st.Catch, ae.Code); caught != nil {
				errObj := map[string]any{"Error": ae.Code, "Cause": ae.Cause}
				curData = applyResultPath(curData, errObj, caught.ResultPath)
				prevID = ec.record(st.Type+"StateExited", "stateExitedEventDetails", map[string]any{
					"name":   curName,
					"output": mustJSONString(curData),
				}, prevID)
				curName = caught.Next
				continue
			}
			return nil, prevID, ae
		}

		merged := applyResultPath(curData, result, st.ResultPath)
		out := applyPath(merged, ctxObj, st.OutputPath)
		prevID = ec.record(st.Type+"StateExited", "stateExitedEventDetails", map[string]any{
			"name":   curName,
			"output": mustJSONString(out),
		}, prevID)
		curData = out
		if isEnd || nextName == "" {
			return curData, prevID, nil
		}
		curName = nextName
	}
	return nil, prevID, &aslError{Code: "States.Runtime", Cause: "exceeded maximum state transitions (500)"}
}

func (ec *execContext) doWait(ctx context.Context, st aslState, input any, ctxObj map[string]any) error {
	var dur time.Duration
	switch {
	case st.Seconds != nil:
		dur = time.Duration(*st.Seconds) * time.Second
	case st.SecondsPath != "":
		if v, ok := evalPath(input, ctxObj, st.SecondsPath); ok {
			if f, ok := toFloat(v); ok {
				dur = time.Duration(f) * time.Second
			}
		}
	case st.Timestamp != "":
		if t, err := time.Parse(time.RFC3339, st.Timestamp); err == nil {
			dur = time.Until(t)
		}
	case st.TimestampPath != "":
		if v, ok := evalPath(input, ctxObj, st.TimestampPath); ok {
			if s, ok := v.(string); ok {
				if t, err := time.Parse(time.RFC3339, s); err == nil {
					dur = time.Until(t)
				}
			}
		}
	}
	if dur <= 0 {
		return nil
	}
	t := time.NewTimer(dur)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return &aslError{Code: "States.Aborted", Cause: ctx.Err().Error()}
	case <-t.C:
		return nil
	}
}

func (ec *execContext) runParallel(ctx context.Context, branches []aslDefinition, input any, prevID int64, mapIdx int, mapVal any, hasMap bool) (any, error) {
	results := make([]any, len(branches))
	errs := make([]error, len(branches))
	pctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	for i := range branches {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			res, _, err := ec.runDef(pctx, &branches[idx], input, prevID, mapIdx, mapVal, hasMap)
			if err != nil {
				errs[idx] = err
				cancel()
				return
			}
			results[idx] = res
		}(i)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return results, nil
}

func (ec *execContext) runMap(ctx context.Context, st aslState, input any, ctxObj map[string]any, prevID int64) (any, error) {
	subDef := st.ItemProcessor
	if subDef == nil {
		subDef = st.Iterator
	}
	if subDef == nil {
		return nil, &aslError{Code: "States.Runtime", Cause: "Map state missing ItemProcessor/Iterator"}
	}
	var itemsSrc any = input
	if st.ItemsPath != "" {
		var ok bool
		itemsSrc, ok = evalPath(input, ctxObj, st.ItemsPath)
		if !ok {
			itemsSrc = []any{}
		}
	}
	items, ok := itemsSrc.([]any)
	if !ok {
		return nil, &aslError{Code: "States.Runtime", Cause: "Map ItemsPath did not resolve to an array"}
	}
	maxConc := st.MaxConcurrency
	if maxConc <= 0 || maxConc > 16 {
		maxConc = 16
	}
	sem := make(chan struct{}, maxConc)
	results := make([]any, len(items))
	errs := make([]error, len(items))
	mctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	for i, item := range items {
		wg.Add(1)
		go func(idx int, val any) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-mctx.Done():
				errs[idx] = mctx.Err()
				return
			}
			itemInput := val
			if st.ItemSelector != nil {
				itemCtx := ec.baseCtxObj("Map", "", idx, val, true)
				itemInput = evalTemplate(st.ItemSelector, input, itemCtx)
			} else if st.Parameters != nil {
				itemCtx := ec.baseCtxObj("Map", "", idx, val, true)
				itemInput = evalTemplate(st.Parameters, input, itemCtx)
			}
			res, _, err := ec.runDef(mctx, subDef, itemInput, prevID, idx, val, true)
			if err != nil {
				errs[idx] = err
				cancel()
				return
			}
			results[idx] = res
		}(i, item)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return results, nil
}

func (ec *execContext) execWithRetry(ctx context.Context, retries []aslRetryRule, fn func() (any, error)) (any, error) {
	attempts := make([]int, len(retries))
	for {
		res, err := fn()
		if err == nil {
			return res, nil
		}
		ae := asASLError(err)
		if ae.Code == "States.Aborted" {
			return nil, ae
		}
		matched := -1
		for i, r := range retries {
			if matchErrorEquals(r.ErrorEquals, ae.Code) {
				matched = i
				break
			}
		}
		if matched < 0 {
			return nil, ae
		}
		rule := retries[matched]
		maxAtt := 3
		if rule.MaxAttempts != nil {
			maxAtt = *rule.MaxAttempts
		}
		if attempts[matched] >= maxAtt {
			return nil, ae
		}
		interval := rule.IntervalSeconds
		if interval <= 0 {
			interval = 0.05
		}
		backoff := rule.BackoffRate
		if backoff <= 0 {
			backoff = 2.0
		}
		waitSec := interval * math.Pow(backoff, float64(attempts[matched]))
		// Cap retry wait in local simulation to keep executions snappy.
		if waitSec > 2.0 {
			waitSec = 2.0
		}
		attempts[matched]++
		t := time.NewTimer(time.Duration(waitSec * float64(time.Second)))
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, &aslError{Code: "States.Timeout", Cause: ctx.Err().Error()}
		case <-t.C:
		}
	}
}

func matchCatch(catches []aslCatchRule, code string) *aslCatchRule {
	for i := range catches {
		if matchErrorEquals(catches[i].ErrorEquals, code) {
			return &catches[i]
		}
	}
	return nil
}

func matchErrorEquals(patterns []string, code string) bool {
	for _, p := range patterns {
		if p == "States.ALL" || p == code {
			return true
		}
	}
	return false
}

func asASLError(err error) *aslError {
	var ae *aslError
	if errors.As(err, &ae) {
		return ae
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &aslError{Code: "States.Timeout", Cause: err.Error()}
	}
	return &aslError{Code: "States.TaskFailed", Cause: err.Error()}
}

func evalChoiceRule(r aslChoiceRule, data any, ctxObj map[string]any) bool {
	if len(r.And) > 0 {
		for _, sub := range r.And {
			if !evalChoiceRule(sub, data, ctxObj) {
				return false
			}
		}
		return true
	}
	if len(r.Or) > 0 {
		for _, sub := range r.Or {
			if evalChoiceRule(sub, data, ctxObj) {
				return true
			}
		}
		return false
	}
	if r.Not != nil {
		return !evalChoiceRule(*r.Not, data, ctxObj)
	}
	val, exists := evalPath(data, ctxObj, r.Variable)
	if r.IsPresent != nil {
		return exists == *r.IsPresent
	}
	if !exists {
		return false
	}
	if r.IsNull != nil {
		return (val == nil) == *r.IsNull
	}
	if r.IsString != nil {
		_, ok := val.(string)
		return ok == *r.IsString
	}
	if r.IsNumeric != nil {
		_, ok := toFloat(val)
		return ok == *r.IsNumeric
	}
	if r.IsBoolean != nil {
		_, ok := val.(bool)
		return ok == *r.IsBoolean
	}
	if r.IsTimestamp != nil {
		s, ok := val.(string)
		isTS := false
		if ok {
			_, err := time.Parse(time.RFC3339, s)
			isTS = err == nil
		}
		return isTS == *r.IsTimestamp
	}
	if r.StringEquals != nil {
		s, ok := val.(string)
		return ok && s == *r.StringEquals
	}
	if r.StringEqualsPath != nil {
		tv, tok := evalPath(data, ctxObj, *r.StringEqualsPath)
		s1, ok1 := val.(string)
		s2, ok2 := tv.(string)
		return tok && ok1 && ok2 && s1 == s2
	}
	if r.StringLessThan != nil {
		s, ok := val.(string)
		return ok && s < *r.StringLessThan
	}
	if r.StringGreaterThan != nil {
		s, ok := val.(string)
		return ok && s > *r.StringGreaterThan
	}
	if r.StringLessThanEquals != nil {
		s, ok := val.(string)
		return ok && s <= *r.StringLessThanEquals
	}
	if r.StringGreaterThanEquals != nil {
		s, ok := val.(string)
		return ok && s >= *r.StringGreaterThanEquals
	}
	if r.StringMatches != nil {
		s, ok := val.(string)
		return ok && matchWildcard(*r.StringMatches, s)
	}
	if r.NumericEquals != nil {
		f, ok := toFloat(val)
		return ok && f == *r.NumericEquals
	}
	if r.NumericEqualsPath != nil {
		tv, tok := evalPath(data, ctxObj, *r.NumericEqualsPath)
		f1, ok1 := toFloat(val)
		f2, ok2 := toFloat(tv)
		return tok && ok1 && ok2 && f1 == f2
	}
	if r.NumericLessThan != nil {
		f, ok := toFloat(val)
		return ok && f < *r.NumericLessThan
	}
	if r.NumericGreaterThan != nil {
		f, ok := toFloat(val)
		return ok && f > *r.NumericGreaterThan
	}
	if r.NumericLessThanEquals != nil {
		f, ok := toFloat(val)
		return ok && f <= *r.NumericLessThanEquals
	}
	if r.NumericGreaterThanEquals != nil {
		f, ok := toFloat(val)
		return ok && f >= *r.NumericGreaterThanEquals
	}
	if r.BooleanEquals != nil {
		b, ok := val.(bool)
		return ok && b == *r.BooleanEquals
	}
	if r.BooleanEqualsPath != nil {
		tv, tok := evalPath(data, ctxObj, *r.BooleanEqualsPath)
		b1, ok1 := val.(bool)
		b2, ok2 := tv.(bool)
		return tok && ok1 && ok2 && b1 == b2
	}
	if r.TimestampEquals != nil || r.TimestampLessThan != nil || r.TimestampGreaterThan != nil {
		s, ok := val.(string)
		if !ok {
			return false
		}
		t1, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return false
		}
		if r.TimestampEquals != nil {
			t2, err := time.Parse(time.RFC3339, *r.TimestampEquals)
			return err == nil && t1.Equal(t2)
		}
		if r.TimestampLessThan != nil {
			t2, err := time.Parse(time.RFC3339, *r.TimestampLessThan)
			return err == nil && t1.Before(t2)
		}
		t2, err := time.Parse(time.RFC3339, *r.TimestampGreaterThan)
		return err == nil && t1.After(t2)
	}
	return false
}

func matchWildcard(pattern, s string) bool {
	reStr := "^" + regexp.QuoteMeta(pattern) + "$"
	reStr = strings.ReplaceAll(reStr, `\*`, ".*")
	matched, _ := regexp.MatchString(reStr, s)
	return matched
}

func evalPath(data any, ctxObj map[string]any, path string) (any, bool) {
	path = strings.TrimSpace(path)
	if path == "" || path == "$" {
		return data, true
	}
	var cur any
	var rest string
	if strings.HasPrefix(path, "$$") {
		cur = ctxObj
		if path == "$$" {
			return cur, true
		}
		rest = strings.TrimPrefix(path, "$$.")
	} else if strings.HasPrefix(path, "$.") {
		cur = data
		rest = strings.TrimPrefix(path, "$.")
	} else {
		return nil, false
	}
	for _, seg := range strings.Split(rest, ".") {
		if seg == "" {
			continue
		}
		if i := strings.IndexByte(seg, '['); i >= 0 && strings.HasSuffix(seg, "]") {
			field := seg[:i]
			idxStr := seg[i+1 : len(seg)-1]
			if field != "" {
				m, ok := cur.(map[string]any)
				if !ok {
					return nil, false
				}
				var exists bool
				cur, exists = m[field]
				if !exists {
					return nil, false
				}
			}
			arr, ok := cur.([]any)
			if !ok {
				return nil, false
			}
			idx, err := strconv.Atoi(idxStr)
			if err != nil || idx < 0 || idx >= len(arr) {
				return nil, false
			}
			cur = arr[idx]
			continue
		}
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		var exists bool
		cur, exists = m[seg]
		if !exists {
			return nil, false
		}
	}
	return cur, true
}

func applyPath(data any, ctxObj map[string]any, path *string) any {
	if path == nil {
		return cloneJSON(data)
	}
	p := strings.TrimSpace(*path)
	if p == "" {
		return map[string]any{}
	}
	if v, ok := evalPath(data, ctxObj, p); ok {
		return cloneJSON(v)
	}
	return map[string]any{}
}

func applyResultPath(orig, result any, resultPath *string) any {
	if resultPath == nil || strings.TrimSpace(*resultPath) == "$" {
		return cloneJSON(result)
	}
	p := strings.TrimSpace(*resultPath)
	if p == "" {
		return cloneJSON(orig)
	}
	base, ok := cloneJSON(orig).(map[string]any)
	if !ok {
		base = map[string]any{}
	}
	parts := strings.Split(strings.TrimPrefix(p, "$."), ".")
	cur := base
	for i := 0; i < len(parts)-1; i++ {
		next, ok := cur[parts[i]].(map[string]any)
		if !ok {
			next = map[string]any{}
			cur[parts[i]] = next
		}
		cur = next
	}
	cur[parts[len(parts)-1]] = cloneJSON(result)
	return base
}

func evalTemplate(tpl map[string]any, data any, ctxObj map[string]any) any {
	out := make(map[string]any, len(tpl))
	for k, v := range tpl {
		if strings.HasSuffix(k, ".$") {
			rk := strings.TrimSuffix(k, ".$")
			if expr, ok := v.(string); ok {
				if strings.HasPrefix(expr, "States.") {
					out[rk] = evalIntrinsic(expr, data, ctxObj)
				} else if val, ok := evalPath(data, ctxObj, expr); ok {
					out[rk] = cloneJSON(val)
				} else {
					out[rk] = nil
				}
			} else {
				out[rk] = cloneJSON(v)
			}
			continue
		}
		switch tv := v.(type) {
		case map[string]any:
			out[k] = evalTemplate(tv, data, ctxObj)
		case []any:
			arr := make([]any, len(tv))
			for i, elem := range tv {
				if em, ok := elem.(map[string]any); ok {
					arr[i] = evalTemplate(em, data, ctxObj)
				} else {
					arr[i] = cloneJSON(elem)
				}
			}
			out[k] = arr
		default:
			out[k] = cloneJSON(v)
		}
	}
	return out
}

func evalIntrinsic(expr string, data any, ctxObj map[string]any) any {
	openIdx := strings.IndexByte(expr, '(')
	closeIdx := strings.LastIndexByte(expr, ')')
	if openIdx <= 0 || closeIdx <= openIdx {
		return expr
	}
	fn := strings.TrimSpace(expr[:openIdx])
	argsRaw := splitIntrinsicArgs(expr[openIdx+1 : closeIdx])
	args := make([]any, 0, len(argsRaw))
	for _, a := range argsRaw {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		switch {
		case strings.HasPrefix(a, "'") && strings.HasSuffix(a, "'") && len(a) >= 2:
			args = append(args, strings.ReplaceAll(a[1:len(a)-1], `\'`, `'`))
		case strings.HasPrefix(a, "States."):
			args = append(args, evalIntrinsic(a, data, ctxObj))
		case strings.HasPrefix(a, "$"):
			v, _ := evalPath(data, ctxObj, a)
			args = append(args, v)
		case a == "true":
			args = append(args, true)
		case a == "false":
			args = append(args, false)
		case a == "null":
			args = append(args, nil)
		default:
			if f, err := strconv.ParseFloat(a, 64); err == nil {
				args = append(args, f)
			} else {
				args = append(args, a)
			}
		}
	}

	switch fn {
	case "States.Format":
		if len(args) == 0 {
			return ""
		}
		tpl := fmt.Sprint(args[0])
		for _, a := range args[1:] {
			tpl = strings.Replace(tpl, "{}", fmt.Sprint(a), 1)
		}
		return tpl
	case "States.JsonToString":
		if len(args) == 0 {
			return ""
		}
		return mustJSONString(args[0])
	case "States.StringToJson":
		if len(args) == 0 {
			return nil
		}
		var out any
		_ = json.Unmarshal([]byte(fmt.Sprint(args[0])), &out)
		return out
	case "States.Array":
		return args
	case "States.ArrayLength":
		if len(args) > 0 {
			if arr, ok := args[0].([]any); ok {
				return float64(len(arr))
			}
		}
		return float64(0)
	case "States.ArrayGetItem":
		if len(args) >= 2 {
			if arr, ok := args[0].([]any); ok {
				if f, ok := toFloat(args[1]); ok && int(f) >= 0 && int(f) < len(arr) {
					return arr[int(f)]
				}
			}
		}
		return nil
	case "States.ArrayContains":
		if len(args) >= 2 {
			if arr, ok := args[0].([]any); ok {
				target := mustJSONString(args[1])
				for _, e := range arr {
					if mustJSONString(e) == target {
						return true
					}
				}
			}
		}
		return false
	case "States.ArrayUnique":
		if len(args) > 0 {
			if arr, ok := args[0].([]any); ok {
				seen := map[string]bool{}
				out := []any{}
				for _, e := range arr {
					k := mustJSONString(e)
					if !seen[k] {
						seen[k] = true
						out = append(out, e)
					}
				}
				return out
			}
		}
		return []any{}
	case "States.ArrayPartition":
		if len(args) >= 2 {
			if arr, ok := args[0].([]any); ok {
				if szF, ok := toFloat(args[1]); ok && int(szF) > 0 {
					sz := int(szF)
					var out []any
					for i := 0; i < len(arr); i += sz {
						end := i + sz
						if end > len(arr) {
							end = len(arr)
						}
						out = append(out, arr[i:end])
					}
					return out
				}
			}
		}
		return []any{}
	case "States.ArrayRange":
		if len(args) >= 3 {
			s, _ := toFloat(args[0])
			e, _ := toFloat(args[1])
			step, _ := toFloat(args[2])
			var out []any
			if step > 0 {
				for i := int(s); i <= int(e); i += int(step) {
					out = append(out, float64(i))
				}
			} else if step < 0 {
				for i := int(s); i >= int(e); i += int(step) {
					out = append(out, float64(i))
				}
			}
			return out
		}
		return []any{}
	case "States.Base64Encode":
		if len(args) > 0 {
			return base64.StdEncoding.EncodeToString([]byte(fmt.Sprint(args[0])))
		}
		return ""
	case "States.Base64Decode":
		if len(args) > 0 {
			if b, err := base64.StdEncoding.DecodeString(fmt.Sprint(args[0])); err == nil {
				return string(b)
			}
		}
		return ""
	case "States.Hash":
		if len(args) >= 2 {
			dataBytes := []byte(fmt.Sprint(args[0]))
			switch strings.ToUpper(fmt.Sprint(args[1])) {
			case "MD5":
				s := md5.Sum(dataBytes)
				return hex.EncodeToString(s[:])
			case "SHA-1":
				s := sha1.Sum(dataBytes)
				return hex.EncodeToString(s[:])
			case "SHA-256":
				s := sha256.Sum256(dataBytes)
				return hex.EncodeToString(s[:])
			case "SHA-512":
				s := sha512.Sum512(dataBytes)
				return hex.EncodeToString(s[:])
			}
		}
		return ""
	case "States.JsonMerge":
		if len(args) >= 2 {
			m1, _ := args[0].(map[string]any)
			m2, _ := args[1].(map[string]any)
			out := map[string]any{}
			for k, v := range m1 {
				out[k] = cloneJSON(v)
			}
			for k, v := range m2 {
				out[k] = cloneJSON(v)
			}
			return out
		}
		return map[string]any{}
	case "States.MathRandom":
		if len(args) >= 2 {
			lo, _ := toFloat(args[0])
			hi, _ := toFloat(args[1])
			if hi > lo {
				return float64(int(lo) + mrand.Intn(int(hi-lo)))
			}
			return lo
		}
		return float64(0)
	case "States.MathAdd":
		if len(args) >= 2 {
			a, _ := toFloat(args[0])
			b, _ := toFloat(args[1])
			return a + b
		}
		return float64(0)
	case "States.StringSplit":
		if len(args) >= 2 {
			parts := strings.Split(fmt.Sprint(args[0]), fmt.Sprint(args[1]))
			out := make([]any, len(parts))
			for i, p := range parts {
				out[i] = p
			}
			return out
		}
		return []any{}
	case "States.UUID":
		return randomUUID()
	}
	return expr
}

func splitIntrinsicArgs(s string) []string {
	var out []string
	depth := 0
	inQuote := false
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\'' && (i == 0 || s[i-1] != '\\') {
			inQuote = !inQuote
		} else if !inQuote {
			if c == '(' {
				depth++
			} else if c == ')' {
				depth--
			} else if c == ',' && depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	out = append(out, s[start:])
	return out
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func cloneJSON(v any) any {
	if v == nil {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	_ = json.Unmarshal(raw, &out)
	return out
}

func mustJSONString(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func randomToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func randomUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
