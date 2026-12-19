package arena

import (
	"context"
)

type CheckResult struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Status   string `json:"status"` // PASS | FAIL | ERROR
	Evidence string `json:"evidence"`
}

type CheckFn func(ctx context.Context, spec CheckSpec) (bool, string)

type CheckDeps struct {
	AssertResource CheckFn
	SimulateIAM    CheckFn
	ProbeVPC       CheckFn
	ExecEC2        CheckFn
	InvokeLambda   CheckFn
	AssertKMS      CheckFn
	ResolveDNS     CheckFn
}

func EvaluateChecks(ctx context.Context, checks []CheckSpec, deps CheckDeps) []CheckResult {
	results := make([]CheckResult, 0, len(checks))
	for _, spec := range checks {
		var fn CheckFn
		switch spec.Type {
		case "aws_resource_assert":
			fn = deps.AssertResource
		case "iam_simulate_call":
			fn = deps.SimulateIAM
		case "vpc_probe":
			fn = deps.ProbeVPC
		case "ec2_exec_assert":
			fn = deps.ExecEC2
		case "lambda_invoke_assert":
			fn = deps.InvokeLambda
		case "kms_crypto_assert":
			fn = deps.AssertKMS
		case "dns_resolve_assert":
			fn = deps.ResolveDNS
		}
		if fn == nil {
			results = append(results, CheckResult{
				ID: spec.ID, Label: spec.Label, Status: "ERROR",
				Evidence: "unsupported check type: " + spec.Type,
			})
			continue
		}
		ok, evidence := fn(ctx, spec)
		status := "FAIL"
		if ok {
			status = "PASS"
		}
		results = append(results, CheckResult{
			ID: spec.ID, Label: spec.Label, Status: status, Evidence: evidence,
		})
	}
	return results
}
