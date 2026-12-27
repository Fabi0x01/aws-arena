# Security Policy

## Threat Model & Local-Only Scope

AWS Arena is designed **strictly for local single-user study and troubleshooting** on `127.0.0.1`:

- **Do NOT expose** ports `8080`, `8443`, `4566`, `4567`, `4568`, `4569`, `5000`, `1025` (SES SMTP), or `1883` (IoT MQTT) to the public internet or place an unauthenticated reverse proxy in front of them.
- `ARENA_BIND_ADDR` defaults to `127.0.0.1` when running `aws-arena` natively on a host (including the HTTP, TLS, internal, IMDSv2, ECR, SES SMTP `:1025`, and IoT MQTT `:1883` listeners). Inside the container image (`Dockerfile`), `ARENA_BIND_ADDR=0.0.0.0` is set for Docker networking while `setup.sh` publishes only `8080`, `8443`, `4566`, `4567`, and `5000` exclusively on `127.0.0.1` (`1025`, `1883`, `4568`, and `4569` remain internal to the `aws-arena-mgmt` Docker network).
- `aws-arena-core` mounts `/var/run/docker.sock` to orchestrate VPC routers, EC2 containers, Lambda RIE pools, ECS tasks, and `kind` clusters.
- Hardening controls enforced by default:
  - `floci/floci:2.7.0` runs with `--cap-drop ALL --security-opt no-new-privileges --read-only` (ephemeral mode bypasses entrypoint directly to `/app/application` with tmpfs `/app/data`; persistent mode adds only `SETUID`/`SETGID`/`CHOWN`/`DAC_OVERRIDE`/`SYS_CHROOT` for `chroot`/`gosu` and volume ownership setup) and local-only IAM/gateway enforcement in front of it.
  - EC2 and ECS task containers run unprivileged (`--cap-drop ALL`, no Docker socket).
  - Air-gapped session toggle detaches internet egress bridges from VPC routers.
  - BYOK LLM API keys in AI Scenario Studio are never persisted or logged.
  - Terraform scenario setup validates HCL via a strict allowlist (only `variable`, `locals`, `output`, and `aws_*` `resource`/`data` blocks), rejects modules, providers, `terraform`/`backend`/`cloud` blocks, provisioners, and filesystem/template functions — **including inside unescaped heredoc `${...}` interpolations and `%{...}` directives** — and runs with a scrubbed environment (`-backend=false -get=false`).
  - Scenario `ec2.exec` steps execute shell commands inside the active session's unprivileged EC2 containers (never on the host, with account and running-state verification and POSIX escaping of `{{var}}` values). Review untrusted custom YAML before importing or running Live Prove-Out.
  - EKS TokenReview webhooks authenticate with per-cluster secrets and return IAM exec-plugin kubeconfigs (never static admin certs/keys).

## Supported Versions

Security fixes are applied to the latest `main` branch and to the latest tagged release once published. Older commits and untagged builds are not supported.

## Reporting a Vulnerability

Please report security issues privately via GitHub Security Advisories on `Fabi0x01/aws-arena` instead of opening a public issue.

- **Expected triage:** Initial acknowledgment within 72 hours.
- **Coordinated disclosure:** Please allow time for a fix and advisory to be prepared before disclosing details publicly.
