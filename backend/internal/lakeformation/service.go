package lakeformation

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindSettings = "lf_settings"
	kindResource = "lf_resource"
	kindPerm     = "lf_perm"
	kindTag      = "lf_tag"
	kindTagAssoc = "lf_tag_assoc"
)

type Principal struct {
	DataLakePrincipalIdentifier string `json:"DataLakePrincipalIdentifier"`
}

type PrincipalPermissions struct {
	Principal   Principal `json:"Principal"`
	Permissions []string  `json:"Permissions"`
}

type DataLakeSettings struct {
	DataLakeAdmins                   []Principal            `json:"DataLakeAdmins"`
	CreateDatabaseDefaultPermissions []PrincipalPermissions `json:"CreateDatabaseDefaultPermissions"`
	CreateTableDefaultPermissions    []PrincipalPermissions `json:"CreateTableDefaultPermissions"`
	AllowExternalDataFiltering       bool                   `json:"AllowExternalDataFiltering"`
}

type ResourceInfo struct {
	ResourceArn          string  `json:"ResourceArn"`
	RoleArn              string  `json:"RoleArn,omitempty"`
	UseServiceLinkedRole bool    `json:"UseServiceLinkedRole,omitempty"`
	LastModified         float64 `json:"LastModified"`
}

type PermissionEntry struct {
	ID                         string         `json:"_id"`
	Principal                  Principal      `json:"Principal"`
	Resource                   map[string]any `json:"Resource"`
	Permissions                []string       `json:"Permissions"`
	PermissionsWithGrantOption []string       `json:"PermissionsWithGrantOption,omitempty"`
}

type LFTag struct {
	CatalogId string   `json:"CatalogId,omitempty"`
	TagKey    string   `json:"TagKey"`
	TagValues []string `json:"TagValues"`
}

type ResourceTagAssoc struct {
	ResourceKey string         `json:"ResourceKey"`
	Resource    map[string]any `json:"Resource"`
	LFTags      []LFTag        `json:"LFTags"`
}

type Service struct {
	db *db.Store
}

func NewService(d *db.Store) *Service { return &Service{db: d} }

func (s *Service) put(ctx context.Context, sid, acct, reg, kind, id string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	_, err = s.db.DB().ExecContext(ctx, `
		INSERT INTO dataplane_resources (session_id, account_id, region, kind, id, data_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, account_id, region, kind, id) DO UPDATE SET data_json=excluded.data_json, updated_at=excluded.updated_at`,
		sid, acct, reg, kind, id, string(raw), time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

func (s *Service) get(ctx context.Context, sid, acct, reg, kind, id string, out any) bool {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx, `
		SELECT data_json FROM dataplane_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id).Scan(&raw)
	if err != nil || errors.Is(err, sql.ErrNoRows) {
		return false
	}
	return json.Unmarshal([]byte(raw), out) == nil
}

func (s *Service) del(ctx context.Context, sid, acct, reg, kind, id string) {
	_, _ = s.db.DB().ExecContext(ctx, `
		DELETE FROM dataplane_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id)
}

func listTyped[T any](ctx context.Context, s *Service, sid, acct, reg, kind string) []T {
	rows, err := s.db.ReadDB().QueryContext(ctx, `
		SELECT data_json FROM dataplane_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? ORDER BY id`,
		sid, acct, reg, kind)
	if err != nil {
		return []T{}
	}
	defer rows.Close()
	out := make([]T, 0)
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) == nil {
			var v T
			if json.Unmarshal([]byte(raw), &v) == nil {
				out = append(out, v)
			}
		}
	}
	return out
}

func (s *Service) getSettings(ctx context.Context, sid, acct, reg string) DataLakeSettings {
	var st DataLakeSettings
	if s.get(ctx, sid, acct, reg, kindSettings, "default", &st) {
		return st
	}
	return DataLakeSettings{
		DataLakeAdmins: []Principal{},
		CreateDatabaseDefaultPermissions: []PrincipalPermissions{
			{Principal: Principal{DataLakePrincipalIdentifier: "IAM_ALLOWED_PRINCIPALS"}, Permissions: []string{"ALL"}},
		},
		CreateTableDefaultPermissions: []PrincipalPermissions{
			{Principal: Principal{DataLakePrincipalIdentifier: "IAM_ALLOWED_PRINCIPALS"}, Permissions: []string{"ALL"}},
		},
	}
}

// EnforceAccess evaluates whether principalARN holds requiredPerm on dbName/tableName
// according to Lake Formation admins, default IAM_ALLOWED_PRINCIPALS mode, explicit
// Database/Table grants, and LF-Tag policy grants.
func (s *Service) EnforceAccess(ctx context.Context, sid, acct, reg, principalARN, dbName, tableName, requiredPerm string) (bool, string) {
	if s.db == nil {
		return true, "lakeformation store not configured"
	}
	st := s.getSettings(ctx, sid, acct, reg)
	for _, adm := range st.DataLakeAdmins {
		if adm.DataLakePrincipalIdentifier == principalARN {
			return true, "data lake administrator"
		}
	}

	perms := listTyped[PermissionEntry](ctx, s, sid, acct, reg, kindPerm)
	hasResourceGrant := false
	reqUpper := strings.ToUpper(requiredPerm)

	// Load LF-Tags attached to the target database or table
	tagAssocs := listTyped[ResourceTagAssoc](ctx, s, sid, acct, reg, kindTagAssoc)
	resourceTags := map[string]map[string]bool{}
	for _, ta := range tagAssocs {
		resDB, resTbl := extractResNames(ta.Resource)
		if resDB == dbName && (resTbl == "" || resTbl == tableName) {
			for _, t := range ta.LFTags {
				if resourceTags[t.TagKey] == nil {
					resourceTags[t.TagKey] = map[string]bool{}
				}
				for _, v := range t.TagValues {
					resourceTags[t.TagKey][v] = true
				}
			}
		}
	}

	for _, pe := range perms {
		if matchesResource(pe.Resource, dbName, tableName, resourceTags) {
			hasResourceGrant = true
			if pe.Principal.DataLakePrincipalIdentifier == principalARN || pe.Principal.DataLakePrincipalIdentifier == "IAM_ALLOWED_PRINCIPALS" {
				for _, gp := range pe.Permissions {
					u := strings.ToUpper(gp)
					if u == "ALL" || u == "SUPER" || u == reqUpper {
						return true, fmt.Sprintf("granted %s by Lake Formation", gp)
					}
				}
			}
		}
	}

	// If no explicit Lake Formation grants restrict this resource, fall back to IAM_ALLOWED_PRINCIPALS default.
	if !hasResourceGrant {
		defaults := st.CreateDatabaseDefaultPermissions
		if tableName != "" {
			defaults = st.CreateTableDefaultPermissions
		}
		for _, d := range defaults {
			if d.Principal.DataLakePrincipalIdentifier == "IAM_ALLOWED_PRINCIPALS" {
				for _, gp := range d.Permissions {
					u := strings.ToUpper(gp)
					if u == "ALL" || u == reqUpper {
						return true, "IAM_ALLOWED_PRINCIPALS default"
					}
				}
			}
		}
	}
	return false, fmt.Sprintf("AccessDenied: principal %s lacks Lake Formation permission %s on %s.%s", principalARN, requiredPerm, dbName, tableName)
}

func extractResNames(res map[string]any) (dbName, tableName string) {
	if dbm, ok := res["Database"].(map[string]any); ok {
		dbName, _ = dbm["Name"].(string)
	}
	if tm, ok := res["Table"].(map[string]any); ok {
		dbName, _ = tm["DatabaseName"].(string)
		tableName, _ = tm["Name"].(string)
	}
	return dbName, tableName
}

func matchesResource(res map[string]any, dbName, tableName string, resourceTags map[string]map[string]bool) bool {
	if dbm, ok := res["Database"].(map[string]any); ok {
		if n, _ := dbm["Name"].(string); n == dbName {
			return true
		}
	}
	if tm, ok := res["Table"].(map[string]any); ok {
		tdb, _ := tm["DatabaseName"].(string)
		tn, _ := tm["Name"].(string)
		if tdb == dbName && (tn == tableName || tn == "" || tableName == "") {
			return true
		}
	}
	if pol, ok := res["LFTagPolicy"].(map[string]any); ok {
		if expr, ok := pol["Expression"].([]any); ok && len(expr) > 0 {
			allMatch := true
			for _, raw := range expr {
				m, ok := raw.(map[string]any)
				if !ok {
					allMatch = false
					break
				}
				tk, _ := m["TagKey"].(string)
				vals, _ := m["TagValues"].([]any)
				tagSet := resourceTags[tk]
				matched := false
				for _, v := range vals {
					if vs, ok := v.(string); ok && tagSet[vs] {
						matched = true
						break
					}
				}
				if !matched {
					allMatch = false
					break
				}
			}
			if allMatch {
				return true
			}
		}
	}
	return false
}

func permID(principal string, res map[string]any) string {
	b, _ := json.Marshal(res)
	return fmt.Sprintf("%s|%s", principal, string(b))
}

func resourceKey(res map[string]any) string {
	b, _ := json.Marshal(res)
	return string(b)
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || s.db == nil {
		return false
	}
	ctx, sid, acct, reg := r.Context(), caller.SessionID, caller.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	now := float64(time.Now().UTC().Unix())

	switch p.Operation {
	case "GetDataLakeSettings":
		writeJSON(w, 200, map[string]any{"DataLakeSettings": s.getSettings(ctx, sid, acct, reg)})
		return true

	case "PutDataLakeSettings":
		var req struct {
			DataLakeSettings DataLakeSettings `json:"DataLakeSettings"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		_ = s.put(ctx, sid, acct, reg, kindSettings, "default", req.DataLakeSettings)
		writeJSON(w, 200, map[string]any{})
		return true

	case "RegisterResource":
		var req struct {
			ResourceArn          string `json:"ResourceArn"`
			RoleArn              string `json:"RoleArn"`
			UseServiceLinkedRole bool   `json:"UseServiceLinkedRole"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.ResourceArn == "" {
			writeErr(w, 400, "InvalidInputException", "ResourceArn is required")
			return true
		}
		info := ResourceInfo{
			ResourceArn:          req.ResourceArn,
			RoleArn:              req.RoleArn,
			UseServiceLinkedRole: req.UseServiceLinkedRole,
			LastModified:         now,
		}
		_ = s.put(ctx, sid, acct, reg, kindResource, req.ResourceArn, info)
		writeJSON(w, 200, map[string]any{})
		return true

	case "DescribeResource":
		var req struct {
			ResourceArn string `json:"ResourceArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var info ResourceInfo
		if !s.get(ctx, sid, acct, reg, kindResource, req.ResourceArn, &info) {
			writeErr(w, 404, "EntityNotFoundException", "Resource not registered")
			return true
		}
		writeJSON(w, 200, map[string]any{"ResourceInfo": info})
		return true

	case "DeregisterResource":
		var req struct {
			ResourceArn string `json:"ResourceArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		s.del(ctx, sid, acct, reg, kindResource, req.ResourceArn)
		writeJSON(w, 200, map[string]any{})
		return true

	case "ListResources":
		writeJSON(w, 200, map[string]any{"ResourceInfoList": listTyped[ResourceInfo](ctx, s, sid, acct, reg, kindResource)})
		return true

	case "GrantPermissions":
		var req PermissionEntry
		_ = json.Unmarshal(p.RawBody, &req)
		id := permID(req.Principal.DataLakePrincipalIdentifier, req.Resource)
		req.ID = id
		var existing PermissionEntry
		if s.get(ctx, sid, acct, reg, kindPerm, id, &existing) {
			req.Permissions = mergeUnique(existing.Permissions, req.Permissions)
			req.PermissionsWithGrantOption = mergeUnique(existing.PermissionsWithGrantOption, req.PermissionsWithGrantOption)
		}
		_ = s.put(ctx, sid, acct, reg, kindPerm, id, req)
		writeJSON(w, 200, map[string]any{})
		return true

	case "RevokePermissions":
		var req PermissionEntry
		_ = json.Unmarshal(p.RawBody, &req)
		id := permID(req.Principal.DataLakePrincipalIdentifier, req.Resource)
		var existing PermissionEntry
		if s.get(ctx, sid, acct, reg, kindPerm, id, &existing) {
			rem := subtractSlice(existing.Permissions, req.Permissions)
			if len(rem) == 0 {
				s.del(ctx, sid, acct, reg, kindPerm, id)
			} else {
				existing.Permissions = rem
				_ = s.put(ctx, sid, acct, reg, kindPerm, id, existing)
			}
		}
		writeJSON(w, 200, map[string]any{})
		return true

	case "ListPermissions":
		all := listTyped[PermissionEntry](ctx, s, sid, acct, reg, kindPerm)
		writeJSON(w, 200, map[string]any{"PrincipalResourcePermissions": all})
		return true

	case "BatchGrantPermissions":
		var req struct {
			Entries []PermissionEntry `json:"Entries"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		for _, e := range req.Entries {
			id := permID(e.Principal.DataLakePrincipalIdentifier, e.Resource)
			e.ID = id
			_ = s.put(ctx, sid, acct, reg, kindPerm, id, e)
		}
		writeJSON(w, 200, map[string]any{"Failures": []any{}})
		return true

	case "BatchRevokePermissions":
		var req struct {
			Entries []PermissionEntry `json:"Entries"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		for _, e := range req.Entries {
			s.del(ctx, sid, acct, reg, kindPerm, permID(e.Principal.DataLakePrincipalIdentifier, e.Resource))
		}
		writeJSON(w, 200, map[string]any{"Failures": []any{}})
		return true

	case "CreateLFTag":
		var req LFTag
		_ = json.Unmarshal(p.RawBody, &req)
		if req.TagKey == "" {
			writeErr(w, 400, "InvalidInputException", "TagKey is required")
			return true
		}
		req.CatalogId = acct
		_ = s.put(ctx, sid, acct, reg, kindTag, req.TagKey, req)
		writeJSON(w, 200, map[string]any{})
		return true

	case "GetLFTag":
		var req struct {
			TagKey string `json:"TagKey"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var tag LFTag
		if !s.get(ctx, sid, acct, reg, kindTag, req.TagKey, &tag) {
			writeErr(w, 404, "EntityNotFoundException", "LF-Tag not found")
			return true
		}
		writeJSON(w, 200, tag)
		return true

	case "UpdateLFTag":
		var req struct {
			TagKey            string   `json:"TagKey"`
			TagValuesToAdd    []string `json:"TagValuesToAdd"`
			TagValuesToDelete []string `json:"TagValuesToDelete"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var tag LFTag
		if !s.get(ctx, sid, acct, reg, kindTag, req.TagKey, &tag) {
			writeErr(w, 404, "EntityNotFoundException", "LF-Tag not found")
			return true
		}
		tag.TagValues = subtractSlice(mergeUnique(tag.TagValues, req.TagValuesToAdd), req.TagValuesToDelete)
		_ = s.put(ctx, sid, acct, reg, kindTag, req.TagKey, tag)
		writeJSON(w, 200, map[string]any{})
		return true

	case "DeleteLFTag":
		var req struct {
			TagKey string `json:"TagKey"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		s.del(ctx, sid, acct, reg, kindTag, req.TagKey)
		writeJSON(w, 200, map[string]any{})
		return true

	case "ListLFTags":
		writeJSON(w, 200, map[string]any{"LFTags": listTyped[LFTag](ctx, s, sid, acct, reg, kindTag)})
		return true

	case "AddLFTagsToResource":
		var req struct {
			Resource map[string]any `json:"Resource"`
			LFTags   []LFTag        `json:"LFTags"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		rk := resourceKey(req.Resource)
		var assoc ResourceTagAssoc
		if !s.get(ctx, sid, acct, reg, kindTagAssoc, rk, &assoc) {
			assoc = ResourceTagAssoc{ResourceKey: rk, Resource: req.Resource}
		}
		assoc.LFTags = mergeTags(assoc.LFTags, req.LFTags)
		_ = s.put(ctx, sid, acct, reg, kindTagAssoc, rk, assoc)
		writeJSON(w, 200, map[string]any{"Failures": []any{}})
		return true

	case "RemoveLFTagsFromResource":
		var req struct {
			Resource map[string]any `json:"Resource"`
			LFTags   []LFTag        `json:"LFTags"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		rk := resourceKey(req.Resource)
		var assoc ResourceTagAssoc
		if s.get(ctx, sid, acct, reg, kindTagAssoc, rk, &assoc) {
			delKeys := map[string]bool{}
			for _, t := range req.LFTags {
				delKeys[t.TagKey] = true
			}
			kept := make([]LFTag, 0, len(assoc.LFTags))
			for _, t := range assoc.LFTags {
				if !delKeys[t.TagKey] {
					kept = append(kept, t)
				}
			}
			assoc.LFTags = kept
			_ = s.put(ctx, sid, acct, reg, kindTagAssoc, rk, assoc)
		}
		writeJSON(w, 200, map[string]any{"Failures": []any{}})
		return true

	case "GetResourceLFTags":
		var req struct {
			Resource map[string]any `json:"Resource"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var assoc ResourceTagAssoc
		_ = s.get(ctx, sid, acct, reg, kindTagAssoc, resourceKey(req.Resource), &assoc)
		out := map[string]any{}
		if _, ok := req.Resource["Table"]; ok {
			out["LFTagsOnTable"] = assoc.LFTags
		} else {
			out["LFTagOnDatabase"] = assoc.LFTags
		}
		writeJSON(w, 200, out)
		return true
	}
	return false
}

func mergeUnique(a, b []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(a)+len(b))
	for _, x := range append(append([]string{}, a...), b...) {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

func subtractSlice(a, remove []string) []string {
	rm := map[string]bool{}
	for _, x := range remove {
		rm[x] = true
	}
	out := make([]string, 0, len(a))
	for _, x := range a {
		if !rm[x] {
			out = append(out, x)
		}
	}
	return out
}

func mergeTags(existing, incoming []LFTag) []LFTag {
	m := map[string]LFTag{}
	for _, t := range existing {
		m[t.TagKey] = t
	}
	for _, t := range incoming {
		m[t.TagKey] = t
	}
	out := make([]LFTag, 0, len(m))
	for _, t := range m {
		out = append(out, t)
	}
	return out
}

func randID(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("X-Amzn-Errortype", code)
	writeJSON(w, status, map[string]string{"message": msg})
}
