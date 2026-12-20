# Milestone 18: Real Data Plane & Cross-Service Integrations Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace shallow stubs and metadata-only associations with real, streaming data planes and cross-service integrations across AWS Arena: a pure-Go `vpc-agent` inside `vpc-router` (HTTP `CONNECT` tunnel, real `X-Arena-Source-Vpce` proxy, real IMDSv2 `169.254.169.254` & ECS creds `169.254.170.2`), multi-subnet NACLs, scoped NAT GW, peering routes, TGW `0.0.0.0/0` policy routing, Route 53 Alias DNS & health check prober, real streaming ALB/NLB + ACM local-CA TLS SNI (`:8443`), WAFv2 enforcement, multi-route APIGW, real OAC CloudFront, S3/EventBridge/Scheduler/CloudWatch Alarm bridges, CloudTrail S3 `.json.gz` delivery + `Resources`, Lambda Layers `/opt` + warm workers + `Code.S3Bucket` + DLQ/Destinations + multi-shard ESM, ECS `Secrets`/`EntryPoint`/`AssignPublicIp`/rolling deploys, ASG self-healing, EC2 persistent stop/start/reboot/`CreateImage` (`docker commit`), EBS snapshots/hot-attach, EFS shared volumes, and fixed `verify-terraform.sh` + `verify-m18.sh`.

**Architecture:** Compile a pure-Go (`CGO_ENABLED=0`) static `vpc-agent` binary into `runtime/vpc-router/Dockerfile` exposing a token-authenticated HTTP `CONNECT` tunnel (`:15001`) to `aws-arena-core` (replacing every `docker.Exec("curl")` call with `httputil.ReverseProxy`/raw TCP), plus in-VPC proxies for VPCE (`X-Arena-Source-Vpce`), IMDSv2 (`169.254.169.254:80`), and ECS task metadata/creds (`169.254.170.2:80`). Layer real edge enforcement (`wafassoc/eval.go`, `edge/apigw.go`, `edge/cloudfront.go`), a multiplexed gateway hook (`bridge/`), CloudTrail S3 delivery (`cloudtrail/delivery.go`), upgraded `lambda-runtime` persistent workers, ECS/ASG/EC2/EBS/EFS lifecycle upgrades, and full E2E verification (`verify-terraform.sh` + `verify-m18.sh`).

**Tech Stack:** Go 1.26 (`CGO_ENABLED=0`, stdlib + SQLite WAL + `fxamacker/cbor/v2`), Alpine 3.21 `vpc-router` (`iproute2`, `nftables`, `dnsmasq`, `vpc-agent`), `node:22-alpine` + `python3` (`boto3`) `lambda-runtime`, Docker Engine Unix socket API.

**Spec:** Notion [Auditoria Pós-M15, Descoberta Visual & Roadmap AWS Arena (M16–M20)](https://app.notion.com/p/43cf32f191ca81daba4ccd2cfa944f4f) + `docs/superpowers/specs/2026-12-19-aws-arena-design.md`.

## Global Constraints

- Base branch: `main` (`826f7b2`, post-M17 merge); implement on isolated worktree/branch `feat/milestone-18`.
- Always prefix `node`/`npm`/`npx` commands with `PATH="/opt/homebrew/opt/node@22/bin:$PATH"`.
- Pure Go only (`CGO_ENABLED=0` in `Dockerfile` and `runtime/vpc-router/Dockerfile`).
- All session Docker containers, networks, volumes, and committed AMI images MUST carry label `aws-arena.session=<sid>` so teardown/sweep leaves `0` leaks.
- Control plane & ingress ports stay bound strictly to `127.0.0.1` (`8080`, `4566`, `4567`, `5000`, `8443`).
- Zero regression on Go (`go test -count=1 -race ./...`), `console-web`, `verify-m1.sh`, `verify-m6.sh`, `verify-m16.sh`, `verify-m17.sh`, and `verify-terraform.sh`.

## Review Focus

1. **`vpc-agent` isolation & authentic VPC networking** (`Task 1` & `Task 2`): `nftables` `forward` chain blocks direct workload→`aws-arena-mgmt` bypass; `CONNECT` tunnel & `X-Arena-Real-Source-IP` require per-session `X-Arena-Tunnel-Token`; real `X-Arena-Source-Vpce` injected; multi-subnet NACL without flush clobber; NAT GW scoped to egress; peering routes; TGW `0.0.0.0/0` via policy routing; IMDSv2 `169.254.169.254` + Route 53 Alias DNS/prober.
2. **Real streaming Edge/ELB/WAF/APIGW/CloudFront** (`Task 3` & `Task 4`): `httputil.ReverseProxy` via `vpc-agent` `CONNECT` (zero `docker.Exec("curl")`), NLB L4 TCP, ACM local-CA TLS SNI on `127.0.0.1:8443`, WAFv2 enforcement across ALB/APIGW/CloudFront, multi-route APIGW w/ Lambda resource-policy check, CloudFront real OAC enforcement (no `ArenaAdmin` S3 bypass).
3. **Cross-service bridges & CloudTrail S3 delivery** (`Task 5` & `Task 6`): multi-hook gateway multiplexer w/ bounded 1 MiB response capture, S3→Lambda prefix/suffix + resource-policy check, EventBridge/Scheduler→Lambda/ECS, automatic CloudWatch metrics + Alarm evaluator→ASG scaling, CloudTrail gzipped JSON S3 delivery + populated `Resources` in `LookupEvents` + SQL time filter before `LIMIT`.
4. **Lambda, ECS & ASG runtime parity** (`Task 7` & `Task 8`): Lambda Layers in `/opt` (zip-slip guarded), persistent warm Python/Node workers w/ `boto3`, `Code.S3Bucket`, per-invoke cred refresh, concurrency `N>=1` throttling, async retries/DLQ/Destinations, multi-shard ESM; ECS `Secrets` (ExecutionRole IAM checked, redacted from logs), `EntryPoint`, `AssignPublicIp`, rolling `UpdateService`, `169.254.170.2` creds + v4 metadata; ASG self-healing loop + ELB health.
5. **EC2 lifecycle, EBS snapshots & EFS shared volumes** (`Task 9`): `RunInstances` `MinCount`/`MaxCount`/LaunchTemplate/BDM/`IamInstanceProfile.Name`, persistent `StopInstances`, real `RebootInstances`, `CreateImage` (`docker commit` labeled for teardown), EBS snapshot data copy/restore & hot-attach/detach, and EFS shared named volume + DNS + TCP/2049 SG enforcement across EC2/ECS/Lambda.

---

### Task 1: `vpc-agent` Static Binary + VPC Networking Fixes (VPCE, Multi-Subnet NACL, NAT GW, Peering, TGW `0.0.0.0/0`)
- Files: `backend/cmd/vpc-agent/main.go` (new), `backend/cmd/vpc-agent/main_test.go` (new), `runtime/vpc-router/Dockerfile`, `runtime/vpc-router/entrypoint.sh`, `setup.sh`, `backend/internal/reconciler/{reconciler,vpc,vpce,tgw}.go`, `backend/internal/reconciler/m18_net_test.go` (new).
- Verify: `go test -count=1 -race ./cmd/vpc-agent/... ./internal/reconciler/...` + `docker build -t aws-arena/vpc-router:local -f runtime/vpc-router/Dockerfile .`.

### Task 2: Real IMDSv2 (`169.254.169.254`), Full IMDS Paths, Route 53 Alias DNS & Health Check Prober
- Files: `backend/internal/imds/server.go`, `backend/internal/imds/server_m18_test.go` (new), `backend/internal/reconciler/sg.go`, `backend/internal/route53/{service,prober}.go`, `backend/internal/route53/m18_test.go` (new), `backend/internal/reconciler/dns.go`, `backend/cmd/aws-arena/main.go`.
- Verify: `go test -count=1 -race ./internal/imds/... ./internal/route53/... ./internal/reconciler/...`.

### Task 3: Real Streaming ALB/NLB Proxy, Multi-Listener/Rules/Actions, Lambda Targets, Sticky Sessions & ACM TLS Termination
- Files: `backend/internal/elbv2/{model,service,service_m9,health,proxy,nlb_proxy}.go`, `backend/internal/route53/acm_overlay.go`, `backend/cmd/aws-arena/main.go`, `Dockerfile`, `setup.sh`, `backend/internal/elbv2/m18_proxy_test.go` (new).
- Verify: `go test -count=1 -race ./internal/elbv2/... ./internal/route53/... ./cmd/aws-arena/...`.

### Task 4: Real WAFv2 Data-Plane Enforcement, Multi-Route API Gateway & Real OAC CloudFront
- Files: `backend/internal/wafassoc/{service,eval}.go`, `backend/internal/edge/{bridge,apigw,cloudfront}.go`, `backend/cmd/aws-arena/main.go`, `backend/internal/wafassoc/eval_m18_test.go` (new), `backend/internal/edge/m18_edge_test.go` (new).
- Verify: `go test -count=1 -race ./internal/wafassoc/... ./internal/edge/...`.

### Task 5: Gateway Multi-Hook Multiplexer, S3 Events → Lambda Go, EventBridge/Scheduler → Lambda/ECS Go, CloudWatch Metrics + Alarms → ASG
- Files: `backend/internal/gateway/gateway.go`, `backend/internal/bridge/{s3_events,eventbridge,metrics_alarms}.go` (new), `backend/internal/bridge/bridge_m18_test.go` (new), `backend/cmd/aws-arena/main.go`.
- Verify: `go test -count=1 -race ./internal/gateway/... ./internal/bridge/...`.

### Task 6: CloudTrail Real S3 Log Delivery & Populated `LookupEvents` `Resources`
- Files: `backend/internal/db/{schema,db}.go`, `backend/internal/gateway/{audit,gateway}.go`, `backend/internal/cloudtrail/{service,delivery}.go`, `backend/internal/cloudtrail/delivery_m18_test.go` (new), `backend/cmd/aws-arena/main.go`.
- Verify: `go test -count=1 -race ./internal/db/... ./internal/cloudtrail/... ./internal/gateway/...`.

### Task 7: Lambda Runtime & Engine Upgrades (Layers in `/opt`, Persistent Warm Workers, `Code.S3Bucket`, Async Retries/DLQ/Destinations, Multi-Shard ESM)
- Files: `runtime/lambda-runtime/{Dockerfile,main.go}`, `backend/internal/lambda/{model,store,store_m9,service,service_m9,pool,eventsource}.go`, `backend/internal/gateway/protocol.go`, `backend/internal/lambda/m18_test.go` (new).
- Verify: `go test -count=1 -race ./internal/lambda/...` + `docker build -t aws-arena/lambda-runtime:local runtime/lambda-runtime`.

### Task 8: ECS Runtime Upgrades (`Secrets`, `EntryPoint`, `AssignPublicIp`, Rolling `UpdateService`, `169.254.170.2` Metadata/Creds) & ASG Self-Healing
- Files: `backend/internal/dockerctl/{dockerctl,fake}.go`, `backend/internal/ecs/{model,service,runner}.go`, `backend/internal/autoscaling/service.go`, `backend/internal/ecs/m18_test.go` (new), `backend/internal/autoscaling/m18_test.go` (new).
- Verify: `go test -count=1 -race ./internal/dockerctl/... ./internal/ecs/... ./internal/autoscaling/...`.

### Task 9: EC2 Full Lifecycle (`RunInstances`, Persistent `StopInstances`, Real `RebootInstances`, `CreateImage` `docker commit`), EBS Snapshots/Hot-Attach & Real EFS Shared Volumes
- Files: `backend/internal/dockerctl/{dockerctl,lifecycle,fake}.go`, `backend/internal/ec2cp/{ec2,ec2_extras,ebs,store}.go`, `backend/internal/reconciler/{ec2,dns}.go`, `backend/internal/efsmt/service.go`, `backend/internal/ecs/runner.go`, `backend/internal/lambda/pool.go`, new `m18_*_test.go` files.
- Verify: `go test -count=1 -race ./internal/dockerctl/... ./internal/ec2cp/... ./internal/efsmt/... ./internal/reconciler/...`.

### Task 10: Fix `scripts/verify-terraform.sh`, Create `scripts/verify-m18.sh`, Full Regression, Final `pro` Review & Handoff
- Fix `scripts/verify-terraform.sh:32-43` single-line `cli_env` parser.
- Create executable `scripts/verify-m18.sh` verifying all live M18 flows with 0 Docker leaks.
- Run full Go `-race`, `CGO_ENABLED=0 go build`, `console-web`, `verify-m18`, `verify-m17`, `verify-m16`, `verify-terraform`, `verify-m6`, `verify-m1`.
- Final whole-branch `pro` review -> single remediation wave (if needed) -> `flash` scoped re-review -> clean SDD workspace -> update Notion -> Portuguese handoff with merge options (never merge/push M18 without asking).
