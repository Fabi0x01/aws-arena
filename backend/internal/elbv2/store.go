package elbv2

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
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

func newID(prefix string) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return prefix + "-" + hex.EncodeToString(b[:])
}

func ownsAccount(resAcct, callerAcct string) bool {
	return resAcct == "" || callerAcct == "" || resAcct == callerAcct
}

func (s *Store) Put(ctx context.Context, sid, acct, reg, kind, id string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	_, err = s.db.DB().ExecContext(ctx,
		`INSERT INTO elbv2_resources (session_id, account_id, region, kind, id, data_json, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(session_id, kind, id) DO UPDATE SET data_json=excluded.data_json, updated_at=excluded.updated_at`,
		sid, acct, reg, kind, id, string(raw), time.Now().UTC().Format(time.RFC3339),
	)
	return err
}

func (s *Store) Get(ctx context.Context, sid, kind, id string, out any) (bool, error) {
	var raw string
	err := s.db.DB().QueryRowContext(ctx,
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
		rows, err = s.db.DB().QueryContext(ctx,
			`SELECT data_json FROM elbv2_resources WHERE session_id=? AND kind=? ORDER BY id`, sid, kind)
	} else {
		rows, err = s.db.DB().QueryContext(ctx,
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
