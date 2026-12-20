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
    const trimmed = snapName.trim();
    if (!trimmed) return;
    setCreating(true);
    setErrMsg(null);
    try {
      await createSnapshot(sessionId, trimmed, snapDesc);
      setSnapName("");
      setSnapDesc("");
      setCreateOpen(false);
      await loadSnapshots();
    } catch (e) {
      setErrMsg(`Failed to create snapshot: ${String(e)}`);
    } finally {
      setCreating(false);
    }
  };

  const handleConfirmRestore = async () => {
    if (!restoreTarget) return;
    setRestoring(true);
    setErrMsg(null);
    setRestoreResult(null);
    try {
      const res = await restoreSnapshot(sessionId, restoreTarget.id);
      setRestoreResult(res);
      setRestoreTarget(null);
      await loadSnapshots();
    } catch (e) {
      setErrMsg(`Failed to restore snapshot: ${String(e)}`);
    } finally {
      setRestoring(false);
    }
  };

  const handleConfirmDelete = async () => {
    if (!deleteTarget) return;
    setDeleting(true);
    setErrMsg(null);
    try {
      await deleteSnapshot(sessionId, deleteTarget.id);
      setDeleteTarget(null);
      await loadSnapshots();
    } catch (e) {
      setErrMsg(`Failed to delete snapshot: ${String(e)}`);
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
              <Button variant="primary" onClick={() => setCreateOpen(true)}>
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
          ECS/EKS metadata, Organizations, Control Tower, etc.). <strong>aws-emulator</strong> in-memory
          state (S3/DynamoDB/SQS/KMS), live container rootfs/EBS/EFS/ECR disk bytes, and EKS kind cluster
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
                  <Button onClick={() => setRestoreTarget(item)}>Restore</Button>
                  <Button onClick={() => setDeleteTarget(item)}>Delete</Button>
                </SpaceBetween>
              ),
            },
          ]}
        />
      </SpaceBetween>

      {createOpen && (
        <Modal
          visible
          onDismiss={() => setCreateOpen(false)}
          header="Create State Snapshot"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="link" onClick={() => setCreateOpen(false)}>
                  Cancel
                </Button>
                <Button
                  variant="primary"
                  loading={creating}
                  disabled={!snapName.trim()}
                  onClick={() => void handleCreate()}
                >
                  Save Snapshot
                </Button>
              </SpaceBetween>
            </Box>
          }
        >
          <SpaceBetween size="m">
            <FormField label="Snapshot name" constraintText="Required (max 128 characters)">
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
          onDismiss={() => setRestoreTarget(null)}
          header="Restore State Snapshot"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="link" onClick={() => setRestoreTarget(null)}>
                  Cancel
                </Button>
                <Button
                  variant="primary"
                  loading={restoring}
                  onClick={() => void handleConfirmRestore()}
                >
                  Restore Snapshot
                </Button>
              </SpaceBetween>
            </Box>
          }
        >
          <SpaceBetween size="s">
            <Box>
              Restore <strong>{restoreTarget.name}</strong>? This replaces current{" "}
              <code>control-plane-sqlite</code> tables for this session.
            </Box>
            <Alert type="warning">
              aws-emulator in-memory state (S3/DynamoDB/SQS/KMS), live container rootfs/volume bytes, and
              EKS kind cluster etcd are outside snapshot scope and will not be restored.
            </Alert>
          </SpaceBetween>
        </Modal>
      )}

      {deleteTarget !== null && (
        <Modal
          visible
          onDismiss={() => setDeleteTarget(null)}
          header="Delete Snapshot"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="link" onClick={() => setDeleteTarget(null)}>
                  Cancel
                </Button>
                <Button
                  variant="primary"
                  loading={deleting}
                  onClick={() => void handleConfirmDelete()}
                >
                  Delete Snapshot
                </Button>
              </SpaceBetween>
            </Box>
          }
        >
          Permanently delete snapshot <strong>{deleteTarget.name}</strong>? This action cannot be undone.
        </Modal>
      )}
    </Container>
  );
}
