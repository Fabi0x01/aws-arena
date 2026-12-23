package heavydata

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/reconciler"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const kindOSDomain = "opensearch_domain"

type OSDomain struct {
	DomainId       string         `json:"DomainId"`
	DomainName     string         `json:"DomainName"`
	ARN            string         `json:"ARN"`
	Endpoint       string         `json:"Endpoint"`
	EngineVersion  string         `json:"EngineVersion,omitempty"`
	ClusterConfig  map[string]any `json:"ClusterConfig,omitempty"`
	EBSOptions     map[string]any `json:"EBSOptions,omitempty"`
	VPCOptions     map[string]any `json:"VPCOptions,omitempty"`
	AccessPolicies string         `json:"AccessPolicies,omitempty"`
	Created        bool           `json:"Created"`
	Deleted        bool           `json:"Deleted"`
	Processing     bool           `json:"Processing"`
	AccountID      string         `json:"-"`
	Region         string         `json:"-"`
	ContainerID    string         `json:"_containerId,omitempty"`
	HostPort       int            `json:"_hostPort,omitempty"`
}

type osContainerRef struct {
	containerID string
	hostPort    int
}

// OpenSearchService implements OpenSearch control plane plus optional on-demand
// opensearchproject/opensearch:2.11.0 containers and an enhanced in-memory fallback engine.
type OpenSearchService struct {
	store      *Store
	mu         sync.RWMutex
	activeSess func() string
	docker     dockerctl.Client
	ec2Store   *ec2cp.Store
	rec        *reconciler.Reconciler
	docs       map[string]map[string]map[string]any // session|domain|index -> docID -> doc
	mappings   map[string]map[string]any            // session|domain|index -> mapping JSON
	containers map[string]osContainerRef            // session|domain -> container ref
}

func NewOpenSearchService(store *Store) *OpenSearchService {
	return &OpenSearchService{
		store:      store,
		docs:       make(map[string]map[string]map[string]any),
		mappings:   make(map[string]map[string]any),
		containers: make(map[string]osContainerRef),
	}
}

func (s *OpenSearchService) SetDocker(docker dockerctl.Client, ec2Store *ec2cp.Store, rec *reconciler.Reconciler) {
	s.mu.Lock()
	s.docker = docker
	s.ec2Store = ec2Store
	s.rec = rec
	s.mu.Unlock()
}

func (s *OpenSearchService) SetActiveSessionFunc(fn func() string) {
	s.mu.Lock()
	s.activeSess = fn
	s.mu.Unlock()
}

func (s *OpenSearchService) currentSession() string {
	s.mu.RLock()
	fn := s.activeSess
	s.mu.RUnlock()
	if fn != nil {
		if sid := fn(); sid != "" {
			return sid
		}
	}
	return "default"
}

func (s *OpenSearchService) isFakeDocker(d dockerctl.Client) bool {
	_, ok := d.(*dockerctl.FakeClient)
	return ok
}

func osFreeLocalPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

func (s *OpenSearchService) maybeStartContainer(ctx context.Context, sid, acct, reg string, dom *OSDomain) {
	s.mu.RLock()
	docker := s.docker
	ec2St := s.ec2Store
	rec := s.rec
	s.mu.RUnlock()
	if docker == nil {
		return
	}
	img := strings.TrimSpace(os.Getenv("ARENA_OPENSEARCH_IMAGE"))
	if img == "" {
		img = "opensearchproject/opensearch:2.11.0"
	}
	wantContainer := os.Getenv("ARENA_OPENSEARCH_CONTAINER") == "1" || (!s.isFakeDocker(docker) && docker.ImageExists(ctx, img))
	if !wantContainer {
		return
	}
	if !s.isFakeDocker(docker) && !docker.ImageExists(ctx, img) {
		if err := docker.PullImage(ctx, img, ""); err != nil {
			return
		}
	}
	port, err := osFreeLocalPort()
	if err != nil {
		return
	}
	spec := dockerctl.ContainerSpec{
		Name:  fmt.Sprintf("aws-arena-os-%s-%s", sid, strings.ToLower(dom.DomainName)),
		Image: img,
		Env: []string{
			"discovery.type=single-node",
			"DISABLE_SECURITY_PLUGIN=true",
			"plugins.security.disabled=true",
			"OPENSEARCH_JAVA_OPTS=-Xms256m -Xmx256m",
		},
		Labels: map[string]string{
			"aws-arena.session": sid,
			"aws-arena.role":    "opensearch",
			"aws-arena.domain":  dom.DomainName,
		},
		PortBindings: map[string]string{
			"9200/tcp": fmt.Sprintf("127.0.0.1:%d", port),
		},
	}
	if dom.VPCOptions != nil && ec2St != nil {
		if subsRaw, ok := dom.VPCOptions["SubnetIds"].([]any); ok && len(subsRaw) > 0 {
			if subID, ok := subsRaw[0].(string); ok && subID != "" {
				var sub ec2cp.Subnet
				if okGet, _ := ec2St.Get(ctx, sid, "subnet", subID, &sub); okGet {
					spec.Network = fmt.Sprintf("aws-arena-vpc-%s-%s", sid, sub.VpcID)
				}
			}
		}
	}
	cid, err := docker.RunContainer(ctx, spec)
	if err != nil {
		return
	}
	if rec != nil && dom.VPCOptions != nil && ec2St != nil {
		var sgs []string
		if sgsRaw, ok := dom.VPCOptions["SecurityGroupIds"].([]any); ok {
			for _, g := range sgsRaw {
				if gs, ok := g.(string); ok && gs != "" {
					sgs = append(sgs, gs)
				}
			}
		}
		if len(sgs) > 0 {
			if subsRaw, ok := dom.VPCOptions["SubnetIds"].([]any); ok && len(subsRaw) > 0 {
				if subID, ok := subsRaw[0].(string); ok && subID != "" {
					var sub ec2cp.Subnet
					if okGet, _ := ec2St.Get(ctx, sid, "subnet", subID, &sub); okGet && sub.RouterIP != "" {
						_ = rec.ApplyECSTaskSecurityGroups(ctx, sid, acct, cid, sub.RouterIP, sgs, []int{9200, 443})
					}
				}
			}
		}
	}
	dom.ContainerID = cid
	dom.HostPort = port
	s.mu.Lock()
	s.containers[sid+"|"+strings.ToLower(dom.DomainName)] = osContainerRef{containerID: cid, hostPort: port}
	s.mu.Unlock()
}

func (s *OpenSearchService) stopDomainContainer(ctx context.Context, sid, domain string) {
	key := sid + "|" + strings.ToLower(domain)
	s.mu.Lock()
	ref, ok := s.containers[key]
	delete(s.containers, key)
	docker := s.docker
	s.mu.Unlock()
	if ok && docker != nil && ref.containerID != "" {
		_ = docker.StopRemoveContainer(ctx, ref.containerID)
	}
}

func (s *OpenSearchService) StopSession(sid string) {
	prefix := sid + "|"
	s.mu.Lock()
	for k := range s.docs {
		if strings.HasPrefix(k, prefix) {
			delete(s.docs, k)
		}
	}
	for k := range s.mappings {
		if strings.HasPrefix(k, prefix) {
			delete(s.mappings, k)
		}
	}
	var toStop []string
	for k, ref := range s.containers {
		if strings.HasPrefix(k, prefix) {
			if ref.containerID != "" {
				toStop = append(toStop, ref.containerID)
			}
			delete(s.containers, k)
		}
	}
	docker := s.docker
	s.mu.Unlock()
	if docker != nil {
		for _, cid := range toStop {
			_ = docker.StopRemoveContainer(context.Background(), cid)
		}
	}
}

func (s *OpenSearchService) deleteDomainDocs(sid, domain string) {
	prefix := sid + "|" + strings.ToLower(domain) + "|"
	s.mu.Lock()
	for k := range s.docs {
		if strings.HasPrefix(k, prefix) {
			delete(s.docs, k)
		}
	}
	for k := range s.mappings {
		if strings.HasPrefix(k, prefix) {
			delete(s.mappings, k)
		}
	}
	s.mu.Unlock()
}

func (s *OpenSearchService) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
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
	case "CreateDomain", "CreateElasticsearchDomain":
		var req struct {
			DomainName     string         `json:"DomainName"`
			EngineVersion  string         `json:"EngineVersion"`
			ClusterConfig  map[string]any `json:"ClusterConfig"`
			EBSOptions     map[string]any `json:"EBSOptions"`
			VPCOptions     map[string]any `json:"VPCOptions"`
			AccessPolicies string         `json:"AccessPolicies"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if strings.TrimSpace(req.DomainName) == "" {
			writeErr(w, http.StatusBadRequest, "ValidationException", "DomainName is required")
			return true
		}
		if req.EngineVersion == "" {
			req.EngineVersion = "OpenSearch_2.11"
		}
		dom := OSDomain{
			DomainId:       acct + "/" + req.DomainName,
			DomainName:     req.DomainName,
			ARN:            fmt.Sprintf("arn:aws:es:%s:%s:domain/%s", reg, acct, req.DomainName),
			Endpoint:       fmt.Sprintf("%s.opensearch.ingress.localhost", strings.ToLower(req.DomainName)),
			EngineVersion:  req.EngineVersion,
			ClusterConfig:  req.ClusterConfig,
			EBSOptions:     req.EBSOptions,
			VPCOptions:     req.VPCOptions,
			AccessPolicies: req.AccessPolicies,
			Created:        true,
			AccountID:      acct,
			Region:         reg,
		}
		s.maybeStartContainer(ctx, sid, acct, reg, &dom)
		_ = s.store.Put(ctx, sid, acct, reg, kindOSDomain, req.DomainName, dom)
		writeJSON(w, http.StatusOK, map[string]any{"DomainStatus": dom})
		return true

	case "DescribeDomain", "DescribeElasticsearchDomain":
		name := extractDomainName(r.URL.Path)
		var dom OSDomain
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindOSDomain, name, &dom); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Domain not found: "+name)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"DomainStatus": dom})
		return true

	case "DescribeDomains", "DescribeElasticsearchDomains":
		var req struct {
			DomainNames []string `json:"DomainNames"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		list := make([]OSDomain, 0, len(req.DomainNames))
		for _, name := range req.DomainNames {
			var dom OSDomain
			if ok, _ := s.store.Get(ctx, sid, acct, reg, kindOSDomain, name, &dom); ok {
				list = append(list, dom)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"DomainStatusList": list})
		return true

	case "ListDomainNames":
		list, _ := ListTyped[OSDomain](ctx, s.store, sid, acct, reg, kindOSDomain)
		names := make([]map[string]string, 0, len(list))
		for _, d := range list {
			names = append(names, map[string]string{"DomainName": d.DomainName})
		}
		writeJSON(w, http.StatusOK, map[string]any{"DomainNames": names})
		return true

	case "UpdateDomainConfig":
		name := strings.TrimSuffix(extractDomainName(r.URL.Path), "/config")
		var dom OSDomain
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindOSDomain, name, &dom); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Domain not found")
			return true
		}
		var req struct {
			ClusterConfig  map[string]any `json:"ClusterConfig"`
			EBSOptions     map[string]any `json:"EBSOptions"`
			AccessPolicies string         `json:"AccessPolicies"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.ClusterConfig != nil {
			dom.ClusterConfig = req.ClusterConfig
		}
		if req.EBSOptions != nil {
			dom.EBSOptions = req.EBSOptions
		}
		if req.AccessPolicies != "" {
			dom.AccessPolicies = req.AccessPolicies
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindOSDomain, name, dom)
		writeJSON(w, http.StatusOK, map[string]any{"DomainConfig": dom})
		return true

	case "DeleteDomain", "DeleteElasticsearchDomain":
		name := extractDomainName(r.URL.Path)
		var dom OSDomain
		_, _ = s.store.Get(ctx, sid, acct, reg, kindOSDomain, name, &dom)
		dom.Deleted = true
		_ = s.store.Delete(ctx, sid, acct, reg, kindOSDomain, name)
		s.stopDomainContainer(ctx, sid, name)
		s.deleteDomainDocs(sid, name)
		writeJSON(w, http.StatusOK, map[string]any{"DomainStatus": dom})
		return true
	}
	return false
}

func extractDomainName(p string) string {
	for _, marker := range []string{"/opensearch/domain/", "/es/domain/"} {
		if idx := strings.Index(p, marker); idx >= 0 {
			return strings.Trim(p[idx+len(marker):], "/")
		}
	}
	return strings.Trim(p, "/")
}

// ServeOpenSearch handles session-isolated HTTP index/doc/search/bulk/cat requests on *.opensearch.ingress.localhost.
func (s *OpenSearchService) ServeOpenSearch(w http.ResponseWriter, r *http.Request) {
	sid := s.currentSession()
	host := strings.ToLower(strings.Split(r.Host, ":")[0])
	domain := strings.TrimSuffix(host, ".opensearch.ingress.localhost")
	// Reverse-proxy to on-demand OpenSearch container when one is running for this domain.
	s.mu.RLock()
	ref, hasContainer := s.containers[sid+"|"+domain]
	s.mu.RUnlock()
	if hasContainer && ref.hostPort > 0 {
		if target, err := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", ref.hostPort)); err == nil {
			proxy := httputil.NewSingleHostReverseProxy(target)
			proxy.ServeHTTP(w, r)
			return
		}
	}
	domPrefix := sid + "|" + domain + "|"
	path := strings.Trim(r.URL.Path, "/")
	if path == "" {
		writeJSON(w, http.StatusOK, map[string]any{"name": domain, "cluster_name": domain, "version": map[string]string{"number": "2.11.0"}})
		return
	}
	if path == "_cluster/health" {
		s.mu.RLock()
		idxCount := 0
		for k := range s.docs {
			if strings.HasPrefix(k, domPrefix) {
				idxCount++
			}
		}
		s.mu.RUnlock()
		writeJSON(w, http.StatusOK, map[string]any{"cluster_name": domain, "status": "green", "number_of_nodes": 1, "active_primary_shards": idxCount})
		return
	}
	if path == "_cat/indices" {
		type idxRow struct {
			Health string `json:"health"`
			Status string `json:"status"`
			Index  string `json:"index"`
			Docs   int    `json:"docs.count"`
		}
		rows := make([]idxRow, 0)
		s.mu.RLock()
		for k, bucket := range s.docs {
			if strings.HasPrefix(k, domPrefix) {
				rows = append(rows, idxRow{Health: "green", Status: "open", Index: strings.TrimPrefix(k, domPrefix), Docs: len(bucket)})
			}
		}
		s.mu.RUnlock()
		if r.URL.Query().Get("format") == "json" || strings.Contains(r.Header.Get("Accept"), "application/json") {
			writeJSON(w, http.StatusOK, rows)
			return
		}
		var b strings.Builder
		for _, row := range rows {
			fmt.Fprintf(&b, "%s %s %s %d\n", row.Health, row.Status, row.Index, row.Docs)
		}
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(b.String()))
		return
	}

	parts := strings.Split(path, "/")
	index := parts[0]
	key := domPrefix + index

	// Create/Delete index directly
	if len(parts) == 1 && parts[0] != "_search" {
		switch r.Method {
		case http.MethodPut:
			s.mu.Lock()
			if s.docs[key] == nil {
				s.docs[key] = map[string]map[string]any{}
			}
			s.mu.Unlock()
			writeJSON(w, http.StatusOK, map[string]any{"acknowledged": true, "index": index})
			return
		case http.MethodDelete:
			s.mu.Lock()
			delete(s.docs, key)
			s.mu.Unlock()
			writeJSON(w, http.StatusOK, map[string]any{"acknowledged": true})
			return
		}
	}

	// /{index}/_mapping GET/PUT and /{index}/_settings GET
	if len(parts) == 2 && (parts[1] == "_mapping" || parts[1] == "_settings") {
		if parts[1] == "_settings" {
			writeJSON(w, http.StatusOK, map[string]any{index: map[string]any{"settings": map[string]any{"index": map[string]any{"number_of_shards": "1", "number_of_replicas": "0"}}}})
			return
		}
		if r.Method == http.MethodPut {
			raw, _ := io.ReadAll(io.LimitReader(r.Body, 2<<20))
			var mp map[string]any
			if json.Unmarshal(raw, &mp) == nil {
				s.mu.Lock()
				s.mappings[key] = mp
				s.mu.Unlock()
			}
			writeJSON(w, http.StatusOK, map[string]any{"acknowledged": true})
			return
		}
		s.mu.RLock()
		mp := s.mappings[key]
		s.mu.RUnlock()
		if mp == nil {
			mp = map[string]any{"properties": map[string]any{}}
		}
		writeJSON(w, http.StatusOK, map[string]any{index: map[string]any{"mappings": mp}})
		return
	}

	// /{index}/_count
	if len(parts) == 2 && parts[1] == "_count" {
		s.mu.RLock()
		cnt := len(s.docs[key])
		s.mu.RUnlock()
		writeJSON(w, http.StatusOK, map[string]any{"count": cnt})
		return
	}

	// /{index}/_doc/{id} PUT/POST/GET/DELETE
	if len(parts) >= 2 && parts[1] == "_doc" {
		docID := randHex(6)
		if len(parts) >= 3 && parts[2] != "" {
			docID = parts[2]
		}
		switch r.Method {
		case http.MethodPut, http.MethodPost:
			raw, _ := io.ReadAll(io.LimitReader(r.Body, 4<<20))
			var doc map[string]any
			if err := json.Unmarshal(raw, &doc); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
				return
			}
			s.mu.Lock()
			if s.docs[key] == nil {
				s.docs[key] = map[string]map[string]any{}
			}
			s.docs[key][docID] = doc
			s.mu.Unlock()
			writeJSON(w, http.StatusCreated, map[string]any{"_index": index, "_id": docID, "result": "created"})
		case http.MethodGet:
			s.mu.RLock()
			doc, ok := s.docs[key][docID]
			s.mu.RUnlock()
			if !ok {
				writeJSON(w, http.StatusNotFound, map[string]any{"_index": index, "_id": docID, "found": false})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"_index": index, "_id": docID, "found": true, "_source": doc})
		case http.MethodDelete:
			s.mu.Lock()
			delete(s.docs[key], docID)
			s.mu.Unlock()
			writeJSON(w, http.StatusOK, map[string]any{"_index": index, "_id": docID, "result": "deleted"})
		}
		return
	}

	// /{index}/_bulk POST
	if len(parts) == 2 && parts[1] == "_bulk" && r.Method == http.MethodPost {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 16<<20))
		lines := bytes.Split(raw, []byte("\n"))
		items := make([]map[string]any, 0)
		s.mu.Lock()
		if s.docs[key] == nil {
			s.docs[key] = map[string]map[string]any{}
		}
		for i := 0; i+1 < len(lines); i += 2 {
			if len(bytes.TrimSpace(lines[i])) == 0 {
				continue
			}
			var meta map[string]map[string]string
			var doc map[string]any
			if json.Unmarshal(lines[i], &meta) == nil && json.Unmarshal(lines[i+1], &doc) == nil {
				id := randHex(6)
				if idxMeta, ok := meta["index"]; ok && idxMeta["_id"] != "" {
					id = idxMeta["_id"]
				}
				s.docs[key][id] = doc
				items = append(items, map[string]any{"index": map[string]any{"_index": index, "_id": id, "status": 201}})
			}
		}
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"errors": false, "items": items})
		return
	}

	// /{index}/_search GET/POST
	if (len(parts) == 2 && parts[1] == "_search") || (len(parts) == 1 && parts[0] == "_search") {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		needle := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
		var queryObj map[string]any
		from := 0
		size := 100
		if v, err := strconv.Atoi(r.URL.Query().Get("from")); err == nil && v >= 0 {
			from = v
		}
		if v, err := strconv.Atoi(r.URL.Query().Get("size")); err == nil && v >= 0 {
			size = v
		}
		if len(raw) > 0 {
			var body struct {
				From  *int           `json:"from"`
				Size  *int           `json:"size"`
				Query map[string]any `json:"query"`
			}
			if json.Unmarshal(raw, &body) == nil {
				if body.From != nil && *body.From >= 0 {
					from = *body.From
				}
				if body.Size != nil && *body.Size >= 0 {
					size = *body.Size
				}
				queryObj = body.Query
			}
		}
		allHits := make([]map[string]any, 0)
		s.mu.RLock()
		for k, bucket := range s.docs {
			if parts[0] != "_search" && k != key {
				continue
			}
			if parts[0] == "_search" && !strings.HasPrefix(k, domPrefix) {
				continue
			}
			idxName := strings.TrimPrefix(k, domPrefix)
			for id, doc := range bucket {
				if needle != "" {
					b, _ := json.Marshal(doc)
					if !strings.Contains(strings.ToLower(string(b)), needle) {
						continue
					}
				} else if queryObj != nil && !osMatchQuery(doc, queryObj) {
					continue
				}
				allHits = append(allHits, map[string]any{"_index": idxName, "_id": id, "_score": 1.0, "_source": doc})
			}
		}
		s.mu.RUnlock()
		total := len(allHits)
		if from >= total {
			allHits = []map[string]any{}
		} else {
			end := from + size
			if end > total {
				end = total
			}
			allHits = allHits[from:end]
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"hits": map[string]any{
				"total": map[string]any{"value": total, "relation": "eq"},
				"hits":  allHits,
			},
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"acknowledged": true})
}

func osMatchQuery(doc map[string]any, q map[string]any) bool {
	if len(q) == 0 {
		return true
	}
	if _, ok := q["match_all"]; ok {
		return true
	}
	if qs, ok := q["query_string"].(map[string]any); ok {
		needle := strings.ToLower(fmt.Sprint(qs["query"]))
		b, _ := json.Marshal(doc)
		return strings.Contains(strings.ToLower(string(b)), needle)
	}
	if m, ok := q["match"].(map[string]any); ok {
		for field, val := range m {
			if dv, exists := doc[field]; !exists || !strings.Contains(strings.ToLower(fmt.Sprint(dv)), strings.ToLower(fmt.Sprint(val))) {
				return false
			}
		}
		return true
	}
	if t, ok := q["term"].(map[string]any); ok {
		for field, val := range t {
			dv, exists := doc[field]
			if !exists {
				return false
			}
			want := val
			if vm, isMap := val.(map[string]any); isMap && vm["value"] != nil {
				want = vm["value"]
			}
			if !strings.EqualFold(fmt.Sprint(dv), fmt.Sprint(want)) {
				return false
			}
		}
		return true
	}
	if rg, ok := q["range"].(map[string]any); ok {
		for field, condRaw := range rg {
			cond, ok := condRaw.(map[string]any)
			if !ok {
				continue
			}
			dv, exists := doc[field]
			if !exists {
				return false
			}
			num, ok := osToFloat(dv)
			if !ok {
				return false
			}
			if v, ok := osToFloat(cond["gt"]); ok && !(num > v) {
				return false
			}
			if v, ok := osToFloat(cond["gte"]); ok && !(num >= v) {
				return false
			}
			if v, ok := osToFloat(cond["lt"]); ok && !(num < v) {
				return false
			}
			if v, ok := osToFloat(cond["lte"]); ok && !(num <= v) {
				return false
			}
		}
		return true
	}
	if bq, ok := q["bool"].(map[string]any); ok {
		for _, k := range []string{"must", "filter"} {
			if arr, ok := bq[k].([]any); ok {
				for _, item := range arr {
					if sub, ok := item.(map[string]any); ok && !osMatchQuery(doc, sub) {
						return false
					}
				}
			}
		}
		if arr, ok := bq["must_not"].([]any); ok {
			for _, item := range arr {
				if sub, ok := item.(map[string]any); ok && osMatchQuery(doc, sub) {
					return false
				}
			}
		}
		if arr, ok := bq["should"].([]any); ok && len(arr) > 0 {
			minMatch := 1
			if msm, ok := bq["minimum_should_match"].(float64); ok && int(msm) > 0 {
				minMatch = int(msm)
			} else if _, hasMust := bq["must"]; hasMust {
				minMatch = 0
			} else if _, hasFilter := bq["filter"]; hasFilter {
				minMatch = 0
			}
			matched := 0
			for _, item := range arr {
				if sub, ok := item.(map[string]any); ok && osMatchQuery(doc, sub) {
					matched++
				}
			}
			if matched < minMatch {
				return false
			}
		}
		return true
	}
	return true
}

func osToFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case string:
		f, err := strconv.ParseFloat(n, 64)
		return f, err == nil
	default:
		return 0, false
	}
}
