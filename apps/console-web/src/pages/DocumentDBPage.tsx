import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Badge from "@cloudscape-design/components/badge";
import Button from "@cloudscape-design/components/button";
import Checkbox from "@cloudscape-design/components/checkbox";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import { awsQuery, extractXmlBlocks } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import {
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  AwsSecurityGroupMultiselect,
  AwsSubnetMultiselect,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";
import { useVPCOverview } from "./VPCPage";

interface DocCluster { DBClusterIdentifier: string; DBClusterArn: string; Status: string; Endpoint: string; ReaderEndpoint: string; Port: string; EngineVersion: string; MasterUsername: string; StorageEncrypted: string; }
interface DocInstance { DBInstanceIdentifier: string; DBClusterIdentifier: string; DBInstanceClass: string; DBInstanceStatus: string; }
interface DocSubnetGroup { DBSubnetGroupName: string; VpcId: string; SubnetGroupStatus: string; }
interface DocSnapshot { DBClusterSnapshotIdentifier: string; DBClusterIdentifier: string; Status: string; }

const ENGINE_VERSIONS = [
  { label: "5.0.0", value: "5.0.0" },
  { label: "4.0.0", value: "4.0.0" },
];
const INSTANCE_CLASSES = [
  { label: "db.t3.medium", value: "db.t3.medium" },
  { label: "db.r6g.large", value: "db.r6g.large" },
  { label: "db.r6g.xlarge", value: "db.r6g.xlarge" },
];

export function DocumentDBPage() {
  useLayoutContentType("table");
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const vpcQ = useVPCOverview();
  const subnets = vpcQ.data?.subnets ?? [];
  const securityGroups = vpcQ.data?.sgs ?? [];
  const view =
    route.view === "instances" ? "instances" : route.view === "subnet-groups" ? "subnet-groups" : route.view === "snapshots" ? "snapshots" : "clusters";

  const clustersQ = useQuery({
    queryKey: ["docdb", "clusters", activeRegion],
    queryFn: async () => {
      const xml = await awsQuery("docdb", "DescribeDBClusters", {}, activeRegion);
      return extractXmlBlocks(xml, "DBCluster", ["DBClusterIdentifier", "DBClusterArn", "Status", "Endpoint", "ReaderEndpoint", "Port", "EngineVersion", "MasterUsername", "StorageEncrypted"]) as unknown as DocCluster[];
    },
  });
  const instQ = useQuery({
    queryKey: ["docdb", "instances", activeRegion],
    queryFn: async () => {
      const xml = await awsQuery("docdb", "DescribeDBInstances", {}, activeRegion);
      return extractXmlBlocks(xml, "DBInstance", ["DBInstanceIdentifier", "DBClusterIdentifier", "DBInstanceClass", "DBInstanceStatus"]) as unknown as DocInstance[];
    },
    enabled: view === "instances" || view === "clusters",
  });
  const sgQ = useQuery({
    queryKey: ["docdb", "subnet-groups", activeRegion],
    queryFn: async () => {
      const xml = await awsQuery("docdb", "DescribeDBSubnetGroups", {}, activeRegion);
      return extractXmlBlocks(xml, "DBSubnetGroup", ["DBSubnetGroupName", "VpcId", "SubnetGroupStatus"]) as unknown as DocSubnetGroup[];
    },
    enabled: view === "subnet-groups" || view === "clusters",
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
    { id: "ep", header: "Writer endpoint", cell: (r) => <AwsCopyableValue value={`${r.Endpoint}:${r.Port || 27017}`} copyLabel="endpoint" /> },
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
  const [masterPass, setMasterPass] = useState("arena-docdb-password");
  const [engineVer, setEngineVer] = useState("5.0.0");
  const [port, setPort] = useState("27017");
  const [subnetGrp, setSubnetGrp] = useState("");
  const [selSGIds, setSelSGIds] = useState<string[]>([]);
  const [selSubIds, setSelSubIds] = useState<string[]>([]);
  const [instClass, setInstClass] = useState("db.t3.medium");
  const [encrypted, setEncrypted] = useState(false);
  const [restoreOpen, setRestoreOpen] = useState(false);
  const [restoreId, setRestoreId] = useState("");
  const [busy, setBusy] = useState(false);
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const selCluster = view === "clusters" ? cCol.selectedItems[0] : undefined;
  const selSnap = view === "snapshots" ? snCol.selectedItems[0] : undefined;

  const handleFailover = async (clusterId: string) => {
    setBusy(true);
    try {
      await awsQuery("docdb", "FailoverDBCluster", { DBClusterIdentifier: clusterId }, activeRegion);
      notifySuccess(`Initiated failover on ${clusterId}`);
      await qc.invalidateQueries({ queryKey: ["docdb", "clusters"] });
    } catch (e) {
      notifyError("Failover failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (!selCluster) { clearSplitPanel(); return; }
    const members = instances.filter((i) => i.DBClusterIdentifier === selCluster.DBClusterIdentifier);
    const connStr = `mongosh "mongodb://${selCluster.MasterUsername || "docdbadmin"}:<password>@${selCluster.Endpoint}:${selCluster.Port || 27017}/?replicaSet=rs0"`;
    setSplitPanel({
      header: `Cluster: ${selCluster.DBClusterIdentifier}`,
      open: true,
      content: (
        <SpaceBetween size="m">
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Writer endpoint", value: <AwsCopyableValue value={`${selCluster.Endpoint}:${selCluster.Port || 27017}`} copyLabel="writer endpoint" /> },
              { label: "Reader endpoint", value: <AwsCopyableValue value={`${selCluster.ReaderEndpoint || selCluster.Endpoint}:${selCluster.Port || 27017}`} copyLabel="reader endpoint" /> },
              { label: "Engine", value: `docdb ${selCluster.EngineVersion || "5.0.0"}` },
              { label: "Encryption at rest", value: selCluster.StorageEncrypted === "true" ? "Enabled" : "Disabled" },
              { label: "ARN", value: <AwsCopyableValue value={selCluster.DBClusterArn} copyLabel="ARN" /> },
              {
                label: "Members",
                value: members.length === 0 ? "None" : (
                  <SpaceBetween direction="horizontal" size="xxs">
                    {members.map((m, idx) => (
                      <Badge key={m.DBInstanceIdentifier} color={idx === 0 ? "blue" : "grey"}>
                        {m.DBInstanceIdentifier} ({idx === 0 ? "Writer" : "Reader"})
                      </Badge>
                    ))}
                  </SpaceBetween>
                ),
              },
            ]}
          />
          <FormField label="Connect with mongosh">
            <AwsCopyableValue value={connStr} copyLabel="mongosh command" />
          </FormField>
          <Button disabled={members.length < 2} loading={busy} onClick={() => void handleFailover(selCluster.DBClusterIdentifier)}>
            Failover cluster
          </Button>
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selCluster, instances, busy]);

  const handleCreate = async () => {
    if (!idInput.trim()) return;
    setBusy(true);
    try {
      const id = idInput.trim();
      if (view === "clusters") {
        const params: Record<string, string> = {
          DBClusterIdentifier: id,
          EngineVersion: engineVer,
          Port: port || "27017",
          MasterUsername: refInput.trim() || "docdbadmin",
          MasterUserPassword: masterPass || "arena-docdb-password",
          StorageEncrypted: String(encrypted),
        };
        if (subnetGrp) params.DBSubnetGroupName = subnetGrp;
        selSGIds.forEach((sg, idx) => { params[`VpcSecurityGroupIds.member.${idx + 1}`] = sg; });
        await awsQuery("docdb", "CreateDBCluster", params, activeRegion);
        await qc.invalidateQueries({ queryKey: ["docdb", "clusters"] });
      } else if (view === "instances") {
        await awsQuery("docdb", "CreateDBInstance", { DBInstanceIdentifier: id, DBClusterIdentifier: refInput.trim() || clusters[0]?.DBClusterIdentifier || "", DBInstanceClass: instClass, Engine: "docdb" }, activeRegion);
        await qc.invalidateQueries({ queryKey: ["docdb", "instances"] });
      } else if (view === "subnet-groups") {
        const params: Record<string, string> = { DBSubnetGroupName: id, DBSubnetGroupDescription: "DocDB subnet group" };
        selSubIds.forEach((s, idx) => { params[`SubnetIds.member.${idx + 1}`] = s; });
        await awsQuery("docdb", "CreateDBSubnetGroup", params, activeRegion);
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

  const handleRestore = async () => {
    if (!selSnap || !restoreId.trim()) return;
    setBusy(true);
    try {
      await awsQuery("docdb", "RestoreDBClusterFromSnapshot", {
        DBClusterIdentifier: restoreId.trim(),
        SnapshotIdentifier: selSnap.DBClusterSnapshotIdentifier,
      }, activeRegion);
      notifySuccess(`Restored cluster ${restoreId.trim()}`);
      setRestoreOpen(false);
      setRestoreId("");
      await qc.invalidateQueries({ queryKey: ["docdb", "clusters"] });
    } catch (e) {
      notifyError("Restore failed", errMsg(e));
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
    const clusterOpts = clusters.map((c) => ({ label: c.DBClusterIdentifier, value: c.DBClusterIdentifier }));
    const sgOpts = [{ label: "Default", value: "" }, ...subnetGroups.map((g) => ({ label: g.DBSubnetGroupName, value: g.DBSubnetGroupName }))];
    return (
      <AwsCreatePage
        title={`Create DocumentDB ${view.slice(0, -1)}`}
        description="Backed by real MongoDB 7 replica-set containers orchestrated by the Go control plane."
        service="docdb"
        view={view}
        iconId="docdb"
        submitLabel="Create"
        loading={busy}
        submitDisabled={!idInput.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreate()}
      >
        <Container header={<Header variant="h2">Configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="Identifier"><Input value={idInput} onChange={({ detail }) => setIdInput(detail.value)} /></FormField>
            {view === "clusters" && (
              <>
                <FormField label="Engine version">
                  <Select selectedOption={ENGINE_VERSIONS.find((o) => o.value === engineVer) ?? ENGINE_VERSIONS[0]} onChange={({ detail }) => setEngineVer(detail.selectedOption.value || "5.0.0")} options={ENGINE_VERSIONS} />
                </FormField>
                <FormField label="Port"><Input type="number" value={port} onChange={({ detail }) => setPort(detail.value)} /></FormField>
                <FormField label="Master username"><Input value={refInput} onChange={({ detail }) => setRefInput(detail.value)} placeholder="docdbadmin" /></FormField>
                <FormField label="Master password"><Input type="password" value={masterPass} onChange={({ detail }) => setMasterPass(detail.value)} /></FormField>
                <FormField label="Subnet group">
                  <Select selectedOption={sgOpts.find((o) => o.value === subnetGrp) ?? sgOpts[0]} onChange={({ detail }) => setSubnetGrp(detail.selectedOption.value || "")} options={sgOpts} />
                </FormField>
                <FormField label="VPC security groups">
                  <AwsSecurityGroupMultiselect securityGroups={securityGroups} value={selSGIds} onChange={setSelSGIds} />
                </FormField>
                <Checkbox checked={encrypted} onChange={({ detail }) => setEncrypted(detail.checked)}>Enable storage encryption at rest</Checkbox>
              </>
            )}
            {(view === "instances" || view === "snapshots") && (
              <FormField label="Cluster">
                <Select selectedOption={clusterOpts.find((o) => o.value === (refInput || clusters[0]?.DBClusterIdentifier)) ?? null} onChange={({ detail }) => setRefInput(detail.selectedOption.value || "")} options={clusterOpts} placeholder="Select cluster" />
              </FormField>
            )}
            {view === "instances" && (
              <FormField label="Instance class">
                <Select selectedOption={INSTANCE_CLASSES.find((o) => o.value === instClass) ?? INSTANCE_CLASSES[0]} onChange={({ detail }) => setInstClass(detail.selectedOption.value || "db.t3.medium")} options={INSTANCE_CLASSES} />
              </FormField>
            )}
            {view === "subnet-groups" && (
              <FormField label="Subnets">
                <AwsSubnetMultiselect subnets={subnets} value={selSubIds} onChange={setSelSubIds} />
              </FormField>
            )}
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
            {view === "snapshots" && (
              <Button disabled={!selSnap} onClick={() => { setRestoreId(`${selSnap?.DBClusterIdentifier || "docdb"}-restored`); setRestoreOpen(true); }}>Restore cluster</Button>
            )}
            <Button disabled={(view === "clusters" ? cCol : view === "instances" ? iCol : view === "subnet-groups" ? sgCol : snCol).selectedItems.length === 0} onClick={() => void handleDelete()}>Delete</Button>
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
      <Modal visible={restoreOpen} onDismiss={() => setRestoreOpen(false)} header={`Restore from snapshot: ${selSnap?.DBClusterSnapshotIdentifier || ""}`} footer={<SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setRestoreOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} disabled={!restoreId.trim()} onClick={() => void handleRestore()}>Restore</Button></SpaceBetween>}>
        <FormField label="New cluster identifier"><Input value={restoreId} onChange={({ detail }) => setRestoreId(detail.value)} /></FormField>
      </Modal>
    </SpaceBetween>
  );
}
