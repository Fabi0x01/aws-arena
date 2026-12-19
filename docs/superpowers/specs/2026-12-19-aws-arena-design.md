# AWS Arena — Architecture & Product Design Doc

**Date:** 2026-12-19
**Repository:** `https://github.com/Fabi0x01/aws-arena` (private during initial build; planned MIT open-source release)
**Local Path:** `/Users/fabio/Projects/aws-arena`
**Status:** Approved (2026-12-19) — Milestone 1 Plan Ready (`docs/superpowers/plans/2026-12-19-milestone-1-core-infra.md`)

> **Disclaimer / Independence:** AWS Arena is an independent, community-oriented open-source study and local simulation tool. It is not affiliated with, sponsored by, or endorsed by Amazon Web Services, Inc. "AWS" and AWS service names are trademarks of Amazon.com, Inc. or its affiliates. The console UI legally builds on the Apache 2.0-licensed Cloudscape Design System (`@cloudscape-design/components`) with independent branding and no AWS logos or official brand assets.

---

## 1. Intent & Why

AWS Arena is a standalone, local-first, open-source cloud simulation platform, high-fidelity Cloudscape Web Console, and hands-on certification/troubleshooting Arena.

It exists to serve two primary purposes:
1. **Flagship open-source portfolio & community project** addressing the 2026 gap after LocalStack retired its open Community Edition (March 2026, requiring accounts/tokens and starting paid tiers at ~$39/dev/month) and AWS released `aws/aws-emulator` (CC0-1.0) as a headless Rust binary with no Web Console, no IAM policy enforcement, no multi-account Organizations/Control Tower orchestration, and no real EC2/VPC/ECS/EKS/multi-language Lambda data planes.
2. **Personal AWS hands-on study and troubleshooting environment** for certification preparation (SAA, SOA, DVA, SAP, Security, Networking) and real-world architecture debugging with zero surprise cloud bills and zero 1-hour session timers.

Monetization is explicitly **not** a current goal. Any future hosted/cloud offering would only be evaluated after months of open-source usage and direct community feedback.

---

## 2. Goals, Non-Goals & Anti-Goals

### Goals
- **Two-surface AWS Jam–style workflow:**
  - **Arena Portal** (`http://localhost:8080`): certification domains, scenario catalog, incident briefing, timer, progressive hints, deterministic **Check** button, and (later) AI Scenario Studio and Study Guides.
  - **Cloud Console** (`http://<session-id>.console.localhost:8080`): Cloudscape-based Console home, service search, region selector, account / Switch Role switcher, and embedded CloudShell (`xterm.js`).
- **One authoritative state & policy path:** Console UI, AWS CLI, Terraform/OpenTofu, AWS SDKs, and workloads running inside EC2, Lambda, ECS, and EKS all send API calls through a single Go AWS API Gateway so every mutation and permission check converges on the same state.
- **High-fidelity layered execution:**
  - Native `aws/aws-emulator` services with real in-process data planes (S3, DynamoDB, RDS Postgres/MySQL TCP, ElastiCache Redis TCP, SQS, SNS, EventBridge, Step Functions, Kinesis, API Gateway v1/v2, Cognito, CloudFront, KMS, Secrets Manager, SSM, CloudWatch/Logs, CloudTrail).
  - Custom Docker/Linux Data Plane Reconciler for **VPC, VPC Endpoints (Gateway & Interface), EC2, EBS, ELBv2 (ALB/NLB), Lambda (multi-language via official AWS Lambda RIE), ECS/ECR, and EKS (`kind`)**.
  - Custom Governance & Identity Gateway for **full IAM policy evaluation, STS cross-account `AssumeRole`, Organizations (OUs, Accounts, SCPs), and Control Tower (Landing Zone, Account Factory, Preventive/Detective Guardrails)**.
- **Realistic networking & connectivity:**
  - Isolated private subnets **block** access to AWS APIs unless routed through NAT/IGW or an explicit **VPC Endpoint** (matching real AWS exam failure modes).
  - Outbound `0.0.0.0/0 → IGW/NAT` connects to the **real internet** (with an optional air-gapped session toggle for offline study), and inbound Public IP / EIP / ALB / NLB traffic is reachable directly from the **user's host** through the IGW path.
- **Arena-ready from Day 1, content later:** Session lifecycle, ephemeral console URLs, clean reset, typed `ScenarioEnvelope`, deterministic `CheckRunner`, and a machine-readable **Capability Registry** ship in Milestone 1 so every service milestone stays testable — while full scenario authoring, AI Scenario Studio, and Study Guides happen only after core services are complete.

### Non-Goals
- Multi-tenant hosted SaaS, user accounts, billing, or public internet exposure of the control plane.
- BGP, Direct Connect, IPsec VPN, Transit Gateway multicast, or hardware PrivateLink emulation.
- Kernel-level NVMe block devices (EBS is simulated with Docker volumes, mount points, snapshots, and KMS encryption metadata).
- Using CloudFormation as the scenario setup engine (as documented in our `v1.0.888` emulator research, CloudFormation has high cross-service and wire-test failure rates in `aws/aws-emulator`).
- Using an LLM to impersonate AWS APIs at runtime (too slow, non-deterministic, costly).
- Per-pod VPC-CNI IPs and per-pod Security Groups inside EKS (`kind`) in Milestone 4 (node-level VPC/SG enforcement only; pod-level is an optional future enhancement).

### Anti-Goals (Failure even if it technically runs)
- **Sluggish N+1 Console UI** with noticeable loading spinners on list/detail pages.
- **Unverified / `501` Console buttons** that break user trust when clicked (Console actions must be backed by verified operations in the Capability Registry).
- **Cosmetic-only IAM or VPC:** "Allow everything" mocks, side-channel AWS API shortcuts from isolated private subnets, or flat Docker bridge networks that fail to enforce Security Groups, stateless NACLs, Route Tables, NAT vs. IGW separation, or IAM explicit denies.
- **Trademark infringement:** copying AWS logos, official icons, or Amazon trade dress.
- **Forking `aws/aws-emulator` in Rust:** incurring ~100 GB `target/` disk builds and permanent merge debt against AWS's automated upstream releases.

---

## 3. Constraints & Security

- **Local-only control-plane binding:** All HTTP/HTTPS/WebSocket control-plane listeners (`8080`, `4566`, optional `4567`) and host ingress listeners bind strictly to `127.0.0.1` (`localhost` / `*.console.localhost` / `*.ingress.localhost`). Modern browsers resolve `*.localhost` to loopback automatically without editing `/etc/hosts`.
- **Real internet egress risk note:** Because `0.0.0.0/0 → IGW/NAT` connects to the real internet by default (user decision), untrusted community or AI-generated scenario scripts should be reviewed/sandboxed by the Arena's closed Action DSL (no arbitrary host shell execution). An optional air-gapped session toggle detaches `vpc-router`'s external bridge for offline or untrusted testing.
- **Cross-platform host support:**
  - macOS (Apple Silicon & Intel) via Docker Desktop, OrbStack, or Colima.
  - Linux via native Docker Engine.
  - Windows via WSL2 + Docker.
- **Hardware target:** 16 GB RAM recommended (8 GB minimum for non-EKS milestones).
- **Single active session per host:** One active Arena/Sandbox session runs at a time to stay within local RAM budgets; multiple AWS Accounts run concurrently *within* that single session when needed for Organizations/Control Tower.
- **Container hardening:**
  - `aws/aws-emulator` containers run with `--cap-drop ALL --security-opt no-new-privileges --read-only` (with tmpfs for writable scratch/CA output as required) and `-e EMULATOR_TELEMETRY=off`.
  - EC2 instance containers run **unprivileged** (no `CAP_NET_ADMIN`, no `CAP_SYS_ADMIN`, no Docker socket) with strict per-instance-type `--cpus`, `--memory`, and `--pids-limit` resource caps. Security Groups are enforced strictly from outside the EC2 container's privileges.
  - Only the per-VPC `vpc-router` container and the short-lived `netns` firewall configurator hold `CAP_NET_ADMIN` (never exposed to user shells).
- **Language & License:** 100% English for UI, scenarios, CLI output, and documentation (matching AWS certification language and international OSS reach). MIT license for AWS Arena code, preserving Apache 2.0 (Cloudscape) and CC0-1.0 (`aws/aws-emulator`) notices.
- **Prior Research Baseline:** `aws/aws-emulator` `v1.0.888` findings (2026-11-30):
  - 449 Smithy service crates; 359 evaluated (42,091 pass / 11,654 fail / 71 skipped). Unimplemented operations return HTTP `501 NotImplemented`.
  - State is 100% in-memory; clean reset requires restarting/recreating the emulator container.
  - Single logical account (`000000000000`) and single logical region per emulator process.
  - Signed requests are never denied by IAM inside the emulator.
  - `organizations` is scaffolded (0 evaluated tests); `cloudformation` has 1,132 pass / 1,186 fail cross-service.
  - No built-in container/VM runtime (`lambda` runs Python/Node in-process; `eks` serves K8s API only with no pods).

---

## 4. Approaches Considered & Decision

| Approach | Summary | Trade-offs | Decision |
| :--- | :--- | :--- | :--- |
| **A. Go Control Plane + Managed `aws/aws-emulator` Sidecar(s) + React/TS/Cloudscape** | Single Go binary (running in a managed `aws-arena-core` container) acting as AWS API Gateway, IAM/STS/Orgs/Control Tower/EC2/VPC engine, Console BFF, Data Plane Reconciler, and Arena Engine. Manages unmodified official `aws/aws-emulator` containers (1 per Account). | **Pros:** Sub-ms proxy latency, `errgroup` parallel BFF aggregation, native Go ecosystem for Docker SDK (`moby`), `kind`, Kubernetes, and `aws-sdk-go-v2`, fast builds, zero Rust fork debt, trivial upstream `aws-emulator` upgrades.<br>**Cons:** Observes emulator-owned services through Gateway interception and local SDK calls rather than direct in-process memory access. | **PICKED** |
| **B. Rust Control Plane (Sidecar, no fork)** | Same sidecar architecture written in Rust (`axum` + `bollard` + `aws-sdk-rust`). | **Pros:** Marginally lower idle RAM (negligible relative to EC2/EKS/Lambda containers).<br>**Cons:** Slower iteration across 20+ services, less mature Docker/`kind` ergonomics, higher contributor barrier. | Rejected |
| **C. Direct Fork / Embedding of `aws/aws-emulator` (Rust)** | Embed IAM, Organizations, Reconciler, and Arena directly inside `InMemoryEngine`. | **Pros:** Direct in-memory state access.<br>**Cons:** ~100 GB disk footprint for `target/`, heavy compiles across 400+ crates, constant merge conflicts with AWS automated releases, impractical for OSS contributors. | Rejected |

**Why Go wins for UI speed:** In a dense Cloudscape Console, perceived latency comes from N+1 sequential API calls and slow orchestration, not microseconds of language overhead. Go's `errgroup` fan-out in the BFF + in-memory IAM/policy cache + warm Docker pools keep Console views near-instant.

---

## 5. System Architecture

### 5.1 High-Level Flow & Control-Plane Runtime Location

The Go control plane runs inside a managed Docker container (**`aws-arena-core`**, Agent call) with `/var/run/docker.sock` mounted, a host-mounted `./data` volume for SQLite, and control-plane ports published strictly on `127.0.0.1` (`8080`, `4566`, optional `4567`). A thin host launcher script / CLI (`setup.sh` / `aws-arena`) starts and manages `aws-arena-core`. Running inside Docker gives the control plane direct Linux networking access to `--internal` VPC routers, IMDSv2 (`169.254.169.254`), and `netns` Security Group enforcement uniformly across macOS (Docker Desktop, OrbStack, Colima), WSL2, and Linux without cross-VM hacks.

```mermaid
flowchart TB
    U["Browser"] --> A["Arena Portal\nhttp://localhost:8080"]
    U --> C["Cloud Console (Cloudscape)\nhttp://<session>.console.localhost:8080"]
    U --> ING["Host Ingress (IGW path)\nhttp://<ip-or-alb>.ingress.localhost:8080"]
    CLI["AWS CLI / Terraform / SDKs"] --> GW["Go AWS API Gateway\nhttp://127.0.0.1:4566 (TLS opt :4567)"]

    A -->|"/api/arena/* (REST + SSE)"| CORE
    C -->|"/api/console/* (BFF errgroup)\n/ws/terminal/* (xterm.js)"| CORE
    GW --> CORE
    ING -->|"via VPC IGW / NACL / SG"| DP

    subgraph CORE["aws-arena-core Container (Go Control Plane)"]
        AUTH["SigV4 Parser & STS\n(AssumeRole, creds)"]
        IAM["IAM + SCP + Guardrail + VPCE\nPolicy Evaluator (< 1 ms)"]
        GOV["Go-Authoritative Services\nIAM · STS · Orgs · Control Tower ·\nEC2/VPC/EBS/VPCE/ELBv2 · Lambda"]
        BFF["Console BFF\n(parallel errgroup + Capability Guard)"]
        ARENA["Arena Engine\n(SessionManager, CheckRunner, SQLite, AI Studio)"]
        REC["Data Plane Reconciler\n(write-through + drift loop)"]
    end

    CORE --> EMU["Managed aws/aws-emulator Containers\n(1 per Account, optional per Account+Region)"]
    REC --> DP["Docker / Linux Data Plane\nVPC Routers (IGW/NAT/VPCE) · netns SG ·\nEC2 · EBS · Lambda RIE · ECS/ECR · EKS (kind)"]
    DP -->|"AWS API calls routed strictly\nvia IGW/NAT or VPC Endpoint"| GW
    DP -->|"Real egress (optional air-gap toggle)"| NET["Real Internet"]
```

### 5.2 Monorepo Layout

```text
aws-arena/
├── apps/
│   ├── arena-web/       # Arena Portal (React + TS + Vite) — catalog, briefing, hints, Check, Studio
│   └── console-web/     # Cloud Console (React + TS + Vite + @cloudscape-design/components)
├── backend/             # Single Go binary (Gateway, IAM/STS/Orgs/CT/EC2/VPC, BFF, Reconciler, Arena, CLI)
├── runtime/             # Dockerfiles & helper scripts (aws-emulator, vpc-router, ec2-al2023, ec2-ubuntu, lambda-rie wrappers)
├── registry/            # capabilities.yaml (machine-readable service/operation/data-plane catalog)
├── scenarios/           # Declarative ScenarioEnvelope packs (smoke-test in M1; full bank in M5)
├── docs/                # Specs, architecture docs, contributor guides
└── setup.sh             # Cross-platform bootstrap (macOS Docker/OrbStack/Colima, Linux, WSL2)
```

### 5.3 Endpoints, Ports & Session Identity
- **`http://localhost:8080`** — Arena Portal SPA + `/api/arena/*` (session lifecycle, scenario catalog, check execution, SSE boot logs).
- **`http://<session-id>.console.localhost:8080`** — Cloud Console SPA + `/api/console/*` (Go BFF returning aggregated Cloudscape table/detail payloads) + `/ws/terminal/*` (`xterm.js` WebSocket for CloudShell, EC2 Instance Connect, and SSM Session Manager). Requests verify that `<session-id>` matches the active session; stale URLs display a clean "Session expired / Return to Arena" screen.
- **`http://<public-ip-or-alb>.ingress.localhost:8080`** *(plus optional mapped `127.0.0.1` port displayed in the Console resource panel)* — Host-accessible inbound path for EC2 Public IPs / EIPs and ALB/NLB listeners. Traffic enters the target VPC **strictly through the `vpc-router` IGW path** so Route Tables, stateless NACLs, and stateful Security Groups are enforced on host-originated requests too.
- **`http://127.0.0.1:4566`** — Default `AWS_ENDPOINT_URL` for host AWS CLI, Terraform/OpenTofu, and SDKs. Terminates plain HTTP locally to avoid self-signed CA friction while the Gateway talks HTTPS + `ca.pem` internally to each `aws-emulator` container.
- **`https://127.0.0.1:4567`** *(optional)* — TLS endpoint using a locally generated CA for clients that enforce HTTPS.
- **Starting Console Identity & Switch Role (Agent call):** Console launches under an explicit scenario-configured principal (default: sandbox Admin role in single-account sessions; Management Admin role in multi-account sessions; `root` only when explicitly declared by a scenario). Console **Switch Role** executes **real `sts:AssumeRole`**, enforcing Trust Policies, `ExternalId`, Session Policies, and temporary credential expiry with a clean re-auth UX.

### 5.4 State Ownership Split (Go vs. `aws/aws-emulator`) *(Agent call)*

To avoid policy split-brain, fragile response patching, and `501` gaps, ownership is explicitly partitioned:

| Domain / Service | System of Record | Notes |
| :--- | :--- | :--- |
| **IAM** (users, groups, roles, managed/inline policies, instance profiles, boundaries, `SimulatePrincipalPolicy`) | **Go-authoritative** | Stored in SQLite + synchronous in-memory policy cache; eliminates emulator `501`s and split-brain. |
| **STS** (`AssumeRole`, `GetCallerIdentity`, `GetSessionToken`, `DecodeAuthorizationMessage`) | **Go-authoritative** | Powers Console Switch Role, EC2 Instance Profiles, and Lambda Execution Roles. |
| **Organizations & Control Tower** (OUs, Accounts, SCPs, Landing Zone, Account Factory, Guardrails) | **Go-authoritative** | `organizations` has 0 tests in `aws-emulator v1.0.888`; Account Factory spawns real member emulator containers. |
| **Resource-based Policy Overlay** (S3 bucket policy, KMS key policy, SQS/SNS policy, Lambda policy, VPC Endpoint policy) | **Go-authoritative overlay** | Stored in Go keyed by ARN, enforced authoritatively in Gateway, mirrored to `aws-emulator` where supported. |
| **EC2, VPC, EBS, VPC Endpoints & ELBv2 Control Plane** | **Go-authoritative** | Eliminates synthetic emulator IPs, premature `running` states, missing KMS/EBS metadata, and fake ALB health checks. |
| **Lambda (M3)** (function registry, code packages, `VpcConfig`, event-source mappings, invocations) | **Go-authoritative** | Disables emulator-side auto-invocation so SQS/SNS/S3/DynamoDB/EventBridge triggers route deterministically through Go to the RIE container pool. |
| **All other native services** (S3 objects, DynamoDB, SQS, SNS, EventBridge, Step Functions, Kinesis, API Gateway v1/v2, Cognito, CloudFront, KMS crypto, RDS TCP, ElastiCache TCP, Secrets Manager, SSM, CloudWatch/Logs, CloudTrail) | **`aws/aws-emulator`-authoritative** | Guarded by Go IAM/SCP/KMS/VPCE Gateway checks before forwarding; Account-ID normalization applied where needed. |

### 5.5 Multi-Account, Account-ID Normalization & Region Policy
- Each active session has a unique `<session-id>` and stamps every created Docker container, network, and volume with label `aws-arena.session=<session-id>`.
- **Emulator topology:**
  - Single-account scenarios (default in Milestone 1) spawn **1 `aws/aws-emulator` container** (e.g., `111111111111`).
  - Multi-account scenarios (Milestone 2+) spawn **1 `aws/aws-emulator` container per AWS Account** (e.g., Management `111111111111`, Security `222222222222`, Log Archive `333333333333`, Workload `444444444444`), lazily or upfront per scenario manifest (~1s boot each).
- **Account-ID normalization (Agent call):** For `aws-emulator`-authoritative services, the Gateway uses native account configuration if supported by the pinned `aws-emulator` build; otherwise, a normalization middleware bidirectionally rewrites `000000000000` ↔ virtual account IDs (`111111111111`, `222222222222`, …) across the active protocols. Because IAM, STS, Organizations, Control Tower, EC2/VPC/EBS/ELBv2, and Lambda are Go-authoritative, this middleware's surface stays tightly bounded.
- **Undeclared-region policy (Agent call):** Single-region sessions spawn 1 container per account and **reject** calls targeting undeclared regions with an explicit error; the Console region selector is locked to the session's declared region(s) to prevent silent cross-region leaks and runaway RAM usage. Multi-region scenarios explicitly declare their active regions and spawn 1 container per `(account, region)` pair.
- **Credential rewrite:** Each `aws-emulator` generates ephemeral `emulator_credentials`. The Go Gateway maps each external caller `AccessKeyId` (session user, assumed role, or EC2 instance profile) to `{SessionID, AccountID, PrincipalARN, SessionPolicy, Expiry}`, re-signs accepted requests with the target account's emulator credentials, and forwards them internally.
- **Clean reset / teardown:** Stopping or switching sessions removes every Docker resource matching `aws-arena.session=<session-id>` and resets session state atomically — guaranteeing zero leaked VPCs, routes, IAM policies, or volumes.

### 5.6 Layer 3 — Go Governance & Identity Gateway
Every AWS API call entering `:4566` / `:4567` (or from Console BFF / Arena Engine / workload VPC path) runs through:
1. **Protocol parser:** Classifies AWS wire protocol (Query/XML for EC2/IAM/STS, JSON 1.0/1.1 for DynamoDB/KMS/SQS/Organizations, REST-JSON for Lambda/APIGW/EKS/Control Tower, REST-XML for S3/CloudFront), extracting `service`, `action`, target `resource ARNs`, and request context keys (source IP, source VPC, source VPCE, region, encryption flag, tags).
2. **SigV4 / Identity resolver:** Verifies the request signature (or internal BFF session token) and resolves `{AccountID, PrincipalARN, SessionPolicy, SourceIdentity}`.
3. **Deterministic IAM Policy Evaluation** (official AWS evaluation order, cached in memory and invalidated synchronously on IAM/SCP/policy mutations):
   1. Explicit `Deny` across all applicable policies
   2. Organizations **SCPs** (member accounts only; never blocks Management account)
   3. **VPC Endpoint Policy** (when traffic arrives via a Gateway or Interface VPC Endpoint)
   4. Resource-based policies (S3 bucket policy, KMS key policy, SQS/SNS policy, Lambda policy, IAM role trust policy)
   5. IAM **Permissions Boundary**
   6. **Session Policy** (from `sts:AssumeRole`)
   7. Identity-based policies (user/group/role inline + managed)
   8. Implicit `Deny`
   - Returns protocol-authentic `403` errors (`AccessDenied`, `UnauthorizedOperation`, `AccessDeniedException`, etc.).
4. **Authoritative Go Services:** IAM, STS, Organizations (M2), Control Tower (M2 — Landing Zone, Account Factory, Preventive Guardrails as real SCPs, Detective Guardrails as continuous Config-style evaluators), EC2/VPC/EBS/VPCE/ELBv2 control plane, Lambda registry/invocation router (M3).
5. **KMS Enforcement:** Gateway enforces KMS Key Policies + IAM permissions (`kms:Encrypt`, `kms:Decrypt`, `kms:GenerateDataKey`, `kms:CreateGrant`) and delegates actual cryptographic operations to `aws-emulator` KMS.
6. **Audit trail hook:** Emits CloudTrail-compatible management events on every accepted/denied API call for CloudTrail inspection and Detective Guardrail evaluation.

### 5.7 Layer 2 — Docker / Linux Data Plane Reconciler
The Reconciler watches mutating Gateway operations (write-through event queue) plus runs a lightweight periodic drift-check loop so CLI, Terraform, Console, and Arena setup calls all materialize real runtime infrastructure.

- **VPC Networking:**
  - Each Subnet maps to an `--internal` Docker network with the exact subnet CIDR (IPAM-allocated non-overlapping locally; warns clearly on host CIDR collision).
  - Each VPC spawns one lightweight Alpine **`vpc-router-<vpc-id>`** container (`CAP_NET_ADMIN`, `iproute2`, `nftables`, `dnsmasq`, ~15 MB RAM) attached to all subnet networks of that VPC.
  - **Route Tables:** Per-subnet Linux policy routing (`ip rule` + routing tables) implementing:
    - `local` CIDR routing across subnets in the same VPC.
    - `0.0.0.0/0 → IGW` (forwards real internet egress and host-originated ingress **only** for ENIs with an assigned Public IP / Elastic IP).
    - `0.0.0.0/0 → NAT Gateway` (outbound `MASQUERADE` to the real internet only; no unsolicited inbound).
    - **VPC Peering** (non-transitive routing between two `vpc-router` containers linked over a dedicated peering network).
  - **NACLs (stateless):** Numbered allow/deny rules evaluated in ascending order per subnet boundary (`nftables`), explicitly preserving stateless behavior (including the classic AWS exam failure mode where missing ephemeral return ports `1024-65535` blocks traffic).
  - **DNS (`.2`):** `dnsmasq` on the VPC resolver address answering internal EC2 hostnames (`ip-10-0-1-12.ec2.internal`), Route 53 Private Hosted Zones, PrivateLink endpoint private DNS, and upstream real internet DNS forwarding (disabled in optional air-gapped mode).
  - **Real Internet Egress & Host-Accessible Inbound:** `vpc-router`'s IGW interface attaches to an external Docker bridge for real outbound egress (optional air-gapped session toggle detaches it). Host-originated requests to `http://<ip-or-alb>.ingress.localhost:8080` (or mapped local port) enter through `vpc-router`'s IGW path so Route Tables, NACLs, and SGs apply identically to host and external traffic.
- **Private-Subnet AWS API Reachability & VPC Endpoints:**
  - **No side-channel bypass:** Workloads inside isolated private subnets (no IGW, no NAT Gateway, no VPC Endpoint) **cannot** reach `AWS_ENDPOINT_URL`. All workload AWS API traffic routes through `vpc-router` subject to Route Tables, NACLs, Security Groups, and VPC Endpoint Policies.
  - **Gateway VPC Endpoints:** `s3` (Milestone 1) and `dynamodb` (Milestone 3), materialized as prefix-list / route-table entries on `vpc-router` directing service traffic to the Go Gateway with `sourceVpce` context attached.
  - **Interface VPC Endpoints (PrivateLink-style ENI + private DNS):** `kms` and `sts` (Milestone 1); `ssm`, `ssmmessages`, `ec2messages`, `secretsmanager`, `logs`, `monitoring`, `sqs`, `sns`, `kinesis-streams`, `ecr.api`, and `ecr.dkr` (Milestones 3–4). Each Interface Endpoint provisions a local ENI IP in the target subnet(s) protected by its own Security Group and forwards authorized calls to the Go Gateway with `sourceVpce` context attached.
- **Security Groups (stateful, including intra-subnet & SG-to-SG):**
  - Enforced from **outside** unprivileged EC2/ECS/Lambda containers by a privileged short-lived/helper `netns` configurator writing stateful `nftables` (`ct state established,related accept`) INPUT/OUTPUT chains and dynamic `nft sets` (updated whenever group membership changes so SG-to-SG rules work dynamically) inside each workload container's network namespace.
- **EC2 + EBS + IMDSv2:**
  - Unprivileged Amazon Linux 2023 and Ubuntu containers (`--cap-drop ALL`, no `CAP_SYS_ADMIN`) with per-instance-type resource caps (`--cpus`, `--memory`, `--pids-limit`).
  - **Lightweight init & `systemctl` shim (Agent call):** Avoids fragile privileged `systemd`/cgroup v2 requirements across macOS/WSL2 while handling standard service start/stop/enable/status workflows in User Data and labs.
  - **User Data:** Executed on first boot with output captured to `/var/log/cloud-init-output.log`.
  - **Browser terminal (`xterm.js`):** Supports EC2 Instance Connect (public/reachable path) and SSM Session Manager over `/ws/terminal/*` via Docker exec (SSM gated on real Instance Role permissions **and** real connectivity to `ssm`/`ssmmessages`/`ec2messages` via NAT/IGW or Interface VPC Endpoints).
  - **Real IMDSv2 (`169.254.169.254`):** Routed to a lightweight Gateway listener providing session token creation (`PUT /latest/api/token`), instance metadata, and live temporary STS credentials matching the attached Instance Profile.
  - **EBS:** Simulated with labeled Docker volumes mounted into the container at device-equivalent paths (`/dev/xvdf` / `/mnt/xvdf` mapping), attach/detach state, snapshots, and KMS key encryption metadata validated through the IAM/KMS Gateway.
- **ELBv2 (ALB / NLB, Milestone 3):** Real HTTP/HTTPS/TCP forwarding proxy inside the VPC routing to target group EC2/ECS IPs with active health checks, path/host listener rules, and host-accessible ingress through the IGW path.
- **RDS & ElastiCache Raw TCP Proxy (Milestone 3, Agent call):** Emulator Postgres/MySQL (RDS) and Redis/Valkey (ElastiCache) TCP listeners are proxied through ENI-scoped TCP forwarders inside the target VPC subnet so Security Groups, NACLs, and private-subnet isolation are genuinely enforced for DB/cache workloads. An optional explicit host-port forward toggle in the Console allows inspecting DBs from local GUI clients.
- **Lambda Multi-Language (Milestone 3):**
  - Intercepts `lambda:Invoke` and event-source triggers (SQS/SNS/S3/DynamoDB/EventBridge — emulator-side auto-invocation disabled) in Go and executes official **AWS Lambda RIE** containers for `Python`, `Node.js`, `Go`, `Rust`, `Java`, `.NET`, and OCI container images.
  - Warm container pool per `(function, version)` with idle eviction to keep repeated invocations fast.
  - When `VpcConfig` is configured, attaches the Lambda RIE container to the target VPC subnet + SG network namespace (subject to the same NAT / VPCE rules as EC2) and injects `AWS_ENDPOINT_URL` + temporary STS Execution Role credentials.
- **ECS + ECR (Milestone 4):** Runs real task containers attached to VPC subnets + SGs (`awsvpc`-style network mode), pulls images from the local registry endpoint (requiring NAT/IGW or `ecr.api`/`ecr.dkr`/S3 VPC Endpoints for private subnets), and streams container stdout/stderr into CloudWatch Logs.
- **EKS (Milestone 4, Agent call):** Reuses the `kind` pattern from `cka-arena` to spin up real local Kubernetes clusters with **node-level** VPC subnet/SG attachment for worker node containers. Wires `eks:DescribeCluster` and `aws eks update-kubeconfig` to the `kind` API server and enforces IAM Access Entries / `aws-auth` RBAC mapping through the Go Gateway. (Per-pod VPC-CNI IPs and per-pod SGs are out of scope for M4.)

### 5.8 Layer 1 — Capability Registry & Emulator Compatibility
- **`registry/capabilities.yaml`** is the single machine-readable source of truth describing, per service and operation:
  - Support tier (`emulator-native-dataplane`, `emulator-controlplane`, `go-authoritative`, `docker-dataplane`, `unsupported`).
  - Verified operation names and key request/response fields.
  - Available Arena `CheckRunner` primitives.
- **Console UI guard:** `console-web` reads the compiled registry from `/api/console/capabilities` and disables/hides unverified operations rather than exposing broken `501` buttons.
- **Compatibility checker:** `aws-arena doctor --verify-emulator` runs smoke assertions against an installed `aws/aws-emulator` image version so upstream bumps never silently regress services.

### 5.9 Arena Engine, Persistence & AI Scenario Studio
- **Built in Milestone 1 (Hooks only + 2–3 smoke-test scenarios):**
  - `SessionManager`: boots/resets single active session, generates `<session-id>`, wires Console URL, ingress URL, and CLI env export snippet.
  - `ScenarioEnvelope` (YAML/JSON):
    - `accounts`: account topology, regions, OUs, initial SCPs/guardrails, optional air-gapped flag, starting Console principal.
    - `setup_steps` and `solution_steps`: closed typed Action DSL (`aws.call` with `{{var}}` output bindings, `ec2.exec`, `k8s.apply`) — zero arbitrary shell execution on the user's host.
    - `checks`: closed deterministic catalog (`aws_resource_assert`, `iam_simulate_call`, `vpc_probe` sending real HTTP/TCP/ICMP packets between subnets/containers/host-ingress, `ec2_exec_assert`, `lambda_invoke_assert`, `kms_crypto_assert`, `dns_resolve_assert`, `k8s_assert`).
    - `hints`, `briefing`, `difficulty`, `domain`, `tags`.
  - `SQLite` (`data/aws_arena.db`, WAL mode): session history, check results, capability cache, and (M5/M6) scenario bank + study progress.
- **Built in Milestone 5 (Content & AI Studio):**
  - Curated multi-service certification scenario bank (SAA, SOA, DVA, SAP, Security, Networking).
  - Optional **Terraform / OpenTofu setup driver** alongside the core Action DSL (for IaC dogfooding and complex baseline setups), plus full Terraform AWS provider compatibility test suite.
  - **BYOK AI Scenario Studio** (adapted from `cka-arena`'s v4 pipeline): Architect → Builder (prompt-constrained strictly to `registry/capabilities.yaml` operations) → Deterministic Schema/DAG Gates → Reviewer → **Live Ephemeral Prove-Out** (spins up a fresh disposable session, runs `setup_steps` and proves ≥ 1 check **fails**, runs `solution_steps` and proves 100% of checks **pass**, then tears down the session before publishing).

---

## 6. Delivery Milestones (Services First → Arena Second → Study Guides Last)

1. **Milestone 1 — Foundation, Security & Core Infra**
   - Monorepo setup (`arena-web`, `console-web`, `backend`, `runtime`, `registry`).
   - Containerized Go control plane (`aws-arena-core`) + AWS API Gateway + 1 managed `aws/aws-emulator` container + Account-ID/region middleware + Capability Registry (`capabilities.yaml`).
   - Go-authoritative **IAM Policy Engine** (incl. VPCE policy evaluation) + Go **STS** (`AssumeRole`, `GetCallerIdentity`, `GetSessionToken`).
   - Go-authoritative **VPC / VPCE / EC2 / EBS Reconciler** (Subnets, Route Tables, IGW with real egress + host ingress, NAT, stateful SGs incl. SG-to-SG, stateless NACLs, VPC Peering, `.2` DNS, Gateway VPCE `s3`, Interface VPCEs `kms` & `sts`, EC2 containers + `systemctl` shim + User Data + `xterm.js` + IMDSv2 + EBS volumes/snapshots/KMS metadata).
   - **S3** & **KMS** (with real Key Policy + IAM enforcement).
   - Cloudscape Console screens for IAM, VPC/VPCE, EC2, EBS, S3, KMS + CloudShell + Switch Role.
   - Arena Hooks (`SessionManager`, `*.console.localhost` URL, `CheckRunner`, SQLite) + 2–3 end-to-end smoke-test scenarios (e.g., broken NACL/SG/Route Table, private subnet missing S3/KMS VPCE, IAM explicit deny).
   - **Acceptance bar (Agent call):** AWS CLI, Cloudscape Console, and AWS SDKs (`aws-sdk-go-v2`, `boto3`). Full Terraform provider compatibility suite is deferred to Milestone 5.
2. **Milestone 2 — Multi-Account & Governance**
   - Multi-account orchestrator (`1 aws-emulator` per Account).
   - Go-authoritative **Organizations** (OUs, Accounts, SCPs enforced in Gateway).
   - Go-authoritative **Control Tower** (Landing Zone, Account Factory, Preventive/Detective Guardrails).
   - Console **Switch Role** (real `sts:AssumeRole`) & Account switcher + Organizations/Control Tower screens.
3. **Milestone 3 — Serverless, Edge, Streaming & Managed Data**
   - **Lambda multi-language** (Go-authoritative registry/triggers, official RIE containers, warm pooling, VPC attachment, Execution Role creds).
   - **API Gateway v1/v2**, **Cognito**, **Kinesis**, **CloudFront**.
   - **DynamoDB** (+ Gateway VPCE), **SQS**, **SNS**, **EventBridge**, **Step Functions**, **RDS (Postgres/MySQL)** & **ElastiCache (Redis)** (with VPC TCP proxy + optional host port toggle), **Secrets Manager**, **SSM** (+ `ssm`/`ssmmessages`/`ec2messages` Interface VPCEs & gated SSM Session Manager), **CloudWatch / Logs**, **CloudTrail**, **ELBv2 (ALB/NLB real routing + host ingress)**.
   - Corresponding Cloudscape Console screens + Capability Registry updates + smoke-test scenarios.
4. **Milestone 4 — Containers & Kubernetes**
   - **ECS / ECR** running real task containers in VPC subnets/SGs (+ `ecr.api`/`ecr.dkr` Interface VPCEs) with CloudWatch Logs forwarding.
   - **EKS** powered by `kind` with node-level VPC subnet/SG attachment + `update-kubeconfig` + IAM Access Entries / `aws-auth`.
   - Cloudscape Console screens + smoke-test scenarios.
5. **Milestone 5 — Full Arena & AI Scenario Studio**
   - Curated multi-service scenario bank covering SAA, SOA, DVA, SAP, Security, and Networking.
   - BYOK **AI Scenario Studio** with Capability Registry grounding + Live Ephemeral Prove-Out.
   - Optional Terraform/OpenTofu setup driver + Terraform AWS provider compatibility test suite.
   - Cross-platform `setup.sh` polish, security audit, and English OSS launch documentation.
6. **Milestone 6 — Study Guides & Pedagogy**
   - Study Codex, FSRS spaced repetition, Weakness Drills, Go/No-Go Readiness report, and Speed Coach (modeled after `cka-arena`'s pedagogy layer).

---

## 7. Design Calls (Agent Calls — review/override as needed)

- **State ownership split (Section 5.4):** Go is authoritative for IAM, STS, Organizations, Control Tower, Resource-based Policy overlay, EC2/VPC/EBS/VPCE/ELBv2 control planes, and Lambda (M3); `aws/aws-emulator` is authoritative for S3 objects, DynamoDB, RDS, ElastiCache, messaging, streaming, API Gateway, Cognito, CloudFront, KMS crypto, SSM/Secrets, and observability.
- **Containerized Go control plane (`aws-arena-core`):** Runs inside Docker with `/var/run/docker.sock` and `127.0.0.1`-only published ports so macOS/WSL2/Linux share identical Linux networking to `--internal` VPC routers, IMDSv2, and `netns` firewalls.
- **HTTP `:4566` default + optional HTTPS `:4567`:** Avoids self-signed TLS setup pain for host CLI/SDK users while keeping internal traffic to `aws-emulator` over HTTPS + `ca.pem`.
- **Account-ID normalization & undeclared-region policy:** Rewrites `000000000000` ↔ virtual account IDs for emulator-owned services (if upstream lacks a native account flag); rejects undeclared regions in single-region sessions and locks the Console region dropdown to prevent silent cross-region leaks and runaway RAM usage.
- **EC2 `systemctl` compatibility shim:** Unprivileged EC2 containers use a lightweight init + `systemctl` shim instead of privileged `systemd` for reliable cross-platform cgroup v2 execution.
- **RDS / ElastiCache VPC TCP proxy (M3):** Proxies raw TCP emulator endpoints through ENI-scoped forwarders in the target subnet so SGs/NACLs apply, with an optional Console host-port forward toggle.
- **Milestone 1 Terraform bar:** M1 targets AWS CLI, Console, and SDKs; full Terraform/OpenTofu provider compatibility hardening moves to M5 alongside the Terraform setup driver.
- **Console starting identity & real `AssumeRole`:** Launches as an explicit scenario-configured principal (default Admin role, not implicit root) and executes real `sts:AssumeRole` on Switch Role.
- **EKS node-level VPC/SG (M4):** Attaches `kind` worker node containers to VPC subnets/SGs; pod-level VPC-CNI IPs/SGs are deferred as an optional post-M4 enhancement.
- **Warm Lambda RIE container pool:** Avoids repeated cold starts while capping RAM with idle eviction.
- **EBS via Docker volumes + metadata layer:** Simulates mount, detach, snapshot, and KMS metadata without privileged block device access on macOS/WSL2.
- **`*.console.localhost` / `*.ingress.localhost` routing:** Zero `/etc/hosts` edits required on modern browsers while giving each scenario realistic console and ingress URLs.
- **Single active session per host:** Keeps RAM predictable on 16 GB machines; multiple AWS Accounts run concurrently within that one session.
- **GitHub visibility:** Keep `Fabi0x01/aws-arena` `private` until Milestone 5 launch readiness.

---

## 8. What's Left to the Builder

The implementing engineer may freely decide these details without changing the design:
- Go HTTP router/framework, SQLite driver, Docker client wrapper version, and internal Go package layout.
- Frontend state management, data-fetching/caching library, Vite config, and exact Cloudscape table/split-panel layout details.
- Docker IPAM subnet allocation scheme and collision-handling UX.
- Internal message format between Gateway write-through hooks and the Data Plane Reconciler queue.
- Exact base image tags for `ec2-al2023`, `ec2-ubuntu`, `vpc-router`, and `lambda-rie` wrappers (subject to multi-arch `amd64`/`arm64` support).
- Unit, integration, and end-to-end test harness tooling.
