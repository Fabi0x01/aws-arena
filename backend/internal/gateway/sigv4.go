package gateway

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

// DecodeAWSChunked strips AWS SigV4/unsigned chunked framing and trailing checksums from body.
// If body is not valid aws-chunked framing, it returns body unchanged.
func DecodeAWSChunked(body []byte) []byte {
	var out bytes.Buffer
	rest := body
	sawZero := false
	for len(rest) > 0 {
		idx := bytes.Index(rest, []byte("\r\n"))
		if idx < 0 {
			return body
		}
		header := string(rest[:idx])
		if semi := strings.IndexByte(header, ';'); semi >= 0 {
			header = header[:semi]
		}
		size, err := strconv.ParseInt(strings.TrimSpace(header), 16, 64)
		if err != nil || size < 0 {
			return body
		}
		rest = rest[idx+2:]
		if size == 0 {
			sawZero = true
			break
		}
		if int64(len(rest)) < size+2 {
			return body
		}
		out.Write(rest[:size])
		rest = rest[size+2:]
	}
	if !sawZero {
		return body
	}
	return out.Bytes()
}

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

// VerifySigV4 verifies incoming AWS SigV4 signatures (header and presigned query variants)
// and enforces X-Amz-Security-Token equality for temporary ASIA credentials.
func VerifySigV4(r *http.Request, body []byte, caller *sts.CallerIdentity) error {
	if caller == nil {
		return errors.New("missing caller identity")
	}
	q := r.URL.Query()
	isPresigned := q.Get("X-Amz-Algorithm") == "AWS4-HMAC-SHA256" && q.Get("X-Amz-Credential") != ""

	if strings.HasPrefix(caller.AccessKeyID, "ASIA") {
		tok := r.Header.Get("X-Amz-Security-Token")
		if isPresigned && tok == "" {
			tok = q.Get("X-Amz-Security-Token")
		}
		if tok == "" || !hmac.Equal([]byte(tok), []byte(caller.SessionToken)) {
			return errors.New("invalid or missing X-Amz-Security-Token")
		}
	}

	var cred, signedHeadersStr, providedSig, amzDate, payloadHash string
	var queryForCanon url.Values
	if isPresigned {
		cred = q.Get("X-Amz-Credential")
		signedHeadersStr = q.Get("X-Amz-SignedHeaders")
		providedSig = q.Get("X-Amz-Signature")
		amzDate = q.Get("X-Amz-Date")
		payloadHash = "UNSIGNED-PAYLOAD"
		queryForCanon = url.Values{}
		for k, vs := range q {
			if k == "X-Amz-Signature" {
				continue
			}
			queryForCanon[k] = vs
		}
	} else {
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 ") {
			return errors.New("unsupported Authorization scheme")
		}
		for _, field := range strings.Split(strings.TrimPrefix(auth, "AWS4-HMAC-SHA256 "), ",") {
			f := strings.TrimSpace(field)
			switch {
			case strings.HasPrefix(f, "Credential="):
				cred = strings.TrimPrefix(f, "Credential=")
			case strings.HasPrefix(f, "SignedHeaders="):
				signedHeadersStr = strings.TrimPrefix(f, "SignedHeaders=")
			case strings.HasPrefix(f, "Signature="):
				providedSig = strings.TrimPrefix(f, "Signature=")
			}
		}
		amzDate = r.Header.Get("X-Amz-Date")
		if amzDate == "" {
			amzDate = r.Header.Get("Date")
		}
		payloadHash = r.Header.Get("X-Amz-Content-Sha256")
		if payloadHash == "" {
			sum := sha256.Sum256(body)
			payloadHash = hex.EncodeToString(sum[:])
		}
		queryForCanon = q
	}

	parts := strings.Split(cred, "/")
	if len(parts) < 5 || signedHeadersStr == "" || providedSig == "" || len(amzDate) < 8 {
		return errors.New("incomplete SigV4 authorization parameters")
	}
	dateStamp, region, service := parts[1], parts[2], parts[3]

	signedHeaders := strings.Split(signedHeadersStr, ";")
	var canonHeaders strings.Builder
	for _, h := range signedHeaders {
		lh := strings.ToLower(strings.TrimSpace(h))
		var val string
		if lh == "host" {
			val = r.Host
			if val == "" {
				val = r.URL.Host
			}
		} else if lh == "content-length" && len(r.Header.Values(lh)) == 0 && r.ContentLength >= 0 {
			val = strconv.FormatInt(r.ContentLength, 10)
		} else {
			vals := r.Header.Values(lh)
			clean := make([]string, 0, len(vals))
			for _, v := range vals {
				clean = append(clean, strings.Join(strings.Fields(strings.TrimSpace(v)), " "))
			}
			val = strings.Join(clean, ",")
		}
		fmt.Fprintf(&canonHeaders, "%s:%s\n", lh, val)
	}

	canonURI := r.URL.EscapedPath()
	if canonURI == "" {
		canonURI = "/"
	}
	canonReq := strings.Join([]string{
		r.Method,
		canonURI,
		canonicalQuery(queryForCanon),
		canonHeaders.String(),
		strings.ToLower(signedHeadersStr),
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

	kDate := hmacSHA256([]byte("AWS4"+caller.SecretAccessKey), dateStamp)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, service)
	kSigning := hmacSHA256(kService, "aws4_request")
	expectedSig := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))
	if !hmac.Equal([]byte(strings.ToLower(providedSig)), []byte(expectedSig)) {
		return errors.New("The request signature we calculated does not match the signature you provided.")
	}
	return nil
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
		"host": host,
	}
	for k, vals := range req.Header {
		lk := strings.ToLower(k)
		if strings.HasPrefix(lk, "x-amz-") || lk == "content-type" || lk == "content-md5" {
			clean := make([]string, 0, len(vals))
			for _, v := range vals {
				clean = append(clean, strings.Join(strings.Fields(strings.TrimSpace(v)), " "))
			}
			headersToSign[lk] = strings.Join(clean, ",")
		}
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
