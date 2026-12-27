# Contributing to AWS Arena

Thank you for contributing to **AWS Arena**!

## Development Prerequisites

- Docker (OrbStack, Docker Desktop, Colima, WSL2, or Linux Docker Engine)
- Go `1.26+`
- Node.js `22+` (or `docker run --rm node:22-alpine`)
- AWS CLI v2 (optional, for E2E verification)
- `kubectl`, `kind`, and `terraform`/`tofu` (optional, for EKS & Terraform suites)

## Repository Layout

| Path | Description |
| --- | --- |
| `backend/` | Go control plane (`cmd/aws-arena`, `cmd/vpc-agent`), IAM/SCP/RCP gateway, service handlers, SQLite store, and Arena engine |
| `apps/console-web/` | Cloudscape Web Console SPA (80 AWS service pages + Home, Access Portal, Settings) |
| `apps/arena-web/` | Arena Portal SPA (certification-first Scenario Bank, Study Guides, FSRS flashcards, 4-variant Exam Simulator, Pack Import/Export) |
| `runtime/` | Dockerfiles and init scripts for `vpc-router`, `ec2-al2023`, `ec2-ubuntu`, `cloudshell`, and `lambda-runtime` |
| `registry/` | Machine-readable Capability Registry (`capabilities.yaml`) |
| `scenarios/` | Curated hands-on troubleshooting labs (YAML) |
| `scripts/` | Verification suites (`verify-*.sh`), UI parity gate, and icon sync (`sync-aws-icons.mjs`) |
| `docs/` | Architecture, Quickstart, Configuration, Scenario Spec, and Terraform example |

## Local Development Loop

To iterate on the Go backend or frontend UIs without rebuilding Docker images on every change:

```bash
# 1. Build frontends (or run `npx vite build --watch` while iterating)
(cd apps/arena-web && npm ci && npm run build)
(cd apps/console-web && npm ci && npm run build)

# 2. Run the Go control plane natively (binds to 127.0.0.1 by default)
cd backend
ARENA_REGISTRY_PATH=../registry/capabilities.yaml \
ARENA_SCENARIOS_DIR=../scenarios \
ARENA_WEB_DIST=../apps/arena-web/dist \
CONSOLE_WEB_DIST=../apps/console-web/dist \
ARENA_DB_PATH=../data/aws_arena.db \
go run ./cmd/aws-arena serve
```

> **Note:** Full VPC router, EC2, Lambda RIE, ECS, and `kind` EKS networking tests require `aws-arena-core` inside the `aws-arena-mgmt` Docker network — run `./setup.sh` to validate those end-to-end. See [docs/configuration.md](./docs/configuration.md) for all `ARENA_*` variables.

## Adding or Extending an AWS Service

1. Register the service and its operations in `registry/capabilities.yaml` with the accurate `tier` (`docker-dataplane`, `emulator-native-dataplane`, or `go-authoritative`) and `verified` flag.
2. Implement or update the handler under `backend/internal/<service>/` and wire it into `backend/cmd/aws-arena/main.go`.
3. Add or update the corresponding BFF route in `backend/internal/bff/` and the Cloudscape page under `apps/console-web/src/pages/` using `useAwsCollection`, `AwsInfoLink`, and a matching topic in `apps/console-web/src/helpContent.ts`.
4. Update [docs/architecture.md](./docs/architecture.md) if a service is added or changes tier.
5. Run the offline verification workflow below before opening a PR.

## Verification Workflow

### Offline / Unit & Parity Checks (safe to run without Docker)

```bash
# 1. Go control plane & race detector
cd backend && go vet ./... && go test -count=1 -race ./...

# 2. Frontend typecheck, unit tests & production builds
# (For console-web inside Docker, mount the repo root so M16IconsAndTheme.test.tsx can import scripts/sync-aws-icons.mjs)
(cd apps/arena-web && npm ci && npx tsc --noEmit && npx vitest run && npm run build)
(cd apps/console-web && npm ci)
bash scripts/verify-ui-parity.sh

# 3. Combined UI parity + Go build & unit tests
./scripts/verify-b7.sh
```

### Live E2E Suites

> **Warning:** These scripts require a running `aws-arena-core` container (`./setup.sh`) and **stop or reset the active session**. `verify-m15.sh` also resets flashcard `fc-saa-01`, and `verify-m1.sh` rebuilds and removes `aws-arena-core` on exit.

```bash
./scripts/verify-terraform.sh
./scripts/verify-all-scenarios.sh
./scripts/verify-m15.sh
./scripts/verify-m20.sh
./scripts/verify-m1.sh   # and verify-m2.sh .. verify-m14.sh
```

## Adding a Curated Scenario

1. Follow the full YAML schema and check specification in [docs/scenarios.md](./docs/scenarios.md).
2. Create a YAML file under `scenarios/` with unique slug `id`, `cert_tracks`, `estimated_minutes`, `setup_steps` (or `terraform_hcl`), `solution_steps`, and deterministic `checks`.
3. Ensure every `aws.call` operation is listed as `verified: true` in `registry/capabilities.yaml`.
4. Validate statically with `cd backend && go test ./internal/arena -run TestAllCuratedScenariosValid` (checks all 80 scenarios and ≥ 20 per track) and run 5-stage Live Prove-Out via `POST /api/arena/studio/proveout`.

## Legal & Branding

- Do **not** commit copyrighted certification exam questions, dumps, or raw unsanitized brand assets.
- Official AWS Architecture Icons embedded under `apps/console-web/src/icons/aws-official/` are synced strictly through `scripts/sync-aws-icons.mjs` (allowlist SVG sanitizer) and remain outside the MIT license (see [NOTICE](./NOTICE)).
- Use Apache 2.0 Cloudscape Design System components (`@cloudscape-design/components`).
