import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { AwsCopyableValue, AwsCreatePage, AwsInfoLink, useAwsCollection, type AwsColumnDef } from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface Accelerator { AcceleratorArn?: string; Name?: string; Status?: string; DnsName?: string; Enabled?: boolean; }
interface Listener { ListenerArn?: string; Protocol?: string; PortRanges?: Array<{ FromPort?: number; ToPort?: number }>; }

export function GlobalAcceleratorPage() {
  useLayoutContentType("table");
  const { route } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "listeners" ? "listeners" : "accelerators";

  const accQ = useQuery({
    queryKey: ["ga", "accelerators"],
    queryFn: () => awsJson<{ Accelerators?: Accelerator[] }>("globalaccelerator", "GlobalAccelerator_V20180706", "ListAccelerators", {}, "1.1", "us-west-2"),
  });
  const accelerators = useMemo(() => accQ.data?.Accelerators ?? [], [accQ.data?.Accelerators]);
  const [selectedAccArn, setSelectedAccArn] = useState("");
  const effAccArn = selectedAccArn || accelerators[0]?.AcceleratorArn || "";

  const lisQ = useQuery({
    queryKey: ["ga", "listeners", effAccArn],
    queryFn: () => awsJson<{ Listeners?: Listener[] }>("globalaccelerator", "GlobalAccelerator_V20180706", "ListListeners", { AcceleratorArn: effAccArn }, "1.1", "us-west-2"),
    enabled: view === "listeners" && !!effAccArn,
  });
  const listeners = useMemo(() => lisQ.data?.Listeners ?? [], [lisQ.data?.Listeners]);

  const accCols = useMemo<AwsColumnDef<Accelerator>[]>(() => [
    { id: "name", header: "Name", alwaysVisible: true, sortValue: (r) => r.Name || "", cell: (r) => r.Name || "—" },
    { id: "status", header: "Status", cell: (r) => <StatusIndicator type="success">{r.Status || "DEPLOYED"}</StatusIndicator> },
    { id: "dns", header: "DNS name", cell: (r) => <AwsCopyableValue value={r.DnsName} copyLabel="DNS" /> },
    { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.AcceleratorArn} copyLabel="ARN" /> },
  ], []);
  const lisCols = useMemo<AwsColumnDef<Listener>[]>(() => [
    { id: "proto", header: "Protocol", alwaysVisible: true, cell: (r) => r.Protocol || "TCP" },
    { id: "ports", header: "Ports", cell: (r) => (r.PortRanges ?? []).map((p) => `${p.FromPort}-${p.ToPort}`).join(", ") || "—" },
    { id: "arn", header: "Listener ARN", cell: (r) => <AwsCopyableValue value={r.ListenerArn} copyLabel="ARN" /> },
  ], []);

  const accCol = useAwsCollection({ items: accelerators, columnDefinitions: accCols, trackBy: (r) => r.AcceleratorArn || "", storageKey: "ga.acc", selectionType: "single", emptyTitle: "No accelerators" });
  const lisCol = useAwsCollection({ items: listeners, columnDefinitions: lisCols, trackBy: (r) => r.ListenerArn || "", storageKey: "ga.lis", emptyTitle: "No listeners" });

  const [createOpen, setCreateOpen] = useState(false);
  const [nameInput, setNameInput] = useState("");
  const [portInput, setPortInput] = useState("443");
  const [busy, setBusy] = useState(false);
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const handleCreate = async () => {
    setBusy(true);
    try {
      if (view === "accelerators") {
        const res = await awsJson<{ Accelerator?: Accelerator }>("globalaccelerator", "GlobalAccelerator_V20180706", "CreateAccelerator", { Name: nameInput.trim(), IdempotencyToken: `tok-${Date.now()}`, Enabled: true }, "1.1", "us-west-2");
        if (res.Accelerator?.AcceleratorArn) setSelectedAccArn(res.Accelerator.AcceleratorArn);
        await qc.invalidateQueries({ queryKey: ["ga", "accelerators"] });
      } else if (effAccArn) {
        const p = Number(portInput) || 443;
        await awsJson("globalaccelerator", "GlobalAccelerator_V20180706", "CreateListener", { AcceleratorArn: effAccArn, Protocol: "TCP", PortRanges: [{ FromPort: p, ToPort: p }], IdempotencyToken: `lis-${Date.now()}` }, "1.1", "us-west-2");
        await qc.invalidateQueries({ queryKey: ["ga", "listeners"] });
      }
      notifySuccess("Created");
      setCreateOpen(false);
      setNameInput("");
    } catch (e) {
      notifyError("Create failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async () => {
    const arn = accCol.selectedItems[0]?.AcceleratorArn;
    if (!arn) return;
    try {
      await awsJson("globalaccelerator", "GlobalAccelerator_V20180706", "DeleteAccelerator", { AcceleratorArn: arn }, "1.1", "us-west-2");
      notifySuccess("Deleted accelerator");
      await qc.invalidateQueries({ queryKey: ["ga", "accelerators"] });
    } catch (e) {
      notifyError("Delete failed", errMsg(e));
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title={view === "accelerators" ? "Create accelerator" : "Create listener"}
        description="Global Accelerator runs as a global service in us-west-2."
        breadcrumbs={[{ text: "Global Accelerator", href: "#globalaccelerator/accelerators" }, { text: view, href: `#globalaccelerator/${view}` }, { text: "Create", href: `#globalaccelerator/${view}` }]}
        submitText="Create"
        submitting={busy}
        disableSubmit={view === "accelerators" ? !nameInput.trim() : !effAccArn}
        onCancel={() => setCreateOpen(false)}
        onSubmit={handleCreate}
      >
        <Container header={<Header variant="h2">Configuration</Header>}>
          {view === "accelerators" ? (
            <FormField label="Accelerator name"><Input value={nameInput} onChange={({ detail }) => setNameInput(detail.value)} placeholder="edge-accelerator" /></FormField>
          ) : (
            <FormField label="TCP port"><Input value={portInput} onChange={({ detail }) => setPortInput(detail.value)} /></FormField>
          )}
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        info={<AwsInfoLink service="globalaccelerator" view={view} />}
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            {view === "accelerators" && <Button disabled={accCol.selectedItems.length === 0} onClick={handleDelete}>Delete</Button>}
            <Button variant="primary" onClick={() => setCreateOpen(true)}>{view === "accelerators" ? "Create accelerator" : "Add listener"}</Button>
          </SpaceBetween>
        }
      >
        <SpaceBetween direction="horizontal" size="xs" alignItems="center">
          <ServiceIcon id="globalaccelerator" size="md" />
          <span>AWS Global Accelerator</span>
        </SpaceBetween>
      </Header>
      {accQ.error && <AccessDeniedAlert error={accQ.error} />}
      {view === "accelerators" && <Table {...accCol.tableProps} header={<Header variant="h2" counter={`(${accelerators.length})`}>Accelerators</Header>} loading={accQ.isLoading} />}
      {view === "listeners" && (
        <SpaceBetween size="m">
          <Container><FormField label="Accelerator ARN"><Input value={effAccArn} onChange={({ detail }) => setSelectedAccArn(detail.value)} /></FormField></Container>
          <Table {...lisCol.tableProps} header={<Header variant="h2" counter={`(${listeners.length})`}>Listeners</Header>} loading={lisQ.isLoading} />
        </SpaceBetween>
      )}
    </SpaceBetween>
  );
}
