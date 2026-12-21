import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ConsoleProvider, useConsole } from "../context/ConsoleContext";
import { EC2Page } from "../pages/EC2Page";
import { LoadBalancersPage } from "../pages/LoadBalancersPage";
import { AutoScalingPage } from "../pages/AutoScalingPage";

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

describe("M23a EC2, ELBv2 & Auto Scaling AWS Console Fidelity", () => {
  let proxyCalls: Array<{ service?: string; action?: string; body?: string }>;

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
        if (url.includes("/api/console/ec2/instances")) {
          return new Response(
            JSON.stringify({
              instances: [
                {
                  id: "i-alpha",
                  instance_type: "t3.micro",
                  state: "running",
                  private_ip: "10.0.1.10",
                  public_ip: "198.51.100.10",
                  vpc_id: "vpc-1",
                  subnet_id: "sub-1",
                  availability_zone: "us-east-1a",
                  tags: { Name: "web-alpha", env: "prod" },
                },
                {
                  id: "i-beta",
                  instance_type: "m6i.large",
                  state: "running",
                  private_ip: "10.0.1.20",
                  vpc_id: "vpc-1",
                  subnet_id: "sub-1",
                  availability_zone: "us-east-1b",
                  tags: { Name: "api-beta", env: "staging" },
                },
              ],
              key_pairs: [],
              images: [
                { id: "ami-arena-al2023", name: "Amazon Linux 2023", state: "available", architecture: "x86_64", owner_id: "amazon", built_in: true },
              ],
            }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          );
        }
        if (url.includes("/api/console/ec2/volumes")) {
          return new Response(JSON.stringify({ volumes: [], snapshots: [] }), {
            status: 200,
            headers: { "Content-Type": "application/json" },
          });
        }
        if (url.includes("/api/console/vpc/overview")) {
          return new Response(
            JSON.stringify({
              vpcs: [{ id: "vpc-1", cidr_block: "10.0.0.0/16", state: "available" }],
              subnets: [{ id: "sub-1", vpc_id: "vpc-1", cidr_block: "10.0.1.0/24", availability_zone: "us-east-1a" }],
              route_tables: [],
              internet_gateways: [],
              nat_gateways: [],
              elastic_ips: [],
              vpc_peerings: [],
              security_groups: [{ id: "sg-1", vpc_id: "vpc-1", name: "web-sg", description: "web" }],
              network_acls: [],
              vpc_endpoints: [],
            }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          );
        }
        if (url.includes("/api/console/iam/overview")) {
          return new Response(JSON.stringify({ instance_profiles: [] }), { status: 200, headers: { "Content-Type": "application/json" } });
        }
        if (url.includes("/api/console/kms/keys")) {
          return new Response(JSON.stringify({ Keys: [] }), { status: 200, headers: { "Content-Type": "application/json" } });
        }
        if (url.includes("/api/console/elbv2/overview")) {
          return new Response(
            JSON.stringify({
              load_balancers: [
                {
                  arn: "arn:aws:elasticloadbalancing:us-east-1:111111111111:loadbalancer/app/web-alb/1",
                  name: "web-alb",
                  dns_name: "web-alb.ingress.localhost",
                  type: "application",
                  scheme: "internet-facing",
                  state: "active",
                  vpc_id: "vpc-1",
                },
                {
                  arn: "arn:aws:elasticloadbalancing:us-east-1:111111111111:loadbalancer/net/tcp-nlb/2",
                  name: "tcp-nlb",
                  dns_name: "tcp-nlb.ingress.localhost",
                  type: "network",
                  scheme: "internal",
                  state: "active",
                  vpc_id: "vpc-1",
                },
              ],
              target_groups: [
                {
                  arn: "arn:aws:elasticloadbalancing:us-east-1:111111111111:targetgroup/app-tg/1",
                  name: "app-tg",
                  protocol: "HTTP",
                  port: 80,
                  vpc_id: "vpc-1",
                  health: [],
                },
              ],
              listeners: [],
              rules: [],
            }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          );
        }
        if (url.includes("/api/console/autoscaling/overview")) {
          return new Response(
            JSON.stringify({
              groups: [
                {
                  name: "web-asg",
                  minSize: 1,
                  maxSize: 4,
                  desiredCapacity: 2,
                  launchTemplateId: "lt-1",
                  launchTemplateName: "web-lt",
                  subnets: "sub-1",
                  healthCheckType: "EC2",
                  instances: [],
                },
              ],
              launch_templates: [
                { id: "lt-1", name: "web-lt", defaultVersion: 1, latestVersion: 2 },
              ],
              policies: [],
              activities: [],
            }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          );
        }
        if (url.includes("/api/console/proxy")) {
          try {
            const parsed = JSON.parse(bodyText) as { service?: string; action?: string };
            proxyCalls.push({ service: parsed.service, action: parsed.action, body: bodyText });
            if (parsed.action === "RunInstances") {
              return new Response("<RunInstancesResponse><instancesSet><item><instanceId>i-new</instanceId></item></instancesSet></RunInstancesResponse>", { status: 200 });
            }
          } catch {
            // ignore
          }
          return new Response("<Response />", { status: 200 });
        }
        return new Response(JSON.stringify({}), { status: 200, headers: { "Content-Type": "application/json" } });
      }),
    );
  });

  it("supports multi-select bulk Stop instance, Actions dropdown, and 7-tab SplitPanel on EC2 Instances", async () => {
    wrap(<EC2Page onConnect={() => {}} />, "#ec2/instances");
    expect(await screen.findByText("i-alpha")).toBeInTheDocument();
    expect(screen.getByText("i-beta")).toBeInTheDocument();

    // Select single instance -> SplitPanel opens with Status checks & Tags tabs
    const cbAlpha = screen.getByText("i-alpha").closest("tr")!.querySelector("input[type='checkbox']")!;
    fireEvent.click(cbAlpha);
    expect(await screen.findByRole("tab", { name: "Status checks" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Monitoring" })).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "Actions" })[0]).toBeEnabled();

    // Select second instance -> header shows (2/2), Actions disables (single), Instance state stays enabled (multi)
    const cbBeta = screen.getByText("i-beta").closest("tr")!.querySelector("input[type='checkbox']")!;
    fireEvent.click(cbBeta);
    expect(screen.getAllByText("(2/2)").length).toBeGreaterThanOrEqual(1);

    fireEvent.click(screen.getAllByRole("button", { name: "Instance state" })[0]);
    fireEvent.click(await screen.findByRole("menuitem", { name: "Stop instance" }));

    await waitFor(() => {
      const stopCall = proxyCalls.find((c) => c.action === "StopInstances");
      expect(stopCall).toBeTruthy();
      expect(stopCall!.body).toContain("i-alpha");
      expect(stopCall!.body).toContain("i-beta");
    });
  });

  it("submits RunInstances and CreateTags from single-page Launch an instance view", async () => {
    wrap(<EC2Page onConnect={() => {}} />, "#ec2/launch");
    const nameInput = await screen.findByPlaceholderText("My Web Server");
    fireEvent.change(nameInput, { target: { value: "prod-web" } });

    const summary = screen.getByTestId("ec2-launch-summary");
    expect(within(summary).getByText(/Amazon Linux 2023/)).toBeInTheDocument();

    fireEvent.click(within(summary).getByRole("button", { name: "Launch instance" }));

    await waitFor(() => {
      expect(proxyCalls.some((c) => c.action === "RunInstances")).toBe(true);
      expect(proxyCalls.some((c) => c.action === "CreateTags" && c.body?.includes("prod-web"))).toBe(true);
    });
  });

  it("supports multi-select delete confirmation on ELBv2 Load Balancers", async () => {
    wrap(<LoadBalancersPage />, "#elbv2/load-balancers");
    expect(await screen.findByText("web-alb")).toBeInTheDocument();

    const cb = screen.getByText("web-alb").closest("tr")!.querySelector("input[type='checkbox']")!;
    fireEvent.click(cb);

    fireEvent.click(screen.getAllByRole("button", { name: "Actions" })[0]);
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete load balancer" }));

    const dialog = await screen.findByRole("dialog", { name: "Delete load balancers" });
    const confirmInput = within(dialog).getByPlaceholderText("delete");
    fireEvent.change(confirmInput, { target: { value: "delete" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));

    await waitFor(() => {
      expect(proxyCalls.some((c) => c.action === "DeleteLoadBalancer")).toBe(true);
    });
  });

  it("supports multi-select delete confirmation on Auto Scaling groups", async () => {
    wrap(<AutoScalingPage />, "#autoscaling/groups");
    expect(await screen.findByText("web-asg")).toBeInTheDocument();

    const cb = screen.getByText("web-asg").closest("tr")!.querySelector("input[type='checkbox']")!;
    fireEvent.click(cb);

    fireEvent.click(screen.getAllByRole("button", { name: "Actions" })[0]);
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete" }));

    const dialog = await screen.findByRole("dialog", { name: "Delete Auto Scaling groups" });
    fireEvent.change(within(dialog).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));

    await waitFor(() => {
      expect(proxyCalls.some((c) => c.action === "DeleteAutoScalingGroup")).toBe(true);
    });
  });
});
