import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { CapabilityManifest } from "../capabilities";
import type { ConsolePreferences, HomeWidgetsResponse, SessionInfo } from "../api";
import { ConsoleProvider } from "../context/ConsoleContext";
import { HomePage } from "../pages/HomePage";

const mockSavePrefs = vi.fn(async (patch: Partial<ConsolePreferences>) => ({
  ...DEFAULT_PREFS,
  ...patch,
}));
const mockFetchPrefs = vi.fn(async () => DEFAULT_PREFS);
const mockFetchHomeCounts = vi.fn(async () => ({
  iam: 4,
  vpc: 2,
  ec2: 1,
  ebs: 1,
  s3: 3,
  kms: 1,
  lambda_functions: 2,
  load_balancers: 1,
  target_groups: 1,
  audit_events: 12,
}));
const mockFetchHomeWidgets = vi.fn(async (): Promise<HomeWidgetsResponse> => ({
  region: "us-east-1",
  cost: {
    current_month_usd: 42.15,
    forecasted_usd: 65.0,
    by_service: [
      { service: "VPC", usd: 25.4 },
      { service: "EC2", usd: 16.75 },
    ],
  },
  health: {
    open_issues: 1,
    scheduled_changes: 0,
    other_notifications: 2,
    items: [{ id: "alarm-1", title: "CPU High alarm", status: "ALARM", detail: "Threshold crossed" }],
  },
  security: {
    score_percent: 82,
    failed_controls: 1,
    total_controls: 5,
    high_findings: 2,
    critical_findings: 0,
  },
  alarms: {
    alarm: 1,
    ok: 4,
    insufficient_data: 0,
  },
  denied_events: [
    {
      id: 99,
      service: "s3",
      action: "DeleteBucket",
      principal_arn: "arn:aws:iam::111122223333:role/Dev",
      error_code: "AccessDenied",
      timestamp: "2026-12-20T08:00:00Z",
    },
  ],
}));

const DEFAULT_PREFS: ConsolePreferences = {
  theme_mode: "light",
  density_mode: "comfortable",
  favorites: ["ec2", "s3"],
  favorites_display: "icon-and-text",
  favorites_size: "small",
  recently_visited: ["ec2", "vpc", "iam"],
  account_colors: { "111122223333": "teal" },
  home_layout: [
    { id: "recently-visited", columnSpan: 2, rowSpan: 2 },
    { id: "aws-health", columnSpan: 2, rowSpan: 2 },
    { id: "cost-and-usage", columnSpan: 2, rowSpan: 3 },
    { id: "security", columnSpan: 2, rowSpan: 2 },
    { id: "resource-summary", columnSpan: 2, rowSpan: 3 },
    { id: "explore-aws", columnSpan: 2, rowSpan: 2 },
  ],
  hidden_regions: [],
  default_region: "us-east-1",
  role_history: [],
};

vi.mock("../api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api")>();
  return {
    ...actual,
    fetchConsolePreferences: () => mockFetchPrefs(),
    saveConsolePreferences: (patch: Partial<ConsolePreferences>) => mockSavePrefs(patch),
    fetchHomeCounts: () => mockFetchHomeCounts(),
    fetchHomeWidgets: () => mockFetchHomeWidgets(),
  };
});

const SESSION: SessionInfo = {
  session_id: "s-m16-home",
  account_id: "111122223333",
  management_account_id: "111122223333",
  regions: ["us-east-1", "us-west-2"],
  air_gapped: false,
  principal_arn: "arn:aws:iam::111122223333:role/ArenaAdmin",
  expires_at: "2027-01-01T00:00:00Z",
  cli_env: "export AWS_ENDPOINT_URL=http://localhost:8080",
};

const MANIFEST: CapabilityManifest = {
  version: 1,
  services: [
    {
      id: "ec2",
      display_name: "EC2",
      protocol: "query",
      tier: "go-authoritative",
      operations: [{ name: "DescribeInstances", tier: "go-authoritative", verified: true, check_types: [] }],
    },
    {
      id: "s3",
      display_name: "S3",
      protocol: "rest-xml",
      tier: "emulator-native-dataplane",
      operations: [{ name: "ListBuckets", tier: "emulator-native-dataplane", verified: true, check_types: [] }],
    },
    {
      id: "iam",
      display_name: "IAM",
      protocol: "query",
      tier: "go-authoritative",
      operations: [{ name: "ListUsers", tier: "go-authoritative", verified: true, check_types: [] }],
    },
  ],
};

function renderHome(manifest: CapabilityManifest = MANIFEST) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ConsoleProvider regions={SESSION.regions}>
        <HomePage session={SESSION} manifest={manifest} />
      </ConsoleProvider>
    </QueryClientProvider>,
  );
}

describe("M16 Modular Console Home Board", () => {
  beforeEach(() => {
    window.localStorage.clear();
    window.location.hash = "#home";
    vi.clearAllMocks();
    mockFetchPrefs.mockResolvedValue(DEFAULT_PREFS);
  });

  it("renders all 6 default board widgets with live BFF metrics", async () => {
    renderHome();

    expect(await screen.findByRole("heading", { name: /^Console Home$/i })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Add widgets/i })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Reset to default layout/i })).toBeInTheDocument();

    for (const title of [
      "Recently visited",
      "AWS Health",
      "Cost and usage",
      "Security",
      "Resource summary",
      "Explore AWS",
    ]) {
      expect(await screen.findByRole("heading", { name: new RegExp(`^${title}$`, "i") })).toBeInTheDocument();
    }

    expect(await screen.findByText(/\$42\.15/)).toBeInTheDocument();
    expect(screen.getByText(/82%/)).toBeInTheDocument();
    expect(screen.getByText(/CPU High alarm/i)).toBeInTheDocument();
  });

  it("opens Add widgets palette, adds a widget, persists home_layout, and resets to default layout", async () => {
    renderHome();

    await screen.findByRole("heading", { name: /^Recently visited$/i });

    fireEvent.click(screen.getByRole("button", { name: /Add widgets/i }));
    const dialog = await screen.findByRole("dialog", { name: /Add widgets/i });

    const addDeniedBtn = within(dialog).getByRole("button", { name: /Add Recent denied API calls/i });
    fireEvent.click(addDeniedBtn);

    await waitFor(
      () => {
        expect(mockSavePrefs).toHaveBeenCalledWith(
          expect.objectContaining({
            home_layout: expect.arrayContaining([expect.objectContaining({ id: "denied-events" })]),
          }),
        );
      },
      { timeout: 2000 },
    );

    expect(await screen.findByRole("heading", { name: /Recent denied API calls/i })).toBeInTheDocument();
    expect(await screen.findByText(/DeleteBucket/i)).toBeInTheDocument();

    // Close palette and reset to default layout.
    fireEvent.click(within(dialog).getByRole("button", { name: /Done/i }));
    fireEvent.click(screen.getByRole("button", { name: /Reset to default layout/i }));

    await waitFor(
      () => {
        expect(mockSavePrefs).toHaveBeenLastCalledWith(
          expect.objectContaining({
            home_layout: expect.arrayContaining([
              expect.objectContaining({ id: "recently-visited" }),
              expect.objectContaining({ id: "aws-health" }),
              expect.objectContaining({ id: "cost-and-usage" }),
              expect.objectContaining({ id: "security" }),
              expect.objectContaining({ id: "resource-summary" }),
              expect.objectContaining({ id: "explore-aws" }),
            ]),
          }),
        );
      },
      { timeout: 2000 },
    );
    await waitFor(() => {
      expect(screen.queryByRole("heading", { name: /Recent denied API calls/i })).not.toBeInTheDocument();
    });
  });

  it("filters All services directory using availableServices(manifest)", async () => {
    renderHome();

    const dirSection = await screen.findByTestId("all-services-directory");

    // Enabled services appear
    expect(within(dirSection).getByRole("link", { name: /^EC2$/i })).toBeInTheDocument();
    expect(within(dirSection).getByRole("link", { name: /^S3$/i })).toBeInTheDocument();
    expect(within(dirSection).getByRole("link", { name: /^IAM$/i })).toBeInTheDocument();

    // Disabled services (not in MANIFEST) do NOT appear
    expect(within(dirSection).queryByRole("link", { name: /^Glue$/i })).not.toBeInTheDocument();
    expect(within(dirSection).queryByRole("link", { name: /^Athena$/i })).not.toBeInTheDocument();
    expect(within(dirSection).queryByRole("link", { name: /^OpenSearch$/i })).not.toBeInTheDocument();
  });
});
