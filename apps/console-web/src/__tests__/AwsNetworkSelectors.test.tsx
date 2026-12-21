import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ConsoleProvider } from "../context/ConsoleContext";
import { MSKPage } from "../pages/MSKPage";
import { ECSPage } from "../pages/ECSPage";
import { EksCreateClusterWizard } from "../pages/eks/EksCreateClusterWizard";
import { Route53ResolverPanel } from "../components/Route53ResolverPanel";
import { NetworkFirewallPage } from "../pages/NetworkFirewallPage";
import { CloudMapPage } from "../pages/CloudMapPage";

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

const MOCK_VPC_OVERVIEW = {
  vpcs: [
    { id: "vpc-111", cidr_block: "10.0.0.0/16", state: "available", tags: { Name: "main-vpc" } },
  ],
  subnets: [
    { id: "subnet-aaa", vpc_id: "vpc-111", cidr_block: "10.0.1.0/24", availability_zone: "us-east-1a", map_public_ip_on_launch: true, tags: { Name: "pub-a" } },
    { id: "subnet-bbb", vpc_id: "vpc-111", cidr_block: "10.0.2.0/24", availability_zone: "us-east-1b", map_public_ip_on_launch: false, tags: { Name: "priv-b" } },
  ],
  security_groups: [
    { id: "sg-111", vpc_id: "vpc-111", name: "app-sg", description: "Application SG" },
  ],
  route_tables: [],
  internet_gateways: [],
  nat_gateways: [],
  elastic_ips: [],
  vpc_peerings: [],
  network_acls: [],
  vpc_endpoints: [],
};

describe("Unified AWS Network Selectors (VPC, Subnet, Security Group)", () => {
  beforeEach(() => {
    window.localStorage.clear();
    vi.restoreAllMocks();
  });

  it("MSKPage uses VPC & Subnets dropdowns (no comma-separated input) and submits selected SubnetIds", async () => {
    let createBody: { Serverless?: { VpcConfigs?: Array<{ SubnetIds?: string[] }>; ClientAuthentication?: { Sasl?: { Iam?: { Enabled?: boolean } } } } } | null = null;
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.includes("/api/console/preferences")) return jsonResp({});
      if (url.includes("/api/console/vpc/overview")) return jsonResp(MOCK_VPC_OVERVIEW);
      if (url.includes("/api/console/proxy")) {
        const req = JSON.parse(String(init?.body || "{}"));
        if (req.service === "kafka" && req.method === "POST") {
          createBody = JSON.parse(String(req.body || "{}"));
          return jsonResp({ ClusterArn: "arn:aws:kafka:us-east-1:111111111111:cluster/c1" });
        }
        return jsonResp({ ClusterInfoList: [] });
      }
      return jsonResp({});
    }));

    wrap(<MSKPage />, "#msk/clusters");
    fireEvent.click(await screen.findByRole("button", { name: "Create cluster" }));
    expect(await screen.findByText("Create MSK Serverless cluster")).toBeInTheDocument();
    expect(screen.queryByPlaceholderText("subnet-123,subnet-456")).not.toBeInTheDocument();
    expect(screen.queryByText(/comma-separated/i)).not.toBeInTheDocument();

    fireEvent.change(screen.getByPlaceholderText("events-msk"), { target: { value: "msk-dropdown" } });

    const subnetsTrigger = screen.getByRole("button", { name: /Subnets/i });
    fireEvent.mouseDown(subnetsTrigger);
    const opt1 = await screen.findByRole("option", { name: /subnet-aaa/i });
    fireEvent.mouseUp(opt1);
    fireEvent.click(opt1);
    const opt2 = await screen.findByRole("option", { name: /subnet-bbb/i });
    fireEvent.mouseUp(opt2);
    fireEvent.click(opt2);

    fireEvent.click(screen.getByRole("button", { name: "Create" }));
    await waitFor(() => expect(createBody).not.toBeNull());
    expect(createBody!.Serverless?.VpcConfigs?.[0]?.SubnetIds).toEqual(["subnet-aaa", "subnet-bbb"]);
    expect(createBody!.Serverless?.ClientAuthentication?.Sasl?.Iam?.Enabled).toBe(true);
  });

  it("ECSPage Create service and Run task use VPC, Subnets, and Security groups dropdowns", async () => {
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/api/console/preferences")) return jsonResp({});
      if (url.includes("/api/console/vpc/overview")) return jsonResp(MOCK_VPC_OVERVIEW);
      if (url.includes("/api/console/ecs/overview")) {
        return jsonResp({
          clusters: [{ clusterName: "c1", clusterArn: "arn:aws:ecs:us-east-1:111111111111:cluster/c1", status: "ACTIVE", runningTasksCount: 0, pendingTasksCount: 0, activeServicesCount: 0 }],
          task_definitions: [{ taskDefinitionArn: "arn:aws:ecs:us-east-1:111111111111:task-definition/web:1", family: "web", revision: 1, status: "ACTIVE", containerDefinitions: [{ name: "app", image: "nginx" }] }],
          families: ["web"],
          services: [],
          tasks: [],
        });
      }
      return jsonResp({});
    }));

    wrap(<ECSPage />, "#ecs/clusters/c1");
    fireEvent.click(await screen.findByRole("button", { name: "Create service" }));
    expect(await screen.findByText("Networking & load balancing")).toBeInTheDocument();
    expect(screen.queryByPlaceholderText("subnet-...")).not.toBeInTheDocument();
    expect(screen.queryByPlaceholderText("sg-...")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Subnets/i })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Security groups/i })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));

    fireEvent.click(await screen.findByRole("button", { name: "Run task" }));
    expect(await screen.findByRole("dialog", { name: "Run task" })).toBeInTheDocument();
    expect(screen.queryByPlaceholderText("subnet-...")).not.toBeInTheDocument();
    expect(screen.queryByPlaceholderText("sg-...")).not.toBeInTheDocument();
  });

  it("EksCreateClusterWizard always renders Subnets and Security groups dropdowns even when VPC list is empty", async () => {
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/api/console/preferences")) return jsonResp({});
      if (url.includes("/api/console/vpc/overview")) return jsonResp({ vpcs: [], subnets: [], security_groups: [] });
      if (url.includes("/api/console/iam/overview")) return jsonResp({ roles: [{ name: "eks-role", arn: "arn:aws:iam::111111111111:role/eks-role" }] });
      return jsonResp({});
    }));

    wrap(<EksCreateClusterWizard onCancel={() => {}} onCreated={() => {}} />, "#eks/clusters");
    fireEvent.change(await screen.findByPlaceholderText("demo-eks"), { target: { value: "demo-eks" } });
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("Networking")).toBeInTheDocument();
    expect(screen.queryByPlaceholderText("subnet-abc, subnet-def")).not.toBeInTheDocument();
    expect(screen.queryByText(/comma-separated/i)).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Subnets/i })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Security groups/i })).toBeInTheDocument();
  });

  it("Route53ResolverPanel, NetworkFirewallPage, and CloudMapPage use AWS network dropdowns", async () => {
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/api/console/preferences")) return jsonResp({});
      if (url.includes("/api/console/vpc/overview")) return jsonResp(MOCK_VPC_OVERVIEW);
      if (url.includes("/api/console/proxy")) return jsonResp({ ResolverEndpoints: [], ResolverRules: [], Firewalls: [], Namespaces: [], Services: [] });
      return jsonResp({});
    }));

    const r1 = wrap(<Route53ResolverPanel />, "#route53/resolver");
    fireEvent.click(await screen.findByRole("button", { name: /Create endpoint/i }));
    expect(await screen.findByRole("dialog", { name: "Create Resolver endpoint" })).toBeInTheDocument();
    expect(screen.queryByPlaceholderText("subnet-111")).not.toBeInTheDocument();
    expect(screen.queryByPlaceholderText("subnet-222")).not.toBeInTheDocument();
    expect(screen.queryByPlaceholderText("sg-12345")).not.toBeInTheDocument();
    r1.unmount();

    const r2 = wrap(<NetworkFirewallPage />, "#networkfirewall/firewalls");
    fireEvent.click((await screen.findAllByRole("button", { name: "Create firewall" }))[0]);
    expect(await screen.findByText("Firewall configuration")).toBeInTheDocument();
    expect(screen.queryByPlaceholderText("vpc-12345678")).not.toBeInTheDocument();
    r2.unmount();

    wrap(<CloudMapPage />, "#cloudmap/namespaces");
    fireEvent.click((await screen.findAllByRole("button", { name: "Create namespace" }))[0]);
    expect(await screen.findByText("Namespace configuration")).toBeInTheDocument();
    expect(screen.queryByPlaceholderText("vpc-12345678")).not.toBeInTheDocument();
  });
});
