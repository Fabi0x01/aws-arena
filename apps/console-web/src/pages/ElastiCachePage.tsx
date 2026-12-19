import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import { fetchDataOverview } from "../api";
import { awsQuery } from "../awsClient";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { TCPProxySection } from "./RDSPage";

export function ElastiCachePage() {
  const { route, activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["data"], queryFn: fetchDataOverview });
  const clusters = q.data?.cache_clusters ?? [];
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [clusterId, setClusterId] = useState("");
  const [engine, setEngine] = useState("redis");
  const [busy, setBusy] = useState(false);

  if (route.view === "proxies") return <TCPProxySection kind="elasticache" />;

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try { await fn(); notifySuccess(label); qc.invalidateQueries({ queryKey: ["data"] }); }
    catch (e) { notifyError(`${label} failed`, e instanceof Error ? e.message : String(e)); }
    finally { setBusy(false); }
  };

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
            counter={`(${clusters.length})`}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => q.refetch()} />
                <Button disabled={!selectedId} onClick={() => selectedId && run("Deleted cache cluster", () => awsQuery("elasticache", "DeleteCacheCluster", { CacheClusterId: selectedId }, activeRegion))}>Delete</Button>
                <Button variant="primary" onClick={() => { setClusterId(""); setCreateOpen(true); }}>Create cache</Button>
              </SpaceBetween>
            }
          >
            Caches (Redis / Valkey)
          </Header>
        }
        items={clusters}
        columnDefinitions={[
          { id: "id", header: "Cluster ID", cell: (c) => c.CacheClusterId || "—" },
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
