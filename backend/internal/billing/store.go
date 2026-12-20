package billing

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

func (s *Store) PutBudget(ctx context.Context, sid, acct string, b Budget, notifs []NotificationEntry) error {
	if notifs == nil {
		notifs = []NotificationEntry{}
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	nRaw, err := json.Marshal(notifs)
	if err != nil {
		return err
	}
	_, err = s.db.WriteDB().ExecContext(ctx,
		`INSERT INTO billing_budgets (session_id, account_id, budget_name, data_json, notifications_json, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(session_id, account_id, budget_name)
		 DO UPDATE SET data_json=excluded.data_json, notifications_json=excluded.notifications_json, updated_at=excluded.updated_at`,
		sid, acct, b.BudgetName, string(raw), string(nRaw), nowStr(),
	)
	return err
}

func (s *Store) GetBudget(ctx context.Context, sid, acct, name string) (*Budget, []NotificationEntry, error) {
	var raw, nRaw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json, notifications_json FROM billing_budgets WHERE session_id=? AND account_id=? AND budget_name=?`,
		sid, acct, name,
	).Scan(&raw, &nRaw)
	if err == sql.ErrNoRows {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var b Budget
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		return nil, nil, err
	}
	var notifs []NotificationEntry
	if nRaw != "" {
		_ = json.Unmarshal([]byte(nRaw), &notifs)
	}
	return &b, notifs, nil
}

func (s *Store) ListBudgets(ctx context.Context, sid, acct string) ([]Budget, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT data_json FROM billing_budgets WHERE session_id=? AND (?='' OR account_id=?) ORDER BY budget_name ASC`,
		sid, acct, acct,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Budget, 0)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var b Budget
		if json.Unmarshal([]byte(raw), &b) == nil {
			out = append(out, b)
		}
	}
	return out, rows.Err()
}

func (s *Store) DeleteBudget(ctx context.Context, sid, acct, name string) error {
	_, err := s.db.WriteDB().ExecContext(ctx,
		`DELETE FROM billing_budgets WHERE session_id=? AND account_id=? AND budget_name=?`,
		sid, acct, name,
	)
	return err
}
