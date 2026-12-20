package bff

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/events"
)

const sseKeepaliveInterval = 20 * time.Second

func (h *Handler) handleEventsSSE(w http.ResponseWriter, r *http.Request) {
	if h.deps.Events == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "event stream unavailable"})
		return
	}
	sess := h.deps.Sessions.Active()
	if sess == nil {
		writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "streaming unsupported"})
		return
	}

	caller := h.resolveCaller(r, sess.ID)
	acct := sess.AccountID
	if caller != nil && caller.AccountID != "" {
		acct = caller.AccountID
	}

	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	subCh, unsub := h.deps.Events.Subscribe(sess.ID, acct)
	defer unsub()

	connPayload, _ := json.Marshal(map[string]string{
		"session_id": sess.ID,
		"account_id": acct,
	})
	if _, err := fmt.Fprintf(w, "event: connected\ndata: %s\n\n", connPayload); err != nil {
		return
	}
	flusher.Flush()

	ticker := time.NewTicker(sseKeepaliveInterval)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case env, ok := <-subCh:
			if !ok {
				return
			}
			payload, err := json.Marshal(env.Data)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", env.Kind, payload); err != nil {
				return
			}
			flusher.Flush()
			if env.Kind == events.KindSessionExpired {
				return
			}
		}
	}
}
