package arena

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/registry"
	"gopkg.in/yaml.v3"
)

var (
	scenarioIDRe        = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,79}$`)
	supportedCheckTypes = []string{
		"aws_resource_assert",
		"iam_simulate_call",
		"vpc_probe",
		"ec2_exec_assert",
		"lambda_invoke_assert",
		"kms_crypto_assert",
		"dns_resolve_assert",
	}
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
	CertTracks        []string     `yaml:"cert_tracks,omitempty" json:"cert_tracks,omitempty"`
	Services          []string     `yaml:"services,omitempty" json:"services,omitempty"`
	EstimatedMinutes  int          `yaml:"estimated_minutes,omitempty" json:"estimated_minutes,omitempty"`
	Tags              []string     `yaml:"tags,omitempty" json:"tags,omitempty"`
	SetupDriver       string       `yaml:"setup_driver,omitempty" json:"setup_driver,omitempty"` // dsl (default) | terraform
	TerraformHCL      string       `yaml:"terraform_hcl,omitempty" json:"terraform_hcl,omitempty"`
	Regions           []string     `yaml:"regions" json:"regions"`
	AirGapped         bool         `yaml:"air_gapped" json:"air_gapped"`
	StartingPrincipal string       `yaml:"starting_principal" json:"starting_principal"`
	Briefing          string       `yaml:"briefing" json:"briefing"`
	Hints             []string     `yaml:"hints" json:"hints"`
	SetupSteps        []ActionStep `yaml:"setup_steps" json:"setup_steps"`
	SolutionSteps     []ActionStep `yaml:"solution_steps" json:"solution_steps"`
	Checks            []CheckSpec  `yaml:"checks" json:"checks"`
	Source            string       `yaml:"-" json:"source,omitempty"` // curated | ai-studio | custom | imported
	ProveOutStatus    string       `yaml:"-" json:"proveout_status,omitempty"`
	RawYAML           string       `yaml:"-" json:"-"`
}

// NormalizeScenarioDefaults fills inferred services, default estimated minutes,
// regions, starting principal, and source metadata.
func NormalizeScenarioDefaults(env *ScenarioEnvelope, defaultSource string) {
	if len(env.Services) == 0 {
		seen := map[string]bool{}
		for _, st := range append(append([]ActionStep{}, env.SetupSteps...), env.SolutionSteps...) {
			if st.Service != "" && !seen[st.Service] {
				seen[st.Service] = true
				env.Services = append(env.Services, st.Service)
			}
		}
		sort.Strings(env.Services)
	}
	if env.EstimatedMinutes <= 0 {
		env.EstimatedMinutes = 15
	}
	if env.SetupDriver == "" {
		env.SetupDriver = "dsl"
	}
	if len(env.Regions) == 0 {
		env.Regions = []string{"us-east-1"}
	}
	if env.StartingPrincipal == "" {
		env.StartingPrincipal = "arn:aws:iam::111111111111:role/ArenaAdmin"
	}
	if env.Source == "" && defaultSource != "" {
		env.Source = defaultSource
	}
}

// ParseScenarioYAML parses raw YAML into a ScenarioEnvelope and applies defaults.
func ParseScenarioYAML(raw []byte, defaultSource string) (ScenarioEnvelope, error) {
	var env ScenarioEnvelope
	if err := yaml.Unmarshal(raw, &env); err != nil {
		return ScenarioEnvelope{}, fmt.Errorf("parse scenario YAML: %w", err)
	}
	env.RawYAML = string(raw)
	NormalizeScenarioDefaults(&env, defaultSource)
	return env, nil
}

// ValidateScenarioEnvelope checks schema completeness, Terraform safety,
// Capability Registry support, and supported check types.
func ValidateScenarioEnvelope(env ScenarioEnvelope, reg *registry.Registry) []string {
	var errs []string
	if !scenarioIDRe.MatchString(env.ID) {
		errs = append(errs, "id must match ^[a-z0-9][a-z0-9-]{1,79}$")
	}
	if strings.TrimSpace(env.Title) == "" {
		errs = append(errs, "title is required")
	}
	if strings.TrimSpace(env.Domain) == "" {
		errs = append(errs, "domain is required")
	}
	if strings.TrimSpace(env.Difficulty) == "" {
		errs = append(errs, "difficulty is required")
	}
	if strings.TrimSpace(env.Briefing) == "" {
		errs = append(errs, "briefing is required")
	}
	driver := env.SetupDriver
	if driver == "" {
		driver = "dsl"
	}
	switch driver {
	case "dsl":
		if len(env.SetupSteps) == 0 {
			errs = append(errs, "setup_steps must be non-empty when setup_driver is dsl")
		}
	case "terraform":
		if strings.TrimSpace(env.TerraformHCL) == "" {
			errs = append(errs, "terraform_hcl is required when setup_driver is terraform")
		} else if err := ValidateTerraformHCL(env.TerraformHCL); err != nil {
			errs = append(errs, err.Error())
		}
	default:
		errs = append(errs, fmt.Sprintf("unsupported setup_driver %q (must be dsl or terraform)", driver))
	}
	if len(env.SolutionSteps) == 0 {
		errs = append(errs, "solution_steps must be non-empty")
	}
	if len(env.Checks) == 0 {
		errs = append(errs, "checks must be non-empty")
	}
	for _, st := range env.SetupSteps {
		if strings.TrimSpace(st.ID) == "" {
			errs = append(errs, "setup step missing id")
		}
		if st.Type == "aws.call" {
			if reg != nil && !reg.IsSupported(st.Service, st.Action) {
				errs = append(errs, fmt.Sprintf("setup step %s uses unsupported operation %s:%s", st.ID, st.Service, st.Action))
			}
		} else if st.Type == "ec2.exec" {
			if strings.TrimSpace(st.TargetInstance) == "" || strings.TrimSpace(st.Command) == "" {
				errs = append(errs, fmt.Sprintf("setup step %s ec2.exec requires target_instance and command", st.ID))
			}
		} else {
			errs = append(errs, fmt.Sprintf("setup step %s uses unsupported type %q", st.ID, st.Type))
		}
	}
	for _, st := range env.SolutionSteps {
		if strings.TrimSpace(st.ID) == "" {
			errs = append(errs, "solution step missing id")
		}
		if st.Type == "aws.call" {
			if reg != nil && !reg.IsSupported(st.Service, st.Action) {
				errs = append(errs, fmt.Sprintf("solution step %s uses unsupported operation %s:%s", st.ID, st.Service, st.Action))
			}
		} else if st.Type == "ec2.exec" {
			if strings.TrimSpace(st.TargetInstance) == "" || strings.TrimSpace(st.Command) == "" {
				errs = append(errs, fmt.Sprintf("solution step %s ec2.exec requires target_instance and command", st.ID))
			}
		} else {
			errs = append(errs, fmt.Sprintf("solution step %s uses unsupported type %q", st.ID, st.Type))
		}
	}
	for _, ck := range env.Checks {
		if !slices.Contains(supportedCheckTypes, ck.Type) {
			errs = append(errs, fmt.Sprintf("check %s uses unsupported type %q", ck.ID, ck.Type))
		}
	}
	return errs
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
		env, err := ParseScenarioYAML(raw, "curated")
		if err != nil {
			return fmt.Errorf("parse %s: %w", name, err)
		}
		if err := validateSteps(env.ID, env.SetupSteps, reg); err != nil {
			return err
		}
		if err := validateSteps(env.ID, env.SolutionSteps, reg); err != nil {
			return err
		}
		if errs := ValidateScenarioEnvelope(env, reg); len(errs) > 0 {
			return fmt.Errorf("scenario %s failed validation: %s", env.ID, strings.Join(errs, "; "))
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
