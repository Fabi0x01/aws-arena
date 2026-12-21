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
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tiles from "@cloudscape-design/components/tiles";
import { awsRest } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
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

interface MQBroker {
  brokerId?: string;
  brokerName?: string;
  engineType?: string;
  brokerState?: string;
  deploymentMode?: string;
}

const ENGINE_OPTIONS = [
  { label: "ActiveMQ", value: "ACTIVEMQ" },
  { label: "RabbitMQ", value: "RABBITMQ" },
];

export function MQPage() {
  const { activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  useLayoutContentType("table");

  const q = useQuery({
    queryKey: ["mq", activeRegion],
    queryFn: () => awsRest<{ brokerSummaries?: MQBroker[] }>("mq", "ListBrokers", "GET", "/v1/brokers", { region: activeRegion, parseJson: true }),
  });

  const selectRef = useRef<((items: readonly MQBroker[]) => void) | null>(null);
  const columns = useMemo<AwsColumnDef<MQBroker>[]>(
    () => [
      { id: "name", header: "Broker name", alwaysVisible: true, sortValue: (b) => b.brokerName || b.brokerId || "", cell: (b) => <ResourceLabel type="mq-broker"><Link onFollow={() => selectRef.current?.([b])}>{b.brokerName || b.brokerId || "—"}</Link></ResourceLabel> },
      { id: "id", header: "Broker ID", sortValue: (b) => b.brokerId || "", cell: (b) => <AwsCopyableValue value={b.brokerId} copyLabel="Broker ID" /> },
      { id: "engine", header: "Engine", sortValue: (b) => b.engineType || "", cell: (b) => b.engineType || "—" },
      { id: "mode", header: "Mode", sortValue: (b) => b.deploymentMode || "", cell: (b) => b.deploymentMode || "—" },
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
    emptySubtitle: "No MQ brokers found.",
    tableLabel: "Amazon MQ brokers",
  });
  selectRef.current = col.setSelectedItems;

  const [createOpen, setCreateOpen] = useState(false);
  const [deleteModal, setDeleteModal] = useState<MQBroker[] | null>(null);
  const [name, setName] = useState("");
  const [engine, setEngine] = useState("RABBITMQ");
  const [username, setUsername] = useState("admin");
  const [password, setPassword] = useState("ArenaBroker123!");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (col.selectedItems.length !== 1) { clearSplitPanel(); return; }
    const b = col.selectedItems[0];
    setSplitPanel({
      header: `Broker: ${b.brokerName || b.brokerId || ""}`,
      content: (
        <KeyValuePairs
          columns={2}
          items={[
            { label: "Broker name", value: b.brokerName || "—" },
            { label: "Broker ID", value: <AwsCopyableValue value={b.brokerId} copyLabel="Broker ID" /> },
            { label: "Engine", value: b.engineType || "—" },
            { label: "Deployment mode", value: b.deploymentMode || "—" },
            { label: "State", value: b.brokerState || "RUNNING" },
          ]}
        />
      ),
    });
  }, [col.selectedItems, setSplitPanel, clearSplitPanel]);

  const handleCreate = async () => {
    setBusy(true);
    try {
      await awsRest("mq", "CreateBroker", "POST", "/v1/brokers", {
        body: {
          brokerName: name.trim(),
          engineType: engine,
          engineVersion: engine === "RABBITMQ" ? "3.13" : "5.18",
          hostInstanceType: "mq.t3.micro",
          deploymentMode: "SINGLE_INSTANCE",
          publiclyAccessible: true,
          autoMinorVersionUpgrade: false,
          users: [{ username: username.trim(), password }],
        },
        region: activeRegion,
        parseJson: true,
      });
      notifySuccess(`Created MQ broker ${name.trim()}`);
      setCreateOpen(false);
      setName("");
      qc.invalidateQueries({ queryKey: ["mq"] });
    } catch (e) {
      notifyError("Create broker failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create broker"
        description="Provision a managed Apache ActiveMQ or RabbitMQ message broker."
        service="mq"
        view="brokers"
        iconId="mq"
        submitLabel="Create"
        loading={busy}
        submitDisabled={!name.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreate()}
      >
        <Container header={<Header variant="h2">Broker engine</Header>}>
          <Tiles
            value={engine}
            onChange={({ detail }) => setEngine(detail.value || "RABBITMQ")}
            columns={2}
            items={[
              { value: "RABBITMQ", label: "RabbitMQ", description: "Open source AMQP message broker." },
              { value: "ACTIVEMQ", label: "Apache ActiveMQ", description: "Open source JMS, AMQP, MQTT, STOMP broker." },
            ]}
          />
        </Container>
        <Container header={<Header variant="h2">Settings &amp; credentials</Header>}>
          <SpaceBetween size="m">
            <FormField label="Broker name">
              <Input value={name} onChange={({ detail }) => setName(detail.value)} placeholder="orders-broker" />
            </FormField>
            <ColumnLayout columns={2}>
              <FormField label="Admin username">
                <Input value={username} onChange={({ detail }) => setUsername(detail.value)} />
              </FormField>
              <FormField label="Admin password">
                <Input type="password" value={password} onChange={({ detail }) => setPassword(detail.value)} />
              </FormField>
            </ColumnLayout>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {q.isError && <AccessDeniedAlert error={q.error} />}

      <Table<MQBroker>
        {...col.tableProps}
        stickyHeader={false}
        header={
          <Header
            variant="h1"
            counter={col.headerCounter}
            info={<AwsInfoLink service="mq" view="brokers" />}
            description="Managed Apache ActiveMQ and RabbitMQ brokers."
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => void q.refetch()}>Refresh</Button>
                <ButtonDropdown
                  disabled={col.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteModal([...col.selectedItems]);
                  }}
                  items={[{ id: "delete", text: col.selectedItems.length > 1 ? `Delete (${col.selectedItems.length})` : "Delete" }]}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => setCreateOpen(true)}>Create broker</Button>
              </SpaceBetween>
            }
          >
            <SpaceBetween direction="horizontal" size="xs">
              <ServiceIcon id="mq" size="sm" />
              <span>Amazon MQ Brokers</span>
            </SpaceBetween>
          </Header>
        }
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
            qc.invalidateQueries({ queryKey: ["mq"] });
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
