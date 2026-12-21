package ecs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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

func (s *Store) Put(ctx context.Context, sid, acct, reg, kind, id string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.DB().ExecContext(ctx, `
		INSERT INTO ecs_resources (session_id, account_id, region, kind, id, data_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, kind, id) DO UPDATE SET
			account_id=CASE WHEN ecs_resources.account_id='' THEN excluded.account_id ELSE ecs_resources.account_id END,
			region=CASE WHEN ecs_resources.region='' THEN excluded.region ELSE ecs_resources.region END,
			data_json=excluded.data_json,
			updated_at=excluded.updated_at
		WHERE (ecs_resources.account_id = '' OR ecs_resources.account_id = excluded.account_id)
		  AND (ecs_resources.region = '' OR ecs_resources.region = excluded.region)`,
		sid, acct, reg, kind, id, string(raw), now,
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
	var acct, reg, raw string
	err := s.db.ReadDB().QueryRowContext(ctx, `
		SELECT account_id, region, data_json FROM ecs_resources
		WHERE session_id=? AND kind=? AND id=?`,
		sid, kind, id,
	).Scan(&acct, &reg, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal([]byte(raw), out); err != nil {
		return false, err
	}
	switch v := out.(type) {
	case *Cluster:
		v.AccountID, v.Region = acct, reg
	case *TaskDefinition:
		v.AccountID, v.Region = acct, reg
	case *ServiceDef:
		v.AccountID, v.Region = acct, reg
	case *CapacityProvider:
		v.AccountID, v.Region = acct, reg
	}
	return true, nil
}

func (s *Store) Delete(ctx context.Context, sid, kind, id string) error {
	_, err := s.db.DB().ExecContext(ctx, `
		DELETE FROM ecs_resources WHERE session_id=? AND kind=? AND id=?`,
		sid, kind, id)
	return err
}

func (s *Store) PutTask(ctx context.Context, sid string, t Task) error {
	return s.Put(ctx, sid, t.AccountID, t.Region, "task", t.TaskArn, fromTask(t))
}

func (s *Store) GetTask(ctx context.Context, sid, taskARN string) (Task, bool, error) {
	var pt persistedTask
	ok, err := s.Get(ctx, sid, "task", taskARN, &pt)
	if err != nil || !ok {
		return Task{}, false, err
	}
	return pt.toTask(), true, nil
}

func (s *Store) ListTasks(ctx context.Context, sid, acct string) ([]Task, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if acct != "" {
		rows, err = s.db.ReadDB().QueryContext(ctx, `
			SELECT account_id, region, data_json FROM ecs_resources WHERE session_id=? AND account_id=? AND kind='task' ORDER BY updated_at DESC`, sid, acct)
	} else {
		rows, err = s.db.ReadDB().QueryContext(ctx, `
			SELECT account_id, region, data_json FROM ecs_resources WHERE session_id=? AND kind='task' ORDER BY updated_at DESC`, sid)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Task, 0)
	for rows.Next() {
		var a, r, raw string
		if err := rows.Scan(&a, &r, &raw); err != nil {
			return nil, err
		}
		var pt persistedTask
		if json.Unmarshal([]byte(raw), &pt) == nil {
			t := pt.toTask()
			t.AccountID = a
			t.Region = r
			out = append(out, t)
		}
	}
	return out, rows.Err()
}

func ListTyped[T any](ctx context.Context, s *Store, sid, acct, kind string) ([]T, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if acct != "" {
		rows, err = s.db.ReadDB().QueryContext(ctx, `
			SELECT account_id, region, data_json FROM ecs_resources
			WHERE session_id=? AND account_id=? AND kind=? ORDER BY id`, sid, acct, kind)
	} else {
		rows, err = s.db.ReadDB().QueryContext(ctx, `
			SELECT account_id, region, data_json FROM ecs_resources
			WHERE session_id=? AND kind=? ORDER BY id`, sid, kind)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]T, 0)
	for rows.Next() {
		var a, r, raw string
		if err := rows.Scan(&a, &r, &raw); err != nil {
			return nil, err
		}
		var item T
		if json.Unmarshal([]byte(raw), &item) == nil {
			switch v := any(&item).(type) {
			case *Cluster:
				v.AccountID, v.Region = a, r
			case *TaskDefinition:
				v.AccountID, v.Region = a, r
			case *ServiceDef:
				v.AccountID, v.Region = a, r
			case *CapacityProvider:
				v.AccountID, v.Region = a, r
			}
			out = append(out, item)
		}
	}
	return out, rows.Err()
}
