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
import {
  fetchXRayOverview,
  fetchXRayTrace,
  type XRayGroup,
  type XRayServiceNode,
  type XRayTraceSummary,
} from "../api";
import { awsRest, prettyJson } from "../awsClient";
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
  const [busy, setBusy] = useState(false);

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
              <span className="aws-page-title-wrap"><ServiceIcon id="xray" size="md" /><span>Groups</span></span>
            </Header>
          }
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
              <span className="aws-page-title-wrap"><ServiceIcon id="xray" size="md" /><span>Traces</span></span>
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
