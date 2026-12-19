package elbv2

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"sync"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/reconciler"
)

// TCPProxyManager manages ENI-scoped socat TCP proxy containers inside VPC subnets for
// RDS (Postgres/MySQL) and ElastiCache (Redis) listeners, with optional 127.0.0.1 host-port forwarding.
type TCPProxyManager struct {
	docker   dockerctl.Client
	store    *Store
	ec2Store *ec2cp.Store
	rec      *reconciler.Reconciler
	image    string

	mu      sync.Mutex
	stopped map[string]bool
}

func NewTCPProxyManager(docker dockerctl.Client, store *Store, ec2Store *ec2cp.Store, rec *reconciler.Reconciler, image string) *TCPProxyManager {
	if image == "" {
		image = "aws-arena/vpc-router:local"
	}
	return &TCPProxyManager{
		docker:   docker,
		store:    store,
		ec2Store: ec2Store,
		rec:      rec,
		image:    image,
		stopped:  make(map[string]bool),
	}
}

func (m *TCPProxyManager) Attach(ctx context.Context, sid, acct, reg, kind, resID, subnetID string, sgIDs []string, listenPort int, upstreamAddr string, hostPort int) (*TCPProxyRecord, error) {
	m.mu.Lock()
	if m.stopped[sid] {
		m.mu.Unlock()
		return nil, fmt.Errorf("session %s stopped", sid)
	}
	m.mu.Unlock()

	if listenPort <= 0 || listenPort > 65535 {
		return nil, fmt.Errorf("invalid listen port: %d", listenPort)
	}
	if upstreamAddr == "" {
		return nil, fmt.Errorf("upstream address required")
	}
	var sub ec2cp.Subnet
	ok, err := m.ec2Store.Get(ctx, sid, "subnet", subnetID, &sub)
	if err != nil || !ok || !ownsAccount(sub.AccountID, acct) {
		return nil, fmt.Errorf("subnet not found or unauthorized: %s", subnetID)
	}
	ip, err := ec2cp.AllocateNextIP(sub.CidrBlock, m.ec2Store.UsedSubnetIPs(ctx, sid, subnetID))
	if err != nil {
		return nil, err
	}
	if _, err := netip.ParseAddr(ip); err != nil {
		return nil, err
	}

	id := kind + "-" + resID
	name := fmt.Sprintf("aws-arena-tcpproxy-%s-%s", sid, id)
	_ = m.docker.StopRemoveContainer(ctx, name)

	var pb map[string]string
	if hostPort > 0 && hostPort <= 65535 {
		pb = map[string]string{
			fmt.Sprintf("%d/tcp", listenPort): fmt.Sprintf("127.0.0.1:%d", hostPort),
		}
	}
	cid, err := m.docker.RunContainer(ctx, dockerctl.ContainerSpec{
		Name:    name,
		Image:   m.image,
		Network: fmt.Sprintf("aws-arena-%s-%s", sid, subnetID),
		IP:      ip,
		CapDrop: []string{"ALL"},
		SecurityOpt: []string{"no-new-privileges"},
		PortBindings: pb,
		Cmd: []string{
			"socat",
			fmt.Sprintf("TCP-LISTEN:%d,fork,reuseaddr", listenPort),
			"TCP:" + upstreamAddr,
		},
		Labels: map[string]string{
			"aws-arena.session":  sid,
			"aws-arena.role":     "tcp-proxy",
			"aws-arena.account":  acct,
			"aws-arena.resource": id,
		},
	})
	if err != nil {
		return nil, err
	}

	if err := m.docker.ConnectNetwork(ctx, "aws-arena-mgmt", cid, ""); err != nil {
		_ = m.docker.StopRemoveContainer(context.Background(), cid)
		return nil, fmt.Errorf("connect tcp proxy to mgmt network: %w", err)
	}

	m.mu.Lock()
	if m.stopped[sid] {
		m.mu.Unlock()
		_ = m.docker.StopRemoveContainer(context.Background(), cid)
		return nil, fmt.Errorf("session %s stopped", sid)
	}
	m.mu.Unlock()

	if m.rec != nil && len(sgIDs) > 0 {
		upHost, upPortStr, splitErr := net.SplitHostPort(upstreamAddr)
		if splitErr == nil {
			upPort, _ := strconv.Atoi(upPortStr)
			_ = m.rec.ApplyTCPProxySecurityGroups(ctx, sid, cid, upHost, upPort, sgIDs)
		} else {
			_ = m.rec.ApplySecurityGroupsToContainer(ctx, sid, cid, sgIDs)
		}
	}
	rec := TCPProxyRecord{
		ID: id, ServiceKind: kind, ResourceID: resID, AccountID: acct, Region: reg,
		VpcID: sub.VpcID, SubnetID: subnetID, SecurityGroupIDs: sgIDs,
		PrivateIP: ip, ListenPort: listenPort, UpstreamAddr: upstreamAddr,
		HostPort: hostPort, ContainerID: cid,
	}
	if err := m.store.Put(ctx, sid, acct, reg, "tcp_proxy", id, rec); err != nil {
		_ = m.docker.StopRemoveContainer(context.Background(), cid)
		return nil, err
	}
	return &rec, nil
}

func (m *TCPProxyManager) SetHostPort(ctx context.Context, sid, acct, id string, hostPort int) (*TCPProxyRecord, error) {
	var existing TCPProxyRecord
	ok, err := m.store.Get(ctx, sid, "tcp_proxy", id, &existing)
	if err != nil || !ok || !ownsAccount(existing.AccountID, acct) {
		return nil, fmt.Errorf("tcp proxy not found: %s", id)
	}
	return m.Attach(ctx, sid, existing.AccountID, existing.Region, existing.ServiceKind, existing.ResourceID, existing.SubnetID, existing.SecurityGroupIDs, existing.ListenPort, existing.UpstreamAddr, hostPort)
}

func (m *TCPProxyManager) List(ctx context.Context, sid, acct string) ([]TCPProxyRecord, error) {
	return ListByAccount[TCPProxyRecord](ctx, m.store, sid, acct, "tcp_proxy")
}

func (m *TCPProxyManager) StopSession(ctx context.Context, sid string) error {
	m.mu.Lock()
	m.stopped[sid] = true
	m.mu.Unlock()
	recs, _ := ListByAccount[TCPProxyRecord](ctx, m.store, sid, "", "tcp_proxy")
	var firstErr error
	for _, r := range recs {
		if r.ContainerID != "" {
			if err := m.docker.StopRemoveContainer(ctx, r.ContainerID); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}
