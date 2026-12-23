# Changelog

All notable milestones delivered in AWS Arena leading up to `v1.0.0` and beyond.

## Unreleased — Open-Source Release Hardening, Fidelity Waves (B1–B11) & Console Parity (M16–M36)
- **OSS Security & Release Hardening:** Closed a Terraform HCL sandbox bypass where `${...}` / `%{...}` templates inside heredocs were stripped before `tfDangerousFn` validation; defaulted native server binds to `127.0.0.1` via `ARENA_BIND_ADDR` (overridden to `0.0.0.0` only inside `Dockerfile` where `setup.sh` publishes `127.0.0.1`-only ports); added GitHub Actions CI & multi-arch GHCR release workflows, `setup.sh --prebuilt`, `CODE_OF_CONDUCT.md`, issue/PR templates, and `docs/architecture.md`; removed internal planning notes from `docs/superpowers/`.
- **Platform Expansion (M16–M20, M33–M36, B1–B11):** Expanded from 52 → **107 registered services**, 951 → **1,704 verified API operations** (1,707 total), and 45 → **80 Cloudscape Web Console service pages** (+ modular Home Board, IAM Access Portal, Unified Settings).
  - Delivered full-page AWS-style create forms & wizards across Compute, Containers, Networking, Databases, Storage, Security, APIs, Edge, Messaging, Analytics, DevOps, Observability, and Management (`verify-ui-parity.sh` enforcing 80/80 `useAwsCollection`, `AwsInfoLink`, `helpContent.ts`, and zero internal copy leaks).
  - Added **Persistent Sandboxes & State Snapshots** (including Floci `/app/data` volume persistence), multi-region BFF routing, SSE live console updates, and `AWS Organization & Access Portal` auto-bootstrap.
  - Added high-impact services & real engines: `rds-data`, `docdb`, `memorydb`, `redshift`, `bedrock`/`bedrock-runtime`, `iot`/`iotdata` (MQTT), `codeartifact`, `verifiedpermissions` (`cedar-go`), `appsync` (`gqlparser` + `goja`), `lakeformation`, `globalaccelerator`, `datasync`, `transfer`, `servicecatalog`, `elasticbeanstalk`, `cloudhsmv2`, `application-autoscaling`, `neptune`, `swf`, `kinesisanalyticsv2`, `account`, `billing`/`ce`/`budgets`/`cur`/`pricing`/`freetier`, `sso`/`identitystore`/`sso-oidc`/`portal.sso`, `ram`, `resource-groups`/`tagging`, `securityhub`, `servicediscovery`, `acm-pca`, `codedeploy`, `batch`, `kafka` (MSK), `mq`, `appconfig`/`appconfigdata`, `pipes`, and `route53resolver`.
  - Upgraded on-demand container options (e.g., `opensearchproject/opensearch:2.11.0`, Postgres/MySQL/MariaDB, Valkey) and dual-gateway/unsigned endpoint parity.

## Migrate Emulator Backend from `aws/aws-emulator` to `floci/floci:2.7.0`
- Replaced the 2.03 GB `aws/aws-emulator` RPM sidecar (HTTPS `:9297`, `ca.pem`/`emulator_credentials`, one container per `(session, account, region)`) with **`floci/floci:2.7.0`** (~100 MB GraalVM native image, MIT license, HTTP `:4566`, `/_floci/health`, **single container per session** with native 12-digit multi-account & multi-region isolation).
- Added optional session-labeled **`floci/floci-duck:1.2.0`** DuckDB sidecar for real Athena SQL execution (with graceful mock-mode fallback).
- Added persistent-volume support (`aws-arena-floci-<sid>` with `FLOCI_STORAGE_MODE=persistent`) for Persistent Sandbox sessions, surviving container recreation and `aws-arena-core` restarts.
- Simplified `gateway` to use plain HTTP clients for Floci, sign with the caller's 12-digit account ID, drop outgoing `accountID -> 000000000000` body rewrites, and forward CloudWatch Smithy RPC v2 CBOR natively.
- Initially delegated 7 services (`config`, `backup`, `cognito-identity`, `appconfigdata`, `accessanalyzer`, `network-firewall`, `dms`) to Floci; these were subsequently upgraded with Go-authoritative handlers integrated with AWS Arena's IAM, VPC, RAM, and SQLite stores (`61be061`).
- Removed `runtime/aws-emulator/` and updated `doctor`, `setup.sh`, `Dockerfile`, `NOTICE`, `SECURITY.md`, `README.md`, and Arena UI copy.

## v1.0.0 — Milestone 15: Certification Mastery Arena & Study Guides
- Expanded curated scenario bank from **30 → 62** scenarios (`scenarios/m15/`) covering all 6 certification tracks (`SAA-C03`, `SOA-C02`, `DVA-C02`, `SAP-C02`, `SCS-C02`, `ANS-C01`) and exercising M7–M14 services with 5-stage Live Prove-Out.
- Added **Study Guides & FSRS-4.5 Spaced Repetition** (`backend/internal/study/` + SQLite `fsrs_cards`/`fsrs_review_logs`): 6 track guides (19 chapters with architecture decision tables, CLI cheatsheets, and linked labs) and 72 curated flashcards.
- Added **Timed Exam Simulator** (`exam_attempts` SQLite persistence, 72 curated questions, server-side grading, anti-cheat answer withholding while `in_progress`, `409 Conflict` duplicate-submit guard, domain score breakdown, and review mode).
- Added **Validated Scenario Pack Import/Export** (`aws-arena/pack/v1` JSON/YAML bundles, dry-run validation, curated overwrite protection, duplicate/50-item/4 MiB guards, strict Capability Registry & Terraform HCL allowlist validation).
- Extended Arena setup/solution runner (`m15_checks.go`) and check engine with 35+ new `aws_resource_assert` kinds, Route 53 private DNS resolution checks, and Transit Gateway route assertions.
- Updated `README.md`, `CHANGELOG.md`, and added `docs/quickstart.md`.

## Milestone 14 — Analytics, DevOps & IaC (`51ed104`)
- Added 9 services (`glue`, `athena` with real S3 CSV output, `es`/OpenSearch, `codecommit`, `codebuild`, `codepipeline`, `backup`, `elasticfilesystem`, `cloudformation`) + 9 Cloudscape console pages & 19 SVG glyphs.
- Built Go-authoritative EFS Mount Target overlay (`backend/internal/efsmt/`) with `ec2cp.Store.UsedSubnetIPs` collision protection and region-aware AZ mapping.
- Hardened `role_sync.go` + `iam:PassRole` across Glue, CodeBuild (`serviceRoleOverride`), CodePipeline, Backup, and CloudFormation.

## Milestone 13 — DNS, Certificates, Edge Security, Scaling & Transit Gateway (`2a17a64`)
- Added Go-authoritative **Route 53** (12 ops + real `vpc-router` `dnsmasq` private DNS), **ACM** overlay (1-click Route 53 DNS validation), **WAFv2** association overlay, **EC2 Launch Templates + Auto Scaling** (real Docker scale-out + ELBv2 TG registration), and **Transit Gateway** (16 ops, real hub-and-spoke L3 routing & blackhole routes).

## Milestone 12 — Observability, Auditing & Compliance (`73098bb`)
- Upgraded CloudWatch Logs (Insights CWLI, Metric Filters, Retention), CloudWatch Metrics/Alarms/Dashboards (JSON 1.0 + SVG line charts), CloudTrail (filtered SQLite lookup + IAM gating), and added **AWS Config**, **GuardDuty**, and **X-Ray** (SVG service map).

## Milestone 11 — Containers & Kubernetes Parity (`bb04491`)
- Deepened ECR (lifecycle policies, tag mutability, scanning, tags), ECS (visual Task Def builder, service events, **ECS Exec browser WebSocket shell**), and EKS (OIDC, cluster/nodegroup updates, managed add-ons, streaming pod logs, tags).

## Milestone 10 — Databases, Messaging, Streaming & Orchestration (`5bcfcd5`)
- Deepened DynamoDB, SQS, SNS, EventBridge, Step Functions (pure-SVG `AslGraph`), Kinesis, RDS, and ElastiCache; added **EventBridge Scheduler** and **Data Firehose** plus IAM execution role mirroring (`role_sync.go`) and `iam:PassRole` enforcement.

## Milestone 9 — Serverless, APIs & Edge Parity (`0d70187`)
- Added Lambda Versions, Aliases, Function URLs, Concurrency, Layers, Tags, and Kinesis/DDB Stream pollers; deepened APIGW v1/v2, CloudFront (real invalidation + ALB proxy), Cognito (users/groups/JWT tester), and ELBv2.

## Milestone 8 — Identity, Security & Governance Parity (`6a37448`)
- Added IAM Groups, Access Keys, Policy Versions, Tags, OIDC Providers, Visual Policy Builder; STS `DecodeAuthorizationMessage` & `AssumeRoleWithWebIdentity`; Organizations OU tree/close/tags; Control Tower 14 guardrails; Secrets Manager & SSM Run Command overlay.

## Milestone 7 — Core Compute, Networking & Storage Parity (`4028a6c`)
- Added interactive 4-column **VPC Resource Map**, VPC DNS toggles, Flow Logs, EIP management, EC2 KeyPairs/Reboot/Modify/AMIs, EBS `ModifyVolume`/`CopySnapshot`, S3 Versioning/SSE/PublicAccessBlock/CORS/Lifecycle/Presigned URLs, and KMS Aliases/Rotation/Grants.

## Milestone 6 — AWS Console Visual Polish & Multi-Region BFF (`28cd19a`)
- Created original Apache-2.0 geometric SVG icon system (`ServiceIcons`, `ResourceIcons`), emoji-free top header chrome, live global resource search (`Alt+S`), multi-region BFF `?region=` support, and universal `TextFilter`/`Pagination`/`CollectionPreferences`.

## Milestone 5 — Arena Bank, AI Studio & Terraform Compatibility (`c84ef1e`)
- Shipped 30 curated scenarios, AI Scenario Studio (BYOK + offline templates), 5-stage Live Prove-Out engine, SQLite progress tracking, and verified Terraform `hashicorp/aws` compatibility.

## Milestone 4 — Containers & Kubernetes (`55da4cc`)
- Added Go-authoritative ECR + embedded OCI v2 registry (`:5000`), ECS `awsvpc` Docker task runner, and EKS REST-JSON backed by real `kind` clusters and IAM TokenReview RBAC.

## Milestone 3.5 — AWS-like Console UX Refresh (`6e2bbb5`)
- Rebuilt Console shell with Cloudscape AWS-style dark global header, Services Mega-Menu w/ pinning, CloudShell bottom drawer, per-service `SideNavigation`, and full CRUD UI=CLI parity across M1–M3 services.

## Milestone 3 — Serverless, Edge, Streaming & Managed Data (`a2c342e`)
- Added multi-language Lambda RIE warm pool, Go-authoritative ELBv2, RDS/ElastiCache VPC TCP proxies, Edge Bridge, SSM Session Manager, and CloudTrail SQLite audit log.

## Milestone 2 — Multi-Account & Governance (`51cc099`)
- Added lazy per-account `aws-emulator` orchestrator, Go-authoritative Organizations (24 ops, multi-level SCP intersection), Control Tower Landing Zone & Account Factory, and Console Account Switcher.

## Milestone 1 — Foundation, Security & Core Infra (`549afbd`)
- Built Go control plane (`aws-arena-core`), hardened `aws-emulator` sidecar, Capability Registry, Go-authoritative IAM/STS, VPC/NACL/SG/VPCE, EC2/EBS/IMDSv2/`xterm.js`, S3, KMS, Cloudscape Console, and Arena hooks.
