# Milestone 17: Core Engine, Interactive PTY Terminals, IAM Fidelity & Modern Protocol Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Eliminate the core technical fidelity gaps separating AWS Arena from a real AWS environment: real bidirectional interactive PTY terminals (with a dedicated AWS CLI v2 CloudShell image), accurate cross-account/ABAC/`:root`/managed-policy IAM enforcement, strict multi-region isolation + global services exemption, `smithy-rpc-v2-cbor` + S3 virtual-hosted/`DeleteObjects`/presigned/notification + HTTPS `:4567`, EC2/VPC pagination & wildcard filters, `route53:GetChange`, and complete Terraform provider endpoints.

**Architecture:** Upgrade `dockerctl.MobyClient` with pure-Go (`CGO_ENABLED=0`) Docker Engine TCP-hijack interactive exec sessions wired to binary/resize WebSocket frames in `terminal/ws.go` and `@xterm/addon-fit` in `CloudShellDrawer.tsx`; fix IAM evaluation semantics (`NotPrincipal`, `:root` delegation, condition operators, ABAC `substVars`, AWS-managed policies, `SUSPENDED` account enforcement) and target-account resolution in `gateway/`; add idempotent SQLite migrations + multi-region isolation across Go control planes (`ec2cp`, `elbv2`, `ecs`, `eks`, `lambda`, `reconciler`); add pure-Go `fxamacker/cbor/v2` Smithy RPC v2 CBOR translation, S3 protocol fixes, and auto-generated local CA TLS on `:4567`; add cursor pagination & wildcard filtering in `ec2cp`, `route53:GetChange`, and validated Terraform provider endpoints in `buildArenaProviderTF`.

**Tech Stack:** Go 1.26 (`CGO_ENABLED=0`, SQLite WAL via `modernc.org/sqlite`, `github.com/coder/websocket`, `github.com/fxamacker/cbor/v2`), Docker Engine Unix socket API, Amazon Linux 2023 CloudShell image (`linux/amd64` + `linux/arm64`), React 18 + TypeScript + `@xterm/xterm` + `@xterm/addon-fit`, Terraform AWS Provider.

**Spec:** Notion [Auditoria Pós-M15, Descoberta Visual & Roadmap AWS Arena (M16–M20)](https://app.notion.com/p/43cf32f191ca81daba4ccd2cfa944f4f) + `docs/superpowers/specs/2026-12-19-aws-arena-design.md`.

## Global Constraints

- Base branch: `main` (`4cb237c`, post-M16 merge); implement on isolated worktree/branch `feat/milestone-17`.
- Always prefix `node`/`npm`/`npx` commands on macOS with `PATH="/opt/homebrew/opt/node@22/bin:$PATH"`.
- Pure Go only (`CGO_ENABLED=0` in `Dockerfile`); no host CGO or kernel PTY library required in `aws-arena-core`.
- All new CloudShell/session Docker containers, networks, and volumes MUST carry label `aws-arena.session=<sid>` so teardown/sweep leaves `0` leaks.
- Control plane ports stay bound strictly to `127.0.0.1` (`8080`, `4566`, `4567`, `5000`); private TLS keys stay inside `data/tls/` with restrictive file modes (`0600`).
- Zero regression on existing Go tests (`go test -count=1 -race ./...`), `console-web`, `arena-web`, `verify-m1.sh`, `verify-m6.sh`, `verify-m16.sh`, and `verify-terraform.sh`.

## Review Focus

1. **Pure-Go Docker TCP hijack PTY streaming** (`Task 1` & `Task 2`): clean goroutine/FD shutdown under `-race`, binary vs JSON-resize WS framing, raw PTY bytes (never `demuxDockerStream`), dynamic `?region=`, and labeled `$HOME` volume cleanup (0 leaks).
2. **Cross-account IAM dual-policy enforcement & `:root` delegation** (`Task 3` & `Task 4`): `EvalRequest.AccountID` resolves target resource owner; `:root` / bare account ID in resource policy requires `identityAllow` for non-root IAM principals; `NotPrincipal` handles both `Allow` and `Deny`; case-insensitive ABAC `${aws:PrincipalTag/*}` / `${aws:ResourceTag/*}`; `SUSPENDED` accounts blocked.
3. **Multi-region isolation & SQLite PK migrations** (`Task 5`): idempotent migrations on existing DBs (`eks_resources` PK + `lambda_event_sources.region`), global services exemption (`iam`, `sts`, `organizations`, `cloudfront`, `route53`, `controltower`, `wafv2` `CLOUDFRONT`), zero cross-region leaks in `ec2cp`/`elbv2`/`ecs`/`eks`/`lambda`, session-scoped `reconciler` maps.
4. **Modern AWS protocol & HTTPS `:4567`** (`Task 6`): `smithy-rpc-v2-cbor` SigV4 verified on original wire bytes BEFORE JSON 1.0 translation, CBOR Tag 1 timestamp round-tripping, S3 virtual-hosted-style rewrite + `DeleteObjects` per-key ARNs + presigned param stripping before re-signing, local CA TLS on `:4567` with `/api/arena/ca.pem`.
5. **EC2 pagination/filters, `route53:GetChange`, & validated Terraform endpoints** (`Task 7` & `Task 8`): `NextToken`/`MaxResults`, wildcard `Describe*` filters (`al2023-ami-*`, `tag-key`, `tag-value`), `route53:GetChange` returning `INSYNC`, and Terraform-validated `buildArenaProviderTF` endpoints.

---

### Task 1: Pure-Go Docker Interactive PTY Engine (`dockerctl` + `terminal/ws.go`)

**Files:**
- Modify: `backend/internal/dockerctl/dockerctl.go`
- Create: `backend/internal/dockerctl/pty.go`
- Modify: `backend/internal/dockerctl/fake.go`
- Modify: `backend/internal/terminal/ws.go`
- Create: `backend/internal/dockerctl/pty_test.go`
- Create: `backend/internal/terminal/ws_pty_test.go`

**Interfaces:**
- Produces: `PTYSession` (`Read`, `Write`, `Close`, `Resize(ctx, rows, cols) error`, `Wait(ctx) (int, error)`), `Client.ExecInteractive(ctx, containerID, cmd, env, rows, cols) (PTYSession, error)`, `Client.ResizeExec(ctx, execID, rows, cols) error`, `Client.EnsureVolume(ctx, name, labels) error`.
- Behavior: Keep existing `Exec()` untouched. Use raw HTTP/1.1 `Upgrade: tcp` hijack over the Unix socket (`Tty: true`, `AttachStdin/Stdout/Stderr: true`, NO `demuxDockerStream`). Upgrade `ServeCloudShell`, `ServeEC2`, `ServeSSM`, `ServeECSExec` to persistent interactive shells (`bash -l` with `sh` fallback) with `MessageBinary` for raw PTY bytes and `MessageText` JSON `{"type":"resize","cols":N,"rows":M}`. Add `?region=` query param in `ServeCloudShell`, ownership + `running` state check in `ServeEC2`, and persistent CloudShell `$HOME` volume `aws-arena-cs-home-<sid>` labeled `aws-arena.session=<sid>` mounted to `/root`.
- Verify: `cd backend && go test -count=1 -race ./internal/dockerctl/... ./internal/terminal/...`.

---

### Task 2: Dedicated CloudShell Runtime Image (`runtime/cloudshell/Dockerfile`) & Real xterm PTY Frontend

**Files:**
- Create: `runtime/cloudshell/Dockerfile`
- Modify: `setup.sh`
- Modify: `backend/internal/terminal/ws.go` (default image `aws-arena/cloudshell:local`, env override `ARENA_CLOUDSHELL_IMAGE`)
- Modify: `apps/console-web/package.json` & `package-lock.json` (`@xterm/addon-fit`)
- Modify: `apps/console-web/src/components/CloudShellDrawer.tsx`
- Modify: `apps/console-web/src/components/ConsoleShell.tsx`
- Create: `apps/console-web/src/__tests__/M17TerminalPTY.test.tsx`

**Behavior:**
- Multi-arch (`TARGETARCH` `amd64`/`arm64`) AL2023-minimal image with AWS CLI v2, `git`, `jq`, `curl`, `vim-minimal`, `less`, `procps-ng`, `bind-utils` (`dig`), `tar`, `unzip`, `gzip`, `python3` + `boto3`, `psql`, `redis-cli` (or symlink to `valkey-cli`), `kubectl`, `terraform`.
- `CloudShellDrawer.tsx`: binary WS streaming with zero local line buffer/local echo, `FitAddon` + `ResizeObserver` sending JSON `resize` text frames.
- `ConsoleShell.tsx`: pass `?region=${encodeURIComponent(activeRegion)}` (and reconnect cleanly when region/active role changes).
- Verify: `docker build -t aws-arena/cloudshell:local runtime/cloudshell`, smoke test asserting `aws-cli/2.` + tools inside container, `console-web` Vitest + Vite build, Go terminal tests.

---

### Task 3: IAM Engine Core Fixes — Cross-Account `AccountID`, `:root` Delegation, `NotPrincipal`, Condition Operators & ABAC

**Files:**
- Modify: `backend/internal/iam/model.go`
- Modify: `backend/internal/iam/eval.go`
- Modify: `backend/internal/gateway/gateway.go`
- Create: `backend/internal/iam/eval_m17_test.go`
- Create: `backend/internal/gateway/cross_account_m17_test.go`

**Behavior:**
- Add `NotPrincipal any` to `Statement`, handled for both `Allow` and `Deny`.
- Fix `matchPrincipalMode`: normalize `principalARN` on string branch; restrict `Principal.Service` to service principals only.
- Split `resourceAllowDirect` vs `resourceAllowDelegated` (`:root` / bare account ID requires `identityAllow == true` for non-root callers even in same-account; explicit `Deny` with `:root` still denies entire account).
- Expand `evalConditionOp`: `StringEqualsIgnoreCase`, `StringNotEqualsIgnoreCase`, `StringNotLike`, `ArnEquals`, `ArnNotEquals`, `ArnNotLike`, `NotIpAddress`, `Numeric*` (6), `Date*` (6), `...IfExists`, `ForAllValues:` / `ForAnyValue:`, case-insensitive `substVars` in conditions, `aws:principaltag/*`, `aws:resourcetag/*`, `aws:userid`, `aws:principaltype`, unknown operator returns `false`.
- Fix `gateway.go` `EvalRequest.AccountID` to resolve target resource account (including S3 bucket owner lookup fallback). Fix SNS/SQS/KMS/S3 policy interception (target account preservation, `Attribute.N` parsing, post-success persistence).
- Verify: `cd backend && go test -count=1 -race ./internal/iam/... ./internal/gateway/...`.

---

### Task 4: AWS-Managed Policies, Missing IAM/STS Ops, `SUSPENDED` Accounts, `lambda:AddPermission` `SourceArn` & Extra Resource Policies

**Files:**
- Create: `backend/internal/iam/managed_policies.go`
- Modify: `backend/internal/iam/service.go`, `backend/internal/iam/service_m8.go`, `backend/internal/iam/eval.go`
- Modify: `backend/internal/orgs/store.go`
- Modify: `backend/internal/sts/service.go`
- Modify: `backend/internal/lambda/service.go`
- Modify: `backend/internal/gateway/gateway.go`, `backend/cmd/aws-arena/main.go`
- Modify: `registry/capabilities.yaml`
- Create: `backend/internal/iam/managed_policies_test.go`, `backend/internal/orgs/suspended_test.go`, `backend/internal/sts/web_identity_m17_test.go`, `backend/internal/lambda/permission_m17_test.go`

**Behavior:**
- Seed ~30 curated AWS-managed policies (`arn:aws:iam::aws:policy/...`) across attach/detach/list/get/eval; reject user mutations on `::aws:`.
- Implement `iam:GetUserPolicy` and `iam:CreateServiceLinkedRole`.
- Block `SUSPENDED` accounts in `gateway.go` & `sts/service.go` via `orgsStore.AccountActive`; fail closed on unknown non-management accounts in `ResolveSCPChain`.
- Harden `sts:AssumeRoleWithWebIdentity` (`https://` issuer, `nbf`/`iat`/`exp`, `RoleSessionName`, RS256 JWKS verification when public key registered).
- Emit `Condition: {"ArnLike": {"AWS:SourceArn": req.SourceArn}}` (and `AWS:SourceAccount`) in `lambda:AddPermission`.
- Intercept post-success resource policies for `secretsmanager:PutResourcePolicy`/`DeleteResourcePolicy`, `events:PutPermission`/`RemovePermission`, `logs:PutResourcePolicy`/`DeleteResourcePolicy`.
- Verify: `cd backend && go test -count=1 -race ./internal/iam/... ./internal/sts/... ./internal/orgs/... ./internal/lambda/... ./internal/gateway/...`.

---

### Task 5: Multi-Region Isolation, Global Services Exemption, SQLite PK Migrations & Reconciler Scoping

**Files:**
- Modify: `backend/internal/gateway/gateway.go`, `backend/internal/db/schema.go`, `backend/internal/db/db.go`
- Modify: `backend/internal/ec2cp/*`, `backend/internal/elbv2/*`, `backend/internal/ecs/*`, `backend/internal/eks/*`, `backend/internal/lambda/*`, `backend/internal/reconciler/*`
- Create: `backend/internal/db/migration_m17_test.go`, `backend/internal/gateway/global_services_m17_test.go`, package `multiregion_m17_test.go` files

**Behavior:**
- Exempt global services (`iam`, `sts`, `organizations`, `cloudfront`, `route53`, `controltower`, and `wafv2` with parsed JSON `Scope == "CLOUDFRONT"`) from `sess.Regions` check.
- Idempotent migrations in `db.Open`: rebuild `eks_resources` PK `(session_id, account_id, region, kind, id)` preserving rows; add `region` column to `lambda_event_sources` defaulting `'us-east-1'`. Guard `elbv2_resources`/`ecs_resources` upserts by `(account_id, region)`.
- Fix cross-region read/write leaks in `ec2cp`, `elbv2` (scope LB `DNSName`), `ecs` (`ListTasks` `SELECT region`), `eks` (`(session_id, account_id, region)`), `lambda` (ESM region isolation).
- Scope `reconciler` in-memory maps by `sessionID`; check DB VPC/subnet CIDRs & TGW `100.64.x.0/24` collisions with clear AWS errors.
- Verify: `cd backend && go test -count=1 -race ./...`.

---

### Task 6: Modern AWS Protocol Layer — `smithy-rpc-v2-cbor`, S3 Virtual-Hosted/DeleteObjects/Notification/Presigned & HTTPS `:4567`

**Files:**
- Modify: `backend/go.mod`, `backend/go.sum` (add pure-Go `github.com/fxamacker/cbor/v2`)
- Create: `backend/internal/gateway/cbor.go`, `backend/internal/gateway/tls.go`
- Modify: `backend/internal/gateway/protocol.go`, `backend/internal/gateway/gateway.go`, `backend/internal/gateway/normalize.go`
- Modify: `backend/cmd/aws-arena/main.go`, `Dockerfile`, `setup.sh`, `registry/capabilities.yaml`
- Create: `backend/internal/gateway/cbor_m17_test.go`, `backend/internal/gateway/s3_protocol_m17_test.go`, `backend/internal/gateway/tls_m17_test.go`

**Behavior:**
- `smithy-rpc-v2-cbor` classification (`/service/<Svc>/operation/<Op>`), SigV4 check on original wire bytes, translation to `aws-emulator` JSON 1.0 (`X-Amz-Target`, `X-Amzn-Query-Mode: true`, CBOR Tag 1 -> epoch seconds), response JSON -> CBOR with Tag 1 timestamps, CBOR error encoding.
- S3 virtual-hosted-style `<bucket>.s3.*` parsing + path-style rewrite in `proxyToEmulator` (after SigV4 on original `r.Host`), `POST /<bucket>?delete` (`DeleteObjects` -> `s3:DeleteObject` + XML `<Key>` ARNs), `?notification` (`PutBucketNotificationConfiguration`/`GetBucketNotificationConfiguration`), strip client `X-Amz-*` presigned query params before re-signing `outReq`.
- Auto-generate/persist local CA + server cert in `data/tls/`, serve `gw` via `ListenAndServeTLS` on `:4567`, expose `4567` in `Dockerfile` and `-p 127.0.0.1:4567:4567` in `setup.sh`, expose `GET /api/arena/ca.pem` on `:8080`.
- Verify: `cd backend && go test -count=1 -race ./internal/gateway/... ./cmd/aws-arena/...`.

---

### Task 7: EC2/VPC Pagination (`NextToken`/`MaxResults`), Wildcard `Describe*` Filters & `tag-key`/`tag-value`

**Files:**
- Create: `backend/internal/ec2cp/filter_page.go`
- Modify: `backend/internal/ec2cp/{vpc,ec2,ebs,ec2_extras,vpce,launch_template,tgw}.go`
- Create: `backend/internal/ec2cp/filter_page_m17_test.go`

**Behavior:**
- Wildcard matching (`*`, `?`), `tag:<Key>`, `tag-key`, `tag-value`, deterministic ID sorting, cursor pagination (`MaxResults`, `NextToken`, `400 InvalidNextToken`).
- Wire missing `Id.N`, `Filter.N`, and `<nextToken>` XML across all EC2/VPC/EBS/ELB/VPCE/LT/TGW/Image/KeyPair/FlowLog `Describe*` operations.
- Verify: `cd backend && go test -count=1 -race ./internal/ec2cp/...`.

---

### Task 8: `route53:GetChange`, Complete `buildArenaProviderTF` Endpoints & `capabilities.yaml` Sync

**Files:**
- Modify: `backend/internal/gateway/protocol.go`, `backend/internal/route53/service.go`, `backend/internal/arena/terraform.go`, `registry/capabilities.yaml`
- Create: `backend/internal/route53/get_change_m17_test.go`, `backend/internal/arena/terraform_m17_test.go`

**Behavior:**
- Classify `GET /2013-04-01/change/{id}` as `route53:GetChange`; persist generated change IDs and serve `GetChangeResponse` (`INSYNC`).
- Expand `buildArenaProviderTF` endpoints from 19 to all supported services, validating every attribute name with installed `terraform` (`terraform validate` / schema check).
- Sync `registry/capabilities.yaml` with all newly added ops.
- Verify: `cd backend && go test -count=1 -race ./internal/route53/... ./internal/arena/... ./internal/registry/...`.

---

### Task 9: `scripts/verify-m17.sh`, Full Regression, Live Browser PTY Audit, Final `pro` Review & Handoff

- Create `scripts/verify-m17.sh` (`chmod +x`) covering CloudShell v2 tools, live PTY WebSocket (`cd`/`export`, resize, Ctrl+C, `?region=`, `$HOME`), IAM cross-account/`:root`/`SUSPENDED`/managed policies, global services & multi-region isolation, CloudWatch CBOR on `:4566` & HTTPS `:4567`, S3 virtual-hosted + `DeleteObjects` + presigned URL, EC2 pagination/wildcards, `route53:GetChange`, ending with 0 leaked Docker resources.
- Full verification (`go test -count=1 -race ./...`, `console-web`, `arena-web`, `verify-m17.sh`, `verify-m16.sh`, `verify-terraform.sh`, `verify-m6.sh`, `verify-m1.sh`).
- Live browser audit of interactive CloudShell xterm PTY (`Model: "flash"`).
- Final whole-branch `pro` code review + single remediation wave if needed + `flash` scoped re-review + clean SDD workspace + update Notion + Portuguese handoff with merge options (do NOT merge/push M17 without asking).
