# AWS Arena — Milestone 1 (Foundation, Security & Core Infra) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build Milestone 1 of `aws-arena`: containerized Go control plane (`aws-arena-core`), managed `aws/aws-emulator` sidecar, Go-authoritative IAM/STS and VPC/VPCE/EC2/EBS engines, Docker/Linux Data Plane Reconciler (real egress + host ingress + private-subnet API blocking + IMDSv2), S3/KMS proxy, Cloudscape Console, Arena Portal + hooks, and 3 end-to-end smoke-test scenarios verified via AWS CLI, SDKs, and Console.

**Architecture:** Single Go binary running inside `aws-arena-core` (Docker container with `/var/run/docker.sock`, `./data` SQLite mount, and `127.0.0.1`-only published ports `8080`, `4566`, optional `4567`). It fronts 1 managed hardened `aws/aws-emulator` container (for S3/KMS native data planes) and reconciles real Docker/Linux VPC routers (`iproute2`/`nftables`/`dnsmasq`), external `netns` Security Groups, unprivileged EC2 containers, EBS Docker volumes, and Gateway/Interface VPC Endpoints, paired with two Vite/React/TypeScript SPAs (`arena-web` and Cloudscape `console-web`).

**Tech Stack:** Go 1.26 (`chi/v5`, `modernc.org/sqlite`, `golang.org/x/sync/errgroup`, `github.com/docker/docker/client`, `github.com/coder/websocket`, `gopkg.in/yaml.v3`, `aws-sdk-go-v2`), Docker Engine (`linux/arm64` & `linux/amd64`), `aws/aws-emulator` LTS RPM on `public.ecr.aws/amazonlinux/amazonlinux:2023-minimal`, React 19 + TypeScript + Vite + `@cloudscape-design/components` (Apache 2.0) + `@tanstack/react-query` + `@xterm/xterm` (built/tested inside `node:22-alpine` because host Homebrew `node` currently fails on `libsimdjson.29.dylib`).

**Spec:** `docs/superpowers/specs/2026-12-19-aws-arena-design.md`

---

## Global Constraints

- **Local-only binding:** Strictly `127.0.0.1` (`localhost:8080`, `*.console.localhost:8080`, `*.ingress.localhost:8080`, `127.0.0.1:4566`, optional `127.0.0.1:4567`).
- **Cross-platform Docker:** `linux/amd64` and `linux/arm64` (macOS Docker Desktop/OrbStack/Colima, Linux, WSL2).
- **Single active session per host:** Every session container, network, and volume carries label `aws-arena.session=<session-id>`.
- **Emulator hardening:** `--cap-drop ALL`, `--security-opt no-new-privileges`, `--read-only` (with tmpfs `/home/emulator` and `/tmp`), `-e EMULATOR_TELEMETRY=off`.
- **EC2 hardening:** `--cap-drop ALL`, no `CAP_NET_ADMIN`, no `CAP_SYS_ADMIN`, no Docker socket, per-instance-type `--cpus`/`--memory`/`--pids-limit` caps, lightweight init + `systemctl` compatibility shim.
- **Privilege boundary:** Only `vpc-router` and the short-lived `netns` firewall helper hold `CAP_NET_ADMIN` (never exposed to user shells).
- **Private-subnet blocking:** Subnets without IGW, NAT Gateway, or VPC Endpoint MUST block workload traffic to `AWS_ENDPOINT_URL` — zero side-channel bypass.
- **Real egress + host ingress:** `0.0.0.0/0 → IGW/NAT` reaches the real internet by default (optional air-gapped session toggle detaches external bridge); host inbound (`*.ingress.localhost:8080`) enters strictly via `vpc-router` IGW path.
- **Language & License:** 100% English UI, scenarios, CLI output, and docs; MIT license (`LICENSE`), Apache 2.0 Cloudscape and CC0-1.0 `aws/aws-emulator` notices (`NOTICE`); independent branding with no AWS logos or official brand assets.
- **Frontend toolchain:** Run `npm` / `vite` / `vitest` inside `node:22-alpine` container (or fixed host Node >= 22) to avoid host `libsimdjson.29.dylib` error.
- **Milestone 1 acceptance bar:** AWS CLI (`aws-cli/2.42.7`), Cloudscape Console, and AWS SDKs (`aws-sdk-go-v2`, `boto3`). Full Terraform provider compatibility suite is deferred to Milestone 5.

## Review Focus

1. **Stale console session URL (`http://<old-session>.console.localhost:8080`):** Must return HTTP `410 Gone` with `{"error":"session_expired"}` from the BFF and render a clean "Session expired — Return to Arena" screen in `console-web`, never leaking active session resources. → Pinned in Tasks 9 & 10.
2. **AWS CLI v2 SigV4 streaming/unsigned payloads & S3 path-style URLs:** `STREAMING-AWS4-HMAC-SHA256-PAYLOAD`, `UNSIGNED-PAYLOAD`, presigned query auth, and path-style `http://127.0.0.1:4566/<bucket>/<key>` must parse cleanly to `{Service:"s3", Action, ResourceARNs}` without `SignatureDoesNotMatch`. → Pinned in Task 4.
3. **Stateless NACL ephemeral return ports (`1024-65535`) & intra-subnet SG-to-SG enforcement:** Missing outbound ephemeral ports on a NACL must drop return traffic even when inbound port 80 is allowed; two EC2 containers in the *same* subnet must still be filtered by stateful SGs and dynamic SG-to-SG `nft sets`; unprivileged EC2 users running `nft`/`iptables` must fail with `Operation not permitted`. → Pinned in Tasks 6 & 7.
4. **Private-subnet AWS API blocking & IMDSv2 token gating:** An EC2 container in an isolated private subnet (no IGW/NAT/VPCE) calling S3/KMS must fail to connect (no host-gateway bypass); `GET http://169.254.169.254/latest/meta-data/iam/security-credentials/` without a valid `X-aws-ec2-metadata-token` must return `401 Unauthorized` when `HttpTokens=required`. → Pinned in Tasks 6 & 7.
5. **Startup orphan Docker sweep & host CIDR overlap guard:** Control-plane restart after crash must sweep all leftover `aws-arena.session=*` Docker containers/networks/volumes; `CreateVpc` with a CIDR overlapping a host Docker bridge (e.g., `172.17.0.0/16`) must return HTTP `400` `InvalidVpcRange` instead of failing opaquely in Docker IPAM. → Pinned in Tasks 2 & 5.

---

## File Structure Overview

- **Root:** `LICENSE`, `NOTICE`, `README.md`, `Dockerfile` (multi-stage `aws-arena-core`), `setup.sh`, `.gitignore`
- **Registry:** `registry/capabilities.yaml`
- **Runtime Dockerfiles:** `runtime/aws-emulator/Dockerfile`, `runtime/vpc-router/Dockerfile`, `runtime/vpc-router/entrypoint.sh`, `runtime/ec2-al2023/Dockerfile`, `runtime/ec2-ubuntu/Dockerfile`, `runtime/ec2-common/arena-init.sh`, `runtime/ec2-common/systemctl-shim.sh`
- **Backend (`backend/`):**
  - `go.mod`, `go.sum`, `cmd/aws-arena/main.go` (server + `doctor --verify-emulator` subcommand)
  - `internal/db/{db,schema}.go` (SQLite WAL store + migrations)
  - `internal/registry/registry.go` (loads `capabilities.yaml`, serves JSON & `IsSupported`)
  - `internal/dockerctl/dockerctl.go` (`Client` interface + Moby implementation + fake for unit tests)
  - `internal/emulator/manager.go` (hardened `aws/aws-emulator` container lifecycle, `ca.pem` & credential reader)
  - `internal/arena/{session,envelope,runner,checks,api}.go` (session lock, SSE, ScenarioEnvelope, Action DSL, CheckRunner, `/api/arena/*`)
  - `internal/iam/{model,store,eval,service}.go` (IAM state, resource-policy overlay, 8-step evaluator, Query/XML handler)
  - `internal/sts/service.go` (`AssumeRole`, `GetCallerIdentity`, `GetSessionToken`, credential vault)
  - `internal/gateway/{sigv4,protocol,normalize,proxy,audit,gateway}.go` (unified API Gateway, SigV4, Account-ID rewrite, region guard, S3/KMS proxy, CloudTrail events)
  - `internal/ec2cp/{model,store,cidr,vpc,vpce,ec2,ebs,service}.go` (Go-authoritative EC2/VPC/VPCE/EBS Query/XML engine + `ReconcileEvent` channel)
  - `internal/reconciler/{reconciler,vpc,sg,vpce,ingress,ec2}.go` (Docker/Linux VPC router, `netns` SGs, Gateway/Interface VPCEs, host ingress, EC2 containers, EBS volumes)
  - `internal/imds/server.go` (`169.254.169.254` IMDSv2 token + metadata + STS creds)
  - `internal/terminal/ws.go` (`/ws/terminal/cloudshell` & `/ws/terminal/ec2/{id}` WebSocket PTY)
  - `internal/bff/bff.go` (`/api/console/*` parallel `errgroup` aggregator, stale-session `410` guard, Switch Role)
  - `internal/doctor/doctor.go` (`--verify-emulator` live smoke verifier)
- **Scenarios:** `scenarios/m1/{m1-broken-nacl-sg-web,m1-private-s3-vpce,m1-iam-explicit-deny}.yaml`
- **Frontends:** `apps/console-web/` (Cloudscape Console SPA), `apps/arena-web/` (Arena Portal SPA)
- **Verification:** `scripts/verify-m1.sh`

---

### Task 1: Monorepo Skeleton, Runtime Images, SQLite Store & Capability Registry

**Files:**
- Create: `LICENSE`, `NOTICE`, `.gitignore`
- Create: `registry/capabilities.yaml`
- Create: `runtime/aws-emulator/Dockerfile`, `runtime/vpc-router/Dockerfile`, `runtime/vpc-router/entrypoint.sh`
- Create: `runtime/ec2-al2023/Dockerfile`, `runtime/ec2-ubuntu/Dockerfile`, `runtime/ec2-common/arena-init.sh`, `runtime/ec2-common/systemctl-shim.sh`
- Create: `backend/go.mod`, `backend/internal/db/db.go`, `backend/internal/db/schema.go`, `backend/internal/registry/registry.go`
- Test: `backend/internal/db/db_test.go`, `backend/internal/registry/registry_test.go`

**Interfaces:**
- Produces (`db`):
  - `func Open(path string) (*Store, error)` (enables `WAL`, `busy_timeout=5000`, `foreign_keys=ON`, runs embedded schema migrations for `sessions`, `iam_principals`, `iam_policies`, `resource_policies`, `sts_sessions`, `ec2_resources`, `audit_events`, `scenario_runs`)
  - `func (s *Store) Close() error`
  - `func (s *Store) DB() *sql.DB`
- Produces (`registry`):
  - `type SupportTier string` (`emulator-native-dataplane`, `emulator-controlplane`, `go-authoritative`, `docker-dataplane`, `unsupported`)
  - `type Operation struct { Name string; Tier SupportTier; Verified bool; CheckTypes []string }`
  - `type Service struct { ID string; DisplayName string; Protocol string; Tier SupportTier; Operations []Operation }`
  - `func Load(path string) (*Registry, error)`
  - `func (r *Registry) IsSupported(service, action string) bool`
  - `func (r *Registry) Services() []Service`
  - `func (r *Registry) MarshalJSON() ([]byte, error)`

- [ ] **Step 1: Initialize Go module & write failing tests for `db` and `registry`**
  - `TestDBOpenWALAndMigrations`: opens temp SQLite file, asserts `PRAGMA journal_mode` == `"wal"`, asserts all 8 required tables exist in `sqlite_master`, and confirms re-opening is idempotent.
  - `TestRegistryLoadAndIsSupported`: loads `registry/capabilities.yaml`, asserts `IsSupported("iam", "CreateRole") == true`, `IsSupported("ec2", "CreateVpc") == true`, `IsSupported("s3", "PutObject") == true`, `IsSupported("kms", "Encrypt") == true`, `IsSupported("organizations", "CreateAccount") == false` (M2), and `IsSupported("s3", "NonExistentOp") == false`.
- [ ] **Step 2: Run tests to verify failure**
  - Run: `cd /Users/fabio/Projects/aws-arena/backend && go test ./internal/db ./internal/registry -v`
  - Expected: FAIL (undefined packages/symbols).
- [ ] **Step 3: Create `LICENSE` (MIT), `NOTICE` (Cloudscape Apache 2.0 + `aws/aws-emulator` CC0-1.0 + trademark disclaimer), `.gitignore` (`data/`, `*.db`, `dist/`, `node_modules/`), `registry/capabilities.yaml` (full M1 services: `iam`, `sts`, `ec2`, `vpc`, `ebs`, `vpce`, `s3`, `kms`), and runtime Dockerfiles**
  - `runtime/aws-emulator/Dockerfile`: `FROM public.ecr.aws/amazonlinux/amazonlinux:2023-minimal`, build arg `TARGETARCH` mapped `amd64->x86_64`, `arm64->aarch64`, installs `https://downloads.aws.com/aws-emulator/packages/aws-emulator/LTS/latest/aws-emulator-${RPM_ARCH}.rpm`, non-root `USER 1000`, `ENV EMULATOR_BIND_ADDRESS=0.0.0.0 EMULATOR_TELEMETRY=off`, `EXPOSE 9297`.
  - `runtime/vpc-router/Dockerfile`: Alpine with `iproute2`, `nftables`, `dnsmasq`, `curl`, `socat`, `jq`.
  - `runtime/ec2-al2023/Dockerfile` & `runtime/ec2-ubuntu/Dockerfile`: include `curl`, `jq`, `iproute2`, `bash`, `python3`, `awscli`, `arena-init.sh` (executes `/var/lib/arena/user-data` once, logs to `/var/log/cloud-init-output.log`), and `systemctl-shim.sh` (supports `start|stop|restart|enable|disable|status|daemon-reload` without `CAP_SYS_ADMIN`).
- [ ] **Step 4: Implement `backend/internal/db/{db,schema}.go` and `backend/internal/registry/registry.go`**
- [ ] **Step 5: Run tests to verify pass**
  - Run: `cd /Users/fabio/Projects/aws-arena/backend && go test ./internal/db ./internal/registry -v`
  - Expected: PASS.
- [ ] **Step 6: Commit**
  - `git add LICENSE NOTICE .gitignore registry runtime backend && git commit -m "feat(m1): scaffold monorepo, runtime dockerfiles, sqlite store, and capability registry"`

---

### Task 2: Docker Control Layer, Hardened `aws-emulator` Orchestrator & `SessionManager`

**Files:**
- Create: `backend/internal/dockerctl/dockerctl.go`
- Create: `backend/internal/emulator/manager.go`
- Create: `backend/internal/arena/session.go`
- Test: `backend/internal/emulator/manager_test.go`, `backend/internal/arena/session_test.go`

**Interfaces:**
- Produces (`dockerctl`):
  - `type ContainerSpec struct { Name, Image string; Cmd, Env []string; Labels map[string]string; Network string; IP string; CapDrop, CapAdd []string; SecurityOpt []string; ReadOnly bool; Tmpfs map[string]string; Binds []string; CPUs float64; MemoryBytes int64; PidsLimit int64; ExtraHosts []string }`
  - `type Client interface { RunContainer(ctx context.Context, spec ContainerSpec) (string, error); StopRemoveContainer(ctx context.Context, idOrName string) error; EnsureNetwork(ctx context.Context, name, subnet string, internal bool, labels map[string]string) (string, error); RemoveNetwork(ctx context.Context, idOrName string) error; ConnectNetwork(ctx context.Context, netID, containerID, ip string) error; DisconnectNetwork(ctx context.Context, netID, containerID string) error; EnsureVolume(ctx context.Context, name string, labels map[string]string) error; RemoveVolume(ctx context.Context, name string) error; Exec(ctx context.Context, containerID string, cmd []string) (stdout, stderr string, code int, err error); ListByLabel(ctx context.Context, key, val string) (containers, networks, volumes []string, err error); HostBridgeCIDRs(ctx context.Context) ([]string, error); ContainerPID(ctx context.Context, idOrName string) (int, error); CopyFromContainer(ctx context.Context, idOrName, path string) ([]byte, error) }`
  - `func NewMobyClient() (*MobyClient, error)`
- Produces (`emulator`):
  - `type Instance struct { AccountID, Region, ContainerID, BaseURL, AccessKeyID, SecretAccessKey string; CAPEM []byte }`
  - `func NewManager(d dockerctl.Client, image string) *Manager`
  - `func (m *Manager) Start(ctx context.Context, sessionID, accountID, region string) (*Instance, error)`
  - `func (m *Manager) StopSession(ctx context.Context, sessionID string) error`
- Produces (`arena`):
  - `type SessionStatus string` (`starting`, `ready`, `stopping`, `error`)
  - `type Session struct { ID, ScenarioID, AccountID string; Regions []string; AirGapped bool; Status SessionStatus; ConsoleURL, GatewayURL, StartingPrincipalARN string; StartedAt time.Time }`
  - `type SessionEvent struct { Step, Message, Level string; Timestamp time.Time }`
  - `func NewSessionManager(store *db.Store, docker dockerctl.Client, emu *emulator.Manager, onTeardown func(ctx context.Context, sessionID string) error) *SessionManager`
  - `func (sm *SessionManager) SweepOrphans(ctx context.Context) (int, error)`
  - `func (sm *SessionManager) StartSession(ctx context.Context, req StartSessionRequest) (*Session, error)`
  - `func (sm *SessionManager) StopSession(ctx context.Context) error`
  - `func (sm *SessionManager) Active() *Session`
  - `func (sm *SessionManager) Subscribe() (<-chan SessionEvent, func())`

- [ ] **Step 1: Write failing tests (using fake `dockerctl.Client`)**
  - `TestEmulatorStartHardeningFlags`: asserts `RunContainer` receives `CapDrop: ["ALL"]`, `SecurityOpt: ["no-new-privileges"]`, `ReadOnly: true`, `Env` containing `EMULATOR_TELEMETRY=off`, `Labels["aws-arena.session"] == sessionID`, and parses `ca.pem` + ephemeral `emulator_credentials`.
  - `TestSessionManagerSingleActiveLockAndTeardown`: starting session B while A is active returns `ErrSessionActive` (or cleanly stops A when `Replace: true`), emits ordered SSE events (`sweep`/`emulator`/`ready`), and sets `Active() == nil` after `StopSession`.
  - `TestSessionManagerSweepOrphansOnStartup` (**Review Focus #5a**): pre-populates fake Docker client with 2 containers, 2 networks, and 1 volume labeled `aws-arena.session=crashed-123`; asserts `SweepOrphans` removes all 5 resources and returns count `5`.
- [ ] **Step 2: Run tests to verify failure**
  - Run: `cd /Users/fabio/Projects/aws-arena/backend && go test ./internal/emulator ./internal/arena -v`
  - Expected: FAIL.
- [ ] **Step 3: Implement `dockerctl`, `emulator.Manager`, and `arena.SessionManager`**
  - `SweepOrphans` uses `ListByLabel(ctx, "aws-arena.session", "")` (matches any value) and removes containers → networks → volumes in that order, ignoring not-found errors.
- [ ] **Step 4: Run tests to verify pass**
  - Run: `cd /Users/fabio/Projects/aws-arena/backend && go test ./internal/emulator ./internal/arena -v`
  - Expected: PASS.
- [ ] **Step 5: Commit**
  - `git add backend/internal/dockerctl backend/internal/emulator backend/internal/arena && git commit -m "feat(m1): add dockerctl, hardened emulator orchestrator, and session manager with orphan sweep"`

---

### Task 3: Go-Authoritative IAM Policy Engine & STS Service

**Files:**
- Create: `backend/internal/iam/{model,store,eval,service}.go`
- Create: `backend/internal/sts/service.go`
- Test: `backend/internal/iam/eval_test.go`, `backend/internal/iam/service_test.go`, `backend/internal/sts/service_test.go`

**Interfaces:**
- Produces (`iam`):
  - `type EvalRequest struct { AccountID, PrincipalARN, Action, Resource string; Context map[string]string; SourceVpce string; ViaVPCE bool; SessionPolicy *PolicyDoc; SCPs []PolicyDoc }`
  - `type EvalDecision struct { Allowed bool; Reason, MatchedSource string }`
  - `func NewStore(db *db.Store) *Store`
  - `func (s *Store) SetResourcePolicy(ctx context.Context, sessionID, resourceARN string, doc PolicyDoc) error`
  - `func (s *Store) GetResourcePolicy(ctx context.Context, sessionID, resourceARN string) (*PolicyDoc, error)`
  - `func NewEvaluator(store *Store) *Evaluator`
  - `func (e *Evaluator) Evaluate(ctx context.Context, sessionID string, req EvalRequest) EvalDecision` (enforces exact AWS order: Explicit Deny → SCP → VPCE Policy → Resource Policy → Permissions Boundary → Session Policy → Identity Policy → Implicit Deny; supports wildcards `*`/`?`, `NotAction`/`NotResource`, `StringEquals`/`StringNotEquals`/`StringLike`/`ArnLike`/`IpAddress`/`Bool`/`Null`, and `${aws:username}` substitution)
  - `func (e *Evaluator) Invalidate(sessionID string)`
  - `func NewService(store *Store, eval *Evaluator) *Service` (Query/XML handler `ServeQuery(w http.ResponseWriter, r *http.Request, accountID, principalARN string) bool` — takes primitives to avoid a Go import cycle with `sts` — for `CreateUser`, `DeleteUser`, `ListUsers`, `CreateGroup`, `AddUserToGroup`, `CreateRole`, `GetRole`, `DeleteRole`, `ListRoles`, `UpdateAssumeRolePolicy`, `CreatePolicy`, `AttachUserPolicy`, `AttachRolePolicy`, `PutUserPolicy`, `PutRolePolicy`, `PutRolePermissionsBoundary`, `CreateInstanceProfile`, `AddRoleToInstanceProfile`, `CreateAccessKey`, `SimulatePrincipalPolicy`)
- Produces (`sts`):
  - `type CallerIdentity struct { SessionID, AccountID, PrincipalARN, AccessKeyID, SecretAccessKey, SessionToken string; SessionPolicy *iam.PolicyDoc; ExpiresAt time.Time; IsRoot bool }`
  - `func NewService(db *db.Store, iamStore *iam.Store, eval *iam.Evaluator) *Service`
  - `func (s *Service) SeedPrincipal(ctx context.Context, sessionID, accountID, principalARN string, isRoot bool) (*CallerIdentity, error)`
  - `func (s *Service) ResolveAccessKey(accessKeyID string) (*CallerIdentity, bool)`
  - `func (s *Service) ServeQuery(w http.ResponseWriter, r *http.Request, caller *CallerIdentity) bool` (`GetCallerIdentity`, `AssumeRole` checking Trust Policy + `ExternalId` + session policy intersection + duration, `GetSessionToken`)

- [ ] **Step 1: Write failing tests covering all 8 IAM evaluation steps & STS flows**
  - `TestIAMEvalExplicitDenyOverridesAllow`: Identity `Allow *`, Resource `Deny s3:DeleteObject` → `Allowed: false, MatchedSource: "explicit_deny"`.
  - `TestIAMEvalSCPEnforcement`: Member account SCP denies `ec2:TerminateInstances` → denied even with `AdministratorAccess`; Management account bypasses SCP.
  - `TestIAMEvalVPCEPolicyRestriction`: `ViaVPCE: true` with VPCE policy allowing only `arn:aws:s3:::allowed/*` → denies `arn:aws:s3:::other/key`.
  - `TestIAMEvalPermissionsBoundaryAndSessionPolicy`: Boundary or session policy intersection caps Identity `Allow *`.
  - `TestIAMEvalResourcePolicyCrossAccountAndSameAccount`: S3/KMS resource policy grants `kms:Decrypt` when identity policy has no allow.
  - `TestIAMSimulatePrincipalPolicy`: returns exact `allowed`/`explicitDeny`/`implicitDeny` matching `Evaluate`.
  - `TestSTSAssumeRoleEnforcesTrustAndExternalId`: wrong `ExternalId` → `403 AccessDenied`; matching `ExternalId` returns valid temporary `AccessKeyId`/`SecretAccessKey`/`SessionToken` resolvable by `ResolveAccessKey`; expired token returns `ok == false`.
- [ ] **Step 2: Run tests to verify failure**
  - Run: `cd /Users/fabio/Projects/aws-arena/backend && go test ./internal/iam ./internal/sts -v`
  - Expected: FAIL.
- [ ] **Step 3: Implement `backend/internal/iam/*` and `backend/internal/sts/service.go`**
  - Keep an in-memory per-session policy cache inside `Evaluator` protected by `sync.RWMutex`, synchronously invalidated on every mutating IAM call.
- [ ] **Step 4: Run tests to verify pass**
  - Run: `cd /Users/fabio/Projects/aws-arena/backend && go test ./internal/iam ./internal/sts -v`
  - Expected: PASS.
- [ ] **Step 5: Commit**
  - `git add backend/internal/iam backend/internal/sts && git commit -m "feat(m1): implement go-authoritative IAM 8-step evaluator and STS AssumeRole engine"`

---

### Task 4: Unified AWS API Gateway, SigV4 Parser, Account-ID Normalization & S3/KMS Proxy

**Files:**
- Create: `backend/internal/gateway/{sigv4,protocol,normalize,audit,gateway}.go`
- Test: `backend/internal/gateway/sigv4_test.go`, `backend/internal/gateway/protocol_test.go`, `backend/internal/gateway/gateway_test.go`

**Interfaces:**
- Consumes: `iam.Evaluator`, `iam.Store`, `sts.Service`, `emulator.Manager`, `arena.SessionManager`
- Produces (`gateway`):
  - `type ParsedRequest struct { Service, Action, Region string; ResourceARNs []string; Context map[string]string; AccessKeyID string; IsPresigned bool; RawBody []byte }`
  - `func ParseSigV4(r *http.Request) (accessKey, region, service, payloadHash string, presigned bool, err error)`
  - `func ClassifyRequest(r *http.Request, body []byte) (*ParsedRequest, error)`
  - `func NormalizeAccountID(body []byte, contentType, fromID, toID string) []byte`
  - `type ServiceHandler interface { HandleAWS(w http.ResponseWriter, r *http.Request, parsed *ParsedRequest, caller *sts.CallerIdentity) bool }`
  - `type AuditEvent struct { SessionID, AccountID, Region, Service, Action, PrincipalARN, SourceIP, SourceVpce, ErrorCode string; Allowed bool; Timestamp time.Time }`
  - `func New(cfg Config, sm *arena.SessionManager, stsSvc *sts.Service, iamSvc *iam.Service, iamStore *iam.Store, eval *iam.Evaluator, emu *emulator.Manager, store *db.Store, extra map[string]ServiceHandler) *Gateway`
  - `func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request)`
  - `func (g *Gateway) RegisterService(service string, h ServiceHandler)`
  - `func (g *Gateway) SetVPCEPolicyLookup(fn func(vpceID string) *iam.PolicyDoc)`

- [ ] **Step 1: Write failing tests**
  - `TestParseSigV4CLIv2Variants` (**Review Focus #2**): tests standard `Authorization: AWS4-HMAC-SHA256`, `x-amz-content-sha256: STREAMING-AWS4-HMAC-SHA256-PAYLOAD`, `UNSIGNED-PAYLOAD`, and presigned query params (`X-Amz-Credential`, `X-Amz-Algorithm`, `X-Amz-Signature`).
  - `TestClassifyS3PathStyleAndKMSJSON11`: path-style `PUT /my-bucket/hello.txt` → `{Service:"s3", Action:"s3:PutObject", ResourceARNs:["arn:aws:s3:::my-bucket/hello.txt"]}`; `X-Amz-Target: TrentService.Decrypt` → `{Service:"kms", Action:"kms:Decrypt"}`.
  - `TestGatewayRejectsUndeclaredRegion`: request targeting `eu-west-1` in a `us-east-1`-only session returns `400` `InvalidRegion` before touching `aws-emulator`.
  - `TestGatewayEnforcesS3BucketPolicyAndKMSKeyPolicy`: intercepts `PutBucketPolicy` / `PutKeyPolicy` into `iamStore.SetResourcePolicy` and denies unauthorized `GetObject` / `kms:Decrypt` with protocol-authentic XML (`AccessDenied`) / JSON (`AccessDeniedException`) `403`, recording `Allowed: false` in `audit_events`.
  - `TestGatewayAccountIDNormalization`: rewrites `000000000000` ↔ `111111111111` in JSON and XML emulator responses without corrupting non-account numbers.
  - `TestGatewayTrustsSourceVpceHeaderOnlyFromInternalListener`: strips `X-Arena-Source-Vpce` from host `:4566` requests so host callers cannot spoof a VPC Endpoint.
- [ ] **Step 2: Run tests to verify failure**
  - Run: `cd /Users/fabio/Projects/aws-arena/backend && go test ./internal/gateway -v`
  - Expected: FAIL.
- [ ] **Step 3: Implement `backend/internal/gateway/*`**
  - Re-sign proxied requests to `aws-emulator` using `aws-sdk-go-v2/aws/signer/v4` with the account's ephemeral `emulator_credentials`, talking HTTPS over `http.Transport` configured with the emulator's `ca.pem`.
- [ ] **Step 4: Run tests to verify pass**
  - Run: `cd /Users/fabio/Projects/aws-arena/backend && go test ./internal/gateway -v`
  - Expected: PASS.
- [ ] **Step 5: Commit**
  - `git add backend/internal/gateway && git commit -m "feat(m1): add unified AWS API gateway, SigV4 parser, region guard, and S3/KMS proxy"`

---

### Task 5: Go-Authoritative EC2, VPC, VPCE & EBS Control Plane

**Files:**
- Create: `backend/internal/ec2cp/{model,store,cidr,vpc,vpce,ec2,ebs,service}.go`
- Test: `backend/internal/ec2cp/cidr_test.go`, `backend/internal/ec2cp/service_test.go`

**Interfaces:**
- Consumes: `db.Store`, `gateway.ServiceHandler`, `iam.Store` (for VPCE policies), `iam.Evaluator` (for KMS checks on encrypted EBS)
- Produces (`ec2cp`):
  - `type ReconcileEvent struct { SessionID, Kind, ResourceID string; Timestamp time.Time }` (`Kind`: `vpc`, `subnet`, `rtb`, `igw`, `nat`, `peering`, `sg`, `nacl`, `vpce`, `instance`, `volume`)
  - `func NewStore(db *db.Store) *Store`
  - `func NewService(store *Store, iamStore *iam.Store, eval *iam.Evaluator, hostCIDRs func(ctx context.Context) ([]string, error)) *Service`
  - `func (s *Service) Events() <-chan ReconcileEvent`
  - `func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, parsed *gateway.ParsedRequest, caller *sts.CallerIdentity) bool`
  - Supports EC2 Query/XML actions:
    - VPC/Net: `CreateVpc`, `DescribeVpcs`, `DeleteVpc`, `CreateSubnet`, `DescribeSubnets`, `ModifySubnetAttribute`, `DeleteSubnet`, `CreateInternetGateway`, `AttachInternetGateway`, `DetachInternetGateway`, `DescribeInternetGateways`, `AllocateAddress`, `CreateNatGateway`, `DescribeNatGateways`, `CreateRouteTable`, `CreateRoute`, `ReplaceRoute`, `DeleteRoute`, `AssociateRouteTable`, `DescribeRouteTables`, `CreateVpcPeeringConnection`, `AcceptVpcPeeringConnection`, `DescribeVpcPeeringConnections`
    - Security: `CreateSecurityGroup`, `DescribeSecurityGroups`, `AuthorizeSecurityGroupIngress`, `AuthorizeSecurityGroupEgress`, `RevokeSecurityGroupIngress`, `RevokeSecurityGroupEgress` (supporting CIDR + `SourceSecurityGroupId` SG-to-SG), `CreateNetworkAcl`, `CreateNetworkAclEntry`, `ReplaceNetworkAclEntry`, `DeleteNetworkAclEntry`, `ReplaceNetworkAclAssociation`, `DescribeNetworkAcls`
    - VPCE: `CreateVpcEndpoint` (`Gateway` for `s3`, `Interface` for `kms`/`sts`, storing policy document in `iamStore`), `ModifyVpcEndpoint`, `DescribeVpcEndpoints`, `DeleteVpcEndpoints`
    - Compute/Storage: `RunInstances` (supports `InstanceType` CPU/RAM caps, `SubnetId`, `SecurityGroupIds`, `AssociatePublicIpAddress`, `UserData`, `IamInstanceProfile`, `MetadataOptions.HttpTokens`), `DescribeInstances`, `StopInstances`, `StartInstances`, `TerminateInstances`, `CreateVolume` (supports `Encrypted` + `KmsKeyId`), `AttachVolume`, `DetachVolume`, `DescribeVolumes`, `CreateSnapshot`, `DescribeSnapshots`, `CreateTags`, `DescribeTags`

- [ ] **Step 1: Write failing tests**
  - `TestCreateVpcRejectsHostCIDROverlap` (**Review Focus #5b**): injects fake `hostCIDRs` returning `["172.17.0.0/16"]`; `CreateVpc` with `CidrBlock=172.17.0.0/16` or `172.17.1.0/24` returns HTTP `400` XML `<Code>InvalidVpcRange</Code>`.
  - `TestVPCSubnetRouteTableSGAndNACLCRUD`: full create/describe/modify flow returns valid EC2 Query/XML responses (`vpc-`, `subnet-`, `rtb-`, `sg-`, `acl-`) and emits matching `ReconcileEvent`s.
  - `TestCreateVpcEndpointStoresPolicy`: `CreateVpcEndpoint` for `com.amazonaws.us-east-1.s3` (`Gateway`) and `com.amazonaws.us-east-1.kms` (`Interface`) saves endpoint policy into `iamStore` and emits `vpce` reconcile event.
  - `TestCreateEncryptedEBSVolumeRequiresKMSPermission`: when `Encrypted=true` and caller lacks `kms:CreateGrant`/`kms:GenerateDataKey`, returns `403 UnauthorizedOperation`.
- [ ] **Step 2: Run tests to verify failure**
  - Run: `cd /Users/fabio/Projects/aws-arena/backend && go test ./internal/ec2cp -v`
  - Expected: FAIL.
- [ ] **Step 3: Implement `backend/internal/ec2cp/*`**
  - Allocate deterministic subnet-router `.1`, DNS `.2`, and instance IPs (`.10+`) inside `store.go` so Go state and Docker networks never drift.
- [ ] **Step 4: Run tests to verify pass**
  - Run: `cd /Users/fabio/Projects/aws-arena/backend && go test ./internal/ec2cp -v`
  - Expected: PASS.
- [ ] **Step 5: Commit**
  - `git add backend/internal/ec2cp && git commit -m "feat(m1): add go-authoritative EC2, VPC, VPCE, and EBS Query/XML control plane"`

---

### Task 6: Docker/Linux VPC Data Plane Reconciler (Router, NACLs, `netns` SGs, VPCEs & Host Ingress)

**Files:**
- Create: `backend/internal/reconciler/{reconciler,vpc,sg,vpce,ingress}.go`
- Modify: `runtime/vpc-router/entrypoint.sh`
- Test: `backend/internal/reconciler/vpc_test.go`, `backend/internal/reconciler/sg_test.go` (unit tests validating generated `iproute2`/`nftables`/`dnsmasq` scripts against fake `dockerctl.Client`), plus Docker integration test tagged `//go:build integration`

**Interfaces:**
- Consumes: `dockerctl.Client`, `ec2cp.Store`, `ec2cp.ReconcileEvent`
- Produces (`reconciler`):
  - `func New(docker dockerctl.Client, store *ec2cp.Store, cfg Config) *Reconciler` (`Config` carries `RouterImage`, `EC2AL2023Image`, `EC2UbuntuImage`, `GatewayInternalAddr`, `AirGapped bool`)
  - `func (r *Reconciler) Start(ctx context.Context, events <-chan ec2cp.ReconcileEvent)`
  - `func (r *Reconciler) ReconcileNow(ctx context.Context, sessionID string) error`
  - `func (r *Reconciler) TeardownSession(ctx context.Context, sessionID string) error`
  - `func (r *Reconciler) ResolveIngressTarget(host string) (vpcRouterName, targetIP string, targetPort int, ok bool)`
  - `func (r *Reconciler) BuildNACLScript(nacl ec2cp.NetworkAcl, subnetCIDR string) string`
  - `func (r *Reconciler) BuildSGScript(sgs []ec2cp.SecurityGroup, memberIPs map[string][]string) string`

- [ ] **Step 1: Write failing unit tests for script generation & reconciliation**
  - `TestBuildNACLScriptPreservesStatelessOrderAndEphemeralRule` (**Review Focus #3a**): numbered rules `100 allow tcp 80`, `deny *` outbound → asserts `nftables` rules have NO `ct state established,related accept`, evaluate in ascending rule number, and end with explicit `drop` (proving missing `1024-65535` drops return packets).
  - `TestBuildSGScriptStatefulAndDynamicSGToSGSets` (**Review Focus #3b**): asserts `ct state established,related accept` is emitted first, generates named `nft set`s per referenced `SourceSecurityGroupId`, and populates member IPs for intra-subnet filtering.
  - `TestVPCRouterReconcileAirGapAndPrivateSubnetVPCE` (**Review Focus #4a**): verifies `vpc-router` connects to external bridge only when `AirGapped == false`; verifies `s3` Gateway VPCE injects a prefix-list route to internal Gateway with header `X-Arena-Source-Vpce: <vpce-id>`; verifies `kms`/`sts` Interface VPCE writes `dnsmasq` private DNS record resolving `kms.<region>.amazonaws.com` to the local VPCE ENI IP; verifies isolated private subnet (no IGW/NAT/VPCE) receives NO route to `GatewayInternalAddr`.
- [ ] **Step 2: Run tests to verify failure**
  - Run: `cd /Users/fabio/Projects/aws-arena/backend && go test ./internal/reconciler -v`
  - Expected: FAIL.
- [ ] **Step 3: Implement `reconciler`, `vpc`, `sg`, `vpce`, and `ingress` modules**
  - SG helper runs a short-lived container with `NetworkMode: container:<ec2-id>` and `CapAdd: ["NET_ADMIN"]` to apply `nftables` outside the unprivileged EC2 container.
  - Peering links two `vpc-router` containers over a dedicated `--internal` network and installs strictly single-hop routes (non-transitive).
  - `ResolveIngressTarget` matches `<public-ip-or-eip>.ingress.localhost` and proxies strictly through `vpc-router`'s IGW interface so NACLs/SGs/Route Tables enforce host-originated requests.
- [ ] **Step 4: Run unit tests to verify pass**
  - Run: `cd /Users/fabio/Projects/aws-arena/backend && go test ./internal/reconciler -v`
  - Expected: PASS.
- [ ] **Step 5: Commit**
  - `git add backend/internal/reconciler runtime/vpc-router && git commit -m "feat(m1): implement VPC router, stateless NACLs, external netns SGs, VPCEs, and host ingress"`

---

### Task 7: EC2 Container Runtime, EBS Volumes, IMDSv2 (`169.254.169.254`) & Terminal WebSockets

**Files:**
- Create: `backend/internal/reconciler/ec2.go`
- Create: `backend/internal/imds/server.go`
- Create: `backend/internal/terminal/ws.go`
- Test: `backend/internal/reconciler/ec2_test.go`, `backend/internal/imds/server_test.go`, `backend/internal/terminal/ws_test.go`

**Interfaces:**
- Consumes: `dockerctl.Client`, `ec2cp.Store`, `sts.Service`, `arena.SessionManager`
- Produces (`reconciler/ec2.go`):
  - `func (r *Reconciler) ReconcileInstance(ctx context.Context, inst ec2cp.Instance) error` (maps instance types: `t3.nano`→`0.5/512MB`, `t3.micro`→`1/1024MB`, `t3.small`→`1/2048MB`, `pids-limit=256`; attaches `--cap-drop ALL`, zero `CAP_NET_ADMIN`/`CAP_SYS_ADMIN`; mounts EBS Docker volumes; injects User Data; updates `netns` SGs)
  - `func (r *Reconciler) ReconcileVolume(ctx context.Context, vol ec2cp.Volume) error`
- Produces (`imds`):
  - `func NewServer(ec2Store *ec2cp.Store, stsSvc *sts.Service) *Server`
  - `func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request)` (routes: `PUT /latest/api/token`, `GET /latest/meta-data/instance-id`, `GET /latest/meta-data/local-ipv4`, `GET /latest/meta-data/placement/availability-zone`, `GET /latest/meta-data/iam/security-credentials/`, `GET /latest/meta-data/iam/security-credentials/{role}`)
- Produces (`terminal`):
  - `func NewHandler(docker dockerctl.Client, ec2Store *ec2cp.Store, sm *arena.SessionManager) *Handler`
  - `func (h *Handler) ServeCloudShell(w http.ResponseWriter, r *http.Request)` (`/ws/terminal/cloudshell`)
  - `func (h *Handler) ServeEC2(w http.ResponseWriter, r *http.Request)` (`/ws/terminal/ec2/{instanceId}`)

- [ ] **Step 1: Write failing tests**
  - `TestReconcileInstanceUnprivilegedLimitsAndEBS` (**Review Focus #3c**): asserts EC2 `ContainerSpec` has `CapDrop: ["ALL"]`, empty `CapAdd`, no `/var/run/docker.sock` bind, exact `CPUs`/`MemoryBytes`/`PidsLimit` for `t3.micro`, and EBS volume bind at `/mnt/arena-ebs/<vol-id>`.
  - `TestIMDSv2TokenEnforcementAndCreds` (**Review Focus #4b**): when instance has `HttpTokens="required"`, `GET /latest/meta-data/iam/security-credentials/` without token returns `401 Unauthorized`; `PUT /latest/api/token` with `X-aws-ec2-metadata-token-ttl-seconds: 21600` returns a token; repeating `GET` with valid token returns the attached Instance Profile role name and live STS JSON (`AccessKeyId`, `SecretAccessKey`, `Token`, `Expiration`).
  - `TestTerminalWSRejectsStaleSessionAndMissingOrigin`: verifies WebSocket rejects mismatched `Origin` and expired session IDs.
- [ ] **Step 2: Run tests to verify failure**
  - Run: `cd /Users/fabio/Projects/aws-arena/backend && go test ./internal/reconciler ./internal/imds ./internal/terminal -v`
  - Expected: FAIL.
- [ ] **Step 3: Implement `ec2.go`, `imds/server.go`, and `terminal/ws.go`**
  - `imds.Server` resolves calling instance by source container IP lookup in `ec2Store` (no client-supplied instance ID spoofing).
- [ ] **Step 4: Run tests to verify pass**
  - Run: `cd /Users/fabio/Projects/aws-arena/backend && go test ./internal/reconciler ./internal/imds ./internal/terminal -v`
  - Expected: PASS.
- [ ] **Step 5: Commit**
  - `git add backend/internal/reconciler/ec2.go backend/internal/imds backend/internal/terminal && git commit -m "feat(m1): add unprivileged EC2 runtime, EBS volumes, IMDSv2 server, and terminal websockets"`

---

### Task 8: Arena Engine Hooks, `CheckRunner` & 3 M1 Smoke-Test Scenarios

**Files:**
- Create: `backend/internal/arena/{envelope,runner,checks,api}.go`
- Create: `scenarios/m1/m1-broken-nacl-sg-web.yaml`
- Create: `scenarios/m1/m1-private-s3-vpce.yaml`
- Create: `scenarios/m1/m1-iam-explicit-deny.yaml`
- Test: `backend/internal/arena/envelope_test.go`, `backend/internal/arena/checks_test.go`

**Interfaces:**
- Consumes: `registry.Registry`, `arena.SessionManager`, `dockerctl.Client`, `iam.Evaluator`, `ec2cp.Store`
- Produces (`arena`):
  - `type ScenarioEnvelope struct { ID, Title, Domain, Difficulty, Summary string; Regions []string; AirGapped bool; StartingPrincipal string; Briefing string; Hints []string; SetupSteps, SolutionSteps []ActionStep; Checks []CheckSpec }`
  - `type ActionStep struct { ID, Type, Service, Action string; Params map[string]any; Save map[string]string; TargetInstance string; Command string }` (`Type`: `aws.call` | `ec2.exec`)
  - `type CheckResult struct { ID, Label, Status, Evidence string }` (`Status`: `PASS` | `FAIL` | `ERROR`)
  - `func LoadScenarios(dir string, reg *registry.Registry) ([]ScenarioEnvelope, error)` (fails load if any `aws.call` is unsupported in `reg`)
  - `func RunSteps(ctx context.Context, steps []ActionStep, exec ActionExecutor) (map[string]string, error)` (resolves `{{var}}` bindings)
  - `func EvaluateChecks(ctx context.Context, checks []CheckSpec, deps CheckDeps) []CheckResult` (`aws_resource_assert`, `iam_simulate_call`, `vpc_probe`, `ec2_exec_assert`, `kms_crypto_assert`, `dns_resolve_assert`)
  - `func NewAPIHandler(sm *SessionManager, scenarios []ScenarioEnvelope, runner *Runner) http.Handler` (`/api/arena/scenarios`, `POST /api/arena/sessions`, `DELETE /api/arena/sessions/current`, `GET /api/arena/sessions/current`, `GET /api/arena/sessions/events`, `POST /api/arena/sessions/current/check`, `GET /api/arena/sessions/current/hints/{index}`)

- [ ] **Step 1: Write failing tests**
  - `TestLoadScenariosValidatesAllM1SmokeTestsAgainstRegistry`: loads all 3 YAMLs in `scenarios/m1/` against `registry/capabilities.yaml`, asserts 3 scenarios loaded, every `aws.call` passes `reg.IsSupported`, and a synthetic scenario with an unsupported op returns an error.
  - `TestRunStepsSubstitutesVarBindings`: `step1` saves `vpc_id` from output; `step2` receives substituted `{{vpc_id}}`.
  - `TestEvaluateChecksCoversAll6M1Primitives`: tests `PASS` and `FAIL` verdicts with clear evidence strings for `aws_resource_assert`, `iam_simulate_call`, `vpc_probe`, `ec2_exec_assert`, `kms_crypto_assert`, `dns_resolve_assert`.
- [ ] **Step 2: Run tests to verify failure**
  - Run: `cd /Users/fabio/Projects/aws-arena/backend && go test ./internal/arena -v`
  - Expected: FAIL.
- [ ] **Step 3: Implement `envelope.go`, `runner.go`, `checks.go`, `api.go`, and author the 3 smoke-test scenarios**
  - `m1-broken-nacl-sg-web.yaml`: public EC2 web server unreachable from host ingress because outbound NACL lacks ephemeral ports `1024-65535` and SG blocks TCP `80`.
  - `m1-private-s3-vpce.yaml`: EC2 in isolated private subnet cannot read S3 object; solution creates Gateway VPC Endpoint for `s3` and attaches route table + bucket/VPCE policy.
  - `m1-iam-explicit-deny.yaml`: role fails `kms:Decrypt` + `s3:GetObject` due to explicit `Deny` in inline policy and missing KMS Key Policy allow.
- [ ] **Step 4: Run tests to verify pass**
  - Run: `cd /Users/fabio/Projects/aws-arena/backend && go test ./internal/arena -v`
  - Expected: PASS.
- [ ] **Step 5: Commit**
  - `git add backend/internal/arena scenarios/m1 && git commit -m "feat(m1): add ScenarioEnvelope, Action DSL, CheckRunner, and 3 smoke-test scenarios"`

---

### Task 9: Console BFF (`errgroup`), Main Host Router & `doctor --verify-emulator`

**Files:**
- Create: `backend/internal/bff/bff.go`
- Create: `backend/internal/doctor/doctor.go`
- Create: `backend/cmd/aws-arena/main.go`
- Test: `backend/internal/bff/bff_test.go`, `backend/internal/doctor/doctor_test.go`

**Interfaces:**
- Consumes: `arena.SessionManager`, `registry.Registry`, `iam.Store`, `sts.Service`, `ec2cp.Store`, `gateway.Gateway`, `reconciler.Reconciler`, `imds.Server`, `terminal.Handler`, `arena.APIHandler`
- Produces (`bff`):
  - `func New(deps Deps) *Handler`
  - `func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request)`
  - Routes (ALL under `<session>.console.localhost:8080/api/console/*`):
    - `GET /capabilities`
    - `GET /session` (active principal, allowed regions, session ID, expiry, CLI snippet)
    - `POST /switch-role` (executes real `sts:AssumeRole`; updates HttpOnly console session cookie)
    - `GET /home` (parallel `errgroup` aggregation of resource counts across IAM, VPC, EC2, EBS, S3, KMS)
    - `GET /iam/overview`, `GET /vpc/overview`, `GET /ec2/instances`, `GET /ec2/volumes`, `GET /s3/buckets`, `GET /kms/keys`, `POST /proxy` (forwards vetted capability-checked mutations through `gateway.Gateway`)
- Produces (`doctor`):
  - `func VerifyEmulator(ctx context.Context, emu *emulator.Manager, reg *registry.Registry) (*Report, error)` (runs live smoke calls for S3 `CreateBucket`/`PutObject`/`GetObject`/`DeleteBucket` and KMS `CreateKey`/`Encrypt`/`Decrypt`)
- Produces (`cmd/aws-arena/main.go`):
  - `serve` (default): starts `:8080` host-dispatch router (`localhost` → `arena-web` + `/api/arena/*`; `<sid>.console.localhost` → `console-web` + `/api/console/*` + `/ws/terminal/*`; `<ip>.ingress.localhost` → `reconciler.ResolveIngressTarget` IGW proxy), `:4566` HTTP Gateway, optional `:4567` HTTPS Gateway, internal workload Gateway + `169.254.169.254` IMDSv2 listener; sweeps orphan Docker resources on boot.
  - `doctor --verify-emulator`: prints JSON/text report and exits `0` iff all M1 emulator checks pass.

- [ ] **Step 1: Write failing tests**
  - `TestBFFStaleSessionReturns410Gone` (**Review Focus #1a**): request with `Host: old-session-99.console.localhost:8080` when active session is `active-01` returns HTTP `410` and JSON `{"error":"session_expired"}` without calling IAM/EC2/S3 stores.
  - `TestBFFHomeAggregatesInParallelAndSwitchRoleUsesRealSTS`: verifies `/home` returns counts for all 6 M1 services; verifies `/switch-role` with denied trust policy returns `403`, and valid trust policy rotates console caller identity.
  - `TestDoctorVerifyEmulatorReportsFailures`: verifies missing/501 response marks operation `FAIL` and returns non-zero exit status flag.
- [ ] **Step 2: Run tests to verify failure**
  - Run: `cd /Users/fabio/Projects/aws-arena/backend && go test ./internal/bff ./internal/doctor -v`
  - Expected: FAIL.
- [ ] **Step 3: Implement `bff.go`, `doctor.go`, and `cmd/aws-arena/main.go`**
- [ ] **Step 4: Run full Go backend test suite & build**
  - Run: `cd /Users/fabio/Projects/aws-arena/backend && go test ./... -race -v && go build ./cmd/aws-arena`
  - Expected: PASS and binary builds cleanly.
- [ ] **Step 5: Commit**
  - `git add backend/internal/bff backend/internal/doctor backend/cmd/aws-arena && git commit -m "feat(m1): add console BFF, stale-session 410 guard, host router, and doctor CLI"`

---

### Task 10: Cloudscape Cloud Console SPA (`apps/console-web`)

**Files:**
- Create: `apps/console-web/{package.json,tsconfig.json,vite.config.ts,index.html}`
- Create: `apps/console-web/src/{main.tsx,App.tsx,api.ts,capabilities.ts}`
- Create: `apps/console-web/src/components/{ConsoleShell.tsx,SwitchRoleModal.tsx,CloudShellDrawer.tsx,SessionExpired.tsx}`
- Create: `apps/console-web/src/pages/{HomePage.tsx,IAMPage.tsx,VPCPage.tsx,EC2Page.tsx,S3Page.tsx,KMSPage.tsx}`
- Test: `apps/console-web/src/__tests__/{ConsoleShell,SessionExpired,CapabilityGuard}.test.tsx`

**Interfaces:**
- Consumes: `http://<session-id>.console.localhost:8080/api/console/*` and `/ws/terminal/*`
- Uses: `@cloudscape-design/components` (Apache 2.0), `@cloudscape-design/global-styles`, `@tanstack/react-query`, `@xterm/xterm`, `vitest`, `@testing-library/react`

- [ ] **Step 1: Scaffold `apps/console-web` configs and write failing Vitest tests**
  - `SessionExpired.test.tsx` (**Review Focus #1b**): mocked `410 Gone` (`{"error":"session_expired"}`) renders `"Session expired"` heading and `"Return to Arena"` link pointing to `http://localhost:8080`.
  - `CapabilityGuard.test.tsx`: unverified operation in `/capabilities` is hidden/disabled rather than clickable; service search shows only M1-supported services.
  - `ConsoleShell.test.tsx`: region dropdown locks strictly to session's declared region(s); Switch Role modal displays `403` error from real `sts:AssumeRole` failure without silently switching.
- [ ] **Step 2: Run Vitest inside `node:22-alpine` to verify failure**
  - Run: `docker run --rm -v /Users/fabio/Projects/aws-arena/apps/console-web:/app -w /app node:22-alpine sh -c "npm install && npx vitest run"`
  - Expected: FAIL.
- [ ] **Step 3: Implement Cloudscape Console shell, Switch Role modal, CloudShell `xterm.js` drawer, independent branding header (zero AWS logos), and pages for Home, IAM, VPC/VPCE, EC2/EBS (incl. Instance Connect/SSM button & host ingress URL copy), S3, and KMS**
- [ ] **Step 4: Run Vitest and production Vite build inside `node:22-alpine`**
  - Run: `docker run --rm -v /Users/fabio/Projects/aws-arena/apps/console-web:/app -w /app node:22-alpine sh -c "npx vitest run && npm run build"`
  - Expected: All tests PASS and `dist/` builds cleanly.
- [ ] **Step 5: Commit**
  - `git add apps/console-web && git commit -m "feat(m1): add Cloudscape console-web SPA with IAM, VPC/VPCE, EC2/EBS, S3, KMS, and CloudShell"`

---

### Task 11: Arena Portal SPA (`apps/arena-web`)

**Files:**
- Create: `apps/arena-web/{package.json,tsconfig.json,vite.config.ts,index.html}`
- Create: `apps/arena-web/src/{main.tsx,App.tsx,api.ts}`
- Create: `apps/arena-web/src/components/{ScenarioCard.tsx,ActiveSessionView.tsx,CheckVerdictPanel.tsx,BootLogStream.tsx}`
- Test: `apps/arena-web/src/__tests__/ArenaPortal.test.tsx`

**Interfaces:**
- Consumes: `http://localhost:8080/api/arena/*` (scenario catalog, free sandbox launch with optional `air_gapped` toggle, SSE boot log stream, active session briefing/timer/hints/Check/Stop)

- [ ] **Step 1: Scaffold `apps/arena-web` configs and write failing Vitest tests**
  - `ArenaPortal.test.tsx`: renders all 3 M1 smoke-test scenarios + Free Sandbox launcher; clicking **Start Scenario** calls `POST /api/arena/sessions`, displays returned `http://<sid>.console.localhost:8080` link and copyable `AWS_ENDPOINT_URL=http://127.0.0.1:4566` snippet; clicking **Check** renders `PASS`/`FAIL` badges with evidence; progressive hint reveal fetches `/hints/{index}` on demand.
- [ ] **Step 2: Run Vitest inside `node:22-alpine` to verify failure**
  - Run: `docker run --rm -v /Users/fabio/Projects/aws-arena/apps/arena-web:/app -w /app node:22-alpine sh -c "npm install && npx vitest run"`
  - Expected: FAIL.
- [ ] **Step 3: Implement `apps/arena-web` components and API client**
- [ ] **Step 4: Run Vitest and production Vite build inside `node:22-alpine`**
  - Run: `docker run --rm -v /Users/fabio/Projects/aws-arena/apps/arena-web:/app -w /app node:22-alpine sh -c "npx vitest run && npm run build"`
  - Expected: All tests PASS and `dist/` builds cleanly.
- [ ] **Step 5: Commit**
  - `git add apps/arena-web && git commit -m "feat(m1): add arena-web portal SPA with scenario launcher, SSE logs, hints, and check panel"`

---

### Task 12: Containerized `aws-arena-core`, `setup.sh`, `README.md` & End-to-End M1 Verification

**Files:**
- Create: `Dockerfile` (multi-stage: builds `console-web` & `arena-web` via `node:22-alpine`, compiles Go binary via `golang:1.26-alpine`, ships minimal runtime image with embedded static assets, `registry/`, `scenarios/`)
- Create: `setup.sh` (cross-platform macOS/Linux/WSL2 audit + confirmation prompt before image builds/container launch, `--yes` / `--check` flags, mounts `/var/run/docker.sock` and `./data`, binds ports strictly to `127.0.0.1`)
- Create: `README.md` (100% English: quickstart, security model, real-egress & air-gap toggle note, non-affiliation trademark disclaimer, architecture overview, M1 scope)
- Create: `scripts/verify-m1.sh` (builds images, runs `doctor --verify-emulator`, runs AWS CLI v2 smoke commands against `:4566`, executes all 3 `scenarios/m1/*.yaml` verifying setup → Check FAILS → solution → Check PASSES, tests stale console URL `410`, verifies teardown leaves 0 `aws-arena.session=*` Docker resources)

- [ ] **Step 1: Write `Dockerfile`, `setup.sh` (`chmod +x`), `README.md`, and `scripts/verify-m1.sh` (`chmod +x`)**
- [ ] **Step 2: Run `./setup.sh --check` and inspect `Dockerfile` / `setup.sh` syntax**
  - Run: `bash -n /Users/fabio/Projects/aws-arena/setup.sh && bash -n /Users/fabio/Projects/aws-arena/scripts/verify-m1.sh && /Users/fabio/Projects/aws-arena/setup.sh --check`
  - Expected: clean syntax check and accurate prerequisite report (Docker `29.8.2`, `aws-cli/2.42.7`).
- [ ] **Step 3: Run full Milestone 1 verification script**
  - Run: `/Users/fabio/Projects/aws-arena/scripts/verify-m1.sh`
  - Expected: `doctor --verify-emulator` exits `0`; host AWS CLI v2 S3/KMS/IAM/VPC commands pass; all 3 smoke-test scenarios prove `setup → FAIL → solution → PASS`; stale console URL returns HTTP `410`; final Docker label count for `aws-arena.session` is `0`.
- [ ] **Step 4: Commit**
  - `git add Dockerfile setup.sh README.md scripts/verify-m1.sh && git commit -m "chore(m1): add aws-arena-core Dockerfile, setup.sh, README, and e2e verification script"`
