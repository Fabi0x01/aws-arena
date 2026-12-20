import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ConsoleProvider, useConsole } from "../context/ConsoleContext";
import { UnifiedSettingsPage } from "../pages/UnifiedSettingsPage";
import { AwsTopHeader } from "../components/AwsTopHeader";
import { SwitchRoleModal } from "../components/SwitchRoleModal";
import { parseDecodedAccessDenied } from "../awsClient";
import { REGION_GROUPS, REGION_LABELS, findService } from "../serviceCatalog";
import type { CapabilityManifest } from "../capabilities";
import type { ConsolePreferences, HomeWidgetsResponse, SessionInfo } from "../api";

function PrefsInspector() {
  const { themeMode, effectiveThemeMode, favorites, preferences } = useConsole();
  return (
    <div>
      <span data-testid="theme-mode">{themeMode}</span>
      <span data-testid="effective-theme">{effectiveThemeMode}</span>
      <span data-testid="favorites">{favorites.join(",")}</span>
      <span data-testid="account-color">{preferences.account_colors["111111111111"] ?? "none"}</span>
    </div>
  );
}

const BASE_PREFS: ConsolePreferences = {
  theme_mode: "light",
  density_mode: "comfortable",
  favorites: ["iam", "vpc", "ec2", "s3", "lambda", "cloudwatch"],
  favorites_display: "icon-and-text",
  favorites_size: "small",
  recently_visited: ["ec2", "vpc", "iam", "s3"],
  account_colors: { "111111111111": "teal" },
  home_layout: [{ id: "recently-visited", columnSpan: 2, rowSpan: 3 }],
  hidden_regions: [],
  default_region: "us-east-1",
  role_history: [],
};

describe("M16 server-persisted preferences and Unified Settings page", () => {
  let fetchMock: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    window.localStorage.clear();
    window.location.hash = "#settings/user";
    fetchMock = vi.fn(async (_url: string, init?: RequestInit) => {
      if (init?.method === "PUT") {
        const body = init.body ? JSON.parse(String(init.body)) : {};
        return new Response(JSON.stringify({ ...BASE_PREFS, ...body }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(JSON.stringify(BASE_PREFS), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    });
    vi.stubGlobal("fetch", fetchMock);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("hydrates ConsoleProvider preferences from GET /api/console/preferences even with empty localStorage", async () => {
    const serverPrefs: ConsolePreferences = {
      ...BASE_PREFS,
      theme_mode: "dark",
      favorites: ["s3", "rds"],
      account_colors: { "111111111111": "orange" },
    };
    fetchMock.mockImplementationOnce(async () =>
      new Response(JSON.stringify(serverPrefs), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );

    render(
      <ConsoleProvider regions={["us-east-1", "us-west-2"]}>
        <PrefsInspector />
      </ConsoleProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("theme-mode")).toHaveTextContent("dark");
      expect(screen.getByTestId("effective-theme")).toHaveTextContent("dark");
      expect(screen.getByTestId("favorites")).toHaveTextContent("s3,rds");
      expect(screen.getByTestId("account-color")).toHaveTextContent("orange");
    });
    expect(document.documentElement.dataset.arenaTheme).toBe("dark");
  });

  it("switches between User settings and Account settings tabs and saves changes via PUT /api/console/preferences", async () => {
    render(
      <ConsoleProvider regions={["us-east-1", "us-west-2", "eu-west-1"]}>
        <UnifiedSettingsPage accountId="111111111111" />
      </ConsoleProvider>,
    );

    // Wait for initial hydration.
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/console/preferences",
        expect.objectContaining({ credentials: "same-origin" }),
      );
    });

    // User settings tab: change Favorites bar display to Icon only.
    expect(screen.getByRole("tab", { name: /User settings/i })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /Account settings/i })).toBeInTheDocument();

    const iconOnlyRadio = screen.getByRole("radio", { name: /Icon only/i });
    fireEvent.click(iconOnlyRadio);

    // Switch to Account settings tab and change Account Color to Red.
    fireEvent.click(screen.getByRole("tab", { name: /Account settings/i }));

    const redRadio = await screen.findByRole("radio", { name: /^Red$/i });
    fireEvent.click(redRadio);

    await waitFor(() => {
      const putCalls = fetchMock.mock.calls.filter(
        ([url, init]) => url === "/api/console/preferences" && (init as RequestInit | undefined)?.method === "PUT",
      );
      expect(putCalls.length).toBeGreaterThan(0);
      const merged = putCalls.reduce<Record<string, unknown>>((acc, [, init]) => {
        const body = JSON.parse(String((init as RequestInit).body));
        return { ...acc, ...body };
      }, {});
      expect(merged.favorites_display).toBe("icon-only");
      expect((merged.account_colors as Record<string, string>)?.["111111111111"]).toBe("red");
    });
  });
});

const TEST_SESSION: SessionInfo = {
  session_id: "s-m16",
  account_id: "111111111111",
  management_account_id: "111111111111",
  regions: ["us-east-1", "us-west-2", "eu-west-1"],
  air_gapped: false,
  principal_arn: "arn:aws:iam::111111111111:role/ArenaAdmin",
  expires_at: "2027-01-01T00:00:00Z",
  cli_env: "export AWS_ENDPOINT_URL=http://localhost:8080",
};

const TEST_MANIFEST: CapabilityManifest = {
  version: 1,
  services: [
    { id: "iam", display_name: "IAM", protocol: "query", tier: "go-authoritative", operations: [{ name: "ListUsers", tier: "go-authoritative", verified: true, check_types: [] }] },
    { id: "vpc", display_name: "VPC", protocol: "query", tier: "go-authoritative", operations: [{ name: "DescribeVpcs", tier: "go-authoritative", verified: true, check_types: [] }] },
    { id: "ec2", display_name: "EC2", protocol: "query", tier: "go-authoritative", operations: [{ name: "DescribeInstances", tier: "go-authoritative", verified: true, check_types: [] }] },
    { id: "s3", display_name: "S3", protocol: "rest-xml", tier: "emulator-native-dataplane", operations: [{ name: "ListBuckets", tier: "emulator-native-dataplane", verified: true, check_types: [] }] },
    { id: "lambda", display_name: "Lambda", protocol: "rest-json", tier: "docker-dataplane", operations: [{ name: "ListFunctions", tier: "docker-dataplane", verified: true, check_types: [] }] },
    { id: "cloudwatch", display_name: "CloudWatch", protocol: "query", tier: "go-authoritative", operations: [{ name: "ListMetrics", tier: "go-authoritative", verified: true, check_types: [] }] },
    { id: "controltower", display_name: "Control Tower", protocol: "rest-json", tier: "go-authoritative", operations: [{ name: "GetLandingZone", tier: "go-authoritative", verified: true, check_types: [] }] },
  ],
};

const SAMPLE_HOME_WIDGETS: HomeWidgetsResponse = {
  region: "us-east-1",
  cost: {
    current_month_usd: 12.34,
    forecasted_usd: 25.0,
    by_service: [{ service: "EC2", usd: 12.34 }],
  },
  health: {
    open_issues: 1,
    scheduled_changes: 0,
    other_notifications: 0,
    items: [{ id: "h-1", title: "EC2 connectivity check", status: "open", detail: "us-east-1a" }],
  },
  security: {
    score_percent: 82,
    failed_controls: 2,
    total_controls: 10,
    high_findings: 1,
    critical_findings: 1,
  },
  alarms: {
    alarm: 3,
    ok: 4,
    insufficient_data: 0,
  },
  denied_events: [
    {
      id: 42,
      service: "s3",
      action: "DeleteBucket",
      principal_arn: "arn:aws:iam::111111111111:role/ReadOnly",
      error_code: "AccessDenied",
      timestamp: "2026-12-20T08:00:00Z",
    },
  ],
};

function makeEncodedAuthFailure(payload: Record<string, unknown>): string {
  const json = JSON.stringify(payload);
  const b64 = btoa(json);
  return `AccessDenied: User is not authorized. Encoded authorization failure message: ${b64}`;
}

function FlashAndHelpHarness({ errMsg }: { errMsg?: string }) {
  const { toolsOpen, helpTopic, flashItems, notifyError, route } = useConsole();
  return (
    <div>
      <span data-testid="tools-open">{String(toolsOpen)}</span>
      <span data-testid="help-service">{helpTopic?.service ?? ""}</span>
      <span data-testid="route-str">{`${route.service}/${route.view}`}</span>
      {errMsg && (
        <button type="button" onClick={() => notifyError("Operation failed", errMsg)}>
          Trigger Error
        </button>
      )}
      <div data-testid="flash-list">
        {flashItems.map((item) => (
          <div key={item.id}>
            <div>{item.header}</div>
            <div>{item.content}</div>
          </div>
        ))}
      </div>
    </div>
  );
}

describe("M16 Task 4: Top nav bar parity, region groups, reactive bell, SwitchRoleModal & AccessDenied decoder", () => {
  let fetchMock: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    window.localStorage.clear();
    window.location.hash = "#home";
    fetchMock = vi.fn(async (url: string, init?: RequestInit) => {
      if (url.startsWith("/api/console/preferences")) {
        if (init?.method === "PUT") {
          const body = init.body ? JSON.parse(String(init.body)) : {};
          return new Response(JSON.stringify({ ...BASE_PREFS, ...body }), {
            status: 200,
            headers: { "Content-Type": "application/json" },
          });
        }
        return new Response(JSON.stringify(BASE_PREFS), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.startsWith("/api/console/home-widgets")) {
        return new Response(JSON.stringify(SAMPLE_HOME_WIDGETS), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url === "/api/console/switch-role") {
        return new Response(
          JSON.stringify({
            principal_arn: "arn:aws:sts::222222222222:assumed-role/Admin/console-user",
            account_id: "222222222222",
            expires_at: "2026-12-20T12:00:00Z",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      return new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } });
    });
    vi.stubGlobal("fetch", fetchMock);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("expands region catalog to 30+ grouped regions and marks Control Tower global", () => {
    const totalGrouped = REGION_GROUPS.reduce((sum, g) => sum + g.regions.length, 0);
    expect(totalGrouped).toBeGreaterThanOrEqual(30);
    expect(Object.keys(REGION_LABELS).length).toBeGreaterThanOrEqual(30);
    expect(REGION_GROUPS.map((g) => g.group)).toEqual([
      "North America",
      "Europe",
      "Asia Pacific",
      "South America",
      "Middle East & Africa",
    ]);
    expect(findService("controltower")?.isGlobal).toBe(true);
  });

  it("parseDecodedAccessDenied decodes valid payload and returns null on invalid/truncated base64", () => {
    const payload = {
      allowed: false,
      account: "111111111111",
      principal: "arn:aws:iam::111111111111:role/Dev",
      action: "s3:DeleteBucket",
      resource: "arn:aws:s3:::prod-logs",
      source: "SCP:DenyS3Delete",
      reason: "Explicit deny in service control policy",
      region: "us-east-1",
    };
    const decoded = parseDecodedAccessDenied(makeEncodedAuthFailure(payload));
    expect(decoded).toEqual(payload);

    expect(parseDecodedAccessDenied("Plain error without encoded message")).toBeNull();
    expect(parseDecodedAccessDenied("Encoded authorization failure message: !!!not-base64!!!")).toBeNull();
    expect(parseDecodedAccessDenied("Encoded authorization failure message: eyJhbGxvd2VkIjpmYWxzZQ")).toBeNull();
  });

  it("notifyError auto-decodes encoded authorization failure messages with STS Decoder link", async () => {
    const payload = {
      allowed: false,
      account: "111111111111",
      principal: "arn:aws:iam::111111111111:role/Dev",
      action: "ec2:TerminateInstances",
      resource: "arn:aws:ec2:us-east-1:111111111111:instance/i-abc",
      source: "IAM:Policy",
      reason: "No allow statement matched",
      region: "us-east-1",
    };
    const rawMsg = makeEncodedAuthFailure(payload);

    render(
      <ConsoleProvider regions={TEST_SESSION.regions}>
        <FlashAndHelpHarness errMsg={rawMsg} />
      </ConsoleProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "Trigger Error" }));

    const flash = screen.getByTestId("flash-list");
    expect(flash).toHaveTextContent("ec2:TerminateInstances");
    expect(flash).toHaveTextContent("arn:aws:ec2:us-east-1:111111111111:instance/i-abc");
    expect(flash).toHaveTextContent("IAM:Policy");
    expect(flash).toHaveTextContent("No allow statement matched");
    expect(flash).not.toHaveTextContent(btoa(JSON.stringify(payload)));

    fireEvent.click(within(flash).getByRole("button", { name: /Decode in STS Decoder/i }));
    expect(screen.getByTestId("route-str")).toHaveTextContent("iam/sts");
  });

  it("AwsTopHeader Notifications bell reactively fetches home-widgets without visiting Control Tower or CloudTrail", async () => {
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

    // 1 health + 2 security + 3 alarms + 1 denied event = 7
    const bellBtn = screen.getByRole("button", { name: /Notifications/i });
    await waitFor(() => {
      expect(bellBtn).toHaveTextContent("7");
    });

    fireEvent.click(bellBtn);
    const dialog = screen.getByRole("dialog", { name: /Notifications/i });
    expect(dialog).toHaveTextContent(/DeleteBucket/);
    expect(dialog).toHaveTextContent(/EC2 connectivity check|1 open issue/i);
    expect(dialog).toHaveTextContent(/2 failed controls/i);
    expect(dialog).toHaveTextContent(/3 alarms/i);
  });

  it("AwsTopHeader Help (?) menu opens Contextual help panel and Settings links to #settings/user", async () => {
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
          <FlashAndHelpHarness />
        </ConsoleProvider>
      </QueryClientProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: /^Help$/i }));
    fireEvent.click(screen.getByRole("button", { name: /Contextual help panel/i }));
    expect(screen.getByTestId("tools-open")).toHaveTextContent("true");

    fireEvent.click(screen.getByRole("button", { name: /Settings/i }));
    expect(screen.getByRole("button", { name: /Browser default/i })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /See all user settings/i }));
    expect(screen.getByTestId("route-str")).toHaveTextContent("settings/user");
  });

  it("AwsTopHeader renders Account Color strip from preferences, Recently visited in Mega-Menu, and grouped regions with Disabled / Opt-in count", async () => {
    const customPrefs: ConsolePreferences = {
      ...BASE_PREFS,
      account_colors: { "111111111111": "orange" },
      recently_visited: ["lambda", "s3"],
      hidden_regions: ["eu-west-1"],
      favorites_display: "icon-only",
      favorites_size: "large",
    };
    fetchMock.mockImplementation(async (url: string) => {
      if (url.startsWith("/api/console/preferences")) {
        return new Response(JSON.stringify(customPrefs), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.startsWith("/api/console/home-widgets")) {
        return new Response("not found", { status: 404 });
      }
      return new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } });
    });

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

    const accountBtn = screen.getByRole("button", { name: /Account menu/i });
    await waitFor(() => {
      expect(accountBtn).toHaveAttribute("data-account-color", "orange");
    });

    // Favorites bar reflects icon-only & large preferences
    const favNav = screen.getByRole("navigation", { name: /Favorite services/i });
    expect(favNav).toHaveClass("size-large");
    expect(favNav).toHaveClass("display-icon-only");

    // Mega-menu displays Recently visited section
    fireEvent.click(screen.getByRole("button", { name: /^Services$/i }));
    const mega = screen.getByRole("dialog", { name: /All services/i });
    expect(within(mega).getByText(/Recently visited/i)).toBeInTheDocument();

    // Region dropdown groups regions by geography and shows Disabled / Opt-in count
    fireEvent.click(screen.getByRole("button", { name: /Region selector/i }));
    const menu = screen.getByRole("menu", { name: /Regions/i });
    expect(within(menu).getByText("North America")).toBeInTheDocument();
    const totalRegions = REGION_GROUPS.reduce((s, g) => s + g.regions.length, 0);
    // 2 visible enabled session regions (us-east-1, us-west-2); eu-west-1 is hidden
    expect(within(menu).getByText(new RegExp(`Disabled / Opt-in \\(${totalRegions - 2}\\)`))).toBeInTheDocument();
  });

  it("AwsTopHeader shows expiration countdown notice when session expires in less than 15 minutes", async () => {
    const soonSession: SessionInfo = {
      ...TEST_SESSION,
      expires_at: new Date(Date.now() + 8 * 60 * 1000).toISOString(),
    };
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <ConsoleProvider regions={soonSession.regions}>
          <AwsTopHeader
            session={soonSession}
            manifest={TEST_MANIFEST}
            onRoleChanged={() => {}}
            onOpenSwitchRole={() => {}}
            onOpenCloudShell={() => {}}
          />
        </ConsoleProvider>
      </QueryClientProvider>,
    );

    expect(screen.getByText(/Expires in \d+m/i)).toBeInTheDocument();
  });

  it("SwitchRoleModal supports Account ID + Role Name, Duration, Session Policy JSON, and persists role_history", async () => {
    const onSwitched = vi.fn();
    render(
      <ConsoleProvider regions={TEST_SESSION.regions}>
        <SwitchRoleModal visible onDismiss={() => {}} onSwitched={onSwitched} />
      </ConsoleProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: /Account ID \+ Role Name/i }));
    fireEvent.change(screen.getByLabelText(/Account ID/i), { target: { value: "222222222222" } });
    fireEvent.change(screen.getByLabelText(/Role Name/i), { target: { value: "Admin" } });
    fireEvent.change(screen.getByLabelText(/Display Name/i), { target: { value: "Prod Admin" } });
    fireEvent.change(screen.getByLabelText(/Session Duration/i), { target: { value: "7200" } });
    fireEvent.change(screen.getByLabelText(/Session Policy/i), {
      target: { value: '{"Version":"2012-10-17","Statement":[]}' },
    });

    fireEvent.click(screen.getByRole("button", { name: /^Switch Role$/i }));

    await waitFor(() => {
      expect(onSwitched).toHaveBeenCalledWith(
        "arn:aws:sts::222222222222:assumed-role/Admin/console-user",
      );
    });

    const swCall = fetchMock.mock.calls.find(([url]) => url === "/api/console/switch-role");
    expect(swCall).toBeTruthy();
    const swBody = JSON.parse(String((swCall?.[1] as RequestInit)?.body));
    expect(swBody.role_arn).toBe("arn:aws:iam::222222222222:role/Admin");
    expect(swBody.duration_seconds).toBe(7200);
    expect(swBody.policy).toBe('{"Version":"2012-10-17","Statement":[]}');

    await waitFor(() => {
      const putCall = fetchMock.mock.calls.find(
        ([url, init]) => url === "/api/console/preferences" && (init as RequestInit)?.method === "PUT",
      );
      expect(putCall).toBeTruthy();
      const putBody = JSON.parse(String((putCall?.[1] as RequestInit)?.body));
      expect(putBody.role_history?.[0]).toMatchObject({
        role_arn: "arn:aws:iam::222222222222:role/Admin",
        account_id: "222222222222",
        display_name: "Prod Admin",
      });
    });
  });
});
