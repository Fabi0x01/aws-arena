package db

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"

	_ "modernc.org/sqlite"
)

const basePragmasQuery = "_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-16000)&_pragma=wal_autocheckpoint(1000)"

// sessionScopedEphemeralTables lists all tables deleted by PurgeSessionData.
// Explicitly excludes scenario_runs (solved progress) and sessions (metadata row).
var sessionScopedEphemeralTables = []string{
	"audit_events",
	"sts_sessions",
	"iam_principals",
	"iam_policies",
	"iam_policy_versions",
	"resource_policies",
	"ec2_resources",
	"org_entities",
	"org_policies",
	"org_policy_attachments",
	"org_tags",
	"org_delegated_admins",
	"ct_state",
	"lambda_functions",
	"lambda_event_sources",
	"lambda_versions",
	"lambda_aliases",
	"lambda_urls",
	"lambda_layers",
	"lambda_tags",
	"lambda_event_invoke_configs",
	"elbv2_resources",
	"ecr_repositories",
	"ecr_images",
	"ecs_resources",
	"eks_resources",
	"ssm_commands",
	"cloudtrail_delivery_watermarks",
	"bridge_state",
	"session_snapshots",
}

// Store wraps the local SQLite WAL database used by aws-arena-core with
// separate writer (single connection) and reader (query_only pool) handles.
type Store struct {
	writer   *sql.DB
	reader   *sql.DB
	isMemory bool
	path     string
	closed   atomic.Bool
}

func isMemoryPath(path string) bool {
	return path == ":memory:" || strings.Contains(path, "mode=memory")
}

func buildDSN(path, query string) string {
	base := path
	if !strings.HasPrefix(base, "file:") {
		base = "file:" + base
	}
	sep := "?"
	if strings.Contains(base, "?") {
		sep = "&"
	}
	return base + sep + query
}

// Open opens (or creates) the SQLite database at path, applies WAL/synchronous/
// busy_timeout/foreign_keys pragmas, runs monotonic PRAGMA user_version schema
// migrations, and opens a query_only reader pool for file-backed databases.
func Open(path string) (*Store, error) {
	isMem := isMemoryPath(path)
	if !isMem {
		cleanPath := strings.TrimPrefix(path, "file:")
		if idx := strings.IndexByte(cleanPath, '?'); idx >= 0 {
			cleanPath = cleanPath[:idx]
		}
		if err := os.MkdirAll(filepath.Dir(cleanPath), 0o755); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
	}

	writerDSN := buildDSN(path, basePragmasQuery)
	writer, err := sql.Open("sqlite", writerDSN)
	if err != nil {
		return nil, fmt.Errorf("open sqlite writer: %w", err)
	}
	writer.SetMaxOpenConns(1)
	writer.SetMaxIdleConns(1)

	writerPragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA synchronous=NORMAL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA foreign_keys=ON;",
	}
	for _, p := range writerPragmas {
		if _, err := writer.Exec(p); err != nil {
			_ = writer.Close()
			return nil, fmt.Errorf("apply writer pragma %q: %w", p, err)
		}
	}

	// Refuse newer schema versions BEFORE executing schemaSQL or mutating the DB.
	if err := runMigrations(writer); err != nil {
		_ = writer.Close()
		return nil, fmt.Errorf("run schema migrations: %w", err)
	}

	if isMem {
		return &Store{
			writer:   writer,
			reader:   writer,
			isMemory: true,
			path:     path,
		}, nil
	}

	readerDSN := buildDSN(path, basePragmasQuery+"&_pragma=query_only(ON)")
	reader, err := sql.Open("sqlite", readerDSN)
	if err != nil {
		_ = writer.Close()
		return nil, fmt.Errorf("open sqlite reader: %w", err)
	}
	readerConns := min(max(runtime.NumCPU(), 4), 8)
	reader.SetMaxOpenConns(readerConns)
	reader.SetMaxIdleConns(4)

	if err := reader.Ping(); err != nil {
		_ = reader.Close()
		_ = writer.Close()
		return nil, fmt.Errorf("ping sqlite reader: %w", err)
	}

	readerPragmas := []string{
		"PRAGMA synchronous=NORMAL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA foreign_keys=ON;",
		"PRAGMA query_only=ON;",
	}
	for _, p := range readerPragmas {
		if _, err := reader.Exec(p); err != nil {
			_ = reader.Close()
			_ = writer.Close()
			return nil, fmt.Errorf("apply reader pragma %q: %w", p, err)
		}
	}

	return &Store{
		writer:   writer,
		reader:   reader,
		isMemory: false,
		path:     path,
	}, nil
}

// DB returns the underlying writer *sql.DB handle (backward-compatible).
func (s *Store) DB() *sql.DB {
	return s.writer
}

// WriteDB returns the single-connection writer *sql.DB handle.
func (s *Store) WriteDB() *sql.DB {
	return s.writer
}

// ReadDB returns the query_only reader *sql.DB pool (aliases writer for :memory: DBs).
func (s *Store) ReadDB() *sql.DB {
	return s.reader
}

// Checkpoint runs a passive WAL checkpoint on the writer connection.
// Safe while readers are open; no-op for in-memory databases.
func (s *Store) Checkpoint(ctx context.Context) error {
	if s == nil || s.writer == nil || s.isMemory {
		return nil
	}
	_, err := s.writer.ExecContext(ctx, "PRAGMA wal_checkpoint(PASSIVE);")
	return err
}

// PurgeSessionData deletes all ephemeral session-scoped rows for sessionID in a single
// writer transaction while preserving scenario_runs (user progress) and sessions (metadata).
func (s *Store) PurgeSessionData(ctx context.Context, sessionID string) error {
	if s == nil || s.writer == nil {
		return nil
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin purge session tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for _, tbl := range sessionScopedEphemeralTables {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("DELETE FROM %s WHERE session_id = ?", tbl), sessionID); err != nil {
			return fmt.Errorf("purge %s: %w", tbl, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit purge session tx: %w", err)
	}
	return nil
}

// Close closes the reader pool first so no reader pins WAL frames, runs
// PRAGMA wal_checkpoint(TRUNCATE) on file-backed DBs, and then closes the writer.
func (s *Store) Close() error {
	if s == nil || !s.closed.CompareAndSwap(false, true) {
		return nil
	}
	var firstErr error
	if s.reader != nil && s.reader != s.writer {
		if err := s.reader.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if !s.isMemory && s.writer != nil {
		if _, err := s.writer.Exec("PRAGMA wal_checkpoint(TRUNCATE);"); err != nil {
			log.Printf("db: wal_checkpoint(TRUNCATE) on close failed: %v", err)
		}
	}
	if s.writer != nil {
		if err := s.writer.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
