import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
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
import {
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface DMSInstance {
  ReplicationInstanceIdentifier?: string;
  ReplicationInstanceArn?: string;
  ReplicationInstanceStatus?: string;
}

interface DMSEndpoint {
  EndpointIdentifier?: string;
  EndpointArn?: string;
  EngineName?: string;
  Status?: string;
}

interface DMSTask {
  ReplicationTaskIdentifier?: string;
  ReplicationTaskArn?: string;
  Status?: string;
}

export function DMSPage() {
  useLayoutContentType("table");
  const { route, activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view =
    route.view === "endpoints"
      ? "endpoints"
      : route.view === "tasks"
        ? "tasks"
        : "replication-instances";

  const instQ = useQuery({
    queryKey: ["dms", "instances", activeRegion],
    queryFn: () =>
      awsJson<{ ReplicationInstances?: DMSInstance[] }>(
        "dms",
        "AmazonDMSv20160101",
        "DescribeReplicationInstances",
        {},
        "1.1",
        activeRegion,
      ),
  });
  const epQ = useQuery({
    queryKey: ["dms", "endpoints", activeRegion],
    queryFn: () =>
      awsJson<{ Endpoints?: DMSEndpoint[] }>(
        "dms",
        "AmazonDMSv20160101",
        "DescribeEndpoints",
        {},
        "1.1",
        activeRegion,
      ),
    enabled: view === "endpoints",
  });
  const taskQ = useQuery({
    queryKey: ["dms", "tasks", activeRegion],
    queryFn: () =>
      awsJson<{ ReplicationTasks?: DMSTask[] }>(
        "dms",
        "AmazonDMSv20160101",
        "DescribeReplicationTasks",
        {},
        "1.1",
        activeRegion,
      ),
    enabled: view === "tasks",
  });

  const instances = useMemo(() => instQ.data?.ReplicationInstances ?? [], [instQ.data?.ReplicationInstances]);
  const endpoints = useMemo(() => epQ.data?.Endpoints ?? [], [epQ.data?.Endpoints]);
  const tasks = useMemo(() => taskQ.data?.ReplicationTasks ?? [], [taskQ.data?.ReplicationTasks]);

  const instCols = useMemo<AwsColumnDef<DMSInstance>[]>(
    () => [
      { id: "id", header: "Identifier", alwaysVisible: true, sortValue: (r) => r.ReplicationInstanceIdentifier || "", cell: (r) => r.ReplicationInstanceIdentifier || "—" },
      { id: "status", header: "Status", cell: (r) => <StatusIndicator type="success">{r.ReplicationInstanceStatus || "available"}</StatusIndicator> },
      { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.ReplicationInstanceArn} copyLabel="ARN" /> },
    ],
    [],
  );
  const epCols = useMemo<AwsColumnDef<DMSEndpoint>[]>(
    () => [
      { id: "id", header: "Endpoint identifier", alwaysVisible: true, sortValue: (r) => r.EndpointIdentifier || "", cell: (r) => r.EndpointIdentifier || "—" },
      { id: "engine", header: "Engine", cell: (r) => r.EngineName || "postgres" },
      { id: "status", header: "Status", cell: (r) => <StatusIndicator type="success">{r.Status || "active"}</StatusIndicator> },
      { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.EndpointArn} copyLabel="ARN" /> },
    ],
    [],
  );
  const taskCols = useMemo<AwsColumnDef<DMSTask>[]>(
    () => [
      { id: "id", header: "Task identifier", alwaysVisible: true, sortValue: (r) => r.ReplicationTaskIdentifier || "", cell: (r) => r.ReplicationTaskIdentifier || "—" },
      { id: "status", header: "Status", cell: (r) => <StatusIndicator type={r.Status === "running" ? "success" : "info"}>{r.Status || "ready"}</StatusIndicator> },
      { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.ReplicationTaskArn} copyLabel="ARN" /> },
    ],
    [],
  );

  const instCol = useAwsCollection<DMSInstance>({
    items: instances,
    columnDefinitions: instCols,
    trackBy: (r) => r.ReplicationInstanceArn || r.ReplicationInstanceIdentifier || "",
    storageKey: "dms.instances",
    selectionType: "single",
    emptyTitle: "No replication instances",
  });
  const epCol = useAwsCollection<DMSEndpoint>({
    items: endpoints,
    columnDefinitions: epCols,
    trackBy: (r) => r.EndpointArn || r.EndpointIdentifier || "",
    storageKey: "dms.endpoints",
    selectionType: "single",
    emptyTitle: "No DMS endpoints",
  });
  const taskCol = useAwsCollection<DMSTask>({
    items: tasks,
    columnDefinitions: taskCols,
    trackBy: (r) => r.ReplicationTaskArn || r.ReplicationTaskIdentifier || "",
    storageKey: "dms.tasks",
    selectionType: "single",
    emptyTitle: "No replication tasks",
  });

  const selTask = taskCol.selectedItems[0];
  const [createOpen, setCreateOpen] = useState(false);
  const [idInput, setIdInput] = useState("");
  const [busy, setBusy] = useState(false);

  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const handleCreate = async () => {
    if (!idInput.trim()) return;
    setBusy(true);
    try {
      if (view === "replication-instances") {
        await awsJson("dms", "AmazonDMSv20160101", "CreateReplicationInstance", { ReplicationInstanceIdentifier: idInput.trim() }, "1.1", activeRegion);
      } else if (view === "endpoints") {
        await awsJson("dms", "AmazonDMSv20160101", "CreateEndpoint", { EndpointIdentifier: idInput.trim(), EngineName: "postgres" }, "1.1", activeRegion);
      } else {
        await awsJson("dms", "AmazonDMSv20160101", "CreateReplicationTask", { ReplicationTaskIdentifier: idInput.trim() }, "1.1", activeRegion);
      }
      notifySuccess(`Created ${idInput.trim()}`);
      setCreateOpen(false);
      setIdInput("");
      await qc.invalidateQueries({ queryKey: ["dms"] });
    } catch (e) {
      notifyError("Create failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleStartTask = async () => {
    if (!selTask?.ReplicationTaskArn) return;
    setBusy(true);
    try {
      await awsJson("dms", "AmazonDMSv20160101", "StartReplicationTask", { ReplicationTaskArn: selTask.ReplicationTaskArn }, "1.1", activeRegion);
      notifySuccess(`Started task ${selTask.ReplicationTaskIdentifier}`);
      await qc.invalidateQueries({ queryKey: ["dms"] });
    } catch (e) {
      notifyError("Start task failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title={view === "endpoints" ? "Create endpoint" : view === "tasks" ? "Create replication task" : "Create replication instance"}
        description="Provision AWS Database Migration Service resources."
        service="dms"
        view={view}
        iconId="dms"
        submitLabel="Create"
        loading={busy}
        submitDisabled={!idInput.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreate()}
      >
        <Container header={<Header variant="h2">Resource details</Header>}>
          <FormField label="Identifier"><Input value={idInput} onChange={(e) => setIdInput(e.detail.value)} placeholder="dms-resource-1" /></FormField>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {(instQ.isError || epQ.isError || taskQ.isError) && <AccessDeniedAlert error={instQ.error || epQ.error || taskQ.error} />}
      {view === "endpoints" ? (
        <Table
          {...epCol.tableProps}
          header={
            <Header
              counter={`(${endpoints.length})`}
              info={<AwsInfoLink service="dms" view="endpoints" ariaLabel="DMS endpoints info" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button onClick={() => void epQ.refetch()} iconName="refresh" ariaLabel="Refresh" />
                  <Button variant="primary" onClick={() => setCreateOpen(true)}>Create endpoint</Button>
                </SpaceBetween>
              }
            >
              <SpaceBetween direction="horizontal" size="xs" alignItems="center">
                <ServiceIcon id="dms" size="sm" />
                <span>DMS endpoints</span>
              </SpaceBetween>
            </Header>
          }
        />
      ) : view === "tasks" ? (
        <Table
          {...taskCol.tableProps}
          header={
            <Header
              counter={`(${tasks.length})`}
              info={<AwsInfoLink service="dms" view="tasks" ariaLabel="DMS tasks info" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button onClick={() => void taskQ.refetch()} iconName="refresh" ariaLabel="Refresh" />
                  <Button disabled={!selTask?.ReplicationTaskArn} loading={busy} onClick={() => void handleStartTask()}>Start task</Button>
                  <Button variant="primary" onClick={() => setCreateOpen(true)}>Create task</Button>
                </SpaceBetween>
              }
            >
              <SpaceBetween direction="horizontal" size="xs" alignItems="center">
                <ServiceIcon id="dms" size="sm" />
                <span>DMS replication tasks</span>
              </SpaceBetween>
            </Header>
          }
        />
      ) : (
        <Table
          {...instCol.tableProps}
          header={
            <Header
              counter={`(${instances.length})`}
              info={<AwsInfoLink service="dms" view="replication-instances" ariaLabel="DMS instances info" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button onClick={() => void instQ.refetch()} iconName="refresh" ariaLabel="Refresh" />
                  <Button variant="primary" onClick={() => setCreateOpen(true)}>Create replication instance</Button>
                </SpaceBetween>
              }
            >
              <SpaceBetween direction="horizontal" size="xs" alignItems="center">
                <ServiceIcon id="dms" size="sm" />
                <span>DMS replication instances</span>
              </SpaceBetween>
            </Header>
          }
        />
      )}
    </SpaceBetween>
  );
}
