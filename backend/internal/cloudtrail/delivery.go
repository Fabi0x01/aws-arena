package cloudtrail

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	IncludeGlobalServiceEvents bool
}

type deliverySessionState struct {
	id       string
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	stopped  bool
	done     chan struct{}
	stopOnce sync.Once
	// knownAcctRegs tracks (acct|region) pairs observed for this session.
	knownAcctRegs map[string]struct{}
	// dirty trails trigger immediate rediscovery on the next flush.
	dirty bool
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

	mu         sync.Mutex
	sessions   map[string]*deliverySessionState
	stopping   map[string]*deliverySessionState
	knownExtra map[string]map[string]struct{} // sid -> set of acct|region (for sessions flushed without StartSession)
	watermarks map[string]int64               // sid|trailKey -> last delivered audit_events.id
	flushMu    sync.Mutex                     // serializes deliveries to avoid duplicate uploads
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
		knownExtra:          make(map[string]map[string]struct{}),
		watermarks:          make(map[string]int64),
	}
}

func (m *DeliveryManager) now() time.Time {
	return m.nowFn().UTC()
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
	ctx, cancel := context.WithCancel(context.Background())
	ss := &deliverySessionState{
		id:            sid,
		ctx:           ctx,
		cancel:        cancel,
		done:          make(chan struct{}),
		knownAcctRegs: make(map[string]struct{}),
		dirty:         true,
	}
	m.sessions[sid] = ss
	ss.wg.Add(1)
	m.mu.Unlock()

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

// StopSession cancels the delivery goroutine for sid, clears per-session state,
// and waits until the goroutine exits. Concurrent double-stop calls block until drained.
func (m *DeliveryManager) StopSession(sid string) {
	if sid == "" {
		return
	}
	m.mu.Lock()
	ss := m.sessions[sid]
	if ss != nil {
		ss.stopped = true
		ss.cancel()
		delete(m.sessions, sid)
		m.stopping[sid] = ss
	} else {
		ss = m.stopping[sid]
	}
	delete(m.knownExtra, sid)
	wmPrefix := sid + "|"
	for k := range m.watermarks {
		if strings.HasPrefix(k, wmPrefix) {
			delete(m.watermarks, k)
		}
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

// HandlePostResponse matches gateway.PostResponseHook. It tracks active (account, region)
// pairs and marks trail state dirty when CloudTrail trail mutations succeed.
func (m *DeliveryManager) HandlePostResponse(sessID, acctID, region, service, op string, r *http.Request, _ []byte, status int) {
	if sessID == "" || status >= 400 {
		return
	}
	if r != nil && gateway.IsInternalCall(r.Context()) {
		return
	}
	if acctID != "" && region != "" {
		m.recordAcctRegion(sessID, acctID, region)
	}
	if service == "cloudtrail" {
		switch op {
		case "CreateTrail", "UpdateTrail", "DeleteTrail", "StartLogging", "StopLogging":
			m.mu.Lock()
			if ss, ok := m.sessions[sessID]; ok && !ss.stopped {
				ss.dirty = true
			}
			m.mu.Unlock()
		}
	}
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
		rows, err := m.store.DB().QueryContext(ctx,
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

// FlushNow discovers active logging CloudTrail trails for sid and delivers any pending
// audit_events rows as gzipped JSON objects into each trail's S3 bucket.
func (m *DeliveryManager) FlushNow(ctx context.Context, sid string) error {
	if sid == "" || m.store == nil || m.gw == nil || m.callerProvider == nil {
		return nil
	}
	m.flushMu.Lock()
	defer m.flushMu.Unlock()

	if ctx.Err() != nil {
		return ctx.Err()
	}

	m.mu.Lock()
	if ss, ok := m.sessions[sid]; ok {
		ss.dirty = false
	}
	m.mu.Unlock()

	pairs := m.candidateAcctRegions(ctx, sid)
	trails, errs := m.discoverTrails(ctx, sid, pairs)

	for _, tr := range trails {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := m.deliverTrail(ctx, sid, tr); err != nil {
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
				IncludeGlobalServiceEvents bool   `json:"IncludeGlobalServiceEvents"`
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
				IncludeGlobalServiceEvents: t.IncludeGlobalServiceEvents,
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

func (m *DeliveryManager) setWatermark(sid string, tr trailInfo, id int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	// Guard against writing a watermark for a stopped session if StopSession raced with FlushNow.
	if _, wasStopped := m.stopping[sid]; wasStopped {
		return
	}
	k := sid + "|" + trailKey(tr.AccountID, tr.HomeRegion, tr.TrailARN, tr.Name)
	if id > m.watermarks[k] {
		m.watermarks[k] = id
	}
}

func (m *DeliveryManager) deliverTrail(ctx context.Context, sid string, tr trailInfo) error {
	for {
		lastID := m.getWatermark(sid, tr)
		events, err := m.queryPendingEvents(ctx, sid, tr.AccountID, lastID, deliveryBatchLimit)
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
			m.setWatermark(sid, tr, maxScannedID)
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

		m.setWatermark(sid, tr, maxScannedID)
		if len(events) < deliveryBatchLimit {
			return nil
		}
	}
}

func (m *DeliveryManager) queryPendingEvents(ctx context.Context, sid, acct string, afterID int64, limit int) ([]AuditEventRecord, error) {
	rows, err := m.store.DB().QueryContext(ctx,
		`SELECT id, session_id, account_id, region, service, action, principal_arn, source_ip, source_vpce, allowed, error_code, resource_arns, timestamp
		 FROM audit_events
		 WHERE session_id = ? AND account_id = ? AND id > ?
		 ORDER BY id ASC
		 LIMIT ?`,
		sid, acct, afterID, limit,
	)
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
	case "iam", "sts", "organizations", "route53", "cloudfront", "support":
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
	key := buildLogObjectKey(tr.S3KeyPrefix, tr.AccountID, evReg, latestTS, tr.TrailARN, firstID, lastID)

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
	putPath := "/" + url.PathEscape(tr.S3BucketName) + "/" + escapeS3Key(key)
	code, respBody, err := m.callGateway(ctx, sid, writeAcct, tr.HomeRegion, "s3", http.MethodPut, putPath, map[string]string{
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
	return nil
}

func normalizeKeyPrefix(prefix string) string {
	p := strings.TrimSpace(prefix)
	if p == "" {
		return ""
	}
	parts := strings.Split(p, "/")
	clean := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg != "" {
			clean = append(clean, seg)
		}
	}
	if len(clean) == 0 {
		return ""
	}
	return strings.Join(clean, "/") + "/"
}

func buildLogObjectKey(prefix, acct, reg string, ts time.Time, trailARN string, firstID, lastID int64) string {
	ts = ts.UTC()
	h := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%d", trailARN, reg, firstID, lastID)))
	shortID := hex.EncodeToString(h[:8])
	normPrefix := normalizeKeyPrefix(prefix)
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
	)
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
			resEntries = append(resEntries, map[string]any{
				"ARN":       rawARN,
				"accountId": ev.AccountID,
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
	gateway.SignRequestV4(req, body, caller.AccessKeyID, caller.SecretAccessKey, reg, service, m.now())
	rr := httptest.NewRecorder()
	m.gw.ServeHTTP(rr, req)
	return rr.Code, rr.Body.Bytes(), nil
}
