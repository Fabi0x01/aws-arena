import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import { awsQuery, extractXmlBlocks } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

export function RedshiftPage() {
  const { activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();

  const q = useQuery({
    queryKey: ["redshift", activeRegion],
    queryFn: async () => {
      const xml = await awsQuery("redshift", "DescribeClusters", {}, activeRegion);
      return extractXmlBlocks(xml, "Cluster", ["ClusterIdentifier", "NodeType", "ClusterStatus", "DBName", "MasterUsername"]);
    },
  });

  const clusters = q.data ?? [];
  const col = useResourceCollection({
    items: clusters,
    filterText: (c) => `${c.ClusterIdentifier || ""} ${c.NodeType || ""} ${c.ClusterStatus || ""}`,
    resetKey: activeRegion,
  });

  const [createOpen, setCreateOpen] = useState(false);
  const [id, setId] = useState("");
  const [nodeType, setNodeType] = useState("dc2.large");
  const [dbName, setDbName] = useState("dev");
  const [user, setUser] = useState("awsuser");
  const [pass, setPass] = useState("ArenaRedshift1!");
  const [busy, setBusy] = useState(false);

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

  const handleDelete = async (clusterId: string) => {
    setBusy(true);
    try {
      await awsQuery("redshift", "DeleteCluster", {
        ClusterIdentifier: clusterId,
        SkipFinalClusterSnapshot: "true",
      }, activeRegion);
      notifySuccess(`Deleted Redshift cluster ${clusterId}`);
      qc.invalidateQueries({ queryKey: ["redshift"] });
    } catch (e) {
      notifyError("Delete cluster failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="Amazon Redshift provisioned data warehouse clusters."
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            <Button iconName="refresh" onClick={() => void q.refetch()}>Refresh</Button>
            <Button variant="primary" onClick={() => setCreateOpen(true)}>Create cluster</Button>
          </SpaceBetween>
        }
      >
        <SpaceBetween direction="horizontal" size="xs">
          <ServiceIcon id="redshift" size="sm" />
          <span>Amazon Redshift Clusters</span>
        </SpaceBetween>
      </Header>

      {q.isError && <AccessDeniedAlert error={q.error} />}

      <Table
        loading={q.isLoading}
        items={col.pageItems}
        trackBy="ClusterIdentifier"
        filter={col.filterControl("Filter Redshift clusters")}
        pagination={col.paginationControl()}
        preferences={col.preferencesControl()}
        empty={<Box textAlign="center" color="text-body-secondary">No Redshift clusters found.</Box>}
        columnDefinitions={[
          { id: "id", header: "Cluster identifier", cell: (c) => <ResourceLabel type="redshift-cluster" name={c.ClusterIdentifier || "—"} /> },
          { id: "node", header: "Node type", cell: (c) => c.NodeType || "—" },
          { id: "db", header: "Database", cell: (c) => c.DBName || "—" },
          {
            id: "status",
            header: "Status",
            cell: (c) => (
              <StatusIndicator type={c.ClusterStatus === "available" ? "success" : "in-progress"}>
                {c.ClusterStatus || "available"}
              </StatusIndicator>
            ),
          },
          {
            id: "actions",
            header: "Actions",
            cell: (c) => c.ClusterIdentifier ? (
              <Button disabled={busy} onClick={() => void handleDelete(c.ClusterIdentifier!)}>Delete</Button>
            ) : null,
          },
        ]}
      />

      {createOpen && (
        <Modal
          visible
          onDismiss={() => setCreateOpen(false)}
          header="Create Redshift cluster"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="link" onClick={() => setCreateOpen(false)}>Cancel</Button>
                <Button variant="primary" loading={busy} disabled={!id.trim()} onClick={() => void handleCreate()}>Create</Button>
              </SpaceBetween>
            </Box>
          }
        >
          <SpaceBetween size="m">
            <FormField label="Cluster identifier">
              <Input value={id} onChange={({ detail }) => setId(detail.value)} placeholder="analytics-dw" />
            </FormField>
            <FormField label="Node type">
              <Input value={nodeType} onChange={({ detail }) => setNodeType(detail.value)} />
            </FormField>
            <FormField label="Database name">
              <Input value={dbName} onChange={({ detail }) => setDbName(detail.value)} />
            </FormField>
            <FormField label="Master username">
              <Input value={user} onChange={({ detail }) => setUser(detail.value)} />
            </FormField>
            <FormField label="Master password">
              <Input type="password" value={pass} onChange={({ detail }) => setPass(detail.value)} />
            </FormField>
          </SpaceBetween>
        </Modal>
      )}
    </SpaceBetween>
  );
}
