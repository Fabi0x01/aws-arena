import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ConsoleProvider } from "../context/ConsoleContext";
import { LambdaPage } from "../pages/LambdaPage";
import { LoadBalancersPage } from "../pages/LoadBalancersPage";
import { CloudTrailPage } from "../pages/CloudTrailPage";
import { SSMPage } from "../pages/SSMPage";
import { DynamoDBPage } from "../pages/DynamoDBPage";

vi.mock("../api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api")>();
  return {
    ...actual,
    fetchLambdaFunctions: vi.fn(async () => ({
      functions: [
        {
          FunctionName: "hello-fn",
          FunctionArn: "arn:aws:lambda:us-east-1:111111111111:function:hello-fn",
          Runtime: "python3.12",
          Role: "arn:aws:iam::111111111111:role/LambdaRole",
          Handler: "index.handler",
          Timeout: 3,
          MemorySize: 128,
          CodeSize: 256,
          LastModified: "2026-12-19T00:00:00Z",
          State: "Active",
        },
      ],
      event_sources: [],
    })),
    fetchELBv2Overview: vi.fn(async () => ({
      load_balancers: [
        { arn: "arn:lb:1", name: "app-alb", dns_name: "app-alb.elb.ingress.localhost", type: "application", scheme: "internet-facing", vpc_id: "vpc-1", state: "active" },
      ],
      target_groups: [
        { arn: "arn:tg:1", name: "app-tg", protocol: "HTTP", port: 80, vpc_id: "vpc-1", health: [{ target_id: "i-1", port: 80, state: "healthy", reason: "", description: "OK" }] },
      ],
      listeners: [],
      rules: [],
    })),
    fetchCloudTrailEventsFiltered: vi.fn(async () => ({
      events: [
        { id: 1, session_id: "s1", account_id: "111111111111", region: "us-east-1", service: "s3", action: "GetObject", principal_arn: "arn:aws:iam::111111111111:role/App", source_ip: "10.0.1.5", source_vpce: "", allowed: false, error_code: "AccessDenied", timestamp: "2026-12-19T00:00:00Z" },
      ],
    })),
    fetchOpsOverview: vi.fn(async () => ({
      secrets: [],
      parameters: [{ Name: "/app/env", Type: "String" }],
      log_groups: [{ logGroupName: "/aws/lambda/hello-fn", storedBytes: 120 }],
      metrics: [],
      audit_events: [
        { id: 1, account_id: "111111111111", region: "us-east-1", service: "s3", action: "GetObject", principal_arn: "arn:aws:iam::111111111111:role/App", source_ip: "10.0.1.5", allowed: false, error_code: "AccessDenied", timestamp: "2026-12-19T00:00:00Z" },
      ],
      instances: [
        { id: "i-123", state: "running", private_ip: "10.0.1.10", subnet_id: "subnet-1", ssm_ready: true, ssm_reason: "Online" },
      ],
    })),
    fetchDataOverview: vi.fn(async () => ({
      tables: ["orders"],
      queues: [],
      topics: [],
      buses: [],
      state_machines: [],
      streams: [],
      db_instances: [],
      cache_clusters: [],
      tcp_proxies: [],
    })),
    apiGet: vi.fn(async (url: string) => {
      if (url.includes("/iam/overview")) return { users: [], groups: [], roles: [{ arn: "arn:aws:iam::111111111111:role/LambdaRole", name: "LambdaRole" }], instance_profiles: [], policies: [] };
      if (url.includes("/vpc/overview")) return { vpcs: [], subnets: [], route_tables: [], internet_gateways: [], nat_gateways: [], elastic_ips: [], vpc_peerings: [], security_groups: [], network_acls: [], vpc_endpoints: [] };
      if (url.includes("/ec2/instances")) return { instances: [] };
      if (url.includes("/lambda/functions/hello-fn/detail")) return { detail: { Configuration: { FunctionName: "hello-fn", Runtime: "python3.12", Handler: "index.handler", Timeout: 3, MemorySize: 128 } }, policy: "", code_files: { "index.py": "def handler(e, c): return {'ok': True}" } };
      if (url.includes("/logs/streams")) return { logStreams: [] };
      return {};
    }),
  };
});

function wrap(ui: React.ReactElement, hash = "#home") {
  window.location.hash = hash;
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ConsoleProvider regions={["us-east-1"]}>{ui}</ConsoleProvider>
    </QueryClientProvider>,
  );
}

describe("Dedicated M3 Service Consoles", () => {
  beforeEach(() => {
    window.localStorage.clear();
  });

  it("renders Lambda Functions list and opens AWS-style Function Detail tabs", async () => {
    wrap(<LambdaPage />, "#lambda/functions");
    expect(await screen.findByText("hello-fn")).toBeInTheDocument();
    fireEvent.click(screen.getByText("hello-fn"));
    expect(await screen.findByRole("tab", { name: /^Code$/i })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /^Test$/i })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /^Monitor$/i })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /^Configuration$/i })).toBeInTheDocument();
  });

  it("renders Load Balancers and Target Groups views", async () => {
    wrap(<LoadBalancersPage />, "#elbv2/load-balancers");
    expect(await screen.findByText("app-alb")).toBeInTheDocument();
  });

  it("renders SSM Session Manager readiness and Parameter Store", async () => {
    wrap(<SSMPage onOpenShell={() => {}} />, "#ssm/session-manager");
    expect(await screen.findByText("i-123")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Start session/i })).not.toBeDisabled();
  });

  it("renders CloudTrail Event history with denied calls", async () => {
    wrap(<CloudTrailPage />, "#cloudtrail/events");
    expect(await screen.findByText("GetObject")).toBeInTheDocument();
    expect(screen.getByText("AccessDenied")).toBeInTheDocument();
  });

  it("renders DynamoDB tables list", async () => {
    wrap(<DynamoDBPage />, "#dynamodb/tables");
    await waitFor(() => {
      expect(screen.getByText("orders")).toBeInTheDocument();
    });
  });
});
