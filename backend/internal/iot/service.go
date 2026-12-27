package iot

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/extraservices"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindThing  = "iot_thing"
	kindCert   = "iot_cert"
	kindPolicy = "iot_policy"
	kindRule   = "iot_rule"
	kindShadow = "iot_shadow"
	kindTags   = "iot_tags"
)

type Thing struct {
	ThingName     string            `json:"thingName"`
	ThingID       string            `json:"thingId"`
	ThingArn      string            `json:"thingArn"`
	ThingTypeName string            `json:"thingTypeName,omitempty"`
	Attributes    map[string]string `json:"attributes,omitempty"`
	Principals    []string          `json:"principals,omitempty"`
	Version       int               `json:"version"`
}

type Certificate struct {
	CertificateID  string   `json:"certificateId"`
	CertificateArn string   `json:"certificateArn"`
	CertificatePem string   `json:"certificatePem"`
	PublicKey      string   `json:"publicKey,omitempty"`
	PrivateKey     string   `json:"privateKey,omitempty"`
	Status         string   `json:"status"`
	CreationDate   float64  `json:"creationDate"`
	Policies       []string `json:"policies,omitempty"`
}

type Policy struct {
	PolicyName     string `json:"policyName"`
	PolicyArn      string `json:"policyArn"`
	PolicyDocument string `json:"policyDocument"`
	DefaultVersion string `json:"defaultVersionId"`
}

type TopicRule struct {
	RuleName     string           `json:"ruleName"`
	RuleArn      string           `json:"ruleArn"`
	SQL          string           `json:"sql"`
	Description  string           `json:"description,omitempty"`
	TopicPattern string           `json:"topicPattern,omitempty"`
	Actions      []map[string]any `json:"actions,omitempty"`
	RuleDisabled bool             `json:"ruleDisabled"`
	CreatedAt    float64          `json:"createdAt"`
	AccountID    string           `json:"accountId,omitempty"`
	Region       string           `json:"region,omitempty"`
}

type ThingShadow struct {
	State     shadowState `json:"state"`
	Metadata  any         `json:"metadata,omitempty"`
	Version   int         `json:"version"`
	Timestamp int64       `json:"timestamp"`
}

type shadowState struct {
	Desired  map[string]any `json:"desired,omitempty"`
	Reported map[string]any `json:"reported,omitempty"`
	Delta    map[string]any `json:"delta,omitempty"`
}

type Service struct {
	store      *extraservices.Store
	broker     *Broker
	mu         sync.RWMutex
	gw         *gateway.Gateway
	seedCaller func(sid string) *sts.CallerIdentity
	actionHook func(ruleName, topic string, action map[string]any, payload []byte)
	endpoint   string
}

func NewService(d *db.Store) *Service {
	s := &Service{
		store:    extraservices.NewStore(d),
		broker:   NewBroker(),
		endpoint: "localhost:1883",
	}
	s.broker.SetOnPublish(s.evaluateRulesForPublish)
	return s
}

func (s *Service) Broker() *Broker { return s.broker }

func (s *Service) SetEndpoint(ep string) {
	s.mu.Lock()
	s.endpoint = ep
	s.mu.Unlock()
}

func (s *Service) SetActiveSessionFunc(fn func() string) {
	s.broker.SetDefaultSessionFunc(fn)
}

func (s *Service) SetGateway(gw *gateway.Gateway, seedFn func(sid string) *sts.CallerIdentity) {
	s.mu.Lock()
	s.gw = gw
	s.seedCaller = seedFn
	s.mu.Unlock()
}

func (s *Service) SetActionHook(fn func(ruleName, topic string, action map[string]any, payload []byte)) {
	s.mu.Lock()
	s.actionHook = fn
	s.mu.Unlock()
}

func (s *Service) getGateway() (*gateway.Gateway, func(sid string) *sts.CallerIdentity) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.gw, s.seedCaller
}

func (s *Service) getActionHook() func(ruleName, topic string, action map[string]any, payload []byte) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.actionHook
}

func (s *Service) StopSession(sid string) {
	s.broker.ClearSession(sid)
}

func (s *Service) evaluateRulesForPublish(sid, topic string, payload []byte, _ byte, _ bool) {
	ctx := context.Background()
	rules, err := extraservices.ListAllBySession[TopicRule](ctx, s.store, sid, kindRule)
	if err != nil {
		return
	}
	for _, r := range rules {
		if r.RuleDisabled {
			continue
		}
		parsed, ok := ParseSQLRule(r.SQL)
		if !ok {
			continue
		}
		if proj, matched := EvaluateSQLRule(parsed, topic, payload); matched {
			s.dispatchRuleActions(sid, r.AccountID, r.Region, topic, r, proj)
		}
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"message": msg})
}

func randID(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || s.store == nil {
		return false
	}
	if p.Service == "iotdata" || p.Service == "iot-data" {
		return s.handleData(w, r, p, caller)
	}
	if p.Service != "iot" {
		return false
	}
	return s.handleControl(w, r, p, caller)
}

func (s *Service) handleControl(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, c *sts.CallerIdentity) bool {
	ctx, sid, acct, reg := r.Context(), c.SessionID, c.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	path := strings.TrimSuffix(r.URL.Path, "/")

	switch p.Operation {
	case "ListThings":
		list, _ := extraservices.ListTyped[Thing](ctx, s.store, sid, acct, reg, kindThing)
		writeJSON(w, http.StatusOK, map[string]any{"things": list})
		return true

	case "CreateThing":
		name := lastPathSegment(path, "/things/")
		if name == "" {
			writeErr(w, http.StatusBadRequest, "thingName required")
			return true
		}
		var req struct {
			ThingTypeName    string `json:"thingTypeName"`
			AttributePayload struct {
				Attributes map[string]string `json:"attributes"`
			} `json:"attributePayload"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		tid := randID(16)
		th := Thing{
			ThingName:     name,
			ThingID:       tid,
			ThingArn:      fmt.Sprintf("arn:aws:iot:%s:%s:thing/%s", reg, acct, name),
			ThingTypeName: req.ThingTypeName,
			Attributes:    req.AttributePayload.Attributes,
			Version:       1,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindThing, name, th)
		writeJSON(w, http.StatusOK, map[string]any{"thingName": th.ThingName, "thingArn": th.ThingArn, "thingId": th.ThingID})
		return true

	case "DescribeThing":
		name := lastPathSegment(path, "/things/")
		var th Thing
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindThing, name, &th); !ok {
			writeErr(w, http.StatusNotFound, "Thing not found: "+name)
			return true
		}
		writeJSON(w, http.StatusOK, th)
		return true

	case "UpdateThing":
		name := lastPathSegment(path, "/things/")
		var th Thing
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindThing, name, &th); !ok {
			writeErr(w, http.StatusNotFound, "Thing not found: "+name)
			return true
		}
		var req struct {
			ThingTypeName    string `json:"thingTypeName"`
			AttributePayload struct {
				Attributes map[string]string `json:"attributes"`
				Merge      bool              `json:"merge"`
			} `json:"attributePayload"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.ThingTypeName != "" {
			th.ThingTypeName = req.ThingTypeName
		}
		if req.AttributePayload.Attributes != nil {
			if req.AttributePayload.Merge && th.Attributes != nil {
				for k, v := range req.AttributePayload.Attributes {
					th.Attributes[k] = v
				}
			} else {
				th.Attributes = req.AttributePayload.Attributes
			}
		}
		th.Version++
		_ = s.store.Put(ctx, sid, acct, reg, kindThing, name, th)
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "DeleteThing":
		name := lastPathSegment(path, "/things/")
		_ = s.store.Delete(ctx, sid, acct, reg, kindThing, name)
		_ = s.store.Delete(ctx, sid, acct, reg, kindShadow, name)
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "ListThingPrincipals":
		name := strings.TrimSuffix(strings.TrimPrefix(path, "/things/"), "/principals")
		name, _ = url.PathUnescape(name)
		var th Thing
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindThing, name, &th); !ok {
			writeErr(w, http.StatusNotFound, "Thing not found: "+name)
			return true
		}
		if th.Principals == nil {
			th.Principals = []string{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"principals": th.Principals})
		return true

	case "AttachThingPrincipal":
		name := strings.TrimSuffix(strings.TrimPrefix(path, "/things/"), "/principals")
		name, _ = url.PathUnescape(name)
		principal := r.Header.Get("x-amzn-principal")
		var th Thing
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindThing, name, &th); !ok {
			writeErr(w, http.StatusNotFound, "Thing not found: "+name)
			return true
		}
		if principal != "" && !containsStr(th.Principals, principal) {
			th.Principals = append(th.Principals, principal)
			_ = s.store.Put(ctx, sid, acct, reg, kindThing, name, th)
		}
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "DetachThingPrincipal":
		name := strings.TrimSuffix(strings.TrimPrefix(path, "/things/"), "/principals")
		name, _ = url.PathUnescape(name)
		principal := r.Header.Get("x-amzn-principal")
		var th Thing
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindThing, name, &th); !ok {
			writeErr(w, http.StatusNotFound, "Thing not found: "+name)
			return true
		}
		th.Principals = removeStr(th.Principals, principal)
		_ = s.store.Put(ctx, sid, acct, reg, kindThing, name, th)
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "CreateKeysAndCertificate":
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return true
		}
		serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
		tmpl := &x509.Certificate{
			SerialNumber: serial,
			Subject:      pkix.Name{CommonName: "AWS IoT Device Certificate"},
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(365 * 24 * time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
			ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return true
		}
		sum := sha256.Sum256(der)
		certID := hex.EncodeToString(sum[:])
		certPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
		privPEM := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
		pubDER, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
		pubPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}))
		status := "INACTIVE"
		if strings.EqualFold(r.URL.Query().Get("setAsActive"), "true") {
			status = "ACTIVE"
		}
		cert := Certificate{
			CertificateID:  certID,
			CertificateArn: fmt.Sprintf("arn:aws:iot:%s:%s:cert/%s", reg, acct, certID),
			CertificatePem: certPEM,
			PublicKey:      pubPEM,
			PrivateKey:     privPEM,
			Status:         status,
			CreationDate:   float64(time.Now().UTC().Unix()),
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindCert, certID, cert)
		writeJSON(w, http.StatusOK, map[string]any{
			"certificateArn": cert.CertificateArn,
			"certificateId":  cert.CertificateID,
			"certificatePem": cert.CertificatePem,
			"keyPair": map[string]string{
				"PublicKey":  cert.PublicKey,
				"PrivateKey": cert.PrivateKey,
			},
		})
		return true

	case "ListCertificates":
		rawList, _ := extraservices.ListTyped[Certificate](ctx, s.store, sid, acct, reg, kindCert)
		out := make([]map[string]any, 0, len(rawList))
		for _, cert := range rawList {
			out = append(out, map[string]any{
				"certificateArn": cert.CertificateArn,
				"certificateId":  cert.CertificateID,
				"status":         cert.Status,
				"creationDate":   cert.CreationDate,
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"certificates": out})
		return true

	case "DescribeCertificate":
		id := lastPathSegment(path, "/certificates/")
		var cert Certificate
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCert, id, &cert); !ok {
			writeErr(w, http.StatusNotFound, "Certificate not found: "+id)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"certificateDescription": map[string]any{
				"certificateArn": cert.CertificateArn,
				"certificateId":  cert.CertificateID,
				"certificatePem": cert.CertificatePem,
				"status":         cert.Status,
				"creationDate":   cert.CreationDate,
			},
		})
		return true

	case "UpdateCertificate":
		id := lastPathSegment(path, "/certificates/")
		var cert Certificate
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCert, id, &cert); !ok {
			writeErr(w, http.StatusNotFound, "Certificate not found: "+id)
			return true
		}
		if ns := r.URL.Query().Get("newStatus"); ns != "" {
			cert.Status = ns
			_ = s.store.Put(ctx, sid, acct, reg, kindCert, id, cert)
		}
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "DeleteCertificate":
		id := lastPathSegment(path, "/certificates/")
		var cert Certificate
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCert, id, &cert); ok && cert.Status == "ACTIVE" && !strings.EqualFold(r.URL.Query().Get("forceDelete"), "true") {
			writeErr(w, http.StatusConflict, "Certificate must be INACTIVE before deletion")
			return true
		}
		_ = s.store.Delete(ctx, sid, acct, reg, kindCert, id)
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "ListPolicies":
		rawList, _ := extraservices.ListTyped[Policy](ctx, s.store, sid, acct, reg, kindPolicy)
		out := make([]map[string]any, 0, len(rawList))
		for _, pol := range rawList {
			out = append(out, map[string]any{"policyName": pol.PolicyName, "policyArn": pol.PolicyArn})
		}
		writeJSON(w, http.StatusOK, map[string]any{"policies": out})
		return true

	case "CreatePolicy":
		name := lastPathSegment(path, "/policies/")
		var req struct {
			PolicyDocument string `json:"policyDocument"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		pol := Policy{
			PolicyName:     name,
			PolicyArn:      fmt.Sprintf("arn:aws:iot:%s:%s:policy/%s", reg, acct, name),
			PolicyDocument: req.PolicyDocument,
			DefaultVersion: "1",
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindPolicy, name, pol)
		writeJSON(w, http.StatusOK, pol)
		return true

	case "GetPolicy":
		name := lastPathSegment(path, "/policies/")
		var pol Policy
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindPolicy, name, &pol); !ok {
			writeErr(w, http.StatusNotFound, "Policy not found: "+name)
			return true
		}
		writeJSON(w, http.StatusOK, pol)
		return true

	case "DeletePolicy":
		name := lastPathSegment(path, "/policies/")
		_ = s.store.Delete(ctx, sid, acct, reg, kindPolicy, name)
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "AttachPolicy", "DetachPolicy", "ListAttachedPolicies":
		polName := lastPathSegment(path, "/target-policies/")
		var req struct {
			Target string `json:"target"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		target := req.Target
		if target == "" {
			target = r.Header.Get("x-amzn-iot-target")
		}
		certID := target
		if idx := strings.LastIndex(target, ":cert/"); idx >= 0 {
			certID = target[idx+len(":cert/"):]
		}
		if p.Operation == "ListAttachedPolicies" {
			var cert Certificate
			if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCert, certID, &cert); !ok {
				writeJSON(w, http.StatusOK, map[string]any{"policies": []any{}})
				return true
			}
			out := make([]map[string]any, 0, len(cert.Policies))
			for _, pn := range cert.Policies {
				var pol Policy
				if ok, _ := s.store.Get(ctx, sid, acct, reg, kindPolicy, pn, &pol); ok {
					out = append(out, map[string]any{"policyName": pol.PolicyName, "policyArn": pol.PolicyArn})
				}
			}
			writeJSON(w, http.StatusOK, map[string]any{"policies": out})
			return true
		}
		var cert Certificate
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCert, certID, &cert); ok {
			if p.Operation == "AttachPolicy" {
				if !containsStr(cert.Policies, polName) {
					cert.Policies = append(cert.Policies, polName)
				}
			} else {
				cert.Policies = removeStr(cert.Policies, polName)
			}
			_ = s.store.Put(ctx, sid, acct, reg, kindCert, certID, cert)
		}
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "ListTopicRules":
		list, _ := extraservices.ListTyped[TopicRule](ctx, s.store, sid, acct, reg, kindRule)
		out := make([]map[string]any, 0, len(list))
		for _, rl := range list {
			out = append(out, map[string]any{
				"ruleArn":      rl.RuleArn,
				"ruleName":     rl.RuleName,
				"topicPattern": rl.TopicPattern,
				"createdAt":    rl.CreatedAt,
				"ruleDisabled": rl.RuleDisabled,
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"rules": out})
		return true

	case "CreateTopicRule", "ReplaceTopicRule":
		name := lastPathSegment(path, "/rules/")
		var req struct {
			SQL              string           `json:"sql"`
			Description      string           `json:"description"`
			Actions          []map[string]any `json:"actions"`
			RuleDisabled     bool             `json:"ruleDisabled"`
			TopicRulePayload struct {
				SQL          string           `json:"sql"`
				Description  string           `json:"description"`
				Actions      []map[string]any `json:"actions"`
				RuleDisabled bool             `json:"ruleDisabled"`
			} `json:"topicRulePayload"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		sqlStr := req.SQL
		desc := req.Description
		actions := req.Actions
		disabled := req.RuleDisabled
		if sqlStr == "" && req.TopicRulePayload.SQL != "" {
			sqlStr = req.TopicRulePayload.SQL
			desc = req.TopicRulePayload.Description
			actions = req.TopicRulePayload.Actions
			disabled = req.TopicRulePayload.RuleDisabled
		}
		topicPattern := ""
		if parsed, ok := ParseSQLRule(sqlStr); ok {
			topicPattern = parsed.TopicFilter
		}
		rl := TopicRule{
			RuleName:     name,
			RuleArn:      fmt.Sprintf("arn:aws:iot:%s:%s:rule/%s", reg, acct, name),
			SQL:          sqlStr,
			Description:  desc,
			TopicPattern: topicPattern,
			Actions:      actions,
			RuleDisabled: disabled,
			CreatedAt:    float64(time.Now().UTC().Unix()),
			AccountID:    acct,
			Region:       reg,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindRule, name, rl)
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "GetTopicRule":
		name := lastPathSegment(path, "/rules/")
		var rl TopicRule
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindRule, name, &rl); !ok {
			writeErr(w, http.StatusNotFound, "Rule not found: "+name)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ruleArn": rl.RuleArn,
			"rule": map[string]any{
				"ruleName":     rl.RuleName,
				"sql":          rl.SQL,
				"description":  rl.Description,
				"actions":      rl.Actions,
				"ruleDisabled": rl.RuleDisabled,
				"createdAt":    rl.CreatedAt,
			},
		})
		return true

	case "DeleteTopicRule":
		name := lastPathSegment(path, "/rules/")
		_ = s.store.Delete(ctx, sid, acct, reg, kindRule, name)
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "DescribeEndpoint":
		s.mu.RLock()
		ep := s.endpoint
		s.mu.RUnlock()
		writeJSON(w, http.StatusOK, map[string]any{"endpointAddress": ep})
		return true

	case "ListTagsForResource":
		resARN := r.URL.Query().Get("resourceArn")
		tags := map[string]string{}
		_, _ = s.store.Get(ctx, sid, acct, reg, kindTags, resARN, &tags)
		out := make([]map[string]string, 0, len(tags))
		for k, v := range tags {
			out = append(out, map[string]string{"Key": k, "Value": v})
		}
		writeJSON(w, http.StatusOK, map[string]any{"tags": out})
		return true

	case "TagResource":
		var req struct {
			ResourceARN string `json:"resourceArn"`
			Tags        []struct {
				Key   string `json:"Key"`
				Value string `json:"Value"`
			} `json:"tags"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		tags := map[string]string{}
		_, _ = s.store.Get(ctx, sid, acct, reg, kindTags, req.ResourceARN, &tags)
		for _, t := range req.Tags {
			tags[t.Key] = t.Value
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindTags, req.ResourceARN, tags)
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "UntagResource":
		var req struct {
			ResourceARN string   `json:"resourceArn"`
			TagKeys     []string `json:"tagKeys"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		tags := map[string]string{}
		_, _ = s.store.Get(ctx, sid, acct, reg, kindTags, req.ResourceARN, &tags)
		for _, k := range req.TagKeys {
			delete(tags, k)
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindTags, req.ResourceARN, tags)
		writeJSON(w, http.StatusOK, map[string]any{})
		return true
	}
	return false
}

func (s *Service) handleData(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, c *sts.CallerIdentity) bool {
	ctx, sid, acct, reg := r.Context(), c.SessionID, c.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	path := strings.TrimSuffix(r.URL.Path, "/")

	switch p.Operation {
	case "GetThingShadow":
		thing := strings.TrimSuffix(strings.TrimPrefix(path, "/things/"), "/shadow")
		thing, _ = url.PathUnescape(thing)
		var sh ThingShadow
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindShadow, thing, &sh); !ok {
			writeErr(w, http.StatusNotFound, "Shadow not found for thing: "+thing)
			return true
		}
		writeJSON(w, http.StatusOK, sh)
		return true

	case "UpdateThingShadow":
		thing := strings.TrimSuffix(strings.TrimPrefix(path, "/things/"), "/shadow")
		thing, _ = url.PathUnescape(thing)
		var incoming struct {
			State struct {
				Desired  map[string]any `json:"desired"`
				Reported map[string]any `json:"reported"`
			} `json:"state"`
		}
		if err := json.Unmarshal(p.RawBody, &incoming); err != nil {
			writeErr(w, http.StatusBadRequest, "Invalid shadow JSON: "+err.Error())
			return true
		}
		var sh ThingShadow
		_, _ = s.store.Get(ctx, sid, acct, reg, kindShadow, thing, &sh)
		sh.State.Desired = mergeMap(sh.State.Desired, incoming.State.Desired)
		sh.State.Reported = mergeMap(sh.State.Reported, incoming.State.Reported)
		sh.State.Delta = computeDelta(sh.State.Desired, sh.State.Reported)
		sh.Version++
		sh.Timestamp = time.Now().UTC().Unix()
		_ = s.store.Put(ctx, sid, acct, reg, kindShadow, thing, sh)
		raw, _ := json.Marshal(sh)
		s.broker.Publish(sid, "$aws/things/"+thing+"/shadow/update/accepted", raw, 0, false)
		if len(sh.State.Delta) > 0 {
			deltaRaw, _ := json.Marshal(map[string]any{"version": sh.Version, "timestamp": sh.Timestamp, "state": sh.State.Delta})
			s.broker.Publish(sid, "$aws/things/"+thing+"/shadow/update/delta", deltaRaw, 0, false)
		}
		writeJSON(w, http.StatusOK, sh)
		return true

	case "DeleteThingShadow":
		thing := strings.TrimSuffix(strings.TrimPrefix(path, "/things/"), "/shadow")
		thing, _ = url.PathUnescape(thing)
		_ = s.store.Delete(ctx, sid, acct, reg, kindShadow, thing)
		writeJSON(w, http.StatusOK, map[string]any{"version": 1, "timestamp": time.Now().UTC().Unix()})
		return true

	case "Publish":
		topic := strings.TrimPrefix(path, "/topics/")
		topic, _ = url.PathUnescape(topic)
		if topic == "" {
			writeErr(w, http.StatusBadRequest, "topic required")
			return true
		}
		retain := strings.EqualFold(r.URL.Query().Get("retain"), "true")
		qos := byte(0)
		if r.URL.Query().Get("qos") == "1" {
			qos = 1
		}
		s.broker.Publish(sid, topic, p.RawBody, qos, retain)
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "ListRetainedMessages":
		msgs := s.broker.ListRetained(sid)
		out := make([]map[string]any, 0, len(msgs))
		for _, m := range msgs {
			out = append(out, map[string]any{
				"topic":            m.Topic,
				"payloadSize":      len(m.Payload),
				"qos":              int(m.QoS),
				"lastModifiedTime": m.Timestamp,
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"retainedTopics": out})
		return true

	case "GetRetainedMessage":
		topic := strings.TrimPrefix(path, "/retainedMessage/")
		topic, _ = url.PathUnescape(topic)
		m, ok := s.broker.GetRetained(sid, topic)
		if !ok {
			writeErr(w, http.StatusNotFound, "Retained message not found: "+topic)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"topic":            m.Topic,
			"payload":          m.Payload,
			"qos":              int(m.QoS),
			"lastModifiedTime": m.Timestamp,
		})
		return true
	}
	return false
}

func mergeMap(base, patch map[string]any) map[string]any {
	if patch == nil {
		return base
	}
	if base == nil {
		base = make(map[string]any, len(patch))
	}
	for k, v := range patch {
		if v == nil {
			delete(base, k)
			continue
		}
		if vm, ok := v.(map[string]any); ok {
			if bm, ok2 := base[k].(map[string]any); ok2 {
				base[k] = mergeMap(bm, vm)
				continue
			}
		}
		base[k] = v
	}
	return base
}

func computeDelta(desired, reported map[string]any) map[string]any {
	if len(desired) == 0 {
		return nil
	}
	delta := make(map[string]any)
	for k, dv := range desired {
		rv, ok := reported[k]
		if !ok {
			delta[k] = dv
			continue
		}
		if dm, okD := dv.(map[string]any); okD {
			if rm, okR := rv.(map[string]any); okR {
				if sub := computeDelta(dm, rm); len(sub) > 0 {
					delta[k] = sub
				}
				continue
			}
		}
		if fmt.Sprint(dv) != fmt.Sprint(rv) {
			delta[k] = dv
		}
	}
	if len(delta) == 0 {
		return nil
	}
	return delta
}

func lastPathSegment(path, prefix string) string {
	s := strings.TrimPrefix(path, prefix)
	s, _ = url.PathUnescape(s)
	return strings.Trim(s, "/")
}

func containsStr(ss []string, target string) bool {
	for _, s := range ss {
		if s == target {
			return true
		}
	}
	return false
}

func removeStr(ss []string, target string) []string {
	out := ss[:0]
	for _, s := range ss {
		if s != target {
			out = append(out, s)
		}
	}
	return out
}
