package gateway

import (
	"bytes"
	"regexp"
	"strings"
)

// NormalizeAccountID bidirectionally rewrites standalone AWS account IDs and ARN account segments
// between fromID and toID without corrupting binary payloads or longer numeric strings (e.g., 1000000000000).
func NormalizeAccountID(body []byte, contentType, fromID, toID string) []byte {
	if len(body) == 0 || fromID == "" || toID == "" || fromID == toID {
		return body
	}
	ct := strings.ToLower(contentType)
	if !strings.Contains(ct, "xml") && !strings.Contains(ct, "json") && !strings.Contains(ct, "x-www-form-urlencoded") {
		return body
	}
	if !bytes.Contains(body, []byte(fromID)) {
		return body
	}
	escaped := regexp.QuoteMeta(fromID)
	// Match account ID framed by raw or URL-encoded delimiters (%3A, %2F, %2C, %22); run twice so adjacent IDs both rewrite.
	re := regexp.MustCompile(`(?i)(^|[:">,\s=/]|%3a|%2f|%2c|%22)` + escaped + `($|[:<",\s/&]|%3a|%2f|%2c|%22)`)
	out := re.ReplaceAll(body, []byte("${1}"+toID+"${2}"))
	if bytes.Contains(out, []byte(fromID)) {
		out = re.ReplaceAll(out, []byte("${1}"+toID+"${2}"))
	}
	return out
}
