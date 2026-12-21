# AWS UI Specification Blueprint — Chrome Global, Console Home, Access Portal & Unified Settings

> **Status:** Researched / In Progress  
> **Milestone:** M22  
> **AWS Console Target:** Visual Refresh (2025/2026)  
> **Frontend Paths:**
> - `apps/console-web/src/components/AwsTopHeader.tsx`
> - `apps/console-web/src/components/ConsoleShell.tsx`
> - `apps/console-web/src/styles/console-chrome.css`
> - `apps/console-web/src/helpContent.ts`
> - `apps/console-web/src/pages/HomePage.tsx`
> - `apps/console-web/src/pages/AccessPortalPage.tsx`
> - `apps/console-web/src/pages/UnifiedSettingsPage.tsx`
> **Scope:** Global Console Chrome & Entry Pages

---

## 1. Service Overview & Official References

- **Official AWS Console Documentation:**
  - Getting started with the AWS Management Console (unified navigation bar, global search `Alt+S`, favorites bar, region selector, account menu, unified settings / UXC).
  - AWS Management Console Home (modular Board widgets, Add widgets palette, Reset to default layout).
  - AWS IAM Identity Center — AWS access portal (`AWS Account` and `Shortcuts` tabs, expandable accounts, role assignment launch & temporary credentials).
  - AWS Console Unified Settings (`User settings` and `Account settings` tabs, visual mode, density, favorites bar options, default region, account color, region visibility).
- **Cloudscape Design System Reference Patterns:**
  - `AppLayoutToolbar` with `footerSelector`, `contentType`, `SplitPanel` position preferences (`bottom` / `side`), and contextual `HelpPanel` (`tools`).
  - `Board` / `BoardItem` / `ItemsPalette` for Console Home.
  - `ContentLayout`, `Tabs`, `ExpandableSection`, `RadioGroup`, `Toggle`, `TextFilter`, `CopyToClipboard`.
- **Branding Decision:**
  - Top bar branding uses **`AWS Arena`** (per explicit user decision #2), keeping `Arena Cube` logo mark and local simulator disclosure in the footer.

---

## 2. Navigation, Chrome & Deep Links

### Global Top Bar (`#aws-arena-top-chrome`)
- **Left:** `AWS Arena` home button (`#home`), `Services` 9-dot mega-menu trigger (categories + `Recently visited` + filter + favorite stars).
- **Center:** Unified Search Bar (`Alt+S` / `/`) with:
  - Scope filter pills: `All` | `Services` | `Features` | `Resources`
  - Keyboard navigation: `ArrowDown` / `ArrowUp` / `Enter` / `Escape`
  - Live resource results + feature deep-links
- **Right:** Session expiry pill (`<15m`), `CloudShell`, `Activity` (live SSE CloudTrail drawer + denied badge), `Notifications` bell, `Help` (`?`), `Settings` (gear popover), `Region Selector` (inline `Filter regions` search + grouped enabled regions + Disabled / Opt-in section + link to Account settings), `Account Menu` (Account Color strip, copyable Account ID, CLI exports, AWS quick links: `Billing and Cost Management`, `Security credentials`, `Organization`, member accounts, role history, `AWS access portal`, `Switch role...`, `Account settings`, `Back to Management`).
- **Favorites Bar:** Pinned services respecting `icon-and-text` / `icon-only` and `small` / `large`, with HTML5 drag-and-drop reordering persisted via `updatePreferences({ favorites })`.

### Console Footer (`#aws-arena-footer`)
- Passed to `AppLayoutToolbar` via `footerSelector="#aws-arena-footer"`.
- Compact bar showing: `© AWS Arena (Local Simulator)` · active region · quick links (`Unified Settings`, `CloudShell`, `Help`).

### Deep Links & `contentType`
| Page | Route | `contentType` |
| --- | --- | --- |
| Console Home | `#home` | `default` |
| AWS Access Portal | `#portal/accounts` (standalone chrome) | N/A |
| Unified Settings | `#settings/user` \| `#settings/account` | `default` |

---

## 3. Page Specifications

### A. Console Home (`HomePage.tsx`)
- `Header variant="h1"` with `<AwsInfoLink service="home" view="overview" />`, `Reset to default layout`, and primary `Add widgets` (`#ec7211`).
- Modular `HomeBoardWidgets` (`Recently visited`, `AWS Health`, `Cost and usage`, `Security`, `Resource summary`, `Explore AWS`, optional widgets).
- `All services` directory (`data-testid="all-services-directory"`) with search input **and** category filter pills (`All`, plus active catalog categories) with star toggle per service.

### B. AWS Access Portal (`AccessPortalPage.tsx`)
- Mirrors the real AWS Access Portal (`*.awsapps.com/start` Cloudscape Visual Refresh) using Light/Dark design tokens and dedicated `.aws-portal-*` styles in `console-chrome.css`.
- Sticky dark top bar with Arena Cube mark, copyable IAM Identity Center start URL pill, Org/Control Tower badges, quick links (`Organizations`, `Control Tower`, `IAM Identity Center`), theme toggle, Settings link, and user badge.
- Three `<Tabs>`:
  - `Accounts`: `All accounts (N)` / `Favorites (M)` segmented switcher (persisted in `localStorage`), Sort selector (`Account name (A–Z)` / `Z–A` / `Account ID` / `OU path`), `Expand all` / `Collapse all`, search input, OU quick-filter pills (`All OUs` + unique `ou_path` values), and a single unified card container (`.aws-portal-list`) with hairline dividers, expand/collapse chevron, favorite star toggle, AWS Account glyph, `${name} (${id})`, copyable Account ID, status indicator, role count, and indented tree of SCP badges + role rows (`Access keys` / `Management console`).
  - `Applications`: Cloudscape `<Cards>` launcher grid with `<ServiceIcon>` tiles for AWS Management Console, Organizations, Control Tower, IAM Identity Center, CloudTrail, and Security Hub.
  - `Shortcuts`: quick-launch cards to `Console Home`, `Organizations`, `Control Tower`, `IAM Identity Center`, `CloudTrail Event history`, and `Unified Settings`.
- `Get credentials` modal with OS-tabbed shell formats (`macOS and Linux`, `Windows command prompt`, `PowerShell`), `Option 3: Individual credential values` expandable section (`AwsCopyableValue`), `KeyValuePairs` header summary (`Principal ARN` & expiration), and token-styled code blocks.
- Subtle portal footer matching `ConsoleShell`.

### C. Unified Settings (`UnifiedSettingsPage.tsx`)
- `Header variant="h1"` with `<AwsInfoLink service="settings" view={activeTabId} />`.
- Tab 1 (`User settings`): Visual mode (`Light`/`Dark`/`Browser default`), Density (`Comfortable`/`Compact`), Favorites bar display/size, Default region, Keyboard shortcuts table.
- Tab 2 (`Account settings`): Account color with copyable formatted Account ID (`AwsCopyableValue`), Region visibility with `TextFilter` (`Filter regions`) and bulk `Show all` / `Reset visibility` actions.

---

## 4. Verification Checklist

- [x] Blueprint documented before edits
- [ ] `"AWS Arena"` branding applied in top bar & help content
- [ ] Unified Search scope tabs + `ArrowDown`/`ArrowUp`/`Enter` keyboard nav
- [ ] Favorites bar drag-and-drop reorder persisted
- [ ] Region Selector inline filter + Account Menu AWS quick links
- [ ] `#aws-arena-footer` wired via `footerSelector`
- [ ] Home category filter pills + Access Portal dark-mode tokens/tabs/OU filters/Expand-Collapse all
- [ ] Unified Settings region filter + `Show all` + `AwsCopyableValue` + `AwsInfoLink`
- [ ] `M22ChromeHomePortal.test.tsx` + all existing tests pass (`tsc --noEmit`, `npm test`, `npm run build`)
