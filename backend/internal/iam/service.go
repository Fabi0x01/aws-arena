package iam

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

type Service struct {
	store       *Store
	eval        *Evaluator
	onNewKey    func(ctx context.Context, sessionID, accountID, principalARN, accessKeyID, secretAccessKey string)
	onKeyStatus func(ctx context.Context, sessionID, accessKeyID string, active bool)
	onKeyDelete func(ctx context.Context, sessionID, accessKeyID string)
}

func NewService(store *Store, eval *Evaluator) *Service {
	return &Service{store: store, eval: eval}
}

func (s *Service) SetAccessKeyHook(fn func(ctx context.Context, sessionID, accountID, principalARN, accessKeyID, secretAccessKey string)) {
	s.onNewKey = fn
}

func (s *Service) SetAccessKeyStatusHook(fn func(ctx context.Context, sessionID, accessKeyID string, active bool)) {
	s.onKeyStatus = fn
}

func (s *Service) SetAccessKeyDeleteHook(fn func(ctx context.Context, sessionID, accessKeyID string)) {
	s.onKeyDelete = fn
}

func writeXML(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "text/xml")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(xml.Header + body))
}

func writeIAMError(w http.ResponseWriter, status int, code, msg string) {
	writeXML(w, status, fmt.Sprintf(
		`<ErrorResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><Error><Type>Sender</Type><Code>%s</Code><Message>%s</Message></Error><RequestId>req-iam</RequestId></ErrorResponse>`,
		xmlEscape(code), xmlEscape(msg),
	))
}

func xmlEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func memberList(vals url.Values, prefix string) []string {
	var out []string
	for i := 1; i <= 200; i++ {
		v := vals.Get(fmt.Sprintf("%s.member.%d", prefix, i))
		if v == "" {
			break
		}
		out = append(out, v)
	}
	return out
}

func randToken(prefix string, n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand failed: " + err.Error())
	}
	return prefix + strings.ToUpper(hex.EncodeToString(b))
}

// ValidatePolicyDoc enforces strict AWS IAM policy document validation:
// at least one statement, case-sensitive Effect ("Allow" or "Deny"),
// and a non-empty Action or NotAction.
func ValidatePolicyDoc(doc PolicyDoc) error {
	if len(doc.Statement) == 0 {
		return fmt.Errorf("policy document must contain at least one statement")
	}
	for i, st := range doc.Statement {
		if st.Effect != "Allow" && st.Effect != "Deny" {
			return fmt.Errorf("statement %d has invalid Effect %q (must be \"Allow\" or \"Deny\")", i+1, st.Effect)
		}
		if len(st.Action) == 0 && len(st.NotAction) == 0 {
			return fmt.Errorf("statement %d must specify Action or NotAction", i+1)
		}
	}
	return nil
}

// ServeQuery handles IAM Query/XML requests. Takes primitives to avoid an import cycle with sts.
func (s *Service) ServeQuery(w http.ResponseWriter, r *http.Request, accountID, principalARN string) bool {
	if err := r.ParseForm(); err != nil {
		return false
	}
	action := r.Form.Get("Action")
	if action == "" {
		return false
	}
	sid := r.Header.Get("X-Arena-Session")
	ctx := r.Context()

	switch action {
	case "CreateUser":
		name := r.Form.Get("UserName")
		arn, err := s.store.CreateUser(ctx, sid, accountID, name)
		if err != nil {
			writeIAMError(w, http.StatusInternalServerError, "ServiceFailure", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, fmt.Sprintf(`<CreateUserResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><CreateUserResult><User><UserName>%s</UserName><Arn>%s</Arn><UserId>%s</UserId><Path>/</Path></User></CreateUserResult></CreateUserResponse>`, xmlEscape(name), xmlEscape(arn), randToken("AIDA", 8)))
		return true

	case "DeleteUser":
		arn := fmt.Sprintf("arn:aws:iam::%s:user/%s", accountID, r.Form.Get("UserName"))
		if u, _ := s.store.GetPrincipal(ctx, sid, arn); u != nil && s.onKeyDelete != nil {
			for _, k := range u.AccessKeys {
				s.onKeyDelete(ctx, sid, k.AccessKeyID)
			}
		}
		_ = s.store.DeletePrincipal(ctx, sid, arn)
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<DeleteUserResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "GetUser":
		name := r.Form.Get("UserName")
		if name == "" {
			if idx := strings.LastIndex(principalARN, ":user/"); idx >= 0 {
				name = principalARN[idx+len(":user/"):]
			}
		}
		arn := fmt.Sprintf("arn:aws:iam::%s:user/%s", accountID, name)
		p, _ := s.store.GetPrincipal(ctx, sid, arn)
		if p == nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "User not found")
			return true
		}
		now := time.Now().UTC().Format(time.RFC3339)
		writeXML(w, http.StatusOK, fmt.Sprintf(`<GetUserResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><GetUserResult><User><UserName>%s</UserName><Arn>%s</Arn><UserId>AIDA%s</UserId><Path>/</Path><CreateDate>%s</CreateDate><Tags/></User></GetUserResult></GetUserResponse>`, xmlEscape(p.Name), xmlEscape(p.ARN), stableID(p.ARN), now))
		return true

	case "ListUserPolicies":
		arn := fmt.Sprintf("arn:aws:iam::%s:user/%s", accountID, r.Form.Get("UserName"))
		p, _ := s.store.GetPrincipal(ctx, sid, arn)
		if p == nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "User not found")
			return true
		}
		var items strings.Builder
		names := make([]string, 0, len(p.InlinePolicies))
		for k := range p.InlinePolicies {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			fmt.Fprintf(&items, `<member>%s</member>`, xmlEscape(k))
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<ListUserPoliciesResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><ListUserPoliciesResult><PolicyNames>%s</PolicyNames><IsTruncated>false</IsTruncated></ListUserPoliciesResult></ListUserPoliciesResponse>`, items.String()))
		return true

	case "ListAttachedUserPolicies":
		arn := fmt.Sprintf("arn:aws:iam::%s:user/%s", accountID, r.Form.Get("UserName"))
		p, _ := s.store.GetPrincipal(ctx, sid, arn)
		if p == nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "User not found")
			return true
		}
		var items strings.Builder
		for _, polARN := range p.AttachedPolicies {
			polName := polARN
			if idx := strings.LastIndex(polARN, "/"); idx >= 0 {
				polName = polARN[idx+1:]
			}
			fmt.Fprintf(&items, `<member><PolicyName>%s</PolicyName><PolicyArn>%s</PolicyArn></member>`, xmlEscape(polName), xmlEscape(polARN))
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<ListAttachedUserPoliciesResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><ListAttachedUserPoliciesResult><AttachedPolicies>%s</AttachedPolicies><IsTruncated>false</IsTruncated></ListAttachedUserPoliciesResult></ListAttachedUserPoliciesResponse>`, items.String()))
		return true

	case "ListGroupsForUser":
		arn := fmt.Sprintf("arn:aws:iam::%s:user/%s", accountID, r.Form.Get("UserName"))
		p, _ := s.store.GetPrincipal(ctx, sid, arn)
		if p == nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "User not found")
			return true
		}
		var items strings.Builder
		for _, gARN := range p.Groups {
			gName := gARN
			if idx := strings.LastIndex(gARN, "/"); idx >= 0 {
				gName = gARN[idx+1:]
			}
			fmt.Fprintf(&items, `<member><GroupName>%s</GroupName><Arn>%s</Arn><Path>/</Path><GroupId>AGPA%s</GroupId><CreateDate>%s</CreateDate></member>`, xmlEscape(gName), xmlEscape(gARN), stableID(gARN), time.Now().UTC().Format(time.RFC3339))
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<ListGroupsForUserResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><ListGroupsForUserResult><Groups>%s</Groups><IsTruncated>false</IsTruncated></ListGroupsForUserResult></ListGroupsForUserResponse>`, items.String()))
		return true

	case "ListUsers":
		users, _ := s.store.ListPrincipalsByAccount(ctx, sid, accountID, "user")
		var items strings.Builder
		for _, u := range users {
			fmt.Fprintf(&items, `<member><UserName>%s</UserName><Arn>%s</Arn><Path>/</Path></member>`, xmlEscape(u.Name), xmlEscape(u.ARN))
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<ListUsersResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><ListUsersResult><Users>%s</Users><IsTruncated>false</IsTruncated></ListUsersResult></ListUsersResponse>`, items.String()))
		return true

	case "CreateGroup":
		name := r.Form.Get("GroupName")
		arn, err := s.store.CreateGroup(ctx, sid, accountID, name)
		if err != nil {
			writeIAMError(w, http.StatusInternalServerError, "ServiceFailure", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, fmt.Sprintf(`<CreateGroupResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><CreateGroupResult><Group><GroupName>%s</GroupName><Arn>%s</Arn><Path>/</Path></Group></CreateGroupResult></CreateGroupResponse>`, xmlEscape(name), xmlEscape(arn)))
		return true

	case "AddUserToGroup":
		uARN := fmt.Sprintf("arn:aws:iam::%s:user/%s", accountID, r.Form.Get("UserName"))
		gARN := fmt.Sprintf("arn:aws:iam::%s:group/%s", accountID, r.Form.Get("GroupName"))
		if err := s.store.AddUserToGroup(ctx, sid, uARN, gARN); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<AddUserToGroupResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "RemoveUserFromGroup":
		uARN := fmt.Sprintf("arn:aws:iam::%s:user/%s", accountID, r.Form.Get("UserName"))
		gARN := fmt.Sprintf("arn:aws:iam::%s:group/%s", accountID, r.Form.Get("GroupName"))
		if err := s.store.RemoveUserFromGroup(ctx, sid, uARN, gARN); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<RemoveUserFromGroupResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "DeleteGroup":
		gARN := fmt.Sprintf("arn:aws:iam::%s:group/%s", accountID, r.Form.Get("GroupName"))
		_ = s.store.DeletePrincipal(ctx, sid, gARN)
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<DeleteGroupResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "CreateRole":
		name := r.Form.Get("RoleName")
		var trust PolicyDoc
		if raw := r.Form.Get("AssumeRolePolicyDocument"); raw != "" {
			if err := json.Unmarshal([]byte(raw), &trust); err != nil {
				writeIAMError(w, http.StatusBadRequest, "MalformedPolicyDocument", err.Error())
				return true
			}
			if err := ValidatePolicyDoc(trust); err != nil {
				writeIAMError(w, http.StatusBadRequest, "MalformedPolicyDocument", err.Error())
				return true
			}
		}
		arn, err := s.store.CreateRole(ctx, sid, accountID, name, trust)
		if err != nil {
			writeIAMError(w, http.StatusInternalServerError, "ServiceFailure", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		trustJSON, _ := json.Marshal(trust)
		writeXML(w, http.StatusOK, fmt.Sprintf(`<CreateRoleResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><CreateRoleResult><Role><RoleName>%s</RoleName><Arn>%s</Arn><RoleId>%s</RoleId><Path>/</Path><AssumeRolePolicyDocument>%s</AssumeRolePolicyDocument></Role></CreateRoleResult></CreateRoleResponse>`, xmlEscape(name), xmlEscape(arn), randToken("AROA", 8), xmlEscape(url.QueryEscape(string(trustJSON)))))
		return true

	case "GetRole":
		arn := s.store.ResolveRoleARN(ctx, sid, accountID, r.Form.Get("RoleName"))
		p, _ := s.store.GetPrincipal(ctx, sid, arn)
		if p == nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Role not found")
			return true
		}
		trustJSON, _ := json.Marshal(p.TrustPolicy)
		now := time.Now().UTC().Format(time.RFC3339)
		writeXML(w, http.StatusOK, fmt.Sprintf(`<GetRoleResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><GetRoleResult><Role><RoleName>%s</RoleName><Arn>%s</Arn><RoleId>AROA%s</RoleId><Path>/</Path><CreateDate>%s</CreateDate><MaxSessionDuration>3600</MaxSessionDuration><AssumeRolePolicyDocument>%s</AssumeRolePolicyDocument>%s</Role></GetRoleResult></GetRoleResponse>`, xmlEscape(p.Name), xmlEscape(p.ARN), stableID(p.ARN), now, xmlEscape(url.QueryEscape(string(trustJSON))), formatIAMTags(p.Tags)))
		return true

	case "ListRolePolicies":
		arn := s.store.ResolveRoleARN(ctx, sid, accountID, r.Form.Get("RoleName"))
		p, _ := s.store.GetPrincipal(ctx, sid, arn)
		if p == nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Role not found")
			return true
		}
		names := make([]string, 0, len(p.InlinePolicies))
		for k := range p.InlinePolicies {
			names = append(names, k)
		}
		sort.Strings(names)
		var items strings.Builder
		for _, k := range names {
			fmt.Fprintf(&items, `<member>%s</member>`, xmlEscape(k))
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<ListRolePoliciesResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><ListRolePoliciesResult><PolicyNames>%s</PolicyNames><IsTruncated>false</IsTruncated></ListRolePoliciesResult></ListRolePoliciesResponse>`, items.String()))
		return true

	case "GetRolePolicy":
		rName := r.Form.Get("RoleName")
		pName := r.Form.Get("PolicyName")
		arn := s.store.ResolveRoleARN(ctx, sid, accountID, rName)
		p, _ := s.store.GetPrincipal(ctx, sid, arn)
		if p == nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Role not found")
			return true
		}
		doc, ok := p.InlinePolicies[pName]
		if !ok {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Inline policy not found")
			return true
		}
		docJSON, _ := json.Marshal(doc)
		writeXML(w, http.StatusOK, fmt.Sprintf(`<GetRolePolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><GetRolePolicyResult><RoleName>%s</RoleName><PolicyName>%s</PolicyName><PolicyDocument>%s</PolicyDocument></GetRolePolicyResult></GetRolePolicyResponse>`, xmlEscape(rName), xmlEscape(pName), xmlEscape(url.QueryEscape(string(docJSON)))))
		return true

	case "ListAttachedRolePolicies":
		arn := s.store.ResolveRoleARN(ctx, sid, accountID, r.Form.Get("RoleName"))
		p, _ := s.store.GetPrincipal(ctx, sid, arn)
		if p == nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Role not found")
			return true
		}
		var items strings.Builder
		for _, polARN := range p.AttachedPolicies {
			polName := polARN
			if idx := strings.LastIndex(polARN, "/"); idx >= 0 {
				polName = polARN[idx+1:]
			}
			fmt.Fprintf(&items, `<member><PolicyName>%s</PolicyName><PolicyArn>%s</PolicyArn></member>`, xmlEscape(polName), xmlEscape(polARN))
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<ListAttachedRolePoliciesResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><ListAttachedRolePoliciesResult><AttachedPolicies>%s</AttachedPolicies><IsTruncated>false</IsTruncated></ListAttachedRolePoliciesResult></ListAttachedRolePoliciesResponse>`, items.String()))
		return true

	case "ListRoleTags":
		rARN := s.store.ResolveRoleARN(ctx, sid, accountID, r.Form.Get("RoleName"))
		p, _ := s.store.GetPrincipal(ctx, sid, rARN)
		if p == nil || p.AccountID != accountID {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Role not found")
			return true
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<ListRoleTagsResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><ListRoleTagsResult>%s<IsTruncated>false</IsTruncated></ListRoleTagsResult></ListRoleTagsResponse>`, formatIAMTags(p.Tags)))
		return true

	case "ListInstanceProfilesForRole":
		roleName := r.Form.Get("RoleName")
		rARN := s.store.ResolveRoleARN(ctx, sid, accountID, roleName)
		roleP, _ := s.store.GetPrincipal(ctx, sid, rARN)
		if roleP == nil || roleP.AccountID != accountID {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Role not found")
			return true
		}
		profs, _ := s.store.ListPrincipalsByAccount(ctx, sid, accountID, "instance-profile")
		var items strings.Builder
		now := time.Now().UTC().Format(time.RFC3339)
		for _, ip := range profs {
			matched := false
			for _, roleRef := range ip.Roles {
				if roleRef == rARN {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
			rolesXML := fmt.Sprintf(`<Roles><member><RoleName>%s</RoleName><Arn>%s</Arn><Path>/</Path><RoleId>AROA%s</RoleId><CreateDate>%s</CreateDate></member></Roles>`,
				xmlEscape(roleP.Name), xmlEscape(roleP.ARN), stableID(roleP.ARN), now)
			fmt.Fprintf(&items, `<member><InstanceProfileName>%s</InstanceProfileName><Arn>%s</Arn><InstanceProfileId>AIPA%s</InstanceProfileId><Path>/</Path><CreateDate>%s</CreateDate>%s</member>`, xmlEscape(ip.Name), xmlEscape(ip.ARN), stableID(ip.ARN), now, rolesXML)
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<ListInstanceProfilesForRoleResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><ListInstanceProfilesForRoleResult><InstanceProfiles>%s</InstanceProfiles><IsTruncated>false</IsTruncated></ListInstanceProfilesForRoleResult></ListInstanceProfilesForRoleResponse>`, items.String()))
		return true

	case "DeleteRole":
		arn := s.store.ResolveRoleARN(ctx, sid, accountID, r.Form.Get("RoleName"))
		_ = s.store.DeletePrincipal(ctx, sid, arn)
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<DeleteRoleResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "ListRoles":
		roles, _ := s.store.ListPrincipalsByAccount(ctx, sid, accountID, "role")
		var items strings.Builder
		for _, p := range roles {
			trustJSON, _ := json.Marshal(p.TrustPolicy)
			fmt.Fprintf(&items, `<member><RoleName>%s</RoleName><Arn>%s</Arn><Path>/</Path><AssumeRolePolicyDocument>%s</AssumeRolePolicyDocument></member>`, xmlEscape(p.Name), xmlEscape(p.ARN), xmlEscape(url.QueryEscape(string(trustJSON))))
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<ListRolesResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><ListRolesResult><Roles>%s</Roles><IsTruncated>false</IsTruncated></ListRolesResult></ListRolesResponse>`, items.String()))
		return true

	case "UpdateAssumeRolePolicy":
		arn := s.store.ResolveRoleARN(ctx, sid, accountID, r.Form.Get("RoleName"))
		var trust PolicyDoc
		if err := json.Unmarshal([]byte(r.Form.Get("PolicyDocument")), &trust); err != nil {
			writeIAMError(w, http.StatusBadRequest, "MalformedPolicyDocument", err.Error())
			return true
		}
		if err := ValidatePolicyDoc(trust); err != nil {
			writeIAMError(w, http.StatusBadRequest, "MalformedPolicyDocument", err.Error())
			return true
		}
		if err := s.store.UpdateTrustPolicy(ctx, sid, arn, trust); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<UpdateAssumeRolePolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "CreatePolicy":
		name := r.Form.Get("PolicyName")
		var doc PolicyDoc
		if err := json.Unmarshal([]byte(r.Form.Get("PolicyDocument")), &doc); err != nil {
			writeIAMError(w, http.StatusBadRequest, "MalformedPolicyDocument", err.Error())
			return true
		}
		if err := ValidatePolicyDoc(doc); err != nil {
			writeIAMError(w, http.StatusBadRequest, "MalformedPolicyDocument", err.Error())
			return true
		}
		arn, err := s.store.CreatePolicy(ctx, sid, accountID, name, doc)
		if err != nil {
			writeIAMError(w, http.StatusInternalServerError, "ServiceFailure", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, fmt.Sprintf(`<CreatePolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><CreatePolicyResult><Policy><PolicyName>%s</PolicyName><Arn>%s</Arn><DefaultVersionId>v1</DefaultVersionId></Policy></CreatePolicyResult></CreatePolicyResponse>`, xmlEscape(name), xmlEscape(arn)))
		return true

	case "GetPolicy":
		polARN := r.Form.Get("PolicyArn")
		pol, _ := s.store.GetPolicy(ctx, sid, polARN)
		if pol == nil || !canReferencePolicy(accountID, pol.ARN) {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Policy not found")
			return true
		}
		defVer := "v1"
		if vers, _ := s.store.ListPolicyVersions(ctx, sid, polARN); len(vers) > 0 {
			for _, v := range vers {
				if v.IsDefault {
					defVer = v.VersionID
					break
				}
			}
		}
		attCount := s.countPolicyAttachments(ctx, sid, accountID, pol.ARN)
		now := time.Now().UTC().Format(time.RFC3339)
		polPath := AWSManagedPolicyPath(pol.ARN)
		writeXML(w, http.StatusOK, fmt.Sprintf(`<GetPolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><GetPolicyResult><Policy><PolicyName>%s</PolicyName><PolicyId>ANPA%s</PolicyId><Arn>%s</Arn><Path>%s</Path><DefaultVersionId>%s</DefaultVersionId><AttachmentCount>%d</AttachmentCount><IsAttachable>true</IsAttachable><CreateDate>%s</CreateDate><UpdateDate>%s</UpdateDate><Tags/></Policy></GetPolicyResult></GetPolicyResponse>`, xmlEscape(pol.Name), stableID(pol.ARN), xmlEscape(pol.ARN), xmlEscape(polPath), defVer, attCount, now, now))
		return true

	case "GetPolicyVersion":
		polARN := r.Form.Get("PolicyArn")
		verID := r.Form.Get("VersionId")
		pol, _ := s.store.GetPolicy(ctx, sid, polARN)
		if pol == nil || !canReferencePolicy(accountID, pol.ARN) {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Policy not found")
			return true
		}
		if verID == "" {
			verID = "v1"
		}
		pv, _ := s.store.GetPolicyVersion(ctx, sid, polARN, verID)
		if pv == nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Policy version not found: "+verID)
			return true
		}
		docJSON, _ := json.Marshal(pv.Document)
		writeXML(w, http.StatusOK, fmt.Sprintf(`<GetPolicyVersionResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><GetPolicyVersionResult><PolicyVersion><Document>%s</Document><VersionId>%s</VersionId><IsDefaultVersion>%t</IsDefaultVersion><CreateDate>%s</CreateDate></PolicyVersion></GetPolicyVersionResult></GetPolicyVersionResponse>`, xmlEscape(url.QueryEscape(string(docJSON))), pv.VersionID, pv.IsDefault, pv.CreatedAt))
		return true

	case "ListPolicies":
		scope := r.Form.Get("Scope")
		if scope == "" {
			scope = "All"
		}
		if scope != "All" && scope != "AWS" && scope != "Local" {
			writeIAMError(w, http.StatusBadRequest, "ValidationError", "Invalid Scope: "+scope)
			return true
		}
		var pols []ManagedPolicy
		if scope == "All" || scope == "Local" {
			local, _ := s.store.ListPoliciesByAccount(ctx, sid, accountID)
			pols = append(pols, local...)
		}
		if scope == "All" || scope == "AWS" {
			pols = append(pols, ListAWSManagedPolicies()...)
		}
		attCounts := s.policyAttachmentCounts(ctx, sid, accountID)
		now := time.Now().UTC().Format(time.RFC3339)
		var items strings.Builder
		for _, pol := range pols {
			defVer := "v1"
			if !IsAWSManagedPolicyARN(pol.ARN) {
				if vers, _ := s.store.ListPolicyVersions(ctx, sid, pol.ARN); len(vers) > 0 {
					for _, v := range vers {
						if v.IsDefault {
							defVer = v.VersionID
							break
						}
					}
				}
			}
			polPath := AWSManagedPolicyPath(pol.ARN)
			fmt.Fprintf(&items, `<member><PolicyName>%s</PolicyName><PolicyId>ANPA%s</PolicyId><Arn>%s</Arn><Path>%s</Path><DefaultVersionId>%s</DefaultVersionId><AttachmentCount>%d</AttachmentCount><IsAttachable>true</IsAttachable><CreateDate>%s</CreateDate><UpdateDate>%s</UpdateDate></member>`, xmlEscape(pol.Name), stableID(pol.ARN), xmlEscape(pol.ARN), xmlEscape(polPath), defVer, attCounts[pol.ARN], now, now)
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<ListPoliciesResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><ListPoliciesResult><Policies>%s</Policies><IsTruncated>false</IsTruncated></ListPoliciesResult></ListPoliciesResponse>`, items.String()))
		return true

	case "ListPolicyVersions":
		polARN := r.Form.Get("PolicyArn")
		pol, _ := s.store.GetPolicy(ctx, sid, polARN)
		if pol == nil || !canReferencePolicy(accountID, pol.ARN) {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Policy not found")
			return true
		}
		vers, _ := s.store.ListPolicyVersions(ctx, sid, polARN)
		var items strings.Builder
		for _, v := range vers {
			fmt.Fprintf(&items, `<member><VersionId>%s</VersionId><IsDefaultVersion>%t</IsDefaultVersion><CreateDate>%s</CreateDate></member>`, v.VersionID, v.IsDefault, v.CreatedAt)
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<ListPolicyVersionsResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><ListPolicyVersionsResult><Versions>%s</Versions><IsTruncated>false</IsTruncated></ListPolicyVersionsResult></ListPolicyVersionsResponse>`, items.String()))
		return true

	case "DeletePolicy":
		polARN := r.Form.Get("PolicyArn")
		if IsAWSManagedPolicyARN(polARN) {
			writeIAMError(w, http.StatusForbidden, "AccessDenied", "Cannot delete AWS-managed policy: "+polARN)
			return true
		}
		if err := s.store.DeletePolicy(ctx, sid, accountID, polARN); err != nil {
			if strings.HasPrefix(err.Error(), "DeleteConflict:") {
				writeIAMError(w, http.StatusConflict, "DeleteConflict", strings.TrimPrefix(err.Error(), "DeleteConflict: "))
				return true
			}
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.store.deletePolicyVersions(ctx, sid, polARN)
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<DeletePolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "AttachUserPolicy":
		uARN := fmt.Sprintf("arn:aws:iam::%s:user/%s", accountID, r.Form.Get("UserName"))
		polARN := r.Form.Get("PolicyArn")
		if !canReferencePolicy(accountID, polARN) {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Policy not found: "+polARN)
			return true
		}
		if pol, _ := s.store.GetPolicy(ctx, sid, polARN); pol == nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Policy not found: "+polARN)
			return true
		}
		if err := s.store.AttachManagedPolicy(ctx, sid, uARN, polARN); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<AttachUserPolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "DetachUserPolicy":
		uARN := fmt.Sprintf("arn:aws:iam::%s:user/%s", accountID, r.Form.Get("UserName"))
		if err := s.store.DetachManagedPolicy(ctx, sid, uARN, r.Form.Get("PolicyArn")); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<DetachUserPolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "AttachRolePolicy":
		rARN := s.store.ResolveRoleARN(ctx, sid, accountID, r.Form.Get("RoleName"))
		polARN := r.Form.Get("PolicyArn")
		if !canReferencePolicy(accountID, polARN) {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Policy not found: "+polARN)
			return true
		}
		if pol, _ := s.store.GetPolicy(ctx, sid, polARN); pol == nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Policy not found: "+polARN)
			return true
		}
		if err := s.store.AttachManagedPolicy(ctx, sid, rARN, polARN); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<AttachRolePolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "DetachRolePolicy":
		rARN := s.store.ResolveRoleARN(ctx, sid, accountID, r.Form.Get("RoleName"))
		if err := s.store.DetachManagedPolicy(ctx, sid, rARN, r.Form.Get("PolicyArn")); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<DetachRolePolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "PutUserPolicy":
		uARN := fmt.Sprintf("arn:aws:iam::%s:user/%s", accountID, r.Form.Get("UserName"))
		var doc PolicyDoc
		if err := json.Unmarshal([]byte(r.Form.Get("PolicyDocument")), &doc); err != nil {
			writeIAMError(w, http.StatusBadRequest, "MalformedPolicyDocument", err.Error())
			return true
		}
		if err := ValidatePolicyDoc(doc); err != nil {
			writeIAMError(w, http.StatusBadRequest, "MalformedPolicyDocument", err.Error())
			return true
		}
		if err := s.store.PutInlinePolicy(ctx, sid, uARN, r.Form.Get("PolicyName"), doc); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<PutUserPolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "GetUserPolicy":
		uName := r.Form.Get("UserName")
		pName := r.Form.Get("PolicyName")
		uARN := fmt.Sprintf("arn:aws:iam::%s:user/%s", accountID, uName)
		p, _ := s.store.GetPrincipal(ctx, sid, uARN)
		if p == nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "User not found")
			return true
		}
		doc, ok := p.InlinePolicies[pName]
		if !ok {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Inline policy not found")
			return true
		}
		docJSON, _ := json.Marshal(doc)
		writeXML(w, http.StatusOK, fmt.Sprintf(`<GetUserPolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><GetUserPolicyResult><UserName>%s</UserName><PolicyName>%s</PolicyName><PolicyDocument>%s</PolicyDocument></GetUserPolicyResult></GetUserPolicyResponse>`, xmlEscape(uName), xmlEscape(pName), xmlEscape(url.QueryEscape(string(docJSON)))))
		return true

	case "CreateServiceLinkedRole":
		svcName := strings.TrimSpace(r.Form.Get("AWSServiceName"))
		if svcName == "" {
			writeIAMError(w, http.StatusBadRequest, "InvalidInput", "AWSServiceName is required")
			return true
		}
		customSuffix := strings.TrimSpace(r.Form.Get("CustomSuffix"))
		if strings.Contains(svcName, "..") || strings.Contains(svcName, "/") ||
			strings.Contains(customSuffix, "..") || strings.Contains(customSuffix, "/") {
			writeIAMError(w, http.StatusBadRequest, "InvalidInput", "AWSServiceName and CustomSuffix must not contain path traversal characters")
			return true
		}
		desc := r.Form.Get("Description")
		roleName := serviceLinkedRoleName(svcName, customSuffix)
		rolePath := "/aws-service-role/" + svcName + "/"
		roleARN := fmt.Sprintf("arn:aws:iam::%s:role%s%s", accountID, rolePath, roleName)
		if existing, _ := s.store.GetPrincipal(ctx, sid, roleARN); existing != nil {
			writeIAMError(w, http.StatusBadRequest, "InvalidInput", fmt.Sprintf("Service role name %s has been taken in this account, please try a different suffix.", roleName))
			return true
		}
		trust := PolicyDoc{
			Version: "2012-10-17",
			Statement: []Statement{{
				Effect:    "Allow",
				Principal: map[string]any{"Service": svcName},
				Action:    StringOrSlice{"sts:AssumeRole"},
			}},
		}
		if _, err := s.store.CreateRoleWithPath(ctx, sid, accountID, rolePath, roleName, trust); err != nil {
			writeIAMError(w, http.StatusInternalServerError, "ServiceFailure", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		trustJSON, _ := json.Marshal(trust)
		now := time.Now().UTC().Format(time.RFC3339)
		writeXML(w, http.StatusOK, fmt.Sprintf(
			`<CreateServiceLinkedRoleResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><CreateServiceLinkedRoleResult><Role><Path>%s</Path><RoleName>%s</RoleName><RoleId>AROA%s</RoleId><Arn>%s</Arn><CreateDate>%s</CreateDate><AssumeRolePolicyDocument>%s</AssumeRolePolicyDocument><Description>%s</Description></Role></CreateServiceLinkedRoleResult></CreateServiceLinkedRoleResponse>`,
			xmlEscape(rolePath), xmlEscape(roleName), stableID(roleARN), xmlEscape(roleARN), now, xmlEscape(url.QueryEscape(string(trustJSON))), xmlEscape(desc),
		))
		return true

	case "DeleteUserPolicy":
		uARN := fmt.Sprintf("arn:aws:iam::%s:user/%s", accountID, r.Form.Get("UserName"))
		if err := s.store.DeleteInlinePolicy(ctx, sid, uARN, r.Form.Get("PolicyName")); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<DeleteUserPolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "PutRolePolicy":
		rARN := s.store.ResolveRoleARN(ctx, sid, accountID, r.Form.Get("RoleName"))
		var doc PolicyDoc
		if err := json.Unmarshal([]byte(r.Form.Get("PolicyDocument")), &doc); err != nil {
			writeIAMError(w, http.StatusBadRequest, "MalformedPolicyDocument", err.Error())
			return true
		}
		if err := ValidatePolicyDoc(doc); err != nil {
			writeIAMError(w, http.StatusBadRequest, "MalformedPolicyDocument", err.Error())
			return true
		}
		if err := s.store.PutInlinePolicy(ctx, sid, rARN, r.Form.Get("PolicyName"), doc); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<PutRolePolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "DeleteRolePolicy":
		rARN := s.store.ResolveRoleARN(ctx, sid, accountID, r.Form.Get("RoleName"))
		if err := s.store.DeleteInlinePolicy(ctx, sid, rARN, r.Form.Get("PolicyName")); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<DeleteRolePolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "PutRolePermissionsBoundary":
		rARN := s.store.ResolveRoleARN(ctx, sid, accountID, r.Form.Get("RoleName"))
		bARN := r.Form.Get("PermissionsBoundary")
		if !canReferencePolicy(accountID, bARN) {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Policy not found: "+bARN)
			return true
		}
		if pol, _ := s.store.GetPolicy(ctx, sid, bARN); pol == nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Policy not found: "+bARN)
			return true
		}
		if err := s.store.SetPermissionsBoundary(ctx, sid, rARN, bARN); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<PutRolePermissionsBoundaryResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "DeleteRolePermissionsBoundary":
		rARN := s.store.ResolveRoleARN(ctx, sid, accountID, r.Form.Get("RoleName"))
		if err := s.store.SetPermissionsBoundary(ctx, sid, rARN, ""); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<DeleteRolePermissionsBoundaryResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "PutUserPermissionsBoundary":
		uARN := fmt.Sprintf("arn:aws:iam::%s:user/%s", accountID, r.Form.Get("UserName"))
		bARN := r.Form.Get("PermissionsBoundary")
		if !canReferencePolicy(accountID, bARN) {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Policy not found: "+bARN)
			return true
		}
		if pol, _ := s.store.GetPolicy(ctx, sid, bARN); pol == nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Policy not found: "+bARN)
			return true
		}
		if err := s.store.SetPermissionsBoundary(ctx, sid, uARN, bARN); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<PutUserPermissionsBoundaryResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "DeleteUserPermissionsBoundary":
		uARN := fmt.Sprintf("arn:aws:iam::%s:user/%s", accountID, r.Form.Get("UserName"))
		if err := s.store.SetPermissionsBoundary(ctx, sid, uARN, ""); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<DeleteUserPermissionsBoundaryResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "CreateInstanceProfile":
		name := r.Form.Get("InstanceProfileName")
		arn, err := s.store.CreateInstanceProfile(ctx, sid, accountID, name)
		if err != nil {
			writeIAMError(w, http.StatusInternalServerError, "ServiceFailure", err.Error())
			return true
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<CreateInstanceProfileResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><CreateInstanceProfileResult><InstanceProfile><InstanceProfileName>%s</InstanceProfileName><Arn>%s</Arn><Path>/</Path></InstanceProfile></CreateInstanceProfileResult></CreateInstanceProfileResponse>`, xmlEscape(name), xmlEscape(arn)))
		return true

	case "GetInstanceProfile":
		pARN := fmt.Sprintf("arn:aws:iam::%s:instance-profile/%s", accountID, r.Form.Get("InstanceProfileName"))
		p, _ := s.store.GetPrincipal(ctx, sid, pARN)
		if p == nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "InstanceProfile not found")
			return true
		}
		var rolesXML strings.Builder
		now := time.Now().UTC().Format(time.RFC3339)
		for _, rARN := range p.Roles {
			if rp, _ := s.store.GetPrincipal(ctx, sid, rARN); rp != nil {
				trustJSON, _ := json.Marshal(rp.TrustPolicy)
				fmt.Fprintf(&rolesXML, `<member><RoleName>%s</RoleName><Arn>%s</Arn><RoleId>AROA%s</RoleId><Path>/</Path><CreateDate>%s</CreateDate><AssumeRolePolicyDocument>%s</AssumeRolePolicyDocument></member>`, xmlEscape(rp.Name), xmlEscape(rp.ARN), stableID(rp.ARN), now, xmlEscape(url.QueryEscape(string(trustJSON))))
			}
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<GetInstanceProfileResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><GetInstanceProfileResult><InstanceProfile><InstanceProfileName>%s</InstanceProfileName><InstanceProfileId>AIPA%s</InstanceProfileId><Arn>%s</Arn><Path>/</Path><CreateDate>%s</CreateDate><Roles>%s</Roles><Tags/></InstanceProfile></GetInstanceProfileResult></GetInstanceProfileResponse>`, xmlEscape(p.Name), stableID(p.ARN), xmlEscape(p.ARN), now, rolesXML.String()))
		return true

	case "ListInstanceProfiles":
		profs, _ := s.store.ListPrincipalsByAccount(ctx, sid, accountID, "instance-profile")
		var items strings.Builder
		now := time.Now().UTC().Format(time.RFC3339)
		for _, p := range profs {
			rolesXML := "<Roles/>"
			if len(p.Roles) > 0 {
				var rb strings.Builder
				rb.WriteString("<Roles>")
				for _, rARN := range p.Roles {
					rName := rARN
					if idx := strings.LastIndex(rARN, "/"); idx >= 0 {
						rName = rARN[idx+1:]
					}
					fmt.Fprintf(&rb, `<member><RoleName>%s</RoleName><RoleId>AROA%s</RoleId><Arn>%s</Arn><Path>/</Path><CreateDate>%s</CreateDate></member>`,
						xmlEscape(rName), stableID(rARN), xmlEscape(rARN), now)
				}
				rb.WriteString("</Roles>")
				rolesXML = rb.String()
			}
			fmt.Fprintf(&items, `<member><InstanceProfileName>%s</InstanceProfileName><InstanceProfileId>AIPA%s</InstanceProfileId><Arn>%s</Arn><Path>/</Path><CreateDate>%s</CreateDate>%s</member>`, xmlEscape(p.Name), stableID(p.ARN), xmlEscape(p.ARN), now, rolesXML)
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<ListInstanceProfilesResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><ListInstanceProfilesResult><InstanceProfiles>%s</InstanceProfiles><IsTruncated>false</IsTruncated></ListInstanceProfilesResult></ListInstanceProfilesResponse>`, items.String()))
		return true

	case "DeleteInstanceProfile":
		pARN := fmt.Sprintf("arn:aws:iam::%s:instance-profile/%s", accountID, r.Form.Get("InstanceProfileName"))
		_ = s.store.DeletePrincipal(ctx, sid, pARN)
		writeXML(w, http.StatusOK, `<DeleteInstanceProfileResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "AddRoleToInstanceProfile":
		pARN := fmt.Sprintf("arn:aws:iam::%s:instance-profile/%s", accountID, r.Form.Get("InstanceProfileName"))
		rARN := s.store.ResolveRoleARN(ctx, sid, accountID, r.Form.Get("RoleName"))
		if err := s.store.AddRoleToInstanceProfile(ctx, sid, pARN, rARN); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		writeXML(w, http.StatusOK, `<AddRoleToInstanceProfileResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "RemoveRoleFromInstanceProfile":
		pARN := fmt.Sprintf("arn:aws:iam::%s:instance-profile/%s", accountID, r.Form.Get("InstanceProfileName"))
		rARN := s.store.ResolveRoleARN(ctx, sid, accountID, r.Form.Get("RoleName"))
		if err := s.store.RemoveRoleFromInstanceProfile(ctx, sid, pARN, rARN); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		writeXML(w, http.StatusOK, `<RemoveRoleFromInstanceProfileResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "CreateAccessKey":
		userName := r.Form.Get("UserName")
		if userName == "" {
			if idx := strings.LastIndex(principalARN, ":user/"); idx >= 0 {
				userName = principalARN[idx+len(":user/"):]
			}
		}
		if userName == "" {
			writeIAMError(w, http.StatusBadRequest, "ValidationError", "UserName is required when caller is not an IAM user")
			return true
		}
		uARN := fmt.Sprintf("arn:aws:iam::%s:user/%s", accountID, userName)
		u, _ := s.store.GetPrincipal(ctx, sid, uARN)
		if u == nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "User not found: "+userName)
			return true
		}
		if len(u.AccessKeys) >= 2 {
			writeIAMError(w, http.StatusConflict, "LimitExceeded", "Cannot exceed quota for AccessKeysPerUser: 2")
			return true
		}
		ak := randToken("AKIA", 8)
		sk := randToken("", 20)
		if err := s.store.RecordAccessKey(ctx, sid, uARN, ak); err != nil {
			writeIAMError(w, http.StatusInternalServerError, "ServiceFailure", err.Error())
			return true
		}
		if s.onNewKey != nil {
			s.onNewKey(ctx, sid, accountID, uARN, ak, sk)
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<CreateAccessKeyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><CreateAccessKeyResult><AccessKey><UserName>%s</UserName><AccessKeyId>%s</AccessKeyId><SecretAccessKey>%s</SecretAccessKey><Status>Active</Status></AccessKey></CreateAccessKeyResult></CreateAccessKeyResponse>`, xmlEscape(userName), ak, sk))
		return true

	case "SimulatePrincipalPolicy":
		sourceARN := r.Form.Get("PolicySourceArn")
		if sourceARN == "" {
			sourceARN = principalARN
		}
		actions := memberList(r.Form, "ActionNames")
		resources := memberList(r.Form, "ResourceArns")
		if len(resources) == 0 {
			resources = []string{"*"}
		}
		var results strings.Builder
		for _, act := range actions {
			for _, res := range resources {
				dec := s.eval.Evaluate(ctx, sid, EvalRequest{
					AccountID:    accountID,
					PrincipalARN: sourceARN,
					Action:       act,
					Resource:     res,
				})
				evalStr := "implicitDeny"
				if dec.Allowed {
					evalStr = "allowed"
				} else if dec.MatchedSource == "explicit_deny" || dec.MatchedSource == "scp_deny" {
					evalStr = "explicitDeny"
				}
				fmt.Fprintf(&results, `<member><EvalActionName>%s</EvalActionName><EvalResourceName>%s</EvalResourceName><EvalDecision>%s</EvalDecision></member>`, xmlEscape(act), xmlEscape(res), evalStr)
			}
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<SimulatePrincipalPolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><SimulatePrincipalPolicyResult><EvaluationResults>%s</EvaluationResults><IsTruncated>false</IsTruncated></SimulatePrincipalPolicyResult></SimulatePrincipalPolicyResponse>`, results.String()))
		return true
	}

	return s.serveM8Query(w, r, sid, accountID, principalARN, action)
}

func (s *Service) policyAttachmentCounts(ctx context.Context, sid, accountID string) map[string]int {
	counts := make(map[string]int)
	for _, kind := range []string{"user", "role", "group"} {
		princs, _ := s.store.ListPrincipalsByAccount(ctx, sid, accountID, kind)
		for _, p := range princs {
			for _, arn := range p.AttachedPolicies {
				counts[arn]++
			}
		}
	}
	return counts
}

func (s *Service) countPolicyAttachments(ctx context.Context, sid, accountID, policyARN string) int {
	return s.policyAttachmentCounts(ctx, sid, accountID)[policyARN]
}

func canReferencePolicy(accountID, polARN string) bool {
	return extractARNAccount(polARN) == accountID || IsAWSManagedPolicyARN(polARN)
}

func serviceLinkedRoleName(svcName, customSuffix string) string {
	known := map[string]string{
		"elasticloadbalancing.amazonaws.com": "AWSServiceRoleForElasticLoadBalancing",
		"autoscaling.amazonaws.com":          "AWSServiceRoleForAutoScaling",
		"ecs.amazonaws.com":                  "AWSServiceRoleForECS",
		"eks.amazonaws.com":                  "AWSServiceRoleForAmazonEKS",
		"eks-nodegroup.amazonaws.com":        "AWSServiceRoleForAmazonEKSNodegroup",
		"rds.amazonaws.com":                  "AWSServiceRoleForRDS",
		"opensearchservice.amazonaws.com":    "AWSServiceRoleForAmazonOpenSearchService",
		"es.amazonaws.com":                   "AWSServiceRoleForAmazonElasticsearchService",
		"spot.amazonaws.com":                 "AWSServiceRoleForEC2Spot",
		"organizations.amazonaws.com":        "AWSServiceRoleForOrganizations",
		"sso.amazonaws.com":                  "AWSServiceRoleForSSO",
		"support.amazonaws.com":              "AWSServiceRoleForSupport",
		"trustedadvisor.amazonaws.com":       "AWSServiceRoleForTrustedAdvisor",
		"config.amazonaws.com":               "AWSServiceRoleForConfig",
		"guardduty.amazonaws.com":            "AWSServiceRoleForAmazonGuardDuty",
		"wafv2.amazonaws.com":                "AWSServiceRoleForWAFV2Logging",
	}
	base, ok := known[strings.ToLower(svcName)]
	if !ok {
		prefix := svcName
		if idx := strings.IndexByte(prefix, '.'); idx > 0 {
			prefix = prefix[:idx]
		}
		var b strings.Builder
		b.WriteString("AWSServiceRoleFor")
		for _, part := range strings.FieldsFunc(prefix, func(r rune) bool { return r == '-' || r == '_' }) {
			if len(part) > 0 {
				b.WriteString(strings.ToUpper(part[:1]))
				b.WriteString(part[1:])
			}
		}
		base = b.String()
	}
	if customSuffix != "" {
		return base + "_" + customSuffix
	}
	return base
}

func stableID(s string) string {
	var h uint64 = 14695981039346656037
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 1099511628211
	}
	return fmt.Sprintf("%016X", h)
}
