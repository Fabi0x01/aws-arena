package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/ecs"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	defaultScheduleInterval = 1 * time.Second
	defaultAlarmInterval    = 5 * time.Second
	defaultMetricFlush      = 5 * time.Second
	maxAsyncPerSession      = 32
)

// LambdaPolicyChecker enforces a target Lambda function's resource-based policy
// for service-principal invocations (s3.amazonaws.com, events.amazonaws.com, scheduler.amazonaws.com).
type LambdaPolicyChecker func(ctx context.Context, sid, acct, reg, fnARN, servicePrincipal, sourceARN, sourceAccount string) bool

// LambdaInvoker invokes a Lambda function.
type LambdaInvoker func(ctx context.Context, sid, acct, reg, fnName string, payload []byte, async bool) error

// LambdaInvokerSync invokes a Lambda function synchronously and returns the response payload.
type LambdaInvokerSync func(ctx context.Context, sid, acct, reg, fnName string, payload []byte) ([]byte, error)

// ECSRunner runs one or more ECS tasks for an EventBridge / Scheduler target.
type ECSRunner func(ctx context.Context, sid, acct, reg string, req ecs.RunTaskRequest) error

// ASGScaler executes an Auto Scaling scaling policy by PolicyARN within the given account and region.
type ASGScaler func(ctx context.Context, sid, acct, reg, policyARN, cause string) error

// AccountCallerProvider resolves temporary credentials for a target member account.
type AccountCallerProvider func(ctx context.Context, sid, acct string) (*sts.CallerIdentity, error)

// Config configures the Bridge Manager.
type Config struct {
	Gateway             *gateway.Gateway
	CallerProvider      func(sid string) *sts.CallerIdentity
	AssumeAccountCaller AccountCallerProvider
	AccountRegions      func(sid string) []string
	LambdaPolicyChecker LambdaPolicyChecker
	LambdaInvoker       LambdaInvoker
	LambdaInvokerSync   LambdaInvokerSync
	HTTPClient          *http.Client
	ECSRunner           ECSRunner
	ASGScaler           ASGScaler
	ScheduleInterval    time.Duration
	AlarmInterval       time.Duration
	MetricFlushInterval time.Duration
	Now                 func() time.Time
}

const maxDispatchPerSec = 20

type dispatchWindow struct {
	windowStart time.Time
	count       int
}

type sessionState struct {
	id       string
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	sem      chan struct{}
	stopped  bool
	done     chan struct{}
	stopOnce sync.Once
	// knownAcctRegs tracks (acct|region) pairs observed for this session.
	knownAcctRegs map[string]struct{}
}

// Manager coordinates event-driven AWS bridges per session:
// S3 Event Notifications → Lambda, EventBridge/Scheduler → Lambda/ECS,
// and CloudWatch automatic metrics + Alarm evaluator → ASG / SNS.
type Manager struct {
	gw                  *gateway.Gateway
	callerProvider      func(sid string) *sts.CallerIdentity
	assumeAccountCaller AccountCallerProvider
	accountRegions      func(sid string) []string
	lambdaPolicy        LambdaPolicyChecker
	lambdaInvoker       LambdaInvoker
	lambdaInvokerSync   LambdaInvokerSync
	httpClient          *http.Client
	ecsRunner           ECSRunner
	asgScaler           ASGScaler
	scheduleInterval    time.Duration
	alarmInterval       time.Duration
	metricInterval      time.Duration
	nowFn               func() time.Time

	mu             sync.Mutex
	store          *db.Store
	onStateChange  func(sessionID, accountID, region, service, op string)
	sessions       map[string]*sessionState
	stopping       map[string]*sessionState
	sessionGen     map[string]uint64
	keyGen         map[string]uint64
	persistLocks   map[string]*sync.Mutex
	s3Notifs       map[string]*s3NotifEntry     // key: sid|acct|reg|bucket
	ebRules        map[string]*ebRule           // key: sid|acct|reg|bus|name
	ebSchedules    map[string]*ebSchedule       // key: sid|acct|reg|group|name
	snsSubs        map[string]*snsSubEntry      // key: sid|acct|reg|topicARN
	cwComposites   map[string]*cwCompositeAlarm // key: sid|acct|reg|alarmName
	ebExtras       *ebExtrasHandler
	metricsBuf     map[string][]metricPoint   // key: sid|acct|reg|namespace
	dispatchLimits map[string]*dispatchWindow // key: sid|kind|...
}

// NewManager creates a new bridge Manager with safe defaults.
func NewManager(cfg Config) *Manager {
	schedInt := cfg.ScheduleInterval
	if schedInt <= 0 {
		schedInt = defaultScheduleInterval
	}
	alarmInt := cfg.AlarmInterval
	if alarmInt <= 0 {
		alarmInt = defaultAlarmInterval
	}
	flushInt := cfg.MetricFlushInterval
	if flushInt <= 0 {
		flushInt = defaultMetricFlush
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	return &Manager{
		gw:                  cfg.Gateway,
		callerProvider:      cfg.CallerProvider,
		assumeAccountCaller: cfg.AssumeAccountCaller,
		accountRegions:      cfg.AccountRegions,
		lambdaPolicy:        cfg.LambdaPolicyChecker,
		lambdaInvoker:       cfg.LambdaInvoker,
		lambdaInvokerSync:   cfg.LambdaInvokerSync,
		httpClient:          cfg.HTTPClient,
		ecsRunner:           cfg.ECSRunner,
		asgScaler:           cfg.ASGScaler,
		scheduleInterval:    schedInt,
		alarmInterval:       alarmInt,
		metricInterval:      flushInt,
		nowFn:               nowFn,
		sessions:            make(map[string]*sessionState),
		stopping:            make(map[string]*sessionState),
		sessionGen:          make(map[string]uint64),
		keyGen:              make(map[string]uint64),
		persistLocks:        make(map[string]*sync.Mutex),
		s3Notifs:            make(map[string]*s3NotifEntry),
		ebRules:             make(map[string]*ebRule),
		ebSchedules:         make(map[string]*ebSchedule),
		snsSubs:             make(map[string]*snsSubEntry),
		metricsBuf:          make(map[string][]metricPoint),
		dispatchLimits:      make(map[string]*dispatchWindow),
	}
}

func (m *Manager) now() time.Time {
	return m.nowFn().UTC()
}

// SetStore configures an optional SQLite store for persisting EventBridge rules and schedules.
func (m *Manager) SetStore(s *db.Store) {
	m.mu.Lock()
	m.store = s
	m.mu.Unlock()
}

func (m *Manager) getStore() *db.Store {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.store
}

func (m *Manager) persistLock(sid string) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	lk, ok := m.persistLocks[sid]
	if !ok {
		lk = &sync.Mutex{}
		m.persistLocks[sid] = lk
	}
	return lk
}

func (m *Manager) bumpKeyGenLocked(kind, key string) uint64 {
	kk := kind + "|" + key
	m.keyGen[kk]++
	return m.keyGen[kk]
}

// SetOnStateChange registers an optional callback invoked outside locks when an alarm changes state or S3/EventBridge dispatches.
func (m *Manager) SetOnStateChange(fn func(sessionID, accountID, region, service, op string)) {
	m.mu.Lock()
	m.onStateChange = fn
	m.mu.Unlock()
}

func (m *Manager) notifyStateChange(sid, acct, reg, service, op string) {
	m.mu.Lock()
	fn := m.onStateChange
	m.mu.Unlock()
	if fn != nil {
		fn(sid, acct, reg, service, op)
	}
}

// StartSession starts background schedule, metric flush, and alarm evaluation loops for sid.
// It is idempotent if sid is already running.
func (m *Manager) StartSession(sid string) {
	if sid == "" {
		return
	}
	m.mu.Lock()
	if existing, ok := m.sessions[sid]; ok && !existing.stopped {
		m.mu.Unlock()
		return
	}
	m.sessionGen[sid]++
	gen := m.sessionGen[sid]
	ctx, cancel := context.WithCancel(context.Background())
	ss := &sessionState{
		id:            sid,
		ctx:           ctx,
		cancel:        cancel,
		sem:           make(chan struct{}, maxAsyncPerSession),
		done:          make(chan struct{}),
		knownAcctRegs: make(map[string]struct{}),
	}
	m.sessions[sid] = ss
	ss.wg.Add(1) // tracks loadSessionState until goroutines are registered
	m.mu.Unlock()

	m.loadSessionState(sid, ss, gen)

	m.mu.Lock()
	if ss.stopped || m.sessions[sid] != ss || m.sessionGen[sid] != gen {
		m.mu.Unlock()
		ss.wg.Done()
		return
	}
	ss.wg.Add(3)
	m.mu.Unlock()
	ss.wg.Done()

	go func() {
		defer ss.wg.Done()
		t := time.NewTicker(m.scheduleInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				m.TickSchedules(ctx, sid, m.now())
			}
		}
	}()

	go func() {
		defer ss.wg.Done()
		t := time.NewTicker(m.metricInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				m.FlushMetrics(ctx, sid)
			}
		}
	}()

	go func() {
		defer ss.wg.Done()
		t := time.NewTicker(m.alarmInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				m.EvaluateAlarmsNow(ctx, sid)
			}
		}
	}()
}

// PauseSession stops background goroutines for sid and waits for them to exit
// WITHOUT deleting persisted bridge_state rows or wiping rule/schedule metadata.
func (m *Manager) PauseSession(sid string) {
	if sid == "" {
		return
	}
	m.mu.Lock()
	m.sessionGen[sid]++
	ss := m.sessions[sid]
	if ss != nil {
		ss.stopped = true
		ss.cancel()
		delete(m.sessions, sid)
		m.stopping[sid] = ss
	} else {
		ss = m.stopping[sid]
	}
	m.mu.Unlock()

	if ss != nil {
		ss.stopOnce.Do(func() {
			ss.wg.Wait()
			close(ss.done)
			m.mu.Lock()
			if m.stopping[sid] == ss {
				delete(m.stopping, sid)
			}
			m.mu.Unlock()
		})
		<-ss.done
	}
}

// StopSession cancels all goroutines for sid, waits for them to exit, and clears all per-session caches.
// Concurrent calls wait on the active session's done channel so drain is guaranteed before returning.
func (m *Manager) StopSession(sid string) {
	if sid == "" {
		return
	}
	m.mu.Lock()
	m.sessionGen[sid]++
	ss := m.sessions[sid]
	if ss != nil {
		ss.stopped = true
		ss.cancel()
		delete(m.sessions, sid)
		m.stopping[sid] = ss
	} else {
		ss = m.stopping[sid]
	}
	prefix := sid + "|"
	for k := range m.s3Notifs {
		if strings.HasPrefix(k, prefix) {
			delete(m.s3Notifs, k)
		}
	}
	for k := range m.ebRules {
		if strings.HasPrefix(k, prefix) {
			delete(m.ebRules, k)
		}
	}
	for k := range m.ebSchedules {
		if strings.HasPrefix(k, prefix) {
			delete(m.ebSchedules, k)
		}
	}
	for k := range m.snsSubs {
		if strings.HasPrefix(k, prefix) {
			delete(m.snsSubs, k)
		}
	}
	for k := range m.metricsBuf {
		if strings.HasPrefix(k, prefix) {
			delete(m.metricsBuf, k)
		}
	}
	for k := range m.dispatchLimits {
		if strings.HasPrefix(k, prefix) {
			delete(m.dispatchLimits, k)
		}
	}
	for k := range m.keyGen {
		if strings.HasPrefix(k, "eb_rule|"+prefix) || strings.HasPrefix(k, "eb_schedule|"+prefix) || strings.HasPrefix(k, "sns_sub|"+prefix) {
			delete(m.keyGen, k)
		}
	}
	store := m.store
	m.mu.Unlock()

	if ss != nil {
		ss.stopOnce.Do(func() {
			ss.wg.Wait()
			close(ss.done)
			m.mu.Lock()
			if m.stopping[sid] == ss {
				delete(m.stopping, sid)
			}
			m.mu.Unlock()
		})
		<-ss.done
	}

	if store != nil {
		pmu := m.persistLock(sid)
		pmu.Lock()
		if _, err := store.DB().Exec(`DELETE FROM bridge_state WHERE session_id = ?`, sid); err != nil {
			log.Printf("bridge StopSession %s: delete bridge_state: %v", sid, err)
		}
		pmu.Unlock()
	}
}

func (m *Manager) allowDispatch(key string) bool {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.dispatchLimits) > 4096 {
		cutoff := now.Add(-1 * time.Second)
		for k, w := range m.dispatchLimits {
			if w.windowStart.Before(cutoff) {
				delete(m.dispatchLimits, k)
			}
		}
	}
	w := m.dispatchLimits[key]
	if w == nil || now.Sub(w.windowStart) >= time.Second {
		m.dispatchLimits[key] = &dispatchWindow{windowStart: now, count: 1}
		return true
	}
	if w.count >= maxDispatchPerSec {
		return false
	}
	w.count++
	return true
}

func (m *Manager) recordAcctRegion(sid, acct, reg string) {
	if sid == "" || acct == "" || reg == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if ss, ok := m.sessions[sid]; ok && !ss.stopped {
		ss.knownAcctRegs[acct+"|"+reg] = struct{}{}
	}
}

func (m *Manager) sessionAcctRegions(sid string) [][2]string {
	seen := make(map[string]struct{})
	var out [][2]string
	add := func(acct, reg string) {
		if acct == "" || reg == "" {
			return
		}
		k := acct + "|" + reg
		if _, ok := seen[k]; ok {
			return
		}
		seen[k] = struct{}{}
		out = append(out, [2]string{acct, reg})
	}
	m.mu.Lock()
	if ss, ok := m.sessions[sid]; ok {
		for k := range ss.knownAcctRegs {
			acct, reg, ok := strings.Cut(k, "|")
			if ok {
				add(acct, reg)
			}
		}
	}
	m.mu.Unlock()

	if len(out) == 0 && m.callerProvider != nil {
		if caller := m.callerProvider(sid); caller != nil && caller.AccountID != "" {
			var regs []string
			if m.accountRegions != nil {
				regs = m.accountRegions(sid)
			}
			if len(regs) == 0 {
				regs = []string{"us-east-1"}
			}
			for _, r := range regs {
				add(caller.AccountID, r)
			}
		}
	}
	return out
}

// spawnAsync schedules fn to run asynchronously under sid's lifecycle context and concurrency cap.
// If the session is stopped or not registered via StartSession, fn runs bounded with a detached timeout context.
func (m *Manager) spawnAsync(sid string, fn func(ctx context.Context)) {
	m.mu.Lock()
	ss := m.sessions[sid]
	if ss != nil && !ss.stopped {
		select {
		case ss.sem <- struct{}{}:
			ss.wg.Add(1)
			ctx := ss.ctx
			m.mu.Unlock()
			go func() {
				defer ss.wg.Done()
				defer func() { <-ss.sem }()
				defer func() {
					if r := recover(); r != nil {
						log.Printf("bridge async panic (session=%s): %v", sid, r)
					}
				}()
				fn(ctx)
			}()
			return
		default:
			m.mu.Unlock()
			log.Printf("bridge async concurrency limit reached (session=%s); dropping event", sid)
			return
		}
	}
	m.mu.Unlock()
	if ss != nil && ss.stopped {
		return
	}
	// Session wasn't explicitly started (e.g., direct unit test); execute inline with a timeout.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	fn(ctx)
}

// HandlePostResponse is registered on the Gateway via AddPostResponseHookFull.
func (m *Manager) HandlePostResponse(ev gateway.PostResponseEvent) {
	if ev.SessionID == "" {
		return
	}
	if ev.Request != nil && gateway.IsInternalCall(ev.Request.Context()) {
		return
	}
	m.recordAcctRegion(ev.SessionID, ev.AccountID, ev.Region)

	switch ev.Service {
	case "s3":
		m.handleS3PostResponse(ev)
	case "events":
		m.handleEventBridgePostResponse(ev)
	case "scheduler":
		m.handleSchedulerPostResponse(ev)
	case "sns":
		m.handleSNSPostResponse(ev)
	case "secretsmanager":
		m.handleSecretsPostResponse(ev)
	}
	m.emitNativeEvent(ev)
	m.handleMetricsPostResponse(ev)
}

// callGateway dispatches an internal SigV4-signed request to m.gw tagged with WithInternalCall
// so post-response hooks ignore it and cannot recurse.
func (m *Manager) callGateway(ctx context.Context, sid, acct, reg, service, method, path string, headers map[string]string, body []byte) (int, []byte, error) {
	if m.gw == nil || m.callerProvider == nil {
		return 0, nil, fmt.Errorf("gateway or caller provider not configured")
	}
	caller := m.callerProvider(sid)
	if caller == nil {
		return 0, nil, fmt.Errorf("no caller credentials for session %s", sid)
	}
	if acct != "" && acct != caller.AccountID {
		if m.assumeAccountCaller == nil {
			return 0, nil, fmt.Errorf("cross-account caller provider not configured for account %s (session %s)", acct, sid)
		}
		assumed, err := m.assumeAccountCaller(ctx, sid, acct)
		if err != nil {
			return 0, nil, fmt.Errorf("failed assuming caller for account %s (session %s): %w", acct, sid, err)
		}
		if assumed == nil || assumed.AccountID != acct {
			return 0, nil, fmt.Errorf("assumed caller account mismatch for %s (session %s)", acct, sid)
		}
		caller = assumed
	}
	if reg == "" {
		reg = "us-east-1"
	}
	callCtx := gateway.WithInternalCall(ctx)
	var bodyReader io.Reader
	if len(body) > 0 {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(callCtx, method, path, bodyReader)
	if err != nil {
		return 0, nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if strings.HasPrefix(caller.AccessKeyID, "ASIA") && caller.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", caller.SessionToken)
	}
	gateway.SignRequestV4(req, body, caller.AccessKeyID, caller.SecretAccessKey, reg, service, time.Now().UTC())
	rr := httptest.NewRecorder()
	m.gw.ServeHTTP(rr, req)
	return rr.Code, rr.Body.Bytes(), nil
}

func (m *Manager) callMonitoringJSON(ctx context.Context, sid, acct, reg, op string, payload any) (int, []byte, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, err
	}
	return m.callGateway(ctx, sid, acct, reg, "monitoring", http.MethodPost, "/", map[string]string{
		"Content-Type":      "application/x-amz-json-1.0",
		"X-Amz-Target":      "GraniteServiceVersion20100801." + op,
		"X-Amzn-Query-Mode": "true",
		"Accept":            "application/json",
	}, raw)
}

func parseLambdaARN(arn string) (reg, acct, name string, ok bool) {
	parts := strings.Split(arn, ":")
	if len(parts) < 7 || parts[0] != "arn" || parts[2] != "lambda" || parts[5] != "function" {
		return "", "", "", false
	}
	name = strings.TrimSpace(parts[6])
	if name == "" {
		return "", "", "", false
	}
	return parts[3], parts[4], name, true
}

func parseECSClusterARN(arn string) (reg, acct, cluster string, ok bool) {
	parts := strings.Split(arn, ":")
	if len(parts) < 6 || parts[0] != "arn" || parts[2] != "ecs" {
		return "", "", "", false
	}
	res := strings.Join(parts[5:], ":")
	if !strings.HasPrefix(res, "cluster/") {
		return "", "", "", false
	}
	cluster = strings.TrimPrefix(res, "cluster/")
	if cluster == "" {
		return "", "", "", false
	}
	return parts[3], parts[4], cluster, true
}
