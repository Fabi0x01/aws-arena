import { fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ConsoleProvider } from "../context/ConsoleContext";
import { ECSPage } from "../pages/ECSPage";
import { ECRPage } from "../pages/ECRPage";
import { LoadBalancersPage } from "../pages/LoadBalancersPage";
import { AutoScalingPage } from "../pages/AutoScalingPage";
import { TransitGatewayPage } from "../pages/TransitGatewayPage";
import { BatchPage } from "../pages/BatchPage";

function wrap(ui: React.ReactElement, hash: string) {
  window.location.hash = hash;
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ConsoleProvider regions={["us-east-1"]}>{ui}</ConsoleProvider>
    </QueryClientProvider>,
  );
}

function jsonResp(data: unknown, status = 200) {
  return new Response(JSON.stringify(data), { status, headers: { "Content-Type": "application/json" } });
}

describe("M33 Compute, Containers & Networking Full-Page Create Flows", () => {
  beforeEach(() => {
    window.localStorage.clear();
    vi.restoreAllMocks();
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.includes("/api/console/preferences")) return jsonResp({});
        if (url.includes("/api/console/ecs/overview")) return jsonResp({ clusters: [], services: [], tasks: [], task_definitions: [], families: [] });
        if (url.includes("/api/console/ecr/overview")) return jsonResp({ repositories: [], images: {}, policies: {}, lifecycle_policies: {}, tags: {} });
        if (url.includes("/api/console/elbv2/overview")) return jsonResp({ load_balancers: [], target_groups: [] });
        if (url.includes("/api/console/autoscaling/overview")) return jsonResp({ groups: [], launch_templates: [], policies: [], activities: [] });
        if (url.includes("/api/console/tgw/overview")) return jsonResp({ transit_gateways: [], attachments: [], route_tables: [] });
        if (url.includes("/api/console/vpc/overview")) return jsonResp({ vpcs: [], subnets: [], security_groups: [], route_tables: [] });
        return jsonResp({});
      }),
    );
  });

  it("renders full-page AwsCreatePage forms for ECS, ECR, ELBv2, AutoScaling, TransitGateway, and Batch", async () => {
    const r1 = wrap(<ECSPage />, "#ecs/clusters");
    fireEvent.click((await screen.findAllByRole("button", { name: "Create cluster" }))[0]);
    expect(await screen.findByText("Cluster configuration")).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    r1.unmount();

    const r2 = wrap(<ECRPage />, "#ecr/repositories");
    fireEvent.click((await screen.findAllByRole("button", { name: "Create repository" }))[0]);
    expect(await screen.findByText("Image scan settings")).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    r2.unmount();

    const r3 = wrap(<LoadBalancersPage />, "#elbv2/load-balancers");
    fireEvent.click((await screen.findAllByRole("button", { name: "Create load balancer" }))[0]);
    expect(await screen.findByText("Load balancer type")).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    r3.unmount();

    const r4 = wrap(<AutoScalingPage />, "#autoscaling/groups");
    fireEvent.click((await screen.findAllByRole("button", { name: "Create Auto Scaling group" }))[0]);
    expect(await screen.findByText("Choose launch template")).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    r4.unmount();

    const r5 = wrap(<TransitGatewayPage />, "#transitgateway/gateways");
    fireEvent.click((await screen.findAllByRole("button", { name: "Create transit gateway" }))[0]);
    expect(await screen.findByText("Transit gateway configuration")).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    r5.unmount();

    wrap(<BatchPage />, "#batch/compute-environments");
    fireEvent.click((await screen.findAllByRole("button", { name: "Create compute environment" }))[0]);
    expect(await screen.findByText("Compute environment configuration")).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });
});
