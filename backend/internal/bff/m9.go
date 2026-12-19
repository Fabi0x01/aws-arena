package bff

import (
	"encoding/json"
	"encoding/xml"
	"net/http"
	"net/url"
)

func (h *Handler) registerM9Routes() {
	// --- Lambda Layers ---
	h.mux.HandleFunc("GET /api/console/lambda/layers", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		reg := h.resolveRegion(r, sess)
		code, body := h.callGateway(r.Context(), caller, reg, "lambda", http.MethodGet, "/2018-10-31/layers", nil, nil)
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		var parsed struct {
			Layers []any `json:"Layers"`
		}
		if err := json.Unmarshal([]byte(body), &parsed); err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		if parsed.Layers == nil {
			parsed.Layers = []any{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"layers": parsed.Layers})
	})

	// --- API Gateway v1 REST API detail ---
	h.mux.HandleFunc("GET /api/console/apigateway/rest/{id}/detail", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		apiID := r.PathValue("id")
		reg := h.resolveRegion(r, sess)
		code, body := h.callGateway(r.Context(), caller, reg, "apigateway", http.MethodGet, "/restapis/"+url.PathEscape(apiID), nil, nil)
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		var api map[string]any
		_ = json.Unmarshal([]byte(body), &api)
		errs := map[string]string{}
		resources := []any{}
		if c, b := h.callGateway(r.Context(), caller, reg, "apigateway", http.MethodGet, "/restapis/"+url.PathEscape(apiID)+"/resources?embed=methods", nil, nil); c < 400 {
			var p struct {
				Item  []any `json:"item"`
				Items []any `json:"items"`
			}
			if json.Unmarshal([]byte(b), &p) == nil {
				if p.Item != nil {
					resources = p.Item
				} else if p.Items != nil {
					resources = p.Items
				}
			}
		} else {
			errs["resources"] = b
		}
		stages := []any{}
		if c, b := h.callGateway(r.Context(), caller, reg, "apigateway", http.MethodGet, "/restapis/"+url.PathEscape(apiID)+"/stages", nil, nil); c < 400 {
			var p struct {
				Item  []any `json:"item"`
				Items []any `json:"items"`
			}
			if json.Unmarshal([]byte(b), &p) == nil {
				if p.Item != nil {
					stages = p.Item
				} else if p.Items != nil {
					stages = p.Items
				}
			}
		} else {
			errs["stages"] = b
		}
		authorizers := []any{}
		if c, b := h.callGateway(r.Context(), caller, reg, "apigateway", http.MethodGet, "/restapis/"+url.PathEscape(apiID)+"/authorizers", nil, nil); c < 400 {
			var p struct {
				Item  []any `json:"item"`
				Items []any `json:"items"`
			}
			if json.Unmarshal([]byte(b), &p) == nil {
				if p.Item != nil {
					authorizers = p.Item
				} else if p.Items != nil {
					authorizers = p.Items
				}
			}
		} else {
			errs["authorizers"] = b
		}
		deployments := []any{}
		if c, b := h.callGateway(r.Context(), caller, reg, "apigateway", http.MethodGet, "/restapis/"+url.PathEscape(apiID)+"/deployments", nil, nil); c < 400 {
			var p struct {
				Item  []any `json:"item"`
				Items []any `json:"items"`
			}
			if json.Unmarshal([]byte(b), &p) == nil {
				if p.Item != nil {
					deployments = p.Item
				} else if p.Items != nil {
					deployments = p.Items
				}
			}
		} else {
			errs["deployments"] = b
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"api":         api,
			"resources":   resources,
			"stages":      stages,
			"authorizers": authorizers,
			"deployments": deployments,
			"errors":      errs,
		})
	})

	// --- API Gateway v2 HTTP API detail ---
	h.mux.HandleFunc("GET /api/console/apigateway/http/{id}/detail", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		apiID := r.PathValue("id")
		reg := h.resolveRegion(r, sess)
		code, body := h.callGateway(r.Context(), caller, reg, "apigateway", http.MethodGet, "/v2/apis/"+url.PathEscape(apiID), nil, nil)
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		var api map[string]any
		_ = json.Unmarshal([]byte(body), &api)
		errs := map[string]string{}
		fetchItems := func(sub, key string) []any {
			c, b := h.callGateway(r.Context(), caller, reg, "apigateway", http.MethodGet, "/v2/apis/"+url.PathEscape(apiID)+"/"+sub, nil, nil)
			if c >= 400 {
				errs[key] = b
				return []any{}
			}
			var p struct {
				Items []any `json:"items"`
			}
			if json.Unmarshal([]byte(b), &p) == nil && p.Items != nil {
				return p.Items
			}
			return []any{}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"api":          api,
			"routes":       fetchItems("routes", "routes"),
			"integrations": fetchItems("integrations", "integrations"),
			"stages":       fetchItems("stages", "stages"),
			"authorizers":  fetchItems("authorizers", "authorizers"),
			"errors":       errs,
		})
	})

	// --- CloudFront distribution detail (global service pinned to primaryRegion) ---
	h.mux.HandleFunc("GET /api/console/cloudfront/distributions/{id}/detail", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		distID := r.PathValue("id")
		reg := primaryRegion(sess)
		code, body := h.callGateway(r.Context(), caller, reg, "cloudfront", http.MethodGet, "/2020-05-31/distribution/"+url.PathEscape(distID), nil, nil)
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		cfgCode, cfgHeaders, cfgBody := h.callGatewayWithHeaders(r.Context(), caller, reg, "cloudfront", http.MethodGet, "/2020-05-31/distribution/"+url.PathEscape(distID)+"/config", nil, nil)
		errs := map[string]string{}
		etag := ""
		if cfgCode >= 400 {
			errs["config"] = cfgBody
			cfgBody = ""
		} else {
			etag = cfgHeaders.Get("ETag")
		}
		invalidations := []map[string]string{}
		if iCode, iBody := h.callGateway(r.Context(), caller, reg, "cloudfront", http.MethodGet, "/2020-05-31/distribution/"+url.PathEscape(distID)+"/invalidation", nil, nil); iCode < 400 {
			invalidations = parseXMLBlocks(iBody, "InvalidationSummary", []string{"Id", "CreateTime", "Status"})
		} else {
			errs["invalidations"] = iBody
		}
		var parsedCfg struct {
			Comment string `xml:"Comment"`
			Enabled string `xml:"Enabled"`
		}
		if cfgBody != "" {
			_ = xml.Unmarshal([]byte(cfgBody), &parsedCfg)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":               distID,
			"etag":             etag,
			"distribution_xml": body,
			"config_xml":       cfgBody,
			"invalidations":    invalidations,
			"summary": map[string]string{
				"id":          extractXMLValue(body, "Id"),
				"arn":         extractXMLValue(body, "ARN"),
				"domain_name": extractXMLValue(body, "DomainName"),
				"status":      extractXMLValue(body, "Status"),
				"enabled":     parsedCfg.Enabled,
				"comment":     parsedCfg.Comment,
			},
			"errors": errs,
		})
	})

	// --- Cognito user pool detail ---
	h.mux.HandleFunc("GET /api/console/cognito/pools/{id}/detail", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		poolID := r.PathValue("id")
		reg := h.resolveRegion(r, sess)
		payload, _ := json.Marshal(map[string]string{"UserPoolId": poolID})
		code, body := h.callGateway(r.Context(), caller, reg, "cognito-idp", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "AWSCognitoIdentityProviderService.DescribeUserPool", "Content-Type": "application/x-amz-json-1.1"}, payload)
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		var desc struct {
			UserPool map[string]any `json:"UserPool"`
		}
		_ = json.Unmarshal([]byte(body), &desc)
		errs := map[string]string{}
		users := []any{}
		if c, b := h.callGateway(r.Context(), caller, reg, "cognito-idp", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "AWSCognitoIdentityProviderService.ListUsers", "Content-Type": "application/x-amz-json-1.1"}, payload); c < 400 {
			var p struct {
				Users []any `json:"Users"`
			}
			if json.Unmarshal([]byte(b), &p) == nil && p.Users != nil {
				users = p.Users
			}
		} else {
			errs["users"] = b
		}
		groups := []any{}
		if c, b := h.callGateway(r.Context(), caller, reg, "cognito-idp", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "AWSCognitoIdentityProviderService.ListGroups", "Content-Type": "application/x-amz-json-1.1"}, payload); c < 400 {
			var p struct {
				Groups []any `json:"Groups"`
			}
			if json.Unmarshal([]byte(b), &p) == nil && p.Groups != nil {
				groups = p.Groups
			}
		} else {
			errs["groups"] = b
		}
		clients := []any{}
		if c, b := h.callGateway(r.Context(), caller, reg, "cognito-idp", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "AWSCognitoIdentityProviderService.ListUserPoolClients", "Content-Type": "application/x-amz-json-1.1"}, payload); c < 400 {
			var p struct {
				UserPoolClients []any `json:"UserPoolClients"`
			}
			if json.Unmarshal([]byte(b), &p) == nil && p.UserPoolClients != nil {
				clients = p.UserPoolClients
			}
		} else {
			errs["clients"] = b
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"pool":    desc.UserPool,
			"users":   users,
			"groups":  groups,
			"clients": clients,
			"errors":  errs,
		})
	})
}
