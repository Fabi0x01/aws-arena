package autoscaling

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"math"
	"net/http"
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
	xmlNS       = "http://autoscaling.amazonaws.com/doc/2011-01-01/"
	asgKind     = "asg"
	maxASGCap   = 20
	maxActivity = 50
)

type ScalingPolicy struct {
	PolicyName        string `json:"policy_name"`
	PolicyARN         string `json:"policy_arn"`
	PolicyType        string `json:"policy_type"` // SimpleScaling | TargetTrackingScaling
	AdjustmentType    string `json:"adjustment_type,omitempty"`
	ScalingAdjustment int    `json:"scaling_adjustment,omitempty"`
	Cooldown          int    `json:"cooldown,omitempty"`
	TargetValue       string `json:"target_value,omitempty"`
}

type ScalingActivity struct {
	ActivityID  string `json:"activity_id"`
	Cause       string `json:"cause"`
	Description string `json:"description"`
	StatusCode  string `json:"status_code"`
	StartTime   string `json:"start_time"`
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
	SubnetIDs              []string          `json:"subnet_ids"`
	TargetGroupARNs        []string          `json:"target_group_arns,omitempty"`
	HealthCheckType        string            `json:"health_check_type"`
	HealthCheckGracePeriod int               `json:"health_check_grace_period"`
	InstanceIDs            []string          `json:"instance_ids,omitempty"`
	Policies               []ScalingPolicy   `json:"policies,omitempty"`
	Activities             []ScalingActivity `json:"activities,omitempty"`
	CreatedAt              string            `json:"created_at"`
}

// TargetRegistrar validates and registers/deregisters ASG EC2 instances against ELBv2 target groups.
type TargetRegistrar interface {
	ValidateTargetGroup(ctx context.Context, sid, acct, reg, tgARN string) error
	RegisterASGInstance(ctx context.Context, sid, acct, reg, tgARN, instanceID, ip string) error
	DeregisterASGInstance(ctx context.Context, sid, acct, reg, tgARN, instanceID, ip string) error
}

type Service struct {
	ec2Store *ec2cp.Store
	tgReg    TargetRegistrar

	mu          sync.Mutex
	cbMu        sync.RWMutex
	onReconcile func(sessionID string)
}

func NewService(ec2Store *ec2cp.Store, tgReg TargetRegistrar) *Service {
	return &Service{ec2Store: ec2Store, tgReg: tgReg}
}

func (s *Service) SetOnReconcile(fn func(sessionID string)) {
	s.cbMu.Lock()
	defer s.cbMu.Unlock()
	s.onReconcile = fn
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

	if len(live) < g.DesiredCapacity {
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
				SecurityGroupIDs:      sgs,
				IamInstanceProfileARN: ver.IamInstanceProfile,
				UserData:              ver.UserData,
				HttpTokens:            "required",
				State:                 "running",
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
	} else if len(live) > g.DesiredCapacity {
		drop := len(live) - g.DesiredCapacity
		for i := 0; i < drop; i++ {
			victim := live[len(live)-1-i]
			victim.State = "terminated"
			_ = s.ec2Store.Put(ctx, sid, g.AccountID, g.Region, "instance", victim.ID, victim)
			if s.tgReg != nil {
				for _, tgARN := range g.TargetGroupARNs {
					_ = s.tgReg.DeregisterASGInstance(ctx, sid, g.AccountID, g.Region, tgARN, victim.ID, victim.PrivateIP)
				}
			}
			s.addActivity(g, cause, "Terminating EC2 instance: "+victim.ID)
		}
		g.InstanceIDs = g.InstanceIDs[:g.DesiredCapacity]
		s.triggerReconcile(sid)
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

func (s *Service) applyScalingPolicy(ctx context.Context, sid string, g *Group, found *ScalingPolicy, cause string) error {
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
				return s.applyScalingPolicy(ctx, sid, g, &g.Policies[i], cause)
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
				fmt.Fprintf(&instXML, `<member><InstanceId>%s</InstanceId><InstanceType>%s</InstanceType><AvailabilityZone>%s</AvailabilityZone><LifecycleState>InService</LifecycleState><HealthStatus>Healthy</HealthStatus><LaunchTemplate><LaunchTemplateId>%s</LaunchTemplateId><LaunchTemplateName>%s</LaunchTemplateName><Version>%s</Version></LaunchTemplate></member>`,
					xmlEsc(inst.ID), xmlEsc(inst.InstanceType), xmlEsc(inst.AvailabilityZone), xmlEsc(g.LaunchTemplateID), xmlEsc(g.LaunchTemplateName), xmlEsc(g.LaunchTemplateVersion))
			}
			var tgXML strings.Builder
			for _, tg := range g.TargetGroupARNs {
				fmt.Fprintf(&tgXML, `<member>%s</member>`, xmlEsc(tg))
			}
			fmt.Fprintf(&items, `<member><AutoScalingGroupName>%s</AutoScalingGroupName><AutoScalingGroupARN>%s</AutoScalingGroupARN><LaunchTemplate><LaunchTemplateId>%s</LaunchTemplateId><LaunchTemplateName>%s</LaunchTemplateName><Version>%s</Version></LaunchTemplate><MinSize>%d</MinSize><MaxSize>%d</MaxSize><DesiredCapacity>%d</DesiredCapacity><VPCZoneIdentifier>%s</VPCZoneIdentifier><HealthCheckType>%s</HealthCheckType><HealthCheckGracePeriod>%d</HealthCheckGracePeriod><CreatedTime>%s</CreatedTime><TargetGroupARNs>%s</TargetGroupARNs><Instances>%s</Instances></member>`,
				xmlEsc(g.Name), xmlEsc(g.ARN), xmlEsc(g.LaunchTemplateID), xmlEsc(g.LaunchTemplateName), xmlEsc(g.LaunchTemplateVersion),
				g.MinSize, g.MaxSize, g.DesiredCapacity, xmlEsc(strings.Join(g.SubnetIDs, ",")), xmlEsc(g.HealthCheckType), g.HealthCheckGracePeriod, xmlEsc(g.CreatedAt), tgXML.String(), instXML.String())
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
		_ = s.ec2Store.Delete(ctx, sid, asgKind, asgKey(acct, reg, g.Name))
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
		replaced := false
		for i := range g.Policies {
			if g.Policies[i].PolicyName == pName {
				pol.PolicyARN = g.Policies[i].PolicyARN
				g.Policies[i] = pol
				replaced = true
				break
			}
		}
		if !replaced {
			g.Policies = append(g.Policies, pol)
		}
		_ = s.ec2Store.Put(ctx, sid, acct, reg, asgKind, asgKey(acct, reg, g.Name), *g)
		writeASGXML(w, http.StatusOK, fmt.Sprintf(`<PutScalingPolicyResponse xmlns="%s"><PutScalingPolicyResult><PolicyARN>%s</PolicyARN></PutScalingPolicyResult></PutScalingPolicyResponse>`, xmlNS, xmlEsc(pol.PolicyARN)))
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
				fmt.Fprintf(&items, `<member><AutoScalingGroupName>%s</AutoScalingGroupName><PolicyName>%s</PolicyName><PolicyARN>%s</PolicyARN><PolicyType>%s</PolicyType><AdjustmentType>%s</AdjustmentType><ScalingAdjustment>%d</ScalingAdjustment><Cooldown>%d</Cooldown></member>`,
					xmlEsc(g.Name), xmlEsc(pol.PolicyName), xmlEsc(pol.PolicyARN), xmlEsc(pol.PolicyType), xmlEsc(pol.AdjustmentType), pol.ScalingAdjustment, pol.Cooldown)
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
		if err := s.applyScalingPolicy(ctx, sid, g, found, ""); err != nil {
			writeASGError(w, http.StatusBadRequest, "ValidationError", err.Error())
			return true
		}
		writeASGXML(w, http.StatusOK, fmt.Sprintf(`<ExecutePolicyResponse xmlns="%s"></ExecutePolicyResponse>`, xmlNS))
		return true

	case "DeletePolicy":
		name := strings.TrimSpace(f.Get("AutoScalingGroupName"))
		pName := strings.TrimSpace(f.Get("PolicyName"))
		g, ok := s.loadOwnedGroup(ctx, sid, acct, reg, name)
		if !ok {
			writeASGError(w, http.StatusBadRequest, "ValidationError", "AutoScalingGroup name not found: "+name)
			return true
		}
		next := make([]ScalingPolicy, 0, len(g.Policies))
		for _, pol := range g.Policies {
			if pol.PolicyName != pName {
				next = append(next, pol)
			}
		}
		g.Policies = next
		_ = s.ec2Store.Put(ctx, sid, acct, reg, asgKind, asgKey(acct, reg, g.Name), *g)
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
	}
	return false
}
