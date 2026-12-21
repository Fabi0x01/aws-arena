import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tiles from "@cloudscape-design/components/tiles";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { AwsCopyableValue, AwsCreatePage, AwsInfoLink, useAwsCollection, type AwsColumnDef } from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface DSTask { TaskArn?: string; Name?: string; Status?: string; SourceLocationArn?: string; DestinationLocationArn?: string; }
interface DSLocation { LocationArn?: string; LocationUri?: string; }
interface DSAgent { AgentArn?: string; Name?: string; Status?: string; }
interface DSExec { TaskExecutionArn?: string; Status?: string; FilesTransferred?: number; BytesTransferred?: number; ErrorDetail?: string; }

export function DataSyncPage() {
  useLayoutContentType("table");
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "locations" ? "locations" : route.view === "agents" ? "agents" : "tasks";

  const tasksQ = useQuery({ queryKey: ["datasync", "tasks", activeRegion], queryFn: () => awsJson<{ Tasks?: DSTask[] }>("datasync", "FmrsService", "ListTasks", {}, "1.1", activeRegion), enabled: view === "tasks" });
  const locsQ = useQuery({ queryKey: ["datasync", "locations", activeRegion], queryFn: () => awsJson<{ Locations?: DSLocation[] }>("datasync", "FmrsService", "ListLocations", {}, "1.1", activeRegion), enabled: view === "locations" || view === "tasks" });
  const agentsQ = useQuery({ queryKey: ["datasync", "agents", activeRegion], queryFn: () => awsJson<{ Agents?: DSAgent[] }>("datasync", "FmrsService", "ListAgents", {}, "1.1", activeRegion), enabled: view === "agents" });

  const tasks = useMemo(() => tasksQ.data?.Tasks ?? [], [tasksQ.data?.Tasks]);
  const locs = useMemo(() => locsQ.data?.Locations ?? [], [locsQ.data?.Locations]);
  const agents = useMemo(() => agentsQ.data?.Agents ?? [], [agentsQ.data?.Agents]);

  const tCols = useMemo<AwsColumnDef<DSTask>[]>(() => [
    { id: "name", header: "Name", alwaysVisible: true, cell: (r) => r.Name || "—" },
    { id: "status", header: "Status", cell: (r) => <StatusIndicator type="success">{r.Status || "AVAILABLE"}</StatusIndicator> },
    { id: "arn", header: "Task ARN", cell: (r) => <AwsCopyableValue value={r.TaskArn} copyLabel="ARN" /> },
  ], []);
  const lCols = useMemo<AwsColumnDef<DSLocation>[]>(() => [
    { id: "uri", header: "Location URI", alwaysVisible: true, cell: (r) => r.LocationUri || "—" },
    { id: "arn", header: "Location ARN", cell: (r) => <AwsCopyableValue value={r.LocationArn} copyLabel="ARN" /> },
  ], []);
  const aCols = useMemo<AwsColumnDef<DSAgent>[]>(() => [
    { id: "name", header: "Agent name", alwaysVisible: true, cell: (r) => r.Name || "—" },
    { id: "status", header: "Status", cell: (r) => <StatusIndicator type="success">{r.Status || "ONLINE"}</StatusIndicator> },
    { id: "arn", header: "Agent ARN", cell: (r) => <AwsCopyableValue value={r.AgentArn} copyLabel="ARN" /> },
  ], []);

  const tCol = useAwsCollection({ items: tasks, columnDefinitions: tCols, trackBy: (r) => r.TaskArn || "", storageKey: "ds.tasks", selectionType: "single", emptyTitle: "No DataSync tasks" });
  const lCol = useAwsCollection({ items: locs, columnDefinitions: lCols, trackBy: (r) => r.LocationArn || "", storageKey: "ds.locs", selectionType: "single", emptyTitle: "No DataSync locations" });
  const aCol = useAwsCollection({ items: agents, columnDefinitions: aCols, trackBy: (r) => r.AgentArn || "", storageKey: "ds.agents", selectionType: "single", emptyTitle: "No DataSync agents" });

  const selTask = tCol.selectedItems[0];
  const execsQ = useQuery({
    queryKey: ["datasync", "execs", activeRegion, selTask?.TaskArn],
    queryFn: async () => {
      const list = await awsJson<{ TaskExecutions?: DSExec[] }>("datasync", "FmrsService", "ListTaskExecutions", { TaskArn: selTask!.TaskArn }, "1.1", activeRegion);
      return Promise.all(
        (list.TaskExecutions ?? []).slice(0, 10).map((e) =>
          awsJson<DSExec>("datasync", "FmrsService", "DescribeTaskExecution", { TaskExecutionArn: e.TaskExecutionArn }, "1.1", activeRegion).catch(() => e),
        ),
      );
    },
    enabled: view === "tasks" && !!selTask?.TaskArn,
  });

  useEffect(() => {
    if (view === "tasks" && selTask) {
      const execs = execsQ.data ?? [];
      setSplitPanel({
        header: `Task executions: ${selTask.Name}`,
        content: (
          <Table
            variant="embedded"
            items={execs}
            columnDefinitions={[
              { id: "arn", header: "Execution", cell: (e) => <AwsCopyableValue value={e.TaskExecutionArn?.split("/").pop()} copyLabel="Execution ID" /> },
              { id: "status", header: "Status", cell: (e) => <StatusIndicator type={e.Status === "SUCCESS" ? "success" : e.Status === "ERROR" ? "error" : "info"}>{e.Status || "—"}</StatusIndicator> },
              { id: "files", header: "Files", cell: (e) => String(e.FilesTransferred ?? 0) },
              { id: "bytes", header: "Bytes", cell: (e) => String(e.BytesTransferred ?? 0) },
              { id: "err", header: "Error", cell: (e) => e.ErrorDetail || "—" },
            ]}
            empty={<Box color="text-body-secondary">Click &ldquo;Start with defaults&rdquo; to execute this task.</Box>}
          />
        ),
      });
    } else {
      clearSplitPanel();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, selTask, execsQ.data]);

  const [createOpen, setCreateOpen] = useState(false);
  const [locType, setLocType] = useState<"S3" | "EFS">("S3");
  const [f1, setF1] = useState("");
  const [f2, setF2] = useState("");
  const [srcLoc, setSrcLoc] = useState("");
  const [dstLoc, setDstLoc] = useState("");
  const [busy, setBusy] = useState(false);
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const handleCreate = async () => {
    if (!f1.trim()) return;
    setBusy(true);
    try {
      if (view === "locations") {
        if (locType === "S3") {
          await awsJson("datasync", "FmrsService", "CreateLocationS3", { S3BucketArn: f1.trim(), Subdirectory: f2.trim() || "/", S3Config: { BucketAccessRoleArn: "arn:aws:iam::111111111111:role/DataSyncRole" } }, "1.1", activeRegion);
        } else {
          await awsJson("datasync", "FmrsService", "CreateLocationEfs", { EfsFilesystemArn: f1.trim(), Subdirectory: f2.trim() || "/" }, "1.1", activeRegion);
        }
        await qc.invalidateQueries({ queryKey: ["datasync", "locations"] });
      } else if (view === "agents") {
        await awsJson("datasync", "FmrsService", "CreateAgent", { ActivationKey: f1.trim(), AgentName: f2.trim() || "arena-agent" }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["datasync", "agents"] });
      } else {
        await awsJson("datasync", "FmrsService", "CreateTask", { Name: f1.trim(), SourceLocationArn: srcLoc || locs[0]?.LocationArn, DestinationLocationArn: dstLoc || locs[1]?.LocationArn || locs[0]?.LocationArn }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["datasync", "tasks"] });
      }
      notifySuccess("Created");
      setCreateOpen(false);
      setF1("");
      setF2("");
    } catch (e) {
      notifyError("Create failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleStart = async () => {
    if (!selTask?.TaskArn) return;
    setBusy(true);
    try {
      await awsJson("datasync", "FmrsService", "StartTaskExecution", { TaskArn: selTask.TaskArn }, "1.1", activeRegion);
      notifySuccess(`Started task ${selTask.Name}`);
      await qc.invalidateQueries({ queryKey: ["datasync", "execs"] });
    } catch (e) {
      notifyError("StartTaskExecution failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async () => {
    try {
      if (view === "tasks" && tCol.selectedItems[0]?.TaskArn) await awsJson("datasync", "FmrsService", "DeleteTask", { TaskArn: tCol.selectedItems[0].TaskArn }, "1.1", activeRegion);
      else if (view === "locations" && lCol.selectedItems[0]?.LocationArn) await awsJson("datasync", "FmrsService", "DeleteLocation", { LocationArn: lCol.selectedItems[0].LocationArn }, "1.1", activeRegion);
      else if (view === "agents" && aCol.selectedItems[0]?.AgentArn) await awsJson("datasync", "FmrsService", "DeleteAgent", { AgentArn: aCol.selectedItems[0].AgentArn }, "1.1", activeRegion);
      notifySuccess("Deleted");
      await qc.invalidateQueries({ queryKey: ["datasync"] });
    } catch (e) {
      notifyError("Delete failed", errMsg(e));
    }
  };

  if (createOpen) {
    const locOptions = locs.map((l) => ({ label: l.LocationUri || l.LocationArn || "", value: l.LocationArn || "" }));
    return (
      <AwsCreatePage
        title={`Create DataSync ${view.slice(0, -1)}`}
        description="Real S3-to-S3 and EFS-backed data transfers executed by the Go DataSync engine."
        service="datasync"
        view={view}
        iconId="datasync"
        submitLabel="Create"
        loading={busy}
        submitDisabled={!f1.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreate()}
      >
        <Container header={<Header variant="h2">Details</Header>}>
          <SpaceBetween size="m">
            {view === "locations" && (
              <Tiles value={locType} onChange={({ detail }) => setLocType((detail.value as "S3" | "EFS") || "S3")} columns={2} items={[{ value: "S3", label: "Amazon S3" }, { value: "EFS", label: "Amazon EFS" }]} />
            )}
            <FormField label={view === "locations" ? (locType === "S3" ? "S3 Bucket ARN" : "EFS Filesystem ARN") : view === "agents" ? "Activation key" : "Task name"}>
              <Input value={f1} onChange={({ detail }) => setF1(detail.value)} placeholder={view === "locations" ? (locType === "S3" ? "arn:aws:s3:::my-bucket" : "arn:aws:elasticfilesystem:us-east-1:111111111111:file-system/fs-123") : view === "agents" ? "ABCDE-12345" : "nightly-sync"} />
            </FormField>
            {view === "tasks" ? (
              <>
                <FormField label="Source location">
                  <Select selectedOption={locOptions.find((o) => o.value === (srcLoc || locOptions[0]?.value)) ?? null} onChange={({ detail }) => setSrcLoc(detail.selectedOption.value || "")} options={locOptions} placeholder="Select source" />
                </FormField>
                <FormField label="Destination location">
                  <Select selectedOption={locOptions.find((o) => o.value === (dstLoc || locOptions[1]?.value || locOptions[0]?.value)) ?? null} onChange={({ detail }) => setDstLoc(detail.selectedOption.value || "")} options={locOptions} placeholder="Select destination" />
                </FormField>
              </>
            ) : (
              <FormField label={view === "locations" ? "Subdirectory" : "Agent name"}>
                <Input value={f2} onChange={({ detail }) => setF2(detail.value)} placeholder={view === "locations" ? "/prefix" : "arena-agent"} />
              </FormField>
            )}
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        info={<AwsInfoLink service="datasync" view={view} />}
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            {view === "tasks" && <Button disabled={!selTask?.TaskArn} loading={busy} onClick={() => void handleStart()}>Start with defaults</Button>}
            <Button disabled={(view === "tasks" ? tCol : view === "locations" ? lCol : aCol).selectedItems.length === 0} onClick={() => void handleDelete()}>Delete</Button>
            <Button variant="primary" onClick={() => setCreateOpen(true)}>Create</Button>
          </SpaceBetween>
        }
      >
        <SpaceBetween direction="horizontal" size="xs" alignItems="center"><ServiceIcon id="datasync" size="md" /><span>AWS DataSync</span></SpaceBetween>
      </Header>
      {tasksQ.error && view === "tasks" && <AccessDeniedAlert error={tasksQ.error} />}
      {locsQ.error && view === "locations" && <AccessDeniedAlert error={locsQ.error} />}
      {agentsQ.error && view === "agents" && <AccessDeniedAlert error={agentsQ.error} />}
      {view === "tasks" && <Table {...tCol.tableProps} header={<Header variant="h2" counter={`(${tasks.length})`}>Tasks</Header>} loading={tasksQ.isLoading} />}
      {view === "locations" && <Table {...lCol.tableProps} header={<Header variant="h2" counter={`(${locs.length})`}>Locations</Header>} loading={locsQ.isLoading} />}
      {view === "agents" && <Table {...aCol.tableProps} header={<Header variant="h2" counter={`(${agents.length})`}>Agents</Header>} loading={agentsQ.isLoading} />}
    </SpaceBetween>
  );
}
