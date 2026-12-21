package heavydata

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const kindOSDomain = "opensearch_domain"

type OSDomain struct {
	DomainId   string `json:"DomainId"`
	DomainName string `json:"DomainName"`
	ARN        string `json:"ARN"`
	Endpoint   string `json:"Endpoint"`
	Created    bool   `json:"Created"`
	Deleted    bool   `json:"Deleted"`
	Processing bool   `json:"Processing"`
	AccountID  string `json:"-"`
	Region     string `json:"-"`
}

// OpenSearchService implements OpenSearch control plane plus a pure-Go HTTP index/search/bulk engine.
type OpenSearchService struct {
	store *Store
	mu    sync.RWMutex
	docs  map[string]map[string]map[string]any // domain|index -> docID -> doc
}

func NewOpenSearchService(store *Store) *OpenSearchService {
	return &OpenSearchService{
		store: store,
		docs:  make(map[string]map[string]map[string]any),
	}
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
			DomainName string `json:"DomainName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if strings.TrimSpace(req.DomainName) == "" {
			writeErr(w, http.StatusBadRequest, "ValidationException", "DomainName is required")
			return true
		}
		dom := OSDomain{
			DomainId:   acct + "/" + req.DomainName,
			DomainName: req.DomainName,
			ARN:        fmt.Sprintf("arn:aws:es:%s:%s:domain/%s", reg, acct, req.DomainName),
			Endpoint:   fmt.Sprintf("%s.opensearch.ingress.localhost", strings.ToLower(req.DomainName)),
			Created:    true,
			AccountID:  acct,
			Region:     reg,
		}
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
		writeJSON(w, http.StatusOK, map[string]any{"DomainConfig": dom})
		return true

	case "DeleteDomain", "DeleteElasticsearchDomain":
		name := extractDomainName(r.URL.Path)
		var dom OSDomain
		_, _ = s.store.Get(ctx, sid, acct, reg, kindOSDomain, name, &dom)
		dom.Deleted = true
		_ = s.store.Delete(ctx, sid, acct, reg, kindOSDomain, name)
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

// ServeOpenSearch handles lightweight pure-Go index/doc/search/bulk HTTP requests on *.opensearch.ingress.localhost.
func (s *OpenSearchService) ServeOpenSearch(w http.ResponseWriter, r *http.Request) {
	host := strings.ToLower(strings.Split(r.Host, ":")[0])
	domain := strings.TrimSuffix(host, ".opensearch.ingress.localhost")
	path := strings.Trim(r.URL.Path, "/")
	if path == "" {
		writeJSON(w, http.StatusOK, map[string]any{"name": domain, "cluster_name": domain, "version": map[string]string{"number": "2.11.0"}})
		return
	}
	parts := strings.Split(path, "/")
	index := parts[0]
	key := domain + "|" + index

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
		if needle == "" && len(raw) > 0 {
			var q struct {
				Query struct {
					QueryString struct {
						Query string `json:"query"`
					} `json:"query_string"`
					Match map[string]any `json:"match"`
				} `json:"query"`
			}
			if json.Unmarshal(raw, &q) == nil {
				if q.Query.QueryString.Query != "" {
					needle = strings.ToLower(q.Query.QueryString.Query)
				} else {
					for _, v := range q.Query.Match {
						needle = strings.ToLower(fmt.Sprint(v))
						break
					}
				}
			}
		}
		hits := make([]map[string]any, 0)
		s.mu.RLock()
		for k, bucket := range s.docs {
			if parts[0] != "_search" && k != key {
				continue
			}
			if parts[0] == "_search" && !strings.HasPrefix(k, domain+"|") {
				continue
			}
			_, idxName, _ := strings.Cut(k, "|")
			for id, doc := range bucket {
				if needle != "" {
					b, _ := json.Marshal(doc)
					if !strings.Contains(strings.ToLower(string(b)), needle) {
						continue
					}
				}
				hits = append(hits, map[string]any{"_index": idxName, "_id": id, "_score": 1.0, "_source": doc})
			}
		}
		s.mu.RUnlock()
		writeJSON(w, http.StatusOK, map[string]any{
			"hits": map[string]any{
				"total": map[string]any{"value": len(hits), "relation": "eq"},
				"hits":  hits,
			},
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"acknowledged": true})
}
