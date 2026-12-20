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
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestEnsureLocalTLSGeneratesValidCertsAndReuses(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tls")

	certPath, keyPath, caPath, err := EnsureLocalTLS(dir)
	if err != nil {
		t.Fatalf("EnsureLocalTLS first call: %v", err)
	}
	caKeyPath := filepath.Join(dir, "ca-key.pem")

	for _, kp := range []string{keyPath, caKeyPath} {
		fi, err := os.Stat(kp)
		if err != nil {
			t.Fatalf("stat %s: %v", kp, err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode = %o, want 0600", kp, fi.Mode().Perm())
		}
	}
	for _, cp := range []string{certPath, caPath} {
		fi, err := os.Stat(cp)
		if err != nil {
			t.Fatalf("stat %s: %v", cp, err)
		}
		if fi.Mode().Perm() != 0o644 {
			t.Fatalf("%s mode = %o, want 0644", cp, fi.Mode().Perm())
		}
	}

	origCert, _ := os.ReadFile(certPath)
	origKey, _ := os.ReadFile(keyPath)
	origCA, _ := os.ReadFile(caPath)

	// Second call must reuse existing valid CA and server cert.
	certPath2, keyPath2, caPath2, err := EnsureLocalTLS(dir)
	if err != nil {
		t.Fatalf("EnsureLocalTLS second call: %v", err)
	}
	if certPath2 != certPath || keyPath2 != keyPath || caPath2 != caPath {
		t.Fatalf("paths changed on reuse")
	}
	gotCert, _ := os.ReadFile(certPath2)
	gotKey, _ := os.ReadFile(keyPath2)
	gotCA, _ := os.ReadFile(caPath2)
	if !bytes.Equal(origCert, gotCert) || !bytes.Equal(origKey, gotKey) || !bytes.Equal(origCA, gotCA) {
		t.Fatal("expected EnsureLocalTLS to reuse existing certs idempotently")
	}

	// Verify real HTTPS handshake against generated cert using generated CA pool.
	pair, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		t.Fatalf("LoadX509KeyPair: %v", err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("tls-ok"))
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	srv.StartTLS()
	defer srv.Close()

	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(origCA) {
		t.Fatal("failed to append CA PEM to pool")
	}

	client := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: pool},
		},
	}
	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatalf("HTTPS GET failed: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || string(body) != "tls-ok" {
		t.Fatalf("unexpected HTTPS response: %d %q", resp.StatusCode, string(body))
	}

	// Verify SANs cover virtual-hosted S3 hostnames across regions and localhost/127.0.0.1/::1.
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatalf("ParseCertificate: %v", err)
	}
	for _, host := range []string{
		"127.0.0.1", "::1", "localhost", "api.localhost",
		"my-bucket.s3.localhost",
		"my-bucket.s3.us-east-1.localhost",
		"mybucket.s3.us-west-2.localhost",
		"mybucket.s3.eu-central-1.localhost",
		"mybucket.s3.ap-southeast-2.amazonaws.com",
		"my-bucket.s3.amazonaws.com",
	} {
		if _, err := leaf.Verify(x509.VerifyOptions{DNSName: host, Roots: pool}); err != nil {
			t.Errorf("leaf cert does not verify for %q: %v", host, err)
		}
	}

	// Verify real TLS handshake against mybucket.s3.us-west-2.localhost.
	dialAddr := srv.Listener.Addr().String()
	vhClient := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: "mybucket.s3.us-west-2.localhost"},
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, dialAddr)
			},
		},
	}
	vhResp, err := vhClient.Get("https://mybucket.s3.us-west-2.localhost/")
	if err != nil {
		t.Fatalf("HTTPS GET mybucket.s3.us-west-2.localhost failed: %v", err)
	}
	defer vhResp.Body.Close()
	if vhResp.StatusCode != http.StatusOK {
		t.Fatalf("unexpected vhost HTTPS status: %d", vhResp.StatusCode)
	}
}

func TestEnsureLocalTLSRegeneratesStaleCertMissingRegionalSAN(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tls-stale")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	now := time.Now().UTC()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ca key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Stale CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(5, 0, 0),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("ca cert: %v", err)
	}
	caCert, _ := x509.ParseCertificate(caDER)
	srvKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	// Missing *.s3.us-west-2.localhost and other regional SANs.
	srvTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.AddDate(1, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost", "*.localhost", "*.s3.localhost", "*.s3.us-east-1.localhost", "*.s3.amazonaws.com"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	srvDER, err := x509.CreateCertificate(rand.Reader, srvTmpl, caCert, &srvKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("srv cert: %v", err)
	}
	caKeyDER, _ := x509.MarshalECPrivateKey(caKey)
	srvKeyDER, _ := x509.MarshalECPrivateKey(srvKey)
	_ = writePEMFile(filepath.Join(dir, "ca.pem"), "CERTIFICATE", caDER, 0o644)
	_ = writePEMFile(filepath.Join(dir, "ca-key.pem"), "EC PRIVATE KEY", caKeyDER, 0o600)
	_ = writePEMFile(filepath.Join(dir, "server.pem"), "CERTIFICATE", srvDER, 0o644)
	_ = writePEMFile(filepath.Join(dir, "server-key.pem"), "EC PRIVATE KEY", srvKeyDER, 0o600)

	stalePEM, _ := os.ReadFile(filepath.Join(dir, "server.pem"))
	certPath, keyPath, caPath, err := EnsureLocalTLS(dir)
	if err != nil {
		t.Fatalf("EnsureLocalTLS: %v", err)
	}
	newPEM, _ := os.ReadFile(certPath)
	if bytes.Equal(stalePEM, newPEM) {
		t.Fatal("expected EnsureLocalTLS to regenerate stale cert missing *.s3.us-west-2.localhost")
	}
	pair, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		t.Fatalf("LoadX509KeyPair: %v", err)
	}
	leaf, _ := x509.ParseCertificate(pair.Certificate[0])
	caPEM, _ := os.ReadFile(caPath)
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)
	if _, err := leaf.Verify(x509.VerifyOptions{DNSName: "mybucket.s3.us-west-2.localhost", Roots: pool}); err != nil {
		t.Fatalf("regenerated cert failed to verify mybucket.s3.us-west-2.localhost: %v", err)
	}
}
