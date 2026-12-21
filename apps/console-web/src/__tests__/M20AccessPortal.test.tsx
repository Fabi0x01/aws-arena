import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import App from "../App";
import { AwsTopHeader } from "../components/AwsTopHeader";
import { ConsoleProvider } from "../context/ConsoleContext";
import type { CapabilityManifest } from "../capabilities";
import type { SessionInfo } from "../api";

const baseManifest: CapabilityManifest = {
  services: [
    { id: "iam", display_name: "IAM", tier: "core", operations: [] },
    { id: "organizations", display_name: "Organizations", tier: "core", operations: [] },
    { id: "controltower", display_name: "Control Tower", tier: "core", operations: [] },
  ],
} as unknown as CapabilityManifest;

function makeJsonResponse(data: unknown, status = 200) {
  return new Response(JSON.stringify(data), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function renderApp() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <App />
    </QueryClientProvider>,
  );
}

describe("M20 AWS Access Portal", () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    window.localStorage.clear();
    window.history.replaceState(null, "", "/");
    window.location.hash = "";
    vi.stubGlobal("EventSource", class {
      addEventListener() {}
      close() {}
    });
  });

  it("renders AccessPortalPage when access_portal is true and hash is empty, supports Management console & Access keys", async () => {
    const switchRoleBodies: Array<Record<string, unknown>> = [];
    const portalData = {
      organization: { id: "o-arena123", arn: "arn:aws:organizations::111111111111:organization/o-arena123", master_account_id: "111111111111", feature_set: "ALL" },
      identity_store_id: "d-arena123",
      portal_user: "arena-admin",
      landing_zone: { status: "ACTIVE", regions: ["us-east-1"] },
      accounts: [
        {
          id: "111111111111",
          name: "Management",
          email: "mgmt@arena.local",
          status: "ACTIVE",
          ou_path: "Root",
          control_tower_governed: true,
          enabled_controls_count: 1,
          scps: ["FullAWSAccess"],
          profiles: [
            { role_name: "ArenaAdmin", display_name: "ArenaAdmin (Management)", role_arn: "arn:aws:iam::111111111111:role/ArenaAdmin", source: "management" },
          ],
        },
        {
          id: "222222222222",
          name: "Audit",
          email: "audit@arena.local",
          status: "ACTIVE",
          ou_path: "Root / Security",
          control_tower_governed: true,
          enabled_controls_count: 3,
          scps: ["DenyLeaveOrg"],
          profiles: [
            { role_name: "AWSReservedSSO_AdministratorAccess_abcd1234", display_name: "AdministratorAccess", role_arn: "arn:aws:iam::222222222222:role/aws-reserved/sso.amazonaws.com/AWSReservedSSO_AdministratorAccess_abcd1234", source: "sso" },
          ],
        },
      ],
    };

    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.startsWith("/api/console/session")) {
        return makeJsonResponse({
          session_id: "s-m20",
          account_id: "111111111111",
          management_account_id: "111111111111",
          organization_id: "o-arena123",
          access_portal: true,
          regions: ["us-east-1"],
          active_region: "us-east-1",
          air_gapped: false,
          principal_arn: "arn:aws:iam::111111111111:role/ArenaAdmin",
          expires_at: "2030-01-01T00:00:00Z",
          cli_env: "export AWS_ENDPOINT_URL=http://127.0.0.1:4566",
        });
      }
      if (url.startsWith("/api/console/capabilities")) return makeJsonResponse(baseManifest);
      if (url.startsWith("/api/console/access-portal/credentials") && init?.method === "POST") {
        return makeJsonResponse({
          account_id: "222222222222",
          principal_arn: "arn:aws:sts::222222222222:assumed-role/AWSReservedSSO_AdministratorAccess_abcd1234/access-portal",
          access_key_id: "ASIATEMP123",
          secret_access_key: "SECTEMP123",
          session_token: "TOKTEMP123",
          cli_env: "export AWS_ACCESS_KEY_ID=ASIATEMP123 AWS_SECRET_ACCESS_KEY=SECTEMP123 AWS_SESSION_TOKEN=TOKTEMP123",
          credentials_ini: "[arena-222222222222]\naws_access_key_id = ASIATEMP123\n",
        });
      }
      if (url.startsWith("/api/console/access-portal")) return makeJsonResponse(portalData);
      if (url.startsWith("/api/console/switch-role") && init?.method === "POST") {
        switchRoleBodies.push(JSON.parse(String(init.body)));
        return makeJsonResponse({
          principal_arn: "arn:aws:sts::222222222222:assumed-role/AWSReservedSSO_AdministratorAccess_abcd1234/access-portal",
          account_id: "222222222222",
        });
      }
      if (url.startsWith("/api/console/home-widgets")) {
        return makeJsonResponse({
          cost: { estimated_monthly_usd: 0, breakdown: [], region: "us-east-1" },
          health: { open_issues: 0, scheduled_changes: 0, other_notifications: 0, items: [] },
          security: { score_percent: 100, failed_controls: 0, total_controls: 0, high_findings: 0, critical_findings: 0 },
          alarms: { alarm: 0, ok: 0, insufficient_data: 0 },
          denied_events: [],
        });
      }
      if (url.startsWith("/api/console/preferences")) return makeJsonResponse({});
      return makeJsonResponse({});
    }));

    renderApp();
    expect(await screen.findByText("AWS access portal")).toBeInTheDocument();
    expect(await screen.findByText(/Audit \(222222222222\)/)).toBeInTheDocument();
    expect(screen.getByText("Root / Security")).toBeInTheDocument();
    expect(screen.getByText("DenyLeaveOrg")).toBeInTheDocument();
    expect(screen.getByText("Governed · 3 controls")).toBeInTheDocument();

    // Access keys modal (scoped to Audit account row regardless of sort order)
    const auditItem = (await screen.findByText(/Audit \(222222222222\)/)).closest('[role="listitem"]') as HTMLElement;
    const accessKeyButtons = auditItem.querySelectorAll("button");
    const auditAccessKeyBtn = Array.from(accessKeyButtons).find((b) => /access keys/i.test(b.textContent || ""))!;
    fireEvent.click(auditAccessKeyBtn);
    const keyMatches = await screen.findAllByText(/ASIATEMP123/);
    expect(keyMatches.length).toBeGreaterThanOrEqual(2);
    fireEvent.click(screen.getByRole("button", { name: "Close" }));

    // Management console button switches role and navigates to #home
    const auditConsoleBtn = Array.from(auditItem.querySelectorAll("button")).find((b) => /management console/i.test(b.textContent || ""))!;
    fireEvent.click(auditConsoleBtn);
    await waitFor(() => expect(switchRoleBodies.length).toBe(1));
    expect(switchRoleBodies[0].from_management).toBe(true);
    expect(window.location.hash).toBe("#home");
  });

  it("keeps HomePage when access_portal is false and hash is empty", async () => {
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.startsWith("/api/console/session")) {
        return makeJsonResponse({
          session_id: "s-plain",
          account_id: "111111111111",
          management_account_id: "111111111111",
          access_portal: false,
          regions: ["us-east-1"],
          active_region: "us-east-1",
          air_gapped: false,
          principal_arn: "arn:aws:iam::111111111111:role/ArenaAdmin",
          expires_at: "2030-01-01T00:00:00Z",
          cli_env: "export AWS_ENDPOINT_URL=http://127.0.0.1:4566",
        });
      }
      if (url.startsWith("/api/console/capabilities")) return makeJsonResponse(baseManifest);
      if (url.startsWith("/api/console/home-widgets")) {
        return makeJsonResponse({
          cost: { estimated_monthly_usd: 0, breakdown: [], region: "us-east-1" },
          health: { open_issues: 0, scheduled_changes: 0, other_notifications: 0, items: [] },
          security: { score_percent: 100, failed_controls: 0, total_controls: 0, high_findings: 0, critical_findings: 0 },
          alarms: { alarm: 0, ok: 0, insufficient_data: 0 },
          denied_events: [],
        });
      }
      if (url.startsWith("/api/console/preferences")) return makeJsonResponse({});
      return makeJsonResponse({});
    }));

    renderApp();
    expect(await screen.findByText("Cost and usage")).toBeInTheDocument();
    expect(screen.queryByText("Choose an AWS account and IAM/SSO role profile")).not.toBeInTheDocument();
  });

  it("navigates to #portal when clicking AWS access portal in AwsTopHeader account menu", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    vi.stubGlobal("fetch", vi.fn(async () => makeJsonResponse({
      cost: { estimated_monthly_usd: 0, breakdown: [], region: "us-east-1" },
      health: { open_issues: 0, scheduled_changes: 0, other_notifications: 0, items: [] },
      security: { score_percent: 100, failed_controls: 0, total_controls: 0, high_findings: 0, critical_findings: 0 },
      alarms: { alarm: 0, ok: 0, insufficient_data: 0 },
      denied_events: [],
    })));
    const session: SessionInfo = {
      session_id: "s-hdr",
      account_id: "111111111111",
      management_account_id: "111111111111",
      access_portal: true,
      regions: ["us-east-1"],
      air_gapped: false,
      principal_arn: "arn:aws:iam::111111111111:role/ArenaAdmin",
      expires_at: "2030-01-01T00:00:00Z",
      cli_env: "export AWS_ENDPOINT_URL=http://127.0.0.1:4566",
    };

    render(
      <QueryClientProvider client={qc}>
        <ConsoleProvider regions={["us-east-1"]}>
          <AwsTopHeader
            session={session}
            manifest={baseManifest}
            onRoleChanged={() => {}}
            onOpenSwitchRole={() => {}}
            onOpenCloudShell={() => {}}
          />
        </ConsoleProvider>
      </QueryClientProvider>,
    );

    const acctBtn = screen.getByRole("button", { name: /account menu/i });
    fireEvent.click(acctBtn);
    const portalItem = await screen.findByRole("button", { name: /aws access portal/i });
    fireEvent.click(portalItem);
    expect(window.location.hash).toBe("#portal/accounts");
  });
});
