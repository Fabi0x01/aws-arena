package gateway

import (
	"context"
	"encoding/json"
	"log"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

const (
	maxAuditResourceARNs      = 50
	defaultAuditBufferSize    = 2048
	defaultAuditBatchSize     = 64
	defaultAuditFlushInterval = 50 * time.Millisecond
	auditDropLogInterval      = 5 * time.Second

	insertAuditEventSQL = `INSERT INTO audit_events (session_id, account_id, region, service, action, principal_arn, source_ip, source_vpce, allowed, error_code, resource_arns, timestamp, deny_reason, matched_source)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
)

// AuditEvent captures a CloudTrail-compatible management event recorded by the Gateway.
type AuditEvent struct {
	SessionID     string    `json:"session_id"`
	AccountID     string    `json:"account_id"`
	Region        string    `json:"region"`
	Service       string    `json:"service"`
	Action        string    `json:"action"`
	PrincipalARN  string    `json:"principal_arn"`
	SourceIP      string    `json:"source_ip"`
	SourceVpce    string    `json:"source_vpce"`
	ErrorCode     string    `json:"error_code"`
	DenyReason    string    `json:"deny_reason,omitempty"`
	MatchedSource string    `json:"matched_source,omitempty"`
	ResourceARNs  []string  `json:"resource_arns,omitempty"`
	Allowed       bool      `json:"allowed"`
	Timestamp     time.Time `json:"timestamp"`
}

func normalizeAuditResourceARNs(arns []string) []string {
	if len(arns) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(arns))
	out := make([]string, 0, min(len(arns), maxAuditResourceARNs))
	for _, raw := range arns {
		a := strings.TrimSpace(raw)
		if a == "" || a == "*" {
			continue
		}
		if _, dup := seen[a]; dup {
			continue
		}
		seen[a] = struct{}{}
		out = append(out, a)
		if len(out) >= maxAuditResourceARNs {
			break
		}
	}
	return out
}

func normalizeAuditEvent(ev AuditEvent) AuditEvent {
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	} else {
		ev.Timestamp = ev.Timestamp.UTC()
	}
	ev.ResourceARNs = normalizeAuditResourceARNs(ev.ResourceARNs)
	return ev
}

func marshalAuditResourceARNs(arns []string) string {
	if len(arns) == 0 {
		return "[]"
	}
	if b, err := json.Marshal(arns); err == nil {
		return string(b)
	}
	return "[]"
}

func recordAudit(ctx context.Context, store *db.Store, ev AuditEvent) {
	if store == nil || IsInternalCall(ctx) {
		return
	}
	ev = normalizeAuditEvent(ev)
	allowed := 0
	if ev.Allowed {
		allowed = 1
	}
	arnsJSON := marshalAuditResourceARNs(ev.ResourceARNs)
	if _, err := store.WriteDB().ExecContext(ctx,
		insertAuditEventSQL,
		ev.SessionID, ev.AccountID, ev.Region, ev.Service, ev.Action, ev.PrincipalARN,
		ev.SourceIP, ev.SourceVpce, allowed, ev.ErrorCode, arnsJSON, ev.Timestamp.Format(time.RFC3339),
		ev.DenyReason, ev.MatchedSource,
	); err != nil {
		log.Printf("gateway: record audit event failed (session=%s action=%s): %v", ev.SessionID, ev.Action, err)
	}
}

// AuditWriterOption configures an AuditWriter instance.
type AuditWriterOption func(*auditWriterConfig)

type auditWriterConfig struct {
	bufferSize    int
	batchSize     int
	flushInterval time.Duration
}

// WithAuditBufferSize sets the bounded channel capacity for queued audit events.
func WithAuditBufferSize(n int) AuditWriterOption {
	return func(c *auditWriterConfig) {
		if n > 0 {
			c.bufferSize = n
		}
	}
}

// WithAuditBatchSize sets the maximum number of audit events committed per SQLite transaction.
func WithAuditBatchSize(n int) AuditWriterOption {
	return func(c *auditWriterConfig) {
		if n > 0 {
			c.batchSize = n
		}
	}
}

// WithAuditFlushInterval sets the periodic flush interval for buffered audit events.
func WithAuditFlushInterval(d time.Duration) AuditWriterOption {
	return func(c *auditWriterConfig) {
		if d > 0 {
			c.flushInterval = d
		}
	}
}

// AuditWriter asynchronously batches Gateway audit events into SQLite transactions while
// invoking an optional real-time OnAudit callback synchronously on normalized events.
type AuditWriter struct {
	store         *db.Store
	batchSize     int
	flushInterval time.Duration

	ch      chan AuditEvent
	flushCh chan chan error
	stopCh  chan struct{}
	done    chan struct{}

	stateMu   sync.RWMutex
	closed    bool
	closeOnce sync.Once
	closeErr  error

	onAudit         atomic.Pointer[func(AuditEvent)]
	dropped         atomic.Uint64
	lastDropLogNano atomic.Int64
}

// NewAuditWriter creates and starts an asynchronous AuditWriter backed by store.
func NewAuditWriter(store *db.Store, opts ...AuditWriterOption) *AuditWriter {
	cfg := auditWriterConfig{
		bufferSize:    defaultAuditBufferSize,
		batchSize:     defaultAuditBatchSize,
		flushInterval: defaultAuditFlushInterval,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	w := &AuditWriter{
		store:         store,
		batchSize:     cfg.batchSize,
		flushInterval: cfg.flushInterval,
		ch:            make(chan AuditEvent, cfg.bufferSize),
		flushCh:       make(chan chan error),
		stopCh:        make(chan struct{}),
		done:          make(chan struct{}),
	}
	go w.run()
	return w
}

// SetOnAudit registers a real-time callback invoked once per non-internal normalized AuditEvent.
func (w *AuditWriter) SetOnAudit(fn func(AuditEvent)) {
	if w == nil {
		return
	}
	if fn == nil {
		w.onAudit.Store(nil)
		return
	}
	f := fn
	w.onAudit.Store(&f)
}

func invokeAuditCallbackSafe(fn func(AuditEvent), ev AuditEvent) {
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("gateway: audit OnAudit callback panic: %v", rec)
		}
	}()
	fn(ev)
}

// Enqueue normalizes ev, fires the OnAudit callback immediately on a copy, and performs a
// non-blocking send to the bounded background writer channel.
func (w *AuditWriter) Enqueue(ctx context.Context, ev AuditEvent) {
	if w == nil || IsInternalCall(ctx) {
		return
	}
	ev = normalizeAuditEvent(ev)

	w.stateMu.RLock()
	isClosed := w.closed
	w.stateMu.RUnlock()
	if isClosed {
		w.recordDrop("writer closed")
		return
	}

	if cbPtr := w.onAudit.Load(); cbPtr != nil && *cbPtr != nil {
		evCopy := ev
		evCopy.ResourceARNs = slices.Clone(ev.ResourceARNs)
		invokeAuditCallbackSafe(*cbPtr, evCopy)
	}

	if w.store == nil {
		return
	}

	w.stateMu.RLock()
	if w.closed {
		w.stateMu.RUnlock()
		w.recordDrop("writer closed")
		return
	}
	select {
	case w.ch <- ev:
	default:
		w.recordDrop("buffer full")
	}
	w.stateMu.RUnlock()
}

func (w *AuditWriter) recordDrop(reason string) {
	total := w.dropped.Add(1)
	now := time.Now().UnixNano()
	last := w.lastDropLogNano.Load()
	if now-last >= int64(auditDropLogInterval) && w.lastDropLogNano.CompareAndSwap(last, now) {
		log.Printf("gateway: dropping audit event (%s); total dropped=%d", reason, total)
	}
}

// Dropped returns the cumulative count of audit events dropped due to backpressure or shutdown.
func (w *AuditWriter) Dropped() uint64 {
	if w == nil {
		return 0
	}
	return w.dropped.Load()
}

// Flush waits until all audit events enqueued prior to the call have been committed to SQLite,
// or until ctx is canceled. Safe to call concurrently or after Close.
func (w *AuditWriter) Flush(ctx context.Context) error {
	if w == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	reply := make(chan error, 1)
	select {
	case w.flushCh <- reply:
	case <-w.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-reply:
		return err
	case <-w.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close stops accepting new events, drains all buffered events into SQLite, and waits for the
// background worker to exit (respecting ctx.Done()). Idempotent.
func (w *AuditWriter) Close(ctx context.Context) error {
	if w == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	w.closeOnce.Do(func() {
		w.stateMu.Lock()
		w.closed = true
		close(w.stopCh)
		w.stateMu.Unlock()
	})
	select {
	case <-w.done:
		return w.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *AuditWriter) run() {
	defer close(w.done)

	ticker := time.NewTicker(w.flushInterval)
	defer ticker.Stop()

	batch := make([]AuditEvent, 0, w.batchSize)
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		err := w.flushBatch(batch)
		if err != nil {
			w.dropped.Add(uint64(len(batch)))
		}
		clear(batch)
		batch = batch[:0]
		return err
	}
	drainSnapshot := func() error {
		var firstErr error
		remaining := len(w.ch)
		for i := 0; i < remaining; i++ {
			select {
			case ev := <-w.ch:
				batch = append(batch, ev)
				if len(batch) >= w.batchSize {
					if err := flush(); err != nil && firstErr == nil {
						firstErr = err
					}
				}
			default:
				i = remaining
			}
		}
		if err := flush(); err != nil && firstErr == nil {
			firstErr = err
		}
		return firstErr
	}
	drainAll := func() error {
		var firstErr error
		for {
			select {
			case ev := <-w.ch:
				batch = append(batch, ev)
				if len(batch) >= w.batchSize {
					if err := flush(); err != nil && firstErr == nil {
						firstErr = err
					}
				}
			default:
				if err := flush(); err != nil && firstErr == nil {
					firstErr = err
				}
				return firstErr
			}
		}
	}

	for {
		select {
		case ev := <-w.ch:
			batch = append(batch, ev)
			if len(batch) >= w.batchSize {
				_ = flush()
			}
		case <-ticker.C:
			_ = flush()
		case reply := <-w.flushCh:
			reply <- drainSnapshot()
		case <-w.stopCh:
			w.closeErr = drainAll()
			return
		}
	}
}

func (w *AuditWriter) flushBatch(batch []AuditEvent) error {
	if len(batch) == 0 || w.store == nil {
		return nil
	}
	tx, err := w.store.WriteDB().BeginTx(context.Background(), nil)
	if err != nil {
		log.Printf("gateway: audit batch begin tx failed (size=%d): %v", len(batch), err)
		return err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(context.Background(), insertAuditEventSQL)
	if err != nil {
		log.Printf("gateway: audit batch prepare failed (size=%d): %v", len(batch), err)
		return err
	}
	defer func() { _ = stmt.Close() }()

	for _, ev := range batch {
		allowed := 0
		if ev.Allowed {
			allowed = 1
		}
		arnsJSON := marshalAuditResourceARNs(ev.ResourceARNs)
		if _, err := stmt.ExecContext(context.Background(),
			ev.SessionID, ev.AccountID, ev.Region, ev.Service, ev.Action, ev.PrincipalARN,
			ev.SourceIP, ev.SourceVpce, allowed, ev.ErrorCode, arnsJSON, ev.Timestamp.UTC().Format(time.RFC3339),
			ev.DenyReason, ev.MatchedSource,
		); err != nil {
			log.Printf("gateway: audit batch insert failed (size=%d session=%s action=%s): %v", len(batch), ev.SessionID, ev.Action, err)
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		log.Printf("gateway: audit batch commit failed (size=%d): %v", len(batch), err)
		return err
	}
	return nil
}
