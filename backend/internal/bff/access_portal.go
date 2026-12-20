package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/orgs"
	"github.com/Fabi0x01/aws-arena/backend/internal/sso"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type accessPortalProfile struct {
	RoleName         string   `json:"role_name"`
	DisplayName      string   `json:"display_name"`
	RoleARN          string   `json:"role_arn"`
	Source           string   `json:"source"` // management | org | sso | iam
	PermissionSetARN string   `json:"permission_set_arn,omitempty"`
	ManagedPolicies  []string `json:"managed_policies,omitempty"`
}

type accessPortalAccount struct {
	ID                   string                `json:"id"`
	Name                 string                `json:"name"`
	Email                string                `json:"email"`
	Status               string                `json:"status"`
	ParentID             string                `json:"parent_id,omitempty"`
	OUPath               string                `json:"ou_path"`
	ControlTowerGoverned bool                  `json:"control_tower_governed"`
	EnabledControlsCount int                   `json:"enabled_controls_count"`
	SCPs                 []string              `json:"scps"`
	Profiles             []accessPortalProfile `json:"profiles"`
}

func (h *Handler) registerAccessPortalRoutes() {
	h.mux.HandleFunc("GET /api/console/access-portal", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		// Always evaluate the Access Portal using the management/portal identity so
		// returning to #portal from a restricted member account still shows all accounts.
		ctx := r.Context()
		resp := h.buildAccessPortalResponse(ctx, sess)
		writeJSON(w, http.StatusOK, resp)
	})

	h.mux.HandleFunc("POST /api/console/access-portal/credentials", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		var req struct {
			AccountID string `json:"account_id"`
			RoleARN   string `json:"role_arn"`
			RoleName  string `json:"role_name"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		var caller *sts.CallerIdentity
		if h.deps.DefaultCaller != nil {
			caller = h.deps.DefaultCaller(sess.ID)
		}
		if caller == nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "no management caller identity"})
			return
		}
		roleARN := strings.TrimSpace(req.RoleARN)
		if roleARN == "" && req.AccountID != "" && req.RoleName != "" {
			if h.deps.IAMStore != nil {
				roleARN = h.deps.IAMStore.ResolveRoleARN(r.Context(), sess.ID, req.AccountID, req.RoleName)
			} else {
				roleARN = fmt.Sprintf("arn:aws:iam::%s:role/%s", req.AccountID, req.RoleName)
			}
		}
		if roleARN == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "role_arn or account_id+role_name required"})
			return
		}

		// Management account ArenaAdmin returns the session's root/admin caller directly.
		mgmtAdminARN := fmt.Sprintf("arn:aws:iam::%s:role/ArenaAdmin", sess.AccountID)
		if (roleARN == mgmtAdminARN || (roleARN == "" && req.AccountID == sess.AccountID && strings.EqualFold(req.RoleName, "ArenaAdmin"))) && !strings.Contains(roleARN, "AWSReservedSSO_") {
			reg := primaryRegion(sess)
			cliEnv := fmt.Sprintf("export AWS_ENDPOINT_URL=%s AWS_DEFAULT_REGION=%s AWS_ACCESS_KEY_ID=%s AWS_SECRET_ACCESS_KEY=%s",
				sess.GatewayURL, reg, caller.AccessKeyID, caller.SecretAccessKey)
			ini := fmt.Sprintf("[arena-%s]\naws_access_key_id = %s\naws_secret_access_key = %s\nregion = %s\nendpoint_url = %s\n",
				sess.AccountID, caller.AccessKeyID, caller.SecretAccessKey, reg, sess.GatewayURL)
			exp := ""
			if !caller.ExpiresAt.IsZero() {
				exp = caller.ExpiresAt.Format(time.RFC3339)
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"account_id":        caller.AccountID,
				"principal_arn":     caller.PrincipalARN,
				"access_key_id":     caller.AccessKeyID,
				"secret_access_key": caller.SecretAccessKey,
				"expires_at":        exp,
				"cli_env":           cliEnv,
				"credentials_ini":   ini,
			})
			return
		}

		var creds *sts.CallerIdentity
		if h.deps.Gateway != nil {
			form := url.Values{
				"Action":          {"AssumeRole"},
				"RoleArn":         {roleARN},
				"RoleSessionName": {"access-portal"},
				"DurationSeconds": {"3600"},
			}
			hdrs := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
			code, xmlBody := h.callGateway(r.Context(), caller, primaryRegion(sess), "sts", http.MethodPost, "/", hdrs, []byte(form.Encode()))
			if code >= 400 {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": xmlBody})
				return
			}
			ak := extractXMLValue(xmlBody, "AccessKeyId")
			if ak == "" {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "missing AccessKeyId from STS response"})
				return
			}
			var ok bool
			creds, ok = h.deps.STS.ResolveAccessKey(ak)
			if !ok {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed resolving assumed credentials"})
				return
			}
		} else {
			var err error
			creds, err = h.deps.STS.AssumeRoleInternal(r.Context(), caller, roleARN, "access-portal", "", "", 3600)
			if err != nil {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
				return
			}
		}
		reg := primaryRegion(sess)
		cliEnv := fmt.Sprintf("export AWS_ENDPOINT_URL=%s AWS_DEFAULT_REGION=%s AWS_ACCESS_KEY_ID=%s AWS_SECRET_ACCESS_KEY=%s AWS_SESSION_TOKEN=%s",
			sess.GatewayURL, reg, creds.AccessKeyID, creds.SecretAccessKey, creds.SessionToken)
		ini := fmt.Sprintf("[arena-%s]\naws_access_key_id = %s\naws_secret_access_key = %s\naws_session_token = %s\nregion = %s\nendpoint_url = %s\n",
			creds.AccountID, creds.AccessKeyID, creds.SecretAccessKey, creds.SessionToken, reg, sess.GatewayURL)
		writeJSON(w, http.StatusOK, map[string]any{
			"account_id":        creds.AccountID,
			"principal_arn":     creds.PrincipalARN,
			"access_key_id":     creds.AccessKeyID,
			"secret_access_key": creds.SecretAccessKey,
			"session_token":     creds.SessionToken,
			"expires_at":        creds.ExpiresAt.Format(time.RFC3339),
			"cli_env":           cliEnv,
			"credentials_ini":   ini,
		})
	})
}

func (h *Handler) buildAccessPortalResponse(ctx context.Context, sess *arena.Session) map[string]any {
	var orgObj map[string]any
	var rootID string
	ouByID := map[string]orgs.OrganizationalUnit{}
	var orgAccts []orgs.Account
	polNameByID := map[string]string{}
	scpsByTarget := map[string][]string{}

	if h.deps.Orgs != nil {
		if org, err := h.deps.Orgs.Store().GetOrganization(ctx, sess.ID); err == nil && org != nil {
			orgObj = map[string]any{
				"id":                org.ID,
				"arn":               org.Arn,
				"master_account_id": org.MasterAccountID,
				"feature_set":       org.FeatureSet,
			}
			if root, err := h.deps.Orgs.Store().GetRoot(ctx, sess.ID); err == nil && root != nil {
				rootID = root.ID
			}
			// Walk OUs breadth-first (bounded to prevent cycles).
			seen := map[string]bool{}
			queue := []string{}
			if rootID != "" {
				queue = append(queue, rootID)
			}
			for len(queue) > 0 && len(seen) < 200 {
				parent := queue[0]
				queue = queue[1:]
				if seen[parent] {
					continue
				}
				seen[parent] = true
				ous, _ := h.deps.Orgs.Store().ListOUs(ctx, sess.ID, parent)
				for _, ou := range ous {
					ouByID[ou.ID] = ou
					queue = append(queue, ou.ID)
				}
			}
			orgAccts, _ = h.deps.Orgs.Store().ListAllAccounts(ctx, sess.ID)
			pols, _ := h.deps.Orgs.Store().ListPolicies(ctx, sess.ID, "SERVICE_CONTROL_POLICY")
			for _, pol := range pols {
				polNameByID[pol.PolicySummary.ID] = pol.PolicySummary.Name
			}
			for targetID := range ouByID {
				if pids, err := h.deps.Orgs.Store().ListPolicyIDsForTarget(ctx, sess.ID, targetID); err == nil {
					for _, pid := range pids {
						if nm := polNameByID[pid]; nm != "" {
							scpsByTarget[targetID] = append(scpsByTarget[targetID], nm)
						}
					}
				}
			}
			if rootID != "" {
				if pids, err := h.deps.Orgs.Store().ListPolicyIDsForTarget(ctx, sess.ID, rootID); err == nil {
					for _, pid := range pids {
						if nm := polNameByID[pid]; nm != "" {
							scpsByTarget[rootID] = append(scpsByTarget[rootID], nm)
						}
					}
				}
			}
			for _, a := range orgAccts {
				if pids, err := h.deps.Orgs.Store().ListPolicyIDsForTarget(ctx, sess.ID, a.ID); err == nil {
					for _, pid := range pids {
						if nm := polNameByID[pid]; nm != "" {
							scpsByTarget[a.ID] = append(scpsByTarget[a.ID], nm)
						}
					}
				}
			}
		}
	}

	var lzObj map[string]any
	controlsByOU := map[string]int{}
	if h.deps.ControlTower != nil {
		if lz, err := h.deps.ControlTower.GetLandingZone(ctx, sess.ID); err == nil && lz != nil {
			lzObj = map[string]any{
				"status":  lz.Status,
				"regions": lz.Regions,
			}
		}
		if ec, err := h.deps.ControlTower.ListEnabledControls(ctx, sess.ID); err == nil {
			for _, c := range ec {
				ouID := c.TargetIdentifier
				if idx := strings.LastIndex(ouID, "/"); idx >= 0 {
					ouID = ouID[idx+1:]
				}
				controlsByOU[ouID]++
			}
		}
	}

	idStoreID := ""
	portalUser := "arena-admin"
	psByARN := map[string]sso.PermissionSet{}
	assignsByAcct := map[string][]sso.AccountAssignment{}
	if h.deps.SSO != nil {
		if insts, err := h.deps.SSO.Store().ListInstances(ctx, sess.ID); err == nil && len(insts) > 0 {
			idStoreID = insts[0].IdentityStoreID
			if psList, err := h.deps.SSO.Store().ListPermissionSets(ctx, sess.ID, insts[0].InstanceArn); err == nil {
				for _, ps := range psList {
					psByARN[ps.PermissionSetArn] = ps
				}
			}
			if assigns, err := h.deps.SSO.Store().ListAssignments(ctx, sess.ID, insts[0].InstanceArn, "", ""); err == nil {
				for _, a := range assigns {
					assignsByAcct[a.AccountID] = append(assignsByAcct[a.AccountID], a)
				}
			}
			if idStoreID != "" {
				if rawUsers, err := h.deps.SSO.Store().ListIdentities(ctx, sess.ID, idStoreID, "user"); err == nil && len(rawUsers) > 0 {
					firstUser := ""
					for _, raw := range rawUsers {
						var u sso.IdentityUser
						if json.Unmarshal(raw, &u) == nil && u.UserName != "" {
							if firstUser == "" {
								firstUser = u.UserName
							}
							if u.UserName == "arena-admin" {
								firstUser = u.UserName
								break
							}
						}
					}
					if firstUser != "" {
						portalUser = firstUser
					}
				}
			}
		}
	}

	ouPath := func(parentID string) (string, []string) {
		if parentID == "" || parentID == rootID {
			if rootID != "" {
				return "Root", []string{rootID}
			}
			return "Root", nil
		}
		names := []string{}
		chain := []string{}
		curr := parentID
		for i := 0; i < 10 && curr != "" && curr != rootID; i++ {
			ou, ok := ouByID[curr]
			if !ok {
				break
			}
			names = append([]string{ou.Name}, names...)
			chain = append(chain, ou.ID)
			curr = ou.ParentID
		}
		if rootID != "" {
			names = append([]string{"Root"}, names...)
			chain = append(chain, rootID)
		}
		if len(names) == 0 {
			return "Root", chain
		}
		return strings.Join(names, " / "), chain
	}

	accts := make([]accessPortalAccount, 0, max(1, len(orgAccts)))
	if len(orgAccts) == 0 {
		orgAccts = []orgs.Account{{
			ID: sess.AccountID, Name: "Management", Email: fmt.Sprintf("mgmt+%s@arena.local", sess.AccountID), Status: "ACTIVE",
		}}
	}

	for _, a := range orgAccts {
		pathStr, chain := ouPath(a.ParentID)
		ctrlCount := controlsByOU[a.ID]
		scpSet := map[string]bool{}
		scps := []string{}
		for _, nm := range scpsByTarget[a.ID] {
			if !scpSet[nm] {
				scpSet[nm] = true
				scps = append(scps, nm)
			}
		}
		for _, oid := range chain {
			ctrlCount += controlsByOU[oid]
			for _, nm := range scpsByTarget[oid] {
				if !scpSet[nm] {
					scpSet[nm] = true
					scps = append(scps, nm)
				}
			}
		}
		governed := lzObj != nil && (a.ID == sess.AccountID || a.Name == "Log Archive" || a.Name == "Audit" || ctrlCount > 0 || strings.Contains(pathStr, "Security") || strings.Contains(pathStr, "Sandbox"))

		seenRoles := map[string]bool{}
		profiles := []accessPortalProfile{}
		addProfile := func(p accessPortalProfile) {
			if p.RoleARN == "" || seenRoles[p.RoleARN] {
				return
			}
			seenRoles[p.RoleARN] = true
			profiles = append(profiles, p)
		}
		if a.ID == sess.AccountID {
			rARN := fmt.Sprintf("arn:aws:iam::%s:role/ArenaAdmin", a.ID)
			var mp []string
			if h.deps.IAMStore != nil {
				if p, err := h.deps.IAMStore.GetPrincipal(ctx, sess.ID, rARN); err == nil && p != nil {
					mp = p.AttachedPolicies
				}
			}
			addProfile(accessPortalProfile{
				RoleName:        "ArenaAdmin",
				DisplayName:     "ArenaAdmin (Management)",
				RoleARN:         rARN,
				Source:          "management",
				ManagedPolicies: mp,
			})
		} else {
			rARN := fmt.Sprintf("arn:aws:iam::%s:role/OrganizationAccountAccessRole", a.ID)
			var mp []string
			if h.deps.IAMStore != nil {
				if p, err := h.deps.IAMStore.GetPrincipal(ctx, sess.ID, rARN); err == nil && p != nil {
					mp = p.AttachedPolicies
				}
			}
			addProfile(accessPortalProfile{
				RoleName:        "OrganizationAccountAccessRole",
				DisplayName:     "OrganizationAccountAccessRole",
				RoleARN:         rARN,
				Source:          "org",
				ManagedPolicies: mp,
			})
		}
		for _, as := range assignsByAcct[a.ID] {
			ps := psByARN[as.PermissionSetArn]
			rName := as.RoleArn
			if idx := strings.LastIndex(rName, "/"); idx >= 0 {
				rName = rName[idx+1:]
			}
			addProfile(accessPortalProfile{
				RoleName:         rName,
				DisplayName:      ps.Name,
				RoleARN:          as.RoleArn,
				Source:           "sso",
				PermissionSetARN: as.PermissionSetArn,
				ManagedPolicies:  ps.ManagedPolicies,
			})
		}
		if h.deps.IAMStore != nil {
			if roles, err := h.deps.IAMStore.ListPrincipalsByAccount(ctx, sess.ID, a.ID, "role"); err == nil {
				for _, r := range roles {
					if seenRoles[r.ARN] {
						continue
					}
					src := "iam"
					if strings.HasPrefix(r.Name, "AWSReservedSSO_") {
						src = "sso"
					}
					addProfile(accessPortalProfile{
						RoleName:        r.Name,
						DisplayName:     r.Name,
						RoleARN:         r.ARN,
						Source:          src,
						ManagedPolicies: r.AttachedPolicies,
					})
				}
			}
		}

		accts = append(accts, accessPortalAccount{
			ID:                   a.ID,
			Name:                 a.Name,
			Email:                a.Email,
			Status:               a.Status,
			ParentID:             a.ParentID,
			OUPath:               pathStr,
			ControlTowerGoverned: governed,
			EnabledControlsCount: ctrlCount,
			SCPs:                 scps,
			Profiles:             profiles,
		})
	}

	return map[string]any{
		"organization":      orgObj,
		"identity_store_id": idStoreID,
		"portal_user":       portalUser,
		"landing_zone":      lzObj,
		"accounts":          accts,
	}
}
