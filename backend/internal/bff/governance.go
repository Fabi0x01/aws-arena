package bff

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/controltower"
	"github.com/Fabi0x01/aws-arena/backend/internal/orgs"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func (h *Handler) activeAccountID(r *http.Request, sess *arena.Session) string {
	if c := h.resolveCaller(r, sess.ID); c != nil && c.AccountID != "" {
		return c.AccountID
	}
	return sess.AccountID
}

const (
	maxOrgsOUs      = 200
	maxOrgsOUDepth  = 10
)

func (h *Handler) listOrgsOUsBFS(ctx context.Context, caller *sts.CallerIdentity, reg string, roots []orgs.Root) ([]orgs.OrganizationalUnit, map[string]string) {
	errs := map[string]string{}
	type queueItem struct {
		id    string
		depth int
	}
	queue := make([]queueItem, 0, len(roots))
	visited := make(map[string]bool, len(roots))
	for _, rt := range roots {
		if rt.ID != "" && !visited[rt.ID] {
			visited[rt.ID] = true
			queue = append(queue, queueItem{id: rt.ID, depth: 0})
		}
	}
	out := make([]orgs.OrganizationalUnit, 0)
	for len(queue) > 0 && len(out) < maxOrgsOUs {
		item := queue[0]
		queue = queue[1:]
		if item.depth >= maxOrgsOUDepth {
			continue
		}
		code, body := h.orgsCall(ctx, caller, reg, "ListOrganizationalUnitsForParent", map[string]string{"ParentId": item.id})
		if code >= 400 {
			errs["ous:"+item.id] = body
			continue
		}
		var resp struct {
			OrganizationalUnits []orgs.OrganizationalUnit `json:"OrganizationalUnits"`
		}
		_ = json.Unmarshal([]byte(body), &resp)
		for _, ou := range resp.OrganizationalUnits {
			if len(out) >= maxOrgsOUs {
				break
			}
			if ou.ParentID == "" {
				ou.ParentID = item.id
			}
			out = append(out, ou)
			if ou.ID != "" && !visited[ou.ID] && item.depth+1 < maxOrgsOUDepth {
				visited[ou.ID] = true
				queue = append(queue, queueItem{id: ou.ID, depth: item.depth + 1})
			}
		}
	}
	return out, errs
}

func (h *Handler) registerGovernanceRoutes() {
	h.mux.HandleFunc("GET /api/console/organizations/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		errs := map[string]string{}
		empty := map[string]any{
			"organization":     nil,
			"roots":            []orgs.Root{},
			"ous":              []any{},
			"accounts":         []any{},
			"policies":         []orgs.Policy{},
			"attachments":      []orgs.Attachment{},
			"delegated_admins": []orgs.DelegatedAdministrator{},
			"tags":             map[string][]orgs.Tag{},
			"errors":           errs,
		}
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, empty)
			return
		}
		ctx := r.Context()
		reg := primaryRegion(sess)

		code, body := h.orgsCall(ctx, caller, reg, "DescribeOrganization", nil)
		if code == http.StatusForbidden {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": body})
			return
		}
		if code >= 400 {
			if strings.Contains(body, "AWSOrganizationsNotInUseException") {
				writeJSON(w, http.StatusOK, empty)
				return
			}
			errs["organization"] = body
		}
		var orgResp struct {
			Organization *orgs.Organization `json:"Organization"`
		}
		if code < 400 {
			_ = json.Unmarshal([]byte(body), &orgResp)
		}

		roots := []orgs.Root{}
		if c, b := h.orgsCall(ctx, caller, reg, "ListRoots", nil); c < 400 {
			var resp struct {
				Roots []orgs.Root `json:"Roots"`
			}
			_ = json.Unmarshal([]byte(b), &resp)
			if resp.Roots != nil {
				roots = resp.Roots
			}
		} else {
			errs["roots"] = b
		}

		ous, ouErrs := h.listOrgsOUsBFS(ctx, caller, reg, roots)
		for k, v := range ouErrs {
			errs[k] = v
		}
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

		parentByAcct := map[string]string{}
		parentIDs := make([]string, 0, len(roots)+len(ous))
		for _, rt := range roots {
			if rt.ID != "" {
				parentIDs = append(parentIDs, rt.ID)
			}
		}
		for _, o := range ous {
			if o.ID != "" {
				parentIDs = append(parentIDs, o.ID)
			}
		}
		for _, pid := range parentIDs {
			pc, pb := h.orgsCall(ctx, caller, reg, "ListAccountsForParent", map[string]string{"ParentId": pid})
			if pc >= 400 {
				errs["accounts_for_parent:"+pid] = pb
				continue
			}
			var pr struct {
				Accounts []orgs.Account `json:"Accounts"`
			}
			if json.Unmarshal([]byte(pb), &pr) == nil {
				for _, pa := range pr.Accounts {
					if pa.ID != "" {
						parentByAcct[pa.ID] = pid
					}
				}
			}
		}

		type acctDTO struct {
			ID       string `json:"id"`
			Arn      string `json:"arn"`
			Name     string `json:"name"`
			Email    string `json:"email"`
			Status   string `json:"status"`
			ParentID string `json:"parent_id"`
		}
		acctList := []acctDTO{}
		var rawAccts []orgs.Account
		if c, b := h.orgsCall(ctx, caller, reg, "ListAccounts", nil); c < 400 {
			var resp struct {
				Accounts []orgs.Account `json:"Accounts"`
			}
			_ = json.Unmarshal([]byte(b), &resp)
			rawAccts = resp.Accounts
			acctList = make([]acctDTO, 0, len(rawAccts))
			for _, a := range rawAccts {
				pid := parentByAcct[a.ID]
				if pid == "" {
					pid = a.ParentID
				}
				acctList = append(acctList, acctDTO{ID: a.ID, Arn: a.Arn, Name: a.Name, Email: a.Email, Status: a.Status, ParentID: pid})
			}
		} else {
			errs["accounts"] = b
		}

		pols := []orgs.Policy{}
		atts := []orgs.Attachment{}
		if c, b := h.orgsCall(ctx, caller, reg, "ListPolicies", map[string]string{"Filter": "SERVICE_CONTROL_POLICY"}); c < 400 {
			var resp struct {
				Policies []orgs.PolicySummary `json:"Policies"`
			}
			_ = json.Unmarshal([]byte(b), &resp)
			for _, ps := range resp.Policies {
				if dc, db := h.orgsCall(ctx, caller, reg, "DescribePolicy", map[string]string{"PolicyId": ps.ID}); dc < 400 {
					var pr struct {
						Policy orgs.Policy `json:"Policy"`
					}
					if json.Unmarshal([]byte(db), &pr) == nil {
						pols = append(pols, pr.Policy)
					}
				} else {
					errs["policy:"+ps.ID] = db
					pols = append(pols, orgs.Policy{PolicySummary: ps})
				}
				if tc, tb := h.orgsCall(ctx, caller, reg, "ListTargetsForPolicy", map[string]string{"PolicyId": ps.ID}); tc < 400 {
					var tr struct {
						Targets []orgs.PolicyTargetSummary `json:"Targets"`
					}
					if json.Unmarshal([]byte(tb), &tr) == nil {
						for _, t := range tr.Targets {
							atts = append(atts, orgs.Attachment{PolicyID: ps.ID, TargetID: t.TargetID})
						}
					}
				} else {
					errs["attachments:"+ps.ID] = tb
				}
			}
		} else {
			errs["policies"] = b
		}

		delegated := []orgs.DelegatedAdministrator{}
		if c, b := h.orgsCall(ctx, caller, reg, "ListDelegatedAdministrators", nil); c < 400 {
			var resp struct {
				DelegatedAdministrators []orgs.DelegatedAdministrator `json:"DelegatedAdministrators"`
			}
			_ = json.Unmarshal([]byte(b), &resp)
			if resp.DelegatedAdministrators != nil {
				delegated = resp.DelegatedAdministrators
			}
		} else {
			errs["delegated_admins"] = b
		}

		tagsMap := map[string][]orgs.Tag{}
		tagIDs := make([]string, 0, len(roots)+len(ous)+len(rawAccts)+len(pols))
		for _, rt := range roots {
			tagIDs = append(tagIDs, rt.ID)
		}
		for _, ou := range ous {
			tagIDs = append(tagIDs, ou.ID)
		}
		for _, a := range rawAccts {
			tagIDs = append(tagIDs, a.ID)
		}
		for _, p := range pols {
			tagIDs = append(tagIDs, p.PolicySummary.ID)
		}
		for _, id := range tagIDs {
			if id == "" {
				continue
			}
			tc, tb := h.orgsCall(ctx, caller, reg, "ListTagsForResource", map[string]string{"ResourceId": id})
			if tc < 400 {
				var tr struct {
					Tags []orgs.Tag `json:"Tags"`
				}
				if json.Unmarshal([]byte(tb), &tr) == nil && len(tr.Tags) > 0 {
					tagsMap[id] = tr.Tags
				}
			} else if tc == http.StatusForbidden {
				errs["tags:"+id] = tb
			}
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"organization":     orgResp.Organization,
			"roots":            roots,
			"ous":              ouList,
			"accounts":         acctList,
			"policies":         pols,
			"attachments":      atts,
			"delegated_admins": delegated,
			"tags":             tagsMap,
			"errors":           errs,
		})
	})

	h.mux.HandleFunc("POST /api/console/organizations/setup", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		code, body := h.orgsCall(r.Context(), caller, primaryRegion(sess), "CreateOrganization", map[string]string{"FeatureSet": "ALL"})
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		var resp struct {
			Organization *orgs.Organization `json:"Organization"`
		}
		_ = json.Unmarshal([]byte(body), &resp)
		writeJSON(w, http.StatusCreated, map[string]any{"organization": resp.Organization})
	})

	h.mux.HandleFunc("POST /api/console/organizations/ous", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		var req struct {
			ParentID string `json:"parent_id"`
			Name     string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		code, body := h.orgsCall(r.Context(), caller, primaryRegion(sess), "CreateOrganizationalUnit", map[string]string{
			"ParentId": req.ParentID,
			"Name":     req.Name,
		})
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		var resp struct {
			OrganizationalUnit *orgs.OrganizationalUnit `json:"OrganizationalUnit"`
		}
		_ = json.Unmarshal([]byte(body), &resp)
		writeJSON(w, http.StatusCreated, map[string]any{"ou": resp.OrganizationalUnit})
	})

	h.mux.HandleFunc("POST /api/console/organizations/accounts", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		var req struct {
			Name  string `json:"name"`
			Email string `json:"email"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		reg := primaryRegion(sess)
		code, body := h.orgsCall(r.Context(), caller, reg, "CreateAccount", map[string]string{
			"AccountName": req.Name,
			"Email":       req.Email,
			"RoleName":    "OrganizationAccountAccessRole",
		})
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		var resp struct {
			CreateAccountStatus *orgs.CreateAccountStatus `json:"CreateAccountStatus"`
		}
		_ = json.Unmarshal([]byte(body), &resp)
		var created *orgs.Account
		if resp.CreateAccountStatus != nil && resp.CreateAccountStatus.AccountID != "" {
			if dc, db := h.orgsCall(r.Context(), caller, reg, "DescribeAccount", map[string]string{"AccountId": resp.CreateAccountStatus.AccountID}); dc < 400 {
				var ar struct {
					Account *orgs.Account `json:"Account"`
				}
				_ = json.Unmarshal([]byte(db), &ar)
				created = ar.Account
			}
		}
		writeJSON(w, http.StatusCreated, map[string]any{"status": resp.CreateAccountStatus, "account": created})
	})

	h.mux.HandleFunc("POST /api/console/organizations/move-account", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		var req struct {
			AccountID           string `json:"account_id"`
			DestinationParentID string `json:"destination_parent_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		code, body := h.orgsCall(r.Context(), caller, primaryRegion(sess), "MoveAccount", map[string]string{
			"AccountId":           req.AccountID,
			"DestinationParentId": req.DestinationParentID,
		})
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "moved"})
	})

	h.mux.HandleFunc("POST /api/console/organizations/policies", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		var req struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Content     string `json:"content"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		code, body := h.orgsCall(r.Context(), caller, primaryRegion(sess), "CreatePolicy", map[string]string{
			"Name":        req.Name,
			"Description": req.Description,
			"Type":        "SERVICE_CONTROL_POLICY",
			"Content":     req.Content,
		})
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		var resp struct {
			Policy *orgs.Policy `json:"Policy"`
		}
		_ = json.Unmarshal([]byte(body), &resp)
		writeJSON(w, http.StatusCreated, map[string]any{"policy": resp.Policy})
	})

	h.mux.HandleFunc("POST /api/console/organizations/attachments", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		var req struct {
			Action   string `json:"action"` // attach | detach
			PolicyID string `json:"policy_id"`
			TargetID string `json:"target_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		op := "AttachPolicy"
		if req.Action == "detach" {
			op = "DetachPolicy"
		}
		code, body := h.orgsCall(r.Context(), caller, primaryRegion(sess), op, map[string]string{
			"PolicyId": req.PolicyID,
			"TargetId": req.TargetID,
		})
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	h.mux.HandleFunc("GET /api/console/controltower/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		errs := map[string]string{}
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"landing_zone":     nil,
				"catalog":          controltower.BuiltInCatalog(),
				"enabled_controls": []controltower.EnabledControl{},
				"findings":         []controltower.ComplianceFinding{},
				"ous":              []orgs.OrganizationalUnit{},
				"errors":           errs,
			})
			return
		}
		ctx := r.Context()
		reg := primaryRegion(sess)

		var lz *controltower.LandingZone
		lzCode, lzBody := h.ctCall(ctx, caller, reg, "/get-landing-zone", nil)
		if lzCode == http.StatusForbidden {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": lzBody})
			return
		}
		if lzCode < 400 {
			var resp struct {
				LandingZone *controltower.LandingZone `json:"landingZone"`
			}
			_ = json.Unmarshal([]byte(lzBody), &resp)
			lz = resp.LandingZone
		} else if lzCode != http.StatusNotFound {
			errs["landing_zone"] = lzBody
		}

		enabled := []controltower.EnabledControl{}
		if c, b := h.ctCall(ctx, caller, reg, "/list-enabled-controls", nil); c < 400 {
			var resp struct {
				EnabledControls []controltower.EnabledControl `json:"enabledControls"`
			}
			_ = json.Unmarshal([]byte(b), &resp)
			if resp.EnabledControls != nil {
				enabled = resp.EnabledControls
			}
		} else {
			errs["enabled_controls"] = b
		}

		findings := []controltower.ComplianceFinding{}
		if c, b := h.ctCall(ctx, caller, reg, "/list-compliance-findings", nil); c < 400 {
			var resp struct {
				Findings []controltower.ComplianceFinding `json:"findings"`
			}
			_ = json.Unmarshal([]byte(b), &resp)
			if resp.Findings != nil {
				findings = resp.Findings
			}
		} else {
			errs["findings"] = b
		}

		ous := []orgs.OrganizationalUnit{}
		if rc, rb := h.orgsCall(ctx, caller, reg, "ListRoots", nil); rc < 400 {
			var rResp struct {
				Roots []orgs.Root `json:"Roots"`
			}
			_ = json.Unmarshal([]byte(rb), &rResp)
			var ouErrs map[string]string
			ous, ouErrs = h.listOrgsOUsBFS(ctx, caller, reg, rResp.Roots)
			for k, v := range ouErrs {
				errs[k] = v
			}
		} else if !strings.Contains(rb, "AWSOrganizationsNotInUseException") {
			errs["ous"] = rb
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"landing_zone":     lz,
			"catalog":          controltower.BuiltInCatalog(),
			"enabled_controls": enabled,
			"findings":         findings,
			"ous":              ous,
			"errors":           errs,
		})
	})

	h.mux.HandleFunc("POST /api/console/controltower/landing-zone", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		var req struct {
			Regions []string `json:"regions"`
		}
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&req)
		}
		if r.Body != nil {
			_, _ = io.Copy(io.Discard, r.Body)
		}
		regions := req.Regions
		if len(regions) == 0 {
			regions = sess.Regions
		}
		reg := primaryRegion(sess)
		code, body := h.ctCall(r.Context(), caller, reg, "/create-landing-zone", map[string]any{"regions": regions})
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		var resp struct {
			Arn                 string `json:"arn"`
			OperationIdentifier string `json:"operationIdentifier"`
		}
		_ = json.Unmarshal([]byte(body), &resp)
		var lz *controltower.LandingZone
		if lc, lb := h.ctCall(r.Context(), caller, reg, "/get-landing-zone", nil); lc < 400 {
			var lr struct {
				LandingZone *controltower.LandingZone `json:"landingZone"`
			}
			_ = json.Unmarshal([]byte(lb), &lr)
			lz = lr.LandingZone
		}
		writeJSON(w, http.StatusCreated, map[string]any{"landing_zone": lz, "operation_identifier": resp.OperationIdentifier})
	})

	h.mux.HandleFunc("POST /api/console/controltower/controls", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		var req struct {
			Action            string `json:"action"` // enable | disable
			ControlIdentifier string `json:"control_identifier"`
			TargetIdentifier  string `json:"target_identifier"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		reg := primaryRegion(sess)
		payload := map[string]string{
			"controlIdentifier": req.ControlIdentifier,
			"targetIdentifier":  req.TargetIdentifier,
		}
		if req.Action == "disable" {
			code, body := h.ctCall(r.Context(), caller, reg, "/disable-control", payload)
			if code >= 400 {
				writeJSON(w, code, map[string]string{"error": body})
				return
			}
			var resp struct {
				OperationIdentifier string `json:"operationIdentifier"`
			}
			_ = json.Unmarshal([]byte(body), &resp)
			writeJSON(w, http.StatusOK, map[string]any{"operation_identifier": resp.OperationIdentifier})
			return
		}
		code, body := h.ctCall(r.Context(), caller, reg, "/enable-control", payload)
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		var resp struct {
			Arn                 string `json:"arn"`
			OperationIdentifier string `json:"operationIdentifier"`
		}
		_ = json.Unmarshal([]byte(body), &resp)
		var ec *controltower.EnabledControl
		if resp.Arn != "" {
			if gc, gb := h.ctCall(r.Context(), caller, reg, "/get-enabled-control", map[string]string{"enabledControlIdentifier": resp.Arn}); gc < 400 {
				var gr struct {
					EnabledControlDetails *controltower.EnabledControl `json:"enabledControlDetails"`
				}
				_ = json.Unmarshal([]byte(gb), &gr)
				ec = gr.EnabledControlDetails
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"enabled_control": ec, "operation_identifier": resp.OperationIdentifier})
	})

	h.mux.HandleFunc("POST /api/console/controltower/provision-account", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		var req struct {
			Name       string `json:"name"`
			Email      string `json:"email"`
			TargetOUID string `json:"target_ou_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		code, body := h.ctCall(r.Context(), caller, h.resolveRegion(r, sess), "/provision-account", map[string]string{
			"AccountName": req.Name,
			"Email":       req.Email,
			"TargetOUId":  req.TargetOUID,
		})
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		var resp struct {
			Account *orgs.Account `json:"Account"`
		}
		_ = json.Unmarshal([]byte(body), &resp)
		writeJSON(w, http.StatusCreated, map[string]any{"account": resp.Account})
	})
}
