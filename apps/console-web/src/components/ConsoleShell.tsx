import { useEffect, useState, type ReactNode } from "react";
import Alert from "@cloudscape-design/components/alert";
import AppLayout from "@cloudscape-design/components/app-layout";
import SideNavigation from "@cloudscape-design/components/side-navigation";
import SpaceBetween from "@cloudscape-design/components/space-between";
import TopNavigation from "@cloudscape-design/components/top-navigation";
import { supportedServices, type CapabilityManifest } from "../capabilities";
import { switchBack, switchRole, type SessionInfo } from "../api";
import { SwitchRoleModal } from "./SwitchRoleModal";
import { CloudShellDrawer } from "./CloudShellDrawer";

interface ConsoleShellProps {
  session: SessionInfo;
  manifest: CapabilityManifest;
  activePage: string;
  onNavigate: (page: string) => void;
  onRoleChanged: (principalARN: string) => void;
  shellTarget: { path: string; title: string } | null;
  onOpenShell: (target: { path: string; title: string } | null) => void;
  children: ReactNode;
}

export function ConsoleShell({
  session,
  manifest,
  activePage,
  onNavigate,
  onRoleChanged,
  shellTarget,
  onOpenShell,
  children,
}: ConsoleShellProps) {
  const [switchOpen, setSwitchOpen] = useState(false);
  const [switchErr, setSwitchErr] = useState("");
  const [activeRegion, setActiveRegion] = useState(session.regions[0]);
  useEffect(() => {
    if (!session.regions.includes(activeRegion) && session.regions[0]) {
      setActiveRegion(session.regions[0]);
    }
  }, [session.regions, activeRegion]);
  const services = supportedServices(manifest);
  const hasAny = (ids: string[]) => services.some((s) => ids.includes(s.id));
  const navItems: Array<Record<string, unknown>> = [
    { type: "link", text: "Console Home", href: "#home" },
  ];
  const secLinks = [
    ...services
      .filter((s) => ["iam", "organizations", "controltower", "kms"].includes(s.id))
      .map((s) => ({ type: "link", text: s.display_name, href: `#${s.id}` })),
    ...(hasAny(["ssm", "secretsmanager", "cloudtrail", "logs", "cloudwatch"])
      ? [{ type: "link", text: "Ops & Security", href: "#ops" }]
      : []),
  ];
  if (secLinks.length > 0) {
    navItems.push({ type: "section", text: "Security & Governance", items: secLinks });
  }
  const computeLinks = services
    .filter((s) => ["ec2", "lambda"].includes(s.id))
    .map((s) => ({ type: "link", text: s.display_name, href: `#${s.id}` }));
  if (computeLinks.length > 0) {
    navItems.push({ type: "section", text: "Compute & Serverless", items: computeLinks });
  }
  const netLinks = [
    ...(hasAny(["vpc"]) ? [{ type: "link", text: "VPC", href: "#vpc" }] : []),
    ...(hasAny(["elasticloadbalancing"]) ? [{ type: "link", text: "Load Balancers", href: "#elbv2" }] : []),
    ...(hasAny(["apigateway", "apigatewayv2", "cognito-idp", "cloudfront"])
      ? [{ type: "link", text: "Edge & API", href: "#edge" }]
      : []),
  ];
  if (netLinks.length > 0) {
    navItems.push({ type: "section", text: "Networking & Edge", items: netLinks });
  }
  const dataLinks = [
    ...(hasAny(["s3"]) ? [{ type: "link", text: "S3", href: "#s3" }] : []),
    ...(hasAny(["dynamodb", "sqs", "sns", "events", "states", "kinesis", "rds", "elasticache"])
      ? [{ type: "link", text: "Data & Integration", href: "#data" }]
      : []),
  ];
  if (dataLinks.length > 0) {
    navItems.push({ type: "section", text: "Storage, Data & Integration", items: dataLinks });
  }
  const mgmtID = session.management_account_id || session.account_id;
  const memberAccounts = (session.accounts || []).filter((a) => a.id !== mgmtID);
  const isSwitched = session.account_id !== mgmtID || session.principal_arn.includes(":assumed-role/");

  const accountMenuItems = [
    ...memberAccounts.map((a) => ({
      id: `assume:${a.id}:${a.role}`,
      text: `${a.name} (${a.id})`,
      description: `Assume ${a.role}`,
    })),
    { id: "switch-role", text: "Switch Role..." },
    ...(isSwitched ? [{ id: "switch-back", text: `Back to Management (${mgmtID})` }] : []),
  ];

  return (
    <>
      <TopNavigation
        identity={{
          href: "#home",
          title: "Arena Cloud Console (Independent)",
          onFollow: (e) => {
            e.preventDefault();
            onNavigate("home");
          },
        }}
        utilities={[
          {
            type: "button",
            text: "CloudShell",
            onClick: () => onOpenShell({ path: "/ws/terminal/cloudshell", title: "CloudShell" }),
          },
          {
            type: "menu-dropdown",
            text: activeRegion,
            description: "Locked to session region(s)",
            items: session.regions.map((r) => ({ id: r, text: r })),
            onItemClick: ({ detail }) => setActiveRegion(detail.id),
          },
          {
            type: "menu-dropdown",
            text: `${session.principal_arn.split("/").pop() || session.principal_arn} @ ${session.account_id}`,
            description: isSwitched ? `Switched (mgmt ${mgmtID})` : `Management Account ${mgmtID}`,
            items: accountMenuItems,
            onItemClick: async ({ detail }) => {
              setSwitchErr("");
              try {
                if (detail.id === "switch-role") {
                  setSwitchOpen(true);
                } else if (detail.id === "switch-back") {
                  await switchBack();
                  onRoleChanged("");
                } else if (detail.id.startsWith("assume:")) {
                  const [, acctId, roleName] = detail.id.split(":");
                  const res = await switchRole(
                    `arn:aws:iam::${acctId}:role/${roleName}`,
                    "console-user",
                    "",
                    isSwitched
                  );
                  onRoleChanged(res.principal_arn);
                }
              } catch (e) {
                setSwitchErr(e instanceof Error ? e.message : "Failed to switch account");
              }
            },
          },
        ]}
      />
      <AppLayout
        navigation={
          <SideNavigation
            activeHref={`#${activePage}`}
            header={{ href: "#home", text: "Services" }}
            onFollow={(e) => {
              e.preventDefault();
              onNavigate(e.detail.href.replace(/^#/, ""));
            }}
            items={navItems as never}
          />
        }
        content={
          <SpaceBetween size="m">
            {switchErr && (
              <Alert type="error" dismissible onDismiss={() => setSwitchErr("")}>
                {switchErr}
              </Alert>
            )}
            {children}
          </SpaceBetween>
        }
        splitPanelOpen={Boolean(shellTarget)}
        splitPanel={
          shellTarget ? (
            <CloudShellDrawer
              open
              targetPath={shellTarget.path}
              title={shellTarget.title}
              onClose={() => onOpenShell(null)}
            />
          ) : undefined
        }
        toolsHide
      />
      <SwitchRoleModal
        visible={switchOpen}
        accounts={memberAccounts}
        onDismiss={() => setSwitchOpen(false)}
        onSwitched={onRoleChanged}
      />
    </>
  );
}
