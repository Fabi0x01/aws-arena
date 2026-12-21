import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ConsoleProvider, useConsole } from "../context/ConsoleContext";
import { SQSPage } from "../pages/SQSPage";
import { SNSPage } from "../pages/SNSPage";
import { EventBridgePage } from "../pages/EventBridgePage";
import { StepFunctionsPage } from "../pages/StepFunctionsPage";
import { MQPage } from "../pages/MQPage";
import { KinesisPage } from "../pages/KinesisPage";
import { GluePage } from "../pages/GluePage";
import { AthenaPage } from "../pages/AthenaPage";
import { OpenSearchPage } from "../pages/OpenSearchPage";
import { MSKPage } from "../pages/MSKPage";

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

describe("M30 Messaging, Integration & Analytics AWS Console Fidelity", () => {
  let proxyCalls: Array<{ service?: string; action?: string; path?: string; method?: string }>;

  beforeEach(() => {
    window.localStorage.clear();
    proxyCalls = [];
    vi.restoreAllMocks();
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        const bodyText = typeof init?.body === "string" ? init.body : "";
        if (url.includes("/api/console/preferences")) return jsonResp({});
        if (url.includes("/api/console/data/overview")) {
          return jsonResp({
            queues: ["http://localhost/111111111111/q1", "http://localhost/111111111111/q2"],
            topics: ["arn:aws:sns:us-east-1:111111111111:t1", "arn:aws:sns:us-east-1:111111111111:t2"],
            buses: [{ Name: "default", Arn: "arn:aws:events:us-east-1:111111111111:event-bus/default" }],
            state_machines: [{ name: "sm-1", stateMachineArn: "arn:aws:states:us-east-1:111111111111:stateMachine:sm-1", status: "ACTIVE" }],
            streams: ["s1"],
          });
        }
        if (url.includes("/api/console/sqs/queue")) return jsonResp({ attributes: {}, tags: {} });
        if (url.includes("/api/console/sns/topic")) return jsonResp({ attributes: {}, subscriptions: [], tags: [] });
        if (url.includes("/api/console/iam/overview")) return jsonResp({ roles: [] });
        if (url.includes("/api/console/glue/overview")) {
          return jsonResp({ databases: [{ Name: "analytics_db" }], tables: [], crawlers: [], jobs: [], errors: {} });
        }
        if (url.includes("/api/console/athena/overview")) {
          return jsonResp({ work_groups: [{ Name: "primary", State: "ENABLED" }], named_queries: [], query_executions: [], errors: {} });
        }
        if (url.includes("/api/console/opensearch/overview")) {
          return jsonResp({ domains: [{ DomainName: "logs-domain", EngineVersion: "OpenSearch_2.11", ClusterConfig: { InstanceType: "t3.small.search", InstanceCount: 1 } }], errors: {} });
        }
        if (url.includes("/api/console/s3/buckets")) return jsonResp({ xml: "<ListAllMyBucketsResult/>" });
        if (url.includes("/api/console/proxy")) {
          const req = JSON.parse(bodyText || "{}");
          proxyCalls.push(req);
          if (req.service === "mq") {
            return jsonResp({
              brokerSummaries: [
                { brokerId: "b-1", brokerName: "OrdersMQ", engineType: "RABBITMQ", brokerState: "RUNNING" },
                { brokerId: "b-2", brokerName: "BillingMQ", engineType: "ACTIVEMQ", brokerState: "RUNNING" },
              ],
            });
          }
          if (req.service === "kafka") {
            return jsonResp({
              ClusterInfoList: [
                { ClusterArn: "arn:aws:kafka:us-east-1:111111111111:cluster/c1/1", ClusterName: "EventsMSK", State: "ACTIVE" },
              ],
            });
          }
          if (req.service === "pipes") {
            return jsonResp({ Pipes: [{ Name: "pipe-1", Source: "arn:sqs", Target: "arn:lambda", CurrentState: "RUNNING" }] });
          }
          return jsonResp({});
        }
        return jsonResp({});
      }),
    );
  });

  it("SQSPage and SNSPage support PropertyFilter and bulk delete confirmation modals", async () => {
    const r1 = wrap(<SQSPage />, "#sqs/queues");
    expect(await screen.findByText("q1")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter queues")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /\/q1/i }));
    fireEvent.click(screen.getByRole("checkbox", { name: /\/q2/i }));
    fireEvent.click(screen.getAllByRole("button", { name: "Actions" })[0]);
    fireEvent.click((await screen.findAllByRole("menuitem", { name: /Delete \(2\)/i }))[0]);
    const dlg = await screen.findByRole("dialog", { name: "Delete queues" });
    fireEvent.change(within(dlg).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(dlg).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(proxyCalls.filter((c) => c.service === "sqs" && c.action === "DeleteQueue").length).toBe(2));
    r1.unmount();

    wrap(<SNSPage />, "#sns/topics");
    expect(await screen.findByText("t1")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter topics")).toBeInTheDocument();
  });

  it("EventBridgePage (buses & pipes), StepFunctionsPage, and KinesisPage use PropertyFilter", async () => {
    const r1 = wrap(<EventBridgePage />, "#eventbridge/buses");
    expect(await screen.findByText("default")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter event buses")).toBeInTheDocument();
    r1.unmount();

    const r2 = wrap(<EventBridgePage />, "#eventbridge/pipes");
    expect(await screen.findByText("pipe-1")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter pipes")).toBeInTheDocument();
    r2.unmount();

    const r3 = wrap(<StepFunctionsPage />, "#stepfunctions/statemachines");
    expect(await screen.findByText("sm-1")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter state machines")).toBeInTheDocument();
    r3.unmount();

    wrap(<KinesisPage />, "#kinesis/streams");
    expect(await screen.findByText("s1")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter streams")).toBeInTheDocument();
  });

  it("GluePage, AthenaPage, and OpenSearchPage use PropertyFilter", async () => {
    const r1 = wrap(<GluePage />, "#glue/databases");
    expect(await screen.findByText("analytics_db")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter databases")).toBeInTheDocument();
    r1.unmount();

    const r2 = wrap(<AthenaPage />, "#athena/workgroups");
    expect(await screen.findByText("primary")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter workgroups")).toBeInTheDocument();
    r2.unmount();

    wrap(<OpenSearchPage />, "#opensearch/domains");
    expect(await screen.findByText("logs-domain")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter domains")).toBeInTheDocument();
  });

  it("MQPage and MSKPage are elevated with PropertyFilter, SplitPanel, and bulk delete modal", async () => {
    const r1 = wrap(<MQPage />, "#mq/brokers");
    expect(await screen.findByText("OrdersMQ")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter MQ brokers")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /b-1/i }));
    await waitFor(() => expect(screen.getByTestId("split-panel-host")).toBeInTheDocument());
    expect(screen.getByText("Broker: OrdersMQ")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /b-2/i }));
    fireEvent.click(screen.getAllByRole("button", { name: "Actions" })[0]);
    fireEvent.click((await screen.findAllByRole("menuitem", { name: /Delete \(2\)/i }))[0]);
    const dlg = await screen.findByRole("dialog", { name: "Delete MQ brokers" });
    fireEvent.change(within(dlg).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(dlg).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(proxyCalls.filter((c) => c.service === "mq" && c.action === "DeleteBroker").length).toBe(2));
    r1.unmount();

    wrap(<MSKPage />, "#msk/clusters");
    expect(await screen.findByText("EventsMSK")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter MSK clusters")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /cluster\/c1/i }));
    await waitFor(() => expect(screen.getByTestId("split-panel-host")).toBeInTheDocument());
    expect(screen.getByText("Cluster: EventsMSK")).toBeInTheDocument();
  });
});
