package eks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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
	_, err = s.db.DB().ExecContext(ctx, `
		INSERT INTO eks_resources (session_id, account_id, region, kind, id, data_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, account_id, region, kind, id) DO UPDATE SET
			data_json=excluded.data_json,
			updated_at=excluded.updated_at`,
		sid, acct, reg, kind, id, string(raw), now,
	)
	return err
}

func (s *Store) Delete(ctx context.Context, sid, acct, reg, kind, id string) error {
	_, err := s.db.DB().ExecContext(ctx, `DELETE FROM eks_resources WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`, sid, acct, reg, kind, id)
	return err
}

func (s *Store) PutCluster(ctx context.Context, sid string, c Cluster) error {
	return s.Put(ctx, sid, c.AccountID, c.Region, "cluster", c.Name, fromCluster(c))
}

func (s *Store) GetCluster(ctx context.Context, sid, acct, reg, name string) (Cluster, bool, error) {
	var a, r, raw string
	err := s.db.ReadDB().QueryRowContext(ctx, `
		SELECT account_id, region, data_json FROM eks_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind='cluster' AND id=?`, sid, acct, reg, name).Scan(&a, &r, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return Cluster{}, false, nil
	}
	if err != nil {
		return Cluster{}, false, err
	}
	var pc persistedCluster
	if err := json.Unmarshal([]byte(raw), &pc); err != nil {
		return Cluster{}, false, err
	}
	c := pc.toCluster()
	c.AccountID, c.Region = a, r
	return c, true, nil
}

func (s *Store) ListClusters(ctx context.Context, sid, acct string) ([]Cluster, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if acct != "" {
		rows, err = s.db.ReadDB().QueryContext(ctx, `
			SELECT account_id, region, data_json FROM eks_resources
			WHERE session_id=? AND account_id=? AND kind='cluster' ORDER BY id`, sid, acct)
	} else {
		rows, err = s.db.ReadDB().QueryContext(ctx, `
			SELECT account_id, region, data_json FROM eks_resources
			WHERE session_id=? AND kind='cluster' ORDER BY id`, sid)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Cluster, 0)
	for rows.Next() {
		var a, r, raw string
		if err := rows.Scan(&a, &r, &raw); err != nil {
			return nil, err
		}
		var pc persistedCluster
		if json.Unmarshal([]byte(raw), &pc) == nil {
			c := pc.toCluster()
			c.AccountID, c.Region = a, r
			out = append(out, c)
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
			SELECT account_id, region, data_json FROM eks_resources
			WHERE session_id=? AND account_id=? AND kind=? ORDER BY id`, sid, acct, kind)
	} else {
		rows, err = s.db.ReadDB().QueryContext(ctx, `
			SELECT account_id, region, data_json FROM eks_resources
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
			case *Nodegroup:
				v.AccountID, v.Region = a, r
			case *AccessEntry:
				v.AccountID, v.Region = a, r
			case *AssociatedAccessPolicy:
				v.AccountID, v.Region = a, r
			case *Addon:
				v.AccountID, v.Region = a, r
			case *FargateProfile:
				v.AccountID, v.Region = a, r
			case *PodIdentityAssociation:
				v.AccountID, v.Region = a, r
			}
			out = append(out, item)
		}
	}
	return out, rows.Err()
}

func (s *Store) GetJSON(ctx context.Context, sid, acct, reg, kind, id string, out any) (string, string, bool, error) {
	var a, r, raw string
	err := s.db.ReadDB().QueryRowContext(ctx, `
		SELECT account_id, region, data_json FROM eks_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`, sid, acct, reg, kind, id).Scan(&a, &r, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	if err := json.Unmarshal([]byte(raw), out); err != nil {
		return "", "", false, err
	}
	return a, r, true, nil
}

func (s *Store) Get(ctx context.Context, sid, acct, reg, kind, id string, out any) (bool, error) {
	a, r, ok, err := s.GetJSON(ctx, sid, acct, reg, kind, id, out)
	if !ok || err != nil {
		return ok, err
	}
	switch v := out.(type) {
	case *Nodegroup:
		v.AccountID, v.Region = a, r
	case *AccessEntry:
		v.AccountID, v.Region = a, r
	case *AssociatedAccessPolicy:
		v.AccountID, v.Region = a, r
	case *Addon:
		v.AccountID, v.Region = a, r
	case *FargateProfile:
		v.AccountID, v.Region = a, r
	case *PodIdentityAssociation:
		v.AccountID, v.Region = a, r
	}
	return true, nil
}
