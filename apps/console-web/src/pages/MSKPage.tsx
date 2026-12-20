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
import { awsRest } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface MSKCluster {
  ClusterArn?: string;
  ClusterName?: string;
  ClusterType?: string;
  State?: string;
}

export function MSKPage() {
  const { activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();

  const q = useQuery({
    queryKey: ["msk", activeRegion],
    queryFn: () => awsRest<{ ClusterInfoList?: MSKCluster[] }>("kafka", "ListClusters", "GET", "/api/v2/clusters", { region: activeRegion, parseJson: true }),
  });

  const clusters = q.data?.ClusterInfoList ?? [];
  const col = useResourceCollection({
    items: clusters,
    filterText: (c) => `${c.ClusterName || ""} ${c.ClusterArn || ""} ${c.State || ""}`,
    resetKey: activeRegion,
  });

  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState("");
  const [subnetIds, setSubnetIds] = useState("");
  const [busy, setBusy] = useState(false);

  const handleCreate = async () => {
    setBusy(true);
    try {
      // aws-emulator Serverless MSK requires ClientAuthentication.Sasl.Iam.Enabled = true
      await awsRest("kafka", "CreateClusterV2", "POST", "/api/v2/clusters", {
        body: {
          ClusterName: name.trim(),
          Serverless: {
            VpcConfigs: [{ SubnetIds: subnetIds.split(",").map((s) => s.trim()).filter(Boolean) }],
            ClientAuthentication: { Sasl: { Iam: { Enabled: true } } },
          },
        },
        region: activeRegion,
        parseJson: true,
      });
      notifySuccess(`Created MSK serverless cluster ${name.trim()}`);
      setCreateOpen(false);
      setName("");
      qc.invalidateQueries({ queryKey: ["msk"] });
    } catch (e) {
      notifyError("Create MSK cluster failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async (arn: string) => {
    setBusy(true);
    try {
      await awsRest("kafka", "DeleteCluster", "DELETE", `/api/v2/clusters/${encodeURIComponent(arn)}`, { region: activeRegion });
      notifySuccess(`Deleted MSK cluster`);
      qc.invalidateQueries({ queryKey: ["msk"] });
    } catch (e) {
      notifyError("Delete MSK cluster failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="Managed Streaming for Apache Kafka clusters (IAM SASL enabled by default for Serverless)."
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            <Button iconName="refresh" onClick={() => void q.refetch()}>Refresh</Button>
            <Button variant="primary" onClick={() => setCreateOpen(true)}>Create cluster</Button>
          </SpaceBetween>
        }
      >
        <SpaceBetween direction="horizontal" size="xs">
          <ServiceIcon id="msk" size="sm" />
          <span>Amazon MSK Clusters</span>
        </SpaceBetween>
      </Header>

      {q.isError && <AccessDeniedAlert error={q.error} />}

      <Table
        loading={q.isLoading}
        items={col.pageItems}
        trackBy="ClusterArn"
        filter={col.filterControl("Filter MSK clusters")}
        pagination={col.paginationControl()}
        preferences={col.preferencesControl()}
        empty={<Box textAlign="center" color="text-body-secondary">No MSK clusters found.</Box>}
        columnDefinitions={[
          { id: "name", header: "Cluster name", cell: (c) => c.ClusterName || "—" },
          { id: "type", header: "Type", cell: (c) => c.ClusterType || "SERVERLESS" },
          {
            id: "state",
            header: "State",
            cell: (c) => (
              <StatusIndicator type={c.State === "ACTIVE" ? "success" : "in-progress"}>
                {c.State || "ACTIVE"}
              </StatusIndicator>
            ),
          },
          { id: "arn", header: "ARN", cell: (c) => c.ClusterArn || "—" },
          {
            id: "actions",
            header: "Actions",
            cell: (c) => c.ClusterArn ? (
              <Button disabled={busy} onClick={() => void handleDelete(c.ClusterArn!)}>Delete</Button>
            ) : null,
          },
        ]}
      />

      {createOpen && (
        <Modal
          visible
          onDismiss={() => setCreateOpen(false)}
          header="Create MSK Serverless cluster"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="link" onClick={() => setCreateOpen(false)}>Cancel</Button>
                <Button variant="primary" loading={busy} disabled={!name.trim()} onClick={() => void handleCreate()}>Create</Button>
              </SpaceBetween>
            </Box>
          }
        >
          <SpaceBetween size="m">
            <FormField label="Cluster name">
              <Input value={name} onChange={({ detail }) => setName(detail.value)} placeholder="events-msk" />
            </FormField>
            <FormField label="Subnet IDs (comma-separated)">
              <Input value={subnetIds} onChange={({ detail }) => setSubnetIds(detail.value)} placeholder="subnet-123,subnet-456" />
            </FormField>
          </SpaceBetween>
        </Modal>
      )}
    </SpaceBetween>
  );
}
