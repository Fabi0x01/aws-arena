package sts

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
)

var roleSessionNameRE = regexp.MustCompile(`^[\w+=,.@-]{2,64}$`)

const jwtClockSkewSeconds = 60

type CallerIdentity struct {
	SessionID          string
	AccountID          string
	PrincipalARN       string
	ParentPrincipalARN string
	AccessKeyID        string
	SecretAccessKey    string
	SessionToken       string
	SessionPolicy      *iam.PolicyDoc
	ExpiresAt          time.Time
	IsRoot             bool
	Inactive           bool
}

type Service struct {
	db               *db.Store
	iamStore         *iam.Store
	eval             *iam.Evaluator
	accountValidator func(ctx context.Context, sessionID, accountID string) bool

	mu    sync.RWMutex
	vault map[string]*CallerIdentity
}

// SetAccountValidator configures an optional check rejecting role assumption into suspended/inactive accounts.
func (s *Service) SetAccountValidator(fn func(ctx context.Context, sessionID, accountID string) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.accountValidator = fn
}

func (s *Service) isAccountActive(ctx context.Context, sessionID, accountID string) bool {
	s.mu.RLock()
	fn := s.accountValidator
	s.mu.RUnlock()
	if fn == nil || accountID == "" {
		return true
	}
	return fn(ctx, sessionID, accountID)
}

func NewService(d *db.Store, iamStore *iam.Store, eval *iam.Evaluator) *Service {
	return &Service{
		db:       d,
		iamStore: iamStore,
		eval:     eval,
		vault:    make(map[string]*CallerIdentity),
	}
}

func randKey(prefix string, n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand failed: " + err.Error())
	}
	return prefix + strings.ToUpper(hex.EncodeToString(b))
}

func (s *Service) storeIdentity(ctx context.Context, id *CallerIdentity) error {
	s.mu.Lock()
	s.vault[id.AccessKeyID] = id
	s.mu.Unlock()
	if s.db != nil {
		var spJSON string
		if id.SessionPolicy != nil {
			b, _ := json.Marshal(id.SessionPolicy)
			spJSON = string(b)
		}
		isRoot := 0
		if id.IsRoot {
			isRoot = 1
		}
		inactive := 0
		if id.Inactive {
			inactive = 1
		}
		_, err := s.db.DB().ExecContext(ctx,
			`INSERT INTO sts_sessions (access_key_id, session_id, account_id, principal_arn, secret_access_key, session_token, session_policy_json, is_root, expires_at, inactive, parent_principal_arn)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT(access_key_id) DO UPDATE SET expires_at=excluded.expires_at, inactive=excluded.inactive, parent_principal_arn=excluded.parent_principal_arn`,
			id.AccessKeyID, id.SessionID, id.AccountID, id.PrincipalARN, id.SecretAccessKey, id.SessionToken, spJSON, isRoot, id.ExpiresAt.Format(time.RFC3339), inactive, id.ParentPrincipalARN,
		)
		return err
	}
	return nil
}

func (s *Service) SeedPrincipal(ctx context.Context, sessionID, accountID, principalARN string, isRoot bool) (*CallerIdentity, error) {
	id := &CallerIdentity{
		SessionID:       sessionID,
		AccountID:       accountID,
		PrincipalARN:    principalARN,
		AccessKeyID:     randKey("AKIA", 8),
		SecretAccessKey: randKey("", 20),
		SessionToken:    randKey("TOK", 24),
		ExpiresAt:       time.Now().UTC().Add(24 * time.Hour),
		IsRoot:          isRoot,
	}
	if err := s.storeIdentity(ctx, id); err != nil {
		return nil, err
	}
	return id, nil
}

// PurgeSession removes all in-memory credentials belonging to sessionID.
func (s *Service) PurgeSession(sessionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ak, id := range s.vault {
		if id.SessionID == sessionID {
			delete(s.vault, ak)
		}
	}
}

// RegisterAccessKey persists an IAM user access key pair into the STS vault and SQLite.
func (s *Service) RegisterAccessKey(ctx context.Context, sessionID, accountID, principalARN, accessKeyID, secretAccessKey string) error {
	id := &CallerIdentity{
		SessionID:       sessionID,
		AccountID:       accountID,
		PrincipalARN:    principalARN,
		AccessKeyID:     accessKeyID,
		SecretAccessKey: secretAccessKey,
		ExpiresAt:       time.Now().UTC().Add(365 * 24 * time.Hour),
	}
	return s.storeIdentity(ctx, id)
}

// SetAccessKeyStatus toggles whether an access key is active for Gateway authentication.
func (s *Service) SetAccessKeyStatus(ctx context.Context, sessionID, accessKeyID string, active bool) {
	inactive := 0
	if !active {
		inactive = 1
	}
	s.mu.Lock()
	if id, ok := s.vault[accessKeyID]; ok && id.SessionID == sessionID {
		id.Inactive = !active
	}
	s.mu.Unlock()
	if s.db != nil {
		_, _ = s.db.DB().ExecContext(ctx,
			`UPDATE sts_sessions SET inactive = ? WHERE session_id = ? AND access_key_id = ?`,
			inactive, sessionID, accessKeyID,
		)
	}
}

// LoadSession reloads all persisted STS sessions and IAM access keys for sessionID into memory.
func (s *Service) LoadSession(ctx context.Context, sessionID string) error {
	if s.db == nil || sessionID == "" {
		return nil
	}
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT access_key_id, session_id, account_id, principal_arn, secret_access_key, session_token, session_policy_json, is_root, expires_at, inactive, parent_principal_arn
		 FROM sts_sessions
		 WHERE session_id = ?`,
		sessionID,
	)
	if err != nil {
		return err
	}
	defer rows.Close()

	var loaded []*CallerIdentity
	for rows.Next() {
		var (
			id        CallerIdentity
			spJSON    *string
			isRoot    int
			expStr    string
			inactive  int
			parentARN string
		)
		if err := rows.Scan(
			&id.AccessKeyID, &id.SessionID, &id.AccountID, &id.PrincipalARN,
			&id.SecretAccessKey, &id.SessionToken, &spJSON, &isRoot, &expStr,
			&inactive, &parentARN,
		); err != nil {
			return err
		}
		id.IsRoot = isRoot != 0
		id.Inactive = inactive != 0
		id.ParentPrincipalARN = parentARN
		if spJSON != nil && strings.TrimSpace(*spJSON) != "" {
			var doc iam.PolicyDoc
			if err := json.Unmarshal([]byte(*spJSON), &doc); err != nil {
				return fmt.Errorf("sts LoadSession %s key %s: invalid session_policy_json: %w", sessionID, id.AccessKeyID, err)
			}
			id.SessionPolicy = &doc
		}
		if expStr != "" {
			if t, err := time.Parse(time.RFC3339, expStr); err == nil {
				id.ExpiresAt = t.UTC()
			}
		}
		cp := id
		loaded = append(loaded, &cp)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	s.mu.Lock()
	for _, id := range loaded {
		if _, exists := s.vault[id.AccessKeyID]; !exists {
			s.vault[id.AccessKeyID] = id
		}
	}
	s.mu.Unlock()
	return nil
}

// ExtendExpiry updates the expiration timestamp of an access key in both SQLite and memory.
func (s *Service) ExtendExpiry(ctx context.Context, sessionID, accessKeyID string, newExp time.Time) error {
	expUTC := newExp.UTC()
	if s.db != nil {
		res, err := s.db.DB().ExecContext(ctx,
			`UPDATE sts_sessions SET expires_at = ? WHERE session_id = ? AND access_key_id = ?`,
			expUTC.Format(time.RFC3339), sessionID, accessKeyID,
		)
		if err != nil {
			return err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			return fmt.Errorf("sts access key %s not found for session %s", accessKeyID, sessionID)
		}
	} else {
		s.mu.Lock()
		defer s.mu.Unlock()
		id, ok := s.vault[accessKeyID]
		if !ok || id.SessionID != sessionID {
			return fmt.Errorf("sts access key %s not found for session %s", accessKeyID, sessionID)
		}
		id.ExpiresAt = expUTC
		return nil
	}
	s.mu.Lock()
	if id, ok := s.vault[accessKeyID]; ok && id.SessionID == sessionID {
		id.ExpiresAt = expUTC
	}
	s.mu.Unlock()
	return nil
}

// DeleteAccessKey removes an access key from the STS vault and SQLite.
func (s *Service) DeleteAccessKey(ctx context.Context, sessionID, accessKeyID string) {
	s.mu.Lock()
	if id, ok := s.vault[accessKeyID]; ok && id.SessionID == sessionID {
		delete(s.vault, accessKeyID)
	}
	s.mu.Unlock()
	if s.db != nil {
		_, _ = s.db.DB().ExecContext(ctx, `DELETE FROM sts_sessions WHERE session_id=? AND access_key_id=?`, sessionID, accessKeyID)
	}
}

// ResolveAccessKey returns the active CallerIdentity if it exists and has not expired.
func (s *Service) ResolveAccessKey(accessKeyID string) (*CallerIdentity, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	id, ok := s.vault[accessKeyID]
	if !ok || id.Inactive {
		return nil, false
	}
	if !id.ExpiresAt.IsZero() && time.Now().UTC().After(id.ExpiresAt) {
		return nil, false
	}
	cp := *id
	return &cp, true
}

// SetExpiryForTest mutates expiration in memory for unit testing expiry paths.
func (s *Service) SetExpiryForTest(accessKeyID string, exp time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id, ok := s.vault[accessKeyID]; ok {
		id.ExpiresAt = exp
	}
}

// AssumeRoleInternal performs real Trust Policy + ExternalId + SessionPolicy validation and returns temporary credentials.
func (s *Service) AssumeRoleInternal(ctx context.Context, caller *CallerIdentity, roleARN, sessionName, externalID, sessionPolicyJSON string, durationSeconds int) (*CallerIdentity, error) {
	role, err := s.iamStore.GetPrincipal(ctx, caller.SessionID, roleARN)
	if err != nil || role == nil {
		return nil, fmt.Errorf("role not found: %s", roleARN)
	}
	if !s.isAccountActive(ctx, caller.SessionID, role.AccountID) {
		return nil, fmt.Errorf("AccessDenied: Account %s is suspended or inactive", role.AccountID)
	}
	ctxMap := map[string]string{}
	if externalID != "" {
		ctxMap["sts:ExternalId"] = externalID
	}
	if !iam.EvaluateTrustPolicy(role.TrustPolicy, caller.PrincipalARN, "sts:AssumeRole", ctxMap) {
		return nil, fmt.Errorf("AccessDenied: User %s is not authorized to perform sts:AssumeRole on resource %s", caller.PrincipalARN, roleARN)
	}

	var sessPol *iam.PolicyDoc
	if sessionPolicyJSON != "" {
		var p iam.PolicyDoc
		if err := json.Unmarshal([]byte(sessionPolicyJSON), &p); err != nil {
			return nil, fmt.Errorf("MalformedPolicyDocument: %w", err)
		}
		sessPol = &p
	}

	if durationSeconds <= 0 {
		durationSeconds = 3600
	}
	if durationSeconds > 43200 {
		durationSeconds = 43200
	}
	if sessionName == "" {
		sessionName = "arena-session"
	}

	assumedARN := fmt.Sprintf("arn:aws:sts::%s:assumed-role/%s/%s", role.AccountID, role.Name, sessionName)
	id := &CallerIdentity{
		SessionID:       caller.SessionID,
		AccountID:       role.AccountID,
		PrincipalARN:    assumedARN,
		AccessKeyID:     randKey("ASIA", 8),
		SecretAccessKey: randKey("", 20),
		SessionToken:    randKey("FwoG", 28),
		SessionPolicy:   sessPol,
		ExpiresAt:       time.Now().UTC().Add(time.Duration(durationSeconds) * time.Second),
	}
	if err := s.storeIdentity(ctx, id); err != nil {
		return nil, err
	}
	return id, nil
}

func writeSTSXML(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "text/xml")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(xml.Header + body))
}

func xmlEsc(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func (s *Service) ServeQuery(w http.ResponseWriter, r *http.Request, caller *CallerIdentity) bool {
	if err := r.ParseForm(); err != nil {
		return false
	}
	action := r.Form.Get("Action")
	switch action {
	case "GetCallerIdentity":
		writeSTSXML(w, http.StatusOK, fmt.Sprintf(
			`<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetCallerIdentityResult><Arn>%s</Arn><UserId>%s</UserId><Account>%s</Account></GetCallerIdentityResult></GetCallerIdentityResponse>`,
			xmlEsc(caller.PrincipalARN), xmlEsc(caller.AccessKeyID), xmlEsc(caller.AccountID),
		))
		return true

	case "AssumeRole":
		dur, _ := strconv.Atoi(r.Form.Get("DurationSeconds"))
		creds, err := s.AssumeRoleInternal(
			r.Context(), caller,
			r.Form.Get("RoleArn"),
			r.Form.Get("RoleSessionName"),
			r.Form.Get("ExternalId"),
			r.Form.Get("Policy"),
			dur,
		)
		if err != nil {
			writeSTSXML(w, http.StatusForbidden, fmt.Sprintf(
				`<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>AccessDenied</Code><Message>%s</Message></Error><RequestId>req-sts</RequestId></ErrorResponse>`,
				xmlEsc(err.Error()),
			))
			return true
		}
		writeSTSXML(w, http.StatusOK, fmt.Sprintf(
			`<AssumeRoleResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><AssumeRoleResult><Credentials><AccessKeyId>%s</AccessKeyId><SecretAccessKey>%s</SecretAccessKey><SessionToken>%s</SessionToken><Expiration>%s</Expiration></Credentials><AssumedRoleUser><AssumedRoleId>%s</AssumedRoleId><Arn>%s</Arn></AssumedRoleUser></AssumeRoleResult></AssumeRoleResponse>`,
			xmlEsc(creds.AccessKeyID), xmlEsc(creds.SecretAccessKey), xmlEsc(creds.SessionToken), creds.ExpiresAt.Format(time.RFC3339),
			xmlEsc(creds.AccessKeyID), xmlEsc(creds.PrincipalARN),
		))
		return true

	case "GetSessionToken":
		dur, _ := strconv.Atoi(r.Form.Get("DurationSeconds"))
		if dur <= 0 {
			dur = 3600
		} else if dur < 900 {
			dur = 900
		} else if dur > 129600 {
			dur = 129600
		}
		id := &CallerIdentity{
			SessionID:       caller.SessionID,
			AccountID:       caller.AccountID,
			PrincipalARN:    caller.PrincipalARN,
			AccessKeyID:     randKey("ASIA", 8),
			SecretAccessKey: randKey("", 20),
			SessionToken:    randKey("FwoG", 24),
			SessionPolicy:   caller.SessionPolicy,
			ExpiresAt:       time.Now().UTC().Add(time.Duration(dur) * time.Second),
		}
		_ = s.storeIdentity(r.Context(), id)
		writeSTSXML(w, http.StatusOK, fmt.Sprintf(
			`<GetSessionTokenResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetSessionTokenResult><Credentials><AccessKeyId>%s</AccessKeyId><SecretAccessKey>%s</SecretAccessKey><SessionToken>%s</SessionToken><Expiration>%s</Expiration></Credentials></GetSessionTokenResult></GetSessionTokenResponse>`,
			xmlEsc(id.AccessKeyID), xmlEsc(id.SecretAccessKey), xmlEsc(id.SessionToken), id.ExpiresAt.Format(time.RFC3339),
		))
		return true

	case "DecodeAuthorizationMessage":
		encoded := strings.TrimSpace(r.Form.Get("EncodedMessage"))
		if encoded == "" {
			writeSTSXML(w, http.StatusBadRequest, `<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>InvalidAuthorizationMessageException</Code><Message>EncodedMessage is required</Message></Error><RequestId>req-sts</RequestId></ErrorResponse>`)
			return true
		}
		raw, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || !json.Valid(raw) {
			writeSTSXML(w, http.StatusBadRequest, `<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>InvalidAuthorizationMessageException</Code><Message>Invalid encoded authorization message</Message></Error><RequestId>req-sts</RequestId></ErrorResponse>`)
			return true
		}
		var decMap map[string]any
		if json.Unmarshal(raw, &decMap) == nil {
			if msgAcct, ok := decMap["account"].(string); ok && msgAcct != "" && caller.AccountID != "" && msgAcct != caller.AccountID {
				writeSTSXML(w, http.StatusForbidden, `<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>InvalidAuthorizationMessageException</Code><Message>Encoded authorization message belongs to another account</Message></Error><RequestId>req-sts</RequestId></ErrorResponse>`)
				return true
			}
		}
		writeSTSXML(w, http.StatusOK, fmt.Sprintf(
			`<DecodeAuthorizationMessageResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><DecodeAuthorizationMessageResult><DecodedMessage>%s</DecodedMessage></DecodeAuthorizationMessageResult></DecodeAuthorizationMessageResponse>`,
			xmlEsc(string(raw)),
		))
		return true

	case "AssumeRoleWithWebIdentity":
		roleARN := r.Form.Get("RoleArn")
		token := r.Form.Get("WebIdentityToken")
		sessName := r.Form.Get("RoleSessionName")
		if sessName == "" {
			sessName = "web-identity-session"
		}
		dur, _ := strconv.Atoi(r.Form.Get("DurationSeconds"))
		if dur <= 0 {
			dur = 3600
		} else if dur > 43200 {
			dur = 43200
		}
		parts := strings.Split(token, ".")
		if len(parts) != 3 || parts[2] == "" {
			writeSTSXML(w, http.StatusBadRequest, `<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>InvalidIdentityToken</Code><Message>WebIdentityToken must be a 3-part JWT</Message></Error><RequestId>req-sts</RequestId></ErrorResponse>`)
			return true
		}
		payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
		if err != nil {
			writeSTSXML(w, http.StatusBadRequest, `<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>InvalidIdentityToken</Code><Message>Invalid JWT payload encoding</Message></Error><RequestId>req-sts</RequestId></ErrorResponse>`)
			return true
		}
		var claims struct {
			Iss string `json:"iss"`
			Sub string `json:"sub"`
			Aud any    `json:"aud"`
			Exp int64  `json:"exp"`
			Nbf int64  `json:"nbf"`
			Iat int64  `json:"iat"`
		}
		if err := json.Unmarshal(payloadBytes, &claims); err != nil || claims.Iss == "" {
			writeSTSXML(w, http.StatusBadRequest, `<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>InvalidIdentityToken</Code><Message>Invalid JWT claims (iss required)</Message></Error><RequestId>req-sts</RequestId></ErrorResponse>`)
			return true
		}
		nowUnix := time.Now().UTC().Unix()
		if claims.Exp <= 0 || nowUnix > claims.Exp+jwtClockSkewSeconds {
			writeSTSXML(w, http.StatusForbidden, `<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>ExpiredTokenException</Code><Message>WebIdentityToken has expired or is missing exp</Message></Error><RequestId>req-sts</RequestId></ErrorResponse>`)
			return true
		}
		if claims.Nbf > 0 && nowUnix+jwtClockSkewSeconds < claims.Nbf {
			writeSTSXML(w, http.StatusForbidden, `<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>InvalidIdentityToken</Code><Message>WebIdentityToken is not yet valid (nbf)</Message></Error><RequestId>req-sts</RequestId></ErrorResponse>`)
			return true
		}
		if claims.Iat > 0 && nowUnix+jwtClockSkewSeconds < claims.Iat {
			writeSTSXML(w, http.StatusForbidden, `<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>InvalidIdentityToken</Code><Message>WebIdentityToken issued in the future (iat)</Message></Error><RequestId>req-sts</RequestId></ErrorResponse>`)
			return true
		}
		role, err := s.iamStore.GetPrincipal(r.Context(), caller.SessionID, roleARN)
		if err != nil || role == nil {
			writeSTSXML(w, http.StatusForbidden, `<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>AccessDenied</Code><Message>role not found</Message></Error><RequestId>req-sts</RequestId></ErrorResponse>`)
			return true
		}
		if !s.isAccountActive(r.Context(), caller.SessionID, role.AccountID) {
			writeSTSXML(w, http.StatusForbidden, fmt.Sprintf(`<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>AccessDenied</Code><Message>Account %s is suspended or inactive</Message></Error><RequestId>req-sts</RequestId></ErrorResponse>`, xmlEsc(role.AccountID)))
			return true
		}
		u, err := url.Parse(claims.Iss)
		if err != nil || u.Host == "" || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			writeSTSXML(w, http.StatusBadRequest, `<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>InvalidIdentityToken</Code><Message>invalid issuer URL (must use https://)</Message></Error><RequestId>req-sts</RequestId></ErrorResponse>`)
			return true
		}
		hostPath := u.Host + strings.TrimRight(u.Path, "/")
		oidcARN := fmt.Sprintf("arn:aws:iam::%s:oidc-provider/%s", role.AccountID, hostPath)
		oidcP, _ := s.iamStore.GetPrincipal(r.Context(), caller.SessionID, oidcARN)
		if oidcP == nil || oidcP.OIDC == nil {
			writeSTSXML(w, http.StatusForbidden, fmt.Sprintf(`<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>AccessDenied</Code><Message>OIDC provider %s not registered in account %s</Message></Error><RequestId>req-sts</RequestId></ErrorResponse>`, xmlEsc(oidcARN), xmlEsc(role.AccountID)))
			return true
		}
		if regURL, rErr := url.Parse(oidcP.OIDC.URL); rErr != nil || !strings.EqualFold(regURL.Scheme, "https") {
			writeSTSXML(w, http.StatusForbidden, `<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>AccessDenied</Code><Message>Token issuer scheme does not match registered HTTPS OIDC provider</Message></Error><RequestId>req-sts</RequestId></ErrorResponse>`)
			return true
		}
		if oidcP.OIDC.PublicKeyPEM != "" {
			if err := verifyRS256JWT(parts, oidcP.OIDC.PublicKeyPEM); err != nil {
				writeSTSXML(w, http.StatusForbidden, fmt.Sprintf(`<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>InvalidIdentityToken</Code><Message>%s</Message></Error><RequestId>req-sts</RequestId></ErrorResponse>`, xmlEsc(err.Error())))
				return true
			}
		}
		audStr := ""
		var auds []string
		switch v := claims.Aud.(type) {
		case string:
			if v != "" {
				audStr = v
				auds = []string{v}
			}
		case []any:
			for _, it := range v {
				if sVal, ok := it.(string); ok && sVal != "" {
					if audStr == "" {
						audStr = sVal
					}
					auds = append(auds, sVal)
				}
			}
		}
		if len(oidcP.OIDC.ClientIDList) == 0 {
			writeSTSXML(w, http.StatusForbidden, `<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>AccessDenied</Code><Message>OIDC provider has no registered client IDs</Message></Error><RequestId>req-sts</RequestId></ErrorResponse>`)
			return true
		}
		matched := false
		for _, a := range auds {
			for _, cid := range oidcP.OIDC.ClientIDList {
				if a == cid {
					audStr = a
					matched = true
					break
				}
			}
			if matched {
				break
			}
		}
		if !matched {
			writeSTSXML(w, http.StatusForbidden, `<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>AccessDenied</Code><Message>Token audience does not match any registered client ID for this OIDC provider</Message></Error><RequestId>req-sts</RequestId></ErrorResponse>`)
			return true
		}
		ctxMap := map[string]string{
			hostPath + ":sub": claims.Sub,
			hostPath + ":aud": audStr,
		}
		if !iam.EvaluateFederatedTrustPolicy(role.TrustPolicy, oidcARN, "sts:AssumeRoleWithWebIdentity", ctxMap) {
			writeSTSXML(w, http.StatusForbidden, fmt.Sprintf(`<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>AccessDenied</Code><Message>Not authorized to perform sts:AssumeRoleWithWebIdentity for %s</Message></Error><RequestId>req-sts</RequestId></ErrorResponse>`, xmlEsc(roleARN)))
			return true
		}
		if !roleSessionNameRE.MatchString(sessName) {
			writeSTSXML(w, http.StatusBadRequest, `<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>ValidationError</Code><Message>RoleSessionName must match ^[\w+=,.@-]{2,64}$</Message></Error><RequestId>req-sts</RequestId></ErrorResponse>`)
			return true
		}
		var sessPol *iam.PolicyDoc
		if polStr := r.Form.Get("Policy"); polStr != "" {
			var p iam.PolicyDoc
			if err := json.Unmarshal([]byte(polStr), &p); err != nil {
				writeSTSXML(w, http.StatusBadRequest, `<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>MalformedPolicyDocument</Code><Message>`+xmlEsc(err.Error())+`</Message></Error><RequestId>req-sts</RequestId></ErrorResponse>`)
				return true
			}
			sessPol = &p
		}
		assumedARN := fmt.Sprintf("arn:aws:sts::%s:assumed-role/%s/%s", role.AccountID, role.Name, sessName)
		id := &CallerIdentity{
			SessionID:       caller.SessionID,
			AccountID:       role.AccountID,
			PrincipalARN:    assumedARN,
			AccessKeyID:     randKey("ASIA", 8),
			SecretAccessKey: randKey("", 20),
			SessionToken:    randKey("FwoG", 28),
			SessionPolicy:   sessPol,
			ExpiresAt:       time.Now().UTC().Add(time.Duration(dur) * time.Second),
		}
		_ = s.storeIdentity(r.Context(), id)
		writeSTSXML(w, http.StatusOK, fmt.Sprintf(
			`<AssumeRoleWithWebIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><AssumeRoleWithWebIdentityResult><Credentials><AccessKeyId>%s</AccessKeyId><SecretAccessKey>%s</SecretAccessKey><SessionToken>%s</SessionToken><Expiration>%s</Expiration></Credentials><SubjectFromWebIdentityToken>%s</SubjectFromWebIdentityToken><AssumedRoleUser><AssumedRoleId>%s</AssumedRoleId><Arn>%s</Arn></AssumedRoleUser><Provider>%s</Provider><Audience>%s</Audience></AssumeRoleWithWebIdentityResult></AssumeRoleWithWebIdentityResponse>`,
			xmlEsc(id.AccessKeyID), xmlEsc(id.SecretAccessKey), xmlEsc(id.SessionToken), id.ExpiresAt.Format(time.RFC3339),
			xmlEsc(claims.Sub), xmlEsc(id.AccessKeyID), xmlEsc(id.PrincipalARN), xmlEsc(oidcARN), xmlEsc(audStr),
		))
		return true

	case "GetFederationToken":
		name := strings.TrimSpace(r.Form.Get("Name"))
		if name == "" {
			writeSTSXML(w, http.StatusBadRequest, `<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>ValidationError</Code><Message>Name is required</Message></Error><RequestId>req-sts</RequestId></ErrorResponse>`)
			return true
		}
		dur, _ := strconv.Atoi(r.Form.Get("DurationSeconds"))
		if dur <= 0 {
			dur = 43200
		} else if dur < 900 {
			dur = 900
		} else if dur > 129600 {
			dur = 129600
		}
		var sessPol *iam.PolicyDoc
		if polStr := r.Form.Get("Policy"); polStr != "" {
			var p iam.PolicyDoc
			if err := json.Unmarshal([]byte(polStr), &p); err != nil {
				writeSTSXML(w, http.StatusBadRequest, `<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>MalformedPolicyDocument</Code><Message>`+xmlEsc(err.Error())+`</Message></Error><RequestId>req-sts</RequestId></ErrorResponse>`)
				return true
			}
			sessPol = &p
		} else {
			// In real AWS, GetFederationToken without Policy/PolicyArns yields implicit deny on all actions.
			sessPol = &iam.PolicyDoc{Version: "2012-10-17"}
		}
		parentARN := caller.PrincipalARN
		if caller.ParentPrincipalARN != "" {
			parentARN = caller.ParentPrincipalARN
		}
		fedARN := fmt.Sprintf("arn:aws:sts::%s:federated-user/%s", caller.AccountID, name)
		id := &CallerIdentity{
			SessionID:          caller.SessionID,
			AccountID:          caller.AccountID,
			PrincipalARN:       fedARN,
			ParentPrincipalARN: parentARN,
			AccessKeyID:        randKey("ASIA", 8),
			SecretAccessKey:    randKey("", 20),
			SessionToken:       randKey("FwoG", 24),
			SessionPolicy:      sessPol,
			ExpiresAt:          time.Now().UTC().Add(time.Duration(dur) * time.Second),
		}
		_ = s.storeIdentity(r.Context(), id)
		writeSTSXML(w, http.StatusOK, fmt.Sprintf(
			`<GetFederationTokenResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetFederationTokenResult><Credentials><AccessKeyId>%s</AccessKeyId><SecretAccessKey>%s</SecretAccessKey><SessionToken>%s</SessionToken><Expiration>%s</Expiration></Credentials><FederatedUser><FederatedUserId>%s:%s</FederatedUserId><Arn>%s</Arn></FederatedUser></GetFederationTokenResult></GetFederationTokenResponse>`,
			xmlEsc(id.AccessKeyID), xmlEsc(id.SecretAccessKey), xmlEsc(id.SessionToken), id.ExpiresAt.Format(time.RFC3339),
			xmlEsc(caller.AccountID), xmlEsc(name), xmlEsc(fedARN),
		))
		return true
	}
	return false
}

func verifyRS256JWT(parts []string, pubKeyPEM string) error {
	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return fmt.Errorf("invalid JWT header encoding")
	}
	var hdr struct {
		Alg string `json:"alg"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil || hdr.Alg != "RS256" {
		return fmt.Errorf("JWT alg must be RS256")
	}
	block, _ := pem.Decode([]byte(pubKeyPEM))
	if block == nil {
		return fmt.Errorf("invalid OIDC public key PEM")
	}
	var rsaPub *rsa.PublicKey
	if k, err := x509.ParsePKIXPublicKey(block.Bytes); err == nil {
		var ok bool
		rsaPub, ok = k.(*rsa.PublicKey)
		if !ok {
			return fmt.Errorf("OIDC public key is not RSA")
		}
	} else if k1, err1 := x509.ParsePKCS1PublicKey(block.Bytes); err1 == nil {
		rsaPub = k1
	} else {
		return fmt.Errorf("failed parsing OIDC RSA public key")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return fmt.Errorf("invalid JWT signature encoding")
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(rsaPub, crypto.SHA256, sum[:], sig); err != nil {
		return fmt.Errorf("invalid JWT signature")
	}
	return nil
}
