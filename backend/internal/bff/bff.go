package bff

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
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
	ECR           *ecr.Service
	ECS           *ecs.Service
	EKS           *eks.Service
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
		g.Go(func() error {
			if h.deps.ECR != nil {
				repos, _ := h.deps.ECR.Store().ListRepos(gctx, sess.ID, acct, sess.Regions[0])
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
		if policies == nil {
			policies = []iam.ManagedPolicy{}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"users":             users,
			"groups":            groups,
			"roles":             roles,
			"instance_profiles": profiles,
			"policies":          policies,
		})
	})

	h.mux.HandleFunc("GET /api/console/vpc/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		acct := h.activeAccountID(r, sess)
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
		if vpcs == nil {
			vpcs = []ec2cp.VPC{}
		}
		if subnets == nil {
			subnets = []ec2cp.Subnet{}
		}
		if rtbs == nil {
			rtbs = []ec2cp.RouteTable{}
		}
		if igws == nil {
			igws = []ec2cp.InternetGateway{}
		}
		if nats == nil {
			nats = []ec2cp.NatGateway{}
		}
		if eips == nil {
			eips = []ec2cp.ElasticIP{}
		}
		if peerings == nil {
			peerings = []ec2cp.VpcPeering{}
		}
		if sgs == nil {
			sgs = []ec2cp.SecurityGroup{}
		}
		if acls == nil {
			acls = []ec2cp.NetworkAcl{}
		}
		if vpces == nil {
			vpces = []ec2cp.VpcEndpoint{}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"vpcs": vpcs, "subnets": subnets, "route_tables": rtbs,
			"internet_gateways": igws, "nat_gateways": nats, "elastic_ips": eips,
			"vpc_peerings": peerings, "security_groups": sgs, "network_acls": acls,
			"vpc_endpoints": vpces,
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
	h.registerM4Routes()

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
		code, xmlBody := h.callGateway(r.Context(), caller, sess.Regions[0], "s3", http.MethodGet, path, nil, nil)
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
		gateway.SignRequestV4(req, nil, caller.AccessKeyID, caller.SecretAccessKey, sess.Regions[0], "s3", time.Now().UTC())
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
		code, body := h.callGateway(r.Context(), caller, sess.Regions[0], "s3", http.MethodGet, "/"+url.PathEscape(bucket)+"?policy", nil, nil)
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
		dCode, dBody := h.callGateway(r.Context(), caller, sess.Regions[0], "kms", http.MethodPost, "/", descHdrs, payload)
		var meta any
		if dCode < 400 {
			_ = json.Unmarshal([]byte(dBody), &meta)
		}
		polPayload, _ := json.Marshal(map[string]string{"KeyId": keyID, "PolicyName": "default"})
		polHdrs := map[string]string{"X-Amz-Target": "TrentService.GetKeyPolicy", "Content-Type": "application/x-amz-json-1.1"}
		pCode, pBody := h.callGateway(r.Context(), caller, sess.Regions[0], "kms", http.MethodPost, "/", polHdrs, polPayload)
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
		writeJSON(w, http.StatusOK, map[string]any{"metadata": meta, "policy": polStr})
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
		code, body := h.callGateway(r.Context(), caller, sess.Regions[0], "logs", http.MethodPost, "/", hdrs, payload)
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
		code, body := h.callGateway(r.Context(), caller, sess.Regions[0], "logs", http.MethodPost, "/", hdrs, payload)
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
		code, body := h.callGateway(r.Context(), caller, sess.Regions[0], "secretsmanager", http.MethodPost, "/", hdrs, payload)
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
		code, body := h.callGateway(r.Context(), caller, sess.Regions[0], "cloudtrail", http.MethodPost, "/", hdrs, []byte("{}"))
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
		reg := req.Region
		if reg == "" {
			reg = sess.Regions[0]
		}
		method := req.Method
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

func mapSigV4Service(svc string) string {
	switch strings.ToLower(svc) {
	case "apigatewayv2":
		return "apigateway"
	case "elbv2":
		return "elasticloadbalancing"
	case "vpc", "vpce", "ebs":
		return "ec2"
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
