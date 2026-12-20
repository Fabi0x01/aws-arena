package dockerctl

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type mockDockerPTYServer struct {
	t          *testing.T
	sockPath   string
	ln         net.Listener
	mu         sync.Mutex
	conns      map[net.Conn]struct{}
	execCreate map[string]any
	resizes    []string
	volumes    []map[string]any
	leftover   []byte
	running    atomic.Bool
	exitCode   atomic.Int32
	startCode  int
	wg         sync.WaitGroup
}

func newMockDockerPTYServer(t *testing.T, leftover []byte) *mockDockerPTYServer {
	t.Helper()
	// Keep socket path short for macOS 104-byte Unix socket limit.
	dir, err := os.MkdirTemp("", "m17d")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	sockPath := filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("net.Listen unix: %v", err)
	}
	s := &mockDockerPTYServer{
		t:         t,
		sockPath:  sockPath,
		ln:        ln,
		conns:     make(map[net.Conn]struct{}),
		leftover:  leftover,
		startCode: http.StatusSwitchingProtocols,
	}
	s.running.Store(true)
	t.Cleanup(func() {
		_ = ln.Close()
		s.mu.Lock()
		for c := range s.conns {
			_ = c.Close()
		}
		s.mu.Unlock()
		s.wg.Wait()
		_ = os.RemoveAll(dir)
	})
	s.wg.Add(1)
	go s.serve()
	return s
}

func (s *mockDockerPTYServer) serve() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conns[conn] = struct{}{}
		s.mu.Unlock()
		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			defer func() {
				s.mu.Lock()
				delete(s.conns, c)
				s.mu.Unlock()
				_ = c.Close()
			}()
			s.handleConn(c)
		}(conn)
	}
}

func (s *mockDockerPTYServer) handleConn(conn net.Conn) {
	br := bufio.NewReader(conn)
	for {
		req, err := http.ReadRequest(br)
		if err != nil {
			return
		}
		body, _ := io.ReadAll(req.Body)
		_ = req.Body.Close()

		switch {
		case req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/exec"):
			var payload map[string]any
			_ = json.Unmarshal(body, &payload)
			s.mu.Lock()
			s.execCreate = payload
			s.mu.Unlock()
			writeHTTPJSON(conn, http.StatusCreated, `{"Id":"exec-123"}`)

		case req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/start"):
			if s.startCode >= 300 {
				writeHTTPJSON(conn, s.startCode, `{"message":"boom"}`)
				return
			}
			// Send HTTP 101 Switching Protocols + optional leftover raw PTY bytes in the same write.
			var hdr bytes.Buffer
			if s.startCode == http.StatusOK {
				hdr.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/vnd.docker.raw-stream\r\n\r\n")
			} else {
				hdr.WriteString("HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
			}
			if len(s.leftover) > 0 {
				hdr.Write(s.leftover)
			}
			if _, err := conn.Write(hdr.Bytes()); err != nil {
				return
			}
			// Raw bidirectional PTY echo (no 8-byte Docker mux headers!).
			buf := make([]byte, 1024)
			for {
				n, err := br.Read(buf)
				if n > 0 {
					if _, wErr := conn.Write(buf[:n]); wErr != nil {
						return
					}
				}
				if err != nil {
					return
				}
			}

		case req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/resize"):
			s.mu.Lock()
			s.resizes = append(s.resizes, req.URL.RawQuery)
			s.mu.Unlock()
			writeHTTPJSON(conn, http.StatusOK, `{}`)

		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/json"):
			resp := fmt.Sprintf(`{"Running":%t,"ExitCode":%d}`, s.running.Load(), s.exitCode.Load())
			writeHTTPJSON(conn, http.StatusOK, resp)

		case req.Method == http.MethodPost && req.URL.Path == "/volumes/create":
			var payload map[string]any
			_ = json.Unmarshal(body, &payload)
			s.mu.Lock()
			s.volumes = append(s.volumes, payload)
			s.mu.Unlock()
			writeHTTPJSON(conn, http.StatusCreated, `{"Name":"vol-ok"}`)

		default:
			writeHTTPJSON(conn, http.StatusNotFound, `{"message":"not found"}`)
		}
	}
}

func writeHTTPJSON(w io.Writer, code int, body string) {
	statusText := http.StatusText(code)
	_, _ = fmt.Fprintf(w, "HTTP/1.1 %d %s\r\nContent-Type: application/json\r\nContent-Length: %s\r\n\r\n%s",
		code, statusText, strconv.Itoa(len(body)), body)
}

func TestMobyExecInteractiveRawPTYAndLifecycle(t *testing.T) {
	leftover := []byte("welcome\r\n$ ")
	srv := newMockDockerPTYServer(t, leftover)

	t.Setenv("DOCKER_HOST", "unix://"+srv.sockPath)
	cli, err := NewMobyClient()
	if err != nil {
		t.Fatalf("NewMobyClient: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := cli.ExecInteractive(ctx, "ctr-1", []string{"/bin/bash", "-l"}, []string{"TERM=xterm-256color"}, 30, 120)
	if err != nil {
		t.Fatalf("ExecInteractive: %v", err)
	}
	defer sess.Close()

	if sess.ID() != "exec-123" {
		t.Fatalf("expected exec ID exec-123, got %q", sess.ID())
	}

	// Verify exec create payload asked for TTY + stdin/stdout/stderr + Cmd + Env.
	srv.mu.Lock()
	ec := srv.execCreate
	resizes := append([]string(nil), srv.resizes...)
	srv.mu.Unlock()
	if ec["Tty"] != true || ec["AttachStdin"] != true || ec["AttachStdout"] != true || ec["AttachStderr"] != true {
		t.Fatalf("unexpected exec create payload: %#v", ec)
	}
	if cmdList, ok := ec["Cmd"].([]any); !ok || len(cmdList) != 2 || cmdList[0] != "/bin/bash" || cmdList[1] != "-l" {
		t.Fatalf("unexpected exec create Cmd: %#v", ec["Cmd"])
	}
	if envList, ok := ec["Env"].([]any); !ok || len(envList) != 1 || envList[0] != "TERM=xterm-256color" {
		t.Fatalf("unexpected exec create Env: %#v", ec["Env"])
	}
	if len(resizes) != 1 || resizes[0] != "h=30&w=120" {
		t.Fatalf("expected initial resize h=30&w=120, got %v", resizes)
	}

	// Read leftover bytes buffered immediately after HTTP 101 headers.
	got := make([]byte, len(leftover))
	if _, err := io.ReadFull(sess, got); err != nil {
		t.Fatalf("ReadFull leftover: %v", err)
	}
	if !bytes.Equal(got, leftover) {
		t.Fatalf("expected leftover %q, got %q", leftover, got)
	}

	// Verify raw bidirectional bytes including Ctrl+C, Tab, and ANSI escapes (no Docker demux).
	payload := []byte("ls\t\x1b[A\x03\r\n")
	if _, err := sess.Write(payload); err != nil {
		t.Fatalf("Write: %v", err)
	}
	echo := make([]byte, len(payload))
	if _, err := io.ReadFull(sess, echo); err != nil {
		t.Fatalf("ReadFull echo: %v", err)
	}
	if !bytes.Equal(echo, payload) {
		t.Fatalf("expected raw echo %x, got %x", payload, echo)
	}

	// Resize clamping and explicit resize.
	if err := sess.Resize(ctx, 0, -5); err != nil {
		t.Fatalf("Resize clamp: %v", err)
	}
	if err := sess.Resize(ctx, 50, 160); err != nil {
		t.Fatalf("Resize 50x160: %v", err)
	}
	srv.mu.Lock()
	resizes = append([]string(nil), srv.resizes...)
	srv.mu.Unlock()
	if len(resizes) != 3 || resizes[1] != "h=1&w=1" || resizes[2] != "h=50&w=160" {
		t.Fatalf("unexpected resize queries: %v", resizes)
	}

	// Wait polls until Running == false and returns ExitCode.
	go func() {
		time.Sleep(60 * time.Millisecond)
		srv.exitCode.Store(42)
		srv.running.Store(false)
	}()
	code, err := sess.Wait(ctx)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if code != 42 {
		t.Fatalf("expected exit code 42, got %d", code)
	}

	// Concurrent Close safety under -race.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = sess.Close()
		}()
	}
	wg.Wait()
}

func TestMobyExecInteractiveStartErrorAndEnsureVolume(t *testing.T) {
	srv := newMockDockerPTYServer(t, nil)
	srv.startCode = http.StatusInternalServerError

	t.Setenv("DOCKER_HOST", "unix://"+srv.sockPath)
	cli, err := NewMobyClient()
	if err != nil {
		t.Fatalf("NewMobyClient: %v", err)
	}

	ctx := context.Background()
	if _, err := cli.ExecInteractive(ctx, "ctr-1", []string{"/bin/sh"}, nil, 24, 80); err == nil {
		t.Fatalf("expected error on 500 start response")
	}

	// EnsureVolume creates labeled volume idempotently.
	wantLabels := map[string]string{
		"aws-arena.session": "s1",
		"aws-arena.role":    "cloudshell-home",
	}
	for i := 0; i < 2; i++ {
		if err := cli.EnsureVolume(ctx, "aws-arena-cs-home-s1", wantLabels); err != nil {
			t.Fatalf("EnsureVolume call %d: %v", i+1, err)
		}
	}
	srv.mu.Lock()
	vols := srv.volumes
	srv.mu.Unlock()
	if len(vols) != 2 || vols[0]["Name"] != "aws-arena-cs-home-s1" {
		t.Fatalf("unexpected volumes: %#v", vols)
	}
	labels, ok := vols[0]["Labels"].(map[string]any)
	if !ok || labels["aws-arena.session"] != "s1" || labels["aws-arena.role"] != "cloudshell-home" {
		t.Fatalf("unexpected volume labels: %#v", vols[0]["Labels"])
	}
}

func TestMobyExecInteractiveWaitHonorsCancel(t *testing.T) {
	srv := newMockDockerPTYServer(t, nil)
	t.Setenv("DOCKER_HOST", "unix://"+srv.sockPath)
	cli, err := NewMobyClient()
	if err != nil {
		t.Fatalf("NewMobyClient: %v", err)
	}

	sess, err := cli.ExecInteractive(context.Background(), "ctr-1", []string{"/bin/sh"}, nil, 24, 80)
	if err != nil {
		t.Fatalf("ExecInteractive: %v", err)
	}
	defer sess.Close()

	waitCtx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	_, err = sess.Wait(waitCtx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
}

func TestNewMobyClientRejectsNonUnixDockerHost(t *testing.T) {
	for _, bad := range []string{"tcp://127.0.0.1:2375", "http://localhost:2375", "unix://"} {
		t.Setenv("DOCKER_HOST", bad)
		if _, err := NewMobyClient(); err == nil {
			t.Fatalf("expected error for DOCKER_HOST=%q", bad)
		}
	}
}

func TestMobyExecInteractiveHTTP200Fallback(t *testing.T) {
	leftover := []byte("# ")
	srv := newMockDockerPTYServer(t, leftover)
	srv.startCode = http.StatusOK

	t.Setenv("DOCKER_HOST", "unix://"+srv.sockPath)
	cli, err := NewMobyClient()
	if err != nil {
		t.Fatalf("NewMobyClient: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	sess, err := cli.ExecInteractive(ctx, "ctr-1", []string{"/bin/sh"}, nil, 24, 80)
	if err != nil {
		t.Fatalf("ExecInteractive 200 fallback: %v", err)
	}
	defer sess.Close()

	got := make([]byte, len(leftover))
	if _, err := io.ReadFull(sess, got); err != nil {
		t.Fatalf("ReadFull leftover: %v", err)
	}
	if !bytes.Equal(got, leftover) {
		t.Fatalf("expected %q, got %q", leftover, got)
	}
}
