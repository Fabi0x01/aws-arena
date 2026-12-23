package resgroups

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type Service struct {
	store *Store
	agg   *Aggregator
}

func NewService(d *db.Store, eval *iam.Evaluator) *Service {
	return &Service{
		store: NewStore(d),
		agg:   NewAggregator(d, eval),
	}
}

func (s *Service) Store() *Store           { return s.store }
func (s *Service) Aggregator() *Aggregator { return s.agg }

func (s *Service) SetGateway(gw http.Handler, seedCaller func(sid string) *sts.CallerIdentity) {
	if s.agg != nil {
		s.agg.SetGateway(gw, seedCaller)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any, ct string) {
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, pr *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || pr == nil {
		return false
	}
	switch pr.Service {
	case "tagging":
		return s.handleTagging(w, pr, caller)
	case "resource-groups":
		return s.handleResourceGroups(w, r, pr, caller)
	default:
		return false
	}
}

func (s *Service) handleTagging(w http.ResponseWriter, pr *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	const ct = "application/x-amz-json-1.1"
	ctx := context.Background()

	switch pr.Operation {
	case "GetResources":
		var req struct {
			TagFilters          []TagFilter `json:"TagFilters"`
			ResourceTypeFilters []string    `json:"ResourceTypeFilters"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		all, err := s.agg.ListAll(ctx, caller.SessionID, caller.AccountID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"__type": "InternalServiceException", "message": err.Error()}, ct)
			return true
		}
		matched := FilterResources(all, req.ResourceTypeFilters, req.TagFilters, true)
		if pr.Region != "" {
			regFiltered := make([]TaggedResource, 0, len(matched))
			for _, m := range matched {
				isGlobal := strings.HasPrefix(m.ResourceType, "iam:") || strings.HasPrefix(m.ResourceType, "organizations:") || m.Region == ""
				if m.Region == pr.Region || (isGlobal && pr.Region == "us-east-1") {
					regFiltered = append(regFiltered, m)
				}
			}
			matched = regFiltered
		}
		list := make([]map[string]any, 0, len(matched))
		for _, m := range matched {
			tags := make([]Tag, 0, len(m.Tags))
			keys := make([]string, 0, len(m.Tags))
			for k := range m.Tags {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				tags = append(tags, Tag{Key: k, Value: m.Tags[k]})
			}
			list = append(list, map[string]any{"ResourceARN": m.ARN, "Tags": tags})
		}
		writeJSON(w, http.StatusOK, map[string]any{"ResourceTagMappingList": list}, ct)
		return true

	case "TagResources":
		var req struct {
			ResourceARNList []string          `json:"ResourceARNList"`
			Tags            map[string]string `json:"Tags"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		failed := map[string]any{}
		for _, arn := range req.ResourceARNList {
			if err := s.agg.TagARN(ctx, caller.SessionID, caller.AccountID, arn, req.Tags); err != nil {
				code := "InternalServiceException"
				status := 500
				if strings.Contains(err.Error(), "cross-account") {
					code = "AccessDeniedException"
					status = 403
				}
				failed[arn] = map[string]any{"StatusCode": status, "ErrorCode": code, "ErrorMessage": err.Error()}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"FailedResourcesMap": failed}, ct)
		return true

	case "UntagResources":
		var req struct {
			ResourceARNList []string `json:"ResourceARNList"`
			TagKeys         []string `json:"TagKeys"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		failed := map[string]any{}
		for _, arn := range req.ResourceARNList {
			if err := s.agg.UntagARN(ctx, caller.SessionID, caller.AccountID, arn, req.TagKeys); err != nil {
				code := "InternalServiceException"
				status := 500
				if strings.Contains(err.Error(), "cross-account") {
					code = "AccessDeniedException"
					status = 403
				}
				failed[arn] = map[string]any{"StatusCode": status, "ErrorCode": code, "ErrorMessage": err.Error()}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"FailedResourcesMap": failed}, ct)
		return true

	case "GetTagKeys":
		all, _ := s.agg.ListAll(ctx, caller.SessionID, caller.AccountID)
		seen := map[string]bool{}
		keys := []string{}
		for _, r := range all {
			for k := range r.Tags {
				if !seen[k] {
					seen[k] = true
					keys = append(keys, k)
				}
			}
		}
		sort.Strings(keys)
		writeJSON(w, http.StatusOK, map[string]any{"TagKeys": keys}, ct)
		return true

	case "GetTagValues":
		var req struct {
			Key string `json:"Key"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		all, _ := s.agg.ListAll(ctx, caller.SessionID, caller.AccountID)
		seen := map[string]bool{}
		vals := []string{}
		for _, r := range all {
			if v, ok := r.Tags[req.Key]; ok && !seen[v] {
				seen[v] = true
				vals = append(vals, v)
			}
		}
		sort.Strings(vals)
		writeJSON(w, http.StatusOK, map[string]any{"TagValues": vals}, ct)
		return true

	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"__type": "UnsupportedOperation", "message": "unsupported tagging op: " + pr.Operation}, ct)
		return true
	}
}

func (s *Service) evalGroupQuery(ctx context.Context, sid, acct string, rq *ResourceQuery) []TaggedResource {
	if rq == nil || rq.Query == "" {
		return []TaggedResource{}
	}
	if strings.EqualFold(rq.Type, "CLOUDFORMATION_STACK_1_0") {
		var parsed struct {
			StackIdentifier     string   `json:"StackIdentifier"`
			ResourceTypeFilters []string `json:"ResourceTypeFilters"`
		}
		if json.Unmarshal([]byte(rq.Query), &parsed) != nil || strings.TrimSpace(parsed.StackIdentifier) == "" {
			return []TaggedResource{}
		}
		var stackID string
		_ = s.store.db.ReadDB().QueryRowContext(ctx,
			`SELECT stack_id FROM cfn_stacks WHERE session_id=? AND account_id=? AND (stack_id=? OR stack_name=?) AND status != 'DELETE_COMPLETE' LIMIT 1`,
			sid, acct, parsed.StackIdentifier, parsed.StackIdentifier,
		).Scan(&stackID)
		if stackID == "" {
			return []TaggedResource{}
		}
		rows, err := s.store.db.ReadDB().QueryContext(ctx,
			`SELECT physical_id, resource_type FROM cfn_stack_resources WHERE session_id=? AND stack_id=? AND status != 'DELETE_COMPLETE'`,
			sid, stackID,
		)
		if err != nil {
			return []TaggedResource{}
		}
		defer rows.Close()
		out := make([]TaggedResource, 0)
		for rows.Next() {
			var physID, resType string
			if rows.Scan(&physID, &resType) == nil && physID != "" {
				out = append(out, TaggedResource{
					ARN:          physID,
					ResourceType: resType,
					AccountID:    acct,
				})
			}
		}
		return out
	}
	var parsed struct {
		ResourceTypeFilters []string    `json:"ResourceTypeFilters"`
		TagFilters          []TagFilter `json:"TagFilters"`
	}
	if json.Unmarshal([]byte(rq.Query), &parsed) != nil {
		return []TaggedResource{}
	}
	all, _ := s.agg.ListAll(ctx, sid, acct)
	return FilterResources(all, parsed.ResourceTypeFilters, parsed.TagFilters, len(parsed.TagFilters) > 0)
}

func (s *Service) handleResourceGroups(w http.ResponseWriter, r *http.Request, pr *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	const ct = "application/json"
	ctx := context.Background()
	path := r.URL.Path
	if idx := strings.Index(path, "?"); idx >= 0 {
		path = path[:idx]
	}

	switch {
	case r.Method == http.MethodPost && path == "/groups":
		var req struct {
			Name          string            `json:"Name"`
			Description   string            `json:"Description"`
			ResourceQuery *ResourceQuery    `json:"ResourceQuery"`
			Tags          map[string]string `json:"Tags"`
		}
		if err := json.Unmarshal(pr.RawBody, &req); err != nil || req.Name == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"Message": "Name is required"}, ct)
			return true
		}
		reg := pr.Region
		if reg == "" {
			reg = "us-east-1"
		}
		g := Group{
			GroupArn:      fmt.Sprintf("arn:aws:resource-groups:%s:%s:group/%s", reg, caller.AccountID, req.Name),
			Name:          req.Name,
			Description:   req.Description,
			ResourceQuery: req.ResourceQuery,
			Tags:          req.Tags,
		}
		if g.Tags == nil {
			g.Tags = map[string]string{}
		}
		if err := s.store.PutGroup(ctx, caller.SessionID, caller.AccountID, reg, g); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"Message": err.Error()}, ct)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"Group":         map[string]any{"GroupArn": g.GroupArn, "Name": g.Name, "Description": g.Description},
			"ResourceQuery": g.ResourceQuery,
			"Tags":          g.Tags,
		}, ct)
		return true

	case r.Method == http.MethodPost && path == "/get-group":
		var req struct {
			Group     string `json:"Group"`
			GroupName string `json:"GroupName"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		key := req.Group
		if key == "" {
			key = req.GroupName
		}
		g, _ := s.store.GetGroup(ctx, caller.SessionID, caller.AccountID, key)
		if g == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"Message": "Group not found: " + key}, ct)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"Group": map[string]any{"GroupArn": g.GroupArn, "Name": g.Name, "Description": g.Description}}, ct)
		return true

	case r.Method == http.MethodPost && path == "/groups-list":
		list, _ := s.store.ListGroups(ctx, caller.SessionID, caller.AccountID)
		ids := make([]map[string]any, 0, len(list))
		groups := make([]map[string]any, 0, len(list))
		for _, g := range list {
			ids = append(ids, map[string]any{"GroupName": g.Name, "GroupArn": g.GroupArn})
			groups = append(groups, map[string]any{"GroupArn": g.GroupArn, "Name": g.Name, "Description": g.Description})
		}
		writeJSON(w, http.StatusOK, map[string]any{"GroupIdentifiers": ids, "Groups": groups}, ct)
		return true

	case r.Method == http.MethodPost && path == "/get-group-query":
		var req struct {
			Group     string `json:"Group"`
			GroupName string `json:"GroupName"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		key := req.Group
		if key == "" {
			key = req.GroupName
		}
		g, _ := s.store.GetGroup(ctx, caller.SessionID, caller.AccountID, key)
		if g == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"Message": "Group not found: " + key}, ct)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"GroupQuery": map[string]any{"GroupName": g.Name, "ResourceQuery": g.ResourceQuery}}, ct)
		return true

	case r.Method == http.MethodPost && path == "/update-group-query":
		var req struct {
			Group         string         `json:"Group"`
			GroupName     string         `json:"GroupName"`
			ResourceQuery *ResourceQuery `json:"ResourceQuery"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		key := req.Group
		if key == "" {
			key = req.GroupName
		}
		g, _ := s.store.GetGroup(ctx, caller.SessionID, caller.AccountID, key)
		if g == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"Message": "Group not found: " + key}, ct)
			return true
		}
		g.ResourceQuery = req.ResourceQuery
		_ = s.store.PutGroup(ctx, caller.SessionID, caller.AccountID, pr.Region, *g)
		writeJSON(w, http.StatusOK, map[string]any{"GroupQuery": map[string]any{"GroupName": g.Name, "ResourceQuery": g.ResourceQuery}}, ct)
		return true

	case r.Method == http.MethodPost && path == "/update-group":
		var req struct {
			Group       string `json:"Group"`
			GroupName   string `json:"GroupName"`
			Description string `json:"Description"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		key := req.Group
		if key == "" {
			key = req.GroupName
		}
		g, _ := s.store.GetGroup(ctx, caller.SessionID, caller.AccountID, key)
		if g == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"Message": "Group not found: " + key}, ct)
			return true
		}
		g.Description = req.Description
		_ = s.store.PutGroup(ctx, caller.SessionID, caller.AccountID, pr.Region, *g)
		writeJSON(w, http.StatusOK, map[string]any{"Group": map[string]any{"GroupArn": g.GroupArn, "Name": g.Name, "Description": g.Description}}, ct)
		return true

	case r.Method == http.MethodPost && path == "/delete-group":
		var req struct {
			Group     string `json:"Group"`
			GroupName string `json:"GroupName"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		key := req.Group
		if key == "" {
			key = req.GroupName
		}
		g, _ := s.store.GetGroup(ctx, caller.SessionID, caller.AccountID, key)
		_ = s.store.DeleteGroup(ctx, caller.SessionID, caller.AccountID, key)
		out := map[string]any{}
		if g != nil {
			out["Group"] = map[string]any{"GroupArn": g.GroupArn, "Name": g.Name, "Description": g.Description}
		}
		writeJSON(w, http.StatusOK, out, ct)
		return true

	case r.Method == http.MethodPost && path == "/list-group-resources":
		var req struct {
			Group     string `json:"Group"`
			GroupName string `json:"GroupName"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		key := req.Group
		if key == "" {
			key = req.GroupName
		}
		g, _ := s.store.GetGroup(ctx, caller.SessionID, caller.AccountID, key)
		if g == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"Message": "Group not found: " + key}, ct)
			return true
		}
		matched := s.evalGroupQuery(ctx, caller.SessionID, caller.AccountID, g.ResourceQuery)
		seen := map[string]bool{}
		resources := make([]map[string]any, 0, len(matched)+len(g.ExplicitARNs))
		ids := make([]map[string]any, 0, len(matched)+len(g.ExplicitARNs))
		for _, m := range matched {
			if seen[m.ARN] {
				continue
			}
			seen[m.ARN] = true
			rt := m.ResourceType
			if !strings.HasPrefix(rt, "AWS::") {
				rt = "AWS::" + strings.ReplaceAll(strings.ToUpper(rt), ":", "::")
			}
			id := map[string]any{"ResourceArn": m.ARN, "ResourceType": rt}
			ids = append(ids, id)
			resources = append(resources, map[string]any{"Identifier": id})
		}
		for _, arn := range g.ExplicitARNs {
			if seen[arn] {
				continue
			}
			seen[arn] = true
			id := map[string]any{"ResourceArn": arn, "ResourceType": "AWS::Resource"}
			ids = append(ids, id)
			resources = append(resources, map[string]any{"Identifier": id})
		}
		writeJSON(w, http.StatusOK, map[string]any{"Resources": resources, "ResourceIdentifiers": ids}, ct)
		return true

	case r.Method == http.MethodPost && path == "/group-resources":
		var req struct {
			Group        string   `json:"Group"`
			ResourceArns []string `json:"ResourceArns"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		g, _ := s.store.GetGroup(ctx, caller.SessionID, caller.AccountID, req.Group)
		if g == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"Message": "Group not found: " + req.Group}, ct)
			return true
		}
		seen := map[string]bool{}
		for _, existing := range g.ExplicitARNs {
			seen[existing] = true
		}
		succeeded := make([]string, 0, len(req.ResourceArns))
		for _, arn := range req.ResourceArns {
			arn = strings.TrimSpace(arn)
			if arn == "" {
				continue
			}
			if !seen[arn] {
				seen[arn] = true
				g.ExplicitARNs = append(g.ExplicitARNs, arn)
			}
			succeeded = append(succeeded, arn)
		}
		_ = s.store.PutGroup(ctx, caller.SessionID, caller.AccountID, pr.Region, *g)
		writeJSON(w, http.StatusOK, map[string]any{"Succeeded": succeeded, "Failed": []any{}}, ct)
		return true

	case r.Method == http.MethodPost && path == "/ungroup-resources":
		var req struct {
			Group        string   `json:"Group"`
			ResourceArns []string `json:"ResourceArns"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		g, _ := s.store.GetGroup(ctx, caller.SessionID, caller.AccountID, req.Group)
		if g == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"Message": "Group not found: " + req.Group}, ct)
			return true
		}
		drop := map[string]bool{}
		for _, arn := range req.ResourceArns {
			drop[strings.TrimSpace(arn)] = true
		}
		kept := make([]string, 0, len(g.ExplicitARNs))
		for _, existing := range g.ExplicitARNs {
			if !drop[existing] {
				kept = append(kept, existing)
			}
		}
		g.ExplicitARNs = kept
		_ = s.store.PutGroup(ctx, caller.SessionID, caller.AccountID, pr.Region, *g)
		writeJSON(w, http.StatusOK, map[string]any{"Succeeded": req.ResourceArns, "Failed": []any{}}, ct)
		return true

	case r.Method == http.MethodPost && path == "/put-group-configuration":
		var req struct {
			Group         string           `json:"Group"`
			Configuration []map[string]any `json:"Configuration"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		g, _ := s.store.GetGroup(ctx, caller.SessionID, caller.AccountID, req.Group)
		if g == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"Message": "Group not found: " + req.Group}, ct)
			return true
		}
		g.Configuration = req.Configuration
		_ = s.store.PutGroup(ctx, caller.SessionID, caller.AccountID, pr.Region, *g)
		writeJSON(w, http.StatusOK, map[string]any{}, ct)
		return true

	case r.Method == http.MethodPost && path == "/get-group-configuration":
		var req struct {
			Group string `json:"Group"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		g, _ := s.store.GetGroup(ctx, caller.SessionID, caller.AccountID, req.Group)
		if g == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"Message": "Group not found: " + req.Group}, ct)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"GroupConfiguration": map[string]any{"Configuration": g.Configuration}}, ct)
		return true

	case r.Method == http.MethodPost && path == "/resources/search":
		var req struct {
			ResourceQuery *ResourceQuery `json:"ResourceQuery"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		matched := s.evalGroupQuery(ctx, caller.SessionID, caller.AccountID, req.ResourceQuery)
		ids := make([]map[string]any, 0, len(matched))
		for _, m := range matched {
			ids = append(ids, map[string]any{"ResourceArn": m.ARN, "ResourceType": m.ResourceType})
		}
		writeJSON(w, http.StatusOK, map[string]any{"ResourceIdentifiers": ids}, ct)
		return true

	case strings.HasPrefix(path, "/resources/") && strings.HasSuffix(path, "/tags"):
		rawARN := strings.TrimSuffix(strings.TrimPrefix(path, "/resources/"), "/tags")
		arn, _ := url.PathUnescape(rawARN)
		switch r.Method {
		case http.MethodGet:
			if g, _ := s.store.GetGroup(ctx, caller.SessionID, caller.AccountID, arn); g != nil {
				writeJSON(w, http.StatusOK, map[string]any{"Arn": arn, "Tags": g.Tags}, ct)
				return true
			}
			all, _ := s.agg.ListAll(ctx, caller.SessionID, caller.AccountID)
			for _, it := range all {
				if it.ARN == arn {
					writeJSON(w, http.StatusOK, map[string]any{"Arn": arn, "Tags": it.Tags}, ct)
					return true
				}
			}
			writeJSON(w, http.StatusOK, map[string]any{"Arn": arn, "Tags": map[string]string{}}, ct)
			return true
		case http.MethodPut:
			var req struct {
				Tags map[string]string `json:"Tags"`
			}
			_ = json.Unmarshal(pr.RawBody, &req)
			if g, _ := s.store.GetGroup(ctx, caller.SessionID, caller.AccountID, arn); g != nil {
				for k, v := range req.Tags {
					g.Tags[k] = v
				}
				_ = s.store.PutGroup(ctx, caller.SessionID, caller.AccountID, pr.Region, *g)
				writeJSON(w, http.StatusOK, map[string]any{"Arn": arn, "Tags": g.Tags}, ct)
				return true
			}
			if err := s.agg.TagARN(ctx, caller.SessionID, caller.AccountID, arn, req.Tags); err != nil {
				code := http.StatusInternalServerError
				if strings.Contains(err.Error(), "cross-account") {
					code = http.StatusForbidden
				}
				writeJSON(w, code, map[string]string{"Message": err.Error()}, ct)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"Arn": arn, "Tags": req.Tags}, ct)
			return true
		case http.MethodPatch:
			var req struct {
				Keys []string `json:"Keys"`
			}
			_ = json.Unmarshal(pr.RawBody, &req)
			if g, _ := s.store.GetGroup(ctx, caller.SessionID, caller.AccountID, arn); g != nil {
				for _, k := range req.Keys {
					delete(g.Tags, k)
				}
				_ = s.store.PutGroup(ctx, caller.SessionID, caller.AccountID, pr.Region, *g)
				writeJSON(w, http.StatusOK, map[string]any{"Arn": arn, "Keys": req.Keys}, ct)
				return true
			}
			if err := s.agg.UntagARN(ctx, caller.SessionID, caller.AccountID, arn, req.Keys); err != nil {
				code := http.StatusInternalServerError
				if strings.Contains(err.Error(), "cross-account") {
					code = http.StatusForbidden
				}
				writeJSON(w, code, map[string]string{"Message": err.Error()}, ct)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"Arn": arn, "Keys": req.Keys}, ct)
			return true
		}
	}

	writeJSON(w, http.StatusBadRequest, map[string]string{"Message": "unsupported resource-groups route: " + r.Method + " " + path}, ct)
	return true
}
