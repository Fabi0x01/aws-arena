import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ColumnLayout from "@cloudscape-design/components/column-layout";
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
  fetchExecutionHistory,
  fetchStateMachineDetail,
} from "../api";
import { awsJson, prettyJson } from "../awsClient";
import { AslGraph } from "../components/AslGraph";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

const DEFAULT_ASL = prettyJson({
  StartAt: "Hello",
  States: {
    Hello: { Type: "Pass", Result: "OK", End: true },
  },
});

function statusType(st?: string): "success" | "error" | "in-progress" | "stopped" {
  const s = (st || "").toUpperCase();
  if (s === "SUCCEEDED" || s === "ACTIVE") return "success";
  if (s === "FAILED" || s === "TIMED_OUT") return "error";
  if (s === "RUNNING") return "in-progress";
  return "stopped";
}

export function StepFunctionsPage() {
  const { activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["data", activeRegion], queryFn: () => fetchDataOverview(activeRegion) });
  const iamQ = useQuery({
    queryKey: ["iam"],
    queryFn: () => apiGet<{ roles?: Array<{ arn: string; name: string }> }>("/api/console/iam/overview"),
  });
  const machines = q.data?.state_machines ?? [];
  const roles = iamQ.data?.roles ?? [];
  const col = useResourceCollection({
    items: machines,
    filterText: (m) => `${m.name || ""} ${m.stateMachineArn || ""} ${m.status || ""}`,
  });

  const [selectedArn, setSelectedArn] = useState<string | null>(null);
  const [selectedExecArn, setSelectedExecArn] = useState<string | null>(null);
  const [panelTab, setPanelTab] = useState("graph");
  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState("");
  const [def, setDef] = useState(DEFAULT_ASL);
  const [editDef, setEditDef] = useState("");
  const [roleArn, setRoleArn] = useState("");
  const [execInput, setExecInput] = useState("{}");
  const [execName, setExecName] = useState("");
  const [tagKey, setTagKey] = useState("");
  const [tagVal, setTagVal] = useState("");
  const [busy, setBusy] = useState(false);

  const selectedExists = Boolean(selectedArn && machines.some((m) => m.stateMachineArn === selectedArn));

  useEffect(() => {
    setSelectedArn(null);
    setSelectedExecArn(null);
  }, [activeRegion]);

  useEffect(() => {
    if (selectedArn && machines.length > 0 && !machines.some((m) => m.stateMachineArn === selectedArn)) {
      setSelectedArn(null);
      setSelectedExecArn(null);
    }
  }, [machines, selectedArn]);

  const detailQ = useQuery({
    queryKey: ["sfn-detail", activeRegion, selectedArn],
    queryFn: () => fetchStateMachineDetail(selectedArn!, activeRegion),
    enabled: selectedExists,
  });

  const execList = detailQ.data?.executions ?? [];
  const execExists = Boolean(selectedExecArn && execList.some((e) => e.executionArn === selectedExecArn));

  const historyQ = useQuery({
    queryKey: ["sfn-exec-history", activeRegion, selectedExecArn],
    queryFn: () => fetchExecutionHistory(selectedExecArn!, activeRegion),
    enabled: selectedExists && execExists,
  });

  const [hydratedArn, setHydratedArn] = useState<string | null>(null);
  useEffect(() => {
    setSelectedExecArn(null);
    setEditDef("");
    setHydratedArn(null);
  }, [selectedArn]);

  useEffect(() => {
    if (!selectedArn || !detailQ.data?.state_machine?.definition || hydratedArn === selectedArn) return;
    try {
      setEditDef(prettyJson(JSON.parse(detailQ.data.state_machine.definition)));
    } catch {
      setEditDef(detailQ.data.state_machine.definition);
    }
    setHydratedArn(selectedArn);
  }, [selectedArn, detailQ.data?.state_machine?.definition, hydratedArn]);

  const { executedStates, failedStates } = useMemo(() => {
    const entered = new Set<string>();
    const failed = new Set<string>();
    let lastEntered: string | null = null;
    for (const ev of historyQ.data?.events ?? []) {
      const n = ev.stateEnteredEventDetails?.name || ev.stateExitedEventDetails?.name;
      if (n) {
        entered.add(n);
        if (ev.stateEnteredEventDetails?.name) lastEntered = ev.stateEnteredEventDetails.name;
      }
      if (ev.type && /Failed|TimedOut|Aborted/i.test(ev.type) && lastEntered) {
        failed.add(lastEntered);
      }
    }
    return { executedStates: Array.from(entered), failedStates: Array.from(failed) };
  }, [historyQ.data?.events]);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      await qc.invalidateQueries({ queryKey: ["data"] });
      if (selectedArn) {
        await qc.invalidateQueries({ queryKey: ["sfn-detail", activeRegion, selectedArn] });
      }
      if (selectedExecArn) {
        await qc.invalidateQueries({ queryKey: ["sfn-exec-history", activeRegion, selectedExecArn] });
      }
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (!selectedArn || !selectedExists) {
      clearSplitPanel();
      return;
    }
    const sm = machines.find((m) => m.stateMachineArn === selectedArn);
    if (!sm) {
      clearSplitPanel();
      return;
    }
    const currentDef = editDef || detailQ.data?.state_machine?.definition || "";
    const tags = detailQ.data?.tags ?? [];
    const events = historyQ.data?.events ?? [];
    const execInfo = historyQ.data?.execution;

    setSplitPanel({
      header: `State machine: ${sm.name}`,
      content: (
        <Tabs
          activeTabId={panelTab}
          onChange={({ detail }) => setPanelTab(detail.activeTabId)}
          tabs={[
            {
              id: "graph",
              label: "Graph & Definition",
              content: (
                <SpaceBetween size="m">
                  <KeyValuePairs
                    columns={3}
                    items={[
                      { label: "Status", value: <StatusIndicator type={statusType(detailQ.data?.state_machine?.status || sm.status)}>{detailQ.data?.state_machine?.status || sm.status || "ACTIVE"}</StatusIndicator> },
                      { label: "Type", value: detailQ.data?.state_machine?.type || "STANDARD" },
                      { label: "Role ARN", value: <span className="aws-mono">{detailQ.data?.state_machine?.roleArn || "—"}</span> },
                    ]}
                  />
                  <AslGraph definition={currentDef} executedStates={executedStates} failedStates={failedStates} />
                  <FormField label="ASL definition JSON">
                    <Textarea rows={8} className="aws-code-editor" value={editDef} onChange={({ detail }) => setEditDef(detail.value)} />
                  </FormField>
                  <SpaceBetween direction="horizontal" size="xs">
                    <Button
                      variant="primary"
                      loading={busy}
                      onClick={() =>
                        run("Updated state machine", async () => {
                          JSON.parse(editDef);
                          await awsJson(
                            "states",
                            "AWSStepFunctions",
                            "UpdateStateMachine",
                            { stateMachineArn: selectedArn, definition: editDef },
                            "1.0",
                            activeRegion,
                          );
                        })
                      }
                    >
                      Save definition
                    </Button>
                    <Button
                      onClick={() => {
                        try {
                          setEditDef(prettyJson(JSON.parse(detailQ.data?.state_machine?.definition || "{}")));
                        } catch {
                          setEditDef(detailQ.data?.state_machine?.definition || "");
                        }
                      }}
                    >
                      Revert
                    </Button>
                  </SpaceBetween>
                </SpaceBetween>
              ),
            },
            {
              id: "executions",
              label: `Executions (${execList.length})`,
              content: (
                <SpaceBetween size="m">
                  <ColumnLayout columns={2}>
                    <FormField label="Execution name (optional)">
                      <Input value={execName} onChange={({ detail }) => setExecName(detail.value)} placeholder="run-1" />
                    </FormField>
                    <FormField label="Execution input JSON">
                      <Textarea rows={3} className="aws-code-editor" value={execInput} onChange={({ detail }) => setExecInput(detail.value)} />
                    </FormField>
                  </ColumnLayout>
                  <SpaceBetween direction="horizontal" size="xs">
                    <Button
                      variant="primary"
                      loading={busy}
                      onClick={() =>
                        run("Started execution", async () => {
                          JSON.parse(execInput);
                          const payload: Record<string, unknown> = { stateMachineArn: selectedArn, input: execInput };
                          if (execName.trim()) payload.name = execName.trim();
                          const start = await awsJson<{ executionArn: string }>(
                            "states",
                            "AWSStepFunctions",
                            "StartExecution",
                            payload,
                            "1.0",
                            activeRegion,
                          );
                          setExecName("");
                          setSelectedExecArn(start.executionArn);
                        })
                      }
                    >
                      Start execution
                    </Button>
                    <Button
                      disabled={!selectedExecArn}
                      loading={busy}
                      onClick={() =>
                        selectedExecArn &&
                        run("Stopped execution", () =>
                          awsJson("states", "AWSStepFunctions", "StopExecution", { executionArn: selectedExecArn }, "1.0", activeRegion),
                        )
                      }
                    >
                      Stop execution
                    </Button>
                    <Button iconName="refresh" onClick={() => { detailQ.refetch(); if (selectedExecArn) historyQ.refetch(); }} />
                  </SpaceBetween>

                  <Table
                    variant="embedded"
                    loading={detailQ.isLoading}
                    selectionType="single"
                    selectedItems={execList.filter((e) => e.executionArn === selectedExecArn)}
                    onSelectionChange={({ detail }) => setSelectedExecArn(detail.selectedItems[0]?.executionArn || null)}
                    trackBy="executionArn"
                    items={execList}
                    columnDefinitions={[
                      { id: "name", header: "Execution", cell: (e) => <Link onFollow={() => setSelectedExecArn(e.executionArn || null)}>{e.name || e.executionArn}</Link> },
                      { id: "st", header: "Status", cell: (e) => <StatusIndicator type={statusType(e.status)}>{e.status || "—"}</StatusIndicator> },
                      { id: "start", header: "Started", cell: (e) => e.startDate ? new Date(e.startDate * 1000).toLocaleString() : "—" },
                    ]}
                    empty={<Box textAlign="center">No executions yet.</Box>}
                  />

                  {selectedExecArn && (
                    <SpaceBetween size="s">
                      <Header variant="h3">Execution history & graph overlay</Header>
                      <AslGraph definition={currentDef} executedStates={executedStates} failedStates={failedStates} />
                      {execInfo && (
                        <KeyValuePairs
                          columns={2}
                          items={[
                            { label: "Status", value: <StatusIndicator type={statusType(execInfo.status)}>{execInfo.status || "—"}</StatusIndicator> },
                            { label: "Output / Error", value: <span className="aws-mono">{execInfo.output || execInfo.error || "—"}</span> },
                          ]}
                        />
                      )}
                      <Table
                        variant="embedded"
                        loading={historyQ.isLoading}
                        items={events}
                        columnDefinitions={[
                          { id: "id", header: "ID", cell: (ev) => ev.id ?? "—" },
                          { id: "type", header: "Event type", cell: (ev) => ev.type || "—" },
                          { id: "state", header: "State", cell: (ev) => ev.stateEnteredEventDetails?.name || ev.stateExitedEventDetails?.name || "—" },
                          { id: "ts", header: "Timestamp", cell: (ev) => ev.timestamp ? new Date(ev.timestamp * 1000).toLocaleTimeString() : "—" },
                        ]}
                        empty={<Box textAlign="center">No history events recorded.</Box>}
                      />
                    </SpaceBetween>
                  )}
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
                        run("Tagged state machine", async () => {
                          await awsJson(
                            "states",
                            "AWSStepFunctions",
                            "TagResource",
                            { resourceArn: selectedArn, tags: [{ key: tagKey.trim(), value: tagVal }] },
                            "1.0",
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
                      { id: "k", header: "Key", cell: (t) => t.key },
                      { id: "v", header: "Value", cell: (t) => t.value },
                      {
                        id: "act",
                        header: "Action",
                        cell: (t) => (
                          <Button
                            variant="inline-link"
                            onClick={() =>
                              run("Removed tag", () =>
                                awsJson("states", "AWSStepFunctions", "UntagResource", { resourceArn: selectedArn, tagKeys: [t.key] }, "1.0", activeRegion),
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
  }, [
    selectedArn,
    selectedExists,
    selectedExecArn,
    panelTab,
    q.data,
    detailQ.data,
    detailQ.isLoading,
    historyQ.data,
    historyQ.isLoading,
    editDef,
    execInput,
    execName,
    tagKey,
    tagVal,
    busy,
    activeRegion,
    executedStates,
    failedStates,
  ]);

  return (
    <SpaceBetween size="l">
      <Table
        loading={q.isLoading}
        selectionType="single"
        selectedItems={machines.filter((m) => m.stateMachineArn === selectedArn)}
        onSelectionChange={({ detail }) => {
          setSelectedArn(detail.selectedItems[0]?.stateMachineArn || null);
        }}
        trackBy="stateMachineArn"
        header={
          <Header
            variant="h1"
            counter={`(${col.filteredItems.length}/${machines.length})`}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => q.refetch()} />
                <Button
                  disabled={!selectedArn}
                  onClick={() =>
                    selectedArn &&
                    run("Deleted state machine", async () => {
                      await awsJson("states", "AWSStepFunctions", "DeleteStateMachine", { stateMachineArn: selectedArn }, "1.0", activeRegion);
                      setSelectedArn(null);
                    })
                  }
                >
                  Delete
                </Button>
                <Button variant="primary" onClick={() => { setRoleArn(roles[0]?.arn || ""); setName(""); setDef(DEFAULT_ASL); setCreateOpen(true); }}>
                  Create state machine
                </Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="stepfunctions" size="md" /><span>State machines</span></span>
          </Header>
        }
        filter={col.filterControl("Filter state machines")}
        pagination={col.paginationControl()}
        preferences={col.preferencesControl()}
        items={col.pageItems}
        columnDefinitions={[
          { id: "name", header: "Name", cell: (m) => <ResourceLabel type="state-machine"><Link onFollow={() => setSelectedArn(m.stateMachineArn || null)}>{m.name}</Link></ResourceLabel> },
          { id: "st", header: "Status", cell: (m) => <StatusIndicator type="success">{m.status || "ACTIVE"}</StatusIndicator> },
          { id: "arn", header: "ARN", cell: (m) => <span className="aws-mono">{m.stateMachineArn}</span> },
        ]}
        empty={<Box textAlign="center">No state machines yet.</Box>}
      />

      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header="Create state machine"
        size="large"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setCreateOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={() =>
                  run("Created state machine", async () => {
                    JSON.parse(def);
                    await awsJson(
                      "states",
                      "AWSStepFunctions",
                      "CreateStateMachine",
                      { name: name.trim(), definition: def, roleArn },
                      "1.0",
                      activeRegion,
                    );
                    setCreateOpen(false);
                  })
                }
              >
                Create
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Name"><Input value={name} onChange={({ detail }) => setName(detail.value)} placeholder="order-workflow" /></FormField>
          <FormField label="Role ARN">
            <Select
              selectedOption={roleArn ? { value: roleArn, label: roleArn } : null}
              onChange={({ detail }) => setRoleArn(detail.selectedOption.value || "")}
              options={roles.map((r) => ({ value: r.arn, label: `${r.name} (${r.arn})` }))}
            />
          </FormField>
          <AslGraph definition={def} />
          <FormField label="ASL definition JSON"><Textarea rows={8} className="aws-code-editor" value={def} onChange={({ detail }) => setDef(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
