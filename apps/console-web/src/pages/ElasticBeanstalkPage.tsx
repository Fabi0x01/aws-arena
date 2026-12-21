import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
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
import { awsQuery, extractXmlBlocks } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { AwsCopyableValue, AwsCreatePage, AwsInfoLink, useAwsCollection, type AwsColumnDef } from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface EBApp { ApplicationName: string; Description: string; DateCreated: string; DateUpdated: string; }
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
interface EBEvent { EventDate: string; Message: string; Severity: string; }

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
      return extractXmlBlocks(xml, "member", ["ApplicationName", "Description", "DateCreated", "DateUpdated"]).filter((r) => r.ApplicationName) as unknown as EBApp[];
    },
  });
  const envsQ = useQuery({
    queryKey: ["eb", "envs", activeRegion],
    queryFn: async () => {
      const xml = await awsQuery("elasticbeanstalk", "DescribeEnvironments", { Version: "2010-12-01" }, activeRegion);
      return extractXmlBlocks(xml, "member", ["EnvironmentName", "EnvironmentId", "ApplicationName", "VersionLabel", "SolutionStackName", "Status", "Health", "CNAME", "EndpointURL"]).filter((r) => r.EnvironmentName) as unknown as EBEnv[];
    },
    enabled: view === "environments",
  });

  const apps = useMemo(() => appsQ.data ?? [], [appsQ.data]);
  const envs = useMemo(() => envsQ.data ?? [], [envsQ.data]);

  const aCols = useMemo<AwsColumnDef<EBApp>[]>(() => [
    { id: "name", header: "Application name", alwaysVisible: true, cell: (r) => r.ApplicationName },
    { id: "desc", header: "Description", cell: (r) => r.Description || "—" },
    { id: "created", header: "Created", cell: (r) => r.DateCreated || "—" },
    { id: "updated", header: "Last modified", cell: (r) => r.DateUpdated || "—" },
  ], []);
  const eCols = useMemo<AwsColumnDef<EBEnv>[]>(() => [
    { id: "name", header: "Environment name", alwaysVisible: true, cell: (r) => r.EnvironmentName },
    { id: "app", header: "Application", cell: (r) => r.ApplicationName },
    { id: "health", header: "Health", cell: (r) => <StatusIndicator type={healthType(r.Health)}>{r.Health || "Green"}</StatusIndicator> },
    { id: "status", header: "Status", cell: (r) => r.Status || "Ready" },
    { id: "ver", header: "Running version", cell: (r) => r.VersionLabel || "v1" },
    {
      id: "cname",
      header: "Domain",
      cell: (r) =>
        r.CNAME ? (
          <Link external href={r.EndpointURL || `http://${r.CNAME}:8080`}>{r.CNAME}</Link>
        ) : "—",
    },
    { id: "stack", header: "Platform", cell: (r) => r.SolutionStackName || "—" },
  ], []);

  const aCol = useAwsCollection({ items: apps, columnDefinitions: aCols, trackBy: (r) => r.ApplicationName, storageKey: "eb.apps", selectionType: "single", emptyTitle: "No Elastic Beanstalk applications" });
  const eCol = useAwsCollection({ items: envs, columnDefinitions: eCols, trackBy: (r) => r.EnvironmentId || r.EnvironmentName, storageKey: "eb.envs", selectionType: "single", emptyTitle: "No environments" });

  const selectedEnv = view === "environments" ? eCol.selectedItems[0] : undefined;
  const eventsQ = useQuery({
    queryKey: ["eb", "events", activeRegion, selectedEnv?.EnvironmentName],
    queryFn: async () => {
      const xml = await awsQuery("elasticbeanstalk", "DescribeEvents", { Version: "2010-12-01", EnvironmentName: selectedEnv!.EnvironmentName }, activeRegion);
      return extractXmlBlocks(xml, "member", ["EventDate", "Message", "Severity"]).filter((r) => r.Message) as unknown as EBEvent[];
    },
    enabled: Boolean(selectedEnv?.EnvironmentName),
  });

  useEffect(() => {
    if (!selectedEnv) {
      clearSplitPanel();
      return;
    }
    const events = eventsQ.data ?? [];
    setSplitPanel(
      selectedEnv.EnvironmentName,
      <SpaceBetween size="m">
        <KeyValuePairs
          columns={3}
          items={[
            { label: "Environment ID", value: <AwsCopyableValue value={selectedEnv.EnvironmentId} copyLabel="environment ID" /> },
            { label: "Health", value: <StatusIndicator type={healthType(selectedEnv.Health)}>{selectedEnv.Health}</StatusIndicator> },
            { label: "Running version", value: selectedEnv.VersionLabel || "v1" },
            { label: "Application", value: selectedEnv.ApplicationName },
            { label: "Live URL", value: selectedEnv.EndpointURL ? <Link external href={selectedEnv.EndpointURL}>{selectedEnv.EndpointURL}</Link> : "—" },
            { label: "Platform", value: selectedEnv.SolutionStackName || "—" },
          ]}
        />
        <Box variant="h3">Recent events ({events.length})</Box>
        {events.length === 0 ? (
          <Box color="text-body-secondary">No events recorded yet.</Box>
        ) : (
          <SpaceBetween size="xxs">
            {events.slice(0, 12).map((ev, i) => (
              <Box key={i} fontSize="body-s">
                <strong>[{ev.Severity || "INFO"}]</strong> {ev.EventDate}: {ev.Message}
              </Box>
            ))}
          </SpaceBetween>
        )}
      </SpaceBetween>,
    );
  }, [selectedEnv, eventsQ.data, setSplitPanel, clearSplitPanel]);

  useEffect(() => () => clearSplitPanel(), [clearSplitPanel]);

  const [createOpen, setCreateOpen] = useState(false);
  const [nameInput, setNameInput] = useState("");
  const [descInput, setDescInput] = useState("");
  const [appInput, setAppInput] = useState("");
  const [stackInput, setStackInput] = useState(STACK_OPTIONS[0].value);
  const [imageInput, setImageInput] = useState("");
  const [busy, setBusy] = useState(false);
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const handleCreate = async () => {
    if (!nameInput.trim()) return;
    setBusy(true);
    try {
      if (view === "applications") {
        await awsQuery("elasticbeanstalk", "CreateApplication", { Version: "2010-12-01", ApplicationName: nameInput.trim(), Description: descInput.trim() }, activeRegion);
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
      await awsQuery("elasticbeanstalk", "RestartAppServer", { Version: "2010-12-01", EnvironmentName: selectedEnv.EnvironmentName }, activeRegion);
      notifySuccess(`Restarted app server for ${selectedEnv.EnvironmentName}`);
      await qc.invalidateQueries({ queryKey: ["eb", "events"] });
    } catch (e) {
      notifyError("Restart failed", errMsg(e));
    }
  };

  const handleDelete = async () => {
    try {
      if (view === "applications" && aCol.selectedItems[0]?.ApplicationName) {
        await awsQuery("elasticbeanstalk", "DeleteApplication", { Version: "2010-12-01", ApplicationName: aCol.selectedItems[0].ApplicationName, TerminateEnvByForce: true }, activeRegion);
        await qc.invalidateQueries({ queryKey: ["eb", "apps"] });
      } else if (view === "environments" && eCol.selectedItems[0]?.EnvironmentName) {
        await awsQuery("elasticbeanstalk", "TerminateEnvironment", { Version: "2010-12-01", EnvironmentName: eCol.selectedItems[0].EnvironmentName }, activeRegion);
        await qc.invalidateQueries({ queryKey: ["eb", "envs"] });
        clearSplitPanel();
      }
      notifySuccess("Removed");
    } catch (e) {
      notifyError("Delete failed", errMsg(e));
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title={`Create Elastic Beanstalk ${view === "applications" ? "application" : "environment"}`}
        description="Deploy and manage web applications backed by real local containers and live ingress URLs."
        service="elasticbeanstalk"
        view={view}
        iconId="elasticbeanstalk"
        submitLabel={view === "applications" ? "Create application" : "Create environment"}
        loading={busy}
        submitDisabled={!nameInput.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={handleCreate}
      >
        <Container header={<Header variant="h2">Configuration</Header>}>
          <SpaceBetween size="m">
            {view === "environments" && (
              <ColumnLayout columns={2}>
                <FormField label="Application name"><Input value={appInput || apps[0]?.ApplicationName || ""} onChange={({ detail }) => setAppInput(detail.value)} placeholder="my-web-app" /></FormField>
                <FormField label="Platform / Solution stack">
                  <Select selectedOption={STACK_OPTIONS.find((o) => o.value === stackInput) ?? STACK_OPTIONS[0]} onChange={({ detail }) => setStackInput(detail.selectedOption.value || STACK_OPTIONS[0].value)} options={STACK_OPTIONS} />
                </FormField>
              </ColumnLayout>
            )}
            <FormField label={view === "applications" ? "Application name" : "Environment name"}><Input value={nameInput} onChange={({ detail }) => setNameInput(detail.value)} placeholder={view === "applications" ? "web-app" : "web-prod"} /></FormField>
            <FormField label="Description (optional)"><Input value={descInput} onChange={({ detail }) => setDescInput(detail.value)} /></FormField>
            {view === "environments" && (
              <FormField label="Container image override (optional)" description="Defaults to nginx:alpine for instant live HTTP preview at <env>.eb.ingress.localhost:8080.">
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
      <Header
        variant="h1"
        info={<AwsInfoLink service="elasticbeanstalk" view={view} />}
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            <Button iconName="refresh" onClick={() => void qc.invalidateQueries({ queryKey: ["eb"] })} ariaLabel="Refresh" />
            {view === "environments" && (
              <Button disabled={!selectedEnv} onClick={handleRestart}>Restart app server</Button>
            )}
            <Button disabled={(view === "applications" ? aCol : eCol).selectedItems.length === 0} onClick={handleDelete}>
              {view === "environments" ? "Terminate" : "Delete"}
            </Button>
            <Button variant="primary" onClick={() => setCreateOpen(true)}>Create</Button>
          </SpaceBetween>
        }
      >
        <SpaceBetween direction="horizontal" size="xs" alignItems="center">
          <ServiceIcon id="elasticbeanstalk" size="md" />
          <span>AWS Elastic Beanstalk</span>
        </SpaceBetween>
      </Header>
      {appsQ.error && <AccessDeniedAlert error={appsQ.error} />}
      {view === "applications" && <Table {...aCol.tableProps} header={<Header variant="h2" counter={`(${apps.length})`}>Applications</Header>} loading={appsQ.isLoading} />}
      {view === "environments" && <Table {...eCol.tableProps} header={<Header variant="h2" counter={`(${envs.length})`}>Environments</Header>} loading={envsQ.isLoading} />}
    </SpaceBetween>
  );
}
