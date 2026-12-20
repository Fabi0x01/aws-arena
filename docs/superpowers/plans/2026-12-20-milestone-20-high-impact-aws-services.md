# Milestone 20: High-Impact AWS Services (10 Emulator-Backed + 6 Go-Native) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add 16 high-impact AWS services to AWS Arena (10 mature `aws-emulator` services exposed end-to-end with protocol classification, IAM evaluation, official icons, and Console UI, plus 6 deep Go-native services backed by SQLite v3 and tightly integrated with IAM, STS, Organizations, EC2/VPC/TGW, CloudTrail, and Console Home), **plus Auto-Bootstrap AWS Organization & AWS Access Portal (`#portal`)** as the default Console entry screen when launching an AWS environment from the Arena Portal (live-reflecting Control Tower Landing Zone accounts, OUs, guardrails, active SCPs, and IAM/SSO profiles whenever the user returns to the portal), expanding `SERVICE_CATALOG` from 44 to 57 top-level services plus 3 native sub-views (`#eventbridge/pipes`, `#route53/resolver`, `#vpc/reachability-analyzer`).

**Architecture:** Bump SQLite schema and snapshot format cleanly from v2 to v3 (11 new session-scoped tables + `sessions.bootstrap_org`, backward-compatible v2→v3 migrations and v2 snapshot restores), add REST-JSON classifiers in `gateway/protocol_m20.go` and global service guards for `ce`/`budgets`/`billing`/`freetier`, implement 6 deeply integrated Go services (`ec2cp` Reachability Analyzer, `sso` + `identitystore` provisioning real `AWSReservedSSO_*` IAM roles, `billing` Cost Explorer/Budgets sharing the live pricing engine, `resgroups` cross-store Tag Editor & Resource Groups, `ram` cross-account Subnet/TGW sharing enforced in `ec2cp`, `securityhub` live FSBP/CIS 1.4 ASFF controls), auto-bootstrap an AWS Organization + default IAM Identity Center instance when `bootstrap_org: true` (default checked in `arena-web` Free Sandbox, defaulting `false` on raw API/scenarios for backward compatibility) landing on the live `<AccessPortalPage />` (`#portal`), sync 13 unique official AWS Architecture Icons (`07312026`), and build full Console pages/sub-views routed 100% through the Gateway.

**Tech Stack:** Go 1.26 (`CGO_ENABLED=0`, `modernc.org/sqlite`), React 19 / TypeScript / TanStack Query / Cloudscape (`apps/console-web`), AWS Architecture Icons `07312026`, `aws-arena/aws-emulator:local`.

**Spec:** Notion [Auditoria Pós-M15, Descoberta Visual & Roadmap AWS Arena (M16–M20)](https://app.notion.com/p/43cf32f191ca81daba4ccd2cfa944f4f).

## Global Constraints

- Base branch: `main` (`d0a3b90`, post-M19 merge); implement strictly inside `/Users/fabio/Projects/aws-arena/.worktrees/feat-milestone-20` on branch `feat/milestone-20`. Never edit `/Users/fabio/Projects/aws-arena` directly.
- Pure Go only (`CGO_ENABLED=0`).
- Prefix EVERY `node`/`npm`/`npx` command with `PATH="/opt/homebrew/opt/node@22/bin:$PATH"` (default Homebrew Node 25.6.1 crashes on missing `libsimdjson.29.dylib`).
- 100% Gateway routing: every Console read and mutation MUST pass through Gateway IAM evaluation and CloudTrail `AuditWriter` (use pure `/api/console/proxy` via `awsRest`/`awsJson`/`awsQuery` wherever possible; zero direct store bypasses).
- Persistence & Snapshot parity: all 11 new SQLite tables MUST have `session_id TEXT NOT NULL`, be listed in both `db.sessionScopedEphemeralTables` (30 → 41) and `arena.snapshotControlPlaneTables` (28 → 39), and use `ReadDB()` for reads and `WriteDB()` for writes. Keep all 6 new Go services stateless in memory (pure SQLite) or wire `ClearSession(sid)` into teardown and `onBeforeRestore`.
- Icon & test invariants: Every new top-level `SERVICE_CATALOG` entry MUST have a **unique**, sanitized SVG in `AWS_OFFICIAL_SERVICE_SVGS` (zero duplicates, zero `url(`, zero `#232f3d`/`#232f3e`/`#242f3e` — enforced by `M16IconsAndTheme.test.tsx:133-143,210-259`). Do NOT modify `scenarios/` (stays 62 — `TestAllCuratedScenariosValid62` in `backend/internal/arena/envelope_test.go:81`) or `backend/internal/study/` (stays 6/72/72 — `backend/internal/study/study_test.go`). Keep `HomeBoardWidgets` titles `"Cost and usage"` and `"Security"` unchanged (`M16ConsoleHomeBoard.test.tsx:162-171`).
- Zero Docker/kind leaks (`containers=0 networks=0 volumes=0 images=0 kind_clusters=0`).
- Do NOT merge or push `feat/milestone-20` without explicit user approval.

## Empirical `aws-emulator` Probe Matrix (verified live on HTTPS `:9297`)

Probed against `aws-arena/aws-emulator:local --auth off` using host AWS CLI v2.42.7:

| # | Service | SigV4 / CLI | Wire Protocol | Probe Status | Real Emulator Quirks & Placement Decision |
| - | ------- | ----------- | ------------- | ------------ | ----------------------------------------- |
| 1 | AppSync | `appsync` | REST-JSON (`/v1/apis`) | **PASS** | `create-graphql-api` & `list-graphql-apis` work natively (`emulator-native-dataplane`). |
| 2 | EventBridge Pipes | `pipes` | REST-JSON (`/v1/pipes`) | **PASS** | `create-pipe` / `list-pipes` / `describe-pipe` work natively. Mount as sub-view `#eventbridge/pipes` (reuses `svc-eventbridge.svg`). |
| 3 | Amazon SES / SES v2 | `ses` (`sesv2`) | Query XML (v1) + REST-JSON (v2 `/v2/email/...`) | **PASS** | `create-email-identity` & `list-email-identities` work; `send-email` enforces verified identity (`MessageRejected`); `create-configuration-set` returns empty HTTP 200 (CLI displays blank, yet `list-configuration-sets` shows it). |
| 4 | Amazon MSK | `kafka` | REST-JSON (`/api/v2/clusters`, `/v1/configurations`) | **PASS** | `list-clusters-v2`, `create-configuration`, `list-configurations` work; serverless `create-cluster-v2` validates `ClientAuthentication.Sasl.Iam.Enabled=true`. |
| 5 | Amazon MQ | `mq` | REST-JSON (`/v1/brokers`, `/v1/configurations`) | **PASS** | Full create/list for brokers and configurations works natively. |
| 6 | Route 53 Resolver | `route53resolver` | JSON 1.1 (`Route53Resolver.*`) | **PASS** | `list-resolver-endpoints` & `list-resolver-rules` work; seeds default `rslvr-autodefined-rr-internet-resolver`; `create-resolver-endpoint` requires ≥2 `IpAddresses`; `create-resolver-rule` requires a resolver endpoint ID. Mount as sub-view `#route53/resolver` (reuses `svc-route53.svg`). |
| 7 | AWS CodeDeploy | `codedeploy` (`aws deploy`) | JSON 1.1 (`CodeDeploy_20141006.*`) | **PASS** | CLI subcommand is `aws deploy` (not `aws codedeploy`). `create-application`, `create-deployment-group`, `list-applications`, `list-deployment-groups` work natively. |
| 8 | AWS Batch | `batch` | REST-JSON (`/v1/...`) | **PASS** | `describe-compute-environments`, `describe-job-queues`, `register-job-definition`, `list-jobs` work; `create-compute-environment` validates compute resources / service role; `submit-job` validates job queue. |
| 9 | Amazon Redshift | `redshift` | Query XML (`/`) | **PASS** | `create-cluster`, `describe-clusters`, `describe-cluster-subnet-groups` work; seeds `default` subnet group; `create-cluster-subnet-group` validates subnets inside emulator. |
| 10 | AWS AppConfig | `appconfig` | REST-JSON (`/applications`, `/deploymentstrategies`) | **PASS** | `create-application`, `list-applications`, `list-deployment-strategies` work; seeds `AppConfig.AllAtOnce`. |
| 11 | IAM Identity Center | `sso` / `identitystore` | JSON 1.1 (`SWBExternalService.*`, `AWSIdentityStore.*`) | **Go-native** | Emulator has empty stub disconnected from Go `iamStore`/`orgsStore`/`stsSvc`; must provision real `AWSReservedSSO_*` IAM roles in Go. |
| 12 | Billing / Cost Explorer / Budgets | `ce` / `budgets` / `billing` / `freetier` | JSON 1.1 | **Go-native** | Emulator returns `NotImplemented` for `ce:GetCostAndUsage` and `AccessDeniedException` for `budgets:DescribeBudgets`. |
| 13 | Resource Groups & Tag Editor | `resource-groups` / `tagging` | REST-JSON + JSON 1.1 (`ResourceGroupsTaggingAPI_20170126.*`) | **Go-native** | Emulator sees zero Go-store resources (`ec2_resources`, `iam_principals`, `lambda_tags`, `elbv2_resources`, `ecs_resources`, `eks_resources`, `ecr_repositories`, `org_tags`). |
| 14 | AWS RAM | `ram` | REST-JSON | **Go-native** | Must resolve Org/OU principals via `orgsStore` and be enforced inside `ec2cp` for real cross-account Subnet & TGW sharing. |
| 15 | AWS Security Hub | `securityhub` | REST-JSON | **Go-native** | Emulator returns `InvalidAccessException` and is blind to Go EC2/IAM/S3/EKS/ECR/ELBv2/CloudTrail state. |
| 16 | VPC Reachability Analyzer | `ec2` (`*NetworkInsights*`) | Query XML | **Go-native** | Must evaluate Go `ec2cp` VPC/Subnet/RTB/NACL/SG/IGW/NAT/Peering/TGW/VPCE/Instance graphs directly. Mount as sub-view `#vpc/reachability-analyzer`. |

## Review Focus

1. **Path-qualified SSO role IAM evaluation:** `AWSReservedSSO_<Name>_<8hex>` roles live at `/aws-reserved/sso.amazonaws.com/`, while `iam/eval.go:379-390` `normalizePrincipalARN` strips role paths (`arn:aws:sts::acct:assumed-role/Name/Sess → arn:aws:iam::acct:role/Name`). Without fallback lookup by `(AccountID, Kind=="role", Name)`, assumed SSO sessions hit implicit deny on every action. **Pinned by:** `backend/internal/iam/eval_path_m20_test.go` (Task 3).
2. **RAM cross-account `tgw_rtb` write rejection:** `ec2cp/store.go:46` rejects `Put` when `excluded.account_id != existing.account_id`. Cross-account `CreateTransitGatewayVpcAttachment` must pass `rtb.AccountID` (the TGW owner), not the caller's `account_id`. **Pinned by:** `backend/internal/ec2cp/ram_sharing_test.go` (Task 7).
3. **Dual-protocol `ses` (v1 Query XML vs v2 REST-JSON):** Both sign as SigV4 service `"ses"`. `classifySESv2` MUST execute strictly AFTER the Query/XML branch in `gateway/protocol.go:117-185` so `Action=VerifyEmailIdentity` and `POST /v2/email/identities` both classify cleanly without misrouting. **Pinned by:** `backend/internal/gateway/protocol_m20_test.go` (Task 1).
4. **Global Billing/CE/Budgets in non-`us-east-1` sessions:** Sessions started with `regions: ["eu-west-1"]` reject `ce`/`budgets`/`billing`/`freetier` with `InvalidRegion` unless added to `gateway.go:isGlobalService`, `bff/bff.go` global region pinning, and `awsClient.ts:GLOBAL_AWS_SERVICES`. **Pinned by:** `backend/internal/gateway/protocol_m20_test.go` (Task 1) and `backend/internal/billing/billing_test.go` (Task 5).
5. **Official AWS SVG uniqueness & sanitizer compliance:** `M16IconsAndTheme.test.tsx:133-143,210-259` rejects duplicate SVGs across `SERVICE_CATALOG` and forbids `url(` or `#232f3d`/`#232f3e`/`#242f3e` in `apps/console-web/src/icons/aws-official/*.svg`. Note that `Icon-package_07312026` has `Arch_AWS-Resource-Explorer_32.svg` (no `Arch_AWS-Resource-Groups_32.svg`), so `resource-groups` maps to that verified unique SVG; Pipes, Resolver, and Reachability Analyzer stay sub-views reusing parent icons. **Pinned by:** `M16IconsAndTheme.test.tsx` (Task 9).
6. **Auto-bootstrapped Organization vs `CreateOrganization` backward compatibility:** `orgs/service.go:70` returns `AlreadyInOrganizationException` if an Organization already exists, and legacy scripts (`verify-m2.sh`, `verify-m8.sh`) plus 3 curated scenarios (`m2-cross-account-assume-role`, `m2-scp-locks-out-workload`, `m5-sap-org-ou-move-scp-quarantine`) call `CreateOrganization` after starting a session. Therefore `StartSessionRequest.BootstrapOrg` MUST default to `false` on raw API calls (and always `false` for curated scenarios unless explicitly requested), while `apps/arena-web` Free Sandbox UI defaults the checkbox *"Initialize AWS Organization & Access Portal"* to `true` (`bootstrap_org: true`). **Pinned by:** `backend/internal/bff/access_portal_m20_test.go` and `apps/arena-web/src/__tests__/M20BootstrapOrg.test.tsx` (Task 4).

## File Structure Map

| Area | New Files | Modified Files |
| ---- | --------- | -------------- |
| DB & Snapshots | `backend/internal/db/m20_test.go`, `backend/internal/arena/m20_snapshot_test.go` | `backend/internal/db/{schema,migrations,db}.go`, `backend/internal/arena/snapshot.go` |
| Gateway & Registry | `backend/internal/gateway/{protocol_m20,protocol_m20_test}.go` | `registry/capabilities.yaml`, `backend/internal/gateway/{protocol,gateway,role_sync}.go`, `backend/internal/bff/bff.go` |
| EC2 Reachability & RAM | `backend/internal/ec2cp/{network_insights,network_insights_test,ram_sharing_test}.go` | `backend/internal/ec2cp/{service,ebs,store,vpc,ec2,tgw}.go` |
| IAM Identity Center | `backend/internal/sso/{model,store,service,identitystore,sso_test}.go`, `backend/internal/iam/eval_path_m20_test.go` | `backend/internal/iam/{eval,service}.go`, `backend/cmd/aws-arena/main.go` |
| Auto-Org & Access Portal | `backend/internal/bff/{access_portal,access_portal_m20_test}.go`, `apps/console-web/src/pages/AccessPortalPage.tsx`, `apps/console-web/src/__tests__/M20AccessPortal.test.tsx`, `apps/arena-web/src/__tests__/M20BootstrapOrg.test.tsx` | `backend/internal/arena/session.go`, `backend/internal/bff/bff.go`, `backend/cmd/aws-arena/main.go`, `apps/console-web/src/{api.ts,App.tsx,context/ConsoleContext.tsx,components/AwsTopHeader.tsx,hooks/useConsoleEvents.tsx}`, `apps/arena-web/src/{api.ts,App.tsx,components/ActiveSessionView.tsx}` |
| Billing / CE / Budgets | `backend/internal/billing/{model,store,estimator,service,billing_test}.go` | `backend/internal/bff/home_widgets.go`, `backend/cmd/aws-arena/main.go` |
| Resource Groups & Tags | `backend/internal/resgroups/{model,store,aggregator,service,resgroups_test}.go` | `backend/cmd/aws-arena/main.go` |
| AWS RAM | `backend/internal/ram/{model,store,service,ram_test}.go` | `backend/cmd/aws-arena/main.go` |
| Security Hub | `backend/internal/securityhub/{model,store,controls,service,securityhub_test}.go` | `backend/internal/bff/home_widgets.go`, `backend/cmd/aws-arena/main.go` |
| Icons & Shell Wiring | 13 `svc-*.svg` + 3 `res-*.svg` in `apps/console-web/src/icons/aws-official/` | `scripts/sync-aws-icons.mjs`, `apps/console-web/src/icons/{awsOfficialRegistry.ts,ServiceIcons.tsx,ResourceIcons.tsx}`, `apps/console-web/src/{serviceCatalog.ts,awsClient.ts,helpContent.ts,App.tsx}`, `apps/console-web/src/components/{ConsoleShell.tsx,HomeBoardWidgets.tsx}`, `apps/console-web/src/hooks/useConsoleEvents.tsx`, `apps/console-web/src/__tests__/M16IconsAndTheme.test.tsx` |
| Console UI Pages | `apps/console-web/src/pages/{AppSync,SES,MSK,MQ,CodeDeploy,Batch,Redshift,AppConfig,IAMIdentityCenter,Billing,ResourceGroups,RAM,SecurityHub}Page.tsx`, `apps/console-web/src/components/ReachabilityAnalyzerPanel.tsx`, `apps/console-web/src/__tests__/{M20EmulatorServices,M20NativeServices}.test.tsx` | `apps/console-web/src/pages/{EventBridgePage,Route53Page,VPCPage}.tsx`, `apps/console-web/src/App.tsx` |
| E2E Verification | `scripts/verify-m20.sh` | — |

---

### Task 1: SQLite Schema v2→v3, Snapshot v2→v3, Gateway Protocol Classifiers, Global Services, Proxy Aliases & `registry/capabilities.yaml`

**Files:**
- Modify: `backend/internal/db/{schema,migrations,db}.go`
- Modify: `backend/internal/arena/snapshot.go`
- Create: `backend/internal/gateway/protocol_m20.go`
- Modify: `backend/internal/gateway/{protocol,gateway,role_sync}.go`
- Modify: `backend/internal/bff/bff.go`
- Modify: `registry/capabilities.yaml`
- Test: `backend/internal/db/m20_test.go` (new), `backend/internal/arena/m20_snapshot_test.go` (new), `backend/internal/gateway/protocol_m20_test.go` (new)

**Interfaces:**
- Produces:
  - `db.CurrentSchemaVersion = 3` and 11 new tables (all with `session_id TEXT NOT NULL`): `sso_instances`, `sso_identities`, `sso_memberships`, `sso_permission_sets`, `sso_account_assignments`, `billing_budgets`, `resource_groups`, `resource_tags_overlay`, `ram_resource_shares`, `ram_associations`, `sechub_state`.
  - `arena.SnapshotSchemaVersion = 3` with 39 tables in `snapshotControlPlaneTables`.
  - `gateway.classifyM20REST(p *ParsedRequest, r *http.Request, body []byte) bool` invoked from `ClassifyRequest` strictly after the Query/XML branch (`protocol.go:117-185`).
  - `iamActionPrefix("tagging") == "tag"` in `protocol.go:40-45`.
  - `isGlobalService`: adds `"ce"`, `"budgets"`, `"billing"`, `"freetier"`.
  - `bff.mapSigV4Service`: adds `"msk"->"kafka"`, `"sesv2"->"ses"`, `"identitycenter"->"sso"`, `"billing"->"ce"`, `"resourcegroupstaggingapi"->"tagging"` + fallback `IsSupported` aliases in `POST /api/console/proxy` (`bff.go:1774-1787`) + global pinning to `"us-east-1"` for `ce`, `budgets`, `billing`, `freetier` (`bff.go:1710-1726`).

**Schema v3 DDL (exact tables to add to both `schemaSQL` and `v3TablesSQL`):**
```sql
CREATE TABLE IF NOT EXISTS sso_instances (
    session_id TEXT NOT NULL,
    instance_arn TEXT NOT NULL,
    identity_store_id TEXT NOT NULL,
    name TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'ACTIVE',
    created_at TEXT NOT NULL,
    PRIMARY KEY (session_id, instance_arn)
);

CREATE TABLE IF NOT EXISTS sso_identities (
    session_id TEXT NOT NULL,
    identity_store_id TEXT NOT NULL,
    id TEXT NOT NULL,
    kind TEXT NOT NULL, -- 'user' | 'group'
    name TEXT NOT NULL, -- UserName | DisplayName
    data_json TEXT NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (session_id, identity_store_id, id)
);
CREATE INDEX IF NOT EXISTS idx_sso_identities_kind_name ON sso_identities(session_id, identity_store_id, kind, name);

CREATE TABLE IF NOT EXISTS sso_memberships (
    session_id TEXT NOT NULL,
    identity_store_id TEXT NOT NULL,
    membership_id TEXT NOT NULL,
    group_id TEXT NOT NULL,
    member_user_id TEXT NOT NULL,
    PRIMARY KEY (session_id, identity_store_id, membership_id)
);
CREATE INDEX IF NOT EXISTS idx_sso_memberships_group ON sso_memberships(session_id, identity_store_id, group_id);
CREATE INDEX IF NOT EXISTS idx_sso_memberships_user ON sso_memberships(session_id, identity_store_id, member_user_id);

CREATE TABLE IF NOT EXISTS sso_permission_sets (
    session_id TEXT NOT NULL,
    instance_arn TEXT NOT NULL,
    permission_set_arn TEXT NOT NULL,
    name TEXT NOT NULL,
    data_json TEXT NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (session_id, permission_set_arn)
);

CREATE TABLE IF NOT EXISTS sso_account_assignments (
    session_id TEXT NOT NULL,
    instance_arn TEXT NOT NULL,
    account_id TEXT NOT NULL,
    permission_set_arn TEXT NOT NULL,
    principal_type TEXT NOT NULL, -- 'USER' | 'GROUP'
    principal_id TEXT NOT NULL,
    role_arn TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    PRIMARY KEY (session_id, instance_arn, account_id, permission_set_arn, principal_type, principal_id)
);
CREATE INDEX IF NOT EXISTS idx_sso_assignments_acct_ps ON sso_account_assignments(session_id, account_id, permission_set_arn);

CREATE TABLE IF NOT EXISTS billing_budgets (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    budget_name TEXT NOT NULL,
    data_json TEXT NOT NULL,
    notifications_json TEXT NOT NULL DEFAULT '[]',
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, account_id, budget_name)
);

CREATE TABLE IF NOT EXISTS resource_groups (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    name TEXT NOT NULL,
    arn TEXT NOT NULL,
    data_json TEXT NOT NULL,
    tags_json TEXT NOT NULL DEFAULT '{}',
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, arn)
);
CREATE INDEX IF NOT EXISTS idx_resource_groups_acct_reg ON resource_groups(session_id, account_id, region);

CREATE TABLE IF NOT EXISTS resource_tags_overlay (
    session_id TEXT NOT NULL,
    resource_arn TEXT NOT NULL,
    key TEXT NOT NULL,
    value TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, resource_arn, key)
);

CREATE TABLE IF NOT EXISTS ram_resource_shares (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    share_arn TEXT NOT NULL,
    data_json TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, share_arn)
);
CREATE INDEX IF NOT EXISTS idx_ram_shares_acct_reg ON ram_resource_shares(session_id, account_id, region);

CREATE TABLE IF NOT EXISTS ram_associations (
    session_id TEXT NOT NULL,
    share_arn TEXT NOT NULL,
    association_type TEXT NOT NULL, -- 'RESOURCE' | 'PRINCIPAL'
    associated_entity TEXT NOT NULL,
    resource_type TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'ASSOCIATED',
    created_at TEXT NOT NULL,
    PRIMARY KEY (session_id, share_arn, association_type, associated_entity)
);
CREATE INDEX IF NOT EXISTS idx_ram_assoc_entity ON ram_associations(session_id, association_type, associated_entity);

CREATE TABLE IF NOT EXISTS sechub_state (
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    region TEXT NOT NULL,
    kind TEXT NOT NULL, -- 'hub' | 'standard' | 'control' | 'finding_override' | 'imported_finding'
    key TEXT NOT NULL,
    data_json TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, account_id, region, kind, key)
);
```

- [ ] **Step 1: Write failing tests**
  - `backend/internal/db/m20_test.go`: `TestMigrateV2ToV3AndRejectsFutureVersion` (seed v2 DB, reopen, assert `user_version == 3`, all 11 tables exist, `sessions.bootstrap_org` column exists with default `0`, `len(sessionScopedEphemeralTables) == 41`, `PurgeSessionData` clears new tables; set `user_version = 99`, reopen must fail before DDL).
  - `backend/internal/arena/m20_snapshot_test.go`: `TestSnapshotV2RestoresOntoV3AndV3RoundTrip` (restore a crafted v2 snapshot clearing new v3 tables; create v3 snapshot containing rows in `sso_instances` and `billing_budgets`, delete rows, restore, assert rows restored).
  - `backend/internal/gateway/protocol_m20_test.go`: `TestClassifyM20RESTAndDualSES` (table-driven tests for `appsync`, `pipes`, `ses` v1 Query `VerifyEmailIdentity` vs v2 REST `POST /v2/email/identities`, `kafka` `/api/v2/clusters` & `/v1/configurations`, `mq` `/v1/brokers`, `batch` `/v1/submitjob`, `appconfig` `/applications`, `resource-groups` `/groups-list` & `/resources/{arn}/tags`, `ram` `/createresourceshare`, `securityhub` `/accounts` & `PATCH /standards/control/<escaped-arn>`, `tagging` prefix → `tag:GetResources`, and `isGlobalService` returning true for `ce`, `budgets`, `billing`, `freetier`).
- [ ] **Step 2: Run tests to verify failure**
  - Run: `cd backend && go test -count=1 -race ./internal/db ./internal/arena ./internal/gateway`
  - Expected: FAIL (`CurrentSchemaVersion` is 2, classifiers undefined).
- [ ] **Step 3: Implement schema v3, snapshot v3, `gateway/protocol_m20.go`, global guards, `role_sync.go`, `bff.go` aliases, and `registry/capabilities.yaml`**
  - Update `db/schema.go` (add the 11 new tables + `bootstrap_org INTEGER NOT NULL DEFAULT 0` on `sessions`), `db/migrations.go` (`CurrentSchemaVersion = 3`, `migrateV2ToV3` with guarded `ALTER TABLE sessions ADD COLUMN bootstrap_org INTEGER NOT NULL DEFAULT 0`), `db/db.go` (`sessionScopedEphemeralTables` += 11 tables).
  - Update `arena/snapshot.go` (`SnapshotSchemaVersion = 3`, `snapshotControlPlaneTables` += 11 tables).
  - Implement `gateway/protocol_m20.go` (`classifyAppSync`, `classifyPipes`, `classifySESv2`, `classifyKafka`, `classifyMQ`, `classifyBatch`, `classifyAppConfig`, `classifyResourceGroups`, `classifyRAM`, `classifySecurityHub` using `r.URL.EscapedPath()` for `%2F` ARNs). Wire in `protocol.go` AFTER Query/XML check; add `case "tagging": return "tag"` in `iamActionPrefix`.
  - Add `"ce"`, `"budgets"`, `"billing"`, `"freetier"` to `isGlobalService` (`gateway.go:1523-1530`).
  - Add execution role ARN extraction in `role_sync.go` for `pipes` (`RoleArn`), `codedeploy` (`serviceRoleArn`), `batch` (`serviceRole`, `jobRoleArn`, `executionRoleArn`), `appsync` (`serviceRoleArn`).
  - Update `bff/bff.go` global pinning (`us-east-1` for `ce`, `budgets`, `billing`, `freetier`), `mapSigV4Service` aliases, and `IsSupported` fallback aliases.
  - Add all 16 services + 6 EC2 `*NetworkInsights*` operations to `registry/capabilities.yaml` (all `verified: true` for implemented ops, accurate tiers: `emulator-native-dataplane` for the 10 emulator services, `go-authoritative` for the 6 Go services).
- [ ] **Step 4: Run tests to verify pass**
  - Run: `cd backend && go test -count=1 -race ./internal/db ./internal/arena ./internal/gateway ./internal/registry ./internal/bff && CGO_ENABLED=0 go build ./...`
  - Expected: PASS.
- [ ] **Step 5: Commit**
  - `git commit -m "feat(m20): add schema/snapshot v3, M20 protocol classifiers, global guards, and capability registry entries"`

---

### Task 2: VPC Reachability Analyzer (`ec2cp/network_insights.go`) & TGW/LT Tagging Fix

**Files:**
- Create: `backend/internal/ec2cp/network_insights.go`
- Modify: `backend/internal/ec2cp/service.go` (wire `handleNetworkInsights`), `backend/internal/ec2cp/ebs.go` (add `tgw-`, `tgw-attach-`, `tgw-rtb-`, `lt-` to `resourceKindFromID` and `DescribeTags`)
- Test: `backend/internal/ec2cp/network_insights_test.go` (new)

**Interfaces:**
- Consumes: `ec2cp.Store`, `ec2cp.ResolveTGWRoutes` (`ec2cp/tgw_routes.go:10-39`), existing `VPC`/`Subnet`/`RouteTable`/`NetworkAcl`/`SecurityGroup`/`InternetGateway`/`NatGateway`/`VpcPeering`/`VpcEndpoint`/`Instance`/`TransitGateway*` models (`ec2cp/model.go`).
- Produces: EC2 Query actions `CreateNetworkInsightsPath`, `DescribeNetworkInsightsPaths`, `DeleteNetworkInsightsPath`, `StartNetworkInsightsAnalysis`, `DescribeNetworkInsightsAnalyses`, `DeleteNetworkInsightsAnalysis` stored in `ec2_resources` (`kind="nip"` and `kind="nia"`). Zero new tables or migrations needed.

- [ ] **Step 1: Write failing test `backend/internal/ec2cp/network_insights_test.go`**
  - `TestReachabilitySameVPCHappyPath` → `networkPathFound == true`, forward & return path components include Instance → SG → NACL → RTB → NACL → SG → Instance.
  - `TestReachabilityBlockedBySGAndFixed` → `networkPathFound == false` with `explanationCode == "SECURITY_GROUP_DENIES"` → authorize ingress TCP/443 → re-run analysis → `true`.
  - `TestReachabilityBlockedByNACLOutboundAndReturnEphemeral` → deny outbound rule (`ACL_RULE_DENIES`); also test inbound-only allow without ephemeral `1024-65535` return rule (`RETURN_ACL_RULE_DENIES`).
  - `TestReachabilityPeeringPendingVsActive` → `pending-acceptance` returns `PEERING_NOT_ACTIVE`; accept peering → `true`.
  - `TestReachabilityTGWStaticAndBlackhole` → blackhole route returns `TGW_BLACKHOLE_ROUTE`; active static/propagated route succeeds.
  - `TestReachabilityIGWAndNAT` → private subnet without NAT returns `NO_ROUTE`; NAT in public subnet with IGW route succeeds.
  - `TestDescribeTagsSupportsTGWAndLaunchTemplate` → `CreateTags`/`DescribeTags` works for `tgw-*`, `tgw-attach-*`, `tgw-rtb-*`, and `lt-*`.
- [ ] **Step 2: Run test to verify failure**
  - Run: `cd backend && go test -count=1 -race ./internal/ec2cp -run 'TestReachability|TestDescribeTagsSupportsTGW'`
  - Expected: FAIL (`UnsupportedOperation`).
- [ ] **Step 3: Implement `network_insights.go` and update `service.go` / `ebs.go`**
  - Implement hop-by-hop deterministic analyzer: resolve source/dest (`i-*`, `igw-*`, `nat-*`, `vpce-*`, `tgw-*`, `pcx-*`, or IP CIDR), check instance state (`INSTANCE_STOPPED`), source SG egress, source subnet NACL outbound, RTB longest-prefix match (`NO_ROUTE`), intermediate hop state (`IGW_NOT_ATTACHED`, `NAT_NOT_AVAILABLE`, `PEERING_NOT_ACTIVE`, `TGW_BLACKHOLE_ROUTE`, `VPCE_NOT_AVAILABLE`), dest subnet NACL inbound, dest SG ingress, dest instance state, and reverse-path stateless NACL ephemeral-port check (`1024-65535`).
  - Emit standard AWS XML (`CreateNetworkInsightsPathResponse`, `DescribeNetworkInsightsPathsResponse`, `StartNetworkInsightsAnalysisResponse`, `DescribeNetworkInsightsAnalysesResponse`, etc.) with `<networkPathFound>`, `<forwardPathComponentSet>`, `<returnPathComponentSet>`, and `<explanationSet>`.
  - Update `ebs.go` `resourceKindFromID` and `DescribeTags` for `tgw-`, `tgw-attach-`, `tgw-rtb-`, `lt-`.
- [ ] **Step 4: Run tests to verify pass**
  - Run: `cd backend && go test -count=1 -race ./internal/ec2cp/... && CGO_ENABLED=0 go build ./...`
  - Expected: PASS.
- [ ] **Step 5: Commit**
  - `git commit -m "feat(m20): add EC2 VPC Reachability Analyzer and TGW/LT tag support"`

---

### Task 3: IAM Identity Center (`backend/internal/sso/`) + Path-Qualified Role IAM Fix

**Files:**
- Modify: `backend/internal/iam/{eval,service}.go`
- Create: `backend/internal/iam/eval_path_m20_test.go`
- Create: `backend/internal/sso/{model,store,service,identitystore,sso_test}.go`
- Modify: `backend/cmd/aws-arena/main.go` (register `"sso"` and `"identitystore"` on `gw` and `internalGW`)

**Interfaces:**
- Consumes: `db.Store`, `iam.Store`, `iam.Evaluator`, `orgs.Store`, `sts.Service`, `iam.LookupAWSManagedPolicy`.
- Produces:
  - `sso.NewService(store *db.Store, iamStore *iam.Store, eval *iam.Evaluator, orgsStore *orgs.Store) *sso.Service` implementing `gateway.ServiceHandler` for both `"sso"` (`SWBExternalService.*`) and `"identitystore"` (`AWSIdentityStore.*`) — plus `EnsureDefaultInstance(ctx context.Context, sessionID string) (*Instance, error)` (idempotent; consumed by Task 4).
  - IAM `eval.go:collectIdentityDocs` fallback: when `snap.principals[lookupARN]` misses on an `assumed-role` ARN, match `(p.AccountID == acct && p.Kind == "role" && p.Name == roleName)` so `/aws-reserved/sso.amazonaws.com/AWSReservedSSO_<Name>_<8hex>` roles evaluate identically to AWS.

- [ ] **Step 1: Write failing tests**
  - `backend/internal/iam/eval_path_m20_test.go`: `TestEvalResolvesPathQualifiedSSORole` (create role via `CreateRoleWithPath(ctx, sid, acct, "/aws-reserved/sso.amazonaws.com/", "AWSReservedSSO_RO_12345678", trust)`, attach `ReadOnlyAccess`, evaluate caller `arn:aws:sts::<acct>:assumed-role/AWSReservedSSO_RO_12345678/alice` → `s3:ListAllMyBuckets` ALLOWED, `s3:PutObject` DENIED).
  - `backend/internal/sso/sso_test.go`: `TestSSOEndToEndProvisionAssumeAndDeprovision` (call `ListInstances` auto-bootstrapping default instance, create user & group & membership in `identitystore`, create permission set, attach `ReadOnlyAccess` + inline policy, `CreateAccountAssignment` to member account → verify real `AWSReservedSSO_*` role exists in `iamStore` at `/aws-reserved/sso.amazonaws.com/` → `sts.AssumeRoleInternal` → `eval.Evaluate` allows read & denies write → `DeleteAccountAssignment` removes provisioned role once last assignment for `(account, permissionSet)` is deleted).
- [ ] **Step 2: Run tests to verify failure**
  - Run: `cd backend && go test -count=1 -race ./internal/iam -run TestEvalResolvesPathQualifiedSSORole`
  - Expected: FAIL (implicit deny because role path stripped).
- [ ] **Step 3: Fix `iam/eval.go` + `iam/service.go`, implement `backend/internal/sso/`, wire in `main.go`**
  - Update `collectIdentityDocs` (`iam/eval.go:338-343`) and role lookup helpers in `iam/service.go` (`GetRole`, `DeleteRole`, `AttachRolePolicy`, `PutRolePolicy`, etc.) to fall back to matching `(AccountID, Kind=="role", Name)` when exact `/` ARN misses.
  - Implement `sso` (`ListInstances`, `CreateInstance`, `CreatePermissionSet`, `DescribePermissionSet`, `UpdatePermissionSet`, `ListPermissionSets`, `DeletePermissionSet`, `AttachManagedPolicyToPermissionSet`, `DetachManagedPolicyFromPermissionSet`, `ListManagedPoliciesInPermissionSet`, `PutInlinePolicyToPermissionSet`, `GetInlinePolicyForPermissionSet`, `DeleteInlinePolicyFromPermissionSet`, `CreateAccountAssignment`, `DeleteAccountAssignment`, `ListAccountAssignments`, `ListAccountsForProvisionedPermissionSet`, `ProvisionPermissionSet`) and `identitystore` (`CreateUser`, `DescribeUser`, `ListUsers`, `DeleteUser`, `CreateGroup`, `DescribeGroup`, `ListGroups`, `DeleteGroup`, `CreateGroupMembership`, `DeleteGroupMembership`, `ListGroupMemberships`, `ListGroupMembershipsForMember`).
  - Pure SQLite state (zero in-memory cache needing `onBeforeRestore` clearing).
  - Register `"sso"` and `"identitystore"` on both `gw` and `internalGW` in `main.go`.
- [ ] **Step 4: Run tests to verify pass**
  - Run: `cd backend && go test -count=1 -race ./internal/iam/... ./internal/sso/... ./cmd/aws-arena/... && CGO_ENABLED=0 go build ./...`
  - Expected: PASS.
- [ ] **Step 5: Commit**
  - `git commit -m "feat(m20): add IAM Identity Center (sso-admin + identitystore) with real IAM role provisioning"`

---

### Task 4: Auto-Bootstrap AWS Organization & AWS Access Portal (`#portal`)

**Files:**
- Modify: `backend/internal/arena/session.go` (`StartSessionRequest.BootstrapOrg`, `Session.BootstrapOrg`, persist/load `bootstrap_org` in `INSERT`/`SELECT`/`scanFullSession`)
- Modify: `backend/cmd/aws-arena/main.go` (in `runner.OnSessionStarted`, when `sess.BootstrapOrg`, call `orgsSvc.CreateOrganization(ctx, sess.ID, sess.AccountID, "ALL")` + `ssoSvc.EnsureDefaultInstance(ctx, sess.ID)` with default user `arena-admin` and default Permission Set `AdministratorAccess` assigned to the management account)
- Create: `backend/internal/bff/access_portal.go`
- Modify: `backend/internal/bff/bff.go` (add `"access_portal": sess.BootstrapOrg` and `"organization_id"` to `GET /api/console/session`; mount `GET /api/console/access-portal` and `POST /api/console/access-portal/credentials`)
- Modify: `apps/arena-web/src/{api.ts,App.tsx,components/ActiveSessionView.tsx}` (add `bootstrap_org` to `Session` and `startSession`; checkbox *"Initialize AWS Organization & Access Portal"* checked by default in Free Sandbox; `AWS Access Portal` badge in `ActiveSessionView`)
- Create: `apps/console-web/src/pages/AccessPortalPage.tsx`
- Modify: `apps/console-web/src/{api.ts,App.tsx,context/ConsoleContext.tsx,components/AwsTopHeader.tsx,hooks/useConsoleEvents.tsx}`
- Test: `backend/internal/bff/access_portal_m20_test.go` (new), `apps/console-web/src/__tests__/M20AccessPortal.test.tsx` (new), `apps/arena-web/src/__tests__/M20BootstrapOrg.test.tsx` (new)

**Interfaces:**
- Consumes: `orgs.Service`, `controltower.Service`, `sso.Service` (`EnsureDefaultInstance`, `ListInstances`, `ListPermissionSets`, `ListAccountAssignments`), `iam.Store`, `sts.Service`, `gateway.Gateway`.
- Produces:
  - `GET /api/console/access-portal` returning:
    `{ organization: { id, arn, master_account_id, feature_set } | null, identity_store_id, portal_user, landing_zone: { status, regions } | null, accounts: [{ id, name, email, status, parent_id, ou_path, control_tower_governed, enabled_controls_count, scps: string[], profiles: [{ role_name, display_name, role_arn, source: "management"|"org"|"sso"|"iam", permission_set_arn?, managed_policies?: string[] }] }] }`
    Always evaluates using `DefaultCaller(sess.ID)` (management/portal identity) so returning to `#portal` while assumed into a restricted member account still displays all org accounts and allows switching. Never exposes secrets.
  - `POST /api/console/access-portal/credentials` accepting `{ account_id, role_arn, role_name }` and returning `{ account_id, principal_arn, access_key_id, secret_access_key, session_token?, expires_at, cli_env, credentials_ini }` via Gateway `sts:AssumeRole` (`from_management: true`) without overwriting the active `arena_console_ak` cookie.
  - Hash route `#portal` (`{ service: "portal", view: "accounts" }`); when `window.location.hash` is empty AND `session.access_portal === true`, `App.tsx` renders `<AccessPortalPage />` (standalone portal chrome, no service sidebar) as the Console entry screen; when `session.access_portal` is falsy/undefined, empty hash continues to render `<HomePage />` (preserving 100% of existing `console-web` tests).
  - `AwsTopHeader.tsx` account menu adds **"AWS access portal"** item navigating to `#portal` so users can configure Control Tower / Organizations / SSO and immediately return to see newly enrolled accounts (`Log Archive`, `Audit`, custom accounts), OUs (`Security`, `Sandbox`), active guardrails/SCPs, and provisioned `AWSReservedSSO_*` profiles.
  - `useConsoleEvents.tsx` invalidates `["console", "access-portal"]` on `organizations`, `controltower`, `sso`, and `iam` resource changes.

- [ ] **Step 1: Write failing tests**
  - `backend/internal/bff/access_portal_m20_test.go`:
    - `TestBootstrapOrgCreatesOrgAndSSOInstanceOnlyWhenEnabled` (`bootstrap_org: true` creates Organization + default SSO instance + `arena-admin` user + `AdministratorAccess` permission set; `bootstrap_org: false` leaves Organization uncreated so legacy `CreateOrganization` calls succeed).
    - `TestAccessPortalReflectsControlTowerAndSSOProfiles` (start with `bootstrap_org: true`, run `controltower.CreateLandingZone`, create an `sso` account assignment for `Audit` account → `GET /api/console/access-portal` returns `Management` (`Root`), `Log Archive` (`Root / Security`, `control_tower_governed: true`), and `Audit` (`Root / Security`, `control_tower_governed: true`) with `OrganizationAccountAccessRole`, `AWSReservedSSO_*` profile, enabled controls count, and attached SCP names — even when the caller cookie is switched to a restricted member role!).
    - `TestAccessPortalCredentialsDoesNotOverwriteCookie` (`POST /api/console/access-portal/credentials` returns temporary `ASIA*` creds, `cli_env`, and `credentials_ini` via Gateway `sts:AssumeRole` without setting/mutating `arena_console_ak`).
  - `apps/console-web/src/__tests__/M20AccessPortal.test.tsx`:
    - Empty hash + `session.access_portal: true` renders `AccessPortalPage` (not `HomePage`); expanding an account shows OU path, Control Tower badge, SCP list, and IAM/SSO profiles.
    - Clicking `"Management console"` calls `POST /api/console/switch-role` and navigates to `#home`.
    - Clicking `"Access keys"` calls `POST /api/console/access-portal/credentials` and opens modal displaying `cli_env` and `~/.aws/credentials` INI block.
    - `AwsTopHeader` `"AWS access portal"` menu item navigates back to `#portal`.
    - Empty hash + `session.access_portal` falsy/undefined continues to render `HomePage`.
  - `apps/arena-web/src/__tests__/M20BootstrapOrg.test.tsx`:
    - Free Sandbox checkbox *"Initialize AWS Organization & Access Portal"* defaults to checked and sends `bootstrap_org: true` in `POST /api/arena/sessions`; unchecking sends `bootstrap_org: false`; `ActiveSessionView` displays `AWS Access Portal` badge when `session.bootstrap_org` is true.
- [ ] **Step 2: Run tests to verify failure**
  - Run: `cd backend && go test -count=1 -race ./internal/bff -run TestAccessPortal\|TestBootstrapOrg`
  - Expected: FAIL (`BootstrapOrg` and `/api/console/access-portal` undefined).
- [ ] **Step 3: Implement backend bootstrap + BFF endpoints + `arena-web` toggle + `console-web` `AccessPortalPage`**
  - Persist `bootstrap_org` in `arena/session.go` (`StartSessionRequest`, `Session`, `INSERT`/`SELECT`/`scanFullSession`). Note: default `false` on raw API calls and curated scenarios.
  - Add `EnsureDefaultInstance(ctx, sid)` helper on `sso.Service` (idempotent; seeds instance, `arena-admin` user, and `AdministratorAccess` permission set assigned to management account). Invoke `orgsSvc.CreateOrganization` + `ssoSvc.EnsureDefaultInstance` in `runner.OnSessionStarted` (`main.go`) when `sess.BootstrapOrg` is true.
  - Implement `backend/internal/bff/access_portal.go` (`GET /api/console/access-portal` and `POST /api/console/access-portal/credentials`) and wire `"access_portal"` + `"organization_id"` into `GET /api/console/session`.
  - Update `apps/arena-web/src/{api.ts,App.tsx,components/ActiveSessionView.tsx}`.
  - Create `apps/console-web/src/pages/AccessPortalPage.tsx` (AWS Access Portal layout: header, search bar, expandable account cards with OU/Control Tower/SCP badges, profile rows with `"Management console"` + `"Access keys"` modal, plus quick links to Organizations / Control Tower / IAM Identity Center) and wire `#portal` in `ConsoleContext.tsx`, `App.tsx`, `AwsTopHeader.tsx`, and `useConsoleEvents.tsx`.
- [ ] **Step 4: Run tests & builds to verify pass**
  - Run: `cd backend && go test -count=1 -race ./internal/arena/... ./internal/bff/... ./internal/sso/... ./cmd/aws-arena/... && CGO_ENABLED=0 go build ./...`
  - Run: `cd apps/console-web && PATH="/opt/homebrew/opt/node@22/bin:$PATH" npx tsc --noEmit && PATH="/opt/homebrew/opt/node@22/bin:$PATH" npx vitest run --testTimeout=30000 src/__tests__/M20AccessPortal.test.tsx && PATH="/opt/homebrew/opt/node@22/bin:$PATH" npm run build`
  - Run: `cd apps/arena-web && PATH="/opt/homebrew/opt/node@22/bin:$PATH" npx tsc --noEmit && PATH="/opt/homebrew/opt/node@22/bin:$PATH" npx vitest run --testTimeout=30000 && PATH="/opt/homebrew/opt/node@22/bin:$PATH" npm run build`
  - Expected: PASS.
- [ ] **Step 5: Commit**
  - `git commit -m "feat(m20): auto-bootstrap AWS Organization and add AWS Access Portal entry screen"`

---

### Task 5: Billing, Cost Explorer & Budgets (`backend/internal/billing/`)

**Files:**
- Create: `backend/internal/billing/{model,store,estimator,service,billing_test}.go`
- Modify: `backend/internal/bff/home_widgets.go` (reuse `billing.Estimator` preserving exact JSON response shape)
- Modify: `backend/cmd/aws-arena/main.go` (register `"ce"`, `"budgets"`, `"billing"`, `"freetier"` on `gw` and `internalGW`)

**Interfaces:**
- Consumes: `db.Store`, `ec2cp.Store`, `elbv2.Store`, `ecs.Store`, `eks.Store`, `lambda.Store`, optional Gateway callback for RDS/ElastiCache (`WithInternalCall`).
- Produces:
  - `billing.Estimator` with `EstimateSession(ctx context.Context, sid string) ([]LineItem, CostSummary)` (shared by `ce`, `budgets`, `freetier`, and `bff/home_widgets.go`).
  - `billing.NewService(store *db.Store, est *Estimator) *billing.Service` implementing `gateway.ServiceHandler` for `"ce"` (`AWSInsightsIndexService`), `"budgets"` (`AWSBudgetServiceGateway`), `"billing"` (`AWSBilling`), `"freetier"` (`AWSFreeTierService`).

- [ ] **Step 1: Write failing test `backend/internal/billing/billing_test.go`**
  - `TestCostExplorerGroupsByServiceRegionAccountAndTag` (seed EC2 `m5.xlarge`, EBS `gp3` 100GB, NAT GW, EKS cluster, running ECS task → assert `GetCostAndUsage` returns non-zero `BlendedCost`/`UnblendedCost`, correct `GROUP BY` `SERVICE`, `REGION`, `LINKED_ACCOUNT`, `TAG:env`).
  - `TestCostForecastAndBudgetsCalculatedSpend` (`GetCostForecast` returns EOM estimate >= MTD; `CreateBudget` limit `$10.00` reports `CalculatedSpend.ActualSpend` exceeding threshold in `DescribeBudgets`; `UpdateBudget`/`DeleteBudget` persist cleanly).
  - `TestBillingGlobalServiceFromNonUsEast1Session` (session with `regions: ["eu-west-1"]` calls `ce:GetCostAndUsage` and `budgets:DescribeBudgets` via Gateway with `us-east-1` → HTTP 200).
- [ ] **Step 2: Run test to verify failure**
  - Run: `cd backend && go test -count=1 -race ./internal/billing`
  - Expected: FAIL (package/methods missing).
- [ ] **Step 3: Implement `backend/internal/billing/`, refactor `bff/home_widgets.go`, wire in `main.go`**
  - Move rate tables from `bff/home_widgets.go:15-20,80-119` into `billing/estimator.go` (EC2, EBS, NAT GW, EIP, TGW, VPCE, ALB/NLB, ECS tasks, EKS `$0.10/hr`, Lambda, plus optional RDS/ElastiCache).
  - Implement `ce` (`GetCostAndUsage`, `GetCostForecast`, `GetDimensionValues`, `GetTags`), `budgets` (`CreateBudget`, `DescribeBudget`, `DescribeBudgets`, `UpdateBudget`, `DeleteBudget`, `CreateNotification`, `DescribeNotificationsForBudget`, `DeleteNotification`), `billing` (`ListBillingViews`), `freetier` (`GetFreeTierUsage`).
  - Update `bff/home_widgets.go` cost summary to delegate to `billing.Estimator` without changing any JSON field name.
  - Register `"ce"`, `"budgets"`, `"billing"`, `"freetier"` on both `gw` and `internalGW` in `main.go`.
- [ ] **Step 4: Run tests to verify pass**
  - Run: `cd backend && go test -count=1 -race ./internal/billing/... ./internal/bff/... ./cmd/aws-arena/... && CGO_ENABLED=0 go build ./...`
  - Expected: PASS.
- [ ] **Step 5: Commit**
  - `git commit -m "feat(m20): add Billing, Cost Explorer, Budgets, and Free Tier backed by shared live estimator"`

---

### Task 6: Resource Groups & Tag Editor (`backend/internal/resgroups/`)

**Files:**
- Create: `backend/internal/resgroups/{model,store,aggregator,service,resgroups_test}.go`
- Modify: `backend/cmd/aws-arena/main.go` (register `"tagging"` and `"resource-groups"` on `gw` and `internalGW`)

**Interfaces:**
- Consumes: `db.Store` (`ReadDB()`/`WriteDB()`), `iam.Store`, `iam.Evaluator`, `lambda.Store`, `ec2cp.Store`, `elbv2.Store`, `ecr.Store`, `ecs.Store`, `eks.Store`, `orgs.Store`.
- Produces:
  - `resgroups.NewService(...) *resgroups.Service` implementing `gateway.ServiceHandler` for `"tagging"` (`ResourceGroupsTaggingAPI_20170126`: `GetResources`, `TagResources`, `UntagResources`, `GetTagKeys`, `GetTagValues`) and `"resource-groups"` (REST-JSON: `CreateGroup`, `GetGroup`, `ListGroups`, `GetGroupQuery`, `UpdateGroupQuery`, `DeleteGroup`, `ListGroupResources`, `SearchResources`, `GetTags`, `Tag`, `Untag`).

- [ ] **Step 1: Write failing test `backend/internal/resgroups/resgroups_test.go`**
  - `TestTaggingCrossStoreGetAndMutate` (seed EC2 VPC, IAM role, Lambda function, ECS cluster, and tag an S3 emulator ARN via `TagResources` → assert `GetResources` returns all 5 filtered by `TagFilters` and `ResourceTypeFilters`; verify `TagResources` writes through to `ec2_resources` and `lambda_tags`, and S3 ARN persists in `resource_tags_overlay`; `UntagResources` removes tags; `GetTagKeys`/`GetTagValues` match).
  - `TestResourceGroupsQueryFilters` (`CreateGroup` with `TAG_FILTERS_1_0` `{Key: "env", Values: ["prod"]}` → `ListGroupResources` returns only matching ARNs → `UpdateGroupQuery` updates match set → `DeleteGroup` removes group).
  - `TestTaggingIAMEvaluationUsesTagPrefix` (policy denying `tag:GetResources` denies `ResourceGroupsTaggingAPI_20170126.GetResources` via Gateway).
- [ ] **Step 2: Run test to verify failure**
  - Run: `cd backend && go test -count=1 -race ./internal/resgroups`
  - Expected: FAIL.
- [ ] **Step 3: Implement `backend/internal/resgroups/` and wire in `main.go`**
  - `aggregator.go` reads tags from all 8 Go sources (`ec2_resources`, `iam_principals`, `lambda_functions`+`lambda_tags`, `elbv2_resources`, `ecr_repositories` `_tags`, `ecs_resources` `[]Tag`, `eks_resources`, `org_entities`+`org_tags`) + `resource_tags_overlay`.
  - Write-through mutations dispatch by ARN prefix (`ec2` → `ec2cp`, `iam` → `iamStore` + `eval.Invalidate(sid)`, `lambda` → `lambda_tags`, `elasticloadbalancing` → `elbv2`, `ecr` → `ecr`, `ecs` → `ecs`, `eks` → `eks`, `organizations` → `org_tags`, fallback → `resource_tags_overlay`).
  - Register `"tagging"` and `"resource-groups"` on both `gw` and `internalGW`.
- [ ] **Step 4: Run tests to verify pass**
  - Run: `cd backend && go test -count=1 -race ./internal/resgroups/... ./cmd/aws-arena/... && CGO_ENABLED=0 go build ./...`
  - Expected: PASS.
- [ ] **Step 5: Commit**
  - `git commit -m "feat(m20): add cross-store Resource Groups and Resource Groups Tagging API"`

---

### Task 7: AWS RAM (`backend/internal/ram/`) + Real Cross-Account Subnet & TGW Sharing in `ec2cp`

**Files:**
- Create: `backend/internal/ram/{model,store,service,ram_test}.go`
- Modify: `backend/internal/ec2cp/{service,vpc,ec2,tgw}.go`
- Create: `backend/internal/ec2cp/ram_sharing_test.go`
- Modify: `backend/cmd/aws-arena/main.go` (register `"ram"` on `gw` & `internalGW`, wire `ec2Svc.SetRAMShareResolver(ramSvc.Resolver())`)

**Interfaces:**
- Consumes: `db.Store`, `orgs.Store` (`GetOrganization`, `ListAccountsUnderTarget`, `ListAllAccounts`).
- Produces:
  - `ec2cp.RAMShareResolver` interface:
    ```go
    type RAMShareResolver interface {
        SharedResourceARNs(ctx context.Context, sid, callerAcct, region, resourceType string) []string
        IsSharedWith(ctx context.Context, sid, resourceARN, callerAcct string) bool
    }
    ```
  - `(*ec2cp.Service).SetRAMShareResolver(r RAMShareResolver)`
  - `ram.NewService(store *db.Store, orgsStore *orgs.Store) *ram.Service` implementing `gateway.ServiceHandler` for `"ram"` (`CreateResourceShare`, `GetResourceShares`, `UpdateResourceShare`, `DeleteResourceShare`, `AssociateResourceShare`, `DisassociateResourceShare`, `ListResources`, `ListPrincipals`, `GetResourceShareAssociations`, `EnableSharingWithAwsOrganization`) and `Resolver() ec2cp.RAMShareResolver`.

- [ ] **Step 1: Write failing tests**
  - `backend/internal/ram/ram_test.go`: `TestRAMShareAccountOUAndOrgResolution` (share with direct account ID, OU ARN, and Org ARN → `IsSharedWith` resolves all member accounts; `DisassociateResourceShare` and `DeleteResourceShare` revoke access).
  - `backend/internal/ec2cp/ram_sharing_test.go`:
    - `TestSharedSubnetDescribeAndRunInstances` (owner shares subnet with member → member calls `DescribeSubnets` and sees subnet with owner's `OwnerId` → member calls `RunInstances` into shared subnet using owner's VPC default SG safely → after disassociate, member loses visibility and `RunInstances` fails).
    - `TestSharedTGWCrossAccountAttachAndRoute` (owner shares TGW via Org → member calls `DescribeTransitGateways`, creates `CreateTransitGatewayVpcAttachment` attaching member's VPC without triggering `ec2cp/store.go:46` account-mismatch error, creates route pointing to shared TGW, and both owner and member see the attachment in `DescribeTransitGatewayVpcAttachments`).
- [ ] **Step 2: Run tests to verify failure**
  - Run: `cd backend && go test -count=1 -race ./internal/ram ./internal/ec2cp -run TestShared`
  - Expected: FAIL.
- [ ] **Step 3: Implement `backend/internal/ram/` and wire `ec2cp` cross-account hooks + `main.go`**
  - In `ec2cp/vpc.go`: `DescribeSubnets` includes shared subnets preserving `sub.AccountID` as `<ownerId>`; `CreateRoute`/`ReplaceRoute` permits routes pointing to a shared TGW.
  - In `ec2cp/ec2.go`: `RunInstances` permits launching into a RAM-shared subnet and resolves the default SG within `sub.VpcID` safely.
  - In `ec2cp/tgw.go`: `DescribeTransitGateways` includes shared TGWs preserving `t.AccountID`; `CreateTransitGatewayVpcAttachment` permits attaching member VPC to shared TGW and updates `tgw_rtb` using **`rtb.AccountID`** (NOT `caller.AccountID`, avoiding `ec2cp/store.go:46` rejection); `DescribeTransitGatewayVpcAttachments` exposes cross-account attachments to the TGW owner.
  - Wire `"ram"` on `gw` & `internalGW` and call `ec2Svc.SetRAMShareResolver(ramSvc.Resolver())`.
- [ ] **Step 4: Run tests to verify pass**
  - Run: `cd backend && go test -count=1 -race ./internal/ram/... ./internal/ec2cp/... ./cmd/aws-arena/... && CGO_ENABLED=0 go build ./...`
  - Expected: PASS.
- [ ] **Step 5: Commit**
  - `git commit -m "feat(m20): add AWS RAM with cross-account Subnet and TGW sharing enforced in ec2cp"`

---

### Task 8: AWS Security Hub (`backend/internal/securityhub/`)

**Files:**
- Create: `backend/internal/securityhub/{model,store,controls,service,securityhub_test}.go`
- Modify: `backend/internal/bff/home_widgets.go` (aggregate enabled Security Hub findings into `HomeSecuritySummary` without changing widget title/schema)
- Modify: `backend/cmd/aws-arena/main.go` (register `"securityhub"` on `gw` and `internalGW`)

**Interfaces:**
- Consumes: `db.Store`, `ec2cp.Store`, `iam.Store`, `iam.Evaluator`, `eks.Store`, `ecr.Store`, `elbv2.Store`, optional Gateway callback (`WithInternalCall`) for CloudTrail/GuardDuty.
- Produces:
  - `securityhub.NewService(...) *securityhub.Service` implementing `gateway.ServiceHandler` for `"securityhub"` (REST-JSON: `EnableSecurityHub`, `DisableSecurityHub`, `DescribeHub`, `BatchEnableStandards`, `BatchDisableStandards`, `GetEnabledStandards`, `DescribeStandardsControls`, `UpdateStandardsControl`, `GetFindings`, `BatchUpdateFindings`, `BatchImportFindings`, `GetInsights`).
  - `(*securityhub.Service).Summary(ctx context.Context, sid, acct, region string) (scorePercent int, failedControls, highFindings, criticalFindings int, enabled bool)`.

- [ ] **Step 1: Write failing test `backend/internal/securityhub/securityhub_test.go`**
  - `TestSecurityHubEnableEvaluateAndRemediateSG` (`EnableSecurityHub` auto-enables FSBP v1.0.0 & CIS v1.4.0 → open SG TCP/22 `0.0.0.0/0` produces `FAILED` ASFF finding with `Severity.Label == "HIGH"` → revoke rule → `GetFindings` returns `PASSED`).
  - `TestSecurityHubDisableControlSuppressFindingAndImport` (`UpdateStandardsControl` `DISABLED` omits control findings; `BatchUpdateFindings` persists `Workflow.Status == "SUPPRESSED"` and `Note.Text`; `BatchImportFindings` stores custom ASFF finding returned by `GetFindings`; `GetInsights` aggregates counts by severity).
  - `TestSecurityHubNotSubscribedReturnsInvalidAccessException` (before `EnableSecurityHub`, `DescribeHub` returns HTTP 400 `InvalidAccessException`).
- [ ] **Step 2: Run test to verify failure**
  - Run: `cd backend && go test -count=1 -race ./internal/securityhub`
  - Expected: FAIL.
- [ ] **Step 3: Implement `backend/internal/securityhub/`, hook `bff/home_widgets.go`, wire in `main.go`**
  - Implement 14 live automated controls across `ec2Store` (SG 22/3389/all-traffic `0.0.0.0/0`, IMDSv1, unencrypted EBS volumes/snapshots, missing VPC Flow Logs, missing S3 Gateway VPCE, non-empty default SG), `iamStore` + `eval` (wildcard admin without boundary, public S3 bucket policy via `EvaluateAnonymousResource`, role trust `Principal: "*"`), `eksStore` (public-only endpoint), `ecrStore` (no scan-on-push / mutable tags), `elbv2Store` (HTTP-only internet-facing ALB). Plus optional CloudTrail active trail check & GuardDuty findings ingestion via internal Gateway callback.
  - Decode `%2F` in `StandardsSubscriptionArn`/`StandardsControlArn` path params via `url.PathUnescape`.
  - Pure SQLite state in `sechub_state`.
  - Wire `"securityhub"` on `gw` & `internalGW` and pass `securityhub` into `bff.Deps` so `home_widgets.go` blends findings when Security Hub is enabled.
- [ ] **Step 4: Run tests to verify pass**
  - Run: `cd backend && go test -count=1 -race ./internal/securityhub/... ./internal/bff/... ./cmd/aws-arena/... && CGO_ENABLED=0 go build ./...`
  - Expected: PASS.
- [ ] **Step 5: Commit**
  - `git commit -m "feat(m20): add AWS Security Hub with 14 live FSBP/CIS controls and ASFF workflow state"`

---

### Task 9: Official AWS Icons (`07312026`), Service Catalog, Routing, Help & SSE Wiring (`apps/console-web`)

**Files:**
- Modify: `scripts/sync-aws-icons.mjs`
- Regenerate: `apps/console-web/src/icons/aws-official/*.svg`, `apps/console-web/src/icons/awsOfficialRegistry.ts`
- Modify: `apps/console-web/src/icons/{ServiceIcons,ResourceIcons}.tsx`
- Modify: `apps/console-web/src/{serviceCatalog,awsClient,helpContent}.ts`
- Modify: `apps/console-web/src/components/{ConsoleShell,HomeBoardWidgets}.tsx`
- Modify: `apps/console-web/src/hooks/useConsoleEvents.tsx`
- Modify: `apps/console-web/src/__tests__/M16IconsAndTheme.test.tsx` (if `CORE_RESOURCE_TYPES` updated)

**Exact Verified `07312026` ZIP Icon Paths to Add to `SERVICE_ICON_MAP`:**
- `appsync`: `Architecture-Service-Icons_07312026/Arch_Application-Integration/32/Arch_AWS-AppSync_32.svg`
- `ses`: `Architecture-Service-Icons_07312026/Arch_Business-Applications/32/Arch_Amazon-Simple-Email-Service_32.svg`
- `msk`: `Architecture-Service-Icons_07312026/Arch_Analytics/32/Arch_Amazon-Managed-Streaming-for-Apache-Kafka_32.svg`
- `mq`: `Architecture-Service-Icons_07312026/Arch_Application-Integration/32/Arch_Amazon-MQ_32.svg`
- `codedeploy`: `Architecture-Service-Icons_07312026/Arch_Developer-Tools/32/Arch_AWS-CodeDeploy_32.svg`
- `batch`: `Architecture-Service-Icons_07312026/Arch_Compute/32/Arch_AWS-Batch_32.svg`
- `redshift`: `Architecture-Service-Icons_07312026/Arch_Analytics/32/Arch_Amazon-Redshift_32.svg`
- `appconfig`: `Architecture-Service-Icons_07312026/Arch_Management-Tools/32/Arch_AWS-AppConfig_32.svg`
- `sso`: `Architecture-Service-Icons_07312026/Arch_Security-Identity/32/Arch_AWS-IAM-Identity-Center_32.svg`
- `billing`: `Architecture-Service-Icons_07312026/Arch_Cloud-Financial-Management/32/Arch_AWS-Cost-Explorer_32.svg`
- `"resource-groups"`: `Architecture-Service-Icons_07312026/Arch_Management-Tools/32/Arch_AWS-Resource-Explorer_32.svg` *(verified unique; `07312026` ZIP has no separate `Arch_AWS-Resource-Groups_32.svg`)*
- `ram`: `Architecture-Service-Icons_07312026/Arch_Security-Identity/32/Arch_AWS-Resource-Access-Manager_32.svg`
- `securityhub`: `Architecture-Service-Icons_07312026/Arch_Security-Identity/32/Arch_AWS-Security-Hub_32.svg`

**Extra Verified Resource Icons (`RESOURCE_ICON_MAP`):**
- `"reachability-analyzer"`: `Resource-Icons_07312026/Res_Networking-Content-Delivery/Res_Amazon-VPC_Reachability-Analyzer_48.svg`
- `"mq-broker"`: `Resource-Icons_07312026/Res_Application-Integration/Res_Amazon-MQ_Broker_48.svg`
- `"redshift-cluster"`: `Resource-Icons_07312026/Res_Analytics/Res_Amazon-Redshift_RA3_48.svg`

- [ ] **Step 1: Add the 13 service icons + 3 resource icons to `scripts/sync-aws-icons.mjs` and run it**
  - Run: `PATH="/opt/homebrew/opt/node@22/bin:$PATH" node scripts/sync-aws-icons.mjs`
  - Expected: generates 13 new `svc-*.svg` + 3 new `res-*.svg` and updates `awsOfficialRegistry.ts` with zero sanitizer errors (if any newly added Arch SVG uses `url(` or `<linearGradient>`, extend sanitizer in `sync-aws-icons.mjs` to strip gradients cleanly without breaking `M16IconsAndTheme.test.tsx`).
- [ ] **Step 2: Update `ServiceIcons.tsx`, `ResourceIcons.tsx`, `serviceCatalog.ts`, `ConsoleShell.tsx`, `awsClient.ts`, `useConsoleEvents.tsx`, `helpContent.ts`, and `HomeBoardWidgets.tsx`**
  - Add `"Cloud Financial Management"` and `"Business Applications"` to `SERVICE_CATEGORIES` (`serviceCatalog.ts:104-116`).
  - Add the 13 top-level `ServiceDef` entries with `requiredServices` matching `registry/capabilities.yaml` IDs, plus sidebar links `#eventbridge/pipes`, `#route53/resolver`, and `#vpc/reachability-analyzer`, plus `FEATURE_SEARCH_INDEX` keywords.
  - Add `"ce"`, `"budgets"`, `"billing"`, `"freetier"` to `GLOBAL_AWS_SERVICES` (`awsClient.ts:50`).
  - Add all 16 service IDs & SigV4 aliases (`kafka`, `sesv2`, `identitycenter`, `tagging`, `resourcegroupstaggingapi`, `ce`, `budgets`, `freetier`, `pipes`, `route53resolver`) to `SERVICE_QUERY_KEYS` (`useConsoleEvents.tsx`).
  - Add `VIEW_LABELS` (`ConsoleShell.tsx`) and `SERVICE_HELP`/`VIEW_HELP` (`helpContent.ts`).
  - Add navigation footer links in `HomeBoardWidgets.tsx` (`cost-and-usage` → `#billing/cost-explorer`, `#billing/budgets`; `security` → `#securityhub/findings`), keeping exact headings `"Cost and usage"` and `"Security"`.
- [ ] **Step 3: Run icon, chrome, home-board & TS checks**
  - Run: `cd apps/console-web && PATH="/opt/homebrew/opt/node@22/bin:$PATH" npx tsc --noEmit && PATH="/opt/homebrew/opt/node@22/bin:$PATH" npx vitest run --testTimeout=30000 src/__tests__/M16IconsAndTheme.test.tsx src/__tests__/M16ConsoleHomeBoard.test.tsx src/__tests__/M6VisualPolish.test.tsx`
  - Expected: PASS (note: if `App.tsx` switch needs stub cases or if Task 10/11 run immediately after, add temporary route stubs or verify after Tasks 10–11).
- [ ] **Step 4: Commit**
  - `git commit -m "feat(m20): sync 13 official AWS icons and register M20 catalog, help, SSE, and Home links"`

---

### Task 10: Console UI Part A — 10 Emulator-Backed Services (`apps/console-web`)

**Files:**
- Create: `apps/console-web/src/pages/{AppSyncPage,SESPage,MSKPage,MQPage,CodeDeployPage,BatchPage,RedshiftPage,AppConfigPage}.tsx`
- Modify: `apps/console-web/src/pages/{EventBridgePage,Route53Page}.tsx` (add `#eventbridge/pipes` and `#route53/resolver` sub-views)
- Modify: `apps/console-web/src/App.tsx` (wire all 8 new pages in `ConsoleRouter`)
- Test: `apps/console-web/src/__tests__/M20EmulatorServices.test.tsx` (new)

**Patterns (every page MUST follow):**
- Pure `/api/console/proxy` via `awsRest`/`awsJson`/`awsQuery` (zero BFF bypasses).
- `useResourceCollection`, `ResourceLabel`, `<AccessDeniedAlert />`, `useFlash()`, and one-shot `lastDeepLinkRef` keyed by `${activeRegion}:${view}:${rid}`.
- Handle exact real-emulator quirks:
  - `SESPage`: note verified-identity requirement on `SendEmail` and handle empty HTTP 200 on `CreateConfigurationSet`.
  - `MSKPage`: default serverless create payload includes `ClientAuthentication: { Sasl: { Iam: { Enabled: true } } }`.
  - `Route53Page` `#route53/resolver`: require ≥2 IP addresses on Create Inbound/Outbound Endpoint and display `rslvr-autodefined-rr-internet-resolver`.
  - `CodeDeployPage`: call `awsJson("codedeploy", "CodeDeploy_20141006", ...)`.

- [ ] **Step 1: Write failing test `apps/console-web/src/__tests__/M20EmulatorServices.test.tsx`**
  - Verify listing + create flows (mocking `/api/console/proxy`) and `<AccessDeniedAlert />` rendering on HTTP `403` for `AppSyncPage`, `SESPage`, `MSKPage`, `MQPage`, `CodeDeployPage`, `BatchPage`, `RedshiftPage`, `AppConfigPage`, `#eventbridge/pipes`, and `#route53/resolver`.
- [ ] **Step 2: Run test to verify failure**
  - Run: `cd apps/console-web && PATH="/opt/homebrew/opt/node@22/bin:$PATH" npx vitest run --testTimeout=30000 src/__tests__/M20EmulatorServices.test.tsx`
  - Expected: FAIL.
- [ ] **Step 3: Implement all 8 pages, 2 sub-views, and `App.tsx` routing**
- [ ] **Step 4: Run tests & build**
  - Run: `cd apps/console-web && PATH="/opt/homebrew/opt/node@22/bin:$PATH" npx tsc --noEmit && PATH="/opt/homebrew/opt/node@22/bin:$PATH" npx vitest run --testTimeout=30000 src/__tests__/M20EmulatorServices.test.tsx`
  - Expected: PASS.
- [ ] **Step 5: Commit**
  - `git commit -m "feat(m20): add Console UI for 10 emulator-backed AWS services"`

---

### Task 11: Console UI Part B — 6 Go-Native Services (`apps/console-web`)

**Files:**
- Create: `apps/console-web/src/components/ReachabilityAnalyzerPanel.tsx`
- Modify: `apps/console-web/src/pages/VPCPage.tsx` (early-return `<ReachabilityAnalyzerPanel />` on `view === "reachability-analyzer"`)
- Create: `apps/console-web/src/pages/{IAMIdentityCenterPage,BillingPage,ResourceGroupsPage,RAMPage,SecurityHubPage}.tsx`
- Modify: `apps/console-web/src/App.tsx` (wire all 5 new pages in `ConsoleRouter`)
- Test: `apps/console-web/src/__tests__/M20NativeServices.test.tsx` (new)

**Key UX Features:**
- `ReachabilityAnalyzerPanel`: create path (source/dest dropdowns from EC2/IGW/NAT/VPCE/TGW/Peering or IP), Run Analysis, visual hop-by-hop forward & return path cards highlighting exact `ACL_RULE_DENIES` / `SECURITY_GROUP_DENIES` / `NO_ROUTE` / `TGW_BLACKHOLE_ROUTE` explanation.
- `IAMIdentityCenterPage`: Users/Groups (Identity Store), Permission Sets (managed + inline policies), Account Assignments, and one-click **"Sign in via SSO Role"** button calling `POST /api/console/switch-role` with the provisioned `AWSReservedSSO_*` role ARN.
- `BillingPage`: Cost Explorer chart (grouped by Service / Region / Linked Account / Tag) + EOM Forecast + Budgets CRUD (with live Actual vs Limit progress bar) + Free Tier usage table.
- `ResourceGroupsPage`: Tag Editor (multi-service filter, inline Tag/Untag) + Resource Groups (`TAG_FILTERS_1_0` builder, matching resource viewer).
- `RAMPage`: Shared by me / Shared with me / Create Resource Share wizard (Subnets & TGWs → Account / OU / Org principals).
- `SecurityHubPage`: Enable/Disable Security Hub CTA when unsubscribed, Security Score summary, Standards & Controls toggle (`ENABLED`/`DISABLED`), ASFF Findings table with Severity/Status filters, `BatchUpdateFindings` (`SUPPRESSED`/`RESOLVED` + note), and `BatchImportFindings` modal.

- [ ] **Step 1: Write failing test `apps/console-web/src/__tests__/M20NativeServices.test.tsx`**
  - Cover all 6 views (happy path + key interactive action + `<AccessDeniedAlert />` on 403).
- [ ] **Step 2: Run test to verify failure**
  - Run: `cd apps/console-web && PATH="/opt/homebrew/opt/node@22/bin:$PATH" npx vitest run --testTimeout=30000 src/__tests__/M20NativeServices.test.tsx`
  - Expected: FAIL.
- [ ] **Step 3: Implement all 6 views and wire in `App.tsx` / `VPCPage.tsx`**
- [ ] **Step 4: Run full `console-web` checks & build**
  - Run: `cd apps/console-web && PATH="/opt/homebrew/opt/node@22/bin:$PATH" npx tsc --noEmit && PATH="/opt/homebrew/opt/node@22/bin:$PATH" npx vitest run --testTimeout=30000 && PATH="/opt/homebrew/opt/node@22/bin:$PATH" npm run build`
  - Expected: PASS (0 TS errors, all test files pass, Vite build clean).
- [ ] **Step 5: Commit**
  - `git commit -m "feat(m20): add Console UI for 6 Go-native AWS services"`

---

### Task 12: Live E2E `scripts/verify-m20.sh`, Final `pro` Review, Full Regression & Handoff

**Files:**
- Create: `scripts/verify-m20.sh` (executable, `chmod +x`, `bash -n` verified)

**Live E2E Checks in `scripts/verify-m20.sh`:**
1. Start stack via `setup.sh -y`; wait for `:8080`, `:4566`, `:4567`, `:8443`, `/api/arena/scenarios`.
2. Verify SQLite `journal_mode=wal`, `user_version=3`, `sessions.bootstrap_org`, and existence of all 11 new M20 tables.
3. Verify `/api/arena/registry` exposes all 16 new M20 services (and `apps/console-web` renders 57 top-level `SERVICE_CATALOG` services + 3 new native sub-views: `#eventbridge/pipes`, `#route53/resolver`, `#vpc/reachability-analyzer`).
4. Start a persistent sandbox session (`111111111111`, `us-east-1`, `bootstrap_org: true`).
5. **Auto-Bootstrap AWS Organization & AWS Access Portal E2E:**
   - Assert `GET /api/console/session` returns `access_portal: true` and `organization_id != ""`.
   - Assert `GET /api/console/access-portal` lists `Management` (`Root`) with `ArenaAdmin` profile.
   - Configure Control Tower Landing Zone (`POST /api/console/controltower/landing-zone` or `controltower:CreateLandingZone`).
   - Re-query `GET /api/console/access-portal` and assert `Log Archive` and `Audit` appear under `Root / Security` with `control_tower_governed: true`, `OrganizationAccountAccessRole`, and active guardrails.
   - Call `POST /api/console/access-portal/credentials` for the `Audit` account and verify temporary `ASIA*` creds + `cli_env` + `credentials_ini` are returned without modifying the active cookie.
6. **10 Emulator Services Live CRUD via Gateway + IAM Deny / `audit_events` proof:**
   - `appsync`, `pipes`, `sesv2`, `kafka`, `mq`, `route53resolver`, `deploy` (`codedeploy`), `batch`, `redshift`, `appconfig` (create/list/describe matching empirical probe quirks).
   - Verify explicit Deny on `appsync:ListGraphqlApis`, `ce:GetCostAndUsage`, `securityhub:GetFindings` writes real `audit_events` rows (`allowed=0`, `source=explicit_deny`).
7. **6 Go-Native Services Live E2E:**
   - **Reachability Analyzer:** create 2 instances/subnets with blocking SG → `networkPathFound == false` → authorize ingress → re-run → `true`.
   - **IAM Identity Center:** create user, permission set (`ReadOnlyAccess`), assign to member account → verify `AWSReservedSSO_*` role exists & `sts assume-role` succeeds → allowed read / denied write (and appears in `GET /api/console/access-portal`).
   - **Billing / CE / Budgets:** `ce get-cost-and-usage` returns live cost > 0; `budgets create-budget` + `describe-budgets` reflects actual spend.
   - **Resource Groups & Tag Editor:** `resourcegroupstaggingapi get-resources` returns cross-store EC2 + IAM + Lambda + overlay S3 ARN; `resource-groups create-group` + `list-group-resources` filters accurately.
   - **AWS RAM:** share subnet + TGW via RAM to a member account → assume member role → member sees shared subnet & attaches VPC to shared TGW cleanly.
   - **Security Hub:** `enable-security-hub`, open SG port 22 `0.0.0.0/0` → `get-findings` shows `FAILED` → revoke rule → `PASSED`.
8. **Persistent Snapshot v3 Round-Trip:** take snapshot → mutate M20 resources → restore snapshot → confirm M20 v3 tables restored accurately.
9. Destroy session, stop core via `./setup.sh --stop`, assert `containers=0 networks=0 volumes=0 images=0 kind_clusters=0`.

- [ ] **Step 1: Author & commit `scripts/verify-m20.sh`** (`chmod +x`, `bash -n`, Python heredoc AST check).
- [ ] **Step 2: Run final whole-branch `pro` review on `git diff main..HEAD`** → single consolidated fix wave (if needed) → single scoped `flash` re-review.
- [ ] **Step 3: Run full sequential regression suite:**
  - `cd backend && go test -count=1 -race ./... && CGO_ENABLED=0 go build ./...`
  - `apps/console-web` (`tsc --noEmit`, `vitest run --testTimeout=30000`, `npm run build` with Node 22)
  - `apps/arena-web` (`tsc --noEmit`, `vitest run --testTimeout=30000`, `npm run build` with Node 22)
  - `./scripts/verify-m20.sh`, `./scripts/verify-m19.sh`, `./scripts/verify-m18.sh`, `./scripts/verify-m17.sh`, `./scripts/verify-m16.sh`, `./scripts/verify-terraform.sh`, `./scripts/verify-m6.sh`, `./scripts/verify-m1.sh`
- [ ] **Step 4: Stop core, verify zero Docker/kind leaks, clean SDD dir, update Notion (`instructions_version: "0.0.7"`), and deliver Portuguese handoff with merge options (NO merge/push without explicit approval).**
