import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import { awsQuery, extractXmlBlocks } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { AwsCopyableValue, AwsCreatePage, AwsInfoLink, useAwsCollection, type AwsColumnDef } from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface DocCluster { DBClusterIdentifier: string; DBClusterArn: string; Status: string; Endpoint: string; Port: string; EngineVersion: string; }
interface DocInstance { DBInstanceIdentifier: string; DBClusterIdentifier: string; DBInstanceClass: string; DBInstanceStatus: string; }
interface DocSubnetGroup { DBSubnetGroupName: string; VpcId: string; SubnetGroupStatus: string; }
interface DocSnapshot { DBClusterSnapshotIdentifier: string; DBClusterIdentifier: string; Status: string; }

export function DocumentDBPage() {
  useLayoutContentType("table");
  const { route, activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view =
    route.view === "instances" ? "instances" : route.view === "subnet-groups" ? "subnet-groups" : route.view === "snapshots" ? "snapshots" : "clusters";

  const clustersQ = useQuery({
    queryKey: ["docdb", "clusters", activeRegion],
    queryFn: async () => {
      const xml = await awsQuery("docdb", "DescribeDBClusters", {}, activeRegion);
      return extractXmlBlocks(xml, "DBCluster", ["DBClusterIdentifier", "DBClusterArn", "Status", "Endpoint", "Port", "EngineVersion"]) as unknown as DocCluster[];
    },
  });
  const instQ = useQuery({
    queryKey: ["docdb", "instances", activeRegion],
    queryFn: async () => {
      const xml = await awsQuery("docdb", "DescribeDBInstances", {}, activeRegion);
      return extractXmlBlocks(xml, "DBInstance", ["DBInstanceIdentifier", "DBClusterIdentifier", "DBInstanceClass", "DBInstanceStatus"]) as unknown as DocInstance[];
    },
    enabled: view === "instances",
  });
  const sgQ = useQuery({
    queryKey: ["docdb", "subnet-groups", activeRegion],
    queryFn: async () => {
      const xml = await awsQuery("docdb", "DescribeDBSubnetGroups", {}, activeRegion);
      return extractXmlBlocks(xml, "DBSubnetGroup", ["DBSubnetGroupName", "VpcId", "SubnetGroupStatus"]) as unknown as DocSubnetGroup[];
    },
    enabled: view === "subnet-groups",
  });
  const snapQ = useQuery({
    queryKey: ["docdb", "snapshots", activeRegion],
    queryFn: async () => {
      const xml = await awsQuery("docdb", "DescribeDBClusterSnapshots", {}, activeRegion);
      return extractXmlBlocks(xml, "DBClusterSnapshot", ["DBClusterSnapshotIdentifier", "DBClusterIdentifier", "Status"]) as unknown as DocSnapshot[];
    },
    enabled: view === "snapshots",
  });

  const clusters = useMemo(() => clustersQ.data ?? [], [clustersQ.data]);
  const instances = useMemo(() => instQ.data ?? [], [instQ.data]);
  const subnetGroups = useMemo(() => sgQ.data ?? [], [sgQ.data]);
  const snapshots = useMemo(() => snapQ.data ?? [], [snapQ.data]);

  const cCols = useMemo<AwsColumnDef<DocCluster>[]>(() => [
    { id: "id", header: "Cluster ID", alwaysVisible: true, cell: (r) => r.DBClusterIdentifier },
    { id: "status", header: "Status", cell: (r) => <StatusIndicator type="success">{r.Status || "available"}</StatusIndicator> },
    { id: "ep", header: "Endpoint", cell: (r) => <AwsCopyableValue value={`${r.Endpoint}:${r.Port || 27017}`} copyLabel="endpoint" /> },
    { id: "ver", header: "Engine", cell: (r) => `docdb ${r.EngineVersion || "5.0.0"}` },
  ], []);
  const iCols = useMemo<AwsColumnDef<DocInstance>[]>(() => [
    { id: "id", header: "Instance ID", alwaysVisible: true, cell: (r) => r.DBInstanceIdentifier },
    { id: "cl", header: "Cluster", cell: (r) => r.DBClusterIdentifier },
    { id: "cls", header: "Class", cell: (r) => r.DBInstanceClass },
    { id: "st", header: "Status", cell: (r) => <StatusIndicator type="success">{r.DBInstanceStatus}</StatusIndicator> },
  ], []);
  const sgCols = useMemo<AwsColumnDef<DocSubnetGroup>[]>(() => [
    { id: "name", header: "Subnet group", alwaysVisible: true, cell: (r) => r.DBSubnetGroupName },
    { id: "vpc", header: "VPC ID", cell: (r) => r.VpcId || "—" },
    { id: "st", header: "Status", cell: (r) => <StatusIndicator type="success">{r.SubnetGroupStatus}</StatusIndicator> },
  ], []);
  const snCols = useMemo<AwsColumnDef<DocSnapshot>[]>(() => [
    { id: "id", header: "Snapshot ID", alwaysVisible: true, cell: (r) => r.DBClusterSnapshotIdentifier },
    { id: "cl", header: "Cluster", cell: (r) => r.DBClusterIdentifier },
    { id: "st", header: "Status", cell: (r) => <StatusIndicator type="success">{r.Status}</StatusIndicator> },
  ], []);

  const cCol = useAwsCollection({ items: clusters, columnDefinitions: cCols, trackBy: (r) => r.DBClusterIdentifier, storageKey: "docdb.clusters", selectionType: "single", emptyTitle: "No DocumentDB clusters" });
  const iCol = useAwsCollection({ items: instances, columnDefinitions: iCols, trackBy: (r) => r.DBInstanceIdentifier, storageKey: "docdb.instances", selectionType: "single", emptyTitle: "No instances" });
  const sgCol = useAwsCollection({ items: subnetGroups, columnDefinitions: sgCols, trackBy: (r) => r.DBSubnetGroupName, storageKey: "docdb.sg", selectionType: "single", emptyTitle: "No subnet groups" });
  const snCol = useAwsCollection({ items: snapshots, columnDefinitions: snCols, trackBy: (r) => r.DBClusterSnapshotIdentifier, storageKey: "docdb.snaps", selectionType: "single", emptyTitle: "No snapshots" });

  const [createOpen, setCreateOpen] = useState(false);
  const [idInput, setIdInput] = useState("");
  const [refInput, setRefInput] = useState("");
  const [busy, setBusy] = useState(false);
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const handleCreate = async () => {
    if (!idInput.trim()) return;
    setBusy(true);
    try {
      const id = idInput.trim();
      if (view === "clusters") {
        await awsQuery("docdb", "CreateDBCluster", { DBClusterIdentifier: id, MasterUsername: refInput.trim() || "docdbadmin", MasterUserPassword: "arena-docdb-password" }, activeRegion);
        await qc.invalidateQueries({ queryKey: ["docdb", "clusters"] });
      } else if (view === "instances") {
        await awsQuery("docdb", "CreateDBInstance", { DBInstanceIdentifier: id, DBClusterIdentifier: refInput.trim() || clusters[0]?.DBClusterIdentifier || "", DBInstanceClass: "db.t3.medium", Engine: "docdb" }, activeRegion);
        await qc.invalidateQueries({ queryKey: ["docdb", "instances"] });
      } else if (view === "subnet-groups") {
        await awsQuery("docdb", "CreateDBSubnetGroup", { DBSubnetGroupName: id, DBSubnetGroupDescription: "DocDB subnet group" }, activeRegion);
        await qc.invalidateQueries({ queryKey: ["docdb", "subnet-groups"] });
      } else if (view === "snapshots") {
        await awsQuery("docdb", "CreateDBClusterSnapshot", { DBClusterSnapshotIdentifier: id, DBClusterIdentifier: refInput.trim() || clusters[0]?.DBClusterIdentifier || "" }, activeRegion);
        await qc.invalidateQueries({ queryKey: ["docdb", "snapshots"] });
      }
      notifySuccess(`Created ${id}`);
      setCreateOpen(false);
      setIdInput("");
      setRefInput("");
    } catch (e) {
      notifyError("Create failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async () => {
    try {
      if (view === "clusters" && cCol.selectedItems[0]) {
        await awsQuery("docdb", "DeleteDBCluster", { DBClusterIdentifier: cCol.selectedItems[0].DBClusterIdentifier }, activeRegion);
        await qc.invalidateQueries({ queryKey: ["docdb", "clusters"] });
      } else if (view === "instances" && iCol.selectedItems[0]) {
        await awsQuery("docdb", "DeleteDBInstance", { DBInstanceIdentifier: iCol.selectedItems[0].DBInstanceIdentifier }, activeRegion);
        await qc.invalidateQueries({ queryKey: ["docdb", "instances"] });
      } else if (view === "subnet-groups" && sgCol.selectedItems[0]) {
        await awsQuery("docdb", "DeleteDBSubnetGroup", { DBSubnetGroupName: sgCol.selectedItems[0].DBSubnetGroupName }, activeRegion);
        await qc.invalidateQueries({ queryKey: ["docdb", "subnet-groups"] });
      } else if (view === "snapshots" && snCol.selectedItems[0]) {
        await awsQuery("docdb", "DeleteDBClusterSnapshot", { DBClusterSnapshotIdentifier: snCol.selectedItems[0].DBClusterSnapshotIdentifier }, activeRegion);
        await qc.invalidateQueries({ queryKey: ["docdb", "snapshots"] });
      }
      notifySuccess("Deleted");
    } catch (e) {
      notifyError("Delete failed", errMsg(e));
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title={`Create DocumentDB ${view.slice(0, -1)}`}
        description="Backed by real MongoDB 7 containers orchestrated by the Go control plane."
        breadcrumbs={[{ text: "DocumentDB", href: "#docdb/clusters" }, { text: view, href: `#docdb/${view}` }, { text: "Create", href: `#docdb/${view}` }]}
        submitText="Create"
        submitting={busy}
        disableSubmit={!idInput.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={handleCreate}
      >
        <Container header={<Header variant="h2">Configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="Identifier"><Input value={idInput} onChange={({ detail }) => setIdInput(detail.value)} /></FormField>
            {view === "clusters" && <FormField label="Master username"><Input value={refInput} onChange={({ detail }) => setRefInput(detail.value)} placeholder="docdbadmin" /></FormField>}
            {(view === "instances" || view === "snapshots") && <FormField label="Cluster identifier"><Input value={refInput || clusters[0]?.DBClusterIdentifier || ""} onChange={({ detail }) => setRefInput(detail.value)} /></FormField>}
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        info={<AwsInfoLink service="docdb" view={view} />}
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            <Button disabled={(view === "clusters" ? cCol : view === "instances" ? iCol : view === "subnet-groups" ? sgCol : snCol).selectedItems.length === 0} onClick={handleDelete}>Delete</Button>
            <Button variant="primary" onClick={() => setCreateOpen(true)}>Create</Button>
          </SpaceBetween>
        }
      >
        <SpaceBetween direction="horizontal" size="xs" alignItems="center">
          <ServiceIcon id="docdb" size="md" />
          <span>Amazon DocumentDB</span>
        </SpaceBetween>
      </Header>
      {clustersQ.error && <AccessDeniedAlert error={clustersQ.error} />}
      {view === "clusters" && <Table {...cCol.tableProps} header={<Header variant="h2" counter={`(${clusters.length})`}>Clusters</Header>} loading={clustersQ.isLoading} />}
      {view === "instances" && <Table {...iCol.tableProps} header={<Header variant="h2" counter={`(${instances.length})`}>Instances</Header>} loading={instQ.isLoading} />}
      {view === "subnet-groups" && <Table {...sgCol.tableProps} header={<Header variant="h2" counter={`(${subnetGroups.length})`}>Subnet groups</Header>} loading={sgQ.isLoading} />}
      {view === "snapshots" && <Table {...snCol.tableProps} header={<Header variant="h2" counter={`(${snapshots.length})`}>Snapshots</Header>} loading={snapQ.isLoading} />}
    </SpaceBetween>
  );
}
