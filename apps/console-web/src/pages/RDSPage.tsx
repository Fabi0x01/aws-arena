import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import ExpandableSection from "@cloudscape-design/components/expandable-section";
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
import Tiles from "@cloudscape-design/components/tiles";
import Toggle from "@cloudscape-design/components/toggle";
import { RDSQueryEditorView } from "./rds/RDSQueryEditorView";
import {
  attachTCPProxy,
  fetchDataOverview,
  fetchRDSExtras,
  setTCPProxyHostPort,
} from "../api";
import { awsQuery } from "../awsClient";
import { ResourceLabel } from "../components/ResourceTable";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  AwsSubnetMultiselect,
  AwsSubnetSelect,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";
import { useVPCOverview } from "./VPCPage";

interface DBInstanceRow {
  DBInstanceIdentifier?: string;
  Engine?: string;
  EngineVersion?: string;
  DBInstanceStatus?: string;
  MasterUsername?: string;
  PubliclyAccessible?: string | boolean;
  Address?: string;
  Port?: number | string;
  LocalPort?: number | string;
}

interface RDSSnapshotRow {
  DBSnapshotIdentifier?: string;
  DBInstanceIdentifier?: string;
  Engine?: string;
  Status?: string;
}

interface RDSParamGroupRow {
  DBParameterGroupName?: string;
  DBParameterGroupFamily?: string;
  Description?: string;
}

interface RDSSubnetGroupRow {
  DBSubnetGroupName?: string;
  VpcId?: string;
  SubnetGroupStatus?: string;
}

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
            info={<AwsInfoLink service={kind} view="proxies" />}
            actions={<Button variant="primary" onClick={() => { setSubnetId(subnets[0]?.id || ""); setOpen(true); }}>Attach VPC TCP proxy</Button>}
          >
            {kind === "rds" ? "RDS" : "ElastiCache"} VPC TCP Proxies
          </Header>
        }
        items={proxies}
        columnDefinitions={[
          { id: "res", header: "Resource ID", cell: (p) => p.resource_id },
          { id: "ip", header: "VPC IP:Port", cell: (p) => <AwsCopyableValue value={`${p.private_ip}:${p.listen_port}`} copyLabel="VPC IP:Port" /> },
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
          <FormField label="Subnet">
            <AwsSubnetSelect
              subnets={subnets}
              value={subnetId}
              onChange={setSubnetId}
            />
          </FormField>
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
  const snapshots = (q.data?.snapshots ?? []) as RDSSnapshotRow[];
  const lastDeepLinkRef = useRef<string | null>(null);
  const [deleteTargets, setDeleteTargets] = useState<RDSSnapshotRow[] | null>(null);
  const [busy, setBusy] = useState(false);

  const columns = useMemo<AwsColumnDef<RDSSnapshotRow>[]>(
    () => [
      { id: "id", header: "Snapshot ID", alwaysVisible: true, sortValue: (s) => s.DBSnapshotIdentifier || "", cell: (s) => <AwsCopyableValue value={s.DBSnapshotIdentifier} copyLabel="Snapshot ID" /> },
      { id: "db", header: "DB instance", sortValue: (s) => s.DBInstanceIdentifier || "", cell: (s) => s.DBInstanceIdentifier || "—" },
      { id: "eng", header: "Engine", sortValue: (s) => s.Engine || "", cell: (s) => s.Engine || "—" },
      { id: "st", header: "Status", sortValue: (s) => s.Status || "available", cell: (s) => <StatusIndicator type="success">{s.Status || "available"}</StatusIndicator> },
    ],
    [],
  );

  const col = useAwsCollection<RDSSnapshotRow>({
    items: snapshots,
    columnDefinitions: columns,
    trackBy: (s) => s.DBSnapshotIdentifier || "",
    storageKey: "rds.snapshots",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter snapshots",
    filteringProperties: [
      { key: "id", propertyLabel: "Snapshot ID", getValue: (s) => s.DBSnapshotIdentifier },
      { key: "db", propertyLabel: "DB instance", getValue: (s) => s.DBInstanceIdentifier },
      { key: "engine", propertyLabel: "Engine", getValue: (s) => s.Engine },
      { key: "status", propertyLabel: "Status", getValue: (s) => s.Status || "available" },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No snapshots",
    emptySubtitle: "No RDS snapshots yet.",
    tableLabel: "RDS Snapshots",
  });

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
      col.setSelectedItems([match]);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [route.resourceId, activeRegion, snapshots]);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try { await fn(); notifySuccess(label); await qc.invalidateQueries({ queryKey: ["rds-extras"] }); }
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
            info={<AwsInfoLink service="rds" view="snapshots" />}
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
            <span className="aws-page-title-wrap"><ServiceIcon id="rds" size="md" /><span>RDS Snapshots</span></span>
          </Header>
        }
      />
      <AwsConfirmDeleteModal
        visible={deleteTargets !== null}
        title={`Delete snapshot${(deleteTargets?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="snapshot"
        resourceNames={(deleteTargets ?? []).map((s) => s.DBSnapshotIdentifier || "")}
        confirmWord="delete"
        loading={busy}
        onDismiss={() => setDeleteTargets(null)}
        onConfirm={() => {
          const items = deleteTargets ?? [];
          if (items.length === 0) return;
          void run(`Deleted ${items.length} snapshot(s)`, async () => {
            for (const s of items) {
              if (s.DBSnapshotIdentifier) {
                await awsQuery("rds", "DeleteDBSnapshot", { DBSnapshotIdentifier: s.DBSnapshotIdentifier }, activeRegion);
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

function RDSGroupsView() {
  const { activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["rds-extras", activeRegion], queryFn: () => fetchRDSExtras(activeRegion) });
  const vpcQ = useVPCOverview();
  const subnetGroups = (q.data?.subnet_groups ?? []) as RDSSubnetGroupRow[];
  const paramGroups = (q.data?.parameter_groups ?? []) as RDSParamGroupRow[];
  const subnets = vpcQ.data?.subnets ?? [];

  const [pgOpen, setPgOpen] = useState(false);
  const [pgName, setPgName] = useState("");
  const [pgFamily, setPgFamily] = useState("postgres16");
  const [pgDesc, setPgDesc] = useState("Arena parameter group");
  const [sgOpen, setSgOpen] = useState(false);
  const [sgName, setSgName] = useState("");
  const [sgDesc, setSgDesc] = useState("Arena subnet group");
  const [sgSubnetIds, setSgSubnetIds] = useState<string[]>([]);
  const [deletePgModal, setDeletePgModal] = useState<RDSParamGroupRow[] | null>(null);
  const [deleteSgModal, setDeleteSgModal] = useState<RDSSubnetGroupRow[] | null>(null);
  const [busy, setBusy] = useState(false);

  const pgColumns = useMemo<AwsColumnDef<RDSParamGroupRow>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, sortValue: (p) => p.DBParameterGroupName || "", cell: (p) => p.DBParameterGroupName || "—" },
      { id: "fam", header: "Family", sortValue: (p) => p.DBParameterGroupFamily || "", cell: (p) => p.DBParameterGroupFamily || "—" },
      { id: "desc", header: "Description", sortValue: (p) => p.Description || "", cell: (p) => p.Description || "—" },
    ],
    [],
  );

  const sgColumns = useMemo<AwsColumnDef<RDSSubnetGroupRow>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, sortValue: (s) => s.DBSubnetGroupName || "", cell: (s) => s.DBSubnetGroupName || "—" },
      { id: "vpc", header: "VPC ID", sortValue: (s) => s.VpcId || "", cell: (s) => <AwsCopyableValue value={s.VpcId} copyLabel="VPC ID" /> },
      { id: "st", header: "Status", sortValue: (s) => s.SubnetGroupStatus || "Complete", cell: (s) => s.SubnetGroupStatus || "Complete" },
    ],
    [],
  );

  const pgCol = useAwsCollection<RDSParamGroupRow>({
    items: paramGroups,
    columnDefinitions: pgColumns,
    trackBy: (p) => p.DBParameterGroupName || "",
    storageKey: "rds.param-groups",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter parameter groups",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (p) => p.DBParameterGroupName },
      { key: "family", propertyLabel: "Family", getValue: (p) => p.DBParameterGroupFamily },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No parameter groups",
    emptySubtitle: "No parameter groups.",
    tableLabel: "Parameter groups",
  });

  const sgCol = useAwsCollection<RDSSubnetGroupRow>({
    items: subnetGroups,
    columnDefinitions: sgColumns,
    trackBy: (s) => s.DBSubnetGroupName || "",
    storageKey: "rds.subnet-groups",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter subnet groups",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (s) => s.DBSubnetGroupName },
      { key: "vpc", propertyLabel: "VPC ID", getValue: (s) => s.VpcId },
      { key: "status", propertyLabel: "Status", getValue: (s) => s.SubnetGroupStatus || "Complete" },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No DB subnet groups",
    emptySubtitle: "No DB subnet groups.",
    tableLabel: "DB subnet groups",
  });

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try { await fn(); notifySuccess(label); await qc.invalidateQueries({ queryKey: ["rds-extras"] }); }
    catch (e) { notifyError(`${label} failed`, e instanceof Error ? e.message : String(e)); }
    finally { setBusy(false); }
  };

  return (
    <SpaceBetween size="l">
      <Table
        {...pgCol.tableProps}
        variant="container"
        stickyHeader={false}
        header={
          <Header
            variant="h1"
            counter={pgCol.headerCounter}
            info={<AwsInfoLink service="rds" view="groups" />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" ariaLabel="Refresh parameter groups" onClick={() => q.refetch()} />
                <ButtonDropdown
                  disabled={pgCol.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeletePgModal([...pgCol.selectedItems]);
                  }}
                  items={[{ id: "delete", text: pgCol.selectedItems.length > 1 ? `Delete (${pgCol.selectedItems.length})` : "Delete" }]}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => { setPgName(""); setPgOpen(true); }}>Create parameter group</Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="rds" size="md" /><span>Parameter groups</span></span>
          </Header>
        }
      />

      <Table
        {...sgCol.tableProps}
        variant="container"
        stickyHeader={false}
        header={
          <Header
            variant="h2"
            counter={sgCol.headerCounter}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <ButtonDropdown
                  disabled={sgCol.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteSgModal([...sgCol.selectedItems]);
                  }}
                  items={[{ id: "delete", text: sgCol.selectedItems.length > 1 ? `Delete (${sgCol.selectedItems.length})` : "Delete" }]}
                >
                  Actions
                </ButtonDropdown>
                <Button onClick={() => { setSgName(""); setSgSubnetIds(subnets.slice(0, 2).map((s) => s.id)); setSgOpen(true); }}>Create subnet group</Button>
              </SpaceBetween>
            }
          >
            DB subnet groups
          </Header>
        }
      />

      <AwsConfirmDeleteModal
        visible={deletePgModal !== null}
        title={`Delete parameter group${(deletePgModal?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="parameter group"
        resourceNames={(deletePgModal ?? []).map((p) => p.DBParameterGroupName || "")}
        confirmWord="delete"
        loading={busy}
        onDismiss={() => setDeletePgModal(null)}
        onConfirm={() => {
          const items = deletePgModal ?? [];
          if (items.length === 0) return;
          void run(`Deleted ${items.length} parameter group(s)`, async () => {
            for (const p of items) {
              if (p.DBParameterGroupName) {
                await awsQuery("rds", "DeleteDBParameterGroup", { DBParameterGroupName: p.DBParameterGroupName }, activeRegion);
              }
            }
            pgCol.setSelectedItems([]);
            setDeletePgModal(null);
          });
        }}
      />

      <AwsConfirmDeleteModal
        visible={deleteSgModal !== null}
        title={`Delete subnet group${(deleteSgModal?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="subnet group"
        resourceNames={(deleteSgModal ?? []).map((s) => s.DBSubnetGroupName || "")}
        confirmWord="delete"
        loading={busy}
        onDismiss={() => setDeleteSgModal(null)}
        onConfirm={() => {
          const items = deleteSgModal ?? [];
          if (items.length === 0) return;
          void run(`Deleted ${items.length} subnet group(s)`, async () => {
            for (const s of items) {
              if (s.DBSubnetGroupName) {
                await awsQuery("rds", "DeleteDBSubnetGroup", { DBSubnetGroupName: s.DBSubnetGroupName }, activeRegion);
              }
            }
            sgCol.setSelectedItems([]);
            setDeleteSgModal(null);
          });
        }}
      />

      <Modal
        visible={pgOpen}
        onDismiss={() => setPgOpen(false)}
        header="Create DB parameter group"
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setPgOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => run("Created parameter group", async () => { await awsQuery("rds", "CreateDBParameterGroup", { DBParameterGroupName: pgName.trim(), DBParameterGroupFamily: pgFamily, Description: pgDesc }, activeRegion); setPgOpen(false); })}>Create</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          <FormField label="Name"><Input value={pgName} onChange={({ detail }) => setPgName(detail.value)} placeholder="app-pg15" /></FormField>
          <FormField label="Family"><Select selectedOption={{ value: pgFamily, label: pgFamily }} onChange={({ detail }) => setPgFamily(detail.selectedOption.value || "postgres16")} options={[{ value: "postgres17", label: "postgres17" }, { value: "postgres16", label: "postgres16" }, { value: "postgres15", label: "postgres15" }, { value: "mysql8.4", label: "mysql8.4" }, { value: "mysql8.0", label: "mysql8.0" }, { value: "mariadb11.4", label: "mariadb11.4" }]} /></FormField>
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
            <AwsSubnetMultiselect
              subnets={subnets}
              values={sgSubnetIds}
              onChange={setSgSubnetIds}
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
  useLayoutContentType(route.view === "groups" ? "default" : "table");

  const q = useQuery({ queryKey: ["data", activeRegion], queryFn: () => fetchDataOverview(activeRegion) });
  const dbs = (q.data?.db_instances ?? []) as DBInstanceRow[];
  const selectDbRef = useRef<((items: readonly DBInstanceRow[]) => void) | null>(null);

  const dbColumns = useMemo<AwsColumnDef<DBInstanceRow>[]>(
    () => [
      {
        id: "id",
        header: "DB identifier",
        alwaysVisible: true,
        sortValue: (d) => d.DBInstanceIdentifier || "",
        cell: (d) => (
          <ResourceLabel type="db-instance">
            <Link onFollow={() => selectDbRef.current?.([d])}>{d.DBInstanceIdentifier || "—"}</Link>
          </ResourceLabel>
        ),
      },
      { id: "eng", header: "Engine", sortValue: (d) => d.Engine || "", cell: (d) => d.Engine || "—" },
      { id: "st", header: "Status", sortValue: (d) => d.DBInstanceStatus || "available", cell: (d) => <StatusIndicator type="success">{d.DBInstanceStatus || "available"}</StatusIndicator> },
      {
        id: "ep",
        header: "Endpoint",
        sortValue: (d) => (d.Address ? `${d.Address}:${d.Port || ""}` : ""),
        cell: (d) => <AwsCopyableValue value={d.Address ? `${d.Address}:${d.Port || ""}` : undefined} copyLabel="Endpoint" />,
      },
    ],
    [],
  );

  const col = useAwsCollection<DBInstanceRow>({
    items: dbs,
    columnDefinitions: dbColumns,
    trackBy: (d) => d.DBInstanceIdentifier || "",
    storageKey: "rds.databases",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter databases",
    filteringProperties: [
      { key: "id", propertyLabel: "DB identifier", getValue: (d) => d.DBInstanceIdentifier },
      { key: "engine", propertyLabel: "Engine", getValue: (d) => d.Engine },
      { key: "status", propertyLabel: "Status", getValue: (d) => d.DBInstanceStatus || "available" },
      { key: "endpoint", propertyLabel: "Endpoint", getValue: (d) => (d.Address ? `${d.Address}:${d.Port || ""}` : "") },
    ],
    resetKey: `${activeRegion}:${route.view}`,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No databases",
    emptySubtitle: "No RDS databases yet.",
    emptyAction: <Button variant="primary" onClick={() => { setDbId(""); setCreateOpen(true); }}>Create database</Button>,
    tableLabel: "Databases",
  });
  selectDbRef.current = col.setSelectedItems;

  const selectedId = col.selectedItems.length === 1 ? (col.selectedItems[0].DBInstanceIdentifier || null) : null;
  const lastDeepLinkRef = useRef<string | null>(null);
  const [panelTab, setPanelTab] = useState("overview");
  const [createOpen, setCreateOpen] = useState(false);
  const [deleteTargets, setDeleteTargets] = useState<DBInstanceRow[] | null>(null);
  const [dbId, setDbId] = useState("");
  const [engine, setEngine] = useState("postgres");
  const [engineVersion, setEngineVersion] = useState("16.8");
  const [publiclyAccessible, setPubliclyAccessible] = useState(true);
  const [user, setUser] = useState("admin");
  const [pass, setPass] = useState("ArenaPass123!");
  const [modClass, setModClass] = useState("db.t3.small");
  const [snapId, setSnapId] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    col.setSelectedItems([]);
    // eslint-disable-next-line react-hooks/exhaustive-deps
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
      col.setSelectedItems([match]);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [route.resourceId, route.view, activeRegion, dbs]);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try { await fn(); notifySuccess(label); await qc.invalidateQueries({ queryKey: ["data"] }); await qc.invalidateQueries({ queryKey: ["rds-extras"] }); }
    catch (e) { notifyError(`${label} failed`, e instanceof Error ? e.message : String(e)); }
    finally { setBusy(false); }
  };

  useEffect(() => {
    if (route.view === "proxies" || route.view === "snapshots" || route.view === "groups" || route.view === "query-editor") {
      clearSplitPanel();
      return;
    }
    const db = selectedId ? dbs.find((d) => d.DBInstanceIdentifier === selectedId) : undefined;
    if (!db) {
      clearSplitPanel();
      return;
    }
    const isMySQLFamily = (db.Engine || "").toLowerCase().includes("mysql") || (db.Engine || "").toLowerCase().includes("mariadb");
    const dbUser = db.MasterUsername || "admin";
    const endpoint = db.Address ? `${db.Address}:${db.Port || (isMySQLFamily ? "3306" : "5432")}` : "—";
    const localPort = db.LocalPort ? String(db.LocalPort) : "";
    const hostForCmd = localPort ? "127.0.0.1" : (db.Address || "127.0.0.1");
    const portForCmd = localPort || String(db.Port || (isMySQLFamily ? "3306" : "5432"));
    const sqlCmd = isMySQLFamily
      ? `mysql -h ${hostForCmd} -P ${portForCmd} -u ${dbUser} -p`
      : `psql -h ${hostForCmd} -p ${portForCmd} -U ${dbUser} postgres`;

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
                      { label: "Engine", value: `${db.Engine || "—"}${db.EngineVersion ? ` ${db.EngineVersion}` : ""}` },
                      { label: "Status", value: <StatusIndicator type="success">{db.DBInstanceStatus || "available"}</StatusIndicator> },
                      { label: "VPC Endpoint", value: <AwsCopyableValue value={endpoint !== "—" ? endpoint : undefined} copyLabel="Endpoint" /> },
                      { label: "Host access", value: localPort ? <AwsCopyableValue value={`127.0.0.1:${localPort}`} copyLabel="Host endpoint" /> : "VPC-only (private)" },
                    ]}
                  />
                  <FormField
                    label="Connection helper"
                    description={localPort ? "Connects directly from your host via the published local port." : "Private instance: run this command from inside the VPC (EC2 Connect / CloudShell)."}
                  >
                    <AwsCopyableValue value={sqlCmd} copyLabel="Connection command" />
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
                    <Button
                      loading={busy}
                      onClick={() => {
                        const repId = `${db.DBInstanceIdentifier}-rr-${Date.now().toString().slice(-4)}`;
                        void run(`Created read replica ${repId}`, () =>
                          awsQuery("rds", "CreateDBInstanceReadReplica", {
                            DBInstanceIdentifier: repId,
                            SourceDBInstanceIdentifier: db.DBInstanceIdentifier!,
                          }, activeRegion),
                        );
                      }}
                    >
                      Create read replica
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
  if (route.view === "query-editor") return <RDSQueryEditorView defaultResourceArn={dbs[0]?.DBInstanceArn || ""} />;

  if (route.view === "dashboard") {
    const pgCount = dbs.filter((d) => (d.Engine || "").toLowerCase().includes("postgres")).length;
    const mysqlCount = dbs.filter((d) => (d.Engine || "").toLowerCase().includes("mysql")).length;
    const availCount = dbs.filter((d) => (d.DBInstanceStatus || "available").toLowerCase() === "available").length;
    return (
      <SpaceBetween size="l">
        <Header
          variant="h1"
          info={<AwsInfoLink service="rds" view="dashboard" />}
          description="Monitor and manage your Amazon RDS databases, snapshots, and connectivity."
          actions={
            <SpaceBetween direction="horizontal" size="xs">
              <Button iconName="refresh" ariaLabel="Refresh dashboard" onClick={() => q.refetch()} />
              <Button variant="primary" onClick={() => { setDbId(""); setCreateOpen(true); }}>Create database</Button>
            </SpaceBetween>
          }
        >
          <span className="aws-page-title-wrap"><ServiceIcon id="rds" size="md" /><span>RDS Dashboard</span></span>
        </Header>
        <Container header={<Header variant="h2">Resources ({activeRegion})</Header>}>
          <ColumnLayout columns={4} variant="text-grid">
            <div>
              <Box variant="awsui-key-label">DB instances</Box>
              <Link href="#rds/databases" fontSize="display-l">{dbs.length}</Link>
            </div>
            <div>
              <Box variant="awsui-key-label">Available</Box>
              <Box fontSize="display-l" fontWeight="bold">{availCount}</Box>
            </div>
            <div>
              <Box variant="awsui-key-label">PostgreSQL</Box>
              <Box fontSize="display-l" fontWeight="bold">{pgCount}</Box>
            </div>
            <div>
              <Box variant="awsui-key-label">MySQL</Box>
              <Box fontSize="display-l" fontWeight="bold">{mysqlCount}</Box>
            </div>
          </ColumnLayout>
        </Container>
        <Container header={<Header variant="h2">Quick actions</Header>}>
          <SpaceBetween direction="horizontal" size="s">
            <Button onClick={() => { setDbId(""); setCreateOpen(true); }}>Create database</Button>
            <Button href="#rds/snapshots">View snapshots</Button>
            <Button href="#rds/groups">Subnet &amp; parameter groups</Button>
            <Button href="#rds/proxies">VPC TCP proxies</Button>
          </SpaceBetween>
        </Container>
      </SpaceBetween>
    );
  }

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create database"
        description="Launch a managed relational database instance in your active region."
        service="rds"
        view="databases"
        iconId="rds"
        submitLabel="Create database"
        loading={busy}
        submitDisabled={!dbId.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() =>
          void run("Created DB instance", async () => {
            await awsQuery(
              "rds",
              "CreateDBInstance",
              {
                DBInstanceIdentifier: dbId.trim(),
                DBInstanceClass: "db.t3.micro",
                Engine: engine,
                EngineVersion: engineVersion,
                PubliclyAccessible: publiclyAccessible,
                MasterUsername: user,
                MasterUserPassword: pass,
                AllocatedStorage: 20,
              },
              activeRegion,
            );
            setCreateOpen(false);
          })
        }
        summary={
          <Container header={<Header variant="h2">Summary</Header>}>
            <KeyValuePairs
              items={[
                { label: "DB identifier", value: dbId.trim() || "—" },
                { label: "Engine", value: `${engine === "mysql" ? "MySQL" : engine === "mariadb" ? "MariaDB" : "PostgreSQL"} ${engineVersion}` },
                { label: "Public access", value: publiclyAccessible ? "Yes (127.0.0.1 local port)" : "No (VPC-only)" },
                { label: "Instance class", value: "db.t3.micro" },
                { label: "Storage", value: "20 GiB gp3" },
                { label: "Region", value: activeRegion },
              ]}
            />
          </Container>
        }
      >
        <Container header={<Header variant="h2">Engine options</Header>}>
          <SpaceBetween size="m">
            <FormField label="Engine type">
              <Tiles
                value={engine}
                onChange={({ detail }) => {
                  const next = detail.value || "postgres";
                  setEngine(next);
                  setEngineVersion(next === "mysql" ? "8.0.41" : next === "mariadb" ? "11.4.5" : "16.8");
                }}
                columns={3}
                items={[
                  { value: "postgres", label: "PostgreSQL", description: "Open source object-relational database system." },
                  { value: "mysql", label: "MySQL", description: "Popular open source relational database." },
                  { value: "mariadb", label: "MariaDB", description: "Community-developed MySQL-compatible database." },
                ]}
              />
            </FormField>
            <FormField label="Engine version">
              <Select
                selectedOption={{ value: engineVersion, label: engineVersion }}
                onChange={({ detail }) => setEngineVersion(detail.selectedOption.value || "16.8")}
                options={
                  engine === "mysql"
                    ? [
                        { value: "8.0.41", label: "8.0.41 (mysql:8.0)" },
                        { value: "8.4.4", label: "8.4.4 (mysql:8.4)" },
                      ]
                    : engine === "mariadb"
                      ? [{ value: "11.4.5", label: "11.4.5 (mariadb:11)" }]
                      : [
                          { value: "17.4", label: "17.4 (postgres:17-alpine)" },
                          { value: "16.8", label: "16.8 (postgres:16-alpine)" },
                          { value: "15.10", label: "15.10 (postgres:15-alpine)" },
                        ]
                }
              />
            </FormField>
            <FormField label="Connectivity">
              <Toggle checked={publiclyAccessible} onChange={({ detail }) => setPubliclyAccessible(detail.checked)}>
                Publicly accessible (binds a local 127.0.0.1 port for direct host psql/mysql access)
              </Toggle>
            </FormField>
          </SpaceBetween>
        </Container>
        <Container header={<Header variant="h2">Settings</Header>}>
          <SpaceBetween size="m">
            <FormField label="DB instance identifier" description="Must be unique for your account in this region.">
              <Input value={dbId} onChange={({ detail }) => setDbId(detail.value)} placeholder="app-pg" />
            </FormField>
            <ColumnLayout columns={2}>
              <FormField label="Master username">
                <Input value={user} onChange={({ detail }) => setUser(detail.value)} />
              </FormField>
              <FormField label="Master password">
                <Input type="password" value={pass} onChange={({ detail }) => setPass(detail.value)} />
              </FormField>
            </ColumnLayout>
          </SpaceBetween>
        </Container>
        <Container header={<Header variant="h2">Instance configuration &amp; storage</Header>}>
          <KeyValuePairs
            columns={3}
            items={[
              { label: "DB instance class", value: "db.t3.micro (2 vCPU, 1 GiB RAM)" },
              { label: "Allocated storage", value: "20 GiB General Purpose SSD (gp3)" },
              { label: "Template", value: "Free tier / Dev & Test" },
            ]}
          />
          <Box margin={{ top: "m" }}>
            <ExpandableSection headerText="Additional configuration">
              <Box color="text-body-secondary">
                Automated backups, default VPC security group, and encryption at rest are configured with Arena defaults.
              </Box>
            </ExpandableSection>
          </Box>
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
            info={<AwsInfoLink service="rds" view="databases" />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" ariaLabel="Refresh databases" onClick={() => q.refetch()} />
                <ButtonDropdown
                  disabled={col.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "reboot" && selectedId) {
                      void run("Rebooted DB instance", () => awsQuery("rds", "RebootDBInstance", { DBInstanceIdentifier: selectedId }, activeRegion));
                    } else if (detail.id === "snapshot" && selectedId) {
                      setPanelTab("snapshot");
                    } else if (detail.id === "delete") {
                      setDeleteTargets([...col.selectedItems]);
                    }
                  }}
                  items={[
                    { id: "reboot", text: "Reboot", disabled: !selectedId },
                    { id: "snapshot", text: "Take snapshot", disabled: !selectedId },
                    { id: "delete", text: col.selectedItems.length > 1 ? `Delete (${col.selectedItems.length})` : "Delete" },
                  ]}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => { setDbId(""); setCreateOpen(true); }}>Create database</Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="rds" size="md" /><span>Databases</span></span>
          </Header>
        }
      />

      <AwsConfirmDeleteModal
        visible={deleteTargets !== null}
        title={`Delete database${(deleteTargets?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="DB instance"
        resourceNames={(deleteTargets ?? []).map((d) => d.DBInstanceIdentifier || "")}
        confirmWord={(deleteTargets?.length ?? 0) === 1 ? "delete me" : "delete"}
        loading={busy}
        onDismiss={() => setDeleteTargets(null)}
        onConfirm={() => {
          const items = deleteTargets ?? [];
          if (items.length === 0) return;
          void run(`Deleted ${items.length} DB instance(s)`, async () => {
            for (const d of items) {
              if (d.DBInstanceIdentifier) {
                await awsQuery("rds", "DeleteDBInstance", { DBInstanceIdentifier: d.DBInstanceIdentifier, SkipFinalSnapshot: true }, activeRegion);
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
