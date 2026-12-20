# Milestone 16: AWS Console Visual Parity & Official Icons Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Bring `apps/console-web` (and supporting BFF endpoints) to visual and ergonomic parity with the 2024–2026 AWS Management Console Visual Refresh using embedded official AWS Architecture Icons (`07312026`), `#ec7211` primary CTAs, `AppLayoutToolbar` + contextual Help drawer, server-persisted Unified Settings & Account Color, modular Board Console Home, real CloudWatch Dashboard rendering, AWS-legend VPC Resource Map + "VPC and more", multi-file Lambda Code Editor + Test Templates, EC2 Launch Wizard upgrades, and deep linking.

**Architecture:** Add a single SQLite `console_preferences` table + lightweight BFF endpoints (`GET/PUT /api/console/preferences`, `GET /api/console/home-widgets`) and non-destructive multi-file Lambda ZIP support in `backend/internal/bff/`; upgrade `apps/console-web` with official `@cloudscape-design/*` ecosystem packages (`board-components`, `chart-components`, `code-view`, `collection-hooks`, `design-tokens`), official AWS SVG icons imported via a repeatable sanitizer script (`scripts/sync-aws-icons.mjs`), and `applyTheme` Visual Refresh tokens.

**Tech Stack:** Go 1.24 + SQLite (`backend/internal/db`, `backend/internal/bff`), React 18 + TypeScript + Vite 6 + Vitest + `@cloudscape-design/{components,global-styles,board-components,chart-components,code-view,collection-hooks,design-tokens}`.

**Spec:** Notion [Auditoria Pós-M15, Descoberta Visual & Roadmap AWS Arena (M16–M20)](https://app.notion.com/p/43cf32f191ca81daba4ccd2cfa944f4f) + `docs/superpowers/specs/2026-12-19-aws-arena-design.md`.

## Global Constraints

- Base branch: `main` (`39b339a`); implement on isolated branch/worktree `feat/milestone-16`.
- Official AWS Architecture Icons `07312026` (`https://d1.awsstatic.com/onedam/marketing-channels/website/public/shared/architecture-icon-release/Icon-package_07312026.5846e92413caa21490223536cc97f1269e44fa92.zip`) committed locally under `apps/console-web/src/icons/aws-official/` per User Decision `1a`; every imported SVG must be sanitized (zero `<script>`, zero `on*=` attributes, zero `<foreignObject>`, zero external `http(s):` `href`).
- Zero regression on existing Go tests (`go test -count=1 -race ./...`), `console-web` tests (18 suites / 95 tests baseline), `arena-web` tests, and `./scripts/verify-m1.sh` / `./scripts/verify-m6.sh` / `./scripts/verify-m15.sh`.
- All new UI styles must work cleanly in Light, Dark, and Browser-default (`system`) modes using Cloudscape design tokens (zero hardcoded light-only backgrounds/borders).
- Control plane ports stay bound strictly to `127.0.0.1`; `PUT /api/console/preferences` enforces max body `65536` bytes and validates allowed enum values.

## Review Focus

1. **SVG sanitization against XSS/malformed inputs** (`Task 1`): `sanitizeAwsSvg()` strips `<script>`, `on*=` event handlers, `<foreignObject>`, and external `href`s; test suite scans all committed official SVGs.
2. **Preferences persistence across per-session subdomains (`<sid>.console.localhost`)** (`Task 3`): Stopping a session and launching a new session with empty `localStorage` restores `theme_mode`, `favorites`, `account_colors`, and `home_layout` from SQLite via `GET /api/console/preferences`.
3. **Multi-file Lambda ZIP preservation** (`Task 8`): Updating `handler.py` in a 2-file ZIP (`handler.py` + `utils.py`) via `POST /api/console/lambda/functions/{name}/code` preserves `utils.py` byte-for-byte while remaining backward-compatible with legacy `{ code_text, filename }` requests.
4. **Malformed CloudWatch `DashboardBody` resilience** (`Task 7`): Invalid JSON, unknown widget types, or missing `properties.metrics` render an inline Cloudscape `Alert` without crashing `CloudWatchDashboardCanvas`.
5. **Browser-default theme reactivity & malformed `AccessDenied` base64** (`Task 2` & `Task 4`): Changing `prefers-color-scheme` updates Cloudscape `Mode` dynamically when `theme_mode === "system"`; truncated/invalid base64 after `Encoded authorization failure message:` degrades cleanly to raw error text in `parseAwsError`.

---

### Task 1: Official AWS Architecture Icons (`07312026`) Sanitizer Pipeline & Icon Registry

**Files:**
- Create: `scripts/sync-aws-icons.mjs`
- Create: `apps/console-web/src/icons/aws-official/*.svg`
- Create: `apps/console-web/src/icons/awsOfficialRegistry.ts`
- Modify: `apps/console-web/src/icons/ServiceIcons.tsx`
- Modify: `apps/console-web/src/icons/ResourceIcons.tsx`
- Modify: `README.md` (note Decision `1a` local/private embedding of `Icon-package_07312026` with non-MIT notice)
- Test: `apps/console-web/src/__tests__/M16IconsAndTheme.test.tsx`

**Interfaces:**
- Produces:
  - `sanitizeAwsSvg(raw: string): string` (exported from `scripts/sync-aws-icons.mjs` and mirrored/re-exported for Vitest unit tests or imported from `apps/console-web/src/icons/awsOfficialRegistry.ts`)
  - `AWS_OFFICIAL_SERVICE_SVGS: Record<string, string>` (keyed by every `ServiceDef.id` in `SERVICE_CATALOG`)
  - `AWS_OFFICIAL_RESOURCE_SVGS: Record<string, string>` (keyed by every `ResourceIconType`)
  - Updated `ServiceIcon({ id, size })` and `ResourceIcon({ type, size })` rendering official AWS SVGs cleanly with accessible `aria-hidden` / sizing.

- [ ] **Step 1: Write failing tests in `apps/console-web/src/__tests__/M16IconsAndTheme.test.tsx`**
  - Assert every `s.id` in `SERVICE_CATALOG` has a unique entry in `AWS_OFFICIAL_SERVICE_SVGS` (explicitly assert `ec2 !== autoscaling`, `cloudfront !== route53`, and `efs !== ebs`).
  - Assert `sanitizeAwsSvg()` strips `<script>alert(1)</script>`, `onload="x()"`, `<foreignObject>...</foreignObject>`, and `href="https://evil.example/x"`.
  - Scan every `.svg` in `apps/console-web/src/icons/aws-official/` (via `node:fs`) and assert zero `<script`, zero `on[a-z]+=`, zero `<foreignObject`, and zero external `http(s):` `href`/`xlink:href`.
  - Assert `<ServiceIcon id="ec2" size="md" />` and `<ResourceIcon type="bucket" size={18} />` render `<svg` or `<img>` without throwing.
- [ ] **Step 2: Run test to verify it fails**
  - Run: `cd apps/console-web && npx vitest run src/__tests__/M16IconsAndTheme.test.tsx`
  - Expected: FAIL (`awsOfficialRegistry` missing).
- [ ] **Step 3: Implement `scripts/sync-aws-icons.mjs`**
  - Accept `--zip <path>` or download `Icon-package_07312026.5846e92413caa21490223536cc97f1269e44fa92.zip` to a temp directory, extract the matching `Arch_*_32.svg` (service) and `Res_*_48_Light.svg` (resource) entries for every service in `SERVICE_CATALOG` and every `ResourceIconType`.
  - Export `sanitizeAwsSvg(raw: string): string` that removes `<script>...</script>`, `<foreignObject>...</foreignObject>`, inline `on*=...` event attributes, `javascript:` URLs, and external `http(s):` `href`/`xlink:href` attributes, and enforces `viewBox` + safe attributes.
  - Write sanitized SVGs into `apps/console-web/src/icons/aws-official/` and generate `apps/console-web/src/icons/awsOfficialRegistry.ts` using static Vite `?raw` or URL imports so bundling works offline with zero runtime CDN requests.
  - Run the script to populate `apps/console-web/src/icons/aws-official/` and `awsOfficialRegistry.ts`.
- [ ] **Step 4: Update `ServiceIcons.tsx`, `ResourceIcons.tsx`, and `README.md`**
  - Render official SVG assets from `awsOfficialRegistry.ts` inside `ServiceIcon` and `ResourceIcon`, keeping existing geometric SVGs only as a fallback if an unknown key is passed.
  - Ensure `README.md` documents Decision `1a` and notes that official AWS Architecture Icons (`07312026`) are non-MIT assets embedded for local/private use (with the Apache-2.0 fallback noted if open-sourced later).
- [ ] **Step 5: Run tests to verify they pass**
  - Run: `cd apps/console-web && npx vitest run src/__tests__/M16IconsAndTheme.test.tsx && npm run build`
  - Expected: PASS and clean Vite build.
- [ ] **Step 6: Commit**
  - `git add scripts/sync-aws-icons.mjs apps/console-web/src/icons apps/console-web/src/__tests__/M16IconsAndTheme.test.tsx README.md`
  - `git commit -m "feat(m16): embed sanitized official AWS Architecture Icons 07312026"`

---

### Task 2: AWS Visual Refresh Theme (`#ec7211`), `AppLayoutToolbar`, Contextual Help Drawer (`tools`) & Dark Mode Token Migration

**Files:**
- Modify: `apps/console-web/package.json` (and `package-lock.json`)
- Create: `apps/console-web/src/helpContent.ts`
- Modify: `apps/console-web/src/theme.ts`
- Modify: `apps/console-web/src/main.tsx`
- Modify: `apps/console-web/src/context/ConsoleContext.tsx`
- Modify: `apps/console-web/src/components/ConsoleShell.tsx`
- Modify: `apps/console-web/src/styles/console-chrome.css`
- Modify: `apps/console-web/src/components/IAMExtras.tsx`
- Modify: `apps/console-web/src/components/MetricLineChart.tsx`
- Modify: `apps/console-web/src/pages/ECSPage.tsx`
- Modify: `apps/console-web/src/pages/EKSPage.tsx`
- Modify: `apps/console-web/src/pages/SSMPage.tsx`
- Test: `apps/console-web/src/__tests__/M16IconsAndTheme.test.tsx`

**Interfaces:**
- Consumes: `ServiceIcon` from Task 1.
- Produces:
  - `export type ConsoleThemeMode = "light" | "dark" | "system"`
  - `resolveEffectiveMode(mode: ConsoleThemeMode): "light" | "dark"`
  - `applyAwsConsoleTheme(): () => void` (calls `applyTheme` from `@cloudscape-design/components/theming` with primary button orange tokens: `colorBackgroundButtonPrimaryDefault: { light: "#ec7211", dark: "#ec7211" }`, `colorBackgroundButtonPrimaryHover: { light: "#eb5f07", dark: "#eb5f07" }`, `colorBackgroundButtonPrimaryActive: { light: "#d55805", dark: "#d55805" }`)
  - `getHelpContent(service: string, view: string): { title: string; summary: string; sections: Array<{ heading: string; body: string }>; links: Array<{ label: string; href: string }> }`
  - `ConsoleContextValue` additions: `toolsOpen: boolean`, `setToolsOpen: (open: boolean) => void`, `helpTopic: { service: string; view: string } | null`, `openHelp: (service?: string, view?: string) => void`, `effectiveThemeMode: "light" | "dark"`

- [ ] **Step 1: Install Cloudscape ecosystem packages**
  - Run: `cd apps/console-web && npm install @cloudscape-design/board-components @cloudscape-design/chart-components @cloudscape-design/code-view @cloudscape-design/collection-hooks @cloudscape-design/design-tokens`
  - Verify `package.json` lists all five packages and `npm ls --depth=0` reports no peer dependency errors.
- [ ] **Step 2: Write failing tests in `apps/console-web/src/__tests__/M16IconsAndTheme.test.tsx`**
  - Mock `window.matchMedia` for `(prefers-color-scheme: dark)` and assert:
    - `resolveEffectiveMode("system")` returns `"dark"` when `matches === true` and `"light"` when `matches === false`.
    - Firing the `change` listener on `matchMedia` while `themeMode === "system"` updates `document.documentElement.dataset.arenaTheme` dynamically.
  - Assert `applyAwsConsoleTheme()` invokes Cloudscape theming with `#ec7211`, `#eb5f07`, and `#d55805`.
  - Assert `getHelpContent("ec2", "instances")` and `getHelpContent("unknown", "view")` return non-empty `HelpPanelSpec` objects with `title` and `sections`.
  - Assert `ConsoleShell` renders the Help drawer (`<HelpPanel>`) when `openHelp()` is triggered (no longer hardcoded `toolsHide`).
- [ ] **Step 3: Run test to verify it fails**
  - Run: `cd apps/console-web && npx vitest run src/__tests__/M16IconsAndTheme.test.tsx`
  - Expected: FAIL (`applyAwsConsoleTheme` / `resolveEffectiveMode` / `getHelpContent` missing).
- [ ] **Step 4: Implement `theme.ts`, `main.tsx`, `helpContent.ts`, `ConsoleContext.tsx`, and `ConsoleShell.tsx`**
  - Update `theme.ts` to support `"light" | "dark" | "system"`, `resolveEffectiveMode`, `subscribeSystemTheme`, and `applyAwsConsoleTheme()` via `@cloudscape-design/components/theming`.
  - Call `applyAwsConsoleTheme()` once in `main.tsx` alongside global styles.
  - Create `helpContent.ts` covering `home` plus all service categories/key views (`ec2`, `vpc`, `s3`, `iam`, `lambda`, `cloudwatch`, `cloudformation`, `route53`, `rds`, `ecs`, `eks`, `organizations`, `controltower`, `settings`, etc.) with AWS-accurate contextual docs and CLI hints.
  - Migrate `ConsoleShell.tsx` from `AppLayout` to `AppLayoutToolbar` (`@cloudscape-design/components/app-layout-toolbar`), remove `toolsHide`, wire `toolsOpen`, `onToolsChange`, and `<HelpPanel>` rendered from `getHelpContent(helpTopic?.service ?? route.service, helpTopic?.view ?? route.view)`.
  - Replace hardcoded light-only inline colors in `IAMExtras.tsx`, `MetricLineChart.tsx`, `ECSPage.tsx`, `EKSPage.tsx`, `SSMPage.tsx`, and `console-chrome.css` with `@cloudscape-design/design-tokens` CSS variables (`var(--color-background-container-content-...)` / Cloudscape CSS vars or `[data-arena-theme="dark"]` scoped tokens matching Cloudscape Visual Refresh).
- [ ] **Step 5: Run tests to verify they pass**
  - Run: `cd apps/console-web && npm test && npm run build`
  - Expected: PASS (existing 18 suites + new M16 tests) and clean build.
- [ ] **Step 6: Commit**
  - `git add apps/console-web/package.json apps/console-web/package-lock.json apps/console-web/src`
  - `git commit -m "feat(m16): apply AWS Visual Refresh theme, AppLayoutToolbar, Help drawer, and dark-mode tokens"`

---

### Task 3: Server-Persisted Console Preferences (`console_preferences` SQLite + BFF) & Unified Settings Page

**Files:**
- Modify: `backend/internal/db/schema.go`
- Create: `backend/internal/bff/preferences.go`
- Modify: `backend/internal/bff/bff.go` (add `Store *db.Store` to `Deps`, register routes)
- Modify: `backend/cmd/aws-arena/main.go` (pass `Store: store` to `bff.New`)
- Create: `backend/internal/bff/preferences_test.go`
- Modify: `apps/console-web/src/api.ts`
- Modify: `apps/console-web/src/context/ConsoleContext.tsx`
- Create: `apps/console-web/src/pages/UnifiedSettingsPage.tsx`
- Modify: `apps/console-web/src/App.tsx`
- Test: `apps/console-web/src/__tests__/M16PreferencesAndChrome.test.tsx`

**Interfaces:**
- Produces (Go / HTTP):
  - SQLite table `console_preferences (scope TEXT PRIMARY KEY, data_json TEXT NOT NULL, updated_at TEXT NOT NULL)` (global row `scope = 'default'`, surviving session restarts & subdomain changes).
  - `GET /api/console/preferences` → `200 OK` JSON:
    ```json
    {
      "theme_mode": "light|dark|system",
      "density_mode": "comfortable|compact",
      "favorites": ["iam", "vpc", "ec2", "s3", "lambda", "cloudwatch"],
      "favorites_display": "icon-and-text|icon-only",
      "favorites_size": "small|large",
      "recently_visited": ["ec2", "vpc", "iam", "s3"],
      "account_colors": { "111111111111": "teal" },
      "home_layout": [{ "id": "recently-visited", "columnSpan": 2, "rowSpan": 3 }],
      "hidden_regions": [],
      "default_region": "us-east-1",
      "role_history": []
    }
    ```
  - `PUT /api/console/preferences` → enforces `http.MaxBytesReader` at `65536` bytes (`413` on overflow), validates enums (`theme_mode`, `density_mode`, `favorites_display`, `favorites_size`, `account_colors` values in `none|pink|purple|dark-blue|light-blue|teal|green|yellow|orange|red`), persists to SQLite, returns saved JSON.
- Produces (TS):
  - `ConsolePreferences` type, `fetchConsolePreferences()`, `saveConsolePreferences(patch: Partial<ConsolePreferences>)`
  - `UnifiedSettingsPage` reachable at route `#settings/user` and `#settings/account` (2 tabs: `User settings` | `Account settings`).

- [ ] **Step 1: Write failing Go tests in `backend/internal/bff/preferences_test.go`**
  - `TestPreferencesRoundTripAcrossInstances`: `PUT /api/console/preferences` with `theme_mode: "system"`, `favorites: ["s3","ec2"]`, `account_colors: {"111111111111":"red"}`, `home_layout: [...]`, then construct a fresh `bff.New` pointing at the same SQLite `*db.Store` and assert `GET /api/console/preferences` returns identical values.
  - `TestPreferencesRejectsOversizePayload`: `PUT` body > 65536 bytes returns HTTP `413`.
  - `TestPreferencesRejectsInvalidEnums`: `PUT` with `theme_mode: "neon"` or `account_colors: {"111111111111":"chartreuse"}` returns HTTP `400`.
- [ ] **Step 2: Run Go tests to verify failure**
  - Run: `cd backend && go test -v ./internal/bff -run TestPreferences`
  - Expected: FAIL (404 / routes missing).
- [ ] **Step 3: Implement `console_preferences` schema, `backend/internal/bff/preferences.go`, and wire in `bff.go` + `main.go`**
  - Add table in `db/schema.go`.
  - Implement `registerPreferenceRoutes()` with defaults, merge-patch semantics (preserving omitted keys), `65536`-byte cap, enum validation, and atomic SQLite `INSERT ... ON CONFLICT(scope) DO UPDATE`.
  - Register `GET /api/console/preferences` and `PUT /api/console/preferences` in `bff.go`; wire `Store: store` in `main.go`.
- [ ] **Step 4: Run Go tests to verify pass**
  - Run: `cd backend && go test -count=1 -race ./internal/bff -run TestPreferences`
  - Expected: PASS.
- [ ] **Step 5: Write failing frontend tests in `apps/console-web/src/__tests__/M16PreferencesAndChrome.test.tsx`**
  - Clear `localStorage`, mock `GET /api/console/preferences` returning `theme_mode: "dark"`, `favorites: ["s3", "rds"]`, `account_colors: { "111111111111": "orange" }`, and assert `ConsoleProvider` hydrates those exact values (simulating a brand-new `<sid>.console.localhost` session subdomain).
  - Render `<UnifiedSettingsPage />`, switch between `User settings` and `Account settings` tabs, change Account Color to `red` and Favorites Display to `icon-only`, and assert `PUT /api/console/preferences` is called with the updated values.
- [ ] **Step 6: Run frontend test to verify failure**
  - Run: `cd apps/console-web && npx vitest run src/__tests__/M16PreferencesAndChrome.test.tsx`
  - Expected: FAIL (`UnifiedSettingsPage` missing).
- [ ] **Step 7: Implement `api.ts`, `ConsoleContext.tsx` hydration/debounced save, `UnifiedSettingsPage.tsx`, and route `#settings` in `App.tsx`**
  - Keep `localStorage` as fast initial cache while hydrating from `fetchConsolePreferences()` on mount and debouncing `saveConsolePreferences()` on user updates.
  - Build `UnifiedSettingsPage.tsx` with 2 tabs matching real AWS Unified Settings:
    - `User settings`: Visual mode (`Light` / `Dark` / `Browser default`), Density (`Comfortable` / `Compact`), Favorites bar display (`Icon and text` / `Icon only`), Favorites icon size (`Small` / `Large`), Default region, Keyboard shortcuts reference.
    - `Account settings`: Account color selector (`None`, `Pink`, `Purple`, `Dark blue`, `Light blue`, `Teal`, `Green`, `Yellow`, `Orange`, `Red`) and Region visibility toggles (hide unused regions in the top selector).
- [ ] **Step 8: Run frontend tests to verify pass**
  - Run: `cd apps/console-web && npx vitest run src/__tests__/M16PreferencesAndChrome.test.tsx && npm run build`
  - Expected: PASS.
- [ ] **Step 9: Commit**
  - `git add backend/internal/db/schema.go backend/internal/bff backend/cmd/aws-arena/main.go apps/console-web/src`
  - `git commit -m "feat(m16): add SQLite-persisted console preferences and 2-tab Unified Settings page"`

---

### Task 4: AWS Top Navigation Bar Parity, Full Region Catalog, Reactive Notifications Bell & Inline `AccessDenied` Decoder

**Files:**
- Modify: `apps/console-web/src/serviceCatalog.ts`
- Modify: `apps/console-web/src/components/AwsTopHeader.tsx`
- Modify: `apps/console-web/src/components/SwitchRoleModal.tsx`
- Modify: `apps/console-web/src/awsClient.ts`
- Modify: `apps/console-web/src/context/ConsoleContext.tsx`
- Test: `apps/console-web/src/__tests__/M16PreferencesAndChrome.test.tsx`

**Interfaces:**
- Consumes: `ConsolePreferences` & `openHelp` from Tasks 2–3; `HomeWidgetsResponse` shape from Task 6 (gracefully handles absent/loading data).
- Produces:
  - `REGION_GROUPS`: `Array<{ group: string; regions: Array<{ code: string; label: string; optIn?: boolean }> }>` (30+ AWS regions grouped by North America, Europe, Asia Pacific, South America, Middle East & Africa; `controltower.isGlobal = true`).
  - `parseDecodedAccessDenied(errText: string): DecodedAuthFailure | null` in `awsClient.ts` (extracts base64 after `Encoded authorization failure message:`, decodes JSON safely, returns `null` on invalid/truncated base64).
  - Updated `SwitchRoleModal` with separate Account ID + Role Name (or full ARN toggle), Display Name, Swatch Color, Session Duration (`900`–`43200`), optional inline Session Policy JSON, and persists recent entries to `preferences.role_history`.

- [ ] **Step 1: Write failing tests in `apps/console-web/src/__tests__/M16PreferencesAndChrome.test.tsx`**
  - `parseDecodedAccessDenied`: valid encoded payload returns `{ allowed: false, account, principal, action, resource, source, reason, region }`; truncated/corrupted base64 returns `null` without throwing.
  - `AwsTopHeader` Notifications bell: mock `GET /api/console/home-widgets` returning `{ health: { open_issues: 1, ... }, security: { failed_controls: 2, ... }, alarms: { alarm: 3, ... }, denied_events: [...] }` and assert badge count renders **without** visiting Control Tower or CloudTrail pages first.
  - `AwsTopHeader` Help (`?`) button opens dropdown with `Contextual help panel` triggering `openHelp()`.
  - `AwsTopHeader` Account button renders the configured Account Color strip from `preferences.account_colors[session.account_id]`.
  - Mega-Menu displays a `Recently visited` section at the top when `recentlyVisited` is non-empty.
  - Region dropdown groups regions by geography and shows `Disabled / Opt-in` count reflecting `session.regions` and `hidden_regions`.
- [ ] **Step 2: Run test to verify failure**
  - Run: `cd apps/console-web && npx vitest run src/__tests__/M16PreferencesAndChrome.test.tsx`
  - Expected: FAIL.
- [ ] **Step 3: Implement `serviceCatalog.ts`, `awsClient.ts`, `ConsoleContext.tsx`, `AwsTopHeader.tsx`, and `SwitchRoleModal.tsx`**
  - Expand `REGION_LABELS` & add `REGION_GROUPS` (30+ commercial + opt-in regions); mark `controltower` `isGlobal: true`.
  - Add `parseDecodedAccessDenied` in `awsClient.ts`; in `ConsoleContext.tsx` `notifyError()`, auto-detect encoded authorization failure messages and render a concise readable summary (`action`, `resource`, `source`, `reason`) plus a 1-click `Decode in STS Decoder` link instead of raw base64 dumps.
  - Update `AwsTopHeader.tsx`: add `?` Help/Support menu, link `See all user settings` in gear popover to `#settings/user`, add `Recently visited` strip in Mega-Menu, switch Notifications bell from passive `getQueryData` to reactive `useQuery(["home-widgets", activeRegion])`, apply Account Color strip + Role History in Account dropdown, support `favorites_display` (`icon-and-text` / `icon-only`) and `favorites_size` (`small` / `large`), and render `session.expires_at` countdown notice when `< 15m` remains.
  - Upgrade `SwitchRoleModal.tsx` with Account ID + Role Name + Display Name + Color Swatch + Duration + optional Session Policy JSON, forwarding `policy` and `duration_seconds` to `POST /api/console/switch-role`.
- [ ] **Step 4: Run tests to verify pass**
  - Run: `cd apps/console-web && npm test && npm run build`
  - Expected: PASS.
- [ ] **Step 5: Commit**
  - `git add apps/console-web/src`
  - `git commit -m "feat(m16): align top nav bar, region groups, reactive bell, SwitchRoleModal, and inline AccessDenied decoder"`

---

### Task 5: Deep Linking (`route.resourceId`), URL `?region=` Sync & Collection Preferences

**Files:**
- Modify: `apps/console-web/src/context/ConsoleContext.tsx`
- Modify: `apps/console-web/src/components/AwsTopHeader.tsx`
- Modify: `apps/console-web/src/components/ResourceTable.tsx`
- Modify: `apps/console-web/src/pages/{EC2Page,VPCPage,IAMPage,RDSPage,ECSPage,EKSPage,CloudFormationPage,Route53Page,OrganizationsPage,APIGatewayPage,DynamoDBPage,SQSPage,SNSPage,KMSPage,SecretsManagerPage}.tsx`
- Test: `apps/console-web/src/__tests__/M16DeepLinking.test.tsx`

**Interfaces:**
- Consumes: `ConsoleContext` from Tasks 3–4.
- Produces:
  - `parseHashRoute` & `formatHashRoute` preserve optional `?region=<code>` query parameter inside the URL search or hash query (`window.history.replaceState` keeps `region` synced without breaking SPA routing).
  - `useResourceCollection` / `ResourceTable` `CollectionPreferences` adds `visibleContentPreference`, `wrapLinesPreference`, and `stripedRowsPreference`.

- [ ] **Step 1: Write failing tests in `apps/console-web/src/__tests__/M16DeepLinking.test.tsx`**
  - Loading with `window.location.hash = "#ec2/instances/i-0abc123"` and `window.location.search = "?region=eu-west-1"` initializes `activeRegion === "eu-west-1"`, `route === { service: "ec2", view: "instances", resourceId: "i-0abc123" }`, and records `"ec2"` in `recentlyVisited`.
  - Dispatching `hashchange` to `#vpc/subnets/subnet-999` updates `route` and appends `"vpc"` to the front of `recentlyVisited`.
  - Clicking an EC2 live-search result in `AwsTopHeader` navigates to `#ec2/instances/i-0abc123` (preserving `resourceId`, not dropping it).
  - `ResourceTable` renders `CollectionPreferences` with page size, wrap lines, striped rows, and visible columns options.
- [ ] **Step 2: Run test to verify failure**
  - Run: `cd apps/console-web && npx vitest run src/__tests__/M16DeepLinking.test.tsx`
  - Expected: FAIL.
- [ ] **Step 3: Implement `?region=` URL sync, `recentlyVisited` on load/`hashchange`, universal `resourceId` pass-through in `AwsTopHeader`, `ResourceTable` preferences, and `route.resourceId` auto-selection in the 15 listed service pages**
  - On each target service page, add a focused `useEffect` reading `route.resourceId` to select the matching row/item (and open SplitPanel or detail view when present) without breaking existing manual selection.
- [ ] **Step 4: Run tests to verify pass**
  - Run: `cd apps/console-web && npm test && npm run build`
  - Expected: PASS.
- [ ] **Step 5: Commit**
  - `git add apps/console-web/src`
  - `git commit -m "feat(m16): add universal deep linking, URL region sync, and rich table preferences"`

---

### Task 6: Modular AWS Console Home (`@cloudscape-design/board-components`) & Cost/Health/Security BFF

**Files:**
- Create: `backend/internal/bff/home_widgets.go`
- Create: `backend/internal/bff/home_widgets_test.go`
- Modify: `backend/internal/bff/bff.go` (register `GET /api/console/home-widgets`)
- Modify: `apps/console-web/src/api.ts`
- Create: `apps/console-web/src/components/HomeBoardWidgets.tsx`
- Modify: `apps/console-web/src/pages/HomePage.tsx`
- Test: `apps/console-web/src/__tests__/M16ConsoleHomeBoard.test.tsx`

**Interfaces:**
- Produces (Go / HTTP):
  - `GET /api/console/home-widgets?region=...` → `200 OK`:
    ```json
    {
      "region": "us-east-1",
      "cost": { "current_month_usd": 42.15, "forecasted_usd": 65.00, "by_service": [{ "service": "EC2", "usd": 15.20 }] },
      "health": { "open_issues": 0, "scheduled_changes": 0, "other_notifications": 0, "items": [] },
      "security": { "score_percent": 100, "failed_controls": 0, "total_controls": 0, "high_findings": 0, "critical_findings": 0 },
      "alarms": { "alarm": 0, "ok": 0, "insufficient_data": 0 },
      "denied_events": []
    }
    ```
    Cost estimator computes deterministic local estimates from active session resources (`ec2` instances by type, `nat` gateways, `elbv2` LBs, `ebs` volumes GiB, `rds`/`elasticache` if reachable via Gateway, else gracefully skipped).
- Produces (TS): `fetchHomeWidgets(region?: string)`, `HomeWidgetsResponse`, `HOME_WIDGET_CATALOG`, `HomeBoardWidgets`.

- [ ] **Step 1: Write failing Go tests in `backend/internal/bff/home_widgets_test.go`**
  - Seed 1 `t3.small` running EC2 instance, 1 NAT Gateway, 1 20 GiB EBS volume, and 1 denied `audit_events` row; call `GET /api/console/home-widgets?region=us-east-1` and assert `cost.current_month_usd > 0`, `cost.forecasted_usd >= cost.current_month_usd`, `by_service` includes `EC2` and `VPC`, and `denied_events` length is 1.
  - Assert empty session returns zeroed struct with `score_percent: 100` (no division-by-zero panic or 500).
- [ ] **Step 2: Run Go tests to verify failure**
  - Run: `cd backend && go test -v ./internal/bff -run TestHomeWidgets`
  - Expected: FAIL (404).
- [ ] **Step 3: Implement `backend/internal/bff/home_widgets.go` and register route in `bff.go`**
  - Guard all optional dependencies (`EC2Store`, `ELBv2`, `ControlTower`, `CloudTrail`, `Gateway`) so unit tests and partial sessions degrade cleanly.
- [ ] **Step 4: Run Go tests to verify pass**
  - Run: `cd backend && go test -count=1 -race ./internal/bff -run TestHomeWidgets`
  - Expected: PASS.
- [ ] **Step 5: Write failing frontend tests in `apps/console-web/src/__tests__/M16ConsoleHomeBoard.test.tsx`**
  - Render `<HomePage session={...} manifest={...} />` and assert:
    - Board widgets render: `Recently visited`, `AWS Health`, `Cost and usage`, `Security`, `Resource summary`, `Explore AWS`.
    - Clicking `Add widgets` opens the palette (`ItemsPalette` / modal drawer) allowing toggling/adding a widget and persisting `home_layout` via `saveConsolePreferences`.
    - Clicking `Reset to default layout` restores default widget list.
    - `All services` directory filters using `availableServices(manifest)` (disabled services do NOT appear).
- [ ] **Step 6: Run frontend tests to verify failure**
  - Run: `cd apps/console-web && npx vitest run src/__tests__/M16ConsoleHomeBoard.test.tsx`
  - Expected: FAIL.
- [ ] **Step 7: Implement `HomeBoardWidgets.tsx`, update `HomePage.tsx` (pass `manifest` prop from `App.tsx`) and `api.ts`**
  - Use `@cloudscape-design/board-components` (`Board`, `BoardItem`, `ItemsPalette`) with `⋮⋮` drag handle, `⋮` remove menu, bottom-right resize handle, and `@cloudscape-design/chart-components` (or Cloudscape `BarChart` from `@cloudscape-design/components/bar-chart`) for the Cost & Usage monthly bar chart.
  - Header matches AWS Console Home: `Console Home` + `Info` link left, `Reset to default layout` + orange primary `+ Add widgets` pill right.
- [ ] **Step 8: Run frontend tests to verify pass**
  - Run: `cd apps/console-web && npm test && npm run build`
  - Expected: PASS.
- [ ] **Step 9: Commit**
  - `git add backend/internal/bff/home_widgets.go backend/internal/bff/home_widgets_test.go backend/internal/bff/bff.go apps/console-web/src`
  - `git commit -m "feat(m16): build modular Cloudscape Board Console Home with Cost, Health, and Security widgets"`

---

### Task 7: Visual CloudWatch Dashboards, Cloudscape Metrics Charts & AWS-Legend VPC Resource Map + "VPC and more"

**Files:**
- Create: `apps/console-web/src/components/CloudWatchDashboardCanvas.tsx`
- Modify: `apps/console-web/src/pages/CloudWatchPage.tsx`
- Modify: `apps/console-web/src/components/VpcResourceMap.tsx`
- Modify: `apps/console-web/src/styles/console-chrome.css`
- Modify: `apps/console-web/src/pages/VPCPage.tsx`
- Test: `apps/console-web/src/__tests__/M16VisualWidgets.test.tsx`

**Interfaces:**
- Produces:
  - `CloudWatchDashboardCanvas({ dashboardName, bodyJson, region, onSaveBody }: Props)` — parses `DashboardBody`, renders `metric` widgets with live `GetMetricStatistics` charts (via Cloudscape `LineChart`) and `text` markdown widgets in a 24-column responsive grid, with JSON toggle and graceful error `Alert` for invalid JSON/unknown widgets.
  - `VpcResourceMap` adds optional `transitGateways?: TGWItem[]` and `tgwAttachments?: TGWAttachmentItem[]`; colors public subnets green and private subnets blue; renders solid edges for VPC→Subnet & Subnet→RTB associations and dotted edges (`stroke-dasharray="5 4"`) for RTB→Traffic targets (IGW, NAT, VPCE, Peering, TGW).
  - `VPCPage` Create VPC modal adds `"VPC only"` vs `"VPC and more"` `Tiles` (with AZ count, public/private subnet counts, NAT option, S3 Gateway VPCE option, live `VpcResourceMap` preview) and fixes the NAT subnet filter bug (`VPCPage.tsx:1437`, replacing `assocSubModal?.vpcId` with `!natVpc`).

- [ ] **Step 1: Write failing tests in `apps/console-web/src/__tests__/M16VisualWidgets.test.tsx`**
  - `CloudWatchDashboardCanvas` renders a `metric` widget title and a `text` widget body when given valid JSON; renders `<Alert type="error">` (no crash) when given malformed JSON `{broken` or a widget missing `properties.metrics`.
  - `VpcResourceMap` renders public subnet node with `.vpc-map-subnet-public` (green accent) and private subnet node with `.vpc-map-subnet-private` (blue accent), solid `.vpc-map-edge-solid` association paths vs dotted `.vpc-map-edge-dotted` traffic paths, and includes a `tgw-123` node when `tgwAttachments` references `vpc.id`.
  - `VPCPage` Create VPC modal toggles `"VPC and more"` tile, previews generated subnets/IGW/RTB, and submits `CreateVpc`, `CreateSubnet`, `CreateInternetGateway`, `AttachInternetGateway`, and `CreateRoute` calls in order.
- [ ] **Step 2: Run tests to verify failure**
  - Run: `cd apps/console-web && npx vitest run src/__tests__/M16VisualWidgets.test.tsx`
  - Expected: FAIL.
- [ ] **Step 3: Implement `CloudWatchDashboardCanvas.tsx`, update `CloudWatchPage.tsx`, `VpcResourceMap.tsx`, `console-chrome.css`, and `VPCPage.tsx`**
  - Replace raw `<pre>` dashboard viewer in `CloudWatchPage.tsx:701-713` with `CloudWatchDashboardCanvas` (keeping raw JSON available via an `"Edit JSON"` toggle). Fix `SAMPLE_DASHBOARD` to use `activeRegion` instead of hardcoded `"us-east-1"`.
  - Update `VpcResourceMap.tsx` + `console-chrome.css` with Light/Dark-safe green/blue subnet tints, solid vs dotted SVG connectors, inline legend, and TGW attachment rendering.
  - Fix `VPCPage.tsx:1437` NAT modal subnet filter bug and add `"VPC and more"` creation mode.
- [ ] **Step 4: Run tests to verify pass**
  - Run: `cd apps/console-web && npm test && npm run build`
  - Expected: PASS.
- [ ] **Step 5: Commit**
  - `git add apps/console-web/src`
  - `git commit -m "feat(m16): add visual CloudWatch Dashboards, AWS-legend VPC Resource Map with TGW, and VPC-and-more wizard"`

---

### Task 8: Lambda Multi-File Code Editor (`CodeView` + File Tree), Test Event Templates & EC2 Launch Wizard Parity

**Files:**
- Modify: `backend/internal/bff/m3.go` (`POST /api/console/lambda/functions/{name}/code` + decoded `log_result` on `/invoke`)
- Modify: `backend/internal/bff/m3_test.go`
- Create: `apps/console-web/src/components/CodeEditorPanel.tsx`
- Modify: `apps/console-web/src/pages/LambdaPage.tsx`
- Modify: `apps/console-web/src/pages/EC2Page.tsx`
- Test: `apps/console-web/src/__tests__/M16EditorAndWizards.test.tsx`

**Interfaces:**
- Produces (Go / HTTP):
  - `POST /api/console/lambda/functions/{name}/code` accepts `{ files?: Record<string, string>, code_text?: string, filename?: string, runtime?: string, zip_base64?: string }`. When `files` is supplied, validates paths (reject empty, leading `/`, `..`, or `> 200` files / `> 4 MiB`), builds a deterministic multi-file ZIP (`zipFiles()`), and sends `ZipFile` to Gateway.
  - `POST /api/console/lambda/functions/{name}/invoke` returns `{ status_code, payload, function_error, log_result }` (base64-decoding `X-Amz-Log-Result` response header when present).
- Produces (TS):
  - `CodeEditorPanel({ value, language, onChange, readOnly? })` using `@cloudscape-design/code-view` (`CodeView` preview with highlight + toggleable editable monospace buffer with tab-key indent & line count).
  - `LAMBDA_EVENT_TEMPLATES`: `apigw-proxy`, `s3-put`, `sqs-batch`, `sns-notification`, `eventbridge-scheduled`, `dynamodb-stream`.

- [ ] **Step 1: Write failing Go tests in `backend/internal/bff/m3_test.go`**
  - `TestLambdaMultiFileCodePreservesSiblingFiles`: deploy `files: {"handler.py": "v1", "utils.py": "keep-me"}`, then re-deploy `files: {"handler.py": "v2", "utils.py": "keep-me"}`, unzip payload forwarded to Lambda and assert `utils.py == "keep-me"` and `handler.py == "v2"`.
  - `TestLambdaCodeRejectsPathTraversal`: `files: {"../evil.py": "x"}` returns HTTP `400`.
  - `TestLambdaCodeLegacySingleFileCompat`: `{ code_text: "print(1)", filename: "index.py" }` continues to work identically.
  - `TestLambdaInvokeReturnsDecodedLogResult`: mock Gateway returning `X-Amz-Log-Result: btoa("START RequestId")` and assert response JSON contains `log_result: "START RequestId"`.
- [ ] **Step 2: Run Go tests to verify failure**
  - Run: `cd backend && go test -v ./internal/bff -run "TestLambda(MultiFile|Code|Invoke)"`
  - Expected: FAIL.
- [ ] **Step 3: Implement `zipFiles()`, path validation, and `log_result` decoding in `backend/internal/bff/m3.go`**
- [ ] **Step 4: Run Go tests to verify pass**
  - Run: `cd backend && go test -count=1 -race ./internal/bff -run "TestLambda(MultiFile|Code|Invoke)"`
  - Expected: PASS.
- [ ] **Step 5: Write failing frontend tests in `apps/console-web/src/__tests__/M16EditorAndWizards.test.tsx`**
  - Lambda Code tab renders file list for a 2-file function (`handler.py`, `utils.py`); editing `handler.py`, switching to `utils.py`, and clicking `Deploy` posts `{ files: { "handler.py": "<edited>", "utils.py": "<original>" } }` (no silent file wipe).
  - Lambda Test tab selects `s3-put` template and populates Event JSON, and renders decoded `log_result` inside Execution result.
  - EC2 Launch Wizard renders AMI `Tiles`, expanded instance type options (6+ types incl. `t3.nano`–`m6i.large` & `t4g.micro`), Storage step (root EBS GiB + encrypted checkbox + volume type), and `MinCount`/`MaxCount` field.
  - EC2 Instances table displays `pending` / `stopping` / `shutting-down` with accurate `StatusIndicator` types (not `"stopped"`) and shows a confirmation Modal before calling `TerminateInstances`.
- [ ] **Step 6: Run frontend tests to verify failure**
  - Run: `cd apps/console-web && npx vitest run src/__tests__/M16EditorAndWizards.test.tsx`
  - Expected: FAIL.
- [ ] **Step 7: Implement `CodeEditorPanel.tsx`, update `LambdaPage.tsx` and `EC2Page.tsx`**
  - In `LambdaPage.tsx`, track full `codeFiles: Record<string, string>` draft map, allow adding/selecting/editing files, show `LAMBDA_EVENT_TEMPLATES` selector in Test tab, display `log_result` & `function_error`, and add a CloudWatch `LineChart` summary in Monitor tab.
  - In `EC2Page.tsx`, add AMI `Tiles`, expanded instance types, Storage step (note: passes root EBS info cleanly where supported), Terminate confirmation Modal, and accurate `StatusIndicator` mapping (`running→success`, `pending→pending`, `stopping|shutting-down→in-progress`, `stopped|terminated→stopped`).
- [ ] **Step 8: Run frontend tests to verify pass**
  - Run: `cd apps/console-web && npm test && npm run build`
  - Expected: PASS.
- [ ] **Step 9: Commit**
  - `git add backend/internal/bff/m3.go backend/internal/bff/m3_test.go apps/console-web/src`
  - `git commit -m "feat(m16): add multi-file Lambda editor with templates and upgrade EC2 Launch Wizard"`

---

### Task 9: E2E Verification Script (`scripts/verify-m16.sh`), Full Regression Suite & Browser Visual Audit

**Files:**
- Create: `scripts/verify-m16.sh` (`chmod +x`)

**Interfaces:**
- Consumes: All deliverables from Tasks 1–8.
- Produces: Repeatable M16 E2E gate script proving live API/UI persistence, visual parity, and zero resource leaks.

- [ ] **Step 1: Write `scripts/verify-m16.sh`**
  - Boot a fresh session via `/api/arena/sessions`, verify:
    1. `GET /api/console/preferences` returns valid defaults.
    2. `PUT /api/console/preferences` updates `theme_mode`, `account_colors`, `favorites`, and `home_layout`; stopping the session and starting a **new** session still returns those persisted preferences via `GET /api/console/preferences` (proving persistence across `<sid>.console.localhost` origins).
    3. `GET /api/console/home-widgets?region=us-east-1` returns `cost`, `health`, `security`, `alarms`, and `denied_events`.
    4. Multi-file Lambda deploy via `POST /api/console/lambda/functions/{name}/code` preserves both files and `invoke` returns `log_result`.
    5. Clean teardown with `containers=0 networks=0 volumes=0` leaked.
- [ ] **Step 2: Run full automated regression suites**
  - Run: `cd backend && go test -count=1 -race ./...`
  - Run: `cd apps/console-web && npm test && npm run build`
  - Run: `cd apps/arena-web && npm test && npm run build`
  - Run: `./scripts/verify-m16.sh && ./scripts/verify-m6.sh && ./scripts/verify-m1.sh`
  - Expected: All exit `0`, 0 leaks.
- [ ] **Step 3: Perform live browser visual inspection (Light & Dark modes)**
  - Inspect Console Home (`Board` widgets + official AWS icons + orange `#ec7211` `+ Add widgets`), Unified Settings (2 tabs + Account Color), Top Nav Bar (`?` Help drawer + Region groups + reactive Notifications bell), EC2 Launch Wizard, VPC Resource Map + `"VPC and more"`, CloudWatch Dashboards canvas, and Lambda Code/Test tabs.
  - Confirm `0` JS console errors and `0` unexpected HTTP 4xx/5xx responses.
- [ ] **Step 4: Commit verification script & hand off for review/merge**
  - `git add scripts/verify-m16.sh`
  - `git commit -m "test(m16): add verify-m16 E2E verification script"`
