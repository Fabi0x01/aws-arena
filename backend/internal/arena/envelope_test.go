package arena

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/registry"
)

func TestLoadScenariosValidatesAllM1SmokeTestsAgainstRegistry(t *testing.T) {
	reg, err := registry.Load(filepath.Join("..", "..", "..", "registry", "capabilities.yaml"))
	if err != nil {
		t.Fatalf("registry.Load: %v", err)
	}
	scens, err := LoadScenarios(filepath.Join("..", "..", "..", "scenarios", "m1"), reg)
	if err != nil {
		t.Fatalf("LoadScenarios: %v", err)
	}
	if len(scens) != 3 {
		t.Fatalf("expected 3 M1 smoke-test scenarios, got %d", len(scens))
	}

	// Unsupported op must fail load.
	badDir := t.TempDir()
	badYAML := `id: bad
title: Bad
domain: Security
difficulty: easy
setup_steps:
  - id: s1
    type: aws.call
    service: sagemaker
    action: CreateNotebookInstance
`
	if err := os.WriteFile(filepath.Join(badDir, "bad.yaml"), []byte(badYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadScenarios(badDir, reg); err == nil {
		t.Fatalf("expected LoadScenarios to reject unsupported sagemaker:CreateNotebookInstance")
	}
}

func TestRunStepsSubstitutesVarBindings(t *testing.T) {
	steps := []ActionStep{
		{ID: "s1", Type: "aws.call", Service: "organizations", Action: "CreateAccount", Save: map[string]string{"acct_id": "AccountId", "vpc_id": "VpcId"}},
		{ID: "s2", Type: "aws.call", Account: "{{acct_id}}", Service: "ec2", Action: "CreateSubnet", Params: map[string]any{"VpcId": "{{vpc_id}}", "CidrBlock": "10.0.1.0/24"}},
	}
	var seenVpcID, seenAccount string
	vars, err := RunSteps(context.Background(), steps, func(_ context.Context, step ActionStep) (map[string]any, error) {
		if step.ID == "s1" {
			return map[string]any{"AccountId": "222222222222", "VpcId": "vpc-999"}, nil
		}
		seenAccount = step.Account
		if v, ok := step.Params["VpcId"].(string); ok {
			seenVpcID = v
		}
		return map[string]any{}, nil
	})
	if err != nil {
		t.Fatalf("RunSteps error: %v", err)
	}
	if vars["vpc_id"] != "vpc-999" || seenVpcID != "vpc-999" {
		t.Fatalf("expected vpc-999 substituted, got vars=%v seen=%q", vars, seenVpcID)
	}
	if seenAccount != "222222222222" {
		t.Fatalf("expected account 222222222222 substituted, got %q", seenAccount)
	}
}

func TestAllCuratedScenariosValid(t *testing.T) {
	reg, err := registry.Load(filepath.Join("..", "..", "..", "registry", "capabilities.yaml"))
	if err != nil {
		t.Fatalf("registry.Load: %v", err)
	}
	scens, err := LoadScenarios(filepath.Join("..", "..", "..", "scenarios"), reg)
	if err != nil {
		t.Fatalf("LoadScenarios: %v", err)
	}
	if len(scens) != 80 {
		t.Fatalf("expected 80 curated scenarios across m1..m16, got %d", len(scens))
	}
	seen := map[string]bool{}
	trackCounts := map[string]int{}
	for _, sc := range scens {
		if seen[sc.ID] {
			t.Fatalf("duplicate scenario id %q", sc.ID)
		}
		seen[sc.ID] = true
		if errs := ValidateScenarioEnvelope(sc, reg); len(errs) > 0 {
			t.Fatalf("scenario %s failed validation: %v", sc.ID, errs)
		}
		if len(sc.CertTracks) == 0 {
			t.Fatalf("scenario %s missing cert_tracks", sc.ID)
		}
		for _, tr := range sc.CertTracks {
			trackCounts[tr]++
		}
	}
	for _, tr := range []string{"SAA-C03", "SOA-C03", "DVA-C03", "SAP-C03", "SCS-C03", "ANS-C01"} {
		if trackCounts[tr] < 20 {
			t.Fatalf("expected at least 20 scenarios for track %s, got %d", tr, trackCounts[tr])
		}
	}
}
