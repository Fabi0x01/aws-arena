import { useState } from "react";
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
import { useResourceCollection } from "./ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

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

  const epCol = useResourceCollection({
    items: epQ.data?.ResolverEndpoints ?? [],
    filterText: (e) => `${e.Name || ""} ${e.Id || ""} ${e.Direction || ""}`,
    resetKey: activeRegion,
  });
  const ruleCol = useResourceCollection({
    items: rulesQ.data?.ResolverRules ?? [],
    filterText: (r) => `${r.Name || ""} ${r.Id || ""} ${r.DomainName || ""}`,
    resetKey: activeRegion,
  });

  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState("");
  const [dir, setDir] = useState("INBOUND");
  const [sgId, setSgId] = useState("");
  const [sub1, setSub1] = useState("");
  const [sub2, setSub2] = useState("");
  const [busy, setBusy] = useState(false);

  const handleCreateEndpoint = async () => {
    setBusy(true);
    try {
      await awsJson("route53resolver", "Route53Resolver", "CreateResolverEndpoint", {
        CreatorRequestId: `req-${Date.now()}`,
        Name: name.trim(),
        Direction: dir,
        SecurityGroupIds: [sgId.trim()],
        IpAddresses: [{ SubnetId: sub1.trim() }, { SubnetId: sub2.trim() }],
      }, "1.1", activeRegion);
      notifySuccess(`Created Resolver endpoint ${name.trim()}`);
      setCreateOpen(false);
      setName("");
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
        header={<Header variant="h2">Resolver endpoints</Header>}
        loading={epQ.isLoading}
        items={epCol.pageItems}
        trackBy="Id"
        filter={epCol.filterControl("Filter endpoints")}
        pagination={epCol.paginationControl()}
        preferences={epCol.preferencesControl()}
        empty={<Box textAlign="center" color="text-body-secondary">No Resolver endpoints found.</Box>}
        columnDefinitions={[
          { id: "id", header: "ID", cell: (e) => e.Id || "—" },
          { id: "name", header: "Name", cell: (e) => e.Name || "—" },
          { id: "dir", header: "Direction", cell: (e) => e.Direction || "—" },
          { id: "vpc", header: "VPC", cell: (e) => e.HostVPCId || "—" },
          { id: "status", header: "Status", cell: (e) => <StatusIndicator type="success">{e.Status || "OPERATIONAL"}</StatusIndicator> },
        ]}
      />

      <Table
        header={<Header variant="h2">Resolver rules</Header>}
        loading={rulesQ.isLoading}
        items={ruleCol.pageItems}
        trackBy="Id"
        filter={ruleCol.filterControl("Filter rules")}
        pagination={ruleCol.paginationControl()}
        preferences={ruleCol.preferencesControl()}
        empty={<Box textAlign="center" color="text-body-secondary">No Resolver rules found.</Box>}
        columnDefinitions={[
          { id: "id", header: "Rule ID", cell: (r) => r.Id || "—" },
          { id: "name", header: "Name", cell: (r) => r.Name || "—" },
          { id: "domain", header: "Domain", cell: (r) => r.DomainName || "—" },
          { id: "type", header: "Type", cell: (r) => r.RuleType || "—" },
        ]}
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
                <Button variant="primary" loading={busy} disabled={!name.trim() || !sgId.trim() || !sub1.trim() || !sub2.trim()} onClick={() => void handleCreateEndpoint()}>Create</Button>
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
            <FormField label="Security group ID"><Input value={sgId} onChange={({ detail }) => setSgId(detail.value)} placeholder="sg-12345" /></FormField>
            <FormField label="Subnet 1 ID"><Input value={sub1} onChange={({ detail }) => setSub1(detail.value)} placeholder="subnet-111" /></FormField>
            <FormField label="Subnet 2 ID (required)"><Input value={sub2} onChange={({ detail }) => setSub2(detail.value)} placeholder="subnet-222" /></FormField>
          </SpaceBetween>
        </Modal>
      )}
    </SpaceBetween>
  );
}
