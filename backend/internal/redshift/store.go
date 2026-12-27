package redshift

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

type Cluster struct {
	ClusterIdentifier   string   `json:"cluster_identifier"`
	ARN                 string   `json:"arn"`
	DBName              string   `json:"db_name"`
	MasterUsername      string   `json:"master_username"`
	MasterUserPassword  string   `json:"master_password,omitempty"`
	NodeType            string   `json:"node_type"`
	NumberOfNodes       int      `json:"number_of_nodes"`
	ClusterStatus       string   `json:"cluster_status"`
	EndpointAddress     string   `json:"endpoint_address"`
	Port                int      `json:"port"`
	ClusterSubnetGroup  string   `json:"cluster_subnet_group_name,omitempty"`
	VpcId               string   `json:"vpc_id,omitempty"`
	SubnetId            string   `json:"subnet_id,omitempty"`
	VpcSecurityGroupIds []string `json:"vpc_security_group_ids,omitempty"`
	PrivateIP           string   `json:"private_ip,omitempty"`
	ContainerID         string   `json:"container_id,omitempty"`
	CreatedAt           string   `json:"created_at"`
	AccountID           string   `json:"account_id"`
	Region              string   `json:"region"`
}

type SubnetGroup struct {
	ClusterSubnetGroupName string   `json:"cluster_subnet_group_name"`
	Description            string   `json:"description"`
	VpcId                  string   `json:"vpc_id"`
	SubnetIds              []string `json:"subnet_ids"`
}

type Snapshot struct {
	SnapshotIdentifier string `json:"snapshot_identifier"`
	ClusterIdentifier  string `json:"cluster_identifier"`
	Status             string `json:"status"`
	DumpSQL            string `json:"dump_sql,omitempty"`
	CreatedAt          string `json:"created_at"`
}

type StatementRecord struct {
	Id                string     `json:"id"`
	ClusterIdentifier string     `json:"cluster_identifier"`
	Database          string     `json:"database"`
	QueryString       string     `json:"query_string"`
	Status            string     `json:"status"`
	Error             string     `json:"error,omitempty"`
	Columns           []string   `json:"columns,omitempty"`
	Rows              [][]string `json:"rows,omitempty"`
	ResultRows        int64      `json:"result_rows"`
	CreatedAt         float64    `json:"created_at"`
}

type Store struct {
	db *db.Store
}

func NewStore(d *db.Store) *Store { return &Store{db: d} }

func (s *Store) Put(ctx context.Context, sid, acct, reg, kind, id string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, err = s.db.WriteDB().ExecContext(ctx, `
		INSERT INTO redshift_resources (session_id, account_id, region, kind, id, data_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, account_id, region, kind, id) DO UPDATE SET
			data_json=excluded.data_json, updated_at=excluded.updated_at
	`, sid, acct, reg, kind, id, string(raw), now)
	return err
}

func (s *Store) Get(ctx context.Context, sid, acct, reg, kind, id string, out any) (bool, error) {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json FROM redshift_resources WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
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

func (s *Store) ListRaw(ctx context.Context, sid, acct, reg, kind string) ([]string, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT data_json FROM redshift_resources WHERE session_id=? AND account_id=? AND region=? AND kind=? ORDER BY id`,
		sid, acct, reg, kind,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		out = append(out, raw)
	}
	return out, rows.Err()
}

func (s *Store) ListAllBySession(ctx context.Context, sid, kind string) ([]string, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT data_json FROM redshift_resources WHERE session_id=? AND kind=? ORDER BY id`,
		sid, kind,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		out = append(out, raw)
	}
	return out, rows.Err()
}

func (s *Store) Delete(ctx context.Context, sid, acct, reg, kind, id string) error {
	_, err := s.db.WriteDB().ExecContext(ctx,
		`DELETE FROM redshift_resources WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id,
	)
	return err
}
