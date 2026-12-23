import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import {
  apiGet,
  fetchGlueOverview,
  type GlueCrawler,
  type GlueDatabase,
  type GlueJob,
  type GlueTable,
} from "../api";
import { awsJson } from "../awsClient";
import { ResourceLabel } from "../components/ResourceTable";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";

function parseColumns(raw: string): Array<{ Name: string; Type: string }> {
  const trimmed = raw.trim();
  if (!trimmed) return [];
  if (trimmed.startsWith("[")) {
    return JSON.parse(trimmed) as Array<{ Name: string; Type: string }>;
  }
  return trimmed
    .split(",")
    .map((part) => part.trim())
    .filter(Boolean)
    .map((part) => {
      const [name, type] = part.split(":").map((s) => s.trim());
      return { Name: name, Type: type || "string" };
    });
}

export function GluePage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel, splitPanelOpen } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view =
    route.view === "tables" || route.view === "crawlers" || route.view === "jobs" ? route.view : "databases";
  useLayoutContentType("table");

  const q = useQuery({
    queryKey: ["glue-overview", activeRegion],
    queryFn: () => fetchGlueOverview(activeRegion),
  });
  const iamQ = useQuery({
    queryKey: ["iam-roles"],
    queryFn: () => apiGet<{ roles?: Array<{ arn: string; name: string }> }>("/api/console/iam/overview"),
  });

  const databases = q.data?.databases ?? [];
  const tables = q.data?.tables ?? [];
  const crawlers = q.data?.crawlers ?? [];
  const jobs = q.data?.jobs ?? [];
  const roles = iamQ.data?.roles ?? [];
  const [busy, setBusy] = useState(false);
  const [confirmDel, setConfirmDel] = useState<{
    title: string;
    resourceType: string;
    name: string;
    run: () => Promise<void>;
  } | null>(null);

  const dbColumns = useMemo<AwsColumnDef<GlueDatabase>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, sortValue: (d) => d.Name, cell: (d) => <ResourceLabel type="glue-database" name={d.Name} /> },
      { id: "desc", header: "Description", sortValue: (d) => d.Description || "", cell: (d) => d.Description || "—" },
      { id: "loc", header: "Location", sortValue: (d) => d.LocationUri || "", cell: (d) => d.LocationUri || "—" },
      { id: "actions", header: "Actions", cell: (d) => <Button variant="inline-link" disabled={busy} onClick={() => setConfirmDel({ title: "Delete database", resourceType: "database", name: d.Name, run: () => handleDeleteDb(d) })}>Delete</Button> },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [busy, activeRegion],
  );
  const tblColumns = useMemo<AwsColumnDef<GlueTable>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, sortValue: (t) => t.Name, cell: (t) => <Link href={`#glue/tables/${encodeURIComponent(t.DatabaseName + "." + t.Name)}`} onFollow={(e) => { e.preventDefault(); setSelectedTableKey(`${t.DatabaseName}.${t.Name}`); setPanelOpenNonce((n) => n + 1); }}><ResourceLabel type="glue-table" name={t.Name} /></Link> },
      { id: "db", header: "Database", sortValue: (t) => t.DatabaseName, cell: (t) => t.DatabaseName },
      { id: "cols", header: "Columns", sortValue: (t) => t.StorageDescriptor?.Columns?.length ?? 0, cell: (t) => t.StorageDescriptor?.Columns?.length ?? 0 },
      { id: "loc", header: "Location", sortValue: (t) => t.StorageDescriptor?.Location || "", cell: (t) => t.StorageDescriptor?.Location || "—" },
      { id: "actions", header: "Actions", cell: (t) => <Button variant="inline-link" disabled={busy} onClick={() => setConfirmDel({ title: "Delete table", resourceType: "table", name: `${t.DatabaseName}.${t.Name}`, run: () => handleDeleteTable(t) })}>Delete</Button> },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [busy, activeRegion],
  );
  const crwColumns = useMemo<AwsColumnDef<GlueCrawler>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, sortValue: (c) => c.Name, cell: (c) => <ResourceLabel type="glue-crawler" name={c.Name} /> },
      { id: "db", header: "Database", sortValue: (c) => c.DatabaseName || "", cell: (c) => c.DatabaseName || "—" },
      { id: "state", header: "Status", sortValue: (c) => c.State || "READY", cell: (c) => <StatusIndicator type={c.State === "RUNNING" ? "in-progress" : "success"}>{c.State || "READY"}</StatusIndicator> },
      { id: "role", header: "IAM role", sortValue: (c) => c.Role || "", cell: (c) => <AwsCopyableValue value={c.Role} copyLabel="IAM role ARN" /> },
      { id: "actions", header: "Actions", cell: (c) => <SpaceBetween direction="horizontal" size="xs"><Button variant="inline-link" disabled={busy} onClick={() => handleStartCrawler(c)}>Run</Button><Button variant="inline-link" disabled={busy} onClick={() => setConfirmDel({ title: "Delete crawler", resourceType: "crawler", name: c.Name, run: () => handleDeleteCrawler(c) })}>Delete</Button></SpaceBetween> },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [busy, activeRegion],
  );
  const jobColumns = useMemo<AwsColumnDef<GlueJob>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, sortValue: (j) => j.Name, cell: (j) => <ResourceLabel type="glue-job" name={j.Name} /> },
      { id: "role", header: "IAM role", sortValue: (j) => j.Role || "", cell: (j) => <AwsCopyableValue value={j.Role} copyLabel="IAM role ARN" /> },
      { id: "script", header: "Script location", sortValue: (j) => j.Command?.ScriptLocation || "", cell: (j) => j.Command?.ScriptLocation || "—" },
      {
        id: "actions",
        header: "Actions",
        cell: (j) => (
          <SpaceBetween direction="horizontal" size="xs">
            <Button variant="inline-link" disabled={busy} onClick={() => void handleRunJob(j)}>Run</Button>
            <Button variant="inline-link" disabled={busy} onClick={() => void handleJobRuns(j)}>Runs</Button>
            <Button variant="inline-link" disabled={busy} onClick={() => setConfirmDel({ title: "Delete ETL job", resourceType: "ETL job", name: j.Name, run: () => handleDeleteJob(j) })}>Delete</Button>
          </SpaceBetween>
        ),
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [busy, activeRegion],
  );
  const dbCol = useAwsCollection<GlueDatabase>({
    items: databases,
    columnDefinitions: dbColumns,
    trackBy: (d) => d.Name,
    storageKey: "glue.databases",
    filterMode: "property",
    filteringPlaceholder: "Filter databases",
    filteringProperties: [{ key: "name", propertyLabel: "Name", getValue: (d) => d.Name }, { key: "description", propertyLabel: "Description", getValue: (d) => d.Description }],
    resetKey: `${activeRegion}-${view}`,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No databases",
    emptySubtitle: "No Glue databases found.",
    tableLabel: "Glue databases",
  });
  const tblCol = useAwsCollection<GlueTable>({
    items: tables,
    columnDefinitions: tblColumns,
    trackBy: (t) => `${t.DatabaseName}.${t.Name}`,
    storageKey: "glue.tables",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter tables",
    filteringProperties: [{ key: "name", propertyLabel: "Name", getValue: (t) => t.Name }, { key: "database", propertyLabel: "Database", getValue: (t) => t.DatabaseName }],
    resetKey: `${activeRegion}-${view}`,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No tables",
    emptySubtitle: "No Glue tables found.",
    tableLabel: "Glue tables",
  });
  const crwCol = useAwsCollection<GlueCrawler>({
    items: crawlers,
    columnDefinitions: crwColumns,
    trackBy: (c) => c.Name,
    storageKey: "glue.crawlers",
    filterMode: "property",
    filteringPlaceholder: "Filter crawlers",
    filteringProperties: [{ key: "name", propertyLabel: "Name", getValue: (c) => c.Name }, { key: "database", propertyLabel: "Database", getValue: (c) => c.DatabaseName }, { key: "state", propertyLabel: "Status", getValue: (c) => c.State }],
    resetKey: `${activeRegion}-${view}`,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No crawlers",
    emptySubtitle: "No Glue crawlers found.",
    tableLabel: "Glue crawlers",
  });
  const jobCol = useAwsCollection<GlueJob>({
    items: jobs,
    columnDefinitions: jobColumns,
    trackBy: (j) => j.Name,
    storageKey: "glue.jobs",
    filterMode: "property",
    filteringPlaceholder: "Filter jobs",
    filteringProperties: [{ key: "name", propertyLabel: "Name", getValue: (j) => j.Name }, { key: "description", propertyLabel: "Description", getValue: (j) => j.Description }],
    resetKey: `${activeRegion}-${view}`,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No jobs",
    emptySubtitle: "No Glue ETL jobs found.",
    tableLabel: "Glue ETL jobs",
  });

  const [selectedTableKey, setSelectedTableKey] = useState<string | null>(null);
  const [panelOpenNonce, setPanelOpenNonce] = useState(0);
  const splitOpenRef = useRef(splitPanelOpen);
  splitOpenRef.current = splitPanelOpen;

  // Modals
  const [dbOpen, setDbOpen] = useState(false);
  const [dbName, setDbName] = useState("");
  const [dbDesc, setDbDesc] = useState("");

  const [tblOpen, setTblOpen] = useState(false);
  const [tblDb, setTblDb] = useState("");
  const [tblName, setTblName] = useState("");
  const [tblLoc, setTblLoc] = useState("s3://");
  const [tblCols, setTblCols] = useState("id:string, ts:bigint, payload:string");

  const [crwOpen, setCrwOpen] = useState(false);
  const [crwName, setCrwName] = useState("");
  const [crwRole, setCrwRole] = useState("");
  const [crwDb, setCrwDb] = useState("");
  const [crwPath, setCrwPath] = useState("s3://");

  const [jobOpen, setJobOpen] = useState(false);
  const [jobName, setJobName] = useState("");
  const [jobRole, setJobRole] = useState("");
  const [jobScript, setJobScript] = useState("s3://");

  const refresh = () => qc.invalidateQueries({ queryKey: ["glue-overview"] });

  const selectedTable: GlueTable | undefined =
    view === "tables" && selectedTableKey
      ? tables.find((t) => `${t.DatabaseName}.${t.Name}` === selectedTableKey)
      : undefined;

  useEffect(() => {
    if (!selectedTable) {
      clearSplitPanel();
      return;
    }
    const cols = selectedTable.StorageDescriptor?.Columns ?? [];
    setSplitPanel({
      header: `${selectedTable.DatabaseName}.${selectedTable.Name}`,
      open: splitOpenRef.current || panelOpenNonce > 0,
      content: (
        <SpaceBetween size="m">
          <KeyValuePairs
            columns={3}
            items={[
              { label: "Database", value: selectedTable.DatabaseName },
              { label: "Table", value: selectedTable.Name },
              { label: "S3 location", value: selectedTable.StorageDescriptor?.Location || "—" },
            ]}
          />
          <Table
            header={<Header counter={`(${cols.length})`}>Schema columns</Header>}
            variant="embedded"
            items={cols}
            columnDefinitions={[
              { id: "name", header: "Column name", cell: (c) => c.Name },
              { id: "type", header: "Data type", cell: (c) => c.Type },
              { id: "comment", header: "Comment", cell: (c) => c.Comment || "—" },
            ]}
            empty={<Box color="text-body-secondary">No columns defined.</Box>}
          />
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedTableKey, tables, panelOpenNonce, activeRegion, view]);

  const errors = Object.entries(q.data?.errors ?? {});

  const handleCreateDb = async () => {
    setBusy(true);
    try {
      await awsJson("glue", "AWSGlue", "CreateDatabase", {
        DatabaseInput: { Name: dbName.trim(), Description: dbDesc.trim() || undefined },
      }, "1.1", activeRegion);
      notifySuccess(`Created database ${dbName.trim()}`);
      setDbOpen(false);
      await refresh();
    } catch (e) {
      notifyError("CreateDatabase failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleDeleteDb = async (d: GlueDatabase) => {
    setBusy(true);
    try {
      await awsJson("glue", "AWSGlue", "DeleteDatabase", { Name: d.Name }, "1.1", activeRegion);
      notifySuccess(`Deleted database ${d.Name}`);
      await refresh();
    } catch (e) {
      notifyError("DeleteDatabase failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleCreateTable = async () => {
    setBusy(true);
    try {
      const cols = parseColumns(tblCols);
      await awsJson("glue", "AWSGlue", "CreateTable", {
        DatabaseName: tblDb.trim(),
        TableInput: {
          Name: tblName.trim(),
          StorageDescriptor: {
            Columns: cols,
            Location: tblLoc.trim() || undefined,
          },
        },
      }, "1.1", activeRegion);
      notifySuccess(`Created table ${tblDb.trim()}.${tblName.trim()}`);
      setTblOpen(false);
      await refresh();
    } catch (e) {
      notifyError("CreateTable failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleDeleteTable = async (t: GlueTable) => {
    setBusy(true);
    try {
      await awsJson("glue", "AWSGlue", "DeleteTable", {
        DatabaseName: t.DatabaseName,
        Name: t.Name,
      }, "1.1", activeRegion);
      notifySuccess(`Deleted table ${t.DatabaseName}.${t.Name}`);
      if (selectedTableKey === `${t.DatabaseName}.${t.Name}`) setSelectedTableKey(null);
      await refresh();
    } catch (e) {
      notifyError("DeleteTable failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleCreateCrawler = async () => {
    setBusy(true);
    try {
      await awsJson("glue", "AWSGlue", "CreateCrawler", {
        Name: crwName.trim(),
        Role: crwRole,
        DatabaseName: crwDb.trim(),
        Targets: { S3Targets: [{ Path: crwPath.trim() }] },
      }, "1.1", activeRegion);
      notifySuccess(`Created crawler ${crwName.trim()}`);
      setCrwOpen(false);
      await refresh();
    } catch (e) {
      notifyError("CreateCrawler failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleStartCrawler = async (c: GlueCrawler) => {
    setBusy(true);
    try {
      await awsJson("glue", "AWSGlue", "StartCrawler", { Name: c.Name }, "1.1", activeRegion);
      notifySuccess(`Started crawler ${c.Name}`);
      await refresh();
    } catch (e) {
      notifyError("StartCrawler failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleDeleteCrawler = async (c: GlueCrawler) => {
    setBusy(true);
    try {
      await awsJson("glue", "AWSGlue", "DeleteCrawler", { Name: c.Name }, "1.1", activeRegion);
      notifySuccess(`Deleted crawler ${c.Name}`);
      await refresh();
    } catch (e) {
      notifyError("DeleteCrawler failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleCreateJob = async () => {
    setBusy(true);
    try {
      await awsJson("glue", "AWSGlue", "CreateJob", {
        Name: jobName.trim(),
        Role: jobRole,
        Command: { Name: "glueetl", ScriptLocation: jobScript.trim(), PythonVersion: "3" },
      }, "1.1", activeRegion);
      notifySuccess(`Created ETL job ${jobName.trim()}`);
      setJobOpen(false);
      await refresh();
    } catch (e) {
      notifyError("CreateJob failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleRunJob = async (j: GlueJob) => {
    setBusy(true);
    try {
      const res = await awsJson<{ JobRunId?: string }>("glue", "AWSGlue", "StartJobRun", { JobName: j.Name }, "1.1", activeRegion);
      notifySuccess(`Started job run ${res.JobRunId || j.Name}`);
      await handleJobRuns(j);
    } catch (e) {
      notifyError("StartJobRun failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleJobRuns = async (j: GlueJob) => {
    try {
      const res = await awsJson<{ JobRuns?: Array<{ Id?: string; JobRunState?: string; ExecutionTime?: number; ErrorMessage?: string }> }>("glue", "AWSGlue", "GetJobRuns", { JobName: j.Name }, "1.1", activeRegion);
      const runs = res.JobRuns ?? [];
      setSplitPanel({
        header: `Job runs: ${j.Name}`,
        open: true,
        content: runs.length === 0 ? (
          <Box color="text-body-secondary">No runs recorded for this job yet.</Box>
        ) : (
          <Table
            variant="embedded"
            items={runs}
            columnDefinitions={[
              { id: "id", header: "Run ID", cell: (r) => <span className="aws-mono">{r.Id || "—"}</span> },
              { id: "state", header: "State", cell: (r) => <StatusIndicator type={r.JobRunState === "SUCCEEDED" ? "success" : r.JobRunState === "FAILED" ? "error" : "in-progress"}>{r.JobRunState || "—"}</StatusIndicator> },
              { id: "dur", header: "Duration (s)", cell: (r) => String(r.ExecutionTime ?? 0) },
              { id: "err", header: "Message", cell: (r) => r.ErrorMessage || "—" },
            ]}
          />
        ),
      });
    } catch (e) {
      notifyError("GetJobRuns failed", (e as Error).message);
    }
  };

  const handleDeleteJob = async (j: GlueJob) => {
    setBusy(true);
    try {
      await awsJson("glue", "AWSGlue", "DeleteJob", { JobName: j.Name }, "1.1", activeRegion);
      notifySuccess(`Deleted ETL job ${j.Name}`);
      await refresh();
    } catch (e) {
      notifyError("DeleteJob failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  if (dbOpen) {
    return (
      <AwsCreatePage
        title="Create database"
        description="Create a logical database in the AWS Glue Data Catalog."
        service="glue"
        view="databases"
        iconId="glue"
        submitLabel="Create database"
        loading={busy}
        submitDisabled={!dbName.trim()}
        onCancel={() => setDbOpen(false)}
        onSubmit={() => void handleCreateDb()}
      >
        <Container header={<Header variant="h2">Database details</Header>}>
          <SpaceBetween size="m">
            <FormField label="Database name">
              <Input value={dbName} onChange={({ detail }) => setDbName(detail.value)} placeholder="analytics_db" />
            </FormField>
            <FormField label="Description">
              <Input value={dbDesc} onChange={({ detail }) => setDbDesc(detail.value)} />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }
  if (tblOpen) {
    return (
      <AwsCreatePage
        title="Create table"
        description="Define table metadata, schema columns, and S3 storage location."
        service="glue"
        view="tables"
        iconId="glue"
        submitLabel="Create table"
        loading={busy}
        submitDisabled={!tblDb.trim() || !tblName.trim()}
        onCancel={() => setTblOpen(false)}
        onSubmit={() => void handleCreateTable()}
      >
        <Container header={<Header variant="h2">Table properties</Header>}>
          <SpaceBetween size="m">
            <FormField label="Database">
              <Select
                selectedOption={tblDb ? { value: tblDb, label: tblDb } : null}
                onChange={({ detail }) => setTblDb(detail.selectedOption.value || "")}
                options={databases.map((d) => ({ value: d.Name, label: d.Name }))}
                placeholder="Select database"
              />
            </FormField>
            <FormField label="Table name">
              <Input value={tblName} onChange={({ detail }) => setTblName(detail.value)} placeholder="events" />
            </FormField>
            <FormField label="S3 location">
              <Input value={tblLoc} onChange={({ detail }) => setTblLoc(detail.value)} placeholder="s3://my-bucket/events/" />
            </FormField>
            <FormField label="Columns (name:type comma-separated or JSON array)">
              <Textarea value={tblCols} onChange={({ detail }) => setTblCols(detail.value)} rows={4} />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }
  if (crwOpen) {
    return (
      <AwsCreatePage
        title="Create crawler"
        description="Configure a Glue crawler to infer schemas and populate the Data Catalog."
        service="glue"
        view="crawlers"
        iconId="glue"
        submitLabel="Create crawler"
        loading={busy}
        submitDisabled={!crwName.trim() || !crwRole || !crwDb || !crwPath.trim()}
        onCancel={() => setCrwOpen(false)}
        onSubmit={() => void handleCreateCrawler()}
      >
        <Container header={<Header variant="h2">Crawler configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="Crawler name">
              <Input value={crwName} onChange={({ detail }) => setCrwName(detail.value)} placeholder="events-crawler" />
            </FormField>
            <FormField label="IAM role">
              <Select
                selectedOption={crwRole ? { value: crwRole, label: crwRole } : null}
                onChange={({ detail }) => setCrwRole(detail.selectedOption.value || "")}
                options={roles.map((r) => ({ value: r.arn, label: `${r.name} (${r.arn})` }))}
                placeholder="Select IAM role"
              />
            </FormField>
            <FormField label="Target database">
              <Select
                selectedOption={crwDb ? { value: crwDb, label: crwDb } : null}
                onChange={({ detail }) => setCrwDb(detail.selectedOption.value || "")}
                options={databases.map((d) => ({ value: d.Name, label: d.Name }))}
                placeholder="Select database"
              />
            </FormField>
            <FormField label="S3 target path">
              <Input value={crwPath} onChange={({ detail }) => setCrwPath(detail.value)} placeholder="s3://my-bucket/events/" />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }
  if (jobOpen) {
    return (
      <AwsCreatePage
        title="Create ETL job"
        description="Configure an AWS Glue Spark or Python ETL job."
        service="glue"
        view="jobs"
        iconId="glue"
        submitLabel="Create job"
        loading={busy}
        submitDisabled={!jobName.trim() || !jobRole || !jobScript.trim()}
        onCancel={() => setJobOpen(false)}
        onSubmit={() => void handleCreateJob()}
      >
        <Container header={<Header variant="h2">Job details</Header>}>
          <SpaceBetween size="m">
            <FormField label="Job name">
              <Input value={jobName} onChange={({ detail }) => setJobName(detail.value)} placeholder="etl-job" />
            </FormField>
            <FormField label="IAM role">
              <Select
                selectedOption={jobRole ? { value: jobRole, label: jobRole } : null}
                onChange={({ detail }) => setJobRole(detail.selectedOption.value || "")}
                options={roles.map((r) => ({ value: r.arn, label: `${r.name} (${r.arn})` }))}
                placeholder="Select IAM role"
              />
            </FormField>
            <FormField label="Script location (S3)">
              <Input value={jobScript} onChange={({ detail }) => setJobScript(detail.value)} placeholder="s3://my-bucket/job.py" />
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
        info={<AwsInfoLink service="glue" view={view} />}
        description="Serverless Data Catalog, crawlers, and ETL jobs"
        actions={<Button iconName="refresh" onClick={() => refresh()}>Refresh</Button>}
      >
        AWS Glue
      </Header>

      {q.data?.truncated && (
        <Alert type="warning">Results were truncated (max 20 databases scanned for tables).</Alert>
      )}
      {errors.length > 0 && (
        <Alert type="warning" header="Some Glue API calls returned errors">
          {errors.map(([k, v]) => (
            <div key={k}>
              <strong>{k}:</strong> {v}
            </div>
          ))}
        </Alert>
      )}

      {view === "databases" && (
        <Table
          {...dbCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              counter={dbCol.headerCounter}
              actions={<Button variant="primary" onClick={() => { setDbName(""); setDbDesc(""); setDbOpen(true); }}>Add database</Button>}
            >
              Databases
            </Header>
          }
        />
      )}

      {view === "tables" && (
        <Table
          {...tblCol.tableProps}
          stickyHeader={false}
          selectedItems={selectedTable ? [selectedTable] : []}
          onSelectionChange={({ detail }) => {
            const t = detail.selectedItems[0];
            setSelectedTableKey(t ? `${t.DatabaseName}.${t.Name}` : null);
            if (t) setPanelOpenNonce((n) => n + 1);
          }}
          header={
            <Header
              counter={tblCol.headerCounter}
              actions={<Button variant="primary" onClick={() => { setTblDb(databases[0]?.Name ?? ""); setTblName(""); setTblLoc("s3://"); setTblCols("id:string, ts:bigint, payload:string"); setTblOpen(true); }}>Add table</Button>}
            >
              Tables
            </Header>
          }
        />
      )}

      {view === "crawlers" && (
        <Table
          {...crwCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              counter={crwCol.headerCounter}
              actions={<Button variant="primary" onClick={() => { setCrwName(""); setCrwRole(roles[0]?.arn ?? ""); setCrwDb(databases[0]?.Name ?? ""); setCrwPath("s3://"); setCrwOpen(true); }}>Create crawler</Button>}
            >
              Crawlers
            </Header>
          }
        />
      )}

      {view === "jobs" && (
        <Table
          {...jobCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              counter={jobCol.headerCounter}
              actions={<Button variant="primary" onClick={() => { setJobName(""); setJobRole(roles[0]?.arn ?? ""); setJobScript("s3://"); setJobOpen(true); }}>Create job</Button>}
            >
              ETL jobs
            </Header>
          }
        />
      )}

      <AwsConfirmDeleteModal
        visible={confirmDel !== null}
        title={confirmDel?.title ?? "Delete resource"}
        resourceType={confirmDel?.resourceType ?? "resource"}
        resourceNames={confirmDel ? [confirmDel.name] : []}
        loading={busy}
        onDismiss={() => setConfirmDel(null)}
        onConfirm={() => {
          if (!confirmDel) return;
          const fn = confirmDel.run;
          setConfirmDel(null);
          void fn();
        }}
      />
    </SpaceBetween>
  );
}
