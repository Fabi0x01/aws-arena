package gateway

import (
	"bytes"
	"regexp"
	"strings"
)

// NormalizeAccountID bidirectionally rewrites standalone AWS account IDs and ARN account segments
// between fromID and toID without corrupting longer numeric strings (e.g., 1000000000000).
func NormalizeAccountID(body []byte, contentType, fromID, toID string) []byte {
	if len(body) == 0 || fromID == "" || toID == "" || fromID == toID {
		return body
	}
	if !bytes.Contains(body, []byte(fromID)) {
		return body
	}
	escaped := regexp.QuoteMeta(fromID)
	// Match account ID only when framed by ARN colons, XML tags, JSON quotes, or whitespace/delimiters.
	re := regexp.MustCompile(`(^|[:">,\s=])` + escaped + `($|[:<",\s/])`)
	ct := strings.ToLower(contentType)
	_ = ct
	return re.ReplaceAll(body, []byte("${1}"+toID+"${2}"))
}
