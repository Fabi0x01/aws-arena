import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ConsoleProvider, useConsole } from "../context/ConsoleContext";
import { LambdaPage } from "../pages/LambdaPage";
import { APIGatewayPage } from "../pages/APIGatewayPage";
import { CloudFrontPage } from "../pages/CloudFrontPage";
import { Route53Page } from "../pages/Route53Page";
import { AppSyncPage } from "../pages/AppSyncPage";
import { CognitoPage } from "../pages/CognitoPage";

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

function jsonResp(data: unknown, status = 200) {
  return new Response(JSON.stringify(data), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

describe("M25 Serverless, APIs & Edge AWS Console Fidelity", () => {
  let proxyCalls: Array<{ service?: string; action?: string; method?: string; path?: string }>;
  let deletedFns: string[];

  beforeEach(() => {
    window.localStorage.clear();
    proxyCalls = [];
    deletedFns = [];
    vi.restoreAllMocks();
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        const bodyText = typeof init?.body === "string" ? init.body : "";
        if (url.includes("/api/console/preferences")) return jsonResp({});
        if (url.includes("/api/console/lambda/functions") && url.includes("/delete")) {
          deletedFns.push(url);
          return jsonResp({});
        }
        if (url.includes("/api/console/lambda/functions")) {
          return jsonResp({
            functions: [
              { FunctionName: "fn-a", FunctionArn: "arn:aws:lambda:us-east-1:111111111111:function:fn-a", Runtime: "python3.12", MemorySize: 128, Timeout: 3, State: "Active" },
              { FunctionName: "fn-b", FunctionArn: "arn:aws:lambda:us-east-1:111111111111:function:fn-b", Runtime: "nodejs20.x", MemorySize: 256, Timeout: 10, State: "Active" },
            ],
            event_sources: [],
          });
        }
        if (url.includes("/api/console/lambda/layers")) return jsonResp({ layers: [] });
        if (url.includes("/api/console/iam/overview")) return jsonResp({ roles: [] });
        if (url.includes("/api/console/vpc/overview")) return jsonResp({ vpcs: [], subnets: [], security_groups: [] });
        if (url.includes("/api/console/edge/overview")) {
          return jsonResp({
            rest_apis: [
              { id: "rest-1", name: "orders-rest", description: "Orders REST" },
              { id: "rest-2", name: "users-rest", description: "Users REST" },
            ],
            http_apis: [{ apiId: "http-1", name: "orders-http", protocolType: "HTTP", apiEndpoint: "https://http-1.execute-api.localhost" }],
            distributions: [{ Id: "E123", DomainName: "d123.cloudfront.net", Status: "Deployed", Comment: "main cdn" }],
            user_pools: [
              { Id: "us-east-1_p1", Name: "pool-one" },
              { Id: "us-east-1_p2", Name: "pool-two" },
            ],
          });
        }
        if (url.includes("/api/console/apigateway/rest/")) {
          return jsonResp({ resources: [], stages: [], authorizers: [] });
        }
        if (url.includes("/api/console/cloudfront/distributions/")) {
          return jsonResp({ summary: { status: "Deployed", enabled: "true" }, etag: "ETAG1", invalidations: [] });
        }
        if (url.includes("/api/console/cognito/pools/")) {
          return jsonResp({ pool: { Id: "us-east-1_p1", Name: "pool-one", Arn: "arn:aws:cognito-idp:us-east-1:111111111111:userpool/us-east-1_p1" }, users: [], groups: [], clients: [] });
        }
        if (url.includes("/api/console/route53/overview")) {
          return jsonResp({
            hosted_zones: [{ id: "Z1", name: "example.internal.", privateZone: true, recordCount: 2 }],
            health_checks: [],
          });
        }
        if (url.includes("/api/console/route53/records")) {
          return jsonResp({
            records: [
              { name: "api.example.internal.", type: "A", ttl: 300, values: ["10.0.0.10"] },
              { name: "txt.example.internal.", type: "TXT", ttl: 300, values: ['"v=spf1"'] },
            ],
            vpcs: [],
            name_servers: [],
          });
        }
        if (url.includes("/api/console/proxy")) {
          const req = JSON.parse(bodyText || "{}");
          proxyCalls.push(req);
          if (req.service === "appsync" && req.action === "ListGraphqlApis") {
            return jsonResp({
              graphqlApis: [
                { apiId: "as-1", name: "OrdersAPI", authenticationType: "API_KEY", arn: "arn:aws:appsync:us-east-1:111111111111:apis/as-1", uris: { GRAPHQL: "https://as-1.appsync.localhost/graphql" } },
                { apiId: "as-2", name: "UsersAPI", authenticationType: "AWS_IAM", arn: "arn:aws:appsync:us-east-1:111111111111:apis/as-2", uris: { GRAPHQL: "https://as-2.appsync.localhost/graphql" } },
              ],
            });
          }
          return jsonResp({});
        }
        return jsonResp({});
      }),
    );
  });

  it("LambdaPage supports PropertyFilter and multi-select bulk delete modal", async () => {
    wrap(<LambdaPage />, "#lambda/functions");
    expect(await screen.findByText("fn-a")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Find functions")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("checkbox", { name: /Select fn-a/i }));
    fireEvent.click(screen.getByRole("checkbox", { name: /Select fn-b/i }));
    fireEvent.click(screen.getByRole("button", { name: "Actions" }));
    fireEvent.click((await screen.findAllByRole("menuitem", { name: /Delete functions \(2\)/i }))[0]);

    const dialog = await screen.findByRole("dialog", { name: "Delete functions" });
    fireEvent.change(within(dialog).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));

    await waitFor(() => expect(deletedFns.length).toBe(2));
  });

  it("APIGatewayPage opens SplitPanel on single select and supports bulk delete", async () => {
    wrap(<APIGatewayPage />, "#apigateway/rest");
    expect(await screen.findByText("orders-rest")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /Select rest-1/i }));
    await waitFor(() => expect(screen.getByTestId("split-panel-host")).toBeInTheDocument());
    expect(screen.getByText("REST API: orders-rest")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("checkbox", { name: /Select rest-2/i }));
    fireEvent.click(screen.getByRole("button", { name: "Actions" }));
    fireEvent.click((await screen.findAllByRole("menuitem", { name: /Delete APIs \(2\)/i }))[0]);
    const dialog = await screen.findByRole("dialog", { name: "Delete REST APIs" });
    fireEvent.change(within(dialog).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));

    await waitFor(() => expect(proxyCalls.filter((c) => c.service === "apigateway" && c.action === "DeleteRestApi").length).toBe(2));
  });

  it("CloudFrontPage renders PropertyFilter and opens Distribution SplitPanel", async () => {
    wrap(<CloudFrontPage />, "#cloudfront/distributions");
    expect(await screen.findByText("E123")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter distributions")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /Select E123/i }));
    await waitFor(() => expect(screen.getByTestId("split-panel-host")).toBeInTheDocument());
    expect(screen.getByText("Distribution: E123")).toBeInTheDocument();
  });

  it("Route53Page filters DNS records by type button inside hosted zone SplitPanel", async () => {
    wrap(<Route53Page />, "#route53/hosted-zones");
    expect(await screen.findByText("example.internal.")).toBeInTheDocument();
    fireEvent.click(screen.getByText("example.internal."));
    expect(await screen.findByText("api.example.internal.")).toBeInTheDocument();
    expect(screen.getByText("txt.example.internal.")).toBeInTheDocument();

    const panel = screen.getByTestId("split-panel-host");
    fireEvent.click(within(panel).getByRole("button", { name: "TXT" }));
    expect(within(panel).queryByText("api.example.internal.")).not.toBeInTheDocument();
    expect(within(panel).getByText("txt.example.internal.")).toBeInTheDocument();
  });

  it("AppSyncPage shows PropertyFilter, SplitPanel detail, and bulk delete modal", async () => {
    wrap(<AppSyncPage />, "#appsync/apis");
    expect(await screen.findByText("OrdersAPI")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /Select as-1/i }));
    await waitFor(() => expect(screen.getByTestId("split-panel-host")).toBeInTheDocument());
    expect(screen.getByText("API: OrdersAPI")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("checkbox", { name: /Select as-2/i }));
    fireEvent.click(screen.getByRole("button", { name: "Actions" }));
    fireEvent.click((await screen.findAllByRole("menuitem", { name: /Delete APIs \(2\)/i }))[0]);
    const dialog = await screen.findByRole("dialog", { name: "Delete APIs" });
    fireEvent.change(within(dialog).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));

    await waitFor(() => expect(proxyCalls.filter((c) => c.service === "appsync" && c.action === "DeleteGraphqlApi").length).toBe(2));
  });

  it("CognitoPage opens SplitPanel on single select and supports bulk delete confirmation", async () => {
    wrap(<CognitoPage />, "#cognito/user-pools");
    expect(await screen.findByText("pool-one")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /Select us-east-1_p1/i }));
    await waitFor(() => expect(screen.getByTestId("split-panel-host")).toBeInTheDocument());
    expect(screen.getByText("User pool: pool-one")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("checkbox", { name: /Select us-east-1_p2/i }));
    fireEvent.click(screen.getByRole("button", { name: "Actions" }));
    fireEvent.click((await screen.findAllByRole("menuitem", { name: /Delete pools \(2\)/i }))[0]);
    const dialog = await screen.findByRole("dialog", { name: "Delete user pools" });
    fireEvent.change(within(dialog).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));

    await waitFor(() => expect(proxyCalls.filter((c) => c.service === "cognito-idp" && c.action === "DeleteUserPool").length).toBe(2));
  });
});
