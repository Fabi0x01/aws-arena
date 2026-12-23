package edge

import (
	"bytes"
	"compress/gzip"
	"crypto"
	"crypto/rsa"
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/dop251/goja"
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

// ValidateCFSignedRequestWithKey verifies CloudFront URL-safe base64 RSA-SHA1 canned policy
// signatures against pubKey when provided, in addition to expiration checks.
func ValidateCFSignedRequestWithKey(r *http.Request, now time.Time, pubKey *rsa.PublicKey) bool {
	if !ValidateCFSignedRequest(r, now) {
		return false
	}
	if pubKey == nil {
		return true
	}
	q := r.URL.Query()
	expStr := q.Get("Expires")
	sigStr := q.Get("Signature")
	if expStr == "" || sigStr == "" {
		if c, err := r.Cookie("CloudFront-Expires"); err == nil {
			expStr = c.Value
		}
		if c, err := r.Cookie("CloudFront-Signature"); err == nil {
			sigStr = c.Value
		}
	}
	// CloudFront URL-safe base64 replaces '+', '=', '/' with '-', '_', '~'.
	normSig := strings.NewReplacer("-", "+", "_", "=", "~", "/").Replace(sigStr)
	sigBytes, err := base64.StdEncoding.DecodeString(normSig)
	if err != nil {
		return false
	}
	baseURL := fmt.Sprintf("https://%s%s", r.Host, r.URL.Path)
	cannedPolicy := fmt.Sprintf(`{"Statement":[{"Resource":"%s","Condition":{"DateLessThan":{"AWS:EpochTime":%s}}}]}`, baseURL, expStr)
	sum := sha1.Sum([]byte(cannedPolicy))
	return rsa.VerifyPKCS1v15(pubKey, crypto.SHA1, sum[:], sigBytes) == nil
}

// EvalCloudFrontFunction executes a CloudFront Function JS snippet (exporting handler(event))
// inside goja with a 500ms timeout and returns the mutated event or response map.
func EvalCloudFrontFunction(code string, event map[string]any) (map[string]any, error) {
	vm := goja.New()
	timer := time.AfterFunc(500*time.Millisecond, func() {
		vm.Interrupt("cloudfront function timeout")
	})
	defer timer.Stop()
	if _, err := vm.RunString(code); err != nil {
		return nil, err
	}
	fn, ok := goja.AssertFunction(vm.Get("handler"))
	if !ok {
		return nil, fmt.Errorf("cloudfront function must define handler(event)")
	}
	res, err := fn(goja.Undefined(), vm.ToValue(event))
	if err != nil {
		return nil, err
	}
	out, ok := res.Export().(map[string]any)
	if !ok {
		return event, nil
	}
	return out, nil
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
