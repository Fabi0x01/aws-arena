package iam

import (
	"encoding/json"
	"strings"
)

// StringOrSlice unmarshals either a JSON string or array of strings.
type StringOrSlice []string

func (s *StringOrSlice) UnmarshalJSON(data []byte) error {
	var single string
	if err := json.Unmarshal(data, &single); err == nil {
		*s = StringOrSlice{single}
		return nil
	}
	var list []string
	if err := json.Unmarshal(data, &list); err != nil {
		return err
	}
	*s = StringOrSlice(list)
	return nil
}

// Statement models an AWS IAM policy statement.
type Statement struct {
	Sid          string                    `json:"Sid,omitempty"`
	Effect       string                    `json:"Effect"`
	Principal    any                       `json:"Principal,omitempty"`
	NotPrincipal any                       `json:"NotPrincipal,omitempty"`
	Action       StringOrSlice             `json:"Action,omitempty"`
	NotAction    StringOrSlice             `json:"NotAction,omitempty"`
	Resource     StringOrSlice             `json:"Resource,omitempty"`
	NotResource  StringOrSlice             `json:"NotResource,omitempty"`
	Condition    map[string]map[string]any `json:"Condition,omitempty"`
}

// PolicyDoc models an AWS IAM policy document.
type PolicyDoc struct {
	Version   string      `json:"Version,omitempty"`
	Statement []Statement `json:"Statement"`
}

// UnmarshalJSON allows Statement to be either a single object or an array.
func (p *PolicyDoc) UnmarshalJSON(data []byte) error {
	type rawDoc struct {
		Version   string          `json:"Version"`
		Statement json.RawMessage `json:"Statement"`
	}
	var r rawDoc
	if err := json.Unmarshal(data, &r); err != nil {
		return err
	}
	p.Version = r.Version
	trimmed := strings.TrimSpace(string(r.Statement))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if strings.HasPrefix(trimmed, "[") {
		return json.Unmarshal(r.Statement, &p.Statement)
	}
	var one Statement
	if err := json.Unmarshal(r.Statement, &one); err != nil {
		return err
	}
	p.Statement = []Statement{one}
	return nil
}

type AccessKeyMeta struct {
	AccessKeyID string `json:"access_key_id"`
	Status      string `json:"status"` // Active | Inactive
	CreatedAt   string `json:"created_at"`
}

type OIDCProviderData struct {
	URL            string   `json:"url"`
	ClientIDList   []string `json:"client_id_list,omitempty"`
	ThumbprintList []string `json:"thumbprint_list,omitempty"`
	PublicKeyPEM   string   `json:"public_key_pem,omitempty"`
	CreatedAt      string   `json:"created_at"`
}

type PolicyVersion struct {
	VersionID string    `json:"version_id"`
	Document  PolicyDoc `json:"document"`
	IsDefault bool      `json:"is_default"`
	CreatedAt string    `json:"created_at"`
}

type Principal struct {
	ARN                 string               `json:"arn"`
	AccountID           string               `json:"account_id"`
	Kind                string               `json:"kind"` // user, group, role, instance-profile, oidc-provider
	Name                string               `json:"name"`
	TrustPolicy         *PolicyDoc           `json:"trust_policy,omitempty"`
	InlinePolicies      map[string]PolicyDoc `json:"inline_policies,omitempty"`
	AttachedPolicies    []string             `json:"attached_policies,omitempty"`
	PermissionsBoundary string               `json:"permissions_boundary,omitempty"`
	Groups              []string             `json:"groups,omitempty"`
	Roles               []string             `json:"roles,omitempty"`
	Tags                map[string]string    `json:"tags,omitempty"`
	AccessKeys          []AccessKeyMeta      `json:"access_keys,omitempty"`
	OIDC                *OIDCProviderData    `json:"oidc,omitempty"`
}

type ManagedPolicy struct {
	ARN       string    `json:"arn"`
	AccountID string    `json:"account_id"`
	Name      string    `json:"name"`
	Document  PolicyDoc `json:"document"`
}

type EvalRequest struct {
	AccountID           string
	ManagementAccountID string
	PrincipalARN        string
	ParentPrincipalARN  string
	Action              string
	Resource            string
	Context             map[string]string
	SourceVpce          string
	ViaVPCE             bool
	SessionPolicy       *PolicyDoc
	SCPs                []PolicyDoc
	SCPLevels           [][]PolicyDoc
	RCPLevels           [][]PolicyDoc
}

type EvalDecision struct {
	Allowed       bool
	Reason        string
	MatchedSource string // explicit_deny, scp_deny, vpce_deny, resource_policy, boundary_deny, session_deny, identity_policy, implicit_deny, root_allow
}
