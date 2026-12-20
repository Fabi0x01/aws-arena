import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import Multiselect from "@cloudscape-design/components/multiselect";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import { apiGet, fetchOpsOverview } from "../api";
import {
  colorBackgroundCellShaded,
  colorBorderDividerDefault,
  colorTextBodyDefault,
} from "@cloudscape-design/design-tokens";
import { awsJson } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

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
  const q = useQuery({ queryKey: ["ops", activeRegion], queryFn: () => fetchOpsOverview("", "", activeRegion) });
  const cmdsQ = useQuery({
    queryKey: ["ssm-commands", activeRegion],
    queryFn: () => apiGet<{ commands: SSMCommandItem[] }>(`/api/console/ssm/commands?region=${encodeURIComponent(activeRegion)}`),
    enabled: view === "run-command",
  });

  const [pathPrefix, setPathPrefix] = useState("");
  const [selectedParam, setSelectedParam] = useState<string | null>(null);
  const [revealedVal, setRevealedVal] = useState<string | null>(null);
  const [pTagKey, setPTagKey] = useState("");
  const [pTagVal, setPTagVal] = useState("");
  const [createOpen, setCreateOpen] = useState(false);
  const [pName, setPName] = useState("/app/param");
  const [pType, setPType] = useState("String");
  const [pVal, setPVal] = useState("");
  const [targetInsts, setTargetInsts] = useState<string[]>([]);
  const [scriptText, setScriptText] = useState("uname -a\nuptime");
  const [cmdComment, setCmdComment] = useState("");
  const [busy, setBusy] = useState(false);
  const activeParamRef = useRef<string>("");

  const histQ = useQuery({
    queryKey: ["ssm-param-hist", activeRegion, selectedParam],
    queryFn: () =>
      apiGet<ParamHistResp>(
        `/api/console/ssm/parameter/history?name=${encodeURIComponent(selectedParam!)}&region=${encodeURIComponent(activeRegion)}`,
      ),
    enabled: view === "parameter-store" && Boolean(selectedParam),
  });

  const filteredParams = (q.data?.parameters ?? []).filter((p) =>
    pathPrefix.trim() ? (p.Name || "").startsWith(pathPrefix.trim()) : true,
  );
  const paramCol = useResourceCollection({
    items: filteredParams,
    filterText: (p) => `${p.Name || ""} ${p.Type || ""}`,
    resetKey: `${activeRegion}-${pathPrefix}`,
  });
  const instCol = useResourceCollection({
    items: q.data?.instances ?? [],
    filterText: (i) => `${i.id} ${i.state} ${i.private_ip} ${i.ssm_reason || ""}`,
    resetKey: activeRegion,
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
    setSelectedParam(null);
    setRevealedVal(null);
    setTargetInsts([]);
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
    const commands = cmdsQ.data?.commands ?? [];
    return (
      <SpaceBetween size="l">
        <Container
          header={
            <Header variant="h1" actions={<Button iconName="refresh" onClick={() => cmdsQ.refetch()} />}>
              <span className="aws-page-title-wrap"><ServiceIcon id="ssm" size="md" /><span>Run Command (AWS-RunShellScript)</span></span>
            </Header>
          }
        >
          <SpaceBetween size="m">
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
                    DocumentName: "AWS-RunShellScript",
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
        <Table
          loading={cmdsQ.isLoading}
          header={<Header variant="h2">Command history ({commands.length})</Header>}
          items={commands}
          columnDefinitions={[
            { id: "id", header: "Command ID", cell: (c) => <span className="aws-mono">{c.CommandId}</span> },
            { id: "st", header: "Status", cell: (c) => <StatusIndicator type={c.Status === "Success" ? "success" : "error"}>{c.Status}</StatusIndicator> },
            { id: "insts", header: "Instances", cell: (c) => c.InstanceIds.join(", ") },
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
          ]}
          empty={<Box textAlign="center">No commands executed yet.</Box>}
        />
      </SpaceBetween>
    );
  }

  if (view === "parameter-store") {
    return (
      <SpaceBetween size="l">
        <Table
          loading={q.isLoading}
          selectionType="single"
          selectedItems={filteredParams.filter((p) => p.Name === selectedParam)}
          onSelectionChange={({ detail }) => { setRevealedVal(null); setSelectedParam(detail.selectedItems[0]?.Name || null); }}
          trackBy="Name"
          header={
            <Header
              variant="h1"
              counter={`(${paramCol.filteredItems.length}/${filteredParams.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <div style={{ minWidth: 230 }}>
                    <Input value={pathPrefix} onChange={({ detail }) => setPathPrefix(detail.value)} placeholder="Path prefix (e.g. /app/prod)" />
                  </div>
                  <Button iconName="refresh" onClick={() => q.refetch()} />
                  <Button disabled={!selectedParam} onClick={() => selectedParam && run("Deleted parameter", async () => { await awsJson("ssm", "AmazonSSM", "DeleteParameter", { Name: selectedParam }, "1.1", activeRegion); setSelectedParam(null); setRevealedVal(null); })}>Delete</Button>
                  <Button variant="primary" onClick={() => setCreateOpen(true)}>Create parameter</Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="ssm" size="md" /><span>Parameter Store</span></span>
            </Header>
          }
          filter={paramCol.filterControl("Filter parameters")}
          pagination={paramCol.paginationControl()}
          preferences={paramCol.preferencesControl()}
          items={paramCol.pageItems}
          columnDefinitions={[
            { id: "name", header: "Name", cell: (p) => <ResourceLabel type="parameter"><Link onFollow={() => { setRevealedVal(null); setSelectedParam(p.Name || null); }}><span className="aws-mono">{p.Name}</span></Link></ResourceLabel> },
            { id: "type", header: "Type", cell: (p) => p.Type || "String" },
          ]}
          empty={<Box textAlign="center">No parameters yet.</Box>}
        />
        <Modal
          visible={createOpen}
          onDismiss={() => setCreateOpen(false)}
          header="Create parameter"
          footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setCreateOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => run("Saved parameter", async () => { await awsJson("ssm", "AmazonSSM", "PutParameter", { Name: pName.trim(), Type: pType, Value: pVal, Overwrite: true }, "1.1", activeRegion); setCreateOpen(false); })}>Create parameter</Button></SpaceBetween></Box>}
        >
          <SpaceBetween size="m">
            <FormField label="Name"><Input value={pName} onChange={({ detail }) => setPName(detail.value)} /></FormField>
            <FormField label="Type"><Select selectedOption={{ value: pType, label: pType }} onChange={({ detail }) => setPType(detail.selectedOption.value || "String")} options={[{ value: "String", label: "String" }, { value: "SecureString", label: "SecureString" }, { value: "StringList", label: "StringList" }]} /></FormField>
            <FormField label="Value"><Textarea rows={3} value={pVal} onChange={({ detail }) => setPVal(detail.value)} /></FormField>
          </SpaceBetween>
        </Modal>
      </SpaceBetween>
    );
  }

  return (
    <Table
      loading={q.isLoading}
      header={<Header variant="h1" counter={`(${instCol.filteredItems.length}/${(q.data?.instances ?? []).length})`} actions={<Button iconName="refresh" onClick={() => q.refetch()}>Refresh</Button>}><span className="aws-page-title-wrap"><ServiceIcon id="ssm" size="md" /><span>Session Manager</span></span></Header>}
      filter={instCol.filterControl("Filter instances")}
      pagination={instCol.paginationControl()}
      preferences={instCol.preferencesControl()}
      items={instCol.pageItems}
      columnDefinitions={[
        { id: "id", header: "Instance ID", cell: (i) => <ResourceLabel type="instance"><span className="aws-mono">{i.id}</span></ResourceLabel> },
        { id: "st", header: "State", cell: (i) => <StatusIndicator type={i.state === "running" ? "success" : "stopped"}>{i.state}</StatusIndicator> },
        { id: "ip", header: "Private IP", cell: (i) => <span className="aws-mono">{i.private_ip}</span> },
        { id: "ssm", header: "SSM Agent Readiness", cell: (i) => <StatusIndicator type={i.ssm_ready ? "success" : "warning"}>{i.ssm_ready ? "Online" : i.ssm_reason}</StatusIndicator> },
        {
          id: "conn",
          header: "Session",
          cell: (i) => (
            <Button disabled={!i.ssm_ready} onClick={() => onOpenShell({ path: `/ws/terminal/ssm/${i.id}`, title: `SSM Session: ${i.id}` })}>
              Start session
            </Button>
          ),
        },
      ]}
      empty={<Box textAlign="center">No EC2 instances launched yet.</Box>}
    />
  );
}
