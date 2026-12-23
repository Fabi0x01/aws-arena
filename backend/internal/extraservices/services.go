package extraservices

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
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
	switch p.Service {
	case "acm-pca":
		return s.handleACMPCA(w, r, p, caller)
	case "application-autoscaling":
		return s.handleAppAutoScaling(w, r, p, caller)
	case "neptune":
		return s.handleNeptune(w, r, p, caller)
	case "swf":
		return s.handleSWF(w, r, p, caller)
	case "kinesisanalytics", "kinesisanalyticsv2":
		return s.handleFlink(w, r, p, caller)
	case "account":
		return s.handleAccount(w, r, p, caller)
	}
	return false
}

type caSubjectReq struct {
	CommonName         string `json:"CommonName"`
	Organization       string `json:"Organization"`
	OrganizationalUnit string `json:"OrganizationalUnit"`
	Country            string `json:"Country"`
	State              string `json:"State"`
	Locality           string `json:"Locality"`
}

type caConfigReq struct {
	KeyAlgorithm     string       `json:"KeyAlgorithm"`
	SigningAlgorithm string       `json:"SigningAlgorithm"`
	Subject          caSubjectReq `json:"Subject"`
}

func (s *Service) parseCAPair(ca map[string]any) (*x509.Certificate, crypto.Signer, string, error) {
	caPEM, _ := ca["_caPem"].(string)
	keyPEM, _ := ca["_caKeyPem"].(string)
	cBlk, _ := pem.Decode([]byte(caPEM))
	if cBlk == nil {
		return nil, nil, "", fmt.Errorf("CA certificate PEM missing or invalid")
	}
	caCert, err := x509.ParseCertificate(cBlk.Bytes)
	if err != nil {
		return nil, nil, "", err
	}
	kBlk, _ := pem.Decode([]byte(keyPEM))
	if kBlk == nil {
		return nil, nil, "", fmt.Errorf("CA private key PEM missing or invalid")
	}
	pk, err := x509.ParsePKCS8PrivateKey(kBlk.Bytes)
	if err != nil {
		return nil, nil, "", err
	}
	signer, ok := pk.(crypto.Signer)
	if !ok {
		return nil, nil, "", fmt.Errorf("CA private key is not a signer")
	}
	return caCert, signer, caPEM, nil
}

func stripPrivateKeys(rec map[string]any) map[string]any {
	out := make(map[string]any, len(rec))
	for k, v := range rec {
		if strings.HasPrefix(k, "_") {
			continue
		}
		out[k] = v
	}
	return out
}

func parseCSRBytes(raw string) (*x509.CertificateRequest, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("empty csr")
	}
	var der []byte
	if strings.Contains(trimmed, "BEGIN CERTIFICATE REQUEST") || strings.Contains(trimmed, "BEGIN NEW CERTIFICATE REQUEST") {
		blk, _ := pem.Decode([]byte(trimmed))
		if blk == nil {
			return nil, fmt.Errorf("invalid CSR PEM")
		}
		der = blk.Bytes
	} else {
		var err error
		der, err = base64.StdEncoding.DecodeString(trimmed)
		if err != nil {
			der, err = base64.RawStdEncoding.DecodeString(trimmed)
			if err != nil {
				return nil, fmt.Errorf("invalid CSR encoding: %w", err)
			}
		}
	}
	csr, err := x509.ParseCertificateRequest(der)
	if err != nil {
		return nil, err
	}
	if err := csr.CheckSignature(); err != nil {
		return nil, fmt.Errorf("invalid CSR signature: %w", err)
	}
	return csr, nil
}

func validityDuration(val int64, unit string) time.Duration {
	if val <= 0 {
		val = 365
		unit = "DAYS"
	}
	switch strings.ToUpper(unit) {
	case "END_DATE", "ABSOLUTE":
		return time.Duration(val) * 24 * time.Hour
	case "MONTHS":
		return time.Duration(val) * 30 * 24 * time.Hour
	case "YEARS":
		return time.Duration(val) * 365 * 24 * time.Hour
	default:
		return time.Duration(val) * 24 * time.Hour
	}
}

func (s *Service) signLeaf(ca map[string]any, csr *x509.CertificateRequest, commonName string, dnsNames []string, dur time.Duration) (certPEM, chainPEM, privPEM, serialHex string, notBefore, notAfter time.Time, err error) {
	caCert, caKey, caPEM, err := s.parseCAPair(ca)
	if err != nil {
		return "", "", "", "", time.Time{}, time.Time{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return "", "", "", "", time.Time{}, time.Time{}, err
	}
	notBefore = time.Now().UTC().Add(-5 * time.Minute)
	notAfter = notBefore.Add(dur)
	if notAfter.After(caCert.NotAfter) {
		notAfter = caCert.NotAfter
	}

	var pubKey any
	var subj pkix.Name
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}

	if csr != nil {
		pubKey = csr.PublicKey
		subj = csr.Subject
		tmpl.DNSNames = csr.DNSNames
		tmpl.IPAddresses = csr.IPAddresses
		tmpl.EmailAddresses = csr.EmailAddresses
		tmpl.URIs = csr.URIs
	} else {
		leafKey, gerr := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if gerr != nil {
			return "", "", "", "", time.Time{}, time.Time{}, gerr
		}
		pubKey = &leafKey.PublicKey
		if pkcs8, merr := x509.MarshalPKCS8PrivateKey(leafKey); merr == nil {
			privPEM = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}))
		}
		if commonName == "" {
			commonName = "leaf.internal"
		}
		subj = pkix.Name{CommonName: commonName}
		tmpl.DNSNames = dnsNames
	}
	if len(tmpl.DNSNames) == 0 && subj.CommonName != "" && strings.Contains(subj.CommonName, ".") {
		tmpl.DNSNames = []string{subj.CommonName}
	}
	tmpl.Subject = subj

	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, pubKey, caKey)
	if err != nil {
		return "", "", "", "", time.Time{}, time.Time{}, err
	}
	certPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	chainPEM = caPEM
	serialHex = fmt.Sprintf("%X", serial)
	return certPEM, chainPEM, privPEM, serialHex, notBefore, notAfter, nil
}

// IssueLeafForACM signs a real leaf certificate from a Private CA for ACM RequestCertificate bridging.
func (s *Service) IssueLeafForACM(ctx context.Context, sid, acct, reg, caARN, domain string, sans []string) (certPEM, chainPEM, privPEM, serialHex string, err error) {
	if s == nil || s.store == nil || caARN == "" {
		return "", "", "", "", fmt.Errorf("private CA not configured")
	}
	var ca map[string]any
	ok, err := s.store.Get(ctx, sid, acct, reg, kindACMPCA, caARN, &ca)
	if err != nil || !ok {
		return "", "", "", "", fmt.Errorf("CA not found: %s", caARN)
	}
	if st, _ := ca["Status"].(string); st == "DISABLED" {
		return "", "", "", "", fmt.Errorf("CA is disabled: %s", caARN)
	}
	dns := append([]string(nil), sans...)
	if domain != "" {
		found := false
		for _, d := range dns {
			if strings.EqualFold(d, domain) {
				found = true
				break
			}
		}
		if !found {
			dns = append([]string{domain}, dns...)
		}
	}
	certPEM, chainPEM, privPEM, serialHex, nb, na, err := s.signLeaf(ca, nil, domain, dns, 365*24*time.Hour)
	if err != nil {
		return "", "", "", "", err
	}
	certARN := caARN + "/certificate/" + randHex(12)
	_ = s.store.Put(ctx, sid, acct, reg, kindACMPCACert, certARN, map[string]any{
		"CertificateArn":   certARN,
		"CAArn":            caARN,
		"Certificate":      certPEM,
		"CertificateChain": chainPEM,
		"Serial":           serialHex,
		"Status":           "ISSUED",
		"NotBefore":        nb.Format(time.RFC3339),
		"NotAfter":         na.Format(time.RFC3339),
	})
	return certPEM, chainPEM, privPEM, serialHex, nil
}

func (s *Service) handleACMPCA(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, c *sts.CallerIdentity) bool {
	ctx, sid, acct, reg := r.Context(), c.SessionID, c.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	switch p.Operation {
	case "CreateCertificateAuthority":
		var req struct {
			CertificateAuthorityType          string      `json:"CertificateAuthorityType"`
			CertificateAuthorityConfiguration caConfigReq `json:"CertificateAuthorityConfiguration"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		caType := req.CertificateAuthorityType
		if caType == "" {
			caType = "ROOT"
		}
		keyAlg := strings.ToUpper(req.CertificateAuthorityConfiguration.KeyAlgorithm)
		if keyAlg == "" {
			keyAlg = "EC_prime256v1"
		}
		signAlg := req.CertificateAuthorityConfiguration.SigningAlgorithm
		if signAlg == "" {
			if strings.HasPrefix(keyAlg, "RSA") {
				signAlg = "SHA256WITHRSA"
			} else {
				signAlg = "SHA256WITHECDSA"
			}
		}
		id := randHex(12)
		arn := fmt.Sprintf("arn:aws:acm-pca:%s:%s:certificate-authority/%s", reg, acct, id)
		subj := req.CertificateAuthorityConfiguration.Subject
		if subj.CommonName == "" {
			subj.CommonName = "AWS Arena Private CA " + id[:6]
		}
		var (
			signer crypto.Signer
			pubKey any
			err    error
		)
		switch keyAlg {
		case "RSA_2048":
			var rk *rsa.PrivateKey
			rk, err = rsa.GenerateKey(rand.Reader, 2048)
			signer, pubKey = rk, &rk.PublicKey
		case "RSA_4096":
			var rk *rsa.PrivateKey
			rk, err = rsa.GenerateKey(rand.Reader, 4096)
			signer, pubKey = rk, &rk.PublicKey
		case "EC_secp384r1":
			var ek *ecdsa.PrivateKey
			ek, err = ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
			signer, pubKey = ek, &ek.PublicKey
		default:
			var ek *ecdsa.PrivateKey
			ek, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			signer, pubKey = ek, &ek.PublicKey
			keyAlg = "EC_prime256v1"
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
		now := time.Now().UTC()
		nb := now.Add(-time.Hour)
		na := now.Add(10 * 365 * 24 * time.Hour)
		pkixSubj := pkix.Name{CommonName: subj.CommonName}
		if subj.Organization != "" {
			pkixSubj.Organization = []string{subj.Organization}
		}
		if subj.OrganizationalUnit != "" {
			pkixSubj.OrganizationalUnit = []string{subj.OrganizationalUnit}
		}
		if subj.Country != "" {
			pkixSubj.Country = []string{subj.Country}
		}
		if subj.State != "" {
			pkixSubj.Province = []string{subj.State}
		}
		if subj.Locality != "" {
			pkixSubj.Locality = []string{subj.Locality}
		}
		tmpl := &x509.Certificate{
			SerialNumber:          serial,
			Subject:               pkixSubj,
			NotBefore:             nb,
			NotAfter:              na,
			IsCA:                  true,
			BasicConstraintsValid: true,
			KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pubKey, signer)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		caPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
		pkcs8, _ := x509.MarshalPKCS8PrivateKey(signer)
		keyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}))
		csrDER, _ := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkixSubj}, signer)
		csrPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER}))

		rec := map[string]any{
			"Arn":       arn,
			"Type":      caType,
			"Status":    "ACTIVE",
			"Serial":    fmt.Sprintf("%X", serial),
			"CreatedAt": float64(now.Unix()),
			"NotBefore": float64(nb.Unix()),
			"NotAfter":  float64(na.Unix()),
			"CertificateAuthorityConfiguration": map[string]any{
				"KeyAlgorithm":     keyAlg,
				"SigningAlgorithm": signAlg,
				"Subject":          subj,
			},
			"_caPem":    caPEM,
			"_caKeyPem": keyPEM,
			"_caCsrPem": csrPEM,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindACMPCA, arn, rec)
		writeJSON11(w, http.StatusOK, map[string]any{"CertificateAuthorityArn": arn})
		return true

	case "ListCertificateAuthorities":
		list, _ := ListTyped[map[string]any](ctx, s.store, sid, acct, reg, kindACMPCA)
		clean := make([]map[string]any, 0, len(list))
		for _, rec := range list {
			clean = append(clean, stripPrivateKeys(rec))
		}
		writeJSON11(w, http.StatusOK, map[string]any{"CertificateAuthorities": clean})
		return true

	case "DescribeCertificateAuthority":
		var req struct{ CertificateAuthorityArn string }
		_ = json.Unmarshal(p.RawBody, &req)
		var rec map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindACMPCA, req.CertificateAuthorityArn, &rec); !ok {
			writeErr(w, http.StatusBadRequest, "ResourceNotFoundException", "CA not found")
			return true
		}
		writeJSON11(w, http.StatusOK, map[string]any{"CertificateAuthority": stripPrivateKeys(rec)})
		return true

	case "UpdateCertificateAuthority":
		var req struct {
			CertificateAuthorityArn string `json:"CertificateAuthorityArn"`
			Status                  string `json:"Status"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var rec map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindACMPCA, req.CertificateAuthorityArn, &rec); !ok {
			writeErr(w, http.StatusBadRequest, "ResourceNotFoundException", "CA not found")
			return true
		}
		if req.Status == "ACTIVE" || req.Status == "DISABLED" {
			rec["Status"] = req.Status
			_ = s.store.Put(ctx, sid, acct, reg, kindACMPCA, req.CertificateAuthorityArn, rec)
		}
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "GetCertificateAuthorityCertificate":
		var req struct{ CertificateAuthorityArn string }
		_ = json.Unmarshal(p.RawBody, &req)
		var rec map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindACMPCA, req.CertificateAuthorityArn, &rec); !ok {
			writeErr(w, http.StatusBadRequest, "ResourceNotFoundException", "CA not found")
			return true
		}
		caPEM, _ := rec["_caPem"].(string)
		writeJSON11(w, http.StatusOK, map[string]any{"Certificate": caPEM, "CertificateChain": caPEM})
		return true

	case "GetCertificateAuthorityCsr":
		var req struct{ CertificateAuthorityArn string }
		_ = json.Unmarshal(p.RawBody, &req)
		var rec map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindACMPCA, req.CertificateAuthorityArn, &rec); !ok {
			writeErr(w, http.StatusBadRequest, "ResourceNotFoundException", "CA not found")
			return true
		}
		csrPEM, _ := rec["_caCsrPem"].(string)
		writeJSON11(w, http.StatusOK, map[string]any{"Csr": csrPEM})
		return true

	case "IssueCertificate":
		var req struct {
			CertificateAuthorityArn string   `json:"CertificateAuthorityArn"`
			Csr                     string   `json:"Csr"`
			CommonName              string   `json:"CommonName"`
			SubjectAltNames         []string `json:"SubjectAltNames"`
			Validity                struct {
				Value int64  `json:"Value"`
				Type  string `json:"Type"`
			} `json:"Validity"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var ca map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindACMPCA, req.CertificateAuthorityArn, &ca); !ok {
			writeErr(w, http.StatusBadRequest, "ResourceNotFoundException", "CA not found")
			return true
		}
		if st, _ := ca["Status"].(string); st == "DISABLED" {
			writeErr(w, http.StatusBadRequest, "InvalidStateException", "Certificate authority is DISABLED")
			return true
		}
		var csr *x509.CertificateRequest
		if strings.TrimSpace(req.Csr) != "" {
			var err error
			csr, err = parseCSRBytes(req.Csr)
			if err != nil {
				writeErr(w, http.StatusBadRequest, "MalformedCSRException", err.Error())
				return true
			}
		}
		dur := validityDuration(req.Validity.Value, req.Validity.Type)
		certPEM, chainPEM, _, serialHex, nb, na, err := s.signLeaf(ca, csr, req.CommonName, req.SubjectAltNames, dur)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		certARN := req.CertificateAuthorityArn + "/certificate/" + randHex(12)
		_ = s.store.Put(ctx, sid, acct, reg, kindACMPCACert, certARN, map[string]any{
			"CertificateArn":   certARN,
			"CAArn":            req.CertificateAuthorityArn,
			"Certificate":      certPEM,
			"CertificateChain": chainPEM,
			"Serial":           serialHex,
			"Status":           "ISSUED",
			"NotBefore":        nb.Format(time.RFC3339),
			"NotAfter":         na.Format(time.RFC3339),
		})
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
		writeJSON11(w, http.StatusOK, map[string]any{
			"Certificate":      cert["Certificate"],
			"CertificateChain": cert["CertificateChain"],
			"Serial":           cert["Serial"],
			"Status":           cert["Status"],
		})
		return true

	case "RevokeCertificate":
		var req struct {
			CertificateAuthorityArn string `json:"CertificateAuthorityArn"`
			CertificateSerial       string `json:"CertificateSerial"`
			RevocationReason        string `json:"RevocationReason"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		wantSerial := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(req.CertificateSerial), ":", ""))
		certs, _ := ListTyped[map[string]any](ctx, s.store, sid, acct, reg, kindACMPCACert)
		found := false
		for _, cert := range certs {
			caArn, _ := cert["CAArn"].(string)
			ser, _ := cert["Serial"].(string)
			certARN, _ := cert["CertificateArn"].(string)
			if caArn == req.CertificateAuthorityArn && strings.ToUpper(strings.ReplaceAll(ser, ":", "")) == wantSerial {
				cert["Status"] = "REVOKED"
				cert["RevocationReason"] = req.RevocationReason
				cert["RevokedAt"] = time.Now().UTC().Format(time.RFC3339)
				_ = s.store.Put(ctx, sid, acct, reg, kindACMPCACert, certARN, cert)
				found = true
				break
			}
		}
		if !found {
			writeErr(w, http.StatusBadRequest, "ResourceNotFoundException", "Certificate serial not found: "+req.CertificateSerial)
			return true
		}
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "GetCrl", "GenerateCRL":
		var req struct{ CertificateAuthorityArn string }
		_ = json.Unmarshal(p.RawBody, &req)
		var ca map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindACMPCA, req.CertificateAuthorityArn, &ca); !ok {
			writeErr(w, http.StatusBadRequest, "ResourceNotFoundException", "CA not found")
			return true
		}
		caCert, caKey, _, err := s.parseCAPair(ca)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		certs, _ := ListTyped[map[string]any](ctx, s.store, sid, acct, reg, kindACMPCACert)
		var revoked []x509.RevocationListEntry
		for _, cert := range certs {
			if cert["CAArn"] != req.CertificateAuthorityArn || cert["Status"] != "REVOKED" {
				continue
			}
			serStr, _ := cert["Serial"].(string)
			ser, ok := new(big.Int).SetString(serStr, 16)
			if !ok {
				continue
			}
			revAt := time.Now().UTC()
			if ts, _ := cert["RevokedAt"].(string); ts != "" {
				if parsed, err := time.Parse(time.RFC3339, ts); err == nil {
					revAt = parsed
				}
			}
			revoked = append(revoked, x509.RevocationListEntry{SerialNumber: ser, RevocationTime: revAt})
		}
		now := time.Now().UTC()
		crlDER, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{
			Number:                    big.NewInt(now.Unix()),
			ThisUpdate:                now,
			NextUpdate:                now.Add(7 * 24 * time.Hour),
			RevokedCertificateEntries: revoked,
		}, caCert, caKey)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		crlPEM := string(pem.EncodeToMemory(&pem.Block{Type: "X509 CRL", Bytes: crlDER}))
		writeJSON11(w, http.StatusOK, map[string]any{"Crl": crlPEM, "RevokedCount": len(revoked)})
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
