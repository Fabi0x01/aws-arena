package ec2cp

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const pageTokenPrefix = "offset:"

// paginationError carries the AWS EC2 XML error code and message for pagination failures.
type paginationError struct {
	code string
	msg  string
}

func (e *paginationError) Error() string { return e.msg }

func writePaginationError(w http.ResponseWriter, err error) {
	if pe, ok := err.(*paginationError); ok {
		writeEC2Error(w, http.StatusBadRequest, pe.code, pe.msg)
		return
	}
	writeEC2Error(w, http.StatusBadRequest, "InvalidParameterValue", err.Error())
}

// matchWildcard performs case-sensitive glob matching supporting '*' (0+ runes)
// and '?' (single rune) without exponential backtracking.
func matchWildcard(pattern, value string) bool {
	p := []rune(pattern)
	v := []rune(value)
	pi, vi := 0, 0
	starIdx := -1
	matchIdx := 0

	for vi < len(v) {
		if pi < len(p) && (p[pi] == '?' || p[pi] == v[vi]) {
			pi++
			vi++
		} else if pi < len(p) && p[pi] == '*' {
			starIdx = pi
			matchIdx = vi
			pi++
		} else if starIdx != -1 {
			pi = starIdx + 1
			matchIdx++
			vi = matchIdx
		} else {
			return false
		}
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p)
}

func matchAnyWildcard(val string, patterns []string) bool {
	for _, p := range patterns {
		if matchWildcard(p, val) {
			return true
		}
	}
	return false
}

func matchFilter(filters map[string][]string, name, val string) bool {
	patterns, ok := filters[name]
	if !ok {
		return true
	}
	return matchAnyWildcard(val, patterns)
}

func matchFilterAny(filters map[string][]string, name string, vals []string) bool {
	patterns, ok := filters[name]
	if !ok {
		return true
	}
	for _, v := range vals {
		if matchAnyWildcard(v, patterns) {
			return true
		}
	}
	return false
}

// parseListParam extracts Prefix.1 .. Prefix.100 query parameters.
func parseListParam(f url.Values, prefix string) []string {
	prefix = strings.TrimSuffix(prefix, ".")
	var out []string
	for i := 1; i <= 100; i++ {
		v := f.Get(fmt.Sprintf("%s.%d", prefix, i))
		if v == "" {
			continue
		}
		out = append(out, v)
	}
	return out
}

// parseEC2Filters parses Filter.1..100.Name and Filter.N.Value.1..100 query parameters.
func parseEC2Filters(f url.Values) map[string][]string {
	out := map[string][]string{}
	for i := 1; i <= 100; i++ {
		name := f.Get(fmt.Sprintf("Filter.%d.Name", i))
		if name == "" {
			continue
		}
		vals := parseListParam(f, fmt.Sprintf("Filter.%d.Value", i))
		if len(vals) > 0 {
			out[name] = append(out[name], vals...)
		}
	}
	return out
}

// matchTagFilters evaluates tag:<Key>, tag-key, and tag-value filters with wildcards.
func matchTagFilters(filters map[string][]string, tags map[string]string) bool {
	for k, vals := range filters {
		switch {
		case strings.HasPrefix(k, "tag:"):
			tk := strings.TrimPrefix(k, "tag:")
			tv, exists := tags[tk]
			if !exists || !matchAnyWildcard(tv, vals) {
				return false
			}
		case k == "tag-key":
			matched := false
			for tk := range tags {
				if matchAnyWildcard(tk, vals) {
					matched = true
					break
				}
			}
			if !matched {
				return false
			}
		case k == "tag-value":
			matched := false
			for _, tv := range tags {
				if matchAnyWildcard(tv, vals) {
					matched = true
					break
				}
			}
			if !matched {
				return false
			}
		}
	}
	return true
}

func encodePageToken(offset int) string {
	return base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%s%d", pageTokenPrefix, offset)))
}

func decodePageToken(tok string) (int, error) {
	raw, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil {
		return 0, &paginationError{code: "InvalidNextToken", msg: "The token included in the request is invalid"}
	}
	s := string(raw)
	if !strings.HasPrefix(s, pageTokenPrefix) {
		return 0, &paginationError{code: "InvalidNextToken", msg: "The token included in the request is invalid"}
	}
	n, err := strconv.Atoi(strings.TrimPrefix(s, pageTokenPrefix))
	if err != nil || n < 0 {
		return 0, &paginationError{code: "InvalidNextToken", msg: "The token included in the request is invalid"}
	}
	return n, nil
}

// paginateSlice applies deterministic offset pagination only when MaxResults or NextToken is present.
func paginateSlice[T any](items []T, f url.Values, defaultMax, hardMax int) ([]T, string, error) {
	rawMax := strings.TrimSpace(f.Get("MaxResults"))
	rawTok := strings.TrimSpace(f.Get("NextToken"))
	if rawMax == "" && rawTok == "" {
		return items, "", nil
	}
	if defaultMax <= 0 {
		defaultMax = 100
	}
	limit := defaultMax
	if rawMax != "" {
		n, err := strconv.Atoi(rawMax)
		if err != nil || n <= 0 {
			return nil, "", &paginationError{code: "InvalidParameterValue", msg: "MaxResults must be a positive integer"}
		}
		limit = n
		if hardMax > 0 && limit > hardMax {
			limit = hardMax
		}
	}
	offset := 0
	if rawTok != "" {
		n, err := decodePageToken(rawTok)
		if err != nil {
			return nil, "", err
		}
		if (len(items) == 0 && n > 0) || (len(items) > 0 && n >= len(items)) {
			return nil, "", &paginationError{code: "InvalidNextToken", msg: "The token included in the request is invalid"}
		}
		offset = n
	}
	end := offset + limit
	if end > len(items) {
		end = len(items)
	}
	nextToken := ""
	if end < len(items) {
		nextToken = encodePageToken(end)
	}
	return items[offset:end], nextToken, nil
}

func nextTokenXML(token string) string {
	if token == "" {
		return ""
	}
	return "<nextToken>" + xmlEsc(token) + "</nextToken>"
}
