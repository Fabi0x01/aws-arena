import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Checkbox from "@cloudscape-design/components/checkbox";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import CopyToClipboard from "@cloudscape-design/components/copy-to-clipboard";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import Multiselect from "@cloudscape-design/components/multiselect";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import Tiles from "@cloudscape-design/components/tiles";
import { apiGet, fetchTGWOverview } from "../api";
import { awsQuery, extractXmlFirst, prettyJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { ReachabilityAnalyzerPanel } from "../components/ReachabilityAnalyzerPanel";
import { VpcResourceMap } from "../components/VpcResourceMap";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

export interface VPCItem { id: string; cidr_block: string; state: string; enable_dns_support?: boolean; enable_dns_hostnames?: boolean; tags?: Record<string, string> }
export interface SubnetItem { id: string; vpc_id: string; cidr_block: string; availability_zone: string; map_public_ip_on_launch?: boolean; router_ip?: string; dns_ip?: string; tags?: Record<string, string> }
export interface RouteItem { destination_cidr_block?: string; destination_prefix_list?: string; gateway_id?: string; nat_gateway_id?: string; vpc_peering_connection_id?: string; vpc_endpoint_id?: string; transit_gateway_id?: string }
export interface RouteTableItem { id: string; vpc_id: string; routes?: RouteItem[]; subnet_ids?: string[]; is_main?: boolean; tags?: Record<string, string> }
export interface IGWItem { id: string; vpc_id?: string; tags?: Record<string, string> }
export interface NATItem { id: string; vpc_id: string; subnet_id: string; private_ip: string; state: string; tags?: Record<string, string> }
export interface EIPItem { allocation_id: string; association_id?: string; public_ip: string; instance_id?: string; tags?: Record<string, string> }
export interface PeeringItem { id: string; requester_vpc_id: string; accepter_vpc_id: string; status: string; tags?: Record<string, string> }
export interface SGRuleItem { protocol: string; from_port: number; to_port: number; cidr_ip?: string; source_security_group_id?: string }
export interface SGItem { id: string; vpc_id: string; name: string; description: string; ingress?: SGRuleItem[]; egress?: SGRuleItem[]; tags?: Record<string, string> }
export interface NACLEntryItem { rule_number: number; protocol: string; action: string; egress: boolean; cidr_block: string; from_port: number; to_port: number }
export interface NACLItem { id: string; vpc_id: string; is_default: boolean; entries?: NACLEntryItem[]; subnet_ids?: string[]; tags?: Record<string, string> }
export interface VPCEItem { id: string; vpc_id: string; service_name: string; type: string; eni_ip?: string; private_dns_enabled?: boolean; route_table_ids?: string[]; subnet_ids?: string[]; security_group_ids?: string[]; policy_document?: string; state: string; tags?: Record<string, string> }
export interface FlowLogItem { id: string; resource_id: string; resource_type: string; traffic_type: string; log_destination_type: string; log_group_name?: string; log_destination?: string; status: string; created_at: string; tags?: Record<string, string> }

export interface VPCOverview {
  vpcs: VPCItem[];
  subnets: SubnetItem[];
  route_tables: RouteTableItem[];
  internet_gateways: IGWItem[];
  nat_gateways: NATItem[];
  elastic_ips: EIPItem[];
  vpc_peerings: PeeringItem[];
  security_groups: SGItem[];
  network_acls: NACLItem[];
  vpc_endpoints: VPCEItem[];
  flow_logs?: FlowLogItem[];
  errors?: Record<string, string>;
}

export function useVPCOverview() {
  const { activeRegion } = useConsole();
  return useQuery({
    queryKey: ["vpc", activeRegion],
    queryFn: () => apiGet<VPCOverview>(`/api/console/vpc/overview?region=${encodeURIComponent(activeRegion)}`),
  });
}

const DEFAULT_VPCE_POLICY = prettyJson({
  Version: "2012-10-17",
  Statement: [{ Effect: "Allow", Principal: "*", Action: "*", Resource: "*" }],
});

interface VpcAndMorePlan {
  vpc: VPCItem;
  publicSubnets: SubnetItem[];
  privateSubnets: SubnetItem[];
  subnets: SubnetItem[];
  routeTables: RouteTableItem[];
  igws: IGWItem[];
  nats: NATItem[];
  vpces: VPCEItem[];
}

function buildSubnetCidr(vpcCidr: string, thirdOctetOffset: number): string {
  const m = vpcCidr.trim().match(/^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\/(\d{1,2})$/);
  if (!m) {
    return `10.0.${thirdOctetOffset}.0/24`;
  }
  const a = Number(m[1]);
  const b = Number(m[2]);
  const c = Math.min(255, Number(m[3]) + thirdOctetOffset);
  return `${a}.${b}.${c}.0/24`;
}

function buildVpcAndMorePlan(opts: {
  cidr: string;
  namePrefix: string;
  region: string;
  azCount: number;
  pubCount: number;
  privCount: number;
  natMode: "none" | "1-az";
  vpceMode: "none" | "s3-gateway";
}): VpcAndMorePlan {
  const prefix = opts.namePrefix.trim() || "project";
  const azLetters = ["a", "b", "c", "d"].slice(0, Math.max(1, Math.min(3, opts.azCount)));
  const vpcId = "vpc-preview";
  const vpc: VPCItem = {
    id: vpcId,
    cidr_block: opts.cidr.trim() || "10.0.0.0/16",
    state: "available",
    tags: { Name: `${prefix}-vpc` },
  };

  const publicSubnets: SubnetItem[] = [];
  for (let i = 0; i < opts.pubCount; i++) {
    const az = `${opts.region}${azLetters[i % azLetters.length]}`;
    publicSubnets.push({
      id: `subnet-public-${i + 1}`,
      vpc_id: vpcId,
      cidr_block: buildSubnetCidr(vpc.cidr_block, i),
      availability_zone: az,
      map_public_ip_on_launch: true,
      tags: { Name: `${prefix}-subnet-public${i + 1}-${az}` },
    });
  }

  const privateSubnets: SubnetItem[] = [];
  for (let i = 0; i < opts.privCount; i++) {
    const az = `${opts.region}${azLetters[i % azLetters.length]}`;
    privateSubnets.push({
      id: `subnet-private-${i + 1}`,
      vpc_id: vpcId,
      cidr_block: buildSubnetCidr(vpc.cidr_block, 128 + i),
      availability_zone: az,
      map_public_ip_on_launch: false,
      tags: { Name: `${prefix}-subnet-private${i + 1}-${az}` },
    });
  }

  const igws: IGWItem[] =
    publicSubnets.length > 0 ? [{ id: "igw-preview", vpc_id: vpcId, tags: { Name: `${prefix}-igw` } }] : [];

  const nats: NATItem[] =
    opts.natMode === "1-az" && publicSubnets.length > 0
      ? [
          {
            id: "nat-preview",
            vpc_id: vpcId,
            subnet_id: publicSubnets[0].id,
            private_ip: "—",
            state: "available",
            tags: { Name: `${prefix}-nat-public1` },
          },
        ]
      : [];

  const vpces: VPCEItem[] =
    opts.vpceMode === "s3-gateway"
      ? [
          {
            id: "vpce-preview-s3",
            vpc_id: vpcId,
            service_name: `com.amazonaws.${opts.region}.s3`,
            type: "Gateway",
            state: "available",
            tags: { Name: `${prefix}-vpce-s3` },
          },
        ]
      : [];

  const routeTables: RouteTableItem[] = [];
  if (publicSubnets.length > 0) {
    const routes: RouteItem[] = [{ destination_cidr_block: vpc.cidr_block, gateway_id: "local" }];
    if (igws.length > 0) routes.push({ destination_cidr_block: "0.0.0.0/0", gateway_id: igws[0].id });
    if (vpces.length > 0) routes.push({ destination_prefix_list: "pl-s3", vpc_endpoint_id: vpces[0].id });
    routeTables.push({
      id: "rtb-public",
      vpc_id: vpcId,
      is_main: false,
      subnet_ids: publicSubnets.map((s) => s.id),
      routes,
      tags: { Name: `${prefix}-rtb-public` },
    });
  }
  if (privateSubnets.length > 0) {
    const routes: RouteItem[] = [{ destination_cidr_block: vpc.cidr_block, gateway_id: "local" }];
    if (nats.length > 0) routes.push({ destination_cidr_block: "0.0.0.0/0", nat_gateway_id: nats[0].id });
    if (vpces.length > 0) routes.push({ destination_prefix_list: "pl-s3", vpc_endpoint_id: vpces[0].id });
    routeTables.push({
      id: "rtb-private",
      vpc_id: vpcId,
      is_main: true,
      subnet_ids: privateSubnets.map((s) => s.id),
      routes,
      tags: { Name: `${prefix}-rtb-private` },
    });
  }

  return {
    vpc,
    publicSubnets,
    privateSubnets,
    subnets: [...publicSubnets, ...privateSubnets],
    routeTables,
    igws,
    nats,
    vpces,
  };
}

export function SecurityGroupsPanel() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const { data, isLoading, refetch } = useVPCOverview();

  const sgs = data?.security_groups ?? [];
  const vpcs = data?.vpcs ?? [];

  const sgCol = useResourceCollection({
    items: sgs,
    filterText: (g) => `${g.id} ${g.name} ${g.vpc_id} ${g.description || ""}`,
  });
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const lastDeepLinkRef = useRef<string | null>(null);

  useEffect(() => {
    const rid = route.resourceId;
    if (!rid) {
      lastDeepLinkRef.current = null;
      return;
    }
    const key = `${activeRegion}:${rid}`;
    if (lastDeepLinkRef.current === key) return;
    const match = sgs.find((g) => g.id === rid || g.name === rid);
    if (match) {
      lastDeepLinkRef.current = key;
      setSelectedId(match.id);
    }
  }, [route.resourceId, activeRegion, sgs]);
  const [createOpen, setCreateOpen] = useState(false);
  const [sgName, setSgName] = useState("");
  const [sgDesc, setSgDesc] = useState("Managed via Arena Console");
  const [sgVpc, setSgVpc] = useState("");
  const [ruleModal, setRuleModal] = useState<{ dir: "ingress" | "egress"; sgId: string } | null>(null);
  const [ruleProto, setRuleProto] = useState("tcp");
  const [rulePort, setRulePort] = useState("80");
  const [ruleToPort, setRuleToPort] = useState("80");
  const [ruleCidr, setRuleCidr] = useState("0.0.0.0/0");
  const [ruleSourceSg, setRuleSourceSg] = useState("");
  const [busy, setBusy] = useState(false);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      qc.invalidateQueries({ queryKey: ["vpc"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (!selectedId) {
      clearSplitPanel();
      return;
    }
    const sg = sgs.find((g) => g.id === selectedId);
    if (!sg) {
      clearSplitPanel();
      return;
    }

    const renderRules = (dir: "ingress" | "egress", rules: SGRuleItem[] | null | undefined = []) => {
      const safeRules = Array.isArray(rules) ? rules : [];
      return (
      <SpaceBetween size="s">
        <Button onClick={() => { setRuleSourceSg(""); setRuleCidr("0.0.0.0/0"); setRuleProto("tcp"); setRulePort("80"); setRuleToPort("80"); setRuleModal({ dir, sgId: sg.id }); }}>
          Add {dir === "ingress" ? "inbound" : "outbound"} rule
        </Button>
        <Table
          variant="embedded"
          items={safeRules}
          columnDefinitions={[
            { id: "proto", header: "Protocol", cell: (r) => r.protocol === "-1" ? "All" : r.protocol.toUpperCase() },
            { id: "port", header: "Port range", cell: (r) => r.protocol === "-1" ? "All" : (r.from_port === r.to_port ? String(r.from_port) : `${r.from_port}-${r.to_port}`) },
            { id: "src", header: dir === "ingress" ? "Source" : "Destination", cell: (r) => <span className="aws-mono">{r.source_security_group_id || r.cidr_ip || "—"}</span> },
            {
              id: "act",
              header: "Actions",
              cell: (r) => (
                <Button
                  variant="inline-link"
                  onClick={() =>
                    run(`Revoked ${dir} rule`, () => {
                      const params: Record<string, string | number> = {
                        GroupId: sg.id,
                        "IpPermissions.1.IpProtocol": r.protocol,
                        "IpPermissions.1.FromPort": r.from_port,
                        "IpPermissions.1.ToPort": r.to_port,
                      };
                      if (r.cidr_ip) params["IpPermissions.1.IpRanges.1.CidrIp"] = r.cidr_ip;
                      if (r.source_security_group_id) params["IpPermissions.1.Groups.1.GroupId"] = r.source_security_group_id;
                      return awsQuery("ec2", dir === "ingress" ? "RevokeSecurityGroupIngress" : "RevokeSecurityGroupEgress", params);
                    })
                  }
                >
                  Revoke
                </Button>
              ),
            },
          ]}
          empty={<Box textAlign="center">No {dir} rules.</Box>}
        />
      </SpaceBetween>
      );
    };

    setSplitPanel({
      header: `Security group: ${sg.name} (${sg.id})`,
      content: (
        <Tabs
          tabs={[
            { id: "in", label: `Inbound rules (${sg.ingress?.length || 0})`, content: renderRules("ingress", sg.ingress ?? []) },
            { id: "out", label: `Outbound rules (${sg.egress?.length || 0})`, content: renderRules("egress", sg.egress ?? []) },
            {
              id: "details",
              label: "Details",
              content: (
                <KeyValuePairs
                  columns={3}
                  items={[
                    { label: "Group ID", value: <span className="aws-mono">{sg.id}</span> },
                    { label: "VPC ID", value: <span className="aws-mono">{sg.vpc_id}</span> },
                    { label: "Description", value: sg.description || "—" },
                  ]}
                />
              ),
            },
          ]}
        />
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedId, data]);

  return (
    <SpaceBetween size="l">
      <Table
        loading={isLoading}
        selectionType="single"
        selectedItems={sgs.filter((g) => g.id === selectedId)}
        onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.id || null)}
        trackBy="id"
        filter={sgCol.filterControl("Find security groups")}
        pagination={sgCol.paginationControl()}
        preferences={sgCol.preferencesControl()}
        header={
          <Header
            variant="h1"
            counter={`(${sgs.length})`}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => refetch()} />
                <Button
                  disabled={!selectedId}
                  onClick={() => selectedId && run(`Deleted security group ${selectedId}`, () => awsQuery("ec2", "DeleteSecurityGroup", { GroupId: selectedId }))}
                >
                  Delete
                </Button>
                <Button variant="primary" onClick={() => { setSgVpc(vpcs[0]?.id || ""); setSgName(""); setCreateOpen(true); }}>
                  Create security group
                </Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="vpc" size="md" /><span>Security groups</span></span>
          </Header>
        }
        items={sgCol.pageItems}
        columnDefinitions={[
          { id: "id", header: "Security group ID", cell: (g) => <Link onFollow={() => setSelectedId(g.id)}><ResourceLabel type="sg" name={<span className="aws-mono">{g.id}</span>} /></Link> },
          { id: "name", header: "Name", cell: (g) => g.name },
          { id: "vpc", header: "VPC ID", cell: (g) => <span className="aws-mono">{g.vpc_id}</span> },
          { id: "in", header: "Inbound", cell: (g) => g.ingress?.length || 0 },
          { id: "out", header: "Outbound", cell: (g) => g.egress?.length || 0 },
          { id: "desc", header: "Description", cell: (g) => g.description || "—" },
        ]}
        empty={<Box textAlign="center">No security groups yet.</Box>}
      />

      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header="Create security group"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setCreateOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={() =>
                  run("Created security group", async () => {
                    await awsQuery("ec2", "CreateSecurityGroup", { VpcId: sgVpc, GroupName: sgName.trim(), GroupDescription: sgDesc.trim() });
                    setCreateOpen(false);
                  })
                }
              >
                Create security group
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Security group name"><Input value={sgName} onChange={({ detail }) => setSgName(detail.value)} placeholder="web-sg" /></FormField>
          <FormField label="Description"><Input value={sgDesc} onChange={({ detail }) => setSgDesc(detail.value)} /></FormField>
          <FormField label="VPC">
            <Select
              selectedOption={sgVpc ? { value: sgVpc, label: sgVpc } : null}
              onChange={({ detail }) => setSgVpc(detail.selectedOption.value || "")}
              options={vpcs.map((v) => ({ value: v.id, label: `${v.id} (${v.cidr_block})` }))}
            />
          </FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={ruleModal !== null}
        onDismiss={() => setRuleModal(null)}
        header={`Add ${ruleModal?.dir === "ingress" ? "inbound" : "outbound"} rule`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setRuleModal(null)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={() => {
                  if (!ruleModal) return;
                  run(`Authorized ${ruleModal.dir} rule`, async () => {
                    const params: Record<string, string | number> = {
                      GroupId: ruleModal.sgId,
                      "IpPermissions.1.IpProtocol": ruleProto,
                      "IpPermissions.1.FromPort": ruleProto === "-1" ? 0 : Number(rulePort || 0),
                      "IpPermissions.1.ToPort": ruleProto === "-1" ? 0 : Number(ruleToPort || rulePort || 0),
                    };
                    if (ruleSourceSg) {
                      params["IpPermissions.1.Groups.1.GroupId"] = ruleSourceSg;
                    } else {
                      params["IpPermissions.1.IpRanges.1.CidrIp"] = ruleCidr.trim();
                    }
                    await awsQuery("ec2", ruleModal.dir === "ingress" ? "AuthorizeSecurityGroupIngress" : "AuthorizeSecurityGroupEgress", params);
                    setRuleModal(null);
                  });
                }}
              >
                Save rule
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Protocol">
            <Select
              selectedOption={{ value: ruleProto, label: ruleProto === "-1" ? "All traffic (-1)" : ruleProto.toUpperCase() }}
              onChange={({ detail }) => setRuleProto(detail.selectedOption.value || "tcp")}
              options={[
                { value: "tcp", label: "TCP" },
                { value: "udp", label: "UDP" },
                { value: "icmp", label: "ICMP" },
                { value: "-1", label: "All traffic (-1)" },
              ]}
            />
          </FormField>
          {ruleProto !== "-1" && (
            <ColumnLayout columns={2}>
              <FormField label="From port"><Input value={rulePort} onChange={({ detail }) => setRulePort(detail.value)} /></FormField>
              <FormField label="To port"><Input value={ruleToPort} onChange={({ detail }) => setRuleToPort(detail.value)} /></FormField>
            </ColumnLayout>
          )}
          <FormField label="Source/Destination Security Group (optional — overrides CIDR)">
            <Select
              selectedOption={ruleSourceSg ? { value: ruleSourceSg, label: ruleSourceSg } : { value: "", label: "Use CIDR block below" }}
              onChange={({ detail }) => setRuleSourceSg(detail.selectedOption.value || "")}
              options={[{ value: "", label: "Use CIDR block below" }, ...sgs.map((g) => ({ value: g.id, label: `${g.name} (${g.id})` }))]}
            />
          </FormField>
          {!ruleSourceSg && (
            <FormField label="CIDR block"><Input value={ruleCidr} onChange={({ detail }) => setRuleCidr(detail.value)} /></FormField>
          )}
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}

export function ElasticIPsPanel() {
  const { route, activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const { data, isLoading, refetch } = useVPCOverview();
  const instQ = useQuery({
    queryKey: ["ec2-instances", activeRegion],
    queryFn: () => apiGet<{ instances: Array<{ id: string; state: string; tags?: Record<string, string> }> }>(`/api/console/ec2/instances?region=${encodeURIComponent(activeRegion)}`),
  });
  const eips = data?.elastic_ips ?? [];
  const instances = (instQ.data?.instances ?? []).filter((i) => i.state !== "terminated");
  const eipCol = useResourceCollection({
    items: eips,
    filterText: (e) => `${e.allocation_id} ${e.public_ip} ${e.instance_id || ""}`,
  });
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const lastDeepLinkRef = useRef<string | null>(null);
  useEffect(() => {
    const rid = route.resourceId;
    if (!rid) {
      lastDeepLinkRef.current = null;
      return;
    }
    const key = `${activeRegion}:${rid}`;
    if (lastDeepLinkRef.current === key) return;
    const match = eips.find((e) => e.allocation_id === rid || e.public_ip === rid);
    if (match) {
      lastDeepLinkRef.current = key;
      setSelectedId(match.allocation_id);
    }
  }, [route.resourceId, activeRegion, eips]);
  const [assocOpen, setAssocOpen] = useState(false);
  const [targetInst, setTargetInst] = useState("");
  const [busy, setBusy] = useState(false);
  const selectedEip = eips.find((e) => e.allocation_id === selectedId) || null;

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      qc.invalidateQueries({ queryKey: ["vpc"] });
      qc.invalidateQueries({ queryKey: ["ec2-instances"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <SpaceBetween size="l">
      <Table
        loading={isLoading}
        selectionType="single"
        selectedItems={selectedEip ? [selectedEip] : []}
        onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.allocation_id || null)}
        trackBy="allocation_id"
        filter={eipCol.filterControl("Find Elastic IPs")}
        pagination={eipCol.paginationControl()}
        preferences={eipCol.preferencesControl()}
        header={
          <Header
            variant="h1"
            counter={`(${eips.length})`}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => refetch()} />
                <Button
                  disabled={!selectedEip || Boolean(selectedEip.instance_id)}
                  onClick={() => { setTargetInst(instances[0]?.id || ""); setAssocOpen(true); }}
                >
                  Associate
                </Button>
                <Button
                  disabled={!selectedEip || !selectedEip.association_id}
                  loading={busy}
                  onClick={() => selectedEip?.association_id && run("Disassociated Elastic IP", () => awsQuery("ec2", "DisassociateAddress", { AssociationId: selectedEip.association_id }, activeRegion))}
                >
                  Disassociate
                </Button>
                <Button
                  disabled={!selectedId}
                  loading={busy}
                  onClick={() => selectedId && run("Released Elastic IP", () => awsQuery("ec2", "ReleaseAddress", { AllocationId: selectedId }, activeRegion))}
                >
                  Release
                </Button>
                <Button variant="primary" loading={busy} onClick={() => run("Allocated Elastic IP", () => awsQuery("ec2", "AllocateAddress", {}, activeRegion))}>
                  Allocate Elastic IP
                </Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="vpc" size="md" /><span>Elastic IPs</span></span>
          </Header>
        }
        items={eipCol.pageItems}
        columnDefinitions={[
          { id: "alloc", header: "Allocation ID", cell: (e) => <ResourceLabel type="eip" name={<span className="aws-mono">{e.allocation_id}</span>} /> },
          { id: "ip", header: "Public IPv4", cell: (e) => <span className="aws-mono">{e.public_ip}</span> },
          { id: "inst", header: "Instance ID", cell: (e) => e.instance_id || "—" },
          { id: "assoc", header: "Association ID", cell: (e) => <span className="aws-mono">{e.association_id || "—"}</span> },
        ]}
        empty={<Box textAlign="center">No Elastic IPs allocated.</Box>}
      />

      <Modal
        visible={assocOpen}
        onDismiss={() => setAssocOpen(false)}
        header={`Associate Elastic IP ${selectedEip?.public_ip || ""}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setAssocOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!targetInst || !selectedEip}
                onClick={() =>
                  selectedEip &&
                  run("Associated Elastic IP", async () => {
                    await awsQuery("ec2", "AssociateAddress", { AllocationId: selectedEip.allocation_id, InstanceId: targetInst }, activeRegion);
                    setAssocOpen(false);
                  })
                }
              >
                Associate
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <FormField label="Instance">
          <Select
            selectedOption={targetInst ? { value: targetInst, label: targetInst } : null}
            onChange={({ detail }) => setTargetInst(detail.selectedOption.value || "")}
            options={instances.map((i) => ({ value: i.id, label: `${i.id}${i.tags?.Name ? ` (${i.tags.Name})` : ""} · ${i.state}` }))}
            placeholder="Select an EC2 instance"
          />
        </FormField>
      </Modal>
    </SpaceBetween>
  );
}

export function VPCPage() {
  const { route, navigate, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view || "vpcs";
  const { data, isLoading, error, refetch } = useVPCOverview();
  const tgwQ = useQuery({
    queryKey: ["tgw-overview", activeRegion],
    queryFn: () => fetchTGWOverview(activeRegion),
    retry: false,
  });

  const vpcs = data?.vpcs ?? [];
  const subnets = data?.subnets ?? [];
  const rtbs = data?.route_tables ?? [];
  const igws = data?.internet_gateways ?? [];
  const nats = data?.nat_gateways ?? [];
  const peerings = data?.vpc_peerings ?? [];
  const sgs = data?.security_groups ?? [];
  const nacls = data?.network_acls ?? [];
  const vpces = data?.vpc_endpoints ?? [];
  const flowLogs = data?.flow_logs ?? [];
  const transitGateways = tgwQ.data?.transit_gateways ?? [];
  const tgwAttachments = tgwQ.data?.attachments ?? [];

  const vpcCol = useResourceCollection({
    items: vpcs,
    filterText: (v) => `${v.id} ${v.tags?.Name || ""} ${v.cidr_block} ${v.state}`,
  });
  const subCol = useResourceCollection({
    items: subnets,
    filterText: (s) => `${s.id} ${s.tags?.Name || ""} ${s.vpc_id} ${s.cidr_block} ${s.availability_zone}`,
  });
  const rtbCol = useResourceCollection({
    items: rtbs,
    filterText: (r) => `${r.id} ${r.tags?.Name || ""} ${r.vpc_id}`,
  });
  const igwCol = useResourceCollection({
    items: igws,
    filterText: (g) => `${g.id} ${g.vpc_id || ""}`,
  });
  const natCol = useResourceCollection({
    items: nats,
    filterText: (n) => `${n.id} ${n.vpc_id} ${n.subnet_id} ${n.private_ip} ${n.state}`,
  });
  const peerCol = useResourceCollection({
    items: peerings,
    filterText: (p) => `${p.id} ${p.requester_vpc_id} ${p.accepter_vpc_id} ${p.status}`,
  });
  const vpceCol = useResourceCollection({
    items: vpces,
    filterText: (v) => `${v.id} ${v.service_name} ${v.type} ${v.vpc_id} ${v.eni_ip || ""} ${v.state}`,
  });
  const naclCol = useResourceCollection({
    items: nacls,
    filterText: (a) => `${a.id} ${a.vpc_id}`,
  });
  const flCol = useResourceCollection({
    items: flowLogs,
    filterText: (fl) => `${fl.id} ${fl.resource_id} ${fl.traffic_type} ${fl.log_group_name || ""}`,
  });

  const [selectedId, setSelectedId] = useState<string | null>(null);
  const lastDeepLinkRef = useRef<string | null>(null);
  const [busy, setBusy] = useState(false);

  // Flow Log & Tags & VPCE modify state
  const [flResId, setFlResId] = useState("");
  const [flResType, setFlResType] = useState("VPC");
  const [flTraffic, setFlTraffic] = useState("ALL");
  const [flLogGroup, setFlLogGroup] = useState("/aws/vpc/flow-logs");
  const [tagModal, setTagModal] = useState<{ resId: string } | null>(null);
  const [tagKey, setTagKey] = useState("");
  const [tagVal, setTagVal] = useState("");
  const [routeIsReplace, setRouteIsReplace] = useState(false);
  const pendingSelectRef = useRef<string | null>(null);
  const [vpceModify, setVpceModify] = useState<{ id: string; vpcId: string; type: string; subIds: string[]; sgIds: string[]; rtbIds: string[]; origSubIds: string[]; origSgIds: string[]; origRtbIds: string[]; privDns: boolean } | null>(null);

  // Create modals state
  const [modal, setModal] = useState<string | null>(null);
  const [vpcCidr, setVpcCidr] = useState("10.0.0.0/16");
  const [vpcNameTag, setVpcNameTag] = useState("");
  const [vpcMode, setVpcMode] = useState<"vpc-only" | "vpc-and-more">("vpc-only");
  const [vpcAzCount, setVpcAzCount] = useState("2");
  const [vpcPubCount, setVpcPubCount] = useState("2");
  const [vpcPrivCount, setVpcPrivCount] = useState("2");
  const [vpcNatMode, setVpcNatMode] = useState<"none" | "1-az">("none");
  const [vpcVpceMode, setVpcVpceMode] = useState<"none" | "s3-gateway">("none");
  const [parentVpc, setParentVpc] = useState("");
  const [subCidr, setSubCidr] = useState("10.0.1.0/24");
  const [subAz, setSubAz] = useState(`${activeRegion}a`);
  const [natVpc, setNatVpc] = useState("");
  const [natSubnet, setNatSubnet] = useState("");
  const [peerTargetVpc, setPeerTargetVpc] = useState("");
  const [igwAttachVpc, setIgwAttachVpc] = useState("");

  // VPCE create / edit policy
  const [vpceSvc, setVpceSvc] = useState(`com.amazonaws.${activeRegion}.s3`);
  const [vpceType, setVpceType] = useState("Gateway");
  const [vpceRtbIds, setVpceRtbIds] = useState<string[]>([]);
  const [vpceSubIds, setVpceSubIds] = useState<string[]>([]);
  const [vpceSgIds, setVpceSgIds] = useState<string[]>([]);
  const [vpcePrivDns, setVpcePrivDns] = useState(true);
  const [vpcePolicy, setVpcePolicy] = useState(DEFAULT_VPCE_POLICY);
  const [vpceEditPolicy, setVpceEditPolicy] = useState<{ id: string; doc: string } | null>(null);

  // Route table edits
  const [routeModal, setRouteModal] = useState<{ rtbId: string } | null>(null);
  const [routeDst, setRouteDst] = useState("0.0.0.0/0");
  const [routeTarget, setRouteTarget] = useState("");
  const [assocSubModal, setAssocSubModal] = useState<{ kind: "rtb" | "nacl"; id: string; vpcId: string } | null>(null);
  const [assocSubId, setAssocSubId] = useState("");

  // NACL entry modal
  const [naclRuleModal, setNaclRuleModal] = useState<{ aclId: string; egress: boolean } | null>(null);
  const [naclRuleNum, setNaclRuleNum] = useState("100");
  const [naclProto, setNaclProto] = useState("6");
  const [naclAction, setNaclAction] = useState("allow");
  const [naclCidr, setNaclCidr] = useState("0.0.0.0/0");
  const [naclFrom, setNaclFrom] = useState("80");
  const [naclTo, setNaclTo] = useState("80");

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      qc.invalidateQueries({ queryKey: ["vpc"] });
      qc.invalidateQueries({ queryKey: ["home-counts"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (pendingSelectRef.current) {
      setSelectedId(pendingSelectRef.current);
      pendingSelectRef.current = null;
    } else {
      setSelectedId(null);
      clearSplitPanel();
    }
  }, [view, activeRegion, clearSplitPanel]);

  useEffect(() => {
    const rid = route.resourceId;
    if (!rid) {
      lastDeepLinkRef.current = null;
      return;
    }
    const key = `${activeRegion}:${view}:${rid}`;
    if (lastDeepLinkRef.current === key) return;
    let matchedId: string | undefined;
    if (view === "vpcs") {
      matchedId = vpcs.find((x) => x.id === rid || x.tags?.Name === rid)?.id;
    } else if (view === "subnets") {
      matchedId = subnets.find((x) => x.id === rid || x.tags?.Name === rid)?.id;
    } else if (view === "route-tables") {
      matchedId = rtbs.find((x) => x.id === rid || x.tags?.Name === rid)?.id;
    } else if (view === "igws") {
      matchedId = igws.find((x) => x.id === rid)?.id;
    } else if (view === "nats") {
      matchedId = nats.find((x) => x.id === rid)?.id;
    } else if (view === "peerings") {
      matchedId = peerings.find((x) => x.id === rid)?.id;
    } else if (view === "endpoints") {
      matchedId = vpces.find((x) => x.id === rid)?.id;
    } else if (view === "nacls") {
      matchedId = nacls.find((x) => x.id === rid)?.id;
    } else if (view === "flow-logs") {
      matchedId = flowLogs.find((x) => x.id === rid)?.id;
    }
    if (matchedId) {
      lastDeepLinkRef.current = key;
      setSelectedId(matchedId);
    }
  }, [route.resourceId, view, activeRegion, vpcs, subnets, rtbs, igws, nats, peerings, vpces, nacls, flowLogs]);

  useEffect(() => {
    setSubAz(`${activeRegion}a`);
    setVpceSvc(`com.amazonaws.${activeRegion}.s3`);
  }, [activeRegion]);

  useEffect(() => {
    if (!selectedId) {
      clearSplitPanel();
      return;
    }
    if (view === "route-tables") {
      const rt = rtbs.find((x) => x.id === selectedId);
      if (!rt) return;
      setSplitPanel({
        header: `Route table: ${rt.id}`,
        content: (
          <Tabs
            tabs={[
              {
                id: "routes",
                label: `Routes (${rt.routes?.length || 0})`,
                content: (
                  <SpaceBetween size="s">
                    <Button onClick={() => { setRouteIsReplace(false); setRouteDst("0.0.0.0/0"); setRouteTarget(igws[0]?.id || nats[0]?.id || ""); setRouteModal({ rtbId: rt.id }); }}>
                      Add / Replace route
                    </Button>
                    <Table
                      variant="embedded"
                      items={rt.routes ?? []}
                      columnDefinitions={[
                        { id: "dst", header: "Destination", cell: (r) => <span className="aws-mono">{r.destination_cidr_block || r.destination_prefix_list || "—"}</span> },
                        { id: "tgt", header: "Target", cell: (r) => <span className="aws-mono">{r.gateway_id || r.nat_gateway_id || r.vpc_peering_connection_id || r.vpc_endpoint_id || r.transit_gateway_id || "—"}</span> },
                        {
                          id: "act",
                          header: "Action",
                          cell: (r) =>
                            r.gateway_id !== "local" && r.destination_cidr_block ? (
                              <SpaceBetween direction="horizontal" size="xs">
                                <Button
                                  variant="inline-link"
                                  onClick={() => {
                                    setRouteDst(r.destination_cidr_block || "");
                                    setRouteTarget(r.gateway_id || r.nat_gateway_id || r.vpc_peering_connection_id || r.vpc_endpoint_id || r.transit_gateway_id || "");
                                    setRouteIsReplace(true);
                                    setRouteModal({ rtbId: rt.id });
                                  }}
                                >
                                  Replace
                                </Button>
                                <Button
                                  variant="inline-link"
                                  onClick={() => run("Deleted route", () => awsQuery("ec2", "DeleteRoute", { RouteTableId: rt.id, DestinationCidrBlock: r.destination_cidr_block }))}
                                >
                                  Delete
                                </Button>
                              </SpaceBetween>
                            ) : null,
                        },
                      ]}
                    />
                  </SpaceBetween>
                ),
              },
              {
                id: "assoc",
                label: `Subnet associations (${rt.subnet_ids?.length || 0})`,
                content: (
                  <SpaceBetween size="s">
                    <Button onClick={() => { setAssocSubId(subnets.filter((s) => s.vpc_id === rt.vpc_id)[0]?.id || ""); setAssocSubModal({ kind: "rtb", id: rt.id, vpcId: rt.vpc_id }); }}>
                      Associate subnet
                    </Button>
                    {(rt.subnet_ids ?? []).map((sid) => (
                      <div key={sid} style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
                        <span className="aws-mono">{sid}</span>
                        <Button
                          onClick={() => run("Disassociated subnet", () => awsQuery("ec2", "DisassociateRouteTable", { RouteTableId: rt.id, SubnetId: sid }))}
                        >
                          Disassociate
                        </Button>
                      </div>
                    ))}
                  </SpaceBetween>
                ),
              },
            ]}
          />
        ),
      });
    } else if (view === "endpoints") {
      const ep = vpces.find((x) => x.id === selectedId);
      if (!ep) return;
      setSplitPanel({
        header: `Endpoint: ${ep.id}`,
        content: (
          <Tabs
            tabs={[
              {
                id: "details",
                label: "Details",
                content: (
                  <KeyValuePairs
                    columns={3}
                    items={[
                      { label: "Service name", value: <span className="aws-mono">{ep.service_name}</span> },
                      { label: "Type", value: ep.type },
                      { label: "ENI IP", value: <span className="aws-mono">{ep.eni_ip || "—"}</span> },
                      { label: "VPC ID", value: <span className="aws-mono">{ep.vpc_id}</span> },
                      { label: "Private DNS", value: String(Boolean(ep.private_dns_enabled)) },
                      { label: "State", value: <StatusIndicator type="success">{ep.state}</StatusIndicator> },
                    ]}
                  />
                ),
              },
              {
                id: "policy",
                label: "Policy",
                content: (
                  <SpaceBetween size="s">
                    <SpaceBetween direction="horizontal" size="xs">
                      <Button onClick={() => setVpceEditPolicy({ id: ep.id, doc: ep.policy_document ? prettyJson(ep.policy_document) : DEFAULT_VPCE_POLICY })}>
                        Edit policy
                      </Button>
                      <Button
                        onClick={() =>
                          setVpceModify({
                            id: ep.id,
                            vpcId: ep.vpc_id,
                            type: ep.type,
                            subIds: [...(ep.subnet_ids ?? [])],
                            sgIds: [...(ep.security_group_ids ?? [])],
                            rtbIds: [...(ep.route_table_ids ?? [])],
                            origSubIds: [...(ep.subnet_ids ?? [])],
                            origSgIds: [...(ep.security_group_ids ?? [])],
                            origRtbIds: [...(ep.route_table_ids ?? [])],
                            privDns: Boolean(ep.private_dns_enabled),
                          })
                        }
                      >
                        Manage subnets / SGs / route tables
                      </Button>
                    </SpaceBetween>
                    <pre className="aws-mono" style={{ margin: 0, fontSize: 12, overflowX: "auto" }}>
                      {ep.policy_document ? prettyJson(ep.policy_document) : "Full access (no explicit policy document)."}
                    </pre>
                  </SpaceBetween>
                ),
              },
            ]}
          />
        ),
      });
    } else if (view === "nacls") {
      const acl = nacls.find((x) => x.id === selectedId);
      if (!acl) return;
      const renderEntries = (egress: boolean) => {
        const list = (acl.entries ?? []).filter((e) => e.egress === egress).sort((a, b) => a.rule_number - b.rule_number);
        return (
          <SpaceBetween size="s">
            <Button onClick={() => { setNaclRuleNum("100"); setNaclRuleModal({ aclId: acl.id, egress }); }}>
              Add / Replace {egress ? "outbound" : "inbound"} rule
            </Button>
            <Table
              variant="embedded"
              items={list}
              columnDefinitions={[
                { id: "num", header: "Rule #", cell: (e) => e.rule_number },
                { id: "proto", header: "Protocol", cell: (e) => e.protocol === "-1" ? "All" : e.protocol },
                { id: "ports", header: "Ports", cell: (e) => e.from_port || e.to_port ? `${e.from_port}-${e.to_port}` : "All" },
                { id: "cidr", header: "CIDR", cell: (e) => <span className="aws-mono">{e.cidr_block}</span> },
                { id: "act", header: "Allow/Deny", cell: (e) => <StatusIndicator type={e.action === "allow" ? "success" : "error"}>{e.action}</StatusIndicator> },
                {
                  id: "del",
                  header: "Actions",
                  cell: (e) =>
                    e.rule_number < 32767 ? (
                      <SpaceBetween direction="horizontal" size="xs">
                        <Button
                          variant="inline-link"
                          onClick={() => {
                            setNaclRuleNum(String(e.rule_number));
                            setNaclProto(e.protocol);
                            setNaclAction(e.action);
                            setNaclCidr(e.cidr_block);
                            setNaclFrom(String(e.from_port || 0));
                            setNaclTo(String(e.to_port || 0));
                            setNaclRuleModal({ aclId: acl.id, egress });
                          }}
                        >
                          Replace
                        </Button>
                        <Button
                          variant="inline-link"
                          onClick={() => run("Deleted NACL entry", () => awsQuery("ec2", "DeleteNetworkAclEntry", { NetworkAclId: acl.id, RuleNumber: e.rule_number, Egress: egress }))}
                        >
                          Delete
                        </Button>
                      </SpaceBetween>
                    ) : null,
                },
              ]}
            />
          </SpaceBetween>
        );
      };
      setSplitPanel({
        header: `Network ACL: ${acl.id}`,
        content: (
          <Tabs
            tabs={[
              { id: "in", label: "Inbound rules", content: renderEntries(false) },
              { id: "out", label: "Outbound rules", content: renderEntries(true) },
              {
                id: "assoc",
                label: `Subnet associations (${acl.subnet_ids?.length || 0})`,
                content: (
                  <SpaceBetween size="s">
                    <Button onClick={() => { setAssocSubId(subnets.filter((s) => s.vpc_id === acl.vpc_id)[0]?.id || ""); setAssocSubModal({ kind: "nacl", id: acl.id, vpcId: acl.vpc_id }); }}>
                      Associate subnet
                    </Button>
                    {(acl.subnet_ids ?? []).map((sid) => <Box key={sid}><span className="aws-mono">{sid}</span></Box>)}
                  </SpaceBetween>
                ),
              },
            ]}
          />
        ),
      });
    } else if (view === "vpcs") {
      const v = vpcs.find((x) => x.id === selectedId);
      if (!v) return;
      const dnsSupport = v.enable_dns_support !== false;
      const dnsHostnames = v.enable_dns_hostnames !== false;
      const vpcFLs = flowLogs.filter((fl) => fl.resource_id === v.id);
      const tagEntries = Object.entries(v.tags ?? {});
      setSplitPanel({
        header: `VPC: ${v.id}`,
        content: (
          <Tabs
            tabs={[
              {
                id: "details",
                label: "Details",
                content: (
                  <SpaceBetween size="m">
                    <KeyValuePairs
                      columns={3}
                      items={[
                        { label: "VPC ID", value: <CopyToClipboard textToCopy={v.id} copyButtonText={v.id} copySuccessText="Copied" copyErrorText="Failed" variant="inline" /> },
                        { label: "IPv4 CIDR", value: <span className="aws-mono">{v.cidr_block}</span> },
                        { label: "State", value: <StatusIndicator type="success">{v.state}</StatusIndicator> },
                        { label: "DNS resolution", value: dnsSupport ? "Enabled" : "Disabled" },
                        { label: "DNS hostnames", value: dnsHostnames ? "Enabled" : "Disabled" },
                      ]}
                    />
                    <SpaceBetween direction="horizontal" size="xs">
                      <Button
                        onClick={() =>
                          run("Updated DNS resolution", () =>
                            awsQuery("ec2", "ModifyVpcAttribute", { VpcId: v.id, "EnableDnsSupport.Value": !dnsSupport }, activeRegion),
                          )
                        }
                      >
                        {dnsSupport ? "Disable DNS resolution" : "Enable DNS resolution"}
                      </Button>
                      <Button
                        onClick={() =>
                          run("Updated DNS hostnames", () =>
                            awsQuery("ec2", "ModifyVpcAttribute", { VpcId: v.id, "EnableDnsHostnames.Value": !dnsHostnames }, activeRegion),
                          )
                        }
                      >
                        {dnsHostnames ? "Disable DNS hostnames" : "Enable DNS hostnames"}
                      </Button>
                    </SpaceBetween>
                  </SpaceBetween>
                ),
              },
              {
                id: "resource-map",
                label: "Resource map",
                content: (
                  <VpcResourceMap
                    vpc={v}
                    subnets={subnets}
                    routeTables={rtbs}
                    igws={igws}
                    nats={nats}
                    vpces={vpces}
                    peerings={peerings}
                    transitGateways={transitGateways}
                    tgwAttachments={tgwAttachments}
                    onNavigate={(targetView, id) => {
                      if (targetView === "gateways") {
                        navigate("transitgateway", "gateways", id);
                        return;
                      }
                      if (id) pendingSelectRef.current = id;
                      navigate("vpc", targetView);
                      if (id && targetView === view) {
                        setSelectedId(id);
                        pendingSelectRef.current = null;
                      }
                    }}
                  />
                ),
              },
              {
                id: "flow-logs",
                label: `Flow logs (${vpcFLs.length})`,
                content: (
                  <SpaceBetween size="s">
                    <Button onClick={() => { setFlResType("VPC"); setFlResId(v.id); setModal("flowlog"); }}>
                      Create flow log
                    </Button>
                    {vpcFLs.length === 0 ? (
                      <Box color="text-body-secondary">No flow logs attached to this VPC.</Box>
                    ) : (
                      <Table
                        variant="embedded"
                        items={vpcFLs}
                        columnDefinitions={[
                          { id: "id", header: "ID", cell: (fl) => <span className="aws-mono">{fl.id}</span> },
                          { id: "traffic", header: "Traffic", cell: (fl) => fl.traffic_type },
                          { id: "lg", header: "Log group", cell: (fl) => <span className="aws-mono">{fl.log_group_name || fl.log_destination || "—"}</span> },
                          {
                            id: "act",
                            header: "Action",
                            cell: (fl) => (
                              <Button variant="inline-link" onClick={() => run("Deleted flow log", () => awsQuery("ec2", "DeleteFlowLogs", { "FlowLogId.1": fl.id }, activeRegion))}>
                                Delete
                              </Button>
                            ),
                          },
                        ]}
                      />
                    )}
                  </SpaceBetween>
                ),
              },
              {
                id: "tags",
                label: `Tags (${tagEntries.length})`,
                content: (
                  <SpaceBetween size="s">
                    <Button onClick={() => { setTagKey(""); setTagVal(""); setTagModal({ resId: v.id }); }}>
                      Add tag
                    </Button>
                    <Table
                      variant="embedded"
                      items={tagEntries.map(([k, val]) => ({ key: k, value: val }))}
                      columnDefinitions={[
                        { id: "k", header: "Key", cell: (t) => <span className="aws-mono">{t.key}</span> },
                        { id: "v", header: "Value", cell: (t) => t.value },
                        {
                          id: "d",
                          header: "Action",
                          cell: (t) => (
                            <Button variant="inline-link" onClick={() => run("Deleted tag", () => awsQuery("ec2", "DeleteTags", { "ResourceId.1": v.id, "Tag.1.Key": t.key }, activeRegion))}>
                              Delete
                            </Button>
                          ),
                        },
                      ]}
                      empty={<Box>No tags.</Box>}
                    />
                  </SpaceBetween>
                ),
              },
            ]}
          />
        ),
      });
    } else if (view === "subnets") {
      const s = subnets.find((x) => x.id === selectedId);
      if (!s) return;
      setSplitPanel({
        header: `Subnet: ${s.id}`,
        content: (
          <SpaceBetween size="s">
            <KeyValuePairs
              columns={3}
              items={[
                { label: "CIDR", value: <span className="aws-mono">{s.cidr_block}</span> },
                { label: "AZ", value: s.availability_zone },
                { label: "Auto-assign public IP", value: String(Boolean(s.map_public_ip_on_launch)) },
                { label: "Router IP (.1)", value: <span className="aws-mono">{s.router_ip || "—"}</span> },
                { label: "VPC DNS IP (.2)", value: <span className="aws-mono">{s.dns_ip || "—"}</span> },
              ]}
            />
            <Button
              onClick={() =>
                run("Updated subnet public IP setting", () =>
                  awsQuery("ec2", "ModifySubnetAttribute", {
                    SubnetId: s.id,
                    "MapPublicIpOnLaunch.Value": !s.map_public_ip_on_launch,
                  }),
                )
              }
            >
              {s.map_public_ip_on_launch ? "Disable auto-assign public IP" : "Enable auto-assign public IP"}
            </Button>
          </SpaceBetween>
        ),
      });
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedId, view, data]);

  if (view === "security-groups") return <SecurityGroupsPanel />;
  if (view === "eips") return <ElasticIPsPanel />;
  if (view === "reachability-analyzer") return <ReachabilityAnalyzerPanel />;

  return (
    <SpaceBetween size="l">
      <AccessDeniedAlert error={error} errors={data?.errors} />
      {view === "dashboard" && (
        <>
          <Header variant="h1" actions={<Button iconName="refresh" onClick={() => refetch()}>Refresh</Button>}><span className="aws-page-title-wrap"><ServiceIcon id="vpc" size="md" /><span>VPC Dashboard</span></span></Header>
          <Container header={<Header variant="h2">Resources by region ({activeRegion})</Header>}>
            <ColumnLayout columns={4} variant="text-grid">
              <div><Box variant="awsui-key-label">VPCs</Box><Link fontSize="heading-xl" onFollow={() => navigate("vpc", "vpcs")}>{vpcs.length}</Link></div>
              <div><Box variant="awsui-key-label">Subnets</Box><Link fontSize="heading-xl" onFollow={() => navigate("vpc", "subnets")}>{subnets.length}</Link></div>
              <div><Box variant="awsui-key-label">Route tables</Box><Link fontSize="heading-xl" onFollow={() => navigate("vpc", "route-tables")}>{rtbs.length}</Link></div>
              <div><Box variant="awsui-key-label">Internet gateways</Box><Link fontSize="heading-xl" onFollow={() => navigate("vpc", "igws")}>{igws.length}</Link></div>
              <div><Box variant="awsui-key-label">NAT gateways</Box><Link fontSize="heading-xl" onFollow={() => navigate("vpc", "nats")}>{nats.length}</Link></div>
              <div><Box variant="awsui-key-label">Endpoints (VPCE)</Box><Link fontSize="heading-xl" onFollow={() => navigate("vpc", "endpoints")}>{vpces.length}</Link></div>
              <div><Box variant="awsui-key-label">Security groups</Box><Link fontSize="heading-xl" onFollow={() => navigate("vpc", "security-groups")}>{sgs.length}</Link></div>
              <div><Box variant="awsui-key-label">Network ACLs</Box><Link fontSize="heading-xl" onFollow={() => navigate("vpc", "nacls")}>{nacls.length}</Link></div>
            </ColumnLayout>
          </Container>
        </>
      )}

      {view === "vpcs" && (
        <Table
          loading={isLoading}
          selectionType="single"
          selectedItems={vpcs.filter((v) => v.id === selectedId)}
          onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.id || null)}
          trackBy="id"
          filter={vpcCol.filterControl("Find VPCs")}
          pagination={vpcCol.paginationControl()}
          preferences={vpcCol.preferencesControl()}
          header={
            <Header
              variant="h1"
              counter={`(${vpcs.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => refetch()} />
                  <Button disabled={!selectedId} onClick={() => selectedId && run("Deleted VPC", () => awsQuery("ec2", "DeleteVpc", { VpcId: selectedId }))}>Delete</Button>
                  <Button
                    variant="primary"
                    onClick={() => {
                      setVpcCidr("10.0.0.0/16");
                      setVpcNameTag("");
                      setVpcMode("vpc-only");
                      setVpcAzCount("2");
                      setVpcPubCount("2");
                      setVpcPrivCount("2");
                      setVpcNatMode("none");
                      setVpcVpceMode("none");
                      setModal("vpc");
                    }}
                  >
                    Create VPC
                  </Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="vpc" size="md" /><span>Your VPCs</span></span>
            </Header>
          }
          items={vpcCol.pageItems}
          columnDefinitions={[
            { id: "id", header: "VPC ID", cell: (v) => <Link onFollow={() => setSelectedId(v.id)}><ResourceLabel type="vpc" name={<span className="aws-mono">{v.id}</span>} /></Link> },
            { id: "name", header: "Name", cell: (v) => v.tags?.Name || "—" },
            { id: "cidr", header: "IPv4 CIDR", cell: (v) => <span className="aws-mono">{v.cidr_block}</span> },
            { id: "state", header: "State", cell: (v) => <StatusIndicator type="success">{v.state}</StatusIndicator> },
          ]}
          empty={<Box textAlign="center">No VPCs yet.</Box>}
        />
      )}

      {view === "subnets" && (
        <Table
          loading={isLoading}
          selectionType="single"
          selectedItems={subnets.filter((s) => s.id === selectedId)}
          onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.id || null)}
          trackBy="id"
          filter={subCol.filterControl("Find subnets")}
          pagination={subCol.paginationControl()}
          preferences={subCol.preferencesControl()}
          header={
            <Header
              variant="h1"
              counter={`(${subnets.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button disabled={!selectedId} onClick={() => selectedId && run("Deleted subnet", () => awsQuery("ec2", "DeleteSubnet", { SubnetId: selectedId }))}>Delete</Button>
                  <Button variant="primary" onClick={() => { setParentVpc(vpcs[0]?.id || ""); setSubCidr("10.0.1.0/24"); setSubAz(`${activeRegion}a`); setModal("subnet"); }}>Create subnet</Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="vpc" size="md" /><span>Subnets</span></span>
            </Header>
          }
          items={subCol.pageItems}
          columnDefinitions={[
            { id: "id", header: "Subnet ID", cell: (s) => <Link onFollow={() => setSelectedId(s.id)}><ResourceLabel type="subnet" name={<span className="aws-mono">{s.id}</span>} /></Link> },
            { id: "vpc", header: "VPC ID", cell: (s) => <span className="aws-mono">{s.vpc_id}</span> },
            { id: "cidr", header: "IPv4 CIDR", cell: (s) => <span className="aws-mono">{s.cidr_block}</span> },
            { id: "az", header: "AZ", cell: (s) => s.availability_zone },
            { id: "pub", header: "Auto public IP", cell: (s) => s.map_public_ip_on_launch ? "Yes" : "No" },
          ]}
          empty={<Box textAlign="center">No subnets yet.</Box>}
        />
      )}

      {view === "route-tables" && (
        <Table
          loading={isLoading}
          selectionType="single"
          selectedItems={rtbs.filter((r) => r.id === selectedId)}
          onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.id || null)}
          trackBy="id"
          filter={rtbCol.filterControl("Find route tables")}
          pagination={rtbCol.paginationControl()}
          preferences={rtbCol.preferencesControl()}
          header={
            <Header
              variant="h1"
              counter={`(${rtbs.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button disabled={!selectedId} onClick={() => selectedId && run("Deleted route table", () => awsQuery("ec2", "DeleteRouteTable", { RouteTableId: selectedId }))}>Delete</Button>
                  <Button variant="primary" onClick={() => { setParentVpc(vpcs[0]?.id || ""); setModal("rtb"); }}>Create route table</Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="vpc" size="md" /><span>Route tables</span></span>
            </Header>
          }
          items={rtbCol.pageItems}
          columnDefinitions={[
            { id: "id", header: "Route table ID", cell: (r) => <Link onFollow={() => setSelectedId(r.id)}><ResourceLabel type="route-table" name={<span className="aws-mono">{r.id}</span>} /></Link> },
            { id: "vpc", header: "VPC ID", cell: (r) => <span className="aws-mono">{r.vpc_id}</span> },
            { id: "main", header: "Main", cell: (r) => r.is_main ? "Yes" : "No" },
            { id: "routes", header: "Routes", cell: (r) => r.routes?.length || 0 },
            { id: "subs", header: "Subnets", cell: (r) => r.subnet_ids?.length || 0 },
          ]}
        />
      )}

      {view === "igws" && (
        <Table
          loading={isLoading}
          selectionType="single"
          selectedItems={igws.filter((g) => g.id === selectedId)}
          onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.id || null)}
          trackBy="id"
          filter={igwCol.filterControl("Find internet gateways")}
          pagination={igwCol.paginationControl()}
          preferences={igwCol.preferencesControl()}
          header={
            <Header
              variant="h1"
              counter={`(${igws.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button
                    disabled={!selectedId || Boolean(igws.find((g) => g.id === selectedId)?.vpc_id)}
                    onClick={() => { setIgwAttachVpc(vpcs[0]?.id || ""); setModal("attach-igw"); }}
                  >
                    Attach to VPC
                  </Button>
                  <Button
                    disabled={!selectedId || !igws.find((g) => g.id === selectedId)?.vpc_id}
                    onClick={() => {
                      const g = igws.find((x) => x.id === selectedId);
                      if (g?.vpc_id) run("Detached IGW", () => awsQuery("ec2", "DetachInternetGateway", { InternetGatewayId: g.id, VpcId: g.vpc_id }));
                    }}
                  >
                    Detach
                  </Button>
                  <Button disabled={!selectedId} onClick={() => selectedId && run("Deleted IGW", () => awsQuery("ec2", "DeleteInternetGateway", { InternetGatewayId: selectedId }))}>Delete</Button>
                  <Button variant="primary" onClick={() => run("Created Internet gateway", () => awsQuery("ec2", "CreateInternetGateway"))}>Create internet gateway</Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="vpc" size="md" /><span>Internet gateways</span></span>
            </Header>
          }
          items={igwCol.pageItems}
          columnDefinitions={[
            { id: "id", header: "Internet gateway ID", cell: (g) => <ResourceLabel type="igw" name={<span className="aws-mono">{g.id}</span>} /> },
            { id: "state", header: "State", cell: (g) => <StatusIndicator type={g.vpc_id ? "success" : "stopped"}>{g.vpc_id ? "Attached" : "Detached"}</StatusIndicator> },
            { id: "vpc", header: "VPC ID", cell: (g) => g.vpc_id || "—" },
          ]}
          empty={<Box textAlign="center">No internet gateways yet.</Box>}
        />
      )}

      {view === "nats" && (
        <Table
          loading={isLoading}
          selectionType="single"
          selectedItems={nats.filter((n) => n.id === selectedId)}
          onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.id || null)}
          trackBy="id"
          filter={natCol.filterControl("Find NAT gateways")}
          pagination={natCol.paginationControl()}
          preferences={natCol.preferencesControl()}
          header={
            <Header
              variant="h1"
              counter={`(${nats.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button disabled={!selectedId} onClick={() => selectedId && run("Deleted NAT gateway", () => awsQuery("ec2", "DeleteNatGateway", { NatGatewayId: selectedId }))}>Delete</Button>
                  <Button variant="primary" onClick={() => { setNatVpc(""); setNatSubnet(subnets[0]?.id || ""); setModal("nat"); }}>Create NAT gateway</Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="vpc" size="md" /><span>NAT gateways</span></span>
            </Header>
          }
          items={natCol.pageItems}
          columnDefinitions={[
            { id: "id", header: "NAT gateway ID", cell: (n) => <ResourceLabel type="nat" name={<span className="aws-mono">{n.id}</span>} /> },
            { id: "vpc", header: "VPC ID", cell: (n) => n.vpc_id },
            { id: "sub", header: "Subnet ID", cell: (n) => n.subnet_id },
            { id: "ip", header: "Private IP", cell: (n) => n.private_ip },
            { id: "state", header: "State", cell: (n) => <StatusIndicator type="success">{n.state}</StatusIndicator> },
          ]}
          empty={<Box textAlign="center">No NAT gateways yet.</Box>}
        />
      )}

      {view === "peerings" && (
        <Table
          loading={isLoading}
          selectionType="single"
          selectedItems={peerings.filter((p) => p.id === selectedId)}
          onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.id || null)}
          trackBy="id"
          filter={peerCol.filterControl("Find peering connections")}
          pagination={peerCol.paginationControl()}
          preferences={peerCol.preferencesControl()}
          header={
            <Header
              variant="h1"
              counter={`(${peerings.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button
                    disabled={!selectedId || peerings.find((p) => p.id === selectedId)?.status === "active"}
                    onClick={() => selectedId && run("Accepted peering connection", () => awsQuery("ec2", "AcceptVpcPeeringConnection", { VpcPeeringConnectionId: selectedId }))}
                  >
                    Accept request
                  </Button>
                  <Button disabled={!selectedId} onClick={() => selectedId && run("Deleted peering", () => awsQuery("ec2", "DeleteVpcPeeringConnection", { VpcPeeringConnectionId: selectedId }))}>Delete</Button>
                  <Button variant="primary" onClick={() => { setParentVpc(vpcs[0]?.id || ""); setPeerTargetVpc(vpcs[1]?.id || vpcs[0]?.id || ""); setModal("peering"); }}>Create peering connection</Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="vpc" size="md" /><span>Peering connections</span></span>
            </Header>
          }
          items={peerCol.pageItems}
          columnDefinitions={[
            { id: "id", header: "Peering ID", cell: (p) => <ResourceLabel type="peering" name={<span className="aws-mono">{p.id}</span>} /> },
            { id: "req", header: "Requester VPC", cell: (p) => p.requester_vpc_id },
            { id: "acc", header: "Accepter VPC", cell: (p) => p.accepter_vpc_id },
            { id: "st", header: "Status", cell: (p) => <StatusIndicator type={p.status === "active" ? "success" : "pending"}>{p.status}</StatusIndicator> },
          ]}
          empty={<Box textAlign="center">No peering connections yet.</Box>}
        />
      )}

      {view === "endpoints" && (
        <Table
          loading={isLoading}
          selectionType="single"
          selectedItems={vpces.filter((v) => v.id === selectedId)}
          onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.id || null)}
          trackBy="id"
          filter={vpceCol.filterControl("Find VPC endpoints")}
          pagination={vpceCol.paginationControl()}
          preferences={vpceCol.preferencesControl()}
          header={
            <Header
              variant="h1"
              counter={`(${vpces.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button
                    disabled={!selectedId}
                    onClick={() => selectedId && run("Deleted VPC endpoint", () => awsQuery("ec2", "DeleteVpcEndpoints", { "VpcEndpointId.1": selectedId }))}
                  >
                    Delete
                  </Button>
                  <Button variant="primary" onClick={() => { setParentVpc(vpcs[0]?.id || ""); setVpceType("Gateway"); setVpceRtbIds([]); setVpceSubIds([]); setVpceSgIds([]); setVpceSvc(`com.amazonaws.${activeRegion}.s3`); setVpcePolicy(DEFAULT_VPCE_POLICY); setModal("vpce"); }}>
                    Create endpoint
                  </Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="vpce" size="md" /><span>VPC Endpoints</span></span>
            </Header>
          }
          items={vpceCol.pageItems}
          columnDefinitions={[
            { id: "id", header: "Endpoint ID", cell: (v) => <Link onFollow={() => setSelectedId(v.id)}><ResourceLabel type="vpce" name={<span className="aws-mono">{v.id}</span>} /></Link> },
            { id: "svc", header: "Service name", cell: (v) => <span className="aws-mono">{v.service_name}</span> },
            { id: "type", header: "Type", cell: (v) => v.type },
            { id: "vpc", header: "VPC ID", cell: (v) => v.vpc_id },
            { id: "ip", header: "ENI IP", cell: (v) => v.eni_ip || "—" },
            { id: "state", header: "State", cell: (v) => <StatusIndicator type="success">{v.state}</StatusIndicator> },
          ]}
          empty={<Box textAlign="center">No VPC endpoints yet.</Box>}
        />
      )}

      {view === "nacls" && (
        <Table
          loading={isLoading}
          selectionType="single"
          selectedItems={nacls.filter((n) => n.id === selectedId)}
          onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.id || null)}
          trackBy="id"
          filter={naclCol.filterControl("Find network ACLs")}
          pagination={naclCol.paginationControl()}
          preferences={naclCol.preferencesControl()}
          header={
            <Header
              variant="h1"
              counter={`(${nacls.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button disabled={!selectedId} onClick={() => selectedId && run("Deleted NACL", () => awsQuery("ec2", "DeleteNetworkAcl", { NetworkAclId: selectedId }))}>Delete</Button>
                  <Button variant="primary" onClick={() => { setParentVpc(vpcs[0]?.id || ""); setModal("nacl"); }}>Create network ACL</Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="vpc" size="md" /><span>Network ACLs (stateless)</span></span>
            </Header>
          }
          items={naclCol.pageItems}
          columnDefinitions={[
            { id: "id", header: "ACL ID", cell: (a) => <Link onFollow={() => setSelectedId(a.id)}><ResourceLabel type="nacl" name={<span className="aws-mono">{a.id}</span>} /></Link> },
            { id: "vpc", header: "VPC ID", cell: (a) => a.vpc_id },
            { id: "def", header: "Default", cell: (a) => a.is_default ? "Yes" : "No" },
            { id: "entries", header: "Rules", cell: (a) => a.entries?.length || 0 },
            { id: "subs", header: "Subnets", cell: (a) => a.subnet_ids?.length || 0 },
          ]}
        />
      )}

      {view === "flow-logs" && (
        <Table
          loading={isLoading}
          selectionType="single"
          selectedItems={flowLogs.filter((fl) => fl.id === selectedId)}
          onSelectionChange={({ detail }) => setSelectedId(detail.selectedItems[0]?.id || null)}
          trackBy="id"
          filter={flCol.filterControl("Find flow logs")}
          pagination={flCol.paginationControl()}
          preferences={flCol.preferencesControl()}
          header={
            <Header
              variant="h1"
              counter={`(${flowLogs.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => refetch()} />
                  <Button disabled={!selectedId} onClick={() => selectedId && run("Deleted flow log", () => awsQuery("ec2", "DeleteFlowLogs", { "FlowLogId.1": selectedId }, activeRegion))}>
                    Delete
                  </Button>
                  <Button variant="primary" onClick={() => { setFlResType("VPC"); setFlResId(vpcs[0]?.id || ""); setModal("flowlog"); }}>
                    Create flow log
                  </Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="vpc" size="md" /><span>Flow Logs</span></span>
            </Header>
          }
          items={flCol.pageItems}
          columnDefinitions={[
            { id: "id", header: "Flow log ID", cell: (fl) => <span className="aws-mono">{fl.id}</span> },
            { id: "res", header: "Resource ID", cell: (fl) => <span className="aws-mono">{fl.resource_id}</span> },
            { id: "type", header: "Traffic type", cell: (fl) => fl.traffic_type },
            { id: "lg", header: "Destination", cell: (fl) => <span className="aws-mono">{fl.log_group_name || fl.log_destination || "—"}</span> },
            { id: "st", header: "Status", cell: (fl) => <StatusIndicator type="success">{fl.status}</StatusIndicator> },
          ]}
          empty={<Box textAlign="center">No VPC Flow Logs configured.</Box>}
        />
      )}

      {/* Generic Create Modals */}
      <Modal
        visible={modal === "vpc"}
        onDismiss={() => setModal(null)}
        size={vpcMode === "vpc-and-more" ? "max" : "medium"}
        header="Create VPC"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setModal(null)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={() =>
                  run(vpcMode === "vpc-and-more" ? "Created VPC and resources" : "Created VPC", async () => {
                    const createVpcXml = await awsQuery("ec2", "CreateVpc", { CidrBlock: vpcCidr.trim() }, activeRegion);
                    const vpcId = extractXmlFirst(createVpcXml, "vpcId");
                    if (vpcId && vpcNameTag.trim()) {
                      await awsQuery("ec2", "CreateTags", { "ResourceId.1": vpcId, "Tag.1.Key": "Name", "Tag.1.Value": vpcNameTag.trim() }, activeRegion);
                    }
                    if (vpcMode === "vpc-and-more" && vpcId) {
                      const plan = buildVpcAndMorePlan({
                        cidr: vpcCidr,
                        namePrefix: vpcNameTag,
                        region: activeRegion,
                        azCount: Number(vpcAzCount),
                        pubCount: Number(vpcPubCount),
                        privCount: Number(vpcPrivCount),
                        natMode: vpcNatMode,
                        vpceMode: vpcVpceMode,
                      });
                      const createdPubSubIds: string[] = [];
                      for (const s of plan.publicSubnets) {
                        const sXml = await awsQuery(
                          "ec2",
                          "CreateSubnet",
                          { VpcId: vpcId, CidrBlock: s.cidr_block, AvailabilityZone: s.availability_zone },
                          activeRegion,
                        );
                        const sid = extractXmlFirst(sXml, "subnetId");
                        if (sid) {
                          createdPubSubIds.push(sid);
                          if (s.tags?.Name) {
                            await awsQuery("ec2", "CreateTags", { "ResourceId.1": sid, "Tag.1.Key": "Name", "Tag.1.Value": s.tags.Name }, activeRegion);
                          }
                          await awsQuery("ec2", "ModifySubnetAttribute", { SubnetId: sid, "MapPublicIpOnLaunch.Value": true }, activeRegion);
                        }
                      }
                      const createdPrivSubIds: string[] = [];
                      for (const s of plan.privateSubnets) {
                        const sXml = await awsQuery(
                          "ec2",
                          "CreateSubnet",
                          { VpcId: vpcId, CidrBlock: s.cidr_block, AvailabilityZone: s.availability_zone },
                          activeRegion,
                        );
                        const sid = extractXmlFirst(sXml, "subnetId");
                        if (sid) {
                          createdPrivSubIds.push(sid);
                          if (s.tags?.Name) {
                            await awsQuery("ec2", "CreateTags", { "ResourceId.1": sid, "Tag.1.Key": "Name", "Tag.1.Value": s.tags.Name }, activeRegion);
                          }
                        }
                      }
                      let igwId = "";
                      if (createdPubSubIds.length > 0) {
                        const igwXml = await awsQuery("ec2", "CreateInternetGateway", {}, activeRegion);
                        igwId = extractXmlFirst(igwXml, "internetGatewayId") || "";
                        if (igwId) {
                          await awsQuery("ec2", "AttachInternetGateway", { InternetGatewayId: igwId, VpcId: vpcId }, activeRegion);
                        }
                      }
                      const createdRtbIds: string[] = [];
                      if (createdPubSubIds.length > 0) {
                        const rtbXml = await awsQuery("ec2", "CreateRouteTable", { VpcId: vpcId }, activeRegion);
                        const pubRtbId = extractXmlFirst(rtbXml, "routeTableId") || "";
                        if (pubRtbId) {
                          createdRtbIds.push(pubRtbId);
                          if (igwId) {
                            await awsQuery("ec2", "CreateRoute", { RouteTableId: pubRtbId, DestinationCidrBlock: "0.0.0.0/0", GatewayId: igwId }, activeRegion);
                          }
                          for (const sid of createdPubSubIds) {
                            await awsQuery("ec2", "AssociateRouteTable", { RouteTableId: pubRtbId, SubnetId: sid }, activeRegion);
                          }
                        }
                      }
                      let natId = "";
                      if (vpcNatMode === "1-az" && createdPubSubIds.length > 0) {
                        const natXml = await awsQuery("ec2", "CreateNatGateway", { SubnetId: createdPubSubIds[0] }, activeRegion);
                        natId = extractXmlFirst(natXml, "natGatewayId") || "";
                      }
                      if (createdPrivSubIds.length > 0) {
                        const rtbXml = await awsQuery("ec2", "CreateRouteTable", { VpcId: vpcId }, activeRegion);
                        const privRtbId = extractXmlFirst(rtbXml, "routeTableId") || "";
                        if (privRtbId) {
                          createdRtbIds.push(privRtbId);
                          if (natId) {
                            await awsQuery("ec2", "CreateRoute", { RouteTableId: privRtbId, DestinationCidrBlock: "0.0.0.0/0", NatGatewayId: natId }, activeRegion);
                          }
                          for (const sid of createdPrivSubIds) {
                            await awsQuery("ec2", "AssociateRouteTable", { RouteTableId: privRtbId, SubnetId: sid }, activeRegion);
                          }
                        }
                      }
                      if (vpcVpceMode === "s3-gateway" && createdRtbIds.length > 0) {
                        const params: Record<string, string> = {
                          VpcId: vpcId,
                          ServiceName: `com.amazonaws.${activeRegion}.s3`,
                          VpcEndpointType: "Gateway",
                        };
                        createdRtbIds.forEach((id, i) => {
                          params[`RouteTableId.${i + 1}`] = id;
                        });
                        await awsQuery("ec2", "CreateVpcEndpoint", params, activeRegion);
                      }
                    }
                    setModal(null);
                  })
                }
              >
                Create VPC
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Resources to create">
            <Tiles
              value={vpcMode}
              onChange={({ detail }) => setVpcMode(detail.value as "vpc-only" | "vpc-and-more")}
              columns={2}
              items={[
                { value: "vpc-only", label: "VPC only", description: "Create a bare VPC with an IPv4 CIDR block." },
                { value: "vpc-and-more", label: "VPC and more", description: "Provision VPC, subnets, route tables, IGW, and optional NAT / S3 endpoint." },
              ]}
            />
          </FormField>
          <ColumnLayout columns={vpcMode === "vpc-and-more" ? 2 : 1}>
            <FormField label={vpcMode === "vpc-and-more" ? "Name tag auto-generation prefix" : "Name tag (optional)"}>
              <Input value={vpcNameTag} onChange={({ detail }) => setVpcNameTag(detail.value)} placeholder="prod-vpc" />
            </FormField>
            <FormField label="IPv4 CIDR block">
              <Input value={vpcCidr} onChange={({ detail }) => setVpcCidr(detail.value)} />
            </FormField>
          </ColumnLayout>
          {vpcMode === "vpc-and-more" && (() => {
            const preview = buildVpcAndMorePlan({
              cidr: vpcCidr,
              namePrefix: vpcNameTag,
              region: activeRegion,
              azCount: Number(vpcAzCount),
              pubCount: Number(vpcPubCount),
              privCount: Number(vpcPrivCount),
              natMode: vpcNatMode,
              vpceMode: vpcVpceMode,
            });
            return (
              <SpaceBetween size="m">
                <ColumnLayout columns={3}>
                  <FormField label="Number of Availability Zones">
                    <Select
                      selectedOption={{ value: vpcAzCount, label: vpcAzCount }}
                      onChange={({ detail }) => setVpcAzCount(detail.selectedOption.value || "2")}
                      options={["1", "2", "3"].map((v) => ({ value: v, label: v }))}
                    />
                  </FormField>
                  <FormField label="Public subnets">
                    <Select
                      selectedOption={{ value: vpcPubCount, label: vpcPubCount }}
                      onChange={({ detail }) => setVpcPubCount(detail.selectedOption.value || "2")}
                      options={["0", "1", "2", "3"].map((v) => ({ value: v, label: v }))}
                    />
                  </FormField>
                  <FormField label="Private subnets">
                    <Select
                      selectedOption={{ value: vpcPrivCount, label: vpcPrivCount }}
                      onChange={({ detail }) => setVpcPrivCount(detail.selectedOption.value || "2")}
                      options={["0", "1", "2", "3"].map((v) => ({ value: v, label: v }))}
                    />
                  </FormField>
                </ColumnLayout>
                <ColumnLayout columns={2}>
                  <FormField label="NAT gateways">
                    <Select
                      selectedOption={{ value: vpcNatMode, label: vpcNatMode === "1-az" ? "In 1 AZ" : "None" }}
                      onChange={({ detail }) => setVpcNatMode((detail.selectedOption.value as "none" | "1-az") || "none")}
                      options={[
                        { value: "none", label: "None" },
                        { value: "1-az", label: "In 1 AZ" },
                      ]}
                    />
                  </FormField>
                  <FormField label="VPC endpoints">
                    <Select
                      selectedOption={{ value: vpcVpceMode, label: vpcVpceMode === "s3-gateway" ? "S3 Gateway" : "None" }}
                      onChange={({ detail }) => setVpcVpceMode((detail.selectedOption.value as "none" | "s3-gateway") || "none")}
                      options={[
                        { value: "none", label: "None" },
                        { value: "s3-gateway", label: "S3 Gateway" },
                      ]}
                    />
                  </FormField>
                </ColumnLayout>
                <VpcResourceMap
                  vpc={preview.vpc}
                  subnets={preview.subnets}
                  routeTables={preview.routeTables}
                  igws={preview.igws}
                  nats={preview.nats}
                  vpces={preview.vpces}
                  peerings={[]}
                />
              </SpaceBetween>
            );
          })()}
        </SpaceBetween>
      </Modal>

      <Modal
        visible={modal === "subnet"}
        onDismiss={() => setModal(null)}
        header="Create subnet"
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setModal(null)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => run("Created subnet", async () => { await awsQuery("ec2", "CreateSubnet", { VpcId: parentVpc, CidrBlock: subCidr, AvailabilityZone: subAz }); setModal(null); })}>Create subnet</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          <FormField label="VPC"><Select selectedOption={parentVpc ? { value: parentVpc, label: parentVpc } : null} onChange={({ detail }) => setParentVpc(detail.selectedOption.value || "")} options={vpcs.map((v) => ({ value: v.id, label: `${v.id} (${v.cidr_block})` }))} /></FormField>
          <FormField label="IPv4 CIDR block"><Input value={subCidr} onChange={({ detail }) => setSubCidr(detail.value)} /></FormField>
          <FormField label="Availability Zone"><Input value={subAz} onChange={({ detail }) => setSubAz(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={modal === "rtb" || modal === "nacl"}
        onDismiss={() => setModal(null)}
        header={modal === "rtb" ? "Create route table" : "Create network ACL"}
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setModal(null)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => run(modal === "rtb" ? "Created route table" : "Created NACL", async () => { await awsQuery("ec2", modal === "rtb" ? "CreateRouteTable" : "CreateNetworkAcl", { VpcId: parentVpc }); setModal(null); })}>Create</Button></SpaceBetween></Box>}
      >
        <FormField label="VPC"><Select selectedOption={parentVpc ? { value: parentVpc, label: parentVpc } : null} onChange={({ detail }) => setParentVpc(detail.selectedOption.value || "")} options={vpcs.map((v) => ({ value: v.id, label: `${v.id} (${v.cidr_block})` }))} /></FormField>
      </Modal>

      <Modal
        visible={modal === "attach-igw"}
        onDismiss={() => setModal(null)}
        header={`Attach ${selectedId} to VPC`}
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setModal(null)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => run("Attached IGW", async () => { await awsQuery("ec2", "AttachInternetGateway", { InternetGatewayId: selectedId || "", VpcId: igwAttachVpc }); setModal(null); })}>Attach</Button></SpaceBetween></Box>}
      >
        <FormField label="VPC"><Select selectedOption={igwAttachVpc ? { value: igwAttachVpc, label: igwAttachVpc } : null} onChange={({ detail }) => setIgwAttachVpc(detail.selectedOption.value || "")} options={vpcs.map((v) => ({ value: v.id, label: `${v.id} (${v.cidr_block})` }))} /></FormField>
      </Modal>

      <Modal
        visible={modal === "nat"}
        onDismiss={() => setModal(null)}
        header="Create NAT gateway"
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setModal(null)}>Cancel</Button><Button variant="primary" loading={busy} disabled={!natSubnet} onClick={() => run("Created NAT gateway", async () => { await awsQuery("ec2", "CreateNatGateway", { SubnetId: natSubnet }); setModal(null); })}>Create</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          <FormField label="VPC filter (optional)">
            <Select
              selectedOption={natVpc ? { value: natVpc, label: natVpc } : { value: "", label: "All VPCs" }}
              onChange={({ detail }) => {
                const nextVpc = detail.selectedOption.value || "";
                setNatVpc(nextVpc);
                const firstSub = subnets.find((s) => !nextVpc || s.vpc_id === nextVpc);
                setNatSubnet(firstSub?.id || "");
              }}
              options={[{ value: "", label: "All VPCs" }, ...vpcs.map((v) => ({ value: v.id, label: `${v.id} (${v.cidr_block})` }))]}
            />
          </FormField>
          <FormField label="Subnet"><Select selectedOption={natSubnet ? { value: natSubnet, label: natSubnet } : null} onChange={({ detail }) => setNatSubnet(detail.selectedOption.value || "")} options={subnets.filter((s) => !natVpc || s.vpc_id === natVpc).map((s) => ({ value: s.id, label: `${s.id} (${s.cidr_block})` }))} /></FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={modal === "peering"}
        onDismiss={() => setModal(null)}
        header="Create VPC peering connection"
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setModal(null)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => run("Created peering request", async () => { await awsQuery("ec2", "CreateVpcPeeringConnection", { VpcId: parentVpc, PeerVpcId: peerTargetVpc }); setModal(null); })}>Create</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          <FormField label="Requester VPC"><Select selectedOption={parentVpc ? { value: parentVpc, label: parentVpc } : null} onChange={({ detail }) => setParentVpc(detail.selectedOption.value || "")} options={vpcs.map((v) => ({ value: v.id, label: v.id }))} /></FormField>
          <FormField label="Accepter VPC"><Select selectedOption={peerTargetVpc ? { value: peerTargetVpc, label: peerTargetVpc } : null} onChange={({ detail }) => setPeerTargetVpc(detail.selectedOption.value || "")} options={vpcs.map((v) => ({ value: v.id, label: v.id }))} /></FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={modal === "vpce"}
        onDismiss={() => setModal(null)}
        header="Create VPC Endpoint"
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setModal(null)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => run("Created VPC endpoint", async () => { JSON.parse(vpcePolicy); const params: Record<string, string | boolean> = { VpcId: parentVpc, ServiceName: vpceSvc, VpcEndpointType: vpceType, PrivateDnsEnabled: vpcePrivDns, PolicyDocument: vpcePolicy }; if (vpceType === "Gateway") { vpceRtbIds.forEach((id, i) => { params[`RouteTableId.${i + 1}`] = id; }); } else { vpceSubIds.forEach((id, i) => { params[`SubnetId.${i + 1}`] = id; }); vpceSgIds.forEach((id, i) => { params[`SecurityGroupId.${i + 1}`] = id; }); } await awsQuery("ec2", "CreateVpcEndpoint", params); setModal(null); })}>Create endpoint</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          <FormField label="VPC"><Select selectedOption={parentVpc ? { value: parentVpc, label: parentVpc } : null} onChange={({ detail }) => setParentVpc(detail.selectedOption.value || "")} options={vpcs.map((v) => ({ value: v.id, label: v.id }))} /></FormField>
          <FormField label="Service name"><Input value={vpceSvc} onChange={({ detail }) => setVpceSvc(detail.value)} placeholder={`com.amazonaws.${activeRegion}.s3`} /></FormField>
          <FormField label="Endpoint type">
            <Select selectedOption={{ value: vpceType, label: vpceType }} onChange={({ detail }) => setVpceType(detail.selectedOption.value || "Gateway")} options={[{ value: "Gateway", label: "Gateway (S3)" }, { value: "Interface", label: "Interface (KMS, STS, SSM, Secrets, Logs)" }]} />
          </FormField>
          {vpceType === "Gateway" ? (
            <FormField label="Route tables">
              <Multiselect selectedOptions={vpceRtbIds.map((id) => ({ value: id, label: id }))} onChange={({ detail }) => setVpceRtbIds(detail.selectedOptions.map((o) => o.value || ""))} options={rtbs.filter((r) => r.vpc_id === parentVpc).map((r) => ({ value: r.id, label: r.id }))} />
            </FormField>
          ) : (
            <>
              <FormField label="Subnets">
                <Multiselect selectedOptions={vpceSubIds.map((id) => ({ value: id, label: id }))} onChange={({ detail }) => setVpceSubIds(detail.selectedOptions.map((o) => o.value || ""))} options={subnets.filter((s) => s.vpc_id === parentVpc).map((s) => ({ value: s.id, label: `${s.id} (${s.cidr_block})` }))} />
              </FormField>
              <FormField label="Security groups">
                <Multiselect selectedOptions={vpceSgIds.map((id) => ({ value: id, label: id }))} onChange={({ detail }) => setVpceSgIds(detail.selectedOptions.map((o) => o.value || ""))} options={sgs.filter((g) => g.vpc_id === parentVpc).map((g) => ({ value: g.id, label: `${g.name} (${g.id})` }))} />
              </FormField>
              <Checkbox checked={vpcePrivDns} onChange={({ detail }) => setVpcePrivDns(detail.checked)}>Enable private DNS name</Checkbox>
            </>
          )}
          <FormField label="Endpoint policy JSON"><Textarea rows={6} className="aws-code-editor" value={vpcePolicy} onChange={({ detail }) => setVpcePolicy(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={vpceEditPolicy !== null}
        onDismiss={() => setVpceEditPolicy(null)}
        header={`Edit endpoint policy: ${vpceEditPolicy?.id}`}
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setVpceEditPolicy(null)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => vpceEditPolicy && run("Updated VPCE policy", async () => { JSON.parse(vpceEditPolicy.doc); await awsQuery("ec2", "ModifyVpcEndpoint", { VpcEndpointId: vpceEditPolicy.id, PolicyDocument: vpceEditPolicy.doc }); setVpceEditPolicy(null); })}>Save policy</Button></SpaceBetween></Box>}
      >
        <Textarea rows={12} className="aws-code-editor" value={vpceEditPolicy?.doc || ""} onChange={({ detail }) => setVpceEditPolicy((p) => p ? { ...p, doc: detail.value } : null)} />
      </Modal>

      <Modal
        visible={routeModal !== null}
        onDismiss={() => { setRouteModal(null); setRouteIsReplace(false); }}
        header={routeIsReplace ? "Replace route" : "Add / Replace route"}
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => { setRouteModal(null); setRouteIsReplace(false); }}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => routeModal && run(routeIsReplace ? "Replaced route" : "Saved route", async () => { const tgt = routeTarget.trim(); const params: Record<string, string> = { RouteTableId: routeModal.rtbId, DestinationCidrBlock: routeDst.trim() }; if (tgt.startsWith("nat-")) params.NatGatewayId = tgt; else if (tgt.startsWith("pcx-")) params.VpcPeeringConnectionId = tgt; else if (tgt.startsWith("vpce-")) params.VpcEndpointId = tgt; else if (tgt.startsWith("tgw-")) params.TransitGatewayId = tgt; else params.GatewayId = tgt; await awsQuery("ec2", routeIsReplace ? "ReplaceRoute" : "CreateRoute", params, activeRegion); setRouteModal(null); setRouteIsReplace(false); })}>Save route</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          <FormField label="Destination CIDR"><Input value={routeDst} onChange={({ detail }) => setRouteDst(detail.value)} /></FormField>
          <FormField label="Target ID (igw-..., nat-..., pcx-..., vpce-..., tgw-...)">
            <Input value={routeTarget} onChange={({ detail }) => setRouteTarget(detail.value)} placeholder={igws[0]?.id || "igw-..."} />
          </FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={assocSubModal !== null}
        onDismiss={() => setAssocSubModal(null)}
        header="Associate subnet"
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setAssocSubModal(null)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => assocSubModal && run("Associated subnet", async () => { if (assocSubModal.kind === "rtb") { await awsQuery("ec2", "AssociateRouteTable", { RouteTableId: assocSubModal.id, SubnetId: assocSubId }); } else { await awsQuery("ec2", "ReplaceNetworkAclAssociation", { NetworkAclId: assocSubModal.id, SubnetId: assocSubId }); } setAssocSubModal(null); })}>Associate</Button></SpaceBetween></Box>}
      >
        <FormField label="Subnet"><Select selectedOption={assocSubId ? { value: assocSubId, label: assocSubId } : null} onChange={({ detail }) => setAssocSubId(detail.selectedOption.value || "")} options={subnets.filter((s) => !assocSubModal?.vpcId || s.vpc_id === assocSubModal.vpcId).map((s) => ({ value: s.id, label: `${s.id} (${s.cidr_block})` }))} /></FormField>
      </Modal>

      <Modal
        visible={naclRuleModal !== null}
        onDismiss={() => setNaclRuleModal(null)}
        header={`Add / Replace ${naclRuleModal?.egress ? "outbound" : "inbound"} NACL entry`}
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setNaclRuleModal(null)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => naclRuleModal && run("Saved NACL entry", async () => { await awsQuery("ec2", "CreateNetworkAclEntry", { NetworkAclId: naclRuleModal.aclId, RuleNumber: naclRuleNum, Protocol: naclProto, RuleAction: naclAction, Egress: naclRuleModal.egress, CidrBlock: naclCidr, "PortRange.From": naclFrom, "PortRange.To": naclTo }); setNaclRuleModal(null); })}>Save entry</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          <ColumnLayout columns={2}>
            <FormField label="Rule number"><Input value={naclRuleNum} onChange={({ detail }) => setNaclRuleNum(detail.value)} /></FormField>
            <FormField label="Action">
              <Select selectedOption={{ value: naclAction, label: naclAction }} onChange={({ detail }) => setNaclAction(detail.selectedOption.value || "allow")} options={[{ value: "allow", label: "Allow" }, { value: "deny", label: "Deny" }]} />
            </FormField>
          </ColumnLayout>
          <ColumnLayout columns={3}>
            <FormField label="Protocol">
              <Select selectedOption={{ value: naclProto, label: naclProto }} onChange={({ detail }) => setNaclProto(detail.selectedOption.value || "6")} options={[{ value: "6", label: "TCP (6)" }, { value: "17", label: "UDP (17)" }, { value: "1", label: "ICMP (1)" }, { value: "-1", label: "All (-1)" }]} />
            </FormField>
            <FormField label="From port"><Input value={naclFrom} onChange={({ detail }) => setNaclFrom(detail.value)} /></FormField>
            <FormField label="To port"><Input value={naclTo} onChange={({ detail }) => setNaclTo(detail.value)} /></FormField>
          </ColumnLayout>
          <FormField label="CIDR block"><Input value={naclCidr} onChange={({ detail }) => setNaclCidr(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={modal === "flowlog"}
        onDismiss={() => setModal(null)}
        header="Create Flow Log"
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setModal(null)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => run("Created flow log", async () => { await awsQuery("ec2", "CreateFlowLogs", { ResourceType: flResType, "ResourceId.1": flResId, TrafficType: flTraffic, LogDestinationType: "cloud-watch-logs", LogGroupName: flLogGroup }, activeRegion); setModal(null); })}>Create flow log</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          <FormField label="Resource type">
            <Select selectedOption={{ value: flResType, label: flResType }} onChange={({ detail }) => setFlResType(detail.selectedOption.value || "VPC")} options={[{ value: "VPC", label: "VPC" }, { value: "Subnet", label: "Subnet" }]} />
          </FormField>
          <FormField label="Resource ID">
            <Input value={flResId} onChange={({ detail }) => setFlResId(detail.value)} placeholder="vpc-..." />
          </FormField>
          <FormField label="Traffic filter">
            <Select selectedOption={{ value: flTraffic, label: flTraffic }} onChange={({ detail }) => setFlTraffic(detail.selectedOption.value || "ALL")} options={[{ value: "ALL", label: "All" }, { value: "ACCEPT", label: "Accept" }, { value: "REJECT", label: "Reject" }]} />
          </FormField>
          <FormField label="CloudWatch log group">
            <Input value={flLogGroup} onChange={({ detail }) => setFlLogGroup(detail.value)} />
          </FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={tagModal !== null}
        onDismiss={() => setTagModal(null)}
        header={`Add tag to ${tagModal?.resId || ""}`}
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setTagModal(null)}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => tagModal && run("Saved tag", async () => { await awsQuery("ec2", "CreateTags", { "ResourceId.1": tagModal.resId, "Tag.1.Key": tagKey.trim(), "Tag.1.Value": tagVal }, activeRegion); setTagModal(null); })}>Save tag</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          <FormField label="Key"><Input value={tagKey} onChange={({ detail }) => setTagKey(detail.value)} /></FormField>
          <FormField label="Value"><Input value={tagVal} onChange={({ detail }) => setTagVal(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={vpceModify !== null}
        onDismiss={() => setVpceModify(null)}
        header={`Modify VPC Endpoint: ${vpceModify?.id || ""}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setVpceModify(null)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={() =>
                  vpceModify &&
                  run("Modified VPC endpoint", async () => {
                    const params: Record<string, string | boolean> = { VpcEndpointId: vpceModify.id };
                    if (vpceModify.type === "Gateway") {
                      vpceModify.rtbIds.filter((id) => !vpceModify.origRtbIds.includes(id)).forEach((id, i) => { params[`AddRouteTableId.${i + 1}`] = id; });
                      vpceModify.origRtbIds.filter((id) => !vpceModify.rtbIds.includes(id)).forEach((id, i) => { params[`RemoveRouteTableId.${i + 1}`] = id; });
                    } else {
                      vpceModify.subIds.filter((id) => !vpceModify.origSubIds.includes(id)).forEach((id, i) => { params[`AddSubnetId.${i + 1}`] = id; });
                      vpceModify.origSubIds.filter((id) => !vpceModify.subIds.includes(id)).forEach((id, i) => { params[`RemoveSubnetId.${i + 1}`] = id; });
                      vpceModify.sgIds.filter((id) => !vpceModify.origSgIds.includes(id)).forEach((id, i) => { params[`AddSecurityGroupId.${i + 1}`] = id; });
                      vpceModify.origSgIds.filter((id) => !vpceModify.sgIds.includes(id)).forEach((id, i) => { params[`RemoveSecurityGroupId.${i + 1}`] = id; });
                      params.PrivateDnsEnabled = vpceModify.privDns;
                    }
                    await awsQuery("ec2", "ModifyVpcEndpoint", params, activeRegion);
                    setVpceModify(null);
                  })
                }
              >
                Save changes
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        {vpceModify && (
          <SpaceBetween size="m">
            {vpceModify.type === "Gateway" ? (
              <FormField label="Route tables">
                <Multiselect
                  selectedOptions={vpceModify.rtbIds.map((id) => ({ value: id, label: id }))}
                  onChange={({ detail }) => setVpceModify((m) => m ? { ...m, rtbIds: detail.selectedOptions.map((o) => o.value || "") } : null)}
                  options={rtbs.filter((r) => r.vpc_id === vpceModify.vpcId).map((r) => ({ value: r.id, label: `${r.id} (${r.vpc_id})` }))}
                />
              </FormField>
            ) : (
              <>
                <FormField label="Subnets">
                  <Multiselect
                    selectedOptions={vpceModify.subIds.map((id) => ({ value: id, label: id }))}
                    onChange={({ detail }) => setVpceModify((m) => m ? { ...m, subIds: detail.selectedOptions.map((o) => o.value || "") } : null)}
                    options={subnets.filter((s) => s.vpc_id === vpceModify.vpcId).map((s) => ({ value: s.id, label: `${s.id} (${s.cidr_block})` }))}
                  />
                </FormField>
                <FormField label="Security groups">
                  <Multiselect
                    selectedOptions={vpceModify.sgIds.map((id) => ({ value: id, label: id }))}
                    onChange={({ detail }) => setVpceModify((m) => m ? { ...m, sgIds: detail.selectedOptions.map((o) => o.value || "") } : null)}
                    options={sgs.filter((g) => g.vpc_id === vpceModify.vpcId).map((g) => ({ value: g.id, label: `${g.name} (${g.id})` }))}
                  />
                </FormField>
                <Checkbox checked={vpceModify.privDns} onChange={({ detail }) => setVpceModify((m) => m ? { ...m, privDns: detail.checked } : null)}>
                  Enable private DNS name
                </Checkbox>
              </>
            )}
          </SpaceBetween>
        )}
      </Modal>
    </SpaceBetween>
  );
}
