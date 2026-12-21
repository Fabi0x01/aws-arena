package iot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

var sqlFromRe = regexp.MustCompile(`(?is)^\s*SELECT\s+(.*?)\s+FROM\s+['"]([^'"]+)['"](?:\s+WHERE\s+(.*))?\s*$`)

// ParsedRule captures the clauses of an AWS IoT SQL topic rule.
type ParsedRule struct {
	SelectFields []string
	TopicFilter  string
	WhereClause  string
}

func ParseSQLRule(sqlStr string) (ParsedRule, bool) {
	m := sqlFromRe.FindStringSubmatch(strings.TrimSpace(sqlStr))
	if len(m) != 4 {
		return ParsedRule{}, false
	}
	rawSelect := strings.TrimSpace(m[1])
	var fields []string
	if rawSelect != "*" && rawSelect != "" {
		for _, part := range strings.Split(rawSelect, ",") {
			if f := strings.TrimSpace(part); f != "" {
				fields = append(fields, f)
			}
		}
	}
	return ParsedRule{
		SelectFields: fields,
		TopicFilter:  strings.TrimSpace(m[2]),
		WhereClause:  strings.TrimSpace(m[3]),
	}, true
}

// EvaluateSQLRule evaluates a parsed IoT SQL rule against an incoming topic and JSON payload.
// Returns (projectedJSON, matched).
func EvaluateSQLRule(rule ParsedRule, topic string, payload []byte) ([]byte, bool) {
	if !TopicMatches(rule.TopicFilter, topic) {
		return nil, false
	}
	var doc map[string]any
	if len(payload) > 0 {
		_ = json.Unmarshal(payload, &doc)
	}
	if doc == nil {
		doc = map[string]any{}
	}
	if rule.WhereClause != "" {
		if !evalWhere(rule.WhereClause, topic, doc) {
			return nil, false
		}
	}
	if len(rule.SelectFields) == 0 {
		return append([]byte(nil), payload...), true
	}
	proj := make(map[string]any, len(rule.SelectFields))
	for _, f := range rule.SelectFields {
		alias := f
		expr := f
		upper := strings.ToUpper(f)
		if idx := strings.Index(upper, " AS "); idx > 0 {
			expr = strings.TrimSpace(f[:idx])
			alias = strings.TrimSpace(f[idx+4:])
		}
		if expr == "*" {
			for k, v := range doc {
				proj[k] = v
			}
			continue
		}
		proj[alias] = resolveRuleValue(expr, topic, doc)
	}
	out, _ := json.Marshal(proj)
	return out, true
}

func evalWhere(clause, topic string, doc map[string]any) bool {
	// Split top-level OR
	for _, orPart := range splitKeywordOutsideQuotes(clause, "OR") {
		allTrue := true
		for _, andPart := range splitKeywordOutsideQuotes(orPart, "AND") {
			if !evalPredicate(strings.TrimSpace(andPart), topic, doc) {
				allTrue = false
				break
			}
		}
		if allTrue {
			return true
		}
	}
	return false
}

func splitKeywordOutsideQuotes(s, kw string) []string {
	var parts []string
	var cur strings.Builder
	inQuote := byte(0)
	upper := strings.ToUpper(s)
	kwLen := len(kw)
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inQuote != 0 {
			if ch == inQuote {
				inQuote = 0
			}
			cur.WriteByte(ch)
			continue
		}
		if ch == '\'' || ch == '"' {
			inQuote = ch
			cur.WriteByte(ch)
			continue
		}
		if i+kwLen <= len(s) && upper[i:i+kwLen] == kw {
			prevWS := i == 0 || s[i-1] == ' ' || s[i-1] == '\t' || s[i-1] == ')'
			nextWS := i+kwLen == len(s) || s[i+kwLen] == ' ' || s[i+kwLen] == '\t' || s[i+kwLen] == '('
			if prevWS && nextWS {
				parts = append(parts, cur.String())
				cur.Reset()
				i += kwLen - 1
				continue
			}
		}
		cur.WriteByte(ch)
	}
	if cur.Len() > 0 {
		parts = append(parts, cur.String())
	}
	return parts
}

func evalPredicate(expr, topic string, doc map[string]any) bool {
	expr = strings.TrimSpace(expr)
	if strings.HasPrefix(expr, "(") && strings.HasSuffix(expr, ")") {
		return evalWhere(expr[1:len(expr)-1], topic, doc)
	}
	for _, op := range []string{"!=", "<>", ">=", "<=", "=", ">", "<"} {
		if idx := strings.Index(expr, op); idx > 0 {
			lhs := resolveRuleValue(strings.TrimSpace(expr[:idx]), topic, doc)
			rhs := resolveRuleValue(strings.TrimSpace(expr[idx+len(op):]), topic, doc)
			return compareValues(lhs, rhs, op)
		}
	}
	v := resolveRuleValue(expr, topic, doc)
	if b, ok := v.(bool); ok {
		return b
	}
	return v != nil && v != "" && v != false
}

func resolveRuleValue(token, topic string, doc map[string]any) any {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil
	}
	if (strings.HasPrefix(token, "'") && strings.HasSuffix(token, "'")) ||
		(strings.HasPrefix(token, "\"") && strings.HasSuffix(token, "\"")) {
		return token[1 : len(token)-1]
	}
	switch strings.ToLower(token) {
	case "true":
		return true
	case "false":
		return false
	case "null":
		return nil
	case "topic()":
		return topic
	case "timestamp()":
		return time.Now().UTC().UnixMilli()
	}
	if f, err := strconv.ParseFloat(token, 64); err == nil {
		return f
	}
	var cur any = doc
	for _, seg := range strings.Split(token, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[seg]
	}
	return cur
}

func compareValues(lhs, rhs any, op string) bool {
	lf, lNum := toFloat(lhs)
	rf, rNum := toFloat(rhs)
	if lNum && rNum {
		switch op {
		case "=":
			return lf == rf
		case "!=", "<>":
			return lf != rf
		case ">":
			return lf > rf
		case ">=":
			return lf >= rf
		case "<":
			return lf < rf
		case "<=":
			return lf <= rf
		}
	}
	ls := fmt.Sprint(lhs)
	rs := fmt.Sprint(rhs)
	if lhs == nil {
		ls = ""
	}
	if rhs == nil {
		rs = ""
	}
	switch op {
	case "=":
		return ls == rs
	case "!=", "<>":
		return ls != rs
	case ">":
		return ls > rs
	case ">=":
		return ls >= rs
	case "<":
		return ls < rs
	case "<=":
		return ls <= rs
	}
	return false
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	}
	return 0, false
}

func substituteRuleTemplate(tmpl, topic string) string {
	out := strings.ReplaceAll(tmpl, "${topic()}", topic)
	out = strings.ReplaceAll(out, "${timestamp()}", strconv.FormatInt(time.Now().UTC().UnixMilli(), 10))
	return out
}

func (s *Service) dispatchRuleActions(sid, acct, reg, topic string, rule TopicRule, projected []byte) {
	for _, action := range rule.Actions {
		if fn := s.getActionHook(); fn != nil {
			fn(rule.RuleName, topic, action, projected)
		}
		if rep, ok := action["republish"].(map[string]any); ok {
			if targetTopic, _ := rep["topic"].(string); targetTopic != "" {
				qos := byte(0)
				if q, ok := toFloat(rep["qos"]); ok {
					qos = byte(int(q) & 1)
				}
				s.broker.publishInternal(sid, substituteRuleTemplate(targetTopic, topic), projected, qos, false, false)
			}
			continue
		}
		gw, seedFn := s.getGateway()
		if gw == nil || seedFn == nil {
			continue
		}
		caller := seedFn(sid)
		if caller == nil {
			continue
		}
		ctx := context.Background()
		if l, ok := action["lambda"].(map[string]any); ok {
			if fnARN, _ := l["functionArn"].(string); fnARN != "" {
				fnName := fnARN
				if idx := strings.LastIndex(fnARN, ":function:"); idx >= 0 {
					fnName = fnARN[idx+len(":function:"):]
				}
				s.invokeGateway(ctx, gw, caller, "lambda", reg, http.MethodPost, "/2015-03-31/functions/"+url.PathEscape(fnName)+"/invocations", "Invoke", projected, "application/json")
			}
		}
		if sqsAct, ok := action["sqs"].(map[string]any); ok {
			if qURL, _ := sqsAct["queueUrl"].(string); qURL != "" {
				body := url.Values{
					"Action":      {"SendMessage"},
					"QueueUrl":    {qURL},
					"MessageBody": {string(projected)},
				}.Encode()
				s.invokeGateway(ctx, gw, caller, "sqs", reg, http.MethodPost, "/", "SendMessage", []byte(body), "application/x-www-form-urlencoded")
			}
		}
		if snsAct, ok := action["sns"].(map[string]any); ok {
			if tARN, _ := snsAct["targetArn"].(string); tARN != "" {
				body := url.Values{
					"Action":   {"Publish"},
					"TopicArn": {tARN},
					"Message":  {string(projected)},
				}.Encode()
				s.invokeGateway(ctx, gw, caller, "sns", reg, http.MethodPost, "/", "Publish", []byte(body), "application/x-www-form-urlencoded")
			}
		}
		if s3Act, ok := action["s3"].(map[string]any); ok {
			bucket, _ := s3Act["bucketName"].(string)
			key, _ := s3Act["key"].(string)
			if bucket != "" && key != "" {
				key = substituteRuleTemplate(key, topic)
				s.invokeGateway(ctx, gw, caller, "s3", reg, http.MethodPut, "/"+bucket+"/"+strings.TrimPrefix(key, "/"), "PutObject", projected, "application/json")
			}
		}
		if ddbAct, ok := action["dynamoDBv2"].(map[string]any); ok {
			if putItem, ok := ddbAct["putItem"].(map[string]any); ok {
				if tbl, _ := putItem["tableName"].(string); tbl != "" {
					item := map[string]any{
						"topic":     map[string]string{"S": topic},
						"timestamp": map[string]string{"N": strconv.FormatInt(time.Now().UTC().UnixMilli(), 10)},
						"payload":   map[string]string{"S": string(projected)},
					}
					raw, _ := json.Marshal(map[string]any{"TableName": tbl, "Item": item})
					s.invokeGatewayJSON(ctx, gw, caller, "dynamodb", reg, "DynamoDB_20120810.PutItem", "PutItem", raw)
				}
			}
		}
		if ddbAct, ok := action["dynamoDB"].(map[string]any); ok {
			tbl, _ := ddbAct["tableName"].(string)
			hk, _ := ddbAct["hashKeyField"].(string)
			hv, _ := ddbAct["hashKeyValue"].(string)
			if tbl != "" && hk != "" {
				hv = substituteRuleTemplate(hv, topic)
				if hv == "" {
					hv = topic
				}
				item := map[string]any{
					hk:        map[string]string{"S": hv},
					"payload": map[string]string{"S": string(projected)},
				}
				raw, _ := json.Marshal(map[string]any{"TableName": tbl, "Item": item})
				s.invokeGatewayJSON(ctx, gw, caller, "dynamodb", reg, "DynamoDB_20120810.PutItem", "PutItem", raw)
			}
		}
	}
}

func (s *Service) invokeGateway(ctx context.Context, gw *gateway.Gateway, caller *sts.CallerIdentity, svc, reg, method, path, _ string, body []byte, contentType string) {
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req = req.WithContext(ctx)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	gateway.SignRequestV4(req, body, caller.AccessKeyID, caller.SecretAccessKey, reg, svc, time.Now().UTC())
	rr := httptest.NewRecorder()
	gw.ServeHTTP(rr, req)
}

func (s *Service) invokeGatewayJSON(ctx context.Context, gw *gateway.Gateway, caller *sts.CallerIdentity, svc, reg, target, _ string, body []byte) {
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	req = req.WithContext(ctx)
	req.Header.Set("Content-Type", "application/x-amz-json-1.0")
	req.Header.Set("X-Amz-Target", target)
	gateway.SignRequestV4(req, body, caller.AccessKeyID, caller.SecretAccessKey, reg, svc, time.Now().UTC())
	rr := httptest.NewRecorder()
	gw.ServeHTTP(rr, req)
}
