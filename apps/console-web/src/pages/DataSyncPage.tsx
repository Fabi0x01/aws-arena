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

interface DSTask { TaskArn?: string; Name?: string; Status?: string; }
interface DSLocation { LocationArn?: string; LocationUri?: string; }
interface DSAgent { AgentArn?: string; Name?: string; Status?: string; }

export function DataSyncPage() {
  useLayoutContentType("table");
  const { route, activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "locations" ? "locations" : route.view === "agents" ? "agents" : "tasks";

  const tasksQ = useQuery({
    queryKey: ["datasync", "tasks", activeRegion],
    queryFn: () => awsJson<{ Tasks?: DSTask[] }>("datasync", "FmrsService", "ListTasks", {}, "1.1", activeRegion),
    enabled: view === "tasks",
  });
  const locsQ = useQuery({
    queryKey: ["datasync", "locations", activeRegion],
    queryFn: () => awsJson<{ Locations?: DSLocation[] }>("datasync", "FmrsService", "ListLocations", {}, "1.1", activeRegion),
    enabled: view === "locations" || view === "tasks",
  });
  const agentsQ = useQuery({
    queryKey: ["datasync", "agents", activeRegion],
    queryFn: () => awsJson<{ Agents?: DSAgent[] }>("datasync", "FmrsService", "ListAgents", {}, "1.1", activeRegion),
    enabled: view === "agents",
  });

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

  const [createOpen, setCreateOpen] = useState(false);
  const [f1, setF1] = useState("");
  const [f2, setF2] = useState("");
  const [busy, setBusy] = useState(false);
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const handleCreate = async () => {
    if (!f1.trim()) return;
    setBusy(true);
    try {
      if (view === "locations") {
        await awsJson("datasync", "FmrsService", "CreateLocationS3", { S3BucketArn: f1.trim(), S3Config: { BucketAccessRoleArn: f2.trim() || "arn:aws:iam::111111111111:role/DataSyncRole" } }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["datasync", "locations"] });
      } else if (view === "agents") {
        await awsJson("datasync", "FmrsService", "CreateAgent", { ActivationKey: f1.trim(), AgentName: f2.trim() || "arena-agent" }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["datasync", "agents"] });
      } else {
        await awsJson("datasync", "FmrsService", "CreateTask", { Name: f1.trim(), SourceLocationArn: locs[0]?.LocationArn || f2.trim(), DestinationLocationArn: locs[1]?.LocationArn || locs[0]?.LocationArn || f2.trim() }, "1.1", activeRegion);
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

  const handleDelete = async () => {
    try {
      if (view === "tasks" && tCol.selectedItems[0]?.TaskArn) {
        await awsJson("datasync", "FmrsService", "DeleteTask", { TaskArn: tCol.selectedItems[0].TaskArn }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["datasync", "tasks"] });
      } else if (view === "locations" && lCol.selectedItems[0]?.LocationArn) {
        await awsJson("datasync", "FmrsService", "DeleteLocation", { LocationArn: lCol.selectedItems[0].LocationArn }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["datasync", "locations"] });
      } else if (view === "agents" && aCol.selectedItems[0]?.AgentArn) {
        await awsJson("datasync", "FmrsService", "DeleteAgent", { AgentArn: aCol.selectedItems[0].AgentArn }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["datasync", "agents"] });
      }
      notifySuccess("Deleted");
    } catch (e) {
      notifyError("Delete failed", errMsg(e));
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title={`Create DataSync ${view.slice(0, -1)}`}
        description="Configure DataSync resources via Floci (FmrsService)."
        breadcrumbs={[{ text: "DataSync", href: "#datasync/tasks" }, { text: view, href: `#datasync/${view}` }, { text: "Create", href: `#datasync/${view}` }]}
        submitText="Create"
        submitting={busy}
        disableSubmit={!f1.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={handleCreate}
      >
        <Container header={<Header variant="h2">Details</Header>}>
          <SpaceBetween size="m">
            <FormField label={view === "locations" ? "S3 Bucket ARN" : view === "agents" ? "Activation key" : "Task name"}>
              <Input value={f1} onChange={({ detail }) => setF1(detail.value)} placeholder={view === "locations" ? "arn:aws:s3:::my-bucket" : view === "agents" ? "ABCDE-12345" : "nightly-sync"} />
            </FormField>
            <FormField label={view === "locations" ? "Bucket access role ARN" : view === "agents" ? "Agent name" : "Location ARN override"}>
              <Input value={f2} onChange={({ detail }) => setF2(detail.value)} />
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
        info={<AwsInfoLink service="datasync" view={view} />}
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            <Button disabled={(view === "tasks" ? tCol : view === "locations" ? lCol : aCol).selectedItems.length === 0} onClick={handleDelete}>Delete</Button>
            <Button variant="primary" onClick={() => setCreateOpen(true)}>Create</Button>
          </SpaceBetween>
        }
      >
        <SpaceBetween direction="horizontal" size="xs" alignItems="center">
          <ServiceIcon id="datasync" size="md" />
          <span>AWS DataSync</span>
        </SpaceBetween>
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
