package route53

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

// PrivateCAIssuer signs a leaf certificate from a Private CA for ACM RequestCertificate.
type PrivateCAIssuer func(ctx context.Context, sid, acct, reg, caARN, domain string, sans []string) (certPEM, chainPEM, privPEM, serialHex string, err error)

type acmCertPEM struct {
	CertPEM       string
	ChainPEM      string
	PrivateKeyPEM string
	CAARN         string
	SerialHex     string
}

const acmOverlayKind = "acm_cert_overlay"

type acmOverlayRecord struct {
	AccountID     string            `json:"account_id"`
	CertARN       string            `json:"cert_arn"`
	Expected      []validationCNAME `json:"expected,omitempty"`
	Domains       []string          `json:"domains,omitempty"`
	Issued        bool              `json:"issued,omitempty"`
	CertPEM       string            `json:"cert_pem,omitempty"`
	ChainPEM      string            `json:"chain_pem,omitempty"`
	PrivateKeyPEM string            `json:"private_key_pem,omitempty"`
	CAARN         string            `json:"ca_arn,omitempty"`
	SerialHex     string            `json:"serial_hex,omitempty"`
}

func (s *Service) SetPrivateCAIssuer(fn PrivateCAIssuer) {
	s.mu.Lock()
	s.privateCAIssuer = fn
	s.mu.Unlock()
}

func acmOverlayID(accountID, certARN string) string {
	return accountID + "|" + certARN
}

func (s *Service) persistCertOverlay(sid, accountID, certARN string) {
	if s.ec2Store == nil || sid == "" || certARN == "" {
		return
	}
	key := sid + "|" + accountID + "|" + certARN
	s.mu.RLock()
	pem := s.certPEMs[key]
	rec := acmOverlayRecord{
		AccountID:     accountID,
		CertARN:       certARN,
		Expected:      append([]validationCNAME(nil), s.certExpected[key]...),
		Domains:       append([]string(nil), s.certDomains[key]...),
		Issued:        s.certIssued[key],
		CertPEM:       pem.CertPEM,
		ChainPEM:      pem.ChainPEM,
		PrivateKeyPEM: pem.PrivateKeyPEM,
		CAARN:         pem.CAARN,
		SerialHex:     pem.SerialHex,
	}
	s.mu.RUnlock()
	_ = s.ec2Store.Put(context.Background(), sid, accountID, globalReg, acmOverlayKind, acmOverlayID(accountID, certARN), rec)
}

// LoadSession reloads persisted ACM certificate overlay records for sid from ec2Store.
func (s *Service) LoadSession(ctx context.Context, sid string) error {
	if s.ec2Store == nil || sid == "" {
		return nil
	}
	recs, err := ec2cp.ListTyped[acmOverlayRecord](ctx, s.ec2Store, sid, acmOverlayKind)
	if err != nil {
		return err
	}
	s.mu.Lock()
	for _, rec := range recs {
		if rec.CertARN == "" {
			continue
		}
		key := sid + "|" + rec.AccountID + "|" + rec.CertARN
		if len(rec.Expected) > 0 {
			s.certExpected[key] = append([]validationCNAME(nil), rec.Expected...)
		}
		if len(rec.Domains) > 0 {
			s.certDomains[key] = append([]string(nil), rec.Domains...)
		}
		if rec.Issued {
			s.certIssued[key] = true
		}
		if rec.CertPEM != "" {
			if s.certPEMs == nil {
				s.certPEMs = make(map[string]acmCertPEM)
			}
			s.certPEMs[key] = acmCertPEM{
				CertPEM:       rec.CertPEM,
				ChainPEM:      rec.ChainPEM,
				PrivateKeyPEM: rec.PrivateKeyPEM,
				CAARN:         rec.CAARN,
				SerialHex:     rec.SerialHex,
			}
		}
	}
	s.mu.Unlock()
	return nil
}

// ResumeSession reloads persisted ACM certificate overlay entries and restarts health check probing if configured.
func (s *Service) ResumeSession(ctx context.Context, sid string) error {
	if err := s.LoadSession(ctx, sid); err != nil {
		return err
	}
	s.mu.RLock()
	p := s.prober
	s.mu.RUnlock()
	if p != nil {
		p.Start(ctx, sid)
	}
	return nil
}

func (s *Service) recordCertExpected(sid, accountID, certARN string, expected []validationCNAME) {
	if certARN == "" || len(expected) == 0 {
		return
	}
	key := sid + "|" + accountID + "|" + certARN
	s.mu.Lock()
	s.certExpected[key] = expected
	s.mu.Unlock()
	s.persistCertOverlay(sid, accountID, certARN)
}

func (s *Service) recordCertDomains(sid, accountID, certARN string, domains []string, issued bool) {
	if certARN == "" {
		return
	}
	seen := map[string]bool{}
	var clean []string
	for _, d := range domains {
		d = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(d), "."))
		if d != "" && !seen[d] {
			seen[d] = true
			clean = append(clean, d)
		}
	}
	key := sid + "|" + accountID + "|" + certARN
	s.mu.Lock()
	if len(clean) > 0 {
		s.certDomains[key] = clean
	}
	if issued {
		s.certIssued[key] = true
	}
	s.mu.Unlock()
	s.persistCertOverlay(sid, accountID, certARN)
}

// IssuedCertDomains returns deduplicated DNS names for all ACM certificates
// issued or DNS-validated via Route 53 in session sid.
func (s *Service) IssuedCertDomains(sid string) []string {
	_ = s.LoadSession(context.Background(), sid)
	prefix := sid + "|"
	s.mu.RLock()
	type entry struct {
		key     string
		acct    string
		certARN string
		domains []string
		issued  bool
	}
	var entries []entry
	for k, domains := range s.certDomains {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		rest := strings.TrimPrefix(k, prefix)
		acct, certARN, ok := strings.Cut(rest, "|")
		if !ok {
			continue
		}
		entries = append(entries, entry{
			key: k, acct: acct, certARN: certARN,
			domains: append([]string(nil), domains...),
			issued:  s.certIssued[k],
		})
	}
	s.mu.RUnlock()

	seen := map[string]bool{}
	var out []string
	ctx := context.Background()
	for _, e := range entries {
		if !e.issued && !s.isCertValidated(ctx, sid, e.acct, e.certARN) {
			continue
		}
		for _, d := range e.domains {
			if !seen[d] {
				seen[d] = true
				out = append(out, d)
			}
		}
	}
	return out
}

func (s *Service) isCertValidated(ctx context.Context, sid, accountID, certARN string) bool {
	key := sid + "|" + accountID + "|" + certARN
	s.mu.RLock()
	expected := s.certExpected[key]
	s.mu.RUnlock()
	if len(expected) == 0 {
		return false
	}
	for _, ev := range expected {
		if !s.HasValidationCNAME(ctx, sid, accountID, ev.Name, ev.Value) {
			return false
		}
	}
	return true
}

// TransformACMResponse upgrades ACM certificate validation status from PENDING_VALIDATION
// to ISSUED once every DNS validation CNAME exists in Route 53 for the same session & account.
func TransformACMResponse(ctx context.Context, s *Service, p *gateway.ParsedRequest, sid, accountID string, statusCode int, body []byte) []byte {
	if s == nil || p == nil || p.Service != "acm" || statusCode != http.StatusOK || len(body) == 0 {
		return body
	}
	switch p.Operation {
	case "DescribeCertificate":
		var doc map[string]any
		if json.Unmarshal(body, &doc) != nil || doc == nil {
			return body
		}
		cert, ok := doc["Certificate"].(map[string]any)
		if !ok || cert == nil {
			return body
		}
		certARN, _ := cert["CertificateArn"].(string)
		status, _ := cert["Status"].(string)
		var domains []string
		if dn, _ := cert["DomainName"].(string); dn != "" {
			domains = append(domains, dn)
		}
		if sans, ok := cert["SubjectAlternativeNames"].([]any); ok {
			for _, raw := range sans {
				if san, ok := raw.(string); ok && san != "" {
					domains = append(domains, san)
				}
			}
		}
		if optsRaw, ok := cert["DomainValidationOptions"].([]any); ok {
			for _, o := range optsRaw {
				if opt, ok := o.(map[string]any); ok {
					if dn, _ := opt["DomainName"].(string); dn != "" {
						domains = append(domains, dn)
					}
				}
			}
		}
		if status == "ISSUED" {
			s.recordCertDomains(sid, accountID, certARN, domains, true)
			return body
		}
		failureReason, _ := cert["FailureReason"].(string)
		emulatorTimedOut := status == "FAILED" && failureReason == "ADDITIONAL_VERIFICATION_REQUIRED"
		if status != "PENDING_VALIDATION" && !emulatorTimedOut {
			return body
		}
		optsRaw, ok := cert["DomainValidationOptions"].([]any)
		if !ok || len(optsRaw) == 0 {
			return body
		}
		var expected []validationCNAME
		allValid := true
		for _, o := range optsRaw {
			opt, ok := o.(map[string]any)
			if !ok {
				allValid = false
				continue
			}
			rr, ok := opt["ResourceRecord"].(map[string]any)
			if !ok {
				allValid = false
				continue
			}
			rType, _ := rr["Type"].(string)
			rName, _ := rr["Name"].(string)
			rVal, _ := rr["Value"].(string)
			if !strings.EqualFold(rType, "CNAME") || rName == "" || rVal == "" {
				allValid = false
				continue
			}
			expected = append(expected, validationCNAME{Name: rName, Value: rVal})
			if !s.HasValidationCNAME(ctx, sid, accountID, rName, rVal) {
				allValid = false
			}
		}
		if len(expected) > 0 {
			s.recordCertExpected(sid, accountID, certARN, expected)
		}
		if len(domains) > 0 {
			s.recordCertDomains(sid, accountID, certARN, domains, allValid && len(expected) > 0)
		}
		if allValid && len(expected) > 0 {
			for _, o := range optsRaw {
				if opt, ok := o.(map[string]any); ok {
					opt["ValidationStatus"] = "SUCCESS"
				}
			}
			cert["Status"] = "ISSUED"
			delete(cert, "FailureReason")
			out, err := json.Marshal(doc)
			if err != nil {
				return body
			}
			return out
		}
		if emulatorTimedOut {
			// Mask background public-DNS timeout so users can validate via Route 53.
			for _, o := range optsRaw {
				if opt, ok := o.(map[string]any); ok {
					if vs, _ := opt["ValidationStatus"].(string); vs == "FAILED" {
						opt["ValidationStatus"] = "PENDING_VALIDATION"
					}
				}
			}
			cert["Status"] = "PENDING_VALIDATION"
			delete(cert, "FailureReason")
			out, err := json.Marshal(doc)
			if err != nil {
				return body
			}
			return out
		}
		return body

	case "ListCertificates":
		var doc map[string]any
		if json.Unmarshal(body, &doc) != nil || doc == nil {
			return body
		}
		listRaw, _ := doc["CertificateSummaryList"].([]any)
		changed := false
		seenARNs := map[string]bool{}
		for _, item := range listRaw {
			cs, ok := item.(map[string]any)
			if !ok || cs == nil {
				continue
			}
			certARN, _ := cs["CertificateArn"].(string)
			if certARN != "" {
				seenARNs[certARN] = true
			}
			status, _ := cs["Status"].(string)
			if status == "PENDING_VALIDATION" || status == "FAILED" {
				if s.isCertValidated(ctx, sid, accountID, certARN) {
					cs["Status"] = "ISSUED"
					changed = true
				} else if status == "FAILED" {
					key := sid + "|" + accountID + "|" + certARN
					s.mu.RLock()
					hasExpected := len(s.certExpected[key]) > 0
					s.mu.RUnlock()
					if hasExpected {
						cs["Status"] = "PENDING_VALIDATION"
						changed = true
					}
				}
			}
		}
		prefix := sid + "|" + accountID + "|"
		s.mu.RLock()
		for k, pem := range s.certPEMs {
			if !strings.HasPrefix(k, prefix) || pem.CertPEM == "" {
				continue
			}
			certARN := strings.TrimPrefix(k, prefix)
			if seenARNs[certARN] {
				continue
			}
			domains := s.certDomains[k]
			dn := ""
			if len(domains) > 0 {
				dn = domains[0]
			}
			typ := "IMPORTED"
			if pem.CAARN != "" {
				typ = "PRIVATE"
			}
			listRaw = append(listRaw, map[string]any{
				"CertificateArn": certARN,
				"DomainName":     dn,
				"Status":         "ISSUED",
				"Type":           typ,
			})
			changed = true
		}
		s.mu.RUnlock()
		if !changed {
			return body
		}
		doc["CertificateSummaryList"] = listRaw
		out, err := json.Marshal(doc)
		if err != nil {
			return body
		}
		return out
	}
	return body
}

func (s *Service) recordCertPEM(sid, accountID, certARN string, domains []string, pem acmCertPEM) {
	if certARN == "" {
		return
	}
	key := sid + "|" + accountID + "|" + certARN
	s.mu.Lock()
	if s.certPEMs == nil {
		s.certPEMs = make(map[string]acmCertPEM)
	}
	s.certPEMs[key] = pem
	s.certIssued[key] = true
	if len(domains) > 0 {
		s.certDomains[key] = domains
	}
	s.mu.Unlock()
	s.persistCertOverlay(sid, accountID, certARN)
}

type acmHandler struct{ s *Service }

// ACMHandler returns a partial Go handler for Private CA RequestCertificate, ImportCertificate,
// and serving locally stored cert metadata/PEMs while falling through to the emulator for standard ops.
func (s *Service) ACMHandler() gateway.ServiceHandler {
	return &acmHandler{s: s}
}

func writeACMJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (h *acmHandler) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if h.s == nil || caller == nil {
		return false
	}
	ctx := r.Context()
	sid, acct, reg := caller.SessionID, caller.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	switch p.Operation {
	case "RequestCertificate":
		var req struct {
			DomainName              string   `json:"DomainName"`
			SubjectAlternativeNames []string `json:"SubjectAlternativeNames"`
			CertificateAuthorityArn string   `json:"CertificateAuthorityArn"`
		}
		if json.Unmarshal(p.RawBody, &req) != nil || strings.TrimSpace(req.CertificateAuthorityArn) == "" {
			return false
		}
		h.s.mu.RLock()
		issuer := h.s.privateCAIssuer
		h.s.mu.RUnlock()
		if issuer == nil {
			writeACMJSON(w, http.StatusBadRequest, map[string]string{"__type": "InvalidParameterException", "message": "Private CA issuer not configured"})
			return true
		}
		certPEM, chainPEM, privPEM, serialHex, err := issuer(ctx, sid, acct, reg, req.CertificateAuthorityArn, req.DomainName, req.SubjectAlternativeNames)
		if err != nil {
			writeACMJSON(w, http.StatusBadRequest, map[string]string{"__type": "ValidationException", "message": err.Error()})
			return true
		}
		var b [8]byte
		_, _ = rand.Read(b[:])
		certARN := fmt.Sprintf("arn:aws:acm:%s:%s:certificate/%s", reg, acct, hex.EncodeToString(b[:]))
		domains := append([]string{req.DomainName}, req.SubjectAlternativeNames...)
		h.s.recordCertPEM(sid, acct, certARN, domains, acmCertPEM{
			CertPEM: certPEM, ChainPEM: chainPEM, PrivateKeyPEM: privPEM, CAARN: req.CertificateAuthorityArn, SerialHex: serialHex,
		})
		writeACMJSON(w, http.StatusOK, map[string]any{"CertificateArn": certARN})
		return true

	case "ImportCertificate":
		var req struct {
			CertificateArn   string `json:"CertificateArn"`
			Certificate      string `json:"Certificate"`
			PrivateKey       string `json:"PrivateKey"`
			CertificateChain string `json:"CertificateChain"`
		}
		if json.Unmarshal(p.RawBody, &req) != nil || strings.TrimSpace(req.Certificate) == "" {
			return false
		}
		certARN := strings.TrimSpace(req.CertificateArn)
		if certARN == "" {
			var b [8]byte
			_, _ = rand.Read(b[:])
			certARN = fmt.Sprintf("arn:aws:acm:%s:%s:certificate/%s", reg, acct, hex.EncodeToString(b[:]))
		}
		decodePEMOrB64 := func(s string) string {
			t := strings.TrimSpace(s)
			if t == "" || strings.HasPrefix(t, "-----BEGIN") {
				return t
			}
			if decoded, err := base64.StdEncoding.DecodeString(t); err == nil && len(decoded) > 0 {
				return string(decoded)
			}
			return t
		}
		certPEM := decodePEMOrB64(req.Certificate)
		keyPEM := decodePEMOrB64(req.PrivateKey)
		chainPEM := decodePEMOrB64(req.CertificateChain)
		var domains []string
		if parsed, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM)); err == nil && len(parsed.Certificate) > 0 {
			if leaf, perr := x509.ParseCertificate(parsed.Certificate[0]); perr == nil {
				if leaf.Subject.CommonName != "" {
					domains = append(domains, leaf.Subject.CommonName)
				}
				domains = append(domains, leaf.DNSNames...)
			}
		}
		h.s.recordCertPEM(sid, acct, certARN, domains, acmCertPEM{
			CertPEM: certPEM, ChainPEM: chainPEM, PrivateKeyPEM: keyPEM,
		})
		writeACMJSON(w, http.StatusOK, map[string]any{"CertificateArn": certARN})
		return true

	case "GetCertificate":
		var req struct {
			CertificateArn string `json:"CertificateArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		key := sid + "|" + acct + "|" + req.CertificateArn
		h.s.mu.RLock()
		pem, ok := h.s.certPEMs[key]
		h.s.mu.RUnlock()
		if !ok || pem.CertPEM == "" {
			return false
		}
		writeACMJSON(w, http.StatusOK, map[string]any{"Certificate": pem.CertPEM, "CertificateChain": pem.ChainPEM})
		return true

	case "DescribeCertificate":
		var req struct {
			CertificateArn string `json:"CertificateArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		key := sid + "|" + acct + "|" + req.CertificateArn
		h.s.mu.RLock()
		pem, ok := h.s.certPEMs[key]
		domains := append([]string(nil), h.s.certDomains[key]...)
		h.s.mu.RUnlock()
		if !ok || pem.CertPEM == "" {
			return false
		}
		dn := ""
		if len(domains) > 0 {
			dn = domains[0]
		}
		typ := "IMPORTED"
		if pem.CAARN != "" {
			typ = "PRIVATE"
		}
		writeACMJSON(w, http.StatusOK, map[string]any{
			"Certificate": map[string]any{
				"CertificateArn":          req.CertificateArn,
				"DomainName":              dn,
				"SubjectAlternativeNames": domains,
				"Status":                  "ISSUED",
				"Type":                    typ,
				"CertificateAuthorityArn": pem.CAARN,
				"Serial":                  pem.SerialHex,
				"IssuedAt":                time.Now().UTC().Format(time.RFC3339),
			},
		})
		return true
	}
	return false
}

// GetIssuedTLSCertificate returns a parsed tls.Certificate from an imported or Private-CA ACM cert matching sni.
func (s *Service) GetIssuedTLSCertificate(sid, sni string) (*tls.Certificate, bool) {
	if s == nil || sid == "" || sni == "" {
		return nil, false
	}
	target := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(sni), "."))
	prefix := sid + "|"
	s.mu.RLock()
	defer s.mu.RUnlock()
	for k, pem := range s.certPEMs {
		if !strings.HasPrefix(k, prefix) || pem.CertPEM == "" || pem.PrivateKeyPEM == "" {
			continue
		}
		for _, d := range s.certDomains[k] {
			pat := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(d), "."))
			if pat == target || (strings.HasPrefix(pat, "*.") && strings.HasSuffix(target, pat[1:])) {
				full := pem.CertPEM
				if pem.ChainPEM != "" {
					full += "\n" + pem.ChainPEM
				}
				if cert, err := tls.X509KeyPair([]byte(full), []byte(pem.PrivateKeyPEM)); err == nil {
					return &cert, true
				}
			}
		}
	}
	return nil, false
}

// ResolveCustomDomainTarget looks up a Route 53 record matching host that targets an
// ALB, NLB, CloudFront, or API Gateway ingress hostname.
func (s *Service) ResolveCustomDomainTarget(ctx context.Context, sid, host string) (string, bool) {
	if s == nil || s.ec2Store == nil || sid == "" || host == "" {
		return "", false
	}
	clean := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if clean == "" || strings.HasSuffix(clean, ".localhost") || clean == "localhost" {
		return "", false
	}
	zones, err := ec2cp.ListTyped[HostedZone](ctx, s.ec2Store, sid, zoneKind)
	if err != nil {
		return "", false
	}
	for _, z := range zones {
		for _, rr := range z.Records {
			rn := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(rr.Name), "."))
			if rn != clean {
				continue
			}
			var cand string
			if rr.AliasTarget != nil && rr.AliasTarget.DNSName != "" {
				cand = rr.AliasTarget.DNSName
			} else if strings.EqualFold(rr.Type, "CNAME") && len(rr.Values) > 0 {
				cand = rr.Values[0]
			}
			cand = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(cand), "."))
			if strings.HasSuffix(cand, ".alb.ingress.localhost") ||
				strings.HasSuffix(cand, ".nlb.ingress.localhost") ||
				strings.HasSuffix(cand, ".cf.ingress.localhost") ||
				strings.HasSuffix(cand, ".apigw.ingress.localhost") {
				return cand, true
			}
		}
	}
	return "", false
}
