import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ConsoleProvider, useConsole } from "../context/ConsoleContext";
import { VPCPage } from "../pages/VPCPage";
import { TransitGatewayPage } from "../pages/TransitGatewayPage";

function SplitPanelHost() {
  const { splitPanel, splitPanelOpen } = useConsole();
  if (!splitPanel || !splitPanelOpen) return null;
  return (
    <section data-testid="split-panel-host">
      <h3>{splitPanel.header}</h3>
      {splitPanel.content}
    </section>
  );
}

function wrap(ui: React.ReactElement, hash: string) {
  window.location.hash = hash;
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ConsoleProvider regions={["us-east-1"]}>
        {ui}
        <SplitPanelHost />
      </ConsoleProvider>
    </QueryClientProvider>,
  );
}

describe("M23b VPC & Transit Gateway AWS Console Fidelity", () => {
  let proxyCalls: Array<{ action?: string; body?: string }>;

  beforeEach(() => {
    window.localStorage.clear();
    proxyCalls = [];
    vi.restoreAllMocks();
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        const bodyText = typeof init?.body === "string" ? init.body : "";
        if (url.includes("/api/console/preferences")) {
          return new Response(JSON.stringify({}), { status: 200, headers: { "Content-Type": "application/json" } });
        }
        if (url.includes("/api/console/vpc/overview")) {
          return new Response(
            JSON.stringify({
              vpcs: [
                { id: "vpc-1", cidr_block: "10.0.0.0/16", state: "available", tags: { Name: "prod-vpc", env: "prod" } },
                { id: "vpc-2", cidr_block: "10.1.0.0/16", state: "available", tags: { Name: "dev-vpc", env: "dev" } },
              ],
              subnets: [
                { id: "sub-1", vpc_id: "vpc-1", cidr_block: "10.0.1.0/24", availability_zone: "us-east-1a", map_public_ip_on_launch: true },
              ],
              route_tables: [],
              internet_gateways: [],
              nat_gateways: [],
              elastic_ips: [],
              vpc_peerings: [],
              security_groups: [
                { id: "sg-1", vpc_id: "vpc-1", name: "web-sg", description: "web", ingress: [], egress: [] },
                { id: "sg-2", vpc_id: "vpc-1", name: "db-sg", description: "db", ingress: [], egress: [] },
              ],
              network_acls: [],
              vpc_endpoints: [],
              flow_logs: [],
            }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          );
        }
        if (url.includes("/api/console/tgw/overview")) {
          return new Response(
            JSON.stringify({
              transit_gateways: [
                { id: "tgw-1", state: "available", amazonSideAsn: 64512, description: "core-hub" },
                { id: "tgw-2", state: "available", amazonSideAsn: 64513, description: "edge-hub" },
              ],
              attachments: [
                { id: "tgw-attach-1", transitGatewayId: "tgw-1", vpcId: "vpc-1", subnetIds: ["sub-1"], state: "available" },
              ],
              route_tables: [
                { id: "tgw-rtb-1", transitGatewayId: "tgw-1", state: "available", defaultAssociation: true, defaultPropagation: true, routes: [] },
              ],
            }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          );
        }
        if (url.includes("/api/console/proxy")) {
          try {
            const parsed = JSON.parse(bodyText) as { action?: string };
            proxyCalls.push({ action: parsed.action, body: bodyText });
          } catch {
            // ignore
          }
          return new Response("<Response />", { status: 200 });
        }
        return new Response(JSON.stringify({}), { status: 200, headers: { "Content-Type": "application/json" } });
      }),
    );
  });

  it("supports multi-select bulk DeleteVpc with confirmation modal and copy buttons on VPCPage", async () => {
    const { container } = wrap(<VPCPage />, "#vpc/vpcs");
    expect(await screen.findByText("vpc-1")).toBeInTheDocument();
    expect(screen.getByText("vpc-2")).toBeInTheDocument();
    expect(container.querySelector('[aria-label="Copy VPC ID vpc-1"]')).toBeInTheDocument();

    fireEvent.click(screen.getByText("vpc-1").closest("tr")!.querySelector("input[type='checkbox']")!);
    fireEvent.click(screen.getByText("vpc-2").closest("tr")!.querySelector("input[type='checkbox']")!);
    expect(screen.getAllByText("(2/2)").length).toBeGreaterThanOrEqual(1);

    fireEvent.click(screen.getAllByRole("button", { name: "Actions" })[0]);
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete VPC" }));

    const dialog = await screen.findByRole("dialog", { name: "Delete VPCs" });
    fireEvent.change(within(dialog).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));

    await waitFor(() => {
      const deletes = proxyCalls.filter((c) => c.action === "DeleteVpc");
      expect(deletes.length).toBe(2);
    });
  });

  it("supports multi-select and AwsConfirmDeleteModal on Security Groups", async () => {
    wrap(<VPCPage />, "#vpc/security-groups");
    expect(await screen.findByText("sg-1")).toBeInTheDocument();

    fireEvent.click(screen.getByText("sg-1").closest("tr")!.querySelector("input[type='checkbox']")!);
    fireEvent.click(screen.getAllByRole("button", { name: "Actions" })[0]);
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete security groups" }));

    const dialog = await screen.findByRole("dialog", { name: "Delete security groups" });
    fireEvent.change(within(dialog).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));

    await waitFor(() => {
      expect(proxyCalls.some((c) => c.action === "DeleteSecurityGroup" && c.body?.includes("sg-1"))).toBe(true);
    });
  });

  it("supports multi-select bulk delete confirmation on Transit Gateway", async () => {
    wrap(<TransitGatewayPage />, "#transitgateway/gateways");
    expect(await screen.findByText("tgw-1")).toBeInTheDocument();

    fireEvent.click(screen.getByText("tgw-1").closest("tr")!.querySelector("input[type='checkbox']")!);
    fireEvent.click(screen.getByText("tgw-2").closest("tr")!.querySelector("input[type='checkbox']")!);
    expect(screen.getAllByText("(2/2)").length).toBeGreaterThanOrEqual(1);

    fireEvent.click(screen.getAllByRole("button", { name: "Actions" })[0]);
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete transit gateway" }));

    const dialog = await screen.findByRole("dialog", { name: "Delete transit gateways" });
    fireEvent.change(within(dialog).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));

    await waitFor(() => {
      const deletes = proxyCalls.filter((c) => c.action === "DeleteTransitGateway");
      expect(deletes.length).toBe(2);
    });
  });
});
