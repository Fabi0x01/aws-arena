import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { AwsCopyableValue, AwsCreatePage, AwsInfoLink, useAwsCollection, type AwsColumnDef } from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface Accelerator { AcceleratorArn?: string; Name?: string; Status?: string; DnsName?: string; Enabled?: boolean; IpSets?: Array<{ IpAddresses?: string[] }>; }
interface Listener { ListenerArn?: string; Protocol?: string; ClientAffinity?: string; PortRanges?: Array<{ FromPort?: number; ToPort?: number }>; }
interface EndpointGroup { EndpointGroupArn?: string; EndpointGroupRegion?: string; TrafficDialPercentage?: number; EndpointConfigurations?: Array<{ EndpointId: string; Weight: number }>; }

export function GlobalAcceleratorPage() {
  useLayoutContentType("table");
  const { route, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "listeners" ? "listeners" : "accelerators";

  const accQ = useQuery({ queryKey: ["ga", "accelerators"], queryFn: () => awsJson<{ Accelerators?: Accelerator[] }>("globalaccelerator", "GlobalAccelerator_V20180706", "ListAccelerators", {}, "1.1", "us-west-2") });
  const accelerators = useMemo(() => accQ.data?.Accelerators ?? [], [accQ.data?.Accelerators]);
  const [selectedAccArn, setSelectedAccArn] = useState("");
  const effAccArn = selectedAccArn || accelerators[0]?.AcceleratorArn || "";

  const lisQ = useQuery({ queryKey: ["ga", "listeners", effAccArn], queryFn: () => awsJson<{ Listeners?: Listener[] }>("globalaccelerator", "GlobalAccelerator_V20180706", "ListListeners", { AcceleratorArn: effAccArn }, "1.1", "us-west-2"), enabled: !!effAccArn });
  const listeners = useMemo(() => lisQ.data?.Listeners ?? [], [lisQ.data?.Listeners]);
  const [selectedLisArn, setSelectedLisArn] = useState("");
  const effLisArn = selectedLisArn || listeners[0]?.ListenerArn || "";

  const egQ = useQuery({ queryKey: ["ga", "epgroups", effLisArn], queryFn: () => awsJson<{ EndpointGroups?: EndpointGroup[] }>("globalaccelerator", "GlobalAccelerator_V20180706", "ListEndpointGroups", { ListenerArn: effLisArn }, "1.1", "us-west-2"), enabled: view === "listeners" && !!effLisArn });
  const epGroups = useMemo(() => egQ.data?.EndpointGroups ?? [], [egQ.data?.EndpointGroups]);

  const accCols = useMemo<AwsColumnDef<Accelerator>[]>(() => [
    { id: "name", header: "Name", alwaysVisible: true, cell: (r) => r.Name || "—" },
    { id: "status", header: "Status", cell: (r) => <StatusIndicator type={r.Enabled !== false ? "success" : "stopped"}>{r.Enabled !== false ? r.Status || "DEPLOYED" : "DISABLED"}</StatusIndicator> },
    { id: "ips", header: "Static IPs", cell: (r) => (r.IpSets?.[0]?.IpAddresses ?? []).join(", ") || "—" },
    { id: "dns", header: "DNS name", cell: (r) => <AwsCopyableValue value={r.DnsName} copyLabel="DNS" /> },
  ], []);
  const lisCols = useMemo<AwsColumnDef<Listener>[]>(() => [
    { id: "proto", header: "Protocol", alwaysVisible: true, cell: (r) => r.Protocol || "TCP" },
    { id: "ports", header: "Ports", cell: (r) => (r.PortRanges ?? []).map((p) => `${p.FromPort}-${p.ToPort}`).join(", ") || "—" },
    { id: "affinity", header: "Client affinity", cell: (r) => r.ClientAffinity || "NONE" },
    { id: "arn", header: "Listener ARN", cell: (r) => <AwsCopyableValue value={r.ListenerArn} copyLabel="ARN" /> },
  ], []);

  const accCol = useAwsCollection({ items: accelerators, columnDefinitions: accCols, trackBy: (r) => r.AcceleratorArn || "", storageKey: "ga.acc", selectionType: "single", emptyTitle: "No accelerators" });
  const lisCol = useAwsCollection({ items: listeners, columnDefinitions: lisCols, trackBy: (r) => r.ListenerArn || "", storageKey: "ga.lis", selectionType: "single", emptyTitle: "No listeners" });

  useEffect(() => {
    if (view === "accelerators" && accCol.selectedItems[0]) {
      const a = accCol.selectedItems[0];
      setSplitPanel({
        header: `Accelerator: ${a.Name}`,
        content: (
          <KeyValuePairs columns={2} items={[
            { label: "DNS name (live proxy)", value: <AwsCopyableValue value={a.DnsName} copyLabel="DNS" /> },
            { label: "Static IPs", value: (a.IpSets?.[0]?.IpAddresses ?? []).join(", ") || "—" },
            { label: "Status", value: a.Enabled !== false ? "DEPLOYED" : "DISABLED" },
            { label: "ARN", value: <AwsCopyableValue value={a.AcceleratorArn} copyLabel="ARN" /> },
          ]} />
        ),
      });
    } else {
      clearSplitPanel();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, accCol.selectedItems]);

  const [createMode, setCreateMode] = useState<"none" | "acc" | "lis" | "eg">("none");
  const [nameInput, setNameInput] = useState("");
  const [portInput, setPortInput] = useState("80");
  const [affinity, setAffinity] = useState("NONE");
  const [egRegion, setEgRegion] = useState("us-east-1");
  const [egDial, setEgDial] = useState("100");
  const [egEndpoint, setEgEndpoint] = useState("http://127.0.0.1:8080");
  const [egWeight, setEgWeight] = useState("1");
  const [busy, setBusy] = useState(false);
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const handleSubmit = async () => {
    setBusy(true);
    try {
      if (createMode === "acc") {
        const res = await awsJson<{ Accelerator?: Accelerator }>("globalaccelerator", "GlobalAccelerator_V20180706", "CreateAccelerator", { Name: nameInput.trim(), Enabled: true }, "1.1", "us-west-2");
        if (res.Accelerator?.AcceleratorArn) setSelectedAccArn(res.Accelerator.AcceleratorArn);
        await qc.invalidateQueries({ queryKey: ["ga", "accelerators"] });
      } else if (createMode === "lis" && effAccArn) {
        const p = Number(portInput) || 80;
        const res = await awsJson<{ Listener?: Listener }>("globalaccelerator", "GlobalAccelerator_V20180706", "CreateListener", { AcceleratorArn: effAccArn, Protocol: "TCP", ClientAffinity: affinity, PortRanges: [{ FromPort: p, ToPort: p }] }, "1.1", "us-west-2");
        if (res.Listener?.ListenerArn) setSelectedLisArn(res.Listener.ListenerArn);
        await qc.invalidateQueries({ queryKey: ["ga", "listeners"] });
      } else if (createMode === "eg" && effLisArn) {
        await awsJson("globalaccelerator", "GlobalAccelerator_V20180706", "CreateEndpointGroup", {
          ListenerArn: effLisArn,
          EndpointGroupRegion: egRegion.trim(),
          TrafficDialPercentage: Number(egDial) || 100,
          EndpointConfigurations: [{ EndpointId: egEndpoint.trim(), Weight: Number(egWeight) || 1 }],
        }, "1.1", "us-west-2");
        await qc.invalidateQueries({ queryKey: ["ga", "epgroups"] });
      }
      notifySuccess("Created");
      setCreateMode("none");
      setNameInput("");
    } catch (e) {
      notifyError("Create failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  if (createMode !== "none") {
    return (
      <AwsCreatePage
        title={createMode === "acc" ? "Create accelerator" : createMode === "lis" ? "Create listener" : "Create endpoint group"}
        description="Global Accelerator routes *.ga.ingress.localhost traffic across weighted endpoint groups."
        service="globalaccelerator"
        view={view}
        iconId="globalaccelerator"
        submitLabel="Create"
        loading={busy}
        submitDisabled={createMode === "acc" ? !nameInput.trim() : false}
        onCancel={() => setCreateMode("none")}
        onSubmit={() => void handleSubmit()}
      >
        <Container header={<Header variant="h2">Configuration</Header>}>
          <SpaceBetween size="m">
            {createMode === "acc" && <FormField label="Accelerator name"><Input value={nameInput} onChange={({ detail }) => setNameInput(detail.value)} placeholder="edge-accelerator" /></FormField>}
            {createMode === "lis" && (
              <>
                <FormField label="TCP port"><Input value={portInput} onChange={({ detail }) => setPortInput(detail.value)} /></FormField>
                <FormField label="Client affinity"><Select selectedOption={{ label: affinity, value: affinity }} onChange={({ detail }) => setAffinity(detail.selectedOption.value || "NONE")} options={[{ label: "NONE", value: "NONE" }, { label: "SOURCE_IP", value: "SOURCE_IP" }]} /></FormField>
              </>
            )}
            {createMode === "eg" && (
              <>
                <ColumnLayout columns={2}>
                  <FormField label="Region"><Input value={egRegion} onChange={({ detail }) => setEgRegion(detail.value)} /></FormField>
                  <FormField label="Traffic dial %"><Input type="number" value={egDial} onChange={({ detail }) => setEgDial(detail.value)} /></FormField>
                </ColumnLayout>
                <ColumnLayout columns={2}>
                  <FormField label="Endpoint URL or ARN"><Input value={egEndpoint} onChange={({ detail }) => setEgEndpoint(detail.value)} placeholder="http://127.0.0.1:8080" /></FormField>
                  <FormField label="Weight"><Input type="number" value={egWeight} onChange={({ detail }) => setEgWeight(detail.value)} /></FormField>
                </ColumnLayout>
              </>
            )}
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  const accOpts = accelerators.map((a) => ({ label: `${a.Name} (${a.DnsName})`, value: a.AcceleratorArn || "" }));

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        info={<AwsInfoLink service="globalaccelerator" view={view} />}
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            {view === "accelerators" && accCol.selectedItems[0] && (
              <>
                <Button onClick={async () => {
                  const a = accCol.selectedItems[0];
                  await awsJson("globalaccelerator", "GlobalAccelerator_V20180706", "UpdateAccelerator", { AcceleratorArn: a.AcceleratorArn, Enabled: a.Enabled === false }, "1.1", "us-west-2");
                  await qc.invalidateQueries({ queryKey: ["ga", "accelerators"] });
                }}>{accCol.selectedItems[0].Enabled === false ? "Enable" : "Disable"}</Button>
                <Button onClick={async () => {
                  await awsJson("globalaccelerator", "GlobalAccelerator_V20180706", "DeleteAccelerator", { AcceleratorArn: accCol.selectedItems[0].AcceleratorArn }, "1.1", "us-west-2");
                  await qc.invalidateQueries({ queryKey: ["ga", "accelerators"] });
                }}>Delete</Button>
              </>
            )}
            <Button variant="primary" onClick={() => setCreateMode(view === "accelerators" ? "acc" : "lis")}>{view === "accelerators" ? "Create accelerator" : "Add listener"}</Button>
          </SpaceBetween>
        }
      >
        <SpaceBetween direction="horizontal" size="xs" alignItems="center"><ServiceIcon id="globalaccelerator" size="md" /><span>AWS Global Accelerator</span></SpaceBetween>
      </Header>
      {accQ.error && <AccessDeniedAlert error={accQ.error} />}
      {view === "accelerators" && <Table {...accCol.tableProps} header={<Header variant="h2" counter={`(${accelerators.length})`}>Accelerators</Header>} loading={accQ.isLoading} />}
      {view === "listeners" && (
        <SpaceBetween size="m">
          <Container><FormField label="Accelerator"><Select selectedOption={accOpts.find((o) => o.value === effAccArn) ?? null} onChange={({ detail }) => setSelectedAccArn(detail.selectedOption.value || "")} options={accOpts} placeholder="Select accelerator" /></FormField></Container>
          <Table {...lisCol.tableProps} header={<Header variant="h2" counter={`(${listeners.length})`}>Listeners</Header>} loading={lisQ.isLoading} />
          <Table
            items={epGroups}
            loading={egQ.isLoading}
            header={<Header variant="h2" counter={`(${epGroups.length})`} actions={<Button disabled={!effLisArn} onClick={() => setCreateMode("eg")}>Add endpoint group</Button>}>Endpoint groups</Header>}
            columnDefinitions={[
              { id: "reg", header: "Region", cell: (e) => e.EndpointGroupRegion || "—" },
              { id: "dial", header: "Traffic dial %", cell: (e) => String(e.TrafficDialPercentage ?? 100) },
              { id: "eps", header: "Endpoints", cell: (e) => (e.EndpointConfigurations ?? []).map((c) => `${c.EndpointId} (w=${c.Weight})`).join(", ") || "—" },
            ]}
            empty={<Box color="text-body-secondary">No endpoint groups for this listener.</Box>}
          />
        </SpaceBetween>
      )}
    </SpaceBetween>
  );
}
