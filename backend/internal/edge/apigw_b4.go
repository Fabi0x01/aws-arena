package edge

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
)

type APIGWAuthorizerInvoker func(ctx context.Context, sid, acct, reg, fnName string, payload []byte) ([]byte, error)

type tokenBucket struct {
	mu     sync.Mutex
	tokens float64
	last   time.Time
}

func (tb *tokenBucket) allow(rate float64, burst int, now time.Time) bool {
	if rate <= 0 {
		return true
	}
	if burst <= 0 {
		burst = int(rate) + 1
	}
	tb.mu.Lock()
	defer tb.mu.Unlock()
	if tb.last.IsZero() {
		tb.tokens = float64(burst) - 1
		tb.last = now
		return true
	}
	elapsed := now.Sub(tb.last).Seconds()
	tb.last = now
	tb.tokens += elapsed * rate
	if tb.tokens > float64(burst) {
		tb.tokens = float64(burst)
	}
	if tb.tokens < 1 {
		return false
	}
	tb.tokens -= 1
	return true
}

type wsConn struct {
	id        string
	conn      *websocket.Conn
	connected time.Time
	mu        sync.Mutex
}

func (b *Bridge) SetAPIGWAuthorizerInvoker(fn APIGWAuthorizerInvoker) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.authInvokeFn = fn
}

func (b *Bridge) checkAPIKeyAndThrottle(sid string, cfg *APIGWConfig, route APIGWRouteDef, r *http.Request) (int, string) {
	if route.APIKeyRequired {
		apiKey := strings.TrimSpace(r.Header.Get("x-api-key"))
		if apiKey == "" || (cfg.APIKeys != nil && !cfg.APIKeys[apiKey]) {
			return http.StatusForbidden, `{"message":"Forbidden"}`
		}
	}
	if cfg.RateLimit > 0 {
		key := sid + "|" + cfg.APIID
		b.rateMu.Lock()
		tb := b.apigwRates[key]
		if tb == nil {
			tb = &tokenBucket{}
			b.apigwRates[key] = tb
		}
		b.rateMu.Unlock()
		if !tb.allow(cfg.RateLimit, cfg.BurstLimit, time.Now()) {
			return http.StatusTooManyRequests, `{"message":"Limit Exceeded"}`
		}
	}
	return 0, ""
}

func (b *Bridge) evaluateAPIGWAuthorizer(ctx context.Context, sess *arena.Session, cfg *APIGWConfig, route APIGWRouteDef, stage string, r *http.Request) (bool, int, map[string]any) {
	atype := strings.ToUpper(strings.TrimSpace(route.AuthorizerType))
	if atype == "" || atype == "NONE" {
		return true, 0, nil
	}
	switch atype {
	case "JWT", "COGNITO_USER_POOLS":
		tok := strings.TrimSpace(r.Header.Get("Authorization"))
		tok = strings.TrimPrefix(tok, "Bearer ")
		tok = strings.TrimPrefix(tok, "bearer ")
		parts := strings.Split(tok, ".")
		if len(parts) < 2 {
			return false, http.StatusUnauthorized, nil
		}
		payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
		if err != nil {
			return false, http.StatusUnauthorized, nil
		}
		var claims map[string]any
		if json.Unmarshal(payloadBytes, &claims) != nil {
			return false, http.StatusUnauthorized, nil
		}
		if exp, ok := claims["exp"].(float64); ok && int64(exp) <= time.Now().Unix() {
			return false, http.StatusUnauthorized, nil
		}
		if route.JWTIssuer != "" {
			if iss, _ := claims["iss"].(string); iss != route.JWTIssuer {
				return false, http.StatusUnauthorized, nil
			}
		}
		if len(route.JWTAudience) > 0 {
			audStr, _ := claims["aud"].(string)
			if audStr == "" {
				audStr, _ = claims["client_id"].(string)
			}
			matched := false
			for _, want := range route.JWTAudience {
				if audStr == want {
					matched = true
					break
				}
			}
			if !matched {
				return false, http.StatusUnauthorized, nil
			}
		}
		return true, 0, map[string]any{"jwt": map[string]any{"claims": claims}}

	case "AWS_IAM":
		if b.stsSvc == nil || b.eval == nil {
			return false, http.StatusForbidden, nil
		}
		ak, _, _, _, _, err := gateway.ParseSigV4(r)
		if err != nil {
			return false, http.StatusForbidden, nil
		}
		caller, ok := b.stsSvc.ResolveAccessKey(ak)
		if !ok || caller.SessionID != sess.ID {
			return false, http.StatusForbidden, nil
		}
		var verifyBody []byte
		if r.Body != nil {
			verifyBody, _ = io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(verifyBody))
		}
		if err := gateway.VerifySigV4(r, verifyBody, caller); err != nil {
			return false, http.StatusForbidden, nil
		}
		dec := b.eval.Evaluate(ctx, sess.ID, iam.EvalRequest{
			AccountID:    caller.AccountID,
			PrincipalARN: caller.PrincipalARN,
			Action:       "execute-api:Invoke",
			Resource:     fmt.Sprintf("arn:aws:execute-api:%s:%s:%s/%s/%s%s", cfg.Region, cfg.AccountID, cfg.APIID, stage, r.Method, r.URL.Path),
		})
		if !dec.Allowed {
			return false, http.StatusForbidden, nil
		}
		return true, 0, map[string]any{"identity": map[string]any{"userArn": caller.PrincipalARN}}

	case "TOKEN", "REQUEST":
		fnName := parseAuthorizerLambdaName(route.AuthorizerURI)
		if fnName == "" {
			return false, http.StatusUnauthorized, nil
		}
		headers := map[string]string{}
		for k, vs := range r.Header {
			if len(vs) > 0 {
				headers[k] = vs[0]
			}
		}
		ev := map[string]any{
			"type":               atype,
			"authorizationToken": r.Header.Get("Authorization"),
			"headers":            headers,
			"methodArn":          fmt.Sprintf("arn:aws:execute-api:%s:%s:%s/%s/%s%s", cfg.Region, cfg.AccountID, cfg.APIID, stage, r.Method, r.URL.Path),
		}
		rawEv, _ := json.Marshal(ev)
		var out []byte
		var err error
		b.mu.RLock()
		invFn := b.authInvokeFn
		b.mu.RUnlock()
		if invFn != nil {
			out, err = invFn(ctx, sess.ID, cfg.AccountID, cfg.Region, fnName, rawEv)
		} else if b.lambdaSvc != nil {
			res, ierr := b.lambdaSvc.Invoke(ctx, sess.ID, cfg.AccountID, cfg.Region, fnName, rawEv, "RequestResponse", "None")
			err = ierr
			if res != nil {
				out = res.Payload
			}
		} else {
			return false, http.StatusInternalServerError, nil
		}
		if err != nil {
			return false, http.StatusUnauthorized, nil
		}
		var resp struct {
			IsAuthorized   *bool          `json:"isAuthorized"`
			Context        map[string]any `json:"context"`
			PolicyDocument *struct {
				Statement []struct {
					Effect string `json:"Effect"`
				} `json:"Statement"`
			} `json:"policyDocument"`
		}
		if json.Unmarshal(out, &resp) != nil {
			return false, http.StatusUnauthorized, nil
		}
		if resp.IsAuthorized != nil {
			if *resp.IsAuthorized {
				return true, 0, resp.Context
			}
			return false, http.StatusForbidden, nil
		}
		if resp.PolicyDocument != nil {
			allowed := false
			for _, st := range resp.PolicyDocument.Statement {
				if strings.EqualFold(st.Effect, "Deny") {
					return false, http.StatusForbidden, nil
				}
				if strings.EqualFold(st.Effect, "Allow") {
					allowed = true
				}
			}
			if allowed {
				return true, 0, resp.Context
			}
		}
		return false, http.StatusForbidden, nil
	}
	return true, 0, nil
}

func substituteStageVariables(s string, vars map[string]string) string {
	for k, v := range vars {
		s = strings.ReplaceAll(s, "${stageVariables."+k+"}", v)
	}
	return s
}

func renderMockResponse(integ *APIGWIntegration, r *http.Request, body []byte) (int, string) {
	status := integ.StatusCode
	if status <= 0 {
		status = http.StatusOK
	}
	out := integ.ResponseBody
	if strings.Contains(out, "$input.json('$')") {
		out = strings.ReplaceAll(out, "$input.json('$')", string(body))
	}
	if r != nil {
		for k, vs := range r.URL.Query() {
			if len(vs) > 0 {
				out = strings.ReplaceAll(out, "$input.params('"+k+"')", vs[0])
			}
		}
	}
	return status, out
}

func (b *Bridge) dispatchAWSServiceIntegration(ctx context.Context, sess *arena.Session, cfg *APIGWConfig, integ *APIGWIntegration, body []byte) (int, string, error) {
	if b.gw == nil || b.getCaller == nil {
		return 0, "", fmt.Errorf("gateway unavailable")
	}
	caller := b.getCaller(sess.ID)
	if caller == nil {
		return 0, "", fmt.Errorf("caller unavailable")
	}
	// Format: arn:aws:apigateway:<reg>:<svc>:action/<op>
	parts := strings.Split(integ.URI, ":")
	if len(parts) < 6 || parts[0] != "arn" || parts[2] != "apigateway" {
		return 0, "", fmt.Errorf("invalid AWS integration URI: %s", integ.URI)
	}
	reg := parts[3]
	if reg == "" {
		reg = cfg.Region
	}
	svc := parts[4]
	action := strings.TrimPrefix(parts[5], "action/")
	var ct, target string
	reqBody := body
	switch svc {
	case "sqs":
		ct, target = "application/x-amz-json-1.0", "AmazonSQS."+action
	case "dynamodb":
		ct, target = "application/x-amz-json-1.0", "DynamoDB_20120810."+action
	case "events":
		ct, target = "application/x-amz-json-1.1", "AWSEvents."+action
	case "states":
		ct, target = "application/x-amz-json-1.0", "AWSStepFunctions."+action
	case "sns":
		ct = "application/x-www-form-urlencoded"
		f := url.Values{"Action": {action}}
		reqBody = []byte(f.Encode() + "&" + string(body))
	default:
		return 0, "", fmt.Errorf("unsupported AWS service integration: %s", svc)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(reqBody))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Content-Type", ct)
	if target != "" {
		req.Header.Set("X-Amz-Target", target)
	}
	if strings.HasPrefix(caller.AccessKeyID, "ASIA") && caller.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", caller.SessionToken)
	}
	gateway.SignRequestV4(req, reqBody, caller.AccessKeyID, caller.SecretAccessKey, reg, svc, time.Now().UTC())
	rr := httptest.NewRecorder()
	b.gw.ServeHTTP(rr, req)
	return rr.Code, rr.Body.String(), nil
}

func parseAuthorizerLambdaName(uri string) string {
	if idx := strings.Index(uri, ":function:"); idx >= 0 {
		rest := uri[idx+len(":function:"):]
		if end := strings.IndexByte(rest, '/'); end >= 0 {
			rest = rest[:end]
		}
		return strings.TrimSpace(rest)
	}
	return strings.TrimSpace(uri)
}

func randomConnID() string {
	var buf [8]byte
	_, _ = rand.Read(buf[:])
	return hex.EncodeToString(buf[:])
}

func (b *Bridge) ServeAPIGWWebSocket(w http.ResponseWriter, r *http.Request, onMessage func(ctx context.Context, connID, routeKey string, body []byte)) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	connID := randomConnID()
	wc := &wsConn{id: connID, conn: conn, connected: time.Now().UTC()}
	b.wsMu.Lock()
	if b.wsConns == nil {
		b.wsConns = map[string]*wsConn{}
	}
	b.wsConns[connID] = wc
	b.wsMu.Unlock()
	defer func() {
		b.wsMu.Lock()
		delete(b.wsConns, connID)
		b.wsMu.Unlock()
		_ = conn.Close(websocket.StatusNormalClosure, "closed")
		if onMessage != nil {
			onMessage(context.Background(), connID, "$disconnect", nil)
		}
	}()
	if onMessage != nil {
		onMessage(r.Context(), connID, "$connect", nil)
	}
	for {
		_, data, err := conn.Read(r.Context())
		if err != nil {
			return
		}
		routeKey := "$default"
		var msg struct {
			Action string `json:"action"`
		}
		if json.Unmarshal(data, &msg) == nil && msg.Action != "" {
			routeKey = msg.Action
		}
		if onMessage != nil {
			onMessage(r.Context(), connID, routeKey, data)
		}
	}
}

// HandleAPIGWManagement implements POST/GET/DELETE /@connections/{connectionId}.
func (b *Bridge) HandleAPIGWManagement(w http.ResponseWriter, r *http.Request) {
	connID := strings.TrimPrefix(r.URL.Path, "/@connections/")
	connID = strings.Trim(connID, "/")
	b.wsMu.Lock()
	wc := b.wsConns[connID]
	b.wsMu.Unlock()
	if wc == nil {
		http.Error(w, "Gone", http.StatusGone)
		return
	}
	switch r.Method {
	case http.MethodPost:
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		wc.mu.Lock()
		err := wc.conn.Write(r.Context(), websocket.MessageText, body)
		wc.mu.Unlock()
		if err != nil {
			http.Error(w, err.Error(), http.StatusGone)
			return
		}
		w.WriteHeader(http.StatusOK)
	case http.MethodGet:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"connectedAt": wc.connected.Format(time.RFC3339),
			"identity":    map[string]string{"sourceIp": "127.0.0.1"},
		})
	case http.MethodDelete:
		_ = wc.conn.Close(websocket.StatusNormalClosure, "disconnected")
		b.wsMu.Lock()
		delete(b.wsConns, connID)
		b.wsMu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}
