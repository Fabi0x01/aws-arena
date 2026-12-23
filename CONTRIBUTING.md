# Contributing to AWS Arena

Thank you for contributing to **AWS Arena**!

## Development Prerequisites

- Docker (OrbStack, Docker Desktop, Colima, or Linux Docker Engine)
- Go `1.26+`
- Node.js `22+` (or `docker run --rm node:22-alpine`)
- AWS CLI v2 (optional, for E2E verification)
- `kubectl`, `kind`, and `terraform`/`tofu` (optional, for EKS & Terraform suites)

## Verification Workflow

```bash
# 1. Go control plane & race detector
cd backend && go test -count=1 -race ./...

# 2. Frontend typecheck, unit tests & production builds
# (For console-web inside Docker, mount the repo root so M16IconsAndTheme.test.tsx can import scripts/sync-aws-icons.mjs)
cd apps/arena-web && npx tsc --noEmit && npx vitest run && npm run build
bash scripts/verify-ui-parity.sh

# 3. End-to-end milestone & compatibility scripts
./scripts/verify-terraform.sh
./scripts/verify-b7.sh
./scripts/verify-m15.sh
./scripts/verify-m5.sh
./scripts/verify-m4.sh
./scripts/verify-m3.sh
./scripts/verify-m2.sh
./scripts/verify-m1.sh
```

## Adding a Curated Scenario

1. Create a YAML file under `scenarios/` with unique slug `id`, `cert_tracks`, `estimated_minutes`, `setup_steps`, `solution_steps`, and deterministic `checks`.
2. Ensure every `aws.call` operation is listed as `verified: true` in `registry/capabilities.yaml`.
3. Validate statically with `go test ./internal/arena -run TestAllCuratedScenariosValid62` and run Live Prove-Out via `POST /api/arena/studio/proveout`.

## Legal & Branding

- Do **not** commit copyrighted certification exam questions, dumps, or raw unsanitized brand assets.
- Official AWS Architecture Icons embedded under `apps/console-web/src/icons/aws-official/` are synced strictly through `scripts/sync-aws-icons.mjs` (allowlist SVG sanitizer) and remain outside the MIT license (see [NOTICE](./NOTICE)).
- Use Apache 2.0 Cloudscape Design System components (`@cloudscape-design/components`).
