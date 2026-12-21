import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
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
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "./AccessDeniedAlert";
import {
  AwsCopyableValue,
  AwsInfoLink,
  AwsSecurityGroupSelect,
  AwsSubnetMultiselect,
  AwsVpcSelect,
  useAwsCollection,
  type AwsColumnDef,
} from "./aws";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";
import { useVPCOverview } from "../pages/VPCPage";

interface ResolverEndpoint {
  Id?: string;
  Name?: string;
  Direction?: string;
  Status?: string;
  HostVPCId?: string;
}

interface ResolverRule {
  Id?: string;
  Name?: string;
  DomainName?: string;
  RuleType?: string;
  Status?: string;
}

const DIR_OPTS = [
  { label: "INBOUND", value: "INBOUND" },
  { label: "OUTBOUND", value: "OUTBOUND" },
];

export function Route53ResolverPanel() {
  const { activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();

  const epQ = useQuery({
    queryKey: ["route53-resolver", "endpoints", activeRegion],
    queryFn: () => awsJson<{ ResolverEndpoints?: ResolverEndpoint[] }>("route53resolver", "Route53Resolver", "ListResolverEndpoints", {}, "1.1", activeRegion),
  });
  const rulesQ = useQuery({
    queryKey: ["route53-resolver", "rules", activeRegion],
    queryFn: () => awsJson<{ ResolverRules?: ResolverRule[] }>("route53resolver", "Route53Resolver", "ListResolverRules", {}, "1.1", activeRegion),
  });

  const epColumns = useMemo<AwsColumnDef<ResolverEndpoint>[]>(
    () => [
      { id: "id", header: "ID", alwaysVisible: true, sortValue: (e) => e.Id || "", cell: (e) => <AwsCopyableValue value={e.Id} copyLabel="Endpoint ID" /> },
      { id: "name", header: "Name", sortValue: (e) => e.Name || "", cell: (e) => e.Name || "—" },
      { id: "dir", header: "Direction", sortValue: (e) => e.Direction || "", cell: (e) => e.Direction || "—" },
      { id: "vpc", header: "VPC", sortValue: (e) => e.HostVPCId || "", cell: (e) => <AwsCopyableValue value={e.HostVPCId} copyLabel="VPC ID" /> },
      { id: "status", header: "Status", sortValue: (e) => e.Status || "OPERATIONAL", cell: (e) => <StatusIndicator type="success">{e.Status || "OPERATIONAL"}</StatusIndicator> },
    ],
    [],
  );

  const ruleColumns = useMemo<AwsColumnDef<ResolverRule>[]>(
    () => [
      { id: "id", header: "Rule ID", alwaysVisible: true, sortValue: (r) => r.Id || "", cell: (r) => <AwsCopyableValue value={r.Id} copyLabel="Rule ID" /> },
      { id: "name", header: "Name", sortValue: (r) => r.Name || "", cell: (r) => r.Name || "—" },
      { id: "domain", header: "Domain", sortValue: (r) => r.DomainName || "", cell: (r) => r.DomainName || "—" },
      { id: "type", header: "Type", sortValue: (r) => r.RuleType || "", cell: (r) => r.RuleType || "—" },
    ],
    [],
  );

  const epCol = useAwsCollection<ResolverEndpoint>({
    items: epQ.data?.ResolverEndpoints ?? [],
    columnDefinitions: epColumns,
    trackBy: (e) => e.Id || e.Name || "",
    storageKey: "route53.resolver.endpoints",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter endpoints",
    filteringProperties: [
      { key: "id", propertyLabel: "ID", getValue: (e) => e.Id },
      { key: "name", propertyLabel: "Name", getValue: (e) => e.Name },
      { key: "direction", propertyLabel: "Direction", getValue: (e) => e.Direction },
      { key: "vpc", propertyLabel: "VPC", getValue: (e) => e.HostVPCId },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: epQ.isLoading,
    emptyTitle: "No Resolver endpoints",
    emptySubtitle: "No Resolver endpoints found.",
    tableLabel: "Resolver endpoints",
  });
  const ruleCol = useAwsCollection<ResolverRule>({
    items: rulesQ.data?.ResolverRules ?? [],
    columnDefinitions: ruleColumns,
    trackBy: (r) => r.Id || r.Name || "",
    storageKey: "route53.resolver.rules",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter rules",
    filteringProperties: [
      { key: "id", propertyLabel: "Rule ID", getValue: (r) => r.Id },
      { key: "name", propertyLabel: "Name", getValue: (r) => r.Name },
      { key: "domain", propertyLabel: "Domain", getValue: (r) => r.DomainName },
      { key: "type", propertyLabel: "Type", getValue: (r) => r.RuleType },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: rulesQ.isLoading,
    emptyTitle: "No Resolver rules",
    emptySubtitle: "No Resolver rules found.",
    tableLabel: "Resolver rules",
  });

  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState("");
  const [dir, setDir] = useState("INBOUND");
  const [selectedVpcId, setSelectedVpcId] = useState("");
  const [sgId, setSgId] = useState("");
  const [selectedSubnets, setSelectedSubnets] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const vpcQ = useVPCOverview();
  const vpcs = vpcQ.data?.vpcs ?? [];
  const subnets = vpcQ.data?.subnets ?? [];
  const securityGroups = vpcQ.data?.security_groups ?? [];

  const handleCreateEndpoint = async () => {
    setBusy(true);
    try {
      await awsJson("route53resolver", "Route53Resolver", "CreateResolverEndpoint", {
        CreatorRequestId: `req-${Date.now()}`,
        Name: name.trim(),
        Direction: dir,
        SecurityGroupIds: [sgId],
        IpAddresses: selectedSubnets.map((id) => ({ SubnetId: id })),
      }, "1.1", activeRegion);
      notifySuccess(`Created Resolver endpoint ${name.trim()}`);
      setCreateOpen(false);
      setName("");
      setSelectedVpcId("");
      setSgId("");
      setSelectedSubnets([]);
      qc.invalidateQueries({ queryKey: ["route53-resolver"] });
    } catch (e) {
      notifyError("Create Resolver endpoint failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        info={<AwsInfoLink service="route53" view="resolver" />}
        description="Manage hybrid DNS Resolver endpoints and forwarding rules."
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            <Button iconName="refresh" onClick={() => qc.invalidateQueries({ queryKey: ["route53-resolver"] })}>Refresh</Button>
            <Button variant="primary" onClick={() => setCreateOpen(true)}>Create endpoint</Button>
          </SpaceBetween>
        }
      >
        <SpaceBetween direction="horizontal" size="xs">
          <ServiceIcon id="route53" size="sm" />
          <span>Route 53 Resolver</span>
        </SpaceBetween>
      </Header>

      <Alert type="info">
        Creating a Route 53 Resolver endpoint requires at least two subnet IP addresses (AZ redundancy).
      </Alert>

      {(epQ.error || rulesQ.error) && <AccessDeniedAlert error={epQ.error || rulesQ.error} />}

      <Table
        {...epCol.tableProps}
        stickyHeader={false}
        header={<Header variant="h2" counter={epCol.headerCounter}>Resolver endpoints</Header>}
      />

      <Table
        {...ruleCol.tableProps}
        stickyHeader={false}
        header={<Header variant="h2" counter={ruleCol.headerCounter}>Resolver rules</Header>}
      />

      {createOpen && (
        <Modal
          visible
          onDismiss={() => setCreateOpen(false)}
          header="Create Resolver endpoint"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="link" onClick={() => setCreateOpen(false)}>Cancel</Button>
                <Button variant="primary" loading={busy} disabled={!name.trim() || !sgId || selectedSubnets.length < 2} onClick={() => void handleCreateEndpoint()}>Create</Button>
              </SpaceBetween>
            </Box>
          }
        >
          <SpaceBetween size="m">
            <FormField label="Endpoint name"><Input value={name} onChange={({ detail }) => setName(detail.value)} placeholder="corp-inbound" /></FormField>
            <FormField label="Direction">
              <Select
                selectedOption={DIR_OPTS.find((d) => d.value === dir) ?? DIR_OPTS[0]}
                onChange={({ detail }) => setDir(detail.selectedOption.value || "INBOUND")}
                options={DIR_OPTS}
              />
            </FormField>
            <FormField label="VPC">
              <AwsVpcSelect
                vpcs={vpcs}
                value={selectedVpcId}
                onChange={(nextVpc) => {
                  setSelectedVpcId(nextVpc);
                  setSgId("");
                  setSelectedSubnets([]);
                }}
                loading={vpcQ.isLoading}
                allowAll
              />
            </FormField>
            <FormField label="Security group">
              <AwsSecurityGroupSelect
                securityGroups={securityGroups}
                value={sgId}
                onChange={setSgId}
                vpcId={selectedVpcId || undefined}
                loading={vpcQ.isLoading}
              />
            </FormField>
            <FormField label="Subnets (select at least 2)">
              <AwsSubnetMultiselect
                subnets={subnets}
                values={selectedSubnets}
                onChange={setSelectedSubnets}
                vpcId={selectedVpcId || undefined}
                loading={vpcQ.isLoading}
                placeholder="Select at least 2 subnets"
              />
            </FormField>
          </SpaceBetween>
        </Modal>
      )}
    </SpaceBetween>
  );
}
