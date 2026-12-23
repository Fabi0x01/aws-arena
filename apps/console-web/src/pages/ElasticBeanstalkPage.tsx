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
import Tabs from "@cloudscape-design/components/tabs";
import { awsQuery, extractXmlBlocks } from "../awsClient";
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

interface EBApp {
  ApplicationName: string;
  Description: string;
  DateCreated: string;
  DateUpdated: string;
}
interface EBAppVersion {
  ApplicationName: string;
  VersionLabel: string;
  Description: string;
  DateCreated: string;
  Status: string;
}
interface EBEnv {
  EnvironmentName: string;
  EnvironmentId: string;
  ApplicationName: string;
  VersionLabel: string;
  SolutionStackName: string;
  Status: string;
  Health: string;
  CNAME: string;
  EndpointURL: string;
}
interface EBEvent {
  EventDate: string;
  Message: string;
  Severity: string;
}

const STACK_OPTIONS = [
  { label: "64bit Amazon Linux 2023 v4.3.0 running Nginx", value: "64bit Amazon Linux 2023 v4.3.0 running Nginx" },
  { label: "64bit Amazon Linux 2023 v4.3.0 running Node.js 20", value: "64bit Amazon Linux 2023 v4.3.0 running Node.js 20" },
  { label: "64bit Amazon Linux 2023 v4.3.0 running Python 3.12", value: "64bit Amazon Linux 2023 v4.3.0 running Python 3.12" },
  { label: "64bit Amazon Linux 2023 v4.3.0 running Go 1", value: "64bit Amazon Linux 2023 v4.3.0 running Go 1" },
  { label: "64bit Amazon Linux 2023 v4.1.0 running Docker", value: "64bit Amazon Linux 2023 v4.1.0 running Docker" },
];

function healthType(h?: string): "success" | "warning" | "error" | "stopped" {
  if (h === "Green") return "success";
  if (h === "Yellow") return "warning";
  if (h === "Red") return "error";
  return "stopped";
}

function EBApplicationSplitContent({ app, region }: { app: EBApp; region: string }) {
  const qc = useQueryClient();
  const { notifySuccess, notifyError } = useFlash();
  const [tab, setTab] = useState("overview");
  const [verLabel, setVerLabel] = useState("");
  const [verDesc, setVerDesc] = useState("");
  const [busy, setBusy] = useState(false);

  const versQ = useQuery({
    queryKey: ["eb", "versions", region, app.ApplicationName],
    queryFn: async () => {
      const xml = await awsQuery(
        "elasticbeanstalk",
        "DescribeApplicationVersions",
        { Version: "2010-12-01", ApplicationName: app.ApplicationName },
        region,
      );
      return extractXmlBlocks(xml, "member", [
        "ApplicationName",
        "VersionLabel",
        "Description",
        "DateCreated",
        "Status",
      ]).filter((r) => r.VersionLabel) as unknown as EBAppVersion[];
    },
    enabled: Boolean(app.ApplicationName),
  });
  const versions = versQ.data ?? [];

  const createVersion = async () => {
    if (!verLabel.trim()) return;
    setBusy(true);
    try {
      await awsQuery(
        "elasticbeanstalk",
        "CreateApplicationVersion",
        {
          Version: "2010-12-01",
          ApplicationName: app.ApplicationName,
          VersionLabel: verLabel.trim(),
          Description: verDesc.trim(),
        },
        region,
      );
      notifySuccess(`Created version ${verLabel.trim()}`);
      setVerLabel("");
      setVerDesc("");
      await qc.invalidateQueries({ queryKey: ["eb", "versions", region, app.ApplicationName] });
    } catch (e) {
      notifyError("CreateApplicationVersion failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const deleteVersion = async (label: string) => {
    setBusy(true);
    try {
      await awsQuery(
        "elasticbeanstalk",
        "DeleteApplicationVersion",
        { Version: "2010-12-01", ApplicationName: app.ApplicationName, VersionLabel: label },
        region,
      );
      notifySuccess(`Deleted version ${label}`);
      await qc.invalidateQueries({ queryKey: ["eb", "versions", region, app.ApplicationName] });
    } catch (e) {
      notifyError("DeleteApplicationVersion failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Tabs
      activeTabId={tab}
      onChange={({ detail }) => setTab(detail.activeTabId)}
      tabs={[
        {
          id: "overview",
          label: "Overview",
          content: (
            <KeyValuePairs
              columns={2}
              items={[
                { label: "Application name", value: app.ApplicationName },
                { label: "Description", value: app.Description || "—" },
                { label: "Date created", value: app.DateCreated || "—" },
                { label: "Last modified", value: app.DateUpdated || "—" },
              ]}
            />
          ),
        },
        {
          id: "versions",
          label: `Application versions (${versions.length})`,
          content: (
            <SpaceBetween size="m">
              <ColumnLayout columns={3}>
                <FormField label="Version label">
                  <Input value={verLabel} onChange={({ detail }) => setVerLabel(detail.value)} placeholder="v1.0.0" />
                </FormField>
                <FormField label="Description (optional)">
                  <Input value={verDesc} onChange={({ detail }) => setVerDesc(detail.value)} placeholder="Release notes" />
                </FormField>
                <FormField label=" ">
                  <Button variant="primary" loading={busy} disabled={!verLabel.trim()} onClick={() => void createVersion()}>
                    Create version
                  </Button>
                </FormField>
              </ColumnLayout>
              <Table
                variant="embedded"
                loading={versQ.isLoading}
                items={versions}
                columnDefinitions={[
                  { id: "label", header: "Version label", cell: (v) => v.VersionLabel },
                  { id: "status", header: "Status", cell: (v) => <StatusIndicator type="success">{v.Status || "PROCESSED"}</StatusIndicator> },
                  { id: "desc", header: "Description", cell: (v) => v.Description || "—" },
                  { id: "created", header: "Date created", cell: (v) => v.DateCreated || "—" },
                  {
                    id: "act",
                    header: "Actions",
                    cell: (v) => (
                      <Button disabled={busy} onClick={() => void deleteVersion(v.VersionLabel)}>
                        Delete
                      </Button>
                    ),
                  },
                ]}
                empty={<Box color="text-body-secondary">No application versions created yet.</Box>}
              />
            </SpaceBetween>
          ),
        },
      ]}
    />
  );
}

function EBEnvironmentSplitContent({
  env,
  events,
  region,
}: {
  env: EBEnv;
  events: EBEvent[];
  region: string;
}) {
  const qc = useQueryClient();
  const { notifySuccess, notifyError } = useFlash();
  const [tab, setTab] = useState("overview");
  const [envKey, setEnvKey] = useState("");
  const [envVal, setEnvVal] = useState("");
  const [busy, setBusy] = useState(false);

  const saveEnvVar = async () => {
    if (!envKey.trim()) return;
    setBusy(true);
    try {
      await awsQuery(
        "elasticbeanstalk",
        "UpdateEnvironment",
        {
          Version: "2010-12-01",
          EnvironmentName: env.EnvironmentName,
          "OptionSettings.member.1.Namespace": "aws:elasticbeanstalk:application:environment",
          "OptionSettings.member.1.OptionName": envKey.trim(),
          "OptionSettings.member.1.Value": envVal,
        },
        region,
      );
      notifySuccess(`Updated environment property ${envKey.trim()}`);
      setEnvKey("");
      setEnvVal("");
      await qc.invalidateQueries({ queryKey: ["eb", "events"] });
    } catch (e) {
      notifyError("UpdateEnvironment failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Tabs
      activeTabId={tab}
      onChange={({ detail }) => setTab(detail.activeTabId)}
      tabs={[
        {
          id: "overview",
          label: "Overview",
          content: (
            <KeyValuePairs
              columns={3}
              items={[
                { label: "Environment ID", value: <AwsCopyableValue value={env.EnvironmentId} copyLabel="environment ID" /> },
                { label: "Health", value: <StatusIndicator type={healthType(env.Health)}>{env.Health}</StatusIndicator> },
                { label: "Running version", value: env.VersionLabel || "v1" },
                { label: "Application", value: env.ApplicationName },
                {
                  label: "Domain URL",
                  value: env.EndpointURL ? <Link external href={env.EndpointURL}>{env.EndpointURL}</Link> : "—",
                },
                { label: "Platform", value: env.SolutionStackName || "—" },
              ]}
            />
          ),
        },
        {
          id: "config",
          label: "Configuration & Environment properties",
          content: (
            <SpaceBetween size="m">
              <ColumnLayout columns={3}>
                <FormField label="Property name">
                  <Input value={envKey} onChange={({ detail }) => setEnvKey(detail.value)} placeholder="NODE_ENV" />
                </FormField>
                <FormField label="Value">
                  <Input value={envVal} onChange={({ detail }) => setEnvVal(detail.value)} placeholder="production" />
                </FormField>
                <FormField label=" ">
                  <Button variant="primary" loading={busy} disabled={!envKey.trim()} onClick={() => void saveEnvVar()}>
                    Apply property
                  </Button>
                </FormField>
              </ColumnLayout>
              <Box color="text-body-secondary">
                Environment properties are applied via <code>aws:elasticbeanstalk:application:environment</code>.
              </Box>
            </SpaceBetween>
          ),
        },
        {
          id: "events",
          label: `Events (${events.length})`,
          content: (
            <Table
              variant="embedded"
              items={events.slice(0, 20)}
              columnDefinitions={[
                { id: "time", header: "Time", cell: (ev) => ev.EventDate || "—" },
                {
                  id: "sev",
                  header: "Severity",
                  cell: (ev) => (
                    <StatusIndicator type={ev.Severity === "ERROR" ? "error" : ev.Severity === "WARN" ? "warning" : "info"}>
                      {ev.Severity || "INFO"}
                    </StatusIndicator>
                  ),
                },
                { id: "msg", header: "Message", cell: (ev) => ev.Message },
              ]}
              empty={<Box color="text-body-secondary">No events recorded yet.</Box>}
            />
          ),
        },
      ]}
    />
  );
}

export function ElasticBeanstalkPage() {
  useLayoutContentType("table");
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "environments" ? "environments" : "applications";

  const appsQ = useQuery({
    queryKey: ["eb", "apps", activeRegion],
    queryFn: async () => {
      const xml = await awsQuery("elasticbeanstalk", "DescribeApplications", { Version: "2010-12-01" }, activeRegion);
      return extractXmlBlocks(xml, "member", ["ApplicationName", "Description", "DateCreated", "DateUpdated"]).filter(
        (r) => r.ApplicationName,
      ) as unknown as EBApp[];
    },
  });
  const envsQ = useQuery({
    queryKey: ["eb", "envs", activeRegion],
    queryFn: async () => {
      const xml = await awsQuery("elasticbeanstalk", "DescribeEnvironments", { Version: "2010-12-01" }, activeRegion);
      return extractXmlBlocks(xml, "member", [
        "EnvironmentName",
        "EnvironmentId",
        "ApplicationName",
        "VersionLabel",
        "SolutionStackName",
        "Status",
        "Health",
        "CNAME",
        "EndpointURL",
      ]).filter((r) => r.EnvironmentName) as unknown as EBEnv[];
    },
    enabled: view === "environments",
  });

  const apps = useMemo(() => appsQ.data ?? [], [appsQ.data]);
  const envs = useMemo(() => envsQ.data ?? [], [envsQ.data]);

  const aCols = useMemo<AwsColumnDef<EBApp>[]>(
    () => [
      { id: "name", header: "Application name", alwaysVisible: true, sortValue: (r) => r.ApplicationName, cell: (r) => r.ApplicationName },
      { id: "desc", header: "Description", cell: (r) => r.Description || "—" },
      { id: "created", header: "Created", cell: (r) => r.DateCreated || "—" },
      { id: "updated", header: "Last modified", cell: (r) => r.DateUpdated || "—" },
    ],
    [],
  );
  const aFilters = useMemo<AwsPropertyFilterDef<EBApp>[]>(
    () => [{ key: "name", propertyLabel: "Application name", getValue: (r) => r.ApplicationName }],
    [],
  );

  const eCols = useMemo<AwsColumnDef<EBEnv>[]>(
    () => [
      { id: "name", header: "Environment name", alwaysVisible: true, sortValue: (r) => r.EnvironmentName, cell: (r) => r.EnvironmentName },
      { id: "app", header: "Application", cell: (r) => r.ApplicationName },
      {
        id: "health",
        header: "Health",
        cell: (r) => <StatusIndicator type={healthType(r.Health)}>{r.Health || "Green"}</StatusIndicator>,
      },
      { id: "status", header: "Status", cell: (r) => r.Status || "Ready" },
      { id: "ver", header: "Running version", cell: (r) => r.VersionLabel || "v1" },
      {
        id: "cname",
        header: "Domain",
        cell: (r) =>
          r.CNAME ? (
            <Link external href={r.EndpointURL || `http://${r.CNAME}`}>
              {r.CNAME}
            </Link>
          ) : (
            "—"
          ),
      },
      { id: "stack", header: "Platform", cell: (r) => r.SolutionStackName || "—" },
    ],
    [],
  );
  const eFilters = useMemo<AwsPropertyFilterDef<EBEnv>[]>(
    () => [
      { key: "name", propertyLabel: "Environment name", getValue: (r) => r.EnvironmentName },
      { key: "app", propertyLabel: "Application", getValue: (r) => r.ApplicationName },
      { key: "health", propertyLabel: "Health", getValue: (r) => r.Health },
    ],
    [],
  );

  const aCol = useAwsCollection({
    items: apps,
    columnDefinitions: aCols,
    filteringProperties: aFilters,
    trackBy: (r) => r.ApplicationName,
    storageKey: "eb.apps",
    selectionType: "single",
    emptyTitle: "No applications",
  });
  const eCol = useAwsCollection({
    items: envs,
    columnDefinitions: eCols,
    filteringProperties: eFilters,
    trackBy: (r) => r.EnvironmentId || r.EnvironmentName,
    storageKey: "eb.envs",
    selectionType: "single",
    emptyTitle: "No environments",
  });

  const selectedApp = view === "applications" ? aCol.selectedItems[0] : undefined;
  const selectedEnv = view === "environments" ? eCol.selectedItems[0] : undefined;

  const eventsQ = useQuery({
    queryKey: ["eb", "events", activeRegion, selectedEnv?.EnvironmentName],
    queryFn: async () => {
      const xml = await awsQuery(
        "elasticbeanstalk",
        "DescribeEvents",
        { Version: "2010-12-01", EnvironmentName: selectedEnv!.EnvironmentName },
        activeRegion,
      );
      return extractXmlBlocks(xml, "member", ["EventDate", "Message", "Severity"]).filter(
        (r) => r.Message,
      ) as unknown as EBEvent[];
    },
    enabled: Boolean(selectedEnv?.EnvironmentName),
  });

  useEffect(() => {
    if (view === "applications" && selectedApp) {
      setSplitPanel({
        header: `Application: ${selectedApp.ApplicationName}`,
        content: <EBApplicationSplitContent app={selectedApp} region={activeRegion} />,
      });
    } else if (view === "environments" && selectedEnv) {
      setSplitPanel({
        header: `Environment: ${selectedEnv.EnvironmentName}`,
        content: <EBEnvironmentSplitContent env={selectedEnv} events={eventsQ.data ?? []} region={activeRegion} />,
      });
    } else {
      clearSplitPanel();
    }
  }, [view, selectedApp, selectedEnv, eventsQ.data, activeRegion, setSplitPanel, clearSplitPanel]);

  useEffect(() => () => clearSplitPanel(), [clearSplitPanel]);

  const [createOpen, setCreateOpen] = useState(false);
  const [nameInput, setNameInput] = useState("");
  const [descInput, setDescInput] = useState("");
  const [appInput, setAppInput] = useState("");
  const [stackInput, setStackInput] = useState(STACK_OPTIONS[0].value);
  const [imageInput, setImageInput] = useState("");
  const [deleteTarget, setDeleteTarget] = useState<{ kind: "application" | "environment"; name: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const handleCreate = async () => {
    if (!nameInput.trim()) return;
    setBusy(true);
    try {
      if (view === "applications") {
        await awsQuery(
          "elasticbeanstalk",
          "CreateApplication",
          { Version: "2010-12-01", ApplicationName: nameInput.trim(), Description: descInput.trim() },
          activeRegion,
        );
        await qc.invalidateQueries({ queryKey: ["eb", "apps"] });
      } else {
        const params: Record<string, string | number | boolean> = {
          Version: "2010-12-01",
          ApplicationName: appInput.trim() || apps[0]?.ApplicationName || "demo-app",
          EnvironmentName: nameInput.trim(),
          SolutionStackName: stackInput,
          Description: descInput.trim(),
        };
        if (imageInput.trim()) {
          params["OptionSettings.member.1.Namespace"] = "aws:arena:image";
          params["OptionSettings.member.1.OptionName"] = "Image";
          params["OptionSettings.member.1.Value"] = imageInput.trim();
        }
        await awsQuery("elasticbeanstalk", "CreateEnvironment", params, activeRegion);
        await qc.invalidateQueries({ queryKey: ["eb", "envs"] });
      }
      notifySuccess(`Created ${nameInput.trim()}`);
      setCreateOpen(false);
      setNameInput("");
      setDescInput("");
      setImageInput("");
    } catch (e) {
      notifyError("Create failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleRestart = async () => {
    if (!selectedEnv) return;
    try {
      await awsQuery(
        "elasticbeanstalk",
        "RestartAppServer",
        { Version: "2010-12-01", EnvironmentName: selectedEnv.EnvironmentName },
        activeRegion,
      );
      notifySuccess(`Restarted app server for ${selectedEnv.EnvironmentName}`);
      await qc.invalidateQueries({ queryKey: ["eb", "events"] });
    } catch (e) {
      notifyError("Restart failed", errMsg(e));
    }
  };

  const confirmDelete = async () => {
    if (!deleteTarget) return;
    setBusy(true);
    try {
      if (deleteTarget.kind === "application") {
        await awsQuery(
          "elasticbeanstalk",
          "DeleteApplication",
          { Version: "2010-12-01", ApplicationName: deleteTarget.name, TerminateEnvByForce: true },
          activeRegion,
        );
        aCol.setSelectedItems([]);
        await qc.invalidateQueries({ queryKey: ["eb", "apps"] });
      } else {
        await awsQuery(
          "elasticbeanstalk",
          "TerminateEnvironment",
          { Version: "2010-12-01", EnvironmentName: deleteTarget.name },
          activeRegion,
        );
        eCol.setSelectedItems([]);
        await qc.invalidateQueries({ queryKey: ["eb", "envs"] });
      }
      notifySuccess(`${deleteTarget.kind === "environment" ? "Terminated" : "Deleted"} ${deleteTarget.name}`);
      setDeleteTarget(null);
      clearSplitPanel();
    } catch (e) {
      notifyError("Action failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title={`Create ${view === "applications" ? "application" : "environment"}`}
        description="Deploy and manage web applications and environments using AWS Elastic Beanstalk."
        service="elasticbeanstalk"
        view={view}
        iconId="elasticbeanstalk"
        submitLabel={view === "applications" ? "Create application" : "Create environment"}
        loading={busy}
        submitDisabled={!nameInput.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreate()}
      >
        <Container header={<Header variant="h2">Configuration</Header>}>
          <SpaceBetween size="m">
            {view === "environments" && (
              <ColumnLayout columns={2}>
                <FormField label="Application name">
                  <Input
                    value={appInput || apps[0]?.ApplicationName || ""}
                    onChange={({ detail }) => setAppInput(detail.value)}
                    placeholder="my-web-app"
                  />
                </FormField>
                <FormField label="Platform / Solution stack">
                  <Select
                    selectedOption={STACK_OPTIONS.find((o) => o.value === stackInput) ?? STACK_OPTIONS[0]}
                    onChange={({ detail }) => setStackInput(detail.selectedOption.value || STACK_OPTIONS[0].value)}
                    options={STACK_OPTIONS}
                  />
                </FormField>
              </ColumnLayout>
            )}
            <FormField label={view === "applications" ? "Application name" : "Environment name"}>
              <Input
                value={nameInput}
                onChange={({ detail }) => setNameInput(detail.value)}
                placeholder={view === "applications" ? "web-app" : "web-prod"}
              />
            </FormField>
            <FormField label="Description (optional)">
              <Input value={descInput} onChange={({ detail }) => setDescInput(detail.value)} />
            </FormField>
            {view === "environments" && (
              <FormField
                label="Custom container image (optional)"
                description="Specify a container image URI to override the default platform runtime."
              >
                <Input value={imageInput} onChange={({ detail }) => setImageInput(detail.value)} placeholder="nginx:alpine" />
              </FormField>
            )}
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {appsQ.error && <AccessDeniedAlert error={appsQ.error} />}
      {view === "applications" && (
        <Table
          {...aCol.tableProps}
          variant="full-page"
          loading={appsQ.isLoading}
          header={
            <Header
              variant="h1"
              counter={`(${apps.length})`}
              info={<AwsInfoLink service="elasticbeanstalk" view="applications" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh applications" onClick={() => void appsQ.refetch()} />
                  <Button
                    disabled={!selectedApp}
                    onClick={() =>
                      selectedApp && setDeleteTarget({ kind: "application", name: selectedApp.ApplicationName })
                    }
                  >
                    Delete
                  </Button>
                  <Button variant="primary" onClick={() => setCreateOpen(true)}>
                    Create application
                  </Button>
                </SpaceBetween>
              }
            >
              Applications
            </Header>
          }
        />
      )}
      {view === "environments" && (
        <Table
          {...eCol.tableProps}
          variant="full-page"
          loading={envsQ.isLoading}
          header={
            <Header
              variant="h1"
              counter={`(${envs.length})`}
              info={<AwsInfoLink service="elasticbeanstalk" view="environments" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh environments" onClick={() => void envsQ.refetch()} />
                  <ButtonDropdown
                    disabled={!selectedEnv}
                    onItemClick={({ detail }) => {
                      if (!selectedEnv) return;
                      if (detail.id === "restart") void handleRestart();
                      if (detail.id === "terminate") {
                        setDeleteTarget({ kind: "environment", name: selectedEnv.EnvironmentName });
                      }
                    }}
                    items={[
                      { id: "restart", text: "Restart app server", disabled: !selectedEnv },
                      { id: "terminate", text: "Terminate environment", disabled: !selectedEnv },
                    ]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => setCreateOpen(true)}>
                    Create new environment
                  </Button>
                </SpaceBetween>
              }
            >
              Environments
            </Header>
          }
        />
      )}
      <AwsConfirmDeleteModal
        visible={deleteTarget !== null}
        title={deleteTarget?.kind === "environment" ? "Terminate environment" : "Delete application"}
        resourceType={deleteTarget?.kind || "resource"}
        resourceNames={deleteTarget ? [deleteTarget.name] : []}
        confirmLabel={deleteTarget?.kind === "environment" ? "Terminate" : "Delete"}
        confirmWord={deleteTarget?.kind === "environment" ? "terminate" : "delete"}
        loading={busy}
        onDismiss={() => setDeleteTarget(null)}
        onConfirm={() => void confirmDelete()}
      />
    </SpaceBetween>
  );
}
