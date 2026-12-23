package avp

import (
	"fmt"
	"strings"

	"github.com/cedar-policy/cedar-go"
)

// EntityRef identifies a Cedar entity (e.g. User::"alice").
type EntityRef struct {
	EntityType string `json:"entityType"`
	EntityID   string `json:"entityId"`
}

func (e EntityRef) Key() string {
	return e.EntityType + "::" + e.EntityID
}

// ActionRef identifies a Cedar action.
type ActionRef struct {
	ActionType string `json:"actionType"`
	ActionID   string `json:"actionId"`
}

func (a ActionRef) Key() string {
	t := a.ActionType
	if t == "" {
		t = "Action"
	}
	return t + "::" + a.ActionID
}

// EntityRecord holds an entity's attributes and parent references for Cedar evaluation.
type EntityRecord struct {
	Identifier EntityRef
	Attrs      map[string]any
	Parents    []EntityRef
}

// EvalInput contains all inputs for a Cedar IsAuthorized decision.
type EvalInput struct {
	Principal EntityRef
	Action    ActionRef
	Resource  EntityRef
	Context   map[string]any
	Entities  map[string]EntityRecord
}

// PolicyItem represents a parsed/compiled policy candidate for evaluation.
type PolicyItem struct {
	PolicyID  string
	Statement string
}

// EvalOutput is the authorization decision.
type EvalOutput struct {
	Decision            string
	DeterminingPolicies []string
	Errors              []string
}

// Evaluate runs real Cedar authorization semantics using github.com/cedar-policy/cedar-go:
// forbid overrides permit, default DENY, full support for `in` hierarchies, `when`/`unless`,
// `like`, `has`, IP/decimal extension functions, and Cedar expressions.
func Evaluate(policies []PolicyItem, in EvalInput) EvalOutput {
	ps := cedar.NewPolicySet()
	var errs []string
	for i, pol := range policies {
		id := pol.PolicyID
		if id == "" {
			id = fmt.Sprintf("policy-%d", i)
		}
		var parsed cedar.Policy
		if err := parsed.UnmarshalCedar([]byte(pol.Statement)); err != nil {
			errs = append(errs, fmt.Sprintf("policy %s: %v", id, err))
			continue
		}
		ps.Add(cedar.PolicyID(id), &parsed)
	}

	entities := make(cedar.EntityMap, len(in.Entities))
	for _, rec := range in.Entities {
		uid := toEntityUID(rec.Identifier.EntityType, rec.Identifier.EntityID)
		parents := make([]cedar.EntityUID, 0, len(rec.Parents))
		for _, p := range rec.Parents {
			parents = append(parents, toEntityUID(p.EntityType, p.EntityID))
		}
		entities[uid] = cedar.Entity{
			UID:        uid,
			Parents:    cedar.NewEntityUIDSet(parents...),
			Attributes: toCedarRecord(rec.Attrs),
		}
	}

	actionType := in.Action.ActionType
	if actionType == "" {
		actionType = "Action"
	}
	req := cedar.Request{
		Principal: toEntityUID(in.Principal.EntityType, in.Principal.EntityID),
		Action:    toEntityUID(actionType, in.Action.ActionID),
		Resource:  toEntityUID(in.Resource.EntityType, in.Resource.EntityID),
		Context:   toCedarRecord(in.Context),
	}

	dec, diag := ps.IsAuthorized(entities, req)
	for _, e := range diag.Errors {
		errs = append(errs, e.String())
	}
	determining := make([]string, 0, len(diag.Reasons))
	for _, r := range diag.Reasons {
		determining = append(determining, string(r.PolicyID))
	}
	outDec := "DENY"
	if dec == cedar.Allow {
		outDec = "ALLOW"
	}
	return EvalOutput{
		Decision:            outDec,
		DeterminingPolicies: determining,
		Errors:              errs,
	}
}

func toEntityUID(typ, id string) cedar.EntityUID {
	return cedar.NewEntityUID(cedar.EntityType(typ), cedar.String(id))
}

func toCedarValue(v any) cedar.Value {
	switch x := v.(type) {
	case nil:
		return cedar.String("")
	case bool:
		return cedar.Boolean(x)
	case string:
		return cedar.String(x)
	case int:
		return cedar.Long(x)
	case int64:
		return cedar.Long(x)
	case float64:
		return cedar.Long(int64(x))
	case map[string]any:
		// Support AWS Verified Permissions AttributeValue union shapes.
		if b, ok := x["boolean"].(bool); ok && len(x) == 1 {
			return cedar.Boolean(b)
		}
		if s, ok := x["string"].(string); ok && len(x) == 1 {
			return cedar.String(s)
		}
		if l, ok := x["long"].(float64); ok && len(x) == 1 {
			return cedar.Long(int64(l))
		}
		if l, ok := x["long"].(int64); ok && len(x) == 1 {
			return cedar.Long(l)
		}
		if ipStr, ok := x["ipaddr"].(string); ok && len(x) == 1 {
			if ipVal, err := cedar.ParseIPAddr(ipStr); err == nil {
				return ipVal
			}
			return cedar.String(ipStr)
		}
		if ent, ok := x["entityIdentifier"].(map[string]any); ok && len(x) == 1 {
			et, _ := ent["entityType"].(string)
			eid, _ := ent["entityId"].(string)
			return toEntityUID(et, eid)
		}
		if rec, ok := x["record"].(map[string]any); ok && len(x) == 1 {
			return toCedarRecord(rec)
		}
		if set, ok := x["set"].([]any); ok && len(x) == 1 {
			return toCedarSet(set)
		}
		return toCedarRecord(x)
	case []any:
		return toCedarSet(x)
	case []string:
		elems := make([]cedar.Value, 0, len(x))
		for _, s := range x {
			elems = append(elems, cedar.String(s))
		}
		return cedar.NewSet(elems...)
	default:
		return cedar.String(strings.TrimSpace(fmt.Sprint(v)))
	}
}

func toCedarSet(items []any) cedar.Set {
	elems := make([]cedar.Value, 0, len(items))
	for _, item := range items {
		elems = append(elems, toCedarValue(item))
	}
	return cedar.NewSet(elems...)
}

func toCedarRecord(m map[string]any) cedar.Record {
	if len(m) == 0 {
		return cedar.NewRecord(cedar.RecordMap{})
	}
	rm := make(cedar.RecordMap, len(m))
	for k, v := range m {
		rm[cedar.String(k)] = toCedarValue(v)
	}
	return cedar.NewRecord(rm)
}

func unwrapCedarAttr(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	if s, ok := m["string"]; ok {
		return s
	}
	if n, ok := m["long"]; ok {
		return n
	}
	if b, ok := m["boolean"]; ok {
		return b
	}
	if ei, ok := m["entityIdentifier"].(map[string]any); ok {
		et, _ := ei["entityType"].(string)
		id, _ := ei["entityId"].(string)
		return EntityRef{EntityType: et, EntityID: id}
	}
	return v
}

func substituteTemplate(tmpl string, principal, resource *EntityRef) string {
	out := tmpl
	if principal != nil {
		out = strings.ReplaceAll(out, "?principal", fmt.Sprintf(`%s::"%s"`, principal.EntityType, principal.EntityID))
	}
	if resource != nil {
		out = strings.ReplaceAll(out, "?resource", fmt.Sprintf(`%s::"%s"`, resource.EntityType, resource.EntityID))
	}
	return out
}
