import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import { awsQuery, extractXmlFirst } from "../awsClient";
import { AwsCopyableValue, AwsInfoLink, useAwsCollection, type AwsColumnDef } from "./aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";

interface VpnConnectionRow {
  id: string;
  state: string;
  type: string;
  vgwId: string;
  cgwId: string;
  tunnel1: string;
  tunnel2: string;
}

function parseVpnConnections(xml: string): VpnConnectionRow[] {
  const rows: VpnConnectionRow[] = [];
  const doc = new DOMParser().parseFromString(xml, "application/xml");
  const set = doc.getElementsByTagName("vpnConnectionSet")[0];
  if (!set) return rows;
  for (const item of Array.from(set.children)) {
    const get = (tag: string) => item.getElementsByTagName(tag)[0]?.textContent?.trim() || "";
    const telItems = Array.from(item.getElementsByTagName("vgwTelemetry")).flatMap((t) =>
      Array.from(t.getElementsByTagName("item")),
    );
    const fmtTel = (el?: Element) => {
      if (!el) return "—";
      const ip = el.getElementsByTagName("outsideIpAddress")[0]?.textContent?.trim() || "";
      const st = el.getElementsByTagName("status")[0]?.textContent?.trim() || "";
      return ip ? `${ip} (${st})` : st || "—";
    };
    const id = get("vpnConnectionId");
    if (!id) continue;
    rows.push({
      id,
      state: get("state") || "available",
      type: get("type") || "ipsec.1",
      vgwId: get("vpnGatewayId"),
      cgwId: get("customerGatewayId"),
      tunnel1: fmtTel(telItems[0]),
      tunnel2: fmtTel(telItems[1]),
    });
  }
  return rows;
}

export function VpnConnectionsPanel() {
  useLayoutContentType("table");
  const { activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();

  const q = useQuery({
    queryKey: ["vpc", "vpn", activeRegion],
    queryFn: async () => {
      const xml = await awsQuery("ec2", "DescribeVpnConnections", {}, activeRegion);
      return parseVpnConnections(xml);
    },
  });
  const rows = useMemo(() => q.data ?? [], [q.data]);

  const columns = useMemo<AwsColumnDef<VpnConnectionRow>[]>(
    () => [
      { id: "id", header: "VPN ID", alwaysVisible: true, sortValue: (r) => r.id, cell: (r) => <AwsCopyableValue value={r.id} copyLabel="VPN ID" /> },
      { id: "state", header: "State", cell: (r) => <StatusIndicator type="success">{r.state}</StatusIndicator> },
      { id: "vgw", header: "Virtual private gateway", cell: (r) => r.vgwId || "—" },
      { id: "cgw", header: "Customer gateway", cell: (r) => r.cgwId || "—" },
      { id: "tunnels", header: "Tunnel 1 / Tunnel 2", cell: (r) => `${r.tunnel1} | ${r.tunnel2}` },
    ],
    [],
  );

  const col = useAwsCollection<VpnConnectionRow>({
    items: rows,
    columnDefinitions: columns,
    trackBy: (r) => r.id,
    storageKey: "vpc.vpn",
    selectionType: "single",
    emptyTitle: "No Site-to-Site VPN connections",
  });

  const sel = col.selectedItems[0];
  const [createOpen, setCreateOpen] = useState(false);
  const [cgwIp, setCgwIp] = useState("203.0.113.10");
  const [bgpAsn, setBgpAsn] = useState("65000");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (!sel) {
      clearSplitPanel();
      return;
    }
    setSplitPanel({
      header: sel.id,
      content: (
        <KeyValuePairs
          columns={2}
          items={[
            { label: "State", value: <StatusIndicator type="success">{sel.state}</StatusIndicator> },
            { label: "Type", value: sel.type },
            { label: "Tunnel 1", value: sel.tunnel1 },
            { label: "Tunnel 2", value: sel.tunnel2 },
          ]}
        />
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sel]);

  const handleCreate = async () => {
    setBusy(true);
    try {
      const vgwXML = await awsQuery("ec2", "CreateVpnGateway", { Type: "ipsec.1" }, activeRegion);
      const vgwId = extractXmlFirst(vgwXML, "vpnGatewayId");
      const cgwXML = await awsQuery("ec2", "CreateCustomerGateway", { Type: "ipsec.1", IpAddress: cgwIp.trim(), BgpAsn: bgpAsn.trim() || "65000" }, activeRegion);
      const cgwId = extractXmlFirst(cgwXML, "customerGatewayId");
      await awsQuery("ec2", "CreateVpnConnection", { Type: "ipsec.1", VpnGatewayId: vgwId, CustomerGatewayId: cgwId }, activeRegion);
      notifySuccess("Created Site-to-Site VPN connection");
      setCreateOpen(false);
      await qc.invalidateQueries({ queryKey: ["vpc", "vpn"] });
    } catch (e) {
      notifyError("Create VPN failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async () => {
    if (!sel) return;
    setBusy(true);
    try {
      await awsQuery("ec2", "DeleteVpnConnection", { VpnConnectionId: sel.id }, activeRegion);
      notifySuccess(`Deleted ${sel.id}`);
      await qc.invalidateQueries({ queryKey: ["vpc", "vpn"] });
    } catch (e) {
      notifyError("Delete VPN failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <SpaceBetween size="l">
      <Table
        {...col.tableProps}
        header={
          <Header
            counter={`(${rows.length})`}
            info={<AwsInfoLink service="vpc" view="vpn" ariaLabel="Site-to-Site VPN info" />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" ariaLabel="Refresh" onClick={() => void q.refetch()} />
                <Button disabled={!sel || busy} onClick={() => void handleDelete()}>Delete</Button>
                <Button variant="primary" onClick={() => setCreateOpen(true)}>Create VPN connection</Button>
              </SpaceBetween>
            }
          >
            Site-to-Site VPN connections
          </Header>
        }
      />
      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header="Create Site-to-Site VPN connection"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setCreateOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} onClick={() => void handleCreate()}>Create</Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Customer gateway public IP">
            <Input value={cgwIp} onChange={(e) => setCgwIp(e.detail.value)} />
          </FormField>
          <FormField label="Customer gateway BGP ASN">
            <Input value={bgpAsn} onChange={(e) => setBgpAsn(e.detail.value)} />
          </FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
