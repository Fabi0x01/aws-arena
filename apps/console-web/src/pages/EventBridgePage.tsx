import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import { fetchDataOverview } from "../api";
import { awsJson } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

export function EventBridgePage() {
  const { route, activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "rules" ? "rules" : "buses";
  const q = useQuery({ queryKey: ["data", activeRegion], queryFn: () => fetchDataOverview(activeRegion) });
  const rulesQ = useQuery({
    queryKey: ["eventbridge-rules", activeRegion],
    queryFn: () => awsJson<{ Rules?: Array<{ Name?: string; State?: string; EventPattern?: string; ScheduleExpression?: string }> }>("events", "AWSEvents", "ListRules", {}, "1.1", activeRegion),
    enabled: view === "rules",
  });
  const rulesCol = useResourceCollection({
    items: rulesQ.data?.Rules ?? [],
    filterText: (r) => `${r.Name || ""} ${r.State || ""} ${r.EventPattern || ""} ${r.ScheduleExpression || ""}`,
  });
  const busesCol = useResourceCollection({
    items: q.data?.buses ?? [],
    filterText: (b) => `${b.Name || ""} ${b.Arn || ""}`,
  });

  const [evBus, setEvBus] = useState("default");
  const [evSource, setEvSource] = useState("arena.app");
  const [evType, setEvType] = useState("OrderCreated");
  const [evDetail, setEvDetail] = useState('{"orderId":"123"}');

  const [ruleOpen, setRuleOpen] = useState(false);
  const [ruleName, setRuleName] = useState("");
  const [rulePattern, setRulePattern] = useState('{"source":["arena.app"]}');
  const [busy, setBusy] = useState(false);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      qc.invalidateQueries({ queryKey: ["eventbridge-rules"] });
      qc.invalidateQueries({ queryKey: ["data"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  if (view === "rules") {
    const rules = rulesQ.data?.Rules ?? [];
    return (
      <SpaceBetween size="l">
        <Table
          loading={rulesQ.isLoading}
          header={
            <Header
              variant="h1"
              counter={`(${rulesCol.filteredItems.length}/${rules.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => rulesQ.refetch()} />
                  <Button variant="primary" onClick={() => { setRuleName(""); setRuleOpen(true); }}>Create rule</Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="eventbridge" size="md" /><span>Rules</span></span>
            </Header>
          }
          filter={rulesCol.filterControl("Filter rules")}
          pagination={rulesCol.paginationControl()}
          preferences={rulesCol.preferencesControl()}
          items={rulesCol.pageItems}
          columnDefinitions={[
            { id: "name", header: "Name", cell: (r) => <ResourceLabel type="rule" name={r.Name || "—"} /> },
            { id: "st", header: "State", cell: (r) => r.State || "ENABLED" },
            { id: "pat", header: "Pattern / Schedule", cell: (r) => <span className="aws-mono">{r.EventPattern || r.ScheduleExpression || "—"}</span> },
            {
              id: "del",
              header: "Action",
              cell: (r) => r.Name ? (
                <Button variant="inline-link" onClick={() => run(`Deleted rule ${r.Name}`, () => awsJson("events", "AWSEvents", "DeleteRule", { Name: r.Name }, "1.1", activeRegion))}>
                  Delete
                </Button>
              ) : null,
            },
          ]}
          empty={<Box textAlign="center">No EventBridge rules yet.</Box>}
        />
        <Modal
          visible={ruleOpen}
          onDismiss={() => setRuleOpen(false)}
          header="Create EventBridge rule"
          footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setRuleOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => run("Created rule", async () => { JSON.parse(rulePattern); await awsJson("events", "AWSEvents", "PutRule", { Name: ruleName.trim(), EventPattern: rulePattern, State: "ENABLED" }, "1.1", activeRegion); setRuleOpen(false); })}>Create rule</Button></SpaceBetween></Box>}
        >
          <SpaceBetween size="m">
            <FormField label="Rule name"><Input value={ruleName} onChange={({ detail }) => setRuleName(detail.value)} placeholder="order-events" /></FormField>
            <FormField label="Event pattern JSON"><Textarea rows={5} className="aws-code-editor" value={rulePattern} onChange={({ detail }) => setRulePattern(detail.value)} /></FormField>
          </SpaceBetween>
        </Modal>
      </SpaceBetween>
    );
  }

  return (
    <SpaceBetween size="l">
      <Table
        loading={q.isLoading}
        header={<Header variant="h1" counter={`(${busesCol.filteredItems.length}/${(q.data?.buses ?? []).length})`}><span className="aws-page-title-wrap"><ServiceIcon id="eventbridge" size="md" /><span>Event buses</span></span></Header>}
        filter={busesCol.filterControl("Filter event buses")}
        pagination={busesCol.paginationControl()}
        preferences={busesCol.preferencesControl()}
        items={busesCol.pageItems}
        columnDefinitions={[
          { id: "name", header: "Name", cell: (b) => <ResourceLabel type="event-bus" name={b.Name || "default"} /> },
          { id: "arn", header: "ARN", cell: (b) => <span className="aws-mono">{b.Arn || "—"}</span> },
        ]}
        empty={<Box textAlign="center">No event buses loaded.</Box>}
      />
      <Container header={<Header variant="h2">Send events (PutEvents)</Header>}>
        <SpaceBetween size="m">
          <FormField label="Event bus name"><Input value={evBus} onChange={({ detail }) => setEvBus(detail.value)} /></FormField>
          <FormField label="Source"><Input value={evSource} onChange={({ detail }) => setEvSource(detail.value)} /></FormField>
          <FormField label="Detail type"><Input value={evType} onChange={({ detail }) => setEvType(detail.value)} /></FormField>
          <FormField label="Detail JSON"><Textarea rows={4} className="aws-code-editor" value={evDetail} onChange={({ detail }) => setEvDetail(detail.value)} /></FormField>
          <Button
            variant="primary"
            loading={busy}
            onClick={() =>
              run("Published event to EventBridge", async () => {
                JSON.parse(evDetail);
                await awsJson("events", "AWSEvents", "PutEvents", {
                  Entries: [{ EventBusName: evBus, Source: evSource, DetailType: evType, Detail: evDetail }],
                }, "1.1", activeRegion);
              })
            }
          >
            Send event
          </Button>
        </SpaceBetween>
      </Container>
    </SpaceBetween>
  );
}
