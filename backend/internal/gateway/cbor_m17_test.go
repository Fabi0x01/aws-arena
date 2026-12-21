package gateway

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
	"github.com/fxamacker/cbor/v2"
)

func attachMockEmulatorTLS(t *testing.T, gw *Gateway, sess *arena.Session, accountID, region string, h http.Handler) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("load keypair: %v", err)
	}

	upstream := httptest.NewServer(h)
	t.Cleanup(upstream.Close)
	_ = certPEM
	_ = keyPEM
	_ = tlsCert
	_ = accountID
	_ = region

	gw.emu.SetBaseURL(sess.ID, upstream.URL)
}

func allowMonitoring(t *testing.T, sess *arena.Session, caller *sts.CallerIdentity, iamStore *iam.Store, eval *iam.Evaluator) {
	t.Helper()
	_ = iamStore.PutInlinePolicy(context.Background(), sess.ID, caller.PrincipalARN, "AllowCloudWatch", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"cloudwatch:*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sess.ID)
}

func TestSmithyRPCV2CBORGetMetricStatisticsRoundTrip(t *testing.T) {
	gw, _, sess, caller, iamStore, eval := setupTestGateway(t)
	allowMonitoring(t, sess, caller, iamStore, eval)

	var (
		gotMethod, gotPath, gotCT, gotSmithy, gotAuth string
		gotBody                                       []byte
	)
	em, err := cbor.EncOptions{Time: cbor.TimeUnix, TimeTag: cbor.EncTagRequired}.EncMode()
	if err != nil {
		t.Fatalf("EncMode: %v", err)
	}
	cborRespBytes, err := em.Marshal(map[string]any{
		"Label":                              "CPUUtilization",
		"AlarmArn":                           "arn:aws:cloudwatch:us-east-1:111111111111:alarm:high-cpu",
		"AlarmConfigurationUpdatedTimestamp": time.Date(2025, 1, 15, 12, 0, 0, 123000000, time.UTC),
		"Datapoints": []map[string]any{
			{"Timestamp": time.Unix(1700000060, 0).UTC(), "Average": 42.5, "Unit": "Percent"},
		},
	})
	if err != nil {
		t.Fatalf("marshal cbor resp: %v", err)
	}
	attachMockEmulatorTLS(t, gw, sess, caller.AccountID, "us-east-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.RequestURI()
		gotCT = r.Header.Get("Content-Type")
		gotSmithy = r.Header.Get("Smithy-Protocol")
		gotAuth = r.Header.Get("Authorization")
		gotBody, _ = io.ReadAll(r.Body)

		w.Header().Set("Content-Type", "application/cbor")
		w.Header().Set("Smithy-Protocol", "rpc-v2-cbor")
		_, _ = w.Write(cborRespBytes)
	}))

	reqPayload := map[string]any{
		"Namespace":  "AWS/EC2",
		"MetricName": "CPUUtilization",
		"StartTime":  cbor.Tag{Number: 1, Content: int64(1700000000)},
		"EndTime":    cbor.Tag{Number: 1, Content: float64(1700003600.123)},
		"Period":     60,
		"AccountId":  "111111111111",
	}
	cborReqBody, err := em.Marshal(reqPayload)
	if err != nil {
		t.Fatalf("cbor marshal: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/service/GraniteServiceVersion20100801/operation/GetMetricStatistics", bytes.NewReader(cborReqBody))
	req.Header.Set("Smithy-Protocol", "rpc-v2-cbor")
	req.Header.Set("Content-Type", "application/cbor")
	req.Header.Set("Accept", "application/cbor")
	SignRequestV4(req, cborReqBody, caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "monitoring", time.Now().UTC())

	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %q", rec.Code, rec.Body.String())
	}

	// Verify Floci received native Smithy RPC v2 CBOR passthrough signed with caller account ID.
	if gotMethod != http.MethodPost || gotPath != "/service/GraniteServiceVersion20100801/operation/GetMetricStatistics" {
		t.Fatalf("emulator got %s %s, want POST /service/GraniteServiceVersion20100801/operation/GetMetricStatistics", gotMethod, gotPath)
	}
	if gotCT != "application/cbor" {
		t.Fatalf("Content-Type = %q, want application/cbor", gotCT)
	}
	if gotSmithy != "rpc-v2-cbor" {
		t.Fatalf("Smithy-Protocol = %q, want rpc-v2-cbor", gotSmithy)
	}
	if !strings.Contains(gotAuth, "Credential=111111111111/") {
		t.Fatalf("expected Authorization signed with 111111111111, got %q", gotAuth)
	}
	if !bytes.Equal(gotBody, cborReqBody) {
		t.Fatalf("expected CBOR request payload passed through unchanged")
	}

	// Verify gateway returned native CBOR response intact.
	if ct := rec.Header().Get("Content-Type"); ct != "application/cbor" {
		t.Fatalf("resp Content-Type = %q, want application/cbor", ct)
	}
	if sp := rec.Header().Get("Smithy-Protocol"); sp != "rpc-v2-cbor" {
		t.Fatalf("resp Smithy-Protocol = %q, want rpc-v2-cbor", sp)
	}
	if !bytes.Equal(rec.Body.Bytes(), cborRespBytes) {
		t.Fatalf("expected CBOR response bytes passed through unchanged")
	}

	// Sanity-check CBOR JSON helpers remain functional.
	if _, err := marshalCBORPayloadAsJSON(cborReqBody); err != nil {
		t.Fatalf("marshalCBORPayloadAsJSON: %v", err)
	}
	if _, err := transcodeJSONToCBOR([]byte(`{"AlarmConfigurationUpdatedTimestamp":"2025-01-15T12:00:00.123Z"}`)); err != nil {
		t.Fatalf("transcodeJSONToCBOR: %v", err)
	}
}

func TestSmithyRPCV2CBORContentTypeOnlyDetection(t *testing.T) {
	gw, _, sess, caller, iamStore, eval := setupTestGateway(t)
	allowMonitoring(t, sess, caller, iamStore, eval)

	var gotPath string
	attachMockEmulatorTLS(t, gw, sess, caller.AccountID, "us-east-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		respBytes, _ := cbor.Marshal(map[string]any{"Metrics": []map[string]string{{"Namespace": "AWS/S3", "MetricName": "BucketSizeBytes"}}})
		w.Header().Set("Content-Type", "application/cbor")
		w.Header().Set("Smithy-Protocol", "rpc-v2-cbor")
		_, _ = w.Write(respBytes)
	}))

	body, _ := cbor.Marshal(map[string]any{"Namespace": "AWS/S3"})
	req := httptest.NewRequest(http.MethodPost, "/service/GraniteServiceVersion20100801/operation/ListMetrics", bytes.NewReader(body))
	// Omit Smithy-Protocol header to verify Content-Type + path detection.
	req.Header.Set("Content-Type", "application/cbor")
	SignRequestV4(req, body, caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "monitoring", time.Now().UTC())

	parsed, err := ClassifyRequest(req, body)
	if err != nil {
		t.Fatalf("ClassifyRequest: %v", err)
	}
	if parsed.Protocol != "smithy-rpc-v2-cbor" || parsed.Service != "monitoring" || parsed.Operation != "ListMetrics" || parsed.Action != "cloudwatch:ListMetrics" {
		t.Fatalf("unexpected parsed: %+v", parsed)
	}

	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %q", rec.Code, rec.Body.String())
	}
	if gotPath != "/service/GraniteServiceVersion20100801/operation/ListMetrics" {
		t.Fatalf("gotPath = %q", gotPath)
	}
}

func TestSmithyRPCV2CBORTamperedBodyReturnsCBORError(t *testing.T) {
	gw, _, sess, caller, iamStore, eval := setupTestGateway(t)
	allowMonitoring(t, sess, caller, iamStore, eval)

	origBody, _ := cbor.Marshal(map[string]any{"Namespace": "AWS/EC2"})
	req := httptest.NewRequest(http.MethodPost, "/service/GraniteServiceVersion20100801/operation/ListMetrics", nil)
	req.Header.Set("Smithy-Protocol", "rpc-v2-cbor")
	req.Header.Set("Content-Type", "application/cbor")
	SignRequestV4(req, origBody, caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "monitoring", time.Now().UTC())

	// Tamper CBOR payload after signing.
	tampered, _ := cbor.Marshal(map[string]any{"Namespace": "AWS/RDS"})
	req.Body = io.NopCloser(bytes.NewReader(tampered))

	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/cbor" {
		t.Fatalf("expected application/cbor error, got %q", ct)
	}
	if sp := rec.Header().Get("Smithy-Protocol"); sp != "rpc-v2-cbor" {
		t.Fatalf("expected Smithy-Protocol: rpc-v2-cbor, got %q", sp)
	}
	var errResp map[string]string
	if err := cbor.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("error body not valid CBOR: %v (%q)", err, rec.Body.String())
	}
	if errResp["__type"] != "SignatureDoesNotMatch" || errResp["message"] == "" {
		t.Fatalf("unexpected CBOR error: %#v", errResp)
	}
}

func TestSmithyRPCV2CBORIAMDenyExtractsAlarmARN(t *testing.T) {
	gw, _, sess, caller, iamStore, eval := setupTestGateway(t)
	allowMonitoring(t, sess, caller, iamStore, eval)
	_ = iamStore.PutInlinePolicy(context.Background(), sess.ID, caller.PrincipalARN, "DenyProtectedAlarm", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:   "Deny",
			Action:   iam.StringOrSlice{"cloudwatch:DeleteAlarms"},
			Resource: iam.StringOrSlice{"arn:aws:cloudwatch:us-east-1:111111111111:alarm:protected"},
		}},
	})
	eval.Invalidate(sess.ID)

	body, _ := cbor.Marshal(map[string]any{"AlarmNames": []string{"protected"}})
	req := httptest.NewRequest(http.MethodPost, "/service/GraniteServiceVersion20100801/operation/DeleteAlarms", bytes.NewReader(body))
	req.Header.Set("Smithy-Protocol", "rpc-v2-cbor")
	req.Header.Set("Content-Type", "application/cbor")
	SignRequestV4(req, body, caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "monitoring", time.Now().UTC())

	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d: %q", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/cbor" {
		t.Fatalf("expected application/cbor, got %q", ct)
	}
	var errResp map[string]string
	if err := cbor.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("invalid CBOR error: %v", err)
	}
	if errResp["__type"] != "AccessDeniedException" {
		t.Fatalf("expected AccessDeniedException, got %#v", errResp)
	}
}

func TestSmithyRPCV2CBORPreservesJSON10AndQuery(t *testing.T) {
	_, _, _, caller, _, _ := setupTestGateway(t)

	jsonReq := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader([]byte(`{}`)))
	jsonReq.Header.Set("X-Amz-Target", "GraniteServiceVersion20100801.ListMetrics")
	jsonReq.Header.Set("Content-Type", "application/x-amz-json-1.0")
	SignRequestV4(jsonReq, []byte(`{}`), caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "monitoring", time.Now().UTC())
	jp, err := ClassifyRequest(jsonReq, []byte(`{}`))
	if err != nil || jp.Protocol != "json-1.1" || jp.Operation != "ListMetrics" || jp.Action != "cloudwatch:ListMetrics" {
		t.Fatalf("json-1.0 broken: %+v err=%v", jp, err)
	}

	qBody := []byte("Action=ListMetrics&Version=2010-08-01")
	qReq := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(qBody))
	qReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	SignRequestV4(qReq, qBody, caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "monitoring", time.Now().UTC())
	qp, err := ClassifyRequest(qReq, qBody)
	if err != nil || qp.Protocol != "query" || qp.Operation != "ListMetrics" || qp.Action != "cloudwatch:ListMetrics" {
		t.Fatalf("query broken: %+v err=%v", qp, err)
	}
}

func TestSmithyRPCV2CBORNonJSONEmulatorErrorPreservesStatus(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusInternalServerError} {
		gw, _, sess, caller, iamStore, eval := setupTestGateway(t)
		allowMonitoring(t, sess, caller, iamStore, eval)

		errPayload, _ := cbor.Marshal(map[string]string{"__type": "InternalFailure", "message": "plain upstream error"})
		attachMockEmulatorTLS(t, gw, sess, caller.AccountID, "us-east-1", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/cbor")
			w.Header().Set("Smithy-Protocol", "rpc-v2-cbor")
			w.WriteHeader(status)
			_, _ = w.Write(errPayload)
		}))

		body, _ := cbor.Marshal(map[string]any{})
		req := httptest.NewRequest(http.MethodPost, "/service/GraniteServiceVersion20100801/operation/ListMetrics", bytes.NewReader(body))
		req.Header.Set("Smithy-Protocol", "rpc-v2-cbor")
		req.Header.Set("Content-Type", "application/cbor")
		SignRequestV4(req, body, caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "monitoring", time.Now().UTC())

		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("status=%d: expected preserved status %d, got %d (%q)", status, status, rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/cbor" {
			t.Fatalf("expected application/cbor, got %q", ct)
		}
		var errResp map[string]string
		if err := cbor.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
			t.Fatalf("expected valid CBOR error: %v", err)
		}
		if errResp["__type"] != "InternalFailure" || errResp["message"] != "plain upstream error" {
			t.Fatalf("unexpected CBOR error: %#v", errResp)
		}
	}
}

func TestSmithyRPCV2CBORMalformedPathReturnsCBORError(t *testing.T) {
	gw, _, _, caller, _, _ := setupTestGateway(t)

	body, _ := cbor.Marshal(map[string]any{})
	req := httptest.NewRequest(http.MethodPost, "/bad-path", bytes.NewReader(body))
	req.Header.Set("Smithy-Protocol", "rpc-v2-cbor")
	req.Header.Set("Content-Type", "application/cbor")
	SignRequestV4(req, body, caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "monitoring", time.Now().UTC())

	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/cbor" {
		t.Fatalf("expected application/cbor error, got %q", ct)
	}
	if sp := rec.Header().Get("Smithy-Protocol"); sp != "rpc-v2-cbor" {
		t.Fatalf("expected Smithy-Protocol: rpc-v2-cbor, got %q", sp)
	}
	var errResp map[string]string
	if err := cbor.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("expected valid CBOR error body: %v (%q)", err, rec.Body.String())
	}
	if errResp["__type"] == "" || errResp["message"] == "" {
		t.Fatalf("unexpected CBOR error: %#v", errResp)
	}
}

func TestTruncateCBORErrorMessageUTF8Boundary(t *testing.T) {
	// 508 ASCII bytes + 3-byte euro sign puts the rune across the 509-byte prefix boundary.
	raw := []byte(strings.Repeat("a", 508) + "€" + strings.Repeat("b", 50))
	got := truncateCBORErrorMessage(raw)
	if len(got) > 512 {
		t.Fatalf("len(got) = %d, want <= 512", len(got))
	}
	if !utf8.ValidString(got) {
		t.Fatalf("truncated message is not valid UTF-8: %q", got)
	}
	if !strings.HasSuffix(got, "...") {
		t.Fatalf("expected ellipsis suffix, got %q", got[len(got)-10:])
	}
	// Multi-byte repeated characters must also remain valid UTF-8 and <= 512 bytes.
	gotMB := truncateCBORErrorMessage([]byte(strings.Repeat("é", 400)))
	if len(gotMB) > 512 || !utf8.ValidString(gotMB) || !strings.HasSuffix(gotMB, "...") {
		t.Fatalf("multibyte truncation invalid: len=%d valid=%v", len(gotMB), utf8.ValidString(gotMB))
	}
}
