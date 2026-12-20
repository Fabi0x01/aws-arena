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
import { AccessDeniedAlert } from "./AccessDeniedAlert";
import { useResourceCollection } from "./ResourceTable";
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
  const col = useResourceCollection({
    items: q.data?.Pipes ?? [],
    filterText: (p) => `${p.Name || ""} ${p.Source || ""} ${p.Target || ""}`,
    resetKey: activeRegion,
  });

  const [createOpen, setCreateOpen] = useState(false);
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

  const handleDelete = async (pipeName: string) => {
    setBusy(true);
    try {
      await awsRest("pipes", "DeletePipe", "DELETE", `/v1/pipes/${encodeURIComponent(pipeName)}`, { region: activeRegion });
      notifySuccess(`Deleted pipe ${pipeName}`);
      qc.invalidateQueries({ queryKey: ["eventbridge-pipes"] });
    } catch (e) {
      notifyError("Delete pipe failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="Point-to-point integrations connecting event sources to targets."
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            <Button iconName="refresh" onClick={() => void q.refetch()}>Refresh</Button>
            <Button variant="primary" onClick={() => setCreateOpen(true)}>Create pipe</Button>
          </SpaceBetween>
        }
      >
        <SpaceBetween direction="horizontal" size="xs">
          <ServiceIcon id="eventbridge" size="sm" />
          <span>EventBridge Pipes</span>
        </SpaceBetween>
      </Header>

      {q.isError && <AccessDeniedAlert error={q.error} />}

      <Table
        loading={q.isLoading}
        items={col.pageItems}
        trackBy="Name"
        filter={col.filterControl("Filter pipes")}
        pagination={col.paginationControl()}
        preferences={col.preferencesControl()}
        empty={<Box textAlign="center" color="text-body-secondary">No EventBridge Pipes found.</Box>}
        columnDefinitions={[
          { id: "name", header: "Name", cell: (p) => p.Name || "—" },
          { id: "source", header: "Source ARN", cell: (p) => p.Source || "—" },
          { id: "target", header: "Target ARN", cell: (p) => p.Target || "—" },
          { id: "state", header: "State", cell: (p) => <StatusIndicator type="success">{p.CurrentState || p.DesiredState || "RUNNING"}</StatusIndicator> },
          { id: "actions", header: "Actions", cell: (p) => p.Name ? <Button disabled={busy} onClick={() => void handleDelete(p.Name!)}>Delete</Button> : null },
        ]}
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
    </SpaceBetween>
  );
}
