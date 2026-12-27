package elbv2

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	TunnelPort         = 15001
	TunnelTokenHeader  = "X-Arena-Tunnel-Token"
	defaultDialTimeout = 5 * time.Second
)

// DialContextFunc matches http.Transport.DialContext.
type DialContextFunc = func(ctx context.Context, network, addr string) (net.Conn, error)

type bufferedConn struct {
	net.Conn
	br *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) {
	return c.br.Read(p)
}

func (c *bufferedConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}

func tunnelEndpoint(routerMgmtIP string) (string, error) {
	host := strings.TrimSpace(routerMgmtIP)
	if host == "" {
		return "", fmt.Errorf("vpc-agent router management IP is empty")
	}
	if _, _, err := net.SplitHostPort(host); err == nil {
		return host, nil
	}
	return net.JoinHostPort(host, strconv.Itoa(TunnelPort)), nil
}

// TunnelDialer returns a DialContext function that opens a TCP stream through
// a vpc-agent HTTP/1.1 CONNECT tunnel on <routerMgmtIP>:15001 authenticated with
// X-Arena-Tunnel-Token.
func TunnelDialer(routerMgmtIP, tunnelToken string) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if strings.ContainsAny(addr, "\r\n") {
			return nil, fmt.Errorf("invalid CONNECT target address: contains CR/LF")
		}
		if strings.ContainsAny(tunnelToken, "\r\n") {
			return nil, fmt.Errorf("invalid tunnel token: contains CR/LF")
		}
		endpoint, err := tunnelEndpoint(routerMgmtIP)
		if err != nil {
			return nil, err
		}
		if ctx == nil {
			ctx = context.Background()
		}
		d := &net.Dialer{Timeout: defaultDialTimeout}
		conn, err := d.DialContext(ctx, "tcp", endpoint)
		if err != nil {
			return nil, fmt.Errorf("dial vpc-agent tunnel %s: %w", endpoint, err)
		}

		deadline := time.Now().Add(defaultDialTimeout)
		if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
			deadline = dl
		}
		_ = conn.SetDeadline(deadline)

		req := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n%s: %s\r\n\r\n", addr, addr, TunnelTokenHeader, tunnelToken)
		if _, err := conn.Write([]byte(req)); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("write CONNECT to %s: %w", endpoint, err)
		}

		br := bufio.NewReader(conn)
		resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
		if err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("read CONNECT response from %s: %w", endpoint, err)
		}
		if resp.StatusCode != http.StatusOK {
			_ = conn.Close()
			return nil, fmt.Errorf("vpc-agent CONNECT %s rejected: HTTP %d %s", addr, resp.StatusCode, resp.Status)
		}
		_ = conn.SetDeadline(time.Time{})
		return &bufferedConn{Conn: conn, br: br}, nil
	}
}

// NewStreamingReverseProxy constructs an httputil.ReverseProxy backed by TunnelDialer
// that streams request and response bodies, preserves status codes/headers/cookies,
// injects X-Forwarded-For / X-Forwarded-Proto / X-Forwarded-Port, and returns 502 on dial failure.
func NewStreamingReverseProxy(routerMgmtIP, tunnelToken, targetIP string, port int, proto string, listenPort int) *httputil.ReverseProxy {
	if proto == "" {
		proto = "http"
	}
	target := &url.URL{
		Scheme: "http",
		Host:   net.JoinHostPort(targetIP, strconv.Itoa(port)),
	}
	tr := &http.Transport{
		DialContext:           TunnelDialer(routerMgmtIP, tunnelToken),
		DisableKeepAlives:     true,
		ResponseHeaderTimeout: 30 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	rp := &httputil.ReverseProxy{
		Transport:     tr,
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.Host = pr.In.Host
			if pr.In.RemoteAddr != "" {
				clientIP := pr.In.RemoteAddr
				if h, _, err := net.SplitHostPort(clientIP); err == nil {
					clientIP = h
				}
				if prior := pr.In.Header.Get("X-Forwarded-For"); prior != "" {
					pr.Out.Header.Set("X-Forwarded-For", prior+", "+clientIP)
				} else {
					pr.Out.Header.Set("X-Forwarded-For", clientIP)
				}
			}
			pr.Out.Header.Set("X-Forwarded-Proto", strings.ToLower(proto))
			if listenPort > 0 {
				pr.Out.Header.Set("X-Forwarded-Port", strconv.Itoa(listenPort))
			}
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			http.Error(w, "upstream unreachable via VPC: "+err.Error(), http.StatusBadGateway)
		},
	}
	return rp
}
