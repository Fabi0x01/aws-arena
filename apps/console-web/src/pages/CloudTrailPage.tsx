import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Checkbox from "@cloudscape-design/components/checkbox";
import ColumnLayout from "@cloudscape-design/components/column-layout";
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
import {
  apiGet,
  fetchCloudTrailDetail,
  fetchCloudTrailEventsFiltered,
  type AuditEventRecord,
} from "../api";
import { awsJson, prettyJson } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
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

  const [svcFilter, setSvcFilter] = useState("");
  const [actFilter, setActFilter] = useState("");
  const [userFilter, setUserFilter] = useState("");
  const [statusFilter, setStatusFilter] = useState("");
  const [regionFilter, setRegionFilter] = useState("");

  const [selectedEventId, setSelectedEventId] = useState<string | number | null>(null);
  const [selectedTrailName, setSelectedTrailName] = useState<string | null>(null);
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

  const [busy, setBusy] = useState(false);

  useEffect(() => {
    setSelectedEventId(null);
    setSelectedTrailName(null);
    lastPanelKeyRef.current = null;
    setTrailOpen(false);
    setEditTrailOpen(false);
    clearSplitPanel();
  }, [activeRegion, view, clearSplitPanel]);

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
  const trailDetailQ = useQuery({
    queryKey: ["cloudtrail-detail", activeRegion, selectedTrailName],
    queryFn: () => fetchCloudTrailDetail(selectedTrailName!, activeRegion),
    enabled: Boolean(view === "trails" && selectedTrailName),
  });

  const eventsList = eventsQ.data?.events ?? [];
  const trailsList = trailsQ.data?.trailList ?? [];
  const selectedEvent = selectedEventId !== null ? eventsList.find((e) => e.id === selectedEventId) ?? null : null;
  const selectedTrail = selectedTrailName ? trailsList.find((t) => t.Name === selectedTrailName) ?? null : null;

  useEffect(() => {
    if (view !== "trails" || !selectedTrailName) return;
    const first = trailDetailQ.data?.event_selectors?.[0] as { ReadWriteType?: string; IncludeManagementEvents?: boolean } | undefined;
    if (first) {
      setSelRW(first.ReadWriteType || "All");
      setSelMgmt(first.IncludeManagementEvents !== false);
    }
  }, [view, selectedTrailName, trailDetailQ.data]);

  const trailCol = useResourceCollection({
    items: trailsQ.data?.trailList ?? [],
    filterText: (t) => `${t.Name || ""} ${t.S3BucketName || ""} ${t.TrailARN || ""}`,
    resetKey: activeRegion,
  });
  const eventCol = useResourceCollection({
    items: eventsQ.data?.events ?? [],
    filterText: (e) => `${e.service} ${e.action} ${e.principal_arn} ${e.error_code || ""} ${e.source_ip || ""}`,
    initialPageSize: 25,
  });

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
    const trails = trailsQ.data?.trailList ?? [];
    return (
      <SpaceBetween size="l">
        {trailsQ.isError && <Alert type="error">{String(trailsQ.error)}</Alert>}
        <Table<TrailEntry>
          loading={trailsQ.isLoading}
          selectionType="single"
          selectedItems={selectedTrail ? trails.filter((t) => t.Name === selectedTrail.Name) : []}
          onSelectionChange={({ detail }) => {
            const next = detail.selectedItems[0]?.Name || null;
            setSelectedTrailName(next);
            if (next) {
              lastPanelKeyRef.current = null;
              setPanelOpenNonce((n) => n + 1);
            }
          }}
          trackBy="Name"
          header={
            <Header
              variant="h1"
              counter={`(${trailCol.filteredItems.length}/${trails.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => trailsQ.refetch()} />
                  <Button
                    disabled={!selectedTrail || busy}
                    onClick={() => {
                      if (!selectedTrail) return;
                      setEditMulti(Boolean(selectedTrail.IsMultiRegionTrail));
                      setEditVal(Boolean(selectedTrail.LogFileValidationEnabled));
                      setEditTrailOpen(true);
                    }}
                  >
                    Edit
                  </Button>
                  <Button disabled={!selectedTrail || busy} onClick={() => selectedTrail?.Name && run("Started logging", () => awsJson("cloudtrail", "CloudTrail_20131101", "StartLogging", { Name: selectedTrail.Name }, "1.1", activeRegion))}>Start logging</Button>
                  <Button disabled={!selectedTrail || busy} onClick={() => selectedTrail?.Name && run("Stopped logging", () => awsJson("cloudtrail", "CloudTrail_20131101", "StopLogging", { Name: selectedTrail.Name }, "1.1", activeRegion))}>Stop logging</Button>
                  <Button disabled={!selectedTrail || busy} onClick={() => selectedTrail?.Name && run("Deleted trail", async () => { await awsJson("cloudtrail", "CloudTrail_20131101", "DeleteTrail", { Name: selectedTrail.Name }, "1.1", activeRegion); setSelectedTrailName(null); })}>Delete</Button>
                  <Button variant="primary" onClick={() => setTrailOpen(true)}>Create trail</Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="cloudtrail" size="md" /><span>Trails</span></span>
            </Header>
          }
          filter={trailCol.filterControl("Filter trails")}
          pagination={trailCol.paginationControl()}
          preferences={trailCol.preferencesControl()}
          items={trailCol.pageItems}
          columnDefinitions={[
            {
              id: "name",
              header: "Trail name",
              cell: (t) => (
                <ResourceLabel type="trail">
                  <Link
                    onFollow={(e) => {
                      e.preventDefault();
                      setSelectedTrailName(t.Name || null);
                      lastPanelKeyRef.current = null;
                      setPanelOpenNonce((n) => n + 1);
                    }}
                  >
                    {t.Name || "—"}
                  </Link>
                </ResourceLabel>
              ),
            },
            { id: "bucket", header: "S3 bucket", cell: (t) => t.S3BucketName || "—" },
            { id: "multi", header: "Multi-region", cell: (t) => (t.IsMultiRegionTrail ? "Yes" : "No") },
            { id: "arn", header: "ARN", cell: (t) => <span className="aws-mono">{t.TrailARN || "—"}</span> },
          ]}
          empty={<Box textAlign="center">No CloudTrail trails yet.</Box>}
        />
        <Modal
          visible={trailOpen}
          onDismiss={() => setTrailOpen(false)}
          header="Create trail"
          footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setTrailOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} disabled={!trailName.trim() || !s3Bucket.trim()} onClick={() => run("Created trail", async () => { await awsJson("cloudtrail", "CloudTrail_20131101", "CreateTrail", { Name: trailName.trim(), S3BucketName: s3Bucket.trim(), IsMultiRegionTrail: multiRegion, EnableLogFileValidation: logValidation }, "1.1", activeRegion); setTrailOpen(false); })}>Create</Button></SpaceBetween></Box>}
        >
          <SpaceBetween size="m">
            <Alert type="info">The target S3 bucket must have a bucket policy granting <code>cloudtrail.amazonaws.com</code> <code>s3:GetBucketAcl</code> and <code>s3:PutObject</code>.</Alert>
            <FormField label="Trail name"><Input value={trailName} onChange={({ detail }) => setTrailName(detail.value)} /></FormField>
            <FormField label="S3 bucket name"><Input value={s3Bucket} onChange={({ detail }) => setS3Bucket(detail.value)} placeholder="audit-logs-bucket" /></FormField>
            <Checkbox checked={multiRegion} onChange={({ detail }) => setMultiRegion(detail.checked)}>Multi-region trail</Checkbox>
            <Checkbox checked={logValidation} onChange={({ detail }) => setLogValidation(detail.checked)}>Enable log file validation</Checkbox>
          </SpaceBetween>
        </Modal>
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
      </SpaceBetween>
    );
  }

  const events = eventsQ.data?.events ?? [];
  return (
    <SpaceBetween size="l">
      {eventsQ.isError && <Alert type="error">{String(eventsQ.error)}</Alert>}
      <Table<AuditEventRecord>
        loading={eventsQ.isLoading}
        selectionType="single"
        selectedItems={selectedEvent ? [selectedEvent] : []}
        onSelectionChange={({ detail }) => {
          const next = detail.selectedItems[0]?.id ?? null;
          setSelectedEventId(next);
          if (next !== null) {
            lastPanelKeyRef.current = null;
            setPanelOpenNonce((n) => n + 1);
          }
        }}
        trackBy="id"
        header={
          <Header
            variant="h1"
            counter={`(${eventCol.filteredItems.length}/${events.length})`}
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
        filter={eventCol.filterControl("Filter loaded events")}
        pagination={eventCol.paginationControl()}
        preferences={eventCol.preferencesControl()}
        items={eventCol.pageItems}
        columnDefinitions={[
          { id: "time", header: "Event time", cell: (e) => e.timestamp },
          { id: "svc", header: "Event source", cell: (e) => e.service },
          {
            id: "act",
            header: "Event name",
            cell: (e) => (
              <Link
                onFollow={(ev) => {
                  ev.preventDefault();
                  setSelectedEventId(e.id);
                  lastPanelKeyRef.current = null;
                  setPanelOpenNonce((n) => n + 1);
                }}
              >
                {e.action}
              </Link>
            ),
          },
          { id: "reg", header: "Region", cell: (e) => e.region || "—" },
          { id: "prin", header: "Principal", cell: (e) => <span className="aws-mono">{(e.principal_arn || "").split("/").pop() || e.principal_arn || "—"}</span> },
          { id: "st", header: "Status", cell: (e) => <StatusIndicator type={e.allowed ? "success" : "error"}>{e.allowed ? "Allowed" : e.error_code || "Denied"}</StatusIndicator> },
        ]}
        empty={<Box textAlign="center">No matching audit events recorded yet.</Box>}
      />
    </SpaceBetween>
  );
}
