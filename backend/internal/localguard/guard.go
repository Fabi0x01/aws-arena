package localguard

import (
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
)

func hostOnly(rawHost string) string {
	h := strings.TrimSpace(rawHost)
	if h == "" {
		return ""
	}
	if parsed, _, err := net.SplitHostPort(h); err == nil {
		h = parsed
	} else {
		// Handle unbracketed IPv6 without port or bare bracketed IPv6.
		h = strings.TrimPrefix(strings.TrimSuffix(h, "]"), "[")
	}
	return strings.ToLower(strings.TrimSuffix(h, "."))
}

func isLoopbackHost(h string) bool {
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func isConsoleHost(h string) bool {
	return isLoopbackHost(h) || (strings.HasSuffix(h, ".console.localhost") && len(h) > len(".console.localhost"))
}

func isGitAllowedHost(h string) bool {
	return isLoopbackHost(h) || h == "aws-arena-core"
}

func isMutating(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func writeGuardErr(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"error":"` + msg + `"}`))
}

func checkOriginAndFetchSite(w http.ResponseWriter, r *http.Request, allowHost func(string) bool) bool {
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if strings.EqualFold(origin, "null") {
			writeGuardErr(w, http.StatusForbidden, "origin_rejected")
			return false
		}
		u, err := url.Parse(origin)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !strings.EqualFold(u.Host, r.Host) || !allowHost(hostOnly(u.Host)) {
			writeGuardErr(w, http.StatusForbidden, "origin_mismatch")
			return false
		}
	}
	if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs != "" {
		if sfs == "cross-site" {
			writeGuardErr(w, http.StatusForbidden, "cross_site_rejected")
			return false
		}
		if isMutating(r.Method) && sfs != "same-origin" && sfs != "none" {
			writeGuardErr(w, http.StatusForbidden, "cross_site_rejected")
			return false
		}
	}
	return true
}

func checkJSONContentType(w http.ResponseWriter, r *http.Request) bool {
	switch r.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch:
	default:
		return true
	}
	ct := strings.TrimSpace(r.Header.Get("Content-Type"))
	if r.ContentLength <= 0 && ct == "" {
		return true
	}
	if ct == "" {
		writeGuardErr(w, http.StatusUnsupportedMediaType, "json_content_type_required")
		return false
	}
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil || !strings.EqualFold(mediaType, "application/json") {
		writeGuardErr(w, http.StatusUnsupportedMediaType, "json_content_type_required")
		return false
	}
	return true
}

// CheckPortalAPI blocks DNS rebinding, cross-origin browser requests, and non-JSON mutating payloads on /api/arena/*.
func CheckPortalAPI(w http.ResponseWriter, r *http.Request) bool {
	if !isLoopbackHost(hostOnly(r.Host)) {
		writeGuardErr(w, http.StatusForbidden, "invalid_host")
		return false
	}
	if !checkOriginAndFetchSite(w, r, isLoopbackHost) {
		return false
	}
	if !checkJSONContentType(w, r) {
		return false
	}
	return true
}

// CheckConsoleBFF blocks DNS rebinding and cross-origin browser requests on /api/console/*.
func CheckConsoleBFF(w http.ResponseWriter, r *http.Request) bool {
	if !isConsoleHost(hostOnly(r.Host)) {
		writeGuardErr(w, http.StatusForbidden, "invalid_host")
		return false
	}
	if !checkOriginAndFetchSite(w, r, isConsoleHost) {
		return false
	}
	return true
}

// CheckGitHTTP restricts CodeCommit Git Smart HTTP to local/internal hosts and rejects browser cross-origin requests.
func CheckGitHTTP(w http.ResponseWriter, r *http.Request) bool {
	if !isGitAllowedHost(hostOnly(r.Host)) {
		writeGuardErr(w, http.StatusForbidden, "invalid_host")
		return false
	}
	if strings.TrimSpace(r.Header.Get("Origin")) != "" {
		writeGuardErr(w, http.StatusForbidden, "browser_origin_rejected")
		return false
	}
	if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs == "cross-site" {
		writeGuardErr(w, http.StatusForbidden, "cross_site_rejected")
		return false
	}
	return true
}
