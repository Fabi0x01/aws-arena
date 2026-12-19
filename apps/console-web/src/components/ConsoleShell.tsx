import { useState, type ReactNode } from "react";
import AppLayout from "@cloudscape-design/components/app-layout";
import SideNavigation from "@cloudscape-design/components/side-navigation";
import TopNavigation from "@cloudscape-design/components/top-navigation";
import { supportedServices, type CapabilityManifest } from "../capabilities";
import type { SessionInfo } from "../api";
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
  const services = supportedServices(manifest);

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
            text: session.regions[0],
            description: "Locked to session region(s)",
            items: session.regions.map((r) => ({ id: r, text: r })),
          },
          {
            type: "menu-dropdown",
            text: session.principal_arn.split("/").pop() || session.principal_arn,
            description: `Account ${session.account_id}`,
            items: [{ id: "switch-role", text: "Switch Role..." }],
            onItemClick: ({ detail }) => {
              if (detail.id === "switch-role") setSwitchOpen(true);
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
                .filter((s) => ["iam", "vpc", "ec2", "s3", "kms"].includes(s.id))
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
        onDismiss={() => setSwitchOpen(false)}
        onSwitched={onRoleChanged}
      />
    </>
  );
}
