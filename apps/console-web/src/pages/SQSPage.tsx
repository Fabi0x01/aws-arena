import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Checkbox from "@cloudscape-design/components/checkbox";
import ColumnLayout from "@cloudscape-design/components/column-layout";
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
import { fetchDataOverview, fetchSQSQueueDetail } from "../api";
import { awsJson, prettyJson } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface SQSMsg {
  MessageId?: string;
  Body?: string;
  ReceiptHandle?: string;
}

export function SQSPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["data", activeRegion], queryFn: () => fetchDataOverview(activeRegion) });
  const queues = q.data?.queues ?? [];
  const col = useResourceCollection({
    items: queues.map((url) => ({ url, name: url.split("/").pop() || url })),
    filterText: (item) => `${item.name} ${item.url}`,
    resetKey: activeRegion,
  });

  const [selectedUrl, setSelectedUrl] = useState<string | null>(null);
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
  const [busy, setBusy] = useState(false);

  const detailQ = useQuery({
    queryKey: ["sqs-detail", activeRegion, selectedUrl],
    queryFn: () => fetchSQSQueueDetail(selectedUrl!, activeRegion),
    enabled: Boolean(selectedUrl) && queues.includes(selectedUrl!),
  });

  useEffect(() => {
    setSelectedUrl(null);
    setMessages([]);
    clearSplitPanel();
  }, [activeRegion, clearSplitPanel]);

  useEffect(() => {
    const rid = route.resourceId;
    if (!rid) {
      lastDeepLinkRef.current = null;
      return;
    }
    const key = `${activeRegion}:${rid}`;
    if (lastDeepLinkRef.current === key) return;
    const match = queues.find((u) => u === rid || (u.split("/").pop() || u) === rid);
    if (match) {
      lastDeepLinkRef.current = key;
      setSelectedUrl(match);
    }
  }, [route.resourceId, activeRegion, queues]);

  const [hydratedUrl, setHydratedUrl] = useState<string | null>(null);
  useEffect(() => {
    setMessages([]);
    setPolicyDraft("");
    setHydratedUrl(null);
  }, [selectedUrl]);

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
  }, [selectedUrl, queues, detailQ.data, msgBody, messages, visTimeout, policyDraft, tagKey, tagVal, busy, activeRegion]);

  return (
    <SpaceBetween size="l">
      <Table
        loading={q.isLoading}
        selectionType="single"
        selectedItems={queues.filter((u) => u === selectedUrl).map((url) => ({ url, name: url.split("/").pop() || url }))}
        onSelectionChange={({ detail }) => setSelectedUrl(detail.selectedItems[0]?.url || null)}
        trackBy="url"
        header={
          <Header
            variant="h1"
            counter={`(${col.filteredItems.length}/${queues.length})`}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => q.refetch()} />
                <Button disabled={!selectedUrl} onClick={() => selectedUrl && run("Deleted queue", async () => { await awsJson("sqs", "AmazonSQS", "DeleteQueue", { QueueUrl: selectedUrl }, "1.0", activeRegion); setSelectedUrl(null); })}>Delete</Button>
                <Button variant="primary" onClick={() => { setQueueName(""); setIsFifo(false); setDlqArn(""); setCreateOpen(true); }}>Create queue</Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="sqs" size="md" /><span>Queues</span></span>
          </Header>
        }
        filter={col.filterControl("Filter queues")}
        pagination={col.paginationControl()}
        preferences={col.preferencesControl()}
        items={col.pageItems}
        columnDefinitions={[
          { id: "name", header: "Name", cell: (item) => <ResourceLabel type="queue"><Link onFollow={() => setSelectedUrl(item.url)}>{item.name}</Link></ResourceLabel> },
          { id: "url", header: "Queue URL", cell: (item) => <span className="aws-mono">{item.url}</span> },
        ]}
        empty={<Box textAlign="center">No SQS queues yet.</Box>}
      />

      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header="Create SQS queue"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setCreateOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={() =>
                  run("Created queue", async () => {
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
              >
                Create queue
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Queue name"><Input value={queueName} onChange={({ detail }) => setQueueName(detail.value)} placeholder="jobs-queue" /></FormField>
          <Checkbox checked={isFifo} onChange={({ detail }) => setIsFifo(detail.checked)}>FIFO queue (.fifo with content-based deduplication)</Checkbox>
          <ColumnLayout columns={2}>
            <FormField label="DLQ ARN (optional)"><Input value={dlqArn} onChange={({ detail }) => setDlqArn(detail.value)} placeholder="arn:aws:sqs:..." /></FormField>
            <FormField label="Max receives"><Input value={maxReceive} onChange={({ detail }) => setMaxReceive(detail.value)} /></FormField>
          </ColumnLayout>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
