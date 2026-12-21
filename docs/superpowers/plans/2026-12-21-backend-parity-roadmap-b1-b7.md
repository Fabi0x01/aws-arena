# AWS Arena Backend & Simulation Parity Roadmap (B1–B7)

**Goal:** Bring AWS Arena as close to 100% real AWS behavior as possible across control plane, data plane, cross-service integrations, and session persistence — while running strictly in parallel with the frontend refactor (`feat/aws-console-fidelity`, M21–M23+).

## Parallel Branch Isolation Rules (Zero Conflicts)

- **Main repo directory** (`/home/fabio/Projects/aws-arena`): stays on `feat/aws-console-fidelity` (`apps/console-web/**`, `docs/aws-ui-specs/**`).
- **Backend parity worktree** (`/home/fabio/Projects/aws-arena/.worktrees/feat-backend-parity-b1` and subsequent `b2..b6` branches): branched from `main` (`8c3fb22`).
- **Hard boundary for `B1`–`B6`**:
  - Allowed: `backend/**`, `runtime/**`, `registry/capabilities.yaml`, `scripts/verify-b*.sh`, `Dockerfile`, `setup.sh`, `docs/superpowers/plans/**`.
  - Forbidden: `apps/console-web/**`, `apps/arena-web/**`, `docs/aws-ui-specs/**`, `scenarios/**`, `backend/internal/study/**`.
- **Backward-compatible API contracts**: Existing `/api/console/*` routes and JSON/XML shapes stay intact (additive fields only).
- **Pure Go**: `CGO_ENABLED=0`. No merging or pushing without explicit user approval.

## Milestone Sequence

| Milestone | Scope | Frontend Changes? | SQLite Schema | Primary Outcome |
| --- | --- | --- | --- | --- |
| **B1** | Quick Wins, Silent Bugs & Disconnected Wiring | No | `v3` | Live NLB TCP listeners, Route 53 Alias/SearchString/Interval/MX/SRV/PTR, IAM boundary order & user boundary & global condition keys, STS `GetFederationToken` implicit deny, SSM `AmazonSSMManagedInstanceCore` & caller auth, EBS `CopySnapshot` real copy, default NACL auto-association, scoped NAT, EC2 `ModifyInstanceAttribute` reapply, Resource Groups IAM tag fix, Lambda SQS decoded logs & qualified ESM, real CloudWatch Lambda duration & `SendMessageBatch`, Security Hub standard gating & filters & IAM inline check, RAM/SH protocol classification, Billing `WithExtraItems` & CE isolation & Budgets cross-account guard, honest `capabilities.yaml` tiers, expanded `doctor.go` |
| **B2** | Close the Go ↔ `aws-emulator` Split-Brain | No | `v3 → v4` | Complete bridges (`SNS → Lambda/HTTP/Firehose`, `S3 → SQS/SNS/EventBridge`, `EventBridge/Scheduler → SQS/SNS/SFN/Kinesis/Firehose/Logs`, native AWS service events, `EventBridge Pipes`, Secrets rotation), Go-authoritative **Step Functions ASL engine**, Go-authoritative **CloudFormation engine** (routing resources through `:4566`, `Custom::*`, basic SAM transform), DynamoDB `Transact*` / PartiQL |
| **B3** | Real Database & Cache Data Planes | No | `v4 → v5` | Go-authoritative Docker engines on VPC subnets with `nftables` SG & DNS for **RDS/Aurora** (`postgres`, `mysql`, `mariadb`), **ElastiCache** (`valkey`/`redis`, `memcached`), lightweight **Redshift** (`redshift-data` + `COPY`/`UNLOAD`), real snapshots/restore, billing & Security Hub checks |
| **B4** | Edge, Deep Serverless & Container Parity | No | `v5 → v6` | APIGW Authorizers (IAM/Cognito/JWT/Lambda), API Keys/Usage Plans, WebSockets, direct AWS integrations, VTL, Lambda multi-container concurrency pool & X-Ray auto-tracing & EFS Access Points, WAFv2 Managed Rule Groups, CloudFront Signed URLs/Origin Groups/CachePolicy, EKS multi-node `kind` + IRSA OIDC JWKS + Addons, ECS multi-subnet/multi-container + **Cloud Map**, ECR lifecycle GC |
| **B5** | On-Demand (Lazy) Heavy Engines | No | `v6 → v7` | CodeCommit Git Smart HTTP, CodeBuild Docker runner, CodePipeline orchestrator, CodeDeploy real deploys, Batch Docker job runner, lazy **MSK** (Redpanda/Kafka), **MQ** (RabbitMQ/ActiveMQ), **OpenSearch**, **AppSync** GraphQL edge engine, optional EFS NFSv4 daemon, SES mock inbox |
| **B6** | Observability, Real Compliance, Hybrid Networking, Missing Services & Full Snapshots | No | `v7 → v8` | Real VPC Flow Logs (`nftables log`), CloudWatch Metric/Subscription Filters & Composite Alarms, CloudTrail Org Trails & Digest, **AWS Config** live engine, **GuardDuty** analyzer, **AWS Backup** worker, **`sso-oidc` + `portal.sso`** (`aws sso login`), **`cognito-identity`**, **`appconfigdata`**, **IAM Access Analyzer**, **Site-to-Site VPN**, **Network Firewall**, **ACM PCA**, **DMS**, Organizations RCPs, unified SQLite + `aws-emulator` snapshots |
| **B7** | Post-Merge UI Convergence | Yes (post-merge) | `v8` | Connect all real data planes and new services to `apps/console-web` (`AwsCollection`/`PropertyFilter` design system) and `apps/arena-web` |
