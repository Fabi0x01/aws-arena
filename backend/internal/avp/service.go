package avp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/extraservices"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindStore    = "avp_policy_store"
	kindSchema   = "avp_schema"
	kindPolicy   = "avp_policy"
	kindTemplate = "avp_policy_template"
)

type PolicyStore struct {
	PolicyStoreID      string         `json:"policyStoreId"`
	Arn                string         `json:"arn"`
	Description        string         `json:"description,omitempty"`
	ValidationSettings map[string]any `json:"validationSettings,omitempty"`
	CreatedDate        string         `json:"createdDate"`
	LastUpdatedDate    string         `json:"lastUpdatedDate"`
}

type StoredPolicy struct {
	PolicyStoreID   string         `json:"policyStoreId"`
	PolicyID        string         `json:"policyId"`
	PolicyType      string         `json:"policyType"` // STATIC | TEMPLATE_LINKED
	Definition      map[string]any `json:"definition"`
	CreatedDate     string         `json:"createdDate"`
	LastUpdatedDate string         `json:"lastUpdatedDate"`
}

type PolicyTemplate struct {
	PolicyStoreID    string `json:"policyStoreId"`
	PolicyTemplateID string `json:"policyTemplateId"`
	Description      string `json:"description,omitempty"`
	Statement        string `json:"statement"`
	CreatedDate      string `json:"createdDate"`
	LastUpdatedDate  string `json:"lastUpdatedDate"`
}

type Service struct {
	store *extraservices.Store
}

func NewService(d *db.Store) *Service {
	return &Service{store: extraservices.NewStore(d)}
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.0")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, errType, msg string) {
	writeJSON(w, code, map[string]string{"__type": errType, "message": msg})
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || s.store == nil || p.Service != "verifiedpermissions" {
		return false
	}
	ctx, sid, acct, reg := r.Context(), caller.SessionID, caller.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	now := time.Now().UTC().Format(time.RFC3339)

	switch p.Operation {
	case "CreatePolicyStore":
		var req struct {
			ValidationSettings map[string]any `json:"validationSettings"`
			Description        string         `json:"description"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		id := "ps-" + randHex(8)
		ps := PolicyStore{
			PolicyStoreID:      id,
			Arn:                fmt.Sprintf("arn:aws:verifiedpermissions::%s:policy-store/%s", acct, id),
			Description:        req.Description,
			ValidationSettings: req.ValidationSettings,
			CreatedDate:        now,
			LastUpdatedDate:    now,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindStore, id, ps)
		writeJSON(w, http.StatusOK, ps)
		return true

	case "ListPolicyStores":
		list, _ := extraservices.ListTyped[PolicyStore](ctx, s.store, sid, acct, reg, kindStore)
		writeJSON(w, http.StatusOK, map[string]any{"policyStores": list})
		return true

	case "GetPolicyStore":
		var req struct {
			PolicyStoreID string `json:"policyStoreId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var ps PolicyStore
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindStore, req.PolicyStoreID, &ps); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Policy store not found")
			return true
		}
		writeJSON(w, http.StatusOK, ps)
		return true

	case "UpdatePolicyStore":
		var req struct {
			PolicyStoreID      string         `json:"policyStoreId"`
			Description        *string        `json:"description"`
			ValidationSettings map[string]any `json:"validationSettings"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var ps PolicyStore
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindStore, req.PolicyStoreID, &ps); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Policy store not found")
			return true
		}
		if req.Description != nil {
			ps.Description = *req.Description
		}
		if req.ValidationSettings != nil {
			ps.ValidationSettings = req.ValidationSettings
		}
		ps.LastUpdatedDate = now
		_ = s.store.Put(ctx, sid, acct, reg, kindStore, ps.PolicyStoreID, ps)
		writeJSON(w, http.StatusOK, ps)
		return true

	case "DeletePolicyStore":
		var req struct {
			PolicyStoreID string `json:"policyStoreId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		_ = s.store.Delete(ctx, sid, acct, reg, kindStore, req.PolicyStoreID)
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "PutSchema":
		var req struct {
			PolicyStoreID string         `json:"policyStoreId"`
			Definition    map[string]any `json:"definition"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		schemaJSON, _ := req.Definition["cedarJson"].(string)
		rec := map[string]any{
			"policyStoreId":   req.PolicyStoreID,
			"schema":          schemaJSON,
			"createdDate":     now,
			"lastUpdatedDate": now,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindSchema, req.PolicyStoreID, rec)
		writeJSON(w, http.StatusOK, map[string]any{
			"policyStoreId":   req.PolicyStoreID,
			"createdDate":     now,
			"lastUpdatedDate": now,
		})
		return true

	case "GetSchema":
		var req struct {
			PolicyStoreID string `json:"policyStoreId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var rec map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindSchema, req.PolicyStoreID, &rec); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Schema not found")
			return true
		}
		writeJSON(w, http.StatusOK, rec)
		return true

	case "CreatePolicy":
		var req struct {
			PolicyStoreID string         `json:"policyStoreId"`
			Definition    map[string]any `json:"definition"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		pType := "STATIC"
		if _, ok := req.Definition["templateLinked"]; ok {
			pType = "TEMPLATE_LINKED"
		}
		id := "pol-" + randHex(8)
		pol := StoredPolicy{
			PolicyStoreID:   req.PolicyStoreID,
			PolicyID:        id,
			PolicyType:      pType,
			Definition:      req.Definition,
			CreatedDate:     now,
			LastUpdatedDate: now,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindPolicy, req.PolicyStoreID+"|"+id, pol)
		writeJSON(w, http.StatusOK, pol)
		return true

	case "ListPolicies":
		var req struct {
			PolicyStoreID string `json:"policyStoreId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all, _ := extraservices.ListTyped[StoredPolicy](ctx, s.store, sid, acct, reg, kindPolicy)
		out := make([]StoredPolicy, 0)
		for _, pol := range all {
			if req.PolicyStoreID == "" || pol.PolicyStoreID == req.PolicyStoreID {
				out = append(out, pol)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"policies": out})
		return true

	case "GetPolicy":
		var req struct {
			PolicyStoreID string `json:"policyStoreId"`
			PolicyID      string `json:"policyId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var pol StoredPolicy
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindPolicy, req.PolicyStoreID+"|"+req.PolicyID, &pol); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Policy not found")
			return true
		}
		writeJSON(w, http.StatusOK, pol)
		return true

	case "UpdatePolicy":
		var req struct {
			PolicyStoreID string         `json:"policyStoreId"`
			PolicyID      string         `json:"policyId"`
			Definition    map[string]any `json:"definition"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var pol StoredPolicy
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindPolicy, req.PolicyStoreID+"|"+req.PolicyID, &pol); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Policy not found")
			return true
		}
		pol.Definition = req.Definition
		pol.LastUpdatedDate = now
		_ = s.store.Put(ctx, sid, acct, reg, kindPolicy, req.PolicyStoreID+"|"+req.PolicyID, pol)
		writeJSON(w, http.StatusOK, pol)
		return true

	case "DeletePolicy":
		var req struct {
			PolicyStoreID string `json:"policyStoreId"`
			PolicyID      string `json:"policyId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		_ = s.store.Delete(ctx, sid, acct, reg, kindPolicy, req.PolicyStoreID+"|"+req.PolicyID)
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "CreatePolicyTemplate":
		var req struct {
			PolicyStoreID string `json:"policyStoreId"`
			Description   string `json:"description"`
			Statement     string `json:"statement"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		id := "tmpl-" + randHex(8)
		tmpl := PolicyTemplate{
			PolicyStoreID:    req.PolicyStoreID,
			PolicyTemplateID: id,
			Description:      req.Description,
			Statement:        req.Statement,
			CreatedDate:      now,
			LastUpdatedDate:  now,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindTemplate, req.PolicyStoreID+"|"+id, tmpl)
		writeJSON(w, http.StatusOK, tmpl)
		return true

	case "ListPolicyTemplates":
		var req struct {
			PolicyStoreID string `json:"policyStoreId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all, _ := extraservices.ListTyped[PolicyTemplate](ctx, s.store, sid, acct, reg, kindTemplate)
		out := make([]PolicyTemplate, 0)
		for _, t := range all {
			if req.PolicyStoreID == "" || t.PolicyStoreID == req.PolicyStoreID {
				out = append(out, t)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"policyTemplates": out})
		return true

	case "GetPolicyTemplate":
		var req struct {
			PolicyStoreID    string `json:"policyStoreId"`
			PolicyTemplateID string `json:"policyTemplateId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var tmpl PolicyTemplate
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindTemplate, req.PolicyStoreID+"|"+req.PolicyTemplateID, &tmpl); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Policy template not found")
			return true
		}
		writeJSON(w, http.StatusOK, tmpl)
		return true

	case "UpdatePolicyTemplate":
		var req struct {
			PolicyStoreID    string `json:"policyStoreId"`
			PolicyTemplateID string `json:"policyTemplateId"`
			Description      string `json:"description"`
			Statement        string `json:"statement"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var tmpl PolicyTemplate
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindTemplate, req.PolicyStoreID+"|"+req.PolicyTemplateID, &tmpl); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Policy template not found")
			return true
		}
		if req.Description != "" {
			tmpl.Description = req.Description
		}
		if req.Statement != "" {
			tmpl.Statement = req.Statement
		}
		tmpl.LastUpdatedDate = now
		_ = s.store.Put(ctx, sid, acct, reg, kindTemplate, req.PolicyStoreID+"|"+req.PolicyTemplateID, tmpl)
		writeJSON(w, http.StatusOK, tmpl)
		return true

	case "DeletePolicyTemplate":
		var req struct {
			PolicyStoreID    string `json:"policyStoreId"`
			PolicyTemplateID string `json:"policyTemplateId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		_ = s.store.Delete(ctx, sid, acct, reg, kindTemplate, req.PolicyStoreID+"|"+req.PolicyTemplateID)
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "IsAuthorized":
		var req authzRequest
		_ = json.Unmarshal(p.RawBody, &req)
		res := s.evaluateRequest(ctx, sid, acct, reg, req)
		writeJSON(w, http.StatusOK, res)
		return true

	case "BatchIsAuthorized":
		var req struct {
			PolicyStoreID string         `json:"policyStoreId"`
			Entities      entitiesHolder `json:"entities"`
			Requests      []authzRequest `json:"requests"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		results := make([]map[string]any, 0, len(req.Requests))
		for _, sub := range req.Requests {
			if sub.PolicyStoreID == "" {
				sub.PolicyStoreID = req.PolicyStoreID
			}
			if len(sub.Entities.EntityList) == 0 {
				sub.Entities = req.Entities
			}
			res := s.evaluateRequest(ctx, sid, acct, reg, sub)
			res["request"] = map[string]any{
				"principal": sub.Principal,
				"action":    sub.Action,
				"resource":  sub.Resource,
			}
			results = append(results, res)
		}
		writeJSON(w, http.StatusOK, map[string]any{"results": results})
		return true
	}
	return false
}

type entitiesHolder struct {
	EntityList []struct {
		Identifier EntityRef      `json:"identifier"`
		Attributes map[string]any `json:"attributes"`
		Parents    []EntityRef    `json:"parents"`
	} `json:"entityList"`
}

type authzRequest struct {
	PolicyStoreID string         `json:"policyStoreId"`
	Principal     EntityRef      `json:"principal"`
	Action        ActionRef      `json:"action"`
	Resource      EntityRef      `json:"resource"`
	Context       map[string]any `json:"context"`
	Entities      entitiesHolder `json:"entities"`
}

func (s *Service) evaluateRequest(ctx context.Context, sid, acct, reg string, req authzRequest) map[string]any {
	allPolicies, _ := extraservices.ListTyped[StoredPolicy](ctx, s.store, sid, acct, reg, kindPolicy)
	candidates := make([]PolicyItem, 0, len(allPolicies))
	for _, pol := range allPolicies {
		if pol.PolicyStoreID != req.PolicyStoreID {
			continue
		}
		if st, ok := pol.Definition["static"].(map[string]any); ok {
			if stmt, _ := st["statement"].(string); strings.TrimSpace(stmt) != "" {
				candidates = append(candidates, PolicyItem{PolicyID: pol.PolicyID, Statement: stmt})
			}
			continue
		}
		if tl, ok := pol.Definition["templateLinked"].(map[string]any); ok {
			tmplID, _ := tl["policyTemplateId"].(string)
			var tmpl PolicyTemplate
			if ok, _ := s.store.Get(ctx, sid, acct, reg, kindTemplate, req.PolicyStoreID+"|"+tmplID, &tmpl); ok {
				var pRef, rRef *EntityRef
				if pm, ok := tl["principal"].(map[string]any); ok {
					et, _ := pm["entityType"].(string)
					id, _ := pm["entityId"].(string)
					if et != "" && id != "" {
						pRef = &EntityRef{EntityType: et, EntityID: id}
					}
				}
				if rm, ok := tl["resource"].(map[string]any); ok {
					et, _ := rm["entityType"].(string)
					id, _ := rm["entityId"].(string)
					if et != "" && id != "" {
						rRef = &EntityRef{EntityType: et, EntityID: id}
					}
				}
				candidates = append(candidates, PolicyItem{
					PolicyID:  pol.PolicyID,
					Statement: substituteTemplate(tmpl.Statement, pRef, rRef),
				})
			}
		}
	}

	ctxMap := map[string]any{}
	if cm, ok := req.Context["contextMap"].(map[string]any); ok {
		for k, v := range cm {
			ctxMap[k] = unwrapCedarAttr(v)
		}
	} else {
		for k, v := range req.Context {
			ctxMap[k] = unwrapCedarAttr(v)
		}
	}

	entMap := make(map[string]EntityRecord, len(req.Entities.EntityList))
	for _, e := range req.Entities.EntityList {
		entMap[e.Identifier.Key()] = EntityRecord{
			Identifier: e.Identifier,
			Attrs:      e.Attributes,
			Parents:    e.Parents,
		}
	}

	out := Evaluate(candidates, EvalInput{
		Principal: req.Principal,
		Action:    req.Action,
		Resource:  req.Resource,
		Context:   ctxMap,
		Entities:  entMap,
	})
	det := make([]map[string]string, 0, len(out.DeterminingPolicies))
	for _, pid := range out.DeterminingPolicies {
		det = append(det, map[string]string{"policyId": pid})
	}
	errs := make([]map[string]string, 0, len(out.Errors))
	for _, e := range out.Errors {
		errs = append(errs, map[string]string{"errorDescription": e})
	}
	return map[string]any{
		"decision":            out.Decision,
		"determiningPolicies": det,
		"errors":              errs,
	}
}
