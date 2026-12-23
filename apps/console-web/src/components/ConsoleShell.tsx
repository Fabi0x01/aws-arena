import { useState, type ReactNode } from "react";
import AppLayoutToolbar from "@cloudscape-design/components/app-layout-toolbar";
import BreadcrumbGroup, { type BreadcrumbGroupProps } from "@cloudscape-design/components/breadcrumb-group";
import Flashbar from "@cloudscape-design/components/flashbar";
import HelpPanel from "@cloudscape-design/components/help-panel";
import Link from "@cloudscape-design/components/link";
import SideNavigation from "@cloudscape-design/components/side-navigation";
import SpaceBetween from "@cloudscape-design/components/space-between";
import SplitPanel from "@cloudscape-design/components/split-panel";
import type { CapabilityManifest } from "../capabilities";
import type { SessionInfo } from "../api";
import { useConsole } from "../context/ConsoleContext";
import { getHelpContent } from "../helpContent";
import { ServiceIcon } from "../icons/ServiceIcons";
import { findService } from "../serviceCatalog";
import { AwsTopHeader } from "./AwsTopHeader";
import { CloudShellDrawer } from "./CloudShellDrawer";
import { SwitchRoleModal } from "./SwitchRoleModal";

interface ConsoleShellProps {
  session: SessionInfo;
  manifest: CapabilityManifest;
  onRoleChanged: (principalARN: string) => void;
  shellTarget: { path: string; title: string } | null;
  onOpenShell: (target: { path: string; title: string } | null) => void;
  children: ReactNode;
}

const VIEW_LABELS: Record<string, string> = {
  vpcs: "Your VPCs",
  igws: "Internet gateways",
  nats: "NAT gateways",
  eips: "Elastic IPs",
  nacls: "Network ACLs",
  "route-tables": "Route tables",
  "security-groups": "Security groups",
  "load-balancers": "Load Balancers",
  "target-groups": "Target Groups",
  "instance-profiles": "Instance profiles",
  "event-sources": "Event source mappings",
  "log-groups": "Log groups",
  "session-manager": "Session Manager",
  "parameter-store": "Parameter Store",
  "landing-zone": "Landing zone",
  "user-pools": "User pools",
  rest: "REST APIs (v1)",
  http: "HTTP APIs (v2)",
  "web-acls": "Web ACLs",
  "ip-sets": "IP sets",
  "hosted-zones": "Hosted zones",
  "health-checks": "Health checks",
  "launch-templates": "Launch templates",
  "saved-queries": "Saved queries",
  "file-systems": "File systems",
  vaults: "Backup vaults",
  plans: "Backup plans",
  jobs: "Jobs",
  projects: "Build projects",
  builds: "Build history",
  pipelines: "Pipelines",
  stacks: "Stacks",
  domains: "Domains",
  databases: "Databases",
  tables: "Tables",
  crawlers: "Crawlers",
  editor: "Query editor",
  workgroups: "Workgroups",
  history: "Recent queries",
  repositories: "Repositories",
  "reachability-analyzer": "Reachability Analyzer",
  pipes: "Pipes",
  resolver: "Resolver",
  "cost-explorer": "Cost Explorer",
  budgets: "Budgets",
  "free-tier": "Free Tier",
  "tag-editor": "Tag Editor",
  "shared-by-me": "Shared by me",
  "shared-with-me": "Shared with me",
  "permission-sets": "Permission sets",
  "compute-environments": "Compute environments",
  "configuration-sets": "Configuration sets",
  inbox: "Mock inbox",
  vpn: "Site-to-Site VPN",
  namespaces: "Namespaces",
  analyzers: "Analyzers",
  validator: "Policy validator",
  firewalls: "Firewalls",
  cas: "Certificate authorities",
  "replication-instances": "Replication instances",
  endpoints: "Endpoints",
  tasks: "Tasks",
  "table-buckets": "Table buckets",
  "vector-buckets": "Vector buckets",
  "policy-stores": "Policy stores",
  "inference-profiles": "Inference profiles",
  "lf-tags": "LF-Tags",
  "subnet-groups": "Subnet groups",
  acls: "ACLs & users",
  cur: "Data Exports (CUR)",
  pricing: "Pricing explorer",
  "query-editor": "Query editor",
  "replication-groups": "Replication groups",
  policies: "Firewall policies",
  "rule-groups": "Network Firewall rule groups",
  targets: "Scalable targets",
  schedules: "Scheduled actions",
  activities: "Scaling activities",
  workflows: "Workflow types",
  executions: "Executions",
  applications: "Applications",
  contact: "Account settings",
  regions: "AWS Regions",
  filters: "Filter rules",
  timeline: "Resource timeline",
};

const SERVICE_VIEW_LABELS: Record<string, string> = {
  "dms/tasks": "Replication tasks",
  "datasync/tasks": "Transfer tasks",
};

function humanizeView(service: string, view: string): string {
  const scoped = SERVICE_VIEW_LABELS[`${service}/${view}`];
  if (scoped) return scoped;
  if (VIEW_LABELS[view]) return VIEW_LABELS[view];
  return view
    .split("-")
    .map((part) => (part ? part[0].toUpperCase() + part.slice(1) : ""))
    .join(" ");
}

export function ConsoleShell({
  session,
  manifest,
  onRoleChanged,
  shellTarget,
  onOpenShell,
  children,
}: ConsoleShellProps) {
  const {
    route,
    navigate,
    activeRegion,
    flashItems,
    contentType,
    splitPanel,
    splitPanelOpen,
    splitPanelPosition,
    setSplitPanelOpen,
    setSplitPanelPosition,
    toolsOpen,
    setToolsOpen,
    helpTopic,
    openHelp,
  } = useConsole();

  const isCloudShellTarget = Boolean(
    shellTarget &&
      (shellTarget.path === "/ws/terminal/cloudshell" ||
        shellTarget.path.startsWith("/ws/terminal/cloudshell?")),
  );
  const drawerTargetPath = (() => {
    if (!shellTarget) return "";
    if (!isCloudShellTarget) return shellTarget.path;
    const qIdx = shellTarget.path.indexOf("?");
    const basePath = qIdx === -1 ? shellTarget.path : shellTarget.path.slice(0, qIdx);
    const params = new URLSearchParams(qIdx === -1 ? "" : shellTarget.path.slice(qIdx + 1));
    if (activeRegion) {
      params.set("region", activeRegion);
    }
    const qs = params.toString();
    return qs ? `${basePath}?${qs}` : basePath;
  })();
  const drawerKey = shellTarget
    ? isCloudShellTarget
      ? `${drawerTargetPath}|${session.principal_arn}`
      : drawerTargetPath
    : "closed";

  const [switchOpen, setSwitchOpen] = useState(false);
  const [navOpen, setNavOpen] = useState(true);

  const currentService = route.service !== "home" ? findService(route.service) : undefined;
  const activeHelp = getHelpContent(helpTopic?.service ?? route.service, helpTopic?.view ?? route.view);
  const mgmtID = session.management_account_id || session.account_id;
  const memberAccounts = (session.accounts || []).filter((a) => a.id !== mgmtID);

  const breadcrumbs: BreadcrumbGroupProps.Item[] = [
    { text: "Console Home", href: "#home" },
  ];
  if (currentService) {
    breadcrumbs.push({
      text: currentService.shortName,
      href: `#${currentService.id}/${currentService.defaultView}`,
    });
    if (route.view) {
      breadcrumbs.push({
        text: humanizeView(route.service, route.view),
        href: `#${currentService.id}/${route.view}`,
      });
    }
    if (route.resourceId) {
      breadcrumbs.push({
        text: route.resourceId,
        href: `#${currentService.id}/${route.view}/${encodeURIComponent(route.resourceId)}`,
      });
    }
  }

  return (
    <>
      <AwsTopHeader
        session={session}
        manifest={manifest}
        onRoleChanged={onRoleChanged}
        onOpenSwitchRole={() => setSwitchOpen(true)}
        onOpenCloudShell={() =>
          onOpenShell({
            path: `/ws/terminal/cloudshell?region=${encodeURIComponent(activeRegion)}`,
            title: "CloudShell",
          })
        }
      />
      <AppLayoutToolbar
        headerSelector="#aws-arena-top-chrome"
        footerSelector="#aws-arena-footer"
        contentType={contentType}
        navigationHide={!currentService}
        navigationOpen={Boolean(currentService) && navOpen}
        onNavigationChange={({ detail }) => setNavOpen(detail.open)}
        navigation={
          currentService ? (
            <div className="aws-sidenav-wrap">
              <div className="aws-sidenav-service-banner">
                <ServiceIcon id={currentService.id} size="sm" />
                <div>
                  <div className="aws-sidenav-service-title">{currentService.name}</div>
                  <div className="aws-sidenav-service-cat">{currentService.category}</div>
                </div>
              </div>
              <SideNavigation
                activeHref={`#${currentService.id}/${route.view}`}
                onFollow={(e) => {
                  e.preventDefault();
                  navigate(e.detail.href.replace(/^#/, ""));
                }}
                items={currentService.sidebar}
              />
            </div>
          ) : undefined
        }
        breadcrumbs={
          currentService ? (
            <BreadcrumbGroup
              items={breadcrumbs}
              onFollow={(e) => {
                e.preventDefault();
                navigate(e.detail.href.replace(/^#/, ""));
              }}
            />
          ) : undefined
        }
        notifications={flashItems.length > 0 ? <Flashbar items={flashItems} stackItems /> : undefined}
        content={children}
        splitPanelOpen={Boolean(splitPanel) && splitPanelOpen}
        onSplitPanelToggle={({ detail }) => setSplitPanelOpen(detail.open)}
        splitPanelPreferences={{ position: splitPanelPosition }}
        onSplitPanelPreferencesChange={({ detail }) => setSplitPanelPosition(detail.position)}
        splitPanel={
          splitPanel ? (
            <SplitPanel
              header={splitPanel.header}
              closeBehavior="hide"
              i18nStrings={{
                preferencesTitle: "Split panel preferences",
                preferencesPositionLabel: "Split panel position",
                preferencesPositionDescription:
                  "Choose the default split panel position for the service.",
                preferencesPositionSide: "Side",
                preferencesPositionBottom: "Bottom",
                preferencesConfirm: "Confirm",
                preferencesCancel: "Cancel",
                closeButtonAriaLabel: "Close panel",
                openButtonAriaLabel: "Open panel",
                resizeHandleAriaLabel: "Resize split panel",
              }}
            >
              {splitPanel.content}
            </SplitPanel>
          ) : undefined
        }
        toolsOpen={toolsOpen}
        onToolsChange={({ detail }) => setToolsOpen(detail.open)}
        tools={
          <HelpPanel
            header={<h2>{activeHelp.title}</h2>}
            footer={
              activeHelp.links.length > 0 ? (
                <div>
                  <h3>Learn more</h3>
                  <ul>
                    {activeHelp.links.map((link) => (
                      <li key={link.href}>
                        <Link external href={link.href}>
                          {link.label}
                        </Link>
                      </li>
                    ))}
                  </ul>
                </div>
              ) : undefined
            }
          >
            <SpaceBetween size="m">
              <p>{activeHelp.summary}</p>
              {activeHelp.sections.map((section) => (
                <div key={section.heading}>
                  <h3>{section.heading}</h3>
                  <p>{section.body}</p>
                </div>
              ))}
            </SpaceBetween>
          </HelpPanel>
        }
      />
      <CloudShellDrawer
        key={drawerKey}
        open={Boolean(shellTarget)}
        targetPath={drawerTargetPath}
        title={shellTarget?.title || "CloudShell"}
        onClose={() => onOpenShell(null)}
      />
      <SwitchRoleModal
        visible={switchOpen}
        accounts={memberAccounts}
        onDismiss={() => setSwitchOpen(false)}
        onSwitched={onRoleChanged}
      />
      <footer id="aws-arena-footer" className="aws-console-footer">
        <div className="aws-console-footer-left">
          <span>&copy; AWS Arena (Local Simulator)</span>
          <span className="aws-console-footer-sep">&middot;</span>
          <span className="aws-mono">{activeRegion}</span>
        </div>
        <div className="aws-console-footer-right">
          <button
            type="button"
            className="aws-console-footer-link"
            onClick={() => navigate("settings", "user")}
          >
            Unified Settings
          </button>
          <button
            type="button"
            className="aws-console-footer-link"
            onClick={() =>
              onOpenShell({
                path: `/ws/terminal/cloudshell?region=${encodeURIComponent(activeRegion)}`,
                title: "CloudShell",
              })
            }
          >
            CloudShell
          </button>
          <button
            type="button"
            className="aws-console-footer-link"
            onClick={() => openHelp(currentService?.id, route.view)}
          >
            Help
          </button>
        </div>
      </footer>
    </>
  );
}
