package arena

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"slices"
	"strings"
	"time"
)

const (
	// SnapshotSchemaVersion is the current snapshot bundle format version.
	SnapshotSchemaVersion = 9
	// SnapshotScope honestly documents what is captured in control-plane snapshots.
	SnapshotScope = "control-plane-sqlite"
	// maxSnapshotUncompressedBytes bounds snapshot decompression against gzip bombs.
	maxSnapshotUncompressedBytes = 64 << 20 // 64 MiB
)

// ErrSnapshotNotFound is returned when a snapshot ID does not exist for the target session.
var ErrSnapshotNotFound = errors.New("snapshot not found")

// ErrInvalidSnapshot is returned when snapshot inputs or payloads fail validation.
var ErrInvalidSnapshot = errors.New("invalid snapshot")

var snapshotExcluded = []string{
	"Floci emulator state (S3/DynamoDB/SQS/KMS/etc.; persisted on disk for persistent sandboxes)",
	"live container rootfs & EBS/EFS/ECR disk bytes",
	"EKS kind cluster etcd",
}

// snapshotControlPlaneTables lists all 57 session-scoped control-plane SQLite tables.
// Explicitly excludes scenario_runs (user progress) and audit_events (append-only audit trail).
var snapshotControlPlaneTables = []string{
	"iam_principals",
	"iam_policies",
	"iam_policy_versions",
	"resource_policies",
	"sts_sessions",
	"ec2_resources",
	"org_entities",
	"org_policies",
	"org_policy_attachments",
	"org_tags",
	"org_delegated_admins",
	"ct_state",
	"lambda_functions",
	"lambda_versions",
	"lambda_aliases",
	"lambda_urls",
	"lambda_layers",
	"lambda_tags",
	"lambda_event_sources",
	"lambda_event_invoke_configs",
	"elbv2_resources",
	"ecr_repositories",
	"ecr_images",
	"ecs_resources",
	"eks_resources",
	"ssm_commands",
	"bridge_state",
	"cloudtrail_delivery_watermarks",
	"sso_instances",
	"sso_identities",
	"sso_memberships",
	"sso_permission_sets",
	"sso_account_assignments",
	"billing_budgets",
	"resource_groups",
	"resource_tags_overlay",
	"ram_resource_shares",
	"ram_associations",
	"sechub_state",
	"sfn_state_machines",
	"sfn_executions",
	"sfn_execution_history",
	"cfn_stacks",
	"cfn_stack_resources",
	"cfn_stack_events",
	"cfn_change_sets",
	"eb_pipes",
	"rds_resources",
	"elasticache_resources",
	"redshift_resources",
	"cloudmap_resources",
	"cicd_resources",
	"dataplane_resources",
	"config_resources",
	"guardduty_resources",
	"backup_resources",
	"extra_services_resources",
}

var snapshotAllowedTableSet = func() map[string]bool {
	m := make(map[string]bool, len(snapshotControlPlaneTables))
	for _, t := range snapshotControlPlaneTables {
		m[t] = true
	}
	return m
}()

// SnapshotMeta describes a saved control-plane snapshot without returning its raw gzip payload.
type SnapshotMeta struct {
	ID             string         `json:"id"`
	SessionID      string         `json:"session_id"`
	Name           string         `json:"name"`
	Description    string         `json:"description,omitempty"`
	CreatedAt      string         `json:"created_at"`
	SchemaVersion  int            `json:"schema_version"`
	Scope          string         `json:"scope"`
	Excluded       []string       `json:"excluded"`
	ResourceCounts map[string]int `json:"resource_counts"`
	SizeBytes      int            `json:"size_bytes"`
}

// RestoreResult summarizes a completed snapshot restore and surfaces honest scope warnings.
type RestoreResult struct {
	Snapshot       SnapshotMeta `json:"snapshot"`
	SessionID      string       `json:"session_id"`
	RestoredTables int          `json:"restored_tables"`
	RestoredRows   int          `json:"restored_rows"`
	Warnings       []string     `json:"warnings,omitempty"`
}

type snapshotTableData struct {
	Columns  []string `json:"columns"`
	BlobCols []string `json:"blob_cols,omitempty"`
	Rows     [][]any  `json:"rows"`
}

type snapshotBundle struct {
	SchemaVersion int                          `json:"schema_version"`
	Scope         string                       `json:"scope"`
	Excluded      []string                     `json:"excluded"`
	CreatedAt     string                       `json:"created_at"`
	TunnelToken    string                       `json:"tunnel_token,omitempty"`
	DefaultAKID    string                       `json:"default_access_key_id,omitempty"`
	FlociDataTarGZ string                       `json:"floci_data_tar_gz,omitempty"`
	Tables         map[string]snapshotTableData `json:"tables"`
}

type tableColInfo struct {
	name   string
	isBlob bool
}

func randomSnapshotID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "snap-" + hex.EncodeToString(b[:])
}

func readTableColumns(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, table string) ([]tableColInfo, error) {
	if !snapshotAllowedTableSet[table] {
		return nil, fmt.Errorf("%w: disallowed table %q", ErrInvalidSnapshot, table)
	}
	rows, err := q.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var cols []tableColInfo
	for rows.Next() {
		var (
			cid      int
			name     string
			colType  string
			notNull  int
			dflt     sql.NullString
			pk       int
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			return nil, err
		}
		isBlob := strings.Contains(strings.ToUpper(colType), "BLOB") || name == "code_zip"
		cols = append(cols, tableColInfo{name: name, isBlob: isBlob})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return cols, nil
}

// CreateSnapshot captures a consistent read-transaction snapshot of all 28 session-scoped
// control-plane SQLite tables for a persistent session.
func (sm *SessionManager) CreateSnapshot(ctx context.Context, sid, name, description string) (*SnapshotMeta, error) {
	if sm.store == nil {
		return nil, ErrSessionNotFound
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("%w: name is required", ErrInvalidSnapshot)
	}
	if len(name) > 128 {
		return nil, fmt.Errorf("%w: name must be 128 characters or fewer", ErrInvalidSnapshot)
	}
	description = strings.TrimSpace(description)

	sess, err := sm.loadSession(ctx, sid)
	if err != nil {
		return nil, err
	}
	if !sess.Persistent {
		return nil, ErrNotPersistent
	}

	tx, err := sm.store.ReadDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin snapshot read tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	createdAt := time.Now().UTC().Format(time.RFC3339)
	bundle := snapshotBundle{
		SchemaVersion: SnapshotSchemaVersion,
		Scope:         SnapshotScope,
		Excluded:      append([]string(nil), snapshotExcluded...),
		CreatedAt:     createdAt,
		TunnelToken:   sess.TunnelToken,
		DefaultAKID:   sess.DefaultAccessKeyID,
		Tables:        make(map[string]snapshotTableData, len(snapshotControlPlaneTables)),
	}
	counts := make(map[string]int, len(snapshotControlPlaneTables))

	for _, tbl := range snapshotControlPlaneTables {
		cols, cErr := readTableColumns(ctx, tx, tbl)
		if cErr != nil {
			return nil, fmt.Errorf("inspect table %s: %w", tbl, cErr)
		}
		colNames := make([]string, len(cols))
		var blobCols []string
		for i, c := range cols {
			colNames[i] = c.name
			if c.isBlob {
				blobCols = append(blobCols, c.name)
			}
		}
		query := fmt.Sprintf("SELECT %s FROM %s WHERE session_id = ?", strings.Join(colNames, ", "), tbl)
		rows, qErr := tx.QueryContext(ctx, query, sid)
		if qErr != nil {
			return nil, fmt.Errorf("export table %s: %w", tbl, qErr)
		}
		var exported [][]any
		for rows.Next() {
			rawVals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range rawVals {
				ptrs[i] = &rawVals[i]
			}
			if sErr := rows.Scan(ptrs...); sErr != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("scan table %s: %w", tbl, sErr)
			}
			rowOut := make([]any, len(cols))
			for i, v := range rawVals {
				switch x := v.(type) {
				case nil:
					rowOut[i] = nil
				case []byte:
					if cols[i].isBlob {
						rowOut[i] = base64.StdEncoding.EncodeToString(x)
					} else {
						rowOut[i] = string(x)
					}
				default:
					rowOut[i] = x
				}
			}
			exported = append(exported, rowOut)
		}
		if rErr := rows.Err(); rErr != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("iterate table %s: %w", tbl, rErr)
		}
		_ = rows.Close()
		bundle.Tables[tbl] = snapshotTableData{
			Columns:  colNames,
			BlobCols: blobCols,
			Rows:     exported,
		}
		if len(exported) > 0 {
			counts[tbl] = len(exported)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit snapshot read tx: %w", err)
	}

	metaScope := SnapshotScope
	metaExcluded := append([]string(nil), snapshotExcluded...)
	if sm.emu != nil {
		if tarGZ, tErr := sm.emu.ExportDataTarball(ctx, sid); tErr == nil && len(tarGZ) > 0 {
			bundle.FlociDataTarGZ = base64.StdEncoding.EncodeToString(tarGZ)
			bundle.Scope = "unified-sqlite-and-floci"
			filteredEx := make([]string, 0, len(snapshotExcluded))
			for _, ex := range snapshotExcluded {
				if !strings.HasPrefix(ex, "Floci emulator state") {
					filteredEx = append(filteredEx, ex)
				}
			}
			bundle.Excluded = filteredEx
			metaScope = bundle.Scope
			metaExcluded = filteredEx
		}
	}

	rawJSON, err := json.Marshal(bundle)
	if err != nil {
		return nil, fmt.Errorf("marshal snapshot bundle: %w", err)
	}
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	if _, err := gw.Write(rawJSON); err != nil {
		_ = gw.Close()
		return nil, fmt.Errorf("compress snapshot bundle: %w", err)
	}
	if err := gw.Close(); err != nil {
		return nil, fmt.Errorf("finalize snapshot gzip: %w", err)
	}
	countsJSON, _ := json.Marshal(counts)
	snapID := randomSnapshotID()
	payloadGZ := gzBuf.Bytes()

	if _, err := sm.store.WriteDB().ExecContext(ctx, `
		INSERT INTO session_snapshots (
			id, session_id, name, description, created_at, schema_version,
			payload_gz, resource_counts_json, size_bytes
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, snapID, sid, name, description, createdAt, SnapshotSchemaVersion, payloadGZ, string(countsJSON), len(payloadGZ)); err != nil {
		return nil, fmt.Errorf("insert snapshot %s: %w", snapID, err)
	}

	return &SnapshotMeta{
		ID:             snapID,
		SessionID:      sid,
		Name:           name,
		Description:    description,
		CreatedAt:      createdAt,
		SchemaVersion:  SnapshotSchemaVersion,
		Scope:          metaScope,
		Excluded:       metaExcluded,
		ResourceCounts: counts,
		SizeBytes:      len(payloadGZ),
	}, nil
}

// ListSnapshots returns metadata for all snapshots belonging to sid without raw payloads.
func (sm *SessionManager) ListSnapshots(ctx context.Context, sid string) ([]SnapshotMeta, error) {
	if _, err := sm.loadSession(ctx, sid); err != nil {
		return nil, err
	}
	rows, err := sm.store.ReadDB().QueryContext(ctx, `
		SELECT id, session_id, name, description, created_at, schema_version, resource_counts_json, size_bytes
		FROM session_snapshots
		WHERE session_id = ?
		ORDER BY created_at DESC, id DESC
	`, sid)
	if err != nil {
		return nil, fmt.Errorf("list snapshots for %s: %w", sid, err)
	}
	defer rows.Close()

	out := make([]SnapshotMeta, 0)
	for rows.Next() {
		var (
			m          SnapshotMeta
			countsJSON string
		)
		if err := rows.Scan(&m.ID, &m.SessionID, &m.Name, &m.Description, &m.CreatedAt, &m.SchemaVersion, &countsJSON, &m.SizeBytes); err != nil {
			return nil, fmt.Errorf("scan snapshot metadata: %w", err)
		}
		m.Scope = SnapshotScope
		m.Excluded = append([]string(nil), snapshotExcluded...)
		m.ResourceCounts = map[string]int{}
		_ = json.Unmarshal([]byte(countsJSON), &m.ResourceCounts)
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate snapshots: %w", err)
	}
	return out, nil
}

// DeleteSnapshot deletes a snapshot strictly scoped to session_id == sid.
func (sm *SessionManager) DeleteSnapshot(ctx context.Context, sid, snapID string) error {
	if sm.store == nil {
		return ErrSnapshotNotFound
	}
	res, err := sm.store.WriteDB().ExecContext(ctx, `DELETE FROM session_snapshots WHERE id = ? AND session_id = ?`, snapID, sid)
	if err != nil {
		return fmt.Errorf("delete snapshot %s: %w", snapID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrSnapshotNotFound
	}
	return nil
}

// RestoreSnapshot validates and restores a control-plane snapshot into sid.
// If sid is currently active, onBeforeRestore and onAfterRestore hooks are executed around the DB transaction.
func (sm *SessionManager) RestoreSnapshot(ctx context.Context, sid, snapID string) (*RestoreResult, error) {
	sm.lifecycleMu.Lock()
	defer sm.lifecycleMu.Unlock()

	sess, err := sm.loadSession(ctx, sid)
	if err != nil {
		return nil, err
	}
	if !sess.Persistent {
		return nil, ErrNotPersistent
	}

	var (
		meta       SnapshotMeta
		countsJSON string
		payloadGZ  []byte
	)
	err = sm.store.ReadDB().QueryRowContext(ctx, `
		SELECT id, session_id, name, description, created_at, schema_version, resource_counts_json, size_bytes, payload_gz
		FROM session_snapshots
		WHERE id = ? AND session_id = ?
	`, snapID, sid).Scan(&meta.ID, &meta.SessionID, &meta.Name, &meta.Description, &meta.CreatedAt, &meta.SchemaVersion, &countsJSON, &meta.SizeBytes, &payloadGZ)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrSnapshotNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("load snapshot %s: %w", snapID, err)
	}
	meta.Scope = SnapshotScope
	meta.Excluded = append([]string(nil), snapshotExcluded...)
	meta.ResourceCounts = map[string]int{}
	_ = json.Unmarshal([]byte(countsJSON), &meta.ResourceCounts)

	gz, err := gzip.NewReader(bytes.NewReader(payloadGZ))
	if err != nil {
		return nil, fmt.Errorf("%w: corrupt gzip payload: %v", ErrInvalidSnapshot, err)
	}
	rawJSON, err := io.ReadAll(io.LimitReader(gz, maxSnapshotUncompressedBytes+1))
	_ = gz.Close()
	if err != nil {
		return nil, fmt.Errorf("%w: failed reading gzip payload: %v", ErrInvalidSnapshot, err)
	}
	if len(rawJSON) > maxSnapshotUncompressedBytes {
		return nil, fmt.Errorf("%w: snapshot exceeds maximum uncompressed size of 64 MiB", ErrInvalidSnapshot)
	}

	var bundle snapshotBundle
	dec := json.NewDecoder(bytes.NewReader(rawJSON))
	dec.UseNumber()
	if err := dec.Decode(&bundle); err != nil {
		return nil, fmt.Errorf("%w: invalid snapshot JSON: %v", ErrInvalidSnapshot, err)
	}
	if bundle.SchemaVersion <= 0 || bundle.SchemaVersion > SnapshotSchemaVersion {
		return nil, fmt.Errorf("%w: unsupported snapshot schema_version %d", ErrInvalidSnapshot, bundle.SchemaVersion)
	}
	for tbl := range bundle.Tables {
		if !snapshotAllowedTableSet[tbl] {
			return nil, fmt.Errorf("%w: unexpected table %q in snapshot", ErrInvalidSnapshot, tbl)
		}
	}

	// Validate target column names against current schema before pausing/restoring.
	validColsByTable := make(map[string]map[string]bool, len(snapshotControlPlaneTables))
	blobColsByTable := make(map[string]map[string]bool, len(snapshotControlPlaneTables))
	for tbl, td := range bundle.Tables {
		cols, cErr := readTableColumns(ctx, sm.store.ReadDB(), tbl)
		if cErr != nil {
			return nil, fmt.Errorf("inspect table %s: %w", tbl, cErr)
		}
		validSet := make(map[string]bool, len(cols))
		blobSet := make(map[string]bool)
		for _, c := range cols {
			validSet[c.name] = true
			if c.isBlob {
				blobSet[c.name] = true
			}
		}
		validColsByTable[tbl] = validSet
		blobColsByTable[tbl] = blobSet
		for _, col := range td.Columns {
			if !validSet[col] {
				return nil, fmt.Errorf("%w: unknown column %s.%s", ErrInvalidSnapshot, tbl, col)
			}
		}
	}

	// Validate and materialize all rows BEFORE invoking onBeforeRestore or opening a write tx.
	type preparedTableInsert struct {
		table     string
		insertSQL string
		rows      [][]any
	}
	var preparedInserts []preparedTableInsert
	nowUnix := float64(time.Now().UTC().Unix())
	for _, tbl := range snapshotControlPlaneTables {
		td, ok := bundle.Tables[tbl]
		if !ok || len(td.Rows) == 0 || len(td.Columns) == 0 {
			continue
		}
		// Derive BLOB columns strictly from PRAGMA table_info, never untrusted snapshot JSON.
		blobSet := blobColsByTable[tbl]
		kindIdx := slices.Index(td.Columns, "kind")
		dataJSONIdx := slices.Index(td.Columns, "data_json")
		sidIdx := slices.Index(td.Columns, "session_id")
		if sidIdx < 0 {
			return nil, fmt.Errorf("%w: missing session_id column in table %s", ErrInvalidSnapshot, tbl)
		}

		placeholders := make([]string, len(td.Columns))
		for i := range td.Columns {
			placeholders[i] = "?"
		}
		insertSQL := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", tbl, strings.Join(td.Columns, ", "), strings.Join(placeholders, ", "))

		rows := make([][]any, 0, len(td.Rows))
		for _, row := range td.Rows {
			if len(row) != len(td.Columns) {
				return nil, fmt.Errorf("%w: row width mismatch in table %s", ErrInvalidSnapshot, tbl)
			}
			args := make([]any, len(td.Columns))
			for i, col := range td.Columns {
				val := row[i]
				if i == sidIdx {
					s, ok := val.(string)
					if !ok || s != sid {
						return nil, fmt.Errorf("%w: session_id mismatch in table %s", ErrInvalidSnapshot, tbl)
					}
					args[i] = sid
					continue
				}
				if val == nil {
					args[i] = nil
					continue
				}
				if blobSet[col] {
					s, ok := val.(string)
					if !ok {
						return nil, fmt.Errorf("%w: invalid blob encoding in %s.%s", ErrInvalidSnapshot, tbl, col)
					}
					decoded, dErr := base64.StdEncoding.DecodeString(s)
					if dErr != nil {
						return nil, fmt.Errorf("%w: invalid base64 in %s.%s: %v", ErrInvalidSnapshot, tbl, col, dErr)
					}
					args[i] = decoded
					continue
				}
				if num, ok := val.(json.Number); ok {
					if iv, iErr := num.Int64(); iErr == nil {
						args[i] = iv
					} else if fv, fErr := num.Float64(); fErr == nil {
						args[i] = fv
					} else {
						args[i] = num.String()
					}
					continue
				}
				args[i] = val
			}

			// Normalize stale runtime bindings so reconcilers cleanly launch fresh containers.
			if tbl == "ec2_resources" && kindIdx >= 0 && dataJSONIdx >= 0 {
				if k, _ := args[kindIdx].(string); k == "instance" {
					if raw, ok := args[dataJSONIdx].(string); ok {
						args[dataJSONIdx] = clearEC2InstanceContainerID(raw)
					}
				}
			}
			if tbl == "ecs_resources" && kindIdx >= 0 && dataJSONIdx >= 0 {
				if k, _ := args[kindIdx].(string); k == "task" {
					if raw, ok := args[dataJSONIdx].(string); ok {
						args[dataJSONIdx] = markECSTaskStopped(raw, nowUnix)
					}
				}
			}

			rows = append(rows, args)
		}
		preparedInserts = append(preparedInserts, preparedTableInsert{
			table:     tbl,
			insertSQL: insertSQL,
			rows:      rows,
		})
	}

	sm.mu.RLock()
	isActive := sm.active != nil && sm.active.ID == sid
	sm.mu.RUnlock()

	markPausedForRecovery := func() {
		pausedAt := time.Now().UTC().Format(time.RFC3339)
		if sm.store != nil {
			if _, uErr := sm.store.WriteDB().ExecContext(ctx,
				`UPDATE sessions SET status='paused', paused_at=? WHERE id=?`,
				pausedAt, sid,
			); uErr != nil {
				log.Printf("restore %s: mark session paused after failure: %v", sid, uErr)
			}
		}
		sm.mu.Lock()
		if sm.active != nil && sm.active.ID == sid {
			sm.active = nil
		}
		sm.mu.Unlock()
	}

	beforeRestoreCalled := false
	if isActive && sm.onBeforeRestore != nil {
		if err := sm.onBeforeRestore(ctx, sid); err != nil {
			return nil, fmt.Errorf("before restore hook: %w", err)
		}
		beforeRestoreCalled = true
	}

	failAfterPause := func(err error) (*RestoreResult, error) {
		if beforeRestoreCalled {
			markPausedForRecovery()
			return nil, fmt.Errorf("restore failed after pausing active runtime (session marked paused for recovery): %w", err)
		}
		return nil, err
	}

	tx, err := sm.store.WriteDB().BeginTx(ctx, nil)
	if err != nil {
		return failAfterPause(fmt.Errorf("begin restore tx: %w", err))
	}
	txClosed := false
	defer func() {
		if !txClosed {
			_ = tx.Rollback()
		}
	}()
	rollbackAndFail := func(err error) (*RestoreResult, error) {
		if !txClosed {
			_ = tx.Rollback()
			txClosed = true
		}
		return failAfterPause(err)
	}

	for _, tbl := range snapshotControlPlaneTables {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("DELETE FROM %s WHERE session_id = ?", tbl), sid); err != nil {
			return rollbackAndFail(fmt.Errorf("clear table %s: %w", tbl, err))
		}
	}

	restoredTables := len(preparedInserts)
	restoredRows := 0
	for _, prep := range preparedInserts {
		for _, args := range prep.rows {
			if _, err := tx.ExecContext(ctx, prep.insertSQL, args...); err != nil {
				return rollbackAndFail(fmt.Errorf("restore row into %s: %w", prep.table, err))
			}
			restoredRows++
		}
	}

	if bundle.TunnelToken != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET tunnel_token=? WHERE id=?`, bundle.TunnelToken, sid); err != nil {
			return rollbackAndFail(fmt.Errorf("restore tunnel_token: %w", err))
		}
		sess.TunnelToken = bundle.TunnelToken
	}
	if bundle.DefaultAKID != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET default_access_key_id=? WHERE id=?`, bundle.DefaultAKID, sid); err != nil {
			return rollbackAndFail(fmt.Errorf("restore default_access_key_id: %w", err))
		}
		sess.DefaultAccessKeyID = bundle.DefaultAKID
	}

	if err := tx.Commit(); err != nil {
		return rollbackAndFail(fmt.Errorf("commit restore tx: %w", err))
	}
	txClosed = true

	if isActive {
		sm.mu.Lock()
		if sm.active != nil && sm.active.ID == sid {
			sm.active.TunnelToken = sess.TunnelToken
			sm.active.DefaultAccessKeyID = sess.DefaultAccessKeyID
		}
		sm.mu.Unlock()
	}

	warnings := []string{
		"Floci emulator state (S3/DynamoDB/SQS/KMS/etc.; persisted on disk for persistent sandboxes), live container rootfs/volume bytes, and EKS kind cluster etcd are outside control-plane snapshot scope and were not restored.",
	}
	if !isActive && sm.docker != nil {
		ctrs, _, _, lErr := sm.docker.ListResourcesByLabel(ctx, "aws-arena.session", sid)
		if lErr != nil {
			warnings = append(warnings, fmt.Sprintf("could not list stale containers for paused session %s: %v", sid, lErr))
		} else {
			for _, ctr := range ctrs {
				role := ctr.Labels["aws-arena.role"]
				if role == "ec2" || role == "ecs-task" || role == "ecs" {
					if rErr := sm.docker.StopRemoveContainer(ctx, ctr.ID); rErr != nil && !isDockerNotFoundErr(rErr) {
						warnings = append(warnings, fmt.Sprintf("could not remove stale %s container %s: %v", role, ctr.ID, rErr))
					}
				}
			}
		}
	}
	if isActive && sm.onAfterRestore != nil {
		afterWarnings, aErr := sm.onAfterRestore(ctx, *sess)
		warnings = append(warnings, afterWarnings...)
		if aErr != nil {
			markPausedForRecovery()
			return nil, fmt.Errorf("restore committed to SQLite, but failed to restart runtime (session marked paused for recovery): %w", aErr)
		}
	}
	if bundle.FlociDataTarGZ != "" && sm.emu != nil {
		tarGZ, decErr := base64.StdEncoding.DecodeString(bundle.FlociDataTarGZ)
		if decErr != nil {
			warnings = append(warnings, fmt.Sprintf("could not decode Floci data tarball: %v", decErr))
		} else if impErr := sm.emu.ImportDataTarball(ctx, sid, tarGZ); impErr != nil {
			warnings = append(warnings, fmt.Sprintf("could not restore Floci /app/data tarball: %v", impErr))
		} else {
			meta.Scope = "unified-sqlite-and-floci"
		}
	}

	return &RestoreResult{
		Snapshot:       meta,
		SessionID:      sid,
		RestoredTables: restoredTables,
		RestoredRows:   restoredRows,
		Warnings:       warnings,
	}, nil
}

func clearEC2InstanceContainerID(raw string) string {
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return raw
	}
	delete(m, "container_id")
	b, err := json.Marshal(m)
	if err != nil {
		return raw
	}
	return string(b)
}

func markECSTaskStopped(raw string, nowUnix float64) string {
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return raw
	}
	status, _ := m["lastStatus"].(string)
	switch strings.ToUpper(status) {
	case "RUNNING", "PROVISIONING", "PENDING":
		m["lastStatus"] = "STOPPED"
		m["stoppedReason"] = "Reset by snapshot restore"
		m["stoppedAt"] = nowUnix
		delete(m, "_container_ids")
		b, err := json.Marshal(m)
		if err != nil {
			return raw
		}
		return string(b)
	default:
		return raw
	}
}
