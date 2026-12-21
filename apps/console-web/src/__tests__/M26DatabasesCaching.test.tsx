import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ConsoleProvider, useConsole } from "../context/ConsoleContext";
import { DynamoDBPage } from "../pages/DynamoDBPage";
import { RDSPage } from "../pages/RDSPage";
import { ElastiCachePage } from "../pages/ElastiCachePage";
import { RedshiftPage } from "../pages/RedshiftPage";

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

describe("M26 Databases & Caching AWS Console Fidelity", () => {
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
        if (url.includes("/api/console/preferences")) return jsonResp({});
        if (url.includes("/api/console/data/overview")) {
          return jsonResp({
            tables: ["orders-table", "users-table"],
            db_instances: [
              { DBInstanceIdentifier: "pg-main", Engine: "postgres", DBInstanceStatus: "available", Address: "pg.local", Port: 5432 },
              { DBInstanceIdentifier: "pg-read", Engine: "postgres", DBInstanceStatus: "available", Address: "pgr.local", Port: 5432 },
            ],
            cache_clusters: [
              { CacheClusterId: "redis-a", Engine: "redis", CacheClusterStatus: "available", Address: "redis-a.local", Port: 6379 },
              { CacheClusterId: "redis-b", Engine: "valkey", CacheClusterStatus: "available", Address: "redis-b.local", Port: 6379 },
            ],
            tcp_proxies: [],
          });
        }
        if (url.includes("/api/console/dynamodb/table")) {
          return jsonResp({ table: { TableStatus: "ACTIVE", ItemCount: 2, TableArn: "arn:aws:dynamodb:us-east-1:111111111111:table/orders-table" }, backups: [], tags: [] });
        }
        if (url.includes("/api/console/rds/extras")) {
          return jsonResp({
            snapshots: [{ DBSnapshotIdentifier: "snap-1", DBInstanceIdentifier: "pg-main", Engine: "postgres", Status: "available" }],
            subnet_groups: [],
            parameter_groups: [],
          });
        }
        if (url.includes("/api/console/elasticache/extras")) {
          return jsonResp({
            replication_groups: [{ ReplicationGroupId: "rg-1", Description: "Primary RG", Status: "available", PrimaryEndpoint: "rg-1.local:6379" }],
            snapshots: [],
          });
        }
        if (url.includes("/api/console/vpc/overview")) return jsonResp({ vpcs: [], subnets: [], security_groups: [] });
        if (url.includes("/api/console/proxy")) {
          const req = JSON.parse(bodyText || "{}");
          proxyCalls.push(req);
          if (req.service === "redshift" && req.action === "DescribeClusters") {
            return new Response(
              `<DescribeClustersResponse><DescribeClustersResult><Clusters><Cluster><ClusterIdentifier>dw-main</ClusterIdentifier><NodeType>dc2.large</NodeType><ClusterStatus>available</ClusterStatus><DBName>dev</DBName><MasterUsername>awsuser</MasterUsername><Address>dw.local</Address><Port>5439</Port></Cluster><Cluster><ClusterIdentifier>dw-stage</ClusterIdentifier><NodeType>dc2.large</NodeType><ClusterStatus>available</ClusterStatus><DBName>stage</DBName><MasterUsername>awsuser</MasterUsername></Cluster></Clusters></DescribeClustersResult></DescribeClustersResponse>`,
              { status: 200, headers: { "Content-Type": "application/xml" } },
            );
          }
          return jsonResp({});
        }
        return jsonResp({});
      }),
    );
  });

  it("DynamoDBPage supports PropertyFilter, bulk delete modal, and Scan/Query tabs in explore", async () => {
    const r1 = wrap(<DynamoDBPage />, "#dynamodb/tables");
    expect(await screen.findByText("orders-table")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /Select orders-table/i }));
    fireEvent.click(screen.getByRole("checkbox", { name: /Select users-table/i }));
    fireEvent.click(screen.getAllByRole("button", { name: "Actions" })[0]);
    fireEvent.click((await screen.findAllByRole("menuitem", { name: /Delete tables \(2\)/i }))[0]);
    const dialog = await screen.findByRole("dialog", { name: "Delete tables" });
    fireEvent.change(within(dialog).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(proxyCalls.filter((c) => c.service === "dynamodb" && c.action === "DeleteTable").length).toBe(2));
    r1.unmount();

    wrap(<DynamoDBPage />, "#dynamodb/explore");
    expect(await screen.findByRole("tab", { name: "Scan" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Query" })).toBeInTheDocument();
  });

  it("RDSPage supports PropertyFilter, Actions Reboot & Delete confirmation, and SplitPanel", async () => {
    wrap(<RDSPage />, "#rds/databases");
    expect(await screen.findByText("pg-main")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /Select pg-main/i }));
    await waitFor(() => expect(screen.getByTestId("split-panel-host")).toBeInTheDocument());
    expect(screen.getByText("DB instance: pg-main")).toBeInTheDocument();

    fireEvent.click(screen.getAllByRole("button", { name: "Actions" })[0]);
    fireEvent.click((await screen.findAllByRole("menuitem", { name: "Reboot" }))[0]);
    await waitFor(() => expect(proxyCalls.some((c) => c.service === "rds" && c.action === "RebootDBInstance")).toBe(true));

    fireEvent.click(screen.getAllByRole("button", { name: "Actions" })[0]);
    fireEvent.click((await screen.findAllByRole("menuitem", { name: "Delete" }))[0]);
    const dialog = await screen.findByRole("dialog", { name: "Delete database" });
    fireEvent.change(within(dialog).getByPlaceholderText("delete me"), { target: { value: "delete me" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(proxyCalls.some((c) => c.service === "rds" && c.action === "DeleteDBInstance")).toBe(true));
  });

  it("ElastiCachePage supports PropertyFilter, SplitPanel, and bulk delete modal", async () => {
    wrap(<ElastiCachePage />, "#elasticache/caches");
    expect(await screen.findByText("redis-a")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /Select redis-a/i }));
    await waitFor(() => expect(screen.getByTestId("split-panel-host")).toBeInTheDocument());
    expect(screen.getByText("Cache cluster: redis-a")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("checkbox", { name: /Select redis-b/i }));
    fireEvent.click(screen.getAllByRole("button", { name: "Actions" })[0]);
    fireEvent.click((await screen.findAllByRole("menuitem", { name: /Delete caches \(2\)/i }))[0]);
    const dialog = await screen.findByRole("dialog", { name: "Delete caches" });
    fireEvent.change(within(dialog).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(proxyCalls.filter((c) => c.service === "elasticache" && c.action === "DeleteCacheCluster").length).toBe(2));
  });

  it("RedshiftPage elevates table with SplitPanel (Properties/Configuration) and bulk delete modal", async () => {
    wrap(<RedshiftPage />, "#redshift/clusters");
    expect(await screen.findByText("dw-main")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /Select dw-main/i }));
    await waitFor(() => expect(screen.getByTestId("split-panel-host")).toBeInTheDocument());
    expect(screen.getByText("Cluster: dw-main")).toBeInTheDocument();
    fireEvent.click(within(screen.getByTestId("split-panel-host")).getByRole("tab", { name: "Configuration" }));
    expect(await screen.findByText(/psql -h dw\.local/i)).toBeInTheDocument();

    fireEvent.click(screen.getByRole("checkbox", { name: /Select dw-stage/i }));
    fireEvent.click(screen.getAllByRole("button", { name: "Actions" })[0]);
    fireEvent.click((await screen.findAllByRole("menuitem", { name: /Delete clusters \(2\)/i }))[0]);
    const dialog = await screen.findByRole("dialog", { name: "Delete clusters" });
    fireEvent.change(within(dialog).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(proxyCalls.filter((c) => c.service === "redshift" && c.action === "DeleteCluster").length).toBe(2));
  });
});
