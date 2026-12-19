package bff

import (
	"encoding/json"
	"net/http"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/controltower"
	"github.com/Fabi0x01/aws-arena/backend/internal/orgs"
)

func (h *Handler) activeAccountID(r *http.Request, sess *arena.Session) string {
	if c := h.resolveCaller(r, sess.ID); c != nil && c.AccountID != "" {
		return c.AccountID
	}
	return sess.AccountID
}

func (h *Handler) registerGovernanceRoutes() {
	h.mux.HandleFunc("GET /api/console/organizations/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if h.deps.Orgs == nil {
			writeJSON(w, http.StatusOK, map[string]any{"organization": nil, "roots": []any{}, "ous": []any{}, "accounts": []any{}, "policies": []any{}, "attachments": []any{}})
			return
		}
		ctx := r.Context()
		st := h.deps.Orgs.Store()
		org, _ := st.GetOrganization(ctx, sess.ID)
		roots, _ := st.ListRoots(ctx, sess.ID)
		ous, _ := st.ListOUs(ctx, sess.ID, "")
		accts, _ := st.ListAllAccounts(ctx, sess.ID)
		pols, _ := st.ListPolicies(ctx, sess.ID, "")
		atts, _ := st.ListAttachments(ctx, sess.ID)
		type ouDTO struct {
			ID       string `json:"id"`
			Arn      string `json:"arn"`
			Name     string `json:"name"`
			ParentID string `json:"parent_id"`
		}
		ouList := make([]ouDTO, 0, len(ous))
		for _, o := range ous {
			ouList = append(ouList, ouDTO{ID: o.ID, Arn: o.Arn, Name: o.Name, ParentID: o.ParentID})
		}
		type acctDTO struct {
			ID       string `json:"id"`
			Arn      string `json:"arn"`
			Name     string `json:"name"`
			Email    string `json:"email"`
			Status   string `json:"status"`
			ParentID string `json:"parent_id"`
		}
		acctList := make([]acctDTO, 0, len(accts))
		for _, a := range accts {
			acctList = append(acctList, acctDTO{ID: a.ID, Arn: a.Arn, Name: a.Name, Email: a.Email, Status: a.Status, ParentID: a.ParentID})
		}
		if roots == nil {
			roots = []orgs.Root{}
		}
		if pols == nil {
			pols = []orgs.Policy{}
		}
		if atts == nil {
			atts = []orgs.Attachment{}
		}
		delegated, _ := st.ListDelegatedAdmins(ctx, sess.ID, "")
		tagsMap, _ := st.ListAllTags(ctx, sess.ID)
		if delegated == nil {
			delegated = []orgs.DelegatedAdministrator{}
		}
		if tagsMap == nil {
			tagsMap = map[string][]orgs.Tag{}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"organization":     org,
			"roots":            roots,
			"ous":              ouList,
			"accounts":         acctList,
			"policies":         pols,
			"attachments":      atts,
			"delegated_admins": delegated,
			"tags":             tagsMap,
		})
	})

	h.mux.HandleFunc("POST /api/console/organizations/setup", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		acct := h.activeAccountID(r, sess)
		if h.deps.Orgs == nil {
			writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "organizations unavailable"})
			return
		}
		org, err := h.deps.Orgs.CreateOrganization(r.Context(), sess.ID, acct, "ALL")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"organization": org})
	})

	h.mux.HandleFunc("POST /api/console/organizations/ous", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		acct := h.activeAccountID(r, sess)
		var req struct {
			ParentID string `json:"parent_id"`
			Name     string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		ou, err := h.deps.Orgs.CreateOrganizationalUnit(r.Context(), sess.ID, acct, req.ParentID, req.Name)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"ou": ou})
	})

	h.mux.HandleFunc("POST /api/console/organizations/accounts", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		acct := h.activeAccountID(r, sess)
		var req struct {
			Name  string `json:"name"`
			Email string `json:"email"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		st, created, err := h.deps.Orgs.CreateAccount(r.Context(), sess.ID, acct, req.Name, req.Email, "OrganizationAccountAccessRole")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"status": st, "account": created})
	})

	h.mux.HandleFunc("POST /api/console/organizations/move-account", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		acct := h.activeAccountID(r, sess)
		var req struct {
			AccountID           string `json:"account_id"`
			DestinationParentID string `json:"destination_parent_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err := h.deps.Orgs.MoveAccount(r.Context(), sess.ID, acct, req.AccountID, req.DestinationParentID); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "moved"})
	})

	h.mux.HandleFunc("POST /api/console/organizations/policies", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		acct := h.activeAccountID(r, sess)
		var req struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Content     string `json:"content"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		pol, err := h.deps.Orgs.CreatePolicy(r.Context(), sess.ID, acct, req.Name, req.Description, "SERVICE_CONTROL_POLICY", req.Content)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"policy": pol})
	})

	h.mux.HandleFunc("POST /api/console/organizations/attachments", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		acct := h.activeAccountID(r, sess)
		var req struct {
			Action   string `json:"action"` // attach | detach
			PolicyID string `json:"policy_id"`
			TargetID string `json:"target_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		var err error
		if req.Action == "detach" {
			err = h.deps.Orgs.DetachPolicy(r.Context(), sess.ID, acct, req.PolicyID, req.TargetID)
		} else {
			err = h.deps.Orgs.AttachPolicy(r.Context(), sess.ID, acct, req.PolicyID, req.TargetID)
		}
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	h.mux.HandleFunc("GET /api/console/controltower/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if h.deps.ControlTower == nil {
			writeJSON(w, http.StatusOK, map[string]any{"landing_zone": nil, "catalog": []any{}, "enabled_controls": []any{}, "findings": []any{}, "ous": []any{}})
			return
		}
		ctx := r.Context()
		lz, _ := h.deps.ControlTower.GetLandingZone(ctx, sess.ID)
		enabled, _ := h.deps.ControlTower.ListEnabledControls(ctx, sess.ID)
		findings, _ := h.deps.ControlTower.EvaluateCompliance(ctx, sess.ID)
		var ous []orgs.OrganizationalUnit
		if h.deps.Orgs != nil {
			ous, _ = h.deps.Orgs.Store().ListOUs(ctx, sess.ID, "")
		}
		if enabled == nil {
			enabled = []controltower.EnabledControl{}
		}
		if findings == nil {
			findings = []controltower.ComplianceFinding{}
		}
		if ous == nil {
			ous = []orgs.OrganizationalUnit{}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"landing_zone":     lz,
			"catalog":          controltower.BuiltInCatalog(),
			"enabled_controls": enabled,
			"findings":         findings,
			"ous":              ous,
		})
	})

	h.mux.HandleFunc("POST /api/console/controltower/landing-zone", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		acct := h.activeAccountID(r, sess)
		if h.deps.ControlTower == nil {
			writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "control tower unavailable"})
			return
		}
		lz, opID, err := h.deps.ControlTower.CreateLandingZone(r.Context(), sess.ID, acct, sess.Regions)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"landing_zone": lz, "operation_identifier": opID})
	})

	h.mux.HandleFunc("POST /api/console/controltower/controls", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		acct := h.activeAccountID(r, sess)
		var req struct {
			Action            string `json:"action"` // enable | disable
			ControlIdentifier string `json:"control_identifier"`
			TargetIdentifier  string `json:"target_identifier"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if req.Action == "disable" {
			opID, err := h.deps.ControlTower.DisableControl(r.Context(), sess.ID, acct, req.ControlIdentifier, req.TargetIdentifier)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"operation_identifier": opID})
			return
		}
		ec, opID, err := h.deps.ControlTower.EnableControl(r.Context(), sess.ID, acct, req.ControlIdentifier, req.TargetIdentifier)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"enabled_control": ec, "operation_identifier": opID})
	})

	h.mux.HandleFunc("POST /api/console/controltower/provision-account", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		acct := h.activeAccountID(r, sess)
		var req struct {
			Name       string `json:"name"`
			Email      string `json:"email"`
			TargetOUID string `json:"target_ou_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		created, err := h.deps.ControlTower.ProvisionAccount(r.Context(), sess.ID, acct, req.Name, req.Email, req.TargetOUID, h.resolveRegion(r, sess))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"account": created})
	})
}
