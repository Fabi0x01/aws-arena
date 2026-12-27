package observability

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// EvaluateCompositeAlarmRule evaluates CloudWatch composite alarm boolean rules
// using a recursive-descent AST parser supporting nested parentheses, precedence
// (NOT > AND > OR), ALARM("name"), OK("name"), INSUFFICIENT_DATA("name"), TRUE, and FALSE.
func EvaluateCompositeAlarmRule(rule string, states map[string]string) bool {
	tokens := tokenizeAlarmRule(rule)
	p := &alarmRuleParser{tokens: tokens, states: states}
	return p.parseOr()
}

type alarmToken struct {
	kind string // LPAREN, RPAREN, AND, OR, NOT, TRUE, FALSE, PRED, EOF
	pred string // ALARM | OK | INSUFFICIENT_DATA
	name string
}

func tokenizeAlarmRule(rule string) []alarmToken {
	var out []alarmToken
	s := rule
	i := 0
	for i < len(s) {
		ch := s[i]
		if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' {
			i++
			continue
		}
		if ch == '(' {
			out = append(out, alarmToken{kind: "LPAREN"})
			i++
			continue
		}
		if ch == ')' {
			out = append(out, alarmToken{kind: "RPAREN"})
			i++
			continue
		}
		// Read word
		start := i
		for i < len(s) && s[i] != ' ' && s[i] != '\t' && s[i] != '\n' && s[i] != '\r' && s[i] != '(' && s[i] != ')' {
			i++
		}
		word := strings.ToUpper(s[start:i])
		switch word {
		case "AND":
			out = append(out, alarmToken{kind: "AND"})
		case "OR":
			out = append(out, alarmToken{kind: "OR"})
		case "NOT":
			out = append(out, alarmToken{kind: "NOT"})
		case "TRUE":
			out = append(out, alarmToken{kind: "TRUE"})
		case "FALSE":
			out = append(out, alarmToken{kind: "FALSE"})
		case "ALARM", "OK", "INSUFFICIENT_DATA":
			for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
				i++
			}
			if i < len(s) && s[i] == '(' {
				i++
				for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
					i++
				}
				var nameB strings.Builder
				if i < len(s) && (s[i] == '"' || s[i] == '\'') {
					q := s[i]
					i++
					for i < len(s) && s[i] != q {
						nameB.WriteByte(s[i])
						i++
					}
					if i < len(s) && s[i] == q {
						i++
					}
				} else {
					for i < len(s) && s[i] != ')' {
						nameB.WriteByte(s[i])
						i++
					}
				}
				for i < len(s) && s[i] != ')' {
					i++
				}
				if i < len(s) && s[i] == ')' {
					i++
				}
				out = append(out, alarmToken{kind: "PRED", pred: word, name: strings.TrimSpace(nameB.String())})
			}
		}
	}
	out = append(out, alarmToken{kind: "EOF"})
	return out
}

type alarmRuleParser struct {
	tokens []alarmToken
	pos    int
	states map[string]string
}

func (p *alarmRuleParser) peek() alarmToken {
	if p.pos >= len(p.tokens) {
		return alarmToken{kind: "EOF"}
	}
	return p.tokens[p.pos]
}

func (p *alarmRuleParser) next() alarmToken {
	tok := p.peek()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	return tok
}

func (p *alarmRuleParser) parseOr() bool {
	left := p.parseAnd()
	for p.peek().kind == "OR" {
		p.next()
		right := p.parseAnd()
		left = left || right
	}
	return left
}

func (p *alarmRuleParser) parseAnd() bool {
	left := p.parseNot()
	for p.peek().kind == "AND" {
		p.next()
		right := p.parseNot()
		left = left && right
	}
	return left
}

func (p *alarmRuleParser) parseNot() bool {
	if p.peek().kind == "NOT" {
		p.next()
		return !p.parseNot()
	}
	return p.parsePrimary()
}

func (p *alarmRuleParser) parsePrimary() bool {
	tok := p.next()
	switch tok.kind {
	case "TRUE":
		return true
	case "FALSE":
		return false
	case "PRED":
		return strings.ToUpper(p.states[tok.name]) == tok.pred
	case "LPAREN":
		val := p.parseOr()
		if p.peek().kind == "RPAREN" {
			p.next()
		}
		return val
	default:
		return false
	}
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
		"awsAccountId":            acct,
		"digestStartTime":         now,
		"digestEndTime":           now,
		"digestS3Bucket":          bucket,
		"previousDigestHashValue": prevHash,
		"hashAlgorithm":           "SHA-256",
		"logFiles": []map[string]any{
			{
				"s3Bucket":      bucket,
				"s3Object":      key,
				"hashValue":     hashHex,
				"hashAlgorithm": "SHA-256",
			},
		},
	}
	raw, _ := json.Marshal(doc)
	return raw, hashHex
}
