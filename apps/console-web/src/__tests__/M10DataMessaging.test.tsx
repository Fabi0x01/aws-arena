import { describe, expect, it, vi, beforeEach } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ConsoleProvider } from "../context/ConsoleContext";
import { AslGraph } from "../components/AslGraph";
import { DynamoDBPage } from "../pages/DynamoDBPage";
import { SQSPage } from "../pages/SQSPage";
import { SNSPage } from "../pages/SNSPage";
import { EventBridgePage } from "../pages/EventBridgePage";
import { StepFunctionsPage } from "../pages/StepFunctionsPage";
import { KinesisPage } from "../pages/KinesisPage";
import { RDSPage } from "../pages/RDSPage";
import { ElastiCachePage } from "../pages/ElastiCachePage";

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

describe("M10 Data, Messaging & Workflows console pages", () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    vi.stubGlobal("fetch", vi.fn(async (url: string) => {
      const json = (data: unknown) => ({
        ok: true,
        status: 200,
        headers: new Headers({ "Content-Type": "application/json" }),
        json: async () => data,
        text: async () => JSON.stringify(data),
      });
      if (url.includes("/api/console/data/overview")) {
        return json({
          tables: ["orders-table"],
          queues: ["https://sqs.us-east-1.amazonaws.com/111111111111/jobs-queue"],
          topics: ["arn:aws:sns:us-east-1:111111111111:alerts-topic"],
          buses: [{ Name: "default" }, { Name: "orders-bus" }],
          state_machines: [{ name: "order-flow", stateMachineArn: "arn:aws:states:us-east-1:111111111111:stateMachine:order-flow", status: "ACTIVE" }],
          streams: ["events-stream"],
          db_instances: [{ DBInstanceIdentifier: "app-pg", Engine: "postgres", DBInstanceStatus: "available", Address: "127.0.0.1", Port: "5432" }],
          cache_clusters: [{ CacheClusterId: "app-redis", Engine: "redis", CacheClusterStatus: "available", Address: "127.0.0.1", Port: "6379" }],
          tcp_proxies: [],
        });
      }
      if (url.includes("/api/console/iam/overview")) {
        return json({ roles: [{ arn: "arn:aws:iam::111111111111:role/demo", name: "demo" }] });
      }
      if (url.includes("/api/console/s3/buckets")) {
        return json({ buckets: [{ name: "archive-bucket" }] });
      }
      if (url.includes("/api/console/vpc/overview")) {
        return json({ vpcs: [], subnets: [], security_groups: [] });
      }
      if (url.includes("/api/console/scheduler/overview")) {
        return json({
          groups: [{ Name: "default", Arn: "arn:aws:scheduler:us-east-1:111111111111:schedule-group/default", State: "ACTIVE" }],
          schedules: [{ Name: "hourly-sync", GroupName: "default", State: "ENABLED", ScheduleExpression: "rate(1 hour)" }],
        });
      }
      if (url.includes("/api/console/firehose/overview")) {
        return json({
          stream_names: ["logs-to-s3"],
          streams: [{ DeliveryStreamName: "logs-to-s3", DeliveryStreamStatus: "ACTIVE", DeliveryStreamType: "DirectPut" }],
        });
      }
      if (url.includes("/api/console/rds/extras")) {
        return json({
          snapshots: [{ DBSnapshotIdentifier: "app-pg-snap-1", DBInstanceIdentifier: "app-pg", Engine: "postgres", Status: "available" }],
          subnet_groups: [],
          parameter_groups: [],
        });
      }
      if (url.includes("/api/console/elasticache/extras")) {
        return json({
          replication_groups: [{ ReplicationGroupId: "app-redis-rg", Description: "Primary RG", Status: "available", PrimaryEndpoint: "rg.local:6379" }],
          snapshots: [],
          subnet_groups: [],
        });
      }
      if (url.includes("/api/console/dynamodb/tables/")) {
        return json({
          table: { TableName: "orders-table", TableStatus: "ACTIVE", KeySchema: [{ AttributeName: "pk", KeyType: "HASH" }] },
          backups: [{ BackupArn: "arn:aws:dynamodb:us-east-1:111111111111:table/orders-table/backup/1", BackupName: "daily-bak", BackupStatus: "AVAILABLE", TableName: "orders-table" }],
          tags: [],
        });
      }
      if (url.includes("/api/console/proxy")) {
        return json({ EventBuses: [{ Name: "default" }], BackupSummaries: [{ BackupArn: "b1", BackupName: "daily-bak", BackupStatus: "AVAILABLE", TableName: "orders-table" }] });
      }
      return json({});
    }));
  });

  it("renders AslGraph SVG with nodes and executed/failed highlights", () => {
    const def = JSON.stringify({
      StartAt: "Validate",
      States: {
        Validate: { Type: "Task", Next: "Check" },
        Check: { Type: "Choice", Choices: [{ Next: "Ok" }], Default: "Fail" },
        Ok: { Type: "Succeed" },
        Fail: { Type: "Fail" },
      },
    });
    render(<AslGraph definition={def} executedStates={["Validate", "Check"]} failedStates={["Fail"]} />);
    expect(screen.getByRole("img", { name: "Step Functions workflow graph" })).toBeTruthy();
    expect(screen.getByText("Validate")).toBeTruthy();
    expect(screen.getByText("Check")).toBeTruthy();
    expect(screen.getByText("Ok")).toBeTruthy();
    expect(screen.getAllByText("Fail").length).toBe(2);
    expect(document.querySelector('rect[stroke="#037f0c"]')).toBeTruthy();
    expect(document.querySelector('rect[stroke="#d91515"]')).toBeTruthy();
  });

  it("handles malformed/null ASL states, cycles, and unique marker IDs across instances", () => {
    const cyclic = JSON.stringify({
      StartAt: "Retry",
      States: {
        Retry: { Type: "Task", Next: "Check" },
        Check: { Type: "Choice", Choices: [{ Next: "Retry" }, null], Default: "Retry" },
        NullNode: null,
      },
    });
    render(
      <>
        <AslGraph definition={cyclic} />
        <AslGraph definition={cyclic} />
      </>,
    );
    const markers = Array.from(document.querySelectorAll("marker")).map((m) => m.id);
    expect(markers.length).toBe(2);
    expect(markers[0]).not.toBe(markers[1]);
    expect(screen.queryByText("NullNode")).toBeNull();
  });

  it("renders DynamoDB tables and backups view", async () => {
    wrap(<DynamoDBPage />, "#dynamodb/tables");
    await waitFor(() => expect(screen.getByText("orders-table")).toBeTruthy());
  });

  it("renders SQS queues list", async () => {
    wrap(<SQSPage />, "#sqs/queues");
    await waitFor(() => expect(screen.getByText("jobs-queue")).toBeTruthy());
  });

  it("renders SNS topics list", async () => {
    wrap(<SNSPage />, "#sns/topics");
    await waitFor(() => expect(screen.getByText("alerts-topic")).toBeTruthy());
  });

  it("renders EventBridge Scheduler view", async () => {
    wrap(<EventBridgePage />, "#eventbridge/schedules");
    await waitFor(() => expect(screen.getByText("hourly-sync")).toBeTruthy());
  });

  it("renders Step Functions state machines list", async () => {
    wrap(<StepFunctionsPage />, "#stepfunctions/statemachines");
    await waitFor(() => expect(screen.getByText("order-flow")).toBeTruthy());
  });

  it("renders Kinesis Firehose view", async () => {
    wrap(<KinesisPage />, "#kinesis/firehose");
    await waitFor(() => expect(screen.getByText("logs-to-s3")).toBeTruthy());
  });

  it("renders RDS Snapshots view", async () => {
    wrap(<RDSPage />, "#rds/snapshots");
    await waitFor(() => expect(screen.getByText("app-pg-snap-1")).toBeTruthy());
  });

  it("renders ElastiCache Replication groups view", async () => {
    wrap(<ElastiCachePage />, "#elasticache/replication-groups");
    await waitFor(() => expect(screen.getByText("app-redis-rg")).toBeTruthy());
  });
});
