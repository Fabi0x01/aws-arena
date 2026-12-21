# AWS UI Specification Blueprint — `<Service Name>` (`#<service-id>`)

> **Status:** Draft | Researched | Implemented | Verified  
> **Milestone:** MXX  
> **AWS Console Target:** Visual Refresh (2025/2026)  
> **Frontend Path:** `apps/console-web/src/pages/<ServicePage>.tsx` (or `pages/<service>/`)  
> **Catalog Entry:** `apps/console-web/src/serviceCatalog.ts` (`id: "<service-id>"`)  
> **Scope:** Regional | Global

---

## 1. Service Overview & Official References

- **Official AWS Console Documentation:**
  - `<link or doc section title>`
- **Cloudscape Design System Reference Patterns:**
  - `<pattern name (e.g., Full-page table, PropertyFilter, SplitPanel, Create wizard, Detail page)>`
- **Core User Workflows:**
  1. `<primary workflow>`
  2. `<secondary workflow>`

---

## 2. Navigation, Chrome & Deep Links

### SideNavigation Hierarchy
Exact order of sections, dividers, and links matching the live AWS Management Console:

| Order | Type (`link` / `section` / `divider`) | Label | Route (`#service/view`) | Regional / Global |
| --- | --- | --- | --- | --- |
| 1 | `link` | `<Dashboard / Overview>` | `#<service>/dashboard` | Regional |
| 2 | `section` | `<Section Title>` | — | — |
| 3 | `link` | `<Resource List>` | `#<service>/<view>` | Regional |

### Breadcrumbs & Deep-Link Routes
- List: `#<service>/<view>?region=<region>`
- Detail: `#<service>/<view>/<resourceId>?region=<region>`
- Create: `#<service>/create-<resource>?region=<region>`
- Edit: `#<service>/<view>/<resourceId>/edit?region=<region>`

### `AppLayoutToolbar` `contentType` per View

| View | `contentType` (`default` \| `table` \| `cards` \| `form` \| `wizard`) | Notes |
| --- | --- | --- |
| `<dashboard>` | `default` | Multi-widget summary cards |
| `<list view>` | `table` | Full-page Cloudscape `Table` |
| `<create view>` | `form` \| `wizard` | Dedicated creation flow |
| `<detail view>` | `default` | `Header` + `Summary` + `Tabs` |

---

## 3. Table Specification (repeat per list view)

### View: `<Resource Name>` (`#<service>/<view>`)
- **Table Props:**
  - `variant`: `"full-page"`
  - `selectionType`: `"multi"` \| `"single"`
  - `stickyHeader`: `true`
  - `resizableColumns`: `true`
  - `trackBy`: `"<field>"`
  - `storageKey`: `"<service>.<view>"`
  - `defaultSortingColumnId`: `"<col-id>"` (`asc` \| `desc`)
- **Header:**
  - Title: `<Resource Name>` (no inline `<ServiceIcon>` inside `h1` table headers)
  - Counter: `(<selected>/<filtered>)` or `(<filtered>)`
  - Info link: `<AwsInfoLink service="<service>" view="<view>" />`
  - Description: `<short description if shown by AWS>`

### Filtering (`PropertyFilter` or justified `TextFilter`)
- **Mode:** `PropertyFilter` \| `TextFilter` *(if `TextFilter`, explain why AWS uses it here, e.g., S3 object prefix)*
- **Placeholder:** `"Find <resources> by property or tag"`
- **Tags auto-extraction:** Yes (`extractTags`) \| No

| Property Key | Label | Group Values Label | Operators | Value Source / Notes |
| --- | --- | --- | --- | --- |
| `<state>` | `State` | `State values` | `=`, `!=` | `item.state` |
| `<id>` | `<Resource> ID` | `<Resource> ID values` | `=`, `!=`, `:`, `!:` | `item.id` |
| `tag:<Key>` | `Tag: <Key>` | `<Key> values` | `=`, `!=`, `:`, `!:` | Auto-generated from `item.tags` |

### Columns (exact AWS order)

| # | Column ID | Header | Default Visible | Always Visible | Sortable (`sortValue` / `sortingField`) | Width | Formatting (`Link`, `AwsCopyableValue`, `StatusIndicator`, mono, date) |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 1 | `name` | `Name` | Yes | Yes | Yes | `180px` | `<Link>` to detail + fallback `—` |
| 2 | `id` | `<Resource> ID` | Yes | No | Yes | `200px` | `<AwsCopyableValue>` |
| 3 | `state` | `State` | Yes | No | Yes | `140px` | `<StatusIndicator>` |

### Header Actions & `Actions` `ButtonDropdown`

| Order | Control | Label / Group | Rule (`always` \| `single` \| `multi` \| custom) | Behavior |
| --- | --- | --- | --- | --- |
| 1 | Icon button | Refresh | `always` | Refetches query |
| 2 | Button | `<Primary contextual action>` | `single` | Opens drawer / detail / connect |
| 3 | `ButtonDropdown` | `Actions` | `single` / `multi` | Grouped items below |
| 4 | Primary CTA (`#ec7211`) | `Create <resource>` | `always` | Navigates to create route |

#### `Actions` Dropdown Groups
- **Group `<Group Name>`:**
  - `<Action>` — enabled when: `<0 / 1 / N rule>`

---

## 4. Resource Inspection & Detail Views

- **SplitPanel (inline inspection from table):**
  - Default position preference: `bottom` \| `side`
  - Header: `<resource name or ID>`
  - Tabs (exact AWS order):
    1. `Details` (`KeyValuePairs`)
    2. `<Tab 2>`
    3. `Tags` (`AwsTagsTable`)
- **Dedicated Detail Page (`#<service>/<view>/<resourceId>`):**
  - Summary container (`KeyValuePairs` columns=3)
  - Tabs (exact AWS order):
    1. `<Tab 1>`
    2. `<Tab 2>`
    3. `Tags`

---

## 5. Create, Edit & Delete Flows

- **Create `<Resource>`:**
  - Pattern: Full-page `Form` \| Multi-step `Wizard` \| `Modal` *(justify if Modal)*
  - Sections / Steps:
    1. `<Section / Step 1>`
    2. `<Section / Step 2>` (`ExpandableSection` if collapsible)
    3. `Tags` (`AwsTagsEditor`)
  - Sticky right Summary panel (if applicable, e.g., EC2 Launch Instance): Yes \| No
- **Edit `<Resource>`:**
  - Inline section edit / dedicated edit route / modal
- **Delete `<Resource>` (`AwsConfirmDeleteModal`):**
  - Supports multi-delete: Yes \| No
  - Confirm word: `"delete"` \| `"permanently delete"` \| `<resource name>`
  - Warning copy / cascading impact: `<notes>`

---

## 6. BFF / Backend Data Gaps & Fallbacks

| Field / Capability | Available Today? | BFF Endpoint / AWS API | Gap / Mitigation |
| --- | --- | --- | --- |
| `tags` | Yes \| No | `<endpoint or action>` | `<fallback or follow-up>` |
| `created_at` | Yes \| No | `<endpoint or action>` | `<fallback or follow-up>` |
| `<metrics / status checks>` | Yes \| No | `<endpoint or action>` | `<fallback or follow-up>` |

---

## 7. Verification Checklist

- [ ] SideNavigation matches AWS order and labels
- [ ] `AppLayoutToolbar` `contentType` set properly per view
- [ ] Table uses `useAwsCollection` (`variant="full-page"`, `stickyHeader`, `resizableColumns`, sorting, `storageKey`)
- [ ] `PropertyFilter` properties & dynamic `Tag:<Key>` work with `=`, `!=`, `:`, `!:`
- [ ] Selection mode & `Actions` dropdown rules match 0/1/N behavior
- [ ] `AwsCopyableValue`, `AwsInfoLink`, `AwsTagsEditor`/`AwsTagsTable`, `AwsConfirmDeleteModal`, and `AwsEmptyState` used consistently
- [ ] Light mode, Dark mode, and Compact density checked visually
- [ ] Unit/integration tests added and passing (`npm test`, `tsc --noEmit`, `npm run build`)
