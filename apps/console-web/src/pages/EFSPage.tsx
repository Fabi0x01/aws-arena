import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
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
import Multiselect from "@cloudscape-design/components/multiselect";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Tiles from "@cloudscape-design/components/tiles";
import {
  fetchEFSOverview,
  type EFSFileSystem,
  type EFSMountTarget,
} from "../api";
import { awsRest } from "../awsClient";
import { ResourceLabel } from "../components/ResourceTable";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";
import { useVPCOverview } from "./VPCPage";

export function EFSPage() {
  const { activeRegion, setSplitPanel, clearSplitPanel, splitPanelOpen } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  useLayoutContentType("table");

  const q = useQuery({
    queryKey: ["efs-overview", activeRegion],
    queryFn: () => fetchEFSOverview(activeRegion),
  });
  const vpcQ = useVPCOverview();

  const fileSystems = q.data?.file_systems ?? [];
  const mountTargets = q.data?.mount_targets ?? [];
  const accessPoints = q.data?.access_points ?? [];
  const subnets = vpcQ.data?.subnets ?? [];
  const sgs = vpcQ.data?.security_groups ?? [];

  const [panelOpenNonce, setPanelOpenNonce] = useState(0);
  const splitOpenRef = useRef(splitPanelOpen);
  splitOpenRef.current = splitPanelOpen;
  const selectFsRef = useRef<((items: readonly EFSFileSystem[]) => void) | null>(null);
  const [deleteFsModal, setDeleteFsModal] = useState<EFSFileSystem[] | null>(null);

  const fsColumns = useMemo<AwsColumnDef<EFSFileSystem>[]>(
    () => [
      {
        id: "id",
        header: "File system ID",
        alwaysVisible: true,
        sortValue: (fs) => fs.FileSystemId,
        cell: (fs) => (
          <ResourceLabel type="file-system">
            <AwsCopyableValue
              value={fs.FileSystemId}
              copyLabel="File system ID"
              href={`#efs/file-systems/${encodeURIComponent(fs.FileSystemId)}`}
              onFollow={() => {
                selectFsRef.current?.([fs]);
                setPanelOpenNonce((n) => n + 1);
              }}
            />
          </ResourceLabel>
        ),
      },
      { id: "name", header: "Name", sortValue: (fs) => fs.Name || fs.Tags?.find((t) => t.Key === "Name")?.Value || "", cell: (fs) => fs.Name || fs.Tags?.find((t) => t.Key === "Name")?.Value || "—" },
      {
        id: "state",
        header: "State",
        sortValue: (fs) => fs.LifeCycleState || "available",
        cell: (fs) => <StatusIndicator type="success">{fs.LifeCycleState || "available"}</StatusIndicator>,
      },
      { id: "mts", header: "Mount targets", sortValue: (fs) => fs.NumberOfMountTargets ?? 0, cell: (fs) => fs.NumberOfMountTargets ?? 0 },
      { id: "perf", header: "Performance", sortValue: (fs) => fs.PerformanceMode || "generalPurpose", cell: (fs) => fs.PerformanceMode || "generalPurpose" },
      { id: "enc", header: "Encrypted", sortValue: (fs) => (fs.Encrypted ? "Yes" : "No"), cell: (fs) => (fs.Encrypted ? "Yes" : "No") },
    ],
    [],
  );

  const col = useAwsCollection<EFSFileSystem>({
    items: fileSystems,
    columnDefinitions: fsColumns,
    trackBy: (fs) => fs.FileSystemId,
    storageKey: "efs.file-systems",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter file systems",
    filteringProperties: [
      { key: "id", propertyLabel: "File system ID", getValue: (fs) => fs.FileSystemId },
      { key: "name", propertyLabel: "Name", getValue: (fs) => fs.Name || fs.Tags?.find((t) => t.Key === "Name")?.Value },
      { key: "state", propertyLabel: "State", getValue: (fs) => fs.LifeCycleState || "available" },
      { key: "perf", propertyLabel: "Performance", getValue: (fs) => fs.PerformanceMode || "generalPurpose" },
      { key: "encrypted", propertyLabel: "Encrypted", getValue: (fs) => (fs.Encrypted ? "Yes" : "No") },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No file systems",
    emptySubtitle: "No EFS file systems found.",
    emptyAction: (
      <Button
        variant="primary"
        onClick={() => {
          setFsName("");
          setPerfMode("generalPurpose");
          setTputMode("bursting");
          setEncrypted(true);
          setCreateFSOpen(true);
        }}
      >
        Create file system
      </Button>
    ),
    tableLabel: "EFS file systems",
  });
  selectFsRef.current = col.setSelectedItems;

  // Modals
  const [createFSOpen, setCreateFSOpen] = useState(false);
  const [fsName, setFsName] = useState("");
  const [perfMode, setPerfMode] = useState("generalPurpose");
  const [tputMode, setTputMode] = useState("bursting");
  const [encrypted, setEncrypted] = useState(true);

  const [mtOpen, setMtOpen] = useState(false);
  const [mtSubnet, setMtSubnet] = useState("");
  const [mtSGs, setMtSGs] = useState<string[]>([]);

  const [sgModalMT, setSgModalMT] = useState<EFSMountTarget | null>(null);
  const [editSGs, setEditSGs] = useState<string[]>([]);

  const [apOpen, setApOpen] = useState(false);
  const [apPath, setApPath] = useState("/app");
  const [apUid, setApUid] = useState("1000");
  const [apGid, setApGid] = useState("1000");
  const [busy, setBusy] = useState(false);

  const refresh = () => qc.invalidateQueries({ queryKey: ["efs-overview"] });
  const selectedFS: EFSFileSystem | undefined = col.selectedItems.length === 1 ? col.selectedItems[0] : undefined;
  const selectedFSId = selectedFS?.FileSystemId ?? null;

  useEffect(() => {
    if (!selectedFS) {
      clearSplitPanel();
      return;
    }
    const mts = mountTargets.filter((m) => m.FileSystemId === selectedFS.FileSystemId);
    const aps = accessPoints.filter((a) => a.FileSystemId === selectedFS.FileSystemId);
    setSplitPanel({
      header: `${selectedFS.Name || selectedFS.FileSystemId}`,
      open: splitOpenRef.current || panelOpenNonce > 0,
      content: (
        <SpaceBetween size="m">
          <KeyValuePairs
            columns={4}
            items={[
              { label: "File system ID", value: <AwsCopyableValue value={selectedFS.FileSystemId} copyLabel="File system ID" /> },
              { label: "State", value: <StatusIndicator type="success">{selectedFS.LifeCycleState || "available"}</StatusIndicator> },
              { label: "Performance", value: selectedFS.PerformanceMode || "generalPurpose" },
              { label: "Encrypted", value: selectedFS.Encrypted ? "Yes" : "No" },
            ]}
          />
          <Tabs
            tabs={[
              {
                id: "network",
                label: `Network (${mts.length})`,
                content: (
                  <Table
                    variant="embedded"
                    header={
                      <Header
                        counter={`(${mts.length})`}
                        actions={
                          <Button
                            onClick={() => {
                              setMtSubnet(subnets[0]?.id ?? "");
                              setMtSGs([]);
                              setMtOpen(true);
                            }}
                          >
                            Create mount target
                          </Button>
                        }
                      >
                        Mount targets
                      </Header>
                    }
                    items={mts}
                    columnDefinitions={[
                      { id: "id", header: "Mount target ID", cell: (m) => <ResourceLabel type="mount-target" name={m.MountTargetId} /> },
                      { id: "az", header: "AZ", cell: (m) => m.AvailabilityZoneName || "—" },
                      { id: "subnet", header: "Subnet ID", cell: (m) => m.SubnetId },
                      { id: "ip", header: "IP address", cell: (m) => m.IpAddress || "—" },
                      { id: "sgs", header: "Security groups", cell: (m) => (m.SecurityGroups ?? []).join(", ") || "—" },
                      {
                        id: "state",
                        header: "State",
                        cell: (m) => <StatusIndicator type="success">{m.LifeCycleState || "available"}</StatusIndicator>,
                      },
                      {
                        id: "actions",
                        header: "Actions",
                        cell: (m) => (
                          <SpaceBetween direction="horizontal" size="xs">
                            <Button
                              variant="inline-link"
                              onClick={() => {
                                setSgModalMT(m);
                                setEditSGs(m.SecurityGroups ?? []);
                              }}
                            >
                              Edit SGs
                            </Button>
                            <Button variant="inline-link" disabled={busy} onClick={() => handleDeleteMT(m.MountTargetId)}>
                              Delete
                            </Button>
                          </SpaceBetween>
                        ),
                      },
                    ]}
                    empty={<Box color="text-body-secondary">No mount targets attached.</Box>}
                  />
                ),
              },
              {
                id: "access-points",
                label: `Access points (${aps.length})`,
                content: (
                  <Table
                    variant="embedded"
                    header={
                      <Header
                        counter={`(${aps.length})`}
                        actions={
                          <Button
                            onClick={() => {
                              setApPath("/app");
                              setApUid("1000");
                              setApGid("1000");
                              setApOpen(true);
                            }}
                          >
                            Create access point
                          </Button>
                        }
                      >
                        Access points
                      </Header>
                    }
                    items={aps}
                    columnDefinitions={[
                      { id: "id", header: "Access point ID", cell: (a) => <ResourceLabel type="access-point" name={a.AccessPointId} /> },
                      { id: "path", header: "Root path", cell: (a) => a.RootDirectory?.Path || "/" },
                      { id: "posix", header: "POSIX user", cell: (a) => a.PosixUser ? `${a.PosixUser.Uid ?? 0}:${a.PosixUser.Gid ?? 0}` : "—" },
                      {
                        id: "actions",
                        header: "Actions",
                        cell: (a) => (
                          <Button variant="inline-link" disabled={busy} onClick={() => handleDeleteAP(a.AccessPointId)}>
                            Delete
                          </Button>
                        ),
                      },
                    ]}
                    empty={<Box color="text-body-secondary">No access points created.</Box>}
                  />
                ),
              },
            ]}
          />
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedFSId, fileSystems, mountTargets, accessPoints, subnets, panelOpenNonce, busy, activeRegion]);

  const handleCreateFS = async () => {
    setBusy(true);
    try {
      const token = `efs-${Date.now()}`;
      const body: Record<string, unknown> = {
        CreationToken: token,
        PerformanceMode: perfMode,
        ThroughputMode: tputMode,
        Encrypted: encrypted,
      };
      if (fsName.trim()) body.Tags = [{ Key: "Name", Value: fsName.trim() }];
      await awsRest("efs", "CreateFileSystem", "POST", "/2015-02-01/file-systems", {
        region: activeRegion,
        body,
        parseJson: true,
      });
      notifySuccess("Created EFS file system");
      setCreateFSOpen(false);
      await refresh();
    } catch (e) {
      notifyError("CreateFileSystem failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleCreateMT = async () => {
    if (!selectedFSId || !mtSubnet) return;
    setBusy(true);
    try {
      const body: Record<string, unknown> = {
        FileSystemId: selectedFSId,
        SubnetId: mtSubnet,
      };
      if (mtSGs.length > 0) body.SecurityGroups = mtSGs;
      await awsRest("efs", "CreateMountTarget", "POST", "/2015-02-01/mount-targets", {
        region: activeRegion,
        body,
        parseJson: true,
      });
      notifySuccess("Created mount target");
      setMtOpen(false);
      await refresh();
    } catch (e) {
      notifyError("CreateMountTarget failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleSaveMTSGs = async () => {
    if (!sgModalMT) return;
    setBusy(true);
    try {
      await awsRest(
        "efs",
        "ModifyMountTargetSecurityGroups",
        "PUT",
        `/2015-02-01/mount-targets/${encodeURIComponent(sgModalMT.MountTargetId)}/security-groups`,
        {
          region: activeRegion,
          body: { SecurityGroups: editSGs },
        },
      );
      notifySuccess("Updated mount target security groups");
      setSgModalMT(null);
      await refresh();
    } catch (e) {
      notifyError("ModifyMountTargetSecurityGroups failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleDeleteMT = async (mtId: string) => {
    setBusy(true);
    try {
      await awsRest("efs", "DeleteMountTarget", "DELETE", `/2015-02-01/mount-targets/${encodeURIComponent(mtId)}`, {
        region: activeRegion,
      });
      notifySuccess(`Deleted mount target ${mtId}`);
      await refresh();
    } catch (e) {
      notifyError("DeleteMountTarget failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleCreateAP = async () => {
    if (!selectedFSId) return;
    setBusy(true);
    try {
      await awsRest("efs", "CreateAccessPoint", "POST", "/2015-02-01/access-points", {
        region: activeRegion,
        body: {
          FileSystemId: selectedFSId,
          PosixUser: {
            Uid: Number.isNaN(Number.parseInt(apUid, 10)) ? 1000 : Number.parseInt(apUid, 10),
            Gid: Number.isNaN(Number.parseInt(apGid, 10)) ? 1000 : Number.parseInt(apGid, 10),
          },
          RootDirectory: { Path: apPath.trim() || "/" },
        },
        parseJson: true,
      });
      notifySuccess("Created access point");
      setApOpen(false);
      await refresh();
    } catch (e) {
      notifyError("CreateAccessPoint failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleDeleteAP = async (apId: string) => {
    setBusy(true);
    try {
      await awsRest("efs", "DeleteAccessPoint", "DELETE", `/2015-02-01/access-points/${encodeURIComponent(apId)}`, {
        region: activeRegion,
      });
      notifySuccess(`Deleted access point ${apId}`);
      await refresh();
    } catch (e) {
      notifyError("DeleteAccessPoint failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const selectedSubnetObj = subnets.find((s) => s.id === mtSubnet);
  const sgOptionsForMT = (selectedSubnetObj ? sgs.filter((g) => g.vpc_id === selectedSubnetObj.vpc_id) : sgs).map(
    (g) => ({ value: g.id, label: `${g.name} (${g.id})` }),
  );
  const sgOptionsForEdit = (sgModalMT?.VpcId ? sgs.filter((g) => g.vpc_id === sgModalMT.VpcId) : sgs).map((g) => ({
    value: g.id,
    label: `${g.name} (${g.id})`,
  }));

  const errors = Object.entries(q.data?.errors ?? {});

  if (createFSOpen) {
    return (
      <AwsCreatePage
        title="Create file system"
        description="Configure an Amazon EFS elastic network file system."
        service="efs"
        view="file-systems"
        iconId="efs"
        submitLabel="Create"
        loading={busy}
        onCancel={() => setCreateFSOpen(false)}
        onSubmit={() => void handleCreateFS()}
        summary={
          <Container header={<Header variant="h2">Summary</Header>}>
            <KeyValuePairs
              items={[
                { label: "Name", value: fsName.trim() || "(unnamed)" },
                { label: "Performance mode", value: perfMode === "maxIO" ? "Max I/O" : "General Purpose" },
                { label: "Throughput mode", value: tputMode === "elastic" ? "Elastic" : "Bursting" },
                { label: "Encryption at rest", value: encrypted ? "Enabled" : "Disabled" },
              ]}
            />
          </Container>
        }
      >
        <Container header={<Header variant="h2">File system settings</Header>}>
          <SpaceBetween size="m">
            <FormField label="Name - optional">
              <Input value={fsName} onChange={({ detail }) => setFsName(detail.value)} placeholder="shared-efs" />
            </FormField>
            <FormField label="Performance mode">
              <Tiles
                value={perfMode}
                onChange={({ detail }) => setPerfMode(detail.value || "generalPurpose")}
                columns={2}
                items={[
                  { value: "generalPurpose", label: "General Purpose", description: "Recommended for most workloads and low latency." },
                  { value: "maxIO", label: "Max I/O", description: "Higher aggregate operations for large-scale workloads." },
                ]}
              />
            </FormField>
            <FormField label="Throughput mode">
              <Tiles
                value={tputMode}
                onChange={({ detail }) => setTputMode(detail.value || "bursting")}
                columns={2}
                items={[
                  { value: "bursting", label: "Bursting", description: "Scales automatically with storage size." },
                  { value: "elastic", label: "Elastic", description: "Automatically scales throughput up or down." },
                ]}
              />
            </FormField>
          </SpaceBetween>
        </Container>
        <Container header={<Header variant="h2">Encryption</Header>}>
          <Checkbox checked={encrypted} onChange={({ detail }) => setEncrypted(detail.checked)}>
            Enable encryption of data at rest
          </Checkbox>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {q.data?.truncated && <Alert type="warning">Results were truncated (max 25 file systems).</Alert>}
      {errors.length > 0 && (
        <Alert type="warning" header="Some EFS API calls returned errors">
          {errors.map(([k, v]) => (
            <div key={k}>
              <strong>{k}:</strong> {v}
            </div>
          ))}
        </Alert>
      )}

      <Table<EFSFileSystem>
        {...col.tableProps}
        stickyHeader={false}
        onSelectionChange={({ detail }) => {
          col.setSelectedItems(detail.selectedItems);
          if (detail.selectedItems.length === 1) setPanelOpenNonce((n) => n + 1);
        }}
        header={
          <Header
            variant="h1"
            counter={col.headerCounter}
            info={<AwsInfoLink service="efs" view="file-systems" />}
            description="Elastic File System backed by Go VPC mount targets and access points"
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => refresh()} />
                <ButtonDropdown
                  disabled={col.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteFsModal([...col.selectedItems]);
                  }}
                  items={[{ id: "delete", text: col.selectedItems.length > 1 ? `Delete (${col.selectedItems.length})` : "Delete" }]}
                >
                  Actions
                </ButtonDropdown>
                <Button
                  variant="primary"
                  onClick={() => {
                    setFsName("");
                    setPerfMode("generalPurpose");
                    setTputMode("bursting");
                    setEncrypted(true);
                    setCreateFSOpen(true);
                  }}
                >
                  Create file system
                </Button>
              </SpaceBetween>
            }
          >
            <span style={{ display: "inline-flex", alignItems: "center", gap: 10 }}>
              <ServiceIcon id="efs" size="md" />
              File systems
            </span>
          </Header>
        }
      />

      <Modal
        visible={mtOpen}
        onDismiss={() => setMtOpen(false)}
        header="Create mount target"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setMtOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} disabled={!mtSubnet} onClick={handleCreateMT}>
                Create mount target
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="VPC subnet">
            <Select
              selectedOption={
                mtSubnet
                  ? { value: mtSubnet, label: subnets.find((s) => s.id === mtSubnet)?.cidr_block ? `${mtSubnet} (${subnets.find((s) => s.id === mtSubnet)?.availability_zone})` : mtSubnet }
                  : null
              }
              onChange={({ detail }) => {
                setMtSubnet(detail.selectedOption.value || "");
                setMtSGs([]);
              }}
              options={subnets.map((s) => ({ value: s.id, label: `${s.id} (${s.availability_zone} · ${s.cidr_block})` }))}
              placeholder="Select subnet"
            />
          </FormField>
          <FormField label="Security groups (optional — defaults to VPC default SG)">
            <Multiselect
              selectedOptions={sgOptionsForMT.filter((o) => mtSGs.includes(o.value))}
              onChange={({ detail }) => setMtSGs(detail.selectedOptions.map((o) => o.value!).filter(Boolean))}
              options={sgOptionsForMT}
              placeholder="Choose security groups"
            />
          </FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={Boolean(sgModalMT)}
        onDismiss={() => setSgModalMT(null)}
        header={`Security groups for ${sgModalMT?.MountTargetId ?? ""}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setSgModalMT(null)}>Cancel</Button>
              <Button variant="primary" loading={busy} onClick={handleSaveMTSGs}>
                Save
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <FormField label="Attached security groups">
          <Multiselect
            selectedOptions={sgOptionsForEdit.filter((o) => editSGs.includes(o.value))}
            onChange={({ detail }) => setEditSGs(detail.selectedOptions.map((o) => o.value!).filter(Boolean))}
            options={sgOptionsForEdit}
            placeholder="Choose security groups"
          />
        </FormField>
      </Modal>

      <Modal
        visible={apOpen}
        onDismiss={() => setApOpen(false)}
        header="Create access point"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setApOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} onClick={handleCreateAP}>
                Create access point
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Root directory path">
            <Input value={apPath} onChange={({ detail }) => setApPath(detail.value)} placeholder="/app" />
          </FormField>
          <FormField label="POSIX UID">
            <Input type="number" value={apUid} onChange={({ detail }) => setApUid(detail.value)} />
          </FormField>
          <FormField label="POSIX GID">
            <Input type="number" value={apGid} onChange={({ detail }) => setApGid(detail.value)} />
          </FormField>
        </SpaceBetween>
      </Modal>

      <AwsConfirmDeleteModal
        visible={deleteFsModal !== null}
        title={`Delete file system${(deleteFsModal?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="file system"
        resourceNames={(deleteFsModal ?? []).map((fs) => fs.FileSystemId)}
        confirmWord={(deleteFsModal?.length ?? 0) === 1 ? deleteFsModal![0].FileSystemId : "delete"}
        loading={busy}
        onDismiss={() => setDeleteFsModal(null)}
        onConfirm={async () => {
          const items = deleteFsModal ?? [];
          if (items.length === 0) return;
          setBusy(true);
          try {
            for (const fs of items) {
              await awsRest("efs", "DeleteFileSystem", "DELETE", `/2015-02-01/file-systems/${encodeURIComponent(fs.FileSystemId)}`, { region: activeRegion });
            }
            notifySuccess(`Deleted ${items.length} file system(s)`);
            col.setSelectedItems([]);
            setDeleteFsModal(null);
            await refresh();
          } catch (e) {
            notifyError("DeleteFileSystem failed", (e as Error).message);
          } finally {
            setBusy(false);
          }
        }}
      />
    </SpaceBetween>
  );
}
