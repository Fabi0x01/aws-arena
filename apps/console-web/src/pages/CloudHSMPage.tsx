import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import CopyToClipboard from "@cloudscape-design/components/copy-to-clipboard";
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
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  AwsSubnetMultiselect,
  AwsVpcSelect,
  useAwsCollection,
  type AwsColumnDef,
  type AwsPropertyFilterDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { useVPCOverview } from "./VPCPage";

interface HsmItem {
  HsmId?: string;
  AvailabilityZone?: string;
  EniIp?: string;
  State?: string;
  SubnetId?: string;
}
interface HSMCluster {
  ClusterId?: string;
  State?: string;
  HsmType?: string;
  VpcId?: string;
  Hsms?: HsmItem[];
  SubnetMapping?: Record<string, string>;
  Certificates?: { ClusterCsr?: string };
}
interface HSMBackup {
  BackupId?: string;
  ClusterId?: string;
  BackupState?: string;
  HsmType?: string;
}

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
    queryFn: () =>
      awsJson<{ Clusters?: HSMCluster[] }>("cloudhsmv2", "BaldrApiService", "DescribeClusters", {}, "1.1", activeRegion),
    enabled: view === "clusters",
  });
  const backupsQ = useQuery({
    queryKey: ["cloudhsmv2", "backups", activeRegion],
    queryFn: () =>
      awsJson<{ Backups?: HSMBackup[] }>("cloudhsmv2", "BaldrApiService", "DescribeBackups", {}, "1.1", activeRegion),
    enabled: view === "backups",
  });

  const clusters = useMemo(() => clustersQ.data?.Clusters ?? [], [clustersQ.data?.Clusters]);
  const backups = useMemo(() => backupsQ.data?.Backups ?? [], [backupsQ.data?.Backups]);

  const cCols = useMemo<AwsColumnDef<HSMCluster>[]>(
    () => [
      { id: "id", header: "Cluster ID", alwaysVisible: true, sortValue: (r) => r.ClusterId || "", cell: (r) => <AwsCopyableValue value={r.ClusterId} copyLabel="cluster ID" /> },
      {
        id: "state",
        header: "State",
        cell: (r) => (
          <StatusIndicator type={r.State === "ACTIVE" ? "success" : "pending"}>{r.State || "UNINITIALIZED"}</StatusIndicator>
        ),
      },
      { id: "type", header: "HSM type", cell: (r) => r.HsmType || "hsm2m.medium" },
      { id: "hsms", header: "HSMs", cell: (r) => String(r.Hsms?.length ?? 0) },
      { id: "vpc", header: "VPC", cell: (r) => r.VpcId || "—" },
    ],
    [],
  );
  const cFilters = useMemo<AwsPropertyFilterDef<HSMCluster>[]>(
    () => [
      { key: "id", propertyLabel: "Cluster ID", getValue: (r) => r.ClusterId },
      { key: "state", propertyLabel: "State", getValue: (r) => r.State || "UNINITIALIZED" },
      { key: "vpc", propertyLabel: "VPC", getValue: (r) => r.VpcId },
    ],
    [],
  );
  const bCols = useMemo<AwsColumnDef<HSMBackup>[]>(
    () => [
      { id: "id", header: "Backup ID", alwaysVisible: true, sortValue: (r) => r.BackupId || "", cell: (r) => <AwsCopyableValue value={r.BackupId} copyLabel="backup ID" /> },
      { id: "cluster", header: "Cluster ID", cell: (r) => r.ClusterId || "—" },
      { id: "type", header: "HSM type", cell: (r) => r.HsmType || "—" },
      { id: "state", header: "State", cell: (r) => <StatusIndicator type="success">{r.BackupState || "READY"}</StatusIndicator> },
    ],
    [],
  );

  const cCol = useAwsCollection({
    items: clusters,
    columnDefinitions: cCols,
    filteringProperties: cFilters,
    trackBy: (r) => r.ClusterId || "",
    storageKey: "hsm.clusters",
    selectionType: "single",
    emptyTitle: "No clusters",
  });
  const bCol = useAwsCollection({
    items: backups,
    columnDefinitions: bCols,
    trackBy: (r) => r.BackupId || "",
    storageKey: "hsm.backups",
    selectionType: "single",
    emptyTitle: "No backups",
  });

  const selectedCluster = view === "clusters" ? cCol.selectedItems[0] : undefined;
  const selectedBackup = view === "backups" ? bCol.selectedItems[0] : undefined;

  const [createOpen, setCreateOpen] = useState(false);
  const [vpcId, setVpcId] = useState("");
  const [subnetIds, setSubnetIds] = useState<string[]>([]);
  const [hsmType, setHsmType] = useState("hsm2m.medium");
  const [initModal, setInitModal] = useState(false);
  const [signedCert, setSignedCert] = useState("");
  const [trustAnchor, setTrustAnchor] = useState("");
  const [deleteTarget, setDeleteTarget] = useState<{
    kind: "cluster" | "backup" | "HSM";
    id: string;
    clusterId?: string;
  } | null>(null);
  const [busy, setBusy] = useState(false);
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const createHsm = async (cluster: HSMCluster) => {
    const az = Object.keys(cluster.SubnetMapping ?? {})[0] || `${activeRegion}a`;
    setBusy(true);
    try {
      await awsJson("cloudhsmv2", "BaldrApiService", "CreateHsm", { ClusterId: cluster.ClusterId, AvailabilityZone: az }, "1.1", activeRegion);
      notifySuccess(`Created HSM in ${az}`);
      await qc.invalidateQueries({ queryKey: ["cloudhsmv2", "clusters"] });
    } catch (e) {
      notifyError("CreateHsm failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (!selectedCluster) {
      clearSplitPanel();
      return;
    }
    const hsms = selectedCluster.Hsms ?? [];
    setSplitPanel({
      header: `Cluster: ${selectedCluster.ClusterId || "Cluster"}`,
      content: (
        <SpaceBetween size="m">
          <KeyValuePairs
            columns={3}
            items={[
              {
                label: "State",
                value: (
                  <StatusIndicator type={selectedCluster.State === "ACTIVE" ? "success" : "pending"}>
                    {selectedCluster.State}
                  </StatusIndicator>
                ),
              },
              { label: "VPC", value: selectedCluster.VpcId || "—" },
              { label: "HSM type", value: selectedCluster.HsmType || "—" },
            ]}
          />
          <Table
            variant="embedded"
            items={hsms}
            header={
              <Header
                variant="h3"
                counter={`(${hsms.length})`}
                actions={
                  <SpaceBetween direction="horizontal" size="xs">
                    <Button loading={busy} onClick={() => void createHsm(selectedCluster)}>
                      Create HSM
                    </Button>
                    {selectedCluster.State === "UNINITIALIZED" && (
                      <Button variant="primary" onClick={() => setInitModal(true)}>
                        Initialize cluster
                      </Button>
                    )}
                  </SpaceBetween>
                }
              >
                HSMs
              </Header>
            }
            columnDefinitions={[
              { id: "id", header: "HSM ID", cell: (h) => <AwsCopyableValue value={h.HsmId} copyLabel="HSM ID" /> },
              { id: "state", header: "State", cell: (h) => <StatusIndicator type="success">{h.State || "ACTIVE"}</StatusIndicator> },
              { id: "az", header: "Availability Zone", cell: (h) => h.AvailabilityZone || "—" },
              { id: "ip", header: "ENI IP", cell: (h) => <AwsCopyableValue value={h.EniIp} copyLabel="ENI IP" /> },
              {
                id: "act",
                header: "Actions",
                cell: (h) =>
                  selectedCluster.ClusterId && h.HsmId ? (
                    <Button
                      onClick={() =>
                        setDeleteTarget({ kind: "HSM", id: h.HsmId!, clusterId: selectedCluster.ClusterId })
                      }
                    >
                      Delete
                    </Button>
                  ) : null,
              },
            ]}
            empty={<Box color="text-body-secondary">No HSM instances provisioned yet.</Box>}
          />
          {selectedCluster.Certificates?.ClusterCsr ? (
            <FormField
              label={
                <SpaceBetween direction="horizontal" size="xs" alignItems="center">
                  <span>Cluster CSR (PEM)</span>
                  <CopyToClipboard
                    variant="icon"
                    copyButtonAriaLabel="Copy Cluster CSR"
                    copySuccessText="Copied"
                    copyErrorText="Failed to copy"
                    textToCopy={selectedCluster.Certificates.ClusterCsr}
                  />
                </SpaceBetween>
              }
            >
              <Textarea rows={5} readOnly value={selectedCluster.Certificates.ClusterCsr} />
            </FormField>
          ) : null}
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedCluster, busy, setSplitPanel, clearSplitPanel]);

  useEffect(() => () => clearSplitPanel(), [clearSplitPanel]);

  const createCluster = async () => {
    if (subnetIds.length === 0) return;
    setBusy(true);
    try {
      await awsJson(
        "cloudhsmv2",
        "BaldrApiService",
        "CreateCluster",
        { HsmType: hsmType, SubnetIds: subnetIds },
        "1.1",
        activeRegion,
      );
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
      await awsJson(
        "cloudhsmv2",
        "BaldrApiService",
        "InitializeCluster",
        { ClusterId: selectedCluster.ClusterId, SignedCert: signedCert, TrustAnchor: trustAnchor },
        "1.1",
        activeRegion,
      );
      notifySuccess("Cluster initialized and active");
      setInitModal(false);
      await qc.invalidateQueries({ queryKey: ["cloudhsmv2"] });
    } catch (e) {
      notifyError("InitializeCluster failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const confirmDelete = async () => {
    if (!deleteTarget) return;
    setBusy(true);
    try {
      if (deleteTarget.kind === "cluster") {
        await awsJson("cloudhsmv2", "BaldrApiService", "DeleteCluster", { ClusterId: deleteTarget.id }, "1.1", activeRegion);
        cCol.setSelectedItems([]);
        clearSplitPanel();
      } else if (deleteTarget.kind === "backup") {
        await awsJson("cloudhsmv2", "BaldrApiService", "DeleteBackup", { BackupId: deleteTarget.id }, "1.1", activeRegion);
        bCol.setSelectedItems([]);
      } else if (deleteTarget.clusterId) {
        await awsJson(
          "cloudhsmv2",
          "BaldrApiService",
          "DeleteHsm",
          { ClusterId: deleteTarget.clusterId, HsmId: deleteTarget.id },
          "1.1",
          activeRegion,
        );
      }
      notifySuccess(`Deleted ${deleteTarget.kind} ${deleteTarget.id}`);
      setDeleteTarget(null);
      await qc.invalidateQueries({ queryKey: ["cloudhsmv2"] });
    } catch (e) {
      notifyError("Delete failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create cluster"
        description="Provision an AWS CloudHSM cluster inside your VPC with a generated X.509 RSA-2048 CSR."
        service="cloudhsmv2"
        view={view}
        iconId="cloudhsmv2"
        submitLabel="Create cluster"
        loading={busy}
        submitDisabled={subnetIds.length === 0}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void createCluster()}
      >
        <Container header={<Header variant="h2">Cluster configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="HSM type">
              <Select
                selectedOption={HSM_TYPES.find((t) => t.value === hsmType) ?? HSM_TYPES[0]}
                onChange={({ detail }) => setHsmType(detail.selectedOption.value || HSM_TYPES[0].value)}
                options={HSM_TYPES}
              />
            </FormField>
            <FormField label="VPC">
              <AwsVpcSelect
                vpcs={vpcs}
                value={vpcId}
                onChange={(v) => {
                  setVpcId(v);
                  setSubnetIds([]);
                }}
                loading={vpcQ.isLoading}
              />
            </FormField>
            <FormField label="Subnets">
              <AwsSubnetMultiselect
                subnets={subnets}
                values={subnetIds}
                onChange={setSubnetIds}
                vpcId={vpcId || undefined}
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
      {clustersQ.error && view === "clusters" && <AccessDeniedAlert error={clustersQ.error} />}
      {backupsQ.error && view === "backups" && <AccessDeniedAlert error={backupsQ.error} />}
      {view === "clusters" && (
        <Table
          {...cCol.tableProps}
          variant="full-page"
          loading={clustersQ.isLoading}
          header={
            <Header
              variant="h1"
              counter={`(${clusters.length})`}
              info={<AwsInfoLink service="cloudhsmv2" view="clusters" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button
                    iconName="refresh"
                    ariaLabel="Refresh clusters"
                    onClick={() => void clustersQ.refetch()}
                  />
                  <Button
                    disabled={!selectedCluster?.ClusterId}
                    onClick={() =>
                      selectedCluster?.ClusterId &&
                      setDeleteTarget({ kind: "cluster", id: selectedCluster.ClusterId })
                    }
                  >
                    Delete
                  </Button>
                  <Button variant="primary" onClick={() => setCreateOpen(true)}>
                    Create cluster
                  </Button>
                </SpaceBetween>
              }
            >
              Clusters
            </Header>
          }
        />
      )}
      {view === "backups" && (
        <Table
          {...bCol.tableProps}
          variant="full-page"
          loading={backupsQ.isLoading}
          header={
            <Header
              variant="h1"
              counter={`(${backups.length})`}
              info={<AwsInfoLink service="cloudhsmv2" view="backups" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button
                    iconName="refresh"
                    ariaLabel="Refresh backups"
                    onClick={() => void backupsQ.refetch()}
                  />
                  <Button
                    disabled={!selectedBackup?.BackupId}
                    onClick={() =>
                      selectedBackup?.BackupId && setDeleteTarget({ kind: "backup", id: selectedBackup.BackupId })
                    }
                  >
                    Delete
                  </Button>
                </SpaceBetween>
              }
            >
              Backups
            </Header>
          }
        />
      )}

      <Modal
        visible={initModal}
        onDismiss={() => setInitModal(false)}
        header="Initialize CloudHSM cluster"
        footer={
          <SpaceBetween direction="horizontal" size="xs">
            <Button onClick={() => setInitModal(false)}>Cancel</Button>
            <Button
              variant="primary"
              loading={busy}
              disabled={!signedCert.trim() || !trustAnchor.trim()}
              onClick={() => void handleInit()}
            >
              Initialize
            </Button>
          </SpaceBetween>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Signed cluster certificate (PEM)">
            <Textarea
              rows={5}
              value={signedCert}
              onChange={({ detail }) => setSignedCert(detail.value)}
              placeholder="-----BEGIN CERTIFICATE-----..."
            />
          </FormField>
          <FormField label="Trust anchor / Customer CA certificate (PEM)">
            <Textarea
              rows={5}
              value={trustAnchor}
              onChange={({ detail }) => setTrustAnchor(detail.value)}
              placeholder="-----BEGIN CERTIFICATE-----..."
            />
          </FormField>
        </SpaceBetween>
      </Modal>

      <AwsConfirmDeleteModal
        visible={deleteTarget !== null}
        title={`Delete ${deleteTarget?.kind || "resource"}`}
        resourceType={deleteTarget?.kind || "resource"}
        resourceNames={deleteTarget ? [deleteTarget.id] : []}
        loading={busy}
        onDismiss={() => setDeleteTarget(null)}
        onConfirm={() => void confirmDelete()}
      />
    </SpaceBetween>
  );
}
