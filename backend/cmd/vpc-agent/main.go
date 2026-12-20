package main

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	defaultTunnelAddr      = ":15001"
	defaultVPCEConfigPath  = "/var/run/arena/vpce-routes.json"
	defaultGatewayUpstream = "http://aws-arena-core:4568"
	defaultIMDSAddr        = "169.254.169.254:80"
	defaultIMDSUpstream    = "http://aws-arena-core:4569"
	defaultECSMetaAddr     = "169.254.170.2:80"
	defaultECSMetaUpstream = "http://aws-arena-core:4568"
	defaultDialTimeout     = 5 * time.Second
)

// Config configures an Agent instance.
type Config struct {
	TunnelAddr          string
	TunnelToken         string
	VPCID               string
	VPCEConfigPath      string
	GatewayUpstream     string
	IMDSAddr            string
	IMDSUpstream        string
	ECSMetaAddr         string
	ECSMetaUpstream     string
	DialTimeout         time.Duration
	AllowBestEffortMeta bool
}

// VPCEConfig is the JSON document loaded from ARENA_VPCE_CONFIG.
type VPCEConfig struct {
	Routes []VPCERoute `json:"routes"`
}

// VPCERoute defines a single VPCE HTTP reverse-proxy listener.
type VPCERoute struct {
	BindIP   string `json:"bind_ip"`
	Port     int    `json:"port"`
	VPCEID   string `json:"vpce_id"`
	Upstream string `json:"upstream"`
}

type vpceTarget struct {
	vpceID   string
	upstream *url.URL
}

type vpceListener struct {
	key    string
	ln     net.Listener
	srv    *http.Server
	target atomic.Pointer[vpceTarget]
}

// Agent hosts the vpc-router control tunnel, dynamic VPCE reverse proxies,
// and IMDSv2 / ECS task metadata credential proxies.
type Agent struct {
	cfg Config

	mu            sync.Mutex
	closed        bool
	tunnelLn      net.Listener
	tunnelSrv     *http.Server
	imdsLn        net.Listener
	imdsSrv       *http.Server
	ecsMetaLn     net.Listener
	ecsMetaSrv    *http.Server
	vpceListeners map[string]*vpceListener
	transport     *http.Transport
}

// NewAgent constructs an Agent using cfg with sensible defaults for timeouts.
func NewAgent(cfg Config) *Agent {
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = defaultDialTimeout
	}
	if cfg.GatewayUpstream == "" {
		cfg.GatewayUpstream = defaultGatewayUpstream
	}
	return &Agent{
		cfg:           cfg,
		vpceListeners: make(map[string]*vpceListener),
		transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: cfg.DialTimeout, KeepAlive: 30 * time.Second}).DialContext,
			ForceAttemptHTTP2:     false,
			MaxIdleConns:          100,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
		},
	}
}

// Start binds all configured listeners and loads VPCE routes if configured.
func (a *Agent) Start() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return errors.New("agent already closed")
	}

	if a.cfg.TunnelAddr != "" {
		ln, err := net.Listen("tcp", a.cfg.TunnelAddr)
		if err != nil {
			return fmt.Errorf("listen tunnel %s: %w", a.cfg.TunnelAddr, err)
		}
		srv := &http.Server{
			Handler:           http.HandlerFunc(a.handleTunnel),
			ReadHeaderTimeout: 15 * time.Second,
		}
		a.tunnelLn = ln
		a.tunnelSrv = srv
		go func() {
			if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("vpc-agent tunnel serve error: %v", err)
			}
		}()
	}

	if a.cfg.IMDSAddr != "" {
		ln, srv, err := a.startMetaProxy(a.cfg.IMDSAddr, a.cfg.IMDSUpstream)
		if err != nil {
			if a.cfg.AllowBestEffortMeta {
				log.Printf("vpc-agent warning: bind IMDS %s: %v", a.cfg.IMDSAddr, err)
			} else {
				a.closeLocked()
				return fmt.Errorf("listen IMDS %s: %w", a.cfg.IMDSAddr, err)
			}
		} else {
			a.imdsLn = ln
			a.imdsSrv = srv
		}
	}

	if a.cfg.ECSMetaAddr != "" {
		ln, srv, err := a.startMetaProxy(a.cfg.ECSMetaAddr, a.cfg.ECSMetaUpstream)
		if err != nil {
			if a.cfg.AllowBestEffortMeta {
				log.Printf("vpc-agent warning: bind ECS metadata %s: %v", a.cfg.ECSMetaAddr, err)
			} else {
				a.closeLocked()
				return fmt.Errorf("listen ECS metadata %s: %w", a.cfg.ECSMetaAddr, err)
			}
		} else {
			a.ecsMetaLn = ln
			a.ecsMetaSrv = srv
		}
	}

	if a.cfg.VPCEConfigPath != "" {
		if err := a.reloadVPCELocked(); err != nil {
			if a.cfg.AllowBestEffortMeta {
				log.Printf("vpc-agent warning: initial VPCE reload: %v", err)
			} else {
				a.closeLocked()
				return err
			}
		}
	}
	return nil
}

// TunnelAddr returns the bound address of the control tunnel listener, if active.
func (a *Agent) TunnelAddr() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.tunnelLn == nil {
		return ""
	}
	return a.tunnelLn.Addr().String()
}

// IMDSAddr returns the bound address of the IMDS proxy listener, if active.
func (a *Agent) IMDSAddr() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.imdsLn == nil {
		return ""
	}
	return a.imdsLn.Addr().String()
}

// ECSMetaAddr returns the bound address of the ECS metadata proxy listener, if active.
func (a *Agent) ECSMetaAddr() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ecsMetaLn == nil {
		return ""
	}
	return a.ecsMetaLn.Addr().String()
}

// Reload reconciles dynamic VPCE listeners against ARENA_VPCE_CONFIG.
func (a *Agent) Reload() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return errors.New("agent closed")
	}
	return a.reloadVPCELocked()
}

// Close shuts down all listeners and servers cleanly.
func (a *Agent) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closeLocked()
	return nil
}

func (a *Agent) closeLocked() {
	if a.closed {
		return
	}
	a.closed = true
	for _, srv := range []*http.Server{a.tunnelSrv, a.imdsSrv, a.ecsMetaSrv} {
		if srv != nil {
			_ = srv.Close()
		}
	}
	for k, vl := range a.vpceListeners {
		_ = vl.srv.Close()
		delete(a.vpceListeners, k)
	}
	if a.transport != nil {
		a.transport.CloseIdleConnections()
	}
}

func (a *Agent) handleTunnel(w http.ResponseWriter, r *http.Request) {
	expected := a.cfg.TunnelToken
	got := r.Header.Get("X-Arena-Tunnel-Token")
	if expected == "" || got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1 {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodConnect {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	target := r.Host
	if target == "" {
		target = r.URL.Host
	}
	if _, _, err := net.SplitHostPort(target); err != nil {
		http.Error(w, "invalid target host:port", http.StatusBadRequest)
		return
	}

	upstream, err := net.DialTimeout("tcp", target, a.cfg.DialTimeout)
	if err != nil {
		http.Error(w, "upstream dial failed", http.StatusBadGateway)
		return
	}

	hj, ok := w.(http.Hijacker)
	if !ok {
		_ = upstream.Close()
		http.Error(w, "hijacking not supported", http.StatusInternalServerError)
		return
	}
	clientConn, clientBuf, err := hj.Hijack()
	if err != nil {
		_ = upstream.Close()
		return
	}

	if _, err := io.WriteString(clientConn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		_ = upstream.Close()
		_ = clientConn.Close()
		return
	}

	// Drain any pipelined bytes buffered by net/http before starting bidirectional copy.
	var clientReader io.Reader = clientConn
	if clientBuf != nil && clientBuf.Reader != nil && clientBuf.Reader.Buffered() > 0 {
		clientReader = io.MultiReader(io.LimitReader(clientBuf.Reader, int64(clientBuf.Reader.Buffered())), clientConn)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(upstream, clientReader)
		closeWrite(upstream)
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(clientConn, upstream)
		closeWrite(clientConn)
	}()
	wg.Wait()
	_ = upstream.Close()
	_ = clientConn.Close()
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}

func (a *Agent) startMetaProxy(addr, upstreamRaw string) (net.Listener, *http.Server, error) {
	if upstreamRaw == "" {
		upstreamRaw = defaultGatewayUpstream
	}
	targetURL, err := url.Parse(upstreamRaw)
	if err != nil || targetURL.Scheme == "" || targetURL.Host == "" {
		return nil, nil, fmt.Errorf("invalid upstream URL %q", upstreamRaw)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, nil, err
	}
	token := a.cfg.TunnelToken
	vpcID := a.cfg.VPCID
	proxy := &httputil.ReverseProxy{
		Transport: a.transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			peerIP := peerIPFromAddr(pr.In.RemoteAddr)
			pr.SetURL(targetURL)
			pr.Out.Host = pr.In.Host
			pr.Out.Header.Del("X-Arena-Real-Source-IP")
			pr.Out.Header.Del("X-Arena-Tunnel-Token")
			pr.Out.Header.Del("X-Arena-Source-Vpce")
			pr.Out.Header.Del("X-Arena-Vpc-Id")
			pr.Out.Header.Set("X-Arena-Real-Source-IP", peerIP)
			if token != "" {
				pr.Out.Header.Set("X-Arena-Tunnel-Token", token)
			}
			if vpcID != "" {
				pr.Out.Header.Set("X-Arena-Vpc-Id", vpcID)
			}
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			log.Printf("vpc-agent meta proxy error (%s -> %s): %v", addr, upstreamRaw, err)
			http.Error(w, "bad gateway", http.StatusBadGateway)
		},
	}
	srv := &http.Server{
		Handler:           proxy,
		ReadHeaderTimeout: 15 * time.Second,
	}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("vpc-agent meta proxy serve error (%s): %v", addr, err)
		}
	}()
	return ln, srv, nil
}

func (a *Agent) reloadVPCELocked() error {
	if a.cfg.VPCEConfigPath == "" {
		return nil
	}
	raw, err := os.ReadFile(a.cfg.VPCEConfigPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			for k, vl := range a.vpceListeners {
				_ = vl.srv.Close()
				delete(a.vpceListeners, k)
			}
			return nil
		}
		return fmt.Errorf("read VPCE config %s: %w", a.cfg.VPCEConfigPath, err)
	}
	var cfg VPCEConfig
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return fmt.Errorf("parse VPCE config %s: %w", a.cfg.VPCEConfigPath, err)
		}
	}

	desired := make(map[string]*vpceTarget, len(cfg.Routes))
	var errs []error
	for _, rt := range cfg.Routes {
		if rt.BindIP == "" || rt.Port < 1 || rt.Port > 65535 {
			errs = append(errs, fmt.Errorf("invalid VPCE route bind %s:%d", rt.BindIP, rt.Port))
			continue
		}
		if net.ParseIP(rt.BindIP) == nil {
			errs = append(errs, fmt.Errorf("invalid VPCE bind IP %q", rt.BindIP))
			continue
		}
		upStr := rt.Upstream
		if upStr == "" {
			upStr = a.cfg.GatewayUpstream
		}
		u, err := url.Parse(upStr)
		if err != nil || u.Scheme == "" || u.Host == "" {
			errs = append(errs, fmt.Errorf("invalid VPCE upstream %q for %s:%d", upStr, rt.BindIP, rt.Port))
			continue
		}
		key := net.JoinHostPort(rt.BindIP, strconv.Itoa(rt.Port))
		desired[key] = &vpceTarget{vpceID: rt.VPCEID, upstream: u}
	}

	// Stop listeners no longer present.
	for k, vl := range a.vpceListeners {
		if _, keep := desired[k]; !keep {
			_ = vl.srv.Close()
			delete(a.vpceListeners, k)
		}
	}

	// Update existing listeners in place or start new ones.
	for key, tgt := range desired {
		if existing, ok := a.vpceListeners[key]; ok {
			existing.target.Store(tgt)
			continue
		}
		ln, err := net.Listen("tcp", key)
		if err != nil {
			errs = append(errs, fmt.Errorf("listen VPCE %s: %w", key, err))
			continue
		}
		vl := &vpceListener{key: key, ln: ln}
		vl.target.Store(tgt)
		token := a.cfg.TunnelToken
		proxy := &httputil.ReverseProxy{
			Transport: a.transport,
			Rewrite: func(pr *httputil.ProxyRequest) {
				cur := vl.target.Load()
				peerIP := peerIPFromAddr(pr.In.RemoteAddr)
				pr.SetURL(cur.upstream)
				pr.Out.Host = pr.In.Host
				pr.Out.Header.Del("X-Arena-Source-Vpce")
				pr.Out.Header.Del("X-Arena-Tunnel-Token")
				pr.Out.Header.Del("X-Arena-Real-Source-IP")
				pr.Out.Header.Del("X-Arena-Vpc-Id")
				if cur.vpceID != "" {
					pr.Out.Header.Set("X-Arena-Source-Vpce", cur.vpceID)
				}
				if token != "" {
					pr.Out.Header.Set("X-Arena-Tunnel-Token", token)
				}
				pr.Out.Header.Set("X-Arena-Real-Source-IP", peerIP)
			},
			ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
				log.Printf("vpc-agent VPCE proxy error (%s): %v", key, err)
				http.Error(w, "bad gateway", http.StatusBadGateway)
			},
		}
		srv := &http.Server{
			Handler:           proxy,
			ReadHeaderTimeout: 15 * time.Second,
		}
		vl.srv = srv
		a.vpceListeners[key] = vl
		go func(addr string, s *http.Server, l net.Listener) {
			if err := s.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("vpc-agent VPCE serve error (%s): %v", addr, err)
			}
		}(key, srv, ln)
	}
	return errors.Join(errs...)
}

func peerIPFromAddr(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return remoteAddr
	}
	return host
}

func envDefault(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return fallback
}

func main() {
	cfg := Config{
		TunnelAddr:          envDefault("ARENA_TUNNEL_ADDR", defaultTunnelAddr),
		TunnelToken:         os.Getenv("ARENA_TUNNEL_TOKEN"),
		VPCID:               strings.TrimSpace(os.Getenv("ARENA_VPC_ID")),
		VPCEConfigPath:      envDefault("ARENA_VPCE_CONFIG", defaultVPCEConfigPath),
		GatewayUpstream:     envDefault("ARENA_GATEWAY_INTERNAL_URL", defaultGatewayUpstream),
		IMDSAddr:            envDefault("ARENA_IMDS_ADDR", defaultIMDSAddr),
		IMDSUpstream:        envDefault("ARENA_IMDS_UPSTREAM", defaultIMDSUpstream),
		ECSMetaAddr:         envDefault("ARENA_ECS_META_ADDR", defaultECSMetaAddr),
		ECSMetaUpstream:     envDefault("ARENA_ECS_META_UPSTREAM", defaultECSMetaUpstream),
		AllowBestEffortMeta: true,
	}
	agent := NewAgent(cfg)
	if err := agent.Start(); err != nil {
		log.Fatalf("vpc-agent start: %v", err)
	}
	log.Printf("vpc-agent started (tunnel=%s vpce_cfg=%s)", agent.TunnelAddr(), cfg.VPCEConfigPath)

	hupCh := make(chan os.Signal, 1)
	stopCh := make(chan os.Signal, 1)
	signal.Notify(hupCh, syscall.SIGHUP)
	signal.Notify(stopCh, syscall.SIGTERM, syscall.SIGINT)

	for {
		select {
		case <-hupCh:
			if err := agent.Reload(); err != nil {
				log.Printf("vpc-agent reload error: %v", err)
			} else {
				log.Printf("vpc-agent reloaded VPCE routes from %s", cfg.VPCEConfigPath)
			}
		case sig := <-stopCh:
			log.Printf("vpc-agent shutting down on %s", sig)
			_ = agent.Close()
			return
		}
	}
}
