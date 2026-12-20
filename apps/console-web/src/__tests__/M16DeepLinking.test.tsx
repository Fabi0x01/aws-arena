import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import Table from "@cloudscape-design/components/table";
import { AwsTopHeader } from "../components/AwsTopHeader";
import { useResourceCollection } from "../components/ResourceTable";
import {
  ConsoleProvider,
  formatHashRoute,
  parseHashRoute,
  useConsole,
} from "../context/ConsoleContext";
import { EC2Page } from "../pages/EC2Page";
import { CloudFormationPage } from "../pages/CloudFormationPage";
import type { CapabilityManifest } from "../capabilities";
import type { SessionInfo } from "../api";

function RouteInspector() {
  const { route, activeRegion, setActiveRegion, recentlyVisited, splitPanel, splitPanelOpen, setSplitPanelOpen } = useConsole();
  return (
    <div>
      <span data-testid="route-json">{JSON.stringify(route)}</span>
      <span data-testid="active-region">{activeRegion}</span>
      <span data-testid="recent">{recentlyVisited.join(",")}</span>
      <span data-testid="split-header">{splitPanel?.header ?? ""}</span>
      <span data-testid="split-open">{String(splitPanelOpen)}</span>
      <button type="button" onClick={() => setSplitPanelOpen(false)}>
        Close split panel
      </button>
      <button type="button" onClick={() => setActiveRegion("ap-southeast-1")}>
        Switch to ap-southeast-1
      </button>
    </div>
  );
}

function PrefsTableHarness() {
  const items = [
    { id: "i-1", name: "alpha", state: "running" },
    { id: "i-2", name: "beta", state: "stopped" },
  ];
  const columnDefinitions = [
    { id: "id", header: "Instance ID", cell: (it: (typeof items)[number]) => it.id },
    { id: "name", header: "Name", cell: (it: (typeof items)[number]) => it.name },
    { id: "state", header: "State", cell: (it: (typeof items)[number]) => it.state },
  ];
  const col = useResourceCollection({
    items,
    filterText: (it) => `${it.id} ${it.name} ${it.state}`,
    columnDefinitions,
  });
  return (
    <Table
      items={col.pageItems}
      columnDefinitions={columnDefinitions}
      preferences={col.preferencesControl()}
      wrapLines={col.wrapLines}
      stripedRows={col.stripedRows}
      visibleColumns={col.visibleContent}
    />
  );
}

const TEST_SESSION: SessionInfo = {
  session_id: "sess-test-1",
  air_gapped: false,
  account_id: "111111111111",
  management_account_id: "111111111111",
  principal_arn: "arn:aws:iam::111111111111:user/console-user",
  regions: ["us-east-1", "eu-west-1", "ap-southeast-1"],
  expires_at: new Date(Date.now() + 60 * 60 * 1000).toISOString(),
  cli_env: "export AWS_DEFAULT_REGION=us-east-1",
  accounts: [],
};

const TEST_MANIFEST: CapabilityManifest = {
  version: 1,
  services: ["ec2", "vpc", "s3", "iam", "lambda"].map((id) => ({
    id,
    display_name: id.toUpperCase(),
    tier: "core",
    operations: [{ name: "Describe", tier: "core", verified: true, check_types: [] }],
  })),
};

function stubDefaultFetch(extra?: (url: string, init?: RequestInit) => Response | null) {
  const fn = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    const custom = extra?.(url, init);
    if (custom) return custom;
    if (url.includes("/api/console/preferences")) {
      return new Response(
        JSON.stringify({
          theme_mode: "light",
          density_mode: "comfortable",
          favorites: ["ec2", "vpc", "s3"],
          favorites_display: "icon-and-text",
          favorites_size: "small",
          recently_visited: ["iam", "s3"],
          account_colors: { "111111111111": "teal" },
          home_layout: [{ id: "recently-visited", columnSpan: 2, rowSpan: 3 }],
          hidden_regions: [],
          default_region: "us-east-1",
          role_history: [],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }
    if (url.includes("/api/console/home-widgets")) {
      return new Response(
        JSON.stringify({ health: { open_issues: 0, items: [] }, security: { failed_controls: 0 }, alarms: { alarm: 0 }, denied_events: [] }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }
    return new Response(JSON.stringify({}), { status: 200, headers: { "Content-Type": "application/json" } });
  });
  vi.stubGlobal("fetch", fn);
  return fn;
}

describe("M16 deep linking, URL region sync, and rich table preferences", () => {
  beforeEach(() => {
    window.localStorage.clear();
    window.history.replaceState(null, "", "/");
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    window.history.replaceState(null, "", "/");
  });

  it("parses and formats hash routes with optional ?region= query while keeping settings routes compatible", () => {
    expect(parseHashRoute("#ec2/instances/i-0abc123?region=eu-west-1")).toEqual({
      service: "ec2",
      view: "instances",
      resourceId: "i-0abc123",
    });
    expect(parseHashRoute("#settings/user")).toEqual({ service: "settings", view: "user" });
    expect(parseHashRoute("#settings/account?region=eu-west-1")).toEqual({
      service: "settings",
      view: "account",
    });
    expect(formatHashRoute({ service: "ec2", view: "instances", resourceId: "i-0abc123" })).toBe(
      "#ec2/instances/i-0abc123",
    );
    expect(
      formatHashRoute({ service: "ec2", view: "instances", resourceId: "i-0abc123" }, "eu-west-1"),
    ).toBe("#ec2/instances/i-0abc123?region=eu-west-1");
  });

  it("initializes activeRegion, route, and recentlyVisited from URL search and hash on load", async () => {
    stubDefaultFetch();
    window.history.replaceState(null, "", "/?region=eu-west-1#ec2/instances/i-0abc123");

    render(
      <ConsoleProvider regions={["us-east-1", "eu-west-1", "ap-southeast-1"]}>
        <RouteInspector />
      </ConsoleProvider>,
    );

    expect(screen.getByTestId("active-region")).toHaveTextContent("eu-west-1");
    expect(JSON.parse(screen.getByTestId("route-json").textContent || "{}")).toEqual({
      service: "ec2",
      view: "instances",
      resourceId: "i-0abc123",
    });
    expect(screen.getByTestId("recent").textContent?.split(",")[0]).toBe("ec2");

    await waitFor(() => {
      expect(screen.getByTestId("recent").textContent?.split(",")[0]).toBe("ec2");
    });
  });

  it("syncs activeRegion to URL ?region= via replaceState without triggering hashchange", () => {
    stubDefaultFetch();
    window.history.replaceState(null, "", "/?region=eu-west-1#ec2/instances/i-0abc123?region=eu-west-1");
    const hashHandler = vi.fn();
    window.addEventListener("hashchange", hashHandler);

    render(
      <ConsoleProvider regions={["us-east-1", "eu-west-1", "ap-southeast-1"]}>
        <RouteInspector />
      </ConsoleProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "Switch to ap-southeast-1" }));

    expect(screen.getByTestId("active-region")).toHaveTextContent("ap-southeast-1");
    expect(window.location.search).toBe("?region=ap-southeast-1");
    expect(window.location.hash).toBe("#ec2/instances/i-0abc123?region=ap-southeast-1");
    expect(hashHandler).not.toHaveBeenCalled();

    window.removeEventListener("hashchange", hashHandler);
  });

  it("updates route and prepends service to recentlyVisited on hashchange (skipping home/settings)", async () => {
    stubDefaultFetch();
    window.history.replaceState(null, "", "/#home");

    render(
      <ConsoleProvider regions={["us-east-1", "eu-west-1"]}>
        <RouteInspector />
      </ConsoleProvider>,
    );

    window.location.hash = "#vpc/subnets/subnet-999";
    fireEvent(window, new HashChangeEvent("hashchange"));

    await waitFor(() => {
      expect(JSON.parse(screen.getByTestId("route-json").textContent || "{}")).toEqual({
        service: "vpc",
        view: "subnets",
        resourceId: "subnet-999",
      });
      expect(screen.getByTestId("recent").textContent?.split(",")[0]).toBe("vpc");
    });

    window.location.hash = "#settings/user";
    fireEvent(window, new HashChangeEvent("hashchange"));

    await waitFor(() => {
      expect(JSON.parse(screen.getByTestId("route-json").textContent || "{}")).toEqual({
        service: "settings",
        view: "user",
      });
      expect(screen.getByTestId("recent").textContent?.split(",")).not.toContain("settings");
      expect(screen.getByTestId("recent").textContent?.split(",")).not.toContain("home");
    });
  });

  it("passes resourceId when clicking EC2 and S3 live-search results in AwsTopHeader", async () => {
    stubDefaultFetch((url) => {
      if (url.includes("/api/console/search")) {
        return new Response(
          JSON.stringify({
            items: [
              {
                service: "ec2",
                resource_type: "instance",
                view: "instances",
                id: "i-0abc123",
                name: "web-1",
                detail: "running",
              },
              {
                service: "s3",
                resource_type: "bucket",
                view: "buckets",
                id: "bucket-arn",
                name: "my-assets-bucket",
                detail: "us-east-1",
              },
            ],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      return null;
    });
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });

    render(
      <QueryClientProvider client={qc}>
        <ConsoleProvider regions={["us-east-1", "eu-west-1"]}>
          <AwsTopHeader
            session={TEST_SESSION}
            manifest={TEST_MANIFEST}
            onRoleChanged={() => {}}
            onOpenSwitchRole={() => {}}
            onOpenCloudShell={() => {}}
          />
          <RouteInspector />
        </ConsoleProvider>
      </QueryClientProvider>,
    );

    const searchInput = screen.getByLabelText("Search for services, features, and resources");
    fireEvent.focus(searchInput);
    fireEvent.change(searchInput, { target: { value: "web" } });

    const ec2Result = await screen.findByText("web-1");
    fireEvent.click(ec2Result);

    await waitFor(() => {
      expect(window.location.hash).toBe("#ec2/instances/i-0abc123");
      expect(JSON.parse(screen.getByTestId("route-json").textContent || "{}")).toEqual({
        service: "ec2",
        view: "instances",
        resourceId: "i-0abc123",
      });
    });

    fireEvent.focus(searchInput);
    fireEvent.change(searchInput, { target: { value: "assets" } });
    const s3Result = await screen.findByText("my-assets-bucket");
    fireEvent.click(s3Result);

    await waitFor(() => {
      expect(window.location.hash).toBe("#s3/buckets/my-assets-bucket");
    });
  });

  it("renders CollectionPreferences with page size, wrap lines, striped rows, and visible columns options", async () => {
    render(<PrefsTableHarness />);
    const prefsBtn = screen.getByRole("button", { name: "Preferences" });
    fireEvent.click(prefsBtn);

    expect(await screen.findByText("Page size")).toBeInTheDocument();
    expect(screen.getByText("Wrap lines")).toBeInTheDocument();
    expect(screen.getByText("Striped rows")).toBeInTheDocument();
    expect(screen.getByText("Select visible columns")).toBeInTheDocument();
  });

  it("auto-selects EC2 instance and opens SplitPanel when loaded with route.resourceId", async () => {
    stubDefaultFetch((url) => {
      if (url.includes("/api/console/ec2/instances")) {
        return new Response(
          JSON.stringify({
            instances: [
              {
                id: "i-0abc123",
                instance_type: "t3.micro",
                state: "running",
                private_ip: "10.0.1.10",
                vpc_id: "vpc-1",
                subnet_id: "subnet-1",
                security_groups: [],
                tags: { Name: "web-primary" },
              },
            ],
            volumes: [],
            snapshots: [],
            key_pairs: [],
            images: [],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.includes("/api/console/vpc/overview")) {
        return new Response(JSON.stringify({ vpcs: [], subnets: [], security_groups: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/api/console/iam/overview")) {
        return new Response(JSON.stringify({ instance_profiles: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return null;
    });
    window.history.replaceState(null, "", "/?region=us-east-1#ec2/instances/i-0abc123");
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });

    render(
      <QueryClientProvider client={qc}>
        <ConsoleProvider regions={["us-east-1", "eu-west-1"]}>
          <EC2Page onConnect={() => {}} />
          <RouteInspector />
        </ConsoleProvider>
      </QueryClientProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("split-header")).toHaveTextContent("web-primary — i-0abc123");
    });
  });

  it("opens CloudFormation SplitPanel one-shot on deep link and keeps it closed across refetches", async () => {
    let stackStatus = "CREATE_COMPLETE";
    stubDefaultFetch((url) => {
      if (url.includes("/api/console/cloudformation/overview")) {
        return new Response(
          JSON.stringify({
            stacks: [
              {
                StackName: "core-net",
                StackId: "arn:aws:cloudformation:us-east-1:111111111111:stack/core-net/1",
                StackStatus: stackStatus,
                Description: "Core VPC stack",
              },
            ],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.includes("/api/console/cloudformation/stack")) {
        return new Response(
          JSON.stringify({
            stack: {
              StackName: "core-net",
              StackId: "arn:aws:cloudformation:us-east-1:111111111111:stack/core-net/1",
              StackStatus: stackStatus,
            },
            resources: [],
            events: [],
            template_body: "{}",
            change_sets: [],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.includes("/api/console/iam/overview")) {
        return new Response(JSON.stringify({ roles: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return null;
    });
    window.history.replaceState(null, "", "/?region=us-east-1#cloudformation/stacks/core-net");
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });

    render(
      <QueryClientProvider client={qc}>
        <ConsoleProvider regions={["us-east-1", "eu-west-1"]}>
          <CloudFormationPage />
          <RouteInspector />
        </ConsoleProvider>
      </QueryClientProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("split-header")).toHaveTextContent("core-net");
      expect(screen.getByTestId("split-open")).toHaveTextContent("true");
    });

    fireEvent.click(screen.getByRole("button", { name: "Close split panel" }));
    await waitFor(() => {
      expect(screen.getByTestId("split-open")).toHaveTextContent("false");
    });

    // Trigger refetch with updated stack status; panel must remain closed.
    stackStatus = "UPDATE_COMPLETE";
    await qc.invalidateQueries({ queryKey: ["cfn-overview"] });
    await qc.invalidateQueries({ queryKey: ["cfn-stack"] });

    await waitFor(() => {
      expect(screen.getByText("UPDATE_COMPLETE")).toBeInTheDocument();
    });
    expect(screen.getByTestId("split-open")).toHaveTextContent("false");
  });
});
