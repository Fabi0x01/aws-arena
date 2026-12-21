package avp

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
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

var (
	headerRe = regexp.MustCompile(`(?is)^\s*(permit|forbid)\s*\((.*?)\)`)
	condRe   = regexp.MustCompile(`(?is)\b(when|unless)\s*\{([^}]*)\}`)
)

// Evaluate runs Cedar authorization semantics: forbid overrides permit, default DENY.
func Evaluate(policies []PolicyItem, in EvalInput) EvalOutput {
	var permits, forbids, errs []string
	for _, pol := range policies {
		matched, effect, err := evalPolicy(pol.Statement, in)
		if err != nil {
			errs = append(errs, fmt.Sprintf("policy %s: %v", pol.PolicyID, err))
			continue
		}
		if !matched {
			continue
		}
		if effect == "forbid" {
			forbids = append(forbids, pol.PolicyID)
		} else {
			permits = append(permits, pol.PolicyID)
		}
	}
	if len(forbids) > 0 {
		return EvalOutput{Decision: "DENY", DeterminingPolicies: forbids, Errors: errs}
	}
	if len(permits) > 0 {
		return EvalOutput{Decision: "ALLOW", DeterminingPolicies: permits, Errors: errs}
	}
	return EvalOutput{Decision: "DENY", Errors: errs}
}

func evalPolicy(stmt string, in EvalInput) (matched bool, effect string, err error) {
	clean := stripComments(stmt)
	hm := headerRe.FindStringSubmatchIndex(clean)
	if len(hm) < 6 {
		return false, "", fmt.Errorf("invalid Cedar policy header")
	}
	effect = strings.ToLower(clean[hm[2]:hm[3]])
	scopeStr := clean[hm[4]:hm[5]]
	rest := clean[hm[1]:]

	if !evalScope(scopeStr, in) {
		return false, effect, nil
	}

	conds := condRe.FindAllStringSubmatch(rest, -1)
	for _, cm := range conds {
		kind := strings.ToLower(cm[1])
		expr := strings.TrimSpace(cm[2])
		ok := evalExpr(expr, in)
		if kind == "when" && !ok {
			return false, effect, nil
		}
		if kind == "unless" && ok {
			return false, effect, nil
		}
	}
	return true, effect, nil
}

func stripComments(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		inStr := false
		for j := 0; j < len(l)-1; j++ {
			if l[j] == '"' && (j == 0 || l[j-1] != '\\') {
				inStr = !inStr
			}
			if !inStr && l[j] == '/' && l[j+1] == '/' {
				lines[i] = l[:j]
				break
			}
		}
	}
	return strings.Join(lines, "\n")
}

func evalScope(scope string, in EvalInput) bool {
	parts := splitTopLevelComma(scope)
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !evalScopeClause(p, in) {
			return false
		}
	}
	return true
}

func evalScopeClause(clause string, in EvalInput) bool {
	// principal / action / resource bare wildcard matches anything
	switch clause {
	case "principal", "action", "resource":
		return true
	}
	var target EntityRef
	var rhs string
	var op string
	for _, kw := range []string{"principal", "action", "resource"} {
		if !strings.HasPrefix(clause, kw) {
			continue
		}
		after := strings.TrimSpace(clause[len(kw):])
		switch kw {
		case "principal":
			target = in.Principal
		case "action":
			target = EntityRef{EntityType: nonEmpty(in.Action.ActionType, "Action"), EntityID: in.Action.ActionID}
		case "resource":
			target = in.Resource
		}
		if strings.HasPrefix(after, "==") {
			op = "=="
			rhs = strings.TrimSpace(after[2:])
		} else if strings.HasPrefix(after, "in ") {
			op = "in"
			rhs = strings.TrimSpace(after[3:])
		} else if strings.HasPrefix(after, "is ") {
			op = "is"
			rhs = strings.TrimSpace(after[3:])
		} else {
			return true
		}
		break
	}
	if op == "" {
		return false
	}
	switch op {
	case "==":
		ref, ok := parseEntityRef(rhs)
		return ok && ref.Key() == target.Key()
	case "is":
		rhs = strings.TrimSpace(rhs)
		if idx := strings.Index(rhs, " in "); idx > 0 {
			typeName := strings.TrimSpace(rhs[:idx])
			parentExpr := strings.TrimSpace(rhs[idx+4:])
			return target.EntityType == typeName && isMemberOfExpr(target, parentExpr, in.Entities)
		}
		return target.EntityType == rhs
	case "in":
		return isMemberOfExpr(target, rhs, in.Entities)
	}
	return false
}

func isMemberOfExpr(target EntityRef, expr string, entities map[string]EntityRecord) bool {
	expr = strings.TrimSpace(expr)
	if strings.HasPrefix(expr, "[") && strings.HasSuffix(expr, "]") {
		for _, item := range splitTopLevelComma(expr[1 : len(expr)-1]) {
			if ref, ok := parseEntityRef(strings.TrimSpace(item)); ok {
				if isDescendantOrEqual(target, ref, entities) {
					return true
				}
			}
		}
		return false
	}
	ref, ok := parseEntityRef(expr)
	if !ok {
		return false
	}
	return isDescendantOrEqual(target, ref, entities)
}

func isDescendantOrEqual(target, ancestor EntityRef, entities map[string]EntityRecord) bool {
	if target.Key() == ancestor.Key() {
		return true
	}
	visited := map[string]bool{}
	stack := []string{target.Key()}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if visited[cur] {
			continue
		}
		visited[cur] = true
		rec, ok := entities[cur]
		if !ok {
			continue
		}
		for _, p := range rec.Parents {
			if p.Key() == ancestor.Key() {
				return true
			}
			if !visited[p.Key()] {
				stack = append(stack, p.Key())
			}
		}
	}
	return false
}

func evalExpr(expr string, in EvalInput) bool {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return true
	}
	// Logical OR
	if parts := splitOpOutsideQuotes(expr, "||"); len(parts) > 1 {
		for _, part := range parts {
			if evalExpr(part, in) {
				return true
			}
		}
		return false
	}
	// Logical AND
	if parts := splitOpOutsideQuotes(expr, "&&"); len(parts) > 1 {
		for _, part := range parts {
			if !evalExpr(part, in) {
				return false
			}
		}
		return true
	}
	if strings.HasPrefix(expr, "(") && strings.HasSuffix(expr, ")") {
		return evalExpr(expr[1:len(expr)-1], in)
	}
	if strings.HasPrefix(expr, "!") {
		return !evalExpr(expr[1:], in)
	}
	// "has" attribute existence
	if parts := splitWordOutsideQuotes(expr, "has"); len(parts) == 2 {
		obj := evalValue(strings.TrimSpace(parts[0]), in)
		field := strings.Trim(strings.TrimSpace(parts[1]), `"'`)
		if m, ok := obj.(map[string]any); ok {
			_, exists := m[field]
			return exists
		}
		return false
	}
	// "like" wildcard match
	if parts := splitWordOutsideQuotes(expr, "like"); len(parts) == 2 {
		lhs := fmt.Sprint(evalValue(strings.TrimSpace(parts[0]), in))
		pat := strings.Trim(strings.TrimSpace(parts[1]), `"'`)
		ok, _ := filepath.Match(pat, lhs)
		return ok
	}
	// "in" membership
	if parts := splitWordOutsideQuotes(expr, "in"); len(parts) == 2 {
		lhs := evalValue(strings.TrimSpace(parts[0]), in)
		rhs := strings.TrimSpace(parts[1])
		if lref, ok := lhs.(EntityRef); ok {
			return isMemberOfExpr(lref, rhs, in.Entities)
		}
		if strings.HasPrefix(rhs, "[") && strings.HasSuffix(rhs, "]") {
			for _, it := range splitTopLevelComma(rhs[1 : len(rhs)-1]) {
				rv := evalValue(strings.TrimSpace(it), in)
				if valuesEqual(lhs, rv) {
					return true
				}
			}
			return false
		}
		if rref, ok := parseEntityRef(rhs); ok {
			if lstr, ok2 := lhs.(string); ok2 {
				if lref2, ok3 := parseEntityRef(lstr); ok3 {
					return isDescendantOrEqual(lref2, rref, in.Entities)
				}
			}
		}
		if rv, ok := evalValue(rhs, in).([]any); ok {
			for _, it := range rv {
				if valuesEqual(lhs, it) {
					return true
				}
			}
		}
		return false
	}
	for _, op := range []string{"==", "!=", ">=", "<=", ">", "<"} {
		if parts := splitOpOutsideQuotes(expr, op); len(parts) == 2 {
			lhs := evalValue(strings.TrimSpace(parts[0]), in)
			rhs := evalValue(strings.TrimSpace(parts[1]), in)
			return compareVals(lhs, rhs, op)
		}
	}
	v := evalValue(expr, in)
	b, ok := v.(bool)
	return ok && b
}

func evalValue(token string, in EvalInput) any {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil
	}
	if (strings.HasPrefix(token, `"`) && strings.HasSuffix(token, `"`)) ||
		(strings.HasPrefix(token, `'`) && strings.HasSuffix(token, `'`)) {
		return token[1 : len(token)-1]
	}
	if token == "true" {
		return true
	}
	if token == "false" {
		return false
	}
	if f, err := strconv.ParseFloat(token, 64); err == nil {
		return f
	}
	if ref, ok := parseEntityRef(token); ok {
		return ref
	}
	if token == "principal" {
		return in.Principal
	}
	if token == "resource" {
		return in.Resource
	}
	if token == "context" {
		return in.Context
	}
	var root any
	var rest string
	switch {
	case strings.HasPrefix(token, "principal."):
		if rec, ok := in.Entities[in.Principal.Key()]; ok {
			root = rec.Attrs
		} else {
			root = map[string]any{}
		}
		rest = token[len("principal."):]
	case strings.HasPrefix(token, "resource."):
		if rec, ok := in.Entities[in.Resource.Key()]; ok {
			root = rec.Attrs
		} else {
			root = map[string]any{}
		}
		rest = token[len("resource."):]
	case strings.HasPrefix(token, "context."):
		root = in.Context
		rest = token[len("context."):]
	default:
		return token
	}
	cur := root
	for _, seg := range strings.Split(rest, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[seg]
	}
	return unwrapCedarAttr(cur)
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

func compareVals(lhs, rhs any, op string) bool {
	if op == "==" {
		return valuesEqual(lhs, rhs)
	}
	if op == "!=" {
		return !valuesEqual(lhs, rhs)
	}
	lf, lNum := toNum(lhs)
	rf, rNum := toNum(rhs)
	if lNum && rNum {
		switch op {
		case ">":
			return lf > rf
		case ">=":
			return lf >= rf
		case "<":
			return lf < rf
		case "<=":
			return lf <= rf
		}
	}
	ls, rs := fmt.Sprint(lhs), fmt.Sprint(rhs)
	switch op {
	case ">":
		return ls > rs
	case ">=":
		return ls >= rs
	case "<":
		return ls < rs
	case "<=":
		return ls <= rs
	}
	return false
}

func valuesEqual(a, b any) bool {
	if ar, ok := a.(EntityRef); ok {
		if br, ok2 := b.(EntityRef); ok2 {
			return ar.Key() == br.Key()
		}
	}
	if af, okA := toNum(a); okA {
		if bf, okB := toNum(b); okB {
			return af == bf
		}
	}
	return fmt.Sprint(a) == fmt.Sprint(b)
}

func toNum(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	}
	return 0, false
}

func parseEntityRef(s string) (EntityRef, bool) {
	s = strings.TrimSpace(s)
	idx := strings.Index(s, "::")
	if idx <= 0 {
		return EntityRef{}, false
	}
	et := strings.TrimSpace(s[:idx])
	id := strings.Trim(strings.TrimSpace(s[idx+2:]), `"'`)
	if et == "" || id == "" {
		return EntityRef{}, false
	}
	return EntityRef{EntityType: et, EntityID: id}, true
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

func splitTopLevelComma(s string) []string {
	var out []string
	var cur strings.Builder
	depth := 0
	inStr := byte(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr != 0 {
			if c == inStr && (i == 0 || s[i-1] != '\\') {
				inStr = 0
			}
			cur.WriteByte(c)
			continue
		}
		if c == '"' || c == '\'' {
			inStr = c
			cur.WriteByte(c)
			continue
		}
		if c == '(' || c == '[' || c == '{' {
			depth++
		} else if c == ')' || c == ']' || c == '}' {
			depth--
		} else if c == ',' && depth == 0 {
			out = append(out, cur.String())
			cur.Reset()
			continue
		}
		cur.WriteByte(c)
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func splitOpOutsideQuotes(s, op string) []string {
	var out []string
	var cur strings.Builder
	inStr := byte(0)
	depth := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr != 0 {
			if c == inStr && (i == 0 || s[i-1] != '\\') {
				inStr = 0
			}
			cur.WriteByte(c)
			continue
		}
		if c == '"' || c == '\'' {
			inStr = c
			cur.WriteByte(c)
			continue
		}
		if c == '(' || c == '[' {
			depth++
		} else if c == ')' || c == ']' {
			depth--
		}
		if depth == 0 && i+len(op) <= len(s) && s[i:i+len(op)] == op {
			out = append(out, cur.String())
			cur.Reset()
			i += len(op) - 1
			continue
		}
		cur.WriteByte(c)
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func splitWordOutsideQuotes(s, word string) []string {
	var out []string
	var cur strings.Builder
	inStr := byte(0)
	depth := 0
	wl := len(word)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr != 0 {
			if c == inStr && (i == 0 || s[i-1] != '\\') {
				inStr = 0
			}
			cur.WriteByte(c)
			continue
		}
		if c == '"' || c == '\'' {
			inStr = c
			cur.WriteByte(c)
			continue
		}
		if c == '(' || c == '[' {
			depth++
		} else if c == ')' || c == ']' {
			depth--
		}
		if depth == 0 && i+wl <= len(s) && s[i:i+wl] == word {
			prevOK := i == 0 || s[i-1] == ' ' || s[i-1] == '\t' || s[i-1] == ')'
			nextOK := i+wl == len(s) || s[i+wl] == ' ' || s[i+wl] == '\t' || s[i+wl] == '(' || s[i+wl] == '['
			if prevOK && nextOK {
				out = append(out, cur.String())
				cur.Reset()
				i += wl - 1
				continue
			}
		}
		cur.WriteByte(c)
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func nonEmpty(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}
