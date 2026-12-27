package arena

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
)

func TestAPIHandlerSubstitutesRunnerVarsIntoCheckParams(t *testing.T) {
	fake := dockerctl.NewFakeClient()
	sm := newTestSessionManager(t, fake)

	var seenKeyID string
	runner := &Runner{
		Exec: func(context.Context, ActionStep) (map[string]any, error) {
			return map[string]any{"KeyId": "key-live-123"}, nil
		},
		Deps: CheckDeps{
			AssertKMS: func(_ context.Context, spec CheckSpec) (bool, string) {
				seenKeyID, _ = spec.Params["key_id"].(string)
				return seenKeyID == "key-live-123", seenKeyID
			},
		},
	}
	scens := []ScenarioEnvelope{{
		ID:      "scen-vars",
		Regions: []string{"us-east-1"},
		SetupSteps: []ActionStep{{
			ID:     "mk",
			Type:   "aws.call",
			Save:   map[string]string{"key_id": "KeyId"},
			Params: map[string]any{},
		}},
		Checks: []CheckSpec{{
			ID:     "c1",
			Label:  "kms roundtrip",
			Type:   "kms_crypto_assert",
			Params: map[string]any{"key_id": "{{key_id}}"},
		}},
	}}

	h := NewAPIHandler(sm, scens, runner)
	startReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/arena/sessions", strings.NewReader(`{"scenario_id":"scen-vars"}`))
	startReq.Header.Set("Content-Type", "application/json")
	startRec := httptest.NewRecorder()
	h.ServeHTTP(startRec, startReq)
	if startRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d: %s", startRec.Code, startRec.Body.String())
	}

	chkReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/arena/sessions/current/check", nil)
	chkRec := httptest.NewRecorder()
	h.ServeHTTP(chkRec, chkReq)
	if chkRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", chkRec.Code, chkRec.Body.String())
	}
	if seenKeyID != "key-live-123" {
		t.Fatalf("expected substituted key_id=key-live-123, got %q", seenKeyID)
	}
}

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
