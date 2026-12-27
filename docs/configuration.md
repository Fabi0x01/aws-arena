# Configuration Reference

This guide covers `setup.sh` flags, `aws-arena` CLI subcommands, and all environment variables supported by AWS Arena.

## `setup.sh` Flags & Prebuilt Images

```bash
./setup.sh --check      # audit Docker, AWS CLI, kubectl, and Terraform/OpenTofu without starting containers
./setup.sh              # build runtime images locally and start aws-arena-core on 127.0.0.1
./setup.sh --prebuilt   # pull prebuilt multi-arch images from GHCR instead of building locally
./setup.sh --yes        # skip interactive confirmation prompt
./setup.sh --status     # show aws-arena-core state and labeled session resource counts
./setup.sh --stop       # stop/pause active session, remove aws-arena-core, and verify clean state
./setup.sh --help       # print usage summary
```

When using `--prebuilt`, `setup.sh` pulls images using:

| Variable | Default | Description |
| --- | --- | --- |
| `ARENA_IMAGE_REGISTRY` | `ghcr.io/fabi0x01` | Container registry prefix hosting `aws-arena-<component>` images |
| `ARENA_IMAGE_TAG` | `latest` | Image tag to pull (`latest` is published on `v*` release tags; `edge` is published on manual `workflow_dispatch` runs) |

> **Note:** Prebuilt images are only available after a `v*` release tag (or manual release workflow) has been published to GHCR. Use `./setup.sh` to build all images locally at any time.

## `aws-arena` CLI Subcommands

| Subcommand | Description |
| --- | --- |
| `serve` *(default)* | Starts the Go control plane, AWS API gateways (`:4566` / `:4567`), Portal/Console/Ingress (`:8080` / `:8443`), internal listener (`:4568`), IMDSv2 (`:4569`), ECR OCI v2 registry (`:5000`), SES SMTP listener (`:1025`), and IoT MQTT broker (`:1883`). |
| `doctor` | Checks connectivity to the Floci emulator and validates registered operations in `registry/capabilities.yaml`. Exits non-zero if any check fails. |

Run diagnostics against a running container:

```bash
docker exec aws-arena-core aws-arena doctor
```

## Environment Variables

### Core Server, Networking & Paths

| Variable | Default | Description |
| --- | --- | --- |
| `ARENA_BIND_ADDR` | `127.0.0.1` *(native)* / `0.0.0.0` *(in `Dockerfile`)* | Host interface bound by `aws-arena` listeners (HTTP, TLS, internal, IMDSv2, ECR, SES SMTP `:1025`, IoT MQTT `:1883`). Inside Docker, `setup.sh` publishes only `8080`, `8443`, `4566`, `4567`, and `5000` strictly on `127.0.0.1`. |
| `ARENA_TLS_ADDR` | `:4567` | AWS API Gateway HTTPS listen address (resolved with `ARENA_BIND_ADDR` when only `:port` is set). |
| `ARENA_INGRESS_TLS_ADDR` | `:8443` | Edge Ingress HTTPS listen address (resolved with `ARENA_BIND_ADDR` when only `:port` is set). |
| `ARENA_SMTP_ADDR` | `:1025` | SES local SMTP inbox listen address (resolved with `ARENA_BIND_ADDR` when only `:port` is set). |
| `ARENA_MQTT_ADDR` | `:1883` | IoT Core MQTT 3.1.1 broker listen address (resolved with `ARENA_BIND_ADDR` when only `:port` is set). |
| `ARENA_DB_PATH` | `./data/aws_arena.db` *(native)* / `/app/data/aws_arena.db` *(Docker)* | Path to the SQLite WAL database file. |
| `ARENA_TLS_DIR` | `<dir of ARENA_DB_PATH>/tls` | Directory storing the generated local CA (`ca.pem`, `ca-key.pem`) and server TLS certificates. |
| `ARENA_REGISTRY_PATH` | `/app/registry/capabilities.yaml` *(fallback: `../registry/capabilities.yaml`)* | Path to the Capability Registry YAML file. |
| `ARENA_SCENARIOS_DIR` | `/app/scenarios` | Directory containing curated scenario YAML files. |
| `ARENA_WEB_DIST` | `/app/web/arena` | Built static directory for the Arena Portal SPA (`apps/arena-web/dist`). |
| `CONSOLE_WEB_DIST` | `/app/web/console` | Built static directory for the Cloudscape Console SPA (`apps/console-web/dist`). |
| `ARENA_MGMT_NETWORK` | `aws-arena-mgmt` | Docker management network shared by `aws-arena-core`, Floci, VPC routers, and runtime containers. |
| `ARENA_INTERNAL_GW` | `aws-arena-core:4568` | Internal gateway address reachable by VPC routers, Lambda, ECS, and EKS containers. |
| `ARENA_ECR_ENDPOINT` | `127.0.0.1:5000` | Advertised endpoint for the embedded ECR OCI v2 registry. |
| `DOCKER_HOST` | *(Docker default)* | Override Docker daemon socket or endpoint used by the control plane. |

### Core Runtime & Emulator Images

| Variable | Default | Description |
| --- | --- | --- |
| `ARENA_EMULATOR_IMAGE` | `floci/floci:2.7.0` | Floci native emulator image (single container per session). |
| `ARENA_DUCK_IMAGE` | `floci/floci-duck:1.2.0` | Optional DuckDB sidecar for real Athena SQL execution (falls back to mock mode if unavailable). |
| `ARENA_ROUTER_IMAGE` | `aws-arena/vpc-router:local` | Per-VPC router image (`nftables`, `dnsmasq`, TGW L3, `vpc-agent`). |
| `ARENA_EC2_AL2023_IMAGE` | `aws-arena/ec2-al2023:local` | Amazon Linux 2023 EC2 container image. |
| `ARENA_EC2_UBUNTU_IMAGE` | `aws-arena/ec2-ubuntu:local` | Ubuntu EC2 container image. |
| `ARENA_CLOUDSHELL_IMAGE` | `aws-arena/cloudshell:local` | In-browser CloudShell container image (AWS CLI v2, `kubectl`, Terraform). |
| `ARENA_LAMBDA_IMAGE` | `aws-arena/lambda-runtime:local` | Custom Go Lambda Runtime Interface Emulator warm-pool image. |
| `ARENA_EKS_NODE_IMAGE` | `kindest/node:v1.35.0` | `kind` node image used for EKS clusters. |

### Optional On-Demand Service Images

These containers are launched on demand when a corresponding AWS resource is created:

| Variable | Default | Description |
| --- | --- | --- |
| `ARENA_RDS_POSTGRES_IMAGE` | `postgres:16-alpine` *(auto-selects `15`/`17` by engine version)* | PostgreSQL container image for RDS instances. |
| `ARENA_RDS_MYSQL_IMAGE` | `mysql:8.0` *(`mysql:8.4` if requested)* | MySQL / Aurora MySQL container image for RDS instances. |
| `ARENA_RDS_MARIADB_IMAGE` | `mariadb:11` | MariaDB container image for RDS instances. |
| `ARENA_DOCDB_IMAGE` | `mongo:7` | MongoDB-compatible container image for DocumentDB clusters. |
| `ARENA_VALKEY_IMAGE` | `valkey/valkey:7.2-alpine` | Valkey (Redis-compatible) image for ElastiCache / MemoryDB. |
| `ARENA_MEMCACHED_IMAGE` | `memcached:1.6-alpine` | Memcached image for ElastiCache Memcached clusters. |
| `ARENA_REDSHIFT_IMAGE` | `postgres:16-alpine` | PostgreSQL-backed image for Redshift clusters. |
| `ARENA_OPENSEARCH_IMAGE` | `opensearchproject/opensearch:2.11.0` | OpenSearch container image for `es` domains. |
| `ARENA_OPENSEARCH_CONTAINER` | *(auto)* | Set to `1` to force launching the real OpenSearch container even if the image is not pre-pulled; otherwise it launches automatically when the image already exists locally (falling back to in-memory simulation). |
| `ARENA_MSK_IMAGE` | `redpandadata/redpanda:v24.2.10` | Redpanda (Kafka-compatible) image for MSK clusters. |
| `ARENA_MQ_RABBITMQ_IMAGE` | `rabbitmq:3.13-management-alpine` | RabbitMQ image for Amazon MQ brokers. |
| `ARENA_MQ_ACTIVEMQ_IMAGE` | `apache/activemq-artemis:2.37.0-alpine` | ActiveMQ Artemis image for Amazon MQ brokers. |
| `ARENA_TRIVY_IMAGE` | `aquasec/trivy:latest` | Trivy image used for ECR image vulnerability scans. |
| `ARENA_SOFTHSM_IMAGE` | `aws-arena/softhsm2:local` | SoftHSM2 image for CloudHSM v2 cluster labs. |

### Bedrock LLM Proxy (Optional)

By default, Bedrock runs in local simulated mode. Set these variables to proxy Bedrock Runtime calls to Ollama, OpenAI, or any OpenAI-compatible endpoint (forwarded to both the Go Bedrock handler and Floci):

| Variable | Default | Description |
| --- | --- | --- |
| `ARENA_BEDROCK_BACKEND` | `local` | Set to `proxy` (alongside `ARENA_BEDROCK_PROXY_URL`) to enable external LLM proxying. |
| `ARENA_BEDROCK_PROXY_URL` | *(empty)* | Base URL of the OpenAI-compatible chat completions endpoint. |
| `ARENA_BEDROCK_PROXY_API_KEY` | *(empty)* | Optional bearer token for the proxy endpoint. |
| `ARENA_BEDROCK_PROXY_MODEL` | *(requested model ID)* | Override model name sent to the upstream proxy. |

### Terraform / OpenTofu Driver

| Variable | Default | Description |
| --- | --- | --- |
| `ARENA_TERRAFORM_BIN` | *(auto: `tofu` then `terraform`)* | Explicit path/binary name for Terraform or OpenTofu. |
| `ARENA_TF_PLUGIN_DIR` | *(empty)* | Optional local plugin mirror directory passed during `init`. |
| `TF_PLUGIN_CACHE_DIR` | *(unset)* | Optional provider plugin cache directory forwarded to the scrubbed Terraform environment. |
