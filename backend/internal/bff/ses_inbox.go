package bff

import (
	"net/http"

	"github.com/Fabi0x01/aws-arena/backend/internal/heavydata"
)

func (h *Handler) registerB7Routes() {
	h.mux.HandleFunc("GET /api/console/ses/inbox", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		if h.deps.SESInbox == nil {
			writeJSON(w, http.StatusOK, map[string]any{"messages": []heavydata.SESMessage{}})
			return
		}
		acct := sess.AccountID
		if caller := h.resolveCaller(r, sess.ID); caller != nil && caller.AccountID != "" {
			acct = caller.AccountID
		}
		msgs, err := h.deps.SESInbox.ListMessages(r.Context(), sess.ID, acct)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if msgs == nil {
			msgs = []heavydata.SESMessage{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"messages": msgs})
	})

	h.mux.HandleFunc("DELETE /api/console/ses/inbox", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		if h.deps.SESInbox != nil {
			acct := sess.AccountID
			if caller := h.resolveCaller(r, sess.ID); caller != nil && caller.AccountID != "" {
				acct = caller.AccountID
			}
			if err := h.deps.SESInbox.ClearMessages(r.Context(), sess.ID, acct); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"cleared": true})
	})
}
