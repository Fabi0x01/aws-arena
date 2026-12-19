package arena

import (
	"context"
	"os"
	"path/filepath"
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
}
