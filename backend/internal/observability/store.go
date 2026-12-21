package observability

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

// Store wraps a session/account/region/kind/id SQLite resource table.
type Store struct {
	db    *db.Store
	table string
}

func NewStore(d *db.Store, table string) *Store {
	return &Store{db: d, table: table}
}

func (s *Store) Put(ctx context.Context, sid, acct, reg, kind, id string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err = s.db.DB().ExecContext(ctx, `
		INSERT INTO `+s.table+` (session_id, account_id, region, kind, id, data_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, account_id, region, kind, id) DO UPDATE SET
			data_json=excluded.data_json,
			updated_at=excluded.updated_at`,
		sid, acct, reg, kind, id, string(raw), now,
	)
	return err
}

func (s *Store) Get(ctx context.Context, sid, acct, reg, kind, id string, out any) (bool, error) {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx, `
		SELECT data_json FROM `+s.table+`
		WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id,
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(raw), out)
}

func (s *Store) Delete(ctx context.Context, sid, acct, reg, kind, id string) error {
	_, err := s.db.DB().ExecContext(ctx, `
		DELETE FROM `+s.table+`
		WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id,
	)
	return err
}

func ListTyped[T any](ctx context.Context, s *Store, sid, acct, reg, kind string) ([]T, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if reg != "" {
		rows, err = s.db.ReadDB().QueryContext(ctx, `
			SELECT data_json FROM `+s.table+`
			WHERE session_id=? AND account_id=? AND region=? AND kind=?
			ORDER BY id`, sid, acct, reg, kind)
	} else {
		rows, err = s.db.ReadDB().QueryContext(ctx, `
			SELECT data_json FROM `+s.table+`
			WHERE session_id=? AND account_id=? AND kind=?
			ORDER BY id`, sid, acct, kind)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]T, 0)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var item T
		if json.Unmarshal([]byte(raw), &item) == nil {
			out = append(out, item)
		}
	}
	return out, rows.Err()
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON11(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSON11Err(w http.ResponseWriter, status int, code, msg string) {
	writeJSON11(w, status, map[string]string{"__type": code, "message": msg})
}

func writeRESTJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeRESTJSONErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("X-Amzn-Errortype", code)
	writeRESTJSON(w, status, map[string]string{"message": msg})
}
