package gateway

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type sqlTableRef struct {
	db    string
	table string
}

var sqlFromJoinRe = regexp.MustCompile(`(?i)\b(?:from|join)\s+([` + "`" + `"]?[A-Za-z0-9_$-]+[` + "`" + `"]?(?:\.[` + "`" + `"]?[A-Za-z0-9_$-]+[` + "`" + `"]?)?)`)

func stripSQLIdentQuotes(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "`\"")
	return s
}

func extractSQLTableRefs(query, fallbackDB string) []sqlTableRef {
	matches := sqlFromJoinRe.FindAllStringSubmatch(query, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(matches))
	out := make([]sqlTableRef, 0, len(matches))
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		raw := strings.TrimSpace(m[1])
		// Skip SQL keywords/subqueries like FROM (SELECT ...)
		if strings.EqualFold(raw, "select") || strings.EqualFold(raw, "unnest") || strings.EqualFold(raw, "values") {
			continue
		}
		var ref sqlTableRef
		if dbPart, tblPart, ok := strings.Cut(raw, "."); ok {
			ref.db = stripSQLIdentQuotes(dbPart)
			ref.table = stripSQLIdentQuotes(tblPart)
		} else {
			ref.db = stripSQLIdentQuotes(fallbackDB)
			ref.table = stripSQLIdentQuotes(raw)
		}
		if ref.db == "" {
			continue
		}
		key := strings.ToLower(ref.db + "." + ref.table)
		if !seen[key] {
			seen[key] = true
			out = append(out, ref)
		}
	}
	return out
}

func isPublicCognitoIDPOp(op string) bool {
	switch op {
	case "InitiateAuth", "RespondToAuthChallenge", "SignUp", "ConfirmSignUp",
		"ForgotPassword", "ConfirmForgotPassword", "ResendConfirmationCode",
		"GetUser", "ChangePassword", "GlobalSignOut", "RevokeToken":
		return true
	}
	return false
}

func isPublicCognitoIdentityOp(op string) bool {
	switch op {
	case "GetId", "GetCredentialsForIdentity", "GetOpenIdToken":
		return true
	}
	return false
}

func regionFromCognitoPoolID(body []byte, fallback string) string {
	var m map[string]any
	if json.Unmarshal(body, &m) == nil {
		for _, k := range []string{"IdentityPoolId", "UserPoolId"} {
			if v, ok := m[k].(string); ok {
				if reg, _, ok := strings.Cut(v, ":"); ok && reg != "" && strings.Contains(reg, "-") {
					return reg
				}
				if reg, _, ok := strings.Cut(v, "_"); ok && reg != "" && strings.Contains(reg, "-") {
					return reg
				}
			}
		}
	}
	if fallback != "" {
		return fallback
	}
	return "us-east-1"
}

func (g *Gateway) tryServeUnsignedAWS(w http.ResponseWriter, r *http.Request, body []byte) bool {
	// 1. sts:AssumeRoleWithWebIdentity (authenticated by OIDC JWT).
	vals, qErr := url.ParseQuery(string(body))
	action := r.URL.Query().Get("Action")
	if qErr == nil && vals.Get("Action") != "" {
		action = vals.Get("Action")
	}
	if action == "AssumeRoleWithWebIdentity" {
		sess := g.sm.Active()
		if sess == nil || sess.Status != arena.StatusReady {
			writeProtocolError(w, "query", http.StatusServiceUnavailable, "SessionUnavailable", "no active AWS Arena session")
			return true
		}
		auditAcct := sess.AccountID
		roleARN := r.URL.Query().Get("RoleArn")
		if qErr == nil && vals.Get("RoleArn") != "" {
			roleARN = vals.Get("RoleArn")
		}
		if parts := strings.Split(roleARN, ":"); len(parts) >= 5 && parts[0] == "arn" && parts[4] != "" {
			auditAcct = parts[4]
		}
		sourceIP, _, _ := net.SplitHostPort(r.RemoteAddr)
		sw := &statusWriter{ResponseWriter: w, code: http.StatusOK}
		if g.stsSvc.ServeQuery(sw, r, &sts.CallerIdentity{SessionID: sess.ID, AccountID: sess.AccountID}) {
			g.emitAudit(r.Context(), AuditEvent{
				SessionID: sess.ID, AccountID: auditAcct, Region: "",
				Service: "sts", Action: "sts:AssumeRoleWithWebIdentity", PrincipalARN: "anonymous",
				SourceIP: sourceIP, ResourceARNs: []string{roleARN}, Allowed: sw.code < 400, ErrorCode: func() string {
					if sw.code < 400 {
						return ""
					}
					return "HTTP_ERROR"
				}(),
			})
			return true
		}
	}

	// 2. sso-oidc & portal.sso (authenticated via client secret / device code / x-amz-sso_bearer_token).
	path := strings.TrimSuffix(r.URL.EscapedPath(), "/")
	var ssoSvc, ssoOp string
	switch {
	case r.Method == http.MethodPost && path == "/client/register":
		ssoSvc, ssoOp = "sso-oidc", "RegisterClient"
	case r.Method == http.MethodPost && path == "/device_authorization":
		ssoSvc, ssoOp = "sso-oidc", "StartDeviceAuthorization"
	case r.Method == http.MethodPost && path == "/token":
		ssoSvc, ssoOp = "sso-oidc", "CreateToken"
	case r.Method == http.MethodGet && path == "/assignment/accounts":
		ssoSvc, ssoOp = "portal.sso", "ListAccounts"
	case r.Method == http.MethodGet && path == "/assignment/roles":
		ssoSvc, ssoOp = "portal.sso", "ListAccountRoles"
	case r.Method == http.MethodGet && path == "/federation/credentials":
		ssoSvc, ssoOp = "portal.sso", "GetRoleCredentials"
	case r.Method == http.MethodPost && path == "/logout":
		ssoSvc, ssoOp = "portal.sso", "Logout"
	}
	if ssoSvc != "" {
		sess := g.sm.Active()
		if sess == nil || sess.Status != arena.StatusReady {
			writeProtocolError(w, "rest-json", http.StatusServiceUnavailable, "SessionUnavailable", "no active AWS Arena session")
			return true
		}
		reg := "us-east-1"
		if len(sess.Regions) > 0 && sess.Regions[0] != "" {
			reg = sess.Regions[0]
		}
		g.mu.RLock()
		h := g.handlers[ssoSvc]
		g.mu.RUnlock()
		if h == nil {
			return false
		}
		parsed := &ParsedRequest{
			Service:      ssoSvc,
			Operation:    ssoOp,
			Action:       ssoSvc + ":" + ssoOp,
			Region:       reg,
			Protocol:     "rest-json",
			RawBody:      body,
			ResourceARNs: []string{"*"},
		}
		caller := &sts.CallerIdentity{SessionID: sess.ID, AccountID: sess.AccountID, PrincipalARN: "anonymous"}
		r.Header.Set("X-Arena-Session", sess.ID)
		sw := &statusWriter{ResponseWriter: w, code: http.StatusOK}
		if h.HandleAWS(sw, r, parsed, caller) {
			sourceIP, _, _ := net.SplitHostPort(r.RemoteAddr)
			g.emitAudit(context.WithoutCancel(r.Context()), AuditEvent{
				SessionID: sess.ID, AccountID: sess.AccountID, Region: reg,
				Service: ssoSvc, Action: parsed.Action, PrincipalARN: "anonymous",
				SourceIP: sourceIP, ResourceARNs: []string{"*"}, Allowed: sw.code < 400,
			})
			return true
		}
		return false
	}

	// 3. Public Cognito IDP & Cognito Identity operations.
	target := r.Header.Get("X-Amz-Target")
	if strings.HasPrefix(target, "AWSCognitoIdentityProviderService.") {
		op := strings.TrimPrefix(target, "AWSCognitoIdentityProviderService.")
		if isPublicCognitoIDPOp(op) {
			sess := g.sm.Active()
			if sess == nil || sess.Status != arena.StatusReady {
				writeProtocolError(w, "json-1.1", http.StatusServiceUnavailable, "SessionUnavailable", "no active AWS Arena session")
				return true
			}
			fallbackReg := "us-east-1"
			if len(sess.Regions) > 0 && sess.Regions[0] != "" {
				fallbackReg = sess.Regions[0]
			}
			reg := regionFromCognitoPoolID(body, fallbackReg)
			parsed := &ParsedRequest{
				Service:      "cognito-idp",
				Operation:    op,
				Action:       "cognito-idp:" + op,
				TargetPrefix: "AWSCognitoIdentityProviderService",
				Region:       reg,
				Protocol:     "json-1.1",
				RawBody:      body,
				ResourceARNs: []string{"*"},
			}
			g.proxyToEmulator(w, r, parsed, sess.ID, sess.AccountID, body, false)
			return true
		}
	}
	if strings.HasPrefix(target, "AWSCognitoIdentityService.") {
		op := strings.TrimPrefix(target, "AWSCognitoIdentityService.")
		if isPublicCognitoIdentityOp(op) {
			sess := g.sm.Active()
			if sess == nil || sess.Status != arena.StatusReady {
				writeProtocolError(w, "json-1.1", http.StatusServiceUnavailable, "SessionUnavailable", "no active AWS Arena session")
				return true
			}
			fallbackReg := "us-east-1"
			if len(sess.Regions) > 0 && sess.Regions[0] != "" {
				fallbackReg = sess.Regions[0]
			}
			reg := regionFromCognitoPoolID(body, fallbackReg)
			g.mu.RLock()
			h := g.handlers["cognito-identity"]
			g.mu.RUnlock()
			if h == nil {
				return false
			}
			parsed := &ParsedRequest{
				Service:      "cognito-identity",
				Operation:    op,
				Action:       "cognito-identity:" + op,
				TargetPrefix: "AWSCognitoIdentityService",
				Region:       reg,
				Protocol:     "json-1.1",
				RawBody:      body,
				ResourceARNs: []string{"*"},
			}
			caller := &sts.CallerIdentity{SessionID: sess.ID, AccountID: sess.AccountID, PrincipalARN: "anonymous"}
			r.Header.Set("X-Arena-Session", sess.ID)
			sw := &statusWriter{ResponseWriter: w, code: http.StatusOK}
			if h.HandleAWS(sw, r, parsed, caller) {
				return true
			}
		}
	}

	return false
}
