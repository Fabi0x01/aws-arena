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
import { awsRest } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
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
  const { activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();

  const q = useQuery({
    queryKey: ["mq", activeRegion],
    queryFn: () => awsRest<{ brokerSummaries?: MQBroker[] }>("mq", "ListBrokers", "GET", "/v1/brokers", { region: activeRegion, parseJson: true }),
  });

  const brokers = q.data?.brokerSummaries ?? [];
  const col = useResourceCollection({
    items: brokers,
    filterText: (b) => `${b.brokerName || ""} ${b.brokerId || ""} ${b.engineType || ""}`,
    resetKey: activeRegion,
  });

  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState("");
  const [engine, setEngine] = useState("RABBITMQ");
  const [username, setUsername] = useState("admin");
  const [password, setPassword] = useState("ArenaBroker123!");
  const [busy, setBusy] = useState(false);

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

  const handleDelete = async (brokerId: string) => {
    setBusy(true);
    try {
      await awsRest("mq", "DeleteBroker", "DELETE", `/v1/brokers/${encodeURIComponent(brokerId)}`, { region: activeRegion });
      notifySuccess(`Deleted MQ broker ${brokerId}`);
      qc.invalidateQueries({ queryKey: ["mq"] });
    } catch (e) {
      notifyError("Delete broker failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="Managed Apache ActiveMQ and RabbitMQ brokers."
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            <Button iconName="refresh" onClick={() => void q.refetch()}>Refresh</Button>
            <Button variant="primary" onClick={() => setCreateOpen(true)}>Create broker</Button>
          </SpaceBetween>
        }
      >
        <SpaceBetween direction="horizontal" size="xs">
          <ServiceIcon id="mq" size="sm" />
          <span>Amazon MQ Brokers</span>
        </SpaceBetween>
      </Header>

      {q.isError && <AccessDeniedAlert error={q.error} />}

      <Table
        loading={q.isLoading}
        items={col.pageItems}
        trackBy="brokerId"
        filter={col.filterControl("Filter MQ brokers")}
        pagination={col.paginationControl()}
        preferences={col.preferencesControl()}
        empty={<Box textAlign="center" color="text-body-secondary">No MQ brokers found.</Box>}
        columnDefinitions={[
          { id: "name", header: "Broker name", cell: (b) => <ResourceLabel type="mq-broker" name={b.brokerName || b.brokerId || "—"} /> },
          { id: "engine", header: "Engine", cell: (b) => b.engineType || "—" },
          { id: "mode", header: "Mode", cell: (b) => b.deploymentMode || "—" },
          {
            id: "state",
            header: "State",
            cell: (b) => (
              <StatusIndicator type={b.brokerState === "RUNNING" ? "success" : "in-progress"}>
                {b.brokerState || "RUNNING"}
              </StatusIndicator>
            ),
          },
          {
            id: "actions",
            header: "Actions",
            cell: (b) => b.brokerId ? (
              <Button disabled={busy} onClick={() => void handleDelete(b.brokerId!)}>Delete</Button>
            ) : null,
          },
        ]}
      />

      {createOpen && (
        <Modal
          visible
          onDismiss={() => setCreateOpen(false)}
          header="Create MQ broker"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="link" onClick={() => setCreateOpen(false)}>Cancel</Button>
                <Button variant="primary" loading={busy} disabled={!name.trim()} onClick={() => void handleCreate()}>Create</Button>
              </SpaceBetween>
            </Box>
          }
        >
          <SpaceBetween size="m">
            <FormField label="Broker name">
              <Input value={name} onChange={({ detail }) => setName(detail.value)} placeholder="orders-broker" />
            </FormField>
            <FormField label="Engine">
              <Select
                selectedOption={ENGINE_OPTIONS.find((o) => o.value === engine) ?? ENGINE_OPTIONS[1]}
                onChange={({ detail }) => setEngine(detail.selectedOption.value || "RABBITMQ")}
                options={ENGINE_OPTIONS}
              />
            </FormField>
            <FormField label="Admin username">
              <Input value={username} onChange={({ detail }) => setUsername(detail.value)} />
            </FormField>
            <FormField label="Admin password">
              <Input type="password" value={password} onChange={({ detail }) => setPassword(detail.value)} />
            </FormField>
          </SpaceBetween>
        </Modal>
      )}
    </SpaceBetween>
  );
}
