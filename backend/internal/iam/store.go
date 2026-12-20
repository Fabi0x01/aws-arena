package iam

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

type Store struct {
	db *db.Store
}

func NewStore(d *db.Store) *Store {
	return &Store{db: d}
}

func nowStr() string {
	return time.Now().UTC().Format(time.RFC3339)
}

func (s *Store) savePrincipal(ctx context.Context, sessionID string, p Principal) error {
	if p.InlinePolicies == nil {
		p.InlinePolicies = map[string]PolicyDoc{}
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = s.db.DB().ExecContext(ctx,
		`INSERT INTO iam_principals (session_id, account_id, arn, kind, name, data_json, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(session_id, arn) DO UPDATE SET data_json=excluded.data_json`,
		sessionID, p.AccountID, p.ARN, p.Kind, p.Name, string(raw), nowStr(),
	)
	return err
}

func (s *Store) GetPrincipal(ctx context.Context, sessionID, arn string) (*Principal, error) {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json FROM iam_principals WHERE session_id=? AND arn=?`, sessionID, arn,
	).Scan(&raw)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p Principal
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, err
	}
	if p.InlinePolicies == nil {
		p.InlinePolicies = map[string]PolicyDoc{}
	}
	return &p, nil
}

// ResolveRoleARN returns the exact ARN for roleName in accountID, falling back
// to path-qualified roles (e.g., /aws-reserved/sso.amazonaws.com/AWSReservedSSO_...)
// when the root-path ARN does not exist.
func (s *Store) ResolveRoleARN(ctx context.Context, sessionID, accountID, roleName string) string {
	exact := fmt.Sprintf("arn:aws:iam::%s:role/%s", accountID, roleName)
	var arn string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT arn FROM iam_principals WHERE session_id=? AND arn=?`, sessionID, exact,
	).Scan(&arn)
	if err == nil && arn != "" {
		return arn
	}
	err = s.db.ReadDB().QueryRowContext(ctx,
		`SELECT arn FROM iam_principals WHERE session_id=? AND account_id=? AND kind='role' AND name=? LIMIT 1`,
		sessionID, accountID, roleName,
	).Scan(&arn)
	if err == nil && arn != "" {
		return arn
	}
	return exact
}

func (s *Store) ListPrincipalsByAccount(ctx context.Context, sessionID, accountID, kind string) ([]Principal, error) {
	q := `SELECT data_json FROM iam_principals WHERE session_id=? AND account_id=?`
	args := []any{sessionID, accountID}
	if kind != "" {
		q += ` AND kind=?`
		args = append(args, kind)
	}
	rows, err := s.db.ReadDB().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Principal
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var p Principal
		if err := json.Unmarshal([]byte(raw), &p); err == nil {
			out = append(out, p)
		}
	}
	return out, rows.Err()
}

func (s *Store) ListPrincipals(ctx context.Context, sessionID, kind string) ([]Principal, error) {
	q := `SELECT data_json FROM iam_principals WHERE session_id=?`
	args := []any{sessionID}
	if kind != "" {
		q += ` AND kind=?`
		args = append(args, kind)
	}
	rows, err := s.db.ReadDB().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Principal
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var p Principal
		if err := json.Unmarshal([]byte(raw), &p); err == nil {
			out = append(out, p)
		}
	}
	return out, rows.Err()
}

func (s *Store) CreateUser(ctx context.Context, sessionID, accountID, name string) (string, error) {
	arn := fmt.Sprintf("arn:aws:iam::%s:user/%s", accountID, name)
	err := s.savePrincipal(ctx, sessionID, Principal{ARN: arn, AccountID: accountID, Kind: "user", Name: name})
	return arn, err
}

func (s *Store) CreateGroup(ctx context.Context, sessionID, accountID, name string) (string, error) {
	arn := fmt.Sprintf("arn:aws:iam::%s:group/%s", accountID, name)
	err := s.savePrincipal(ctx, sessionID, Principal{ARN: arn, AccountID: accountID, Kind: "group", Name: name})
	return arn, err
}

func (s *Store) CreateRole(ctx context.Context, sessionID, accountID, name string, trust PolicyDoc) (string, error) {
	return s.CreateRoleWithPath(ctx, sessionID, accountID, "/", name, trust)
}

func (s *Store) CreateRoleWithPath(ctx context.Context, sessionID, accountID, rolePath, name string, trust PolicyDoc) (string, error) {
	if rolePath == "" {
		rolePath = "/"
	}
	if rolePath[0] != '/' {
		rolePath = "/" + rolePath
	}
	if rolePath[len(rolePath)-1] != '/' {
		rolePath += "/"
	}
	arn := fmt.Sprintf("arn:aws:iam::%s:role%s%s", accountID, rolePath, name)
	t := trust
	err := s.savePrincipal(ctx, sessionID, Principal{ARN: arn, AccountID: accountID, Kind: "role", Name: name, TrustPolicy: &t})
	return arn, err
}

func (s *Store) CreateInstanceProfile(ctx context.Context, sessionID, accountID, name string) (string, error) {
	arn := fmt.Sprintf("arn:aws:iam::%s:instance-profile/%s", accountID, name)
	err := s.savePrincipal(ctx, sessionID, Principal{ARN: arn, AccountID: accountID, Kind: "instance-profile", Name: name})
	return arn, err
}

func (s *Store) DeletePrincipal(ctx context.Context, sessionID, arn string) error {
	_, err := s.db.DB().ExecContext(ctx, `DELETE FROM iam_principals WHERE session_id=? AND arn=?`, sessionID, arn)
	return err
}

func (s *Store) AddUserToGroup(ctx context.Context, sessionID, userARN, groupARN string) error {
	p, err := s.GetPrincipal(ctx, sessionID, userARN)
	if err != nil || p == nil {
		return fmt.Errorf("user not found: %s", userARN)
	}
	p.Groups = appendUnique(p.Groups, groupARN)
	return s.savePrincipal(ctx, sessionID, *p)
}

func (s *Store) RemoveUserFromGroup(ctx context.Context, sessionID, userARN, groupARN string) error {
	p, err := s.GetPrincipal(ctx, sessionID, userARN)
	if err != nil || p == nil {
		return fmt.Errorf("user not found: %s", userARN)
	}
	p.Groups = removeItem(p.Groups, groupARN)
	return s.savePrincipal(ctx, sessionID, *p)
}

func (s *Store) AddRoleToInstanceProfile(ctx context.Context, sessionID, profileARN, roleARN string) error {
	p, err := s.GetPrincipal(ctx, sessionID, profileARN)
	if err != nil || p == nil {
		return fmt.Errorf("instance profile not found: %s", profileARN)
	}
	p.Roles = []string{roleARN}
	return s.savePrincipal(ctx, sessionID, *p)
}

func (s *Store) RemoveRoleFromInstanceProfile(ctx context.Context, sessionID, profileARN, roleARN string) error {
	p, err := s.GetPrincipal(ctx, sessionID, profileARN)
	if err != nil || p == nil {
		return fmt.Errorf("instance profile not found: %s", profileARN)
	}
	p.Roles = removeItem(p.Roles, roleARN)
	return s.savePrincipal(ctx, sessionID, *p)
}

func (s *Store) UpdateTrustPolicy(ctx context.Context, sessionID, roleARN string, trust PolicyDoc) error {
	p, err := s.GetPrincipal(ctx, sessionID, roleARN)
	if err != nil || p == nil {
		return fmt.Errorf("role not found: %s", roleARN)
	}
	t := trust
	p.TrustPolicy = &t
	return s.savePrincipal(ctx, sessionID, *p)
}

func (s *Store) PutInlinePolicy(ctx context.Context, sessionID, principalARN, policyName string, doc PolicyDoc) error {
	p, err := s.GetPrincipal(ctx, sessionID, principalARN)
	if err != nil || p == nil {
		return fmt.Errorf("principal not found: %s", principalARN)
	}
	p.InlinePolicies[policyName] = doc
	return s.savePrincipal(ctx, sessionID, *p)
}

func (s *Store) DeleteInlinePolicy(ctx context.Context, sessionID, principalARN, policyName string) error {
	p, err := s.GetPrincipal(ctx, sessionID, principalARN)
	if err != nil || p == nil {
		return fmt.Errorf("principal not found: %s", principalARN)
	}
	if _, ok := p.InlinePolicies[policyName]; !ok {
		return fmt.Errorf("inline policy not found: %s", policyName)
	}
	delete(p.InlinePolicies, policyName)
	return s.savePrincipal(ctx, sessionID, *p)
}

func (s *Store) AttachManagedPolicy(ctx context.Context, sessionID, principalARN, policyARN string) error {
	p, err := s.GetPrincipal(ctx, sessionID, principalARN)
	if err != nil || p == nil {
		return fmt.Errorf("principal not found: %s", principalARN)
	}
	p.AttachedPolicies = appendUnique(p.AttachedPolicies, policyARN)
	return s.savePrincipal(ctx, sessionID, *p)
}

func (s *Store) DetachManagedPolicy(ctx context.Context, sessionID, principalARN, policyARN string) error {
	p, err := s.GetPrincipal(ctx, sessionID, principalARN)
	if err != nil || p == nil {
		return fmt.Errorf("principal not found: %s", principalARN)
	}
	p.AttachedPolicies = removeItem(p.AttachedPolicies, policyARN)
	return s.savePrincipal(ctx, sessionID, *p)
}

func (s *Store) SetPermissionsBoundary(ctx context.Context, sessionID, principalARN, policyARN string) error {
	p, err := s.GetPrincipal(ctx, sessionID, principalARN)
	if err != nil || p == nil {
		return fmt.Errorf("principal not found: %s", principalARN)
	}
	p.PermissionsBoundary = policyARN
	return s.savePrincipal(ctx, sessionID, *p)
}

func (s *Store) DeletePolicy(ctx context.Context, sessionID, accountID, policyARN string) error {
	principals, err := s.ListPrincipalsByAccount(ctx, sessionID, accountID, "")
	if err != nil {
		return err
	}
	for _, p := range principals {
		if p.PermissionsBoundary == policyARN {
			return fmt.Errorf("DeleteConflict: cannot delete policy %s while used as permissions boundary for %s", policyARN, p.ARN)
		}
		for _, a := range p.AttachedPolicies {
			if a == policyARN {
				return fmt.Errorf("DeleteConflict: cannot delete policy %s while attached to %s", policyARN, p.ARN)
			}
		}
	}
	res, err := s.db.DB().ExecContext(ctx, `DELETE FROM iam_policies WHERE session_id=? AND account_id=? AND arn=?`, sessionID, accountID, policyARN)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("policy not found: %s", policyARN)
	}
	return nil
}

func (s *Store) CreatePolicy(ctx context.Context, sessionID, accountID, name string, doc PolicyDoc) (string, error) {
	arn := fmt.Sprintf("arn:aws:iam::%s:policy/%s", accountID, name)
	raw, err := json.Marshal(doc)
	if err != nil {
		return "", err
	}
	res, err := s.db.DB().ExecContext(ctx,
		`INSERT INTO iam_policies (session_id, account_id, arn, name, document_json, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(session_id, arn) DO NOTHING`,
		sessionID, accountID, arn, name, string(raw), nowStr(),
	)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", fmt.Errorf("EntityAlreadyExists: A policy called %s already exists", name)
	}
	return arn, nil
}

func (s *Store) GetPolicy(ctx context.Context, sessionID, arn string) (*ManagedPolicy, error) {
	if IsAWSManagedPolicyARN(arn) {
		p, _ := LookupAWSManagedPolicy(arn)
		return p, nil
	}
	var acct, name, raw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT account_id, name, document_json FROM iam_policies WHERE session_id=? AND arn=?`, sessionID, arn,
	).Scan(&acct, &name, &raw)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var doc PolicyDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return nil, err
	}
	return &ManagedPolicy{ARN: arn, AccountID: acct, Name: name, Document: doc}, nil
}

func (s *Store) ListPoliciesByAccount(ctx context.Context, sessionID, accountID string) ([]ManagedPolicy, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT account_id, arn, name, document_json FROM iam_policies WHERE session_id=? AND account_id=?`, sessionID, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ManagedPolicy
	for rows.Next() {
		var acct, arn, name, raw string
		if err := rows.Scan(&acct, &arn, &name, &raw); err != nil {
			return nil, err
		}
		var doc PolicyDoc
		_ = json.Unmarshal([]byte(raw), &doc)
		out = append(out, ManagedPolicy{ARN: arn, AccountID: acct, Name: name, Document: doc})
	}
	return out, rows.Err()
}

func (s *Store) ListPolicies(ctx context.Context, sessionID string) ([]ManagedPolicy, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT account_id, arn, name, document_json FROM iam_policies WHERE session_id=?`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ManagedPolicy
	for rows.Next() {
		var acct, arn, name, raw string
		if err := rows.Scan(&acct, &arn, &name, &raw); err != nil {
			return nil, err
		}
		var doc PolicyDoc
		_ = json.Unmarshal([]byte(raw), &doc)
		out = append(out, ManagedPolicy{ARN: arn, AccountID: acct, Name: name, Document: doc})
	}
	return out, rows.Err()
}

func (s *Store) SetResourcePolicy(ctx context.Context, sessionID, resourceARN string, doc PolicyDoc) error {
	raw, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	_, err = s.db.DB().ExecContext(ctx,
		`INSERT INTO resource_policies (session_id, resource_arn, document_json, updated_at)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(session_id, resource_arn) DO UPDATE SET document_json=excluded.document_json, updated_at=excluded.updated_at`,
		sessionID, resourceARN, string(raw), nowStr(),
	)
	return err
}

func (s *Store) GetResourcePolicy(ctx context.Context, sessionID, resourceARN string) (*PolicyDoc, error) {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT document_json FROM resource_policies WHERE session_id=? AND resource_arn=?`, sessionID, resourceARN,
	).Scan(&raw)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var doc PolicyDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return nil, err
	}
	return &doc, nil
}

func (s *Store) DeleteResourcePolicy(ctx context.Context, sessionID, resourceARN string) error {
	_, err := s.db.DB().ExecContext(ctx, `DELETE FROM resource_policies WHERE session_id=? AND resource_arn=?`, sessionID, resourceARN)
	return err
}

func (s *Store) ListResourcePolicies(ctx context.Context, sessionID string) (map[string]PolicyDoc, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT resource_arn, document_json FROM resource_policies WHERE session_id=?`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]PolicyDoc{}
	for rows.Next() {
		var arn, raw string
		if err := rows.Scan(&arn, &raw); err != nil {
			return nil, err
		}
		var doc PolicyDoc
		if err := json.Unmarshal([]byte(raw), &doc); err == nil {
			out[arn] = doc
		}
	}
	return out, rows.Err()
}

func appendUnique(slice []string, val string) []string {
	for _, x := range slice {
		if x == val {
			return slice
		}
	}
	return append(slice, val)
}

func removeItem(slice []string, val string) []string {
	out := make([]string, 0, len(slice))
	for _, x := range slice {
		if x != val {
			out = append(out, x)
		}
	}
	return out
}
