import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Tiles from "@cloudscape-design/components/tiles";
import { fetchDataOverview, fetchElastiCacheExtras } from "../api";
import { awsQuery } from "../awsClient";
import { ResourceLabel } from "../components/ResourceTable";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";
import { TCPProxySection } from "./RDSPage";

interface ReplicationGroupRow {
  ReplicationGroupId?: string;
  Description?: string;
  Status?: string;
  PrimaryEndpoint?: string;
}

interface CacheSnapshotRow {
  SnapshotName?: string;
  CacheClusterId?: string;
  Engine?: string;
  SnapshotStatus?: string;
}

interface CacheClusterRow {
  CacheClusterId?: string;
  Engine?: string;
  CacheClusterStatus?: string;
  Address?: string;
  Port?: number | string;
}

function ReplicationGroupsView() {
  const { activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["elasticache-extras", activeRegion], queryFn: () => fetchElastiCacheExtras(activeRegion) });
  const groups = (q.data?.replication_groups ?? []) as ReplicationGroupRow[];
  const [deleteTargets, setDeleteTargets] = useState<ReplicationGroupRow[] | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [rgId, setRgId] = useState("");
  const [rgDesc, setRgDesc] = useState("Arena Redis replication group");
  const [busy, setBusy] = useState(false);

  const columns = useMemo<AwsColumnDef<ReplicationGroupRow>[]>(
    () => [
      { id: "id", header: "Replication group ID", alwaysVisible: true, sortValue: (g) => g.ReplicationGroupId || "", cell: (g) => g.ReplicationGroupId || "—" },
      { id: "desc", header: "Description", sortValue: (g) => g.Description || "", cell: (g) => g.Description || "—" },
      { id: "st", header: "Status", sortValue: (g) => g.Status || "available", cell: (g) => <StatusIndicator type="success">{g.Status || "available"}</StatusIndicator> },
      { id: "ep", header: "Primary endpoint", sortValue: (g) => g.PrimaryEndpoint || "", cell: (g) => <AwsCopyableValue value={g.PrimaryEndpoint} copyLabel="Primary endpoint" /> },
    ],
    [],
  );

  const col = useAwsCollection<ReplicationGroupRow>({
    items: groups,
    columnDefinitions: columns,
    trackBy: (g) => g.ReplicationGroupId || "",
    storageKey: "elasticache.replication-groups",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter replication groups",
    filteringProperties: [
      { key: "id", propertyLabel: "Replication group ID", getValue: (g) => g.ReplicationGroupId },
      { key: "desc", propertyLabel: "Description", getValue: (g) => g.Description },
      { key: "status", propertyLabel: "Status", getValue: (g) => g.Status || "available" },
      { key: "endpoint", propertyLabel: "Primary endpoint", getValue: (g) => g.PrimaryEndpoint },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No replication groups",
    emptySubtitle: "No replication groups yet.",
    emptyAction: <Button variant="primary" onClick={() => { setRgId(""); setCreateOpen(true); }}>Create replication group</Button>,
    tableLabel: "Replication groups",
  });

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try { await fn(); notifySuccess(label); await qc.invalidateQueries({ queryKey: ["elasticache-extras"] }); }
    catch (e) { notifyError(`${label} failed`, e instanceof Error ? e.message : String(e)); }
    finally { setBusy(false); }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create replication group"
        description="Configure a multi-node Redis replication group."
        service="elasticache"
        view="replication-groups"
        iconId="elasticache"
        submitLabel="Create"
        loading={busy}
        submitDisabled={!rgId.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() =>
          void run("Created replication group", async () => {
            await awsQuery("elasticache", "CreateReplicationGroup", { ReplicationGroupId: rgId.trim(), ReplicationGroupDescription: rgDesc, Engine: "redis", CacheNodeType: "cache.t3.micro", NumCacheClusters: 2 }, activeRegion);
            setCreateOpen(false);
          })
        }
        summary={
          <Container header={<Header variant="h2">Summary</Header>}>
            <KeyValuePairs
              items={[
                { label: "Replication group ID", value: rgId.trim() || "—" },
                { label: "Engine", value: "Redis" },
                { label: "Node type", value: "cache.t3.micro" },
                { label: "Cache clusters", value: "2" },
              ]}
            />
          </Container>
        }
      >
        <Container header={<Header variant="h2">Replication group settings</Header>}>
          <SpaceBetween size="m">
            <FormField label="Replication group ID">
              <Input value={rgId} onChange={({ detail }) => setRgId(detail.value)} placeholder="app-redis-rg" />
            </FormField>
            <FormField label="Description">
              <Input value={rgDesc} onChange={({ detail }) => setRgDesc(detail.value)} />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      <Table
        {...col.tableProps}
        stickyHeader={false}
        header={
          <Header
            variant="h1"
            counter={col.headerCounter}
            info={<AwsInfoLink service="elasticache" view="replication-groups" />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" ariaLabel="Refresh replication groups" onClick={() => q.refetch()} />
                <ButtonDropdown
                  disabled={col.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "failover" && col.selectedItems.length === 1 && col.selectedItems[0].ReplicationGroupId) {
                      const rgid = col.selectedItems[0].ReplicationGroupId;
                      void run(`Triggered failover on ${rgid}`, () =>
                        awsQuery("elasticache", "TestFailover", { ReplicationGroupId: rgid }, activeRegion),
                      );
                    }
                    if (detail.id === "delete") setDeleteTargets([...col.selectedItems]);
                  }}
                  items={[
                    { id: "failover", text: "Test failover", disabled: col.selectedItems.length !== 1 },
                    { id: "delete", text: col.selectedItems.length > 1 ? `Delete (${col.selectedItems.length})` : "Delete" },
                  ]}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => { setRgId(""); setCreateOpen(true); }}>Create replication group</Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="elasticache" size="md" /><span>Replication groups</span></span>
          </Header>
        }
      />

      <AwsConfirmDeleteModal
        visible={deleteTargets !== null}
        title={`Delete replication group${(deleteTargets?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="replication group"
        resourceNames={(deleteTargets ?? []).map((g) => g.ReplicationGroupId || "")}
        confirmWord="delete"
        loading={busy}
        onDismiss={() => setDeleteTargets(null)}
        onConfirm={() => {
          const items = deleteTargets ?? [];
          if (items.length === 0) return;
          void run(`Deleted ${items.length} replication group(s)`, async () => {
            for (const g of items) {
              if (g.ReplicationGroupId) {
                await awsQuery("elasticache", "DeleteReplicationGroup", { ReplicationGroupId: g.ReplicationGroupId }, activeRegion);
              }
            }
            col.setSelectedItems([]);
            setDeleteTargets(null);
          });
        }}
      />
    </SpaceBetween>
  );
}

function ElastiCacheSnapshotsView() {
  const { activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["elasticache-extras", activeRegion], queryFn: () => fetchElastiCacheExtras(activeRegion) });
  const snapshots = (q.data?.snapshots ?? []) as CacheSnapshotRow[];
  const [deleteTargets, setDeleteTargets] = useState<CacheSnapshotRow[] | null>(null);
  const [busy, setBusy] = useState(false);

  const columns = useMemo<AwsColumnDef<CacheSnapshotRow>[]>(
    () => [
      { id: "name", header: "Snapshot name", alwaysVisible: true, sortValue: (s) => s.SnapshotName || "", cell: (s) => s.SnapshotName || "—" },
      { id: "cid", header: "Cluster ID", sortValue: (s) => s.CacheClusterId || "", cell: (s) => s.CacheClusterId || "—" },
      { id: "eng", header: "Engine", sortValue: (s) => s.Engine || "", cell: (s) => s.Engine || "—" },
      { id: "st", header: "Status", sortValue: (s) => s.SnapshotStatus || "available", cell: (s) => <StatusIndicator type="success">{s.SnapshotStatus || "available"}</StatusIndicator> },
    ],
    [],
  );

  const col = useAwsCollection<CacheSnapshotRow>({
    items: snapshots,
    columnDefinitions: columns,
    trackBy: (s) => s.SnapshotName || "",
    storageKey: "elasticache.snapshots",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter snapshots",
    filteringProperties: [
      { key: "name", propertyLabel: "Snapshot name", getValue: (s) => s.SnapshotName },
      { key: "cluster", propertyLabel: "Cluster ID", getValue: (s) => s.CacheClusterId },
      { key: "engine", propertyLabel: "Engine", getValue: (s) => s.Engine },
      { key: "status", propertyLabel: "Status", getValue: (s) => s.SnapshotStatus || "available" },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No snapshots",
    emptySubtitle: "No ElastiCache snapshots yet.",
    tableLabel: "ElastiCache Snapshots",
  });

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try { await fn(); notifySuccess(label); await qc.invalidateQueries({ queryKey: ["elasticache-extras"] }); }
    catch (e) { notifyError(`${label} failed`, e instanceof Error ? e.message : String(e)); }
    finally { setBusy(false); }
  };

  return (
    <SpaceBetween size="l">
      <Table
        {...col.tableProps}
        stickyHeader={false}
        header={
          <Header
            variant="h1"
            counter={col.headerCounter}
            info={<AwsInfoLink service="elasticache" view="snapshots" />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" ariaLabel="Refresh snapshots" onClick={() => q.refetch()} />
                <ButtonDropdown
                  disabled={col.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteTargets([...col.selectedItems]);
                  }}
                  items={[{ id: "delete", text: col.selectedItems.length > 1 ? `Delete snapshots (${col.selectedItems.length})` : "Delete snapshot" }]}
                >
                  Actions
                </ButtonDropdown>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="elasticache" size="md" /><span>ElastiCache Backups / Snapshots</span></span>
          </Header>
        }
      />
      <AwsConfirmDeleteModal
        visible={deleteTargets !== null}
        title={`Delete snapshot${(deleteTargets?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="snapshot"
        resourceNames={(deleteTargets ?? []).map((s) => s.SnapshotName || "")}
        confirmWord="delete"
        loading={busy}
        onDismiss={() => setDeleteTargets(null)}
        onConfirm={() => {
          const items = deleteTargets ?? [];
          if (items.length === 0) return;
          void run(`Deleted ${items.length} snapshot(s)`, async () => {
            for (const s of items) {
              if (s.SnapshotName) {
                await awsQuery("elasticache", "DeleteSnapshot", { SnapshotName: s.SnapshotName }, activeRegion);
              }
            }
            col.setSelectedItems([]);
            setDeleteTargets(null);
          });
        }}
      />
    </SpaceBetween>
  );
}

export function ElastiCachePage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  useLayoutContentType("table");

  const q = useQuery({ queryKey: ["data", activeRegion], queryFn: () => fetchDataOverview(activeRegion) });
  const clusters = (q.data?.cache_clusters ?? []) as CacheClusterRow[];
  const selectClusterRef = useRef<((items: readonly CacheClusterRow[]) => void) | null>(null);

  const clusterColumns = useMemo<AwsColumnDef<CacheClusterRow>[]>(
    () => [
      {
        id: "id",
        header: "Cluster ID",
        alwaysVisible: true,
        sortValue: (c) => c.CacheClusterId || "",
        cell: (c) => (
          <ResourceLabel type="cache-cluster">
            <Link onFollow={() => selectClusterRef.current?.([c])}>{c.CacheClusterId || "—"}</Link>
          </ResourceLabel>
        ),
      },
      { id: "eng", header: "Engine", sortValue: (c) => c.Engine || "", cell: (c) => c.Engine || "—" },
      { id: "st", header: "Status", sortValue: (c) => c.CacheClusterStatus || "available", cell: (c) => <StatusIndicator type="success">{c.CacheClusterStatus || "available"}</StatusIndicator> },
      {
        id: "ep",
        header: "Endpoint",
        sortValue: (c) => (c.Address ? `${c.Address}:${c.Port || ""}` : ""),
        cell: (c) => <AwsCopyableValue value={c.Address ? `${c.Address}:${c.Port || ""}` : undefined} copyLabel="Endpoint" />,
      },
    ],
    [],
  );

  const col = useAwsCollection<CacheClusterRow>({
    items: clusters,
    columnDefinitions: clusterColumns,
    trackBy: (c) => c.CacheClusterId || "",
    storageKey: "elasticache.caches",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter caches",
    filteringProperties: [
      { key: "id", propertyLabel: "Cluster ID", getValue: (c) => c.CacheClusterId },
      { key: "engine", propertyLabel: "Engine", getValue: (c) => c.Engine },
      { key: "status", propertyLabel: "Status", getValue: (c) => c.CacheClusterStatus || "available" },
      { key: "endpoint", propertyLabel: "Endpoint", getValue: (c) => (c.Address ? `${c.Address}:${c.Port || ""}` : "") },
    ],
    resetKey: `${activeRegion}:${route.view}`,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No caches",
    emptySubtitle: "No ElastiCache clusters yet.",
    emptyAction: <Button variant="primary" onClick={() => { setClusterId(""); setCreateOpen(true); }}>Create cache</Button>,
    tableLabel: "Caches",
  });
  selectClusterRef.current = col.setSelectedItems;

  const selectedId = col.selectedItems.length === 1 ? (col.selectedItems[0].CacheClusterId || null) : null;
  const [panelTab, setPanelTab] = useState("overview");
  const [createOpen, setCreateOpen] = useState(false);
  const [deleteTargets, setDeleteTargets] = useState<CacheClusterRow[] | null>(null);
  const [clusterId, setClusterId] = useState("");
  const [engine, setEngine] = useState("valkey");
  const [modNodes, setModNodes] = useState("2");
  const [snapName, setSnapName] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    col.setSelectedItems([]);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeRegion, route.view]);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try { await fn(); notifySuccess(label); await qc.invalidateQueries({ queryKey: ["data"] }); await qc.invalidateQueries({ queryKey: ["elasticache-extras"] }); }
    catch (e) { notifyError(`${label} failed`, e instanceof Error ? e.message : String(e)); }
    finally { setBusy(false); }
  };

  useEffect(() => {
    if (route.view === "proxies" || route.view === "replication-groups" || route.view === "snapshots") {
      clearSplitPanel();
      return;
    }
    const c = selectedId ? clusters.find((x) => x.CacheClusterId === selectedId) : undefined;
    if (!c) {
      clearSplitPanel();
      return;
    }
    const isMemcached = (c.Engine || "").toLowerCase() === "memcached";
    const defaultPort = isMemcached ? "11211" : "6379";
    const endpoint = c.Address ? `${c.Address}:${c.Port || defaultPort}` : "—";
    const cliCmd = isMemcached
      ? `nc ${c.Address || "127.0.0.1"} ${c.Port || defaultPort}`
      : `${(c.Engine || "").toLowerCase() === "valkey" ? "valkey-cli" : "redis-cli"} -h ${c.Address || "127.0.0.1"} -p ${c.Port || defaultPort} ping`;

    setSplitPanel({
      header: `Cache cluster: ${c.CacheClusterId}`,
      content: (
        <Tabs
          activeTabId={panelTab}
          onChange={({ detail }) => setPanelTab(detail.activeTabId)}
          tabs={[
            {
              id: "overview",
              label: "Overview & CLI Helper",
              content: (
                <SpaceBetween size="m">
                  <KeyValuePairs
                    columns={3}
                    items={[
                      { label: "Engine", value: c.Engine || "—" },
                      { label: "Status", value: <StatusIndicator type="success">{c.CacheClusterStatus || "available"}</StatusIndicator> },
                      { label: "Endpoint", value: <AwsCopyableValue value={endpoint !== "—" ? endpoint : undefined} copyLabel="Endpoint" /> },
                    ]}
                  />
                  <FormField label="CLI connection helper" description="VPC-internal endpoint: reachable from containers inside the VPC (or attach a TCP proxy on the Proxies tab for host access).">
                    <AwsCopyableValue value={cliCmd} copyLabel="CLI command" />
                  </FormField>
                </SpaceBetween>
              ),
            },
            {
              id: "modify",
              label: "Modify & Snapshot",
              content: (
                <SpaceBetween size="m">
                  <SpaceBetween direction="horizontal" size="xs">
                    <FormField label="Num cache nodes">
                      <Input value={modNodes} onChange={({ detail }) => setModNodes(detail.value)} />
                    </FormField>
                    <Box padding={{ top: "l" }}>
                      <Button
                        loading={busy}
                        onClick={() => run("Modified cache cluster", () => awsQuery("elasticache", "ModifyCacheCluster", { CacheClusterId: c.CacheClusterId!, NumCacheNodes: Number(modNodes || 1), ApplyImmediately: true }, activeRegion))}
                      >
                        Modify cluster
                      </Button>
                    </Box>
                  </SpaceBetween>
                  <SpaceBetween direction="horizontal" size="xs">
                    <FormField label="Snapshot name">
                      <Input value={snapName} onChange={({ detail }) => setSnapName(detail.value)} placeholder={`${c.CacheClusterId}-bak-1`} />
                    </FormField>
                    <Box padding={{ top: "l" }}>
                      <Button
                        variant="primary"
                        loading={busy}
                        disabled={!snapName.trim()}
                        onClick={() =>
                          run("Created ElastiCache snapshot", async () => {
                            await awsQuery("elasticache", "CreateSnapshot", { CacheClusterId: c.CacheClusterId!, SnapshotName: snapName.trim() }, activeRegion);
                            setSnapName("");
                          })
                        }
                      >
                        Take snapshot
                      </Button>
                    </Box>
                  </SpaceBetween>
                </SpaceBetween>
              ),
            },
          ]}
        />
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [route.view, selectedId, panelTab, q.data, modNodes, snapName, busy, activeRegion]);

  if (route.view === "proxies") return <TCPProxySection kind="elasticache" />;
  if (route.view === "replication-groups") return <ReplicationGroupsView />;
  if (route.view === "snapshots") return <ElastiCacheSnapshotsView />;

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create cache"
        description="Deploy an in-memory Redis or Valkey cache cluster."
        service="elasticache"
        view="caches"
        iconId="elasticache"
        submitLabel="Create"
        loading={busy}
        submitDisabled={!clusterId.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() =>
          void run("Created cache cluster", async () => {
            await awsQuery("elasticache", "CreateCacheCluster", { CacheClusterId: clusterId.trim(), Engine: engine, CacheNodeType: "cache.t3.micro", NumCacheNodes: 1 }, activeRegion);
            setCreateOpen(false);
          })
        }
        summary={
          <Container header={<Header variant="h2">Summary</Header>}>
            <KeyValuePairs
              items={[
                { label: "Cluster ID", value: clusterId.trim() || "—" },
                { label: "Engine", value: engine === "valkey" ? "Valkey" : engine === "memcached" ? "Memcached" : "Redis OSS" },
                { label: "Node type", value: "cache.t3.micro" },
                { label: "Region", value: activeRegion },
              ]}
            />
          </Container>
        }
      >
        <Container header={<Header variant="h2">Cache engine</Header>}>
          <Tiles
            value={engine}
            onChange={({ detail }) => setEngine(detail.value || "valkey")}
            columns={3}
            items={[
              { value: "valkey", label: "Valkey", description: "High-performance open source key-value datastore (default)." },
              { value: "redis", label: "Redis OSS", description: "Compatible with Redis OSS clients and tooling." },
              { value: "memcached", label: "Memcached", description: "Distributed in-memory object caching system." },
            ]}
          />
        </Container>
        <Container header={<Header variant="h2">Cluster settings</Header>}>
          <FormField label="Cluster ID">
            <Input value={clusterId} onChange={({ detail }) => setClusterId(detail.value)} placeholder="app-redis" />
          </FormField>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      <Table
        {...col.tableProps}
        stickyHeader={false}
        header={
          <Header
            variant="h1"
            counter={col.headerCounter}
            info={<AwsInfoLink service="elasticache" view="caches" />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" ariaLabel="Refresh caches" onClick={() => q.refetch()} />
                <ButtonDropdown
                  disabled={col.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteTargets([...col.selectedItems]);
                  }}
                  items={[{ id: "delete", text: col.selectedItems.length > 1 ? `Delete caches (${col.selectedItems.length})` : "Delete" }]}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => { setClusterId(""); setCreateOpen(true); }}>Create cache</Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="elasticache" size="md" /><span>Caches (Redis / Valkey)</span></span>
          </Header>
        }
      />

      <AwsConfirmDeleteModal
        visible={deleteTargets !== null}
        title={`Delete cache${(deleteTargets?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="cache cluster"
        resourceNames={(deleteTargets ?? []).map((c) => c.CacheClusterId || "")}
        confirmWord={(deleteTargets?.length ?? 0) === 1 ? (deleteTargets?.[0].CacheClusterId || "delete") : "delete"}
        loading={busy}
        onDismiss={() => setDeleteTargets(null)}
        onConfirm={() => {
          const items = deleteTargets ?? [];
          if (items.length === 0) return;
          void run(`Deleted ${items.length} cache cluster(s)`, async () => {
            for (const c of items) {
              if (c.CacheClusterId) {
                await awsQuery("elasticache", "DeleteCacheCluster", { CacheClusterId: c.CacheClusterId }, activeRegion);
              }
            }
            col.setSelectedItems([]);
            setDeleteTargets(null);
          });
        }}
      />
    </SpaceBetween>
  );
}
