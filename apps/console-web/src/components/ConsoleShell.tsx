import { useState, type ReactNode } from "react";
import AppLayout from "@cloudscape-design/components/app-layout";
import SideNavigation from "@cloudscape-design/components/side-navigation";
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
  const [activeRegion, setActiveRegion] = useState(session.regions[0]);
  const services = supportedServices(manifest);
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
              if (detail.id === "switch-role") {
                setSwitchOpen(true);
              } else if (detail.id === "switch-back") {
                await switchBack();
                onRoleChanged("");
              } else if (detail.id.startsWith("assume:")) {
                const [, acctId, roleName] = detail.id.split(":");
                const res = await switchRole(`arn:aws:iam::${acctId}:role/${roleName}`, "console-user");
                onRoleChanged(res.principal_arn);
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
            items={[
              { type: "link", text: "Console Home", href: "#home" },
              { type: "divider" },
              ...services
                .filter((s) => ["iam", "organizations", "controltower", "vpc", "ec2", "s3", "kms"].includes(s.id))
                .map((s) => ({ type: "link" as const, text: s.display_name, href: `#${s.id}` })),
            ]}
          />
        }
        content={children}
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
