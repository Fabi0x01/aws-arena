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
import { awsQuery, extractXmlBlocks } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { AwsCreatePage, AwsInfoLink, useAwsCollection, type AwsColumnDef } from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface EBApp { ApplicationName: string; Description: string; DateCreated: string; }
interface EBEnv { EnvironmentName: string; EnvironmentId: string; ApplicationName: string; Status: string; Health: string; CNAME: string; }

export function ElasticBeanstalkPage() {
  useLayoutContentType("table");
  const { route, activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "environments" ? "environments" : "applications";

  const appsQ = useQuery({
    queryKey: ["eb", "apps", activeRegion],
    queryFn: async () => {
      const xml = await awsQuery("elasticbeanstalk", "DescribeApplications", { Version: "2010-12-01" }, activeRegion);
      return extractXmlBlocks(xml, "member", ["ApplicationName", "Description", "DateCreated"]).filter((r) => r.ApplicationName) as unknown as EBApp[];
    },
  });
  const envsQ = useQuery({
    queryKey: ["eb", "envs", activeRegion],
    queryFn: async () => {
      const xml = await awsQuery("elasticbeanstalk", "DescribeEnvironments", { Version: "2010-12-01" }, activeRegion);
      return extractXmlBlocks(xml, "member", ["EnvironmentName", "EnvironmentId", "ApplicationName", "Status", "Health", "CNAME"]).filter((r) => r.EnvironmentName) as unknown as EBEnv[];
    },
    enabled: view === "environments",
  });

  const apps = useMemo(() => appsQ.data ?? [], [appsQ.data]);
  const envs = useMemo(() => envsQ.data ?? [], [envsQ.data]);

  const aCols = useMemo<AwsColumnDef<EBApp>[]>(() => [
    { id: "name", header: "Application name", alwaysVisible: true, cell: (r) => r.ApplicationName },
    { id: "desc", header: "Description", cell: (r) => r.Description || "—" },
    { id: "created", header: "Created", cell: (r) => r.DateCreated || "—" },
  ], []);
  const eCols = useMemo<AwsColumnDef<EBEnv>[]>(() => [
    { id: "name", header: "Environment", alwaysVisible: true, cell: (r) => r.EnvironmentName },
    { id: "app", header: "Application", cell: (r) => r.ApplicationName },
    { id: "health", header: "Health", cell: (r) => <StatusIndicator type="success">{r.Health || "Green"}</StatusIndicator> },
    { id: "status", header: "Status", cell: (r) => r.Status || "Ready" },
    { id: "cname", header: "Domain", cell: (r) => r.CNAME || "—" },
  ], []);

  const aCol = useAwsCollection({ items: apps, columnDefinitions: aCols, trackBy: (r) => r.ApplicationName, storageKey: "eb.apps", selectionType: "single", emptyTitle: "No Elastic Beanstalk applications" });
  const eCol = useAwsCollection({ items: envs, columnDefinitions: eCols, trackBy: (r) => r.EnvironmentId || r.EnvironmentName, storageKey: "eb.envs", selectionType: "single", emptyTitle: "No environments" });

  const [createOpen, setCreateOpen] = useState(false);
  const [nameInput, setNameInput] = useState("");
  const [appInput, setAppInput] = useState("");
  const [busy, setBusy] = useState(false);
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const handleCreate = async () => {
    if (!nameInput.trim()) return;
    setBusy(true);
    try {
      if (view === "applications") {
        await awsQuery("elasticbeanstalk", "CreateApplication", { Version: "2010-12-01", ApplicationName: nameInput.trim() }, activeRegion);
        await qc.invalidateQueries({ queryKey: ["eb", "apps"] });
      } else {
        await awsQuery("elasticbeanstalk", "CreateEnvironment", { Version: "2010-12-01", ApplicationName: appInput.trim() || apps[0]?.ApplicationName || "demo-app", EnvironmentName: nameInput.trim() }, activeRegion);
        await qc.invalidateQueries({ queryKey: ["eb", "envs"] });
      }
      notifySuccess(`Created ${nameInput.trim()}`);
      setCreateOpen(false);
      setNameInput("");
    } catch (e) {
      notifyError("Create failed", errMsg(e));
    } finally {
      setBusy(false);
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
        description="Managed by Floci Elastic Beanstalk."
        breadcrumbs={[{ text: "Elastic Beanstalk", href: "#elasticbeanstalk/applications" }, { text: view, href: `#elasticbeanstalk/${view}` }, { text: "Create", href: `#elasticbeanstalk/${view}` }]}
        submitText="Create"
        submitting={busy}
        disableSubmit={!nameInput.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={handleCreate}
      >
        <Container header={<Header variant="h2">Details</Header>}>
          <SpaceBetween size="m">
            {view === "environments" && (
              <FormField label="Application name"><Input value={appInput || apps[0]?.ApplicationName || ""} onChange={({ detail }) => setAppInput(detail.value)} /></FormField>
            )}
            <FormField label={view === "applications" ? "Application name" : "Environment name"}><Input value={nameInput} onChange={({ detail }) => setNameInput(detail.value)} /></FormField>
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
