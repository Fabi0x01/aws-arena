package sso

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func (s *Service) handleIdentityStore(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	ctx := r.Context()
	sid := caller.SessionID
	var req map[string]any
	if len(p.RawBody) > 0 {
		_ = json.Unmarshal(p.RawBody, &req)
	}
	if req == nil {
		req = map[string]any{}
	}
	str := func(k string) string { v, _ := req[k].(string); return strings.TrimSpace(v) }
	storeID := str("IdentityStoreId")

	switch p.Operation {
	case "CreateUser":
		uname := str("UserName")
		if storeID == "" || uname == "" {
			writeSSOErr(w, http.StatusBadRequest, "ValidationException", "IdentityStoreId and UserName are required")
			return true
		}
		u := IdentityUser{
			UserID:          "u-" + randHex(6),
			IdentityStoreID: storeID,
			UserName:        uname,
			DisplayName:     str("DisplayName"),
			CreatedDate:     nowStr(),
		}
		if emails, ok := req["Emails"].([]any); ok && len(emails) > 0 {
			if em, ok := emails[0].(map[string]any); ok {
				u.Email, _ = em["Value"].(string)
			}
		}
		if err := s.store.PutIdentity(ctx, sid, storeID, u.UserID, "user", u.UserName, u); err != nil {
			writeSSOErr(w, http.StatusInternalServerError, "InternalServerException", err.Error())
			return true
		}
		writeSSOJSON(w, http.StatusOK, map[string]any{"IdentityStoreId": storeID, "UserId": u.UserID})
		return true

	case "DescribeUser":
		var u IdentityUser
		ok, err := s.store.GetIdentity(ctx, sid, storeID, str("UserId"), "user", &u)
		if err != nil || !ok {
			writeSSOErr(w, http.StatusNotFound, "ResourceNotFoundException", "user not found")
			return true
		}
		writeSSOJSON(w, http.StatusOK, u)
		return true

	case "ListUsers":
		raw, err := s.store.ListIdentities(ctx, sid, storeID, "user")
		if err != nil {
			writeSSOErr(w, http.StatusInternalServerError, "InternalServerException", err.Error())
			return true
		}
		users := make([]IdentityUser, 0, len(raw))
		for _, b := range raw {
			var u IdentityUser
			if json.Unmarshal(b, &u) == nil {
				users = append(users, u)
			}
		}
		writeSSOJSON(w, http.StatusOK, map[string]any{"Users": users})
		return true

	case "DeleteUser":
		uid := str("UserId")
		_ = s.store.DeleteIdentity(ctx, sid, storeID, uid, "user")
		s.cleanupPrincipalAssignments(ctx, sid, "USER", uid)
		writeSSOJSON(w, http.StatusOK, map[string]any{})
		return true

	case "CreateGroup":
		name := str("DisplayName")
		if storeID == "" || name == "" {
			writeSSOErr(w, http.StatusBadRequest, "ValidationException", "IdentityStoreId and DisplayName are required")
			return true
		}
		g := IdentityGroup{
			GroupID:         "g-" + randHex(6),
			IdentityStoreID: storeID,
			DisplayName:     name,
			Description:     str("Description"),
			CreatedDate:     nowStr(),
		}
		if err := s.store.PutIdentity(ctx, sid, storeID, g.GroupID, "group", g.DisplayName, g); err != nil {
			writeSSOErr(w, http.StatusInternalServerError, "InternalServerException", err.Error())
			return true
		}
		writeSSOJSON(w, http.StatusOK, map[string]any{"IdentityStoreId": storeID, "GroupId": g.GroupID})
		return true

	case "DescribeGroup":
		var g IdentityGroup
		ok, err := s.store.GetIdentity(ctx, sid, storeID, str("GroupId"), "group", &g)
		if err != nil || !ok {
			writeSSOErr(w, http.StatusNotFound, "ResourceNotFoundException", "group not found")
			return true
		}
		writeSSOJSON(w, http.StatusOK, g)
		return true

	case "ListGroups":
		raw, err := s.store.ListIdentities(ctx, sid, storeID, "group")
		if err != nil {
			writeSSOErr(w, http.StatusInternalServerError, "InternalServerException", err.Error())
			return true
		}
		groups := make([]IdentityGroup, 0, len(raw))
		for _, b := range raw {
			var g IdentityGroup
			if json.Unmarshal(b, &g) == nil {
				groups = append(groups, g)
			}
		}
		writeSSOJSON(w, http.StatusOK, map[string]any{"Groups": groups})
		return true

	case "DeleteGroup":
		gid := str("GroupId")
		_ = s.store.DeleteIdentity(ctx, sid, storeID, gid, "group")
		s.cleanupPrincipalAssignments(ctx, sid, "GROUP", gid)
		writeSSOJSON(w, http.StatusOK, map[string]any{})
		return true

	case "CreateGroupMembership":
		gid := str("GroupId")
		uid := ""
		if mem, ok := req["MemberId"].(map[string]any); ok {
			uid, _ = mem["UserId"].(string)
		}
		if storeID == "" || gid == "" || uid == "" {
			writeSSOErr(w, http.StatusBadRequest, "ValidationException", "IdentityStoreId, GroupId, and MemberId.UserId are required")
			return true
		}
		m := GroupMembership{
			MembershipID:    "gm-" + randHex(6),
			IdentityStoreID: storeID,
			GroupID:         gid,
			MemberUserID:    uid,
		}
		if err := s.store.PutMembership(ctx, sid, m); err != nil {
			writeSSOErr(w, http.StatusInternalServerError, "InternalServerException", err.Error())
			return true
		}
		writeSSOJSON(w, http.StatusOK, map[string]any{"IdentityStoreId": storeID, "MembershipId": m.MembershipID})
		return true

	case "DeleteGroupMembership":
		_ = s.store.DeleteMembership(ctx, sid, storeID, str("MembershipId"))
		writeSSOJSON(w, http.StatusOK, map[string]any{})
		return true

	case "ListGroupMemberships":
		list, err := s.store.ListMemberships(ctx, sid, storeID, str("GroupId"), "")
		if err != nil {
			writeSSOErr(w, http.StatusInternalServerError, "InternalServerException", err.Error())
			return true
		}
		out := make([]map[string]any, 0, len(list))
		for _, m := range list {
			out = append(out, map[string]any{
				"IdentityStoreId": m.IdentityStoreID,
				"MembershipId":    m.MembershipID,
				"GroupId":         m.GroupID,
				"MemberId":        map[string]string{"UserId": m.MemberUserID},
			})
		}
		writeSSOJSON(w, http.StatusOK, map[string]any{"GroupMemberships": out})
		return true

	case "ListGroupMembershipsForMember":
		uid := ""
		if mem, ok := req["MemberId"].(map[string]any); ok {
			uid, _ = mem["UserId"].(string)
		}
		list, err := s.store.ListMemberships(ctx, sid, storeID, "", uid)
		if err != nil {
			writeSSOErr(w, http.StatusInternalServerError, "InternalServerException", err.Error())
			return true
		}
		out := make([]map[string]any, 0, len(list))
		for _, m := range list {
			out = append(out, map[string]any{
				"IdentityStoreId": m.IdentityStoreID,
				"MembershipId":    m.MembershipID,
				"GroupId":         m.GroupID,
				"MemberId":        map[string]string{"UserId": m.MemberUserID},
			})
		}
		writeSSOJSON(w, http.StatusOK, map[string]any{"GroupMemberships": out})
		return true
	}
	return false
}
