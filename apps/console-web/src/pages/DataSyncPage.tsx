import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Tiles from "@cloudscape-design/components/tiles";
import { fetchSession } from "../api";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
  type AwsPropertyFilterDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";

interface DSTask {
  TaskArn?: string;
  Name?: string;
  Status?: string;
  SourceLocationArn?: string;
  DestinationLocationArn?: string;
}
interface DSLocation {
  LocationArn?: string;
  LocationUri?: string;
}
interface DSAgent {
  AgentArn?: string;
  Name?: string;
  Status?: string;
}
interface DSExec {
  TaskExecutionArn?: string;
  Status?: string;
  FilesTransferred?: number;
  BytesTransferred?: number;
  ErrorDetail?: string;
}

export function DataSyncPage() {
  useLayoutContentType("table");
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "locations" ? "locations" : route.view === "agents" ? "agents" : "tasks";

  const sessQ = useQuery({ queryKey: ["session"], queryFn: () => fetchSession(), retry: false });
  const accountId = sessQ.data?.account_id || "000000000000";

  const tasksQ = useQuery({
    queryKey: ["datasync", "tasks", activeRegion],
    queryFn: () => awsJson<{ Tasks?: DSTask[] }>("datasync", "FmrsService", "ListTasks", {}, "1.1", activeRegion),
    enabled: view === "tasks",
  });
  const locsQ = useQuery({
    queryKey: ["datasync", "locations", activeRegion],
    queryFn: () =>
      awsJson<{ Locations?: DSLocation[] }>("datasync", "FmrsService", "ListLocations", {}, "1.1", activeRegion),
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

  const tCols = useMemo<AwsColumnDef<DSTask>[]>(
    () => [
      { id: "name", header: "Task name", alwaysVisible: true, sortValue: (r) => r.Name || "", cell: (r) => r.Name || "—" },
      {
        id: "status",
        header: "Status",
        sortValue: (r) => r.Status || "AVAILABLE",
        cell: (r) => <StatusIndicator type="success">{r.Status || "AVAILABLE"}</StatusIndicator>,
      },
      { id: "arn", header: "Task ARN", cell: (r) => <AwsCopyableValue value={r.TaskArn} copyLabel="ARN" /> },
    ],
    [],
  );
  const tFilters = useMemo<AwsPropertyFilterDef<DSTask>[]>(
    () => [
      { key: "name", propertyLabel: "Name", getValue: (r) => r.Name },
      { key: "status", propertyLabel: "Status", getValue: (r) => r.Status || "AVAILABLE" },
    ],
    [],
  );

  const lCols = useMemo<AwsColumnDef<DSLocation>[]>(
    () => [
      {
        id: "uri",
        header: "Location URI",
        alwaysVisible: true,
        sortValue: (r) => r.LocationUri || "",
        cell: (r) => r.LocationUri || "—",
      },
      { id: "arn", header: "Location ARN", cell: (r) => <AwsCopyableValue value={r.LocationArn} copyLabel="ARN" /> },
    ],
    [],
  );
  const lFilters = useMemo<AwsPropertyFilterDef<DSLocation>[]>(
    () => [{ key: "uri", propertyLabel: "URI", getValue: (r) => r.LocationUri }],
    [],
  );

  const aCols = useMemo<AwsColumnDef<DSAgent>[]>(
    () => [
      { id: "name", header: "Agent name", alwaysVisible: true, sortValue: (r) => r.Name || "", cell: (r) => r.Name || "—" },
      {
        id: "status",
        header: "Status",
        cell: (r) => <StatusIndicator type="success">{r.Status || "ONLINE"}</StatusIndicator>,
      },
      { id: "arn", header: "Agent ARN", cell: (r) => <AwsCopyableValue value={r.AgentArn} copyLabel="ARN" /> },
    ],
    [],
  );

  const tCol = useAwsCollection({
    items: tasks,
    columnDefinitions: tCols,
    filteringProperties: tFilters,
    trackBy: (r) => r.TaskArn || "",
    storageKey: "ds.tasks",
    selectionType: "single",
    emptyTitle: "No DataSync tasks",
    emptySubtitle: "Create a task to transfer data between source and destination locations.",
  });
  const lCol = useAwsCollection({
    items: locs,
    columnDefinitions: lCols,
    filteringProperties: lFilters,
    trackBy: (r) => r.LocationArn || "",
    storageKey: "ds.locs",
    selectionType: "single",
    emptyTitle: "No DataSync locations",
    emptySubtitle: "Create an S3 or EFS location to use as a task source or destination.",
  });
  const aCol = useAwsCollection({
    items: agents,
    columnDefinitions: aCols,
    trackBy: (r) => r.AgentArn || "",
    storageKey: "ds.agents",
    selectionType: "single",
    emptyTitle: "No DataSync agents",
  });

  const selTask = tCol.selectedItems[0];
  const selLoc = lCol.selectedItems[0];
  const selAgent = aCol.selectedItems[0];

  const execsQ = useQuery({
    queryKey: ["datasync", "execs", activeRegion, selTask?.TaskArn],
    queryFn: async () => {
      const list = await awsJson<{ TaskExecutions?: DSExec[] }>(
        "datasync",
        "FmrsService",
        "ListTaskExecutions",
        { TaskArn: selTask!.TaskArn },
        "1.1",
        activeRegion,
      );
      return Promise.all(
        (list.TaskExecutions ?? []).slice(0, 10).map((e) =>
          awsJson<DSExec>(
            "datasync",
            "FmrsService",
            "DescribeTaskExecution",
            { TaskExecutionArn: e.TaskExecutionArn },
            "1.1",
            activeRegion,
          ).catch(() => e),
        ),
      );
    },
    enabled: view === "tasks" && Boolean(selTask?.TaskArn),
  });

  useEffect(() => {
    if (view === "tasks" && selTask) {
      const execs = execsQ.data ?? [];
      setSplitPanel({
        header: `Task: ${selTask.Name || selTask.TaskArn}`,
        content: (
          <Tabs
            tabs={[
              {
                id: "history",
                label: `Execution history (${execs.length})`,
                content: (
                  <Table
                    variant="embedded"
                    loading={execsQ.isLoading}
                    items={execs}
                    columnDefinitions={[
                      {
                        id: "arn",
                        header: "Execution ID",
                        cell: (e) => (
                          <AwsCopyableValue
                            value={e.TaskExecutionArn?.split("/").pop()}
                            copyLabel="Execution ID"
                          />
                        ),
                      },
                      {
                        id: "status",
                        header: "Status",
                        cell: (e) => (
                          <StatusIndicator
                            type={e.Status === "SUCCESS" ? "success" : e.Status === "ERROR" ? "error" : "info"}
                          >
                            {e.Status || "—"}
                          </StatusIndicator>
                        ),
                      },
                      { id: "files", header: "Files transferred", cell: (e) => String(e.FilesTransferred ?? 0) },
                      { id: "bytes", header: "Bytes transferred", cell: (e) => String(e.BytesTransferred ?? 0) },
                      { id: "err", header: "Error detail", cell: (e) => e.ErrorDetail || "—" },
                    ]}
                    empty={<Box color="text-body-secondary">Start the task to view execution history.</Box>}
                  />
                ),
              },
              {
                id: "details",
                label: "Details",
                content: (
                  <KeyValuePairs
                    columns={2}
                    items={[
                      { label: "Task ARN", value: <AwsCopyableValue value={selTask.TaskArn} copyLabel="Task ARN" /> },
                      { label: "Status", value: selTask.Status || "AVAILABLE" },
                      {
                        label: "Source location",
                        value: <AwsCopyableValue value={selTask.SourceLocationArn} copyLabel="Source ARN" />,
                      },
                      {
                        label: "Destination location",
                        value: <AwsCopyableValue value={selTask.DestinationLocationArn} copyLabel="Destination ARN" />,
                      },
                    ]}
                  />
                ),
              },
            ]}
          />
        ),
      });
    } else if (view === "locations" && selLoc) {
      setSplitPanel({
        header: `Location: ${selLoc.LocationUri}`,
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Location URI", value: selLoc.LocationUri || "—" },
              { label: "Location ARN", value: <AwsCopyableValue value={selLoc.LocationArn} copyLabel="Location ARN" /> },
            ]}
          />
        ),
      });
    } else {
      clearSplitPanel();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, selTask, selLoc, execsQ.data, execsQ.isLoading]);

  useEffect(() => () => clearSplitPanel(), [clearSplitPanel]);

  const [createOpen, setCreateOpen] = useState(false);
  const [locType, setLocType] = useState<"S3" | "EFS">("S3");
  const [f1, setF1] = useState("");
  const [f2, setF2] = useState("");
  const [srcLoc, setSrcLoc] = useState("");
  const [dstLoc, setDstLoc] = useState("");
  const [deleteTarget, setDeleteTarget] = useState<{ kind: "task" | "location" | "agent"; arn: string; label: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const handleCreate = async () => {
    if (!f1.trim()) return;
    setBusy(true);
    try {
      if (view === "locations") {
        if (locType === "S3") {
          await awsJson(
            "datasync",
            "FmrsService",
            "CreateLocationS3",
            {
              S3BucketArn: f1.trim(),
              Subdirectory: f2.trim() || "/",
              S3Config: { BucketAccessRoleArn: `arn:aws:iam::${accountId}:role/DataSyncRole` },
            },
            "1.1",
            activeRegion,
          );
        } else {
          await awsJson(
            "datasync",
            "FmrsService",
            "CreateLocationEfs",
            { EfsFilesystemArn: f1.trim(), Subdirectory: f2.trim() || "/" },
            "1.1",
            activeRegion,
          );
        }
        await qc.invalidateQueries({ queryKey: ["datasync", "locations"] });
      } else if (view === "agents") {
        await awsJson(
          "datasync",
          "FmrsService",
          "CreateAgent",
          { ActivationKey: f1.trim(), AgentName: f2.trim() || "datasync-agent" },
          "1.1",
          activeRegion,
        );
        await qc.invalidateQueries({ queryKey: ["datasync", "agents"] });
      } else {
        await awsJson(
          "datasync",
          "FmrsService",
          "CreateTask",
          {
            Name: f1.trim(),
            SourceLocationArn: srcLoc || locs[0]?.LocationArn,
            DestinationLocationArn: dstLoc || locs[1]?.LocationArn || locs[0]?.LocationArn,
          },
          "1.1",
          activeRegion,
        );
        await qc.invalidateQueries({ queryKey: ["datasync", "tasks"] });
      }
      notifySuccess(`Created DataSync ${view.slice(0, -1)}`);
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

  const confirmDelete = async () => {
    if (!deleteTarget) return;
    setBusy(true);
    try {
      if (deleteTarget.kind === "task") {
        await awsJson("datasync", "FmrsService", "DeleteTask", { TaskArn: deleteTarget.arn }, "1.1", activeRegion);
        tCol.setSelectedItems([]);
      } else if (deleteTarget.kind === "location") {
        await awsJson("datasync", "FmrsService", "DeleteLocation", { LocationArn: deleteTarget.arn }, "1.1", activeRegion);
        lCol.setSelectedItems([]);
      } else {
        await awsJson("datasync", "FmrsService", "DeleteAgent", { AgentArn: deleteTarget.arn }, "1.1", activeRegion);
        aCol.setSelectedItems([]);
      }
      notifySuccess(`Deleted ${deleteTarget.kind} ${deleteTarget.label}`);
      setDeleteTarget(null);
      clearSplitPanel();
      await qc.invalidateQueries({ queryKey: ["datasync"] });
    } catch (e) {
      notifyError("Delete failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  if (createOpen) {
    const locOptions = locs.map((l) => ({ label: l.LocationUri || l.LocationArn || "", value: l.LocationArn || "" }));
    return (
      <AwsCreatePage
        title={`Create DataSync ${view.slice(0, -1)}`}
        description="Configure automated data transfers between Amazon S3 and Amazon EFS locations."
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
              <Tiles
                value={locType}
                onChange={({ detail }) => setLocType((detail.value as "S3" | "EFS") || "S3")}
                columns={2}
                items={[
                  { value: "S3", label: "Amazon S3" },
                  { value: "EFS", label: "Amazon EFS" },
                ]}
              />
            )}
            <FormField
              label={
                view === "locations"
                  ? locType === "S3"
                    ? "S3 bucket ARN"
                    : "EFS file system ARN"
                  : view === "agents"
                    ? "Activation key"
                    : "Task name"
              }
            >
              <Input
                value={f1}
                onChange={({ detail }) => setF1(detail.value)}
                placeholder={
                  view === "locations"
                    ? locType === "S3"
                      ? "arn:aws:s3:::my-bucket"
                      : `arn:aws:elasticfilesystem:${activeRegion}:${accountId}:file-system/fs-01234567`
                    : view === "agents"
                      ? "ABCDE-12345-FGHIJ-67890"
                      : "nightly-sync"
                }
              />
            </FormField>
            {view === "tasks" ? (
              <>
                <FormField label="Source location">
                  <Select
                    selectedOption={locOptions.find((o) => o.value === (srcLoc || locOptions[0]?.value)) ?? null}
                    onChange={({ detail }) => setSrcLoc(detail.selectedOption.value || "")}
                    options={locOptions}
                    placeholder="Select source"
                  />
                </FormField>
                <FormField label="Destination location">
                  <Select
                    selectedOption={
                      locOptions.find((o) => o.value === (dstLoc || locOptions[1]?.value || locOptions[0]?.value)) ?? null
                    }
                    onChange={({ detail }) => setDstLoc(detail.selectedOption.value || "")}
                    options={locOptions}
                    placeholder="Select destination"
                  />
                </FormField>
              </>
            ) : (
              <FormField label={view === "locations" ? "Folder (subdirectory)" : "Agent name"}>
                <Input
                  value={f2}
                  onChange={({ detail }) => setF2(detail.value)}
                  placeholder={view === "locations" ? "/prefix" : "datasync-agent"}
                />
              </FormField>
            )}
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {tasksQ.error && view === "tasks" && <AccessDeniedAlert error={tasksQ.error} />}
      {locsQ.error && view === "locations" && <AccessDeniedAlert error={locsQ.error} />}
      {agentsQ.error && view === "agents" && <AccessDeniedAlert error={agentsQ.error} />}
      {view === "tasks" && (
        <Table
          {...tCol.tableProps}
          variant="full-page"
          loading={tasksQ.isLoading}
          header={
            <Header
              variant="h1"
              counter={`(${tasks.length})`}
              info={<AwsInfoLink service="datasync" view="tasks" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh tasks" onClick={() => void tasksQ.refetch()} />
                  <ButtonDropdown
                    disabled={!selTask?.TaskArn}
                    onItemClick={({ detail }) => {
                      if (!selTask?.TaskArn) return;
                      if (detail.id === "start") void handleStart();
                      if (detail.id === "delete") {
                        setDeleteTarget({
                          kind: "task",
                          arn: selTask.TaskArn,
                          label: selTask.Name || selTask.TaskArn,
                        });
                      }
                    }}
                    items={[
                      { id: "start", text: "Start with defaults", disabled: !selTask?.TaskArn },
                      { id: "delete", text: "Delete", disabled: !selTask?.TaskArn },
                    ]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => setCreateOpen(true)}>
                    Create task
                  </Button>
                </SpaceBetween>
              }
            >
              Tasks
            </Header>
          }
        />
      )}
      {view === "locations" && (
        <Table
          {...lCol.tableProps}
          variant="full-page"
          loading={locsQ.isLoading}
          header={
            <Header
              variant="h1"
              counter={`(${locs.length})`}
              info={<AwsInfoLink service="datasync" view="locations" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh locations" onClick={() => void locsQ.refetch()} />
                  <Button
                    disabled={!selLoc?.LocationArn}
                    onClick={() =>
                      selLoc?.LocationArn &&
                      setDeleteTarget({
                        kind: "location",
                        arn: selLoc.LocationArn,
                        label: selLoc.LocationUri || selLoc.LocationArn,
                      })
                    }
                  >
                    Delete
                  </Button>
                  <Button variant="primary" onClick={() => setCreateOpen(true)}>
                    Create location
                  </Button>
                </SpaceBetween>
              }
            >
              Locations
            </Header>
          }
        />
      )}
      {view === "agents" && (
        <Table
          {...aCol.tableProps}
          variant="full-page"
          loading={agentsQ.isLoading}
          header={
            <Header
              variant="h1"
              counter={`(${agents.length})`}
              info={<AwsInfoLink service="datasync" view="agents" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh agents" onClick={() => void agentsQ.refetch()} />
                  <Button
                    disabled={!selAgent?.AgentArn}
                    onClick={() =>
                      selAgent?.AgentArn &&
                      setDeleteTarget({
                        kind: "agent",
                        arn: selAgent.AgentArn,
                        label: selAgent.Name || selAgent.AgentArn,
                      })
                    }
                  >
                    Delete
                  </Button>
                  <Button variant="primary" onClick={() => setCreateOpen(true)}>
                    Create agent
                  </Button>
                </SpaceBetween>
              }
            >
              Agents
            </Header>
          }
        />
      )}
      <AwsConfirmDeleteModal
        visible={deleteTarget !== null}
        title={`Delete ${deleteTarget?.kind || "resource"}`}
        resourceType={deleteTarget?.kind || "resource"}
        resourceNames={deleteTarget ? [deleteTarget.label] : []}
        loading={busy}
        onDismiss={() => setDeleteTarget(null)}
        onConfirm={() => void confirmDelete()}
      />
    </SpaceBetween>
  );
}
