package bridge

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const maxArchivedEvents = 1000

type archivedEvent struct {
	Time    time.Time      `json:"-"`
	Payload map[string]any `json:"-"`
	Size    int64          `json:"-"`
}

type ebArchive struct {
	ArchiveArn     string          `json:"ArchiveArn"`
	ArchiveName    string          `json:"ArchiveName"`
	EventSourceArn string          `json:"EventSourceArn"`
	EventPattern   string          `json:"EventPattern,omitempty"`
	Description    string          `json:"Description,omitempty"`
	RetentionDays  int             `json:"RetentionDays,omitempty"`
	State          string          `json:"State"`
	EventCount     int64           `json:"EventCount"`
	SizeBytes      int64           `json:"SizeBytes"`
	CreationTime   float64         `json:"CreationTime"`
	Events         []archivedEvent `json:"-"`
	SessionID      string          `json:"-"`
	AccountID      string          `json:"-"`
	Region         string          `json:"-"`
}

type ebReplay struct {
	ReplayArn             string  `json:"ReplayArn"`
	ReplayName            string  `json:"ReplayName"`
	EventSourceArn        string  `json:"EventSourceArn"`
	State                 string  `json:"State"`
	ReplayStartTime       float64 `json:"ReplayStartTime"`
	ReplayEndTime         float64 `json:"ReplayEndTime"`
	EventLastReplayedTime float64 `json:"EventLastReplayedTime,omitempty"`
	ReplayedCount         int     `json:"ReplayedCount"`
	SessionID             string  `json:"-"`
	AccountID             string  `json:"-"`
	Region                string  `json:"-"`
}

type ebConnection struct {
	ConnectionArn     string         `json:"ConnectionArn"`
	Name              string         `json:"Name"`
	AuthorizationType string         `json:"AuthorizationType"` // API_KEY | BASIC | OAUTH_CLIENT_CREDENTIALS
	ConnectionState   string         `json:"ConnectionState"`
	AuthParameters    map[string]any `json:"AuthParameters,omitempty"`
	CreationTime      float64        `json:"CreationTime"`
}

type ebAPIDestination struct {
	ApiDestinationArn              string  `json:"ApiDestinationArn"`
	Name                           string  `json:"Name"`
	Description                    string  `json:"Description,omitempty"`
	ConnectionArn                  string  `json:"ConnectionArn"`
	InvocationEndpoint             string  `json:"InvocationEndpoint"`
	HttpMethod                     string  `json:"HttpMethod"`
	InvocationRateLimitPerSecond   int     `json:"InvocationRateLimitPerSecond,omitempty"`
	ApiDestinationState            string  `json:"ApiDestinationState"`
	CreationTime                   float64 `json:"CreationTime"`
}

type ebExtrasHandler struct {
	m        *Manager
	mu       sync.Mutex
	archives map[string]*ebArchive
	replays  map[string]*ebReplay
	conns    map[string]*ebConnection
	apiDests map[string]*ebAPIDestination
}

// EventBridgeExtrasHandler returns a partial Go handler for TestEventPattern,
// Archives (Create/Describe/List/DeleteArchive), Replays (Start/Describe/ListReplays),
// Connections, and API Destinations, falling through to the emulator for standard EventBridge ops.
func (m *Manager) EventBridgeExtrasHandler() gateway.ServiceHandler {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ebExtras == nil {
		m.ebExtras = &ebExtrasHandler{
			m:        m,
			archives: make(map[string]*ebArchive),
			replays:  make(map[string]*ebReplay),
			conns:    make(map[string]*ebConnection),
			apiDests: make(map[string]*ebAPIDestination),
		}
	}
	return m.ebExtras
}

// archiveEvent captures PutEvents entries into matching enabled EventBridge Archives.
func (m *Manager) archiveEvent(sid, acct, reg, busName string, ev map[string]any) {
	m.mu.Lock()
	h := m.ebExtras
	m.mu.Unlock()
	if h == nil {
		return
	}
	raw, _ := json.Marshal(ev)
	evSize := int64(len(raw))
	now := m.now()
	busARN := fmt.Sprintf("arn:aws:events:%s:%s:event-bus/%s", reg, acct, normalizeBusName(busName))
	pfx := sid + "|" + acct + "|" + reg + "|"

	h.mu.Lock()
	defer h.mu.Unlock()
	for k, a := range h.archives {
		if !strings.HasPrefix(k, pfx) || a.State != "ENABLED" {
			continue
		}
		if a.EventSourceArn != "" && a.EventSourceArn != busARN && !strings.HasSuffix(a.EventSourceArn, "/"+normalizeBusName(busName)) {
			continue
		}
		if strings.TrimSpace(a.EventPattern) != "" {
			var patObj map[string]any
			if json.Unmarshal([]byte(a.EventPattern), &patObj) == nil && !matchPatternObject(patObj, ev) {
				continue
			}
		}
		cp := make(map[string]any, len(ev))
		for ek, evVal := range ev {
			cp[ek] = evVal
		}
		if len(a.Events) < maxArchivedEvents {
			a.Events = append(a.Events, archivedEvent{Time: now, Payload: cp, Size: evSize})
			a.EventCount++
			a.SizeBytes += evSize
		}
	}
}

func (m *Manager) dispatchAPIDestination(ctx context.Context, sid, acct, reg, targetARN string, payload []byte) error {
	m.mu.Lock()
	h := m.ebExtras
	m.mu.Unlock()
	if h == nil {
		return fmt.Errorf("API destination store not initialized for %s", targetARN)
	}
	// arn:aws:events:<reg>:<acct>:api-destination/<name>/<id>
	idx := strings.Index(targetARN, ":api-destination/")
	if idx < 0 {
		return fmt.Errorf("invalid API destination ARN: %s", targetARN)
	}
	rest := targetARN[idx+len(":api-destination/"):]
	name := strings.SplitN(rest, "/", 2)[0]
	pfx := sid + "|" + acct + "|" + reg + "|"
	h.mu.Lock()
	dest := h.apiDests[pfx+name]
	var conn *ebConnection
	if dest != nil {
		for k, c := range h.conns {
			if strings.HasPrefix(k, pfx) && c.ConnectionArn == dest.ConnectionArn {
				cp := *c
				conn = &cp
				break
			}
		}
	}
	h.mu.Unlock()
	if dest == nil {
		return fmt.Errorf("API destination not found: %s", name)
	}
	method := dest.HttpMethod
	if method == "" {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, dest.InvocationEndpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if conn != nil && conn.AuthParameters != nil {
		switch strings.ToUpper(conn.AuthorizationType) {
		case "API_KEY":
			if kp, ok := conn.AuthParameters["ApiKeyAuthParameters"].(map[string]any); ok {
				kn, _ := kp["ApiKeyName"].(string)
				kv, _ := kp["ApiKeyValue"].(string)
				if kn != "" {
					req.Header.Set(kn, kv)
				}
			}
		case "BASIC":
			if bp, ok := conn.AuthParameters["BasicAuthParameters"].(map[string]any); ok {
				u, _ := bp["Username"].(string)
				pw, _ := bp["Password"].(string)
				req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(u+":"+pw)))
			}
		}
	}
	client := m.httpClient
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("API destination %s returned HTTP %d", dest.InvocationEndpoint, resp.StatusCode)
	}
	return nil
}

func (h *ebExtrasHandler) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || p == nil {
		return false
	}
	sid, acct, reg := caller.SessionID, caller.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	pfx := sid + "|" + acct + "|" + reg + "|"
	switch p.Operation {
	case "TestEventPattern":
		var req struct {
			EventPattern string `json:"EventPattern"`
			Event        string `json:"Event"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"__type": "InvalidEventPatternException", "message": err.Error()})
			return true
		}
		var evObj map[string]any
		if err := json.Unmarshal([]byte(req.Event), &evObj); err != nil {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"__type": "IllegalStatusException", "message": "invalid Event JSON: " + err.Error()})
			return true
		}
		var patObj map[string]any
		if err := json.Unmarshal([]byte(req.EventPattern), &patObj); err != nil {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"__type": "InvalidEventPatternException", "message": "invalid EventPattern JSON: " + err.Error()})
			return true
		}
		writeBridgeJSON(w, http.StatusOK, map[string]any{"Result": matchPatternObject(patObj, evObj)})
		return true

	case "CreateArchive":
		var req struct {
			ArchiveName    string `json:"ArchiveName"`
			EventSourceArn string `json:"EventSourceArn"`
			EventPattern   string `json:"EventPattern"`
			Description    string `json:"Description"`
			RetentionDays  int    `json:"RetentionDays"`
		}
		if json.Unmarshal(p.RawBody, &req) != nil || strings.TrimSpace(req.ArchiveName) == "" {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"__type": "InvalidParameterException", "message": "ArchiveName is required"})
			return true
		}
		now := float64(time.Now().UTC().Unix())
		a := &ebArchive{
			ArchiveArn:     fmt.Sprintf("arn:aws:events:%s:%s:archive/%s", reg, acct, req.ArchiveName),
			ArchiveName:    req.ArchiveName,
			EventSourceArn: req.EventSourceArn,
			EventPattern:   req.EventPattern,
			Description:    req.Description,
			RetentionDays:  req.RetentionDays,
			State:          "ENABLED",
			CreationTime:   now,
			SessionID:      sid,
			AccountID:      acct,
			Region:         reg,
		}
		h.mu.Lock()
		h.archives[pfx+req.ArchiveName] = a
		h.mu.Unlock()
		writeBridgeJSON(w, http.StatusOK, map[string]any{"ArchiveArn": a.ArchiveArn, "State": a.State, "CreationTime": a.CreationTime})
		return true

	case "DescribeArchive":
		var req struct {
			ArchiveName string `json:"ArchiveName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		h.mu.Lock()
		a, ok := h.archives[pfx+req.ArchiveName]
		h.mu.Unlock()
		if !ok {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"__type": "ResourceNotFoundException", "message": "Archive not found"})
			return true
		}
		writeBridgeJSON(w, http.StatusOK, a)
		return true

	case "ListArchives":
		h.mu.Lock()
		out := make([]ebArchive, 0)
		for k, a := range h.archives {
			if strings.HasPrefix(k, pfx) {
				out = append(out, *a)
			}
		}
		h.mu.Unlock()
		writeBridgeJSON(w, http.StatusOK, map[string]any{"Archives": out})
		return true

	case "DeleteArchive":
		var req struct {
			ArchiveName string `json:"ArchiveName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		h.mu.Lock()
		delete(h.archives, pfx+req.ArchiveName)
		h.mu.Unlock()
		writeBridgeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "StartReplay":
		var req struct {
			ReplayName     string  `json:"ReplayName"`
			EventSourceArn string  `json:"EventSourceArn"`
			EventStartTime float64 `json:"EventStartTime"`
			EventEndTime   float64 `json:"EventEndTime"`
		}
		if json.Unmarshal(p.RawBody, &req) != nil || strings.TrimSpace(req.ReplayName) == "" {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"__type": "InvalidParameterException", "message": "ReplayName is required"})
			return true
		}
		now := float64(time.Now().UTC().Unix())
		var toReplay []archivedEvent
		busName := "default"
		h.mu.Lock()
		for k, a := range h.archives {
			if !strings.HasPrefix(k, pfx) {
				continue
			}
			if req.EventSourceArn != "" && a.ArchiveArn != req.EventSourceArn {
				continue
			}
			if idx := strings.LastIndex(a.EventSourceArn, "/"); idx >= 0 {
				busName = a.EventSourceArn[idx+1:]
			}
			for _, ae := range a.Events {
				ts := float64(ae.Time.Unix())
				if req.EventStartTime > 0 && ts < req.EventStartTime {
					continue
				}
				if req.EventEndTime > 0 && ts > req.EventEndTime {
					continue
				}
				toReplay = append(toReplay, ae)
			}
		}
		h.mu.Unlock()

		var lastReplayed float64
		for _, ae := range toReplay {
			evCopy := make(map[string]any, len(ae.Payload)+1)
			for k, v := range ae.Payload {
				evCopy[k] = v
			}
			evCopy["replay-name"] = req.ReplayName
			h.m.dispatchEventBridgeEvent(sid, acct, reg, busName, evCopy)
			lastReplayed = float64(ae.Time.Unix())
		}

		rep := &ebReplay{
			ReplayArn:             fmt.Sprintf("arn:aws:events:%s:%s:replay/%s", reg, acct, req.ReplayName),
			ReplayName:            req.ReplayName,
			EventSourceArn:        req.EventSourceArn,
			State:                 "COMPLETED",
			ReplayStartTime:       now,
			ReplayEndTime:         float64(time.Now().UTC().Unix()),
			EventLastReplayedTime: lastReplayed,
			ReplayedCount:         len(toReplay),
			SessionID:             sid,
			AccountID:             acct,
			Region:                reg,
		}
		h.mu.Lock()
		h.replays[pfx+req.ReplayName] = rep
		h.mu.Unlock()
		writeBridgeJSON(w, http.StatusOK, map[string]any{"ReplayArn": rep.ReplayArn, "State": rep.State, "ReplayStartTime": rep.ReplayStartTime, "ReplayedCount": rep.ReplayedCount})
		return true

	case "DescribeReplay":
		var req struct {
			ReplayName string `json:"ReplayName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		h.mu.Lock()
		rep, ok := h.replays[pfx+req.ReplayName]
		h.mu.Unlock()
		if !ok {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"__type": "ResourceNotFoundException", "message": "Replay not found"})
			return true
		}
		writeBridgeJSON(w, http.StatusOK, rep)
		return true

	case "ListReplays":
		h.mu.Lock()
		out := make([]ebReplay, 0)
		for k, rep := range h.replays {
			if strings.HasPrefix(k, pfx) {
				out = append(out, *rep)
			}
		}
		h.mu.Unlock()
		writeBridgeJSON(w, http.StatusOK, map[string]any{"Replays": out})
		return true

	case "CreateConnection":
		var req struct {
			Name              string         `json:"Name"`
			AuthorizationType string         `json:"AuthorizationType"`
			AuthParameters    map[string]any `json:"AuthParameters"`
		}
		if json.Unmarshal(p.RawBody, &req) != nil || strings.TrimSpace(req.Name) == "" {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"__type": "InvalidParameterException", "message": "Name is required"})
			return true
		}
		c := &ebConnection{
			ConnectionArn:     fmt.Sprintf("arn:aws:events:%s:%s:connection/%s/%s", reg, acct, req.Name, newEventID()),
			Name:              req.Name,
			AuthorizationType: req.AuthorizationType,
			ConnectionState:   "AUTHORIZED",
			AuthParameters:    req.AuthParameters,
			CreationTime:      float64(time.Now().UTC().Unix()),
		}
		h.mu.Lock()
		h.conns[pfx+req.Name] = c
		h.mu.Unlock()
		writeBridgeJSON(w, http.StatusOK, map[string]any{"ConnectionArn": c.ConnectionArn, "ConnectionState": c.ConnectionState, "CreationTime": c.CreationTime})
		return true

	case "DescribeConnection":
		var req struct {
			Name string `json:"Name"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		h.mu.Lock()
		c, ok := h.conns[pfx+req.Name]
		h.mu.Unlock()
		if !ok {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"__type": "ResourceNotFoundException", "message": "Connection not found"})
			return true
		}
		writeBridgeJSON(w, http.StatusOK, c)
		return true

	case "ListConnections":
		h.mu.Lock()
		out := make([]ebConnection, 0)
		for k, c := range h.conns {
			if strings.HasPrefix(k, pfx) {
				out = append(out, *c)
			}
		}
		h.mu.Unlock()
		writeBridgeJSON(w, http.StatusOK, map[string]any{"Connections": out})
		return true

	case "DeleteConnection":
		var req struct {
			Name string `json:"Name"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		h.mu.Lock()
		c := h.conns[pfx+req.Name]
		delete(h.conns, pfx+req.Name)
		h.mu.Unlock()
		if c == nil {
			writeBridgeJSON(w, http.StatusOK, map[string]any{})
			return true
		}
		writeBridgeJSON(w, http.StatusOK, map[string]any{"ConnectionArn": c.ConnectionArn, "ConnectionState": "DELETING"})
		return true

	case "CreateApiDestination":
		var req struct {
			Name                         string `json:"Name"`
			Description                  string `json:"Description"`
			ConnectionArn                string `json:"ConnectionArn"`
			InvocationEndpoint           string `json:"InvocationEndpoint"`
			HttpMethod                   string `json:"HttpMethod"`
			InvocationRateLimitPerSecond int    `json:"InvocationRateLimitPerSecond"`
		}
		if json.Unmarshal(p.RawBody, &req) != nil || strings.TrimSpace(req.Name) == "" || strings.TrimSpace(req.InvocationEndpoint) == "" {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"__type": "InvalidParameterException", "message": "Name and InvocationEndpoint are required"})
			return true
		}
		d := &ebAPIDestination{
			ApiDestinationArn:            fmt.Sprintf("arn:aws:events:%s:%s:api-destination/%s/%s", reg, acct, req.Name, newEventID()),
			Name:                         req.Name,
			Description:                  req.Description,
			ConnectionArn:                req.ConnectionArn,
			InvocationEndpoint:           req.InvocationEndpoint,
			HttpMethod:                   req.HttpMethod,
			InvocationRateLimitPerSecond: req.InvocationRateLimitPerSecond,
			ApiDestinationState:          "ACTIVE",
			CreationTime:                 float64(time.Now().UTC().Unix()),
		}
		h.mu.Lock()
		h.apiDests[pfx+req.Name] = d
		h.mu.Unlock()
		writeBridgeJSON(w, http.StatusOK, map[string]any{"ApiDestinationArn": d.ApiDestinationArn, "ApiDestinationState": d.ApiDestinationState, "CreationTime": d.CreationTime})
		return true

	case "DescribeApiDestination":
		var req struct {
			Name string `json:"Name"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		h.mu.Lock()
		d, ok := h.apiDests[pfx+req.Name]
		h.mu.Unlock()
		if !ok {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"__type": "ResourceNotFoundException", "message": "API destination not found"})
			return true
		}
		writeBridgeJSON(w, http.StatusOK, d)
		return true

	case "ListApiDestinations":
		h.mu.Lock()
		out := make([]ebAPIDestination, 0)
		for k, d := range h.apiDests {
			if strings.HasPrefix(k, pfx) {
				out = append(out, *d)
			}
		}
		h.mu.Unlock()
		writeBridgeJSON(w, http.StatusOK, map[string]any{"ApiDestinations": out})
		return true

	case "UpdateApiDestination":
		var req struct {
			Name                         string `json:"Name"`
			Description                  string `json:"Description"`
			ConnectionArn                string `json:"ConnectionArn"`
			InvocationEndpoint           string `json:"InvocationEndpoint"`
			HttpMethod                   string `json:"HttpMethod"`
			InvocationRateLimitPerSecond int    `json:"InvocationRateLimitPerSecond"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		h.mu.Lock()
		d, ok := h.apiDests[pfx+req.Name]
		if ok {
			if req.Description != "" {
				d.Description = req.Description
			}
			if req.ConnectionArn != "" {
				d.ConnectionArn = req.ConnectionArn
			}
			if req.InvocationEndpoint != "" {
				d.InvocationEndpoint = req.InvocationEndpoint
			}
			if req.HttpMethod != "" {
				d.HttpMethod = req.HttpMethod
			}
			if req.InvocationRateLimitPerSecond > 0 {
				d.InvocationRateLimitPerSecond = req.InvocationRateLimitPerSecond
			}
		}
		h.mu.Unlock()
		if !ok {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"__type": "ResourceNotFoundException", "message": "API destination not found"})
			return true
		}
		writeBridgeJSON(w, http.StatusOK, map[string]any{"ApiDestinationArn": d.ApiDestinationArn, "ApiDestinationState": d.ApiDestinationState})
		return true

	case "DeleteApiDestination":
		var req struct {
			Name string `json:"Name"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		h.mu.Lock()
		delete(h.apiDests, pfx+req.Name)
		h.mu.Unlock()
		writeBridgeJSON(w, http.StatusOK, map[string]any{})
		return true
	}
	return false
}
