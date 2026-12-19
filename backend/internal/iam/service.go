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
	"strings"
)

type Service struct {
	store     *Store
	eval      *Evaluator
	onNewKey  func(ctx context.Context, sessionID, accountID, principalARN, accessKeyID, secretAccessKey string)
}

func NewService(store *Store, eval *Evaluator) *Service {
	return &Service{store: store, eval: eval}
}

func (s *Service) SetAccessKeyHook(fn func(ctx context.Context, sessionID, accountID, principalARN, accessKeyID, secretAccessKey string)) {
	s.onNewKey = fn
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
	_, _ = rand.Read(b)
	return prefix + strings.ToUpper(hex.EncodeToString(b))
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
		_ = s.store.DeletePrincipal(ctx, sid, arn)
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<DeleteUserResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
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
		arn := fmt.Sprintf("arn:aws:iam::%s:role/%s", accountID, r.Form.Get("RoleName"))
		p, _ := s.store.GetPrincipal(ctx, sid, arn)
		if p == nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "Role not found")
			return true
		}
		trustJSON, _ := json.Marshal(p.TrustPolicy)
		writeXML(w, http.StatusOK, fmt.Sprintf(`<GetRoleResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><GetRoleResult><Role><RoleName>%s</RoleName><Arn>%s</Arn><Path>/</Path><AssumeRolePolicyDocument>%s</AssumeRolePolicyDocument></Role></GetRoleResult></GetRoleResponse>`, xmlEscape(p.Name), xmlEscape(p.ARN), xmlEscape(url.QueryEscape(string(trustJSON)))))
		return true

	case "DeleteRole":
		arn := fmt.Sprintf("arn:aws:iam::%s:role/%s", accountID, r.Form.Get("RoleName"))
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
		arn := fmt.Sprintf("arn:aws:iam::%s:role/%s", accountID, r.Form.Get("RoleName"))
		var trust PolicyDoc
		if err := json.Unmarshal([]byte(r.Form.Get("PolicyDocument")), &trust); err != nil {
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
		arn, err := s.store.CreatePolicy(ctx, sid, accountID, name, doc)
		if err != nil {
			writeIAMError(w, http.StatusInternalServerError, "ServiceFailure", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, fmt.Sprintf(`<CreatePolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><CreatePolicyResult><Policy><PolicyName>%s</PolicyName><Arn>%s</Arn><DefaultVersionId>v1</DefaultVersionId></Policy></CreatePolicyResult></CreatePolicyResponse>`, xmlEscape(name), xmlEscape(arn)))
		return true

	case "DeletePolicy":
		polARN := r.Form.Get("PolicyArn")
		if err := s.store.DeletePolicy(ctx, sid, accountID, polARN); err != nil {
			if strings.HasPrefix(err.Error(), "DeleteConflict:") {
				writeIAMError(w, http.StatusConflict, "DeleteConflict", strings.TrimPrefix(err.Error(), "DeleteConflict: "))
				return true
			}
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<DeletePolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "AttachUserPolicy":
		uARN := fmt.Sprintf("arn:aws:iam::%s:user/%s", accountID, r.Form.Get("UserName"))
		if err := s.store.AttachManagedPolicy(ctx, sid, uARN, r.Form.Get("PolicyArn")); err != nil {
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
		rARN := fmt.Sprintf("arn:aws:iam::%s:role/%s", accountID, r.Form.Get("RoleName"))
		if err := s.store.AttachManagedPolicy(ctx, sid, rARN, r.Form.Get("PolicyArn")); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<AttachRolePolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "DetachRolePolicy":
		rARN := fmt.Sprintf("arn:aws:iam::%s:role/%s", accountID, r.Form.Get("RoleName"))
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
		if err := s.store.PutInlinePolicy(ctx, sid, uARN, r.Form.Get("PolicyName"), doc); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<PutUserPolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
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
		rARN := fmt.Sprintf("arn:aws:iam::%s:role/%s", accountID, r.Form.Get("RoleName"))
		var doc PolicyDoc
		if err := json.Unmarshal([]byte(r.Form.Get("PolicyDocument")), &doc); err != nil {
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
		rARN := fmt.Sprintf("arn:aws:iam::%s:role/%s", accountID, r.Form.Get("RoleName"))
		if err := s.store.DeleteInlinePolicy(ctx, sid, rARN, r.Form.Get("PolicyName")); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<DeleteRolePolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "PutRolePermissionsBoundary":
		rARN := fmt.Sprintf("arn:aws:iam::%s:role/%s", accountID, r.Form.Get("RoleName"))
		if err := s.store.SetPermissionsBoundary(ctx, sid, rARN, r.Form.Get("PermissionsBoundary")); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<PutRolePermissionsBoundaryResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "DeleteRolePermissionsBoundary":
		rARN := fmt.Sprintf("arn:aws:iam::%s:role/%s", accountID, r.Form.Get("RoleName"))
		if err := s.store.SetPermissionsBoundary(ctx, sid, rARN, ""); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		s.eval.Invalidate(sid)
		writeXML(w, http.StatusOK, `<DeleteRolePermissionsBoundaryResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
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

	case "DeleteInstanceProfile":
		pARN := fmt.Sprintf("arn:aws:iam::%s:instance-profile/%s", accountID, r.Form.Get("InstanceProfileName"))
		_ = s.store.DeletePrincipal(ctx, sid, pARN)
		writeXML(w, http.StatusOK, `<DeleteInstanceProfileResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "AddRoleToInstanceProfile":
		pARN := fmt.Sprintf("arn:aws:iam::%s:instance-profile/%s", accountID, r.Form.Get("InstanceProfileName"))
		rARN := fmt.Sprintf("arn:aws:iam::%s:role/%s", accountID, r.Form.Get("RoleName"))
		if err := s.store.AddRoleToInstanceProfile(ctx, sid, pARN, rARN); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		writeXML(w, http.StatusOK, `<AddRoleToInstanceProfileResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "RemoveRoleFromInstanceProfile":
		pARN := fmt.Sprintf("arn:aws:iam::%s:instance-profile/%s", accountID, r.Form.Get("InstanceProfileName"))
		rARN := fmt.Sprintf("arn:aws:iam::%s:role/%s", accountID, r.Form.Get("RoleName"))
		if err := s.store.RemoveRoleFromInstanceProfile(ctx, sid, pARN, rARN); err != nil {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", err.Error())
			return true
		}
		writeXML(w, http.StatusOK, `<RemoveRoleFromInstanceProfileResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "CreateAccessKey":
		userName := r.Form.Get("UserName")
		ak := randToken("AKIA", 8)
		sk := randToken("", 20)
		if s.onNewKey != nil && userName != "" {
			uARN := fmt.Sprintf("arn:aws:iam::%s:user/%s", accountID, userName)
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

	return false
}
