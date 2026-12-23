import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Multiselect from "@cloudscape-design/components/multiselect";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  AwsSubnetMultiselect,
  AwsVpcSelect,
  useAwsCollection,
  type AwsColumnDef,
  type AwsPropertyFilterDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { useVPCOverview } from "./VPCPage";

interface Firewall {
  FirewallName?: string;
  FirewallArn?: string;
  VpcId?: string;
  FirewallPolicyArn?: string;
  FirewallStatus?: {
    Status?: string;
    SyncStates?: Record<string, { Attachment?: { EndpointId?: string; Status?: string } }>;
  };
}
interface PolicySummary {
  Name?: string;
  Arn?: string;
}
interface RuleGroupSummary {
  Name?: string;
  Arn?: string;
}

export function NetworkFirewallPage() {
  useLayoutContentType("table");
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();

  const view =
    route.view === "policies"
      ? "policies"
      : route.view === "rule-groups"
        ? "rule-groups"
        : "firewalls";

  const q = useQuery({
    queryKey: ["network-firewall", activeRegion],
    queryFn: () =>
      awsJson<{ Firewalls?: Firewall[] }>("network-firewall", "NetworkFirewall_20201112", "ListFirewalls", {}, "1.1", activeRegion),
  });
  const polQ = useQuery({
    queryKey: ["network-firewall", "policies", activeRegion],
    queryFn: () =>
      awsJson<{ FirewallPolicies?: PolicySummary[] }>(
        "network-firewall",
        "NetworkFirewall_20201112",
        "ListFirewallPolicies",
        {},
        "1.1",
        activeRegion,
      ),
  });
  const rgQ = useQuery({
    queryKey: ["network-firewall", "rulegroups", activeRegion],
    queryFn: () =>
      awsJson<{ RuleGroups?: RuleGroupSummary[] }>(
        "network-firewall",
        "NetworkFirewall_20201112",
        "ListRuleGroups",
        {},
        "1.1",
        activeRegion,
      ),
  });

  const firewalls = useMemo(() => q.data?.Firewalls ?? [], [q.data?.Firewalls]);
  const policies = useMemo(() => polQ.data?.FirewallPolicies ?? [], [polQ.data?.FirewallPolicies]);
  const ruleGroups = useMemo(() => rgQ.data?.RuleGroups ?? [], [rgQ.data?.RuleGroups]);

  const vpcQ = useVPCOverview();
  const vpcs = vpcQ.data?.vpcs ?? [];
  const subnets = vpcQ.data?.subnets ?? [];

  const fwColumns = useMemo<AwsColumnDef<Firewall>[]>(
    () => [
      { id: "name", header: "Firewall name", alwaysVisible: true, sortValue: (f) => f.FirewallName || "", cell: (f) => f.FirewallName || "—" },
      {
        id: "status",
        header: "Status",
        cell: (f) => <StatusIndicator type="success">{f.FirewallStatus?.Status || "READY"}</StatusIndicator>,
      },
      { id: "vpc", header: "VPC", cell: (f) => f.VpcId || "—" },
      { id: "arn", header: "ARN", cell: (f) => <AwsCopyableValue value={f.FirewallArn} copyLabel="ARN" /> },
    ],
    [],
  );
  const fwFilters = useMemo<AwsPropertyFilterDef<Firewall>[]>(
    () => [
      { key: "name", propertyLabel: "Name", getValue: (f) => f.FirewallName },
      { key: "vpc", propertyLabel: "VPC", getValue: (f) => f.VpcId },
    ],
    [],
  );

  const polColumns = useMemo<AwsColumnDef<PolicySummary>[]>(
    () => [
      { id: "name", header: "Policy name", alwaysVisible: true, sortValue: (p) => p.Name || "", cell: (p) => p.Name || "—" },
      { id: "arn", header: "ARN", cell: (p) => <AwsCopyableValue value={p.Arn} copyLabel="ARN" /> },
    ],
    [],
  );
  const rgColumns = useMemo<AwsColumnDef<RuleGroupSummary>[]>(
    () => [
      { id: "name", header: "Rule group name", alwaysVisible: true, sortValue: (r) => r.Name || "", cell: (r) => r.Name || "—" },
      { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.Arn} copyLabel="ARN" /> },
    ],
    [],
  );

  const fwCol = useAwsCollection<Firewall>({
    items: firewalls,
    columnDefinitions: fwColumns,
    filteringProperties: fwFilters,
    trackBy: (f) => f.FirewallArn || f.FirewallName || "",
    storageKey: "networkfirewall.firewalls",
    selectionType: "single",
    emptyTitle: "No firewalls",
    emptySubtitle: "Create a firewall to inspect and filter VPC traffic.",
  });
  const polCol = useAwsCollection<PolicySummary>({
    items: policies,
    columnDefinitions: polColumns,
    trackBy: (p) => p.Arn || p.Name || "",
    storageKey: "networkfirewall.policies",
    selectionType: "single",
    emptyTitle: "No firewall policies",
  });
  const rgCol = useAwsCollection<RuleGroupSummary>({
    items: ruleGroups,
    columnDefinitions: rgColumns,
    trackBy: (r) => r.Arn || r.Name || "",
    storageKey: "networkfirewall.rulegroups",
    selectionType: "single",
    emptyTitle: "No rule groups",
  });

  const selFw = fwCol.selectedItems[0];
  const selPol = polCol.selectedItems[0];
  const selRg = rgCol.selectedItems[0];

  useEffect(() => {
    if (view === "firewalls" && selFw) {
      const states = Object.entries(selFw.FirewallStatus?.SyncStates ?? {});
      setSplitPanel({
        header: `Firewall: ${selFw.FirewallName}`,
        content: (
          <SpaceBetween size="m">
            <KeyValuePairs
              columns={2}
              items={[
                { label: "VPC", value: selFw.VpcId || "—" },
                { label: "Status", value: selFw.FirewallStatus?.Status || "READY" },
                { label: "Policy ARN", value: <AwsCopyableValue value={selFw.FirewallPolicyArn} copyLabel="Policy ARN" /> },
                { label: "Firewall ARN", value: <AwsCopyableValue value={selFw.FirewallArn} copyLabel="Firewall ARN" /> },
              ]}
            />
            {states.length > 0 && (
              <Box>
                <strong>Endpoints: </strong>
                {states.map(([az, st]) => `${az}: ${st.Attachment?.EndpointId || "—"} (${st.Attachment?.Status || "READY"})`).join(" · ")}
              </Box>
            )}
          </SpaceBetween>
        ),
      });
    } else if (view === "policies" && selPol) {
      setSplitPanel({
        header: `Firewall policy: ${selPol.Name}`,
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Policy name", value: selPol.Name || "—" },
              { label: "Policy ARN", value: <AwsCopyableValue value={selPol.Arn} copyLabel="Policy ARN" /> },
            ]}
          />
        ),
      });
    } else if (view === "rule-groups" && selRg) {
      setSplitPanel({
        header: `Rule group: ${selRg.Name}`,
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Rule group name", value: selRg.Name || "—" },
              { label: "Rule group ARN", value: <AwsCopyableValue value={selRg.Arn} copyLabel="Rule group ARN" /> },
            ]}
          />
        ),
      });
    } else {
      clearSplitPanel();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, selFw, selPol, selRg]);

  useEffect(() => () => clearSplitPanel(), [clearSplitPanel]);

  const [createMode, setCreateMode] = useState<"none" | "fw" | "pol" | "rg">("none");
  const [fwName, setFwName] = useState("");
  const [vpcId, setVpcId] = useState("");
  const [fwSubnets, setFwSubnets] = useState<string[]>([]);
  const [policyName, setPolicyName] = useState("");
  const [selectedPolArn, setSelectedPolArn] = useState("");
  const [selectedRgArns, setSelectedRgArns] = useState<string[]>([]);
  const [rgName, setRgName] = useState("");
  const [rgMode, setRgMode] = useState<"DENYLIST" | "ALLOWLIST">("DENYLIST");
  const [rgDomains, setRgDomains] = useState(".example.invalid");
  const [deleteTarget, setDeleteTarget] = useState<{
    kind: "firewall" | "policy" | "rule group";
    name: string;
    arn?: string;
  } | null>(null);
  const [busy, setBusy] = useState(false);
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const handleCreateFW = async () => {
    if (!fwName.trim() || !vpcId.trim()) return;
    setBusy(true);
    try {
      let polArn = selectedPolArn;
      if (!polArn && policyName.trim()) {
        const pol = await awsJson<{ FirewallPolicyResponse?: { FirewallPolicyArn?: string } }>(
          "network-firewall",
          "NetworkFirewall_20201112",
          "CreateFirewallPolicy",
          { FirewallPolicyName: policyName.trim() },
          "1.1",
          activeRegion,
        );
        polArn = pol.FirewallPolicyResponse?.FirewallPolicyArn || "";
      }
      await awsJson(
        "network-firewall",
        "NetworkFirewall_20201112",
        "CreateFirewall",
        {
          FirewallName: fwName.trim(),
          VpcId: vpcId.trim(),
          FirewallPolicyArn: polArn,
          SubnetMappings: fwSubnets.map((SubnetId) => ({ SubnetId })),
        },
        "1.1",
        activeRegion,
      );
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
      await awsJson(
        "network-firewall",
        "NetworkFirewall_20201112",
        "CreateRuleGroup",
        {
          RuleGroupName: rgName.trim(),
          Type: "STATEFUL",
          Capacity: 100,
          RuleGroup: {
            RulesSource: {
              RulesSourceList: { GeneratedRulesType: rgMode, Targets: targets, TargetTypes: ["TLS_SNI", "HTTP_HOST"] },
            },
          },
        },
        "1.1",
        activeRegion,
      );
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
      const refs = (selectedRgArns.length > 0 ? selectedRgArns : ruleGroups.map((r) => r.Arn || "").filter(Boolean)).map(
        (ResourceArn) => ({ ResourceArn }),
      );
      await awsJson(
        "network-firewall",
        "NetworkFirewall_20201112",
        "CreateFirewallPolicy",
        {
          FirewallPolicyName: policyName.trim(),
          FirewallPolicy: {
            StatelessDefaultActions: ["aws:forward_to_sfe"],
            StatelessFragmentDefaultActions: ["aws:forward_to_sfe"],
            StatefulRuleGroupReferences: refs,
          },
        },
        "1.1",
        activeRegion,
      );
      notifySuccess(`Created policy ${policyName.trim()}`);
      setCreateMode("none");
      setPolicyName("");
      setSelectedRgArns([]);
      await qc.invalidateQueries({ queryKey: ["network-firewall", "policies"] });
    } catch (e) {
      notifyError("Create policy failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const confirmDelete = async () => {
    if (!deleteTarget) return;
    setBusy(true);
    try {
      if (deleteTarget.kind === "firewall") {
        await awsJson(
          "network-firewall",
          "NetworkFirewall_20201112",
          "DeleteFirewall",
          { FirewallName: deleteTarget.name },
          "1.1",
          activeRegion,
        );
        fwCol.setSelectedItems([]);
      } else if (deleteTarget.kind === "policy") {
        await awsJson(
          "network-firewall",
          "NetworkFirewall_20201112",
          "DeleteFirewallPolicy",
          { FirewallPolicyName: deleteTarget.name, FirewallPolicyArn: deleteTarget.arn },
          "1.1",
          activeRegion,
        );
        polCol.setSelectedItems([]);
      } else {
        await awsJson(
          "network-firewall",
          "NetworkFirewall_20201112",
          "DeleteRuleGroup",
          { RuleGroupName: deleteTarget.name, RuleGroupArn: deleteTarget.arn, Type: "STATEFUL" },
          "1.1",
          activeRegion,
        );
        rgCol.setSelectedItems([]);
      }
      notifySuccess(`Deleted ${deleteTarget.kind} ${deleteTarget.name}`);
      setDeleteTarget(null);
      clearSplitPanel();
      await qc.invalidateQueries({ queryKey: ["network-firewall"] });
    } catch (e) {
      notifyError(`Delete ${deleteTarget.kind} failed`, errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  if (createMode === "fw") {
    return (
      <AwsCreatePage
        title="Create firewall"
        service="networkfirewall"
        view="firewalls"
        iconId="networkfirewall"
        submitLabel="Create firewall"
        loading={busy}
        submitDisabled={!fwName.trim() || !vpcId.trim()}
        onCancel={() => setCreateMode("none")}
        onSubmit={() => void handleCreateFW()}
      >
        <Container header={<Header variant="h2">Firewall configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="Firewall name">
              <Input value={fwName} onChange={(e) => setFwName(e.detail.value)} placeholder="prod-egress-fw" />
            </FormField>
            <FormField label="VPC">
              <AwsVpcSelect
                vpcs={vpcs}
                value={vpcId}
                onChange={(v) => {
                  setVpcId(v);
                  setFwSubnets([]);
                }}
                loading={vpcQ.isLoading}
              />
            </FormField>
            <FormField label="Firewall subnets (optional)">
              <AwsSubnetMultiselect
                subnets={subnets}
                values={fwSubnets}
                onChange={setFwSubnets}
                vpcId={vpcId || undefined}
                loading={vpcQ.isLoading}
              />
            </FormField>
            <FormField label="Existing policy (optional)">
              <Select
                selectedOption={
                  policies.map((p) => ({ label: p.Name || "", value: p.Arn || "" })).find((o) => o.value === selectedPolArn) ?? null
                }
                onChange={({ detail }) => setSelectedPolArn(detail.selectedOption.value || "")}
                options={[
                  { label: "Create new policy below", value: "" },
                  ...policies.map((p) => ({ label: p.Name || "", value: p.Arn || "" })),
                ]}
              />
            </FormField>
            {!selectedPolArn && (
              <FormField label="New firewall policy name (optional)">
                <Input value={policyName} onChange={(e) => setPolicyName(e.detail.value)} placeholder="default-policy" />
              </FormField>
            )}
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  if (createMode === "rg") {
    return (
      <AwsCreatePage
        title="Create Network Firewall rule group"
        service="networkfirewall"
        view="rule-groups"
        iconId="networkfirewall"
        submitLabel="Create rule group"
        loading={busy}
        submitDisabled={!rgName.trim()}
        onCancel={() => setCreateMode("none")}
        onSubmit={() => void handleCreateRG()}
      >
        <Container header={<Header variant="h2">Stateful domain list rule group</Header>}>
          <SpaceBetween size="m">
            <FormField label="Rule group name">
              <Input value={rgName} onChange={({ detail }) => setRgName(detail.value)} placeholder="egress-domains" />
            </FormField>
            <FormField label="Action">
              <Select
                selectedOption={{ label: rgMode, value: rgMode }}
                onChange={({ detail }) => setRgMode((detail.selectedOption.value as "DENYLIST" | "ALLOWLIST") || "DENYLIST")}
                options={[
                  { label: "DENYLIST (block listed domains)", value: "DENYLIST" },
                  { label: "ALLOWLIST (allow only listed domains)", value: "ALLOWLIST" },
                ]}
              />
            </FormField>
            <FormField label="Domains (one per line)">
              <Textarea rows={5} value={rgDomains} onChange={({ detail }) => setRgDomains(detail.value)} />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  if (createMode === "pol") {
    const rgOpts = ruleGroups.map((r) => ({ label: r.Name || r.Arn || "", value: r.Arn || "" })).filter((o) => o.value);
    return (
      <AwsCreatePage
        title="Create firewall policy"
        service="networkfirewall"
        view="policies"
        iconId="networkfirewall"
        submitLabel="Create firewall policy"
        loading={busy}
        submitDisabled={!policyName.trim()}
        onCancel={() => setCreateMode("none")}
        onSubmit={() => void handleCreatePolicy()}
      >
        <Container header={<Header variant="h2">Policy details</Header>}>
          <SpaceBetween size="m">
            <FormField label="Policy name">
              <Input value={policyName} onChange={({ detail }) => setPolicyName(detail.value)} placeholder="prod-policy" />
            </FormField>
            <FormField label="Stateful rule groups (optional)" description="Select rule groups to attach to this policy.">
              <Multiselect
                selectedOptions={rgOpts.filter((o) => selectedRgArns.includes(o.value))}
                onChange={({ detail }) => setSelectedRgArns(detail.selectedOptions.map((o) => o.value || "").filter(Boolean))}
                options={rgOpts}
                placeholder="Select rule groups"
              />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {(q.isError || polQ.isError || rgQ.isError) && <AccessDeniedAlert error={q.error || polQ.error || rgQ.error} />}
      {view === "firewalls" && (
        <Table
          {...fwCol.tableProps}
          variant="full-page"
          loading={q.isLoading}
          header={
            <Header
              variant="h1"
              counter={`(${firewalls.length})`}
              info={<AwsInfoLink service="networkfirewall" view="firewalls" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh firewalls" onClick={() => void q.refetch()} />
                  <Button
                    disabled={!selFw?.FirewallName}
                    onClick={() =>
                      selFw?.FirewallName &&
                      setDeleteTarget({ kind: "firewall", name: selFw.FirewallName, arn: selFw.FirewallArn })
                    }
                  >
                    Delete
                  </Button>
                  <Button variant="primary" onClick={() => setCreateMode("fw")}>
                    Create firewall
                  </Button>
                </SpaceBetween>
              }
            >
              Firewalls
            </Header>
          }
        />
      )}
      {view === "policies" && (
        <Table
          {...polCol.tableProps}
          variant="full-page"
          loading={polQ.isLoading}
          header={
            <Header
              variant="h1"
              counter={`(${policies.length})`}
              info={<AwsInfoLink service="networkfirewall" view="policies" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh policies" onClick={() => void polQ.refetch()} />
                  <Button
                    disabled={!selPol?.Name}
                    onClick={() =>
                      selPol?.Name && setDeleteTarget({ kind: "policy", name: selPol.Name, arn: selPol.Arn })
                    }
                  >
                    Delete
                  </Button>
                  <Button variant="primary" onClick={() => setCreateMode("pol")}>
                    Create firewall policy
                  </Button>
                </SpaceBetween>
              }
            >
              Firewall policies
            </Header>
          }
        />
      )}
      {view === "rule-groups" && (
        <Table
          {...rgCol.tableProps}
          variant="full-page"
          loading={rgQ.isLoading}
          header={
            <Header
              variant="h1"
              counter={`(${ruleGroups.length})`}
              info={<AwsInfoLink service="networkfirewall" view="rule-groups" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh rule groups" onClick={() => void rgQ.refetch()} />
                  <Button
                    disabled={!selRg?.Name}
                    onClick={() =>
                      selRg?.Name && setDeleteTarget({ kind: "rule group", name: selRg.Name, arn: selRg.Arn })
                    }
                  >
                    Delete
                  </Button>
                  <Button variant="primary" onClick={() => setCreateMode("rg")}>
                    Create rule group
                  </Button>
                </SpaceBetween>
              }
            >
              Network Firewall rule groups
            </Header>
          }
        />
      )}
      <AwsConfirmDeleteModal
        visible={deleteTarget !== null}
        title={`Delete ${deleteTarget?.kind || "resource"}`}
        resourceType={deleteTarget?.kind || "resource"}
        resourceNames={deleteTarget ? [deleteTarget.name] : []}
        loading={busy}
        onDismiss={() => setDeleteTarget(null)}
        onConfirm={() => void confirmDelete()}
      />
    </SpaceBetween>
  );
}
