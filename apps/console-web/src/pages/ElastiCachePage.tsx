import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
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
import { fetchDataOverview, fetchElastiCacheExtras } from "../api";
import { awsQuery } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";
import { TCPProxySection } from "./RDSPage";

function ReplicationGroupsView() {
  const { activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["elasticache-extras", activeRegion], queryFn: () => fetchElastiCacheExtras(activeRegion) });
  const groups = q.data?.replication_groups ?? [];
  const col = useResourceCollection({
    items: groups,
    filterText: (g) => `${g.ReplicationGroupId || ""} ${g.Description || ""} ${g.Status || ""}`,
  });
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [rgId, setRgId] = useState("");
  const [rgDesc, setRgDesc] = useState("Arena Redis replication group");
  const [busy, setBusy] = useState(false);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try { await fn(); notifySuccess(label); await qc.invalidateQueries({ queryKey: ["elasticache-extras"] }); }
    catch (e) { notifyError(`${label} failed`, e instanceof Error ? e.message : String(e)); }
    finally { setBusy(false); }
  };

  return (
    <SpaceBetween size="l">
      <Table
        loading={q.isLoading}
        selectionType="single"
        selectedItems={groups.filter((g) => g.ReplicationGroupId === selectedId)}
        onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.ReplicationGroupId || null)}
        trackBy="ReplicationGroupId"
        header={
          <Header
            variant="h1"
            counter={`(${col.filteredItems.length}/${groups.length})`}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => q.refetch()} />
                <Button
                  disabled={!selectedId}
                  onClick={() =>
                    selectedId &&
                    run("Deleted replication group", async () => {
                      await awsQuery("elasticache", "DeleteReplicationGroup", { ReplicationGroupId: selectedId }, activeRegion);
                      setSelectedId(null);
                    })
                  }
                >
                  Delete
                </Button>
                <Button variant="primary" onClick={() => { setRgId(""); setCreateOpen(true); }}>Create replication group</Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="elasticache" size="md" /><span>Replication groups</span></span>
          </Header>
        }
        filter={col.filterControl("Filter replication groups")}
        pagination={col.paginationControl()}
        preferences={col.preferencesControl()}
        items={col.pageItems}
        columnDefinitions={[
          { id: "id", header: "Replication group ID", cell: (g) => g.ReplicationGroupId || "—" },
          { id: "desc", header: "Description", cell: (g) => g.Description || "—" },
          { id: "st", header: "Status", cell: (g) => <StatusIndicator type="success">{g.Status || "available"}</StatusIndicator> },
          { id: "ep", header: "Primary endpoint", cell: (g) => g.PrimaryEndpoint || "—" },
        ]}
        empty={<Box textAlign="center">No replication groups yet.</Box>}
      />

      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header="Create replication group"
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setCreateOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => run("Created replication group", async () => { await awsQuery("elasticache", "CreateReplicationGroup", { ReplicationGroupId: rgId.trim(), ReplicationGroupDescription: rgDesc, Engine: "redis", CacheNodeType: "cache.t3.micro", NumCacheClusters: 2 }, activeRegion); setCreateOpen(false); })}>Create</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          <FormField label="Replication group ID"><Input value={rgId} onChange={({ detail }) => setRgId(detail.value)} placeholder="app-redis-rg" /></FormField>
          <FormField label="Description"><Input value={rgDesc} onChange={({ detail }) => setRgDesc(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}

function ElastiCacheSnapshotsView() {
  const { activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["elasticache-extras", activeRegion], queryFn: () => fetchElastiCacheExtras(activeRegion) });
  const snapshots = q.data?.snapshots ?? [];
  const col = useResourceCollection({
    items: snapshots,
    filterText: (s) => `${s.SnapshotName || ""} ${s.CacheClusterId || ""} ${s.SnapshotStatus || ""}`,
  });
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try { await fn(); notifySuccess(label); await qc.invalidateQueries({ queryKey: ["elasticache-extras"] }); }
    catch (e) { notifyError(`${label} failed`, e instanceof Error ? e.message : String(e)); }
    finally { setBusy(false); }
  };

  return (
    <Table
      loading={q.isLoading}
      selectionType="single"
      selectedItems={snapshots.filter((s) => s.SnapshotName === selectedId)}
      onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.SnapshotName || null)}
      trackBy="SnapshotName"
      header={
        <Header
          variant="h1"
          counter={`(${col.filteredItems.length}/${snapshots.length})`}
          actions={
            <SpaceBetween direction="horizontal" size="xs">
              <Button iconName="refresh" onClick={() => q.refetch()} />
              <Button
                disabled={!selectedId}
                loading={busy}
                onClick={() =>
                  selectedId &&
                  run("Deleted snapshot", async () => {
                    await awsQuery("elasticache", "DeleteSnapshot", { SnapshotName: selectedId }, activeRegion);
                    setSelectedId(null);
                  })
                }
              >
                Delete snapshot
              </Button>
            </SpaceBetween>
          }
        >
          <span className="aws-page-title-wrap"><ServiceIcon id="elasticache" size="md" /><span>ElastiCache Backups / Snapshots</span></span>
        </Header>
      }
      filter={col.filterControl("Filter snapshots")}
      pagination={col.paginationControl()}
      preferences={col.preferencesControl()}
      items={col.pageItems}
      columnDefinitions={[
        { id: "name", header: "Snapshot name", cell: (s) => s.SnapshotName || "—" },
        { id: "cid", header: "Cluster ID", cell: (s) => s.CacheClusterId || "—" },
        { id: "eng", header: "Engine", cell: (s) => s.Engine || "—" },
        { id: "st", header: "Status", cell: (s) => <StatusIndicator type="success">{s.SnapshotStatus || "available"}</StatusIndicator> },
      ]}
      empty={<Box textAlign="center">No ElastiCache snapshots yet.</Box>}
    />
  );
}

export function ElastiCachePage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["data", activeRegion], queryFn: () => fetchDataOverview(activeRegion) });
  const clusters = q.data?.cache_clusters ?? [];
  const col = useResourceCollection({
    items: clusters,
    filterText: (c) => `${c.CacheClusterId || ""} ${c.Engine || ""} ${c.CacheClusterStatus || ""}`,
  });
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [panelTab, setPanelTab] = useState("overview");
  const [createOpen, setCreateOpen] = useState(false);
  const [clusterId, setClusterId] = useState("");
  const [engine, setEngine] = useState("redis");
  const [modNodes, setModNodes] = useState("2");
  const [snapName, setSnapName] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    setSelectedId(null);
  }, [activeRegion, route.view]);

  useEffect(() => {
    if (selectedId && clusters.length > 0 && !clusters.some((c) => c.CacheClusterId === selectedId)) {
      setSelectedId(null);
    }
  }, [clusters, selectedId]);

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
    const endpoint = c.Address ? `${c.Address}:${c.Port || "6379"}` : "—";
    const cliCmd = `redis-cli -h ${c.Address || "127.0.0.1"} -p ${c.Port || "6379"} ping`;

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
                      { label: "Endpoint", value: <span className="aws-mono">{endpoint}</span> },
                    ]}
                  />
                  <FormField label="CLI connection helper">
                    <Box variant="code">{cliCmd}</Box>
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

  return (
    <SpaceBetween size="l">
      <Table
        loading={q.isLoading}
        selectionType="single"
        selectedItems={clusters.filter((c) => c.CacheClusterId === selectedId)}
        onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.CacheClusterId || null)}
        trackBy="CacheClusterId"
        header={
          <Header
            variant="h1"
            counter={`(${col.filteredItems.length}/${clusters.length})`}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => q.refetch()} />
                <Button
                  disabled={!selectedId}
                  onClick={() =>
                    selectedId &&
                    run("Deleted cache cluster", async () => {
                      await awsQuery("elasticache", "DeleteCacheCluster", { CacheClusterId: selectedId }, activeRegion);
                      setSelectedId(null);
                    })
                  }
                >
                  Delete
                </Button>
                <Button variant="primary" onClick={() => { setClusterId(""); setCreateOpen(true); }}>Create cache</Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="elasticache" size="md" /><span>Caches (Redis / Valkey)</span></span>
          </Header>
        }
        filter={col.filterControl("Filter caches")}
        pagination={col.paginationControl()}
        preferences={col.preferencesControl()}
        items={col.pageItems}
        columnDefinitions={[
          { id: "id", header: "Cluster ID", cell: (c) => <ResourceLabel type="cache-cluster"><Link onFollow={() => setSelectedId(c.CacheClusterId || null)}>{c.CacheClusterId || "—"}</Link></ResourceLabel> },
          { id: "eng", header: "Engine", cell: (c) => c.Engine || "—" },
          { id: "st", header: "Status", cell: (c) => <StatusIndicator type="success">{c.CacheClusterStatus || "available"}</StatusIndicator> },
          { id: "ep", header: "Endpoint", cell: (c) => c.Address ? `${c.Address}:${c.Port || ""}` : "—" },
        ]}
        empty={<Box textAlign="center">No ElastiCache clusters yet.</Box>}
      />

      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header="Create cache cluster"
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setCreateOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => run("Created cache cluster", async () => { await awsQuery("elasticache", "CreateCacheCluster", { CacheClusterId: clusterId.trim(), Engine: engine, CacheNodeType: "cache.t3.micro", NumCacheNodes: 1 }, activeRegion); setCreateOpen(false); })}>Create</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          <FormField label="Cluster ID"><Input value={clusterId} onChange={({ detail }) => setClusterId(detail.value)} placeholder="app-redis" /></FormField>
          <FormField label="Engine"><Select selectedOption={{ value: engine, label: engine }} onChange={({ detail }) => setEngine(detail.selectedOption.value || "redis")} options={[{ value: "redis", label: "Redis" }, { value: "valkey", label: "Valkey" }]} /></FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
