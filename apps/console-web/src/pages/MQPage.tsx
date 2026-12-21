import { useEffect, useMemo, useRef, useState } from "react";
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
import Tiles from "@cloudscape-design/components/tiles";
import Toggle from "@cloudscape-design/components/toggle";
import { awsRest } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { ResourceLabel } from "../components/ResourceTable";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  AwsSecurityGroupMultiselect,
  AwsSubnetMultiselect,
  AwsVpcSelect,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";
import { useVPCOverview } from "./VPCPage";

interface MQBroker {
  brokerId?: string;
  brokerArn?: string;
  brokerName?: string;
  engineType?: string;
  engineVersion?: string;
  brokerState?: string;
  deploymentMode?: string;
  hostInstanceType?: string;
  publiclyAccessible?: boolean;
  brokerInstances?: Array<{ consoleURL?: string; endpoints?: string[]; ipAddress?: string }>;
  _privateIp?: string;
}

interface MQConfig {
  id?: string;
  arn?: string;
  name?: string;
  engineType?: string;
  engineVersion?: string;
  description?: string;
  created?: string;
}

export function MQPage() {
  const { activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  useLayoutContentType("table");

  const vpcQ = useVPCOverview();
  const vpcs = vpcQ.data?.vpcs ?? [];
  const subnets = vpcQ.data?.subnets ?? [];
  const securityGroups = vpcQ.data?.securityGroups ?? [];

  const [tab, setTab] = useState("brokers");

  const q = useQuery({
    queryKey: ["mq", activeRegion],
    queryFn: () => awsRest<{ brokerSummaries?: MQBroker[] }>("mq", "ListBrokers", "GET", "/v1/brokers", { region: activeRegion, parseJson: true }),
  });

  const cfgQ = useQuery({
    queryKey: ["mq", "configs", activeRegion],
    queryFn: () => awsRest<{ configurations?: MQConfig[] }>("mq", "ListConfigurations", "GET", "/v1/configurations", { region: activeRegion, parseJson: true }),
    enabled: tab === "configurations",
  });

  const selectRef = useRef<((items: readonly MQBroker[]) => void) | null>(null);
  const columns = useMemo<AwsColumnDef<MQBroker>[]>(
    () => [
      { id: "name", header: "Broker name", alwaysVisible: true, sortValue: (b) => b.brokerName || b.brokerId || "", cell: (b) => <ResourceLabel type="mq-broker"><Link onFollow={() => selectRef.current?.([b])}>{b.brokerName || b.brokerId || "—"}</Link></ResourceLabel> },
      { id: "id", header: "Broker ID", sortValue: (b) => b.brokerId || "", cell: (b) => <AwsCopyableValue value={b.brokerId} copyLabel="Broker ID" /> },
      { id: "engine", header: "Engine", sortValue: (b) => b.engineType || "", cell: (b) => b.engineType || "—" },
      { id: "type", header: "Instance type", cell: (b) => b.hostInstanceType || "mq.t3.micro" },
      { id: "mode", header: "Mode", cell: (b) => b.deploymentMode || "SINGLE_INSTANCE" },
      {
        id: "state",
        header: "State",
        sortValue: (b) => b.brokerState || "RUNNING",
        cell: (b) => (
          <StatusIndicator type={b.brokerState === "RUNNING" ? "success" : "in-progress"}>
            {b.brokerState || "RUNNING"}
          </StatusIndicator>
        ),
      },
    ],
    [],
  );

  const cfgColumns = useMemo<AwsColumnDef<MQConfig>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, cell: (c) => c.name || "—" },
      { id: "id", header: "ID", cell: (c) => <AwsCopyableValue value={c.id} copyLabel="Config ID" /> },
      { id: "engine", header: "Engine", cell: (c) => `${c.engineType || ""} ${c.engineVersion || ""}`.trim() || "—" },
      { id: "desc", header: "Description", cell: (c) => c.description || "—" },
    ],
    [],
  );

  const col = useAwsCollection<MQBroker>({
    items: q.data?.brokerSummaries ?? [],
    columnDefinitions: columns,
    trackBy: (b) => b.brokerId || b.brokerName || "",
    storageKey: "mq.brokers",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter MQ brokers",
    filteringProperties: [
      { key: "name", propertyLabel: "Broker name", getValue: (b) => b.brokerName },
      { key: "engine", propertyLabel: "Engine", getValue: (b) => b.engineType },
      { key: "state", propertyLabel: "State", getValue: (b) => b.brokerState || "RUNNING" },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No brokers",
    emptySubtitle: "Provision a RabbitMQ or ActiveMQ Docker broker.",
    emptyAction: <Button variant="primary" onClick={() => setCreateOpen(true)}>Create broker</Button>,
    tableLabel: "Amazon MQ brokers",
  });
  const cfgCol = useAwsCollection<MQConfig>({
    items: cfgQ.data?.configurations ?? [],
    columnDefinitions: cfgColumns,
    trackBy: (c) => c.id || c.name || "",
    storageKey: "mq.configs",
    emptyTitle: "No configurations",
    emptySubtitle: "Create a broker configuration template.",
  });
  selectRef.current = col.setSelectedItems;

  const selectedBrokerId = col.selectedItems.length === 1 ? col.selectedItems[0].brokerId : undefined;
  const detailQ = useQuery({
    queryKey: ["mq", "detail", activeRegion, selectedBrokerId],
    queryFn: () => awsRest<MQBroker>("mq", "DescribeBroker", "GET", `/v1/brokers/${encodeURIComponent(selectedBrokerId!)}`, { region: activeRegion, parseJson: true }),
    enabled: !!selectedBrokerId,
  });

  const [createOpen, setCreateOpen] = useState(false);
  const [createCfgOpen, setCreateCfgOpen] = useState(false);
  const [deleteModal, setDeleteModal] = useState<MQBroker[] | null>(null);
  const [name, setName] = useState("");
  const [engine, setEngine] = useState("RABBITMQ");
  const [engineVersion, setEngineVersion] = useState("3.13");
  const [instanceType, setInstanceType] = useState("mq.t3.micro");
  const [publiclyAccessible, setPubliclyAccessible] = useState(true);
  const [vpcId, setVpcId] = useState("");
  const [selectedSubnets, setSelectedSubnets] = useState<string[]>([]);
  const [selectedSgs, setSelectedSgs] = useState<string[]>([]);
  const [username, setUsername] = useState("admin");
  const [password, setPassword] = useState("ArenaBroker123!");
  const [cfgName, setCfgName] = useState("");
  const [cfgDesc, setCfgDesc] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (col.selectedItems.length !== 1 || tab !== "brokers") { clearSplitPanel(); return; }
    const b = detailQ.data ?? col.selectedItems[0];
    const inst = b.brokerInstances?.[0];
    setSplitPanel({
      header: `Broker: ${b.brokerName || b.brokerId || ""}`,
      content: (
        <SpaceBetween size="m">
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Broker name", value: b.brokerName || "—" },
              { label: "Broker ID", value: <AwsCopyableValue value={b.brokerId} copyLabel="Broker ID" /> },
              { label: "ARN", value: <AwsCopyableValue value={b.brokerArn} copyLabel="ARN" /> },
              { label: "Engine", value: `${b.engineType || "—"} ${b.engineVersion || ""}`.trim() },
              { label: "Instance type", value: b.hostInstanceType || "mq.t3.micro" },
              { label: "Deployment mode", value: b.deploymentMode || "SINGLE_INSTANCE" },
              { label: "State", value: <StatusIndicator type={b.brokerState === "RUNNING" ? "success" : "in-progress"}>{b.brokerState || "RUNNING"}</StatusIndicator> },
              { label: "Private IP", value: <AwsCopyableValue value={inst?.ipAddress || b._privateIp} copyLabel="Private IP" /> },
            ]}
          />
          {inst && (
            <Container header={<Header variant="h3">Connections</Header>}>
              <SpaceBetween size="xs">
                {inst.consoleURL && (
                  <Box>
                    <strong>Web console: </strong>
                    <Link external href={inst.consoleURL}>{inst.consoleURL}</Link>
                  </Box>
                )}
                {(inst.endpoints ?? []).map((ep, i) => (
                  <Box key={i}>
                    <strong>Endpoint {i === 0 ? "(VPC DNS)" : "(Host local)"}: </strong>
                    <AwsCopyableValue value={ep} copyLabel="endpoint" />
                  </Box>
                ))}
              </SpaceBetween>
            </Container>
          )}
        </SpaceBetween>
      ),
    });
  }, [col.selectedItems, detailQ.data, tab, setSplitPanel, clearSplitPanel]);

  const handleCreate = async () => {
    setBusy(true);
    try {
      await awsRest("mq", "CreateBroker", "POST", "/v1/brokers", {
        body: {
          brokerName: name.trim(),
          engineType: engine,
          engineVersion,
          hostInstanceType: instanceType,
          deploymentMode: "SINGLE_INSTANCE",
          publiclyAccessible,
          subnetIds: selectedSubnets,
          securityGroups: selectedSgs,
          users: [{ username: username.trim(), password }],
        },
        region: activeRegion,
        parseJson: true,
      });
      notifySuccess(`Created MQ broker ${name.trim()}`);
      setCreateOpen(false);
      setName("");
      await qc.invalidateQueries({ queryKey: ["mq"] });
    } catch (e) {
      notifyError("Create broker failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleReboot = async (b: MQBroker) => {
    if (!b.brokerId) return;
    setBusy(true);
    try {
      await awsRest("mq", "RebootBroker", "POST", `/v1/brokers/${encodeURIComponent(b.brokerId)}/reboot`, { region: activeRegion, body: {} });
      notifySuccess(`Rebooted MQ broker ${b.brokerName || b.brokerId}`);
      await qc.invalidateQueries({ queryKey: ["mq"] });
    } catch (e) {
      notifyError("Reboot failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleCreateCfg = async () => {
    setBusy(true);
    try {
      await awsRest("mq", "CreateConfiguration", "POST", "/v1/configurations", {
        body: { name: cfgName.trim(), engineType: engine, engineVersion, description: cfgDesc.trim() },
        region: activeRegion,
        parseJson: true,
      });
      notifySuccess(`Created configuration ${cfgName.trim()}`);
      setCreateCfgOpen(false);
      setCfgName("");
      setCfgDesc("");
      await qc.invalidateQueries({ queryKey: ["mq", "configs"] });
    } catch (e) {
      notifyError("Create configuration failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  if (createCfgOpen) {
    return (
      <AwsCreatePage
        title="Create configuration"
        service="mq"
        iconId="mq"
        submitLabel="Create configuration"
        loading={busy}
        submitDisabled={!cfgName.trim()}
        onCancel={() => setCreateCfgOpen(false)}
        onSubmit={() => void handleCreateCfg()}
      >
        <Container header={<Header variant="h2">Configuration details</Header>}>
          <SpaceBetween size="m">
            <FormField label="Name"><Input value={cfgName} onChange={({ detail }) => setCfgName(detail.value)} placeholder="rmq-default-cfg" /></FormField>
            <FormField label="Engine"><Select selectedOption={{ label: engine, value: engine }} onChange={({ detail }) => setEngine(detail.selectedOption.value || "RABBITMQ")} options={[{ label: "RABBITMQ", value: "RABBITMQ" }, { label: "ACTIVEMQ", value: "ACTIVEMQ" }]} /></FormField>
            <FormField label="Description"><Input value={cfgDesc} onChange={({ detail }) => setCfgDesc(detail.value)} /></FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create broker"
        description="Provision a real Docker-backed Apache ActiveMQ or RabbitMQ message broker."
        service="mq"
        view="brokers"
        iconId="mq"
        submitLabel="Create broker"
        loading={busy}
        submitDisabled={!name.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreate()}
        summary={
          <Container header={<Header variant="h2">Summary</Header>}>
            <KeyValuePairs columns={1} items={[
              { label: "Broker name", value: name.trim() || "—" },
              { label: "Engine", value: `${engine} ${engineVersion}` },
              { label: "Instance type", value: instanceType },
              { label: "Deployment mode", value: "SINGLE_INSTANCE" },
              { label: "Public access", value: publiclyAccessible ? "Yes (localhost port)" : "VPC only" },
              { label: "Subnets", value: selectedSubnets.length > 0 ? selectedSubnets.join(", ") : "Default VPC subnet" },
            ]} />
          </Container>
        }
      >
        <Container header={<Header variant="h2">Broker engine</Header>}>
          <Tiles
            value={engine}
            onChange={({ detail }) => {
              const next = detail.value || "RABBITMQ";
              setEngine(next);
              setEngineVersion(next === "RABBITMQ" ? "3.13" : "5.18");
            }}
            columns={2}
            items={[
              { value: "RABBITMQ", label: "RabbitMQ", description: "Real rabbitmq:3.13-management-alpine container (AMQP 5672 + UI 15672)." },
              { value: "ACTIVEMQ", label: "Apache ActiveMQ", description: "Real activemq-artemis container (OpenWire/AMQP 61616 + UI 8161)." },
            ]}
          />
        </Container>
        <Container header={<Header variant="h2">Settings &amp; credentials</Header>}>
          <SpaceBetween size="m">
            <FormField label="Broker name">
              <Input value={name} onChange={({ detail }) => setName(detail.value)} placeholder="orders-broker" />
            </FormField>
            <ColumnLayout columns={2}>
              <FormField label="Engine version">
                <Input value={engineVersion} onChange={({ detail }) => setEngineVersion(detail.value)} />
              </FormField>
              <FormField label="Instance type">
                <Select
                  selectedOption={{ label: instanceType, value: instanceType }}
                  onChange={({ detail }) => setInstanceType(detail.selectedOption.value || "mq.t3.micro")}
                  options={[{ label: "mq.t3.micro", value: "mq.t3.micro" }, { label: "mq.m5.large", value: "mq.m5.large" }]}
                />
              </FormField>
            </ColumnLayout>
            <ColumnLayout columns={2}>
              <FormField label="Admin username"><Input value={username} onChange={({ detail }) => setUsername(detail.value)} /></FormField>
              <FormField label="Admin password"><Input type="password" value={password} onChange={({ detail }) => setPassword(detail.value)} /></FormField>
            </ColumnLayout>
          </SpaceBetween>
        </Container>
        <Container header={<Header variant="h2">Network &amp; security</Header>}>
          <SpaceBetween size="m">
            <Toggle checked={publiclyAccessible} onChange={({ detail }) => setPubliclyAccessible(detail.checked)}>
              Public accessibility (bind localhost ports for local dev clients &amp; management console)
            </Toggle>
            <FormField label="VPC">
              <AwsVpcSelect vpcs={vpcs} value={vpcId} onChange={(v) => { setVpcId(v); setSelectedSubnets([]); }} loading={vpcQ.isLoading} allowAll />
            </FormField>
            <FormField label="Subnets">
              <AwsSubnetMultiselect subnets={subnets} values={selectedSubnets} onChange={setSelectedSubnets} vpcId={vpcId || undefined} loading={vpcQ.isLoading} />
            </FormField>
            <FormField label="Security groups">
              <AwsSecurityGroupMultiselect securityGroups={securityGroups} values={selectedSgs} onChange={setSelectedSgs} vpcId={vpcId || undefined} loading={vpcQ.isLoading} />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {q.isError && <AccessDeniedAlert error={q.error} />}
      <Header
        variant="h1"
        info={<AwsInfoLink service="mq" view="brokers" />}
        description="Managed Apache ActiveMQ and RabbitMQ brokers running real Docker containers."
        actions={
          tab === "brokers" ? (
            <SpaceBetween direction="horizontal" size="xs">
              <Button iconName="refresh" onClick={() => void q.refetch()}>Refresh</Button>
              <ButtonDropdown
                disabled={col.selectedItems.length === 0 || busy}
                onItemClick={({ detail }) => {
                  if (detail.id === "reboot" && col.selectedItems[0]) void handleReboot(col.selectedItems[0]);
                  if (detail.id === "delete") setDeleteModal([...col.selectedItems]);
                }}
                items={[
                  { id: "reboot", text: "Reboot", disabled: col.selectedItems.length !== 1 },
                  { id: "delete", text: col.selectedItems.length > 1 ? `Delete (${col.selectedItems.length})` : "Delete" },
                ]}
              >
                Actions
              </ButtonDropdown>
              <Button variant="primary" onClick={() => setCreateOpen(true)}>Create broker</Button>
            </SpaceBetween>
          ) : (
            <Button variant="primary" onClick={() => setCreateCfgOpen(true)}>Create configuration</Button>
          )
        }
      >
        <SpaceBetween direction="horizontal" size="xs"><ServiceIcon id="mq" size="sm" /><span>Amazon MQ</span></SpaceBetween>
      </Header>

      <Tabs
        activeTabId={tab}
        onChange={({ detail }) => setTab(detail.activeTabId)}
        tabs={[
          { id: "brokers", label: `Brokers (${q.data?.brokerSummaries?.length ?? 0})`, content: <Table<MQBroker> {...col.tableProps} stickyHeader={false} /> },
          { id: "configurations", label: "Configurations", content: <Table<MQConfig> {...cfgCol.tableProps} stickyHeader={false} loading={cfgQ.isLoading} /> },
        ]}
      />

      <AwsConfirmDeleteModal
        visible={deleteModal !== null}
        title={`Delete MQ broker${(deleteModal?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="MQ broker"
        resourceNames={(deleteModal ?? []).map((b) => b.brokerName || b.brokerId || "")}
        confirmWord={(deleteModal?.length ?? 0) === 1 ? deleteModal![0].brokerName || deleteModal![0].brokerId || "delete" : "delete"}
        loading={busy}
        onDismiss={() => setDeleteModal(null)}
        onConfirm={async () => {
          const items = deleteModal ?? [];
          if (items.length === 0) return;
          setBusy(true);
          try {
            for (const b of items) {
              if (b.brokerId) await awsRest("mq", "DeleteBroker", "DELETE", `/v1/brokers/${encodeURIComponent(b.brokerId)}`, { region: activeRegion });
            }
            notifySuccess(`Deleted ${items.length} MQ broker(s)`);
            col.setSelectedItems([]);
            setDeleteModal(null);
            await qc.invalidateQueries({ queryKey: ["mq"] });
          } catch (e) {
            notifyError("Delete broker failed", e instanceof Error ? e.message : String(e));
          } finally {
            setBusy(false);
          }
        }}
      />
    </SpaceBetween>
  );
}
