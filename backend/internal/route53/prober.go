package route53

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

var (
	blockedIPPrefixes = []netip.Prefix{
		netip.MustParsePrefix("169.254.0.0/16"),
		netip.MustParsePrefix("fe80::/10"),
		netip.MustParsePrefix("fd00:ec2::254/128"),
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("::/128"),
	}
	blockedAPIControlPorts = map[int]bool{
		4566:  true,
		4567:  true,
		4568:  true,
		4569:  true,
		5000:  true,
		2375:  true,
		8443:  true,
		15001: true,
	}
	blockedProbeOnlyPorts = map[int]bool{
		8080: true,
	}
)

// HealthCheckStatus records the latest observed probe state for a single health check.
type HealthCheckStatus struct {
	Healthy      bool
	Status       string
	CheckedTime  string
	LastError    string
	FailureCount int
}

// HealthCheckProber actively probes Route 53 HTTP, HTTPS, and TCP health checks per session.
type HealthCheckProber struct {
	svc      *Service
	interval time.Duration
	timeout  time.Duration

	mu             sync.RWMutex
	allowLoopback  bool
	airGappedCheck func(sessionID string) bool
	onStateChange  func(sessionID, accountID, region, op string)
	stopEpoch      uint64
	generations    map[string]uint64
	statuses       map[string]map[string]HealthCheckStatus // sessionID -> hcID -> status
	lastProbed     map[string]map[string]time.Time         // sessionID -> hcID -> last probe time
	cancels        map[string]context.CancelFunc
}

func NewHealthCheckProber(svc *Service, interval time.Duration) *HealthCheckProber {
	if interval <= 0 {
		interval = 10 * time.Second
	}
	return &HealthCheckProber{
		svc:         svc,
		interval:    interval,
		timeout:     2 * time.Second,
		generations: make(map[string]uint64),
		statuses:    make(map[string]map[string]HealthCheckStatus),
		lastProbed:  make(map[string]map[string]time.Time),
		cancels:     make(map[string]context.CancelFunc),
	}
}

// SetAllowLoopbackForTest permits probing loopback addresses in unit tests only.
func (p *HealthCheckProber) SetAllowLoopbackForTest(allow bool) {
	p.mu.Lock()
	p.allowLoopback = allow
	p.mu.Unlock()
}

// SetAirGappedCheck registers a callback indicating whether a session is air-gapped.
// Air-gapped sessions skip external health check probing cleanly.
func (p *HealthCheckProber) SetAirGappedCheck(fn func(sessionID string) bool) {
	p.mu.Lock()
	p.airGappedCheck = fn
	p.mu.Unlock()
}

// SetOnStateChange registers an optional callback invoked outside locks when a health check status transitions.
func (p *HealthCheckProber) SetOnStateChange(fn func(sessionID, accountID, region, op string)) {
	p.mu.Lock()
	p.onStateChange = fn
	p.mu.Unlock()
}

func (p *HealthCheckProber) allowLoopbackEnabled() bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.allowLoopback
}

func isBlockedIP(addr netip.Addr, allowLoopback bool) bool {
	if !addr.IsValid() {
		return true
	}
	a := addr.Unmap().WithZone("")
	if a.IsUnspecified() || a.IsMulticast() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() {
		return true
	}
	if !allowLoopback && a.IsLoopback() {
		return true
	}
	for _, pfx := range blockedIPPrefixes {
		if pfx.Contains(a) {
			return true
		}
	}
	return false
}

func isBlockedHostname(host string, allowLoopback bool) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "" {
		return false
	}
	if h == "aws-arena-core" || strings.HasPrefix(h, "aws-arena-core.") {
		return true
	}
	if !allowLoopback && (h == "localhost" || strings.HasSuffix(h, ".localhost")) {
		return true
	}
	return false
}

func validateHealthCheckFQDN(raw string) error {
	if raw == "" {
		return nil
	}
	for _, r := range raw {
		if unicode.IsSpace(r) || r == '@' || r == '/' || r == '\\' || r == '\r' || r == '\n' || r == '?' || r == '#' {
			return fmt.Errorf("invalid health check hostname %q", raw)
		}
	}
	return nil
}

func validateHealthCheckResourcePath(raw string) error {
	if raw == "" {
		return nil
	}
	for _, r := range raw {
		if unicode.IsSpace(r) || r == '@' || r == '\\' || r == '\r' || r == '\n' {
			return fmt.Errorf("invalid health check resource path %q", raw)
		}
	}
	return nil
}

// validateHealthCheckConfig validates target IP, hostname, port, and resource path against SSRF.
// When forProbe is true, port 8080 (portal router) is additionally blocked to prevent probing
// aws-arena-core:8080 by IP while keeping CRUD tests on VPC IPs working.
func validateHealthCheckConfig(hc HealthCheck, allowLoopback, forProbe bool) error {
	if err := validateHealthCheckResourcePath(hc.ResourcePath); err != nil {
		return err
	}
	if hc.Port != 0 {
		if hc.Port < 1 || hc.Port > 65535 {
			return fmt.Errorf("invalid health check port %d", hc.Port)
		}
		if blockedAPIControlPorts[hc.Port] || (forProbe && blockedProbeOnlyPorts[hc.Port]) {
			return fmt.Errorf("health check port %d is not allowed", hc.Port)
		}
	}
	if hc.IPAddress != "" {
		addr, err := netip.ParseAddr(hc.IPAddress)
		if err != nil {
			return fmt.Errorf("invalid health check IPAddress %q", hc.IPAddress)
		}
		if isBlockedIP(addr, allowLoopback) {
			return fmt.Errorf("health check IPAddress %q is not allowed", hc.IPAddress)
		}
	}
	if hc.FullyQualifiedDomainName != "" {
		if err := validateHealthCheckFQDN(hc.FullyQualifiedDomainName); err != nil {
			return err
		}
		if addr, err := netip.ParseAddr(hc.FullyQualifiedDomainName); err == nil {
			if isBlockedIP(addr, allowLoopback) {
				return fmt.Errorf("health check hostname %q resolves to blocked address", hc.FullyQualifiedDomainName)
			}
		} else if isBlockedHostname(hc.FullyQualifiedDomainName, allowLoopback) {
			return fmt.Errorf("health check hostname %q is not allowed", hc.FullyQualifiedDomainName)
		}
	}
	return nil
}

// Start begins periodic health check probing for sessionID until Stop/ClearSession or parent ctx cancel.
func (p *HealthCheckProber) Start(ctx context.Context, sessionID string) {
	if sessionID == "" {
		return
	}
	p.mu.Lock()
	if prev, ok := p.cancels[sessionID]; ok {
		prev()
	}
	p.generations[sessionID]++
	sctx, cancel := context.WithCancel(ctx)
	p.cancels[sessionID] = cancel
	p.mu.Unlock()

	go func() {
		p.probeIfDue(sctx, sessionID, true)
		ticker := time.NewTicker(p.interval)
		defer ticker.Stop()
		for {
			select {
			case <-sctx.Done():
				return
			case <-ticker.C:
				p.probeIfDue(sctx, sessionID, false)
			}
		}
	}()
}

// Stop cancels probing for sessionID and discards its cached statuses.
func (p *HealthCheckProber) Stop(sessionID string) {
	p.mu.Lock()
	p.generations[sessionID]++
	if cancel, ok := p.cancels[sessionID]; ok {
		cancel()
		delete(p.cancels, sessionID)
	}
	delete(p.statuses, sessionID)
	delete(p.lastProbed, sessionID)
	p.mu.Unlock()
}

// ClearSession stops probing for sessionID and removes all per-session state.
func (p *HealthCheckProber) ClearSession(sessionID string) {
	p.Stop(sessionID)
}

// StopAll stops all active session probe loops and clears cached statuses.
func (p *HealthCheckProber) StopAll() {
	p.mu.Lock()
	p.stopEpoch++
	for sid, cancel := range p.cancels {
		p.generations[sid]++
		cancel()
		delete(p.cancels, sid)
	}
	p.statuses = make(map[string]map[string]HealthCheckStatus)
	p.lastProbed = make(map[string]map[string]time.Time)
	p.mu.Unlock()
}

// Status returns the latest probe status for (sessionID, hcID).
func (p *HealthCheckProber) Status(sessionID, hcID string) (HealthCheckStatus, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	m := p.statuses[sessionID]
	if m == nil {
		return HealthCheckStatus{}, false
	}
	st, ok := m[hcID]
	return st, ok
}

// IsHealthy reports whether (sessionID, hcID) is healthy and whether it has been probed at least once.
func (p *HealthCheckProber) IsHealthy(sessionID, hcID string) (healthy bool, known bool) {
	st, ok := p.Status(sessionID, hcID)
	if !ok {
		return true, false
	}
	return st.Healthy, true
}

// ProbeNow synchronously probes every health check belonging to sessionID.
// If any health check transitions between healthy and unhealthy, it triggers Service.notifyChange.
func (p *HealthCheckProber) ProbeNow(ctx context.Context, sessionID string) {
	p.probeIfDue(ctx, sessionID, true)
}

func (p *HealthCheckProber) probeIfDue(ctx context.Context, sessionID string, force bool) {
	if p.svc == nil || p.svc.ec2Store == nil || sessionID == "" {
		return
	}
	p.mu.RLock()
	startGen := p.generations[sessionID]
	startEpoch := p.stopEpoch
	airGappedFn := p.airGappedCheck
	p.mu.RUnlock()
	if airGappedFn != nil && airGappedFn(sessionID) {
		return
	}

	hcs, err := ec2cp.ListTyped[HealthCheck](ctx, p.svc.ec2Store, sessionID, hcKind)
	if err != nil {
		return
	}
	nowTime := time.Now().UTC()
	now := nowTime.Format(time.RFC3339)
	activeIDs := make(map[string]bool, len(hcs))
	changed := false
	type hcChange struct{ acct string }
	var changes []hcChange

	for _, hc := range hcs {
		if ctx.Err() != nil {
			return
		}
		activeIDs[hc.ID] = true
		if !force && hc.RequestInterval > 0 {
			p.mu.RLock()
			lp := p.lastProbed[sessionID][hc.ID]
			p.mu.RUnlock()
			if !lp.IsZero() && nowTime.Sub(lp) < time.Duration(hc.RequestInterval)*time.Second {
				continue
			}
		}
		ok, msg := p.probeOne(ctx, hc)
		thresh := hc.FailureThreshold
		if thresh <= 0 {
			thresh = 1
		}

		p.mu.Lock()
		if ctx.Err() != nil || p.generations[sessionID] != startGen || p.stopEpoch != startEpoch {
			p.mu.Unlock()
			return
		}
		sm := p.statuses[sessionID]
		if sm == nil {
			sm = make(map[string]HealthCheckStatus)
			p.statuses[sessionID] = sm
		}
		lpm := p.lastProbed[sessionID]
		if lpm == nil {
			lpm = make(map[string]time.Time)
			p.lastProbed[sessionID] = lpm
		}
		lpm[hc.ID] = nowTime
		prev, hadPrev := sm[hc.ID]
		next := HealthCheckStatus{
			CheckedTime: now,
		}
		if ok {
			next.Healthy = true
			next.FailureCount = 0
			next.Status = "Success: " + msg
		} else {
			fails := prev.FailureCount + 1
			next.FailureCount = fails
			next.LastError = msg
			if fails >= thresh {
				next.Healthy = false
				next.Status = "Failure: " + msg
			} else {
				// Still within failure threshold before flipping unhealthy.
				next.Healthy = !hadPrev || prev.Healthy
				next.Status = "Failure: " + msg
			}
		}
		sm[hc.ID] = next
		p.mu.Unlock()

		if hadPrev && prev.Healthy != next.Healthy {
			changed = true
			changes = append(changes, hcChange{acct: hc.AccountID})
		} else if !hadPrev && !next.Healthy {
			changed = true
			changes = append(changes, hcChange{acct: hc.AccountID})
		}
	}

	// Prune deleted health checks and re-verify session wasn't cleared before notifying.
	p.mu.Lock()
	if ctx.Err() != nil || p.generations[sessionID] != startGen || p.stopEpoch != startEpoch {
		p.mu.Unlock()
		return
	}
	if sm := p.statuses[sessionID]; sm != nil {
		for id := range sm {
			if !activeIDs[id] {
				delete(sm, id)
			}
		}
	}
	if lpm := p.lastProbed[sessionID]; lpm != nil {
		for id := range lpm {
			if !activeIDs[id] {
				delete(lpm, id)
			}
		}
	}
	p.mu.Unlock()

	p.mu.RLock()
	onStateChange := p.onStateChange
	p.mu.RUnlock()

	if changed {
		p.svc.notifyChange(sessionID)
		if onStateChange != nil {
			for _, ch := range changes {
				onStateChange(sessionID, ch.acct, "us-east-1", "HealthCheckStatusChanged")
			}
		}
	}
}

func (p *HealthCheckProber) resolveAndValidateTarget(ctx context.Context, target string, allowLoopback bool) (dialIP string, origHost string, err error) {
	if err := validateHealthCheckFQDN(target); err != nil {
		return "", "", err
	}
	if addr, parseErr := netip.ParseAddr(target); parseErr == nil {
		if isBlockedIP(addr, allowLoopback) {
			return "", "", fmt.Errorf("blocked target IP %q", target)
		}
		ipStr := addr.Unmap().String()
		return ipStr, ipStr, nil
	}
	if isBlockedHostname(target, allowLoopback) {
		return "", "", fmt.Errorf("blocked target hostname %q", target)
	}
	rctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(rctx, target)
	if err != nil {
		return "", "", err
	}
	if len(addrs) == 0 {
		return "", "", fmt.Errorf("no IP addresses found for %q", target)
	}
	var firstValid string
	for _, ia := range addrs {
		addr, ok := netip.AddrFromSlice(ia.IP)
		if !ok || isBlockedIP(addr, allowLoopback) {
			return "", "", fmt.Errorf("hostname %q resolved to blocked IP %q", target, ia.IP.String())
		}
		if firstValid == "" {
			firstValid = addr.Unmap().String()
		}
	}
	return firstValid, target, nil
}

func (p *HealthCheckProber) probeOne(ctx context.Context, hc HealthCheck) (bool, string) {
	if hc.Disabled {
		return false, "Health check is disabled"
	}
	allowLoopback := p.allowLoopbackEnabled()
	if err := validateHealthCheckConfig(hc, allowLoopback, true); err != nil {
		return false, err.Error()
	}
	target := strings.TrimSpace(hc.IPAddress)
	if target == "" {
		target = strings.TrimSpace(hc.FullyQualifiedDomainName)
	}
	if target == "" {
		return false, "No target address configured"
	}

	hcType := strings.ToUpper(strings.TrimSpace(hc.Type))
	port := hc.Port
	var ok bool
	var msg string

	switch hcType {
	case "HTTP", "HTTP_STR_MATCH":
		if port <= 0 {
			port = 80
		}
		if blockedAPIControlPorts[port] || blockedProbeOnlyPorts[port] {
			return false, fmt.Sprintf("health check port %d is not allowed", port)
		}
		dialIP, origHost, err := p.resolveAndValidateTarget(ctx, target, allowLoopback)
		if err != nil {
			ok, msg = false, err.Error()
		} else {
			matchStr := ""
			if hcType == "HTTP_STR_MATCH" {
				matchStr = hc.SearchString
			}
			ok, msg = p.probeHTTP(ctx, "http", dialIP, origHost, port, hc.ResourcePath, matchStr)
		}
	case "HTTPS", "HTTPS_STR_MATCH":
		if port <= 0 {
			port = 443
		}
		if blockedAPIControlPorts[port] || blockedProbeOnlyPorts[port] {
			return false, fmt.Sprintf("health check port %d is not allowed", port)
		}
		dialIP, origHost, err := p.resolveAndValidateTarget(ctx, target, allowLoopback)
		if err != nil {
			ok, msg = false, err.Error()
		} else {
			matchStr := ""
			if hcType == "HTTPS_STR_MATCH" {
				matchStr = hc.SearchString
			}
			ok, msg = p.probeHTTP(ctx, "https", dialIP, origHost, port, hc.ResourcePath, matchStr)
		}
	case "TCP":
		if port <= 0 {
			return false, "TCP port is required"
		}
		if blockedAPIControlPorts[port] || blockedProbeOnlyPorts[port] {
			return false, fmt.Sprintf("health check port %d is not allowed", port)
		}
		dialIP, _, err := p.resolveAndValidateTarget(ctx, target, allowLoopback)
		if err != nil {
			ok, msg = false, err.Error()
		} else {
			addr := net.JoinHostPort(dialIP, strconv.Itoa(port))
			d := net.Dialer{Timeout: p.timeout}
			conn, dialErr := d.DialContext(ctx, "tcp", addr)
			if dialErr != nil {
				ok, msg = false, dialErr.Error()
			} else {
				_ = conn.Close()
				ok, msg = true, "TCP connection established"
			}
		}
	default:
		return false, "Unsupported probe type " + hcType
	}

	if hc.Inverted {
		ok = !ok
		if ok {
			msg = "Inverted check passed (" + msg + ")"
		} else {
			msg = "Inverted check failed (" + msg + ")"
		}
	}
	return ok, msg
}

func (p *HealthCheckProber) probeHTTP(ctx context.Context, scheme, dialIP, origHost string, port int, resourcePath, searchString string) (bool, string) {
	path := strings.TrimSpace(resourcePath)
	if path == "" {
		path = "/"
	} else if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	pinnedAddr := net.JoinHostPort(dialIP, strconv.Itoa(port))
	hostHeader := net.JoinHostPort(origHost, strconv.Itoa(port))
	rawURL := fmt.Sprintf("%s://%s%s", scheme, hostHeader, path)
	pctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()

	// Pin DialContext to the pre-validated IP so DNS rebinding cannot redirect to a blocked address.
	dialer := &net.Dialer{Timeout: p.timeout}
	transport := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(dctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(dctx, network, pinnedAddr)
		},
		TLSClientConfig: &tls.Config{
			// Local emulator health checks probe sandbox services that may use self-signed certs.
			InsecureSkipVerify: true, //nolint:gosec
		},
	}
	client := &http.Client{
		Timeout:   p.timeout,
		Transport: transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	req, err := http.NewRequestWithContext(pctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return false, err.Error()
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, err.Error()
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return false, fmt.Sprintf("HTTP Status Code %d, %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	if searchString != "" {
		const maxSearchBytes = 512 << 10
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxSearchBytes))
		if readErr != nil {
			return false, readErr.Error()
		}
		if !strings.Contains(string(body), searchString) {
			return false, fmt.Sprintf("HTTP Status Code %d, search string not found", resp.StatusCode)
		}
		return true, fmt.Sprintf("HTTP Status Code %d, search string matched", resp.StatusCode)
	}
	return true, fmt.Sprintf("HTTP Status Code %d, %s", resp.StatusCode, http.StatusText(resp.StatusCode))
}
