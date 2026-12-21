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
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import { fetchDataOverview, fetchSNSTopicDetail } from "../api";
import { awsQuery } from "../awsClient";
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

export function SNSPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  useLayoutContentType("table");
  const q = useQuery({ queryKey: ["data", activeRegion], queryFn: () => fetchDataOverview(activeRegion) });
  const topics = q.data?.topics ?? [];
  type TopicRow = { arn: string; name: string };
  const topicRows: TopicRow[] = useMemo(() => topics.map((arn) => ({ arn, name: arn.split(":").pop() || arn })), [topics]);
  const selectTopicRef = useRef<((items: readonly TopicRow[]) => void) | null>(null);
  const [deleteTopicsModal, setDeleteTopicsModal] = useState<TopicRow[] | null>(null);
  const columns = useMemo<AwsColumnDef<TopicRow>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, sortValue: (t) => t.name, cell: (t) => <ResourceLabel type="topic"><Link onFollow={() => selectTopicRef.current?.([t])}>{t.name}</Link></ResourceLabel> },
      { id: "arn", header: "ARN", sortValue: (t) => t.arn, cell: (t) => <AwsCopyableValue value={t.arn} copyLabel="Topic ARN" /> },
    ],
    [],
  );
  const col = useAwsCollection<TopicRow>({
    items: topicRows,
    columnDefinitions: columns,
    trackBy: (t) => t.arn,
    storageKey: "sns.topics",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter topics",
    filteringProperties: [
      { key: "name", propertyLabel: "Topic name", getValue: (t) => t.name },
      { key: "arn", propertyLabel: "ARN", getValue: (t) => t.arn },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No topics",
    emptySubtitle: "No SNS topics yet.",
    tableLabel: "SNS topics",
  });
  selectTopicRef.current = col.setSelectedItems;

  const selectedArn = col.selectedItems.length === 1 ? col.selectedItems[0].arn : null;
  const lastDeepLinkRef = useRef<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [topicName, setTopicName] = useState("");
  const [subProto, setSubProto] = useState("sqs");
  const [subEndpoint, setSubEndpoint] = useState("");
  const [filterSubArn, setFilterSubArn] = useState("");
  const [filterPolicy, setFilterPolicy] = useState('{"type":["order"]}');
  const [filterPolicyScope, setFilterPolicyScope] = useState<"MessageAttributes" | "MessageBody">("MessageAttributes");
  const [pubMsg, setPubMsg] = useState("hello from SNS");
  const [tagKey, setTagKey] = useState("");
  const [tagVal, setTagVal] = useState("");
  const [busy, setBusy] = useState(false);

  const detailQ = useQuery({
    queryKey: ["sns-detail", activeRegion, selectedArn],
    queryFn: () => fetchSNSTopicDetail(selectedArn!, activeRegion),
    enabled: Boolean(selectedArn) && topics.includes(selectedArn!),
  });

  useEffect(() => {
    col.setSelectedItems([]);
    setFilterSubArn("");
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
    const match = topicRows.find((t) => t.arn === rid || t.name === rid);
    if (match) {
      lastDeepLinkRef.current = key;
      col.setSelectedItems([match]);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [route.resourceId, activeRegion, topicRows]);

  useEffect(() => {
    setFilterSubArn("");
  }, [selectedArn]);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      qc.invalidateQueries({ queryKey: ["data"] });
      qc.invalidateQueries({ queryKey: ["sns-detail"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (!selectedArn || !topics.includes(selectedArn)) {
      clearSplitPanel();
      return;
    }
    const name = selectedArn.split(":").pop() || selectedArn;
    const detail = detailQ.data;
    const attrs = detail?.attributes ?? {};
    const subs = detail?.subscriptions ?? [];
    const tags = detail?.tags ?? [];

    setSplitPanel({
      header: `Topic: ${name}`,
      content: (
        <Tabs
          tabs={[
            {
              id: "overview",
              label: "Overview",
              content: (
                <KeyValuePairs
                  columns={2}
                  items={[
                    { label: "ARN", value: <span className="aws-mono">{selectedArn}</span> },
                    { label: "Display name", value: attrs.DisplayName || "—" },
                    { label: "Subscriptions confirmed", value: attrs.SubscriptionsConfirmed ?? String(subs.length) },
                  ]}
                />
              ),
            },
            {
              id: "subs",
              label: `Subscriptions (${subs.length})`,
              content: (
                <SpaceBetween size="m">
                  <ColumnLayout columns={3}>
                    <FormField label="Protocol">
                      <Select selectedOption={{ value: subProto, label: subProto }} onChange={({ detail: d }) => setSubProto(d.selectedOption.value || "sqs")} options={[{ value: "sqs", label: "sqs" }, { value: "email", label: "email" }, { value: "http", label: "http" }]} />
                    </FormField>
                    <FormField label="Endpoint"><Input value={subEndpoint} onChange={({ detail: d }) => setSubEndpoint(d.value)} placeholder="SQS ARN / URL" /></FormField>
                    <FormField label="Action">
                      <Button disabled={!subEndpoint.trim()} onClick={() => run("Subscribed endpoint", () => awsQuery("sns", "Subscribe", { TopicArn: selectedArn, Protocol: subProto, Endpoint: subEndpoint.trim() }, activeRegion))}>
                        Subscribe
                      </Button>
                    </FormField>
                  </ColumnLayout>
                  <Table
                    variant="embedded"
                    items={subs}
                    columnDefinitions={[
                      { id: "proto", header: "Protocol", cell: (s) => s.Protocol || "—" },
                      { id: "ep", header: "Endpoint", cell: (s) => <span className="aws-mono">{s.Endpoint || "—"}</span> },
                      {
                        id: "act",
                        header: "Actions",
                        cell: (s) => (
                          <SpaceBetween direction="horizontal" size="xs">
                            <Button
                              variant="inline-link"
                              onClick={async () => {
                                const subArn = s.SubscriptionArn || "";
                                setFilterSubArn(subArn);
                                setFilterPolicy('{"type":["order"]}');
                                setFilterPolicyScope("MessageAttributes");
                                if (!subArn || subArn === "PendingConfirmation") return;
                                try {
                                  const xml = await awsQuery("sns", "GetSubscriptionAttributes", { SubscriptionArn: subArn }, activeRegion);
                                  const match = xml.match(/<key>FilterPolicy<\/key>\s*<value>([\s\S]*?)<\/value>/);
                                  if (match?.[1]) {
                                    const unesc = match[1].replace(/&quot;/g, '"').replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
                                    setFilterPolicy(unesc);
                                  }
                                  const scopeMatch = xml.match(/<key>FilterPolicyScope<\/key>\s*<value>([\s\S]*?)<\/value>/);
                                  if (scopeMatch?.[1] === "MessageBody") {
                                    setFilterPolicyScope("MessageBody");
                                  }
                                } catch {
                                  // keep default template if attribute not set
                                }
                              }}
                            >
                              Filter
                            </Button>
                            {s.SubscriptionArn && s.SubscriptionArn !== "PendingConfirmation" && (
                              <Button variant="inline-link" onClick={() => run("Unsubscribed", async () => { await awsQuery("sns", "Unsubscribe", { SubscriptionArn: s.SubscriptionArn }, activeRegion); if (filterSubArn === s.SubscriptionArn) setFilterSubArn(""); })}>
                                Unsubscribe
                              </Button>
                            )}
                          </SpaceBetween>
                        ),
                      },
                    ]}
                    empty={<Box textAlign="center">No subscriptions yet.</Box>}
                  />
                  {filterSubArn && (
                    <SpaceBetween size="xs">
                      <FormField label="FilterPolicyScope">
                        <Select
                          selectedOption={{ value: filterPolicyScope, label: filterPolicyScope }}
                          onChange={({ detail: d }) =>
                            setFilterPolicyScope(d.selectedOption.value === "MessageBody" ? "MessageBody" : "MessageAttributes")
                          }
                          options={[
                            { value: "MessageAttributes", label: "MessageAttributes" },
                            { value: "MessageBody", label: "MessageBody" },
                          ]}
                        />
                      </FormField>
                      <FormField label={`FilterPolicy JSON for ${filterSubArn.split(":").pop()}`}>
                        <Textarea rows={3} className="aws-code-editor" value={filterPolicy} onChange={({ detail: d }) => setFilterPolicy(d.value)} />
                      </FormField>
                      <Button
                        onClick={() =>
                          run("Updated filter policy", async () => {
                            JSON.parse(filterPolicy);
                            await awsQuery("sns", "SetSubscriptionAttributes", { SubscriptionArn: filterSubArn, AttributeName: "FilterPolicyScope", AttributeValue: filterPolicyScope }, activeRegion);
                            await awsQuery("sns", "SetSubscriptionAttributes", { SubscriptionArn: filterSubArn, AttributeName: "FilterPolicy", AttributeValue: filterPolicy }, activeRegion);
                          })
                        }
                      >
                        Save FilterPolicy
                      </Button>
                    </SpaceBetween>
                  )}
                </SpaceBetween>
              ),
            },
            {
              id: "publish",
              label: "Publish",
              content: (
                <SpaceBetween size="m">
                  <FormField label="Message"><Textarea rows={4} value={pubMsg} onChange={({ detail: d }) => setPubMsg(d.value)} /></FormField>
                  <Button variant="primary" loading={busy} onClick={() => run("Published message", () => awsQuery("sns", "Publish", { TopicArn: selectedArn, Message: pubMsg }, activeRegion))}>
                    Publish message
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
                    <FormField label="Key"><Input value={tagKey} onChange={({ detail: d }) => setTagKey(d.value)} /></FormField>
                    <FormField label="Value"><Input value={tagVal} onChange={({ detail: d }) => setTagVal(d.value)} /></FormField>
                    <FormField label="Action">
                      <Button disabled={!tagKey.trim()} onClick={() => run("Tagged topic", async () => { await awsQuery("sns", "TagResource", { ResourceArn: selectedArn, "Tags.member.1.Key": tagKey.trim(), "Tags.member.1.Value": tagVal }, activeRegion); setTagKey(""); setTagVal(""); })}>
                        Add tag
                      </Button>
                    </FormField>
                  </ColumnLayout>
                  <Table
                    variant="embedded"
                    items={tags}
                    columnDefinitions={[
                      { id: "k", header: "Key", cell: (t) => <span className="aws-mono">{t.Key}</span> },
                      { id: "v", header: "Value", cell: (t) => t.Value },
                      { id: "rm", header: "Action", cell: (t) => <Button variant="inline-link" onClick={() => run("Removed tag", () => awsQuery("sns", "UntagResource", { ResourceArn: selectedArn, "TagKeys.member.1": t.Key }, activeRegion))}>Remove</Button> },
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
  }, [selectedArn, topics, detailQ.data, subProto, subEndpoint, filterSubArn, filterPolicy, filterPolicyScope, pubMsg, tagKey, tagVal, busy, activeRegion]);

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create topic"
        description="Create an Amazon SNS pub/sub topic to fan out notifications and messages."
        service="sns"
        view="topics"
        iconId="sns"
        submitLabel="Create topic"
        loading={busy}
        submitDisabled={!topicName.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() =>
          void run("Created topic", async () => {
            await awsQuery("sns", "CreateTopic", { Name: topicName.trim() }, activeRegion);
            setCreateOpen(false);
          })
        }
        summary={
          <Container header={<Header variant="h2">Topic summary</Header>}>
            <KeyValuePairs
              items={[
                { label: "Name", value: topicName.trim() || "—" },
                { label: "Type", value: "Standard" },
                { label: "Region", value: activeRegion },
              ]}
            />
          </Container>
        }
      >
        <Container header={<Header variant="h2">Details</Header>}>
          <FormField label="Topic name" description="Up to 256 alphanumeric characters, hyphens, and underscores.">
            <Input value={topicName} onChange={({ detail }) => setTopicName(detail.value)} placeholder="orders-topic" />
          </FormField>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      <Table<TopicRow>
        {...col.tableProps}
        stickyHeader={false}
        header={
          <Header
            variant="h1"
            counter={col.headerCounter}
            info={<AwsInfoLink service="sns" view="topics" />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => q.refetch()} />
                <ButtonDropdown
                  disabled={col.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteTopicsModal([...col.selectedItems]);
                  }}
                  items={[{ id: "delete", text: col.selectedItems.length > 1 ? `Delete (${col.selectedItems.length})` : "Delete" }]}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => { setTopicName(""); setCreateOpen(true); }}>Create topic</Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="sns" size="md" /><span>Topics</span></span>
          </Header>
        }
      />
      <AwsConfirmDeleteModal
        visible={deleteTopicsModal !== null}
        title={`Delete topic${(deleteTopicsModal?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="topic"
        resourceNames={(deleteTopicsModal ?? []).map((t) => t.name)}
        confirmWord={(deleteTopicsModal?.length ?? 0) === 1 ? deleteTopicsModal![0].name : "delete"}
        loading={busy}
        onDismiss={() => setDeleteTopicsModal(null)}
        onConfirm={async () => {
          const items = deleteTopicsModal ?? [];
          if (items.length === 0) return;
          await run(`Deleted ${items.length} topic(s)`, async () => {
            for (const t of items) {
              await awsQuery("sns", "DeleteTopic", { TopicArn: t.arn }, activeRegion);
            }
            col.setSelectedItems([]);
            setDeleteTopicsModal(null);
          });
        }}
      />

    </SpaceBetween>
  );
}
