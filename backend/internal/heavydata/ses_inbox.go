package heavydata

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

const kindSESMessage = "ses_message"

type SESMessage struct {
	ID          string   `json:"id"`
	From        string   `json:"from"`
	To          []string `json:"to"`
	Subject     string   `json:"subject"`
	BodyText    string   `json:"bodyText,omitempty"`
	BodyHTML    string   `json:"bodyHtml,omitempty"`
	Raw         string   `json:"raw,omitempty"`
	SentAt      string   `json:"sentAt"`
}

type SESInbox struct {
	store *Store
}

func NewSESInbox(store *Store) *SESInbox {
	return &SESInbox{store: store}
}

// CaptureFromRequest records an email from an SES v2 REST-JSON SendEmail request body.
func (s *SESInbox) CaptureFromRequest(ctx context.Context, sid, acct, reg string, body []byte) {
	if s == nil || s.store == nil || len(body) == 0 {
		return
	}
	var v2 struct {
		FromEmailAddress string `json:"FromEmailAddress"`
		Destination      struct {
			ToAddresses []string `json:"ToAddresses"`
		} `json:"Destination"`
		Content struct {
			Simple struct {
				Subject struct {
					Data string `json:"Data"`
				} `json:"Subject"`
				Body struct {
					Text struct {
						Data string `json:"Data"`
					} `json:"Text"`
					Html struct {
						Data string `json:"Data"`
					} `json:"Html"`
				} `json:"Body"`
			} `json:"Simple"`
			Raw struct {
				Data string `json:"Data"`
			} `json:"Raw"`
		} `json:"Content"`
	}
	if json.Unmarshal(body, &v2) == nil && (v2.FromEmailAddress != "" || len(v2.Destination.ToAddresses) > 0) {
		msg := SESMessage{
			ID:       "ses-" + randHex(8),
			From:     v2.FromEmailAddress,
			To:       v2.Destination.ToAddresses,
			Subject:  v2.Content.Simple.Subject.Data,
			BodyText: v2.Content.Simple.Body.Text.Data,
			BodyHTML: v2.Content.Simple.Body.Html.Data,
			Raw:      v2.Content.Raw.Data,
			SentAt:   time.Now().UTC().Format(time.RFC3339),
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindSESMessage, msg.ID, msg)
		return
	}
	// Fallback: capture raw payload (SES v1 form query).
	rawStr := string(body)
	if strings.Contains(rawStr, "Action=SendEmail") || strings.Contains(rawStr, "Action=SendRawEmail") {
		msg := SESMessage{
			ID:     "ses-" + randHex(8),
			Raw:    rawStr,
			SentAt: time.Now().UTC().Format(time.RFC3339),
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindSESMessage, msg.ID, msg)
	}
}

func (s *SESInbox) ListMessages(ctx context.Context, sid, acct string) ([]SESMessage, error) {
	return ListTyped[SESMessage](ctx, s.store, sid, acct, "", kindSESMessage)
}

func (s *SESInbox) ClearMessages(ctx context.Context, sid, acct string) error {
	_, err := s.store.db.DB().ExecContext(ctx, `DELETE FROM dataplane_resources WHERE session_id=? AND account_id=? AND kind=?`, sid, acct, kindSESMessage)
	return err
}

func (s *SESInbox) ServeHTTP(w http.ResponseWriter, r *http.Request, sid, acct string) {
	switch r.Method {
	case http.MethodGet:
		msgs, _ := s.ListMessages(r.Context(), sid, acct)
		writeJSON(w, http.StatusOK, map[string]any{"messages": msgs})
	case http.MethodDelete:
		_ = s.ClearMessages(r.Context(), sid, acct)
		writeJSON(w, http.StatusOK, map[string]any{"cleared": true})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}
