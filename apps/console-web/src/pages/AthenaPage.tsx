import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ColumnLayout from "@cloudscape-design/components/column-layout";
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
  fetchAthenaOverview,
  fetchAthenaResults,
  fetchGlueOverview,
  type AthenaNamedQuery,
  type AthenaQueryExecution,
  type AthenaResultsResp,
  type AthenaWorkGroup,
} from "../api";
import { awsJson, extractXmlAll } from "../awsClient";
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

function stateType(state?: string): "success" | "error" | "in-progress" | "pending" {
  if (state === "SUCCEEDED") return "success";
  if (state === "FAILED" || state === "CANCELLED") return "error";
  if (state === "RUNNING" || state === "QUEUED") return "in-progress";
  return "pending";
}

export function AthenaPage() {
  const { route, navigate, activeRegion, setSplitPanel, clearSplitPanel, splitPanelOpen } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view =
    route.view === "saved-queries" || route.view === "history" || route.view === "workgroups"
      ? route.view
      : "editor";
  useLayoutContentType(view === "editor" ? "default" : "table");

  const q = useQuery({
    queryKey: ["athena-overview", activeRegion],
    queryFn: () => fetchAthenaOverview(undefined, activeRegion),
  });
  const glueQ = useQuery({
    queryKey: ["glue-overview", activeRegion],
    queryFn: () => fetchGlueOverview(activeRegion),
  });
  const s3Q = useQuery({
    queryKey: ["s3-buckets"],
    queryFn: () => apiGet<{ xml: string }>("/api/console/s3/buckets"),
  });

  const workGroups = q.data?.work_groups ?? [];
  const namedQueries = q.data?.named_queries ?? [];
  const executions = q.data?.query_executions ?? [];
  const databases = glueQ.data?.databases ?? [];
  const buckets = s3Q.data?.xml ? extractXmlAll(s3Q.data.xml, "Name") : [];

  // Query Editor state
  const [workGroup, setWorkGroup] = useState("primary");
  const [database, setDatabase] = useState("");
  const glueTablesQ = useQuery({
    queryKey: ["glue-tables", activeRegion, database],
    queryFn: () => awsJson<{ TableList?: Array<{ Name?: string }> }>("glue", "AWSGlue", "GetTables", { DatabaseName: database }, "1.1", activeRegion),
    enabled: view === "editor" && !!database,
  });
  const glueTables = glueTablesQ.data?.TableList ?? [];
  const [outputLoc, setOutputLoc] = useState("");
  const outputDirtyRef = useRef(false);
  const [sql, setSql] = useState("SELECT 1 AS ok");
  const [running, setRunning] = useState(false);
  const [resultResp, setResultResp] = useState<AthenaResultsResp | null>(null);

  // Save named query modal
  const [saveOpen, setSaveOpen] = useState(false);
  const [saveName, setSaveName] = useState("");
  const [saveDesc, setSaveDesc] = useState("");

  // Create workgroup modal
  const [wgOpen, setWgOpen] = useState(false);
  const [wgName, setWgName] = useState("");
  const [wgOut, setWgOut] = useState("");
  const [busy, setBusy] = useState(false);
  const [confirmDel, setConfirmDel] = useState<{
    title: string;
    resourceType: string;
    name: string;
    run: () => Promise<void>;
  } | null>(null);

  // History SplitPanel
  const [selectedExecId, setSelectedExecId] = useState<string | null>(null);
  const [panelOpenNonce, setPanelOpenNonce] = useState(0);
  const splitOpenRef = useRef(splitPanelOpen);
  splitOpenRef.current = splitPanelOpen;

  useEffect(() => {
    if (outputDirtyRef.current) return;
    const wgObj = workGroups.find((w) => w.Name === workGroup);
    const wgLoc = wgObj?.Configuration?.ResultConfiguration?.OutputLocation;
    if (wgLoc) setOutputLoc(wgLoc);
    else if (buckets.length > 0 && !outputLoc) setOutputLoc(`s3://${buckets[0]}/athena-results/`);
  }, [workGroups, workGroup, buckets, outputLoc]);

  const nqColumns = useMemo<AwsColumnDef<AthenaNamedQuery>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, sortValue: (n) => n.Name, cell: (n) => <ResourceLabel type="athena-query" name={n.Name} /> },
      { id: "db", header: "Database", sortValue: (n) => n.Database || "", cell: (n) => n.Database || "—" },
      { id: "wg", header: "Workgroup", sortValue: (n) => n.WorkGroup || "primary", cell: (n) => n.WorkGroup || "primary" },
      { id: "sql", header: "Query", cell: (n) => n.QueryString.slice(0, 80) },
      {
        id: "actions",
        header: "Actions",
        cell: (n) => (
          <SpaceBetween direction="horizontal" size="xs">
            <Button variant="inline-link" onClick={() => { setSql(n.QueryString); if (n.Database) setDatabase(n.Database); if (n.WorkGroup) setWorkGroup(n.WorkGroup); navigate("athena", "editor"); }}>Open in editor</Button>
            <Button variant="inline-link" disabled={busy} onClick={() => setConfirmDel({ title: "Delete saved query", resourceType: "saved query", name: n.Name, run: () => handleDeleteNamedQuery(n) })}>Delete</Button>
          </SpaceBetween>
        ),
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [busy, activeRegion, navigate],
  );
  const exColumns = useMemo<AwsColumnDef<AthenaQueryExecution>[]>(
    () => [
      {
        id: "id",
        header: "Execution ID",
        alwaysVisible: true,
        sortValue: (e) => e.QueryExecutionId,
        cell: (e) => (
          <ResourceLabel type="athena-query">
            <AwsCopyableValue value={e.QueryExecutionId} copyLabel="Execution ID" href={`#athena/history/${encodeURIComponent(e.QueryExecutionId)}`} onFollow={() => { setSelectedExecId(e.QueryExecutionId); setPanelOpenNonce((n) => n + 1); }}>
              {e.QueryExecutionId.slice(0, 13)}
            </AwsCopyableValue>
          </ResourceLabel>
        ),
      },
      { id: "state", header: "Status", sortValue: (e) => e.Status?.State || "UNKNOWN", cell: (e) => <StatusIndicator type={stateType(e.Status?.State)}>{e.Status?.State || "UNKNOWN"}</StatusIndicator> },
      { id: "wg", header: "Workgroup", sortValue: (e) => e.WorkGroup || "primary", cell: (e) => e.WorkGroup || "primary" },
      { id: "query", header: "Query", cell: (e) => (e.Query || "").slice(0, 80) },
    ],
    [],
  );
  const wgColumns = useMemo<AwsColumnDef<AthenaWorkGroup>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, sortValue: (w) => w.Name, cell: (w) => <ResourceLabel type="athena-workgroup" name={w.Name} /> },
      { id: "state", header: "State", sortValue: (w) => w.State || "ENABLED", cell: (w) => <StatusIndicator type={w.State === "ENABLED" ? "success" : "stopped"}>{w.State || "ENABLED"}</StatusIndicator> },
      { id: "engine", header: "Engine", sortValue: (w) => w.EngineVersion?.EffectiveEngineVersion || "AUTO", cell: (w) => w.EngineVersion?.EffectiveEngineVersion || "AUTO" },
      { id: "out", header: "Output location", sortValue: (w) => w.Configuration?.ResultConfiguration?.OutputLocation || "", cell: (w) => w.Configuration?.ResultConfiguration?.OutputLocation || "—" },
      {
        id: "actions",
        header: "Actions",
        cell: (w) =>
          w.Name === "primary" ? (
            "—"
          ) : (
            <Button variant="inline-link" disabled={busy} onClick={() => setConfirmDel({ title: "Delete workgroup", resourceType: "workgroup", name: w.Name, run: () => handleDeleteWG(w) })}>
              Delete
            </Button>
          ),
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [busy, activeRegion],
  );
  const nqCol = useAwsCollection<AthenaNamedQuery>({
    items: namedQueries,
    columnDefinitions: nqColumns,
    trackBy: (n) => n.NamedQueryId || n.Name,
    storageKey: "athena.saved-queries",
    filterMode: "property",
    filteringPlaceholder: "Filter saved queries",
    filteringProperties: [{ key: "name", propertyLabel: "Name", getValue: (n) => n.Name }, { key: "database", propertyLabel: "Database", getValue: (n) => n.Database }],
    resetKey: `${activeRegion}-${view}`,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No saved queries",
    emptySubtitle: "No saved queries.",
    tableLabel: "Athena saved queries",
  });
  const exCol = useAwsCollection<AthenaQueryExecution>({
    items: executions,
    columnDefinitions: exColumns,
    trackBy: (e) => e.QueryExecutionId,
    storageKey: "athena.history",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter query history",
    filteringProperties: [{ key: "id", propertyLabel: "Execution ID", getValue: (e) => e.QueryExecutionId }, { key: "status", propertyLabel: "Status", getValue: (e) => e.Status?.State }, { key: "workgroup", propertyLabel: "Workgroup", getValue: (e) => e.WorkGroup }],
    resetKey: `${activeRegion}-${view}`,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No query executions",
    emptySubtitle: "No query executions yet.",
    tableLabel: "Athena query history",
  });
  const wgCol = useAwsCollection<AthenaWorkGroup>({
    items: workGroups,
    columnDefinitions: wgColumns,
    trackBy: (w) => w.Name,
    storageKey: "athena.workgroups",
    filterMode: "property",
    filteringPlaceholder: "Filter workgroups",
    filteringProperties: [{ key: "name", propertyLabel: "Name", getValue: (w) => w.Name }, { key: "state", propertyLabel: "State", getValue: (w) => w.State || "ENABLED" }],
    resetKey: `${activeRegion}-${view}`,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No workgroups",
    emptySubtitle: "No workgroups found.",
    tableLabel: "Athena workgroups",
  });

  const refresh = () => qc.invalidateQueries({ queryKey: ["athena-overview"] });

  const selectedExec: AthenaQueryExecution | undefined =
    view === "history" && selectedExecId
      ? executions.find((e) => e.QueryExecutionId === selectedExecId)
      : undefined;

  useEffect(() => {
    if (!selectedExec) {
      clearSplitPanel();
      return;
    }
    setSplitPanel({
      header: `Execution ${selectedExec.QueryExecutionId.slice(0, 12)}`,
      open: splitOpenRef.current || panelOpenNonce > 0,
      content: (
        <SpaceBetween size="m">
          <KeyValuePairs
            columns={3}
            items={[
              { label: "Status", value: <StatusIndicator type={stateType(selectedExec.Status?.State)}>{selectedExec.Status?.State || "UNKNOWN"}</StatusIndicator> },
              { label: "Workgroup", value: selectedExec.WorkGroup || "primary" },
              { label: "Database", value: selectedExec.QueryExecutionContext?.Database || "—" },
              { label: "Output location", value: selectedExec.ResultConfiguration?.OutputLocation || "—" },
              { label: "Data scanned", value: `${selectedExec.Statistics?.DataScannedInBytes ?? 0} bytes` },
              { label: "Run time", value: `${selectedExec.Statistics?.EngineExecutionTimeInMillis ?? 0} ms` },
            ]}
          />
          <Box variant="code">
            <pre style={{ margin: 0, whiteSpace: "pre-wrap" }}>{selectedExec.Query || ""}</pre>
          </Box>
          <SpaceBetween direction="horizontal" size="xs">
            <Button
              onClick={async () => {
                try {
                  const res = await fetchAthenaResults(selectedExec.QueryExecutionId, activeRegion);
                  setResultResp(res);
                  setSql(selectedExec.Query ?? "");
                  navigate("athena", "editor");
                } catch (e) {
                  notifyError("Failed to load results", (e as Error).message);
                }
              }}
            >
              Load query &amp; results in editor
            </Button>
            {(selectedExec.Status?.State === "RUNNING" || selectedExec.Status?.State === "QUEUED") && (
              <Button
                onClick={async () => {
                  try {
                    await awsJson("athena", "AmazonAthena", "StopQueryExecution", { QueryExecutionId: selectedExec.QueryExecutionId }, "1.1", activeRegion);
                    notifySuccess("Cancelled query execution");
                    void refresh();
                  } catch (e) {
                    notifyError("Cancel query failed", (e as Error).message);
                  }
                }}
              >
                Cancel query
              </Button>
            )}
          </SpaceBetween>
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedExecId, executions, panelOpenNonce, activeRegion, view]);

  const handleRunQuery = async () => {
    if (!sql.trim()) return;
    setRunning(true);
    try {
      const payload: Record<string, unknown> = {
        QueryString: sql.trim(),
        WorkGroup: workGroup || "primary",
      };
      if (database) payload.QueryExecutionContext = { Database: database };
      if (outputLoc.trim()) payload.ResultConfiguration = { OutputLocation: outputLoc.trim() };

      const startRes = await awsJson<{ QueryExecutionId: string }>(
        "athena",
        "AmazonAthena",
        "StartQueryExecution",
        payload,
        "1.1",
        activeRegion,
      );
      const qid = startRes.QueryExecutionId;
      for (let i = 0; i < 10; i++) {
        const execRes = await awsJson<{ QueryExecution?: AthenaQueryExecution }>(
          "athena",
          "AmazonAthena",
          "GetQueryExecution",
          { QueryExecutionId: qid },
          "1.1",
          activeRegion,
        );
        const st = execRes.QueryExecution?.Status?.State;
        if (st === "SUCCEEDED" || st === "FAILED" || st === "CANCELLED") break;
        await new Promise((r) => setTimeout(r, 300));
      }
      const res = await fetchAthenaResults(qid, activeRegion);
      setResultResp(res);
      await refresh();
      const hasErrs = res.errors && Object.keys(res.errors).length > 0;
      if (res.execution?.Status?.State === "FAILED") {
        notifyError("Query failed", res.execution.Status.StateChangeReason || "See details");
      } else if (!hasErrs) {
        notifySuccess(`Query ${res.execution?.Status?.State || "completed"}`);
      }
    } catch (e) {
      notifyError("Query execution failed", (e as Error).message);
    } finally {
      setRunning(false);
    }
  };

  const handleSaveQuery = async () => {
    setBusy(true);
    try {
      await awsJson("athena", "AmazonAthena", "CreateNamedQuery", {
        Name: saveName.trim(),
        Database: database || databases[0]?.Name || "default",
        QueryString: sql.trim(),
        Description: saveDesc.trim() || undefined,
        WorkGroup: workGroup || "primary",
      }, "1.1", activeRegion);
      notifySuccess(`Saved query ${saveName.trim()}`);
      setSaveOpen(false);
      await refresh();
    } catch (e) {
      notifyError("CreateNamedQuery failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleDeleteNamedQuery = async (nq: AthenaNamedQuery) => {
    setBusy(true);
    try {
      await awsJson("athena", "AmazonAthena", "DeleteNamedQuery", { NamedQueryId: nq.NamedQueryId }, "1.1", activeRegion);
      notifySuccess(`Deleted saved query ${nq.Name}`);
      await refresh();
    } catch (e) {
      notifyError("DeleteNamedQuery failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleCreateWG = async () => {
    setBusy(true);
    try {
      const cfg: Record<string, unknown> = {};
      if (wgOut.trim()) cfg.ResultConfiguration = { OutputLocation: wgOut.trim() };
      await awsJson("athena", "AmazonAthena", "CreateWorkGroup", {
        Name: wgName.trim(),
        Configuration: cfg,
      }, "1.1", activeRegion);
      notifySuccess(`Created workgroup ${wgName.trim()}`);
      setWgOpen(false);
      await refresh();
    } catch (e) {
      notifyError("CreateWorkGroup failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleDeleteWG = async (w: AthenaWorkGroup) => {
    setBusy(true);
    try {
      await awsJson("athena", "AmazonAthena", "DeleteWorkGroup", { WorkGroup: w.Name, RecursiveDeleteOption: true }, "1.1", activeRegion);
      notifySuccess(`Deleted workgroup ${w.Name}`);
      await refresh();
    } catch (e) {
      notifyError("DeleteWorkGroup failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const errors = Object.entries(q.data?.errors ?? {});
  const resultCols = resultResp?.columns ?? [];
  const resultRows = (resultResp?.rows ?? []).map((row, idx) => ({ __idx: idx, cells: row }));

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="Interactive SQL queries backed by AWS Glue Data Catalog and Amazon S3"
        actions={<Button iconName="refresh" onClick={() => refresh()}>Refresh</Button>}
      >
        Amazon Athena
      </Header>

      {q.data?.truncated && <Alert type="warning">Results were truncated.</Alert>}
      {errors.length > 0 && (
        <Alert type="warning" header="Some Athena API calls returned errors">
          {errors.map(([k, v]) => (
            <div key={k}>
              <strong>{k}:</strong> {v}
            </div>
          ))}
        </Alert>
      )}

      {view === "editor" && (
        <SpaceBetween size="l">
          <Container
            header={
              <Header
                variant="h2"
                actions={
                  <SpaceBetween direction="horizontal" size="xs">
                    <Button
                      onClick={() => {
                        setSaveName("");
                        setSaveDesc("");
                        setSaveOpen(true);
                      }}
                    >
                      Save as
                    </Button>
                    <Button variant="primary" loading={running} onClick={handleRunQuery}>
                      Run
                    </Button>
                  </SpaceBetween>
                }
              >
                Query editor
              </Header>
            }
          >
            <SpaceBetween size="m">
              <ColumnLayout columns={3}>
                <FormField label="Workgroup">
                  <Select
                    selectedOption={{ value: workGroup, label: workGroup }}
                    onChange={({ detail }) => setWorkGroup(detail.selectedOption.value || "primary")}
                    options={
                      workGroups.length > 0
                        ? workGroups.map((w) => ({ value: w.Name, label: w.Name }))
                        : [{ value: "primary", label: "primary" }]
                    }
                  />
                </FormField>
                <FormField label="Database">
                  <Select
                    selectedOption={database ? { value: database, label: database } : { value: "", label: "(none)" }}
                    onChange={({ detail }) => setDatabase(detail.selectedOption.value || "")}
                    options={[
                      { value: "", label: "(none)" },
                      ...databases.map((d) => ({ value: d.Name, label: d.Name })),
                    ]}
                  />
                </FormField>
                <FormField label="Output location (S3)">
                  <Input
                    value={outputLoc}
                    onChange={({ detail }) => {
                      outputDirtyRef.current = true;
                      setOutputLoc(detail.value);
                    }}
                    placeholder="s3://bucket/athena-results/"
                  />
                </FormField>
              </ColumnLayout>

              <FormField label="SQL query">
                <Textarea
                  value={sql}
                  onChange={({ detail }) => setSql(detail.value)}
                  rows={6}
                  placeholder="SELECT 1 AS ok"
                />
              </FormField>
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="inline-link" onClick={() => setSql("SELECT 1 AS ok")}>Snippet: SELECT 1</Button>
                <Button variant="inline-link" onClick={() => setSql("SHOW DATABASES")}>Snippet: SHOW DATABASES</Button>
                {glueTables.map((t) =>
                  t.Name ? (
                    <Button key={t.Name} variant="inline-link" onClick={() => setSql(`SELECT * FROM "${database}"."${t.Name}" LIMIT 10;`)}>
                      Table: {t.Name}
                    </Button>
                  ) : null,
                )}
              </SpaceBetween>
            </SpaceBetween>
          </Container>

          <Container
            header={
              <Header
                variant="h2"
                counter={resultResp ? `(${resultRows.length} rows)` : undefined}
              >
                Query results
              </Header>
            }
          >
            {!resultResp ? (
              <Box color="text-body-secondary">Run a SQL query above to inspect results.</Box>
            ) : (
              <SpaceBetween size="m">
                {resultResp.errors && Object.keys(resultResp.errors).length > 0 && (
                  <Alert type="warning" header="Some Athena result calls returned errors">
                    {Object.entries(resultResp.errors).map(([k, v]) => (
                      <div key={k}>
                        <strong>{k}:</strong> {v}
                      </div>
                    ))}
                  </Alert>
                )}
                {resultResp.execution?.Status?.StateChangeReason && (
                  <Alert type={resultResp.execution.Status.State === "FAILED" ? "error" : "info"}>
                    {resultResp.execution.Status.StateChangeReason}
                  </Alert>
                )}
                {resultResp.execution && (
                  <SpaceBetween size="xs">
                    <KeyValuePairs
                      columns={4}
                      items={[
                        {
                          label: "Status",
                          value: (
                            <StatusIndicator type={stateType(resultResp.execution.Status?.State)}>
                              {resultResp.execution.Status?.State || "UNKNOWN"}
                            </StatusIndicator>
                          ),
                        },
                        { label: "Data scanned", value: `${resultResp.execution.Statistics?.DataScannedInBytes ?? 0} bytes` },
                        { label: "Run time", value: `${resultResp.execution.Statistics?.EngineExecutionTimeInMillis ?? 0} ms` },
                        { label: "Output", value: resultResp.execution.ResultConfiguration?.OutputLocation || "—" },
                      ]}
                    />
                    {(resultResp.execution.Status?.State === "RUNNING" || resultResp.execution.Status?.State === "QUEUED") && (
                      <Button
                        iconName="refresh"
                        onClick={async () => {
                          try {
                            const updated = await fetchAthenaResults(resultResp.execution!.QueryExecutionId, activeRegion);
                            setResultResp(updated);
                          } catch (e) {
                            notifyError("Failed to refresh results", (e as Error).message);
                          }
                        }}
                      >
                        Refresh results
                      </Button>
                    )}
                  </SpaceBetween>
                )}
                <Table
                  variant="embedded"
                  items={resultRows}
                  columnDefinitions={
                    resultCols.length > 0
                      ? resultCols.map((col, idx) => ({
                          id: `c-${idx}`,
                          header: col,
                          cell: (r: { __idx: number; cells: string[] }) => r.cells[idx] ?? "",
                        }))
                      : [{ id: "empty", header: "Result", cell: () => "" }]
                  }
                  empty={<Box color="text-body-secondary">Query returned 0 rows.</Box>}
                />
              </SpaceBetween>
            )}
          </Container>
        </SpaceBetween>
      )}

      {view === "saved-queries" && (
        <Table
          {...nqCol.tableProps}
          stickyHeader={false}
          header={<Header counter={nqCol.headerCounter} info={<AwsInfoLink service="athena" view="saved-queries" />}>Saved queries</Header>}
        />
      )}

      {view === "history" && (
        <Table
          {...exCol.tableProps}
          stickyHeader={false}
          selectedItems={selectedExec ? [selectedExec] : []}
          onSelectionChange={({ detail }) => {
            const e = detail.selectedItems[0];
            setSelectedExecId(e?.QueryExecutionId ?? null);
            if (e) setPanelOpenNonce((n) => n + 1);
          }}
          header={<Header counter={exCol.headerCounter} info={<AwsInfoLink service="athena" view="history" />}>Recent queries</Header>}
        />
      )}

      {view === "workgroups" && !wgOpen && (
        <Table
          {...wgCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              counter={wgCol.headerCounter}
              info={<AwsInfoLink service="athena" view="workgroups" />}
              actions={
                <Button variant="primary" onClick={() => { setWgName(""); setWgOut(buckets[0] ? `s3://${buckets[0]}/athena-results/` : ""); setWgOpen(true); }}>
                  Create workgroup
                </Button>
              }
            >
              Workgroups
            </Header>
          }
        />
      )}

      {view === "workgroups" && wgOpen && (
        <AwsCreatePage
          title="Create workgroup"
          description="Use workgroups to isolate queries and manage S3 result locations."
          service="athena"
          view="workgroups"
          iconId="athena"
          submitLabel="Create workgroup"
          loading={busy}
          submitDisabled={!wgName.trim()}
          onCancel={() => setWgOpen(false)}
          onSubmit={() => void handleCreateWG()}
        >
          <Container header={<Header variant="h2">Workgroup details</Header>}>
            <SpaceBetween size="m">
              <FormField label="Workgroup name">
                <Input value={wgName} onChange={({ detail }) => setWgName(detail.value)} placeholder="analytics-wg" />
              </FormField>
              <FormField label="Query result S3 location">
                <Input value={wgOut} onChange={({ detail }) => setWgOut(detail.value)} placeholder="s3://my-bucket/athena-results/" />
              </FormField>
            </SpaceBetween>
          </Container>
        </AwsCreatePage>
      )}

      <Modal
        visible={saveOpen}
        onDismiss={() => setSaveOpen(false)}
        header="Save query"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setSaveOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} disabled={!saveName.trim() || !sql.trim()} onClick={handleSaveQuery}>
                Save query
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Query name">
            <Input value={saveName} onChange={({ detail }) => setSaveName(detail.value)} placeholder="top-events" />
          </FormField>
          <FormField label="Description">
            <Input value={saveDesc} onChange={({ detail }) => setSaveDesc(detail.value)} />
          </FormField>
        </SpaceBetween>
      </Modal>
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
