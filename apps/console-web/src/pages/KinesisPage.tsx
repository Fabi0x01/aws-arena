import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import { fetchDataOverview } from "../api";
import { awsJson, base64ToUtf8, utf8ToBase64 } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

export function KinesisPage() {
  const { activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["data", activeRegion], queryFn: () => fetchDataOverview(activeRegion) });
  const streams = q.data?.streams ?? [];
  const col = useResourceCollection({
    items: streams.map((name) => ({ name })),
    filterText: (s) => s.name,
  });

  const [selectedName, setSelectedName] = useState<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [streamName, setStreamName] = useState("");
  const [shardCount, setShardCount] = useState("1");
  const [partKey, setPartKey] = useState("pk-1");
  const [recData, setRecData] = useState('{"event":"click"}');
  const [records, setRecords] = useState<Array<{ SequenceNumber?: string; PartitionKey?: string; data: string }>>([]);
  const [busy, setBusy] = useState(false);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      qc.invalidateQueries({ queryKey: ["data"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    setRecords([]);
  }, [selectedName]);

  useEffect(() => {
    if (!selectedName || !streams.includes(selectedName)) {
      clearSplitPanel();
      return;
    }
    setSplitPanel({
      header: `Data stream: ${selectedName}`,
      content: (
        <SpaceBetween size="m">
          <ColumnLayout columns={2}>
            <FormField label="Partition key"><Input value={partKey} onChange={({ detail }) => setPartKey(detail.value)} /></FormField>
            <FormField label="Record data"><Textarea rows={2} className="aws-code-editor" value={recData} onChange={({ detail }) => setRecData(detail.value)} /></FormField>
          </ColumnLayout>
          <SpaceBetween direction="horizontal" size="xs">
            <Button
              variant="primary"
              loading={busy}
              onClick={() => run("Put record to stream", () => awsJson("kinesis", "Kinesis_20131202", "PutRecord", { StreamName: selectedName, PartitionKey: partKey, Data: utf8ToBase64(recData) }, "1.1", activeRegion))}
            >
              Put record
            </Button>
            <Button
              loading={busy}
              onClick={async () => {
                setBusy(true);
                try {
                  const desc = await awsJson<{ StreamDescription?: { Shards?: Array<{ ShardId: string }> } }>("kinesis", "Kinesis_20131202", "DescribeStream", { StreamName: selectedName }, "1.1", activeRegion);
                  const shardId = desc.StreamDescription?.Shards?.[0]?.ShardId;
                  if (!shardId) throw new Error("No shards found");
                  const it = await awsJson<{ ShardIterator: string }>("kinesis", "Kinesis_20131202", "GetShardIterator", { StreamName: selectedName, ShardId: shardId, ShardIteratorType: "TRIM_HORIZON" }, "1.1", activeRegion);
                  const gr = await awsJson<{ Records?: Array<{ SequenceNumber?: string; PartitionKey?: string; Data?: string }> }>("kinesis", "Kinesis_20131202", "GetRecords", { ShardIterator: it.ShardIterator, Limit: 25 }, "1.1", activeRegion);
                  const decoded = (gr.Records ?? []).map((r) => ({ SequenceNumber: r.SequenceNumber, PartitionKey: r.PartitionKey, data: r.Data ? base64ToUtf8(r.Data) : "" }));
                  setRecords(decoded);
                  notifySuccess(`Read ${decoded.length} record(s)`);
                } catch (e) {
                  notifyError("GetRecords failed", e instanceof Error ? e.message : String(e));
                } finally {
                  setBusy(false);
                }
              }}
            >
              Get records (TRIM_HORIZON)
            </Button>
          </SpaceBetween>
          <Table
            variant="embedded"
            items={records}
            columnDefinitions={[
              { id: "seq", header: "Sequence #", cell: (r) => <span className="aws-mono">{r.SequenceNumber}</span> },
              { id: "pk", header: "Partition key", cell: (r) => r.PartitionKey },
              { id: "d", header: "Data", cell: (r) => <span className="aws-mono">{r.data}</span> },
            ]}
            empty={<Box textAlign="center">No records loaded.</Box>}
          />
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedName, streams, partKey, recData, records, busy, activeRegion]);

  return (
    <SpaceBetween size="l">
      <Table
        loading={q.isLoading}
        selectionType="single"
        selectedItems={streams.filter((s) => s === selectedName).map((name) => ({ name }))}
        onSelectionChange={({ detail }) => { setRecords([]); setSelectedName(detail.selectedItems[0]?.name || null); }}
        trackBy="name"
        header={
          <Header
            variant="h1"
            counter={`(${col.filteredItems.length}/${streams.length})`}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => q.refetch()} />
                <Button disabled={!selectedName} onClick={() => selectedName && run("Deleted stream", () => awsJson("kinesis", "Kinesis_20131202", "DeleteStream", { StreamName: selectedName }, "1.1", activeRegion))}>Delete</Button>
                <Button variant="primary" onClick={() => { setStreamName(""); setCreateOpen(true); }}>Create data stream</Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="kinesis" size="md" /><span>Data streams</span></span>
          </Header>
        }
        filter={col.filterControl("Filter streams")}
        pagination={col.paginationControl()}
        preferences={col.preferencesControl()}
        items={col.pageItems}
        columnDefinitions={[{ id: "name", header: "Stream name", cell: (s) => <ResourceLabel type="stream"><Link onFollow={() => setSelectedName(s.name)}>{s.name}</Link></ResourceLabel> }]}
        empty={<Box textAlign="center">No Kinesis streams yet.</Box>}
      />

      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header="Create data stream"
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setCreateOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => run("Created Kinesis stream", async () => { await awsJson("kinesis", "Kinesis_20131202", "CreateStream", { StreamName: streamName.trim(), ShardCount: Number(shardCount || 1) }, "1.1", activeRegion); setCreateOpen(false); })}>Create</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          <FormField label="Stream name"><Input value={streamName} onChange={({ detail }) => setStreamName(detail.value)} placeholder="events-stream" /></FormField>
          <FormField label="Shard count"><Input value={shardCount} onChange={({ detail }) => setShardCount(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
