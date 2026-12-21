package elbv2

import (
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
)

// ProxyNLBTCP forwards a raw TCP connection bidirectionally through a vpc-agent
// CONNECT tunnel to targetIP:port, propagating TCP half-close (CloseWrite).
func ProxyNLBTCP(ctx context.Context, clientConn net.Conn, routerMgmtIP, tunnelToken, targetIP string, port int) error {
	if clientConn == nil {
		return fmt.Errorf("client connection is nil")
	}
	dial := TunnelDialer(routerMgmtIP, tunnelToken)
	upstream, err := dial(ctx, "tcp", net.JoinHostPort(targetIP, strconv.Itoa(port)))
	if err != nil {
		return err
	}
	defer upstream.Close()

	done := make(chan struct{})
	if ctx != nil && ctx.Done() != nil {
		go func() {
			select {
			case <-ctx.Done():
				_ = upstream.Close()
				_ = clientConn.Close()
			case <-done:
			}
		}()
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(upstream, clientConn)
		closeWrite(upstream)
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(clientConn, upstream)
		closeWrite(clientConn)
	}()
	wg.Wait()
	close(done)
	return nil
}

type managedNLBListener struct {
	ln     net.Listener
	cancel context.CancelFunc
}

// NLBListenerManager manages local L4 TCP listeners forwarding NLB traffic through vpc-agent tunnels.
type NLBListenerManager struct {
	svc *Service

	mu        sync.Mutex
	listeners map[string]managedNLBListener // key: sessionID|listenerARN
}

func NewNLBListenerManager(svc *Service) *NLBListenerManager {
	return &NLBListenerManager{
		svc:       svc,
		listeners: make(map[string]managedNLBListener),
	}
}

func (m *NLBListenerManager) StartListener(ctx context.Context, sid, lbDNS, listenerARN, listenAddr string, targetPort int) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if listenAddr == "" {
		listenAddr = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return "", err
	}
	lctx, cancel := context.WithCancel(ctx)
	key := sid + "|" + listenerARN
	var prev *managedNLBListener
	m.mu.Lock()
	if p, ok := m.listeners[key]; ok {
		cp := p
		prev = &cp
	}
	m.listeners[key] = managedNLBListener{ln: ln, cancel: cancel}
	m.mu.Unlock()
	if prev != nil {
		prev.cancel()
		_ = prev.ln.Close()
	}

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				res := m.svc.RouteRequest(lctx, sid, RouteReq{
					Host:     lbDNS,
					Port:     targetPort,
					Protocol: "TCP",
					SourceIP: conn.RemoteAddr().String(),
				})
				if !res.Matched || res.TargetIP == "" || res.RouterMgmtIP == "" {
					return
				}
				_ = ProxyNLBTCP(lctx, conn, res.RouterMgmtIP, res.TunnelToken, res.TargetIP, res.TargetPort)
			}(c)
		}
	}()
	return ln.Addr().String(), nil
}

func (m *NLBListenerManager) StopListener(sid, listenerARN string) {
	key := sid + "|" + listenerARN
	m.mu.Lock()
	entry, ok := m.listeners[key]
	if ok {
		delete(m.listeners, key)
	}
	m.mu.Unlock()
	if ok {
		entry.cancel()
		_ = entry.ln.Close()
	}
}

func (m *NLBListenerManager) StopSession(sid string) {
	prefix := sid + "|"
	var toClose []managedNLBListener
	m.mu.Lock()
	for k, entry := range m.listeners {
		if strings.HasPrefix(k, prefix) {
			toClose = append(toClose, entry)
			delete(m.listeners, k)
		}
	}
	m.mu.Unlock()
	for _, entry := range toClose {
		entry.cancel()
		_ = entry.ln.Close()
	}
}

func isNLBTCPListener(lbType, proto string) bool {
	if strings.EqualFold(lbType, "network") {
		return true
	}
	switch strings.ToUpper(strings.TrimSpace(proto)) {
	case "TCP", "TLS", "TCP_UDP":
		return true
	default:
		return false
	}
}

// RehydrateNLBListeners re-opens live L4 TCP listeners for all persisted NLB/TCP listeners in sid.
func (s *Service) RehydrateNLBListeners(ctx context.Context, sid string) {
	if s.nlb == nil || s.store == nil || sid == "" {
		return
	}
	lbs, err := ListByAccount[LoadBalancer](ctx, s.store, sid, "", "lb")
	if err != nil {
		return
	}
	lbByARN := make(map[string]LoadBalancer, len(lbs))
	for _, lb := range lbs {
		lbByARN[lb.ARN] = lb
	}
	listeners, err := ListByAccount[Listener](ctx, s.store, sid, "", "listener")
	if err != nil {
		return
	}
	for _, ls := range listeners {
		lb, ok := lbByARN[ls.LoadBalancerARN]
		if !ok || !isNLBTCPListener(lb.Type, ls.Protocol) {
			continue
		}
		_, _ = s.nlb.StartListener(context.Background(), sid, lb.DNSName, ls.ARN, "127.0.0.1:0", ls.Port)
	}
}

func (m *NLBListenerManager) Addr(sid, listenerARN string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if entry, ok := m.listeners[sid+"|"+listenerARN]; ok {
		return entry.ln.Addr().String()
	}
	return ""
}
