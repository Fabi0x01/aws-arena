package db

import (
	"database/sql"
	"fmt"
)

// CurrentSchemaVersion is the monotonic PRAGMA user_version targeted by this binary.
const CurrentSchemaVersion = 2

var v1IndexStatements = []string{
	`CREATE INDEX IF NOT EXISTS idx_audit_events_session_acct_id ON audit_events(session_id, account_id, id DESC)`,
	`CREATE INDEX IF NOT EXISTS idx_audit_events_session_acct_allowed_id ON audit_events(session_id, account_id, allowed, id DESC)`,
	`CREATE INDEX IF NOT EXISTS idx_audit_events_session_acct_region ON audit_events(session_id, account_id, region)`,
	`CREATE INDEX IF NOT EXISTS idx_sts_sessions_session ON sts_sessions(session_id)`,
	`CREATE INDEX IF NOT EXISTS idx_scenario_runs_scenario ON scenario_runs(scenario_id, all_passed, checked_at)`,
	`CREATE INDEX IF NOT EXISTS idx_scenario_runs_session ON scenario_runs(session_id)`,
	`CREATE INDEX IF NOT EXISTS idx_fsrs_review_logs_card ON fsrs_review_logs(card_id)`,
	`CREATE INDEX IF NOT EXISTS idx_fsrs_review_logs_reviewed_at ON fsrs_review_logs(reviewed_at)`,
	`CREATE INDEX IF NOT EXISTS idx_ec2_resources_session_acct_kind ON ec2_resources(session_id, account_id, kind, id)`,
	`CREATE INDEX IF NOT EXISTS idx_elbv2_resources_session_acct_kind ON elbv2_resources(session_id, account_id, kind, id)`,
	`CREATE INDEX IF NOT EXISTS idx_ecs_resources_session_acct_kind ON ecs_resources(session_id, account_id, kind, id)`,
	`CREATE INDEX IF NOT EXISTS idx_ecs_resources_session_kind_updated ON ecs_resources(session_id, kind, updated_at DESC)`,
	`CREATE INDEX IF NOT EXISTS idx_eks_resources_session_kind_acct ON eks_resources(session_id, kind, account_id, id)`,
	`CREATE INDEX IF NOT EXISTS idx_iam_principals_session_acct_kind ON iam_principals(session_id, account_id, kind)`,
	`CREATE INDEX IF NOT EXISTS idx_iam_principals_session_kind ON iam_principals(session_id, kind)`,
	`CREATE INDEX IF NOT EXISTS idx_iam_policies_session_acct ON iam_policies(session_id, account_id)`,
	`CREATE INDEX IF NOT EXISTS idx_org_entities_session_kind_parent ON org_entities(session_id, kind, parent_id, id)`,
	`CREATE INDEX IF NOT EXISTS idx_org_policy_attachments_target ON org_policy_attachments(session_id, target_id, policy_id)`,
	`CREATE INDEX IF NOT EXISTS idx_lambda_event_sources_session_acct_reg ON lambda_event_sources(session_id, account_id, region, uuid)`,
	`CREATE INDEX IF NOT EXISTS idx_ssm_commands_session_acct_reg_created ON ssm_commands(session_id, account_id, region, created_at DESC)`,
	`CREATE INDEX IF NOT EXISTS idx_ecr_images_repo_tag ON ecr_images(session_id, account_id, region, repo_name, tag)`,
}

var v2ColumnAdditions = []struct {
	table string
	col   string
	def   string
}{
	{"sessions", "name", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "persistent", "INTEGER NOT NULL DEFAULT 0"},
	{"sessions", "paused_at", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "tunnel_token", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "default_access_key_id", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "runner_vars_json", "TEXT NOT NULL DEFAULT '{}'"},
	{"sts_sessions", "inactive", "INTEGER NOT NULL DEFAULT 0"},
	{"sts_sessions", "parent_principal_arn", "TEXT NOT NULL DEFAULT ''"},
	{"audit_events", "deny_reason", "TEXT NOT NULL DEFAULT ''"},
	{"audit_events", "matched_source", "TEXT NOT NULL DEFAULT ''"},
}

var v2TablesSQL = `
CREATE TABLE IF NOT EXISTS session_snapshots (
    id TEXT PRIMARY KEY,
    session_id TEXT NOT NULL,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    schema_version INTEGER NOT NULL,
    payload_gz BLOB NOT NULL,
    resource_counts_json TEXT NOT NULL DEFAULT '{}',
    size_bytes INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_session_snapshots_session ON session_snapshots(session_id, created_at DESC);

CREATE TABLE IF NOT EXISTS cloudtrail_delivery_watermarks (
    session_id TEXT NOT NULL,
    trail_key TEXT NOT NULL,
    last_event_id INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, trail_key)
);

CREATE TABLE IF NOT EXISTS bridge_state (
    session_id TEXT NOT NULL,
    kind TEXT NOT NULL,
    key TEXT NOT NULL,
    data_json TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, kind, key)
);
`

func runMigrations(sqldb *sql.DB) error {
	var ver int
	if err := sqldb.QueryRow(`PRAGMA user_version;`).Scan(&ver); err != nil {
		return fmt.Errorf("read PRAGMA user_version: %w", err)
	}
	if ver > CurrentSchemaVersion {
		return fmt.Errorf("database schema version %d is newer than supported version %d", ver, CurrentSchemaVersion)
	}

	if _, err := sqldb.Exec(schemaSQL); err != nil {
		return fmt.Errorf("run schema SQL: %w", err)
	}

	if ver < 1 {
		if err := migrateV0ToV1(sqldb); err != nil {
			return fmt.Errorf("migrate v0->v1: %w", err)
		}
		ver = 1
	}

	if ver < 2 {
		if err := migrateV1ToV2(sqldb); err != nil {
			return fmt.Errorf("migrate v1->v2: %w", err)
		}
	}

	return nil
}

func migrateV0ToV1(sqldb *sql.DB) error {
	if err := migrateEKSResourcesPK(sqldb); err != nil {
		return err
	}
	if err := migrateLambdaEventSourcesRegion(sqldb); err != nil {
		return err
	}
	if err := migrateAuditEventsResourceARNs(sqldb); err != nil {
		return err
	}
	for _, stmt := range v1IndexStatements {
		if _, err := sqldb.Exec(stmt); err != nil {
			return fmt.Errorf("create index %q: %w", stmt, err)
		}
	}
	if _, err := sqldb.Exec(`PRAGMA user_version = 1;`); err != nil {
		return fmt.Errorf("set user_version=1: %w", err)
	}
	return nil
}

func migrateV1ToV2(sqldb *sql.DB) error {
	for _, add := range v2ColumnAdditions {
		if err := addColumnIfMissing(sqldb, add.table, add.col, add.def); err != nil {
			return err
		}
	}
	if _, err := sqldb.Exec(v2TablesSQL); err != nil {
		return fmt.Errorf("create v2 tables: %w", err)
	}
	if _, err := sqldb.Exec(`CREATE INDEX IF NOT EXISTS idx_sessions_status_persistent ON sessions(status, persistent, started_at DESC)`); err != nil {
		return fmt.Errorf("create idx_sessions_status_persistent: %w", err)
	}
	if _, err := sqldb.Exec(`PRAGMA user_version = 2;`); err != nil {
		return fmt.Errorf("set user_version=2: %w", err)
	}
	return nil
}

func addColumnIfMissing(sqldb *sql.DB, table, col, def string) error {
	rows, err := sqldb.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return fmt.Errorf("inspect %s: %w", table, err)
	}
	defer rows.Close()

	hasTable := false
	hasCol := false
	for rows.Next() {
		hasTable = true
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return fmt.Errorf("scan %s pragma: %w", table, err)
		}
		if name == col {
			hasCol = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !hasTable || hasCol {
		return nil
	}
	if _, err := sqldb.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, col, def)); err != nil {
		return fmt.Errorf("add %s.%s: %w", table, col, err)
	}
	return nil
}

func migrateEKSResourcesPK(sqldb *sql.DB) error {
	rows, err := sqldb.Query(`PRAGMA table_info(eks_resources)`)
	if err != nil {
		return fmt.Errorf("inspect eks_resources: %w", err)
	}
	defer rows.Close()
	pkCols := make(map[string]int)
	hasTable := false
	for rows.Next() {
		hasTable = true
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return fmt.Errorf("scan eks_resources pragma: %w", err)
		}
		if pk > 0 {
			pkCols[name] = pk
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !hasTable {
		return nil
	}
	if pkCols["session_id"] == 1 && pkCols["account_id"] == 2 && pkCols["region"] == 3 && pkCols["kind"] == 4 && pkCols["id"] == 5 {
		return nil
	}
	tx, err := sqldb.Begin()
	if err != nil {
		return fmt.Errorf("begin eks_resources migration: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	stmts := []string{
		`CREATE TABLE eks_resources_new (
			session_id TEXT NOT NULL,
			account_id TEXT NOT NULL,
			region TEXT NOT NULL,
			kind TEXT NOT NULL,
			id TEXT NOT NULL,
			data_json TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			PRIMARY KEY (session_id, account_id, region, kind, id)
		)`,
		`INSERT INTO eks_resources_new (session_id, account_id, region, kind, id, data_json, updated_at)
		 SELECT session_id, account_id, region, kind, id, data_json, updated_at FROM eks_resources`,
		`DROP TABLE eks_resources`,
		`ALTER TABLE eks_resources_new RENAME TO eks_resources`,
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("migrate eks_resources: %w", err)
		}
	}
	return tx.Commit()
}

func migrateLambdaEventSourcesRegion(sqldb *sql.DB) error {
	return addColumnIfMissing(sqldb, "lambda_event_sources", "region", "TEXT NOT NULL DEFAULT 'us-east-1'")
}

func migrateAuditEventsResourceARNs(sqldb *sql.DB) error {
	return addColumnIfMissing(sqldb, "audit_events", "resource_arns", "TEXT NOT NULL DEFAULT '[]'")
}
