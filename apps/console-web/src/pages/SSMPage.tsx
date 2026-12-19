import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import { fetchOpsOverview } from "../api";
import { awsJson } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

export function SSMPage({ onOpenShell }: { onOpenShell: (target: { path: string; title: string }) => void }) {
  const { route, activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "parameter-store" ? "parameter-store" : "session-manager";
  const q = useQuery({ queryKey: ["ops", activeRegion], queryFn: () => fetchOpsOverview("", "", activeRegion) });
  const paramCol = useResourceCollection({
    items: q.data?.parameters ?? [],
    filterText: (p) => `${p.Name || ""} ${p.Type || ""}`,
  });
  const instCol = useResourceCollection({
    items: q.data?.instances ?? [],
    filterText: (i) => `${i.id} ${i.state} ${i.private_ip} ${i.ssm_reason || ""}`,
  });

  const [selectedParam, setSelectedParam] = useState<string | null>(null);
  const [revealedVal, setRevealedVal] = useState<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [pName, setPName] = useState("/app/param");
  const [pType, setPType] = useState("String");
  const [pVal, setPVal] = useState("");
  const [busy, setBusy] = useState(false);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try { await fn(); notifySuccess(label); qc.invalidateQueries({ queryKey: ["ops"] }); }
    catch (e) { notifyError(`${label} failed`, e instanceof Error ? e.message : String(e)); }
    finally { setBusy(false); }
  };

  if (view === "parameter-store") {
    const params = q.data?.parameters ?? [];
    return (
      <SpaceBetween size="l">
        <Table
          loading={q.isLoading}
          selectionType="single"
          selectedItems={params.filter((p) => p.Name === selectedParam)}
          onSelectionChange={({ detail }) => { setRevealedVal(null); setSelectedParam(detail.selectedItems[0]?.Name || null); }}
          trackBy="Name"
          header={
            <Header
              variant="h1"
              counter={`(${paramCol.filteredItems.length}/${params.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => q.refetch()} />
                  <Button
                    disabled={!selectedParam}
                    onClick={async () => {
                      if (!selectedParam) return;
                      try {
                        const res = await awsJson<{ Parameter?: { Value?: string } }>("ssm", "AmazonSSM", "GetParameter", { Name: selectedParam, WithDecryption: true }, "1.1", activeRegion);
                        setRevealedVal(res.Parameter?.Value ?? "");
                        notifySuccess(`Loaded ${selectedParam}`);
                      } catch (e) {
                        notifyError("GetParameter failed", e instanceof Error ? e.message : String(e));
                      }
                    }}
                  >
                    Reveal value
                  </Button>
                  <Button disabled={!selectedParam} onClick={() => selectedParam && run("Deleted parameter", () => awsJson("ssm", "AmazonSSM", "DeleteParameter", { Name: selectedParam }, "1.1", activeRegion))}>Delete</Button>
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
            { id: "name", header: "Name", cell: (p) => <ResourceLabel type="parameter"><span className="aws-mono">{p.Name}</span></ResourceLabel> },
            { id: "type", header: "Type", cell: (p) => p.Type || "String" },
          ]}
          empty={<Box textAlign="center">No parameters yet.</Box>}
        />
        {revealedVal !== null && (
          <Box>
            Value for <strong>{selectedParam}</strong>: <span className="aws-mono">{revealedVal}</span>
          </Box>
        )}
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
