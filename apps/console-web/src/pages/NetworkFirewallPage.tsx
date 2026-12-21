import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { AwsConfirmDeleteModal, AwsCopyableValue, AwsCreatePage, AwsInfoLink, AwsSubnetMultiselect, AwsVpcSelect, useAwsCollection, type AwsColumnDef } from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";
import { useVPCOverview } from "./VPCPage";

interface Firewall { FirewallName?: string; FirewallArn?: string; VpcId?: string; FirewallPolicyArn?: string; FirewallStatus?: { Status?: string; SyncStates?: Record<string, { Attachment?: { EndpointId?: string; Status?: string } }> }; }
interface PolicySummary { Name?: string; Arn?: string; }
interface RuleGroupSummary { Name?: string; Arn?: string; }

export function NetworkFirewallPage() {
  useLayoutContentType("table");
  const { activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const [tab, setTab] = useState("firewalls");

  const q = useQuery({ queryKey: ["network-firewall", activeRegion], queryFn: () => awsJson<{ Firewalls?: Firewall[] }>("network-firewall", "NetworkFirewall_20201112", "ListFirewalls", {}, "1.1", activeRegion) });
  const polQ = useQuery({ queryKey: ["network-firewall", "policies", activeRegion], queryFn: () => awsJson<{ FirewallPolicies?: PolicySummary[] }>("network-firewall", "NetworkFirewall_20201112", "ListFirewallPolicies", {}, "1.1", activeRegion) });
  const rgQ = useQuery({ queryKey: ["network-firewall", "rulegroups", activeRegion], queryFn: () => awsJson<{ RuleGroups?: RuleGroupSummary[] }>("network-firewall", "NetworkFirewall_20201112", "ListRuleGroups", {}, "1.1", activeRegion) });

  const firewalls = useMemo(() => q.data?.Firewalls ?? [], [q.data?.Firewalls]);
  const policies = useMemo(() => polQ.data?.FirewallPolicies ?? [], [polQ.data?.FirewallPolicies]);
  const ruleGroups = useMemo(() => rgQ.data?.RuleGroups ?? [], [rgQ.data?.RuleGroups]);

  const vpcQ = useVPCOverview();
  const vpcs = vpcQ.data?.vpcs ?? [];
  const subnets = vpcQ.data?.subnets ?? [];

  const columns = useMemo<AwsColumnDef<Firewall>[]>(() => [
    { id: "name", header: "Firewall name", alwaysVisible: true, cell: (f) => f.FirewallName || "—" },
    { id: "status", header: "Status", cell: (f) => <StatusIndicator type="success">{f.FirewallStatus?.Status || "READY"}</StatusIndicator> },
    { id: "vpc", header: "VPC", cell: (f) => f.VpcId || "—" },
    { id: "arn", header: "ARN", cell: (f) => <AwsCopyableValue value={f.FirewallArn} copyLabel="ARN" /> },
  ], []);
  const col = useAwsCollection<Firewall>({ items: firewalls, columnDefinitions: columns, trackBy: (f) => f.FirewallArn || f.FirewallName || "", storageKey: "networkfirewall.firewalls", selectionType: "single", emptyTitle: "No Network Firewalls" });

  const sel = col.selectedItems[0];
  useEffect(() => {
    if (tab === "firewalls" && sel) {
      const states = Object.entries(sel.FirewallStatus?.SyncStates ?? {});
      setSplitPanel({
        header: `Firewall: ${sel.FirewallName}`,
        content: (
          <SpaceBetween size="m">
            <KeyValuePairs columns={2} items={[
              { label: "VPC", value: sel.VpcId || "—" },
              { label: "Status", value: sel.FirewallStatus?.Status || "READY" },
              { label: "Policy ARN", value: <AwsCopyableValue value={sel.FirewallPolicyArn} copyLabel="Policy ARN" /> },
            ]} />
            {states.length > 0 && (
              <Box>
                <strong>Endpoints: </strong>
                {states.map(([az, st]) => `${az}: ${st.Attachment?.EndpointId || "—"} (${st.Attachment?.Status || "READY"})`).join(" · ")}
              </Box>
            )}
          </SpaceBetween>
        ),
      });
    } else {
      clearSplitPanel();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [tab, sel]);

  const [createMode, setCreateMode] = useState<"none" | "fw" | "pol" | "rg">("none");
  const [fwName, setFwName] = useState("");
  const [vpcId, setVpcId] = useState("");
  const [fwSubnets, setFwSubnets] = useState<string[]>([]);
  const [policyName, setPolicyName] = useState("");
  const [selectedPolArn, setSelectedPolArn] = useState("");
  const [rgName, setRgName] = useState("");
  const [rgMode, setRgMode] = useState<"DENYLIST" | "ALLOWLIST">("DENYLIST");
  const [rgDomains, setRgDomains] = useState(".evil.example\n.malware.local");
  const [deleteTarget, setDeleteTarget] = useState<Firewall | null>(null);
  const [busy, setBusy] = useState(false);
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const handleCreateFW = async () => {
    if (!fwName.trim() || !vpcId.trim()) return;
    setBusy(true);
    try {
      let polArn = selectedPolArn;
      if (!polArn && policyName.trim()) {
        const pol = await awsJson<{ FirewallPolicyResponse?: { FirewallPolicyArn?: string } }>("network-firewall", "NetworkFirewall_20201112", "CreateFirewallPolicy", { FirewallPolicyName: policyName.trim() }, "1.1", activeRegion);
        polArn = pol.FirewallPolicyResponse?.FirewallPolicyArn || "";
      }
      await awsJson("network-firewall", "NetworkFirewall_20201112", "CreateFirewall", {
        FirewallName: fwName.trim(),
        VpcId: vpcId.trim(),
        FirewallPolicyArn: polArn,
        SubnetMappings: fwSubnets.map((SubnetId) => ({ SubnetId })),
      }, "1.1", activeRegion);
      notifySuccess(`Created firewall ${fwName.trim()}`);
      setCreateMode("none");
      setFwName("");
      setVpcId("");
      setFwSubnets([]);
      setPolicyName("");
      await qc.invalidateQueries({ queryKey: ["network-firewall"] });
    } catch (e) {
      notifyError("Create firewall failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleCreateRG = async () => {
    setBusy(true);
    try {
      const targets = rgDomains.split("\n").map((s) => s.trim()).filter(Boolean);
      await awsJson("network-firewall", "NetworkFirewall_20201112", "CreateRuleGroup", {
        RuleGroupName: rgName.trim(),
        Type: "STATEFUL",
        Capacity: 100,
        RuleGroup: {
          RulesSource: {
            RulesSourceList: { GeneratedRulesType: rgMode, Targets: targets, TargetTypes: ["TLS_SNI", "HTTP_HOST"] },
          },
        },
      }, "1.1", activeRegion);
      notifySuccess(`Created rule group ${rgName.trim()}`);
      setCreateMode("none");
      setRgName("");
      await qc.invalidateQueries({ queryKey: ["network-firewall", "rulegroups"] });
    } catch (e) {
      notifyError("Create rule group failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleCreatePolicy = async () => {
    setBusy(true);
    try {
      await awsJson("network-firewall", "NetworkFirewall_20201112", "CreateFirewallPolicy", {
        FirewallPolicyName: policyName.trim(),
        FirewallPolicy: {
          StatelessDefaultActions: ["aws:forward_to_sfe"],
          StatelessFragmentDefaultActions: ["aws:forward_to_sfe"],
          StatefulRuleGroupReferences: ruleGroups.map((r) => ({ ResourceArn: r.Arn })),
        },
      }, "1.1", activeRegion);
      notifySuccess(`Created policy ${policyName.trim()}`);
      setCreateMode("none");
      setPolicyName("");
      await qc.invalidateQueries({ queryKey: ["network-firewall", "policies"] });
    } catch (e) {
      notifyError("Create policy failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  if (createMode === "fw") {
    return (
      <AwsCreatePage title="Create firewall" service="networkfirewall" view="firewalls" iconId="networkfirewall" submitLabel="Create firewall" loading={busy} submitDisabled={!fwName.trim() || !vpcId.trim()} onCancel={() => setCreateMode("none")} onSubmit={() => void handleCreateFW()}>
        <Container header={<Header variant="h2">Firewall configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="Firewall name"><Input value={fwName} onChange={(e) => setFwName(e.detail.value)} placeholder="prod-egress-fw" /></FormField>
            <FormField label="VPC"><AwsVpcSelect vpcs={vpcs} value={vpcId} onChange={(v) => { setVpcId(v); setFwSubnets([]); }} loading={vpcQ.isLoading} /></FormField>
            <FormField label="Firewall subnets (optional)"><AwsSubnetMultiselect subnets={subnets} values={fwSubnets} onChange={setFwSubnets} vpcId={vpcId || undefined} loading={vpcQ.isLoading} /></FormField>
            <FormField label="Existing policy (optional)">
              <Select selectedOption={policies.map((p) => ({ label: p.Name || "", value: p.Arn || "" })).find((o) => o.value === selectedPolArn) ?? null} onChange={({ detail }) => setSelectedPolArn(detail.selectedOption.value || "")} options={[{ label: "Create new policy below", value: "" }, ...policies.map((p) => ({ label: p.Name || "", value: p.Arn || "" }))]} />
            </FormField>
            {!selectedPolArn && <FormField label="New firewall policy name (optional)"><Input value={policyName} onChange={(e) => setPolicyName(e.detail.value)} placeholder="default-policy" /></FormField>}
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  if (createMode === "rg") {
    return (
      <AwsCreatePage title="Create stateful domain rule group" service="networkfirewall" iconId="networkfirewall" submitLabel="Create rule group" loading={busy} submitDisabled={!rgName.trim()} onCancel={() => setCreateMode("none")} onSubmit={() => void handleCreateRG()}>
        <Container header={<Header variant="h2">Domain list rule group</Header>}>
          <SpaceBetween size="m">
            <FormField label="Rule group name"><Input value={rgName} onChange={({ detail }) => setRgName(detail.value)} placeholder="egress-domains" /></FormField>
            <FormField label="Action"><Select selectedOption={{ label: rgMode, value: rgMode }} onChange={({ detail }) => setRgMode((detail.selectedOption.value as "DENYLIST" | "ALLOWLIST") || "DENYLIST")} options={[{ label: "DENYLIST (block listed domains)", value: "DENYLIST" }, { label: "ALLOWLIST (allow only listed domains)", value: "ALLOWLIST" }]} /></FormField>
            <FormField label="Domains (one per line)"><Textarea rows={5} value={rgDomains} onChange={({ detail }) => setRgDomains(detail.value)} /></FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  if (createMode === "pol") {
    return (
      <AwsCreatePage title="Create firewall policy" service="networkfirewall" iconId="networkfirewall" submitLabel="Create policy" loading={busy} submitDisabled={!policyName.trim()} onCancel={() => setCreateMode("none")} onSubmit={() => void handleCreatePolicy()}>
        <Container header={<Header variant="h2">Policy details</Header>}>
          <FormField label="Policy name" description={`Attaches ${ruleGroups.length} existing stateful rule group(s).`}><Input value={policyName} onChange={({ detail }) => setPolicyName(detail.value)} placeholder="prod-policy" /></FormField>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {q.isError && <AccessDeniedAlert error={q.error} />}
      <Header
        variant="h1"
        info={<AwsInfoLink service="networkfirewall" view="firewalls" />}
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            {tab === "firewalls" && <Button disabled={!sel?.FirewallName} onClick={() => sel && setDeleteTarget(sel)}>Delete</Button>}
            <Button variant="primary" onClick={() => setCreateMode(tab === "policies" ? "pol" : tab === "rulegroups" ? "rg" : "fw")}>
              {tab === "policies" ? "Create firewall policy" : tab === "rulegroups" ? "Create rule group" : "Create firewall"}
            </Button>
          </SpaceBetween>
        }
      >
        <SpaceBetween direction="horizontal" size="xs" alignItems="center"><ServiceIcon id="networkfirewall" size="sm" /><span>AWS Network Firewall</span></SpaceBetween>
      </Header>
      <Tabs
        activeTabId={tab}
        onChange={({ detail }) => setTab(detail.activeTabId)}
        tabs={[
          { id: "firewalls", label: `Firewalls (${firewalls.length})`, content: <Table {...col.tableProps} /> },
          { id: "policies", label: `Firewall policies (${policies.length})`, content: <Table items={policies} columnDefinitions={[{ id: "name", header: "Policy name", cell: (p) => p.Name || "—" }, { id: "arn", header: "ARN", cell: (p) => <AwsCopyableValue value={p.Arn} copyLabel="ARN" /> }]} empty={<Box color="text-body-secondary">No policies.</Box>} /> },
          { id: "rulegroups", label: `Rule groups (${ruleGroups.length})`, content: <Table items={ruleGroups} columnDefinitions={[{ id: "name", header: "Rule group", cell: (r) => r.Name || "—" }, { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.Arn} copyLabel="ARN" /> }]} empty={<Box color="text-body-secondary">No rule groups.</Box>} /> },
        ]}
      />
      <AwsConfirmDeleteModal visible={deleteTarget !== null} title="Delete firewall" resourceType="firewall" resourceNames={deleteTarget?.FirewallName ? [deleteTarget.FirewallName] : []} loading={busy} onDismiss={() => setDeleteTarget(null)} onConfirm={async () => {
        if (!deleteTarget?.FirewallName) return;
        setBusy(true);
        try {
          await awsJson("network-firewall", "NetworkFirewall_20201112", "DeleteFirewall", { FirewallName: deleteTarget.FirewallName }, "1.1", activeRegion);
          notifySuccess(`Deleted firewall ${deleteTarget.FirewallName}`);
          setDeleteTarget(null);
          await qc.invalidateQueries({ queryKey: ["network-firewall"] });
        } catch (e) {
          notifyError("Delete firewall failed", errMsg(e));
        } finally {
          setBusy(false);
        }
      }} />
    </SpaceBetween>
  );
}
