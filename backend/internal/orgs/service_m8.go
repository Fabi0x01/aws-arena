package orgs

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type Tag struct {
	Key   string `json:"Key"`
	Value string `json:"Value"`
}

type DelegatedAdministrator struct {
	ID                string  `json:"Id"`
	Arn               string  `json:"Arn"`
	Name              string  `json:"Name"`
	Email             string  `json:"Email"`
	Status            string  `json:"Status"`
	ServicePrincipal  string  `json:"ServicePrincipal,omitempty"`
	DelegationEnabled float64 `json:"DelegationEnabledDate,omitempty"`
}

func (s *Store) SetTags(ctx context.Context, sessionID, resourceID string, tags []Tag) error {
	for _, t := range tags {
		if t.Key == "" {
			continue
		}
		if _, err := s.db.DB().ExecContext(ctx,
			`INSERT INTO org_tags (session_id, resource_id, key, value) VALUES (?, ?, ?, ?)
			 ON CONFLICT(session_id, resource_id, key) DO UPDATE SET value=excluded.value`,
			sessionID, resourceID, t.Key, t.Value,
		); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) RemoveTags(ctx context.Context, sessionID, resourceID string, keys []string) error {
	for _, k := range keys {
		if _, err := s.db.DB().ExecContext(ctx, `DELETE FROM org_tags WHERE session_id=? AND resource_id=? AND key=?`, sessionID, resourceID, k); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ListTags(ctx context.Context, sessionID, resourceID string) ([]Tag, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx, `SELECT key, value FROM org_tags WHERE session_id=? AND resource_id=? ORDER BY key`, sessionID, resourceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Tag{}
	for rows.Next() {
		var t Tag
		if err := rows.Scan(&t.Key, &t.Value); err == nil {
			out = append(out, t)
		}
	}
	return out, rows.Err()
}

func (s *Store) ListAllTags(ctx context.Context, sessionID string) (map[string][]Tag, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx, `SELECT resource_id, key, value FROM org_tags WHERE session_id=? ORDER BY resource_id, key`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]Tag{}
	for rows.Next() {
		var rid string
		var t Tag
		if err := rows.Scan(&rid, &t.Key, &t.Value); err == nil {
			out[rid] = append(out[rid], t)
		}
	}
	return out, rows.Err()
}

func (s *Store) RegisterDelegatedAdmin(ctx context.Context, sessionID, accountID, servicePrincipal string) error {
	_, err := s.db.DB().ExecContext(ctx,
		`INSERT INTO org_delegated_admins (session_id, account_id, service_principal, enabled_date) VALUES (?, ?, ?, ?)
		 ON CONFLICT(session_id, account_id, service_principal) DO NOTHING`,
		sessionID, accountID, servicePrincipal, nowStr(),
	)
	return err
}

func (s *Store) DeregisterDelegatedAdmin(ctx context.Context, sessionID, accountID, servicePrincipal string) error {
	_, err := s.db.DB().ExecContext(ctx,
		`DELETE FROM org_delegated_admins WHERE session_id=? AND account_id=? AND service_principal=?`,
		sessionID, accountID, servicePrincipal,
	)
	return err
}

func (s *Store) ListDelegatedAdmins(ctx context.Context, sessionID, servicePrincipal string) ([]DelegatedAdministrator, error) {
	q := `SELECT account_id, service_principal, enabled_date FROM org_delegated_admins WHERE session_id=?`
	args := []any{sessionID}
	if servicePrincipal != "" {
		q += ` AND service_principal=?`
		args = append(args, servicePrincipal)
	}
	q += ` ORDER BY account_id, service_principal`
	rows, err := s.db.ReadDB().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	type daRow struct {
		acctID string
		sp     string
		dt     string
	}
	var rawRows []daRow
	for rows.Next() {
		var r daRow
		if err := rows.Scan(&r.acctID, &r.sp, &r.dt); err != nil {
			_ = rows.Close()
			return nil, err
		}
		rawRows = append(rawRows, r)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]DelegatedAdministrator, 0, len(rawRows))
	for _, r := range rawRows {
		a, _ := s.GetAccount(ctx, sessionID, r.acctID)
		da := DelegatedAdministrator{
			ID:               r.acctID,
			ServicePrincipal: r.sp,
		}
		if t, err := time.Parse(time.RFC3339, r.dt); err == nil {
			da.DelegationEnabled = float64(t.Unix())
		}
		if a != nil {
			da.Arn = a.Arn
			da.Name = a.Name
			da.Email = a.Email
			da.Status = a.Status
		}
		out = append(out, da)
	}
	return out, nil
}

func (s *Service) resourceExists(ctx context.Context, sid, resID string) bool {
	if root, _ := s.store.GetRoot(ctx, sid); root != nil && root.ID == resID {
		return true
	}
	if ou, _ := s.store.GetOU(ctx, sid, resID); ou != nil {
		return true
	}
	if a, _ := s.store.GetAccount(ctx, sid, resID); a != nil {
		return true
	}
	if p, _ := s.store.GetPolicy(ctx, sid, resID); p != nil {
		return true
	}
	return false
}

func (s *Service) serveM8Op(w http.ResponseWriter, ctx context.Context, sid, acct, op string, body map[string]any, str func(string) string) bool {
	switch op {
	case "UpdateOrganizationalUnit":
		if _, err := s.requireMgmt(ctx, sid, acct); err != nil {
			writeOrgsErr(w, err)
			return true
		}
		ouID := str("OrganizationalUnitId")
		name := strings.TrimSpace(str("Name"))
		if ouID == "" || name == "" {
			writeOrgsErr(w, ErrInvalidParameters)
			return true
		}
		ou, _ := s.store.GetOU(ctx, sid, ouID)
		if ou == nil {
			writeOrgsErr(w, ErrEntityNotFound)
			return true
		}
		ou.Name = name
		if err := s.store.putEntity(ctx, sid, "ou", ou.ID, ou.ParentID, ou); err != nil {
			writeOrgsJSON(w, http.StatusInternalServerError, map[string]string{"__type": "ServiceException", "message": err.Error()})
			return true
		}
		writeOrgsJSON(w, http.StatusOK, map[string]any{"OrganizationalUnit": ou})
		return true

	case "CloseAccount":
		org, err := s.requireMgmt(ctx, sid, acct)
		if err != nil {
			writeOrgsErr(w, err)
			return true
		}
		targetAcct := str("AccountId")
		if targetAcct == "" {
			writeOrgsErr(w, ErrInvalidParameters)
			return true
		}
		if targetAcct == org.MasterAccountID {
			writeOrgsJSON(w, http.StatusBadRequest, map[string]string{"__type": "ConstraintViolationException", "message": "cannot close the management account"})
			return true
		}
		a, _ := s.store.GetAccount(ctx, sid, targetAcct)
		if a == nil {
			writeOrgsErr(w, ErrEntityNotFound)
			return true
		}
		if a.Status == "SUSPENDED" {
			writeOrgsJSON(w, http.StatusBadRequest, map[string]string{"__type": "AccountAlreadyClosedException", "message": "account is already closed"})
			return true
		}
		a.Status = "SUSPENDED"
		if err := s.store.putEntity(ctx, sid, "account", a.ID, a.ParentID, a); err != nil {
			writeOrgsJSON(w, http.StatusInternalServerError, map[string]string{"__type": "ServiceException", "message": err.Error()})
			return true
		}
		_, _ = s.store.db.DB().ExecContext(ctx, `DELETE FROM org_delegated_admins WHERE session_id=? AND account_id=?`, sid, a.ID)
		writeOrgsJSON(w, http.StatusOK, map[string]any{})
		return true

	case "DisablePolicyType":
		if _, err := s.requireMgmt(ctx, sid, acct); err != nil {
			writeOrgsErr(w, err)
			return true
		}
		root, _ := s.store.GetRoot(ctx, sid)
		if root == nil || root.ID != str("RootId") {
			writeOrgsErr(w, ErrEntityNotFound)
			return true
		}
		pt := strings.TrimSpace(str("PolicyType"))
		if pt == "" {
			writeOrgsErr(w, ErrInvalidParameters)
			return true
		}
		kept := make([]PolicyType, 0, len(root.PolicyTypes))
		for _, cur := range root.PolicyTypes {
			if cur.Type != pt {
				kept = append(kept, cur)
			}
		}
		root.PolicyTypes = kept
		if err := s.store.putEntity(ctx, sid, "root", root.ID, "", root); err != nil {
			writeOrgsJSON(w, http.StatusInternalServerError, map[string]string{"__type": "ServiceException", "message": err.Error()})
			return true
		}
		s.invalidate(sid)
		writeOrgsJSON(w, http.StatusOK, map[string]any{"Root": root})
		return true

	case "TagResource":
		if _, err := s.requireMgmt(ctx, sid, acct); err != nil {
			writeOrgsErr(w, err)
			return true
		}
		resID := str("ResourceId")
		if !s.resourceExists(ctx, sid, resID) {
			writeOrgsErr(w, ErrEntityNotFound)
			return true
		}
		var tags []Tag
		if rawList, ok := body["Tags"].([]any); ok {
			for _, it := range rawList {
				if m, ok := it.(map[string]any); ok {
					k, _ := m["Key"].(string)
					v, _ := m["Value"].(string)
					if k != "" {
						tags = append(tags, Tag{Key: k, Value: v})
					}
				}
			}
		}
		if err := s.store.SetTags(ctx, sid, resID, tags); err != nil {
			writeOrgsJSON(w, http.StatusInternalServerError, map[string]string{"__type": "ServiceException", "message": err.Error()})
			return true
		}
		writeOrgsJSON(w, http.StatusOK, map[string]any{})
		return true

	case "UntagResource":
		if _, err := s.requireMgmt(ctx, sid, acct); err != nil {
			writeOrgsErr(w, err)
			return true
		}
		resID := str("ResourceId")
		if !s.resourceExists(ctx, sid, resID) {
			writeOrgsErr(w, ErrEntityNotFound)
			return true
		}
		var keys []string
		if rawList, ok := body["TagKeys"].([]any); ok {
			for _, it := range rawList {
				if k, ok := it.(string); ok {
					keys = append(keys, k)
				}
			}
		}
		if err := s.store.RemoveTags(ctx, sid, resID, keys); err != nil {
			writeOrgsJSON(w, http.StatusInternalServerError, map[string]string{"__type": "ServiceException", "message": err.Error()})
			return true
		}
		writeOrgsJSON(w, http.StatusOK, map[string]any{})
		return true

	case "ListTagsForResource":
		resID := str("ResourceId")
		if !s.resourceExists(ctx, sid, resID) {
			writeOrgsErr(w, ErrEntityNotFound)
			return true
		}
		tags, _ := s.store.ListTags(ctx, sid, resID)
		writeOrgsJSON(w, http.StatusOK, map[string]any{"Tags": tags})
		return true

	case "RegisterDelegatedAdministrator":
		org, err := s.requireMgmt(ctx, sid, acct)
		if err != nil {
			writeOrgsErr(w, err)
			return true
		}
		daAcct := str("AccountId")
		sp := str("ServicePrincipal")
		if daAcct == "" || sp == "" {
			writeOrgsErr(w, ErrInvalidParameters)
			return true
		}
		if daAcct == org.MasterAccountID {
			writeOrgsJSON(w, http.StatusBadRequest, map[string]string{"__type": "ConstraintViolationException", "message": "cannot register management account as delegated admin"})
			return true
		}
		a, _ := s.store.GetAccount(ctx, sid, daAcct)
		if a == nil {
			writeOrgsErr(w, ErrEntityNotFound)
			return true
		}
		if a.Status == "SUSPENDED" {
			writeOrgsJSON(w, http.StatusBadRequest, map[string]string{"__type": "ConstraintViolationException", "message": "cannot register a suspended account as delegated admin"})
			return true
		}
		if err := s.store.RegisterDelegatedAdmin(ctx, sid, daAcct, sp); err != nil {
			writeOrgsJSON(w, http.StatusInternalServerError, map[string]string{"__type": "ServiceException", "message": err.Error()})
			return true
		}
		writeOrgsJSON(w, http.StatusOK, map[string]any{})
		return true

	case "ListDelegatedAdministrators":
		list, _ := s.store.ListDelegatedAdmins(ctx, sid, str("ServicePrincipal"))
		writeOrgsJSON(w, http.StatusOK, map[string]any{"DelegatedAdministrators": list})
		return true

	case "DeregisterDelegatedAdministrator":
		if _, err := s.requireMgmt(ctx, sid, acct); err != nil {
			writeOrgsErr(w, err)
			return true
		}
		if err := s.store.DeregisterDelegatedAdmin(ctx, sid, str("AccountId"), str("ServicePrincipal")); err != nil {
			writeOrgsJSON(w, http.StatusInternalServerError, map[string]string{"__type": "ServiceException", "message": err.Error()})
			return true
		}
		writeOrgsJSON(w, http.StatusOK, map[string]any{})
		return true
	}
	return s.handleServiceAccess(w, ctx, sid, acct, op, str)
}

func writeOrgsErr(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	code := "InvalidInputException"
	msg := err.Error()
	if i := strings.Index(msg, ": "); i > 0 {
		code = msg[:i]
		msg = msg[i+2:]
	}
	switch {
	case strings.Contains(code, "AccessDenied"):
		status = http.StatusForbidden
	case strings.Contains(code, "NotFound"):
		status = http.StatusNotFound
	}
	writeOrgsJSON(w, status, map[string]string{"__type": code, "message": fmt.Sprintf("%s", msg)})
}
