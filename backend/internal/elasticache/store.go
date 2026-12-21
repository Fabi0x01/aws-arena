package elasticache

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

type CacheCluster struct {
	CacheClusterId         string   `json:"cache_cluster_id"`
	ARN                    string   `json:"arn"`
	Engine                 string   `json:"engine"`
	EngineVersion          string   `json:"engine_version"`
	CacheNodeType          string   `json:"cache_node_type"`
	CacheClusterStatus     string   `json:"cache_cluster_status"`
	NumCacheNodes          int      `json:"num_cache_nodes"`
	Port                   int      `json:"port"`
	EndpointAddress        string   `json:"endpoint_address"`
	CacheSubnetGroupName   string   `json:"cache_subnet_group_name,omitempty"`
	SecurityGroupIds       []string `json:"security_group_ids,omitempty"`
	CacheParameterGroup    string   `json:"cache_parameter_group,omitempty"`
	AuthToken              string   `json:"auth_token,omitempty"`
	ReplicationGroupId     string   `json:"replication_group_id,omitempty"`
	ReplicaOfIP            string   `json:"replica_of_ip,omitempty"`
	ReplicaOfPort          int      `json:"replica_of_port,omitempty"`
	VpcId                  string   `json:"vpc_id,omitempty"`
	SubnetId               string   `json:"subnet_id,omitempty"`
	PrivateIP              string   `json:"private_ip,omitempty"`
	ContainerID            string   `json:"container_id,omitempty"`
	CreatedAt              string   `json:"created_at"`
	AccountID              string   `json:"account_id"`
	Region                 string   `json:"region"`
}

type ReplicationGroup struct {
	ReplicationGroupId string   `json:"replication_group_id"`
	ARN                string   `json:"arn"`
	Description        string   `json:"description"`
	Status             string   `json:"status"`
	Engine             string   `json:"engine"`
	Port               int      `json:"port"`
	PrimaryEndpoint    string   `json:"primary_endpoint"`
	ReaderEndpoint     string   `json:"reader_endpoint"`
	MemberClusters     []string `json:"member_clusters,omitempty"`
	VpcId              string   `json:"vpc_id,omitempty"`
	AccountID          string   `json:"account_id"`
	Region             string   `json:"region"`
	CreatedAt          string   `json:"created_at"`
}

type Snapshot struct {
	SnapshotName   string `json:"snapshot_name"`
	ARN            string `json:"arn"`
	CacheClusterId string `json:"cache_cluster_id"`
	Engine         string `json:"engine"`
	SnapshotStatus     string `json:"snapshot_status"`
	SnapshotDataBase64 string `json:"snapshot_data_b64,omitempty"`
	CreatedAt          string `json:"created_at"`
}

type CacheSubnetGroup struct {
	CacheSubnetGroupName        string   `json:"cache_subnet_group_name"`
	ARN                         string   `json:"arn"`
	CacheSubnetGroupDescription string   `json:"cache_subnet_group_description"`
	VpcId                       string   `json:"vpc_id"`
	SubnetIds                   []string `json:"subnet_ids"`
}

type CacheParameterGroup struct {
	CacheParameterGroupName   string `json:"cache_parameter_group_name"`
	ARN                       string `json:"arn"`
	CacheParameterGroupFamily string            `json:"cache_parameter_group_family"`
	Description               string            `json:"description"`
	Parameters                map[string]string `json:"parameters,omitempty"`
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
		INSERT INTO elasticache_resources (session_id, account_id, region, kind, id, data_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, account_id, region, kind, id) DO UPDATE SET
			data_json=excluded.data_json, updated_at=excluded.updated_at
	`, sid, acct, reg, kind, id, string(raw), now)
	return err
}

func (s *Store) Get(ctx context.Context, sid, acct, reg, kind, id string, out any) (bool, error) {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json FROM elasticache_resources WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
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
		`SELECT data_json FROM elasticache_resources WHERE session_id=? AND account_id=? AND region=? AND kind=? ORDER BY id`,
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
		`SELECT data_json FROM elasticache_resources WHERE session_id=? AND kind=? ORDER BY id`,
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
		`DELETE FROM elasticache_resources WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id,
	)
	return err
}

func (s *Store) GetTags(ctx context.Context, sid, acct, reg, kind, id string) map[string]string {
	var raw string
	out := map[string]string{}
	if s.db.ReadDB().QueryRowContext(ctx,
		`SELECT tags_json FROM elasticache_resources WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id,
	).Scan(&raw) == nil {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

func (s *Store) SetTags(ctx context.Context, sid, acct, reg, kind, id string, tags map[string]string) {
	raw, _ := json.Marshal(tags)
	_, _ = s.db.WriteDB().ExecContext(ctx,
		`UPDATE elasticache_resources SET tags_json=? WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		string(raw), sid, acct, reg, kind, id,
	)
}
