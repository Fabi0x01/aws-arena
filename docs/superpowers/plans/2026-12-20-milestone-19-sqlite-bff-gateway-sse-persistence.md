# Milestone 19: Tuned SQLite, BFF 100% via Gateway, Real-Time SSE & Persistent Sandbox Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Eliminate SQLite read/write bottlenecks before routing 100% of Console BFF reads and mutations through the IAM-evaluating, CloudTrail-auditing Gateway, add real-time SSE + a global CloudTrail Activity Drawer in `console-web`, and ship Persistent Sandbox Mode (Docker `pause`/`unpause` preserving `aws-emulator` RAM across pauses and `aws-arena-core` restarts, plus explicit-scope SQLite control-plane state snapshots/restore).

**Architecture:** Split `db.Store` into `writer` (`MaxOpenConns(1)`) and `reader` (`MaxOpenConns(4..8)`, `query_only(ON)`) pools with WAL pragmas in DSN, 18 targeted secondary indexes, `PRAGMA user_version` migrations (`v0 → v1 → v2`), `SIGINT`/`SIGTERM` graceful shutdown with `wal_checkpoint(TRUNCATE)`, and an async batched `gateway.AuditWriter` with `Flush` barriers and decoded deny metadata. Route every AWS resource read and mutation in `bff/` through `h.callGateway` (adding `iam:GetAccountAuthorizationDetails`, `controltower` `regions`, and `ec2cp` `vpce` `eni_ip`). Add a session+account scoped `events.Broker` feeding `GET /api/console/events` (SSE), `useConsoleEvents`, and `<CloudTrailActivityDrawer />`. Implement Docker `pause`/`unpause`/`inspect`, protected `SweepOrphans`, full per-service pause/resume rehydration (`tunnel_token`, `sts_sessions`, `ecs` tokens, `bridge` rules, `cloudtrail` watermarks, `route53` ACM overlay), `arena/snapshot.go`, and Portal UI controls in `apps/arena-web`.

**Tech Stack:** Go 1.26 (`CGO_ENABLED=0`, `modernc.org/sqlite v1.64.0`), React 19 / TypeScript / TanStack Query / Cloudscape (`apps/console-web`, `apps/arena-web`), Docker Engine Unix socket API.

**Spec:** Notion [Auditoria Pós-M15, Descoberta Visual & Roadmap AWS Arena (M16–M20)](https://app.notion.com/p/43cf32f191ca81daba4ccd2cfa944f4f).

## Global Constraints

- Base branch: `main` (`696f628`, post-M18 merge); implement strictly inside `/Users/fabio/Projects/aws-arena/.worktrees/feat-milestone-19` on branch `feat/milestone-19`.
- Prefix every `node`/`npm`/`npx` command with `PATH="/opt/homebrew/opt/node@22/bin:$PATH"`.
- Pure Go only (`CGO_ENABLED=0`).
- Zero `aws-arena.session` Docker leaks on ephemeral session teardown or destroyed persistent sandboxes; persistent sandboxes (`persistent=1 AND status IN ('ready','paused')`) MUST be protected from `SweepOrphans`.
- `aws-emulator` is RAM-only (no disk export API): be 100% honest in API responses and UI about snapshot scope (`control-plane-sqlite`) vs Docker `pause`/`unpause`.
- Do NOT merge or push `feat/milestone-19` without explicit user confirmation.

---

### Task 1: SQLite Foundation — Reader/Writer Pools, WAL Pragmas/Checkpoint, 18 Secondary Indexes & `PRAGMA user_version`
- Files: `backend/internal/db/{db,schema,migrations}.go`, `backend/internal/db/m19_test.go` (new), `backend/internal/study/store.go`, 19 store files (`.DB()` → `.ReadDB()` on read paths), `backend/cmd/aws-arena/main.go`.
- Verify: `go test -count=1 -race ./... && CGO_ENABLED=0 go build ./...`.

### Task 2: Async `AuditWriter` Batcher, Decoded Deny Metadata & `OnAudit` Hook
- Files: `backend/internal/gateway/{audit,gateway}.go`, `backend/internal/cloudtrail/{service,delivery}.go`, `backend/cmd/aws-arena/main.go`, `backend/internal/gateway/audit_m19_test.go` (new).
- Verify: `go test -count=1 -race ./internal/gateway/... ./internal/cloudtrail/... ./internal/db/... ./cmd/aws-arena/... && CGO_ENABLED=0 go build ./...`.

### Task 3: BFF 100% via Gateway (Part A — Governance, IAM, VPC, EC2, Home, Home Widgets & Search)
- Files: `backend/internal/iam/service.go`, `backend/internal/controltower/service.go`, `backend/internal/ec2cp/vpce.go`, `backend/internal/bff/{bff,governance,home_widgets}.go`, updated/new tests.
- Verify: `go test -count=1 -race ./internal/iam/... ./internal/controltower/... ./internal/ec2cp/... ./internal/bff/... ./cmd/aws-arena/... && CGO_ENABLED=0 go build ./...`.

### Task 4: BFF 100% via Gateway (Part B — Lambda, ELBv2, Ops, ECR, ECS, EKS + Console-Web 403 UX)
- Files: `backend/internal/bff/{m3,m4}.go`, `backend/internal/bff/gateway_routing_m19_test.go` (new), `apps/console-web/src/main.tsx`, `apps/console-web/src/components/AccessDeniedAlert.tsx` (new), core pages.
- Verify: Go `-race` on `bff` & `cmd/aws-arena` + `apps/console-web` Vitest + `npm run build`.

### Task 5: Real-Time SSE Broker (`GET /api/console/events`) & Backend Producers
- Files: `backend/internal/events/broker.go` (new), `backend/internal/events/broker_test.go` (new), `backend/internal/bff/events_sse.go` (new), `backend/internal/bff/bff.go`, `backend/internal/{ecs,eks,autoscaling,bridge,lambda,route53}`, `backend/cmd/aws-arena/main.go`.
- Verify: Go `-race` on `events`, `bff`, `ecs`, `eks`, `autoscaling`, `bridge`, `lambda`, `route53`, `cmd/aws-arena` + `CGO_ENABLED=0 go build ./...`.

### Task 6: Frontend `useConsoleEvents` SSE Hook & Global CloudTrail Activity Drawer (`apps/console-web`)
- Files: `apps/console-web/src/hooks/useConsoleEvents.tsx` (new), `apps/console-web/src/components/CloudTrailActivityDrawer.tsx` (new), `apps/console-web/src/{App.tsx,components/ConsoleShell.tsx,components/AwsTopHeader.tsx,styles/console-chrome.css}`, `apps/console-web/src/pages/{ECSPage,CloudFormationPage}.tsx`, `apps/console-web/src/__tests__/M19ConsoleEventsAndActivity.test.tsx` (new).
- Verify: `apps/console-web` Vitest + `npm run build`.

### Task 7: Persistent Sandbox Core — Docker Pause/Unpause/Inspect, Protected `SweepOrphans` & Service State Hydration
- Files: `backend/internal/dockerctl/{dockerctl,lifecycle,fake}.go`, `backend/internal/sts/service.go`, `backend/internal/emulator/manager.go`, `backend/internal/reconciler/{reconciler,vpc,ec2,tgw}.go`, `backend/internal/ecs/{model,service,runner}.go`, `backend/internal/ecr/service.go`, `backend/internal/bridge/{bridge,eventbridge}.go`, `backend/internal/cloudtrail/delivery.go`, `backend/internal/route53/{service,acm_overlay}.go`, `backend/internal/elbv2/{tcpproxy,nlb_proxy}.go`, `backend/internal/lambda/{pool,service}.go`, `backend/internal/eks/service.go`.
- Verify: Go `-race` across all 12 touched packages + `CGO_ENABLED=0 go build ./...`.

### Task 8: Session Manager Pause/Resume Lifecycle, Boot Reattach, `arena/snapshot.go` & Arena API
- Files: `backend/internal/arena/{session,snapshot,api}.go`, `backend/internal/arena/m19_persistence_test.go` (new), `backend/cmd/aws-arena/main.go`, `setup.sh`.
- Verify: Go `-race` on `arena`, `cmd/aws-arena` + `CGO_ENABLED=0 go build ./...`.

### Task 9: Arena Portal UI (`apps/arena-web`) — Persistent Sandbox, Saved Sandboxes & Snapshots
- Files: `apps/arena-web/src/{api.ts,App.tsx}`, `apps/arena-web/src/components/ActiveSessionView.tsx`, `apps/arena-web/src/__tests__/M19PersistentSandbox.test.tsx` (new).
- Verify: `apps/arena-web` Vitest + `npm run build`.

### Task 10: `scripts/verify-m19.sh`, Full Regression, Final `pro` Review & Handoff
- Create executable `scripts/verify-m19.sh`.
- Run full regression: Go `-race ./...`, `CGO_ENABLED=0 go build`, `console-web` & `arena-web` Vitest + build, `verify-m19`/`m18`/`m17`/`m16`/`terraform`/`m6`/`m1`.
- Final whole-branch `pro` review → single fix wave → scoped `flash` re-review → re-verify → 0 Docker leaks → clean SDD state → update Notion → Portuguese handoff with merge options.
