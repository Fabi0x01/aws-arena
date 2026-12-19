package registry

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// SupportTier classifies how an AWS service or operation is backed.
type SupportTier string

const (
	TierEmulatorNativeDataPlane SupportTier = "emulator-native-dataplane"
	TierEmulatorControlPlane    SupportTier = "emulator-controlplane"
	TierGoAuthoritative         SupportTier = "go-authoritative"
	TierDockerDataPlane         SupportTier = "docker-dataplane"
	TierUnsupported             SupportTier = "unsupported"
)

// Operation describes one verified or planned API operation.
type Operation struct {
	Name       string      `yaml:"name" json:"name"`
	Tier       SupportTier `yaml:"tier" json:"tier"`
	Verified   bool        `yaml:"verified" json:"verified"`
	CheckTypes []string    `yaml:"check_types" json:"check_types"`
}

// Service describes one AWS service entry in capabilities.yaml.
type Service struct {
	ID          string      `yaml:"id" json:"id"`
	DisplayName string      `yaml:"display_name" json:"display_name"`
	Protocol    string      `yaml:"protocol" json:"protocol"`
	Tier        SupportTier `yaml:"tier" json:"tier"`
	Operations  []Operation `yaml:"operations" json:"operations"`
}

type manifest struct {
	Version  int       `yaml:"version"`
	Services []Service `yaml:"services"`
}

// Registry provides fast lookups over the compiled capability manifest.
type Registry struct {
	version  int
	services []Service
	index    map[string]Operation
}

// Load parses capabilities.yaml at path.
func Load(path string) (*Registry, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read capabilities manifest: %w", err)
	}
	var m manifest
	if err := yaml.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("parse capabilities yaml: %w", err)
	}
	idx := make(map[string]Operation)
	for _, svc := range m.Services {
		svcID := strings.ToLower(svc.ID)
		for _, op := range svc.Operations {
			key := svcID + ":" + strings.ToLower(op.Name)
			idx[key] = op
		}
	}
	return &Registry{
		version:  m.Version,
		services: m.Services,
		index:    idx,
	}, nil
}

// IsSupported reports whether service/action is verified and backed by a supported tier.
func (r *Registry) IsSupported(service, action string) bool {
	if r == nil {
		return false
	}
	key := strings.ToLower(service) + ":" + strings.ToLower(action)
	op, ok := r.index[key]
	if !ok {
		return false
	}
	return op.Verified && op.Tier != TierUnsupported
}

// Services returns a copy of all services in the registry.
func (r *Registry) Services() []Service {
	if r == nil {
		return nil
	}
	out := make([]Service, len(r.services))
	copy(out, r.services)
	return out
}

// MarshalJSON serializes the registry for /api/console/capabilities.
func (r *Registry) MarshalJSON() ([]byte, error) {
	payload := struct {
		Version  int       `json:"version"`
		Services []Service `json:"services"`
	}{
		Version:  r.version,
		Services: r.services,
	}
	return json.Marshal(payload)
}
