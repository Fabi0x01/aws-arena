# AWS UI Specification Blueprint — Serverless, APIs & Edge (`lambda`, `apigateway`, `cloudfront`, `route53`, `appsync`, `cognito`)

> **Status:** Researched & Implementing  
> **Milestone:** M25  
> **AWS Console Target:** Visual Refresh (2025/2026)  
> **Frontend Paths:**
> - `apps/console-web/src/pages/LambdaPage.tsx` (`id: "lambda"`, Regional)
> - `apps/console-web/src/pages/APIGatewayPage.tsx` (`id: "apigateway"`, Regional)
> - `apps/console-web/src/pages/CloudFrontPage.tsx` (`id: "cloudfront"`, Global)
> - `apps/console-web/src/pages/Route53Page.tsx` (`id: "route53"`, Global) + `apps/console-web/src/components/Route53ResolverPanel.tsx` (Regional)
> - `apps/console-web/src/pages/AppSyncPage.tsx` (`id: "appsync"`, Regional)
> - `apps/console-web/src/pages/CognitoPage.tsx` (`id: "cognito"`, Regional)

---

## 1. Service Overview & Official References

- **Official AWS Console Documentation:**
  - AWS Lambda Console — Dashboard, Functions list, Layers, Event source mappings, Function detail (Code/Test/Monitor/Configuration)
  - Amazon API Gateway Console — REST APIs (v1), HTTP APIs (v2), API keys & Usage plans
  - Amazon CloudFront Console — Distributions, Origin access controls (OAC), Invalidations
  - Amazon Route 53 Console — Hosted zones, DNS records, Health checks, Route 53 Resolver endpoints & rules
  - AWS AppSync Console — GraphQL APIs list, Detail SplitPanel
  - Amazon Cognito Console — User pools list, Users/Groups/App clients/Auth & JWT Tester
- **Cloudscape Reference Patterns:**
  - Full-page `Table` via `useAwsCollection`, `PropertyFilter`, `selectionType="multi"` (+ `single` on Lambda layers), `ButtonDropdown` (`Actions`), `SplitPanel`, `AwsConfirmDeleteModal`, `AwsCopyableValue`, `AwsInfoLink`.

---

## 2. `AppLayoutToolbar` `contentType` per View

| Service | View | `contentType` | Notes |
| --- | --- | --- | --- |
| `lambda` | `dashboard`, function detail | `default` | Counters / tabbed detail view |
| `lambda` | `functions`, `layers`, `event-sources` | `table` | Full-page Cloudscape tables |
| `apigateway` | `rest`, `http` | `table` | Multi-select table + SplitPanel |
| `apigateway` | `keys` | `default` | Two container tables (API keys & Usage plans) |
| `cloudfront` | `distributions`, `oac` | `table` | Multi-select tables + SplitPanel |
| `route53` | `hosted-zones`, `health-checks`, `resolver` | `table` | Multi-select tables + record filtering |
| `appsync` | `apis` | `table` | Multi-select table + Detail SplitPanel |
| `cognito` | `user-pools` | `table` | Multi-select table + 5-tab SplitPanel |

---

## 3. Verification Checklist

- [x] All 6 service pages inspected
- [ ] All tables upgraded to `useAwsCollection` (`PropertyFilter`, `stickyHeader: false`, sorting, `storageKey`)
- [ ] `AwsCopyableValue`, `AwsInfoLink`, `AwsConfirmDeleteModal`, `Actions` dropdowns wired
- [ ] `AppSyncPage` elevated with multi-select, `Actions`, and SplitPanel detail
- [ ] `Route53Page` records table adds type filter pills (`All`, `A`, `AAAA`, `CNAME`, `TXT`, `MX`, `NS`, `SOA`) & search filter
- [ ] Existing tests (`M3Services`, `M9ServerlessEdge`, `M13NetworkSecurity`, `M16EditorAndWizards`, `M20EmulatorServices`) pass
- [ ] New `M25ServerlessEdge.test.tsx` added and passing
