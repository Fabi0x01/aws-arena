import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import Multiselect from "@cloudscape-design/components/multiselect";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import {
  attachTCPProxy,
  fetchDataOverview,
  fetchRDSExtras,
  setTCPProxyHostPort,
} from "../api";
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
  const [upstream, setUpstream] = useState(kind === "rds" ? "127.0.0.1:5432" : "127.0.0.1:6379");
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

function RDSSnapshotsView() {
  const { route, activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["rds-extras", activeRegion], queryFn: () => fetchRDSExtras(activeRegion) });
  const snapshots = q.data?.snapshots ?? [];
  const col = useResourceCollection({
    items: snapshots,
    filterText: (s) => `${s.DBSnapshotIdentifier || ""} ${s.DBInstanceIdentifier || ""} ${s.Status || ""}`,
  });
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const lastDeepLinkRef = useRef<string | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    const rid = route.resourceId;
    if (!rid) {
      lastDeepLinkRef.current = null;
      return;
    }
    const key = `${activeRegion}:${rid}`;
    if (lastDeepLinkRef.current === key) return;
    const match = snapshots.find((s) => s.DBSnapshotIdentifier === rid || s.DBInstanceIdentifier === rid);
    if (match?.DBSnapshotIdentifier) {
      lastDeepLinkRef.current = key;
      setSelectedId(match.DBSnapshotIdentifier);
    }
  }, [route.resourceId, activeRegion, snapshots]);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try { await fn(); notifySuccess(label); await qc.invalidateQueries({ queryKey: ["rds-extras"] }); }
    catch (e) { notifyError(`${label} failed`, e instanceof Error ? e.message : String(e)); }
    finally { setBusy(false); }
  };

  return (
    <Table
      loading={q.isLoading}
      selectionType="single"
      selectedItems={snapshots.filter((s) => s.DBSnapshotIdentifier === selectedId)}
      onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.DBSnapshotIdentifier || null)}
      trackBy="DBSnapshotIdentifier"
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
                  run("Deleted DB snapshot", async () => {
                    await awsQuery("rds", "DeleteDBSnapshot", { DBSnapshotIdentifier: selectedId }, activeRegion);
                    setSelectedId(null);
                  })
                }
              >
                Delete snapshot
              </Button>
            </SpaceBetween>
          }
        >
          <span className="aws-page-title-wrap"><ServiceIcon id="rds" size="md" /><span>RDS Snapshots</span></span>
        </Header>
      }
      filter={col.filterControl("Filter snapshots")}
      pagination={col.paginationControl()}
      preferences={col.preferencesControl()}
      items={col.pageItems}
      columnDefinitions={[
        { id: "id", header: "Snapshot ID", cell: (s) => s.DBSnapshotIdentifier || "—" },
        { id: "db", header: "DB instance", cell: (s) => s.DBInstanceIdentifier || "—" },
        { id: "eng", header: "Engine", cell: (s) => s.Engine || "—" },
        { id: "st", header: "Status", cell: (s) => <StatusIndicator type="success">{s.Status || "available"}</StatusIndicator> },
      ]}
      empty={<Box textAlign="center">No RDS snapshots yet.</Box>}
    />
  );
}

function RDSGroupsView() {
  const { activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["rds-extras", activeRegion], queryFn: () => fetchRDSExtras(activeRegion) });
  const vpcQ = useVPCOverview();
  const subnetGroups = q.data?.subnet_groups ?? [];
  const paramGroups = q.data?.parameter_groups ?? [];
  const subnets = vpcQ.data?.subnets ?? [];

  const [pgOpen, setPgOpen] = useState(false);
  const [pgName, setPgName] = useState("");
  const [pgFamily, setPgFamily] = useState("postgres15");
  const [pgDesc, setPgDesc] = useState("Arena parameter group");
  const [sgOpen, setSgOpen] = useState(false);
  const [sgName, setSgName] = useState("");
  const [sgDesc, setSgDesc] = useState("Arena subnet group");
  const [sgSubnetIds, setSgSubnetIds] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try { await fn(); notifySuccess(label); await qc.invalidateQueries({ queryKey: ["rds-extras"] }); }
    catch (e) { notifyError(`${label} failed`, e instanceof Error ? e.message : String(e)); }
    finally { setBusy(false); }
  };

  return (
    <SpaceBetween size="l">
      <Table
        loading={q.isLoading}
        header={
          <Header
            variant="h1"
            counter={`(${paramGroups.length})`}
            actions={<Button variant="primary" onClick={() => { setPgName(""); setPgOpen(true); }}>Create parameter group</Button>}
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="rds" size="md" /><span>Parameter groups</span></span>
          </Header>
        }
        items={paramGroups}
        columnDefinitions={[
          { id: "name", header: "Name", cell: (p) => p.DBParameterGroupName || "—" },
          { id: "fam", header: "Family", cell: (p) => p.DBParameterGroupFamily || "—" },
          { id: "desc", header: "Description", cell: (p) => p.Description || "—" },
          {
            id: "act",
            header: "Action",
            cell: (p) => (
              <Button
                variant="inline-link"
                onClick={() => p.DBParameterGroupName && run("Deleted parameter group", () => awsQuery("rds", "DeleteDBParameterGroup", { DBParameterGroupName: p.DBParameterGroupName }, activeRegion))}
              >
                Delete
              </Button>
            ),
          },
        ]}
        empty={<Box textAlign="center">No parameter groups.</Box>}
      />

      <Table
        loading={q.isLoading}
        header={
          <Header
            variant="h2"
            counter={`(${subnetGroups.length})`}
            actions={<Button onClick={() => { setSgName(""); setSgSubnetIds(subnets.slice(0, 2).map((s) => s.id)); setSgOpen(true); }}>Create subnet group</Button>}
          >
            DB subnet groups
          </Header>
        }
        items={subnetGroups}
        columnDefinitions={[
          { id: "name", header: "Name", cell: (s) => s.DBSubnetGroupName || "—" },
          { id: "vpc", header: "VPC ID", cell: (s) => <span className="aws-mono">{s.VpcId || "—"}</span> },
          { id: "st", header: "Status", cell: (s) => s.SubnetGroupStatus || "Complete" },
          {
            id: "act",
            header: "Action",
            cell: (s) => (
              <Button
                variant="inline-link"
                onClick={() => s.DBSubnetGroupName && run("Deleted subnet group", () => awsQuery("rds", "DeleteDBSubnetGroup", { DBSubnetGroupName: s.DBSubnetGroupName }, activeRegion))}
              >
                Delete
              </Button>
            ),
          },
        ]}
        empty={<Box textAlign="center">No DB subnet groups.</Box>}
      />

      <Modal
        visible={pgOpen}
        onDismiss={() => setPgOpen(false)}
        header="Create DB parameter group"
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setPgOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => run("Created parameter group", async () => { await awsQuery("rds", "CreateDBParameterGroup", { DBParameterGroupName: pgName.trim(), DBParameterGroupFamily: pgFamily, Description: pgDesc }, activeRegion); setPgOpen(false); })}>Create</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          <FormField label="Name"><Input value={pgName} onChange={({ detail }) => setPgName(detail.value)} placeholder="app-pg15" /></FormField>
          <FormField label="Family"><Select selectedOption={{ value: pgFamily, label: pgFamily }} onChange={({ detail }) => setPgFamily(detail.selectedOption.value || "postgres15")} options={[{ value: "postgres15", label: "postgres15" }, { value: "postgres16", label: "postgres16" }, { value: "mysql8.0", label: "mysql8.0" }]} /></FormField>
          <FormField label="Description"><Input value={pgDesc} onChange={({ detail }) => setPgDesc(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={sgOpen}
        onDismiss={() => setSgOpen(false)}
        header="Create DB subnet group"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setSgOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!sgName.trim() || sgSubnetIds.length < 2}
                onClick={() =>
                  run("Created subnet group", async () => {
                    const params: Record<string, string | number | boolean> = {
                      DBSubnetGroupName: sgName.trim(),
                      DBSubnetGroupDescription: sgDesc,
                    };
                    sgSubnetIds.forEach((id, i) => {
                      params[`SubnetIds.member.${i + 1}`] = id;
                    });
                    await awsQuery("rds", "CreateDBSubnetGroup", params, activeRegion);
                    setSgOpen(false);
                  })
                }
              >
                Create
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Name"><Input value={sgName} onChange={({ detail }) => setSgName(detail.value)} placeholder="app-db-subnets" /></FormField>
          <FormField label="Description"><Input value={sgDesc} onChange={({ detail }) => setSgDesc(detail.value)} /></FormField>
          <FormField label="Subnets (select at least 2 across AZs)">
            <Multiselect
              selectedOptions={subnets.filter((s) => sgSubnetIds.includes(s.id)).map((s) => ({ value: s.id, label: `${s.id} (${s.cidr_block})` }))}
              onChange={({ detail }) => setSgSubnetIds(detail.selectedOptions.map((o) => o.value || "").filter(Boolean))}
              options={subnets.map((s) => ({ value: s.id, label: `${s.id} (${s.cidr_block})` }))}
              placeholder="Choose at least 2 subnets"
            />
          </FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}

export function RDSPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["data", activeRegion], queryFn: () => fetchDataOverview(activeRegion) });
  const dbs = q.data?.db_instances ?? [];
  const col = useResourceCollection({
    items: dbs,
    filterText: (d) => `${d.DBInstanceIdentifier || ""} ${d.Engine || ""} ${d.DBInstanceStatus || ""}`,
  });
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const lastDeepLinkRef = useRef<string | null>(null);
  const [panelTab, setPanelTab] = useState("overview");
  const [createOpen, setCreateOpen] = useState(false);
  const [dbId, setDbId] = useState("");
  const [engine, setEngine] = useState("postgres");
  const [user, setUser] = useState("admin");
  const [pass, setPass] = useState("ArenaPass123!");
  const [modClass, setModClass] = useState("db.t3.small");
  const [snapId, setSnapId] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    setSelectedId(null);
  }, [activeRegion, route.view]);

  useEffect(() => {
    const rid = route.resourceId;
    if (!rid) {
      lastDeepLinkRef.current = null;
      return;
    }
    if (route.view === "proxies" || route.view === "snapshots" || route.view === "groups") return;
    const key = `${activeRegion}:${route.view}:${rid}`;
    if (lastDeepLinkRef.current === key) return;
    const match = dbs.find((d) => d.DBInstanceIdentifier === rid);
    if (match?.DBInstanceIdentifier) {
      lastDeepLinkRef.current = key;
      setSelectedId(match.DBInstanceIdentifier);
    }
  }, [route.resourceId, route.view, activeRegion, dbs]);

  useEffect(() => {
    if (selectedId && dbs.length > 0 && !dbs.some((d) => d.DBInstanceIdentifier === selectedId)) {
      setSelectedId(null);
    }
  }, [dbs, selectedId]);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try { await fn(); notifySuccess(label); await qc.invalidateQueries({ queryKey: ["data"] }); await qc.invalidateQueries({ queryKey: ["rds-extras"] }); }
    catch (e) { notifyError(`${label} failed`, e instanceof Error ? e.message : String(e)); }
    finally { setBusy(false); }
  };

  useEffect(() => {
    if (route.view === "proxies" || route.view === "snapshots" || route.view === "groups") {
      clearSplitPanel();
      return;
    }
    const db = selectedId ? dbs.find((d) => d.DBInstanceIdentifier === selectedId) : undefined;
    if (!db) {
      clearSplitPanel();
      return;
    }
    const endpoint = db.Address ? `${db.Address}:${db.Port || (db.Engine === "mysql" ? "3306" : "5432")}` : "—";
    const sqlCmd = db.Engine === "mysql"
      ? `mysql -h ${db.Address || "127.0.0.1"} -P ${db.Port || "3306"} -u admin -p`
      : `psql -h ${db.Address || "127.0.0.1"} -p ${db.Port || "5432"} -U admin postgres`;

    setSplitPanel({
      header: `DB instance: ${db.DBInstanceIdentifier}`,
      content: (
        <Tabs
          activeTabId={panelTab}
          onChange={({ detail }) => setPanelTab(detail.activeTabId)}
          tabs={[
            {
              id: "overview",
              label: "Overview & SQL Helper",
              content: (
                <SpaceBetween size="m">
                  <KeyValuePairs
                    columns={3}
                    items={[
                      { label: "Engine", value: db.Engine || "—" },
                      { label: "Status", value: <StatusIndicator type="success">{db.DBInstanceStatus || "available"}</StatusIndicator> },
                      { label: "Endpoint", value: <span className="aws-mono">{endpoint}</span> },
                    ]}
                  />
                  <FormField label="Connection helper">
                    <Box variant="code">{sqlCmd}</Box>
                  </FormField>
                </SpaceBetween>
              ),
            },
            {
              id: "modify",
              label: "Modify & Reboot",
              content: (
                <SpaceBetween size="m">
                  <FormField label="DB instance class">
                    <Select
                      selectedOption={{ value: modClass, label: modClass }}
                      onChange={({ detail }) => setModClass(detail.selectedOption.value || "db.t3.small")}
                      options={[
                        { value: "db.t3.micro", label: "db.t3.micro" },
                        { value: "db.t3.small", label: "db.t3.small" },
                        { value: "db.t3.medium", label: "db.t3.medium" },
                      ]}
                    />
                  </FormField>
                  <SpaceBetween direction="horizontal" size="xs">
                    <Button
                      variant="primary"
                      loading={busy}
                      onClick={() => run("Modified DB instance", () => awsQuery("rds", "ModifyDBInstance", { DBInstanceIdentifier: db.DBInstanceIdentifier!, DBInstanceClass: modClass, ApplyImmediately: true }, activeRegion))}
                    >
                      Apply modification
                    </Button>
                    <Button
                      loading={busy}
                      onClick={() => run("Rebooted DB instance", () => awsQuery("rds", "RebootDBInstance", { DBInstanceIdentifier: db.DBInstanceIdentifier! }, activeRegion))}
                    >
                      Reboot instance
                    </Button>
                  </SpaceBetween>
                </SpaceBetween>
              ),
            },
            {
              id: "snapshot",
              label: "Create Snapshot",
              content: (
                <SpaceBetween size="m">
                  <FormField label="Snapshot identifier">
                    <Input value={snapId} onChange={({ detail }) => setSnapId(detail.value)} placeholder={`${db.DBInstanceIdentifier}-snap-1`} />
                  </FormField>
                  <Button
                    variant="primary"
                    loading={busy}
                    disabled={!snapId.trim()}
                    onClick={() =>
                      run("Created DB snapshot", async () => {
                        await awsQuery("rds", "CreateDBSnapshot", { DBInstanceIdentifier: db.DBInstanceIdentifier!, DBSnapshotIdentifier: snapId.trim() }, activeRegion);
                        setSnapId("");
                      })
                    }
                  >
                    Take snapshot
                  </Button>
                </SpaceBetween>
              ),
            },
          ]}
        />
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [route.view, selectedId, panelTab, q.data, modClass, snapId, busy, activeRegion]);

  if (route.view === "proxies") return <TCPProxySection kind="rds" />;
  if (route.view === "snapshots") return <RDSSnapshotsView />;
  if (route.view === "groups") return <RDSGroupsView />;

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
                <Button
                  disabled={!selectedId}
                  onClick={() =>
                    selectedId &&
                    run("Deleted DB instance", async () => {
                      await awsQuery("rds", "DeleteDBInstance", { DBInstanceIdentifier: selectedId, SkipFinalSnapshot: true }, activeRegion);
                      setSelectedId(null);
                    })
                  }
                >
                  Delete
                </Button>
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
          { id: "id", header: "DB identifier", cell: (d) => <ResourceLabel type="db-instance"><Link onFollow={() => setSelectedId(d.DBInstanceIdentifier || null)}>{d.DBInstanceIdentifier || "—"}</Link></ResourceLabel> },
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
