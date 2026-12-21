package cfn

import (
	"encoding/base64"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type evalCtx struct {
	stackID    string
	stackName  string
	accountID  string
	region     string
	params     map[string]any
	mappings   map[string]any
	conditions map[string]bool
	resources  map[string]*StackResource
	imports    map[string]string
}

var noValueSentinel = struct{}{}

func (ec *evalCtx) resolve(v any) any {
	switch tv := v.(type) {
	case map[string]any:
		if len(tv) == 1 {
			if ref, ok := tv["Ref"]; ok {
				return ec.evalRef(fmt.Sprint(ref))
			}
			if ga, ok := tv["Fn::GetAtt"]; ok {
				return ec.evalGetAtt(ga)
			}
			if sub, ok := tv["Fn::Sub"]; ok {
				return ec.evalSub(sub)
			}
			if j, ok := tv["Fn::Join"]; ok {
				if arr, ok := j.([]any); ok && len(arr) == 2 {
					delim := fmt.Sprint(ec.resolve(arr[0]))
					items := ec.resolve(arr[1])
					if list, ok := items.([]any); ok {
						parts := make([]string, 0, len(list))
						for _, it := range list {
							if it == noValueSentinel || it == nil {
								continue
							}
							parts = append(parts, fmt.Sprint(it))
						}
						return strings.Join(parts, delim)
					}
				}
				return ""
			}
			if sel, ok := tv["Fn::Select"]; ok {
				if arr, ok := sel.([]any); ok && len(arr) == 2 {
					idx, _ := strconv.Atoi(fmt.Sprint(ec.resolve(arr[0])))
					if list, ok := ec.resolve(arr[1]).([]any); ok && idx >= 0 && idx < len(list) {
						return list[idx]
					}
				}
				return nil
			}
			if sp, ok := tv["Fn::Split"]; ok {
				if arr, ok := sp.([]any); ok && len(arr) == 2 {
					delim := fmt.Sprint(ec.resolve(arr[0]))
					s := fmt.Sprint(ec.resolve(arr[1]))
					parts := strings.Split(s, delim)
					out := make([]any, len(parts))
					for i, p := range parts {
						out[i] = p
					}
					return out
				}
				return []any{}
			}
			if iff, ok := tv["Fn::If"]; ok {
				if arr, ok := iff.([]any); ok && len(arr) == 3 {
					condName := fmt.Sprint(arr[0])
					if ec.conditions[condName] {
						return ec.resolve(arr[1])
					}
					return ec.resolve(arr[2])
				}
				return nil
			}
			if fim, ok := tv["Fn::FindInMap"]; ok {
				if arr, ok := fim.([]any); ok && len(arr) == 3 {
					mName := fmt.Sprint(ec.resolve(arr[0]))
					top := fmt.Sprint(ec.resolve(arr[1]))
					sec := fmt.Sprint(ec.resolve(arr[2]))
					if topM, ok := ec.mappings[mName].(map[string]any); ok {
						if secM, ok := topM[top].(map[string]any); ok {
							return ec.resolve(secM[sec])
						}
					}
				}
				return ""
			}
			if imp, ok := tv["Fn::ImportValue"]; ok {
				name := fmt.Sprint(ec.resolve(imp))
				return ec.imports[name]
			}
			if b64, ok := tv["Fn::Base64"]; ok {
				s := fmt.Sprint(ec.resolve(b64))
				return base64.StdEncoding.EncodeToString([]byte(s))
			}
			if eq, ok := tv["Fn::Equals"]; ok {
				if arr, ok := eq.([]any); ok && len(arr) == 2 {
					return fmt.Sprint(ec.resolve(arr[0])) == fmt.Sprint(ec.resolve(arr[1]))
				}
				return false
			}
			if not, ok := tv["Fn::Not"]; ok {
				if arr, ok := not.([]any); ok && len(arr) == 1 {
					return !ec.evalCondExpr(arr[0])
				}
				return false
			}
			if and, ok := tv["Fn::And"]; ok {
				if arr, ok := and.([]any); ok {
					for _, x := range arr {
						if !ec.evalCondExpr(x) {
							return false
						}
					}
					return true
				}
			}
			if or, ok := tv["Fn::Or"]; ok {
				if arr, ok := or.([]any); ok {
					for _, x := range arr {
						if ec.evalCondExpr(x) {
							return true
						}
					}
					return false
				}
			}
		}
		out := make(map[string]any, len(tv))
		for k, val := range tv {
			rv := ec.resolve(val)
			if rv == noValueSentinel {
				continue
			}
			out[k] = rv
		}
		return out
	case []any:
		out := make([]any, 0, len(tv))
		for _, elem := range tv {
			rv := ec.resolve(elem)
			if rv == noValueSentinel {
				continue
			}
			out = append(out, rv)
		}
		return out
	default:
		return v
	}
}

func (ec *evalCtx) evalCondExpr(v any) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	if m, ok := v.(map[string]any); ok {
		if c, ok := m["Condition"]; ok {
			return ec.conditions[fmt.Sprint(c)]
		}
	}
	rv := ec.resolve(v)
	if b, ok := rv.(bool); ok {
		return b
	}
	return fmt.Sprint(rv) == "true"
}

func (ec *evalCtx) evalRef(name string) any {
	switch name {
	case "AWS::AccountId":
		return ec.accountID
	case "AWS::Region":
		return ec.region
	case "AWS::StackName":
		return ec.stackName
	case "AWS::StackId":
		return ec.stackID
	case "AWS::Partition":
		return "aws"
	case "AWS::URLSuffix":
		return "amazonaws.com"
	case "AWS::NoValue":
		return noValueSentinel
	}
	if p, ok := ec.params[name]; ok {
		return p
	}
	if r, ok := ec.resources[name]; ok {
		return r.PhysicalResourceId
	}
	return name
}

func (ec *evalCtx) evalGetAtt(ga any) any {
	var logical, attr string
	switch v := ga.(type) {
	case []any:
		if len(v) >= 2 {
			logical = fmt.Sprint(ec.resolve(v[0]))
			attr = fmt.Sprint(ec.resolve(v[1]))
		}
	case string:
		if idx := strings.IndexByte(v, '.'); idx > 0 {
			logical, attr = v[:idx], v[idx+1:]
		}
	}
	if r, ok := ec.resources[logical]; ok && r.Attrs != nil {
		if val, exists := r.Attrs[attr]; exists {
			return val
		}
	}
	if r, ok := ec.resources[logical]; ok {
		return r.PhysicalResourceId
	}
	return ""
}

var subVarRe = regexp.MustCompile(`\$\{([^}]+)\}`)

func (ec *evalCtx) evalSub(sub any) string {
	var pattern string
	localVars := map[string]any{}
	switch v := sub.(type) {
	case string:
		pattern = v
	case []any:
		if len(v) >= 1 {
			pattern = fmt.Sprint(v[0])
		}
		if len(v) >= 2 {
			if m, ok := v[1].(map[string]any); ok {
				for k, val := range m {
					localVars[k] = ec.resolve(val)
				}
			}
		}
	}
	return subVarRe.ReplaceAllStringFunc(pattern, func(match string) string {
		inner := match[2 : len(match)-1]
		if strings.HasPrefix(inner, "!") {
			return "${" + inner[1:] + "}"
		}
		if lv, ok := localVars[inner]; ok {
			return fmt.Sprint(lv)
		}
		if strings.Contains(inner, ".") {
			return fmt.Sprint(ec.evalGetAtt(inner))
		}
		return fmt.Sprint(ec.evalRef(inner))
	})
}

func topoSort(resources map[string]TemplateResource) ([]string, error) {
	deps := make(map[string]map[string]bool, len(resources))
	for id, res := range resources {
		d := map[string]bool{}
		switch v := res.DependsOn.(type) {
		case string:
			if _, ok := resources[v]; ok {
				d[v] = true
			}
		case []any:
			for _, item := range v {
				s := fmt.Sprint(item)
				if _, ok := resources[s]; ok {
					d[s] = true
				}
			}
		}
		collectRefs(res.Properties, resources, id, d)
		deps[id] = d
	}

	var order []string
	visited := map[string]int{} // 0=unvisited, 1=visiting, 2=done

	keys := make([]string, 0, len(resources))
	for k := range resources {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var visit func(id string) error
	visit = func(id string) error {
		switch visited[id] {
		case 2:
			return nil
		case 1:
			return fmt.Errorf("circular dependency detected involving %s", id)
		}
		visited[id] = 1
		depKeys := make([]string, 0, len(deps[id]))
		for dk := range deps[id] {
			depKeys = append(depKeys, dk)
		}
		sort.Strings(depKeys)
		for _, dk := range depKeys {
			if err := visit(dk); err != nil {
				return err
			}
		}
		visited[id] = 2
		order = append(order, id)
		return nil
	}

	for _, k := range keys {
		if err := visit(k); err != nil {
			return nil, err
		}
	}
	return order, nil
}

func collectRefs(v any, all map[string]TemplateResource, self string, out map[string]bool) {
	switch tv := v.(type) {
	case map[string]any:
		if ref, ok := tv["Ref"].(string); ok {
			if ref != self {
				if _, exists := all[ref]; exists {
					out[ref] = true
				}
			}
			return
		}
		if ga, ok := tv["Fn::GetAtt"]; ok {
			var logical string
			if arr, ok := ga.([]any); ok && len(arr) >= 1 {
				logical = fmt.Sprint(arr[0])
			} else if s, ok := ga.(string); ok {
				if idx := strings.IndexByte(s, '.'); idx > 0 {
					logical = s[:idx]
				}
			}
			if logical != self {
				if _, exists := all[logical]; exists {
					out[logical] = true
				}
			}
			return
		}
		if sub, ok := tv["Fn::Sub"]; ok {
			pat := ""
			if s, ok := sub.(string); ok {
				pat = s
			} else if arr, ok := sub.([]any); ok && len(arr) >= 1 {
				pat = fmt.Sprint(arr[0])
				if len(arr) >= 2 {
					collectRefs(arr[1], all, self, out)
				}
			}
			for _, m := range subVarRe.FindAllStringSubmatch(pat, -1) {
				inner := m[1]
				if strings.HasPrefix(inner, "!") {
					continue
				}
				if idx := strings.IndexByte(inner, '.'); idx > 0 {
					inner = inner[:idx]
				}
				if inner != self {
					if _, exists := all[inner]; exists {
						out[inner] = true
					}
				}
			}
			return
		}
		for _, val := range tv {
			collectRefs(val, all, self, out)
		}
	case []any:
		for _, elem := range tv {
			collectRefs(elem, all, self, out)
		}
	}
}
