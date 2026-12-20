package gateway

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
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

	// Verify SANs cover virtual-hosted S3 hostnames and localhost/127.0.0.1/::1.
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatalf("ParseCertificate: %v", err)
	}
	for _, host := range []string{"127.0.0.1", "::1", "localhost", "api.localhost", "my-bucket.s3.localhost", "my-bucket.s3.us-east-1.localhost", "my-bucket.s3.amazonaws.com"} {
		if _, err := leaf.Verify(x509.VerifyOptions{DNSName: host, Roots: pool}); err != nil {
			t.Errorf("leaf cert does not verify for %q: %v", host, err)
		}
	}
}
