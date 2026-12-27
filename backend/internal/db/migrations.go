package db

import (
	"database/sql"
	"fmt"
)

// CurrentSchemaVersion is the monotonic PRAGMA user_version targeted by this binary.
const CurrentSchemaVersion = 10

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

var v3TablesSQL = `
CREATE TABLE IF NOT EXISTS sso_instances (
    session_id TEXT NOT NULL,
    instance_arn TEXT NOT NULL,
    identity_store_id TEXT NOT NULL,
    name TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'ACTIVE',
    created_at TEXT NOT NULL,
    PRIMARY KEY (session_id, instance_arn)
);

CREATE TABLE IF NOT EXISTS sso_identities (
    session_id TEXT NOT NULL,
    identity_store_id TEXT NOT NULL,
    id TEXT NOT NULL,
    kind TEXT NOT NULL,
    name TEXT NOT NULL,
    data_json TEXT NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (session_id, identity_store_id, id)
);
CREATE INDEX IF NOT EXISTS idx_sso_identities_kind_name ON sso_identities(session_id, identity_store_id, kind, name);

CREATE TABLE IF NOT EXISTS sso_memberships (
    session_id TEXT NOT NULL,
    identity_store_id TEXT NOT NULL,
    membership_id TEXT NOT NULL,
    group_id TEXT NOT NULL,
    member_user_id TEXT NOT NULL,
    PRIMARY KEY (session_id, identity_store_id, membership_id)
);
CREATE INDEX IF NOT EXISTS idx_sso_memberships_group ON sso_memberships(session_id, identity_store_id, group_id);
CREATE INDEX IF NOT EXISTS idx_sso_memberships_user ON sso_memberships(session_id, identity_store_id, member_user_id);

CREATE TABLE IF NOT EXISTS sso_permission_sets (
    session_id TEXT NOT NULL,
    instance_arn TEXT NOT NULL,
    permission_set_arn TEXT NOT NULL,
    name TEXT NOT NULL,
    data_json TEXT NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (session_id, permission_set_arn)
);

CREATE TABLE IF NOT EXISTS sso_account_assignments (
    session_id TEXT NOT NULL,
    instance_arn TEXT NOT NULL,
    account_id TEXT NOT NULL,
    permission_set_arn TEXT NOT NULL,
    principal_type TEXT NOT NULL,
    principal_id TEXT NOT NULL,
    role_arn TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    PRIMARY KEY (session_id, instance_arn, account_id, permission_set_arn, principal_type, principal_id)
);
CREATE INDEX IF NOT EXISTS idx_sso_assignments_acct_ps ON sso_account_assignments(session_id, account_id, permission_set_arn);

CREATE TABLE IF NOT EXISTS billing_budgets (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    budget_name TEXT NOT NULL,
    data_json TEXT NOT NULL,
    notifications_json TEXT NOT NULL DEFAULT '[]',
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, account_id, budget_name)
);

CREATE TABLE IF NOT EXISTS resource_groups (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    name TEXT NOT NULL,
    arn TEXT NOT NULL,
    data_json TEXT NOT NULL,
    tags_json TEXT NOT NULL DEFAULT '{}',
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, arn)
);
CREATE INDEX IF NOT EXISTS idx_resource_groups_acct_reg ON resource_groups(session_id, account_id, region);

CREATE TABLE IF NOT EXISTS resource_tags_overlay (
    session_id TEXT NOT NULL,
    resource_arn TEXT NOT NULL,
    key TEXT NOT NULL,
    value TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, resource_arn, key)
);

CREATE TABLE IF NOT EXISTS ram_resource_shares (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    share_arn TEXT NOT NULL,
    data_json TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, share_arn)
);
CREATE INDEX IF NOT EXISTS idx_ram_shares_acct_reg ON ram_resource_shares(session_id, account_id, region);

CREATE TABLE IF NOT EXISTS ram_associations (
    session_id TEXT NOT NULL,
    share_arn TEXT NOT NULL,
    association_type TEXT NOT NULL,
    associated_entity TEXT NOT NULL,
    resource_type TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'ASSOCIATED',
    created_at TEXT NOT NULL,
    PRIMARY KEY (session_id, share_arn, association_type, associated_entity)
);
CREATE INDEX IF NOT EXISTS idx_ram_assoc_entity ON ram_associations(session_id, association_type, associated_entity);

CREATE TABLE IF NOT EXISTS sechub_state (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    kind TEXT NOT NULL,
    key TEXT NOT NULL,
    data_json TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, account_id, region, kind, key)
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
		ver = 2
	}

	if ver < 3 {
		if err := migrateV2ToV3(sqldb); err != nil {
			return fmt.Errorf("migrate v2->v3: %w", err)
		}
		ver = 3
	}

	if ver < 4 {
		if err := migrateV3ToV4(sqldb); err != nil {
			return fmt.Errorf("migrate v3->v4: %w", err)
		}
		ver = 4
	}

	if ver < 5 {
		if err := migrateV4ToV5(sqldb); err != nil {
			return fmt.Errorf("migrate v4->v5: %w", err)
		}
		ver = 5
	}

	if ver < 6 {
		if err := migrateV5ToV6(sqldb); err != nil {
			return fmt.Errorf("migrate v5->v6: %w", err)
		}
		ver = 6
	}

	if ver < 7 {
		if err := migrateV6ToV7(sqldb); err != nil {
			return fmt.Errorf("migrate v6->v7: %w", err)
		}
		ver = 7
	}

	if ver < 8 {
		if err := migrateV7ToV8(sqldb); err != nil {
			return fmt.Errorf("migrate v7->v8: %w", err)
		}
		ver = 8
	}

	if ver < 9 {
		if err := migrateV8ToV9(sqldb); err != nil {
			return fmt.Errorf("migrate v8->v9: %w", err)
		}
		ver = 9
	}

	if ver < 10 {
		if err := migrateV9ToV10(sqldb); err != nil {
			return fmt.Errorf("migrate v9->v10: %w", err)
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

var v4TablesSQL = `
CREATE TABLE IF NOT EXISTS sfn_state_machines (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    arn TEXT NOT NULL,
    name TEXT NOT NULL,
    data_json TEXT NOT NULL,
    tags_json TEXT NOT NULL DEFAULT '{}',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, arn)
);
CREATE INDEX IF NOT EXISTS idx_sfn_sm_acct_reg ON sfn_state_machines(session_id, account_id, region);

CREATE TABLE IF NOT EXISTS sfn_executions (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    execution_arn TEXT NOT NULL,
    state_machine_arn TEXT NOT NULL,
    name TEXT NOT NULL,
    status TEXT NOT NULL,
    data_json TEXT NOT NULL,
    start_date TEXT NOT NULL,
    stop_date TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (session_id, execution_arn)
);
CREATE INDEX IF NOT EXISTS idx_sfn_exec_sm ON sfn_executions(session_id, state_machine_arn, start_date DESC);

CREATE TABLE IF NOT EXISTS sfn_execution_history (
    session_id TEXT NOT NULL,
    execution_arn TEXT NOT NULL,
    event_id INTEGER NOT NULL,
    event_type TEXT NOT NULL,
    data_json TEXT NOT NULL,
    timestamp TEXT NOT NULL,
    PRIMARY KEY (session_id, execution_arn, event_id)
);

CREATE TABLE IF NOT EXISTS cfn_stacks (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    stack_id TEXT NOT NULL,
    stack_name TEXT NOT NULL,
    status TEXT NOT NULL,
    data_json TEXT NOT NULL,
    template_body TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, stack_id)
);
CREATE INDEX IF NOT EXISTS idx_cfn_stacks_name ON cfn_stacks(session_id, account_id, region, stack_name);

CREATE TABLE IF NOT EXISTS cfn_stack_resources (
    session_id TEXT NOT NULL,
    stack_id TEXT NOT NULL,
    logical_id TEXT NOT NULL,
    physical_id TEXT NOT NULL,
    resource_type TEXT NOT NULL,
    status TEXT NOT NULL,
    data_json TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, stack_id, logical_id)
);

CREATE TABLE IF NOT EXISTS cfn_stack_events (
    session_id TEXT NOT NULL,
    stack_id TEXT NOT NULL,
    event_id TEXT NOT NULL,
    seq INTEGER NOT NULL,
    data_json TEXT NOT NULL,
    timestamp TEXT NOT NULL,
    PRIMARY KEY (session_id, stack_id, event_id)
);
CREATE INDEX IF NOT EXISTS idx_cfn_events_stack_seq ON cfn_stack_events(session_id, stack_id, seq DESC);

CREATE TABLE IF NOT EXISTS cfn_change_sets (
    session_id TEXT NOT NULL,
    stack_id TEXT NOT NULL,
    change_set_id TEXT NOT NULL,
    change_set_name TEXT NOT NULL,
    data_json TEXT NOT NULL,
    template_body TEXT NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (session_id, change_set_id)
);

CREATE TABLE IF NOT EXISTS eb_pipes (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    name TEXT NOT NULL,
    arn TEXT NOT NULL,
    state TEXT NOT NULL,
    data_json TEXT NOT NULL,
    tags_json TEXT NOT NULL DEFAULT '{}',
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, account_id, region, name)
);
`

func migrateV2ToV3(sqldb *sql.DB) error {
	if err := addColumnIfMissing(sqldb, "sessions", "bootstrap_org", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if _, err := sqldb.Exec(v3TablesSQL); err != nil {
		return fmt.Errorf("create v3 tables: %w", err)
	}
	if _, err := sqldb.Exec(`PRAGMA user_version = 3;`); err != nil {
		return fmt.Errorf("set user_version=3: %w", err)
	}
	return nil
}

var v5TablesSQL = `
CREATE TABLE IF NOT EXISTS rds_resources (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    kind TEXT NOT NULL,
    id TEXT NOT NULL,
    data_json TEXT NOT NULL,
    tags_json TEXT NOT NULL DEFAULT '{}',
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, account_id, region, kind, id)
);
CREATE INDEX IF NOT EXISTS idx_rds_resources_sess_kind ON rds_resources(session_id, kind, account_id, region);

CREATE TABLE IF NOT EXISTS elasticache_resources (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    kind TEXT NOT NULL,
    id TEXT NOT NULL,
    data_json TEXT NOT NULL,
    tags_json TEXT NOT NULL DEFAULT '{}',
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, account_id, region, kind, id)
);
CREATE INDEX IF NOT EXISTS idx_ec_resources_sess_kind ON elasticache_resources(session_id, kind, account_id, region);

CREATE TABLE IF NOT EXISTS redshift_resources (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    kind TEXT NOT NULL,
    id TEXT NOT NULL,
    data_json TEXT NOT NULL,
    tags_json TEXT NOT NULL DEFAULT '{}',
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, account_id, region, kind, id)
);
CREATE INDEX IF NOT EXISTS idx_rs_resources_sess_kind ON redshift_resources(session_id, kind, account_id, region);
`

func migrateV3ToV4(sqldb *sql.DB) error {
	if _, err := sqldb.Exec(v4TablesSQL); err != nil {
		return fmt.Errorf("create v4 tables: %w", err)
	}
	if _, err := sqldb.Exec(`PRAGMA user_version = 4;`); err != nil {
		return fmt.Errorf("set user_version=4: %w", err)
	}
	return nil
}

var v6TablesSQL = `
CREATE TABLE IF NOT EXISTS cloudmap_resources (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    kind TEXT NOT NULL,
    id TEXT NOT NULL,
    data_json TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, account_id, region, kind, id)
);
CREATE INDEX IF NOT EXISTS idx_cloudmap_sess_kind ON cloudmap_resources(session_id, kind, account_id, region);
`

func migrateV4ToV5(sqldb *sql.DB) error {
	if _, err := sqldb.Exec(v5TablesSQL); err != nil {
		return fmt.Errorf("create v5 tables: %w", err)
	}
	if _, err := sqldb.Exec(`PRAGMA user_version = 5;`); err != nil {
		return fmt.Errorf("set user_version=5: %w", err)
	}
	return nil
}

func migrateV5ToV6(sqldb *sql.DB) error {
	if _, err := sqldb.Exec(v6TablesSQL); err != nil {
		return fmt.Errorf("create v6 tables: %w", err)
	}
	if _, err := sqldb.Exec(`PRAGMA user_version = 6;`); err != nil {
		return fmt.Errorf("set user_version=6: %w", err)
	}
	return nil
}

var v7TablesSQL = `
CREATE TABLE IF NOT EXISTS cicd_resources (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    kind TEXT NOT NULL,
    id TEXT NOT NULL,
    data_json TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, account_id, region, kind, id)
);
CREATE INDEX IF NOT EXISTS idx_cicd_sess_kind ON cicd_resources(session_id, kind, account_id, region);

CREATE TABLE IF NOT EXISTS dataplane_resources (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    kind TEXT NOT NULL,
    id TEXT NOT NULL,
    data_json TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, account_id, region, kind, id)
);
CREATE INDEX IF NOT EXISTS idx_dataplane_sess_kind ON dataplane_resources(session_id, kind, account_id, region);
`

func migrateV6ToV7(sqldb *sql.DB) error {
	if _, err := sqldb.Exec(v7TablesSQL); err != nil {
		return fmt.Errorf("create v7 tables: %w", err)
	}
	if _, err := sqldb.Exec(`PRAGMA user_version = 7;`); err != nil {
		return fmt.Errorf("set user_version=7: %w", err)
	}
	return nil
}

var v8TablesSQL = `
CREATE TABLE IF NOT EXISTS config_resources (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    kind TEXT NOT NULL,
    id TEXT NOT NULL,
    data_json TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, account_id, region, kind, id)
);
CREATE INDEX IF NOT EXISTS idx_config_sess_kind ON config_resources(session_id, kind, account_id, region);

CREATE TABLE IF NOT EXISTS guardduty_resources (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    kind TEXT NOT NULL,
    id TEXT NOT NULL,
    data_json TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, account_id, region, kind, id)
);
CREATE INDEX IF NOT EXISTS idx_guardduty_sess_kind ON guardduty_resources(session_id, kind, account_id, region);

CREATE TABLE IF NOT EXISTS backup_resources (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    kind TEXT NOT NULL,
    id TEXT NOT NULL,
    data_json TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, account_id, region, kind, id)
);
CREATE INDEX IF NOT EXISTS idx_backup_sess_kind ON backup_resources(session_id, kind, account_id, region);

CREATE TABLE IF NOT EXISTS extra_services_resources (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    kind TEXT NOT NULL,
    id TEXT NOT NULL,
    data_json TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, account_id, region, kind, id)
);
CREATE INDEX IF NOT EXISTS idx_extra_services_sess_kind ON extra_services_resources(session_id, kind, account_id, region);
`

func migrateV7ToV8(sqldb *sql.DB) error {
	if _, err := sqldb.Exec(v8TablesSQL); err != nil {
		return fmt.Errorf("create v8 tables: %w", err)
	}
	if _, err := sqldb.Exec(`PRAGMA user_version = 8;`); err != nil {
		return fmt.Errorf("set user_version=8: %w", err)
	}
	return nil
}

func migrateV8ToV9(sqldb *sql.DB) error {
	if err := addColumnIfMissing(sqldb, "exam_attempts", "variant", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return fmt.Errorf("add exam_attempts.variant: %w", err)
	}
	if _, err := sqldb.Exec(`PRAGMA user_version = 9;`); err != nil {
		return fmt.Errorf("set user_version=9: %w", err)
	}
	return nil
}

func migrateV9ToV10(sqldb *sql.DB) error {
	if err := addColumnIfMissing(sqldb, "exam_attempts", "option_orders_json", "TEXT NOT NULL DEFAULT '{}'"); err != nil {
		return fmt.Errorf("add exam_attempts.option_orders_json: %w", err)
	}
	if _, err := sqldb.Exec(`PRAGMA user_version = 10;`); err != nil {
		return fmt.Errorf("set user_version=10: %w", err)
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
