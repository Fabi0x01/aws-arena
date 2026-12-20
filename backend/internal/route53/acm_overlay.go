package route53

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
)

const acmOverlayKind = "acm_cert_overlay"

type acmOverlayRecord struct {
	AccountID string            `json:"account_id"`
	CertARN   string            `json:"cert_arn"`
	Expected  []validationCNAME `json:"expected,omitempty"`
	Domains   []string          `json:"domains,omitempty"`
	Issued    bool              `json:"issued,omitempty"`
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
	rec := acmOverlayRecord{
		AccountID: accountID,
		CertARN:   certARN,
		Expected:  append([]validationCNAME(nil), s.certExpected[key]...),
		Domains:   append([]string(nil), s.certDomains[key]...),
		Issued:    s.certIssued[key],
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
			// Mask aws-emulator's background public-DNS timeout so users can validate via Route 53.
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
		listRaw, ok := doc["CertificateSummaryList"].([]any)
		if !ok || len(listRaw) == 0 {
			return body
		}
		changed := false
		for _, item := range listRaw {
			cs, ok := item.(map[string]any)
			if !ok || cs == nil {
				continue
			}
			certARN, _ := cs["CertificateArn"].(string)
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
		if !changed {
			return body
		}
		out, err := json.Marshal(doc)
		if err != nil {
			return body
		}
		return out
	}
	return body
}
