package arena

import (
	"context"
	"fmt"
	"strings"
	"sync"
)

// ActionExecutor executes a single typed ActionStep and returns output key/value bindings.
type ActionExecutor func(ctx context.Context, step ActionStep) (map[string]any, error)

// RunSteps executes ActionSteps sequentially while substituting {{var}} bindings from prior Save maps.
func RunSteps(ctx context.Context, steps []ActionStep, exec ActionExecutor) (map[string]string, error) {
	return RunStepsWithVars(ctx, steps, nil, exec)
}

// RunStepsWithVars executes ActionSteps starting from an initial variable map.
func RunStepsWithVars(ctx context.Context, steps []ActionStep, initial map[string]string, exec ActionExecutor) (map[string]string, error) {
	vars := make(map[string]string, len(initial))
	for k, v := range initial {
		vars[k] = v
	}
	for _, st := range steps {
		cp := st
		cp.Account = substituteStr(st.Account, vars)
		cp.Params = substituteMap(st.Params, vars)
		cp.TargetInstance = substituteStr(st.TargetInstance, vars)
		if st.Type == "ec2.exec" {
			cp.Command = substituteShellStr(st.Command, vars)
		} else {
			cp.Command = substituteStr(st.Command, vars)
		}

		out, err := exec(ctx, cp)
		if err != nil {
			return vars, fmt.Errorf("step %s failed: %w", st.ID, err)
		}
		for varName, outKey := range st.Save {
			if val, ok := out[outKey]; ok {
				vars[varName] = fmt.Sprint(val)
			}
		}
	}
	return vars, nil
}

func substituteMap(in map[string]any, vars map[string]string) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = substituteAny(v, vars)
	}
	return out
}

func substituteAny(v any, vars map[string]string) any {
	switch x := v.(type) {
	case string:
		return substituteStr(x, vars)
	case map[string]any:
		return substituteMap(x, vars)
	case []any:
		res := make([]any, len(x))
		for i, item := range x {
			res[i] = substituteAny(item, vars)
		}
		return res
	default:
		return v
	}
}

func substituteStr(s string, vars map[string]string) string {
	for k, v := range vars {
		s = strings.ReplaceAll(s, "{{"+k+"}}", v)
	}
	return s
}

func shellSingleQuote(v string) string {
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
}

func substituteShellStr(s string, vars map[string]string) string {
	for k, v := range vars {
		s = strings.ReplaceAll(s, "{{"+k+"}}", shellSingleQuote(v))
	}
	return s
}

// Runner coordinates setup execution and check evaluation for the active Arena session.
type Runner struct {
	Exec             ActionExecutor
	Deps             CheckDeps
	mu               sync.RWMutex
	Vars             map[string]string
	OnSessionStarted func(sess *Session) string
}

func (r *Runner) SetVars(vars map[string]string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := make(map[string]string, len(vars))
	for k, v := range vars {
		cp[k] = v
	}
	r.Vars = cp
}

func (r *Runner) GetVars() map[string]string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	cp := make(map[string]string, len(r.Vars))
	for k, v := range r.Vars {
		cp[k] = v
	}
	return cp
}
