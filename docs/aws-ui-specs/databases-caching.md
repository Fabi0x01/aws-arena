# AWS UI Specification Blueprint — Databases & Caching (`dynamodb`, `rds`, `elasticache`, `redshift`)

> **Status:** Researched & Implementing  
> **Milestone:** M26  
> **AWS Console Target:** Visual Refresh (2025/2026)  
> **Frontend Paths:**
> - `apps/console-web/src/pages/DynamoDBPage.tsx` (`id: "dynamodb"`, Regional)
> - `apps/console-web/src/pages/RDSPage.tsx` (`id: "rds"`, Regional)
> - `apps/console-web/src/pages/ElastiCachePage.tsx` (`id: "elasticache"`, Regional)
> - `apps/console-web/src/pages/RedshiftPage.tsx` (`id: "redshift"`, Regional)

---

## 1. Service Overview & Official References

- **Official AWS Console Documentation:**
  - Amazon DynamoDB Console — Dashboard, Tables, Explore items (Scan vs Query), Backups
  - Amazon RDS Console — Databases, Snapshots, Parameter groups, DB subnet groups, VPC TCP Proxies
  - Amazon ElastiCache Console — Caches (Redis/Valkey), Replication groups, Snapshots, VPC TCP Proxies
  - Amazon Redshift Console — Provisioned clusters list, Detail SplitPanel
- **Cloudscape Reference Patterns:**
  - Full-page `Table` via `useAwsCollection`, `PropertyFilter`, `selectionType="multi"`, `ButtonDropdown` (`Actions`), `SplitPanel`, `AwsConfirmDeleteModal`, `AwsCopyableValue`, `AwsInfoLink`.

---

## 2. `AppLayoutToolbar` `contentType` per View

| Service | View | `contentType` | Notes |
| --- | --- | --- | --- |
| `dynamodb` | `dashboard`, `explore` | `default` | Counters / Scan vs Query tabs |
| `dynamodb` | `tables`, `backups` | `table` | Multi-select tables + SplitPanel |
| `rds` | `databases`, `snapshots`, `proxies` | `table` | Multi-select tables + SplitPanel |
| `rds` | `groups` | `default` | Parameter & DB subnet group container tables |
| `elasticache` | `caches`, `replication-groups`, `snapshots`, `proxies` | `table` | Multi-select tables + SplitPanel |
| `redshift` | `clusters` | `table` | Elevated with multi-select, Actions & 2-tab SplitPanel |

---

## 3. Verification Checklist

- [x] All 4 service pages inspected
- [ ] All tables upgraded to `useAwsCollection` (`PropertyFilter`, `stickyHeader: false`, sorting, `storageKey`)
- [ ] `AwsCopyableValue`, `AwsInfoLink`, `AwsConfirmDeleteModal`, `Actions` dropdowns wired
- [ ] `DynamoDBPage` Explore items offers authentic `Scan` vs `Query` tabs
- [ ] `RedshiftPage` elevated with multi-select, `Actions`, and 2-tab SplitPanel (`Properties`, `Configuration`)
- [ ] Existing tests (`M3Services`, `M10DataMessaging`, `M20EmulatorServices`) pass
- [ ] New `M26DatabasesCaching.test.tsx` added and passing
