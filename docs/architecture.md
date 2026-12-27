# AWS Arena Architecture

AWS Arena is a local-first cloud simulation platform combining a **Go control plane**, **real Linux/Docker data planes**, **[`floci-io/floci`](https://github.com/floci-io/floci)** (`2.7.0`), a **Cloudscape Web Console** (80 AWS service pages), and an **Arena Portal** for hands-on troubleshooting, FSRS-4.5 spaced repetition, and timed certification mock exams.

## System Topology

```mermaid
flowchart TB
    User["Host CLI / AWS SDK / Terraform / Browser"]

    subgraph Core["aws-arena-core (127.0.0.1 published)"]
        Portal[":8080 / :8443 TLS<br/>Arena Portal · Cloudscape Console · Edge Ingress"]
        Gateway[":4566 / :4567 TLS<br/>AWS API Gateway (SigV4 + 8-step IAM/SCP/RCP)"]
        Internal[":4568 Internal Listener<br/>VPC / EKS TokenReview / ECS Task Creds"]
        IMDS[":4569 IMDSv2 Service"]
        ECR[":5000 ECR OCI v2 Registry"]
        GoCP["Go-Authoritative Control Plane (67 services)<br/>SQLite WAL + CloudTrail Audit + Event Broker"]
    end

    subgraph FlociLayer["Per-Session Emulator Sidecar"]
        Floci["floci/floci:2.7.0<br/>(28 native data-plane services,<br/>multi-account & multi-region)"]
        Duck["floci/floci-duck:1.2.0<br/>(Optional Athena SQL / DuckDB)"]
    end

    subgraph DockerDP["Per-Session Docker / Linux Data Plane"]
        Router["vpc-router<br/>nftables SG/NACL · TGW L3 · dnsmasq · vpc-agent"]
        EC2["EC2 Containers (AL2023 / Ubuntu)<br/>Unprivileged · EBS · SSM xterm.js"]
        Lambda["Lambda RIE Warm Pool<br/>Python / Node / custom bootstrap"]
        ECS["ECS awsvpc Tasks"]
        EKS["EKS kind Clusters<br/>IAM TokenReview RBAC"]
        Data["On-Demand Engines<br/>RDS Postgres/MySQL · Valkey · OpenSearch"]
        Shell["CloudShell (AL2023)<br/>AWS CLI v2 · kubectl · Terraform"]
    end

    User --> Portal
    User --> Gateway
    User --> ECR
    Portal --> GoCP
    Gateway --> GoCP
    Gateway --> Floci
    Floci --> Duck
    GoCP --> Router
    GoCP --> EC2
    GoCP --> Lambda
    GoCP --> ECS
    GoCP --> EKS
    GoCP --> Data
    Portal --> Shell
    Router --> Internal
    Router --> IMDS
    ECS --> Internal
    EKS --> Internal
```

## Four-Layer Design & What AWS Arena Adds on Top of Floci

AWS Arena delegates high-compatibility wire-protocol services (S3, DynamoDB, SQS, SNS, KMS, EventBridge, Kinesis, Secrets Manager, SSM Parameter Store, Cognito, Logs, Metrics, SES, etc.) to a single hardened **`floci/floci:2.7.0`** container per session (~100 MB GraalVM native image, MIT license) with native 12-digit multi-account and multi-region isolation.

On top of Floci, AWS Arena builds four layers:

1. **Strict Multi-Account Gateway & IAM Engine:** SigV4 verification, an official **8-step IAM evaluation chain** (Explicit Deny → Organizations multi-level SCP → RCP → VPC Endpoint Policy → Resource Policy → Permissions Boundary → Session Policy → Identity Policy → Implicit Deny), `iam:PassRole` enforcement, execution role mirroring into Floci (`role_sync.go`), and SQLite-backed CloudTrail auditing.
2. **Real Linux/Docker Network & Compute Data Plane:** One `vpc-router` container per VPC running `ip_forward`, **`nftables`** (stateful Security Groups + stateless per-subnet NACLs), Transit Gateway L3 hub-and-spoke routing (including blackhole routes), `dnsmasq` (Route 53 Private Hosted Zones + VPCE Private DNS), and `vpc-agent` (IMDSv2 at `169.254.169.254` and ECS Task Metadata at `169.254.170.2`), alongside real EC2, Lambda RIE, ECS `awsvpc`, `kind` EKS, RDS/ElastiCache/OpenSearch containers, and an embedded OCI v2 ECR registry.
3. **Cloudscape Web Console (`apps/console-web`):** 80 AWS service pages plus a modular Home Board, IAM Identity Center Access Portal, Unified Settings, live CloudShell drawer, interactive VPC Resource Map, X-Ray Service Map, Step Functions ASL Graph, live global search (`Alt+S`), multi-region switching, Role Switcher, and `AccessDenied` message decoder.
4. **Hands-On Arena (`apps/arena-web`):** 80 curated guided & troubleshooting hands-on labs (`SAA-C03`: 39, `SOA-C03`: 24, `DVA-C03`: 21, `SAP-C03`: 23, `SCS-C03`: 26, `ANS-C01`: 20) with track-first browsing and deterministic checks (`aws_resource_assert`, `iam_simulate_call`, `vpc_probe`, `dns_resolve_assert`, `lambda_invoke_assert`, `kms_crypto_assert`), Persistent Sandboxes & state snapshots, Study Guides, FSRS-4.5 spaced repetition, server-graded practice quiz sets (6 tracks × 4 disjoint 12-question sets = 288 original MIT-safe questions with per-attempt option shuffling), and portable `aws-arena/pack/v1` packs. *(The BYOK/offline AI Scenario Studio generator and 5-stage Live Prove-Out engine remain available via backend HTTP endpoints while the Studio tab is hidden from the default Portal UI.)*

## Fidelity Tiers Matrix (All 107 Registered Services)

Source of truth: [`registry/capabilities.yaml`](../registry/capabilities.yaml) (**107 services**, **1,704 unique operations** — **1,701 `verified: true`**, **3 `verified: false`** in DynamoDB: `TransactWriteItems`, `TransactGetItems`, `ExecuteStatement`). *Note: `verified: true` indicates the operation is registered as implemented in the control plane or Floci sidecar; it does not imply every operation has a dedicated live E2E test.*

### Tier 1 — Real Docker / Linux Data Plane (`12` `docker-dataplane` services)

| Category | Services | Backing Execution |
| --- | --- | --- |
| Compute, Containers, Storage & Networking | `vpce`, `ebs`, `lambda`, `ecs`, `eks` | `vpc-router` (`nftables`, `dnsmasq`, VPCE routing), Docker-volume EBS with KMS metadata, Go Lambda RIE warm pool (Python/Node/`bootstrap`), ECS `awsvpc` tasks, `kind` EKS clusters + IAM `TokenReview` |
| Databases & Data Engines | `rds`, `rds-data`, `docdb`, `elasticache`, `memorydb`, `redshift`, `redshift-data` | On-demand `postgres:16-alpine` / `mysql` / `mariadb`, `mongo:7`, and `valkey:7.2-alpine` / `memcached:1.6-alpine` containers attached to session VPCs with TCP proxies |

> **Note:** Several Tier 3 (`go-authoritative`) control planes — notably `ec2`, `vpc`, `elbv2`, `elasticloadbalancing`, `autoscaling`, `ecr`, `route53`, `codecommit`, `codebuild`, `es`, `iot`, and `iotdata` — also back onto real Docker/Linux/protocol engines (`vpc-router` with `nftables`/`dnsmasq`, unprivileged AL2023/Ubuntu EC2 containers, OCI v2 registry, bare Git HTTP, optional OpenSearch container, and an embedded MQTT 3.1.1 broker).

### Tier 2 — Native Floci 2.7.0 Data Plane (`28` `emulator-native-dataplane` services)

`s3`, `s3tables`, `s3vectors`, `kms`, `dynamodb`, `dynamodbstreams`, `sqs`, `sns`, `events`, `scheduler`, `kinesis`, `firehose`, `apigateway`, `apigatewayv2`, `cognito-idp`, `cloudfront`, `secretsmanager`, `ssm`, `logs`, `monitoring`, `acm`, `wafv2`, `athena` (optional `floci/floci-duck:1.2.0` DuckDB sidecar), `elasticfilesystem` (with Go `efsmt` Mount Target overlay), `ses`, `bedrock`, `bedrock-runtime`, `codeartifact`.

> **Note:** Several Tier 2 services are augmented with Go-authoritative overlays (e.g., ACM DNS validation, WAFv2 associations, EFS Mount Targets, SSM Run Command, API Gateway/CloudFront edge ingress bridge, KMS grant isolation).

### Tier 3 — Go-Authoritative Control Plane, Governance & Stateful Simulations (`67` `go-authoritative` services)

- **Go control planes orchestrating real Docker/Linux/protocol engines (12):** `ec2`, `vpc`, `elbv2`, `elasticloadbalancing`, `autoscaling`, `ecr` (OCI v2 registry `:5000`), `route53` (`dnsmasq`), `codecommit` (bare Git HTTP), `codebuild` (container runner), `es` (on-demand OpenSearch container + in-memory fallback), `iot`, `iotdata` (MQTT 3.1.1 broker `:1883`).
- **Authoritative governance, orchestration & observability engines (28):** `iam`, `sts`, `organizations`, `controltower`, `sso`, `identitystore`, `sso-oidc`, `portal.sso`, `cognito-identity`, `route53resolver`, `cloudformation` (resource provisioner, change sets, update/drift), `states` (Step Functions), `cloudtrail` (SQLite audit + S3 delivery), `xray` (trace segments & service map), `verifiedpermissions` (`cedar-go`), `appsync` (`gqlparser` + `goja`), `codedeploy`, `codepipeline`, `pipes`, `glue`, `backup`, `config`, `guardduty`, `securityhub`, `dms`, `datasync`, `transfer`, `application-autoscaling`.
- **Stateful SQLite control-plane simulations (27)** *(CLI/API/Console/Terraform/IAM parity without dedicated external runtime engines)*: `neptune`, `kinesisanalyticsv2` (Managed Flink), `swf`, `servicecatalog`, `lakeformation`, `cloudhsmv2`, `billing`, `ce`, `budgets`, `cur`, `pricing`, `freetier`, `ram`, `resource-groups`, `tagging`, `account`, `accessanalyzer`, `network-firewall`, `globalaccelerator`, `appconfig`, `appconfigdata`, `servicediscovery` (Cloud Map), `acm-pca`, `elasticbeanstalk`, `batch`, `kafka` (MSK), `mq`.

## Known Fidelity Limitations

To keep expectations realistic for certification study and IaC testing:

- **IAM & STS:** Core evaluation order (Explicit Deny → SCP → RCP → VPCE → Resource → Boundary → Session → Identity → Implicit Deny) and strict policy JSON validation (`Effect` case-sensitivity, non-empty `Statement`/`Action`) are enforced. `aws:ResourceTag/*`, `aws:RequestTag/*`, `aws:TagKeys`, and `aws:MultiFactorAuth*` ABAC conditions are not yet implemented, EC2/ELBv2 actions currently evaluate against coarse `Resource: *`, and IAM denials consistently return HTTP `403`.
- **Control-plane simplifications:** Long-tail services such as `freetier`, `billing`, `pricing` (us-east-1 sample SKUs), `kinesisanalyticsv2`, `globalaccelerator`, `account`, and `swf` offer API/UI/Terraform state parity rather than full AWS runtime behavior.
- **Networking & Compute:** Default VPC Security Groups include AWS's self-referencing ingress rule. `vpc_probe` and `dns_resolve_assert` validate control-plane topology/store state rather than injecting packets or querying `dnsmasq` directly.

## Local Ports & Network Security Boundaries

| Port | Purpose | Native Default Bind | `setup.sh` (Docker) |
| --- | --- | --- | --- |
| `8080` | Arena Portal, Cloudscape Console & Edge Ingress (`*.ingress.localhost`) | `127.0.0.1:8080` | `127.0.0.1:8080:8080` |
| `8443` | Ingress HTTPS listener (local CA + ACM SNI) | `127.0.0.1:8443` | `127.0.0.1:8443:8443` |
| `4566` | AWS API Gateway (HTTP + SigV4) | `127.0.0.1:4566` | `127.0.0.1:4566:4566` |
| `4567` | AWS API Gateway (HTTPS, local CA) | `127.0.0.1:4567` | `127.0.0.1:4567:4567` |
| `4568` | Internal VPC / EKS TokenReview / ECS Task Creds listener | `127.0.0.1:4568` | Internal `aws-arena-mgmt` only |
| `4569` | IMDSv2 metadata service (`169.254.169.254` proxy target) | `127.0.0.1:4569` | Internal `aws-arena-mgmt` only |
| `5000` | Embedded ECR OCI v2 registry | `127.0.0.1:5000` | `127.0.0.1:5000:5000` |
| `1025` | SES SMTP inbox listener (`ARENA_SMTP_ADDR`) | `127.0.0.1:1025` | Internal `aws-arena-mgmt` only |
| `1883` | IoT Core MQTT 3.1.1 broker (`ARENA_MQTT_ADDR`) | `127.0.0.1:1883` | Internal `aws-arena-mgmt` only |

See [configuration.md](./configuration.md) for environment variables and optional container images, [scenarios.md](./scenarios.md) for the scenario YAML and pack format, and [SECURITY.md](../SECURITY.md) for the complete local-only threat model, `ARENA_BIND_ADDR`, container hardening, and Terraform HCL sandbox allowlist.
