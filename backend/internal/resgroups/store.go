package resgroups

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

func (s *Store) PutGroup(ctx context.Context, sid, acct, region string, g Group) error {
	if g.Tags == nil {
		g.Tags = map[string]string{}
	}
	raw, err := json.Marshal(g)
	if err != nil {
		return err
	}
	tagsRaw, err := json.Marshal(g.Tags)
	if err != nil {
		return err
	}
	_, err = s.db.WriteDB().ExecContext(ctx,
		`INSERT INTO resource_groups (session_id, account_id, region, name, arn, data_json, tags_json, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(session_id, arn)
		 DO UPDATE SET data_json=excluded.data_json, tags_json=excluded.tags_json, updated_at=excluded.updated_at`,
		sid, acct, region, g.Name, g.GroupArn, string(raw), string(tagsRaw), nowStr(),
	)
	return err
}

func (s *Store) GetGroup(ctx context.Context, sid, acct, nameOrARN string) (*Group, error) {
	var raw, tagsRaw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json, tags_json FROM resource_groups WHERE session_id=? AND (?='' OR account_id=?) AND (name=? OR arn=?) LIMIT 1`,
		sid, acct, acct, nameOrARN, nameOrARN,
	).Scan(&raw, &tagsRaw)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var g Group
	if err := json.Unmarshal([]byte(raw), &g); err != nil {
		return nil, err
	}
	if tagsRaw != "" {
		var t map[string]string
		if json.Unmarshal([]byte(tagsRaw), &t) == nil {
			g.Tags = t
		}
	}
	if g.Tags == nil {
		g.Tags = map[string]string{}
	}
	return &g, nil
}

func (s *Store) ListGroups(ctx context.Context, sid, acct string) ([]Group, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT data_json, tags_json FROM resource_groups WHERE session_id=? AND (?='' OR account_id=?) ORDER BY name ASC`,
		sid, acct, acct,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Group, 0)
	for rows.Next() {
		var raw, tagsRaw string
		if rows.Scan(&raw, &tagsRaw) != nil {
			continue
		}
		var g Group
		if json.Unmarshal([]byte(raw), &g) == nil {
			if tagsRaw != "" {
				var t map[string]string
				if json.Unmarshal([]byte(tagsRaw), &t) == nil {
					g.Tags = t
				}
			}
			out = append(out, g)
		}
	}
	return out, rows.Err()
}

func (s *Store) DeleteGroup(ctx context.Context, sid, acct, nameOrARN string) error {
	_, err := s.db.WriteDB().ExecContext(ctx,
		`DELETE FROM resource_groups WHERE session_id=? AND (?='' OR account_id=?) AND (name=? OR arn=?)`,
		sid, acct, acct, nameOrARN, nameOrARN,
	)
	return err
}

func (s *Store) PutOverlayTags(ctx context.Context, sid, arn string, tags map[string]string) error {
	now := nowStr()
	for k, v := range tags {
		if _, err := s.db.WriteDB().ExecContext(ctx,
			`INSERT INTO resource_tags_overlay (session_id, resource_arn, key, value, updated_at)
			 VALUES (?, ?, ?, ?, ?)
			 ON CONFLICT(session_id, resource_arn, key)
			 DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
			sid, arn, k, v, now,
		); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) DeleteOverlayTags(ctx context.Context, sid, arn string, keys []string) error {
	for _, k := range keys {
		if _, err := s.db.WriteDB().ExecContext(ctx,
			`DELETE FROM resource_tags_overlay WHERE session_id=? AND resource_arn=? AND key=?`,
			sid, arn, k,
		); err != nil {
			return err
		}
	}
	return nil
}
