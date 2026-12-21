package observability

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// EvaluateCompositeAlarmRule evaluates simple CloudWatch composite alarm rules like:
// ALARM("a") AND OK("b"), ALARM("a") OR ALARM("b"), NOT ALARM("c").
func EvaluateCompositeAlarmRule(rule string, states map[string]string) bool {
	re := regexp.MustCompile(`(?i)(ALARM|OK|INSUFFICIENT_DATA)\s*\(\s*"?([^")]+)"?\s*\)`)
	evalClause := func(clause string) bool {
		c := strings.TrimSpace(clause)
		neg := false
		if strings.HasPrefix(strings.ToUpper(c), "NOT ") {
			neg = true
			c = strings.TrimSpace(c[4:])
		}
		m := re.FindStringSubmatch(c)
		if len(m) != 3 {
			return false
		}
		want := strings.ToUpper(m[1])
		name := strings.TrimSpace(m[2])
		got := strings.ToUpper(states[name])
		res := got == want
		if neg {
			return !res
		}
		return res
	}
	orParts := regexp.MustCompile(`(?i)\s+OR\s+`).Split(rule, -1)
	for _, orPart := range orParts {
		andParts := regexp.MustCompile(`(?i)\s+AND\s+`).Split(orPart, -1)
		allOK := true
		for _, ap := range andParts {
			if !evalClause(ap) {
				allOK = false
				break
			}
		}
		if allOK {
			return true
		}
	}
	return false
}

// FormatFlowLogRecord formats a v2 AWS VPC Flow Log line.
func FormatFlowLogRecord(acct, eniID, srcIP, dstIP string, srcPort, dstPort, proto, packets, bytes int, start, end int64, action string) string {
	return fmt.Sprintf("2 %s %s %s %s %d %d %d %d %d %d %d %s OK",
		acct, eniID, srcIP, dstIP, srcPort, dstPort, proto, packets, bytes, start, end, strings.ToUpper(action))
}

// BuildCloudTrailDigest generates a CloudTrail log file integrity digest JSON payload.
func BuildCloudTrailDigest(acct, reg, bucket, key string, logBytes []byte, prevHash string) ([]byte, string) {
	sum := sha256.Sum256(logBytes)
	hashHex := hex.EncodeToString(sum[:])
	now := time.Now().UTC().Format(time.RFC3339)
	doc := map[string]any{
		"awsAccountId":           acct,
		"digestStartTime":        now,
		"digestEndTime":          now,
		"digestS3Bucket":         bucket,
		"previousDigestHashValue": prevHash,
		"hashAlgorithm":          "SHA-256",
		"logFiles": []map[string]any{
			{
				"s3Bucket":  bucket,
				"s3Object":  key,
				"hashValue": hashHex,
				"hashAlgorithm": "SHA-256",
			},
		},
	}
	raw, _ := json.Marshal(doc)
	return raw, hashHex
}
