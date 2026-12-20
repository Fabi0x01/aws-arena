package arena

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

type ScenarioProgress struct {
	ScenarioID string `json:"scenario_id"`
	Solved     bool   `json:"solved"`
	Attempts   int    `json:"attempts"`
	LastPassed string `json:"last_passed,omitempty"`
}

type ProgressStore struct {
	db *db.Store
}

func NewProgressStore(d *db.Store) *ProgressStore {
	return &ProgressStore{db: d}
}

func (p *ProgressStore) RecordCheck(ctx context.Context, sessionID, scenarioID string, results []CheckResult, allPassed bool) error {
	if p == nil || p.db == nil || scenarioID == "" {
		return nil
	}
	raw, _ := json.Marshal(results)
	passedInt := 0
	if allPassed {
		passedInt = 1
	}
	_, err := p.db.DB().ExecContext(ctx,
		`INSERT INTO scenario_runs (session_id, scenario_id, check_results_json, all_passed, checked_at)
		 VALUES (?, ?, ?, ?, ?)`,
		sessionID, scenarioID, string(raw), passedInt, time.Now().UTC().Format(time.RFC3339),
	)
	return err
}

func (p *ProgressStore) Summary(ctx context.Context) (map[string]ScenarioProgress, error) {
	out := map[string]ScenarioProgress{}
	if p == nil || p.db == nil {
		return out, nil
	}
	rows, err := p.db.ReadDB().QueryContext(ctx,
		`SELECT scenario_id, COUNT(*), MAX(all_passed),
		        MAX(CASE WHEN all_passed = 1 THEN checked_at ELSE NULL END)
		 FROM scenario_runs
		 WHERE scenario_id NOT LIKE 'proveout:%'
		 GROUP BY scenario_id`,
	)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var sid string
		var attempts, maxPassed int
		var lastPassed sql.NullString
		if err := rows.Scan(&sid, &attempts, &maxPassed, &lastPassed); err != nil {
			return out, err
		}
		out[sid] = ScenarioProgress{
			ScenarioID: sid,
			Solved:     maxPassed == 1,
			Attempts:   attempts,
			LastPassed: lastPassed.String,
		}
	}
	return out, rows.Err()
}
