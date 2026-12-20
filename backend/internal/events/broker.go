package events

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	KindAudit           = "audit"
	KindResourceChanged = "resource_changed"
	KindSessionExpired  = "session_expired"
	KindResync          = "resync"

	defaultSubscriberCap = 128
)

var readOnlyPrefixes = []string{
	"Get",
	"List",
	"Describe",
	"Head",
	"Lookup",
	"Search",
	"BatchGet",
	"Check",
	"Simulate",
	"Validate",
	"Test",
}

// AuditEvent is the real-time SSE frame payload for Gateway audit events.
type AuditEvent struct {
	ID            int64    `json:"id,omitempty"`
	SessionID     string   `json:"session_id"`
	AccountID     string   `json:"account_id"`
	Region        string   `json:"region"`
	Service       string   `json:"service"`
	Action        string   `json:"action"`
	PrincipalARN  string   `json:"principal_arn"`
	SourceIP      string   `json:"source_ip"`
	SourceVpce    string   `json:"source_vpce,omitempty"`
	Allowed       bool     `json:"allowed"`
	ErrorCode     string   `json:"error_code,omitempty"`
	DenyReason    string   `json:"deny_reason,omitempty"`
	MatchedSource string   `json:"matched_source,omitempty"`
	ResourceARNs  []string `json:"resource_arns,omitempty"`
	Timestamp     string   `json:"timestamp"`
}

// ResourceChangedEvent signals that state for a service changed and clients should refresh.
type ResourceChangedEvent struct {
	SessionID  string `json:"session_id"`
	AccountID  string `json:"account_id,omitempty"`
	Region     string `json:"region,omitempty"`
	Service    string `json:"service"`
	Operation  string `json:"operation"`
	ResourceID string `json:"resource_id,omitempty"`
	Timestamp  string `json:"timestamp"`
}

// SessionExpiredEvent notifies subscribers that their session stopped or paused.
type SessionExpiredEvent struct {
	SessionID string `json:"session_id"`
	Reason    string `json:"reason"` // "stopped" | "paused"
	Timestamp string `json:"timestamp"`
}

// ResyncEvent signals that a slow subscriber dropped buffered events and must re-fetch state.
type ResyncEvent struct {
	SessionID string `json:"session_id"`
	Timestamp string `json:"timestamp"`
}

// Envelope wraps an SSE frame kind and its JSON-serializable payload.
type Envelope struct {
	Kind string `json:"kind"`
	Data any    `json:"data"`
}

type subscriber struct {
	id        uint64
	sessionID string
	accountID string
	ch        chan Envelope
	mu        sync.Mutex
	dropped   bool
	closed    bool
}

func (s *subscriber) matches(sessionID, accountID string, allowWildcard bool) bool {
	if s.sessionID != sessionID {
		return false
	}
	if s.accountID == "" {
		return true
	}
	if accountID == "" {
		return allowWildcard
	}
	return s.accountID == accountID
}

func (s *subscriber) sendNonBlocking(env Envelope) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dropped {
		resync := Envelope{
			Kind: KindResync,
			Data: ResyncEvent{
				SessionID: s.sessionID,
				Timestamp: nowRFC3339(),
			},
		}
		select {
		case s.ch <- resync:
			s.dropped = false
		default:
			return
		}
	}
	select {
	case s.ch <- env:
	default:
		s.dropped = true
	}
}

func (s *subscriber) sendPriorityNonBlocking(env Envelope) {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case s.ch <- env:
		return
	default:
	}
	// Evict one older buffered frame so critical control frames (session_expired) are delivered.
	select {
	case <-s.ch:
	default:
	}
	select {
	case s.ch <- env:
	default:
		s.dropped = true
	}
}

// Broker fans out real-time session- and account-scoped events to SSE subscribers
// without ever blocking publishers.
type Broker struct {
	mu     sync.RWMutex
	nextID uint64
	seq    atomic.Int64
	closed bool
	subs   map[string]map[uint64]*subscriber
}

// NewBroker constructs a new Broker.
func NewBroker() *Broker {
	return &Broker{
		subs: make(map[string]map[uint64]*subscriber),
	}
}

func nowRFC3339() string {
	return time.Now().UTC().Format(time.RFC3339)
}

// Subscribe registers a buffered subscriber scoped to sessionID (and accountID when non-empty).
// The returned unsubscribe function is idempotent and safely closes the channel.
func (b *Broker) Subscribe(sessionID, accountID string) (<-chan Envelope, func()) {
	ch := make(chan Envelope, defaultSubscriberCap)
	if b == nil {
		close(ch)
		return ch, func() {}
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		close(ch)
		return ch, func() {}
	}
	b.nextID++
	id := b.nextID
	sub := &subscriber{
		id:        id,
		sessionID: sessionID,
		accountID: accountID,
		ch:        ch,
	}
	if b.subs[sessionID] == nil {
		b.subs[sessionID] = make(map[uint64]*subscriber)
	}
	b.subs[sessionID][id] = sub
	b.mu.Unlock()

	unsub := func() {
		b.mu.Lock()
		if !sub.closed {
			sub.closed = true
			if m := b.subs[sessionID]; m != nil {
				delete(m, id)
				if len(m) == 0 {
					delete(b.subs, sessionID)
				}
			}
			close(sub.ch)
		}
		b.mu.Unlock()
	}
	return ch, unsub
}

// Close closes all active subscriber channels immediately and rejects future subscriptions.
func (b *Broker) Close() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.closed = true
	for sid, m := range b.subs {
		for id, sub := range m {
			if !sub.closed {
				sub.closed = true
				close(sub.ch)
			}
			delete(m, id)
		}
		delete(b.subs, sid)
	}
	b.mu.Unlock()
}

// PublishAudit fans out an audit event to matching subscribers without blocking.
func (b *Broker) PublishAudit(ev AuditEvent) {
	if b == nil || ev.SessionID == "" {
		return
	}
	if ev.ID == 0 {
		ev.ID = b.seq.Add(1)
	}
	if ev.Timestamp == "" {
		ev.Timestamp = nowRFC3339()
	}
	if len(ev.ResourceARNs) > 0 {
		ev.ResourceARNs = slices.Clone(ev.ResourceARNs)
	}
	env := Envelope{Kind: KindAudit, Data: ev}

	b.mu.RLock()
	for _, sub := range b.subs[ev.SessionID] {
		if sub.matches(ev.SessionID, ev.AccountID, false) {
			sub.sendNonBlocking(env)
		}
	}
	b.mu.RUnlock()
}

// PublishResourceChanged fans out a resource_changed event to matching subscribers without blocking.
func (b *Broker) PublishResourceChanged(ev ResourceChangedEvent) {
	if b == nil || ev.SessionID == "" {
		return
	}
	if ev.Timestamp == "" {
		ev.Timestamp = nowRFC3339()
	}
	env := Envelope{Kind: KindResourceChanged, Data: ev}

	b.mu.RLock()
	for _, sub := range b.subs[ev.SessionID] {
		if sub.matches(ev.SessionID, ev.AccountID, true) {
			sub.sendNonBlocking(env)
		}
	}
	b.mu.RUnlock()
}

// BroadcastSessionExpired fans out a session_expired event to all subscribers of sessionID across all accounts.
func (b *Broker) BroadcastSessionExpired(sessionID, reason string) {
	if b == nil || sessionID == "" {
		return
	}
	env := Envelope{
		Kind: KindSessionExpired,
		Data: SessionExpiredEvent{
			SessionID: sessionID,
			Reason:    reason,
			Timestamp: nowRFC3339(),
		},
	}

	b.mu.RLock()
	for _, sub := range b.subs[sessionID] {
		sub.sendPriorityNonBlocking(env)
	}
	b.mu.RUnlock()
}

// SubscriberCount returns the number of active subscribers for sessionID.
func (b *Broker) SubscriberCount(sessionID string) int {
	if b == nil {
		return 0
	}
	b.mu.RLock()
	n := len(b.subs[sessionID])
	b.mu.RUnlock()
	return n
}

// IsReadOnlyOperation reports whether op matches a known read-only AWS operation prefix.
func IsReadOnlyOperation(op string) bool {
	if op == "" {
		return false
	}
	switch op {
	case "Query", "Scan", "SelectObjectContent":
		return true
	}
	for _, prefix := range readOnlyPrefixes {
		if strings.HasPrefix(op, prefix) {
			return true
		}
	}
	return false
}
