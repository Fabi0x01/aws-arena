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

// NLBListenerManager manages local L4 TCP listeners forwarding NLB traffic through vpc-agent tunnels.
type NLBListenerManager struct {
	svc *Service

	mu        sync.Mutex
	listeners map[string]net.Listener // key: sessionID|listenerARN
}

func NewNLBListenerManager(svc *Service) *NLBListenerManager {
	return &NLBListenerManager{
		svc:       svc,
		listeners: make(map[string]net.Listener),
	}
}

func (m *NLBListenerManager) StartListener(ctx context.Context, sid, lbDNS, listenerARN, listenAddr string, targetPort int) (string, error) {
	if listenAddr == "" {
		listenAddr = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return "", err
	}
	key := sid + "|" + listenerARN
	m.mu.Lock()
	if prev, ok := m.listeners[key]; ok {
		_ = prev.Close()
	}
	m.listeners[key] = ln
	m.mu.Unlock()

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				res := m.svc.RouteRequest(ctx, sid, RouteReq{
					Host:     lbDNS,
					Port:     targetPort,
					Protocol: "TCP",
					SourceIP: conn.RemoteAddr().String(),
				})
				if !res.Matched || res.TargetIP == "" || res.RouterMgmtIP == "" {
					return
				}
				_ = ProxyNLBTCP(ctx, conn, res.RouterMgmtIP, res.TunnelToken, res.TargetIP, res.TargetPort)
			}(c)
		}
	}()
	return ln.Addr().String(), nil
}

func (m *NLBListenerManager) StopListener(sid, listenerARN string) {
	key := sid + "|" + listenerARN
	m.mu.Lock()
	ln, ok := m.listeners[key]
	if ok {
		delete(m.listeners, key)
	}
	m.mu.Unlock()
	if ok {
		_ = ln.Close()
	}
}

func (m *NLBListenerManager) StopSession(sid string) {
	prefix := sid + "|"
	var toClose []net.Listener
	m.mu.Lock()
	for k, ln := range m.listeners {
		if strings.HasPrefix(k, prefix) {
			toClose = append(toClose, ln)
			delete(m.listeners, k)
		}
	}
	m.mu.Unlock()
	for _, ln := range toClose {
		_ = ln.Close()
	}
}

func (m *NLBListenerManager) Addr(sid, listenerARN string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ln, ok := m.listeners[sid+"|"+listenerARN]; ok {
		return ln.Addr().String()
	}
	return ""
}
