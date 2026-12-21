import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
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
  fetchDataOverview,
  fetchFirehoseOverview,
  fetchKinesisStreamDetail,
} from "../api";
import { awsJson, base64ToUtf8, utf8ToBase64 } from "../awsClient";
import { ResourceLabel } from "../components/ResourceTable";
import {
  AwsConfirmDeleteModal,
  AwsCreatePage,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

function FirehoseView() {
  const { activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const fhQ = useQuery({ queryKey: ["firehose", activeRegion], queryFn: () => fetchFirehoseOverview(activeRegion) });
  const s3Q = useQuery({
    queryKey: ["s3-buckets", activeRegion],
    queryFn: () => apiGet<{ buckets?: Array<{ name: string }> }>("/api/console/s3/buckets"),
  });
  const iamQ = useQuery({
    queryKey: ["iam"],
    queryFn: () => apiGet<{ roles?: Array<{ arn: string; name: string }> }>("/api/console/iam/overview"),
  });

  const streams = fhQ.data?.streams ?? [];
  const buckets = s3Q.data?.buckets ?? [];
  const roles = iamQ.data?.roles ?? [];
  type FhRow = { DeliveryStreamName?: string; DeliveryStreamStatus?: string; DeliveryStreamType?: string; DeliveryStreamARN?: string };
  const selectFhRef = useRef<((items: readonly FhRow[]) => void) | null>(null);
  const [deleteFhModal, setDeleteFhModal] = useState<FhRow[] | null>(null);
  const fhColumns = useMemo<AwsColumnDef<FhRow>[]>(
    () => [
      { id: "name", header: "Delivery stream name", alwaysVisible: true, sortValue: (s) => s.DeliveryStreamName || "", cell: (s) => <ResourceLabel type="stream"><Link onFollow={() => selectFhRef.current?.([s])}>{s.DeliveryStreamName}</Link></ResourceLabel> },
      { id: "type", header: "Type", sortValue: (s) => s.DeliveryStreamType || "DirectPut", cell: (s) => s.DeliveryStreamType || "DirectPut" },
      { id: "st", header: "Status", sortValue: (s) => s.DeliveryStreamStatus || "ACTIVE", cell: (s) => <StatusIndicator type="success">{s.DeliveryStreamStatus || "ACTIVE"}</StatusIndicator> },
    ],
    [],
  );
  const col = useAwsCollection<FhRow>({
    items: streams as FhRow[],
    columnDefinitions: fhColumns,
    trackBy: (s) => s.DeliveryStreamName || "",
    storageKey: "kinesis.firehose",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter delivery streams",
    filteringProperties: [
      { key: "name", propertyLabel: "Delivery stream name", getValue: (s) => s.DeliveryStreamName },
      { key: "type", propertyLabel: "Type", getValue: (s) => s.DeliveryStreamType || "DirectPut" },
      { key: "status", propertyLabel: "Status", getValue: (s) => s.DeliveryStreamStatus || "ACTIVE" },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: fhQ.isLoading,
    emptyTitle: "No delivery streams",
    emptySubtitle: "No Firehose delivery streams yet.",
    tableLabel: "Firehose delivery streams",
  });
  selectFhRef.current = col.setSelectedItems;

  const selectedName = col.selectedItems.length === 1 ? col.selectedItems[0].DeliveryStreamName ?? null : null;
  const setSelectedName = (n: string | null) => {
    if (!n) { col.setSelectedItems([]); return; }
    const found = (streams as FhRow[]).find((s) => s.DeliveryStreamName === n);
    col.setSelectedItems(found ? [found] : []);
  };
  const [createOpen, setCreateOpen] = useState(false);
  const [dsName, setDsName] = useState("");
  const [bucketName, setBucketName] = useState("");
  const [roleArn, setRoleArn] = useState("");
  const [payload, setPayload] = useState('{"event":"audit","ok":true}\n');
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    setSelectedName(null);
  }, [activeRegion]);

  useEffect(() => {
    if (selectedName && streams.length > 0 && !streams.some((s) => s.DeliveryStreamName === selectedName)) {
      setSelectedName(null);
    }
  }, [streams, selectedName]);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      await qc.invalidateQueries({ queryKey: ["firehose"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    const ds = selectedName ? streams.find((s) => s.DeliveryStreamName === selectedName) : undefined;
    if (!ds) {
      clearSplitPanel();
      return;
    }
    setSplitPanel({
      header: `Delivery stream: ${ds.DeliveryStreamName}`,
      content: (
        <SpaceBetween size="m">
          <KeyValuePairs
            columns={3}
            items={[
              { label: "Status", value: <StatusIndicator type="success">{ds.DeliveryStreamStatus || "ACTIVE"}</StatusIndicator> },
              { label: "Type", value: ds.DeliveryStreamType || "DirectPut" },
              { label: "ARN", value: <span className="aws-mono">{ds.DeliveryStreamARN || "—"}</span> },
            ]}
          />
          <FormField label="Test record payload">
            <Textarea rows={3} className="aws-code-editor" value={payload} onChange={({ detail }) => setPayload(detail.value)} />
          </FormField>
          <Button
            variant="primary"
            loading={busy}
            onClick={() =>
              run("Put Firehose record", () =>
                awsJson(
                  "firehose",
                  "Firehose_20150804",
                  "PutRecord",
                  { DeliveryStreamName: ds.DeliveryStreamName, Record: { Data: utf8ToBase64(payload) } },
                  "1.1",
                  activeRegion,
                ),
              )
            }
          >
            Send test record
          </Button>
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedName, fhQ.data, payload, busy, activeRegion]);

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create Firehose delivery stream"
        description="Deliver streaming data directly into an Amazon S3 bucket."
        service="kinesis"
        view="firehose"
        iconId="kinesis"
        submitLabel="Create"
        loading={busy}
        submitDisabled={!dsName.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() =>
          void run("Created Firehose stream", async () => {
            await awsJson(
              "firehose",
              "Firehose_20150804",
              "CreateDeliveryStream",
              {
                DeliveryStreamName: dsName.trim(),
                DeliveryStreamType: "DirectPut",
                S3DestinationConfiguration: { BucketARN: `arn:aws:s3:::${bucketName}`, RoleARN: roleArn },
              },
              "1.1",
              activeRegion,
            );
            setCreateOpen(false);
          })
        }
      >
        <Container header={<Header variant="h2">Delivery stream settings</Header>}>
          <SpaceBetween size="m">
            <FormField label="Delivery stream name">
              <Input value={dsName} onChange={({ detail }) => setDsName(detail.value)} placeholder="logs-to-s3" />
            </FormField>
            <FormField label="Destination S3 bucket">
              <Select
                selectedOption={bucketName ? { value: bucketName, label: bucketName } : null}
                onChange={({ detail }) => setBucketName(detail.selectedOption.value || "")}
                options={buckets.map((b) => ({ value: b.name, label: b.name }))}
              />
            </FormField>
            <FormField label="Delivery IAM role">
              <Select
                selectedOption={roleArn ? { value: roleArn, label: roleArn } : null}
                onChange={({ detail }) => setRoleArn(detail.selectedOption.value || "")}
                options={roles.map((r) => ({ value: r.arn, label: `${r.name} (${r.arn})` }))}
              />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      <Table<FhRow>
        {...col.tableProps}
        stickyHeader={false}
        header={
          <Header
            variant="h1"
            counter={col.headerCounter}
            info={<AwsInfoLink service="kinesis" view="firehose" />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => fhQ.refetch()} />
                <ButtonDropdown
                  disabled={col.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteFhModal([...col.selectedItems]);
                  }}
                  items={[{ id: "delete", text: col.selectedItems.length > 1 ? `Delete (${col.selectedItems.length})` : "Delete" }]}
                >
                  Actions
                </ButtonDropdown>
                <Button
                  variant="primary"
                  onClick={() => {
                    setDsName("");
                    setBucketName(buckets[0]?.name || "");
                    setRoleArn(roles[0]?.arn || "");
                    setCreateOpen(true);
                  }}
                >
                  Create Firehose stream
                </Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="kinesis" size="md" /><span>Amazon Data Firehose</span></span>
          </Header>
        }
      />
      <AwsConfirmDeleteModal
        visible={deleteFhModal !== null}
        title={`Delete delivery stream${(deleteFhModal?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="delivery stream"
        resourceNames={(deleteFhModal ?? []).map((s) => s.DeliveryStreamName || "")}
        confirmWord={(deleteFhModal?.length ?? 0) === 1 ? deleteFhModal![0].DeliveryStreamName || "delete" : "delete"}
        loading={busy}
        onDismiss={() => setDeleteFhModal(null)}
        onConfirm={async () => {
          const items = deleteFhModal ?? [];
          if (items.length === 0) return;
          await run(`Deleted ${items.length} delivery stream(s)`, async () => {
            for (const s of items) {
              if (s.DeliveryStreamName) await awsJson("firehose", "Firehose_20150804", "DeleteDeliveryStream", { DeliveryStreamName: s.DeliveryStreamName }, "1.1", activeRegion);
            }
            col.setSelectedItems([]);
            setDeleteFhModal(null);
          });
        }}
      />

    </SpaceBetween>
  );
}

export function KinesisPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  useLayoutContentType("table");
  if (route.view === "firehose") return <FirehoseView />;
  return <DataStreamsView activeRegion={activeRegion} setSplitPanel={setSplitPanel} clearSplitPanel={clearSplitPanel} />;
}

function DataStreamsView({
  activeRegion,
  setSplitPanel,
  clearSplitPanel,
}: {
  activeRegion: string;
  setSplitPanel: ReturnType<typeof useConsole>["setSplitPanel"];
  clearSplitPanel: ReturnType<typeof useConsole>["clearSplitPanel"];
}) {
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["data", activeRegion], queryFn: () => fetchDataOverview(activeRegion) });
  const streams = q.data?.streams ?? [];
  const selectDsRef = useRef<((items: readonly { name: string }[]) => void) | null>(null);
  const [deleteDsModal, setDeleteDsModal] = useState<Array<{ name: string }> | null>(null);
  const dsColumns = useMemo<AwsColumnDef<{ name: string }>[]>(
    () => [{ id: "name", header: "Stream name", alwaysVisible: true, sortValue: (s) => s.name, cell: (s) => <ResourceLabel type="stream"><Link onFollow={() => selectDsRef.current?.([s])}>{s.name}</Link></ResourceLabel> }],
    [],
  );
  const col = useAwsCollection<{ name: string }>({
    items: streams.map((name) => ({ name })),
    columnDefinitions: dsColumns,
    trackBy: (s) => s.name,
    storageKey: "kinesis.streams",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter streams",
    filteringProperties: [{ key: "name", propertyLabel: "Stream name", getValue: (s) => s.name }],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No streams",
    emptySubtitle: "No Kinesis streams yet.",
    tableLabel: "Kinesis data streams",
  });
  selectDsRef.current = col.setSelectedItems;

  const selectedName = col.selectedItems.length === 1 ? col.selectedItems[0].name : null;
  const setSelectedName = (n: string | null) => {
    col.setSelectedItems(n ? [{ name: n }] : []);
  };
  const [panelTab, setPanelTab] = useState("shards");
  const [createOpen, setCreateOpen] = useState(false);
  const [streamName, setStreamName] = useState("");
  const [shardCount, setShardCount] = useState("1");
  const [targetShards, setTargetShards] = useState("2");
  const [partKey, setPartKey] = useState("pk-1");
  const [recData, setRecData] = useState('{"event":"click"}');
  const [batchData, setBatchData] = useState('[{"PartitionKey":"pk-1","Data":"hello"},{"PartitionKey":"pk-2","Data":"world"}]');
  const [records, setRecords] = useState<Array<{ SequenceNumber?: string; PartitionKey?: string; data: string }>>([]);
  const [consumers, setConsumers] = useState<Array<{ ConsumerName: string; ConsumerARN: string; ConsumerStatus?: string }>>([]);
  const [consumerName, setConsumerName] = useState("");
  const [tagKey, setTagKey] = useState("");
  const [tagVal, setTagVal] = useState("");
  const [busy, setBusy] = useState(false);

  const selectedExists = Boolean(selectedName && streams.includes(selectedName));

  useEffect(() => {
    setSelectedName(null);
    setRecords([]);
  }, [activeRegion]);

  useEffect(() => {
    if (selectedName && streams.length > 0 && !streams.includes(selectedName)) {
      setSelectedName(null);
      setRecords([]);
    }
  }, [streams, selectedName]);

  const detailQ = useQuery({
    queryKey: ["kinesis-detail", activeRegion, selectedName],
    queryFn: () => fetchKinesisStreamDetail(selectedName!, activeRegion),
    enabled: selectedExists,
  });

  useEffect(() => {
    setRecords([]);
    setConsumers([]);
    setConsumerName("");
  }, [selectedName]);

  const loadConsumers = async (streamArn: string) => {
    if (!streamArn) return;
    try {
      const res = await awsJson<{ Consumers?: Array<{ ConsumerName: string; ConsumerARN: string; ConsumerStatus?: string }> }>(
        "kinesis",
        "Kinesis_20131202",
        "ListStreamConsumers",
        { StreamARN: streamArn },
        "1.1",
        activeRegion,
      );
      setConsumers(res.Consumers ?? []);
    } catch {
      setConsumers([]);
    }
  };

  useEffect(() => {
    const arn = detailQ.data?.stream?.StreamARN;
    if (selectedName && arn) {
      void loadConsumers(arn);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedName, detailQ.data?.stream?.StreamARN, activeRegion]);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      await qc.invalidateQueries({ queryKey: ["data"] });
      if (selectedName) {
        await qc.invalidateQueries({ queryKey: ["kinesis-detail", activeRegion, selectedName] });
      }
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (!selectedName || !selectedExists) {
      clearSplitPanel();
      return;
    }
    const shards = detailQ.data?.stream?.Shards ?? [];
    const tags = detailQ.data?.tags ?? [];
    setSplitPanel({
      header: `Data stream: ${selectedName}`,
      content: (
        <Tabs
          activeTabId={panelTab}
          onChange={({ detail }) => setPanelTab(detail.activeTabId)}
          tabs={[
            {
              id: "shards",
              label: `Shards & Scaling (${shards.length})`,
              content: (
                <SpaceBetween size="m">
                  <KeyValuePairs
                    columns={3}
                    items={[
                      { label: "Status", value: <StatusIndicator type="success">{detailQ.data?.stream?.StreamStatus || "ACTIVE"}</StatusIndicator> },
                      { label: "Shards", value: String(shards.length) },
                      { label: "ARN", value: <span className="aws-mono">{detailQ.data?.stream?.StreamARN || "—"}</span> },
                    ]}
                  />
                  <SpaceBetween direction="horizontal" size="xs">
                    <FormField label="Target shard count">
                      <Input value={targetShards} onChange={({ detail }) => setTargetShards(detail.value)} />
                    </FormField>
                    <Box padding={{ top: "l" }}>
                      <Button
                        loading={busy}
                        onClick={() =>
                          run("Updated shard count", () =>
                            awsJson(
                              "kinesis",
                              "Kinesis_20131202",
                              "UpdateShardCount",
                              { StreamName: selectedName, TargetShardCount: Number(targetShards || 1), ScalingType: "UNIFORM_SCALING" },
                              "1.1",
                              activeRegion,
                            ),
                          )
                        }
                      >
                        Update shard count
                      </Button>
                    </Box>
                  </SpaceBetween>
                  <Table
                    variant="embedded"
                    loading={detailQ.isLoading}
                    items={shards}
                    columnDefinitions={[
                      { id: "id", header: "Shard ID", cell: (sh) => <span className="aws-mono">{sh.ShardId}</span> },
                      { id: "start", header: "Start hash key", cell: (sh) => <span className="aws-mono">{sh.HashKeyRange?.StartingHashKey || "—"}</span> },
                      { id: "end", header: "End hash key", cell: (sh) => <span className="aws-mono">{sh.HashKeyRange?.EndingHashKey || "—"}</span> },
                    ]}
                    empty={<Box textAlign="center">No shards reported.</Box>}
                  />
                </SpaceBetween>
              ),
            },
            {
              id: "data",
              label: "Data Viewer",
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
                      onClick={() =>
                        run("Put record to stream", () =>
                          awsJson("kinesis", "Kinesis_20131202", "PutRecord", { StreamName: selectedName, PartitionKey: partKey, Data: utf8ToBase64(recData) }, "1.1", activeRegion),
                        )
                      }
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
                  <FormField label="Batch PutRecords JSON array">
                    <Textarea rows={2} className="aws-code-editor" value={batchData} onChange={({ detail }) => setBatchData(detail.value)} />
                  </FormField>
                  <Button
                    loading={busy}
                    onClick={() =>
                      run("Put batch records", async () => {
                        const parsed = JSON.parse(batchData) as unknown;
                        if (!Array.isArray(parsed) || parsed.length === 0) {
                          throw new Error("Batch payload must be a non-empty JSON array");
                        }
                        const recs = parsed.map((r, idx) => {
                          if (!r || typeof r !== "object") throw new Error(`Record ${idx} must be an object`);
                          const rec = r as Record<string, unknown>;
                          if (typeof rec.PartitionKey !== "string" || !rec.PartitionKey || typeof rec.Data !== "string") {
                            throw new Error(`Record ${idx} requires string PartitionKey and Data`);
                          }
                          return { PartitionKey: rec.PartitionKey, Data: utf8ToBase64(rec.Data) };
                        });
                        const res = await awsJson<{ FailedRecordCount?: number }>(
                          "kinesis",
                          "Kinesis_20131202",
                          "PutRecords",
                          { StreamName: selectedName, Records: recs },
                          "1.1",
                          activeRegion,
                        );
                        if ((res.FailedRecordCount ?? 0) > 0) {
                          throw new Error(`${res.FailedRecordCount} record(s) failed in PutRecords`);
                        }
                      })
                    }
                  >
                    Put batch records
                  </Button>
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
            },
            {
              id: "consumers",
              label: `Enhanced fan-out (${consumers.length})`,
              content: (
                <SpaceBetween size="m">
                  <SpaceBetween direction="horizontal" size="xs">
                    <FormField label="Consumer name">
                      <Input value={consumerName} onChange={({ detail }) => setConsumerName(detail.value)} placeholder="analytics-consumer" />
                    </FormField>
                    <Box padding={{ top: "l" }}>
                      <Button
                        variant="primary"
                        disabled={!consumerName.trim() || !detailQ.data?.stream?.StreamARN || busy}
                        onClick={() =>
                          run(`Registered consumer ${consumerName.trim()}`, async () => {
                            const arn = detailQ.data?.stream?.StreamARN || "";
                            await awsJson(
                              "kinesis",
                              "Kinesis_20131202",
                              "RegisterStreamConsumer",
                              { StreamARN: arn, ConsumerName: consumerName.trim() },
                              "1.1",
                              activeRegion,
                            );
                            setConsumerName("");
                            await loadConsumers(arn);
                          })
                        }
                      >
                        Register consumer
                      </Button>
                    </Box>
                  </SpaceBetween>
                  <Table
                    variant="embedded"
                    items={consumers}
                    trackBy="ConsumerARN"
                    columnDefinitions={[
                      { id: "name", header: "Consumer name", cell: (c) => c.ConsumerName },
                      { id: "st", header: "Status", cell: (c) => <StatusIndicator type="success">{c.ConsumerStatus || "ACTIVE"}</StatusIndicator> },
                      { id: "arn", header: "Consumer ARN", cell: (c) => <span className="aws-mono">{c.ConsumerARN}</span> },
                      {
                        id: "act",
                        header: "Action",
                        cell: (c) => (
                          <Button
                            variant="inline-link"
                            disabled={busy}
                            onClick={() =>
                              run(`Deregistered consumer ${c.ConsumerName}`, async () => {
                                const arn = detailQ.data?.stream?.StreamARN || "";
                                await awsJson(
                                  "kinesis",
                                  "Kinesis_20131202",
                                  "DeregisterStreamConsumer",
                                  { ConsumerARN: c.ConsumerARN },
                                  "1.1",
                                  activeRegion,
                                );
                                await loadConsumers(arn);
                              })
                            }
                          >
                            Deregister
                          </Button>
                        ),
                      },
                    ]}
                    empty={<Box textAlign="center">No enhanced fan-out consumers registered.</Box>}
                  />
                </SpaceBetween>
              ),
            },
            {
              id: "tags",
              label: `Tags (${tags.length})`,
              content: (
                <SpaceBetween size="m">
                  <ColumnLayout columns={3}>
                    <Input value={tagKey} onChange={({ detail }) => setTagKey(detail.value)} placeholder="Key" />
                    <Input value={tagVal} onChange={({ detail }) => setTagVal(detail.value)} placeholder="Value" />
                    <Button
                      disabled={!tagKey.trim()}
                      loading={busy}
                      onClick={() =>
                        run("Added stream tag", async () => {
                          await awsJson(
                            "kinesis",
                            "Kinesis_20131202",
                            "AddTagsToStream",
                            { StreamName: selectedName, Tags: { [tagKey.trim()]: tagVal } },
                            "1.1",
                            activeRegion,
                          );
                          setTagKey("");
                          setTagVal("");
                        })
                      }
                    >
                      Add tag
                    </Button>
                  </ColumnLayout>
                  <Table
                    variant="embedded"
                    items={tags}
                    columnDefinitions={[
                      { id: "k", header: "Key", cell: (t) => t.Key },
                      { id: "v", header: "Value", cell: (t) => t.Value },
                      {
                        id: "act",
                        header: "Action",
                        cell: (t) => (
                          <Button
                            variant="inline-link"
                            onClick={() =>
                              run("Removed stream tag", () =>
                                awsJson("kinesis", "Kinesis_20131202", "RemoveTagsFromStream", { StreamName: selectedName, TagKeys: [t.Key] }, "1.1", activeRegion),
                              )
                            }
                          >
                            Remove
                          </Button>
                        ),
                      },
                    ]}
                    empty={<Box textAlign="center">No tags.</Box>}
                  />
                </SpaceBetween>
              ),
            },
          ]}
        />
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedName, selectedExists, panelTab, streams, detailQ.data, detailQ.isLoading, targetShards, partKey, recData, batchData, records, consumers, consumerName, tagKey, tagVal, busy, activeRegion]);

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create data stream"
        description="Provision an Amazon Kinesis data stream for real-time ingestion."
        service="kinesis"
        view="streams"
        iconId="kinesis"
        submitLabel="Create"
        loading={busy}
        submitDisabled={!streamName.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() =>
          void run("Created Kinesis stream", async () => {
            await awsJson("kinesis", "Kinesis_20131202", "CreateStream", { StreamName: streamName.trim(), ShardCount: Number(shardCount || 1) }, "1.1", activeRegion);
            setCreateOpen(false);
          })
        }
      >
        <Container header={<Header variant="h2">Data stream configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="Stream name">
              <Input value={streamName} onChange={({ detail }) => setStreamName(detail.value)} placeholder="events-stream" />
            </FormField>
            <FormField label="Shard count">
              <Input value={shardCount} onChange={({ detail }) => setShardCount(detail.value)} />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      <Table<{ name: string }>
        {...col.tableProps}
        stickyHeader={false}
        onSelectionChange={({ detail }) => { setRecords([]); col.setSelectedItems(detail.selectedItems); }}
        header={
          <Header
            variant="h1"
            counter={col.headerCounter}
            info={<AwsInfoLink service="kinesis" view="streams" />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => q.refetch()} />
                <ButtonDropdown
                  disabled={col.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteDsModal([...col.selectedItems]);
                  }}
                  items={[{ id: "delete", text: col.selectedItems.length > 1 ? `Delete (${col.selectedItems.length})` : "Delete" }]}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => { setStreamName(""); setCreateOpen(true); }}>Create data stream</Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="kinesis" size="md" /><span>Data streams</span></span>
          </Header>
        }
      />
      <AwsConfirmDeleteModal
        visible={deleteDsModal !== null}
        title={`Delete data stream${(deleteDsModal?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="data stream"
        resourceNames={(deleteDsModal ?? []).map((s) => s.name)}
        confirmWord={(deleteDsModal?.length ?? 0) === 1 ? deleteDsModal![0].name : "delete"}
        loading={busy}
        onDismiss={() => setDeleteDsModal(null)}
        onConfirm={async () => {
          const items = deleteDsModal ?? [];
          if (items.length === 0) return;
          await run(`Deleted ${items.length} data stream(s)`, async () => {
            for (const s of items) {
              await awsJson("kinesis", "Kinesis_20131202", "DeleteStream", { StreamName: s.name }, "1.1", activeRegion);
            }
            col.setSelectedItems([]);
            setDeleteDsModal(null);
          });
        }}
      />

    </SpaceBetween>
  );
}
