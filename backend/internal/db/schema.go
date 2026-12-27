package db

const schemaSQL = `
CREATE TABLE IF NOT EXISTS sessions (
    id TEXT PRIMARY KEY,
    scenario_id TEXT NOT NULL DEFAULT '',
    account_id TEXT NOT NULL,
    regions_json TEXT NOT NULL,
    air_gapped INTEGER NOT NULL DEFAULT 0,
    status TEXT NOT NULL,
    console_url TEXT NOT NULL,
    gateway_url TEXT NOT NULL,
    starting_principal_arn TEXT NOT NULL,
    started_at TEXT NOT NULL,
    ended_at TEXT,
    name TEXT NOT NULL DEFAULT '',
    persistent INTEGER NOT NULL DEFAULT 0,
    paused_at TEXT NOT NULL DEFAULT '',
    tunnel_token TEXT NOT NULL DEFAULT '',
    default_access_key_id TEXT NOT NULL DEFAULT '',
    runner_vars_json TEXT NOT NULL DEFAULT '{}',
    bootstrap_org INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS iam_principals (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    arn TEXT NOT NULL,
    kind TEXT NOT NULL,
    name TEXT NOT NULL,
    data_json TEXT NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (session_id, arn)
);

CREATE TABLE IF NOT EXISTS iam_policies (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    arn TEXT NOT NULL,
    name TEXT NOT NULL,
    document_json TEXT NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (session_id, arn)
);

CREATE TABLE IF NOT EXISTS resource_policies (
    session_id TEXT NOT NULL,
    resource_arn TEXT NOT NULL,
    document_json TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, resource_arn)
);

CREATE TABLE IF NOT EXISTS sts_sessions (
    access_key_id TEXT PRIMARY KEY,
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    principal_arn TEXT NOT NULL,
    secret_access_key TEXT NOT NULL,
    session_token TEXT NOT NULL,
    session_policy_json TEXT,
    is_root INTEGER NOT NULL DEFAULT 0,
    expires_at TEXT NOT NULL,
    inactive INTEGER NOT NULL DEFAULT 0,
    parent_principal_arn TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS ec2_resources (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    kind TEXT NOT NULL,
    id TEXT NOT NULL,
    data_json TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, kind, id)
);

CREATE TABLE IF NOT EXISTS audit_events (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    service TEXT NOT NULL,
    action TEXT NOT NULL,
    principal_arn TEXT NOT NULL,
    source_ip TEXT NOT NULL DEFAULT '',
    source_vpce TEXT NOT NULL DEFAULT '',
    allowed INTEGER NOT NULL,
    error_code TEXT NOT NULL DEFAULT '',
    resource_arns TEXT NOT NULL DEFAULT '[]',
    timestamp TEXT NOT NULL,
    deny_reason TEXT NOT NULL DEFAULT '',
    matched_source TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS scenario_runs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id TEXT NOT NULL,
    scenario_id TEXT NOT NULL,
    check_results_json TEXT NOT NULL,
    all_passed INTEGER NOT NULL,
    checked_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS org_entities (
    session_id TEXT NOT NULL,
    kind TEXT NOT NULL,
    id TEXT NOT NULL,
    parent_id TEXT NOT NULL DEFAULT '',
    data_json TEXT NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (session_id, kind, id)
);

CREATE TABLE IF NOT EXISTS org_policies (
    session_id TEXT NOT NULL,
    id TEXT NOT NULL,
    name TEXT NOT NULL,
    policy_type TEXT NOT NULL,
    data_json TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, id)
);

CREATE TABLE IF NOT EXISTS org_policy_attachments (
    session_id TEXT NOT NULL,
    policy_id TEXT NOT NULL,
    target_id TEXT NOT NULL,
    PRIMARY KEY (session_id, policy_id, target_id)
);

CREATE TABLE IF NOT EXISTS ct_state (
    session_id TEXT NOT NULL,
    kind TEXT NOT NULL,
    id TEXT NOT NULL,
    data_json TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, kind, id)
);

CREATE TABLE IF NOT EXISTS lambda_functions (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    name TEXT NOT NULL,
    data_json TEXT NOT NULL,
    code_zip BLOB,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, account_id, region, name)
);

CREATE TABLE IF NOT EXISTS lambda_event_sources (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL DEFAULT 'us-east-1',
    uuid TEXT NOT NULL,
    data_json TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, uuid)
);

CREATE TABLE IF NOT EXISTS elbv2_resources (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    kind TEXT NOT NULL,
    id TEXT NOT NULL,
    data_json TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, kind, id)
);

CREATE TABLE IF NOT EXISTS ecr_repositories (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    name TEXT NOT NULL,
    data_json TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, account_id, region, name)
);

CREATE TABLE IF NOT EXISTS ecr_images (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    repo_name TEXT NOT NULL,
    digest TEXT NOT NULL,
    tag TEXT NOT NULL,
    media_type TEXT NOT NULL,
    size_bytes INTEGER NOT NULL DEFAULT 0,
    pushed_at TEXT NOT NULL,
    data_json TEXT NOT NULL,
    PRIMARY KEY (session_id, account_id, region, repo_name, digest, tag)
);

CREATE TABLE IF NOT EXISTS ecs_resources (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    kind TEXT NOT NULL,
    id TEXT NOT NULL,
    data_json TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, kind, id)
);

CREATE TABLE IF NOT EXISTS eks_resources (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    kind TEXT NOT NULL,
    id TEXT NOT NULL,
    data_json TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, account_id, region, kind, id)
);

CREATE TABLE IF NOT EXISTS custom_scenarios (
    id TEXT PRIMARY KEY,
    source TEXT NOT NULL DEFAULT 'custom',
    yaml_text TEXT NOT NULL,
    envelope_json TEXT NOT NULL,
    proveout_status TEXT NOT NULL DEFAULT 'unverified',
    proveout_report_json TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS iam_policy_versions (
    session_id TEXT NOT NULL,
    policy_arn TEXT NOT NULL,
    version_id TEXT NOT NULL,
    document_json TEXT NOT NULL,
    is_default INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    PRIMARY KEY (session_id, policy_arn, version_id)
);

CREATE TABLE IF NOT EXISTS org_tags (
    session_id TEXT NOT NULL,
    resource_id TEXT NOT NULL,
    key TEXT NOT NULL,
    value TEXT NOT NULL,
    PRIMARY KEY (session_id, resource_id, key)
);

CREATE TABLE IF NOT EXISTS org_delegated_admins (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    service_principal TEXT NOT NULL,
    enabled_date TEXT NOT NULL,
    PRIMARY KEY (session_id, account_id, service_principal)
);

CREATE TABLE IF NOT EXISTS ssm_commands (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    command_id TEXT NOT NULL,
    data_json TEXT NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (session_id, command_id)
);

CREATE TABLE IF NOT EXISTS ssm_documents (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    name TEXT NOT NULL,
    data_json TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, account_id, region, name)
);

CREATE TABLE IF NOT EXISTS lambda_versions (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    function_name TEXT NOT NULL,
    version INTEGER NOT NULL,
    data_json TEXT NOT NULL,
    code_zip BLOB,
    created_at TEXT NOT NULL,
    PRIMARY KEY (session_id, account_id, region, function_name, version)
);

CREATE TABLE IF NOT EXISTS lambda_aliases (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    function_name TEXT NOT NULL,
    name TEXT NOT NULL,
    data_json TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, account_id, region, function_name, name)
);

CREATE TABLE IF NOT EXISTS lambda_urls (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    function_name TEXT NOT NULL,
    url_id TEXT NOT NULL,
    data_json TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, account_id, region, function_name)
);
CREATE INDEX IF NOT EXISTS idx_lambda_urls_id ON lambda_urls(session_id, url_id);

CREATE TABLE IF NOT EXISTS lambda_layers (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    layer_name TEXT NOT NULL,
    version INTEGER NOT NULL,
    data_json TEXT NOT NULL,
    code_zip BLOB,
    created_at TEXT NOT NULL,
    PRIMARY KEY (session_id, account_id, region, layer_name, version)
);

CREATE TABLE IF NOT EXISTS lambda_tags (
    session_id TEXT NOT NULL,
    resource_arn TEXT NOT NULL,
    key TEXT NOT NULL,
    value TEXT NOT NULL,
    PRIMARY KEY (session_id, resource_arn, key)
);

CREATE TABLE IF NOT EXISTS lambda_event_invoke_configs (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    function_name TEXT NOT NULL,
    qualifier TEXT NOT NULL DEFAULT '$LATEST',
    data_json TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, account_id, region, function_name, qualifier)
);

CREATE TABLE IF NOT EXISTS fsrs_cards (
    card_id TEXT PRIMARY KEY,
    stability REAL NOT NULL DEFAULT 0,
    difficulty REAL NOT NULL DEFAULT 0,
    elapsed_days REAL NOT NULL DEFAULT 0,
    scheduled_days REAL NOT NULL DEFAULT 0,
    reps INTEGER NOT NULL DEFAULT 0,
    lapses INTEGER NOT NULL DEFAULT 0,
    state TEXT NOT NULL DEFAULT 'new',
    due_at TEXT NOT NULL,
    last_review_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_fsrs_cards_due ON fsrs_cards(due_at);

CREATE TABLE IF NOT EXISTS fsrs_review_logs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    card_id TEXT NOT NULL,
    rating INTEGER NOT NULL,
    state_before TEXT NOT NULL,
    state_after TEXT NOT NULL,
    scheduled_days REAL NOT NULL,
    reviewed_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS exam_attempts (
    id TEXT PRIMARY KEY,
    track TEXT NOT NULL,
    variant INTEGER NOT NULL DEFAULT 0,
    mode TEXT NOT NULL,
    time_limit_minutes INTEGER NOT NULL,
    question_ids_json TEXT NOT NULL,
    option_orders_json TEXT NOT NULL DEFAULT '{}',
    answers_json TEXT NOT NULL,
    status TEXT NOT NULL,
    score_percent REAL NOT NULL DEFAULT 0,
    correct_count INTEGER NOT NULL DEFAULT 0,
    total_count INTEGER NOT NULL DEFAULT 0,
    passed INTEGER NOT NULL DEFAULT 0,
    domain_scores_json TEXT NOT NULL DEFAULT '{}',
    started_at TEXT NOT NULL,
    submitted_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_exam_attempts_started ON exam_attempts(started_at DESC);

CREATE TABLE IF NOT EXISTS console_preferences (
    scope TEXT PRIMARY KEY,
    data_json TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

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
