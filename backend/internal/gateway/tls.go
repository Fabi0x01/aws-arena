package gateway

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"
)

var canonicalAWSRegions = []string{
	"us-east-1", "us-east-2", "us-west-1", "us-west-2",
	"af-south-1",
	"ap-east-1", "ap-south-1", "ap-south-2",
	"ap-southeast-1", "ap-southeast-2", "ap-southeast-3", "ap-southeast-4",
	"ap-northeast-1", "ap-northeast-2", "ap-northeast-3",
	"ca-central-1", "ca-west-1",
	"eu-central-1", "eu-central-2",
	"eu-west-1", "eu-west-2", "eu-west-3",
	"eu-south-1", "eu-south-2", "eu-north-1",
	"il-central-1",
	"me-south-1", "me-central-1",
	"sa-east-1",
}

var localTLSDNSNames = buildLocalTLSDNSNames()

var localTLSCheckHosts = buildLocalTLSCheckHosts()

func buildLocalTLSDNSNames() []string {
	names := make([]string, 0, 4+2*len(canonicalAWSRegions))
	names = append(names,
		"localhost",
		"*.localhost",
		"*.s3.localhost",
		"*.s3.amazonaws.com",
	)
	for _, r := range canonicalAWSRegions {
		names = append(names, "*.s3."+r+".localhost", "*.s3."+r+".amazonaws.com")
	}
	return names
}

func buildLocalTLSCheckHosts() []string {
	hosts := make([]string, 0, 6+2*len(canonicalAWSRegions))
	hosts = append(hosts,
		"127.0.0.1",
		"::1",
		"localhost",
		"api.localhost",
		"bucket.s3.localhost",
		"bucket.s3.amazonaws.com",
	)
	for _, r := range canonicalAWSRegions {
		hosts = append(hosts, "bucket.s3."+r+".localhost", "bucket.s3."+r+".amazonaws.com")
	}
	return hosts
}

var localTLSIPs = []net.IP{
	net.ParseIP("127.0.0.1"),
	net.ParseIP("::1"),
}

// EnsureLocalTLS loads existing valid local CA and leaf TLS certificates from dir,
// or generates a fresh ECDSA P-256 CA (10y) and server certificate (2y) signed by that CA.
// Private keys are written with mode 0600 and public certificates with mode 0644.
func EnsureLocalTLS(dir string) (certPath, keyPath, caCertPath string, err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", "", fmt.Errorf("create TLS dir %s: %w", dir, err)
	}
	caCertPath = filepath.Join(dir, "ca.pem")
	caKeyPath := filepath.Join(dir, "ca-key.pem")
	certPath = filepath.Join(dir, "server.pem")
	keyPath = filepath.Join(dir, "server-key.pem")

	if existingTLSValid(caCertPath, caKeyPath, certPath, keyPath) {
		_ = os.Chmod(caKeyPath, 0o600)
		_ = os.Chmod(keyPath, 0o600)
		return certPath, keyPath, caCertPath, nil
	}

	now := time.Now().UTC()

	// Generate local ECDSA P-256 CA (10-year validity).
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", "", fmt.Errorf("generate CA key: %w", err)
	}
	caSerial, err := randSerial()
	if err != nil {
		return "", "", "", err
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          caSerial,
		Subject:               pkix.Name{CommonName: "AWS Arena Local CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return "", "", "", fmt.Errorf("create CA cert: %w", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		return "", "", "", fmt.Errorf("parse CA cert: %w", err)
	}

	// Generate leaf server cert signed by local CA (2-year validity).
	serverKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", "", fmt.Errorf("generate server key: %w", err)
	}
	serverSerial, err := randSerial()
	if err != nil {
		return "", "", "", err
	}
	serverTmpl := &x509.Certificate{
		SerialNumber: serverSerial,
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.AddDate(2, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     localTLSDNSNames,
		IPAddresses:  localTLSIPs,
	}
	serverDER, err := x509.CreateCertificate(rand.Reader, serverTmpl, caCert, &serverKey.PublicKey, caKey)
	if err != nil {
		return "", "", "", fmt.Errorf("create server cert: %w", err)
	}

	if err := writePEMFile(caCertPath, "CERTIFICATE", caDER, 0o644); err != nil {
		return "", "", "", err
	}
	caKeyDER, err := x509.MarshalECPrivateKey(caKey)
	if err != nil {
		return "", "", "", fmt.Errorf("marshal CA key: %w", err)
	}
	if err := writePEMFile(caKeyPath, "EC PRIVATE KEY", caKeyDER, 0o600); err != nil {
		return "", "", "", err
	}
	if err := writePEMFile(certPath, "CERTIFICATE", serverDER, 0o644); err != nil {
		return "", "", "", err
	}
	serverKeyDER, err := x509.MarshalECPrivateKey(serverKey)
	if err != nil {
		return "", "", "", fmt.Errorf("marshal server key: %w", err)
	}
	if err := writePEMFile(keyPath, "EC PRIVATE KEY", serverKeyDER, 0o600); err != nil {
		return "", "", "", err
	}

	return certPath, keyPath, caCertPath, nil
}

func existingTLSValid(caCertPath, caKeyPath, certPath, keyPath string) bool {
	caPEM, err := os.ReadFile(caCertPath)
	if err != nil {
		return false
	}
	if _, err := tls.LoadX509KeyPair(caCertPath, caKeyPath); err != nil {
		return false
	}
	pair, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil || len(pair.Certificate) == 0 {
		return false
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return false
	}
	now := time.Now().UTC()
	if now.Before(leaf.NotBefore) || now.Add(24*time.Hour).After(leaf.NotAfter) {
		return false
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return false
	}
	for _, h := range localTLSCheckHosts {
		if _, err := leaf.Verify(x509.VerifyOptions{DNSName: h, Roots: pool, CurrentTime: now}); err != nil {
			return false
		}
	}
	return true
}

func randSerial() (*big.Int, error) {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	n, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return nil, fmt.Errorf("generate certificate serial: %w", err)
	}
	return n, nil
}

func writePEMFile(path, pemType string, der []byte, mode os.FileMode) error {
	data := pem.EncodeToMemory(&pem.Block{Type: pemType, Bytes: der})
	if err := os.WriteFile(path, data, mode); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := os.Chmod(path, mode); err != nil {
		return fmt.Errorf("chmod %s: %w", path, err)
	}
	return nil
}
