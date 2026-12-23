import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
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
import {
  fetchXRayOverview,
  fetchXRayTrace,
  type XRayGroup,
  type XRayServiceNode,
  type XRayTraceSummary,
} from "../api";
import { awsRest, prettyJson } from "../awsClient";
import { CodeEditorPanel } from "../components/CodeEditorPanel";
import { ResourceLabel } from "../components/ResourceTable";
import { XRayServiceMap } from "../components/XRayServiceMap";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";

function buildSampleSegments() {
  const nowSec = Math.floor(Date.now() / 1000);
  const hexTime = nowSec.toString(16).padStart(8, "0");
  const rand = Math.floor(Math.random() * 0xffffffffffff).toString(16).padStart(24, "0");
  const traceId = `1-${hexTime}-${rand}`;
  const seg1 = JSON.stringify({
    name: "frontend",
    id: "1111111111111111",
    trace_id: traceId,
    start_time: nowSec - 0.5,
    end_time: nowSec - 0.2,
    http: { request: { method: "GET", url: "http://app/checkout" }, response: { status: 200 } },
    subsegments: [{ id: "2222222222222222", name: "orders-api", start_time: nowSec - 0.45, end_time: nowSec - 0.25, namespace: "remote" }],
  });
  const seg2 = JSON.stringify({
    name: "orders-api",
    id: "3333333333333333",
    parent_id: "2222222222222222",
    trace_id: traceId,
    start_time: nowSec - 0.44,
    end_time: nowSec - 0.26,
    http: { request: { method: "POST", url: "http://orders/create" }, response: { status: 200 } },
  });
  return [seg1, seg2];
}

interface SamplingRuleRecord {
  SamplingRule?: {
    RuleName?: string;
    RuleARN?: string;
    Priority?: number;
    FixedRate?: number;
    ReservoirSize?: number;
    Host?: string;
    HTTPMethod?: string;
    URLPath?: string;
    ServiceName?: string;
  };
}

interface WaterfallRow {
  id: string;
  name: string;
  depth: number;
  start: number;
  end: number;
  fault: boolean;
  error: boolean;
}

function collectWaterfallRows(segs: Array<{ Id?: string; Document?: string }>): WaterfallRow[] {
  const rows: WaterfallRow[] = [];
  const walk = (node: Record<string, unknown>, depth: number, fallbackId: string) => {
    const start = typeof node.start_time === "number" ? node.start_time : 0;
    const end = typeof node.end_time === "number" ? node.end_time : start;
    rows.push({
      id: String(node.id || fallbackId),
      name: String(node.name || fallbackId),
      depth,
      start,
      end: Math.max(start, end),
      fault: Boolean(node.fault),
      error: Boolean(node.error),
    });
    if (Array.isArray(node.subsegments)) {
      node.subsegments.forEach((sub, idx) => {
        if (sub && typeof sub === "object") {
          walk(sub as Record<string, unknown>, depth + 1, `${fallbackId}-${idx}`);
        }
      });
    }
  };
  segs.forEach((s, idx) => {
    try {
      const parsed = JSON.parse(s.Document || "{}");
      if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
        walk(parsed as Record<string, unknown>, 0, s.Id || `seg-${idx}`);
      }
    } catch {
      // ignore malformed segment
    }
  });
  return rows;
}

export function XRayPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel, splitPanelOpen } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "traces" || route.view === "groups" ? route.view : "service-map";
  useLayoutContentType(view === "service-map" ? "default" : "table");

  const [minutes, setMinutes] = useState("60");
  const [selectedNodeId, setSelectedNodeId] = useState<number | null>(null);
  const [panelOpenNonce, setPanelOpenNonce] = useState(0);
  const splitOpenRef = useRef(splitPanelOpen);
  splitOpenRef.current = splitPanelOpen;
  const lastTraceRef = useRef<string | null>(null);

  const [grpOpen, setGrpOpen] = useState(false);
  const [grpName, setGrpName] = useState("errors-only");
  const [grpFilter, setGrpFilter] = useState("fault = true");
  const [deleteGroupsModal, setDeleteGroupsModal] = useState<XRayGroup[] | null>(null);
  const [srName, setSrName] = useState("");
  const [srRate, setSrRate] = useState("0.05");
  const [srModalOpen, setSrModalOpen] = useState(false);
  const [delSamplingRule, setDelSamplingRule] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const samplingQ = useQuery({
    queryKey: ["xray-sampling", activeRegion],
    queryFn: () => awsRest<{ SamplingRuleRecords?: SamplingRuleRecord[] }>("xray", "GetSamplingRules", "POST", "/GetSamplingRules", { body: {}, region: activeRegion, parseJson: true }),
    enabled: view === "groups",
  });
  const samplingRules = samplingQ.data?.SamplingRuleRecords ?? [];

  const q = useQuery({
    queryKey: ["xray-overview", activeRegion, minutes],
    queryFn: () => fetchXRayOverview(Number(minutes) || 60, activeRegion),
  });

  const traces = q.data?.trace_summaries ?? [];
  const groups = q.data?.groups ?? [];
  const services = q.data?.service_graph ?? [];
  const selectedNode = selectedNodeId !== null ? services.find((n) => n.ReferenceId === selectedNodeId) ?? null : null;

  const selectRef = useRef<{
    trace?: (items: readonly XRayTraceSummary[]) => void;
  }>({});

  const traceColumns = useMemo<AwsColumnDef<XRayTraceSummary>[]>(
    () => [
      {
        id: "id",
        header: "Trace ID",
        alwaysVisible: true,
        sortValue: (t) => t.Id,
        cell: (t) => (
          <ResourceLabel type="trace">
            <AwsCopyableValue
              value={t.Id}
              copyLabel="Trace ID"
              onFollow={() => {
                selectRef.current.trace?.([t]);
                lastTraceRef.current = null;
                setPanelOpenNonce((n) => n + 1);
              }}
            />
          </ResourceLabel>
        ),
      },
      { id: "dur", header: "Duration", sortValue: (t) => t.Duration ?? 0, cell: (t) => (t.Duration != null ? `${(t.Duration * 1000).toFixed(1)} ms` : "—") },
      { id: "http", header: "HTTP", sortValue: (t) => t.Http?.HttpStatus ?? 0, cell: (t) => (t.Http ? `${t.Http.HttpMethod || ""} ${t.Http.HttpStatus ?? ""}` : "—") },
      {
        id: "st",
        header: "Health",
        sortValue: (t) => (t.HasFault ? "Fault" : t.HasError ? "Error" : "OK"),
        cell: (t) =>
          t.HasFault ? <StatusIndicator type="error">Fault</StatusIndicator> : t.HasError ? <StatusIndicator type="warning">Error</StatusIndicator> : <StatusIndicator type="success">OK</StatusIndicator>,
      },
    ],
    [],
  );

  const groupColumns = useMemo<AwsColumnDef<XRayGroup>[]>(
    () => [
      { id: "n", header: "Group name", alwaysVisible: true, sortValue: (g) => g.GroupName || "", cell: (g) => <ResourceLabel type="xray-group" name={g.GroupName} /> },
      { id: "f", header: "Filter expression", sortValue: (g) => g.FilterExpression || "", cell: (g) => <span className="aws-mono">{g.FilterExpression || "—"}</span> },
      { id: "arn", header: "ARN", sortValue: (g) => g.GroupARN || "", cell: (g) => <AwsCopyableValue value={g.GroupARN} copyLabel="Group ARN" /> },
    ],
    [],
  );

  const traceCol = useAwsCollection<XRayTraceSummary>({
    items: traces,
    columnDefinitions: traceColumns,
    trackBy: (t) => t.Id,
    storageKey: "xray.traces",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter traces",
    filteringProperties: [
      { key: "id", propertyLabel: "Trace ID", getValue: (t) => t.Id },
      { key: "health", propertyLabel: "Health", getValue: (t) => (t.HasFault ? "Fault" : t.HasError ? "Error" : "OK") },
      { key: "method", propertyLabel: "HTTP method", getValue: (t) => t.Http?.HttpMethod },
      { key: "status", propertyLabel: "HTTP status", getValue: (t) => t.Http?.HttpStatus },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No traces",
    emptySubtitle: "No trace summaries in the selected window.",
    tableLabel: "X-Ray traces",
  });

  const groupCol = useAwsCollection<XRayGroup>({
    items: groups,
    columnDefinitions: groupColumns,
    trackBy: (g) => g.GroupName || g.GroupARN || "",
    storageKey: "xray.groups",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter groups",
    filteringProperties: [
      { key: "name", propertyLabel: "Group name", getValue: (g) => g.GroupName },
      { key: "filter", propertyLabel: "Filter expression", getValue: (g) => g.FilterExpression },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No groups",
    emptySubtitle: "No X-Ray groups found.",
    emptyAction: <Button variant="primary" onClick={() => setGrpOpen(true)}>Create group</Button>,
    tableLabel: "X-Ray groups",
  });

  selectRef.current = { trace: traceCol.setSelectedItems };

  const selectedTrace = traceCol.selectedItems.length === 1 ? traceCol.selectedItems[0] : null;
  const traceDetailQ = useQuery({
    queryKey: ["xray-trace", activeRegion, selectedTrace?.Id],
    queryFn: () => fetchXRayTrace(selectedTrace!.Id, activeRegion),
    enabled: Boolean(view === "traces" && selectedTrace?.Id),
  });

  useEffect(() => {
    setSelectedNodeId(null);
    traceCol.setSelectedItems([]);
    groupCol.setSelectedItems([]);
    setGrpOpen(false);
    lastTraceRef.current = null;
    clearSplitPanel();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeRegion, view, clearSplitPanel]);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      await qc.invalidateQueries({ queryKey: ["xray-overview"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (view !== "traces" || !selectedTrace) {
      if (view === "traces") {
        lastTraceRef.current = null;
        clearSplitPanel();
      }
      return;
    }
    const isNew = lastTraceRef.current !== selectedTrace.Id;
    lastTraceRef.current = selectedTrace.Id;
    const segs = traceDetailQ.data?.Traces?.[0]?.Segments ?? [];
    const wfRows = collectWaterfallRows(segs);
    const minStart = wfRows.length > 0 ? Math.min(...wfRows.map((r) => r.start)) : 0;
    const maxEnd = wfRows.length > 0 ? Math.max(...wfRows.map((r) => r.end)) : minStart;
    const span = Math.max(0.001, maxEnd - minStart);
    setSplitPanel({
      open: isNew ? true : splitOpenRef.current,
      header: `Trace: ${selectedTrace.Id}`,
      content: (
        <SpaceBetween size="m">
          <KeyValuePairs
            columns={3}
            items={[
              { label: "Duration", value: selectedTrace.Duration != null ? `${(selectedTrace.Duration * 1000).toFixed(1)} ms` : "—" },
              { label: "HTTP status", value: selectedTrace.Http?.HttpStatus ?? "—" },
              { label: "Segments", value: String(segs.length) },
            ]}
          />
          {traceDetailQ.isLoading && <StatusIndicator type="loading">Loading trace segments…</StatusIndicator>}
          {traceDetailQ.isError && <Alert type="error">{String(traceDetailQ.error)}</Alert>}
          <Tabs
            tabs={[
              {
                id: "waterfall",
                label: `Timeline (${wfRows.length})`,
                content: wfRows.length === 0 ? (
                  <Box color="text-body-secondary">No timed segments in this trace.</Box>
                ) : (
                  <SpaceBetween size="xs">
                    {wfRows.map((row) => {
                      const leftPct = Math.max(0, ((row.start - minStart) / span) * 100);
                      const widthPct = Math.max(2, ((row.end - row.start) / span) * 100);
                      const barColor = row.fault ? "#d13212" : row.error ? "#df8020" : "#037f0c";
                      const durMs = ((row.end - row.start) * 1000).toFixed(1);
                      return (
                        <div key={`${row.id}-${row.depth}-${row.start}`} style={{ display: "grid", gridTemplateColumns: "180px 1fr 72px", gap: 8, alignItems: "center", fontSize: 12 }}>
                          <div style={{ paddingLeft: row.depth * 14, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>
                            {row.name}
                          </div>
                          <div style={{ position: "relative", height: 14, background: "var(--color-background-control-disabled, #eaeded)", borderRadius: 3 }}>
                            <div style={{ position: "absolute", left: `${leftPct}%`, width: `${Math.min(100 - leftPct, widthPct)}%`, top: 2, bottom: 2, background: barColor, borderRadius: 2 }} />
                          </div>
                          <div style={{ textAlign: "right", fontFamily: "monospace" }}>{durMs} ms</div>
                        </div>
                      );
                    })}
                  </SpaceBetween>
                ),
              },
              {
                id: "raw",
                label: "Raw segments",
                content: (
                  <SpaceBetween size="xs">
                    {segs.map((seg, i) => {
                      let doc: Record<string, unknown> = {};
                      try {
                        const parsed = JSON.parse(seg.Document || "{}");
                        if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
                          doc = parsed as Record<string, unknown>;
                        }
                      } catch {
                        // leave raw
                      }
                      return (
                        <Container key={seg.Id || i} header={<Header variant="h3">{String(doc.name || seg.Id || `Segment ${i + 1}`)}</Header>}>
                          <CodeEditorPanel readOnly language="json" value={prettyJson(seg.Document || "{}")} rows={8} />
                        </Container>
                      );
                    })}
                  </SpaceBetween>
                ),
              },
            ]}
          />
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, selectedTrace, traceDetailQ.data, traceDetailQ.isLoading, traceDetailQ.isError, traceDetailQ.error, panelOpenNonce]);

  const errEntries = Object.entries(q.data?.errors ?? {});
  const errorBanner = (
    <>
      {q.isError && <Alert type="error">{String(q.error)}</Alert>}
      {errEntries.length > 0 && (
        <Alert type="warning" header="X-Ray reported errors">
          {errEntries.map(([k, v]) => (
            <div key={k}><strong>{k}:</strong> {v}</div>
          ))}
        </Alert>
      )}
    </>
  );

  if (view === "groups") {
    const deletableGroups = groupCol.selectedItems.filter((g) => g.GroupName !== "Default");
    if (grpOpen) {
      return (
        <AwsCreatePage
          title="Create X-Ray group"
          description="Use filter expressions to group traces and generate focused service maps."
          service="xray"
          view="groups"
          iconId="xray"
          submitLabel="Create"
          loading={busy}
          submitDisabled={!grpName.trim()}
          onCancel={() => setGrpOpen(false)}
          onSubmit={() =>
            void run(`Created group ${grpName.trim()}`, async () => {
              await awsRest("xray", "CreateGroup", "POST", "/CreateGroup", { body: { GroupName: grpName.trim(), FilterExpression: grpFilter.trim() }, region: activeRegion });
              setGrpOpen(false);
            })
          }
        >
          <Container header={<Header variant="h2">Group details</Header>}>
            <SpaceBetween size="m">
              <FormField label="Group name">
                <Input value={grpName} onChange={({ detail }) => setGrpName(detail.value)} />
              </FormField>
              <FormField label="Filter expression">
                <Input value={grpFilter} onChange={({ detail }) => setGrpFilter(detail.value)} />
              </FormField>
            </SpaceBetween>
          </Container>
        </AwsCreatePage>
      );
    }
    return (
      <SpaceBetween size="l">
        {errorBanner}
        <Table<XRayGroup>
          {...groupCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={groupCol.headerCounter}
              info={<AwsInfoLink service="xray" view="groups" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => q.refetch()} />
                  <ButtonDropdown
                    disabled={deletableGroups.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") setDeleteGroupsModal([...deletableGroups]);
                    }}
                    items={[{ id: "delete", text: deletableGroups.length > 1 ? `Delete (${deletableGroups.length})` : "Delete" }]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => setGrpOpen(true)}>Create group</Button>
                </SpaceBetween>
              }
            >
              Groups
            </Header>
          }
        />
        <Container
          header={
            <Header
              variant="h2"
              counter={`(${samplingRules.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh sampling rules" onClick={() => void samplingQ.refetch()} />
                  <Button onClick={() => { setSrName(""); setSrRate("0.05"); setSrModalOpen(true); }}>Create sampling rule</Button>
                </SpaceBetween>
              }
            >
              Sampling rules
            </Header>
          }
        >
          <Table
            variant="embedded"
            loading={samplingQ.isLoading}
            items={samplingRules}
            columnDefinitions={[
              { id: "name", header: "Rule name", cell: (r) => r.SamplingRule?.RuleName || "—" },
              { id: "prio", header: "Priority", cell: (r) => String(r.SamplingRule?.Priority ?? 1000) },
              { id: "rate", header: "Fixed rate", cell: (r) => String(r.SamplingRule?.FixedRate ?? 0) },
              { id: "res", header: "Reservoir", cell: (r) => String(r.SamplingRule?.ReservoirSize ?? 0) },
              {
                id: "act",
                header: "Actions",
                cell: (r) => r.SamplingRule?.RuleName && r.SamplingRule.RuleName !== "Default" ? (
                  <Button variant="inline-link" onClick={() => setDelSamplingRule(r.SamplingRule!.RuleName!)}>Delete</Button>
                ) : "—",
              },
            ]}
            empty={<Box color="text-body-secondary">No custom sampling rules configured.</Box>}
          />
        </Container>
        <Modal
          visible={srModalOpen}
          onDismiss={() => setSrModalOpen(false)}
          header="Create sampling rule"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="link" onClick={() => setSrModalOpen(false)}>Cancel</Button>
                <Button
                  variant="primary"
                  loading={busy}
                  disabled={!srName.trim()}
                  onClick={() =>
                    void run(`Created sampling rule ${srName.trim()}`, async () => {
                      await awsRest("xray", "CreateSamplingRule", "POST", "/CreateSamplingRule", {
                        region: activeRegion,
                        body: {
                          SamplingRule: {
                            RuleName: srName.trim(),
                            Priority: 100,
                            FixedRate: Math.max(0, Math.min(1, Number(srRate) || 0.05)),
                            ReservoirSize: 1,
                            ServiceName: "*",
                            ServiceType: "*",
                            Host: "*",
                            HTTPMethod: "*",
                            URLPath: "*",
                            Version: 1,
                            ResourceARN: "*",
                          },
                        },
                      });
                      setSrModalOpen(false);
                      await samplingQ.refetch();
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
            <FormField label="Rule name"><Input value={srName} onChange={({ detail }) => setSrName(detail.value)} placeholder="api-sampling" /></FormField>
            <FormField label="Fixed rate (0.0 – 1.0)"><Input type="number" value={srRate} onChange={({ detail }) => setSrRate(detail.value)} /></FormField>
          </SpaceBetween>
        </Modal>
        <AwsConfirmDeleteModal
          visible={delSamplingRule !== null}
          title="Delete sampling rule"
          resourceType="sampling rule"
          resourceNames={delSamplingRule ? [delSamplingRule] : []}
          loading={busy}
          onDismiss={() => setDelSamplingRule(null)}
          onConfirm={() => {
            const name = delSamplingRule;
            if (!name) return;
            void run(`Deleted sampling rule ${name}`, async () => {
              await awsRest("xray", "DeleteSamplingRule", "POST", "/DeleteSamplingRule", { body: { RuleName: name }, region: activeRegion });
              setDelSamplingRule(null);
              await samplingQ.refetch();
            });
          }}
        />
        <AwsConfirmDeleteModal
          visible={deleteGroupsModal !== null}
          title={`Delete group${(deleteGroupsModal?.length ?? 0) === 1 ? "" : "s"}`}
          resourceType="X-Ray group"
          resourceNames={(deleteGroupsModal ?? []).map((g) => g.GroupName || "")}
          confirmWord={(deleteGroupsModal?.length ?? 0) === 1 ? deleteGroupsModal![0].GroupName || "delete" : "delete"}
          loading={busy}
          onDismiss={() => setDeleteGroupsModal(null)}
          onConfirm={async () => {
            const items = deleteGroupsModal ?? [];
            if (items.length === 0) return;
            await run(`Deleted ${items.length} group(s)`, async () => {
              for (const g of items) {
                await awsRest("xray", "DeleteGroup", "POST", "/DeleteGroup", {
                  body: g.GroupARN ? { GroupARN: g.GroupARN } : { GroupName: g.GroupName },
                  region: activeRegion,
                });
              }
              groupCol.setSelectedItems([]);
              setDeleteGroupsModal(null);
            });
          }}
        />
      </SpaceBetween>
    );
  }

  if (view === "traces") {
    return (
      <SpaceBetween size="l">
        {errorBanner}
        <Table<XRayTraceSummary>
          {...traceCol.tableProps}
          stickyHeader={false}
          onSelectionChange={({ detail }) => {
            traceCol.setSelectedItems(detail.selectedItems);
            if (detail.selectedItems.length === 1) {
              lastTraceRef.current = null;
              setPanelOpenNonce((n) => n + 1);
            }
          }}
          header={
            <Header
              variant="h1"
              counter={traceCol.headerCounter}
              info={<AwsInfoLink service="xray" view="traces" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Select
                    ariaLabel="Trace time range"
                    selectedOption={{ label: `Last ${minutes}m`, value: minutes }}
                    onChange={({ detail }) => setMinutes(detail.selectedOption.value || "60")}
                    options={["15", "60", "360", "1440"].map((v) => ({ label: `Last ${v}m`, value: v }))}
                  />
                  <Button iconName="refresh" onClick={() => q.refetch()} />
                </SpaceBetween>
              }
            >
              Traces
            </Header>
          }
        />
      </SpaceBetween>
    );
  }

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        info={<AwsInfoLink service="xray" view="service-map" />}
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            <Select
              ariaLabel="Service map time range"
              selectedOption={{ label: `Last ${minutes}m`, value: minutes }}
              onChange={({ detail }) => setMinutes(detail.selectedOption.value || "60")}
              options={["15", "60", "360", "1440"].map((v) => ({ label: `Last ${v}m`, value: v }))}
            />
            <Button iconName="refresh" onClick={() => q.refetch()} />
            <Button
              variant="primary"
              loading={busy}
              onClick={() =>
                run("Published sample trace", () =>
                  awsRest("xray", "PutTraceSegments", "POST", "/TraceSegments", {
                    body: { TraceSegmentDocuments: buildSampleSegments() },
                    region: activeRegion,
                  }),
                )
              }
            >
              Put sample trace
            </Button>
          </SpaceBetween>
        }
      >
        Service map
      </Header>
      {errorBanner}
      <Container>
        <XRayServiceMap services={services} selectedId={selectedNode?.ReferenceId} onSelect={(n: XRayServiceNode) => setSelectedNodeId(n.ReferenceId)} />
      </Container>
      {selectedNode && (
        <Container header={<Header variant="h2">{selectedNode.Name}</Header>}>
          <KeyValuePairs
            columns={4}
            items={[
              { label: "Type", value: selectedNode.Type || (selectedNode.Root ? "root" : "service") },
              { label: "State", value: selectedNode.State || "—" },
              { label: "Total requests", value: String(selectedNode.SummaryStatistics?.TotalCount ?? 0) },
              { label: "Faults / Errors", value: `${selectedNode.SummaryStatistics?.FaultStatistics?.TotalCount ?? 0} / ${selectedNode.SummaryStatistics?.ErrorStatistics?.TotalCount ?? 0}` },
            ]}
          />
        </Container>
      )}
    </SpaceBetween>
  );
}
