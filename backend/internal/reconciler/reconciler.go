package reconciler

import (
	"context"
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

	reconcileMu    sync.Mutex
	mu             sync.RWMutex
	stopped        map[string]bool
	ingressTargets map[string]ingressEntry // key: sessionID|publicIP-or-dashed
	routerByVPC    map[string]string       // key: sessionID|vpcID -> container name
	ec2Containers  map[string]string       // key: sessionID|instanceID -> container ID
	extraSGMembers  func(ctx context.Context, sessionID, accountID string) map[string][]string
	route53Resolver func(ctx context.Context, sessionID, accountID, vpcID string) []Route53Record
	tgwRoutesByVPC  map[string]map[string]bool   // key: sessionID|vpcID -> set of pushed CIDRs
	tgwAttIP        map[string]string            // key: sessionID|tgwID|attID -> stable 100.64.x.y IP
	tgwSlot         map[string]int               // key: sessionID|tgwID -> stable slot (1..250)
	tgwConnected    map[string]map[string]string // key: sessionID|tgwID -> routerName -> attID
	postReconcile   func(ctx context.Context, sessionID string)
}

type ingressEntry struct {
	routerName string
	targetIP   string
	targetPort int
}

func New(docker dockerctl.Client, store *ec2cp.Store, cfg Config) *Reconciler {
	return &Reconciler{
		docker:         docker,
		store:          store,
		cfg:            cfg,
		stopped:        make(map[string]bool),
		ingressTargets: make(map[string]ingressEntry),
		routerByVPC:    make(map[string]string),
		ec2Containers:  make(map[string]string),
		tgwRoutesByVPC: make(map[string]map[string]bool),
		tgwAttIP:       make(map[string]string),
		tgwSlot:        make(map[string]int),
		tgwConnected:   make(map[string]map[string]string),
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

	if err := r.reconcileVPCs(ctx, sessionID, vpcs, subnets, igws, nats, rtbs, acls, vpces, pcxs); err != nil {
		return err
	}
	tgws, _ := ec2cp.ListTyped[ec2cp.TransitGateway](ctx, r.store, sessionID, "tgw")
	tgwAtts, _ := ec2cp.ListTyped[ec2cp.TransitGatewayVpcAttachment](ctx, r.store, sessionID, "tgw_attach")
	tgwRTBs, _ := ec2cp.ListTyped[ec2cp.TransitGatewayRouteTable](ctx, r.store, sessionID, "tgw_rtb")
	if err := r.reconcileTransitGateways(ctx, sessionID, vpcs, rtbs, tgws, tgwAtts, tgwRTBs); err != nil {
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
	for k := range r.tgwRoutesByVPC {
		if strings.HasPrefix(k, prefix) {
			delete(r.tgwRoutesByVPC, k)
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
	r.mu.Unlock()
	return nil
}
