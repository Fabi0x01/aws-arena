package elbv2

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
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

func newID(prefix string) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return prefix + "-" + hex.EncodeToString(b[:])
}

func ownsAccount(resAcct, callerAcct string) bool {
	return resAcct == "" || callerAcct == "" || resAcct == callerAcct
}

func sameRegion(itemReg, reqReg string) bool {
	return reqReg == "" || itemReg == "" || itemReg == reqReg
}

func (s *Store) Put(ctx context.Context, sid, acct, reg, kind, id string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	res, err := s.db.DB().ExecContext(ctx,
		`INSERT INTO elbv2_resources (session_id, account_id, region, kind, id, data_json, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(session_id, kind, id) DO UPDATE SET
		   account_id=CASE WHEN elbv2_resources.account_id='' THEN excluded.account_id ELSE elbv2_resources.account_id END,
		   region=CASE WHEN elbv2_resources.region='' THEN excluded.region ELSE elbv2_resources.region END,
		   data_json=excluded.data_json,
		   updated_at=excluded.updated_at
		 WHERE (elbv2_resources.account_id = '' OR elbv2_resources.account_id = excluded.account_id)
		   AND (elbv2_resources.region = '' OR elbv2_resources.region = excluded.region)`,
		sid, acct, reg, kind, id, string(raw), time.Now().UTC().Format(time.RFC3339),
	)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return fmt.Errorf("cross-account or cross-region resource overwrite denied for %s/%s", kind, id)
	}
	return nil
}

func (s *Store) Get(ctx context.Context, sid, kind, id string, out any) (bool, error) {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json FROM elbv2_resources WHERE session_id=? AND kind=? AND id=?`,
		sid, kind, id,
	).Scan(&raw)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(raw), out)
}

func (s *Store) Delete(ctx context.Context, sid, kind, id string) error {
	_, err := s.db.DB().ExecContext(ctx,
		`DELETE FROM elbv2_resources WHERE session_id=? AND kind=? AND id=?`,
		sid, kind, id,
	)
	return err
}

func ListByAccount[T any](ctx context.Context, s *Store, sid, acct, kind string) ([]T, error) {
	var rows *sql.Rows
	var err error
	if acct == "" {
		rows, err = s.db.ReadDB().QueryContext(ctx,
			`SELECT data_json FROM elbv2_resources WHERE session_id=? AND kind=? ORDER BY id`, sid, kind)
	} else {
		rows, err = s.db.ReadDB().QueryContext(ctx,
			`SELECT data_json FROM elbv2_resources WHERE session_id=? AND account_id=? AND kind=? ORDER BY id`, sid, acct, kind)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var v T
		if json.Unmarshal([]byte(raw), &v) == nil {
			out = append(out, v)
		}
	}
	return out, rows.Err()
}
