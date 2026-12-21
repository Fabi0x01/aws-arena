package route53

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func makeTestSelfSignedPEM(t *testing.T, cn string) (certPEM, keyPEM string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: cn},
		DNSNames:     []string{cn},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, _ := x509.MarshalECPrivateKey(priv)
	certPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	keyPEM = string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
	return certPEM, keyPEM
}

func TestACMPrivateCAImportListOverlayAndCustomDomain(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "acm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	store := ec2cp.NewStore(d)
	svc := NewService(store)
	ctx := context.Background()
	sid, acct := "s-acm", "111111111111"
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: acct}

	leafPEM, leafKey := makeTestSelfSignedPEM(t, "priv.internal")
	svc.SetPrivateCAIssuer(func(_ context.Context, _, _, _, _, domain string, _ []string) (string, string, string, string, error) {
		return leafPEM, "CHAIN-PEM", leafKey, "ab12", nil
	})
	h := svc.ACMHandler()
	call := func(op, body string) (int, string) {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		rr := httptest.NewRecorder()
		h.HandleAWS(rr, req, &gateway.ParsedRequest{Service: "acm", Operation: op, Region: "us-east-1", RawBody: []byte(body)}, caller)
		return rr.Code, rr.Body.String()
	}

	// Private CA issuance via RequestCertificate.
	code, resp := call("RequestCertificate", `{"DomainName":"priv.internal","CertificateAuthorityArn":"arn:aws:acm-pca:us-east-1:111111111111:certificate-authority/ca-1"}`)
	if code != 200 || !strings.Contains(resp, "arn:aws:acm:") {
		t.Fatalf("RequestCertificate Private CA failed: %d %s", code, resp)
	}
	var reqRes struct {
		CertificateArn string `json:"CertificateArn"`
	}
	_ = json.Unmarshal([]byte(resp), &reqRes)
	if gcode, gresp := call("GetCertificate", `{"CertificateArn":"`+reqRes.CertificateArn+`"}`); gcode != 200 || !strings.Contains(gresp, "CHAIN-PEM") {
		t.Fatalf("GetCertificate failed: %d %s", gcode, gresp)
	}

	// ImportCertificate + SNI TLS lookup.
	impCert, impKey := makeTestSelfSignedPEM(t, "custom.example.com")
	impReq, _ := json.Marshal(map[string]string{"Certificate": impCert, "PrivateKey": impKey})
	if icode, iresp := call("ImportCertificate", string(impReq)); icode != 200 || !strings.Contains(iresp, "CertificateArn") {
		t.Fatalf("ImportCertificate failed: %d %s", icode, iresp)
	}
	if _, ok := svc.GetIssuedTLSCertificate(sid, "custom.example.com"); !ok {
		t.Fatalf("expected GetIssuedTLSCertificate to return imported cert for custom.example.com")
	}

	// ListCertificates overlay includes locally issued PRIVATE and IMPORTED certs.
	out := TransformACMResponse(ctx, svc, &gateway.ParsedRequest{Service: "acm", Operation: "ListCertificates"}, sid, acct, 200, []byte(`{"CertificateSummaryList":[]}`))
	if !strings.Contains(string(out), "priv.internal") || !strings.Contains(string(out), "custom.example.com") {
		t.Fatalf("expected both certs in ListCertificates overlay, got %s", string(out))
	}

	// Custom domain routing lookup resolves Route 53 Alias -> ALB ingress host.
	_ = store.Put(ctx, sid, acct, "global", zoneKind, "ZPUB", HostedZone{
		ID: "ZPUB", AccountID: acct, Name: "example.com.",
		Records: []RecordSet{{Name: "app.example.com.", Type: "A", AliasTarget: &AliasTarget{DNSName: "web.alb.ingress.localhost"}}},
	})
	if target, ok := svc.ResolveCustomDomainTarget(ctx, sid, "app.example.com"); !ok || target != "web.alb.ingress.localhost" {
		t.Fatalf("expected app.example.com -> web.alb.ingress.localhost, got %q ok=%v", target, ok)
	}
}
