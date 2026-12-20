package db

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

// Store wraps the local SQLite WAL database used by aws-arena-core.
type Store struct {
	db *sql.DB
}

// Open opens (or creates) the SQLite database at path, applies WAL/busy_timeout/foreign_keys
// pragmas, and runs idempotent schema migrations.
func Open(path string) (*Store, error) {
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
	}

	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)", path)
	sqldb, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	sqldb.SetMaxOpenConns(1)

	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA foreign_keys=ON;",
	}
	for _, p := range pragmas {
		if _, err := sqldb.Exec(p); err != nil {
			_ = sqldb.Close()
			return nil, fmt.Errorf("apply pragma %q: %w", p, err)
		}
	}

	if _, err := sqldb.Exec(schemaSQL); err != nil {
		_ = sqldb.Close()
		return nil, fmt.Errorf("run schema migrations: %w", err)
	}

	if err := migrateSchema(sqldb); err != nil {
		_ = sqldb.Close()
		return nil, fmt.Errorf("run incremental schema migrations: %w", err)
	}

	return &Store{db: sqldb}, nil
}

// migrateSchema idempotently upgrades legacy SQLite tables to the M17 multi-region schema.
func migrateSchema(sqldb *sql.DB) error {
	if err := migrateEKSResourcesPK(sqldb); err != nil {
		return err
	}
	if err := migrateLambdaEventSourcesRegion(sqldb); err != nil {
		return err
	}
	if err := migrateAuditEventsResourceARNs(sqldb); err != nil {
		return err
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
	rows, err := sqldb.Query(`PRAGMA table_info(lambda_event_sources)`)
	if err != nil {
		return fmt.Errorf("inspect lambda_event_sources: %w", err)
	}
	defer rows.Close()
	hasTable := false
	hasRegion := false
	for rows.Next() {
		hasTable = true
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return fmt.Errorf("scan lambda_event_sources pragma: %w", err)
		}
		if name == "region" {
			hasRegion = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !hasTable || hasRegion {
		return nil
	}
	if _, err := sqldb.Exec(`ALTER TABLE lambda_event_sources ADD COLUMN region TEXT NOT NULL DEFAULT 'us-east-1'`); err != nil {
		return fmt.Errorf("add lambda_event_sources.region: %w", err)
	}
	return nil
}

func migrateAuditEventsResourceARNs(sqldb *sql.DB) error {
	rows, err := sqldb.Query(`PRAGMA table_info(audit_events)`)
	if err != nil {
		return fmt.Errorf("inspect audit_events: %w", err)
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
			return fmt.Errorf("scan audit_events pragma: %w", err)
		}
		if name == "resource_arns" {
			hasCol = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !hasTable || hasCol {
		return nil
	}
	if _, err := sqldb.Exec(`ALTER TABLE audit_events ADD COLUMN resource_arns TEXT NOT NULL DEFAULT '[]'`); err != nil {
		return fmt.Errorf("add audit_events.resource_arns: %w", err)
	}
	return nil
}

// DB returns the underlying *sql.DB handle.
func (s *Store) DB() *sql.DB {
	return s.db
}

// Close closes the underlying SQLite connection.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}
