# AWS Arena

Independent, local-first, open-source cloud simulation platform, Cloudscape Web Console, and hands-on certification/troubleshooting Arena powered by [`aws/aws-emulator`](https://github.com/aws/aws-emulator) and a Go control plane.

> **Independence & Trademark Disclaimer:** AWS Arena is an independent open-source study and local simulation tool. It is **not** affiliated with, sponsored by, or endorsed by Amazon Web Services, Inc. "AWS" and AWS service names are trademarks of Amazon.com, Inc. or its affiliates. The console UI legally uses the Apache 2.0-licensed [Cloudscape Design System](https://cloudscape.design/) with independent branding and no AWS logos or official brand assets.

## Quickstart

```bash
./setup.sh --check   # audit Docker & AWS CLI prerequisites
./setup.sh           # build images & start aws-arena-core on 127.0.0.1
```

- **Arena Portal:** `http://localhost:8080`
- **Cloud Console (per session):** `http://<session-id>.console.localhost:8080`
- **AWS API Gateway (`AWS_ENDPOINT_URL`):** `http://127.0.0.1:4566`
- **Host Ingress (IGW path):** `http://<public-ip-dashed>.ingress.localhost:8080`

## Milestone 1 Scope

- **Control plane (`aws-arena-core`):** Containerized Go binary managing hardened `aws/aws-emulator` sidecar container(s), SQLite WAL persistence, Capability Registry (`registry/capabilities.yaml`), single-active-session lock, SSE boot logs, and startup orphan sweep.
- **IAM & STS (Go-authoritative):** Official 8-step evaluation order (Explicit Deny, SCPs, VPCE Policy, Resource-based Policy overlay, Permissions Boundary, Session Policy, Identity Policy, Implicit Deny) + real `sts:AssumeRole` (trust policies, `ExternalId`, expiry) for Console Switch Role and EC2 Instance Profiles.
- **VPC, VPCE, EC2 & EBS (Go-authoritative + Docker/Linux Data Plane):**
  - `--internal` Docker subnet networks with host CIDR collision guard (`InvalidVpcRange`)
  - Per-VPC Alpine `vpc-router` with policy routing, stateless numbered `nftables` NACLs, `.2` `dnsmasq` private DNS, real internet egress (detachable via the optional air-gapped session toggle), and host-accessible ingress strictly via the IGW path
  - External `netns` stateful Security Groups (including dynamic SG-to-SG `nft sets`) enforced outside unprivileged EC2 containers (`--cap-drop ALL`)
  - Private subnets without IGW, NAT, or VPC Endpoint block AWS API traffic; Gateway (`s3`) and Interface (`kms`, `sts`) VPC Endpoints route authorized calls with `aws:SourceVpce` policy context
  - Unprivileged AL2023/Ubuntu EC2 containers with instance-type CPU/RAM/PID caps, lightweight init + `systemctl` compatibility shim, User Data, Docker-volume EBS mounts, real IMDSv2 (`169.254.169.254`), and `xterm.js` WebSocket terminals
- **S3 & KMS:** Native `aws/aws-emulator` data planes proxied through Go IAM/Resource-Policy enforcement with Account-ID normalization.
- **Arena Hooks & Smoke Tests:** `ScenarioEnvelope` Action DSL, deterministic `CheckRunner`, and 3 verified M1 scenarios in `scenarios/m1/`.

## Security Model

- All control-plane and ingress ports bind strictly to `127.0.0.1`. **Do not expose this platform to the internet or put a public reverse proxy in front of it.**
- `aws/aws-emulator` runs with `--cap-drop ALL --security-opt no-new-privileges --read-only` and `EMULATOR_TELEMETRY=off`.
- EC2 containers run unprivileged (`--cap-drop ALL`, no Docker socket). Only `vpc-router` and the short-lived `netns` SG helper hold `CAP_NET_ADMIN`.
- Outbound `0.0.0.0/0 → IGW/NAT` connects to the real internet by default; enable **Air-gapped mode** in the Arena Portal when testing offline or untrusted scenarios.

## Milestone 2 Scope

- **AWS Organizations (Go-authoritative):** Create organizations, OUs, member accounts, move accounts, and attach/detach multi-level Service Control Policies (SCPs) evaluated in the Gateway (Management Account always bypasses SCPs).
- **Control Tower (Go-authoritative):** Landing Zone bootstrap (`Security` OU w/ `Log Archive` & `Audit`, plus `Sandbox` OU), Account Factory, Preventive Guardrails (materialized as real SCPs), and Detective Guardrails (continuous compliance checks over governed accounts).
- **Lazy Multi-Account Emulators:** Each member account automatically spawns its own isolated hardened `aws/aws-emulator` container on first S3/KMS request.
- **Console Account Switcher:** Quick-assume member accounts (`OrganizationAccountAccessRole`), manual Switch Role (`sts:AssumeRole`), and one-click return to Management Admin.

## Milestone 3 Scope

- **Lambda (Go-authoritative + Docker RIE):** Multi-language warm container pool (`runtime/lambda-runtime`: Python 3.12, Node.js 22, `provided.al2023`/custom bootstrap + OCI image support), Execution Role temporary `ASIA` credentials, VPC attachment routed via `vpc-router` (no `aws-arena-mgmt` side-channel), SQS/Kinesis event-source polling, zip-slip/zip-bomb checks, and CloudWatch Logs sink (`/aws/lambda/<name>`).
- **ELBv2 & Managed Database TCP Proxies:** Go-authoritative ALB/NLB, Target Groups, Listeners, Rules, active VPC-routed target health checks (`*.alb.ingress.localhost` / `*.nlb.ingress.localhost`), and ENI-scoped `socat` VPC TCP proxies for RDS Postgres/MySQL & ElastiCache Redis with optional `127.0.0.1` host-port binding.
- **Edge Bridge & Gated SSM:** API Gateway -> Go Lambda (`*.apigw.ingress.localhost`), CloudFront -> S3/ALB origin cache (`*.cf.ingress.localhost` with `X-Cache: Miss/Hit from cloudfront`), and gated SSM Session Manager (`/ws/terminal/ssm/{instanceID}`) requiring Instance Profile + IAM/SCP + real VPC path.
- **CloudTrail Audit & Native M3 Services:** Go-authoritative `cloudtrail:LookupEvents` strictly scoped by `(session_id, account_id)` backed by SQLite `audit_events`; native `aws/aws-emulator` services guarded by Go Gateway IAM/SCP/Resource-Policy overlays (`dynamodb`, `sqs`, `sns`, `events`, `states`, `kinesis`, `apigateway`, `apigatewayv2`, `cognito-idp`, `cloudfront`, `rds`, `elasticache`, `secretsmanager`, `ssm`, `logs`, `cloudwatch`).
- **Cloudscape M3 Console Pages & Smoke Scenarios:** Grouped `SideNavigation` with Lambda, Load Balancers, Edge & API, Data & Integration, and Ops & Security pages, plus 4 verified M3 scenarios in `scenarios/m3/`.

## Verification

```bash
cd backend && go test ./... -race
./scripts/verify-m1.sh
./scripts/verify-m2.sh
./scripts/verify-m3.sh
```

## License

MIT — see [LICENSE](./LICENSE). Third-party notices live in [NOTICE](./NOTICE).
