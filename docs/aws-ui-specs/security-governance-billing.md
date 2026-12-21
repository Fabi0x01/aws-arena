# M29 — Security, Governance, Multi-Account & Billing UI Specs

## Scope (8 Services)
1. **Security Hub (`SecurityHubPage.tsx`)**: Elevated — Findings (multi-select + PropertyFilter + SplitPanel ASFF detail + bulk workflow Actions + inline `"Suppress"` button preserved), Standards (`POST /standards/controls/<encodedArn>`), Insights.
2. **GuardDuty (`GuardDutyPage.tsx`)**: Findings (multi-select + PropertyFilter + bulk Archive/Unarchive + SplitPanel with JSON), Detectors.
3. **WAF & Shield / WAFv2 (`WAFv2Page.tsx`)**: Web ACLs, IP sets (Global vs Regional scope clarity, AwsCopyableValue for ARNs/IDs, bulk delete modal).
4. **AWS Certificate Manager (`ACMPage.tsx`)**: Certificates (PropertyFilter by Domain/Status/Type, AwsCopyableValue for ARN and DNS CNAME validation Name/Value, bulk delete modal).
5. **AWS Organizations (`OrganizationsPage.tsx`)**: Accounts & OUs, Policies (PropertyFilter, AwsCopyableValue for Account ID / ARN / Policy ID).
6. **AWS Control Tower (`ControlTowerPage.tsx`)**: Elevated — Controls & Findings tables with PropertyFilter, SplitPanel detail, AwsInfoLink.
7. **AWS Resource Access Manager (`RAMPage.tsx`)**: Elevated — Shared by me / Shared with me (multi-select, PropertyFilter, SplitPanel detail, AwsCopyableValue for Share ARN, bulk delete modal).
8. **AWS Billing & Cost Management (`BillingPage.tsx`)**: Elevated — Cost Explorer, Budgets, Free Tier (useAwsCollection, SplitPanel detail, AwsInfoLink).

## Critical Test Contracts
- `M20NativeServices.test.tsx`:
  - `SecurityHubPage`: keep inline `"Suppress"` button on finding rows, keep `POST /standards/controls/<encodedArn>` in `#securityhub/standards`.
  - `RAMPage`: renders `"shared-tgw"`.
  - `BillingPage`: preserves `"Amazon EC2"` and at least 2 occurrences of `"$42.50"` on `#billing/cost-explorer`, and `"LabCap"` on `#billing/budgets`.
- `M12Observability.test.tsx`: `GuardDutyPage` keeps `"High (8)"`, clicking finding opens SplitPanel with `"Archive"` button.
- `M13NetworkSecurity.test.tsx`: `ACMPage` & `WAFv2Page`.
- `M6VisualPolish.test.tsx`, `M8IdentitySecurity.test.tsx`, `MultiAccount.test.tsx`: `OrganizationsPage` & `ControlTowerPage`.
