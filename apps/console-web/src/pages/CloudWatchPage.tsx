import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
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
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import {
  apiGet,
  fetchCWDashboard,
  fetchCWMetricStats,
  fetchCWOverview,
  fetchLogsMetricFilters,
  postLogsFilter,
  postLogsInsightsQuery,
  type CWAlarm,
  type CWDashboardEntry,
} from "../api";
import { awsCloudWatchJson, awsJson } from "../awsClient";
import { CloudWatchDashboardCanvas } from "../components/CloudWatchDashboardCanvas";
import { MetricLineChart } from "../components/MetricLineChart";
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

function sampleDashboardBody(region: string): string {
  return JSON.stringify(
    {
      widgets: [
        {
          type: "metric",
          x: 0,
          y: 0,
          width: 12,
          height: 6,
          properties: { metrics: [["Arena/App", "Requests"]], region, title: "Requests" },
        },
      ],
    },
    null,
    2,
  );
}

function alarmStatusType(state?: string): "success" | "error" | "warning" | "info" {
  if (state === "OK") return "success";
  if (state === "ALARM") return "error";
  if (state === "INSUFFICIENT_DATA") return "warning";
  return "info";
}

function formatEpochMs(ts?: number): string {
  if (typeof ts !== "number" || !Number.isFinite(ts)) return "—";
  const d = new Date(ts);
  return Number.isNaN(d.getTime()) ? "—" : d.toISOString();
}

export function formatDashboardTimestamp(val?: number | string | null): string {
  if (val === undefined || val === null || val === "") return "—";
  if (typeof val === "number") {
    if (!Number.isFinite(val)) return "—";
    const ms = val < 1e12 ? val * 1000 : val;
    const d = new Date(ms);
    return Number.isNaN(d.getTime()) ? "—" : d.toLocaleString();
  }
  const s = String(val).trim();
  if (!s) return "—";
  if (/^\d+(\.\d+)?$/.test(s)) {
    const n = Number(s);
    if (!Number.isFinite(n)) return "—";
    const ms = n < 1e12 ? n * 1000 : n;
    const d = new Date(ms);
    return Number.isNaN(d.getTime()) ? "—" : d.toLocaleString();
  }
  const d = new Date(s);
  return Number.isNaN(d.getTime()) ? "—" : d.toLocaleString();
}

export function CloudWatchPage() {
  const { route, navigate, activeRegion, setSplitPanel, clearSplitPanel, splitPanelOpen } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();

  const view =
    route.view === "metrics" ||
    route.view === "alarms" ||
    route.view === "dashboards" ||
    route.view === "insights"
      ? route.view
      : "log-groups";
  const activeGroup = route.resourceId;
  useLayoutContentType(view === "insights" || view === "metrics" ? "default" : "table");

  const q = useQuery({
    queryKey: ["cw-overview", activeRegion],
    queryFn: () => fetchCWOverview(activeRegion),
  });
  const [deleteLgsModal, setDeleteLgsModal] = useState<Array<{ logGroupName?: string }> | null>(null);
  const [deleteAlarmsModal, setDeleteAlarmsModal] = useState<CWAlarm[] | null>(null);
  const [compOpen, setCompOpen] = useState(false);
  const [compName, setCompName] = useState("");
  const [compRule, setCompRule] = useState('ALARM("high-cpu") AND ALARM("high-mem")');
  const [compAction, setCompAction] = useState("");
  const compAlarmsQ = useQuery({
    queryKey: ["cw-composite-alarms", activeRegion],
    queryFn: () =>
      awsCloudWatchJson<{ CompositeAlarms?: Array<{ AlarmName: string; AlarmRule: string; StateValue: string; StateReason?: string }> }>(
        "DescribeAlarms",
        { AlarmTypes: ["CompositeAlarm"] },
        activeRegion,
      ),
    enabled: view === "alarms",
  });
  const [deleteDashModal, setDeleteDashModal] = useState<CWDashboardEntry[] | null>(null);
  const alarmSelectRef = useRef<((items: readonly CWAlarm[]) => void) | null>(null);
  const dashSelectRef = useRef<((items: readonly CWDashboardEntry[]) => void) | null>(null);

  const lgColumns = useMemo<AwsColumnDef<{ logGroupName?: string; retentionInDays?: number; storedBytes?: number }>[]>(
    () => [
      { id: "name", header: "Log group", alwaysVisible: true, sortValue: (g) => g.logGroupName || "", cell: (g) => <ResourceLabel type="log-group"><Link onFollow={() => g.logGroupName && navigate("cloudwatch", "log-groups", g.logGroupName)}>{g.logGroupName}</Link></ResourceLabel> },
      { id: "ret", header: "Retention", sortValue: (g) => g.retentionInDays ?? 999999, cell: (g) => (g.retentionInDays ? `${g.retentionInDays} days` : "Never expire") },
      { id: "bytes", header: "Stored bytes", sortValue: (g) => g.storedBytes ?? 0, cell: (g) => g.storedBytes ?? 0 },
    ],
    [navigate],
  );
  const metricColumns = useMemo<AwsColumnDef<{ Namespace?: string; MetricName?: string }>[]>(
    () => [
      { id: "ns", header: "Namespace", alwaysVisible: true, sortValue: (m) => m.Namespace || "", cell: (m) => <ResourceLabel type="metric"><Link onFollow={() => m.Namespace && m.MetricName && setChartTarget({ ns: m.Namespace, name: m.MetricName })}>{m.Namespace || "—"}</Link></ResourceLabel> },
      { id: "mn", header: "Metric name", sortValue: (m) => m.MetricName || "", cell: (m) => m.MetricName || "—" },
    ],
    [],
  );
  const alarmColumns = useMemo<AwsColumnDef<CWAlarm>[]>(
    () => [
      {
        id: "name",
        header: "Name",
        alwaysVisible: true,
        sortValue: (a) => a.AlarmName || "",
        cell: (a) => (
          <ResourceLabel type="alarm">
            <Link
              onFollow={() => {
                alarmSelectRef.current?.([a]);
                lastAlarmKeyRef.current = null;
                setPanelOpenNonce((n) => n + 1);
              }}
            >
              {a.AlarmName || "—"}
            </Link>
          </ResourceLabel>
        ),
      },
      { id: "state", header: "State", sortValue: (a) => a.StateValue || "", cell: (a) => <StatusIndicator type={alarmStatusType(a.StateValue)}>{a.StateValue || "UNKNOWN"}</StatusIndicator> },
      { id: "metric", header: "Metric", sortValue: (a) => `${a.Namespace || ""}/${a.MetricName || ""}`, cell: (a) => `${a.Namespace || "—"} / ${a.MetricName || "—"}` },
      { id: "cond", header: "Condition", sortValue: (a) => a.Threshold ?? 0, cell: (a) => `${a.Statistic || "Average"} ${a.ComparisonOperator || ""} ${a.Threshold ?? ""}` },
    ],
    [],
  );
  const dashColumns = useMemo<AwsColumnDef<CWDashboardEntry>[]>(
    () => [
      {
        id: "name",
        header: "Dashboard name",
        alwaysVisible: true,
        sortValue: (d) => d.DashboardName || "",
        cell: (d) => (
          <ResourceLabel type="dashboard">
            <Link onFollow={(e) => { e.preventDefault(); dashSelectRef.current?.([d]); }}>{d.DashboardName || "—"}</Link>
          </ResourceLabel>
        ),
      },
      { id: "size", header: "Size (bytes)", sortValue: (d) => d.Size ?? 0, cell: (d) => d.Size ?? "—" },
      { id: "mod", header: "Last modified", sortValue: (d) => String(d.LastModified ?? ""), cell: (d) => formatDashboardTimestamp(d.LastModified) },
    ],
    [],
  );

  const lgCol = useAwsCollection<{ logGroupName?: string; retentionInDays?: number; storedBytes?: number }>({
    items: q.data?.log_groups ?? [],
    columnDefinitions: lgColumns,
    trackBy: (g) => g.logGroupName || "",
    storageKey: "cw.log-groups",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter log groups",
    filteringProperties: [
      { key: "name", propertyLabel: "Log group", getValue: (g) => g.logGroupName },
      { key: "retention", propertyLabel: "Retention days", getValue: (g) => g.retentionInDays ?? "Never expire" },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No log groups",
    emptySubtitle: "No CloudWatch log groups yet.",
    emptyAction: <Button variant="primary" onClick={() => setLgOpen(true)}>Create log group</Button>,
    tableLabel: "CloudWatch log groups",
  });
  const metricsCol = useAwsCollection<{ Namespace?: string; MetricName?: string }>({
    items: q.data?.metrics ?? [],
    columnDefinitions: metricColumns,
    trackBy: (m) => `${m.Namespace || ""}/${m.MetricName || ""}`,
    storageKey: "cw.metrics",
    filterMode: "property",
    filteringPlaceholder: "Filter metrics",
    filteringProperties: [
      { key: "namespace", propertyLabel: "Namespace", getValue: (m) => m.Namespace },
      { key: "metricName", propertyLabel: "Metric name", getValue: (m) => m.MetricName },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No metrics",
    emptySubtitle: "No metrics published yet.",
    tableLabel: "CloudWatch metrics",
  });
  const alarmsCol = useAwsCollection<CWAlarm>({
    items: q.data?.alarms ?? [],
    columnDefinitions: alarmColumns,
    trackBy: (a) => a.AlarmName || "",
    storageKey: "cw.alarms",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter alarms",
    filteringProperties: [
      { key: "name", propertyLabel: "Alarm name", getValue: (a) => a.AlarmName },
      { key: "state", propertyLabel: "State", getValue: (a) => a.StateValue },
      { key: "namespace", propertyLabel: "Namespace", getValue: (a) => a.Namespace },
      { key: "metric", propertyLabel: "Metric", getValue: (a) => a.MetricName },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No alarms",
    emptySubtitle: "No CloudWatch alarms configured.",
    emptyAction: <Button variant="primary" onClick={() => setAlarmOpen(true)}>Create alarm</Button>,
    tableLabel: "CloudWatch alarms",
  });
  const dashCol = useAwsCollection<CWDashboardEntry>({
    items: q.data?.dashboards ?? [],
    columnDefinitions: dashColumns,
    trackBy: (d) => d.DashboardName || "",
    storageKey: "cw.dashboards",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter dashboards",
    filteringProperties: [
      { key: "name", propertyLabel: "Dashboard name", getValue: (d) => d.DashboardName },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No dashboards",
    emptySubtitle: "No CloudWatch dashboards created.",
    emptyAction: <Button variant="primary" onClick={() => { setDashBody(sampleDashboardBody(activeRegion)); setDashOpen(true); }}>Create dashboard</Button>,
    tableLabel: "CloudWatch dashboards",
  });
  alarmSelectRef.current = alarmsCol.setSelectedItems;
  dashSelectRef.current = dashCol.setSelectedItems;

  // Log group / stream state
  const [lgOpen, setLgOpen] = useState(false);
  const [lgName, setLgName] = useState("/aws/app/service");
  const [selectedStream, setSelectedStream] = useState<string | null>(null);
  const [retOpen, setRetOpen] = useState(false);
  const [retDays, setRetDays] = useState("7");
  const [streamOpen, setStreamOpen] = useState(false);
  const [streamName, setStreamName] = useState("stream-1");
  const [putEvOpen, setPutEvOpen] = useState(false);
  const [evMsg, setEvMsg] = useState("INFO application started");
  const [filterPattern, setFilterPattern] = useState("");
  const [filteredEvents, setFilteredEvents] = useState<Array<{ logStreamName?: string; timestamp?: number; message?: string }> | null>(null);
  const filterReqRef = useRef(0);
  const [mfOpen, setMfOpen] = useState(false);
  const [mfName, setMfName] = useState("err-count");
  const [mfPattern, setMfPattern] = useState("ERROR");
  const [mfMetric, setMfMetric] = useState("Errors");
  const [mfNs, setMfNs] = useState("Arena/Logs");

  // Insights state
  const [insGroup, setInsGroup] = useState("");
  const [insQuery, setInsQuery] = useState("fields @timestamp, @message | sort @timestamp desc | limit 25");
  const [insResults, setInsResults] = useState<Array<Array<{ field: string; value: string }>>>([]);
  const [insStatus, setInsStatus] = useState("");
  const insReqRef = useRef(0);

  // Metrics state
  const [mNs, setMNs] = useState("Arena/App");
  const [mName, setMName] = useState("Requests");
  const [mVal, setMVal] = useState("42");
  const [chartTarget, setChartTarget] = useState<{ ns: string; name: string } | null>(null);
  const [chartStat, setChartStat] = useState("Average");

  // Alarms state
  const [panelOpenNonce, setPanelOpenNonce] = useState(0);
  const splitOpenRef = useRef(splitPanelOpen);
  splitOpenRef.current = splitPanelOpen;
  const lastAlarmKeyRef = useRef<string | null>(null);
  const [alarmOpen, setAlarmOpen] = useState(false);
  const [aName, setAName] = useState("high-latency");
  const [aNs, setANs] = useState("Arena/App");
  const [aMetric, setAMetric] = useState("Requests");
  const [aThresh, setAThresh] = useState("50");
  const [aComp, setAComp] = useState("GreaterThanThreshold");
  const [aStat, setAStat] = useState("Average");

  // Dashboards state
  const [dashOpen, setDashOpen] = useState(false);
  const [dashName, setDashName] = useState("ops-overview");
  const [dashBody, setDashBody] = useState(() => sampleDashboardBody(activeRegion));

  const [busy, setBusy] = useState(false);

  const selectedAlarm: CWAlarm | null = alarmsCol.selectedItems.length === 1 ? alarmsCol.selectedItems[0] : null;
  const selectedDash: CWDashboardEntry | null = dashCol.selectedItems.length === 1 ? dashCol.selectedItems[0] : null;

  useEffect(() => {
    setInsGroup("");
  }, [activeRegion]);

  useEffect(() => {
    lgCol.setSelectedItems([]);
    setSelectedStream(null);
    alarmsCol.setSelectedItems([]);
    dashCol.setSelectedItems([]);
    setChartTarget(null);
    setFilteredEvents(null);
    setFilterPattern("");
    setInsResults([]);
    setInsStatus("");
    insReqRef.current += 1;
    filterReqRef.current += 1;
    lastAlarmKeyRef.current = null;
    setLgOpen(false);
    setRetOpen(false);
    setStreamOpen(false);
    setPutEvOpen(false);
    setMfOpen(false);
    setAlarmOpen(false);
    setDashOpen(false);
    clearSplitPanel();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeRegion, view, activeGroup, clearSplitPanel]);

  const streamsQ = useQuery({
    queryKey: ["cw-streams", activeRegion, activeGroup],
    queryFn: () => apiGet<{ logStreams?: Array<{ logStreamName?: string; lastEventTimestamp?: number }> }>(`/api/console/logs/streams?logGroupName=${encodeURIComponent(activeGroup!)}&region=${encodeURIComponent(activeRegion)}`),
    enabled: Boolean(activeGroup),
  });
  const eventsQ = useQuery({
    queryKey: ["cw-events", activeRegion, activeGroup, selectedStream],
    queryFn: () => apiGet<{ events?: Array<{ timestamp?: number; message?: string }> }>(`/api/console/logs/events?logGroupName=${encodeURIComponent(activeGroup!)}&logStreamName=${encodeURIComponent(selectedStream!)}&region=${encodeURIComponent(activeRegion)}`),
    enabled: Boolean(activeGroup && selectedStream),
  });
  const metricFiltersQ = useQuery({
    queryKey: ["cw-mf", activeRegion, activeGroup],
    queryFn: () => fetchLogsMetricFilters(activeGroup!, activeRegion),
    enabled: Boolean(activeGroup),
  });
  const subFiltersQ = useQuery({
    queryKey: ["cw-sf", activeRegion, activeGroup],
    queryFn: () =>
      awsJson<{ subscriptionFilters?: Array<{ filterName?: string; filterPattern?: string; destinationArn?: string }> }>(
        "logs",
        "Logs_20140328",
        "DescribeSubscriptionFilters",
        { logGroupName: activeGroup! },
        "1.1",
        activeRegion,
      ),
    enabled: Boolean(activeGroup),
  });
  const [sfOpen, setSfOpen] = useState(false);
  const [sfName, setSfName] = useState("");
  const [sfPattern, setSfPattern] = useState("ERROR");
  const [sfDest, setSfDest] = useState("");
  const [delSubFilter, setDelSubFilter] = useState<string | null>(null);
  const statsQ = useQuery({
    queryKey: ["cw-stats", activeRegion, chartTarget?.ns, chartTarget?.name, chartStat],
    queryFn: () => fetchCWMetricStats(chartTarget!.ns, chartTarget!.name, chartStat, 60, 60, activeRegion),
    enabled: Boolean(chartTarget && view === "metrics"),
  });
  const alarmStatsQ = useQuery({
    queryKey: ["cw-alarm-stats", activeRegion, selectedAlarm?.Namespace, selectedAlarm?.MetricName, selectedAlarm?.Statistic],
    queryFn: () =>
      fetchCWMetricStats(
        selectedAlarm!.Namespace!,
        selectedAlarm!.MetricName!,
        selectedAlarm!.Statistic || "Average",
        60,
        60,
        activeRegion,
      ),
    enabled: Boolean(selectedAlarm?.Namespace && selectedAlarm?.MetricName && view === "alarms"),
  });
  const dashDetailQ = useQuery({
    queryKey: ["cw-dash-detail", activeRegion, selectedDash?.DashboardName],
    queryFn: () => fetchCWDashboard(selectedDash!.DashboardName!, activeRegion),
    enabled: Boolean(selectedDash?.DashboardName && view === "dashboards"),
  });

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      await qc.invalidateQueries({ queryKey: ["cw-overview"] });
      await qc.invalidateQueries({ queryKey: ["cw-streams"] });
      await qc.invalidateQueries({ queryKey: ["cw-events"] });
      await qc.invalidateQueries({ queryKey: ["cw-mf"] });
      await qc.invalidateQueries({ queryKey: ["cw-stats"] });
      await qc.invalidateQueries({ queryKey: ["cw-alarm-stats"] });
      await qc.invalidateQueries({ queryKey: ["cw-dash-detail"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (view !== "alarms" || !selectedAlarm) {
      if (view === "alarms") {
        lastAlarmKeyRef.current = null;
        clearSplitPanel();
      }
      return;
    }
    const key = selectedAlarm.AlarmName || "";
    const isNew = lastAlarmKeyRef.current !== key;
    lastAlarmKeyRef.current = key;
    setSplitPanel({
      open: isNew ? true : splitOpenRef.current,
      header: `Alarm: ${key}`,
      content: (
        <SpaceBetween size="m">
          <KeyValuePairs
            columns={3}
            items={[
              { label: "State", value: <StatusIndicator type={alarmStatusType(selectedAlarm.StateValue)}>{selectedAlarm.StateValue || "UNKNOWN"}</StatusIndicator> },
              { label: "Metric", value: `${selectedAlarm.Namespace || "—"} / ${selectedAlarm.MetricName || "—"}` },
              { label: "Condition", value: `${selectedAlarm.Statistic || "Average"} ${selectedAlarm.ComparisonOperator || ""} ${selectedAlarm.Threshold ?? ""}` },
            ]}
          />
          {selectedAlarm.StateReason && <Box variant="small" color="text-body-secondary">{selectedAlarm.StateReason}</Box>}
          {alarmStatsQ.isError && <Alert type="error">{String(alarmStatsQ.error)}</Alert>}
          <MetricLineChart
            datapoints={alarmStatsQ.data?.datapoints ?? []}
            stat={selectedAlarm.Statistic || "Average"}
            title={selectedAlarm.MetricName}
            threshold={selectedAlarm.Threshold}
            height={200}
          />
          <SpaceBetween direction="horizontal" size="xs">
            {(["OK", "ALARM", "INSUFFICIENT_DATA"] as const).map((st) => (
              <Button
                key={st}
                disabled={busy}
                onClick={() =>
                  run(`Set alarm ${key} to ${st}`, () =>
                    awsCloudWatchJson("SetAlarmState", { AlarmName: key, StateValue: st, StateReason: `Manual override to ${st}` }, activeRegion),
                  )
                }
              >
                Set {st}
              </Button>
            ))}
          </SpaceBetween>
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, selectedAlarm, alarmStatsQ.data, alarmStatsQ.isError, alarmStatsQ.error, busy, activeRegion, panelOpenNonce]);

  const errors = q.data?.errors ?? {};
  const errEntries = Object.entries(errors);

  const errorBanner = errEntries.length > 0 ? (
    <Alert type="warning" header="Some CloudWatch endpoints reported errors">
      {errEntries.map(([k, v]) => (
        <div key={k}><strong>{k}:</strong> {v}</div>
      ))}
    </Alert>
  ) : null;

  if (view === "insights") {
    const groups = q.data?.log_groups ?? [];
    const targetGroup = insGroup || groups[0]?.logGroupName || "";
    const cols: string[] = [];
    const seenCols = new Set<string>();
    for (const row of insResults) {
      if (!Array.isArray(row)) continue;
      for (const cell of row) {
        if (cell?.field && !seenCols.has(cell.field)) {
          seenCols.add(cell.field);
          cols.push(cell.field);
        }
      }
    }
    return (
      <SpaceBetween size="l">
        <Header variant="h1">Logs Insights</Header>
        {errorBanner}
        <Container header={<Header variant="h2">Query editor</Header>}>
          <SpaceBetween size="m">
            <FormField label="Log group">
              <Select
                ariaLabel="Select log group for Logs Insights"
                selectedOption={targetGroup ? { label: targetGroup, value: targetGroup } : null}
                onChange={({ detail }) => setInsGroup(detail.selectedOption.value || "")}
                options={groups.map((g) => ({ label: g.logGroupName || "", value: g.logGroupName || "" }))}
                placeholder="Select a log group"
              />
            </FormField>
            <FormField label="Query (CWLI)">
              <Textarea ariaLabel="Logs Insights query string" rows={4} value={insQuery} onChange={({ detail }) => setInsQuery(detail.value)} />
            </FormField>
            <Button
              variant="primary"
              loading={busy}
              disabled={!targetGroup || !insQuery.trim()}
              onClick={async () => {
                const reqId = ++insReqRef.current;
                setBusy(true);
                try {
                  const res = await postLogsInsightsQuery({
                    logGroupName: targetGroup,
                    queryString: insQuery.trim(),
                    minutes: 1440,
                    region: activeRegion,
                  });
                  if (insReqRef.current !== reqId) return;
                  const st = res.status || "Complete";
                  setInsStatus(st);
                  setInsResults(res.results ?? []);
                  if (st === "Complete") {
                    notifySuccess("Logs Insights query completed");
                  } else if (st === "Failed" || st === "Cancelled" || st === "Timeout") {
                    notifyError("Logs Insights query failed", `Status: ${st}`);
                  } else {
                    notifySuccess(`Logs Insights query status: ${st}`);
                  }
                } catch (e) {
                  if (insReqRef.current !== reqId) return;
                  notifyError("Logs Insights query failed", e instanceof Error ? e.message : String(e));
                } finally {
                  if (insReqRef.current === reqId) setBusy(false);
                }
              }}
            >
              Run query
            </Button>
          </SpaceBetween>
        </Container>
        <Table
          header={<Header variant="h2" counter={`(${insResults.length})`} description={insStatus ? `Status: ${insStatus}` : undefined}>Results</Header>}
          items={insResults}
          columnDefinitions={
            cols.length > 0
              ? cols.map((col) => ({
                  id: col,
                  header: col,
                  cell: (row: Array<{ field: string; value: string }>) => (
                    <span className="aws-mono">{Array.isArray(row) ? row.find((c) => c?.field === col)?.value ?? "" : ""}</span>
                  ),
                }))
              : [{ id: "empty", header: "Field", cell: () => "—" }]
          }
          empty={<Box textAlign="center" color="text-body-secondary">Run a query to inspect matching log fields.</Box>}
        />
      </SpaceBetween>
    );
  }

  if (view === "metrics") {
    const metrics = q.data?.metrics ?? [];
    return (
      <SpaceBetween size="l">
        <Header variant="h1" actions={<Button iconName="refresh" onClick={() => q.refetch()}>Refresh</Button>}>
          All metrics
        </Header>
        {errorBanner}
        <Container
          header={
            <Header
              variant="h2"
              actions={
                <Select
                  ariaLabel="Metric statistic"
                  selectedOption={{ label: chartStat, value: chartStat }}
                  onChange={({ detail }) => setChartStat(detail.selectedOption.value || "Average")}
                  options={["Average", "Maximum", "Minimum", "Sum", "SampleCount"].map((s) => ({ label: s, value: s }))}
                />
              }
            >
              {chartTarget ? `${chartTarget.ns} / ${chartTarget.name}` : "Metric chart"}
            </Header>
          }
        >
          {chartTarget ? (
            <SpaceBetween size="s">
              {statsQ.isError && <Alert type="error">{String(statsQ.error)}</Alert>}
              <MetricLineChart
                datapoints={statsQ.data?.datapoints ?? []}
                stat={chartStat}
                title={`${chartTarget.ns} — ${chartTarget.name}`}
                height={230}
              />
            </SpaceBetween>
          ) : (
            <Box color="text-body-secondary">Select a metric below to render its time-series chart.</Box>
          )}
        </Container>
        <Container header={<Header variant="h2">Put metric data</Header>}>
          <SpaceBetween size="s">
            <ColumnLayout columns={3}>
              <FormField label="Namespace"><Input value={mNs} onChange={({ detail }) => setMNs(detail.value)} /></FormField>
              <FormField label="Metric name"><Input value={mName} onChange={({ detail }) => setMName(detail.value)} /></FormField>
              <FormField label="Value"><Input value={mVal} onChange={({ detail }) => setMVal(detail.value)} /></FormField>
            </ColumnLayout>
            <Button
              variant="primary"
              loading={busy}
              onClick={() => {
                const num = Number(mVal.trim());
                if (mVal.trim() === "" || !Number.isFinite(num)) {
                  notifyError("Invalid metric value", "Value must be a finite number.");
                  return;
                }
                void run("Published metric data point", async () => {
                  await awsCloudWatchJson(
                    "PutMetricData",
                    { Namespace: mNs.trim(), MetricData: [{ MetricName: mName.trim(), Value: num }] },
                    activeRegion,
                  );
                  setChartTarget({ ns: mNs.trim(), name: mName.trim() });
                });
              }}
            >
              PutMetricData
            </Button>
          </SpaceBetween>
        </Container>
        <Table
          {...metricsCol.tableProps}
          stickyHeader={false}
          header={<Header counter={metricsCol.headerCounter}>Metrics</Header>}
        />
      </SpaceBetween>
    );
  }

  if (view === "alarms") {
    if (alarmOpen) {
      return (
        <AwsCreatePage
          title="Create metric alarm"
          description="Monitor a CloudWatch metric and alert when it breaches a threshold."
          service="cloudwatch"
          view="alarms"
          iconId="cloudwatch"
          submitLabel="Create alarm"
          loading={busy}
          submitDisabled={!aName.trim() || !aNs.trim() || !aMetric.trim()}
          onCancel={() => setAlarmOpen(false)}
          onSubmit={() => {
            const thr = Number(aThresh.trim());
            if (aThresh.trim() === "" || !Number.isFinite(thr)) {
              notifyError("Invalid threshold", "Threshold must be a finite number.");
              return;
            }
            void run(`Created alarm ${aName.trim()}`, async () => {
              await awsCloudWatchJson(
                "PutMetricAlarm",
                {
                  AlarmName: aName.trim(),
                  Namespace: aNs.trim(),
                  MetricName: aMetric.trim(),
                  Statistic: aStat,
                  Period: 60,
                  EvaluationPeriods: 1,
                  Threshold: thr,
                  ComparisonOperator: aComp,
                },
                activeRegion,
              );
              setAlarmOpen(false);
            });
          }}
        >
          <Container header={<Header variant="h2">Specify metric</Header>}>
            <SpaceBetween size="m">
              <FormField label="Alarm name">
                <Input value={aName} onChange={({ detail }) => setAName(detail.value)} />
              </FormField>
              <ColumnLayout columns={2}>
                <FormField label="Namespace">
                  <Input value={aNs} onChange={({ detail }) => setANs(detail.value)} />
                </FormField>
                <FormField label="Metric name">
                  <Input value={aMetric} onChange={({ detail }) => setAMetric(detail.value)} />
                </FormField>
              </ColumnLayout>
            </SpaceBetween>
          </Container>
          <Container header={<Header variant="h2">Conditions</Header>}>
            <ColumnLayout columns={3}>
              <FormField label="Statistic">
                <Select
                  selectedOption={{ label: aStat, value: aStat }}
                  onChange={({ detail }) => setAStat(detail.selectedOption.value || "Average")}
                  options={["Average", "Maximum", "Minimum", "Sum", "SampleCount"].map((s) => ({ label: s, value: s }))}
                />
              </FormField>
              <FormField label="Comparison">
                <Select
                  selectedOption={{ label: aComp, value: aComp }}
                  onChange={({ detail }) => setAComp(detail.selectedOption.value || "GreaterThanThreshold")}
                  options={["GreaterThanThreshold", "GreaterThanOrEqualToThreshold", "LessThanThreshold", "LessThanOrEqualToThreshold"].map((s) => ({ label: s, value: s }))}
                />
              </FormField>
              <FormField label="Threshold">
                <Input value={aThresh} onChange={({ detail }) => setAThresh(detail.value)} />
              </FormField>
            </ColumnLayout>
          </Container>
        </AwsCreatePage>
      );
    }
    return (
      <SpaceBetween size="l">
        <Table<CWAlarm>
          {...alarmsCol.tableProps}
          stickyHeader={false}
          onSelectionChange={({ detail }) => {
            alarmsCol.setSelectedItems(detail.selectedItems);
            if (detail.selectedItems.length === 1) {
              lastAlarmKeyRef.current = null;
              setPanelOpenNonce((n) => n + 1);
            }
          }}
          header={
            <Header
              variant="h1"
              counter={alarmsCol.headerCounter}
              info={<AwsInfoLink service="cloudwatch" view="alarms" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => q.refetch()} />
                  <ButtonDropdown
                    disabled={alarmsCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") setDeleteAlarmsModal([...alarmsCol.selectedItems]);
                    }}
                    items={[{ id: "delete", text: alarmsCol.selectedItems.length > 1 ? `Delete (${alarmsCol.selectedItems.length})` : "Delete" }]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button onClick={() => { setCompName(""); setCompOpen(true); }}>Create composite alarm</Button>
                  <Button variant="primary" onClick={() => setAlarmOpen(true)}>Create alarm</Button>
                </SpaceBetween>
              }
            >
              Alarms
            </Header>
          }
        />
        {(compAlarmsQ.data?.CompositeAlarms?.length ?? 0) > 0 && (
          <Container header={<Header variant="h2" counter={`(${compAlarmsQ.data?.CompositeAlarms?.length ?? 0})`}>Composite alarms</Header>}>
            <Table
              variant="embedded"
              items={compAlarmsQ.data?.CompositeAlarms ?? []}
              trackBy="AlarmName"
              columnDefinitions={[
                { id: "name", header: "Alarm name", cell: (c) => c.AlarmName },
                { id: "st", header: "State", cell: (c) => <StatusIndicator type={alarmStatusType(c.StateValue)}>{c.StateValue}</StatusIndicator> },
                { id: "rule", header: "Rule expression", cell: (c) => <span className="aws-mono">{c.AlarmRule}</span> },
                {
                  id: "rm",
                  header: "Action",
                  cell: (c) => (
                    <Button
                      variant="inline-link"
                      disabled={busy}
                      onClick={() =>
                        run(`Deleted composite alarm ${c.AlarmName}`, async () => {
                          await awsCloudWatchJson("DeleteAlarms", { AlarmNames: [c.AlarmName] }, activeRegion);
                          await compAlarmsQ.refetch();
                        })
                      }
                    >
                      Delete
                    </Button>
                  ),
                },
              ]}
            />
          </Container>
        )}
        <Modal
          visible={compOpen}
          onDismiss={() => setCompOpen(false)}
          header="Create composite alarm"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button onClick={() => setCompOpen(false)}>Cancel</Button>
                <Button
                  variant="primary"
                  loading={busy}
                  disabled={!compName.trim() || !compRule.trim()}
                  onClick={() =>
                    void run(`Created composite alarm ${compName.trim()}`, async () => {
                      await awsCloudWatchJson(
                        "PutCompositeAlarm",
                        {
                          AlarmName: compName.trim(),
                          AlarmRule: compRule.trim(),
                          ...(compAction.trim() ? { AlarmActions: [compAction.trim()] } : {}),
                        },
                        activeRegion,
                      );
                      setCompOpen(false);
                      await compAlarmsQ.refetch();
                    })
                  }
                >
                  Save composite alarm
                </Button>
              </SpaceBetween>
            </Box>
          }
        >
          <SpaceBetween size="m">
            <FormField label="Composite alarm name">
              <Input value={compName} onChange={({ detail }) => setCompName(detail.value)} placeholder="prod-health-composite" />
            </FormField>
            <FormField label="Alarm rule expression" description='Example: ALARM("cpu-high") AND ALARM("mem-high")'>
              <Input value={compRule} onChange={({ detail }) => setCompRule(detail.value)} />
            </FormField>
            <FormField label="Alarm action ARN (optional)">
              <Input value={compAction} onChange={({ detail }) => setCompAction(detail.value)} placeholder="arn:aws:sns:us-east-1:..." />
            </FormField>
          </SpaceBetween>
        </Modal>
        <AwsConfirmDeleteModal
          visible={deleteAlarmsModal !== null}
          title={`Delete alarm${(deleteAlarmsModal?.length ?? 0) === 1 ? "" : "s"}`}
          resourceType="alarm"
          resourceNames={(deleteAlarmsModal ?? []).map((a) => a.AlarmName || "")}
          confirmWord={(deleteAlarmsModal?.length ?? 0) === 1 ? deleteAlarmsModal![0].AlarmName || "delete" : "delete"}
          loading={busy}
          onDismiss={() => setDeleteAlarmsModal(null)}
          onConfirm={async () => {
            const items = deleteAlarmsModal ?? [];
            if (items.length === 0) return;
            await run(`Deleted ${items.length} alarm(s)`, async () => {
              await awsCloudWatchJson("DeleteAlarms", { AlarmNames: items.map((a) => a.AlarmName).filter(Boolean) }, activeRegion);
              alarmsCol.setSelectedItems([]);
              setDeleteAlarmsModal(null);
            });
          }}
        />
        {errorBanner}
      </SpaceBetween>
    );
  }

  if (view === "dashboards") {
    if (dashOpen) {
      return (
        <AwsCreatePage
          title="Create dashboard"
          description="Create a customizable CloudWatch dashboard defined by JSON widgets."
          service="cloudwatch"
          view="dashboards"
          iconId="cloudwatch"
          submitLabel="Save dashboard"
          loading={busy}
          submitDisabled={!dashName.trim()}
          onCancel={() => setDashOpen(false)}
          onSubmit={() =>
            void run(`Saved dashboard ${dashName.trim()}`, async () => {
              await awsCloudWatchJson("PutDashboard", { DashboardName: dashName.trim(), DashboardBody: dashBody }, activeRegion);
              setDashOpen(false);
            })
          }
        >
          <Container header={<Header variant="h2">Dashboard details</Header>}>
            <SpaceBetween size="m">
              <FormField label="Dashboard name">
                <Input value={dashName} onChange={({ detail }) => setDashName(detail.value)} />
              </FormField>
              <FormField label="Dashboard body (JSON)">
                <Textarea rows={14} className="aws-code-editor" value={dashBody} onChange={({ detail }) => setDashBody(detail.value)} />
              </FormField>
            </SpaceBetween>
          </Container>
        </AwsCreatePage>
      );
    }
    return (
      <SpaceBetween size="l">
        <Table<CWDashboardEntry>
          {...dashCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={dashCol.headerCounter}
              info={<AwsInfoLink service="cloudwatch" view="dashboards" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => q.refetch()} />
                  <ButtonDropdown
                    disabled={dashCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") setDeleteDashModal([...dashCol.selectedItems]);
                    }}
                    items={[{ id: "delete", text: dashCol.selectedItems.length > 1 ? `Delete (${dashCol.selectedItems.length})` : "Delete" }]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => { setDashBody(sampleDashboardBody(activeRegion)); setDashOpen(true); }}>
                    Create dashboard
                  </Button>
                </SpaceBetween>
              }
            >
              Dashboards
            </Header>
          }
        />
        <AwsConfirmDeleteModal
          visible={deleteDashModal !== null}
          title={`Delete dashboard${(deleteDashModal?.length ?? 0) === 1 ? "" : "s"}`}
          resourceType="dashboard"
          resourceNames={(deleteDashModal ?? []).map((d) => d.DashboardName || "")}
          confirmWord={(deleteDashModal?.length ?? 0) === 1 ? deleteDashModal![0].DashboardName || "delete" : "delete"}
          loading={busy}
          onDismiss={() => setDeleteDashModal(null)}
          onConfirm={async () => {
            const items = deleteDashModal ?? [];
            if (items.length === 0) return;
            await run(`Deleted ${items.length} dashboard(s)`, async () => {
              await awsCloudWatchJson("DeleteDashboards", { DashboardNames: items.map((d) => d.DashboardName).filter(Boolean) }, activeRegion);
              dashCol.setSelectedItems([]);
              setDeleteDashModal(null);
            });
          }}
        />
        {errorBanner}
        {selectedDash && (
          <Container header={<Header variant="h2">{selectedDash.DashboardName}</Header>}>
            {dashDetailQ.isError ? (
              <Alert type="error">{String(dashDetailQ.error)}</Alert>
            ) : dashDetailQ.isLoading ? (
              <Box color="text-body-secondary">Loading…</Box>
            ) : (
              <CloudWatchDashboardCanvas
                dashboardName={selectedDash.DashboardName || "dashboard"}
                bodyJson={dashDetailQ.data?.DashboardBody ?? ""}
                region={activeRegion}
                onSaveBody={async (nextJson) => {
                  const name = selectedDash.DashboardName;
                  if (!name) return;
                  const label = `Saved dashboard ${name}`;
                  setBusy(true);
                  try {
                    await awsCloudWatchJson(
                      "PutDashboard",
                      { DashboardName: name, DashboardBody: nextJson },
                      activeRegion,
                    );
                    notifySuccess(label);
                    await qc.invalidateQueries({ queryKey: ["cw-overview"] });
                    await qc.invalidateQueries({ queryKey: ["cw-dash-detail"] });
                  } catch (e) {
                    notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
                    throw e;
                  } finally {
                    setBusy(false);
                  }
                }}
              />
            )}
          </Container>
        )}
      </SpaceBetween>
    );
  }

  // Log Group detail view
  if (activeGroup) {
    const streams = streamsQ.data?.logStreams ?? [];
    const events = eventsQ.data?.events ?? [];
    const mfs = metricFiltersQ.data?.metricFilters ?? [];
    return (
      <SpaceBetween size="l">
        <Header
          variant="h1"
          actions={
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => { setSelectedStream(null); setFilteredEvents(null); navigate("cloudwatch", "log-groups"); }}>Back</Button>
              <Button onClick={() => setRetOpen(true)}>Set retention</Button>
              <Button onClick={() => setStreamOpen(true)}>Create stream</Button>
              <Button iconName="refresh" onClick={() => { streamsQ.refetch(); eventsQ.refetch(); metricFiltersQ.refetch(); }} />
            </SpaceBetween>
          }
        >
          {activeGroup}
        </Header>
        <Tabs
          tabs={[
            {
              id: "streams",
              label: `Log streams (${streams.length})`,
              content: (
                <SpaceBetween size="m">
                  {streamsQ.isError && <Alert type="error">{String(streamsQ.error)}</Alert>}
                  <Table
                    loading={streamsQ.isLoading}
                    items={streams}
                    columnDefinitions={[
                      { id: "name", header: "Log stream", cell: (s) => <Link onFollow={() => setSelectedStream(s.logStreamName || null)}>{s.logStreamName}</Link> },
                      { id: "ts", header: "Last event", cell: (s) => formatEpochMs(s.lastEventTimestamp) },
                      {
                        id: "act",
                        header: "Actions",
                        cell: (s) => (
                          <SpaceBetween direction="horizontal" size="xs">
                            <Button
                              variant="inline-link"
                              onClick={() => { setSelectedStream(s.logStreamName || null); setPutEvOpen(true); }}
                            >
                              Put event
                            </Button>
                            <Button
                              variant="inline-link"
                              disabled={busy}
                              onClick={() =>
                                s.logStreamName &&
                                run(`Deleted stream ${s.logStreamName}`, async () => {
                                  await awsJson("logs", "Logs_20140328", "DeleteLogStream", { logGroupName: activeGroup, logStreamName: s.logStreamName }, "1.1", activeRegion);
                                  if (selectedStream === s.logStreamName) setSelectedStream(null);
                                })
                              }
                            >
                              Delete
                            </Button>
                          </SpaceBetween>
                        ),
                      },
                    ]}
                    empty={<Box textAlign="center">No log streams in this group.</Box>}
                  />
                  {selectedStream && (
                    <>
                      {eventsQ.isError && <Alert type="error">{String(eventsQ.error)}</Alert>}
                      <Table
                        loading={eventsQ.isLoading}
                        header={<Header variant="h2">Events: {selectedStream}</Header>}
                        items={events}
                        columnDefinitions={[
                          { id: "ts", header: "Timestamp", cell: (e) => formatEpochMs(e.timestamp) },
                          { id: "msg", header: "Message", cell: (e) => <span className="aws-mono">{e.message || ""}</span> },
                        ]}
                        empty={<Box textAlign="center">No events in this stream.</Box>}
                      />
                    </>
                  )}
                </SpaceBetween>
              ),
            },
            {
              id: "filter",
              label: "Filter events",
              content: (
                <SpaceBetween size="m">
                  <SpaceBetween direction="horizontal" size="xs">
                    <Input ariaLabel="Filter pattern" value={filterPattern} onChange={({ detail }) => setFilterPattern(detail.value)} placeholder="ERROR" />
                    <Button
                      variant="primary"
                      loading={busy}
                      onClick={async () => {
                        const reqId = ++filterReqRef.current;
                        setBusy(true);
                        try {
                          const res = await postLogsFilter({ logGroupName: activeGroup, filterPattern: filterPattern.trim(), region: activeRegion });
                          if (filterReqRef.current !== reqId) return;
                          setFilteredEvents(res.events ?? []);
                        } catch (e) {
                          if (filterReqRef.current !== reqId) return;
                          notifyError("FilterLogEvents failed", String(e));
                        } finally {
                          if (filterReqRef.current === reqId) setBusy(false);
                        }
                      }}
                    >
                      Filter
                    </Button>
                  </SpaceBetween>
                  <Table
                    items={filteredEvents ?? []}
                    columnDefinitions={[
                      { id: "st", header: "Stream", cell: (e) => e.logStreamName || "—" },
                      { id: "ts", header: "Timestamp", cell: (e) => formatEpochMs(e.timestamp) },
                      { id: "msg", header: "Message", cell: (e) => <span className="aws-mono">{e.message || ""}</span> },
                    ]}
                    empty={<Box textAlign="center" color="text-body-secondary">Run a filter to search log events across all streams.</Box>}
                  />
                </SpaceBetween>
              ),
            },
            {
              id: "metric-filters",
              label: `Metric filters (${mfs.length})`,
              content: (
                <SpaceBetween size="m">
                  {metricFiltersQ.isError && <Alert type="error">{String(metricFiltersQ.error)}</Alert>}
                  <Table
                    header={<Header actions={<Button variant="primary" onClick={() => setMfOpen(true)}>Create metric filter</Button>}>Metric filters</Header>}
                  items={mfs}
                  columnDefinitions={[
                    { id: "n", header: "Filter name", cell: (f) => f.filterName || "—" },
                    { id: "p", header: "Pattern", cell: (f) => <span className="aws-mono">{f.filterPattern || ""}</span> },
                    { id: "m", header: "Metric", cell: (f) => f.metricTransformations?.[0] ? `${f.metricTransformations[0].metricNamespace}/${f.metricTransformations[0].metricName}` : "—" },
                    {
                      id: "rm",
                      header: "Action",
                      cell: (f) => (
                        <Button
                          variant="inline-link"
                          disabled={busy}
                          onClick={() =>
                            f.filterName &&
                            run(`Deleted metric filter ${f.filterName}`, () =>
                              awsJson("logs", "Logs_20140328", "DeleteMetricFilter", { logGroupName: activeGroup, filterName: f.filterName }, "1.1", activeRegion),
                            )
                          }
                        >
                          Delete
                        </Button>
                      ),
                    },
                  ]}
                  empty={<Box textAlign="center">No metric filters configured.</Box>}
                />
                </SpaceBetween>
              ),
            },
            {
              id: "sub-filters",
              label: `Subscription filters (${subFiltersQ.data?.subscriptionFilters?.length ?? 0})`,
              content: (
                <SpaceBetween size="m">
                  <Table
                    header={<Header actions={<Button variant="primary" onClick={() => setSfOpen(true)}>Create subscription filter</Button>}>Subscription filters</Header>}
                    items={subFiltersQ.data?.subscriptionFilters ?? []}
                    columnDefinitions={[
                      { id: "n", header: "Filter name", cell: (f) => f.filterName || "—" },
                      { id: "p", header: "Pattern", cell: (f) => <span className="aws-mono">{f.filterPattern || "(all events)"}</span> },
                      { id: "d", header: "Destination ARN", cell: (f) => <AwsCopyableValue value={f.destinationArn} copyLabel="Destination ARN" /> },
                      {
                        id: "rm",
                        header: "Action",
                        cell: (f) => f.filterName ? (
                          <Button variant="inline-link" disabled={busy} onClick={() => setDelSubFilter(f.filterName!)}>Delete</Button>
                        ) : "—",
                      },
                    ]}
                    empty={<Box textAlign="center">No subscription filters configured.</Box>}
                  />
                </SpaceBetween>
              ),
            },
          ]}
        />

        <Modal visible={retOpen} onDismiss={() => setRetOpen(false)} header="Set retention policy" footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setRetOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => run("Updated retention policy", async () => { await awsJson("logs", "Logs_20140328", "PutRetentionPolicy", { logGroupName: activeGroup, retentionInDays: Number(retDays) }, "1.1", activeRegion); setRetOpen(false); })}>Save</Button></SpaceBetween></Box>}>
          <FormField label="Retention in days">
            <Select selectedOption={{ label: `${retDays} days`, value: retDays }} onChange={({ detail }) => setRetDays(detail.selectedOption.value || "7")} options={["1", "3", "7", "14", "30", "90", "365"].map((d) => ({ label: `${d} days`, value: d }))} />
          </FormField>
        </Modal>

        <Modal visible={streamOpen} onDismiss={() => setStreamOpen(false)} header="Create log stream" footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setStreamOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} disabled={!streamName.trim()} onClick={() => run("Created log stream", async () => { await awsJson("logs", "Logs_20140328", "CreateLogStream", { logGroupName: activeGroup, logStreamName: streamName.trim() }, "1.1", activeRegion); setStreamOpen(false); })}>Create</Button></SpaceBetween></Box>}>
          <FormField label="Log stream name"><Input value={streamName} onChange={({ detail }) => setStreamName(detail.value)} /></FormField>
        </Modal>

        <Modal visible={putEvOpen} onDismiss={() => setPutEvOpen(false)} header={`Put log event (${selectedStream || ""})`} footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setPutEvOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} disabled={!selectedStream || !evMsg.trim()} onClick={() => run("Published log event", async () => { await awsJson("logs", "Logs_20140328", "PutLogEvents", { logGroupName: activeGroup, logStreamName: selectedStream, logEvents: [{ timestamp: Date.now(), message: evMsg }] }, "1.1", activeRegion); setPutEvOpen(false); })}>Send</Button></SpaceBetween></Box>}>
          <FormField label="Message"><Textarea value={evMsg} onChange={({ detail }) => setEvMsg(detail.value)} rows={3} /></FormField>
        </Modal>

        <Modal visible={mfOpen} onDismiss={() => setMfOpen(false)} header="Create metric filter" footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setMfOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} disabled={!mfName.trim() || !mfMetric.trim() || !mfNs.trim()} onClick={() => run("Created metric filter", async () => { await awsJson("logs", "Logs_20140328", "PutMetricFilter", { logGroupName: activeGroup, filterName: mfName.trim(), filterPattern: mfPattern, metricTransformations: [{ metricName: mfMetric.trim(), metricNamespace: mfNs.trim(), metricValue: "1" }] }, "1.1", activeRegion); setMfOpen(false); })}>Create</Button></SpaceBetween></Box>}>
          <SpaceBetween size="m">
            <FormField label="Filter name"><Input value={mfName} onChange={({ detail }) => setMfName(detail.value)} /></FormField>
            <FormField label="Filter pattern"><Input value={mfPattern} onChange={({ detail }) => setMfPattern(detail.value)} /></FormField>
            <ColumnLayout columns={2}>
              <FormField label="Metric namespace"><Input value={mfNs} onChange={({ detail }) => setMfNs(detail.value)} /></FormField>
              <FormField label="Metric name"><Input value={mfMetric} onChange={({ detail }) => setMfMetric(detail.value)} /></FormField>
            </ColumnLayout>
          </SpaceBetween>
        </Modal>
        <Modal
          visible={sfOpen}
          onDismiss={() => setSfOpen(false)}
          header="Create subscription filter"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button onClick={() => setSfOpen(false)}>Cancel</Button>
                <Button
                  variant="primary"
                  loading={busy}
                  disabled={!sfName.trim() || !sfDest.trim()}
                  onClick={() =>
                    run("Created subscription filter", async () => {
                      await awsJson("logs", "Logs_20140328", "PutSubscriptionFilter", {
                        logGroupName: activeGroup,
                        filterName: sfName.trim(),
                        filterPattern: sfPattern,
                        destinationArn: sfDest.trim(),
                      }, "1.1", activeRegion);
                      setSfOpen(false);
                      setSfName("");
                      await subFiltersQ.refetch();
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
            <FormField label="Filter name"><Input value={sfName} onChange={({ detail }) => setSfName(detail.value)} placeholder="errors-to-lambda" /></FormField>
            <FormField label="Filter pattern"><Input value={sfPattern} onChange={({ detail }) => setSfPattern(detail.value)} placeholder="ERROR" /></FormField>
            <FormField label="Destination ARN (Lambda or Kinesis)"><Input value={sfDest} onChange={({ detail }) => setSfDest(detail.value)} placeholder="arn:aws:lambda:us-east-1:..." /></FormField>
          </SpaceBetween>
        </Modal>
        <AwsConfirmDeleteModal
          visible={delSubFilter !== null}
          title="Delete subscription filter"
          resourceType="subscription filter"
          resourceNames={delSubFilter ? [delSubFilter] : []}
          loading={busy}
          onDismiss={() => setDelSubFilter(null)}
          onConfirm={() => {
            const name = delSubFilter;
            if (!name) return;
            void run(`Deleted subscription filter ${name}`, async () => {
              await awsJson("logs", "Logs_20140328", "DeleteSubscriptionFilter", { logGroupName: activeGroup, filterName: name }, "1.1", activeRegion);
              setDelSubFilter(null);
              await subFiltersQ.refetch();
            });
          }}
        />
      </SpaceBetween>
    );
  }

  // Log Groups list view
  return (
    <SpaceBetween size="l">
      {errorBanner}
      <Table
        {...lgCol.tableProps}
        stickyHeader={false}
        header={
          <Header
            variant="h1"
            counter={lgCol.headerCounter}
            info={<AwsInfoLink service="cloudwatch" view="log-groups" />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => q.refetch()} />
                <ButtonDropdown
                  disabled={lgCol.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteLgsModal([...lgCol.selectedItems]);
                  }}
                  items={[{ id: "delete", text: lgCol.selectedItems.length > 1 ? `Delete (${lgCol.selectedItems.length})` : "Delete" }]}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => setLgOpen(true)}>Create log group</Button>
              </SpaceBetween>
            }
          >
            Log groups
          </Header>
        }
      />
      <Modal
        visible={lgOpen}
        onDismiss={() => setLgOpen(false)}
        header="Create log group"
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setLgOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => run("Created log group", async () => { await awsJson("logs", "Logs_20140328", "CreateLogGroup", { logGroupName: lgName.trim() }, "1.1", activeRegion); setLgOpen(false); })}>Create</Button></SpaceBetween></Box>}
      >
        <FormField label="Log group name"><Input value={lgName} onChange={({ detail }) => setLgName(detail.value)} /></FormField>
      </Modal>
      <AwsConfirmDeleteModal
        visible={deleteLgsModal !== null}
        title={`Delete log group${(deleteLgsModal?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="log group"
        resourceNames={(deleteLgsModal ?? []).map((g) => g.logGroupName || "")}
        confirmWord={(deleteLgsModal?.length ?? 0) === 1 ? deleteLgsModal![0].logGroupName || "delete" : "delete"}
        loading={busy}
        onDismiss={() => setDeleteLgsModal(null)}
        onConfirm={async () => {
          const items = deleteLgsModal ?? [];
          if (items.length === 0) return;
          await run(`Deleted ${items.length} log group(s)`, async () => {
            for (const g of items) {
              if (g.logGroupName) await awsJson("logs", "Logs_20140328", "DeleteLogGroup", { logGroupName: g.logGroupName }, "1.1", activeRegion);
            }
            lgCol.setSelectedItems([]);
            setDeleteLgsModal(null);
          });
        }}
      />
    </SpaceBetween>
  );
}
