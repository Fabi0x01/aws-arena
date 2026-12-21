import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { AwsCopyableValue, AwsCreatePage, AwsInfoLink, AwsSubnetMultiselect, AwsVpcSelect, useAwsCollection, type AwsColumnDef } from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";
import { useVPCOverview } from "./VPCPage";

interface HsmItem { HsmId?: string; AvailabilityZone?: string; EniIp?: string; State?: string; SubnetId?: string; }
interface HSMCluster { ClusterId?: string; State?: string; HsmType?: string; VpcId?: string; Hsms?: HsmItem[]; SubnetMapping?: Record<string, string>; Certificates?: { ClusterCsr?: string }; }
interface HSMBackup { BackupId?: string; ClusterId?: string; BackupState?: string; HsmType?: string; }

const HSM_TYPES = [
  { label: "hsm2m.medium (FIPS 140-3 Level 3)", value: "hsm2m.medium" },
  { label: "hsm1.medium (FIPS 140-2 Level 3)", value: "hsm1.medium" },
];

export function CloudHSMPage() {
  useLayoutContentType("table");
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "backups" ? "backups" : "clusters";

  const vpcQ = useVPCOverview();
  const vpcs = vpcQ.data?.vpcs ?? [];
  const subnets = vpcQ.data?.subnets ?? [];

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
    { id: "state", header: "State", cell: (r) => <StatusIndicator type={r.State === "ACTIVE" ? "success" : "pending"}>{r.State || "UNINITIALIZED"}</StatusIndicator> },
    { id: "type", header: "HSM type", cell: (r) => r.HsmType || "hsm2m.medium" },
    { id: "hsms", header: "HSMs", cell: (r) => String(r.Hsms?.length ?? 0) },
    { id: "vpc", header: "VPC", cell: (r) => r.VpcId || "—" },
  ], []);
  const bCols = useMemo<AwsColumnDef<HSMBackup>[]>(() => [
    { id: "id", header: "Backup ID", alwaysVisible: true, cell: (r) => <AwsCopyableValue value={r.BackupId} copyLabel="backup ID" /> },
    { id: "cluster", header: "Cluster ID", cell: (r) => r.ClusterId || "—" },
    { id: "type", header: "HSM type", cell: (r) => r.HsmType || "—" },
    { id: "state", header: "State", cell: (r) => <StatusIndicator type="success">{r.BackupState || "READY"}</StatusIndicator> },
  ], []);

  const cCol = useAwsCollection({ items: clusters, columnDefinitions: cCols, trackBy: (r) => r.ClusterId || "", storageKey: "hsm.clusters", selectionType: "single", emptyTitle: "No CloudHSM clusters" });
  const bCol = useAwsCollection({ items: backups, columnDefinitions: bCols, trackBy: (r) => r.BackupId || "", storageKey: "hsm.backups", selectionType: "single", emptyTitle: "No CloudHSM backups" });

  const selectedCluster = view === "clusters" ? cCol.selectedItems[0] : undefined;

  const [createOpen, setCreateOpen] = useState(false);
  const [vpcId, setVpcId] = useState("");
  const [subnetIds, setSubnetIds] = useState<string[]>([]);
  const [hsmType, setHsmType] = useState("hsm2m.medium");
  const [initModal, setInitModal] = useState(false);
  const [signedCert, setSignedCert] = useState("");
  const [trustAnchor, setTrustAnchor] = useState("");
  const [busy, setBusy] = useState(false);
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const createHsm = async (cluster: HSMCluster) => {
    const az = Object.keys(cluster.SubnetMapping ?? {})[0] || `${activeRegion}a`;
    try {
      await awsJson("cloudhsmv2", "BaldrApiService", "CreateHsm", { ClusterId: cluster.ClusterId, AvailabilityZone: az }, "1.1", activeRegion);
      notifySuccess(`Created HSM in ${az}`);
      await qc.invalidateQueries({ queryKey: ["cloudhsmv2", "clusters"] });
    } catch (e) {
      notifyError("CreateHsm failed", errMsg(e));
    }
  };

  const deleteHsm = async (clusterId: string, hsmId: string) => {
    try {
      await awsJson("cloudhsmv2", "BaldrApiService", "DeleteHsm", { ClusterId: clusterId, HsmId: hsmId }, "1.1", activeRegion);
      notifySuccess(`Deleted HSM ${hsmId}`);
      await qc.invalidateQueries({ queryKey: ["cloudhsmv2", "clusters"] });
    } catch (e) {
      notifyError("DeleteHsm failed", errMsg(e));
    }
  };

  useEffect(() => {
    if (!selectedCluster) {
      clearSplitPanel();
      return;
    }
    const hsms = selectedCluster.Hsms ?? [];
    setSplitPanel(
      selectedCluster.ClusterId || "Cluster",
      <SpaceBetween size="m">
        <KeyValuePairs
          columns={3}
          items={[
            { label: "State", value: <StatusIndicator type={selectedCluster.State === "ACTIVE" ? "success" : "pending"}>{selectedCluster.State}</StatusIndicator> },
            { label: "VPC", value: selectedCluster.VpcId || "—" },
            { label: "HSM type", value: selectedCluster.HsmType || "—" },
          ]}
        />
        <SpaceBetween direction="horizontal" size="xs">
          <Button onClick={() => void createHsm(selectedCluster)}>Create HSM</Button>
          {selectedCluster.State === "UNINITIALIZED" && (
            <Button variant="primary" onClick={() => setInitModal(true)}>Initialize cluster</Button>
          )}
        </SpaceBetween>
        <Box variant="h3">HSM instances ({hsms.length})</Box>
        {hsms.length === 0 ? (
          <Box color="text-body-secondary">No HSM instances provisioned yet.</Box>
        ) : (
          <SpaceBetween size="xs">
            {hsms.map((h) => (
              <SpaceBetween key={h.HsmId} direction="horizontal" size="m" alignItems="center">
                <StatusIndicator type="success">{h.State || "ACTIVE"}</StatusIndicator>
                <span className="aws-mono">{h.HsmId}</span>
                <span>{h.AvailabilityZone}</span>
                <span className="aws-mono">{h.EniIp}</span>
                {selectedCluster.ClusterId && h.HsmId && (
                  <Button onClick={() => void deleteHsm(selectedCluster.ClusterId!, h.HsmId!)}>Delete</Button>
                )}
              </SpaceBetween>
            ))}
          </SpaceBetween>
        )}
        {selectedCluster.Certificates?.ClusterCsr && (
          <FormField label="Cluster CSR (PEM)">
            <Textarea rows={5} readOnly value={selectedCluster.Certificates.ClusterCsr} />
          </FormField>
        )}
      </SpaceBetween>,
    );
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedCluster, setSplitPanel, clearSplitPanel]);

  useEffect(() => () => clearSplitPanel(), [clearSplitPanel]);

  const createCluster = async () => {
    if (subnetIds.length === 0) return;
    setBusy(true);
    try {
      await awsJson("cloudhsmv2", "BaldrApiService", "CreateCluster", {
        HsmType: hsmType,
        SubnetIds: subnetIds,
      }, "1.1", activeRegion);
      notifySuccess("CloudHSM cluster created");
      setCreateOpen(false);
      setSubnetIds([]);
      await qc.invalidateQueries({ queryKey: ["cloudhsmv2", "clusters"] });
    } catch (e) {
      notifyError("CreateCluster failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleInit = async () => {
    if (!selectedCluster?.ClusterId) return;
    setBusy(true);
    try {
      await awsJson("cloudhsmv2", "BaldrApiService", "InitializeCluster", {
        ClusterId: selectedCluster.ClusterId,
        SignedCert: signedCert,
        TrustAnchor: trustAnchor,
      }, "1.1", activeRegion);
      notifySuccess("Cluster initialized and active");
      setInitModal(false);
      await qc.invalidateQueries({ queryKey: ["cloudhsmv2"] });
    } catch (e) {
      notifyError("InitializeCluster failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async () => {
    try {
      if (view === "clusters" && cCol.selectedItems[0]?.ClusterId) {
        await awsJson("cloudhsmv2", "BaldrApiService", "DeleteCluster", { ClusterId: cCol.selectedItems[0].ClusterId }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["cloudhsmv2"] });
        clearSplitPanel();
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
        description="Provision an HSM cluster inside your VPC with a generated X.509 RSA-2048 CSR."
        service="cloudhsmv2"
        view={view}
        iconId="cloudhsmv2"
        submitLabel="Create cluster"
        loading={busy}
        submitDisabled={subnetIds.length === 0}
        onCancel={() => setCreateOpen(false)}
        onSubmit={createCluster}
      >
        <Container header={<Header variant="h2">Cluster configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="HSM type">
              <Select selectedOption={HSM_TYPES.find((t) => t.value === hsmType) ?? HSM_TYPES[0]} onChange={({ detail }) => setHsmType(detail.selectedOption.value || HSM_TYPES[0].value)} options={HSM_TYPES} />
            </FormField>
            <FormField label="VPC">
              <AwsVpcSelect vpcs={vpcs} value={vpcId} onChange={(v) => { setVpcId(v); setSubnetIds([]); }} loading={vpcQ.isLoading} />
            </FormField>
            <FormField label="Subnets">
              <AwsSubnetMultiselect subnets={subnets} value={subnetIds} onChange={setSubnetIds} vpcId={vpcId || undefined} loading={vpcQ.isLoading} />
            </FormField>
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
            <Button iconName="refresh" onClick={() => void qc.invalidateQueries({ queryKey: ["cloudhsmv2"] })} ariaLabel="Refresh" />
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

      <Modal
        visible={initModal}
        onDismiss={() => setInitModal(false)}
        header="Initialize CloudHSM cluster"
        footer={<SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setInitModal(false)}>Cancel</Button><Button variant="primary" loading={busy} disabled={!signedCert.trim() || !trustAnchor.trim()} onClick={handleInit}>Initialize</Button></SpaceBetween>}
      >
        <SpaceBetween size="m">
          <FormField label="Signed cluster certificate (PEM)">
            <Textarea rows={5} value={signedCert} onChange={({ detail }) => setSignedCert(detail.value)} placeholder="-----BEGIN CERTIFICATE-----..." />
          </FormField>
          <FormField label="Trust anchor / Customer CA certificate (PEM)">
            <Textarea rows={5} value={trustAnchor} onChange={({ detail }) => setTrustAnchor(detail.value)} placeholder="-----BEGIN CERTIFICATE-----..." />
          </FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
