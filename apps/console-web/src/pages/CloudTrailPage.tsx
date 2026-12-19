import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import { apiGet, fetchOpsOverview, type AuditEventRecord } from "../api";
import { awsJson, prettyJson } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

export function CloudTrailPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "trails" ? "trails" : "events";

  const [svcFilter, setSvcFilter] = useState("");
  const [actFilter, setActFilter] = useState("");
  const [selectedEvent, setSelectedEvent] = useState<AuditEventRecord | null>(null);
  const [selectedTrail, setSelectedTrail] = useState<string | null>(null);
  const [trailOpen, setTrailOpen] = useState(false);
  const [trailName, setTrailName] = useState("arena-trail");
  const [s3Bucket, setS3Bucket] = useState("");
  const [busy, setBusy] = useState(false);

  const opsQ = useQuery({
    queryKey: ["ops", activeRegion, svcFilter, actFilter],
    queryFn: () => fetchOpsOverview(svcFilter, actFilter, activeRegion),
  });
  const trailsQ = useQuery({
    queryKey: ["cloudtrail-trails", activeRegion],
    queryFn: () => apiGet<{ trailList?: Array<{ Name?: string; S3BucketName?: string; TrailARN?: string }> }>(`/api/console/cloudtrail/trails?region=${encodeURIComponent(activeRegion)}`),
    enabled: view === "trails",
  });
  const trailCol = useResourceCollection({
    items: trailsQ.data?.trailList ?? [],
    filterText: (t) => `${t.Name || ""} ${t.S3BucketName || ""} ${t.TrailARN || ""}`,
  });
  const eventCol = useResourceCollection({
    items: opsQ.data?.audit_events ?? [],
    filterText: (e) => `${e.service} ${e.action} ${e.principal_arn} ${e.error_code || ""} ${e.source_ip || ""}`,
    initialPageSize: 25,
  });

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try { await fn(); notifySuccess(label); qc.invalidateQueries({ queryKey: ["cloudtrail-trails"] }); }
    catch (e) { notifyError(`${label} failed`, e instanceof Error ? e.message : String(e)); }
    finally { setBusy(false); }
  };

  useEffect(() => {
    if (!selectedEvent || view !== "events") {
      clearSplitPanel();
      return;
    }
    setSplitPanel({
      header: `Event: ${selectedEvent.service}:${selectedEvent.action}`,
      content: (
        <pre className="aws-mono" style={{ margin: 0, fontSize: 12, overflowX: "auto" }}>
          {prettyJson(selectedEvent)}
        </pre>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedEvent, view]);

  if (view === "trails") {
    const trails = trailsQ.data?.trailList ?? [];
    return (
      <SpaceBetween size="l">
        <Table
          loading={trailsQ.isLoading}
          selectionType="single"
          selectedItems={trails.filter((t) => t.Name === selectedTrail)}
          onSelectionChange={({ detail }) => setSelectedTrail(detail.selectedItems[0]?.Name || null)}
          trackBy="Name"
          header={
            <Header
              variant="h1"
              counter={`(${trailCol.filteredItems.length}/${trails.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button disabled={!selectedTrail} onClick={() => selectedTrail && run("Started logging", () => awsJson("cloudtrail", "CloudTrail_20131101", "StartLogging", { Name: selectedTrail }, "1.1", activeRegion))}>Start logging</Button>
                  <Button disabled={!selectedTrail} onClick={() => selectedTrail && run("Stopped logging", () => awsJson("cloudtrail", "CloudTrail_20131101", "StopLogging", { Name: selectedTrail }, "1.1", activeRegion))}>Stop logging</Button>
                  <Button disabled={!selectedTrail} onClick={() => selectedTrail && run("Deleted trail", () => awsJson("cloudtrail", "CloudTrail_20131101", "DeleteTrail", { Name: selectedTrail }, "1.1", activeRegion))}>Delete</Button>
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
            { id: "name", header: "Trail name", cell: (t) => <ResourceLabel type="trail" name={t.Name || "—"} /> },
            { id: "bucket", header: "S3 bucket", cell: (t) => t.S3BucketName || "—" },
            { id: "arn", header: "ARN", cell: (t) => <span className="aws-mono">{t.TrailARN || "—"}</span> },
          ]}
          empty={<Box textAlign="center">No CloudTrail trails yet.</Box>}
        />
        <Modal
          visible={trailOpen}
          onDismiss={() => setTrailOpen(false)}
          header="Create trail"
          footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setTrailOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => run("Created trail", async () => { await awsJson("cloudtrail", "CloudTrail_20131101", "CreateTrail", { Name: trailName.trim(), S3BucketName: s3Bucket.trim() }, "1.1", activeRegion); setTrailOpen(false); })}>Create</Button></SpaceBetween></Box>}
        >
          <SpaceBetween size="m">
            <FormField label="Trail name"><Input value={trailName} onChange={({ detail }) => setTrailName(detail.value)} /></FormField>
            <FormField label="S3 bucket name"><Input value={s3Bucket} onChange={({ detail }) => setS3Bucket(detail.value)} placeholder="audit-logs-bucket" /></FormField>
          </SpaceBetween>
        </Modal>
      </SpaceBetween>
    );
  }

  const events = opsQ.data?.audit_events ?? [];
  return (
    <SpaceBetween size="l">
      <Table
        loading={opsQ.isLoading}
        selectionType="single"
        selectedItems={selectedEvent ? [selectedEvent] : []}
        onSelectionChange={({ detail }) => setSelectedEvent(detail.selectedItems[0] || null)}
        trackBy="id"
        header={
          <Header
            variant="h1"
            counter={`(${eventCol.filteredItems.length}/${events.length})`}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Input value={svcFilter} onChange={({ detail }) => setSvcFilter(detail.value)} placeholder="Service (e.g. s3)" />
                <Input value={actFilter} onChange={({ detail }) => setActFilter(detail.value)} placeholder="Action (e.g. GetObject)" />
                <Button iconName="refresh" onClick={() => opsQ.refetch()}>Refresh</Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="cloudtrail" size="md" /><span>Event history</span></span>
          </Header>
        }
        filter={eventCol.filterControl("Filter events")}
        pagination={eventCol.paginationControl()}
        preferences={eventCol.preferencesControl()}
        items={eventCol.pageItems}
        columnDefinitions={[
          { id: "time", header: "Event time", cell: (e) => e.timestamp },
          { id: "act", header: "Event name", cell: (e) => <ResourceLabel type="trail"><Link onFollow={() => setSelectedEvent(e)}>{e.action}</Link></ResourceLabel> },
          { id: "svc", header: "Event source", cell: (e) => e.service },
          { id: "prin", header: "User name / Principal", cell: (e) => <span className="aws-mono">{e.principal_arn}</span> },
          { id: "res", header: "Outcome", cell: (e) => <StatusIndicator type={e.allowed ? "success" : "error"}>{e.allowed ? "Allowed" : e.error_code || "Denied"}</StatusIndicator> },
          { id: "ip", header: "Source IP", cell: (e) => <span className="aws-mono">{e.source_ip || "—"}</span> },
        ]}
        empty={<Box textAlign="center">No audit events recorded yet.</Box>}
      />
    </SpaceBetween>
  );
}
