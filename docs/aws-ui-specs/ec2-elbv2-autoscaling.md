# AWS UI Specification Blueprint — EC2, ELBv2 & Auto Scaling

> **Status:** Researched / In Progress  
> **Milestone:** M23a  
> **AWS Console Target:** Visual Refresh (2025/2026)  
> **Frontend Paths:**
> - `apps/console-web/src/pages/EC2Page.tsx`
> - `apps/console-web/src/pages/ec2/Ec2LaunchInstanceView.tsx`
> - `apps/console-web/src/pages/LoadBalancersPage.tsx`
> - `apps/console-web/src/pages/AutoScalingPage.tsx`
> **Scope:** Regional

---

## 1. Service Overview & Official References

- **Amazon EC2 Console:**
  - EC2 Dashboard: resource counters (`Instances (running)`, `Instances (total)`, `Volumes`, `Snapshots`, `Security groups`, `Key pairs`, `AMIs`, `Elastic IPs`) + `Launch instance` primary CTA.
  - EC2 Instances table: full-page table with `PropertyFilter` + tags, multi-select checkboxes, `Instance state` dropdown (bulk start/stop/reboot/terminate), grouped `Actions` dropdown (`Security`, `Instance settings`, `Image and templates`), 7-tab `SplitPanel` (`Details`, `Security`, `Networking`, `Storage`, `Status checks`, `Monitoring`, `Tags`).
  - EC2 Launch an instance (modern single-page layout): collapsible configuration cards on the left (`Name and tags`, `Application and OS Images (AMI)`, `Instance type`, `Key pair (login)`, `Network settings`, `Configure storage`, `Advanced details`) + sticky right-hand `Summary` panel with `Number of instances`, config summary, and `Launch instance` button.
- **ELBv2 (Load Balancers & Target Groups):**
  - Full-page tables with `PropertyFilter`, multi-select, sorting, `AwsCopyableValue` for DNS names & ARNs, grouped `Actions`, `AwsConfirmDeleteModal`, and SplitPanel with Listeners/Rules/Targets/Health checks/Attributes/Tags.
- **EC2 Auto Scaling (Groups & Launch Templates):**
  - Full-page tables with `PropertyFilter`, multi-select, sorting, `AwsCopyableValue` for template IDs, `Actions`, `AwsConfirmDeleteModal`, and SplitPanel with Details/Activity/Scaling policies/Instances.

---

## 2. Navigation, Chrome & `contentType`

| Service / View | Route | `AppLayoutToolbar` `contentType` |
| --- | --- | --- |
| EC2 Dashboard | `#ec2/dashboard` | `default` |
| EC2 Instances | `#ec2/instances` | `table` |
| EC2 Launch an instance | `#ec2/launch` | `form` |
| EC2 Volumes / Snapshots / Key pairs / AMIs | `#ec2/<view>` | `table` |
| ELBv2 Load Balancers / Target Groups | `#elbv2/<view>` | `table` |
| Auto Scaling Groups / Launch Templates | `#autoscaling/<view>` | `table` |

---

## 3. Table Specifications

### EC2 Instances (`ec2.instances`)
- `variant="full-page"`, `selectionType="multi"`, `stickyHeader`, `resizableColumns`, `trackBy="id"`
- `PropertyFilter`: `id`, `name`, `state`, `instance_type`, `availability_zone`, `vpc_id`, `subnet_id`, `private_ip`, `public_ip`, `key_name` + auto-extracted `Tag:<Key>`
- Columns: `Name`, `Instance ID` (copyable + link), `Instance state` (`StatusIndicator`), `Instance type`, `Status check`, `Availability Zone`, `Public IPv4 / Ingress`, `Private IPv4`, `VPC ID` (opt), `Subnet ID` (opt), `Key name` (opt)
- Actions: Refresh, `Connect` (single & running), `Instance state` (`multi`: Start/Stop/Reboot/Terminate), `Actions` (`single`: Security / Instance settings / Image and templates), `Launch instances` (primary `#ec7211`)

### EC2 Volumes / Snapshots / Key pairs / AMIs
- All upgraded to `useAwsCollection` (`variant="full-page"`, `selectionType="multi"`, `PropertyFilter`, sorting, `AwsCopyableValue`, `AwsInfoLink`, `AwsConfirmDeleteModal`).
- `Volumes` keeps `Modify volume`, `Attach volume`, `Detach`, `Create snapshot`, `Delete`, `Create volume`.

### ELBv2 Load Balancers (`elbv2.load-balancers`) & Target Groups (`elbv2.target-groups`)
- `selectionType="multi"`, `PropertyFilter`, sorting, `AwsCopyableValue` (DNS name, ARN), `AwsConfirmDeleteModal` for delete.

### Auto Scaling Groups (`autoscaling.groups`) & Launch Templates (`autoscaling.launch-templates`)
- `selectionType="multi"`, `PropertyFilter`, sorting, `AwsCopyableValue` (Template ID), `AwsConfirmDeleteModal` for delete.
