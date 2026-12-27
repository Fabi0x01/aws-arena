package heavydata

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/dop251/goja"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"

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
	Name           string         `json:"name"`
	Type           string         `json:"type"` // AWS_LAMBDA, AMAZON_DYNAMODB, HTTP, NONE
	LambdaConfig   map[string]any `json:"lambdaConfig,omitempty"`
	DynamodbConfig map[string]any `json:"dynamodbConfig,omitempty"`
	HttpConfig     map[string]any `json:"httpConfig,omitempty"`
	ApiId          string         `json:"_apiId,omitempty"`
}

type AppSyncResolver struct {
	TypeName       string         `json:"typeName"`
	FieldName      string         `json:"fieldName"`
	DataSourceName string         `json:"dataSourceName"`
	Runtime        map[string]any `json:"runtime,omitempty"`
	Code           string         `json:"code,omitempty"`
	ApiId          string         `json:"_apiId,omitempty"`
}

type wsSubscription struct {
	id        string
	fieldName string
	send      chan []byte
}

type LambdaInvokerFunc func(ctx context.Context, sid, acct, reg, fnName string, payload []byte) ([]byte, error)

type GatewayCallerFunc func(sid string) *sts.CallerIdentity

type AppSyncService struct {
	store      *Store
	mu         sync.RWMutex
	lambdaFn   LambdaInvokerFunc
	activeSess func() string
	gw         http.Handler
	seedCaller GatewayCallerFunc
	subsMu     sync.RWMutex
	subs       map[string]map[*wsSubscription]struct{} // apiId|fieldName -> subscribers
}

func NewAppSyncService(store *Store) *AppSyncService {
	return &AppSyncService{
		store: store,
		subs:  make(map[string]map[*wsSubscription]struct{}),
	}
}

func (s *AppSyncService) SetLambdaInvoker(fn LambdaInvokerFunc) {
	s.mu.Lock()
	s.lambdaFn = fn
	s.mu.Unlock()
}

func (s *AppSyncService) SetGateway(gw http.Handler, seedCaller GatewayCallerFunc) {
	s.mu.Lock()
	s.gw = gw
	s.seedCaller = seedCaller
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

	case "GetIntrospectionSchema":
		var api AppSyncAPI
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindAppSyncAPI, apiID, &api); !ok {
			writeErr(w, http.StatusNotFound, "NotFoundException", "GraphQL API not found")
			return true
		}
		sdl := api.Schema
		if raw, err := base64.StdEncoding.DecodeString(sdl); err == nil && len(raw) > 0 {
			sdl = string(raw)
		}
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(sdl))
		return true

	case "CreateDataSource":
		var ds AppSyncDataSource
		_ = json.Unmarshal(p.RawBody, &ds)
		ds.ApiId = apiID
		_ = s.store.Put(ctx, sid, acct, reg, kindAppSyncDS, apiID+"|"+ds.Name, ds)
		writeJSON(w, http.StatusOK, map[string]any{"dataSource": ds})
		return true

	case "GetDataSource":
		if len(parts) < 5 {
			writeErr(w, http.StatusNotFound, "NotFoundException", "DataSource name missing")
			return true
		}
		var ds AppSyncDataSource
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindAppSyncDS, apiID+"|"+parts[4], &ds); !ok {
			writeErr(w, http.StatusNotFound, "NotFoundException", "DataSource not found")
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"dataSource": ds})
		return true

	case "UpdateDataSource":
		var ds AppSyncDataSource
		_ = json.Unmarshal(p.RawBody, &ds)
		if len(parts) >= 5 && ds.Name == "" {
			ds.Name = parts[4]
		}
		ds.ApiId = apiID
		_ = s.store.Put(ctx, sid, acct, reg, kindAppSyncDS, apiID+"|"+ds.Name, ds)
		writeJSON(w, http.StatusOK, map[string]any{"dataSource": ds})
		return true

	case "DeleteDataSource":
		if len(parts) >= 5 {
			_ = s.store.Delete(ctx, sid, acct, reg, kindAppSyncDS, apiID+"|"+parts[4])
		}
		writeJSON(w, http.StatusOK, map[string]any{})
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

	case "CreateResolver", "UpdateResolver":
		var res AppSyncResolver
		_ = json.Unmarshal(p.RawBody, &res)
		res.ApiId = apiID
		if len(parts) >= 5 && parts[3] == "types" {
			res.TypeName = parts[4]
		}
		if len(parts) >= 7 && parts[5] == "resolvers" && res.FieldName == "" {
			res.FieldName = parts[6]
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindAppSyncResolver, apiID+"|"+res.TypeName+"|"+res.FieldName, res)
		writeJSON(w, http.StatusOK, map[string]any{"resolver": res})
		return true

	case "GetResolver":
		if len(parts) < 7 {
			writeErr(w, http.StatusNotFound, "NotFoundException", "Resolver not found")
			return true
		}
		var res AppSyncResolver
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindAppSyncResolver, apiID+"|"+parts[4]+"|"+parts[6], &res); !ok {
			writeErr(w, http.StatusNotFound, "NotFoundException", "Resolver not found")
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"resolver": res})
		return true

	case "DeleteResolver":
		if len(parts) >= 7 {
			_ = s.store.Delete(ctx, sid, acct, reg, kindAppSyncResolver, apiID+"|"+parts[4]+"|"+parts[6])
		}
		writeJSON(w, http.StatusOK, map[string]any{})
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

// ServeGraphQL executes live GraphQL requests (and WebSocket subscriptions) against *.appsync.ingress.localhost/graphql.
func (s *AppSyncService) ServeGraphQL(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	host := strings.ToLower(strings.Split(r.Host, ":")[0])
	apiID := strings.TrimSuffix(host, ".appsync.ingress.localhost")
	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		s.serveSubscriptionWS(w, r, apiID)
		return
	}
	sid := "default"
	s.mu.RLock()
	if s.activeSess != nil {
		if a := s.activeSess(); a != "" {
			sid = a
		}
	}
	inv := s.lambdaFn
	s.mu.RUnlock()

	// Lookup API across any account/region inside the active session (no hardcoded account ID).
	var api *AppSyncAPI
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
	if api == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"errors": []map[string]string{{"message": "GraphQL API not found"}}})
		return
	}

	switch api.AuthenticationType {
	case "API_KEY":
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
	case "AWS_IAM":
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256") {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"errors": []map[string]string{{"message": "Unauthorized: missing SigV4 Authorization header"}}})
			return
		}
	case "AMAZON_COGNITO_USER_POOLS":
		tok := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(r.Header.Get("Authorization")), "Bearer "), "bearer ")
		seg := strings.Split(tok, ".")
		if len(seg) < 2 {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"errors": []map[string]string{{"message": "Unauthorized: invalid Cognito JWT"}}})
			return
		}
		payloadBytes, err := base64.RawURLEncoding.DecodeString(seg[1])
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"errors": []map[string]string{{"message": "Unauthorized: malformed JWT payload"}}})
			return
		}
		var claims map[string]any
		if json.Unmarshal(payloadBytes, &claims) != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"errors": []map[string]string{{"message": "Unauthorized: invalid JWT JSON"}}})
			return
		}
		if exp, ok := claims["exp"].(float64); ok && int64(exp) <= time.Now().Unix() {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"errors": []map[string]string{{"message": "Unauthorized: JWT expired"}}})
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
	field, alias, inlineArgs, parseErr := parseGraphQLOperation(strings.TrimSpace(gql.Query), gql.Variables)
	if parseErr != nil {
		writeJSON(w, http.StatusOK, map[string]any{"errors": []map[string]string{{"message": parseErr.Error()}}})
		return
	}
	if opTypeRaw := detectGraphQLOpType(strings.TrimSpace(gql.Query)); opTypeRaw != "" {
		opType = opTypeRaw
	}
	args := map[string]any{}
	for k, v := range gql.Variables {
		args[k] = v
	}
	for k, v := range inlineArgs {
		args[k] = v
	}
	respKey := field
	if alias != "" {
		respKey = alias
	}
	if field == "__typename" {
		writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{respKey: opType}})
		return
	}
	if field == "__schema" || field == "__type" {
		writeJSON(w, http.StatusOK, map[string]any{"data": buildIntrospection(api.Schema, field, args)})
		return
	}
	var res AppSyncResolver
	if ok, _ := s.store.Get(ctx, sid, api.AccountID, api.Region, kindAppSyncResolver, apiID+"|"+opType+"|"+field, &res); !ok {
		writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{respKey: nil}})
		return
	}
	var ds AppSyncDataSource
	if ok, _ := s.store.Get(ctx, sid, api.AccountID, api.Region, kindAppSyncDS, apiID+"|"+res.DataSourceName, &ds); !ok {
		writeJSON(w, http.StatusOK, map[string]any{"errors": []map[string]string{{"message": "DataSource not found: " + res.DataSourceName}}})
		return
	}

	// Optional APPSYNC_JS request(ctx) execution via sandboxed goja VM.
	jsCtx := map[string]any{
		"arguments": args,
		"identity":  map[string]any{"sourceIp": r.RemoteAddr},
		"info":      map[string]string{"fieldName": field, "parentTypeName": opType},
	}
	if isAppSyncJS(res) {
		if reqOut, jerr := runAppSyncJSFunc(res.Code, "request", jsCtx); jerr != nil {
			writeJSON(w, http.StatusOK, map[string]any{"errors": []map[string]string{{"message": "APPSYNC_JS request error: " + jerr.Error()}}})
			return
		} else if rm, ok := reqOut.(map[string]any); ok {
			if nextArgs, ok := rm["payload"].(map[string]any); ok {
				args = nextArgs
			}
		}
	}

	finishResult := func(val any) {
		if isAppSyncJS(res) {
			jsCtx["result"] = val
			if respOut, jerr := runAppSyncJSFunc(res.Code, "response", jsCtx); jerr != nil {
				writeJSON(w, http.StatusOK, map[string]any{"errors": []map[string]string{{"message": "APPSYNC_JS response error: " + jerr.Error()}}})
				return
			} else {
				val = respOut
			}
		}
		if opType == "Mutation" {
			s.publishSubscription(apiID, field, val)
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{respKey: val}})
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
		payload, _ := json.Marshal(map[string]any{"info": map[string]string{"fieldName": field, "parentTypeName": opType}, "arguments": args})
		out, err := inv(ctx, sid, api.AccountID, api.Region, fnName, payload)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"errors": []map[string]string{{"message": err.Error()}}})
			return
		}
		var parsed any
		if json.Unmarshal(out, &parsed) != nil {
			parsed = string(out)
		}
		finishResult(parsed)
	case "AMAZON_DYNAMODB":
		s.mu.RLock()
		gw, sc := s.gw, s.seedCaller
		s.mu.RUnlock()
		tbl, _ := ds.DynamodbConfig["tableName"].(string)
		if gw == nil || sc == nil || tbl == "" {
			writeJSON(w, http.StatusOK, map[string]any{"errors": []map[string]string{{"message": "DynamoDB datasource not configured"}}})
			return
		}
		caller := sc(sid)
		if caller == nil {
			writeJSON(w, http.StatusOK, map[string]any{"errors": []map[string]string{{"message": "No session caller"}}})
			return
		}
		target := "DynamoDB_20120810.Scan"
		ddbReq := map[string]any{"TableName": tbl}
		if opType == "Mutation" && len(args) > 0 {
			if strings.HasPrefix(strings.ToLower(field), "delete") {
				target = "DynamoDB_20120810.DeleteItem"
				ddbReq["Key"] = toDDBAttrMap(args)
			} else {
				target = "DynamoDB_20120810.PutItem"
				ddbReq["Item"] = toDDBAttrMap(args)
			}
		} else if len(args) > 0 && strings.HasPrefix(strings.ToLower(field), "get") {
			target = "DynamoDB_20120810.GetItem"
			ddbReq["Key"] = toDDBAttrMap(args)
		}
		rawReq, _ := json.Marshal(ddbReq)
		req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(rawReq))
		req = req.WithContext(ctx)
		req.Header.Set("Content-Type", "application/x-amz-json-1.0")
		req.Header.Set("X-Amz-Target", target)
		gateway.SignRequestV4(req, rawReq, caller.AccessKeyID, caller.SecretAccessKey, api.Region, "dynamodb", time.Now().UTC())
		rr := httptest.NewRecorder()
		gw.ServeHTTP(rr, req)
		var out any
		if json.Unmarshal(rr.Body.Bytes(), &out) != nil {
			out = rr.Body.String()
		}
		finishResult(out)
	case "HTTP":
		ep, _ := ds.HttpConfig["endpoint"].(string)
		if ep == "" {
			writeJSON(w, http.StatusOK, map[string]any{"errors": []map[string]string{{"message": "HTTP datasource missing endpoint"}}})
			return
		}
		if err := validateAppSyncHTTPEndpoint(ep); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"errors": []map[string]string{{"message": "HTTP datasource blocked: " + err.Error()}}})
			return
		}
		reqBody, _ := json.Marshal(map[string]any{"fieldName": field, "operation": opType, "arguments": args})
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, ep, bytes.NewReader(reqBody))
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"errors": []map[string]string{{"message": err.Error()}}})
			return
		}
		httpReq.Header.Set("Content-Type", "application/json")
		client := &http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 3 {
					return fmt.Errorf("too many redirects")
				}
				return validateAppSyncHTTPEndpoint(req.URL.String())
			},
		}
		resp, err := client.Do(httpReq)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"errors": []map[string]string{{"message": err.Error()}}})
			return
		}
		defer resp.Body.Close()
		rawResp, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		var parsed any
		if json.Unmarshal(rawResp, &parsed) != nil {
			parsed = string(rawResp)
		}
		finishResult(parsed)
	case "NONE":
		finishResult(args)
	default:
		finishResult(map[string]any{"dataSource": ds.Name, "arguments": args})
	}
}

var arenaReservedPorts = map[string]bool{
	"8080": true,
	"8443": true,
	"4566": true,
	"4567": true,
	"4568": true,
	"4569": true,
	"5000": true,
	"1025": true,
	"1883": true,
}

func isBlockedMetadataIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	if addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return true
	}
	for _, cidr := range []string{"169.254.0.0/16", "100.100.100.200/32", "fe80::/10", "fd00:ec2::254/128"} {
		if p, err := netip.ParsePrefix(cidr); err == nil && p.Contains(addr) {
			return true
		}
	}
	return false
}

func isPrivateIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	return addr.IsPrivate()
}

func validateAppSyncHTTPEndpoint(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("invalid endpoint URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("only http/https schemes allowed")
	}
	if u.User != nil {
		return fmt.Errorf("credentials in endpoint URL are not allowed")
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	if host == "" {
		return fmt.Errorf("endpoint URL missing host")
	}
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	if strings.HasSuffix(host, ".ingress.localhost") {
		return nil
	}
	if addr, pErr := netip.ParseAddr(host); pErr == nil {
		if isBlockedMetadataIP(addr) {
			return fmt.Errorf("link-local or metadata address %s is forbidden", addr)
		}
		if addr.IsLoopback() {
			if arenaReservedPorts[port] {
				return fmt.Errorf("loopback control-plane port %s is forbidden", port)
			}
			return nil
		}
		if os.Getenv("ARENA_APPSYNC_ALLOW_EXTERNAL_HTTP") != "1" {
			return fmt.Errorf("external HTTP endpoints are disabled by default")
		}
		if isPrivateIP(addr) {
			return fmt.Errorf("private network address %s is forbidden", addr)
		}
		return nil
	}
	if host == "localhost" {
		if arenaReservedPorts[port] {
			return fmt.Errorf("loopback control-plane port %s is forbidden", port)
		}
		return nil
	}
	if os.Getenv("ARENA_APPSYNC_ALLOW_EXTERNAL_HTTP") != "1" {
		return fmt.Errorf("external HTTP endpoints are disabled by default")
	}
	ips, lErr := net.LookupIP(host)
	if lErr != nil {
		return fmt.Errorf("cannot resolve host %q", host)
	}
	for _, ip := range ips {
		addr, ok := netip.AddrFromSlice(ip)
		if !ok {
			continue
		}
		if isBlockedMetadataIP(addr) || isPrivateIP(addr) || addr.IsLoopback() {
			return fmt.Errorf("resolved address %s is forbidden for external HTTP endpoint", addr)
		}
	}
	return nil
}

func isAppSyncJS(res AppSyncResolver) bool {
	if res.Code == "" {
		return false
	}
	if res.Runtime == nil {
		return false
	}
	name, _ := res.Runtime["name"].(string)
	return strings.EqualFold(name, "APPSYNC_JS")
}

// runAppSyncJSFunc executes request(ctx) or response(ctx) from an APPSYNC_JS resolver
// inside a sandboxed goja VM with a 2s execution timeout.
func runAppSyncJSFunc(code, fnName string, jsCtx map[string]any) (any, error) {
	vm := goja.New()
	timer := time.AfterFunc(2*time.Second, func() {
		vm.Interrupt("APPSYNC_JS execution timed out")
	})
	defer timer.Stop()

	// Strip ES module `export ` keywords so goja runs standard AppSync JS resolver files cleanly.
	normalized := strings.ReplaceAll(code, "export function ", "function ")
	normalized = strings.ReplaceAll(normalized, "export const ", "const ")
	if _, err := vm.RunString(normalized); err != nil {
		return nil, err
	}
	fn, ok := goja.AssertFunction(vm.Get(fnName))
	if !ok {
		return jsCtx["result"], nil
	}
	val, err := fn(goja.Undefined(), vm.ToValue(jsCtx))
	if err != nil {
		return nil, err
	}
	if val == nil || goja.IsUndefined(val) || goja.IsNull(val) {
		return nil, nil
	}
	return val.Export(), nil
}

func (s *AppSyncService) serveSubscriptionWS(w http.ResponseWriter, r *http.Request, apiID string) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols:       []string{"graphql-ws", "graphql-transport-ws"},
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "")
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	var mySubs []*wsSubscription
	defer func() {
		s.subsMu.Lock()
		for _, sub := range mySubs {
			key := apiID + "|" + sub.fieldName
			delete(s.subs[key], sub)
			if len(s.subs[key]) == 0 {
				delete(s.subs, key)
			}
		}
		s.subsMu.Unlock()
	}()

	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var msg struct {
			ID      string         `json:"id"`
			Type    string         `json:"type"`
			Payload map[string]any `json:"payload"`
		}
		if json.Unmarshal(data, &msg) != nil {
			continue
		}
		switch msg.Type {
		case "connection_init":
			_ = conn.Write(ctx, websocket.MessageText, []byte(`{"type":"connection_ack"}`))
		case "start", "subscribe":
			q, _ := msg.Payload["query"].(string)
			vars, _ := msg.Payload["variables"].(map[string]any)
			field, _, _, perr := parseGraphQLOperation(q, vars)
			if perr != nil || field == "" {
				continue
			}
			sub := &wsSubscription{id: msg.ID, fieldName: field, send: make(chan []byte, 16)}
			key := apiID + "|" + field
			s.subsMu.Lock()
			if s.subs[key] == nil {
				s.subs[key] = map[*wsSubscription]struct{}{}
			}
			s.subs[key][sub] = struct{}{}
			s.subsMu.Unlock()
			mySubs = append(mySubs, sub)
			go func(subRef *wsSubscription) {
				for {
					select {
					case <-ctx.Done():
						return
					case frame := <-subRef.send:
						_ = conn.Write(ctx, websocket.MessageText, frame)
					}
				}
			}(sub)
		case "stop", "complete":
			s.subsMu.Lock()
			for _, sub := range mySubs {
				if sub.id == msg.ID {
					key := apiID + "|" + sub.fieldName
					delete(s.subs[key], sub)
				}
			}
			s.subsMu.Unlock()
		}
	}
}

func (s *AppSyncService) publishSubscription(apiID, mutationField string, payload any) {
	s.subsMu.RLock()
	var targets []*wsSubscription
	for key, set := range s.subs {
		if !strings.HasPrefix(key, apiID+"|") {
			continue
		}
		subField := strings.TrimPrefix(key, apiID+"|")
		// Match exact field name or common AWS convention `on<MutationField>` (case-insensitive).
		if strings.EqualFold(subField, mutationField) || strings.EqualFold(subField, "on"+mutationField) {
			for sub := range set {
				targets = append(targets, sub)
			}
		}
	}
	s.subsMu.RUnlock()
	for _, sub := range targets {
		frame, _ := json.Marshal(map[string]any{
			"id":      sub.id,
			"type":    "data",
			"payload": map[string]any{"data": map[string]any{sub.fieldName: payload}},
		})
		select {
		case sub.send <- frame:
		default:
		}
	}
}

func detectGraphQLOpType(q string) string {
	doc, err := parser.ParseQuery(&ast.Source{Name: "query.graphql", Input: q})
	if err != nil || len(doc.Operations) == 0 {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(q)), "mutation") {
			return "Mutation"
		}
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(q)), "subscription") {
			return "Subscription"
		}
		return "Query"
	}
	switch doc.Operations[0].Operation {
	case ast.Mutation:
		return "Mutation"
	case ast.Subscription:
		return "Subscription"
	default:
		return "Query"
	}
}

func parseGraphQLOperation(q string, vars map[string]any) (field, alias string, args map[string]any, err error) {
	args = map[string]any{}
	doc, perr := parser.ParseQuery(&ast.Source{Name: "query.graphql", Input: q})
	if perr != nil {
		return "", "", args, perr
	}
	if len(doc.Operations) == 0 || len(doc.Operations[0].SelectionSet) == 0 {
		return "result", "", args, nil
	}
	for _, sel := range doc.Operations[0].SelectionSet {
		if f, ok := sel.(*ast.Field); ok {
			field = f.Name
			alias = f.Alias
			for _, a := range f.Arguments {
				args[a.Name] = astValueToGo(a.Value, vars)
			}
			return field, alias, args, nil
		}
	}
	return "result", "", args, nil
}

func astValueToGo(v *ast.Value, vars map[string]any) any {
	if v == nil {
		return nil
	}
	switch v.Kind {
	case ast.Variable:
		return vars[v.Raw]
	case ast.IntValue:
		if i, err := strconv.ParseFloat(v.Raw, 64); err == nil {
			return i
		}
		return v.Raw
	case ast.FloatValue:
		if f, err := strconv.ParseFloat(v.Raw, 64); err == nil {
			return f
		}
		return v.Raw
	case ast.BooleanValue:
		return v.Raw == "true"
	case ast.NullValue:
		return nil
	case ast.ListValue:
		out := make([]any, 0, len(v.Children))
		for _, ch := range v.Children {
			out = append(out, astValueToGo(ch.Value, vars))
		}
		return out
	case ast.ObjectValue:
		out := make(map[string]any, len(v.Children))
		for _, ch := range v.Children {
			out[ch.Name] = astValueToGo(ch.Value, vars)
		}
		return out
	default:
		return v.Raw
	}
}

func buildIntrospection(sdl, field string, args map[string]any) map[string]any {
	types := []map[string]any{
		{"kind": "OBJECT", "name": "Query"},
		{"kind": "OBJECT", "name": "Mutation"},
		{"kind": "OBJECT", "name": "Subscription"},
	}
	if strings.TrimSpace(sdl) != "" {
		if doc, err := parser.ParseSchema(&ast.Source{Name: "schema.graphql", Input: sdl}); err == nil {
			types = nil
			for _, def := range doc.Definitions {
				fields := make([]map[string]any, 0, len(def.Fields))
				for _, f := range def.Fields {
					fields = append(fields, map[string]any{"name": f.Name})
				}
				types = append(types, map[string]any{"kind": string(def.Kind), "name": def.Name, "fields": fields})
			}
		}
	}
	if field == "__type" {
		want, _ := args["name"].(string)
		for _, t := range types {
			if t["name"] == want {
				return map[string]any{"__type": t}
			}
		}
		return map[string]any{"__type": nil}
	}
	return map[string]any{"__schema": map[string]any{
		"queryType":        map[string]string{"name": "Query"},
		"mutationType":     map[string]string{"name": "Mutation"},
		"subscriptionType": map[string]string{"name": "Subscription"},
		"types":            types,
	}}
}

func toDDBAttrMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		switch x := v.(type) {
		case string:
			out[k] = map[string]any{"S": x}
		case float64:
			out[k] = map[string]any{"N": strconv.FormatFloat(x, 'f', -1, 64)}
		case bool:
			out[k] = map[string]any{"BOOL": x}
		default:
			b, _ := json.Marshal(x)
			out[k] = map[string]any{"S": string(b)}
		}
	}
	return out
}
