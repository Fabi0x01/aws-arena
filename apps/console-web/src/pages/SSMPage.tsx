import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import Multiselect from "@cloudscape-design/components/multiselect";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import Tiles from "@cloudscape-design/components/tiles";
import { apiGet, fetchOpsOverview } from "../api";
import {
  colorBackgroundCellShaded,
  colorBorderDividerDefault,
  colorTextBodyDefault,
} from "@cloudscape-design/design-tokens";
import { awsJson } from "../awsClient";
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

interface ParamRow {
  Name?: string;
  Type?: string;
}

interface SSMInstanceRow {
  id: string;
  state: string;
  private_ip: string;
  ssm_ready: boolean;
  ssm_reason?: string;
}

interface ParamHistResp {
  parameters?: Array<{ Name: string; Type?: string; Value?: string; Version?: number }>;
  tags?: Array<{ Key: string; Value: string }>;
}

interface SSMCommandItem {
  CommandId: string;
  DocumentName: string;
  Comment?: string;
  Status: string;
  InstanceIds: string[];
  Commands: string[];
  CommandInvocations: Array<{
    InstanceId: string;
    Status: string;
    ResponseCode: number;
    StandardOutputContent: string;
    StandardErrorContent: string;
    ExecutionElapsedTime: string;
  }>;
}

export function SSMPage({ onOpenShell }: { onOpenShell: (target: { path: string; title: string }) => void }) {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view =
    route.view === "parameter-store"
      ? "parameter-store"
      : route.view === "run-command"
        ? "run-command"
        : "session-manager";
  useLayoutContentType(view === "run-command" ? "default" : "table");

  const q = useQuery({ queryKey: ["ops", activeRegion], queryFn: () => fetchOpsOverview("", "", activeRegion) });
  const cmdsQ = useQuery({
    queryKey: ["ssm-commands", activeRegion],
    queryFn: () => apiGet<{ commands: SSMCommandItem[] }>(`/api/console/ssm/commands?region=${encodeURIComponent(activeRegion)}`),
    enabled: view === "run-command",
  });

  const [pathPrefix, setPathPrefix] = useState("");
  const [revealedVal, setRevealedVal] = useState<string | null>(null);
  const [pTagKey, setPTagKey] = useState("");
  const [pTagVal, setPTagVal] = useState("");
  const [createOpen, setCreateOpen] = useState(false);
  const [deleteParamsModal, setDeleteParamsModal] = useState<ParamRow[] | null>(null);
  const [selectedDoc, setSelectedDoc] = useState("AWS-RunShellScript");
  const [docModalOpen, setDocModalOpen] = useState(false);
  const [newDocName, setNewDocName] = useState("");
  const [newDocScript, setNewDocScript] = useState("echo hello-from-custom-doc");
  const docsQ = useQuery({
    queryKey: ["ssm-docs", activeRegion],
    queryFn: () =>
      awsJson<{ DocumentIdentifiers?: Array<{ Name: string; Owner?: string }> }>(
        "ssm", "AmazonSSM", "ListDocuments", {}, "1.1", activeRegion,
      ),
    enabled: view === "run-command",
  });
  const [pName, setPName] = useState("/app/param");
  const [pType, setPType] = useState("String");
  const [pVal, setPVal] = useState("");
  const [targetInsts, setTargetInsts] = useState<string[]>([]);
  const [scriptText, setScriptText] = useState("uname -a\nuptime");
  const [cmdComment, setCmdComment] = useState("");
  const [busy, setBusy] = useState(false);
  const activeParamRef = useRef<string>("");
  const paramSelectRef = useRef<((items: readonly ParamRow[]) => void) | null>(null);

  const filteredParams: ParamRow[] = (q.data?.parameters ?? []).filter((p) =>
    pathPrefix.trim() ? (p.Name || "").startsWith(pathPrefix.trim()) : true,
  );

  const paramColumns = useMemo<AwsColumnDef<ParamRow>[]>(
    () => [
      {
        id: "name",
        header: "Name",
        alwaysVisible: true,
        sortValue: (p) => p.Name || "",
        cell: (p) => (
          <ResourceLabel type="parameter">
            <AwsCopyableValue
              value={p.Name}
              copyLabel="Parameter name"
              onFollow={() => {
                setRevealedVal(null);
                paramSelectRef.current?.([p]);
              }}
            />
          </ResourceLabel>
        ),
      },
      { id: "type", header: "Type", sortValue: (p) => p.Type || "String", cell: (p) => p.Type || "String" },
    ],
    [],
  );

  const instColumns = useMemo<AwsColumnDef<SSMInstanceRow>[]>(
    () => [
      { id: "id", header: "Instance ID", alwaysVisible: true, sortValue: (i) => i.id, cell: (i) => <ResourceLabel type="instance"><AwsCopyableValue value={i.id} copyLabel="Instance ID" /></ResourceLabel> },
      { id: "st", header: "State", sortValue: (i) => i.state, cell: (i) => <StatusIndicator type={i.state === "running" ? "success" : "stopped"}>{i.state}</StatusIndicator> },
      { id: "ip", header: "Private IP", sortValue: (i) => i.private_ip, cell: (i) => <AwsCopyableValue value={i.private_ip} copyLabel="Private IP" /> },
      { id: "ssm", header: "SSM Agent Readiness", sortValue: (i) => (i.ssm_ready ? "Online" : i.ssm_reason || ""), cell: (i) => <StatusIndicator type={i.ssm_ready ? "success" : "warning"}>{i.ssm_ready ? "Online" : i.ssm_reason}</StatusIndicator> },
      {
        id: "conn",
        header: "Session",
        cell: (i) => (
          <Button disabled={!i.ssm_ready} onClick={() => onOpenShell({ path: `/ws/terminal/ssm/${i.id}`, title: `SSM Session: ${i.id}` })}>
            Start session
          </Button>
        ),
      },
    ],
    [onOpenShell],
  );

  const cmdColumns = useMemo<AwsColumnDef<SSMCommandItem>[]>(
    () => [
      { id: "id", header: "Command ID", alwaysVisible: true, sortValue: (c) => c.CommandId, cell: (c) => <AwsCopyableValue value={c.CommandId} copyLabel="Command ID" /> },
      { id: "st", header: "Status", sortValue: (c) => c.Status, cell: (c) => <StatusIndicator type={c.Status === "Success" ? "success" : "error"}>{c.Status}</StatusIndicator> },
      { id: "insts", header: "Instances", sortValue: (c) => c.InstanceIds.join(", "), cell: (c) => c.InstanceIds.join(", ") },
      {
        id: "out",
        header: "Output",
        cell: (c) =>
          (c.CommandInvocations ?? []).map((inv, idx) => (
            <pre key={`${inv.InstanceId}-${idx}`} className="aws-mono" style={{ margin: 0, fontSize: 11, whiteSpace: "pre-wrap" }}>
              [{inv.InstanceId} rc={inv.ResponseCode} {inv.ExecutionElapsedTime}] {inv.StandardOutputContent}{inv.StandardErrorContent}
            </pre>
          )),
      },
    ],
    [],
  );

  const paramCol = useAwsCollection<ParamRow>({
    items: filteredParams,
    columnDefinitions: paramColumns,
    trackBy: (p) => p.Name || "",
    storageKey: "ssm.parameters",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter parameters",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (p) => p.Name },
      { key: "type", propertyLabel: "Type", getValue: (p) => p.Type || "String" },
    ],
    resetKey: `${activeRegion}-${pathPrefix}`,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No parameters",
    emptySubtitle: "No parameters yet.",
    emptyAction: <Button variant="primary" onClick={() => setCreateOpen(true)}>Create parameter</Button>,
    tableLabel: "SSM parameters",
  });
  paramSelectRef.current = paramCol.setSelectedItems;

  const instCol = useAwsCollection<SSMInstanceRow>({
    items: (q.data?.instances ?? []) as SSMInstanceRow[],
    columnDefinitions: instColumns,
    trackBy: (i) => i.id,
    storageKey: "ssm.instances",
    filterMode: "property",
    filteringPlaceholder: "Filter instances",
    filteringProperties: [
      { key: "id", propertyLabel: "Instance ID", getValue: (i) => i.id },
      { key: "state", propertyLabel: "State", getValue: (i) => i.state },
      { key: "privateIp", propertyLabel: "Private IP", getValue: (i) => i.private_ip },
      { key: "readiness", propertyLabel: "Readiness", getValue: (i) => (i.ssm_ready ? "Online" : i.ssm_reason || "") },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No instances",
    emptySubtitle: "No EC2 instances launched yet.",
    tableLabel: "Session Manager instances",
  });

  const cmdCol = useAwsCollection<SSMCommandItem>({
    items: cmdsQ.data?.commands ?? [],
    columnDefinitions: cmdColumns,
    trackBy: (c) => c.CommandId,
    storageKey: "ssm.commands",
    filterMode: "property",
    filteringPlaceholder: "Filter commands",
    filteringProperties: [
      { key: "id", propertyLabel: "Command ID", getValue: (c) => c.CommandId },
      { key: "status", propertyLabel: "Status", getValue: (c) => c.Status },
      { key: "document", propertyLabel: "Document", getValue: (c) => c.DocumentName },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: cmdsQ.isLoading,
    emptyTitle: "No commands",
    emptySubtitle: "No commands executed yet.",
    tableLabel: "Command history",
  });

  const selectedParam = paramCol.selectedItems.length === 1 ? paramCol.selectedItems[0].Name ?? null : null;

  const histQ = useQuery({
    queryKey: ["ssm-param-hist", activeRegion, selectedParam],
    queryFn: () =>
      apiGet<ParamHistResp>(
        `/api/console/ssm/parameter/history?name=${encodeURIComponent(selectedParam!)}&region=${encodeURIComponent(activeRegion)}`,
      ),
    enabled: view === "parameter-store" && Boolean(selectedParam),
  });

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      qc.invalidateQueries({ queryKey: ["ops"] });
      qc.invalidateQueries({ queryKey: ["ssm-commands"] });
      if (selectedParam) qc.invalidateQueries({ queryKey: ["ssm-param-hist", activeRegion, selectedParam] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    paramCol.setSelectedItems([]);
    setRevealedVal(null);
    setTargetInsts([]);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeRegion]);

  useEffect(() => {
    activeParamRef.current = `${activeRegion}:${selectedParam || ""}`;
  }, [activeRegion, selectedParam]);

  useEffect(() => {
    if (view !== "parameter-store" || !selectedParam || !filteredParams.some((p) => p.Name === selectedParam)) {
      clearSplitPanel();
      return;
    }
    const hist = histQ.data?.parameters ?? [];
    const tags = histQ.data?.tags ?? [];
    setSplitPanel({
      header: `Parameter: ${selectedParam}`,
      content: (
        <Tabs
          tabs={[
            {
              id: "value",
              label: "Value",
              content: (
                <SpaceBetween size="s">
                  {histQ.isError && (
                    <Alert type="error" header="Failed to load parameter details">
                      {histQ.error instanceof Error ? histQ.error.message : String(histQ.error)}
                    </Alert>
                  )}
                  <Button
                    variant="primary"
                    loading={busy}
                    onClick={async () => {
                      const reqKey = `${activeRegion}:${selectedParam}`;
                      try {
                        const res = await awsJson<{ Parameter?: { Value?: string } }>("ssm", "AmazonSSM", "GetParameter", { Name: selectedParam, WithDecryption: true }, "1.1", activeRegion);
                        if (activeParamRef.current !== reqKey) return;
                        setRevealedVal(res.Parameter?.Value ?? "");
                      } catch (e) {
                        if (activeParamRef.current !== reqKey) return;
                        notifyError("GetParameter failed", e instanceof Error ? e.message : String(e));
                      }
                    }}
                  >
                    Reveal decrypted value
                  </Button>
                  {revealedVal !== null && (
                    <pre
                      className="aws-mono"
                      style={{
                        margin: 0,
                        padding: 8,
                        background: colorBackgroundCellShaded,
                        color: colorTextBodyDefault,
                        border: `1px solid ${colorBorderDividerDefault}`,
                        borderRadius: 6,
                      }}
                    >
                      {revealedVal}
                    </pre>
                  )}
                </SpaceBetween>
              ),
            },
            {
              id: "history",
              label: `History (${hist.length})`,
              content: (
                <Table
                  variant="embedded"
                  items={hist}
                  columnDefinitions={[
                    { id: "ver", header: "Version", cell: (h) => h.Version ?? "—" },
                    { id: "type", header: "Type", cell: (h) => h.Type || "String" },
                    { id: "val", header: "Value", cell: (h) => <span className="aws-mono">{h.Value || ""}</span> },
                  ]}
                  empty={<Box>No history entries.</Box>}
                />
              ),
            },
            {
              id: "tags",
              label: `Tags (${tags.length})`,
              content: (
                <SpaceBetween size="s">
                  <SpaceBetween direction="horizontal" size="xs">
                    <Input value={pTagKey} onChange={({ detail }) => setPTagKey(detail.value)} placeholder="Key" />
                    <Input value={pTagVal} onChange={({ detail }) => setPTagVal(detail.value)} placeholder="Value" />
                    <Button disabled={!pTagKey.trim()} loading={busy} onClick={() => run("Added tag", async () => { await awsJson("ssm", "AmazonSSM", "AddTagsToResource", { ResourceType: "Parameter", ResourceId: selectedParam, Tags: [{ Key: pTagKey.trim(), Value: pTagVal }] }, "1.1", activeRegion); setPTagKey(""); setPTagVal(""); })}>
                      Add tag
                    </Button>
                  </SpaceBetween>
                  <Table
                    variant="embedded"
                    items={tags}
                    columnDefinitions={[
                      { id: "k", header: "Key", cell: (t) => <span className="aws-mono">{t.Key}</span> },
                      { id: "v", header: "Value", cell: (t) => t.Value },
                      { id: "d", header: "Action", cell: (t) => <Button variant="inline-link" onClick={() => run("Removed tag", () => awsJson("ssm", "AmazonSSM", "RemoveTagsFromResource", { ResourceType: "Parameter", ResourceId: selectedParam, TagKeys: [t.Key] }, "1.1", activeRegion))}>Remove</Button> },
                    ]}
                    empty={<Box>No tags.</Box>}
                  />
                </SpaceBetween>
              ),
            },
          ]}
        />
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, selectedParam, filteredParams, histQ.data, histQ.isError, histQ.error, revealedVal, pTagKey, pTagVal, busy, activeRegion]);

  if (view === "run-command") {
    const insts = q.data?.instances ?? [];
    return (
      <SpaceBetween size="l">
        <Container
          header={
            <Header
              variant="h1"
              info={<AwsInfoLink service="ssm" view="run-command" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button onClick={() => setDocModalOpen(true)}>Create document</Button>
                  <Button iconName="refresh" onClick={() => { void cmdsQ.refetch(); void docsQ.refetch(); }} />
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="ssm" size="md" /><span>Run Command (AWS-RunShellScript)</span></span>
            </Header>
          }
        >
          <SpaceBetween size="m">
            <FormField label="Command document">
              <Select
                selectedOption={{ value: selectedDoc, label: selectedDoc }}
                onChange={({ detail }) => setSelectedDoc(detail.selectedOption.value || "AWS-RunShellScript")}
                options={(docsQ.data?.DocumentIdentifiers ?? [{ Name: "AWS-RunShellScript" }]).map((d) => ({
                  value: d.Name,
                  label: d.Owner && d.Owner !== "Amazon" ? `${d.Name} (custom)` : d.Name,
                }))}
              />
            </FormField>
            <FormField label="Target instances">
              <Multiselect
                selectedOptions={targetInsts.map((id) => ({ value: id, label: id }))}
                onChange={({ detail }) => setTargetInsts(detail.selectedOptions.map((o) => o.value || ""))}
                options={insts.map((i) => ({ value: i.id, label: `${i.id} (${i.state} · ${i.ssm_ready ? "SSM Online" : i.ssm_reason})` }))}
                placeholder="Select one or more EC2 instances"
              />
            </FormField>
            <FormField label="Shell commands">
              <Textarea rows={4} className="aws-code-editor" value={scriptText} onChange={({ detail }) => setScriptText(detail.value)} />
            </FormField>
            <FormField label="Comment (optional)">
              <Input value={cmdComment} onChange={({ detail }) => setCmdComment(detail.value)} placeholder="Health check" />
            </FormField>
            <Button
              variant="primary"
              loading={busy}
              disabled={targetInsts.length === 0 || !scriptText.trim()}
              onClick={() =>
                run("Executed Run Command", () =>
                  awsJson("ssm", "AmazonSSM", "SendCommand", {
                    DocumentName: selectedDoc,
                    InstanceIds: targetInsts,
                    Comment: cmdComment,
                    Parameters: { commands: scriptText.split("\n").filter((l) => l.trim().length > 0) },
                  }, "1.1", activeRegion),
                )
              }
            >
              Run command
            </Button>
          </SpaceBetween>
        </Container>

        {cmdsQ.isError && (
          <Alert type="error" header="Failed to load command history">
            {cmdsQ.error instanceof Error ? cmdsQ.error.message : String(cmdsQ.error)}
          </Alert>
        )}
        <Table<SSMCommandItem>
          {...cmdCol.tableProps}
          stickyHeader={false}
          header={<Header variant="h2" counter={cmdCol.headerCounter}>Command history</Header>}
        />
        <Modal
          visible={docModalOpen}
          onDismiss={() => setDocModalOpen(false)}
          header="Create SSM command document"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button onClick={() => setDocModalOpen(false)}>Cancel</Button>
                <Button
                  variant="primary"
                  loading={busy}
                  disabled={!newDocName.trim() || !newDocScript.trim()}
                  onClick={() =>
                    void run(`Created document ${newDocName.trim()}`, async () => {
                      const content = JSON.stringify({
                        schemaVersion: "2.2",
                        mainSteps: [
                          {
                            action: "aws:runShellScript",
                            name: "runScript",
                            inputs: { runCommand: newDocScript.split("\n").filter((l) => l.trim()) },
                          },
                        ],
                      });
                      await awsJson("ssm", "AmazonSSM", "CreateDocument", { Name: newDocName.trim(), Content: content, DocumentType: "Command", DocumentFormat: "JSON" }, "1.1", activeRegion);
                      setSelectedDoc(newDocName.trim());
                      setNewDocName("");
                      setDocModalOpen(false);
                      await docsQ.refetch();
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
            <FormField label="Document name">
              <Input value={newDocName} onChange={({ detail }) => setNewDocName(detail.value)} placeholder="AppHealthCheck" />
            </FormField>
            <FormField label="Shell script steps (one per line)">
              <Textarea rows={4} className="aws-code-editor" value={newDocScript} onChange={({ detail }) => setNewDocScript(detail.value)} />
            </FormField>
          </SpaceBetween>
        </Modal>
      </SpaceBetween>
    );
  }

  if (view === "parameter-store") {
    if (createOpen) {
      return (
        <AwsCreatePage
          title="Create parameter"
          description="Store hierarchical configuration data and encrypted secrets in Parameter Store."
          service="ssm"
          view="parameter-store"
          iconId="ssm"
          submitLabel="Create parameter"
          loading={busy}
          submitDisabled={!pName.trim()}
          onCancel={() => setCreateOpen(false)}
          onSubmit={() =>
            void run("Saved parameter", async () => {
              await awsJson("ssm", "AmazonSSM", "PutParameter", { Name: pName.trim(), Type: pType, Value: pVal, Overwrite: true }, "1.1", activeRegion);
              setCreateOpen(false);
            })
          }
        >
          <Container header={<Header variant="h2">Parameter details</Header>}>
            <SpaceBetween size="m">
              <FormField label="Name" description="e.g. /app/prod/db-url">
                <Input value={pName} onChange={({ detail }) => setPName(detail.value)} />
              </FormField>
              <FormField label="Type">
                <Tiles
                  value={pType}
                  onChange={({ detail }) => setPType(detail.value || "String")}
                  columns={3}
                  items={[
                    { value: "String", label: "String", description: "Plain text value." },
                    { value: "StringList", label: "StringList", description: "Comma-separated values." },
                    { value: "SecureString", label: "SecureString", description: "Encrypted with AWS KMS." },
                  ]}
                />
              </FormField>
              <FormField label="Value">
                <Textarea rows={4} value={pVal} onChange={({ detail }) => setPVal(detail.value)} />
              </FormField>
            </SpaceBetween>
          </Container>
        </AwsCreatePage>
      );
    }
    return (
      <SpaceBetween size="l">
        <Table<ParamRow>
          {...paramCol.tableProps}
          stickyHeader={false}
          onSelectionChange={({ detail }) => {
            setRevealedVal(null);
            paramCol.setSelectedItems(detail.selectedItems);
          }}
          header={
            <Header
              variant="h1"
              counter={paramCol.headerCounter}
              info={<AwsInfoLink service="ssm" view="parameter-store" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <div style={{ minWidth: 230 }}>
                    <Input value={pathPrefix} onChange={({ detail }) => setPathPrefix(detail.value)} placeholder="Path prefix (e.g. /app/prod)" />
                  </div>
                  <Button iconName="refresh" onClick={() => q.refetch()} />
                  <ButtonDropdown
                    disabled={paramCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") setDeleteParamsModal([...paramCol.selectedItems]);
                    }}
                    items={[{ id: "delete", text: paramCol.selectedItems.length > 1 ? `Delete (${paramCol.selectedItems.length})` : "Delete" }]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => setCreateOpen(true)}>Create parameter</Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="ssm" size="md" /><span>Parameter Store</span></span>
            </Header>
          }
        />
        <AwsConfirmDeleteModal
          visible={deleteParamsModal !== null}
          title={`Delete parameter${(deleteParamsModal?.length ?? 0) === 1 ? "" : "s"}`}
          resourceType="parameter"
          resourceNames={(deleteParamsModal ?? []).map((p) => p.Name || "")}
          confirmWord={(deleteParamsModal?.length ?? 0) === 1 ? deleteParamsModal![0].Name || "delete" : "delete"}
          loading={busy}
          onDismiss={() => setDeleteParamsModal(null)}
          onConfirm={async () => {
            const items = deleteParamsModal ?? [];
            if (items.length === 0) return;
            await run(`Deleted ${items.length} parameter(s)`, async () => {
              for (const p of items) {
                if (p.Name) await awsJson("ssm", "AmazonSSM", "DeleteParameter", { Name: p.Name }, "1.1", activeRegion);
              }
              paramCol.setSelectedItems([]);
              setRevealedVal(null);
              setDeleteParamsModal(null);
            });
          }}
        />
      </SpaceBetween>
    );
  }

  return (
    <Table<SSMInstanceRow>
      {...instCol.tableProps}
      stickyHeader={false}
      header={
        <Header
          variant="h1"
          counter={instCol.headerCounter}
          info={<AwsInfoLink service="ssm" view="session-manager" />}
          actions={<Button iconName="refresh" onClick={() => q.refetch()}>Refresh</Button>}
        >
          <span className="aws-page-title-wrap"><ServiceIcon id="ssm" size="md" /><span>Session Manager</span></span>
        </Header>
      }
    />
  );
}
