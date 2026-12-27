package wafassoc

import (
	"net/http"
	"strings"
	"time"
)

type ExcludedRule struct {
	Name string `json:"Name"`
}

type ManagedRuleGroupStatement struct {
	VendorName    string         `json:"VendorName"`
	Name          string         `json:"Name"`
	ExcludedRules []ExcludedRule `json:"ExcludedRules,omitempty"`
}

type GeoMatchStatement struct {
	CountryCodes []string `json:"CountryCodes"`
}

type SampledHTTPRequest struct {
	Request struct {
		ClientIP string `json:"ClientIP"`
		Country  string `json:"Country"`
		URI      string `json:"URI"`
		Method   string `json:"Method"`
	} `json:"Request"`
	Weight                  int     `json:"Weight"`
	Timestamp               float64 `json:"Timestamp"`
	Action                  string  `json:"Action"`
	RuleNameWithinRuleGroup string  `json:"RuleNameWithinRuleGroup,omitempty"`
}

func (s *Service) recordSample(sid, webACLARN, ruleName, action, clientIP string, r *http.Request) {
	if s == nil || r == nil {
		return
	}
	country := strings.ToUpper(strings.TrimSpace(r.Header.Get("CloudFront-Viewer-Country")))
	if country == "" {
		country = strings.ToUpper(strings.TrimSpace(r.Header.Get("X-Arena-Geo-Country")))
	}
	if country == "" {
		country = "US"
	}
	var sr SampledHTTPRequest
	sr.Request.ClientIP = clientIP
	sr.Request.Country = country
	sr.Request.URI = r.URL.RequestURI()
	sr.Request.Method = r.Method
	sr.Weight = 1
	sr.Timestamp = float64(time.Now().UTC().Unix())
	sr.Action = action
	sr.RuleNameWithinRuleGroup = ruleName

	key := sid + "|" + webACLARN
	s.sampleMu.Lock()
	if s.samples == nil {
		s.samples = make(map[string][]SampledHTTPRequest)
	}
	arr := append(s.samples[key], sr)
	if len(arr) > 100 {
		arr = arr[len(arr)-100:]
	}
	s.samples[key] = arr
	s.sampleMu.Unlock()
}

func (s *Service) getSampledRequests(sid, webACLARN string, maxItems int) []SampledHTTPRequest {
	s.sampleMu.Lock()
	src := append([]SampledHTTPRequest(nil), s.samples[sid+"|"+webACLARN]...)
	s.sampleMu.Unlock()
	if maxItems > 0 && len(src) > maxItems {
		src = src[len(src)-maxItems:]
	}
	if src == nil {
		src = []SampledHTTPRequest{}
	}
	return src
}

func isRuleExcluded(stmt *ManagedRuleGroupStatement, rule string) bool {
	for _, ex := range stmt.ExcludedRules {
		if strings.EqualFold(ex.Name, rule) {
			return true
		}
	}
	return false
}

func evalGeoMatch(stmt *GeoMatchStatement, r *http.Request) bool {
	if stmt == nil || len(stmt.CountryCodes) == 0 || r == nil {
		return false
	}
	country := strings.ToUpper(strings.TrimSpace(r.Header.Get("CloudFront-Viewer-Country")))
	if country == "" {
		country = strings.ToUpper(strings.TrimSpace(r.Header.Get("X-Arena-Geo-Country")))
	}
	if country == "" {
		country = "US"
	}
	for _, cc := range stmt.CountryCodes {
		if strings.EqualFold(strings.TrimSpace(cc), country) {
			return true
		}
	}
	return false
}

func evalManagedRuleGroup(stmt *ManagedRuleGroupStatement, r *http.Request, body []byte, clientIP string) bool {
	if stmt == nil || r == nil {
		return false
	}
	uri := strings.ToLower(r.URL.RequestURI())
	bodyLower := strings.ToLower(string(body))
	ua := strings.ToLower(r.UserAgent())
	cookie := strings.ToLower(r.Header.Get("Cookie"))
	combined := uri + " " + bodyLower + " " + cookie

	switch stmt.Name {
	case "AWSManagedRulesCommonRuleSet":
		if !isRuleExcluded(stmt, "GenericLFI_URIPATH") && (strings.Contains(uri, "../") || strings.Contains(uri, "%2e%2e") || strings.Contains(uri, "/etc/passwd") || strings.Contains(uri, "cmd.exe")) {
			return true
		}
		if !isRuleExcluded(stmt, "BadBots") && (strings.Contains(ua, "sqlmap") || strings.Contains(ua, "nikto") || strings.Contains(ua, "nessus")) {
			return true
		}
		if !isRuleExcluded(stmt, "SizeRestrictions_HEADER") {
			hdrSize := 0
			for k, vs := range r.Header {
				hdrSize += len(k)
				for _, v := range vs {
					hdrSize += len(v)
				}
			}
			if hdrSize > 8192 {
				return true
			}
		}

	case "AWSManagedRulesSQLiRuleSet":
		if !isRuleExcluded(stmt, "SQLi_BODY") {
			for _, pat := range []string{"' or '1'='1", "union select", "drop table", ";--", "1=1--"} {
				if strings.Contains(combined, pat) {
					return true
				}
			}
		}

	case "AWSManagedRulesKnownBadInputsRuleSet":
		if !isRuleExcluded(stmt, "Log4JRCE") && (strings.Contains(combined, "${jndi:") || strings.Contains(combined, "class.module.classloader")) {
			return true
		}
		if !isRuleExcluded(stmt, "SSRF_Metadata") && strings.Contains(combined, "169.254.169.254") {
			return true
		}
		if !isRuleExcluded(stmt, "XSS_Basic") && strings.Contains(combined, "<script") {
			return true
		}

	case "AWSManagedRulesAmazonIpReputationList":
		if clientIP == "198.51.100.66" || clientIP == "203.0.113.66" || strings.EqualFold(r.Header.Get("X-Arena-Bad-IP"), "true") {
			return true
		}
	}
	return false
}
