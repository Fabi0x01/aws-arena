package cloudhsmv2

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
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

func selfSignedPEM(t *testing.T, cn string) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func TestCloudHSMLifecycleAndCSRInit(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "hsm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	ec2Store := ec2cp.NewStore(d)
	_ = ec2Store.Put(context.Background(), "s1", "111111111111", "us-east-1", "subnet", "subnet-1", ec2cp.Subnet{
		ID: "subnet-1", VpcID: "vpc-abc", AccountID: "111111111111", Region: "us-east-1", CidrBlock: "10.20.1.0/24", AvailabilityZone: "us-east-1a",
	})

	svc := NewService(d, ec2Store)
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}

	call := func(op string, body map[string]any) (int, map[string]any) {
		raw, _ := json.Marshal(body)
		rr := httptest.NewRecorder()
		p := &gateway.ParsedRequest{Service: "cloudhsmv2", Operation: op, Region: "us-east-1", RawBody: raw}
		if !svc.HandleAWS(rr, httptest.NewRequest(http.MethodPost, "/", nil), p, caller) {
			t.Fatalf("%s not handled", op)
		}
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return rr.Code, out
	}

	code, created := call("CreateCluster", map[string]any{"HsmType": "hsm2m.medium", "SubnetIds": []string{"subnet-1"}})
	if code != 200 {
		t.Fatalf("CreateCluster failed: %d %+v", code, created)
	}
	cluster := created["Cluster"].(map[string]any)
	cid := cluster["ClusterId"].(string)
	if cluster["VpcId"] != "vpc-abc" || cluster["State"] != "UNINITIALIZED" {
		t.Fatalf("unexpected cluster: %+v", cluster)
	}
	csr := cluster["Certificates"].(map[string]any)["ClusterCsr"].(string)
	if !strings.Contains(csr, "BEGIN CERTIFICATE REQUEST") {
		t.Fatalf("expected real PEM CSR, got %q", csr)
	}

	code, hsmRes := call("CreateHsm", map[string]any{"ClusterId": cid, "AvailabilityZone": "us-east-1a"})
	if code != 200 {
		t.Fatalf("CreateHsm failed: %d %+v", code, hsmRes)
	}
	ip := hsmRes["Hsm"].(map[string]any)["EniIp"].(string)
	if !strings.HasPrefix(ip, "10.20.1.") {
		t.Fatalf("expected IP allocated from subnet CIDR, got %s", ip)
	}

	// Invalid PEM rejected
	if code, _ = call("InitializeCluster", map[string]any{"ClusterId": cid, "SignedCert": "nope", "TrustAnchor": "nope"}); code != 400 {
		t.Fatalf("expected 400 on invalid PEM, got %d", code)
	}

	// Mismatched/untrusted cert vs trust anchor rejected
	certA := selfSignedPEM(t, cid)
	certB := selfSignedPEM(t, "other-untrusted-ca")
	if code, _ = call("InitializeCluster", map[string]any{"ClusterId": cid, "SignedCert": certA, "TrustAnchor": certB}); code != 400 {
		t.Fatalf("expected 400 on mismatched cert/trust anchor, got %d", code)
	}

	// Real CA-signed leaf chain succeeds
	caKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(10),
		Subject:               pkix.Name{CommonName: "Arena HSM Root CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	caDER, _ := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	caCert, _ := x509.ParseCertificate(caDER)
	caPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}))
	leafKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(11),
		Subject:      pkix.Name{CommonName: cid},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
	}
	leafDER, _ := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	leafPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}))
	if code, initRes := call("InitializeCluster", map[string]any{"ClusterId": cid, "SignedCert": leafPEM, "TrustAnchor": caPEM}); code != 200 || initRes["State"] != "ACTIVE" {
		t.Fatalf("expected ACTIVE after CA-signed chain init, got %d %+v", code, initRes)
	}

	_, bkps := call("DescribeBackups", map[string]any{})
	if len(bkps["Backups"].([]any)) != 1 {
		t.Fatalf("expected initial backup created on init, got %+v", bkps)
	}
}
