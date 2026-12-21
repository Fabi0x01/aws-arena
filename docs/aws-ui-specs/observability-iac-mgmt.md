# M28 — Observability, Auditing, IaC & Management UI Specs

## Scope (10 Services)
### M28a (Core Observability, Auditing, IaC & Ops)
1. **CloudWatch (`CloudWatchPage.tsx`)**: Log groups, Metrics, Alarms, Dashboards, Logs Insights.
2. **CloudTrail (`CloudTrailPage.tsx`)**: Event history, Trails.
3. **X-Ray (`XRayPage.tsx`)**: Service map, Traces, Groups.
4. **CloudFormation (`CloudFormationPage.tsx`)**: Stacks (+ SplitPanel Info/Outputs/Events/Resources/Template/Change sets).
5. **Systems Manager (`SSMPage.tsx`)**: Session Manager, Parameter Store, Run Command.

### M28b (Compliance, Storage Protection, Resource Mgmt)
6. **AWS Config (`ConfigPage.tsx`)**: Dashboard, Config Rules, Settings.
7. **AWS Backup (`BackupPage.tsx`)**: Vaults, Plans, Jobs.
8. **Amazon EFS (`EFSPage.tsx`)**: File systems (+ SplitPanel Network/Access points).
9. **Resource Groups & Tag Editor (`ResourceGroupsPage.tsx`)**: Resource Groups, Tag Editor (elevated with selection + SplitPanel + bulk delete).
10. **AWS AppConfig (`AppConfigPage.tsx`)**: Applications (elevated with selection + SplitPanel + bulk delete).

## AWS Visual Refresh Fidelity Checklist
- Replace legacy `useResourceCollection` with `useAwsCollection` (`filterMode: "property"`, `selectionType: "multi"`, sortable columns, `stickyHeader: false`, persistent `storageKey`).
- Use `useLayoutContentType("table")` on primary collection views.
- Use `AwsCopyableValue` for ARNs, IDs, trace IDs, file system IDs, stack IDs, command IDs.
- Use `AwsInfoLink` on page `Header` components.
- Use `Actions` `ButtonDropdown` + `AwsConfirmDeleteModal` for destructive/bulk operations (keeping existing inline action buttons where tests click them directly if needed, or clean `Actions` dropdowns).
- Preserve every existing test contract:
  - `M12Observability.test.tsx`: `CloudWatchPage` (`"high-lat"`, `"Set ALARM"`, `"Run query"`, `"ERROR db timeout"`, `"SECOND"` aligned row cells), `CloudTrailPage` (`"s3:DeleteBucket"`, `"AccessDenied"`, `"Copy JSON"`, `"org-trail"`, `"Logging"`, `"ReadOnly"`, `"Include management events"`), `ConfigPage` (`"Recording"`, `"cfg-bkt"`, `"s3-public-read"`, `"NON_COMPLIANT"`), `XRayPage` (`"frontend"`, `"orders-api"`, `"1-abc-def"`, `/Segments/`, `"faults"`).
  - `M14AnalyticsDevOpsIaC.test.tsx`, `M16DeepLinking.test.tsx`, `M16VisualWidgets.test.tsx`, `M16FinalRemediation.test.tsx`, `M19ConsoleEventsAndActivity.test.tsx` (`CloudFormationPage` 2000ms polling only on `*_IN_PROGRESS`).
  - `M3Services.test.tsx`, `M8IdentitySecurity.test.tsx`, `M20NativeServices.test.tsx`, `M20EmulatorServices.test.tsx`.
