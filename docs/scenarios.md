# Scenario & Pack Specification

Hands-on labs in AWS Arena are defined as validated YAML files (`ScenarioEnvelope`) stored under [`scenarios/`](../scenarios/) or bundled into portable `aws-arena/pack/v1` packs.

## Scenario YAML Schema (`ScenarioEnvelope`)

| Field | Type | Required | Default | Notes |
| --- | --- | --- | --- | --- |
| `id` | `string` | Yes | — | Unique slug matching `^[a-z0-9][a-z0-9-]{1,79}$` |
| `title` | `string` | Yes | — | Short human-readable scenario title |
| `domain` | `string` | Yes | — | Topic domain (e.g., `Storage`, `Networking`, `Security`) |
| `difficulty` | `string` | Yes | — | Difficulty label (e.g., `easy`, `medium`, `hard`) |
| `summary` | `string` | No | `""` | One-line card description shown in the Scenario Bank |
| `cert_tracks` | `string[]` | No | `[]` | Certification tracks (`SAA-C03`, `SOA-C03`, `DVA-C03`, `SAP-C03`, `SCS-C03`, `ANS-C01`; legacy `-C02` codes are aliased automatically) |
| `services` | `string[]` | No | *(inferred)* | Auto-inferred from `setup_steps` and `solution_steps` when omitted |
| `estimated_minutes` | `int` | No | `15` | Estimated completion time in minutes |
| `tags` | `string[]` | No | `[]` | Free-form search/filter tags |
| `setup_driver` | `string` | No | `dsl` | `dsl` (default) or `terraform` |
| `terraform_hcl` | `string` | Conditional | `""` | Required when `setup_driver: terraform` (validated against the strict HCL allowlist below) |
| `regions` | `string[]` | No | `["us-east-1"]` | Regions enabled in the scenario session |
| `air_gapped` | `bool` | No | `false` | Detaches internet egress bridges from VPC routers when `true` |
| `starting_principal` | `string` | No | `arn:aws:iam::111111111111:role/ArenaAdmin` | Initial IAM principal assumed by the Console and CLI |
| `briefing` | `string` | Yes | — | Markdown problem statement displayed to the learner |
| `hints` | `string[]` | No | `[]` | Progressive hints revealed on demand |
| `setup_steps` | `ActionStep[]` | Conditional | `[]` | Required (non-empty) when `setup_driver` is `dsl` |
| `solution_steps` | `ActionStep[]` | Yes | — | Reference solution executed during Live Prove-Out to confirm all checks pass |
| `checks` | `CheckSpec[]` | Yes | — | Deterministic grading checks evaluated when the learner clicks **Check** |

## Step Types & Variable Substitution (`ActionStep`)

Steps run sequentially. A step's `save` map binds output keys (`{ var_name: output_key }`) into `{{var_name}}` placeholders usable in later steps' `account`, `params`, `target_instance`, and `command` fields.

### `aws.call`
Invokes an AWS API operation through the Arena Gateway.

- Required: `id`, `type: aws.call`, `service`, `action`
- Optional: `account`, `params`, `save`
- Every `service:action` pair must be registered in [`registry/capabilities.yaml`](../registry/capabilities.yaml).
- For `lambda` `CreateFunction` steps, inline `CodeText` is accepted and zipped automatically (`index.py`, `index.mjs`, or `bootstrap`) before being sent to the Lambda RIE container.

### `ec2.exec`
Executes a shell command inside the active session's unprivileged EC2 container (never on the host, with account and running-state verification).

- Required: `id`, `type: ec2.exec`, `target_instance`, `command`
- Substituted `{{var}}` values are automatically POSIX single-quote escaped before execution.

### `setup_driver: terraform`
Instead of `setup_steps`, you can supply `terraform_hcl`. Before execution, AWS Arena enforces a strict HCL allowlist:

- Allowed blocks: `variable`, `locals`, `output`, and `aws_*` `resource` / `data` blocks.
- Rejected: `module`, `provider`, `terraform`, `backend`, `cloud`, `provisioner`, and filesystem/template functions — including inside unescaped heredoc `${...}` interpolations and `%{...}` directives.
- Runs in a scrubbed environment with `-backend=false -get=false`.

See [SECURITY.md](../SECURITY.md) for the full sandbox model.

## Deterministic Check Types (`checks`)

Every check entry has `id`, `label`, `type`, and `params`. The 7 supported check types are:

| `type` | Purpose |
| --- | --- |
| `aws_resource_assert` | Asserts state/configuration of an AWS resource (e.g., S3 Block Public Access/versioning, Route 53 records, TGW routes, alarms, KMS rotation, CodeBuild/Pipeline, etc.). |
| `iam_simulate_call` | Evaluates the 8-step IAM/SCP/RCP/boundary/resource-policy decision for a principal, action, and resource. |
| `vpc_probe` | Validates control-plane network reachability for an EC2 instance (attached IGW, effective subnet route table `0.0.0.0/0 → igw-*`, inbound SG rule, and stateless NACL inbound/ephemeral rules). |
| `ec2_exec_assert` | Reserved check type in the scenario schema (not currently wired in the default host runner). |
| `lambda_invoke_assert` | Invokes a Lambda function via the RIE warm pool and asserts the response/status. |
| `kms_crypto_assert` | Verifies real KMS encrypt/decrypt behavior under active key policies and grants. |
| `dns_resolve_assert` | Validates Private DNS records and VPCE Private DNS mappings in the session Route 53 and EC2 stores. |

## Minimal Complete Example

Based on [`scenarios/m15/m15-saa-s3-public-access-block-versioning.yaml`](../scenarios/m15/m15-saa-s3-public-access-block-versioning.yaml):

```yaml
id: m15-saa-s3-public-access-block-versioning
title: Harden S3 Bucket with Block Public Access and Versioning
domain: Storage
difficulty: easy
cert_tracks: [SAA-C03, SCS-C02]
estimated_minutes: 10
summary: Enable S3 Block Public Access and Versioning on the compliance archive bucket.
regions: [us-east-1]
air_gapped: false
starting_principal: arn:aws:iam::111111111111:role/ArenaAdmin
briefing: |
  The newly created `arena-compliance-archive-m15` bucket lacks both S3 Block Public Access and Versioning.
  Enable all four Block Public Access settings and turn on bucket Versioning (`Enabled`).
hints:
  - Run `s3api put-public-access-block` with all four booleans set to `true`.
  - Run `s3api put-bucket-versioning --versioning-configuration Status=Enabled`.
setup_steps:
  - id: bkt
    type: aws.call
    service: s3
    action: CreateBucket
    params: { Bucket: arena-compliance-archive-m15 }
solution_steps:
  - id: pab
    type: aws.call
    service: s3
    action: PutPublicAccessBlock
    params: { Bucket: arena-compliance-archive-m15 }
  - id: ver
    type: aws.call
    service: s3
    action: PutBucketVersioning
    params: { Bucket: arena-compliance-archive-m15, Status: Enabled }
checks:
  - id: pab_ok
    label: S3 Block Public Access is enabled
    type: aws_resource_assert
    params: { kind: s3_public_access_block, name: arena-compliance-archive-m15 }
  - id: ver_ok
    label: S3 Versioning is Enabled
    type: aws_resource_assert
    params: { kind: s3_versioning, name: arena-compliance-archive-m15 }
```

## Validation & 5-Stage Live Prove-Out

1. **Static validation** (schema, Capability Registry, check types, 80 scenarios / ≥ 20 per track, and HCL allowlist):
   ```bash
   cd backend && go test ./internal/arena -run TestAllCuratedScenariosValid
   ```
2. **5-stage Live Prove-Out** (runs in an ephemeral session via `POST /api/arena/studio/proveout`):
   - `ValidStatic` — YAML schema, Capability Registry, and HCL allowlist pass.
   - `SetupOK` — `setup_steps` (or `terraform_hcl`) execute cleanly.
   - `BrokenVerified` — Initial checks fail as expected (at least one `FAIL`).
   - `SolutionOK` — `solution_steps` execute cleanly.
   - `FixedVerified` — All checks deterministically transition to `PASS`.

## Portable Scenario Packs (`aws-arena/pack/v1`)

Bundle and share custom or curated scenarios as JSON or YAML packs:

```yaml
schema_version: aws-arena/pack/v1
name: my-custom-pack
description: Example portable pack
exported_at: "2026-12-27T00:00:00Z"
scenarios:
  - id: my-s3-hardening-lab
    yaml_text: |
      id: my-s3-hardening-lab
      ...
```

A single standalone scenario YAML without `schema_version` is also accepted by the importer and automatically wrapped as a 1-item pack.

### HTTP Endpoints

- **Export:** `GET /api/arena/packs/export?scope=curated|custom|all&track=ANS-C01&format=json|yaml`
- **Import:** `POST /api/arena/packs/import` with JSON body `{"format":"yaml","content":"...","dry_run":true,"overwrite":false}`

### Import Guardrails

- Maximum **100 scenarios** per pack.
- Maximum **4 MiB** request payload (`413 Request Entity Too Large` above limit).
- Rejects duplicate scenario IDs within a pack and mismatched item vs. YAML `id` fields.
- Validates every scenario against `registry/capabilities.yaml` and the Terraform HCL allowlist.
- Blocks overwriting built-in curated scenarios.
- Imported scenarios are always stored as `source: imported` with `proveout_status: unverified` (external prove-out claims are never trusted).
