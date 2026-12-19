import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import { apiGet, fetchOpsOverview } from "../api";
import { awsJson, awsQuery } from "../awsClient";
import { useConsole, useFlash } from "../context/ConsoleContext";

export function CloudWatchPage() {
  const { route, navigate, activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "metrics" ? "metrics" : "log-groups";
  const activeGroup = route.resourceId;
  const q = useQuery({ queryKey: ["ops"], queryFn: () => fetchOpsOverview() });

  const [lgOpen, setLgOpen] = useState(false);
  const [lgName, setLgName] = useState("/aws/app/service");
  const [selectedLg, setSelectedLg] = useState<string | null>(null);
  const [selectedStream, setSelectedStream] = useState<string | null>(null);

  const [mNs, setMNs] = useState("Arena/App");
  const [mName, setMName] = useState("Requests");
  const [mVal, setMVal] = useState("1");
  const [busy, setBusy] = useState(false);

  const streamsQ = useQuery({
    queryKey: ["cw-streams", activeGroup],
    queryFn: () => apiGet<{ logStreams?: Array<{ logStreamName?: string; lastEventTimestamp?: number }> }>(`/api/console/logs/streams?logGroupName=${encodeURIComponent(activeGroup!)}`),
    enabled: Boolean(activeGroup),
  });
  const eventsQ = useQuery({
    queryKey: ["cw-events", activeGroup, selectedStream],
    queryFn: () => apiGet<{ events?: Array<{ timestamp?: number; message?: string }> }>(`/api/console/logs/events?logGroupName=${encodeURIComponent(activeGroup!)}&logStreamName=${encodeURIComponent(selectedStream!)}`),
    enabled: Boolean(activeGroup && selectedStream),
  });

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try { await fn(); notifySuccess(label); qc.invalidateQueries({ queryKey: ["ops"] }); }
    catch (e) { notifyError(`${label} failed`, e instanceof Error ? e.message : String(e)); }
    finally { setBusy(false); }
  };

  if (view === "metrics") {
    const metrics = q.data?.metrics ?? [];
    return (
      <SpaceBetween size="l">
        <Header variant="h1" actions={<Button iconName="refresh" onClick={() => q.refetch()}>Refresh</Button>}>All metrics</Header>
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
              onClick={() => run("Published metric data point", () => awsQuery("monitoring", "PutMetricData", { Namespace: mNs, "MetricData.member.1.MetricName": mName, "MetricData.member.1.Value": mVal }, activeRegion))}
            >
              PutMetricData
            </Button>
          </SpaceBetween>
        </Container>
        <Table
          items={metrics}
          columnDefinitions={[
            { id: "ns", header: "Namespace", cell: (m) => m.Namespace || "—" },
            { id: "mn", header: "Metric name", cell: (m) => m.MetricName || "—" },
          ]}
          empty={<Box textAlign="center">No metrics published yet.</Box>}
        />
      </SpaceBetween>
    );
  }

  if (activeGroup) {
    const streams = streamsQ.data?.logStreams ?? [];
    const events = eventsQ.data?.events ?? [];
    return (
      <SpaceBetween size="l">
        <Header variant="h1" actions={<SpaceBetween direction="horizontal" size="xs"><Button onClick={() => { setSelectedStream(null); navigate("cloudwatch", "log-groups"); }}>Back</Button><Button iconName="refresh" onClick={() => { streamsQ.refetch(); eventsQ.refetch(); }} /></SpaceBetween>}>
          {activeGroup}
        </Header>
        <Table
          loading={streamsQ.isLoading}
          header={<Header variant="h2" counter={`(${streams.length})`}>Log streams</Header>}
          items={streams}
          columnDefinitions={[
            { id: "name", header: "Log stream", cell: (s) => <Link onFollow={() => setSelectedStream(s.logStreamName || null)}>{s.logStreamName}</Link> },
            { id: "ts", header: "Last event", cell: (s) => s.lastEventTimestamp ? new Date(s.lastEventTimestamp).toISOString() : "—" },
          ]}
          empty={<Box textAlign="center">No log streams in this group.</Box>}
        />
        {selectedStream && (
          <Table
            loading={eventsQ.isLoading}
            header={<Header variant="h2">Log events: {selectedStream}</Header>}
            items={events}
            columnDefinitions={[
              { id: "ts", header: "Timestamp", cell: (e) => e.timestamp ? new Date(e.timestamp).toISOString() : "—" },
              { id: "msg", header: "Message", cell: (e) => <span className="aws-mono">{e.message}</span> },
            ]}
            empty={<Box textAlign="center">No log events.</Box>}
          />
        )}
      </SpaceBetween>
    );
  }

  const groups = q.data?.log_groups ?? [];
  return (
    <SpaceBetween size="l">
      <Table
        loading={q.isLoading}
        selectionType="single"
        selectedItems={groups.filter((g) => g.logGroupName === selectedLg)}
        onSelectionChange={({ detail }) => setSelectedLg(detail.selectedItems[0]?.logGroupName || null)}
        trackBy="logGroupName"
        header={
          <Header
            variant="h1"
            counter={`(${groups.length})`}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => q.refetch()} />
                <Button disabled={!selectedLg} onClick={() => selectedLg && run("Deleted log group", () => awsJson("logs", "Logs_20140328", "DeleteLogGroup", { logGroupName: selectedLg }, "1.1", activeRegion))}>Delete</Button>
                <Button variant="primary" onClick={() => setLgOpen(true)}>Create log group</Button>
              </SpaceBetween>
            }
          >
            Log groups
          </Header>
        }
        items={groups}
        columnDefinitions={[
          { id: "name", header: "Log group", cell: (g) => <Link onFollow={() => g.logGroupName && navigate("cloudwatch", "log-groups", g.logGroupName)}>{g.logGroupName}</Link> },
          { id: "bytes", header: "Stored bytes", cell: (g) => g.storedBytes ?? 0 },
        ]}
        empty={<Box textAlign="center">No CloudWatch log groups yet.</Box>}
      />

      <Modal
        visible={lgOpen}
        onDismiss={() => setLgOpen(false)}
        header="Create log group"
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setLgOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => run("Created log group", async () => { await awsJson("logs", "Logs_20140328", "CreateLogGroup", { logGroupName: lgName.trim() }, "1.1", activeRegion); setLgOpen(false); })}>Create</Button></SpaceBetween></Box>}
      >
        <FormField label="Log group name"><Input value={lgName} onChange={({ detail }) => setLgName(detail.value)} /></FormField>
      </Modal>
    </SpaceBetween>
  );
}
