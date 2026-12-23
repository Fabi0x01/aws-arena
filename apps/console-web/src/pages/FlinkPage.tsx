import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { CodeEditorPanel } from "../components/CodeEditorPanel";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";

const TARGET = "KinesisAnalytics_20180523";
const RUNTIMES = ["FLINK-1_20", "FLINK-1_18", "SQL-1_0", "ZEPPELIN-FLINK-3_0"].map((v) => ({ label: v, value: v }));

interface FlinkAppRow {
  ApplicationName: string;
  ApplicationARN?: string;
  ApplicationStatus?: string;
  ApplicationVersionId?: number;
  RuntimeEnvironment?: string;
  ApplicationDescription?: string;
}

interface FlinkSnapRow {
  SnapshotName: string;
  ApplicationName: string;
  SnapshotStatus?: string;
  ApplicationVersionId?: number;
}

export function FlinkPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "snapshots" ? "snapshots" : "applications";
  useLayoutContentType("table");

  const [busy, setBusy] = useState(false);
  const [createOpen, setCreateOpen] = useState(false);
  const [appName, setAppName] = useState("stream-processor");
  const [runtime, setRuntime] = useState("FLINK-1_20");
  const [roleArn, setRoleArn] = useState("arn:aws:iam::111111111111:role/FlinkRole");
  const [configJson, setConfigJson] = useState(JSON.stringify({ EnvironmentProperties: { PropertyGroups: [] } }, null, 2));
  const [deleteApp, setDeleteApp] = useState<FlinkAppRow | null>(null);

  const [snapOpen, setSnapOpen] = useState(false);
  const [snapApp, setSnapApp] = useState("stream-processor");
  const [snapName, setSnapName] = useState("snap-1");
  const [deleteSnap, setDeleteSnap] = useState<FlinkSnapRow | null>(null);

  const appsQ = useQuery({
    queryKey: ["flink", "applications", activeRegion],
    queryFn: () =>
      awsJson<{ ApplicationSummaries?: FlinkAppRow[] }>("kinesisanalyticsv2", TARGET, "ListApplications", {}, "1.1", activeRegion),
  });

  const snapsQ = useQuery({
    queryKey: ["flink", "snapshots", activeRegion],
    queryFn: () =>
      awsJson<{ SnapshotSummaries?: FlinkSnapRow[] }>("kinesisanalyticsv2", TARGET, "ListApplicationSnapshots", {}, "1.1", activeRegion),
    enabled: view === "snapshots",
  });

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      await qc.invalidateQueries({ queryKey: ["flink"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const appCols = useMemo<AwsColumnDef<FlinkAppRow>[]>(
    () => [
      { id: "name", header: "Application name", alwaysVisible: true, sortValue: (a) => a.ApplicationName, cell: (a) => a.ApplicationName },
      {
        id: "status",
        header: "Status",
        cell: (a) => (
          <StatusIndicator type={a.ApplicationStatus === "RUNNING" ? "success" : "stopped"}>
            {a.ApplicationStatus || "READY"}
          </StatusIndicator>
        ),
      },
      { id: "rt", header: "Runtime", cell: (a) => a.RuntimeEnvironment || "FLINK-1_20" },
      { id: "ver", header: "Version", cell: (a) => String(a.ApplicationVersionId ?? 1) },
    ],
    [],
  );

  const snapCols = useMemo<AwsColumnDef<FlinkSnapRow>[]>(
    () => [
      { id: "name", header: "Snapshot name", alwaysVisible: true, cell: (s) => s.SnapshotName },
      { id: "app", header: "Application", cell: (s) => s.ApplicationName },
      { id: "status", header: "Status", cell: (s) => <StatusIndicator type="success">{s.SnapshotStatus || "READY"}</StatusIndicator> },
      { id: "actions", header: "Actions", cell: (s) => <Button disabled={busy} onClick={() => setDeleteSnap(s)}>Delete</Button> },
    ],
    [busy],
  );

  const appsCol = useAwsCollection<FlinkAppRow>({
    items: appsQ.data?.ApplicationSummaries ?? [],
    columnDefinitions: appCols,
    trackBy: (a) => a.ApplicationName,
    storageKey: "flink.applications",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter applications",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (a) => a.ApplicationName },
      { key: "runtime", propertyLabel: "Runtime", getValue: (a) => a.RuntimeEnvironment },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: appsQ.isLoading,
    emptyTitle: "No Managed Flink applications",
    emptySubtitle: "Create a streaming application to process real-time data with Apache Flink.",
    tableLabel: "Managed Flink applications",
  });

  const snapsCol = useAwsCollection<FlinkSnapRow>({
    items: snapsQ.data?.SnapshotSummaries ?? [],
    columnDefinitions: snapCols,
    trackBy: (s) => `${s.ApplicationName}|${s.SnapshotName}`,
    storageKey: "flink.snapshots",
    filterMode: "property",
    filteringPlaceholder: "Filter snapshots",
    filteringProperties: [{ key: "name", propertyLabel: "Snapshot", getValue: (s) => s.SnapshotName }],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: snapsQ.isLoading,
    emptyTitle: "No snapshots",
    emptySubtitle: "Create an application snapshot to capture streaming state checkpoints.",
    tableLabel: "Flink application snapshots",
  });

  const selApp = appsCol.selectedItems[0];
  const detailQ = useQuery({
    queryKey: ["flink", "detail", activeRegion, selApp?.ApplicationName],
    queryFn: () =>
      awsJson<{ ApplicationDetail?: Record<string, unknown> }>(
        "kinesisanalyticsv2",
        TARGET,
        "DescribeApplication",
        { ApplicationName: selApp!.ApplicationName },
        "1.1",
        activeRegion,
      ),
    enabled: view === "applications" && Boolean(selApp),
  });

  useEffect(() => {
    if (view !== "applications" || !selApp) {
      clearSplitPanel();
      return;
    }
    const detail = detailQ.data?.ApplicationDetail;
    setSplitPanel({
      header: `Application: ${selApp.ApplicationName}`,
      open: true,
      content: (
        <Tabs
          tabs={[
            {
              id: "overview",
              label: "Overview",
              content: (
                <KeyValuePairs
                  columns={2}
                  items={[
                    { label: "ARN", value: <AwsCopyableValue value={selApp.ApplicationARN || ""} copyLabel="Application ARN" /> },
                    { label: "Runtime", value: selApp.RuntimeEnvironment || "FLINK-1_20" },
                    { label: "Status", value: selApp.ApplicationStatus || "READY" },
                    { label: "Version", value: String(selApp.ApplicationVersionId ?? 1) },
                  ]}
                />
              ),
            },
            {
              id: "config",
              label: "Configuration JSON",
              content: (
                <CodeEditorPanel
                  readOnly
                  language="json"
                  value={JSON.stringify(detail ?? selApp, null, 2)}
                  rows={12}
                />
              ),
            },
          ]}
        />
      ),
    });
  }, [view, selApp, detailQ.data, setSplitPanel, clearSplitPanel]);

  useEffect(() => () => clearSplitPanel(), [clearSplitPanel]);

  return (
    <SpaceBetween size="l">
      {(appsQ.error || snapsQ.error) && <AccessDeniedAlert error={appsQ.error || snapsQ.error} />}

      {view === "applications" && (
        <Table<FlinkAppRow>
          {...appsCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={appsCol.headerCounter}
              info={<AwsInfoLink service="kinesisanalyticsv2" view="applications" />}
              description="Transform and analyze streaming data in real time using Apache Flink."
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => void appsQ.refetch()} />
                  <ButtonDropdown
                    disabled={!selApp || busy}
                    items={[
                      { id: "start", text: "Run" },
                      { id: "stop", text: "Stop" },
                      { id: "delete", text: "Delete" },
                    ]}
                    onItemClick={({ detail }) => {
                      if (!selApp) return;
                      if (detail.id === "start") {
                        void run(`Started ${selApp.ApplicationName}`, () =>
                          awsJson("kinesisanalyticsv2", TARGET, "StartApplication", { ApplicationName: selApp.ApplicationName }, "1.1", activeRegion),
                        );
                      } else if (detail.id === "stop") {
                        void run(`Stopped ${selApp.ApplicationName}`, () =>
                          awsJson("kinesisanalyticsv2", TARGET, "StopApplication", { ApplicationName: selApp.ApplicationName }, "1.1", activeRegion),
                        );
                      } else if (detail.id === "delete") {
                        setDeleteApp(selApp);
                      }
                    }}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => setCreateOpen(true)}>Create streaming application</Button>
                </SpaceBetween>
              }
            >
              Streaming applications
            </Header>
          }
        />
      )}

      {view === "snapshots" && (
        <Table<FlinkSnapRow>
          {...snapsCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={snapsCol.headerCounter}
              info={<AwsInfoLink service="kinesisanalyticsv2" view="snapshots" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => void snapsQ.refetch()} />
                  <Button variant="primary" onClick={() => setSnapOpen(true)}>Create snapshot</Button>
                </SpaceBetween>
              }
            >
              Application snapshots
            </Header>
          }
        />
      )}

      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header="Create Managed Service for Apache Flink application"
        size="large"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setCreateOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!appName.trim()}
                onClick={() =>
                  void run(`Created application ${appName.trim()}`, async () => {
                    let parsedCfg: unknown = {};
                    try {
                      parsedCfg = JSON.parse(configJson);
                    } catch {
                      parsedCfg = {};
                    }
                    await awsJson(
                      "kinesisanalyticsv2",
                      TARGET,
                      "CreateApplication",
                      {
                        ApplicationName: appName.trim(),
                        RuntimeEnvironment: runtime,
                        ServiceExecutionRole: roleArn.trim(),
                        ApplicationConfiguration: parsedCfg,
                      },
                      "1.1",
                      activeRegion,
                    );
                    setCreateOpen(false);
                  })
                }
              >
                Create
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Application name"><Input value={appName} onChange={({ detail }) => setAppName(detail.value)} /></FormField>
          <FormField label="Runtime">
            <Select
              selectedOption={RUNTIMES.find((r) => r.value === runtime) ?? RUNTIMES[0]}
              onChange={({ detail }) => setRuntime(detail.selectedOption.value || "FLINK-1_20")}
              options={RUNTIMES}
            />
          </FormField>
          <FormField label="Service execution role ARN"><Input value={roleArn} onChange={({ detail }) => setRoleArn(detail.value)} /></FormField>
          <FormField label="Application configuration (JSON)">
            <CodeEditorPanel language="json" value={configJson} onChange={setConfigJson} rows={8} />
          </FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={snapOpen}
        onDismiss={() => setSnapOpen(false)}
        header="Create application snapshot"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setSnapOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!snapApp.trim() || !snapName.trim()}
                onClick={() =>
                  void run(`Created snapshot ${snapName.trim()}`, async () => {
                    await awsJson(
                      "kinesisanalyticsv2",
                      TARGET,
                      "CreateApplicationSnapshot",
                      { ApplicationName: snapApp.trim(), SnapshotName: snapName.trim() },
                      "1.1",
                      activeRegion,
                    );
                    setSnapOpen(false);
                  })
                }
              >
                Create
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Application name"><Input value={snapApp} onChange={({ detail }) => setSnapApp(detail.value)} /></FormField>
          <FormField label="Snapshot name"><Input value={snapName} onChange={({ detail }) => setSnapName(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>

      <AwsConfirmDeleteModal
        visible={deleteApp !== null}
        title="Delete application"
        resourceType="Flink application"
        resourceNames={deleteApp ? [deleteApp.ApplicationName] : []}
        loading={busy}
        onDismiss={() => setDeleteApp(null)}
        onConfirm={() =>
          deleteApp &&
          void run(`Deleted ${deleteApp.ApplicationName}`, async () => {
            await awsJson("kinesisanalyticsv2", TARGET, "DeleteApplication", { ApplicationName: deleteApp.ApplicationName }, "1.1", activeRegion);
            setDeleteApp(null);
            clearSplitPanel();
          })
        }
      />

      <AwsConfirmDeleteModal
        visible={deleteSnap !== null}
        title="Delete snapshot"
        resourceType="snapshot"
        resourceNames={deleteSnap ? [deleteSnap.SnapshotName] : []}
        loading={busy}
        onDismiss={() => setDeleteSnap(null)}
        onConfirm={() =>
          deleteSnap &&
          void run(`Deleted snapshot ${deleteSnap.SnapshotName}`, async () => {
            await awsJson(
              "kinesisanalyticsv2",
              TARGET,
              "DeleteApplicationSnapshot",
              { ApplicationName: deleteSnap.ApplicationName, SnapshotName: deleteSnap.SnapshotName },
              "1.1",
              activeRegion,
            );
            setDeleteSnap(null);
          })
        }
      />
    </SpaceBetween>
  );
}
