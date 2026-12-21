import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import { awsRest } from "../awsClient";
import { AccessDeniedAlert } from "./AccessDeniedAlert";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "./aws";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface PipeSummary {
  Name?: string;
  Arn?: string;
  DesiredState?: string;
  CurrentState?: string;
  Source?: string;
  Target?: string;
}

export function EventBridgePipesPanel() {
  const { activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();

  const q = useQuery({
    queryKey: ["eventbridge-pipes", activeRegion],
    queryFn: () => awsRest<{ Pipes?: PipeSummary[] }>("pipes", "ListPipes", "GET", "/v1/pipes", { region: activeRegion, parseJson: true }),
  });

  const columns = useMemo<AwsColumnDef<PipeSummary>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, sortValue: (p) => p.Name || "", cell: (p) => p.Name || "—" },
      { id: "source", header: "Source ARN", sortValue: (p) => p.Source || "", cell: (p) => <AwsCopyableValue value={p.Source} copyLabel="Source ARN" /> },
      { id: "target", header: "Target ARN", sortValue: (p) => p.Target || "", cell: (p) => <AwsCopyableValue value={p.Target} copyLabel="Target ARN" /> },
      { id: "state", header: "State", sortValue: (p) => p.CurrentState || p.DesiredState || "RUNNING", cell: (p) => <StatusIndicator type="success">{p.CurrentState || p.DesiredState || "RUNNING"}</StatusIndicator> },
    ],
    [],
  );

  const col = useAwsCollection<PipeSummary>({
    items: q.data?.Pipes ?? [],
    columnDefinitions: columns,
    trackBy: (p) => p.Name || p.Arn || "",
    storageKey: "eventbridge.pipes",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter pipes",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (p) => p.Name },
      { key: "source", propertyLabel: "Source ARN", getValue: (p) => p.Source },
      { key: "target", propertyLabel: "Target ARN", getValue: (p) => p.Target },
      { key: "state", propertyLabel: "State", getValue: (p) => p.CurrentState || p.DesiredState || "RUNNING" },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No pipes",
    emptySubtitle: "No EventBridge Pipes found.",
    tableLabel: "EventBridge Pipes",
  });

  const [createOpen, setCreateOpen] = useState(false);
  const [deleteModal, setDeleteModal] = useState<PipeSummary[] | null>(null);
  const [name, setName] = useState("");
  const [source, setSource] = useState("");
  const [target, setTarget] = useState("");
  const [roleArn, setRoleArn] = useState("");
  const [busy, setBusy] = useState(false);

  const handleCreate = async () => {
    setBusy(true);
    try {
      await awsRest("pipes", "CreatePipe", "POST", `/v1/pipes/${encodeURIComponent(name.trim())}`, {
        body: {
          RoleArn: roleArn.trim(),
          Source: source.trim(),
          Target: target.trim(),
        },
        region: activeRegion,
        parseJson: true,
      });
      notifySuccess(`Created EventBridge Pipe ${name.trim()}`);
      setCreateOpen(false);
      setName("");
      qc.invalidateQueries({ queryKey: ["eventbridge-pipes"] });
    } catch (e) {
      notifyError("Create pipe failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <SpaceBetween size="l">
      {q.isError && <AccessDeniedAlert error={q.error} />}

      <Table<PipeSummary>
        {...col.tableProps}
        stickyHeader={false}
        header={
          <Header
            variant="h1"
            counter={col.headerCounter}
            info={<AwsInfoLink service="eventbridge" view="pipes" />}
            description="Point-to-point integrations connecting event sources to targets."
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => void q.refetch()}>Refresh</Button>
                <ButtonDropdown
                  disabled={col.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteModal([...col.selectedItems]);
                  }}
                  items={[{ id: "delete", text: col.selectedItems.length > 1 ? `Delete (${col.selectedItems.length})` : "Delete" }]}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => setCreateOpen(true)}>Create pipe</Button>
              </SpaceBetween>
            }
          >
            <SpaceBetween direction="horizontal" size="xs">
              <ServiceIcon id="eventbridge" size="sm" />
              <span>EventBridge Pipes</span>
            </SpaceBetween>
          </Header>
        }
      />

      {createOpen && (
        <Modal
          visible
          onDismiss={() => setCreateOpen(false)}
          header="Create EventBridge Pipe"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="link" onClick={() => setCreateOpen(false)}>Cancel</Button>
                <Button variant="primary" loading={busy} disabled={!name.trim() || !source.trim() || !target.trim() || !roleArn.trim()} onClick={() => void handleCreate()}>Create</Button>
              </SpaceBetween>
            </Box>
          }
        >
          <SpaceBetween size="m">
            <FormField label="Pipe name"><Input value={name} onChange={({ detail }) => setName(detail.value)} placeholder="sqs-to-lambda" /></FormField>
            <FormField label="Source ARN"><Input value={source} onChange={({ detail }) => setSource(detail.value)} placeholder="arn:aws:sqs:us-east-1:111111111111:queue" /></FormField>
            <FormField label="Target ARN"><Input value={target} onChange={({ detail }) => setTarget(detail.value)} placeholder="arn:aws:lambda:us-east-1:111111111111:function:fn" /></FormField>
            <FormField label="Execution Role ARN"><Input value={roleArn} onChange={({ detail }) => setRoleArn(detail.value)} placeholder="arn:aws:iam::111111111111:role/PipeRole" /></FormField>
          </SpaceBetween>
        </Modal>
      )}

      <AwsConfirmDeleteModal
        visible={deleteModal !== null}
        title={`Delete pipe${(deleteModal?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="pipe"
        resourceNames={(deleteModal ?? []).map((p) => p.Name || "")}
        confirmWord={(deleteModal?.length ?? 0) === 1 ? deleteModal![0].Name || "delete" : "delete"}
        loading={busy}
        onDismiss={() => setDeleteModal(null)}
        onConfirm={async () => {
          const items = deleteModal ?? [];
          if (items.length === 0) return;
          setBusy(true);
          try {
            for (const p of items) {
              if (p.Name) await awsRest("pipes", "DeletePipe", "DELETE", `/v1/pipes/${encodeURIComponent(p.Name)}`, { region: activeRegion });
            }
            notifySuccess(`Deleted ${items.length} pipe(s)`);
            col.setSelectedItems([]);
            setDeleteModal(null);
            qc.invalidateQueries({ queryKey: ["eventbridge-pipes"] });
          } catch (e) {
            notifyError("Delete pipe failed", e instanceof Error ? e.message : String(e));
          } finally {
            setBusy(false);
          }
        }}
      />
    </SpaceBetween>
  );
}
