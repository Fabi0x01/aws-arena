import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ConsoleProvider } from "../context/ConsoleContext";
import { AppSyncPage } from "../pages/AppSyncPage";
import { SESPage } from "../pages/SESPage";
import { MSKPage } from "../pages/MSKPage";
import { MQPage } from "../pages/MQPage";
import { CodeDeployPage } from "../pages/CodeDeployPage";
import { BatchPage } from "../pages/BatchPage";
import { RedshiftPage } from "../pages/RedshiftPage";
import { AppConfigPage } from "../pages/AppConfigPage";
import { EventBridgePipesPanel } from "../components/EventBridgePipesPanel";
import { Route53ResolverPanel } from "../components/Route53ResolverPanel";

function wrap(ui: React.ReactNode, hash = "") {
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

describe("M20 Task 10: 10 Emulator-Backed AWS Service UIs", () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    window.localStorage.clear();
    window.location.hash = "";
  });

  it("renders AppSync, SES, MSK, MQ, CodeDeploy, Batch, Redshift, AppConfig, Pipes, and Resolver via /api/console/proxy", async () => {
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (!url.includes("/api/console/proxy")) return jsonResp({});
      const req = JSON.parse(String(init?.body || "{}"));
      switch (req.service) {
        case "appsync":
          return jsonResp({ graphqlApis: [{ apiId: "api-1", name: "OrdersAPI", authenticationType: "API_KEY" }] });
        case "ses":
          return jsonResp({ EmailIdentities: [{ IdentityName: "noreply@arena.local", IdentityType: "EMAIL_ADDRESS", SendingEnabled: true }] });
        case "kafka":
          return jsonResp({ ClusterInfoList: [{ ClusterArn: "arn:aws:kafka:us-east-1:111111111111:cluster/c1", ClusterName: "EventsMSK", State: "ACTIVE" }] });
        case "mq":
          return jsonResp({ brokerSummaries: [{ brokerId: "b-1", brokerName: "OrdersMQ", engineType: "RABBITMQ", brokerState: "RUNNING" }] });
        case "codedeploy":
          return jsonResp({ applications: ["web-service-app"] });
        case "batch":
          return jsonResp({ computeEnvironments: [{ computeEnvironmentName: "batch-ce-1", type: "UNMANAGED", state: "ENABLED", status: "VALID" }] });
        case "redshift":
          return new Response("<DescribeClustersResponse><DescribeClustersResult><Clusters><Cluster><ClusterIdentifier>dw-main</ClusterIdentifier><NodeType>dc2.large</NodeType><ClusterStatus>available</ClusterStatus><DBName>dev</DBName></Cluster></Clusters></DescribeClustersResult></DescribeClustersResponse>", { status: 200 });
        case "appconfig":
          return jsonResp({ Items: [{ Id: "app-1", Name: "FeatureFlagsApp", Description: "Flags" }] });
        case "pipes":
          return jsonResp({ Pipes: [{ Name: "sqs-to-lambda", Source: "arn:sqs", Target: "arn:lambda", CurrentState: "RUNNING" }] });
        case "route53resolver":
          return jsonResp({ ResolverEndpoints: [{ Id: "rslvr-in-1", Name: "corp-in", Direction: "INBOUND", Status: "OPERATIONAL" }], ResolverRules: [{ Id: "rslvr-autodefined-rr-internet-resolver", Name: "Internet Resolver", DomainName: ".", RuleType: "RECURSIVE" }] });
        default:
          return jsonResp({});
      }
    }));

    const cases: Array<[string, React.ReactNode, string, string]> = [
      ["appsync", <AppSyncPage />, "#appsync/apis", "OrdersAPI"],
      ["ses", <SESPage />, "#ses/identities", "noreply@arena.local"],
      ["msk", <MSKPage />, "#msk/clusters", "EventsMSK"],
      ["mq", <MQPage />, "#mq/brokers", "OrdersMQ"],
      ["codedeploy", <CodeDeployPage />, "#codedeploy/applications", "web-service-app"],
      ["batch", <BatchPage />, "#batch/compute-environments", "batch-ce-1"],
      ["redshift", <RedshiftPage />, "#redshift/clusters", "dw-main"],
      ["appconfig", <AppConfigPage />, "#appconfig/applications", "FeatureFlagsApp"],
      ["pipes", <EventBridgePipesPanel />, "#eventbridge/pipes", "sqs-to-lambda"],
      ["resolver", <Route53ResolverPanel />, "#route53/resolver", "rslvr-autodefined-rr-internet-resolver"],
    ];

    for (const [, el, hash, expected] of cases) {
      const { unmount } = wrap(el, hash);
      expect(await screen.findByText(expected)).toBeInTheDocument();
      unmount();
    }
  });

  it("sends ClientAuthentication.Sasl.Iam.Enabled=true when creating an MSK Serverless cluster", async () => {
    let createPayload: Record<string, unknown> | null = null;
    vi.stubGlobal("fetch", vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
      const req = JSON.parse(String(init?.body || "{}"));
      if (req.service === "kafka" && req.method === "POST") {
        createPayload = JSON.parse(String(req.body || "{}"));
        return jsonResp({ ClusterArn: "arn:aws:kafka:new" });
      }
      return jsonResp({ ClusterInfoList: [] });
    }));

    wrap(<MSKPage />, "#msk/clusters");
    fireEvent.click(await screen.findByRole("button", { name: /create cluster/i }));
    fireEvent.change(screen.getByPlaceholderText("events-msk"), { target: { value: "demo-msk" } });
    fireEvent.click(screen.getByRole("button", { name: "Create" }));
    await waitFor(() => expect(createPayload).not.toBeNull());
    const serverless = (createPayload as unknown as { Serverless?: { ClientAuthentication?: { Sasl?: { Iam?: { Enabled?: boolean } } } } }).Serverless;
    expect(serverless?.ClientAuthentication?.Sasl?.Iam?.Enabled).toBe(true);
  });

  it("surfaces AccessDeniedAlert when proxy returns HTTP 403", async () => {
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      if (String(input).includes("/api/console/preferences")) return jsonResp({});
      return jsonResp({
        error: "AccessDenied",
        message: "AccessDenied: appsync:ListGraphqlApis denied by ExplicitDeny",
      }, 403);
    }));

    wrap(<AppSyncPage />, "#appsync/apis");
    expect(await screen.findByText(/ExplicitDeny/i)).toBeInTheDocument();
  });

  it("uses ListClustersV2 for listing and DELETE /v1/clusters/<arn> for deleting MSK clusters", async () => {
    let listAction = "";
    let deleteCall: { method?: string; path?: string } | null = null;
    const arn = "arn:aws:kafka:us-east-1:111111111111:cluster/events/uuid-1";
    vi.stubGlobal("fetch", vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
      const req = JSON.parse(String(init?.body || "{}"));
      if (req.service === "kafka" && req.method === "GET") {
        listAction = req.action;
        return jsonResp({ ClusterInfoList: [{ ClusterArn: arn, ClusterName: "events", State: "ACTIVE" }] });
      }
      if (req.service === "kafka" && req.method === "DELETE") {
        deleteCall = { method: req.method, path: req.path };
        return jsonResp({});
      }
      return jsonResp({});
    }));

    wrap(<MSKPage />, "#msk/clusters");
    expect(await screen.findByText("events")).toBeInTheDocument();
    expect(listAction).toBe("ListClustersV2");
    fireEvent.click(screen.getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(deleteCall).not.toBeNull());
    expect(deleteCall).toEqual({
      method: "DELETE",
      path: `/v1/clusters/${encodeURIComponent(arn)}`,
    });
  });
});
