package bff

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/cloudtrail"
	"github.com/Fabi0x01/aws-arena/backend/internal/controltower"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/ecr"
	"github.com/Fabi0x01/aws-arena/backend/internal/ecs"
	"github.com/Fabi0x01/aws-arena/backend/internal/edge"
	"github.com/Fabi0x01/aws-arena/backend/internal/eks"
	"github.com/Fabi0x01/aws-arena/backend/internal/elbv2"
	"github.com/Fabi0x01/aws-arena/backend/internal/events"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/heavydata"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/lambda"
	"github.com/Fabi0x01/aws-arena/backend/internal/localguard"
	"github.com/Fabi0x01/aws-arena/backend/internal/orgs"
	"github.com/Fabi0x01/aws-arena/backend/internal/registry"
	"github.com/Fabi0x01/aws-arena/backend/internal/securityhub"
	"github.com/Fabi0x01/aws-arena/backend/internal/ssm"
	"github.com/Fabi0x01/aws-arena/backend/internal/sso"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
	"github.com/Fabi0x01/aws-arena/backend/internal/terminal"
	"golang.org/x/sync/errgroup"
)

const consoleCookieName = "arena_console_ak"

var awsRegionRe = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]+$`)

func primaryRegion(sess *arena.Session) string {
	if sess != nil && len(sess.Regions) > 0 && sess.Regions[0] != "" {
		return sess.Regions[0]
	}
	return "us-east-1"
}

func isValidSessionRegion(q string, sess *arena.Session) bool {
	if q == "" || len(q) > 32 || !awsRegionRe.MatchString(q) {
		return false
	}
	if sess != nil && len(sess.Regions) > 0 {
		return slices.Contains(sess.Regions, q)
	}
	return true
}

func (h *Handler) resolveRegion(r *http.Request, sess *arena.Session) string {
	if r != nil {
		if q := strings.TrimSpace(r.URL.Query().Get("region")); isValidSessionRegion(q, sess) {
			return q
		}
	}
	return primaryRegion(sess)
}

func inRegion(itemRegion, activeRegion string) bool {
	return itemRegion == "" || itemRegion == activeRegion
}

func filterRegionSlice[T any](items []T, reg string, regionOf func(T) string) []T {
	out := make([]T, 0, len(items))
	for _, it := range items {
		if inRegion(regionOf(it), reg) {
			out = append(out, it)
		}
	}
	return out
}

type Deps struct {
	Store         *db.Store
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
	ECR           *ecr.Service
	ECS           *ecs.Service
	EKS           *eks.Service
	Edge          *edge.Bridge
	Terminal      *terminal.Handler
	SSM           *ssm.Service
	SSO           *sso.Service
	SecurityHub   *securityhub.Service
	SESInbox      *heavydata.SESInbox
	Events        *events.Broker
	DefaultCaller func(sessionID string) *sts.CallerIdentity
}

type Handler struct {
	deps    Deps
	mux     *http.ServeMux
	prefsMu sync.Mutex
}

func New(deps Deps) *Handler {
	h := &Handler{deps: deps, mux: http.NewServeMux()}
	h.routes()
	return h
}

func (h *Handler) routes() {
	h.mux.HandleFunc("GET /api/console/events", h.handleEventsSSE)
	h.registerAccessPortalRoutes()
	h.registerB7Routes()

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
		activeReg := h.resolveRegion(r, sess)
		cliEnv := fmt.Sprintf(
			"export AWS_ENDPOINT_URL=%s AWS_DEFAULT_REGION=%s AWS_ACCESS_KEY_ID=%s AWS_SECRET_ACCESS_KEY=%s",
			sess.GatewayURL, activeReg, accessKey, secretKey,
		)
		if caller != nil && strings.HasPrefix(caller.AccessKeyID, "ASIA") && caller.SessionToken != "" {
			cliEnv += " AWS_SESSION_TOKEN=" + caller.SessionToken
		}
		orgID := ""
		if h.deps.Orgs != nil {
			if org, err := h.deps.Orgs.Store().GetOrganization(r.Context(), sess.ID); err == nil && org != nil {
				orgID = org.ID
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"session_id":            sess.ID,
			"account_id":            activeAcct,
			"management_account_id": sess.AccountID,
			"organization_id":       orgID,
			"access_portal":         sess.BootstrapOrg,
			"accounts":              accounts,
			"regions":               sess.Regions,
			"active_region":         activeReg,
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
			RoleARN         string `json:"role_arn"`
			SessionName     string `json:"session_name"`
			ExternalID      string `json:"external_id"`
			Policy          string `json:"policy"`
			FromManagement  bool   `json:"from_management"`
			DurationSeconds int    `json:"duration_seconds"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		duration := req.DurationSeconds
		if duration <= 0 {
			duration = 3600
		} else if duration < 900 {
			duration = 900
		} else if duration > 43200 {
			duration = 43200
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
				"DurationSeconds": {strconv.Itoa(duration)},
			}
			if req.ExternalID != "" {
				form.Set("ExternalId", req.ExternalID)
			}
			if req.Policy != "" {
				form.Set("Policy", req.Policy)
			}
			hdrs := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
			code, xmlBody := h.callGateway(r.Context(), caller, h.resolveRegion(r, sess), "sts", http.MethodPost, "/", hdrs, []byte(form.Encode()))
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
			newID, err = h.deps.STS.AssumeRoleInternal(r.Context(), caller, req.RoleARN, req.SessionName, req.ExternalID, req.Policy, duration)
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
		reg := h.resolveRegion(r, sess)
		caller := h.resolveCaller(r, sess.ID)
		pReg := primaryRegion(sess)
		ctx := r.Context()
		var mu sync.Mutex
		counts := map[string]int{
			"iam": 0, "vpc": 0, "ec2": 0, "ebs": 0, "s3": 0, "kms": 0,
			"lambda_functions": 0, "load_balancers": 0, "target_groups": 0, "audit_events": 0,
			"ecr_repositories": 0, "ecs_clusters": 0, "ecs_services": 0, "eks_clusters": 0,
		}
		errs := map[string]string{}
		recordErr := func(k, body string) {
			mu.Lock()
			errs[k] = body
			mu.Unlock()
		}
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, counts)
			return
		}
		g, gctx := errgroup.WithContext(ctx)

		g.Go(func() error {
			code, body := h.iamCall(gctx, caller, pReg, "GetAccountSummary", nil)
			if code < 400 {
				sum := parseIAMAccountSummary(body)
				mu.Lock()
				counts["iam"] = sum["Users"] + sum["Groups"] + sum["Roles"] + sum["Providers"]
				mu.Unlock()
			} else {
				recordErr("iam", body)
			}
			return nil
		})
		g.Go(func() error {
			code, body := h.ec2Call(gctx, caller, reg, "DescribeVpcs", nil)
			if code < 400 {
				vpcs := parseEC2VPCs(body, reg)
				mu.Lock()
				counts["vpc"] = len(vpcs)
				mu.Unlock()
			} else {
				recordErr("vpc", body)
			}
			return nil
		})
		g.Go(func() error {
			code, body := h.ec2Call(gctx, caller, reg, "DescribeInstances", nil)
			if code < 400 {
				insts := parseEC2Instances(body, caller.AccountID, reg)
				mu.Lock()
				counts["ec2"] = len(insts)
				mu.Unlock()
			} else {
				recordErr("ec2", body)
			}
			return nil
		})
		g.Go(func() error {
			code, body := h.ec2Call(gctx, caller, reg, "DescribeVolumes", nil)
			if code < 400 {
				vols := parseEC2Volumes(body, caller.AccountID, reg)
				mu.Lock()
				counts["ebs"] = len(vols)
				mu.Unlock()
			} else {
				recordErr("ebs", body)
			}
			return nil
		})
		g.Go(func() error {
			code, body := h.callGateway(gctx, caller, pReg, "s3", http.MethodGet, "/", nil, nil)
			if code < 400 {
				mu.Lock()
				counts["s3"] = strings.Count(body, "<Bucket>")
				mu.Unlock()
			} else {
				recordErr("s3", body)
			}
			return nil
		})
		g.Go(func() error {
			hdrs := gwJSONHeaders("TrentService.ListKeys")
			code, body := h.callGateway(gctx, caller, reg, "kms", http.MethodPost, "/", hdrs, []byte("{}"))
			if code < 400 {
				var resp struct {
					Keys []any `json:"Keys"`
				}
				if json.Unmarshal([]byte(body), &resp) == nil {
					mu.Lock()
					counts["kms"] = len(resp.Keys)
					mu.Unlock()
				}
			} else {
				recordErr("kms", body)
			}
			return nil
		})
		g.Go(func() error {
			code, body := h.callGateway(gctx, caller, reg, "lambda", http.MethodGet, "/2015-03-31/functions", nil, nil)
			if code < 400 {
				var resp struct {
					Functions []any `json:"Functions"`
				}
				if json.Unmarshal([]byte(body), &resp) == nil {
					mu.Lock()
					counts["lambda_functions"] = len(resp.Functions)
					mu.Unlock()
				}
			} else {
				recordErr("lambda_functions", body)
			}
			return nil
		})
		g.Go(func() error {
			if code, body := h.elbCall(gctx, caller, reg, "DescribeLoadBalancers"); code < 400 {
				mu.Lock()
				counts["load_balancers"] = len(parseELBLoadBalancers(body, reg))
				mu.Unlock()
			} else {
				recordErr("load_balancers", body)
			}
			if code, body := h.elbCall(gctx, caller, reg, "DescribeTargetGroups"); code < 400 {
				mu.Lock()
				counts["target_groups"] = len(parseELBTargetGroups(body, reg))
				mu.Unlock()
			} else {
				recordErr("target_groups", body)
			}
			return nil
		})
		g.Go(func() error {
			reqBody := []byte(`{"MaxResults":50}`)
			if h.deps.CloudTrail != nil {
				reqBody = []byte(`{"MaxResults":1}`)
			}
			code, body := h.callGateway(gctx, caller, reg, "cloudtrail", http.MethodPost, "/", gwJSONHeaders(ctEventsTarget), reqBody)
			if code < 400 {
				if h.deps.CloudTrail != nil {
					n := h.deps.CloudTrail.CountAuditEvents(gctx, sess.ID, caller.AccountID)
					mu.Lock()
					counts["audit_events"] = n
					mu.Unlock()
				} else {
					var resp struct {
						Events []any `json:"Events"`
					}
					if json.Unmarshal([]byte(body), &resp) == nil {
						mu.Lock()
						counts["audit_events"] = len(resp.Events)
						mu.Unlock()
					}
				}
			} else {
				recordErr("audit_events", body)
			}
			return nil
		})
		g.Go(func() error {
			code, body := h.callGateway(gctx, caller, reg, "ecr", http.MethodPost, "/", gwJSONHeaders(ecrTargetPrefix+"DescribeRepositories"), []byte(`{}`))
			if code < 400 {
				var resp struct {
					Repositories []any `json:"repositories"`
				}
				if json.Unmarshal([]byte(body), &resp) == nil {
					mu.Lock()
					counts["ecr_repositories"] = len(resp.Repositories)
					mu.Unlock()
				}
			} else {
				recordErr("ecr_repositories", body)
			}
			return nil
		})
		g.Go(func() error {
			code, body := h.callGateway(gctx, caller, reg, "ecs", http.MethodPost, "/", gwJSONHeaders(ecsTargetPrefix+"ListClusters"), []byte(`{}`))
			if code < 400 {
				var resp struct {
					ClusterArns []string `json:"clusterArns"`
				}
				if json.Unmarshal([]byte(body), &resp) == nil {
					svcCount := 0
					for _, clArn := range resp.ClusterArns {
						raw, _ := json.Marshal(map[string]string{"cluster": clArn})
						if sc, sb := h.callGateway(gctx, caller, reg, "ecs", http.MethodPost, "/", gwJSONHeaders(ecsTargetPrefix+"ListServices"), raw); sc < 400 {
							var sr struct {
								ServiceArns []string `json:"serviceArns"`
							}
							if json.Unmarshal([]byte(sb), &sr) == nil {
								svcCount += len(sr.ServiceArns)
							}
						} else {
							recordErr("ecs_services", sb)
						}
					}
					mu.Lock()
					counts["ecs_clusters"] = len(resp.ClusterArns)
					counts["ecs_services"] = svcCount
					mu.Unlock()
				}
			} else {
				recordErr("ecs_clusters", body)
			}
			return nil
		})
		g.Go(func() error {
			code, body := h.callGateway(gctx, caller, reg, "eks", http.MethodGet, "/clusters", nil, nil)
			if code < 400 {
				var resp struct {
					Clusters []string `json:"clusters"`
				}
				if json.Unmarshal([]byte(body), &resp) == nil {
					mu.Lock()
					counts["eks_clusters"] = len(resp.Clusters)
					mu.Unlock()
				}
			} else {
				recordErr("eks_clusters", body)
			}
			return nil
		})
		_ = g.Wait()
		if len(errs) == 0 {
			writeJSON(w, http.StatusOK, counts)
			return
		}
		out := make(map[string]any, len(counts)+1)
		for k, v := range counts {
			out[k] = v
		}
		out["errors"] = errs
		writeJSON(w, http.StatusOK, out)
	})

	h.mux.HandleFunc("GET /api/console/iam/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		acct := h.activeAccountID(r, sess)
		caller := h.resolveCaller(r, sess.ID)
		pReg := primaryRegion(sess)
		ctx := r.Context()
		errs := map[string]string{}
		users := []iam.Principal{}
		groups := []iam.Principal{}
		roles := []iam.Principal{}
		profiles := []iam.Principal{}
		oidcs := []iam.Principal{}
		policies := []iam.ManagedPolicy{}
		summary := map[string]int{}
		if h.deps.Gateway != nil && caller != nil {
			if c, b := h.iamCall(ctx, caller, pReg, "GetAccountAuthorizationDetails", nil); c < 400 {
				users, groups, roles, policies = parseIAMAuthDetails(b, acct)
			} else {
				errs["authorization_details"] = b
			}
			if c, b := h.iamCall(ctx, caller, pReg, "GetAccountSummary", nil); c < 400 {
				summary = parseIAMAccountSummary(b)
			} else {
				errs["account_summary"] = b
			}
			if c, b := h.iamCall(ctx, caller, pReg, "ListInstanceProfiles", nil); c < 400 {
				profiles = parseIAMInstanceProfiles(b, acct)
			} else {
				errs["instance_profiles"] = b
			}
			if c, b := h.iamCall(ctx, caller, pReg, "ListOpenIDConnectProviders", nil); c < 400 {
				for _, arn := range parseIAMOIDCArnList(b) {
					gc, gb := h.iamCall(ctx, caller, pReg, "GetOpenIDConnectProvider", url.Values{"OpenIDConnectProviderArn": {arn}})
					if gc < 400 {
						oidcs = append(oidcs, parseIAMOIDCProvider(gb, arn, acct))
					} else {
						oidcs = append(oidcs, iam.Principal{ARN: arn, AccountID: acct, Kind: "oidc-provider", Name: policyNameFromARN(arn)})
					}
				}
			} else {
				errs["oidc_providers"] = b
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"users":             users,
			"groups":            groups,
			"roles":             roles,
			"instance_profiles": profiles,
			"oidc_providers":    oidcs,
			"policies":          policies,
			"account_summary":   summary,
			"errors":            errs,
		})
	})

	h.mux.HandleFunc("GET /api/console/iam/policy/detail", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		acct := h.activeAccountID(r, sess)
		caller := h.resolveCaller(r, sess.ID)
		pReg := primaryRegion(sess)
		ctx := r.Context()
		polARN := r.URL.Query().Get("arn")
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		code, body := h.iamCall(ctx, caller, pReg, "GetPolicy", url.Values{"PolicyArn": {polARN}})
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		pol, defVer := parseIAMGetPolicy(body, acct)
		vers := []iam.PolicyVersion{}
		if vc, vb := h.iamCall(ctx, caller, pReg, "ListPolicyVersions", url.Values{"PolicyArn": {polARN}}); vc < 400 {
			vers = parseIAMPolicyVersions(vb)
			for i := range vers {
				gc, gb := h.iamCall(ctx, caller, pReg, "GetPolicyVersion", url.Values{"PolicyArn": {polARN}, "VersionId": {vers[i].VersionID}})
				if gc < 400 {
					if doc, ok := parseIAMGetPolicyVersion(gb); ok {
						vers[i].Document = doc
						if vers[i].IsDefault || (defVer != "" && vers[i].VersionID == defVer) {
							pol.Document = doc
						}
					}
				}
			}
		}
		users, groups, roles := []iam.Principal{}, []iam.Principal{}, []iam.Principal{}
		if ec, eb := h.iamCall(ctx, caller, pReg, "ListEntitiesForPolicy", url.Values{"PolicyArn": {polARN}}); ec < 400 {
			users, groups, roles = parseIAMEntitiesForPolicy(eb, acct)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"policy":   pol,
			"versions": vers,
			"entities": map[string]any{"users": users, "groups": groups, "roles": roles},
		})
	})

	h.mux.HandleFunc("GET /api/console/secrets/detail", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		secID := r.URL.Query().Get("secretId")
		if secID == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "secretId is required"})
			return
		}
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		reg := h.resolveRegion(r, sess)
		payload, _ := json.Marshal(map[string]string{"SecretId": secID})
		callSM := func(op string) (int, map[string]any, string) {
			hdrs := map[string]string{"X-Amz-Target": "secretsmanager." + op, "Content-Type": "application/x-amz-json-1.1"}
			c, b := h.callGateway(r.Context(), caller, reg, "secretsmanager", http.MethodPost, "/", hdrs, payload)
			var m map[string]any
			if c < 400 {
				_ = json.Unmarshal([]byte(b), &m)
			}
			return c, m, b
		}
		dCode, desc, dRaw := callSM("DescribeSecret")
		if dCode >= 400 {
			writeJSON(w, dCode, map[string]string{"error": dRaw})
			return
		}
		vCode, vers, vRaw := callSM("ListSecretVersionIds")
		if vCode >= 400 && vCode != http.StatusNotFound {
			writeJSON(w, vCode, map[string]string{"error": vRaw})
			return
		}
		pCode, pol, pRaw := callSM("GetResourcePolicy")
		polStr := ""
		polErr := ""
		if pCode < 400 && pol != nil {
			polStr, _ = pol["ResourcePolicy"].(string)
		} else if pCode >= 400 && !strings.Contains(pRaw, "ResourceNotFound") && pCode != http.StatusNotFound {
			polErr = pRaw
		}
		var versList any = []any{}
		if vers != nil && vers["Versions"] != nil {
			versList = vers["Versions"]
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"description":     desc,
			"versions":        versList,
			"resource_policy": polStr,
			"policy_error":    polErr,
		})
	})

	h.mux.HandleFunc("GET /api/console/ssm/parameter/history", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		name := r.URL.Query().Get("name")
		if name == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
			return
		}
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		reg := h.resolveRegion(r, sess)
		decrypt := strings.EqualFold(r.URL.Query().Get("decrypt"), "true")
		hPayload, _ := json.Marshal(map[string]any{"Name": name, "WithDecryption": decrypt})
		hHdrs := map[string]string{"X-Amz-Target": "AmazonSSM.GetParameterHistory", "Content-Type": "application/x-amz-json-1.1"}
		hCode, hBody := h.callGateway(r.Context(), caller, reg, "ssm", http.MethodPost, "/", hHdrs, hPayload)
		if hCode >= 400 && hCode != http.StatusNotFound {
			writeJSON(w, hCode, map[string]string{"error": hBody})
			return
		}
		var hist map[string]any
		if hCode < 400 {
			_ = json.Unmarshal([]byte(hBody), &hist)
		}
		tPayload, _ := json.Marshal(map[string]string{"ResourceType": "Parameter", "ResourceId": name})
		tHdrs := map[string]string{"X-Amz-Target": "AmazonSSM.ListTagsForResource", "Content-Type": "application/x-amz-json-1.1"}
		tCode, tBody := h.callGateway(r.Context(), caller, reg, "ssm", http.MethodPost, "/", tHdrs, tPayload)
		var tags map[string]any
		if tCode < 400 {
			_ = json.Unmarshal([]byte(tBody), &tags)
		}
		var paramsList any = []any{}
		if hist != nil && hist["Parameters"] != nil {
			paramsList = hist["Parameters"]
		}
		var tagList any = []any{}
		if tags != nil && tags["TagList"] != nil {
			tagList = tags["TagList"]
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"parameters": paramsList,
			"tags":       tagList,
		})
	})

	h.mux.HandleFunc("GET /api/console/ssm/commands", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		reg := h.resolveRegion(r, sess)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, map[string]any{"commands": []any{}})
			return
		}
		hdrs := map[string]string{"X-Amz-Target": "AmazonSSM.ListCommands", "Content-Type": "application/x-amz-json-1.1"}
		code, body := h.callGateway(r.Context(), caller, reg, "ssm", http.MethodPost, "/", hdrs, []byte(`{}`))
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		var parsed struct {
			Commands []ssm.Command `json:"Commands"`
		}
		_ = json.Unmarshal([]byte(body), &parsed)
		if parsed.Commands == nil {
			parsed.Commands = []ssm.Command{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"commands": parsed.Commands})
	})

	h.mux.HandleFunc("GET /api/console/vpc/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		acct := h.activeAccountID(r, sess)
		reg := h.resolveRegion(r, sess)
		caller := h.resolveCaller(r, sess.ID)
		ctx := r.Context()
		errs := map[string]string{}
		vpcs := []ec2cp.VPC{}
		subnets := []ec2cp.Subnet{}
		rtbs := []ec2cp.RouteTable{}
		igws := []ec2cp.InternetGateway{}
		nats := []ec2cp.NatGateway{}
		eips := []ec2cp.ElasticIP{}
		peerings := []ec2cp.VpcPeering{}
		sgs := []ec2cp.SecurityGroup{}
		acls := []ec2cp.NetworkAcl{}
		vpces := []ec2cp.VpcEndpoint{}
		flowLogs := []ec2cp.FlowLog{}
		if h.deps.Gateway != nil && caller != nil {
			if c, b := h.ec2Call(ctx, caller, reg, "DescribeVpcs", nil); c < 400 {
				vpcs = parseEC2VPCs(b, reg)
				for i := range vpcs {
					if ac, ab := h.ec2Call(ctx, caller, reg, "DescribeVpcAttribute", url.Values{"VpcId": {vpcs[i].ID}, "Attribute": {"enableDnsSupport"}}); ac < 400 {
						if val, ok := parseEC2VPCAttributeBool(ab, "enableDnsSupport"); ok {
							vpcs[i].EnableDnsSupport = &val
						}
					}
					if ac, ab := h.ec2Call(ctx, caller, reg, "DescribeVpcAttribute", url.Values{"VpcId": {vpcs[i].ID}, "Attribute": {"enableDnsHostnames"}}); ac < 400 {
						if val, ok := parseEC2VPCAttributeBool(ab, "enableDnsHostnames"); ok {
							vpcs[i].EnableDnsHostnames = &val
						}
					}
				}
			} else {
				errs["vpcs"] = b
			}
			if c, b := h.ec2Call(ctx, caller, reg, "DescribeSubnets", nil); c < 400 {
				subnets = parseEC2Subnets(b, reg)
			} else {
				errs["subnets"] = b
			}
			if c, b := h.ec2Call(ctx, caller, reg, "DescribeRouteTables", nil); c < 400 {
				rtbs = parseEC2RouteTables(b, reg)
			} else {
				errs["route_tables"] = b
			}
			if c, b := h.ec2Call(ctx, caller, reg, "DescribeInternetGateways", nil); c < 400 {
				igws = parseEC2IGWs(b, reg)
			} else {
				errs["internet_gateways"] = b
			}
			if c, b := h.ec2Call(ctx, caller, reg, "DescribeNatGateways", nil); c < 400 {
				nats = parseEC2NATs(b, acct, reg)
			} else {
				errs["nat_gateways"] = b
			}
			if c, b := h.ec2Call(ctx, caller, reg, "DescribeAddresses", nil); c < 400 {
				eips = parseEC2EIPs(b, acct, reg)
			} else {
				errs["elastic_ips"] = b
			}
			if c, b := h.ec2Call(ctx, caller, reg, "DescribeVpcPeeringConnections", nil); c < 400 {
				peerings = parseEC2Peerings(b, acct, reg)
			} else {
				errs["vpc_peerings"] = b
			}
			if c, b := h.ec2Call(ctx, caller, reg, "DescribeSecurityGroups", nil); c < 400 {
				sgs = parseEC2SGs(b, reg)
			} else {
				errs["security_groups"] = b
			}
			if c, b := h.ec2Call(ctx, caller, reg, "DescribeNetworkAcls", nil); c < 400 {
				acls = parseEC2NACLs(b, reg)
			} else {
				errs["network_acls"] = b
			}
			if c, b := h.ec2Call(ctx, caller, reg, "DescribeVpcEndpoints", nil); c < 400 {
				vpces = parseEC2VPCEs(b, acct, reg)
			} else {
				errs["vpc_endpoints"] = b
			}
			if c, b := h.ec2Call(ctx, caller, reg, "DescribeFlowLogs", nil); c < 400 {
				flowLogs = parseEC2FlowLogs(b, acct, reg)
			} else {
				errs["flow_logs"] = b
			}
			if errs["vpcs"] == "" {
				vpcSet := make(map[string]bool, len(vpcs))
				for _, v := range vpcs {
					vpcSet[v.ID] = true
				}
				filteredNats := make([]ec2cp.NatGateway, 0, len(nats))
				for _, n := range nats {
					if n.VpcID != "" && vpcSet[n.VpcID] {
						filteredNats = append(filteredNats, n)
					}
				}
				nats = filteredNats
				filteredPeerings := make([]ec2cp.VpcPeering, 0, len(peerings))
				for _, p := range peerings {
					if vpcSet[p.RequesterVpcID] || vpcSet[p.AccepterVpcID] {
						filteredPeerings = append(filteredPeerings, p)
					}
				}
				peerings = filteredPeerings
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"region": reg,
			"vpcs":   vpcs, "subnets": subnets, "route_tables": rtbs,
			"internet_gateways": igws, "nat_gateways": nats, "elastic_ips": eips,
			"vpc_peerings": peerings, "security_groups": sgs, "network_acls": acls,
			"vpc_endpoints": vpces, "flow_logs": flowLogs,
			"errors": errs,
		})
	})

	h.mux.HandleFunc("GET /api/console/ec2/instances", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		acct := h.activeAccountID(r, sess)
		reg := h.resolveRegion(r, sess)
		caller := h.resolveCaller(r, sess.ID)
		ctx := r.Context()
		errs := map[string]string{}
		insts := []ec2cp.Instance{}
		kps := []ec2cp.KeyPair{}
		imgs := []ec2cp.Image{}
		azs := []string{}
		if h.deps.Gateway != nil && caller != nil {
			if c, b := h.ec2Call(ctx, caller, reg, "DescribeInstances", nil); c < 400 {
				insts = parseEC2Instances(b, acct, reg)
			} else {
				errs["instances"] = b
			}
			if c, b := h.ec2Call(ctx, caller, reg, "DescribeKeyPairs", nil); c < 400 {
				kps = parseEC2KeyPairs(b, acct, reg)
			} else {
				errs["key_pairs"] = b
			}
			if c, b := h.ec2Call(ctx, caller, reg, "DescribeImages", nil); c < 400 {
				imgs = parseEC2Images(b, acct, reg)
			} else {
				errs["images"] = b
			}
			if c, b := h.ec2Call(ctx, caller, reg, "DescribeAvailabilityZones", nil); c < 400 {
				azs = parseEC2AZs(b)
			} else {
				errs["availability_zones"] = b
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"region":             reg,
			"instances":          insts,
			"key_pairs":          kps,
			"images":             imgs,
			"availability_zones": azs,
			"errors":             errs,
		})
	})

	h.mux.HandleFunc("GET /api/console/ec2/volumes", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		acct := h.activeAccountID(r, sess)
		reg := h.resolveRegion(r, sess)
		caller := h.resolveCaller(r, sess.ID)
		ctx := r.Context()
		errs := map[string]string{}
		vols := []ec2cp.Volume{}
		snaps := []ec2cp.Snapshot{}
		if h.deps.Gateway != nil && caller != nil {
			if c, b := h.ec2Call(ctx, caller, reg, "DescribeVolumes", nil); c < 400 {
				vols = parseEC2Volumes(b, acct, reg)
			} else {
				errs["volumes"] = b
			}
			if c, b := h.ec2Call(ctx, caller, reg, "DescribeSnapshots", nil); c < 400 {
				snaps = parseEC2Snapshots(b, acct, reg)
			} else {
				errs["snapshots"] = b
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"region": reg, "volumes": vols, "snapshots": snaps, "errors": errs})
	})

	h.mux.HandleFunc("GET /api/console/search", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		acct := h.activeAccountID(r, sess)
		reg := h.resolveRegion(r, sess)
		caller := h.resolveCaller(r, sess.ID)
		q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
		if len(q) > 256 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "search query exceeds 256 character limit"})
			return
		}
		type searchItem struct {
			ID           string `json:"id"`
			Name         string `json:"name"`
			Service      string `json:"service"`
			View         string `json:"view"`
			ResourceType string `json:"resource_type"`
			Region       string `json:"region"`
			Detail       string `json:"detail"`
		}
		items := make([]searchItem, 0)
		if q == "" || h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, map[string]any{"items": items, "region": reg})
			return
		}
		const maxResults = 25
		match := func(vals ...string) bool {
			for _, v := range vals {
				if strings.Contains(strings.ToLower(v), q) {
					return true
				}
			}
			return false
		}
		add := func(it searchItem) {
			if len(items) < maxResults {
				items = append(items, it)
			}
		}
		ctx := r.Context()
		if c, b := h.ec2Call(ctx, caller, reg, "DescribeVpcs", nil); c < 400 {
			for _, v := range parseEC2VPCs(b, reg) {
				if match(v.ID, v.CidrBlock, v.Tags["Name"]) {
					name := v.Tags["Name"]
					if name == "" {
						name = v.ID
					}
					add(searchItem{ID: v.ID, Name: name, Service: "vpc", View: "vpcs", ResourceType: "vpc", Region: reg, Detail: v.CidrBlock})
				}
			}
		}
		if len(items) < maxResults {
			if c, b := h.ec2Call(ctx, caller, reg, "DescribeSubnets", nil); c < 400 {
				for _, s := range parseEC2Subnets(b, reg) {
					if match(s.ID, s.CidrBlock, s.VpcID, s.Tags["Name"]) {
						name := s.Tags["Name"]
						if name == "" {
							name = s.ID
						}
						add(searchItem{ID: s.ID, Name: name, Service: "vpc", View: "subnets", ResourceType: "subnet", Region: reg, Detail: s.CidrBlock + " · " + s.VpcID})
					}
				}
			}
		}
		if len(items) < maxResults {
			if c, b := h.ec2Call(ctx, caller, reg, "DescribeSecurityGroups", nil); c < 400 {
				for _, g := range parseEC2SGs(b, reg) {
					if match(g.ID, g.Name, g.Description, g.Tags["Name"]) {
						add(searchItem{ID: g.ID, Name: g.Name, Service: "vpc", View: "security-groups", ResourceType: "sg", Region: reg, Detail: g.ID + " · " + g.VpcID})
					}
				}
			}
		}
		if len(items) < maxResults {
			if c, b := h.ec2Call(ctx, caller, reg, "DescribeInstances", nil); c < 400 {
				for _, i := range parseEC2Instances(b, acct, reg) {
					if match(i.ID, i.PrivateIP, i.PublicIP, i.State, i.Tags["Name"]) {
						name := i.Tags["Name"]
						if name == "" {
							name = i.ID
						}
						add(searchItem{ID: i.ID, Name: name, Service: "ec2", View: "instances", ResourceType: "instance", Region: reg, Detail: i.State + " · " + i.PrivateIP})
					}
				}
			}
		}
		if len(items) < maxResults {
			if c, b := h.ec2Call(ctx, caller, reg, "DescribeVolumes", nil); c < 400 {
				for _, v := range parseEC2Volumes(b, acct, reg) {
					if match(v.ID, v.State, v.InstanceID, v.Tags["Name"]) {
						name := v.Tags["Name"]
						if name == "" {
							name = v.ID
						}
						add(searchItem{ID: v.ID, Name: name, Service: "ec2", View: "volumes", ResourceType: "volume", Region: reg, Detail: fmt.Sprintf("%d GiB · %s", v.SizeGB, v.State)})
					}
				}
			}
		}
		if len(items) < maxResults {
			if c, b := h.iamCall(ctx, caller, primaryRegion(sess), "GetAccountAuthorizationDetails", nil); c < 400 {
				users, groups, roles, pols := parseIAMAuthDetails(b, acct)
				for _, list := range [][]iam.Principal{users, groups, roles} {
					for _, p := range list {
						if match(p.Name, p.ARN) {
							add(searchItem{ID: p.ARN, Name: p.Name, Service: "iam", View: p.Kind + "s", ResourceType: p.Kind, Region: "global", Detail: "IAM " + p.Kind})
						}
					}
				}
				for _, p := range pols {
					if match(p.Name, p.ARN) {
						add(searchItem{ID: p.ARN, Name: p.Name, Service: "iam", View: "policies", ResourceType: "policy", Region: "global", Detail: "Customer managed policy"})
					}
				}
			}
		}
		if len(items) < maxResults {
			if c, b := h.callGateway(ctx, caller, reg, "lambda", http.MethodGet, "/2015-03-31/functions", nil, nil); c < 400 {
				var resp struct {
					Functions []struct {
						FunctionName string `json:"FunctionName"`
						Runtime      string `json:"Runtime"`
						FunctionArn  string `json:"FunctionArn"`
					} `json:"Functions"`
				}
				if json.Unmarshal([]byte(b), &resp) == nil {
					for _, fn := range resp.Functions {
						if match(fn.FunctionName, fn.Runtime, fn.FunctionArn) {
							add(searchItem{ID: fn.FunctionName, Name: fn.FunctionName, Service: "lambda", View: "functions", ResourceType: "function", Region: reg, Detail: fn.Runtime})
						}
					}
				}
			}
		}
		if len(items) < maxResults {
			if c, b := h.elbCall(ctx, caller, reg, "DescribeLoadBalancers"); c < 400 {
				for _, lb := range parseELBLoadBalancers(b, reg) {
					if match(lb.Name, lb.DNSName, lb.ARN) {
						add(searchItem{ID: lb.ARN, Name: lb.Name, Service: "elbv2", View: "load-balancers", ResourceType: "alb", Region: reg, Detail: lb.Type + " · " + lb.Scheme})
					}
				}
			}
			if c, b := h.elbCall(ctx, caller, reg, "DescribeTargetGroups"); c < 400 {
				for _, tg := range parseELBTargetGroups(b, reg) {
					if match(tg.Name, tg.Protocol, tg.ARN) {
						add(searchItem{ID: tg.ARN, Name: tg.Name, Service: "elbv2", View: "target-groups", ResourceType: "target-group", Region: reg, Detail: fmt.Sprintf("%s:%d", tg.Protocol, tg.Port)})
					}
				}
			}
		}
		if len(items) < maxResults {
			if c, b := h.callGateway(ctx, caller, reg, "ecr", http.MethodPost, "/", gwJSONHeaders(ecrTargetPrefix+"DescribeRepositories"), []byte(`{}`)); c < 400 {
				var resp struct {
					Repositories []struct {
						RepositoryName string `json:"repositoryName"`
						RepositoryUri  string `json:"repositoryUri"`
					} `json:"repositories"`
				}
				if json.Unmarshal([]byte(b), &resp) == nil {
					for _, repo := range resp.Repositories {
						if match(repo.RepositoryName, repo.RepositoryUri) {
							add(searchItem{ID: repo.RepositoryName, Name: repo.RepositoryName, Service: "ecr", View: "repositories", ResourceType: "repository", Region: reg, Detail: repo.RepositoryUri})
						}
					}
				}
			}
		}
		if len(items) < maxResults {
			if c, b := h.callGateway(ctx, caller, reg, "ecs", http.MethodPost, "/", gwJSONHeaders(ecsTargetPrefix+"ListClusters"), []byte(`{}`)); c < 400 {
				var resp struct {
					ClusterArns []string `json:"clusterArns"`
				}
				if json.Unmarshal([]byte(b), &resp) == nil {
					for _, clArn := range resp.ClusterArns {
						clName := policyNameFromARN(clArn)
						if match(clName, clArn) {
							add(searchItem{ID: clArn, Name: clName, Service: "ecs", View: "clusters", ResourceType: "cluster", Region: reg, Detail: "ACTIVE"})
						}
						if len(items) >= maxResults {
							break
						}
						raw, _ := json.Marshal(map[string]string{"cluster": clArn})
						if sc, sb := h.callGateway(ctx, caller, reg, "ecs", http.MethodPost, "/", gwJSONHeaders(ecsTargetPrefix+"ListServices"), raw); sc < 400 {
							var sr struct {
								ServiceArns []string `json:"serviceArns"`
							}
							if json.Unmarshal([]byte(sb), &sr) == nil {
								for _, svArn := range sr.ServiceArns {
									svName := policyNameFromARN(svArn)
									if match(svName, svArn) {
										add(searchItem{ID: svArn, Name: svName, Service: "ecs", View: "clusters", ResourceType: "service", Region: reg, Detail: "ACTIVE"})
									}
								}
							}
						}
					}
				}
			}
		}
		if len(items) < maxResults {
			if c, b := h.callGateway(ctx, caller, reg, "eks", http.MethodGet, "/clusters", nil, nil); c < 400 {
				var resp struct {
					Clusters []string `json:"clusters"`
				}
				if json.Unmarshal([]byte(b), &resp) == nil {
					for _, name := range resp.Clusters {
						if match(name) {
							add(searchItem{ID: name, Name: name, Service: "eks", View: "clusters", ResourceType: "cluster", Region: reg, Detail: "EKS cluster"})
						}
					}
				}
			}
		}
		if len(items) < maxResults {
			s3Ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			code, body := h.callGateway(s3Ctx, caller, primaryRegion(sess), "s3", http.MethodGet, "/", nil, nil)
			cancel()
			if code < 400 {
				for _, b := range parseXMLBlocks(body, "Bucket", []string{"Name"}) {
					name := b["Name"]
					if name != "" && match(name) {
						add(searchItem{ID: name, Name: name, Service: "s3", View: "buckets", ResourceType: "bucket", Region: "global", Detail: "S3 bucket"})
					}
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "region": reg})
	})

	h.registerGovernanceRoutes()
	h.registerM3Routes()
	h.registerM4Routes()
	h.registerM9Routes()
	h.registerM10Routes()
	h.registerM12Routes()
	h.registerM13Routes()
	h.registerM14Routes()
	h.registerPreferenceRoutes()
	h.registerHomeWidgetsRoutes()

	h.mux.HandleFunc("GET /api/console/s3/buckets", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, map[string]any{"xml": ""})
			return
		}
		code, xmlBody := h.callGateway(r.Context(), caller, primaryRegion(sess), "s3", http.MethodGet, "/", nil, nil)
		if code >= 400 {
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(code)
			_, _ = w.Write([]byte(xmlBody))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"xml": xmlBody})
	})

	h.mux.HandleFunc("GET /api/console/s3/buckets/{bucket}/objects", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, map[string]any{"objects": []any{}})
			return
		}
		bucket := r.PathValue("bucket")
		path := "/" + url.PathEscape(bucket) + "?list-type=2"
		if pfx := r.URL.Query().Get("prefix"); pfx != "" {
			path += "&prefix=" + url.QueryEscape(pfx)
		}
		code, xmlBody := h.callGateway(r.Context(), caller, primaryRegion(sess), "s3", http.MethodGet, path, nil, nil)
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": xmlBody})
			return
		}
		objs := parseXMLBlocks(xmlBody, "Contents", []string{"Key", "LastModified", "ETag", "Size"})
		writeJSON(w, http.StatusOK, map[string]any{"objects": objs, "xml": xmlBody})
	})

	h.mux.HandleFunc("GET /api/console/s3/buckets/{bucket}/object", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		bucket := r.PathValue("bucket")
		key := r.URL.Query().Get("key")
		if key == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "key query parameter is required"})
			return
		}
		reqPath, err := escapeS3Key(key)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		fullPath := "/" + url.PathEscape(bucket) + "/" + reqPath
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, fullPath, nil)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		stampSessionToken(req, caller)
		gateway.SignRequestV4(req, nil, caller.AccessKeyID, caller.SecretAccessKey, primaryRegion(sess), "s3", time.Now().UTC())
		rec := httptest.NewRecorder()
		h.deps.Gateway.ServeHTTP(rec, req)
		ct := rec.Header().Get("Content-Type")
		if ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
		filename := key
		if idx := strings.LastIndex(filename, "/"); idx >= 0 {
			filename = filename[idx+1:]
		}
		filename = strings.Map(func(r rune) rune {
			if r < 32 || r == 127 || r == '"' || r == '\\' {
				return -1
			}
			return r
		}, filename)
		if filename == "" {
			filename = "object"
		}
		ctLower := strings.ToLower(ct)
		isActive := strings.Contains(ctLower, "html") || strings.Contains(ctLower, "svg") || strings.Contains(ctLower, "xml") || strings.Contains(ctLower, "javascript")
		if rec.Code < 400 && (r.URL.Query().Get("download") == "1" || isActive) {
			if cd := mime.FormatMediaType("attachment", map[string]string{"filename": filename}); cd != "" {
				w.Header().Set("Content-Disposition", cd)
			} else {
				w.Header().Set("Content-Disposition", "attachment")
			}
		}
		w.WriteHeader(rec.Code)
		_, _ = io.Copy(w, rec.Body)
	})

	h.mux.HandleFunc("GET /api/console/s3/buckets/{bucket}/policy", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, map[string]any{"policy": nil})
			return
		}
		bucket := r.PathValue("bucket")
		code, body := h.callGateway(r.Context(), caller, primaryRegion(sess), "s3", http.MethodGet, "/"+url.PathEscape(bucket)+"?policy", nil, nil)
		if code == http.StatusNotFound && strings.Contains(body, "NoSuchBucketPolicy") {
			writeJSON(w, http.StatusOK, map[string]any{"policy": nil})
			return
		}
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"policy": body})
	})

	validS3Bucket := func(b string) bool {
		return b != "" && !strings.ContainsAny(b, `/\?#`) && !strings.Contains(b, "..")
	}

	h.mux.HandleFunc("GET /api/console/s3/buckets/{bucket}/config", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, map[string]any{"errors": map[string]string{}})
			return
		}
		rawBucket := r.PathValue("bucket")
		if !validS3Bucket(rawBucket) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid bucket name"})
			return
		}
		bucket := url.PathEscape(rawBucket)
		pReg := primaryRegion(sess)
		errs := map[string]string{}
		getXML := func(sub string) string {
			code, body := h.callGateway(r.Context(), caller, pReg, "s3", http.MethodGet, "/"+bucket+"?"+sub, nil, nil)
			if code == http.StatusNotFound {
				return ""
			}
			if code >= 400 {
				errs[sub] = body
				return ""
			}
			return body
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"versioning_xml":          getXML("versioning"),
			"encryption_xml":          getXML("encryption"),
			"public_access_block_xml": getXML("publicAccessBlock"),
			"cors_xml":                getXML("cors"),
			"lifecycle_xml":           getXML("lifecycle"),
			"tagging_xml":             getXML("tagging"),
			"errors":                  errs,
		})
	})

	h.mux.HandleFunc("GET /api/console/s3/buckets/{bucket}/versions", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, map[string]any{"versions": []any{}, "delete_markers": []any{}, "xml": ""})
			return
		}
		rawBucket := r.PathValue("bucket")
		if !validS3Bucket(rawBucket) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid bucket name"})
			return
		}
		bucket := url.PathEscape(rawBucket)
		path := "/" + bucket + "?versions"
		if pfx := r.URL.Query().Get("prefix"); pfx != "" {
			path += "&prefix=" + url.QueryEscape(pfx)
		}
		code, xmlBody := h.callGateway(r.Context(), caller, primaryRegion(sess), "s3", http.MethodGet, path, nil, nil)
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": xmlBody})
			return
		}
		versions := parseXMLBlocks(xmlBody, "Version", []string{"Key", "VersionId", "IsLatest", "LastModified", "Size", "ETag"})
		deleteMarkers := parseXMLBlocks(xmlBody, "DeleteMarker", []string{"Key", "VersionId", "IsLatest", "LastModified"})
		writeJSON(w, http.StatusOK, map[string]any{"versions": versions, "delete_markers": deleteMarkers, "xml": xmlBody})
	})

	h.mux.HandleFunc("GET /api/console/s3/buckets/{bucket}/object/meta", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		bucket := r.PathValue("bucket")
		if !validS3Bucket(bucket) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid bucket name"})
			return
		}
		key := r.URL.Query().Get("key")
		if key == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "key query parameter is required"})
			return
		}
		reqPath, err := escapeS3Key(key)
		if err != nil || reqPath == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid object key"})
			return
		}
		pReg := primaryRegion(sess)
		fullPath := "/" + url.PathEscape(bucket) + "/" + reqPath
		headReq, err := http.NewRequestWithContext(r.Context(), http.MethodHead, fullPath, nil)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		stampSessionToken(headReq, caller)
		gateway.SignRequestV4(headReq, nil, caller.AccessKeyID, caller.SecretAccessKey, pReg, "s3", time.Now().UTC())
		rec := httptest.NewRecorder()
		h.deps.Gateway.ServeHTTP(rec, headReq)
		if rec.Code >= 400 {
			writeJSON(w, rec.Code, map[string]string{"error": rec.Body.String()})
			return
		}
		headers := map[string]string{}
		for _, k := range []string{"Content-Type", "Content-Length", "ETag", "Last-Modified", "X-Amz-Server-Side-Encryption", "X-Amz-Version-Id"} {
			if v := rec.Header().Get(k); v != "" {
				headers[k] = v
			}
		}
		tCode, tBody := h.callGateway(r.Context(), caller, pReg, "s3", http.MethodGet, fullPath+"?tagging", nil, nil)
		tags := []map[string]string{}
		tagErr := ""
		if tCode < 400 {
			tags = parseXMLBlocks(tBody, "Tag", []string{"Key", "Value"})
		} else if tCode != http.StatusNotFound {
			tagErr = tBody
		}
		writeJSON(w, http.StatusOK, map[string]any{"key": key, "headers": headers, "tags": tags, "tags_error": tagErr})
	})

	h.mux.HandleFunc("POST /api/console/s3/buckets/{bucket}/presign", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if caller == nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "no active caller"})
			return
		}
		bucket := r.PathValue("bucket")
		if !validS3Bucket(bucket) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid bucket name"})
			return
		}
		var req struct {
			Key       string `json:"key"`
			ExpiresIn int    `json:"expires_in"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if req.Key == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "key is required"})
			return
		}
		reqPath, err := escapeS3Key(req.Key)
		if err != nil || reqPath == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid object key"})
			return
		}
		exp := req.ExpiresIn
		if exp <= 0 {
			exp = 3600
		}
		if exp < 60 {
			exp = 60
		}
		if exp > 604800 {
			exp = 604800
		}
		base := strings.TrimRight(sess.GatewayURL, "/")
		rawURL := base + "/" + url.PathEscape(r.PathValue("bucket")) + "/" + reqPath
		now := time.Now().UTC()
		signedURL, err := gateway.PresignRequestV4(rawURL, http.MethodGet, caller.AccessKeyID, caller.SecretAccessKey, caller.SessionToken, primaryRegion(sess), "s3", exp, now)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"url":        signedURL,
			"expires_in": exp,
			"expires_at": now.Add(time.Duration(exp) * time.Second).Format(time.RFC3339),
		})
	})

	h.mux.HandleFunc("GET /api/console/kms/keys", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, map[string]any{"Keys": []any{}, "Aliases": []any{}})
			return
		}
		reg := h.resolveRegion(r, sess)
		hdrs := map[string]string{"X-Amz-Target": "TrentService.ListKeys", "Content-Type": "application/x-amz-json-1.1"}
		code, body := h.callGateway(r.Context(), caller, reg, "kms", http.MethodPost, "/", hdrs, []byte("{}"))
		if code >= 400 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			_, _ = w.Write([]byte(body))
			return
		}
		out := map[string]any{}
		_ = json.Unmarshal([]byte(body), &out)
		aHdrs := map[string]string{"X-Amz-Target": "TrentService.ListAliases", "Content-Type": "application/x-amz-json-1.1"}
		if aCode, aBody := h.callGateway(r.Context(), caller, reg, "kms", http.MethodPost, "/", aHdrs, []byte("{}")); aCode < 400 {
			var ar struct {
				Aliases []any `json:"Aliases"`
			}
			if json.Unmarshal([]byte(aBody), &ar) == nil && ar.Aliases != nil {
				out["Aliases"] = ar.Aliases
			}
		}
		writeJSON(w, http.StatusOK, out)
	})

	handleKMSKey := func(w http.ResponseWriter, r *http.Request, keyID string) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		if keyID == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "keyId is required"})
			return
		}
		payload, _ := json.Marshal(map[string]string{"KeyId": keyID})
		descHdrs := map[string]string{"X-Amz-Target": "TrentService.DescribeKey", "Content-Type": "application/x-amz-json-1.1"}
		dCode, dBody := h.callGateway(r.Context(), caller, h.resolveRegion(r, sess), "kms", http.MethodPost, "/", descHdrs, payload)
		var meta any
		if dCode < 400 {
			_ = json.Unmarshal([]byte(dBody), &meta)
		}
		polPayload, _ := json.Marshal(map[string]string{"KeyId": keyID, "PolicyName": "default"})
		polHdrs := map[string]string{"X-Amz-Target": "TrentService.GetKeyPolicy", "Content-Type": "application/x-amz-json-1.1"}
		pCode, pBody := h.callGateway(r.Context(), caller, h.resolveRegion(r, sess), "kms", http.MethodPost, "/", polHdrs, polPayload)
		polStr := ""
		if pCode < 400 {
			var pResp struct {
				Policy string `json:"Policy"`
			}
			if json.Unmarshal([]byte(pBody), &pResp) == nil {
				polStr = pResp.Policy
			}
		}
		if dCode >= 400 && pCode >= 400 {
			writeJSON(w, dCode, map[string]string{"error": dBody})
			return
		}
		reg := h.resolveRegion(r, sess)
		kmsCall := func(target string) map[string]any {
			hdrs := map[string]string{"X-Amz-Target": "TrentService." + target, "Content-Type": "application/x-amz-json-1.1"}
			c, b := h.callGateway(r.Context(), caller, reg, "kms", http.MethodPost, "/", hdrs, payload)
			if c >= 400 {
				return nil
			}
			var m map[string]any
			if json.Unmarshal([]byte(b), &m) == nil {
				return m
			}
			return nil
		}
		aliases := []any{}
		if am := kmsCall("ListAliases"); am != nil {
			if arr, ok := am["Aliases"].([]any); ok {
				aliases = arr
			}
		}
		rotEnabled := false
		if rm := kmsCall("GetKeyRotationStatus"); rm != nil {
			rotEnabled, _ = rm["KeyRotationEnabled"].(bool)
		}
		grants := []any{}
		if gm := kmsCall("ListGrants"); gm != nil {
			if arr, ok := gm["Grants"].([]any); ok {
				grants = arr
			}
		}
		tags := []any{}
		if tm := kmsCall("ListResourceTags"); tm != nil {
			if arr, ok := tm["Tags"].([]any); ok {
				tags = arr
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"metadata":         meta,
			"policy":           polStr,
			"aliases":          aliases,
			"rotation_enabled": rotEnabled,
			"grants":           grants,
			"tags":             tags,
		})
	}
	h.mux.HandleFunc("GET /api/console/kms/key", func(w http.ResponseWriter, r *http.Request) {
		handleKMSKey(w, r, r.URL.Query().Get("keyId"))
	})
	h.mux.HandleFunc("GET /api/console/kms/keys/{keyId}", func(w http.ResponseWriter, r *http.Request) {
		handleKMSKey(w, r, r.PathValue("keyId"))
	})

	h.mux.HandleFunc("GET /api/console/logs/streams", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, map[string]any{"logStreams": []any{}})
			return
		}
		lg := r.URL.Query().Get("logGroupName")
		if lg == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "logGroupName is required"})
			return
		}
		payload, _ := json.Marshal(map[string]any{"logGroupName": lg, "orderBy": "LastEventTime", "descending": true, "limit": 50})
		hdrs := map[string]string{"X-Amz-Target": "Logs_20140328.DescribeLogStreams", "Content-Type": "application/x-amz-json-1.1"}
		code, body := h.callGateway(r.Context(), caller, h.resolveRegion(r, sess), "logs", http.MethodPost, "/", hdrs, payload)
		if code == http.StatusBadRequest && strings.Contains(body, "ResourceNotFoundException") {
			writeJSON(w, http.StatusOK, map[string]any{"logStreams": []any{}})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	})

	h.mux.HandleFunc("GET /api/console/logs/events", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, map[string]any{"events": []any{}})
			return
		}
		lg := r.URL.Query().Get("logGroupName")
		ls := r.URL.Query().Get("logStreamName")
		if lg == "" || ls == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "logGroupName and logStreamName are required"})
			return
		}
		payload, _ := json.Marshal(map[string]any{"logGroupName": lg, "logStreamName": ls, "startFromHead": true, "limit": 200})
		hdrs := map[string]string{"X-Amz-Target": "Logs_20140328.GetLogEvents", "Content-Type": "application/x-amz-json-1.1"}
		code, body := h.callGateway(r.Context(), caller, h.resolveRegion(r, sess), "logs", http.MethodPost, "/", hdrs, payload)
		if code == http.StatusBadRequest && strings.Contains(body, "ResourceNotFoundException") {
			writeJSON(w, http.StatusOK, map[string]any{"events": []any{}})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	})

	handleSecretVal := func(w http.ResponseWriter, r *http.Request, secretID string) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		if secretID == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "secretId is required"})
			return
		}
		payload, _ := json.Marshal(map[string]string{"SecretId": secretID})
		hdrs := map[string]string{"X-Amz-Target": "secretsmanager.GetSecretValue", "Content-Type": "application/x-amz-json-1.1"}
		code, body := h.callGateway(r.Context(), caller, h.resolveRegion(r, sess), "secretsmanager", http.MethodPost, "/", hdrs, payload)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}
	h.mux.HandleFunc("GET /api/console/secrets/value", func(w http.ResponseWriter, r *http.Request) {
		handleSecretVal(w, r, r.URL.Query().Get("secretId"))
	})
	h.mux.HandleFunc("GET /api/console/secrets/{name}/value", func(w http.ResponseWriter, r *http.Request) {
		handleSecretVal(w, r, r.PathValue("name"))
	})

	h.mux.HandleFunc("GET /api/console/cloudtrail/trails", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, map[string]any{"trailList": []any{}})
			return
		}
		hdrs := map[string]string{"X-Amz-Target": "CloudTrail_20131101.DescribeTrails", "Content-Type": "application/x-amz-json-1.1"}
		code, body := h.callGateway(r.Context(), caller, h.resolveRegion(r, sess), "cloudtrail", http.MethodPost, "/", hdrs, []byte("{}"))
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
		r.Body = http.MaxBytesReader(w, r.Body, 16<<20)
		var req struct {
			Service    string            `json:"service"`
			Action     string            `json:"action"`
			Region     string            `json:"region"`
			Method     string            `json:"method"`
			Path       string            `json:"path"`
			Headers    map[string]string `json:"headers"`
			Body       string            `json:"body"`
			BodyBase64 string            `json:"body_base64"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if req.Service == "" || req.Action == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "service and action are required"})
			return
		}
		path := req.Path
		if path == "" {
			path = "/"
		}
		svcLower := strings.ToLower(req.Service)
		reg := strings.TrimSpace(req.Region)
		if svcLower == "s3" || svcLower == "cloudfront" {
			// Global emulator-backed services always execute in the session's primary region.
			reg = primaryRegion(sess)
		} else if svcLower == "route53" || svcLower == "ce" || svcLower == "budgets" || svcLower == "billing" || svcLower == "freetier" {
			reg = "us-east-1"
		} else if svcLower == "wafv2" && reg == "us-east-1" && strings.Contains(req.Body, `"CLOUDFRONT"`) {
			reg = "us-east-1"
		} else if reg != "" {
			if !isValidSessionRegion(reg, sess) {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("InvalidRegion: region %q is not enabled for this session", reg)})
				return
			}
		} else {
			reg = h.resolveRegion(r, sess)
		}
		method := strings.ToUpper(strings.TrimSpace(req.Method))
		if method == "" {
			method = http.MethodPost
		}
		var rawBody []byte
		if req.BodyBase64 != "" {
			decoded, err := base64.StdEncoding.DecodeString(req.BodyBase64)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body_base64: " + err.Error()})
				return
			}
			if len(decoded) > 10<<20 {
				writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "decoded body_base64 exceeds 10 MiB limit"})
				return
			}
			rawBody = decoded
		} else {
			rawBody = []byte(req.Body)
		}
		rawReq, err := http.NewRequestWithContext(r.Context(), method, path, bytes.NewReader(rawBody))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid proxy request: " + err.Error()})
			return
		}
		for k, v := range req.Headers {
			lk := strings.ToLower(k)
			if strings.HasPrefix(lk, "x-arena-") || lk == "host" || lk == "authorization" || lk == "x-amz-security-token" || lk == "x-amz-date" || lk == "x-amz-content-sha256" {
				continue
			}
			rawReq.Header.Set(k, v)
		}
		sigService := mapSigV4Service(req.Service)
		if sigService == "s3" && strings.EqualFold(method, http.MethodPut) && rawReq.Header.Get("Content-MD5") == "" && len(rawBody) > 0 {
			q := rawReq.URL.Query()
			if q.Has("cors") || q.Has("lifecycle") || q.Has("tagging") || q.Has("encryption") || q.Has("publicAccessBlock") || q.Has("versioning") {
				sum := md5.Sum(rawBody)
				rawReq.Header.Set("Content-MD5", base64.StdEncoding.EncodeToString(sum[:]))
			}
		}
		stampSessionToken(rawReq, caller)
		gateway.SignRequestV4(rawReq, rawBody, caller.AccessKeyID, caller.SecretAccessKey, reg, sigService, time.Now().UTC())
		// Gate against the ACTUAL classified wire request, not client-declared service/action.
		classified, err := gateway.ClassifyRequest(rawReq, rawBody)
		if err != nil || classified.Operation == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "could not classify proxy request"})
			return
		}
		supported := h.deps.Registry.IsSupported(classified.Service, classified.Operation)
		if !supported && classified.Service == "apigateway" && strings.HasPrefix(rawReq.URL.Path, "/v2/") {
			supported = h.deps.Registry.IsSupported("apigatewayv2", classified.Operation)
		}
		if !supported && classified.Service == "elasticloadbalancing" {
			supported = h.deps.Registry.IsSupported("elbv2", classified.Operation)
		}
		if !supported && classified.Service == "ec2" {
			supported = h.deps.Registry.IsSupported("vpc", classified.Operation) || h.deps.Registry.IsSupported("vpce", classified.Operation) || h.deps.Registry.IsSupported("ebs", classified.Operation)
		}
		if !supported && classified.Service == "kafka" {
			supported = h.deps.Registry.IsSupported("msk", classified.Operation)
		}
		if !supported && classified.Service == "ses" {
			supported = h.deps.Registry.IsSupported("sesv2", classified.Operation)
		}
		if !supported && classified.Service == "tagging" {
			supported = h.deps.Registry.IsSupported("resourcegroupstaggingapi", classified.Operation) || h.deps.Registry.IsSupported("resource-groups", classified.Operation)
		}
		if !supported && (classified.Service == "identitystore" || classified.Service == "sso") {
			supported = h.deps.Registry.IsSupported("sso", classified.Operation) || h.deps.Registry.IsSupported("identitystore", classified.Operation)
		}
		if !supported && (classified.Service == "ce" || classified.Service == "budgets" || classified.Service == "billing" || classified.Service == "freetier") {
			supported = h.deps.Registry.IsSupported("billing", classified.Operation)
		}
		if !supported && (classified.Service == "bedrock" || classified.Service == "bedrock-runtime") {
			supported = h.deps.Registry.IsSupported("bedrock", classified.Operation) || h.deps.Registry.IsSupported("bedrock-runtime", classified.Operation)
		}
		if !supported {
			writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "operation not verified in Capability Registry"})
			return
		}
		rec := httptest.NewRecorder()
		h.deps.Gateway.ServeHTTP(rec, rawReq)
		for k, vs := range rec.Header() {
			if strings.EqualFold(k, "Content-Length") && method != http.MethodHead {
				continue
			}
			for _, v := range vs {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(rec.Code)
		_, _ = io.Copy(w, rec.Body)
	})
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !localguard.CheckConsoleBFF(w, r) {
		return
	}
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
	_, contentStart := findOpenTag(xmlBody, tag)
	if contentStart < 0 {
		return ""
	}
	closeTag := "</" + tag + ">"
	end := strings.Index(xmlBody[contentStart:], closeTag)
	if end < 0 {
		return ""
	}
	return xmlBody[contentStart : contentStart+end]
}

func (h *Handler) callGateway(ctx context.Context, caller *sts.CallerIdentity, region, service, method, path string, headers map[string]string, body []byte) (int, string) {
	code, _, respBody := h.callGatewayWithHeaders(ctx, caller, region, service, method, path, headers, body)
	return code, respBody
}

func (h *Handler) callGatewayWithHeaders(ctx context.Context, caller *sts.CallerIdentity, region, service, method, path string, headers map[string]string, body []byte) (int, http.Header, string) {
	req, err := http.NewRequestWithContext(ctx, method, path, bytes.NewReader(body))
	if err != nil {
		return http.StatusInternalServerError, http.Header{}, ""
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	stampSessionToken(req, caller)
	gateway.SignRequestV4(req, body, caller.AccessKeyID, caller.SecretAccessKey, region, service, time.Now().UTC())
	rec := httptest.NewRecorder()
	h.deps.Gateway.ServeHTTP(rec, req)
	return rec.Code, rec.Header(), rec.Body.String()
}

func mapSigV4Service(svc string) string {
	switch strings.ToLower(svc) {
	case "apigatewayv2":
		return "apigateway"
	case "elbv2":
		return "elasticloadbalancing"
	case "vpc", "vpce", "ebs":
		return "ec2"
	case "opensearch":
		return "es"
	case "efs":
		return "elasticfilesystem"
	case "msk":
		return "kafka"
	case "sesv2":
		return "ses"
	case "identitycenter":
		return "sso"
	case "resourcegroupstaggingapi":
		return "tagging"
	default:
		return strings.ToLower(svc)
	}
}

func escapeS3Key(key string) (string, error) {
	parts := strings.Split(strings.TrimPrefix(key, "/"), "/")
	for i, p := range parts {
		if p == ".." {
			return "", fmt.Errorf("invalid S3 object key: path traversal segment rejected")
		}
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/"), nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
