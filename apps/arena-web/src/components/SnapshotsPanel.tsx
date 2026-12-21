import { useCallback, useEffect, useState } from "react";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import {
  createSnapshot,
  deleteSnapshot,
  listSnapshots,
  restoreSnapshot,
  type RestoreResult,
  type SnapshotMeta,
} from "../api";

interface SnapshotsPanelProps {
  sessionId: string;
}

function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 0) return "0 B";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

function formatTimestamp(iso: string): string {
  if (!iso) return "—";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleString();
}

function summarizeResourceCounts(counts?: Record<string, number>): string {
  if (!counts) return "Empty";
  const entries = Object.entries(counts)
    .filter(([, count]) => count > 0)
    .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]));
  if (entries.length === 0) return "Empty";
  return entries.map(([table, count]) => `${table}: ${count}`).join(", ");
}

export function SnapshotsPanel({ sessionId }: SnapshotsPanelProps) {
  const [snapshots, setSnapshots] = useState<SnapshotMeta[]>([]);
  const [loading, setLoading] = useState(false);
  const [errMsg, setErrMsg] = useState<string | null>(null);

  const [createOpen, setCreateOpen] = useState(false);
  const [snapName, setSnapName] = useState("");
  const [snapDesc, setSnapDesc] = useState("");
  const [creating, setCreating] = useState(false);

  const [restoreTarget, setRestoreTarget] = useState<SnapshotMeta | null>(null);
  const [restoring, setRestoring] = useState(false);
  const [restoreResult, setRestoreResult] = useState<RestoreResult | null>(null);

  const [deleteTarget, setDeleteTarget] = useState<SnapshotMeta | null>(null);
  const [deleting, setDeleting] = useState(false);

  const [modalErr, setModalErr] = useState<string | null>(null);

  const busy = creating || restoring || deleting;
  const trimmedSnapName = snapName.trim();
  const snapNameTooLong = trimmedSnapName.length > 128;
  const snapNameBlankAfterInput = snapName.length > 0 && trimmedSnapName.length === 0;
  const snapNameInvalid = trimmedSnapName.length === 0 || snapNameTooLong;
  const snapNameError = snapNameTooLong
    ? "Snapshot name must be 128 characters or fewer."
    : snapNameBlankAfterInput
      ? "Snapshot name cannot be blank."
      : undefined;

  const openCreateModal = () => {
    setModalErr(null);
    setCreateOpen(true);
  };

  const closeCreateModal = () => {
    if (creating) return;
    setCreateOpen(false);
    setSnapName("");
    setSnapDesc("");
    setModalErr(null);
  };

  const openRestoreModal = (item: SnapshotMeta) => {
    setModalErr(null);
    setRestoreTarget(item);
  };

  const closeRestoreModal = () => {
    if (restoring) return;
    setRestoreTarget(null);
    setModalErr(null);
  };

  const openDeleteModal = (item: SnapshotMeta) => {
    setModalErr(null);
    setDeleteTarget(item);
  };

  const closeDeleteModal = () => {
    if (deleting) return;
    setDeleteTarget(null);
    setModalErr(null);
  };

  const loadSnapshots = useCallback(async () => {
    setLoading(true);
    setErrMsg(null);
    try {
      const items = await listSnapshots(sessionId);
      setSnapshots(items);
    } catch (e) {
      setErrMsg(`Failed to load snapshots: ${String(e)}`);
    } finally {
      setLoading(false);
    }
  }, [sessionId]);

  useEffect(() => {
    void loadSnapshots();
  }, [loadSnapshots]);

  const handleCreate = async () => {
    if (busy || snapNameInvalid) return;
    setCreating(true);
    setModalErr(null);
    try {
      await createSnapshot(sessionId, trimmedSnapName, snapDesc);
      setSnapName("");
      setSnapDesc("");
      setCreateOpen(false);
      await loadSnapshots();
    } catch (e) {
      setModalErr(`Failed to create snapshot: ${String(e)}`);
    } finally {
      setCreating(false);
    }
  };

  const handleConfirmRestore = async () => {
    if (!restoreTarget || busy) return;
    setRestoring(true);
    setModalErr(null);
    setRestoreResult(null);
    try {
      const res = await restoreSnapshot(sessionId, restoreTarget.id);
      setRestoreResult(res);
      setRestoreTarget(null);
      await loadSnapshots();
    } catch (e) {
      setModalErr(`Failed to restore snapshot: ${String(e)}`);
    } finally {
      setRestoring(false);
    }
  };

  const handleConfirmDelete = async () => {
    if (!deleteTarget || busy) return;
    setDeleting(true);
    setModalErr(null);
    try {
      await deleteSnapshot(sessionId, deleteTarget.id);
      setDeleteTarget(null);
      await loadSnapshots();
    } catch (e) {
      setModalErr(`Failed to delete snapshot: ${String(e)}`);
    } finally {
      setDeleting(false);
    }
  };

  return (
    <Container
      header={
        <Header
          variant="h2"
          counter={`(${snapshots.length})`}
          actions={
            <SpaceBetween direction="horizontal" size="xs">
              <Button loading={loading} onClick={() => void loadSnapshots()}>
                Refresh
              </Button>
              <Button variant="primary" disabled={busy} onClick={openCreateModal}>
                Create Snapshot
              </Button>
            </SpaceBetween>
          }
        >
          State Snapshots
        </Header>
      }
    >
      <SpaceBetween size="m">
        <Alert type="info" header="Snapshot Scope: control-plane-sqlite">
          Snapshots capture <code>control-plane-sqlite</code> state only (IAM, EC2/VPC, Lambda, ELBv2,
          ECS/EKS metadata, Organizations, Control Tower, etc.). <strong>Floci</strong> emulator
          state (S3/DynamoDB/SQS/KMS; persisted on disk for persistent sandboxes), live container rootfs/EBS/EFS/ECR disk bytes, and EKS kind cluster
          etcd are <strong>NOT</strong> captured in SQLite snapshots (they <strong>ARE</strong> preserved
          while paused via Docker pause/unpause).
        </Alert>

        {errMsg && (
          <Alert type="error" dismissible onDismiss={() => setErrMsg(null)}>
            {errMsg}
          </Alert>
        )}

        {restoreResult && (
          <SpaceBetween size="xs">
            <Alert
              type="success"
              dismissible
              onDismiss={() => setRestoreResult(null)}
              header={`Restored "${restoreResult.snapshot.name}"`}
            >
              Restored {restoreResult.restored_rows} rows across {restoreResult.restored_tables} tables.
            </Alert>
            {restoreResult.warnings && restoreResult.warnings.length > 0 && (
              <Alert type="warning" header="Restore Warnings">
                <ul style={{ margin: 0, paddingLeft: 18 }}>
                  {restoreResult.warnings.map((w, i) => (
                    <li key={i}>{w}</li>
                  ))}
                </ul>
              </Alert>
            )}
          </SpaceBetween>
        )}

        <Table
          loading={loading}
          loadingText="Loading snapshots..."
          items={snapshots}
          trackBy="id"
          empty={
            <Box textAlign="center" color="text-body-secondary">
              No snapshots saved yet. Create a snapshot to checkpoint your control-plane state.
            </Box>
          }
          columnDefinitions={[
            {
              id: "name",
              header: "Name",
              cell: (item) => (
                <SpaceBetween size="xxxs">
                  <Box fontWeight="bold">{item.name}</Box>
                  {item.description && (
                    <Box variant="small" color="text-body-secondary">
                      {item.description}
                    </Box>
                  )}
                </SpaceBetween>
              ),
            },
            {
              id: "created_at",
              header: "Created",
              cell: (item) => formatTimestamp(item.created_at),
            },
            {
              id: "size",
              header: "Size",
              cell: (item) => formatBytes(item.size_bytes),
            },
            {
              id: "resources",
              header: "Resources",
              cell: (item) => summarizeResourceCounts(item.resource_counts),
            },
            {
              id: "actions",
              header: "Actions",
              cell: (item) => (
                <SpaceBetween direction="horizontal" size="xs">
                  <Button disabled={busy} onClick={() => openRestoreModal(item)}>
                    Restore
                  </Button>
                  <Button disabled={busy} onClick={() => openDeleteModal(item)}>
                    Delete
                  </Button>
                </SpaceBetween>
              ),
            },
          ]}
        />
      </SpaceBetween>

      {createOpen && (
        <Modal
          visible
          onDismiss={closeCreateModal}
          header="Create State Snapshot"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="link" disabled={creating} onClick={closeCreateModal}>
                  Cancel
                </Button>
                <Button
                  variant="primary"
                  loading={creating}
                  disabled={snapNameInvalid || restoring || deleting}
                  onClick={() => void handleCreate()}
                >
                  Save Snapshot
                </Button>
              </SpaceBetween>
            </Box>
          }
        >
          <SpaceBetween size="m">
            {modalErr && (
              <Alert type="error" dismissible onDismiss={() => setModalErr(null)}>
                {modalErr}
              </Alert>
            )}
            <FormField
              label="Snapshot name"
              constraintText="Required (max 128 characters)"
              errorText={snapNameError}
            >
              <Input
                value={snapName}
                onChange={({ detail }) => setSnapName(detail.value)}
                placeholder="e.g. baseline-vpc-iam"
              />
            </FormField>
            <FormField label="Description (optional)">
              <Textarea
                value={snapDesc}
                onChange={({ detail }) => setSnapDesc(detail.value)}
                placeholder="Optional notes about this control-plane checkpoint"
              />
            </FormField>
          </SpaceBetween>
        </Modal>
      )}

      {restoreTarget !== null && (
        <Modal
          visible
          onDismiss={closeRestoreModal}
          header="Restore State Snapshot"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="link" disabled={restoring} onClick={closeRestoreModal}>
                  Cancel
                </Button>
                <Button
                  variant="primary"
                  loading={restoring}
                  disabled={creating || deleting}
                  onClick={() => void handleConfirmRestore()}
                >
                  Restore Snapshot
                </Button>
              </SpaceBetween>
            </Box>
          }
        >
          <SpaceBetween size="s">
            {modalErr && (
              <Alert type="error" dismissible onDismiss={() => setModalErr(null)}>
                {modalErr}
              </Alert>
            )}
            <Box>
              Restore <strong>{restoreTarget.name}</strong>? This replaces current{" "}
              <code>control-plane-sqlite</code> tables for this session.
            </Box>
            <Alert type="warning">
              Floci emulator state (S3/DynamoDB/SQS/KMS; persisted on disk for persistent sandboxes), live container rootfs/volume bytes, and
              EKS kind cluster etcd are outside snapshot scope and will not be restored.
            </Alert>
          </SpaceBetween>
        </Modal>
      )}

      {deleteTarget !== null && (
        <Modal
          visible
          onDismiss={closeDeleteModal}
          header="Delete Snapshot"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="link" disabled={deleting} onClick={closeDeleteModal}>
                  Cancel
                </Button>
                <Button
                  variant="primary"
                  loading={deleting}
                  disabled={creating || restoring}
                  onClick={() => void handleConfirmDelete()}
                >
                  Delete Snapshot
                </Button>
              </SpaceBetween>
            </Box>
          }
        >
          <SpaceBetween size="s">
            {modalErr && (
              <Alert type="error" dismissible onDismiss={() => setModalErr(null)}>
                {modalErr}
              </Alert>
            )}
            <Box>
              Permanently delete snapshot <strong>{deleteTarget.name}</strong>? This action cannot be
              undone.
            </Box>
          </SpaceBetween>
        </Modal>
      )}
    </Container>
  );
}
