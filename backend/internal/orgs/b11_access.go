package orgs

import (
	"context"
	"net/http"
	"time"
)

type EnabledServicePrincipal struct {
	ServicePrincipal string  `json:"ServicePrincipal"`
	DateEnabled      float64 `json:"DateEnabled"`
}

func (s *Service) handleServiceAccess(w http.ResponseWriter, ctx context.Context, sid, acct, op string, str func(string) string) bool {
	switch op {
	case "EnableAWSServiceAccess":
		if _, err := s.requireMgmt(ctx, sid, acct); err != nil {
			writeOrgsErr(w, err)
			return true
		}
		sp := str("ServicePrincipal")
		if sp == "" {
			writeOrgsErr(w, ErrInvalidParameters)
			return true
		}
		rec := EnabledServicePrincipal{
			ServicePrincipal: sp,
			DateEnabled:      float64(time.Now().UTC().Unix()),
		}
		if err := s.store.putEntity(ctx, sid, "service_access", sp, "", rec); err != nil {
			writeOrgsJSON(w, http.StatusInternalServerError, map[string]string{"__type": "ServiceException", "message": err.Error()})
			return true
		}
		writeOrgsJSON(w, http.StatusOK, map[string]any{})
		return true

	case "DisableAWSServiceAccess":
		if _, err := s.requireMgmt(ctx, sid, acct); err != nil {
			writeOrgsErr(w, err)
			return true
		}
		sp := str("ServicePrincipal")
		if sp == "" {
			writeOrgsErr(w, ErrInvalidParameters)
			return true
		}
		_ = s.store.deleteEntity(ctx, sid, "service_access", sp)
		writeOrgsJSON(w, http.StatusOK, map[string]any{})
		return true

	case "ListAWSServiceAccessForOrganization":
		if _, err := s.requireMgmt(ctx, sid, acct); err != nil {
			writeOrgsErr(w, err)
			return true
		}
		items, _ := listEntities[EnabledServicePrincipal](ctx, s.store, sid, "service_access", "")
		out := make([]EnabledServicePrincipal, 0, len(items))
		for _, it := range items {
			out = append(out, it.val)
		}
		writeOrgsJSON(w, http.StatusOK, map[string]any{"EnabledServicePrincipals": out})
		return true
	}
	return false
}

func (s *Service) isServiceAccessEnabled(ctx context.Context, sid, sp string) bool {
	var rec EnabledServicePrincipal
	ok, _, _ := s.store.getEntity(ctx, sid, "service_access", sp, &rec)
	return ok
}
