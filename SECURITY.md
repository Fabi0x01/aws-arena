# Security Policy

## Threat Model & Local-Only Scope

AWS Arena is designed **strictly for local single-user study and troubleshooting** on `127.0.0.1`:

- **Do NOT expose** ports `8080`, `8443`, `4566`, `4567`, `4568`, `4569`, `5000`, `1025` (SES SMTP), or `1883` (IoT MQTT) to the public internet or place an unauthenticated reverse proxy in front of them.
- `ARENA_BIND_ADDR` defaults to `127.0.0.1` when running `aws-arena` natively on a host (including the HTTP, TLS, internal, IMDSv2, ECR, SES SMTP `:1025`, and IoT MQTT `:1883` listeners). Inside the container image (`Dockerfile`), `ARENA_BIND_ADDR=0.0.0.0` is set for Docker networking while `setup.sh` publishes only `8080`, `8443`, `4566`, `4567`, and `5000` exclusively on `127.0.0.1` (`1025`, `1883`, `4568`, and `4569` remain internal to the `aws-arena-mgmt` Docker network).
- `aws-arena-core` mounts `/var/run/docker.sock` to orchestrate VPC routers, EC2 containers, Lambda RIE pools, ECS tasks, and `kind` clusters.
- Hardening controls enforced by default:
  - **Browser CSRF & DNS-rebinding guards (`internal/localguard`):** `/api/arena/*` requires loopback `Host` (`localhost`, `127.0.0.1`, `::1`), matching `Origin`/`Sec-Fetch-Site`, and `application/json` on non-empty mutating requests; `/api/console/*` enforces matching `*.console.localhost` `Host`/`Origin`/`Sec-Fetch-Site`; CodeCommit `/git/*` rejects browser `Origin` and cross-site requests and allows only local or `aws-arena-core` hosts.
  - **Fail-closed federation & SigV4:** `sso-oidc`/`portal.sso` require a valid, unexpired `x-amz-sso_bearer_token` and never emit placeholder `ASIA` credentials; Cognito `GetCredentialsForIdentity` enforces `AllowUnauthenticatedIdentities` and configured provider names with non-empty tokens; header-signed SigV4 requests require `host` (and `x-amz-date` when sent) in `SignedHeaders` and reject timestamps skewed beyond ±15 minutes.
  - **Sandboxed execution runners:** `floci/floci:2.7.0` runs with `--cap-drop ALL --security-opt no-new-privileges --read-only` (ephemeral mode bypasses entrypoint directly to `/app/application` with tmpfs `/app/data`; persistent mode adds only `SETUID`/`SETGID`/`CHOWN`/`DAC_OVERRIDE`/`SYS_CHROOT` for `chroot`/`gosu` and volume ownership setup). EC2, ECS, **CodeBuild**, **Glue**, and **Batch** containers run with `--cap-drop ALL --security-opt no-new-privileges` and `PidsLimit` (Glue also uses read-only rootfs, tmpfs `/tmp`, memory/CPU caps, and a 2-minute timeout; CodeBuild has no host `sh -c` fallback, a 5-minute timeout, and `Lstat`/symlink containment checks on S3 artifact uploads).
  - **Privileged `kind` disclosure:** Running EKS labs launches Kubernetes-in-Docker (`kind`) control-plane nodes, which require Docker privileged mode internally. Only enable/run EKS labs on trusted local machines.
  - **AppSync HTTP data-source SSRF guard:** Outbound HTTP resolvers block link-local/metadata IPs (`169.254.0.0/16`, `fe80::/10`, `fd00:ec2::254`), Arena control-plane loopback ports (`8080`, `8443`, `4566`–`4569`, `5000`, `1025`, `1883`), and arbitrary external hosts by default (unless `ARENA_APPSYNC_ALLOW_EXTERNAL_HTTP=1` is explicitly set).
  - Air-gapped session toggle detaches internet egress bridges from VPC routers.
  - SQLite data directories are created with mode `0700`.
  - BYOK LLM API keys in AI Scenario Studio are never persisted or logged.
  - Terraform scenario setup validates HCL via a strict allowlist (only `variable`, `locals`, `output`, and `aws_*` `resource`/`data` blocks), rejects modules, providers, `terraform`/`backend`/`cloud` blocks, provisioners, host-file attributes (`aws_s3_object.source`, `aws_lambda_function.filename`, `source_code_file`), and filesystem/template functions — **including inside unescaped heredoc `${...}` interpolations and `%{...}` directives** — and runs with a scrubbed environment (`-backend=false -get=false`).
  - Scenario `lambda` steps support inline `CodeText` (packaged into a zip inside the Lambda RIE container, never executed on the host). Scenario `ec2.exec` steps target unprivileged EC2 containers with POSIX escaping of `{{var}}` values. Review untrusted custom YAML before importing or running Live Prove-Out.
  - EKS TokenReview webhooks authenticate with per-cluster secrets and return IAM exec-plugin kubeconfigs (never static admin certs/keys).

## Supported Versions

Security fixes are applied to the latest `main` branch and to the latest tagged release once published. Older commits and untagged builds are not supported.

## Reporting a Vulnerability

Please report security issues privately via GitHub Security Advisories on `Fabi0x01/aws-arena` instead of opening a public issue.

- **Expected triage:** Initial acknowledgment within 72 hours.
- **Coordinated disclosure:** Please allow time for a fix and advisory to be prepared before disclosing details publicly.
