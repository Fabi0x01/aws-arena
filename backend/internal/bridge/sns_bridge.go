package bridge

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
)

type snsSubscription struct {
	SubscriptionArn    string `json:"subscription_arn"`
	TopicArn           string `json:"topic_arn"`
	Protocol           string `json:"protocol"`
	Endpoint           string `json:"endpoint"`
	FilterPolicy       string `json:"filter_policy,omitempty"`
	FilterPolicyScope  string `json:"filter_policy_scope,omitempty"`
	RawMessageDelivery bool   `json:"raw_message_delivery,omitempty"`
	RedrivePolicy      string `json:"redrive_policy,omitempty"`
}

type snsSubEntry struct {
	TopicArn string                      `json:"topic_arn"`
	Subs     map[string]*snsSubscription `json:"subs"`
}

func snsTopicCacheKey(sid, acct, reg, topicARN string) string {
	return sid + "|" + acct + "|" + reg + "|" + topicARN
}

func cloneSNSSubEntry(e *snsSubEntry) snsSubEntry {
	subs := make(map[string]*snsSubscription, len(e.Subs))
	for k, v := range e.Subs {
		cp := *v
		subs[k] = &cp
	}
	return snsSubEntry{TopicArn: e.TopicArn, Subs: subs}
}

func parseSNSForm(ev gateway.PostResponseEvent) url.Values {
	vals := url.Values{}
	if len(ev.ReqBody) > 0 {
		if parsed, err := url.ParseQuery(string(ev.ReqBody)); err == nil {
			for k, vs := range parsed {
				vals[k] = append(vals[k], vs...)
			}
		}
	}
	if ev.Request != nil {
		for k, vs := range ev.Request.URL.Query() {
			if _, exists := vals[k]; !exists {
				vals[k] = append(vals[k], vs...)
			}
		}
	}
	return vals
}

func extractSNSAttributes(vals url.Values, prefix string) map[string]string {
	out := map[string]string{}
	idxKey := map[string]string{}
	idxVal := map[string]string{}
	for k, vs := range vals {
		if len(vs) == 0 || !strings.HasPrefix(k, prefix) {
			continue
		}
		rest := strings.TrimPrefix(k, prefix)
		parts := strings.Split(rest, ".")
		if len(parts) != 2 {
			continue
		}
		switch parts[1] {
		case "key", "Name":
			idxKey[parts[0]] = vs[0]
		case "value", "Value":
			idxVal[parts[0]] = vs[0]
		}
	}
	for idx, key := range idxKey {
		out[key] = idxVal[idx]
	}
	return out
}

func extractSNSMessageAttributes(vals url.Values, prefix string) map[string]map[string]string {
	out := map[string]map[string]string{}
	idxName := map[string]string{}
	idxType := map[string]string{}
	idxVal := map[string]string{}
	for k, vs := range vals {
		if len(vs) == 0 || !strings.HasPrefix(k, prefix) {
			continue
		}
		rest := strings.TrimPrefix(k, prefix)
		parts := strings.Split(rest, ".")
		if len(parts) < 2 {
			continue
		}
		switch {
		case parts[1] == "Name":
			idxName[parts[0]] = vs[0]
		case parts[1] == "Value" && len(parts) == 3 && parts[2] == "DataType":
			idxType[parts[0]] = vs[0]
		case parts[1] == "Value" && len(parts) == 3 && (parts[2] == "StringValue" || parts[2] == "BinaryValue"):
			idxVal[parts[0]] = vs[0]
		}
	}
	for idx, name := range idxName {
		if name == "" {
			continue
		}
		dt := idxType[idx]
		if dt == "" {
			dt = "String"
		}
		out[name] = map[string]string{
			"Type":  dt,
			"Value": idxVal[idx],
		}
	}
	return out
}

func (m *Manager) handleSNSPostResponse(ev gateway.PostResponseEvent) {
	if ev.Status >= 400 {
		return
	}
	sid, acct, reg := ev.SessionID, ev.AccountID, ev.Region
	vals := parseSNSForm(ev)

	switch ev.Operation {
	case "Subscribe":
		topicARN := strings.TrimSpace(vals.Get("TopicArn"))
		protocol := strings.ToLower(strings.TrimSpace(vals.Get("Protocol")))
		endpoint := strings.TrimSpace(vals.Get("Endpoint"))
		if topicARN == "" || protocol == "" || endpoint == "" {
			return
		}
		var resp struct {
			SubscriptionArn string `xml:"SubscribeResult>SubscriptionArn"`
		}
		subARN := ""
		if xml.Unmarshal(ev.RespBody, &resp) == nil {
			subARN = strings.TrimSpace(resp.SubscriptionArn)
		}
		if subARN == "" || subARN == "pending confirmation" {
			subARN = topicARN + ":" + newEventID()
		}
		attrs := extractSNSAttributes(vals, "Attributes.entry.")
		rawDeliv := strings.EqualFold(attrs["RawMessageDelivery"], "true")
		sub := &snsSubscription{
			SubscriptionArn:    subARN,
			TopicArn:           topicARN,
			Protocol:           protocol,
			Endpoint:           endpoint,
			FilterPolicy:       attrs["FilterPolicy"],
			FilterPolicyScope:  attrs["FilterPolicyScope"],
			RawMessageDelivery: rawDeliv,
			RedrivePolicy:      attrs["RedrivePolicy"],
		}
		key := snsTopicCacheKey(sid, acct, reg, topicARN)
		m.mu.Lock()
		entry := m.snsSubs[key]
		if entry == nil {
			entry = &snsSubEntry{TopicArn: topicARN, Subs: make(map[string]*snsSubscription)}
			m.snsSubs[key] = entry
		}
		entry.Subs[subARN] = sub
		gen := m.sessionGen[sid]
		kgen := m.bumpKeyGenLocked("sns_sub", key)
		snap := cloneSNSSubEntry(entry)
		m.mu.Unlock()
		m.persistBridgeState(sid, gen, kgen, "sns_sub", key, snap)

	case "SetSubscriptionAttributes":
		subARN := strings.TrimSpace(vals.Get("SubscriptionArn"))
		attrName := strings.TrimSpace(vals.Get("AttributeName"))
		attrVal := vals.Get("AttributeValue")
		if subARN == "" || attrName == "" {
			return
		}
		prefix := sid + "|" + acct + "|" + reg + "|"
		var snap *snsSubEntry
		var key string
		var gen, kgen uint64
		m.mu.Lock()
		for k, entry := range m.snsSubs {
			if !strings.HasPrefix(k, prefix) {
				continue
			}
			if sub, ok := entry.Subs[subARN]; ok {
				switch attrName {
				case "FilterPolicy":
					sub.FilterPolicy = attrVal
				case "FilterPolicyScope":
					sub.FilterPolicyScope = attrVal
				case "RawMessageDelivery":
					sub.RawMessageDelivery = strings.EqualFold(attrVal, "true")
				case "RedrivePolicy":
					sub.RedrivePolicy = attrVal
				}
				key = k
				gen = m.sessionGen[sid]
				kgen = m.bumpKeyGenLocked("sns_sub", key)
				cp := cloneSNSSubEntry(entry)
				snap = &cp
				break
			}
		}
		m.mu.Unlock()
		if snap != nil {
			m.persistBridgeState(sid, gen, kgen, "sns_sub", key, *snap)
		}

	case "Unsubscribe":
		subARN := strings.TrimSpace(vals.Get("SubscriptionArn"))
		if subARN == "" {
			return
		}
		prefix := sid + "|" + acct + "|" + reg + "|"
		var snap *snsSubEntry
		var key string
		var gen, kgen uint64
		var empty bool
		m.mu.Lock()
		for k, entry := range m.snsSubs {
			if !strings.HasPrefix(k, prefix) {
				continue
			}
			if _, ok := entry.Subs[subARN]; ok {
				delete(entry.Subs, subARN)
				key = k
				gen = m.sessionGen[sid]
				kgen = m.bumpKeyGenLocked("sns_sub", key)
				if len(entry.Subs) == 0 {
					delete(m.snsSubs, k)
					empty = true
				} else {
					cp := cloneSNSSubEntry(entry)
					snap = &cp
				}
				break
			}
		}
		m.mu.Unlock()
		if empty {
			m.deleteBridgeState(sid, gen, kgen, "sns_sub", key)
		} else if snap != nil {
			m.persistBridgeState(sid, gen, kgen, "sns_sub", key, *snap)
		}

	case "DeleteTopic":
		topicARN := strings.TrimSpace(vals.Get("TopicArn"))
		if topicARN == "" {
			return
		}
		key := snsTopicCacheKey(sid, acct, reg, topicARN)
		m.mu.Lock()
		delete(m.snsSubs, key)
		gen := m.sessionGen[sid]
		kgen := m.bumpKeyGenLocked("sns_sub", key)
		m.mu.Unlock()
		m.deleteBridgeState(sid, gen, kgen, "sns_sub", key)

	case "Publish":
		topicARN := strings.TrimSpace(vals.Get("TopicArn"))
		if topicARN == "" {
			return
		}
		msg := vals.Get("Message")
		subj := vals.Get("Subject")
		attrs := extractSNSMessageAttributes(vals, "MessageAttributes.entry.")
		var msgID string
		var resp struct {
			MessageId string `xml:"PublishResult>MessageId"`
		}
		if xml.Unmarshal(ev.RespBody, &resp) == nil {
			msgID = strings.TrimSpace(resp.MessageId)
		}
		if msgID == "" {
			msgID = newEventID()
		}
		m.fanoutSNSPublish(sid, acct, reg, topicARN, msgID, subj, msg, attrs)

	case "PublishBatch":
		topicARN := strings.TrimSpace(vals.Get("TopicArn"))
		if topicARN == "" {
			return
		}
		// Extract batch entries PublishBatchRequestEntries.member.N.*
		idxs := map[string]bool{}
		for k := range vals {
			if strings.HasPrefix(k, "PublishBatchRequestEntries.member.") {
				rest := strings.TrimPrefix(k, "PublishBatchRequestEntries.member.")
				idx, _, _ := strings.Cut(rest, ".")
				if idx != "" {
					idxs[idx] = true
				}
			}
		}
		for idx := range idxs {
			pfx := "PublishBatchRequestEntries.member." + idx + "."
			msg := vals.Get(pfx + "Message")
			subj := vals.Get(pfx + "Subject")
			attrs := extractSNSMessageAttributes(vals, pfx+"MessageAttributes.entry.")
			m.fanoutSNSPublish(sid, acct, reg, topicARN, newEventID(), subj, msg, attrs)
		}
	}
}

func (m *Manager) fanoutSNSPublish(sid, acct, reg, topicARN, msgID, subject, message string, attrs map[string]map[string]string) {
	key := snsTopicCacheKey(sid, acct, reg, topicARN)
	m.mu.Lock()
	entry := m.snsSubs[key]
	if entry == nil || len(entry.Subs) == 0 {
		m.mu.Unlock()
		return
	}
	subs := make([]snsSubscription, 0, len(entry.Subs))
	for _, s := range entry.Subs {
		// SQS delivery is handled natively inside Floci; avoid duplicate delivery.
		if s.Protocol == "sqs" {
			continue
		}
		subs = append(subs, *s)
	}
	m.mu.Unlock()
	if len(subs) == 0 {
		return
	}

	nowStr := m.now().Format(time.RFC3339Nano)
	m.spawnAsync(sid, func(ctx context.Context) {
		for _, sub := range subs {
			if !matchSNSFilterPolicy(sub.FilterPolicy, sub.FilterPolicyScope, message, attrs) {
				continue
			}
			rlKey := sid + "|sns|" + acct + "|" + reg + "|" + sub.SubscriptionArn
			if !m.allowDispatch(rlKey) {
				log.Printf("bridge sns: rate limit exceeded for %s", sub.SubscriptionArn)
				continue
			}
			switch sub.Protocol {
			case "lambda":
				fnReg, fnAcct, fnName, ok := parseLambdaARN(sub.Endpoint)
				if !ok {
					log.Printf("bridge sns: invalid Lambda endpoint %q", sub.Endpoint)
					continue
				}
				if m.lambdaPolicy == nil || !m.lambdaPolicy(ctx, sid, fnAcct, fnReg, sub.Endpoint, "sns.amazonaws.com", topicARN, acct) {
					log.Printf("bridge sns: denied invoking %s from topic %s (missing/invalid resource policy)", sub.Endpoint, topicARN)
					continue
				}
				if m.lambdaInvoker == nil {
					continue
				}
				snsObj := map[string]any{
					"Type":              "Notification",
					"MessageId":         msgID,
					"TopicArn":          topicARN,
					"Subject":           subject,
					"Message":           message,
					"Timestamp":         nowStr,
					"SignatureVersion":  "1",
					"MessageAttributes": attrs,
				}
				payload, _ := json.Marshal(map[string]any{
					"Records": []map[string]any{{
						"EventSource":          "aws:sns",
						"EventVersion":         "1.0",
						"EventSubscriptionArn": sub.SubscriptionArn,
						"Sns":                  snsObj,
					}},
				})
				if err := m.lambdaInvoker(ctx, sid, fnAcct, fnReg, fnName, payload, true); err != nil {
					log.Printf("bridge sns: failed invoking Lambda %s: %v", sub.Endpoint, err)
					m.sendSNSFailureToDLQ(ctx, sid, acct, reg, sub, payload)
				} else {
					m.notifyStateChange(sid, fnAcct, fnReg, "lambda", "Invoke")
				}

			case "http", "https":
				bodyBytes := []byte(message)
				if !sub.RawMessageDelivery {
					bodyBytes, _ = json.Marshal(map[string]any{
						"Type":              "Notification",
						"MessageId":         msgID,
						"TopicArn":          topicARN,
						"Subject":           subject,
						"Message":           message,
						"Timestamp":         nowStr,
						"MessageAttributes": attrs,
					})
				}
				if err := m.deliverSNSHttp(ctx, sub.Endpoint, sub.TopicArn, sub.SubscriptionArn, msgID, bodyBytes); err != nil {
					log.Printf("bridge sns: HTTP delivery to %s failed: %v", sub.Endpoint, err)
					m.sendSNSFailureToDLQ(ctx, sid, acct, reg, sub, bodyBytes)
				}

			case "firehose":
				fhReg, fhAcct, streamName, ok := parseFirehoseARN(sub.Endpoint)
				if !ok {
					log.Printf("bridge sns: invalid Firehose endpoint %q", sub.Endpoint)
					continue
				}
				data := []byte(message)
				if !sub.RawMessageDelivery {
					data, _ = json.Marshal(map[string]any{
						"Type":              "Notification",
						"MessageId":         msgID,
						"TopicArn":          topicARN,
						"Subject":           subject,
						"Message":           message,
						"Timestamp":         nowStr,
						"MessageAttributes": attrs,
					})
				}
				reqBody, _ := json.Marshal(map[string]any{
					"DeliveryStreamName": streamName,
					"Record":             map[string]string{"Data": base64.StdEncoding.EncodeToString(data)},
				})
				if code, respBody, err := m.callGateway(ctx, sid, fhAcct, fhReg, "firehose", http.MethodPost, "/", map[string]string{
					"Content-Type": "application/x-amz-json-1.1",
					"X-Amz-Target": "Firehose_20150804.PutRecord",
				}, reqBody); err != nil || code >= 400 {
					log.Printf("bridge sns: firehose delivery to %s failed: code=%d err=%v body=%s", sub.Endpoint, code, err, string(respBody))
				}
			}
		}
	})
}

func (m *Manager) deliverSNSHttp(ctx context.Context, endpoint, topicARN, subARN, msgID string, body []byte) error {
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return fmt.Errorf("invalid endpoint URL %q", endpoint)
	}
	client := m.httpClient
	if client == nil {
		// Enforce SSRF protection when using default client.
		ips, err := net.DefaultResolver.LookupIP(ctx, "ip", u.Hostname())
		if err != nil || len(ips) == 0 {
			return fmt.Errorf("dns lookup failed for %q", u.Hostname())
		}
		for _, ip := range ips {
			addr, ok := netip.AddrFromSlice(ip)
			if !ok {
				return fmt.Errorf("invalid IP for %q", u.Hostname())
			}
			addr = addr.Unmap()
			if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsUnspecified() {
				return fmt.Errorf("blocked private/loopback endpoint IP %s", addr)
			}
		}
		client = &http.Client{Timeout: 5 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "text/plain; charset=UTF-8")
	req.Header.Set("x-amz-sns-message-type", "Notification")
	req.Header.Set("x-amz-sns-message-id", msgID)
	req.Header.Set("x-amz-sns-topic-arn", topicARN)
	req.Header.Set("x-amz-sns-subscription-arn", subARN)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

func matchSNSFilterPolicy(policyJSON, scope, message string, attrs map[string]map[string]string) bool {
	if strings.TrimSpace(policyJSON) == "" {
		return true
	}
	var pat map[string]any
	if json.Unmarshal([]byte(policyJSON), &pat) != nil || len(pat) == 0 {
		return false
	}
	if strings.EqualFold(scope, "MessageBody") {
		var bodyObj map[string]any
		if json.Unmarshal([]byte(message), &bodyObj) != nil {
			return false
		}
		return matchPatternObject(pat, bodyObj)
	}
	// Default: MessageAttributes scope.
	obj := make(map[string]any, len(attrs))
	for k, v := range attrs {
		val := v["Value"]
		dt := v["Type"]
		if strings.HasPrefix(dt, "Number") {
			if f, err := strconv.ParseFloat(val, 64); err == nil {
				obj[k] = f
				continue
			}
		}
		if dt == "String.Array" {
			var arr []any
			if json.Unmarshal([]byte(val), &arr) == nil {
				obj[k] = arr
				continue
			}
		}
		obj[k] = val
	}
	return matchPatternObject(pat, obj)
}

func (m *Manager) sendSNSFailureToDLQ(ctx context.Context, sid, acct, reg string, sub snsSubscription, payload []byte) {
	if strings.TrimSpace(sub.RedrivePolicy) == "" {
		return
	}
	var rp struct {
		DeadLetterTargetArn string `json:"deadLetterTargetArn"`
	}
	if json.Unmarshal([]byte(sub.RedrivePolicy), &rp) != nil || strings.TrimSpace(rp.DeadLetterTargetArn) == "" {
		return
	}
	qName := sqsQueueNameFromARN(rp.DeadLetterTargetArn)
	qURL := fmt.Sprintf("http://localhost:4566/%s/%s", acct, qName)
	form := url.Values{
		"Action":      {"SendMessage"},
		"QueueUrl":    {qURL},
		"MessageBody": {string(payload)},
	}
	_, _, _ = m.callGateway(ctx, sid, acct, reg, "sqs", http.MethodPost, "/", map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
	}, []byte(form.Encode()))
}

func parseFirehoseARN(arn string) (reg, acct, name string, ok bool) {
	parts := strings.Split(arn, ":")
	if len(parts) < 6 || parts[0] != "arn" || parts[2] != "firehose" {
		return "", "", "", false
	}
	res := strings.Join(parts[5:], ":")
	if !strings.HasPrefix(res, "deliverystream/") {
		return "", "", "", false
	}
	name = strings.TrimPrefix(res, "deliverystream/")
	return parts[3], parts[4], name, name != ""
}
