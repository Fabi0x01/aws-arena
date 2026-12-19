package arena

import (
	"context"
	"testing"
)

func TestEvaluateChecksCoversAll6M1Primitives(t *testing.T) {
	passDeps := CheckDeps{
		AssertResource: func(context.Context, CheckSpec) (bool, string) { return true, "found vpc-1" },
		SimulateIAM:    func(context.Context, CheckSpec) (bool, string) { return true, "allowed" },
		ProbeVPC:       func(context.Context, CheckSpec) (bool, string) { return true, "http 200" },
		ExecEC2:        func(context.Context, CheckSpec) (bool, string) { return true, "ok" },
		AssertKMS:      func(context.Context, CheckSpec) (bool, string) { return true, "decrypt ok" },
		ResolveDNS:     func(context.Context, CheckSpec) (bool, string) { return true, "10.0.1.25" },
	}
	failDeps := CheckDeps{
		AssertResource: func(context.Context, CheckSpec) (bool, string) { return false, "missing resource" },
		SimulateIAM:    func(context.Context, CheckSpec) (bool, string) { return false, "explicitDeny" },
		ProbeVPC:       func(context.Context, CheckSpec) (bool, string) { return false, "timeout" },
		ExecEC2:        func(context.Context, CheckSpec) (bool, string) { return false, "exit 1" },
		AssertKMS:      func(context.Context, CheckSpec) (bool, string) { return false, "AccessDeniedException" },
		ResolveDNS:     func(context.Context, CheckSpec) (bool, string) { return false, "NXDOMAIN" },
	}

	checks := []CheckSpec{
		{ID: "c1", Label: "res", Type: "aws_resource_assert"},
		{ID: "c2", Label: "iam", Type: "iam_simulate_call"},
		{ID: "c3", Label: "vpc", Type: "vpc_probe"},
		{ID: "c4", Label: "ec2", Type: "ec2_exec_assert"},
		{ID: "c5", Label: "kms", Type: "kms_crypto_assert"},
		{ID: "c6", Label: "dns", Type: "dns_resolve_assert"},
	}

	passRes := EvaluateChecks(context.Background(), checks, passDeps)
	for _, r := range passRes {
		if r.Status != "PASS" || r.Evidence == "" {
			t.Errorf("expected PASS with evidence, got %+v", r)
		}
	}
	failRes := EvaluateChecks(context.Background(), checks, failDeps)
	for _, r := range failRes {
		if r.Status != "FAIL" || r.Evidence == "" {
			t.Errorf("expected FAIL with evidence, got %+v", r)
		}
	}
}
