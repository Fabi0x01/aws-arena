# AWS UI Specification Blueprint — Containers & Batch Compute (`ecr`, `ecs`, `eks`, `batch`)

> **Status:** Researched & Implementing  
> **Milestone:** M27  
> **AWS Console Target:** Visual Refresh (2025/2026)  
> **Frontend Paths:**
> - `apps/console-web/src/pages/ECRPage.tsx` (`id: "ecr"`, Regional)
> - `apps/console-web/src/pages/ECSPage.tsx` (`id: "ecs"`, Regional)
> - `apps/console-web/src/pages/EKSPage.tsx` (`id: "eks"`, Regional)
> - `apps/console-web/src/pages/BatchPage.tsx` (`id: "batch"`, Regional)

---

## 1. Service Overview & Official References

- **Official AWS Console Documentation:**
  - Amazon ECR Console — Repositories list, 2-tab View push commands modal (macOS/Linux & Windows PowerShell), Image scan findings SplitPanel
  - Amazon ECS Console — Clusters, Services/Tasks/Tags, Task definitions
  - Amazon EKS Console — Clusters, Overview/Compute/Add-ons/Access/Resources/Tags
  - AWS Batch Console — Compute environments, Job queues, Job definitions, Jobs
- **Cloudscape Reference Patterns:**
  - Full-page `Table` via `useAwsCollection`, `PropertyFilter`, `selectionType="multi"`, `ButtonDropdown` (`Actions`), `SplitPanel`, `AwsConfirmDeleteModal`, `AwsCopyableValue`, `AwsInfoLink`.

---

## 2. Verification Checklist

- [x] All 4 service pages inspected
- [ ] All tables upgraded to `useAwsCollection` (`PropertyFilter`, `stickyHeader: false`, sorting, `storageKey`)
- [ ] `ECRPage` `View push commands` modal upgraded to 2-tab macOS/Linux & Windows (PowerShell) layout
- [ ] `BatchPage` elevated with multi-select, `PropertyFilter`, `Actions`, and SplitPanel detail
- [ ] Existing tests (`M4Containers`, `M11Containers`, `M19ConsoleEventsAndActivity`, `M20EmulatorServices`) pass
- [ ] New `M27ContainersBatch.test.tsx` added and passing
