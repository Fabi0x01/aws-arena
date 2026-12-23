import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import {
  AwsCopyableValue,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";

const TARGET = "SimpleWorkflowService";

interface DomainInfo {
  name: string;
  status: string;
  description?: string;
  arn?: string;
}

interface TypeInfo {
  workflowType?: { name: string; version: string };
  status: string;
  description?: string;
}

interface ExecInfo {
  execution: { workflowId: string; runId: string };
  workflowType?: { name: string; version: string };
  executionStatus: string;
  closeStatus?: string;
  startTimestamp?: number;
}

interface HistoryEvent {
  eventId: number;
  eventType: string;
  eventTimestamp: number;
}

export function SWFPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "workflows" || route.view === "executions" ? route.view : "domains";
  useLayoutContentType("table");

  const [domainName, setDomainName] = useState("default");
  const [busy, setBusy] = useState(false);

  const [domModalOpen, setDomModalOpen] = useState(false);
  const [newDomName, setNewDomName] = useState("");
  const [newDomDesc, setNewDomDesc] = useState("");

  const [wfModalOpen, setWfModalOpen] = useState(false);
  const [wfName, setWfName] = useState("order-processing");
  const [wfVersion, setWfVersion] = useState("1.0");

  const [execModalOpen, setExecModalOpen] = useState(false);
  const [execWfId, setExecWfId] = useState("order-1001");
  const [execInput, setExecInput] = useState("{}");

  const domainsQ = useQuery({
    queryKey: ["swf", "domains", activeRegion],
    queryFn: () =>
      awsJson<{ domainInfos?: DomainInfo[] }>("swf", TARGET, "ListDomains", { registrationStatus: "REGISTERED" }, "1.0", activeRegion),
  });

  const typesQ = useQuery({
    queryKey: ["swf", "workflows", activeRegion, domainName],
    queryFn: () =>
      awsJson<{ typeInfos?: TypeInfo[] }>(
        "swf",
        TARGET,
        "ListWorkflowTypes",
        { domain: domainName, registrationStatus: "REGISTERED" },
        "1.0",
        activeRegion,
      ),
    enabled: view === "workflows" && Boolean(domainName),
  });

  const execsQ = useQuery({
    queryKey: ["swf", "executions", activeRegion, domainName],
    queryFn: async () => {
      const openRes = await awsJson<{ executionInfos?: ExecInfo[] }>(
        "swf",
        TARGET,
        "ListOpenWorkflowExecutions",
        { domain: domainName, startTimeFilter: { oldestDate: 0 } },
        "1.0",
        activeRegion,
      );
      const closedRes = await awsJson<{ executionInfos?: ExecInfo[] }>(
        "swf",
        TARGET,
        "ListClosedWorkflowExecutions",
        { domain: domainName, startTimeFilter: { oldestDate: 0 } },
        "1.0",
        activeRegion,
      );
      return [...(openRes.executionInfos ?? []), ...(closedRes.executionInfos ?? [])];
    },
    enabled: view === "executions" && Boolean(domainName),
  });

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      await qc.invalidateQueries({ queryKey: ["swf"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const domCols = useMemo<AwsColumnDef<DomainInfo>[]>(
    () => [
      { id: "name", header: "Domain name", alwaysVisible: true, sortValue: (d) => d.name, cell: (d) => d.name },
      { id: "status", header: "Status", cell: (d) => <StatusIndicator type={d.status === "REGISTERED" ? "success" : "stopped"}>{d.status}</StatusIndicator> },
      { id: "desc", header: "Description", cell: (d) => d.description || "—" },
      { id: "arn", header: "ARN", cell: (d) => <AwsCopyableValue value={d.arn || ""} copyLabel="Domain ARN" /> },
    ],
    [],
  );

  const typeCols = useMemo<AwsColumnDef<TypeInfo>[]>(
    () => [
      { id: "name", header: "Workflow name", alwaysVisible: true, cell: (t) => t.workflowType?.name || "—" },
      { id: "ver", header: "Version", cell: (t) => t.workflowType?.version || "—" },
      { id: "status", header: "Status", cell: (t) => <StatusIndicator type="success">{t.status}</StatusIndicator> },
      { id: "desc", header: "Description", cell: (t) => t.description || "—" },
    ],
    [],
  );

  const execCols = useMemo<AwsColumnDef<ExecInfo>[]>(
    () => [
      { id: "wfId", header: "Workflow ID", alwaysVisible: true, cell: (e) => e.execution.workflowId },
      { id: "runId", header: "Run ID", cell: (e) => <AwsCopyableValue value={e.execution.runId} copyLabel="Run ID" /> },
      { id: "type", header: "Workflow type", cell: (e) => `${e.workflowType?.name || "—"} (${e.workflowType?.version || "—"})` },
      {
        id: "status",
        header: "Status",
        cell: (e) => (
          <StatusIndicator type={e.executionStatus === "OPEN" ? "in-progress" : "success"}>
            {e.executionStatus}{e.closeStatus ? ` (${e.closeStatus})` : ""}
          </StatusIndicator>
        ),
      },
      {
        id: "actions",
        header: "Actions",
        cell: (e) =>
          e.executionStatus === "OPEN" ? (
            <Button
              disabled={busy}
              onClick={() =>
                void run(`Terminated ${e.execution.workflowId}`, () =>
                  awsJson("swf", TARGET, "TerminateWorkflowExecution", { domain: domainName, workflowId: e.execution.workflowId, runId: e.execution.runId }, "1.0", activeRegion),
                )
              }
            >
              Terminate
            </Button>
          ) : (
            "—"
          ),
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [busy, domainName, activeRegion],
  );

  const domainsCol = useAwsCollection<DomainInfo>({
    items: domainsQ.data?.domainInfos ?? [],
    columnDefinitions: domCols,
    trackBy: (d) => d.name,
    storageKey: "swf.domains",
    filterMode: "property",
    filteringPlaceholder: "Filter domains",
    filteringProperties: [{ key: "name", propertyLabel: "Name", getValue: (d) => d.name }],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: domainsQ.isLoading,
    emptyTitle: "No SWF domains",
    emptySubtitle: "Register a domain to isolate workflow types and executions.",
    tableLabel: "SWF domains",
  });

  const typesCol = useAwsCollection<TypeInfo>({
    items: typesQ.data?.typeInfos ?? [],
    columnDefinitions: typeCols,
    trackBy: (t) => `${t.workflowType?.name}|${t.workflowType?.version}`,
    storageKey: "swf.workflows",
    filterMode: "property",
    filteringPlaceholder: "Filter workflow types",
    filteringProperties: [{ key: "name", propertyLabel: "Name", getValue: (t) => t.workflowType?.name }],
    resetKey: `${activeRegion}-${domainName}`,
    stickyHeader: false,
    loading: typesQ.isLoading,
    emptyTitle: "No workflow types",
    emptySubtitle: `Register a workflow type in domain "${domainName}".`,
    tableLabel: "SWF workflow types",
  });

  const execsCol = useAwsCollection<ExecInfo>({
    items: execsQ.data ?? [],
    columnDefinitions: execCols,
    trackBy: (e) => e.execution.runId,
    storageKey: "swf.executions",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter workflow executions",
    filteringProperties: [{ key: "wfId", propertyLabel: "Workflow ID", getValue: (e) => e.execution.workflowId }],
    resetKey: `${activeRegion}-${domainName}`,
    stickyHeader: false,
    loading: execsQ.isLoading,
    emptyTitle: "No executions",
    emptySubtitle: "Start a workflow execution to track its decision and activity timeline.",
    tableLabel: "SWF executions",
  });

  const selExec = execsCol.selectedItems[0];
  const historyQ = useQuery({
    queryKey: ["swf", "history", activeRegion, domainName, selExec?.execution.runId],
    queryFn: () =>
      awsJson<{ events?: HistoryEvent[] }>(
        "swf",
        TARGET,
        "GetWorkflowExecutionHistory",
        { domain: domainName, execution: selExec!.execution },
        "1.0",
        activeRegion,
      ),
    enabled: view === "executions" && Boolean(selExec),
  });

  useEffect(() => {
    if (view !== "executions" || !selExec) {
      clearSplitPanel();
      return;
    }
    const events = historyQ.data?.events ?? [];
    setSplitPanel({
      header: `Execution timeline: ${selExec.execution.workflowId}`,
      open: true,
      content: (
        <SpaceBetween size="m">
          <KeyValuePairs
            columns={3}
            items={[
              { label: "Run ID", value: <AwsCopyableValue value={selExec.execution.runId} copyLabel="Run ID" /> },
              { label: "Status", value: selExec.executionStatus },
              { label: "Events", value: String(events.length) },
            ]}
          />
          {events.length === 0 ? (
            <Box color="text-body-secondary">No execution events recorded yet.</Box>
          ) : (
            <SpaceBetween size="xs">
              {events.map((ev) => (
                <Box key={ev.eventId}>
                  <strong>#{ev.eventId}</strong> {ev.eventType}{" "}
                  <Box variant="small" color="text-body-secondary" display="inline">
                    {ev.eventTimestamp ? new Date(ev.eventTimestamp * 1000).toISOString() : ""}
                  </Box>
                </Box>
              ))}
            </SpaceBetween>
          )}
        </SpaceBetween>
      ),
    });
  }, [view, selExec, historyQ.data, setSplitPanel, clearSplitPanel]);

  useEffect(() => () => clearSplitPanel(), [clearSplitPanel]);

  return (
    <SpaceBetween size="l">
      {(domainsQ.error || typesQ.error || execsQ.error) && (
        <AccessDeniedAlert error={domainsQ.error || typesQ.error || execsQ.error} />
      )}

      {view === "domains" && (
        <Table<DomainInfo>
          {...domainsCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={domainsCol.headerCounter}
              info={<AwsInfoLink service="swf" view="domains" />}
              description="Amazon Simple Workflow Service coordinates distributed application steps."
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => void domainsQ.refetch()} />
                  <Button variant="primary" onClick={() => setDomModalOpen(true)}>Register domain</Button>
                </SpaceBetween>
              }
            >
              SWF domains
            </Header>
          }
        />
      )}

      {view === "workflows" && (
        <Table<TypeInfo>
          {...typesCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={typesCol.headerCounter}
              info={<AwsInfoLink service="swf" view="workflows" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Input value={domainName} onChange={({ detail }) => setDomainName(detail.value)} placeholder="Domain" />
                  <Button iconName="refresh" onClick={() => void typesQ.refetch()} />
                  <Button variant="primary" onClick={() => setWfModalOpen(true)}>Register workflow type</Button>
                </SpaceBetween>
              }
            >
              Workflow types
            </Header>
          }
        />
      )}

      {view === "executions" && (
        <Table<ExecInfo>
          {...execsCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={execsCol.headerCounter}
              info={<AwsInfoLink service="swf" view="executions" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Input value={domainName} onChange={({ detail }) => setDomainName(detail.value)} placeholder="Domain" />
                  <Button iconName="refresh" onClick={() => void execsQ.refetch()} />
                  <Button variant="primary" onClick={() => setExecModalOpen(true)}>Start execution</Button>
                </SpaceBetween>
              }
            >
              Workflow executions
            </Header>
          }
        />
      )}

      <Modal
        visible={domModalOpen}
        onDismiss={() => setDomModalOpen(false)}
        header="Register SWF domain"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setDomModalOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!newDomName.trim()}
                onClick={() =>
                  void run(`Registered domain ${newDomName.trim()}`, async () => {
                    await awsJson("swf", TARGET, "RegisterDomain", { name: newDomName.trim(), description: newDomDesc.trim(), workflowExecutionRetentionPeriodInDays: "30" }, "1.0", activeRegion);
                    setDomainName(newDomName.trim());
                    setDomModalOpen(false);
                    setNewDomName("");
                    setNewDomDesc("");
                  })
                }
              >
                Register
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Domain name"><Input value={newDomName} onChange={({ detail }) => setNewDomName(detail.value)} /></FormField>
          <FormField label="Description"><Input value={newDomDesc} onChange={({ detail }) => setNewDomDesc(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={wfModalOpen}
        onDismiss={() => setWfModalOpen(false)}
        header="Register workflow type"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setWfModalOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!wfName.trim() || !wfVersion.trim()}
                onClick={() =>
                  void run(`Registered workflow ${wfName.trim()}`, async () => {
                    await awsJson("swf", TARGET, "RegisterWorkflowType", { domain: domainName, name: wfName.trim(), version: wfVersion.trim() }, "1.0", activeRegion);
                    setWfModalOpen(false);
                  })
                }
              >
                Register
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Workflow name"><Input value={wfName} onChange={({ detail }) => setWfName(detail.value)} /></FormField>
          <FormField label="Version"><Input value={wfVersion} onChange={({ detail }) => setWfVersion(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={execModalOpen}
        onDismiss={() => setExecModalOpen(false)}
        header="Start workflow execution"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setExecModalOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!execWfId.trim()}
                onClick={() =>
                  void run(`Started execution ${execWfId.trim()}`, async () => {
                    await awsJson(
                      "swf",
                      TARGET,
                      "StartWorkflowExecution",
                      {
                        domain: domainName,
                        workflowId: execWfId.trim(),
                        workflowType: { name: wfName, version: wfVersion },
                        taskList: { name: "default" },
                        input: execInput,
                      },
                      "1.0",
                      activeRegion,
                    );
                    setExecModalOpen(false);
                  })
                }
              >
                Start
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Workflow ID"><Input value={execWfId} onChange={({ detail }) => setExecWfId(detail.value)} /></FormField>
          <FormField label="Input JSON"><Input value={execInput} onChange={({ detail }) => setExecInput(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
