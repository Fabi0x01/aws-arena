package main

import (
	"bytes"
	"context"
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
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/bff"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/doctor"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/imds"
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

	rec := reconciler.New(docker, ec2Store, reconciler.Config{
		RouterImage:         envOr("ARENA_ROUTER_IMAGE", "aws-arena/vpc-router:local"),
		EC2AL2023Image:      envOr("ARENA_EC2_AL2023_IMAGE", "aws-arena/ec2-al2023:local"),
		EC2UbuntuImage:      envOr("ARENA_EC2_UBUNTU_IMAGE", "aws-arena/ec2-ubuntu:local"),
		GatewayInternalAddr: envOr("ARENA_INTERNAL_GW", "aws-arena-core:4568"),
	})

	defaultCallers := make(map[string]*sts.CallerIdentity)
	sm := arena.NewSessionManager(store, docker, emu, rec.TeardownSession)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if n, err := sm.SweepOrphans(ctx); err == nil && n > 0 {
		log.Printf("swept %d orphan session Docker resources", n)
	}
	rec.Start(ctx, ec2Svc.Events())

	gw := gateway.New(gateway.Config{TrustInternalVPCE: false}, sm, stsSvc, iamSvc, iamStore, eval, emu, store, map[string]gateway.ServiceHandler{
		"ec2": ec2Svc,
	})
	internalGW := gateway.New(gateway.Config{TrustInternalVPCE: true}, sm, stsSvc, iamSvc, iamStore, eval, emu, store, map[string]gateway.ServiceHandler{
		"ec2": ec2Svc,
	})

	seedCaller := func(sid string) *sts.CallerIdentity {
		if id, ok := defaultCallers[sid]; ok {
			return id
		}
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
		defaultCallers[sid] = id
		return id
	}

	scenDir := envOr("ARENA_SCENARIOS_DIR", "/app/scenarios/m1")
	if _, err := os.Stat(scenDir); err != nil {
		scenDir = filepath.Join("..", "scenarios", "m1")
	}
	scens, err := arena.LoadScenarios(scenDir, reg)
	if err != nil {
		log.Fatalf("load scenarios: %v", err)
	}

	runner := &arena.Runner{
		Exec: buildActionExecutor(gw, seedCaller, sm, ec2Store, docker),
		Deps: buildCheckDeps(sm, ec2Store, iamStore, eval, gw, seedCaller),
		OnSessionStarted: func(sess *arena.Session) string {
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
		DefaultCaller: seedCaller,
	})
	termHandler := terminal.NewHandler(docker, ec2Store, sm)
	imdsSrv := imds.NewServer(ec2Store, iamStore, stsSvc, func() string {
		if s := sm.Active(); s != nil {
			return s.ID
		}
		return ""
	})

	arenaDist := envOr("ARENA_WEB_DIST", "/app/web/arena")
	consoleDist := envOr("CONSOLE_WEB_DIST", "/app/web/console")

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
			serveSPA(consoleDist, w, r)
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
			serveSPA(arenaDist, w, r)
		}
	})

	go func() {
		log.Printf("AWS API Gateway listening on :4566")
		log.Fatal(http.ListenAndServe(":4566", gw))
	}()
	go func() {
		log.Printf("Internal VPC Gateway listening on :4568")
		log.Fatal(http.ListenAndServe(":4568", internalGW))
	}()
	go func() {
		log.Printf("IMDSv2 listener on :4569")
		log.Fatal(http.ListenAndServe(":4569", imdsSrv))
	}()
	log.Printf("AWS Arena Portal & Console router listening on :8080")
	log.Fatal(http.ListenAndServe(":8080", hostRouter))
}

func serveSPA(dir string, w http.ResponseWriter, r *http.Request) {
	clean := filepath.Clean(strings.TrimPrefix(r.URL.Path, "/"))
	full := filepath.Join(dir, clean)
	if st, err := os.Stat(full); err == nil && !st.IsDir() {
		http.ServeFile(w, r, full)
		return
	}
	http.ServeFile(w, r, filepath.Join(dir, "index.html"))
}

func buildActionExecutor(gw *gateway.Gateway, getCaller func(string) *sts.CallerIdentity, sm *arena.SessionManager, _ *ec2cp.Store, _ dockerctl.Client) arena.ActionExecutor {
	return func(ctx context.Context, step arena.ActionStep) (map[string]any, error) {
		sess := sm.Active()
		if sess == nil {
			return nil, fmt.Errorf("no active session")
		}
		caller := getCaller(sess.ID)
		if caller == nil {
			return nil, fmt.Errorf("no caller credentials")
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
		default:
			vals := url.Values{"Action": {step.Action}}
			for k, v := range step.Params {
				vals.Set(k, fmt.Sprint(v))
			}
			body = []byte(vals.Encode())
			req, _ = http.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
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

func buildCheckDeps(sm *arena.SessionManager, ec2Store *ec2cp.Store, _ *iam.Store, eval *iam.Evaluator, gw *gateway.Gateway, getCaller func(string) *sts.CallerIdentity) arena.CheckDeps {
	return arena.CheckDeps{
		AssertResource: func(ctx context.Context, spec arena.CheckSpec) (bool, string) {
			sess := sm.Active()
			if sess == nil {
				return false, "no active session"
			}
			kind := fmt.Sprint(spec.Params["kind"])
			expect := fmt.Sprint(spec.Params["expect"])
			switch kind {
			case "sg":
				targetID := fmt.Sprint(spec.Params["id"])
				if targetID == "<nil>" {
					targetID = ""
				}
				sgs, _ := ec2cp.ListTyped[ec2cp.SecurityGroup](ctx, ec2Store, sess.ID, "sg")
				for _, g := range sgs {
					if targetID != "" && g.ID != targetID {
						continue
					}
					for _, r := range g.Ingress {
						if expect == "ingress_tcp_80" && (r.Protocol == "tcp" || r.Protocol == "6") && r.FromPort <= 80 && r.ToPort >= 80 {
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
				acls, _ := ec2cp.ListTyped[ec2cp.NetworkAcl](ctx, ec2Store, sess.ID, "nacl")
				for _, a := range acls {
					if targetID != "" && a.ID != targetID {
						continue
					}
					for _, e := range a.Entries {
						if expect == "egress_ephemeral" && e.Egress && e.Action == "allow" && e.FromPort <= 1024 && e.ToPort >= 65535 {
							return true, "NACL " + a.ID + " allows outbound ephemeral 1024-65535"
						}
					}
				}
				return false, "no NACL allows outbound ephemeral 1024-65535"
			case "vpce":
				svc := fmt.Sprint(spec.Params["service"])
				rtbID := fmt.Sprint(spec.Params["route_table_id"])
				if rtbID == "<nil>" {
					rtbID = ""
				}
				vpces, _ := ec2cp.ListTyped[ec2cp.VpcEndpoint](ctx, ec2Store, sess.ID, "vpce")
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
			}
			return false, "unrecognized resource assertion"
		},
		SimulateIAM: func(ctx context.Context, spec arena.CheckSpec) (bool, string) {
			sess := sm.Active()
			if sess == nil {
				return false, "no active session"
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
				vpces, _ := ec2cp.ListTyped[ec2cp.VpcEndpoint](ctx, ec2Store, sess.ID, "vpce")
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
			dec := eval.Evaluate(ctx, sess.ID, iam.EvalRequest{
				AccountID:    sess.AccountID,
				PrincipalARN: prin,
				Action:       action,
				Resource:     fmt.Sprint(spec.Params["resource"]),
				SourceVpce:   sourceVpce,
				ViaVPCE:      viaVPCE,
			})
			return dec.Allowed, dec.MatchedSource + ": " + dec.Reason
		},
		ProbeVPC: func(ctx context.Context, spec arena.CheckSpec) (bool, string) {
			sess := sm.Active()
			if sess == nil {
				return false, "no active session"
			}
			insts, _ := ec2cp.ListTyped[ec2cp.Instance](ctx, ec2Store, sess.ID, "instance")
			for _, i := range insts {
				if i.State == "running" && i.PublicIP != "" {
					sgs, _ := ec2cp.ListTyped[ec2cp.SecurityGroup](ctx, ec2Store, sess.ID, "sg")
					sgOK := false
					for _, g := range sgs {
						for _, r := range g.Ingress {
							if (r.Protocol == "tcp" || r.Protocol == "6") && r.FromPort <= 80 && r.ToPort >= 80 {
								sgOK = true
							}
						}
					}
					if sgOK {
						return true, "probe OK for " + i.PublicIP
					}
				}
			}
			return false, "probe blocked by SG/NACL"
		},
		AssertKMS: func(ctx context.Context, spec arena.CheckSpec) (bool, string) {
			sess := sm.Active()
			caller := getCaller(sess.ID)
			if caller == nil {
				return false, "no caller"
			}
			body, _ := json.Marshal(map[string]string{"KeyId": fmt.Sprint(spec.Params["key_id"]), "Plaintext": "YXJlbmE="})
			req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(body))
			req.Header.Set("X-Amz-Target", "TrentService.Encrypt")
			req.Header.Set("Content-Type", "application/x-amz-json-1.1")
			gateway.SignRequestV4(req, body, caller.AccessKeyID, caller.SecretAccessKey, sess.Regions[0], "kms", time.Now().UTC())
			rec := httptest.NewRecorder()
			gw.ServeHTTP(rec, req)
			return rec.Code == http.StatusOK, fmt.Sprintf("HTTP %d", rec.Code)
		},
		ResolveDNS: func(ctx context.Context, spec arena.CheckSpec) (bool, string) {
			sess := sm.Active()
			if sess == nil {
				return false, "no active session"
			}
			host := fmt.Sprint(spec.Params["hostname"])
			vpces, _ := ec2cp.ListTyped[ec2cp.VpcEndpoint](ctx, ec2Store, sess.ID, "vpce")
			for _, v := range vpces {
				parts := strings.Split(v.ServiceName, ".")
				if strings.HasPrefix(host, parts[len(parts)-1]+".") {
					return true, host + " -> " + v.ID
				}
			}
			return false, "no private DNS endpoint for " + host
		},
		ExecEC2: func(context.Context, arena.CheckSpec) (bool, string) {
			return false, "exec check not configured"
		},
	}
}
