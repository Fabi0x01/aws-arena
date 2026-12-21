package bridge

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
)

type s3FilterRule struct {
	Name  string `xml:"Name"`
	Value string `xml:"Value"`
}

type s3LambdaNotifConfig struct {
	ID                string   `xml:"Id"`
	LambdaFunctionArn string   `xml:"CloudFunction"`
	Events            []string `xml:"Event"`
	FilterRules       []s3FilterRule
}

type s3QueueNotifConfig struct {
	ID          string
	QueueArn    string
	Events      []string
	FilterRules []s3FilterRule
}

type s3TopicNotifConfig struct {
	ID          string
	TopicArn    string
	Events      []string
	FilterRules []s3FilterRule
}

type s3NotifEntry struct {
	loaded             bool
	configs            []s3LambdaNotifConfig
	queueConfigs       []s3QueueNotifConfig
	topicConfigs       []s3TopicNotifConfig
	eventBridgeEnabled bool
}

func parseS3NotificationXML(body []byte) ([]s3LambdaNotifConfig, error) {
	entry, err := parseS3NotificationEntryXML(body)
	if err != nil {
		return nil, err
	}
	return entry.configs, nil
}

func parseS3NotificationEntryXML(body []byte) (*s3NotifEntry, error) {
	if len(strings.TrimSpace(string(body))) == 0 {
		return &s3NotifEntry{loaded: true}, nil
	}
	var raw struct {
		CloudFunctionConfigurations []struct {
			ID            string   `xml:"Id"`
			CloudFunction string   `xml:"CloudFunction"`
			Events        []string `xml:"Event"`
			Filter        struct {
				S3Key struct {
					FilterRules []s3FilterRule `xml:"FilterRule"`
				} `xml:"S3Key"`
			} `xml:"Filter"`
		} `xml:"CloudFunctionConfiguration"`
		QueueConfigurations []struct {
			ID     string   `xml:"Id"`
			Queue  string   `xml:"Queue"`
			Events []string `xml:"Event"`
			Filter struct {
				S3Key struct {
					FilterRules []s3FilterRule `xml:"FilterRule"`
				} `xml:"S3Key"`
			} `xml:"Filter"`
		} `xml:"QueueConfiguration"`
		TopicConfigurations []struct {
			ID     string   `xml:"Id"`
			Topic  string   `xml:"Topic"`
			Events []string `xml:"Event"`
			Filter struct {
				S3Key struct {
					FilterRules []s3FilterRule `xml:"FilterRule"`
				} `xml:"S3Key"`
			} `xml:"Filter"`
		} `xml:"TopicConfiguration"`
		EventBridgeConfiguration *struct{} `xml:"EventBridgeConfiguration"`
	}
	if err := xml.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	out := &s3NotifEntry{
		loaded:             true,
		configs:            make([]s3LambdaNotifConfig, 0, len(raw.CloudFunctionConfigurations)),
		queueConfigs:       make([]s3QueueNotifConfig, 0, len(raw.QueueConfigurations)),
		topicConfigs:       make([]s3TopicNotifConfig, 0, len(raw.TopicConfigurations)),
		eventBridgeEnabled: raw.EventBridgeConfiguration != nil,
	}
	for _, c := range raw.CloudFunctionConfigurations {
		if strings.TrimSpace(c.CloudFunction) == "" {
			continue
		}
		out.configs = append(out.configs, s3LambdaNotifConfig{
			ID:                c.ID,
			LambdaFunctionArn: strings.TrimSpace(c.CloudFunction),
			Events:            c.Events,
			FilterRules:       c.Filter.S3Key.FilterRules,
		})
	}
	for _, c := range raw.QueueConfigurations {
		if strings.TrimSpace(c.Queue) == "" {
			continue
		}
		out.queueConfigs = append(out.queueConfigs, s3QueueNotifConfig{
			ID:          c.ID,
			QueueArn:    strings.TrimSpace(c.Queue),
			Events:      c.Events,
			FilterRules: c.Filter.S3Key.FilterRules,
		})
	}
	for _, c := range raw.TopicConfigurations {
		if strings.TrimSpace(c.Topic) == "" {
			continue
		}
		out.topicConfigs = append(out.topicConfigs, s3TopicNotifConfig{
			ID:          c.ID,
			TopicArn:    strings.TrimSpace(c.Topic),
			Events:      c.Events,
			FilterRules: c.Filter.S3Key.FilterRules,
		})
	}
	return out, nil
}

func (e *s3NotifEntry) isEmpty() bool {
	return e == nil || (len(e.configs) == 0 && len(e.queueConfigs) == 0 && len(e.topicConfigs) == 0 && !e.eventBridgeEnabled)
}

func (e *s3NotifEntry) clone() *s3NotifEntry {
	if e == nil {
		return nil
	}
	return &s3NotifEntry{
		loaded:             e.loaded,
		configs:            append([]s3LambdaNotifConfig(nil), e.configs...),
		queueConfigs:       append([]s3QueueNotifConfig(nil), e.queueConfigs...),
		topicConfigs:       append([]s3TopicNotifConfig(nil), e.topicConfigs...),
		eventBridgeEnabled: e.eventBridgeEnabled,
	}
}

func s3NotifCacheKey(sid, acct, reg, bucket string) string {
	return sid + "|" + acct + "|" + reg + "|" + bucket
}

func extractS3BucketAndKey(r *http.Request) (bucket, key string) {
	if r == nil {
		return "", ""
	}
	host := r.Host
	if idx := strings.IndexByte(host, ':'); idx >= 0 {
		host = host[:idx]
	}
	host = strings.ToLower(host)
	escaped := strings.TrimPrefix(r.URL.EscapedPath(), "/")
	for _, suf := range []string{".s3.amazonaws.com", ".s3.localhost"} {
		if strings.HasSuffix(host, suf) {
			b := strings.TrimSuffix(host, suf)
			if b != "" && !strings.Contains(b, ".") {
				k, err := url.PathUnescape(escaped)
				if err != nil {
					k = escaped
				}
				return b, k
			}
		}
	}
	if idx := strings.Index(host, ".s3."); idx > 0 && strings.HasSuffix(host, ".amazonaws.com") {
		b := host[:idx]
		k, err := url.PathUnescape(escaped)
		if err != nil {
			k = escaped
		}
		return b, k
	}
	rawBucket, rawKey, _ := strings.Cut(escaped, "/")
	b, err := url.PathUnescape(rawBucket)
	if err != nil {
		b = rawBucket
	}
	k, err := url.PathUnescape(rawKey)
	if err != nil {
		k = rawKey
	}
	return b, k
}

func parseS3DeleteObjectsKeys(body []byte) []string {
	var raw struct {
		Objects []struct {
			Key string `xml:"Key"`
		} `xml:"Object"`
	}
	if xml.Unmarshal(body, &raw) != nil {
		return nil
	}
	keys := make([]string, 0, len(raw.Objects))
	for _, o := range raw.Objects {
		if o.Key != "" {
			keys = append(keys, o.Key)
		}
	}
	return keys
}

func matchS3EventPattern(pattern, eventName string) bool {
	if pattern == eventName {
		return true
	}
	if strings.HasSuffix(pattern, "*") {
		return strings.HasPrefix(eventName, strings.TrimSuffix(pattern, "*"))
	}
	return false
}

func matchS3FilterRules(rules []s3FilterRule, key string) bool {
	for _, r := range rules {
		switch strings.ToLower(strings.TrimSpace(r.Name)) {
		case "prefix":
			if !strings.HasPrefix(key, r.Value) {
				return false
			}
		case "suffix":
			if !strings.HasSuffix(key, r.Value) {
				return false
			}
		}
	}
	return true
}

func (m *Manager) setS3NotifCache(sid, acct, reg, bucket string, configs []s3LambdaNotifConfig) {
	k := s3NotifCacheKey(sid, acct, reg, bucket)
	m.mu.Lock()
	m.s3Notifs[k] = &s3NotifEntry{loaded: true, configs: configs}
	m.mu.Unlock()
}

func (m *Manager) setS3NotifEntryCache(sid, acct, reg, bucket string, entry *s3NotifEntry) {
	k := s3NotifCacheKey(sid, acct, reg, bucket)
	if entry == nil {
		entry = &s3NotifEntry{loaded: true}
	} else {
		entry = entry.clone()
		entry.loaded = true
	}
	m.mu.Lock()
	m.s3Notifs[k] = entry
	m.mu.Unlock()
}

func (m *Manager) getS3NotifEntry(ctx context.Context, sid, acct, reg, bucket string) *s3NotifEntry {
	k := s3NotifCacheKey(sid, acct, reg, bucket)
	m.mu.Lock()
	if entry, ok := m.s3Notifs[k]; ok && entry.loaded {
		cp := entry.clone()
		m.mu.Unlock()
		return cp
	}
	m.mu.Unlock()

	if m.gw == nil || m.callerProvider == nil {
		return nil
	}
	code, body, err := m.callGateway(ctx, sid, acct, reg, "s3", http.MethodGet, "/"+url.PathEscape(bucket)+"?notification", nil, nil)
	if err != nil || code >= 400 {
		m.setS3NotifEntryCache(sid, acct, reg, bucket, &s3NotifEntry{loaded: true})
		return nil
	}
	entry, err := parseS3NotificationEntryXML(body)
	if err != nil {
		m.setS3NotifEntryCache(sid, acct, reg, bucket, &s3NotifEntry{loaded: true})
		return nil
	}
	m.setS3NotifEntryCache(sid, acct, reg, bucket, entry)
	return entry
}

func (m *Manager) handleS3PostResponse(ev gateway.PostResponseEvent) {
	if ev.Status >= 400 || ev.Request == nil {
		return
	}
	bucket, key := extractS3BucketAndKey(ev.Request)
	if bucket == "" {
		return
	}

	switch ev.Operation {
	case "PutBucketNotificationConfiguration":
		entry, err := parseS3NotificationEntryXML(ev.ReqBody)
		if err != nil {
			log.Printf("bridge s3: failed parsing notification XML for bucket %s: %v", bucket, err)
			m.mu.Lock()
			delete(m.s3Notifs, s3NotifCacheKey(ev.SessionID, ev.AccountID, ev.Region, bucket))
			m.mu.Unlock()
			return
		}
		m.setS3NotifEntryCache(ev.SessionID, ev.AccountID, ev.Region, bucket, entry)
		return

	case "DeleteBucket":
		m.mu.Lock()
		delete(m.s3Notifs, s3NotifCacheKey(ev.SessionID, ev.AccountID, ev.Region, bucket))
		m.mu.Unlock()
		return
	}

	type s3EventItem struct {
		eventName string
		key       string
		size      int64
		etag      string
	}
	var items []s3EventItem
	etag := ""
	if ev.RespHeader != nil {
		etag = strings.Trim(ev.RespHeader.Get("ETag"), `"`)
	}

	switch ev.Operation {
	case "PutObject":
		if key == "" {
			return
		}
		evName := "s3:ObjectCreated:Put"
		if ev.Request.Header.Get("X-Amz-Copy-Source") != "" {
			evName = "s3:ObjectCreated:Copy"
		}
		items = []s3EventItem{{eventName: evName, key: key, size: int64(len(ev.ReqBody)), etag: etag}}
	case "CopyObject":
		if key == "" {
			return
		}
		items = []s3EventItem{{eventName: "s3:ObjectCreated:Copy", key: key, size: int64(len(ev.ReqBody)), etag: etag}}
	case "CompleteMultipartUpload":
		if key == "" {
			return
		}
		items = []s3EventItem{{eventName: "s3:ObjectCreated:CompleteMultipartUpload", key: key, etag: etag}}
	case "DeleteObject":
		if key == "" {
			return
		}
		items = []s3EventItem{{eventName: "s3:ObjectRemoved:Delete", key: key}}
	case "DeleteObjects":
		for _, dk := range parseS3DeleteObjectsKeys(ev.ReqBody) {
			items = append(items, s3EventItem{eventName: "s3:ObjectRemoved:Delete", key: dk})
		}
	default:
		return
	}
	if len(items) == 0 {
		return
	}

	sid, acct, reg := ev.SessionID, ev.AccountID, ev.Region
	// Snapshot if already cached to avoid spawning goroutines for unconfigured buckets.
	m.mu.Lock()
	entry, cached := m.s3Notifs[s3NotifCacheKey(sid, acct, reg, bucket)]
	var cachedEntry *s3NotifEntry
	if cached && entry.loaded {
		cachedEntry = entry.clone()
	}
	m.mu.Unlock()
	if cached && cachedEntry.isEmpty() {
		return
	}

	m.spawnAsync(sid, func(ctx context.Context) {
		notif := cachedEntry
		if !cached || notif == nil {
			notif = m.getS3NotifEntry(ctx, sid, acct, reg, bucket)
		}
		if notif.isEmpty() {
			return
		}
		bucketARN := "arn:aws:s3:::" + bucket
		nowStr := m.now().Format(time.RFC3339Nano)
		buildRecord := func(cfgID string, item s3EventItem) []byte {
			payload, _ := json.Marshal(map[string]any{
				"Records": []map[string]any{{
					"eventVersion": "2.1",
					"eventSource":  "aws:s3",
					"awsRegion":    reg,
					"eventTime":    nowStr,
					"eventName":    strings.TrimPrefix(item.eventName, "s3:"),
					"s3": map[string]any{
						"s3SchemaVersion": "1.0",
						"configurationId": cfgID,
						"bucket": map[string]any{
							"name": bucket,
							"arn":  bucketARN,
						},
						"object": map[string]any{
							"key":  url.QueryEscape(item.key),
							"size": item.size,
							"eTag": item.etag,
						},
					},
				}},
			})
			return payload
		}
		for _, item := range items {
			for _, cfg := range notif.configs {
				matched := false
				for _, pat := range cfg.Events {
					if matchS3EventPattern(pat, item.eventName) {
						matched = true
						break
					}
				}
				if !matched || !matchS3FilterRules(cfg.FilterRules, item.key) {
					continue
				}
				fnReg, fnAcct, fnName, ok := parseLambdaARN(cfg.LambdaFunctionArn)
				if !ok {
					log.Printf("bridge s3: invalid target Lambda ARN %q for bucket %s", cfg.LambdaFunctionArn, bucket)
					continue
				}
				// Enforce Lambda resource-based policy (fail closed).
				if m.lambdaPolicy == nil || !m.lambdaPolicy(ctx, sid, fnAcct, fnReg, cfg.LambdaFunctionArn, "s3.amazonaws.com", bucketARN, acct) {
					log.Printf("bridge s3: denied invoking %s from bucket %s (missing/invalid resource policy)", cfg.LambdaFunctionArn, bucket)
					continue
				}
				if m.lambdaInvoker == nil {
					continue
				}
				rlKey := sid + "|s3|" + acct + "|" + reg + "|" + bucket + "|" + item.key
				if !m.allowDispatch(rlKey) {
					log.Printf("bridge s3: rate limit exceeded for %s/%s (%s); dropping notification", bucket, item.key, cfg.LambdaFunctionArn)
					continue
				}
				payload := buildRecord(cfg.ID, item)
				if err := m.lambdaInvoker(ctx, sid, fnAcct, fnReg, fnName, payload, true); err != nil {
					log.Printf("bridge s3: failed invoking Lambda %s for %s/%s: %v", cfg.LambdaFunctionArn, bucket, item.key, err)
				} else {
					m.notifyStateChange(sid, fnAcct, fnReg, "lambda", "Invoke")
				}
			}
			for _, cfg := range notif.queueConfigs {
				matched := false
				for _, pat := range cfg.Events {
					if matchS3EventPattern(pat, item.eventName) {
						matched = true
						break
					}
				}
				if !matched || !matchS3FilterRules(cfg.FilterRules, item.key) {
					continue
				}
				if err := m.sendSQSByARN(ctx, sid, cfg.QueueArn, string(buildRecord(cfg.ID, item)), ""); err != nil {
					log.Printf("bridge s3: SQS notification to %s failed: %v", cfg.QueueArn, err)
				}
			}
			for _, cfg := range notif.topicConfigs {
				matched := false
				for _, pat := range cfg.Events {
					if matchS3EventPattern(pat, item.eventName) {
						matched = true
						break
					}
				}
				if !matched || !matchS3FilterRules(cfg.FilterRules, item.key) {
					continue
				}
				if err := m.publishSNSByARN(ctx, sid, cfg.TopicArn, string(buildRecord(cfg.ID, item))); err != nil {
					log.Printf("bridge s3: SNS notification to %s failed: %v", cfg.TopicArn, err)
				}
			}
			if notif.eventBridgeEnabled {
				detailType := "Object Created"
				if strings.HasPrefix(item.eventName, "s3:ObjectRemoved:") {
					detailType = "Object Deleted"
				}
				m.dispatchEventBridgeEvent(sid, acct, reg, "default", map[string]any{
					"version":     "0",
					"id":          newEventID(),
					"detail-type": detailType,
					"source":      "aws.s3",
					"account":     acct,
					"time":        nowStr,
					"region":      reg,
					"resources":   []string{bucketARN},
					"detail": map[string]any{
						"version": "0",
						"bucket":  map[string]any{"name": bucket},
						"object": map[string]any{
							"key":  item.key,
							"size": item.size,
							"etag": item.etag,
						},
						"reason": strings.TrimPrefix(item.eventName, "s3:"),
					},
				})
			}
		}
	})
}
