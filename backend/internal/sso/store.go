package sso

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func nowStr() string {
	return time.Now().UTC().Format(time.RFC3339)
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:4])
}

type Store struct {
	db *db.Store
}

func NewStore(d *db.Store) *Store {
	return &Store{db: d}
}

func (s *Store) ListInstances(ctx context.Context, sid string) ([]Instance, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT instance_arn, identity_store_id, name, status, created_at FROM sso_instances WHERE session_id=? ORDER BY created_at ASC`, sid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Instance
	for rows.Next() {
		var x Instance
		if err := rows.Scan(&x.InstanceArn, &x.IdentityStoreID, &x.Name, &x.Status, &x.CreatedDate); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) PutInstance(ctx context.Context, sid string, inst Instance) error {
	_, err := s.db.WriteDB().ExecContext(ctx,
		`INSERT INTO sso_instances (session_id, instance_arn, identity_store_id, name, status, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(session_id, instance_arn) DO UPDATE SET name=excluded.name, status=excluded.status`,
		sid, inst.InstanceArn, inst.IdentityStoreID, inst.Name, inst.Status, inst.CreatedDate)
	return err
}

func (s *Store) PutPermissionSet(ctx context.Context, sid, instARN string, ps PermissionSet) error {
	raw, err := json.Marshal(ps)
	if err != nil {
		return err
	}
	_, err = s.db.WriteDB().ExecContext(ctx,
		`INSERT INTO sso_permission_sets (session_id, instance_arn, permission_set_arn, name, data_json, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(session_id, permission_set_arn) DO UPDATE SET name=excluded.name, data_json=excluded.data_json`,
		sid, instARN, ps.PermissionSetArn, ps.Name, string(raw), ps.CreatedDate)
	return err
}

func (s *Store) GetPermissionSet(ctx context.Context, sid, psARN string) (*PermissionSet, error) {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json FROM sso_permission_sets WHERE session_id=? AND permission_set_arn=?`, sid, psARN).Scan(&raw)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ps PermissionSet
	if err := json.Unmarshal([]byte(raw), &ps); err != nil {
		return nil, err
	}
	return &ps, nil
}

func (s *Store) ListPermissionSets(ctx context.Context, sid, instARN string) ([]PermissionSet, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT data_json FROM sso_permission_sets WHERE session_id=? AND (?='' OR instance_arn=?) ORDER BY created_at ASC`, sid, instARN, instARN)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PermissionSet
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var ps PermissionSet
		if json.Unmarshal([]byte(raw), &ps) == nil {
			out = append(out, ps)
		}
	}
	return out, rows.Err()
}

func (s *Store) DeletePermissionSet(ctx context.Context, sid, psARN string) error {
	_, err := s.db.WriteDB().ExecContext(ctx, `DELETE FROM sso_permission_sets WHERE session_id=? AND permission_set_arn=?`, sid, psARN)
	return err
}

func (s *Store) PutAssignment(ctx context.Context, sid string, a AccountAssignment) error {
	_, err := s.db.WriteDB().ExecContext(ctx,
		`INSERT INTO sso_account_assignments (session_id, instance_arn, account_id, permission_set_arn, principal_type, principal_id, role_arn, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(session_id, instance_arn, account_id, permission_set_arn, principal_type, principal_id)
		 DO UPDATE SET role_arn=excluded.role_arn`,
		sid, a.InstanceArn, a.AccountID, a.PermissionSetArn, a.PrincipalType, a.PrincipalID, a.RoleArn, a.CreatedDate)
	return err
}

func (s *Store) DeleteAssignment(ctx context.Context, sid, instARN, acctID, psARN, pType, pID string) (string, error) {
	var roleARN string
	_ = s.db.ReadDB().QueryRowContext(ctx,
		`SELECT role_arn FROM sso_account_assignments WHERE session_id=? AND instance_arn=? AND account_id=? AND permission_set_arn=? AND principal_type=? AND principal_id=?`,
		sid, instARN, acctID, psARN, pType, pID).Scan(&roleARN)
	_, err := s.db.WriteDB().ExecContext(ctx,
		`DELETE FROM sso_account_assignments WHERE session_id=? AND instance_arn=? AND account_id=? AND permission_set_arn=? AND principal_type=? AND principal_id=?`,
		sid, instARN, acctID, psARN, pType, pID)
	return roleARN, err
}

func (s *Store) ListAssignments(ctx context.Context, sid, instARN, acctID, psARN string) ([]AccountAssignment, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT instance_arn, account_id, permission_set_arn, principal_type, principal_id, role_arn, created_at
		 FROM sso_account_assignments
		 WHERE session_id=? AND (?='' OR instance_arn=?) AND (?='' OR account_id=?) AND (?='' OR permission_set_arn=?)
		 ORDER BY created_at ASC`, sid, instARN, instARN, acctID, acctID, psARN, psARN)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AccountAssignment
	for rows.Next() {
		var a AccountAssignment
		if err := rows.Scan(&a.InstanceArn, &a.AccountID, &a.PermissionSetArn, &a.PrincipalType, &a.PrincipalID, &a.RoleArn, &a.CreatedDate); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) PutIdentity(ctx context.Context, sid, storeID, id, kind, name string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	_, err = s.db.WriteDB().ExecContext(ctx,
		`INSERT INTO sso_identities (session_id, identity_store_id, id, kind, name, data_json, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(session_id, identity_store_id, id) DO UPDATE SET name=excluded.name, data_json=excluded.data_json`,
		sid, storeID, id, kind, name, string(raw), nowStr())
	return err
}

func (s *Store) GetIdentity(ctx context.Context, sid, storeID, id, kind string, out any) (bool, error) {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json FROM sso_identities WHERE session_id=? AND identity_store_id=? AND id=? AND kind=?`,
		sid, storeID, id, kind).Scan(&raw)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(raw), out)
}

func (s *Store) ListIdentities(ctx context.Context, sid, storeID, kind string) ([]json.RawMessage, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT data_json FROM sso_identities WHERE session_id=? AND identity_store_id=? AND kind=? ORDER BY name ASC`,
		sid, storeID, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []json.RawMessage
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		out = append(out, json.RawMessage(raw))
	}
	return out, rows.Err()
}

func (s *Store) DeleteAssignmentsForPrincipal(ctx context.Context, sid, principalType, principalID string) ([]AccountAssignment, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT instance_arn, account_id, permission_set_arn, principal_type, principal_id, role_arn, created_at
		 FROM sso_account_assignments
		 WHERE session_id=? AND principal_type=? AND principal_id=?`,
		sid, principalType, principalID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var removed []AccountAssignment
	for rows.Next() {
		var a AccountAssignment
		if err := rows.Scan(&a.InstanceArn, &a.AccountID, &a.PermissionSetArn, &a.PrincipalType, &a.PrincipalID, &a.RoleArn, &a.CreatedDate); err != nil {
			return nil, err
		}
		removed = append(removed, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(removed) > 0 {
		if _, err := s.db.WriteDB().ExecContext(ctx,
			`DELETE FROM sso_account_assignments WHERE session_id=? AND principal_type=? AND principal_id=?`,
			sid, principalType, principalID); err != nil {
			return nil, err
		}
	}
	return removed, nil
}

func (s *Store) DeleteIdentity(ctx context.Context, sid, storeID, id, kind string) error {
	_, err := s.db.WriteDB().ExecContext(ctx,
		`DELETE FROM sso_identities WHERE session_id=? AND identity_store_id=? AND id=? AND kind=?`,
		sid, storeID, id, kind)
	if err == nil && kind == "user" {
		_, _ = s.db.WriteDB().ExecContext(ctx, `DELETE FROM sso_memberships WHERE session_id=? AND identity_store_id=? AND member_user_id=?`, sid, storeID, id)
	}
	if err == nil && kind == "group" {
		_, _ = s.db.WriteDB().ExecContext(ctx, `DELETE FROM sso_memberships WHERE session_id=? AND identity_store_id=? AND group_id=?`, sid, storeID, id)
	}
	return err
}

func (s *Store) PutMembership(ctx context.Context, sid string, m GroupMembership) error {
	_, err := s.db.WriteDB().ExecContext(ctx,
		`INSERT INTO sso_memberships (session_id, identity_store_id, membership_id, group_id, member_user_id)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(session_id, identity_store_id, membership_id) DO NOTHING`,
		sid, m.IdentityStoreID, m.MembershipID, m.GroupID, m.MemberUserID)
	return err
}

func (s *Store) DeleteMembership(ctx context.Context, sid, storeID, membershipID string) error {
	_, err := s.db.WriteDB().ExecContext(ctx,
		`DELETE FROM sso_memberships WHERE session_id=? AND identity_store_id=? AND membership_id=?`,
		sid, storeID, membershipID)
	return err
}

func (s *Store) ListMemberships(ctx context.Context, sid, storeID, groupID, userID string) ([]GroupMembership, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT identity_store_id, membership_id, group_id, member_user_id FROM sso_memberships
		 WHERE session_id=? AND identity_store_id=? AND (?='' OR group_id=?) AND (?='' OR member_user_id=?)`,
		sid, storeID, groupID, groupID, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GroupMembership
	for rows.Next() {
		var m GroupMembership
		if err := rows.Scan(&m.IdentityStoreID, &m.MembershipID, &m.GroupID, &m.MemberUserID); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func ssoRoleName(psName, psARN string) string {
	return fmt.Sprintf("AWSReservedSSO_%s_%s", psName, shortHash(psARN))
}
