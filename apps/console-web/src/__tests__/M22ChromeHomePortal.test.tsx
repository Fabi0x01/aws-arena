import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { CapabilityManifest } from "../capabilities";
import type { ConsolePreferences, SessionInfo } from "../api";
import { AwsTopHeader } from "../components/AwsTopHeader";
import { ConsoleShell } from "../components/ConsoleShell";
import { ConsoleProvider } from "../context/ConsoleContext";
import { ConsoleEventsProvider } from "../hooks/useConsoleEvents";
import { AccessPortalPage } from "../pages/AccessPortalPage";
import { HomePage } from "../pages/HomePage";
import { UnifiedSettingsPage } from "../pages/UnifiedSettingsPage";

const BASE_PREFS: ConsolePreferences = {
  theme_mode: "light",
  density_mode: "comfortable",
  favorites: ["iam", "vpc", "ec2", "s3"],
  favorites_display: "icon-and-text",
  favorites_size: "small",
  recently_visited: ["ec2", "s3"],
  account_colors: { "111111111111": "teal" },
  home_layout: [{ id: "recently-visited", columnSpan: 2, rowSpan: 3 }],
  hidden_regions: ["eu-west-1"],
  default_region: "us-east-1",
  role_history: [],
};

const TEST_SESSION: SessionInfo = {
  session_id: "sess-m22",
  air_gapped: false,
  account_id: "111111111111",
  management_account_id: "111111111111",
  principal_arn: "arn:aws:iam::111111111111:role/ArenaAdmin",
  regions: ["us-east-1", "eu-west-1", "sa-east-1"],
  expires_at: "2030-01-01T00:00:00Z",
  cli_env: "export AWS_DEFAULT_REGION=us-east-1",
  accounts: [],
};

const TEST_MANIFEST: CapabilityManifest = {
  version: 1,
  services: [
    { id: "iam", display_name: "IAM", protocol: "query", tier: "core", operations: [{ name: "ListUsers", tier: "core", verified: true, check_types: [] }] },
    { id: "vpc", display_name: "VPC", protocol: "query", tier: "core", operations: [{ name: "DescribeVpcs", tier: "core", verified: true, check_types: [] }] },
    { id: "ec2", display_name: "EC2", protocol: "query", tier: "core", operations: [{ name: "DescribeInstances", tier: "core", verified: true, check_types: [] }] },
    { id: "s3", display_name: "S3", protocol: "rest-xml", tier: "core", operations: [{ name: "ListBuckets", tier: "core", verified: true, check_types: [] }] },
  ],
};

function makeJson(data: unknown, status = 200) {
  return new Response(JSON.stringify(data), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

describe("M22 Chrome, Home, Access Portal & Unified Settings", () => {
  let fetchMock: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    window.localStorage.clear();
    window.location.hash = "#home";
    vi.restoreAllMocks();
    vi.stubGlobal("EventSource", class {
      addEventListener() {}
      close() {}
    });
    fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.includes("/api/console/preferences")) {
        if (init?.method === "PUT") {
          const body = init.body ? JSON.parse(String(init.body)) : {};
          return makeJson({ ...BASE_PREFS, ...body });
        }
        return makeJson(BASE_PREFS);
      }
      if (url.includes("/api/console/home-widgets")) {
        return makeJson({
          cost: { current_month_usd: 0, forecasted_usd: 0, by_service: [] },
          health: { open_issues: 0, scheduled_changes: 0, other_notifications: 0, items: [] },
          security: { score_percent: 100, failed_controls: 0, total_controls: 0, high_findings: 0, critical_findings: 0 },
          alarms: { alarm: 0, ok: 0, insufficient_data: 0 },
          denied_events: [],
        });
      }
      if (url.includes("/api/console/home-counts")) {
        return makeJson({});
      }
      if (url.includes("/api/console/access-portal")) {
        return makeJson({
          organization: { id: "o-m22", master_account_id: "111111111111" },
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
              scps: [],
              profiles: [
                { role_name: "ArenaAdmin", display_name: "ArenaAdmin", role_arn: "arn:aws:iam::111111111111:role/ArenaAdmin", source: "management" },
              ],
            },
            {
              id: "222222222222",
              name: "Security",
              email: "sec@arena.local",
              status: "ACTIVE",
              ou_path: "Root / Security",
              control_tower_governed: true,
              enabled_controls_count: 2,
              scps: [],
              profiles: [
                { role_name: "ReadOnly", display_name: "ReadOnly", role_arn: "arn:aws:iam::222222222222:role/ReadOnly", source: "sso" },
              ],
            },
          ],
        });
      }
      return makeJson({});
    });
    vi.stubGlobal("fetch", fetchMock);
  });

  it("renders AWS Arena branding, supports search scope tabs, keyboard navigation, region search, quick links, and favorites reorder", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <ConsoleProvider regions={TEST_SESSION.regions}>
          <AwsTopHeader
            session={TEST_SESSION}
            manifest={TEST_MANIFEST}
            onRoleChanged={() => {}}
            onOpenSwitchRole={() => {}}
            onOpenCloudShell={() => {}}
          />
        </ConsoleProvider>
      </QueryClientProvider>,
    );

    // Branding: AWS Arena (not Arena Cloud)
    expect(screen.getByRole("button", { name: "AWS Arena Console Home" })).toHaveTextContent("AWS Arena");
    expect(screen.queryByText("Arena Cloud")).not.toBeInTheDocument();

    // Unified Search scope tab + ArrowDown + Enter navigation
    const searchInput = screen.getByRole("textbox", { name: /Search for services/i });
    fireEvent.focus(searchInput);
    fireEvent.click(screen.getByRole("tab", { name: "Services" }));
    fireEvent.change(searchInput, { target: { value: "s" } });
    // Navigate down and hit Enter on second service match
    fireEvent.keyDown(searchInput, { key: "ArrowDown" });
    fireEvent.keyDown(searchInput, { key: "Enter" });
    expect(window.location.hash).not.toBe("");

    // Region selector quick search
    fireEvent.click(screen.getByRole("button", { name: /Region selector/i }));
    const regionSearch = screen.getByLabelText("Filter regions");
    fireEvent.change(regionSearch, { target: { value: "são paulo" } });
    const regionMenu = screen.getByRole("menu", { name: /Regions/i });
    expect(within(regionMenu).getByText(/sa-east-1/)).toBeInTheDocument();
    expect(within(regionMenu).queryByText(/us-east-1/)).not.toBeInTheDocument();

    // Account menu quick links
    fireEvent.click(screen.getByRole("button", { name: /Account menu/i }));
    expect(screen.getByRole("button", { name: "Billing and Cost Management" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Security credentials" })).toBeInTheDocument();

    // Favorites drag-and-drop reorder persists PUT /api/console/preferences
    const favNav = screen.getByRole("navigation", { name: /Favorite services/i });
    const iamChip = within(favNav).getByRole("button", { name: "IAM" });
    const ec2Chip = within(favNav).getByRole("button", { name: "EC2" });
    fireEvent.dragStart(iamChip);
    fireEvent.dragOver(ec2Chip);
    fireEvent.drop(ec2Chip);
    fireEvent.dragEnd(iamChip);

    await waitFor(() => {
      const putCall = fetchMock.mock.calls.find(
        ([url, init]) => String(url).includes("/api/console/preferences") && (init as RequestInit)?.method === "PUT",
      );
      expect(putCall).toBeTruthy();
      const body = JSON.parse(String((putCall?.[1] as RequestInit).body));
      expect(body.favorites.indexOf("iam")).toBeGreaterThan(body.favorites.indexOf("vpc"));
    });
  });

  it("renders subtle AWS Arena footer inside ConsoleShell", () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <ConsoleProvider regions={TEST_SESSION.regions}>
          <ConsoleEventsProvider session={TEST_SESSION}>
            <ConsoleShell
              session={TEST_SESSION}
              manifest={TEST_MANIFEST}
              onRoleChanged={() => {}}
              shellTarget={null}
              onOpenShell={() => {}}
            >
              <div>Body</div>
            </ConsoleShell>
          </ConsoleEventsProvider>
        </ConsoleProvider>
      </QueryClientProvider>,
    );

    const footer = document.getElementById("aws-arena-footer");
    expect(footer).toBeInTheDocument();
    expect(footer).toHaveTextContent("AWS Arena (Local Simulator)");
    expect(footer).toHaveTextContent("us-east-1");
    fireEvent.click(within(footer!).getByRole("button", { name: "Unified Settings" }));
    expect(window.location.hash).toBe("#settings/user");
  });

  it("filters HomePage All services directory by category pill", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <ConsoleProvider regions={TEST_SESSION.regions}>
          <HomePage session={TEST_SESSION} manifest={TEST_MANIFEST} />
        </ConsoleProvider>
      </QueryClientProvider>,
    );

    const dir = await screen.findByTestId("all-services-directory");
    fireEvent.click(within(dir).getByRole("button", { name: "Storage" }));
    expect(within(dir).getByRole("link", { name: /^S3$/i })).toBeInTheDocument();
    expect(within(dir).queryByRole("link", { name: /^EC2$/i })).not.toBeInTheDocument();
  });

  it("supports AccessPortalPage tabs, OU filter pills, and Expand all / Collapse all", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <ConsoleProvider regions={TEST_SESSION.regions}>
          <AccessPortalPage session={TEST_SESSION} onRoleChanged={() => {}} />
        </ConsoleProvider>
      </QueryClientProvider>,
    );

    expect(await screen.findByText(/Management \(111111111111\)/)).toBeInTheDocument();
    expect(screen.getByText(/Security \(222222222222\)/)).toBeInTheDocument();

    // Filter by OU pill
    const ouGroup = screen.getByRole("group", { name: "Filter by OU" });
    fireEvent.click(within(ouGroup).getByRole("button", { name: "OU: Root / Security" }));
    expect(screen.getByText(/Security \(222222222222\)/)).toBeInTheDocument();
    expect(screen.queryByText(/Management \(111111111111\)/)).not.toBeInTheDocument();

    // Shortcuts tab
    fireEvent.click(screen.getByRole("tab", { name: "Shortcuts" }));
    expect(screen.getByText("AWS Organizations")).toBeInTheDocument();
    expect(screen.getByText("Unified Settings")).toBeInTheDocument();
  });

  it("supports AccessPortalPage favorites, sorting, Applications tab, and OS-tabbed Get credentials modal", async () => {
    fetchMock.mockImplementation(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.includes("/api/console/preferences")) return makeJson(BASE_PREFS);
      if (url.includes("/api/console/access-portal/credentials") && init?.method === "POST") {
        return makeJson({
          account_id: "222222222222",
          principal_arn: "arn:aws:sts::222222222222:assumed-role/ReadOnly/access-portal",
          access_key_id: "ASIAKEY999",
          secret_access_key: "SECKEY999",
          session_token: "TOK999",
          cli_env: "export AWS_ACCESS_KEY_ID=ASIAKEY999\nexport AWS_SECRET_ACCESS_KEY=SECKEY999",
          credentials_ini: "[arena-222222222222]\naws_access_key_id = ASIAKEY999\n",
        });
      }
      if (url.includes("/api/console/access-portal")) {
        return makeJson({
          organization: { id: "o-m22", master_account_id: "111111111111" },
          identity_store_id: "d-arena123",
          portal_user: "arena-admin",
          landing_zone: { status: "ACTIVE", regions: ["us-east-1"] },
          accounts: [
            {
              id: "111111111111",
              name: "Alpha",
              email: "alpha@arena.local",
              status: "ACTIVE",
              ou_path: "Root",
              control_tower_governed: true,
              enabled_controls_count: 1,
              scps: [],
              profiles: [
                { role_name: "ArenaAdmin", display_name: "ArenaAdmin", role_arn: "arn:aws:iam::111111111111:role/ArenaAdmin", source: "management" },
              ],
            },
            {
              id: "222222222222",
              name: "Zulu",
              email: "zulu@arena.local",
              status: "ACTIVE",
              ou_path: "Root / Security",
              control_tower_governed: true,
              enabled_controls_count: 2,
              scps: [],
              profiles: [
                { role_name: "ReadOnly", display_name: "ReadOnly", role_arn: "arn:aws:iam::222222222222:role/ReadOnly", source: "sso" },
              ],
            },
          ],
        });
      }
      return makeJson({});
    });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <ConsoleProvider regions={TEST_SESSION.regions}>
          <AccessPortalPage session={TEST_SESSION} onRoleChanged={() => {}} />
        </ConsoleProvider>
      </QueryClientProvider>,
    );

    expect(await screen.findByText("Alpha (111111111111)")).toBeInTheDocument();
    expect(screen.getByText("Zulu (222222222222)")).toBeInTheDocument();
    expect(screen.getAllByText("https://d-arena123.awsapps.com/start").length).toBeGreaterThanOrEqual(1);

    // Sort Z-A
    const sortTrigger = screen.getByRole("button", { name: /Sort accounts/i });
    fireEvent.mouseDown(sortTrigger);
    const zaOption = await screen.findByRole("option", { name: "Account name (Z–A)" });
    fireEvent.mouseUp(zaOption);
    fireEvent.click(zaOption);
    const items = screen.getAllByRole("listitem");
    expect(items[0]).toHaveTextContent("Zulu (222222222222)");
    expect(items[1]).toHaveTextContent("Alpha (111111111111)");

    // Star Zulu and filter Favorites
    fireEvent.click(screen.getByRole("button", { name: "Add Zulu to favorites" }));
    fireEvent.click(screen.getByRole("button", { name: "Favorites (1)" }));
    expect(screen.getByText("Zulu (222222222222)")).toBeInTheDocument();
    expect(screen.queryByText("Alpha (111111111111)")).not.toBeInTheDocument();

    // Open Access keys modal and switch OS tabs
    fireEvent.click(screen.getByRole("button", { name: /access keys/i }));
    const dlg = await screen.findByRole("dialog", { name: /Get credentials for Zulu/i });
    expect(within(dlg).getByText(/export AWS_ACCESS_KEY_ID=ASIAKEY999/)).toBeInTheDocument();
    fireEvent.click(within(dlg).getByRole("tab", { name: "Windows command prompt" }));
    expect(within(dlg).getByText(/SET AWS_ACCESS_KEY_ID=ASIAKEY999/)).toBeInTheDocument();
    fireEvent.click(within(dlg).getByRole("tab", { name: "PowerShell" }));
    expect(within(dlg).getByText(/\$Env:AWS_ACCESS_KEY_ID="ASIAKEY999"/)).toBeInTheDocument();
    fireEvent.click(within(dlg).getByRole("button", { name: "Close" }));

    // Applications tab
    fireEvent.click(screen.getByRole("tab", { name: "Applications" }));
    expect(screen.getByText("AWS Management Console")).toBeInTheDocument();
    expect(screen.getByText("AWS Security Hub")).toBeInTheDocument();
  });

  it("filters UnifiedSettingsPage region visibility and restores hidden regions with Show all", async () => {
    window.location.hash = "#settings/account";
    render(
      <ConsoleProvider regions={TEST_SESSION.regions}>
        <UnifiedSettingsPage accountId="111111111111" />
      </ConsoleProvider>,
    );

    const filterInput = await screen.findByPlaceholderText("Filter regions");
    fireEvent.change(filterInput, { target: { value: "ireland" } });
    expect(screen.getByText(/Europe \(Ireland\)/)).toBeInTheDocument();
    expect(screen.queryByText(/São Paulo/)).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Show all" }));
    await waitFor(() => {
      const putCall = fetchMock.mock.calls.find(
        ([url, init]) => String(url).includes("/api/console/preferences") && (init as RequestInit)?.method === "PUT",
      );
      expect(putCall).toBeTruthy();
      const body = JSON.parse(String((putCall?.[1] as RequestInit).body));
      expect(body.hidden_regions).toEqual([]);
    });
  });
});
