package bridge

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/ecs"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
)

type ebEcsParameters struct {
	TaskDefinitionArn    string                   `json:"TaskDefinitionArn"`
	LaunchType           string                   `json:"LaunchType"`
	TaskCount            int                      `json:"TaskCount"`
	Group                string                   `json:"Group"`
	NetworkConfiguration ecs.NetworkConfiguration `json:"NetworkConfiguration"`
}

type ebInputTransformer struct {
	InputPathsMap map[string]string `json:"InputPathsMap,omitempty"`
	InputTemplate string            `json:"InputTemplate,omitempty"`
}

type ebRetryPolicy struct {
	MaximumRetryAttempts     int `json:"MaximumRetryAttempts,omitempty"`
	MaximumEventAgeInSeconds int `json:"MaximumEventAgeInSeconds,omitempty"`
}

type ebDeadLetterConfig struct {
	ARN string `json:"Arn,omitempty"`
}

type ebSqsParameters struct {
	MessageGroupId string `json:"MessageGroupId,omitempty"`
}

type ebKinesisParameters struct {
	PartitionKeyPath string `json:"PartitionKeyPath,omitempty"`
}

type ebTarget struct {
	ID                string               `json:"Id"`
	ARN               string               `json:"Arn"`
	Input             string               `json:"Input"`
	InputPath         string               `json:"InputPath,omitempty"`
	InputTransformer  *ebInputTransformer  `json:"InputTransformer,omitempty"`
	RetryPolicy       *ebRetryPolicy       `json:"RetryPolicy,omitempty"`
	DeadLetterConfig  *ebDeadLetterConfig  `json:"DeadLetterConfig,omitempty"`
	SqsParameters     *ebSqsParameters     `json:"SqsParameters,omitempty"`
	KinesisParameters *ebKinesisParameters `json:"KinesisParameters,omitempty"`
	RoleARN           string               `json:"RoleArn"`
	EcsParameters     *ebEcsParameters     `json:"EcsParameters"`
}

type ebRule struct {
	Name               string
	EventBusName       string
	ARN                string
	AccountID          string
	Region             string
	EventPattern       string
	ScheduleExpression string
	State              string // ENABLED | DISABLED
	Targets            map[string]ebTarget
	lastFired          time.Time
}

type ebSchedule struct {
	Name                       string
	GroupName                  string
	ARN                        string
	AccountID                  string
	Region                     string
	ScheduleExpression         string
	ScheduleExpressionTimezone string
	State                      string // ENABLED | DISABLED
	Target                     ebTarget
	lastFired                  time.Time
	firedOnce                  bool
}

type persistedEBRule struct {
	Name               string              `json:"name"`
	EventBusName       string              `json:"event_bus_name"`
	ARN                string              `json:"arn"`
	AccountID          string              `json:"account_id"`
	Region             string              `json:"region"`
	EventPattern       string              `json:"event_pattern,omitempty"`
	ScheduleExpression string              `json:"schedule_expression,omitempty"`
	State              string              `json:"state"`
	Targets            map[string]ebTarget `json:"targets,omitempty"`
	LastFired          string              `json:"last_fired,omitempty"`
}

type persistedEBSchedule struct {
	Name                       string   `json:"name"`
	GroupName                  string   `json:"group_name"`
	ARN                        string   `json:"arn"`
	AccountID                  string   `json:"account_id"`
	Region                     string   `json:"region"`
	ScheduleExpression         string   `json:"schedule_expression"`
	ScheduleExpressionTimezone string   `json:"schedule_expression_timezone,omitempty"`
	State                      string   `json:"state"`
	Target                     ebTarget `json:"target"`
	LastFired                  string   `json:"last_fired,omitempty"`
	FiredOnce                  bool     `json:"fired_once,omitempty"`
}

func cloneEBRule(r *ebRule) persistedEBRule {
	targets := make(map[string]ebTarget, len(r.Targets))
	for k, v := range r.Targets {
		targets[k] = v
	}
	var lf string
	if !r.lastFired.IsZero() {
		lf = r.lastFired.UTC().Format(time.RFC3339Nano)
	}
	return persistedEBRule{
		Name:               r.Name,
		EventBusName:       r.EventBusName,
		ARN:                r.ARN,
		AccountID:          r.AccountID,
		Region:             r.Region,
		EventPattern:       r.EventPattern,
		ScheduleExpression: r.ScheduleExpression,
		State:              r.State,
		Targets:            targets,
		LastFired:          lf,
	}
}

func cloneEBSchedule(s *ebSchedule) persistedEBSchedule {
	var lf string
	if !s.lastFired.IsZero() {
		lf = s.lastFired.UTC().Format(time.RFC3339Nano)
	}
	return persistedEBSchedule{
		Name:                       s.Name,
		GroupName:                  s.GroupName,
		ARN:                        s.ARN,
		AccountID:                  s.AccountID,
		Region:                     s.Region,
		ScheduleExpression:         s.ScheduleExpression,
		ScheduleExpressionTimezone: s.ScheduleExpressionTimezone,
		State:                      s.State,
		Target:                     s.Target,
		LastFired:                  lf,
		FiredOnce:                  s.FiredOnceOrFalse(),
	}
}

func (s *ebSchedule) FiredOnceOrFalse() bool {
	if s == nil {
		return false
	}
	return s.firedOnce
}

func (m *Manager) persistBridgeState(sid string, expectedGen, expectedKeyGen uint64, kind, key string, val any) {
	store := m.getStore()
	if store == nil || sid == "" {
		return
	}
	raw, err := json.Marshal(val)
	if err != nil {
		log.Printf("bridge persist %s %s/%s: marshal: %v", sid, kind, key, err)
		return
	}
	pmu := m.persistLock(sid)
	pmu.Lock()
	defer pmu.Unlock()

	m.mu.Lock()
	stale := m.sessionGen[sid] != expectedGen || m.keyGen[kind+"|"+key] != expectedKeyGen
	m.mu.Unlock()
	if stale {
		return
	}
	if _, err := store.DB().Exec(
		`INSERT INTO bridge_state (session_id, kind, key, data_json, updated_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(session_id, kind, key) DO UPDATE SET data_json=excluded.data_json, updated_at=excluded.updated_at`,
		sid, kind, key, string(raw), m.now().Format(time.RFC3339),
	); err != nil {
		log.Printf("bridge persist %s %s/%s: exec: %v", sid, kind, key, err)
	}
}

func (m *Manager) deleteBridgeState(sid string, expectedGen, expectedKeyGen uint64, kind, key string) {
	store := m.getStore()
	if store == nil || sid == "" {
		return
	}
	pmu := m.persistLock(sid)
	pmu.Lock()
	defer pmu.Unlock()

	m.mu.Lock()
	stale := m.sessionGen[sid] != expectedGen || m.keyGen[kind+"|"+key] != expectedKeyGen
	m.mu.Unlock()
	if stale {
		return
	}
	if _, err := store.DB().Exec(`DELETE FROM bridge_state WHERE session_id = ? AND kind = ? AND key = ?`, sid, kind, key); err != nil {
		log.Printf("bridge delete %s %s/%s: exec: %v", sid, kind, key, err)
	}
}

func (m *Manager) loadSessionState(sid string, ss *sessionState, expectedGen uint64) {
	store := m.getStore()
	if store == nil || sid == "" {
		return
	}
	pmu := m.persistLock(sid)
	pmu.Lock()
	defer pmu.Unlock()

	m.mu.Lock()
	if ss.stopped || m.sessions[sid] != ss || m.sessionGen[sid] != expectedGen {
		m.mu.Unlock()
		return
	}
	snapKeyGen := make(map[string]uint64)
	prefix := sid + "|"
	for kk, g := range m.keyGen {
		if strings.HasPrefix(kk, "eb_rule|"+prefix) || strings.HasPrefix(kk, "eb_schedule|"+prefix) || strings.HasPrefix(kk, "sns_sub|"+prefix) {
			snapKeyGen[kk] = g
		}
	}
	m.mu.Unlock()

	rows, err := store.ReadDB().Query(
		`SELECT kind, key, data_json FROM bridge_state WHERE session_id = ?`,
		sid,
	)
	if err != nil {
		log.Printf("bridge loadSessionState %s: query: %v", sid, err)
		return
	}
	defer rows.Close()

	rules := make(map[string]*ebRule)
	scheds := make(map[string]*ebSchedule)
	snsSubs := make(map[string]*snsSubEntry)
	for rows.Next() {
		var kind, key, raw string
		if err := rows.Scan(&kind, &key, &raw); err != nil {
			log.Printf("bridge loadSessionState %s: scan: %v", sid, err)
			continue
		}
		switch kind {
		case "eb_rule":
			var p persistedEBRule
			if err := json.Unmarshal([]byte(raw), &p); err != nil {
				log.Printf("bridge loadSessionState %s: unmarshal eb_rule %s: %v", sid, key, err)
				continue
			}
			targets := p.Targets
			if targets == nil {
				targets = make(map[string]ebTarget)
			}
			var lf time.Time
			if p.LastFired != "" {
				if t, err := time.Parse(time.RFC3339Nano, p.LastFired); err == nil {
					lf = t.UTC()
				}
			}
			rules[key] = &ebRule{
				Name:               p.Name,
				EventBusName:       p.EventBusName,
				ARN:                p.ARN,
				AccountID:          p.AccountID,
				Region:             p.Region,
				EventPattern:       p.EventPattern,
				ScheduleExpression: p.ScheduleExpression,
				State:              p.State,
				Targets:            targets,
				lastFired:          lf,
			}
		case "eb_schedule":
			var p persistedEBSchedule
			if err := json.Unmarshal([]byte(raw), &p); err != nil {
				log.Printf("bridge loadSessionState %s: unmarshal eb_schedule %s: %v", sid, key, err)
				continue
			}
			var lf time.Time
			if p.LastFired != "" {
				if t, err := time.Parse(time.RFC3339Nano, p.LastFired); err == nil {
					lf = t.UTC()
				}
			}
			scheds[key] = &ebSchedule{
				Name:                       p.Name,
				GroupName:                  p.GroupName,
				ARN:                        p.ARN,
				AccountID:                  p.AccountID,
				Region:                     p.Region,
				ScheduleExpression:         p.ScheduleExpression,
				ScheduleExpressionTimezone: p.ScheduleExpressionTimezone,
				State:                      p.State,
				Target:                     p.Target,
				lastFired:                  lf,
				firedOnce:                  p.FiredOnce,
			}
		case "sns_sub":
			var p snsSubEntry
			if err := json.Unmarshal([]byte(raw), &p); err != nil {
				log.Printf("bridge loadSessionState %s: unmarshal sns_sub %s: %v", sid, key, err)
				continue
			}
			if p.Subs == nil {
				p.Subs = make(map[string]*snsSubscription)
			}
			snsSubs[key] = &p
		}
	}
	if err := rows.Err(); err != nil {
		log.Printf("bridge loadSessionState %s: rows: %v", sid, err)
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if ss.stopped || m.sessions[sid] != ss || m.sessionGen[sid] != expectedGen {
		return
	}
	for k, r := range rules {
		if m.keyGen["eb_rule|"+k] != snapKeyGen["eb_rule|"+k] {
			continue
		}
		if _, exists := m.ebRules[k]; !exists {
			m.ebRules[k] = r
		}
	}
	for k, s := range scheds {
		if m.keyGen["eb_schedule|"+k] != snapKeyGen["eb_schedule|"+k] {
			continue
		}
		if _, exists := m.ebSchedules[k]; !exists {
			m.ebSchedules[k] = s
		}
	}
	for k, e := range snsSubs {
		if m.keyGen["sns_sub|"+k] != snapKeyGen["sns_sub|"+k] {
			continue
		}
		if _, exists := m.snsSubs[k]; !exists {
			m.snsSubs[k] = e
		}
	}
}

func ebRuleKey(sid, acct, reg, bus, name string) string {
	if bus == "" {
		bus = "default"
	}
	return sid + "|" + acct + "|" + reg + "|" + bus + "|" + name
}

func ebScheduleKey(sid, acct, reg, group, name string) string {
	if group == "" {
		group = "default"
	}
	return sid + "|" + acct + "|" + reg + "|" + group + "|" + name
}

func newEventID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func normalizeBusName(bus string) string {
	bus = strings.TrimSpace(bus)
	if bus == "" {
		return "default"
	}
	if strings.HasPrefix(bus, "arn:") {
		if idx := strings.Index(bus, ":event-bus/"); idx >= 0 {
			return bus[idx+len(":event-bus/"):]
		}
	}
	return bus
}

func buildRuleARN(reg, acct, bus, name string) string {
	if bus == "" || bus == "default" {
		return fmt.Sprintf("arn:aws:events:%s:%s:rule/%s", reg, acct, name)
	}
	return fmt.Sprintf("arn:aws:events:%s:%s:rule/%s/%s", reg, acct, bus, name)
}

func (m *Manager) handleEventBridgePostResponse(ev gateway.PostResponseEvent) {
	if ev.Status >= 400 {
		return
	}
	sid, acct, reg := ev.SessionID, ev.AccountID, ev.Region

	switch ev.Operation {
	case "PutRule":
		var req struct {
			Name               string `json:"Name"`
			EventBusName       string `json:"EventBusName"`
			EventPattern       string `json:"EventPattern"`
			ScheduleExpression string `json:"ScheduleExpression"`
			State              string `json:"State"`
		}
		if json.Unmarshal(ev.ReqBody, &req) != nil || req.Name == "" {
			return
		}
		bus := normalizeBusName(req.EventBusName)
		ruleARN := buildRuleARN(reg, acct, bus, req.Name)
		if len(ev.RespBody) > 0 {
			var resp struct {
				RuleArn string `json:"RuleArn"`
			}
			if json.Unmarshal(ev.RespBody, &resp) == nil && resp.RuleArn != "" {
				ruleARN = resp.RuleArn
			}
		}
		state := strings.ToUpper(strings.TrimSpace(req.State))
		if state == "" {
			state = "ENABLED"
		}
		key := ebRuleKey(sid, acct, reg, bus, req.Name)
		m.mu.Lock()
		existing := m.ebRules[key]
		targets := make(map[string]ebTarget)
		var lastFired time.Time
		if existing != nil {
			targets = existing.Targets
			lastFired = existing.lastFired
		}
		rule := &ebRule{
			Name:               req.Name,
			EventBusName:       bus,
			ARN:                ruleARN,
			AccountID:          acct,
			Region:             reg,
			EventPattern:       req.EventPattern,
			ScheduleExpression: req.ScheduleExpression,
			State:              state,
			Targets:            targets,
			lastFired:          lastFired,
		}
		m.ebRules[key] = rule
		gen := m.sessionGen[sid]
		kgen := m.bumpKeyGenLocked("eb_rule", key)
		snap := cloneEBRule(rule)
		m.mu.Unlock()
		m.persistBridgeState(sid, gen, kgen, "eb_rule", key, snap)

	case "DeleteRule":
		var req struct {
			Name         string `json:"Name"`
			EventBusName string `json:"EventBusName"`
		}
		if json.Unmarshal(ev.ReqBody, &req) != nil || req.Name == "" {
			return
		}
		key := ebRuleKey(sid, acct, reg, normalizeBusName(req.EventBusName), req.Name)
		m.mu.Lock()
		delete(m.ebRules, key)
		gen := m.sessionGen[sid]
		kgen := m.bumpKeyGenLocked("eb_rule", key)
		m.mu.Unlock()
		m.deleteBridgeState(sid, gen, kgen, "eb_rule", key)

	case "EnableRule", "DisableRule":
		var req struct {
			Name         string `json:"Name"`
			EventBusName string `json:"EventBusName"`
		}
		if json.Unmarshal(ev.ReqBody, &req) != nil || req.Name == "" {
			return
		}
		state := "ENABLED"
		if ev.Operation == "DisableRule" {
			state = "DISABLED"
		}
		key := ebRuleKey(sid, acct, reg, normalizeBusName(req.EventBusName), req.Name)
		var snap *persistedEBRule
		var gen, kgen uint64
		m.mu.Lock()
		if rule, ok := m.ebRules[key]; ok {
			rule.State = state
			gen = m.sessionGen[sid]
			kgen = m.bumpKeyGenLocked("eb_rule", key)
			cp := cloneEBRule(rule)
			snap = &cp
		}
		m.mu.Unlock()
		if snap != nil {
			m.persistBridgeState(sid, gen, kgen, "eb_rule", key, *snap)
		}

	case "PutTargets":
		var req struct {
			Rule         string     `json:"Rule"`
			EventBusName string     `json:"EventBusName"`
			Targets      []ebTarget `json:"Targets"`
		}
		if json.Unmarshal(ev.ReqBody, &req) != nil || req.Rule == "" {
			return
		}
		bus := normalizeBusName(req.EventBusName)
		key := ebRuleKey(sid, acct, reg, bus, req.Rule)
		m.mu.Lock()
		rule := m.ebRules[key]
		if rule == nil {
			rule = &ebRule{
				Name:         req.Rule,
				EventBusName: bus,
				ARN:          buildRuleARN(reg, acct, bus, req.Rule),
				AccountID:    acct,
				Region:       reg,
				State:        "ENABLED",
				Targets:      make(map[string]ebTarget),
			}
			m.ebRules[key] = rule
		}
		if rule.Targets == nil {
			rule.Targets = make(map[string]ebTarget)
		}
		for _, t := range req.Targets {
			if t.ID != "" && t.ARN != "" {
				rule.Targets[t.ID] = t
			}
		}
		gen := m.sessionGen[sid]
		kgen := m.bumpKeyGenLocked("eb_rule", key)
		snap := cloneEBRule(rule)
		m.mu.Unlock()
		m.persistBridgeState(sid, gen, kgen, "eb_rule", key, snap)

	case "RemoveTargets":
		var req struct {
			Rule         string   `json:"Rule"`
			EventBusName string   `json:"EventBusName"`
			Ids          []string `json:"Ids"`
		}
		if json.Unmarshal(ev.ReqBody, &req) != nil || req.Rule == "" {
			return
		}
		key := ebRuleKey(sid, acct, reg, normalizeBusName(req.EventBusName), req.Rule)
		var snap *persistedEBRule
		var gen, kgen uint64
		m.mu.Lock()
		if rule, ok := m.ebRules[key]; ok {
			for _, id := range req.Ids {
				delete(rule.Targets, id)
			}
			gen = m.sessionGen[sid]
			kgen = m.bumpKeyGenLocked("eb_rule", key)
			cp := cloneEBRule(rule)
			snap = &cp
		}
		m.mu.Unlock()
		if snap != nil {
			m.persistBridgeState(sid, gen, kgen, "eb_rule", key, *snap)
		}

	case "PutEvents":
		var req struct {
			Entries []struct {
				Source       string   `json:"Source"`
				DetailType   string   `json:"DetailType"`
				Detail       string   `json:"Detail"`
				Resources    []string `json:"Resources"`
				EventBusName string   `json:"EventBusName"`
				Time         any      `json:"Time"`
			} `json:"Entries"`
		}
		if json.Unmarshal(ev.ReqBody, &req) != nil || len(req.Entries) == 0 {
			return
		}
		nowStr := m.now().Format(time.RFC3339)
		for _, ent := range req.Entries {
			bus := normalizeBusName(ent.EventBusName)
			var detail any = map[string]any{}
			if strings.TrimSpace(ent.Detail) != "" {
				var parsed any
				if json.Unmarshal([]byte(ent.Detail), &parsed) == nil {
					detail = parsed
				}
			}
			resources := ent.Resources
			if resources == nil {
				resources = []string{}
			}
			eventObj := map[string]any{
				"version":     "0",
				"id":          newEventID(),
				"detail-type": ent.DetailType,
				"source":      ent.Source,
				"account":     acct,
				"time":        nowStr,
				"region":      reg,
				"resources":   resources,
				"detail":      detail,
			}
			m.archiveEvent(sid, acct, reg, bus, eventObj)
			m.dispatchEventBridgeEvent(sid, acct, reg, bus, eventObj)
		}
	}
}

func (m *Manager) hasEnabledDefaultBusRule(sid, acct, reg string) bool {
	prefix := sid + "|" + acct + "|" + reg + "|"
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, rule := range m.ebRules {
		if strings.HasPrefix(k, prefix) && rule.EventBusName == "default" && rule.State == "ENABLED" && strings.TrimSpace(rule.EventPattern) != "" && len(rule.Targets) > 0 {
			return true
		}
	}
	return false
}

func (m *Manager) dispatchEventBridgeEvent(sid, acct, reg, bus string, eventObj map[string]any) {
	eventJSON, _ := json.Marshal(eventObj)
	type matchJob struct {
		ruleARN     string
		ruleAccount string
		targets     []ebTarget
	}
	var jobs []matchJob
	prefix := sid + "|" + acct + "|" + reg + "|"

	m.mu.Lock()
	for k, rule := range m.ebRules {
		if !strings.HasPrefix(k, prefix) || rule.EventBusName != bus || rule.State != "ENABLED" {
			continue
		}
		if strings.TrimSpace(rule.EventPattern) == "" || len(rule.Targets) == 0 {
			continue
		}
		if !MatchEventPattern(rule.EventPattern, eventObj) {
			continue
		}
		targets := make([]ebTarget, 0, len(rule.Targets))
		for _, t := range rule.Targets {
			targets = append(targets, t)
		}
		jobs = append(jobs, matchJob{
			ruleARN:     rule.ARN,
			ruleAccount: rule.AccountID,
			targets:     targets,
		})
	}
	m.mu.Unlock()

	for _, j := range jobs {
		job := j
		rlKey := sid + "|eb|" + acct + "|" + reg + "|" + job.ruleARN
		if !m.allowDispatch(rlKey) {
			log.Printf("bridge events: rate limit exceeded for rule %s; dropping dispatch", job.ruleARN)
			continue
		}
		m.spawnAsync(sid, func(ctx context.Context) {
			for _, t := range job.targets {
				m.dispatchTargetWithRetryAndDLQ(ctx, sid, acct, reg, "events.amazonaws.com", job.ruleARN, job.ruleAccount, t, eventJSON)
			}
		})
	}
}

func (m *Manager) emitNativeEvent(ev gateway.PostResponseEvent) {
	if ev.Status >= 400 || ev.Service == "events" || ev.Service == "monitoring" || ev.Service == "logs" {
		return
	}
	if !m.hasEnabledDefaultBusRule(ev.SessionID, ev.AccountID, ev.Region) {
		return
	}
	nowStr := m.now().Format(time.RFC3339)
	switch ev.Service {
	case "ec2":
		stateMap := map[string]string{
			"RunInstances":       "running",
			"StartInstances":     "running",
			"StopInstances":      "stopped",
			"TerminateInstances": "terminated",
			"RebootInstances":    "running",
		}
		if st, ok := stateMap[ev.Operation]; ok {
			m.dispatchEventBridgeEvent(ev.SessionID, ev.AccountID, ev.Region, "default", map[string]any{
				"version":     "0",
				"id":          newEventID(),
				"detail-type": "EC2 Instance State-change Notification",
				"source":      "aws.ec2",
				"account":     ev.AccountID,
				"time":        nowStr,
				"region":      ev.Region,
				"resources":   []string{},
				"detail":      map[string]any{"state": st, "operation": ev.Operation},
			})
		}
	case "ecs":
		if ev.Operation == "RunTask" || ev.Operation == "StopTask" {
			lastStatus := "RUNNING"
			if ev.Operation == "StopTask" {
				lastStatus = "STOPPED"
			}
			m.dispatchEventBridgeEvent(ev.SessionID, ev.AccountID, ev.Region, "default", map[string]any{
				"version":     "0",
				"id":          newEventID(),
				"detail-type": "ECS Task State Change",
				"source":      "aws.ecs",
				"account":     ev.AccountID,
				"time":        nowStr,
				"region":      ev.Region,
				"resources":   []string{},
				"detail":      map[string]any{"lastStatus": lastStatus, "operation": ev.Operation},
			})
		}
	}
	// Emit generic CloudTrail API call summary for mutating operations.
	m.dispatchEventBridgeEvent(ev.SessionID, ev.AccountID, ev.Region, "default", map[string]any{
		"version":     "0",
		"id":          newEventID(),
		"detail-type": "AWS API Call via CloudTrail",
		"source":      "aws." + ev.Service,
		"account":     ev.AccountID,
		"time":        nowStr,
		"region":      ev.Region,
		"resources":   []string{},
		"detail": map[string]any{
			"eventSource": ev.Service + ".amazonaws.com",
			"eventName":   ev.Operation,
			"awsRegion":   ev.Region,
		},
	})
}

func (m *Manager) handleSchedulerPostResponse(ev gateway.PostResponseEvent) {
	if ev.Status >= 400 || ev.Request == nil {
		return
	}
	segs := strings.Split(strings.Trim(ev.Request.URL.EscapedPath(), "/"), "/")
	if len(segs) != 2 || segs[0] != "schedules" {
		return
	}
	name, err := url.PathUnescape(segs[1])
	if err != nil {
		name = segs[1]
	}
	group := ev.Request.URL.Query().Get("groupName")
	if group == "" {
		group = "default"
	}
	sid, acct, reg := ev.SessionID, ev.AccountID, ev.Region

	switch ev.Operation {
	case "CreateSchedule", "UpdateSchedule":
		var req struct {
			GroupName                  string `json:"GroupName"`
			ScheduleExpression         string `json:"ScheduleExpression"`
			ScheduleExpressionTimezone string `json:"ScheduleExpressionTimezone"`
			State                      string `json:"State"`
			Target                     struct {
				ARN                string               `json:"Arn"`
				RoleARN            string               `json:"RoleArn"`
				Input              string               `json:"Input"`
				EcsParameters      *ebEcsParameters     `json:"EcsParameters"`
				SqsParameters      *ebSqsParameters     `json:"SqsParameters"`
				KinesisParameters  *ebKinesisParameters `json:"KinesisParameters"`
				RetryPolicy        *ebRetryPolicy       `json:"RetryPolicy"`
				DeadLetterConfig   *ebDeadLetterConfig  `json:"DeadLetterConfig"`
			} `json:"Target"`
		}
		if json.Unmarshal(ev.ReqBody, &req) != nil {
			return
		}
		if req.GroupName != "" {
			group = req.GroupName
		}
		schedARN := fmt.Sprintf("arn:aws:scheduler:%s:%s:schedule/%s/%s", reg, acct, group, name)
		if len(ev.RespBody) > 0 {
			var resp struct {
				ScheduleArn string `json:"ScheduleArn"`
			}
			if json.Unmarshal(ev.RespBody, &resp) == nil && resp.ScheduleArn != "" {
				schedARN = resp.ScheduleArn
			}
		}
		state := strings.ToUpper(strings.TrimSpace(req.State))
		if state == "" {
			state = "ENABLED"
		}
		key := ebScheduleKey(sid, acct, reg, group, name)
		now := m.now()
		m.mu.Lock()
		lastFired := now
		firedOnce := false
		if ev.Operation == "UpdateSchedule" {
			if existing := m.ebSchedules[key]; existing != nil && strings.TrimSpace(existing.ScheduleExpression) == strings.TrimSpace(req.ScheduleExpression) {
				firedOnce = existing.firedOnce
				lastFired = existing.lastFired
			}
		}
		sched := &ebSchedule{
			Name:                       name,
			GroupName:                  group,
			ARN:                        schedARN,
			AccountID:                  acct,
			Region:                     reg,
			ScheduleExpression:         req.ScheduleExpression,
			ScheduleExpressionTimezone: req.ScheduleExpressionTimezone,
			State:                      state,
			Target: ebTarget{
				ID:                name,
				ARN:               req.Target.ARN,
				Input:             req.Target.Input,
				RoleARN:           req.Target.RoleARN,
				EcsParameters:     req.Target.EcsParameters,
				SqsParameters:     req.Target.SqsParameters,
				KinesisParameters: req.Target.KinesisParameters,
				RetryPolicy:       req.Target.RetryPolicy,
				DeadLetterConfig:  req.Target.DeadLetterConfig,
			},
			lastFired: lastFired,
			firedOnce: firedOnce,
		}
		m.ebSchedules[key] = sched
		gen := m.sessionGen[sid]
		kgen := m.bumpKeyGenLocked("eb_schedule", key)
		snap := cloneEBSchedule(sched)
		m.mu.Unlock()
		m.persistBridgeState(sid, gen, kgen, "eb_schedule", key, snap)

	case "DeleteSchedule":
		key := ebScheduleKey(sid, acct, reg, group, name)
		m.mu.Lock()
		delete(m.ebSchedules, key)
		gen := m.sessionGen[sid]
		kgen := m.bumpKeyGenLocked("eb_schedule", key)
		m.mu.Unlock()
		m.deleteBridgeState(sid, gen, kgen, "eb_schedule", key)
	}
}

func extractJSONPath(doc any, path string) (any, bool) {
	path = strings.TrimSpace(path)
	if path == "" || path == "$" {
		return doc, true
	}
	if !strings.HasPrefix(path, "$.") {
		return nil, false
	}
	cur := doc
	parts := strings.Split(strings.TrimPrefix(path, "$."), ".")
	for _, p := range parts {
		if p == "" {
			continue
		}
		if idxStart := strings.IndexByte(p, '['); idxStart >= 0 && strings.HasSuffix(p, "]") {
			field := p[:idxStart]
			idxStr := p[idxStart+1 : len(p)-1]
			if field != "" {
				m, ok := cur.(map[string]any)
				if !ok {
					return nil, false
				}
				cur = m[field]
			}
			arr, ok := cur.([]any)
			if !ok {
				return nil, false
			}
			idx, err := strconv.Atoi(idxStr)
			if err != nil || idx < 0 || idx >= len(arr) {
				return nil, false
			}
			cur = arr[idx]
			continue
		}
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		var exists bool
		cur, exists = m[p]
		if !exists {
			return nil, false
		}
	}
	return cur, true
}

func transformTargetPayload(t ebTarget, defaultPayload []byte) []byte {
	if strings.TrimSpace(t.Input) != "" {
		return []byte(t.Input)
	}
	if strings.TrimSpace(t.InputPath) != "" {
		var doc any
		if json.Unmarshal(defaultPayload, &doc) == nil {
			if val, ok := extractJSONPath(doc, t.InputPath); ok {
				if raw, err := json.Marshal(val); err == nil {
					return raw
				}
			}
		}
	}
	if t.InputTransformer != nil && strings.TrimSpace(t.InputTransformer.InputTemplate) != "" {
		var doc any
		_ = json.Unmarshal(defaultPayload, &doc)
		out := t.InputTransformer.InputTemplate
		for k, path := range t.InputTransformer.InputPathsMap {
			valStr := ""
			if val, ok := extractJSONPath(doc, path); ok {
				switch v := val.(type) {
				case string:
					valStr = v
				default:
					if raw, err := json.Marshal(v); err == nil {
						valStr = string(raw)
					}
				}
			}
			out = strings.ReplaceAll(out, "<"+k+">", valStr)
		}
		return []byte(out)
	}
	return defaultPayload
}

func (m *Manager) dispatchTargetWithRetryAndDLQ(ctx context.Context, sid, acct, reg, svcPrincipal, sourceARN, sourceAcct string, t ebTarget, defaultPayload []byte) {
	maxAttempts := 1
	if t.RetryPolicy != nil && t.RetryPolicy.MaximumRetryAttempts > 0 {
		retries := t.RetryPolicy.MaximumRetryAttempts
		if retries > 2 {
			retries = 2
		}
		maxAttempts = 1 + retries
	}
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(50 * time.Millisecond):
			}
		}
		lastErr = m.dispatchTargetErr(ctx, sid, acct, reg, svcPrincipal, sourceARN, sourceAcct, t, defaultPayload)
		if lastErr == nil {
			return
		}
	}
	if lastErr != nil && t.DeadLetterConfig != nil && strings.TrimSpace(t.DeadLetterConfig.ARN) != "" {
		dlqBody, _ := json.Marshal(map[string]any{
			"source":    sourceARN,
			"target":    t.ARN,
			"error":     lastErr.Error(),
			"timestamp": m.now().Format(time.RFC3339),
			"event":     json.RawMessage(defaultPayload),
		})
		if err := m.sendSQSByARN(ctx, sid, t.DeadLetterConfig.ARN, string(dlqBody), ""); err != nil {
			log.Printf("bridge %s: failed sending to DLQ %s: %v", svcPrincipal, t.DeadLetterConfig.ARN, err)
		}
	}
}

func (m *Manager) dispatchTarget(ctx context.Context, sid, acct, reg, svcPrincipal, sourceARN, sourceAcct string, t ebTarget, defaultPayload []byte) {
	m.dispatchTargetWithRetryAndDLQ(ctx, sid, acct, reg, svcPrincipal, sourceARN, sourceAcct, t, defaultPayload)
}

func (m *Manager) dispatchTargetErr(ctx context.Context, sid, acct, reg, svcPrincipal, sourceARN, sourceAcct string, t ebTarget, defaultPayload []byte) error {
	if t.ARN == "" {
		return nil
	}
	payload := transformTargetPayload(t, defaultPayload)

	if strings.HasPrefix(t.ARN, "arn:aws:events:") && strings.Contains(t.ARN, ":api-destination/") {
		if err := m.dispatchAPIDestination(ctx, sid, acct, reg, t.ARN, payload); err != nil {
			log.Printf("bridge %s: API destination failed for %s: %v", svcPrincipal, t.ARN, err)
			return err
		}
		return nil
	}

	if fnReg, fnAcct, fnName, ok := parseLambdaARN(t.ARN); ok {
		// Enforce Lambda resource-based policy (fail closed).
		if m.lambdaPolicy == nil || !m.lambdaPolicy(ctx, sid, fnAcct, fnReg, t.ARN, svcPrincipal, sourceARN, sourceAcct) {
			err := fmt.Errorf("denied invoking Lambda %s from %s (missing/invalid resource policy)", t.ARN, sourceARN)
			log.Printf("bridge %s: %v", svcPrincipal, err)
			return err
		}
		if m.lambdaInvoker == nil {
			return nil
		}
		if err := m.lambdaInvoker(ctx, sid, fnAcct, fnReg, fnName, payload, true); err != nil {
			log.Printf("bridge %s: failed invoking Lambda %s: %v", svcPrincipal, t.ARN, err)
			return err
		}
		m.notifyStateChange(sid, fnAcct, fnReg, "lambda", "Invoke")
		return nil
	}

	if clReg, clAcct, clName, ok := parseECSClusterARN(t.ARN); ok {
		if clAcct != sourceAcct || clReg != reg {
			err := fmt.Errorf("denied cross-account/region ECS RunTask target %s from %s (source=%s/%s)", t.ARN, sourceARN, sourceAcct, reg)
			log.Printf("bridge %s: %v", svcPrincipal, err)
			return err
		}
		if m.ecsRunner == nil {
			return fmt.Errorf("ECS runner not configured for target %s", t.ARN)
		}
		if t.EcsParameters == nil || t.EcsParameters.TaskDefinitionArn == "" {
			return fmt.Errorf("missing EcsParameters.TaskDefinitionArn for target %s", t.ARN)
		}
		count := t.EcsParameters.TaskCount
		if count <= 0 {
			count = 1
		}
		req := ecs.RunTaskRequest{
			Cluster:              clName,
			TaskDefinition:       t.EcsParameters.TaskDefinitionArn,
			Count:                count,
			Group:                t.EcsParameters.Group,
			NetworkConfiguration: t.EcsParameters.NetworkConfiguration,
		}
		if err := m.ecsRunner(ctx, sid, clAcct, clReg, req); err != nil {
			log.Printf("bridge %s: ECS RunTask failed on %s: %v", svcPrincipal, t.ARN, err)
			return err
		}
		m.notifyStateChange(sid, clAcct, clReg, "ecs", "RunTask")
		return nil
	}

	if strings.HasPrefix(t.ARN, "arn:aws:sqs:") {
		groupID := ""
		if t.SqsParameters != nil {
			groupID = t.SqsParameters.MessageGroupId
		}
		if err := m.sendSQSByARN(ctx, sid, t.ARN, string(payload), groupID); err != nil {
			log.Printf("bridge %s: SQS target %s failed: %v", svcPrincipal, t.ARN, err)
			return err
		}
		return nil
	}

	if strings.HasPrefix(t.ARN, "arn:aws:sns:") {
		if err := m.publishSNSByARN(ctx, sid, t.ARN, string(payload)); err != nil {
			log.Printf("bridge %s: SNS target %s failed: %v", svcPrincipal, t.ARN, err)
			return err
		}
		return nil
	}

	if smReg, smAcct, _, ok := parseSFNARN(t.ARN); ok {
		reqBody, _ := json.Marshal(map[string]string{
			"stateMachineArn": t.ARN,
			"input":           string(payload),
		})
		code, respBody, err := m.callGateway(ctx, sid, smAcct, smReg, "states", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.0",
			"X-Amz-Target": "AWSStepFunctions.StartExecution",
		}, reqBody)
		if err != nil || code >= 400 {
			return fmt.Errorf("SFN StartExecution failed: code=%d err=%v body=%s", code, err, string(respBody))
		}
		m.notifyStateChange(sid, smAcct, smReg, "states", "StartExecution")
		return nil
	}

	if kReg, kAcct, streamName, ok := parseKinesisARN(t.ARN); ok {
		partKey := newEventID()
		if t.KinesisParameters != nil && strings.TrimSpace(t.KinesisParameters.PartitionKeyPath) != "" {
			var doc any
			if json.Unmarshal(defaultPayload, &doc) == nil {
				if v, ok := extractJSONPath(doc, t.KinesisParameters.PartitionKeyPath); ok && v != nil {
					partKey = fmt.Sprint(v)
				}
			}
		}
		reqBody, _ := json.Marshal(map[string]string{
			"StreamName":   streamName,
			"Data":         base64.StdEncoding.EncodeToString(payload),
			"PartitionKey": partKey,
		})
		code, respBody, err := m.callGateway(ctx, sid, kAcct, kReg, "kinesis", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.1",
			"X-Amz-Target": "Kinesis_20131202.PutRecord",
		}, reqBody)
		if err != nil || code >= 400 {
			return fmt.Errorf("Kinesis PutRecord failed: code=%d err=%v body=%s", code, err, string(respBody))
		}
		return nil
	}

	if fhReg, fhAcct, streamName, ok := parseFirehoseARN(t.ARN); ok {
		reqBody, _ := json.Marshal(map[string]any{
			"DeliveryStreamName": streamName,
			"Record":             map[string]string{"Data": base64.StdEncoding.EncodeToString(payload)},
		})
		code, respBody, err := m.callGateway(ctx, sid, fhAcct, fhReg, "firehose", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.1",
			"X-Amz-Target": "Firehose_20150804.PutRecord",
		}, reqBody)
		if err != nil || code >= 400 {
			return fmt.Errorf("Firehose PutRecord failed: code=%d err=%v body=%s", code, err, string(respBody))
		}
		return nil
	}

	if lgReg, lgAcct, logGroup, ok := parseLogGroupARN(t.ARN); ok {
		streamName := "events/" + m.now().Format("2006-01-02")
		crBody, _ := json.Marshal(map[string]string{"logGroupName": logGroup, "logStreamName": streamName})
		_, _, _ = m.callGateway(ctx, sid, lgAcct, lgReg, "logs", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.1",
			"X-Amz-Target": "Logs_20140328.CreateLogStream",
		}, crBody)
		putBody, _ := json.Marshal(map[string]any{
			"logGroupName":  logGroup,
			"logStreamName": streamName,
			"logEvents": []map[string]any{{
				"timestamp": m.now().UnixMilli(),
				"message":   string(payload),
			}},
		})
		code, respBody, err := m.callGateway(ctx, sid, lgAcct, lgReg, "logs", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.1",
			"X-Amz-Target": "Logs_20140328.PutLogEvents",
		}, putBody)
		if err != nil || code >= 400 {
			return fmt.Errorf("Logs PutLogEvents failed: code=%d err=%v body=%s", code, err, string(respBody))
		}
		return nil
	}

	return nil
}

func (m *Manager) sendSQSByARN(ctx context.Context, sid, queueARN, messageBody, messageGroupID string) error {
	parts := strings.Split(queueARN, ":")
	if len(parts) < 6 || parts[0] != "arn" || parts[2] != "sqs" {
		return fmt.Errorf("invalid SQS ARN %q", queueARN)
	}
	qReg, qAcct, qName := parts[3], parts[4], parts[5]
	urlReq, _ := json.Marshal(map[string]string{"QueueName": qName})
	code, body, err := m.callGateway(ctx, sid, qAcct, qReg, "sqs", http.MethodPost, "/", map[string]string{
		"Content-Type": "application/x-amz-json-1.0",
		"X-Amz-Target": "AmazonSQS.GetQueueUrl",
	}, urlReq)
	if err != nil || code >= 400 {
		return fmt.Errorf("GetQueueUrl(%s): code=%d err=%v body=%s", qName, code, err, string(body))
	}
	var urlResp struct {
		QueueUrl string `json:"QueueUrl"`
	}
	if err := json.Unmarshal(body, &urlResp); err != nil || urlResp.QueueUrl == "" {
		return fmt.Errorf("GetQueueUrl(%s): invalid response %s", qName, string(body))
	}
	sendMap := map[string]string{
		"QueueUrl":    urlResp.QueueUrl,
		"MessageBody": messageBody,
	}
	if messageGroupID != "" {
		sendMap["MessageGroupId"] = messageGroupID
	}
	sendReq, _ := json.Marshal(sendMap)
	code, body, err = m.callGateway(ctx, sid, qAcct, qReg, "sqs", http.MethodPost, "/", map[string]string{
		"Content-Type": "application/x-amz-json-1.0",
		"X-Amz-Target": "AmazonSQS.SendMessage",
	}, sendReq)
	if err != nil || code >= 400 {
		return fmt.Errorf("SendMessage(%s): code=%d err=%v body=%s", qName, code, err, string(body))
	}
	return nil
}

func (m *Manager) publishSNSByARN(ctx context.Context, sid, topicARN, message string) error {
	parts := strings.Split(topicARN, ":")
	if len(parts) < 6 || parts[0] != "arn" || parts[2] != "sns" {
		return fmt.Errorf("invalid SNS ARN %q", topicARN)
	}
	tReg, tAcct := parts[3], parts[4]
	form := url.Values{
		"Action":   {"Publish"},
		"TopicArn": {topicARN},
		"Message":  {message},
	}
	code, body, err := m.callGateway(ctx, sid, tAcct, tReg, "sns", http.MethodPost, "/", map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
	}, []byte(form.Encode()))
	if err != nil || code >= 400 {
		return fmt.Errorf("SNS Publish(%s): code=%d err=%v body=%s", topicARN, code, err, string(body))
	}
	// Also fan out to any Go-bridged SNS subscriptions (Lambda/HTTP/Firehose),
	// because internal Gateway calls bypass PostResponse hooks.
	m.fanoutSNSPublish(sid, tAcct, tReg, topicARN, newEventID(), "", message, nil)
	return nil
}

func parseSFNARN(arn string) (reg, acct, name string, ok bool) {
	parts := strings.Split(arn, ":")
	if len(parts) < 7 || parts[0] != "arn" || parts[2] != "states" || parts[5] != "stateMachine" {
		return "", "", "", false
	}
	return parts[3], parts[4], parts[6], parts[6] != ""
}

func parseKinesisARN(arn string) (reg, acct, stream string, ok bool) {
	parts := strings.Split(arn, ":")
	if len(parts) < 6 || parts[0] != "arn" || parts[2] != "kinesis" {
		return "", "", "", false
	}
	res := strings.Join(parts[5:], ":")
	if !strings.HasPrefix(res, "stream/") {
		return "", "", "", false
	}
	stream = strings.TrimPrefix(res, "stream/")
	return parts[3], parts[4], stream, stream != ""
}

func parseLogGroupARN(arn string) (reg, acct, group string, ok bool) {
	parts := strings.Split(arn, ":")
	if len(parts) < 7 || parts[0] != "arn" || parts[2] != "logs" || parts[5] != "log-group" {
		return "", "", "", false
	}
	group = parts[6]
	return parts[3], parts[4], group, group != ""
}

// TickSchedules evaluates all enabled EventBridge rule schedules and EventBridge Scheduler
// schedules for sid at timestamp now. Exported for deterministic unit tests.
func (m *Manager) TickSchedules(ctx context.Context, sid string, now time.Time) {
	now = now.UTC()
	type fireJob struct {
		acct         string
		reg          string
		svcPrincipal string
		sourceARN    string
		sourceAcct   string
		targets      []ebTarget
		payload      []byte
	}
	var jobs []fireJob
	type stateSnap struct {
		gen  uint64
		kgen uint64
		kind string
		key  string
		val  any
	}
	var snaps []stateSnap

	m.mu.Lock()
	gen := m.sessionGen[sid]
	prefix := sid + "|"
	for k, rule := range m.ebRules {
		if !strings.HasPrefix(k, prefix) || rule.State != "ENABLED" || strings.TrimSpace(rule.ScheduleExpression) == "" || len(rule.Targets) == 0 {
			continue
		}
		due, oneShot := shouldFireSchedule(rule.ScheduleExpression, rule.lastFired, false, now)
		if !due {
			continue
		}
		_ = oneShot
		rule.lastFired = now
		kgen := m.bumpKeyGenLocked("eb_rule", k)
		snaps = append(snaps, stateSnap{gen: gen, kgen: kgen, kind: "eb_rule", key: k, val: cloneEBRule(rule)})
		targets := make([]ebTarget, 0, len(rule.Targets))
		for _, t := range rule.Targets {
			targets = append(targets, t)
		}
		payload, _ := json.Marshal(map[string]any{
			"version":     "0",
			"id":          newEventID(),
			"detail-type": "Scheduled Event",
			"source":      "aws.events",
			"account":     rule.AccountID,
			"time":        now.Format(time.RFC3339),
			"region":      rule.Region,
			"resources":   []string{rule.ARN},
			"detail":      map[string]any{},
		})
		jobs = append(jobs, fireJob{
			acct:         rule.AccountID,
			reg:          rule.Region,
			svcPrincipal: "events.amazonaws.com",
			sourceARN:    rule.ARN,
			sourceAcct:   rule.AccountID,
			targets:      targets,
			payload:      payload,
		})
	}
	for k, sched := range m.ebSchedules {
		if !strings.HasPrefix(k, prefix) || sched.State != "ENABLED" || strings.TrimSpace(sched.ScheduleExpression) == "" || sched.Target.ARN == "" {
			continue
		}
		due, oneShot := shouldFireScheduleInTZ(sched.ScheduleExpression, sched.ScheduleExpressionTimezone, sched.lastFired, sched.firedOnce, now)
		if !due {
			continue
		}
		sched.lastFired = now
		if oneShot {
			sched.firedOnce = true
		}
		kgen := m.bumpKeyGenLocked("eb_schedule", k)
		snaps = append(snaps, stateSnap{gen: gen, kgen: kgen, kind: "eb_schedule", key: k, val: cloneEBSchedule(sched)})
		payload, _ := json.Marshal(map[string]any{
			"version":     "0",
			"id":          newEventID(),
			"detail-type": "Scheduled Event",
			"source":      "aws.scheduler",
			"account":     sched.AccountID,
			"time":        now.Format(time.RFC3339),
			"region":      sched.Region,
			"resources":   []string{sched.ARN},
			"detail":      map[string]any{},
		})
		jobs = append(jobs, fireJob{
			acct:         sched.AccountID,
			reg:          sched.Region,
			svcPrincipal: "scheduler.amazonaws.com",
			sourceARN:    sched.ARN,
			sourceAcct:   sched.AccountID,
			targets:      []ebTarget{sched.Target},
			payload:      payload,
		})
	}
	m.mu.Unlock()

	for _, sn := range snaps {
		m.persistBridgeState(sid, sn.gen, sn.kgen, sn.kind, sn.key, sn.val)
	}

	for _, j := range jobs {
		job := j
		for _, t := range job.targets {
			target := t
			m.spawnAsync(sid, func(actx context.Context) {
				m.dispatchTarget(actx, sid, job.acct, job.reg, job.svcPrincipal, job.sourceARN, job.sourceAcct, target, job.payload)
			})
		}
	}
}

func shouldFireSchedule(expr string, lastFired time.Time, firedOnce bool, now time.Time) (due bool, oneShot bool) {
	return shouldFireScheduleInTZ(expr, "", lastFired, firedOnce, now)
}

func shouldFireScheduleInTZ(expr, tz string, lastFired time.Time, firedOnce bool, now time.Time) (due bool, oneShot bool) {
	loc := time.UTC
	if strings.TrimSpace(tz) != "" {
		if loaded, err := time.LoadLocation(strings.TrimSpace(tz)); err == nil {
			loc = loaded
		}
	}
	expr = strings.TrimSpace(expr)
	lower := strings.ToLower(expr)
	switch {
	case strings.HasPrefix(lower, "rate(") && strings.HasSuffix(expr, ")"):
		inner := strings.TrimSpace(expr[5 : len(expr)-1])
		fields := strings.Fields(inner)
		if len(fields) != 2 {
			return false, false
		}
		n, err := strconv.Atoi(fields[0])
		if err != nil || n <= 0 {
			return false, false
		}
		var dur time.Duration
		switch strings.ToLower(fields[1]) {
		case "second", "seconds":
			dur = time.Duration(n) * time.Second
		case "minute", "minutes":
			dur = time.Duration(n) * time.Minute
		case "hour", "hours":
			dur = time.Duration(n) * time.Hour
		case "day", "days":
			dur = time.Duration(n) * 24 * time.Hour
		default:
			return false, false
		}
		if dur < 100*time.Millisecond {
			dur = 100 * time.Millisecond
		}
		if lastFired.IsZero() {
			return true, false
		}
		return now.Sub(lastFired) >= dur, false

	case strings.HasPrefix(lower, "at(") && strings.HasSuffix(expr, ")"):
		if firedOnce {
			return false, true
		}
		inner := strings.TrimSpace(expr[3 : len(expr)-1])
		if ts, err := time.ParseInLocation("2006-01-02T15:04:05", inner, loc); err == nil {
			return !now.Before(ts.UTC()), true
		}
		if ts, err := time.Parse(time.RFC3339, inner); err == nil {
			return !now.Before(ts.UTC()), true
		}
		return false, true

	case strings.HasPrefix(lower, "cron(") && strings.HasSuffix(expr, ")"):
		inner := strings.TrimSpace(expr[5 : len(expr)-1])
		fields := strings.Fields(inner)
		if len(fields) != 6 {
			return false, false
		}
		t := now.In(loc)
		if !lastFired.IsZero() && lastFired.In(loc).Truncate(time.Minute).Equal(t.Truncate(time.Minute)) {
			return false, false
		}
		if !matchCronField(fields[0], t.Minute(), 0, 59) {
			return false, false
		}
		if !matchCronField(fields[1], t.Hour(), 0, 23) {
			return false, false
		}
		if fields[2] != "?" && !matchCronField(fields[2], t.Day(), 1, 31) {
			return false, false
		}
		if !matchCronField(fields[3], int(t.Month()), 1, 12) {
			return false, false
		}
		// AWS cron day-of-week: 1=SUN..7=SAT
		if fields[4] != "?" && !matchCronField(fields[4], int(t.Weekday())+1, 1, 7) {
			return false, false
		}
		if !matchCronField(fields[5], t.Year(), 1970, 2199) {
			return false, false
		}
		return true, false
	}
	return false, false
}

var cronMonthNames = map[string]int{
	"JAN": 1, "FEB": 2, "MAR": 3, "APR": 4, "MAY": 5, "JUN": 6,
	"JUL": 7, "AUG": 8, "SEP": 9, "OCT": 10, "NOV": 11, "DEC": 12,
}

var cronDOWNames = map[string]int{
	"SUN": 1, "MON": 2, "TUE": 3, "WED": 4, "THU": 5, "FRI": 6, "SAT": 7,
}

func parseCronToken(tok string, minVal, maxVal int) (int, bool) {
	tok = strings.TrimSpace(tok)
	if n, err := strconv.Atoi(tok); err == nil {
		return n, true
	}
	upper := strings.ToUpper(tok)
	if minVal == 1 && maxVal == 12 {
		if n, ok := cronMonthNames[upper]; ok {
			return n, true
		}
	}
	if minVal == 1 && maxVal == 7 {
		if n, ok := cronDOWNames[upper]; ok {
			return n, true
		}
	}
	return 0, false
}

func matchCronField(field string, val, minVal, maxVal int) bool {
	field = strings.TrimSpace(field)
	if field == "*" || field == "?" {
		return true
	}
	for _, part := range strings.Split(field, ",") {
		part = strings.TrimSpace(part)
		if part == "*" {
			return true
		}
		if base, stepStr, hasStep := strings.Cut(part, "/"); hasStep {
			step, err := strconv.Atoi(stepStr)
			if err != nil || step <= 0 {
				continue
			}
			start := minVal
			if base != "*" {
				s, ok := parseCronToken(base, minVal, maxVal)
				if !ok {
					continue
				}
				start = s
			}
			if val >= start && val <= maxVal && (val-start)%step == 0 {
				return true
			}
			continue
		}
		if loStr, hiStr, hasRange := strings.Cut(part, "-"); hasRange {
			lo, ok1 := parseCronToken(loStr, minVal, maxVal)
			hi, ok2 := parseCronToken(hiStr, minVal, maxVal)
			if ok1 && ok2 && val >= lo && val <= hi {
				return true
			}
			continue
		}
		if exact, ok := parseCronToken(part, minVal, maxVal); ok && val == exact {
			return true
		}
	}
	return false
}

// MatchEventPattern matches an EventBridge JSON event pattern against an event map.
func MatchEventPattern(patternJSON string, event map[string]any) bool {
	var pat map[string]any
	if json.Unmarshal([]byte(patternJSON), &pat) != nil || len(pat) == 0 {
		return false
	}
	return matchPatternObject(pat, event)
}

func matchPatternObject(pat map[string]any, obj map[string]any) bool {
	for k, rule := range pat {
		val, exists := obj[k]
		switch r := rule.(type) {
		case map[string]any:
			nested, ok := val.(map[string]any)
			if !ok {
				return false
			}
			if !matchPatternObject(r, nested) {
				return false
			}
		case []any:
			if len(r) == 0 {
				return false
			}
			matched := false
			for _, elem := range r {
				if matchPatternLeaf(elem, val, exists) {
					matched = true
					break
				}
			}
			if !matched {
				return false
			}
		default:
			if !matchPatternLeaf(rule, val, exists) {
				return false
			}
		}
	}
	return true
}

func matchPatternLeaf(matcher any, actual any, exists bool) bool {
	// If matcher is an operator object: prefix, suffix, exists, numeric, anything-but.
	if m, ok := matcher.(map[string]any); ok {
		for op, arg := range m {
			switch op {
			case "exists":
				want, ok := arg.(bool)
				if !ok || want != exists {
					return false
				}
			case "prefix":
				p, ok := arg.(string)
				if !ok || !exists {
					return false
				}
				if !matchAnyString(actual, func(s string) bool { return strings.HasPrefix(s, p) }) {
					return false
				}
			case "suffix":
				suf, ok := arg.(string)
				if !ok || !exists {
					return false
				}
				if !matchAnyString(actual, func(s string) bool { return strings.HasSuffix(s, suf) }) {
					return false
				}
			case "numeric":
				conds, ok := arg.([]any)
				if !ok || !exists {
					return false
				}
				num, ok := toFloat64(actual)
				if !ok || !evalNumericCondition(num, conds) {
					return false
				}
			case "anything-but":
				if !exists {
					return false
				}
				if !evalAnythingBut(arg, actual) {
					return false
				}
			default:
				return false
			}
		}
		return true
	}

	if !exists {
		return false
	}
	// If actual is a slice (e.g., resources or tags array), match if any element equals matcher.
	switch arr := actual.(type) {
	case []string:
		for _, item := range arr {
			if valuesEqual(matcher, item) {
				return true
			}
		}
		return false
	case []any:
		for _, item := range arr {
			if valuesEqual(matcher, item) {
				return true
			}
		}
		return false
	}
	return valuesEqual(matcher, actual)
}

func matchAnyString(actual any, pred func(string) bool) bool {
	switch v := actual.(type) {
	case string:
		return pred(v)
	case []string:
		for _, item := range v {
			if pred(item) {
				return true
			}
		}
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && pred(s) {
				return true
			}
		}
	}
	return false
}

func evalNumericCondition(actual float64, conds []any) bool {
	if len(conds) < 2 || len(conds)%2 != 0 {
		return false
	}
	for i := 0; i < len(conds); i += 2 {
		op, ok1 := conds[i].(string)
		target, ok2 := toFloat64(conds[i+1])
		if !ok1 || !ok2 {
			return false
		}
		switch op {
		case ">":
			if !(actual > target) {
				return false
			}
		case ">=":
			if !(actual >= target) {
				return false
			}
		case "<":
			if !(actual < target) {
				return false
			}
		case "<=":
			if !(actual <= target) {
				return false
			}
		case "=":
			if !(actual == target) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func sliceOrValueContains(actual, target any) bool {
	switch arr := actual.(type) {
	case []string:
		for _, item := range arr {
			if valuesEqual(target, item) {
				return true
			}
		}
		return false
	case []any:
		for _, item := range arr {
			if valuesEqual(target, item) {
				return true
			}
		}
		return false
	default:
		return valuesEqual(target, actual)
	}
}

func evalAnythingBut(arg, actual any) bool {
	switch v := arg.(type) {
	case []any:
		for _, item := range v {
			if sliceOrValueContains(actual, item) {
				return false
			}
		}
		return true
	case map[string]any:
		matchedOp := false
		if p, ok := v["prefix"].(string); ok {
			matchedOp = true
			if matchAnyString(actual, func(s string) bool { return strings.HasPrefix(s, p) }) {
				return false
			}
		}
		if suf, ok := v["suffix"].(string); ok {
			matchedOp = true
			if matchAnyString(actual, func(s string) bool { return strings.HasSuffix(s, suf) }) {
				return false
			}
		}
		return matchedOp
	default:
		return !sliceOrValueContains(actual, v)
	}
}

func valuesEqual(a, b any) bool {
	if af, ok1 := toFloat64(a); ok1 {
		if bf, ok2 := toFloat64(b); ok2 {
			return af == bf
		}
		return false
	}
	return fmt.Sprint(a) == fmt.Sprint(b) && fmt.Sprintf("%T", a) == fmt.Sprintf("%T", b)
}

func toFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}
