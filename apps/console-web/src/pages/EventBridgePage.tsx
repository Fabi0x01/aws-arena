import { useEffect, useMemo, useRef, useState } from "react";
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
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import { fetchDataOverview, fetchEventRuleTargets, fetchSchedulerOverview } from "../api";
import { awsJson, awsRest } from "../awsClient";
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
import { EventBridgePipesPanel } from "../components/EventBridgePipesPanel";

export function EventBridgePage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "rules" ? "rules" : route.view === "schedules" ? "schedules" : route.view === "pipes" ? "pipes" : "buses";
  useLayoutContentType("table");
  const q = useQuery({ queryKey: ["data", activeRegion], queryFn: () => fetchDataOverview(activeRegion) });
  const [activeBus, setActiveBus] = useState("default");
  const rulesQ = useQuery({
    queryKey: ["eventbridge-rules", activeRegion, activeBus],
    queryFn: () => awsJson<{ Rules?: Array<{ Name?: string; State?: string; EventPattern?: string; ScheduleExpression?: string }> }>("events", "AWSEvents", "ListRules", { EventBusName: activeBus }, "1.1", activeRegion),
    enabled: view === "rules",
  });
  const rules = rulesQ.data?.Rules ?? [];
  const selectRuleRef = useRef<((name: string | null) => void) | null>(null);
  type RuleRow = { Name?: string; State?: string; EventPattern?: string; ScheduleExpression?: string };
  type BusRow = { Name?: string; Arn?: string };
  const ruleColumns = useMemo<AwsColumnDef<RuleRow>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, sortValue: (r) => r.Name || "", cell: (r) => <ResourceLabel type="rule"><Link onFollow={() => selectRuleRef.current?.(r.Name || null)}>{r.Name || "—"}</Link></ResourceLabel> },
      { id: "st", header: "State", sortValue: (r) => r.State || "ENABLED", cell: (r) => r.State || "ENABLED" },
      { id: "pat", header: "Pattern / Schedule", cell: (r) => <span className="aws-mono">{r.EventPattern || r.ScheduleExpression || "—"}</span> },
      {
        id: "del",
        header: "Actions",
        cell: (r) => r.Name ? (
          <SpaceBetween direction="horizontal" size="xs">
            <Button variant="inline-link" onClick={() => run(r.State === "DISABLED" ? "Enabled rule" : "Disabled rule", () => awsJson("events", "AWSEvents", r.State === "DISABLED" ? "EnableRule" : "DisableRule", { Name: r.Name, EventBusName: activeBus }, "1.1", activeRegion))}>
              {r.State === "DISABLED" ? "Enable" : "Disable"}
            </Button>
            <Button variant="inline-link" onClick={() => setConfirmDel({ title: "Delete rule", resourceType: "rule", name: r.Name!, run: () => run(`Deleted rule ${r.Name}`, async () => { await awsJson("events", "AWSEvents", "DeleteRule", { Name: r.Name, EventBusName: activeBus }, "1.1", activeRegion); if (selectedRule === r.Name) setSelectedRule(null); }) })}>
              Delete
            </Button>
          </SpaceBetween>
        ) : null,
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [activeBus, activeRegion],
  );
  const busColumns = useMemo<AwsColumnDef<BusRow>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, sortValue: (b) => b.Name || "default", cell: (b) => <ResourceLabel type="event-bus" name={b.Name || "default"} /> },
      { id: "arn", header: "ARN", sortValue: (b) => b.Arn || "", cell: (b) => <AwsCopyableValue value={b.Arn} copyLabel="Event bus ARN" /> },
      { id: "act", header: "Action", cell: (b) => b.Name && b.Name !== "default" ? <Button variant="inline-link" onClick={() => setConfirmDel({ title: "Delete event bus", resourceType: "event bus", name: b.Name!, run: () => run(`Deleted bus ${b.Name}`, () => awsJson("events", "AWSEvents", "DeleteEventBus", { Name: b.Name }, "1.1", activeRegion)) })}>Delete</Button> : "—" },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [activeRegion],
  );
  const rulesCol = useAwsCollection<RuleRow>({
    items: rules,
    columnDefinitions: ruleColumns,
    trackBy: (r) => r.Name || "",
    storageKey: "eventbridge.rules",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter rules",
    filteringProperties: [
      { key: "name", propertyLabel: "Rule name", getValue: (r) => r.Name },
      { key: "state", propertyLabel: "State", getValue: (r) => r.State || "ENABLED" },
    ],
    resetKey: `${activeRegion}:${activeBus}`,
    stickyHeader: false,
    loading: rulesQ.isLoading,
    emptyTitle: "No rules",
    emptySubtitle: `No EventBridge rules on bus ${activeBus}.`,
    tableLabel: "EventBridge rules",
  });
  const busesCol = useAwsCollection<BusRow>({
    items: q.data?.buses ?? [],
    columnDefinitions: busColumns,
    trackBy: (b) => b.Name || "default",
    storageKey: "eventbridge.buses",
    filterMode: "property",
    filteringPlaceholder: "Filter event buses",
    filteringProperties: [{ key: "name", propertyLabel: "Bus name", getValue: (b) => b.Name }],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No event buses",
    emptySubtitle: "No event buses loaded.",
    tableLabel: "Event buses",
  });

  const [selectedRule, setSelectedRule] = useState<string | null>(null);
  selectRuleRef.current = setSelectedRule;
  const targetsQ = useQuery({
    queryKey: ["eventbridge-targets", activeRegion, activeBus, selectedRule],
    queryFn: () => fetchEventRuleTargets(selectedRule!, activeBus, activeRegion),
    enabled: view === "rules" && Boolean(selectedRule) && rules.some((r) => r.Name === selectedRule),
  });
  const schedQ = useQuery({
    queryKey: ["scheduler-overview", activeRegion],
    queryFn: () => fetchSchedulerOverview(activeRegion),
    enabled: view === "schedules",
  });
  const archivesQ = useQuery({
    queryKey: ["eventbridge-archives", activeRegion],
    queryFn: () =>
      awsJson<{ Archives?: Array<{ ArchiveName?: string; ArchiveArn?: string; EventSourceArn?: string; State?: string }> }>(
        "events",
        "AWSEvents",
        "ListArchives",
        {},
        "1.1",
        activeRegion,
      ),
    enabled: view === "buses",
  });
  const replaysQ = useQuery({
    queryKey: ["eventbridge-replays", activeRegion],
    queryFn: () =>
      awsJson<{ Replays?: Array<{ ReplayName?: string; ReplayArn?: string; EventSourceArn?: string; State?: string; ReplayedCount?: number }> }>(
        "events",
        "AWSEvents",
        "ListReplays",
        {},
        "1.1",
        activeRegion,
      ),
    enabled: view === "buses",
  });
  const connsQ = useQuery({
    queryKey: ["eventbridge-connections", activeRegion],
    queryFn: () =>
      awsJson<{ Connections?: Array<{ Name?: string; ConnectionArn?: string; AuthorizationType?: string; ConnectionState?: string }> }>(
        "events",
        "AWSEvents",
        "ListConnections",
        {},
        "1.1",
        activeRegion,
      ),
    enabled: view === "buses",
  });
  const apiDestsQ = useQuery({
    queryKey: ["eventbridge-apidests", activeRegion],
    queryFn: () =>
      awsJson<{ ApiDestinations?: Array<{ Name?: string; ApiDestinationArn?: string; ConnectionArn?: string; InvocationEndpoint?: string; HttpMethod?: string; ApiDestinationState?: string }> }>(
        "events",
        "AWSEvents",
        "ListApiDestinations",
        {},
        "1.1",
        activeRegion,
      ),
    enabled: view === "buses",
  });

  // Forms
  const [busOpen, setBusOpen] = useState(false);
  const [newBusName, setNewBusName] = useState("");
  const [evBus, setEvBus] = useState("default");
  const [evSource, setEvSource] = useState("arena.app");
  const [evType, setEvType] = useState("OrderCreated");
  const [evDetail, setEvDetail] = useState('{"orderId":"123"}');

  const [ruleOpen, setRuleOpen] = useState(false);
  const [ruleName, setRuleName] = useState("");
  const [rulePattern, setRulePattern] = useState('{"source":["arena.app"]}');
  const [targetId, setTargetId] = useState("t1");
  const [targetArn, setTargetArn] = useState("");

  // TestEventPattern + Archives & Replays (T58)
  const [testPattern, setTestPattern] = useState('{"source":["arena.app"],"detail-type":["OrderCreated"]}');
  const [testEvent, setTestEvent] = useState('{"source":"arena.app","detail-type":"OrderCreated","detail":{"id":"123"}}');
  const [testResult, setTestResult] = useState<boolean | null>(null);
  const [archiveName, setArchiveName] = useState("");
  const [archiveSourceArn, setArchiveSourceArn] = useState("");
  const [replayName, setReplayName] = useState("");
  const [replaySourceArn, setReplaySourceArn] = useState("");
  const [connName, setConnName] = useState("");
  const [connKeyName, setConnKeyName] = useState("X-Api-Key");
  const [connKeyVal, setConnKeyVal] = useState("");
  const [destName, setDestName] = useState("");
  const [destConnArn, setDestConnArn] = useState("");
  const [destURL, setDestURL] = useState("");

  const [grpName, setGrpName] = useState("");
  const [schedOpen, setSchedOpen] = useState(false);
  const [schedName, setSchedName] = useState("");
  const [schedGroup, setSchedGroup] = useState("default");
  const [schedExpr, setSchedExpr] = useState("rate(5 minutes)");
  const [schedTargetArn, setSchedTargetArn] = useState("");
  const [schedRoleArn, setSchedRoleArn] = useState("");
  const [busy, setBusy] = useState(false);
  const [confirmDel, setConfirmDel] = useState<{
    title: string;
    resourceType: string;
    name: string;
    run: () => Promise<unknown>;
  } | null>(null);
  const confirmDeleteModal = (
    <AwsConfirmDeleteModal
      visible={confirmDel !== null}
      title={confirmDel?.title ?? "Delete resource"}
      resourceType={confirmDel?.resourceType ?? "resource"}
      resourceNames={confirmDel ? [confirmDel.name] : []}
      loading={busy}
      onDismiss={() => setConfirmDel(null)}
      onConfirm={() => {
        if (!confirmDel) return;
        const fn = confirmDel.run;
        setConfirmDel(null);
        void fn();
      }}
    />
  );

  useEffect(() => {
    setActiveBus("default");
  }, [activeRegion]);

  useEffect(() => {
    setSelectedRule(null);
    clearSplitPanel();
  }, [view, activeRegion, activeBus, clearSplitPanel]);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      qc.invalidateQueries({ queryKey: ["eventbridge-rules"] });
      qc.invalidateQueries({ queryKey: ["eventbridge-targets"] });
      qc.invalidateQueries({ queryKey: ["eventbridge-archives"] });
      qc.invalidateQueries({ queryKey: ["eventbridge-replays"] });
      qc.invalidateQueries({ queryKey: ["scheduler-overview"] });
      qc.invalidateQueries({ queryKey: ["data"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (view !== "rules" || !selectedRule || !rules.some((r) => r.Name === selectedRule)) {
      clearSplitPanel();
      return;
    }
    const targets = targetsQ.data?.targets ?? [];
    setSplitPanel({
      header: `Rule: ${selectedRule} (${activeBus})`,
      content: (
        <SpaceBetween size="m">
          <ColumnLayout columns={3}>
            <FormField label="Target ID"><Input value={targetId} onChange={({ detail }) => setTargetId(detail.value)} /></FormField>
            <FormField label="Target ARN"><Input value={targetArn} onChange={({ detail }) => setTargetArn(detail.value)} placeholder="arn:aws:sqs:..." /></FormField>
            <FormField label="Action">
              <Button variant="primary" disabled={!targetId.trim() || !targetArn.trim()} onClick={() => run("Added target", () => awsJson("events", "AWSEvents", "PutTargets", { Rule: selectedRule, EventBusName: activeBus, Targets: [{ Id: targetId.trim(), Arn: targetArn.trim() }] }, "1.1", activeRegion))}>
                Add target
              </Button>
            </FormField>
          </ColumnLayout>
          <Table
            variant="embedded"
            items={targets}
            columnDefinitions={[
              { id: "id", header: "ID", cell: (t) => <span className="aws-mono">{t.Id}</span> },
              { id: "arn", header: "Target ARN", cell: (t) => <span className="aws-mono">{t.Arn}</span> },
              { id: "act", header: "Action", cell: (t) => t.Id && <Button variant="inline-link" onClick={() => run("Removed target", () => awsJson("events", "AWSEvents", "RemoveTargets", { Rule: selectedRule, EventBusName: activeBus, Ids: [t.Id] }, "1.1", activeRegion))}>Remove</Button> },
            ]}
            empty={<Box textAlign="center">No targets attached.</Box>}
          />
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, selectedRule, rules, activeBus, targetsQ.data, targetId, targetArn, activeRegion]);

  if (view === "schedules") {
    const groups = schedQ.data?.groups ?? [];
    const schedules = schedQ.data?.schedules ?? [];
    if (schedOpen) {
      return (
        <AwsCreatePage
          title="Create schedule"
          description="Schedule recurring or one-time invocations with EventBridge Scheduler."
          service="eventbridge"
          view="schedules"
          iconId="eventbridge"
          submitLabel="Create"
          loading={busy}
          submitDisabled={!schedName.trim() || !schedTargetArn.trim() || !schedRoleArn.trim()}
          onCancel={() => setSchedOpen(false)}
          onSubmit={() =>
            void run("Created schedule", async () => {
              const payload: Record<string, unknown> = { ScheduleExpression: schedExpr.trim(), FlexibleTimeWindow: { Mode: "OFF" }, Target: { Arn: schedTargetArn.trim(), RoleArn: schedRoleArn.trim() } };
              if (schedGroup && schedGroup !== "default") payload.GroupName = schedGroup;
              await awsRest("scheduler", "CreateSchedule", "POST", `/schedules/${encodeURIComponent(schedName.trim())}`, { region: activeRegion, body: payload });
              setSchedOpen(false);
            })
          }
        >
          <Container header={<Header variant="h2">Schedule detail</Header>}>
            <SpaceBetween size="m">
              <ColumnLayout columns={2}>
                <FormField label="Schedule name">
                  <Input value={schedName} onChange={({ detail }) => setSchedName(detail.value)} placeholder="nightly-job" />
                </FormField>
                <FormField label="Schedule group">
                  <Select
                    selectedOption={{ value: schedGroup, label: schedGroup }}
                    onChange={({ detail }) => setSchedGroup(detail.selectedOption.value || "default")}
                    options={(groups.length > 0 ? groups : [{ Name: "default" }]).map((g) => ({ value: g.Name || "default", label: g.Name || "default" }))}
                  />
                </FormField>
              </ColumnLayout>
              <FormField label="Schedule expression">
                <Input value={schedExpr} onChange={({ detail }) => setSchedExpr(detail.value)} placeholder="rate(5 minutes)" />
              </FormField>
            </SpaceBetween>
          </Container>
          <Container header={<Header variant="h2">Target &amp; permissions</Header>}>
            <SpaceBetween size="m">
              <FormField label="Target ARN">
                <Input value={schedTargetArn} onChange={({ detail }) => setSchedTargetArn(detail.value)} placeholder="arn:aws:sqs:..." />
              </FormField>
              <FormField label="Execution Role ARN">
                <Input value={schedRoleArn} onChange={({ detail }) => setSchedRoleArn(detail.value)} placeholder="arn:aws:iam::..." />
              </FormField>
            </SpaceBetween>
          </Container>
        </AwsCreatePage>
      );
    }
    return (
      <SpaceBetween size="l">
        <Header variant="h1" info={<AwsInfoLink service="eventbridge" view="schedules" />} actions={<Button variant="primary" onClick={() => { setSchedName(""); setSchedGroup("default"); setSchedOpen(true); }}>Create schedule</Button>}>
          EventBridge Scheduler
        </Header>
        <Container
          header={
            <Header variant="h2" counter={`(${groups.length})`} actions={<SpaceBetween direction="horizontal" size="xs"><Input value={grpName} onChange={({ detail }) => setGrpName(detail.value)} placeholder="ops-group" /><Button disabled={!grpName.trim()} onClick={() => run("Created schedule group", async () => { await awsRest("scheduler", "CreateScheduleGroup", "POST", `/schedule-groups/${encodeURIComponent(grpName.trim())}`, { region: activeRegion, body: {} }); setGrpName(""); })}>Create group</Button></SpaceBetween>}>
              Schedule groups
            </Header>
          }
        >
          <Table
            loading={schedQ.isLoading}
            items={groups}
            columnDefinitions={[
              { id: "name", header: "Name", cell: (g) => g.Name || "—" },
              { id: "st", header: "State", cell: (g) => <StatusIndicator type="success">{g.State || "ACTIVE"}</StatusIndicator> },
              { id: "arn", header: "ARN", cell: (g) => <span className="aws-mono">{g.Arn || "—"}</span> },
              { id: "act", header: "Action", cell: (g) => g.Name && g.Name !== "default" ? <Button variant="inline-link" onClick={() => setConfirmDel({ title: "Delete schedule group", resourceType: "schedule group", name: g.Name!, run: () => run("Deleted group", () => awsRest("scheduler", "DeleteScheduleGroup", "DELETE", `/schedule-groups/${encodeURIComponent(g.Name!)}`, { region: activeRegion })) })}>Delete</Button> : "—" },
            ]}
            empty={<Box textAlign="center">No schedule groups.</Box>}
          />
        </Container>
        <Container header={<Header variant="h2" counter={`(${schedules.length})`}>Schedules</Header>}>
          <Table
            items={schedules}
            columnDefinitions={[
              { id: "name", header: "Name", cell: (s) => s.Name || "—" },
              { id: "grp", header: "Group", cell: (s) => s.GroupName || "default" },
              { id: "expr", header: "Expression", cell: (s) => <span className="aws-mono">{s.ScheduleExpression || "—"}</span> },
              { id: "st", header: "State", cell: (s) => s.State || "ENABLED" },
              { id: "act", header: "Action", cell: (s) => s.Name && <Button variant="inline-link" onClick={() => setConfirmDel({ title: "Delete schedule", resourceType: "schedule", name: s.Name!, run: () => run("Deleted schedule", () => { const qs = s.GroupName && s.GroupName !== "default" ? `?groupName=${encodeURIComponent(s.GroupName)}` : ""; return awsRest("scheduler", "DeleteSchedule", "DELETE", `/schedules/${encodeURIComponent(s.Name!)}${qs}`, { region: activeRegion }); }) })}>Delete</Button> },
            ]}
            empty={<Box textAlign="center">No schedules yet.</Box>}
          />
        </Container>
        {confirmDeleteModal}
      </SpaceBetween>
    );
  }

  if (view === "rules") {
    const buses = q.data?.buses ?? [{ Name: "default" }];
    if (ruleOpen) {
      return (
        <AwsCreatePage
          title="Create rule"
          description={`Route matching events on bus "${activeBus}" to targets.`}
          service="eventbridge"
          view="rules"
          iconId="eventbridge"
          submitLabel="Create rule"
          loading={busy}
          submitDisabled={!ruleName.trim()}
          onCancel={() => setRuleOpen(false)}
          onSubmit={() =>
            void run("Created rule", async () => {
              JSON.parse(rulePattern);
              await awsJson("events", "AWSEvents", "PutRule", { Name: ruleName.trim(), EventBusName: activeBus, EventPattern: rulePattern, State: "ENABLED" }, "1.1", activeRegion);
              setRuleOpen(false);
            })
          }
        >
          <Container header={<Header variant="h2">Define rule detail</Header>}>
            <SpaceBetween size="m">
              <FormField label="Rule name">
                <Input value={ruleName} onChange={({ detail }) => setRuleName(detail.value)} placeholder="order-events" />
              </FormField>
              <FormField label="Event bus">
                <Box>{activeBus}</Box>
              </FormField>
            </SpaceBetween>
          </Container>
          <Container header={<Header variant="h2">Build event pattern</Header>}>
            <FormField label="Event pattern JSON">
              <Textarea rows={8} className="aws-code-editor" value={rulePattern} onChange={({ detail }) => setRulePattern(detail.value)} />
            </FormField>
          </Container>
        </AwsCreatePage>
      );
    }
    return (
      <SpaceBetween size="l">
        <Table
          {...rulesCol.tableProps}
          stickyHeader={false}
          selectedItems={rules.filter((r) => r.Name === selectedRule)}
          onSelectionChange={({ detail }) => setSelectedRule(detail.selectedItems[0]?.Name || null)}
          header={
            <Header
              variant="h1"
              counter={rulesCol.headerCounter}
              info={<AwsInfoLink service="eventbridge" view="rules" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Select selectedOption={{ value: activeBus, label: `Bus: ${activeBus}` }} onChange={({ detail }) => setActiveBus(detail.selectedOption.value || "default")} options={buses.map((b) => ({ value: b.Name || "default", label: b.Name || "default" }))} />
                  <Button iconName="refresh" onClick={() => rulesQ.refetch()} />
                  <Button variant="primary" onClick={() => { setRuleName(""); setRuleOpen(true); }}>Create rule</Button>
                </SpaceBetween>
              }
            >
              Rules
            </Header>
          }
        />
        <Container header={<Header variant="h2">Test event pattern (TestEventPattern)</Header>}>
          <SpaceBetween size="m">
            <ColumnLayout columns={2}>
              <FormField label="Event pattern JSON">
                <Textarea rows={4} className="aws-code-editor" value={testPattern} onChange={({ detail }) => setTestPattern(detail.value)} />
              </FormField>
              <FormField label="Sample event JSON">
                <Textarea rows={4} className="aws-code-editor" value={testEvent} onChange={({ detail }) => setTestEvent(detail.value)} />
              </FormField>
            </ColumnLayout>
            <SpaceBetween direction="horizontal" size="m">
              <Button
                variant="primary"
                loading={busy}
                onClick={() =>
                  run("Tested event pattern", async () => {
                    JSON.parse(testPattern);
                    JSON.parse(testEvent);
                    const res = await awsJson<{ Result?: boolean }>(
                      "events",
                      "AWSEvents",
                      "TestEventPattern",
                      { EventPattern: testPattern, Event: testEvent },
                      "1.1",
                      activeRegion,
                    );
                    setTestResult(Boolean(res.Result));
                  })
                }
              >
                Test pattern
              </Button>
              {testResult !== null && (
                <StatusIndicator type={testResult ? "success" : "stopped"}>
                  {testResult ? "Sample event matched pattern" : "Sample event did not match pattern"}
                </StatusIndicator>
              )}
            </SpaceBetween>
          </SpaceBetween>
        </Container>
        {confirmDeleteModal}
      </SpaceBetween>
    );
  }

  if (view === "pipes") {
    return <EventBridgePipesPanel />;
  }

  if (busOpen) {
    return (
      <AwsCreatePage
        title="Create event bus"
        description="Create a custom event bus to receive application events."
        service="eventbridge"
        view="buses"
        iconId="eventbridge"
        submitLabel="Create"
        loading={busy}
        submitDisabled={!newBusName.trim()}
        onCancel={() => setBusOpen(false)}
        onSubmit={() =>
          void run("Created event bus", async () => {
            await awsJson("events", "AWSEvents", "CreateEventBus", { Name: newBusName.trim() }, "1.1", activeRegion);
            setBusOpen(false);
          })
        }
      >
        <Container header={<Header variant="h2">Event bus details</Header>}>
          <FormField label="Bus name">
            <Input value={newBusName} onChange={({ detail }) => setNewBusName(detail.value)} placeholder="orders-bus" />
          </FormField>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      <Table
        {...busesCol.tableProps}
        stickyHeader={false}
        header={
          <Header
            variant="h1"
            counter={busesCol.headerCounter}
            info={<AwsInfoLink service="eventbridge" view="buses" />}
            actions={<Button variant="primary" onClick={() => { setNewBusName(""); setBusOpen(true); }}>Create event bus</Button>}
          >
            Event buses
          </Header>
        }
      />
      <Container header={<Header variant="h2">Send events (PutEvents)</Header>}>
        <SpaceBetween size="m">
          <FormField label="Event bus name"><Input value={evBus} onChange={({ detail }) => setEvBus(detail.value)} /></FormField>
          <FormField label="Source"><Input value={evSource} onChange={({ detail }) => setEvSource(detail.value)} /></FormField>
          <FormField label="Detail type"><Input value={evType} onChange={({ detail }) => setEvType(detail.value)} /></FormField>
          <FormField label="Detail JSON"><Textarea rows={4} className="aws-code-editor" value={evDetail} onChange={({ detail }) => setEvDetail(detail.value)} /></FormField>
          <Button variant="primary" loading={busy} onClick={() => run("Published event to EventBridge", async () => { JSON.parse(evDetail); await awsJson("events", "AWSEvents", "PutEvents", { Entries: [{ EventBusName: evBus, Source: evSource, DetailType: evType, Detail: evDetail }] }, "1.1", activeRegion); })}>
            Send event
          </Button>
        </SpaceBetween>
      </Container>
      <Container header={<Header variant="h2" counter={`(${archivesQ.data?.Archives?.length ?? 0})`}>Archives & Replay</Header>}>
        <SpaceBetween size="m">
          <ColumnLayout columns={3}>
            <FormField label="Archive name">
              <Input value={archiveName} onChange={({ detail }) => setArchiveName(detail.value)} placeholder="orders-archive" />
            </FormField>
            <FormField label="Event bus ARN">
              <Input value={archiveSourceArn} onChange={({ detail }) => setArchiveSourceArn(detail.value)} placeholder={(q.data?.buses?.[0]?.Arn) || "arn:aws:events:..."} />
            </FormField>
            <Box padding={{ top: "l" }}>
              <Button
                disabled={!archiveName.trim() || busy}
                onClick={() =>
                  run(`Created archive ${archiveName.trim()}`, async () => {
                    const srcArn = archiveSourceArn.trim() || q.data?.buses?.[0]?.Arn || `arn:aws:events:${activeRegion}:000000000000:event-bus/default`;
                    await awsJson("events", "AWSEvents", "CreateArchive", { ArchiveName: archiveName.trim(), EventSourceArn: srcArn }, "1.1", activeRegion);
                    setArchiveName("");
                  })
                }
              >
                Create archive
              </Button>
            </Box>
          </ColumnLayout>
          <Table
            variant="embedded"
            items={archivesQ.data?.Archives ?? []}
            columnDefinitions={[
              { id: "name", header: "Archive name", cell: (a) => a.ArchiveName || "—" },
              { id: "state", header: "State", cell: (a) => <StatusIndicator type="success">{a.State || "ENABLED"}</StatusIndicator> },
              { id: "src", header: "Event source ARN", cell: (a) => <span className="aws-mono">{a.EventSourceArn || "—"}</span> },
              {
                id: "act",
                header: "Actions",
                cell: (a) => (
                  <SpaceBetween direction="horizontal" size="xs">
                    <Button
                      variant="inline-link"
                      disabled={busy || !a.ArchiveArn}
                      onClick={() => {
                        setReplaySourceArn(a.ArchiveArn || "");
                        setReplayName(`replay-${a.ArchiveName}-${Date.now().toString().slice(-4)}`);
                      }}
                    >
                      Prepare replay
                    </Button>
                    <Button
                      variant="inline-link"
                      disabled={busy || !a.ArchiveName}
                      onClick={() =>
                        run(`Deleted archive ${a.ArchiveName}`, () =>
                          awsJson("events", "AWSEvents", "DeleteArchive", { ArchiveName: a.ArchiveName }, "1.1", activeRegion),
                        )
                      }
                    >
                      Delete
                    </Button>
                  </SpaceBetween>
                ),
              },
            ]}
            empty={<Box textAlign="center">No archives yet.</Box>}
          />
          <ColumnLayout columns={3}>
            <FormField label="Replay name">
              <Input value={replayName} onChange={({ detail }) => setReplayName(detail.value)} placeholder="orders-replay" />
            </FormField>
            <FormField label="Archive ARN">
              <Input value={replaySourceArn} onChange={({ detail }) => setReplaySourceArn(detail.value)} placeholder="arn:aws:events:...:archive/..." />
            </FormField>
            <Box padding={{ top: "l" }}>
              <Button
                disabled={!replayName.trim() || !replaySourceArn.trim() || busy}
                onClick={() =>
                  run(`Started replay ${replayName.trim()}`, async () => {
                    await awsJson(
                      "events",
                      "AWSEvents",
                      "StartReplay",
                      { ReplayName: replayName.trim(), EventSourceArn: replaySourceArn.trim() },
                      "1.1",
                      activeRegion,
                    );
                    setReplayName("");
                  })
                }
              >
                Start replay
              </Button>
            </Box>
          </ColumnLayout>
          {(replaysQ.data?.Replays?.length ?? 0) > 0 && (
            <Table
              variant="embedded"
              items={replaysQ.data?.Replays ?? []}
              columnDefinitions={[
                { id: "name", header: "Replay name", cell: (rep) => rep.ReplayName || "—" },
                { id: "state", header: "State", cell: (rep) => <StatusIndicator type="success">{rep.State || "COMPLETED"}</StatusIndicator> },
                { id: "cnt", header: "Events replayed", cell: (rep) => String(rep.ReplayedCount ?? 0) },
                { id: "src", header: "Archive ARN", cell: (rep) => <span className="aws-mono">{rep.EventSourceArn || "—"}</span> },
              ]}
            />
          )}
        </SpaceBetween>
      </Container>
      <Container header={<Header variant="h2" counter={`(${(connsQ.data?.Connections?.length ?? 0) + (apiDestsQ.data?.ApiDestinations?.length ?? 0)})`}>API destinations &amp; Connections</Header>}>
        <SpaceBetween size="m">
          <ColumnLayout columns={4}>
            <FormField label="Connection name"><Input value={connName} onChange={({ detail }) => setConnName(detail.value)} placeholder="webhook-conn" /></FormField>
            <FormField label="API key header"><Input value={connKeyName} onChange={({ detail }) => setConnKeyName(detail.value)} /></FormField>
            <FormField label="API key value"><Input type="password" value={connKeyVal} onChange={({ detail }) => setConnKeyVal(detail.value)} /></FormField>
            <Box padding={{ top: "l" }}>
              <Button
                disabled={!connName.trim() || busy}
                onClick={() =>
                  run(`Created connection ${connName.trim()}`, async () => {
                    const res = await awsJson<{ ConnectionArn?: string }>("events", "AWSEvents", "CreateConnection", {
                      Name: connName.trim(),
                      AuthorizationType: "API_KEY",
                      AuthParameters: { ApiKeyAuthParameters: { ApiKeyName: connKeyName.trim() || "X-Api-Key", ApiKeyValue: connKeyVal } },
                    }, "1.1", activeRegion);
                    if (res.ConnectionArn) setDestConnArn(res.ConnectionArn);
                    setConnName("");
                    setConnKeyVal("");
                    await connsQ.refetch();
                  })
                }
              >
                Create connection
              </Button>
            </Box>
          </ColumnLayout>
          <Table
            variant="embedded"
            items={connsQ.data?.Connections ?? []}
            columnDefinitions={[
              { id: "name", header: "Connection name", cell: (c) => c.Name || "—" },
              { id: "auth", header: "Auth type", cell: (c) => c.AuthorizationType || "API_KEY" },
              { id: "state", header: "State", cell: (c) => <StatusIndicator type="success">{c.ConnectionState || "AUTHORIZED"}</StatusIndicator> },
              { id: "arn", header: "ARN", cell: (c) => <AwsCopyableValue value={c.ConnectionArn} copyLabel="Connection ARN" /> },
              { id: "act", header: "Action", cell: (c) => c.Name ? <Button variant="inline-link" onClick={() => setConfirmDel({ title: "Delete connection", resourceType: "connection", name: c.Name!, run: async () => { await awsJson("events", "AWSEvents", "DeleteConnection", { Name: c.Name }, "1.1", activeRegion); await connsQ.refetch(); } })}>Delete</Button> : "—" },
            ]}
            empty={<Box textAlign="center">No EventBridge connections configured.</Box>}
          />
          <ColumnLayout columns={4}>
            <FormField label="Destination name"><Input value={destName} onChange={({ detail }) => setDestName(detail.value)} placeholder="orders-hook" /></FormField>
            <FormField label="Endpoint URL"><Input value={destURL} onChange={({ detail }) => setDestURL(detail.value)} placeholder="https://example.com/webhook" /></FormField>
            <FormField label="Connection ARN"><Input value={destConnArn} onChange={({ detail }) => setDestConnArn(detail.value)} placeholder="arn:aws:events:...:connection/..." /></FormField>
            <Box padding={{ top: "l" }}>
              <Button
                variant="primary"
                disabled={!destName.trim() || !destURL.trim() || busy}
                onClick={() =>
                  run(`Created API destination ${destName.trim()}`, async () => {
                    await awsJson("events", "AWSEvents", "CreateApiDestination", {
                      Name: destName.trim(),
                      InvocationEndpoint: destURL.trim(),
                      ConnectionArn: destConnArn.trim() || connsQ.data?.Connections?.[0]?.ConnectionArn || "",
                      HttpMethod: "POST",
                    }, "1.1", activeRegion);
                    setDestName("");
                    setDestURL("");
                    await apiDestsQ.refetch();
                  })
                }
              >
                Create destination
              </Button>
            </Box>
          </ColumnLayout>
          <Table
            variant="embedded"
            items={apiDestsQ.data?.ApiDestinations ?? []}
            columnDefinitions={[
              { id: "name", header: "Destination name", cell: (d) => d.Name || "—" },
              { id: "ep", header: "Endpoint", cell: (d) => <span className="aws-mono">{d.InvocationEndpoint || "—"}</span> },
              { id: "method", header: "Method", cell: (d) => d.HttpMethod || "POST" },
              { id: "state", header: "State", cell: (d) => <StatusIndicator type="success">{d.ApiDestinationState || "ACTIVE"}</StatusIndicator> },
              { id: "act", header: "Action", cell: (d) => d.Name ? <Button variant="inline-link" onClick={() => setConfirmDel({ title: "Delete API destination", resourceType: "API destination", name: d.Name!, run: async () => { await awsJson("events", "AWSEvents", "DeleteApiDestination", { Name: d.Name }, "1.1", activeRegion); await apiDestsQ.refetch(); } })}>Delete</Button> : "—" },
            ]}
            empty={<Box textAlign="center">No API destinations configured.</Box>}
          />
        </SpaceBetween>
      </Container>
      {confirmDeleteModal}
    </SpaceBetween>
  );
}
