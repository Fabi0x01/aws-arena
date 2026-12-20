package dockerctl

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// PTYSession represents a live interactive TTY exec session inside a container.
type PTYSession interface {
	io.ReadWriteCloser
	ID() string
	Resize(ctx context.Context, rows, cols int) error
	Wait(ctx context.Context) (int, error)
}

type mobyPTYSession struct {
	execID    string
	client    *MobyClient
	conn      net.Conn
	br        *bufio.Reader
	closeOnce sync.Once
	closeErr  error
}

func (s *mobyPTYSession) ID() string {
	return s.execID
}

// Read returns raw PTY output bytes (never demultiplexed because Tty: true).
func (s *mobyPTYSession) Read(p []byte) (int, error) {
	return s.br.Read(p)
}

// Write sends raw PTY input bytes directly to the hijacked Docker socket.
func (s *mobyPTYSession) Write(p []byte) (int, error) {
	return s.conn.Write(p)
}

// Close closes the underlying Unix socket connection idempotently.
func (s *mobyPTYSession) Close() error {
	s.closeOnce.Do(func() {
		s.closeErr = s.conn.Close()
	})
	return s.closeErr
}

// Resize updates the PTY dimensions for this exec session.
func (s *mobyPTYSession) Resize(ctx context.Context, rows, cols int) error {
	return s.client.ResizeExec(ctx, s.execID, rows, cols)
}

// Wait polls Docker's exec inspect endpoint until Running == false and returns ExitCode.
func (s *mobyPTYSession) Wait(ctx context.Context) (int, error) {
	backoff := 25 * time.Millisecond
	const maxBackoff = 100 * time.Millisecond
	execPath := "/exec/" + url.PathEscape(s.execID) + "/json"

	for {
		var inspect struct {
			Running  bool `json:"Running"`
			ExitCode int  `json:"ExitCode"`
		}
		code, raw, err := s.client.doJSON(ctx, http.MethodGet, execPath, nil, &inspect)
		if err != nil {
			if ctx.Err() != nil {
				return -1, ctx.Err()
			}
			return -1, err
		}
		if code < 200 || code >= 300 {
			return -1, fmt.Errorf("exec inspect %s (%d): %s", s.execID, code, string(raw))
		}
		if !inspect.Running {
			return inspect.ExitCode, nil
		}

		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return -1, ctx.Err()
		case <-timer.C:
		}
		if backoff < maxBackoff {
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
		}
	}
}

// ExecInteractive starts a persistent interactive TTY exec session via raw HTTP/1.1 TCP hijack
// over the Docker Unix socket. Pure Go (no CGO, no host PTY kernel device required).
func (c *MobyClient) ExecInteractive(ctx context.Context, containerID string, cmd, env []string, rows, cols int) (PTYSession, error) {
	payload := map[string]any{
		"AttachStdin":  true,
		"AttachStdout": true,
		"AttachStderr": true,
		"Tty":          true,
		"Cmd":          cmd,
	}
	if len(env) > 0 {
		payload["Env"] = env
	}

	var created struct {
		ID string `json:"Id"`
	}
	code, raw, err := c.doJSON(ctx, http.MethodPost, "/containers/"+url.PathEscape(containerID)+"/exec", payload, &created)
	if err != nil {
		return nil, fmt.Errorf("exec create: %w", err)
	}
	if code < 200 || code >= 300 {
		return nil, fmt.Errorf("exec create (%d): %s", code, string(raw))
	}
	if created.ID == "" {
		return nil, fmt.Errorf("exec create returned empty exec ID")
	}

	dialer := &net.Dialer{}
	conn, err := dialer.DialContext(ctx, "unix", c.socket)
	if err != nil {
		return nil, fmt.Errorf("dial docker socket %s: %w", c.socket, err)
	}

	stopAbort := context.AfterFunc(ctx, func() {
		_ = conn.Close()
	})

	startBody, err := json.Marshal(map[string]any{
		"Detach": false,
		"Tty":    true,
	})
	if err != nil {
		stopAbort()
		_ = conn.Close()
		return nil, err
	}

	reqPath := "/exec/" + url.PathEscape(created.ID) + "/start"
	rawReq := fmt.Sprintf(
		"POST %s HTTP/1.1\r\nHost: docker\r\nContent-Type: application/json\r\nConnection: Upgrade\r\nUpgrade: tcp\r\nContent-Length: %d\r\n\r\n%s",
		reqPath, len(startBody), startBody,
	)
	if _, err := io.WriteString(conn, rawReq); err != nil {
		stopAbort()
		_ = conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("exec start write: %w", err)
	}

	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodPost})
	if err != nil {
		stopAbort()
		_ = conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("exec start response: %w", err)
	}
	if !stopAbort() {
		_ = conn.Close()
		return nil, ctx.Err()
	}

	if resp.StatusCode != http.StatusSwitchingProtocols && resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		_ = conn.Close()
		return nil, fmt.Errorf("exec start %s (%d): %s", created.ID, resp.StatusCode, string(errBody))
	}

	sess := &mobyPTYSession{
		execID: created.ID,
		client: c,
		conn:   conn,
		br:     br,
	}
	if rows > 0 && cols > 0 {
		// Best-effort initial resize; short-lived commands may exit before resize completes.
		_ = sess.Resize(ctx, rows, cols)
	}
	return sess, nil
}

// ResizeExec resizes a running Docker exec PTY session (clamping rows and cols to >= 1).
func (c *MobyClient) ResizeExec(ctx context.Context, execID string, rows, cols int) error {
	if rows < 1 {
		rows = 1
	}
	if cols < 1 {
		cols = 1
	}
	p := fmt.Sprintf("/exec/%s/resize?h=%d&w=%d", url.PathEscape(execID), rows, cols)
	code, raw, err := c.doJSON(ctx, http.MethodPost, p, nil, nil)
	if err != nil {
		return err
	}
	if code < 200 || code >= 300 {
		return fmt.Errorf("exec resize %s (%d): %s", execID, code, string(raw))
	}
	return nil
}
