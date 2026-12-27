package localguard

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCheckPortalAPI(t *testing.T) {
	cases := []struct {
		name   string
		method string
		host   string
		origin string
		sfs    string
		ct     string
		body   string
		want   int
	}{
		{"valid local GET", http.MethodGet, "127.0.0.1:8080", "", "", "", "", http.StatusOK},
		{"valid localhost POST json", http.MethodPost, "localhost:8080", "http://localhost:8080", "same-origin", "application/json; charset=utf-8", `{"a":1}`, http.StatusOK},
		{"valid ipv6 loopback", http.MethodGet, "[::1]:8080", "http://[::1]:8080", "same-origin", "", "", http.StatusOK},
		{"valid empty-body POST no CT", http.MethodPost, "127.0.0.1:8080", "http://127.0.0.1:8080", "same-origin", "", "", http.StatusOK},
		{"reject DNS rebinding host", http.MethodGet, "evil.example.com:8080", "", "", "", "", http.StatusForbidden},
		{"reject external Origin", http.MethodPost, "localhost:8080", "https://evil.example.com", "", "application/json", `{}`, http.StatusForbidden},
		{"reject null Origin", http.MethodPost, "localhost:8080", "null", "", "application/json", `{}`, http.StatusForbidden},
		{"reject cross-site GET", http.MethodGet, "localhost:8080", "", "cross-site", "", "", http.StatusForbidden},
		{"reject same-site POST", http.MethodPost, "localhost:8080", "", "same-site", "application/json", `{}`, http.StatusForbidden},
		{"reject text/plain POST", http.MethodPost, "127.0.0.1:8080", "", "", "text/plain", `{"a":1}`, http.StatusUnsupportedMediaType},
		{"reject form POST", http.MethodPost, "127.0.0.1:8080", "", "", "application/x-www-form-urlencoded", "a=1", http.StatusUnsupportedMediaType},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "/api/arena/scenarios", strings.NewReader(tc.body))
			req.Host = tc.host
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.sfs != "" {
				req.Header.Set("Sec-Fetch-Site", tc.sfs)
			}
			if tc.ct != "" {
				req.Header.Set("Content-Type", tc.ct)
			}
			rr := httptest.NewRecorder()
			ok := CheckPortalAPI(rr, req)
			if tc.want == http.StatusOK {
				if !ok {
					t.Fatalf("expected allowed, got %d %s", rr.Code, rr.Body.String())
				}
			} else {
				if ok || rr.Code != tc.want {
					t.Fatalf("expected %d, got ok=%v code=%d body=%s", tc.want, ok, rr.Code, rr.Body.String())
				}
			}
		})
	}
}

func TestCheckConsoleBFF(t *testing.T) {
	reqOK := httptest.NewRequest(http.MethodPost, "/api/console/s3", nil)
	reqOK.Host = "sess1.console.localhost:8080"
	reqOK.Header.Set("Origin", "http://sess1.console.localhost:8080")
	reqOK.Header.Set("Sec-Fetch-Site", "same-origin")
	if !CheckConsoleBFF(httptest.NewRecorder(), reqOK) {
		t.Fatal("expected valid console BFF request allowed")
	}

	reqBadHost := httptest.NewRequest(http.MethodGet, "/api/console/s3", nil)
	reqBadHost.Host = "evil.example.com"
	rr := httptest.NewRecorder()
	if CheckConsoleBFF(rr, reqBadHost) || rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bad host, got %d", rr.Code)
	}

	reqCross := httptest.NewRequest(http.MethodPost, "/api/console/s3", nil)
	reqCross.Host = "sess1.console.localhost:8080"
	reqCross.Header.Set("Sec-Fetch-Site", "cross-site")
	rr2 := httptest.NewRecorder()
	if CheckConsoleBFF(rr2, reqCross) || rr2.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-site, got %d", rr2.Code)
	}
}

func TestCheckGitHTTP(t *testing.T) {
	reqCLI := httptest.NewRequest(http.MethodGet, "/git/111111111111/us-east-1/repo/info/refs", nil)
	reqCLI.Host = "127.0.0.1:4566"
	if !CheckGitHTTP(httptest.NewRecorder(), reqCLI) {
		t.Fatal("expected local git CLI request allowed")
	}

	reqCore := httptest.NewRequest(http.MethodGet, "/git/111111111111/us-east-1/repo/info/refs", nil)
	reqCore.Host = "aws-arena-core:4566"
	if !CheckGitHTTP(httptest.NewRecorder(), reqCore) {
		t.Fatal("expected internal aws-arena-core git request allowed")
	}

	reqBrowser := httptest.NewRequest(http.MethodPost, "/git/111111111111/us-east-1/repo/git-receive-pack", nil)
	reqBrowser.Host = "127.0.0.1:8080"
	reqBrowser.Header.Set("Origin", "https://evil.example.com")
	rr := httptest.NewRecorder()
	if CheckGitHTTP(rr, reqBrowser) || rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for browser Origin on git HTTP, got %d", rr.Code)
	}

	reqRebind := httptest.NewRequest(http.MethodGet, "/git/111111111111/us-east-1/repo/info/refs", nil)
	reqRebind.Host = "evil.example.com:8080"
	rr2 := httptest.NewRecorder()
	if CheckGitHTTP(rr2, reqRebind) || rr2.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for DNS rebinding on git HTTP, got %d", rr2.Code)
	}
}
