# AWS Arena Quickstart Guide

## 1. Prerequisites & Startup

```bash
./setup.sh --check      # verify Docker, AWS CLI v2, kubectl, Terraform/OpenTofu
./setup.sh              # build images locally and start aws-arena-core
./setup.sh --prebuilt   # pull prebuilt multi-arch images from GHCR (faster startup)
```

Stop and clean up at any time:

```bash
./setup.sh --stop
```

All ports bind exclusively to `127.0.0.1` (`:8080` Portal/Console/Ingress, `:8443` Ingress TLS, `:4566` AWS API Gateway HTTP, `:4567` AWS API Gateway HTTPS, `:4568` Internal VPC/EKS/ECS, `:4569` IMDSv2, `:5000` ECR OCI v2). Use **Persistent Sandboxes** in the Arena Portal to pause/resume long-running labs and take state **Snapshots** across restarts.

## 2. Recommended Certification Study Loop

1. **Read the Study Guide** (`http://localhost:8080` → **Study Guides & FSRS** → *Study Guides*): pick your target track (`SAA-C03`, `SOA-C02`, `DVA-C02`, `SAP-C02`, `SCS-C02`, or `ANS-C01`), review the domain weights, Architecture Decision Table, and CLI cheatsheet.
2. **Drill Daily FSRS Flashcards** (*Daily FSRS Queue*): reveal answers and rate honestly (`Again`, `Hard`, `Good`, `Easy`). Review schedules persist in SQLite (`fsrs_cards` & `fsrs_review_logs`).
3. **Solve Hands-On Broken Labs** (**Scenario Bank**): launch any of the 62 curated labs. Open the per-session Cloud Console (`http://<session-id>.console.localhost:8080`) or copy the `CLI Environment` block, diagnose and fix the issue, then click **Check**.
4. **Take a Timed Mock Exam** (**Exam Simulator**): start a timed or practice mock exam. Answers are withheld server-side until submission. After submitting, review domain breakdowns, explanations, and jump directly into linked labs for missed questions.

## 3. Using the AWS CLI & Terraform

Every running session provides copy-paste credentials in the Arena Portal:

```bash
export AWS_ENDPOINT_URL=http://127.0.0.1:4566
export AWS_DEFAULT_REGION=us-east-1
export AWS_ACCESS_KEY_ID=<session-key>
export AWS_SECRET_ACCESS_KEY=<session-secret>

aws ec2 describe-vpcs
aws route53 list-hosted-zones
```

A verified `hashicorp/aws` provider example lives in [`docs/terraform-example/main.tf`](./terraform-example/main.tf). Run `./scripts/verify-terraform.sh` to validate `init → apply → plan (0 drift) → destroy`.

## 4. Scenario Packs (`aws-arena/pack/v1`)

Export and import custom or AI Studio scenario bundles in the **Import / Export Packs** tab or via HTTP:

```bash
# Export curated ANS-C01 scenarios as YAML
curl -fsS "http://127.0.0.1:8080/api/arena/packs/export?scope=curated&track=ANS-C01&format=yaml" -o ans-pack.yaml

# Dry-run validate a pack before importing
curl -fsS -X POST http://127.0.0.1:8080/api/arena/packs/import \
  -H 'Content-Type: application/json' \
  -d '{"format":"yaml","content":"...","dry_run":true}'
```

Imported scenarios are validated strictly against `registry/capabilities.yaml` and the Terraform HCL allowlist, cannot overwrite curated scenarios, and default to `proveout_status: unverified`.

## 5. AI Scenario Studio

Generate new custom labs using Gemini, OpenAI, Anthropic, any OpenAI-compatible endpoint (BYOK — keys are never stored), or `offline-template` with zero API key. Run the 5-stage **Live Prove-Out** before saving to verify the lab deterministically transitions from `FAIL` (broken) to `PASS` (fixed).
