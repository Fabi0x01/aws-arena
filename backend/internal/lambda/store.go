package lambda

import (
	"context"
	"database/sql"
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

func (s *Store) PutFunction(ctx context.Context, sessionID, accountID, region string, fn FunctionConfig, zipBytes []byte) error {
	raw, err := json.Marshal(fn)
	if err != nil {
		return err
	}
	_, err = s.db.DB().ExecContext(ctx,
		`INSERT INTO lambda_functions (session_id, account_id, region, name, data_json, code_zip, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(session_id, account_id, region, name) DO UPDATE SET data_json=excluded.data_json, code_zip=excluded.code_zip, updated_at=excluded.updated_at`,
		sessionID, accountID, region, fn.FunctionName, string(raw), zipBytes, time.Now().UTC().Format(time.RFC3339),
	)
	return err
}

func (s *Store) GetFunction(ctx context.Context, sessionID, accountID, region, name string) (*FunctionConfig, []byte, error) {
	var raw string
	var zipBytes []byte
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json, code_zip FROM lambda_functions WHERE session_id=? AND account_id=? AND region=? AND name=?`,
		sessionID, accountID, region, name,
	).Scan(&raw, &zipBytes)
	if err == sql.ErrNoRows {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var fn FunctionConfig
	if err := json.Unmarshal([]byte(raw), &fn); err != nil {
		return nil, nil, err
	}
	return &fn, zipBytes, nil
}

func (s *Store) ListFunctions(ctx context.Context, sessionID, accountID, region string) ([]FunctionConfig, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT data_json FROM lambda_functions WHERE session_id=? AND account_id=? AND region=? ORDER BY name`,
		sessionID, accountID, region,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FunctionConfig{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var fn FunctionConfig
		if json.Unmarshal([]byte(raw), &fn) == nil {
			out = append(out, fn)
		}
	}
	return out, rows.Err()
}

func (s *Store) DeleteFunction(ctx context.Context, sessionID, accountID, region, name string) error {
	_, err := s.db.DB().ExecContext(ctx,
		`DELETE FROM lambda_functions WHERE session_id=? AND account_id=? AND region=? AND name=?`,
		sessionID, accountID, region, name,
	)
	return err
}

func (s *Store) PutEventSource(ctx context.Context, sessionID, accountID string, esm EventSourceMapping) error {
	reg := esm.Region
	if reg == "" {
		reg = "us-east-1"
		esm.Region = reg
	}
	raw, err := json.Marshal(esm)
	if err != nil {
		return err
	}
	res, err := s.db.DB().ExecContext(ctx,
		`INSERT INTO lambda_event_sources (session_id, account_id, region, uuid, data_json, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(session_id, uuid) DO UPDATE SET data_json=excluded.data_json, updated_at=excluded.updated_at
		 WHERE lambda_event_sources.account_id = excluded.account_id AND lambda_event_sources.region = excluded.region`,
		sessionID, accountID, reg, esm.UUID, string(raw), time.Now().UTC().Format(time.RFC3339),
	)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return fmt.Errorf("cross-account or cross-region event source overwrite denied for %s", esm.UUID)
	}
	return nil
}

func (s *Store) GetEventSource(ctx context.Context, sessionID, accountID, region, id string) (*EventSourceMapping, error) {
	var reg, raw string
	var err error
	if region != "" {
		err = s.db.ReadDB().QueryRowContext(ctx,
			`SELECT region, data_json FROM lambda_event_sources WHERE session_id=? AND account_id=? AND region=? AND uuid=?`,
			sessionID, accountID, region, id,
		).Scan(&reg, &raw)
	} else {
		err = s.db.ReadDB().QueryRowContext(ctx,
			`SELECT region, data_json FROM lambda_event_sources WHERE session_id=? AND account_id=? AND uuid=?`,
			sessionID, accountID, id,
		).Scan(&reg, &raw)
	}
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var esm EventSourceMapping
	if err := json.Unmarshal([]byte(raw), &esm); err != nil {
		return nil, err
	}
	if esm.Region == "" {
		esm.Region = reg
	}
	return &esm, nil
}

func (s *Store) ListEventSources(ctx context.Context, sessionID, accountID, region string) ([]EventSourceMapping, error) {
	var rows *sql.Rows
	var err error
	switch {
	case accountID == "" && region == "":
		rows, err = s.db.ReadDB().QueryContext(ctx,
			`SELECT region, data_json FROM lambda_event_sources WHERE session_id=? ORDER BY uuid`, sessionID)
	case accountID == "" && region != "":
		rows, err = s.db.ReadDB().QueryContext(ctx,
			`SELECT region, data_json FROM lambda_event_sources WHERE session_id=? AND region=? ORDER BY uuid`, sessionID, region)
	case accountID != "" && region == "":
		rows, err = s.db.ReadDB().QueryContext(ctx,
			`SELECT region, data_json FROM lambda_event_sources WHERE session_id=? AND account_id=? ORDER BY uuid`, sessionID, accountID)
	default:
		rows, err = s.db.ReadDB().QueryContext(ctx,
			`SELECT region, data_json FROM lambda_event_sources WHERE session_id=? AND account_id=? AND region=? ORDER BY uuid`, sessionID, accountID, region)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EventSourceMapping{}
	for rows.Next() {
		var reg, raw string
		if err := rows.Scan(&reg, &raw); err != nil {
			return nil, err
		}
		var esm EventSourceMapping
		if json.Unmarshal([]byte(raw), &esm) == nil {
			if esm.Region == "" {
				esm.Region = reg
			}
			out = append(out, esm)
		}
	}
	return out, rows.Err()
}

func (s *Store) DeleteEventSource(ctx context.Context, sessionID, accountID, region, id string) error {
	var err error
	if region != "" {
		_, err = s.db.DB().ExecContext(ctx,
			`DELETE FROM lambda_event_sources WHERE session_id=? AND account_id=? AND region=? AND uuid=?`,
			sessionID, accountID, region, id,
		)
	} else {
		_, err = s.db.DB().ExecContext(ctx,
			`DELETE FROM lambda_event_sources WHERE session_id=? AND account_id=? AND uuid=?`,
			sessionID, accountID, id,
		)
	}
	return err
}
