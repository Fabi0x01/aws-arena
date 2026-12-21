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

interface HSMCluster { ClusterId?: string; State?: string; HsmType?: string; VpcId?: string; }
interface HSMBackup { BackupId?: string; ClusterId?: string; BackupState?: string; }

export function CloudHSMPage() {
  useLayoutContentType("table");
  const { route, activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "backups" ? "backups" : "clusters";

  const clustersQ = useQuery({
    queryKey: ["cloudhsmv2", "clusters", activeRegion],
    queryFn: () => awsJson<{ Clusters?: HSMCluster[] }>("cloudhsmv2", "BaldrApiService", "DescribeClusters", {}, "1.1", activeRegion),
    enabled: view === "clusters",
  });
  const backupsQ = useQuery({
    queryKey: ["cloudhsmv2", "backups", activeRegion],
    queryFn: () => awsJson<{ Backups?: HSMBackup[] }>("cloudhsmv2", "BaldrApiService", "DescribeBackups", {}, "1.1", activeRegion),
    enabled: view === "backups",
  });

  const clusters = useMemo(() => clustersQ.data?.Clusters ?? [], [clustersQ.data?.Clusters]);
  const backups = useMemo(() => backupsQ.data?.Backups ?? [], [backupsQ.data?.Backups]);

  const cCols = useMemo<AwsColumnDef<HSMCluster>[]>(() => [
    { id: "id", header: "Cluster ID", alwaysVisible: true, cell: (r) => <AwsCopyableValue value={r.ClusterId} copyLabel="cluster ID" /> },
    { id: "state", header: "State", cell: (r) => <StatusIndicator type="success">{r.State || "ACTIVE"}</StatusIndicator> },
    { id: "type", header: "HSM type", cell: (r) => r.HsmType || "hsm2m.medium" },
    { id: "vpc", header: "VPC", cell: (r) => r.VpcId || "—" },
  ], []);
  const bCols = useMemo<AwsColumnDef<HSMBackup>[]>(() => [
    { id: "id", header: "Backup ID", alwaysVisible: true, cell: (r) => <AwsCopyableValue value={r.BackupId} copyLabel="backup ID" /> },
    { id: "cluster", header: "Cluster ID", cell: (r) => r.ClusterId || "—" },
    { id: "state", header: "State", cell: (r) => <StatusIndicator type="success">{r.BackupState || "READY"}</StatusIndicator> },
  ], []);

  const cCol = useAwsCollection({ items: clusters, columnDefinitions: cCols, trackBy: (r) => r.ClusterId || "", storageKey: "hsm.clusters", selectionType: "single", emptyTitle: "No CloudHSM clusters" });
  const bCol = useAwsCollection({ items: backups, columnDefinitions: bCols, trackBy: (r) => r.BackupId || "", storageKey: "hsm.backups", selectionType: "single", emptyTitle: "No CloudHSM backups" });

  const [createOpen, setCreateOpen] = useState(false);
  const [subnetIds, setSubnetIds] = useState("subnet-00000000");
  const [hsmType, setHsmType] = useState("hsm2m.medium");
  const [busy, setBusy] = useState(false);
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const createCluster = async () => {
    setBusy(true);
    try {
      await awsJson("cloudhsmv2", "BaldrApiService", "CreateCluster", {
        HsmType: hsmType.trim() || "hsm2m.medium",
        SubnetIds: subnetIds.split(",").map((s) => s.trim()).filter(Boolean),
      }, "1.1", activeRegion);
      notifySuccess("CloudHSM cluster created");
      setCreateOpen(false);
      await qc.invalidateQueries({ queryKey: ["cloudhsmv2", "clusters"] });
    } catch (e) {
      notifyError("CreateCluster failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async () => {
    try {
      if (view === "clusters" && cCol.selectedItems[0]?.ClusterId) {
        await awsJson("cloudhsmv2", "BaldrApiService", "DeleteCluster", { ClusterId: cCol.selectedItems[0].ClusterId }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["cloudhsmv2", "clusters"] });
      } else if (view === "backups" && bCol.selectedItems[0]?.BackupId) {
        await awsJson("cloudhsmv2", "BaldrApiService", "DeleteBackup", { BackupId: bCol.selectedItems[0].BackupId }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["cloudhsmv2", "backups"] });
      }
      notifySuccess("Deleted");
    } catch (e) {
      notifyError("Delete failed", errMsg(e));
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create CloudHSM cluster"
        description="Provision a hardware security module cluster via Floci CloudHSM v2."
        breadcrumbs={[{ text: "CloudHSM", href: "#cloudhsmv2/clusters" }, { text: "Create", href: "#cloudhsmv2/clusters" }]}
        submitText="Create cluster"
        submitting={busy}
        onCancel={() => setCreateOpen(false)}
        onSubmit={createCluster}
      >
        <Container header={<Header variant="h2">Cluster configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="HSM type"><Input value={hsmType} onChange={({ detail }) => setHsmType(detail.value)} /></FormField>
            <FormField label="Subnet IDs (comma-separated)"><Input value={subnetIds} onChange={({ detail }) => setSubnetIds(detail.value)} /></FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        info={<AwsInfoLink service="cloudhsmv2" view={view} />}
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            <Button disabled={(view === "clusters" ? cCol : bCol).selectedItems.length === 0} onClick={handleDelete}>Delete</Button>
            {view === "clusters" && <Button variant="primary" onClick={() => setCreateOpen(true)}>Create cluster</Button>}
          </SpaceBetween>
        }
      >
        <SpaceBetween direction="horizontal" size="xs" alignItems="center">
          <ServiceIcon id="cloudhsmv2" size="md" />
          <span>AWS CloudHSM</span>
        </SpaceBetween>
      </Header>
      {clustersQ.error && view === "clusters" && <AccessDeniedAlert error={clustersQ.error} />}
      {backupsQ.error && view === "backups" && <AccessDeniedAlert error={backupsQ.error} />}
      {view === "clusters" && <Table {...cCol.tableProps} header={<Header variant="h2" counter={`(${clusters.length})`}>Clusters</Header>} loading={clustersQ.isLoading} />}
      {view === "backups" && <Table {...bCol.tableProps} header={<Header variant="h2" counter={`(${backups.length})`}>Backups</Header>} loading={backupsQ.isLoading} />}
    </SpaceBetween>
  );
}
