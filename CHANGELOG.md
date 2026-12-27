# Changelog

All notable changes to AWS Arena are documented in this file. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [Unreleased]

## [1.0.0] - 2026-12-27

First tagged release of AWS Arena.

### Added
- **Platform Scale:** **107 registered services** in `registry/capabilities.yaml`, **1,701 implemented API operations** (`1,704` unique total after removing 3 duplicate ECR lifecycle entries), and **80 Cloudscape Web Console service pages** (plus modular Home Board, IAM Identity Center Access Portal, and Unified Settings).
- **Hands-On Arena:** **80 curated guided & troubleshooting hands-on labs** (`≥ 20` per track: `SAA-C03`: 39, `SOA-C03`: 24, `DVA-C03`: 21, `SAP-C03`: 23, `SCS-C03`: 26, `ANS-C01`: 20) with track-first selection; **6 Study Guides** (19 chapters, updated `SCS-C03` official domain weights, legacy `-C02` track aliasing); **72 FSRS-4.5 flashcards** (SQLite-persisted); **288-question server-graded practice quizzes** (`6` tracks × `4` disjoint 12-question sets, 100% original MIT-safe questions, **per-attempt `crypto/rand` option shuffling**, schema v10 `option_orders_json` persistence, anti-cheat answer withholding); and portable `aws-arena/pack/v1` import/export (up to 100 scenarios / 4 MiB).
- **Persistent Sandboxes & Multi-Region BFF:** Pause/resume labs with state **Snapshots** (including Floci `/app/data` volume persistence), multi-region BFF routing, SSE live console updates, and automatic AWS Organization & Access Portal bootstrap.
- **Expanded Services & Real Data Engines:** Added `rds-data`, `docdb`, `memorydb`, `redshift`, `redshift-data`, `bedrock`/`bedrock-runtime` (with optional OpenAI-compatible proxy), `iot`/`iotdata` (MQTT 3.1.1 broker), `codeartifact`, `verifiedpermissions` (`cedar-go`), `appsync` (`gqlparser` + `goja`), `lakeformation`, `globalaccelerator`, `datasync`, `transfer`, `servicecatalog`, `elasticbeanstalk`, `cloudhsmv2`, `application-autoscaling`, `neptune`, `swf`, `kinesisanalyticsv2`, `account`, `billing`/`ce`/`budgets`/`cur`/`pricing`/`freetier`, `sso`/`identitystore`/`sso-oidc`/`portal.sso`, `ram`, `resource-groups`/`tagging`, `securityhub`, `servicediscovery`, `acm-pca`, `codedeploy`, `batch`, `kafka` (MSK), `mq`, `appconfig`/`appconfigdata`, `pipes`, `route53resolver`, `s3tables`, `s3vectors`, and on-demand OpenSearch (`opensearchproject/opensearch:2.11.0`) / Postgres / MySQL / MariaDB / Valkey containers.
- **Console UX Parity:** Full-page AWS-style create forms & wizards across all service categories, enforced by `scripts/verify-ui-parity.sh` (`useAwsCollection`, `AwsInfoLink`, `helpContent.ts`, and zero simulator-internal copy leaks).
- **Open-Source Infrastructure & Documentation:** GitHub Actions CI and multi-arch GHCR release workflows, `setup.sh --prebuilt`, `CODE_OF_CONDUCT.md`, issue/PR templates (including `.github/ISSUE_TEMPLATE/config.yml`), [docs/architecture.md](./docs/architecture.md), [docs/configuration.md](./docs/configuration.md), [docs/scenarios.md](./docs/scenarios.md), and refreshed [README.md](./README.md), [docs/quickstart.md](./docs/quickstart.md), [CONTRIBUTING.md](./CONTRIBUTING.md), and [SECURITY.md](./SECURITY.md).

### Changed
- **Emulator Migration to `floci/floci:2.7.0`:** Replaced the 2.03 GB `aws/aws-emulator` RPM sidecar (one container per `(session, account, region)`) with **`floci/floci:2.7.0`** (~100 MB GraalVM native image, MIT license, **single container per session** with native 12-digit multi-account & multi-region isolation) and optional **`floci/floci-duck:1.2.0`** DuckDB sidecar for Athena SQL.
- Simplified the API Gateway for plain HTTP Floci calls and native CloudWatch Smithy RPC v2 CBOR forwarding.
- Updated the Arena Portal Scenario Bank to a certification-first 6-card picker (`Browse All Labs` preserved) and hid the AI Scenario Studio tab from the default UI while keeping `/api/arena/studio/proveout` intact for Live Prove-Out.
- Updated `setup.sh` confirmation prompts to accurately reflect `--prebuilt` mode.
- Refreshed release toolchain and dependencies: Go `1.27`, Alpine `3.25`, Node `26`, React `19`, Vite `8`, Vitest `5`, TypeScript `7`, jsdom `31`, xterm `6`, Cloudscape updates, bumped GitHub Actions (`checkout@v7`, `setup-go@v7`, `setup-node@v7`, `docker/setup-buildx-action@v4`, `docker/setup-qemu-action@v4`, `docker/login-action@v4`, `docker/build-push-action@v7`), and Dependabot package grouping.

### Fixed
- Implemented missing X-Ray `CreateGroup`, `GetGroups`, and `DeleteGroup` handlers in `backend/internal/observability/xray.go` (fixing `m15-dva-xray-trace-group` and `m16-dva-stepfunctions-xray-logs`).
- Honored optional `{"enable": false}` on GuardDuty `CreateDetector` so disabled-detector labs start in `DISABLED` state (`m15-scs-guardduty-enable-detector`).
- Added bounded `4 × 1s` retry on Live Prove-Out Stage 5 (`FinalChecks`) to absorb async `vpc-agent` route reloads (`m3-lambda-vpc-vpce-s3`).
- Updated M3/M15/M16 EC2 scenarios to reference seeded `ami-arena-al2023` instead of `ami-al2023`, and added a Route 53 validation CNAME assertion to `m15-saa-acm-route53-dns-validation`.
- Added AWS's default self-referencing all-traffic ingress rule to newly created VPC default Security Groups, and added strict case-sensitive `ValidatePolicyDoc` enforcement in IAM (`MalformedPolicyDocument` on lowercase `Effect`, empty `Statement`, or missing `Action`).
- Tightened `lambda_url` (`auth_type`), `cw_alarm` (`namespace`, `metric_name`, `threshold`, `comparison_operator`), and `ProbeVPC` (effective subnet route table `0.0.0.0/0 → igw-*`) checks, fixed `m5-soa-iam-permissions-boundary` to preserve least-privilege boundary instead of deleting it, and aligned `m3-rds-secrets-ssm-audit` briefing.
- Fixed `scripts/verify-b1.sh` tier assertions, added `scripts/verify-all-scenarios.sh` for 80-lab Live Prove-Out, and removed 3 duplicate ECR lifecycle ops in `registry/capabilities.yaml`.

### Security
- Added `internal/localguard` CSRF, `Origin`, `Sec-Fetch-Site`, loopback/console `Host`, and `application/json` content-type guards on `/api/arena/*`, `/api/console/*`, and CodeCommit `/git/*` (blocking drive-by browser requests and DNS rebinding).
- Made `sso-oidc`/`portal.sso` fail-closed (mandatory valid `x-amz-sso_bearer_token`, removed fake `ASIA` fallback) and hardened Cognito `GetCredentialsForIdentity` (`AllowUnauthenticatedIdentities`, provider allowlist, non-empty tokens).
- Hardened CodeBuild, Glue, and Batch containers (`CapDrop: ALL`, `no-new-privileges`, `PidsLimit`, memory/CPU caps, timeouts); fixed Glue's teardown label (`aws-arena.session`); added symlink/`Lstat` containment checks on CodeBuild S3 artifact uploads and removed host `runLocalPhase` fallback.
- Added AppSync HTTP data-source SSRF guard (blocking link-local/metadata IPs, Arena loopback control-plane ports, and arbitrary external hosts by default).
- Enforced header-auth SigV4 ±15-minute replay window and mandatory `host`/`x-amz-date` in `SignedHeaders`, blocked host-file attributes (`aws_s3_object.source`, `aws_lambda_function.filename`, `source_code_file`) in Terraform HCL allowlist, panicked on `crypto/rand.Read` failure in IAM/STS token generators, and tightened SQLite DB directory permissions to `0700`.
- Upgraded `alpine:3.21` → `alpine:3.25` and CI Go toolchain to `1.27.x` (`govulncheck` clean), added SHA256 checksum verification for `kind`/`kubectl`/`terraform` downloads, added `permissions: contents: read`, `gofmt`, `go mod tidy -diff`, and `govulncheck` to CI, and added `.github/dependabot.yml`.
- Closed a Terraform HCL sandbox bypass where `${...}` / `%{...}` templates inside heredocs were stripped before `tfDangerousFn` validation.
- Defaulted native server binds to `127.0.0.1` via `ARENA_BIND_ADDR` across all listeners — including SES SMTP (`:1025`) and IoT MQTT (`:1883`) — overridden to `0.0.0.0` only inside `Dockerfile` where `setup.sh` publishes host ports strictly on `127.0.0.1`.
- Fixed `CODE_OF_CONDUCT.md` to direct private conduct reports to maintainer contact channels rather than public GitHub Issues, and added Supported Versions and triage expectations to `SECURITY.md`.

### Removed
- Removed `runtime/aws-emulator/` following the Floci 2.7.0 migration.
- Removed internal planning specs under `docs/superpowers/` and stale UI milestone notes under `docs/aws-ui-specs/`.

## Pre-1.0 Development History

Chronological summary of foundational build milestones prior to the first public tagged release:

- **Emulator Migration:** Replaced `aws/aws-emulator` with `floci/floci:2.7.0` + optional `floci/floci-duck:1.2.0` and persistent `/app/data` volumes; later upgraded `config`, `backup`, `cognito-identity`, `appconfigdata`, `accessanalyzer`, `network-firewall`, and `dms` to Go-authoritative handlers.
- **Certification Mastery Arena & Study Guides:** Expanded scenarios from 30 → 62 (`scenarios/m15/`), added 6 Study Guides, 72 FSRS-4.5 flashcards, 72-question Timed Exam Simulator, and `aws-arena/pack/v1` packs.
- **Analytics, DevOps & IaC:** Added `glue`, `athena`, `es`/OpenSearch, `codecommit`, `codebuild`, `codepipeline`, `backup`, `elasticfilesystem` (`efsmt` overlay), and `cloudformation`, plus `iam:PassRole` hardening.
- **DNS, Certificates, Edge Security, Scaling & TGW:** Added Go-authoritative Route 53 (`dnsmasq`), ACM overlay, WAFv2 associations, EC2 Launch Templates + Auto Scaling, and Transit Gateway L3 routing.
- **Observability, Auditing & Compliance:** Upgraded CloudWatch Logs/Metrics/Alarms/Dashboards and CloudTrail; added AWS Config, GuardDuty, and X-Ray SVG service map.
- **Containers & Kubernetes:** Added embedded ECR OCI v2 (`:5000`), ECS `awsvpc` tasks + ECS Exec WebSocket shell, and EKS `kind` clusters with IAM `TokenReview` RBAC.
- **Databases, Messaging, Streaming & Workflows:** Deepened DynamoDB, SQS, SNS, EventBridge, Step Functions (`AslGraph`), Kinesis, RDS, and ElastiCache; added EventBridge Scheduler and Firehose.
- **Serverless, APIs & Edge:** Added Lambda Versions/Aliases/Function URLs/Concurrency/Layers/Stream pollers; deepened APIGW v1/v2, CloudFront, Cognito, and ELBv2.
- **Identity, Security & Governance:** Added IAM Groups, Access Keys, Policy Versions, Tags, OIDC Providers, Visual Policy Builder, Organizations OU tree, Control Tower guardrails, Secrets Manager, and SSM Run Command overlay.
- **Core Compute, Networking, Storage & Visual Polish:** Added VPC Resource Map, Flow Logs, EIPs, EC2/EBS lifecycle, S3 Versioning/SSE/CORS/Lifecycle/Presigned URLs, KMS Aliases/Rotation/Grants, multi-region BFF, and global search (`Alt+S`).
- **Arena Bank, AI Studio & Terraform Compatibility:** Shipped initial 30 scenarios, AI Scenario Studio, 5-stage Live Prove-Out, and `hashicorp/aws` compatibility.
- **Foundation:** Built Go control plane, Capability Registry, IAM/STS, Organizations/Control Tower, VPC/NACL/SG/VPCE, EC2/EBS/IMDSv2/`xterm.js`, Lambda RIE warm pool, Edge Bridge, CloudShell, and Cloudscape Console shell.
