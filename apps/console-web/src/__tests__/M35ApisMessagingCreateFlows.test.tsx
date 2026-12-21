import { fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ConsoleProvider } from "../context/ConsoleContext";
import { APIGatewayPage } from "../pages/APIGatewayPage";
import { Route53Page } from "../pages/Route53Page";
import { SQSPage } from "../pages/SQSPage";
import { StepFunctionsPage } from "../pages/StepFunctionsPage";
import { MSKPage } from "../pages/MSKPage";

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

describe("M35 APIs, Edge, Messaging, and SES full-page create flows", () => {
  beforeEach(() => {
    window.localStorage.clear();
    vi.restoreAllMocks();
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.includes("/api/console/preferences")) return jsonResp({});
        if (url.includes("/api/console/edge/overview")) return jsonResp({ rest_apis: [], http_apis: [], distributions: [], user_pools: [] });
        if (url.includes("/api/console/route53/overview")) return jsonResp({ hosted_zones: [], health_checks: [] });
        if (url.includes("/api/console/vpc/overview")) return jsonResp({ vpcs: [], subnets: [], security_groups: [] });
        if (url.includes("/api/console/data/overview")) return jsonResp({ queues: [], topics: [], buses: [], state_machines: [] });
        if (url.includes("/api/console/iam/overview")) return jsonResp({ roles: [{ name: "sfn-role", arn: "arn:aws:iam::111111111111:role/sfn-role" }] });
        if (url.includes("/api/console/proxy")) return jsonResp({ ClusterInfoList: [] });
        return jsonResp({});
      }),
    );
  });

  it("APIGatewayPage opens full-page Create REST API form", async () => {
    wrap(<APIGatewayPage />, "#apigateway/rest");
    fireEvent.click((await screen.findAllByRole("button", { name: "Create API" }))[0]);
    expect(await screen.findByText("Create REST API")).toBeInTheDocument();
    expect(screen.getByText("API summary")).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("Route53Page opens full-page Create hosted zone form with Public/Private tiles", async () => {
    wrap(<Route53Page />, "#route53/hosted-zones");
    fireEvent.click((await screen.findAllByRole("button", { name: "Create hosted zone" }))[0]);
    expect(await screen.findByRole("radio", { name: /Public hosted zone/i })).toBeInTheDocument();
    expect(screen.getByRole("radio", { name: /Private hosted zone/i })).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("SQSPage opens full-page Create queue form with Standard/FIFO tiles", async () => {
    wrap(<SQSPage />, "#sqs/queues");
    fireEvent.click((await screen.findAllByRole("button", { name: "Create queue" }))[0]);
    expect(await screen.findByRole("radio", { name: /Standard/i })).toBeInTheDocument();
    expect(screen.getByRole("radio", { name: /FIFO/i })).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("StepFunctionsPage opens full-page Create state machine form with live ASL graph", async () => {
    wrap(<StepFunctionsPage />, "#stepfunctions/statemachines");
    fireEvent.click((await screen.findAllByRole("button", { name: "Create state machine" }))[0]);
    expect(await screen.findByText("Live workflow graph")).toBeInTheDocument();
    expect(screen.getByText("Workflow studio & definition")).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("MSKPage opens full-page Create cluster form", async () => {
    wrap(<MSKPage />, "#msk/clusters");
    fireEvent.click((await screen.findAllByRole("button", { name: "Create cluster" }))[0]);
    expect(await screen.findByText("Create MSK Serverless cluster")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("events-msk")).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });
});
