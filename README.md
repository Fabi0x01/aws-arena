# AWS Arena

[![CI](https://github.com/Fabi0x01/aws-arena/actions/workflows/ci.yml/badge.svg)](https://github.com/Fabi0x01/aws-arena/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](./LICENSE)
[![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)](./backend/go.mod)
[![Powered by Floci](https://img.shields.io/badge/Powered%20by-Floci%202.7.0-22c55e)](https://github.com/floci-io/floci)

Independent, local-first, open-source cloud simulation platform, Cloudscape Web Console, hands-on certification Arena, FSRS-4.5 spaced-repetition Study Guides, and Timed Exam Simulator powered by a Go control plane, real Linux/Docker data planes, and [`floci-io/floci`](https://github.com/floci-io/floci).

> **Independence, Trademark & Icon Assets Disclaimer:** AWS Arena is an independent open-source study and local simulation tool. It is **not** affiliated with, sponsored by, or endorsed by Amazon Web Services, Inc. "AWS" and AWS service names are trademarks of Amazon.com, Inc. or its affiliates. The console UI uses the Apache 2.0-licensed [Cloudscape Design System](https://cloudscape.design/). Official AWS Architecture Icons (`Icon-package_07312026`, sanitized via `scripts/sync-aws-icons.mjs`) are embedded in `apps/console-web/src/icons/aws-official/` and are **not** MIT-licensed; they remain subject to AWS Architecture Icons / Trademark Guidelines (see [NOTICE](./NOTICE)). Built-in Apache 2.0/MIT geometric SVG fallbacks exist in `ServiceIcons.tsx` and `ResourceIcons.tsx`.

## Platform Snapshot

| Metric | Count |
| --- | --- |
| Registered Services (`registry/capabilities.yaml`) | **107** |
| Verified API Operations (`1,707` registered; `3` DynamoDB ops `verified: false`) | **1,704** |
| Cloudscape Web Console Service Pages (+ Home, Access Portal, Settings) | **80** |
| Curated Hands-On Scenarios (`SAA-C03`, `SOA-C02`, `DVA-C02`, `SAP-C02`, `SCS-C02`, `ANS-C01`) | **62** |
| Certification Study Guides (chapters, decision tables, CLI cheatsheets) | **6** |
| FSRS-4.5 Spaced-Repetition Flashcards (SQLite-persisted) | **72** |
| Timed Exam Simulator Questions (server-graded, domain breakdown) | **72** |

## What AWS Arena Adds on Top of Floci

[`floci-io/floci`](https://github.com/floci-io/floci) provides the fast, MIT-licensed GraalVM native engine for **28 wire-protocol data-plane services** (S3, DynamoDB, SQS, SNS, KMS, EventBridge, Kinesis, Secrets Manager, Cognito, Logs, Metrics, SES, etc.). On top of Floci, AWS Arena builds:

- **Strict Multi-Account IAM & Governance Gateway:** SigV4 enforcement, an official **8-step IAM evaluation chain** (Explicit Deny → Multi-level SCP → RCP → VPCE Policy → Resource Policy → Permissions Boundary → Session Policy → Identity Policy → Implicit Deny), `iam:PassRole`, and SQLite CloudTrail auditing.
- **Real Linux/Docker Network & Compute Data Plane:** `vpc-router` with `nftables` (stateful SGs + stateless NACLs), Transit Gateway L3 hub-and-spoke & blackhole routes, `dnsmasq` private DNS, IMDSv2 (`169.254.169.254`), unprivileged EC2 (AL2023/Ubuntu) + EBS + SSM `xterm.js`, a custom Go Lambda RIE warm pool, ECS `awsvpc`, `kind` EKS clusters with IAM `TokenReview`, embedded ECR OCI v2 (`:5000`), and on-demand Postgres/MySQL/Valkey/OpenSearch containers.
- **Cloudscape Web Console (80 service pages):** AWS-style mega-menu, multi-region/account switcher, live global search (`Alt+S`), interactive VPC Resource Map, X-Ray Service Map, Step Functions ASL Graph, CloudShell drawer, and `AccessDenied` decoder.
- **Hands-On Arena & Exam Mastery:** 62 broken-infrastructure labs with deterministic checks, Persistent Sandboxes & Snapshots, Study Guides, FSRS-4.5 flashcards, anti-cheat Timed Exam Simulator, portable `aws-arena/pack/v1` packs, and BYOK/offline AI Scenario Studio with 5-stage Live Prove-Out.

> **Honest Fidelity Tiers:** Not all 107 services share the same runtime depth — core networking/compute/containers/databases run real Docker/Linux engines, 28 services run natively on Floci 2.7.0, and long-tail services (e.g., Neptune, Flink, SWF, Billing/CUR/Pricing) run stateful SQLite control-plane simulations. See the complete breakdown in [docs/architecture.md](./docs/architecture.md).

## Quickstart

```bash
./setup.sh --check      # audit Docker, AWS CLI, kubectl, and Terraform/OpenTofu
./setup.sh              # build images locally & start aws-arena-core on 127.0.0.1
./setup.sh --prebuilt   # pull prebuilt multi-arch images from GHCR instead of building
./setup.sh --status     # inspect container & session resource counts
./setup.sh --stop       # stop active session (pauses persistent sandboxes) & remove core
```

See [docs/quickstart.md](./docs/quickstart.md) for the complete study workflow, CLI setup, Terraform usage, and Scenario Pack format.

- **Arena Portal, Study Guides, Exam Simulator & AI Studio:** `http://localhost:8080`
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
        Internal[":4568 Internal · :4569 IMDSv2 · :5000 ECR"]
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

See [SECURITY.md](./SECURITY.md). `aws-arena` defaults to `ARENA_BIND_ADDR=127.0.0.1` natively, and `setup.sh` publishes all Docker host ports strictly on `127.0.0.1`. **Never expose AWS Arena to the public internet.**

## Verification Suites

```bash
cd backend && go vet ./... && go test -count=1 -race ./...
bash scripts/verify-ui-parity.sh   # Console static parity, tsc, vitest, production build
./scripts/verify-terraform.sh      # hashicorp/aws init -> apply -> plan (0 drift) -> destroy
./scripts/verify-b7.sh             # Backend parity suites (verify-b1..b7.sh)
./scripts/verify-m15.sh            # 62 scenarios Live Prove-Out, Study/FSRS, Exams, Packs
./scripts/verify-m20.sh            # High-impact services E2E (verify-m1..m20.sh)
```

## Contributing & License

See [CONTRIBUTING.md](./CONTRIBUTING.md), [CODE_OF_CONDUCT.md](./CODE_OF_CONDUCT.md), [CHANGELOG.md](./CHANGELOG.md), [LICENSE](./LICENSE), and [NOTICE](./NOTICE).
