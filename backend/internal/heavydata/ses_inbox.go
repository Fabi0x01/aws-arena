package heavydata

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/mail"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

const kindSESMessage = "ses_message"

type SESMessage struct {
	ID        string   `json:"id"`
	From      string   `json:"from"`
	To        []string `json:"to"`
	Subject   string   `json:"subject"`
	BodyText  string   `json:"bodyText,omitempty"`
	BodyHTML  string   `json:"bodyHtml,omitempty"`
	Raw       string   `json:"raw,omitempty"`
	EventType string   `json:"eventType,omitempty"` // Delivery | Bounce | Complaint
	Source    string   `json:"source,omitempty"`    // api | smtp
	SentAt    string   `json:"sentAt"`
}

type SESInbox struct {
	store          *Store
	mu             sync.RWMutex
	activeSess     func() string
	eventPublisher func(ctx context.Context, sid, acct, reg, eventType string, msg SESMessage)
	tlsConfig      *tls.Config
}

func NewSESInbox(store *Store) *SESInbox {
	return &SESInbox{store: store}
}

func (s *SESInbox) SetEventPublisher(fn func(ctx context.Context, sid, acct, reg, eventType string, msg SESMessage)) {
	s.mu.Lock()
	s.eventPublisher = fn
	s.mu.Unlock()
}

func (s *SESInbox) SetTLSConfig(cfg *tls.Config) {
	s.mu.Lock()
	s.tlsConfig = cfg
	s.mu.Unlock()
}

func (s *SESInbox) notifyEvent(ctx context.Context, sid, acct, reg string, msg SESMessage) {
	if msg.EventType != "Bounce" && msg.EventType != "Complaint" {
		return
	}
	s.mu.RLock()
	fn := s.eventPublisher
	s.mu.RUnlock()
	if fn != nil {
		fn(ctx, sid, acct, reg, msg.EventType, msg)
	}
}

func (s *SESInbox) SetActiveSessionFunc(fn func() string) {
	s.mu.Lock()
	s.activeSess = fn
	s.mu.Unlock()
}

func detectSESEventType(recipients []string) string {
	for _, r := range recipients {
		lr := strings.ToLower(strings.TrimSpace(r))
		if strings.Contains(lr, "bounce@simulator.amazonses.com") {
			return "Bounce"
		}
		if strings.Contains(lr, "complaint@simulator.amazonses.com") {
			return "Complaint"
		}
	}
	return "Delivery"
}

func parseMIMEMessage(raw []byte) (from string, to []string, subject, bodyText, bodyHTML string) {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return "", nil, "", string(raw), ""
	}
	from = msg.Header.Get("From")
	if addrs, aErr := msg.Header.AddressList("To"); aErr == nil {
		for _, a := range addrs {
			to = append(to, a.Address)
		}
	} else if rawTo := msg.Header.Get("To"); rawTo != "" {
		to = append(to, rawTo)
	}
	subject = msg.Header.Get("Subject")
	b, _ := io.ReadAll(io.LimitReader(msg.Body, 1<<20))
	ct := strings.ToLower(msg.Header.Get("Content-Type"))
	if strings.Contains(ct, "text/html") {
		bodyHTML = string(b)
	} else {
		bodyText = string(b)
	}
	return from, to, subject, bodyText, bodyHTML
}

// CaptureFromRequest records an email from SES v2 JSON, SES v1 Query form, or MIME SendRawEmail.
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
	if json.Unmarshal(body, &v2) == nil && (v2.FromEmailAddress != "" || len(v2.Destination.ToAddresses) > 0 || v2.Content.Raw.Data != "") {
		msg := SESMessage{
			ID:       "ses-" + randHex(8),
			From:     v2.FromEmailAddress,
			To:       v2.Destination.ToAddresses,
			Subject:  v2.Content.Simple.Subject.Data,
			BodyText: v2.Content.Simple.Body.Text.Data,
			BodyHTML: v2.Content.Simple.Body.Html.Data,
			Raw:      v2.Content.Raw.Data,
			Source:   "api",
			SentAt:   time.Now().UTC().Format(time.RFC3339),
		}
		if v2.Content.Raw.Data != "" {
			if dec, err := base64.StdEncoding.DecodeString(v2.Content.Raw.Data); err == nil {
				f, t, subj, bt, bh := parseMIMEMessage(dec)
				if msg.From == "" {
					msg.From = f
				}
				if len(msg.To) == 0 {
					msg.To = t
				}
				if msg.Subject == "" {
					msg.Subject = subj
				}
				if msg.BodyText == "" {
					msg.BodyText = bt
				}
				if msg.BodyHTML == "" {
					msg.BodyHTML = bh
				}
				msg.Raw = string(dec)
			}
		}
		msg.EventType = detectSESEventType(msg.To)
		_ = s.store.Put(ctx, sid, acct, reg, kindSESMessage, msg.ID, msg)
		s.notifyEvent(ctx, sid, acct, reg, msg)
		return
	}

	// SES v1 Query form encoding
	rawStr := string(body)
	if strings.Contains(rawStr, "Action=SendEmail") || strings.Contains(rawStr, "Action=SendRawEmail") {
		vals, _ := url.ParseQuery(rawStr)
		action := vals.Get("Action")
		msg := SESMessage{
			ID:     "ses-" + randHex(8),
			From:   vals.Get("Source"),
			Source: "api",
			SentAt: time.Now().UTC().Format(time.RFC3339),
		}
		if action == "SendRawEmail" {
			if b64 := vals.Get("RawMessage.Data"); b64 != "" {
				if dec, err := base64.StdEncoding.DecodeString(b64); err == nil {
					f, t, subj, bt, bh := parseMIMEMessage(dec)
					if msg.From == "" {
						msg.From = f
					}
					msg.To = t
					msg.Subject = subj
					msg.BodyText = bt
					msg.BodyHTML = bh
					msg.Raw = string(dec)
				}
			}
		} else {
			msg.Subject = vals.Get("Message.Subject.Data")
			msg.BodyText = vals.Get("Message.Body.Text.Data")
			msg.BodyHTML = vals.Get("Message.Body.Html.Data")
			var keys []string
			for k := range vals {
				if strings.HasPrefix(k, "Destination.ToAddresses.member.") {
					keys = append(keys, k)
				}
			}
			sort.Strings(keys)
			for _, k := range keys {
				if v := vals.Get(k); v != "" {
					msg.To = append(msg.To, v)
				}
			}
			msg.Raw = rawStr
		}
		msg.EventType = detectSESEventType(msg.To)
		_ = s.store.Put(ctx, sid, acct, reg, kindSESMessage, msg.ID, msg)
		s.notifyEvent(ctx, sid, acct, reg, msg)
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

// SMTPServer is a lightweight embedded SMTP listener writing received emails into SESInbox.
type SMTPServer struct {
	ln    net.Listener
	inbox *SESInbox
	acct  func() string
	quit  chan struct{}
}

func (s *SESInbox) StartSMTP(addr string, activeAccount func() string) (*SMTPServer, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	srv := &SMTPServer{ln: ln, inbox: s, acct: activeAccount, quit: make(chan struct{})}
	go srv.serve()
	return srv, nil
}

func (srv *SMTPServer) Addr() string { return srv.ln.Addr().String() }

func (srv *SMTPServer) Close() error {
	select {
	case <-srv.quit:
	default:
		close(srv.quit)
	}
	return srv.ln.Close()
}

func (srv *SMTPServer) serve() {
	for {
		conn, err := srv.ln.Accept()
		if err != nil {
			return
		}
		go srv.handleConn(conn)
	}
}

func (srv *SMTPServer) handleConn(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Minute))
	w := bufio.NewWriter(conn)
	r := bufio.NewReader(conn)
	send := func(line string) {
		_, _ = fmt.Fprintf(w, "%s\r\n", line)
		_ = w.Flush()
	}
	send("220 aws-arena.local ESMTP ready")

	var from string
	var rcpts []string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.TrimSpace(line)
		upper := strings.ToUpper(cmd)
		switch {
		case strings.HasPrefix(upper, "EHLO"):
			send("250-aws-arena.local")
			send("250-AUTH PLAIN LOGIN")
			srv.inbox.mu.RLock()
			hasTLS := srv.inbox.tlsConfig != nil
			srv.inbox.mu.RUnlock()
			if hasTLS {
				send("250-STARTTLS")
			}
			send("250 OK")
		case upper == "STARTTLS":
			srv.inbox.mu.RLock()
			tcfg := srv.inbox.tlsConfig
			srv.inbox.mu.RUnlock()
			if tcfg == nil {
				send("454 TLS not available")
				continue
			}
			send("220 Ready to start TLS")
			tlsConn := tls.Server(conn, tcfg)
			if err := tlsConn.Handshake(); err != nil {
				return
			}
			conn = tlsConn
			r = bufio.NewReader(conn)
			w = bufio.NewWriter(conn)
		case strings.HasPrefix(upper, "AUTH PLAIN"):
			send("235 Authentication successful")
		case strings.HasPrefix(upper, "AUTH LOGIN"):
			send("334 VXNlcm5hbWU6")
			_, _ = r.ReadString('\n')
			send("334 UGFzc3dvcmQ6")
			_, _ = r.ReadString('\n')
			send("235 Authentication successful")
		case strings.HasPrefix(upper, "HELO"):
			send("250 OK")
		case strings.HasPrefix(upper, "MAIL FROM:"):
			from = strings.Trim(strings.TrimSpace(cmd[10:]), "<>")
			send("250 OK")
		case strings.HasPrefix(upper, "RCPT TO:"):
			rcpts = append(rcpts, strings.Trim(strings.TrimSpace(cmd[8:]), "<>"))
			send("250 OK")
		case upper == "RSET":
			from = ""
			rcpts = nil
			send("250 OK")
		case upper == "NOOP":
			send("250 OK")
		case upper == "QUIT":
			send("221 Bye")
			return
		case upper == "DATA":
			send("354 End data with <CR><LF>.<CR><LF>")
			var data bytes.Buffer
			for {
				dl, dErr := r.ReadString('\n')
				if dErr != nil {
					return
				}
				if strings.TrimRight(dl, "\r\n") == "." {
					break
				}
				if strings.HasPrefix(dl, "..") {
					dl = dl[1:]
				}
				data.WriteString(dl)
			}
			f, t, subj, bt, bh := parseMIMEMessage(data.Bytes())
			if from != "" {
				f = from
			}
			if len(rcpts) > 0 {
				t = append([]string(nil), rcpts...)
			}
			sid := "default"
			srv.inbox.mu.RLock()
			if srv.inbox.activeSess != nil {
				if a := srv.inbox.activeSess(); a != "" {
					sid = a
				}
			}
			srv.inbox.mu.RUnlock()
			acct := "111111111111"
			if srv.acct != nil {
				if a := srv.acct(); a != "" {
					acct = a
				}
			}
			msg := SESMessage{
				ID:        "ses-" + randHex(8),
				From:      f,
				To:        t,
				Subject:   subj,
				BodyText:  bt,
				BodyHTML:  bh,
				Raw:       data.String(),
				EventType: detectSESEventType(t),
				Source:    "smtp",
				SentAt:    time.Now().UTC().Format(time.RFC3339),
			}
			_ = srv.inbox.store.Put(context.Background(), sid, acct, "us-east-1", kindSESMessage, msg.ID, msg)
			from = ""
			rcpts = nil
			send("250 OK queued as " + msg.ID)
		default:
			send("500 Unrecognized command")
		}
	}
}
