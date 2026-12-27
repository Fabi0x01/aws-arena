# AWS Arena Quickstart Guide

## 1. Prerequisites & Startup

**Only Docker is required** to run AWS Arena (AWS CLI v2, `kubectl`, and Terraform/OpenTofu are optional for host CLI, EKS, and IaC workflows).

- **Recommended resources:** ~8 GB RAM for core labs (12–16 GB RAM if running EKS `kind` clusters or OpenSearch containers) and ~5–8 GB free disk space for Docker images.
- **First run:** Building all runtime images locally takes a few minutes.

```bash
git clone https://github.com/Fabi0x01/aws-arena.git
cd aws-arena

./setup.sh --check      # verify Docker, AWS CLI v2, kubectl, Terraform/OpenTofu
./setup.sh              # build images locally and start aws-arena-core
```

> **Prebuilt images:** Once a `v*` release tag is published to GHCR, you can skip local builds with `./setup.sh --prebuilt` (or override `ARENA_IMAGE_REGISTRY` / `ARENA_IMAGE_TAG=edge`; see [configuration.md](./configuration.md)). Until then, use `./setup.sh` to build locally.

Stop and clean up at any time:

```bash
./setup.sh --stop
```

All published host ports bind exclusively to `127.0.0.1` (`:8080` Portal/Console/Ingress, `:8443` Ingress TLS, `:4566` AWS API Gateway HTTP, `:4567` AWS API Gateway HTTPS, `:5000` ECR OCI v2). Internal listeners (`:4568` VPC/EKS/ECS, `:4569` IMDSv2, `:1025` SES SMTP, `:1883` IoT MQTT) stay inside the `aws-arena-mgmt` Docker network. Use **Persistent Sandboxes** in the Arena Portal to pause/resume long-running labs and take state **Snapshots** across restarts.

## 2. Recommended Certification Study Loop

1. **Read the Study Guide** (`http://localhost:8080` → **Study Guides & FSRS** → *Study Guides*): pick your target track (`SAA-C03`, `SOA-C03` CloudOps, `DVA-C03`, `SAP-C03`, `SCS-C03`, or `ANS-C01`), review the domain weights, Architecture Decision Table, and CLI cheatsheet. Legacy codes (`SOA-C02`, `DVA-C02`, `SAP-C02`, `SCS-C02`) alias automatically.
2. **Drill Daily FSRS Flashcards** (*Daily FSRS Queue*): reveal answers and rate honestly (`Again`, `Hard`, `Good`, `Easy`). Review schedules persist in SQLite (`fsrs_cards` & `fsrs_review_logs`).
3. **Solve Guided & Troubleshooting Labs** (**Scenario Bank**): select your target certification track first (each track has at least 20 labs out of 80 total — or click **Browse All Labs**), launch a lab, open the per-session Cloud Console (`http://<session-id>.console.localhost:8080`) or copy the `CLI Environment` block, fix or build the required state, then click **Check**.
4. **Take a Practice Quiz Set** (**Exam Simulator**): choose your certification track and pick one of the **4 disjoint 12-question practice sets** (`Exam 1`–`Exam 4`) or `All Variants (Mixed)` (288 original questions total). Option order is shuffled per attempt and answers are withheld server-side until submission. Note that these are 12-question practice quizzes (not full 65-question / 130-minute AWS exams).

## 3. Using the AWS CLI, HTTPS & Terraform

Every running session provides copy-paste credentials in the Arena Portal:

```bash
export AWS_ENDPOINT_URL=http://127.0.0.1:4566
export AWS_DEFAULT_REGION=us-east-1
export AWS_ACCESS_KEY_ID=<session-key>
export AWS_SECRET_ACCESS_KEY=<session-secret>

aws ec2 describe-vpcs
aws route53 list-hosted-zones
```

### HTTPS & Local CA Trust (`:4567` and `:8443`)

AWS Arena generates a local Certificate Authority in `./data/tls/ca.pem` (also served at `http://127.0.0.1:8080/api/arena/ca.pem`). Pass it to AWS CLI, SDKs, or `curl` when using HTTPS endpoints:

```bash
# Download the CA certificate if you don't read ./data/tls/ca.pem directly
curl -fsS http://127.0.0.1:8080/api/arena/ca.pem -o /tmp/arena-ca.pem

# AWS CLI / SDKs against HTTPS Gateway (:4567)
export AWS_ENDPOINT_URL=https://127.0.0.1:4567
export AWS_CA_BUNDLE=/tmp/arena-ca.pem
aws sts get-caller-identity

# curl against HTTPS Edge Ingress (:8443)
curl --cacert /tmp/arena-ca.pem https://127.0.0.1:8443/
```

### Terraform / OpenTofu

A verified `hashicorp/aws` provider example lives in [`docs/terraform-example/main.tf`](./terraform-example/main.tf):

```bash
cd docs/terraform-example
export TF_VAR_endpoint_url=http://127.0.0.1:4566
export TF_VAR_access_key=<session-key>
export TF_VAR_secret_key=<session-secret>

terraform init
terraform apply
terraform plan -detailed-exitcode   # expects 0 drift
terraform destroy
```

You can also run `./scripts/verify-terraform.sh` against a running `aws-arena-core` (note: this resets the active session).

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

Imported scenarios are validated strictly against `registry/capabilities.yaml` and the Terraform HCL allowlist, cannot overwrite curated scenarios, and default to `proveout_status: unverified`. See [scenarios.md](./scenarios.md) for the full YAML schema, check types, and pack guardrails.

## 5. Scenario Validation & Live Prove-Out

Every custom or contributed scenario can be validated via the 5-stage **Live Prove-Out** endpoint (`POST /api/arena/studio/proveout`) to verify the lab deterministically transitions from `FAIL` (broken) to `PASS` (fixed). *(The AI Scenario Studio tab is currently hidden from the default Arena Portal UI while the backend generator and prove-out endpoints remain available over HTTP.)*

## 6. Troubleshooting & FAQ

- **macOS port `5000` already in use:** macOS *AirPlay Receiver* listens on TCP `5000` by default and can block the embedded ECR registry. Disable it in *System Settings → General → AirDrop & Handoff → AirPlay Receiver* and re-run `./setup.sh`.
- **`*.localhost` subdomains not resolving:** `<session-id>.console.localhost` and `*.ingress.localhost` resolve natively to `127.0.0.1` in Chrome, Edge, and Safari on macOS/Windows. On some Linux systems, Firefox profiles, or corporate VPNs, verify local DNS resolution to `127.0.0.1` or test ingress endpoints with `curl --resolve <host>:8080:127.0.0.1`.
- **Supported Docker runtimes:** OrbStack, Docker Desktop, Colima, native Linux Docker Engine, and WSL2. Check which context is active with `./setup.sh --check`.
- **Diagnostics:** Run `./setup.sh --status`, inspect `docker logs aws-arena-core`, or verify Floci and Capability Registry health with `docker exec aws-arena-core aws-arena doctor`.
- **Clean restart / leftover resources:** Run `./setup.sh --stop`. Ephemeral sessions are removed; Persistent Sandboxes are paused and preserved on disk.
