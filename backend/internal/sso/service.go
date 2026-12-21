package sso

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/orgs"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const ssoRolePath = "/aws-reserved/sso.amazonaws.com/"

type Service struct {
	store     *Store
	iamStore  *iam.Store
	eval      *iam.Evaluator
	orgsStore *orgs.Store
}

func NewService(d *db.Store, iamStore *iam.Store, eval *iam.Evaluator, orgsStore *orgs.Store) *Service {
	return &Service{
		store:     NewStore(d),
		iamStore:  iamStore,
		eval:      eval,
		orgsStore: orgsStore,
	}
}

func (s *Service) Store() *Store { return s.store }

// EnsureDefaultInstance idempotently returns the session's SSO instance,
// creating a default instance + identity store when none exists.
func (s *Service) EnsureDefaultInstance(ctx context.Context, sessionID string) (*Instance, error) {
	list, err := s.store.ListInstances(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if len(list) > 0 {
		return &list[0], nil
	}
	inst := Instance{
		InstanceArn:     "arn:aws:sso:::instance/ssoins-" + randHex(8),
		IdentityStoreID: "d-" + randHex(5),
		Name:            "Default",
		Status:          "ACTIVE",
		CreatedDate:     nowStr(),
	}
	if err := s.store.PutInstance(ctx, sessionID, inst); err != nil {
		return nil, err
	}
	return &inst, nil
}

func (s *Service) cleanupPrincipalAssignments(ctx context.Context, sid, principalType, principalID string) {
	if principalID == "" {
		return
	}
	removed, err := s.store.DeleteAssignmentsForPrincipal(ctx, sid, principalType, principalID)
	if err != nil || len(removed) == 0 {
		return
	}
	invalidated := false
	for _, a := range removed {
		if a.RoleArn == "" || s.iamStore == nil {
			continue
		}
		remaining, _ := s.store.ListAssignments(ctx, sid, a.InstanceArn, a.AccountID, a.PermissionSetArn)
		if len(remaining) == 0 {
			_ = s.iamStore.DeletePrincipal(ctx, sid, a.RoleArn)
			invalidated = true
		}
	}
	if invalidated && s.eval != nil {
		s.eval.Invalidate(sid)
	}
}

// SeedPortalDefaults idempotently creates the default SSO instance, portal user
// arena-admin, and AdministratorAccess permission set assigned to mgmtAccountID.
func (s *Service) SeedPortalDefaults(ctx context.Context, sessionID, mgmtAccountID string) (*Instance, *IdentityUser, error) {
	inst, err := s.EnsureDefaultInstance(ctx, sessionID)
	if err != nil {
		return nil, nil, err
	}
	rawUsers, _ := s.store.ListIdentities(ctx, sessionID, inst.IdentityStoreID, "user")
	var user *IdentityUser
	for _, ru := range rawUsers {
		var u IdentityUser
		if json.Unmarshal(ru, &u) == nil && u.UserName == "arena-admin" {
			user = &u
			break
		}
	}
	if user == nil {
		u := IdentityUser{
			UserID:          "u-" + randHex(6),
			IdentityStoreID: inst.IdentityStoreID,
			UserName:        "arena-admin",
			DisplayName:     "Arena Administrator",
			Email:           fmt.Sprintf("admin+%s@arena.local", mgmtAccountID),
			CreatedDate:     nowStr(),
		}
		if err := s.store.PutIdentity(ctx, sessionID, inst.IdentityStoreID, u.UserID, "user", u.UserName, u); err != nil {
			return nil, nil, err
		}
		user = &u
	}
	psList, _ := s.store.ListPermissionSets(ctx, sessionID, inst.InstanceArn)
	var adminPS *PermissionSet
	for i := range psList {
		if psList[i].Name == "AdministratorAccess" {
			adminPS = &psList[i]
			break
		}
	}
	if adminPS == nil {
		ps := PermissionSet{
			PermissionSetArn: fmt.Sprintf("%s/ps-%s", inst.InstanceArn, randHex(8)),
			Name:             "AdministratorAccess",
			Description:      "Provides full access to AWS services and resources.",
			SessionDuration:  "PT4H",
			ManagedPolicies:  []string{"arn:aws:iam::aws:policy/AdministratorAccess"},
			CreatedDate:      nowStr(),
		}
		if err := s.store.PutPermissionSet(ctx, sessionID, inst.InstanceArn, ps); err != nil {
			return nil, nil, err
		}
		adminPS = &ps
	}
	assigns, _ := s.store.ListAssignments(ctx, sessionID, inst.InstanceArn, mgmtAccountID, adminPS.PermissionSetArn)
	if len(assigns) == 0 {
		roleARN, err := s.provisionRole(ctx, sessionID, mgmtAccountID, mgmtAccountID, *adminPS)
		if err != nil {
			return nil, nil, err
		}
		if err := s.store.PutAssignment(ctx, sessionID, AccountAssignment{
			InstanceArn:      inst.InstanceArn,
			AccountID:        mgmtAccountID,
			PermissionSetArn: adminPS.PermissionSetArn,
			PrincipalType:    "USER",
			PrincipalID:      user.UserID,
			RoleArn:          roleARN,
			CreatedDate:      nowStr(),
		}); err != nil {
			return nil, nil, err
		}
	}
	return inst, user, nil
}

func (s *Service) provisionRole(ctx context.Context, sid, mgmtAcct, targetAcct string, ps PermissionSet) (string, error) {
	if s.iamStore == nil {
		return "", nil
	}
	trust := iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect: "Allow",
			Principal: map[string]any{
				"AWS": []string{
					fmt.Sprintf("arn:aws:iam::%s:root", mgmtAcct),
					fmt.Sprintf("arn:aws:iam::%s:role/ArenaAdmin", mgmtAcct),
				},
			},
			Action: iam.StringOrSlice{"sts:AssumeRole"},
		}},
	}
	roleName := ssoRoleName(ps.Name, ps.PermissionSetArn)
	roleARN, err := s.iamStore.CreateRoleWithPath(ctx, sid, targetAcct, ssoRolePath, roleName, trust)
	if err != nil {
		return "", err
	}
	// Reset managed policies to match permission set exactly.
	if existing, _ := s.iamStore.GetPrincipal(ctx, sid, roleARN); existing != nil {
		for _, old := range existing.AttachedPolicies {
			_ = s.iamStore.DetachManagedPolicy(ctx, sid, roleARN, old)
		}
		for name := range existing.InlinePolicies {
			_ = s.iamStore.DeleteInlinePolicy(ctx, sid, roleARN, name)
		}
	}
	for _, polARN := range ps.ManagedPolicies {
		_ = s.iamStore.AttachManagedPolicy(ctx, sid, roleARN, polARN)
	}
	if strings.TrimSpace(ps.InlinePolicy) != "" {
		var doc iam.PolicyDoc
		if json.Unmarshal([]byte(ps.InlinePolicy), &doc) == nil {
			_ = s.iamStore.PutInlinePolicy(ctx, sid, roleARN, "AwsSSOInlinePolicy", doc)
		}
	}
	if strings.TrimSpace(ps.PermissionsBoundary) != "" {
		_ = s.iamStore.SetPermissionsBoundary(ctx, sid, roleARN, ps.PermissionsBoundary)
	} else {
		_ = s.iamStore.SetPermissionsBoundary(ctx, sid, roleARN, "")
	}
	if s.eval != nil {
		s.eval.Invalidate(sid)
	}
	return roleARN, nil
}

func (s *Service) mgmtAccountID(ctx context.Context, sid, fallback string) string {
	if s.orgsStore != nil {
		if org, err := s.orgsStore.GetOrganization(ctx, sid); err == nil && org != nil && org.MasterAccountID != "" {
			return org.MasterAccountID
		}
	}
	return fallback
}

func writeSSOJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeSSOErr(w http.ResponseWriter, status int, code, msg string) {
	writeSSOJSON(w, status, map[string]string{"__type": code, "message": msg})
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if p.Service == "identitystore" {
		return s.handleIdentityStore(w, r, p, caller)
	}
	if p.Service != "sso" {
		return false
	}
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	var req map[string]any
	if len(p.RawBody) > 0 {
		_ = json.Unmarshal(p.RawBody, &req)
	}
	if req == nil {
		req = map[string]any{}
	}
	str := func(k string) string { v, _ := req[k].(string); return strings.TrimSpace(v) }

	switch p.Operation {
	case "ListInstances":
		inst, err := s.EnsureDefaultInstance(ctx, sid)
		if err != nil {
			writeSSOErr(w, http.StatusInternalServerError, "InternalServerException", err.Error())
			return true
		}
		writeSSOJSON(w, http.StatusOK, map[string]any{"Instances": []Instance{*inst}})
		return true

	case "CreateInstance":
		name := str("Name")
		if name == "" {
			name = "Default"
		}
		inst := Instance{
			InstanceArn:     "arn:aws:sso:::instance/ssoins-" + randHex(8),
			IdentityStoreID: "d-" + randHex(5),
			Name:            name,
			Status:          "ACTIVE",
			CreatedDate:     nowStr(),
		}
		if err := s.store.PutInstance(ctx, sid, inst); err != nil {
			writeSSOErr(w, http.StatusInternalServerError, "InternalServerException", err.Error())
			return true
		}
		writeSSOJSON(w, http.StatusOK, map[string]any{"InstanceArn": inst.InstanceArn})
		return true

	case "CreatePermissionSet":
		instARN := str("InstanceArn")
		name := str("Name")
		if instARN == "" || name == "" {
			writeSSOErr(w, http.StatusBadRequest, "ValidationException", "InstanceArn and Name are required")
			return true
		}
		dur := str("SessionDuration")
		if dur == "" {
			dur = "PT1H"
		}
		ps := PermissionSet{
			PermissionSetArn: fmt.Sprintf("%s/ps-%s", instARN, randHex(8)),
			Name:             name,
			Description:      str("Description"),
			SessionDuration:  dur,
			RelayState:       str("RelayState"),
			CreatedDate:      nowStr(),
		}
		if err := s.store.PutPermissionSet(ctx, sid, instARN, ps); err != nil {
			writeSSOErr(w, http.StatusInternalServerError, "InternalServerException", err.Error())
			return true
		}
		writeSSOJSON(w, http.StatusOK, map[string]any{"PermissionSet": ps})
		return true

	case "DescribePermissionSet":
		ps, err := s.store.GetPermissionSet(ctx, sid, str("PermissionSetArn"))
		if err != nil || ps == nil {
			writeSSOErr(w, http.StatusNotFound, "ResourceNotFoundException", "permission set not found")
			return true
		}
		writeSSOJSON(w, http.StatusOK, map[string]any{"PermissionSet": ps})
		return true

	case "UpdatePermissionSet":
		instARN := str("InstanceArn")
		ps, err := s.store.GetPermissionSet(ctx, sid, str("PermissionSetArn"))
		if err != nil || ps == nil {
			writeSSOErr(w, http.StatusNotFound, "ResourceNotFoundException", "permission set not found")
			return true
		}
		if d := str("Description"); d != "" {
			ps.Description = d
		}
		if dur := str("SessionDuration"); dur != "" {
			ps.SessionDuration = dur
		}
		if rs := str("RelayState"); rs != "" {
			ps.RelayState = rs
		}
		_ = s.store.PutPermissionSet(ctx, sid, instARN, *ps)
		writeSSOJSON(w, http.StatusOK, map[string]any{})
		return true

	case "ListPermissionSets":
		list, err := s.store.ListPermissionSets(ctx, sid, str("InstanceArn"))
		if err != nil {
			writeSSOErr(w, http.StatusInternalServerError, "InternalServerException", err.Error())
			return true
		}
		arns := make([]string, 0, len(list))
		for _, ps := range list {
			arns = append(arns, ps.PermissionSetArn)
		}
		writeSSOJSON(w, http.StatusOK, map[string]any{"PermissionSets": arns})
		return true

	case "DeletePermissionSet":
		psARN := str("PermissionSetArn")
		assigns, _ := s.store.ListAssignments(ctx, sid, str("InstanceArn"), "", psARN)
		if len(assigns) > 0 {
			writeSSOErr(w, http.StatusConflict, "ConflictException", "permission set still has account assignments")
			return true
		}
		_ = s.store.DeletePermissionSet(ctx, sid, psARN)
		writeSSOJSON(w, http.StatusOK, map[string]any{})
		return true

	case "AttachManagedPolicyToPermissionSet":
		ps, err := s.store.GetPermissionSet(ctx, sid, str("PermissionSetArn"))
		if err != nil || ps == nil {
			writeSSOErr(w, http.StatusNotFound, "ResourceNotFoundException", "permission set not found")
			return true
		}
		polARN := str("ManagedPolicyArn")
		found := false
		for _, x := range ps.ManagedPolicies {
			if x == polARN {
				found = true
				break
			}
		}
		if !found && polARN != "" {
			ps.ManagedPolicies = append(ps.ManagedPolicies, polARN)
			_ = s.store.PutPermissionSet(ctx, sid, str("InstanceArn"), *ps)
		}
		writeSSOJSON(w, http.StatusOK, map[string]any{})
		return true

	case "DetachManagedPolicyFromPermissionSet":
		ps, err := s.store.GetPermissionSet(ctx, sid, str("PermissionSetArn"))
		if err != nil || ps == nil {
			writeSSOErr(w, http.StatusNotFound, "ResourceNotFoundException", "permission set not found")
			return true
		}
		polARN := str("ManagedPolicyArn")
		next := make([]string, 0, len(ps.ManagedPolicies))
		for _, x := range ps.ManagedPolicies {
			if x != polARN {
				next = append(next, x)
			}
		}
		ps.ManagedPolicies = next
		_ = s.store.PutPermissionSet(ctx, sid, str("InstanceArn"), *ps)
		writeSSOJSON(w, http.StatusOK, map[string]any{})
		return true

	case "ListManagedPoliciesInPermissionSet":
		ps, err := s.store.GetPermissionSet(ctx, sid, str("PermissionSetArn"))
		if err != nil || ps == nil {
			writeSSOErr(w, http.StatusNotFound, "ResourceNotFoundException", "permission set not found")
			return true
		}
		pols := make([]map[string]string, 0, len(ps.ManagedPolicies))
		for _, arn := range ps.ManagedPolicies {
			name := arn
			if idx := strings.LastIndex(arn, "/"); idx >= 0 {
				name = arn[idx+1:]
			}
			pols = append(pols, map[string]string{"Arn": arn, "Name": name})
		}
		writeSSOJSON(w, http.StatusOK, map[string]any{"AttachedManagedPolicies": pols})
		return true

	case "PutInlinePolicyToPermissionSet":
		ps, err := s.store.GetPermissionSet(ctx, sid, str("PermissionSetArn"))
		if err != nil || ps == nil {
			writeSSOErr(w, http.StatusNotFound, "ResourceNotFoundException", "permission set not found")
			return true
		}
		ps.InlinePolicy = str("InlinePolicy")
		_ = s.store.PutPermissionSet(ctx, sid, str("InstanceArn"), *ps)
		writeSSOJSON(w, http.StatusOK, map[string]any{})
		return true

	case "GetInlinePolicyForPermissionSet":
		ps, err := s.store.GetPermissionSet(ctx, sid, str("PermissionSetArn"))
		if err != nil || ps == nil {
			writeSSOErr(w, http.StatusNotFound, "ResourceNotFoundException", "permission set not found")
			return true
		}
		writeSSOJSON(w, http.StatusOK, map[string]any{"InlinePolicy": ps.InlinePolicy})
		return true

	case "DeleteInlinePolicyFromPermissionSet":
		ps, err := s.store.GetPermissionSet(ctx, sid, str("PermissionSetArn"))
		if err != nil || ps == nil {
			writeSSOErr(w, http.StatusNotFound, "ResourceNotFoundException", "permission set not found")
			return true
		}
		ps.InlinePolicy = ""
		_ = s.store.PutPermissionSet(ctx, sid, str("InstanceArn"), *ps)
		writeSSOJSON(w, http.StatusOK, map[string]any{})
		return true

	case "CreateAccountAssignment":
		instARN := str("InstanceArn")
		targetID := str("TargetId")
		psARN := str("PermissionSetArn")
		pType := str("PrincipalType")
		pID := str("PrincipalId")
		if instARN == "" || targetID == "" || psARN == "" || pType == "" || pID == "" {
			writeSSOErr(w, http.StatusBadRequest, "ValidationException", "missing required account assignment field")
			return true
		}
		ps, err := s.store.GetPermissionSet(ctx, sid, psARN)
		if err != nil || ps == nil {
			writeSSOErr(w, http.StatusNotFound, "ResourceNotFoundException", "permission set not found")
			return true
		}
		roleARN, err := s.provisionRole(ctx, sid, s.mgmtAccountID(ctx, sid, acct), targetID, *ps)
		if err != nil {
			writeSSOErr(w, http.StatusInternalServerError, "InternalServerException", err.Error())
			return true
		}
		if err := s.store.PutAssignment(ctx, sid, AccountAssignment{
			InstanceArn:      instARN,
			AccountID:        targetID,
			PermissionSetArn: psARN,
			PrincipalType:    pType,
			PrincipalID:      pID,
			RoleArn:          roleARN,
			CreatedDate:      nowStr(),
		}); err != nil {
			writeSSOErr(w, http.StatusInternalServerError, "InternalServerException", err.Error())
			return true
		}
		writeSSOJSON(w, http.StatusOK, map[string]any{
			"AccountAssignmentCreationStatus": map[string]any{
				"Status":           "SUCCEEDED",
				"RequestId":        "req-" + randHex(6),
				"TargetId":         targetID,
				"TargetType":       "AWS_ACCOUNT",
				"PermissionSetArn": psARN,
				"PrincipalType":    pType,
				"PrincipalId":      pID,
			},
		})
		return true

	case "DeleteAccountAssignment":
		instARN := str("InstanceArn")
		targetID := str("TargetId")
		psARN := str("PermissionSetArn")
		pType := str("PrincipalType")
		pID := str("PrincipalId")
		roleARN, err := s.store.DeleteAssignment(ctx, sid, instARN, targetID, psARN, pType, pID)
		if err != nil {
			writeSSOErr(w, http.StatusInternalServerError, "InternalServerException", err.Error())
			return true
		}
		remaining, _ := s.store.ListAssignments(ctx, sid, instARN, targetID, psARN)
		if len(remaining) == 0 && roleARN != "" && s.iamStore != nil {
			_ = s.iamStore.DeletePrincipal(ctx, sid, roleARN)
			if s.eval != nil {
				s.eval.Invalidate(sid)
			}
		}
		writeSSOJSON(w, http.StatusOK, map[string]any{
			"AccountAssignmentDeletionStatus": map[string]any{
				"Status":           "SUCCEEDED",
				"RequestId":        "req-" + randHex(6),
				"TargetId":         targetID,
				"TargetType":       "AWS_ACCOUNT",
				"PermissionSetArn": psARN,
				"PrincipalType":    pType,
				"PrincipalId":      pID,
			},
		})
		return true

	case "ListAccountAssignments":
		list, err := s.store.ListAssignments(ctx, sid, str("InstanceArn"), str("AccountId"), str("PermissionSetArn"))
		if err != nil {
			writeSSOErr(w, http.StatusInternalServerError, "InternalServerException", err.Error())
			return true
		}
		out := make([]map[string]any, 0, len(list))
		for _, a := range list {
			out = append(out, map[string]any{
				"AccountId":        a.AccountID,
				"PermissionSetArn": a.PermissionSetArn,
				"PrincipalType":    a.PrincipalType,
				"PrincipalId":      a.PrincipalID,
			})
		}
		writeSSOJSON(w, http.StatusOK, map[string]any{"AccountAssignments": out})
		return true

	case "ListAccountsForProvisionedPermissionSet":
		list, err := s.store.ListAssignments(ctx, sid, str("InstanceArn"), "", str("PermissionSetArn"))
		if err != nil {
			writeSSOErr(w, http.StatusInternalServerError, "InternalServerException", err.Error())
			return true
		}
		seen := map[string]bool{}
		accts := []string{}
		for _, a := range list {
			if !seen[a.AccountID] {
				seen[a.AccountID] = true
				accts = append(accts, a.AccountID)
			}
		}
		writeSSOJSON(w, http.StatusOK, map[string]any{"AccountIds": accts})
		return true

	case "PutPermissionsBoundaryToPermissionSet":
		instARN := str("InstanceArn")
		ps, err := s.store.GetPermissionSet(ctx, sid, str("PermissionSetArn"))
		if err != nil || ps == nil {
			writeSSOErr(w, http.StatusNotFound, "ResourceNotFoundException", "permission set not found")
			return true
		}
		var pb struct {
			PermissionsBoundary struct {
				ManagedPolicyArn string `json:"ManagedPolicyArn"`
			} `json:"PermissionsBoundary"`
		}
		_ = json.Unmarshal(p.RawBody, &pb)
		ps.PermissionsBoundary = pb.PermissionsBoundary.ManagedPolicyArn
		_ = s.store.PutPermissionSet(ctx, sid, instARN, *ps)
		writeSSOJSON(w, http.StatusOK, map[string]any{})
		return true

	case "GetPermissionsBoundaryForPermissionSet":
		ps, err := s.store.GetPermissionSet(ctx, sid, str("PermissionSetArn"))
		if err != nil || ps == nil {
			writeSSOErr(w, http.StatusNotFound, "ResourceNotFoundException", "permission set not found")
			return true
		}
		if ps.PermissionsBoundary == "" {
			writeSSOErr(w, http.StatusNotFound, "ResourceNotFoundException", "permissions boundary not attached")
			return true
		}
		writeSSOJSON(w, http.StatusOK, map[string]any{
			"PermissionsBoundary": map[string]any{"ManagedPolicyArn": ps.PermissionsBoundary},
		})
		return true

	case "DeletePermissionsBoundaryFromPermissionSet":
		instARN := str("InstanceArn")
		ps, err := s.store.GetPermissionSet(ctx, sid, str("PermissionSetArn"))
		if err != nil || ps == nil {
			writeSSOErr(w, http.StatusNotFound, "ResourceNotFoundException", "permission set not found")
			return true
		}
		ps.PermissionsBoundary = ""
		_ = s.store.PutPermissionSet(ctx, sid, instARN, *ps)
		writeSSOJSON(w, http.StatusOK, map[string]any{})
		return true

	case "ListAccountAssignmentCreationStatus":
		writeSSOJSON(w, http.StatusOK, map[string]any{"AccountAssignmentsCreationStatus": []any{}})
		return true

	case "ListAccountAssignmentDeletionStatus":
		writeSSOJSON(w, http.StatusOK, map[string]any{"AccountAssignmentsDeletionStatus": []any{}})
		return true

	case "ProvisionPermissionSet":
		instARN := str("InstanceArn")
		psARN := str("PermissionSetArn")
		targetID := str("TargetId")
		ps, err := s.store.GetPermissionSet(ctx, sid, psARN)
		if err != nil || ps == nil {
			writeSSOErr(w, http.StatusNotFound, "ResourceNotFoundException", "permission set not found")
			return true
		}
		assigns, _ := s.store.ListAssignments(ctx, sid, instARN, targetID, psARN)
		mgmtAcct := s.mgmtAccountID(ctx, sid, acct)
		seen := map[string]bool{}
		for _, a := range assigns {
			if seen[a.AccountID] {
				continue
			}
			seen[a.AccountID] = true
			if rARN, pErr := s.provisionRole(ctx, sid, mgmtAcct, a.AccountID, *ps); pErr == nil {
				a.RoleArn = rARN
				_ = s.store.PutAssignment(ctx, sid, a)
			}
		}
		writeSSOJSON(w, http.StatusOK, map[string]any{
			"PermissionSetProvisioningStatus": map[string]any{
				"Status":           "SUCCEEDED",
				"RequestId":        "req-" + randHex(6),
				"AccountId":        targetID,
				"PermissionSetArn": psARN,
			},
		})
		return true
	}
	return false
}
