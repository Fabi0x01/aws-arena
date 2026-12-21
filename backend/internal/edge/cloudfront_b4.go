package edge

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func checkCFMethodAllowed(behavior CFCacheBehavior, method string) bool {
	if len(behavior.AllowedMethods) == 0 {
		return true
	}
	for _, m := range behavior.AllowedMethods {
		if strings.EqualFold(m, method) {
			return true
		}
	}
	return false
}

func checkCFHTTPSOnly(behavior CFCacheBehavior, r *http.Request) bool {
	if !strings.EqualFold(behavior.ViewerProtocolPolicy, "https-only") {
		return true
	}
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// ValidateCFSignedRequest enforces CloudFront Signed URL query parameters or Signed Cookies.
func ValidateCFSignedRequest(r *http.Request, now time.Time) bool {
	q := r.URL.Query()
	expStr := q.Get("Expires")
	sig := q.Get("Signature")
	kp := q.Get("Key-Pair-Id")
	if expStr == "" || sig == "" || kp == "" {
		if c, err := r.Cookie("CloudFront-Expires"); err == nil {
			expStr = c.Value
		}
		if c, err := r.Cookie("CloudFront-Signature"); err == nil {
			sig = c.Value
		}
		if c, err := r.Cookie("CloudFront-Key-Pair-Id"); err == nil {
			kp = c.Value
		}
	}
	if expStr == "" || sig == "" || kp == "" {
		return false
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil {
		return false
	}
	return exp > now.Unix()
}

func shouldFailoverStatus(group CFOriginGroup, status int) bool {
	codes := group.FailoverStatusCodes
	if len(codes) == 0 {
		codes = []int{500, 502, 503, 504}
	}
	for _, c := range codes {
		if c == status {
			return true
		}
	}
	return false
}

func gzipIfRequested(behavior CFCacheBehavior, r *http.Request, body []byte) ([]byte, bool) {
	if !behavior.Compress || r == nil || !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		return body, false
	}
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write(body); err != nil {
		return body, false
	}
	if err := gw.Close(); err != nil {
		return body, false
	}
	return buf.Bytes(), true
}
