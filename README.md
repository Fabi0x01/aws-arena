# AWS Arena

[![CI](https://github.com/Fabi0x01/aws-arena/actions/workflows/ci.yml/badge.svg)](https://github.com/Fabi0x01/aws-arena/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](./LICENSE)
[![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)](./backend/go.mod)
[![Powered by Floci](https://img.shields.io/badge/Powered%20by-Floci%202.7.0-22c55e)](https://github.com/floci-io/floci)

Independent, local-first, open-source cloud simulation platform, Cloudscape Web Console, hands-on certification Arena, FSRS-4.5 spaced-repetition Study Guides, and Timed Exam Simulator powered by a Go control plane, real Linux/Docker data planes, and [`floci-io/floci`](https://github.com/floci-io/floci).

> **Independence, Trademark & Icon Assets Disclaimer:** AWS Arena is an independent open-source study and local simulation tool. It is **not** affiliated with, sponsored by, or endorsed by Amazon Web Services, Inc. "AWS" and AWS service names are trademarks of Amazon.com, Inc. or its affiliates. The console UI uses the Apache 2.0-licensed [Cloudscape Design System](https://cloudscape.design/). Official AWS Architecture Icons (`Icon-package_07312026`, sanitized via `scripts/sync-aws-icons.mjs`) are embedded in `apps/console-web/src/icons/aws-official/` and are **not** MIT-licensed; they remain subject to AWS Architecture Icons / Trademark Guidelines (see [NOTICE](./NOTICE)). Built-in Apache 2.0/MIT geometric SVG fallbacks exist in `ServiceIcons.tsx` and `ResourceIcons.tsx`.

## Why AWS Arena?

Studying for AWS certifications and debugging real-world IAM/VPC failures usually means choosing between cloud bills, 1-hour timed sandboxes, or permissive mocks that accept broken policies and unreachable subnets. AWS Arena runs entirely on your machine with:

- **Zero cloud bills & no session timers** — plus Persistent Sandboxes and state Snapshots.
- **Strict IAM & realistic networking** — an 8-step IAM/SCP/RCP evaluation chain and real `nftables` Security Groups/NACLs, Transit Gateway routing, `dnsmasq` private DNS, and `kind` EKS clusters.
- **Full Web Console & guided practice** — an 80-page Cloudscape Console paired with 80 guided & troubleshooting hands-on labs (≥ 20 per track), Study Guides, FSRS-4.5 flashcards, and 24 disjoint 12-question practice quiz sets (per-attempt shuffled options).

| Capability | AWS Arena | Floci (standalone) | LocalStack (Community / Pro) | AWS Cloud / Skill Builder |
| --- | --- | --- | --- | --- |
| Cost & time limits | Free, local, no timers | Free, local, no timers | Community limited / Pro paid | Usage-billed / timed labs |
| Web Console | 80-page Cloudscape Console + CloudShell | None | Web UI (Pro/Cloud) | Official AWS Console |
| IAM / SCP / RCP enforcement | 8-step chain + `iam:PassRole` + CloudTrail | Basic / opt-in | Pro for full enforcement | Official AWS IAM |
| Real VPC / EC2 / EKS / RDS | `nftables`, EC2, Lambda RIE, ECS, `kind` EKS, RDS/Valkey | Wire-protocol services | Container runtimes (Pro) | Official AWS infra |
| Hands-on labs & quiz sets | 80 guided labs (≥ 20/track), FSRS-4.5, 6 guides, 288-Q practice quizzes | None | None | Separate paid courses |

## Screenshots

| Cloudscape Web Console | Interactive VPC Resource Map |
| --- | --- |
| ![Cloudscape Web Console Home showing dark top navigation, recently visited official AWS service icons, Cost and usage chart, AWS Health, and Security posture widgets](./docs/assets/console-home.png) | ![Interactive 4-column VPC Resource Map displaying vpc-48f1c3a3, two subnets across two AZs, two route tables, an Internet Gateway, and an S3 Gateway VPC Endpoint](./docs/assets/console-vpc-map.png) |
| *80 AWS service pages, dark top bar, region/account switcher, and live Home Board widgets.* | *Populated 4-column VPC map: subnets, route tables, IGW, and S3 Gateway endpoint.* |

| Arena Portal & Active Lab | Practice Quiz Simulator |
| --- | --- |
| ![AWS Arena Portal showing the active Broken Public Web Server lab with Incident Briefing, Console URL, CLI environment, and live Verification Results diagnostic failures](./docs/assets/arena-portal.png) | ![Active timed practice quiz showing the clean 4-tab bar, Question 1 of 12 progress bar, countdown timer, domain badges, and 4 per-attempt shuffled options](./docs/assets/arena-exam-simulator.png) |
| *80 guided & troubleshooting labs with Briefing, CLI env, hints, and live Check verdicts.* | *4 disjoint 12-Q sets per track (288 original Qs), shuffled per attempt & server-graded.* |

## Platform Snapshot

| Metric | Count |
| --- | --- |
| Registered Services (`registry/capabilities.yaml`) | **107** |
| Implemented API Operations (`1,704` unique registered; `3` DynamoDB ops `verified: false`*) | **1,701** |
| Cloudscape Web Console Service Pages (+ Home, Access Portal, Settings) | **80** |
| Curated Hands-On Labs (`SAA-C03`: 39, `SOA-C03`: 24, `DVA-C03`: 21, `SAP-C03`: 23, `SCS-C03`: 26, `ANS-C01`†: 20) | **80** |
| Certification Study Guides (chapters, decision tables, CLI cheatsheets) | **6** |
| FSRS-4.5 Spaced-Repetition Flashcards (SQLite-persisted) | **72** |
| Practice Quiz Questions (6 tracks × 4 disjoint 12-Q sets, original & MIT-safe, shuffled per attempt) | **288** |

<sub>\* `verified: true` in `registry/capabilities.yaml` is a registry implementation flag checked at load time, not a guarantee of an individual E2E test per operation. † AWS retires `ANS-C01` on Dec 31, 2026 with no replacement; it is kept as a deep networking track.</sub>

## What AWS Arena Adds on Top of Floci

[`floci-io/floci`](https://github.com/floci-io/floci) provides the fast, MIT-licensed GraalVM native engine for **28 wire-protocol data-plane services** (S3, DynamoDB, SQS, SNS, KMS, EventBridge, Kinesis, Secrets Manager, Cognito, Logs, Metrics, SES, etc.). On top of Floci, AWS Arena builds:

- **Strict Multi-Account IAM & Governance Gateway:** SigV4 enforcement, an official **8-step IAM evaluation chain** (Explicit Deny → Multi-level SCP → RCP → VPCE Policy → Resource Policy → Permissions Boundary → Session Policy → Identity Policy → Implicit Deny), `iam:PassRole`, and SQLite CloudTrail auditing.
- **Real Linux/Docker Network & Compute Data Plane:** `vpc-router` with `nftables` (stateful SGs + stateless NACLs), Transit Gateway L3 hub-and-spoke & blackhole routes, `dnsmasq` private DNS, IMDSv2 (`169.254.169.254`), unprivileged EC2 (AL2023/Ubuntu) + EBS + SSM `xterm.js`, a custom Go Lambda RIE warm pool, ECS `awsvpc`, `kind` EKS clusters with IAM `TokenReview`, embedded ECR OCI v2 (`:5000`), and on-demand Postgres/MySQL/Valkey/OpenSearch containers.
- **Cloudscape Web Console (80 service pages):** AWS-style mega-menu, multi-region/account switcher, live global search (`Alt+S`), interactive VPC Resource Map, X-Ray Service Map, Step Functions ASL Graph, CloudShell drawer, and `AccessDenied` decoder.
- **Hands-On Arena & Study Companion:** 80 guided & troubleshooting hands-on labs (≥ 20 per track) with track-first selection and deterministic checks, Persistent Sandboxes & Snapshots, Study Guides (current codes `SAA-C03`, `SOA-C03`, `DVA-C03`, `SAP-C03`, `SCS-C03`, plus `ANS-C01`), FSRS-4.5 flashcards, anti-cheat practice quizzes (4 disjoint 12-question sets per track with per-attempt `crypto/rand` option shuffling), and portable `aws-arena/pack/v1` packs. *(The AI Scenario Studio API & 5-stage Live Prove-Out engine remain available via HTTP while the studio tab is hidden from the default Portal UI.)*

> **Honest Fidelity Tiers:** Not all 107 services share the same runtime depth — core networking/compute/containers/databases run real Docker/Linux engines, 28 services run natively on Floci 2.7.0, and long-tail services (e.g., Neptune, Flink, SWF, Billing/CUR/Pricing) run stateful SQLite control-plane simulations. See the complete breakdown in [docs/architecture.md](./docs/architecture.md).

## Quickstart

**Prerequisites:** Only **Docker** is required (~8 GB RAM recommended, ~5–8 GB free disk space; 12–16 GB RAM for EKS `kind` or OpenSearch labs). AWS CLI v2, `kubectl`, and Terraform/OpenTofu are optional.

```bash
git clone https://github.com/Fabi0x01/aws-arena.git
cd aws-arena

./setup.sh --check      # audit Docker, AWS CLI, kubectl, and Terraform/OpenTofu
./setup.sh              # build images locally & start aws-arena-core on 127.0.0.1
./setup.sh --status     # inspect container & session resource counts
./setup.sh --stop       # stop/pause active session & remove core
```

> **Prebuilt images:** Once a `v*` release tag is published to GHCR, run `./setup.sh --prebuilt` to pull multi-arch images instead of building locally.

See [docs/quickstart.md](./docs/quickstart.md) for HTTPS/local CA trust, Terraform usage, the certification study loop, and troubleshooting (including macOS port `5000` conflicts and `*.localhost` DNS).

- **Arena Portal, Study Guides & Exam Simulator:** `http://localhost:8080`
- **Cloud Console (per session):** `http://<session-id>.console.localhost:8080`
- **AWS API Gateway (`AWS_ENDPOINT_URL`):** `http://127.0.0.1:4566` (HTTPS: `https://127.0.0.1:4567`)
- **ECR OCI v2 Registry:** `http://127.0.0.1:5000`
- **Host Ingress (IGW / ALB / APIGW / CloudFront / Lambda URL):** `http://*.ingress.localhost:8080` (HTTPS: `https://127.0.0.1:8443`)

## Architecture Overview

```mermaid
flowchart TB
    User["Host CLI / AWS SDK / Terraform / Browser"]
    subgraph Core["aws-arena-core (127.0.0.1)"]
        Portal[":8080 / :8443 TLS<br/>Arena Portal · Cloudscape Console · Edge Ingress"]
        Gateway[":4566 / :4567 TLS<br/>AWS API Gateway (SigV4 + 8-step IAM/SCP/RCP)"]
        GoCP["Go-Authoritative Control Plane (67 services)<br/>SQLite WAL · CloudTrail · Event Broker"]
        Internal[":4568 Internal · :4569 IMDSv2 · :5000 ECR<br/>:1025 SMTP · :1883 MQTT"]
    end
    Floci["floci/floci:2.7.0 (28 services)<br/>+ optional floci-duck:1.2.0"]
    Docker["Per-Session Docker / Linux Data Plane<br/>vpc-router (nftables/dnsmasq) · EC2 · Lambda RIE · ECS · EKS kind · RDS/Valkey/OS"]

    User --> Portal
    User --> Gateway
    Portal --> GoCP
    Gateway --> GoCP
    Gateway --> Floci
    GoCP --> Docker
    Docker --> Internal
```

Full architecture and per-service fidelity matrix: [docs/architecture.md](./docs/architecture.md).

## Security Model

See [SECURITY.md](./SECURITY.md). `aws-arena` defaults to `ARENA_BIND_ADDR=127.0.0.1` natively across all listeners (including SMTP `:1025` and MQTT `:1883`), and `setup.sh` publishes Docker host ports strictly on `127.0.0.1`. **Never expose AWS Arena to the public internet.**

## Verification Suites

```bash
# Offline checks (unit, race, UI parity & builds)
cd backend && go vet ./... && go test -count=1 -race ./...
bash scripts/verify-ui-parity.sh   # Console static parity, tsc, vitest, production build
./scripts/verify-b7.sh             # Console UI parity + Go build & unit tests

# Live E2E checks (require running aws-arena-core; reset active session)
./scripts/verify-terraform.sh      # hashicorp/aws init -> apply -> plan (0 drift) -> destroy
./scripts/verify-all-scenarios.sh    # 5-stage Live Prove-Out across all 80 labs
./scripts/verify-m15.sh              # M15 Study/FSRS, Exams, Packs & subset Prove-Out
./scripts/verify-m20.sh              # High-impact services E2E (verify-m1..m20.sh)
```

## Documentation

- [docs/quickstart.md](./docs/quickstart.md) — Prerequisites, setup, HTTPS/CA trust, Terraform, Study Loop, Troubleshooting
- [docs/architecture.md](./docs/architecture.md) — System topology, 107-service fidelity matrix, ports & boundaries
- [docs/configuration.md](./docs/configuration.md) — `setup.sh` flags, `ARENA_*` env vars, optional images, Bedrock proxy, `doctor`
- [docs/scenarios.md](./docs/scenarios.md) — Scenario YAML schema, check types, Live Prove-Out, `aws-arena/pack/v1` packs

## Contributing & License

See [CONTRIBUTING.md](./CONTRIBUTING.md), [CODE_OF_CONDUCT.md](./CODE_OF_CONDUCT.md), [SECURITY.md](./SECURITY.md), [CHANGELOG.md](./CHANGELOG.md), [LICENSE](./LICENSE), and [NOTICE](./NOTICE).
