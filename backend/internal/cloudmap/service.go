package cloudmap

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/reconciler"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type Tag struct {
	Key   string `json:"Key"`
	Value string `json:"Value"`
}

type DNSRecord struct {
	Type string `json:"Type"` // A, AAAA, SRV, CNAME
	TTL  int64  `json:"TTL"`
}

type DNSConfig struct {
	NamespaceId   string      `json:"NamespaceId,omitempty"`
	RoutingPolicy string      `json:"RoutingPolicy,omitempty"`
	DnsRecords    []DNSRecord `json:"DnsRecords,omitempty"`
}

type Namespace struct {
	Id           string            `json:"Id"`
	Arn          string            `json:"Arn"`
	Name         string            `json:"Name"`
	Type         string            `json:"Type"` // DNS_PRIVATE, DNS_PUBLIC, HTTP
	Description  string            `json:"Description,omitempty"`
	Vpc          string            `json:"Vpc,omitempty"`
	ServiceCount int               `json:"ServiceCount"`
	CreateDate   float64           `json:"CreateDate"`
	Tags         map[string]string `json:"-"`
	AccountID    string            `json:"-"`
	Region       string            `json:"-"`
}

type CMService struct {
	Id            string            `json:"Id"`
	Arn           string            `json:"Arn"`
	Name          string            `json:"Name"`
	NamespaceId   string            `json:"NamespaceId"`
	Description   string            `json:"Description,omitempty"`
	InstanceCount int               `json:"InstanceCount"`
	DnsConfig     *DNSConfig        `json:"DnsConfig,omitempty"`
	Type          string            `json:"Type,omitempty"`
	CreateDate    float64           `json:"CreateDate"`
	Tags          map[string]string `json:"-"`
	AccountID     string            `json:"-"`
	Region        string            `json:"-"`
}

type Instance struct {
	Id           string            `json:"Id"`
	ServiceId    string            `json:"ServiceId"`
	Attributes   map[string]string `json:"Attributes"`
	HealthStatus string            `json:"HealthStatus,omitempty"`
	AccountID    string            `json:"-"`
	Region       string            `json:"-"`
}

type Operation struct {
	Id         string            `json:"Id"`
	Type       string            `json:"Type"`
	Status     string            `json:"Status"`
	CreateDate float64           `json:"CreateDate"`
	UpdateDate float64           `json:"UpdateDate"`
	Targets    map[string]string `json:"Targets,omitempty"`
}

type Service struct {
	store    *Store
	mu       sync.RWMutex
	onChange func(sessionID string)
}

func NewService(store *Store) *Service {
	return &Service{store: store}
}

func (s *Service) Store() *Store { return s.store }

func (s *Service) SetOnChange(fn func(sessionID string)) {
	s.mu.Lock()
	s.onChange = fn
	s.mu.Unlock()
}

func (s *Service) notifyChange(sid string) {
	s.mu.RLock()
	fn := s.onChange
	s.mu.RUnlock()
	if fn != nil {
		fn(sid)
	}
}

func shortID(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return prefix + "-" + hex.EncodeToString(b)
}

func writeCMJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeCMError(w http.ResponseWriter, status int, code, msg string) {
	writeCMJSON(w, status, map[string]string{
		"__type":  code,
		"message": msg,
	})
}

func (s *Service) recordOp(ctx context.Context, sid, acct, reg, opType, targetKey, targetVal string) string {
	id := shortID("op")
	now := float64(time.Now().UTC().Unix())
	op := Operation{
		Id:         id,
		Type:       opType,
		Status:     "SUCCESS",
		CreateDate: now,
		UpdateDate: now,
		Targets:    map[string]string{targetKey: targetVal},
	}
	_ = s.store.Put(ctx, sid, acct, reg, kindOperation, id, op)
	return id
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || s.store == nil {
		return false
	}
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	reg := p.Region
	if reg == "" {
		reg = "us-east-1"
	}

	switch p.Operation {
	case "CreatePrivateDnsNamespace", "CreatePublicDnsNamespace", "CreateHttpNamespace":
		var req struct {
			Name        string `json:"Name"`
			Vpc         string `json:"Vpc"`
			Description string `json:"Description"`
			Tags        []Tag  `json:"Tags"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil || strings.TrimSpace(req.Name) == "" {
			writeCMError(w, http.StatusBadRequest, "InvalidInput", "Name is required")
			return true
		}
		nsType := "DNS_PRIVATE"
		if p.Operation == "CreatePublicDnsNamespace" {
			nsType = "DNS_PUBLIC"
		} else if p.Operation == "CreateHttpNamespace" {
			nsType = "HTTP"
		}
		if nsType == "DNS_PRIVATE" && strings.TrimSpace(req.Vpc) == "" {
			writeCMError(w, http.StatusBadRequest, "InvalidInput", "Vpc is required for private DNS namespace")
			return true
		}
		id := shortID("ns")
		tags := map[string]string{}
		for _, t := range req.Tags {
			if t.Key != "" {
				tags[t.Key] = t.Value
			}
		}
		ns := Namespace{
			Id:          id,
			Arn:         fmt.Sprintf("arn:aws:servicediscovery:%s:%s:namespace/%s", reg, acct, id),
			Name:        strings.TrimSpace(req.Name),
			Type:        nsType,
			Description: req.Description,
			Vpc:         req.Vpc,
			CreateDate:  float64(time.Now().UTC().Unix()),
			Tags:        tags,
			AccountID:   acct,
			Region:      reg,
		}
		if err := s.store.Put(ctx, sid, acct, reg, kindNamespace, id, ns); err != nil {
			writeCMError(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		opID := s.recordOp(ctx, sid, acct, reg, "CREATE_NAMESPACE", "NAMESPACE", id)
		s.notifyChange(sid)
		writeCMJSON(w, http.StatusOK, map[string]any{"OperationId": opID})
		return true

	case "GetNamespace":
		var req struct {
			Id string `json:"Id"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var ns Namespace
		ok, err := s.store.Get(ctx, sid, acct, reg, kindNamespace, req.Id, &ns)
		if err != nil || !ok {
			writeCMError(w, http.StatusBadRequest, "NamespaceNotFound", "Namespace not found: "+req.Id)
			return true
		}
		writeCMJSON(w, http.StatusOK, map[string]any{"Namespace": ns})
		return true

	case "ListNamespaces":
		list, err := ListTyped[Namespace](ctx, s.store, sid, acct, reg, kindNamespace)
		if err != nil {
			writeCMError(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		writeCMJSON(w, http.StatusOK, map[string]any{"Namespaces": list})
		return true

	case "DeleteNamespace":
		var req struct {
			Id string `json:"Id"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var ns Namespace
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindNamespace, req.Id, &ns); !ok {
			writeCMError(w, http.StatusBadRequest, "NamespaceNotFound", "Namespace not found: "+req.Id)
			return true
		}
		svcs, _ := ListTyped[CMService](ctx, s.store, sid, acct, reg, kindService)
		for _, sv := range svcs {
			if sv.NamespaceId == req.Id {
				writeCMError(w, http.StatusBadRequest, "ResourceInUse", "Namespace contains services")
				return true
			}
		}
		_ = s.store.Delete(ctx, sid, acct, reg, kindNamespace, req.Id)
		opID := s.recordOp(ctx, sid, acct, reg, "DELETE_NAMESPACE", "NAMESPACE", req.Id)
		s.notifyChange(sid)
		writeCMJSON(w, http.StatusOK, map[string]any{"OperationId": opID})
		return true

	case "CreateService":
		var req struct {
			Name        string     `json:"Name"`
			NamespaceId string     `json:"NamespaceId"`
			Description string     `json:"Description"`
			DnsConfig   *DNSConfig `json:"DnsConfig"`
			Tags        []Tag      `json:"Tags"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil || strings.TrimSpace(req.Name) == "" {
			writeCMError(w, http.StatusBadRequest, "InvalidInput", "Name is required")
			return true
		}
		nsID := req.NamespaceId
		if nsID == "" && req.DnsConfig != nil {
			nsID = req.DnsConfig.NamespaceId
		}
		var ns Namespace
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindNamespace, nsID, &ns); !ok {
			writeCMError(w, http.StatusBadRequest, "NamespaceNotFound", "Namespace not found: "+nsID)
			return true
		}
		id := shortID("srv")
		tags := map[string]string{}
		for _, t := range req.Tags {
			if t.Key != "" {
				tags[t.Key] = t.Value
			}
		}
		svcType := "DNS_HTTP"
		if ns.Type == "HTTP" {
			svcType = "HTTP"
		}
		sv := CMService{
			Id:          id,
			Arn:         fmt.Sprintf("arn:aws:servicediscovery:%s:%s:service/%s", reg, acct, id),
			Name:        strings.TrimSpace(req.Name),
			NamespaceId: nsID,
			Description: req.Description,
			DnsConfig:   req.DnsConfig,
			Type:        svcType,
			CreateDate:  float64(time.Now().UTC().Unix()),
			Tags:        tags,
			AccountID:   acct,
			Region:      reg,
		}
		if err := s.store.Put(ctx, sid, acct, reg, kindService, id, sv); err != nil {
			writeCMError(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		ns.ServiceCount++
		_ = s.store.Put(ctx, sid, acct, reg, kindNamespace, ns.Id, ns)
		s.notifyChange(sid)
		writeCMJSON(w, http.StatusOK, map[string]any{"Service": sv})
		return true

	case "GetService":
		var req struct {
			Id string `json:"Id"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var sv CMService
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindService, req.Id, &sv); !ok {
			writeCMError(w, http.StatusBadRequest, "ServiceNotFound", "Service not found: "+req.Id)
			return true
		}
		writeCMJSON(w, http.StatusOK, map[string]any{"Service": sv})
		return true

	case "ListServices":
		list, err := ListTyped[CMService](ctx, s.store, sid, acct, reg, kindService)
		if err != nil {
			writeCMError(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		writeCMJSON(w, http.StatusOK, map[string]any{"Services": list})
		return true

	case "UpdateService":
		var req struct {
			Id      string `json:"Id"`
			Service struct {
				Description string     `json:"Description"`
				DnsConfig   *DNSConfig `json:"DnsConfig"`
			} `json:"Service"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var sv CMService
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindService, req.Id, &sv); !ok {
			writeCMError(w, http.StatusBadRequest, "ServiceNotFound", "Service not found: "+req.Id)
			return true
		}
		if req.Service.Description != "" {
			sv.Description = req.Service.Description
		}
		if req.Service.DnsConfig != nil {
			sv.DnsConfig = req.Service.DnsConfig
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindService, sv.Id, sv)
		opID := s.recordOp(ctx, sid, acct, reg, "UPDATE_SERVICE", "SERVICE", sv.Id)
		s.notifyChange(sid)
		writeCMJSON(w, http.StatusOK, map[string]any{"OperationId": opID})
		return true

	case "DeleteService":
		var req struct {
			Id string `json:"Id"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var sv CMService
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindService, req.Id, &sv); !ok {
			writeCMError(w, http.StatusBadRequest, "ServiceNotFound", "Service not found: "+req.Id)
			return true
		}
		_ = s.store.Delete(ctx, sid, acct, reg, kindService, req.Id)
		var ns Namespace
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindNamespace, sv.NamespaceId, &ns); ok && ns.ServiceCount > 0 {
			ns.ServiceCount--
			_ = s.store.Put(ctx, sid, acct, reg, kindNamespace, ns.Id, ns)
		}
		s.notifyChange(sid)
		writeCMJSON(w, http.StatusOK, map[string]any{})
		return true

	case "RegisterInstance":
		var req struct {
			ServiceId  string            `json:"ServiceId"`
			InstanceId string            `json:"InstanceId"`
			Attributes map[string]string `json:"Attributes"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil || req.ServiceId == "" || req.InstanceId == "" {
			writeCMError(w, http.StatusBadRequest, "InvalidInput", "ServiceId and InstanceId are required")
			return true
		}
		var sv CMService
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindService, req.ServiceId, &sv); !ok {
			writeCMError(w, http.StatusBadRequest, "ServiceNotFound", "Service not found: "+req.ServiceId)
			return true
		}
		instKey := req.ServiceId + "|" + req.InstanceId
		var existing Instance
		existed, _ := s.store.Get(ctx, sid, acct, reg, kindInstance, instKey, &existing)
		inst := Instance{
			Id:           req.InstanceId,
			ServiceId:    req.ServiceId,
			Attributes:   req.Attributes,
			HealthStatus: "HEALTHY",
			AccountID:    acct,
			Region:       reg,
		}
		if inst.Attributes == nil {
			inst.Attributes = map[string]string{}
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindInstance, instKey, inst)
		if !existed {
			sv.InstanceCount++
			_ = s.store.Put(ctx, sid, acct, reg, kindService, sv.Id, sv)
		}
		opID := s.recordOp(ctx, sid, acct, reg, "REGISTER_INSTANCE", "INSTANCE", req.InstanceId)
		s.notifyChange(sid)
		writeCMJSON(w, http.StatusOK, map[string]any{"OperationId": opID})
		return true

	case "UpdateInstanceCustomHealthStatus":
		var req struct {
			ServiceId  string `json:"ServiceId"`
			InstanceId string `json:"InstanceId"`
			Status     string `json:"Status"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		st := strings.ToUpper(strings.TrimSpace(req.Status))
		if st != "HEALTHY" && st != "UNHEALTHY" {
			writeCMError(w, http.StatusBadRequest, "InvalidInput", "Status must be HEALTHY or UNHEALTHY")
			return true
		}
		instKey := req.ServiceId + "|" + req.InstanceId
		var inst Instance
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindInstance, instKey, &inst); !ok {
			writeCMError(w, http.StatusBadRequest, "InstanceNotFound", "Instance not found: "+req.InstanceId)
			return true
		}
		inst.HealthStatus = st
		_ = s.store.Put(ctx, sid, acct, reg, kindInstance, instKey, inst)
		s.notifyChange(sid)
		writeCMJSON(w, http.StatusOK, map[string]any{})
		return true

	case "GetInstancesHealthStatus":
		var req struct {
			ServiceId string   `json:"ServiceId"`
			Instances []string `json:"Instances"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all, _ := ListTyped[Instance](ctx, s.store, sid, acct, reg, kindInstance)
		want := map[string]bool{}
		for _, id := range req.Instances {
			want[id] = true
		}
		statusMap := map[string]string{}
		for _, inst := range all {
			if req.ServiceId != "" && inst.ServiceId != req.ServiceId {
				continue
			}
			if len(want) > 0 && !want[inst.Id] {
				continue
			}
			hs := inst.HealthStatus
			if hs == "" {
				hs = "HEALTHY"
			}
			statusMap[inst.Id] = hs
		}
		writeCMJSON(w, http.StatusOK, map[string]any{"Status": statusMap})
		return true

	case "DeregisterInstance":
		var req struct {
			ServiceId  string `json:"ServiceId"`
			InstanceId string `json:"InstanceId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		instKey := req.ServiceId + "|" + req.InstanceId
		var inst Instance
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindInstance, instKey, &inst); !ok {
			writeCMError(w, http.StatusBadRequest, "InstanceNotFound", "Instance not found: "+req.InstanceId)
			return true
		}
		_ = s.store.Delete(ctx, sid, acct, reg, kindInstance, instKey)
		var sv CMService
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindService, req.ServiceId, &sv); ok && sv.InstanceCount > 0 {
			sv.InstanceCount--
			_ = s.store.Put(ctx, sid, acct, reg, kindService, sv.Id, sv)
		}
		opID := s.recordOp(ctx, sid, acct, reg, "DEREGISTER_INSTANCE", "INSTANCE", req.InstanceId)
		s.notifyChange(sid)
		writeCMJSON(w, http.StatusOK, map[string]any{"OperationId": opID})
		return true

	case "GetInstance":
		var req struct {
			ServiceId  string `json:"ServiceId"`
			InstanceId string `json:"InstanceId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var inst Instance
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindInstance, req.ServiceId+"|"+req.InstanceId, &inst); !ok {
			writeCMError(w, http.StatusBadRequest, "InstanceNotFound", "Instance not found: "+req.InstanceId)
			return true
		}
		writeCMJSON(w, http.StatusOK, map[string]any{"Instance": inst})
		return true

	case "ListInstances":
		var req struct {
			ServiceId string `json:"ServiceId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all, _ := ListTyped[Instance](ctx, s.store, sid, acct, reg, kindInstance)
		out := make([]Instance, 0)
		for _, inst := range all {
			if req.ServiceId == "" || inst.ServiceId == req.ServiceId {
				out = append(out, inst)
			}
		}
		writeCMJSON(w, http.StatusOK, map[string]any{"Instances": out})
		return true

	case "DiscoverInstances":
		var req struct {
			NamespaceName   string            `json:"NamespaceName"`
			ServiceName     string            `json:"ServiceName"`
			QueryParameters map[string]string `json:"QueryParameters"`
			HealthStatus    string            `json:"HealthStatus"`
			MaxResults      int               `json:"MaxResults"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		filterHealth := strings.ToUpper(strings.TrimSpace(req.HealthStatus))
		if filterHealth == "" {
			filterHealth = "HEALTHY"
		}
		namespaces, _ := ListTyped[Namespace](ctx, s.store, sid, acct, reg, kindNamespace)
		var nsID string
		for _, ns := range namespaces {
			if ns.Name == req.NamespaceName {
				nsID = ns.Id
				break
			}
		}
		if nsID == "" {
			writeCMError(w, http.StatusBadRequest, "NamespaceNotFound", "Namespace not found: "+req.NamespaceName)
			return true
		}
		svcs, _ := ListTyped[CMService](ctx, s.store, sid, acct, reg, kindService)
		var svID string
		for _, sv := range svcs {
			if sv.NamespaceId == nsID && sv.Name == req.ServiceName {
				svID = sv.Id
				break
			}
		}
		if svID == "" {
			writeCMError(w, http.StatusBadRequest, "ServiceNotFound", "Service not found: "+req.ServiceName)
			return true
		}
		all, _ := ListTyped[Instance](ctx, s.store, sid, acct, reg, kindInstance)
		matchedAll := make([]map[string]any, 0)
		filtered := make([]map[string]any, 0)
		for _, inst := range all {
			if inst.ServiceId != svID {
				continue
			}
			match := true
			for k, v := range req.QueryParameters {
				if inst.Attributes[k] != v {
					match = false
					break
				}
			}
			if !match {
				continue
			}
			hs := inst.HealthStatus
			if hs == "" {
				hs = "HEALTHY"
			}
			entry := map[string]any{
				"InstanceId":    inst.Id,
				"NamespaceName": req.NamespaceName,
				"ServiceName":   req.ServiceName,
				"HealthStatus":  hs,
				"Attributes":    inst.Attributes,
			}
			matchedAll = append(matchedAll, entry)
			if filterHealth == "ALL" || hs == filterHealth || (filterHealth == "HEALTHY_OR_ELSE_ALL" && hs == "HEALTHY") {
				filtered = append(filtered, entry)
			}
		}
		if filterHealth == "HEALTHY_OR_ELSE_ALL" && len(filtered) == 0 {
			filtered = matchedAll
		}
		if req.MaxResults > 0 && len(filtered) > req.MaxResults {
			filtered = filtered[:req.MaxResults]
		}
		writeCMJSON(w, http.StatusOK, map[string]any{"Instances": filtered})
		return true

	case "GetOperation":
		var req struct {
			OperationId string `json:"OperationId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var op Operation
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindOperation, req.OperationId, &op); !ok {
			writeCMError(w, http.StatusBadRequest, "OperationNotFound", "Operation not found: "+req.OperationId)
			return true
		}
		writeCMJSON(w, http.StatusOK, map[string]any{"Operation": op})
		return true

	case "ListOperations":
		ops, _ := ListTyped[Operation](ctx, s.store, sid, acct, reg, kindOperation)
		writeCMJSON(w, http.StatusOK, map[string]any{"Operations": ops})
		return true

	case "TagResource", "UntagResource", "ListTagsForResource":
		return s.handleTags(w, ctx, sid, acct, reg, p)
	}
	return false
}

func (s *Service) handleTags(w http.ResponseWriter, ctx context.Context, sid, acct, reg string, p *gateway.ParsedRequest) bool {
	var req struct {
		ResourceARN string   `json:"ResourceARN"`
		Tags        []Tag    `json:"Tags"`
		TagKeys     []string `json:"TagKeys"`
	}
	_ = json.Unmarshal(p.RawBody, &req)
	updateTags := func(apply func(map[string]string) map[string]string) (map[string]string, bool) {
		namespaces, _ := ListTyped[Namespace](ctx, s.store, sid, acct, reg, kindNamespace)
		for _, ns := range namespaces {
			if ns.Arn == req.ResourceARN {
				if apply != nil {
					ns.Tags = apply(ns.Tags)
					_ = s.store.Put(ctx, sid, acct, reg, kindNamespace, ns.Id, ns)
				}
				return ns.Tags, true
			}
		}
		svcs, _ := ListTyped[CMService](ctx, s.store, sid, acct, reg, kindService)
		for _, sv := range svcs {
			if sv.Arn == req.ResourceARN {
				if apply != nil {
					sv.Tags = apply(sv.Tags)
					_ = s.store.Put(ctx, sid, acct, reg, kindService, sv.Id, sv)
				}
				return sv.Tags, true
			}
		}
		return nil, false
	}

	switch p.Operation {
	case "TagResource":
		_, ok := updateTags(func(m map[string]string) map[string]string {
			if m == nil {
				m = map[string]string{}
			}
			for _, t := range req.Tags {
				m[t.Key] = t.Value
			}
			return m
		})
		if !ok {
			writeCMError(w, http.StatusBadRequest, "ResourceNotFoundException", "Resource not found")
			return true
		}
		writeCMJSON(w, http.StatusOK, map[string]any{})
	case "UntagResource":
		_, ok := updateTags(func(m map[string]string) map[string]string {
			for _, k := range req.TagKeys {
				delete(m, k)
			}
			return m
		})
		if !ok {
			writeCMError(w, http.StatusBadRequest, "ResourceNotFoundException", "Resource not found")
			return true
		}
		writeCMJSON(w, http.StatusOK, map[string]any{})
	case "ListTagsForResource":
		m, ok := updateTags(nil)
		if !ok {
			writeCMError(w, http.StatusBadRequest, "ResourceNotFoundException", "Resource not found")
			return true
		}
		tags := make([]Tag, 0, len(m))
		for k, v := range m {
			tags = append(tags, Tag{Key: k, Value: v})
		}
		writeCMJSON(w, http.StatusOK, map[string]any{"Tags": tags})
	}
	return true
}

// resolveServiceID accepts either a Cloud Map service ID (srv-...) or ARN.
func (s *Service) resolveServiceID(ctx context.Context, sid, acct, reg, ref string) (CMService, bool) {
	id := strings.TrimSpace(ref)
	if idx := strings.LastIndex(id, ":service/"); idx >= 0 {
		id = id[idx+len(":service/"):]
	}
	var sv CMService
	if ok, _ := s.store.Get(ctx, sid, acct, reg, kindService, id, &sv); ok {
		return sv, true
	}
	return CMService{}, false
}

// RegisterInstanceInternal registers a service instance programmatically (e.g. from ECS ServiceRegistries).
func (s *Service) RegisterInstanceInternal(ctx context.Context, sid, acct, reg, serviceRef, instanceID string, attrs map[string]string) error {
	sv, ok := s.resolveServiceID(ctx, sid, acct, reg, serviceRef)
	if !ok {
		return fmt.Errorf("cloudmap service not found: %s", serviceRef)
	}
	instKey := sv.Id + "|" + instanceID
	var existing Instance
	existed, _ := s.store.Get(ctx, sid, acct, reg, kindInstance, instKey, &existing)
	if attrs == nil {
		attrs = map[string]string{}
	}
	inst := Instance{
		Id:           instanceID,
		ServiceId:    sv.Id,
		Attributes:   attrs,
		HealthStatus: "HEALTHY",
		AccountID:    acct,
		Region:       reg,
	}
	if err := s.store.Put(ctx, sid, acct, reg, kindInstance, instKey, inst); err != nil {
		return err
	}
	if !existed {
		sv.InstanceCount++
		_ = s.store.Put(ctx, sid, acct, reg, kindService, sv.Id, sv)
	}
	s.notifyChange(sid)
	return nil
}

// DeregisterInstanceInternal removes a service instance programmatically (e.g. when an ECS task stops).
func (s *Service) DeregisterInstanceInternal(ctx context.Context, sid, acct, reg, serviceRef, instanceID string) error {
	sv, ok := s.resolveServiceID(ctx, sid, acct, reg, serviceRef)
	if !ok {
		return nil
	}
	instKey := sv.Id + "|" + instanceID
	var existing Instance
	if found, _ := s.store.Get(ctx, sid, acct, reg, kindInstance, instKey, &existing); !found {
		return nil
	}
	_ = s.store.Delete(ctx, sid, acct, reg, kindInstance, instKey)
	if sv.InstanceCount > 0 {
		sv.InstanceCount--
		_ = s.store.Put(ctx, sid, acct, reg, kindService, sv.Id, sv)
	}
	s.notifyChange(sid)
	return nil
}

// DNSRecordsForVPC emits Route 53 A and SRV records (plus per-instance A records for SRV targets)
// for healthy instances in private DNS namespaces attached to vpcID.
func (s *Service) DNSRecordsForVPC(ctx context.Context, sid, acctID, vpcID string) []reconciler.Route53Record {
	if s.store == nil || vpcID == "" {
		return nil
	}
	namespaces, err := ListTyped[Namespace](ctx, s.store, sid, acctID, "", kindNamespace)
	if err != nil {
		return nil
	}
	var out []reconciler.Route53Record
	for _, ns := range namespaces {
		if ns.Type != "DNS_PRIVATE" || ns.Vpc != vpcID {
			continue
		}
		svcs, _ := ListTyped[CMService](ctx, s.store, sid, acctID, ns.Region, kindService)
		insts, _ := ListTyped[Instance](ctx, s.store, sid, acctID, ns.Region, kindInstance)
		for _, sv := range svcs {
			if sv.NamespaceId != ns.Id {
				continue
			}
			fqdn := strings.TrimSuffix(sv.Name, ".") + "." + strings.TrimSuffix(ns.Name, ".")
			var ips, srvs []string
			for _, inst := range insts {
				if inst.ServiceId != sv.Id {
					continue
				}
				if strings.EqualFold(inst.HealthStatus, "UNHEALTHY") {
					continue
				}
				ip := inst.Attributes["AWS_INSTANCE_IPV4"]
				if ip != "" {
					ips = append(ips, ip)
				}
				if port := inst.Attributes["AWS_INSTANCE_PORT"]; port != "" {
					instFQDN := inst.Id + "." + fqdn
					srvs = append(srvs, fmt.Sprintf("1 1 %s %s", port, instFQDN))
					if ip != "" {
						out = append(out, reconciler.Route53Record{Name: instFQDN, Type: "A", Values: []string{ip}})
					}
				}
			}
			if len(ips) > 0 {
				out = append(out, reconciler.Route53Record{Name: fqdn, Type: "A", Values: ips})
			}
			if len(srvs) > 0 {
				out = append(out, reconciler.Route53Record{Name: fqdn, Type: "SRV", Values: srvs})
			}
		}
	}
	return out
}
