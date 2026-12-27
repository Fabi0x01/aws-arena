package cloudtrail

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/observability"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	defaultDeliveryInterval = 5 * time.Second
	deliveryBatchLimit      = 500
)

// AccountCallerProvider resolves temporary credentials for a target member account.
type AccountCallerProvider func(ctx context.Context, sid, acct string) (*sts.CallerIdentity, error)

// S3PutPolicyEvaluator evaluates whether cloudtrail.amazonaws.com is explicitly allowed
// by the target S3 bucket's resource policy to put the log object. Must fail closed.
type S3PutPolicyEvaluator func(ctx context.Context, sid, trailAcct, bucket, key, trailARN string) (allowed bool, ownerAcct string, reason string)

// DeliveryConfig configures the CloudTrail S3 DeliveryManager.
type DeliveryConfig struct {
	Store               *db.Store
	Gateway             *gateway.Gateway
	CallerProvider      func(sid string) *sts.CallerIdentity
	AssumeAccountCaller AccountCallerProvider
	AccountRegions      func(sid string) []string
	S3PutPolicyEval     S3PutPolicyEvaluator
	Interval            time.Duration
	Now                 func() time.Time
}

type trailInfo struct {
	AccountID                  string
	HomeRegion                 string
	Name                       string
	TrailARN                   string
	S3BucketName               string
	S3KeyPrefix                string
	IsMultiRegionTrail         bool
	IsOrganizationTrail        bool
	CloudWatchLogsLogGroupArn  string
	IncludeGlobalServiceEvents bool
	LogFileValidationEnabled   bool
}

type deliverySessionState struct {
	id       string
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	stopped  bool
	done     chan struct{}
	stopOnce sync.Once
	flushMu  sync.Mutex // serializes deliveries for this session only
	// knownAcctRegs tracks (acct|region) pairs observed for this session.
	knownAcctRegs map[string]struct{}
}

type fallbackFlushState struct {
	mu      sync.Mutex
	cleared bool
}

// DeliveryManager periodically delivers audit_events as authentic gzipped CloudTrail JSON
// log files into configured S3 trail buckets after enforcing bucket policies.
type DeliveryManager struct {
	store               *db.Store
	gw                  *gateway.Gateway
	callerProvider      func(sid string) *sts.CallerIdentity
	assumeAccountCaller AccountCallerProvider
	accountRegions      func(sid string) []string
	s3PutPolicyEval     S3PutPolicyEvaluator
	interval            time.Duration
	nowFn               func() time.Time

	mu             sync.Mutex
	wmPersistMu    sync.Mutex
	beforeReadHook func(context.Context) error
	sessions       map[string]*deliverySessionState
	stopping       map[string]*deliverySessionState
	sessionGen     map[string]uint64
	wmLoaded       map[string]bool
	wmKeyGen       map[string]uint64
	extraFlush     map[string]*fallbackFlushState // per-session flush lock for sessions without StartSession
	knownExtra     map[string]map[string]struct{} // sid -> set of acct|region (for sessions flushed without StartSession)
	watermarks     map[string]int64               // sid|trailKey -> last delivered audit_events.id
	lastDigestHash map[string]string              // sid|trailKey -> previous digest SHA-256 hex
	bucketRegions  map[string]string              // sid|ownerAcct|bucket -> resolved S3 region
}

// NewDeliveryManager creates a new CloudTrail S3 DeliveryManager.
func NewDeliveryManager(cfg DeliveryConfig) *DeliveryManager {
	interval := cfg.Interval
	if interval <= 0 {
		interval = defaultDeliveryInterval
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	return &DeliveryManager{
		store:               cfg.Store,
		gw:                  cfg.Gateway,
		callerProvider:      cfg.CallerProvider,
		assumeAccountCaller: cfg.AssumeAccountCaller,
		accountRegions:      cfg.AccountRegions,
		s3PutPolicyEval:     cfg.S3PutPolicyEval,
		interval:            interval,
		nowFn:               nowFn,
		sessions:            make(map[string]*deliverySessionState),
		stopping:            make(map[string]*deliverySessionState),
		sessionGen:          make(map[string]uint64),
		wmLoaded:            make(map[string]bool),
		wmKeyGen:            make(map[string]uint64),
		extraFlush:          make(map[string]*fallbackFlushState),
		knownExtra:          make(map[string]map[string]struct{}),
		watermarks:          make(map[string]int64),
		lastDigestHash:      make(map[string]string),
		bucketRegions:       make(map[string]string),
	}
}

func (m *DeliveryManager) now() time.Time {
	return m.nowFn().UTC()
}

// SetStore configures the SQLite store used for reading audit events and persisting delivery watermarks.
func (m *DeliveryManager) SetStore(s *db.Store) {
	m.mu.Lock()
	m.store = s
	m.mu.Unlock()
}

func (m *DeliveryManager) getStore() *db.Store {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.store
}

func (m *DeliveryManager) loadWatermarks(ctx context.Context, sid string, ss *deliverySessionState, fb *fallbackFlushState, expectedGen uint64) {
	store := m.getStore()
	if store == nil || sid == "" {
		return
	}
	m.wmPersistMu.Lock()
	defer m.wmPersistMu.Unlock()

	m.mu.Lock()
	if ss != nil {
		if ss.stopped || m.sessions[sid] != ss || m.sessionGen[sid] != expectedGen {
			m.mu.Unlock()
			return
		}
	} else {
		if (fb != nil && fb.cleared) || m.sessionGen[sid] != expectedGen {
			m.mu.Unlock()
			return
		}
	}
	snapKeyGen := make(map[string]uint64)
	sidPrefix := sid + "|"
	for k, g := range m.wmKeyGen {
		if strings.HasPrefix(k, sidPrefix) {
			snapKeyGen[k] = g
		}
	}
	m.mu.Unlock()

	rows, err := store.ReadDB().QueryContext(ctx,
		`SELECT trail_key, last_event_id FROM cloudtrail_delivery_watermarks WHERE session_id = ?`,
		sid,
	)
	if err != nil {
		log.Printf("cloudtrail delivery loadWatermarks %s: query: %v", sid, err)
		return
	}
	defer rows.Close()

	loaded := make(map[string]int64)
	for rows.Next() {
		var tk string
		var id int64
		if err := rows.Scan(&tk, &id); err != nil {
			log.Printf("cloudtrail delivery loadWatermarks %s: scan: %v", sid, err)
			continue
		}
		if tk != "" {
			loaded[sid+"|"+tk] = id
		}
	}
	if err := rows.Err(); err != nil {
		log.Printf("cloudtrail delivery loadWatermarks %s: rows: %v", sid, err)
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if ss != nil {
		if ss.stopped || m.sessions[sid] != ss || m.sessionGen[sid] != expectedGen {
			return
		}
	} else {
		if (fb != nil && fb.cleared) || m.sessionGen[sid] != expectedGen {
			return
		}
	}
	for k, id := range loaded {
		if m.wmKeyGen[k] != snapKeyGen[k] {
			continue
		}
		if id > m.watermarks[k] {
			m.watermarks[k] = id
		}
	}
	m.wmLoaded[sid] = true
}

func (m *DeliveryManager) persistWatermark(sid, tKey string, id int64, expectedGen, expectedKeyGen uint64) {
	store := m.getStore()
	if store == nil || sid == "" || tKey == "" {
		return
	}
	m.wmPersistMu.Lock()
	defer m.wmPersistMu.Unlock()

	fullKey := sid + "|" + tKey
	m.mu.Lock()
	stale := m.sessionGen[sid] != expectedGen || m.wmKeyGen[fullKey] != expectedKeyGen
	m.mu.Unlock()
	if stale {
		return
	}
	if _, err := store.DB().Exec(
		`INSERT INTO cloudtrail_delivery_watermarks (session_id, trail_key, last_event_id, updated_at)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(session_id, trail_key) DO UPDATE SET
		   last_event_id = CASE WHEN excluded.last_event_id > cloudtrail_delivery_watermarks.last_event_id THEN excluded.last_event_id ELSE cloudtrail_delivery_watermarks.last_event_id END,
		   updated_at = excluded.updated_at`,
		sid, tKey, id, m.now().Format(time.RFC3339),
	); err != nil {
		log.Printf("cloudtrail delivery persistWatermark %s %s: exec: %v", sid, tKey, err)
	}
}

func (m *DeliveryManager) deletePersistedWatermarks(sid string, trailKeys []string) {
	store := m.getStore()
	if store == nil || sid == "" || len(trailKeys) == 0 {
		return
	}
	m.wmPersistMu.Lock()
	defer m.wmPersistMu.Unlock()
	for _, tk := range trailKeys {
		if _, err := store.DB().Exec(
			`DELETE FROM cloudtrail_delivery_watermarks WHERE session_id = ? AND trail_key = ?`,
			sid, tk,
		); err != nil {
			log.Printf("cloudtrail delivery deletePersistedWatermarks %s %s: exec: %v", sid, tk, err)
		}
	}
}

// SetBeforeReadHook registers a callback (e.g., AuditWriter.Flush) invoked before reading audit_events in FlushNow.
func (m *DeliveryManager) SetBeforeReadHook(fn func(context.Context) error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.beforeReadHook = fn
}

func (m *DeliveryManager) runBeforeReadHook(ctx context.Context) {
	m.mu.Lock()
	fn := m.beforeReadHook
	m.mu.Unlock()
	if fn != nil {
		if err := fn(ctx); err != nil {
			log.Printf("cloudtrail delivery: before-read hook failed: %v", err)
		}
	}
}

// StartSession starts the periodic S3 log delivery loop for sid. It is idempotent.
func (m *DeliveryManager) StartSession(sid string) {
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
	ss := &deliverySessionState{
		id:            sid,
		ctx:           ctx,
		cancel:        cancel,
		done:          make(chan struct{}),
		knownAcctRegs: make(map[string]struct{}),
	}
	m.sessions[sid] = ss
	ss.wg.Add(1) // tracks loadWatermarks
	m.mu.Unlock()

	m.loadWatermarks(context.Background(), sid, ss, nil, gen)

	m.mu.Lock()
	if ss.stopped || m.sessions[sid] != ss || m.sessionGen[sid] != gen {
		m.mu.Unlock()
		ss.wg.Done()
		return
	}
	ss.wg.Add(1)
	m.mu.Unlock()
	ss.wg.Done()

	go func() {
		defer ss.wg.Done()
		ticker := time.NewTicker(m.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := m.FlushNow(ctx, sid); err != nil && ctx.Err() == nil {
					log.Printf("cloudtrail delivery flush (session=%s): %v", sid, err)
				}
			}
		}
	}()
}

// PauseSession cancels the delivery goroutine for sid and waits for it to exit
// WITHOUT deleting persisted cloudtrail_delivery_watermarks rows or clearing in-memory watermarks.
func (m *DeliveryManager) PauseSession(sid string) {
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

// StopSession cancels the delivery goroutine for sid, clears per-session state,
// and waits until the goroutine exits. Concurrent double-stop calls block until drained.
func (m *DeliveryManager) StopSession(sid string) {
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
	if fb := m.extraFlush[sid]; fb != nil {
		fb.cleared = true
		delete(m.extraFlush, sid)
	}
	delete(m.knownExtra, sid)
	delete(m.wmLoaded, sid)
	sidPrefix := sid + "|"
	for k := range m.watermarks {
		if strings.HasPrefix(k, sidPrefix) {
			delete(m.watermarks, k)
		}
	}
	for k := range m.lastDigestHash {
		if strings.HasPrefix(k, sidPrefix) {
			delete(m.lastDigestHash, k)
		}
	}
	for k := range m.wmKeyGen {
		if strings.HasPrefix(k, sidPrefix) {
			delete(m.wmKeyGen, k)
		}
	}
	for k := range m.bucketRegions {
		if strings.HasPrefix(k, sidPrefix) {
			delete(m.bucketRegions, k)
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
		m.wmPersistMu.Lock()
		if _, err := store.DB().Exec(`DELETE FROM cloudtrail_delivery_watermarks WHERE session_id = ?`, sid); err != nil {
			log.Printf("cloudtrail delivery StopSession %s: delete watermarks: %v", sid, err)
		}
		m.wmPersistMu.Unlock()
	}
}

// HandlePostResponse matches gateway.PostResponseHook. It tracks active (account, region)
// pairs and clears delivery watermarks when CloudTrail trails are deleted.
func (m *DeliveryManager) HandlePostResponse(sessID, acctID, region, service, op string, r *http.Request, reqBody []byte, status int) {
	if sessID == "" || status >= 400 {
		return
	}
	if r != nil && gateway.IsInternalCall(r.Context()) {
		return
	}
	if acctID != "" && region != "" {
		m.recordAcctRegion(sessID, acctID, region)
	}
	if service == "cloudtrail" && op == "DeleteTrail" {
		var req struct {
			Name string `json:"Name"`
		}
		if len(reqBody) > 0 && json.Unmarshal(reqBody, &req) == nil {
			if name := strings.TrimSpace(req.Name); name != "" {
				m.clearTrailWatermark(sessID, acctID, region, name)
			}
		}
	}
}

func (m *DeliveryManager) clearTrailWatermark(sid, acctID, region, nameOrARN string) {
	var deletedKeys []string
	del := func(fullKey string) {
		delete(m.watermarks, fullKey)
		m.wmKeyGen[fullKey]++
		if tk := strings.TrimPrefix(fullKey, sid+"|"); tk != "" {
			deletedKeys = append(deletedKeys, tk)
		}
	}
	m.mu.Lock()
	sidPrefix := sid + "|"
	if strings.HasPrefix(nameOrARN, "arn:aws:cloudtrail:") {
		del(sidPrefix + nameOrARN)
		parts := strings.SplitN(nameOrARN, ":", 6)
		if len(parts) == 6 && strings.HasPrefix(parts[5], "trail/") {
			name := strings.TrimPrefix(parts[5], "trail/")
			del(sidPrefix + parts[4] + "|" + parts[3] + "|" + name)
		}
		m.mu.Unlock()
		m.deletePersistedWatermarks(sid, deletedKeys)
		return
	}
	if acctID != "" && region != "" {
		del(sidPrefix + fmt.Sprintf("arn:aws:cloudtrail:%s:%s:trail/%s", region, acctID, nameOrARN))
		del(sidPrefix + acctID + "|" + region + "|" + nameOrARN)
	}
	trailSuffix := ":trail/" + nameOrARN
	for k := range m.watermarks {
		if !strings.HasPrefix(k, sidPrefix) {
			continue
		}
		rest := strings.TrimPrefix(k, sidPrefix)
		if strings.HasPrefix(rest, "arn:aws:cloudtrail:") {
			parts := strings.SplitN(rest, ":", 6)
			if len(parts) == 6 && strings.HasSuffix(rest, trailSuffix) && (acctID == "" || parts[4] == acctID) {
				del(k)
			}
			continue
		}
		parts := strings.SplitN(rest, "|", 3)
		if len(parts) == 3 && parts[2] == nameOrARN && (acctID == "" || parts[0] == acctID) {
			del(k)
		}
	}
	m.mu.Unlock()
	m.deletePersistedWatermarks(sid, deletedKeys)
}

func (m *DeliveryManager) recordAcctRegion(sid, acct, reg string) {
	if sid == "" || acct == "" || reg == "" {
		return
	}
	key := acct + "|" + reg
	m.mu.Lock()
	defer m.mu.Unlock()
	if ss, ok := m.sessions[sid]; ok && !ss.stopped {
		ss.knownAcctRegs[key] = struct{}{}
		return
	}
	set := m.knownExtra[sid]
	if set == nil {
		set = make(map[string]struct{})
		m.knownExtra[sid] = set
	}
	set[key] = struct{}{}
}

func (m *DeliveryManager) candidateAcctRegions(ctx context.Context, sid string) [][2]string {
	seen := make(map[string]struct{})
	var out [][2]string
	add := func(acct, reg string) {
		acct = strings.TrimSpace(acct)
		reg = strings.TrimSpace(reg)
		if acct == "" || reg == "" {
			return
		}
		k := acct + "|" + reg
		if _, dup := seen[k]; dup {
			return
		}
		seen[k] = struct{}{}
		out = append(out, [2]string{acct, reg})
	}

	var seedRegs []string
	if m.accountRegions != nil {
		seedRegs = m.accountRegions(sid)
	}
	if m.callerProvider != nil {
		if seed := m.callerProvider(sid); seed != nil && seed.AccountID != "" {
			for _, r := range seedRegs {
				add(seed.AccountID, r)
			}
		}
	}

	m.mu.Lock()
	if ss, ok := m.sessions[sid]; ok {
		for k := range ss.knownAcctRegs {
			if acct, reg, ok := strings.Cut(k, "|"); ok {
				add(acct, reg)
			}
		}
	}
	if extra, ok := m.knownExtra[sid]; ok {
		for k := range extra {
			if acct, reg, ok := strings.Cut(k, "|"); ok {
				add(acct, reg)
			}
		}
	}
	m.mu.Unlock()

	if m.store != nil {
		rows, err := m.store.ReadDB().QueryContext(ctx,
			`SELECT DISTINCT account_id, region FROM audit_events WHERE session_id = ? AND account_id != ''`,
			sid,
		)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var acct, reg string
				if rows.Scan(&acct, &reg) == nil {
					if reg != "" {
						add(acct, reg)
					}
					for _, sr := range seedRegs {
						add(acct, sr)
					}
				}
			}
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i][0] != out[j][0] {
			return out[i][0] < out[j][0]
		}
		return out[i][1] < out[j][1]
	})
	return out
}

func (m *DeliveryManager) sessionFlushTarget(sid string) (*deliverySessionState, *fallbackFlushState, *sync.Mutex) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ss, ok := m.sessions[sid]; ok {
		return ss, nil, &ss.flushMu
	}
	fb := m.extraFlush[sid]
	if fb == nil {
		fb = &fallbackFlushState{}
		m.extraFlush[sid] = fb
	}
	return nil, fb, &fb.mu
}

// FlushNow discovers active logging CloudTrail trails for sid and delivers any pending
// audit_events rows as gzipped JSON objects into each trail's S3 bucket.
func (m *DeliveryManager) FlushNow(ctx context.Context, sid string) error {
	if sid == "" || m.getStore() == nil || m.gw == nil || m.callerProvider == nil {
		return nil
	}
	m.runBeforeReadHook(ctx)
	ss, fb, flushMu := m.sessionFlushTarget(sid)
	flushMu.Lock()
	defer flushMu.Unlock()

	if ctx.Err() != nil {
		return ctx.Err()
	}
	m.mu.Lock()
	loaded := m.wmLoaded[sid]
	gen := m.sessionGen[sid]
	m.mu.Unlock()
	if !loaded {
		m.loadWatermarks(ctx, sid, ss, fb, gen)
	}

	pairs := m.candidateAcctRegions(ctx, sid)
	trails, errs := m.discoverTrails(ctx, sid, pairs)

	for _, tr := range trails {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := m.deliverTrail(ctx, ss, fb, sid, tr); err != nil {
			errs = append(errs, fmt.Errorf("trail %s (%s/%s): %w", tr.Name, tr.AccountID, tr.HomeRegion, err))
		}
	}
	if len(errs) > 0 {
		parts := make([]string, len(errs))
		for i, e := range errs {
			parts[i] = e.Error()
		}
		return fmt.Errorf("%s", strings.Join(parts, "; "))
	}
	return nil
}

// HasActiveTrail reports whether acct/reg has at least one active multi-region CloudTrail trail logging.
func (m *DeliveryManager) HasActiveTrail(ctx context.Context, sid, acct, reg string) bool {
	trails, _ := m.discoverTrails(ctx, sid, [][2]string{{acct, reg}})
	for _, t := range trails {
		if t.IsMultiRegionTrail {
			return true
		}
	}
	return len(trails) > 0
}

func (m *DeliveryManager) discoverTrails(ctx context.Context, sid string, pairs [][2]string) ([]trailInfo, []error) {
	seen := make(map[string]struct{})
	var trails []trailInfo
	var errs []error

	for _, pair := range pairs {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		acct, reg := pair[0], pair[1]
		code, body, err := m.callCloudTrail(ctx, sid, acct, reg, "DescribeTrails", map[string]any{
			"includeShadowTrails": false,
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("DescribeTrails(%s/%s): %w", acct, reg, err))
			continue
		}
		if code >= 400 || len(body) == 0 {
			continue
		}
		var resp struct {
			TrailList []struct {
				Name                       string `json:"Name"`
				TrailARN                   string `json:"TrailARN"`
				HomeRegion                 string `json:"HomeRegion"`
				S3BucketName               string `json:"S3BucketName"`
				S3KeyPrefix                string `json:"S3KeyPrefix"`
				IsMultiRegionTrail         bool   `json:"IsMultiRegionTrail"`
				IsOrganizationTrail        bool   `json:"IsOrganizationTrail"`
				CloudWatchLogsLogGroupArn  string `json:"CloudWatchLogsLogGroupArn"`
				IncludeGlobalServiceEvents bool   `json:"IncludeGlobalServiceEvents"`
				LogFileValidationEnabled   bool   `json:"LogFileValidationEnabled"`
			} `json:"trailList"`
		}
		if err := json.Unmarshal(body, &resp); err != nil {
			continue
		}
		for _, t := range resp.TrailList {
			if strings.TrimSpace(t.S3BucketName) == "" {
				continue
			}
			homeReg := strings.TrimSpace(t.HomeRegion)
			if homeReg == "" {
				homeReg = reg
			}
			trailARN := strings.TrimSpace(t.TrailARN)
			if trailARN == "" {
				trailARN = fmt.Sprintf("arn:aws:cloudtrail:%s:%s:trail/%s", homeReg, acct, t.Name)
			}
			key := trailKey(acct, homeReg, trailARN, t.Name)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}

			// Verify trail is actively logging via GetTrailStatus.
			nameArg := trailARN
			if nameArg == "" {
				nameArg = t.Name
			}
			stCode, stBody, stErr := m.callCloudTrail(ctx, sid, acct, homeReg, "GetTrailStatus", map[string]any{
				"Name": nameArg,
			})
			if stErr != nil || stCode >= 400 {
				if stErr != nil {
					errs = append(errs, fmt.Errorf("GetTrailStatus(%s/%s/%s): %w", acct, homeReg, t.Name, stErr))
				}
				continue
			}
			var stResp struct {
				IsLogging bool `json:"IsLogging"`
			}
			if json.Unmarshal(stBody, &stResp) != nil || !stResp.IsLogging {
				continue
			}

			trails = append(trails, trailInfo{
				AccountID:                  acct,
				HomeRegion:                 homeReg,
				Name:                       t.Name,
				TrailARN:                   trailARN,
				S3BucketName:               strings.TrimSpace(t.S3BucketName),
				S3KeyPrefix:                t.S3KeyPrefix,
				IsMultiRegionTrail:         t.IsMultiRegionTrail,
				IsOrganizationTrail:        t.IsOrganizationTrail,
				CloudWatchLogsLogGroupArn:  strings.TrimSpace(t.CloudWatchLogsLogGroupArn),
				IncludeGlobalServiceEvents: t.IncludeGlobalServiceEvents,
				LogFileValidationEnabled:   t.LogFileValidationEnabled,
			})
		}
	}
	return trails, errs
}

func trailKey(acct, homeReg, trailARN, name string) string {
	if trailARN != "" {
		return trailARN
	}
	return acct + "|" + homeReg + "|" + name
}

func (m *DeliveryManager) getWatermark(sid string, tr trailInfo) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.watermarks[sid+"|"+trailKey(tr.AccountID, tr.HomeRegion, tr.TrailARN, tr.Name)]
}

func (m *DeliveryManager) setWatermark(ss *deliverySessionState, fb *fallbackFlushState, sid string, tr trailInfo, id int64) {
	tKey := trailKey(tr.AccountID, tr.HomeRegion, tr.TrailARN, tr.Name)
	k := sid + "|" + tKey
	advanced := false
	var gen, kgen uint64
	m.mu.Lock()
	// Tie watermark updates to the exact session state pointer (never session ID alone).
	if ss != nil {
		if ss.stopped || ss.ctx.Err() != nil || m.sessions[sid] != ss {
			m.mu.Unlock()
			return
		}
	} else if fb != nil && fb.cleared {
		m.mu.Unlock()
		return
	}
	if id > m.watermarks[k] {
		m.watermarks[k] = id
		m.wmKeyGen[k]++
		gen = m.sessionGen[sid]
		kgen = m.wmKeyGen[k]
		advanced = true
	}
	m.mu.Unlock()
	if advanced {
		m.persistWatermark(sid, tKey, id, gen, kgen)
	}
}

func (m *DeliveryManager) deliverTrail(ctx context.Context, ss *deliverySessionState, fb *fallbackFlushState, sid string, tr trailInfo) error {
	for {
		lastID := m.getWatermark(sid, tr)
		filterAcct := tr.AccountID
		if tr.IsOrganizationTrail {
			filterAcct = ""
		}
		events, err := m.queryPendingEvents(ctx, sid, filterAcct, lastID, deliveryBatchLimit)
		if err != nil {
			return err
		}
		if len(events) == 0 {
			return nil
		}

		maxScannedID := events[len(events)-1].ID
		byRegion := make(map[string][]AuditEventRecord)
		for _, ev := range events {
			if !trailCapturesEvent(tr, ev) {
				continue
			}
			evReg := strings.TrimSpace(ev.Region)
			if evReg == "" {
				evReg = tr.HomeRegion
			}
			if evReg == "" {
				evReg = "us-east-1"
			}
			byRegion[evReg] = append(byRegion[evReg], ev)
		}

		if len(byRegion) == 0 {
			// Advance watermark past out-of-scope events without emitting empty objects.
			m.setWatermark(ss, fb, sid, tr, maxScannedID)
			if len(events) < deliveryBatchLimit {
				return nil
			}
			continue
		}

		regions := make([]string, 0, len(byRegion))
		for reg := range byRegion {
			regions = append(regions, reg)
		}
		sort.Strings(regions)

		for _, reg := range regions {
			batch := byRegion[reg]
			if err := m.deliverRegionBatch(ctx, sid, tr, reg, batch); err != nil {
				// Fail closed without advancing watermark so delivery retries once fixed.
				return err
			}
		}

		m.setWatermark(ss, fb, sid, tr, maxScannedID)
		if len(events) < deliveryBatchLimit {
			return nil
		}
	}
}

func (m *DeliveryManager) queryPendingEvents(ctx context.Context, sid, acct string, afterID int64, limit int) ([]AuditEventRecord, error) {
	query := `SELECT id, session_id, account_id, region, service, action, principal_arn, source_ip, source_vpce, allowed, error_code, resource_arns, timestamp
		 FROM audit_events
		 WHERE session_id = ? AND account_id = ? AND id > ?
		 ORDER BY id ASC
		 LIMIT ?`
	args := []any{sid, acct, afterID, limit}
	if acct == "" {
		query = `SELECT id, session_id, account_id, region, service, action, principal_arn, source_ip, source_vpce, allowed, error_code, resource_arns, timestamp
		 FROM audit_events
		 WHERE session_id = ? AND id > ?
		 ORDER BY id ASC
		 LIMIT ?`
		args = []any{sid, afterID, limit}
	}
	rows, err := m.store.ReadDB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]AuditEventRecord, 0)
	for rows.Next() {
		var r AuditEventRecord
		var allowed int
		var rawARNs string
		if err := rows.Scan(
			&r.ID, &r.SessionID, &r.AccountID, &r.Region, &r.Service,
			&r.Action, &r.PrincipalARN, &r.SourceIP, &r.SourceVpce,
			&allowed, &r.ErrorCode, &rawARNs, &r.Timestamp,
		); err != nil {
			return nil, err
		}
		r.Allowed = allowed != 0
		r.ResourceARNs = parseResourceARNs(rawARNs)
		out = append(out, r)
	}
	return out, rows.Err()
}

func isGlobalEvent(service, region string) bool {
	switch strings.ToLower(strings.TrimSpace(service)) {
	case "iam", "sts", "organizations", "route53", "cloudfront", "support", "controltower":
		return true
	case "wafv2":
		r := strings.ToLower(strings.TrimSpace(region))
		return r == "" || r == "us-east-1"
	default:
		return false
	}
}

func trailCapturesEvent(tr trailInfo, ev AuditEventRecord) bool {
	if isGlobalEvent(ev.Service, ev.Region) {
		return tr.IncludeGlobalServiceEvents
	}
	if tr.IsMultiRegionTrail {
		return true
	}
	evReg := strings.TrimSpace(ev.Region)
	if evReg == "" {
		return true
	}
	return strings.EqualFold(evReg, tr.HomeRegion)
}

func (m *DeliveryManager) deliverRegionBatch(ctx context.Context, sid string, tr trailInfo, evReg string, batch []AuditEventRecord) error {
	if m.s3PutPolicyEval == nil {
		return fmt.Errorf("s3 bucket policy evaluator not configured (failing closed)")
	}

	latestTS := m.now()
	if len(batch) > 0 {
		if parsed, err := time.Parse(time.RFC3339, batch[len(batch)-1].Timestamp); err == nil {
			latestTS = parsed.UTC()
		}
	}
	firstID := batch[0].ID
	lastID := batch[len(batch)-1].ID
	key, err := buildLogObjectKey(tr.S3KeyPrefix, tr.AccountID, evReg, latestTS, tr.TrailARN, firstID, lastID)
	if err != nil {
		return err
	}

	allowed, ownerAcct, reason := m.s3PutPolicyEval(ctx, sid, tr.AccountID, tr.S3BucketName, key, tr.TrailARN)
	if !allowed {
		return fmt.Errorf("bucket policy denied cloudtrail.amazonaws.com s3:PutObject on s3://%s/%s: %s", tr.S3BucketName, key, reason)
	}

	gzBytes, err := buildGzippedLogPayload(tr.HomeRegion, batch)
	if err != nil {
		return err
	}

	writeAcct := strings.TrimSpace(ownerAcct)
	if writeAcct == "" {
		writeAcct = tr.AccountID
	}
	bucketReg := m.resolveBucketRegion(ctx, sid, writeAcct, tr.S3BucketName, tr.HomeRegion)
	putPath := "/" + url.PathEscape(tr.S3BucketName) + "/" + escapeS3Key(key)
	putCtx := gateway.WithTrustedServiceWrite(gateway.WithInternalCall(ctx))
	code, respBody, err := m.callGateway(putCtx, sid, writeAcct, bucketReg, "s3", http.MethodPut, putPath, map[string]string{
		"Content-Type":     "application/gzip",
		"Content-Encoding": "gzip",
		"x-amz-acl":        "bucket-owner-full-control",
	}, gzBytes)
	if err != nil {
		return err
	}
	if code >= 400 {
		return fmt.Errorf("s3 PutObject s3://%s/%s returned HTTP %d: %s", tr.S3BucketName, key, code, strings.TrimSpace(string(respBody)))
	}
	if tr.LogFileValidationEnabled {
		tk := sid + "|" + trailKey(tr.AccountID, tr.HomeRegion, tr.TrailARN, tr.Name)
		m.mu.Lock()
		prevHash := m.lastDigestHash[tk]
		m.mu.Unlock()
		digestJSON, newHash := observability.BuildCloudTrailDigest(tr.AccountID, evReg, tr.S3BucketName, key, gzBytes, prevHash)
		var dBuf bytes.Buffer
		dz := gzip.NewWriter(&dBuf)
		_, _ = dz.Write(digestJSON)
		_ = dz.Close()
		normPrefix, _ := normalizeKeyPrefix(tr.S3KeyPrefix)
		ts := latestTS.UTC()
		dKey := fmt.Sprintf("%sAWSLogs/%s/CloudTrail-Digest/%s/%04d/%02d/%02d/%s_CloudTrail-Digest_%s_%s_%s.json.gz",
			normPrefix, tr.AccountID, evReg, ts.Year(), ts.Month(), ts.Day(), tr.AccountID, evReg, tr.Name, ts.Format("20060102T1504Z"))
		dPath := "/" + url.PathEscape(tr.S3BucketName) + "/" + escapeS3Key(dKey)
		dc, _, derr := m.callGateway(putCtx, sid, writeAcct, bucketReg, "s3", http.MethodPut, dPath, map[string]string{
			"Content-Type":     "application/gzip",
			"Content-Encoding": "gzip",
			"x-amz-acl":        "bucket-owner-full-control",
		}, dBuf.Bytes())
		if derr == nil && dc < 400 {
			m.mu.Lock()
			m.lastDigestHash[tk] = newHash
			m.mu.Unlock()
		}
	}
	// Best-effort forward delivered batch to CloudWatch Logs if configured on the trail.
	if tr.CloudWatchLogsLogGroupArn != "" {
		logGroup := tr.CloudWatchLogsLogGroupArn
		if idx := strings.Index(logGroup, ":log-group:"); idx >= 0 {
			logGroup = strings.TrimSuffix(logGroup[idx+len(":log-group:"):], ":*")
		}
		if logGroup != "" {
			cwEvents := make([]map[string]any, 0, len(batch))
			tsMs := latestTS.UTC().UnixMilli()
			for _, ev := range batch {
				rec, _ := json.Marshal(ev)
				cwEvents = append(cwEvents, map[string]any{"timestamp": tsMs, "message": string(rec)})
			}
			cwBody, _ := json.Marshal(map[string]any{
				"logGroupName":  logGroup,
				"logStreamName": fmt.Sprintf("%s_CloudTrail_%s", tr.AccountID, evReg),
				"logEvents":     cwEvents,
			})
			_, _, _ = m.callGateway(putCtx, sid, tr.AccountID, tr.HomeRegion, "logs", http.MethodPost, "/", map[string]string{
				"Content-Type": "application/x-amz-json-1.1",
				"X-Amz-Target": "Logs_20140328.PutLogEvents",
			}, cwBody)
		}
	}
	return nil
}

func (m *DeliveryManager) resolveBucketRegion(ctx context.Context, sid, ownerAcct, bucket, fallbackRegion string) string {
	fallback := strings.TrimSpace(fallbackRegion)
	if fallback == "" {
		fallback = "us-east-1"
	}
	if sid == "" || bucket == "" {
		return fallback
	}
	cacheKey := sid + "|" + ownerAcct + "|" + bucket
	m.mu.Lock()
	if cached, ok := m.bucketRegions[cacheKey]; ok && cached != "" {
		m.mu.Unlock()
		return cached
	}
	m.mu.Unlock()

	locPath := "/" + url.PathEscape(bucket) + "?location"
	locCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	code, body, err := m.callGateway(locCtx, sid, ownerAcct, fallback, "s3", http.MethodGet, locPath, nil, nil)
	if err != nil || code < 200 || code >= 300 || len(body) == 0 {
		return fallback
	}
	var locResp struct {
		Location string `xml:",chardata"`
	}
	if err := xml.Unmarshal(body, &locResp); err != nil {
		return fallback
	}
	reg := strings.TrimSpace(locResp.Location)
	switch reg {
	case "":
		reg = "us-east-1"
	case "EU":
		reg = "eu-west-1"
	}
	m.mu.Lock()
	m.bucketRegions[cacheKey] = reg
	m.mu.Unlock()
	return reg
}

func normalizeKeyPrefix(prefix string) (string, error) {
	for _, r := range prefix {
		if r == '\\' || r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("invalid character in S3 key prefix %q", prefix)
		}
	}
	p := strings.TrimSpace(prefix)
	if p == "" {
		return "", nil
	}
	parts := strings.Split(p, "/")
	clean := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" {
			continue
		}
		if seg == "." || seg == ".." {
			return "", fmt.Errorf("invalid path segment %q in S3 key prefix %q", seg, prefix)
		}
		clean = append(clean, seg)
	}
	if len(clean) == 0 {
		return "", nil
	}
	return strings.Join(clean, "/") + "/", nil
}

func buildLogObjectKey(prefix, acct, reg string, ts time.Time, trailARN string, firstID, lastID int64) (string, error) {
	normPrefix, err := normalizeKeyPrefix(prefix)
	if err != nil {
		return "", err
	}
	ts = ts.UTC()
	h := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%d", trailARN, reg, firstID, lastID)))
	shortID := hex.EncodeToString(h[:8])
	return fmt.Sprintf(
		"%sAWSLogs/%s/CloudTrail/%s/%04d/%02d/%02d/%s_CloudTrail_%s_%s_%s.json.gz",
		normPrefix,
		acct,
		reg,
		ts.Year(), ts.Month(), ts.Day(),
		acct,
		reg,
		ts.Format("20060102T1504Z"),
		shortID,
	), nil
}

func escapeS3Key(key string) string {
	segs := strings.Split(strings.TrimPrefix(key, "/"), "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

func buildGzippedLogPayload(fallbackRegion string, events []AuditEventRecord) ([]byte, error) {
	records := make([]map[string]any, 0, len(events))
	for _, ev := range events {
		ts, err := time.Parse(time.RFC3339, ev.Timestamp)
		if err != nil {
			ts = time.Now().UTC()
		}
		eventName := ev.Action
		if _, after, ok := strings.Cut(ev.Action, ":"); ok {
			eventName = after
		}
		evReg := strings.TrimSpace(ev.Region)
		if evReg == "" {
			evReg = fallbackRegion
		}
		resEntries := make([]map[string]any, 0, len(ev.ResourceARNs))
		for _, rawARN := range ev.ResourceARNs {
			inferred, ok := InferResource(rawARN)
			if !ok {
				continue
			}
			resAcct := ev.AccountID
			if parts := strings.SplitN(strings.TrimSpace(rawARN), ":", 6); len(parts) >= 5 && parts[0] == "arn" && parts[4] != "" {
				resAcct = parts[4]
			}
			resEntries = append(resEntries, map[string]any{
				"ARN":       rawARN,
				"accountId": resAcct,
				"type":      inferred.ResourceType,
			})
		}
		rec := map[string]any{
			"eventVersion":       "1.09",
			"userIdentity":       buildUserIdentity(ev.PrincipalARN, ev.AccountID),
			"eventTime":          ts.UTC().Format(time.RFC3339),
			"eventSource":        ev.Service + ".amazonaws.com",
			"eventName":          eventName,
			"awsRegion":          evReg,
			"sourceIPAddress":    ev.SourceIP,
			"recipientAccountId": ev.AccountID,
			"requestParameters":  nil,
			"responseElements": map[string]any{
				"allowed": ev.Allowed,
			},
			"eventID":   fmt.Sprintf("evt-%d", ev.ID),
			"eventType": "AwsApiCall",
		}
		if len(resEntries) > 0 {
			rec["resources"] = resEntries
		}
		if ev.ErrorCode != "" {
			rec["errorCode"] = ev.ErrorCode
		}
		if ev.SourceVpce != "" {
			rec["vpcEndpointId"] = ev.SourceVpce
		}
		records = append(records, rec)
	}

	rawJSON, err := json.Marshal(map[string]any{"Records": records})
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write(rawJSON); err != nil {
		_ = gw.Close()
		return nil, err
	}
	if err := gw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func buildUserIdentity(principalARN, acctID string) map[string]any {
	id := map[string]any{
		"arn":       principalARN,
		"accountId": acctID,
	}
	switch {
	case strings.HasSuffix(principalARN, ":root"):
		id["type"] = "Root"
		id["principalId"] = acctID
	case strings.Contains(principalARN, ":user/"):
		id["type"] = "IAMUser"
		if idx := strings.LastIndex(principalARN, "/"); idx >= 0 && idx+1 < len(principalARN) {
			id["userName"] = principalARN[idx+1:]
		}
	case strings.Contains(principalARN, ":assumed-role/"):
		id["type"] = "AssumedRole"
	case strings.Contains(principalARN, ":role/"):
		id["type"] = "Role"
	default:
		id["type"] = "AWSAccount"
	}
	return id
}

func (m *DeliveryManager) callCloudTrail(ctx context.Context, sid, acct, reg, op string, payload any) (int, []byte, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, err
	}
	return m.callGateway(ctx, sid, acct, reg, "cloudtrail", http.MethodPost, "/", map[string]string{
		"Content-Type": "application/x-amz-json-1.1",
		"X-Amz-Target": "CloudTrail_20131101." + op,
	}, raw)
}

// callGateway dispatches an internal SigV4-signed request tagged with WithInternalCall.
// For member accounts (acct != seedCaller.AccountID), it strictly requires AssumeAccountCaller
// and fails closed rather than falling back to the seed account.
func (m *DeliveryManager) callGateway(ctx context.Context, sid, acct, reg, service, method, path string, headers map[string]string, body []byte) (int, []byte, error) {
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
