package sts

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
)

type CallerIdentity struct {
	SessionID       string
	AccountID       string
	PrincipalARN    string
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
	SessionPolicy   *iam.PolicyDoc
	ExpiresAt       time.Time
	IsRoot          bool
}

type Service struct {
	db       *db.Store
	iamStore *iam.Store
	eval     *iam.Evaluator

	mu    sync.RWMutex
	vault map[string]*CallerIdentity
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
	_, _ = rand.Read(b)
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
		_, err := s.db.DB().ExecContext(ctx,
			`INSERT INTO sts_sessions (access_key_id, session_id, account_id, principal_arn, secret_access_key, session_token, session_policy_json, is_root, expires_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT(access_key_id) DO UPDATE SET expires_at=excluded.expires_at`,
			id.AccessKeyID, id.SessionID, id.AccountID, id.PrincipalARN, id.SecretAccessKey, id.SessionToken, spJSON, isRoot, id.ExpiresAt.Format(time.RFC3339),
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

// ResolveAccessKey returns the active CallerIdentity if it exists and has not expired.
func (s *Service) ResolveAccessKey(accessKeyID string) (*CallerIdentity, bool) {
	s.mu.RLock()
	id, ok := s.vault[accessKeyID]
	s.mu.RUnlock()
	if !ok {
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
	}
	return false
}
