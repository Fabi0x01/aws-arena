# AWS UI Specification Blueprint — Storage & Identity/Security Core (`s3`, `iam`, `sso`, `kms`, `secretsmanager`)

> **Status:** Researched & Implementing  
> **Milestone:** M24  
> **AWS Console Target:** Visual Refresh (2025/2026)  
> **Frontend Paths:**
> - `apps/console-web/src/pages/S3Page.tsx` (`id: "s3"`, Global)
> - `apps/console-web/src/pages/IAMPage.tsx` (`id: "iam"`, Global)
> - `apps/console-web/src/pages/IAMIdentityCenterPage.tsx` (`id: "sso"`, Regional)
> - `apps/console-web/src/pages/KMSPage.tsx` (`id: "kms"`, Regional)
> - `apps/console-web/src/pages/SecretsManagerPage.tsx` (`id: "secretsmanager"`, Regional)

---

## 1. Service Overview & Official References

- **Official AWS Console Documentation:**
  - Amazon S3 Console — General purpose buckets, Create bucket, Objects browser, Properties/Permissions/Management tabs
  - AWS IAM Console — Dashboard, Users, User groups, Roles, Policies (AWS managed vs Customer managed), Instance profiles, Identity providers (OIDC), STS Decoder, Policy Simulator
  - AWS IAM Identity Center Console — AWS accounts & assignments, Users, Groups, Permission sets, Access portal
  - AWS Key Management Service (KMS) Console — Customer managed keys, Key actions, Create key, 5-tab detail (Key policy, Aliases, Key rotation, Cryptographic test, Grants & Tags)
  - AWS Secrets Manager Console — Secrets list, Store a new secret, Retrieve secret value, Versions, Resource policy, Tags
- **Cloudscape Design System Reference Patterns:**
  - Full-page `Table` via `useAwsCollection`, `PropertyFilter` (+ auto-extracted `Tag:<Key>`), justified `TextFilter` for S3 bucket names and object prefixes, `SplitPanel`, `ButtonDropdown` (`Actions` / `Key actions`), `Form` (dedicated S3 Create bucket flow), `AwsConfirmDeleteModal`, `AwsCopyableValue`, `AwsInfoLink`, `AwsTagsEditor`.

---

## 2. `AppLayoutToolbar` `contentType` per View

| Service | View | `contentType` | Notes |
| --- | --- | --- | --- |
| `s3` | Buckets list | `table` | Full-page bucket table |
| `s3` | Create bucket | `form` | Dedicated full-page creation flow |
| `s3` | Bucket detail | `default` | Header + Objects/Properties/Permissions/Management tabs |
| `iam` | `dashboard`, `simulator`, `sts` | `default` | Summary cards / interactive tools |
| `iam` | `users`, `groups`, `roles`, `policies`, `instance-profiles`, `oidc` | `table` | Full-page Cloudscape tables |
| `sso` | `overview`, `accounts`, `users`, `groups`, `permission-sets` | `table` | Full-page tables with instance banner |
| `kms` | `keys` | `table` | Single-select radio table + 5-tab SplitPanel |
| `secretsmanager` | `secrets` | `table` | Multi-select table + 4-tab SplitPanel |

---

## 3. Table & Action Specifications

### 3.1 Amazon S3 (`#s3/buckets`)
- **Buckets list (`selectionType="single"`, `filterMode="text"`, placeholder `"Find buckets by name"`):**
  - Justified `TextFilter`: real AWS S3 buckets list filters by bucket name substring rather than multi-property tokens.
  - `initialPageSize: 10`, `stickyHeader: false`, `resizableColumns: true`, `storageKey: "s3.buckets"`.
  - Columns: `Name` (`ResourceLabel` + link to bucket), `AWS Region`, `Access` (`Bucket and objects not public`), `Creation date` (sortable, fallback `—`).
  - Header actions: Refresh, `Copy ARN` (`single`), `Empty` (`single` -> `AwsConfirmDeleteModal` with `confirmWord="permanently delete"`), `Delete` (`single` -> `AwsConfirmDeleteModal` with `confirmWord={selectedBucket}`), primary `Create bucket` (opens dedicated full-page form).
- **Create bucket dedicated form (`form`):**
  - Containers: `General configuration` (bucket name DNS hint + AWS Region select), `Block Public Access settings for this bucket` (master `"Block all public access"` + 4 checkboxes, all defaulted on), `Bucket Versioning` (`Disable`/`Enable`), `Tags - optional` (`AwsTagsEditor`), `Default encryption` (`SSE-S3`/`SSE-KMS`).
- **Bucket detail (`default`):**
  - Header with `<AwsInfoLink service="s3" />`, `Bucket overview` with `<AwsCopyableValue value="arn:aws:s3:::<bucket>" />`.
  - Objects table (`selectionType="multi"`, `filterMode="text"`, placeholder `"Find objects by prefix"`, `storageKey: "s3.objects"`):
    - Justified `TextFilter`: real AWS S3 objects table filters by object prefix.
    - Columns: `Name`, `Type`, `Last modified`, `Size`, `Storage class`.
    - Header actions: Refresh, `Copy S3 URI` (`single`), `Download` (`single` non-folder), `Actions` dropdown (`Share with a presigned URL`, `Copy S3 URI`, `Copy ARN`, `Delete`), `Delete` (`multi` non-folder -> `AwsConfirmDeleteModal` with `confirmWord="permanently delete"`), `Create folder`, primary `Upload`.
    - SplitPanel (single non-folder selected): Properties includes copyable `S3 URI` and `Object ARN`.

### 3.2 AWS IAM (`#iam/<view>`)
- **Dashboard:** Header `<AwsInfoLink service="iam" />`, AWS Account ID card with `<AwsCopyableValue>`, 5-column resource counters, Access reports & builder links.
- **5 Main Tables (`users`, `groups`, `roles`, `policies`, `instance-profiles`):**
  - `selectionType="multi"`, `filterMode="property"`, `initialPageSize: 10`, `stickyHeader: false`, `storageKey: "iam.<view>"`.
  - Preserved placeholders: `"Find users"`, `"Find user groups"`, `"Find roles"`, `"Find policies"`, `"Find instance profiles"`.
  - Preserved `<ResourceLabel>` icons inside name column links.
  - Policies table adds `Type` column (`AWS managed` if `::aws:policy/` else `Customer managed`) + `type` filteringProperty.
  - ARNs rendered via `<AwsCopyableValue>`.
  - Bulk `Delete` via `<AwsConfirmDeleteModal>` (`confirmWord`: single resource name or `"delete"` for multiple).
  - Single selection (`selectedItems.length === 1`) opens existing SplitPanel (with copyable ARN).
- **OIDC Providers (`#iam/oidc`):**
  - Upgraded to `useAwsCollection` (`filterMode="property"`, `selectionType="multi"`, `AwsCopyableValue` for ARN, `AwsInfoLink`, `AwsConfirmDeleteModal` for delete).

### 3.3 IAM Identity Center (`#sso/<view>`)
- Instance summary banner displays `Instance ARN` and `Identity Store ID` via `<AwsCopyableValue>`.
- All 4 tables (`accounts`, `users`, `groups`, `permission-sets`) use `useAwsCollection` (`filterMode="property"`, `selectionType="multi"`, `stickyHeader: false`, sorting, `AwsCopyableValue`, `AwsInfoLink`, `AwsEmptyState`).
- `accounts`: preserves inline `"Sign in via SSO Role"` button per row; adds `Actions` dropdown (`Sign in via SSO Role`, `Remove assignment` via `AwsConfirmDeleteModal`); single selection opens SplitPanel with `AwsCopyableValue` details + sign-in button.
- `users`, `groups`, `permission-sets`: `Actions` dropdown with `Delete` via `AwsConfirmDeleteModal`, SplitPanel details on single selection.

### 3.4 AWS KMS (`#kms/keys`)
- `selectionType="single"` (radio button — matches real AWS KMS Console and existing test contract).
- `filterMode="property"`, placeholder `"Filter keys"`, properties: `Key ID`, `Alias`, `ARN`, `storageKey: "kms.keys"`, `stickyHeader: false`.
- Preserves `<ResourceLabel type="key">` in Key ID cell; ARN cell uses `<AwsCopyableValue>`.
- Header actions: Refresh, **`Key actions`** `ButtonDropdown` (`Enable`, `Disable`, `Schedule key deletion`, `Cancel key deletion`), primary `Create key`.
- `Schedule key deletion` uses `<AwsConfirmDeleteModal>` (`confirmWord="confirm"`) with waiting period selector (`7`–`30` days, default `7`).
- 5-tab SplitPanel preserved (`Key policy` adds copyable Key ID & Key ARN, `Aliases`, `Key rotation`, `Cryptographic test`, `Grants & Tags`).
- `Create KMS key` modal enhanced with Key type (`Symmetric`/`Asymmetric`), Usage (`ENCRYPT_DECRYPT`), optional Alias, and Description.

### 3.5 AWS Secrets Manager (`#secretsmanager/secrets`)
- `selectionType="multi"`, `filterMode="property"`, placeholder `"Filter secrets"`, properties: `Secret name`, `Description`, `ARN`, `storageKey: "secretsmanager.secrets"`, `stickyHeader: false`.
- Sortable columns (`Secret name`, `Description`, `ARN`), `<AwsCopyableValue>` for ARN.
- Header actions: Refresh, `Actions` `ButtonDropdown` (`Delete secret(s)` opening `<AwsConfirmDeleteModal>` with optional `Force delete without recovery` checkbox and bulk delete support), primary `Store a new secret`.
- SplitPanel (single selected): dark-mode-safe secret preview using CSS design token vars, copyable Secret ARN, copy button for revealed value.

---

## 4. Verification Checklist

- [x] `S3Page`, `IAMPage`, `IAMIdentityCenterPage`, `KMSPage`, `SecretsManagerPage` inspected
- [ ] All 5 pages upgraded with `useAwsCollection`, `useLayoutContentType`, `AwsCopyableValue`, `AwsInfoLink`, `AwsConfirmDeleteModal`, `AwsEmptyState`
- [ ] Existing test suites (`M6VisualPolish`, `M7CoreParity`, `M8IdentitySecurity`, `M20NativeServices`) pass
- [ ] New `M24StorageIdentity.test.tsx` added and passing
- [ ] `npx tsc --noEmit`, `npm test`, and `npm run build` succeed cleanly
