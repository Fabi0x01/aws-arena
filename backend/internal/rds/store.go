package rds

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

var ErrNotFound = errors.New("rds resource not found")

type DBInstance struct {
	DBInstanceIdentifier               string   `json:"db_instance_identifier"`
	DBInstanceArn                      string   `json:"db_instance_arn"`
	DBClusterIdentifier                string   `json:"db_cluster_identifier,omitempty"`
	Engine                             string   `json:"engine"`
	EngineVersion                      string   `json:"engine_version"`
	DBInstanceClass                    string   `json:"db_instance_class"`
	DBInstanceStatus                   string   `json:"db_instance_status"`
	MasterUsername                     string   `json:"master_username"`
	MasterUserPassword                 string   `json:"master_password,omitempty"`
	DBName                             string   `json:"db_name,omitempty"`
	EndpointAddress                    string   `json:"endpoint_address"`
	EndpointPort                       int      `json:"endpoint_port"`
	AllocatedStorage                   int      `json:"allocated_storage"`
	StorageType                        string   `json:"storage_type"`
	StorageEncrypted                   bool     `json:"storage_encrypted"`
	KmsKeyId                           string   `json:"kms_key_id,omitempty"`
	PubliclyAccessible                 bool     `json:"publicly_accessible"`
	MultiAZ                            bool     `json:"multi_az"`
	BackupRetentionPeriod              int      `json:"backup_retention_period"`
	DBSubnetGroupName                  string   `json:"db_subnet_group_name,omitempty"`
	VpcId                              string   `json:"vpc_id,omitempty"`
	SubnetId                           string   `json:"subnet_id,omitempty"`
	AvailabilityZone                   string   `json:"availability_zone,omitempty"`
	VpcSecurityGroupIds                []string `json:"vpc_security_group_ids,omitempty"`
	DBParameterGroupName               string   `json:"db_parameter_group_name,omitempty"`
	ReadReplicaSourceDBInstanceID      string   `json:"read_replica_source_db_instance_identifier,omitempty"`
	IAMDatabaseAuthenticationEnabled   bool     `json:"iam_database_authentication_enabled"`
	DeletionProtection                 bool     `json:"deletion_protection"`
	ContainerID                        string   `json:"container_id,omitempty"`
	PrivateIP                          string   `json:"private_ip,omitempty"`
	LocalPort                          int      `json:"local_port,omitempty"`
	CreatedAt                          string   `json:"created_at"`
	AccountID                          string   `json:"account_id"`
	Region                             string   `json:"region"`
}

type DBCluster struct {
	DBClusterIdentifier              string   `json:"db_cluster_identifier"`
	DBClusterArn                     string   `json:"db_cluster_arn"`
	Engine                           string   `json:"engine"`
	EngineVersion                    string   `json:"engine_version"`
	Status                           string   `json:"status"`
	Endpoint                         string   `json:"endpoint"`
	ReaderEndpoint                   string   `json:"reader_endpoint"`
	Port                             int      `json:"port"`
	MasterUsername                   string   `json:"master_username"`
	MasterUserPassword               string   `json:"master_password,omitempty"`
	DatabaseName                     string   `json:"database_name,omitempty"`
	DBSubnetGroupName                string   `json:"db_subnet_group_name,omitempty"`
	VpcId                            string   `json:"vpc_id,omitempty"`
	VpcSecurityGroupIds              []string `json:"vpc_security_group_ids,omitempty"`
	StorageEncrypted                 bool     `json:"storage_encrypted"`
	BackupRetentionPeriod            int      `json:"backup_retention_period"`
	IAMDatabaseAuthenticationEnabled bool     `json:"iam_database_authentication_enabled"`
	Members                          []string `json:"members,omitempty"`
	CreatedAt                        string   `json:"created_at"`
	AccountID                        string   `json:"account_id"`
	Region                           string   `json:"region"`
}

type DBSnapshot struct {
	DBSnapshotIdentifier string `json:"db_snapshot_identifier"`
	DBSnapshotArn        string `json:"db_snapshot_arn"`
	DBInstanceIdentifier string `json:"db_instance_identifier"`
	Engine               string `json:"engine"`
	EngineVersion        string `json:"engine_version"`
	Status               string `json:"status"`
	AllocatedStorage     int    `json:"allocated_storage"`
	Encrypted            bool   `json:"encrypted"`
	Port                 int    `json:"port"`
	MasterUsername       string `json:"master_username"`
	DBName               string `json:"db_name,omitempty"`
	DumpPath             string `json:"dump_path,omitempty"`
	SnapshotCreateTime   string `json:"snapshot_create_time"`
}

type DBSubnetGroup struct {
	DBSubnetGroupName        string   `json:"db_subnet_group_name"`
	DBSubnetGroupArn         string   `json:"db_subnet_group_arn"`
	DBSubnetGroupDescription string   `json:"db_subnet_group_description"`
	VpcId                    string   `json:"vpc_id"`
	SubnetIds                []string `json:"subnet_ids"`
	SubnetGroupStatus        string   `json:"subnet_group_status"`
}

type DBParameterGroup struct {
	DBParameterGroupName   string            `json:"db_parameter_group_name"`
	DBParameterGroupArn    string            `json:"db_parameter_group_arn"`
	DBParameterGroupFamily string            `json:"db_parameter_group_family"`
	Description            string            `json:"description"`
	Parameters             map[string]string `json:"parameters,omitempty"`
}

type DBProxy struct {
	DBProxyName         string   `json:"db_proxy_name"`
	DBProxyArn          string   `json:"db_proxy_arn"`
	EngineFamily        string   `json:"engine_family"`
	Endpoint            string   `json:"endpoint"`
	RoleArn             string   `json:"role_arn"`
	VpcId               string   `json:"vpc_id,omitempty"`
	VpcSubnetIds        []string `json:"vpc_subnet_ids,omitempty"`
	VpcSecurityGroupIds []string `json:"vpc_security_group_ids,omitempty"`
	RequireTLS          bool     `json:"require_tls"`
	Status              string   `json:"status"`
	TargetDBInstanceID  string   `json:"target_db_instance_id,omitempty"`
	TargetDBClusterID   string   `json:"target_db_cluster_id,omitempty"`
	TargetAddr          string   `json:"target_addr,omitempty"`
	TargetPort          int      `json:"target_port,omitempty"`
	ContainerID         string   `json:"container_id,omitempty"`
	PrivateIP           string   `json:"private_ip,omitempty"`
	CreatedAt           string   `json:"created_at"`
	AccountID           string   `json:"account_id"`
	Region              string   `json:"region"`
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
		INSERT INTO rds_resources (session_id, account_id, region, kind, id, data_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, account_id, region, kind, id) DO UPDATE SET
			data_json=excluded.data_json, updated_at=excluded.updated_at
	`, sid, acct, reg, kind, id, string(raw), now)
	return err
}

func (s *Store) Get(ctx context.Context, sid, acct, reg, kind, id string, out any) (bool, error) {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json FROM rds_resources WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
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
		`SELECT data_json FROM rds_resources WHERE session_id=? AND account_id=? AND region=? AND kind=? ORDER BY id`,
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
		`SELECT data_json FROM rds_resources WHERE session_id=? AND kind=? ORDER BY id`,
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
		`DELETE FROM rds_resources WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id,
	)
	return err
}

func (s *Store) GetTags(ctx context.Context, sid, acct, reg, kind, id string) (map[string]string, error) {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT tags_json FROM rds_resources WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id,
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return map[string]string{}, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	_ = json.Unmarshal([]byte(raw), &out)
	return out, nil
}

func (s *Store) SetTags(ctx context.Context, sid, acct, reg, kind, id string, tags map[string]string) error {
	raw, _ := json.Marshal(tags)
	_, err := s.db.WriteDB().ExecContext(ctx,
		`UPDATE rds_resources SET tags_json=? WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		string(raw), sid, acct, reg, kind, id,
	)
	return err
}
