import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import Checkbox from "@cloudscape-design/components/checkbox";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import CopyToClipboard from "@cloudscape-design/components/copy-to-clipboard";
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
  fetchCloudTrailDetail,
  fetchCloudTrailEventsFiltered,
  type AuditEventRecord,
} from "../api";
import { awsJson, prettyJson } from "../awsClient";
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
import { ServiceIcon } from "../icons/ServiceIcons";

interface TrailEntry {
  Name?: string;
  S3BucketName?: string;
  TrailARN?: string;
  IsMultiRegionTrail?: boolean;
  LogFileValidationEnabled?: boolean;
}

export function CloudTrailPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel, splitPanelOpen } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "trails" ? "trails" : "events";
  useLayoutContentType("table");

  const [svcFilter, setSvcFilter] = useState("");
  const [actFilter, setActFilter] = useState("");
  const [userFilter, setUserFilter] = useState("");
  const [statusFilter, setStatusFilter] = useState("");
  const [regionFilter, setRegionFilter] = useState("");

  const [panelOpenNonce, setPanelOpenNonce] = useState(0);
  const splitOpenRef = useRef(splitPanelOpen);
  splitOpenRef.current = splitPanelOpen;
  const lastPanelKeyRef = useRef<string | null>(null);

  const [trailOpen, setTrailOpen] = useState(false);
  const [trailName, setTrailName] = useState("arena-trail");
  const [s3Bucket, setS3Bucket] = useState("");
  const [multiRegion, setMultiRegion] = useState(false);
  const [logValidation, setLogValidation] = useState(false);

  const [editTrailOpen, setEditTrailOpen] = useState(false);
  const [editMulti, setEditMulti] = useState(false);
  const [editVal, setEditVal] = useState(false);
  const [selRW, setSelRW] = useState("All");
  const [selMgmt, setSelMgmt] = useState(true);
  const [deleteTrailsModal, setDeleteTrailsModal] = useState<TrailEntry[] | null>(null);
  // CloudTrail Lake state (T66)
  const [edsName, setEdsName] = useState("");
  const [lakeSQL, setLakeSQL] = useState("SELECT * FROM security-lake LIMIT 20");
  const [lakeRows, setLakeRows] = useState<Array<Record<string, string>>>([]);
  const edsQ = useQuery({
    queryKey: ["cloudtrail-eds", activeRegion],
    queryFn: () =>
      awsJson<{ EventDataStores?: Array<{ EventDataStoreArn: string; Name: string; Status: string; RetentionPeriod: number }> }>(
        "cloudtrail", "CloudTrail_20131101", "ListEventDataStores", {}, "1.1", activeRegion,
      ),
    enabled: view === "events",
  });

  const [busy, setBusy] = useState(false);

  const eventsQ = useQuery({
    queryKey: ["cloudtrail-events", svcFilter, actFilter, userFilter, statusFilter, regionFilter],
    queryFn: () =>
      fetchCloudTrailEventsFiltered({
        service: svcFilter.trim() || undefined,
        action: actFilter.trim() || undefined,
        username: userFilter.trim() || undefined,
        status: statusFilter || undefined,
        region: regionFilter.trim() || undefined,
        limit: 100,
      }),
    enabled: view === "events",
  });
  const trailsQ = useQuery({
    queryKey: ["cloudtrail-trails", activeRegion],
    queryFn: () => apiGet<{ trailList?: TrailEntry[] }>(`/api/console/cloudtrail/trails?region=${encodeURIComponent(activeRegion)}`),
    enabled: view === "trails",
  });

  const eventsList = eventsQ.data?.events ?? [];
  const trailsList = trailsQ.data?.trailList ?? [];

  const selectRef = useRef<{
    trail?: (items: readonly TrailEntry[]) => void;
    event?: (items: readonly AuditEventRecord[]) => void;
  }>({});

  const trailColumns = useMemo<AwsColumnDef<TrailEntry>[]>(
    () => [
      {
        id: "name",
        header: "Trail name",
        alwaysVisible: true,
        sortValue: (t) => t.Name || "",
        cell: (t) => (
          <ResourceLabel type="trail">
            <Link
              onFollow={(e) => {
                e.preventDefault();
                selectRef.current.trail?.([t]);
                lastPanelKeyRef.current = null;
                setPanelOpenNonce((n) => n + 1);
              }}
            >
              {t.Name || "—"}
            </Link>
          </ResourceLabel>
        ),
      },
      { id: "bucket", header: "S3 bucket", sortValue: (t) => t.S3BucketName || "", cell: (t) => t.S3BucketName || "—" },
      { id: "multi", header: "Multi-region", sortValue: (t) => (t.IsMultiRegionTrail ? "Yes" : "No"), cell: (t) => (t.IsMultiRegionTrail ? "Yes" : "No") },
      { id: "validation", header: "Log file validation", sortValue: (t) => (t.LogFileValidationEnabled ? "Enabled" : "Disabled"), cell: (t) => (t.LogFileValidationEnabled ? "Enabled" : "Disabled") },
      { id: "arn", header: "ARN", sortValue: (t) => t.TrailARN || "", cell: (t) => <AwsCopyableValue value={t.TrailARN} copyLabel="Trail ARN" /> },
    ],
    [],
  );

  const eventColumns = useMemo<AwsColumnDef<AuditEventRecord>[]>(
    () => [
      { id: "time", header: "Event time", alwaysVisible: true, sortValue: (e) => e.timestamp || "", cell: (e) => e.timestamp },
      { id: "svc", header: "Event source", sortValue: (e) => e.service || "", cell: (e) => e.service },
      {
        id: "act",
        header: "Event name",
        sortValue: (e) => e.action || "",
        cell: (e) => (
          <Link
            onFollow={(ev) => {
              ev.preventDefault();
              selectRef.current.event?.([e]);
              lastPanelKeyRef.current = null;
              setPanelOpenNonce((n) => n + 1);
            }}
          >
            {e.action}
          </Link>
        ),
      },
      { id: "reg", header: "Region", sortValue: (e) => e.region || "", cell: (e) => e.region || "—" },
      {
        id: "prin",
        header: "Principal",
        sortValue: (e) => e.principal_arn || "",
        cell: (e) => <AwsCopyableValue value={e.principal_arn} copyLabel="Principal ARN">{(e.principal_arn || "").split("/").pop() || e.principal_arn || "—"}</AwsCopyableValue>,
      },
      {
        id: "st",
        header: "Status",
        sortValue: (e) => (e.allowed ? "Allowed" : e.error_code || "Denied"),
        cell: (e) => <StatusIndicator type={e.allowed ? "success" : "error"}>{e.allowed ? "Allowed" : e.error_code || "Denied"}</StatusIndicator>,
      },
    ],
    [],
  );

  const trailCol = useAwsCollection<TrailEntry>({
    items: trailsList,
    columnDefinitions: trailColumns,
    trackBy: (t) => t.Name || t.TrailARN || "",
    storageKey: "cloudtrail.trails",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter trails",
    filteringProperties: [
      { key: "name", propertyLabel: "Trail name", getValue: (t) => t.Name },
      { key: "bucket", propertyLabel: "S3 bucket", getValue: (t) => t.S3BucketName },
      { key: "multiRegion", propertyLabel: "Multi-region", getValue: (t) => (t.IsMultiRegionTrail ? "Yes" : "No") },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: trailsQ.isLoading,
    emptyTitle: "No trails",
    emptySubtitle: "No CloudTrail trails yet.",
    emptyAction: <Button variant="primary" onClick={() => setTrailOpen(true)}>Create trail</Button>,
    tableLabel: "CloudTrail trails",
  });

  const eventCol = useAwsCollection<AuditEventRecord>({
    items: eventsList,
    columnDefinitions: eventColumns,
    trackBy: (e) => String(e.id),
    storageKey: "cloudtrail.events",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter loaded events",
    filteringProperties: [
      { key: "service", propertyLabel: "Event source", getValue: (e) => e.service },
      { key: "action", propertyLabel: "Event name", getValue: (e) => e.action },
      { key: "region", propertyLabel: "Region", getValue: (e) => e.region },
      { key: "status", propertyLabel: "Status", getValue: (e) => (e.allowed ? "Allowed" : e.error_code || "Denied") },
      { key: "principal", propertyLabel: "Principal", getValue: (e) => e.principal_arn },
    ],
    initialPageSize: 25,
    resetKey: `${activeRegion}:${view}`,
    stickyHeader: false,
    loading: eventsQ.isLoading,
    emptyTitle: "No events",
    emptySubtitle: "No matching audit events recorded yet.",
    tableLabel: "CloudTrail events",
  });

  selectRef.current = {
    trail: trailCol.setSelectedItems,
    event: eventCol.setSelectedItems,
  };

  const selectedEvent = eventCol.selectedItems.length === 1 ? eventCol.selectedItems[0] : null;
  const selectedTrail = trailCol.selectedItems.length === 1 ? trailCol.selectedItems[0] : null;
  const selectedTrailName = selectedTrail?.Name ?? null;

  const trailDetailQ = useQuery({
    queryKey: ["cloudtrail-detail", activeRegion, selectedTrailName],
    queryFn: () => fetchCloudTrailDetail(selectedTrailName!, activeRegion),
    enabled: Boolean(view === "trails" && selectedTrailName),
  });

  useEffect(() => {
    eventCol.setSelectedItems([]);
    trailCol.setSelectedItems([]);
    lastPanelKeyRef.current = null;
    setTrailOpen(false);
    setEditTrailOpen(false);
    clearSplitPanel();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeRegion, view, clearSplitPanel]);

  useEffect(() => {
    if (view !== "trails" || !selectedTrailName) return;
    const first = trailDetailQ.data?.event_selectors?.[0] as { ReadWriteType?: string; IncludeManagementEvents?: boolean } | undefined;
    if (first) {
      setSelRW(first.ReadWriteType || "All");
      setSelMgmt(first.IncludeManagementEvents !== false);
    }
  }, [view, selectedTrailName, trailDetailQ.data]);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      await qc.invalidateQueries({ queryKey: ["cloudtrail-trails"] });
      await qc.invalidateQueries({ queryKey: ["cloudtrail-detail"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (view !== "events") return;
    if (!selectedEvent) {
      lastPanelKeyRef.current = null;
      clearSplitPanel();
      return;
    }
    const key = `ev-${selectedEvent.id}`;
    const isNew = lastPanelKeyRef.current !== key;
    lastPanelKeyRef.current = key;
    const rawJson = prettyJson(selectedEvent);
    setSplitPanel({
      open: isNew ? true : splitOpenRef.current,
      header: selectedEvent.action?.includes(":")
        ? `Event: ${selectedEvent.action}`
        : `Event: ${selectedEvent.service}:${selectedEvent.action}`,
      content: (
        <SpaceBetween size="s">
          <CopyToClipboard textToCopy={rawJson} copyButtonText="Copy JSON" copySuccessText="Copied" copyErrorText="Failed" />
          <pre className="aws-mono" style={{ margin: 0, fontSize: 12, overflowX: "auto" }}>{rawJson}</pre>
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedEvent, view, panelOpenNonce]);

  useEffect(() => {
    if (view !== "trails") return;
    if (!selectedTrail?.Name) {
      lastPanelKeyRef.current = null;
      clearSplitPanel();
      return;
    }
    const key = `tr-${selectedTrail.Name}`;
    const isNew = lastPanelKeyRef.current !== key;
    lastPanelKeyRef.current = key;
    const st = trailDetailQ.data?.status as Record<string, unknown> | undefined;
    const isLogging = Boolean(st?.IsLogging);
    const selectors = trailDetailQ.data?.event_selectors ?? [];
    const detailErrs = Object.entries(trailDetailQ.data?.errors ?? {});
    setSplitPanel({
      open: isNew ? true : splitOpenRef.current,
      header: `Trail: ${selectedTrail.Name}`,
      content: (
        <SpaceBetween size="m">
          {trailDetailQ.isError && <Alert type="error">{String(trailDetailQ.error)}</Alert>}
          {detailErrs.length > 0 && (
            <Alert type="warning" header="Trail detail reported errors">
              {detailErrs.map(([k, v]) => <div key={k}><strong>{k}:</strong> {v}</div>)}
            </Alert>
          )}
          {trailDetailQ.isLoading ? (
            <StatusIndicator type="loading">Loading trail status…</StatusIndicator>
          ) : (
            <KeyValuePairs
              columns={3}
              items={[
                { label: "Logging", value: <StatusIndicator type={isLogging ? "success" : "stopped"}>{isLogging ? "Logging" : "Stopped"}</StatusIndicator> },
                { label: "Multi-region", value: selectedTrail.IsMultiRegionTrail ? "Yes" : "No" },
                { label: "Log validation", value: selectedTrail.LogFileValidationEnabled ? "Enabled" : "Disabled" },
                { label: "S3 bucket", value: selectedTrail.S3BucketName || "—" },
                { label: "Event selectors", value: String(selectors.length) },
              ]}
            />
          )}
          <ColumnLayout columns={3}>
            <Select
              ariaLabel="Event selector read/write type"
              selectedOption={{ label: selRW, value: selRW }}
              onChange={({ detail }) => setSelRW(detail.selectedOption.value || "All")}
              options={["All", "ReadOnly", "WriteOnly"].map((v) => ({ label: v, value: v }))}
            />
            <Checkbox checked={selMgmt} onChange={({ detail }) => setSelMgmt(detail.checked)}>
              Include management events
            </Checkbox>
            <Button
              disabled={busy}
              onClick={() =>
                run("Updated event selectors", () =>
                  awsJson(
                    "cloudtrail",
                    "CloudTrail_20131101",
                    "PutEventSelectors",
                    { TrailName: selectedTrail.Name, EventSelectors: [{ ReadWriteType: selRW, IncludeManagementEvents: selMgmt }] },
                    "1.1",
                    activeRegion,
                  ),
                )
              }
            >
              Save selectors
            </Button>
          </ColumnLayout>
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedTrail, view, trailDetailQ.data, trailDetailQ.isLoading, trailDetailQ.isError, trailDetailQ.error, selRW, selMgmt, busy, activeRegion, panelOpenNonce]);

  if (view === "trails") {
    if (trailOpen) {
      return (
        <AwsCreatePage
          title="Create trail"
          description="Record AWS API activity and deliver log files to an Amazon S3 bucket."
          service="cloudtrail"
          view="trails"
          iconId="cloudtrail"
          submitLabel="Create"
          loading={busy}
          submitDisabled={!trailName.trim() || !s3Bucket.trim()}
          onCancel={() => setTrailOpen(false)}
          onSubmit={() =>
            void run("Created trail", async () => {
              await awsJson(
                "cloudtrail",
                "CloudTrail_20131101",
                "CreateTrail",
                { Name: trailName.trim(), S3BucketName: s3Bucket.trim(), IsMultiRegionTrail: multiRegion, EnableLogFileValidation: logValidation },
                "1.1",
                activeRegion,
              );
              setTrailOpen(false);
            })
          }
        >
          <Alert type="info">
            The target S3 bucket must have a bucket policy granting <code>cloudtrail.amazonaws.com</code> <code>s3:GetBucketAcl</code> and <code>s3:PutObject</code>.
          </Alert>
          <Container header={<Header variant="h2">Trail attributes</Header>}>
            <SpaceBetween size="m">
              <FormField label="Trail name">
                <Input value={trailName} onChange={({ detail }) => setTrailName(detail.value)} />
              </FormField>
              <FormField label="S3 bucket name">
                <Input value={s3Bucket} onChange={({ detail }) => setS3Bucket(detail.value)} placeholder="audit-logs-bucket" />
              </FormField>
              <Checkbox checked={multiRegion} onChange={({ detail }) => setMultiRegion(detail.checked)}>
                Multi-region trail
              </Checkbox>
              <Checkbox checked={logValidation} onChange={({ detail }) => setLogValidation(detail.checked)}>
                Enable log file validation
              </Checkbox>
            </SpaceBetween>
          </Container>
        </AwsCreatePage>
      );
    }
    return (
      <SpaceBetween size="l">
        {trailsQ.isError && <Alert type="error">{String(trailsQ.error)}</Alert>}
        <Table<TrailEntry>
          {...trailCol.tableProps}
          stickyHeader={false}
          onSelectionChange={({ detail }) => {
            trailCol.setSelectedItems(detail.selectedItems);
            if (detail.selectedItems.length === 1) {
              lastPanelKeyRef.current = null;
              setPanelOpenNonce((n) => n + 1);
            }
          }}
          header={
            <Header
              variant="h1"
              counter={trailCol.headerCounter}
              info={<AwsInfoLink service="cloudtrail" view="trails" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => trailsQ.refetch()} />
                  <ButtonDropdown
                    disabled={trailCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "edit" && selectedTrail) {
                        setEditMulti(Boolean(selectedTrail.IsMultiRegionTrail));
                        setEditVal(Boolean(selectedTrail.LogFileValidationEnabled));
                        setEditTrailOpen(true);
                      } else if (detail.id === "start" && selectedTrail?.Name) {
                        void run("Started logging", () => awsJson("cloudtrail", "CloudTrail_20131101", "StartLogging", { Name: selectedTrail.Name }, "1.1", activeRegion));
                      } else if (detail.id === "stop" && selectedTrail?.Name) {
                        void run("Stopped logging", () => awsJson("cloudtrail", "CloudTrail_20131101", "StopLogging", { Name: selectedTrail.Name }, "1.1", activeRegion));
                      } else if (detail.id === "delete") {
                        setDeleteTrailsModal([...trailCol.selectedItems]);
                      }
                    }}
                    items={[
                      { id: "edit", text: "Edit", disabled: !selectedTrail },
                      { id: "start", text: "Start logging", disabled: !selectedTrail },
                      { id: "stop", text: "Stop logging", disabled: !selectedTrail },
                      { id: "delete", text: trailCol.selectedItems.length > 1 ? `Delete (${trailCol.selectedItems.length})` : "Delete" },
                    ]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => setTrailOpen(true)}>Create trail</Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="cloudtrail" size="md" /><span>Trails</span></span>
            </Header>
          }
        />
        <Modal
          visible={editTrailOpen}
          onDismiss={() => setEditTrailOpen(false)}
          header={`Update trail: ${selectedTrail?.Name || ""}`}
          footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setEditTrailOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => selectedTrail?.Name && run("Updated trail", async () => { await awsJson("cloudtrail", "CloudTrail_20131101", "UpdateTrail", { Name: selectedTrail.Name, IsMultiRegionTrail: editMulti, EnableLogFileValidation: editVal }, "1.1", activeRegion); setEditTrailOpen(false); })}>Save</Button></SpaceBetween></Box>}
        >
          <SpaceBetween size="m">
            <Checkbox checked={editMulti} onChange={({ detail }) => setEditMulti(detail.checked)}>Multi-region trail</Checkbox>
            <Checkbox checked={editVal} onChange={({ detail }) => setEditVal(detail.checked)}>Enable log file validation</Checkbox>
          </SpaceBetween>
        </Modal>
        <AwsConfirmDeleteModal
          visible={deleteTrailsModal !== null}
          title={`Delete trail${(deleteTrailsModal?.length ?? 0) === 1 ? "" : "s"}`}
          resourceType="trail"
          resourceNames={(deleteTrailsModal ?? []).map((t) => t.Name || "")}
          confirmWord={(deleteTrailsModal?.length ?? 0) === 1 ? deleteTrailsModal![0].Name || "delete" : "delete"}
          loading={busy}
          onDismiss={() => setDeleteTrailsModal(null)}
          onConfirm={async () => {
            const items = deleteTrailsModal ?? [];
            if (items.length === 0) return;
            await run(`Deleted ${items.length} trail(s)`, async () => {
              for (const t of items) {
                if (t.Name) await awsJson("cloudtrail", "CloudTrail_20131101", "DeleteTrail", { Name: t.Name }, "1.1", activeRegion);
              }
              trailCol.setSelectedItems([]);
              setDeleteTrailsModal(null);
            });
          }}
        />
      </SpaceBetween>
    );
  }

  return (
    <SpaceBetween size="l">
      {eventsQ.isError && <Alert type="error">{String(eventsQ.error)}</Alert>}
      <Table<AuditEventRecord>
        {...eventCol.tableProps}
        stickyHeader={false}
        onSelectionChange={({ detail }) => {
          eventCol.setSelectedItems(detail.selectedItems);
          if (detail.selectedItems.length === 1) {
            lastPanelKeyRef.current = null;
            setPanelOpenNonce((n) => n + 1);
          }
        }}
        header={
          <Header
            variant="h1"
            counter={eventCol.headerCounter}
            info={<AwsInfoLink service="cloudtrail" view="events" />}
            description="Every API call audited by the Go control plane gateway (strictly account-isolated)"
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Input ariaLabel="Filter by service" value={svcFilter} onChange={({ detail }) => setSvcFilter(detail.value)} placeholder="Service (e.g. s3)" />
                <Input ariaLabel="Filter by action" value={actFilter} onChange={({ detail }) => setActFilter(detail.value)} placeholder="Action" />
                <Input ariaLabel="Filter by username" value={userFilter} onChange={({ detail }) => setUserFilter(detail.value)} placeholder="Principal" />
                <Input ariaLabel="Filter by region" value={regionFilter} onChange={({ detail }) => setRegionFilter(detail.value)} placeholder="Region" />
                <Select
                  ariaLabel="Filter by status"
                  selectedOption={{ value: statusFilter, label: statusFilter === "allowed" ? "Allowed" : statusFilter === "denied" ? "Denied" : "All statuses" }}
                  onChange={({ detail }) => setStatusFilter(detail.selectedOption.value || "")}
                  options={[
                    { value: "", label: "All statuses" },
                    { value: "allowed", label: "Allowed" },
                    { value: "denied", label: "Denied" },
                  ]}
                />
                <Button iconName="refresh" onClick={() => eventsQ.refetch()} />
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="cloudtrail" size="md" /><span>Event history</span></span>
          </Header>
        }
      />
      <Container header={<Header variant="h2" counter={`(${edsQ.data?.EventDataStores?.length ?? 0})`}>CloudTrail Lake</Header>}>
        <SpaceBetween size="m">
          <ColumnLayout columns={3}>
            <Input ariaLabel="Event data store name" value={edsName} onChange={({ detail }) => setEdsName(detail.value)} placeholder="security-lake" />
            <Button
              disabled={busy || !edsName.trim()}
              onClick={() =>
                run(`Created event data store ${edsName.trim()}`, async () => {
                  await awsJson("cloudtrail", "CloudTrail_20131101", "CreateEventDataStore", { Name: edsName.trim(), RetentionPeriod: 90 }, "1.1", activeRegion);
                  setEdsName("");
                  await edsQ.refetch();
                })
              }
            >
              Create event data store
            </Button>
            <Box variant="small">
              Active stores: {(edsQ.data?.EventDataStores ?? []).map((e) => e.Name).join(", ") || "none"}
            </Box>
          </ColumnLayout>
          <FormField label="SQL query statement">
            <Textarea rows={2} className="aws-code-editor" value={lakeSQL} onChange={({ detail }) => setLakeSQL(detail.value)} />
          </FormField>
          <Button
            variant="primary"
            loading={busy}
            disabled={!lakeSQL.trim()}
            onClick={() =>
              run("Executed CloudTrail Lake query", async () => {
                const start = await awsJson<{ QueryId: string }>("cloudtrail", "CloudTrail_20131101", "StartQuery", { QueryStatement: lakeSQL }, "1.1", activeRegion);
                const res = await awsJson<{ QueryResultRows?: Array<Array<Record<string, string>>> }>("cloudtrail", "CloudTrail_20131101", "GetQueryResults", { QueryId: start.QueryId }, "1.1", activeRegion);
                const flat = (res.QueryResultRows ?? []).map((row) => Object.assign({}, ...row) as Record<string, string>);
                setLakeRows(flat);
              })
            }
          >
            Run Lake query
          </Button>
          {lakeRows.length > 0 && (
            <Table
              variant="embedded"
              items={lakeRows}
              columnDefinitions={[
                { id: "time", header: "Event time", cell: (r) => r.eventTime || "—" },
                { id: "src", header: "Source", cell: (r) => r.eventSource || "—" },
                { id: "name", header: "Event name", cell: (r) => r.eventName || "—" },
                { id: "err", header: "Error code", cell: (r) => r.errorCode || "—" },
              ]}
            />
          )}
        </SpaceBetween>
      </Container>
    </SpaceBetween>
  );
}
