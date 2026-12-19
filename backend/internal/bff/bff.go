package bff

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/cloudtrail"
	"github.com/Fabi0x01/aws-arena/backend/internal/controltower"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/edge"
	"github.com/Fabi0x01/aws-arena/backend/internal/elbv2"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/lambda"
	"github.com/Fabi0x01/aws-arena/backend/internal/orgs"
	"github.com/Fabi0x01/aws-arena/backend/internal/registry"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
	"github.com/Fabi0x01/aws-arena/backend/internal/terminal"
	"golang.org/x/sync/errgroup"
)

const consoleCookieName = "arena_console_ak"

type Deps struct {
	Sessions      *arena.SessionManager
	Registry      *registry.Registry
	IAMStore      *iam.Store
	STS           *sts.Service
	EC2Store      *ec2cp.Store
	Gateway       *gateway.Gateway
	Orgs          *orgs.Service
	ControlTower  *controltower.Service
	Lambda        *lambda.Service
	ELBv2         *elbv2.Service
	TCPProxies    *elbv2.TCPProxyManager
	CloudTrail    *cloudtrail.Service
	Edge          *edge.Bridge
	Terminal      *terminal.Handler
	DefaultCaller func(sessionID string) *sts.CallerIdentity
}

type Handler struct {
	deps Deps
	mux  *http.ServeMux
}

func New(deps Deps) *Handler {
	h := &Handler{deps: deps, mux: http.NewServeMux()}
	h.routes()
	return h
}

func (h *Handler) routes() {
	h.mux.HandleFunc("GET /api/console/capabilities", func(w http.ResponseWriter, _ *http.Request) {
		raw, err := h.deps.Registry.MarshalJSON()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
	})

	h.mux.HandleFunc("GET /api/console/session", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		activeAcct := sess.AccountID
		principalARN := sess.StartingPrincipalARN
		accessKey := ""
		secretKey := ""
		expiresAt := ""
		if caller != nil {
			activeAcct = caller.AccountID
			principalARN = caller.PrincipalARN
			accessKey = caller.AccessKeyID
			secretKey = caller.SecretAccessKey
			if !caller.ExpiresAt.IsZero() {
				expiresAt = caller.ExpiresAt.Format(time.RFC3339)
			}
		}
		type accountOption struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			Email    string `json:"email"`
			Role     string `json:"role"`
			ParentID string `json:"parent_id,omitempty"`
		}
		accounts := []accountOption{{
			ID: sess.AccountID, Name: "Management", Email: fmt.Sprintf("mgmt+%s@arena.local", sess.AccountID), Role: "ArenaAdmin",
		}}
		if h.deps.Orgs != nil {
			if list, err := h.deps.Orgs.Store().ListAllAccounts(r.Context(), sess.ID); err == nil && len(list) > 0 {
				accounts = make([]accountOption, 0, len(list))
				for _, a := range list {
					roleName := "OrganizationAccountAccessRole"
					if a.ID == sess.AccountID {
						roleName = "ArenaAdmin"
					}
					accounts = append(accounts, accountOption{
						ID: a.ID, Name: a.Name, Email: a.Email, Role: roleName, ParentID: a.ParentID,
					})
				}
			}
		}
		cliEnv := fmt.Sprintf(
			"export AWS_ENDPOINT_URL=%s AWS_DEFAULT_REGION=%s AWS_ACCESS_KEY_ID=%s AWS_SECRET_ACCESS_KEY=%s",
			sess.GatewayURL, sess.Regions[0], accessKey, secretKey,
		)
		if caller != nil && strings.HasPrefix(caller.AccessKeyID, "ASIA") && caller.SessionToken != "" {
			cliEnv += " AWS_SESSION_TOKEN=" + caller.SessionToken
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"session_id":            sess.ID,
			"account_id":            activeAcct,
			"management_account_id": sess.AccountID,
			"accounts":              accounts,
			"regions":               sess.Regions,
			"air_gapped":            sess.AirGapped,
			"principal_arn":         principalARN,
			"expires_at":            expiresAt,
			"cli_env":               cliEnv,
		})
	})

	h.mux.HandleFunc("POST /api/console/switch-back", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{
			Name:     consoleCookieName,
			Value:    "",
			Path:     "/",
			HttpOnly: true,
			MaxAge:   -1,
		})
		writeJSON(w, http.StatusOK, map[string]string{"status": "reset"})
	})

	h.mux.HandleFunc("POST /api/console/switch-role", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		var req struct {
			RoleARN        string `json:"role_arn"`
			SessionName    string `json:"session_name"`
			ExternalID     string `json:"external_id"`
			Policy         string `json:"policy"`
			FromManagement bool   `json:"from_management"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		var caller *sts.CallerIdentity
		if req.FromManagement && h.deps.DefaultCaller != nil {
			caller = h.deps.DefaultCaller(sess.ID)
		} else {
			caller = h.resolveCaller(r, sess.ID)
		}
		if caller == nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "no active caller identity"})
			return
		}

		var newID *sts.CallerIdentity
		if h.deps.Gateway != nil {
			sessName := req.SessionName
			if sessName == "" {
				sessName = "console-user"
			}
			form := url.Values{
				"Action":          {"AssumeRole"},
				"RoleArn":         {req.RoleARN},
				"RoleSessionName": {sessName},
				"DurationSeconds": {"3600"},
			}
			if req.ExternalID != "" {
				form.Set("ExternalId", req.ExternalID)
			}
			if req.Policy != "" {
				form.Set("Policy", req.Policy)
			}
			hdrs := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
			code, xmlBody := h.callGateway(r.Context(), caller, sess.Regions[0], "sts", http.MethodPost, "/", hdrs, []byte(form.Encode()))
			if code >= 400 {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": xmlBody})
				return
			}
			ak := extractXMLValue(xmlBody, "AccessKeyId")
			if ak == "" {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "missing AccessKeyId from STS response"})
				return
			}
			var ok bool
			newID, ok = h.deps.STS.ResolveAccessKey(ak)
			if !ok {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed resolving assumed credentials"})
				return
			}
		} else {
			var err error
			newID, err = h.deps.STS.AssumeRoleInternal(r.Context(), caller, req.RoleARN, req.SessionName, req.ExternalID, req.Policy, 3600)
			if err != nil {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
				return
			}
		}
		http.SetCookie(w, &http.Cookie{
			Name:     consoleCookieName,
			Value:    newID.AccessKeyID,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Expires:  newID.ExpiresAt,
		})
		writeJSON(w, http.StatusOK, map[string]any{
			"principal_arn": newID.PrincipalARN,
			"account_id":    newID.AccountID,
			"expires_at":    newID.ExpiresAt.Format(time.RFC3339),
		})
	})

	h.mux.HandleFunc("GET /api/console/home", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		acct := sess.AccountID
		if c := h.resolveCaller(r, sess.ID); c != nil {
			acct = c.AccountID
		}
		ctx := r.Context()
		var mu sync.Mutex
		counts := map[string]int{
			"iam": 0, "vpc": 0, "ec2": 0, "ebs": 0, "s3": 0, "kms": 0,
			"lambda_functions": 0, "load_balancers": 0, "target_groups": 0, "audit_events": 0,
		}
		g, gctx := errgroup.WithContext(ctx)

		g.Go(func() error {
			ps, _ := h.deps.IAMStore.ListPrincipalsByAccount(gctx, sess.ID, acct, "")
			mu.Lock()
			counts["iam"] = len(ps)
			mu.Unlock()
			return nil
		})
		g.Go(func() error {
			vpcs, _ := ec2cp.ListTypedByAccount[ec2cp.VPC](gctx, h.deps.EC2Store, sess.ID, acct, "vpc")
			mu.Lock()
			counts["vpc"] = len(vpcs)
			mu.Unlock()
			return nil
		})
		g.Go(func() error {
			insts, _ := ec2cp.ListTypedByAccount[ec2cp.Instance](gctx, h.deps.EC2Store, sess.ID, acct, "instance")
			mu.Lock()
			counts["ec2"] = len(insts)
			mu.Unlock()
			return nil
		})
		g.Go(func() error {
			vols, _ := ec2cp.ListTypedByAccount[ec2cp.Volume](gctx, h.deps.EC2Store, sess.ID, acct, "volume")
			mu.Lock()
			counts["ebs"] = len(vols)
			mu.Unlock()
			return nil
		})
		g.Go(func() error {
			if h.deps.Gateway != nil {
				caller := h.resolveCaller(r, sess.ID)
				if caller != nil {
					_, body := h.callGateway(gctx, caller, sess.Regions[0], "s3", http.MethodGet, "/", nil, nil)
					mu.Lock()
					counts["s3"] = strings.Count(body, "<Bucket>")
					mu.Unlock()
				}
			}
			return nil
		})
		g.Go(func() error {
			if h.deps.Gateway != nil {
				caller := h.resolveCaller(r, sess.ID)
				if caller != nil {
					hdrs := map[string]string{"X-Amz-Target": "TrentService.ListKeys", "Content-Type": "application/x-amz-json-1.1"}
					_, body := h.callGateway(gctx, caller, sess.Regions[0], "kms", http.MethodPost, "/", hdrs, []byte("{}"))
					var resp struct {
						Keys []any `json:"Keys"`
					}
					if json.Unmarshal([]byte(body), &resp) == nil {
						mu.Lock()
						counts["kms"] = len(resp.Keys)
						mu.Unlock()
					}
				}
			}
			return nil
		})
		g.Go(func() error {
			if h.deps.Lambda != nil {
				fns, _ := h.deps.Lambda.Store().ListFunctions(gctx, sess.ID, acct, sess.Regions[0])
				mu.Lock()
				counts["lambda_functions"] = len(fns)
				mu.Unlock()
			}
			return nil
		})
		g.Go(func() error {
			if h.deps.ELBv2 != nil {
				lbs, _ := elbv2.ListByAccount[elbv2.LoadBalancer](gctx, h.deps.ELBv2.Store(), sess.ID, acct, "lb")
				tgs, _ := elbv2.ListByAccount[elbv2.TargetGroup](gctx, h.deps.ELBv2.Store(), sess.ID, acct, "tg")
				mu.Lock()
				counts["load_balancers"] = len(lbs)
				counts["target_groups"] = len(tgs)
				mu.Unlock()
			}
			return nil
		})
		g.Go(func() error {
			if h.deps.CloudTrail != nil {
				n := h.deps.CloudTrail.CountAuditEvents(gctx, sess.ID, acct)
				mu.Lock()
				counts["audit_events"] = n
				mu.Unlock()
			}
			return nil
		})
		_ = g.Wait()
		writeJSON(w, http.StatusOK, counts)
	})

	h.mux.HandleFunc("GET /api/console/iam/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		acct := h.activeAccountID(r, sess)
		users, _ := h.deps.IAMStore.ListPrincipalsByAccount(r.Context(), sess.ID, acct, "user")
		roles, _ := h.deps.IAMStore.ListPrincipalsByAccount(r.Context(), sess.ID, acct, "role")
		policies, _ := h.deps.IAMStore.ListPoliciesByAccount(r.Context(), sess.ID, acct)
		writeJSON(w, http.StatusOK, map[string]any{"users": users, "roles": roles, "policies": policies})
	})

	h.mux.HandleFunc("GET /api/console/vpc/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		acct := h.activeAccountID(r, sess)
		vpcs, _ := ec2cp.ListTypedByAccount[ec2cp.VPC](r.Context(), h.deps.EC2Store, sess.ID, acct, "vpc")
		subnets, _ := ec2cp.ListTypedByAccount[ec2cp.Subnet](r.Context(), h.deps.EC2Store, sess.ID, acct, "subnet")
		rtbs, _ := ec2cp.ListTypedByAccount[ec2cp.RouteTable](r.Context(), h.deps.EC2Store, sess.ID, acct, "rtb")
		sgs, _ := ec2cp.ListTypedByAccount[ec2cp.SecurityGroup](r.Context(), h.deps.EC2Store, sess.ID, acct, "sg")
		acls, _ := ec2cp.ListTypedByAccount[ec2cp.NetworkAcl](r.Context(), h.deps.EC2Store, sess.ID, acct, "nacl")
		vpces, _ := ec2cp.ListTypedByAccount[ec2cp.VpcEndpoint](r.Context(), h.deps.EC2Store, sess.ID, acct, "vpce")
		writeJSON(w, http.StatusOK, map[string]any{
			"vpcs": vpcs, "subnets": subnets, "route_tables": rtbs,
			"security_groups": sgs, "network_acls": acls, "vpc_endpoints": vpces,
		})
	})

	h.mux.HandleFunc("GET /api/console/ec2/instances", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		acct := h.activeAccountID(r, sess)
		insts, _ := ec2cp.ListTypedByAccount[ec2cp.Instance](r.Context(), h.deps.EC2Store, sess.ID, acct, "instance")
		writeJSON(w, http.StatusOK, map[string]any{"instances": insts})
	})

	h.mux.HandleFunc("GET /api/console/ec2/volumes", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		acct := h.activeAccountID(r, sess)
		vols, _ := ec2cp.ListTypedByAccount[ec2cp.Volume](r.Context(), h.deps.EC2Store, sess.ID, acct, "volume")
		snaps, _ := ec2cp.ListTypedByAccount[ec2cp.Snapshot](r.Context(), h.deps.EC2Store, sess.ID, acct, "snapshot")
		writeJSON(w, http.StatusOK, map[string]any{"volumes": vols, "snapshots": snaps})
	})

	h.registerGovernanceRoutes()
	h.registerM3Routes()

	h.mux.HandleFunc("GET /api/console/s3/buckets", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, map[string]any{"xml": ""})
			return
		}
		code, xmlBody := h.callGateway(r.Context(), caller, sess.Regions[0], "s3", http.MethodGet, "/", nil, nil)
		if code >= 400 {
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(code)
			_, _ = w.Write([]byte(xmlBody))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"xml": xmlBody})
	})

	h.mux.HandleFunc("GET /api/console/kms/keys", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, map[string]any{"keys": []any{}})
			return
		}
		hdrs := map[string]string{"X-Amz-Target": "TrentService.ListKeys", "Content-Type": "application/x-amz-json-1.1"}
		code, body := h.callGateway(r.Context(), caller, sess.Regions[0], "kms", http.MethodPost, "/", hdrs, []byte("{}"))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	})

	h.mux.HandleFunc("POST /api/console/proxy", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		var req struct {
			Service string            `json:"service"`
			Action  string            `json:"action"`
			Region  string            `json:"region"`
			Method  string            `json:"method"`
			Path    string            `json:"path"`
			Headers map[string]string `json:"headers"`
			Body    string            `json:"body"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if req.Service == "" || req.Action == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "service and action are required"})
			return
		}
		if !h.deps.Registry.IsSupported(req.Service, req.Action) {
			writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "operation not verified in Capability Registry"})
			return
		}
		reg := req.Region
		if reg == "" {
			reg = sess.Regions[0]
		}
		method := req.Method
		if method == "" {
			method = http.MethodPost
		}
		path := req.Path
		if path == "" {
			path = "/"
		}
		rawReq, err := http.NewRequestWithContext(r.Context(), method, path, bytes.NewReader([]byte(req.Body)))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid proxy request: " + err.Error()})
			return
		}
		for k, v := range req.Headers {
			rawReq.Header.Set(k, v)
		}
		stampSessionToken(rawReq, caller)
		gateway.SignRequestV4(rawReq, []byte(req.Body), caller.AccessKeyID, caller.SecretAccessKey, reg, req.Service, time.Now().UTC())
		rec := httptest.NewRecorder()
		h.deps.Gateway.ServeHTTP(rec, rawReq)
		for k, vs := range rec.Header() {
			for _, v := range vs {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(rec.Code)
		_, _ = io.Copy(w, rec.Body)
	})
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Stale-session guard: every request to <sid>.console.localhost MUST match active session.
	sess := h.deps.Sessions.Active()
	host := r.Host
	if idx := strings.IndexByte(host, ':'); idx >= 0 {
		host = host[:idx]
	}
	if strings.HasSuffix(host, ".console.localhost") {
		reqSID := strings.TrimSuffix(host, ".console.localhost")
		if sess == nil || reqSID != sess.ID {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
	} else if sess == nil {
		writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
		return
	}
	h.mux.ServeHTTP(w, r)
}

func (h *Handler) resolveCaller(r *http.Request, sessionID string) *sts.CallerIdentity {
	if c, err := r.Cookie(consoleCookieName); err == nil && c.Value != "" {
		if id, ok := h.deps.STS.ResolveAccessKey(c.Value); ok && id.SessionID == sessionID {
			return id
		}
	}
	if h.deps.DefaultCaller != nil {
		return h.deps.DefaultCaller(sessionID)
	}
	return nil
}

func stampSessionToken(req *http.Request, caller *sts.CallerIdentity) {
	if caller != nil && strings.HasPrefix(caller.AccessKeyID, "ASIA") && caller.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", caller.SessionToken)
	}
}

func extractXMLValue(xmlBody, tag string) string {
	open := "<" + tag + ">"
	closeTag := "</" + tag + ">"
	start := strings.Index(xmlBody, open)
	if start < 0 {
		return ""
	}
	start += len(open)
	end := strings.Index(xmlBody[start:], closeTag)
	if end < 0 {
		return ""
	}
	return xmlBody[start : start+end]
}

func (h *Handler) callGateway(ctx context.Context, caller *sts.CallerIdentity, region, service, method, path string, headers map[string]string, body []byte) (int, string) {
	req, err := http.NewRequestWithContext(ctx, method, path, bytes.NewReader(body))
	if err != nil {
		return http.StatusInternalServerError, ""
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	stampSessionToken(req, caller)
	gateway.SignRequestV4(req, body, caller.AccessKeyID, caller.SecretAccessKey, region, service, time.Now().UTC())
	rec := httptest.NewRecorder()
	h.deps.Gateway.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
