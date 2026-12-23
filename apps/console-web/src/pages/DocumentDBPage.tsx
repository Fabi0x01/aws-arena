import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Badge from "@cloudscape-design/components/badge";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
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
import Tabs from "@cloudscape-design/components/tabs";
import { awsQuery, extractXmlBlocks } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  AwsSecurityGroupMultiselect,
  AwsSubnetMultiselect,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { useVPCOverview } from "./VPCPage";

interface DocCluster {
  DBClusterIdentifier: string;
  DBClusterArn: string;
  Status: string;
  Endpoint: string;
  ReaderEndpoint: string;
  Port: string;
  EngineVersion: string;
  MasterUsername: string;
  StorageEncrypted: string;
}
interface DocInstance {
  DBInstanceIdentifier: string;
  DBClusterIdentifier: string;
  DBInstanceClass: string;
  DBInstanceStatus: string;
}
interface DocSubnetGroup {
  DBSubnetGroupName: string;
  VpcId: string;
  SubnetGroupStatus: string;
}
interface DocSnapshot {
  DBClusterSnapshotIdentifier: string;
  DBClusterIdentifier: string;
  Status: string;
}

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
  const securityGroups = vpcQ.data?.security_groups ?? [];
  const view =
    route.view === "instances"
      ? "instances"
      : route.view === "subnet-groups"
        ? "subnet-groups"
        : route.view === "snapshots"
          ? "snapshots"
          : "clusters";

  const clustersQ = useQuery({
    queryKey: ["docdb", "clusters", activeRegion],
    queryFn: async () => {
      const xml = await awsQuery("docdb", "DescribeDBClusters", {}, activeRegion);
      return extractXmlBlocks(xml, "DBCluster", [
        "DBClusterIdentifier",
        "DBClusterArn",
        "Status",
        "Endpoint",
        "ReaderEndpoint",
        "Port",
        "EngineVersion",
        "MasterUsername",
        "StorageEncrypted",
      ]) as unknown as DocCluster[];
    },
  });
  const instQ = useQuery({
    queryKey: ["docdb", "instances", activeRegion],
    queryFn: async () => {
      const xml = await awsQuery("docdb", "DescribeDBInstances", {}, activeRegion);
      return extractXmlBlocks(xml, "DBInstance", [
        "DBInstanceIdentifier",
        "DBClusterIdentifier",
        "DBInstanceClass",
        "DBInstanceStatus",
      ]) as unknown as DocInstance[];
    },
    enabled: view === "instances" || view === "clusters",
  });
  const sgQ = useQuery({
    queryKey: ["docdb", "subnet-groups", activeRegion],
    queryFn: async () => {
      const xml = await awsQuery("docdb", "DescribeDBSubnetGroups", {}, activeRegion);
      return extractXmlBlocks(xml, "DBSubnetGroup", [
        "DBSubnetGroupName",
        "VpcId",
        "SubnetGroupStatus",
      ]) as unknown as DocSubnetGroup[];
    },
    enabled: view === "subnet-groups" || view === "clusters",
  });
  const snapQ = useQuery({
    queryKey: ["docdb", "snapshots", activeRegion],
    queryFn: async () => {
      const xml = await awsQuery("docdb", "DescribeDBClusterSnapshots", {}, activeRegion);
      return extractXmlBlocks(xml, "DBClusterSnapshot", [
        "DBClusterSnapshotIdentifier",
        "DBClusterIdentifier",
        "Status",
      ]) as unknown as DocSnapshot[];
    },
    enabled: view === "snapshots",
  });

  const clusters = useMemo(() => clustersQ.data ?? [], [clustersQ.data]);
  const instances = useMemo(() => instQ.data ?? [], [instQ.data]);
  const subnetGroups = useMemo(() => sgQ.data ?? [], [sgQ.data]);
  const snapshots = useMemo(() => snapQ.data ?? [], [snapQ.data]);

  const cCols = useMemo<AwsColumnDef<DocCluster>[]>(
    () => [
      { id: "id", header: "Cluster identifier", alwaysVisible: true, sortValue: (r) => r.DBClusterIdentifier, cell: (r) => r.DBClusterIdentifier },
      { id: "status", header: "Status", sortValue: (r) => r.Status, cell: (r) => <StatusIndicator type="success">{r.Status || "available"}</StatusIndicator> },
      { id: "ep", header: "Writer endpoint", cell: (r) => <AwsCopyableValue value={`${r.Endpoint}:${r.Port || 27017}`} copyLabel="endpoint" /> },
      { id: "ver", header: "Engine", sortValue: (r) => r.EngineVersion, cell: (r) => `docdb ${r.EngineVersion || "5.0.0"}` },
      { id: "enc", header: "Encryption", cell: (r) => (r.StorageEncrypted === "true" ? "Encrypted" : "Not encrypted") },
    ],
    [],
  );
  const iCols = useMemo<AwsColumnDef<DocInstance>[]>(
    () => [
      { id: "id", header: "Instance identifier", alwaysVisible: true, sortValue: (r) => r.DBInstanceIdentifier, cell: (r) => r.DBInstanceIdentifier },
      { id: "cl", header: "Cluster", sortValue: (r) => r.DBClusterIdentifier, cell: (r) => r.DBClusterIdentifier },
      { id: "cls", header: "Class", sortValue: (r) => r.DBInstanceClass, cell: (r) => r.DBInstanceClass },
      { id: "st", header: "Status", sortValue: (r) => r.DBInstanceStatus, cell: (r) => <StatusIndicator type="success">{r.DBInstanceStatus}</StatusIndicator> },
    ],
    [],
  );
  const sgCols = useMemo<AwsColumnDef<DocSubnetGroup>[]>(
    () => [
      { id: "name", header: "Subnet group", alwaysVisible: true, sortValue: (r) => r.DBSubnetGroupName, cell: (r) => r.DBSubnetGroupName },
      { id: "vpc", header: "VPC ID", sortValue: (r) => r.VpcId, cell: (r) => r.VpcId || "—" },
      { id: "st", header: "Status", sortValue: (r) => r.SubnetGroupStatus, cell: (r) => <StatusIndicator type="success">{r.SubnetGroupStatus}</StatusIndicator> },
    ],
    [],
  );
  const snCols = useMemo<AwsColumnDef<DocSnapshot>[]>(
    () => [
      { id: "id", header: "Snapshot identifier", alwaysVisible: true, sortValue: (r) => r.DBClusterSnapshotIdentifier, cell: (r) => r.DBClusterSnapshotIdentifier },
      { id: "cl", header: "Cluster", sortValue: (r) => r.DBClusterIdentifier, cell: (r) => r.DBClusterIdentifier },
      { id: "st", header: "Status", sortValue: (r) => r.Status, cell: (r) => <StatusIndicator type="success">{r.Status}</StatusIndicator> },
    ],
    [],
  );

  const cCol = useAwsCollection({
    items: clusters,
    columnDefinitions: cCols,
    trackBy: (r) => r.DBClusterIdentifier,
    storageKey: "docdb.clusters",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter DocumentDB clusters",
    filteringProperties: [
      { key: "id", propertyLabel: "Cluster identifier", getValue: (r) => r.DBClusterIdentifier },
      { key: "status", propertyLabel: "Status", getValue: (r) => r.Status },
      { key: "version", propertyLabel: "Engine version", getValue: (r) => r.EngineVersion },
    ],
    emptyTitle: "No DocumentDB clusters",
    emptySubtitle: "Create a MongoDB-compatible Amazon DocumentDB cluster.",
  });
  const iCol = useAwsCollection({
    items: instances,
    columnDefinitions: iCols,
    trackBy: (r) => r.DBInstanceIdentifier,
    storageKey: "docdb.instances",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter instances",
    filteringProperties: [
      { key: "id", propertyLabel: "Instance identifier", getValue: (r) => r.DBInstanceIdentifier },
      { key: "cluster", propertyLabel: "Cluster", getValue: (r) => r.DBClusterIdentifier },
      { key: "class", propertyLabel: "Class", getValue: (r) => r.DBInstanceClass },
    ],
    emptyTitle: "No instances",
    emptySubtitle: "Add a DB instance to a DocumentDB cluster.",
  });
  const sgCol = useAwsCollection({
    items: subnetGroups,
    columnDefinitions: sgCols,
    trackBy: (r) => r.DBSubnetGroupName,
    storageKey: "docdb.sg",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter subnet groups",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (r) => r.DBSubnetGroupName },
      { key: "vpc", propertyLabel: "VPC ID", getValue: (r) => r.VpcId },
    ],
    emptyTitle: "No subnet groups",
    emptySubtitle: "Create a DB subnet group spanning your VPC subnets.",
  });
  const snCol = useAwsCollection({
    items: snapshots,
    columnDefinitions: snCols,
    trackBy: (r) => r.DBClusterSnapshotIdentifier,
    storageKey: "docdb.snaps",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter snapshots",
    filteringProperties: [
      { key: "id", propertyLabel: "Snapshot ID", getValue: (r) => r.DBClusterSnapshotIdentifier },
      { key: "cluster", propertyLabel: "Cluster", getValue: (r) => r.DBClusterIdentifier },
    ],
    emptyTitle: "No snapshots",
    emptySubtitle: "Take a manual snapshot of a DocumentDB cluster.",
  });

  const [createOpen, setCreateOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [idInput, setIdInput] = useState("");
  const [refInput, setRefInput] = useState("");
  const [masterPass, setMasterPass] = useState("docdb-master-pass");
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
  const selInst = view === "instances" ? iCol.selectedItems[0] : undefined;
  const selSG = view === "subnet-groups" ? sgCol.selectedItems[0] : undefined;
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
    if (selCluster) {
      const members = instances.filter((i) => i.DBClusterIdentifier === selCluster.DBClusterIdentifier);
      const connStr = `mongosh "mongodb://${selCluster.MasterUsername || "docdbadmin"}:<password>@${selCluster.Endpoint}:${selCluster.Port || 27017}/?replicaSet=rs0"`;
      setSplitPanel({
        header: `Cluster: ${selCluster.DBClusterIdentifier}`,
        open: true,
        content: (
          <Tabs
            tabs={[
              {
                id: "connectivity",
                label: "Connectivity & security",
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
                      ]}
                    />
                    <FormField label="Connect with mongosh">
                      <AwsCopyableValue value={connStr} copyLabel="mongosh command" />
                    </FormField>
                  </SpaceBetween>
                ),
              },
              {
                id: "members",
                label: `Members (${members.length})`,
                content: (
                  <SpaceBetween size="m">
                    {members.length === 0 ? (
                      <Box color="text-body-secondary">No member instances attached to this cluster.</Box>
                    ) : (
                      <SpaceBetween direction="horizontal" size="xs">
                        {members.map((m, idx) => (
                          <Badge key={m.DBInstanceIdentifier} color={idx === 0 ? "blue" : "grey"}>
                            {m.DBInstanceIdentifier} ({idx === 0 ? "Writer" : "Reader"})
                          </Badge>
                        ))}
                      </SpaceBetween>
                    )}
                    <Button disabled={members.length < 2} loading={busy} onClick={() => void handleFailover(selCluster.DBClusterIdentifier)}>
                      Failover cluster
                    </Button>
                  </SpaceBetween>
                ),
              },
            ]}
          />
        ),
      });
    } else if (selInst) {
      setSplitPanel({
        header: `Instance: ${selInst.DBInstanceIdentifier}`,
        open: true,
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Instance ID", value: selInst.DBInstanceIdentifier },
              { label: "Cluster", value: selInst.DBClusterIdentifier },
              { label: "Instance class", value: selInst.DBInstanceClass },
              { label: "Status", value: <StatusIndicator type="success">{selInst.DBInstanceStatus}</StatusIndicator> },
            ]}
          />
        ),
      });
    } else if (selSG) {
      setSplitPanel({
        header: `Subnet group: ${selSG.DBSubnetGroupName}`,
        open: true,
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Name", value: selSG.DBSubnetGroupName },
              { label: "VPC ID", value: selSG.VpcId || "—" },
              { label: "Status", value: <StatusIndicator type="success">{selSG.SubnetGroupStatus}</StatusIndicator> },
            ]}
          />
        ),
      });
    } else if (selSnap) {
      setSplitPanel({
        header: `Snapshot: ${selSnap.DBClusterSnapshotIdentifier}`,
        open: true,
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Snapshot ID", value: selSnap.DBClusterSnapshotIdentifier },
              { label: "Cluster", value: selSnap.DBClusterIdentifier },
              { label: "Status", value: <StatusIndicator type="success">{selSnap.Status}</StatusIndicator> },
            ]}
          />
        ),
      });
    } else {
      clearSplitPanel();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selCluster, selInst, selSG, selSnap, instances, busy]);

  useEffect(() => () => clearSplitPanel(), [clearSplitPanel]);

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
          MasterUserPassword: masterPass || "docdb-master-pass",
          StorageEncrypted: String(encrypted),
        };
        if (subnetGrp) params.DBSubnetGroupName = subnetGrp;
        selSGIds.forEach((sg, idx) => {
          params[`VpcSecurityGroupIds.member.${idx + 1}`] = sg;
        });
        await awsQuery("docdb", "CreateDBCluster", params, activeRegion);
        await qc.invalidateQueries({ queryKey: ["docdb", "clusters"] });
      } else if (view === "instances") {
        await awsQuery(
          "docdb",
          "CreateDBInstance",
          {
            DBInstanceIdentifier: id,
            DBClusterIdentifier: refInput.trim() || clusters[0]?.DBClusterIdentifier || "",
            DBInstanceClass: instClass,
            Engine: "docdb",
          },
          activeRegion,
        );
        await qc.invalidateQueries({ queryKey: ["docdb", "instances"] });
      } else if (view === "subnet-groups") {
        const params: Record<string, string> = {
          DBSubnetGroupName: id,
          DBSubnetGroupDescription: "DocDB subnet group",
        };
        selSubIds.forEach((s, idx) => {
          params[`SubnetIds.member.${idx + 1}`] = s;
        });
        await awsQuery("docdb", "CreateDBSubnetGroup", params, activeRegion);
        await qc.invalidateQueries({ queryKey: ["docdb", "subnet-groups"] });
      } else if (view === "snapshots") {
        await awsQuery(
          "docdb",
          "CreateDBClusterSnapshot",
          {
            DBClusterSnapshotIdentifier: id,
            DBClusterIdentifier: refInput.trim() || clusters[0]?.DBClusterIdentifier || "",
          },
          activeRegion,
        );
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
      await awsQuery(
        "docdb",
        "RestoreDBClusterFromSnapshot",
        {
          DBClusterIdentifier: restoreId.trim(),
          SnapshotIdentifier: selSnap.DBClusterSnapshotIdentifier,
        },
        activeRegion,
      );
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
    setBusy(true);
    try {
      if (view === "clusters" && selCluster) {
        await awsQuery("docdb", "DeleteDBCluster", { DBClusterIdentifier: selCluster.DBClusterIdentifier }, activeRegion);
        await qc.invalidateQueries({ queryKey: ["docdb", "clusters"] });
      } else if (view === "instances" && selInst) {
        await awsQuery("docdb", "DeleteDBInstance", { DBInstanceIdentifier: selInst.DBInstanceIdentifier }, activeRegion);
        await qc.invalidateQueries({ queryKey: ["docdb", "instances"] });
      } else if (view === "subnet-groups" && selSG) {
        await awsQuery("docdb", "DeleteDBSubnetGroup", { DBSubnetGroupName: selSG.DBSubnetGroupName }, activeRegion);
        await qc.invalidateQueries({ queryKey: ["docdb", "subnet-groups"] });
      } else if (view === "snapshots" && selSnap) {
        await awsQuery(
          "docdb",
          "DeleteDBClusterSnapshot",
          { DBClusterSnapshotIdentifier: selSnap.DBClusterSnapshotIdentifier },
          activeRegion,
        );
        await qc.invalidateQueries({ queryKey: ["docdb", "snapshots"] });
      }
      notifySuccess("Deleted");
      setDeleteOpen(false);
      clearSplitPanel();
    } catch (e) {
      notifyError("Delete failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  if (createOpen) {
    const clusterOpts = clusters.map((c) => ({ label: c.DBClusterIdentifier, value: c.DBClusterIdentifier }));
    const sgOpts = [
      { label: "Default", value: "" },
      ...subnetGroups.map((g) => ({ label: g.DBSubnetGroupName, value: g.DBSubnetGroupName })),
    ];
    return (
      <AwsCreatePage
        title={`Create DocumentDB ${view.slice(0, -1)}`}
        description="Managed MongoDB-compatible document database clusters and instances."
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
            <FormField label="Identifier">
              <Input value={idInput} onChange={({ detail }) => setIdInput(detail.value)} />
            </FormField>
            {view === "clusters" && (
              <>
                <FormField label="Engine version">
                  <Select
                    selectedOption={ENGINE_VERSIONS.find((o) => o.value === engineVer) ?? ENGINE_VERSIONS[0]}
                    onChange={({ detail }) => setEngineVer(detail.selectedOption.value || "5.0.0")}
                    options={ENGINE_VERSIONS}
                  />
                </FormField>
                <FormField label="Port">
                  <Input type="number" value={port} onChange={({ detail }) => setPort(detail.value)} />
                </FormField>
                <FormField label="Master username">
                  <Input value={refInput} onChange={({ detail }) => setRefInput(detail.value)} placeholder="docdbadmin" />
                </FormField>
                <FormField label="Master password">
                  <Input type="password" value={masterPass} onChange={({ detail }) => setMasterPass(detail.value)} />
                </FormField>
                <FormField label="Subnet group">
                  <Select
                    selectedOption={sgOpts.find((o) => o.value === subnetGrp) ?? sgOpts[0]}
                    onChange={({ detail }) => setSubnetGrp(detail.selectedOption.value || "")}
                    options={sgOpts}
                  />
                </FormField>
                <FormField label="VPC security groups">
                  <AwsSecurityGroupMultiselect securityGroups={securityGroups} values={selSGIds} onChange={setSelSGIds} />
                </FormField>
                <Checkbox checked={encrypted} onChange={({ detail }) => setEncrypted(detail.checked)}>
                  Enable storage encryption at rest
                </Checkbox>
              </>
            )}
            {(view === "instances" || view === "snapshots") && (
              <FormField label="Cluster">
                <Select
                  selectedOption={
                    clusterOpts.find((o) => o.value === (refInput || clusters[0]?.DBClusterIdentifier)) ?? null
                  }
                  onChange={({ detail }) => setRefInput(detail.selectedOption.value || "")}
                  options={clusterOpts}
                  placeholder="Select cluster"
                />
              </FormField>
            )}
            {view === "instances" && (
              <FormField label="Instance class">
                <Select
                  selectedOption={INSTANCE_CLASSES.find((o) => o.value === instClass) ?? INSTANCE_CLASSES[0]}
                  onChange={({ detail }) => setInstClass(detail.selectedOption.value || "db.t3.medium")}
                  options={INSTANCE_CLASSES}
                />
              </FormField>
            )}
            {view === "subnet-groups" && (
              <FormField label="Subnets">
                <AwsSubnetMultiselect subnets={subnets} values={selSubIds} onChange={setSelSubIds} />
              </FormField>
            )}
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  const activeCol =
    view === "clusters" ? cCol : view === "instances" ? iCol : view === "subnet-groups" ? sgCol : snCol;
  const activeCount =
    view === "clusters"
      ? clusters.length
      : view === "instances"
        ? instances.length
        : view === "subnet-groups"
          ? subnetGroups.length
          : snapshots.length;
  const activeLoading =
    view === "clusters"
      ? clustersQ.isLoading
      : view === "instances"
        ? instQ.isLoading
        : view === "subnet-groups"
          ? sgQ.isLoading
          : snapQ.isLoading;
  const deleteTargetName =
    view === "clusters"
      ? selCluster?.DBClusterIdentifier
      : view === "instances"
        ? selInst?.DBInstanceIdentifier
        : view === "subnet-groups"
          ? selSG?.DBSubnetGroupName
          : selSnap?.DBClusterSnapshotIdentifier;

  const actionItems =
    view === "snapshots"
      ? [
          { id: "restore", text: "Restore cluster", disabled: !selSnap },
          { id: "delete", text: "Delete", disabled: !selSnap },
        ]
      : [{ id: "delete", text: "Delete", disabled: activeCol.selectedItems.length === 0 }];

  return (
    <>
      {clustersQ.error && (
        <Box padding={{ bottom: "s" }}>
          <AccessDeniedAlert error={clustersQ.error} />
        </Box>
      )}
      <Table
        {...(activeCol.tableProps as Record<string, unknown>)}
        items={activeCol.tableProps.items as never[]}
        columnDefinitions={activeCol.tableProps.columnDefinitions as never[]}
        variant="full-page"
        stickyHeader
        loading={activeLoading}
        header={
          <Header
            variant="awsui-h1-sticky"
            counter={`(${activeCount})`}
            info={<AwsInfoLink service="docdb" view={view} />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" ariaLabel="Refresh" onClick={() => void qc.invalidateQueries({ queryKey: ["docdb"] })} />
                <ButtonDropdown
                  disabled={activeCol.selectedItems.length === 0}
                  items={actionItems}
                  onItemClick={({ detail }) => {
                    if (detail.id === "restore") {
                      setRestoreId(`${selSnap?.DBClusterIdentifier || "docdb"}-restored`);
                      setRestoreOpen(true);
                    } else if (detail.id === "delete") {
                      setDeleteOpen(true);
                    }
                  }}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => setCreateOpen(true)}>
                  Create
                </Button>
              </SpaceBetween>
            }
          >
            Amazon DocumentDB
          </Header>
        }
      />

      <AwsConfirmDeleteModal
        visible={deleteOpen}
        title={`Delete DocumentDB ${view.slice(0, -1)}`}
        resourceType={view === "subnet-groups" ? "subnet group" : view.slice(0, -1)}
        resourceNames={deleteTargetName ? [deleteTargetName] : []}
        loading={busy}
        onDismiss={() => setDeleteOpen(false)}
        onConfirm={() => void handleDelete()}
      />

      <Modal
        visible={restoreOpen}
        onDismiss={() => setRestoreOpen(false)}
        header={`Restore from snapshot: ${selSnap?.DBClusterSnapshotIdentifier || ""}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setRestoreOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} disabled={!restoreId.trim()} onClick={() => void handleRestore()}>
                Restore
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <FormField label="New cluster identifier">
          <Input value={restoreId} onChange={({ detail }) => setRestoreId(detail.value)} />
        </FormField>
      </Modal>
    </>
  );
}
