package elbv2

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/reconciler"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

// IPTargetResolver reports whether an IP target belongs to a managed workload
// (e.g. an ECS task) and its current running state and attached Security Groups.
type IPTargetResolver func(ctx context.Context, sid, acctID, vpcID, ip string) (running bool, sgIDs []string, managed bool)

type targetHCState struct {
	initialized bool
	healthy     bool
	consecOK    int
	consecFail  int
	lastChecked time.Time
	desc        TargetHealthDesc
}

type Service struct {
	store                *Store
	ec2Store             *ec2cp.Store
	rec                  *reconciler.Reconciler
	docker               dockerctl.Client
	tcp                  *TCPProxyManager
	nlb                  *NLBListenerManager
	ipResolver           IPTargetResolver
	lambdaInvoker        LambdaInvoker
	tunnelDialer         func(routerMgmtIP, tunnelToken string) DialContextFunc
	routerMgmtIPResolver func(sessionID, vpcID string) (mgmtIP, token string)

	tgMu    sync.Mutex
	rrMu    sync.Mutex
	rrIdx   map[string]int
	hcMu    sync.Mutex
	hcState map[string]*targetHCState
}

func NewService(store *Store, ec2Store *ec2cp.Store, rec *reconciler.Reconciler, docker dockerctl.Client) *Service {
	s := &Service{
		store:    store,
		ec2Store: ec2Store,
		rec:      rec,
		docker:   docker,
		tcp:      NewTCPProxyManager(docker, store, ec2Store, rec, ""),
		rrIdx:    make(map[string]int),
		hcState:  make(map[string]*targetHCState),
	}
	s.nlb = NewNLBListenerManager(s)
	return s
}

func (s *Service) Store() *Store                     { return s.store }
func (s *Service) TCPProxies() *TCPProxyManager      { return s.tcp }
func (s *Service) NLBListeners() *NLBListenerManager { return s.nlb }

func (s *Service) SetIPTargetResolver(fn IPTargetResolver) {
	s.rrMu.Lock()
	defer s.rrMu.Unlock()
	s.ipResolver = fn
}

func (s *Service) getIPTargetResolver() IPTargetResolver {
	s.rrMu.Lock()
	defer s.rrMu.Unlock()
	return s.ipResolver
}

func (s *Service) SetLambdaInvoker(fn LambdaInvoker) {
	s.rrMu.Lock()
	defer s.rrMu.Unlock()
	s.lambdaInvoker = fn
}

func (s *Service) getLambdaInvoker() LambdaInvoker {
	s.rrMu.Lock()
	defer s.rrMu.Unlock()
	return s.lambdaInvoker
}

func (s *Service) SetTunnelDialer(fn func(routerMgmtIP, tunnelToken string) DialContextFunc) {
	s.rrMu.Lock()
	defer s.rrMu.Unlock()
	s.tunnelDialer = fn
}

func (s *Service) getTunnelDialer() func(routerMgmtIP, tunnelToken string) DialContextFunc {
	s.rrMu.Lock()
	defer s.rrMu.Unlock()
	return s.tunnelDialer
}

func (s *Service) SetRouterMgmtIPResolver(fn func(sessionID, vpcID string) (mgmtIP, token string)) {
	s.rrMu.Lock()
	defer s.rrMu.Unlock()
	s.routerMgmtIPResolver = fn
}

func (s *Service) resolveRouterTunnel(sid, vpcID string) (mgmtIP, token string) {
	s.rrMu.Lock()
	fn := s.routerMgmtIPResolver
	s.rrMu.Unlock()
	if fn != nil {
		return fn(sid, vpcID)
	}
	if s.rec == nil || vpcID == "" {
		return "", ""
	}
	ip := s.rec.RouterMgmtIP(sid, vpcID)
	if ip == "" {
		return "", ""
	}
	return ip, s.rec.TunnelToken(sid)
}

func (s *Service) deleteRRBySubstr(sid, substr string) {
	if substr == "" {
		return
	}
	prefix := sid + "|"
	s.rrMu.Lock()
	for k := range s.rrIdx {
		if strings.HasPrefix(k, prefix) && strings.Contains(k, substr) {
			delete(s.rrIdx, k)
		}
	}
	s.rrMu.Unlock()
}

// DNSRecordsForVPC returns private Route 53 A records mapping each load balancer in vpcID
// to the VPC router IP so internal/private DNS resolves ALB/NLB names inside the VPC.
func (s *Service) DNSRecordsForVPC(ctx context.Context, sid, acctID, vpcID string) []reconciler.Route53Record {
	if s == nil || s.store == nil || s.ec2Store == nil || vpcID == "" {
		return nil
	}
	subs, _ := ec2cp.ListTypedByAccount[ec2cp.Subnet](ctx, s.ec2Store, sid, acctID, "subnet")
	routerIP := ""
	for _, sub := range subs {
		if sub.VpcID == vpcID && sub.RouterIP != "" {
			routerIP = sub.RouterIP
			break
		}
	}
	if routerIP == "" {
		return nil
	}
	lbs, _ := ListByAccount[LoadBalancer](ctx, s.store, sid, acctID, "lb")
	var out []reconciler.Route53Record
	for _, lb := range lbs {
		if lb.VpcID == vpcID && lb.DNSName != "" {
			out = append(out, reconciler.Route53Record{
				Name:   lb.DNSName,
				Type:   "A",
				Values: []string{routerIP},
			})
		}
	}
	return out
}

// ClearSession removes cached health-check and round-robin state for sid.
func (s *Service) ClearSession(sid string) {
	if s.nlb != nil {
		s.nlb.StopSession(sid)
	}
	prefix := sid + "|"
	s.hcMu.Lock()
	for k := range s.hcState {
		if strings.HasPrefix(k, prefix) {
			delete(s.hcState, k)
		}
	}
	s.hcMu.Unlock()
	s.rrMu.Lock()
	for k := range s.rrIdx {
		if strings.HasPrefix(k, prefix) {
			delete(s.rrIdx, k)
		}
	}
	s.rrMu.Unlock()
}

// RegisterIPTarget adds an IPv4 target to an IP TargetGroup under tgMu.
func (s *Service) RegisterIPTarget(ctx context.Context, sid, acct, reg, tgARN, ip string, port int) error {
	addr, err := netip.ParseAddr(ip)
	if err != nil || !addr.Is4() {
		return fmt.Errorf("invalid IPv4 target address: %q", ip)
	}
	s.tgMu.Lock()
	defer s.tgMu.Unlock()
	var tg TargetGroup
	ok, err := s.store.Get(ctx, sid, "tg", tgARN, &tg)
	if err != nil || !ok || !ownsAccount(tg.AccountID, acct) {
		return fmt.Errorf("target group not found: %s", tgARN)
	}
	if tg.TargetType != "ip" {
		return fmt.Errorf("target group %s has target type %q, expected ip", tgARN, tg.TargetType)
	}
	var vpc ec2cp.VPC
	if vok, _ := s.ec2Store.Get(ctx, sid, "vpc", tg.VpcID, &vpc); vok && vpc.CidrBlock != "" {
		if pfx, err := netip.ParsePrefix(vpc.CidrBlock); err == nil && !pfx.Contains(addr) {
			return fmt.Errorf("IP target %s is outside VPC CIDR %s", addr.String(), vpc.CidrBlock)
		}
	}
	if port <= 0 {
		port = tg.Port
	}
	for _, t := range tg.Targets {
		if t.ID == addr.String() && t.Port == port {
			return nil
		}
	}
	tg.Targets = append(tg.Targets, Target{ID: addr.String(), Port: port})
	return s.store.Put(ctx, sid, acct, reg, "tg", tg.ARN, tg)
}

// ValidateTargetGroup verifies a TargetGroup exists, belongs to acct, and matches reg.
func (s *Service) ValidateTargetGroup(ctx context.Context, sid, acct, reg, tgARN string) error {
	s.tgMu.Lock()
	defer s.tgMu.Unlock()
	var tg TargetGroup
	ok, err := s.store.Get(ctx, sid, "tg", tgARN, &tg)
	if err != nil || !ok || !ownsAccount(tg.AccountID, acct) || (reg != "" && tg.Region != "" && tg.Region != reg) {
		return fmt.Errorf("target group not found: %s", tgARN)
	}
	return nil
}

// GetTargetGroupHealth evaluates target health for a TargetGroup owned by acct/reg.
func (s *Service) GetTargetGroupHealth(ctx context.Context, sid, acct, reg, tgARN string) ([]TargetHealthDesc, error) {
	var tg TargetGroup
	ok, err := s.store.Get(ctx, sid, "tg", tgARN, &tg)
	if err != nil || !ok || !ownsAccount(tg.AccountID, acct) || (reg != "" && tg.Region != "" && tg.Region != reg) {
		return nil, fmt.Errorf("target group not found: %s", tgARN)
	}
	return s.EvaluateTargetHealth(ctx, sid, tg), nil
}

// RegisterASGInstance registers an Auto Scaling EC2 instance with either an IP-type or instance-type TargetGroup.
func (s *Service) RegisterASGInstance(ctx context.Context, sid, acct, reg, tgARN, instanceID, ip string) error {
	s.tgMu.Lock()
	defer s.tgMu.Unlock()
	var tg TargetGroup
	ok, err := s.store.Get(ctx, sid, "tg", tgARN, &tg)
	if err != nil || !ok || !ownsAccount(tg.AccountID, acct) || (reg != "" && tg.Region != "" && tg.Region != reg) {
		return fmt.Errorf("target group not found: %s", tgARN)
	}
	targetID := instanceID
	if tg.TargetType == "ip" {
		addr, err := netip.ParseAddr(ip)
		if err != nil || !addr.Is4() {
			return fmt.Errorf("invalid IPv4 target address: %q", ip)
		}
		var vpc ec2cp.VPC
		if vok, _ := s.ec2Store.Get(ctx, sid, "vpc", tg.VpcID, &vpc); vok && vpc.CidrBlock != "" {
			if pfx, err := netip.ParsePrefix(vpc.CidrBlock); err == nil && !pfx.Contains(addr) {
				return fmt.Errorf("IP target %s is outside VPC CIDR %s", addr.String(), vpc.CidrBlock)
			}
		}
		targetID = addr.String()
	}
	if targetID == "" {
		return fmt.Errorf("target ID is empty")
	}
	port := tg.Port
	for _, t := range tg.Targets {
		if t.ID == targetID && t.Port == port {
			return nil
		}
	}
	tg.Targets = append(tg.Targets, Target{ID: targetID, Port: port})
	return s.store.Put(ctx, sid, acct, reg, "tg", tg.ARN, tg)
}

// DeregisterASGInstance removes an Auto Scaling EC2 instance from either an IP-type or instance-type TargetGroup.
func (s *Service) DeregisterASGInstance(ctx context.Context, sid, acct, reg, tgARN, instanceID, ip string) error {
	s.tgMu.Lock()
	defer s.tgMu.Unlock()
	var tg TargetGroup
	ok, err := s.store.Get(ctx, sid, "tg", tgARN, &tg)
	if err != nil || !ok || !ownsAccount(tg.AccountID, acct) {
		return nil
	}
	kept := make([]Target, 0, len(tg.Targets))
	changed := false
	for _, t := range tg.Targets {
		if (instanceID != "" && t.ID == instanceID) || (ip != "" && t.ID == ip) {
			changed = true
			continue
		}
		kept = append(kept, t)
	}
	if !changed {
		return nil
	}
	tg.Targets = kept
	return s.store.Put(ctx, sid, acct, reg, "tg", tg.ARN, tg)
}

// DeregisterIPTarget removes an IPv4 target from a TargetGroup under tgMu.
func (s *Service) DeregisterIPTarget(ctx context.Context, sid, acct, reg, tgARN, ip string) error {
	s.tgMu.Lock()
	defer s.tgMu.Unlock()
	var tg TargetGroup
	ok, err := s.store.Get(ctx, sid, "tg", tgARN, &tg)
	if err != nil || !ok || !ownsAccount(tg.AccountID, acct) {
		return nil
	}
	kept := make([]Target, 0, len(tg.Targets))
	changed := false
	for _, t := range tg.Targets {
		if t.ID == ip {
			changed = true
			continue
		}
		kept = append(kept, t)
	}
	if !changed {
		return nil
	}
	tg.Targets = kept
	return s.store.Put(ctx, sid, acct, reg, "tg", tg.ARN, tg)
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if err := r.ParseForm(); err != nil {
		writeELBError(w, http.StatusBadRequest, "ValidationError", err.Error())
		return true
	}
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	reg := p.Region
	f := r.Form

	if s.handleM9Op(w, r, sid, acct, reg, p.Operation, f) {
		return true
	}

	switch p.Operation {
	case "CreateLoadBalancer":
		name := f.Get("Name")
		if name == "" {
			writeELBError(w, http.StatusBadRequest, "ValidationError", "Name is required")
			return true
		}
		typ := f.Get("Type")
		if typ == "" {
			typ = "application"
		}
		scheme := f.Get("Scheme")
		if scheme == "" {
			scheme = "internet-facing"
		}
		var subIDs, sgIDs []string
		vpcID := ""
		for i := 1; i <= 10; i++ {
			if subID := f.Get(fmt.Sprintf("Subnets.member.%d", i)); subID != "" {
				var sub ec2cp.Subnet
				ok, _ := s.ec2Store.Get(ctx, sid, "subnet", subID, &sub)
				if !ok || !ownsAccount(sub.AccountID, acct) || !sameRegion(sub.Region, reg) {
					writeELBError(w, http.StatusBadRequest, "SubnetNotFound", "subnet not found: "+subID)
					return true
				}
				if vpcID == "" {
					vpcID = sub.VpcID
				}
				subIDs = append(subIDs, subID)
			}
			if sgID := f.Get(fmt.Sprintf("SecurityGroups.member.%d", i)); sgID != "" {
				var sg ec2cp.SecurityGroup
				ok, _ := s.ec2Store.Get(ctx, sid, "sg", sgID, &sg)
				if !ok || !ownsAccount(sg.AccountID, acct) || !sameRegion(sg.Region, reg) {
					writeELBError(w, http.StatusBadRequest, "SecurityGroupNotFound", "security group not found: "+sgID)
					return true
				}
				sgIDs = append(sgIDs, sgID)
			}
		}
		suffix := "alb"
		if typ == "network" {
			suffix = "nlb"
		}
		dnsName := fmt.Sprintf("%s.%s.ingress.localhost", strings.ToLower(name), suffix)
		existingLBs, _ := ListByAccount[LoadBalancer](ctx, s.store, sid, "", "lb")
		for _, ex := range existingLBs {
			if sameRegion(ex.Region, reg) && strings.EqualFold(ex.DNSName, dnsName) {
				writeELBError(w, http.StatusBadRequest, "DuplicateLoadBalancerName", "a load balancer with DNS name "+dnsName+" already exists")
				return true
			}
		}
		shortID := strings.TrimPrefix(newID("lb"), "lb-")
		arn := fmt.Sprintf("arn:aws:elasticloadbalancing:%s:%s:loadbalancer/%s/%s/%s", reg, acct, suffix[:3], name, shortID)
		lb := LoadBalancer{
			ARN: arn, Name: name, AccountID: acct, Region: reg, Type: typ, Scheme: scheme,
			DNSName: dnsName,
			VpcID:   vpcID, SubnetIDs: subIDs, SecurityGroupIDs: sgIDs,
			State: "active", CreatedTime: time.Now().UTC().Format(time.RFC3339),
		}
		_ = s.store.Put(ctx, sid, acct, reg, "lb", arn, lb)
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<CreateLoadBalancerResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><CreateLoadBalancerResult><LoadBalancers><member><LoadBalancerArn>%s</LoadBalancerArn><DNSName>%s</DNSName><LoadBalancerName>%s</LoadBalancerName><Scheme>%s</Scheme><VpcId>%s</VpcId><Type>%s</Type><State><Code>active</Code></State></member></LoadBalancers></CreateLoadBalancerResult></CreateLoadBalancerResponse>`, xmlEsc(lb.ARN), xmlEsc(lb.DNSName), xmlEsc(lb.Name), xmlEsc(lb.Scheme), xmlEsc(lb.VpcID), xmlEsc(lb.Type)))
		return true

	case "DescribeLoadBalancers":
		lbs, _ := ListByAccount[LoadBalancer](ctx, s.store, sid, acct, "lb")
		var items strings.Builder
		for _, lb := range lbs {
			if !sameRegion(lb.Region, reg) {
				continue
			}
			var extra strings.Builder
			if len(lb.SubnetIDs) > 0 {
				var azXML strings.Builder
				for _, subID := range lb.SubnetIDs {
					if subID == "" {
						continue
					}
					zone := ""
					if s.ec2Store != nil {
						var sub ec2cp.Subnet
						if ok, _ := s.ec2Store.Get(ctx, sid, "subnet", subID, &sub); ok {
							zone = sub.AvailabilityZone
						}
					}
					fmt.Fprintf(&azXML, `<member><ZoneName>%s</ZoneName><SubnetId>%s</SubnetId></member>`, xmlEsc(zone), xmlEsc(subID))
				}
				if azXML.Len() > 0 {
					fmt.Fprintf(&extra, `<AvailabilityZones>%s</AvailabilityZones>`, azXML.String())
				}
			}
			if len(lb.SecurityGroupIDs) > 0 {
				var sgXML strings.Builder
				for _, sgID := range lb.SecurityGroupIDs {
					if sgID == "" {
						continue
					}
					fmt.Fprintf(&sgXML, `<member>%s</member>`, xmlEsc(sgID))
				}
				if sgXML.Len() > 0 {
					fmt.Fprintf(&extra, `<SecurityGroups>%s</SecurityGroups>`, sgXML.String())
				}
			}
			fmt.Fprintf(&items, `<member><LoadBalancerArn>%s</LoadBalancerArn><DNSName>%s</DNSName><LoadBalancerName>%s</LoadBalancerName><Scheme>%s</Scheme><VpcId>%s</VpcId><Type>%s</Type><State><Code>%s</Code></State>%s</member>`,
				xmlEsc(lb.ARN), xmlEsc(lb.DNSName), xmlEsc(lb.Name), xmlEsc(lb.Scheme), xmlEsc(lb.VpcID), xmlEsc(lb.Type), xmlEsc(lb.State), extra.String())
		}
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<DescribeLoadBalancersResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><DescribeLoadBalancersResult><LoadBalancers>%s</LoadBalancers></DescribeLoadBalancersResult></DescribeLoadBalancersResponse>`, items.String()))
		return true

	case "DeleteLoadBalancer":
		arn := f.Get("LoadBalancerArn")
		var lb LoadBalancer
		if ok, _ := s.store.Get(ctx, sid, "lb", arn, &lb); !ok || !ownsAccount(lb.AccountID, acct) || !sameRegion(lb.Region, reg) {
			writeELBError(w, http.StatusBadRequest, "LoadBalancerNotFound", "load balancer not found")
			return true
		}
		if strings.EqualFold(lb.Attributes["deletion_protection.enabled"], "true") {
			writeELBError(w, http.StatusBadRequest, "OperationNotPermitted", "Load balancer cannot be deleted because deletion protection is enabled")
			return true
		}
		listeners, _ := ListByAccount[Listener](ctx, s.store, sid, acct, "listener")
		rules, _ := ListByAccount[Rule](ctx, s.store, sid, acct, "rule")
		deletedLS := map[string]bool{}
		for _, ls := range listeners {
			if ls.LoadBalancerARN == arn {
				deletedLS[ls.ARN] = true
				if s.nlb != nil {
					s.nlb.StopListener(sid, ls.ARN)
				}
				s.deleteRRBySubstr(sid, ls.ARN)
				_ = s.store.Delete(ctx, sid, "listener", ls.ARN)
			}
		}
		for _, rl := range rules {
			if deletedLS[rl.ListenerARN] {
				s.deleteRRBySubstr(sid, rl.ARN)
				_ = s.store.Delete(ctx, sid, "rule", rl.ARN)
			}
		}
		_ = s.store.Delete(ctx, sid, "lb", arn)
		writeELBXML(w, http.StatusOK, `<DeleteLoadBalancerResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><DeleteLoadBalancerResult/></DeleteLoadBalancerResponse>`)
		return true

	case "CreateTargetGroup":
		name := f.Get("Name")
		vpcID := f.Get("VpcId")
		targetType := strings.ToLower(strings.TrimSpace(f.Get("TargetType")))
		if targetType == "" {
			targetType = "instance"
		}
		if targetType != "instance" && targetType != "ip" && targetType != "lambda" {
			writeELBError(w, http.StatusBadRequest, "ValidationError", "TargetType must be instance, ip, or lambda")
			return true
		}
		if name == "" || (targetType != "lambda" && vpcID == "") {
			writeELBError(w, http.StatusBadRequest, "ValidationError", "Name and VpcId are required")
			return true
		}
		if vpcID != "" {
			var v ec2cp.VPC
			if ok, _ := s.ec2Store.Get(ctx, sid, "vpc", vpcID, &v); !ok || !ownsAccount(v.AccountID, acct) || !sameRegion(v.Region, reg) {
				writeELBError(w, http.StatusBadRequest, "ValidationError", "vpc not found: "+vpcID)
				return true
			}
		}
		port, _ := strconv.Atoi(f.Get("Port"))
		if port <= 0 && targetType != "lambda" {
			port = 80
		}
		proto := f.Get("Protocol")
		if proto == "" && targetType != "lambda" {
			proto = "HTTP"
		}
		hcPath := f.Get("HealthCheckPath")
		if hcPath == "" {
			hcPath = "/"
		}
		if !validHealthCheckPath(hcPath) {
			writeELBError(w, http.StatusBadRequest, "ValidationError", "invalid HealthCheckPath: must start with / and contain no @ or whitespace")
			return true
		}
		hcPort, _ := strconv.Atoi(f.Get("HealthCheckPort"))
		if hcPort <= 0 {
			hcPort = port
		}
		hcInterval, _ := strconv.Atoi(f.Get("HealthCheckIntervalSeconds"))
		hcTimeout, _ := strconv.Atoi(f.Get("HealthCheckTimeoutSeconds"))
		healthyThresh, _ := strconv.Atoi(f.Get("HealthyThresholdCount"))
		unhealthyThresh, _ := strconv.Atoi(f.Get("UnhealthyThresholdCount"))
		matcher := f.Get("Matcher.HttpCode")
		shortID := strings.TrimPrefix(newID("tg"), "tg-")
		arn := fmt.Sprintf("arn:aws:elasticloadbalancing:%s:%s:targetgroup/%s/%s", reg, acct, name, shortID)
		tg := TargetGroup{
			ARN: arn, Name: name, AccountID: acct, Region: reg, Protocol: proto, Port: port,
			VpcID: vpcID, TargetType: targetType, HealthCheckPath: hcPath, HealthCheckPort: hcPort,
			HealthCheckIntervalSeconds: hcInterval, HealthCheckTimeoutSeconds: hcTimeout,
			HealthyThresholdCount: healthyThresh, UnhealthyThresholdCount: unhealthyThresh,
			MatcherHTTPCode: matcher,
		}
		_ = s.store.Put(ctx, sid, acct, reg, "tg", arn, tg)
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<CreateTargetGroupResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><CreateTargetGroupResult><TargetGroups><member><TargetGroupArn>%s</TargetGroupArn><TargetGroupName>%s</TargetGroupName><Protocol>%s</Protocol><Port>%d</Port><VpcId>%s</VpcId><TargetType>%s</TargetType><HealthCheckPath>%s</HealthCheckPath></member></TargetGroups></CreateTargetGroupResult></CreateTargetGroupResponse>`, xmlEsc(tg.ARN), xmlEsc(tg.Name), xmlEsc(tg.Protocol), tg.Port, xmlEsc(tg.VpcID), xmlEsc(tg.TargetType), xmlEsc(tg.HealthCheckPath)))
		return true

	case "DescribeTargetGroups":
		tgs, _ := ListByAccount[TargetGroup](ctx, s.store, sid, acct, "tg")
		var items strings.Builder
		for _, tg := range tgs {
			if !sameRegion(tg.Region, reg) {
				continue
			}
			tt := tg.TargetType
			if tt == "" {
				tt = "instance"
			}
			var extra strings.Builder
			if tg.HealthCheckPort > 0 {
				fmt.Fprintf(&extra, `<HealthCheckPort>%d</HealthCheckPort>`, tg.HealthCheckPort)
			}
			if tg.HealthCheckIntervalSeconds > 0 {
				fmt.Fprintf(&extra, `<HealthCheckIntervalSeconds>%d</HealthCheckIntervalSeconds>`, tg.HealthCheckIntervalSeconds)
			}
			if tg.HealthCheckTimeoutSeconds > 0 {
				fmt.Fprintf(&extra, `<HealthCheckTimeoutSeconds>%d</HealthCheckTimeoutSeconds>`, tg.HealthCheckTimeoutSeconds)
			}
			if tg.HealthyThresholdCount > 0 {
				fmt.Fprintf(&extra, `<HealthyThresholdCount>%d</HealthyThresholdCount>`, tg.HealthyThresholdCount)
			}
			if tg.UnhealthyThresholdCount > 0 {
				fmt.Fprintf(&extra, `<UnhealthyThresholdCount>%d</UnhealthyThresholdCount>`, tg.UnhealthyThresholdCount)
			}
			if tg.MatcherHTTPCode != "" {
				fmt.Fprintf(&extra, `<Matcher><HttpCode>%s</HttpCode></Matcher>`, xmlEsc(tg.MatcherHTTPCode))
			}
			fmt.Fprintf(&items, `<member><TargetGroupArn>%s</TargetGroupArn><TargetGroupName>%s</TargetGroupName><Protocol>%s</Protocol><Port>%d</Port><VpcId>%s</VpcId><TargetType>%s</TargetType><HealthCheckPath>%s</HealthCheckPath>%s</member>`,
				xmlEsc(tg.ARN), xmlEsc(tg.Name), xmlEsc(tg.Protocol), tg.Port, xmlEsc(tg.VpcID), xmlEsc(tt), xmlEsc(tg.HealthCheckPath), extra.String())
		}
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<DescribeTargetGroupsResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><DescribeTargetGroupsResult><TargetGroups>%s</TargetGroups></DescribeTargetGroupsResult></DescribeTargetGroupsResponse>`, items.String()))
		return true

	case "DeleteTargetGroup":
		arn := f.Get("TargetGroupArn")
		var tg TargetGroup
		if ok, _ := s.store.Get(ctx, sid, "tg", arn, &tg); !ok || !ownsAccount(tg.AccountID, acct) || !sameRegion(tg.Region, reg) {
			writeELBError(w, http.StatusBadRequest, "TargetGroupNotFound", "target group not found")
			return true
		}
		s.clearTGHealthState(sid, arn)
		_ = s.store.Delete(ctx, sid, "tg", arn)
		writeELBXML(w, http.StatusOK, `<DeleteTargetGroupResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><DeleteTargetGroupResult/></DeleteTargetGroupResponse>`)
		return true

	case "RegisterTargets":
		arn := f.Get("TargetGroupArn")
		s.tgMu.Lock()
		defer s.tgMu.Unlock()
		var tg TargetGroup
		if ok, _ := s.store.Get(ctx, sid, "tg", arn, &tg); !ok || !ownsAccount(tg.AccountID, acct) || !sameRegion(tg.Region, reg) {
			writeELBError(w, http.StatusBadRequest, "TargetGroupNotFound", "target group not found")
			return true
		}
		for i := 1; i <= 20; i++ {
			id := f.Get(fmt.Sprintf("Targets.member.%d.Id", i))
			if id == "" {
				break
			}
			switch tg.TargetType {
			case "lambda":
				if !strings.HasPrefix(id, "arn:") || !strings.Contains(id, ":function:") {
					writeELBError(w, http.StatusBadRequest, "InvalidTarget", "invalid Lambda target ARN: "+id)
					return true
				}
			case "ip":
				addr, err := netip.ParseAddr(id)
				if err != nil || !addr.Is4() {
					writeELBError(w, http.StatusBadRequest, "InvalidTarget", "invalid IPv4 target: "+id)
					return true
				}
				var vpc ec2cp.VPC
				if vok, _ := s.ec2Store.Get(ctx, sid, "vpc", tg.VpcID, &vpc); vok && vpc.CidrBlock != "" {
					if pfx, err := netip.ParsePrefix(vpc.CidrBlock); err == nil && !pfx.Contains(addr) {
						writeELBError(w, http.StatusBadRequest, "InvalidTarget", fmt.Sprintf("IP target %s is outside VPC CIDR %s", addr.String(), vpc.CidrBlock))
						return true
					}
				}
			default:
				var inst ec2cp.Instance
				if ok, _ := s.ec2Store.Get(ctx, sid, "instance", id, &inst); !ok || !ownsAccount(inst.AccountID, acct) || !sameRegion(inst.Region, reg) {
					writeELBError(w, http.StatusBadRequest, "InvalidTarget", "instance not found: "+id)
					return true
				}
			}
			port, _ := strconv.Atoi(f.Get(fmt.Sprintf("Targets.member.%d.Port", i)))
			if port <= 0 {
				port = tg.Port
			}
			dup := false
			for _, ex := range tg.Targets {
				if ex.ID == id && ex.Port == port {
					dup = true
					break
				}
			}
			if !dup {
				tg.Targets = append(tg.Targets, Target{ID: id, Port: port})
			}
		}
		_ = s.store.Put(ctx, sid, acct, reg, "tg", tg.ARN, tg)
		writeELBXML(w, http.StatusOK, `<RegisterTargetsResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><RegisterTargetsResult/></RegisterTargetsResponse>`)
		return true

	case "DeregisterTargets":
		arn := f.Get("TargetGroupArn")
		s.tgMu.Lock()
		defer s.tgMu.Unlock()
		var tg TargetGroup
		if ok, _ := s.store.Get(ctx, sid, "tg", arn, &tg); !ok || !ownsAccount(tg.AccountID, acct) || !sameRegion(tg.Region, reg) {
			writeELBError(w, http.StatusBadRequest, "TargetGroupNotFound", "target group not found")
			return true
		}
		drop := map[string]bool{}
		for i := 1; i <= 20; i++ {
			if id := f.Get(fmt.Sprintf("Targets.member.%d.Id", i)); id != "" {
				drop[id] = true
			}
		}
		kept := make([]Target, 0, len(tg.Targets))
		for _, t := range tg.Targets {
			if !drop[t.ID] {
				kept = append(kept, t)
			} else {
				s.deleteTargetHealthState(sid, arn, t.ID, t.Port)
			}
		}
		tg.Targets = kept
		_ = s.store.Put(ctx, sid, acct, reg, "tg", tg.ARN, tg)
		writeELBXML(w, http.StatusOK, `<DeregisterTargetsResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><DeregisterTargetsResult/></DeregisterTargetsResponse>`)
		return true

	case "DescribeTargetHealth":
		arn := f.Get("TargetGroupArn")
		var tg TargetGroup
		if ok, _ := s.store.Get(ctx, sid, "tg", arn, &tg); !ok || !ownsAccount(tg.AccountID, acct) || !sameRegion(tg.Region, reg) {
			writeELBError(w, http.StatusBadRequest, "TargetGroupNotFound", "target group not found")
			return true
		}
		descs := s.EvaluateTargetHealth(ctx, sid, tg)
		var items strings.Builder
		for _, d := range descs {
			fmt.Fprintf(&items, `<member><Target><Id>%s</Id><Port>%d</Port></Target><HealthCheckPort>%d</HealthCheckPort><TargetHealth><State>%s</State><Reason>%s</Reason><Description>%s</Description></TargetHealth></member>`,
				xmlEsc(d.TargetID), d.Port, tg.HealthCheckPort, d.State, xmlEsc(d.Reason), xmlEsc(d.Description))
		}
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<DescribeTargetHealthResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><DescribeTargetHealthResult><TargetHealthDescriptions>%s</TargetHealthDescriptions></DescribeTargetHealthResult></DescribeTargetHealthResponse>`, items.String()))
		return true

	case "CreateListener":
		lbARN := f.Get("LoadBalancerArn")
		var lb LoadBalancer
		if ok, _ := s.store.Get(ctx, sid, "lb", lbARN, &lb); !ok || !ownsAccount(lb.AccountID, acct) || !sameRegion(lb.Region, reg) {
			writeELBError(w, http.StatusBadRequest, "LoadBalancerNotFound", "load balancer not found")
			return true
		}
		port, _ := strconv.Atoi(f.Get("Port"))
		if port <= 0 {
			port = 80
		}
		proto := f.Get("Protocol")
		if proto == "" {
			proto = "HTTP"
		}
		acts, errStatus, errCode, errMsg := s.parseActions(ctx, sid, acct, reg, f, "DefaultActions")
		if errCode != "" {
			writeELBError(w, errStatus, errCode, errMsg)
			return true
		}
		certs := parseListenerCerts(f)
		sslPolicy := f.Get("SslPolicy")
		alpnPolicy := parseAlpnPolicy(f)
		arn := fmt.Sprintf("%s/listener/%s", lbARN, strings.TrimPrefix(newID("ls"), "ls-"))
		ls := Listener{
			ARN: arn, LoadBalancerARN: lbARN, AccountID: acct, Region: reg,
			Protocol: proto, Port: port, SslPolicy: sslPolicy, AlpnPolicy: alpnPolicy,
			Certificates: certs, DefaultActions: acts,
		}
		_ = s.store.Put(ctx, sid, acct, reg, "listener", arn, ls)
		if s.nlb != nil && isNLBTCPListener(lb.Type, proto) {
			_, _ = s.nlb.StartListener(context.Background(), sid, lb.DNSName, arn, "127.0.0.1:0", port)
		}
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<CreateListenerResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><CreateListenerResult><Listeners>%s</Listeners></CreateListenerResult></CreateListenerResponse>`, formatListenerXML(ls)))
		return true

	case "DescribeListeners":
		lbARN := f.Get("LoadBalancerArn")
		all, _ := ListByAccount[Listener](ctx, s.store, sid, acct, "listener")
		var items strings.Builder
		for _, ls := range all {
			if !sameRegion(ls.Region, reg) {
				continue
			}
			if lbARN != "" && ls.LoadBalancerARN != lbARN {
				continue
			}
			items.WriteString(formatListenerXML(ls))
		}
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<DescribeListenersResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><DescribeListenersResult><Listeners>%s</Listeners></DescribeListenersResult></DescribeListenersResponse>`, items.String()))
		return true

	case "DeleteListener":
		arn := f.Get("ListenerArn")
		var ls Listener
		if ok, _ := s.store.Get(ctx, sid, "listener", arn, &ls); !ok || !ownsAccount(ls.AccountID, acct) || !sameRegion(ls.Region, reg) {
			writeELBError(w, http.StatusBadRequest, "ListenerNotFound", "listener not found")
			return true
		}
		if s.nlb != nil {
			s.nlb.StopListener(sid, arn)
		}
		rules, _ := ListByAccount[Rule](ctx, s.store, sid, acct, "rule")
		for _, rl := range rules {
			if rl.ListenerARN == arn {
				s.deleteRRBySubstr(sid, rl.ARN)
				_ = s.store.Delete(ctx, sid, "rule", rl.ARN)
			}
		}
		s.deleteRRBySubstr(sid, arn)
		_ = s.store.Delete(ctx, sid, "listener", arn)
		writeELBXML(w, http.StatusOK, `<DeleteListenerResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><DeleteListenerResult/></DeleteListenerResponse>`)
		return true

	case "CreateRule":
		lsARN := f.Get("ListenerArn")
		var ls Listener
		if ok, _ := s.store.Get(ctx, sid, "listener", lsARN, &ls); !ok || !ownsAccount(ls.AccountID, acct) || !sameRegion(ls.Region, reg) {
			writeELBError(w, http.StatusBadRequest, "ListenerNotFound", "listener not found")
			return true
		}
		prio, _ := strconv.Atoi(f.Get("Priority"))
		if prio <= 0 {
			prio = 1
		}
		conds := parseConditions(f, "Conditions")
		acts, errStatus, errCode, errMsg := s.parseActions(ctx, sid, acct, reg, f, "Actions")
		if errCode != "" {
			writeELBError(w, errStatus, errCode, errMsg)
			return true
		}
		arn := fmt.Sprintf("%s/rule/%s", lsARN, strings.TrimPrefix(newID("rl"), "rl-"))
		rule := Rule{ARN: arn, ListenerARN: lsARN, AccountID: acct, Region: reg, Priority: prio, Conditions: conds, Actions: acts}
		_ = s.store.Put(ctx, sid, acct, reg, "rule", arn, rule)
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<CreateRuleResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><CreateRuleResult><Rules><member><RuleArn>%s</RuleArn><Priority>%d</Priority><Conditions>%s</Conditions><Actions>%s</Actions><IsDefault>false</IsDefault></member></Rules></CreateRuleResult></CreateRuleResponse>`, xmlEsc(rule.ARN), rule.Priority, formatConditionsXML(rule.Conditions), formatActionsXML(rule.Actions)))
		return true

	case "DescribeRules":
		lsARN := f.Get("ListenerArn")
		all, _ := ListByAccount[Rule](ctx, s.store, sid, acct, "rule")
		var items strings.Builder
		for _, rl := range all {
			if !sameRegion(rl.Region, reg) {
				continue
			}
			if lsARN != "" && rl.ListenerARN != lsARN {
				continue
			}
			fmt.Fprintf(&items, `<member><RuleArn>%s</RuleArn><Priority>%d</Priority><Conditions>%s</Conditions><Actions>%s</Actions><IsDefault>false</IsDefault></member>`, xmlEsc(rl.ARN), rl.Priority, formatConditionsXML(rl.Conditions), formatActionsXML(rl.Actions))
		}
		writeELBXML(w, http.StatusOK, fmt.Sprintf(`<DescribeRulesResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><DescribeRulesResult><Rules>%s</Rules></DescribeRulesResult></DescribeRulesResponse>`, items.String()))
		return true

	case "DeleteRule":
		arn := f.Get("RuleArn")
		var rl Rule
		if ok, _ := s.store.Get(ctx, sid, "rule", arn, &rl); !ok || !ownsAccount(rl.AccountID, acct) || !sameRegion(rl.Region, reg) {
			writeELBError(w, http.StatusBadRequest, "RuleNotFound", "rule not found")
			return true
		}
		s.deleteRRBySubstr(sid, arn)
		_ = s.store.Delete(ctx, sid, "rule", arn)
		writeELBXML(w, http.StatusOK, `<DeleteRuleResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><DeleteRuleResult/></DeleteRuleResponse>`)
		return true
	}
	return false
}

func xmlEsc(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}

func writeELBXML(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>` + body))
}

func writeELBError(w http.ResponseWriter, status int, code, msg string) {
	writeELBXML(w, status, fmt.Sprintf(`<ErrorResponse xmlns="http://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><Error><Type>Sender</Type><Code>%s</Code><Message>%s</Message></Error></ErrorResponse>`, xmlEsc(code), xmlEsc(msg)))
}
