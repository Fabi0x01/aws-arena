package ec2cp

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

type Store struct {
	db               *db.Store
	mu               sync.RWMutex
	extraIPProviders []func(ctx context.Context, sessionID, subnetID string) []string
}

func (s *Store) AddExtraIPsProvider(fn func(ctx context.Context, sessionID, subnetID string) []string) {
	if fn == nil {
		return
	}
	s.mu.Lock()
	s.extraIPProviders = append(s.extraIPProviders, fn)
	s.mu.Unlock()
}

func NewStore(d *db.Store) *Store {
	return &Store{db: d}
}

func newID(prefix string) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return prefix + "-" + hex.EncodeToString(b[:])
}

func ownsAccount(resourceAcct, callerAcct string) bool {
	return resourceAcct == "" || callerAcct == "" || resourceAcct == callerAcct
}

func sameRegion(resourceReg, reqReg string) bool {
	return reqReg == "" || resourceReg == "" || resourceReg == reqReg
}

func (s *Store) Put(ctx context.Context, sessionID, accountID, region, kind, id string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	res, err := s.db.DB().ExecContext(ctx,
		`INSERT INTO ec2_resources (session_id, account_id, region, kind, id, data_json, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(session_id, kind, id) DO UPDATE SET data_json=excluded.data_json, updated_at=excluded.updated_at
		 WHERE (ec2_resources.account_id = '' OR ec2_resources.account_id = excluded.account_id)
		   AND (ec2_resources.region = '' OR ec2_resources.region = excluded.region)`,
		sessionID, accountID, region, kind, id, string(raw), time.Now().UTC().Format(time.RFC3339),
	)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return fmt.Errorf("cross-account or cross-region resource overwrite denied for %s/%s", kind, id)
	}
	return nil
}

func (s *Store) Get(ctx context.Context, sessionID, kind, id string, out any) (bool, error) {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json FROM ec2_resources WHERE session_id=? AND kind=? AND id=?`,
		sessionID, kind, id,
	).Scan(&raw)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(raw), out)
}

func (s *Store) Delete(ctx context.Context, sessionID, kind, id string) error {
	_, err := s.db.DB().ExecContext(ctx,
		`DELETE FROM ec2_resources WHERE session_id=? AND kind=? AND id=?`,
		sessionID, kind, id,
	)
	return err
}

func (s *Store) ListRawByAccount(ctx context.Context, sessionID, accountID, kind string) ([]json.RawMessage, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT data_json FROM ec2_resources WHERE session_id=? AND account_id=? AND kind=?`,
		sessionID, accountID, kind,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []json.RawMessage
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		out = append(out, json.RawMessage(raw))
	}
	return out, rows.Err()
}

func ListTypedByAccount[T any](ctx context.Context, s *Store, sessionID, accountID, kind string) ([]T, error) {
	raws, err := s.ListRawByAccount(ctx, sessionID, accountID, kind)
	if err != nil {
		return nil, err
	}
	out := make([]T, 0, len(raws))
	for _, r := range raws {
		var v T
		if err := json.Unmarshal(r, &v); err == nil {
			out = append(out, v)
		}
	}
	return out, nil
}

func (s *Store) ListRaw(ctx context.Context, sessionID, kind string) ([]json.RawMessage, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT data_json FROM ec2_resources WHERE session_id=? AND kind=?`,
		sessionID, kind,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []json.RawMessage
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		out = append(out, json.RawMessage(raw))
	}
	return out, rows.Err()
}

func ListTyped[T any](ctx context.Context, s *Store, sessionID, kind string) ([]T, error) {
	raws, err := s.ListRaw(ctx, sessionID, kind)
	if err != nil {
		return nil, err
	}
	out := make([]T, 0, len(raws))
	for _, r := range raws {
		var v T
		if err := json.Unmarshal(r, &v); err == nil {
			out = append(out, v)
		}
	}
	return out, nil
}

func (s *Store) UsedSubnetIPs(ctx context.Context, sessionID, subnetID string) map[string]bool {
	used := map[string]bool{}
	insts, _ := ListTyped[Instance](ctx, s, sessionID, "instance")
	for _, i := range insts {
		if i.SubnetID == subnetID && i.State != "terminated" && i.PrivateIP != "" {
			used[i.PrivateIP] = true
		}
	}
	nats, _ := ListTyped[NatGateway](ctx, s, sessionID, "nat")
	for _, n := range nats {
		if n.SubnetID == subnetID && n.PrivateIP != "" {
			used[n.PrivateIP] = true
		}
	}
	vpces, _ := ListTyped[VpcEndpoint](ctx, s, sessionID, "vpce")
	for _, v := range vpces {
		for _, sid := range v.SubnetIDs {
			if sid == subnetID && v.ENIIP != "" {
				used[v.ENIIP] = true
			}
		}
	}
	if raws, err := s.ListRaw(ctx, sessionID, "efs_mount_target"); err == nil {
		for _, r := range raws {
			var mt struct {
				SubnetId  string `json:"SubnetId"`
				IpAddress string `json:"IpAddress"`
			}
			if json.Unmarshal(r, &mt) == nil && mt.SubnetId == subnetID && mt.IpAddress != "" {
				used[mt.IpAddress] = true
			}
		}
	}
	s.mu.RLock()
	providers := append([]func(context.Context, string, string) []string(nil), s.extraIPProviders...)
	s.mu.RUnlock()
	for _, fn := range providers {
		for _, ip := range fn(ctx, sessionID, subnetID) {
			if ip != "" {
				used[ip] = true
			}
		}
	}
	return used
}
