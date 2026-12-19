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
import { attachTCPProxy, fetchDataOverview, setTCPProxyHostPort } from "../api";
import { awsQuery } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";
import { useVPCOverview } from "./VPCPage";

export function TCPProxySection({ kind }: { kind: "rds" | "elasticache" }) {
  const { activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["data", activeRegion], queryFn: () => fetchDataOverview(activeRegion) });
  const vpcQ = useVPCOverview();
  const proxies = (q.data?.tcp_proxies ?? []).filter((p) => p.service_kind === kind);
  const subnets = vpcQ.data?.subnets ?? [];

  const [open, setOpen] = useState(false);
  const [resId, setResId] = useState("");
  const [subnetId, setSubnetId] = useState("");
  const [listenPort, setListenPort] = useState(kind === "rds" ? "5432" : "6379");
  const [upstream, setUpstream] = useState("127.0.0.1:5432");
  const [hostPort, setHostPort] = useState("0");

  return (
    <SpaceBetween size="m">
      <Table
        header={
          <Header
            variant="h1"
            counter={`(${proxies.length})`}
            actions={<Button variant="primary" onClick={() => { setSubnetId(subnets[0]?.id || ""); setOpen(true); }}>Attach VPC TCP proxy</Button>}
          >
            {kind === "rds" ? "RDS" : "ElastiCache"} VPC TCP Proxies
          </Header>
        }
        items={proxies}
        columnDefinitions={[
          { id: "res", header: "Resource ID", cell: (p) => p.resource_id },
          { id: "ip", header: "VPC IP:Port", cell: (p) => <span className="aws-mono">{p.private_ip}:{p.listen_port}</span> },
          { id: "up", header: "Upstream", cell: (p) => <span className="aws-mono">{p.upstream_addr}</span> },
          { id: "hp", header: "127.0.0.1 Host Port", cell: (p) => p.host_port > 0 ? `127.0.0.1:${p.host_port}` : "VPC-only" },
          {
            id: "act",
            header: "Toggle Host Port",
            cell: (p) => (
              <Button
                variant="inline-link"
                onClick={async () => {
                  try {
                    await setTCPProxyHostPort(p.id, p.host_port > 0 ? 0 : p.listen_port + 10000);
                    notifySuccess("Updated host port binding");
                    qc.invalidateQueries({ queryKey: ["data"] });
                  } catch (e) {
                    notifyError("Failed updating host port", e instanceof Error ? e.message : String(e));
                  }
                }}
              >
                {p.host_port > 0 ? "Disable host port" : "Expose on localhost"}
              </Button>
            ),
          },
        ]}
        empty={<Box textAlign="center">No VPC TCP proxies attached.</Box>}
      />

      <Modal
        visible={open}
        onDismiss={() => setOpen(false)}
        header="Attach VPC TCP proxy"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                onClick={async () => {
                  try {
                    await attachTCPProxy(
                      {
                        kind,
                        resource_id: resId.trim(),
                        subnet_id: subnetId,
                        security_group_ids: [],
                        listen_port: Number(listenPort),
                        upstream_addr: upstream.trim(),
                        host_port: Number(hostPort || 0),
                      },
                      activeRegion,
                    );
                    notifySuccess("Attached VPC TCP proxy");
                    setOpen(false);
                    qc.invalidateQueries({ queryKey: ["data"] });
                  } catch (e) {
                    notifyError("Attach proxy failed", e instanceof Error ? e.message : String(e));
                  }
                }}
              >
                Attach
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Resource ID"><Input value={resId} onChange={({ detail }) => setResId(detail.value)} placeholder="app-db" /></FormField>
          <FormField label="Subnet"><Select selectedOption={subnetId ? { value: subnetId, label: subnetId } : null} onChange={({ detail }) => setSubnetId(detail.selectedOption.value || "")} options={subnets.map((s) => ({ value: s.id, label: `${s.id} (${s.cidr_block})` }))} /></FormField>
          <FormField label="Listen port"><Input value={listenPort} onChange={({ detail }) => setListenPort(detail.value)} /></FormField>
          <FormField label="Upstream addr (host:port)"><Input value={upstream} onChange={({ detail }) => setUpstream(detail.value)} /></FormField>
          <FormField label="Optional 127.0.0.1 host port (0 = VPC only)"><Input value={hostPort} onChange={({ detail }) => setHostPort(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}

export function RDSPage() {
  const { route, activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["data", activeRegion], queryFn: () => fetchDataOverview(activeRegion) });
  const dbs = q.data?.db_instances ?? [];
  const col = useResourceCollection({
    items: dbs,
    filterText: (d) => `${d.DBInstanceIdentifier || ""} ${d.Engine || ""} ${d.DBInstanceStatus || ""}`,
  });
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [dbId, setDbId] = useState("");
  const [engine, setEngine] = useState("postgres");
  const [user, setUser] = useState("admin");
  const [pass, setPass] = useState("ArenaPass123!");
  const [busy, setBusy] = useState(false);

  if (route.view === "proxies") return <TCPProxySection kind="rds" />;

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
        selectedItems={dbs.filter((d) => d.DBInstanceIdentifier === selectedId)}
        onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.DBInstanceIdentifier || null)}
        trackBy="DBInstanceIdentifier"
        header={
          <Header
            variant="h1"
            counter={`(${col.filteredItems.length}/${dbs.length})`}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => q.refetch()} />
                <Button disabled={!selectedId} onClick={() => selectedId && run("Deleted DB instance", () => awsQuery("rds", "DeleteDBInstance", { DBInstanceIdentifier: selectedId, SkipFinalSnapshot: true }, activeRegion))}>Delete</Button>
                <Button variant="primary" onClick={() => { setDbId(""); setCreateOpen(true); }}>Create database</Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="rds" size="md" /><span>Databases</span></span>
          </Header>
        }
        filter={col.filterControl("Filter databases")}
        pagination={col.paginationControl()}
        preferences={col.preferencesControl()}
        items={col.pageItems}
        columnDefinitions={[
          { id: "id", header: "DB identifier", cell: (d) => <ResourceLabel type="db-instance" name={d.DBInstanceIdentifier || "—"} /> },
          { id: "eng", header: "Engine", cell: (d) => d.Engine || "—" },
          { id: "st", header: "Status", cell: (d) => <StatusIndicator type="success">{d.DBInstanceStatus || "available"}</StatusIndicator> },
          { id: "ep", header: "Endpoint", cell: (d) => d.Address ? `${d.Address}:${d.Port || ""}` : "—" },
        ]}
        empty={<Box textAlign="center">No RDS databases yet.</Box>}
      />

      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header="Create DB instance"
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setCreateOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => run("Created DB instance", async () => { await awsQuery("rds", "CreateDBInstance", { DBInstanceIdentifier: dbId.trim(), DBInstanceClass: "db.t3.micro", Engine: engine, MasterUsername: user, MasterUserPassword: pass, AllocatedStorage: 20 }, activeRegion); setCreateOpen(false); })}>Create database</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          <FormField label="DB instance identifier"><Input value={dbId} onChange={({ detail }) => setDbId(detail.value)} placeholder="app-pg" /></FormField>
          <FormField label="Engine"><Select selectedOption={{ value: engine, label: engine }} onChange={({ detail }) => setEngine(detail.selectedOption.value || "postgres")} options={[{ value: "postgres", label: "PostgreSQL" }, { value: "mysql", label: "MySQL" }]} /></FormField>
          <FormField label="Master username"><Input value={user} onChange={({ detail }) => setUser(detail.value)} /></FormField>
          <FormField label="Master password"><Input type="password" value={pass} onChange={({ detail }) => setPass(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
