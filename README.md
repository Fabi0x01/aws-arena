# AWS Arena

Independent, local-first, open-source cloud simulation platform, Cloudscape Web Console, and hands-on certification/troubleshooting Arena powered by [`aws/aws-emulator`](https://github.com/aws/aws-emulator) and a Go control plane.

> **Independence & Trademark Disclaimer:** AWS Arena is an independent open-source study and local simulation tool. It is **not** affiliated with, sponsored by, or endorsed by Amazon Web Services, Inc. "AWS" and AWS service names are trademarks of Amazon.com, Inc. or its affiliates. The console UI legally uses the Apache 2.0-licensed [Cloudscape Design System](https://cloudscape.design/) with independent branding and no AWS logos or official brand assets.

## Quickstart

```bash
./setup.sh --check   # audit Docker, AWS CLI, kubectl, and Terraform/OpenTofu
./setup.sh           # build images & start aws-arena-core on 127.0.0.1
./setup.sh --status  # inspect container & session resource counts
./setup.sh --stop    # stop active session & remove aws-arena-core
```

- **Arena Portal & AI Scenario Studio:** `http://localhost:8080`
- **Cloud Console (per session):** `http://<session-id>.console.localhost:8080`
- **AWS API Gateway (`AWS_ENDPOINT_URL`):** `http://127.0.0.1:4566`
- **ECR OCI v2 Registry:** `http://127.0.0.1:5000`
- **Host Ingress (IGW path):** `http://<public-ip-dashed>.ingress.localhost:8080`

## Delivered Milestones (M1 – M5)

- **M1 — Foundation, Security & Core Infra:** Go control plane (`aws-arena-core`), hardened `aws/aws-emulator` sidecar, Capability Registry (`registry/capabilities.yaml`), Go-authoritative IAM/STS (8-step evaluation order), VPC/NACLs/SGs/VPCEs (`s3`, `kms`, `sts`), unprivileged AL2023/Ubuntu EC2 + EBS + IMDSv2 + `xterm.js`, S3 & KMS.
- **M2 — Multi-Account & Governance:** Lazy per-account `aws/aws-emulator` orchestrator, Go-authoritative Organizations (24 ops, multi-level SCP intersection) & Control Tower (Landing Zone, Account Factory, preventive & detective guardrails), Console Account Switcher (`sts:AssumeRole`).
- **M3 — Serverless, Edge, Streaming & Managed Data:** Multi-language Lambda RIE warm pool (Python 3.12, Node.js 22, `provided.al2023`), Go-authoritative ELBv2 (ALB/NLB + active health checks), RDS/ElastiCache VPC TCP proxies, Edge Bridge (`*.apigw` / `*.cf.ingress.localhost`), gated SSM Session Manager, CloudTrail audit, DynamoDB, SQS, SNS, EventBridge, Step Functions, Kinesis, Cognito, Secrets Manager, SSM, CloudWatch/Logs.
- **M3.5 — AWS-like Console UX Refresh:** Cloudscape AWS-style global header, Services Mega-Menu w/ pinning, `Alt+S` search, CloudShell bottom drawer, per-service `SideNavigation`, full CRUD parity across M1–M3 services.
- **M4 — Containers & Kubernetes:** Go-authoritative ECR + embedded OCI v2 registry on `:5000` (`ecr.api`/`ecr.dkr` VPCEs, repo policies, `IMMUTABLE` tags), ECS `awsvpc` Docker task runner (`executionRoleArn`, `taskRoleArn` `ASIA` creds, ALB IP targets, CW Logs), EKS REST-JSON + real `kind` clusters + IAM TokenReview webhook (`aws eks get-token`) + RBAC sync.
- **M5 — Full Arena, AI Scenario Studio & Terraform Compatibility:**
  - **30 curated scenarios** tagged across `SAA-C03`, `SOA-C02`, `DVA-C02`, `SAP-C02`, `SCS-C02`, and `ANS-C01` with progress tracking in SQLite (`scenario_runs`).
  - **AI Scenario Studio (BYOK + Offline Template):** supports Gemini, OpenAI, Anthropic, OpenAI-compatible endpoints (keys never stored), and zero-key offline blueprints with auto-repair retries.
  - **5-Stage Live Prove-Out Engine:** `Static Validation → Setup → Broken State (FAIL) → Solution → Fixed State (PASS)` verifying every scenario deterministically.
  - **Terraform (`hashicorp/aws`) Setup Driver & Compatibility Suite:** EC2 filters/tags/attributes + IAM read/list/policy-version operations validated with live `init → apply → plan (0 drift) → destroy` (`scripts/verify-terraform.sh`).

## Security Model

See [SECURITY.md](./SECURITY.md). All control-plane ports bind strictly to `127.0.0.1`. **Never expose AWS Arena to the public internet.**

## Verification

```bash
cd backend && go test -count=1 -race ./...
./scripts/verify-m1.sh
./scripts/verify-m2.sh
./scripts/verify-m3.sh
./scripts/verify-m4.sh
./scripts/verify-m5.sh
./scripts/verify-terraform.sh
```

## Contributing & License

See [CONTRIBUTING.md](./CONTRIBUTING.md). Licensed under MIT — see [LICENSE](./LICENSE) and [NOTICE](./NOTICE).
