# AWS Arena — Milestone 2 (Multi-Account & Governance) Plan

**Base:** `main` (`549afbd`)  
**Branch:** `feat/milestone-2`  
**Spec:** `docs/superpowers/specs/2026-12-19-aws-arena-design.md` (§5.4, §5.5, §5.6, §6)

## Goal
Deliver full multi-account AWS Organizations, Control Tower (Landing Zone, Account Factory, Preventive SCP Guardrails, Detective Compliance Guardrails), lazy per-account `aws/aws-emulator` orchestration, multi-level SCP evaluation in the Go Gateway, cross-account `sts:AssumeRole` with `OrganizationAccountAccessRole`, multi-account Cloudscape Console UI, and 3 verified M2 smoke-test scenarios.

## Tasks (Strict TDD)
1. **Task 1 — Schema, Multi-Account Scoping, Multi-Level SCPs & Lazy Emulator Manager:**
   - Add `org_entities`, `org_policies`, `org_policy_attachments`, `ct_state` tables in `db/schema.go`.
   - Scope `iam` (`ListPrincipalsByAccount`, `ListPoliciesByAccount`) and `ec2cp` (`ListTypedByAccount` across `Describe*`, `AllocateAddress`, `RunInstances`) by account ID.
   - Add `SCPLevels [][]PolicyDoc` multi-level intersection in `iam/eval.go` (Management Account always bypasses).
   - Add thread-safe `emulator.Manager.Ensure` for lazy per-account emulator containers.
   - Update `registry/capabilities.yaml` with `organizations` and `controltower` Go-authoritative ops.
2. **Task 2 — Go-Authoritative AWS Organizations (`backend/internal/orgs`):**
   - Full hierarchy CRUD (Org, Root, OU, Account, MoveAccount), SCP lifecycle & attachments, `ResolveSCPChain`, `ListAccountsUnderTarget`, Management-Account-only guard, `AWSOrganizationsV20161128.*` JSON 1.1 handler.
3. **Task 3 — Go-Authoritative Control Tower (`backend/internal/controltower`):**
   - Built-in Preventive (real SCPs attached to OUs) and Detective (continuous Config-style evaluators over `ec2cp.Store`) guardrails.
   - `CreateLandingZone` (bootstraps Org + `Security` OU w/ `Log Archive`/`Audit` + `Sandbox` OU), `EnableControl`/`DisableControl`, `ProvisionAccount` (Account Factory), `EvaluateCompliance`, REST-JSON handler.
4. **Task 4 — Gateway, Arena, BFF & Main Wiring:**
   - Wire `controltower` REST-JSON paths, `SetSCPLookup`, `SetAccountValidator`, and lazy `emu.Ensure` on `gateway`.
   - Support `ActionStep.Account` and recursive `LoadScenarios` across `scenarios/m1` + `scenarios/m2`.
   - Add BFF multi-account session info, `switch-back`, account-scoped resource overviews, and Organizations/Control Tower REST APIs.
   - Wire `OrganizationAccountAccessRole` hook, `orgs`/`controltower` action executors, and `org_account`/`org_scp`/`ct_control`/`ct_compliance` checks in `cmd/aws-arena/main.go`.
5. **Task 5 — Cloudscape Console Multi-Account UI (`apps/console-web`):**
   - Region selector handler, Account Switcher dropdown (quick assume + switch back), `OrganizationsPage`, `ControlTowerPage`, Vitest tests, Vite builds.
6. **Task 6 — M2 Smoke-Test Scenarios & Live E2E (`scripts/verify-m2.sh`):**
   - `scenarios/m2/{m2-scp-locks-out-workload,m2-cross-account-assume-role,m2-control-tower-guardrails}.yaml`.
   - `scripts/verify-m2.sh` testing live `aws-cli/2.42.7 organizations`, cross-account `sts assume-role`, lazy member `aws-emulator` isolation, OU SCP enforcement & Management Account bypass, Control Tower guardrails, all 3 M2 scenarios (`FAIL -> fix -> PASS`), and 0 leaked resources.
   - Re-verify `scripts/verify-m1.sh` (zero regression).
7. **Task 7 — Whole-Branch `pro` Review & Single TDD Remediation Pass.**

## Review Focus
1. **Strict multi-account isolation:** Member account `s3`, `ec2`, and `iam` lists/emulators must not leak resources across accounts.
2. **Multi-level SCP intersection + Management Account bypass:** Root/OU/Account SCP levels must intersect properly, explicit `Deny` always wins, and the Management Account must never be blocked by SCPs.
3. **Real cross-account `sts:AssumeRole` & `ASIA` session token verification:** `OrganizationAccountAccessRole` must require Trust Policy evaluation and valid `X-Amz-Security-Token`.
4. **Preventive SCP + Detective Compliance guardrails:** Preventive controls must materialize real SCPs in `orgs` and flip back on disable; Detective controls must accurately report `NON_COMPLIANT` vs `COMPLIANT` across governed OUs.
5. **Zero leaked multi-account emulators:** Stopping/replacing a session must tear down all member-account emulator containers and leave `containers=0 networks=0 volumes=0`.
