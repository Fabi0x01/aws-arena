import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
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
import { awsRest } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  AwsSubnetMultiselect,
  AwsVpcSelect,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";
import { useVPCOverview } from "./VPCPage";

interface MSKCluster {
  ClusterArn?: string;
  ClusterName?: string;
  ClusterType?: string;
  State?: string;
}

export function MSKPage() {
  const { activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  useLayoutContentType("table");

  const q = useQuery({
    queryKey: ["msk", activeRegion],
    queryFn: () => awsRest<{ ClusterInfoList?: MSKCluster[] }>("kafka", "ListClustersV2", "GET", "/api/v2/clusters", { region: activeRegion, parseJson: true }),
  });

  const [createOpen, setCreateOpen] = useState(false);
  const [deleteModal, setDeleteModal] = useState<MSKCluster[] | null>(null);
  const [name, setName] = useState("");
  const [selectedVpcId, setSelectedVpcId] = useState("");
  const [selectedSubnets, setSelectedSubnets] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const selectRef = useRef<((items: readonly MSKCluster[]) => void) | null>(null);
  const vpcQ = useVPCOverview();
  const vpcs = vpcQ.data?.vpcs ?? [];
  const subnets = vpcQ.data?.subnets ?? [];

  const handleDelete = async (arn: string) => {
    setBusy(true);
    try {
      await awsRest("kafka", "DeleteCluster", "DELETE", `/v1/clusters/${encodeURIComponent(arn)}`, { region: activeRegion });
      notifySuccess("Deleted MSK cluster");
      qc.invalidateQueries({ queryKey: ["msk"] });
    } catch (e) {
      notifyError("Delete MSK cluster failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const columns = useMemo<AwsColumnDef<MSKCluster>[]>(
    () => [
      { id: "name", header: "Cluster name", alwaysVisible: true, sortValue: (c) => c.ClusterName || "", cell: (c) => <Link onFollow={() => selectRef.current?.([c])}>{c.ClusterName || "—"}</Link> },
      { id: "type", header: "Type", sortValue: (c) => c.ClusterType || "SERVERLESS", cell: (c) => c.ClusterType || "SERVERLESS" },
      {
        id: "state",
        header: "State",
        sortValue: (c) => c.State || "ACTIVE",
        cell: (c) => (
          <StatusIndicator type={c.State === "ACTIVE" ? "success" : "in-progress"}>
            {c.State || "ACTIVE"}
          </StatusIndicator>
        ),
      },
      { id: "arn", header: "ARN", sortValue: (c) => c.ClusterArn || "", cell: (c) => <AwsCopyableValue value={c.ClusterArn} copyLabel="Cluster ARN" /> },
      {
        id: "actions",
        header: "Actions",
        cell: (c) => c.ClusterArn ? (
          <Button disabled={busy} onClick={() => void handleDelete(c.ClusterArn!)}>Delete</Button>
        ) : null,
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [busy, activeRegion],
  );

  const col = useAwsCollection<MSKCluster>({
    items: q.data?.ClusterInfoList ?? [],
    columnDefinitions: columns,
    trackBy: (c) => c.ClusterArn || c.ClusterName || "",
    storageKey: "msk.clusters",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter MSK clusters",
    filteringProperties: [
      { key: "name", propertyLabel: "Cluster name", getValue: (c) => c.ClusterName },
      { key: "type", propertyLabel: "Type", getValue: (c) => c.ClusterType || "SERVERLESS" },
      { key: "state", propertyLabel: "State", getValue: (c) => c.State || "ACTIVE" },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No clusters",
    emptySubtitle: "No MSK clusters found.",
    tableLabel: "MSK clusters",
  });
  selectRef.current = col.setSelectedItems;

  useEffect(() => {
    if (col.selectedItems.length !== 1) { clearSplitPanel(); return; }
    const c = col.selectedItems[0];
    setSplitPanel({
      header: `Cluster: ${c.ClusterName || ""}`,
      content: (
        <KeyValuePairs
          columns={2}
          items={[
            { label: "Cluster name", value: c.ClusterName || "—" },
            { label: "Type", value: c.ClusterType || "SERVERLESS" },
            { label: "State", value: c.State || "ACTIVE" },
            { label: "ARN", value: <AwsCopyableValue value={c.ClusterArn} copyLabel="Cluster ARN" /> },
          ]}
        />
      ),
    });
  }, [col.selectedItems, setSplitPanel, clearSplitPanel]);

  const handleCreate = async () => {
    setBusy(true);
    try {
      // aws-emulator Serverless MSK requires ClientAuthentication.Sasl.Iam.Enabled = true
      await awsRest("kafka", "CreateClusterV2", "POST", "/api/v2/clusters", {
        body: {
          ClusterName: name.trim(),
          Serverless: {
            VpcConfigs: [{ SubnetIds: selectedSubnets }],
            ClientAuthentication: { Sasl: { Iam: { Enabled: true } } },
          },
        },
        region: activeRegion,
        parseJson: true,
      });
      notifySuccess(`Created MSK serverless cluster ${name.trim()}`);
      setCreateOpen(false);
      setName("");
      setSelectedVpcId("");
      setSelectedSubnets([]);
      qc.invalidateQueries({ queryKey: ["msk"] });
    } catch (e) {
      notifyError("Create MSK cluster failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create MSK Serverless cluster"
        description="Provision an Amazon MSK Serverless cluster with IAM SASL authentication enabled."
        service="msk"
        view="clusters"
        iconId="msk"
        submitLabel="Create"
        loading={busy}
        submitDisabled={!name.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreate()}
        summary={
          <Container header={<Header variant="h2">Cluster summary</Header>}>
            <KeyValuePairs
              items={[
                { label: "Cluster name", value: name.trim() || "—" },
                { label: "Cluster type", value: "Serverless" },
                { label: "VPC", value: selectedVpcId || "All VPCs" },
                { label: "Subnets", value: selectedSubnets.length > 0 ? selectedSubnets.join(", ") : "None selected" },
                { label: "Authentication", value: "IAM SASL (Enabled)" },
                { label: "Region", value: activeRegion },
              ]}
            />
          </Container>
        }
      >
        <Container header={<Header variant="h2">Cluster settings</Header>}>
          <SpaceBetween size="m">
            <FormField label="Cluster name">
              <Input value={name} onChange={({ detail }) => setName(detail.value)} placeholder="events-msk" />
            </FormField>
            <FormField label="VPC">
              <AwsVpcSelect
                vpcs={vpcs}
                value={selectedVpcId}
                onChange={(nextVpc) => {
                  setSelectedVpcId(nextVpc);
                  setSelectedSubnets([]);
                }}
                loading={vpcQ.isLoading}
                allowAll
              />
            </FormField>
            <FormField label="Subnets" description="Select one or more subnets for your Serverless cluster VPC configuration.">
              <AwsSubnetMultiselect
                subnets={subnets}
                values={selectedSubnets}
                onChange={setSelectedSubnets}
                vpcId={selectedVpcId || undefined}
                loading={vpcQ.isLoading}
              />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {q.isError && <AccessDeniedAlert error={q.error} />}

      <Table<MSKCluster>
        {...col.tableProps}
        stickyHeader={false}
        header={
          <Header
            variant="h1"
            counter={col.headerCounter}
            info={<AwsInfoLink service="msk" view="clusters" />}
            description="Managed Streaming for Apache Kafka clusters (IAM SASL enabled by default for Serverless)."
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => void q.refetch()}>Refresh</Button>
                <ButtonDropdown
                  disabled={col.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteModal([...col.selectedItems]);
                  }}
                  items={[{ id: "delete", text: col.selectedItems.length > 1 ? `Delete selected (${col.selectedItems.length})` : "Delete selected" }]}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => { setSelectedVpcId(""); setSelectedSubnets([]); setCreateOpen(true); }}>Create cluster</Button>
              </SpaceBetween>
            }
          >
            <SpaceBetween direction="horizontal" size="xs">
              <ServiceIcon id="msk" size="sm" />
              <span>Amazon MSK Clusters</span>
            </SpaceBetween>
          </Header>
        }
      />

      {deleteModal !== null && (
      <AwsConfirmDeleteModal
        visible
        title={`Delete MSK cluster${deleteModal.length === 1 ? "" : "s"}`}
        resourceType="MSK cluster"
        resourceNames={deleteModal.map((c) => c.ClusterName || c.ClusterArn || "")}
        confirmWord={deleteModal.length === 1 ? deleteModal[0].ClusterName || "delete" : "delete"}
        loading={busy}
        onDismiss={() => setDeleteModal(null)}
        onConfirm={async () => {
          const items = deleteModal;
          if (items.length === 0) return;
          setBusy(true);
          try {
            for (const c of items) {
              if (c.ClusterArn) await awsRest("kafka", "DeleteCluster", "DELETE", `/v1/clusters/${encodeURIComponent(c.ClusterArn)}`, { region: activeRegion });
            }
            notifySuccess(`Deleted ${items.length} MSK cluster(s)`);
            col.setSelectedItems([]);
            setDeleteModal(null);
            qc.invalidateQueries({ queryKey: ["msk"] });
          } catch (e) {
            notifyError("Delete MSK cluster failed", e instanceof Error ? e.message : String(e));
          } finally {
            setBusy(false);
          }
        }}
      />
      )}
    </SpaceBetween>
  );
}
