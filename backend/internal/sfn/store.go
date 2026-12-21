package sfn

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

var (
	ErrStateMachineNotFound = errors.New("state machine not found")
	ErrExecutionNotFound    = errors.New("execution not found")
	ErrAlreadyExists        = errors.New("resource already exists")
)

type StateMachine struct {
	StateMachineArn string            `json:"stateMachineArn"`
	Name            string            `json:"name"`
	Status          string            `json:"status"`
	Definition      string            `json:"definition"`
	RoleArn         string            `json:"roleArn"`
	Type            string            `json:"type"`
	CreationDate    float64           `json:"creationDate"`
	Tags            map[string]string `json:"-"`

	SessionID string `json:"-"`
	AccountID string `json:"-"`
	Region    string `json:"-"`
}

type Execution struct {
	ExecutionArn    string  `json:"executionArn"`
	StateMachineArn string  `json:"stateMachineArn"`
	Name            string  `json:"name"`
	Status          string  `json:"status"` // RUNNING | SUCCEEDED | FAILED | TIMED_OUT | ABORTED
	StartDate       float64 `json:"startDate"`
	StopDate        float64 `json:"stopDate,omitempty"`
	Input           string  `json:"input"`
	Output          string  `json:"output,omitempty"`
	Error           string  `json:"error,omitempty"`
	Cause           string  `json:"cause,omitempty"`

	SessionID string `json:"-"`
	AccountID string `json:"-"`
	Region    string `json:"-"`
}

type HistoryEvent struct {
	ID              int64          `json:"id"`
	Type            string         `json:"type"`
	Timestamp       float64        `json:"timestamp"`
	PreviousEventID int64          `json:"previousEventId,omitempty"`
	DetailsKey      string         `json:"-"`
	Details         map[string]any `json:"-"`
}

func (e HistoryEvent) MarshalJSON() ([]byte, error) {
	m := map[string]any{
		"id":              e.ID,
		"type":            e.Type,
		"timestamp":       e.Timestamp,
		"previousEventId": e.PreviousEventID,
	}
	if e.DetailsKey != "" && e.Details != nil {
		m[e.DetailsKey] = e.Details
	}
	return json.Marshal(m)
}

type Store struct {
	db *db.Store
}

func NewStore(d *db.Store) *Store { return &Store{db: d} }

func (s *Store) PutStateMachine(ctx context.Context, sm *StateMachine) error {
	raw, err := json.Marshal(sm)
	if err != nil {
		return err
	}
	tags := sm.Tags
	if tags == nil {
		tags = map[string]string{}
	}
	tagsRaw, _ := json.Marshal(tags)
	now := time.Now().UTC().Format(time.RFC3339)
	_, err = s.db.WriteDB().ExecContext(ctx, `
		INSERT INTO sfn_state_machines (session_id, account_id, region, arn, name, data_json, tags_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, arn) DO UPDATE SET
			data_json=excluded.data_json, tags_json=excluded.tags_json, updated_at=excluded.updated_at
	`, sm.SessionID, sm.AccountID, sm.Region, sm.StateMachineArn, sm.Name, string(raw), string(tagsRaw), now, now)
	return err
}

func (s *Store) GetStateMachine(ctx context.Context, sid, arn string) (*StateMachine, error) {
	var acct, reg, raw, tagsRaw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT account_id, region, data_json, tags_json FROM sfn_state_machines WHERE session_id=? AND arn=?`,
		sid, arn,
	).Scan(&acct, &reg, &raw, &tagsRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrStateMachineNotFound
	}
	if err != nil {
		return nil, err
	}
	var sm StateMachine
	if err := json.Unmarshal([]byte(raw), &sm); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(tagsRaw), &sm.Tags)
	sm.SessionID, sm.AccountID, sm.Region = sid, acct, reg
	return &sm, nil
}

func (s *Store) ListStateMachines(ctx context.Context, sid, acct, reg string) ([]*StateMachine, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT data_json, tags_json FROM sfn_state_machines WHERE session_id=? AND account_id=? AND region=? ORDER BY name`,
		sid, acct, reg,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*StateMachine
	for rows.Next() {
		var raw, tagsRaw string
		if err := rows.Scan(&raw, &tagsRaw); err != nil {
			return nil, err
		}
		var sm StateMachine
		if json.Unmarshal([]byte(raw), &sm) != nil {
			continue
		}
		_ = json.Unmarshal([]byte(tagsRaw), &sm.Tags)
		sm.SessionID, sm.AccountID, sm.Region = sid, acct, reg
		out = append(out, &sm)
	}
	return out, rows.Err()
}

func (s *Store) DeleteStateMachine(ctx context.Context, sid, arn string) error {
	_, err := s.db.WriteDB().ExecContext(ctx, `DELETE FROM sfn_state_machines WHERE session_id=? AND arn=?`, sid, arn)
	return err
}

func (s *Store) PutExecution(ctx context.Context, ex *Execution) error {
	raw, err := json.Marshal(ex)
	if err != nil {
		return err
	}
	startStr := time.Unix(0, int64(ex.StartDate*1e9)).UTC().Format(time.RFC3339Nano)
	stopStr := ""
	if ex.StopDate > 0 {
		stopStr = time.Unix(0, int64(ex.StopDate*1e9)).UTC().Format(time.RFC3339Nano)
	}
	_, err = s.db.WriteDB().ExecContext(ctx, `
		INSERT INTO sfn_executions (session_id, account_id, region, execution_arn, state_machine_arn, name, status, data_json, start_date, stop_date)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, execution_arn) DO UPDATE SET
			status=excluded.status, data_json=excluded.data_json, stop_date=excluded.stop_date
	`, ex.SessionID, ex.AccountID, ex.Region, ex.ExecutionArn, ex.StateMachineArn, ex.Name, ex.Status, string(raw), startStr, stopStr)
	return err
}

func (s *Store) GetExecution(ctx context.Context, sid, execARN string) (*Execution, error) {
	var acct, reg, raw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT account_id, region, data_json FROM sfn_executions WHERE session_id=? AND execution_arn=?`,
		sid, execARN,
	).Scan(&acct, &reg, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrExecutionNotFound
	}
	if err != nil {
		return nil, err
	}
	var ex Execution
	if err := json.Unmarshal([]byte(raw), &ex); err != nil {
		return nil, err
	}
	ex.SessionID, ex.AccountID, ex.Region = sid, acct, reg
	return &ex, nil
}

func (s *Store) ListExecutions(ctx context.Context, sid, smARN, statusFilter string) ([]*Execution, error) {
	q := `SELECT account_id, region, data_json FROM sfn_executions WHERE session_id=? AND state_machine_arn=?`
	args := []any{sid, smARN}
	if statusFilter != "" {
		q += ` AND status=?`
		args = append(args, statusFilter)
	}
	q += ` ORDER BY start_date DESC`
	rows, err := s.db.ReadDB().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Execution
	for rows.Next() {
		var acct, reg, raw string
		if err := rows.Scan(&acct, &reg, &raw); err != nil {
			return nil, err
		}
		var ex Execution
		if json.Unmarshal([]byte(raw), &ex) != nil {
			continue
		}
		ex.SessionID, ex.AccountID, ex.Region = sid, acct, reg
		out = append(out, &ex)
	}
	return out, rows.Err()
}

func (s *Store) AppendHistory(ctx context.Context, sid, execARN string, ev HistoryEvent) error {
	raw, _ := json.Marshal(ev)
	tsStr := time.Unix(0, int64(ev.Timestamp*1e9)).UTC().Format(time.RFC3339Nano)
	_, err := s.db.WriteDB().ExecContext(ctx, `
		INSERT INTO sfn_execution_history (session_id, execution_arn, event_id, event_type, data_json, timestamp)
		VALUES (?, ?, ?, ?, ?, ?)
	`, sid, execARN, ev.ID, ev.Type, string(raw), tsStr)
	return err
}

func (s *Store) GetHistory(ctx context.Context, sid, execARN string, reverse bool) ([]json.RawMessage, error) {
	order := "ASC"
	if reverse {
		order = "DESC"
	}
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT data_json FROM sfn_execution_history WHERE session_id=? AND execution_arn=? ORDER BY event_id `+order,
		sid, execARN,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]json.RawMessage, 0)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		out = append(out, json.RawMessage(raw))
	}
	return out, rows.Err()
}
