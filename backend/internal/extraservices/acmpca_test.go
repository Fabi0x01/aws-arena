package extraservices

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestACMPCACSRSigningRevocationAndCRL(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "pca.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc := NewService(NewStore(store))
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}

	call := func(op string, body map[string]any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		p := &gateway.ParsedRequest{Service: "acm-pca", Operation: op, Region: "us-east-1", RawBody: raw}
		rr := httptest.NewRecorder()
		if !svc.HandleAWS(rr, httptest.NewRequest(http.MethodPost, "/", nil), p, caller) {
			t.Fatalf("op %s not handled", op)
		}
		return rr
	}

	// Create CA with Subject
	cr := call("CreateCertificateAuthority", map[string]any{
		"CertificateAuthorityType": "ROOT",
		"CertificateAuthorityConfiguration": map[string]any{
			"KeyAlgorithm":     "EC_prime256v1",
			"SigningAlgorithm": "SHA256WITHECDSA",
			"Subject": map[string]any{
				"CommonName":   "Arena Test Root CA",
				"Organization": "AWS Arena",
				"Country":      "US",
			},
		},
	})
	if cr.Code != http.StatusOK {
		t.Fatalf("CreateCA failed: %d %s", cr.Code, cr.Body.String())
	}
	var caRes struct {
		CertificateAuthorityArn string `json:"CertificateAuthorityArn"`
	}
	_ = json.Unmarshal(cr.Body.Bytes(), &caRes)

	// Describe CA must NOT leak _caKeyPem
	dr := call("DescribeCertificateAuthority", map[string]any{"CertificateAuthorityArn": caRes.CertificateAuthorityArn})
	if strings.Contains(dr.Body.String(), "_caKeyPem") || !strings.Contains(dr.Body.String(), "Arena Test Root CA") {
		t.Fatalf("unexpected DescribeCA output: %s", dr.Body.String())
	}

	// Fetch CA certificate PEM
	caCertResp := call("GetCertificateAuthorityCertificate", map[string]any{"CertificateAuthorityArn": caRes.CertificateAuthorityArn})
	var caCertJSON struct{ Certificate string }
	_ = json.Unmarshal(caCertResp.Body.Bytes(), &caCertJSON)
	caBlk, _ := pem.Decode([]byte(caCertJSON.Certificate))
	caCert, err := x509.ParseCertificate(caBlk.Bytes)
	if err != nil {
		t.Fatalf("parse CA cert: %v", err)
	}

	// Generate leaf CSR with SANs
	leafKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	csrDER, _ := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject:  pkix.Name{CommonName: "api.internal"},
		DNSNames: []string{"api.internal", "svc.internal"},
	}, leafKey)
	csrPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER}))

	// Issue real signed leaf certificate
	ir := call("IssueCertificate", map[string]any{
		"CertificateAuthorityArn": caRes.CertificateAuthorityArn,
		"Csr":                     csrPEM,
		"Validity":                map[string]any{"Value": 90, "Type": "DAYS"},
	})
	if ir.Code != http.StatusOK {
		t.Fatalf("IssueCertificate failed: %d %s", ir.Code, ir.Body.String())
	}
	var issRes struct{ CertificateArn string }
	_ = json.Unmarshal(ir.Body.Bytes(), &issRes)

	gr := call("GetCertificate", map[string]any{"CertificateArn": issRes.CertificateArn})
	var gotCert struct {
		Certificate string
		Serial      string
	}
	_ = json.Unmarshal(gr.Body.Bytes(), &gotCert)
	leafBlk, _ := pem.Decode([]byte(gotCert.Certificate))
	leafCert, err := x509.ParseCertificate(leafBlk.Bytes)
	if err != nil {
		t.Fatalf("parse leaf cert: %v", err)
	}
	if err := leafCert.CheckSignatureFrom(caCert); err != nil {
		t.Fatalf("leaf certificate not signed by CA: %v", err)
	}
	if len(leafCert.DNSNames) != 2 || leafCert.DNSNames[1] != "svc.internal" {
		t.Fatalf("expected SANs preserved, got %v", leafCert.DNSNames)
	}

	// Revoke leaf and verify signed CRL
	rv := call("RevokeCertificate", map[string]any{
		"CertificateAuthorityArn": caRes.CertificateAuthorityArn,
		"CertificateSerial":       gotCert.Serial,
		"RevocationReason":        "KEY_COMPROMISE",
	})
	if rv.Code != http.StatusOK {
		t.Fatalf("RevokeCertificate failed: %d %s", rv.Code, rv.Body.String())
	}
	crlResp := call("GetCrl", map[string]any{"CertificateAuthorityArn": caRes.CertificateAuthorityArn})
	var crlJSON struct {
		Crl          string
		RevokedCount int
	}
	_ = json.Unmarshal(crlResp.Body.Bytes(), &crlJSON)
	if crlJSON.RevokedCount != 1 {
		t.Fatalf("expected 1 revoked cert in CRL, got %d", crlJSON.RevokedCount)
	}
	crlBlk, _ := pem.Decode([]byte(crlJSON.Crl))
	crl, err := x509.ParseRevocationList(crlBlk.Bytes)
	if err != nil {
		t.Fatalf("parse CRL: %v", err)
	}
	if err := crl.CheckSignatureFrom(caCert); err != nil {
		t.Fatalf("CRL not signed by CA: %v", err)
	}

	// IssueLeafForACM helper
	acmPEM, _, acmKey, _, err := svc.IssueLeafForACM(context.Background(), "s1", "111111111111", "us-east-1", caRes.CertificateAuthorityArn, "app.internal", []string{"www.app.internal"})
	if err != nil || !strings.Contains(acmPEM, "BEGIN CERTIFICATE") || !strings.Contains(acmKey, "BEGIN PRIVATE KEY") {
		t.Fatalf("IssueLeafForACM failed: err=%v", err)
	}

	// Disable CA blocks issuance
	up := call("UpdateCertificateAuthority", map[string]any{"CertificateAuthorityArn": caRes.CertificateAuthorityArn, "Status": "DISABLED"})
	if up.Code != http.StatusOK {
		t.Fatalf("UpdateCA failed: %d", up.Code)
	}
	if _, _, _, _, err := svc.IssueLeafForACM(context.Background(), "s1", "111111111111", "us-east-1", caRes.CertificateAuthorityArn, "blocked.internal", nil); err == nil {
		t.Fatalf("expected disabled CA to reject issuance")
	}
}
