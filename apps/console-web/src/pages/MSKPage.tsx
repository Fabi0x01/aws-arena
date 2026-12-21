import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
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
import Textarea from "@cloudscape-design/components/textarea";
import Tiles from "@cloudscape-design/components/tiles";
import { awsRest } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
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

interface MSKClusterRaw {
  clusterArn?: string;
  ClusterArn?: string;
  clusterName?: string;
  ClusterName?: string;
  clusterType?: string;
  ClusterType?: string;
  kafkaVersion?: string;
  state?: string;
  State?: string;
  creationTime?: string;
  _privateIp?: string;
  _vpcId?: string;
  _subnetIds?: string[];
}

interface MSKCluster {
  arn: string;
  name: string;
  type: string;
  kafkaVersion: string;
  state: string;
  creationTime: string;
  privateIp: string;
  vpcId: string;
  subnetIds: string[];
}

interface MSKConfig {
  arn?: string;
  name?: string;
  description?: string;
  creationTime?: string;
  serverProperties?: string;
}

interface BootstrapBrokersResp {
  bootstrapBrokerString?: string;
  bootstrapBrokerStringTls?: string;
  bootstrapBrokerStringSaslIam?: string;
  bootstrapBrokerStringPublicSaslIam?: string;
}

function normalizeCluster(c: MSKClusterRaw): MSKCluster {
  return {
    arn: c.clusterArn || c.ClusterArn || "",
    name: c.clusterName || c.ClusterName || "",
    type: c.clusterType || c.ClusterType || "PROVISIONED",
    kafkaVersion: c.kafkaVersion || "3.7.x",
    state: c.state || c.State || "ACTIVE",
    creationTime: c.creationTime || "",
    privateIp: c._privateIp || "",
    vpcId: c._vpcId || "",
    subnetIds: c._subnetIds || [],
  };
}

export function MSKPage() {
  const { activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  useLayoutContentType("table");

  const [tab, setTab] = useState("clusters");
  const vpcQ = useVPCOverview();
  const vpcs = vpcQ.data?.vpcs ?? [];
  const subnets = vpcQ.data?.subnets ?? [];
  const securityGroups = vpcQ.data?.securityGroups ?? [];

  const q = useQuery({
    queryKey: ["msk", activeRegion],
    queryFn: () =>
      awsRest<{ clusterInfoList?: MSKClusterRaw[]; ClusterInfoList?: MSKClusterRaw[] }>(
        "kafka", "ListClustersV2", "GET", "/api/v2/clusters", { region: activeRegion, parseJson: true },
      ),
  });

  const cfgQ = useQuery({
    queryKey: ["msk", "configs", activeRegion],
    queryFn: () => awsRest<{ configurations?: MSKConfig[] }>("kafka", "ListConfigurations", "GET", "/v1/configurations", { region: activeRegion, parseJson: true }),
    enabled: tab === "configurations",
  });

  const clusters = useMemo(
    () => (q.data?.clusterInfoList ?? q.data?.ClusterInfoList ?? []).map(normalizeCluster),
    [q.data],
  );

  const [createOpen, setCreateOpen] = useState(false);
  const [createCfgOpen, setCreateCfgOpen] = useState(false);
  const [deleteModal, setDeleteModal] = useState<MSKCluster[] | null>(null);
  const [name, setName] = useState("");
  const [clusterType, setClusterType] = useState<"PROVISIONED" | "SERVERLESS">("SERVERLESS");
  const [kafkaVersion, setKafkaVersion] = useState("3.7.x");
  const [selectedVpcId, setSelectedVpcId] = useState("");
  const [selectedSubnets, setSelectedSubnets] = useState<string[]>([]);
  const [selectedSgs, setSelectedSgs] = useState<string[]>([]);
  const [cfgName, setCfgName] = useState("");
  const [cfgDesc, setCfgDesc] = useState("");
  const [cfgProps, setCfgProps] = useState("auto.create.topics.enable=true\nnum.partitions=3");
  const [busy, setBusy] = useState(false);
  const selectRef = useRef<((items: readonly MSKCluster[]) => void) | null>(null);

  const columns = useMemo<AwsColumnDef<MSKCluster>[]>(
    () => [
      { id: "name", header: "Cluster name", alwaysVisible: true, sortValue: (c) => c.name, cell: (c) => <Link onFollow={() => selectRef.current?.([c])}>{c.name || "—"}</Link> },
      { id: "type", header: "Type", sortValue: (c) => c.type, cell: (c) => c.type },
      { id: "ver", header: "Kafka version", cell: (c) => c.kafkaVersion },
      {
        id: "state",
        header: "Status",
        sortValue: (c) => c.state,
        cell: (c) => (
          <StatusIndicator type={c.state === "ACTIVE" ? "success" : "in-progress"}>
            {c.state}
          </StatusIndicator>
        ),
      },
      { id: "ip", header: "Broker IP", cell: (c) => <AwsCopyableValue value={c.privateIp} copyLabel="IP" /> },
      { id: "arn", header: "ARN", defaultVisible: false, cell: (c) => <AwsCopyableValue value={c.arn} copyLabel="Cluster ARN" /> },
      {
        id: "actions",
        header: "Actions",
        cell: (c) => c.arn ? (
          <Button disabled={busy} onClick={async () => {
            setBusy(true);
            try {
              await awsRest("kafka", "DeleteCluster", "DELETE", `/v1/clusters/${encodeURIComponent(c.arn)}`, { region: activeRegion });
              notifySuccess(`Deleted MSK cluster ${c.name || c.arn}`);
              await qc.invalidateQueries({ queryKey: ["msk"] });
            } catch (e) {
              notifyError("Delete MSK cluster failed", e instanceof Error ? e.message : String(e));
            } finally {
              setBusy(false);
            }
          }}>Delete</Button>
        ) : null,
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [busy, activeRegion],
  );

  const cfgColumns = useMemo<AwsColumnDef<MSKConfig>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, cell: (c) => c.name || "—" },
      { id: "desc", header: "Description", cell: (c) => c.description || "—" },
      { id: "arn", header: "ARN", cell: (c) => <AwsCopyableValue value={c.arn} copyLabel="Config ARN" /> },
    ],
    [],
  );

  const col = useAwsCollection<MSKCluster>({
    items: clusters,
    columnDefinitions: columns,
    trackBy: (c) => c.arn || c.name,
    storageKey: "msk.clusters",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter MSK clusters",
    filteringProperties: [
      { key: "name", propertyLabel: "Cluster name", getValue: (c) => c.name },
      { key: "type", propertyLabel: "Type", getValue: (c) => c.type },
      { key: "state", propertyLabel: "Status", getValue: (c) => c.state },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No clusters",
    emptySubtitle: "Create an MSK cluster backed by a real Redpanda Kafka-compatible container.",
    emptyAction: <Button variant="primary" onClick={() => setCreateOpen(true)}>Create cluster</Button>,
    tableLabel: "MSK clusters",
  });

  const cfgCol = useAwsCollection<MSKConfig>({
    items: cfgQ.data?.configurations ?? [],
    columnDefinitions: cfgColumns,
    trackBy: (c) => c.arn || c.name || "",
    storageKey: "msk.configs",
    selectionType: "single",
    emptyTitle: "No configurations",
    emptySubtitle: "Create a custom MSK configuration.",
  });
  selectRef.current = col.setSelectedItems;

  const selectedArn = col.selectedItems.length === 1 ? col.selectedItems[0].arn : "";
  const brokersQ = useQuery({
    queryKey: ["msk", "brokers", activeRegion, selectedArn],
    queryFn: () =>
      awsRest<BootstrapBrokersResp>(
        "kafka", "GetBootstrapBrokers", "GET", `/v1/clusters/${encodeURIComponent(selectedArn)}/bootstrap-brokers`,
        { region: activeRegion, parseJson: true },
      ),
    enabled: !!selectedArn && tab === "clusters",
  });

  useEffect(() => {
    if (col.selectedItems.length !== 1 || tab !== "clusters") { clearSplitPanel(); return; }
    const c = col.selectedItems[0];
    const bb = brokersQ.data;
    const sampleBroker = bb?.bootstrapBrokerStringPublicSaslIam || bb?.bootstrapBrokerString || "";
    setSplitPanel({
      header: `Cluster: ${c.name}`,
      content: (
        <SpaceBetween size="m">
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Cluster name", value: c.name },
              { label: "Type", value: c.type },
              { label: "Kafka version", value: c.kafkaVersion },
              { label: "Status", value: <StatusIndicator type="success">{c.state}</StatusIndicator> },
              { label: "VPC", value: c.vpcId || "Default" },
              { label: "Subnets", value: c.subnetIds.join(", ") || "Default" },
              { label: "Broker Private IP", value: <AwsCopyableValue value={c.privateIp} copyLabel="IP" /> },
              { label: "ARN", value: <AwsCopyableValue value={c.arn} copyLabel="Cluster ARN" /> },
            ]}
          />
          <Container header={<Header variant="h3">View client information</Header>}>
            <SpaceBetween size="xs">
              <Box><strong>Bootstrap servers (VPC DNS): </strong><AwsCopyableValue value={bb?.bootstrapBrokerString || "Loading..."} copyLabel="VPC bootstrap" /></Box>
              {bb?.bootstrapBrokerStringPublicSaslIam && (
                <Box><strong>Bootstrap servers (Host local): </strong><AwsCopyableValue value={bb.bootstrapBrokerStringPublicSaslIam} copyLabel="local bootstrap" /></Box>
              )}
              {sampleBroker && (
                <Box variant="code">
                  <pre style={{ margin: 0, whiteSpace: "pre-wrap" }}>{`rpk topic create orders -X brokers=${sampleBroker}\nkcat -b ${sampleBroker} -L`}</pre>
                </Box>
              )}
            </SpaceBetween>
          </Container>
        </SpaceBetween>
      ),
    });
  }, [col.selectedItems, brokersQ.data, tab, setSplitPanel, clearSplitPanel]);

  const handleCreate = async () => {
    setBusy(true);
    try {
      const body =
        clusterType === "SERVERLESS"
          ? {
              ClusterName: name.trim(),
              Serverless: {
                VpcConfigs: [{ SubnetIds: selectedSubnets, SecurityGroupIds: selectedSgs }],
                ClientAuthentication: { Sasl: { Iam: { Enabled: true } } },
              },
            }
          : {
              ClusterName: name.trim(),
              Provisioned: {
                KafkaVersion: kafkaVersion,
                NumberOfBrokerNodes: 1,
                BrokerNodeGroupInfo: {
                  InstanceType: "kafka.t3.small",
                  ClientSubnets: selectedSubnets,
                  SecurityGroups: selectedSgs,
                },
              },
            };
      await awsRest("kafka", "CreateClusterV2", "POST", "/api/v2/clusters", {
        body,
        region: activeRegion,
        parseJson: true,
      });
      notifySuccess(`Created MSK ${clusterType.toLowerCase()} cluster ${name.trim()}`);
      setCreateOpen(false);
      setName("");
      setSelectedVpcId("");
      setSelectedSubnets([]);
      setSelectedSgs([]);
      await qc.invalidateQueries({ queryKey: ["msk"] });
    } catch (e) {
      notifyError("Create MSK cluster failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleCreateCfg = async () => {
    setBusy(true);
    try {
      await awsRest("kafka", "CreateConfiguration", "POST", "/v1/configurations", {
        body: { name: cfgName.trim(), description: cfgDesc.trim(), serverProperties: cfgProps },
        region: activeRegion,
        parseJson: true,
      });
      notifySuccess(`Created configuration ${cfgName.trim()}`);
      setCreateCfgOpen(false);
      setCfgName("");
      await qc.invalidateQueries({ queryKey: ["msk", "configs"] });
    } catch (e) {
      notifyError("Create configuration failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  if (createCfgOpen) {
    return (
      <AwsCreatePage
        title="Create MSK configuration"
        service="msk"
        iconId="msk"
        submitLabel="Create configuration"
        loading={busy}
        submitDisabled={!cfgName.trim()}
        onCancel={() => setCreateCfgOpen(false)}
        onSubmit={() => void handleCreateCfg()}
      >
        <Container header={<Header variant="h2">Configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="Name"><Input value={cfgName} onChange={({ detail }) => setCfgName(detail.value)} placeholder="default-kafka-cfg" /></FormField>
            <FormField label="Description"><Input value={cfgDesc} onChange={({ detail }) => setCfgDesc(detail.value)} /></FormField>
            <FormField label="server.properties"><Textarea rows={5} value={cfgProps} onChange={({ detail }) => setCfgProps(detail.value)} /></FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  if (createOpen) {
    return (
      <AwsCreatePage
        title={clusterType === "SERVERLESS" ? "Create MSK Serverless cluster" : "Create MSK Provisioned cluster"}
        description="Provision a real Kafka-compatible Redpanda broker attached to your VPC."
        service="msk"
        view="clusters"
        iconId="msk"
        submitLabel="Create"
        loading={busy}
        submitDisabled={!name.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreate()}
        summary={
          <Container header={<Header variant="h2">Cluster summary</Header>}>
            <KeyValuePairs items={[
              { label: "Cluster name", value: name.trim() || "—" },
              { label: "Cluster type", value: clusterType },
              { label: "Kafka version", value: clusterType === "PROVISIONED" ? kafkaVersion : "Serverless" },
              { label: "VPC", value: selectedVpcId || "Default VPC" },
              { label: "Subnets", value: selectedSubnets.length > 0 ? selectedSubnets.join(", ") : "Auto-selected" },
              { label: "Region", value: activeRegion },
            ]} />
          </Container>
        }
      >
        <Container header={<Header variant="h2">Cluster settings</Header>}>
          <SpaceBetween size="m">
            <FormField label="Cluster name">
              <Input value={name} onChange={({ detail }) => setName(detail.value)} placeholder="events-msk" />
            </FormField>
            <FormField label="Cluster type">
              <Tiles
                value={clusterType}
                onChange={({ detail }) => setClusterType((detail.value as "PROVISIONED" | "SERVERLESS") || "PROVISIONED")}
                columns={2}
                items={[
                  { value: "PROVISIONED", label: "Provisioned", description: "Dedicated Kafka-compatible broker with VPC DNS + host port." },
                  { value: "SERVERLESS", label: "Serverless", description: "MSK Serverless configuration backed by Redpanda container." },
                ]}
              />
            </FormField>
            {clusterType === "PROVISIONED" && (
              <FormField label="Apache Kafka version">
                <Select
                  selectedOption={{ label: kafkaVersion, value: kafkaVersion }}
                  onChange={({ detail }) => setKafkaVersion(detail.selectedOption.value || "3.7.x")}
                  options={[{ label: "3.7.x", value: "3.7.x" }, { label: "3.6.0", value: "3.6.0" }, { label: "3.5.1", value: "3.5.1" }]}
                />
              </FormField>
            )}
          </SpaceBetween>
        </Container>
        <Container header={<Header variant="h2">Networking</Header>}>
          <SpaceBetween size="m">
            <FormField label="VPC">
              <AwsVpcSelect vpcs={vpcs} value={selectedVpcId} onChange={(v) => { setSelectedVpcId(v); setSelectedSubnets([]); }} loading={vpcQ.isLoading} allowAll />
            </FormField>
            <FormField label="Subnets">
              <AwsSubnetMultiselect subnets={subnets} values={selectedSubnets} onChange={setSelectedSubnets} vpcId={selectedVpcId || undefined} loading={vpcQ.isLoading} />
            </FormField>
            <FormField label="Security groups">
              <AwsSecurityGroupMultiselect securityGroups={securityGroups} values={selectedSgs} onChange={setSelectedSgs} vpcId={selectedVpcId || undefined} loading={vpcQ.isLoading} />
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
        info={<AwsInfoLink service="msk" view="clusters" />}
        description="Managed Streaming for Apache Kafka clusters backed by real Redpanda containers."
        actions={
          tab === "clusters" ? (
            <SpaceBetween direction="horizontal" size="xs">
              <Button iconName="refresh" onClick={() => void q.refetch()}>Refresh</Button>
              <ButtonDropdown
                disabled={col.selectedItems.length === 0 || busy}
                onItemClick={({ detail }) => { if (detail.id === "delete") setDeleteModal([...col.selectedItems]); }}
                items={[{ id: "delete", text: col.selectedItems.length > 1 ? `Delete (${col.selectedItems.length})` : "Delete" }]}
              >
                Actions
              </ButtonDropdown>
              <Button variant="primary" onClick={() => setCreateOpen(true)}>Create cluster</Button>
            </SpaceBetween>
          ) : (
            <Button variant="primary" onClick={() => setCreateCfgOpen(true)}>Create configuration</Button>
          )
        }
      >
        <SpaceBetween direction="horizontal" size="xs"><ServiceIcon id="msk" size="sm" /><span>Amazon MSK</span></SpaceBetween>
      </Header>

      <Tabs
        activeTabId={tab}
        onChange={({ detail }) => setTab(detail.activeTabId)}
        tabs={[
          { id: "clusters", label: `Clusters (${clusters.length})`, content: <Table<MSKCluster> {...col.tableProps} stickyHeader={false} /> },
          { id: "configurations", label: "Configurations", content: <Table<MSKConfig> {...cfgCol.tableProps} stickyHeader={false} loading={cfgQ.isLoading} /> },
        ]}
      />

      {deleteModal !== null && (
        <AwsConfirmDeleteModal
          visible
          title={`Delete MSK cluster${deleteModal.length === 1 ? "" : "s"}`}
          resourceType="MSK cluster"
          resourceNames={deleteModal.map((c) => c.name || c.arn)}
          confirmWord={deleteModal.length === 1 ? deleteModal[0].name || "delete" : "delete"}
          loading={busy}
          onDismiss={() => setDeleteModal(null)}
          onConfirm={async () => {
            const items = deleteModal;
            setBusy(true);
            try {
              for (const c of items) {
                if (c.arn) await awsRest("kafka", "DeleteCluster", "DELETE", `/v1/clusters/${encodeURIComponent(c.arn)}`, { region: activeRegion });
              }
              notifySuccess(`Deleted ${items.length} MSK cluster(s)`);
              col.setSelectedItems([]);
              setDeleteModal(null);
              await qc.invalidateQueries({ queryKey: ["msk"] });
            } catch (e) {
              notifyError("Delete MSK cluster failed", e instanceof Error ? e.message : String(e));
            } finally {
              setBusy(false);
            }
          }}
        />
      )}
    </SpaceBetween>
  );
}
