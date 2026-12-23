import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import Tiles from "@cloudscape-design/components/tiles";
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

interface DMSInstance {
  ReplicationInstanceIdentifier?: string;
  ReplicationInstanceArn?: string;
  ReplicationInstanceClass?: string;
  EngineVersion?: string;
  ReplicationInstanceStatus?: string;
  AllocatedStorage?: number;
  PubliclyAccessible?: boolean;
}
interface DMSEndpoint {
  EndpointIdentifier?: string;
  EndpointArn?: string;
  EndpointType?: string;
  EngineName?: string;
  ServerName?: string;
  Port?: number;
  DatabaseName?: string;
  Username?: string;
  SslMode?: string;
  S3Settings?: { BucketName?: string };
  Status?: string;
}
interface DMSTask {
  ReplicationTaskIdentifier?: string;
  ReplicationTaskArn?: string;
  SourceEndpointArn?: string;
  TargetEndpointArn?: string;
  MigrationType?: string;
  Status?: string;
  ReplicationTaskStats?: { FullLoadProgressPercent?: number; TablesLoaded?: number };
}
interface DMSStat {
  SchemaName?: string;
  TableName?: string;
  FullLoadRows?: number;
  Inserts?: number;
  TableState?: string;
}

const SSL_MODES = ["none", "require", "verify-ca", "verify-full"];

export function DMSPage() {
  useLayoutContentType("table");
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "endpoints" ? "endpoints" : route.view === "tasks" ? "tasks" : "replication-instances";

  const instQ = useQuery({
    queryKey: ["dms", "instances", activeRegion],
    queryFn: () =>
      awsJson<{ ReplicationInstances?: DMSInstance[] }>("dms", "AmazonDMSv20160101", "DescribeReplicationInstances", {}, "1.1", activeRegion),
  });
  const epQ = useQuery({
    queryKey: ["dms", "endpoints", activeRegion],
    queryFn: () => awsJson<{ Endpoints?: DMSEndpoint[] }>("dms", "AmazonDMSv20160101", "DescribeEndpoints", {}, "1.1", activeRegion),
    enabled: view === "endpoints" || view === "tasks",
  });
  const taskQ = useQuery({
    queryKey: ["dms", "tasks", activeRegion],
    queryFn: () =>
      awsJson<{ ReplicationTasks?: DMSTask[] }>("dms", "AmazonDMSv20160101", "DescribeReplicationTasks", {}, "1.1", activeRegion),
    enabled: view === "tasks",
  });
  const connQ = useQuery({
    queryKey: ["dms", "conns", activeRegion],
    queryFn: () =>
      awsJson<{ Connections?: Array<{ EndpointIdentifier?: string; Status?: string; LastFailureMessage?: string }> }>(
        "dms",
        "AmazonDMSv20160101",
        "DescribeConnections",
        {},
        "1.1",
        activeRegion,
      ),
    enabled: view === "endpoints",
  });

  const instances = useMemo(() => instQ.data?.ReplicationInstances ?? [], [instQ.data?.ReplicationInstances]);
  const endpoints = useMemo(() => epQ.data?.Endpoints ?? [], [epQ.data?.Endpoints]);
  const tasks = useMemo(() => taskQ.data?.ReplicationTasks ?? [], [taskQ.data?.ReplicationTasks]);

  const instCols = useMemo<AwsColumnDef<DMSInstance>[]>(
    () => [
      { id: "id", header: "Identifier", alwaysVisible: true, sortValue: (r) => r.ReplicationInstanceIdentifier || "", cell: (r) => r.ReplicationInstanceIdentifier || "—" },
      { id: "class", header: "Instance class", cell: (r) => r.ReplicationInstanceClass || "dms.t3.micro" },
      { id: "ver", header: "Engine version", cell: (r) => r.EngineVersion || "3.5.3" },
      {
        id: "status",
        header: "Status",
        cell: (r) => <StatusIndicator type="success">{r.ReplicationInstanceStatus || "available"}</StatusIndicator>,
      },
      { id: "arn", header: "ARN", defaultVisible: false, cell: (r) => <AwsCopyableValue value={r.ReplicationInstanceArn} copyLabel="ARN" /> },
    ],
    [],
  );
  const instFilters = useMemo<AwsPropertyFilterDef<DMSInstance>[]>(
    () => [
      { key: "id", propertyLabel: "Identifier", getValue: (r) => r.ReplicationInstanceIdentifier },
      { key: "class", propertyLabel: "Instance class", getValue: (r) => r.ReplicationInstanceClass },
    ],
    [],
  );

  const epCols = useMemo<AwsColumnDef<DMSEndpoint>[]>(
    () => [
      { id: "id", header: "Endpoint identifier", alwaysVisible: true, sortValue: (r) => r.EndpointIdentifier || "", cell: (r) => r.EndpointIdentifier || "—" },
      { id: "type", header: "Type", cell: (r) => r.EndpointType || "SOURCE" },
      { id: "engine", header: "Engine", cell: (r) => r.EngineName || "postgres" },
      {
        id: "target",
        header: "Server / Bucket",
        cell: (r) =>
          r.EngineName === "s3"
            ? `s3://${r.S3Settings?.BucketName || ""}`
            : r.ServerName
              ? `${r.ServerName}:${r.Port || ""}`
              : "—",
      },
      { id: "status", header: "Status", cell: (r) => <StatusIndicator type="success">{r.Status || "active"}</StatusIndicator> },
    ],
    [],
  );
  const epFilters = useMemo<AwsPropertyFilterDef<DMSEndpoint>[]>(
    () => [
      { key: "id", propertyLabel: "Identifier", getValue: (r) => r.EndpointIdentifier },
      { key: "type", propertyLabel: "Type", getValue: (r) => r.EndpointType },
      { key: "engine", propertyLabel: "Engine", getValue: (r) => r.EngineName },
    ],
    [],
  );

  const taskCols = useMemo<AwsColumnDef<DMSTask>[]>(
    () => [
      {
        id: "id",
        header: "Task identifier",
        alwaysVisible: true,
        sortValue: (r) => r.ReplicationTaskIdentifier || "",
        cell: (r) => <Link onFollow={() => taskCol.setSelectedItems([r])}>{r.ReplicationTaskIdentifier || "—"}</Link>,
      },
      { id: "type", header: "Migration type", cell: (r) => r.MigrationType || "full-load" },
      { id: "progress", header: "Progress", cell: (r) => `${r.ReplicationTaskStats?.FullLoadProgressPercent ?? 0}%` },
      {
        id: "status",
        header: "Status",
        cell: (r) => (
          <StatusIndicator type={r.Status === "running" ? "in-progress" : r.Status === "stopped" ? "success" : "info"}>
            {r.Status || "ready"}
          </StatusIndicator>
        ),
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [],
  );

  const instCol = useAwsCollection({
    items: instances,
    columnDefinitions: instCols,
    filteringProperties: instFilters,
    trackBy: (r) => r.ReplicationInstanceArn || "",
    storageKey: "dms.instances",
    selectionType: "single",
    emptyTitle: "No replication instances",
  });
  const epCol = useAwsCollection({
    items: endpoints,
    columnDefinitions: epCols,
    filteringProperties: epFilters,
    trackBy: (r) => r.EndpointArn || "",
    storageKey: "dms.endpoints",
    selectionType: "single",
    emptyTitle: "No endpoints",
  });
  const taskCol = useAwsCollection({
    items: tasks,
    columnDefinitions: taskCols,
    trackBy: (r) => r.ReplicationTaskArn || "",
    storageKey: "dms.tasks",
    selectionType: "single",
    emptyTitle: "No replication tasks",
  });

  const selInst = instCol.selectedItems[0];
  const selEp = epCol.selectedItems[0];
  const selTask = taskCol.selectedItems[0];

  const statsQ = useQuery({
    queryKey: ["dms", "stats", activeRegion, selTask?.ReplicationTaskArn],
    queryFn: () =>
      awsJson<{ TableStatistics?: DMSStat[] }>(
        "dms",
        "AmazonDMSv20160101",
        "DescribeTableStatistics",
        { ReplicationTaskArn: selTask!.ReplicationTaskArn },
        "1.1",
        activeRegion,
      ),
    enabled: view === "tasks" && Boolean(selTask?.ReplicationTaskArn),
  });

  useEffect(() => {
    if (view === "replication-instances" && selInst) {
      setSplitPanel({
        header: `Replication instance: ${selInst.ReplicationInstanceIdentifier}`,
        content: (
          <KeyValuePairs
            columns={3}
            items={[
              { label: "Status", value: selInst.ReplicationInstanceStatus || "available" },
              { label: "Instance class", value: selInst.ReplicationInstanceClass || "dms.t3.micro" },
              { label: "Engine version", value: selInst.EngineVersion || "3.5.3" },
              { label: "Allocated storage", value: `${selInst.AllocatedStorage ?? 50} GiB` },
              { label: "Publicly accessible", value: selInst.PubliclyAccessible ? "Yes" : "No" },
              { label: "ARN", value: <AwsCopyableValue value={selInst.ReplicationInstanceArn} copyLabel="ARN" /> },
            ]}
          />
        ),
      });
    } else if (view === "endpoints" && selEp) {
      const conn = (connQ.data?.Connections ?? []).find((c) => c.EndpointIdentifier === selEp.EndpointIdentifier);
      setSplitPanel({
        header: `Endpoint: ${selEp.EndpointIdentifier}`,
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Type", value: selEp.EndpointType || "SOURCE" },
              { label: "Engine", value: selEp.EngineName || "—" },
              { label: "SSL mode", value: selEp.SslMode || "none" },
              {
                label: "Connection status",
                value: conn ? (
                  <StatusIndicator type={conn.Status === "successful" ? "success" : "error"}>{conn.Status}</StatusIndicator>
                ) : (
                  "Not tested"
                ),
              },
              { label: "Failure message", value: conn?.LastFailureMessage || "None" },
              { label: "ARN", value: <AwsCopyableValue value={selEp.EndpointArn} copyLabel="ARN" /> },
            ]}
          />
        ),
      });
    } else if (view === "tasks" && selTask) {
      const stats = statsQ.data?.TableStatistics ?? [];
      setSplitPanel({
        header: `Task: ${selTask.ReplicationTaskIdentifier}`,
        content: (
          <SpaceBetween size="m">
            <KeyValuePairs
              columns={3}
              items={[
                { label: "Status", value: selTask.Status || "ready" },
                { label: "Migration type", value: selTask.MigrationType || "full-load" },
                { label: "Progress", value: `${selTask.ReplicationTaskStats?.FullLoadProgressPercent ?? 0}%` },
              ]}
            />
            <Table
              variant="embedded"
              header={<Header variant="h3" counter={`(${stats.length})`}>Table statistics</Header>}
              items={stats}
              columnDefinitions={[
                { id: "schema", header: "Schema / Bucket", cell: (s) => s.SchemaName || "—" },
                { id: "table", header: "Table", cell: (s) => s.TableName || "—" },
                { id: "rows", header: "Full load rows", cell: (s) => String(s.FullLoadRows ?? 0) },
                { id: "state", header: "State", cell: (s) => s.TableState || "—" },
              ]}
              empty={<Box color="text-body-secondary">Start the task to populate table statistics.</Box>}
            />
          </SpaceBetween>
        ),
      });
    } else {
      clearSplitPanel();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, selInst, selEp, selTask, connQ.data, statsQ.data]);

  useEffect(() => () => clearSplitPanel(), [clearSplitPanel]);

  const [createOpen, setCreateOpen] = useState(false);
  const [idInput, setIdInput] = useState("");
  const [instClass, setInstClass] = useState("dms.t3.micro");
  const [epType, setEpType] = useState<"SOURCE" | "TARGET">("SOURCE");
  const [epEngine, setEpEngine] = useState("postgres");
  const [epServer, setEpServer] = useState("");
  const [epPort, setEpPort] = useState("5432");
  const [epDb, setEpDb] = useState("");
  const [epUser, setEpUser] = useState("");
  const [epPass, setEpPass] = useState("");
  const [epSsl, setEpSsl] = useState("none");
  const [epBucket, setEpBucket] = useState("");
  const [taskRep, setTaskRep] = useState("");
  const [taskSrc, setTaskSrc] = useState("");
  const [taskDst, setTaskDst] = useState("");
  const [taskMigType, setTaskMigType] = useState("full-load");
  const [taskMappings, setTaskMappings] = useState(
    '{"rules":[{"rule-type":"selection","rule-id":"1","rule-name":"all","object-locator":{"schema-name":"%","table-name":"%"},"rule-action":"include"}]}',
  );
  const [deleteTarget, setDeleteTarget] = useState<{
    kind: "replication instance" | "endpoint" | "replication task";
    arn: string;
    label: string;
  } | null>(null);
  const [busy, setBusy] = useState(false);
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const handleCreate = async () => {
    if (!idInput.trim()) return;
    setBusy(true);
    try {
      if (view === "replication-instances") {
        await awsJson(
          "dms",
          "AmazonDMSv20160101",
          "CreateReplicationInstance",
          { ReplicationInstanceIdentifier: idInput.trim(), ReplicationInstanceClass: instClass },
          "1.1",
          activeRegion,
        );
      } else if (view === "endpoints") {
        await awsJson(
          "dms",
          "AmazonDMSv20160101",
          "CreateEndpoint",
          {
            EndpointIdentifier: idInput.trim(),
            EndpointType: epType,
            EngineName: epEngine,
            ...(epEngine === "s3"
              ? { S3Settings: { BucketName: epBucket.trim() } }
              : {
                  ServerName: epServer.trim(),
                  Port: Number(epPort) || 5432,
                  DatabaseName: epDb.trim(),
                  ...(epUser.trim() ? { Username: epUser.trim() } : {}),
                  ...(epPass ? { Password: epPass } : {}),
                  SslMode: epSsl,
                }),
          },
          "1.1",
          activeRegion,
        );
      } else {
        await awsJson(
          "dms",
          "AmazonDMSv20160101",
          "CreateReplicationTask",
          {
            ReplicationTaskIdentifier: idInput.trim(),
            ReplicationInstanceArn: taskRep || instances[0]?.ReplicationInstanceArn,
            SourceEndpointArn: taskSrc || endpoints.find((e) => e.EndpointType === "SOURCE")?.EndpointArn || endpoints[0]?.EndpointArn,
            TargetEndpointArn: taskDst || endpoints.find((e) => e.EndpointType === "TARGET")?.EndpointArn || endpoints[0]?.EndpointArn,
            MigrationType: taskMigType,
            TableMappings: taskMappings,
          },
          "1.1",
          activeRegion,
        );
      }
      notifySuccess(`Created ${idInput.trim()}`);
      setCreateOpen(false);
      setIdInput("");
      setEpPass("");
      await qc.invalidateQueries({ queryKey: ["dms"] });
    } catch (e) {
      notifyError("Create failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleTestConnection = async () => {
    if (!selEp?.EndpointArn) return;
    const repArn = instances[0]?.ReplicationInstanceArn || "";
    setBusy(true);
    try {
      const res = await awsJson<{ Connection?: { Status?: string; LastFailureMessage?: string } }>(
        "dms",
        "AmazonDMSv20160101",
        "TestConnection",
        { ReplicationInstanceArn: repArn, EndpointArn: selEp.EndpointArn },
        "1.1",
        activeRegion,
      );
      if (res.Connection?.Status === "successful") notifySuccess(`Connection successful for ${selEp.EndpointIdentifier}`);
      else notifyError("Connection failed", res.Connection?.LastFailureMessage || "Endpoint unreachable");
      await qc.invalidateQueries({ queryKey: ["dms", "conns"] });
    } catch (e) {
      notifyError("TestConnection failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleTaskAction = async (op: "StartReplicationTask" | "StopReplicationTask") => {
    if (!selTask?.ReplicationTaskArn) return;
    setBusy(true);
    try {
      await awsJson("dms", "AmazonDMSv20160101", op, { ReplicationTaskArn: selTask.ReplicationTaskArn }, "1.1", activeRegion);
      notifySuccess(`${op} completed for ${selTask.ReplicationTaskIdentifier}`);
      await qc.invalidateQueries({ queryKey: ["dms"] });
    } catch (e) {
      notifyError(`${op} failed`, errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const confirmDelete = async () => {
    if (!deleteTarget) return;
    setBusy(true);
    try {
      if (deleteTarget.kind === "replication instance") {
        await awsJson(
          "dms",
          "AmazonDMSv20160101",
          "DeleteReplicationInstance",
          { ReplicationInstanceArn: deleteTarget.arn },
          "1.1",
          activeRegion,
        );
        instCol.setSelectedItems([]);
      } else if (deleteTarget.kind === "endpoint") {
        await awsJson(
          "dms",
          "AmazonDMSv20160101",
          "DeleteEndpoint",
          { EndpointArn: deleteTarget.arn },
          "1.1",
          activeRegion,
        );
        epCol.setSelectedItems([]);
      } else {
        await awsJson(
          "dms",
          "AmazonDMSv20160101",
          "DeleteReplicationTask",
          { ReplicationTaskArn: deleteTarget.arn },
          "1.1",
          activeRegion,
        );
        taskCol.setSelectedItems([]);
      }
      notifySuccess(`Deleted ${deleteTarget.kind} ${deleteTarget.label}`);
      setDeleteTarget(null);
      clearSplitPanel();
      await qc.invalidateQueries({ queryKey: ["dms"] });
    } catch (e) {
      notifyError(`Delete ${deleteTarget.kind} failed`, errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title={view === "endpoints" ? "Create endpoint" : view === "tasks" ? "Create replication task" : "Create replication instance"}
        service="dms"
        view={view}
        iconId="dms"
        submitLabel="Create"
        loading={busy}
        submitDisabled={!idInput.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreate()}
      >
        <Container header={<Header variant="h2">Configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="Identifier">
              <Input value={idInput} onChange={(e) => setIdInput(e.detail.value)} placeholder="dms-resource-1" />
            </FormField>
            {view === "replication-instances" && (
              <FormField label="Instance class">
                <Select
                  selectedOption={{ label: instClass, value: instClass }}
                  onChange={({ detail }) => setInstClass(detail.selectedOption.value || "dms.t3.micro")}
                  options={[
                    { label: "dms.t3.micro", value: "dms.t3.micro" },
                    { label: "dms.t3.medium", value: "dms.t3.medium" },
                    { label: "dms.r5.large", value: "dms.r5.large" },
                  ]}
                />
              </FormField>
            )}
            {view === "endpoints" && (
              <>
                <Tiles
                  value={epType}
                  onChange={({ detail }) => setEpType((detail.value as "SOURCE" | "TARGET") || "SOURCE")}
                  columns={2}
                  items={[
                    { value: "SOURCE", label: "Source endpoint" },
                    { value: "TARGET", label: "Target endpoint" },
                  ]}
                />
                <FormField label="Source engine">
                  <Select
                    selectedOption={{ label: epEngine, value: epEngine }}
                    onChange={({ detail }) => setEpEngine(detail.selectedOption.value || "postgres")}
                    options={["postgres", "mysql", "mariadb", "mongodb", "redshift", "s3"].map((e) => ({ label: e, value: e }))}
                  />
                </FormField>
                {epEngine === "s3" ? (
                  <FormField label="S3 bucket name">
                    <Input value={epBucket} onChange={({ detail }) => setEpBucket(detail.value)} placeholder="my-data-bucket" />
                  </FormField>
                ) : (
                  <>
                    <ColumnLayout columns={3}>
                      <FormField label="Server name">
                        <Input value={epServer} onChange={({ detail }) => setEpServer(detail.value)} placeholder="db.internal" />
                      </FormField>
                      <FormField label="Port">
                        <Input type="number" value={epPort} onChange={({ detail }) => setEpPort(detail.value)} />
                      </FormField>
                      <FormField label="Database name">
                        <Input value={epDb} onChange={({ detail }) => setEpDb(detail.value)} />
                      </FormField>
                    </ColumnLayout>
                    <ColumnLayout columns={3}>
                      <FormField label="Username">
                        <Input value={epUser} onChange={({ detail }) => setEpUser(detail.value)} placeholder="dms_user" />
                      </FormField>
                      <FormField label="Password">
                        <Input type="password" value={epPass} onChange={({ detail }) => setEpPass(detail.value)} />
                      </FormField>
                      <FormField label="SSL mode">
                        <Select
                          selectedOption={{ label: epSsl, value: epSsl }}
                          onChange={({ detail }) => setEpSsl(detail.selectedOption.value || "none")}
                          options={SSL_MODES.map((m) => ({ label: m, value: m }))}
                        />
                      </FormField>
                    </ColumnLayout>
                  </>
                )}
              </>
            )}
            {view === "tasks" && (
              <>
                <FormField label="Replication instance">
                  <Select
                    selectedOption={
                      instances
                        .map((i) => ({ label: i.ReplicationInstanceIdentifier || "", value: i.ReplicationInstanceArn || "" }))
                        .find((o) => o.value === (taskRep || instances[0]?.ReplicationInstanceArn)) ?? null
                    }
                    onChange={({ detail }) => setTaskRep(detail.selectedOption.value || "")}
                    options={instances.map((i) => ({
                      label: i.ReplicationInstanceIdentifier || "",
                      value: i.ReplicationInstanceArn || "",
                    }))}
                  />
                </FormField>
                <ColumnLayout columns={2}>
                  <FormField label="Source endpoint">
                    <Select
                      selectedOption={
                        endpoints
                          .map((e) => ({ label: `${e.EndpointIdentifier} (${e.EngineName})`, value: e.EndpointArn || "" }))
                          .find((o) => o.value === (taskSrc || endpoints[0]?.EndpointArn)) ?? null
                      }
                      onChange={({ detail }) => setTaskSrc(detail.selectedOption.value || "")}
                      options={endpoints.map((e) => ({
                        label: `${e.EndpointIdentifier} (${e.EngineName})`,
                        value: e.EndpointArn || "",
                      }))}
                    />
                  </FormField>
                  <FormField label="Target endpoint">
                    <Select
                      selectedOption={
                        endpoints
                          .map((e) => ({ label: `${e.EndpointIdentifier} (${e.EngineName})`, value: e.EndpointArn || "" }))
                          .find((o) => o.value === (taskDst || endpoints[0]?.EndpointArn)) ?? null
                      }
                      onChange={({ detail }) => setTaskDst(detail.selectedOption.value || "")}
                      options={endpoints.map((e) => ({
                        label: `${e.EndpointIdentifier} (${e.EngineName})`,
                        value: e.EndpointArn || "",
                      }))}
                    />
                  </FormField>
                </ColumnLayout>
                <FormField label="Migration type">
                  <Select
                    selectedOption={{ label: taskMigType, value: taskMigType }}
                    onChange={({ detail }) => setTaskMigType(detail.selectedOption.value || "full-load")}
                    options={["full-load", "cdc", "full-load-and-cdc"].map((t) => ({ label: t, value: t }))}
                  />
                </FormField>
                <FormField label="Table mappings (JSON)">
                  <Textarea rows={3} value={taskMappings} onChange={({ detail }) => setTaskMappings(detail.value)} />
                </FormField>
              </>
            )}
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {(instQ.isError || epQ.isError || taskQ.isError) && (
        <AccessDeniedAlert error={instQ.error || epQ.error || taskQ.error} />
      )}
      {view === "endpoints" ? (
        <Table
          {...epCol.tableProps}
          variant="full-page"
          loading={epQ.isLoading}
          header={
            <Header
              variant="h1"
              counter={`(${endpoints.length})`}
              info={<AwsInfoLink service="dms" view="endpoints" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button onClick={() => void epQ.refetch()} iconName="refresh" ariaLabel="Refresh endpoints" />
                  <ButtonDropdown
                    disabled={!selEp?.EndpointArn}
                    onItemClick={({ detail }) => {
                      if (!selEp?.EndpointArn) return;
                      if (detail.id === "test") void handleTestConnection();
                      if (detail.id === "delete") {
                        setDeleteTarget({
                          kind: "endpoint",
                          arn: selEp.EndpointArn,
                          label: selEp.EndpointIdentifier || selEp.EndpointArn,
                        });
                      }
                    }}
                    items={[
                      { id: "test", text: "Test connection", disabled: !selEp?.EndpointArn },
                      { id: "delete", text: "Delete", disabled: !selEp?.EndpointArn },
                    ]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => setCreateOpen(true)}>
                    Create endpoint
                  </Button>
                </SpaceBetween>
              }
            >
              Endpoints
            </Header>
          }
        />
      ) : view === "tasks" ? (
        <Table
          {...taskCol.tableProps}
          variant="full-page"
          loading={taskQ.isLoading}
          header={
            <Header
              variant="h1"
              counter={`(${tasks.length})`}
              info={<AwsInfoLink service="dms" view="tasks" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button onClick={() => void taskQ.refetch()} iconName="refresh" ariaLabel="Refresh replication tasks" />
                  <ButtonDropdown
                    disabled={!selTask?.ReplicationTaskArn}
                    onItemClick={({ detail }) => {
                      if (!selTask?.ReplicationTaskArn) return;
                      if (detail.id === "start") void handleTaskAction("StartReplicationTask");
                      if (detail.id === "stop") void handleTaskAction("StopReplicationTask");
                      if (detail.id === "delete") {
                        setDeleteTarget({
                          kind: "replication task",
                          arn: selTask.ReplicationTaskArn,
                          label: selTask.ReplicationTaskIdentifier || selTask.ReplicationTaskArn,
                        });
                      }
                    }}
                    items={[
                      { id: "start", text: "Start task", disabled: !selTask?.ReplicationTaskArn },
                      { id: "stop", text: "Stop", disabled: !selTask?.ReplicationTaskArn },
                      { id: "delete", text: "Delete", disabled: !selTask?.ReplicationTaskArn },
                    ]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => setCreateOpen(true)}>
                    Create database migration task
                  </Button>
                </SpaceBetween>
              }
            >
              Database migration tasks
            </Header>
          }
        />
      ) : (
        <Table
          {...instCol.tableProps}
          variant="full-page"
          loading={instQ.isLoading}
          header={
            <Header
              variant="h1"
              counter={`(${instances.length})`}
              info={<AwsInfoLink service="dms" view="replication-instances" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button onClick={() => void instQ.refetch()} iconName="refresh" ariaLabel="Refresh replication instances" />
                  <Button
                    disabled={!selInst?.ReplicationInstanceArn}
                    onClick={() =>
                      selInst?.ReplicationInstanceArn &&
                      setDeleteTarget({
                        kind: "replication instance",
                        arn: selInst.ReplicationInstanceArn,
                        label: selInst.ReplicationInstanceIdentifier || selInst.ReplicationInstanceArn,
                      })
                    }
                  >
                    Delete
                  </Button>
                  <Button variant="primary" onClick={() => setCreateOpen(true)}>
                    Create replication instance
                  </Button>
                </SpaceBetween>
              }
            >
              Replication instances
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
