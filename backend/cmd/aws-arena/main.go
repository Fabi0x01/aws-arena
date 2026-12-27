package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/accessanalyzer"
	"github.com/Fabi0x01/aws-arena/backend/internal/appconfig"
	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/autoscaling"
	"github.com/Fabi0x01/aws-arena/backend/internal/avp"
	"github.com/Fabi0x01/aws-arena/backend/internal/backup"
	"github.com/Fabi0x01/aws-arena/backend/internal/bedrock"
	"github.com/Fabi0x01/aws-arena/backend/internal/bff"
	"github.com/Fabi0x01/aws-arena/backend/internal/billing"
	"github.com/Fabi0x01/aws-arena/backend/internal/bridge"
	"github.com/Fabi0x01/aws-arena/backend/internal/cfn"
	"github.com/Fabi0x01/aws-arena/backend/internal/cicd"
	"github.com/Fabi0x01/aws-arena/backend/internal/cloudhsmv2"
	"github.com/Fabi0x01/aws-arena/backend/internal/cloudmap"
	"github.com/Fabi0x01/aws-arena/backend/internal/cloudtrail"
	"github.com/Fabi0x01/aws-arena/backend/internal/cognito"
	configsvc "github.com/Fabi0x01/aws-arena/backend/internal/config"
	"github.com/Fabi0x01/aws-arena/backend/internal/controltower"
	"github.com/Fabi0x01/aws-arena/backend/internal/datasync"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dms"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/doctor"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/ecr"
	"github.com/Fabi0x01/aws-arena/backend/internal/ecs"
	"github.com/Fabi0x01/aws-arena/backend/internal/edge"
	"github.com/Fabi0x01/aws-arena/backend/internal/efsmt"
	"github.com/Fabi0x01/aws-arena/backend/internal/eks"
	"github.com/Fabi0x01/aws-arena/backend/internal/elasticache"
	"github.com/Fabi0x01/aws-arena/backend/internal/elasticbeanstalk"
	"github.com/Fabi0x01/aws-arena/backend/internal/elbv2"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/events"
	"github.com/Fabi0x01/aws-arena/backend/internal/extraservices"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/globalaccelerator"
	"github.com/Fabi0x01/aws-arena/backend/internal/glue"
	"github.com/Fabi0x01/aws-arena/backend/internal/heavydata"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/imds"
	"github.com/Fabi0x01/aws-arena/backend/internal/iot"
	"github.com/Fabi0x01/aws-arena/backend/internal/lakeformation"
	"github.com/Fabi0x01/aws-arena/backend/internal/lambda"
	"github.com/Fabi0x01/aws-arena/backend/internal/localguard"
	"github.com/Fabi0x01/aws-arena/backend/internal/networkfirewall"
	"github.com/Fabi0x01/aws-arena/backend/internal/observability"
	"github.com/Fabi0x01/aws-arena/backend/internal/orgs"
	"github.com/Fabi0x01/aws-arena/backend/internal/pipes"
	"github.com/Fabi0x01/aws-arena/backend/internal/ram"
	"github.com/Fabi0x01/aws-arena/backend/internal/rds"
	"github.com/Fabi0x01/aws-arena/backend/internal/reconciler"
	"github.com/Fabi0x01/aws-arena/backend/internal/redshift"
	"github.com/Fabi0x01/aws-arena/backend/internal/registry"
	"github.com/Fabi0x01/aws-arena/backend/internal/resgroups"
	"github.com/Fabi0x01/aws-arena/backend/internal/route53"
	"github.com/Fabi0x01/aws-arena/backend/internal/securityhub"
	"github.com/Fabi0x01/aws-arena/backend/internal/servicecatalog"
	"github.com/Fabi0x01/aws-arena/backend/internal/sfn"
	"github.com/Fabi0x01/aws-arena/backend/internal/ssm"
	"github.com/Fabi0x01/aws-arena/backend/internal/sso"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
	"github.com/Fabi0x01/aws-arena/backend/internal/study"
	"github.com/Fabi0x01/aws-arena/backend/internal/terminal"
	"github.com/Fabi0x01/aws-arena/backend/internal/transfer"
	"github.com/Fabi0x01/aws-arena/backend/internal/wafassoc"
)

type multiReadCloser struct {
	io.Reader
	io.Closer
}

type statusRecorder struct {
	http.ResponseWriter
	code int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.code = code
	sr.ResponseWriter.WriteHeader(code)
}

func (sr *statusRecorder) Unwrap() http.ResponseWriter {
	return sr.ResponseWriter
}

func (sr *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := sr.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, http.ErrNotSupported
}

func (sr *statusRecorder) Flush() {
	if f, ok := sr.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func envOr(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func resolveBindAddr(bindHost, addrOrPort string) string {
	addrOrPort = strings.TrimSpace(addrOrPort)
	if strings.HasPrefix(addrOrPort, ":") {
		host := strings.TrimSpace(bindHost)
		if host == "" {
			host = "127.0.0.1"
		}
		return net.JoinHostPort(host, strings.TrimPrefix(addrOrPort, ":"))
	}
	return addrOrPort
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
	emu := emulator.NewManager(docker, envOr("ARENA_EMULATOR_IMAGE", "floci/floci:2.7.0"))
	emu.SetNetwork(envOr("ARENA_MGMT_NETWORK", "aws-arena-mgmt"))
	emu.SetDuckImage(envOr("ARENA_DUCK_IMAGE", "floci/floci-duck:1.2.0"))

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

	bindHost := envOr("ARENA_BIND_ADDR", "127.0.0.1")

	dbPath := envOr("ARENA_DB_PATH", "./data/aws_arena.db")
	store, err := db.Open(dbPath)
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer store.Close()
	auditWriter := gateway.NewAuditWriter(store)
	eventBroker := events.NewBroker()
	var gdSvc *observability.GuardDutyService
	auditWriter.SetOnAudit(func(ev gateway.AuditEvent) {
		eventBroker.PublishAudit(events.AuditEvent{
			SessionID:     ev.SessionID,
			AccountID:     ev.AccountID,
			Region:        ev.Region,
			Service:       ev.Service,
			Action:        ev.Action,
			PrincipalARN:  ev.PrincipalARN,
			SourceIP:      ev.SourceIP,
			SourceVpce:    ev.SourceVpce,
			Allowed:       ev.Allowed,
			ErrorCode:     ev.ErrorCode,
			DenyReason:    ev.DenyReason,
			MatchedSource: ev.MatchedSource,
			ResourceARNs:  ev.ResourceARNs,
			Timestamp:     ev.Timestamp.UTC().Format(time.RFC3339),
		})
		if gdSvc != nil && (ev.Service == "iam" || ev.Service == "sts" || ev.Service == "s3" || ev.Service == "kms" || ev.Service == "secretsmanager" || ev.Service == "cloudtrail") {
			op := ev.Action
			if _, after, ok := strings.Cut(ev.Action, ":"); ok {
				op = after
			}
			gdSvc.AnalyzeAuditEvent(context.Background(), ev.SessionID, ev.AccountID, ev.Region, ev.PrincipalARN, ev.Service, op, ev.Allowed)
		}
	})
	defer func() {
		drainCtx, drainCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer drainCancel()
		if err := auditWriter.Close(drainCtx); err != nil {
			log.Printf("audit writer close timed out: %v", err)
		}
	}()

	iamStore := iam.NewStore(store)
	eval := iam.NewEvaluator(iamStore)
	iamSvc := iam.NewService(iamStore, eval)
	stsSvc := sts.NewService(store, iamStore, eval)
	ec2Store := ec2cp.NewStore(store)
	ec2Svc := ec2cp.NewService(ec2Store, iamStore, eval, docker.HostBridgeCIDRs)
	orgsStore := orgs.NewStore(store)
	orgsSvc := orgs.NewService(orgsStore, eval)
	ctSvc := controltower.NewService(store, orgsSvc, ec2Store)
	ctSvc.SetIAMStore(iamStore)
	ctSvc.SetAccountWarmHook(func(wctx context.Context, sid, acctID, region string) {
		_, _ = emu.Ensure(wctx, sid, acctID, region)
	})

	rec := reconciler.New(docker, ec2Store, reconciler.Config{
		RouterImage:         envOr("ARENA_ROUTER_IMAGE", "aws-arena/vpc-router:local"),
		EC2AL2023Image:      envOr("ARENA_EC2_AL2023_IMAGE", "aws-arena/ec2-al2023:local"),
		EC2UbuntuImage:      envOr("ARENA_EC2_UBUNTU_IMAGE", "aws-arena/ec2-ubuntu:local"),
		GatewayInternalAddr: envOr("ARENA_INTERNAL_GW", "aws-arena-core:4568"),
	})
	ec2Svc.SetRebootHook(rec.RebootInstance)
	ec2Svc.SetConsoleOutputHook(rec.GetInstanceConsoleOutput)
	ec2Svc.SetCreateImageHook(rec.CreateImageFromInstance)
	ec2Svc.SetRemoveImageHook(rec.RemoveImage)
	ec2Svc.SetVolumeEnsureHook(rec.EnsureEBSVolume)
	ec2Svc.SetVolumeRemoveHook(rec.RemoveEBSVolume)
	ec2Svc.SetSnapshotCreateHook(rec.CreateEBSSnapshot)
	ec2Svc.SetSnapshotCopyHook(rec.CopyEBSSnapshot)
	ec2Svc.SetSnapshotRestoreHook(rec.RestoreEBSSnapshot)
	ec2Svc.SetSnapshotRemoveHook(rec.RemoveEBSSnapshot)

	var defaultCallersMu sync.RWMutex
	defaultCallers := make(map[string]*sts.CallerIdentity)
	var gw, internalGW *gateway.Gateway

	lambdaStore := lambda.NewStore(store)
	lambdaPool := lambda.NewPool(docker, ec2Store, rec, stsSvc, envOr("ARENA_LAMBDA_IMAGE", "aws-arena/lambda-runtime:local"))
	lambdaSvc := lambda.NewService(lambdaStore, lambdaPool, iamStore, eval, ec2Store)
	elbv2Store := elbv2.NewStore(store)
	elbv2Svc := elbv2.NewService(elbv2Store, ec2Store, rec, docker)
	elbv2Svc.SetTunnelDialer(elbv2.TunnelDialer)
	elbv2Svc.SetLambdaInvoker(func(lctx context.Context, sid, acct, reg, fnARN string, event []byte) ([]byte, error) {
		fnName := extractLambdaNameFromURI(fnARN)
		if fnName == "" {
			return nil, fmt.Errorf("invalid lambda target ARN: %s", fnARN)
		}
		if acct == "" || reg == "" {
			parts := strings.Split(fnARN, ":")
			if len(parts) >= 5 {
				if reg == "" {
					reg = parts[3]
				}
				if acct == "" {
					acct = parts[4]
				}
			}
		}
		res, err := lambdaSvc.Invoke(lctx, sid, acct, reg, fnName, event, "RequestResponse", "None")
		if err != nil {
			return nil, err
		}
		return res.Payload, nil
	})
	tcpProxies := elbv2.NewTCPProxyManager(docker, elbv2Store, ec2Store, rec, envOr("ARENA_ROUTER_IMAGE", "aws-arena/vpc-router:local"))
	ctTrailSvc := cloudtrail.NewService(store)
	ctTrailSvc.SetBeforeReadHook(auditWriter.Flush)
	var edgeBridge *edge.Bridge
	var eventBridge *bridge.Manager
	var ctDelivery *cloudtrail.DeliveryManager
	var lambdaPoller *lambda.Poller
	var sfnSvc *sfn.Service
	var cfnSvc *cfn.Service
	var pipesSvc *pipes.Service
	var rdsSvc *rds.Service
	var ecSvc *elasticache.Service
	var rsSvc *redshift.Service
	var cloudmapSvc *cloudmap.Service
	var ccSvc *cicd.CodeCommitService
	var mskSvc *heavydata.MSKService
	var mqSvc *heavydata.MQService
	var osSvc *heavydata.OpenSearchService
	var appsyncSvc *heavydata.AppSyncService
	var gaSvc *globalaccelerator.Service
	var transferSvc *transfer.Service
	var ebSvc *elasticbeanstalk.Service
	var batchSvc *cicd.BatchService
	var iotSvc *iot.Service
	var sesInbox *heavydata.SESInbox
	var ecrSvc *ecr.Service
	var backupSvc *backup.Service
	var hsmSvc *cloudhsmv2.Service
	var ecsSvc *ecs.Service
	var eksSvc *eks.Service
	var asgSvc *autoscaling.Service
	var route53Svc *route53.Service
	var wafAssocSvc *wafassoc.Service
	var imdsSrv *imds.Server
	var sniCertMu sync.Mutex
	sniCertCache := make(map[string]*tls.Certificate)

	sm := arena.NewSessionManager(store, docker, emu, func(ctx context.Context, sid string) error {
		eventBroker.BroadcastSessionExpired(sid, "stopped")
		defaultCallersMu.Lock()
		delete(defaultCallers, sid)
		defaultCallersMu.Unlock()
		if eventBridge != nil {
			eventBridge.StopSession(sid)
		}
		if pipesSvc != nil {
			pipesSvc.StopSession(sid)
		}
		if sfnSvc != nil {
			sfnSvc.StopSession(sid)
		}
		if rdsSvc != nil {
			_ = rdsSvc.StopSession(ctx, sid)
		}
		if ecSvc != nil {
			_ = ecSvc.StopSession(ctx, sid)
		}
		if rsSvc != nil {
			_ = rsSvc.StopSession(ctx, sid)
		}
		if ctDelivery != nil {
			_ = auditWriter.Flush(ctx)
			ctDelivery.StopSession(sid)
		}
		if lambdaPoller != nil {
			lambdaPoller.StopSession(sid)
		}
		lambdaSvc.StopSession(sid)
		_ = lambdaPool.StopSession(ctx, sid)
		if ecsSvc != nil {
			_ = ecsSvc.StopSession(ctx, sid)
		}
		if asgSvc != nil {
			asgSvc.StopSession(sid)
		}
		if eksSvc != nil {
			_ = eksSvc.StopSession(ctx, sid)
		}
		if ecrSvc != nil {
			_ = ecrSvc.StopSession(ctx, sid)
		}
		if backupSvc != nil {
			backupSvc.StopSession(sid)
		}
		if hsmSvc != nil {
			hsmSvc.StopSession(ctx, sid)
		}
		if batchSvc != nil {
			_ = batchSvc.StopSession(ctx, sid)
		}
		if ebSvc != nil {
			_ = ebSvc.StopSession(ctx, sid)
		}
		if transferSvc != nil {
			_ = transferSvc.StopSession(ctx, sid)
		}
		_ = tcpProxies.StopSession(ctx, sid)
		if edgeBridge != nil {
			edgeBridge.ClearSession(sid)
		}
		if route53Svc != nil {
			route53Svc.ClearSession(sid)
		}
		if wafAssocSvc != nil {
			wafAssocSvc.ClearSession(sid)
		}
		if imdsSrv != nil {
			imdsSrv.ClearSession(sid)
		}
		elbv2Svc.ClearSession(sid)
		sniCertMu.Lock()
		for k := range sniCertCache {
			if strings.HasPrefix(k, sid+"|") {
				delete(sniCertCache, k)
			}
		}
		sniCertMu.Unlock()
		stsSvc.PurgeSession(sid)
		eval.Invalidate(sid)
		if gw != nil {
			gw.ResetClients()
		}
		if internalGW != nil {
			internalGW.ResetClients()
		}
		stopCtx, stopCancel := context.WithTimeout(context.WithoutCancel(ctx), 60*time.Second)
		defer stopCancel()
		_ = docker.DisconnectNetwork(stopCtx, "aws-arena-cs-"+sid, "aws-arena-core")
		teardownErr := rec.TeardownSession(stopCtx, sid)
		_ = auditWriter.Flush(stopCtx)
		if !isSessionPersistent(stopCtx, store, sid) {
			if err := store.PurgeSessionData(stopCtx, sid); err != nil {
				log.Printf("purge session data (%s): %v", sid, err)
			}
		}
		return teardownErr
	})
	iamSvc.SetAccessKeyHook(func(ctx context.Context, sid, acct, prinARN, ak, sk string) {
		_ = stsSvc.RegisterAccessKey(ctx, sid, acct, prinARN, ak, sk)
	})
	iamSvc.SetAccessKeyStatusHook(func(ctx context.Context, sid, akID string, active bool) {
		stsSvc.SetAccessKeyStatus(ctx, sid, akID, active)
	})
	iamSvc.SetAccessKeyDeleteHook(func(ctx context.Context, sid, akID string) {
		stsSvc.DeleteAccessKey(ctx, sid, akID)
	})

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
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
	ecrSvc.SetDocker(docker)
	ecsStore := ecs.NewStore(store)
	ecsSvc = ecs.NewService(ecsStore, docker, ec2Store, rec, stsSvc, iamStore, eval, ecrSvc, elbv2Svc)
	ecsSvc.SetActiveSessionFunc(activeSessionID)
	elbv2Svc.SetIPTargetResolver(ecsSvc.ResolveIPTarget)
	eksStore := eks.NewStore(store)
	eksDriver := eks.NewKindDriver(docker, ec2Store, rec, envOr("ARENA_EKS_NODE_IMAGE", "kindest/node:v1.35.0"), "http://"+envOr("ARENA_INTERNAL_GW", "aws-arena-core:4568"))
	eksSvc = eks.NewService(eksStore, eksDriver, docker, ec2Store, stsSvc)
	eksSvc.SetIAM(eval)
	eksSvc.SetActiveSessionFunc(activeSessionID)
	rec.SetExtraSGMembers(func(sctx context.Context, sid, acctID string) map[string][]string {
		out := map[string][]string{}
		for k, vs := range ecsSvc.ActiveSGMembers(sctx, sid, acctID) {
			out[k] = append(out[k], vs...)
		}
		for k, vs := range eksSvc.ActiveSGMembers(sctx, sid, acctID) {
			out[k] = append(out[k], vs...)
		}
		if rdsSvc != nil {
			for k, vs := range rdsSvc.ActiveSGMembers(sctx, sid, acctID) {
				out[k] = append(out[k], vs...)
			}
		}
		if ecSvc != nil {
			for k, vs := range ecSvc.ActiveSGMembers(sctx, sid, acctID) {
				out[k] = append(out[k], vs...)
			}
		}
		if rsSvc != nil {
			for k, vs := range rsSvc.ActiveSGMembers(sctx, sid, acctID) {
				out[k] = append(out[k], vs...)
			}
		}
		if lambdaPool != nil {
			for k, vs := range lambdaPool.ActiveSGMembers(sid, acctID) {
				out[k] = append(out[k], vs...)
			}
		}
		if mskSvc != nil {
			for k, vs := range mskSvc.ActiveSGMembers(sctx, sid, acctID) {
				out[k] = append(out[k], vs...)
			}
		}
		if mqSvc != nil {
			for k, vs := range mqSvc.ActiveSGMembers(sctx, sid, acctID) {
				out[k] = append(out[k], vs...)
			}
		}
		return out
	})
	ec2Store.AddExtraIPsProvider(func(ictx context.Context, sid, subnetID string) []string {
		var out []string
		if rdsSvc != nil {
			out = append(out, rdsSvc.UsedSubnetIPs(ictx, sid, subnetID)...)
		}
		if ecSvc != nil {
			out = append(out, ecSvc.UsedSubnetIPs(ictx, sid, subnetID)...)
		}
		if rsSvc != nil {
			out = append(out, rsSvc.UsedSubnetIPs(ictx, sid, subnetID)...)
		}
		if mskSvc != nil {
			out = append(out, mskSvc.UsedSubnetIPs(ictx, sid, subnetID)...)
		}
		if mqSvc != nil {
			out = append(out, mqSvc.UsedSubnetIPs(ictx, sid, subnetID)...)
		}
		if lambdaPool != nil {
			out = append(out, lambdaPool.UsedSubnetIPs(ictx, sid, subnetID)...)
		}
		if eksSvc != nil {
			out = append(out, eksSvc.UsedSubnetIPs(ictx, sid, subnetID)...)
		}
		return out
	})
	rec.SetPostReconcileHook(func(rctx context.Context, sid string) {
		ecsSvc.ReconcileTaskSecurityGroups(rctx, sid)
		eventBroker.PublishResourceChanged(events.ResourceChangedEvent{
			SessionID: sid,
			Service:   "ec2",
			Operation: "Reconcile",
		})
		eventBroker.PublishResourceChanged(events.ResourceChangedEvent{
			SessionID: sid,
			Service:   "vpc",
			Operation: "Reconcile",
		})
	})
	ecsSvc.SetOnStateChange(func(sid, acct, reg, op string) {
		eventBroker.PublishResourceChanged(events.ResourceChangedEvent{
			SessionID: sid,
			AccountID: acct,
			Region:    reg,
			Service:   "ecs",
			Operation: op,
		})
	})
	eksSvc.SetOnStateChange(func(sid, acct, reg, op string) {
		eventBroker.PublishResourceChanged(events.ResourceChangedEvent{
			SessionID: sid,
			AccountID: acct,
			Region:    reg,
			Service:   "eks",
			Operation: op,
		})
	})

	protectedSIDs, pErr := sm.ProtectedSessionIDs(ctx)
	if pErr != nil {
		log.Printf("skipping startup orphan sweep: %v", pErr)
	} else {
		if n, err := sm.SweepOrphans(ctx); err == nil && n > 0 {
			log.Printf("swept %d orphan session Docker resources", n)
		}
		if err := eksSvc.SweepOrphansProtected(ctx, protectedSIDs); err != nil {
			log.Printf("sweep orphan kind clusters: %v", err)
		}
	}
	rec.Start(ctx, ec2Svc.Events())

	route53Svc = route53.NewService(ec2Store)
	route53Svc.SetAliasIPResolver(func(target string) []string {
		t := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(target)), ".")
		for _, suffix := range []string{".alb.ingress.localhost", ".nlb.ingress.localhost", ".cf.ingress.localhost", ".apigw.ingress.localhost", ".lambda-url.ingress.localhost"} {
			if strings.HasSuffix(t, suffix) {
				return []string{"127.0.0.1"}
			}
		}
		return nil
	})
	r53Prober := route53.NewHealthCheckProber(route53Svc, 15*time.Second)
	r53Prober.SetOnStateChange(func(sid, acct, reg, op string) {
		eventBroker.PublishResourceChanged(events.ResourceChangedEvent{
			SessionID: sid,
			AccountID: acct,
			Region:    reg,
			Service:   "route53",
			Operation: op,
		})
	})
	defer r53Prober.StopAll()
	route53Svc.SetProber(r53Prober)
	route53Svc.SetOnChange(func(sid string) {
		go func() { _ = rec.ReconcileNow(ctx, sid) }()
	})
	rec.SetRoute53Resolver(func(rctx context.Context, sid, acctID, vpcID string) []reconciler.Route53Record {
		raw := route53Svc.RecordsForVPC(rctx, sid, acctID, vpcID)
		out := make([]reconciler.Route53Record, 0, len(raw))
		for _, rr := range raw {
			out = append(out, reconciler.Route53Record{Name: rr.Name, Type: rr.Type, Values: rr.Values})
		}
		if rdsSvc != nil {
			for _, rr := range rdsSvc.DNSRecordsForVPC(rctx, sid, acctID, vpcID) {
				out = append(out, reconciler.Route53Record{Name: rr.Name, Type: rr.Type, Values: rr.Values})
			}
		}
		if ecSvc != nil {
			for _, rr := range ecSvc.DNSRecordsForVPC(rctx, sid, acctID, vpcID) {
				out = append(out, reconciler.Route53Record{Name: rr.Name, Type: rr.Type, Values: rr.Values})
			}
		}
		if rsSvc != nil {
			for _, rr := range rsSvc.DNSRecordsForVPC(rctx, sid, acctID, vpcID) {
				out = append(out, reconciler.Route53Record{Name: rr.Name, Type: rr.Type, Values: rr.Values})
			}
		}
		if cloudmapSvc != nil {
			for _, rr := range cloudmapSvc.DNSRecordsForVPC(rctx, sid, acctID, vpcID) {
				out = append(out, reconciler.Route53Record{Name: rr.Name, Type: rr.Type, Values: rr.Values})
			}
		}
		if mskSvc != nil {
			for _, rr := range mskSvc.DNSRecordsForVPC(rctx, sid, acctID, vpcID) {
				out = append(out, reconciler.Route53Record{Name: rr.Name, Type: rr.Type, Values: rr.Values})
			}
		}
		if mqSvc != nil {
			for _, rr := range mqSvc.DNSRecordsForVPC(rctx, sid, acctID, vpcID) {
				out = append(out, reconciler.Route53Record{Name: rr.Name, Type: rr.Type, Values: rr.Values})
			}
		}
		if elbv2Svc != nil {
			out = append(out, elbv2Svc.DNSRecordsForVPC(rctx, sid, acctID, vpcID)...)
		}
		if route53Svc != nil {
			for _, rr := range route53Svc.ForwardRecordsForVPC(rctx, sid, acctID, vpcID) {
				out = append(out, reconciler.Route53Record{Name: rr.Name, Type: rr.Type, Values: rr.Values})
			}
		}
		return out
	})
	asgSvc = autoscaling.NewService(ec2Store, elbv2Svc)
	asgSvc.SetTargetHealthChecker(asgHealthAdapter{elb: elbv2Svc})
	asgSvc.SetOnReconcile(func(sid string) {
		go func() { _ = rec.ReconcileNow(ctx, sid) }()
	})
	asgSvc.SetOnStateChange(func(sid, acct, reg, op string) {
		eventBroker.PublishResourceChanged(events.ResourceChangedEvent{
			SessionID: sid,
			AccountID: acct,
			Region:    reg,
			Service:   "autoscaling",
			Operation: op,
		})
		eventBroker.PublishResourceChanged(events.ResourceChangedEvent{
			SessionID: sid,
			AccountID: acct,
			Region:    reg,
			Service:   "ec2",
			Operation: op,
		})
	})
	wafAssocSvc = wafassoc.NewService(ec2Store)
	efsmtSvc := efsmt.NewService(ec2Store)
	efsmtSvc.SetDocker(docker)
	efsmtSvc.SetOnChange(func(sid string) {
		go func() { _ = rec.ReconcileNow(ctx, sid) }()
	})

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
		"route53":              route53Svc,
		"route53resolver":      route53Svc.ResolverHandler(),
		"autoscaling":          asgSvc,
		"wafv2":                wafAssocSvc,
		"elasticfilesystem":    efsmtSvc,
	}
	scpLookup := func(sctx context.Context, sid, acctID string) (string, [][]iam.PolicyDoc, error) {
		return orgsStore.ResolveSCPChain(sctx, sid, acctID)
	}
	ecrSvc.SetSCPLookup(scpLookup)
	ecsSvc.SetSCPLookup(scpLookup)
	eksSvc.SetSCPLookup(scpLookup)
	acctValidator := func(vctx context.Context, sid, acctID string) bool {
		if sess := sm.Active(); sess != nil && sess.ID == sid && acctID == sess.AccountID {
			return true
		}
		return orgsStore.AccountActive(vctx, sid, acctID)
	}
	stsSvc.SetAccountValidator(acctValidator)
	respTransform := func(tctx context.Context, p *gateway.ParsedRequest, sid, acctID string, status int, body []byte) []byte {
		body = route53.TransformACMResponse(tctx, route53Svc, p, sid, acctID, status, body)
		body = efsmt.TransformEFSResponse(tctx, efsmtSvc, p, sid, acctID, status, body)
		return body
	}
	orgIDLookup := func(octx context.Context, sid string) string {
		if org, err := orgsStore.GetOrganization(octx, sid); err == nil && org != nil {
			return org.ID
		}
		return ""
	}
	vpceVpcLookup := func(vctx context.Context, sid, vpceID string) string {
		var ep ec2cp.VpcEndpoint
		if ok, _ := ec2Store.Get(vctx, sid, "vpce", vpceID, &ep); ok {
			return ep.VpcID
		}
		return ""
	}
	gw = gateway.New(gateway.Config{TrustInternalVPCE: false}, sm, stsSvc, iamSvc, iamStore, eval, emu, store, services)
	gw.SetAuditWriter(auditWriter)
	gw.SetSCPLookup(scpLookup)
	gw.SetOrgIDLookup(orgIDLookup)
	gw.SetOrgPathLookup(orgsStore.ResolveOrgPath)
	gw.SetRCPLookup(orgsStore.ResolveRCPChain)
	gw.SetVPCEVpcLookup(vpceVpcLookup)
	gw.SetAccountValidator(acctValidator)
	gw.SetResponseTransform(respTransform)
	internalGW = gateway.New(gateway.Config{TrustInternalVPCE: true}, sm, stsSvc, iamSvc, iamStore, eval, emu, store, services)
	internalGW.SetAuditWriter(auditWriter)
	internalGW.SetSCPLookup(scpLookup)
	internalGW.SetOrgIDLookup(orgIDLookup)
	internalGW.SetOrgPathLookup(orgsStore.ResolveOrgPath)
	internalGW.SetRCPLookup(orgsStore.ResolveRCPChain)
	internalGW.SetVPCEVpcLookup(vpceVpcLookup)
	internalGW.SetAccountValidator(acctValidator)
	internalGW.SetResponseTransform(respTransform)
	internalGW.SetTunnelTokenFunc(rec.TunnelToken)
	r53Prober.SetAirGappedCheck(func(sid string) bool {
		if sess := sm.Active(); sess != nil && sess.ID == sid {
			return sess.AirGapped
		}
		return false
	})
	ecsSvc.SetGateway(gw)
	ecsSvc.SetTunnelTokenFunc(rec.TunnelToken)
	asgSvc.SetGateway(gw)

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
	assumeAccountCaller := func(actx context.Context, sid, acct string) (*sts.CallerIdentity, error) {
		caller := seedCaller(sid)
		if caller == nil {
			return nil, fmt.Errorf("no seed caller for session %s", sid)
		}
		roleARN := fmt.Sprintf("arn:aws:iam::%s:role/OrganizationAccountAccessRole", acct)
		assumed, err := stsSvc.AssumeRoleInternal(actx, caller, roleARN, "arena-bridge", "", "", 900)
		if err != nil || assumed == nil {
			return nil, fmt.Errorf("failed assuming %s for session %s: %w", roleARN, sid, err)
		}
		return assumed, nil
	}

	wafAssocSvc.SetWAFDataFetcher(func(fctx context.Context, sid, acctID, reg, webACLARN string) (*wafassoc.WebACLData, map[string]*wafassoc.IPSetData, error) {
		caller := seedCaller(sid)
		if caller == nil {
			return nil, nil, fmt.Errorf("no seed caller for session %s", sid)
		}
		if acctID != "" && acctID != caller.AccountID {
			var err error
			caller, err = assumeAccountCaller(fctx, sid, acctID)
			if err != nil || caller == nil {
				return nil, nil, fmt.Errorf("assume caller for WAF account %s: %w", acctID, err)
			}
		}
		_, arnReg, scope, _, name, id, ok := wafassoc.ParseWAFARN(webACLARN)
		if !ok {
			return nil, nil, fmt.Errorf("invalid WebACL ARN: %s", webACLARN)
		}
		if arnReg != "" {
			reg = arnReg
		}
		if scope == "CLOUDFRONT" {
			reg = "us-east-1"
		}
		doWAF := func(c *sts.CallerIdentity, targetRegion, target string, payload any) ([]byte, int, error) {
			raw, err := json.Marshal(payload)
			if err != nil {
				return nil, 0, err
			}
			req, err := http.NewRequestWithContext(fctx, http.MethodPost, "/", bytes.NewReader(raw))
			if err != nil {
				return nil, 0, err
			}
			req.Header.Set("Content-Type", "application/x-amz-json-1.1")
			req.Header.Set("X-Amz-Target", target)
			if strings.HasPrefix(c.AccessKeyID, "ASIA") && c.SessionToken != "" {
				req.Header.Set("X-Amz-Security-Token", c.SessionToken)
			}
			gateway.SignRequestV4(req, raw, c.AccessKeyID, c.SecretAccessKey, targetRegion, "wafv2", time.Now().UTC())
			rec := httptest.NewRecorder()
			gw.ServeHTTP(rec, req)
			return rec.Body.Bytes(), rec.Code, nil
		}
		body, code, err := doWAF(caller, reg, "AWSWAF_20190729.GetWebACL", map[string]string{
			"Scope": scope,
			"Name":  name,
			"Id":    id,
		})
		if err != nil {
			return nil, nil, fmt.Errorf("GetWebACL %s: %w", webACLARN, err)
		}
		if code < 200 || code >= 300 || len(body) == 0 {
			return nil, nil, fmt.Errorf("GetWebACL %s failed with HTTP %d", webACLARN, code)
		}
		acl, err := wafassoc.ParseWebACLJSON(body)
		if err != nil || acl == nil {
			if err == nil {
				err = fmt.Errorf("empty WebACL payload")
			}
			return nil, nil, fmt.Errorf("parse WebACL %s: %w", webACLARN, err)
		}
		ipSets := make(map[string]*wafassoc.IPSetData)
		for _, ipARN := range wafassoc.CollectReferencedIPSetARNs(acl) {
			ipAcct, ipReg, ipScope, _, ipName, ipID, ok := wafassoc.ParseWAFARN(ipARN)
			if !ok {
				return nil, nil, fmt.Errorf("invalid referenced IPSet ARN: %s", ipARN)
			}
			if ipReg == "" {
				ipReg = reg
			}
			if ipScope == "CLOUDFRONT" {
				ipReg = "us-east-1"
			}
			ipCaller := caller
			if ipAcct != "" && ipAcct != caller.AccountID {
				var aErr error
				ipCaller, aErr = assumeAccountCaller(fctx, sid, ipAcct)
				if aErr != nil || ipCaller == nil {
					return nil, nil, fmt.Errorf("assume caller for IPSet account %s: %w", ipAcct, aErr)
				}
			}
			ipBody, ipCode, ipErr := doWAF(ipCaller, ipReg, "AWSWAF_20190729.GetIPSet", map[string]string{
				"Scope": ipScope,
				"Name":  ipName,
				"Id":    ipID,
			})
			if ipErr != nil {
				return nil, nil, fmt.Errorf("GetIPSet %s: %w", ipARN, ipErr)
			}
			if ipCode < 200 || ipCode >= 300 || len(ipBody) == 0 {
				return nil, nil, fmt.Errorf("GetIPSet %s failed with HTTP %d", ipARN, ipCode)
			}
			parsedSet, pErr := wafassoc.ParseIPSetJSON(ipBody)
			if pErr != nil || parsedSet == nil {
				if pErr == nil {
					pErr = fmt.Errorf("empty IPSet payload")
				}
				return nil, nil, fmt.Errorf("parse IPSet %s: %w", ipARN, pErr)
			}
			ipSets[ipARN] = parsedSet
		}
		return acl, ipSets, nil
	})

	edgeBridge = edge.NewBridge(lambdaSvc, elbv2Svc, gw, seedCaller, sm)
	edgeBridge.SetAuth(stsSvc, eval)
	edgeBridge.SetSCPLookup(scpLookup)
	edgeBridge.SetAssumeAccountCaller(assumeAccountCaller)
	edgeBridge.SetWAFEvaluator(wafAssocSvc.EvaluateRequestForAccount)
	edgeBridge.SetLambdaPolicyChecker(func(pctx context.Context, sid, acctID, reg, fnARN, sourceARN, sourceAccount string) bool {
		dec := eval.Evaluate(pctx, sid, iam.EvalRequest{
			AccountID:    acctID,
			PrincipalARN: "apigateway.amazonaws.com",
			Action:       "lambda:InvokeFunction",
			Resource:     fnARN,
			Context: map[string]string{
				"aws:SourceArn":     sourceARN,
				"aws:SourceAccount": sourceAccount,
			},
		})
		return dec.Allowed
	})
	edgeBridge.SetS3PolicyEvaluator(func(pctx context.Context, sid, ownerAcct, bucket, key, distARN string, hasOACOrOAI bool) (bool, string) {
		resARN := "arn:aws:s3:::" + bucket + "/" + strings.TrimPrefix(key, "/")
		if hasOACOrOAI {
			dec := eval.Evaluate(pctx, sid, iam.EvalRequest{
				AccountID:    ownerAcct,
				PrincipalARN: "cloudfront.amazonaws.com",
				Action:       "s3:GetObject",
				Resource:     resARN,
				Context: map[string]string{
					"aws:SourceArn":     distARN,
					"aws:SourceAccount": ownerAcct,
				},
			})
			return dec.Allowed, dec.Reason
		}
		dec := eval.EvaluateAnonymousResource(pctx, sid, iam.EvalRequest{
			AccountID: ownerAcct,
			Action:    "s3:GetObject",
			Resource:  resARN,
		})
		return dec.Allowed, dec.Reason
	})
	edgeBridge.SetAPIGWFetcher(func(fctx context.Context, sid, acctID, reg, apiID string) (*edge.APIGWConfig, error) {
		caller := seedCaller(sid)
		if caller == nil {
			return nil, fmt.Errorf("no seed caller for session %s", sid)
		}
		if acctID != "" && acctID != caller.AccountID {
			var err error
			caller, err = assumeAccountCaller(fctx, sid, acctID)
			if err != nil || caller == nil {
				return nil, fmt.Errorf("assume caller for APIGW account %s: %w", acctID, err)
			}
		}
		doGet := func(path string) ([]byte, int) {
			req, err := http.NewRequestWithContext(fctx, http.MethodGet, path, bytes.NewReader(nil))
			if err != nil {
				return nil, 0
			}
			if strings.HasPrefix(caller.AccessKeyID, "ASIA") && caller.SessionToken != "" {
				req.Header.Set("X-Amz-Security-Token", caller.SessionToken)
			}
			gateway.SignRequestV4(req, nil, caller.AccessKeyID, caller.SecretAccessKey, reg, "apigateway", time.Now().UTC())
			rec := httptest.NewRecorder()
			gw.ServeHTTP(rec, req)
			return rec.Body.Bytes(), rec.Code
		}
		// 1. Try REST API (v1).
		resBody, resCode := doGet("/restapis/" + apiID + "/resources")
		if resCode == http.StatusOK && len(resBody) > 0 {
			var resList struct {
				Items []struct {
					ID              string                     `json:"id"`
					Path            string                     `json:"path"`
					ResourceMethods map[string]json.RawMessage `json:"resourceMethods"`
				} `json:"items"`
			}
			if json.Unmarshal(resBody, &resList) == nil && len(resList.Items) > 0 {
				cfg := &edge.APIGWConfig{
					APIID:     apiID,
					AccountID: acctID,
					Region:    reg,
					Version:   "v1",
					Stages:    make(map[string]bool),
				}
				if stBody, stCode := doGet("/restapis/" + apiID + "/stages"); stCode == http.StatusOK {
					var stList struct {
						Item []struct {
							StageName string            `json:"stageName"`
							Variables map[string]string `json:"variables"`
						} `json:"item"`
					}
					if json.Unmarshal(stBody, &stList) == nil {
						for _, st := range stList.Item {
							if st.StageName != "" {
								cfg.Stages[st.StageName] = true
								if len(st.Variables) > 0 {
									if cfg.StageVariables == nil {
										cfg.StageVariables = map[string]string{}
									}
									for k, v := range st.Variables {
										cfg.StageVariables[k] = v
									}
								}
							}
						}
					}
				}
				authMap := map[string]struct {
					Type          string
					AuthorizerURI string
				}{}
				if aBody, aCode := doGet("/restapis/" + apiID + "/authorizers"); aCode == http.StatusOK {
					var aList struct {
						Items []struct {
							ID            string `json:"id"`
							Type          string `json:"type"`
							AuthorizerURI string `json:"authorizerUri"`
						} `json:"items"`
					}
					if json.Unmarshal(aBody, &aList) == nil {
						for _, a := range aList.Items {
							authMap[a.ID] = struct {
								Type          string
								AuthorizerURI string
							}{Type: a.Type, AuthorizerURI: a.AuthorizerURI}
						}
					}
				}
				if kBody, kCode := doGet("/apikeys?includeValues=true"); kCode == http.StatusOK {
					var kList struct {
						Items []struct {
							Value   string `json:"value"`
							Enabled bool   `json:"enabled"`
						} `json:"items"`
					}
					if json.Unmarshal(kBody, &kList) == nil {
						cfg.APIKeys = map[string]bool{}
						for _, k := range kList.Items {
							if k.Enabled && k.Value != "" {
								cfg.APIKeys[k.Value] = true
							}
						}
					}
				}
				if uBody, uCode := doGet("/usageplans"); uCode == http.StatusOK {
					var uList struct {
						Items []struct {
							Throttle *struct {
								RateLimit  float64 `json:"rateLimit"`
								BurstLimit int     `json:"burstLimit"`
							} `json:"throttle"`
						} `json:"items"`
					}
					if json.Unmarshal(uBody, &uList) == nil {
						for _, u := range uList.Items {
							if u.Throttle != nil && u.Throttle.RateLimit > 0 {
								cfg.RateLimit = u.Throttle.RateLimit
								cfg.BurstLimit = u.Throttle.BurstLimit
								break
							}
						}
					}
				}
				for _, res := range resList.Items {
					for meth := range res.ResourceMethods {
						var authType, authURI string
						var apiKeyReq bool
						if mBody, mCode := doGet("/restapis/" + apiID + "/resources/" + res.ID + "/methods/" + meth); mCode == http.StatusOK {
							var mm struct {
								AuthorizationType string `json:"authorizationType"`
								AuthorizerID      string `json:"authorizerId"`
								APIKeyRequired    bool   `json:"apiKeyRequired"`
							}
							if json.Unmarshal(mBody, &mm) == nil {
								authType = mm.AuthorizationType
								apiKeyReq = mm.APIKeyRequired
								if a, ok := authMap[mm.AuthorizerID]; ok {
									if authType == "" || strings.EqualFold(authType, "CUSTOM") {
										authType = a.Type
									}
									authURI = a.AuthorizerURI
								}
							}
						}
						intBody, intCode := doGet("/restapis/" + apiID + "/resources/" + res.ID + "/methods/" + meth + "/integration")
						if intCode != http.StatusOK || len(intBody) == 0 {
							continue
						}
						var ig struct {
							Type string `json:"type"`
							URI  string `json:"uri"`
						}
						if json.Unmarshal(intBody, &ig) != nil || ig.Type == "" {
							continue
						}
						edgeInteg := &edge.APIGWIntegration{
							Type:                 strings.ToUpper(ig.Type),
							URI:                  ig.URI,
							PayloadFormatVersion: "1.0",
							StatusCode:           http.StatusOK,
						}
						if edgeInteg.Type == "MOCK" {
							if irBody, irCode := doGet("/restapis/" + apiID + "/resources/" + res.ID + "/methods/" + meth + "/integration/responses/200"); irCode == http.StatusOK {
								var ir struct {
									StatusCode        string            `json:"statusCode"`
									ResponseTemplates map[string]string `json:"responseTemplates"`
								}
								if json.Unmarshal(irBody, &ir) == nil {
									if tpl := ir.ResponseTemplates["application/json"]; tpl != "" {
										edgeInteg.ResponseBody = tpl
									}
									if codeNum, err := strconv.Atoi(ir.StatusCode); err == nil && codeNum > 0 {
										edgeInteg.StatusCode = codeNum
									}
								}
							}
						}
						cfg.Routes = append(cfg.Routes, edge.APIGWRouteDef{
							Method:         strings.ToUpper(meth),
							Path:           res.Path,
							Integration:    edgeInteg,
							AuthorizerType: authType,
							AuthorizerURI:  authURI,
							APIKeyRequired: apiKeyReq,
						})
					}
				}
				return cfg, nil
			}
		}
		// 2. Fallback to HTTP API (v2).
		apiBody, apiCode := doGet("/v2/apis/" + apiID)
		if apiCode != http.StatusOK || len(apiBody) == 0 {
			return nil, nil
		}
		cfg := &edge.APIGWConfig{
			APIID:     apiID,
			AccountID: acctID,
			Region:    reg,
			Version:   "v2",
			Stages:    make(map[string]bool),
		}
		var apiMeta struct {
			ProtocolType      string `json:"protocolType"`
			CorsConfiguration *struct {
				AllowOrigins     []string `json:"allowOrigins"`
				AllowMethods     []string `json:"allowMethods"`
				AllowHeaders     []string `json:"allowHeaders"`
				ExposeHeaders    []string `json:"exposeHeaders"`
				AllowCredentials bool     `json:"allowCredentials"`
				MaxAge           int      `json:"maxAge"`
			} `json:"corsConfiguration"`
		}
		if json.Unmarshal(apiBody, &apiMeta) == nil {
			cfg.ProtocolType = apiMeta.ProtocolType
			if apiMeta.CorsConfiguration != nil {
				c := apiMeta.CorsConfiguration
				cfg.CORS = &edge.APIGWCORSConfig{
					AllowOrigins:     c.AllowOrigins,
					AllowMethods:     c.AllowMethods,
					AllowHeaders:     c.AllowHeaders,
					ExposeHeaders:    c.ExposeHeaders,
					AllowCredentials: c.AllowCredentials,
					MaxAge:           c.MaxAge,
				}
			}
		}
		if stBody, stCode := doGet("/v2/apis/" + apiID + "/stages"); stCode == http.StatusOK {
			var stList struct {
				Items []struct {
					StageName      string            `json:"stageName"`
					StageVariables map[string]string `json:"stageVariables"`
				} `json:"items"`
			}
			if json.Unmarshal(stBody, &stList) == nil {
				for _, st := range stList.Items {
					if st.StageName != "" {
						cfg.Stages[st.StageName] = true
						if len(st.StageVariables) > 0 {
							if cfg.StageVariables == nil {
								cfg.StageVariables = map[string]string{}
							}
							for k, v := range st.StageVariables {
								cfg.StageVariables[k] = v
							}
						}
					}
				}
			}
		}
		v2Auth := map[string]struct {
			Type        string
			URI         string
			JWTIssuer   string
			JWTAudience []string
		}{}
		if aBody, aCode := doGet("/v2/apis/" + apiID + "/authorizers"); aCode == http.StatusOK {
			var aList struct {
				Items []struct {
					AuthorizerID     string `json:"authorizerId"`
					AuthorizerType   string `json:"authorizerType"`
					AuthorizerURI    string `json:"authorizerUri"`
					JWTConfiguration *struct {
						Issuer   string   `json:"issuer"`
						Audience []string `json:"audience"`
					} `json:"jwtConfiguration"`
				} `json:"items"`
			}
			if json.Unmarshal(aBody, &aList) == nil {
				for _, a := range aList.Items {
					entry := struct {
						Type        string
						URI         string
						JWTIssuer   string
						JWTAudience []string
					}{Type: a.AuthorizerType, URI: a.AuthorizerURI}
					if a.JWTConfiguration != nil {
						entry.JWTIssuer = a.JWTConfiguration.Issuer
						entry.JWTAudience = a.JWTConfiguration.Audience
					}
					v2Auth[a.AuthorizerID] = entry
				}
			}
		}
		integMap := make(map[string]*edge.APIGWIntegration)
		if igBody, igCode := doGet("/v2/apis/" + apiID + "/integrations"); igCode == http.StatusOK {
			var igList struct {
				Items []struct {
					IntegrationID        string `json:"integrationId"`
					IntegrationType      string `json:"integrationType"`
					IntegrationURI       string `json:"integrationUri"`
					PayloadFormatVersion string `json:"payloadFormatVersion"`
				} `json:"items"`
			}
			if json.Unmarshal(igBody, &igList) == nil {
				for _, ig := range igList.Items {
					pfv := ig.PayloadFormatVersion
					if pfv == "" {
						pfv = "2.0"
					}
					integMap[ig.IntegrationID] = &edge.APIGWIntegration{
						Type:                 strings.ToUpper(ig.IntegrationType),
						URI:                  ig.IntegrationURI,
						PayloadFormatVersion: pfv,
						StatusCode:           http.StatusOK,
					}
				}
			}
		}
		if rtBody, rtCode := doGet("/v2/apis/" + apiID + "/routes"); rtCode == http.StatusOK {
			var rtList struct {
				Items []struct {
					RouteKey          string `json:"routeKey"`
					Target            string `json:"target"`
					AuthorizationType string `json:"authorizationType"`
					AuthorizerID      string `json:"authorizerId"`
				} `json:"items"`
			}
			if json.Unmarshal(rtBody, &rtList) == nil {
				for _, rt := range rtList.Items {
					igID := strings.TrimPrefix(strings.TrimSpace(rt.Target), "integrations/")
					ig := integMap[igID]
					if ig == nil {
						continue
					}
					method := "ANY"
					path := rt.RouteKey
					if rt.RouteKey != "$default" {
						if m, p, ok := strings.Cut(rt.RouteKey, " "); ok {
							method = strings.ToUpper(strings.TrimSpace(m))
							path = strings.TrimSpace(p)
						}
					}
					def := edge.APIGWRouteDef{
						Method:         method,
						Path:           path,
						Integration:    ig,
						AuthorizerType: rt.AuthorizationType,
					}
					if a, ok := v2Auth[rt.AuthorizerID]; ok {
						if def.AuthorizerType == "" || strings.EqualFold(def.AuthorizerType, "CUSTOM") {
							def.AuthorizerType = a.Type
						}
						def.AuthorizerURI = a.URI
						def.JWTIssuer = a.JWTIssuer
						def.JWTAudience = a.JWTAudience
					}
					cfg.Routes = append(cfg.Routes, def)
				}
			}
		}
		return cfg, nil
	})
	edgeBridge.SetALBRequestProxy(func(pctx context.Context, routerName, targetIP string, port int, inReq *http.Request, body []byte, reqURI string) (int, http.Header, []byte, error) {
		mgmtIP, token := rec.RouterTunnelByName(routerName)
		if mgmtIP == "" || targetIP == "" {
			return http.StatusBadGateway, http.Header{"Content-Type": {"text/plain"}}, []byte("upstream VPC router tunnel not ready"), nil
		}
		req, err := http.NewRequestWithContext(pctx, inReq.Method, "http://"+net.JoinHostPort(targetIP, strconv.Itoa(port))+reqURI, bytes.NewReader(body))
		if err != nil {
			return http.StatusBadGateway, http.Header{"Content-Type": {"text/plain"}}, []byte(err.Error()), nil
		}
		for k, vs := range inReq.Header {
			switch strings.ToLower(strings.TrimSpace(k)) {
			case "connection", "keep-alive", "proxy-authenticate", "proxy-authorization",
				"te", "trailer", "transfer-encoding", "upgrade", "host", "content-length":
				continue
			}
			if strings.ContainsAny(k, "\r\n\x00") {
				continue
			}
			for _, v := range vs {
				if strings.ContainsAny(v, "\r\n\x00") {
					continue
				}
				req.Header.Add(k, v)
			}
		}
		rr := httptest.NewRecorder()
		elbv2.NewStreamingReverseProxy(mgmtIP, token, targetIP, port, "http", 80).ServeHTTP(rr, req)
		hdrs := rr.Header().Clone()
		if hdrs.Get("Content-Type") == "" {
			hdrs.Set("Content-Type", "text/plain")
		}
		return rr.Code, hdrs, rr.Body.Bytes(), nil
	})
	edgePostHook := func(sessID, acctID, region, service, op string, r *http.Request, reqBody []byte, status int) {
		if status >= 400 {
			return
		}
		switch service {
		case "wafv2":
			switch op {
			case "UpdateWebACL", "DeleteWebACL":
				var req struct {
					ARN string `json:"ARN"`
				}
				if json.Unmarshal(reqBody, &req) == nil && req.ARN != "" {
					wafAssocSvc.InvalidateWebACL(sessID, req.ARN)
				} else {
					wafAssocSvc.InvalidateWebACL(sessID, "")
				}
			case "UpdateIPSet", "DeleteIPSet":
				wafAssocSvc.InvalidateIPSet(sessID)
			}
		case "cloudfront":
			segs := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
			if len(segs) < 3 || segs[1] != "distribution" {
				return
			}
			distID := segs[2]
			if op == "DeleteDistribution" {
				edgeBridge.RemoveCFOrigin(sessID, distID)
				edgeBridge.InvalidateCFDistribution(sessID, distID)
				edgeBridge.Invalidate(sessID, distID, "/")
				return
			}
			if op == "UpdateDistribution" {
				edgeBridge.InvalidateCFDistribution(sessID, distID)
				edgeBridge.Invalidate(sessID, distID, "/")
				return
			}
			if op != "CreateInvalidation" {
				return
			}
			for _, prefix := range parseInvalidationPaths(reqBody) {
				edgeBridge.Invalidate(sessID, distID, prefix)
			}
		case "apigateway":
			segs := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
			if op == "DeleteRestApi" && len(segs) >= 2 && segs[0] == "restapis" {
				edgeBridge.DeleteAPIGWRoute(sessID, segs[1])
				return
			}
			if op == "DeleteApi" && len(segs) >= 3 && segs[0] == "v2" && segs[1] == "apis" {
				edgeBridge.DeleteAPIGWRoute(sessID, segs[2])
				return
			}
			if len(segs) >= 2 && segs[0] == "restapis" {
				switch op {
				case "PutIntegration", "DeleteIntegration", "CreateDeployment", "CreateStage", "UpdateStage", "DeleteStage", "PutMethod", "DeleteMethod", "DeleteResource":
					edgeBridge.InvalidateAPIGW(sessID, segs[1])
				}
			}
			if len(segs) >= 3 && segs[0] == "v2" && segs[1] == "apis" {
				switch op {
				case "UpdateApi", "CreateIntegration", "UpdateIntegration", "DeleteIntegration", "CreateRoute", "UpdateRoute", "DeleteRoute", "CreateDeployment", "CreateStage", "UpdateStage", "DeleteStage":
					edgeBridge.InvalidateAPIGW(sessID, segs[2])
				}
			}
			if op == "PutIntegration" {
				if len(segs) < 2 || segs[0] != "restapis" {
					return
				}
				var req struct {
					URI string `json:"uri"`
				}
				if json.Unmarshal(reqBody, &req) == nil {
					if fn := extractLambdaNameFromURI(req.URI); fn != "" {
						edgeBridge.RegisterAPIGWRoute(sessID, segs[1], acctID, region, fn)
					}
				}
			} else if op == "CreateIntegration" {
				if len(segs) < 3 || segs[0] != "v2" || segs[1] != "apis" {
					return
				}
				var req struct {
					IntegrationUri string `json:"integrationUri"`
				}
				if json.Unmarshal(reqBody, &req) == nil {
					if fn := extractLambdaNameFromURI(req.IntegrationUri); fn != "" {
						edgeBridge.RegisterAPIGWRoute(sessID, segs[2], acctID, region, fn)
					}
				}
			}
		case "apigatewayv2":
			segs := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
			if op == "DeleteApi" && len(segs) >= 3 && segs[0] == "v2" && segs[1] == "apis" {
				edgeBridge.DeleteAPIGWRoute(sessID, segs[2])
				return
			}
			if len(segs) >= 3 && segs[0] == "v2" && segs[1] == "apis" {
				switch op {
				case "UpdateApi", "CreateIntegration", "UpdateIntegration", "DeleteIntegration", "CreateRoute", "UpdateRoute", "DeleteRoute", "CreateDeployment", "CreateStage", "UpdateStage", "DeleteStage":
					edgeBridge.InvalidateAPIGW(sessID, segs[2])
				}
			}
			if op == "CreateIntegration" {
				if len(segs) < 3 || segs[0] != "v2" || segs[1] != "apis" {
					return
				}
				var req struct {
					IntegrationUri string `json:"integrationUri"`
				}
				if json.Unmarshal(reqBody, &req) == nil {
					if fn := extractLambdaNameFromURI(req.IntegrationUri); fn != "" {
						edgeBridge.RegisterAPIGWRoute(sessID, segs[2], acctID, region, fn)
					}
				}
			}
		}
	}
	accountRegionsFn := func(sid string) []string {
		if sess := sm.Active(); sess != nil && sess.ID == sid {
			return sess.Regions
		}
		return nil
	}
	eventBridge = bridge.NewManager(bridge.Config{
		Gateway:             gw,
		CallerProvider:      seedCaller,
		AssumeAccountCaller: assumeAccountCaller,
		AccountRegions:      accountRegionsFn,
		LambdaPolicyChecker: func(pctx context.Context, sid, acct, reg, fnARN, servicePrincipal, sourceARN, sourceAccount string) bool {
			dec := eval.Evaluate(pctx, sid, iam.EvalRequest{
				AccountID:    acct,
				PrincipalARN: servicePrincipal,
				Action:       "lambda:InvokeFunction",
				Resource:     fnARN,
				Context: map[string]string{
					"aws:SourceArn":     sourceARN,
					"aws:SourceAccount": sourceAccount,
				},
			})
			return dec.Allowed
		},
		LambdaInvoker: func(lctx context.Context, sid, acct, reg, fnName string, payload []byte, async bool) error {
			invType := "RequestResponse"
			if async {
				invType = "Event"
			}
			_, err := lambdaSvc.Invoke(lctx, sid, acct, reg, fnName, payload, invType, "None")
			return err
		},
		LambdaInvokerSync: func(lctx context.Context, sid, acct, reg, fnName string, payload []byte) ([]byte, error) {
			res, err := lambdaSvc.Invoke(lctx, sid, acct, reg, fnName, payload, "RequestResponse", "None")
			if err != nil {
				return nil, err
			}
			if res.FunctionError != "" {
				return res.Payload, fmt.Errorf("lambda error (%s): %s", res.FunctionError, string(res.Payload))
			}
			return res.Payload, nil
		},
		ECSRunner: func(rctx context.Context, sid, acct, reg string, req ecs.RunTaskRequest) error {
			_, err := ecsSvc.RunTaskFromBridge(rctx, sid, acct, reg, req)
			return err
		},
		ASGScaler: asgSvc.ExecutePolicyByARN,
	})
	ctDelivery = cloudtrail.NewDeliveryManager(cloudtrail.DeliveryConfig{
		Store:               store,
		Gateway:             gw,
		CallerProvider:      seedCaller,
		AssumeAccountCaller: assumeAccountCaller,
		AccountRegions:      accountRegionsFn,
		S3PutPolicyEval:     newCloudTrailS3PutPolicyEval(iamStore, eval, orgsStore),
	})
	eventBridge.SetStore(store)
	ctDelivery.SetStore(store)
	ctDelivery.SetBeforeReadHook(auditWriter.Flush)
	eventBridge.SetOnStateChange(func(sid, acct, reg, svc, op string) {
		eventBroker.PublishResourceChanged(events.ResourceChangedEvent{
			SessionID: sid,
			AccountID: acct,
			Region:    reg,
			Service:   svc,
			Operation: op,
		})
	})
	sseResourceHook := func(sessID, acctID, region, service, op string, r *http.Request, _ []byte, status int) {
		if status >= 400 || sessID == "" || op == "" {
			return
		}
		if r != nil && gateway.IsInternalCall(r.Context()) {
			return
		}
		if service == "cloudtrail" && op == "LookupEvents" {
			return
		}
		if events.IsReadOnlyOperation(op) {
			return
		}
		eventBroker.PublishResourceChanged(events.ResourceChangedEvent{
			SessionID: sessID,
			AccountID: acctID,
			Region:    region,
			Service:   service,
			Operation: op,
		})
	}
	gw.AddPostResponseHook(edgePostHook)
	gw.AddPostResponseHook(ctDelivery.HandlePostResponse)
	gw.AddPostResponseHook(sseResourceHook)
	gw.AddPostResponseHookFull(eventBridge.HandlePostResponse)
	gw.RegisterService("sqs", eventBridge.SQSRedriveHandler())
	gw.RegisterService("events", eventBridge.EventBridgeExtrasHandler())
	gw.RegisterService("kinesis", eventBridge.KinesisConsumersHandler())
	gw.RegisterService("monitoring", eventBridge.CloudWatchCompositeHandler())
	gw.RegisterService("logs", eventBridge.LogsInsightsHandler())
	internalGW.AddPostResponseHook(edgePostHook)
	internalGW.AddPostResponseHook(ctDelivery.HandlePostResponse)
	internalGW.AddPostResponseHook(sseResourceHook)
	internalGW.AddPostResponseHookFull(eventBridge.HandlePostResponse)
	internalGW.RegisterService("sqs", eventBridge.SQSRedriveHandler())
	internalGW.RegisterService("events", eventBridge.EventBridgeExtrasHandler())
	internalGW.RegisterService("kinesis", eventBridge.KinesisConsumersHandler())
	internalGW.RegisterService("monitoring", eventBridge.CloudWatchCompositeHandler())
	internalGW.RegisterService("logs", eventBridge.LogsInsightsHandler())
	lambdaSvc.SetGateway(gw)
	lambdaSvc.SetSTS(stsSvc)
	lambdaPoller = lambda.NewPoller(lambdaSvc, gw, stsSvc)
	lambdaPoller.SetOnStateChange(func(sid, acct, reg, op string) {
		eventBroker.PublishResourceChanged(events.ResourceChangedEvent{
			SessionID: sid,
			AccountID: acct,
			Region:    reg,
			Service:   "lambda",
			Operation: op,
		})
	})
	lambdaSvc.SetPoller(lambdaPoller)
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
	wafAssocSvc.SetOnEvaluate(func(sid, acct, reg, webACLName, ruleName, action string) {
		metricName := "AllowedRequests"
		switch strings.ToUpper(action) {
		case "BLOCK":
			metricName = "BlockedRequests"
		case "COUNT":
			metricName = "CountedRequests"
		}
		if gw == nil {
			return
		}
		caller := seedCaller(sid)
		if caller == nil {
			return
		}
		if reg == "" {
			reg = "us-east-1"
		}
		payload, _ := json.Marshal(map[string]any{
			"Namespace": "AWS/WAFV2",
			"MetricData": []map[string]any{{
				"MetricName": metricName,
				"Value":      1,
				"Unit":       "Count",
				"Dimensions": []map[string]string{
					{"Name": "WebACL", "Value": webACLName},
					{"Name": "Rule", "Value": ruleName},
					{"Name": "Region", "Value": reg},
				},
			}},
		})
		go func() {
			req, err := http.NewRequest(http.MethodPost, "/", bytes.NewReader(payload))
			if err != nil {
				return
			}
			req.Header.Set("X-Amz-Target", "GraniteServiceVersion20100801.PutMetricData")
			req.Header.Set("Content-Type", "application/x-amz-json-1.0")
			gateway.SignRequestV4(req, payload, caller.AccessKeyID, caller.SecretAccessKey, reg, "monitoring", time.Now().UTC())
			rr := httptest.NewRecorder()
			gw.ServeHTTP(rr, req)
		}()
	})
	rec.SetFlowLogSink(func(lctx context.Context, sid, acct, reg, logGroup, line string) {
		shipCWLogs(lctx, sid, acct, reg, logGroup, "arena-flowlogs/"+time.Now().UTC().Format("2006-01-02"), line)
	})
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
	termHandler.SetECS(ecsSvc)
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
	ssmSvc := ssm.NewService(store, docker, ec2Store, termHandler.CheckSSMReadiness)
	gw.RegisterService("ssm", ssmSvc)
	internalGW.RegisterService("ssm", ssmSvc)

	ssoSvc := sso.NewService(store, iamStore, eval, orgsStore)
	gw.RegisterService("sso", ssoSvc)
	gw.RegisterService("identitystore", ssoSvc)
	internalGW.RegisterService("sso", ssoSvc)
	internalGW.RegisterService("identitystore", ssoSvc)

	lambdaInvokeSyncFn := func(lctx context.Context, sid, acct, reg, fnName string, payload []byte) ([]byte, error) {
		res, err := lambdaSvc.Invoke(lctx, sid, acct, reg, fnName, payload, "RequestResponse", "None")
		if err != nil {
			return nil, err
		}
		if res.FunctionError != "" {
			return res.Payload, fmt.Errorf("lambda error (%s): %s", res.FunctionError, string(res.Payload))
		}
		return res.Payload, nil
	}
	sfnSvc = sfn.NewService(store, gw, stsSvc, seedCaller, assumeAccountCaller)
	sfnSvc.SetLambdaInvokerSync(lambdaInvokeSyncFn)
	gw.RegisterService("states", sfnSvc)
	internalGW.RegisterService("states", sfnSvc)

	cfnSvc = cfn.NewService(store, gw, stsSvc, seedCaller, assumeAccountCaller)
	gw.RegisterService("cloudformation", cfnSvc)
	internalGW.RegisterService("cloudformation", cfnSvc)

	pipesSvc = pipes.NewService(store, gw, stsSvc, seedCaller, assumeAccountCaller)
	pipesSvc.SetLambdaInvokerSync(lambdaInvokeSyncFn)
	if edgeBridge != nil {
		edgeBridge.SetAPIGWAuthorizerInvoker(lambdaInvokeSyncFn)
	}
	gw.RegisterService("pipes", pipesSvc)
	internalGW.RegisterService("pipes", pipesSvc)

	rdsSvc = rds.NewService(store, docker, ec2Store, rec, filepath.Join(filepath.Dir(dbPath), "rds-snapshots"))
	rdsSvc.SetOnChange(func(sid string) { go func() { _ = rec.ReconcileNow(ctx, sid) }() })
	gw.RegisterService("rds", rdsSvc)
	gw.RegisterService("rds-data", rdsSvc)
	gw.RegisterService("docdb", rdsSvc)
	internalGW.RegisterService("rds", rdsSvc)
	internalGW.RegisterService("rds-data", rdsSvc)
	internalGW.RegisterService("docdb", rdsSvc)

	ecSvc = elasticache.NewService(store, docker, ec2Store, rec)
	ecSvc.SetOnChange(func(sid string) { go func() { _ = rec.ReconcileNow(ctx, sid) }() })
	gw.RegisterService("elasticache", ecSvc)
	gw.RegisterService("memorydb", ecSvc)
	internalGW.RegisterService("elasticache", ecSvc)
	internalGW.RegisterService("memorydb", ecSvc)

	rsSvc = redshift.NewService(store, docker, ec2Store, rec, gw, seedCaller)
	rsSvc.SetOnChange(func(sid string) { go func() { _ = rec.ReconcileNow(ctx, sid) }() })
	gw.RegisterService("redshift", rsSvc)
	gw.RegisterService("redshift-data", rsSvc)
	internalGW.RegisterService("redshift", rsSvc)
	internalGW.RegisterService("redshift-data", rsSvc)

	cloudmapSvc = cloudmap.NewService(cloudmap.NewStore(store))
	cloudmapSvc.SetOnChange(func(sid string) { go func() { _ = rec.ReconcileNow(ctx, sid) }() })
	gw.RegisterService("servicediscovery", cloudmapSvc)
	internalGW.RegisterService("servicediscovery", cloudmapSvc)
	if ecsSvc != nil {
		ecsSvc.SetCloudMap(cloudmapSvc)
	}

	cicdStore := cicd.NewStore(store)
	ccSvc = cicd.NewCodeCommitService(cicdStore, filepath.Dir(dbPath), "http://127.0.0.1:4566")
	ccSvc.SetActiveSessionFunc(activeSessionID)
	cbSvc := cicd.NewCodeBuildService(cicdStore, docker)
	cdSvc := cicd.NewCodeDeployService(cicdStore)
	cdSvc.SetDocker(docker)
	cdSvc.SetEC2Store(ec2Store)
	cdSvc.SetGateway(gw, seedCaller)
	cdSvc.SetLambdaInvoker(lambdaInvokeSyncFn)
	cdSvc.SetLambdaAliasUpdater(func(lctx context.Context, sid, acct, reg, fnName, aliasName, targetVersion string, routingWeights map[string]float64) error {
		caller := seedCaller(sid)
		if caller == nil {
			return fmt.Errorf("no seed caller for session %s", sid)
		}
		if acct != "" && acct != caller.AccountID {
			var err error
			caller, err = assumeAccountCaller(lctx, sid, acct)
			if err != nil {
				return err
			}
		}
		payload := map[string]any{"FunctionVersion": targetVersion}
		if len(routingWeights) > 0 {
			payload["RoutingConfig"] = map[string]any{"AdditionalVersionWeights": routingWeights}
		}
		raw, _ := json.Marshal(payload)
		path := fmt.Sprintf("/2015-03-31/functions/%s/aliases/%s", url.PathEscape(fnName), url.PathEscape(aliasName))
		req, _ := http.NewRequestWithContext(lctx, http.MethodPut, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		gateway.SignRequestV4(req, raw, caller.AccessKeyID, caller.SecretAccessKey, reg, "lambda", time.Now().UTC())
		rr := httptest.NewRecorder()
		gw.ServeHTTP(rr, req)
		if rr.Code >= 300 {
			return fmt.Errorf("UpdateAlias failed (%d): %s", rr.Code, strings.TrimSpace(rr.Body.String()))
		}
		return nil
	})
	cdSvc.SetECSUpdater(func(ectx context.Context, sid, acct, reg, cluster, service, taskDefinition string) error {
		caller := seedCaller(sid)
		if caller == nil {
			return fmt.Errorf("no seed caller for session %s", sid)
		}
		if acct != "" && acct != caller.AccountID {
			var err error
			caller, err = assumeAccountCaller(ectx, sid, acct)
			if err != nil {
				return err
			}
		}
		raw, _ := json.Marshal(map[string]any{
			"cluster":        cluster,
			"service":        service,
			"taskDefinition": taskDefinition,
		})
		req, _ := http.NewRequestWithContext(ectx, http.MethodPost, "/", bytes.NewReader(raw))
		req.Header.Set("X-Amz-Target", "AmazonEC2ContainerServiceV20141113.UpdateService")
		req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		gateway.SignRequestV4(req, raw, caller.AccessKeyID, caller.SecretAccessKey, reg, "ecs", time.Now().UTC())
		rr := httptest.NewRecorder()
		gw.ServeHTTP(rr, req)
		if rr.Code >= 300 {
			return fmt.Errorf("ECS UpdateService failed (%d): %s", rr.Code, strings.TrimSpace(rr.Body.String()))
		}
		return nil
	})
	cpSvc := cicd.NewCodePipelineService(cicdStore, cbSvc, cdSvc)
	batchSvc = cicd.NewBatchService(cicdStore, docker)
	batchSvc.SetEC2Store(ec2Store)
	batchSvc.SetLogSink(shipCWLogs)
	ecrDockerAuth := func(sid, acct, reg string) string {
		if ecrSvc == nil {
			return ""
		}
		tok := ecrSvc.IssueInternalToken(sid, acct, reg, fmt.Sprintf("arn:aws:iam::%s:role/ArenaAdmin", acct))
		if tok == "" {
			return ""
		}
		authJSON, _ := json.Marshal(map[string]string{"username": "AWS", "password": tok})
		return base64.StdEncoding.EncodeToString(authJSON)
	}
	batchSvc.SetECRAuthFunc(ecrDockerAuth)
	lambdaPool.SetECRAuthFunc(ecrDockerAuth)
	batchSvc.SetRoleAssumer(func(actx context.Context, sid, acct, roleARN, sessionName string) (*sts.CallerIdentity, error) {
		caller := seedCaller(sid)
		if caller == nil {
			return nil, fmt.Errorf("no seed caller")
		}
		return stsSvc.AssumeRoleInternal(actx, caller, roleARN, sessionName, "", "", 900)
	})
	cbSvc.SetLogSink(shipCWLogs)
	cbSvc.SetCodeCommit(ccSvc)
	cbSvc.SetGateway(gw, seedCaller)
	cpSvc.SetCodeCommit(ccSvc)
	cpSvc.SetGateway(gw, seedCaller)
	for _, pair := range []struct {
		name string
		h    gateway.ServiceHandler
	}{
		{"codecommit", ccSvc},
		{"codebuild", cbSvc},
		{"codedeploy", cdSvc},
		{"codepipeline", cpSvc},
		{"batch", batchSvc},
	} {
		gw.RegisterService(pair.name, pair.h)
		internalGW.RegisterService(pair.name, pair.h)
	}

	bedrockSvc := bedrock.NewService(store)
	bedrockSvc.SetLogSink(shipCWLogs)
	gw.RegisterService("bedrock", bedrockSvc)
	gw.RegisterService("bedrock-runtime", bedrockSvc)
	internalGW.RegisterService("bedrock", bedrockSvc)
	internalGW.RegisterService("bedrock-runtime", bedrockSvc)

	backupSvc = backup.NewService(store, filepath.Join(filepath.Dir(dbPath), "backups"))
	backupSvc.SetGateway(gw, seedCaller)
	backupSvc.StartScheduler(ctx)
	dmsSvc := dms.NewService(store)
	dmsSvc.SetGateway(gw, seedCaller)
	datasyncSvc := datasync.NewService(store)
	datasyncSvc.SetGateway(gw, seedCaller)
	datasyncSvc.SetLogSink(shipCWLogs)
	transferSvc = transfer.NewService(store)
	transferSvc.SetGateway(gw, seedCaller)
	nfwSvc := networkfirewall.NewService(store)
	nfwSvc.SetLogSink(shipCWLogs)
	gaSvc = globalaccelerator.NewService(store)
	gaSvc.SetActiveSessionFunc(activeSessionID)
	gaSvc.SetEndpointResolver(func(rctx context.Context, sid, acct, endpointID string) (string, bool) {
		if strings.HasPrefix(endpointID, "i-") && ec2Store != nil {
			var inst ec2cp.Instance
			if ok, _ := ec2Store.Get(rctx, sid, "instance", endpointID, &inst); ok && inst.PrivateIP != "" {
				return "http://" + inst.PrivateIP + ":80", true
			}
		}
		if strings.Contains(endpointID, ":loadbalancer/") {
			parts := strings.Split(endpointID, "/")
			if len(parts) >= 3 {
				return fmt.Sprintf("http://%s.alb.ingress.localhost", parts[len(parts)-2]), true
			}
		}
		return "", false
	})
	ebSvc = elasticbeanstalk.NewService(store, docker)
	ebSvc.SetActiveSessionFunc(activeSessionID)
	ebSvc.SetGateway(gw, seedCaller)
	scSvc := servicecatalog.NewService(store)
	scSvc.SetGateway(gw, seedCaller)
	cfgSvc := configsvc.NewService(store, ec2Store, iamStore)
	cfgSvc.SetGateway(gw, seedCaller)
	cfgSvc.SetAccountAssumer(assumeAccountCaller)
	aaSvc := accessanalyzer.NewService(store, iamStore, orgsStore)
	hsmSvc = cloudhsmv2.NewService(store, ec2Store)
	hsmSvc.SetDocker(docker)
	lfSvc := lakeformation.NewService(store)
	athenaLFCheck := func(lctx context.Context, sid, acct, reg, principalARN, dbName, tableName string) (bool, string) {
		return lfSvc.EnforceAccess(lctx, sid, acct, reg, principalARN, dbName, tableName, "SELECT")
	}
	gw.SetAthenaAccessCheck(athenaLFCheck)
	internalGW.SetAthenaAccessCheck(athenaLFCheck)
	for _, pair := range []struct {
		name string
		h    gateway.ServiceHandler
	}{
		{"backup", backupSvc},
		{"dms", dmsSvc},
		{"datasync", datasyncSvc},
		{"transfer", transferSvc},
		{"network-firewall", nfwSvc},
		{"globalaccelerator", gaSvc},
		{"elasticbeanstalk", ebSvc},
		{"servicecatalog", scSvc},
		{"config", cfgSvc},
		{"accessanalyzer", aaSvc},
		{"cloudhsmv2", hsmSvc},
		{"lakeformation", lfSvc},
	} {
		gw.RegisterService(pair.name, pair.h)
		internalGW.RegisterService(pair.name, pair.h)
	}

	hdStore := heavydata.NewStore(store)
	mskSvc = heavydata.NewMSKService(hdStore, docker, ec2Store)
	mskSvc.SetReconciler(rec)
	mskSvc.SetOnChange(func(sid string) { go func() { _ = rec.ReconcileNow(ctx, sid) }() })
	mqSvc = heavydata.NewMQService(hdStore, docker, ec2Store)
	mqSvc.SetReconciler(rec)
	mqSvc.SetOnChange(func(sid string) { go func() { _ = rec.ReconcileNow(ctx, sid) }() })
	osSvc = heavydata.NewOpenSearchService(hdStore)
	osSvc.SetActiveSessionFunc(activeSessionID)
	osSvc.SetDocker(docker, ec2Store, rec)
	appsyncSvc = heavydata.NewAppSyncService(hdStore)
	appsyncSvc.SetActiveSessionFunc(activeSessionID)
	appsyncSvc.SetLambdaInvoker(lambdaInvokeSyncFn)
	appsyncSvc.SetGateway(gw, seedCaller)
	sesInbox = heavydata.NewSESInbox(hdStore)
	sesInbox.SetActiveSessionFunc(activeSessionID)
	sesInbox.SetEventPublisher(func(pctx context.Context, sid, acct, reg, eventType string, msg heavydata.SESMessage) {
		detail, _ := json.Marshal(map[string]any{"eventType": eventType, "messageId": msg.ID, "from": msg.From, "to": msg.To, "subject": msg.Subject})
		evBody, _ := json.Marshal(map[string]any{"Entries": []map[string]any{{"Source": "aws.ses", "DetailType": "SES Email " + eventType, "Detail": string(detail), "EventBusName": "default"}}})
		if sc := seedCaller(sid); sc != nil {
			req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(evBody)).WithContext(pctx)
			req.Header.Set("Content-Type", "application/x-amz-json-1.1")
			req.Header.Set("X-Amz-Target", "AWSEvents.PutEvents")
			gateway.SignRequestV4(req, evBody, sc.AccessKeyID, sc.SecretAccessKey, reg, "events", time.Now().UTC())
			gw.ServeHTTP(httptest.NewRecorder(), req)
		}
	})
	smtpAddr := resolveBindAddr(bindHost, envOr("ARENA_SMTP_ADDR", ":1025"))
	if smtpSrv, err := sesInbox.StartSMTP(smtpAddr, func() string {
		if sess := sm.Active(); sess != nil {
			return sess.AccountID
		}
		return "111111111111"
	}); err == nil {
		log.Printf("SES SMTP listener listening on %s", smtpSrv.Addr())
		defer func() { _ = smtpSrv.Close() }()
	} else {
		log.Printf("SES SMTP listener skipped on %s: %v", smtpAddr, err)
	}
	for _, pair := range []struct {
		name string
		h    gateway.ServiceHandler
	}{
		{"kafka", mskSvc},
		{"mq", mqSvc},
		{"es", osSvc},
		{"opensearch", osSvc},
		{"appsync", appsyncSvc},
	} {
		gw.RegisterService(pair.name, pair.h)
		internalGW.RegisterService(pair.name, pair.h)
	}

	gdSvc = observability.NewGuardDutyService(store)
	extraStore := extraservices.NewStore(store)
	ssoOIDCSvc := extraservices.NewSSOOIDCService(extraStore)
	ssoOIDCSvc.SetAccountLister(func(lctx context.Context, sid string) []extraservices.SSOAccountInfo {
		accts, err := orgsStore.ListAllAccounts(lctx, sid)
		if err != nil || len(accts) == 0 {
			return nil
		}
		out := make([]extraservices.SSOAccountInfo, 0, len(accts))
		for _, a := range accts {
			out = append(out, extraservices.SSOAccountInfo{
				AccountID:    a.ID,
				AccountName:  a.Name,
				EmailAddress: a.Email,
			})
		}
		return out
	})
	ssoOIDCSvc.SetRoleLister(func(lctx context.Context, sid, targetAcct string) []extraservices.SSORoleInfo {
		roles, err := iamStore.ListPrincipalsByAccount(lctx, sid, targetAcct, "role")
		if err != nil || len(roles) == 0 {
			return nil
		}
		out := make([]extraservices.SSORoleInfo, 0, len(roles))
		for _, r := range roles {
			if strings.HasPrefix(r.Name, "AWSReservedSSO_") || r.Name == "ArenaAdmin" {
				out = append(out, extraservices.SSORoleInfo{RoleName: r.Name, AccountID: targetAcct})
			}
		}
		return out
	})
	ssoOIDCSvc.SetRoleAssumer(func(actx context.Context, sid, targetAcct, roleName string) (*sts.CallerIdentity, error) {
		caller := seedCaller(sid)
		if caller == nil {
			return nil, fmt.Errorf("no seed caller for session %s", sid)
		}
		roleARN := iamStore.ResolveRoleARN(actx, sid, targetAcct, roleName)
		return stsSvc.AssumeRoleInternal(actx, caller, roleARN, "sso-cli-"+roleName, "", "", 3600)
	})
	extraSvc := extraservices.NewService(extraStore)
	route53Svc.SetPrivateCAIssuer(extraSvc.IssueLeafForACM)
	gw.RegisterService("acm", route53Svc.ACMHandler())
	internalGW.RegisterService("acm", route53Svc.ACMHandler())
	cogIDP := cognito.NewIdentityService(store)
	cogIDP.SetRoleAssumer(func(actx context.Context, sid, acct, roleARN, sessionName string) (*sts.CallerIdentity, error) {
		caller := seedCaller(sid)
		if caller == nil {
			return nil, fmt.Errorf("no seed caller")
		}
		return stsSvc.AssumeRoleInternal(actx, caller, roleARN, sessionName, "", "", 3600)
	})
	xraySvc := observability.NewXRayService(store)
	lambdaSvc.SetTraceSink(xraySvc.RecordSegment)
	glueSvc := glue.NewService(store, docker)
	glueSvc.SetGateway(gw, seedCaller)
	glueSvc.SetAccessCheck(func(lctx context.Context, sid, acct, reg, principalARN, dbName, tableName, action string) (bool, string) {
		return lfSvc.EnforceAccess(lctx, sid, acct, reg, principalARN, dbName, tableName, action)
	})
	glueSvc.SetFlociCatalogMirror(func(mctx context.Context, sid, acct, reg, op string, rawBody []byte) ([]byte, int, error) {
		inst, err := emu.Ensure(mctx, sid, acct, reg)
		if err != nil || inst == nil {
			return nil, 0, err
		}
		req, err := http.NewRequestWithContext(mctx, http.MethodPost, strings.TrimRight(inst.BaseURL, "/")+"/", bytes.NewReader(rawBody))
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		req.Header.Set("X-Amz-Target", "AWSGlue."+op)
		sk := inst.SecretAccessKey
		if sk == "" {
			sk = emulator.DefaultFlociSecret
		}
		gateway.SignRequestV4(req, rawBody, acct, sk, reg, "glue", time.Now().UTC())
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, 0, err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return b, resp.StatusCode, nil
	})
	iotSvc = iot.NewService(store)
	iotSvc.SetActiveSessionFunc(activeSessionID)
	iotSvc.SetGateway(gw, seedCaller)
	mqttAddr := resolveBindAddr(bindHost, envOr("ARENA_MQTT_ADDR", ":1883"))
	if bound, err := iotSvc.Broker().Start(mqttAddr); err != nil {
		log.Printf("iot mqtt broker warning (%s): %v", mqttAddr, err)
	} else {
		iotSvc.SetEndpoint(bound.String())
		log.Printf("iot mqtt broker listening on %s", bound.String())
		defer iotSvc.Broker().Close()
	}
	appconfigSvc := appconfig.NewService(store)
	avpSvc := avp.NewService(store)
	for _, pair := range []struct {
		name string
		h    gateway.ServiceHandler
	}{
		{"guardduty", gdSvc},
		{"xray", xraySvc},
		{"cognito-identity", cogIDP},
		{"glue", glueSvc},
		{"iot", iotSvc},
		{"iotdata", iotSvc},
		{"iot-data", iotSvc},
		{"appconfig", appconfigSvc},
		{"appconfigdata", appconfigSvc},
		{"verifiedpermissions", avpSvc},
		{"sso-oidc", ssoOIDCSvc},
		{"portal.sso", ssoOIDCSvc},
		{"acm-pca", extraSvc},
		{"application-autoscaling", extraSvc},
		{"neptune", extraSvc},
		{"swf", extraSvc},
		{"kinesisanalytics", extraSvc},
		{"kinesisanalyticsv2", extraSvc},
		{"account", extraSvc},
	} {
		gw.RegisterService(pair.name, pair.h)
		internalGW.RegisterService(pair.name, pair.h)
	}
	b6Hook := func(sessID, acctID, region, service, op string, r *http.Request, reqBody []byte, status int) {
		if sesInbox != nil && service == "ses" && (op == "SendEmail" || op == "SendRawEmail") && status >= 200 && status < 300 {
			sesInbox.CaptureFromRequest(r.Context(), sessID, acctID, region, reqBody)
		}
		if xraySvc != nil && (service == "apigateway" || service == "states" || service == "dynamodb") {
			now := time.Now().UTC()
			tid, _ := lambda.GenerateXRayTraceHeader(now)
			seg := lambda.BuildXRaySegmentJSON(service+"."+op, tid, now, now, status >= 500)
			xraySvc.RecordSegment(r.Context(), sessID, acctID, region, seg)
		}
	}
	gw.AddPostResponseHook(b6Hook)
	internalGW.AddPostResponseHook(b6Hook)

	billingEst := billing.NewEstimator(store)
	billingEst.WithExtraItems(func(bctx context.Context, sid string) []billing.LineItem {
		sess := sm.Active()
		if sess == nil || sess.ID != sid {
			return nil
		}
		caller := seedCaller(sid)
		if caller == nil {
			return nil
		}
		var out []billing.LineItem
		for _, reg := range sess.Regions {
			// Only query emulator-backed billing items when an emulator is already running (never cold-start).
			if _, ok := emu.Get(sid, sess.AccountID, reg); !ok {
				continue
			}
			qctx, qcancel := context.WithTimeout(bctx, 2*time.Second)
			doCall := func(svc, method, path string, hdrs map[string]string, body []byte) []byte {
				req, err := http.NewRequestWithContext(gateway.WithInternalCall(qctx), method, path, bytes.NewReader(body))
				if err != nil {
					return nil
				}
				for k, v := range hdrs {
					req.Header.Set(k, v)
				}
				if strings.HasPrefix(caller.AccessKeyID, "ASIA") && caller.SessionToken != "" {
					req.Header.Set("X-Amz-Security-Token", caller.SessionToken)
				}
				gateway.SignRequestV4(req, body, caller.AccessKeyID, caller.SecretAccessKey, reg, svc, time.Now().UTC())
				rr := httptest.NewRecorder()
				gw.ServeHTTP(rr, req)
				if rr.Code >= 300 {
					return nil
				}
				return rr.Body.Bytes()
			}
			if raw := doCall("dynamodb", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-amz-json-1.0", "X-Amz-Target": "DynamoDB_20120810.ListTables"}, []byte(`{}`)); len(raw) > 0 {
				var resp struct {
					TableNames []string `json:"TableNames"`
				}
				if json.Unmarshal(raw, &resp) == nil {
					for _, tn := range resp.TableNames {
						out = append(out, billing.LineItem{
							Service: "DynamoDB", AccountID: sess.AccountID, Region: reg, ResourceID: tn,
							UsageQty: 1, UsageUnit: "GB-Mo",
							CurrentUSD: 0.25, MonthlyUSD: 0.25,
						})
					}
				}
			}
			if raw := doCall("s3", http.MethodGet, "/", nil, nil); len(raw) > 0 && reg == sess.Regions[0] {
				var resp struct {
					Buckets []struct {
						Name string `xml:"Name"`
					} `xml:"Buckets>Bucket"`
				}
				if xml.Unmarshal(raw, &resp) == nil {
					for _, bkt := range resp.Buckets {
						out = append(out, billing.LineItem{
							Service: "S3", AccountID: sess.AccountID, Region: reg, ResourceID: bkt.Name,
							UsageQty: 1, UsageUnit: "GB-Mo",
							CurrentUSD: 0.02, MonthlyUSD: 0.02,
						})
					}
				}
			}
			qcancel()
		}
		return out
	})
	billingSvc := billing.NewService(store, billingEst)
	billingSvc.SetGateway(gw, seedCaller)
	billingSvc.SetAlertDispatcher(func(actx context.Context, sid, acct, reg, subType, addr, subject, body string) {
		log.Printf("budgets alert (%s/%s/%s) %s -> %s: %s", sid, acct, reg, subType, addr, subject)
		shipCWLogs(actx, sid, acct, reg, "/aws/budgets/alerts", subType, subject+" | "+body)
	})
	billingSvc.SetManagementAccountFunc(func(mctx context.Context, sid string) string {
		if org, err := orgsStore.GetOrganization(mctx, sid); err == nil && org != nil && org.MasterAccountID != "" {
			return org.MasterAccountID
		}
		if sess := sm.Active(); sess != nil && sess.ID == sid {
			return sess.AccountID
		}
		return ""
	})
	for _, bSvc := range []string{"ce", "budgets", "billing", "freetier", "pricing", "cur"} {
		gw.RegisterService(bSvc, billingSvc)
		internalGW.RegisterService(bSvc, billingSvc)
	}

	resgroupsSvc := resgroups.NewService(store, eval)
	resgroupsSvc.SetGateway(gw, seedCaller)
	gw.RegisterService("tagging", resgroupsSvc)
	gw.RegisterService("resource-groups", resgroupsSvc)
	internalGW.RegisterService("tagging", resgroupsSvc)
	internalGW.RegisterService("resource-groups", resgroupsSvc)

	ramSvc := ram.NewService(store, orgsStore)
	ec2Svc.SetRAMShareResolver(ramSvc.Resolver())
	route53Svc.SetRAMShareResolver(ramSvc.Resolver())
	nfwSvc.SetRAMShareResolver(ramSvc.Resolver())
	gw.RegisterService("ram", ramSvc)
	internalGW.RegisterService("ram", ramSvc)

	sechubSvc := securityhub.NewService(store, iamStore, eval)
	sechubSvc.SetExtraCheck(func(ctx context.Context, sid, acct, reg string) (bool, []securityhub.Finding) {
		if ctDelivery == nil {
			return false, nil
		}
		return ctDelivery.HasActiveTrail(ctx, sid, acct, reg), nil
	})
	gw.RegisterService("securityhub", sechubSvc)
	internalGW.RegisterService("securityhub", sechubSvc)

	cliEnvForSession := func(sess *arena.Session) string {
		reg := ""
		if len(sess.Regions) > 0 {
			reg = sess.Regions[0]
		}
		id := seedCaller(sess.ID)
		if id == nil {
			return fmt.Sprintf("export AWS_ENDPOINT_URL=%s AWS_DEFAULT_REGION=%s", sess.GatewayURL, reg)
		}
		return fmt.Sprintf("export AWS_ENDPOINT_URL=%s AWS_DEFAULT_REGION=%s AWS_ACCESS_KEY_ID=%s AWS_SECRET_ACCESS_KEY=%s",
			sess.GatewayURL, reg, id.AccessKeyID, id.SecretAccessKey)
	}

	rehydrateSessionCaller := func(rctx context.Context, sess arena.Session) ([]string, error) {
		var warnings []string
		if err := stsSvc.LoadSession(rctx, sess.ID); err != nil {
			return nil, fmt.Errorf("load sts session: %w", err)
		}
		if sess.DefaultAccessKeyID != "" {
			if err := stsSvc.ExtendExpiry(rctx, sess.ID, sess.DefaultAccessKeyID, time.Now().UTC().Add(24*time.Hour)); err != nil {
				warnings = append(warnings, fmt.Sprintf("could not extend default access key expiry: %v", err))
			}
			if id, ok := stsSvc.ResolveAccessKey(sess.DefaultAccessKeyID); ok && id.SessionID == sess.ID {
				defaultCallersMu.Lock()
				defaultCallers[sess.ID] = id
				defaultCallersMu.Unlock()
			} else {
				warnings = append(warnings, "default access key was not found in STS vault after load")
			}
		}
		return warnings, nil
	}

	sm.SetOnPause(func(pctx context.Context, sess arena.Session) error {
		sid := sess.ID
		eventBroker.BroadcastSessionExpired(sid, "paused")
		_ = auditWriter.Flush(pctx)
		if eventBridge != nil {
			eventBridge.PauseSession(sid)
		}
		if pipesSvc != nil {
			pipesSvc.PauseSession(sid)
		}
		if sfnSvc != nil {
			sfnSvc.PauseSession(sid)
		}
		if ctDelivery != nil {
			ctDelivery.PauseSession(sid)
		}
		if lambdaPoller != nil {
			lambdaPoller.StopSession(sid)
		}
		lambdaSvc.StopSession(sid)
		_ = lambdaPool.StopSession(pctx, sid)
		if asgSvc != nil {
			asgSvc.StopSession(sid)
		}
		r53Prober.Stop(sid)
		var firstErr error
		if ecsSvc != nil {
			if err := ecsSvc.PauseSession(pctx, sid); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		if err := tcpProxies.PauseSession(pctx, sid); err != nil && firstErr == nil {
			firstErr = err
		}
		if nlb := elbv2Svc.NLBListeners(); nlb != nil {
			nlb.StopSession(sid)
		}
		if ecrSvc != nil {
			ecrSvc.PauseSession(sid)
		}
		if err := rec.PauseSession(pctx, sid); err != nil && firstErr == nil {
			firstErr = err
		}
		if rdsSvc != nil {
			_ = rdsSvc.PauseSession(pctx, sid)
		}
		if ecSvc != nil {
			_ = ecSvc.PauseSession(pctx, sid)
		}
		if rsSvc != nil {
			_ = rsSvc.PauseSession(pctx, sid)
		}
		if eksSvc != nil {
			_ = eksSvc.PauseSession(pctx, sid)
		}
		if mqSvc != nil {
			_ = mqSvc.PauseSession(pctx, sid)
		}
		if mskSvc != nil {
			_ = mskSvc.PauseSession(pctx, sid)
		}
		if err := emu.PauseSession(pctx, sid); err != nil && firstErr == nil {
			firstErr = err
		}
		defaultCallersMu.Lock()
		delete(defaultCallers, sid)
		defaultCallersMu.Unlock()
		eval.Invalidate(sid)
		return firstErr
	})

	sm.SetOnResume(func(rctx context.Context, sess arena.Session) ([]string, error) {
		sid := sess.ID
		warnings, err := rehydrateSessionCaller(rctx, sess)
		if err != nil {
			return warnings, err
		}
		if sess.TunnelToken != "" {
			rec.SetTunnelToken(sid, sess.TunnelToken)
		}
		rec.SetAirGapped(sess.AirGapped)
		ecsSvc.SetAirGapped(sess.AirGapped)
		recreated, emuErr := emu.ResumeOrReattachSession(rctx, sid)
		if emuErr != nil {
			return warnings, fmt.Errorf("resume emulator: %w", emuErr)
		}
		if recreated {
			if sess.Persistent {
				warnings = append(warnings, "Floci container was missing or exited and was recreated from persistent volume storage.")
			} else {
				warnings = append(warnings, "Floci container was missing or exited and was recreated; in-memory S3/DynamoDB/SQS/KMS state was reset.")
			}
		}
		if gw != nil {
			gw.ResetClients()
		}
		if internalGW != nil {
			internalGW.ResetClients()
		}
		if err := rec.ResumeSession(rctx, sid); err != nil {
			warnings = append(warnings, fmt.Sprintf("reconciler resume warning: %v", err))
		}
		if route53Svc != nil {
			if err := route53Svc.LoadSession(rctx, sid); err != nil {
				warnings = append(warnings, fmt.Sprintf("route53 reload warning: %v", err))
			}
		}
		if err := rec.ReconcileNow(rctx, sid); err != nil {
			warnings = append(warnings, fmt.Sprintf("reconcile warning: %v", err))
		}
		elbv2Svc.RehydrateNLBListeners(rctx, sid)
		if err := tcpProxies.ResumeSession(rctx, sid); err != nil {
			warnings = append(warnings, fmt.Sprintf("tcp proxy resume warning: %v", err))
		}
		if ecsSvc != nil {
			if err := ecsSvc.ResumeSession(rctx, sid); err != nil {
				warnings = append(warnings, fmt.Sprintf("ecs resume warning: %v", err))
			}
		}
		if rdsSvc != nil {
			_ = rdsSvc.ResumeSession(rctx, sid)
		}
		if ecSvc != nil {
			_ = ecSvc.ResumeSession(rctx, sid)
		}
		if rsSvc != nil {
			_ = rsSvc.ResumeSession(rctx, sid)
		}
		if eksSvc != nil {
			eksSvc.ClearStopped(sid)
			_ = eksSvc.ResumeSession(rctx, sid)
		}
		if mqSvc != nil {
			_ = mqSvc.ResumeSession(rctx, sid)
		}
		if mskSvc != nil {
			_ = mskSvc.ResumeSession(rctx, sid)
		}
		lambdaPool.ClearStopped(sid)
		lambdaSvc.ClearStopped(sid)
		if lambdaPoller != nil {
			lambdaPoller.StartSession(sid)
		}
		if asgSvc != nil {
			asgSvc.StartSession(sid)
		}
		r53Prober.Start(ctx, sid)
		if eventBridge != nil {
			eventBridge.StartSession(sid)
		}
		if pipesSvc != nil {
			pipesSvc.StartSession(sid)
		}
		if ctDelivery != nil {
			ctDelivery.StartSession(sid)
		}
		return warnings, nil
	})

	sm.SetOnBeforeRestore(func(bctx context.Context, sid string) error {
		if eventBridge != nil {
			eventBridge.PauseSession(sid)
		}
		if pipesSvc != nil {
			pipesSvc.PauseSession(sid)
		}
		if sfnSvc != nil {
			sfnSvc.PauseSession(sid)
		}
		if ctDelivery != nil {
			_ = auditWriter.Flush(bctx)
			ctDelivery.PauseSession(sid)
		}
		if lambdaPoller != nil {
			lambdaPoller.StopSession(sid)
		}
		lambdaSvc.StopSession(sid)
		_ = lambdaPool.StopSession(bctx, sid)
		if asgSvc != nil {
			asgSvc.StopSession(sid)
		}
		r53Prober.Stop(sid)
		if ecsSvc != nil {
			_ = ecsSvc.StopSession(bctx, sid)
		}
		if mqSvc != nil {
			_ = mqSvc.StopSession(bctx, sid)
		}
		if mskSvc != nil {
			_ = mskSvc.StopSession(bctx, sid)
		}
		if transferSvc != nil {
			_ = transferSvc.StopSession(bctx, sid)
		}
		if ebSvc != nil {
			_ = ebSvc.StopSession(bctx, sid)
		}
		if osSvc != nil {
			osSvc.StopSession(sid)
		}
		if iotSvc != nil {
			iotSvc.StopSession(sid)
		}
		if osSvc != nil {
			osSvc.StopSession(sid)
		}
		_ = tcpProxies.StopSession(bctx, sid)
		if nlb := elbv2Svc.NLBListeners(); nlb != nil {
			nlb.StopSession(sid)
		}
		_ = rec.PauseSession(bctx, sid)
		if ctrs, _, _, err := docker.ListResourcesByLabel(bctx, "aws-arena.session", sid); err == nil {
			for _, ctr := range ctrs {
				if ctr.Labels["aws-arena.role"] == "ec2" {
					_ = docker.StopRemoveContainer(bctx, ctr.ID)
				}
			}
		}
		defaultCallersMu.Lock()
		delete(defaultCallers, sid)
		defaultCallersMu.Unlock()
		stsSvc.PurgeSession(sid)
		eval.Invalidate(sid)
		if route53Svc != nil {
			route53Svc.ClearSession(sid)
		}
		if wafAssocSvc != nil {
			wafAssocSvc.ClearSession(sid)
		}
		if edgeBridge != nil {
			edgeBridge.ClearSession(sid)
		}
		if imdsSrv != nil {
			imdsSrv.ClearSession(sid)
		}
		sniCertMu.Lock()
		for k := range sniCertCache {
			if strings.HasPrefix(k, sid+"|") {
				delete(sniCertCache, k)
			}
		}
		sniCertMu.Unlock()
		elbv2Svc.ClearSession(sid)
		return nil
	})

	sm.SetOnAfterRestore(func(actx context.Context, sess arena.Session) ([]string, error) {
		sid := sess.ID
		warnings, err := rehydrateSessionCaller(actx, sess)
		if err != nil {
			return warnings, err
		}
		if sess.TunnelToken != "" {
			rec.SetTunnelToken(sid, sess.TunnelToken)
		}
		rec.SetAirGapped(sess.AirGapped)
		ecsSvc.SetAirGapped(sess.AirGapped)
		if err := rec.ResumeSession(actx, sid); err != nil {
			warnings = append(warnings, fmt.Sprintf("reconciler resume warning after restore: %v", err))
		}
		if route53Svc != nil {
			if err := route53Svc.LoadSession(actx, sid); err != nil {
				warnings = append(warnings, fmt.Sprintf("route53 reload warning: %v", err))
			}
		}
		tcpProxies.ClearStopped(sid)
		if err := rec.ReconcileNow(actx, sid); err != nil {
			warnings = append(warnings, fmt.Sprintf("reconcile warning after restore: %v", err))
		}
		elbv2Svc.RehydrateNLBListeners(actx, sid)
		if ecsSvc != nil {
			if err := ecsSvc.ResumeSession(actx, sid); err != nil {
				warnings = append(warnings, fmt.Sprintf("ecs resume warning after restore: %v", err))
			}
		}
		if eksSvc != nil {
			eksSvc.ClearStopped(sid)
			_ = eksSvc.ResumeSession(actx, sid)
		}
		lambdaPool.ClearStopped(sid)
		lambdaSvc.ClearStopped(sid)
		if lambdaPoller != nil {
			lambdaPoller.StartSession(sid)
		}
		if asgSvc != nil {
			asgSvc.StartSession(sid)
		}
		r53Prober.Start(ctx, sid)
		if eventBridge != nil {
			eventBridge.StartSession(sid)
		}
		if pipesSvc != nil {
			pipesSvc.StartSession(sid)
		}
		if ctDelivery != nil {
			ctDelivery.StartSession(sid)
		}
		return warnings, nil
	})

	if err := sm.ReattachOrPauseOnBoot(ctx); err != nil {
		log.Printf("boot reattach/pause: %v", err)
	}

	runner := &arena.Runner{
		Exec: buildActionExecutor(gw, stsSvc, seedCaller, sm, ec2Store, docker),
		Deps: buildCheckDeps(sm, ec2Store, iamStore, eval, gw, stsSvc, orgsStore, ctSvc, lambdaSvc, elbv2Svc, ctTrailSvc, ecrSvc, ecsSvc, eksSvc, route53Svc, termHandler, seedCaller),
		OnSessionStarted: func(sess *arena.Session) string {
			rec.SetAirGapped(sess.AirGapped)
			if err := sm.SetTunnelToken(ctx, sess.ID, rec.TunnelToken(sess.ID)); err != nil {
				log.Printf("persist tunnel token (%s): %v", sess.ID, err)
			}
			ecsSvc.SetAirGapped(sess.AirGapped)
			ecsSvc.StartSession(sess.ID)
			if asgSvc != nil {
				asgSvc.StartSession(sess.ID)
			}
			if eventBridge != nil {
				eventBridge.StartSession(sess.ID)
			}
			if pipesSvc != nil {
				pipesSvc.StartSession(sess.ID)
			}
			if ctDelivery != nil {
				ctDelivery.StartSession(sess.ID)
			}
			lambdaPoller.StartSession(sess.ID)
			r53Prober.Start(ctx, sess.ID)
			if sess.BootstrapOrg {
				if _, err := orgsSvc.CreateOrganization(ctx, sess.ID, sess.AccountID, "ALL"); err != nil {
					log.Printf("bootstrap org (%s): %v", sess.ID, err)
				}
				if _, _, err := ssoSvc.SeedPortalDefaults(ctx, sess.ID, sess.AccountID); err != nil {
					log.Printf("bootstrap sso (%s): %v", sess.ID, err)
				}
			}
			id := seedCaller(sess.ID)
			if id == nil {
				return fmt.Sprintf("export AWS_ENDPOINT_URL=%s AWS_DEFAULT_REGION=%s", sess.GatewayURL, sess.Regions[0])
			}
			if err := sm.SetDefaultAccessKeyID(ctx, sess.ID, id.AccessKeyID); err != nil {
				log.Printf("persist default access key (%s): %v", sess.ID, err)
			}
			return fmt.Sprintf("export AWS_ENDPOINT_URL=%s AWS_DEFAULT_REGION=%s AWS_ACCESS_KEY_ID=%s AWS_SECRET_ACCESS_KEY=%s",
				sess.GatewayURL, sess.Regions[0], id.AccessKeyID, id.SecretAccessKey)
		},
	}
	arenaAPI := arena.NewAPIHandlerWithOptions(sm, scens, runner, arena.APIOptions{
		Registry:    reg,
		CustomStore: arena.NewCustomScenarioStore(store),
		Progress:    arena.NewProgressStore(store),
		Study:       study.NewService(store),
		CLIEnv:      cliEnvForSession,
	})
	bffHandler := bff.New(bff.Deps{
		Store:         store,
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
		SSM:           ssmSvc,
		SSO:           ssoSvc,
		SecurityHub:   sechubSvc,
		SESInbox:      sesInbox,
		Events:        eventBroker,
		DefaultCaller: seedCaller,
	})
	imdsSrv = imds.NewServer(ec2Store, iamStore, stsSvc, func() string {
		if s := sm.Active(); s != nil {
			return s.ID
		}
		return ""
	})
	imdsSrv.SetTunnelTokenFunc(rec.TunnelToken)

	arenaSPA := newSPAHandler(envOr("ARENA_WEB_DIST", "/app/web/arena"))
	consoleSPA := newSPAHandler(envOr("CONSOLE_WEB_DIST", "/app/web/console"))

	tlsDir := envOr("ARENA_TLS_DIR", filepath.Join(filepath.Dir(dbPath), "tls"))
	tlsCertPath, tlsKeyPath, tlsCACertPath, err := gateway.EnsureLocalTLS(tlsDir)
	if err != nil {
		log.Fatalf("ensure local TLS: %v", err)
	}
	caCertPEM, err := os.ReadFile(tlsCACertPath)
	if err != nil {
		log.Fatalf("read local CA cert: %v", err)
	}

	hostRouter := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if idx := strings.IndexByte(host, ':'); idx >= 0 {
			host = host[:idx]
		}
		if !strings.HasSuffix(host, ".localhost") && host != "localhost" && route53Svc != nil {
			if sess := sm.Active(); sess != nil {
				if targetHost, ok := route53Svc.ResolveCustomDomainTarget(r.Context(), sess.ID, host); ok {
					host = targetHost
					r.Host = targetHost
				}
			}
		}
		switch {
		case strings.HasSuffix(host, ".console.localhost"):
			if strings.HasPrefix(r.URL.Path, "/api/console/") {
				if !localguard.CheckConsoleBFF(w, r) {
					return
				}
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
			if strings.HasPrefix(r.URL.Path, "/ws/terminal/ecs/") {
				taskID := strings.TrimPrefix(r.URL.Path, "/ws/terminal/ecs/")
				termHandler.ServeECSExec(w, r, taskID)
				return
			}
			if r.URL.Path == "/ws/iot/mqtt" && iotSvc != nil {
				iotSvc.Broker().ServeWS(w, r)
				return
			}
			consoleSPA.ServeHTTP(w, r)
		case strings.HasSuffix(host, ".alb.ingress.localhost") || strings.HasSuffix(host, ".nlb.ingress.localhost"):
			sess := sm.Active()
			if sess == nil {
				http.Error(w, "no active session", http.StatusServiceUnavailable)
				return
			}
			inProto := "HTTP"
			inPort := 80
			if r.TLS != nil {
				inProto = "HTTPS"
				inPort = 443
			}
			if _, pStr, err := net.SplitHostPort(r.Host); err == nil {
				if p, pErr := strconv.Atoi(pStr); pErr == nil && p > 0 {
					inPort = p
				}
			}
			res := elbv2Svc.RouteRequest(r.Context(), sess.ID, elbv2.RouteReq{
				Host:     host,
				Port:     inPort,
				Protocol: inProto,
				Method:   r.Method,
				Path:     r.URL.Path,
				Query:    r.URL.Query(),
				Headers:  r.Header,
				SourceIP: r.RemoteAddr,
				Cookies:  r.Cookies(),
				External: r.Header.Get("X-Arena-VPC-Internal") != "1",
			})
			if !res.Matched {
				http.Error(w, "load balancer not found", http.StatusNotFound)
				return
			}
			albStart := time.Now()
			origW := w
			albStatus := &statusRecorder{ResponseWriter: origW, code: http.StatusOK}
			w = albStatus
			defer func() {
				if eventBridge != nil && res.LoadBalancer != nil {
					eventBridge.RecordALBMetric(sess.ID, res.LoadBalancer.AccountID, res.LoadBalancer.Region, res.LoadBalancer.ARN, albStatus.code, float64(time.Since(albStart).Microseconds())/1000.0)
				}
			}()
			if res.LoadBalancer != nil && wafAssocSvc.HasAssociationForAccount(r.Context(), sess.ID, res.LoadBalancer.AccountID, res.LoadBalancer.ARN) {
				var rawBody []byte
				if r.Body != nil {
					origBody := r.Body
					rawBody, _ = io.ReadAll(io.LimitReader(origBody, 4<<20))
					r.Body = &multiReadCloser{
						Reader: io.MultiReader(bytes.NewReader(rawBody), origBody),
						Closer: origBody,
					}
				}
				if blocked, st, hdrs, rb := wafAssocSvc.EvaluateRequestForAccount(r.Context(), sess.ID, res.LoadBalancer.AccountID, res.LoadBalancer.ARN, r, rawBody); blocked {
					if r.Body != nil {
						_ = r.Body.Close()
					}
					for k, v := range hdrs {
						if strings.ContainsAny(k, "\r\n\x00") || strings.ContainsAny(v, "\r\n\x00") {
							continue
						}
						w.Header().Set(k, v)
					}
					w.WriteHeader(st)
					_, _ = w.Write([]byte(rb))
					return
				}
			}
			if res.SetCookie != nil {
				http.SetCookie(w, res.SetCookie)
			}
			if res.RedirectStatus > 0 {
				http.Redirect(w, r, res.RedirectLocation, res.RedirectStatus)
				return
			}
			if res.FixedStatus > 0 {
				if res.FixedContentType != "" {
					w.Header().Set("Content-Type", res.FixedContentType)
				}
				w.WriteHeader(res.FixedStatus)
				_, _ = w.Write([]byte(res.FixedBody))
				return
			}
			if res.TargetType == "lambda" {
				lresp, err := elbv2Svc.InvokeLambdaTarget(r.Context(), sess.ID, res, r)
				if err != nil {
					http.Error(w, "lambda target error: "+err.Error(), http.StatusBadGateway)
					return
				}
				status := lresp.StatusCode
				if status < 100 || status > 599 {
					status = http.StatusBadGateway
				}
				for k, v := range lresp.Headers {
					switch strings.ToLower(strings.TrimSpace(k)) {
					case "connection", "keep-alive", "proxy-authenticate", "proxy-authorization",
						"te", "trailer", "transfer-encoding", "upgrade", "host", "content-length":
						continue
					}
					if strings.ContainsAny(k, "\r\n\x00") || strings.ContainsAny(v, "\r\n\x00") {
						continue
					}
					w.Header().Set(k, v)
				}
				body := []byte(lresp.Body)
				if lresp.IsBase64Encoded {
					if dec, dErr := base64.StdEncoding.DecodeString(lresp.Body); dErr == nil {
						body = dec
					}
				}
				w.WriteHeader(status)
				_, _ = w.Write(body)
				return
			}
			if res.Listener != nil && strings.EqualFold(res.Listener.Protocol, "TCP") {
				http.Error(w, "NLB TCP listener does not accept HTTP proxy requests", http.StatusBadGateway)
				return
			}
			if res.RouterMgmtIP == "" || res.TargetIP == "" {
				http.Error(w, "load balancer target VPC router tunnel not ready", http.StatusBadGateway)
				return
			}
			elbv2.NewStreamingReverseProxy(res.RouterMgmtIP, res.TunnelToken, res.TargetIP, res.TargetPort, strings.ToLower(inProto), inPort).ServeHTTP(w, r)
		case strings.HasSuffix(host, ".lambda-url.ingress.localhost"):
			edgeBridge.ServeLambdaURL(w, r)
		case strings.HasSuffix(host, ".apigw.ingress.localhost"):
			edgeBridge.ServeAPIGW(w, r)
		case strings.HasSuffix(host, ".cf.ingress.localhost"):
			edgeBridge.ServeCloudFront(w, r)
		case strings.HasSuffix(host, ".appsync.ingress.localhost") && appsyncSvc != nil:
			appsyncSvc.ServeGraphQL(w, r)
		case strings.HasSuffix(host, ".opensearch.ingress.localhost") && osSvc != nil:
			osSvc.ServeOpenSearch(w, r)
		case strings.HasSuffix(host, ".ga.ingress.localhost") && gaSvc != nil:
			gaSvc.ServeGA(w, r)
		case strings.HasSuffix(host, ".eb.ingress.localhost") && ebSvc != nil:
			ebSvc.ServeEB(w, r)
		case strings.HasSuffix(host, ".ingress.localhost"):
			sess := sm.Active()
			if sess == nil {
				http.Error(w, "no active session", http.StatusServiceUnavailable)
				return
			}
			routerName, targetIP, port, ok := rec.ResolveIngressTargetForSession(sess.ID, host)
			if !ok {
				http.Error(w, "ingress target not found", http.StatusNotFound)
				return
			}
			mgmtIP, token := rec.RouterTunnelByName(routerName)
			if mgmtIP == "" || targetIP == "" {
				http.Error(w, "upstream VPC router tunnel not ready", http.StatusBadGateway)
				return
			}
			inProto := "http"
			inPort := 80
			if r.TLS != nil {
				inProto = "https"
				inPort = 443
			}
			if _, pStr, err := net.SplitHostPort(r.Host); err == nil {
				if p, pErr := strconv.Atoi(pStr); pErr == nil && p > 0 {
					inPort = p
				}
			}
			rp := elbv2.NewStreamingReverseProxy(mgmtIP, token, targetIP, port, inProto, inPort)
			rp.ErrorHandler = func(rw http.ResponseWriter, _ *http.Request, err error) {
				msg := fmt.Sprintf("EC2 target %s:%d unreachable via VPC (%v). Ensure a service is listening on port %d inside the instance (use Connect/CloudShell), Security Group allows inbound TCP %d, and for custom ports use <public-ip-dashed>-p<PORT>.ingress.localhost:8080.", targetIP, port, err, port, port)
				http.Error(rw, msg, http.StatusBadGateway)
			}
			rp.ServeHTTP(w, r)
		default:
			if strings.HasPrefix(r.URL.Path, "/eks-oidc/") && eksSvc != nil {
				eksSvc.OIDCHandler().ServeHTTP(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/git/") && ccSvc != nil {
				if !localguard.CheckGitHTTP(w, r) {
					return
				}
				ccSvc.GitHTTPHandler().ServeHTTP(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/arena/sessions/") && strings.HasSuffix(r.URL.Path, "/ses-inbox") && sesInbox != nil {
				if !localguard.CheckPortalAPI(w, r) {
					return
				}
				sid := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/arena/sessions/"), "/ses-inbox")
				acct := ""
				if sess := sm.Active(); sess != nil && sess.ID == sid {
					acct = sess.AccountID
				}
				sesInbox.ServeHTTP(w, r, sid, acct)
				return
			}
			if r.Method == http.MethodGet && r.URL.Path == "/api/arena/ca.pem" {
				if !localguard.CheckPortalAPI(w, r) {
					return
				}
				w.Header().Set("Content-Type", "application/x-pem-file")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(caCertPEM)
				return
			}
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
	internalMux.Handle("/eks-oidc/", eksSvc.OIDCHandler())
	internalMux.HandleFunc("/v2/credentials/", ecsSvc.HandleContainerCredentials)
	internalMux.HandleFunc("/v4/", ecsSvc.HandleTaskMetadataV4)
	internalMux.HandleFunc("/internal/ecs/credentials/", ecsSvc.HandleContainerCredentials)
	internalMux.Handle("/", internalGW)

	gwAddr := resolveBindAddr(bindHost, ":4566")
	tlsAddr := resolveBindAddr(bindHost, envOr("ARENA_TLS_ADDR", ":4567"))
	tlsCAKeyPath := filepath.Join(tlsDir, "ca-key.pem")
	internalAddr := resolveBindAddr(bindHost, ":4568")
	imdsAddr := resolveBindAddr(bindHost, ":4569")
	ecrAddr := resolveBindAddr(bindHost, ":5000")
	ingressTLSAddr := resolveBindAddr(bindHost, envOr("ARENA_INGRESS_TLS_ADDR", ":8443"))
	portalAddr := resolveBindAddr(bindHost, ":8080")
	defaultIngressDomains := []string{
		"localhost",
		"127.0.0.1",
		"*.alb.ingress.localhost",
		"*.nlb.ingress.localhost",
		"*.cf.ingress.localhost",
		"*.apigw.ingress.localhost",
		"*.lambda-url.ingress.localhost",
		"*.appsync.ingress.localhost",
		"*.opensearch.ingress.localhost",
		"*.ga.ingress.localhost",
		"*.eb.ingress.localhost",
	}
	ingressTLSConfig := &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			sni := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(hello.ServerName), "."))
			if sni == "" {
				sni = "localhost"
			}
			sessID := ""
			var acmDomains []string
			if sess := sm.Active(); sess != nil {
				sessID = sess.ID
				if route53Svc != nil {
					if cert, ok := route53Svc.GetIssuedTLSCertificate(sess.ID, sni); ok {
						return cert, nil
					}
					acmDomains = route53Svc.IssuedCertDomains(sess.ID)
				}
			}
			matchedPattern := ""
			isDefaultIngress := false
			for _, pat := range defaultIngressDomains {
				if matchTLSDomain(pat, sni) {
					matchedPattern = pat
					isDefaultIngress = true
					break
				}
			}
			if matchedPattern == "" {
				for _, pat := range acmDomains {
					if matchTLSDomain(pat, sni) {
						matchedPattern = pat
						break
					}
				}
			}
			if matchedPattern == "" {
				return nil, fmt.Errorf("no issued local or ACM certificate matches SNI %q", sni)
			}
			cacheKey := sessID + "|" + matchedPattern
			names := []string{matchedPattern}
			if isDefaultIngress {
				names = defaultIngressDomains
				cacheKey = "__default_ingress__"
			} else if sni != matchedPattern {
				names = append(names, sni)
			}
			sniCertMu.Lock()
			if cached, ok := sniCertCache[cacheKey]; ok {
				sniCertMu.Unlock()
				return cached, nil
			}
			sniCertMu.Unlock()
			cert, err := gateway.IssueLeafCert(tlsCACertPath, tlsCAKeyPath, names)
			if err != nil {
				return nil, err
			}
			sniCertMu.Lock()
			sniCertCache[cacheKey] = &cert
			sniCertMu.Unlock()
			return &cert, nil
		},
	}

	gwHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/git/") && ccSvc != nil {
			if !localguard.CheckGitHTTP(w, r) {
				return
			}
			ccSvc.GitHTTPHandler().ServeHTTP(w, r)
			return
		}
		gw.ServeHTTP(w, r)
	})
	gwSrv := &http.Server{Addr: gwAddr, Handler: gwHandler, ReadHeaderTimeout: 10 * time.Second}
	gwTLSSrv := &http.Server{Addr: tlsAddr, Handler: gwHandler, ReadHeaderTimeout: 10 * time.Second}
	internalSrv := &http.Server{Addr: internalAddr, Handler: internalMux, ReadHeaderTimeout: 10 * time.Second}
	imdsHTTPSrv := &http.Server{Addr: imdsAddr, Handler: imdsSrv, ReadHeaderTimeout: 10 * time.Second}
	ecrHTTPSrv := &http.Server{Addr: ecrAddr, Handler: ecrSvc.RegistryHandler(), ReadHeaderTimeout: 10 * time.Second}
	ingressTLSSrv := &http.Server{Addr: ingressTLSAddr, Handler: hostRouter, TLSConfig: ingressTLSConfig, ReadHeaderTimeout: 10 * time.Second}
	portalSrv := &http.Server{Addr: portalAddr, Handler: hostRouter, ReadHeaderTimeout: 10 * time.Second}

	servers := []*http.Server{gwSrv, gwTLSSrv, internalSrv, imdsHTTPSrv, ecrHTTPSrv, ingressTLSSrv, portalSrv}
	errCh := make(chan error, len(servers))
	startHTTP := func(label string, srv *http.Server, fn func() error) {
		go func() {
			log.Print(label)
			if err := fn(); err != nil && err != http.ErrServerClosed {
				errCh <- fmt.Errorf("%s: %w", srv.Addr, err)
			}
		}()
	}

	startHTTP(fmt.Sprintf("AWS API Gateway listening on %s", gwAddr), gwSrv, gwSrv.ListenAndServe)
	startHTTP(fmt.Sprintf("AWS API Gateway (HTTPS) listening on %s", tlsAddr), gwTLSSrv, func() error {
		return gwTLSSrv.ListenAndServeTLS(tlsCertPath, tlsKeyPath)
	})
	startHTTP(fmt.Sprintf("Internal VPC/EKS/ECS listener on %s", internalAddr), internalSrv, internalSrv.ListenAndServe)
	startHTTP(fmt.Sprintf("IMDSv2 listener on %s", imdsAddr), imdsHTTPSrv, imdsHTTPSrv.ListenAndServe)
	startHTTP(fmt.Sprintf("ECR OCI v2 registry listening on %s", ecrAddr), ecrHTTPSrv, ecrHTTPSrv.ListenAndServe)
	startHTTP(fmt.Sprintf("Ingress HTTPS listener (local CA + ACM SNI) on %s", ingressTLSAddr), ingressTLSSrv, func() error {
		return ingressTLSSrv.ListenAndServeTLS("", "")
	})
	startHTTP(fmt.Sprintf("AWS Arena Portal & Console router listening on %s", portalAddr), portalSrv, portalSrv.ListenAndServe)

	var srvErr error
	select {
	case <-ctx.Done():
		log.Printf("received shutdown signal; draining servers...")
	case srvErr = <-errCh:
		log.Printf("server error: %v; shutting down...", srvErr)
	}
	cancel()
	eventBroker.Close()
	sm.CloseSubscribers()

	shutCtx, shutCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutCancel()
	var shutWG sync.WaitGroup
	for _, srv := range servers {
		shutWG.Add(1)
		go func(s *http.Server) {
			defer shutWG.Done()
			if err := s.Shutdown(shutCtx); err != nil {
				log.Printf("shutdown %s: %v", s.Addr, err)
			}
		}(srv)
	}
	shutWG.Wait()

	if sess := sm.Active(); sess != nil {
		sid := sess.ID
		drained := make(chan struct{})
		go func() {
			defer close(drained)
			// Drain background goroutines without destroying persistent session containers.
			persCtx, persCancel := context.WithTimeout(context.Background(), 2*time.Second)
			persistent := isSessionPersistent(persCtx, store, sid)
			persCancel()
			if eventBridge != nil {
				if persistent {
					eventBridge.PauseSession(sid)
				} else {
					eventBridge.StopSession(sid)
				}
			}
			if ctDelivery != nil {
				if persistent {
					ctDelivery.PauseSession(sid)
				} else {
					ctDelivery.StopSession(sid)
				}
			}
			if lambdaPoller != nil {
				lambdaPoller.StopSession(sid)
			}
			lambdaSvc.StopSession(sid)
			if asgSvc != nil {
				asgSvc.StopSession(sid)
			}
		}()
		select {
		case <-drained:
		case <-time.After(5 * time.Second):
			log.Printf("background manager drain timed out after 5s; continuing shutdown")
		}
	}

	drainCtx, drainCancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := auditWriter.Close(drainCtx); err != nil {
		log.Printf("audit writer close timed out: %v", err)
	}
	drainCancel()

	if srvErr != nil {
		r53Prober.StopAll()
		_ = store.Close()
		os.Exit(1)
	}
}

func isSessionPersistent(ctx context.Context, store *db.Store, sid string) bool {
	if store == nil || sid == "" {
		return true
	}
	var persistent int
	if err := store.ReadDB().QueryRowContext(ctx, `SELECT persistent FROM sessions WHERE id = ?`, sid).Scan(&persistent); err != nil {
		log.Printf("check session persistence (%s): %v; preserving data", sid, err)
		return true
	}
	return persistent != 0
}

type asgHealthAdapter struct {
	elb *elbv2.Service
}

func (a asgHealthAdapter) CheckTargetGroupHealth(ctx context.Context, sid, acct, reg, tgARN string) ([]autoscaling.TargetHealth, error) {
	descs, err := a.elb.GetTargetGroupHealth(ctx, sid, acct, reg, tgARN)
	if err != nil {
		return nil, err
	}
	out := make([]autoscaling.TargetHealth, 0, len(descs))
	for _, d := range descs {
		out = append(out, autoscaling.TargetHealth{TargetID: d.TargetID, State: d.State})
	}
	return out, nil
}

func matchTLSDomain(pattern, host string) bool {
	p := strings.ToLower(strings.TrimSuffix(pattern, "."))
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	if p == h {
		return true
	}
	if strings.HasPrefix(p, "*.") {
		suffix := p[1:] // ".example.com"
		if strings.HasSuffix(h, suffix) {
			label := strings.TrimSuffix(h, suffix)
			return label != "" && !strings.Contains(label, ".")
		}
	}
	return false
}

func parseInvalidationPaths(reqBody []byte) []string {
	var inv struct {
		Paths struct {
			Items []string `xml:"Items>Path"`
		} `xml:"Paths"`
	}
	if xml.Unmarshal(reqBody, &inv) != nil {
		return nil
	}
	out := make([]string, 0, len(inv.Paths.Items))
	for _, p := range inv.Paths.Items {
		prefix := strings.TrimSuffix(strings.TrimSpace(p), "*")
		if prefix == "" {
			prefix = "/"
		}
		out = append(out, prefix)
	}
	return out
}

func extractLambdaNameFromURI(uri string) string {
	idx := strings.Index(uri, ":function:")
	if idx < 0 {
		return ""
	}
	rest := uri[idx+len(":function:"):]
	for _, sep := range []string{"/", ":"} {
		if j := strings.Index(rest, sep); j >= 0 {
			rest = rest[:j]
		}
	}
	return strings.TrimSpace(rest)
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

func buildActionExecutor(gw *gateway.Gateway, stsSvc *sts.Service, getCaller func(string) *sts.CallerIdentity, sm *arena.SessionManager, ec2Store *ec2cp.Store, docker dockerctl.Client) arena.ActionExecutor {
	return func(ctx context.Context, step arena.ActionStep) (map[string]any, error) {
		sess := sm.Active()
		if sess == nil {
			return nil, fmt.Errorf("no active session")
		}
		if step.Type == "ec2.exec" {
			caller := getCaller(sess.ID)
			targetAcct := step.Account
			if targetAcct == "" && caller != nil {
				targetAcct = caller.AccountID
			}
			var inst ec2cp.Instance
			if ok, _ := ec2Store.Get(ctx, sess.ID, "instance", step.TargetInstance, &inst); !ok || inst.ContainerID == "" {
				return nil, fmt.Errorf("instance container not found: %s", step.TargetInstance)
			}
			if targetAcct != "" && inst.AccountID != "" && inst.AccountID != targetAcct {
				return nil, fmt.Errorf("instance %s belongs to account %s, not %s", step.TargetInstance, inst.AccountID, targetAcct)
			}
			if inst.AccountID == "" && targetAcct != "" && caller != nil && targetAcct != caller.AccountID {
				return nil, fmt.Errorf("instance %s does not belong to target account %s", step.TargetInstance, targetAcct)
			}
			if inst.State != "running" {
				return nil, fmt.Errorf("instance %s is not running (state=%s)", step.TargetInstance, inst.State)
			}
			stdout, stderr, code, err := docker.Exec(ctx, inst.ContainerID, []string{"sh", "-c", step.Command})
			if err != nil || code != 0 {
				return map[string]any{"stdout": stdout, "stderr": stderr}, fmt.Errorf("ec2.exec %s exited %d: %s %v", step.TargetInstance, code, stderr, err)
			}
			return map[string]any{"stdout": strings.TrimSpace(stdout), "stderr": stderr}, nil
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
		signSvc := step.Service
		signReg := reg
		if mReq, mBody, mSvc, mReg, handled, mErr := buildM15ActionRequest(ctx, step, reg); handled {
			if mErr != nil {
				return nil, mErr
			}
			req = mReq
			body = mBody
			signSvc = mSvc
			signReg = mReg
		} else {
			switch step.Service {
			case "s3":
				bucket := url.PathEscape(fmt.Sprint(step.Params["Bucket"]))
				switch step.Action {
				case "CreateBucket":
					req, _ = http.NewRequestWithContext(ctx, http.MethodPut, "/"+bucket, http.NoBody)
				case "PutBucketPolicy":
					body = []byte(fmt.Sprint(step.Params["Policy"]))
					req, _ = http.NewRequestWithContext(ctx, http.MethodPut, "/"+bucket+"?policy=", bytes.NewReader(body))
					req.Header.Set("Content-Type", "application/json")
				case "DeleteBucketPolicy":
					req, _ = http.NewRequestWithContext(ctx, http.MethodDelete, "/"+bucket+"?policy=", http.NoBody)
				case "PutBucketVersioning":
					st := paramStr(step.Params, "Status")
					if st == "" {
						st = "Enabled"
					}
					body = []byte(fmt.Sprintf(`<VersioningConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Status>%s</Status></VersioningConfiguration>`, xmlEscapeStr(st)))
					req, _ = http.NewRequestWithContext(ctx, http.MethodPut, "/"+bucket+"?versioning=", bytes.NewReader(body))
					req.Header.Set("Content-Type", "application/xml")
				case "PutPublicAccessBlock":
					body = []byte(`<PublicAccessBlockConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><BlockPublicAcls>true</BlockPublicAcls><IgnorePublicAcls>true</IgnorePublicAcls><BlockPublicPolicy>true</BlockPublicPolicy><RestrictPublicBuckets>true</RestrictPublicBuckets></PublicAccessBlockConfiguration>`)
					req, _ = http.NewRequestWithContext(ctx, http.MethodPut, "/"+bucket+"?publicAccessBlock=", bytes.NewReader(body))
					req.Header.Set("Content-Type", "application/xml")
				default:
					return nil, fmt.Errorf("unsupported s3 action %q", step.Action)
				}
			case "apigateway":
				params := make(map[string]any, len(step.Params))
				for k, v := range step.Params {
					params[k] = v
				}
				method := http.MethodPost
				path := "/restapis"
				switch step.Action {
				case "CreateRestApi":
					path = "/restapis"
				case "GetResources":
					method = http.MethodGet
					path = "/restapis/" + url.PathEscape(fmt.Sprint(params["restApiId"])) + "/resources"
					params = nil
				case "CreateResource":
					apiID := fmt.Sprint(params["restApiId"])
					parentID := fmt.Sprint(params["parentId"])
					delete(params, "restApiId")
					delete(params, "parentId")
					path = "/restapis/" + url.PathEscape(apiID) + "/resources/" + url.PathEscape(parentID)
				case "PutMethod":
					method = http.MethodPut
					apiID := fmt.Sprint(params["restApiId"])
					resID := fmt.Sprint(params["resourceId"])
					httpMethod := fmt.Sprint(params["httpMethod"])
					delete(params, "restApiId")
					delete(params, "resourceId")
					delete(params, "httpMethod")
					path = "/restapis/" + url.PathEscape(apiID) + "/resources/" + url.PathEscape(resID) + "/methods/" + url.PathEscape(httpMethod)
				case "PutIntegration":
					method = http.MethodPut
					apiID := fmt.Sprint(params["restApiId"])
					resID := fmt.Sprint(params["resourceId"])
					httpMethod := fmt.Sprint(params["httpMethod"])
					delete(params, "restApiId")
					delete(params, "resourceId")
					delete(params, "httpMethod")
					path = "/restapis/" + url.PathEscape(apiID) + "/resources/" + url.PathEscape(resID) + "/methods/" + url.PathEscape(httpMethod) + "/integration"
				case "CreateDeployment":
					apiID := fmt.Sprint(params["restApiId"])
					delete(params, "restApiId")
					path = "/restapis/" + url.PathEscape(apiID) + "/deployments"
				default:
					return nil, fmt.Errorf("unsupported apigateway action %q", step.Action)
				}
				if params != nil {
					b, _ := json.Marshal(params)
					body = b
				}
				req, _ = http.NewRequestWithContext(ctx, method, path, bytes.NewReader(body))
				if len(body) > 0 {
					req.Header.Set("Content-Type", "application/json")
				}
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
				case "PublishVersion":
					fn := fmt.Sprint(params["FunctionName"])
					delete(params, "FunctionName")
					path = "/2015-03-31/functions/" + url.PathEscape(fn) + "/versions"
				case "CreateAlias":
					fn := fmt.Sprint(params["FunctionName"])
					delete(params, "FunctionName")
					path = "/2015-03-31/functions/" + url.PathEscape(fn) + "/aliases"
				case "PutFunctionConcurrency":
					method = http.MethodPut
					fn := fmt.Sprint(params["FunctionName"])
					delete(params, "FunctionName")
					path = "/2017-10-31/functions/" + url.PathEscape(fn) + "/concurrency"
				case "CreateFunctionUrlConfig":
					fn := fmt.Sprint(params["FunctionName"])
					delete(params, "FunctionName")
					path = "/2021-10-31/functions/" + url.PathEscape(fn) + "/url"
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
		}
		if strings.HasPrefix(caller.AccessKeyID, "ASIA") && caller.SessionToken != "" {
			req.Header.Set("X-Amz-Security-Token", caller.SessionToken)
		}
		if signSvc == "elbv2" {
			signSvc = "elasticloadbalancing"
		}
		gateway.SignRequestV4(req, body, caller.AccessKeyID, caller.SecretAccessKey, signReg, signSvc, time.Now().UTC())
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		if rec.Code >= 400 {
			return out, fmt.Errorf("%s:%s returned %d: %s", step.Service, step.Action, rec.Code, rec.Body.String())
		}
		rawResp := rec.Body.Bytes()
		if !extractJSONFields(rawResp, out) {
			extractXMLFields(rawResp, out)
		}
		// Wait briefly for async CloudFormation stack mutations so chained ChangeSets see *_COMPLETE.
		if step.Service == "cloudformation" && (step.Action == "CreateStack" || step.Action == "ExecuteChangeSet" || step.Action == "UpdateStack") {
			sn := paramStr(step.Params, "StackName")
			if sn != "" {
				settled := false
				for i := 0; i < 40; i++ {
					pollBody := []byte(url.Values{"Action": {"DescribeStacks"}, "StackName": {sn}}.Encode())
					pr, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(pollBody))
					pr.Header.Set("Content-Type", "application/x-www-form-urlencoded")
					if strings.HasPrefix(caller.AccessKeyID, "ASIA") && caller.SessionToken != "" {
						pr.Header.Set("X-Amz-Security-Token", caller.SessionToken)
					}
					gateway.SignRequestV4(pr, pollBody, caller.AccessKeyID, caller.SecretAccessKey, signReg, "cloudformation", time.Now().UTC())
					prec := httptest.NewRecorder()
					gw.ServeHTTP(prec, pr)
					if prec.Code >= 400 {
						return out, fmt.Errorf("cloudformation:DescribeStacks poll failed (%d): %s", prec.Code, prec.Body.String())
					}
					var stResp struct {
						Stacks []struct {
							StackStatus string `xml:"StackStatus"`
						} `xml:"DescribeStacksResult>Stacks>member"`
					}
					if err := xml.Unmarshal(prec.Body.Bytes(), &stResp); err == nil && len(stResp.Stacks) > 0 {
						st := stResp.Stacks[0].StackStatus
						if !strings.HasSuffix(st, "_IN_PROGRESS") {
							if strings.HasSuffix(st, "_FAILED") {
								return out, fmt.Errorf("cloudformation stack %s entered failure state %s", sn, st)
							}
							settled = true
							break
						}
					}
					select {
					case <-ctx.Done():
						return out, ctx.Err()
					case <-time.After(250 * time.Millisecond):
					}
				}
				if !settled {
					return out, fmt.Errorf("timed out waiting for cloudformation stack %s to settle", sn)
				}
			}
		}
		// Wait briefly for async CloudFormation ChangeSet creation before ExecuteChangeSet runs.
		if step.Service == "cloudformation" && step.Action == "CreateChangeSet" {
			sn := paramStr(step.Params, "StackName")
			csn := paramStr(step.Params, "ChangeSetName")
			if sn != "" && csn != "" {
				settled := false
				for i := 0; i < 40; i++ {
					pollBody := []byte(url.Values{"Action": {"DescribeChangeSet"}, "StackName": {sn}, "ChangeSetName": {csn}}.Encode())
					pr, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(pollBody))
					pr.Header.Set("Content-Type", "application/x-www-form-urlencoded")
					if strings.HasPrefix(caller.AccessKeyID, "ASIA") && caller.SessionToken != "" {
						pr.Header.Set("X-Amz-Security-Token", caller.SessionToken)
					}
					gateway.SignRequestV4(pr, pollBody, caller.AccessKeyID, caller.SecretAccessKey, signReg, "cloudformation", time.Now().UTC())
					prec := httptest.NewRecorder()
					gw.ServeHTTP(prec, pr)
					if prec.Code >= 400 {
						return out, fmt.Errorf("cloudformation:DescribeChangeSet poll failed (%d): %s", prec.Code, prec.Body.String())
					}
					var csResp struct {
						Status string `xml:"DescribeChangeSetResult>Status"`
					}
					if err := xml.Unmarshal(prec.Body.Bytes(), &csResp); err == nil && csResp.Status != "" {
						if csResp.Status != "CREATE_PENDING" && csResp.Status != "CREATE_IN_PROGRESS" {
							if csResp.Status == "FAILED" {
								return out, fmt.Errorf("cloudformation change set %s entered FAILED state", csn)
							}
							settled = true
							break
						}
					}
					select {
					case <-ctx.Done():
						return out, ctx.Err()
					case <-time.After(250 * time.Millisecond):
					}
				}
				if !settled {
					return out, fmt.Errorf("timed out waiting for cloudformation change set %s to settle", csn)
				}
			}
		}
		// Wait briefly for async EFS filesystem creation so CreateAccessPoint/CreateMountTarget see "available".
		if step.Service == "elasticfilesystem" && step.Action == "CreateFileSystem" {
			if fsID, ok := out["FileSystemId"].(string); ok && fsID != "" {
				settled := false
				for i := 0; i < 40; i++ {
					pr, _ := http.NewRequestWithContext(ctx, http.MethodGet, "/2015-02-01/file-systems?FileSystemId="+url.QueryEscape(fsID), http.NoBody)
					if strings.HasPrefix(caller.AccessKeyID, "ASIA") && caller.SessionToken != "" {
						pr.Header.Set("X-Amz-Security-Token", caller.SessionToken)
					}
					gateway.SignRequestV4(pr, nil, caller.AccessKeyID, caller.SecretAccessKey, signReg, "elasticfilesystem", time.Now().UTC())
					prec := httptest.NewRecorder()
					gw.ServeHTTP(prec, pr)
					if prec.Code >= 400 {
						return out, fmt.Errorf("elasticfilesystem:DescribeFileSystems poll failed (%d): %s", prec.Code, prec.Body.String())
					}
					var fsResp struct {
						FileSystems []struct {
							LifeCycleState string `json:"LifeCycleState"`
						} `json:"FileSystems"`
					}
					if err := json.Unmarshal(prec.Body.Bytes(), &fsResp); err == nil && len(fsResp.FileSystems) > 0 {
						st := fsResp.FileSystems[0].LifeCycleState
						if st == "available" {
							settled = true
							break
						}
						if st == "error" || st == "deleted" || st == "deleting" {
							return out, fmt.Errorf("EFS filesystem %s entered state %s", fsID, st)
						}
					}
					select {
					case <-ctx.Done():
						return out, ctx.Err()
					case <-time.After(250 * time.Millisecond):
					}
				}
				if !settled {
					return out, fmt.Errorf("timed out waiting for EFS filesystem %s to become available", fsID)
				}
			}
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

func paramStr(params map[string]any, key string) string {
	v, ok := params[key]
	if !ok || v == nil {
		return ""
	}
	s := fmt.Sprint(v)
	if s == "<nil>" {
		return ""
	}
	return s
}

func newCloudTrailS3PutPolicyEval(iamStore *iam.Store, eval *iam.Evaluator, orgsStore *orgs.Store) cloudtrail.S3PutPolicyEvaluator {
	return func(pctx context.Context, sid, trailAcct, bucket, key, trailARN string) (bool, string, string) {
		all, err := iamStore.ListResourcePolicies(pctx, sid)
		if err != nil {
			return false, "", "failed listing bucket policies"
		}
		// Scan all scoped arn:aws:s3::<acct>:<bucket> policies first and fail closed on any
		// multi-account ambiguity even when one of the policies belongs to trailAcct.
		ownerAcct := ""
		suffix := ":" + bucket
		for arn := range all {
			if !strings.HasPrefix(arn, "arn:aws:s3::") || strings.HasPrefix(arn, "arn:aws:s3:::") {
				continue
			}
			if !strings.HasSuffix(arn, suffix) {
				continue
			}
			rest := strings.TrimPrefix(arn, "arn:aws:s3::")
			acct, b, ok := strings.Cut(rest, ":")
			if !ok || b != bucket || acct == "" {
				continue
			}
			if ownerAcct != "" && ownerAcct != acct {
				return false, "", "ambiguous bucket policy owner across accounts"
			}
			ownerAcct = acct
		}
		if ownerAcct == "" {
			if doc, _ := iamStore.GetResourcePolicy(pctx, sid, "arn:aws:s3:::"+bucket); doc != nil {
				if trailAcct == "" || orgsStore == nil {
					return false, "", "unscoped bucket policy cannot establish owner account"
				}
				accts, err := orgsStore.ListAllAccounts(pctx, sid)
				if err != nil {
					return false, "", "failed verifying single-account scope for unscoped bucket policy"
				}
				if len(accts) > 1 {
					return false, "", "unscoped bucket policy ambiguous in multi-account session"
				}
				ownerAcct = trailAcct
			}
		}
		if ownerAcct == "" {
			return false, "", "no bucket policy granting cloudtrail.amazonaws.com s3:PutObject"
		}
		resARN := "arn:aws:s3:::" + bucket + "/" + strings.TrimPrefix(key, "/")
		dec := eval.Evaluate(pctx, sid, iam.EvalRequest{
			AccountID:    ownerAcct,
			PrincipalARN: "cloudtrail.amazonaws.com",
			Action:       "s3:PutObject",
			Resource:     resARN,
			Context: map[string]string{
				"aws:SourceArn":     trailARN,
				"aws:SourceAccount": trailAcct,
				"s3:x-amz-acl":      "bucket-owner-full-control",
			},
		})
		if !dec.Allowed || dec.MatchedSource != "resource_policy" {
			return false, ownerAcct, dec.Reason
		}
		return true, ownerAcct, dec.Reason
	}
}

func buildCheckDeps(sm *arena.SessionManager, ec2Store *ec2cp.Store, _ *iam.Store, eval *iam.Evaluator, gw *gateway.Gateway, stsSvc *sts.Service, orgsStore *orgs.Store, ctSvc *controltower.Service, lambdaSvc *lambda.Service, elbv2Svc *elbv2.Service, ctTrailSvc *cloudtrail.Service, ecrSvc *ecr.Service, ecsSvc *ecs.Service, eksSvc *eks.Service, route53Svc *route53.Service, termHandler *terminal.Handler, getCaller func(string) *sts.CallerIdentity) arena.CheckDeps {
	doGatewayCheckCall := func(ctx context.Context, sess *arena.Session, acctID, svc, method, path string, hdrs map[string]string, body []byte) (int, string, error) {
		caller := getCaller(sess.ID)
		if caller == nil {
			return 0, "", fmt.Errorf("no caller")
		}
		if acctID != "" && acctID != caller.AccountID {
			roleARN := fmt.Sprintf("arn:aws:iam::%s:role/OrganizationAccountAccessRole", acctID)
			assumed, err := stsSvc.AssumeRoleInternal(ctx, caller, roleARN, "arena-check", "", "", 900)
			if err != nil {
				return 0, "", fmt.Errorf("assume %s: %w", roleARN, err)
			}
			caller = assumed
		}
		req, err := http.NewRequestWithContext(ctx, method, path, bytes.NewReader(body))
		if err != nil {
			return 0, "", err
		}
		for k, v := range hdrs {
			req.Header.Set(k, v)
		}
		if caller.SessionToken != "" || strings.HasPrefix(caller.AccessKeyID, "ASIA") {
			req.Header.Set("X-Amz-Security-Token", caller.SessionToken)
		}
		signReg := sess.Regions[0]
		if svc == "route53" {
			signReg = "us-east-1"
		}
		gateway.SignRequestV4(req, body, caller.AccessKeyID, caller.SecretAccessKey, signReg, svc, time.Now().UTC())
		rr := httptest.NewRecorder()
		gw.ServeHTTP(rr, req)
		return rr.Code, rr.Body.String(), nil
	}
	return arena.CheckDeps{
		AssertResource: func(ctx context.Context, spec arena.CheckSpec) (bool, string) {
			sess := sm.Active()
			if sess == nil {
				return false, "no active session"
			}
			kind := paramStr(spec.Params, "kind")
			expect := paramStr(spec.Params, "expect")
			acctID := paramStr(spec.Params, "account_id")
			if acctID == "" {
				acctID = sess.AccountID
			}
			switch kind {
			case "sg":
				targetID := paramStr(spec.Params, "id")
				wantProto := strings.ToLower(paramStr(spec.Params, "protocol"))
				if wantProto == "" {
					wantProto = "tcp"
				}
				wantPort := 0
				if expect == "ingress_tcp_80" {
					wantProto = "tcp"
					wantPort = 80
				} else if rawP := paramStr(spec.Params, "port"); rawP != "" {
					if p, err := strconv.Atoi(rawP); err == nil && p > 0 {
						wantPort = p
					}
				}
				if wantPort <= 0 && wantProto != "-1" && wantProto != "all" {
					return false, "sg check requires positive port (or expect=ingress_tcp_80 or protocol=-1)"
				}
				wantSourceSG := paramStr(spec.Params, "source_sg_id")
				sgs, _ := ec2cp.ListTypedByAccount[ec2cp.SecurityGroup](ctx, ec2Store, sess.ID, acctID, "sg")
				for _, g := range sgs {
					if targetID != "" && g.ID != targetID {
						continue
					}
					for _, r := range g.Ingress {
						rp := strings.ToLower(r.Protocol)
						protoOK := rp == wantProto || (wantProto == "tcp" && rp == "6") || (wantProto == "udp" && rp == "17") || rp == "-1" || rp == "all"
						if !protoOK {
							continue
						}
						portOK := wantPort == 0 || rp == "-1" || rp == "all" || (r.FromPort <= wantPort && r.ToPort >= wantPort)
						if !portOK {
							continue
						}
						if wantSourceSG != "" {
							if r.SourceSecurityGroupID == wantSourceSG {
								return true, fmt.Sprintf("SG %s allows %s/%d from %s", g.ID, wantProto, wantPort, wantSourceSG)
							}
						} else if r.CidrIP != "" || r.SourceSecurityGroupID != "" {
							return true, fmt.Sprintf("SG %s allows inbound %s/%d", g.ID, wantProto, wantPort)
						}
					}
				}
				if wantSourceSG != "" {
					return false, fmt.Sprintf("no SG allows %s/%d from %s", wantProto, wantPort, wantSourceSG)
				}
				return false, fmt.Sprintf("no SG allows inbound %s/%d", wantProto, wantPort)
			case "vpc_peering":
				wantStatus := fmt.Sprint(spec.Params["status"])
				if wantStatus == "" || wantStatus == "<nil>" {
					wantStatus = "active"
				}
				vpcID := fmt.Sprint(spec.Params["vpc_id"])
				if vpcID == "<nil>" {
					vpcID = ""
				}
				pcxs, _ := ec2cp.ListTypedByAccount[ec2cp.VpcPeering](ctx, ec2Store, sess.ID, acctID, "peering")
				for _, x := range pcxs {
					if vpcID != "" && x.RequesterVpcID != vpcID && x.AccepterVpcID != vpcID {
						continue
					}
					if x.Status == wantStatus {
						return true, fmt.Sprintf("peering %s is %s", x.ID, x.Status)
					}
				}
				return false, "no VPC peering connection in status " + wantStatus
			case "route":
				vpcID := paramStr(spec.Params, "vpc_id")
				rtbID := paramStr(spec.Params, "route_table_id")
				dst := paramStr(spec.Params, "destination_cidr")
				tgtPrefix := paramStr(spec.Params, "target_prefix")
				if dst == "" && tgtPrefix == "" {
					return false, "route check requires destination_cidr or target_prefix"
				}
				rtbs, _ := ec2cp.ListTypedByAccount[ec2cp.RouteTable](ctx, ec2Store, sess.ID, acctID, "rtb")
				for _, rt := range rtbs {
					if vpcID != "" && rt.VpcID != vpcID {
						continue
					}
					if rtbID != "" && rt.ID != rtbID {
						continue
					}
					for _, r := range rt.Routes {
						if dst != "" && r.DestinationCidrBlock != dst && r.DestinationPrefixList != dst {
							continue
						}
						target := r.GatewayID
						if target == "" {
							target = r.NatGatewayID
						}
						if target == "" {
							target = r.VpcPeeringConnectionID
						}
						if target == "" {
							target = r.VpcEndpointID
						}
						if target == "" {
							target = r.TransitGatewayID
						}
						if tgtPrefix == "" || strings.HasPrefix(target, tgtPrefix) {
							return true, fmt.Sprintf("route %s -> %s on %s", r.DestinationCidrBlock, target, rt.ID)
						}
					}
				}
				return false, fmt.Sprintf("no matching route for %s (%s)", dst, tgtPrefix)
			case "ebs_attached":
				volID := fmt.Sprint(spec.Params["volume_id"])
				instID := fmt.Sprint(spec.Params["instance_id"])
				if volID == "<nil>" {
					volID = ""
				}
				if instID == "<nil>" {
					instID = ""
				}
				vols, _ := ec2cp.ListTypedByAccount[ec2cp.Volume](ctx, ec2Store, sess.ID, acctID, "volume")
				for _, v := range vols {
					if volID != "" && v.ID != volID {
						continue
					}
					if instID != "" && v.InstanceID != instID {
						continue
					}
					if v.State == "in-use" && v.InstanceID != "" {
						return true, fmt.Sprintf("volume %s attached to %s (%s)", v.ID, v.InstanceID, v.Device)
					}
				}
				return false, "no matching attached EBS volume"
			case "alb_rule":
				lsARN := fmt.Sprint(spec.Params["listener_arn"])
				wantPath := fmt.Sprint(spec.Params["path_pattern"])
				if lsARN == "<nil>" {
					lsARN = ""
				}
				if wantPath == "<nil>" {
					wantPath = ""
				}
				rules, _ := elbv2.ListByAccount[elbv2.Rule](ctx, elbv2Svc.Store(), sess.ID, acctID, "rule")
				for _, rl := range rules {
					if lsARN != "" && rl.ListenerARN != lsARN {
						continue
					}
					if wantPath == "" {
						return true, "listener rule exists: " + rl.ARN
					}
					for _, c := range rl.Conditions {
						if c.Field == "path-pattern" && slices.Contains(c.Values, wantPath) {
							return true, fmt.Sprintf("rule %s matches path %s", rl.ARN, wantPath)
						}
					}
				}
				return false, "no matching ALB listener rule found"
			case "org_account_ou":
				acctName := paramStr(spec.Params, "account_name")
				ouName := paramStr(spec.Params, "parent_ou_name")
				if acctName == "" && ouName == "" {
					return false, "org_account_ou check requires account_name or parent_ou_name"
				}
				ous, err := orgsStore.ListOUs(ctx, sess.ID, "")
				if err != nil {
					return false, fmt.Sprintf("list OUs failed: %v", err)
				}
				for _, ou := range ous {
					if ouName != "" && ou.Name != ouName {
						continue
					}
					accts, err := orgsStore.ListAccountsForParent(ctx, sess.ID, ou.ID)
					if err != nil {
						return false, fmt.Sprintf("list accounts for OU %s failed: %v", ou.ID, err)
					}
					for _, a := range accts {
						if a.Status == "ACTIVE" && (acctName == "" || a.Name == acctName) {
							return true, fmt.Sprintf("account %s in OU %s (%s)", a.Name, ou.Name, ou.ID)
						}
					}
				}
				return false, fmt.Sprintf("ACTIVE account %s not found in OU %s", acctName, ouName)
			case "ssm_parameter", "log_group", "s3_bucket", "dynamodb_table", "sqs_queue", "sns_subscription", "kinesis_stream", "cognito_client", "lambda_policy":
				name := paramStr(spec.Params, "name")
				switch kind {
				case "ssm_parameter":
					if name == "" {
						return false, "ssm_parameter check requires name"
					}
					b, _ := json.Marshal(map[string]string{"Name": name})
					code, resp, err := doGatewayCheckCall(ctx, sess, acctID, "ssm", http.MethodPost, "/", map[string]string{"X-Amz-Target": "AmazonSSM.GetParameter", "Content-Type": "application/x-amz-json-1.1"}, b)
					if err != nil {
						return false, err.Error()
					}
					var out struct {
						Parameter struct {
							Name string `json:"Name"`
						} `json:"Parameter"`
					}
					if code == 200 && json.Unmarshal([]byte(resp), &out) == nil && out.Parameter.Name == name {
						return true, "SSM parameter exists: " + name
					}
					return false, fmt.Sprintf("SSM parameter %s returned HTTP %d", name, code)
				case "log_group":
					if name == "" {
						return false, "log_group check requires name"
					}
					b, _ := json.Marshal(map[string]string{"logGroupNamePrefix": name})
					code, resp, err := doGatewayCheckCall(ctx, sess, acctID, "logs", http.MethodPost, "/", map[string]string{"X-Amz-Target": "Logs_20140328.DescribeLogGroups", "Content-Type": "application/x-amz-json-1.1"}, b)
					if err != nil {
						return false, err.Error()
					}
					var out struct {
						LogGroups []struct {
							LogGroupName string `json:"logGroupName"`
						} `json:"logGroups"`
					}
					if code == 200 && json.Unmarshal([]byte(resp), &out) == nil {
						for _, g := range out.LogGroups {
							if g.LogGroupName == name {
								return true, "log group exists: " + name
							}
						}
					}
					return false, "log group not found: " + name
				case "s3_bucket":
					if name == "" {
						return false, "s3_bucket check requires name"
					}
					code, _, err := doGatewayCheckCall(ctx, sess, acctID, "s3", http.MethodHead, "/"+url.PathEscape(name), nil, nil)
					if err != nil {
						return false, err.Error()
					}
					if code == 200 {
						return true, "S3 bucket exists: " + name
					}
					return false, fmt.Sprintf("S3 bucket %s returned HTTP %d", name, code)
				case "dynamodb_table":
					if name == "" {
						return false, "dynamodb_table check requires name"
					}
					b, _ := json.Marshal(map[string]string{"TableName": name})
					code, resp, err := doGatewayCheckCall(ctx, sess, acctID, "dynamodb", http.MethodPost, "/", map[string]string{"X-Amz-Target": "DynamoDB_20120810.DescribeTable", "Content-Type": "application/x-amz-json-1.0"}, b)
					if err != nil {
						return false, err.Error()
					}
					var out struct {
						Table struct {
							TableName string `json:"TableName"`
						} `json:"Table"`
					}
					if code == 200 && json.Unmarshal([]byte(resp), &out) == nil && out.Table.TableName == name {
						return true, "DynamoDB table exists: " + name
					}
					return false, "DynamoDB table not found: " + name
				case "sqs_queue":
					if name == "" {
						return false, "sqs_queue check requires name"
					}
					b, _ := json.Marshal(map[string]string{"QueueName": name})
					code, resp, err := doGatewayCheckCall(ctx, sess, acctID, "sqs", http.MethodPost, "/", map[string]string{"X-Amz-Target": "AmazonSQS.GetQueueUrl", "Content-Type": "application/x-amz-json-1.0"}, b)
					if err != nil {
						return false, err.Error()
					}
					var out struct {
						QueueUrl string `json:"QueueUrl"`
					}
					if code == 200 && json.Unmarshal([]byte(resp), &out) == nil && out.QueueUrl != "" {
						return true, "SQS queue exists: " + name
					}
					return false, "SQS queue not found: " + name
				case "sns_subscription":
					topicARN := paramStr(spec.Params, "topic_arn")
					if topicARN == "" {
						return false, "sns_subscription check requires topic_arn"
					}
					wantProto := paramStr(spec.Params, "protocol")
					form := url.Values{"Action": {"ListSubscriptionsByTopic"}, "TopicArn": {topicARN}}.Encode()
					code, resp, err := doGatewayCheckCall(ctx, sess, acctID, "sns", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(form))
					if err != nil {
						return false, err.Error()
					}
					var out struct {
						Members []struct {
							SubscriptionArn string `xml:"SubscriptionArn"`
							Protocol        string `xml:"Protocol"`
						} `xml:"ListSubscriptionsByTopicResult>Subscriptions>member"`
					}
					if code == 200 && xml.Unmarshal([]byte(resp), &out) == nil {
						for _, m := range out.Members {
							if m.SubscriptionArn != "" && m.SubscriptionArn != "PendingConfirmation" && (wantProto == "" || m.Protocol == wantProto) {
								return true, fmt.Sprintf("confirmed SNS subscription (%s) on %s", m.Protocol, topicARN)
							}
						}
					}
					return false, "no matching confirmed SNS subscription on " + topicARN
				case "kinesis_stream":
					if name == "" {
						return false, "kinesis_stream check requires name"
					}
					b, _ := json.Marshal(map[string]string{"StreamName": name})
					code, resp, err := doGatewayCheckCall(ctx, sess, acctID, "kinesis", http.MethodPost, "/", map[string]string{"X-Amz-Target": "Kinesis_20131202.DescribeStream", "Content-Type": "application/x-amz-json-1.1"}, b)
					if err != nil {
						return false, err.Error()
					}
					var out struct {
						StreamDescription struct {
							StreamName string `json:"StreamName"`
						} `json:"StreamDescription"`
					}
					if code == 200 && json.Unmarshal([]byte(resp), &out) == nil && out.StreamDescription.StreamName == name {
						return true, "Kinesis stream exists: " + name
					}
					return false, "Kinesis stream not found: " + name
				case "cognito_client":
					poolID := paramStr(spec.Params, "user_pool_id")
					if poolID == "" {
						return false, "cognito_client check requires user_pool_id"
					}
					wantClientName := paramStr(spec.Params, "client_name")
					b, _ := json.Marshal(map[string]any{"UserPoolId": poolID, "MaxResults": 60})
					code, resp, err := doGatewayCheckCall(ctx, sess, acctID, "cognito-idp", http.MethodPost, "/", map[string]string{"X-Amz-Target": "AWSCognitoIdentityProviderService.ListUserPoolClients", "Content-Type": "application/x-amz-json-1.1"}, b)
					if err != nil {
						return false, err.Error()
					}
					var out struct {
						UserPoolClients []struct {
							ClientId   string `json:"ClientId"`
							ClientName string `json:"ClientName"`
						} `json:"UserPoolClients"`
					}
					if code == 200 && json.Unmarshal([]byte(resp), &out) == nil {
						for _, c := range out.UserPoolClients {
							if c.ClientId != "" && (wantClientName == "" || c.ClientName == wantClientName) {
								return true, "Cognito app client exists in pool " + poolID
							}
						}
					}
					return false, "no matching Cognito app client in pool " + poolID
				case "lambda_policy":
					fnName := paramStr(spec.Params, "function_name")
					if fnName == "" {
						return false, "lambda_policy check requires function_name"
					}
					wantPrincipal := strings.ToLower(paramStr(spec.Params, "principal"))
					wantAction := strings.ToLower(paramStr(spec.Params, "action"))
					code, resp, err := doGatewayCheckCall(ctx, sess, acctID, "lambda", http.MethodGet, "/2015-03-31/functions/"+url.PathEscape(fnName)+"/policy", nil, nil)
					if err != nil {
						return false, err.Error()
					}
					if code != 200 {
						return false, fmt.Sprintf("lambda %s has no resource policy (HTTP %d)", fnName, code)
					}
					var outer struct {
						Policy string `json:"Policy"`
					}
					if json.Unmarshal([]byte(resp), &outer) != nil || strings.TrimSpace(outer.Policy) == "" {
						return false, "lambda resource policy missing Policy JSON"
					}
					var pol struct {
						Statement []struct {
							Effect    string `json:"Effect"`
							Principal any    `json:"Principal"`
							Action    any    `json:"Action"`
						} `json:"Statement"`
					}
					if json.Unmarshal([]byte(outer.Policy), &pol) != nil {
						return false, "lambda resource policy invalid JSON"
					}
					matchesVal := func(v any, want string) bool {
						if want == "" {
							return true
						}
						switch x := v.(type) {
						case string:
							lx := strings.ToLower(x)
							return lx == want || lx == "*"
						case []any:
							for _, item := range x {
								if s, ok := item.(string); ok {
									ls := strings.ToLower(s)
									if ls == want || ls == "*" {
										return true
									}
								}
							}
						case map[string]any:
							for _, mv := range x {
								switch s := mv.(type) {
								case string:
									ls := strings.ToLower(s)
									if ls == want || ls == "*" {
										return true
									}
								case []any:
									for _, item := range s {
										if is, ok := item.(string); ok {
											ls := strings.ToLower(is)
											if ls == want || ls == "*" {
												return true
											}
										}
									}
								}
							}
						}
						return false
					}
					for _, st := range pol.Statement {
						if strings.EqualFold(st.Effect, "Allow") && matchesVal(st.Principal, wantPrincipal) && matchesVal(st.Action, wantAction) {
							return true, fmt.Sprintf("lambda %s policy allows %s %s", fnName, wantPrincipal, wantAction)
						}
					}
					return false, fmt.Sprintf("lambda %s policy lacks Allow for principal=%q action=%q", fnName, wantPrincipal, wantAction)
				}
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
				reg := paramStr(spec.Params, "region")
				esms, _ := lambdaSvc.Store().ListEventSources(ctx, sess.ID, acctID, reg)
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
				name := paramStr(spec.Params, "name")
				if name == "" {
					return false, "secret check requires name"
				}
				raw, _ := json.Marshal(map[string]string{"SecretId": name})
				code, _, err := doGatewayCheckCall(ctx, sess, acctID, "secretsmanager", http.MethodPost, "/", map[string]string{"X-Amz-Target": "secretsmanager.DescribeSecret", "Content-Type": "application/x-amz-json-1.1"}, raw)
				if err != nil {
					return false, err.Error()
				}
				if code == http.StatusOK {
					return true, "secret exists: " + name
				}
				return false, fmt.Sprintf("secret %s returned HTTP %d", name, code)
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
				reg := paramStr(spec.Params, "region")
				if reg == "" && len(sess.Regions) > 0 {
					reg = sess.Regions[0]
				}
				cl, ok, _ := eksSvc.Store().GetCluster(ctx, sess.ID, acctID, reg, name)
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
			if ok, ev, handled := evaluateM15ResourceAssert(ctx, sess, acctID, spec, ec2Store, route53Svc, doGatewayCheckCall); handled {
				return ok, ev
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
			expectAllowed := true
			if ea, ok := spec.Params["expect_allowed"].(bool); ok {
				expectAllowed = ea
			}
			if expectAllowed {
				return dec.Allowed, dec.MatchedSource + ": " + dec.Reason
			}
			return !dec.Allowed, dec.MatchedSource + ": " + dec.Reason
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
			vpcIGWs := map[string]bool{}
			for _, g := range igws {
				if g.VpcID == inst.VpcID {
					vpcIGWs[g.ID] = true
				}
			}
			if len(vpcIGWs) == 0 {
				return false, "VPC has no attached Internet Gateway"
			}
			rtbs, _ := ec2cp.ListTypedByAccount[ec2cp.RouteTable](ctx, ec2Store, sess.ID, acctID, "rtb")
			var effRT *ec2cp.RouteTable
			for i := range rtbs {
				if rtbs[i].VpcID != inst.VpcID {
					continue
				}
				if slices.Contains(rtbs[i].SubnetIDs, inst.SubnetID) {
					effRT = &rtbs[i]
					break
				}
				if rtbs[i].IsMain && effRT == nil {
					effRT = &rtbs[i]
				}
			}
			if effRT == nil {
				return false, "subnet has no effective route table"
			}
			hasIGWRoute := false
			for _, rt := range effRT.Routes {
				if rt.DestinationCidrBlock == "0.0.0.0/0" && vpcIGWs[rt.GatewayID] {
					hasIGWRoute = true
					break
				}
			}
			if !hasIGWRoute {
				return false, fmt.Sprintf("route table %s lacks 0.0.0.0/0 route to an attached IGW", effRT.ID)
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
			acctID := paramStr(spec.Params, "account_id")
			if acctID == "" {
				acctID = sess.AccountID
			}
			keyID := paramStr(spec.Params, "key_id")
			encBody, _ := json.Marshal(map[string]string{"KeyId": keyID, "Plaintext": base64.StdEncoding.EncodeToString([]byte("arena"))})
			encCode, encResp, err := doGatewayCheckCall(ctx, sess, acctID, "kms", http.MethodPost, "/", map[string]string{"X-Amz-Target": "TrentService.Encrypt", "Content-Type": "application/x-amz-json-1.1"}, encBody)
			if err != nil {
				return false, err.Error()
			}
			if encCode != http.StatusOK {
				return false, fmt.Sprintf("Encrypt HTTP %d", encCode)
			}
			var encOut struct {
				CiphertextBlob string `json:"CiphertextBlob"`
			}
			if err := json.Unmarshal([]byte(encResp), &encOut); err != nil || encOut.CiphertextBlob == "" {
				return false, "Encrypt missing CiphertextBlob"
			}
			decBody, _ := json.Marshal(map[string]string{"CiphertextBlob": encOut.CiphertextBlob})
			decCode, decResp, err := doGatewayCheckCall(ctx, sess, acctID, "kms", http.MethodPost, "/", map[string]string{"X-Amz-Target": "TrentService.Decrypt", "Content-Type": "application/x-amz-json-1.1"}, decBody)
			if err != nil {
				return false, err.Error()
			}
			if decCode != http.StatusOK {
				return false, fmt.Sprintf("Decrypt HTTP %d", decCode)
			}
			var decOut struct {
				Plaintext string `json:"Plaintext"`
			}
			if err := json.Unmarshal([]byte(decResp), &decOut); err != nil {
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
			host := strings.TrimSuffix(strings.ToLower(fmt.Sprint(spec.Params["hostname"])), ".")
			vpcID := paramStr(spec.Params, "vpc_id")
			acctID := paramStr(spec.Params, "account_id")
			if acctID == "" {
				acctID = sess.AccountID
			}
			if route53Svc != nil && vpcID != "" {
				for _, rr := range route53Svc.RecordsForVPC(ctx, sess.ID, acctID, vpcID) {
					if strings.EqualFold(rr.Type, "TXT") {
						continue
					}
					if strings.TrimSuffix(strings.ToLower(strings.TrimSpace(rr.Name)), ".") == host && len(rr.Values) > 0 {
						return true, fmt.Sprintf("%s -> %s (Route 53 PHZ)", host, rr.Values[0])
					}
				}
			}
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
