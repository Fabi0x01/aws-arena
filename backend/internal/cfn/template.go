package cfn

import (
	"encoding/json"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

type Template struct {
	AWSTemplateFormatVersion string                      `json:"AWSTemplateFormatVersion"`
	Description              string                      `json:"Description"`
	Transform                any                         `json:"Transform"`
	Parameters               map[string]TemplateParam    `json:"Parameters"`
	Mappings                 map[string]any              `json:"Mappings"`
	Conditions               map[string]any              `json:"Conditions"`
	Resources                map[string]TemplateResource `json:"Resources"`
	Outputs                  map[string]TemplateOutput   `json:"Outputs"`
}

type TemplateParam struct {
	Type          string `json:"Type"`
	Default       any    `json:"Default"`
	Description   string `json:"Description"`
	AllowedValues []any  `json:"AllowedValues"`
	NoEcho        bool   `json:"NoEcho"`
}

type TemplateResource struct {
	Type       string         `json:"Type"`
	Properties map[string]any `json:"Properties"`
	DependsOn  any            `json:"DependsOn"`
	Condition  string         `json:"Condition"`
}

type TemplateOutput struct {
	Value       any    `json:"Value"`
	Description string `json:"Description"`
	Condition   string `json:"Condition"`
	Export      struct {
		Name any `json:"Name"`
	} `json:"Export"`
}

// ParseTemplate parses either JSON or YAML (including CFN short-form !Ref/!Sub/!GetAtt/etc. tags).
func ParseTemplate(raw string) (*Template, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("empty template body")
	}
	var generic any
	if strings.HasPrefix(trimmed, "{") {
		if err := json.Unmarshal([]byte(trimmed), &generic); err != nil {
			return nil, fmt.Errorf("invalid JSON template: %w", err)
		}
	} else {
		var doc yaml.Node
		if err := yaml.Unmarshal([]byte(raw), &doc); err != nil {
			return nil, fmt.Errorf("invalid YAML template: %w", err)
		}
		if len(doc.Content) > 0 {
			generic = yamlNodeToAny(doc.Content[0])
		}
	}
	b, err := json.Marshal(generic)
	if err != nil {
		return nil, err
	}
	var tpl Template
	if err := json.Unmarshal(b, &tpl); err != nil {
		return nil, fmt.Errorf("invalid template structure: %w", err)
	}
	if tpl.Resources == nil {
		tpl.Resources = map[string]TemplateResource{}
	}
	if hasSAMTransform(tpl.Transform) {
		expandSAM(&tpl)
	}
	return &tpl, nil
}

func yamlNodeToAny(n *yaml.Node) any {
	if n == nil {
		return nil
	}
	// Handle CloudFormation short-form YAML tags (!Ref, !Sub, !GetAtt, etc.).
	if strings.HasPrefix(n.Tag, "!") && !strings.HasPrefix(n.Tag, "!!") && n.Tag != "!" {
		tagName := strings.TrimPrefix(n.Tag, "!")
		inner := decodeUntaggedNode(n)
		switch tagName {
		case "Ref":
			return map[string]any{"Ref": inner}
		case "Condition":
			return map[string]any{"Condition": inner}
		case "GetAtt":
			if s, ok := inner.(string); ok {
				if idx := strings.IndexByte(s, '.'); idx > 0 {
					return map[string]any{"Fn::GetAtt": []any{s[:idx], s[idx+1:]}}
				}
			}
			return map[string]any{"Fn::GetAtt": inner}
		default:
			return map[string]any{"Fn::" + tagName: inner}
		}
	}
	return decodeUntaggedNode(n)
}

func decodeUntaggedNode(n *yaml.Node) any {
	switch n.Kind {
	case yaml.DocumentNode:
		if len(n.Content) > 0 {
			return yamlNodeToAny(n.Content[0])
		}
		return nil
	case yaml.MappingNode:
		m := make(map[string]any, len(n.Content)/2)
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := fmt.Sprint(yamlNodeToAny(n.Content[i]))
			m[k] = yamlNodeToAny(n.Content[i+1])
		}
		return m
	case yaml.SequenceNode:
		arr := make([]any, 0, len(n.Content))
		for _, c := range n.Content {
			arr = append(arr, yamlNodeToAny(c))
		}
		return arr
	case yaml.AliasNode:
		return yamlNodeToAny(n.Alias)
	case yaml.ScalarNode:
		var v any
		_ = n.Decode(&v)
		return v
	}
	return nil
}

func hasSAMTransform(t any) bool {
	switch v := t.(type) {
	case string:
		return v == "AWS::Serverless-2016-10-31"
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && s == "AWS::Serverless-2016-10-31" {
				return true
			}
		}
	}
	return false
}
