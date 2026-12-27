package iam

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

func parseIAMTags(vals url.Values) map[string]string {
	out := map[string]string{}
	for i := 1; i <= 50; i++ {
		k := vals.Get(fmt.Sprintf("Tags.member.%d.Key", i))
		if k == "" {
			break
		}
		out[k] = vals.Get(fmt.Sprintf("Tags.member.%d.Value", i))
	}
	return out
}

func formatIAMTags(tags map[string]string) string {
	if len(tags) == 0 {
		return "<Tags/>"
	}
	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("<Tags>")
	for _, k := range keys {
		fmt.Fprintf(&b, "<member><Key>%s</Key><Value>%s</Value></member>", xmlEscape(k), xmlEscape(tags[k]))
	}
	b.WriteString("</Tags>")
	return b.String()
}

func (s *Service) serveM8Query(w http.ResponseWriter, r *http.Request, sid, accountID, principalARN, action string) bool {
	ctx := r.Context()
	f := r.Form

	switch action {
	case "ListGroups":
		groups, _ := s.store.ListPrincipalsByAccount(ctx, sid, accountID, "group")
		var items strings.Builder
		for _, g := range groups {
			fmt.Fprintf(&items, `<member><GroupName>%s</GroupName><GroupId>AGPA%s</GroupId><Arn>%s</Arn><Path>/</Path></member>`,
				xmlEscape(g.Name), stableID(g.ARN), xmlEscape(g.ARN))
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<ListGroupsResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><ListGroupsResult><Groups>%s</Groups><IsTruncated>false</IsTruncated></ListGroupsResult></ListGroupsResponse>`, items.String()))
		return true

	case "GetGroup":
		name := f.Get("GroupName")
		gARN := fmt.Sprintf("arn:aws:iam::%s:group/%s", accountID, name)
		g, _ := s.store.GetPrincipal(ctx, sid, gARN)
		if g == nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Group not found: "+name)
			return true
		}
		users, _ := s.store.ListPrincipalsByAccount(ctx, sid, accountID, "user")
		var members strings.Builder
		for _, u := range users {
			for _, mg := range u.Groups {
				if mg == gARN {
					fmt.Fprintf(&members, `<member><UserName>%s</UserName><UserId>AIDA%s</UserId><Arn>%s</Arn><Path>/</Path></member>`,
						xmlEscape(u.Name), stableID(u.ARN), xmlEscape(u.ARN))
					break
				}
			}
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<GetGroupResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><GetGroupResult><Group><GroupName>%s</GroupName><GroupId>AGPA%s</GroupId><Arn>%s</Arn><Path>/</Path></Group><Users>%s</Users><IsTruncated>false</IsTruncated></GetGroupResult></GetGroupResponse>`,
			xmlEscape(g.Name), stableID(g.ARN), xmlEscape(g.ARN), members.String()))
		return true

	case "AttachGroupPolicy":
		gARN := fmt.Sprintf("arn:aws:iam::%s:group/%s", accountID, f.Get("GroupName"))
		polARN := f.Get("PolicyArn")
		if !canReferencePolicy(accountID, polARN) {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Policy not found: "+polARN)
			return true
		}
		if pol, _ := s.store.GetPolicy(ctx, sid, polARN); pol == nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Policy not found: "+polARN)
			return true
		}
		if err := s.store.AttachManagedPolicy(ctx, sid, gARN, polARN); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<AttachGroupPolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "DetachGroupPolicy":
		gARN := fmt.Sprintf("arn:aws:iam::%s:group/%s", accountID, f.Get("GroupName"))
		if err := s.store.DetachManagedPolicy(ctx, sid, gARN, f.Get("PolicyArn")); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<DetachGroupPolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "ListAttachedGroupPolicies":
		gARN := fmt.Sprintf("arn:aws:iam::%s:group/%s", accountID, f.Get("GroupName"))
		g, _ := s.store.GetPrincipal(ctx, sid, gARN)
		if g == nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Group not found")
			return true
		}
		var items strings.Builder
		for _, pa := range g.AttachedPolicies {
			pn := pa
			if idx := strings.LastIndex(pa, "/"); idx >= 0 {
				pn = pa[idx+1:]
			}
			fmt.Fprintf(&items, `<member><PolicyName>%s</PolicyName><PolicyArn>%s</PolicyArn></member>`, xmlEscape(pn), xmlEscape(pa))
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<ListAttachedGroupPoliciesResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><ListAttachedGroupPoliciesResult><AttachedPolicies>%s</AttachedPolicies><IsTruncated>false</IsTruncated></ListAttachedGroupPoliciesResult></ListAttachedGroupPoliciesResponse>`, items.String()))
		return true

	case "PutGroupPolicy":
		var doc PolicyDoc
		if err := json.Unmarshal([]byte(f.Get("PolicyDocument")), &doc); err != nil {
			writeIAMError(w, http.StatusBadRequest, "MalformedPolicyDocument", err.Error())
			return true
		}
		if err := ValidatePolicyDoc(doc); err != nil {
			writeIAMError(w, http.StatusBadRequest, "MalformedPolicyDocument", err.Error())
			return true
		}
		gARN := fmt.Sprintf("arn:aws:iam::%s:group/%s", accountID, f.Get("GroupName"))
		if err := s.store.PutInlinePolicy(ctx, sid, gARN, f.Get("PolicyName"), doc); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<PutGroupPolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "GetGroupPolicy":
		gARN := fmt.Sprintf("arn:aws:iam::%s:group/%s", accountID, f.Get("GroupName"))
		pn := f.Get("PolicyName")
		g, _ := s.store.GetPrincipal(ctx, sid, gARN)
		if g == nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Group not found")
			return true
		}
		doc, ok := g.InlinePolicies[pn]
		if !ok {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Policy not found: "+pn)
			return true
		}
		raw, _ := json.Marshal(doc)
		writeXML(w, http.StatusOK, fmt.Sprintf(`<GetGroupPolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><GetGroupPolicyResult><GroupName>%s</GroupName><PolicyName>%s</PolicyName><PolicyDocument>%s</PolicyDocument></GetGroupPolicyResult></GetGroupPolicyResponse>`,
			xmlEscape(g.Name), xmlEscape(pn), xmlEscape(url.QueryEscape(string(raw)))))
		return true

	case "DeleteGroupPolicy":
		gARN := fmt.Sprintf("arn:aws:iam::%s:group/%s", accountID, f.Get("GroupName"))
		if err := s.store.DeleteInlinePolicy(ctx, sid, gARN, f.Get("PolicyName")); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<DeleteGroupPolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "ListGroupPolicies":
		gARN := fmt.Sprintf("arn:aws:iam::%s:group/%s", accountID, f.Get("GroupName"))
		g, _ := s.store.GetPrincipal(ctx, sid, gARN)
		if g == nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Group not found")
			return true
		}
		names := make([]string, 0, len(g.InlinePolicies))
		for n := range g.InlinePolicies {
			names = append(names, n)
		}
		sort.Strings(names)
		var items strings.Builder
		for _, n := range names {
			fmt.Fprintf(&items, `<member>%s</member>`, xmlEscape(n))
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<ListGroupPoliciesResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><ListGroupPoliciesResult><PolicyNames>%s</PolicyNames><IsTruncated>false</IsTruncated></ListGroupPoliciesResult></ListGroupPoliciesResponse>`, items.String()))
		return true

	case "ListAccessKeys":
		userName := f.Get("UserName")
		if userName == "" {
			if idx := strings.LastIndex(principalARN, ":user/"); idx >= 0 {
				userName = principalARN[idx+len(":user/"):]
			}
		}
		uARN := fmt.Sprintf("arn:aws:iam::%s:user/%s", accountID, userName)
		u, _ := s.store.GetPrincipal(ctx, sid, uARN)
		if u == nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "User not found: "+userName)
			return true
		}
		var items strings.Builder
		for _, k := range u.AccessKeys {
			fmt.Fprintf(&items, `<member><UserName>%s</UserName><AccessKeyId>%s</AccessKeyId><Status>%s</Status><CreateDate>%s</CreateDate></member>`,
				xmlEscape(u.Name), xmlEscape(k.AccessKeyID), xmlEscape(k.Status), xmlEscape(k.CreatedAt))
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<ListAccessKeysResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><ListAccessKeysResult><AccessKeyMetadata>%s</AccessKeyMetadata><IsTruncated>false</IsTruncated></ListAccessKeysResult></ListAccessKeysResponse>`, items.String()))
		return true

	case "UpdateAccessKey":
		userName := f.Get("UserName")
		akID := f.Get("AccessKeyId")
		status := f.Get("Status")
		if status != "Active" && status != "Inactive" {
			writeIAMError(w, http.StatusBadRequest, "InvalidInput", "Status must be Active or Inactive")
			return true
		}
		uARN := fmt.Sprintf("arn:aws:iam::%s:user/%s", accountID, userName)
		if err := s.store.UpdateAccessKeyStatus(ctx, sid, uARN, akID, status); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		if s.onKeyStatus != nil {
			s.onKeyStatus(ctx, sid, akID, status == "Active")
		}
		writeXML(w, http.StatusOK, `<UpdateAccessKeyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "DeleteAccessKey":
		userName := f.Get("UserName")
		akID := f.Get("AccessKeyId")
		uARN := fmt.Sprintf("arn:aws:iam::%s:user/%s", accountID, userName)
		if err := s.store.RemoveAccessKey(ctx, sid, uARN, akID); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		if s.onKeyDelete != nil {
			s.onKeyDelete(ctx, sid, akID)
		}
		writeXML(w, http.StatusOK, `<DeleteAccessKeyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "TagRole":
		rARN := s.store.ResolveRoleARN(ctx, sid, accountID, f.Get("RoleName"))
		if err := s.store.TagPrincipal(ctx, sid, rARN, parseIAMTags(f)); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<TagRoleResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "UntagRole":
		rARN := s.store.ResolveRoleARN(ctx, sid, accountID, f.Get("RoleName"))
		if err := s.store.UntagPrincipal(ctx, sid, rARN, memberList(f, "TagKeys")); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<UntagRoleResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "TagUser":
		uARN := fmt.Sprintf("arn:aws:iam::%s:user/%s", accountID, f.Get("UserName"))
		if err := s.store.TagPrincipal(ctx, sid, uARN, parseIAMTags(f)); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<TagUserResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "UntagUser":
		uARN := fmt.Sprintf("arn:aws:iam::%s:user/%s", accountID, f.Get("UserName"))
		if err := s.store.UntagPrincipal(ctx, sid, uARN, memberList(f, "TagKeys")); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<UntagUserResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "ListUserTags":
		uARN := fmt.Sprintf("arn:aws:iam::%s:user/%s", accountID, f.Get("UserName"))
		u, _ := s.store.GetPrincipal(ctx, sid, uARN)
		if u == nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "User not found")
			return true
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<ListUserTagsResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><ListUserTagsResult>%s<IsTruncated>false</IsTruncated></ListUserTagsResult></ListUserTagsResponse>`, formatIAMTags(u.Tags)))
		return true

	case "CreatePolicyVersion":
		polARN := f.Get("PolicyArn")
		if IsAWSManagedPolicyARN(polARN) {
			writeIAMError(w, http.StatusForbidden, "AccessDenied", "Cannot modify AWS-managed policy: "+polARN)
			return true
		}
		if extractARNAccount(polARN) != accountID {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Policy not found: "+polARN)
			return true
		}
		var doc PolicyDoc
		if err := json.Unmarshal([]byte(f.Get("PolicyDocument")), &doc); err != nil {
			writeIAMError(w, http.StatusBadRequest, "MalformedPolicyDocument", err.Error())
			return true
		}
		if err := ValidatePolicyDoc(doc); err != nil {
			writeIAMError(w, http.StatusBadRequest, "MalformedPolicyDocument", err.Error())
			return true
		}
		setDef := strings.EqualFold(f.Get("SetAsDefault"), "true")
		v, err := s.store.CreatePolicyVersion(ctx, sid, polARN, doc, setDef)
		if err != nil {
			code := "NoSuchEntity"
			status := http.StatusNotFound
			if strings.HasPrefix(err.Error(), "LimitExceeded") {
				code = "LimitExceeded"
				status = http.StatusConflict
			} else if strings.HasPrefix(err.Error(), "Conflict") {
				code = "EntityAlreadyExists"
				status = http.StatusConflict
			}
			writeIAMError(w, status, code, err.Error())
			return true
		}
		if setDef {
			s.eval.Invalidate(sid)
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<CreatePolicyVersionResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><CreatePolicyVersionResult><PolicyVersion><VersionId>%s</VersionId><IsDefaultVersion>%t</IsDefaultVersion><CreateDate>%s</CreateDate></PolicyVersion></CreatePolicyVersionResult></CreatePolicyVersionResponse>`,
			xmlEscape(v.VersionID), v.IsDefault, xmlEscape(v.CreatedAt)))
		return true

	case "SetDefaultPolicyVersion":
		polARN := f.Get("PolicyArn")
		if IsAWSManagedPolicyARN(polARN) {
			writeIAMError(w, http.StatusForbidden, "AccessDenied", "Cannot modify AWS-managed policy: "+polARN)
			return true
		}
		if extractARNAccount(polARN) != accountID {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Policy not found: "+polARN)
			return true
		}
		if err := s.store.SetDefaultPolicyVersion(ctx, sid, polARN, f.Get("VersionId")); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<SetDefaultPolicyVersionResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "DeletePolicyVersion":
		polARN := f.Get("PolicyArn")
		if IsAWSManagedPolicyARN(polARN) {
			writeIAMError(w, http.StatusForbidden, "AccessDenied", "Cannot modify AWS-managed policy: "+polARN)
			return true
		}
		if extractARNAccount(polARN) != accountID {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Policy not found: "+polARN)
			return true
		}
		if err := s.store.DeletePolicyVersion(ctx, sid, polARN, f.Get("VersionId")); err != nil {
			code := "NoSuchEntity"
			status := http.StatusNotFound
			if strings.HasPrefix(err.Error(), "DeleteConflict") {
				code = "DeleteConflict"
				status = http.StatusConflict
			}
			writeIAMError(w, status, code, err.Error())
			return true
		}
		writeXML(w, http.StatusOK, `<DeletePolicyVersionResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "ListEntitiesForPolicy":
		polARN := f.Get("PolicyArn")
		if !canReferencePolicy(accountID, polARN) {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Policy not found: "+polARN)
			return true
		}
		users, groups, roles, _ := s.store.ListEntitiesForPolicy(ctx, sid, accountID, polARN)
		var uXML, gXML, rXML strings.Builder
		for _, u := range users {
			fmt.Fprintf(&uXML, `<member><UserName>%s</UserName><UserId>AIDA%s</UserId></member>`, xmlEscape(u.Name), stableID(u.ARN))
		}
		for _, g := range groups {
			fmt.Fprintf(&gXML, `<member><GroupName>%s</GroupName><GroupId>AGPA%s</GroupId></member>`, xmlEscape(g.Name), stableID(g.ARN))
		}
		for _, ro := range roles {
			fmt.Fprintf(&rXML, `<member><RoleName>%s</RoleName><RoleId>AROA%s</RoleId></member>`, xmlEscape(ro.Name), stableID(ro.ARN))
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<ListEntitiesForPolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><ListEntitiesForPolicyResult><PolicyGroups>%s</PolicyGroups><PolicyUsers>%s</PolicyUsers><PolicyRoles>%s</PolicyRoles><IsTruncated>false</IsTruncated></ListEntitiesForPolicyResult></ListEntitiesForPolicyResponse>`,
			gXML.String(), uXML.String(), rXML.String()))
		return true

	case "GetAccountSummary":
		summary := s.store.AccountSummary(ctx, sid, accountID)
		keys := make([]string, 0, len(summary))
		for k := range summary {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var entries strings.Builder
		for _, k := range keys {
			fmt.Fprintf(&entries, `<entry><key>%s</key><value>%d</value></entry>`, xmlEscape(k), summary[k])
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<GetAccountSummaryResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><GetAccountSummaryResult><SummaryMap>%s</SummaryMap></GetAccountSummaryResult></GetAccountSummaryResponse>`, entries.String()))
		return true

	case "GetAccountAuthorizationDetails":
		filters := memberList(f, "Filter")
		wantUser, wantRole, wantGroup, wantLocalPol, wantAWSPol := false, false, false, false, false
		if len(filters) == 0 {
			wantUser, wantRole, wantGroup, wantLocalPol = true, true, true, true
		} else {
			for _, fl := range filters {
				switch strings.TrimSpace(fl) {
				case "User":
					wantUser = true
				case "Role":
					wantRole = true
				case "Group":
					wantGroup = true
				case "LocalManagedPolicy":
					wantLocalPol = true
				case "AWSManagedPolicy":
					wantAWSPol = true
				default:
					writeIAMError(w, http.StatusBadRequest, "ValidationError", "Invalid Filter value: "+fl)
					return true
				}
			}
		}

		now := time.Now().UTC().Format(time.RFC3339)
		formatAttached := func(arns []string) string {
			if len(arns) == 0 {
				return "<AttachedManagedPolicies/>"
			}
			var b strings.Builder
			b.WriteString("<AttachedManagedPolicies>")
			for _, pa := range arns {
				pn := pa
				if idx := strings.LastIndex(pa, "/"); idx >= 0 {
					pn = pa[idx+1:]
				}
				fmt.Fprintf(&b, `<member><PolicyName>%s</PolicyName><PolicyArn>%s</PolicyArn></member>`, xmlEscape(pn), xmlEscape(pa))
			}
			b.WriteString("</AttachedManagedPolicies>")
			return b.String()
		}
		formatInline := func(tag string, pols map[string]PolicyDoc) string {
			if len(pols) == 0 {
				return "<" + tag + "/>"
			}
			names := make([]string, 0, len(pols))
			for n := range pols {
				names = append(names, n)
			}
			sort.Strings(names)
			var b strings.Builder
			b.WriteString("<" + tag + ">")
			for _, n := range names {
				raw, _ := json.Marshal(pols[n])
				fmt.Fprintf(&b, `<member><PolicyName>%s</PolicyName><PolicyDocument>%s</PolicyDocument></member>`,
					xmlEscape(n), xmlEscape(url.QueryEscape(string(raw))))
			}
			b.WriteString("</" + tag + ">")
			return b.String()
		}
		formatBoundary := func(pb string) string {
			if pb == "" {
				return ""
			}
			return fmt.Sprintf(`<PermissionsBoundary><PermissionsBoundaryType>Policy</PermissionsBoundaryType><PermissionsBoundaryArn>%s</PermissionsBoundaryArn></PermissionsBoundary>`, xmlEscape(pb))
		}
		formatGroupList := func(groups []string) string {
			if len(groups) == 0 {
				return "<GroupList/>"
			}
			var b strings.Builder
			b.WriteString("<GroupList>")
			for _, g := range groups {
				gn := g
				if idx := strings.LastIndex(g, "/"); idx >= 0 {
					gn = g[idx+1:]
				}
				fmt.Fprintf(&b, `<member>%s</member>`, xmlEscape(gn))
			}
			b.WriteString("</GroupList>")
			return b.String()
		}
		formatAccessKeys := func(keys []AccessKeyMeta) string {
			if len(keys) == 0 {
				return "<AccessKeyMetadata/>"
			}
			var b strings.Builder
			b.WriteString("<AccessKeyMetadata>")
			for _, k := range keys {
				fmt.Fprintf(&b, `<member><AccessKeyId>%s</AccessKeyId><Status>%s</Status><CreateDate>%s</CreateDate></member>`,
					xmlEscape(k.AccessKeyID), xmlEscape(k.Status), xmlEscape(k.CreatedAt))
			}
			b.WriteString("</AccessKeyMetadata>")
			return b.String()
		}

		var uXML, gXML, rXML, pXML strings.Builder
		if wantUser {
			users, _ := s.store.ListPrincipalsByAccount(ctx, sid, accountID, "user")
			for _, u := range users {
				fmt.Fprintf(&uXML, `<member><Path>/</Path><UserName>%s</UserName><UserId>AIDA%s</UserId><Arn>%s</Arn><CreateDate>%s</CreateDate>%s%s%s%s%s%s</member>`,
					xmlEscape(u.Name), stableID(u.ARN), xmlEscape(u.ARN), now,
					formatGroupList(u.Groups),
					formatInline("UserPolicyList", u.InlinePolicies),
					formatAttached(u.AttachedPolicies),
					formatBoundary(u.PermissionsBoundary),
					formatAccessKeys(u.AccessKeys),
					formatIAMTags(u.Tags))
			}
		}
		if wantGroup {
			groups, _ := s.store.ListPrincipalsByAccount(ctx, sid, accountID, "group")
			for _, g := range groups {
				fmt.Fprintf(&gXML, `<member><Path>/</Path><GroupName>%s</GroupName><GroupId>AGPA%s</GroupId><Arn>%s</Arn><CreateDate>%s</CreateDate>%s%s</member>`,
					xmlEscape(g.Name), stableID(g.ARN), xmlEscape(g.ARN), now,
					formatInline("GroupPolicyList", g.InlinePolicies),
					formatAttached(g.AttachedPolicies))
			}
		}
		if wantRole {
			roles, _ := s.store.ListPrincipalsByAccount(ctx, sid, accountID, "role")
			for _, ro := range roles {
				trustXML := ""
				if ro.TrustPolicy != nil {
					raw, _ := json.Marshal(ro.TrustPolicy)
					trustXML = fmt.Sprintf(`<AssumeRolePolicyDocument>%s</AssumeRolePolicyDocument>`, xmlEscape(url.QueryEscape(string(raw))))
				}
				fmt.Fprintf(&rXML, `<member><Path>/</Path><RoleName>%s</RoleName><RoleId>AROA%s</RoleId><Arn>%s</Arn><CreateDate>%s</CreateDate>%s%s%s%s%s</member>`,
					xmlEscape(ro.Name), stableID(ro.ARN), xmlEscape(ro.ARN), now,
					trustXML,
					formatInline("RolePolicyList", ro.InlinePolicies),
					formatAttached(ro.AttachedPolicies),
					formatBoundary(ro.PermissionsBoundary),
					formatIAMTags(ro.Tags))
			}
		}
		if wantLocalPol || wantAWSPol {
			var pols []ManagedPolicy
			if wantLocalPol {
				local, _ := s.store.ListPoliciesByAccount(ctx, sid, accountID)
				pols = append(pols, local...)
			}
			if wantAWSPol {
				pols = append(pols, ListAWSManagedPolicies()...)
			}
			attCounts := s.policyAttachmentCounts(ctx, sid, accountID)
			for _, pol := range pols {
				vers, _ := s.store.ListPolicyVersions(ctx, sid, pol.ARN)
				defVer := "v1"
				var verXML strings.Builder
				if len(vers) > 0 {
					for _, v := range vers {
						if v.IsDefault {
							defVer = v.VersionID
						}
						raw, _ := json.Marshal(v.Document)
						fmt.Fprintf(&verXML, `<member><Document>%s</Document><VersionId>%s</VersionId><IsDefaultVersion>%t</IsDefaultVersion><CreateDate>%s</CreateDate></member>`,
							xmlEscape(url.QueryEscape(string(raw))), xmlEscape(v.VersionID), v.IsDefault, xmlEscape(v.CreatedAt))
					}
				} else {
					raw, _ := json.Marshal(pol.Document)
					fmt.Fprintf(&verXML, `<member><Document>%s</Document><VersionId>v1</VersionId><IsDefaultVersion>true</IsDefaultVersion><CreateDate>%s</CreateDate></member>`,
						xmlEscape(url.QueryEscape(string(raw))), now)
				}
				polPath := AWSManagedPolicyPath(pol.ARN)
				fmt.Fprintf(&pXML, `<member><PolicyName>%s</PolicyName><PolicyId>ANPA%s</PolicyId><Arn>%s</Arn><Path>%s</Path><DefaultVersionId>%s</DefaultVersionId><AttachmentCount>%d</AttachmentCount><IsAttachable>true</IsAttachable><CreateDate>%s</CreateDate><UpdateDate>%s</UpdateDate><PolicyVersionList>%s</PolicyVersionList></member>`,
					xmlEscape(pol.Name), stableID(pol.ARN), xmlEscape(pol.ARN), xmlEscape(polPath), xmlEscape(defVer), attCounts[pol.ARN], now, now, verXML.String())
			}
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<GetAccountAuthorizationDetailsResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><GetAccountAuthorizationDetailsResult><UserDetailList>%s</UserDetailList><GroupDetailList>%s</GroupDetailList><RoleDetailList>%s</RoleDetailList><Policies>%s</Policies><IsTruncated>false</IsTruncated></GetAccountAuthorizationDetailsResult></GetAccountAuthorizationDetailsResponse>`,
			uXML.String(), gXML.String(), rXML.String(), pXML.String()))
		return true

	case "CreateOpenIDConnectProvider":
		rawURL := f.Get("Url")
		clientIDs := memberList(f, "ClientIDList")
		thumbprints := memberList(f, "ThumbprintList")
		arn, err := s.store.CreateOIDCProvider(ctx, sid, accountID, rawURL, clientIDs, thumbprints)
		if err != nil {
			code := "InvalidInput"
			status := http.StatusBadRequest
			if strings.HasPrefix(err.Error(), "EntityAlreadyExists") {
				code = "EntityAlreadyExists"
				status = http.StatusConflict
			}
			writeIAMError(w, status, code, err.Error())
			return true
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<CreateOpenIDConnectProviderResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><CreateOpenIDConnectProviderResult><OpenIDConnectProviderArn>%s</OpenIDConnectProviderArn></CreateOpenIDConnectProviderResult></CreateOpenIDConnectProviderResponse>`, xmlEscape(arn)))
		return true

	case "ListOpenIDConnectProviders":
		oidcs, _ := s.store.ListPrincipalsByAccount(ctx, sid, accountID, "oidc-provider")
		var items strings.Builder
		for _, o := range oidcs {
			fmt.Fprintf(&items, `<member><Arn>%s</Arn></member>`, xmlEscape(o.ARN))
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<ListOpenIDConnectProvidersResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><ListOpenIDConnectProvidersResult><OpenIDConnectProviderList>%s</OpenIDConnectProviderList></ListOpenIDConnectProvidersResult></ListOpenIDConnectProvidersResponse>`, items.String()))
		return true

	case "GetOpenIDConnectProvider":
		arn := f.Get("OpenIDConnectProviderArn")
		if extractARNAccount(arn) != accountID {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "OIDC provider not found: "+arn)
			return true
		}
		p, _ := s.store.GetPrincipal(ctx, sid, arn)
		if p == nil || p.OIDC == nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "OIDC provider not found: "+arn)
			return true
		}
		var cids, tps strings.Builder
		for _, c := range p.OIDC.ClientIDList {
			fmt.Fprintf(&cids, `<member>%s</member>`, xmlEscape(c))
		}
		for _, t := range p.OIDC.ThumbprintList {
			fmt.Fprintf(&tps, `<member>%s</member>`, xmlEscape(t))
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<GetOpenIDConnectProviderResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><GetOpenIDConnectProviderResult><Url>%s</Url><ClientIDList>%s</ClientIDList><ThumbprintList>%s</ThumbprintList><CreateDate>%s</CreateDate></GetOpenIDConnectProviderResult></GetOpenIDConnectProviderResponse>`,
			xmlEscape(p.OIDC.URL), cids.String(), tps.String(), xmlEscape(p.OIDC.CreatedAt)))
		return true

	case "DeleteOpenIDConnectProvider":
		arn := f.Get("OpenIDConnectProviderArn")
		if extractARNAccount(arn) != accountID || !strings.Contains(arn, ":oidc-provider/") {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "OIDC provider not found: "+arn)
			return true
		}
		p, _ := s.store.GetPrincipal(ctx, sid, arn)
		if p == nil || p.Kind != "oidc-provider" {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "OIDC provider not found: "+arn)
			return true
		}
		_ = s.store.DeletePrincipal(ctx, sid, arn)
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<DeleteOpenIDConnectProviderResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true
	}
	return s.serveAccountExtras(w, r, sid, accountID, action)
}
