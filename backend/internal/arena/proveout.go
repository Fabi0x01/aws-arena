package arena

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/registry"
)

type ProveOutReport struct {
	ScenarioID       string        `json:"scenario_id"`
	ValidStatic      bool          `json:"valid_static"`
	ValidationErrors []string      `json:"validation_errors,omitempty"`
	SetupOK          bool          `json:"setup_ok"`
	BrokenVerified   bool          `json:"broken_verified"`
	SolutionOK       bool          `json:"solution_ok"`
	FixedVerified    bool          `json:"fixed_verified"`
	Passed           bool          `json:"passed"`
	InitialChecks    []CheckResult `json:"initial_checks,omitempty"`
	FinalChecks      []CheckResult `json:"final_checks,omitempty"`
	Error            string        `json:"error,omitempty"`
	DurationMS       int64         `json:"duration_ms"`
}

var proveOutMu sync.Mutex

func allChecksPassed(results []CheckResult) bool {
	if len(results) == 0 {
		return false
	}
	for _, r := range results {
		if r.Status != "PASS" {
			return false
		}
	}
	return true
}

func substituteCheckSpecs(checks []CheckSpec, vars map[string]string) []CheckSpec {
	out := make([]CheckSpec, len(checks))
	for i, c := range checks {
		c.Params = substituteMap(c.Params, vars)
		out[i] = c
	}
	return out
}

func parseCLIEnvCreds(cliEnv string) (ak, sk string) {
	for _, tok := range strings.Fields(cliEnv) {
		if v, ok := strings.CutPrefix(tok, "AWS_ACCESS_KEY_ID="); ok {
			ak = strings.Trim(v, `"'`)
		}
		if v, ok := strings.CutPrefix(tok, "AWS_SECRET_ACCESS_KEY="); ok {
			sk = strings.Trim(v, `"'`)
		}
	}
	return ak, sk
}

// ProveOutScenario runs the full 5-stage Live Prove-Out lifecycle:
// Static Validation -> Setup -> Broken State (FAIL) -> Solution -> Fixed State (PASS).
func ProveOutScenario(ctx context.Context, sm *SessionManager, runner *Runner, reg *registry.Registry, env ScenarioEnvelope) (rep ProveOutReport) {
	start := time.Now()
	NormalizeScenarioDefaults(&env, env.Source)
	rep = ProveOutReport{ScenarioID: env.ID}
	defer func() {
		rep.DurationMS = time.Since(start).Milliseconds()
	}()

	errs := ValidateScenarioEnvelope(env, reg)
	if len(errs) > 0 {
		rep.ValidationErrors = errs
		rep.Error = strings.Join(errs, "; ")
		return rep
	}
	rep.ValidStatic = true

	if sm == nil || runner == nil || runner.Exec == nil {
		rep.Error = "prove-out runtime unavailable"
		return rep
	}
	if !proveOutMu.TryLock() {
		rep.Error = ErrSessionActive.Error()
		return rep
	}
	defer proveOutMu.Unlock()

	if sm.Active() != nil {
		rep.Error = ErrSessionActive.Error()
		return rep
	}

	sess, err := sm.StartSession(ctx, StartSessionRequest{
		ScenarioID:           "proveout:" + env.ID,
		Regions:              env.Regions,
		AirGapped:            env.AirGapped,
		StartingPrincipalARN: env.StartingPrincipal,
		Replace:              false,
	})
	if err != nil {
		rep.Error = err.Error()
		return rep
	}
	defer func() {
		_ = sm.StopSession(context.Background())
		runner.SetVars(nil)
	}()

	cliEnv := ""
	if runner.OnSessionStarted != nil {
		cliEnv = runner.OnSessionStarted(sess)
	}

	var vars map[string]string
	if env.SetupDriver == "terraform" {
		ak, sk := parseCLIEnvCreds(cliEnv)
		vars, err = RunTerraformSetup(ctx, env.TerraformHCL, sess.GatewayURL, env.Regions[0], ak, sk)
	} else {
		vars, err = RunSteps(ctx, env.SetupSteps, runner.Exec)
	}
	if err != nil {
		rep.Error = "setup failed: " + err.Error()
		return rep
	}
	rep.SetupOK = true
	runner.SetVars(vars)

	// Stage 3: verify broken starting state fails at least one check.
	rep.InitialChecks = EvaluateChecks(ctx, substituteCheckSpecs(env.Checks, vars), runner.Deps)
	if allChecksPassed(rep.InitialChecks) {
		rep.Error = "broken starting state already passes all checks"
		return rep
	}
	rep.BrokenVerified = true

	// Stage 4: run solution steps with accumulated vars.
	solVars, err := RunStepsWithVars(ctx, env.SolutionSteps, vars, runner.Exec)
	if err != nil {
		rep.Error = "solution failed: " + err.Error()
		return rep
	}
	rep.SolutionOK = true
	runner.SetVars(solVars)

	// Stage 5: verify fixed state passes all checks.
	rep.FinalChecks = EvaluateChecks(ctx, substituteCheckSpecs(env.Checks, solVars), runner.Deps)
	if !allChecksPassed(rep.FinalChecks) {
		rep.Error = "fixed state did not pass all checks"
		return rep
	}
	rep.FixedVerified = true
	rep.Passed = true
	return rep
}
