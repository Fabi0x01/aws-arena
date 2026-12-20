package securityhub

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

func (s *Store) Put(ctx context.Context, sid, acct, reg, kind, key string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	_, err = s.db.WriteDB().ExecContext(ctx,
		`INSERT INTO sechub_state (session_id, account_id, region, kind, key, data_json, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(session_id, account_id, region, kind, key)
		 DO UPDATE SET data_json=excluded.data_json, updated_at=excluded.updated_at`,
		sid, acct, reg, kind, key, string(raw), nowStr(),
	)
	return err
}

func (s *Store) Get(ctx context.Context, sid, acct, reg, kind, key string, out any) (bool, error) {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json FROM sechub_state WHERE session_id=? AND account_id=? AND region=? AND kind=? AND key=?`,
		sid, acct, reg, kind, key,
	).Scan(&raw)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(raw), out)
}

func (s *Store) List(ctx context.Context, sid, acct, reg, kind string) ([]json.RawMessage, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT data_json FROM sechub_state WHERE session_id=? AND account_id=? AND region=? AND kind=? ORDER BY key ASC`,
		sid, acct, reg, kind,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]json.RawMessage, 0)
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) == nil {
			out = append(out, json.RawMessage(raw))
		}
	}
	return out, rows.Err()
}

func (s *Store) Delete(ctx context.Context, sid, acct, reg, kind, key string) error {
	_, err := s.db.WriteDB().ExecContext(ctx,
		`DELETE FROM sechub_state WHERE session_id=? AND account_id=? AND region=? AND kind=? AND key=?`,
		sid, acct, reg, kind, key,
	)
	return err
}
