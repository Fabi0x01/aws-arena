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
	"encoding/json"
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

	upstream := httptest.NewUnstartedServer(h)
	upstream.TLS = &tls.Config{Certificates: []tls.Certificate{tlsCert}}
	upstream.StartTLS()
	t.Cleanup(upstream.Close)

	inst, ok := gw.emu.Get(sess.ID, accountID, region)
	if !ok {
		t.Fatalf("expected emulator instance for session %s", sess.ID)
	}
	inst.BaseURL = upstream.URL
	inst.CAPEM = certPEM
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
		gotMethod, gotPath, gotTarget, gotCT, gotQM, gotAccept, gotSmithy string
		gotHeaders                                                        http.Header
		gotBody                                                           []byte
	)
	attachMockEmulatorTLS(t, gw, sess, caller.AccountID, "us-east-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.RequestURI()
		gotTarget = r.Header.Get("X-Amz-Target")
		gotCT = r.Header.Get("Content-Type")
		gotQM = r.Header.Get("X-Amzn-Query-Mode")
		gotAccept = r.Header.Get("Accept")
		gotSmithy = r.Header.Get("Smithy-Protocol")
		gotHeaders = r.Header.Clone()
		gotBody, _ = io.ReadAll(r.Body)

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"Label": "CPUUtilization",
			"AlarmArn": "arn:aws:cloudwatch:us-east-1:000000000000:alarm:high-cpu",
			"AlarmConfigurationUpdatedTimestamp": "2025-01-15T12:00:00.123Z",
			"Datapoints": [
				{"Timestamp": 1700000060, "Average": 42.5, "Unit": "Percent"}
			]
		}`))
	}))

	em, err := cbor.EncOptions{Time: cbor.TimeUnix, TimeTag: cbor.EncTagRequired}.EncMode()
	if err != nil {
		t.Fatalf("EncMode: %v", err)
	}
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
	req.Header.Set("Content-Md5", "stale-md5==")
	req.Header.Set("X-Amz-Crc32", "stale-crc32")
	req.Header.Set("X-Amz-Sdk-Checksum-Algorithm", "CRC32")
	req.Header.Set("X-Amz-Checksum-Crc32c", "stale-crc32c")
	SignRequestV4(req, cborReqBody, caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "monitoring", time.Now().UTC())

	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %q", rec.Code, rec.Body.String())
	}

	// Verify emulator received translated JSON 1.0 query-mode request.
	if gotMethod != http.MethodPost || gotPath != "/" {
		t.Fatalf("emulator got %s %s, want POST /", gotMethod, gotPath)
	}
	if gotTarget != "GraniteServiceVersion20100801.GetMetricStatistics" {
		t.Fatalf("X-Amz-Target = %q", gotTarget)
	}
	if gotCT != "application/x-amz-json-1.0" {
		t.Fatalf("Content-Type = %q, want application/x-amz-json-1.0", gotCT)
	}
	if gotQM != "true" {
		t.Fatalf("X-Amzn-Query-Mode = %q, want true", gotQM)
	}
	if gotAccept != "application/json" {
		t.Fatalf("Accept = %q, want application/json", gotAccept)
	}
	if gotSmithy != "" {
		t.Fatalf("Smithy-Protocol should be stripped before emulator, got %q", gotSmithy)
	}
	for _, h := range []string{"Content-Md5", "X-Amz-Crc32", "X-Amz-Sdk-Checksum-Algorithm", "X-Amz-Checksum-Crc32c"} {
		if v := gotHeaders.Get(h); v != "" {
			t.Fatalf("checksum header %s should be stripped on CBOR->JSON transcode, got %q", h, v)
		}
	}

	var emuReq map[string]any
	if err := json.Unmarshal(gotBody, &emuReq); err != nil {
		t.Fatalf("emulator body is not valid JSON: %v (%s)", err, gotBody)
	}
	if st, ok := emuReq["StartTime"].(float64); !ok || st != 1700000000 {
		t.Fatalf("StartTime = %#v, want 1700000000", emuReq["StartTime"])
	}
	if et, ok := emuReq["EndTime"].(float64); !ok || et != 1700003600.123 {
		t.Fatalf("EndTime = %#v, want 1700003600.123", emuReq["EndTime"])
	}
	if acct, ok := emuReq["AccountId"].(string); !ok || acct != "000000000000" {
		t.Fatalf("AccountId = %#v, want 000000000000", emuReq["AccountId"])
	}

	// Verify gateway returned CBOR with normalized account ID and Tag 1 timestamps.
	if ct := rec.Header().Get("Content-Type"); ct != "application/cbor" {
		t.Fatalf("resp Content-Type = %q, want application/cbor", ct)
	}
	if sp := rec.Header().Get("Smithy-Protocol"); sp != "rpc-v2-cbor" {
		t.Fatalf("resp Smithy-Protocol = %q, want rpc-v2-cbor", sp)
	}

	// Decode with raw tags preserved to confirm Tag 1 is actually present on the wire.
	var rawResp map[string]cbor.RawMessage
	if err := cbor.Unmarshal(rec.Body.Bytes(), &rawResp); err != nil {
		t.Fatalf("decode raw CBOR resp: %v", err)
	}
	var alarmARN string
	if err := cbor.Unmarshal(rawResp["AlarmArn"], &alarmARN); err != nil {
		t.Fatalf("decode AlarmArn: %v", err)
	}
	if alarmARN != "arn:aws:cloudwatch:us-east-1:111111111111:alarm:high-cpu" {
		t.Fatalf("AlarmArn = %q, want normalized caller account", alarmARN)
	}

	var updatedTag cbor.RawTag
	if err := cbor.Unmarshal(rawResp["AlarmConfigurationUpdatedTimestamp"], &updatedTag); err != nil {
		t.Fatalf("AlarmConfigurationUpdatedTimestamp not encoded as CBOR Tag: %v", err)
	}
	if updatedTag.Number != 1 {
		t.Fatalf("AlarmConfigurationUpdatedTimestamp tag = %d, want 1", updatedTag.Number)
	}
	var updatedSec float64
	if err := cbor.Unmarshal(updatedTag.Content, &updatedSec); err != nil {
		t.Fatalf("decode AlarmConfigurationUpdatedTimestamp content: %v", err)
	}
	wantUpdated := float64(time.Date(2025, 1, 15, 12, 0, 0, 123000000, time.UTC).Unix()) + 0.123
	if updatedSec != wantUpdated {
		t.Fatalf("AlarmConfigurationUpdatedTimestamp = %v, want %v", updatedSec, wantUpdated)
	}

	var dps []map[string]cbor.RawMessage
	if err := cbor.Unmarshal(rawResp["Datapoints"], &dps); err != nil || len(dps) != 1 {
		t.Fatalf("decode Datapoints: %v len=%d", err, len(dps))
	}
	var dpTag cbor.RawTag
	if err := cbor.Unmarshal(dps[0]["Timestamp"], &dpTag); err != nil {
		t.Fatalf("Datapoints[0].Timestamp not encoded as CBOR Tag: %v", err)
	}
	if dpTag.Number != 1 {
		t.Fatalf("Datapoints[0].Timestamp tag = %d, want 1", dpTag.Number)
	}
	var dpSec int64
	if err := cbor.Unmarshal(dpTag.Content, &dpSec); err != nil {
		t.Fatalf("decode dp Timestamp content: %v", err)
	}
	if dpSec != 1700000060 {
		t.Fatalf("Datapoints[0].Timestamp = %d, want 1700000060", dpSec)
	}
}

func TestSmithyRPCV2CBORContentTypeOnlyDetection(t *testing.T) {
	gw, _, sess, caller, iamStore, eval := setupTestGateway(t)
	allowMonitoring(t, sess, caller, iamStore, eval)

	var gotTarget string
	attachMockEmulatorTLS(t, gw, sess, caller.AccountID, "us-east-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotTarget = r.Header.Get("X-Amz-Target")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"Metrics":[{"Namespace":"AWS/S3","MetricName":"BucketSizeBytes"}]}`))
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
	if gotTarget != "GraniteServiceVersion20100801.ListMetrics" {
		t.Fatalf("gotTarget = %q", gotTarget)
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

		attachMockEmulatorTLS(t, gw, sess, caller.AccountID, "us-east-1", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(status)
			_, _ = w.Write([]byte("plain upstream error"))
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
