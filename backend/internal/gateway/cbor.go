package gateway

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/fxamacker/cbor/v2"
)

const smithyRPCV2CBORProtocol = "smithy-rpc-v2-cbor"

// targetPrefixToServiceMap maps Smithy RPC v2 CBOR target prefixes to AWS SigV4/IAM service names.
var targetPrefixToServiceMap = map[string]string{
	"GraniteServiceVersion20100801": "monitoring",
}

// cborTimestampFields lists AWS/CloudWatch response fields whose numeric epoch or RFC3339 string
// values must be emitted as RFC 8949 Tag 1 (epoch-seconds) for Smithy RPC v2 CBOR clients.
var cborTimestampFields = map[string]bool{
	"Timestamp":                          true,
	"AlarmConfigurationUpdatedTimestamp": true,
	"StateUpdatedTimestamp":              true,
	"StateTransitionedTimestamp":         true,
	"LastModified":                       true,
	"StartTime":                          true,
	"EndTime":                            true,
	"CreationDate":                       true,
	"LastUpdatedTimestamp":               true,
	"EvaluationStateUpdatedTimestamp":    true,
	"CreationTimestamp":                  true,
	"UpdatedTimestamp":                   true,
	"NextEvaluationTime":                 true,
	"StateTransitionTimestamp":           true,
}

var (
	cborDecMode, cborDecErr = cbor.DecOptions{
		DefaultMapType: reflect.TypeOf(map[string]any(nil)),
		TagsMd:         cbor.TagsAllowed,
		TimeTag:        cbor.DecTagOptional,
		TimeTagToAny:   cbor.TimeTagToTime,
	}.DecMode()

	cborEncMode, cborEncErr = cbor.EncOptions{
		Time:    cbor.TimeUnix,
		TimeTag: cbor.EncTagRequired,
	}.EncMode()
)

func isSmithyRPCV2CBOR(r *http.Request) bool {
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Smithy-Protocol")), "rpc-v2-cbor") {
		return true
	}
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/cbor") {
		if _, _, ok := parseSmithyRPCV2Path(r.URL.EscapedPath()); ok {
			return true
		}
	}
	return false
}

// parseSmithyRPCV2Path parses /service/<TargetPrefix>/operation/<Operation>.
func parseSmithyRPCV2Path(escapedPath string) (targetPrefix, operation string, ok bool) {
	trimmed := strings.TrimPrefix(strings.TrimSuffix(escapedPath, "/"), "/")
	parts := strings.Split(trimmed, "/")
	if len(parts) != 4 || parts[0] != "service" || parts[2] != "operation" {
		return "", "", false
	}
	tp, err := url.PathUnescape(parts[1])
	if err != nil || tp == "" || strings.ContainsAny(tp, "/ \t\r\n") {
		return "", "", false
	}
	op, err := url.PathUnescape(parts[3])
	if err != nil || op == "" || strings.ContainsAny(op, "/ \t\r\n") {
		return "", "", false
	}
	return tp, op, true
}

func targetPrefixToService(targetPrefix, sigv4Service string) string {
	if svc, ok := targetPrefixToServiceMap[targetPrefix]; ok {
		return svc
	}
	if sigv4Service != "" {
		return strings.ToLower(sigv4Service)
	}
	return strings.ToLower(targetPrefix)
}

func decodeCBORPayload(body []byte) (map[string]any, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return map[string]any{}, nil
	}
	if cborDecErr != nil {
		return nil, cborDecErr
	}
	var raw any
	if err := cborDecMode.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("invalid CBOR payload: %w", err)
	}
	if raw == nil {
		return map[string]any{}, nil
	}
	norm := normalizeCBORValueForJSON(raw)
	m, ok := norm.(map[string]any)
	if !ok {
		return nil, errors.New("CBOR request payload must be a map")
	}
	return m, nil
}

func timeToEpochNumber(t time.Time) any {
	if t.Nanosecond() == 0 {
		return t.Unix()
	}
	return float64(t.Unix()) + float64(t.Nanosecond())/1e9
}

func normalizeCBORValueForJSON(v any) any {
	switch tv := v.(type) {
	case time.Time:
		return timeToEpochNumber(tv)
	case cbor.Tag:
		return normalizeCBORValueForJSON(tv.Content)
	case map[string]any:
		out := make(map[string]any, len(tv))
		for k, val := range tv {
			out[k] = normalizeCBORValueForJSON(val)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(tv))
		for k, val := range tv {
			out[fmt.Sprint(k)] = normalizeCBORValueForJSON(val)
		}
		return out
	case []any:
		out := make([]any, len(tv))
		for i, elem := range tv {
			out[i] = normalizeCBORValueForJSON(elem)
		}
		return out
	default:
		return v
	}
}

func marshalCBORPayloadAsJSON(cborBody []byte) ([]byte, error) {
	payload, err := decodeCBORPayload(cborBody)
	if err != nil {
		return nil, err
	}
	return json.Marshal(payload)
}

func parseJSONNumber(n json.Number) any {
	s := n.String()
	if !strings.ContainsAny(s, ".eE") {
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			return i
		}
		if u, err := strconv.ParseUint(s, 10, 64); err == nil {
			return u
		}
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return f
	}
	return s
}

func parseTimestampEpoch(v any) (any, bool) {
	switch tv := v.(type) {
	case json.Number:
		num := parseJSONNumber(tv)
		switch num.(type) {
		case int64, uint64, float64:
			return num, true
		}
		return nil, false
	case int64, uint64, float64, int:
		return tv, true
	case string:
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05"} {
			if t, err := time.Parse(layout, tv); err == nil {
				return timeToEpochNumber(t.UTC()), true
			}
		}
		return nil, false
	default:
		return nil, false
	}
}

func tagTimestampsForCBOR(v any) any {
	switch tv := v.(type) {
	case json.Number:
		return parseJSONNumber(tv)
	case map[string]any:
		out := make(map[string]any, len(tv))
		for k, val := range tv {
			if cborTimestampFields[k] {
				if epoch, ok := parseTimestampEpoch(val); ok {
					out[k] = cbor.Tag{Number: 1, Content: epoch}
					continue
				}
			}
			if k == "Timestamps" {
				if arr, ok := val.([]any); ok {
					tagged := make([]any, len(arr))
					for i, elem := range arr {
						if epoch, ok := parseTimestampEpoch(elem); ok {
							tagged[i] = cbor.Tag{Number: 1, Content: epoch}
						} else {
							tagged[i] = tagTimestampsForCBOR(elem)
						}
					}
					out[k] = tagged
					continue
				}
			}
			out[k] = tagTimestampsForCBOR(val)
		}
		return out
	case []any:
		out := make([]any, len(tv))
		for i, elem := range tv {
			out[i] = tagTimestampsForCBOR(elem)
		}
		return out
	default:
		return v
	}
}

func transcodeJSONToCBOR(jsonBody []byte) ([]byte, error) {
	if cborEncErr != nil {
		return nil, cborEncErr
	}
	trimmed := bytes.TrimSpace(jsonBody)
	if len(trimmed) == 0 {
		return cborEncMode.Marshal(map[string]any{})
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var parsed any
	if err := dec.Decode(&parsed); err != nil {
		return nil, err
	}
	return cborEncMode.Marshal(tagTimestampsForCBOR(parsed))
}

func truncateCBORErrorMessage(raw []byte) string {
	msg := strings.TrimSpace(string(raw))
	const maxLen = 512
	const ellipsis = "..."
	if len(msg) > maxLen {
		cut := maxLen - len(ellipsis)
		for cut > 0 && !utf8.RuneStart(msg[cut]) {
			cut--
		}
		return msg[:cut] + ellipsis
	}
	if msg == "" {
		return "upstream emulator returned an error"
	}
	return msg
}

func writeCBORError(w http.ResponseWriter, status int, code, message string) {
	if cborEncErr != nil {
		http.Error(w, message, status)
		return
	}
	body, err := cborEncMode.Marshal(map[string]string{
		"__type":  code,
		"message": message,
	})
	if err != nil {
		http.Error(w, message, status)
		return
	}
	w.Header().Set("Content-Type", "application/cbor")
	w.Header().Set("Smithy-Protocol", "rpc-v2-cbor")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}
