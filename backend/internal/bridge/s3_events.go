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

type s3NotifEntry struct {
	loaded  bool
	configs []s3LambdaNotifConfig
}

func parseS3NotificationXML(body []byte) ([]s3LambdaNotifConfig, error) {
	if len(strings.TrimSpace(string(body))) == 0 {
		return nil, nil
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
	}
	if err := xml.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	out := make([]s3LambdaNotifConfig, 0, len(raw.CloudFunctionConfigurations))
	for _, c := range raw.CloudFunctionConfigurations {
		if strings.TrimSpace(c.CloudFunction) == "" {
			continue
		}
		out = append(out, s3LambdaNotifConfig{
			ID:                c.ID,
			LambdaFunctionArn: strings.TrimSpace(c.CloudFunction),
			Events:            c.Events,
			FilterRules:       c.Filter.S3Key.FilterRules,
		})
	}
	return out, nil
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

func (m *Manager) getS3NotifConfigs(ctx context.Context, sid, acct, reg, bucket string) []s3LambdaNotifConfig {
	k := s3NotifCacheKey(sid, acct, reg, bucket)
	m.mu.Lock()
	if entry, ok := m.s3Notifs[k]; ok && entry.loaded {
		cfgs := append([]s3LambdaNotifConfig(nil), entry.configs...)
		m.mu.Unlock()
		return cfgs
	}
	m.mu.Unlock()

	if m.gw == nil || m.callerProvider == nil {
		return nil
	}
	code, body, err := m.callGateway(ctx, sid, acct, reg, "s3", http.MethodGet, "/"+url.PathEscape(bucket)+"?notification", nil, nil)
	if err != nil || code >= 400 {
		m.setS3NotifCache(sid, acct, reg, bucket, nil)
		return nil
	}
	cfgs, err := parseS3NotificationXML(body)
	if err != nil {
		m.setS3NotifCache(sid, acct, reg, bucket, nil)
		return nil
	}
	m.setS3NotifCache(sid, acct, reg, bucket, cfgs)
	return cfgs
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
		cfgs, err := parseS3NotificationXML(ev.ReqBody)
		if err != nil {
			log.Printf("bridge s3: failed parsing notification XML for bucket %s: %v", bucket, err)
			m.mu.Lock()
			delete(m.s3Notifs, s3NotifCacheKey(ev.SessionID, ev.AccountID, ev.Region, bucket))
			m.mu.Unlock()
			return
		}
		m.setS3NotifCache(ev.SessionID, ev.AccountID, ev.Region, bucket, cfgs)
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
	var cachedCfgs []s3LambdaNotifConfig
	if cached && entry.loaded {
		cachedCfgs = append([]s3LambdaNotifConfig(nil), entry.configs...)
	}
	m.mu.Unlock()
	if cached && entry.loaded && len(cachedCfgs) == 0 {
		return
	}

	m.spawnAsync(sid, func(ctx context.Context) {
		cfgs := cachedCfgs
		if !cached || !entry.loaded {
			cfgs = m.getS3NotifConfigs(ctx, sid, acct, reg, bucket)
		}
		if len(cfgs) == 0 {
			return
		}
		bucketARN := "arn:aws:s3:::" + bucket
		nowStr := m.now().Format(time.RFC3339Nano)
		for _, item := range items {
			for _, cfg := range cfgs {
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
				payload, _ := json.Marshal(map[string]any{
					"Records": []map[string]any{{
						"eventVersion": "2.1",
						"eventSource":  "aws:s3",
						"awsRegion":    reg,
						"eventTime":    nowStr,
						"eventName":    strings.TrimPrefix(item.eventName, "s3:"),
						"s3": map[string]any{
							"s3SchemaVersion": "1.0",
							"configurationId": cfg.ID,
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
				if err := m.lambdaInvoker(ctx, sid, fnAcct, fnReg, fnName, payload, true); err != nil {
					log.Printf("bridge s3: failed invoking Lambda %s for %s/%s: %v", cfg.LambdaFunctionArn, bucket, item.key, err)
				} else {
					m.notifyStateChange(sid, fnAcct, fnReg, "lambda", "Invoke")
				}
			}
		}
	})
}
