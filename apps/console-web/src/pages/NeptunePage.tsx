import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import { awsQuery, extractXmlBlocks } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";

interface NeptuneClusterRow {
  id: string;
  arn: string;
  engineVersion: string;
  status: string;
  endpoint: string;
  readerEndpoint: string;
  port: string;
}

interface NeptuneInstanceRow {
  id: string;
  clusterId: string;
  instanceClass: string;
  status: string;
  address: string;
  az: string;
}

interface NeptuneSnapshotRow {
  id: string;
  clusterId: string;
  status: string;
  engineVersion: string;
}

interface NeptuneSubnetGroupRow {
  name: string;
  description: string;
  status: string;
}

export function NeptunePage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view =
    route.view === "instances" || route.view === "snapshots" || route.view === "subnet-groups"
      ? route.view
      : "clusters";
  useLayoutContentType("table");

  const [busy, setBusy] = useState(false);
  const [createClusterOpen, setCreateClusterOpen] = useState(false);
  const [clusterId, setClusterId] = useState("graph-prod");
  const [engineVersion, setEngineVersion] = useState("1.3.2.1");
  const [deleteCluster, setDeleteCluster] = useState<NeptuneClusterRow | null>(null);

  const [createInstOpen, setCreateInstOpen] = useState(false);
  const [instId, setInstId] = useState("graph-prod-1");
  const [instCluster, setInstCluster] = useState("graph-prod");
  const [instClass, setInstClass] = useState("db.t3.medium");
  const [deleteInst, setDeleteInst] = useState<NeptuneInstanceRow | null>(null);

  const [createSnapOpen, setCreateSnapOpen] = useState(false);
  const [snapId, setSnapId] = useState("graph-prod-snap-1");
  const [snapCluster, setSnapCluster] = useState("graph-prod");
  const [deleteSnap, setDeleteSnap] = useState<NeptuneSnapshotRow | null>(null);

  const [createSGOpen, setCreateSGOpen] = useState(false);
  const [sgName, setSgName] = useState("neptune-subnets");
  const [sgDesc, setSgDesc] = useState("Private subnets for Neptune");
  const [deleteSG, setDeleteSG] = useState<NeptuneSubnetGroupRow | null>(null);

  const clustersQ = useQuery({
    queryKey: ["neptune", "clusters", activeRegion],
    queryFn: async () => {
      const xml = await awsQuery("neptune", "DescribeDBClusters", { Version: "2014-10-31" }, activeRegion);
      return extractXmlBlocks(xml, "DBCluster", [
        "DBClusterIdentifier",
        "DBClusterArn",
        "EngineVersion",
        "Status",
        "Endpoint",
        "ReaderEndpoint",
        "Port",
      ]).map((b) => ({
        id: b.DBClusterIdentifier,
        arn: b.DBClusterArn,
        engineVersion: b.EngineVersion,
        status: b.Status,
        endpoint: b.Endpoint,
        readerEndpoint: b.ReaderEndpoint,
        port: b.Port,
      }));
    },
  });

  const instancesQ = useQuery({
    queryKey: ["neptune", "instances", activeRegion],
    queryFn: async () => {
      const xml = await awsQuery("neptune", "DescribeDBInstances", { Version: "2014-10-31" }, activeRegion);
      return extractXmlBlocks(xml, "DBInstance", [
        "DBInstanceIdentifier",
        "DBClusterIdentifier",
        "DBInstanceClass",
        "DBInstanceStatus",
        "Address",
        "AvailabilityZone",
      ]).map((b) => ({
        id: b.DBInstanceIdentifier,
        clusterId: b.DBClusterIdentifier,
        instanceClass: b.DBInstanceClass,
        status: b.DBInstanceStatus,
        address: b.Address,
        az: b.AvailabilityZone,
      }));
    },
    enabled: view === "instances",
  });

  const snapshotsQ = useQuery({
    queryKey: ["neptune", "snapshots", activeRegion],
    queryFn: async () => {
      const xml = await awsQuery("neptune", "DescribeDBClusterSnapshots", { Version: "2014-10-31" }, activeRegion);
      return extractXmlBlocks(xml, "DBClusterSnapshot", [
        "DBClusterSnapshotIdentifier",
        "DBClusterIdentifier",
        "Status",
        "EngineVersion",
      ]).map((b) => ({
        id: b.DBClusterSnapshotIdentifier,
        clusterId: b.DBClusterIdentifier,
        status: b.Status,
        engineVersion: b.EngineVersion,
      }));
    },
    enabled: view === "snapshots",
  });

  const sgQ = useQuery({
    queryKey: ["neptune", "subnet-groups", activeRegion],
    queryFn: async () => {
      const xml = await awsQuery("neptune", "DescribeDBSubnetGroups", { Version: "2014-10-31" }, activeRegion);
      return extractXmlBlocks(xml, "DBSubnetGroup", [
        "DBSubnetGroupName",
        "DBSubnetGroupDescription",
        "SubnetGroupStatus",
      ]).map((b) => ({
        name: b.DBSubnetGroupName,
        description: b.DBSubnetGroupDescription,
        status: b.SubnetGroupStatus,
      }));
    },
    enabled: view === "subnet-groups",
  });

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      await qc.invalidateQueries({ queryKey: ["neptune"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const clusterCols = useMemo<AwsColumnDef<NeptuneClusterRow>[]>(
    () => [
      { id: "id", header: "DB identifier", alwaysVisible: true, sortValue: (r) => r.id, cell: (r) => r.id },
      { id: "status", header: "Status", cell: (r) => <StatusIndicator type="success">{r.status || "available"}</StatusIndicator> },
      { id: "ver", header: "Engine version", cell: (r) => r.engineVersion || "1.3.2.1" },
      { id: "port", header: "Port", cell: (r) => r.port || "8182" },
      { id: "ep", header: "Writer endpoint", cell: (r) => <span className="aws-mono">{r.endpoint || "—"}</span> },
    ],
    [],
  );

  const instCols = useMemo<AwsColumnDef<NeptuneInstanceRow>[]>(
    () => [
      { id: "id", header: "Instance ID", alwaysVisible: true, cell: (r) => r.id },
      { id: "cluster", header: "Cluster", cell: (r) => r.clusterId || "—" },
      { id: "cls", header: "Instance class", cell: (r) => r.instanceClass },
      { id: "az", header: "AZ", cell: (r) => r.az || "—" },
      { id: "status", header: "Status", cell: (r) => <StatusIndicator type="success">{r.status || "available"}</StatusIndicator> },
      { id: "actions", header: "Actions", cell: (r) => <Button disabled={busy} onClick={() => setDeleteInst(r)}>Delete</Button> },
    ],
    [busy],
  );

  const snapCols = useMemo<AwsColumnDef<NeptuneSnapshotRow>[]>(
    () => [
      { id: "id", header: "Snapshot ID", alwaysVisible: true, cell: (r) => r.id },
      { id: "cluster", header: "DB cluster", cell: (r) => r.clusterId },
      { id: "ver", header: "Engine version", cell: (r) => r.engineVersion },
      { id: "status", header: "Status", cell: (r) => <StatusIndicator type="success">{r.status || "available"}</StatusIndicator> },
      { id: "actions", header: "Actions", cell: (r) => <Button disabled={busy} onClick={() => setDeleteSnap(r)}>Delete</Button> },
    ],
    [busy],
  );

  const sgCols = useMemo<AwsColumnDef<NeptuneSubnetGroupRow>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, cell: (r) => r.name },
      { id: "desc", header: "Description", cell: (r) => r.description || "—" },
      { id: "status", header: "Status", cell: (r) => <StatusIndicator type="success">{r.status || "Complete"}</StatusIndicator> },
      { id: "actions", header: "Actions", cell: (r) => <Button disabled={busy} onClick={() => setDeleteSG(r)}>Delete</Button> },
    ],
    [busy],
  );

  const clustersCol = useAwsCollection<NeptuneClusterRow>({
    items: clustersQ.data ?? [],
    columnDefinitions: clusterCols,
    trackBy: (r) => r.id,
    storageKey: "neptune.clusters",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter Neptune clusters",
    filteringProperties: [{ key: "id", propertyLabel: "Identifier", getValue: (r) => r.id }],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: clustersQ.isLoading,
    emptyTitle: "No Neptune clusters",
    emptySubtitle: "Create a graph database cluster to store connected datasets using Gremlin, openCypher, or SPARQL.",
    tableLabel: "Neptune clusters",
  });

  const instsCol = useAwsCollection<NeptuneInstanceRow>({
    items: instancesQ.data ?? [],
    columnDefinitions: instCols,
    trackBy: (r) => r.id,
    storageKey: "neptune.instances",
    filterMode: "property",
    filteringPlaceholder: "Filter Neptune instances",
    filteringProperties: [{ key: "id", propertyLabel: "Instance ID", getValue: (r) => r.id }],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: instancesQ.isLoading,
    emptyTitle: "No Neptune instances",
    emptySubtitle: "Add writer or reader instances to an existing Neptune cluster.",
    tableLabel: "Neptune instances",
  });

  const snapsCol = useAwsCollection<NeptuneSnapshotRow>({
    items: snapshotsQ.data ?? [],
    columnDefinitions: snapCols,
    trackBy: (r) => r.id,
    storageKey: "neptune.snapshots",
    filterMode: "property",
    filteringPlaceholder: "Filter cluster snapshots",
    filteringProperties: [{ key: "id", propertyLabel: "Snapshot ID", getValue: (r) => r.id }],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: snapshotsQ.isLoading,
    emptyTitle: "No snapshots",
    emptySubtitle: "Take a manual snapshot of a Neptune DB cluster for backup or restore.",
    tableLabel: "Neptune snapshots",
  });

  const sgCol = useAwsCollection<NeptuneSubnetGroupRow>({
    items: sgQ.data ?? [],
    columnDefinitions: sgCols,
    trackBy: (r) => r.name,
    storageKey: "neptune.subnet-groups",
    filterMode: "property",
    filteringPlaceholder: "Filter subnet groups",
    filteringProperties: [{ key: "name", propertyLabel: "Name", getValue: (r) => r.name }],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: sgQ.isLoading,
    emptyTitle: "No subnet groups",
    emptySubtitle: "Create a DB subnet group spanning multiple Availability Zones.",
    tableLabel: "Neptune subnet groups",
  });

  const selCluster = clustersCol.selectedItems[0];

  useEffect(() => {
    if (view !== "clusters" || !selCluster) {
      clearSplitPanel();
      return;
    }
    setSplitPanel({
      header: `Cluster: ${selCluster.id}`,
      open: true,
      content: (
        <KeyValuePairs
          columns={2}
          items={[
            { label: "ARN", value: <AwsCopyableValue value={selCluster.arn} copyLabel="Cluster ARN" /> },
            { label: "Engine version", value: selCluster.engineVersion || "1.3.2.1" },
            { label: "Writer endpoint", value: <AwsCopyableValue value={selCluster.endpoint} copyLabel="Writer endpoint" /> },
            { label: "Reader endpoint", value: <AwsCopyableValue value={selCluster.readerEndpoint} copyLabel="Reader endpoint" /> },
          ]}
        />
      ),
    });
  }, [view, selCluster, setSplitPanel, clearSplitPanel]);

  useEffect(() => () => clearSplitPanel(), [clearSplitPanel]);

  return (
    <SpaceBetween size="l">
      {(clustersQ.error || instancesQ.error || snapshotsQ.error || sgQ.error) && (
        <AccessDeniedAlert error={clustersQ.error || instancesQ.error || snapshotsQ.error || sgQ.error} />
      )}

      {view === "clusters" && (
        <Table<NeptuneClusterRow>
          {...clustersCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={clustersCol.headerCounter}
              info={<AwsInfoLink service="neptune" view="clusters" />}
              description="Fast, reliable, fully managed graph database service."
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => void clustersQ.refetch()} />
                  <ButtonDropdown
                    disabled={!selCluster || busy}
                    items={[
                      { id: "failover", text: "Failover" },
                      { id: "delete", text: "Delete" },
                    ]}
                    onItemClick={({ detail }) => {
                      if (!selCluster) return;
                      if (detail.id === "failover") {
                        void run(`Failed over ${selCluster.id}`, () =>
                          awsQuery("neptune", "FailoverDBCluster", { Version: "2014-10-31", DBClusterIdentifier: selCluster.id }, activeRegion),
                        );
                      } else if (detail.id === "delete") {
                        setDeleteCluster(selCluster);
                      }
                    }}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => setCreateClusterOpen(true)}>Create database</Button>
                </SpaceBetween>
              }
            >
              Neptune clusters
            </Header>
          }
        />
      )}

      {view === "instances" && (
        <Table<NeptuneInstanceRow>
          {...instsCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={instsCol.headerCounter}
              info={<AwsInfoLink service="neptune" view="instances" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => void instancesQ.refetch()} />
                  <Button variant="primary" onClick={() => setCreateInstOpen(true)}>Add instance</Button>
                </SpaceBetween>
              }
            >
              Neptune instances
            </Header>
          }
        />
      )}

      {view === "snapshots" && (
        <Table<NeptuneSnapshotRow>
          {...snapsCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={snapsCol.headerCounter}
              info={<AwsInfoLink service="neptune" view="snapshots" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => void snapshotsQ.refetch()} />
                  <Button variant="primary" onClick={() => setCreateSnapOpen(true)}>Take snapshot</Button>
                </SpaceBetween>
              }
            >
              Cluster snapshots
            </Header>
          }
        />
      )}

      {view === "subnet-groups" && (
        <Table<NeptuneSubnetGroupRow>
          {...sgCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={sgCol.headerCounter}
              info={<AwsInfoLink service="neptune" view="subnet-groups" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => void sgQ.refetch()} />
                  <Button variant="primary" onClick={() => setCreateSGOpen(true)}>Create subnet group</Button>
                </SpaceBetween>
              }
            >
              Subnet groups
            </Header>
          }
        />
      )}

      <Modal
        visible={createClusterOpen}
        onDismiss={() => setCreateClusterOpen(false)}
        header="Create Neptune DB cluster"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setCreateClusterOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!clusterId.trim()}
                onClick={() =>
                  void run(`Created Neptune cluster ${clusterId.trim()}`, async () => {
                    await awsQuery(
                      "neptune",
                      "CreateDBCluster",
                      { Version: "2014-10-31", DBClusterIdentifier: clusterId.trim(), Engine: "neptune", EngineVersion: engineVersion.trim() },
                      activeRegion,
                    );
                    setCreateClusterOpen(false);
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
          <FormField label="DB cluster identifier"><Input value={clusterId} onChange={({ detail }) => setClusterId(detail.value)} /></FormField>
          <FormField label="Engine version"><Input value={engineVersion} onChange={({ detail }) => setEngineVersion(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={createInstOpen}
        onDismiss={() => setCreateInstOpen(false)}
        header="Add Neptune DB instance"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setCreateInstOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!instId.trim() || !instCluster.trim()}
                onClick={() =>
                  void run(`Created instance ${instId.trim()}`, async () => {
                    await awsQuery(
                      "neptune",
                      "CreateDBInstance",
                      { Version: "2014-10-31", DBInstanceIdentifier: instId.trim(), DBClusterIdentifier: instCluster.trim(), DBInstanceClass: instClass.trim(), Engine: "neptune" },
                      activeRegion,
                    );
                    setCreateInstOpen(false);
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
          <FormField label="DB instance identifier"><Input value={instId} onChange={({ detail }) => setInstId(detail.value)} /></FormField>
          <FormField label="DB cluster identifier"><Input value={instCluster} onChange={({ detail }) => setInstCluster(detail.value)} /></FormField>
          <FormField label="DB instance class"><Input value={instClass} onChange={({ detail }) => setInstClass(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={createSnapOpen}
        onDismiss={() => setCreateSnapOpen(false)}
        header="Take cluster snapshot"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setCreateSnapOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!snapId.trim() || !snapCluster.trim()}
                onClick={() =>
                  void run(`Created snapshot ${snapId.trim()}`, async () => {
                    await awsQuery(
                      "neptune",
                      "CreateDBClusterSnapshot",
                      { Version: "2014-10-31", DBClusterSnapshotIdentifier: snapId.trim(), DBClusterIdentifier: snapCluster.trim() },
                      activeRegion,
                    );
                    setCreateSnapOpen(false);
                  })
                }
              >
                Take snapshot
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Snapshot identifier"><Input value={snapId} onChange={({ detail }) => setSnapId(detail.value)} /></FormField>
          <FormField label="DB cluster identifier"><Input value={snapCluster} onChange={({ detail }) => setSnapCluster(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={createSGOpen}
        onDismiss={() => setCreateSGOpen(false)}
        header="Create DB subnet group"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setCreateSGOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!sgName.trim()}
                onClick={() =>
                  void run(`Created subnet group ${sgName.trim()}`, async () => {
                    await awsQuery(
                      "neptune",
                      "CreateDBSubnetGroup",
                      { Version: "2014-10-31", DBSubnetGroupName: sgName.trim(), DBSubnetGroupDescription: sgDesc.trim() },
                      activeRegion,
                    );
                    setCreateSGOpen(false);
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
          <FormField label="Name"><Input value={sgName} onChange={({ detail }) => setSgName(detail.value)} /></FormField>
          <FormField label="Description"><Input value={sgDesc} onChange={({ detail }) => setSgDesc(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>

      <AwsConfirmDeleteModal
        visible={deleteCluster !== null}
        title="Delete Neptune cluster"
        resourceType="DB cluster"
        resourceNames={deleteCluster ? [deleteCluster.id] : []}
        loading={busy}
        onDismiss={() => setDeleteCluster(null)}
        onConfirm={() =>
          deleteCluster &&
          void run(`Deleted cluster ${deleteCluster.id}`, async () => {
            await awsQuery("neptune", "DeleteDBCluster", { Version: "2014-10-31", DBClusterIdentifier: deleteCluster.id }, activeRegion);
            setDeleteCluster(null);
            clearSplitPanel();
          })
        }
      />

      <AwsConfirmDeleteModal
        visible={deleteInst !== null}
        title="Delete Neptune instance"
        resourceType="DB instance"
        resourceNames={deleteInst ? [deleteInst.id] : []}
        loading={busy}
        onDismiss={() => setDeleteInst(null)}
        onConfirm={() =>
          deleteInst &&
          void run(`Deleted instance ${deleteInst.id}`, async () => {
            await awsQuery("neptune", "DeleteDBInstance", { Version: "2014-10-31", DBInstanceIdentifier: deleteInst.id }, activeRegion);
            setDeleteInst(null);
          })
        }
      />

      <AwsConfirmDeleteModal
        visible={deleteSnap !== null}
        title="Delete cluster snapshot"
        resourceType="snapshot"
        resourceNames={deleteSnap ? [deleteSnap.id] : []}
        loading={busy}
        onDismiss={() => setDeleteSnap(null)}
        onConfirm={() =>
          deleteSnap &&
          void run(`Deleted snapshot ${deleteSnap.id}`, async () => {
            await awsQuery("neptune", "DeleteDBClusterSnapshot", { Version: "2014-10-31", DBClusterSnapshotIdentifier: deleteSnap.id }, activeRegion);
            setDeleteSnap(null);
          })
        }
      />

      <AwsConfirmDeleteModal
        visible={deleteSG !== null}
        title="Delete subnet group"
        resourceType="subnet group"
        resourceNames={deleteSG ? [deleteSG.name] : []}
        loading={busy}
        onDismiss={() => setDeleteSG(null)}
        onConfirm={() =>
          deleteSG &&
          void run(`Deleted subnet group ${deleteSG.name}`, async () => {
            await awsQuery("neptune", "DeleteDBSubnetGroup", { Version: "2014-10-31", DBSubnetGroupName: deleteSG.name }, activeRegion);
            setDeleteSG(null);
          })
        }
      />
    </SpaceBetween>
  );
}
