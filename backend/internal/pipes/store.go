package pipes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

// ErrNotFound is returned when a pipe does not exist.
var ErrNotFound = errors.New("pipe not found")

// Pipe represents an EventBridge Pipe configuration.
type Pipe struct {
	Name                 string            `json:"Name"`
	Arn                  string            `json:"Arn"`
	Description          string            `json:"Description,omitempty"`
	DesiredState         string            `json:"DesiredState"`
	CurrentState         string            `json:"CurrentState"`
	RoleArn              string            `json:"RoleArn,omitempty"`
	Source               string            `json:"Source"`
	SourceParameters     map[string]any    `json:"SourceParameters,omitempty"`
	Enrichment           string            `json:"Enrichment,omitempty"`
	EnrichmentParameters map[string]any    `json:"EnrichmentParameters,omitempty"`
	Target               string            `json:"Target"`
	TargetParameters     map[string]any    `json:"TargetParameters,omitempty"`
	CreationTime         float64           `json:"CreationTime"`
	LastModifiedTime     float64           `json:"LastModifiedTime"`
	Tags                 map[string]string `json:"Tags,omitempty"`

	SessionID string `json:"-"`
	AccountID string `json:"-"`
	Region    string `json:"-"`
}

// Store persists pipes in the eb_pipes SQLite table.
type Store struct {
	db *db.Store
}

func NewStore(d *db.Store) *Store { return &Store{db: d} }

func (s *Store) Put(ctx context.Context, p *Pipe) error {
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	tags := p.Tags
	if tags == nil {
		tags = map[string]string{}
	}
	tagsRaw, _ := json.Marshal(tags)
	now := time.Now().UTC().Format(time.RFC3339)
	_, err = s.db.WriteDB().ExecContext(ctx, `
		INSERT INTO eb_pipes (session_id, account_id, region, name, arn, state, data_json, tags_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, account_id, region, name) DO UPDATE SET
			arn=excluded.arn, state=excluded.state, data_json=excluded.data_json,
			tags_json=excluded.tags_json, updated_at=excluded.updated_at
	`, p.SessionID, p.AccountID, p.Region, p.Name, p.Arn, p.CurrentState, string(data), string(tagsRaw), now)
	return err
}

func (s *Store) Get(ctx context.Context, sid, acct, reg, name string) (*Pipe, error) {
	var raw, tagsRaw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json, tags_json FROM eb_pipes WHERE session_id=? AND account_id=? AND region=? AND name=?`,
		sid, acct, reg, name,
	).Scan(&raw, &tagsRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var p Pipe
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(tagsRaw), &p.Tags)
	p.SessionID, p.AccountID, p.Region = sid, acct, reg
	return &p, nil
}

func (s *Store) GetByARN(ctx context.Context, sid, arn string) (*Pipe, error) {
	var acct, reg, raw, tagsRaw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT account_id, region, data_json, tags_json FROM eb_pipes WHERE session_id=? AND arn=?`,
		sid, arn,
	).Scan(&acct, &reg, &raw, &tagsRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var p Pipe
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(tagsRaw), &p.Tags)
	p.SessionID, p.AccountID, p.Region = sid, acct, reg
	return &p, nil
}

func (s *Store) List(ctx context.Context, sid, acct, reg string) ([]*Pipe, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT data_json, tags_json FROM eb_pipes WHERE session_id=? AND account_id=? AND region=? ORDER BY name`,
		sid, acct, reg,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Pipe
	for rows.Next() {
		var raw, tagsRaw string
		if err := rows.Scan(&raw, &tagsRaw); err != nil {
			return nil, err
		}
		var p Pipe
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			continue
		}
		_ = json.Unmarshal([]byte(tagsRaw), &p.Tags)
		p.SessionID, p.AccountID, p.Region = sid, acct, reg
		out = append(out, &p)
	}
	return out, rows.Err()
}

func (s *Store) ListRunningBySession(ctx context.Context, sid string) ([]*Pipe, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT account_id, region, data_json, tags_json FROM eb_pipes WHERE session_id=? AND state='RUNNING'`,
		sid,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Pipe
	for rows.Next() {
		var acct, reg, raw, tagsRaw string
		if err := rows.Scan(&acct, &reg, &raw, &tagsRaw); err != nil {
			return nil, err
		}
		var p Pipe
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			continue
		}
		_ = json.Unmarshal([]byte(tagsRaw), &p.Tags)
		p.SessionID, p.AccountID, p.Region = sid, acct, reg
		out = append(out, &p)
	}
	return out, rows.Err()
}

func (s *Store) Delete(ctx context.Context, sid, acct, reg, name string) error {
	res, err := s.db.WriteDB().ExecContext(ctx,
		`DELETE FROM eb_pipes WHERE session_id=? AND account_id=? AND region=? AND name=?`,
		sid, acct, reg, name,
	)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	return nil
}
