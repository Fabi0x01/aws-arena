# AWS Arena

Independent, local-first, open-source cloud simulation platform, Cloudscape Web Console, hands-on certification Arena, FSRS spaced-repetition Study Guides, and Timed Exam Simulator powered by [`floci-io/floci`](https://github.com/floci-io/floci) and a Go control plane.

> **Independence, Trademark & Icon Assets Disclaimer:** AWS Arena is an independent open-source study and local simulation tool. It is **not** affiliated with, sponsored by, or endorsed by Amazon Web Services, Inc. "AWS" and AWS service names are trademarks of Amazon.com, Inc. or its affiliates. The console UI uses the Apache 2.0-licensed [Cloudscape Design System](https://cloudscape.design/). Per **Decision `1a`**, official AWS Architecture Icons (`Icon-package_07312026`, sanitized via `scripts/sync-aws-icons.mjs`) are embedded locally in `apps/console-web/src/icons/aws-official/` for local/private study use. Those official AWS icon SVGs are **not** MIT-licensed and remain subject to AWS Architecture Icons / Trademark Guidelines; if this repository is redistributed publicly as pure open source, replace them with Apache 2.0 fallback icons or remove the embedded bundle.

## Platform Snapshot (M1 – M15 Complete)

| Metric | Count |
| --- | --- |
| Registered Services (`registry/capabilities.yaml`) | **52** |
| Verified API Operations | **951** |
| Cloudscape Web Console Pages | **45** |
| Curated Hands-On Scenarios (`SAA-C03`, `SOA-C02`, `DVA-C02`, `SAP-C02`, `SCS-C02`, `ANS-C01`) | **62** |
| Certification Study Guides (chapters, decision tables, CLI cheatsheets) | **6** |
| FSRS-4.5 Spaced-Repetition Flashcards (SQLite-persisted) | **72** |
| Timed Exam Simulator Questions (server-graded, domain breakdown) | **72** |

## Quickstart

```bash
./setup.sh --check   # audit Docker, AWS CLI, kubectl, and Terraform/OpenTofu
./setup.sh           # build images & start aws-arena-core on 127.0.0.1
./setup.sh --status  # inspect container & session resource counts
./setup.sh --stop    # stop active session & remove aws-arena-core
```

See [docs/quickstart.md](./docs/quickstart.md) for the complete study workflow, CLI setup, Terraform usage, and Scenario Pack format.

- **Arena Portal, Study Guides, Exam Simulator & AI Studio:** `http://localhost:8080`
- **Cloud Console (per session):** `http://<session-id>.console.localhost:8080`
- **AWS API Gateway (`AWS_ENDPOINT_URL`):** `http://127.0.0.1:4566`
- **ECR OCI v2 Registry:** `http://127.0.0.1:5000`
- **Host Ingress (IGW / ALB / APIGW / CloudFront / Lambda URL):** `http://*.ingress.localhost:8080`

## Service Coverage Matrix

| Category | Services | Execution Model |
| --- | --- | --- |
| Identity, Security & Governance | `iam`, `sts`, `organizations`, `controltower`, `kms`, `secretsmanager`, `ssm`, `acm`, `wafv2`, `guardduty`, `config`, `accessanalyzer`, `network-firewall` | Go-authoritative (`iam`, `sts`, `orgs`, `controltower`, `guardduty`, `ssm` Run Command, `wafv2` assoc, `acm` DNS validation, `acm-pca`, `sso-oidc`, `portal.sso`) + `floci` (`config`, `accessanalyzer`, `network-firewall`, `kms`, `secretsmanager`, ...) |
| Compute & Containers | `ec2`, `autoscaling`, `ebs`, `ecr`, `ecs`, `eks`, `lambda` | Go-authoritative + real Docker EC2, `awsvpc` ECS tasks, `kind` EKS clusters, Lambda RIE warm pool (Python/Node/provided) |
| Networking & Edge | `vpc`, `vpce`, `route53`, `elbv2`, `cloudfront`, `apigateway`, `apigatewayv2` | Go-authoritative `vpc-router` (`iptables`, `dnsmasq` private DNS, Transit Gateway hub-and-spoke, blackhole routes, ALB/NLB) + `floci` |
| Storage & Databases | `s3`, `elasticfilesystem`, `backup`, `dynamodb`, `dynamodbstreams`, `rds`, `elasticache`, `dms` | `floci` (`s3`, `backup`, `dynamodb`, `dynamodbstreams`, `dms`) + Go-authoritative `efsmt` Mount Target overlay + VPC TCP proxies for RDS/ElastiCache |
| Messaging & Integration | `sqs`, `sns`, `events`, `scheduler`, `states`, `kinesis`, `firehose`, `cognito-idp`, `cognito-identity`, `appconfigdata` | `floci` + IAM execution role mirroring (`role_sync.go` + `iam:PassRole`) |
| Observability & Auditing | `logs`, `monitoring`, `cloudtrail`, `xray` | `floci` + Go-authoritative SQLite CloudTrail audit log + SVG Metric Charts & X-Ray Service Map |
| Analytics, DevOps & IaC | `glue`, `athena`, `es` (OpenSearch), `codecommit`, `codebuild`, `codepipeline`, `cloudformation` | `floci` (+ optional `floci-duck` DuckDB sidecar for Athena SQL CSV output to S3) + Go-authoritative CodeCommit/CI/CD/CFN |

## Arena Portal & Certification Mastery Features

- **62 Curated Scenarios (`scenarios/m1..m15`):** Deterministic checks (`aws_resource_assert`, `iam_simulate_call`, `vpc_probe`, `lambda_invoke_assert`, `kms_crypto_assert`, `dns_resolve_assert`) covering all 6 tracks.
- **Study Guides & FSRS-4.5 Spaced Repetition:** Track chapters with architecture decision tables, copy-paste CLI cheatsheets, linked hands-on labs, and SQLite-persisted FSRS flashcards (`Again`/`Hard`/`Good`/`Easy`).
- **Timed Exam Simulator:** Server-graded mock exams (`timed` and `practice` modes), live countdown timer, question navigator & flagging, anti-cheat answer withholding until submit, domain score breakdown, and persistent attempt review.
- **AI Scenario Studio & Live Prove-Out:** BYOK (Gemini, OpenAI, Anthropic, OpenAI-compatible) or zero-key `offline-template` generator with 5-stage deterministic Live Prove-Out (`Static Validation → Setup → Broken (FAIL) → Solution → Fixed (PASS)`).
- **Scenario Pack Import/Export:** Portable `aws-arena/pack/v1` JSON/YAML bundles validated strictly against `registry/capabilities.yaml` and the Terraform HCL allowlist, with dry-run validation and curated overwrite protection.
- **Terraform (`hashicorp/aws`) Compatibility:** Verified live `init → apply → plan (0 drift) → destroy` (`scripts/verify-terraform.sh`).

## Architecture Overview

```text
Host CLI / Terraform / Browser
   ├── :8080  Arena Portal SPA (Study Guides, FSRS, Exams, Packs, AI Studio)
   │          + Cloudscape Console SPA (<sid>.console.localhost:8080)
   │          + Edge/Ingress Bridge (*.ingress.localhost:8080)
   ├── :4566  AWS API Gateway (SigV4 + IAM 8-step + SCP + iam:PassRole + role_sync)
   │          ├── Go-authoritative control plane (IAM, STS, Orgs, CT, EC2/VPC/TGW, Route 53,
   │          │   ELBv2, ASG, WAFv2 assoc, EFS MT, Lambda, ECR, ECS, EKS, CloudTrail)
   │          └── Single per-session Floci container (native 12-digit multi-account/multi-region isolation; S3, KMS, DDB, SQS, SNS, Config, Backup, DMS, ...) + optional floci-duck Athena sidecar
   ├── :4568  Internal VPC / EKS TokenReview / ECS Task Creds listener
   ├── :4569  IMDSv2 metadata service
   └── :5000  Embedded ECR OCI v2 Registry
```

## Security Model

See [SECURITY.md](./SECURITY.md). All control-plane ports bind strictly to `127.0.0.1`. **Never expose AWS Arena to the public internet.**

## Verification Suites

```bash
cd backend && go test -count=1 -race ./...
./scripts/verify-m1.sh   # Core Infra, IAM/STS, VPC/NACL/SG/VPCE, S3, KMS
./scripts/verify-m2.sh   # Multi-Account Organizations & Control Tower
./scripts/verify-m3.sh   # Serverless, Edge, Streaming & Managed Data
./scripts/verify-m4.sh   # ECR OCI v2, ECS awsvpc, EKS kind + TokenReview
./scripts/verify-m5.sh   # 30 scenarios, AI Studio, Terraform v1.5.7
./scripts/verify-m6.sh   # Console Icons, Multi-Region BFF, Global Search
./scripts/verify-m7.sh   # Compute, Networking & Storage Parity
./scripts/verify-m8.sh   # Identity, Security & Governance Parity
./scripts/verify-m9.sh   # Serverless, APIs & Edge Parity
./scripts/verify-m10.sh  # Databases, Messaging, Streaming & Orchestration
./scripts/verify-m11.sh  # Containers & Kubernetes Parity
./scripts/verify-m12.sh  # Observability, Auditing & Compliance
./scripts/verify-m13.sh  # Route 53, ACM, WAFv2, ASG & Transit Gateway
./scripts/verify-m14.sh  # Glue, Athena, OpenSearch, DevOps, Backup, EFS, CFN
./scripts/verify-m15.sh  # 62 scenarios Live Prove-Out, Study/FSRS, Exams, Packs
./scripts/verify-terraform.sh
```

## Contributing & License

See [CONTRIBUTING.md](./CONTRIBUTING.md), [CHANGELOG.md](./CHANGELOG.md), [LICENSE](./LICENSE), and [NOTICE](./NOTICE).
