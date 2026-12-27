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
	if q.Get("X-Amz-Algorithm") == "AWS4-HMAC-SHA256" && q.Get("X-Amz-Credential") != "" && q.Get("X-Amz-Signature") != "" {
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

var sigV4Now = time.Now

// VerifySigV4 verifies incoming AWS SigV4 signatures (header and presigned query variants)
// and enforces X-Amz-Security-Token equality for temporary ASIA credentials.
func VerifySigV4(r *http.Request, body []byte, caller *sts.CallerIdentity) error {
	if caller == nil {
		return errors.New("missing caller identity")
	}
	q := r.URL.Query()
	isPresigned := q.Get("X-Amz-Algorithm") == "AWS4-HMAC-SHA256" && q.Get("X-Amz-Credential") != "" && q.Get("X-Amz-Signature") != ""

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
		signedAt, err := time.Parse("20060102T150405Z", amzDate)
		if err != nil {
			return errors.New("invalid X-Amz-Date")
		}
		es := q.Get("X-Amz-Expires")
		if es == "" {
			return errors.New("missing X-Amz-Expires")
		}
		expSec, e := strconv.Atoi(es)
		if e != nil || expSec < 1 || expSec > 604800 {
			return errors.New("invalid X-Amz-Expires")
		}
		now := sigV4Now().UTC()
		const skew = 5 * time.Minute
		if signedAt.After(now.Add(skew)) {
			return errors.New("X-Amz-Date is in the future")
		}
		if now.After(signedAt.Add(time.Duration(expSec)*time.Second + 60*time.Second)) {
			return errors.New("Request has expired")
		}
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
		rawAmzDateHeader := r.Header.Get("X-Amz-Date")
		amzDate = rawAmzDateHeader
		if amzDate == "" {
			amzDate = r.Header.Get("Date")
		}
		if rawAmzDateHeader != "" {
			signedAt, err := time.Parse("20060102T150405Z", rawAmzDateHeader)
			if err != nil {
				return errors.New("invalid X-Amz-Date")
			}
			now := sigV4Now().UTC()
			const replayWindow = 15 * time.Minute
			if signedAt.Before(now.Add(-replayWindow)) || signedAt.After(now.Add(replayWindow)) {
				return errors.New("RequestTimeTooSkewed: X-Amz-Date is outside the 15-minute window")
			}
		}
		payloadHash = r.Header.Get("X-Amz-Content-Sha256")
		if payloadHash == "" {
			sum := sha256.Sum256(body)
			payloadHash = hex.EncodeToString(sum[:])
		} else if payloadHash != "UNSIGNED-PAYLOAD" && !strings.HasPrefix(payloadHash, "STREAMING-") {
			sum := sha256.Sum256(body)
			if !hmac.Equal([]byte(strings.ToLower(payloadHash)), []byte(hex.EncodeToString(sum[:]))) {
				return errors.New("The request signature we calculated does not match the signature you provided.")
			}
		}
		queryForCanon = q
	}

	parts := strings.Split(cred, "/")
	if len(parts) < 5 || signedHeadersStr == "" || providedSig == "" || len(amzDate) < 8 {
		return errors.New("incomplete SigV4 authorization parameters")
	}
	dateStamp, region, service := parts[1], parts[2], parts[3]

	signedHeaders := strings.Split(signedHeadersStr, ";")
	hasHostHeader := false
	hasAmzDateSigned := false
	var canonHeaders strings.Builder
	for _, h := range signedHeaders {
		lh := strings.ToLower(strings.TrimSpace(h))
		if lh == "host" {
			hasHostHeader = true
		}
		if lh == "x-amz-date" {
			hasAmzDateSigned = true
		}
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
	if !isPresigned {
		if !hasHostHeader {
			return errors.New("SignedHeaders must include host")
		}
		if r.Header.Get("X-Amz-Date") != "" && !hasAmzDateSigned {
			return errors.New("SignedHeaders must include x-amz-date")
		}
	}

	canonURI := r.URL.EscapedPath()
	if canonURI == "" {
		canonURI = "/"
	}
	calcSig := func(uri string) string {
		canonReq := strings.Join([]string{
			r.Method,
			uri,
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
		return hex.EncodeToString(hmacSHA256(kSigning, stringToSign))
	}

	gotSig := strings.ToLower(providedSig)
	if hmac.Equal([]byte(gotSig), []byte(calcSig(canonURI))) {
		return nil
	}
	// Non-S3 SigV4 clients (incl. botocore / AWS CLI v2) double-URI-encode each path segment
	// when building CanonicalURI (e.g., %3A -> %253A, %2F -> %252F in EKS access-entry ARNs).
	if service != "s3" {
		doubleURI := doubleEncodePath(canonURI)
		if doubleURI != canonURI && hmac.Equal([]byte(gotSig), []byte(calcSig(doubleURI))) {
			return nil
		}
	}
	return errors.New("The request signature we calculated does not match the signature you provided.")
}

func doubleEncodePath(escapedPath string) string {
	segs := strings.Split(escapedPath, "/")
	for i, s := range segs {
		segs[i] = awsURLEscape(s)
	}
	return strings.Join(segs, "/")
}

const emptySHA256Hex = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

// VerifyPresignedSTSURL validates an `aws eks get-token` presigned STS GetCallerIdentity URL
// including cluster-bound x-k8s-aws-id header signing, expiration, and ASIA session token match.
func VerifyPresignedSTSURL(rawURL, clusterName string, caller *sts.CallerIdentity, now time.Time) error {
	if caller == nil {
		return errors.New("missing caller identity")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid presigned STS URL: %w", err)
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return errors.New("unsupported presigned STS scheme")
	}
	q := u.Query()
	if q.Get("Action") != "GetCallerIdentity" {
		return errors.New("presigned URL action must be GetCallerIdentity")
	}
	if q.Get("X-Amz-Algorithm") != "AWS4-HMAC-SHA256" {
		return errors.New("unsupported X-Amz-Algorithm")
	}
	if strings.HasPrefix(caller.AccessKeyID, "ASIA") {
		tok := q.Get("X-Amz-Security-Token")
		if tok == "" || !hmac.Equal([]byte(tok), []byte(caller.SessionToken)) {
			return errors.New("invalid or missing X-Amz-Security-Token")
		}
	}
	cred := q.Get("X-Amz-Credential")
	parts := strings.Split(cred, "/")
	if len(parts) < 5 {
		return errors.New("invalid X-Amz-Credential")
	}
	if parts[0] != caller.AccessKeyID {
		return errors.New("access key mismatch")
	}
	dateStamp, region, service := parts[1], parts[2], parts[3]
	if service != "sts" {
		return errors.New("presigned URL service must be sts")
	}
	amzDate := q.Get("X-Amz-Date")
	signedAt, err := time.Parse("20060102T150405Z", amzDate)
	if err != nil {
		return errors.New("invalid X-Amz-Date")
	}
	expiresSec := 60
	if expStr := q.Get("X-Amz-Expires"); expStr != "" {
		if n, err := strconv.Atoi(expStr); err == nil && n > 0 && n <= 900 {
			expiresSec = n
		}
	}
	const skew = 60 * time.Second
	if now.After(signedAt.Add(time.Duration(expiresSec)*time.Second+skew)) || now.Before(signedAt.Add(-skew)) {
		return errors.New("presigned EKS token expired or not yet valid")
	}

	signedHeadersStr := strings.ToLower(strings.TrimSpace(q.Get("X-Amz-SignedHeaders")))
	providedSig := q.Get("X-Amz-Signature")
	if signedHeadersStr == "" || providedSig == "" {
		return errors.New("incomplete presigned SigV4 parameters")
	}
	hasClusterHeader := false
	var canonHeaders strings.Builder
	for _, h := range strings.Split(signedHeadersStr, ";") {
		lh := strings.ToLower(strings.TrimSpace(h))
		switch lh {
		case "host":
			fmt.Fprintf(&canonHeaders, "host:%s\n", u.Host)
		case "x-k8s-aws-id":
			hasClusterHeader = true
			fmt.Fprintf(&canonHeaders, "x-k8s-aws-id:%s\n", clusterName)
		default:
			return fmt.Errorf("unsupported signed header in EKS token: %s", lh)
		}
	}
	if !hasClusterHeader {
		return errors.New("missing x-k8s-aws-id in signed headers")
	}

	queryForCanon := url.Values{}
	for k, vs := range q {
		if k == "X-Amz-Signature" {
			continue
		}
		queryForCanon[k] = vs
	}
	canonURI := u.EscapedPath()
	if canonURI == "" {
		canonURI = "/"
	}
	canonReq := strings.Join([]string{
		http.MethodGet,
		canonURI,
		canonicalQuery(queryForCanon),
		canonHeaders.String(),
		signedHeadersStr,
		emptySHA256Hex,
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
		return errors.New("presigned EKS token signature mismatch")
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

// PresignRequestV4 builds an AWS SigV4 query-string presigned URL (default payload UNSIGNED-PAYLOAD).
func PresignRequestV4(rawURL, method, accessKey, secretKey, sessionToken, region, service string, expiresSeconds int, now time.Time) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	if expiresSeconds < 1 {
		expiresSeconds = 3600
	}
	if expiresSeconds > 604800 {
		expiresSeconds = 604800
	}
	amzDate := now.UTC().Format("20060102T150405Z")
	dateStamp := now.UTC().Format("20060102")
	scope := fmt.Sprintf("%s/%s/%s/aws4_request", dateStamp, region, service)

	q := u.Query()
	q.Set("X-Amz-Algorithm", "AWS4-HMAC-SHA256")
	q.Set("X-Amz-Credential", accessKey+"/"+scope)
	q.Set("X-Amz-Date", amzDate)
	q.Set("X-Amz-Expires", strconv.Itoa(expiresSeconds))
	q.Set("X-Amz-SignedHeaders", "host")
	if strings.HasPrefix(accessKey, "ASIA") {
		if sessionToken == "" {
			return "", errors.New("sessionToken is required for temporary ASIA credentials")
		}
		q.Set("X-Amz-Security-Token", sessionToken)
	}

	canonURI := u.EscapedPath()
	if canonURI == "" {
		canonURI = "/"
	}
	canonReq := strings.Join([]string{
		strings.ToUpper(method),
		canonURI,
		canonicalQuery(q),
		"host:" + u.Host + "\n",
		"host",
		"UNSIGNED-PAYLOAD",
	}, "\n")
	crSum := sha256.Sum256([]byte(canonReq))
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
	q.Set("X-Amz-Signature", sig)
	u.RawQuery = canonicalQuery(q)
	return u.String(), nil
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
