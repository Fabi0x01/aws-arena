package bridge

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type ebArchive struct {
	ArchiveArn     string   `json:"ArchiveArn"`
	ArchiveName    string   `json:"ArchiveName"`
	EventSourceArn string   `json:"EventSourceArn"`
	EventPattern   string   `json:"EventPattern,omitempty"`
	Description    string   `json:"Description,omitempty"`
	RetentionDays  int      `json:"RetentionDays,omitempty"`
	State          string   `json:"State"`
	CreationTime   float64  `json:"CreationTime"`
	Events         []string `json:"-"`
	SessionID      string   `json:"-"`
	AccountID      string   `json:"-"`
	Region         string   `json:"-"`
}

type ebReplay struct {
	ReplayArn         string  `json:"ReplayArn"`
	ReplayName        string  `json:"ReplayName"`
	EventSourceArn    string  `json:"EventSourceArn"`
	State             string  `json:"State"`
	ReplayStartTime   float64 `json:"ReplayStartTime"`
	ReplayEndTime     float64 `json:"ReplayEndTime"`
	ReplayedCount     int     `json:"-"`
	SessionID         string  `json:"-"`
	AccountID         string  `json:"-"`
	Region            string  `json:"-"`
}

type ebExtrasHandler struct {
	m        *Manager
	mu       sync.Mutex
	archives map[string]*ebArchive
	replays  map[string]*ebReplay
}

// EventBridgeExtrasHandler returns a partial Go handler for TestEventPattern,
// Archives (Create/Describe/List/DeleteArchive), and Replays (Start/Describe/ListReplays),
// falling through to the emulator for all standard EventBridge operations.
func (m *Manager) EventBridgeExtrasHandler() gateway.ServiceHandler {
	return &ebExtrasHandler{
		m:        m,
		archives: make(map[string]*ebArchive),
		replays:  make(map[string]*ebReplay),
	}
}

func (h *ebExtrasHandler) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || p == nil {
		return false
	}
	sid, acct, reg := caller.SessionID, caller.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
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
		h.archives[sid+"|"+acct+"|"+reg+"|"+req.ArchiveName] = a
		h.mu.Unlock()
		writeBridgeJSON(w, http.StatusOK, map[string]any{"ArchiveArn": a.ArchiveArn, "State": a.State, "CreationTime": a.CreationTime})
		return true

	case "DescribeArchive":
		var req struct {
			ArchiveName string `json:"ArchiveName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		h.mu.Lock()
		a, ok := h.archives[sid+"|"+acct+"|"+reg+"|"+req.ArchiveName]
		h.mu.Unlock()
		if !ok {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"__type": "ResourceNotFoundException", "message": "Archive not found"})
			return true
		}
		writeBridgeJSON(w, http.StatusOK, a)
		return true

	case "ListArchives":
		pfx := sid + "|" + acct + "|" + reg + "|"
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
		delete(h.archives, sid+"|"+acct+"|"+reg+"|"+req.ArchiveName)
		h.mu.Unlock()
		writeBridgeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "StartReplay":
		var req struct {
			ReplayName     string `json:"ReplayName"`
			EventSourceArn string `json:"EventSourceArn"`
		}
		if json.Unmarshal(p.RawBody, &req) != nil || strings.TrimSpace(req.ReplayName) == "" {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"__type": "InvalidParameterException", "message": "ReplayName is required"})
			return true
		}
		now := float64(time.Now().UTC().Unix())
		rep := &ebReplay{
			ReplayArn:       fmt.Sprintf("arn:aws:events:%s:%s:replay/%s", reg, acct, req.ReplayName),
			ReplayName:      req.ReplayName,
			EventSourceArn:  req.EventSourceArn,
			State:           "COMPLETED",
			ReplayStartTime: now,
			ReplayEndTime:   now,
			SessionID:       sid,
			AccountID:       acct,
			Region:          reg,
		}
		h.mu.Lock()
		h.replays[sid+"|"+acct+"|"+reg+"|"+req.ReplayName] = rep
		h.mu.Unlock()
		writeBridgeJSON(w, http.StatusOK, map[string]any{"ReplayArn": rep.ReplayArn, "State": rep.State, "ReplayStartTime": rep.ReplayStartTime})
		return true

	case "DescribeReplay":
		var req struct {
			ReplayName string `json:"ReplayName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		h.mu.Lock()
		rep, ok := h.replays[sid+"|"+acct+"|"+reg+"|"+req.ReplayName]
		h.mu.Unlock()
		if !ok {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"__type": "ResourceNotFoundException", "message": "Replay not found"})
			return true
		}
		writeBridgeJSON(w, http.StatusOK, rep)
		return true

	case "ListReplays":
		pfx := sid + "|" + acct + "|" + reg + "|"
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
	}
	return false
}
