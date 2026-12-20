package arena

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
)

// ErrSessionActive is returned when attempting to start or resume a second concurrent session without Replace.
var ErrSessionActive = errors.New("an active session already exists")

// ErrNoActiveSession is returned when an operation requires an active session.
var ErrNoActiveSession = errors.New("no active session")

// ErrNotPersistent is returned when a persistence-only operation targets an ephemeral session.
var ErrNotPersistent = errors.New("session is not persistent")

// ErrSessionNotFound is returned when a referenced session does not exist.
var ErrSessionNotFound = errors.New("session not found")

// ErrSessionNotPaused is returned when resuming a session that is not in paused status.
var ErrSessionNotPaused = errors.New("session is not paused")

type SessionStatus string

const (
	StatusStarting SessionStatus = "starting"
	StatusReady    SessionStatus = "ready"
	StatusPaused   SessionStatus = "paused"
	StatusStopping SessionStatus = "stopping"
	StatusStopped  SessionStatus = "stopped"
	StatusError    SessionStatus = "error"
)

type Session struct {
	ID                   string        `json:"id"`
	Name                 string        `json:"name,omitempty"`
	ScenarioID           string        `json:"scenario_id"`
	AccountID            string        `json:"account_id"`
	Regions              []string      `json:"regions"`
	AirGapped            bool          `json:"air_gapped"`
	Persistent           bool          `json:"persistent"`
	BootstrapOrg         bool          `json:"bootstrap_org"`
	Status               SessionStatus `json:"status"`
	ConsoleURL           string        `json:"console_url"`
	GatewayURL           string        `json:"gateway_url"`
	StartingPrincipalARN string        `json:"starting_principal_arn"`
	StartedAt            time.Time     `json:"started_at"`
	PausedAt             string        `json:"paused_at,omitempty"`
	TunnelToken          string        `json:"-"`
	DefaultAccessKeyID   string        `json:"-"`
}

// PersistentSessionSummary represents a saved persistent sandbox in list responses.
type PersistentSessionSummary struct {
	Session
	SnapshotCount int `json:"snapshot_count"`
}

type SessionEvent struct {
	Step      string    `json:"step"`
	Message   string    `json:"message"`
	Level     string    `json:"level"`
	Timestamp time.Time `json:"timestamp"`
}

type StartSessionRequest struct {
	Name                 string   `json:"name,omitempty"`
	ScenarioID           string   `json:"scenario_id"`
	AccountID            string   `json:"account_id"`
	Regions              []string `json:"regions"`
	AirGapped            bool     `json:"air_gapped"`
	Persistent           bool     `json:"persistent,omitempty"`
	BootstrapOrg         bool     `json:"bootstrap_org,omitempty"`
	StartingPrincipalARN string   `json:"starting_principal_arn"`
	Replace              bool     `json:"replace"`
}

// SessionManager enforces single-active-session semantics, persistent pause/resume, orphan sweeping, and SSE events.
type SessionManager struct {
	store           *db.Store
	docker          dockerctl.Client
	emu             *emulator.Manager
	onTeardown      func(ctx context.Context, sessionID string) error
	onPause         func(ctx context.Context, sess Session) error
	onResume        func(ctx context.Context, sess Session) ([]string, error)
	onBeforeRestore func(ctx context.Context, sessionID string) error
	onAfterRestore  func(ctx context.Context, sess Session) ([]string, error)

	lifecycleMu sync.Mutex
	mu          sync.RWMutex
	active      *Session
	closed      bool
	subscribers map[chan SessionEvent]struct{}
}

func NewSessionManager(store *db.Store, docker dockerctl.Client, emu *emulator.Manager, onTeardown func(ctx context.Context, sessionID string) error) *SessionManager {
	return &SessionManager{
		store:       store,
		docker:      docker,
		emu:         emu,
		onTeardown:  onTeardown,
		subscribers: make(map[chan SessionEvent]struct{}),
	}
}

// SetOnPause registers the hook called when pausing an active persistent session.
func (sm *SessionManager) SetOnPause(fn func(ctx context.Context, sess Session) error) {
	sm.lifecycleMu.Lock()
	sm.onPause = fn
	sm.lifecycleMu.Unlock()
}

// SetOnResume registers the hook called when resuming or auto-reattaching a persistent session.
func (sm *SessionManager) SetOnResume(fn func(ctx context.Context, sess Session) ([]string, error)) {
	sm.lifecycleMu.Lock()
	sm.onResume = fn
	sm.lifecycleMu.Unlock()
}

// SetOnBeforeRestore registers the hook called before restoring a snapshot onto an active session.
func (sm *SessionManager) SetOnBeforeRestore(fn func(ctx context.Context, sessionID string) error) {
	sm.lifecycleMu.Lock()
	sm.onBeforeRestore = fn
	sm.lifecycleMu.Unlock()
}

// SetOnAfterRestore registers the hook called after restoring a snapshot onto an active session.
func (sm *SessionManager) SetOnAfterRestore(fn func(ctx context.Context, sess Session) ([]string, error)) {
	sm.lifecycleMu.Lock()
	sm.onAfterRestore = fn
	sm.lifecycleMu.Unlock()
}

func (sm *SessionManager) emit(step, message, level string) {
	ev := SessionEvent{Step: step, Message: message, Level: level, Timestamp: time.Now().UTC()}
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	for ch := range sm.subscribers {
		select {
		case ch <- ev:
		default:
		}
	}
}

func (sm *SessionManager) Subscribe() (<-chan SessionEvent, func()) {
	ch := make(chan SessionEvent, 64)
	sm.mu.Lock()
	if sm.closed {
		sm.mu.Unlock()
		close(ch)
		return ch, func() {}
	}
	sm.subscribers[ch] = struct{}{}
	sm.mu.Unlock()
	return ch, func() {
		sm.mu.Lock()
		if _, ok := sm.subscribers[ch]; ok {
			delete(sm.subscribers, ch)
			close(ch)
		}
		sm.mu.Unlock()
	}
}

// CloseSubscribers closes all active SSE subscriber channels immediately and rejects new ones.
func (sm *SessionManager) CloseSubscribers() {
	sm.mu.Lock()
	sm.closed = true
	for ch := range sm.subscribers {
		close(ch)
		delete(sm.subscribers, ch)
	}
	sm.mu.Unlock()
}

// SetDefaultAccessKeyID persists the default caller access key ID for a session.
func (sm *SessionManager) SetDefaultAccessKeyID(ctx context.Context, sid, akID string) error {
	if sid == "" {
		return nil
	}
	if sm.store != nil {
		if _, err := sm.store.WriteDB().ExecContext(ctx, `UPDATE sessions SET default_access_key_id=? WHERE id=?`, akID, sid); err != nil {
			return err
		}
	}
	sm.mu.Lock()
	if sm.active != nil && sm.active.ID == sid {
		sm.active.DefaultAccessKeyID = akID
	}
	sm.mu.Unlock()
	return nil
}

// SetTunnelToken persists the VPC router control tunnel token for a session.
func (sm *SessionManager) SetTunnelToken(ctx context.Context, sid, tok string) error {
	if sid == "" {
		return nil
	}
	if sm.store != nil {
		if _, err := sm.store.WriteDB().ExecContext(ctx, `UPDATE sessions SET tunnel_token=? WHERE id=?`, tok, sid); err != nil {
			return err
		}
	}
	sm.mu.Lock()
	if sm.active != nil && sm.active.ID == sid {
		sm.active.TunnelToken = tok
	}
	sm.mu.Unlock()
	return nil
}

// ProtectedSessionIDs returns all session IDs whose Docker resources must not be swept:
// persistent sessions with status 'ready' or 'paused', union the currently active session ID.
// Fails closed by returning an error if the database query fails.
func (sm *SessionManager) ProtectedSessionIDs(ctx context.Context) (map[string]bool, error) {
	out := make(map[string]bool)
	sm.mu.RLock()
	if sm.active != nil && sm.active.ID != "" {
		out[sm.active.ID] = true
	}
	sm.mu.RUnlock()

	if sm.store == nil {
		return out, nil
	}
	rows, err := sm.store.ReadDB().QueryContext(ctx, `SELECT id FROM sessions WHERE persistent = 1 AND status IN ('ready', 'paused')`)
	if err != nil {
		return nil, fmt.Errorf("query protected sessions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan protected session id: %w", err)
		}
		if id != "" {
			out[id] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate protected sessions: %w", err)
	}
	return out, nil
}

// SweepOrphans removes Docker containers, networks, volumes, and images carrying label aws-arena.session,
// while skipping every resource belonging to a protected (active or persistent) session.
// Fails closed if ProtectedSessionIDs returns an error.
func (sm *SessionManager) SweepOrphans(ctx context.Context) (int, error) {
	protected, err := sm.ProtectedSessionIDs(ctx)
	if err != nil {
		log.Printf("sweep orphans: skipping sweep because protected sessions query failed: %v", err)
		return 0, err
	}
	ctrs, nets, vols, err := sm.docker.ListResourcesByLabel(ctx, "aws-arena.session", "")
	if err != nil {
		return 0, fmt.Errorf("list orphan docker resources: %w", err)
	}
	removed := 0
	for _, r := range ctrs {
		if protected[r.Labels["aws-arena.session"]] {
			continue
		}
		if err := sm.docker.StopRemoveContainer(ctx, r.ID); err == nil {
			removed++
		}
	}
	for _, r := range nets {
		if protected[r.Labels["aws-arena.session"]] {
			continue
		}
		if err := sm.docker.RemoveNetwork(ctx, r.ID); err == nil {
			removed++
		}
	}
	for _, r := range vols {
		if protected[r.Labels["aws-arena.session"]] {
			continue
		}
		if err := sm.docker.RemoveVolume(ctx, r.ID); err == nil {
			removed++
		}
	}
	imgs, err := sm.docker.ListImagesByLabelWithLabels(ctx, "aws-arena.session", "")
	if err != nil {
		log.Printf("sweep orphans: list images by label: %v", err)
	} else {
		for _, r := range imgs {
			if protected[r.Labels["aws-arena.session"]] {
				continue
			}
			if err := sm.docker.RemoveImage(ctx, r.ID, true); err == nil {
				removed++
			}
		}
	}
	return removed, nil
}

func (sm *SessionManager) Active() *Session {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	return copySession(sm.active)
}

func copySession(s *Session) *Session {
	if s == nil {
		return nil
	}
	cp := *s
	cp.Regions = append([]string(nil), s.Regions...)
	return &cp
}

func randomSessionID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return "s-" + hex.EncodeToString(b[:])
}

func (sm *SessionManager) StartSession(ctx context.Context, req StartSessionRequest) (*Session, error) {
	sm.lifecycleMu.Lock()
	defer sm.lifecycleMu.Unlock()

	sm.mu.RLock()
	var activePersistent bool
	hasActive := sm.active != nil
	if hasActive {
		activePersistent = sm.active.Persistent
	}
	sm.mu.RUnlock()
	if hasActive {
		if !req.Replace {
			return nil, ErrSessionActive
		}
		if activePersistent {
			if _, err := sm.pauseActiveLocked(ctx); err != nil {
				return nil, err
			}
		} else {
			if err := sm.stopSessionLocked(ctx); err != nil {
				return nil, err
			}
		}
	}

	accountID := req.AccountID
	if accountID == "" {
		accountID = "111111111111"
	}
	regions := append([]string(nil), req.Regions...)
	if len(regions) == 0 {
		regions = []string{"us-east-1"}
	}
	principal := req.StartingPrincipalARN
	if principal == "" {
		principal = fmt.Sprintf("arn:aws:iam::%s:role/ArenaAdmin", accountID)
	}
	sid := randomSessionID()
	sess := &Session{
		ID:                   sid,
		Name:                 strings.TrimSpace(req.Name),
		ScenarioID:           req.ScenarioID,
		AccountID:            accountID,
		Regions:              regions,
		AirGapped:            req.AirGapped,
		Persistent:           req.Persistent,
		BootstrapOrg:         req.BootstrapOrg,
		Status:               StatusStarting,
		ConsoleURL:           fmt.Sprintf("http://%s.console.localhost:8080", sid),
		GatewayURL:           "http://127.0.0.1:4566",
		StartingPrincipalARN: principal,
		StartedAt:            time.Now().UTC(),
	}

	sm.mu.Lock()
	sm.active = sess
	sm.mu.Unlock()

	sm.emit("sweep", "Sweeping leftover session resources", "info")
	_, _ = sm.SweepOrphans(ctx)

	sm.emit("emulator", fmt.Sprintf("Starting aws-emulator for account %s (%s)", accountID, regions[0]), "info")
	for _, region := range regions {
		if _, err := sm.emu.Start(ctx, sid, accountID, region); err != nil {
			_ = sm.emu.StopSession(ctx, sid)
			sm.mu.Lock()
			sm.active = nil
			sm.mu.Unlock()
			sm.emit("error", err.Error(), "error")
			return nil, err
		}
	}

	sm.mu.Lock()
	sess.Status = StatusReady
	sm.active = sess
	sm.mu.Unlock()

	if sm.store != nil {
		rj, _ := json.Marshal(sess.Regions)
		ag := 0
		if sess.AirGapped {
			ag = 1
		}
		pers := 0
		if sess.Persistent {
			pers = 1
		}
		bootOrg := 0
		if sess.BootstrapOrg {
			bootOrg = 1
		}
		if _, err := sm.store.WriteDB().ExecContext(ctx,
			`INSERT INTO sessions (
				id, name, scenario_id, account_id, regions_json, air_gapped, persistent, bootstrap_org,
				status, console_url, gateway_url, starting_principal_arn, started_at,
				paused_at, tunnel_token, default_access_key_id
			 ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			sess.ID, sess.Name, sess.ScenarioID, sess.AccountID, string(rj), ag, pers, bootOrg,
			string(sess.Status), sess.ConsoleURL, sess.GatewayURL, sess.StartingPrincipalARN,
			sess.StartedAt.Format(time.RFC3339), sess.PausedAt, sess.TunnelToken, sess.DefaultAccessKeyID,
		); err != nil {
			stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			_ = sm.emu.StopSession(stopCtx, sid)
			cancel()
			sm.mu.Lock()
			if sm.active != nil && sm.active.ID == sid {
				sm.active = nil
			}
			sm.mu.Unlock()
			sm.emit("error", err.Error(), "error")
			return nil, fmt.Errorf("persist session %s: %w", sid, err)
		}
	}

	sm.emit("ready", fmt.Sprintf("Session %s is ready at %s", sid, sess.ConsoleURL), "info")
	return sm.Active(), nil
}

// PauseActiveSession pauses the currently active persistent session without destroying its state or containers.
func (sm *SessionManager) PauseActiveSession(ctx context.Context) (*Session, error) {
	sm.lifecycleMu.Lock()
	defer sm.lifecycleMu.Unlock()
	return sm.pauseActiveLocked(ctx)
}

func (sm *SessionManager) pauseActiveLocked(ctx context.Context) (*Session, error) {
	sm.mu.RLock()
	active := copySession(sm.active)
	sm.mu.RUnlock()
	if active == nil {
		return nil, ErrNoActiveSession
	}
	if !active.Persistent {
		return nil, ErrNotPersistent
	}

	sm.emit("pausing", "Pausing persistent session "+active.ID, "info")
	var pauseErr error
	if sm.onPause != nil {
		if err := sm.onPause(ctx, *active); err != nil {
			pauseErr = err
			log.Printf("pause session %s: %v", active.ID, err)
		}
	}

	pausedAt := time.Now().UTC().Format(time.RFC3339)
	if sm.store != nil {
		if _, err := sm.store.WriteDB().ExecContext(ctx,
			`UPDATE sessions SET status='paused', paused_at=? WHERE id=?`,
			pausedAt, active.ID,
		); err != nil {
			sm.mu.Lock()
			if sm.active != nil && sm.active.ID == active.ID {
				sm.active = nil
			}
			sm.mu.Unlock()
			if pauseErr != nil {
				return nil, fmt.Errorf("pause session %s failed (%w) and persisting paused state failed (session cleared from active memory for recovery): %v", active.ID, pauseErr, err)
			}
			return nil, fmt.Errorf("runtime for session %s was paused, but persisting paused state failed (session cleared from active memory for recovery): %w", active.ID, err)
		}
	}

	active.Status = StatusPaused
	active.PausedAt = pausedAt
	sm.mu.Lock()
	sm.active = nil
	sm.mu.Unlock()

	if pauseErr != nil {
		return nil, fmt.Errorf("pause session %s (runtime partially paused; session marked paused for recovery): %w", active.ID, pauseErr)
	}

	sm.emit("paused", "Session "+active.ID+" paused cleanly", "info")
	return active, nil
}

// ResumeSession resumes a paused persistent session. If another session is active and replace is true,
// an active persistent session is paused (never destroyed) and an active ephemeral session is stopped.
func (sm *SessionManager) ResumeSession(ctx context.Context, sid string, replace bool) (*Session, []string, error) {
	sm.lifecycleMu.Lock()
	defer sm.lifecycleMu.Unlock()

	target, err := sm.loadSession(ctx, sid)
	if err != nil {
		return nil, nil, err
	}
	if !target.Persistent {
		return nil, nil, ErrNotPersistent
	}
	if target.Status != StatusPaused {
		return nil, nil, ErrSessionNotPaused
	}

	sm.mu.RLock()
	cur := copySession(sm.active)
	sm.mu.RUnlock()
	if cur != nil && cur.ID != sid {
		if !replace {
			return nil, nil, ErrSessionActive
		}
		if cur.Persistent {
			if _, err := sm.pauseActiveLocked(ctx); err != nil {
				return nil, nil, err
			}
		} else {
			if err := sm.stopSessionLocked(ctx); err != nil {
				return nil, nil, err
			}
		}
	}

	sm.emit("resuming", "Resuming persistent session "+sid, "info")
	var warnings []string
	if sm.onResume != nil {
		var rErr error
		warnings, rErr = sm.onResume(ctx, *target)
		if rErr != nil {
			return nil, warnings, fmt.Errorf("resume session %s: %w", sid, rErr)
		}
	}

	if sm.store != nil {
		if _, err := sm.store.WriteDB().ExecContext(ctx,
			`UPDATE sessions SET status='ready', paused_at='' WHERE id=?`,
			sid,
		); err != nil {
			return nil, warnings, fmt.Errorf("persist resumed state for %s: %w", sid, err)
		}
	}

	target.Status = StatusReady
	target.PausedAt = ""
	sm.mu.Lock()
	sm.active = copySession(target)
	sm.mu.Unlock()

	sm.emit("ready", fmt.Sprintf("Session %s resumed at %s", sid, target.ConsoleURL), "info")
	return sm.Active(), warnings, nil
}

// DestroySavedSession tears down all Docker resources for sid, explicitly purges its ephemeral SQLite data
// and snapshots (preserving the sessions row and scenario_runs), and marks the session stopped.
func (sm *SessionManager) DestroySavedSession(ctx context.Context, sid string) error {
	sm.lifecycleMu.Lock()
	defer sm.lifecycleMu.Unlock()

	if _, err := sm.loadSession(ctx, sid); err != nil {
		return err
	}

	sm.mu.Lock()
	isActive := sm.active != nil && sm.active.ID == sid
	if isActive {
		sm.active.Status = StatusStopping
	}
	sm.mu.Unlock()

	sm.emit("teardown", "Destroying session "+sid, "info")

	var cleanupErrs []error
	recordErr := func(label string, err error) {
		if err == nil || isDockerNotFoundErr(err) {
			return
		}
		log.Printf("destroy session %s: %s: %v", sid, label, err)
		cleanupErrs = append(cleanupErrs, fmt.Errorf("%s: %w", label, err))
	}

	if sm.onTeardown != nil {
		recordErr("teardown hook", sm.onTeardown(ctx, sid))
	}
	if sm.emu != nil {
		recordErr("stop emulator", sm.emu.StopSession(ctx, sid))
	}

	if sm.docker != nil {
		ctrs, nets, vols, listErr := sm.docker.ListByLabel(ctx, "aws-arena.session", sid)
		if listErr != nil {
			recordErr("list session resources", listErr)
		} else {
			for _, id := range ctrs {
				recordErr("remove container "+id, sm.docker.StopRemoveContainer(ctx, id))
			}
			for _, id := range nets {
				recordErr("remove network "+id, sm.docker.RemoveNetwork(ctx, id))
			}
			for _, v := range vols {
				recordErr("remove volume "+v, sm.docker.RemoveVolume(ctx, v))
			}
		}
		if imgs, imgErr := sm.docker.ListImagesByLabel(ctx, "aws-arena.session", sid); imgErr != nil {
			recordErr("list session images", imgErr)
		} else {
			for _, id := range imgs {
				recordErr("remove image "+id, sm.docker.RemoveImage(ctx, id, true))
			}
		}
	}

	if len(cleanupErrs) > 0 {
		if isActive {
			sm.mu.Lock()
			if sm.active != nil && sm.active.ID == sid {
				sm.active.Status = StatusError
			}
			sm.mu.Unlock()
		}
		return fmt.Errorf("destroy session %s cleanup failed (SQLite data preserved for retry): %w", sid, errors.Join(cleanupErrs...))
	}

	if sm.store != nil {
		if err := sm.store.PurgeSessionData(ctx, sid); err != nil {
			return fmt.Errorf("purge session data for %s: %w", sid, err)
		}
		if _, err := sm.store.WriteDB().ExecContext(ctx,
			`UPDATE sessions SET status='stopped', paused_at='', ended_at=? WHERE id=?`,
			time.Now().UTC().Format(time.RFC3339), sid,
		); err != nil {
			return fmt.Errorf("mark session %s stopped: %w", sid, err)
		}
	}

	if isActive {
		sm.mu.Lock()
		if sm.active != nil && sm.active.ID == sid {
			sm.active = nil
		}
		sm.mu.Unlock()
	}

	sm.emit("stopped", "Session "+sid+" destroyed cleanly", "info")
	return nil
}

func isDockerNotFoundErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not found") || strings.Contains(msg, "no such") || strings.Contains(msg, "(404)")
}

// ListPersistentSessions returns all persistent sessions in 'ready' or 'paused' status with snapshot counts.
func (sm *SessionManager) ListPersistentSessions(ctx context.Context) ([]PersistentSessionSummary, error) {
	if sm.store == nil {
		return []PersistentSessionSummary{}, nil
	}
	rows, err := sm.store.ReadDB().QueryContext(ctx, `
		SELECT s.id, s.name, s.scenario_id, s.account_id, s.regions_json, s.air_gapped,
		       s.persistent, s.bootstrap_org, s.status, s.console_url, s.gateway_url, s.starting_principal_arn,
		       s.started_at, s.paused_at, COUNT(sn.id)
		FROM sessions s
		LEFT JOIN session_snapshots sn ON sn.session_id = s.id
		WHERE s.persistent = 1 AND s.status IN ('ready', 'paused')
		GROUP BY s.id
		ORDER BY s.started_at DESC
	`)
	if err != nil {
		return nil, fmt.Errorf("list persistent sessions: %w", err)
	}
	defer rows.Close()

	out := make([]PersistentSessionSummary, 0)
	for rows.Next() {
		var (
			sum        PersistentSessionSummary
			regionsStr string
			ag, pers   int
			bootOrg    int
			statusStr  string
			startedStr string
		)
		if err := rows.Scan(
			&sum.ID, &sum.Name, &sum.ScenarioID, &sum.AccountID, &regionsStr,
			&ag, &pers, &bootOrg, &statusStr, &sum.ConsoleURL, &sum.GatewayURL,
			&sum.StartingPrincipalARN, &startedStr, &sum.PausedAt, &sum.SnapshotCount,
		); err != nil {
			return nil, fmt.Errorf("scan persistent session: %w", err)
		}
		sum.AirGapped = ag != 0
		sum.Persistent = pers != 0
		sum.BootstrapOrg = bootOrg != 0
		sum.Status = SessionStatus(statusStr)
		_ = json.Unmarshal([]byte(regionsStr), &sum.Regions)
		if t, pErr := time.Parse(time.RFC3339, startedStr); pErr == nil {
			sum.StartedAt = t.UTC()
		}
		out = append(out, sum)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate persistent sessions: %w", err)
	}
	return out, nil
}

// ReattachOrPauseOnBoot reconciles session states on server startup:
//   - Non-persistent 'starting'/'ready' rows are marked 'stopped'.
//   - Persistent 'ready' rows are inspected for live (running or paused) containers.
//     If exactly one persistent 'ready' row has live containers, it is auto-reattached via onResume.
//     All other persistent 'ready' rows are marked 'paused' so they remain safely resumable.
func (sm *SessionManager) ReattachOrPauseOnBoot(ctx context.Context) error {
	sm.lifecycleMu.Lock()
	defer sm.lifecycleMu.Unlock()

	if sm.store == nil {
		return nil
	}
	nowUTC := time.Now().UTC().Format(time.RFC3339)

	if _, err := sm.store.WriteDB().ExecContext(ctx,
		`UPDATE sessions SET status='stopped', ended_at=? WHERE persistent=0 AND status IN ('starting', 'ready')`,
		nowUTC,
	); err != nil {
		return fmt.Errorf("mark ephemeral sessions stopped on boot: %w", err)
	}

	rows, err := sm.store.ReadDB().QueryContext(ctx, `
		SELECT id, name, scenario_id, account_id, regions_json, air_gapped, persistent, bootstrap_org,
		       status, console_url, gateway_url, starting_principal_arn, started_at,
		       paused_at, tunnel_token, default_access_key_id
		FROM sessions
		WHERE persistent = 1 AND status = 'ready'
		ORDER BY started_at DESC
	`)
	if err != nil {
		return fmt.Errorf("query ready persistent sessions on boot: %w", err)
	}
	var ready []Session
	for rows.Next() {
		sess, sErr := scanFullSession(rows)
		if sErr != nil {
			_ = rows.Close()
			return fmt.Errorf("scan ready persistent session on boot: %w", sErr)
		}
		ready = append(ready, sess)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close ready persistent sessions rows: %w", err)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate ready persistent sessions on boot: %w", err)
	}
	if len(ready) == 0 {
		return nil
	}

	var live []Session
	var dead []Session
	for _, sess := range ready {
		if sm.sessionHasLiveContainers(ctx, sess.ID) {
			live = append(live, sess)
		} else {
			dead = append(dead, sess)
		}
	}

	markPaused := func(sid string) {
		if _, err := sm.store.WriteDB().ExecContext(ctx,
			`UPDATE sessions SET status='paused', paused_at=? WHERE id=?`,
			nowUTC, sid,
		); err != nil {
			log.Printf("boot: mark persistent session %s paused: %v", sid, err)
		}
	}

	for _, sess := range dead {
		markPaused(sess.ID)
	}

	if len(live) == 1 {
		sess := live[0]
		if sm.onResume != nil {
			if warnings, rErr := sm.onResume(ctx, sess); rErr != nil {
				log.Printf("boot: failed auto-reattaching persistent session %s: %v; marking paused", sess.ID, rErr)
				markPaused(sess.ID)
				return nil
			} else if len(warnings) > 0 {
				log.Printf("boot: auto-reattached %s with warnings: %s", sess.ID, strings.Join(warnings, "; "))
			}
		}
		sess.Status = StatusReady
		sess.PausedAt = ""
		sm.mu.Lock()
		sm.active = copySession(&sess)
		sm.mu.Unlock()
		sm.emit("ready", fmt.Sprintf("Reattached persistent session %s at %s", sess.ID, sess.ConsoleURL), "info")
		return nil
	}

	for _, sess := range live {
		markPaused(sess.ID)
	}
	return nil
}

func (sm *SessionManager) sessionHasLiveContainers(ctx context.Context, sid string) bool {
	if sm.docker == nil {
		return false
	}
	ctrs, _, _, err := sm.docker.ListResourcesByLabel(ctx, "aws-arena.session", sid)
	if err != nil {
		log.Printf("boot: list containers for session %s: %v", sid, err)
		return false
	}
	for _, ctr := range ctrs {
		info, iErr := sm.docker.InspectContainer(ctx, ctr.ID)
		if iErr != nil {
			continue
		}
		if info.Running || info.Paused {
			return true
		}
	}
	return false
}

func (sm *SessionManager) loadSession(ctx context.Context, sid string) (*Session, error) {
	if sm.store == nil {
		return nil, ErrSessionNotFound
	}
	row := sm.store.ReadDB().QueryRowContext(ctx, `
		SELECT id, name, scenario_id, account_id, regions_json, air_gapped, persistent, bootstrap_org,
		       status, console_url, gateway_url, starting_principal_arn, started_at,
		       paused_at, tunnel_token, default_access_key_id
		FROM sessions
		WHERE id = ?
	`, sid)
	sess, err := scanFullSession(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrSessionNotFound
	}
	if err != nil {
		return nil, err
	}
	return &sess, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanFullSession(rs rowScanner) (Session, error) {
	var (
		sess       Session
		regionsStr string
		ag, pers   int
		bootOrg    int
		statusStr  string
		startedStr string
	)
	if err := rs.Scan(
		&sess.ID, &sess.Name, &sess.ScenarioID, &sess.AccountID, &regionsStr,
		&ag, &pers, &bootOrg, &statusStr, &sess.ConsoleURL, &sess.GatewayURL,
		&sess.StartingPrincipalARN, &startedStr, &sess.PausedAt,
		&sess.TunnelToken, &sess.DefaultAccessKeyID,
	); err != nil {
		return Session{}, err
	}
	sess.AirGapped = ag != 0
	sess.Persistent = pers != 0
	sess.BootstrapOrg = bootOrg != 0
	sess.Status = SessionStatus(statusStr)
	_ = json.Unmarshal([]byte(regionsStr), &sess.Regions)
	if t, err := time.Parse(time.RFC3339, startedStr); err == nil {
		sess.StartedAt = t.UTC()
	}
	return sess, nil
}

func (sm *SessionManager) StopSession(ctx context.Context) error {
	sm.lifecycleMu.Lock()
	defer sm.lifecycleMu.Unlock()
	return sm.stopSessionLocked(ctx)
}

// StopSessionChecked stops the active session atomically under lifecycleMu.
// When allowPersistent is false and the active session is persistent, it returns ErrNotPersistent.
func (sm *SessionManager) StopSessionChecked(ctx context.Context, allowPersistent bool) error {
	sm.lifecycleMu.Lock()
	defer sm.lifecycleMu.Unlock()
	if !allowPersistent {
		sm.mu.RLock()
		isPers := sm.active != nil && sm.active.Persistent
		sm.mu.RUnlock()
		if isPers {
			return ErrNotPersistent
		}
	}
	return sm.stopSessionLocked(ctx)
}

// StopSessionIfID stops the active session only if its ID matches expectedID.
func (sm *SessionManager) StopSessionIfID(ctx context.Context, expectedID string) error {
	sm.lifecycleMu.Lock()
	defer sm.lifecycleMu.Unlock()
	sm.mu.Lock()
	if sm.active == nil || sm.active.ID != expectedID {
		sm.mu.Unlock()
		return nil
	}
	sm.mu.Unlock()
	return sm.stopSessionLocked(ctx)
}

func (sm *SessionManager) stopSessionLocked(ctx context.Context) error {
	sm.mu.Lock()
	if sm.active == nil {
		sm.mu.Unlock()
		return nil
	}
	sid := sm.active.ID
	sm.active.Status = StatusStopping
	sm.mu.Unlock()

	sm.emit("teardown", "Stopping session "+sid, "info")

	if sm.onTeardown != nil {
		_ = sm.onTeardown(ctx, sid)
	}
	_ = sm.emu.StopSession(ctx, sid)

	ctrs, nets, vols, _ := sm.docker.ListByLabel(ctx, "aws-arena.session", sid)
	for _, id := range ctrs {
		_ = sm.docker.StopRemoveContainer(ctx, id)
	}
	for _, id := range nets {
		_ = sm.docker.RemoveNetwork(ctx, id)
	}
	for _, v := range vols {
		_ = sm.docker.RemoveVolume(ctx, v)
	}
	if imgs, err := sm.docker.ListImagesByLabel(ctx, "aws-arena.session", sid); err == nil {
		for _, id := range imgs {
			if rErr := sm.docker.RemoveImage(ctx, id, true); rErr != nil && !isDockerNotFoundErr(rErr) {
				log.Printf("stop session %s: remove image %s: %v", sid, id, rErr)
			}
		}
	}

	if sm.store != nil {
		_, _ = sm.store.WriteDB().ExecContext(ctx, `UPDATE sessions SET status='stopped', ended_at=? WHERE id=?`, time.Now().UTC().Format(time.RFC3339), sid)
	}

	sm.mu.Lock()
	sm.active = nil
	sm.mu.Unlock()
	sm.emit("stopped", "Session "+sid+" stopped cleanly", "info")
	return nil
}
