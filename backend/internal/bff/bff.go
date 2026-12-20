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
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/lambda"
	"github.com/Fabi0x01/aws-arena/backend/internal/orgs"
	"github.com/Fabi0x01/aws-arena/backend/internal/registry"
	"github.com/Fabi0x01/aws-arena/backend/internal/ssm"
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
		writeJSON(w, http.StatusOK, map[string]any{
			"session_id":            sess.ID,
			"account_id":            activeAcct,
			"management_account_id": sess.AccountID,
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
		acct := h.activeAccountID(r, sess)
		reg := h.resolveRegion(r, sess)
		caller := h.resolveCaller(r, sess.ID)
		pReg := primaryRegion(sess)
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
			vpcs = filterRegionSlice(vpcs, reg, func(v ec2cp.VPC) string { return v.Region })
			mu.Lock()
			counts["vpc"] = len(vpcs)
			mu.Unlock()
			return nil
		})
		g.Go(func() error {
			insts, _ := ec2cp.ListTypedByAccount[ec2cp.Instance](gctx, h.deps.EC2Store, sess.ID, acct, "instance")
			insts = filterRegionSlice(insts, reg, func(i ec2cp.Instance) string { return i.Region })
			mu.Lock()
			counts["ec2"] = len(insts)
			mu.Unlock()
			return nil
		})
		g.Go(func() error {
			vols, _ := ec2cp.ListTypedByAccount[ec2cp.Volume](gctx, h.deps.EC2Store, sess.ID, acct, "volume")
			vols = filterRegionSlice(vols, reg, func(v ec2cp.Volume) string { return v.Region })
			mu.Lock()
			counts["ebs"] = len(vols)
			mu.Unlock()
			return nil
		})
		g.Go(func() error {
			if h.deps.Gateway != nil && caller != nil {
				_, body := h.callGateway(gctx, caller, pReg, "s3", http.MethodGet, "/", nil, nil)
				mu.Lock()
				counts["s3"] = strings.Count(body, "<Bucket>")
				mu.Unlock()
			}
			return nil
		})
		g.Go(func() error {
			if h.deps.Gateway != nil && caller != nil {
				hdrs := map[string]string{"X-Amz-Target": "TrentService.ListKeys", "Content-Type": "application/x-amz-json-1.1"}
				_, body := h.callGateway(gctx, caller, reg, "kms", http.MethodPost, "/", hdrs, []byte("{}"))
				var resp struct {
					Keys []any `json:"Keys"`
				}
				if json.Unmarshal([]byte(body), &resp) == nil {
					mu.Lock()
					counts["kms"] = len(resp.Keys)
					mu.Unlock()
				}
			}
			return nil
		})
		g.Go(func() error {
			if h.deps.Lambda != nil {
				fns, _ := h.deps.Lambda.Store().ListFunctions(gctx, sess.ID, acct, reg)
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
				lbs = filterRegionSlice(lbs, reg, func(x elbv2.LoadBalancer) string { return x.Region })
				tgs = filterRegionSlice(tgs, reg, func(x elbv2.TargetGroup) string { return x.Region })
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
		g.Go(func() error {
			if h.deps.ECR != nil {
				repos, _ := h.deps.ECR.Store().ListRepos(gctx, sess.ID, acct, reg)
				mu.Lock()
				counts["ecr_repositories"] = len(repos)
				mu.Unlock()
			}
			return nil
		})
		g.Go(func() error {
			if h.deps.ECS != nil {
				cls, _ := ecs.ListTyped[ecs.Cluster](gctx, h.deps.ECS.Store(), sess.ID, acct, "cluster")
				svcs, _ := ecs.ListTyped[ecs.ServiceDef](gctx, h.deps.ECS.Store(), sess.ID, acct, "service")
				cls = filterRegionSlice(cls, reg, func(x ecs.Cluster) string { return x.Region })
				svcs = filterRegionSlice(svcs, reg, func(x ecs.ServiceDef) string { return x.Region })
				mu.Lock()
				counts["ecs_clusters"] = len(cls)
				counts["ecs_services"] = len(svcs)
				mu.Unlock()
			}
			return nil
		})
		g.Go(func() error {
			if h.deps.EKS != nil {
				cls, _ := h.deps.EKS.Store().ListClusters(gctx, sess.ID, acct)
				cls = filterRegionSlice(cls, reg, func(x eks.Cluster) string { return x.Region })
				mu.Lock()
				counts["eks_clusters"] = len(cls)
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
		groups, _ := h.deps.IAMStore.ListPrincipalsByAccount(r.Context(), sess.ID, acct, "group")
		roles, _ := h.deps.IAMStore.ListPrincipalsByAccount(r.Context(), sess.ID, acct, "role")
		profiles, _ := h.deps.IAMStore.ListPrincipalsByAccount(r.Context(), sess.ID, acct, "instance-profile")
		oidcs, _ := h.deps.IAMStore.ListPrincipalsByAccount(r.Context(), sess.ID, acct, "oidc-provider")
		policies, _ := h.deps.IAMStore.ListPoliciesByAccount(r.Context(), sess.ID, acct)
		if users == nil {
			users = []iam.Principal{}
		}
		if groups == nil {
			groups = []iam.Principal{}
		}
		if roles == nil {
			roles = []iam.Principal{}
		}
		if profiles == nil {
			profiles = []iam.Principal{}
		}
		if oidcs == nil {
			oidcs = []iam.Principal{}
		}
		if policies == nil {
			policies = []iam.ManagedPolicy{}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"users":             users,
			"groups":            groups,
			"roles":             roles,
			"instance_profiles": profiles,
			"oidc_providers":    oidcs,
			"policies":          policies,
			"account_summary":   h.deps.IAMStore.AccountSummary(r.Context(), sess.ID, acct),
		})
	})

	h.mux.HandleFunc("GET /api/console/iam/policy/detail", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		acct := h.activeAccountID(r, sess)
		polARN := r.URL.Query().Get("arn")
		pol, _ := h.deps.IAMStore.GetPolicy(r.Context(), sess.ID, polARN)
		if pol == nil || pol.AccountID != acct {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "policy not found"})
			return
		}
		vers, _ := h.deps.IAMStore.ListPolicyVersions(r.Context(), sess.ID, polARN)
		users, groups, roles, _ := h.deps.IAMStore.ListEntitiesForPolicy(r.Context(), sess.ID, acct, polARN)
		if vers == nil {
			vers = []iam.PolicyVersion{}
		}
		if users == nil {
			users = []iam.Principal{}
		}
		if groups == nil {
			groups = []iam.Principal{}
		}
		if roles == nil {
			roles = []iam.Principal{}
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
		vpcs, _ := ec2cp.ListTypedByAccount[ec2cp.VPC](r.Context(), h.deps.EC2Store, sess.ID, acct, "vpc")
		subnets, _ := ec2cp.ListTypedByAccount[ec2cp.Subnet](r.Context(), h.deps.EC2Store, sess.ID, acct, "subnet")
		rtbs, _ := ec2cp.ListTypedByAccount[ec2cp.RouteTable](r.Context(), h.deps.EC2Store, sess.ID, acct, "rtb")
		igws, _ := ec2cp.ListTypedByAccount[ec2cp.InternetGateway](r.Context(), h.deps.EC2Store, sess.ID, acct, "igw")
		nats, _ := ec2cp.ListTypedByAccount[ec2cp.NatGateway](r.Context(), h.deps.EC2Store, sess.ID, acct, "nat")
		eips, _ := ec2cp.ListTypedByAccount[ec2cp.ElasticIP](r.Context(), h.deps.EC2Store, sess.ID, acct, "eip")
		peerings, _ := ec2cp.ListTypedByAccount[ec2cp.VpcPeering](r.Context(), h.deps.EC2Store, sess.ID, acct, "peering")
		sgs, _ := ec2cp.ListTypedByAccount[ec2cp.SecurityGroup](r.Context(), h.deps.EC2Store, sess.ID, acct, "sg")
		acls, _ := ec2cp.ListTypedByAccount[ec2cp.NetworkAcl](r.Context(), h.deps.EC2Store, sess.ID, acct, "nacl")
		vpces, _ := ec2cp.ListTypedByAccount[ec2cp.VpcEndpoint](r.Context(), h.deps.EC2Store, sess.ID, acct, "vpce")
		vpcs = filterRegionSlice(vpcs, reg, func(x ec2cp.VPC) string { return x.Region })
		subnets = filterRegionSlice(subnets, reg, func(x ec2cp.Subnet) string { return x.Region })
		rtbs = filterRegionSlice(rtbs, reg, func(x ec2cp.RouteTable) string { return x.Region })
		igws = filterRegionSlice(igws, reg, func(x ec2cp.InternetGateway) string { return x.Region })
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
		eips = filterRegionSlice(eips, reg, func(x ec2cp.ElasticIP) string { return x.Region })
		sgs = filterRegionSlice(sgs, reg, func(x ec2cp.SecurityGroup) string { return x.Region })
		acls = filterRegionSlice(acls, reg, func(x ec2cp.NetworkAcl) string { return x.Region })
		vpces = filterRegionSlice(vpces, reg, func(x ec2cp.VpcEndpoint) string { return x.Region })
		flowLogs, _ := ec2cp.ListTypedByAccount[ec2cp.FlowLog](r.Context(), h.deps.EC2Store, sess.ID, acct, "flowlog")
		flowLogs = filterRegionSlice(flowLogs, reg, func(x ec2cp.FlowLog) string { return x.Region })
		filteredPeerings := make([]ec2cp.VpcPeering, 0, len(peerings))
		for _, p := range peerings {
			if vpcSet[p.RequesterVpcID] || vpcSet[p.AccepterVpcID] {
				filteredPeerings = append(filteredPeerings, p)
			}
		}
		peerings = filteredPeerings
		writeJSON(w, http.StatusOK, map[string]any{
			"region": reg,
			"vpcs": vpcs, "subnets": subnets, "route_tables": rtbs,
			"internet_gateways": igws, "nat_gateways": nats, "elastic_ips": eips,
			"vpc_peerings": peerings, "security_groups": sgs, "network_acls": acls,
			"vpc_endpoints": vpces, "flow_logs": flowLogs,
		})
	})

	h.mux.HandleFunc("GET /api/console/ec2/instances", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		acct := h.activeAccountID(r, sess)
		reg := h.resolveRegion(r, sess)
		insts, _ := ec2cp.ListTypedByAccount[ec2cp.Instance](r.Context(), h.deps.EC2Store, sess.ID, acct, "instance")
		insts = filterRegionSlice(insts, reg, func(x ec2cp.Instance) string { return x.Region })
		kps, _ := ec2cp.ListTypedByAccount[ec2cp.KeyPair](r.Context(), h.deps.EC2Store, sess.ID, acct, "keypair")
		kps = filterRegionSlice(kps, reg, func(x ec2cp.KeyPair) string { return x.Region })
		imgs := ec2cp.BuiltInImages(reg)
		customImgs, _ := ec2cp.ListTypedByAccount[ec2cp.Image](r.Context(), h.deps.EC2Store, sess.ID, acct, "image")
		imgs = append(imgs, filterRegionSlice(customImgs, reg, func(x ec2cp.Image) string { return x.Region })...)
		writeJSON(w, http.StatusOK, map[string]any{
			"region":             reg,
			"instances":          insts,
			"key_pairs":          kps,
			"images":             imgs,
			"availability_zones": ec2cp.AvailabilityZonesForRegion(reg),
		})
	})

	h.mux.HandleFunc("GET /api/console/ec2/volumes", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		acct := h.activeAccountID(r, sess)
		reg := h.resolveRegion(r, sess)
		vols, _ := ec2cp.ListTypedByAccount[ec2cp.Volume](r.Context(), h.deps.EC2Store, sess.ID, acct, "volume")
		snaps, _ := ec2cp.ListTypedByAccount[ec2cp.Snapshot](r.Context(), h.deps.EC2Store, sess.ID, acct, "snapshot")
		vols = filterRegionSlice(vols, reg, func(x ec2cp.Volume) string { return x.Region })
		snaps = filterRegionSlice(snaps, reg, func(x ec2cp.Snapshot) string { return x.Region })
		writeJSON(w, http.StatusOK, map[string]any{"region": reg, "volumes": vols, "snapshots": snaps})
	})

	h.mux.HandleFunc("GET /api/console/search", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		acct := h.activeAccountID(r, sess)
		reg := h.resolveRegion(r, sess)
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
		if q == "" {
			writeJSON(w, http.StatusOK, map[string]any{"items": items})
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
		if h.deps.EC2Store != nil {
			if vpcs, err := ec2cp.ListTypedByAccount[ec2cp.VPC](ctx, h.deps.EC2Store, sess.ID, acct, "vpc"); err == nil {
				for _, v := range vpcs {
					if inRegion(v.Region, reg) && match(v.ID, v.CidrBlock, v.Tags["Name"]) {
						name := v.Tags["Name"]
						if name == "" {
							name = v.ID
						}
						add(searchItem{ID: v.ID, Name: name, Service: "vpc", View: "vpcs", ResourceType: "vpc", Region: reg, Detail: v.CidrBlock})
					}
				}
			}
			if subs, err := ec2cp.ListTypedByAccount[ec2cp.Subnet](ctx, h.deps.EC2Store, sess.ID, acct, "subnet"); err == nil {
				for _, s := range subs {
					if inRegion(s.Region, reg) && match(s.ID, s.CidrBlock, s.VpcID, s.Tags["Name"]) {
						name := s.Tags["Name"]
						if name == "" {
							name = s.ID
						}
						add(searchItem{ID: s.ID, Name: name, Service: "vpc", View: "subnets", ResourceType: "subnet", Region: reg, Detail: s.CidrBlock + " · " + s.VpcID})
					}
				}
			}
			if sgs, err := ec2cp.ListTypedByAccount[ec2cp.SecurityGroup](ctx, h.deps.EC2Store, sess.ID, acct, "sg"); err == nil {
				for _, g := range sgs {
					if inRegion(g.Region, reg) && match(g.ID, g.Name, g.Description, g.Tags["Name"]) {
						add(searchItem{ID: g.ID, Name: g.Name, Service: "vpc", View: "security-groups", ResourceType: "sg", Region: reg, Detail: g.ID + " · " + g.VpcID})
					}
				}
			}
			if insts, err := ec2cp.ListTypedByAccount[ec2cp.Instance](ctx, h.deps.EC2Store, sess.ID, acct, "instance"); err == nil {
				for _, i := range insts {
					if inRegion(i.Region, reg) && match(i.ID, i.PrivateIP, i.PublicIP, i.State, i.Tags["Name"]) {
						name := i.Tags["Name"]
						if name == "" {
							name = i.ID
						}
						add(searchItem{ID: i.ID, Name: name, Service: "ec2", View: "instances", ResourceType: "instance", Region: reg, Detail: i.State + " · " + i.PrivateIP})
					}
				}
			}
			if vols, err := ec2cp.ListTypedByAccount[ec2cp.Volume](ctx, h.deps.EC2Store, sess.ID, acct, "volume"); err == nil {
				for _, v := range vols {
					if inRegion(v.Region, reg) && match(v.ID, v.State, v.InstanceID, v.Tags["Name"]) {
						name := v.Tags["Name"]
						if name == "" {
							name = v.ID
						}
						add(searchItem{ID: v.ID, Name: name, Service: "ec2", View: "volumes", ResourceType: "volume", Region: reg, Detail: fmt.Sprintf("%d GiB · %s", v.SizeGB, v.State)})
					}
				}
			}
		}
		if h.deps.IAMStore != nil && len(items) < maxResults {
			if princs, err := h.deps.IAMStore.ListPrincipalsByAccount(ctx, sess.ID, acct, ""); err == nil {
				for _, p := range princs {
					if (p.Kind == "user" || p.Kind == "role" || p.Kind == "group") && match(p.Name, p.ARN) {
						view := p.Kind + "s"
						add(searchItem{ID: p.ARN, Name: p.Name, Service: "iam", View: view, ResourceType: p.Kind, Region: "global", Detail: "IAM " + p.Kind})
					}
				}
			}
			if pols, err := h.deps.IAMStore.ListPoliciesByAccount(ctx, sess.ID, acct); err == nil {
				for _, p := range pols {
					if match(p.Name, p.ARN) {
						add(searchItem{ID: p.ARN, Name: p.Name, Service: "iam", View: "policies", ResourceType: "policy", Region: "global", Detail: "Customer managed policy"})
					}
				}
			}
		}
		if h.deps.Lambda != nil && len(items) < maxResults {
			if fns, err := h.deps.Lambda.Store().ListFunctions(ctx, sess.ID, acct, reg); err == nil {
				for _, fn := range fns {
					if match(fn.FunctionName, fn.Runtime, fn.FunctionArn) {
						add(searchItem{ID: fn.FunctionName, Name: fn.FunctionName, Service: "lambda", View: "functions", ResourceType: "function", Region: reg, Detail: fn.Runtime})
					}
				}
			}
		}
		if h.deps.ELBv2 != nil && len(items) < maxResults {
			if lbs, err := elbv2.ListByAccount[elbv2.LoadBalancer](ctx, h.deps.ELBv2.Store(), sess.ID, acct, "lb"); err == nil {
				for _, lb := range lbs {
					if inRegion(lb.Region, reg) && match(lb.Name, lb.DNSName, lb.ARN) {
						add(searchItem{ID: lb.ARN, Name: lb.Name, Service: "elbv2", View: "load-balancers", ResourceType: "alb", Region: reg, Detail: lb.Type + " · " + lb.Scheme})
					}
				}
			}
			if tgs, err := elbv2.ListByAccount[elbv2.TargetGroup](ctx, h.deps.ELBv2.Store(), sess.ID, acct, "tg"); err == nil {
				for _, tg := range tgs {
					if inRegion(tg.Region, reg) && match(tg.Name, tg.Protocol, tg.ARN) {
						add(searchItem{ID: tg.ARN, Name: tg.Name, Service: "elbv2", View: "target-groups", ResourceType: "target-group", Region: reg, Detail: fmt.Sprintf("%s:%d", tg.Protocol, tg.Port)})
					}
				}
			}
		}
		if h.deps.ECR != nil && len(items) < maxResults {
			if repos, err := h.deps.ECR.Store().ListRepos(ctx, sess.ID, acct, reg); err == nil {
				for _, repo := range repos {
					if match(repo.RepositoryName, repo.RepositoryUri) {
						add(searchItem{ID: repo.RepositoryName, Name: repo.RepositoryName, Service: "ecr", View: "repositories", ResourceType: "repository", Region: reg, Detail: repo.RepositoryUri})
					}
				}
			}
		}
		if h.deps.ECS != nil && len(items) < maxResults {
			if cls, err := ecs.ListTyped[ecs.Cluster](ctx, h.deps.ECS.Store(), sess.ID, acct, "cluster"); err == nil {
				for _, cl := range cls {
					if inRegion(cl.Region, reg) && match(cl.ClusterName, cl.ClusterArn) {
						add(searchItem{ID: cl.ClusterArn, Name: cl.ClusterName, Service: "ecs", View: "clusters", ResourceType: "cluster", Region: reg, Detail: cl.Status})
					}
				}
			}
			if svcs, err := ecs.ListTyped[ecs.ServiceDef](ctx, h.deps.ECS.Store(), sess.ID, acct, "service"); err == nil {
				for _, sv := range svcs {
					if inRegion(sv.Region, reg) && match(sv.ServiceName, sv.ServiceArn) {
						add(searchItem{ID: sv.ServiceArn, Name: sv.ServiceName, Service: "ecs", View: "clusters", ResourceType: "service", Region: reg, Detail: sv.Status})
					}
				}
			}
		}
		if h.deps.EKS != nil && len(items) < maxResults {
			if cls, err := h.deps.EKS.Store().ListClusters(ctx, sess.ID, acct); err == nil {
				for _, cl := range cls {
					if inRegion(cl.Region, reg) && match(cl.Name, cl.Arn, cl.Version) {
						add(searchItem{ID: cl.Name, Name: cl.Name, Service: "eks", View: "clusters", ResourceType: "cluster", Region: reg, Detail: "EKS v" + cl.Version})
					}
				}
			}
		}
		if h.deps.Gateway != nil && len(items) < maxResults {
			if caller := h.resolveCaller(r, sess.ID); caller != nil {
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
			writeJSON(w, http.StatusOK, map[string]any{"logStreams": []any{}})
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
		} else if svcLower == "route53" {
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
