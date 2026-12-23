package iam

import (
	"context"
	"fmt"
	"math"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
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
	var vpceDoc *PolicyDoc
	if req.ViaVPCE {
		vpceDoc = findVPCEPolicy(snap.resourcePolicies, req.SourceVpce)
	}

	vars := buildVars(req, principal)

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
	callerAcct := ""
	if principal != nil {
		callerAcct = principal.AccountID
	} else if acct := extractARNAccount(req.PrincipalARN); acct != "" {
		callerAcct = acct
	}
	scpAcct := callerAcct
	if scpAcct == "" {
		scpAcct = req.AccountID
	}
	scpsApply := len(levels) > 0 && scpAcct != mgmtAcct
	rcpsApply := len(req.RCPLevels) > 0 && req.AccountID != "" && req.AccountID != mgmtAcct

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
	if rcpsApply {
		for _, lvl := range req.RCPLevels {
			for _, doc := range lvl {
				if matchesEffect(doc, "Deny", req, vars, true) {
					return EvalDecision{Allowed: false, MatchedSource: "explicit_deny", Reason: "explicit deny in organization RCP"}
				}
			}
		}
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

	// Step 2b: Organizations RCPs (resource account member only; management account bypasses RCP).
	if rcpsApply {
		for _, lvl := range req.RCPLevels {
			if !anyAllow(lvl, req, vars, true) {
				return EvalDecision{Allowed: false, MatchedSource: "rcp_deny", Reason: "denied by organization RCP"}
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

	// Step 4: Resource-based policy check.
	// Split direct allows (specific principal ARN, "*", or NotPrincipal) from delegated allows (:root / bare account ID).
	resourceAllowDirect := anyAllowDirect(resDocs, req, vars)
	resourceAllowDelegated := anyAllow(resDocs, req, vars, true)
	sameAccount := callerAcct != "" && callerAcct == req.AccountID
	isCallerRoot := strings.HasSuffix(req.PrincipalARN, ":root") && callerAcct != "" && callerAcct == extractARNAccount(req.PrincipalARN)

	// In real AWS, a same-account resource-based policy directly granting access to the principal
	// is NOT blocked by a permissions boundary (explicit denies / SCPs / VPCE policies still apply above).
	if resourceAllowDirect && sameAccount && req.SessionPolicy == nil {
		return EvalDecision{Allowed: true, MatchedSource: "resource_policy", Reason: "allowed by resource-based policy"}
	}

	// Step 5: Permissions Boundary (if set on principal).
	if boundaryDoc != nil {
		if !matchesEffect(*boundaryDoc, "Allow", req, vars, false) {
			return EvalDecision{Allowed: false, MatchedSource: "boundary_deny", Reason: "not allowed by permissions boundary"}
		}
	}

	// Step 6: Session Policy (from sts:AssumeRole / sts:GetFederationToken).
	if req.SessionPolicy != nil {
		if !matchesEffect(*req.SessionPolicy, "Allow", req, vars, false) {
			return EvalDecision{Allowed: false, MatchedSource: "session_deny", Reason: "not allowed by session policy"}
		}
	}

	// Step 7: Identity-based policies (user/role inline + managed + groups).
	identityAllow := anyAllow(identityDocs, req, vars, false)

	// Same-account allow if identity policy allows OR resource policy directly allows.
	// Delegated resource allow (:root / bare account ID) always requires identity allow for non-root callers.
	// Cross-account requires both resource policy allow AND identity policy allow (except caller account :root).
	if resourceAllowDirect && (sameAccount || identityAllow || isCallerRoot || isServicePrincipal(req.PrincipalARN)) {
		return EvalDecision{Allowed: true, MatchedSource: "resource_policy", Reason: "allowed by resource-based policy"}
	}
	if resourceAllowDelegated && (identityAllow || isCallerRoot) {
		return EvalDecision{Allowed: true, MatchedSource: "resource_policy", Reason: "allowed by resource-based policy"}
	}
	if identityAllow && sameAccount {
		return EvalDecision{Allowed: true, MatchedSource: "identity_policy", Reason: "allowed by identity-based policy"}
	}

	// Step 8: Implicit Deny.
	return EvalDecision{Allowed: false, MatchedSource: "implicit_deny", Reason: "no matching allow statement"}
}

// EvaluateAnonymousResource evaluates resource-based policies strictly for an unauthenticated
// anonymous caller (Allow statements must explicitly specify Principal: "*" or Principal: {"AWS": "*"}
// with no NotPrincipal, never matching missing Principal, Service, or literal "anonymous").
func (e *Evaluator) EvaluateAnonymousResource(ctx context.Context, sessionID string, req EvalRequest) EvalDecision {
	snap := e.snapshot(ctx, sessionID)
	resDocs := collectResourcePolicies(snap.resourcePolicies, req.Resource, req.AccountID)
	anonReq := req
	anonReq.PrincipalARN = "anonymous"
	vars := buildVars(anonReq, nil)
	for _, doc := range resDocs {
		if matchesEffect(doc, "Deny", anonReq, vars, true) {
			return EvalDecision{Allowed: false, MatchedSource: "explicit_deny", Reason: "explicit deny in resource policy"}
		}
	}
	for _, doc := range resDocs {
		for _, st := range doc.Statement {
			if !strings.EqualFold(st.Effect, "Allow") {
				continue
			}
			if st.Principal == nil || st.NotPrincipal != nil {
				continue
			}
			if !isPublicWildcardPrincipal(st.Principal) {
				continue
			}
			if !matchAction(st, anonReq.Action) {
				continue
			}
			if !matchResource(st, anonReq.Resource, vars) {
				continue
			}
			if !matchConditions(st.Condition, vars, "Allow") {
				continue
			}
			return EvalDecision{Allowed: true, MatchedSource: "resource_policy", Reason: "allowed by public resource policy"}
		}
	}
	return EvalDecision{Allowed: false, MatchedSource: "implicit_deny", Reason: "no public allow in resource policy"}
}

func isPublicWildcardPrincipal(raw any) bool {
	switch p := raw.(type) {
	case string:
		return p == "*"
	case map[string]any:
		awsP, ok := p["AWS"]
		if !ok {
			return false
		}
		switch v := awsP.(type) {
		case string:
			return v == "*"
		case []any:
			for _, item := range v {
				if s, ok := item.(string); ok && s == "*" {
					return true
				}
			}
		case []string:
			for _, s := range v {
				if s == "*" {
					return true
				}
			}
		}
	}
	return false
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
	vars := buildVars(req, nil)
	if matchesEffectMode(*trust, "Deny", req, vars, true, federatedOnly, true) {
		return false
	}
	return matchesEffectMode(*trust, "Allow", req, vars, true, federatedOnly, true)
}

func extractARNAccount(arn string) string {
	parts := strings.Split(arn, ":")
	if len(parts) >= 5 && parts[0] == "arn" {
		return parts[4]
	}
	return ""
}

func lookupPolicyDoc(snap *sessionSnapshot, acctID, polARN string) (PolicyDoc, bool) {
	if IsAWSManagedPolicyARN(polARN) {
		if mp, ok := LookupAWSManagedPolicy(polARN); ok {
			return mp.Document, true
		}
		return PolicyDoc{}, false
	}
	if extractARNAccount(polARN) != acctID {
		return PolicyDoc{}, false
	}
	d, ok := snap.policies[polARN]
	return d, ok
}

func collectIdentityDocs(snap *sessionSnapshot, principalARN string) ([]PolicyDoc, *PolicyDoc, *Principal) {
	lookupARN := normalizePrincipalARN(principalARN)
	p, ok := snap.principals[lookupARN]
	if !ok && strings.Contains(lookupARN, ":role/") {
		// Fallback for path-qualified IAM roles (e.g. /aws-reserved/sso.amazonaws.com/AWSReservedSSO_...)
		// because STS assumed-role ARNs omit the IAM role path.
		acct := extractARNAccount(lookupARN)
		idx := strings.LastIndex(lookupARN, "/")
		roleName := ""
		if idx >= 0 && idx+1 < len(lookupARN) {
			roleName = lookupARN[idx+1:]
		}
		if acct != "" && roleName != "" {
			for _, cand := range snap.principals {
				if cand.AccountID == acct && cand.Kind == "role" && cand.Name == roleName {
					p = cand
					ok = true
					break
				}
			}
		}
	}
	if !ok {
		return nil, nil, nil
	}
	var docs []PolicyDoc
	for _, d := range p.InlinePolicies {
		docs = append(docs, d)
	}
	for _, polARN := range p.AttachedPolicies {
		if d, ok := lookupPolicyDoc(snap, p.AccountID, polARN); ok {
			docs = append(docs, d)
		}
	}
	for _, gARN := range p.Groups {
		if g, ok := snap.principals[gARN]; ok && g.AccountID == p.AccountID {
			for _, d := range g.InlinePolicies {
				docs = append(docs, d)
			}
			for _, polARN := range g.AttachedPolicies {
				if d, ok := lookupPolicyDoc(snap, p.AccountID, polARN); ok {
					docs = append(docs, d)
				}
			}
		}
	}
	var boundary *PolicyDoc
	if p.PermissionsBoundary != "" {
		if d, ok := lookupPolicyDoc(snap, p.AccountID, p.PermissionsBoundary); ok {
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

func buildVars(req EvalRequest, principal *Principal) map[string]string {
	v := map[string]string{}
	for k, val := range req.Context {
		v[strings.ToLower(k)] = val
	}
	now := time.Now().UTC()
	if _, ok := v["aws:currenttime"]; !ok {
		v["aws:currenttime"] = now.Format(time.RFC3339)
	}
	if _, ok := v["aws:epochtime"]; !ok {
		v["aws:epochtime"] = strconv.FormatInt(now.Unix(), 10)
	}
	if principal != nil {
		for k, val := range principal.Tags {
			v["aws:principaltag/"+strings.ToLower(k)] = val
		}
	}
	if req.PrincipalARN != "" {
		v["aws:principalarn"] = req.PrincipalARN
	}
	pa := extractARNAccount(req.PrincipalARN)
	if pa != "" {
		v["aws:principalaccount"] = pa
	}
	switch {
	case strings.HasSuffix(req.PrincipalARN, ":root") && pa != "":
		v["aws:principaltype"] = "Account"
		v["aws:userid"] = pa
	case strings.Contains(req.PrincipalARN, ":user/"):
		idx := strings.LastIndex(req.PrincipalARN, ":user/")
		name := req.PrincipalARN[idx+len(":user/"):]
		v["aws:username"] = name
		v["aws:principaltype"] = "User"
		v["aws:userid"] = name
	case strings.Contains(req.PrincipalARN, ":assumed-role/"):
		idx := strings.Index(req.PrincipalARN, ":assumed-role/")
		rest := req.PrincipalARN[idx+len(":assumed-role/"):]
		roleName, sessName, ok := strings.Cut(rest, "/")
		v["aws:principaltype"] = "AssumedRole"
		if ok {
			v["aws:userid"] = roleName + ":" + sessName
		} else {
			v["aws:userid"] = roleName
		}
	case strings.Contains(req.PrincipalARN, ":role/"):
		idx := strings.LastIndex(req.PrincipalARN, ":role/")
		name := req.PrincipalARN[idx+len(":role/"):]
		v["aws:principaltype"] = "Role"
		v["aws:userid"] = name
	case strings.Contains(req.PrincipalARN, ":federated-user/"):
		idx := strings.LastIndex(req.PrincipalARN, ":federated-user/")
		name := req.PrincipalARN[idx+len(":federated-user/"):]
		v["aws:principaltype"] = "FederatedUser"
		if pa != "" {
			v["aws:userid"] = pa + ":" + name
		} else {
			v["aws:userid"] = name
		}
	case isServicePrincipal(req.PrincipalARN):
		v["aws:principaltype"] = "AWSService"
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

func anyAllowDirect(docs []PolicyDoc, req EvalRequest, vars map[string]string) bool {
	for _, doc := range docs {
		if matchesEffectMode(doc, "Allow", req, vars, true, false, false) {
			return true
		}
	}
	return false
}

func matchesEffect(doc PolicyDoc, effect string, req EvalRequest, vars map[string]string, checkPrincipal bool) bool {
	return matchesEffectMode(doc, effect, req, vars, checkPrincipal, false, true)
}

func matchesEffectMode(doc PolicyDoc, effect string, req EvalRequest, vars map[string]string, checkPrincipal, federatedOnly, allowDelegation bool) bool {
	for _, st := range doc.Statement {
		if !strings.EqualFold(st.Effect, effect) {
			continue
		}
		if checkPrincipal {
			// Principal and NotPrincipal are mutually exclusive in AWS IAM; skip malformed statements containing both.
			if st.Principal != nil && st.NotPrincipal != nil {
				continue
			}
			if st.Principal != nil && !matchPrincipalMode(st.Principal, req.PrincipalARN, req.AccountID, federatedOnly, allowDelegation) {
				continue
			}
			if st.NotPrincipal != nil {
				if federatedOnly {
					m, ok := st.NotPrincipal.(map[string]any)
					if !ok {
						continue
					}
					if _, hasFed := m["Federated"]; !hasFed {
						continue
					}
				}
				// NotPrincipal matches strictly the named principal(s); :root does NOT delegate to IAM users/roles.
				if matchPrincipalMode(st.NotPrincipal, req.PrincipalARN, req.AccountID, federatedOnly, false) {
					continue
				}
			}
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

func matchPrincipalMode(raw any, principalARN, accountID string, federatedOnly, allowDelegation bool) bool {
	switch p := raw.(type) {
	case string:
		if federatedOnly {
			return false
		}
		return p == "*" || p == principalARN || p == normalizePrincipalARN(principalARN)
	case map[string]any:
		if federatedOnly {
			if fedP, ok := p["Federated"]; ok && matchFederatedPrincipal(fedP, principalARN) {
				return true
			}
			return false
		}
		if awsP, ok := p["AWS"]; ok && matchPrincipalValueMode(awsP, principalARN, accountID, allowDelegation) {
			return true
		}
		if svcP, ok := p["Service"]; ok && matchServicePrincipal(svcP, principalARN) {
			return true
		}
	}
	return false
}

func isServicePrincipal(s string) bool {
	if s == "" || strings.HasPrefix(s, "arn:") || strings.ContainsAny(s, ":/") {
		return false
	}
	lower := strings.ToLower(s)
	for _, suffix := range []string{".amazonaws.com", ".amazonaws.com.cn"} {
		if strings.HasSuffix(lower, suffix) {
			prefix := strings.TrimSuffix(lower, suffix)
			return prefix != "" && !strings.HasPrefix(prefix, ".") && !strings.HasSuffix(prefix, ".")
		}
	}
	return false
}

func matchServicePrincipal(raw any, principalARN string) bool {
	if !isServicePrincipal(principalARN) {
		return false
	}
	pLower := strings.ToLower(principalARN)
	switch v := raw.(type) {
	case string:
		if v == "*" {
			return true
		}
		return isServicePrincipal(v) && wildcardMatch(strings.ToLower(v), pLower)
	case []any:
		for _, item := range v {
			if matchServicePrincipal(item, principalARN) {
				return true
			}
		}
	case []string:
		for _, item := range v {
			if matchServicePrincipal(item, principalARN) {
				return true
			}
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

func matchPrincipalValueMode(raw any, principalARN, accountID string, allowDelegation bool) bool {
	switch v := raw.(type) {
	case string:
		if v == "*" || v == principalARN || v == normalizePrincipalARN(principalARN) {
			return true
		}
		if allowDelegation {
			if callerAcct := extractARNAccount(principalARN); callerAcct != "" {
				return v == callerAcct || v == "arn:aws:iam::"+callerAcct+":root"
			}
		}
		return false
	case []any:
		for _, item := range v {
			if matchPrincipalValueMode(item, principalARN, accountID, allowDelegation) {
				return true
			}
		}
	case []string:
		for _, item := range v {
			if matchPrincipalValueMode(item, principalARN, accountID, allowDelegation) {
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

var policyVarRE = regexp.MustCompile(`\$\{([^}]+)\}`)

func substVars(s string, vars map[string]string) string {
	if !strings.Contains(s, "${") {
		return s
	}
	return policyVarRE.ReplaceAllStringFunc(s, func(match string) string {
		key := strings.ToLower(match[2 : len(match)-1])
		if v, ok := vars[key]; ok {
			return v
		}
		return match
	})
}

func matchConditions(conds map[string]map[string]any, vars map[string]string, _ string) bool {
	for op, kv := range conds {
		for key, expected := range kv {
			actual, exists := vars[strings.ToLower(key)]
			if !evalConditionOp(op, actual, exists, expected, vars) {
				return false
			}
		}
	}
	return true
}

func evalConditionOp(op, actual string, exists bool, expected any, vars map[string]string) bool {
	setQuantifier := ""
	switch {
	case strings.HasPrefix(op, "ForAllValues:"):
		setQuantifier = "all"
		op = strings.TrimPrefix(op, "ForAllValues:")
	case strings.HasPrefix(op, "ForAnyValue:"):
		setQuantifier = "any"
		op = strings.TrimPrefix(op, "ForAnyValue:")
	}

	ifExists := false
	if strings.HasSuffix(op, "IfExists") {
		ifExists = true
		op = strings.TrimSuffix(op, "IfExists")
	}

	if !isKnownBaseConditionOp(op) {
		return false
	}

	rawVals := toStringSlice(expected)
	vals := make([]string, len(rawVals))
	for i, rv := range rawVals {
		vals[i] = substVars(rv, vars)
	}

	if op == "Null" {
		isNull := !exists || actual == ""
		for _, v := range vals {
			if (strings.EqualFold(v, "true") && isNull) || (strings.EqualFold(v, "false") && !isNull) {
				return true
			}
		}
		return false
	}

	if setQuantifier != "" {
		if !exists && ifExists {
			return true
		}
		items := splitMultiValue(actual)
		if len(items) == 0 {
			return setQuantifier == "all"
		}
		if setQuantifier == "all" {
			for _, item := range items {
				if !evalBaseConditionOp(op, item, vals) {
					return false
				}
			}
			return true
		}
		for _, item := range items {
			if evalBaseConditionOp(op, item, vals) {
				return true
			}
		}
		return false
	}

	if !exists {
		return ifExists
	}
	return evalBaseConditionOp(op, actual, vals)
}

func splitMultiValue(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func isKnownBaseConditionOp(op string) bool {
	switch op {
	case "StringEquals", "StringNotEquals",
		"StringEqualsIgnoreCase", "StringNotEqualsIgnoreCase",
		"StringLike", "StringNotLike",
		"ArnEquals", "ArnNotEquals", "ArnLike", "ArnNotLike",
		"Bool", "Null",
		"IpAddress", "NotIpAddress",
		"NumericEquals", "NumericNotEquals", "NumericLessThan", "NumericLessThanEquals", "NumericGreaterThan", "NumericGreaterThanEquals",
		"DateEquals", "DateNotEquals", "DateLessThan", "DateLessThanEquals", "DateGreaterThan", "DateGreaterThanEquals":
		return true
	default:
		return false
	}
}

func matchIPOrCIDR(addr netip.Addr, raw string) bool {
	if p, err := netip.ParsePrefix(raw); err == nil {
		return p.Contains(addr)
	}
	if ip, err := netip.ParseAddr(raw); err == nil {
		return addr == ip
	}
	return false
}

func parseConditionNumber(s string) (float64, bool) {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func evalBaseConditionOp(op, actual string, vals []string) bool {
	switch op {
	case "StringEquals", "ArnEquals":
		for _, v := range vals {
			if actual == v {
				return true
			}
		}
		return false
	case "StringNotEquals", "ArnNotEquals":
		for _, v := range vals {
			if actual == v {
				return false
			}
		}
		return true
	case "StringEqualsIgnoreCase":
		for _, v := range vals {
			if strings.EqualFold(actual, v) {
				return true
			}
		}
		return false
	case "StringNotEqualsIgnoreCase":
		for _, v := range vals {
			if strings.EqualFold(actual, v) {
				return false
			}
		}
		return true
	case "StringLike", "ArnLike":
		for _, v := range vals {
			if wildcardMatch(v, actual) {
				return true
			}
		}
		return false
	case "StringNotLike", "ArnNotLike":
		for _, v := range vals {
			if wildcardMatch(v, actual) {
				return false
			}
		}
		return true
	case "Bool":
		for _, v := range vals {
			if strings.EqualFold(actual, v) {
				return true
			}
		}
		return false
	case "IpAddress":
		addr, err := netip.ParseAddr(actual)
		if err != nil {
			return false
		}
		for _, v := range vals {
			if matchIPOrCIDR(addr, v) {
				return true
			}
		}
		return false
	case "NotIpAddress":
		addr, err := netip.ParseAddr(actual)
		if err != nil {
			return false
		}
		for _, v := range vals {
			if matchIPOrCIDR(addr, v) {
				return false
			}
		}
		return true
	case "NumericEquals", "NumericNotEquals", "NumericLessThan", "NumericLessThanEquals", "NumericGreaterThan", "NumericGreaterThanEquals":
		a, ok := parseConditionNumber(actual)
		if !ok {
			return false
		}
		if op == "NumericNotEquals" {
			for _, v := range vals {
				if b, ok := parseConditionNumber(v); ok && a == b {
					return false
				}
			}
			return true
		}
		for _, v := range vals {
			b, ok := parseConditionNumber(v)
			if !ok {
				continue
			}
			switch op {
			case "NumericEquals":
				if a == b {
					return true
				}
			case "NumericLessThan":
				if a < b {
					return true
				}
			case "NumericLessThanEquals":
				if a <= b {
					return true
				}
			case "NumericGreaterThan":
				if a > b {
					return true
				}
			case "NumericGreaterThanEquals":
				if a >= b {
					return true
				}
			}
		}
		return false
	case "DateEquals", "DateNotEquals", "DateLessThan", "DateLessThanEquals", "DateGreaterThan", "DateGreaterThanEquals":
		a, ok := parseConditionTime(actual)
		if !ok {
			return false
		}
		if op == "DateNotEquals" {
			for _, v := range vals {
				if b, ok := parseConditionTime(v); ok && a.Equal(b) {
					return false
				}
			}
			return true
		}
		for _, v := range vals {
			b, ok := parseConditionTime(v)
			if !ok {
				continue
			}
			switch op {
			case "DateEquals":
				if a.Equal(b) {
					return true
				}
			case "DateLessThan":
				if a.Before(b) {
					return true
				}
			case "DateLessThanEquals":
				if a.Before(b) || a.Equal(b) {
					return true
				}
			case "DateGreaterThan":
				if a.After(b) {
					return true
				}
			case "DateGreaterThanEquals":
				if a.After(b) || a.Equal(b) {
					return true
				}
			}
		}
		return false
	default:
		return false
	}
}

func parseConditionTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	if secs, err := strconv.ParseInt(s, 10, 64); err == nil {
		return time.Unix(secs, 0).UTC(), true
	}
	if secs, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(secs) && !math.IsInf(secs, 0) {
		sec := int64(secs)
		nsec := int64((secs - float64(sec)) * 1e9)
		return time.Unix(sec, nsec).UTC(), true
	}
	return time.Time{}, false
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
	// AWS IAM wildcards only support '*' and '?', never '[...]' character classes.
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
