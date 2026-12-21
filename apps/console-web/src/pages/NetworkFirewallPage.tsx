import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  AwsVpcSelect,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";
import { useVPCOverview } from "./VPCPage";

interface Firewall {
  FirewallName?: string;
  FirewallArn?: string;
  VpcId?: string;
  FirewallPolicyArn?: string;
}

export function NetworkFirewallPage() {
  useLayoutContentType("table");
  const { activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();

  const q = useQuery({
    queryKey: ["network-firewall", activeRegion],
    queryFn: () =>
      awsJson<{ Firewalls?: Firewall[] }>(
        "network-firewall",
        "NetworkFirewall_20201112",
        "ListFirewalls",
        {},
        "1.1",
        activeRegion,
      ),
  });
  const firewalls = useMemo(() => q.data?.Firewalls ?? [], [q.data?.Firewalls]);
  const vpcQ = useVPCOverview();
  const vpcs = vpcQ.data?.vpcs ?? [];

  const columns = useMemo<AwsColumnDef<Firewall>[]>(
    () => [
      { id: "name", header: "Firewall name", alwaysVisible: true, sortValue: (f) => f.FirewallName || "", cell: (f) => f.FirewallName || "—" },
      { id: "status", header: "Status", cell: () => <StatusIndicator type="success">READY</StatusIndicator> },
      { id: "vpc", header: "VPC", sortValue: (f) => f.VpcId || "", cell: (f) => f.VpcId || "—" },
      { id: "arn", header: "ARN", sortValue: (f) => f.FirewallArn || "", cell: (f) => <AwsCopyableValue value={f.FirewallArn} copyLabel="ARN" /> },
    ],
    [],
  );

  const col = useAwsCollection<Firewall>({
    items: firewalls,
    columnDefinitions: columns,
    trackBy: (f) => f.FirewallArn || f.FirewallName || "",
    storageKey: "networkfirewall.firewalls",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter firewalls",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (f) => f.FirewallName },
      { key: "vpc", propertyLabel: "VPC", getValue: (f) => f.VpcId },
    ],
    emptyTitle: "No Network Firewalls",
  });

  const sel = col.selectedItems[0];
  const [createOpen, setCreateOpen] = useState(false);
  const [fwName, setFwName] = useState("");
  const [vpcId, setVpcId] = useState("");
  const [policyName, setPolicyName] = useState("");
  const [deleteTarget, setDeleteTarget] = useState<Firewall | null>(null);
  const [busy, setBusy] = useState(false);

  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const handleCreate = async () => {
    if (!fwName.trim() || !vpcId.trim()) return;
    setBusy(true);
    try {
      let policyArn = "";
      if (policyName.trim()) {
        const pol = await awsJson<{ FirewallPolicyResponse?: { FirewallPolicyArn?: string } }>(
          "network-firewall",
          "NetworkFirewall_20201112",
          "CreateFirewallPolicy",
          { FirewallPolicyName: policyName.trim() },
          "1.1",
          activeRegion,
        );
        policyArn = pol.FirewallPolicyResponse?.FirewallPolicyArn || "";
      }
      await awsJson("network-firewall", "NetworkFirewall_20201112", "CreateFirewall", {
        FirewallName: fwName.trim(),
        VpcId: vpcId.trim(),
        FirewallPolicyArn: policyArn,
      }, "1.1", activeRegion);
      notifySuccess(`Created firewall ${fwName.trim()}`);
      setCreateOpen(false);
      setFwName("");
      setVpcId("");
      setPolicyName("");
      await qc.invalidateQueries({ queryKey: ["network-firewall"] });
    } catch (e) {
      notifyError("Create firewall failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async () => {
    if (!deleteTarget?.FirewallName) return;
    setBusy(true);
    try {
      await awsJson("network-firewall", "NetworkFirewall_20201112", "DeleteFirewall", {
        FirewallName: deleteTarget.FirewallName,
      }, "1.1", activeRegion);
      notifySuccess(`Deleted firewall ${deleteTarget.FirewallName}`);
      setDeleteTarget(null);
      await qc.invalidateQueries({ queryKey: ["network-firewall"] });
    } catch (e) {
      notifyError("Delete firewall failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create firewall"
        description="Deploy a stateful AWS Network Firewall into a VPC."
        service="networkfirewall"
        view="firewalls"
        iconId="networkfirewall"
        submitLabel="Create firewall"
        loading={busy}
        submitDisabled={!fwName.trim() || !vpcId.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreate()}
      >
        <Container header={<Header variant="h2">Firewall configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="Firewall name"><Input value={fwName} onChange={(e) => setFwName(e.detail.value)} placeholder="prod-egress-fw" /></FormField>
            <FormField label="VPC">
              <AwsVpcSelect
                vpcs={vpcs}
                value={vpcId}
                onChange={setVpcId}
                loading={vpcQ.isLoading}
              />
            </FormField>
            <FormField label="Firewall policy name (optional)"><Input value={policyName} onChange={(e) => setPolicyName(e.detail.value)} placeholder="default-policy" /></FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {q.isError && <AccessDeniedAlert error={q.error} />}
      <Table
        {...col.tableProps}
        header={
          <Header
            counter={`(${firewalls.length})`}
            info={<AwsInfoLink service="networkfirewall" view="firewalls" ariaLabel="Network Firewall info" />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button onClick={() => void q.refetch()} iconName="refresh" ariaLabel="Refresh" />
                <Button disabled={!sel?.FirewallName} onClick={() => sel && setDeleteTarget(sel)}>Delete</Button>
                <Button variant="primary" onClick={() => setCreateOpen(true)}>Create firewall</Button>
              </SpaceBetween>
            }
          >
            <SpaceBetween direction="horizontal" size="xs" alignItems="center">
              <ServiceIcon id="networkfirewall" size="sm" />
              <span>Network Firewalls</span>
            </SpaceBetween>
          </Header>
        }
      />
      <AwsConfirmDeleteModal
        visible={deleteTarget !== null}
        title="Delete firewall"
        resourceType="firewall"
        resourceNames={deleteTarget?.FirewallName ? [deleteTarget.FirewallName] : []}
        loading={busy}
        onDismiss={() => setDeleteTarget(null)}
        onConfirm={() => void handleDelete()}
      />
    </SpaceBetween>
  );
}
