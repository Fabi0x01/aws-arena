package gateway

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func setupTestGateway(t *testing.T) (*Gateway, *db.Store, *arena.Session, *sts.CallerIdentity, *iam.Store, *iam.Evaluator) {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "gw.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	fake := dockerctl.NewFakeClient()
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("FAKECA")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AKIAEMU\naws_secret_access_key = SECEMU\n")
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(store, fake, emu, nil)

	iamStore := iam.NewStore(store)
	eval := iam.NewEvaluator(iamStore)
	iamSvc := iam.NewService(iamStore, eval)
	stsSvc := sts.NewService(store, iamStore, eval)

	sess, err := sm.StartSession(context.Background(), arena.StartSessionRequest{
		AccountID: "111111111111",
		Regions:   []string{"us-east-1"},
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	caller, err := stsSvc.SeedPrincipal(context.Background(), sess.ID, "111111111111", "arn:aws:iam::111111111111:role/Dev", false)
	if err != nil {
		t.Fatalf("SeedPrincipal: %v", err)
	}
	_, _ = iamStore.CreateRole(context.Background(), sess.ID, "111111111111", "Dev", iam.PolicyDoc{})
	_ = iamStore.PutInlinePolicy(context.Background(), sess.ID, caller.PrincipalARN, "AllowS3KMS", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"s3:*", "kms:*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sess.ID)

	gw := New(Config{TrustInternalVPCE: false}, sm, stsSvc, iamSvc, iamStore, eval, emu, store, nil)
	return gw, store, sess, caller, iamStore, eval
}

func TestGatewayRejectsUndeclaredRegion(t *testing.T) {
	gw, _, _, caller, _, _ := setupTestGateway(t)
	req := httptest.NewRequest(http.MethodGet, "/my-bucket", nil)
	SignRequestV4(req, nil, caller.AccessKeyID, caller.SecretAccessKey, "eu-west-1", "s3", time.Now().UTC())
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "InvalidRegion") {
		t.Fatalf("expected 400 InvalidRegion, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestGatewayEnforcesS3BucketPolicyAndKMSKeyPolicy(t *testing.T) {
	gw, store, sess, caller, iamStore, eval := setupTestGateway(t)

	// PutBucketPolicy denies GetObject on secret-bucket.
	pol := `{"Version":"2012-10-17","Statement":[{"Effect":"Deny","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::secret-bucket/*"}]}`
	putReq := httptest.NewRequest(http.MethodPut, "/secret-bucket?policy", strings.NewReader(pol))
	SignRequestV4(putReq, []byte(pol), caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "s3", time.Now().UTC())
	putRec := httptest.NewRecorder()
	gw.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusNoContent && putRec.Code != http.StatusOK {
		t.Fatalf("expected PutBucketPolicy 200/204, got %d: %s", putRec.Code, putRec.Body.String())
	}

	getReq := httptest.NewRequest(http.MethodGet, "/secret-bucket/key.txt", nil)
	SignRequestV4(getReq, nil, caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "s3", time.Now().UTC())
	getRec := httptest.NewRecorder()
	gw.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusForbidden || !strings.Contains(getRec.Body.String(), "<Code>AccessDenied</Code>") {
		t.Fatalf("expected 403 XML AccessDenied, got %d: %s", getRec.Code, getRec.Body.String())
	}

	// KMS key policy denies Decrypt (tested with BOTH full ARN and bare UUID KeyId).
	_ = iamStore.SetResourcePolicy(context.Background(), sess.ID, "arn:aws:kms:us-east-1:111111111111:key/k-deny", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Deny", Principal: "*", Action: iam.StringOrSlice{"kms:Decrypt"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sess.ID)

	for _, kid := range []string{"arn:aws:kms:us-east-1:111111111111:key/k-deny", "k-deny"} {
		kmsBody := `{"KeyId":"` + kid + `","CiphertextBlob":"AAAA"}`
		kmsReq := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(kmsBody))
		kmsReq.Header.Set("X-Amz-Target", "TrentService.Decrypt")
		kmsReq.Header.Set("Content-Type", "application/x-amz-json-1.1")
		SignRequestV4(kmsReq, []byte(kmsBody), caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "kms", time.Now().UTC())
		kmsRec := httptest.NewRecorder()
		gw.ServeHTTP(kmsRec, kmsReq)
		if kmsRec.Code != http.StatusForbidden || !strings.Contains(kmsRec.Body.String(), "AccessDeniedException") {
			t.Fatalf("expected 403 JSON AccessDeniedException for KeyId=%q, got %d: %s", kid, kmsRec.Code, kmsRec.Body.String())
		}
	}

	// Audit table must record denied events.
	var deniedCount int
	if err := store.DB().QueryRow(`SELECT COUNT(*) FROM audit_events WHERE session_id=? AND allowed=0`, sess.ID).Scan(&deniedCount); err != nil {
		t.Fatalf("query audit_events: %v", err)
	}
	if deniedCount < 3 {
		t.Fatalf("expected at least 3 denied audit events, got %d", deniedCount)
	}
}

func TestGatewayAccountIDNormalization(t *testing.T) {
	jsonOut := string(NormalizeAccountID([]byte(`{"Arn":"arn:aws:s3:us-east-1:000000000000:bucket","Count":1000000000000}`), "application/json", "000000000000", "111111111111"))
	if !strings.Contains(jsonOut, "111111111111") || !strings.Contains(jsonOut, "1000000000000") {
		t.Fatalf("unexpected json normalization: %s", jsonOut)
	}
	xmlOut := string(NormalizeAccountID([]byte(`<Owner><ID>000000000000</ID><Arn>arn:aws:kms:us-east-1:000000000000:key/1</Arn></Owner>`), "text/xml", "000000000000", "111111111111"))
	if !strings.Contains(xmlOut, "<ID>111111111111</ID>") || !strings.Contains(xmlOut, ":111111111111:key/1") {
		t.Fatalf("unexpected xml normalization: %s", xmlOut)
	}
}

func TestGatewayTrustsSourceVpceHeaderOnlyFromInternalListener(t *testing.T) {
	gw, _, sess, caller, iamStore, eval := setupTestGateway(t)
	_ = iamStore.SetResourcePolicy(context.Background(), sess.ID, "arn:aws:ec2:us-east-1:111111111111:vpc-endpoint/vpce-spoof", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Deny", Principal: "*", Action: iam.StringOrSlice{"s3:*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sess.ID)

	// External gateway must strip X-Arena-Source-Vpce so spoofed header cannot alter evaluation.
	var capturedVpce string
	gw.RegisterService("s3", handlerFunc(func(w http.ResponseWriter, r *http.Request, p *ParsedRequest, _ *sts.CallerIdentity) bool {
		capturedVpce = p.Context["aws:SourceVpce"]
		w.WriteHeader(http.StatusOK)
		return true
	}))

	req := httptest.NewRequest(http.MethodGet, "/ok-bucket/obj", nil)
	SignRequestV4(req, nil, caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "s3", time.Now().UTC())
	req.Header.Set("X-Arena-Source-Vpce", "vpce-spoof")
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK || capturedVpce != "" {
		t.Fatalf("expected external gateway to strip X-Arena-Source-Vpce, got code=%d vpce=%q", rec.Code, capturedVpce)
	}
}

func TestGatewayVerifiesSigV4SessionTokenAndCrossSessionIsolation(t *testing.T) {
	gw, _, sess, caller, _, _ := setupTestGateway(t)

	// 1. Tampered signature must return 403 SignatureDoesNotMatch.
	badSig := httptest.NewRequest(http.MethodGet, "/b", nil)
	badSig.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+caller.AccessKeyID+"/20261219/us-east-1/s3/aws4_request, SignedHeaders=host, Signature=deadbeef")
	badRec := httptest.NewRecorder()
	gw.ServeHTTP(badRec, badSig)
	if badRec.Code != http.StatusForbidden || !strings.Contains(badRec.Body.String(), "SignatureDoesNotMatch") {
		t.Fatalf("expected 403 SignatureDoesNotMatch, got %d: %s", badRec.Code, badRec.Body.String())
	}

	// 2. Credential from a different session must return 403 InvalidClientTokenId.
	other, err := gw.stsSvc.SeedPrincipal(context.Background(), "other-session-id", "111111111111", "arn:aws:iam::111111111111:role/Other", false)
	if err != nil {
		t.Fatalf("SeedPrincipal other: %v", err)
	}
	crossReq := httptest.NewRequest(http.MethodGet, "/b", nil)
	SignRequestV4(crossReq, nil, other.AccessKeyID, other.SecretAccessKey, "us-east-1", "s3", time.Now().UTC())
	crossRec := httptest.NewRecorder()
	gw.ServeHTTP(crossRec, crossReq)
	if crossRec.Code != http.StatusForbidden || !strings.Contains(crossRec.Body.String(), "InvalidClientTokenId") {
		t.Fatalf("expected 403 InvalidClientTokenId for cross-session cred, got %d: %s", crossRec.Code, crossRec.Body.String())
	}

	// 3. Temporary ASIA creds without matching X-Amz-Security-Token must return 403.
	_ = gw.iamStore.UpdateTrustPolicy(context.Background(), sess.ID, caller.PrincipalARN, iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"AWS": "*"}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
	})
	tempID, err := gw.stsSvc.AssumeRoleInternal(context.Background(), caller, caller.PrincipalARN, "tmp", "", "", 3600)
	if err != nil {
		t.Fatalf("AssumeRoleInternal: %v", err)
	}
	noTok := httptest.NewRequest(http.MethodGet, "/b", nil)
	SignRequestV4(noTok, nil, tempID.AccessKeyID, tempID.SecretAccessKey, "us-east-1", "s3", time.Now().UTC())
	noTokRec := httptest.NewRecorder()
	gw.ServeHTTP(noTokRec, noTok)
	if noTokRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for ASIA cred missing X-Amz-Security-Token, got %d: %s", noTokRec.Code, noTokRec.Body.String())
	}
}

func TestNormalizeAccountIDSkipsBinaryContentTypes(t *testing.T) {
	raw := []byte("id=000000000000")
	out := NormalizeAccountID(raw, "application/octet-stream", "000000000000", "111111111111")
	if string(out) != "id=000000000000" {
		t.Fatalf("expected binary content type untouched, got %q", string(out))
	}
}

func TestGatewayEnforcesSCPLevelsAndLazyMemberEmulator(t *testing.T) {
	gw, _, sess, mgmtCaller, iamStore, eval := setupTestGateway(t)
	ctx := context.Background()

	memberAcct := "222222222222"
	memberARN := "arn:aws:iam::" + memberAcct + ":role/Admin"
	_, _ = iamStore.CreateRole(ctx, sess.ID, memberAcct, "Admin", iam.PolicyDoc{})
	_ = iamStore.PutInlinePolicy(ctx, sess.ID, memberARN, "All", iam.PolicyDoc{
		Version: "2012-10-17", Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sess.ID)
	memberCaller, _ := gw.stsSvc.SeedPrincipal(ctx, sess.ID, memberAcct, memberARN, false)

	denyPut := iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Deny", Action: iam.StringOrSlice{"s3:PutObject"}, Resource: iam.StringOrSlice{"*"}}},
	}
	allowAll := iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	}
	gw.SetSCPLookup(func(_ context.Context, _, acctID string) (string, [][]iam.PolicyDoc, error) {
		if acctID == memberAcct {
			return "111111111111", [][]iam.PolicyDoc{{allowAll, denyPut}}, nil
		}
		return "111111111111", nil, nil
	})
	gw.SetAccountValidator(func(_ context.Context, _, acctID string) bool {
		return acctID == memberAcct
	})

	// Member account s3:PutObject blocked by SCP.
	mReq := httptest.NewRequest(http.MethodPut, "/b/k", strings.NewReader("x"))
	SignRequestV4(mReq, []byte("x"), memberCaller.AccessKeyID, memberCaller.SecretAccessKey, "us-east-1", "s3", time.Now().UTC())
	mRec := httptest.NewRecorder()
	gw.ServeHTTP(mRec, mReq)
	if mRec.Code != http.StatusForbidden {
		t.Fatalf("expected member s3:PutObject blocked by SCP, got %d: %s", mRec.Code, mRec.Body.String())
	}

	// Management account bypasses SCP (dispatched to mock S3 handler).
	var mgmtHit bool
	gw.RegisterService("s3", handlerFunc(func(w http.ResponseWriter, _ *http.Request, _ *ParsedRequest, c *sts.CallerIdentity) bool {
		if c.AccountID == "111111111111" {
			mgmtHit = true
		}
		w.WriteHeader(http.StatusOK)
		return true
	}))
	pReq := httptest.NewRequest(http.MethodPut, "/b/k", strings.NewReader("x"))
	SignRequestV4(pReq, []byte("x"), mgmtCaller.AccessKeyID, mgmtCaller.SecretAccessKey, "us-east-1", "s3", time.Now().UTC())
	pRec := httptest.NewRecorder()
	gw.ServeHTTP(pRec, pReq)
	if pRec.Code != http.StatusOK || !mgmtHit {
		t.Fatalf("expected mgmt account allowed, got code=%d hit=%v", pRec.Code, mgmtHit)
	}
}

func TestProxyPreservesHeadContentLengthAndSetsGetContentLength(t *testing.T) {
	gw, _, sess, caller, _, _ := setupTestGateway(t)

	// Self-signed ECDSA cert with SAN DNS:localhost matching real aws-emulator.
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		DNSNames:     []string{"localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, _ := x509.MarshalECPrivateKey(priv)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("X509KeyPair: %v", err)
	}

	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", "12")
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = w.Write([]byte("hello-arena\n"))
	}))
	upstream.TLS = &tls.Config{Certificates: []tls.Certificate{tlsCert}}
	upstream.StartTLS()
	defer upstream.Close()

	inst, ok := gw.emu.Get(sess.ID, "111111111111", "us-east-1")
	if !ok {
		t.Fatalf("expected emulator instance registered for session %s", sess.ID)
	}
	inst.BaseURL = upstream.URL
	inst.CAPEM = certPEM

	// HEAD must preserve upstream Content-Length: 12 with empty body.
	headReq := httptest.NewRequest(http.MethodHead, "/my-bucket/hello.txt", nil)
	SignRequestV4(headReq, nil, caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "s3", time.Now().UTC())
	headRec := httptest.NewRecorder()
	gw.ServeHTTP(headRec, headReq)
	if headRec.Code != http.StatusOK {
		t.Fatalf("HEAD expected 200, got %d: %s", headRec.Code, headRec.Body.String())
	}
	if got := headRec.Header().Get("Content-Length"); got != "12" {
		t.Fatalf("HEAD expected Content-Length=12, got %q", got)
	}

	// GET must set Content-Length matching response body length.
	getReq := httptest.NewRequest(http.MethodGet, "/my-bucket/hello.txt", nil)
	SignRequestV4(getReq, nil, caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "s3", time.Now().UTC())
	getRec := httptest.NewRecorder()
	gw.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET expected 200, got %d: %s", getRec.Code, getRec.Body.String())
	}
	if got := getRec.Header().Get("Content-Length"); got != "12" {
		t.Fatalf("GET expected Content-Length=12, got %q", got)
	}
	if getRec.Body.String() != "hello-arena\n" {
		t.Fatalf("GET unexpected body: %q", getRec.Body.String())
	}
}

func TestGatewayCrossAccountResourcePolicyIsolationAndSCPErrorFailClosed(t *testing.T) {
	gw, _, sess, mgmtCaller, iamStore, eval := setupTestGateway(t)
	ctx := context.Background()

	memberAcct := "222222222222"
	memberARN := "arn:aws:iam::" + memberAcct + ":role/Admin"
	_, _ = iamStore.CreateRole(ctx, sess.ID, memberAcct, "Admin", iam.PolicyDoc{})
	_ = iamStore.PutInlinePolicy(ctx, sess.ID, memberARN, "All", iam.PolicyDoc{
		Version: "2012-10-17", Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sess.ID)
	memberCaller, _ := gw.stsSvc.SeedPrincipal(ctx, sess.ID, memberAcct, memberARN, false)

	// 1. S3 bucket policy written by account 1 must NOT be readable by account 2.
	polBody := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::same-name/*"}]}`
	putReq := httptest.NewRequest(http.MethodPut, "/same-name?policy=", strings.NewReader(polBody))
	SignRequestV4(putReq, []byte(polBody), mgmtCaller.AccessKeyID, mgmtCaller.SecretAccessKey, "us-east-1", "s3", time.Now().UTC())
	putRec := httptest.NewRecorder()
	gw.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusNoContent {
		t.Fatalf("mgmt PutBucketPolicy failed: %d %s", putRec.Code, putRec.Body.String())
	}

	getReq := httptest.NewRequest(http.MethodGet, "/same-name?policy=", nil)
	SignRequestV4(getReq, nil, memberCaller.AccessKeyID, memberCaller.SecretAccessKey, "us-east-1", "s3", time.Now().UTC())
	getRec := httptest.NewRecorder()
	gw.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusNotFound {
		t.Fatalf("expected member GetBucketPolicy on foreign bucket name to return 404, got %d: %s", getRec.Code, getRec.Body.String())
	}

	// 2. KMS PutKeyPolicy/GetKeyPolicy targeting another account's full KeyId ARN must return 403.
	kmsBody := `{"KeyId":"arn:aws:kms:us-east-1:111111111111:key/k-1","PolicyName":"default","Policy":"{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Principal\":\"*\",\"Action\":\"kms:*\",\"Resource\":\"*\"}]}"}`
	kReq := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(kmsBody))
	kReq.Header.Set("X-Amz-Target", "TrentService.PutKeyPolicy")
	kReq.Header.Set("Content-Type", "application/x-amz-json-1.1")
	SignRequestV4(kReq, []byte(kmsBody), memberCaller.AccessKeyID, memberCaller.SecretAccessKey, "us-east-1", "kms", time.Now().UTC())
	kRec := httptest.NewRecorder()
	gw.ServeHTTP(kRec, kReq)
	if kRec.Code != http.StatusForbidden {
		t.Fatalf("expected cross-account KMS PutKeyPolicy rejected with 403, got %d: %s", kRec.Code, kRec.Body.String())
	}

	// 3. scpLookup error must fail closed (500/503, never allow).
	gw.SetSCPLookup(func(context.Context, string, string) (string, [][]iam.PolicyDoc, error) {
		return "", nil, context.DeadlineExceeded
	})
	failReq := httptest.NewRequest(http.MethodGet, "/same-name?policy=", nil)
	SignRequestV4(failReq, nil, mgmtCaller.AccessKeyID, mgmtCaller.SecretAccessKey, "us-east-1", "s3", time.Now().UTC())
	failRec := httptest.NewRecorder()
	gw.ServeHTTP(failRec, failReq)
	if failRec.Code < 500 {
		t.Fatalf("expected 5xx fail-closed on scpLookup error, got %d: %s", failRec.Code, failRec.Body.String())
	}
}

func TestClassifyM3ProtocolsAndSQSResourcePolicyOverlay(t *testing.T) {
	// Lambda Invoke -> lambda:InvokeFunction + function resource name.
	lReq := httptest.NewRequest(http.MethodPost, "/2015-03-31/functions/my-fn/invocations", strings.NewReader(`{}`))
	SignRequestV4(lReq, []byte(`{}`), "AKIA123", "SEC", "us-east-1", "lambda", time.Now().UTC())
	lp, err := ClassifyRequest(lReq, []byte(`{}`))
	if err != nil || lp.Operation != "Invoke" || lp.Action != "lambda:InvokeFunction" || lp.ResourceARNs[0] != "my-fn" {
		t.Fatalf("unexpected lambda Invoke parse: %+v err=%v", lp, err)
	}

	// API Gateway v1 & CloudFront classification.
	agReq := httptest.NewRequest(http.MethodPost, "/restapis", strings.NewReader(`{"name":"a"}`))
	SignRequestV4(agReq, []byte(`{"name":"a"}`), "AKIA123", "SEC", "us-east-1", "apigateway", time.Now().UTC())
	agp, err := ClassifyRequest(agReq, []byte(`{"name":"a"}`))
	if err != nil || agp.Operation != "CreateRestApi" {
		t.Fatalf("unexpected apigateway parse: %+v err=%v", agp, err)
	}
	cfReq := httptest.NewRequest(http.MethodGet, "/2020-05-31/distribution", nil)
	SignRequestV4(cfReq, nil, "AKIA123", "SEC", "us-east-1", "cloudfront", time.Now().UTC())
	cfp, err := ClassifyRequest(cfReq, nil)
	if err != nil || cfp.Operation != "ListDistributions" {
		t.Fatalf("unexpected cloudfront parse: %+v err=%v", cfp, err)
	}

	// SQS SetQueueAttributes mirrors policy into iamStore overlay.
	gw, _, sess, mgmtCaller, iamStore, eval := setupTestGateway(t)
	_ = iamStore.PutInlinePolicy(context.Background(), sess.ID, mgmtCaller.PrincipalARN, "AllowSQS", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"sqs:*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sess.ID)
	gw.RegisterService("sqs", handlerFunc(func(w http.ResponseWriter, _ *http.Request, _ *ParsedRequest, _ *sts.CallerIdentity) bool {
		w.WriteHeader(http.StatusOK)
		return true
	}))
	sqsBody := `{"QueueUrl":"http://127.0.0.1:4566/111111111111/jobs","Attributes":{"Policy":"{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Principal\":\"*\",\"Action\":\"sqs:SendMessage\",\"Resource\":\"*\"}]}"}}`
	sqsReq := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(sqsBody))
	sqsReq.Header.Set("X-Amz-Target", "AmazonSQS.SetQueueAttributes")
	sqsReq.Header.Set("Content-Type", "application/x-amz-json-1.0")
	SignRequestV4(sqsReq, []byte(sqsBody), mgmtCaller.AccessKeyID, mgmtCaller.SecretAccessKey, "us-east-1", "sqs", time.Now().UTC())
	sqsRec := httptest.NewRecorder()
	gw.ServeHTTP(sqsRec, sqsReq)
	if sqsRec.Code != http.StatusOK {
		t.Fatalf("expected SQS SetQueueAttributes 200, got %d: %s", sqsRec.Code, sqsRec.Body.String())
	}
	pol, _ := iamStore.GetResourcePolicy(context.Background(), sess.ID, "arn:aws:sqs:us-east-1:111111111111:jobs")
	if pol == nil || len(pol.Statement) != 1 {
		t.Fatalf("expected mirrored SQS policy in iamStore, got %+v", pol)
	}
	if got := NormalizeAccountID([]byte(`{"TableArn":"arn:aws:dynamodb:us-east-1:000000000000:table/orders"}`), "application/x-amz-json-1.0", "000000000000", "111111111111"); !strings.Contains(string(got), "111111111111") {
		t.Fatalf("expected account ID rewritten in JSON, got %s", string(got))
	}
}

type handlerFunc func(http.ResponseWriter, *http.Request, *ParsedRequest, *sts.CallerIdentity) bool

func (f handlerFunc) HandleAWS(w http.ResponseWriter, r *http.Request, p *ParsedRequest, c *sts.CallerIdentity) bool {
	return f(w, r, p, c)
}

func TestClassifyEKSAndVerifyPresignedSTSURL(t *testing.T) {
	// Escaped %2F and %3A inside principalArn and policyArn MUST stay intact as single segments.
	roleEsc := url.PathEscape("arn:aws:iam::111111111111:role/EksOperator")
	polEsc := url.PathEscape("arn:aws:eks::aws:cluster-access-policy/AmazonEKSClusterAdminPolicy")
	delPath := "/clusters/demo-eks/access-entries/" + roleEsc + "/access-policies/" + polEsc
	req := httptest.NewRequest(http.MethodDelete, delPath, nil)
	SignRequestV4(req, nil, "AKIA123", "SEC", "us-east-1", "eks", time.Now().UTC())
	p, err := ClassifyRequest(req, nil)
	if err != nil {
		t.Fatalf("ClassifyRequest: %v", err)
	}
	if p.Operation != "DisassociateAccessPolicy" || p.Action != "eks:DisassociateAccessPolicy" {
		t.Fatalf("unexpected EKS op: %+v", p)
	}
	if !strings.Contains(p.ResourceARNs[0], "access-entry/demo-eks/arn:aws:iam::111111111111:role/EksOperator") {
		t.Fatalf("expected intact principalArn in resource ARN, got %+v", p.ResourceARNs)
	}

	// Build real aws eks get-token shaped presigned STS URL.
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	caller := &sts.CallerIdentity{AccessKeyID: "AKIAEXAMPLE", SecretAccessKey: "SECRETEXAMPLE"}
	buildPresigned := func(cluster string, ts time.Time) string {
		ad := ts.Format("20060102T150405Z")
		ds := ts.Format("20060102")
		q := url.Values{}
		q.Set("Action", "GetCallerIdentity")
		q.Set("Version", "2011-06-15")
		q.Set("X-Amz-Algorithm", "AWS4-HMAC-SHA256")
		q.Set("X-Amz-Credential", caller.AccessKeyID+"/"+ds+"/us-east-1/sts/aws4_request")
		q.Set("X-Amz-Date", ad)
		q.Set("X-Amz-Expires", "60")
		q.Set("X-Amz-SignedHeaders", "host;x-k8s-aws-id")
		canonReq := "GET\n/\n" + canonicalQuery(q) + "\nhost:sts.us-east-1.amazonaws.com\nx-k8s-aws-id:" + cluster + "\n\nhost;x-k8s-aws-id\n" + emptySHA256Hex
		sum := sha256.Sum256([]byte(canonReq))
		scope := ds + "/us-east-1/sts/aws4_request"
		s2s := "AWS4-HMAC-SHA256\n" + ad + "\n" + scope + "\n" + hex.EncodeToString(sum[:])
		kd := hmacSHA256([]byte("AWS4"+caller.SecretAccessKey), ds)
		kr := hmacSHA256(kd, "us-east-1")
		ks := hmacSHA256(kr, "sts")
		ksig := hmacSHA256(ks, "aws4_request")
		q.Set("X-Amz-Signature", hex.EncodeToString(hmacSHA256(ksig, s2s)))
		return "https://sts.us-east-1.amazonaws.com/?" + q.Encode()
	}

	valid := buildPresigned("demo-eks", now)
	if err := VerifyPresignedSTSURL(valid, "demo-eks", caller, now); err != nil {
		t.Fatalf("expected valid presigned URL accepted: %v", err)
	}
	if err := VerifyPresignedSTSURL(valid, "other-cluster", caller, now); err == nil {
		t.Fatalf("expected wrong cluster name rejected")
	}
	if err := VerifyPresignedSTSURL(valid, "demo-eks", caller, now.Add(5*time.Minute)); err == nil {
		t.Fatalf("expected expired presigned URL rejected")
	}
	badSecret := &sts.CallerIdentity{AccessKeyID: caller.AccessKeyID, SecretAccessKey: "WRONG"}
	if err := VerifyPresignedSTSURL(valid, "demo-eks", badSecret, now); err == nil {
		t.Fatalf("expected wrong secret rejected")
	}

	// Double-URI-encoded non-S3 path signature (botocore / AWS CLI v2 EKS AssociateAccessPolicy).
	doubleReq := httptest.NewRequest(http.MethodPost, "/clusters/demo-eks/access-entries/"+roleEsc+"/access-policies", strings.NewReader(`{}`))
	amzD := now.Format("20060102T150405Z")
	ds := now.Format("20060102")
	doubleReq.Header.Set("X-Amz-Date", amzD)
	pHash := sha256.Sum256([]byte(`{}`))
	pHex := hex.EncodeToString(pHash[:])
	doubleReq.Header.Set("X-Amz-Content-Sha256", pHex)
	canonDouble := "POST\n" + doubleEncodePath(doubleReq.URL.EscapedPath()) + "\n\nhost:" + doubleReq.Host + "\nx-amz-content-sha256:" + pHex + "\nx-amz-date:" + amzD + "\n\nhost;x-amz-content-sha256;x-amz-date\n" + pHex
	csum := sha256.Sum256([]byte(canonDouble))
	scope := ds + "/us-east-1/eks/aws4_request"
	stsStr := "AWS4-HMAC-SHA256\n" + amzD + "\n" + scope + "\n" + hex.EncodeToString(csum[:])
	kd := hmacSHA256([]byte("AWS4"+caller.SecretAccessKey), ds)
	kr := hmacSHA256(kd, "us-east-1")
	ks := hmacSHA256(kr, "eks")
	ksig := hmacSHA256(ks, "aws4_request")
	doubleReq.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+caller.AccessKeyID+"/"+scope+", SignedHeaders=host;x-amz-content-sha256;x-amz-date, Signature="+hex.EncodeToString(hmacSHA256(ksig, stsStr)))
	if err := VerifySigV4(doubleReq, []byte(`{}`), caller); err != nil {
		t.Fatalf("expected double-encoded non-S3 SigV4 accepted: %v", err)
	}
	_ = amzDate
	_ = dateStamp
}

func TestWriteServiceProtocolErrorAndUnsignedWebIdentity(t *testing.T) {
	// 1. Protocol error envelopes match AWS CLI v2 parsers.
	cases := []struct {
		service, protocol, code, wantSub, wantCT string
	}{
		{"ec2", "query", "UnauthorizedOperation", "<Response><Errors><Error><Code>UnauthorizedOperation</Code>", "application/xml"},
		{"iam", "query", "AccessDenied", "<ErrorResponse><Error><Type>Sender</Type><Code>AccessDenied</Code>", "application/xml"},
		{"s3", "rest-xml", "AccessDenied", "<Error><Code>AccessDenied</Code>", "application/xml"},
		{"controltower", "rest-json", "AccessDeniedException", `"__type":"AccessDeniedException"`, "application/json"},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		writeServiceProtocolError(rec, tc.service, tc.protocol, http.StatusForbidden, tc.code, "denied <msg>")
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), tc.wantSub) || !strings.Contains(rec.Header().Get("Content-Type"), tc.wantCT) {
			t.Fatalf("writeServiceProtocolError(%s,%s) = code=%d ct=%q body=%s", tc.service, tc.protocol, rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
		}
		if tc.protocol == "rest-json" && rec.Header().Get("X-Amzn-Errortype") != tc.code {
			t.Fatalf("expected X-Amzn-Errortype=%s, got %q", tc.code, rec.Header().Get("X-Amzn-Errortype"))
		}
	}

	// 2. Unsigned sts:AssumeRoleWithWebIdentity is dispatched through STS (not blocked by SigV4).
	gw, _, sess, _, iamStore, _ := setupTestGateway(t)
	ctx := context.Background()
	oidcARN, err := iamStore.CreateOIDCProvider(ctx, sess.ID, "111111111111", "https://token.actions.githubusercontent.com", []string{"sts.amazonaws.com"}, []string{"aa"})
	if err != nil {
		t.Fatalf("CreateOIDCProvider: %v", err)
	}
	roleARN, err := iamStore.CreateRole(ctx, sess.ID, "111111111111", "WebIdRole", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"Federated": oidcARN},
			Action:    iam.StringOrSlice{"sts:AssumeRoleWithWebIdentity"},
		}},
	})
	if err != nil {
		t.Fatalf("CreateRole: %v", err)
	}
	jwt := "eyJhbGciOiJub25lIn0." + base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"iss":"https://token.actions.githubusercontent.com","sub":"repo","aud":"sts.amazonaws.com","exp":%d}`, time.Now().UTC().Add(time.Hour).Unix()))) + ".sig"
	form := url.Values{"Action": {"AssumeRoleWithWebIdentity"}, "RoleArn": {roleARN}, "RoleSessionName": {"gh"}, "WebIdentityToken": {jwt}}.Encode()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "assumed-role/WebIdRole/gh") {
		t.Fatalf("unsigned AssumeRoleWithWebIdentity POST failed: %d %s", rec.Code, rec.Body.String())
	}

	// GET query string form also bypasses SigV4.
	getReq := httptest.NewRequest(http.MethodGet, "/?"+form, nil)
	getRec := httptest.NewRecorder()
	gw.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK || !strings.Contains(getRec.Body.String(), "assumed-role/WebIdRole/gh") {
		t.Fatalf("unsigned AssumeRoleWithWebIdentity GET failed: %d %s", getRec.Code, getRec.Body.String())
	}
}

func TestInternalGatewayAuthenticatesVPCEAndRealSourceIPHeaders(t *testing.T) {
	gw, _, sess, caller, _, _ := setupTestGateway(t)
	gw.cfg.TrustInternalVPCE = true
	gw.SetTunnelTokenFunc(func(sid string) string {
		if sid == sess.ID {
			return "tunnel-secret-xyz"
		}
		return ""
	})
	var gotVpce, gotIP string
	gw.RegisterService("s3", handlerFunc(func(w http.ResponseWriter, r *http.Request, p *ParsedRequest, _ *sts.CallerIdentity) bool {
		gotVpce = p.Context["aws:SourceVpce"]
		gotIP = p.Context["aws:SourceIp"]
		w.WriteHeader(http.StatusOK)
		return true
	}))

	// 1. Missing tunnel token with X-Arena-Source-Vpce -> 403 AccessDenied.
	reqNoTok := httptest.NewRequest(http.MethodGet, "/ok-bucket/obj", nil)
	SignRequestV4(reqNoTok, nil, caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "s3", time.Now().UTC())
	reqNoTok.Header.Set("X-Arena-Source-Vpce", "vpce-123")
	recNoTok := httptest.NewRecorder()
	gw.ServeHTTP(recNoTok, reqNoTok)
	if recNoTok.Code != http.StatusForbidden || !strings.Contains(recNoTok.Body.String(), "AccessDenied") {
		t.Fatalf("expected 403 AccessDenied without tunnel token, got %d: %s", recNoTok.Code, recNoTok.Body.String())
	}

	// 2. Wrong tunnel token with X-Arena-Real-Source-IP -> 403 AccessDenied.
	reqBadTok := httptest.NewRequest(http.MethodGet, "/ok-bucket/obj", nil)
	SignRequestV4(reqBadTok, nil, caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "s3", time.Now().UTC())
	reqBadTok.Header.Set("X-Arena-Real-Source-IP", "10.0.1.50")
	reqBadTok.Header.Set("X-Arena-Tunnel-Token", "wrong-token")
	recBadTok := httptest.NewRecorder()
	gw.ServeHTTP(recBadTok, reqBadTok)
	if recBadTok.Code != http.StatusForbidden {
		t.Fatalf("expected 403 with wrong tunnel token, got %d: %s", recBadTok.Code, recBadTok.Body.String())
	}

	// 3. Valid tunnel token -> trusts X-Arena-Source-Vpce and unmapped X-Arena-Real-Source-IP.
	reqOK := httptest.NewRequest(http.MethodGet, "/ok-bucket/obj", nil)
	reqOK.RemoteAddr = "172.30.0.9:50000"
	SignRequestV4(reqOK, nil, caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "s3", time.Now().UTC())
	reqOK.Header.Set("X-Arena-Source-Vpce", "vpce-123")
	reqOK.Header.Set("X-Arena-Real-Source-IP", "::ffff:10.0.1.50")
	reqOK.Header.Set("X-Arena-Tunnel-Token", "tunnel-secret-xyz")
	recOK := httptest.NewRecorder()
	gw.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK || gotVpce != "vpce-123" || gotIP != "10.0.1.50" {
		t.Fatalf("expected 200 with vpce-123 & 10.0.1.50, got code=%d vpce=%q ip=%q", recOK.Code, gotVpce, gotIP)
	}
}
