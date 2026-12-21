# AWS UI Specification Blueprint — VPC & Transit Gateway

> **Status:** Researched / In Progress  
> **Milestone:** M23b  
> **AWS Console Target:** Visual Refresh (2025/2026)  
> **Frontend Paths:**
> - `apps/console-web/src/pages/VPCPage.tsx`
> - `apps/console-web/src/pages/TransitGatewayPage.tsx`
> **Scope:** Regional

---

## 1. Service Overview & Official References

- **Amazon VPC Console:**
  - `VPC Dashboard`, `Your VPCs`, `Subnets`, `Route tables`, `Internet gateways`, `NAT gateways`, `Elastic IPs`, `Peering connections`, `Endpoints`, `Flow Logs`, `Network ACLs`, `Security groups`.
  - Every table uses full-page Cloudscape `Table` (`variant="full-page"`, `stickyHeader`, `resizableColumns`), `PropertyFilter` with auto-extracted `Tag:<Key>` filtering, `selectionType="multi"`, column sorting, `<AwsCopyableValue>` on IDs/CIDRs/IPs, `<AwsInfoLink>`, `Actions` `ButtonDropdown`, and `<AwsConfirmDeleteModal>` for bulk deletion.
  - `Create VPC` retains the AWS `"VPC and more"` live resource map preview and orchestration flow.
- **Amazon Transit Gateway Console:**
  - `Transit gateways`, `VPC attachments`, `Route tables` (with Routes/`blackhole` badge, Associations, Propagations in SplitPanel).
  - Upgraded to `useAwsCollection` (`selectionType="multi"`, `PropertyFilter`, sorting, `AwsCopyableValue`, `AwsInfoLink`, `Actions` `ButtonDropdown`, `AwsConfirmDeleteModal`).

---

## 2. `contentType` per View

| View | `contentType` |
| --- | --- |
| `#vpc/dashboard` | `default` |
| `#vpc/{vpcs,subnets,route-tables,igws,nats,eips,peerings,endpoints,nacls,flow-logs,security-groups}` | `table` |
| `#transitgateway/{gateways,attachments,route-tables}` | `table` |

---

## 3. Table Summary

- **VPC (`vpc.*`):** 11 tables on `useAwsCollection` with `storageKey`, `PropertyFilter`, `extractTags`, `selectionType="multi"`, sortable columns, `AwsCopyableValue`, `Actions`, and unified `AwsConfirmDeleteModal`.
- **Transit Gateway (`tgw.*`):** 3 tables on `useAwsCollection` with `storageKey`, `PropertyFilter`, `selectionType="multi"`, sortable columns, `AwsCopyableValue`, `Actions`, and `AwsConfirmDeleteModal`.
