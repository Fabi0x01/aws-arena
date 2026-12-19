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
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import { fetchDataOverview } from "../api";
import { awsJson } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface SQSMsg {
  MessageId?: string;
  ReceiptHandle?: string;
  Body?: string;
}

export function SQSPage() {
  const { activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["data", activeRegion], queryFn: () => fetchDataOverview(activeRegion) });
  const queues = q.data?.queues ?? [];
  const col = useResourceCollection({
    items: queues.map((url) => ({ url })),
    filterText: (x) => x.url,
  });

  const [selectedUrl, setSelectedUrl] = useState<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [queueName, setQueueName] = useState("");
  const [msgBody, setMsgBody] = useState('{"hello":"sqs"}');
  const [messages, setMessages] = useState<SQSMsg[]>([]);
  const [policyDraft, setPolicyDraft] = useState("");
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
    setMessages([]);
    setPolicyDraft("");
  }, [selectedUrl]);

  useEffect(() => {
    if (!selectedUrl || !queues.includes(selectedUrl)) {
      clearSplitPanel();
      return;
    }
    const qName = selectedUrl.split("/").pop() || selectedUrl;
    setSplitPanel({
      header: `Queue: ${qName}`,
      content: (
        <Tabs
          tabs={[
            {
              id: "msgs",
              label: "Send and receive messages",
              content: (
                <SpaceBetween size="m">
                  <FormField label="Message body">
                    <Textarea rows={3} className="aws-code-editor" value={msgBody} onChange={({ detail }) => setMsgBody(detail.value)} />
                  </FormField>
                  <SpaceBetween direction="horizontal" size="xs">
                    <Button
                      variant="primary"
                      loading={busy}
                      onClick={() => run("Sent SQS message", () => awsJson("sqs", "AmazonSQS", "SendMessage", { QueueUrl: selectedUrl, MessageBody: msgBody }, "1.0", activeRegion))}
                    >
                      Send message
                    </Button>
                    <Button
                      loading={busy}
                      onClick={async () => {
                        setBusy(true);
                        try {
                          const res = await awsJson<{ Messages?: SQSMsg[] }>("sqs", "AmazonSQS", "ReceiveMessage", { QueueUrl: selectedUrl, MaxNumberOfMessages: 10 }, "1.0", activeRegion);
                          setMessages(res.Messages ?? []);
                          notifySuccess(`Polled ${res.Messages?.length ?? 0} message(s)`);
                        } catch (e) {
                          notifyError("ReceiveMessage failed", e instanceof Error ? e.message : String(e));
                        } finally {
                          setBusy(false);
                        }
                      }}
                    >
                      Poll for messages
                    </Button>
                  </SpaceBetween>
                  <Table
                    variant="embedded"
                    items={messages}
                    columnDefinitions={[
                      { id: "id", header: "Message ID", cell: (m) => <span className="aws-mono">{m.MessageId}</span> },
                      { id: "body", header: "Body", cell: (m) => <span className="aws-mono">{m.Body}</span> },
                      {
                        id: "del",
                        header: "Action",
                        cell: (m) => m.ReceiptHandle ? (
                          <Button
                            variant="inline-link"
                            onClick={() =>
                              run("Deleted SQS message", async () => {
                                await awsJson("sqs", "AmazonSQS", "DeleteMessage", { QueueUrl: selectedUrl, ReceiptHandle: m.ReceiptHandle }, "1.0", activeRegion);
                                setMessages((prev) => prev.filter((x) => x.MessageId !== m.MessageId));
                              })
                            }
                          >
                            Delete
                          </Button>
                        ) : null,
                      },
                    ]}
                    empty={<Box textAlign="center">No polled messages.</Box>}
                  />
                </SpaceBetween>
              ),
            },
            {
              id: "policy",
              label: "Access policy",
              content: (
                <SpaceBetween size="s">
                  <Textarea rows={8} className="aws-code-editor" value={policyDraft} onChange={({ detail }) => setPolicyDraft(detail.value)} placeholder='{"Version":"2012-10-17","Statement":[...]}' />
                  <Button
                    variant="primary"
                    loading={busy}
                    onClick={() => run("Updated queue access policy", async () => { JSON.parse(policyDraft); await awsJson("sqs", "AmazonSQS", "SetQueueAttributes", { QueueUrl: selectedUrl, Attributes: { Policy: policyDraft } }, "1.0", activeRegion); })}
                  >
                    Save access policy
                  </Button>
                </SpaceBetween>
              ),
            },
          ]}
        />
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedUrl, queues, msgBody, messages, policyDraft, busy, activeRegion]);

  return (
    <SpaceBetween size="l">
      <Table
        loading={q.isLoading}
        selectionType="single"
        selectedItems={queues.filter((u) => u === selectedUrl).map((url) => ({ url }))}
        onSelectionChange={({ detail }) => { setMessages([]); setSelectedUrl(detail.selectedItems[0]?.url || null); }}
        trackBy="url"
        header={
          <Header
            variant="h1"
            counter={`(${col.filteredItems.length}/${queues.length})`}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => q.refetch()} />
                <Button disabled={!selectedUrl} onClick={() => selectedUrl && run("Deleted queue", () => awsJson("sqs", "AmazonSQS", "DeleteQueue", { QueueUrl: selectedUrl }, "1.0", activeRegion))}>
                  Delete
                </Button>
                <Button variant="primary" onClick={() => { setQueueName(""); setCreateOpen(true); }}>Create queue</Button>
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
          { id: "name", header: "Name", cell: (qItem) => <ResourceLabel type="queue"><Link onFollow={() => setSelectedUrl(qItem.url)}>{qItem.url.split("/").pop()}</Link></ResourceLabel> },
          { id: "url", header: "URL", cell: (qItem) => <span className="aws-mono">{qItem.url}</span> },
        ]}
        empty={<Box textAlign="center">No SQS queues yet.</Box>}
      />

      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header="Create queue"
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setCreateOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => run("Created queue", async () => { await awsJson("sqs", "AmazonSQS", "CreateQueue", { QueueName: queueName.trim() }, "1.0", activeRegion); setCreateOpen(false); })}>Create queue</Button></SpaceBetween></Box>}
      >
        <FormField label="Queue name"><Input value={queueName} onChange={({ detail }) => setQueueName(detail.value)} placeholder="jobs-queue" /></FormField>
      </Modal>
    </SpaceBetween>
  );
}
