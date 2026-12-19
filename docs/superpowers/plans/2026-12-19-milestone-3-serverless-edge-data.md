# AWS Arena — Milestone 3 (Serverless, Edge, Streaming & Managed Data) Plan

**Base:** `main` (`51cc099`)  
**Branch:** `feat/milestone-3`  
**Spec:** `docs/superpowers/specs/2026-12-19-aws-arena-design.md` (§5.4, §5.6, §5.7, §5.8, §6)

## Goal
Deliver Go-authoritative multi-language **Lambda** (warm RIE container pool, Python/Node.js/Go/Rust bootstrap runtime, VPC attachment, Execution Role STS credentials, event-source mappings for SQS/Kinesis, CloudWatch Logs forwarding), Go-authoritative **ELBv2** (ALB/NLB control plane, active VPC-routed target health checks, host ingress routing), **RDS / ElastiCache VPC TCP proxy** (with optional explicit `127.0.0.1` host-port toggle), **gated SSM Session Manager**, Go-authoritative **CloudTrail `LookupEvents`**, **API Gateway v1/v2 + CloudFront edge bridge**, **SQS/SNS/Lambda resource policy overlays**, expanded **Capability Registry** (`registry/capabilities.yaml`), Cloudscape Console screens for all M3 services, and 4 verified M3 smoke-test scenarios.

## Empirical `aws/aws-emulator` Baseline (2026-12-19)
Verified live against `aws-arena/aws-emulator:local`:
- Native control/data plane: `dynamodb` (3+ char table names, async `CREATING → ACTIVE`), `sqs`, `sns`, `events`, `stepfunctions` (`states`), `kinesis` (async `CREATING → ACTIVE`), `apigateway`, `apigatewayv2`, `cognito-idp`, `cloudfront`, `rds` (Postgres/MySQL TCP listener, ~2s `available`), `elasticache` (Redis TCP listener, ~2s `available`), `secretsmanager`, `ssm`, `logs`, `cloudwatch` (`monitoring`), `cloudtrail`.
- Go-authoritative in M3: `lambda` (disabled emulator-side auto-invocation), `elasticloadbalancing` (ELBv2), `cloudtrail:LookupEvents` (queries real `audit_events` SQLite table), SQS/SNS/Lambda resource policy overlays.

## Tasks (Strict TDD)
1. **Task 1 — Schema, Dockerctl Helpers, Gateway M3 Protocols, VPCE Dotted Services, Resource Policy Overlays & Capability Registry**
2. **Task 2 — Go-Authoritative Multi-Language Lambda Service + RIE Warm Container Pool + `runtime/lambda-runtime`**
3. **Task 3 — Go-Authoritative ELBv2 (ALB/NLB + Active Health Checks + Host Ingress), RDS/ElastiCache VPC TCP Proxy & Gated SSM Session Manager**
4. **Task 4 — CloudTrail Audit Handler, Edge/APIGW/CloudFront Bridge, BFF M3 Endpoints & `cmd/aws-arena/main.go` Wiring**
5. **Task 5 — Cloudscape Console UI Screens for M3 (`apps/console-web`)**
6. **Task 6 — M3 Smoke-Test Scenarios, `scripts/verify-m3.sh`, `README.md` & Live E2E Verification**
7. **Task 7 — Whole-Branch `pro` Review & Single TDD Remediation Pass**

## Review Focus
1. **Lambda security & VPC isolation:** Zip-slip / zip-bomb protection on code upload; VPC-attached Lambda has zero `aws-arena-mgmt` side-channel (cannot reach `:4566` without NAT/IGW/VPCE); real Execution Role STS creds & IAM/SCP enforcement; zero shell injection on VPC invocation.
2. **Warm pool & TCP proxy zero-leak lifecycle:** Stopping/replacing a session cleanly tears down all warm Lambda RIE containers, event-source pollers, and RDS/ElastiCache TCP proxy containers (and host port bindings) with `containers=0 networks=0 volumes=0`, including under concurrent invoke vs `StopSession` races.
3. **Multi-account isolation across ALL M3 services:** Lambda functions/event-sources, ELBv2 LBs/TGs/Listeners/Rules, CloudTrail `LookupEvents`, SQS/SNS/Lambda resource policy overlays, and BFF M3 endpoints must strictly scope by `AccountID` (`ownsAccount`) and forward `ASIA` `X-Amz-Security-Token`.
4. **Real data-plane fidelity:** ELBv2 active target health checks and ALB routing genuinely traverse VPC SGs/NACLs; CloudFront edge cache headers (`Miss` -> `Hit`) work; SSM Session Manager strictly gates on Instance Profile + IAM + VPC route/VPCE connectivity.
5. **UI/API contract parity & error resilience:** Every M3 Console page matches BFF JSON shapes, gates on `/api/console/capabilities`, shows error + Retry on `q.isError`, and keeps modals open on mutation errors.
