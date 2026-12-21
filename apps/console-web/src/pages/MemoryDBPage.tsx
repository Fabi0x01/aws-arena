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
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { AwsCopyableValue, AwsCreatePage, AwsInfoLink, useAwsCollection, type AwsColumnDef } from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface MDBCluster { Name?: string; ARN?: string; Status?: string; NodeType?: string; ACLName?: string; ClusterEndpoint?: { Address?: string; Port?: number }; }
interface MDBACL { Name?: string; Status?: string; UserNames?: string[]; }
interface MDBUser { Name?: string; Status?: string; AccessString?: string; }
interface MDBSubnetGroup { Name?: string; VpcId?: string; }
interface MDBSnapshot { Name?: string; ClusterName?: string; Status?: string; }

export function MemoryDBPage() {
  useLayoutContentType("table");
  const { route, activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view =
    route.view === "acls" ? "acls" : route.view === "subnet-groups" ? "subnet-groups" : route.view === "snapshots" ? "snapshots" : "clusters";

  const clustersQ = useQuery({
    queryKey: ["memorydb", "clusters", activeRegion],
    queryFn: () => awsJson<{ Clusters?: MDBCluster[] }>("memorydb", "AmazonMemoryDB", "DescribeClusters", {}, "1.1", activeRegion),
  });
  const aclsQ = useQuery({
    queryKey: ["memorydb", "acls", activeRegion],
    queryFn: () => awsJson<{ ACLs?: MDBACL[] }>("memorydb", "AmazonMemoryDB", "DescribeACLs", {}, "1.1", activeRegion),
    enabled: view === "acls",
  });
  const usersQ = useQuery({
    queryKey: ["memorydb", "users", activeRegion],
    queryFn: () => awsJson<{ Users?: MDBUser[] }>("memorydb", "AmazonMemoryDB", "DescribeUsers", {}, "1.1", activeRegion),
    enabled: view === "acls",
  });
  const sgQ = useQuery({
    queryKey: ["memorydb", "sg", activeRegion],
    queryFn: () => awsJson<{ SubnetGroups?: MDBSubnetGroup[] }>("memorydb", "AmazonMemoryDB", "DescribeSubnetGroups", {}, "1.1", activeRegion),
    enabled: view === "subnet-groups",
  });
  const snapQ = useQuery({
    queryKey: ["memorydb", "snaps", activeRegion],
    queryFn: () => awsJson<{ Snapshots?: MDBSnapshot[] }>("memorydb", "AmazonMemoryDB", "DescribeSnapshots", {}, "1.1", activeRegion),
    enabled: view === "snapshots",
  });

  const clusters = useMemo(() => clustersQ.data?.Clusters ?? [], [clustersQ.data?.Clusters]);
  const acls = useMemo(() => aclsQ.data?.ACLs ?? [], [aclsQ.data?.ACLs]);
  const users = useMemo(() => usersQ.data?.Users ?? [], [usersQ.data?.Users]);
  const sgs = useMemo(() => sgQ.data?.SubnetGroups ?? [], [sgQ.data?.SubnetGroups]);
  const snaps = useMemo(() => snapQ.data?.Snapshots ?? [], [snapQ.data?.Snapshots]);

  const cCols = useMemo<AwsColumnDef<MDBCluster>[]>(() => [
    { id: "name", header: "Cluster name", alwaysVisible: true, cell: (r) => r.Name || "—" },
    { id: "status", header: "Status", cell: (r) => <StatusIndicator type="success">{r.Status || "available"}</StatusIndicator> },
    { id: "acl", header: "ACL", cell: (r) => r.ACLName || "open-access" },
    { id: "ep", header: "Endpoint", cell: (r) => <AwsCopyableValue value={r.ClusterEndpoint?.Address ? `${r.ClusterEndpoint.Address}:${r.ClusterEndpoint.Port || 6379}` : ""} copyLabel="endpoint" /> },
  ], []);
  const aCols = useMemo<AwsColumnDef<MDBACL>[]>(() => [
    { id: "name", header: "ACL name", alwaysVisible: true, cell: (r) => r.Name || "—" },
    { id: "status", header: "Status", cell: (r) => <StatusIndicator type="success">{r.Status || "active"}</StatusIndicator> },
    { id: "users", header: "Users", cell: (r) => (r.UserNames ?? []).join(", ") || "—" },
  ], []);
  const uCols = useMemo<AwsColumnDef<MDBUser>[]>(() => [
    { id: "name", header: "User name", alwaysVisible: true, cell: (r) => r.Name || "—" },
    { id: "access", header: "Access string", cell: (r) => r.AccessString || "—" },
  ], []);
  const sgCols = useMemo<AwsColumnDef<MDBSubnetGroup>[]>(() => [
    { id: "name", header: "Subnet group", alwaysVisible: true, cell: (r) => r.Name || "—" },
    { id: "vpc", header: "VPC ID", cell: (r) => r.VpcId || "—" },
  ], []);
  const snCols = useMemo<AwsColumnDef<MDBSnapshot>[]>(() => [
    { id: "name", header: "Snapshot", alwaysVisible: true, cell: (r) => r.Name || "—" },
    { id: "cl", header: "Cluster", cell: (r) => r.ClusterName || "—" },
    { id: "st", header: "Status", cell: (r) => <StatusIndicator type="success">{r.Status || "available"}</StatusIndicator> },
  ], []);

  const cCol = useAwsCollection({ items: clusters, columnDefinitions: cCols, trackBy: (r) => r.Name || "", storageKey: "mdb.clusters", selectionType: "single", emptyTitle: "No MemoryDB clusters" });
  const aCol = useAwsCollection({ items: acls, columnDefinitions: aCols, trackBy: (r) => r.Name || "", storageKey: "mdb.acls", selectionType: "single", emptyTitle: "No ACLs" });
  const uCol = useAwsCollection({ items: users, columnDefinitions: uCols, trackBy: (r) => r.Name || "", storageKey: "mdb.users", emptyTitle: "No users" });
  const sgCol = useAwsCollection({ items: sgs, columnDefinitions: sgCols, trackBy: (r) => r.Name || "", storageKey: "mdb.sg", selectionType: "single", emptyTitle: "No subnet groups" });
  const snCol = useAwsCollection({ items: snaps, columnDefinitions: snCols, trackBy: (r) => r.Name || "", storageKey: "mdb.snaps", selectionType: "single", emptyTitle: "No snapshots" });

  const [createOpen, setCreateOpen] = useState(false);
  const [nameInput, setNameInput] = useState("");
  const [busy, setBusy] = useState(false);
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const handleCreate = async () => {
    if (!nameInput.trim()) return;
    setBusy(true);
    try {
      const n = nameInput.trim();
      if (view === "clusters") {
        await awsJson("memorydb", "AmazonMemoryDB", "CreateCluster", { ClusterName: n, NodeType: "db.t4g.small", ACLName: "open-access" }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["memorydb", "clusters"] });
      } else if (view === "acls") {
        await awsJson("memorydb", "AmazonMemoryDB", "CreateACL", { ACLName: n }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["memorydb", "acls"] });
      } else if (view === "subnet-groups") {
        await awsJson("memorydb", "AmazonMemoryDB", "CreateSubnetGroup", { SubnetGroupName: n }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["memorydb", "sg"] });
      } else if (view === "snapshots") {
        await awsJson("memorydb", "AmazonMemoryDB", "CreateSnapshot", { SnapshotName: n, ClusterName: clusters[0]?.Name || "default" }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["memorydb", "snaps"] });
      }
      notifySuccess(`Created ${n}`);
      setCreateOpen(false);
      setNameInput("");
    } catch (e) {
      notifyError("Create failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async () => {
    try {
      if (view === "clusters" && cCol.selectedItems[0]?.Name) {
        await awsJson("memorydb", "AmazonMemoryDB", "DeleteCluster", { ClusterName: cCol.selectedItems[0].Name }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["memorydb", "clusters"] });
      } else if (view === "acls" && aCol.selectedItems[0]?.Name) {
        await awsJson("memorydb", "AmazonMemoryDB", "DeleteACL", { ACLName: aCol.selectedItems[0].Name }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["memorydb", "acls"] });
      } else if (view === "subnet-groups" && sgCol.selectedItems[0]?.Name) {
        await awsJson("memorydb", "AmazonMemoryDB", "DeleteSubnetGroup", { SubnetGroupName: sgCol.selectedItems[0].Name }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["memorydb", "sg"] });
      } else if (view === "snapshots" && snCol.selectedItems[0]?.Name) {
        await awsJson("memorydb", "AmazonMemoryDB", "DeleteSnapshot", { SnapshotName: snCol.selectedItems[0].Name }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["memorydb", "snaps"] });
      }
      notifySuccess("Deleted");
    } catch (e) {
      notifyError("Delete failed", errMsg(e));
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title={`Create MemoryDB ${view === "acls" ? "ACL" : view.slice(0, -1)}`}
        description="Backed by real Valkey 7.2 containers orchestrated by the Go control plane."
        breadcrumbs={[{ text: "MemoryDB", href: "#memorydb/clusters" }, { text: view, href: `#memorydb/${view}` }, { text: "Create", href: `#memorydb/${view}` }]}
        submitText="Create"
        submitting={busy}
        disableSubmit={!nameInput.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={handleCreate}
      >
        <Container header={<Header variant="h2">Details</Header>}>
          <FormField label="Name"><Input value={nameInput} onChange={({ detail }) => setNameInput(detail.value)} /></FormField>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        info={<AwsInfoLink service="memorydb" view={view} />}
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            <Button disabled={(view === "clusters" ? cCol : view === "acls" ? aCol : view === "subnet-groups" ? sgCol : snCol).selectedItems.length === 0} onClick={handleDelete}>Delete</Button>
            <Button variant="primary" onClick={() => setCreateOpen(true)}>Create</Button>
          </SpaceBetween>
        }
      >
        <SpaceBetween direction="horizontal" size="xs" alignItems="center">
          <ServiceIcon id="memorydb" size="md" />
          <span>Amazon MemoryDB</span>
        </SpaceBetween>
      </Header>
      {clustersQ.error && <AccessDeniedAlert error={clustersQ.error} />}
      {view === "clusters" && <Table {...cCol.tableProps} header={<Header variant="h2" counter={`(${clusters.length})`}>Clusters</Header>} loading={clustersQ.isLoading} />}
      {view === "acls" && (
        <SpaceBetween size="l">
          <Table {...aCol.tableProps} header={<Header variant="h2" counter={`(${acls.length})`}>ACLs</Header>} loading={aclsQ.isLoading} />
          <Table {...uCol.tableProps} header={<Header variant="h2" counter={`(${users.length})`}>Users</Header>} loading={usersQ.isLoading} />
        </SpaceBetween>
      )}
      {view === "subnet-groups" && <Table {...sgCol.tableProps} header={<Header variant="h2" counter={`(${sgs.length})`}>Subnet groups</Header>} loading={sgQ.isLoading} />}
      {view === "snapshots" && <Table {...snCol.tableProps} header={<Header variant="h2" counter={`(${snaps.length})`}>Snapshots</Header>} loading={snapQ.isLoading} />}
    </SpaceBetween>
  );
}
