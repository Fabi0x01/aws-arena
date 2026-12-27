package reconciler

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log"
	"strings"
	"sync"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

type Config struct {
	RouterImage         string
	EC2AL2023Image      string
	EC2UbuntuImage      string
	GatewayInternalAddr string
	AirGapped           bool
}

type Reconciler struct {
	docker dockerctl.Client
	store  *ec2cp.Store
	cfg    Config

	reconcileMu          sync.Mutex
	mu                   sync.RWMutex
	stopped              map[string]bool
	ingressTargets       map[string]ingressEntry // key: sessionID|publicIP-or-dashed
	routerByVPC          map[string]string       // key: sessionID|vpcID -> container name
	ec2Containers        map[string]string       // key: sessionID|instanceID -> container ID
	ec2Binds             map[string][]string     // key: sessionID|instanceID -> sorted mounted binds
	extraSGMembers       func(ctx context.Context, sessionID, accountID string) map[string][]string
	route53Resolver      func(ctx context.Context, sessionID, accountID, vpcID string) []Route53Record
	onFlowLog            func(ctx context.Context, sessionID, accountID, region, logGroup, line string)
	tgwRoutesByVPC       map[string]map[string]bool   // key: sessionID|vpcID -> set of pushed CIDRs
	tgwPolicyRulesByVPC  map[string]map[string]bool   // key: sessionID|vpcID -> set of policy-routed subnet CIDRs
	tgwPolicyTablesByVPC map[string]map[int]bool      // key: sessionID|vpcID -> set of active policy routing table IDs (100+)
	tgwAttIP             map[string]string            // key: sessionID|tgwID|attID -> stable 100.64.x.y IP
	tgwSlot              map[string]int               // key: sessionID|tgwID -> stable slot (1..250)
	tgwConnected         map[string]map[string]string // key: sessionID|tgwID -> routerName -> attID
	tunnelTokens         map[string]string            // key: sessionID -> hex tunnel token
	routerMgmtIP         map[string]string            // key: sessionID|vpcID -> aws-arena-mgmt IP
	naclTablesByVPC      map[string]map[string]bool   // key: sessionID|vpcID -> set of active arena_nacl_* tables
	efsDNSByVPC          map[string]bool              // key: sessionID|vpcID -> true if EFS DNS records were written
	pcxSlot              map[string]int               // key: sessionID|pcxID -> stable slot (1..250)
	pcxConnected         map[string]map[string]string // key: sessionID|pcxID -> routerName -> ip
	pcxRoutesByVPC       map[string]map[string]bool   // key: sessionID|vpcID -> set of pushed peering CIDRs
	postReconcile        func(ctx context.Context, sessionID string)
}

type ingressEntry struct {
	routerName string
	targetIP   string
	targetPort int
}

func New(docker dockerctl.Client, store *ec2cp.Store, cfg Config) *Reconciler {
	return &Reconciler{
		docker:               docker,
		store:                store,
		cfg:                  cfg,
		stopped:              make(map[string]bool),
		ingressTargets:       make(map[string]ingressEntry),
		routerByVPC:          make(map[string]string),
		ec2Containers:        make(map[string]string),
		ec2Binds:             make(map[string][]string),
		tgwRoutesByVPC:       make(map[string]map[string]bool),
		tgwPolicyRulesByVPC:  make(map[string]map[string]bool),
		tgwPolicyTablesByVPC: make(map[string]map[int]bool),
		tgwAttIP:             make(map[string]string),
		tgwSlot:              make(map[string]int),
		tgwConnected:         make(map[string]map[string]string),
		tunnelTokens:         make(map[string]string),
		routerMgmtIP:         make(map[string]string),
		naclTablesByVPC:      make(map[string]map[string]bool),
		efsDNSByVPC:          make(map[string]bool),
		pcxSlot:              make(map[string]int),
		pcxConnected:         make(map[string]map[string]string),
		pcxRoutesByVPC:       make(map[string]map[string]bool),
	}
}

func (r *Reconciler) SetAirGapped(v bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cfg.AirGapped = v
}

// SetExtraSGMembers registers a callback supplying additional SG member IPs
// (e.g., ECS tasks, EKS nodes) for SG-to-SG nftables sets.
func (r *Reconciler) SetExtraSGMembers(fn func(ctx context.Context, sessionID, accountID string) map[string][]string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.extraSGMembers = fn
}

// SetRoute53Resolver registers a callback returning private hosted zone records for a VPC.
func (r *Reconciler) SetRoute53Resolver(fn func(ctx context.Context, sessionID, accountID, vpcID string) []Route53Record) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.route53Resolver = fn
}

// SetFlowLogSink registers a callback invoked with formatted v2 VPC Flow Log records.
func (r *Reconciler) SetFlowLogSink(fn func(ctx context.Context, sessionID, accountID, region, logGroup, line string)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onFlowLog = fn
}

// SetPostReconcileHook registers a callback run after ReconcileNow finishes updating VPC/EC2/SG state.
func (r *Reconciler) SetPostReconcileHook(fn func(ctx context.Context, sessionID string)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.postReconcile = fn
}

// RouterForVPCSession returns the vpc-router container name for (sessionID, vpcID), if reconciled.
func (r *Reconciler) RouterForVPCSession(sessionID, vpcID string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.routerByVPC[sessionID+"|"+vpcID]
}

// TunnelToken returns the per-session vpc-agent control tunnel token, generating one if unset.
func (r *Reconciler) TunnelToken(sessionID string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if tok := r.tunnelTokens[sessionID]; tok != "" {
		return tok
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return ""
	}
	tok := hex.EncodeToString(raw[:])
	r.tunnelTokens[sessionID] = tok
	return tok
}

// SetTunnelToken sets an explicit control tunnel token for sessionID.
func (r *Reconciler) SetTunnelToken(sessionID, token string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tunnelTokens[sessionID] = token
}

// ClearStopped clears the stopped guard for sessionID so reconciles can resume.
func (r *Reconciler) ClearStopped(sessionID string) {
	r.mu.Lock()
	delete(r.stopped, sessionID)
	r.mu.Unlock()
}

func (r *Reconciler) isStopped(sessionID string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.stopped[sessionID]
}

func isPausableRole(role string) bool {
	return role == "vpc-router" || role == "router" || role == "ec2"
}

// PauseSession blocks new reconciliations for sessionID and pauses all vpc-router and ec2
// containers belonging to sessionID without removing any containers, networks, volumes, or images.
func (r *Reconciler) PauseSession(ctx context.Context, sessionID string) error {
	r.mu.Lock()
	r.stopped[sessionID] = true
	r.mu.Unlock()
	r.reconcileMu.Lock()
	defer r.reconcileMu.Unlock()

	ctrs, _, _, err := r.docker.ListResourcesByLabel(ctx, "aws-arena.session", sessionID)
	if err != nil {
		return err
	}
	var firstErr error
	for _, ctr := range ctrs {
		if !isPausableRole(ctr.Labels["aws-arena.role"]) {
			continue
		}
		if err := r.docker.PauseContainer(ctx, ctr.ID); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// ResumeSession clears the stopped guard for sessionID and unpauses or starts existing
// vpc-router and ec2 containers belonging to sessionID.
func (r *Reconciler) ResumeSession(ctx context.Context, sessionID string) error {
	r.reconcileMu.Lock()
	defer r.reconcileMu.Unlock()
	r.ClearStopped(sessionID)

	ctrs, _, _, err := r.docker.ListResourcesByLabel(ctx, "aws-arena.session", sessionID)
	if err != nil {
		return err
	}
	var firstErr error
	for _, ctr := range ctrs {
		if !isPausableRole(ctr.Labels["aws-arena.role"]) {
			continue
		}
		info, iErr := r.docker.InspectContainer(ctx, ctr.ID)
		if iErr != nil {
			if firstErr == nil {
				firstErr = iErr
			}
			continue
		}
		if info.Paused {
			if uErr := r.docker.UnpauseContainer(ctx, ctr.ID); uErr != nil && firstErr == nil {
				firstErr = uErr
			}
		} else if !info.Running {
			if sErr := r.docker.StartContainer(ctx, ctr.ID); sErr != nil && firstErr == nil {
				firstErr = sErr
			}
		}
	}
	return firstErr
}

// RouterMgmtIP returns the cached aws-arena-mgmt IP for (sessionID, vpcID), if discovered.
func (r *Reconciler) RouterMgmtIP(sessionID, vpcID string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.routerMgmtIP[sessionID+"|"+vpcID]
}

// RouterTunnelByName returns the cached (aws-arena-mgmt IP, tunnel token) for a vpc-router container name.
func (r *Reconciler) RouterTunnelByName(routerName string) (mgmtIP, token string) {
	if routerName == "" {
		return "", ""
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for k, name := range r.routerByVPC {
		if name == routerName {
			sid, _, _ := strings.Cut(k, "|")
			return r.routerMgmtIP[k], r.tunnelTokens[sid]
		}
	}
	return "", ""
}

// RouterForVPC returns the vpc-router container name for vpcID, if reconciled.
func (r *Reconciler) RouterForVPC(vpcID string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	suffix := "|" + vpcID
	for k, v := range r.routerByVPC {
		if strings.HasSuffix(k, suffix) {
			return v
		}
	}
	return ""
}

func (r *Reconciler) Start(ctx context.Context, events <-chan ec2cp.ReconcileEvent) {
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-events:
				if !ok {
					return
				}
				if err := r.ReconcileNow(ctx, ev.SessionID); err != nil {
					log.Printf("reconcile %s: %v", ev.SessionID, err)
				}
			}
		}
	}()
}

// ReconcileNow converges Docker networks, VPC routers, NACLs, VPCEs, EC2 containers, and SGs.
func (r *Reconciler) ReconcileNow(ctx context.Context, sessionID string) error {
	if r.store == nil {
		return nil
	}
	r.reconcileMu.Lock()
	defer r.reconcileMu.Unlock()
	r.mu.RLock()
	isStopped := r.stopped[sessionID]
	r.mu.RUnlock()
	if isStopped {
		return nil
	}
	vpcs, _ := ec2cp.ListTyped[ec2cp.VPC](ctx, r.store, sessionID, "vpc")
	subnets, _ := ec2cp.ListTyped[ec2cp.Subnet](ctx, r.store, sessionID, "subnet")
	igws, _ := ec2cp.ListTyped[ec2cp.InternetGateway](ctx, r.store, sessionID, "igw")
	nats, _ := ec2cp.ListTyped[ec2cp.NatGateway](ctx, r.store, sessionID, "nat")
	rtbs, _ := ec2cp.ListTyped[ec2cp.RouteTable](ctx, r.store, sessionID, "rtb")
	acls, _ := ec2cp.ListTyped[ec2cp.NetworkAcl](ctx, r.store, sessionID, "nacl")
	vpces, _ := ec2cp.ListTyped[ec2cp.VpcEndpoint](ctx, r.store, sessionID, "vpce")
	pcxs, _ := ec2cp.ListTyped[ec2cp.VpcPeering](ctx, r.store, sessionID, "peering")
	insts, _ := ec2cp.ListTyped[ec2cp.Instance](ctx, r.store, sessionID, "instance")
	sgs, _ := ec2cp.ListTyped[ec2cp.SecurityGroup](ctx, r.store, sessionID, "sg")
	tgws, _ := ec2cp.ListTyped[ec2cp.TransitGateway](ctx, r.store, sessionID, "tgw")
	tgwAtts, _ := ec2cp.ListTyped[ec2cp.TransitGatewayVpcAttachment](ctx, r.store, sessionID, "tgw_attach")
	tgwRTBs, _ := ec2cp.ListTyped[ec2cp.TransitGatewayRouteTable](ctx, r.store, sessionID, "tgw_rtb")

	if err := r.reconcileVPCs(ctx, sessionID, vpcs, subnets, igws, nats, rtbs, acls, vpces, pcxs, sgs, insts, tgwAtts); err != nil {
		return err
	}
	if err := r.reconcileTransitGateways(ctx, sessionID, vpcs, subnets, rtbs, tgws, tgwAtts, tgwRTBs); err != nil {
		return err
	}
	for i := range insts {
		_ = r.ReconcileInstance(ctx, sessionID, insts[i])
	}
	insts, _ = ec2cp.ListTyped[ec2cp.Instance](ctx, r.store, sessionID, "instance")
	r.updateIngressMap(sessionID, vpcs, insts)
	_ = r.reconcileSGs(ctx, sessionID, sgs, insts)
	r.mu.RLock()
	hook := r.postReconcile
	r.mu.RUnlock()
	if hook != nil {
		hook(ctx, sessionID)
	}
	return nil
}

func (r *Reconciler) TeardownSession(ctx context.Context, sessionID string) error {
	r.mu.Lock()
	r.stopped[sessionID] = true
	r.mu.Unlock()
	r.reconcileMu.Lock()
	defer r.reconcileMu.Unlock()
	ctrs, nets, vols, err := r.docker.ListByLabel(ctx, "aws-arena.session", sessionID)
	if err != nil {
		return err
	}
	for _, id := range ctrs {
		_ = r.docker.StopRemoveContainer(ctx, id)
	}
	for _, id := range nets {
		_ = r.docker.RemoveNetwork(ctx, id)
	}
	for _, v := range vols {
		_ = r.docker.RemoveVolume(ctx, v)
	}
	if imgs, err := r.docker.ListImagesByLabel(ctx, "aws-arena.session", sessionID); err == nil {
		for _, id := range imgs {
			_ = r.docker.RemoveImage(ctx, id, true)
		}
	}
	prefix := sessionID + "|"
	r.mu.Lock()
	for k := range r.ingressTargets {
		if strings.HasPrefix(k, prefix) {
			delete(r.ingressTargets, k)
		}
	}
	for k := range r.routerByVPC {
		if strings.HasPrefix(k, prefix) {
			delete(r.routerByVPC, k)
		}
	}
	for k := range r.ec2Containers {
		if strings.HasPrefix(k, prefix) {
			delete(r.ec2Containers, k)
		}
	}
	for k := range r.ec2Binds {
		if strings.HasPrefix(k, prefix) {
			delete(r.ec2Binds, k)
		}
	}
	for k := range r.tgwRoutesByVPC {
		if strings.HasPrefix(k, prefix) {
			delete(r.tgwRoutesByVPC, k)
		}
	}
	for k := range r.tgwPolicyRulesByVPC {
		if strings.HasPrefix(k, prefix) {
			delete(r.tgwPolicyRulesByVPC, k)
		}
	}
	for k := range r.tgwPolicyTablesByVPC {
		if strings.HasPrefix(k, prefix) {
			delete(r.tgwPolicyTablesByVPC, k)
		}
	}
	for k := range r.tgwAttIP {
		if strings.HasPrefix(k, prefix) {
			delete(r.tgwAttIP, k)
		}
	}
	for k := range r.tgwSlot {
		if strings.HasPrefix(k, prefix) {
			delete(r.tgwSlot, k)
		}
	}
	for k := range r.tgwConnected {
		if strings.HasPrefix(k, prefix) {
			delete(r.tgwConnected, k)
		}
	}
	delete(r.tunnelTokens, sessionID)
	for k := range r.routerMgmtIP {
		if strings.HasPrefix(k, prefix) {
			delete(r.routerMgmtIP, k)
		}
	}
	for k := range r.naclTablesByVPC {
		if strings.HasPrefix(k, prefix) {
			delete(r.naclTablesByVPC, k)
		}
	}
	for k := range r.efsDNSByVPC {
		if strings.HasPrefix(k, prefix) {
			delete(r.efsDNSByVPC, k)
		}
	}
	for k := range r.pcxSlot {
		if strings.HasPrefix(k, prefix) {
			delete(r.pcxSlot, k)
		}
	}
	for k := range r.pcxConnected {
		if strings.HasPrefix(k, prefix) {
			delete(r.pcxConnected, k)
		}
	}
	for k := range r.pcxRoutesByVPC {
		if strings.HasPrefix(k, prefix) {
			delete(r.pcxRoutesByVPC, k)
		}
	}
	r.mu.Unlock()
	return nil
}
