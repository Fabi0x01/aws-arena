import { describe, expect, it, vi, beforeEach } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ConsoleProvider } from "../context/ConsoleContext";
import { LambdaPage } from "../pages/LambdaPage";
import { APIGatewayPage } from "../pages/APIGatewayPage";
import { CloudFrontPage } from "../pages/CloudFrontPage";
import { CognitoPage } from "../pages/CognitoPage";
import { LoadBalancersPage } from "../pages/LoadBalancersPage";

function wrap(ui: React.ReactElement, hash: string) {
  window.location.hash = hash;
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ConsoleProvider regions={["us-east-1"]}>
        {ui}
      </ConsoleProvider>
    </QueryClientProvider>,
  );
}

describe("M9 Serverless & Edge console pages", () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
      const json = (data: unknown) => ({ ok: true, status: 200, headers: new Headers({ "Content-Type": "application/json" }), json: async () => data, text: async () => JSON.stringify(data) });
      const bodyStr = typeof init?.body === "string" ? init.body : "";
      if (url.includes("/api/console/lambda/layers")) {
        return json({ layers: [{ LayerName: "shared-py", LayerArn: "arn:aws:lambda:us-east-1:111111111111:layer:shared-py", LatestMatchingVersion: { LayerVersionArn: "arn:aws:lambda:us-east-1:111111111111:layer:shared-py:1", Version: 1, CompatibleRuntimes: ["python3.12"] } }] });
      }
      if (url.includes("/api/console/lambda/functions")) {
        return json({ functions: [], event_sources: [] });
      }
      if (url.includes("/api/console/iam/overview")) {
        return json({ roles: [] });
      }
      if (url.includes("/api/console/vpc/overview")) {
        return json({ vpcs: [], subnets: [], security_groups: [] });
      }
      if (url.includes("/api/console/ec2/instances")) {
        return json({ instances: [] });
      }
      if (url.includes("/api/console/elbv2/overview")) {
        return json({ load_balancers: [{ arn: "arn:aws:elasticloadbalancing:us-east-1:111111111111:loadbalancer/app/web/1", name: "web-alb", dns_name: "web.alb.ingress.localhost", type: "application", scheme: "internet-facing", vpc_id: "vpc-1", state: "active" }], target_groups: [], listeners: [], rules: [] });
      }
      if (url.includes("/api/console/edge/overview")) {
        return json({
          rest_apis: [{ id: "r1", name: "orders-rest" }],
          http_apis: [{ apiId: "h1", name: "orders-http", protocolType: "HTTP" }],
          user_pools: [{ Id: "us-east-1_pool", Name: "arena-pool" }],
          distributions: [{ Id: "D123", DomainName: "d123.cf.ingress.localhost", Status: "Deployed", Comment: "cdn" }],
        });
      }
      if (url.includes("/api/console/proxy")) {
        if (bodyStr.includes("origin-access-control")) {
          return { ok: true, status: 200, headers: new Headers(), text: async () => "<OriginAccessControlList><Items><OriginAccessControlSummary><Id>OAC1</Id><Name>s3-oac</Name><OriginAccessControlOriginType>s3</OriginAccessControlOriginType><SigningBehavior>always</SigningBehavior><SigningProtocol>sigv4</SigningProtocol></OriginAccessControlSummary></Items></OriginAccessControlList>", json: async () => ({}) };
        }
        if (bodyStr.includes("GetUsagePlans")) {
          return json({ items: [{ id: "p1", name: "gold-plan" }] });
        }
        return json({ items: [{ id: "k1", name: "gold-key", value: "secret123" }] });
      }
      return json({});
    }));
  });

  it("renders Lambda Layers view", async () => {
    wrap(<LambdaPage />, "#lambda/layers");
    await waitFor(() => expect(screen.getByText("shared-py")).toBeTruthy());
  });

  it("renders API Gateway keys & usage plans view", async () => {
    wrap(<APIGatewayPage />, "#apigateway/keys");
    await waitFor(() => expect(screen.getByText("API keys & usage plans")).toBeTruthy());
    await waitFor(() => expect(screen.getByText("gold-key")).toBeTruthy());
  });

  it("renders CloudFront OAC view", async () => {
    wrap(<CloudFrontPage />, "#cloudfront/oac");
    await waitFor(() => expect(screen.getByText("Origin access controls")).toBeTruthy());
    await waitFor(() => expect(screen.getByText("s3-oac")).toBeTruthy());
  });

  it("renders Cognito user pools list", async () => {
    wrap(<CognitoPage />, "#cognito/user-pools");
    await waitFor(() => expect(screen.getByText("arena-pool")).toBeTruthy());
  });

  it("renders Load Balancers list", async () => {
    wrap(<LoadBalancersPage />, "#elbv2/load-balancers");
    await waitFor(() => expect(screen.getByText("web-alb")).toBeTruthy());
  });
});
