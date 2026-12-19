import { useEffect, useRef, useState } from "react";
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
import {
  fetchXRayOverview,
  fetchXRayTrace,
  type XRayGroup,
  type XRayServiceNode,
  type XRayTraceSummary,
} from "../api";
import { awsRest, prettyJson } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { XRayServiceMap } from "../components/XRayServiceMap";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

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

export function XRayPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel, splitPanelOpen } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "traces" || route.view === "groups" ? route.view : "service-map";

  const [minutes, setMinutes] = useState("60");
  const [selectedNodeId, setSelectedNodeId] = useState<number | null>(null);
  const [selectedTrace, setSelectedTrace] = useState<XRayTraceSummary | null>(null);
  const [panelOpenNonce, setPanelOpenNonce] = useState(0);
  const splitOpenRef = useRef(splitPanelOpen);
  splitOpenRef.current = splitPanelOpen;
  const lastTraceRef = useRef<string | null>(null);
  const [selectedGroup, setSelectedGroup] = useState<XRayGroup | null>(null);

  const [grpOpen, setGrpOpen] = useState(false);
  const [grpName, setGrpName] = useState("errors-only");
  const [grpFilter, setGrpFilter] = useState("fault = true");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    setSelectedNodeId(null);
    setSelectedTrace(null);
    setSelectedGroup(null);
    setGrpOpen(false);
    lastTraceRef.current = null;
    clearSplitPanel();
  }, [activeRegion, view, clearSplitPanel]);

  const q = useQuery({
    queryKey: ["xray-overview", activeRegion, minutes],
    queryFn: () => fetchXRayOverview(Number(minutes) || 60, activeRegion),
  });
  const traceDetailQ = useQuery({
    queryKey: ["xray-trace", activeRegion, selectedTrace?.Id],
    queryFn: () => fetchXRayTrace(selectedTrace!.Id, activeRegion),
    enabled: Boolean(view === "traces" && selectedTrace?.Id),
  });

  const traces = q.data?.trace_summaries ?? [];
  const groups = q.data?.groups ?? [];
  const services = q.data?.service_graph ?? [];
  const selectedNode = selectedNodeId !== null ? services.find((n) => n.ReferenceId === selectedNodeId) ?? null : null;

  const traceCol = useResourceCollection({
    items: traces,
    filterText: (t) => `${t.Id} ${t.Http?.HttpURL || ""} ${t.Http?.HttpMethod || ""}`,
    resetKey: activeRegion,
  });
  const groupCol = useResourceCollection({
    items: groups,
    filterText: (g) => `${g.GroupName} ${g.FilterExpression || ""}`,
    resetKey: activeRegion,
  });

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
                  <pre className="aws-mono" style={{ margin: 0, fontSize: 11.5, overflowX: "auto" }}>
                    {prettyJson(seg.Document || "{}")}
                  </pre>
                </Container>
              );
            })}
          </SpaceBetween>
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
    return (
      <SpaceBetween size="l">
        {errorBanner}
        <Table<XRayGroup>
          loading={q.isLoading}
          selectionType="single"
          selectedItems={selectedGroup ? groups.filter((g) => g.GroupName === selectedGroup.GroupName) : []}
          onSelectionChange={({ detail }) => setSelectedGroup(detail.selectedItems[0] || null)}
          trackBy="GroupName"
          header={
            <Header
              variant="h1"
              counter={`(${groupCol.filteredItems.length}/${groups.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => q.refetch()} />
                  <Button
                    disabled={!selectedGroup || selectedGroup.GroupName === "Default" || busy}
                    onClick={() =>
                      selectedGroup &&
                      run(`Deleted group ${selectedGroup.GroupName}`, async () => {
                        await awsRest("xray", "DeleteGroup", "POST", "/DeleteGroup", {
                          body: selectedGroup.GroupARN ? { GroupARN: selectedGroup.GroupARN } : { GroupName: selectedGroup.GroupName },
                          region: activeRegion,
                        });
                        setSelectedGroup(null);
                      })
                    }
                  >
                    Delete
                  </Button>
                  <Button variant="primary" onClick={() => setGrpOpen(true)}>Create group</Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="xray" size="md" /><span>Groups</span></span>
            </Header>
          }
          filter={groupCol.filterControl("Filter groups")}
          pagination={groupCol.paginationControl()}
          preferences={groupCol.preferencesControl()}
          items={groupCol.pageItems}
          columnDefinitions={[
            { id: "n", header: "Group name", cell: (g) => <ResourceLabel type="xray-group" name={g.GroupName} /> },
            { id: "f", header: "Filter expression", cell: (g) => <span className="aws-mono">{g.FilterExpression || "—"}</span> },
            { id: "arn", header: "ARN", cell: (g) => <span className="aws-mono">{g.GroupARN || "—"}</span> },
          ]}
          empty={<Box textAlign="center">No X-Ray groups found.</Box>}
        />
        <Modal
          visible={grpOpen}
          onDismiss={() => setGrpOpen(false)}
          header="Create X-Ray group"
          footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setGrpOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} disabled={!grpName.trim()} onClick={() => run(`Created group ${grpName.trim()}`, async () => { await awsRest("xray", "CreateGroup", "POST", "/CreateGroup", { body: { GroupName: grpName.trim(), FilterExpression: grpFilter.trim() }, region: activeRegion }); setGrpOpen(false); })}>Create</Button></SpaceBetween></Box>}
        >
          <SpaceBetween size="m">
            <FormField label="Group name"><Input value={grpName} onChange={({ detail }) => setGrpName(detail.value)} /></FormField>
            <FormField label="Filter expression"><Input value={grpFilter} onChange={({ detail }) => setGrpFilter(detail.value)} /></FormField>
          </SpaceBetween>
        </Modal>
      </SpaceBetween>
    );
  }

  if (view === "traces") {
    return (
      <SpaceBetween size="l">
        {errorBanner}
        <Table<XRayTraceSummary>
          loading={q.isLoading}
          selectionType="single"
          selectedItems={selectedTrace ? traces.filter((t) => t.Id === selectedTrace.Id) : []}
          onSelectionChange={({ detail }) => {
            const next = detail.selectedItems[0] || null;
            setSelectedTrace(next);
            if (next) {
              lastTraceRef.current = null;
              setPanelOpenNonce((n) => n + 1);
            }
          }}
          trackBy="Id"
          header={
            <Header
              variant="h1"
              counter={`(${traceCol.filteredItems.length}/${traces.length})`}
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
              <span className="aws-page-title-wrap"><ServiceIcon id="xray" size="md" /><span>Traces</span></span>
            </Header>
          }
          filter={traceCol.filterControl("Filter traces")}
          pagination={traceCol.paginationControl()}
          preferences={traceCol.preferencesControl()}
          items={traceCol.pageItems}
          columnDefinitions={[
            {
              id: "id",
              header: "Trace ID",
              cell: (t) => (
                <ResourceLabel type="trace">
                  <Link
                    onFollow={() => {
                      setSelectedTrace(t);
                      lastTraceRef.current = null;
                      setPanelOpenNonce((n) => n + 1);
                    }}
                  >
                    {t.Id}
                  </Link>
                </ResourceLabel>
              ),
            },
            { id: "dur", header: "Duration", cell: (t) => (t.Duration != null ? `${(t.Duration * 1000).toFixed(1)} ms` : "—") },
            { id: "http", header: "HTTP", cell: (t) => (t.Http ? `${t.Http.HttpMethod || ""} ${t.Http.HttpStatus ?? ""}` : "—") },
            {
              id: "st",
              header: "Health",
              cell: (t) =>
                t.HasFault ? <StatusIndicator type="error">Fault</StatusIndicator> : t.HasError ? <StatusIndicator type="warning">Error</StatusIndicator> : <StatusIndicator type="success">OK</StatusIndicator>,
            },
          ]}
          empty={<Box textAlign="center">No trace summaries in the selected window.</Box>}
        />
      </SpaceBetween>
    );
  }

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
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
        <span className="aws-page-title-wrap"><ServiceIcon id="xray" size="md" /><span>Service map</span></span>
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
