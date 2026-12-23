import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
  type AwsPropertyFilterDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";

interface Accelerator {
  AcceleratorArn?: string;
  Name?: string;
  Status?: string;
  DnsName?: string;
  Enabled?: boolean;
  IpSets?: Array<{ IpAddresses?: string[] }>;
}
interface Listener {
  ListenerArn?: string;
  Protocol?: string;
  ClientAffinity?: string;
  PortRanges?: Array<{ FromPort?: number; ToPort?: number }>;
}
interface EndpointGroup {
  EndpointGroupArn?: string;
  EndpointGroupRegion?: string;
  TrafficDialPercentage?: number;
  EndpointConfigurations?: Array<{ EndpointId: string; Weight: number }>;
}

function AcceleratorSplitContent({
  accelerator,
  onAddListener,
  onAddEndpointGroup,
}: {
  accelerator: Accelerator;
  onAddListener: (accArn: string) => void;
  onAddEndpointGroup: (accArn: string, listenerArn: string) => void;
}) {
  const [activeTab, setActiveTab] = useState("overview");
  const lisQ = useQuery({
    queryKey: ["ga", "listeners", accelerator.AcceleratorArn],
    queryFn: () =>
      awsJson<{ Listeners?: Listener[] }>(
        "globalaccelerator",
        "GlobalAccelerator_V20180706",
        "ListListeners",
        { AcceleratorArn: accelerator.AcceleratorArn },
        "1.1",
        "us-west-2",
      ),
    enabled: Boolean(accelerator.AcceleratorArn),
  });
  const listeners = useMemo(() => lisQ.data?.Listeners ?? [], [lisQ.data?.Listeners]);
  const [selectedLisArn, setSelectedLisArn] = useState("");
  const effLisArn = selectedLisArn || listeners[0]?.ListenerArn || "";

  const egQ = useQuery({
    queryKey: ["ga", "epgroups", effLisArn],
    queryFn: () =>
      awsJson<{ EndpointGroups?: EndpointGroup[] }>(
        "globalaccelerator",
        "GlobalAccelerator_V20180706",
        "ListEndpointGroups",
        { ListenerArn: effLisArn },
        "1.1",
        "us-west-2",
      ),
    enabled: Boolean(effLisArn) && activeTab === "listeners",
  });
  const epGroups = useMemo(() => egQ.data?.EndpointGroups ?? [], [egQ.data?.EndpointGroups]);

  return (
    <Tabs
      activeTabId={activeTab}
      onChange={({ detail }) => setActiveTab(detail.activeTabId)}
      tabs={[
        {
          id: "overview",
          label: "Overview",
          content: (
            <KeyValuePairs
              columns={2}
              items={[
                { label: "Accelerator ARN", value: <AwsCopyableValue value={accelerator.AcceleratorArn} copyLabel="ARN" /> },
                { label: "DNS name", value: <AwsCopyableValue value={accelerator.DnsName} copyLabel="DNS name" /> },
                {
                  label: "Status",
                  value: (
                    <StatusIndicator type={accelerator.Enabled !== false ? "success" : "stopped"}>
                      {accelerator.Enabled !== false ? accelerator.Status || "DEPLOYED" : "DISABLED"}
                    </StatusIndicator>
                  ),
                },
                { label: "Static IP addresses", value: (accelerator.IpSets?.[0]?.IpAddresses ?? []).join(", ") || "—" },
              ]}
            />
          ),
        },
        {
          id: "listeners",
          label: `Listeners & Endpoint groups (${listeners.length})`,
          content: (
            <SpaceBetween size="m">
              <Table
                variant="embedded"
                loading={lisQ.isLoading}
                items={listeners}
                header={
                  <Header
                    variant="h3"
                    counter={`(${listeners.length})`}
                    actions={
                      accelerator.AcceleratorArn ? (
                        <Button onClick={() => onAddListener(accelerator.AcceleratorArn!)}>Add listener</Button>
                      ) : null
                    }
                  >
                    Listeners
                  </Header>
                }
                columnDefinitions={[
                  { id: "proto", header: "Protocol", cell: (l) => l.Protocol || "TCP" },
                  { id: "ports", header: "Ports", cell: (l) => (l.PortRanges ?? []).map((p) => `${p.FromPort}-${p.ToPort}`).join(", ") || "—" },
                  { id: "affinity", header: "Client affinity", cell: (l) => l.ClientAffinity || "NONE" },
                  {
                    id: "arn",
                    header: "Listener ARN",
                    cell: (l) => (
                      <Link
                        onFollow={(e) => {
                          e.preventDefault();
                          setSelectedLisArn(l.ListenerArn || "");
                        }}
                      >
                        <AwsCopyableValue value={l.ListenerArn} copyLabel="Listener ARN" />
                      </Link>
                    ),
                  },
                ]}
                empty={<Box color="text-body-secondary">No listeners configured for this accelerator.</Box>}
              />
              {effLisArn ? (
                <Table
                  variant="embedded"
                  loading={egQ.isLoading}
                  items={epGroups}
                  header={
                    <Header
                      variant="h3"
                      counter={`(${epGroups.length})`}
                      actions={
                        accelerator.AcceleratorArn ? (
                          <Button onClick={() => onAddEndpointGroup(accelerator.AcceleratorArn!, effLisArn)}>
                            Add endpoint group
                          </Button>
                        ) : null
                      }
                    >
                      Endpoint groups
                    </Header>
                  }
                  columnDefinitions={[
                    { id: "reg", header: "Region", cell: (e) => e.EndpointGroupRegion || "—" },
                    { id: "dial", header: "Traffic dial %", cell: (e) => String(e.TrafficDialPercentage ?? 100) },
                    {
                      id: "eps",
                      header: "Endpoints",
                      cell: (e) =>
                        (e.EndpointConfigurations ?? []).map((c) => `${c.EndpointId} (w=${c.Weight})`).join(", ") || "—",
                    },
                  ]}
                  empty={<Box color="text-body-secondary">No endpoint groups for the selected listener.</Box>}
                />
              ) : null}
            </SpaceBetween>
          ),
        },
      ]}
    />
  );
}

export function GlobalAcceleratorPage() {
  useLayoutContentType("table");
  const { route, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "listeners" ? "listeners" : "accelerators";

  const accQ = useQuery({
    queryKey: ["ga", "accelerators"],
    queryFn: () =>
      awsJson<{ Accelerators?: Accelerator[] }>(
        "globalaccelerator",
        "GlobalAccelerator_V20180706",
        "ListAccelerators",
        {},
        "1.1",
        "us-west-2",
      ),
  });
  const accelerators = useMemo(() => accQ.data?.Accelerators ?? [], [accQ.data?.Accelerators]);
  const [selectedAccArn, setSelectedAccArn] = useState("");
  const effAccArn = selectedAccArn || accelerators[0]?.AcceleratorArn || "";

  const lisQ = useQuery({
    queryKey: ["ga", "listeners", effAccArn],
    queryFn: () =>
      awsJson<{ Listeners?: Listener[] }>(
        "globalaccelerator",
        "GlobalAccelerator_V20180706",
        "ListListeners",
        { AcceleratorArn: effAccArn },
        "1.1",
        "us-west-2",
      ),
    enabled: Boolean(effAccArn) && view === "listeners",
  });
  const listeners = useMemo(() => lisQ.data?.Listeners ?? [], [lisQ.data?.Listeners]);
  const [selectedLisArn, setSelectedLisArn] = useState("");
  const effLisArn = selectedLisArn || listeners[0]?.ListenerArn || "";

  const egQ = useQuery({
    queryKey: ["ga", "epgroups", effLisArn],
    queryFn: () =>
      awsJson<{ EndpointGroups?: EndpointGroup[] }>(
        "globalaccelerator",
        "GlobalAccelerator_V20180706",
        "ListEndpointGroups",
        { ListenerArn: effLisArn },
        "1.1",
        "us-west-2",
      ),
    enabled: view === "listeners" && Boolean(effLisArn),
  });
  const epGroups = useMemo(() => egQ.data?.EndpointGroups ?? [], [egQ.data?.EndpointGroups]);

  const accCols = useMemo<AwsColumnDef<Accelerator>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, sortValue: (r) => r.Name || "", cell: (r) => r.Name || "—" },
      {
        id: "status",
        header: "Status",
        sortValue: (r) => (r.Enabled !== false ? r.Status || "DEPLOYED" : "DISABLED"),
        cell: (r) => (
          <StatusIndicator type={r.Enabled !== false ? "success" : "stopped"}>
            {r.Enabled !== false ? r.Status || "DEPLOYED" : "DISABLED"}
          </StatusIndicator>
        ),
      },
      { id: "ips", header: "Static IP addresses", cell: (r) => (r.IpSets?.[0]?.IpAddresses ?? []).join(", ") || "—" },
      { id: "dns", header: "DNS name", cell: (r) => <AwsCopyableValue value={r.DnsName} copyLabel="DNS name" /> },
      { id: "arn", header: "ARN", defaultVisible: false, cell: (r) => <AwsCopyableValue value={r.AcceleratorArn} copyLabel="ARN" /> },
    ],
    [],
  );
  const accFilters = useMemo<AwsPropertyFilterDef<Accelerator>[]>(
    () => [
      { key: "name", propertyLabel: "Name", getValue: (r) => r.Name },
      { key: "status", propertyLabel: "Status", getValue: (r) => (r.Enabled !== false ? r.Status || "DEPLOYED" : "DISABLED") },
      { key: "dns", propertyLabel: "DNS name", getValue: (r) => r.DnsName },
    ],
    [],
  );

  const lisCols = useMemo<AwsColumnDef<Listener>[]>(
    () => [
      { id: "proto", header: "Protocol", alwaysVisible: true, cell: (r) => r.Protocol || "TCP" },
      { id: "ports", header: "Port ranges", cell: (r) => (r.PortRanges ?? []).map((p) => `${p.FromPort}-${p.ToPort}`).join(", ") || "—" },
      { id: "affinity", header: "Client affinity", cell: (r) => r.ClientAffinity || "NONE" },
      { id: "arn", header: "Listener ARN", cell: (r) => <AwsCopyableValue value={r.ListenerArn} copyLabel="ARN" /> },
    ],
    [],
  );

  const accCol = useAwsCollection({
    items: accelerators,
    columnDefinitions: accCols,
    filteringProperties: accFilters,
    trackBy: (r) => r.AcceleratorArn || "",
    storageKey: "ga.acc",
    selectionType: "single",
    emptyTitle: "No accelerators",
    emptySubtitle: "Create an accelerator to distribute traffic across regional endpoints using static IP addresses.",
  });
  const lisCol = useAwsCollection({
    items: listeners,
    columnDefinitions: lisCols,
    trackBy: (r) => r.ListenerArn || "",
    storageKey: "ga.lis",
    selectionType: "single",
    emptyTitle: "No listeners",
  });

  const [createMode, setCreateMode] = useState<"none" | "acc" | "lis" | "eg">("none");
  const [nameInput, setNameInput] = useState("");
  const [portInput, setPortInput] = useState("80");
  const [protocol, setProtocol] = useState<"TCP" | "UDP">("TCP");
  const [affinity, setAffinity] = useState("NONE");
  const [egRegion, setEgRegion] = useState("us-east-1");
  const [egDial, setEgDial] = useState("100");
  const [egEndpoint, setEgEndpoint] = useState("");
  const [egWeight, setEgWeight] = useState("1");
  const [deleteTarget, setDeleteTarget] = useState<Accelerator | null>(null);
  const [busy, setBusy] = useState(false);
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const selectedAcc = accCol.selectedItems[0];

  useEffect(() => {
    if (view === "accelerators" && selectedAcc) {
      setSplitPanel({
        header: `Accelerator: ${selectedAcc.Name || selectedAcc.AcceleratorArn}`,
        content: (
          <AcceleratorSplitContent
            accelerator={selectedAcc}
            onAddListener={(arn) => {
              setSelectedAccArn(arn);
              setCreateMode("lis");
            }}
            onAddEndpointGroup={(accArn, lisArn) => {
              setSelectedAccArn(accArn);
              setSelectedLisArn(lisArn);
              setCreateMode("eg");
            }}
          />
        ),
      });
    } else {
      clearSplitPanel();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, selectedAcc]);

  useEffect(() => () => clearSplitPanel(), [clearSplitPanel]);

  const handleToggleEnabled = async (acc: Accelerator) => {
    if (!acc.AcceleratorArn) return;
    setBusy(true);
    try {
      await awsJson(
        "globalaccelerator",
        "GlobalAccelerator_V20180706",
        "UpdateAccelerator",
        { AcceleratorArn: acc.AcceleratorArn, Enabled: acc.Enabled === false },
        "1.1",
        "us-west-2",
      );
      notifySuccess(`${acc.Enabled === false ? "Enabled" : "Disabled"} accelerator ${acc.Name || ""}`);
      await qc.invalidateQueries({ queryKey: ["ga", "accelerators"] });
    } catch (e) {
      notifyError("Update accelerator failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async () => {
    if (!deleteTarget?.AcceleratorArn) return;
    setBusy(true);
    try {
      await awsJson(
        "globalaccelerator",
        "GlobalAccelerator_V20180706",
        "DeleteAccelerator",
        { AcceleratorArn: deleteTarget.AcceleratorArn },
        "1.1",
        "us-west-2",
      );
      notifySuccess(`Deleted accelerator ${deleteTarget.Name || ""}`);
      setDeleteTarget(null);
      accCol.setSelectedItems([]);
      clearSplitPanel();
      await qc.invalidateQueries({ queryKey: ["ga", "accelerators"] });
    } catch (e) {
      notifyError("Delete accelerator failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleSubmit = async () => {
    setBusy(true);
    try {
      if (createMode === "acc") {
        const res = await awsJson<{ Accelerator?: Accelerator }>(
          "globalaccelerator",
          "GlobalAccelerator_V20180706",
          "CreateAccelerator",
          { Name: nameInput.trim(), Enabled: true },
          "1.1",
          "us-west-2",
        );
        if (res.Accelerator?.AcceleratorArn) setSelectedAccArn(res.Accelerator.AcceleratorArn);
        await qc.invalidateQueries({ queryKey: ["ga", "accelerators"] });
        notifySuccess(`Created accelerator ${nameInput.trim()}`);
      } else if (createMode === "lis" && effAccArn) {
        const p = Number(portInput) || 80;
        const res = await awsJson<{ Listener?: Listener }>(
          "globalaccelerator",
          "GlobalAccelerator_V20180706",
          "CreateListener",
          {
            AcceleratorArn: effAccArn,
            Protocol: protocol,
            ClientAffinity: affinity,
            PortRanges: [{ FromPort: p, ToPort: p }],
          },
          "1.1",
          "us-west-2",
        );
        if (res.Listener?.ListenerArn) setSelectedLisArn(res.Listener.ListenerArn);
        await qc.invalidateQueries({ queryKey: ["ga", "listeners"] });
        notifySuccess("Created listener");
      } else if (createMode === "eg" && effLisArn) {
        await awsJson(
          "globalaccelerator",
          "GlobalAccelerator_V20180706",
          "CreateEndpointGroup",
          {
            ListenerArn: effLisArn,
            EndpointGroupRegion: egRegion.trim(),
            TrafficDialPercentage: Number(egDial) || 100,
            EndpointConfigurations: egEndpoint.trim()
              ? [{ EndpointId: egEndpoint.trim(), Weight: Number(egWeight) || 1 }]
              : [],
          },
          "1.1",
          "us-west-2",
        );
        await qc.invalidateQueries({ queryKey: ["ga", "epgroups"] });
        notifySuccess("Created endpoint group");
      }
      setCreateMode("none");
      setNameInput("");
      setEgEndpoint("");
    } catch (e) {
      notifyError("Create failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  if (createMode !== "none") {
    return (
      <AwsCreatePage
        title={
          createMode === "acc"
            ? "Create accelerator"
            : createMode === "lis"
              ? "Add listener"
              : "Add endpoint group"
        }
        description="Configure AWS Global Accelerator traffic routing across regional endpoints."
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
            {createMode === "acc" && (
              <FormField label="Accelerator name">
                <Input
                  value={nameInput}
                  onChange={({ detail }) => setNameInput(detail.value)}
                  placeholder="edge-accelerator"
                />
              </FormField>
            )}
            {createMode === "lis" && (
              <ColumnLayout columns={3}>
                <FormField label="Protocol">
                  <Select
                    selectedOption={{ label: protocol, value: protocol }}
                    onChange={({ detail }) => setProtocol((detail.selectedOption.value as "TCP" | "UDP") || "TCP")}
                    options={[
                      { label: "TCP", value: "TCP" },
                      { label: "UDP", value: "UDP" },
                    ]}
                  />
                </FormField>
                <FormField label="Port">
                  <Input type="number" value={portInput} onChange={({ detail }) => setPortInput(detail.value)} />
                </FormField>
                <FormField label="Client affinity">
                  <Select
                    selectedOption={{ label: affinity, value: affinity }}
                    onChange={({ detail }) => setAffinity(detail.selectedOption.value || "NONE")}
                    options={[
                      { label: "NONE", value: "NONE" },
                      { label: "SOURCE_IP", value: "SOURCE_IP" },
                    ]}
                  />
                </FormField>
              </ColumnLayout>
            )}
            {createMode === "eg" && (
              <>
                <ColumnLayout columns={2}>
                  <FormField label="Region">
                    <Input value={egRegion} onChange={({ detail }) => setEgRegion(detail.value)} placeholder="us-east-1" />
                  </FormField>
                  <FormField label="Traffic dial %">
                    <Input type="number" value={egDial} onChange={({ detail }) => setEgDial(detail.value)} />
                  </FormField>
                </ColumnLayout>
                <ColumnLayout columns={2}>
                  <FormField label="Endpoint ARN or address">
                    <Input
                      value={egEndpoint}
                      onChange={({ detail }) => setEgEndpoint(detail.value)}
                      placeholder="arn:aws:elasticloadbalancing:us-east-1:..."
                    />
                  </FormField>
                  <FormField label="Weight">
                    <Input type="number" value={egWeight} onChange={({ detail }) => setEgWeight(detail.value)} />
                  </FormField>
                </ColumnLayout>
              </>
            )}
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  const accOpts = accelerators.map((a) => ({ label: `${a.Name} (${a.DnsName})`, value: a.AcceleratorArn || "" }));

  if (view === "listeners") {
    return (
      <SpaceBetween size="l">
        {accQ.error && <AccessDeniedAlert error={accQ.error} />}
        <Table
          {...lisCol.tableProps}
          variant="full-page"
          loading={lisQ.isLoading}
          header={
            <Header
              variant="h1"
              counter={`(${listeners.length})`}
              info={<AwsInfoLink service="globalaccelerator" view="listeners" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button
                    iconName="refresh"
                    ariaLabel="Refresh listeners"
                    onClick={() => void qc.invalidateQueries({ queryKey: ["ga"] })}
                  />
                  <Button
                    disabled={!effLisArn}
                    onClick={() => setCreateMode("eg")}
                  >
                    Add endpoint group
                  </Button>
                  <Button
                    variant="primary"
                    disabled={!effAccArn}
                    onClick={() => setCreateMode("lis")}
                  >
                    Add listener
                  </Button>
                </SpaceBetween>
              }
            >
              Listeners
            </Header>
          }
          filter={
            <FormField label="Accelerator">
              <Select
                selectedOption={accOpts.find((o) => o.value === effAccArn) ?? null}
                onChange={({ detail }) => setSelectedAccArn(detail.selectedOption.value || "")}
                options={accOpts}
                placeholder="Select accelerator"
              />
            </FormField>
          }
        />
        <Table
          items={epGroups}
          loading={egQ.isLoading}
          header={
            <Header
              variant="h2"
              counter={`(${epGroups.length})`}
              actions={
                <Button disabled={!effLisArn} onClick={() => setCreateMode("eg")}>
                  Add endpoint group
                </Button>
              }
            >
              Endpoint groups
            </Header>
          }
          columnDefinitions={[
            { id: "reg", header: "Region", cell: (e) => e.EndpointGroupRegion || "—" },
            { id: "dial", header: "Traffic dial %", cell: (e) => String(e.TrafficDialPercentage ?? 100) },
            {
              id: "eps",
              header: "Endpoints",
              cell: (e) => (e.EndpointConfigurations ?? []).map((c) => `${c.EndpointId} (w=${c.Weight})`).join(", ") || "—",
            },
          ]}
          empty={<Box color="text-body-secondary">No endpoint groups for this listener.</Box>}
        />
      </SpaceBetween>
    );
  }

  return (
    <SpaceBetween size="l">
      {accQ.error && <AccessDeniedAlert error={accQ.error} />}
      <Table
        {...accCol.tableProps}
        variant="full-page"
        loading={accQ.isLoading}
        header={
          <Header
            variant="h1"
            counter={`(${accelerators.length})`}
            info={<AwsInfoLink service="globalaccelerator" view="accelerators" />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button
                  iconName="refresh"
                  ariaLabel="Refresh accelerators"
                  onClick={() => void accQ.refetch()}
                />
                <ButtonDropdown
                  disabled={!selectedAcc}
                  onItemClick={({ detail }) => {
                    if (!selectedAcc) return;
                    if (detail.id === "toggle") void handleToggleEnabled(selectedAcc);
                    if (detail.id === "add-listener" && selectedAcc.AcceleratorArn) {
                      setSelectedAccArn(selectedAcc.AcceleratorArn);
                      setCreateMode("lis");
                    }
                    if (detail.id === "delete") setDeleteTarget(selectedAcc);
                  }}
                  items={[
                    {
                      id: "toggle",
                      text: selectedAcc?.Enabled === false ? "Enable" : "Disable",
                      disabled: !selectedAcc,
                    },
                    { id: "add-listener", text: "Add listener", disabled: !selectedAcc },
                    { id: "delete", text: "Delete", disabled: !selectedAcc },
                  ]}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => setCreateMode("acc")}>
                  Create accelerator
                </Button>
              </SpaceBetween>
            }
          >
            Accelerators
          </Header>
        }
      />
      <AwsConfirmDeleteModal
        visible={deleteTarget !== null}
        title="Delete accelerator"
        resourceType="accelerator"
        resourceNames={deleteTarget?.Name ? [deleteTarget.Name] : deleteTarget?.AcceleratorArn ? [deleteTarget.AcceleratorArn] : []}
        loading={busy}
        onDismiss={() => setDeleteTarget(null)}
        onConfirm={() => void handleDelete()}
      />
    </SpaceBetween>
  );
}
