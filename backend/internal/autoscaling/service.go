package autoscaling

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"log"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	xmlNS                = "http://autoscaling.amazonaws.com/doc/2011-01-01/"
	asgKind              = "asg"
	maxASGCap            = 20
	maxActivity          = 50
	defaultHealInterval  = 5 * time.Second
)

type TargetTrackingMetricSpec struct {
	PredefinedMetricType string `json:"predefined_metric_type,omitempty"`
	ResourceLabel        string `json:"resource_label,omitempty"`
	MetricName           string `json:"metric_name,omitempty"`
	Namespace            string `json:"namespace,omitempty"`
	Statistic            string `json:"statistic,omitempty"`
}

type TargetTrackingConfig struct {
	TargetValue                   float64                   `json:"target_value"`
	DisableScaleIn                bool                      `json:"disable_scale_in,omitempty"`
	PredefinedMetricSpecification *TargetTrackingMetricSpec `json:"predefined_metric_specification,omitempty"`
	CustomizedMetricSpecification *TargetTrackingMetricSpec `json:"customized_metric_specification,omitempty"`
}

type ScalingPolicy struct {
	PolicyName                  string                `json:"policy_name"`
	PolicyARN                   string                `json:"policy_arn"`
	PolicyType                  string                `json:"policy_type"` // SimpleScaling | TargetTrackingScaling
	AdjustmentType              string                `json:"adjustment_type,omitempty"`
	ScalingAdjustment           int                   `json:"scaling_adjustment,omitempty"`
	Cooldown                    int                   `json:"cooldown,omitempty"`
	TargetValue                 string                `json:"target_value,omitempty"`
	TargetTrackingConfiguration *TargetTrackingConfig `json:"target_tracking_configuration,omitempty"`
	AlarmARN                    string                `json:"alarm_arn,omitempty"`
}

type ScalingActivity struct {
	ActivityID  string `json:"activity_id"`
	Cause       string `json:"cause"`
	Description string `json:"description"`
	StatusCode  string `json:"status_code"`
	StartTime   string `json:"start_time"`
}

type ScheduledAction struct {
	ScheduledActionName string `json:"scheduled_action_name"`
	Recurrence          string `json:"recurrence,omitempty"`
	StartTime           string `json:"start_time,omitempty"`
	MinSize             int    `json:"min_size"`
	MaxSize             int    `json:"max_size"`
	DesiredCapacity     int    `json:"desired_capacity"`
}

type Group struct {
	Name                   string            `json:"name"`
	ARN                    string            `json:"arn"`
	AccountID              string            `json:"account_id"`
	Region                 string            `json:"region"`
	LaunchTemplateID       string            `json:"launch_template_id"`
	LaunchTemplateName     string            `json:"launch_template_name"`
	LaunchTemplateVersion  string            `json:"launch_template_version"`
	MinSize                int               `json:"min_size"`
	MaxSize                int               `json:"max_size"`
	DesiredCapacity        int               `json:"desired_capacity"`
	DefaultCooldown        int               `json:"default_cooldown,omitempty"`
	LastScaleTime          string            `json:"last_scale_time,omitempty"`
	SubnetIDs              []string          `json:"subnet_ids"`
	TargetGroupARNs        []string          `json:"target_group_arns,omitempty"`
	HealthCheckType        string            `json:"health_check_type"`
	HealthCheckGracePeriod int               `json:"health_check_grace_period"`
	InstanceIDs            []string          `json:"instance_ids,omitempty"`
	UnhealthyInstances     map[string]bool   `json:"unhealthy_instances,omitempty"`
	ProtectedInstances     map[string]bool   `json:"protected_instances,omitempty"`
	SuspendedProcesses     []string          `json:"suspended_processes,omitempty"`
	ScheduledActions       []ScheduledAction `json:"scheduled_actions,omitempty"`
	Policies               []ScalingPolicy   `json:"policies,omitempty"`
	Activities             []ScalingActivity `json:"activities,omitempty"`
	CreatedAt              string            `json:"created_at"`
}

// TargetHealth describes a single ELBv2 target's health state for ASG ELB health checks.
type TargetHealth struct {
	TargetID string
	State    string
}

// TargetHealthChecker retrieves target health states for an ELBv2 target group.
type TargetHealthChecker interface {
	CheckTargetGroupHealth(ctx context.Context, sid, acct, reg, tgARN string) ([]TargetHealth, error)
}

// TargetRegistrar validates and registers/deregisters ASG EC2 instances against ELBv2 target groups.
type TargetRegistrar interface {
	ValidateTargetGroup(ctx context.Context, sid, acct, reg, tgARN string) error
	RegisterASGInstance(ctx context.Context, sid, acct, reg, tgARN, instanceID, ip string) error
	DeregisterASGInstance(ctx context.Context, sid, acct, reg, tgARN, instanceID, ip string) error
}

// AlarmHook creates or updates a managed CloudWatch alarm for TargetTrackingScaling policies.
type AlarmHook func(ctx context.Context, sid, acct, reg, alarmName string, g *Group, pol *ScalingPolicy) (string, error)

type sessionLoop struct {
	cancel context.CancelFunc
	done   chan struct{}
}

type Service struct {
	ec2Store *ec2cp.Store
	tgReg    TargetRegistrar

	mu           sync.Mutex
	cbMu          sync.RWMutex
	onReconcile   func(sessionID string)
	onStateChange func(sessionID, accountID, region, op string)
	hc            TargetHealthChecker
	gw           *gateway.Gateway
	alarmHook    AlarmHook
	healInterval time.Duration

	sessMu  sync.Mutex
	stopped map[string]bool
	loops   map[string]*sessionLoop
}

func NewService(ec2Store *ec2cp.Store, tgReg TargetRegistrar) *Service {
	return &Service{
		ec2Store:     ec2Store,
		tgReg:        tgReg,
		healInterval: defaultHealInterval,
		stopped:      make(map[string]bool),
		loops:        make(map[string]*sessionLoop),
	}
}

func (s *Service) SetTargetHealthChecker(hc TargetHealthChecker) {
	s.cbMu.Lock()
	defer s.cbMu.Unlock()
	s.hc = hc
}

func (s *Service) getHealthChecker() TargetHealthChecker {
	s.cbMu.RLock()
	defer s.cbMu.RUnlock()
	return s.hc
}

func (s *Service) SetGateway(gw *gateway.Gateway) {
	s.cbMu.Lock()
	defer s.cbMu.Unlock()
	s.gw = gw
}

func (s *Service) SetAlarmHook(fn AlarmHook) {
	s.cbMu.Lock()
	defer s.cbMu.Unlock()
	s.alarmHook = fn
}

func (s *Service) SetHealInterval(d time.Duration) {
	s.cbMu.Lock()
	defer s.cbMu.Unlock()
	if d > 0 {
		s.healInterval = d
	}
}

func (s *Service) isStopped(sid string) bool {
	s.sessMu.Lock()
	defer s.sessMu.Unlock()
	return s.stopped[sid]
}

// StartSession launches the 5s background self-healing loop for sid.
func (s *Service) StartSession(sid string) {
	s.cbMu.RLock()
	interval := s.healInterval
	s.cbMu.RUnlock()
	if interval <= 0 {
		interval = defaultHealInterval
	}

	s.sessMu.Lock()
	defer s.sessMu.Unlock()
	if _, exists := s.loops[sid]; exists {
		return
	}
	delete(s.stopped, sid)
	ctx, cancel := context.WithCancel(context.Background())
	loop := &sessionLoop{cancel: cancel, done: make(chan struct{})}
	s.loops[sid] = loop
	go func() {
		defer close(loop.done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.ReconcileNow(ctx, sid)
			}
		}
	}()
}

// StopSession cancels and drains the background self-healing loop for sid.
// Concurrent StopSession callers all block until the loop goroutine has exited.
func (s *Service) StopSession(sid string) {
	s.sessMu.Lock()
	s.stopped[sid] = true
	loop := s.loops[sid]
	s.sessMu.Unlock()
	if loop != nil {
		loop.cancel()
		<-loop.done
		s.sessMu.Lock()
		if s.loops[sid] == loop {
			delete(s.loops, sid)
		}
		s.sessMu.Unlock()
	}
}

func (s *Service) SetOnReconcile(fn func(sessionID string)) {
	s.cbMu.Lock()
	defer s.cbMu.Unlock()
	s.onReconcile = fn
}

// SetOnStateChange registers an optional callback invoked outside locks when self-healing/reconcile launches or terminates instances.
func (s *Service) SetOnStateChange(fn func(sessionID, accountID, region, op string)) {
	s.cbMu.Lock()
	defer s.cbMu.Unlock()
	s.onStateChange = fn
}

func (s *Service) notifyStateChange(sid, acct, reg, op string) {
	s.cbMu.RLock()
	fn := s.onStateChange
	s.cbMu.RUnlock()
	if fn != nil {
		fn(sid, acct, reg, op)
	}
}

func (s *Service) triggerReconcile(sessionID string) {
	s.cbMu.RLock()
	fn := s.onReconcile
	s.cbMu.RUnlock()
	if fn != nil {
		fn(sessionID)
	}
}

func asgKey(accountID, region, name string) string {
	return accountID + ":" + region + ":" + name
}

func newHexID(prefix string, n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return prefix + "-" + hex.EncodeToString(b)
}

func xmlEsc(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func writeASGXML(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "text/xml")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(xml.Header + body))
}

func writeASGError(w http.ResponseWriter, status int, code, msg string) {
	writeASGXML(w, status, fmt.Sprintf(
		`<ErrorResponse xmlns="%s"><Error><Type>Sender</Type><Code>%s</Code><Message>%s</Message></Error><RequestId>%s</RequestId></ErrorResponse>`,
		xmlNS, xmlEsc(code), xmlEsc(msg), newHexID("req", 6),
	))
}

func parseMembers(f url.Values, prefix string) []string {
	type pair struct {
		idx int
		val string
	}
	var ps []pair
	for k, vs := range f {
		if !strings.HasPrefix(k, prefix) || len(vs) == 0 {
			continue
		}
		rest := strings.TrimPrefix(k, prefix)
		if strings.Contains(rest, ".") {
			continue
		}
		i, err := strconv.Atoi(rest)
		if err != nil {
			continue
		}
		v := strings.TrimSpace(vs[0])
		if v != "" {
			ps = append(ps, pair{i, v})
		}
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i].idx < ps[j].idx })
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.val)
	}
	return out
}

func pickLTVersion(lt *ec2cp.LaunchTemplate, version string) (*ec2cp.LaunchTemplateVersion, error) {
	if len(lt.Versions) == 0 {
		return nil, fmt.Errorf("launch template %s has no versions", lt.ID)
	}
	v := strings.TrimSpace(version)
	switch v {
	case "", "$Latest":
		return &lt.Versions[len(lt.Versions)-1], nil
	case "$Default":
		for i := range lt.Versions {
			if lt.Versions[i].VersionNumber == lt.DefaultVersionNumber {
				return &lt.Versions[i], nil
			}
		}
		return &lt.Versions[0], nil
	default:
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid launch template version: %s", v)
		}
		for i := range lt.Versions {
			if lt.Versions[i].VersionNumber == n {
				return &lt.Versions[i], nil
			}
		}
		return nil, fmt.Errorf("launch template %s version %d not found", lt.ID, n)
	}
}

func (s *Service) resolveLT(ctx context.Context, sid, acct, reg, ltID, ltName, version string) (*ec2cp.LaunchTemplate, *ec2cp.LaunchTemplateVersion, error) {
	if ltID != "" {
		var lt ec2cp.LaunchTemplate
		if ok, _ := s.ec2Store.Get(ctx, sid, "launch_template", ltID, &lt); ok && (lt.AccountID == "" || lt.AccountID == acct) && (lt.Region == "" || lt.Region == reg) {
			ver, err := pickLTVersion(&lt, version)
			if err != nil {
				return nil, nil, err
			}
			return &lt, ver, nil
		}
		return nil, nil, fmt.Errorf("launch template not found: %s", ltID)
	}
	if ltName != "" {
		all, _ := ec2cp.ListTypedByAccount[ec2cp.LaunchTemplate](ctx, s.ec2Store, sid, acct, "launch_template")
		for i := range all {
			if all[i].Name == ltName && (all[i].Region == "" || all[i].Region == reg) {
				ver, err := pickLTVersion(&all[i], version)
				if err != nil {
					return nil, nil, err
				}
				return &all[i], ver, nil
			}
		}
		return nil, nil, fmt.Errorf("launch template not found: %s", ltName)
	}
	return nil, nil, fmt.Errorf("LaunchTemplate is required")
}

func (s *Service) addActivity(g *Group, cause, desc string) {
	act := ScalingActivity{
		ActivityID:  newHexID("act", 6),
		Cause:       cause,
		Description: desc,
		StatusCode:  "Successful",
		StartTime:   time.Now().UTC().Format(time.RFC3339),
	}
	g.Activities = append([]ScalingActivity{act}, g.Activities...)
	if len(g.Activities) > maxActivity {
		g.Activities = g.Activities[:maxActivity]
	}
}

func (s *Service) reconcileCapacity(ctx context.Context, sid string, g *Group, cause string) error {
	live := make([]ec2cp.Instance, 0, len(g.InstanceIDs))
	liveIDs := make([]string, 0, len(g.InstanceIDs))
	for _, id := range g.InstanceIDs {
		var inst ec2cp.Instance
		if ok, _ := s.ec2Store.Get(ctx, sid, "instance", id, &inst); ok && inst.State != "terminated" {
			live = append(live, inst)
			liveIDs = append(liveIDs, inst.ID)
		}
	}
	g.InstanceIDs = liveIDs

	if len(live) < g.DesiredCapacity && !slices.Contains(g.SuspendedProcesses, "Launch") {
		_, ver, err := s.resolveLT(ctx, sid, g.AccountID, g.Region, g.LaunchTemplateID, g.LaunchTemplateName, g.LaunchTemplateVersion)
		if err != nil {
			return err
		}
		need := g.DesiredCapacity - len(live)
		var created []ec2cp.Instance
		rollback := func() {
			for _, ci := range created {
				if s.tgReg != nil {
					for _, tgARN := range g.TargetGroupARNs {
						_ = s.tgReg.DeregisterASGInstance(ctx, sid, g.AccountID, g.Region, tgARN, ci.ID, ci.PrivateIP)
					}
				}
				_ = s.ec2Store.Delete(ctx, sid, "instance", ci.ID)
			}
			g.InstanceIDs = liveIDs
		}
		for i := 0; i < need; i++ {
			if len(g.SubnetIDs) == 0 {
				rollback()
				return fmt.Errorf("no subnets configured for Auto Scaling group %s", g.Name)
			}
			subID := g.SubnetIDs[(len(live)+i)%len(g.SubnetIDs)]
			var sub ec2cp.Subnet
			if ok, _ := s.ec2Store.Get(ctx, sid, "subnet", subID, &sub); !ok {
				rollback()
				return fmt.Errorf("subnet not found: %s", subID)
			}
			used := s.ec2Store.UsedSubnetIPs(ctx, sid, subID)
			privIP, err := ec2cp.AllocateNextIP(sub.CidrBlock, used)
			if err != nil {
				rollback()
				return err
			}
			tags := map[string]string{
				"Name":                      g.Name,
				"aws:autoscaling:groupName": g.Name,
			}
			sgs := append([]string(nil), ver.SecurityGroupIDs...)
			if len(sgs) == 0 {
				allSGs, _ := ec2cp.ListTypedByAccount[ec2cp.SecurityGroup](ctx, s.ec2Store, sid, g.AccountID, "sg")
				for _, sg := range allSGs {
					if sg.VpcID == sub.VpcID && sg.Name == "default" {
						sgs = []string{sg.ID}
						break
					}
				}
			}
			profileARN := strings.TrimSpace(ver.IamInstanceProfile)
			if profileARN != "" && !strings.HasPrefix(profileARN, "arn:") {
				profileARN = fmt.Sprintf("arn:aws:iam::%s:instance-profile/%s", g.AccountID, strings.TrimPrefix(profileARN, "/"))
			}
			pubIP := ""
			if sub.MapPublicIPOnLaunch {
				pubIP = fmt.Sprintf("198.51.100.%d", 10+len(g.InstanceIDs)%240)
			}
			inst := ec2cp.Instance{
				ID:                    newHexID("i", 4),
				AccountID:             g.AccountID,
				Region:                g.Region,
				VpcID:                 sub.VpcID,
				SubnetID:              sub.ID,
				AvailabilityZone:      sub.AvailabilityZone,
				ImageID:               ver.ImageID,
				InstanceType:          ver.InstanceType,
				KeyName:               ver.KeyName,
				PrivateIP:             privIP,
				PublicIP:              pubIP,
				SecurityGroupIDs:      sgs,
				IamInstanceProfileARN: profileARN,
				UserData:              ver.UserData,
				HttpTokens:            "required",
				State:                 "running",
				LaunchTime:            time.Now().UTC().Format(time.RFC3339Nano),
				Tags:                  tags,
			}
			if err := s.ec2Store.Put(ctx, sid, g.AccountID, g.Region, "instance", inst.ID, inst); err != nil {
				rollback()
				return err
			}
			created = append(created, inst)
			g.InstanceIDs = append(g.InstanceIDs, inst.ID)
			if s.tgReg != nil {
				for _, tgARN := range g.TargetGroupARNs {
					if err := s.tgReg.RegisterASGInstance(ctx, sid, g.AccountID, g.Region, tgARN, inst.ID, inst.PrivateIP); err != nil {
						rollback()
						return fmt.Errorf("failed to register instance %s with target group %s: %w", inst.ID, tgARN, err)
					}
				}
			}
			s.addActivity(g, cause, "Launching a new EC2 instance: "+inst.ID)
		}
		s.triggerReconcile(sid)
	} else if len(live) > g.DesiredCapacity && !slices.Contains(g.SuspendedProcesses, "Terminate") {
		drop := len(live) - g.DesiredCapacity
		keptIDs := make([]string, 0, len(live))
		dropped := 0
		for i := len(live) - 1; i >= 0; i-- {
			victim := live[i]
			if dropped < drop && !g.ProtectedInstances[victim.ID] {
				victim.State = "terminated"
				_ = s.ec2Store.Put(ctx, sid, g.AccountID, g.Region, "instance", victim.ID, victim)
				if s.tgReg != nil {
					for _, tgARN := range g.TargetGroupARNs {
						_ = s.tgReg.DeregisterASGInstance(ctx, sid, g.AccountID, g.Region, tgARN, victim.ID, victim.PrivateIP)
					}
				}
				s.addActivity(g, cause, "Terminating EC2 instance: "+victim.ID)
				dropped++
			} else {
				keptIDs = append(keptIDs, victim.ID)
			}
		}
		slices.Reverse(keptIDs)
		g.InstanceIDs = keptIDs
		if dropped > 0 {
			s.triggerReconcile(sid)
		}
	}
	return nil
}

func (s *Service) loadOwnedGroup(ctx context.Context, sid, acct, reg, name string) (*Group, bool) {
	var g Group
	ok, err := s.ec2Store.Get(ctx, sid, asgKind, asgKey(acct, reg, name), &g)
	if err != nil || !ok || g.AccountID != acct || g.Region != reg {
		return nil, false
	}
	return &g, true
}

func parseTimestamp(ts string) time.Time {
	if ts == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, ts); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, ts); err == nil {
		return t
	}
	return time.Time{}
}

func (s *Service) gracePeriodElapsed(inst ec2cp.Instance, g Group, now time.Time) bool {
	if g.HealthCheckGracePeriod <= 0 {
		return true
	}
	launched := parseTimestamp(inst.LaunchTime)
	if launched.IsZero() {
		launched = parseTimestamp(g.CreatedAt)
	}
	if launched.IsZero() {
		return true
	}
	return now.Sub(launched) >= time.Duration(g.HealthCheckGracePeriod)*time.Second
}

// ReconcileNow runs one synchronous self-healing pass across all ASGs in sid.
func (s *Service) ReconcileNow(ctx context.Context, sid string) {
	if s.ec2Store == nil || s.isStopped(sid) || ctx.Err() != nil {
		return
	}
	type asgChange struct{ acct, reg, op string }
	var changes []asgChange
	defer func() {
		for _, ch := range changes {
			s.notifyStateChange(sid, ch.acct, ch.reg, ch.op)
		}
	}()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.isStopped(sid) || ctx.Err() != nil {
		return
	}
	hc := s.getHealthChecker()
	now := time.Now().UTC()
	groups, err := ec2cp.ListTyped[Group](ctx, s.ec2Store, sid, asgKind)
	if err != nil {
		return
	}
	for _, g := range groups {
		if s.isStopped(sid) || ctx.Err() != nil {
			return
		}
		changed := false
		// Snapshot ELB target health per attached TG if HealthCheckType == ELB.
		unhealthyTargets := map[string]bool{}
		if g.HealthCheckType == "ELB" && len(g.TargetGroupARNs) > 0 && hc != nil {
			for _, tgARN := range g.TargetGroupARNs {
				descs, err := hc.CheckTargetGroupHealth(ctx, sid, g.AccountID, g.Region, tgARN)
				if err != nil {
					continue
				}
				for _, d := range descs {
					if strings.EqualFold(d.State, "unhealthy") {
						unhealthyTargets[d.TargetID] = true
					}
				}
			}
		}

		keptIDs := make([]string, 0, len(g.InstanceIDs))
		for _, id := range g.InstanceIDs {
			var inst ec2cp.Instance
			ok, _ := s.ec2Store.Get(ctx, sid, "instance", id, &inst)
			replaceReason := ""
			if !ok {
				replaceReason = "Instance missing"
			} else if inst.State == "terminated" || inst.State == "stopped" {
				replaceReason = fmt.Sprintf("EC2 instance %s state is %s", id, inst.State)
			} else if g.UnhealthyInstances[id] {
				replaceReason = fmt.Sprintf("Instance %s marked Unhealthy", id)
			} else if g.HealthCheckType == "ELB" && len(unhealthyTargets) > 0 && s.gracePeriodElapsed(inst, g, now) {
				if unhealthyTargets[inst.ID] || (inst.PrivateIP != "" && unhealthyTargets[inst.PrivateIP]) {
					replaceReason = fmt.Sprintf("Instance %s failed ELB health check", id)
				}
			}
			if replaceReason != "" {
				changed = true
				if ok && inst.State != "terminated" {
					inst.State = "terminated"
					_ = s.ec2Store.Put(ctx, sid, g.AccountID, g.Region, "instance", inst.ID, inst)
				}
				if s.tgReg != nil {
					for _, tgARN := range g.TargetGroupARNs {
						_ = s.tgReg.DeregisterASGInstance(ctx, sid, g.AccountID, g.Region, tgARN, id, inst.PrivateIP)
					}
				}
				delete(g.UnhealthyInstances, id)
				s.addActivity(&g, replaceReason, "Terminating unhealthy EC2 instance: "+id)
				changes = append(changes, asgChange{acct: g.AccountID, reg: g.Region, op: "TerminateInstance"})
				continue
			}
			keptIDs = append(keptIDs, id)
		}
		if len(keptIDs) != len(g.InstanceIDs) {
			changed = true
			g.InstanceIDs = keptIDs
		}
		if len(g.InstanceIDs) < g.DesiredCapacity {
			changed = true
			before := len(g.InstanceIDs)
			_ = s.reconcileCapacity(ctx, sid, &g, "Self-healing replaced unhealthy or terminated instance(s).")
			if len(g.InstanceIDs) > before {
				changes = append(changes, asgChange{acct: g.AccountID, reg: g.Region, op: "LaunchInstances"})
			}
		} else if len(g.InstanceIDs) > g.DesiredCapacity {
			changed = true
			before := len(g.InstanceIDs)
			_ = s.reconcileCapacity(ctx, sid, &g, "Self-healing reconciled capacity.")
			if len(g.InstanceIDs) < before {
				changes = append(changes, asgChange{acct: g.AccountID, reg: g.Region, op: "TerminateInstances"})
			}
		}
		if changed {
			_ = s.ec2Store.Put(ctx, sid, g.AccountID, g.Region, asgKind, asgKey(g.AccountID, g.Region, g.Name), g)
		}
	}
}

func (s *Service) findOwnedGroupByInstance(ctx context.Context, sid, acct, reg, instID string) (*Group, bool) {
	all, err := ec2cp.ListTypedByAccount[Group](ctx, s.ec2Store, sid, acct, asgKind)
	if err != nil {
		return nil, false
	}
	for i := range all {
		if all[i].Region != reg {
			continue
		}
		if slices.Contains(all[i].InstanceIDs, instID) {
			cp := all[i]
			return &cp, true
		}
	}
	return nil, false
}

func (s *Service) ensureTargetTrackingAlarm(ctx context.Context, sid, acct, reg string, caller *sts.CallerIdentity, g *Group, pol *ScalingPolicy) (string, error) {
	alarmName := fmt.Sprintf("TargetTracking-%s-AlarmHigh-%s", g.Name, pol.PolicyName)
	s.cbMu.RLock()
	hook := s.alarmHook
	gw := s.gw
	s.cbMu.RUnlock()
	if hook != nil {
		return hook(ctx, sid, acct, reg, alarmName, g, pol)
	}
	alarmARN := fmt.Sprintf("arn:aws:cloudwatch:%s:%s:alarm:%s", reg, acct, alarmName)
	if gw == nil || caller == nil || caller.AccessKeyID == "" || pol.TargetTrackingConfiguration == nil {
		return alarmARN, nil
	}
	tt := pol.TargetTrackingConfiguration
	namespace := "AWS/EC2"
	metricName := "CPUUtilization"
	stat := "Average"
	if tt.PredefinedMetricSpecification != nil {
		switch tt.PredefinedMetricSpecification.PredefinedMetricType {
		case "ASGAverageCPUUtilization":
			namespace, metricName = "AWS/EC2", "CPUUtilization"
		case "ALBRequestCountPerTarget":
			namespace, metricName = "AWS/ApplicationELB", "RequestCountPerTarget"
		case "ASGAverageNetworkIn":
			namespace, metricName = "AWS/EC2", "NetworkIn"
		case "ASGAverageNetworkOut":
			namespace, metricName = "AWS/EC2", "NetworkOut"
		}
	} else if tt.CustomizedMetricSpecification != nil {
		if tt.CustomizedMetricSpecification.Namespace != "" {
			namespace = tt.CustomizedMetricSpecification.Namespace
		}
		if tt.CustomizedMetricSpecification.MetricName != "" {
			metricName = tt.CustomizedMetricSpecification.MetricName
		}
		if tt.CustomizedMetricSpecification.Statistic != "" {
			stat = tt.CustomizedMetricSpecification.Statistic
		}
	}
	form := url.Values{
		"Action":                       {"PutMetricAlarm"},
		"Version":                      {"2010-08-01"},
		"AlarmName":                    {alarmName},
		"Namespace":                    {namespace},
		"MetricName":                   {metricName},
		"Statistic":                    {stat},
		"Period":                       {"60"},
		"EvaluationPeriods":            {"3"},
		"Threshold":                    {strconv.FormatFloat(tt.TargetValue, 'f', -1, 64)},
		"ComparisonOperator":           {"GreaterThanThreshold"},
		"Dimensions.member.1.Name":     {"AutoScalingGroupName"},
		"Dimensions.member.1.Value":    {g.Name},
		"AlarmActions.member.1":        {pol.PolicyARN},
	}
	body := []byte(form.Encode())
	req, err := http.NewRequestWithContext(gateway.WithInternalCall(ctx), http.MethodPost, "/", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if caller.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", caller.SessionToken)
	}
	gateway.SignRequestV4(req, body, caller.AccessKeyID, caller.SecretAccessKey, reg, "monitoring", time.Now().UTC())
	rr := httptest.NewRecorder()
	gw.ServeHTTP(rr, req)
	if rr.Code < 200 || rr.Code >= 300 {
		msg := strings.TrimSpace(rr.Body.String())
		if len(msg) > 256 {
			msg = msg[:256]
		}
		return "", fmt.Errorf("PutMetricAlarm failed with status %d: %s", rr.Code, msg)
	}
	return alarmARN, nil
}

func (s *Service) deleteTargetTrackingAlarm(ctx context.Context, reg string, caller *sts.CallerIdentity, alarmARN string) {
	if alarmARN == "" {
		return
	}
	s.cbMu.RLock()
	gw := s.gw
	s.cbMu.RUnlock()
	if gw == nil || caller == nil || caller.AccessKeyID == "" {
		return
	}
	const marker = ":alarm:"
	idx := strings.Index(alarmARN, marker)
	if idx < 0 {
		return
	}
	alarmName := alarmARN[idx+len(marker):]
	if alarmName == "" {
		return
	}
	form := url.Values{
		"Action":              {"DeleteAlarms"},
		"Version":             {"2010-08-01"},
		"AlarmNames.member.1": {alarmName},
	}
	body := []byte(form.Encode())
	req, err := http.NewRequestWithContext(gateway.WithInternalCall(ctx), http.MethodPost, "/", bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if caller.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", caller.SessionToken)
	}
	gateway.SignRequestV4(req, body, caller.AccessKeyID, caller.SecretAccessKey, reg, "monitoring", time.Now().UTC())
	rr := httptest.NewRecorder()
	gw.ServeHTTP(rr, req)
}

func (s *Service) checkCooldown(g *Group, pol *ScalingPolicy) error {
	cd := pol.Cooldown
	if cd <= 0 {
		cd = g.DefaultCooldown
	}
	if cd <= 0 {
		return nil
	}
	last := parseTimestamp(g.LastScaleTime)
	if last.IsZero() {
		return nil
	}
	if time.Since(last) < time.Duration(cd)*time.Second {
		return fmt.Errorf("scaling activity suppressed: cooldown active for %s", g.Name)
	}
	return nil
}

func (s *Service) applyScalingPolicy(ctx context.Context, sid string, g *Group, found *ScalingPolicy, cause string, honorCooldown bool) error {
	if honorCooldown {
		if err := s.checkCooldown(g, found); err != nil {
			return err
		}
	}
	next := g.DesiredCapacity
	switch found.AdjustmentType {
	case "ExactCapacity":
		next = found.ScalingAdjustment
	case "PercentChangeInCapacity":
		delta := int(math.Round(float64(g.DesiredCapacity) * float64(found.ScalingAdjustment) / 100.0))
		next = g.DesiredCapacity + delta
	default:
		next = g.DesiredCapacity + found.ScalingAdjustment
	}
	if next < g.MinSize {
		next = g.MinSize
	}
	if next > g.MaxSize {
		next = g.MaxSize
	}
	g.DesiredCapacity = next
	g.LastScaleTime = time.Now().UTC().Format(time.RFC3339Nano)
	if cause == "" {
		cause = fmt.Sprintf("Policy %s executed; desired capacity=%d.", found.PolicyName, next)
	}
	if err := s.reconcileCapacity(ctx, sid, g, cause); err != nil {
		return err
	}
	return s.ec2Store.Put(ctx, sid, g.AccountID, g.Region, asgKind, asgKey(g.AccountID, g.Region, g.Name), *g)
}

// ExecutePolicyByARN executes an Auto Scaling policy identified by its PolicyARN within the given account and region.
func (s *Service) ExecutePolicyByARN(ctx context.Context, sid, acct, reg, policyARN, cause string) error {
	if s.ec2Store == nil || policyARN == "" || acct == "" || reg == "" {
		return fmt.Errorf("invalid scaling policy request")
	}
	var scaled bool
	defer func() {
		if scaled {
			s.notifyStateChange(sid, acct, reg, "ExecutePolicy")
		}
	}()
	s.mu.Lock()
	defer s.mu.Unlock()

	var polReg, polAcct, asgName, polName string
	parts := strings.Split(policyARN, ":")
	if len(parts) < 8 || parts[0] != "arn" || parts[2] != "autoscaling" {
		return fmt.Errorf("invalid scaling policy ARN: %s", policyARN)
	}
	polReg = parts[3]
	polAcct = parts[4]
	if polAcct != acct || polReg != reg {
		return fmt.Errorf("cross-account or cross-region scaling policy denied: %s (expected %s/%s)", policyARN, acct, reg)
	}
	for _, seg := range parts[5:] {
		if strings.HasPrefix(seg, "autoScalingGroupName/") {
			asgName = strings.TrimPrefix(seg, "autoScalingGroupName/")
		} else if strings.HasPrefix(seg, "policyName/") {
			polName = strings.TrimPrefix(seg, "policyName/")
		}
	}
	if asgName == "" {
		return fmt.Errorf("scaling policy ARN missing group name: %s", policyARN)
	}
	if g, ok := s.loadOwnedGroup(ctx, sid, acct, reg, asgName); ok {
		for i := range g.Policies {
			if g.Policies[i].PolicyARN == policyARN || (polName != "" && g.Policies[i].PolicyName == polName) {
				err := s.applyScalingPolicy(ctx, sid, g, &g.Policies[i], cause, true)
				if err == nil {
					scaled = true
				}
				return err
			}
		}
	}
	return fmt.Errorf("scaling policy not found in %s/%s: %s", acct, reg, policyARN)
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if s.ec2Store == nil || caller == nil || p == nil {
		return false
	}
	if err := r.ParseForm(); err != nil {
		return false
	}
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	reg := p.Region
	f := r.Form

	s.mu.Lock()
	defer s.mu.Unlock()

	switch p.Operation {
	case "CreateAutoScalingGroup":
		name := strings.TrimSpace(f.Get("AutoScalingGroupName"))
		if name == "" {
			writeASGError(w, http.StatusBadRequest, "ValidationError", "AutoScalingGroupName is required")
			return true
		}
		if _, exists := s.loadOwnedGroup(ctx, sid, acct, reg, name); exists {
			writeASGError(w, http.StatusBadRequest, "AlreadyExists", "AutoScalingGroup by this name already exists: "+name)
			return true
		}
		minSz, err1 := strconv.Atoi(f.Get("MinSize"))
		maxSz, err2 := strconv.Atoi(f.Get("MaxSize"))
		if err1 != nil || err2 != nil || minSz < 0 || maxSz < minSz || maxSz > maxASGCap {
			writeASGError(w, http.StatusBadRequest, "ValidationError", fmt.Sprintf("MinSize/MaxSize invalid (must satisfy 0 <= MinSize <= MaxSize <= %d)", maxASGCap))
			return true
		}
		desired := minSz
		if rawD := f.Get("DesiredCapacity"); rawD != "" {
			d, err := strconv.Atoi(rawD)
			if err != nil || d < minSz || d > maxSz {
				writeASGError(w, http.StatusBadRequest, "ValidationError", "DesiredCapacity must be between MinSize and MaxSize")
				return true
			}
			desired = d
		}
		ver := strings.TrimSpace(f.Get("LaunchTemplate.Version"))
		if ver == "" {
			ver = "$Latest"
		}
		lt, _, err := s.resolveLT(ctx, sid, acct, reg, f.Get("LaunchTemplate.LaunchTemplateId"), f.Get("LaunchTemplate.LaunchTemplateName"), ver)
		if err != nil {
			writeASGError(w, http.StatusBadRequest, "ValidationError", err.Error())
			return true
		}
		var subIDs []string
		vpcID := ""
		for _, raw := range strings.Split(f.Get("VPCZoneIdentifier"), ",") {
			subID := strings.TrimSpace(raw)
			if subID == "" {
				continue
			}
			var sub ec2cp.Subnet
			if ok, _ := s.ec2Store.Get(ctx, sid, "subnet", subID, &sub); !ok || (sub.AccountID != "" && sub.AccountID != acct) || (reg != "" && sub.Region != "" && sub.Region != reg) {
				writeASGError(w, http.StatusBadRequest, "ValidationError", "subnet not found in account/region: "+subID)
				return true
			}
			if vpcID == "" {
				vpcID = sub.VpcID
			} else if sub.VpcID != vpcID {
				writeASGError(w, http.StatusBadRequest, "ValidationError", "all subnets must belong to the same VPC")
				return true
			}
			subIDs = append(subIDs, subID)
		}
		if len(subIDs) == 0 {
			writeASGError(w, http.StatusBadRequest, "ValidationError", "VPCZoneIdentifier is required")
			return true
		}
		tgARNs := parseMembers(f, "TargetGroupARNs.member.")
		if s.tgReg != nil {
			for _, tg := range tgARNs {
				if err := s.tgReg.ValidateTargetGroup(ctx, sid, acct, reg, tg); err != nil {
					writeASGError(w, http.StatusBadRequest, "ValidationError", err.Error())
					return true
				}
			}
		}
		hcType := strings.TrimSpace(f.Get("HealthCheckType"))
		if hcType == "" {
			hcType = "EC2"
		}
		if hcType != "EC2" && hcType != "ELB" {
			writeASGError(w, http.StatusBadRequest, "ValidationError", "HealthCheckType must be EC2 or ELB")
			return true
		}
		grace, _ := strconv.Atoi(f.Get("HealthCheckGracePeriod"))
		defCD, _ := strconv.Atoi(f.Get("DefaultCooldown"))
		if defCD < 0 {
			defCD = 0
		}
		g := Group{
			Name:                   name,
			ARN:                    fmt.Sprintf("arn:aws:autoscaling:%s:%s:autoScalingGroup:%s:autoScalingGroupName/%s", reg, acct, newHexID("asg", 4), name),
			AccountID:              acct,
			Region:                 reg,
			LaunchTemplateID:       lt.ID,
			LaunchTemplateName:     lt.Name,
			LaunchTemplateVersion:  ver,
			MinSize:                minSz,
			MaxSize:                maxSz,
			DesiredCapacity:        desired,
			DefaultCooldown:        defCD,
			SubnetIDs:              subIDs,
			TargetGroupARNs:        tgARNs,
			HealthCheckType:        hcType,
			HealthCheckGracePeriod: grace,
			CreatedAt:              time.Now().UTC().Format(time.RFC3339),
		}
		if err := s.reconcileCapacity(ctx, sid, &g, fmt.Sprintf("At %s a user request created an AutoScalingGroup with desired capacity %d.", g.CreatedAt, g.DesiredCapacity)); err != nil {
			writeASGError(w, http.StatusBadRequest, "ValidationError", err.Error())
			return true
		}
		if err := s.ec2Store.Put(ctx, sid, acct, reg, asgKind, asgKey(acct, reg, g.Name), g); err != nil {
			writeASGError(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		writeASGXML(w, http.StatusOK, fmt.Sprintf(`<CreateAutoScalingGroupResponse xmlns="%s"><ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata></CreateAutoScalingGroupResponse>`, xmlNS, newHexID("req", 6)))
		return true

	case "DescribeAutoScalingGroups":
		wantNames := parseMembers(f, "AutoScalingGroupNames.member.")
		all, _ := ec2cp.ListTypedByAccount[Group](ctx, s.ec2Store, sid, acct, asgKind)
		sort.Slice(all, func(i, j int) bool { return all[i].Name < all[j].Name })
		var items strings.Builder
		for _, g := range all {
			if g.Region != reg {
				continue
			}
			if len(wantNames) > 0 && !slices.Contains(wantNames, g.Name) {
				continue
			}
			var instXML strings.Builder
			for _, id := range g.InstanceIDs {
				var inst ec2cp.Instance
				if ok, _ := s.ec2Store.Get(ctx, sid, "instance", id, &inst); !ok || inst.State == "terminated" {
					continue
				}
				hs := "Healthy"
				if g.UnhealthyInstances[id] {
					hs = "Unhealthy"
				}
				fmt.Fprintf(&instXML, `<member><InstanceId>%s</InstanceId><InstanceType>%s</InstanceType><AvailabilityZone>%s</AvailabilityZone><LifecycleState>InService</LifecycleState><HealthStatus>%s</HealthStatus><ProtectedFromScaleIn>%t</ProtectedFromScaleIn><LaunchTemplate><LaunchTemplateId>%s</LaunchTemplateId><LaunchTemplateName>%s</LaunchTemplateName><Version>%s</Version></LaunchTemplate></member>`,
					xmlEsc(inst.ID), xmlEsc(inst.InstanceType), xmlEsc(inst.AvailabilityZone), hs, g.ProtectedInstances[id], xmlEsc(g.LaunchTemplateID), xmlEsc(g.LaunchTemplateName), xmlEsc(g.LaunchTemplateVersion))
			}
			var tgXML strings.Builder
			for _, tg := range g.TargetGroupARNs {
				fmt.Fprintf(&tgXML, `<member>%s</member>`, xmlEsc(tg))
			}
			var spXML strings.Builder
			for _, pr := range g.SuspendedProcesses {
				fmt.Fprintf(&spXML, `<member><ProcessName>%s</ProcessName></member>`, xmlEsc(pr))
			}
			fmt.Fprintf(&items, `<member><AutoScalingGroupName>%s</AutoScalingGroupName><AutoScalingGroupARN>%s</AutoScalingGroupARN><LaunchTemplate><LaunchTemplateId>%s</LaunchTemplateId><LaunchTemplateName>%s</LaunchTemplateName><Version>%s</Version></LaunchTemplate><MinSize>%d</MinSize><MaxSize>%d</MaxSize><DesiredCapacity>%d</DesiredCapacity><DefaultCooldown>%d</DefaultCooldown><VPCZoneIdentifier>%s</VPCZoneIdentifier><HealthCheckType>%s</HealthCheckType><HealthCheckGracePeriod>%d</HealthCheckGracePeriod><CreatedTime>%s</CreatedTime><TargetGroupARNs>%s</TargetGroupARNs><SuspendedProcesses>%s</SuspendedProcesses><Instances>%s</Instances></member>`,
				xmlEsc(g.Name), xmlEsc(g.ARN), xmlEsc(g.LaunchTemplateID), xmlEsc(g.LaunchTemplateName), xmlEsc(g.LaunchTemplateVersion),
				g.MinSize, g.MaxSize, g.DesiredCapacity, g.DefaultCooldown, xmlEsc(strings.Join(g.SubnetIDs, ",")), xmlEsc(g.HealthCheckType), g.HealthCheckGracePeriod, xmlEsc(g.CreatedAt), tgXML.String(), spXML.String(), instXML.String())
		}
		writeASGXML(w, http.StatusOK, fmt.Sprintf(`<DescribeAutoScalingGroupsResponse xmlns="%s"><DescribeAutoScalingGroupsResult><AutoScalingGroups>%s</AutoScalingGroups></DescribeAutoScalingGroupsResult></DescribeAutoScalingGroupsResponse>`, xmlNS, items.String()))
		return true

	case "UpdateAutoScalingGroup":
		name := strings.TrimSpace(f.Get("AutoScalingGroupName"))
		g, ok := s.loadOwnedGroup(ctx, sid, acct, reg, name)
		if !ok {
			writeASGError(w, http.StatusBadRequest, "ValidationError", "AutoScalingGroup name not found: "+name)
			return true
		}
		if raw := f.Get("MinSize"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
				g.MinSize = n
			}
		}
		if raw := f.Get("MaxSize"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n <= maxASGCap {
				g.MaxSize = n
			} else {
				writeASGError(w, http.StatusBadRequest, "ValidationError", fmt.Sprintf("MaxSize must be <= %d", maxASGCap))
				return true
			}
		}
		if g.MaxSize < g.MinSize {
			writeASGError(w, http.StatusBadRequest, "ValidationError", "MaxSize must be >= MinSize")
			return true
		}
		if raw := f.Get("DesiredCapacity"); raw != "" {
			d, err := strconv.Atoi(raw)
			if err != nil || d < g.MinSize || d > g.MaxSize {
				writeASGError(w, http.StatusBadRequest, "ValidationError", "DesiredCapacity must be between MinSize and MaxSize")
				return true
			}
			g.DesiredCapacity = d
		} else if g.DesiredCapacity < g.MinSize {
			g.DesiredCapacity = g.MinSize
		} else if g.DesiredCapacity > g.MaxSize {
			g.DesiredCapacity = g.MaxSize
		}
		if raw := f.Get("HealthCheckType"); raw != "" {
			g.HealthCheckType = raw
		}
		if raw := f.Get("HealthCheckGracePeriod"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
				g.HealthCheckGracePeriod = n
			}
		}
		if raw := f.Get("DefaultCooldown"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
				g.DefaultCooldown = n
			}
		}
		if err := s.reconcileCapacity(ctx, sid, g, "UpdateAutoScalingGroup reconciled desired capacity."); err != nil {
			writeASGError(w, http.StatusBadRequest, "ValidationError", err.Error())
			return true
		}
		_ = s.ec2Store.Put(ctx, sid, acct, reg, asgKind, asgKey(acct, reg, g.Name), *g)
		writeASGXML(w, http.StatusOK, fmt.Sprintf(`<UpdateAutoScalingGroupResponse xmlns="%s"></UpdateAutoScalingGroupResponse>`, xmlNS))
		return true

	case "SetDesiredCapacity":
		name := strings.TrimSpace(f.Get("AutoScalingGroupName"))
		g, ok := s.loadOwnedGroup(ctx, sid, acct, reg, name)
		if !ok {
			writeASGError(w, http.StatusBadRequest, "ValidationError", "AutoScalingGroup name not found: "+name)
			return true
		}
		d, err := strconv.Atoi(f.Get("DesiredCapacity"))
		if err != nil || d < g.MinSize || d > g.MaxSize {
			writeASGError(w, http.StatusBadRequest, "ValidationError", "DesiredCapacity must be between MinSize and MaxSize")
			return true
		}
		g.DesiredCapacity = d
		if err := s.reconcileCapacity(ctx, sid, g, fmt.Sprintf("SetDesiredCapacity changed desired capacity to %d.", d)); err != nil {
			writeASGError(w, http.StatusBadRequest, "ValidationError", err.Error())
			return true
		}
		_ = s.ec2Store.Put(ctx, sid, acct, reg, asgKind, asgKey(acct, reg, g.Name), *g)
		writeASGXML(w, http.StatusOK, fmt.Sprintf(`<SetDesiredCapacityResponse xmlns="%s"></SetDesiredCapacityResponse>`, xmlNS))
		return true

	case "DeleteAutoScalingGroup":
		name := strings.TrimSpace(f.Get("AutoScalingGroupName"))
		g, ok := s.loadOwnedGroup(ctx, sid, acct, reg, name)
		if !ok {
			writeASGError(w, http.StatusBadRequest, "ValidationError", "AutoScalingGroup name not found: "+name)
			return true
		}
		force := strings.EqualFold(f.Get("ForceDelete"), "true")
		if !force && len(g.InstanceIDs) > 0 {
			writeASGError(w, http.StatusBadRequest, "ResourceInUse", "You cannot delete an AutoScalingGroup while there are instances or pending Spot instance request(s) still in the group.")
			return true
		}
		g.DesiredCapacity = 0
		_ = s.reconcileCapacity(ctx, sid, g, "Deleting AutoScalingGroup.")
		var alarmsToDelete []string
		for _, pol := range g.Policies {
			if pol.AlarmARN != "" {
				alarmsToDelete = append(alarmsToDelete, pol.AlarmARN)
			}
		}
		_ = s.ec2Store.Delete(ctx, sid, asgKind, asgKey(acct, reg, g.Name))
		for _, alarmARN := range alarmsToDelete {
			s.deleteTargetTrackingAlarm(ctx, reg, caller, alarmARN)
		}
		writeASGXML(w, http.StatusOK, fmt.Sprintf(`<DeleteAutoScalingGroupResponse xmlns="%s"></DeleteAutoScalingGroupResponse>`, xmlNS))
		return true

	case "PutScalingPolicy":
		name := strings.TrimSpace(f.Get("AutoScalingGroupName"))
		g, ok := s.loadOwnedGroup(ctx, sid, acct, reg, name)
		if !ok {
			writeASGError(w, http.StatusBadRequest, "ValidationError", "AutoScalingGroup name not found: "+name)
			return true
		}
		pName := strings.TrimSpace(f.Get("PolicyName"))
		if pName == "" {
			writeASGError(w, http.StatusBadRequest, "ValidationError", "PolicyName is required")
			return true
		}
		pType := strings.TrimSpace(f.Get("PolicyType"))
		if pType == "" {
			pType = "SimpleScaling"
		}
		adj, _ := strconv.Atoi(f.Get("ScalingAdjustment"))
		cd, _ := strconv.Atoi(f.Get("Cooldown"))
		pol := ScalingPolicy{
			PolicyName:        pName,
			PolicyARN:         fmt.Sprintf("arn:aws:autoscaling:%s:%s:scalingPolicy:%s:autoScalingGroupName/%s:policyName/%s", reg, acct, newHexID("pol", 4), g.Name, pName),
			PolicyType:        pType,
			AdjustmentType:    f.Get("AdjustmentType"),
			ScalingAdjustment: adj,
			Cooldown:          cd,
			TargetValue:       f.Get("TargetTrackingConfiguration.TargetValue"),
		}
		if pType == "TargetTrackingScaling" {
			tv, err := strconv.ParseFloat(strings.TrimSpace(f.Get("TargetTrackingConfiguration.TargetValue")), 64)
			if err != nil || tv <= 0 || math.IsNaN(tv) || math.IsInf(tv, 0) {
				writeASGError(w, http.StatusBadRequest, "ValidationError", "TargetTrackingConfiguration.TargetValue must be a positive number")
				return true
			}
			tt := &TargetTrackingConfig{
				TargetValue:    tv,
				DisableScaleIn: strings.EqualFold(f.Get("TargetTrackingConfiguration.DisableScaleIn"), "true"),
			}
			if pmt := strings.TrimSpace(f.Get("TargetTrackingConfiguration.PredefinedMetricSpecification.PredefinedMetricType")); pmt != "" {
				tt.PredefinedMetricSpecification = &TargetTrackingMetricSpec{
					PredefinedMetricType: pmt,
					ResourceLabel:        strings.TrimSpace(f.Get("TargetTrackingConfiguration.PredefinedMetricSpecification.ResourceLabel")),
				}
			}
			if mn := strings.TrimSpace(f.Get("TargetTrackingConfiguration.CustomizedMetricSpecification.MetricName")); mn != "" {
				tt.CustomizedMetricSpecification = &TargetTrackingMetricSpec{
					MetricName: mn,
					Namespace:  strings.TrimSpace(f.Get("TargetTrackingConfiguration.CustomizedMetricSpecification.Namespace")),
					Statistic:  strings.TrimSpace(f.Get("TargetTrackingConfiguration.CustomizedMetricSpecification.Statistic")),
				}
			}
			if tt.PredefinedMetricSpecification == nil && tt.CustomizedMetricSpecification == nil {
				writeASGError(w, http.StatusBadRequest, "ValidationError", "TargetTrackingConfiguration requires PredefinedMetricSpecification or CustomizedMetricSpecification")
				return true
			}
			pol.TargetTrackingConfiguration = tt
			if pol.AdjustmentType == "" {
				pol.AdjustmentType = "ChangeInCapacity"
			}
			if pol.ScalingAdjustment == 0 {
				pol.ScalingAdjustment = 1
			}
		}
		replaced := false
		for i := range g.Policies {
			if g.Policies[i].PolicyName == pName {
				pol.PolicyARN = g.Policies[i].PolicyARN
				g.Policies[i] = pol
				replaced = true
				break
			}
		}
		if pType == "TargetTrackingScaling" {
			alarmARN, err := s.ensureTargetTrackingAlarm(ctx, sid, acct, reg, caller, g, &pol)
			if err != nil {
				log.Printf("autoscaling: failed to ensure target tracking alarm for %s/%s: %v", g.Name, pol.PolicyName, err)
				pol.AlarmARN = ""
			} else {
				pol.AlarmARN = alarmARN
			}
			if replaced {
				for i := range g.Policies {
					if g.Policies[i].PolicyName == pName {
						g.Policies[i] = pol
						break
					}
				}
			}
		}
		if !replaced {
			g.Policies = append(g.Policies, pol)
		}
		_ = s.ec2Store.Put(ctx, sid, acct, reg, asgKind, asgKey(acct, reg, g.Name), *g)
		alarmsXML := ""
		if pol.AlarmARN != "" {
			alarmsXML = fmt.Sprintf(`<Alarms><member><AlarmARN>%s</AlarmARN><AlarmName>TargetTracking-%s-AlarmHigh-%s</AlarmName></member></Alarms>`, xmlEsc(pol.AlarmARN), xmlEsc(g.Name), xmlEsc(pol.PolicyName))
		}
		writeASGXML(w, http.StatusOK, fmt.Sprintf(`<PutScalingPolicyResponse xmlns="%s"><PutScalingPolicyResult><PolicyARN>%s</PolicyARN>%s</PutScalingPolicyResult></PutScalingPolicyResponse>`, xmlNS, xmlEsc(pol.PolicyARN), alarmsXML))
		return true

	case "DescribePolicies":
		name := strings.TrimSpace(f.Get("AutoScalingGroupName"))
		var groups []Group
		if name != "" {
			g, ok := s.loadOwnedGroup(ctx, sid, acct, reg, name)
			if !ok {
				writeASGError(w, http.StatusBadRequest, "ValidationError", "AutoScalingGroup name not found: "+name)
				return true
			}
			groups = []Group{*g}
		} else {
			all, _ := ec2cp.ListTypedByAccount[Group](ctx, s.ec2Store, sid, acct, asgKind)
			for _, g := range all {
				if g.Region == reg {
					groups = append(groups, g)
				}
			}
		}
		var items strings.Builder
		for _, g := range groups {
			for _, pol := range g.Policies {
				ttXML := ""
				if pol.TargetTrackingConfiguration != nil {
					tt := pol.TargetTrackingConfiguration
					var specXML string
					if tt.PredefinedMetricSpecification != nil {
						specXML = fmt.Sprintf(`<PredefinedMetricSpecification><PredefinedMetricType>%s</PredefinedMetricType><ResourceLabel>%s</ResourceLabel></PredefinedMetricSpecification>`,
							xmlEsc(tt.PredefinedMetricSpecification.PredefinedMetricType), xmlEsc(tt.PredefinedMetricSpecification.ResourceLabel))
					} else if tt.CustomizedMetricSpecification != nil {
						specXML = fmt.Sprintf(`<CustomizedMetricSpecification><MetricName>%s</MetricName><Namespace>%s</Namespace><Statistic>%s</Statistic></CustomizedMetricSpecification>`,
							xmlEsc(tt.CustomizedMetricSpecification.MetricName), xmlEsc(tt.CustomizedMetricSpecification.Namespace), xmlEsc(tt.CustomizedMetricSpecification.Statistic))
					}
					ttXML = fmt.Sprintf(`<TargetTrackingConfiguration>%s<TargetValue>%s</TargetValue><DisableScaleIn>%t</DisableScaleIn></TargetTrackingConfiguration>`,
						specXML, strconv.FormatFloat(tt.TargetValue, 'f', -1, 64), tt.DisableScaleIn)
				}
				alarmsXML := ""
				if pol.AlarmARN != "" {
					alarmsXML = fmt.Sprintf(`<Alarms><member><AlarmARN>%s</AlarmARN></member></Alarms>`, xmlEsc(pol.AlarmARN))
				}
				fmt.Fprintf(&items, `<member><AutoScalingGroupName>%s</AutoScalingGroupName><PolicyName>%s</PolicyName><PolicyARN>%s</PolicyARN><PolicyType>%s</PolicyType><AdjustmentType>%s</AdjustmentType><ScalingAdjustment>%d</ScalingAdjustment><Cooldown>%d</Cooldown>%s%s</member>`,
					xmlEsc(g.Name), xmlEsc(pol.PolicyName), xmlEsc(pol.PolicyARN), xmlEsc(pol.PolicyType), xmlEsc(pol.AdjustmentType), pol.ScalingAdjustment, pol.Cooldown, ttXML, alarmsXML)
			}
		}
		writeASGXML(w, http.StatusOK, fmt.Sprintf(`<DescribePoliciesResponse xmlns="%s"><DescribePoliciesResult><ScalingPolicies>%s</ScalingPolicies></DescribePoliciesResult></DescribePoliciesResponse>`, xmlNS, items.String()))
		return true

	case "ExecutePolicy":
		name := strings.TrimSpace(f.Get("AutoScalingGroupName"))
		pName := strings.TrimSpace(f.Get("PolicyName"))
		g, ok := s.loadOwnedGroup(ctx, sid, acct, reg, name)
		if !ok {
			writeASGError(w, http.StatusBadRequest, "ValidationError", "AutoScalingGroup name not found: "+name)
			return true
		}
		var found *ScalingPolicy
		for i := range g.Policies {
			if g.Policies[i].PolicyName == pName {
				found = &g.Policies[i]
				break
			}
		}
		if found == nil {
			writeASGError(w, http.StatusBadRequest, "ValidationError", "Policy name not found: "+pName)
			return true
		}
		honorCooldown := strings.EqualFold(f.Get("HonorCooldown"), "true")
		if err := s.applyScalingPolicy(ctx, sid, g, found, "", honorCooldown); err != nil {
			writeASGError(w, http.StatusBadRequest, "ValidationError", err.Error())
			return true
		}
		writeASGXML(w, http.StatusOK, fmt.Sprintf(`<ExecutePolicyResponse xmlns="%s"></ExecutePolicyResponse>`, xmlNS))
		return true

	case "TerminateInstanceInAutoScalingGroup":
		instID := strings.TrimSpace(f.Get("InstanceId"))
		if instID == "" {
			writeASGError(w, http.StatusBadRequest, "ValidationError", "InstanceId is required")
			return true
		}
		shouldDecrement := strings.EqualFold(f.Get("ShouldDecrementDesiredCapacity"), "true")
		gName := strings.TrimSpace(f.Get("AutoScalingGroupName"))
		var (
			g  *Group
			ok bool
		)
		if gName != "" {
			g, ok = s.loadOwnedGroup(ctx, sid, acct, reg, gName)
			if ok && !slices.Contains(g.InstanceIDs, instID) {
				ok = false
			}
		} else {
			g, ok = s.findOwnedGroupByInstance(ctx, sid, acct, reg, instID)
		}
		if !ok {
			writeASGError(w, http.StatusBadRequest, "ValidationError", "Instance "+instID+" is not part of an Auto Scaling group in this account/region")
			return true
		}
		if shouldDecrement && g.DesiredCapacity <= g.MinSize {
			writeASGError(w, http.StatusBadRequest, "ValidationError", fmt.Sprintf("Cannot decrement desired capacity below MinSize (%d) for AutoScalingGroup %s", g.MinSize, g.Name))
			return true
		}
		var inst ec2cp.Instance
		if iok, _ := s.ec2Store.Get(ctx, sid, "instance", instID, &inst); iok {
			inst.State = "terminated"
			_ = s.ec2Store.Put(ctx, sid, acct, reg, "instance", inst.ID, inst)
			if s.tgReg != nil {
				for _, tgARN := range g.TargetGroupARNs {
					_ = s.tgReg.DeregisterASGInstance(ctx, sid, acct, reg, tgARN, instID, inst.PrivateIP)
				}
			}
		}
		nextIDs := make([]string, 0, len(g.InstanceIDs))
		for _, id := range g.InstanceIDs {
			if id != instID {
				nextIDs = append(nextIDs, id)
			}
		}
		g.InstanceIDs = nextIDs
		delete(g.UnhealthyInstances, instID)
		if shouldDecrement {
			g.DesiredCapacity--
		}
		cause := fmt.Sprintf("Instance %s terminated via TerminateInstanceInAutoScalingGroup (decrement=%t).", instID, shouldDecrement)
		s.addActivity(g, cause, "Terminating EC2 instance: "+instID)
		act := g.Activities[0]
		if !shouldDecrement {
			if err := s.reconcileCapacity(ctx, sid, g, "Replacing terminated instance: "+instID); err != nil {
				_ = s.ec2Store.Put(ctx, sid, acct, reg, asgKind, asgKey(acct, reg, g.Name), *g)
				writeASGError(w, http.StatusBadRequest, "ValidationError", err.Error())
				return true
			}
		}
		_ = s.ec2Store.Put(ctx, sid, acct, reg, asgKind, asgKey(acct, reg, g.Name), *g)
		writeASGXML(w, http.StatusOK, fmt.Sprintf(`<TerminateInstanceInAutoScalingGroupResponse xmlns="%s"><TerminateInstanceInAutoScalingGroupResult><Activity><ActivityId>%s</ActivityId><AutoScalingGroupName>%s</AutoScalingGroupName><Cause>%s</Cause><Description>%s</Description><StartTime>%s</StartTime><StatusCode>%s</StatusCode><Progress>100</Progress></Activity></TerminateInstanceInAutoScalingGroupResult></TerminateInstanceInAutoScalingGroupResponse>`,
			xmlNS, xmlEsc(act.ActivityID), xmlEsc(g.Name), xmlEsc(act.Cause), xmlEsc(act.Description), xmlEsc(act.StartTime), xmlEsc(act.StatusCode)))
		return true

	case "SetInstanceHealth":
		instID := strings.TrimSpace(f.Get("InstanceId"))
		healthStatus := strings.TrimSpace(f.Get("HealthStatus"))
		if instID == "" || (healthStatus != "Healthy" && healthStatus != "Unhealthy") {
			writeASGError(w, http.StatusBadRequest, "ValidationError", "InstanceId and HealthStatus (Healthy|Unhealthy) are required")
			return true
		}
		g, ok := s.findOwnedGroupByInstance(ctx, sid, acct, reg, instID)
		if !ok {
			writeASGError(w, http.StatusBadRequest, "ValidationError", "Instance "+instID+" is not part of an Auto Scaling group in this account/region")
			return true
		}
		if g.UnhealthyInstances == nil {
			g.UnhealthyInstances = map[string]bool{}
		}
		if healthStatus == "Unhealthy" {
			g.UnhealthyInstances[instID] = true
		} else {
			delete(g.UnhealthyInstances, instID)
		}
		_ = s.ec2Store.Put(ctx, sid, acct, reg, asgKind, asgKey(acct, reg, g.Name), *g)
		writeASGXML(w, http.StatusOK, fmt.Sprintf(`<SetInstanceHealthResponse xmlns="%s"></SetInstanceHealthResponse>`, xmlNS))
		return true

	case "DeletePolicy":
		name := strings.TrimSpace(f.Get("AutoScalingGroupName"))
		pName := strings.TrimSpace(f.Get("PolicyName"))
		g, ok := s.loadOwnedGroup(ctx, sid, acct, reg, name)
		if !ok {
			writeASGError(w, http.StatusBadRequest, "ValidationError", "AutoScalingGroup name not found: "+name)
			return true
		}
		var removedAlarms []string
		next := make([]ScalingPolicy, 0, len(g.Policies))
		for _, pol := range g.Policies {
			if pol.PolicyName != pName {
				next = append(next, pol)
			} else if pol.AlarmARN != "" {
				removedAlarms = append(removedAlarms, pol.AlarmARN)
			}
		}
		g.Policies = next
		_ = s.ec2Store.Put(ctx, sid, acct, reg, asgKind, asgKey(acct, reg, g.Name), *g)
		for _, alarmARN := range removedAlarms {
			s.deleteTargetTrackingAlarm(ctx, reg, caller, alarmARN)
		}
		writeASGXML(w, http.StatusOK, fmt.Sprintf(`<DeletePolicyResponse xmlns="%s"></DeletePolicyResponse>`, xmlNS))
		return true

	case "DescribeScalingActivities":
		name := strings.TrimSpace(f.Get("AutoScalingGroupName"))
		var groups []Group
		if name != "" {
			g, ok := s.loadOwnedGroup(ctx, sid, acct, reg, name)
			if !ok {
				writeASGError(w, http.StatusBadRequest, "ValidationError", "AutoScalingGroup name not found: "+name)
				return true
			}
			groups = []Group{*g}
		} else {
			all, _ := ec2cp.ListTypedByAccount[Group](ctx, s.ec2Store, sid, acct, asgKind)
			for _, g := range all {
				if g.Region == reg {
					groups = append(groups, g)
				}
			}
		}
		var items strings.Builder
		for _, g := range groups {
			for _, a := range g.Activities {
				fmt.Fprintf(&items, `<member><ActivityId>%s</ActivityId><AutoScalingGroupName>%s</AutoScalingGroupName><Cause>%s</Cause><Description>%s</Description><StartTime>%s</StartTime><StatusCode>%s</StatusCode><Progress>100</Progress></member>`,
					xmlEsc(a.ActivityID), xmlEsc(g.Name), xmlEsc(a.Cause), xmlEsc(a.Description), xmlEsc(a.StartTime), xmlEsc(a.StatusCode))
			}
		}
		writeASGXML(w, http.StatusOK, fmt.Sprintf(`<DescribeScalingActivitiesResponse xmlns="%s"><DescribeScalingActivitiesResult><Activities>%s</Activities></DescribeScalingActivitiesResult></DescribeScalingActivitiesResponse>`, xmlNS, items.String()))
		return true

	case "AttachLoadBalancerTargetGroups":
		name := strings.TrimSpace(f.Get("AutoScalingGroupName"))
		g, ok := s.loadOwnedGroup(ctx, sid, acct, reg, name)
		if !ok {
			writeASGError(w, http.StatusBadRequest, "ValidationError", "AutoScalingGroup name not found: "+name)
			return true
		}
		tgs := parseMembers(f, "TargetGroupARNs.member.")
		if s.tgReg != nil {
			for _, tg := range tgs {
				if err := s.tgReg.ValidateTargetGroup(ctx, sid, acct, reg, tg); err != nil {
					writeASGError(w, http.StatusBadRequest, "ValidationError", err.Error())
					return true
				}
			}
		}
		for _, tg := range tgs {
			if !slices.Contains(g.TargetGroupARNs, tg) {
				g.TargetGroupARNs = append(g.TargetGroupARNs, tg)
				if s.tgReg != nil {
					for _, id := range g.InstanceIDs {
						var inst ec2cp.Instance
						if ok, _ := s.ec2Store.Get(ctx, sid, "instance", id, &inst); ok && inst.State != "terminated" {
							if err := s.tgReg.RegisterASGInstance(ctx, sid, acct, reg, tg, inst.ID, inst.PrivateIP); err != nil {
								writeASGError(w, http.StatusBadRequest, "ValidationError", err.Error())
								return true
							}
						}
					}
				}
			}
		}
		_ = s.ec2Store.Put(ctx, sid, acct, reg, asgKind, asgKey(acct, reg, g.Name), *g)
		writeASGXML(w, http.StatusOK, fmt.Sprintf(`<AttachLoadBalancerTargetGroupsResponse xmlns="%s"></AttachLoadBalancerTargetGroupsResponse>`, xmlNS))
		return true

	case "DetachLoadBalancerTargetGroups":
		name := strings.TrimSpace(f.Get("AutoScalingGroupName"))
		g, ok := s.loadOwnedGroup(ctx, sid, acct, reg, name)
		if !ok {
			writeASGError(w, http.StatusBadRequest, "ValidationError", "AutoScalingGroup name not found: "+name)
			return true
		}
		drop := parseMembers(f, "TargetGroupARNs.member.")
		next := make([]string, 0, len(g.TargetGroupARNs))
		for _, tg := range g.TargetGroupARNs {
			if slices.Contains(drop, tg) {
				if s.tgReg != nil {
					for _, id := range g.InstanceIDs {
						var inst ec2cp.Instance
						if ok, _ := s.ec2Store.Get(ctx, sid, "instance", id, &inst); ok && inst.State != "terminated" {
							_ = s.tgReg.DeregisterASGInstance(ctx, sid, acct, reg, tg, inst.ID, inst.PrivateIP)
						}
					}
				}
				continue
			}
			next = append(next, tg)
		}
		g.TargetGroupARNs = next
		_ = s.ec2Store.Put(ctx, sid, acct, reg, asgKind, asgKey(acct, reg, g.Name), *g)
		writeASGXML(w, http.StatusOK, fmt.Sprintf(`<DetachLoadBalancerTargetGroupsResponse xmlns="%s"></DetachLoadBalancerTargetGroupsResponse>`, xmlNS))
		return true

	case "SuspendProcesses":
		name := strings.TrimSpace(f.Get("AutoScalingGroupName"))
		g, ok := s.loadOwnedGroup(ctx, sid, acct, reg, name)
		if !ok {
			writeASGError(w, http.StatusBadRequest, "ValidationError", "AutoScalingGroup name not found: "+name)
			return true
		}
		procs := parseMembers(f, "ScalingProcesses.member.")
		if len(procs) == 0 {
			procs = []string{"Launch", "Terminate", "HealthCheck"}
		}
		for _, pr := range procs {
			if !slices.Contains(g.SuspendedProcesses, pr) {
				g.SuspendedProcesses = append(g.SuspendedProcesses, pr)
			}
		}
		_ = s.ec2Store.Put(ctx, sid, acct, reg, asgKind, asgKey(acct, reg, g.Name), *g)
		writeASGXML(w, http.StatusOK, fmt.Sprintf(`<SuspendProcessesResponse xmlns="%s"></SuspendProcessesResponse>`, xmlNS))
		return true

	case "ResumeProcesses":
		name := strings.TrimSpace(f.Get("AutoScalingGroupName"))
		g, ok := s.loadOwnedGroup(ctx, sid, acct, reg, name)
		if !ok {
			writeASGError(w, http.StatusBadRequest, "ValidationError", "AutoScalingGroup name not found: "+name)
			return true
		}
		procs := parseMembers(f, "ScalingProcesses.member.")
		if len(procs) == 0 {
			g.SuspendedProcesses = nil
		} else {
			kept := make([]string, 0, len(g.SuspendedProcesses))
			for _, pr := range g.SuspendedProcesses {
				if !slices.Contains(procs, pr) {
					kept = append(kept, pr)
				}
			}
			g.SuspendedProcesses = kept
		}
		_ = s.ec2Store.Put(ctx, sid, acct, reg, asgKind, asgKey(acct, reg, g.Name), *g)
		writeASGXML(w, http.StatusOK, fmt.Sprintf(`<ResumeProcessesResponse xmlns="%s"></ResumeProcessesResponse>`, xmlNS))
		return true

	case "SetInstanceProtection":
		name := strings.TrimSpace(f.Get("AutoScalingGroupName"))
		g, ok := s.loadOwnedGroup(ctx, sid, acct, reg, name)
		if !ok {
			writeASGError(w, http.StatusBadRequest, "ValidationError", "AutoScalingGroup name not found: "+name)
			return true
		}
		if g.ProtectedInstances == nil {
			g.ProtectedInstances = make(map[string]bool)
		}
		protected := strings.EqualFold(f.Get("ProtectedFromScaleIn"), "true")
		for _, id := range parseMembers(f, "InstanceIds.member.") {
			if protected {
				g.ProtectedInstances[id] = true
			} else {
				delete(g.ProtectedInstances, id)
			}
		}
		_ = s.ec2Store.Put(ctx, sid, acct, reg, asgKind, asgKey(acct, reg, g.Name), *g)
		writeASGXML(w, http.StatusOK, fmt.Sprintf(`<SetInstanceProtectionResponse xmlns="%s"></SetInstanceProtectionResponse>`, xmlNS))
		return true

	case "PutScheduledUpdateGroupAction":
		name := strings.TrimSpace(f.Get("AutoScalingGroupName"))
		g, ok := s.loadOwnedGroup(ctx, sid, acct, reg, name)
		if !ok {
			writeASGError(w, http.StatusBadRequest, "ValidationError", "AutoScalingGroup name not found: "+name)
			return true
		}
		actName := strings.TrimSpace(f.Get("ScheduledActionName"))
		if actName == "" {
			writeASGError(w, http.StatusBadRequest, "ValidationError", "ScheduledActionName is required")
			return true
		}
		sa := ScheduledAction{
			ScheduledActionName: actName,
			Recurrence:          f.Get("Recurrence"),
			StartTime:           f.Get("StartTime"),
			MinSize:             atoiDefault(f.Get("MinSize"), g.MinSize),
			MaxSize:             atoiDefault(f.Get("MaxSize"), g.MaxSize),
			DesiredCapacity:     atoiDefault(f.Get("DesiredCapacity"), g.DesiredCapacity),
		}
		replaced := false
		for i := range g.ScheduledActions {
			if g.ScheduledActions[i].ScheduledActionName == actName {
				g.ScheduledActions[i] = sa
				replaced = true
				break
			}
		}
		if !replaced {
			g.ScheduledActions = append(g.ScheduledActions, sa)
		}
		_ = s.ec2Store.Put(ctx, sid, acct, reg, asgKind, asgKey(acct, reg, g.Name), *g)
		writeASGXML(w, http.StatusOK, fmt.Sprintf(`<PutScheduledUpdateGroupActionResponse xmlns="%s"></PutScheduledUpdateGroupActionResponse>`, xmlNS))
		return true

	case "DescribeScheduledActions":
		name := strings.TrimSpace(f.Get("AutoScalingGroupName"))
		var items strings.Builder
		if g, ok := s.loadOwnedGroup(ctx, sid, acct, reg, name); ok {
			for _, sa := range g.ScheduledActions {
				fmt.Fprintf(&items, `<member><AutoScalingGroupName>%s</AutoScalingGroupName><ScheduledActionName>%s</ScheduledActionName><Recurrence>%s</Recurrence><StartTime>%s</StartTime><MinSize>%d</MinSize><MaxSize>%d</MaxSize><DesiredCapacity>%d</DesiredCapacity></member>`,
					xmlEsc(g.Name), xmlEsc(sa.ScheduledActionName), xmlEsc(sa.Recurrence), xmlEsc(sa.StartTime), sa.MinSize, sa.MaxSize, sa.DesiredCapacity)
			}
		}
		writeASGXML(w, http.StatusOK, fmt.Sprintf(`<DescribeScheduledActionsResponse xmlns="%s"><DescribeScheduledActionsResult><ScheduledUpdateGroupActions>%s</ScheduledUpdateGroupActions></DescribeScheduledActionsResult></DescribeScheduledActionsResponse>`, xmlNS, items.String()))
		return true

	case "DeleteScheduledAction":
		name := strings.TrimSpace(f.Get("AutoScalingGroupName"))
		g, ok := s.loadOwnedGroup(ctx, sid, acct, reg, name)
		if !ok {
			writeASGError(w, http.StatusBadRequest, "ValidationError", "AutoScalingGroup name not found: "+name)
			return true
		}
		actName := strings.TrimSpace(f.Get("ScheduledActionName"))
		kept := make([]ScheduledAction, 0, len(g.ScheduledActions))
		for _, sa := range g.ScheduledActions {
			if sa.ScheduledActionName != actName {
				kept = append(kept, sa)
			}
		}
		g.ScheduledActions = kept
		_ = s.ec2Store.Put(ctx, sid, acct, reg, asgKind, asgKey(acct, reg, g.Name), *g)
		writeASGXML(w, http.StatusOK, fmt.Sprintf(`<DeleteScheduledActionResponse xmlns="%s"></DeleteScheduledActionResponse>`, xmlNS))
		return true
	}
	return false
}

func atoiDefault(s string, def int) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}
