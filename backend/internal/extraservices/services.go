package extraservices

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindACMPCA     = "acmpca_ca"
	kindACMPCACert = "acmpca_cert"
)

type Service struct {
	store *Store
}

func NewService(store *Store) *Service { return &Service{store: store} }

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || s.store == nil {
		return false
	}
	if p.Service == "acm-pca" {
		return s.handleACMPCA(w, r, p, caller)
	}
	return false
}

func (s *Service) handleACMPCA(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, c *sts.CallerIdentity) bool {
	ctx, sid, acct, reg := r.Context(), c.SessionID, c.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	switch p.Operation {
	case "CreateCertificateAuthority":
		var req struct {
			CertificateAuthorityType string `json:"CertificateAuthorityType"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		id := randHex(12)
		arn := fmt.Sprintf("arn:aws:acm-pca:%s:%s:certificate-authority/%s", reg, acct, id)
		// Generate real self-signed ECDSA P-256 CA certificate.
		key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		tmpl := &x509.Certificate{
			SerialNumber:          big.NewInt(1),
			Subject:               pkix.Name{CommonName: "AWS Arena Private CA " + id[:6]},
			NotBefore:             time.Now().Add(-time.Hour),
			NotAfter:              time.Now().Add(365 * 24 * time.Hour),
			IsCA:                  true,
			BasicConstraintsValid: true,
			KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		}
		der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		caPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
		rec := map[string]any{"Arn": arn, "Type": req.CertificateAuthorityType, "Status": "ACTIVE", "_caPem": caPEM}
		_ = s.store.Put(ctx, sid, acct, reg, kindACMPCA, arn, rec)
		writeJSON11(w, http.StatusOK, map[string]any{"CertificateAuthorityArn": arn})
		return true
	case "ListCertificateAuthorities":
		list, _ := ListTyped[map[string]any](ctx, s.store, sid, acct, reg, kindACMPCA)
		writeJSON11(w, http.StatusOK, map[string]any{"CertificateAuthorities": list})
		return true
	case "DescribeCertificateAuthority":
		var req struct{ CertificateAuthorityArn string }
		_ = json.Unmarshal(p.RawBody, &req)
		var rec map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindACMPCA, req.CertificateAuthorityArn, &rec); !ok {
			writeErr(w, http.StatusBadRequest, "ResourceNotFoundException", "CA not found")
			return true
		}
		writeJSON11(w, http.StatusOK, map[string]any{"CertificateAuthority": rec})
		return true
	case "IssueCertificate":
		var req struct{ CertificateAuthorityArn string }
		_ = json.Unmarshal(p.RawBody, &req)
		var ca map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindACMPCA, req.CertificateAuthorityArn, &ca); !ok {
			writeErr(w, http.StatusBadRequest, "ResourceNotFoundException", "CA not found")
			return true
		}
		certARN := req.CertificateAuthorityArn + "/certificate/" + randHex(12)
		_ = s.store.Put(ctx, sid, acct, reg, kindACMPCACert, certARN, map[string]any{"Certificate": ca["_caPem"], "CertificateChain": ca["_caPem"]})
		writeJSON11(w, http.StatusOK, map[string]any{"CertificateArn": certARN})
		return true
	case "GetCertificate":
		var req struct{ CertificateArn string }
		_ = json.Unmarshal(p.RawBody, &req)
		var cert map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindACMPCACert, req.CertificateArn, &cert); !ok {
			writeErr(w, http.StatusBadRequest, "ResourceNotFoundException", "Cert not found")
			return true
		}
		writeJSON11(w, http.StatusOK, cert)
		return true
	case "DeleteCertificateAuthority":
		var req struct{ CertificateAuthorityArn string }
		_ = json.Unmarshal(p.RawBody, &req)
		_ = s.store.Delete(ctx, sid, acct, reg, kindACMPCA, req.CertificateAuthorityArn)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true
	}
	return false
}

// EvaluateRCP checks whether a Resource Control Policy JSON denies an action on a resource.
func EvaluateRCP(rcpJSON, action string) bool {
	if strings.TrimSpace(rcpJSON) == "" {
		return true
	}
	var doc struct {
		Statement []struct {
			Effect string `json:"Effect"`
			Action any    `json:"Action"`
		} `json:"Statement"`
	}
	if json.Unmarshal([]byte(rcpJSON), &doc) != nil {
		return true
	}
	for _, st := range doc.Statement {
		if !strings.EqualFold(st.Effect, "Deny") {
			continue
		}
		switch v := st.Action.(type) {
		case string:
			if v == "*" || strings.EqualFold(v, action) {
				return false
			}
		case []any:
			for _, item := range v {
				if s, ok := item.(string); ok && (s == "*" || strings.EqualFold(s, action)) {
					return false
				}
			}
		}
	}
	return true
}
