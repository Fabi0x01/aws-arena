# Security Policy

## Threat Model & Local-Only Scope

AWS Arena is designed **strictly for local single-user study and troubleshooting** on `127.0.0.1`:

- **Do NOT expose** ports `8080`, `4566`, `4568`, `4569`, or `5000` to the public internet or place an unauthenticated reverse proxy in front of them.
- `aws-arena-core` mounts `/var/run/docker.sock` to orchestrate VPC routers, EC2 containers, Lambda RIE pools, ECS tasks, and `kind` clusters.
- Hardening controls enforced by default:
  - `aws/aws-emulator` runs with `--cap-drop ALL --security-opt no-new-privileges --read-only` and telemetry disabled (`EMULATOR_TELEMETRY=off`).
  - EC2 and ECS task containers run unprivileged (`--cap-drop ALL`, no Docker socket).
  - Air-gapped session toggle detaches internet egress bridges from VPC routers.
  - BYOK LLM API keys in AI Scenario Studio are never persisted or logged.
  - Terraform scenario setup validates HCL to block `local-exec`/`remote-exec`/`file` provisioners, `external`/`http` data sources, and non-AWS providers.
  - EKS TokenReview webhooks authenticate with per-cluster secrets and return IAM exec-plugin kubeconfigs (never static admin certs/keys).

## Reporting a Vulnerability

Please report security issues privately via GitHub Security Advisories on `Fabi0x01/aws-arena` instead of opening a public issue.
