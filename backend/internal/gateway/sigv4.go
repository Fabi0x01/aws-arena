package gateway

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// ParseSigV4 extracts AccessKeyID, region, service, payload hash, and presigned flag
// from Authorization header (SigV4) or query-string presigned URLs (incl. AWS CLI v2 variants).
func ParseSigV4(r *http.Request) (accessKey, region, service, payloadHash string, presigned bool, err error) {
	q := r.URL.Query()
	if q.Get("X-Amz-Algorithm") == "AWS4-HMAC-SHA256" && q.Get("X-Amz-Credential") != "" {
		cred := q.Get("X-Amz-Credential")
		if unesc, e := url.QueryUnescape(cred); e == nil {
			cred = unesc
		}
		parts := strings.Split(cred, "/")
		if len(parts) < 5 {
			return "", "", "", "", true, errors.New("invalid X-Amz-Credential format")
		}
		return parts[0], parts[2], parts[3], "UNSIGNED-PAYLOAD", true, nil
	}

	auth := r.Header.Get("Authorization")
	if auth == "" {
		return "", "", "", "", false, errors.New("missing SigV4 Authorization header")
	}
	if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 ") {
		return "", "", "", "", false, errors.New("unsupported Authorization scheme")
	}
	rest := strings.TrimPrefix(auth, "AWS4-HMAC-SHA256 ")
	var cred string
	for _, field := range strings.Split(rest, ",") {
		f := strings.TrimSpace(field)
		if strings.HasPrefix(f, "Credential=") {
			cred = strings.TrimPrefix(f, "Credential=")
			break
		}
	}
	parts := strings.Split(cred, "/")
	if len(parts) < 5 {
		return "", "", "", "", false, errors.New("invalid SigV4 Credential scope")
	}
	payloadHash = r.Header.Get("X-Amz-Content-Sha256")
	if payloadHash == "" {
		payloadHash = "UNSIGNED-PAYLOAD"
	}
	return parts[0], parts[2], parts[3], payloadHash, false, nil
}

// SignRequestV4 signs req using AWS SigV4 (SHA256 + HMAC-SHA256) with the provided credentials.
func SignRequestV4(req *http.Request, body []byte, accessKey, secretKey, region, service string, now time.Time) {
	amzDate := now.UTC().Format("20060102T150405Z")
	dateStamp := now.UTC().Format("20060102")
	sum := sha256.Sum256(body)
	payloadHash := hex.EncodeToString(sum[:])

	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	req.Header.Del("Authorization")

	host := req.Host
	if host == "" {
		host = req.URL.Host
	}
	req.Host = host

	headersToSign := map[string]string{
		"host":                 host,
		"x-amz-content-sha256": payloadHash,
		"x-amz-date":           amzDate,
	}
	if ct := req.Header.Get("Content-Type"); ct != "" {
		headersToSign["content-type"] = ct
	}
	if tgt := req.Header.Get("X-Amz-Target"); tgt != "" {
		headersToSign["x-amz-target"] = tgt
	}

	keys := make([]string, 0, len(headersToSign))
	for k := range headersToSign {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var canonHeaders strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&canonHeaders, "%s:%s\n", k, strings.TrimSpace(headersToSign[k]))
	}
	signedHeaders := strings.Join(keys, ";")

	canonURI := req.URL.EscapedPath()
	if canonURI == "" {
		canonURI = "/"
	}
	canonQuery := canonicalQuery(req.URL.Query())
	canonReq := strings.Join([]string{
		req.Method,
		canonURI,
		canonQuery,
		canonHeaders.String(),
		signedHeaders,
		payloadHash,
	}, "\n")

	crSum := sha256.Sum256([]byte(canonReq))
	scope := fmt.Sprintf("%s/%s/%s/aws4_request", dateStamp, region, service)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		hex.EncodeToString(crSum[:]),
	}, "\n")

	kDate := hmacSHA256([]byte("AWS4"+secretKey), dateStamp)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, service)
	kSigning := hmacSHA256(kService, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))

	req.Header.Set("Authorization", fmt.Sprintf(
		"AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		accessKey, scope, signedHeaders, sig,
	))
}

func hmacSHA256(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

func canonicalQuery(vals url.Values) string {
	if len(vals) == 0 {
		return ""
	}
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		vs := append([]string(nil), vals[k]...)
		sort.Strings(vs)
		for _, v := range vs {
			parts = append(parts, awsURLEscape(k)+"="+awsURLEscape(v))
		}
	}
	return strings.Join(parts, "&")
}

func awsURLEscape(s string) string {
	e := url.QueryEscape(s)
	return strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(e, "+", "%20"), "*", "%2A"), "%7E", "~")
}
