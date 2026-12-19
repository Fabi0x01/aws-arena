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
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import { apiGet, fetchDataOverview } from "../api";
import { awsJson, prettyJson } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

const DEFAULT_ASL = prettyJson({
  StartAt: "Hello",
  States: { Hello: { Type: "Pass", Result: "OK", End: true } },
});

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
  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState("");
  const [def, setDef] = useState(DEFAULT_ASL);
  const [roleArn, setRoleArn] = useState("");
  const [execInput, setExecInput] = useState("{}");
  const [lastExec, setLastExec] = useState<Record<string, unknown> | null>(null);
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
    setLastExec(null);
  }, [selectedArn]);

  useEffect(() => {
    if (!selectedArn) {
      clearSplitPanel();
      return;
    }
    const sm = machines.find((m) => m.stateMachineArn === selectedArn);
    if (!sm) { clearSplitPanel(); return; }
    setSplitPanel({
      header: `State machine: ${sm.name}`,
      content: (
        <SpaceBetween size="m">
          <FormField label="Execution input JSON">
            <Textarea rows={4} className="aws-code-editor" value={execInput} onChange={({ detail }) => setExecInput(detail.value)} />
          </FormField>
          <Button
            variant="primary"
            loading={busy}
            onClick={() =>
              run("Started execution", async () => {
                JSON.parse(execInput);
                const start = await awsJson<{ executionArn: string }>(
                  "states",
                  "AWSStepFunctions",
                  "StartExecution",
                  { stateMachineArn: selectedArn, input: execInput },
                  "1.0",
                  activeRegion,
                );
                const desc = await awsJson<Record<string, unknown>>(
                  "states",
                  "AWSStepFunctions",
                  "DescribeExecution",
                  { executionArn: start.executionArn },
                  "1.0",
                  activeRegion,
                );
                setLastExec(desc);
              })
            }
          >
            Start execution
          </Button>
          {lastExec && (
            <pre className="aws-mono" style={{ margin: 0, fontSize: 12, overflowX: "auto" }}>
              {prettyJson(lastExec)}
            </pre>
          )}
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedArn, q.data, execInput, lastExec, busy, activeRegion]);

  return (
    <SpaceBetween size="l">
      <Table
        loading={q.isLoading}
        selectionType="single"
        selectedItems={machines.filter((m) => m.stateMachineArn === selectedArn)}
        onSelectionChange={({ detail }) => { setLastExec(null); setSelectedArn(detail.selectedItems[0]?.stateMachineArn || null); }}
        trackBy="stateMachineArn"
        header={
          <Header
            variant="h1"
            counter={`(${col.filteredItems.length}/${machines.length})`}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => q.refetch()} />
                <Button disabled={!selectedArn} onClick={() => selectedArn && run("Deleted state machine", () => awsJson("states", "AWSStepFunctions", "DeleteStateMachine", { stateMachineArn: selectedArn }, "1.0", activeRegion))}>Delete</Button>
                <Button variant="primary" onClick={() => { setRoleArn(roles[0]?.arn || ""); setName(""); setCreateOpen(true); }}>Create state machine</Button>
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
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setCreateOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => run("Created state machine", async () => { JSON.parse(def); await awsJson("states", "AWSStepFunctions", "CreateStateMachine", { name: name.trim(), definition: def, roleArn }, "1.0", activeRegion); setCreateOpen(false); })}>Create</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          <FormField label="Name"><Input value={name} onChange={({ detail }) => setName(detail.value)} placeholder="order-workflow" /></FormField>
          <FormField label="Role ARN">
            <Select selectedOption={roleArn ? { value: roleArn, label: roleArn } : null} onChange={({ detail }) => setRoleArn(detail.selectedOption.value || "")} options={roles.map((r) => ({ value: r.arn, label: `${r.name} (${r.arn})` }))} />
          </FormField>
          <FormField label="ASL definition JSON"><Textarea rows={8} className="aws-code-editor" value={def} onChange={({ detail }) => setDef(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
