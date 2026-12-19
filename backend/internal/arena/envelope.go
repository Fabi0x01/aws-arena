package arena

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/registry"
	"gopkg.in/yaml.v3"
)

type ActionStep struct {
	ID             string            `yaml:"id" json:"id"`
	Type           string            `yaml:"type" json:"type"` // aws.call | ec2.exec
	Account        string            `yaml:"account,omitempty" json:"account,omitempty"`
	Service        string            `yaml:"service,omitempty" json:"service,omitempty"`
	Action         string            `yaml:"action,omitempty" json:"action,omitempty"`
	Params         map[string]any    `yaml:"params,omitempty" json:"params,omitempty"`
	Save           map[string]string `yaml:"save,omitempty" json:"save,omitempty"`
	TargetInstance string            `yaml:"target_instance,omitempty" json:"target_instance,omitempty"`
	Command        string            `yaml:"command,omitempty" json:"command,omitempty"`
}

type CheckSpec struct {
	ID     string         `yaml:"id" json:"id"`
	Label  string         `yaml:"label" json:"label"`
	Type   string         `yaml:"type" json:"type"`
	Params map[string]any `yaml:"params,omitempty" json:"params,omitempty"`
}

type ScenarioEnvelope struct {
	ID                string       `yaml:"id" json:"id"`
	Title             string       `yaml:"title" json:"title"`
	Domain            string       `yaml:"domain" json:"domain"`
	Difficulty        string       `yaml:"difficulty" json:"difficulty"`
	Summary           string       `yaml:"summary" json:"summary"`
	Regions           []string     `yaml:"regions" json:"regions"`
	AirGapped         bool         `yaml:"air_gapped" json:"air_gapped"`
	StartingPrincipal string       `yaml:"starting_principal" json:"starting_principal"`
	Briefing          string       `yaml:"briefing" json:"briefing"`
	Hints             []string     `yaml:"hints" json:"hints"`
	SetupSteps        []ActionStep `yaml:"setup_steps" json:"setup_steps"`
	SolutionSteps     []ActionStep `yaml:"solution_steps" json:"solution_steps"`
	Checks            []CheckSpec  `yaml:"checks" json:"checks"`
}

// LoadScenarios recursively reads all *.yaml/*.yml scenario files under dir and validates
// every aws.call step against the compiled Capability Registry.
func LoadScenarios(dir string, reg *registry.Registry) ([]ScenarioEnvelope, error) {
	var out []ScenarioEnvelope
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".yaml") && !strings.HasSuffix(name, ".yml") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var env ScenarioEnvelope
		if err := yaml.Unmarshal(raw, &env); err != nil {
			return fmt.Errorf("parse %s: %w", name, err)
		}
		if err := validateSteps(env.ID, env.SetupSteps, reg); err != nil {
			return err
		}
		if err := validateSteps(env.ID, env.SolutionSteps, reg); err != nil {
			return err
		}
		out = append(out, env)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read scenarios dir %s: %w", dir, err)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func validateSteps(scenarioID string, steps []ActionStep, reg *registry.Registry) error {
	for _, st := range steps {
		if st.Type == "aws.call" && reg != nil && !reg.IsSupported(st.Service, st.Action) {
			return fmt.Errorf("scenario %s step %s uses unsupported operation %s:%s", scenarioID, st.ID, st.Service, st.Action)
		}
	}
	return nil
}
