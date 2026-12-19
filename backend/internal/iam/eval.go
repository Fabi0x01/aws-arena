package iam

import (
	"context"
	"fmt"
	"net/netip"
	"path"
	"strings"
	"sync"
)

type sessionSnapshot struct {
	principals       map[string]Principal
	policies         map[string]PolicyDoc
	resourcePolicies map[string]PolicyDoc
}

// Evaluator enforces AWS IAM policy evaluation in official order with synchronous invalidation.
type Evaluator struct {
	store        *Store
	mgmtAccounts map[string]string // sessionID -> management account ID ("*" fallback for legacy callers)
	mu           sync.RWMutex
	cache        map[string]*sessionSnapshot
}

func NewEvaluator(store *Store) *Evaluator {
	return &Evaluator{
		store:        store,
		mgmtAccounts: make(map[string]string),
		cache:        make(map[string]*sessionSnapshot),
	}
}

func (e *Evaluator) SetManagementAccountID(accountID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.mgmtAccounts["*"] = accountID
}

func (e *Evaluator) Invalidate(sessionID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.cache, sessionID)
	delete(e.mgmtAccounts, sessionID)
}

func (e *Evaluator) snapshot(ctx context.Context, sessionID string) *sessionSnapshot {
	e.mu.RLock()
	snap, ok := e.cache[sessionID]
	e.mu.RUnlock()
	if ok {
		return snap
	}
	fresh := &sessionSnapshot{
		principals:       map[string]Principal{},
		policies:         map[string]PolicyDoc{},
		resourcePolicies: map[string]PolicyDoc{},
	}
	if ps, err := e.store.ListPrincipals(ctx, sessionID, ""); err == nil {
		for _, p := range ps {
			fresh.principals[p.ARN] = p
		}
	}
	if pols, err := e.store.ListPolicies(ctx, sessionID); err == nil {
		for _, p := range pols {
			fresh.policies[p.ARN] = p.Document
		}
	}
	if rps, err := e.store.ListResourcePolicies(ctx, sessionID); err == nil {
		fresh.resourcePolicies = rps
	}
	e.mu.Lock()
	e.cache[sessionID] = fresh
	e.mu.Unlock()
	return fresh
}

// Evaluate applies the exact 8-step AWS policy evaluation order:
// 1. Explicit Deny -> 2. SCP (member accounts) -> 3. VPCE Policy -> 4. Resource Policy ->
// 5. Permissions Boundary -> 6. Session Policy -> 7. Identity Policy -> 8. Implicit Deny.
func (e *Evaluator) Evaluate(ctx context.Context, sessionID string, req EvalRequest) EvalDecision {
	snap := e.snapshot(ctx, sessionID)

	lookupARN := req.PrincipalARN
	if req.ParentPrincipalARN != "" {
		lookupARN = req.ParentPrincipalARN
	}
	identityDocs, boundaryDoc, principal := collectIdentityDocs(snap, lookupARN)
	resDocs := collectResourcePolicies(snap.resourcePolicies, req.Resource, req.AccountID)
	vpceDoc := findVPCEPolicy(snap.resourcePolicies, req.SourceVpce)

	vars := buildVars(req)

	mgmtAcct := req.ManagementAccountID
	if mgmtAcct == "" {
		e.mu.RLock()
		mgmtAcct = e.mgmtAccounts[sessionID]
		if mgmtAcct == "" {
			mgmtAcct = e.mgmtAccounts["*"]
		}
		e.mu.RUnlock()
	}

	levels := req.SCPLevels
	if len(levels) == 0 && len(req.SCPs) > 0 {
		levels = [][]PolicyDoc{req.SCPs}
	}
	scpsApply := len(levels) > 0 && req.AccountID != mgmtAcct

	// Step 1: Explicit Deny across all applicable policies.
	// Identity, SCP, boundary, and session policies omit Principal; resource/VPCE policies scope Deny by Principal.
	identityDeny := make([]PolicyDoc, 0, len(identityDocs)+2)
	identityDeny = append(identityDeny, identityDocs...)
	if scpsApply {
		for _, lvl := range levels {
			identityDeny = append(identityDeny, lvl...)
		}
	}
	if boundaryDoc != nil {
		identityDeny = append(identityDeny, *boundaryDoc)
	}
	if req.SessionPolicy != nil {
		identityDeny = append(identityDeny, *req.SessionPolicy)
	}
	for _, doc := range identityDeny {
		if matchesEffect(doc, "Deny", req, vars, false) {
			return EvalDecision{Allowed: false, MatchedSource: "explicit_deny", Reason: "explicit deny in policy"}
		}
	}
	for _, doc := range resDocs {
		if matchesEffect(doc, "Deny", req, vars, true) {
			return EvalDecision{Allowed: false, MatchedSource: "explicit_deny", Reason: "explicit deny in resource policy"}
		}
	}
	if vpceDoc != nil && matchesEffect(*vpceDoc, "Deny", req, vars, true) {
		return EvalDecision{Allowed: false, MatchedSource: "explicit_deny", Reason: "explicit deny in VPC endpoint policy"}
	}

	// Step 2: Organizations SCPs (member accounts only; management account bypasses SCP).
	// Every hierarchy level (Root -> OU -> Account) must contain an Allow (empty level fails closed).
	if scpsApply {
		for _, lvl := range levels {
			if !anyAllow(lvl, req, vars, false) {
				return EvalDecision{Allowed: false, MatchedSource: "scp_deny", Reason: "denied by organization SCP"}
			}
		}
	}

	// Step 3: VPC Endpoint Policy (when call arrived via VPCE).
	if req.ViaVPCE && vpceDoc != nil {
		if !matchesEffect(*vpceDoc, "Allow", req, vars, true) {
			return EvalDecision{Allowed: false, MatchedSource: "vpce_deny", Reason: "denied by VPC endpoint policy"}
		}
	}

	// Root user inside the same account is allowed unless explicitly denied above or blocked by SCP/VPCE.
	if strings.HasSuffix(req.PrincipalARN, ":root") && extractARNAccount(req.PrincipalARN) == req.AccountID && req.AccountID != "" {
		return EvalDecision{Allowed: true, MatchedSource: "root_allow", Reason: "allowed as account root"}
	}

	// Step 4: Resource-based policy check (can grant allow directly for same/cross-account).
	resourceAllow := anyAllow(resDocs, req, vars, true)

	// Step 5: Permissions Boundary (if set on principal).
	if boundaryDoc != nil {
		if !matchesEffect(*boundaryDoc, "Allow", req, vars, false) {
			return EvalDecision{Allowed: false, MatchedSource: "boundary_deny", Reason: "not allowed by permissions boundary"}
		}
	}

	// Step 6: Session Policy (from sts:AssumeRole).
	if req.SessionPolicy != nil {
		if !matchesEffect(*req.SessionPolicy, "Allow", req, vars, false) {
			return EvalDecision{Allowed: false, MatchedSource: "session_deny", Reason: "not allowed by session policy"}
		}
	}

	// Step 7: Identity-based policies (user/role inline + managed + groups).
	identityAllow := anyAllow(identityDocs, req, vars, false)

	// Same-account allow if either identity OR resource policy allows; cross-account needs both (except role trust handled in STS).
	callerAcct := ""
	if principal != nil {
		callerAcct = principal.AccountID
	} else if parts := strings.Split(req.PrincipalARN, ":"); len(parts) >= 5 {
		callerAcct = parts[4]
	}
	sameAccount := callerAcct != "" && callerAcct == req.AccountID
	if resourceAllow && (sameAccount || identityAllow) {
		return EvalDecision{Allowed: true, MatchedSource: "resource_policy", Reason: "allowed by resource-based policy"}
	}
	if identityAllow && sameAccount {
		return EvalDecision{Allowed: true, MatchedSource: "identity_policy", Reason: "allowed by identity-based policy"}
	}

	// Step 8: Implicit Deny.
	return EvalDecision{Allowed: false, MatchedSource: "implicit_deny", Reason: "no matching allow statement"}
}

// EvaluateTrustPolicy evaluates a role's AssumeRolePolicyDocument against a non-federated caller.
func EvaluateTrustPolicy(trust *PolicyDoc, callerARN, action string, ctxMap map[string]string) bool {
	return evalTrustPolicy(trust, callerARN, action, ctxMap, false)
}

// EvaluateFederatedTrustPolicy evaluates a role's AssumeRolePolicyDocument strictly against Principal.Federated.
func EvaluateFederatedTrustPolicy(trust *PolicyDoc, federatedARN, action string, ctxMap map[string]string) bool {
	return evalTrustPolicy(trust, federatedARN, action, ctxMap, true)
}

func evalTrustPolicy(trust *PolicyDoc, callerARN, action string, ctxMap map[string]string, federatedOnly bool) bool {
	if trust == nil || len(trust.Statement) == 0 {
		return false
	}
	req := EvalRequest{
		AccountID:    extractARNAccount(callerARN),
		PrincipalARN: callerARN,
		Action:       action,
		Resource:     "*",
		Context:      ctxMap,
	}
	vars := buildVars(req)
	if matchesEffectMode(*trust, "Deny", req, vars, true, federatedOnly) {
		return false
	}
	return matchesEffectMode(*trust, "Allow", req, vars, true, federatedOnly)
}

func extractARNAccount(arn string) string {
	parts := strings.Split(arn, ":")
	if len(parts) >= 5 && parts[0] == "arn" {
		return parts[4]
	}
	return ""
}

func collectIdentityDocs(snap *sessionSnapshot, principalARN string) ([]PolicyDoc, *PolicyDoc, *Principal) {
	lookupARN := normalizePrincipalARN(principalARN)
	p, ok := snap.principals[lookupARN]
	if !ok {
		return nil, nil, nil
	}
	var docs []PolicyDoc
	for _, d := range p.InlinePolicies {
		docs = append(docs, d)
	}
	for _, polARN := range p.AttachedPolicies {
		if extractARNAccount(polARN) != p.AccountID {
			continue
		}
		if d, ok := snap.policies[polARN]; ok {
			docs = append(docs, d)
		}
	}
	for _, gARN := range p.Groups {
		if g, ok := snap.principals[gARN]; ok && g.AccountID == p.AccountID {
			for _, d := range g.InlinePolicies {
				docs = append(docs, d)
			}
			for _, polARN := range g.AttachedPolicies {
				if extractARNAccount(polARN) != p.AccountID {
					continue
				}
				if d, ok := snap.policies[polARN]; ok {
					docs = append(docs, d)
				}
			}
		}
	}
	var boundary *PolicyDoc
	if p.PermissionsBoundary != "" {
		if extractARNAccount(p.PermissionsBoundary) != p.AccountID {
			boundary = &PolicyDoc{}
		} else if d, ok := snap.policies[p.PermissionsBoundary]; ok {
			b := d
			boundary = &b
		} else {
			// Fail closed if a referenced permissions boundary policy is missing.
			boundary = &PolicyDoc{}
		}
	}
	cp := p
	return docs, boundary, &cp
}

func normalizePrincipalARN(arn string) string {
	// Convert arn:aws:sts::111111111111:assumed-role/RoleName/SessionName -> arn:aws:iam::111111111111:role/RoleName
	if strings.Contains(arn, ":sts::") && strings.Contains(arn, ":assumed-role/") {
		parts := strings.SplitN(arn, ":assumed-role/", 2)
		acctParts := strings.Split(parts[0], ":")
		roleParts := strings.SplitN(parts[1], "/", 2)
		if len(acctParts) >= 5 && len(roleParts) >= 1 {
			return fmt.Sprintf("arn:aws:iam::%s:role/%s", acctParts[4], roleParts[0])
		}
	}
	return arn
}

func collectResourcePolicies(all map[string]PolicyDoc, resource, accountID string) []PolicyDoc {
	var docs []PolicyDoc
	for arn, doc := range all {
		if strings.Contains(arn, ":vpc-endpoint/") {
			continue
		}
		if strings.HasPrefix(arn, "arn:aws:s3:::") {
			if resource == arn || strings.HasPrefix(resource, arn+"/") {
				docs = append(docs, doc)
			}
			continue
		}
		if strings.HasPrefix(arn, "arn:aws:s3::") {
			rest := strings.TrimPrefix(arn, "arn:aws:s3::")
			acct, bucket, ok := strings.Cut(rest, ":")
			if ok && acct == accountID && bucket != "" {
				unscoped := "arn:aws:s3:::" + bucket
				if resource == unscoped || strings.HasPrefix(resource, unscoped+"/") {
					docs = append(docs, doc)
				}
			}
			continue
		}
		if resource == arn {
			docs = append(docs, doc)
		}
	}
	return docs
}

func findVPCEPolicy(all map[string]PolicyDoc, vpceID string) *PolicyDoc {
	if vpceID == "" {
		return nil
	}
	for arn, doc := range all {
		if strings.HasSuffix(arn, ":vpc-endpoint/"+vpceID) || arn == vpceID {
			cp := doc
			return &cp
		}
	}
	return nil
}

func buildVars(req EvalRequest) map[string]string {
	v := map[string]string{}
	for k, val := range req.Context {
		v[strings.ToLower(k)] = val
	}
	if req.PrincipalARN != "" {
		v["aws:principalarn"] = req.PrincipalARN
	}
	if pa := extractARNAccount(req.PrincipalARN); pa != "" {
		v["aws:principalaccount"] = pa
	}
	if idx := strings.LastIndex(req.PrincipalARN, ":user/"); idx >= 0 {
		v["aws:username"] = req.PrincipalARN[idx+len(":user/"):]
	}
	return v
}

func anyAllow(docs []PolicyDoc, req EvalRequest, vars map[string]string, checkPrincipal bool) bool {
	for _, doc := range docs {
		if matchesEffect(doc, "Allow", req, vars, checkPrincipal) {
			return true
		}
	}
	return false
}

func matchesEffect(doc PolicyDoc, effect string, req EvalRequest, vars map[string]string, checkPrincipal bool) bool {
	return matchesEffectMode(doc, effect, req, vars, checkPrincipal, false)
}

func matchesEffectMode(doc PolicyDoc, effect string, req EvalRequest, vars map[string]string, checkPrincipal, federatedOnly bool) bool {
	for _, st := range doc.Statement {
		if !strings.EqualFold(st.Effect, effect) {
			continue
		}
		if checkPrincipal && st.Principal != nil && !matchPrincipalMode(st.Principal, req.PrincipalARN, req.AccountID, federatedOnly) {
			continue
		}
		if !matchAction(st, req.Action) {
			continue
		}
		if !matchResource(st, req.Resource, vars) {
			continue
		}
		if !matchConditions(st.Condition, vars, effect) {
			continue
		}
		return true
	}
	return false
}

func matchPrincipalMode(raw any, principalARN, accountID string, federatedOnly bool) bool {
	switch p := raw.(type) {
	case string:
		if federatedOnly {
			return false
		}
		return p == "*" || p == principalARN
	case map[string]any:
		if federatedOnly {
			if fedP, ok := p["Federated"]; ok && matchFederatedPrincipal(fedP, principalARN) {
				return true
			}
			return false
		}
		if awsP, ok := p["AWS"]; ok && matchPrincipalValue(awsP, principalARN, accountID) {
			return true
		}
		if svcP, ok := p["Service"]; ok && matchPrincipalValue(svcP, principalARN, accountID) {
			return true
		}
	}
	return false
}

func matchFederatedPrincipal(raw any, principalARN string) bool {
	switch v := raw.(type) {
	case string:
		return v == "*" || v == principalARN
	case []any:
		for _, item := range v {
			if matchFederatedPrincipal(item, principalARN) {
				return true
			}
		}
	case []string:
		for _, item := range v {
			if item == "*" || item == principalARN {
				return true
			}
		}
	}
	return false
}

func matchPrincipalValue(raw any, principalARN, accountID string) bool {
	switch v := raw.(type) {
	case string:
		if v == "*" || v == principalARN || v == normalizePrincipalARN(principalARN) {
			return true
		}
		if callerAcct := extractARNAccount(principalARN); callerAcct != "" {
			return v == callerAcct || v == "arn:aws:iam::"+callerAcct+":root"
		}
		return false
	case []any:
		for _, item := range v {
			if matchPrincipalValue(item, principalARN, accountID) {
				return true
			}
		}
	case []string:
		for _, item := range v {
			if matchPrincipalValue(item, principalARN, accountID) {
				return true
			}
		}
	}
	return false
}

func matchAction(st Statement, action string) bool {
	actLower := strings.ToLower(action)
	if len(st.NotAction) > 0 {
		for _, na := range st.NotAction {
			if wildcardMatch(strings.ToLower(na), actLower) {
				return false
			}
		}
		return true
	}
	for _, a := range st.Action {
		if wildcardMatch(strings.ToLower(a), actLower) {
			return true
		}
	}
	return false
}

func matchResource(st Statement, resource string, vars map[string]string) bool {
	if len(st.NotResource) > 0 {
		for _, nr := range st.NotResource {
			if wildcardMatch(substVars(nr, vars), resource) {
				return false
			}
		}
		return true
	}
	if len(st.Resource) == 0 {
		return true
	}
	for _, r := range st.Resource {
		if wildcardMatch(substVars(r, vars), resource) {
			return true
		}
	}
	return false
}

func substVars(s string, vars map[string]string) string {
	for k, v := range vars {
		s = strings.ReplaceAll(s, "${"+k+"}", v)
	}
	return s
}

func matchConditions(conds map[string]map[string]any, vars map[string]string, effect string) bool {
	for op, kv := range conds {
		for key, expected := range kv {
			actual, exists := vars[strings.ToLower(key)]
			if !evalConditionOp(op, actual, exists, expected, effect) {
				return false
			}
		}
	}
	return true
}

func evalConditionOp(op, actual string, exists bool, expected any, effect string) bool {
	vals := toStringSlice(expected)
	switch op {
	case "StringEquals":
		if !exists {
			return false
		}
		for _, v := range vals {
			if actual == v {
				return true
			}
		}
		return false
	case "StringNotEquals":
		if !exists {
			return false
		}
		for _, v := range vals {
			if actual == v {
				return false
			}
		}
		return true
	case "StringLike", "ArnLike":
		if !exists {
			return false
		}
		for _, v := range vals {
			if wildcardMatch(v, actual) {
				return true
			}
		}
		return false
	case "Bool":
		if !exists {
			return false
		}
		for _, v := range vals {
			if strings.EqualFold(actual, v) {
				return true
			}
		}
		return false
	case "Null":
		isNull := !exists || actual == ""
		for _, v := range vals {
			if (strings.EqualFold(v, "true") && isNull) || (strings.EqualFold(v, "false") && !isNull) {
				return true
			}
		}
		return false
	case "IpAddress":
		if !exists {
			return false
		}
		addr, err := netip.ParseAddr(actual)
		if err != nil {
			return false
		}
		for _, v := range vals {
			if p, err := netip.ParsePrefix(v); err == nil && p.Contains(addr) {
				return true
			}
		}
		return false
	default:
		// Fail closed on explicit Deny statements for unsupported condition operators.
		return strings.EqualFold(effect, "Deny")
	}
}

func toStringSlice(raw any) []string {
	switch v := raw.(type) {
	case string:
		return []string{v}
	case bool:
		if v {
			return []string{"true"}
		}
		return []string{"false"}
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			out = append(out, fmt.Sprint(item))
		}
		return out
	case []string:
		return v
	default:
		return []string{fmt.Sprint(v)}
	}
}

func wildcardMatch(pattern, value string) bool {
	if pattern == "*" {
		return true
	}
	// path.Match treats '/' specially; use recursive globbing for ARNs/actions.
	if !strings.Contains(pattern, "/") && !strings.Contains(value, "/") {
		ok, _ := path.Match(pattern, value)
		return ok
	}
	return globMatch(pattern, value)
}

func globMatch(pat, val string) bool {
	pIdx, vIdx, starIdx, matchIdx := 0, 0, -1, 0
	for vIdx < len(val) {
		if pIdx < len(pat) && (pat[pIdx] == '?' || pat[pIdx] == val[vIdx]) {
			pIdx++
			vIdx++
		} else if pIdx < len(pat) && pat[pIdx] == '*' {
			starIdx = pIdx
			matchIdx = vIdx
			pIdx++
		} else if starIdx != -1 {
			pIdx = starIdx + 1
			matchIdx++
			vIdx = matchIdx
		} else {
			return false
		}
	}
	for pIdx < len(pat) && pat[pIdx] == '*' {
		pIdx++
	}
	return pIdx == len(pat)
}
