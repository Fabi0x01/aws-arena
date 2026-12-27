import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ConsoleProvider } from "../context/ConsoleContext";
import { CloudWatchDashboardCanvas } from "../components/CloudWatchDashboardCanvas";
import { VpcResourceMap } from "../components/VpcResourceMap";
import { CloudWatchPage } from "../pages/CloudWatchPage";
import { VPCPage } from "../pages/VPCPage";

function wrap(ui: React.ReactElement, hash = "#vpc/vpcs") {
  window.location.hash = hash;
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ConsoleProvider regions={["us-east-1", "us-west-2"]}>{ui}</ConsoleProvider>
    </QueryClientProvider>,
  );
}

describe("M16 Visual Widgets: CloudWatch Dashboards, VPC Resource Map & VPC-and-more", () => {
  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  beforeEach(() => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        const bodyText = typeof init?.body === "string" ? init.body : "";
        const json = (data: unknown) => ({
          ok: true,
          status: 200,
          headers: new Headers({ "Content-Type": "application/json" }),
          json: async () => data,
          text: async () => JSON.stringify(data),
        });
        const xml = (data: string) => ({
          ok: true,
          status: 200,
          headers: new Headers({ "Content-Type": "application/xml" }),
          json: async () => ({}),
          text: async () => data,
        });

        if (url.includes("/api/console/cloudwatch/overview")) {
          return json({
            log_groups: [],
            metrics: [],
            alarms: [],
            dashboards: [{ DashboardName: "ops-dash", Size: 120 }],
            errors: {},
          });
        }
        if (url.includes("/api/console/cloudwatch/dashboard")) {
          return json({
            DashboardName: "ops-dash",
            DashboardBody: JSON.stringify({
              widgets: [
                {
                  type: "text",
                  x: 0,
                  y: 0,
                  width: 12,
                  height: 4,
                  properties: { markdown: "## Live Ops Notes" },
                },
              ],
            }),
          });
        }
        if (url.includes("/api/console/cloudwatch/metric-stats")) {
          return json({
            label: "Requests",
            stat: "Average",
            datapoints: [
              { Timestamp: "2026-12-20T08:00:00Z", Average: 12 },
              { Timestamp: "2026-12-20T08:05:00Z", Average: 24 },
            ],
          });
        }
        if (url.includes("/api/console/tgw/overview")) {
          return json({ transit_gateways: [], attachments: [], route_tables: [], errors: {} });
        }
        if (url.includes("/api/console/vpc/overview")) {
          return json({
            vpcs: [{ id: "vpc-existing", cidr_block: "10.9.0.0/16", state: "available" }],
            subnets: [
              { id: "sub-other-1", vpc_id: "vpc-existing", cidr_block: "10.9.1.0/24", availability_zone: "us-east-1a" },
            ],
            route_tables: [],
            internet_gateways: [],
            nat_gateways: [],
            elastic_ips: [],
            vpc_peerings: [],
            security_groups: [],
            network_acls: [],
            vpc_endpoints: [],
            flow_logs: [],
          });
        }
        if (url.includes("/api/console/proxy") && bodyText) {
          let action = "";
          try {
            const parsed = JSON.parse(bodyText) as { action?: string };
            action = parsed.action || "";
          } catch {
            // fallback
          }
          if (action === "CreateVpc") {
            return xml("<CreateVpcResponse><vpc><vpcId>vpc-new-1</vpcId></vpc></CreateVpcResponse>");
          }
          if (action === "CreateSubnet") {
            return xml("<CreateSubnetResponse><subnet><subnetId>sub-new-1</subnetId></subnet></CreateSubnetResponse>");
          }
          if (action === "CreateInternetGateway") {
            return xml("<CreateInternetGatewayResponse><internetGateway><internetGatewayId>igw-new-1</internetGatewayId></internetGateway></CreateInternetGatewayResponse>");
          }
          if (action === "CreateRouteTable") {
            return xml("<CreateRouteTableResponse><routeTable><routeTableId>rtb-new-1</routeTableId></routeTable></CreateRouteTableResponse>");
          }
          if (action === "CreateNatGateway") {
            return xml("<CreateNatGatewayResponse><natGateway><natGatewayId>nat-new-1</natGatewayId></natGateway></CreateNatGatewayResponse>");
          }
          return xml("<Response><return>true</return></Response>");
        }
        return json({});
      }),
    );
  });

  it("CloudWatchDashboardCanvas renders metric & text widgets from valid JSON and alerts on malformed bodies", async () => {
    const validBody = JSON.stringify({
      widgets: [
        {
          type: "metric",
          x: 0,
          y: 0,
          width: 12,
          height: 6,
          properties: {
            title: "API Requests",
            region: "us-east-1",
            metrics: [["Arena/App", "Requests"]],
          },
        },
        {
          type: "text",
          x: 12,
          y: 0,
          width: 12,
          height: 6,
          properties: {
            markdown: "## Service Runbook\nCheck alarms when latency rises.",
          },
        },
      ],
    });

    const { rerender } = render(
      <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
        <CloudWatchDashboardCanvas dashboardName="ops-dash" bodyJson={validBody} region="us-east-1" />
      </QueryClientProvider>,
    );

    expect(await screen.findByText("API Requests")).toBeTruthy();
    expect(screen.getByText("Service Runbook")).toBeTruthy();
    expect(screen.getByText(/Check alarms when latency rises/)).toBeTruthy();

    // Malformed JSON shows error Alert without crashing
    rerender(
      <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
        <CloudWatchDashboardCanvas dashboardName="ops-dash" bodyJson="{broken" region="us-east-1" />
      </QueryClientProvider>,
    );
    expect(await screen.findByText(/Invalid dashboard JSON/i)).toBeTruthy();

    // Metric widget missing properties.metrics shows error Alert without crashing
    const missingMetrics = JSON.stringify({
      widgets: [{ type: "metric", x: 0, y: 0, width: 12, height: 6, properties: { title: "Broken Chart" } }],
    });
    rerender(
      <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
        <CloudWatchDashboardCanvas dashboardName="ops-dash" bodyJson={missingMetrics} region="us-east-1" />
      </QueryClientProvider>,
    );
    expect(await screen.findByText(/properties\.metrics/i)).toBeTruthy();

    // Unknown widget type shows warning Alert without crashing
    const unknownWidget = JSON.stringify({
      widgets: [{ type: "unknown-kind", x: 0, y: 0, width: 12, height: 6, properties: {} }],
    });
    rerender(
      <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
        <CloudWatchDashboardCanvas dashboardName="ops-dash" bodyJson={unknownWidget} region="us-east-1" />
      </QueryClientProvider>,
    );
    expect(await screen.findByText(/Unsupported widget type/i)).toBeTruthy();
  });

  it("VpcResourceMap applies green/blue subnet classes, solid/dotted edges, legend, and renders TGW attachments", () => {
    const { container } = render(
      <VpcResourceMap
        vpc={{ id: "vpc-1", cidr_block: "10.0.0.0/16", state: "available" }}
        subnets={[
          { id: "sub-pub", vpc_id: "vpc-1", cidr_block: "10.0.0.0/24", availability_zone: "us-east-1a", tags: { Name: "Pub" } },
          { id: "sub-priv", vpc_id: "vpc-1", cidr_block: "10.0.128.0/24", availability_zone: "us-east-1a", tags: { Name: "Priv" } },
        ]}
        routeTables={[
          {
            id: "rtb-pub",
            vpc_id: "vpc-1",
            is_main: false,
            subnet_ids: ["sub-pub"],
            routes: [{ destination_cidr_block: "0.0.0.0/0", gateway_id: "igw-1" }],
          },
          {
            id: "rtb-priv",
            vpc_id: "vpc-1",
            is_main: true,
            subnet_ids: ["sub-priv"],
            routes: [{ destination_cidr_block: "10.1.0.0/16", transit_gateway_id: "tgw-123" }],
          },
        ]}
        igws={[{ id: "igw-1", vpc_id: "vpc-1" }]}
        nats={[]}
        vpces={[]}
        peerings={[]}
        transitGateways={[{ id: "tgw-123", state: "available", description: "Core hub" }]}
        tgwAttachments={[
          { id: "tgw-attach-1", transitGatewayId: "tgw-123", vpcId: "vpc-1", state: "available", subnetIds: ["sub-priv"] },
        ]}
      />,
    );

    const pubNode = screen.getByText("Pub").closest("button")!;
    const privNode = screen.getByText("Priv").closest("button")!;
    expect(pubNode.className).toContain("vpc-map-subnet-public");
    expect(privNode.className).toContain("vpc-map-subnet-private");

    const solidEdges = container.querySelectorAll("path.vpc-map-edge-solid");
    const dottedEdges = container.querySelectorAll("path.vpc-map-edge-dotted");
    expect(solidEdges.length).toBeGreaterThanOrEqual(4); // 2 VPC->Subnet + 2 Subnet->RTB
    expect(dottedEdges.length).toBeGreaterThanOrEqual(2); // RTB->IGW + RTB->TGW
    expect(dottedEdges[0].getAttribute("stroke-dasharray")).toBe("5 4");

    expect(screen.getByText("tgw-123")).toBeTruthy();
  });

  it("VPCPage Create VPC modal toggles VPC and more, previews topology, and orchestrates EC2 actions in order", async () => {
    const calledActions: string[] = [];
    const baseFetch = globalThis.fetch as (input: RequestInfo | URL, init?: RequestInit) => Promise<Response>;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const bodyText = typeof init?.body === "string" ? init.body : "";
        if (String(input).includes("/api/console/proxy") && bodyText) {
          try {
            const parsed = JSON.parse(bodyText) as { action?: string };
            if (parsed.action) calledActions.push(parsed.action);
          } catch {
            // ignore
          }
        }
        return baseFetch(input, init);
      }),
    );

    wrap(<VPCPage />, "#vpc/vpcs");
    await waitFor(() => expect(screen.getAllByRole("button", { name: "Create VPC" }).length).toBeGreaterThanOrEqual(1));
    fireEvent.click(screen.getAllByRole("button", { name: "Create VPC" })[0]);

    const vpcAndMoreTile = await screen.findByText("VPC and more");
    fireEvent.click(vpcAndMoreTile);

    // Live resource map preview should appear inside modal
    expect(await screen.findByLabelText(/VPC resource map for/i)).toBeTruthy();

    // Submit the Create VPC modal footer button
    const createButtons = screen.getAllByRole("button", { name: "Create VPC" });
    fireEvent.click(createButtons[createButtons.length - 1]);

    await waitFor(() => {
      expect(calledActions).toContain("CreateVpc");
      expect(calledActions).toContain("CreateSubnet");
      expect(calledActions).toContain("CreateInternetGateway");
      expect(calledActions).toContain("AttachInternetGateway");
      expect(calledActions).toContain("CreateRoute");
    });

    const idxVpc = calledActions.indexOf("CreateVpc");
    const idxSub = calledActions.indexOf("CreateSubnet");
    const idxIgw = calledActions.indexOf("CreateInternetGateway");
    const idxAttach = calledActions.indexOf("AttachInternetGateway");
    const idxRoute = calledActions.indexOf("CreateRoute");
    expect(idxVpc).toBeLessThan(idxSub);
    expect(idxSub).toBeLessThan(idxIgw);
    expect(idxIgw).toBeLessThan(idxAttach);
    expect(idxAttach).toBeLessThan(idxRoute);
  });

  it("CloudWatchPage dashboards view renders CloudWatchDashboardCanvas with Edit JSON toggle", async () => {
    wrap(<CloudWatchPage />, "#cloudwatch/dashboards");
    await waitFor(() => expect(screen.getByText("ops-dash")).toBeTruthy());
    fireEvent.click(screen.getByText("ops-dash"));

    expect(await screen.findByText("Live Ops Notes")).toBeTruthy();
    expect(await screen.findByRole("button", { name: "Edit JSON" })).toBeTruthy();
  });

  it("CloudWatchPage dashboards view keeps edit mode and JSON draft intact when PutDashboard fails", async () => {
    let putCalled = false;
    const baseFetch = globalThis.fetch as (input: RequestInfo | URL, init?: RequestInit) => Promise<Response>;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const bodyText = typeof init?.body === "string" ? init.body : "";
        if (String(input).includes("/api/console/proxy") && bodyText.includes("PutDashboard")) {
          putCalled = true;
          return {
            ok: false,
            status: 500,
            headers: new Headers({ "Content-Type": "application/json" }),
            json: async () => ({ message: "PutDashboard backend error" }),
            text: async () => JSON.stringify({ message: "PutDashboard backend error" }),
          };
        }
        return baseFetch(input, init);
      }),
    );

    wrap(<CloudWatchPage />, "#cloudwatch/dashboards");
    await waitFor(() => expect(screen.getByText("ops-dash")).toBeTruthy());
    fireEvent.click(screen.getByText("ops-dash"));

    expect(await screen.findByText("Live Ops Notes")).toBeTruthy();
    fireEvent.click(await screen.findByRole("button", { name: "Edit JSON" }));

    const editor = (await screen.findByLabelText("Dashboard body JSON editor")) as HTMLTextAreaElement;
    const modifiedDraft = '{"widgets":[{"type":"text","width":12,"height":4,"properties":{"markdown":"Unsaved draft"}}]}';
    fireEvent.change(editor, { target: { value: modifiedDraft } });
    fireEvent.click(screen.getByRole("button", { name: "Save JSON" }));

    await waitFor(() => expect(putCalled).toBe(true));
    // Wait a tick for the rejected save promise to settle and confirm edit mode stays open
    await waitFor(() => {
      const saveBtn = screen.getByRole("button", { name: "Save JSON" });
      expect(saveBtn.hasAttribute("disabled")).toBe(false);
    });
    const stillOpen = screen.getByLabelText("Dashboard body JSON editor") as HTMLTextAreaElement;
    expect(stillOpen.value).toBe(modifiedDraft);
    expect(screen.getByRole("button", { name: "Visual view" })).toBeTruthy();
  });

  it("VPCPage NAT gateway modal lists subnets without leaking assocSubModal filter", async () => {
    wrap(<VPCPage />, "#vpc/nats");
    await waitFor(() => expect(screen.getAllByRole("button", { name: "Create NAT gateway" }).length).toBeGreaterThanOrEqual(1));
    fireEvent.click(screen.getAllByRole("button", { name: "Create NAT gateway" })[0]);

    expect(await screen.findByText("VPC filter (optional)")).toBeTruthy();
    expect(await screen.findByText(/sub-other-1/)).toBeTruthy();
  });
});
