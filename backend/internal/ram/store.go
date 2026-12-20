package ram

import (
	"context"
	"database/sql"
	"encoding/json"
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

func (s *Store) PutShare(ctx context.Context, sid, acct, reg string, rs ResourceShare) error {
	raw, err := json.Marshal(rs)
	if err != nil {
		return err
	}
	_, err = s.db.WriteDB().ExecContext(ctx,
		`INSERT INTO ram_resource_shares (session_id, account_id, region, share_arn, data_json, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(session_id, share_arn)
		 DO UPDATE SET data_json=excluded.data_json, updated_at=excluded.updated_at`,
		sid, acct, reg, rs.ResourceShareArn, string(raw), nowStr(),
	)
	return err
}

func (s *Store) GetShare(ctx context.Context, sid, shareARN string) (*ResourceShare, error) {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json FROM ram_resource_shares WHERE session_id=? AND share_arn=?`, sid, shareARN).Scan(&raw)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rs ResourceShare
	if err := json.Unmarshal([]byte(raw), &rs); err != nil {
		return nil, err
	}
	return &rs, nil
}

func (s *Store) ListShares(ctx context.Context, sid, acct, reg string) ([]ResourceShare, error) {
	q := `SELECT data_json FROM ram_resource_shares WHERE session_id=?`
	args := []any{sid}
	if acct != "" {
		q += ` AND account_id=?`
		args = append(args, acct)
	}
	if reg != "" {
		q += ` AND region=?`
		args = append(args, reg)
	}
	rows, err := s.db.ReadDB().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ResourceShare, 0)
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) != nil {
			continue
		}
		var rs ResourceShare
		if json.Unmarshal([]byte(raw), &rs) == nil {
			out = append(out, rs)
		}
	}
	return out, rows.Err()
}

func (s *Store) DeleteShare(ctx context.Context, sid, shareARN string) error {
	_, _ = s.db.WriteDB().ExecContext(ctx, `DELETE FROM ram_associations WHERE session_id=? AND share_arn=?`, sid, shareARN)
	_, err := s.db.WriteDB().ExecContext(ctx, `DELETE FROM ram_resource_shares WHERE session_id=? AND share_arn=?`, sid, shareARN)
	return err
}

func (s *Store) PutAssociation(ctx context.Context, sid, shareARN, assocType, entity, resourceType string) error {
	_, err := s.db.WriteDB().ExecContext(ctx,
		`INSERT INTO ram_associations (session_id, share_arn, association_type, associated_entity, resource_type, status, created_at)
		 VALUES (?, ?, ?, ?, ?, 'ASSOCIATED', ?)
		 ON CONFLICT(session_id, share_arn, association_type, associated_entity)
		 DO UPDATE SET status='ASSOCIATED', resource_type=excluded.resource_type`,
		sid, shareARN, assocType, entity, resourceType, nowStr(),
	)
	return err
}

func (s *Store) DeleteAssociation(ctx context.Context, sid, shareARN, assocType, entity string) error {
	_, err := s.db.WriteDB().ExecContext(ctx,
		`DELETE FROM ram_associations WHERE session_id=? AND share_arn=? AND association_type=? AND associated_entity=?`,
		sid, shareARN, assocType, entity,
	)
	return err
}

func (s *Store) ListAssociations(ctx context.Context, sid, shareARN, assocType string) ([]Association, error) {
	q := `SELECT resource_share_arn, associated_entity, association_type, status, resource_type FROM (
		SELECT share_arn AS resource_share_arn, associated_entity, association_type, status, resource_type
		FROM ram_associations WHERE session_id=?`
	args := []any{sid}
	if shareARN != "" {
		q += ` AND share_arn=?`
		args = append(args, shareARN)
	}
	if assocType != "" {
		q += ` AND association_type=?`
		args = append(args, assocType)
	}
	q += `)`
	rows, err := s.db.ReadDB().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Association, 0)
	for rows.Next() {
		var a Association
		if rows.Scan(&a.ResourceShareArn, &a.AssociatedEntity, &a.AssociationType, &a.Status, &a.ResourceType) == nil {
			out = append(out, a)
		}
	}
	return out, rows.Err()
}
