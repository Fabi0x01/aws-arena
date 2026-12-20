package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestTunnelAuthFailClosedAndRejectsMismatch(t *testing.T) {
	tests := []struct {
		name        string
		serverToken string
		clientToken string
	}{
		{"empty server token", "", "anything"},
		{"missing client token", "secret-token", ""},
		{"wrong client token", "secret-token", "wrong-token"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := NewAgent(Config{
				TunnelAddr:  "127.0.0.1:0",
				TunnelToken: tc.serverToken,
			})
			if err := a.Start(); err != nil {
				t.Fatalf("Start: %v", err)
			}
			defer a.Close()

			conn, err := net.DialTimeout("tcp", a.TunnelAddr(), 2*time.Second)
			if err != nil {
				t.Fatalf("dial tunnel: %v", err)
			}
			defer conn.Close()

			req := "CONNECT 127.0.0.1:1 HTTP/1.1\r\nHost: 127.0.0.1:1\r\n"
			if tc.clientToken != "" {
				req += "X-Arena-Tunnel-Token: " + tc.clientToken + "\r\n"
			}
			req += "\r\n"
			if _, err := conn.Write([]byte(req)); err != nil {
				t.Fatalf("write request: %v", err)
			}
			resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatalf("read response: %v", err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("expected 403 Forbidden, got %d", resp.StatusCode)
			}
		})
	}
}

func TestTunnelConnectBidirectionalStreamingAndHalfClose(t *testing.T) {
	// Echo TCP server that reads until EOF, then echoes everything prefixed with "ECHO:".
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo: %v", err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		data, err := io.ReadAll(conn)
		if err != nil {
			return
		}
		_, _ = conn.Write(append([]byte("ECHO:"), data...))
	}()

	a := NewAgent(Config{
		TunnelAddr:  "127.0.0.1:0",
		TunnelToken: "tok-12345",
		DialTimeout: 2 * time.Second,
	})
	if err := a.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer a.Close()

	conn, err := net.DialTimeout("tcp", a.TunnelAddr(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial tunnel: %v", err)
	}
	defer conn.Close()

	// Send CONNECT plus pipelined payload bytes in the same write to verify buffered bytes are not lost.
	connectReq := "CONNECT " + ln.Addr().String() + " HTTP/1.1\r\n" +
		"Host: " + ln.Addr().String() + "\r\n" +
		"X-Arena-Tunnel-Token: tok-12345\r\n\r\n"
	if _, err := conn.Write([]byte(connectReq)); err != nil {
		t.Fatalf("write CONNECT: %v", err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatalf("read CONNECT response: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 Connection Established, got %d", resp.StatusCode)
	}

	payload := bytes.Repeat([]byte("stream-chunk-"), 1024)
	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("write payload: %v", err)
	}
	// Half-close write side; echo server must still send response back!
	if tc, ok := conn.(*net.TCPConn); ok {
		if err := tc.CloseWrite(); err != nil {
			t.Fatalf("CloseWrite: %v", err)
		}
	}
	got, err := io.ReadAll(br)
	if err != nil {
		t.Fatalf("read echoed payload: %v", err)
	}
	want := append([]byte("ECHO:"), payload...)
	if !bytes.Equal(got, want) {
		t.Fatalf("echo mismatch: got %d bytes, want %d bytes", len(got), len(want))
	}
}

func TestVPCEProxyHeaderOverwriteAndLiveReload(t *testing.T) {
	var gotVPCE, gotToken, gotRealIP, gotHost string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotVPCE = r.Header.Get("X-Arena-Source-Vpce")
		gotToken = r.Header.Get("X-Arena-Tunnel-Token")
		gotRealIP = r.Header.Get("X-Arena-Real-Source-IP")
		gotHost = r.Host
		_, _ = io.WriteString(w, "ok:"+gotVPCE)
	}))
	defer upstream.Close()

	cfgPath := filepath.Join(t.TempDir(), "vpce-routes.json")
	writeCfg := func(routes []VPCERoute) {
		b, err := json.Marshal(VPCEConfig{Routes: routes})
		if err != nil {
			t.Fatalf("marshal config: %v", err)
		}
		if err := os.WriteFile(cfgPath, b, 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
	}

	// Pick a free loopback port.
	tmpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	port := tmpLn.Addr().(*net.TCPAddr).Port
	_ = tmpLn.Close()

	writeCfg([]VPCERoute{{
		BindIP:   "127.0.0.1",
		Port:     port,
		VPCEID:   "vpce-initial",
		Upstream: upstream.URL,
	}})

	a := NewAgent(Config{
		TunnelAddr:      "127.0.0.1:0",
		TunnelToken:     "real-tunnel-tok",
		VPCEConfigPath:  cfgPath,
		GatewayUpstream: upstream.URL,
	})
	if err := a.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer a.Close()

	doReq := func() (string, error) {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+net.JoinHostPort("127.0.0.1", strconv.Itoa(port))+"/bucket/key", nil)
		req.Host = "my-bucket.s3.us-east-1.amazonaws.com"
		req.Header.Set("X-Arena-Source-Vpce", "vpce-spoofed")
		req.Header.Set("X-Arena-Tunnel-Token", "spoofed-tok")
		req.Header.Set("X-Arena-Real-Source-IP", "1.2.3.4")
		req.Header.Set("Connection", "X-Arena-Source-Vpce")
		cli := &http.Client{Timeout: 2 * time.Second}
		resp, err := cli.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return string(body), nil
	}

	body, err := doReq()
	if err != nil {
		t.Fatalf("initial VPCE request: %v", err)
	}
	if body != "ok:vpce-initial" || gotVPCE != "vpce-initial" {
		t.Fatalf("expected vpce-initial overwriting spoof, got body=%q header=%q", body, gotVPCE)
	}
	if gotToken != "real-tunnel-tok" {
		t.Fatalf("expected real-tunnel-tok, got %q", gotToken)
	}
	if gotRealIP != "127.0.0.1" {
		t.Fatalf("expected real peer IP 127.0.0.1 overwriting spoof, got %q", gotRealIP)
	}
	if gotHost != "my-bucket.s3.us-east-1.amazonaws.com" {
		t.Fatalf("expected original Host preserved, got %q", gotHost)
	}

	// Reload updating vpce_id in place.
	writeCfg([]VPCERoute{{
		BindIP:   "127.0.0.1",
		Port:     port,
		VPCEID:   "vpce-updated",
		Upstream: upstream.URL,
	}})
	if err := a.Reload(); err != nil {
		t.Fatalf("Reload update: %v", err)
	}
	body, err = doReq()
	if err != nil {
		t.Fatalf("updated VPCE request: %v", err)
	}
	if body != "ok:vpce-updated" || gotVPCE != "vpce-updated" {
		t.Fatalf("expected vpce-updated after Reload, got body=%q header=%q", body, gotVPCE)
	}

	// Reload removing route must stop listener.
	writeCfg(nil)
	if err := a.Reload(); err != nil {
		t.Fatalf("Reload remove: %v", err)
	}
	if _, err := doReq(); err == nil {
		t.Fatalf("expected error connecting after route removed")
	}
}

func TestIMDSAndECSMetadataRealSourceIPOverwrite(t *testing.T) {
	check := func(name string, addr string, useIMDS bool) {
		t.Run(name, func(t *testing.T) {
			var gotIP, gotToken, gotVPCE string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotIP = r.Header.Get("X-Arena-Real-Source-IP")
				gotToken = r.Header.Get("X-Arena-Tunnel-Token")
				gotVPCE = r.Header.Get("X-Arena-Source-Vpce")
				_, _ = io.WriteString(w, "ip="+gotIP)
			}))
			defer upstream.Close()

			cfg := Config{
				TunnelAddr:  "127.0.0.1:0",
				TunnelToken: "meta-tok",
			}
			if useIMDS {
				cfg.IMDSAddr = addr
				cfg.IMDSUpstream = upstream.URL
			} else {
				cfg.ECSMetaAddr = addr
				cfg.ECSMetaUpstream = upstream.URL
			}
			a := NewAgent(cfg)
			if err := a.Start(); err != nil {
				t.Fatalf("Start: %v", err)
			}
			defer a.Close()

			listenAddr := a.ECSMetaAddr()
			if useIMDS {
				listenAddr = a.IMDSAddr()
			}
			req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+listenAddr+"/latest/meta-data/", nil)
			req.Header.Set("X-Arena-Real-Source-IP", "10.99.99.99")
			req.Header.Set("X-Arena-Tunnel-Token", "evil")
			req.Header.Set("X-Arena-Source-Vpce", "vpce-evil")
			req.Header.Set("X-Forwarded-For", "10.88.88.88")
			req.Header.Set("Connection", "X-Arena-Real-Source-IP")

			cli := &http.Client{Timeout: 2 * time.Second}
			resp, err := cli.Do(req)
			if err != nil {
				t.Fatalf("GET meta: %v", err)
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			if !strings.Contains(string(body), "ip=127.0.0.1") || gotIP != "127.0.0.1" {
				t.Fatalf("expected peer IP 127.0.0.1 overwriting spoof, got body=%q header=%q", string(body), gotIP)
			}
			if gotToken != "meta-tok" {
				t.Fatalf("expected meta-tok, got %q", gotToken)
			}
			if gotVPCE != "" {
				t.Fatalf("expected spoofed X-Arena-Source-Vpce stripped, got %q", gotVPCE)
			}
		})
	}
	check("IMDSv2", "127.0.0.1:0", true)
	check("ECSMetadata", "127.0.0.1:0", false)
}
