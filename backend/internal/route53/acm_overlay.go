package route53

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
)

func (s *Service) recordCertExpected(sid, accountID, certARN string, expected []validationCNAME) {
	if certARN == "" || len(expected) == 0 {
		return
	}
	key := sid + "|" + accountID + "|" + certARN
	s.mu.Lock()
	s.certExpected[key] = expected
	s.mu.Unlock()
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
