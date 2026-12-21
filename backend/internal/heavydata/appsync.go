package heavydata

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindAppSyncAPI      = "appsync_api"
	kindAppSyncKey      = "appsync_key"
	kindAppSyncDS       = "appsync_ds"
	kindAppSyncResolver = "appsync_resolver"
)

type AppSyncAPI struct {
	ApiId              string            `json:"apiId"`
	Name               string            `json:"name"`
	Arn                string            `json:"arn"`
	AuthenticationType string            `json:"authenticationType"`
	Uris               map[string]string `json:"uris"`
	Schema             string            `json:"_schema,omitempty"`
	AccountID          string            `json:"_accountId,omitempty"`
	Region             string            `json:"_region,omitempty"`
}

type AppSyncKey struct {
	Id          string `json:"id"`
	ApiId       string `json:"_apiId,omitempty"`
	Description string `json:"description,omitempty"`
	Expires     int64  `json:"expires"`
}

type AppSyncDataSource struct {
	Name         string         `json:"name"`
	Type         string         `json:"type"` // AWS_LAMBDA, AMAZON_DYNAMODB, HTTP, NONE
	LambdaConfig map[string]any `json:"lambdaConfig,omitempty"`
	ApiId        string         `json:"_apiId,omitempty"`
}

type AppSyncResolver struct {
	TypeName       string `json:"typeName"`
	FieldName      string `json:"fieldName"`
	DataSourceName string `json:"dataSourceName"`
	ApiId          string `json:"_apiId,omitempty"`
}

type LambdaInvokerFunc func(ctx context.Context, sid, acct, reg, fnName string, payload []byte) ([]byte, error)

type AppSyncService struct {
	store       *Store
	mu          sync.RWMutex
	lambdaFn    LambdaInvokerFunc
	activeSess  func() string
}

func NewAppSyncService(store *Store) *AppSyncService {
	return &AppSyncService{store: store}
}

func (s *AppSyncService) SetLambdaInvoker(fn LambdaInvokerFunc) {
	s.mu.Lock()
	s.lambdaFn = fn
	s.mu.Unlock()
}

func (s *AppSyncService) SetActiveSessionFunc(fn func() string) {
	s.mu.Lock()
	s.activeSess = fn
	s.mu.Unlock()
}

func (s *AppSyncService) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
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
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	apiID := ""
	if len(parts) >= 3 && parts[0] == "v1" && parts[1] == "apis" {
		apiID = parts[2]
	}

	switch p.Operation {
	case "CreateGraphqlApi":
		var req struct {
			Name               string `json:"name"`
			AuthenticationType string `json:"authenticationType"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.AuthenticationType == "" {
			req.AuthenticationType = "API_KEY"
		}
		id := randHex(10)
		api := AppSyncAPI{
			ApiId:              id,
			Name:               req.Name,
			Arn:                fmt.Sprintf("arn:aws:appsync:%s:%s:apis/%s", reg, acct, id),
			AuthenticationType: req.AuthenticationType,
			Uris:               map[string]string{"GRAPHQL": fmt.Sprintf("http://%s.appsync.ingress.localhost/graphql", id)},
			AccountID:          acct,
			Region:             reg,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindAppSyncAPI, id, api)
		writeJSON(w, http.StatusOK, map[string]any{"graphqlApi": api})
		return true

	case "ListGraphqlApis":
		list, _ := ListTyped[AppSyncAPI](ctx, s.store, sid, acct, reg, kindAppSyncAPI)
		writeJSON(w, http.StatusOK, map[string]any{"graphqlApis": list})
		return true

	case "GetGraphqlApi":
		var api AppSyncAPI
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindAppSyncAPI, apiID, &api); !ok {
			writeErr(w, http.StatusNotFound, "NotFoundException", "GraphQL API not found")
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"graphqlApi": api})
		return true

	case "UpdateGraphqlApi":
		var req struct {
			Name               string `json:"name"`
			AuthenticationType string `json:"authenticationType"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var api AppSyncAPI
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindAppSyncAPI, apiID, &api); !ok {
			writeErr(w, http.StatusNotFound, "NotFoundException", "GraphQL API not found")
			return true
		}
		if req.Name != "" {
			api.Name = req.Name
		}
		if req.AuthenticationType != "" {
			api.AuthenticationType = req.AuthenticationType
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindAppSyncAPI, apiID, api)
		writeJSON(w, http.StatusOK, map[string]any{"graphqlApi": api})
		return true

	case "DeleteGraphqlApi":
		_ = s.store.Delete(ctx, sid, acct, reg, kindAppSyncAPI, apiID)
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "CreateApiKey":
		var req struct {
			Description string `json:"description"`
			Expires     int64  `json:"expires"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.Expires == 0 {
			req.Expires = time.Now().UTC().Add(30 * 24 * time.Hour).Unix()
		}
		k := AppSyncKey{Id: "da2-" + randHex(8), ApiId: apiID, Description: req.Description, Expires: req.Expires}
		_ = s.store.Put(ctx, sid, acct, reg, kindAppSyncKey, apiID+"|"+k.Id, k)
		writeJSON(w, http.StatusOK, map[string]any{"apiKey": k})
		return true

	case "ListApiKeys":
		all, _ := ListTyped[AppSyncKey](ctx, s.store, sid, acct, reg, kindAppSyncKey)
		out := make([]AppSyncKey, 0)
		for _, k := range all {
			if k.ApiId == apiID {
				out = append(out, k)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"apiKeys": out})
		return true

	case "DeleteApiKey":
		if len(parts) >= 5 {
			_ = s.store.Delete(ctx, sid, acct, reg, kindAppSyncKey, apiID+"|"+parts[4])
		}
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "StartSchemaCreation":
		var req struct {
			Definition string `json:"definition"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var api AppSyncAPI
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindAppSyncAPI, apiID, &api); ok {
			api.Schema = req.Definition
			_ = s.store.Put(ctx, sid, acct, reg, kindAppSyncAPI, apiID, api)
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "SUCCESS"})
		return true

	case "GetSchemaCreationStatus":
		writeJSON(w, http.StatusOK, map[string]any{"status": "SUCCESS"})
		return true

	case "CreateDataSource":
		var ds AppSyncDataSource
		_ = json.Unmarshal(p.RawBody, &ds)
		ds.ApiId = apiID
		_ = s.store.Put(ctx, sid, acct, reg, kindAppSyncDS, apiID+"|"+ds.Name, ds)
		writeJSON(w, http.StatusOK, map[string]any{"dataSource": ds})
		return true

	case "ListDataSources":
		all, _ := ListTyped[AppSyncDataSource](ctx, s.store, sid, acct, reg, kindAppSyncDS)
		out := make([]AppSyncDataSource, 0)
		for _, ds := range all {
			if ds.ApiId == apiID {
				out = append(out, ds)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"dataSources": out})
		return true

	case "CreateResolver":
		var res AppSyncResolver
		_ = json.Unmarshal(p.RawBody, &res)
		res.ApiId = apiID
		if len(parts) >= 6 && parts[3] == "types" {
			res.TypeName = parts[4]
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindAppSyncResolver, apiID+"|"+res.TypeName+"|"+res.FieldName, res)
		writeJSON(w, http.StatusOK, map[string]any{"resolver": res})
		return true

	case "ListResolvers":
		all, _ := ListTyped[AppSyncResolver](ctx, s.store, sid, acct, reg, kindAppSyncResolver)
		out := make([]AppSyncResolver, 0)
		for _, res := range all {
			if res.ApiId == apiID {
				out = append(out, res)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"resolvers": out})
		return true
	}
	return false
}

// ServeGraphQL executes live GraphQL requests against *.appsync.ingress.localhost/graphql.
func (s *AppSyncService) ServeGraphQL(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	host := strings.ToLower(strings.Split(r.Host, ":")[0])
	apiID := strings.TrimSuffix(host, ".appsync.ingress.localhost")
	sid := "default"
	s.mu.RLock()
	if s.activeSess != nil {
		if a := s.activeSess(); a != "" {
			sid = a
		}
	}
	inv := s.lambdaFn
	s.mu.RUnlock()

	// Lookup API across accounts/regions inside the active session.
	var api *AppSyncAPI
	apis, _ := ListTyped[AppSyncAPI](ctx, s.store, sid, "123456789012", "", kindAppSyncAPI)
	if len(apis) == 0 {
		// Try querying directly by session & id.
		rows, err := s.store.db.ReadDB().QueryContext(ctx, `SELECT data_json FROM dataplane_resources WHERE session_id=? AND kind=? AND id=? LIMIT 1`, sid, kindAppSyncAPI, apiID)
		if err == nil {
			defer rows.Close()
			if rows.Next() {
				var raw string
				if rows.Scan(&raw) == nil {
					var a AppSyncAPI
					if json.Unmarshal([]byte(raw), &a) == nil {
						api = &a
					}
				}
			}
		}
	} else {
		for i := range apis {
			if apis[i].ApiId == apiID {
				api = &apis[i]
				break
			}
		}
	}
	if api == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"errors": []map[string]string{{"message": "GraphQL API not found"}}})
		return
	}

	if api.AuthenticationType == "API_KEY" {
		reqKey := strings.TrimSpace(r.Header.Get("x-api-key"))
		if reqKey == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"errors": []map[string]string{{"message": "Unauthorized: missing x-api-key"}}})
			return
		}
		var k AppSyncKey
		if ok, _ := s.store.Get(ctx, sid, api.AccountID, api.Region, kindAppSyncKey, apiID+"|"+reqKey, &k); !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"errors": []map[string]string{{"message": "Unauthorized: invalid x-api-key"}}})
			return
		}
	}

	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	var gql struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	if err := json.Unmarshal(body, &gql); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"errors": []map[string]string{{"message": "invalid JSON body"}}})
		return
	}

	opType := "Query"
	qTrim := strings.TrimSpace(gql.Query)
	if strings.HasPrefix(strings.ToLower(qTrim), "mutation") {
		opType = "Mutation"
	}
	field := extractFirstGraphQLField(qTrim)
	var res AppSyncResolver
	if ok, _ := s.store.Get(ctx, sid, api.AccountID, api.Region, kindAppSyncResolver, apiID+"|"+opType+"|"+field, &res); !ok {
		writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{field: nil}})
		return
	}
	var ds AppSyncDataSource
	if ok, _ := s.store.Get(ctx, sid, api.AccountID, api.Region, kindAppSyncDS, apiID+"|"+res.DataSourceName, &ds); !ok {
		writeJSON(w, http.StatusOK, map[string]any{"errors": []map[string]string{{"message": "DataSource not found: " + res.DataSourceName}}})
		return
	}

	switch ds.Type {
	case "AWS_LAMBDA":
		if inv == nil {
			writeJSON(w, http.StatusOK, map[string]any{"errors": []map[string]string{{"message": "Lambda invoker unavailable"}}})
			return
		}
		fnARN, _ := ds.LambdaConfig["lambdaFunctionArn"].(string)
		fnName := fnARN
		if idx := strings.LastIndex(fnARN, ":"); idx >= 0 {
			fnName = fnARN[idx+1:]
		}
		payload, _ := json.Marshal(map[string]any{"info": map[string]string{"fieldName": field, "parentTypeName": opType}, "arguments": gql.Variables})
		out, err := inv(ctx, sid, api.AccountID, api.Region, fnName, payload)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"errors": []map[string]string{{"message": err.Error()}}})
			return
		}
		var parsed any
		if json.Unmarshal(out, &parsed) != nil {
			parsed = string(out)
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{field: parsed}})
	case "NONE":
		writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{field: gql.Variables}})
	default:
		writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{field: map[string]any{"dataSource": ds.Name}}})
	}
}

func extractFirstGraphQLField(q string) string {
	idx := strings.IndexByte(q, '{')
	if idx < 0 {
		return "result"
	}
	rest := strings.TrimSpace(q[idx+1:])
	var b strings.Builder
	for _, r := range rest {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else {
			break
		}
	}
	if b.Len() == 0 {
		return "result"
	}
	return b.String()
}
