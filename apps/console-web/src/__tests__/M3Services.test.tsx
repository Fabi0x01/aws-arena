import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { LambdaPage } from "../pages/LambdaPage";
import { LoadBalancersPage } from "../pages/LoadBalancersPage";
import { OpsSecurityPage } from "../pages/OpsSecurityPage";
import { IntegrationDataPage } from "../pages/IntegrationDataPage";
import type { CapabilityManifest } from "../capabilities";

const manifest: CapabilityManifest = {
  version: 1,
  services: [
    {
      id: "lambda",
      display_name: "AWS Lambda",
      tier: "native",
      operations: [
        { name: "CreateFunction", tier: "native", verified: true, check_types: [] },
        { name: "Invoke", tier: "native", verified: true, check_types: [] },
      ],
    },
    {
      id: "ssm",
      display_name: "SSM",
      tier: "native",
      operations: [{ name: "StartSession", tier: "native", verified: true, check_types: [] }],
    },
    {
      id: "secretsmanager",
      display_name: "Secrets Manager",
      tier: "native",
      operations: [{ name: "ListSecrets", tier: "native", verified: true, check_types: [] }],
    },
    {
      id: "rds",
      display_name: "RDS",
      tier: "native",
      operations: [{ name: "DescribeDBInstances", tier: "native", verified: true, check_types: [] }],
    },
  ],
};

function wrap(node: React.ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={qc}>{node}</QueryClientProvider>);
}

describe("M3 Console Pages", () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });

  it("LambdaPage renders error alert with Retry recovery and keeps Create modal open on submit failure", async () => {
    let calls = 0;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (url, init) => {
      const u = String(url);
      if (u.includes("/api/console/lambda/functions") && init?.method === "POST") {
        return new Response(JSON.stringify({ error: "InvalidParameterValueException: bad zip" }), { status: 400 });
      }
      calls++;
      if (calls === 1) {
        return new Response("boom", { status: 500 });
      }
      return new Response(
        JSON.stringify({
          functions: [{ FunctionName: "hello-py", FunctionArn: "arn", Runtime: "python3.12", Role: "r", Handler: "index.handler", Timeout: 30, MemorySize: 128, CodeSize: 10, LastModified: "now", State: "Active" }],
          event_sources: [],
        }),
        { status: 200 }
      );
    });

    wrap(<LambdaPage manifest={manifest} />);
    await waitFor(() => expect(screen.getByText("Retry")).toBeTruthy());
    fireEvent.click(screen.getByText("Retry"));
    await waitFor(() => expect(screen.getByText("hello-py")).toBeTruthy());

    fireEvent.click(screen.getByText("Create function"));
    fireEvent.click(screen.getByRole("button", { name: "Create" }));
    await waitFor(() => expect(screen.getByText(/bad zip/)).toBeTruthy());
    // Modal stays open when mutation fails.
    expect(screen.getByText("Create Lambda function")).toBeTruthy();
  });

  it("OpsSecurityPage gates SSM button and triggers onOpenShell for ready instances", async () => {
    const onOpenShell = vi.fn();
    vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
      new Response(
        JSON.stringify({
          secrets: [],
          parameters: [],
          log_groups: [],
          metrics: [],
          audit_events: [],
          instances: [
            { id: "i-blocked", state: "running", private_ip: "10.0.1.5", subnet_id: "sub-1", ssm_ready: false, ssm_reason: "no profile" },
            { id: "i-ready", state: "running", private_ip: "10.0.1.6", subnet_id: "sub-1", ssm_ready: true, ssm_reason: "" },
          ],
        }),
        { status: 200 }
      )
    );

    wrap(<OpsSecurityPage manifest={manifest} onOpenShell={onOpenShell} />);
    await waitFor(() => expect(screen.getByText("i-ready")).toBeTruthy());
    const btns = screen.getAllByRole("button", { name: "Start SSM Session" });
    expect(btns[0]).toBeDisabled();
    expect(btns[1]).not.toBeDisabled();
    fireEvent.click(btns[1]);
    expect(onOpenShell).toHaveBeenCalledWith({
      path: "/ws/terminal/ssm/i-ready",
      title: "SSM Session: i-ready",
    });
  });

  it("IntegrationDataPage exposes TCP proxy host-port toggle", async () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch").mockImplementation(async (url, init) => {
      if (String(url).includes("/tcp-proxy/host-port") && init?.method === "POST") {
        return new Response(JSON.stringify({ id: "rds-db1", host_port: 15432 }), { status: 200 });
      }
      return new Response(
        JSON.stringify({
          tables: [],
          queues: [],
          topics: [],
          buses: [],
          state_machines: [],
          streams: [],
          db_instances: [{ DBInstanceIdentifier: "db1", Engine: "postgres", DBInstanceStatus: "available", Address: "172.20.0.5", Port: "5432" }],
          cache_clusters: [],
          tcp_proxies: [{ id: "rds-db1", service_kind: "rds", resource_id: "db1", subnet_id: "sub-1", private_ip: "10.0.1.20", listen_port: 5432, upstream_addr: "172.20.0.5:5432", host_port: 0 }],
        }),
        { status: 200 }
      );
    });

    wrap(<IntegrationDataPage manifest={manifest} />);
    fireEvent.click(screen.getByRole("tab", { name: "Managed Databases" }));
    await waitFor(() => expect(screen.getByText("Expose 127.0.0.1")).toBeTruthy());
    fireEvent.click(screen.getByText("Expose 127.0.0.1"));
    await waitFor(() =>
      expect(fetchSpy).toHaveBeenCalledWith(
        "/api/console/data/tcp-proxy/host-port",
        expect.objectContaining({ method: "POST" })
      )
    );
  });

  it("LoadBalancersPage renders snake_case BFF JSON fields cleanly", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
      new Response(
        JSON.stringify({
          load_balancers: [{ arn: "arn:lb", name: "web-alb", dns_name: "web-alb.alb.ingress.localhost", type: "application", scheme: "internet-facing", vpc_id: "vpc-1", state: "active" }],
          target_groups: [{ arn: "arn:tg", name: "web-tg", protocol: "HTTP", port: 8080, vpc_id: "vpc-1", health: [{ target_id: "i-1", port: 8080, state: "healthy", reason: "", description: "ok" }] }],
          listeners: [{ arn: "arn:ls", load_balancer_arn: "arn:lb", protocol: "HTTP", port: 80 }],
          rules: [],
        }),
        { status: 200 }
      )
    );
    wrap(<LoadBalancersPage manifest={manifest} />);
    await waitFor(() => expect(screen.getByText("web-alb")).toBeTruthy());
    expect(screen.getByText("web-alb.alb.ingress.localhost")).toBeTruthy();
    expect(screen.getByText("web-tg")).toBeTruthy();
    expect(screen.getByText("HTTP:8080")).toBeTruthy();
  });
});
