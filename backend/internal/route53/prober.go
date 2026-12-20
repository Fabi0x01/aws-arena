package route53

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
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
	svc        *Service
	interval   time.Duration
	timeout    time.Duration
	httpClient *http.Client

	mu       sync.RWMutex
	statuses map[string]map[string]HealthCheckStatus // sessionID -> hcID -> status
	cancels  map[string]context.CancelFunc
}

func NewHealthCheckProber(svc *Service, interval time.Duration) *HealthCheckProber {
	if interval <= 0 {
		interval = 10 * time.Second
	}
	timeout := 2 * time.Second
	return &HealthCheckProber{
		svc:      svc,
		interval: interval,
		timeout:  timeout,
		httpClient: &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				DisableKeepAlives: true,
				TLSClientConfig: &tls.Config{
					// Local emulator health checks probe sandbox services that may use self-signed certs.
					InsecureSkipVerify: true, //nolint:gosec
				},
			},
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		statuses: make(map[string]map[string]HealthCheckStatus),
		cancels:  make(map[string]context.CancelFunc),
	}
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
	sctx, cancel := context.WithCancel(ctx)
	p.cancels[sessionID] = cancel
	p.mu.Unlock()

	go func() {
		p.ProbeNow(sctx, sessionID)
		ticker := time.NewTicker(p.interval)
		defer ticker.Stop()
		for {
			select {
			case <-sctx.Done():
				return
			case <-ticker.C:
				p.ProbeNow(sctx, sessionID)
			}
		}
	}()
}

// Stop cancels probing for sessionID and discards its cached statuses.
func (p *HealthCheckProber) Stop(sessionID string) {
	p.mu.Lock()
	if cancel, ok := p.cancels[sessionID]; ok {
		cancel()
		delete(p.cancels, sessionID)
	}
	delete(p.statuses, sessionID)
	p.mu.Unlock()
}

// ClearSession stops probing for sessionID and removes all per-session state.
func (p *HealthCheckProber) ClearSession(sessionID string) {
	p.Stop(sessionID)
}

// StopAll stops all active session probe loops and clears cached statuses.
func (p *HealthCheckProber) StopAll() {
	p.mu.Lock()
	for sid, cancel := range p.cancels {
		cancel()
		delete(p.cancels, sid)
	}
	p.statuses = make(map[string]map[string]HealthCheckStatus)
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
	if p.svc == nil || p.svc.ec2Store == nil || sessionID == "" {
		return
	}
	hcs, err := ec2cp.ListTyped[HealthCheck](ctx, p.svc.ec2Store, sessionID, hcKind)
	if err != nil {
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	activeIDs := make(map[string]bool, len(hcs))
	changed := false

	for _, hc := range hcs {
		if ctx.Err() != nil {
			return
		}
		activeIDs[hc.ID] = true
		ok, msg := p.probeOne(ctx, hc)
		thresh := hc.FailureThreshold
		if thresh <= 0 {
			thresh = 1
		}

		p.mu.Lock()
		sm := p.statuses[sessionID]
		if sm == nil {
			sm = make(map[string]HealthCheckStatus)
			p.statuses[sessionID] = sm
		}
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
		} else if !hadPrev && !next.Healthy {
			changed = true
		}
	}

	// Prune deleted health checks from cache.
	p.mu.Lock()
	if sm := p.statuses[sessionID]; sm != nil {
		for id := range sm {
			if !activeIDs[id] {
				delete(sm, id)
			}
		}
	}
	p.mu.Unlock()

	if changed {
		p.svc.notifyChange(sessionID)
	}
}

func (p *HealthCheckProber) probeOne(ctx context.Context, hc HealthCheck) (bool, string) {
	if hc.Disabled {
		return false, "Health check is disabled"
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
		ok, msg = p.probeHTTP(ctx, "http", target, port, hc.ResourcePath)
	case "HTTPS", "HTTPS_STR_MATCH":
		if port <= 0 {
			port = 443
		}
		ok, msg = p.probeHTTP(ctx, "https", target, port, hc.ResourcePath)
	case "TCP":
		if port <= 0 {
			return false, "TCP port is required"
		}
		addr := net.JoinHostPort(target, strconv.Itoa(port))
		d := net.Dialer{Timeout: p.timeout}
		conn, err := d.DialContext(ctx, "tcp", addr)
		if err != nil {
			ok, msg = false, err.Error()
		} else {
			_ = conn.Close()
			ok, msg = true, "TCP connection established"
		}
	default:
		return true, "Unsupported probe type " + hcType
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

func (p *HealthCheckProber) probeHTTP(ctx context.Context, scheme, target string, port int, resourcePath string) (bool, string) {
	path := strings.TrimSpace(resourcePath)
	if path == "" {
		path = "/"
	} else if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	rawURL := fmt.Sprintf("%s://%s%s", scheme, net.JoinHostPort(target, strconv.Itoa(port)), path)
	pctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return false, err.Error()
	}
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return false, err.Error()
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 400 {
		return true, fmt.Sprintf("HTTP Status Code %d, %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	return false, fmt.Sprintf("HTTP Status Code %d, %s", resp.StatusCode, http.StatusText(resp.StatusCode))
}
