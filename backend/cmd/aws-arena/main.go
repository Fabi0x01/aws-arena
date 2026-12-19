package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/bff"
	"github.com/Fabi0x01/aws-arena/backend/internal/cloudtrail"
	"github.com/Fabi0x01/aws-arena/backend/internal/controltower"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/doctor"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/ecr"
	"github.com/Fabi0x01/aws-arena/backend/internal/ecs"
	"github.com/Fabi0x01/aws-arena/backend/internal/edge"
	"github.com/Fabi0x01/aws-arena/backend/internal/eks"
	"github.com/Fabi0x01/aws-arena/backend/internal/elbv2"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/imds"
	"github.com/Fabi0x01/aws-arena/backend/internal/lambda"
	"github.com/Fabi0x01/aws-arena/backend/internal/orgs"
	"github.com/Fabi0x01/aws-arena/backend/internal/reconciler"
	"github.com/Fabi0x01/aws-arena/backend/internal/registry"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
	"github.com/Fabi0x01/aws-arena/backend/internal/terminal"
)

func envOr(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}

	regPath := envOr("ARENA_REGISTRY_PATH", "/app/registry/capabilities.yaml")
	if _, err := os.Stat(regPath); err != nil {
		regPath = filepath.Join("..", "registry", "capabilities.yaml")
	}
	reg, err := registry.Load(regPath)
	if err != nil {
		log.Fatalf("load registry: %v", err)
	}

	docker, err := dockerctl.NewMobyClient()
	if err != nil {
		log.Fatalf("docker client: %v", err)
	}
	emu := emulator.NewManager(docker, envOr("ARENA_EMULATOR_IMAGE", "aws-arena/aws-emulator:local"))
	emu.SetNetwork(envOr("ARENA_MGMT_NETWORK", "aws-arena-mgmt"))

	if cmd == "doctor" {
		rep, err := doctor.VerifyEmulator(context.Background(), emu, reg)
		if err != nil {
			log.Fatalf("doctor error: %v", err)
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
		if !rep.AllPassed {
			os.Exit(1)
		}
		return
	}

	dbPath := envOr("ARENA_DB_PATH", "./data/aws_arena.db")
	store, err := db.Open(dbPath)
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer store.Close()

	iamStore := iam.NewStore(store)
	eval := iam.NewEvaluator(iamStore)
	iamSvc := iam.NewService(iamStore, eval)
	stsSvc := sts.NewService(store, iamStore, eval)
	ec2Store := ec2cp.NewStore(store)
	ec2Svc := ec2cp.NewService(ec2Store, iamStore, eval, docker.HostBridgeCIDRs)
	orgsStore := orgs.NewStore(store)
	orgsSvc := orgs.NewService(orgsStore, eval)
	ctSvc := controltower.NewService(store, orgsSvc, ec2Store)
	ctSvc.SetAccountWarmHook(func(wctx context.Context, sid, acctID, region string) {
		_, _ = emu.Ensure(wctx, sid, acctID, region)
	})

	rec := reconciler.New(docker, ec2Store, reconciler.Config{
		RouterImage:         envOr("ARENA_ROUTER_IMAGE", "aws-arena/vpc-router:local"),
		EC2AL2023Image:      envOr("ARENA_EC2_AL2023_IMAGE", "aws-arena/ec2-al2023:local"),
		EC2UbuntuImage:      envOr("ARENA_EC2_UBUNTU_IMAGE", "aws-arena/ec2-ubuntu:local"),
		GatewayInternalAddr: envOr("ARENA_INTERNAL_GW", "aws-arena-core:4568"),
	})

	var defaultCallersMu sync.RWMutex
	defaultCallers := make(map[string]*sts.CallerIdentity)
	var gw, internalGW *gateway.Gateway

	lambdaStore := lambda.NewStore(store)
	lambdaPool := lambda.NewPool(docker, ec2Store, rec, stsSvc, envOr("ARENA_LAMBDA_IMAGE", "aws-arena/lambda-runtime:local"))
	lambdaSvc := lambda.NewService(lambdaStore, lambdaPool, iamStore, eval, ec2Store)
	elbv2Store := elbv2.NewStore(store)
	elbv2Svc := elbv2.NewService(elbv2Store, ec2Store, rec, docker)
	tcpProxies := elbv2.NewTCPProxyManager(docker, elbv2Store, ec2Store, rec, envOr("ARENA_ROUTER_IMAGE", "aws-arena/vpc-router:local"))
	ctTrailSvc := cloudtrail.NewService(store)
	var edgeBridge *edge.Bridge
	var lambdaPoller *lambda.Poller
	var ecrSvc *ecr.Service
	var ecsSvc *ecs.Service
	var eksSvc *eks.Service

	sm := arena.NewSessionManager(store, docker, emu, func(ctx context.Context, sid string) error {
		defaultCallersMu.Lock()
		delete(defaultCallers, sid)
		defaultCallersMu.Unlock()
		if lambdaPoller != nil {
			lambdaPoller.StopSession(sid)
		}
		_ = lambdaPool.StopSession(ctx, sid)
		if ecsSvc != nil {
			_ = ecsSvc.StopSession(ctx, sid)
		}
		if eksSvc != nil {
			_ = eksSvc.StopSession(ctx, sid)
		}
		if ecrSvc != nil {
			_ = ecrSvc.StopSession(ctx, sid)
		}
		_ = tcpProxies.StopSession(ctx, sid)
		if edgeBridge != nil {
			edgeBridge.ClearSession(sid)
		}
		stsSvc.PurgeSession(sid)
		eval.Invalidate(sid)
		if gw != nil {
			gw.ResetClients()
		}
		if internalGW != nil {
			internalGW.ResetClients()
		}
		_ = docker.DisconnectNetwork(ctx, "aws-arena-cs-"+sid, "aws-arena-core")
		return rec.TeardownSession(ctx, sid)
	})
	iamSvc.SetAccessKeyHook(func(ctx context.Context, sid, acct, prinARN, ak, sk string) {
		_ = stsSvc.RegisterAccessKey(ctx, sid, acct, prinARN, ak, sk)
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	orgsSvc.SetAccountCreatedHook(func(hctx context.Context, sid, mgmtAcct, newAcct, roleName string) error {
		roleARN := fmt.Sprintf("arn:aws:iam::%s:role/%s", newAcct, roleName)
		trust := iam.PolicyDoc{
			Version: "2012-10-17",
			Statement: []iam.Statement{{
				Effect: "Allow",
				Principal: map[string]any{
					"AWS": []string{
						fmt.Sprintf("arn:aws:iam::%s:root", mgmtAcct),
						fmt.Sprintf("arn:aws:iam::%s:role/ArenaAdmin", mgmtAcct),
					},
				},
				Action: iam.StringOrSlice{"sts:AssumeRole"},
			}},
		}
		if _, err := iamStore.CreateRole(hctx, sid, newAcct, roleName, trust); err != nil {
			return err
		}
		if err := iamStore.PutInlinePolicy(hctx, sid, roleARN, "AdministratorAccess", iam.PolicyDoc{
			Version:   "2012-10-17",
			Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
		}); err != nil {
			return err
		}
		eval.Invalidate(sid)
		return nil
	})
	activeSessionID := func() string {
		if s := sm.Active(); s != nil {
			return s.ID
		}
		return ""
	}
	ecrStore := ecr.NewStore(store)
	ecrSvc = ecr.NewService(ecrStore, iamStore, eval, filepath.Dir(dbPath), envOr("ARENA_ECR_ENDPOINT", "127.0.0.1:5000"), activeSessionID)
	ecsStore := ecs.NewStore(store)
	ecsSvc = ecs.NewService(ecsStore, docker, ec2Store, rec, stsSvc, iamStore, eval, ecrSvc, elbv2Svc)
	ecsSvc.SetActiveSessionFunc(activeSessionID)
	elbv2Svc.SetIPTargetResolver(ecsSvc.ResolveIPTarget)
	eksStore := eks.NewStore(store)
	eksDriver := eks.NewKindDriver(docker, ec2Store, rec, envOr("ARENA_EKS_NODE_IMAGE", "kindest/node:v1.32.2"), "http://"+envOr("ARENA_INTERNAL_GW", "aws-arena-core:4568"))
	eksSvc = eks.NewService(eksStore, eksDriver, docker, ec2Store, stsSvc)
	eksSvc.SetActiveSessionFunc(activeSessionID)
	rec.SetExtraSGMembers(func(sctx context.Context, sid, acctID string) map[string][]string {
		out := map[string][]string{}
		for k, vs := range ecsSvc.ActiveSGMembers(sctx, sid, acctID) {
			out[k] = append(out[k], vs...)
		}
		for k, vs := range eksSvc.ActiveSGMembers(sctx, sid, acctID) {
			out[k] = append(out[k], vs...)
		}
		return out
	})
	rec.SetPostReconcileHook(func(rctx context.Context, sid string) {
		ecsSvc.ReconcileTaskSecurityGroups(rctx, sid)
	})

	if n, err := sm.SweepOrphans(ctx); err == nil && n > 0 {
		log.Printf("swept %d orphan session Docker resources", n)
	}
	if n := eksSvc.SweepOrphans(ctx, ""); n > 0 {
		log.Printf("swept %d orphan kind clusters", n)
	}
	rec.Start(ctx, ec2Svc.Events())

	services := map[string]gateway.ServiceHandler{
		"ec2":                  ec2Svc,
		"organizations":        orgsSvc,
		"controltower":         ctSvc,
		"lambda":               lambdaSvc,
		"elasticloadbalancing": elbv2Svc,
		"cloudtrail":           ctTrailSvc,
		"ecr":                  ecrSvc,
		"ecs":                  ecsSvc,
		"eks":                  eksSvc,
	}
	scpLookup := func(sctx context.Context, sid, acctID string) (string, [][]iam.PolicyDoc, error) {
		return orgsStore.ResolveSCPChain(sctx, sid, acctID)
	}
	ecrSvc.SetSCPLookup(scpLookup)
	ecsSvc.SetSCPLookup(scpLookup)
	acctValidator := func(vctx context.Context, sid, acctID string) bool {
		return orgsStore.AccountExists(vctx, sid, acctID)
	}
	gw = gateway.New(gateway.Config{TrustInternalVPCE: false}, sm, stsSvc, iamSvc, iamStore, eval, emu, store, services)
	gw.SetSCPLookup(scpLookup)
	gw.SetAccountValidator(acctValidator)
	internalGW = gateway.New(gateway.Config{TrustInternalVPCE: true}, sm, stsSvc, iamSvc, iamStore, eval, emu, store, services)
	internalGW.SetSCPLookup(scpLookup)
	internalGW.SetAccountValidator(acctValidator)

	seedCaller := func(sid string) *sts.CallerIdentity {
		defaultCallersMu.RLock()
		if id, ok := defaultCallers[sid]; ok {
			defaultCallersMu.RUnlock()
			return id
		}
		defaultCallersMu.RUnlock()
		sess := sm.Active()
		if sess == nil || sess.ID != sid {
			return nil
		}
		roleName := "ArenaAdmin"
		if idx := strings.LastIndex(sess.StartingPrincipalARN, ":role/"); idx >= 0 {
			roleName = sess.StartingPrincipalARN[idx+len(":role/"):]
		}
		_, _ = iamStore.CreateRole(ctx, sid, sess.AccountID, roleName, iam.PolicyDoc{
			Version:   "2012-10-17",
			Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"AWS": "*"}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
		})
		_ = iamStore.PutInlinePolicy(ctx, sid, sess.StartingPrincipalARN, "ArenaAdminFull", iam.PolicyDoc{
			Version:   "2012-10-17",
			Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
		})
		eval.Invalidate(sid)
		id, err := stsSvc.SeedPrincipal(ctx, sid, sess.AccountID, sess.StartingPrincipalARN, strings.HasSuffix(sess.StartingPrincipalARN, ":root"))
		if err != nil {
			return nil
		}
		defaultCallersMu.Lock()
		defaultCallers[sid] = id
		defaultCallersMu.Unlock()
		return id
	}

	edgeBridge = edge.NewBridge(lambdaSvc, elbv2Svc, gw, seedCaller, sm)
	lambdaPoller = lambda.NewPoller(lambdaSvc, gw, stsSvc)
	shipCWLogs := func(lctx context.Context, sid, acct, reg, logGroup, streamName, message string) {
		caller := seedCaller(sid)
		if caller == nil || gw == nil {
			return
		}
		if acct != "" && acct != caller.AccountID {
			roleARN := fmt.Sprintf("arn:aws:iam::%s:role/OrganizationAccountAccessRole", acct)
			assumed, err := stsSvc.AssumeRoleInternal(lctx, caller, roleARN, "arena-logs", "", "", 900)
			if err != nil || assumed == nil {
				log.Printf("shipCWLogs: failed assuming %s for session %s: %v", roleARN, sid, err)
				return
			}
			caller = assumed
		}
		callLogs := func(op string, body map[string]any) {
			raw, _ := json.Marshal(body)
			req, _ := http.NewRequestWithContext(lctx, http.MethodPost, "/", bytes.NewReader(raw))
			req.Header.Set("X-Amz-Target", "Logs_20140328."+op)
			req.Header.Set("Content-Type", "application/x-amz-json-1.1")
			if strings.HasPrefix(caller.AccessKeyID, "ASIA") && caller.SessionToken != "" {
				req.Header.Set("X-Amz-Security-Token", caller.SessionToken)
			}
			gateway.SignRequestV4(req, raw, caller.AccessKeyID, caller.SecretAccessKey, reg, "logs", time.Now().UTC())
			rr := httptest.NewRecorder()
			gw.ServeHTTP(rr, req)
		}
		callLogs("CreateLogGroup", map[string]any{"logGroupName": logGroup})
		callLogs("CreateLogStream", map[string]any{"logGroupName": logGroup, "logStreamName": streamName})
		callLogs("PutLogEvents", map[string]any{
			"logGroupName":  logGroup,
			"logStreamName": streamName,
			"logEvents": []map[string]any{{
				"timestamp": time.Now().UTC().UnixMilli(),
				"message":   message,
			}},
		})
	}
	lambdaSvc.SetLogSink(func(lctx context.Context, sid, acct, reg, logGroup, message string) {
		shipCWLogs(lctx, sid, acct, reg, logGroup, "arena/"+time.Now().UTC().Format("2006-01-02"), message)
	})
	ecsSvc.SetLogSink(shipCWLogs)
	go func() {
		ticker := time.NewTicker(1 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				lambdaPool.EvictIdle(ctx)
			}
		}
	}()

	scenDir := envOr("ARENA_SCENARIOS_DIR", "/app/scenarios")
	if _, err := os.Stat(scenDir); err != nil {
		scenDir = filepath.Join("..", "scenarios")
	}
	scens, err := arena.LoadScenarios(scenDir, reg)
	if err != nil {
		log.Fatalf("load scenarios: %v", err)
	}

	termHandler := terminal.NewHandler(docker, ec2Store, sm)
	termHandler.SetIAM(iamStore, eval)
	termHandler.SetSCPLookup(scpLookup)
	termHandler.SetDefaultCaller(seedCaller)
	termHandler.SetCallerResolver(func(r *http.Request, sid string) *sts.CallerIdentity {
		if c, err := r.Cookie("arena_console_ak"); err == nil && c.Value != "" {
			if id, ok := stsSvc.ResolveAccessKey(c.Value); ok && id.SessionID == sid {
				return id
			}
		}
		return seedCaller(sid)
	})

	runner := &arena.Runner{
		Exec: buildActionExecutor(gw, stsSvc, seedCaller, sm, ec2Store, docker),
		Deps: buildCheckDeps(sm, ec2Store, iamStore, eval, gw, orgsStore, ctSvc, lambdaSvc, elbv2Svc, ctTrailSvc, ecrSvc, ecsSvc, eksSvc, termHandler, seedCaller),
		OnSessionStarted: func(sess *arena.Session) string {
			ecsSvc.SetAirGapped(sess.AirGapped)
			ecsSvc.StartSession(sess.ID)
			lambdaPoller.StartSession(sess.ID)
			id := seedCaller(sess.ID)
			if id == nil {
				return fmt.Sprintf("export AWS_ENDPOINT_URL=%s AWS_DEFAULT_REGION=%s", sess.GatewayURL, sess.Regions[0])
			}
			return fmt.Sprintf("export AWS_ENDPOINT_URL=%s AWS_DEFAULT_REGION=%s AWS_ACCESS_KEY_ID=%s AWS_SECRET_ACCESS_KEY=%s",
				sess.GatewayURL, sess.Regions[0], id.AccessKeyID, id.SecretAccessKey)
		},
	}
	arenaAPI := arena.NewAPIHandler(sm, scens, runner)
	bffHandler := bff.New(bff.Deps{
		Sessions:      sm,
		Registry:      reg,
		IAMStore:      iamStore,
		STS:           stsSvc,
		EC2Store:      ec2Store,
		Gateway:       gw,
		Orgs:          orgsSvc,
		ControlTower:  ctSvc,
		Lambda:        lambdaSvc,
		ELBv2:         elbv2Svc,
		TCPProxies:    tcpProxies,
		CloudTrail:    ctTrailSvc,
		ECR:           ecrSvc,
		ECS:           ecsSvc,
		EKS:           eksSvc,
		Edge:          edgeBridge,
		Terminal:      termHandler,
		DefaultCaller: seedCaller,
	})
	imdsSrv := imds.NewServer(ec2Store, iamStore, stsSvc, func() string {
		if s := sm.Active(); s != nil {
			return s.ID
		}
		return ""
	})

	arenaSPA := newSPAHandler(envOr("ARENA_WEB_DIST", "/app/web/arena"))
	consoleSPA := newSPAHandler(envOr("CONSOLE_WEB_DIST", "/app/web/console"))

	hostRouter := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if idx := strings.IndexByte(host, ':'); idx >= 0 {
			host = host[:idx]
		}
		switch {
		case strings.HasSuffix(host, ".console.localhost"):
			if strings.HasPrefix(r.URL.Path, "/api/console/") {
				bffHandler.ServeHTTP(w, r)
				return
			}
			if r.URL.Path == "/ws/terminal/cloudshell" {
				termHandler.ServeCloudShell(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/ws/terminal/ec2/") {
				instID := strings.TrimPrefix(r.URL.Path, "/ws/terminal/ec2/")
				termHandler.ServeEC2(w, r, instID)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/ws/terminal/ssm/") {
				instID := strings.TrimPrefix(r.URL.Path, "/ws/terminal/ssm/")
				termHandler.ServeSSM(w, r, instID)
				return
			}
			consoleSPA.ServeHTTP(w, r)
		case strings.HasSuffix(host, ".alb.ingress.localhost") || strings.HasSuffix(host, ".nlb.ingress.localhost"):
			sess := sm.Active()
			if sess == nil {
				http.Error(w, "no active session", http.StatusServiceUnavailable)
				return
			}
			routerName, targetIP, port, fixedStatus, fixedBody, ok := elbv2Svc.RouteHTTP(r.Context(), sess.ID, host, r.URL.Path)
			if !ok {
				http.Error(w, "load balancer not found", http.StatusNotFound)
				return
			}
			if fixedStatus > 0 {
				w.WriteHeader(fixedStatus)
				_, _ = w.Write([]byte(fixedBody))
				return
			}
			if routerName == "" || targetIP == "" {
				http.Error(w, "load balancer target VPC router not ready", http.StatusBadGateway)
				return
			}
			stdout, stderr, code, err := docker.Exec(r.Context(), routerName, []string{
				"curl", "-sS", "-m", "5", "-X", r.Method,
				fmt.Sprintf("http://%s:%d%s", targetIP, port, r.URL.RequestURI()),
			})
			if err != nil || code != 0 {
				http.Error(w, "upstream unreachable via VPC: "+stderr, http.StatusBadGateway)
				return
			}
			_, _ = w.Write([]byte(stdout))
		case strings.HasSuffix(host, ".apigw.ingress.localhost"):
			edgeBridge.ServeAPIGW(w, r)
		case strings.HasSuffix(host, ".cf.ingress.localhost"):
			edgeBridge.ServeCloudFront(w, r)
		case strings.HasSuffix(host, ".ingress.localhost"):
			routerName, targetIP, port, ok := rec.ResolveIngressTarget(host)
			if !ok {
				http.Error(w, "ingress target not found", http.StatusNotFound)
				return
			}
			stdout, stderr, code, err := docker.Exec(r.Context(), routerName, []string{"curl", "-sS", "-m", "5", fmt.Sprintf("http://%s:%d%s", targetIP, port, r.URL.RequestURI())})
			if err != nil || code != 0 {
				http.Error(w, "upstream unreachable via VPC IGW/NACL/SG: "+stderr, http.StatusBadGateway)
				return
			}
			_, _ = w.Write([]byte(stdout))
		default:
			if strings.HasPrefix(r.URL.Path, "/api/arena/") {
				arenaAPI.ServeHTTP(w, r)
				return
			}
			arenaSPA.ServeHTTP(w, r)
		}
	})

	internalMux := http.NewServeMux()
	internalMux.HandleFunc("/internal/eks/authenticate/{session}/{cluster}/{secret}", eksSvc.HandleTokenReview)
	internalMux.HandleFunc("/internal/eks/authenticate/{session}/{cluster}", eksSvc.HandleTokenReview)
	internalMux.HandleFunc("/internal/eks/authenticate", eksSvc.HandleTokenReview)
	internalMux.HandleFunc("/internal/ecs/credentials/", ecsSvc.HandleContainerCredentials)
	internalMux.Handle("/", internalGW)

	go func() {
		log.Printf("AWS API Gateway listening on :4566")
		log.Fatal(http.ListenAndServe(":4566", gw))
	}()
	go func() {
		log.Printf("Internal VPC/EKS/ECS listener on :4568")
		log.Fatal(http.ListenAndServe(":4568", internalMux))
	}()
	go func() {
		log.Printf("IMDSv2 listener on :4569")
		log.Fatal(http.ListenAndServe(":4569", imdsSrv))
	}()
	go func() {
		log.Printf("ECR OCI v2 registry listening on :5000")
		log.Fatal(http.ListenAndServe(":5000", ecrSvc.RegistryHandler()))
	}()
	log.Printf("AWS Arena Portal & Console router listening on :8080")
	log.Fatal(http.ListenAndServe(":8080", hostRouter))
}

func newSPAHandler(dir string) http.HandlerFunc {
	absDir, _ := filepath.Abs(dir)
	root, _ := os.OpenRoot(absDir)
	return func(w http.ResponseWriter, r *http.Request) {
		rawPath := r.URL.EscapedPath()
		if decoded, err := url.PathUnescape(rawPath); err == nil {
			rawPath = decoded
		}
		for _, seg := range strings.Split(rawPath, "/") {
			if seg == ".." {
				http.Error(w, "invalid path", http.StatusBadRequest)
				return
			}
		}
		rel := strings.TrimPrefix(filepath.Clean("/"+rawPath), "/")
		if root != nil && rel != "" && rel != "." {
			if f, err := root.Open(rel); err == nil {
				st, stErr := f.Stat()
				if stErr == nil && !st.IsDir() {
					defer f.Close()
					http.ServeContent(w, r, st.Name(), st.ModTime(), f)
					return
				}
				_ = f.Close()
			}
		}
		http.ServeFile(w, r, filepath.Join(absDir, "index.html"))
	}
}

func controlTowerPath(action string) string {
	switch action {
	case "CreateLandingZone":
		return "/create-landing-zone"
	case "GetLandingZone":
		return "/get-landing-zone"
	case "ListLandingZones":
		return "/list-landing-zones"
	case "DeleteLandingZone":
		return "/delete-landing-zone"
	case "EnableControl":
		return "/enable-control"
	case "DisableControl":
		return "/disable-control"
	case "ListEnabledControls":
		return "/list-enabled-controls"
	case "GetEnabledControl":
		return "/get-enabled-control"
	case "ProvisionAccount":
		return "/provision-account"
	case "ListComplianceFindings":
		return "/list-compliance-findings"
	default:
		return "/" + strings.ToLower(action)
	}
}

func buildActionExecutor(gw *gateway.Gateway, stsSvc *sts.Service, getCaller func(string) *sts.CallerIdentity, sm *arena.SessionManager, _ *ec2cp.Store, _ dockerctl.Client) arena.ActionExecutor {
	return func(ctx context.Context, step arena.ActionStep) (map[string]any, error) {
		sess := sm.Active()
		if sess == nil {
			return nil, fmt.Errorf("no active session")
		}
		caller := getCaller(sess.ID)
		if caller == nil {
			return nil, fmt.Errorf("no caller credentials")
		}
		// Scenario setup/solution execution intentionally uses AssumeRoleInternal as a privileged harness op.
		if step.Account != "" && step.Account != caller.AccountID {
			roleARN := fmt.Sprintf("arn:aws:iam::%s:role/OrganizationAccountAccessRole", step.Account)
			assumed, err := stsSvc.AssumeRoleInternal(ctx, caller, roleARN, "arena-setup", "", "", 3600)
			if err != nil {
				return nil, fmt.Errorf("assume %s: %w", roleARN, err)
			}
			caller = assumed
		}
		reg := sess.Regions[0]
		out := map[string]any{}

		var req *http.Request
		var body []byte
		switch step.Service {
		case "s3":
			bucket := fmt.Sprint(step.Params["Bucket"])
			req, _ = http.NewRequestWithContext(ctx, http.MethodPut, "/"+bucket, http.NoBody)
		case "kms":
			b, _ := json.Marshal(step.Params)
			body = b
			req, _ = http.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(body))
			req.Header.Set("X-Amz-Target", "TrentService."+step.Action)
			req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		case "organizations":
			b, _ := json.Marshal(step.Params)
			body = b
			req, _ = http.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(body))
			req.Header.Set("X-Amz-Target", "AWSOrganizationsV20161128."+step.Action)
			req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		case "controltower":
			b, _ := json.Marshal(step.Params)
			body = b
			req, _ = http.NewRequestWithContext(ctx, http.MethodPost, controlTowerPath(step.Action), bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
		case "lambda":
			params := make(map[string]any, len(step.Params))
			for k, v := range step.Params {
				params[k] = v
			}
			if codeText, ok := params["CodeText"].(string); ok && codeText != "" {
				delete(params, "CodeText")
				fname := "index.py"
				if rt, ok := params["Runtime"].(string); ok && strings.HasPrefix(strings.ToLower(rt), "node") {
					fname = "index.mjs"
				} else if rt, ok := params["Runtime"].(string); ok && strings.HasPrefix(strings.ToLower(rt), "provided") {
					fname = "bootstrap"
				}
				var buf bytes.Buffer
				zw := zip.NewWriter(&buf)
				if fw, err := zw.Create(fname); err == nil {
					_, _ = fw.Write([]byte(codeText))
				}
				_ = zw.Close()
				params["Code"] = map[string]any{"ZipFile": base64.StdEncoding.EncodeToString(buf.Bytes())}
			}
			vpcCfg := map[string]any{}
			if sids, ok := params["SubnetIds"].(string); ok && sids != "" {
				delete(params, "SubnetIds")
				vpcCfg["SubnetIds"] = strings.Split(sids, ",")
			}
			if sgids, ok := params["SecurityGroupIds"].(string); ok && sgids != "" {
				delete(params, "SecurityGroupIds")
				vpcCfg["SecurityGroupIds"] = strings.Split(sgids, ",")
			}
			if len(vpcCfg) > 0 {
				params["VpcConfig"] = vpcCfg
			}
			path := "/2015-03-31/functions"
			method := http.MethodPost
			switch step.Action {
			case "CreateEventSourceMapping":
				path = "/2015-03-31/event-source-mappings"
			case "AddPermission":
				fn := fmt.Sprint(params["FunctionName"])
				delete(params, "FunctionName")
				path = "/2015-03-31/functions/" + url.PathEscape(fn) + "/policy"
			case "DeleteFunction":
				method = http.MethodDelete
				path = "/2015-03-31/functions/" + url.PathEscape(fmt.Sprint(params["FunctionName"]))
			}
			b, _ := json.Marshal(params)
			body = b
			req, _ = http.NewRequestWithContext(ctx, method, path, bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
		case "sqs":
			b, _ := json.Marshal(step.Params)
			body = b
			req, _ = http.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(body))
			req.Header.Set("X-Amz-Target", "AmazonSQS."+step.Action)
			req.Header.Set("Content-Type", "application/x-amz-json-1.0")
		case "dynamodb":
			b, _ := json.Marshal(step.Params)
			body = b
			req, _ = http.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(body))
			req.Header.Set("X-Amz-Target", "DynamoDB_20120810."+step.Action)
			req.Header.Set("Content-Type", "application/x-amz-json-1.0")
		case "kinesis":
			b, _ := json.Marshal(step.Params)
			body = b
			req, _ = http.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(body))
			req.Header.Set("X-Amz-Target", "Kinesis_20131202."+step.Action)
			req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		case "secretsmanager":
			b, _ := json.Marshal(step.Params)
			body = b
			req, _ = http.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(body))
			req.Header.Set("X-Amz-Target", "secretsmanager."+step.Action)
			req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		case "ssm":
			b, _ := json.Marshal(step.Params)
			body = b
			req, _ = http.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(body))
			req.Header.Set("X-Amz-Target", "AmazonSSM."+step.Action)
			req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		case "logs":
			b, _ := json.Marshal(step.Params)
			body = b
			req, _ = http.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(body))
			req.Header.Set("X-Amz-Target", "Logs_20140328."+step.Action)
			req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		case "events":
			b, _ := json.Marshal(step.Params)
			body = b
			req, _ = http.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(body))
			req.Header.Set("X-Amz-Target", "AWSEvents."+step.Action)
			req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		case "states":
			b, _ := json.Marshal(step.Params)
			body = b
			req, _ = http.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(body))
			req.Header.Set("X-Amz-Target", "AWSStepFunctions."+step.Action)
			req.Header.Set("Content-Type", "application/x-amz-json-1.0")
		case "cognito-idp":
			b, _ := json.Marshal(step.Params)
			body = b
			req, _ = http.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(body))
			req.Header.Set("X-Amz-Target", "AWSCognitoIdentityProviderService."+step.Action)
			req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		case "ecr":
			b, _ := json.Marshal(step.Params)
			body = b
			req, _ = http.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(body))
			req.Header.Set("X-Amz-Target", "AmazonEC2ContainerRegistry_V20150921."+step.Action)
			req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		case "ecs":
			b, _ := json.Marshal(step.Params)
			body = b
			req, _ = http.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(body))
			req.Header.Set("X-Amz-Target", "AmazonEC2ContainerServiceV20141113."+step.Action)
			req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		case "eks":
			params := make(map[string]any, len(step.Params))
			for k, v := range step.Params {
				params[k] = v
			}
			method := http.MethodPost
			path := "/clusters"
			switch step.Action {
			case "CreateCluster":
				path = "/clusters"
			case "DeleteCluster":
				method = http.MethodDelete
				path = "/clusters/" + url.PathEscape(fmt.Sprint(params["name"]))
			case "CreateNodegroup":
				cl := fmt.Sprint(params["clusterName"])
				delete(params, "clusterName")
				path = "/clusters/" + url.PathEscape(cl) + "/node-groups"
			case "CreateAccessEntry":
				cl := fmt.Sprint(params["clusterName"])
				delete(params, "clusterName")
				path = "/clusters/" + url.PathEscape(cl) + "/access-entries"
			case "AssociateAccessPolicy":
				cl := fmt.Sprint(params["clusterName"])
				prin := fmt.Sprint(params["principalArn"])
				delete(params, "clusterName")
				delete(params, "principalArn")
				path = "/clusters/" + url.PathEscape(cl) + "/access-entries/" + url.PathEscape(prin) + "/access-policies"
			case "DeleteAccessEntry":
				method = http.MethodDelete
				cl := fmt.Sprint(params["clusterName"])
				prin := fmt.Sprint(params["principalArn"])
				path = "/clusters/" + url.PathEscape(cl) + "/access-entries/" + url.PathEscape(prin)
			case "DisassociateAccessPolicy":
				method = http.MethodDelete
				cl := fmt.Sprint(params["clusterName"])
				prin := fmt.Sprint(params["principalArn"])
				pol := fmt.Sprint(params["policyArn"])
				path = "/clusters/" + url.PathEscape(cl) + "/access-entries/" + url.PathEscape(prin) + "/access-policies/" + url.PathEscape(pol)
			}
			b, _ := json.Marshal(params)
			body = b
			req, _ = http.NewRequestWithContext(ctx, method, path, bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
		default:
			vals := url.Values{"Action": {step.Action}}
			for k, v := range step.Params {
				vals.Set(k, fmt.Sprint(v))
			}
			body = []byte(vals.Encode())
			req, _ = http.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if strings.HasPrefix(caller.AccessKeyID, "ASIA") && caller.SessionToken != "" {
			req.Header.Set("X-Amz-Security-Token", caller.SessionToken)
		}
		gateway.SignRequestV4(req, body, caller.AccessKeyID, caller.SecretAccessKey, reg, step.Service, time.Now().UTC())
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		if rec.Code >= 400 {
			return out, fmt.Errorf("%s:%s returned %d: %s", step.Service, step.Action, rec.Code, rec.Body.String())
		}
		rawResp := rec.Body.Bytes()
		if !extractJSONFields(rawResp, out) {
			extractXMLFields(rawResp, out)
		}
		return out, nil
	}
}

func extractJSONFields(data []byte, out map[string]any) bool {
	var root map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(data), &root); err != nil {
		return false
	}
	var walk func(m map[string]any)
	walk = func(m map[string]any) {
		for k, v := range m {
			switch x := v.(type) {
			case map[string]any:
				walk(x)
			case []any:
				if len(x) > 0 {
					if fm, ok := x[0].(map[string]any); ok {
						walk(fm)
					}
				}
			case string:
				if x != "" {
					if _, exists := out[k]; !exists {
						out[k] = x
					}
				}
			}
		}
	}
	walk(root)
	return true
}

func extractXMLFields(data []byte, out map[string]any) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var curTag string
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			curTag = t.Name.Local
		case xml.CharData:
			val := strings.TrimSpace(string(t))
			if val != "" && curTag != "" {
				key := strings.ToUpper(curTag[:1]) + curTag[1:]
				if _, exists := out[key]; !exists {
					out[key] = val
				}
			}
		}
	}
}

func naclAllowsPort(acl ec2cp.NetworkAcl, egress bool, port int) bool {
	return naclAllowsRange(acl, egress, port, port)
}

func naclAllowsRange(acl ec2cp.NetworkAcl, egress bool, fromPort, toPort int) bool {
	entries := make([]ec2cp.NACLEntry, 0, len(acl.Entries))
	for _, e := range acl.Entries {
		if e.Egress == egress {
			entries = append(entries, e)
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].RuleNumber < entries[j].RuleNumber })
	for _, e := range entries {
		proto := strings.ToLower(e.Protocol)
		if proto != "-1" && proto != "all" && proto != "6" && proto != "tcp" {
			continue
		}
		covers := proto == "-1" || proto == "all" || (e.FromPort == 0 && e.ToPort == 0) || (e.FromPort <= fromPort && e.ToPort >= toPort)
		if !covers {
			continue
		}
		return strings.EqualFold(e.Action, "allow")
	}
	return false
}

func effectiveSubnetNACL(acls []ec2cp.NetworkAcl, vpcID, subnetID string) (ec2cp.NetworkAcl, bool) {
	for _, a := range acls {
		if a.VpcID == vpcID && slices.Contains(a.SubnetIDs, subnetID) {
			return a, true
		}
	}
	for _, a := range acls {
		if a.VpcID == vpcID && a.IsDefault {
			return a, true
		}
	}
	return ec2cp.NetworkAcl{}, false
}

func buildCheckDeps(sm *arena.SessionManager, ec2Store *ec2cp.Store, _ *iam.Store, eval *iam.Evaluator, gw *gateway.Gateway, orgsStore *orgs.Store, ctSvc *controltower.Service, lambdaSvc *lambda.Service, elbv2Svc *elbv2.Service, ctTrailSvc *cloudtrail.Service, ecrSvc *ecr.Service, ecsSvc *ecs.Service, eksSvc *eks.Service, termHandler *terminal.Handler, getCaller func(string) *sts.CallerIdentity) arena.CheckDeps {
	return arena.CheckDeps{
		AssertResource: func(ctx context.Context, spec arena.CheckSpec) (bool, string) {
			sess := sm.Active()
			if sess == nil {
				return false, "no active session"
			}
			kind := fmt.Sprint(spec.Params["kind"])
			expect := fmt.Sprint(spec.Params["expect"])
			acctID := fmt.Sprint(spec.Params["account_id"])
			if acctID == "" || acctID == "<nil>" {
				acctID = sess.AccountID
			}
			switch kind {
			case "sg":
				targetID := fmt.Sprint(spec.Params["id"])
				if targetID == "<nil>" {
					targetID = ""
				}
				sgs, _ := ec2cp.ListTypedByAccount[ec2cp.SecurityGroup](ctx, ec2Store, sess.ID, acctID, "sg")
				for _, g := range sgs {
					if targetID != "" && g.ID != targetID {
						continue
					}
					for _, r := range g.Ingress {
						if expect == "ingress_tcp_80" && (r.Protocol == "tcp" || r.Protocol == "6") && r.FromPort <= 80 && r.ToPort >= 80 && (r.CidrIP != "" || r.SourceSecurityGroupID != "") {
							return true, "SG " + g.ID + " allows inbound TCP/80"
						}
					}
				}
				return false, "no SG allows inbound TCP/80"
			case "nacl":
				targetID := fmt.Sprint(spec.Params["id"])
				if targetID == "<nil>" {
					targetID = ""
				}
				acls, _ := ec2cp.ListTypedByAccount[ec2cp.NetworkAcl](ctx, ec2Store, sess.ID, acctID, "nacl")
				for _, a := range acls {
					if targetID != "" && a.ID != targetID {
						continue
					}
					if expect == "egress_ephemeral" && naclAllowsRange(a, true, 1024, 65535) {
						return true, "NACL " + a.ID + " allows outbound ephemeral 1024-65535"
					}
				}
				return false, "no NACL allows outbound ephemeral 1024-65535"
			case "vpce":
				svc := fmt.Sprint(spec.Params["service"])
				rtbID := fmt.Sprint(spec.Params["route_table_id"])
				if rtbID == "<nil>" {
					rtbID = ""
				}
				vpces, _ := ec2cp.ListTypedByAccount[ec2cp.VpcEndpoint](ctx, ec2Store, sess.ID, acctID, "vpce")
				for _, v := range vpces {
					if v.ServiceName != svc || v.State != "available" {
						continue
					}
					if rtbID != "" && !slices.Contains(v.RouteTableIDs, rtbID) {
						continue
					}
					return true, "VPCE " + v.ID + " active for " + svc
				}
				return false, "no active VPCE for " + svc
			case "org_account":
				name := fmt.Sprint(spec.Params["name"])
				accts, _ := orgsStore.ListAllAccounts(ctx, sess.ID)
				for _, a := range accts {
					if a.Name == name && a.Status == "ACTIVE" {
						return true, "account " + a.ID + " (" + a.Name + ") active"
					}
				}
				return false, "org account not found: " + name
			case "org_scp":
				name := fmt.Sprint(spec.Params["name"])
				pols, _ := orgsStore.ListPolicies(ctx, sess.ID, "SERVICE_CONTROL_POLICY")
				for _, p := range pols {
					if p.PolicySummary.Name == name {
						return true, "SCP " + p.PolicySummary.ID + " exists"
					}
				}
				return false, "SCP not found: " + name
			case "ct_control":
				cid := fmt.Sprint(spec.Params["control_id"])
				enabled, _ := ctSvc.ListEnabledControls(ctx, sess.ID)
				for _, ec := range enabled {
					if ec.ControlIdentifier == cid {
						return true, "control enabled on " + ec.TargetOUID
					}
				}
				return false, "control not enabled: " + cid
			case "ct_compliance":
				cid := fmt.Sprint(spec.Params["control_id"])
				if cid == "<nil>" {
					cid = ""
				}
				findings, _ := ctSvc.EvaluateCompliance(ctx, sess.ID)
				nonCompliant := 0
				for _, f := range findings {
					if (cid == "" || f.ControlIdentifier == cid) && f.Status == "NON_COMPLIANT" {
						nonCompliant++
					}
				}
				if nonCompliant == 0 {
					return true, "all governed resources COMPLIANT"
				}
				return false, fmt.Sprintf("%d NON_COMPLIANT finding(s)", nonCompliant)
			case "alb_target_health":
				tgARN := fmt.Sprint(spec.Params["target_group_arn"])
				tgName := fmt.Sprint(spec.Params["target_group_name"])
				if tgARN == "<nil>" {
					tgARN = ""
				}
				if tgName == "<nil>" {
					tgName = ""
				}
				tgs, _ := elbv2.ListByAccount[elbv2.TargetGroup](ctx, elbv2Svc.Store(), sess.ID, acctID, "tg")
				for _, tg := range tgs {
					if (tgARN != "" && tg.ARN != tgARN) || (tgName != "" && tg.Name != tgName) {
						continue
					}
					hs := elbv2Svc.EvaluateTargetHealth(ctx, sess.ID, tg)
					for _, h := range hs {
						if h.State == "healthy" {
							return true, fmt.Sprintf("target %s healthy in %s", h.TargetID, tg.Name)
						}
					}
					if len(hs) > 0 {
						return false, fmt.Sprintf("target %s unhealthy: %s (%s)", hs[0].TargetID, hs[0].Reason, hs[0].Description)
					}
					return false, "target group " + tg.Name + " has no registered targets"
				}
				return false, "target group not found"
			case "lambda_event_source":
				fnName := fmt.Sprint(spec.Params["function_name"])
				esms, _ := lambdaSvc.Store().ListEventSources(ctx, sess.ID, acctID)
				for _, e := range esms {
					if (fnName == "" || fnName == "<nil>" || e.FunctionName == fnName) && e.State == "Enabled" {
						return true, "event source mapping enabled: " + e.UUID
					}
				}
				return false, "no enabled event source mapping for " + fnName
			case "ssm_ready":
				instID := fmt.Sprint(spec.Params["instance_id"])
				if instID == "" || instID == "<nil>" {
					return false, "missing instance_id"
				}
				st, msg := termHandler.CheckSSMReadiness(ctx, sess.ID, acctID, instID)
				if st == http.StatusOK {
					return true, "SSM Session Manager ready for " + instID
				}
				return false, msg
			case "cloudtrail_audit":
				svcF := fmt.Sprint(spec.Params["service"])
				actF := fmt.Sprint(spec.Params["action"])
				if svcF == "<nil>" {
					svcF = ""
				}
				if actF == "<nil>" {
					actF = ""
				}
				evs, err := ctTrailSvc.QueryAuditEvents(ctx, sess.ID, acctID, svcF, actF, "", 10)
				if err != nil {
					return false, err.Error()
				}
				if len(evs) > 0 {
					return true, fmt.Sprintf("found %d audit event(s)", len(evs))
				}
				return false, "no matching CloudTrail audit event found"
			case "secret":
				name := fmt.Sprint(spec.Params["name"])
				caller := getCaller(sess.ID)
				if caller == nil {
					return false, "no caller"
				}
				raw, _ := json.Marshal(map[string]string{"SecretId": name})
				req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(raw))
				req.Header.Set("X-Amz-Target", "secretsmanager.DescribeSecret")
				req.Header.Set("Content-Type", "application/x-amz-json-1.1")
				gateway.SignRequestV4(req, raw, caller.AccessKeyID, caller.SecretAccessKey, sess.Regions[0], "secretsmanager", time.Now().UTC())
				rr := httptest.NewRecorder()
				gw.ServeHTTP(rr, req)
				if rr.Code == http.StatusOK {
					return true, "secret exists: " + name
				}
				return false, fmt.Sprintf("secret %s returned HTTP %d", name, rr.Code)
			case "ecr:repository":
				repo := fmt.Sprint(spec.Params["name"])
				if _, ok, _ := ecrSvc.Store().GetRepo(ctx, sess.ID, acctID, sess.Regions[0], repo); ok {
					return true, "ECR repository exists: " + repo
				}
				return false, "ECR repository not found: " + repo
			case "ecr:image":
				repo := fmt.Sprint(spec.Params["repository_name"])
				tag := fmt.Sprint(spec.Params["tag"])
				if d, _, ok, _ := ecrSvc.Store().LookupImageDigestByTag(ctx, sess.ID, acctID, sess.Regions[0], repo, tag); ok {
					return true, fmt.Sprintf("image %s:%s (%s) found", repo, tag, d)
				}
				return false, fmt.Sprintf("image %s:%s not found", repo, tag)
			case "ecs:cluster":
				name := fmt.Sprint(spec.Params["name"])
				arn := fmt.Sprintf("arn:aws:ecs:%s:%s:cluster/%s", sess.Regions[0], acctID, name)
				var cl ecs.Cluster
				if ok, _ := ecsSvc.Store().Get(ctx, sess.ID, "cluster", arn, &cl); ok {
					return true, "ECS cluster active: " + name
				}
				return false, "ECS cluster not found: " + name
			case "ecs:service":
				clName := fmt.Sprint(spec.Params["cluster"])
				svName := fmt.Sprint(spec.Params["service"])
				arn := fmt.Sprintf("arn:aws:ecs:%s:%s:service/%s/%s", sess.Regions[0], acctID, clName, svName)
				var sv ecs.ServiceDef
				if ok, _ := ecsSvc.Store().Get(ctx, sess.ID, "service", arn, &sv); !ok {
					return false, "ECS service not found: " + svName
				}
				tasks, _ := ecsSvc.Store().ListTasks(ctx, sess.ID, acctID)
				running := 0
				for _, t := range tasks {
					if t.ClusterArn == sv.ClusterArn && t.ServiceName == svName && t.LastStatus == "RUNNING" {
						running++
					}
				}
				if running >= 1 {
					return true, fmt.Sprintf("ECS service %s has %d running task(s)", svName, running)
				}
				return false, fmt.Sprintf("ECS service %s has 0 running tasks", svName)
			case "eks:cluster":
				name := fmt.Sprint(spec.Params["name"])
				cl, ok, _ := eksSvc.Store().GetCluster(ctx, sess.ID, name)
				if ok && cl.Status == "ACTIVE" {
					return true, "EKS cluster ACTIVE: " + name
				}
				return false, "EKS cluster not ACTIVE: " + name
			case "eks:access_entry":
				clName := fmt.Sprint(spec.Params["cluster"])
				prin := fmt.Sprint(spec.Params["principal_arn"])
				wantPol := fmt.Sprint(spec.Params["policy_arn"])
				if wantPol == "<nil>" {
					wantPol = ""
				}
				entries, _ := eks.ListTyped[eks.AccessEntry](ctx, eksSvc.Store(), sess.ID, acctID, "access_entry")
				found := false
				for _, e := range entries {
					if e.ClusterName == clName && e.PrincipalArn == prin {
						found = true
						break
					}
				}
				if !found {
					return false, "EKS access entry not found for " + prin
				}
				if wantPol != "" {
					pols, _ := eks.ListTyped[eks.AssociatedAccessPolicy](ctx, eksSvc.Store(), sess.ID, acctID, "access_policy")
					for _, ap := range pols {
						if ap.ClusterName == clName && ap.PrincipalArn == prin && ap.PolicyArn == wantPol {
							return true, fmt.Sprintf("EKS access entry %s has policy %s", prin, wantPol)
						}
					}
					return false, "EKS access entry missing policy " + wantPol
				}
				return true, "EKS access entry exists for " + prin
			}
			return false, "unrecognized resource assertion"
		},
		SimulateIAM: func(ctx context.Context, spec arena.CheckSpec) (bool, string) {
			sess := sm.Active()
			if sess == nil {
				return false, "no active session"
			}
			acctID := fmt.Sprint(spec.Params["account_id"])
			if acctID == "" || acctID == "<nil>" {
				acctID = sess.AccountID
			}
			prin := fmt.Sprint(spec.Params["principal_arn"])
			if prin == "" || prin == "<nil>" {
				prin = sess.StartingPrincipalARN
			}
			action := fmt.Sprint(spec.Params["action"])
			viaVPCE, _ := spec.Params["via_vpce"].(bool)
			sourceVpce := fmt.Sprint(spec.Params["source_vpce"])
			if sourceVpce == "<nil>" {
				sourceVpce = ""
			}
			if viaVPCE && sourceVpce == "" {
				svcPrefix, _, _ := strings.Cut(action, ":")
				vpces, _ := ec2cp.ListTypedByAccount[ec2cp.VpcEndpoint](ctx, ec2Store, sess.ID, acctID, "vpce")
				for _, v := range vpces {
					if v.State == "available" && strings.HasSuffix(v.ServiceName, "."+svcPrefix) {
						sourceVpce = v.ID
						break
					}
				}
				if sourceVpce == "" {
					return false, "no active VPC endpoint for service " + svcPrefix
				}
			}
			mgmtAcct, scpLevels, err := orgsStore.ResolveSCPChain(ctx, sess.ID, acctID)
			if err != nil {
				return false, "failed resolving SCP chain: " + err.Error()
			}
			region := fmt.Sprint(spec.Params["region"])
			if region == "" || region == "<nil>" {
				region = sess.Regions[0]
			}
			dec := eval.Evaluate(ctx, sess.ID, iam.EvalRequest{
				AccountID:           acctID,
				ManagementAccountID: mgmtAcct,
				PrincipalARN:        prin,
				Action:              action,
				Resource:            fmt.Sprint(spec.Params["resource"]),
				Context:             map[string]string{"aws:RequestedRegion": region},
				SourceVpce:          sourceVpce,
				ViaVPCE:             viaVPCE,
				SCPLevels:           scpLevels,
			})
			return dec.Allowed, dec.MatchedSource + ": " + dec.Reason
		},
		ProbeVPC: func(ctx context.Context, spec arena.CheckSpec) (bool, string) {
			sess := sm.Active()
			if sess == nil {
				return false, "no active session"
			}
			acctID := fmt.Sprint(spec.Params["account_id"])
			if acctID == "" || acctID == "<nil>" {
				acctID = sess.AccountID
			}
			targetID := fmt.Sprint(spec.Params["instance_id"])
			if targetID == "<nil>" {
				targetID = ""
			}
			port := 80
			if p, err := strconv.Atoi(fmt.Sprint(spec.Params["port"])); err == nil && p > 0 {
				port = p
			}
			var inst ec2cp.Instance
			if targetID == "" {
				return false, "missing instance_id"
			}
			if ok, _ := ec2Store.Get(ctx, sess.ID, "instance", targetID, &inst); !ok || inst.State != "running" || inst.PublicIP == "" {
				return false, "instance not running with public IP"
			}
			igws, _ := ec2cp.ListTypedByAccount[ec2cp.InternetGateway](ctx, ec2Store, sess.ID, acctID, "igw")
			hasIGW := false
			for _, g := range igws {
				if g.VpcID == inst.VpcID {
					hasIGW = true
					break
				}
			}
			if !hasIGW {
				return false, "VPC has no attached Internet Gateway"
			}
			sgs, _ := ec2cp.ListTypedByAccount[ec2cp.SecurityGroup](ctx, ec2Store, sess.ID, acctID, "sg")
			sgOK := false
			for _, g := range sgs {
				if !slices.Contains(inst.SecurityGroupIDs, g.ID) {
					continue
				}
				for _, r := range g.Ingress {
					if (r.Protocol == "tcp" || r.Protocol == "6" || r.Protocol == "-1") && ((r.FromPort == 0 && r.ToPort == 0) || (r.FromPort <= port && r.ToPort >= port)) && (r.CidrIP != "" || r.SourceSecurityGroupID != "") {
						sgOK = true
					}
				}
			}
			if !sgOK {
				return false, fmt.Sprintf("attached SG blocks inbound TCP/%d", port)
			}
			acls, _ := ec2cp.ListTypedByAccount[ec2cp.NetworkAcl](ctx, ec2Store, sess.ID, acctID, "nacl")
			if acl, ok := effectiveSubnetNACL(acls, inst.VpcID, inst.SubnetID); ok {
				if !naclAllowsPort(acl, false, port) {
					return false, fmt.Sprintf("NACL %s blocks inbound TCP/%d", acl.ID, port)
				}
				if !naclAllowsRange(acl, true, 1024, 65535) {
					return false, fmt.Sprintf("NACL %s blocks outbound ephemeral 1024-65535", acl.ID)
				}
			}
			return true, fmt.Sprintf("probe OK for %s (%s:%d)", inst.ID, inst.PublicIP, port)
		},
		AssertKMS: func(ctx context.Context, spec arena.CheckSpec) (bool, string) {
			sess := sm.Active()
			if sess == nil {
				return false, "no active session"
			}
			caller := getCaller(sess.ID)
			if caller == nil {
				return false, "no caller"
			}
			keyID := fmt.Sprint(spec.Params["key_id"])
			encBody, _ := json.Marshal(map[string]string{"KeyId": keyID, "Plaintext": base64.StdEncoding.EncodeToString([]byte("arena"))})
			encReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(encBody))
			encReq.Header.Set("X-Amz-Target", "TrentService.Encrypt")
			encReq.Header.Set("Content-Type", "application/x-amz-json-1.1")
			gateway.SignRequestV4(encReq, encBody, caller.AccessKeyID, caller.SecretAccessKey, sess.Regions[0], "kms", time.Now().UTC())
			encRec := httptest.NewRecorder()
			gw.ServeHTTP(encRec, encReq)
			if encRec.Code != http.StatusOK {
				return false, fmt.Sprintf("Encrypt HTTP %d", encRec.Code)
			}
			var encOut struct {
				CiphertextBlob string `json:"CiphertextBlob"`
			}
			if err := json.Unmarshal(encRec.Body.Bytes(), &encOut); err != nil || encOut.CiphertextBlob == "" {
				return false, "Encrypt missing CiphertextBlob"
			}
			decBody, _ := json.Marshal(map[string]string{"CiphertextBlob": encOut.CiphertextBlob})
			decReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(decBody))
			decReq.Header.Set("X-Amz-Target", "TrentService.Decrypt")
			decReq.Header.Set("Content-Type", "application/x-amz-json-1.1")
			gateway.SignRequestV4(decReq, decBody, caller.AccessKeyID, caller.SecretAccessKey, sess.Regions[0], "kms", time.Now().UTC())
			decRec := httptest.NewRecorder()
			gw.ServeHTTP(decRec, decReq)
			if decRec.Code != http.StatusOK {
				return false, fmt.Sprintf("Decrypt HTTP %d", decRec.Code)
			}
			var decOut struct {
				Plaintext string `json:"Plaintext"`
			}
			if err := json.Unmarshal(decRec.Body.Bytes(), &decOut); err != nil {
				return false, "Decrypt bad JSON"
			}
			raw, err := base64.StdEncoding.DecodeString(decOut.Plaintext)
			if err != nil || string(raw) != "arena" {
				return false, "Decrypt plaintext mismatch"
			}
			return true, "KMS Encrypt/Decrypt round-trip OK"
		},
		ResolveDNS: func(ctx context.Context, spec arena.CheckSpec) (bool, string) {
			sess := sm.Active()
			if sess == nil {
				return false, "no active session"
			}
			host := fmt.Sprint(spec.Params["hostname"])
			vpces, _ := ec2cp.ListTyped[ec2cp.VpcEndpoint](ctx, ec2Store, sess.ID, "vpce")
			for _, v := range vpces {
				if v.State != "available" {
					continue
				}
				if v.Type == "Interface" && !v.PrivateDNSEnabled {
					continue
				}
				if v.Type == "Gateway" && len(v.RouteTableIDs) == 0 {
					continue
				}
				for _, fqdn := range reconciler.VPCEServicePrivateDNS(v.ServiceName, v.Region) {
					if host == fqdn || strings.HasSuffix(host, "."+fqdn) {
						return true, host + " -> " + v.ID
					}
				}
			}
			return false, "no private DNS endpoint for " + host
		},
		InvokeLambda: func(ctx context.Context, spec arena.CheckSpec) (bool, string) {
			sess := sm.Active()
			if sess == nil {
				return false, "no active session"
			}
			acctID := fmt.Sprint(spec.Params["account_id"])
			if acctID == "" || acctID == "<nil>" {
				acctID = sess.AccountID
			}
			fnName := fmt.Sprint(spec.Params["function_name"])
			payloadStr := "{}"
			if p, ok := spec.Params["payload"].(string); ok && p != "" {
				payloadStr = p
			}
			res, err := lambdaSvc.Invoke(ctx, sess.ID, acctID, sess.Regions[0], fnName, []byte(payloadStr), "RequestResponse", "Tail")
			if err != nil {
				return false, "lambda invoke error: " + err.Error()
			}
			if expectNoErr, _ := spec.Params["expect_no_error"].(bool); expectNoErr && res.FunctionError != "" {
				return false, fmt.Sprintf("lambda returned FunctionError %s: %s", res.FunctionError, string(res.Payload))
			}
			if expectContains, ok := spec.Params["expect_contains"].(string); ok && expectContains != "" {
				if !strings.Contains(string(res.Payload), expectContains) {
					return false, fmt.Sprintf("payload %q does not contain %q", string(res.Payload), expectContains)
				}
			}
			return true, fmt.Sprintf("lambda %s invoked OK (%d)", fnName, res.StatusCode)
		},
		ExecEC2: func(context.Context, arena.CheckSpec) (bool, string) {
			return false, "exec check not configured"
		},
	}
}
