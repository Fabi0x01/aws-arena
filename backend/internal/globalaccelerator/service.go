package globalaccelerator

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindAcc   = "ga_accelerator"
	kindLis   = "ga_listener"
	kindGroup = "ga_epgroup"
	gaReg     = "global"
)

type Accelerator struct {
	AcceleratorArn string           `json:"AcceleratorArn"`
	Name           string           `json:"Name"`
	IpAddressType  string           `json:"IpAddressType"`
	Enabled        bool             `json:"Enabled"`
	Status         string           `json:"Status"`
	DnsName        string           `json:"DnsName"`
	IpSets         []map[string]any `json:"IpSets"`
	ID             string           `json:"_id"`
	AccountID      string           `json:"_accountId"`
}

type Listener struct {
	ListenerArn    string           `json:"ListenerArn"`
	AcceleratorArn string           `json:"_acceleratorArn"`
	Protocol       string           `json:"Protocol"`
	PortRanges     []map[string]int `json:"PortRanges"`
	ClientAffinity string           `json:"ClientAffinity"` // NONE or SOURCE_IP
}

type EndpointConfig struct {
	EndpointId string `json:"EndpointId"`
	Weight     int    `json:"Weight"`
}

type EndpointGroup struct {
	EndpointGroupArn       string           `json:"EndpointGroupArn"`
	ListenerArn            string           `json:"_listenerArn"`
	EndpointGroupRegion    string           `json:"EndpointGroupRegion"`
	TrafficDialPercentage  float64          `json:"TrafficDialPercentage"`
	EndpointConfigurations []EndpointConfig `json:"EndpointConfigurations"`
}

type Service struct {
	db               *db.Store
	mu               sync.RWMutex
	activeSession    func() string
	endpointResolver func(ctx context.Context, sid, acct, endpointID string) (string, bool)
	rrCounter        atomic.Uint64
}

func NewService(d *db.Store) *Service { return &Service{db: d} }

func (s *Service) SetActiveSessionFunc(fn func() string) {
	s.mu.Lock()
	s.activeSession = fn
	s.mu.Unlock()
}

// SetEndpointResolver translates ALB/NLB ARNs or EC2 instance IDs into live HTTP target URLs.
func (s *Service) SetEndpointResolver(fn func(ctx context.Context, sid, acct, endpointID string) (string, bool)) {
	s.mu.Lock()
	s.endpointResolver = fn
	s.mu.Unlock()
}

func (s *Service) put(ctx context.Context, sid, acct, kind, id string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	_, err = s.db.DB().ExecContext(ctx, `
		INSERT INTO dataplane_resources (session_id, account_id, region, kind, id, data_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, account_id, region, kind, id) DO UPDATE SET data_json=excluded.data_json, updated_at=excluded.updated_at`,
		sid, acct, gaReg, kind, id, string(raw), time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

func (s *Service) get(ctx context.Context, sid, acct, kind, id string, out any) bool {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx, `SELECT data_json FROM dataplane_resources WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`, sid, acct, gaReg, kind, id).Scan(&raw)
	if err != nil || errors.Is(err, sql.ErrNoRows) {
		return false
	}
	return json.Unmarshal([]byte(raw), out) == nil
}

func (s *Service) del(ctx context.Context, sid, acct, kind, id string) {
	_, _ = s.db.DB().ExecContext(ctx, `DELETE FROM dataplane_resources WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`, sid, acct, gaReg, kind, id)
}

func list[T any](ctx context.Context, s *Service, sid, acct, kind string) []T {
	rows, err := s.db.ReadDB().QueryContext(ctx, `SELECT data_json FROM dataplane_resources WHERE session_id=? AND account_id=? AND region=? AND kind=? ORDER BY id`, sid, acct, gaReg, kind)
	if err != nil {
		return []T{}
	}
	defer rows.Close()
	out := make([]T, 0)
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) == nil {
			var v T
			if json.Unmarshal([]byte(raw), &v) == nil {
				out = append(out, v)
			}
		}
	}
	return out
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || s.db == nil {
		return false
	}
	ctx, sid, acct := r.Context(), caller.SessionID, caller.AccountID
	switch p.Operation {
	case "CreateAccelerator":
		var req struct {
			Name          string `json:"Name"`
			IpAddressType string `json:"IpAddressType"`
			Enabled       *bool  `json:"Enabled"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.IpAddressType == "" {
			req.IpAddressType = "IPV4"
		}
		enabled := true
		if req.Enabled != nil {
			enabled = *req.Enabled
		}
		id := randID(6)
		b := []byte(id)
		ip1 := fmt.Sprintf("198.51.100.%d", 10+(int(b[0])%200))
		ip2 := fmt.Sprintf("198.51.100.%d", 10+(int(b[1])%200))
		acc := Accelerator{
			ID:             id,
			AccountID:      acct,
			AcceleratorArn: fmt.Sprintf("arn:aws:globalaccelerator::%s:accelerator/%s", acct, id),
			Name:           req.Name,
			IpAddressType:  req.IpAddressType,
			Enabled:        enabled,
			Status:         "DEPLOYED",
			DnsName:        id + ".ga.ingress.localhost",
			IpSets:         []map[string]any{{"IpFamily": "IPv4", "IpAddresses": []string{ip1, ip2}}},
		}
		_ = s.put(ctx, sid, acct, kindAcc, id, acc)
		writeJSON(w, 200, map[string]any{"Accelerator": acc})
		return true

	case "ListAccelerators":
		writeJSON(w, 200, map[string]any{"Accelerators": list[Accelerator](ctx, s, sid, acct, kindAcc)})
		return true

	case "DescribeAccelerator":
		var req struct {
			AcceleratorArn string `json:"AcceleratorArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var acc Accelerator
		if !s.get(ctx, sid, acct, kindAcc, lastSeg(req.AcceleratorArn, "/"), &acc) {
			writeErr(w, 404, "AcceleratorNotFoundException", "Accelerator not found")
			return true
		}
		writeJSON(w, 200, map[string]any{"Accelerator": acc})
		return true

	case "UpdateAccelerator":
		var req struct {
			AcceleratorArn string `json:"AcceleratorArn"`
			Name           string `json:"Name"`
			Enabled        *bool  `json:"Enabled"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		id := lastSeg(req.AcceleratorArn, "/")
		var acc Accelerator
		if !s.get(ctx, sid, acct, kindAcc, id, &acc) {
			writeErr(w, 404, "AcceleratorNotFoundException", "Accelerator not found")
			return true
		}
		if req.Name != "" {
			acc.Name = req.Name
		}
		if req.Enabled != nil {
			acc.Enabled = *req.Enabled
		}
		_ = s.put(ctx, sid, acct, kindAcc, id, acc)
		writeJSON(w, 200, map[string]any{"Accelerator": acc})
		return true

	case "DeleteAccelerator":
		var req struct {
			AcceleratorArn string `json:"AcceleratorArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		s.del(ctx, sid, acct, kindAcc, lastSeg(req.AcceleratorArn, "/"))
		writeJSON(w, 200, map[string]any{})
		return true

	case "CreateListener":
		var req struct {
			AcceleratorArn string           `json:"AcceleratorArn"`
			Protocol       string           `json:"Protocol"`
			PortRanges     []map[string]int `json:"PortRanges"`
			ClientAffinity string           `json:"ClientAffinity"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.Protocol == "" {
			req.Protocol = "TCP"
		}
		if req.ClientAffinity == "" {
			req.ClientAffinity = "NONE"
		}
		lid := randID(6)
		l := Listener{
			ListenerArn:    fmt.Sprintf("%s/listener/%s", req.AcceleratorArn, lid),
			AcceleratorArn: req.AcceleratorArn,
			Protocol:       req.Protocol,
			PortRanges:     req.PortRanges,
			ClientAffinity: req.ClientAffinity,
		}
		_ = s.put(ctx, sid, acct, kindLis, lid, l)
		writeJSON(w, 200, map[string]any{"Listener": l})
		return true

	case "ListListeners":
		var req struct {
			AcceleratorArn string `json:"AcceleratorArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all := list[Listener](ctx, s, sid, acct, kindLis)
		out := make([]Listener, 0)
		for _, l := range all {
			if req.AcceleratorArn == "" || l.AcceleratorArn == req.AcceleratorArn {
				out = append(out, l)
			}
		}
		writeJSON(w, 200, map[string]any{"Listeners": out})
		return true

	case "DescribeListener":
		var req struct {
			ListenerArn string `json:"ListenerArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var l Listener
		if !s.get(ctx, sid, acct, kindLis, lastSeg(req.ListenerArn, "/"), &l) {
			writeErr(w, 404, "ListenerNotFoundException", "Listener not found")
			return true
		}
		writeJSON(w, 200, map[string]any{"Listener": l})
		return true

	case "UpdateListener":
		var req struct {
			ListenerArn    string `json:"ListenerArn"`
			ClientAffinity string `json:"ClientAffinity"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		lid := lastSeg(req.ListenerArn, "/")
		var l Listener
		if s.get(ctx, sid, acct, kindLis, lid, &l) {
			if req.ClientAffinity != "" {
				l.ClientAffinity = req.ClientAffinity
			}
			_ = s.put(ctx, sid, acct, kindLis, lid, l)
		}
		writeJSON(w, 200, map[string]any{"Listener": l})
		return true

	case "DeleteListener":
		var req struct {
			ListenerArn string `json:"ListenerArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		s.del(ctx, sid, acct, kindLis, lastSeg(req.ListenerArn, "/"))
		writeJSON(w, 200, map[string]any{})
		return true

	case "CreateEndpointGroup":
		var req struct {
			ListenerArn            string           `json:"ListenerArn"`
			EndpointGroupRegion    string           `json:"EndpointGroupRegion"`
			TrafficDialPercentage  *float64         `json:"TrafficDialPercentage"`
			EndpointConfigurations []EndpointConfig `json:"EndpointConfigurations"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		dial := 100.0
		if req.TrafficDialPercentage != nil {
			dial = *req.TrafficDialPercentage
		}
		egid := randID(6)
		eg := EndpointGroup{
			EndpointGroupArn:       fmt.Sprintf("%s/endpoint-group/%s", req.ListenerArn, egid),
			ListenerArn:            req.ListenerArn,
			EndpointGroupRegion:    req.EndpointGroupRegion,
			TrafficDialPercentage:  dial,
			EndpointConfigurations: req.EndpointConfigurations,
		}
		_ = s.put(ctx, sid, acct, kindGroup, egid, eg)
		writeJSON(w, 200, map[string]any{"EndpointGroup": eg})
		return true

	case "ListEndpointGroups":
		var req struct {
			ListenerArn string `json:"ListenerArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all := list[EndpointGroup](ctx, s, sid, acct, kindGroup)
		out := make([]EndpointGroup, 0)
		for _, eg := range all {
			if req.ListenerArn == "" || eg.ListenerArn == req.ListenerArn {
				out = append(out, eg)
			}
		}
		writeJSON(w, 200, map[string]any{"EndpointGroups": out})
		return true

	case "DescribeEndpointGroup":
		var req struct {
			EndpointGroupArn string `json:"EndpointGroupArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var eg EndpointGroup
		if !s.get(ctx, sid, acct, kindGroup, lastSeg(req.EndpointGroupArn, "/"), &eg) {
			writeErr(w, 404, "EndpointGroupNotFoundException", "Endpoint group not found")
			return true
		}
		writeJSON(w, 200, map[string]any{"EndpointGroup": eg})
		return true

	case "UpdateEndpointGroup":
		var req struct {
			EndpointGroupArn       string           `json:"EndpointGroupArn"`
			TrafficDialPercentage  *float64         `json:"TrafficDialPercentage"`
			EndpointConfigurations []EndpointConfig `json:"EndpointConfigurations"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		egid := lastSeg(req.EndpointGroupArn, "/")
		var eg EndpointGroup
		if s.get(ctx, sid, acct, kindGroup, egid, &eg) {
			if req.TrafficDialPercentage != nil {
				eg.TrafficDialPercentage = *req.TrafficDialPercentage
			}
			if req.EndpointConfigurations != nil {
				eg.EndpointConfigurations = req.EndpointConfigurations
			}
			_ = s.put(ctx, sid, acct, kindGroup, egid, eg)
		}
		writeJSON(w, 200, map[string]any{"EndpointGroup": eg})
		return true

	case "DeleteEndpointGroup":
		var req struct {
			EndpointGroupArn string `json:"EndpointGroupArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		s.del(ctx, sid, acct, kindGroup, lastSeg(req.EndpointGroupArn, "/"))
		writeJSON(w, 200, map[string]any{})
		return true
	}
	return false
}

// ServeGA proxies *.ga.ingress.localhost traffic across configured endpoint groups using
// TrafficDialPercentage, Weight, and optional SOURCE_IP affinity.
func (s *Service) ServeGA(w http.ResponseWriter, r *http.Request) {
	host := r.Host
	if idx := strings.IndexByte(host, ':'); idx >= 0 {
		host = host[:idx]
	}
	id := strings.TrimSuffix(strings.ToLower(host), ".ga.ingress.localhost")
	s.mu.RLock()
	fn := s.activeSession
	s.mu.RUnlock()
	sid := ""
	if fn != nil {
		sid = fn()
	}
	if sid == "" {
		http.Error(w, "no active session", http.StatusServiceUnavailable)
		return
	}
	var raw string
	err := s.db.ReadDB().QueryRowContext(r.Context(), `SELECT data_json FROM dataplane_resources WHERE session_id=? AND region=? AND kind=? AND id=? LIMIT 1`, sid, gaReg, kindAcc, id).Scan(&raw)
	if err != nil {
		http.Error(w, "accelerator not found", http.StatusNotFound)
		return
	}
	var acc Accelerator
	_ = json.Unmarshal([]byte(raw), &acc)
	if !acc.Enabled {
		http.Error(w, "accelerator disabled", http.StatusServiceUnavailable)
		return
	}
	listeners := list[Listener](r.Context(), s, sid, acc.AccountID, kindLis)
	epGroups := list[EndpointGroup](r.Context(), s, sid, acc.AccountID, kindGroup)
	var activePool []EndpointConfig
	affinity := "NONE"
	for _, l := range listeners {
		if l.AcceleratorArn != acc.AcceleratorArn {
			continue
		}
		affinity = l.ClientAffinity
		for _, eg := range epGroups {
			if eg.ListenerArn == l.ListenerArn && eg.TrafficDialPercentage > 0 {
				activePool = append(activePool, eg.EndpointConfigurations...)
			}
		}
	}
	if len(activePool) == 0 {
		http.Error(w, "no active endpoints configured", http.StatusBadGateway)
		return
	}
	// Weighted pool expansion (capped to keep selection fast)
	var weighted []EndpointConfig
	for _, ep := range activePool {
		wt := ep.Weight
		if wt <= 0 {
			wt = 1
		}
		if wt > 16 {
			wt = 16
		}
		for i := 0; i < wt; i++ {
			weighted = append(weighted, ep)
		}
	}
	var idx uint64
	if strings.EqualFold(affinity, "SOURCE_IP") {
		h := fnv.New64a()
		_, _ = h.Write([]byte(r.RemoteAddr))
		idx = h.Sum64() % uint64(len(weighted))
	} else {
		idx = (s.rrCounter.Add(1) - 1) % uint64(len(weighted))
	}
	chosen := weighted[idx]
	targetURL := chosen.EndpointId
	if !strings.HasPrefix(targetURL, "http://") && !strings.HasPrefix(targetURL, "https://") {
		s.mu.RLock()
		resolver := s.endpointResolver
		s.mu.RUnlock()
		if resolver != nil {
			if resolved, ok := resolver(r.Context(), sid, acc.AccountID, targetURL); ok && resolved != "" {
				targetURL = resolved
			}
		}
	}
	if !strings.HasPrefix(targetURL, "http://") && !strings.HasPrefix(targetURL, "https://") {
		http.Error(w, fmt.Sprintf("resolved accelerator %s -> endpoint %s", acc.Name, chosen.EndpointId), http.StatusOK)
		return
	}
	parsed, err := url.Parse(targetURL)
	if err != nil {
		http.Error(w, "invalid endpoint url", http.StatusBadGateway)
		return
	}
	w.Header().Set("X-Amz-GlobalAccelerator", acc.Name)
	rp := httputil.NewSingleHostReverseProxy(parsed)
	rp.ServeHTTP(w, r)
}

func lastSeg(s, sep string) string {
	if idx := strings.LastIndex(s, sep); idx >= 0 {
		return s[idx+len(sep):]
	}
	return s
}

func randID(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]string{"__type": code, "message": msg})
}
