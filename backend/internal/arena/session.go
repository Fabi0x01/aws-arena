package arena

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
)

// ErrSessionActive is returned when attempting to start a second concurrent session without Replace.
var ErrSessionActive = errors.New("an active session already exists")

type SessionStatus string

const (
	StatusStarting SessionStatus = "starting"
	StatusReady    SessionStatus = "ready"
	StatusStopping SessionStatus = "stopping"
	StatusError    SessionStatus = "error"
)

type Session struct {
	ID                   string        `json:"id"`
	ScenarioID           string        `json:"scenario_id"`
	AccountID            string        `json:"account_id"`
	Regions              []string      `json:"regions"`
	AirGapped            bool          `json:"air_gapped"`
	Status               SessionStatus `json:"status"`
	ConsoleURL           string        `json:"console_url"`
	GatewayURL           string        `json:"gateway_url"`
	StartingPrincipalARN string        `json:"starting_principal_arn"`
	StartedAt            time.Time     `json:"started_at"`
}

type SessionEvent struct {
	Step      string    `json:"step"`
	Message   string    `json:"message"`
	Level     string    `json:"level"`
	Timestamp time.Time `json:"timestamp"`
}

type StartSessionRequest struct {
	ScenarioID           string   `json:"scenario_id"`
	AccountID            string   `json:"account_id"`
	Regions              []string `json:"regions"`
	AirGapped            bool     `json:"air_gapped"`
	StartingPrincipalARN string   `json:"starting_principal_arn"`
	Replace              bool     `json:"replace"`
}

// SessionManager enforces single-active-session semantics, orphan sweeping, and SSE events.
type SessionManager struct {
	store      *db.Store
	docker     dockerctl.Client
	emu        *emulator.Manager
	onTeardown func(ctx context.Context, sessionID string) error

	lifecycleMu sync.Mutex
	mu          sync.RWMutex
	active      *Session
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
	sm.subscribers[ch] = struct{}{}
	sm.mu.Unlock()
	return ch, func() {
		sm.mu.Lock()
		delete(sm.subscribers, ch)
		sm.mu.Unlock()
	}
}

// SweepOrphans removes all Docker containers, networks, and volumes carrying label aws-arena.session.
func (sm *SessionManager) SweepOrphans(ctx context.Context) (int, error) {
	ctrs, nets, vols, err := sm.docker.ListByLabel(ctx, "aws-arena.session", "")
	if err != nil {
		return 0, fmt.Errorf("list orphan docker resources: %w", err)
	}
	removed := 0
	for _, id := range ctrs {
		if err := sm.docker.StopRemoveContainer(ctx, id); err == nil {
			removed++
		}
	}
	for _, id := range nets {
		if err := sm.docker.RemoveNetwork(ctx, id); err == nil {
			removed++
		}
	}
	for _, name := range vols {
		if err := sm.docker.RemoveVolume(ctx, name); err == nil {
			removed++
		}
	}
	imgs, err := sm.docker.ListImagesByLabel(ctx, "aws-arena.session", "")
	if err != nil {
		log.Printf("sweep orphans: list images by label: %v", err)
	} else {
		for _, id := range imgs {
			if err := sm.docker.RemoveImage(ctx, id, true); err == nil {
				removed++
			}
		}
	}
	return removed, nil
}

func (sm *SessionManager) Active() *Session {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	if sm.active == nil {
		return nil
	}
	cp := *sm.active
	cp.Regions = append([]string(nil), sm.active.Regions...)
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
	hasActive := sm.active != nil
	sm.mu.RUnlock()
	if hasActive {
		if !req.Replace {
			return nil, ErrSessionActive
		}
		if err := sm.stopSessionLocked(ctx); err != nil {
			return nil, err
		}
	}

	sm.mu.Lock()

	accountID := req.AccountID
	if accountID == "" {
		accountID = "111111111111"
	}
	regions := req.Regions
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
		ScenarioID:           req.ScenarioID,
		AccountID:            accountID,
		Regions:              regions,
		AirGapped:            req.AirGapped,
		Status:               StatusStarting,
		ConsoleURL:           fmt.Sprintf("http://%s.console.localhost:8080", sid),
		GatewayURL:           "http://127.0.0.1:4566",
		StartingPrincipalARN: principal,
		StartedAt:            time.Now().UTC(),
	}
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
		_, _ = sm.store.DB().Exec(
			`INSERT INTO sessions (id, scenario_id, account_id, regions_json, air_gapped, status, console_url, gateway_url, starting_principal_arn, started_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			sess.ID, sess.ScenarioID, sess.AccountID, string(rj), ag, string(sess.Status),
			sess.ConsoleURL, sess.GatewayURL, sess.StartingPrincipalARN, sess.StartedAt.Format(time.RFC3339),
		)
	}

	sm.emit("ready", fmt.Sprintf("Session %s is ready at %s", sid, sess.ConsoleURL), "info")
	return sm.Active(), nil
}

func (sm *SessionManager) StopSession(ctx context.Context) error {
	sm.lifecycleMu.Lock()
	defer sm.lifecycleMu.Unlock()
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

	if sm.store != nil {
		_, _ = sm.store.DB().Exec(`UPDATE sessions SET status='stopped', ended_at=? WHERE id=?`, time.Now().UTC().Format(time.RFC3339), sid)
	}

	sm.mu.Lock()
	sm.active = nil
	sm.mu.Unlock()
	sm.emit("stopped", "Session "+sid+" stopped cleanly", "info")
	return nil
}
