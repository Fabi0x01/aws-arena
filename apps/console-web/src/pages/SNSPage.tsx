import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import { fetchDataOverview } from "../api";
import { awsQuery } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

export function SNSPage() {
  const { activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["data", activeRegion], queryFn: () => fetchDataOverview(activeRegion) });
  const topics = q.data?.topics ?? [];
  const col = useResourceCollection({
    items: topics.map((arn) => ({ arn })),
    filterText: (t) => t.arn,
  });

  const [selectedArn, setSelectedArn] = useState<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [topicName, setTopicName] = useState("");
  const [subProto, setSubProto] = useState("sqs");
  const [subEndpoint, setSubEndpoint] = useState("");
  const [pubSubject, setPubSubject] = useState("");
  const [pubMsg, setPubMsg] = useState("Hello SNS");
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
    setPolicyDraft("");
  }, [selectedArn]);

  useEffect(() => {
    if (!selectedArn || !topics.includes(selectedArn)) {
      clearSplitPanel();
      return;
    }
    setSplitPanel({
      header: `Topic: ${selectedArn.split(":").pop()}`,
      content: (
        <Tabs
          tabs={[
            {
              id: "pub",
              label: "Publish message",
              content: (
                <SpaceBetween size="m">
                  <FormField label="Subject (optional)"><Input value={pubSubject} onChange={({ detail }) => setPubSubject(detail.value)} /></FormField>
                  <FormField label="Message"><Textarea rows={4} value={pubMsg} onChange={({ detail }) => setPubMsg(detail.value)} /></FormField>
                  <Button variant="primary" loading={busy} onClick={() => run("Published message", () => awsQuery("sns", "Publish", { TopicArn: selectedArn, Subject: pubSubject, Message: pubMsg }, activeRegion))}>
                    Publish
                  </Button>
                </SpaceBetween>
              ),
            },
            {
              id: "sub",
              label: "Subscribe",
              content: (
                <SpaceBetween size="m">
                  <FormField label="Protocol">
                    <Select selectedOption={{ value: subProto, label: subProto }} onChange={({ detail }) => setSubProto(detail.selectedOption.value || "sqs")} options={[{ value: "sqs", label: "SQS" }, { value: "lambda", label: "Lambda" }, { value: "http", label: "HTTP" }]} />
                  </FormField>
                  <FormField label="Endpoint ARN or URL"><Input value={subEndpoint} onChange={({ detail }) => setSubEndpoint(detail.value)} /></FormField>
                  <Button variant="primary" loading={busy} onClick={() => run("Subscribed endpoint", () => awsQuery("sns", "Subscribe", { TopicArn: selectedArn, Protocol: subProto, Endpoint: subEndpoint.trim() }, activeRegion))}>
                    Create subscription
                  </Button>
                </SpaceBetween>
              ),
            },
            {
              id: "pol",
              label: "Access policy",
              content: (
                <SpaceBetween size="s">
                  <Textarea rows={8} className="aws-code-editor" value={policyDraft} onChange={({ detail }) => setPolicyDraft(detail.value)} placeholder='{"Version":"2012-10-17","Statement":[...]}' />
                  <Button variant="primary" loading={busy} onClick={() => run("Saved topic policy", async () => { JSON.parse(policyDraft); await awsQuery("sns", "SetTopicAttributes", { TopicArn: selectedArn, AttributeName: "Policy", AttributeValue: policyDraft }, activeRegion); })}>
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
  }, [selectedArn, topics, pubSubject, pubMsg, subProto, subEndpoint, policyDraft, busy, activeRegion]);

  return (
    <SpaceBetween size="l">
      <Table
        loading={q.isLoading}
        selectionType="single"
        selectedItems={topics.filter((a) => a === selectedArn).map((arn) => ({ arn }))}
        onSelectionChange={({ detail }) => setSelectedArn(detail.selectedItems[0]?.arn || null)}
        trackBy="arn"
        header={
          <Header
            variant="h1"
            counter={`(${col.filteredItems.length}/${topics.length})`}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => q.refetch()} />
                <Button disabled={!selectedArn} onClick={() => selectedArn && run("Deleted topic", () => awsQuery("sns", "DeleteTopic", { TopicArn: selectedArn }, activeRegion))}>Delete</Button>
                <Button variant="primary" onClick={() => { setTopicName(""); setCreateOpen(true); }}>Create topic</Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="sns" size="md" /><span>Topics</span></span>
          </Header>
        }
        filter={col.filterControl("Filter topics")}
        pagination={col.paginationControl()}
        preferences={col.preferencesControl()}
        items={col.pageItems}
        columnDefinitions={[
          { id: "name", header: "Name", cell: (t) => <ResourceLabel type="topic"><Link onFollow={() => setSelectedArn(t.arn)}>{t.arn.split(":").pop()}</Link></ResourceLabel> },
          { id: "arn", header: "ARN", cell: (t) => <span className="aws-mono">{t.arn}</span> },
        ]}
        empty={<Box textAlign="center">No SNS topics yet.</Box>}
      />

      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header="Create topic"
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setCreateOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => run("Created topic", async () => { await awsQuery("sns", "CreateTopic", { Name: topicName.trim() }, activeRegion); setCreateOpen(false); })}>Create topic</Button></SpaceBetween></Box>}
      >
        <FormField label="Topic name"><Input value={topicName} onChange={({ detail }) => setTopicName(detail.value)} placeholder="alerts-topic" /></FormField>
      </Modal>
    </SpaceBetween>
  );
}
