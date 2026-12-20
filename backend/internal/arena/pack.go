package arena

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/registry"
	"gopkg.in/yaml.v3"
)

const (
	ScenarioPackSchemaV1 = "aws-arena/pack/v1"
	MaxPackScenarios     = 100
)

type ScenarioPackItem struct {
	ID       string `json:"id" yaml:"id"`
	YAMLText string `json:"yaml_text" yaml:"yaml_text"`
}

type ScenarioPack struct {
	SchemaVersion string             `json:"schema_version" yaml:"schema_version"`
	Name          string             `json:"name" yaml:"name"`
	Description   string             `json:"description,omitempty" yaml:"description,omitempty"`
	ExportedAt    string             `json:"exported_at" yaml:"exported_at"`
	Scenarios     []ScenarioPackItem `json:"scenarios" yaml:"scenarios"`
}

type PackItemIssue struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

type PackImportResult struct {
	DryRun   bool            `json:"dry_run"`
	Total    int             `json:"total"`
	Imported []string        `json:"imported"`
	Skipped  []PackItemIssue `json:"skipped,omitempty"`
	Errors   []PackItemIssue `json:"errors,omitempty"`
}

type PackImportOptions struct {
	Registry    *registry.Registry
	CuratedByID map[string]ScenarioEnvelope
	CustomStore *CustomScenarioStore
	Overwrite   bool
	DryRun      bool
}

// BuildScenarioPack packages curated/custom scenarios into a portable AWS Arena Pack v1.
func BuildScenarioPack(curated, custom []ScenarioEnvelope, scope, track string, ids []string) ScenarioPack {
	if scope == "" {
		scope = "custom"
	}
	idSet := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id != "" {
			idSet[id] = true
		}
	}
	var pool []ScenarioEnvelope
	switch scope {
	case "curated":
		pool = append(pool, curated...)
	case "all":
		pool = append(pool, curated...)
		pool = append(pool, custom...)
	default:
		scope = "custom"
		pool = append(pool, custom...)
	}
	sort.Slice(pool, func(i, j int) bool { return pool[i].ID < pool[j].ID })

	items := make([]ScenarioPackItem, 0, len(pool))
	for _, sc := range pool {
		if track != "" && track != "All" && !slices.Contains(sc.CertTracks, track) {
			continue
		}
		if len(idSet) > 0 && !idSet[sc.ID] {
			continue
		}
		raw := strings.TrimSpace(sc.RawYAML)
		if raw == "" {
			b, err := yaml.Marshal(sc)
			if err != nil {
				continue
			}
			raw = string(b)
		}
		items = append(items, ScenarioPackItem{
			ID:       sc.ID,
			YAMLText: raw,
		})
	}
	name := "aws-arena-" + scope + "-pack"
	if track != "" && track != "All" {
		name += "-" + strings.ToLower(track)
	}
	return ScenarioPack{
		SchemaVersion: ScenarioPackSchemaV1,
		Name:          name,
		Description:   fmt.Sprintf("Exported %d scenario(s) (scope=%s)", len(items), scope),
		ExportedAt:    time.Now().UTC().Format(time.RFC3339),
		Scenarios:     items,
	}
}

// ParseScenarioPack parses JSON or YAML scenario packs. If schema_version is absent and the input
// looks like a single standalone scenario YAML, it wraps it cleanly as a 1-item pack.
func ParseScenarioPack(raw []byte, formatHint string) (ScenarioPack, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return ScenarioPack{}, fmt.Errorf("pack content is empty")
	}
	hint := strings.ToLower(strings.TrimSpace(formatHint))
	var pack ScenarioPack
	parsed := false
	if hint == "json" {
		if err := json.Unmarshal([]byte(trimmed), &pack); err != nil {
			return ScenarioPack{}, fmt.Errorf("parse JSON pack: %w", err)
		}
		parsed = true
	} else if hint == "" && strings.HasPrefix(trimmed, "{") {
		if err := json.Unmarshal([]byte(trimmed), &pack); err != nil {
			// Fallback to YAML for flow-style YAML documents starting with '{'.
			if yErr := yaml.Unmarshal([]byte(trimmed), &pack); yErr != nil {
				return ScenarioPack{}, fmt.Errorf("parse JSON pack: %w", err)
			}
		}
		parsed = true
	} else {
		if err := yaml.Unmarshal([]byte(trimmed), &pack); err != nil {
			return ScenarioPack{}, fmt.Errorf("parse YAML pack: %w", err)
		}
		parsed = true
	}
	if parsed && pack.SchemaVersion == "" && len(pack.Scenarios) == 0 {
		// Try interpreting as a single standalone scenario YAML document.
		env, err := ParseScenarioYAML([]byte(trimmed), "imported")
		if err == nil && env.ID != "" && (len(env.SetupSteps) > 0 || strings.TrimSpace(env.TerraformHCL) != "") {
			return ScenarioPack{
				SchemaVersion: ScenarioPackSchemaV1,
				Name:          env.ID,
				ExportedAt:    time.Now().UTC().Format(time.RFC3339),
				Scenarios:     []ScenarioPackItem{{ID: env.ID, YAMLText: trimmed}},
			}, nil
		}
		return ScenarioPack{}, fmt.Errorf("invalid pack: missing schema_version %q and scenarios array", ScenarioPackSchemaV1)
	}
	if pack.SchemaVersion != ScenarioPackSchemaV1 {
		return ScenarioPack{}, fmt.Errorf("unsupported pack schema_version %q (expected %q)", pack.SchemaVersion, ScenarioPackSchemaV1)
	}
	return pack, nil
}

// ImportScenarioPack validates every item against the Capability Registry & Terraform HCL allowlist,
// blocks curated overwrites and duplicate IDs, and saves non-conflicting entries as source=imported
// with proveout_status=unverified (never trusting external prove-out claims).
func ImportScenarioPack(ctx context.Context, pack ScenarioPack, opts PackImportOptions) (PackImportResult, error) {
	if len(pack.Scenarios) == 0 {
		return PackImportResult{}, fmt.Errorf("pack contains 0 scenarios")
	}
	if len(pack.Scenarios) > MaxPackScenarios {
		return PackImportResult{}, fmt.Errorf("pack exceeds maximum of %d scenarios (got %d)", MaxPackScenarios, len(pack.Scenarios))
	}
	res := PackImportResult{
		DryRun:   opts.DryRun,
		Total:    len(pack.Scenarios),
		Imported: []string{},
	}
	seenIDs := map[string]bool{}
	for idx, item := range pack.Scenarios {
		labelID := item.ID
		if labelID == "" {
			labelID = fmt.Sprintf("item-%d", idx+1)
		}
		if strings.TrimSpace(item.YAMLText) == "" {
			res.Errors = append(res.Errors, PackItemIssue{ID: labelID, Reason: "yaml_text is empty"})
			continue
		}
		env, err := ParseScenarioYAML([]byte(item.YAMLText), "imported")
		if err != nil {
			res.Errors = append(res.Errors, PackItemIssue{ID: labelID, Reason: err.Error()})
			continue
		}
		if item.ID != "" && env.ID != item.ID {
			res.Errors = append(res.Errors, PackItemIssue{ID: item.ID, Reason: fmt.Sprintf("pack item id %q does not match YAML id %q", item.ID, env.ID)})
			continue
		}
		if seenIDs[env.ID] {
			res.Errors = append(res.Errors, PackItemIssue{ID: env.ID, Reason: "duplicate scenario id inside pack"})
			continue
		}
		seenIDs[env.ID] = true

		if errs := ValidateScenarioEnvelope(env, opts.Registry); len(errs) > 0 {
			res.Errors = append(res.Errors, PackItemIssue{ID: env.ID, Reason: strings.Join(errs, "; ")})
			continue
		}
		if _, isCurated := opts.CuratedByID[env.ID]; isCurated {
			res.Errors = append(res.Errors, PackItemIssue{ID: env.ID, Reason: "cannot overwrite curated scenario " + env.ID})
			continue
		}
		if opts.CustomStore != nil {
			if existing, err := opts.CustomStore.Get(ctx, env.ID); err != nil {
				res.Errors = append(res.Errors, PackItemIssue{ID: env.ID, Reason: err.Error()})
				continue
			} else if existing != nil && !opts.Overwrite {
				res.Skipped = append(res.Skipped, PackItemIssue{ID: env.ID, Reason: "already exists (enable overwrite to replace)"})
				continue
			}
		}
		if !opts.DryRun && opts.CustomStore != nil {
			if err := opts.CustomStore.Save(ctx, "imported", item.YAMLText, env, nil); err != nil {
				res.Errors = append(res.Errors, PackItemIssue{ID: env.ID, Reason: err.Error()})
				continue
			}
		}
		res.Imported = append(res.Imported, env.ID)
	}
	return res, nil
}
