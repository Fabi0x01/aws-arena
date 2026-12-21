import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import { awsJson, awsQuery, extractXmlBlocks } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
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

interface RedshiftClusterRow {
  ClusterIdentifier?: string;
  NodeType?: string;
  ClusterStatus?: string;
  DBName?: string;
  MasterUsername?: string;
  Address?: string;
  Port?: string;
}

export function RedshiftPage() {
  const { activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();

  useLayoutContentType("table");

  const q = useQuery({
    queryKey: ["redshift", activeRegion],
    queryFn: async () => {
      const xml = await awsQuery("redshift", "DescribeClusters", {}, activeRegion);
      return extractXmlBlocks(xml, "Cluster", [
        "ClusterIdentifier",
        "NodeType",
        "ClusterStatus",
        "DBName",
        "MasterUsername",
        "Address",
        "Port",
      ]) as RedshiftClusterRow[];
    },
  });

  const clusters = q.data ?? [];
  const selectRef = useRef<((items: readonly RedshiftClusterRow[]) => void) | null>(null);

  const columns = useMemo<AwsColumnDef<RedshiftClusterRow>[]>(
    () => [
      {
        id: "id",
        header: "Cluster identifier",
        alwaysVisible: true,
        sortValue: (c) => c.ClusterIdentifier || "",
        cell: (c) => (
          <ResourceLabel type="redshift-cluster">
            <Link onFollow={() => selectRef.current?.([c])}>{c.ClusterIdentifier || "—"}</Link>
          </ResourceLabel>
        ),
      },
      { id: "node", header: "Node type", sortValue: (c) => c.NodeType || "", cell: (c) => c.NodeType || "—" },
      { id: "db", header: "Database", sortValue: (c) => c.DBName || "", cell: (c) => c.DBName || "—" },
      {
        id: "status",
        header: "Status",
        sortValue: (c) => c.ClusterStatus || "available",
        cell: (c) => (
          <StatusIndicator type={c.ClusterStatus === "available" || !c.ClusterStatus ? "success" : "in-progress"}>
            {c.ClusterStatus || "available"}
          </StatusIndicator>
        ),
      },
      {
        id: "endpoint",
        header: "Endpoint",
        defaultVisible: false,
        sortValue: (c) => (c.Address ? `${c.Address}:${c.Port || "5439"}` : ""),
        cell: (c) => (
          <AwsCopyableValue
            value={c.Address ? `${c.Address}:${c.Port || "5439"}` : undefined}
            copyLabel="Endpoint"
          />
        ),
      },
    ],
    [],
  );

  const [createOpen, setCreateOpen] = useState(false);
  const [deleteTargets, setDeleteTargets] = useState<RedshiftClusterRow[] | null>(null);
  const [id, setId] = useState("");
  const [nodeType, setNodeType] = useState("dc2.large");
  const [dbName, setDbName] = useState("dev");
  const [user, setUser] = useState("awsuser");
  const [pass, setPass] = useState("ArenaRedshift1!");
  const [querySql, setQuerySql] = useState("SELECT 1 AS ok");
  const [queryOut, setQueryOut] = useState<string>("");
  const [busy, setBusy] = useState(false);

  const col = useAwsCollection<RedshiftClusterRow>({
    items: clusters,
    columnDefinitions: columns,
    trackBy: (c) => c.ClusterIdentifier || "",
    storageKey: "redshift.clusters",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter Redshift clusters",
    filteringProperties: [
      { key: "id", propertyLabel: "Cluster identifier", getValue: (c) => c.ClusterIdentifier },
      { key: "nodeType", propertyLabel: "Node type", getValue: (c) => c.NodeType },
      { key: "database", propertyLabel: "Database", getValue: (c) => c.DBName },
      { key: "status", propertyLabel: "Status", getValue: (c) => c.ClusterStatus || "available" },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No Redshift clusters",
    emptySubtitle: "No Redshift clusters found.",
    emptyAction: <Button variant="primary" onClick={() => setCreateOpen(true)}>Create cluster</Button>,
    tableLabel: "Amazon Redshift Clusters",
  });
  selectRef.current = col.setSelectedItems;

  const runRedshiftQuery = async (c: RedshiftClusterRow) => {
    if (!c.ClusterIdentifier || !querySql.trim()) return;
    setBusy(true);
    try {
      const exec = await awsJson<{ Id?: string }>("redshift-data", "RedshiftData", "ExecuteStatement", {
        ClusterIdentifier: c.ClusterIdentifier,
        Database: c.DBName || "dev",
        Sql: querySql,
      }, "1.1", activeRegion);
      if (exec.Id) {
        const res = await awsJson<Record<string, unknown>>("redshift-data", "RedshiftData", "GetStatementResult", { Id: exec.Id }, "1.1", activeRegion);
        setQueryOut(JSON.stringify(res, null, 2));
      }
      notifySuccess("Executed Redshift SQL");
    } catch (e) {
      notifyError("Query failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const createSnapshot = async (c: RedshiftClusterRow) => {
    if (!c.ClusterIdentifier) return;
    setBusy(true);
    try {
      const snapId = `${c.ClusterIdentifier}-snap-${Date.now().toString().slice(-6)}`;
      await awsQuery("redshift", "CreateClusterSnapshot", {
        ClusterIdentifier: c.ClusterIdentifier,
        SnapshotIdentifier: snapId,
      }, activeRegion);
      notifySuccess(`Created snapshot ${snapId}`);
    } catch (e) {
      notifyError("Snapshot failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (col.selectedItems.length !== 1) {
      clearSplitPanel();
      return;
    }
    const c = col.selectedItems[0];
    const endpoint = c.Address ? `${c.Address}:${c.Port || "5439"}` : "";
    const connStr = `psql -h ${c.Address || "127.0.0.1"} -p ${c.Port || "5439"} -U ${c.MasterUsername || "awsuser"} -d ${c.DBName || "dev"}`;

    setSplitPanel({
      header: `Cluster: ${c.ClusterIdentifier || ""}`,
      content: (
        <Tabs
          tabs={[
            {
              id: "properties",
              label: "Properties",
              content: (
                <SpaceBetween size="s">
                  <KeyValuePairs
                    columns={2}
                    items={[
                      { label: "Cluster identifier", value: <AwsCopyableValue value={c.ClusterIdentifier} copyLabel="Cluster identifier" /> },
                      { label: "Status", value: <StatusIndicator type={c.ClusterStatus === "available" || !c.ClusterStatus ? "success" : "in-progress"}>{c.ClusterStatus || "available"}</StatusIndicator> },
                      { label: "Node type", value: c.NodeType || "—" },
                      { label: "Database name", value: c.DBName || "—" },
                      { label: "Master username", value: c.MasterUsername || "—" },
                      { label: "Endpoint", value: <AwsCopyableValue value={endpoint || undefined} copyLabel="Endpoint" /> },
                    ]}
                  />
                  <Button loading={busy} onClick={() => void createSnapshot(c)}>Create snapshot</Button>
                </SpaceBetween>
              ),
            },
            {
              id: "configuration",
              label: "Configuration",
              content: (
                <SpaceBetween size="s">
                  <FormField label="Connection string (psql)">
                    <AwsCopyableValue value={connStr} copyLabel="Connection string" />
                  </FormField>
                </SpaceBetween>
              ),
            },
            {
              id: "query-editor",
              label: "Query editor",
              content: (
                <SpaceBetween size="s">
                  <FormField label="SQL statement">
                    <Textarea rows={3} value={querySql} onChange={({ detail }) => setQuerySql(detail.value)} />
                  </FormField>
                  <Button variant="primary" loading={busy} onClick={() => void runRedshiftQuery(c)}>Run query</Button>
                  {queryOut && <Box variant="code">{queryOut}</Box>}
                </SpaceBetween>
              ),
            },
          ]}
        />
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [col.selectedItems, querySql, queryOut, busy]);

  const handleCreate = async () => {
    setBusy(true);
    try {
      await awsQuery("redshift", "CreateCluster", {
        ClusterIdentifier: id.trim(),
        NodeType: nodeType.trim(),
        ClusterType: "single-node",
        DBName: dbName.trim(),
        MasterUsername: user.trim(),
        MasterUserPassword: pass,
      }, activeRegion);
      notifySuccess(`Created Redshift cluster ${id.trim()}`);
      setCreateOpen(false);
      setId("");
      qc.invalidateQueries({ queryKey: ["redshift"] });
    } catch (e) {
      notifyError("Create cluster failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleConfirmDelete = async () => {
    if (!deleteTargets || deleteTargets.length === 0) return;
    setBusy(true);
    try {
      for (const c of deleteTargets) {
        if (!c.ClusterIdentifier) continue;
        await awsQuery("redshift", "DeleteCluster", {
          ClusterIdentifier: c.ClusterIdentifier,
          SkipFinalClusterSnapshot: "true",
        }, activeRegion);
      }
      notifySuccess(`Deleted ${deleteTargets.length} Redshift cluster(s)`);
      col.setSelectedItems([]);
      setDeleteTargets(null);
      qc.invalidateQueries({ queryKey: ["redshift"] });
    } catch (e) {
      notifyError("Delete cluster failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create cluster"
        description="Provision an Amazon Redshift data warehouse cluster."
        service="redshift"
        view="clusters"
        iconId="redshift"
        submitLabel="Create"
        loading={busy}
        submitDisabled={!id.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreate()}
        summary={
          <Container header={<Header variant="h2">Cluster summary</Header>}>
            <KeyValuePairs
              items={[
                { label: "Cluster identifier", value: id.trim() || "—" },
                { label: "Node type", value: nodeType || "dc2.large" },
                { label: "Database name", value: dbName || "dev" },
                { label: "Master username", value: user || "awsuser" },
              ]}
            />
          </Container>
        }
      >
        <Container header={<Header variant="h2">Cluster configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="Cluster identifier">
              <Input value={id} onChange={({ detail }) => setId(detail.value)} placeholder="analytics-dw" />
            </FormField>
            <FormField label="Node type">
              <Input value={nodeType} onChange={({ detail }) => setNodeType(detail.value)} />
            </FormField>
          </SpaceBetween>
        </Container>
        <Container header={<Header variant="h2">Database configurations</Header>}>
          <SpaceBetween size="m">
            <FormField label="Database name">
              <Input value={dbName} onChange={({ detail }) => setDbName(detail.value)} />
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
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {q.isError && <AccessDeniedAlert error={q.error} />}

      <Table
        {...col.tableProps}
        stickyHeader={false}
        header={
          <Header
            variant="h1"
            counter={col.headerCounter}
            info={<AwsInfoLink service="redshift" view="clusters" />}
            description="Amazon Redshift provisioned data warehouse clusters."
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" ariaLabel="Refresh clusters" onClick={() => void q.refetch()} />
                <ButtonDropdown
                  disabled={col.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteTargets([...col.selectedItems]);
                  }}
                  items={[{ id: "delete", text: col.selectedItems.length > 1 ? `Delete clusters (${col.selectedItems.length})` : "Delete" }]}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => setCreateOpen(true)}>Create cluster</Button>
              </SpaceBetween>
            }
          >
            <SpaceBetween direction="horizontal" size="xs">
              <ServiceIcon id="redshift" size="sm" />
              <span>Amazon Redshift Clusters</span>
            </SpaceBetween>
          </Header>
        }
      />

      <AwsConfirmDeleteModal
        visible={deleteTargets !== null}
        title={`Delete cluster${(deleteTargets?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="cluster"
        resourceNames={(deleteTargets ?? []).map((c) => c.ClusterIdentifier || "")}
        confirmWord={(deleteTargets?.length ?? 0) === 1 ? (deleteTargets?.[0].ClusterIdentifier || "delete") : "delete"}
        loading={busy}
        onDismiss={() => setDeleteTargets(null)}
        onConfirm={() => void handleConfirmDelete()}
      />
    </SpaceBetween>
  );
}
