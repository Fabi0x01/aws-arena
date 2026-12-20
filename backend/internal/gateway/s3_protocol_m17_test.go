package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
)

func TestS3VirtualHostedStyleSigV4AndPathStyleProxy(t *testing.T) {
	gw, _, sess, caller, _, _ := setupTestGateway(t)

	var gotPath, gotQuery string
	attachMockEmulatorTLS(t, gw, sess, caller.AccountID, "us-east-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.EscapedPath()
		gotQuery = r.URL.RawQuery
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("vh-ok"))
	}))

	req := httptest.NewRequest(http.MethodGet, "http://my-bucket.s3.us-east-1.localhost:4566/dir/obj.txt?versionId=abc", nil)
	SignRequestV4(req, nil, caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "s3", time.Now().UTC())

	parsed, err := ClassifyRequest(req, nil)
	if err != nil {
		t.Fatalf("ClassifyRequest: %v", err)
	}
	if parsed.Bucket != "my-bucket" || parsed.ObjectKey != "dir/obj.txt" || parsed.Operation != "GetObject" {
		t.Fatalf("unexpected parsed: %+v", parsed)
	}
	if len(parsed.ResourceARNs) != 1 || parsed.ResourceARNs[0] != "arn:aws:s3:::my-bucket/dir/obj.txt" {
		t.Fatalf("ResourceARNs = %v", parsed.ResourceARNs)
	}

	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "vh-ok" {
		t.Fatalf("expected 200 vh-ok, got %d: %s", rec.Code, rec.Body.String())
	}
	if gotPath != "/my-bucket/dir/obj.txt" || gotQuery != "versionId=abc" {
		t.Fatalf("emulator got path=%q query=%q, want /my-bucket/dir/obj.txt versionId=abc", gotPath, gotQuery)
	}

	// Dotted bucket name and .s3.localhost / .s3.amazonaws.com variants.
	cases := []struct {
		host       string
		wantBucket string
		wantOK     bool
	}{
		{"my-bucket.s3.amazonaws.com", "my-bucket", true},
		{"my-bucket.s3.us-east-1.amazonaws.com", "my-bucket", true},
		{"my-bucket.s3.localhost:4566", "my-bucket", true},
		{"my-bucket.s3.eu-west-1.localhost:4567", "my-bucket", true},
		{"my.dotted.s3.bucket.s3.us-east-1.amazonaws.com", "my.dotted.s3.bucket", true},
		{"s3.us-east-1.localhost:4566", "", false},
		{"127.0.0.1:4566", "", false},
		{"localhost:4566", "", false},
	}
	for _, tc := range cases {
		b, ok := extractS3VirtualHostBucket(tc.host)
		if ok != tc.wantOK || b != tc.wantBucket {
			t.Errorf("extractS3VirtualHostBucket(%q) = (%q, %v), want (%q, %v)", tc.host, b, ok, tc.wantBucket, tc.wantOK)
		}
	}
}

func TestS3DeleteObjectsClassificationAndPerKeyIAMDeny(t *testing.T) {
	gw, _, sess, caller, iamStore, eval := setupTestGateway(t)

	delXML := `<?xml version="1.0" encoding="UTF-8"?>
<Delete xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
  <Object><Key>public.txt</Key></Object>
  <Object><Key>secret.txt</Key></Object>
</Delete>`

	req := httptest.NewRequest(http.MethodPost, "/my-bucket?delete", strings.NewReader(delXML))
	SignRequestV4(req, []byte(delXML), caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "s3", time.Now().UTC())

	parsed, err := ClassifyRequest(req, []byte(delXML))
	if err != nil {
		t.Fatalf("ClassifyRequest: %v", err)
	}
	if parsed.Operation != "DeleteObjects" || parsed.Action != "s3:DeleteObject" {
		t.Fatalf("unexpected op/action: %s / %s", parsed.Operation, parsed.Action)
	}
	if len(parsed.ResourceARNs) != 2 ||
		parsed.ResourceARNs[0] != "arn:aws:s3:::my-bucket/public.txt" ||
		parsed.ResourceARNs[1] != "arn:aws:s3:::my-bucket/secret.txt" {
		t.Fatalf("unexpected ResourceARNs: %v", parsed.ResourceARNs)
	}

	// Explicit deny on one key must reject the whole DeleteObjects request.
	_ = iamStore.PutInlinePolicy(context.Background(), sess.ID, caller.PrincipalARN, "DenySecret", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:   "Deny",
			Action:   iam.StringOrSlice{"s3:DeleteObject"},
			Resource: iam.StringOrSlice{"arn:aws:s3:::my-bucket/secret.txt"},
		}},
	})
	eval.Invalidate(sess.ID)

	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "AccessDenied") {
		t.Fatalf("expected 403 AccessDenied, got %d: %s", rec.Code, rec.Body.String())
	}

	// Malformed non-empty DeleteObjects XML must fail closed with 400 MalformedXML.
	badReq := httptest.NewRequest(http.MethodPost, "/my-bucket?delete", strings.NewReader("<not-xml"))
	SignRequestV4(badReq, []byte("<not-xml"), caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "s3", time.Now().UTC())
	if _, err := ClassifyRequest(badReq, []byte("<not-xml")); err == nil {
		t.Fatal("expected ClassifyRequest to reject malformed DeleteObjects XML")
	}
	badRec := httptest.NewRecorder()
	gw.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest || !strings.Contains(badRec.Body.String(), "<Code>MalformedXML</Code>") {
		t.Fatalf("expected 400 MalformedXML for malformed DeleteObjects XML, got %d: %s", badRec.Code, badRec.Body.String())
	}

	// Empty DeleteObjects body falls back to arn:aws:s3:::<bucket>/*.
	emptyReq := httptest.NewRequest(http.MethodPost, "/my-bucket?delete", nil)
	SignRequestV4(emptyReq, nil, caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "s3", time.Now().UTC())
	ep, err := ClassifyRequest(emptyReq, nil)
	if err != nil {
		t.Fatalf("ClassifyRequest empty delete: %v", err)
	}
	if ep.Operation != "DeleteObjects" || len(ep.ResourceARNs) != 1 || ep.ResourceARNs[0] != "arn:aws:s3:::my-bucket/*" {
		t.Fatalf("unexpected empty fallback parsed: %+v", ep)
	}

	// More than 1000 keys must be rejected with 400 MalformedXML.
	var sb strings.Builder
	sb.WriteString(`<Delete>`)
	for i := 0; i < 1001; i++ {
		sb.WriteString(`<Object><Key>k</Key></Object>`)
	}
	sb.WriteString(`</Delete>`)
	tooManyXML := sb.String()
	overReq := httptest.NewRequest(http.MethodPost, "/my-bucket?delete", strings.NewReader(tooManyXML))
	SignRequestV4(overReq, []byte(tooManyXML), caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "s3", time.Now().UTC())
	overRec := httptest.NewRecorder()
	gw.ServeHTTP(overRec, overReq)
	if overRec.Code != http.StatusBadRequest || !strings.Contains(overRec.Body.String(), "<Code>MalformedXML</Code>") {
		t.Fatalf("expected 400 MalformedXML for >1000 keys, got %d: %s", overRec.Code, overRec.Body.String())
	}
}

func TestS3NotificationClassification(t *testing.T) {
	_, _, _, caller, _, _ := setupTestGateway(t)

	putReq := httptest.NewRequest(http.MethodPut, "/events-bucket?notification", strings.NewReader(`<NotificationConfiguration/>`))
	SignRequestV4(putReq, []byte(`<NotificationConfiguration/>`), caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "s3", time.Now().UTC())
	pp, err := ClassifyRequest(putReq, []byte(`<NotificationConfiguration/>`))
	if err != nil || pp.Operation != "PutBucketNotificationConfiguration" || pp.Action != "s3:PutBucketNotification" {
		t.Fatalf("PUT notification: %+v err=%v", pp, err)
	}

	getReq := httptest.NewRequest(http.MethodGet, "/events-bucket?notification", nil)
	SignRequestV4(getReq, nil, caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "s3", time.Now().UTC())
	gp, err := ClassifyRequest(getReq, nil)
	if err != nil || gp.Operation != "GetBucketNotificationConfiguration" || gp.Action != "s3:GetBucketNotification" {
		t.Fatalf("GET notification: %+v err=%v", gp, err)
	}
}

func TestS3PresignedURLTightensParseAndStripsAuthParams(t *testing.T) {
	gw, _, sess, caller, _, _ := setupTestGateway(t)

	// ParseSigV4 must reject query URL lacking X-Amz-Signature.
	incompleteReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:4566/my-bucket/file.txt?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=AKIA/20260101/us-east-1/s3/aws4_request", nil)
	if _, _, _, _, _, err := ParseSigV4(incompleteReq); err == nil {
		t.Fatal("expected ParseSigV4 to reject presigned URL without X-Amz-Signature")
	}

	var gotQuery url.Values
	var gotAuth string
	attachMockEmulatorTLS(t, gw, sess, caller.AccountID, "us-east-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("presigned-ok"))
	}))

	rawURL, err := PresignRequestV4(
		"http://127.0.0.1:4566/my-bucket/file.txt?response-content-type=text/plain",
		http.MethodGet,
		caller.AccessKeyID,
		caller.SecretAccessKey,
		caller.SessionToken,
		"us-east-1",
		"s3",
		300,
		time.Now().UTC(),
	)
	if err != nil {
		t.Fatalf("PresignRequestV4: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, rawURL, nil)
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "presigned-ok" {
		t.Fatalf("expected 200 presigned-ok, got %d: %s", rec.Code, rec.Body.String())
	}

	for _, stripped := range []string{
		"X-Amz-Algorithm", "X-Amz-Credential", "X-Amz-Date",
		"X-Amz-Expires", "X-Amz-SignedHeaders", "X-Amz-Signature", "X-Amz-Security-Token",
	} {
		if gotQuery.Has(stripped) {
			t.Fatalf("expected %s to be stripped before forwarding to emulator, got query=%v", stripped, gotQuery)
		}
	}
	if got := gotQuery.Get("response-content-type"); got != "text/plain" {
		t.Fatalf("expected response-content-type=text/plain preserved, got %q", got)
	}
	if !strings.HasPrefix(gotAuth, "AWS4-HMAC-SHA256 ") {
		t.Fatalf("expected re-signed Authorization header on emulator request, got %q", gotAuth)
	}
}
