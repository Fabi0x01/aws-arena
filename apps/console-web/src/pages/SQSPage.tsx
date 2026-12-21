import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import Checkbox from "@cloudscape-design/components/checkbox";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import ExpandableSection from "@cloudscape-design/components/expandable-section";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import Tiles from "@cloudscape-design/components/tiles";
import { fetchDataOverview, fetchSQSQueueDetail } from "../api";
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

interface SQSMsg {
  MessageId?: string;
  Body?: string;
  ReceiptHandle?: string;
}

interface SQSMoveTask {
  TaskHandle?: string;
  SourceArn?: string;
  DestinationArn?: string;
  Status?: string;
  ApproximateNumberOfMessagesMoved?: number;
  StartedTimestamp?: number;
}

export function SQSPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  useLayoutContentType("table");
  const q = useQuery({ queryKey: ["data", activeRegion], queryFn: () => fetchDataOverview(activeRegion) });
  const queues = q.data?.queues ?? [];
  type QueueRow = { url: string; name: string };
  const queueRows: QueueRow[] = useMemo(() => queues.map((url) => ({ url, name: url.split("/").pop() || url })), [queues]);
  const selectQueueRef = useRef<((items: readonly QueueRow[]) => void) | null>(null);
  const [deleteQueuesModal, setDeleteQueuesModal] = useState<QueueRow[] | null>(null);
  const columns = useMemo<AwsColumnDef<QueueRow>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, sortValue: (item) => item.name, cell: (item) => <ResourceLabel type="queue"><Link onFollow={() => selectQueueRef.current?.([item])}>{item.name}</Link></ResourceLabel> },
      { id: "url", header: "Queue URL", sortValue: (item) => item.url, cell: (item) => <AwsCopyableValue value={item.url} copyLabel="Queue URL" /> },
    ],
    [],
  );
  const col = useAwsCollection<QueueRow>({
    items: queueRows,
    columnDefinitions: columns,
    trackBy: (item) => item.url,
    storageKey: "sqs.queues",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter queues",
    filteringProperties: [
      { key: "name", propertyLabel: "Queue name", getValue: (item) => item.name },
      { key: "url", propertyLabel: "URL", getValue: (item) => item.url },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No queues",
    emptySubtitle: "No SQS queues yet.",
    tableLabel: "SQS queues",
  });
  selectQueueRef.current = col.setSelectedItems;

  const selectedUrl = col.selectedItems.length === 1 ? col.selectedItems[0].url : null;
  const lastDeepLinkRef = useRef<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [queueName, setQueueName] = useState("");
  const [isFifo, setIsFifo] = useState(false);
  const [dlqArn, setDlqArn] = useState("");
  const [maxReceive, setMaxReceive] = useState("3");

  const [msgBody, setMsgBody] = useState('{"hello":"sqs"}');
  const [messages, setMessages] = useState<SQSMsg[]>([]);
  const [visTimeout, setVisTimeout] = useState("30");
  const [policyDraft, setPolicyDraft] = useState("");
  const [tagKey, setTagKey] = useState("");
  const [tagVal, setTagVal] = useState("");
  const [redriveModalOpen, setRedriveModalOpen] = useState(false);
  const [redriveDestArn, setRedriveDestArn] = useState("");
  const [moveTasks, setMoveTasks] = useState<SQSMoveTask[]>([]);
  const [busy, setBusy] = useState(false);

  const detailQ = useQuery({
    queryKey: ["sqs-detail", activeRegion, selectedUrl],
    queryFn: () => fetchSQSQueueDetail(selectedUrl!, activeRegion),
    enabled: Boolean(selectedUrl) && queues.includes(selectedUrl!),
  });

  useEffect(() => {
    col.setSelectedItems([]);
    setMessages([]);
    clearSplitPanel();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeRegion, clearSplitPanel]);

  useEffect(() => {
    const rid = route.resourceId;
    if (!rid) {
      lastDeepLinkRef.current = null;
      return;
    }
    const key = `${activeRegion}:${rid}`;
    if (lastDeepLinkRef.current === key) return;
    const match = queueRows.find((u) => u.url === rid || u.name === rid);
    if (match) {
      lastDeepLinkRef.current = key;
      col.setSelectedItems([match]);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [route.resourceId, activeRegion, queueRows]);

  const [hydratedUrl, setHydratedUrl] = useState<string | null>(null);
  useEffect(() => {
    setMessages([]);
    setPolicyDraft("");
    setMoveTasks([]);
    setRedriveDestArn("");
    setHydratedUrl(null);
  }, [selectedUrl]);

  const loadMoveTasks = async (queueArn: string) => {
    if (!queueArn) return;
    try {
      const res = await awsJson<{ Results?: SQSMoveTask[] }>("sqs", "AmazonSQS", "ListMessageMoveTasks", { SourceArn: queueArn }, "1.0", activeRegion);
      setMoveTasks(res.Results ?? []);
    } catch {
      setMoveTasks([]);
    }
  };

  useEffect(() => {
    const qArn = detailQ.data?.attributes?.QueueArn;
    if (selectedUrl && qArn) {
      void loadMoveTasks(qArn);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedUrl, detailQ.data?.attributes?.QueueArn, activeRegion]);

  useEffect(() => {
    if (!selectedUrl || !detailQ.data || hydratedUrl === selectedUrl) return;
    setPolicyDraft(detailQ.data.attributes?.Policy ? prettyJson(detailQ.data.attributes.Policy) : "");
    setHydratedUrl(selectedUrl);
  }, [selectedUrl, detailQ.data, hydratedUrl]);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      qc.invalidateQueries({ queryKey: ["data"] });
      qc.invalidateQueries({ queryKey: ["sqs-detail"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (!selectedUrl || !queues.includes(selectedUrl)) {
      clearSplitPanel();
      return;
    }
    const qName = selectedUrl.split("/").pop() || selectedUrl;
    const attrs = detailQ.data?.attributes ?? {};
    const tags = Object.entries(detailQ.data?.tags ?? {});
    setSplitPanel({
      header: `Queue: ${qName}`,
      content: (
        <Tabs
          tabs={[
            {
              id: "details",
              label: "Details & DLQ",
              content: (
                <SpaceBetween size="m">
                  <KeyValuePairs
                    columns={2}
                    items={[
                      { label: "Queue ARN", value: <span className="aws-mono">{attrs.QueueArn || "—"}</span> },
                      { label: "URL", value: <span className="aws-mono">{selectedUrl}</span> },
                      { label: "Visible / In-flight", value: `${attrs.ApproximateNumberOfMessages ?? "0"} / ${attrs.ApproximateNumberOfMessagesNotVisible ?? "0"}` },
                      { label: "FIFO", value: attrs.FifoQueue === "true" ? "Yes" : "No" },
                      { label: "RedrivePolicy (DLQ)", value: <span className="aws-mono">{attrs.RedrivePolicy || "None"}</span> },
                    ]}
                  />
                  <SpaceBetween direction="horizontal" size="xs">
                    <Button
                      disabled={!attrs.QueueArn || busy}
                      onClick={() => {
                        setRedriveDestArn("");
                        setRedriveModalOpen(true);
                      }}
                    >
                      Start DLQ redrive
                    </Button>
                    <Button
                      iconName="refresh"
                      disabled={!attrs.QueueArn || busy}
                      onClick={() => attrs.QueueArn && void loadMoveTasks(attrs.QueueArn)}
                    >
                      Refresh tasks
                    </Button>
                  </SpaceBetween>
                  {moveTasks.length > 0 && (
                    <Table<SQSMoveTask>
                      variant="embedded"
                      items={moveTasks}
                      trackBy={(t) => t.TaskHandle || ""}
                      columnDefinitions={[
                        { id: "h", header: "Task handle", cell: (t) => <span className="aws-mono">{t.TaskHandle}</span> },
                        { id: "st", header: "Status", cell: (t) => t.Status || "—" },
                        { id: "mv", header: "Moved", cell: (t) => String(t.ApproximateNumberOfMessagesMoved ?? 0) },
                        { id: "dst", header: "Destination ARN", cell: (t) => <span className="aws-mono">{t.DestinationArn || "Source queue"}</span> },
                        {
                          id: "act",
                          header: "Action",
                          cell: (t) =>
                            t.Status === "RUNNING" && t.TaskHandle ? (
                              <Button
                                variant="inline-link"
                                disabled={busy}
                                onClick={() =>
                                  run("Cancelled redrive task", async () => {
                                    await awsJson("sqs", "AmazonSQS", "CancelMessageMoveTask", { TaskHandle: t.TaskHandle }, "1.0", activeRegion);
                                    if (attrs.QueueArn) await loadMoveTasks(attrs.QueueArn);
                                  })
                                }
                              >
                                Cancel
                              </Button>
                            ) : null,
                        },
                      ]}
                    />
                  )}
                </SpaceBetween>
              ),
            },
            {
              id: "messages",
              label: "Send & receive",
              content: (
                <SpaceBetween size="m">
                  <FormField label="Message body"><Textarea rows={3} className="aws-code-editor" value={msgBody} onChange={({ detail }) => setMsgBody(detail.value)} /></FormField>
                  <SpaceBetween direction="horizontal" size="xs">
                    <Button
                      variant="primary"
                      loading={busy}
                      onClick={() =>
                        run("Sent message", () =>
                          awsJson("sqs", "AmazonSQS", "SendMessage", {
                            QueueUrl: selectedUrl,
                            MessageBody: msgBody,
                            ...(qName.endsWith(".fifo") ? { MessageGroupId: "default", MessageDeduplicationId: `dedup-${Date.now()}` } : {}),
                          }, "1.0", activeRegion),
                        )
                      }
                    >
                      Send message
                    </Button>
                    <Button
                      loading={busy}
                      onClick={() =>
                        run("Polled messages", async () => {
                          const res = await awsJson<{ Messages?: SQSMsg[] }>("sqs", "AmazonSQS", "ReceiveMessage", { QueueUrl: selectedUrl, MaxNumberOfMessages: 10 }, "1.0", activeRegion);
                          setMessages(res.Messages ?? []);
                        })
                      }
                    >
                      Poll for messages
                    </Button>
                    <Button onClick={() => run("Purged queue", async () => { await awsJson("sqs", "AmazonSQS", "PurgeQueue", { QueueUrl: selectedUrl }, "1.0", activeRegion); setMessages([]); })}>
                      Purge queue
                    </Button>
                  </SpaceBetween>
                  <SpaceBetween direction="horizontal" size="xs">
                    <Input value={visTimeout} onChange={({ detail }) => setVisTimeout(detail.value)} placeholder="30" />
                    <Box variant="small">Visibility timeout (seconds) for button below</Box>
                  </SpaceBetween>
                  <Table
                    variant="embedded"
                    items={messages}
                    columnDefinitions={[
                      { id: "id", header: "Message ID", cell: (m) => <span className="aws-mono">{m.MessageId}</span> },
                      { id: "body", header: "Body", cell: (m) => <span className="aws-mono">{m.Body}</span> },
                      {
                        id: "act",
                        header: "Actions",
                        cell: (m) => m.ReceiptHandle && (
                          <SpaceBetween direction="horizontal" size="xs">
                            <Button variant="inline-link" onClick={() => run("Updated visibility", () => awsJson("sqs", "AmazonSQS", "ChangeMessageVisibility", { QueueUrl: selectedUrl, ReceiptHandle: m.ReceiptHandle, VisibilityTimeout: Number(visTimeout || 30) }, "1.0", activeRegion))}>
                              Set visibility
                            </Button>
                            <Button variant="inline-link" onClick={() => run("Deleted message", async () => { await awsJson("sqs", "AmazonSQS", "DeleteMessage", { QueueUrl: selectedUrl, ReceiptHandle: m.ReceiptHandle }, "1.0", activeRegion); setMessages((prev) => prev.filter((x) => x.MessageId !== m.MessageId)); })}>
                              Delete
                            </Button>
                          </SpaceBetween>
                        ),
                      },
                    ]}
                    empty={<Box textAlign="center">No messages polled yet.</Box>}
                  />
                </SpaceBetween>
              ),
            },
            {
              id: "policy",
              label: "Access policy",
              content: (
                <SpaceBetween size="m">
                  <FormField label="Queue Policy JSON"><Textarea rows={6} className="aws-code-editor" value={policyDraft} onChange={({ detail }) => setPolicyDraft(detail.value)} /></FormField>
                  <Button variant="primary" onClick={() => run("Saved queue policy", async () => {
                    const trimmed = policyDraft.trim();
                    if (trimmed) JSON.parse(trimmed);
                    await awsJson("sqs", "AmazonSQS", "SetQueueAttributes", { QueueUrl: selectedUrl, Attributes: { Policy: trimmed } }, "1.0", activeRegion);
                  })}>
                    Save policy
                  </Button>
                </SpaceBetween>
              ),
            },
            {
              id: "tags",
              label: `Tags (${tags.length})`,
              content: (
                <SpaceBetween size="m">
                  <ColumnLayout columns={3}>
                    <FormField label="Key"><Input value={tagKey} onChange={({ detail }) => setTagKey(detail.value)} /></FormField>
                    <FormField label="Value"><Input value={tagVal} onChange={({ detail }) => setTagVal(detail.value)} /></FormField>
                    <FormField label="Action">
                      <Button disabled={!tagKey.trim()} onClick={() => run("Tagged queue", async () => { await awsJson("sqs", "AmazonSQS", "TagQueue", { QueueUrl: selectedUrl, Tags: { [tagKey.trim()]: tagVal } }, "1.0", activeRegion); setTagKey(""); setTagVal(""); })}>
                        Add tag
                      </Button>
                    </FormField>
                  </ColumnLayout>
                  <Table
                    variant="embedded"
                    items={tags.map(([k, v]) => ({ key: k, value: v }))}
                    columnDefinitions={[
                      { id: "k", header: "Key", cell: (t) => <span className="aws-mono">{t.key}</span> },
                      { id: "v", header: "Value", cell: (t) => t.value },
                      { id: "rm", header: "Action", cell: (t) => <Button variant="inline-link" onClick={() => run("Removed tag", () => awsJson("sqs", "AmazonSQS", "UntagQueue", { QueueUrl: selectedUrl, TagKeys: [t.key] }, "1.0", activeRegion))}>Remove</Button> },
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
  }, [selectedUrl, queues, detailQ.data, msgBody, messages, visTimeout, policyDraft, tagKey, tagVal, moveTasks, busy, activeRegion]);

  if (createOpen) {
    const resolvedName = isFifo && queueName.trim() && !queueName.trim().endsWith(".fifo")
      ? `${queueName.trim()}.fifo`
      : queueName.trim();
    return (
      <AwsCreatePage
        title="Create queue"
        description="Configure a Standard or FIFO Amazon SQS message queue."
        service="sqs"
        view="queues"
        iconId="sqs"
        submitLabel="Create queue"
        loading={busy}
        submitDisabled={!queueName.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() =>
          void run("Created queue", async () => {
            const name = isFifo && !queueName.trim().endsWith(".fifo") ? `${queueName.trim()}.fifo` : queueName.trim();
            const attributes: Record<string, string> = {};
            if (isFifo) {
              attributes.FifoQueue = "true";
              attributes.ContentBasedDeduplication = "true";
            }
            if (dlqArn.trim()) {
              const mrc = Number.parseInt(maxReceive || "3", 10);
              if (!Number.isFinite(mrc) || mrc < 1) throw new Error("Max receive count must be an integer >= 1");
              attributes.RedrivePolicy = JSON.stringify({ deadLetterTargetArn: dlqArn.trim(), maxReceiveCount: mrc });
            }
            await awsJson("sqs", "AmazonSQS", "CreateQueue", { QueueName: name, ...(Object.keys(attributes).length > 0 ? { Attributes: attributes } : {}) }, "1.0", activeRegion);
            setCreateOpen(false);
          })
        }
        summary={
          <Container header={<Header variant="h2">Queue summary</Header>}>
            <KeyValuePairs
              items={[
                { label: "Queue type", value: isFifo ? "FIFO" : "Standard" },
                { label: "Name", value: resolvedName || "—" },
                { label: "Dead-letter queue", value: dlqArn.trim() ? "Configured" : "None" },
                { label: "Region", value: activeRegion },
              ]}
            />
          </Container>
        }
      >
        <Container header={<Header variant="h2">Details</Header>}>
          <SpaceBetween size="m">
            <FormField label="Type">
              <Tiles
                value={isFifo ? "fifo" : "standard"}
                onChange={({ detail }) => setIsFifo(detail.value === "fifo")}
                columns={2}
                items={[
                  { value: "standard", label: "Standard", description: "At-least-once delivery, best-effort ordering." },
                  { value: "fifo", label: "FIFO", description: "First-in-first-out delivery with content-based deduplication." },
                ]}
              />
            </FormField>
            <FormField label="Queue name" description={isFifo ? "A .fifo suffix is appended automatically if omitted." : undefined}>
              <Input value={queueName} onChange={({ detail }) => setQueueName(detail.value)} placeholder="jobs-queue" />
            </FormField>
          </SpaceBetween>
        </Container>
        <Container header={<Header variant="h2">Dead-letter queue</Header>}>
          <ExpandableSection headerText="Redrive policy (optional)" defaultExpanded={Boolean(dlqArn)}>
            <ColumnLayout columns={2}>
              <FormField label="DLQ ARN (optional)">
                <Input value={dlqArn} onChange={({ detail }) => setDlqArn(detail.value)} placeholder="arn:aws:sqs:..." />
              </FormField>
              <FormField label="Max receives">
                <Input value={maxReceive} onChange={({ detail }) => setMaxReceive(detail.value)} />
              </FormField>
            </ColumnLayout>
          </ExpandableSection>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      <Table<QueueRow>
        {...col.tableProps}
        stickyHeader={false}
        header={
          <Header
            variant="h1"
            counter={col.headerCounter}
            info={<AwsInfoLink service="sqs" view="queues" />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => q.refetch()} />
                <ButtonDropdown
                  disabled={col.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteQueuesModal([...col.selectedItems]);
                  }}
                  items={[{ id: "delete", text: col.selectedItems.length > 1 ? `Delete (${col.selectedItems.length})` : "Delete" }]}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => { setQueueName(""); setIsFifo(false); setDlqArn(""); setCreateOpen(true); }}>Create queue</Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="sqs" size="md" /><span>Queues</span></span>
          </Header>
        }
      />
      <AwsConfirmDeleteModal
        visible={deleteQueuesModal !== null}
        title={`Delete queue${(deleteQueuesModal?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="queue"
        resourceNames={(deleteQueuesModal ?? []).map((item) => item.name)}
        confirmWord={(deleteQueuesModal?.length ?? 0) === 1 ? deleteQueuesModal![0].name : "delete"}
        loading={busy}
        onDismiss={() => setDeleteQueuesModal(null)}
        onConfirm={async () => {
          const items = deleteQueuesModal ?? [];
          if (items.length === 0) return;
          await run(`Deleted ${items.length} queue(s)`, async () => {
            for (const item of items) {
              await awsJson("sqs", "AmazonSQS", "DeleteQueue", { QueueUrl: item.url }, "1.0", activeRegion);
            }
            col.setSelectedItems([]);
            setDeleteQueuesModal(null);
          });
        }}
      />

      <Modal
        visible={redriveModalOpen}
        onDismiss={() => setRedriveModalOpen(false)}
        header="Start DLQ redrive"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setRedriveModalOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!detailQ.data?.attributes?.QueueArn}
                onClick={() =>
                  void run("Started DLQ redrive task", async () => {
                    const srcArn = detailQ.data?.attributes?.QueueArn || "";
                    await awsJson(
                      "sqs",
                      "AmazonSQS",
                      "StartMessageMoveTask",
                      {
                        SourceArn: srcArn,
                        ...(redriveDestArn.trim() ? { DestinationArn: redriveDestArn.trim() } : {}),
                      },
                      "1.0",
                      activeRegion,
                    );
                    setRedriveModalOpen(false);
                    await loadMoveTasks(srcArn);
                  })
                }
              >
                Start redrive
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Source queue ARN">
            <Box variant="code">{detailQ.data?.attributes?.QueueArn || "—"}</Box>
          </FormField>
          <FormField label="Destination queue ARN (optional)" description="Leave empty to redrive to the source queue configured in RedriveAllowPolicy.">
            <Input value={redriveDestArn} onChange={({ detail }) => setRedriveDestArn(detail.value)} placeholder="arn:aws:sqs:us-east-1:111111111111:target-queue" />
          </FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
