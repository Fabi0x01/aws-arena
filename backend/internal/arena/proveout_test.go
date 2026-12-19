package arena

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/registry"
)

func loadTestRegistry(t *testing.T, yamlText string) *registry.Registry {
	t.Helper()
	p := filepath.Join(t.TempDir(), "cap.yaml")
	if err := os.WriteFile(p, []byte(yamlText), 0o600); err != nil {
		t.Fatalf("write cap.yaml: %v", err)
	}
	reg, err := registry.Load(p)
	if err != nil {
		t.Fatalf("registry.Load: %v", err)
	}
	return reg
}

func newTestSM(t *testing.T) (*SessionManager, *db.Store) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "arena-m5.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	fake := dockerctl.NewFakeClient()
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("FAKECA")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AKIAEMU\naws_secret_access_key = SECEMU\n")
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := NewSessionManager(d, fake, emu, nil)
	return sm, d
}

func TestProveOutScenarioLifecycle(t *testing.T) {
	sm, _ := newTestSM(t)
	reg := loadTestRegistry(t, `version: 1
services:
  - id: ec2
    display_name: EC2
    protocol: query
    tier: go-authoritative
    operations:
      - { name: CreateVpc, tier: go-authoritative, verified: true, check_types: [aws_resource_assert] }
      - { name: AuthorizeSecurityGroupIngress, tier: go-authoritative, verified: true, check_types: [aws_resource_assert] }
`)
	fixed := false
	runner := &Runner{
		Exec: func(_ context.Context, st ActionStep) (map[string]any, error) {
			if st.Action == "CreateVpc" {
				fixed = false
				return map[string]any{"VpcId": "vpc-123"}, nil
			}
			if st.Action == "AuthorizeSecurityGroupIngress" {
				fixed = true
			}
			return map[string]any{}, nil
		},
		Deps: CheckDeps{
			AssertResource: func(_ context.Context, _ CheckSpec) (bool, string) {
				if fixed {
					return true, "ok"
				}
				return false, "blocked"
			},
		},
	}

	env := ScenarioEnvelope{
		ID:            "test-proveout",
		Title:         "Test ProveOut",
		Domain:        "Networking",
		Difficulty:    "easy",
		Briefing:      "Fix SG",
		SetupSteps:    []ActionStep{{ID: "s1", Type: "aws.call", Service: "ec2", Action: "CreateVpc", Save: map[string]string{"vpc_id": "VpcId"}}},
		SolutionSteps: []ActionStep{{ID: "f1", Type: "aws.call", Service: "ec2", Action: "AuthorizeSecurityGroupIngress"}},
		Checks:        []CheckSpec{{ID: "c1", Label: "SG open", Type: "aws_resource_assert", Params: map[string]any{"kind": "sg", "id": "{{vpc_id}}"}}},
	}
	rep := ProveOutScenario(context.Background(), sm, runner, reg, env)
	if !rep.Passed || !rep.ValidStatic || !rep.SetupOK || !rep.BrokenVerified || !rep.SolutionOK || !rep.FixedVerified {
		t.Fatalf("expected full 5-stage pass, got %+v", rep)
	}
	if sm.Active() != nil {
		t.Fatalf("expected temporary prove-out session cleaned up")
	}

	// Already-passing broken state must fail Prove-Out.
	alreadyPassRunner := &Runner{
		Exec: runner.Exec,
		Deps: CheckDeps{
			AssertResource: func(_ context.Context, _ CheckSpec) (bool, string) { return true, "already ok" },
		},
	}
	rep2 := ProveOutScenario(context.Background(), sm, alreadyPassRunner, reg, env)
	if rep2.Passed || rep2.BrokenVerified {
		t.Fatalf("expected already-passing scenario to fail BrokenVerified, got %+v", rep2)
	}

	// Invalid static envelope rejected without starting session.
	badEnv := env
	badEnv.ID = "BAD ID!"
	rep3 := ProveOutScenario(context.Background(), sm, runner, reg, badEnv)
	if rep3.ValidStatic || rep3.Passed || len(rep3.ValidationErrors) == 0 {
		t.Fatalf("expected invalid static envelope rejected, got %+v", rep3)
	}

	// Active user session returns conflict error.
	if _, err := sm.StartSession(context.Background(), StartSessionRequest{AccountID: "111111111111", Regions: []string{"us-east-1"}}); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	rep4 := ProveOutScenario(context.Background(), sm, runner, reg, env)
	if rep4.Passed || rep4.Error != ErrSessionActive.Error() {
		t.Fatalf("expected ErrSessionActive conflict, got %+v", rep4)
	}

	// StopSessionIfID must not tear down a different active session.
	activeID := sm.Active().ID
	if err := sm.StopSessionIfID(context.Background(), "s-other-id"); err != nil {
		t.Fatalf("StopSessionIfID mismatch err: %v", err)
	}
	if sm.Active() == nil || sm.Active().ID != activeID {
		t.Fatalf("expected active session %s untouched", activeID)
	}
	if err := sm.StopSessionIfID(context.Background(), activeID); err != nil {
		t.Fatalf("StopSessionIfID match err: %v", err)
	}
	if sm.Active() != nil {
		t.Fatalf("expected active session %s stopped", activeID)
	}
}

func TestProveOutCacheAndSaveTrust(t *testing.T) {
	yamlLF := "id: cache-lab\ntitle: Cache Lab\ndomain: Networking\ndifficulty: easy\nbriefing: Fix it\nsetup_steps:\n  - id: s1\n    type: aws.call\n    service: ec2\n    action: CreateVpc\nsolution_steps:\n  - id: f1\n    type: aws.call\n    service: ec2\n    action: AuthorizeSecurityGroupIngress\nchecks:\n  - id: c1\n    label: ok\n    type: aws_resource_assert\n    params: { kind: sg }\n"
	yamlCRLF := "id: cache-lab\r\ntitle: Cache Lab\r\ndomain: Networking\r\ndifficulty: easy\r\nbriefing: Fix it\r\nsetup_steps:\r\n  - id: s1\r\n    type: aws.call\r\n    service: ec2\n    action: CreateVpc\r\nsolution_steps:\r\n  - id: f1\r\n    type: aws.call\r\n    service: ec2\r\n    action: AuthorizeSecurityGroupIngress\r\nchecks:\r\n  - id: c1\r\n    label: ok\r\n    type: aws_resource_assert\r\n    params: { kind: sg }\r\n"

	recordProveOutCache(yamlLF, ProveOutReport{ScenarioID: "cache-lab", Passed: true, DurationMS: 42})
	if got, ok := lookupProveOutCache(yamlCRLF); !ok || !got.Passed {
		t.Fatalf("expected CRLF-normalized cache hit, got ok=%v rep=%+v", ok, got)
	}
	if _, ok := lookupProveOutCache(yamlLF + "# modified\n"); ok {
		t.Fatalf("expected modified YAML to miss prove-out cache")
	}

	sm, d := newTestSM(t)
	cs := NewCustomScenarioStore(d)
	reg := loadTestRegistry(t, `version: 1
services:
  - id: ec2
    display_name: EC2
    protocol: query
    tier: go-authoritative
    operations:
      - { name: CreateVpc, tier: go-authoritative, verified: true, check_types: [aws_resource_assert] }
      - { name: AuthorizeSecurityGroupIngress, tier: go-authoritative, verified: true, check_types: [aws_resource_assert] }
`)
	h := NewAPIHandlerWithOptions(sm, nil, nil, APIOptions{Registry: reg, CustomStore: cs})

	unprovenYAML := strings.ReplaceAll(yamlLF, "cache-lab", "forged-lab")
	body, _ := json.Marshal(map[string]any{
		"yaml_text":       unprovenYAML,
		"source":          "ai-studio",
		"proveout_report": map[string]any{"scenario_id": "forged-lab", "passed": true},
	})
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/arena/studio/scenarios", bytes.NewReader(body)))
	if rr.Code != http.StatusCreated {
		t.Fatalf("save expected 201, got %d: %s", rr.Code, rr.Body.String())
	}
	list, err := cs.List(context.Background())
	if err != nil || len(list) != 1 {
		t.Fatalf("list custom scenarios: len=%d err=%v", len(list), err)
	}
	if list[0].ProveOutStatus == "passed" {
		t.Fatalf("expected tampered client proveout_report ignored, got status=%q", list[0].ProveOutStatus)
	}
}
