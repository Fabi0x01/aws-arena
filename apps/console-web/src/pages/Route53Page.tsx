import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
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
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import TextFilter from "@cloudscape-design/components/text-filter";
import Tiles from "@cloudscape-design/components/tiles";
import {
  fetchRoute53Overview,
  fetchRoute53Records,
  type Route53HealthCheck,
  type Route53Record,
  type Route53Zone,
} from "../api";
import { awsRest, escapeXml } from "../awsClient";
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
import { useVPCOverview } from "./VPCPage";
import { Route53ResolverPanel } from "../components/Route53ResolverPanel";

const RECORD_TYPES = ["A", "AAAA", "CNAME", "TXT", "MX"].map((t) => ({ label: t, value: t }));
const HC_TYPES = ["HTTP", "HTTPS", "TCP"].map((t) => ({ label: t, value: t }));

function callerRef(prefix: string): string {
  return `${prefix}-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`;
}

export function Route53Page() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel, splitPanelOpen } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "health-checks" ? "health-checks" : route.view === "resolver" ? "resolver" : "hosted-zones";
  useLayoutContentType("table");

  const ovQ = useQuery({
    queryKey: ["route53-overview"],
    queryFn: fetchRoute53Overview,
  });
  const vpcQ = useVPCOverview();
  const zones = ovQ.data?.hosted_zones ?? [];
  const healthChecks = ovQ.data?.health_checks ?? [];
  const vpcs = vpcQ.data?.vpcs ?? [];

  const [panelOpenNonce, setPanelOpenNonce] = useState(0);
  const [recordFilterText, setRecordFilterText] = useState("");
  const [recordTypeFilter, setRecordTypeFilter] = useState("ALL");
  const [deleteZonesModal, setDeleteZonesModal] = useState<Route53Zone[] | null>(null);
  const [deleteHCModal, setDeleteHCModal] = useState<Route53HealthCheck[] | null>(null);
  const splitOpenRef = useRef(splitPanelOpen);
  splitOpenRef.current = splitPanelOpen;
  const lastZoneRef = useRef<string | null>(null);
  const lastDeepLinkRef = useRef<string | null>(null);

  const zoneSelectRef = useRef<((items: readonly Route53Zone[]) => void) | null>(null);

  const zoneColumns = useMemo<AwsColumnDef<Route53Zone>[]>(
    () => [
      {
        id: "name",
        header: "Hosted zone name",
        alwaysVisible: true,
        sortValue: (z) => z.name,
        cell: (z) => (
          <ResourceLabel type="hosted-zone">
            <Link
              onFollow={(ev) => {
                ev.preventDefault();
                zoneSelectRef.current?.([z]);
                lastZoneRef.current = null;
                setPanelOpenNonce((n) => n + 1);
              }}
            >
              {z.name}
            </Link>
          </ResourceLabel>
        ),
      },
      {
        id: "type",
        header: "Type",
        sortValue: (z) => (z.privateZone ? "Private" : "Public"),
        cell: (z) =>
          z.privateZone ? (
            <StatusIndicator type="info">Private</StatusIndicator>
          ) : (
            <StatusIndicator type="success">Public</StatusIndicator>
          ),
      },
      { id: "count", header: "Record count", sortValue: (z) => z.recordCount || 0, cell: (z) => String(z.recordCount) },
      { id: "id", header: "Hosted zone ID", sortValue: (z) => z.id, cell: (z) => <AwsCopyableValue value={z.id} copyLabel="Hosted zone ID" /> },
      { id: "comment", header: "Description", sortValue: (z) => z.comment || "", cell: (z) => z.comment || "—" },
    ],
    [],
  );

  const hcColumns = useMemo<AwsColumnDef<Route53HealthCheck>[]>(
    () => [
      { id: "id", header: "Health check ID", alwaysVisible: true, sortValue: (h) => h.id, cell: (h) => <ResourceLabel type="health-check" name={h.id} /> },
      { id: "type", header: "Protocol", sortValue: (h) => h.type, cell: (h) => h.type },
      {
        id: "target",
        header: "Endpoint",
        sortValue: (h) => `${h.fqdn || h.ipAddress || ""}${h.port ? `:${h.port}` : ""}${h.resourcePath || ""}`,
        cell: (h) => {
          const host = h.fqdn || h.ipAddress || "—";
          const port = h.port ? `:${h.port}` : "";
          return <span className="aws-mono">{`${host}${port}${h.resourcePath || ""}`}</span>;
        },
      },
      { id: "int", header: "Request interval", sortValue: (h) => h.requestInterval ?? 30, cell: (h) => `${h.requestInterval ?? 30}s` },
      { id: "thr", header: "Failure threshold", sortValue: (h) => h.failureThreshold ?? 3, cell: (h) => String(h.failureThreshold ?? 3) },
    ],
    [],
  );

  const zoneCol = useAwsCollection<Route53Zone>({
    items: zones,
    columnDefinitions: zoneColumns,
    trackBy: (z) => z.id,
    storageKey: "route53.hosted-zones",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Find hosted zones",
    filteringProperties: [
      { key: "name", propertyLabel: "Hosted zone name", getValue: (z) => z.name },
      { key: "type", propertyLabel: "Type", getValue: (z) => (z.privateZone ? "Private" : "Public") },
      { key: "id", propertyLabel: "Hosted zone ID", getValue: (z) => z.id },
      { key: "comment", propertyLabel: "Description", getValue: (z) => z.comment },
    ],
    resetKey: view,
    stickyHeader: false,
    loading: ovQ.isLoading,
    emptyTitle: "No hosted zones",
    emptySubtitle: "No hosted zones yet. Create a public or private hosted zone.",
    emptyAction: (
      <Button
        variant="primary"
        onClick={() => {
          setZoneName("");
          setZoneComment("");
          setZonePrivate(false);
          setZoneVpcId(vpcs[0]?.id || "");
          setCreateZoneOpen(true);
        }}
      >
        Create hosted zone
      </Button>
    ),
    tableLabel: "Hosted zones",
  });

  const hcCol = useAwsCollection<Route53HealthCheck>({
    items: healthChecks,
    columnDefinitions: hcColumns,
    trackBy: (h) => h.id,
    storageKey: "route53.health-checks",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter health checks",
    filteringProperties: [
      { key: "id", propertyLabel: "Health check ID", getValue: (h) => h.id },
      { key: "protocol", propertyLabel: "Protocol", getValue: (h) => h.type },
      { key: "endpoint", propertyLabel: "Endpoint", getValue: (h) => `${h.fqdn || h.ipAddress || ""}${h.port ? `:${h.port}` : ""}${h.resourcePath || ""}` },
    ],
    resetKey: view,
    stickyHeader: false,
    loading: ovQ.isLoading,
    emptyTitle: "No health checks",
    emptySubtitle: "No Route 53 health checks configured.",
    tableLabel: "Health checks",
  });

  zoneSelectRef.current = zoneCol.setSelectedItems;

  const selectedZoneId = zoneCol.selectedItems.length === 1 ? zoneCol.selectedItems[0].id : null;
  const selectedHCId = hcCol.selectedItems.length === 1 ? hcCol.selectedItems[0].id : null;

  const recQ = useQuery({
    queryKey: ["route53-records", selectedZoneId],
    queryFn: () => fetchRoute53Records(selectedZoneId!),
    enabled: Boolean(view === "hosted-zones" && selectedZoneId),
  });

  // Create Hosted Zone modal
  const [createZoneOpen, setCreateZoneOpen] = useState(false);
  const [zoneName, setZoneName] = useState("");
  const [zoneComment, setZoneComment] = useState("");
  const [zonePrivate, setZonePrivate] = useState(false);
  const [zoneVpcId, setZoneVpcId] = useState("");

  // Create/Upsert Record modal
  const [recordModalOpen, setRecordModalOpen] = useState(false);
  const [rrName, setRrName] = useState("");
  const [rrType, setRrType] = useState("A");
  const [rrTTL, setRrTTL] = useState("300");
  const [rrValues, setRrValues] = useState("");
  const [rrIsAlias, setRrIsAlias] = useState(false);
  const [rrAliasZoneId, setRrAliasZoneId] = useState("");
  const [rrAliasDNS, setRrAliasDNS] = useState("");
  const [rrPolicy, setRrPolicy] = useState("simple");
  const [rrSetId, setRrSetId] = useState("");
  const [rrWeight, setRrWeight] = useState("100");
  const [rrFailover, setRrFailover] = useState("PRIMARY");
  const [rrHealthCheckId, setRrHealthCheckId] = useState("");

  // Associate VPC modal
  const [assocVpcOpen, setAssocVpcOpen] = useState(false);
  const [assocVpcId, setAssocVpcId] = useState("");

  // Create Health Check modal
  const [hcModalOpen, setHcModalOpen] = useState(false);
  const [hcType, setHcType] = useState("HTTP");
  const [hcTargetKind, setHcTargetKind] = useState<"fqdn" | "ip">("fqdn");
  const [hcFQDN, setHcFQDN] = useState("");
  const [hcIP, setHcIP] = useState("");
  const [hcPort, setHcPort] = useState("80");
  const [hcPath, setHcPath] = useState("/");
  const [hcInterval, setHcInterval] = useState("30");
  const [hcThreshold, setHcThreshold] = useState("3");

  const [busy, setBusy] = useState(false);

  const selectedZone = selectedZoneId ? zones.find((z) => z.id === selectedZoneId) ?? null : null;

  useEffect(() => {
    setCreateZoneOpen(false);
    setRecordModalOpen(false);
    setAssocVpcOpen(false);
    setHcModalOpen(false);
    setRecordFilterText("");
    setRecordTypeFilter("ALL");
    lastZoneRef.current = null;
    clearSplitPanel();
    zoneCol.setSelectedItems([]);
    hcCol.setSelectedItems([]);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, activeRegion, clearSplitPanel]);

  useEffect(() => {
    const rid = route.resourceId;
    if (!rid) {
      lastDeepLinkRef.current = null;
      return;
    }
    const key = `${view}:${rid}`;
    if (lastDeepLinkRef.current === key) return;
    if (view === "hosted-zones") {
      const normalized = rid.replace(/^\/hostedzone\//, "");
      const match = zones.find(
        (z) => z.id === rid || z.id.replace(/^\/hostedzone\//, "") === normalized || z.name === rid || z.name.replace(/\.$/, "") === rid.replace(/\.$/, ""),
      );
      if (match) {
        lastDeepLinkRef.current = key;
        zoneCol.setSelectedItems([match]);
        setPanelOpenNonce((n) => n + 1);
      }
    } else if (view === "health-checks") {
      const match = healthChecks.find((h) => h.id === rid || h.fqdn === rid);
      if (match) {
        lastDeepLinkRef.current = key;
        hcCol.setSelectedItems([match]);
        setPanelOpenNonce((n) => n + 1);
      }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [route.resourceId, view, zones, healthChecks]);

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      await qc.invalidateQueries({ queryKey: ["route53-overview"] });
      await qc.invalidateQueries({ queryKey: ["route53-records"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const openRecordModal = (existing?: Route53Record) => {
    if (existing) {
      setRrName(existing.name);
      setRrType(existing.type);
      setRrTTL(String(existing.ttl ?? 300));
      setRrValues((existing.values ?? []).join("\n"));
      setRrIsAlias(Boolean(existing.aliasTarget));
      setRrAliasZoneId(existing.aliasTarget?.hostedZoneId || "");
      setRrAliasDNS(existing.aliasTarget?.dnsName || "");
    } else {
      setRrName(selectedZone?.name || "");
      setRrType("A");
      setRrTTL("300");
      setRrValues("");
      setRrIsAlias(false);
      setRrAliasZoneId(selectedZone?.id || "");
      setRrAliasDNS("");
    }
    setRecordModalOpen(true);
  };

  const buildRRSetChangeXml = (
    action: "UPSERT" | "DELETE",
    rec: {
      name: string;
      type: string;
      ttl: number;
      values: string[];
      aliasTarget?: { hostedZoneId: string; dnsName: string };
      routingPolicy?: string;
      setIdentifier?: string;
      weight?: number;
      failover?: string;
      healthCheckId?: string;
    },
  ) => {
    const inner = rec.aliasTarget
      ? `<AliasTarget><HostedZoneId>${escapeXml(rec.aliasTarget.hostedZoneId)}</HostedZoneId><DNSName>${escapeXml(rec.aliasTarget.dnsName)}</DNSName><EvaluateTargetHealth>false</EvaluateTargetHealth></AliasTarget>`
      : `<TTL>${rec.ttl}</TTL><ResourceRecords>${rec.values
          .map((v) => `<ResourceRecord><Value>${escapeXml(v)}</Value></ResourceRecord>`)
          .join("")}</ResourceRecords>`;
    let policyXml = "";
    if (rec.routingPolicy && rec.routingPolicy !== "simple") {
      policyXml += `<SetIdentifier>${escapeXml(rec.setIdentifier || `${rec.routingPolicy}-1`)}</SetIdentifier>`;
      if (rec.routingPolicy === "weighted") policyXml += `<Weight>${rec.weight ?? 100}</Weight>`;
      if (rec.routingPolicy === "failover") policyXml += `<Failover>${escapeXml(rec.failover || "PRIMARY")}</Failover>`;
      if (rec.healthCheckId) policyXml += `<HealthCheckId>${escapeXml(rec.healthCheckId)}</HealthCheckId>`;
    }
    return `<ChangeResourceRecordSetsRequest xmlns="https://route53.amazonaws.com/doc/2013-04-01/"><ChangeBatch><Changes><Change><Action>${action}</Action><ResourceRecordSet><Name>${escapeXml(rec.name)}</Name><Type>${escapeXml(rec.type)}</Type>${policyXml}${inner}</ResourceRecordSet></Change></Changes></ChangeBatch></ChangeResourceRecordSetsRequest>`;
  };

  useEffect(() => {
    if (view !== "hosted-zones" || !selectedZone) {
      if (view === "hosted-zones") {
        lastZoneRef.current = null;
        clearSplitPanel();
      }
      return;
    }
    const isNew = lastZoneRef.current !== selectedZone.id;
    lastZoneRef.current = selectedZone.id;
    const records = recQ.data?.records ?? [];
    const zoneVpcs = recQ.data?.vpcs ?? [];
    const nameServers = recQ.data?.name_servers ?? [];
    const filteredRecords = records.filter((r) => {
      if (recordTypeFilter !== "ALL" && r.type !== recordTypeFilter) return false;
      const q = recordFilterText.trim().toLowerCase();
      if (!q) return true;
      const hay = `${r.name} ${r.type} ${(r.values ?? []).join(" ")} ${r.aliasTarget?.dnsName || ""}`.toLowerCase();
      return hay.includes(q);
    });

    setSplitPanel({
      open: isNew ? true : splitOpenRef.current,
      header: `Hosted zone: ${selectedZone.name}`,
      content: (
        <SpaceBetween size="m">
          <KeyValuePairs
            columns={3}
            items={[
              { label: "Hosted zone ID", value: <AwsCopyableValue value={selectedZone.id} copyLabel="Hosted zone ID" /> },
              {
                label: "Type",
                value: selectedZone.privateZone ? (
                  <StatusIndicator type="info">Private</StatusIndicator>
                ) : (
                  <StatusIndicator type="success">Public</StatusIndicator>
                ),
              },
              { label: "Record count", value: String(records.length || selectedZone.recordCount) },
            ]}
          />
          {recQ.isError && <Alert type="error">{String(recQ.error)}</Alert>}
          <Tabs
            tabs={[
              {
                id: "records",
                label: `Records (${records.length})`,
                content: (
                  <SpaceBetween size="s">
                    <SpaceBetween direction="horizontal" size="xs">
                      <Button variant="primary" onClick={() => openRecordModal()}>
                        Create record
                      </Button>
                      {(["ALL", "A", "AAAA", "CNAME", "TXT", "MX", "NS", "SOA"] as const).map((t) => (
                        <Button
                          key={t}
                          variant={recordTypeFilter === t ? "primary" : "normal"}
                          onClick={() => setRecordTypeFilter(t)}
                        >
                          {t === "ALL" ? "All" : t}
                        </Button>
                      ))}
                    </SpaceBetween>
                    <Table<Route53Record>
                      variant="embedded"
                      loading={recQ.isLoading}
                      filter={
                        <TextFilter
                          filteringText={recordFilterText}
                          onChange={({ detail }) => setRecordFilterText(detail.filteringText)}
                          filteringPlaceholder="Filter records by name, type, or value"
                          countText={`${filteredRecords.length} match${filteredRecords.length === 1 ? "" : "es"}`}
                        />
                      }
                      items={filteredRecords}
                      trackBy={(r) => `${r.name}:${r.type}`}
                      columnDefinitions={[
                        { id: "name", header: "Record name", cell: (r) => <ResourceLabel type="dns-record" name={r.name} /> },
                        { id: "type", header: "Type", cell: (r) => r.type },
                        { id: "ttl", header: "TTL", cell: (r) => (r.aliasTarget ? "Alias" : String(r.ttl ?? "—")) },
                        {
                          id: "val",
                          header: "Value / Route traffic to",
                          cell: (r) =>
                            r.aliasTarget ? (
                              <span className="aws-mono">ALIAS → {r.aliasTarget.dnsName}</span>
                            ) : (
                              <span className="aws-mono">{(r.values ?? []).join(", ") || "—"}</span>
                            ),
                        },
                        {
                          id: "act",
                          header: "Actions",
                          cell: (r) => {
                            const isApexProtected =
                              r.name === selectedZone.name && (r.type === "NS" || r.type === "SOA");
                            return (
                              <SpaceBetween direction="horizontal" size="xs">
                                <Button variant="inline-link" onClick={() => openRecordModal(r)}>
                                  Edit
                                </Button>
                                <Button
                                  variant="inline-link"
                                  disabled={isApexProtected || busy}
                                  onClick={() =>
                                    run(`Deleted ${r.type} record ${r.name}`, () =>
                                      awsRest(
                                        "route53",
                                        "ChangeResourceRecordSets",
                                        "POST",
                                        `/2013-04-01/hostedzone/${encodeURIComponent(selectedZone.id)}/rrset`,
                                        {
                                          region: "us-east-1",
                                          headers: { "Content-Type": "application/xml" },
                                          body: buildRRSetChangeXml("DELETE", {
                                            name: r.name,
                                            type: r.type,
                                            ttl: r.ttl ?? 300,
                                            values: r.values ?? [],
                                            aliasTarget: r.aliasTarget,
                                          }),
                                        },
                                      ),
                                    )
                                  }
                                >
                                  Delete
                                </Button>
                              </SpaceBetween>
                            );
                          },
                        },
                      ]}
                      empty={<Box textAlign="center">No records found.</Box>}
                    />
                  </SpaceBetween>
                ),
              },
              selectedZone.privateZone
                ? {
                    id: "vpcs",
                    label: `Associated VPCs (${zoneVpcs.length})`,
                    content: (
                      <SpaceBetween size="s">
                        <Box>
                          <Button
                            onClick={() => {
                              setAssocVpcId(vpcs[0]?.id || "");
                              setAssocVpcOpen(true);
                            }}
                          >
                            Associate VPC
                          </Button>
                        </Box>
                        <Table
                          variant="embedded"
                          items={zoneVpcs}
                          trackBy="vpcId"
                          columnDefinitions={[
                            { id: "vpc", header: "VPC ID", cell: (v) => <ResourceLabel type="vpc" name={v.vpcId} /> },
                            { id: "reg", header: "Region", cell: (v) => v.vpcRegion },
                            {
                              id: "act",
                              header: "Action",
                              cell: (v) => (
                                <Button
                                  variant="inline-link"
                                  disabled={zoneVpcs.length <= 1 || busy}
                                  onClick={() =>
                                    run(`Disassociated ${v.vpcId}`, () =>
                                      awsRest(
                                        "route53",
                                        "DisassociateVPCFromHostedZone",
                                        "POST",
                                        `/2013-04-01/hostedzone/${encodeURIComponent(selectedZone.id)}/disassociatevpc`,
                                        {
                                          region: "us-east-1",
                                          headers: { "Content-Type": "application/xml" },
                                          body: `<DisassociateVPCFromHostedZoneRequest xmlns="https://route53.amazonaws.com/doc/2013-04-01/"><VPC><VPCRegion>${escapeXml(v.vpcRegion)}</VPCRegion><VPCId>${escapeXml(v.vpcId)}</VPCId></VPC></DisassociateVPCFromHostedZoneRequest>`,
                                        },
                                      ),
                                    )
                                  }
                                >
                                  Disassociate
                                </Button>
                              ),
                            },
                          ]}
                          empty={<Box>No associated VPCs.</Box>}
                        />
                      </SpaceBetween>
                    ),
                  }
                : {
                    id: "ns",
                    label: `Name servers (${nameServers.length})`,
                    content: (
                      <SpaceBetween size="xs">
                        {nameServers.length === 0 ? (
                          <Box color="text-body-secondary">No delegation set returned.</Box>
                        ) : (
                          nameServers.map((ns) => (
                            <div key={ns} style={{ display: "flex", alignItems: "center", gap: 8 }}>
                              <span className="aws-mono">{ns}</span>
                              <CopyToClipboard
                                variant="inline"
                                textToCopy={ns}
                                copyButtonText="Copy"
                                copySuccessText="Copied"
                                copyErrorText="Failed"
                              />
                            </div>
                          ))
                        )}
                      </SpaceBetween>
                    ),
                  },
            ]}
          />
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, selectedZone, recQ.data, recQ.isLoading, recQ.isError, vpcs, busy, panelOpenNonce, recordFilterText, recordTypeFilter]);

  const errEntries = Object.entries(ovQ.data?.errors ?? {});
  const errorBanner = (
    <>
      {ovQ.isError && <Alert type="error">{String(ovQ.error)}</Alert>}
      {errEntries.length > 0 && (
        <Alert type="warning" header="Route 53 reported errors">
          {errEntries.map(([k, v]) => (
            <div key={k}>
              <strong>{k}:</strong> {v}
            </div>
          ))}
        </Alert>
      )}
    </>
  );

  if (view === "resolver") {
    return <Route53ResolverPanel />;
  }

  if (view === "health-checks") {
    if (hcModalOpen) {
      return (
        <AwsCreatePage
          title="Create health check"
          description="Monitor the health and performance of your web servers and endpoints."
          service="route53"
          view="health-checks"
          iconId="route53"
          submitLabel="Create health check"
          loading={busy}
          onCancel={() => setHcModalOpen(false)}
          onSubmit={() =>
            void run("Created health check", async () => {
              const targetXml =
                hcTargetKind === "ip"
                  ? `<IPAddress>${escapeXml(hcIP.trim())}</IPAddress>`
                  : `<FullyQualifiedDomainName>${escapeXml(hcFQDN.trim())}</FullyQualifiedDomainName>`;
              const pathXml =
                hcType !== "TCP" && hcPath.trim()
                  ? `<ResourcePath>${escapeXml(hcPath.trim())}</ResourcePath>`
                  : "";
              const xmlBody = `<CreateHealthCheckRequest xmlns="https://route53.amazonaws.com/doc/2013-04-01/"><CallerReference>${callerRef("hc")}</CallerReference><HealthCheckConfig>${targetXml}<Port>${Number(hcPort) || 80}</Port><Type>${escapeXml(hcType)}</Type>${pathXml}<RequestInterval>${Number(hcInterval) || 30}</RequestInterval><FailureThreshold>${Number(hcThreshold) || 3}</FailureThreshold></HealthCheckConfig></CreateHealthCheckRequest>`;
              await awsRest("route53", "CreateHealthCheck", "POST", "/2013-04-01/healthcheck", {
                region: "us-east-1",
                headers: { "Content-Type": "application/xml" },
                body: xmlBody,
              });
              setHcModalOpen(false);
            })
          }
        >
          <Container header={<Header variant="h2">Endpoint configuration</Header>}>
            <SpaceBetween size="m">
              <ColumnLayout columns={2}>
                <FormField label="Protocol">
                  <Select
                    selectedOption={HC_TYPES.find((o) => o.value === hcType) ?? HC_TYPES[0]}
                    onChange={({ detail }) => {
                      const t = detail.selectedOption.value || "HTTP";
                      setHcType(t);
                      if (t === "HTTPS") setHcPort("443");
                      else if (t === "HTTP") setHcPort("80");
                    }}
                    options={HC_TYPES}
                  />
                </FormField>
                <FormField label="Specify endpoint by">
                  <Select
                    selectedOption={{ value: hcTargetKind, label: hcTargetKind === "ip" ? "IP address" : "Domain name" }}
                    onChange={({ detail }) => setHcTargetKind(detail.selectedOption.value === "ip" ? "ip" : "fqdn")}
                    options={[
                      { value: "fqdn", label: "Domain name" },
                      { value: "ip", label: "IP address" },
                    ]}
                  />
                </FormField>
              </ColumnLayout>
              {hcTargetKind === "ip" ? (
                <FormField label="IP address">
                  <Input value={hcIP} onChange={({ detail }) => setHcIP(detail.value)} placeholder="10.70.1.55" />
                </FormField>
              ) : (
                <FormField label="Domain name">
                  <Input value={hcFQDN} onChange={({ detail }) => setHcFQDN(detail.value)} placeholder="api.arena.example.com" />
                </FormField>
              )}
              <ColumnLayout columns={2}>
                <FormField label="Port">
                  <Input type="number" value={hcPort} onChange={({ detail }) => setHcPort(detail.value)} />
                </FormField>
                {hcType !== "TCP" && (
                  <FormField label="Path">
                    <Input value={hcPath} onChange={({ detail }) => setHcPath(detail.value)} placeholder="/health" />
                  </FormField>
                )}
              </ColumnLayout>
            </SpaceBetween>
          </Container>
          <Container header={<Header variant="h2">Advanced configuration</Header>}>
            <ColumnLayout columns={2}>
              <FormField label="Request interval (seconds)">
                <Input type="number" value={hcInterval} onChange={({ detail }) => setHcInterval(detail.value)} />
              </FormField>
              <FormField label="Failure threshold">
                <Input type="number" value={hcThreshold} onChange={({ detail }) => setHcThreshold(detail.value)} />
              </FormField>
            </ColumnLayout>
          </Container>
        </AwsCreatePage>
      );
    }

    return (
      <SpaceBetween size="l">
        {errorBanner}
        <Table<Route53HealthCheck>
          {...hcCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={hcCol.headerCounter}
              info={<AwsInfoLink service="route53" view="health-checks" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh health checks" onClick={() => ovQ.refetch()} />
                  <ButtonDropdown
                    disabled={hcCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") setDeleteHCModal([...hcCol.selectedItems]);
                    }}
                    items={[{ id: "delete", text: hcCol.selectedItems.length > 1 ? `Delete (${hcCol.selectedItems.length})` : "Delete" }]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button
                    variant="primary"
                    onClick={() => {
                      setHcType("HTTP");
                      setHcTargetKind("fqdn");
                      setHcFQDN("");
                      setHcIP("");
                      setHcPort("80");
                      setHcPath("/health");
                      setHcInterval("30");
                      setHcThreshold("3");
                      setHcModalOpen(true);
                    }}
                  >
                    Create health check
                  </Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap">
                <ServiceIcon id="route53" size="md" />
                <span>Health checks</span>
              </span>
            </Header>
          }
        />
        <AwsConfirmDeleteModal
          visible={deleteHCModal !== null}
          title={`Delete health check${(deleteHCModal?.length ?? 0) === 1 ? "" : "s"}`}
          resourceType="health check"
          resourceNames={(deleteHCModal ?? []).map((h) => h.id)}
          confirmWord="delete"
          loading={busy}
          onDismiss={() => setDeleteHCModal(null)}
          onConfirm={() => {
            const items = deleteHCModal ?? [];
            if (items.length === 0) return;
            void run(`Deleted ${items.length} health check(s)`, async () => {
              for (const h of items) {
                await awsRest(
                  "route53",
                  "DeleteHealthCheck",
                  "DELETE",
                  `/2013-04-01/healthcheck/${encodeURIComponent(h.id)}`,
                  { region: "us-east-1" },
                );
              }
              hcCol.setSelectedItems([]);
              setDeleteHCModal(null);
            });
          }}
        />
      </SpaceBetween>
    );
  }

  if (createZoneOpen) {
    return (
      <AwsCreatePage
        title="Create hosted zone"
        description="A hosted zone holds DNS records for a domain or subdomain."
        service="route53"
        view="hosted-zones"
        iconId="route53"
        submitLabel="Create hosted zone"
        loading={busy}
        submitDisabled={!zoneName.trim() || (zonePrivate && !zoneVpcId)}
        onCancel={() => setCreateZoneOpen(false)}
        onSubmit={() =>
          void run(`Created hosted zone ${zoneName.trim()}`, async () => {
            const vpcXml = zonePrivate
              ? `<VPC><VPCRegion>${escapeXml(activeRegion)}</VPCRegion><VPCId>${escapeXml(zoneVpcId)}</VPCId></VPC>`
              : "";
            const body = `<CreateHostedZoneRequest xmlns="https://route53.amazonaws.com/doc/2013-04-01/"><Name>${escapeXml(zoneName.trim())}</Name>${vpcXml}<CallerReference>${callerRef("hz")}</CallerReference><HostedZoneConfig><Comment>${escapeXml(zoneComment.trim())}</Comment><PrivateZone>${zonePrivate ? "true" : "false"}</PrivateZone></HostedZoneConfig></CreateHostedZoneRequest>`;
            await awsRest("route53", "CreateHostedZone", "POST", "/2013-04-01/hostedzone", {
              region: "us-east-1",
              headers: { "Content-Type": "application/xml" },
              body,
            });
            setCreateZoneOpen(false);
          })
        }
        summary={
          <Container header={<Header variant="h2">Hosted zone summary</Header>}>
            <KeyValuePairs
              items={[
                { label: "Domain name", value: zoneName.trim() || "—" },
                { label: "Type", value: zonePrivate ? "Private hosted zone" : "Public hosted zone" },
                { label: "VPC", value: zonePrivate ? (zoneVpcId || "Not selected") : "N/A" },
              ]}
            />
          </Container>
        }
      >
        <Container header={<Header variant="h2">Hosted zone configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="Domain name" description="Example: arena.internal or arena.example.com">
              <Input value={zoneName} onChange={({ detail }) => setZoneName(detail.value)} placeholder="arena.internal" />
            </FormField>
            <FormField label="Description - optional">
              <Input value={zoneComment} onChange={({ detail }) => setZoneComment(detail.value)} placeholder="Optional comment" />
            </FormField>
            <FormField label="Type">
              <Tiles
                value={zonePrivate ? "private" : "public"}
                onChange={({ detail }) => setZonePrivate(detail.value === "private")}
                columns={2}
                items={[
                  { value: "public", label: "Public hosted zone", description: "Determines how traffic is routed on the internet." },
                  { value: "private", label: "Private hosted zone", description: "Resolves inside associated VPCs via dnsmasq." },
                ]}
              />
            </FormField>
          </SpaceBetween>
        </Container>
        {zonePrivate && (
          <Container header={<Header variant="h2">VPCs to associate with the hosted zone</Header>}>
            <FormField label={`VPC (${activeRegion})`}>
              <Select
                selectedOption={
                  zoneVpcId
                    ? { value: zoneVpcId, label: vpcs.find((v) => v.id === zoneVpcId)?.cidr_block ? `${zoneVpcId} (${vpcs.find((v) => v.id === zoneVpcId)!.cidr_block})` : zoneVpcId }
                    : null
                }
                onChange={({ detail }) => setZoneVpcId(detail.selectedOption.value || "")}
                options={vpcs.map((v) => ({ value: v.id, label: `${v.id} (${v.cidr_block})` }))}
                placeholder="Select a VPC"
              />
            </FormField>
          </Container>
        )}
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {errorBanner}
      <Table<Route53Zone>
        {...zoneCol.tableProps}
        stickyHeader={false}
        onSelectionChange={({ detail }) => {
          zoneCol.setSelectedItems(detail.selectedItems);
          if (detail.selectedItems.length === 1) {
            lastZoneRef.current = null;
            setPanelOpenNonce((n) => n + 1);
          }
        }}
        header={
          <Header
            variant="h1"
            counter={zoneCol.headerCounter}
            info={<AwsInfoLink service="route53" view="hosted-zones" />}
            description="Global DNS management with real Private Hosted Zone resolution inside VPCs."
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" ariaLabel="Refresh hosted zones" onClick={() => ovQ.refetch()} />
                <ButtonDropdown
                  disabled={zoneCol.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteZonesModal([...zoneCol.selectedItems]);
                  }}
                  items={[{ id: "delete", text: zoneCol.selectedItems.length > 1 ? `Delete (${zoneCol.selectedItems.length})` : "Delete" }]}
                >
                  Actions
                </ButtonDropdown>
                <Button
                  variant="primary"
                  onClick={() => {
                    setZoneName("");
                    setZoneComment("");
                    setZonePrivate(false);
                    setZoneVpcId(vpcs[0]?.id || "");
                    setCreateZoneOpen(true);
                  }}
                >
                  Create hosted zone
                </Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap">
              <ServiceIcon id="route53" size="md" />
              <span>Hosted zones</span>
            </span>
          </Header>
        }
      />

      <Modal
        visible={recordModalOpen}
        onDismiss={() => setRecordModalOpen(false)}
        header={`Create / update record in ${selectedZone?.name || ""}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setRecordModalOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!selectedZone || !rrName.trim()}
                onClick={() =>
                  selectedZone &&
                  run(`Saved ${rrType} record ${rrName.trim()}`, async () => {
                    const vals = rrValues
                      .split(/\r?\n/)
                      .map((s) => s.trim())
                      .filter(Boolean);
                    const body = buildRRSetChangeXml("UPSERT", {
                      name: rrName.trim(),
                      type: rrType,
                      ttl: Number(rrTTL) || 300,
                      values: vals,
                      aliasTarget:
                        rrIsAlias && rrAliasDNS.trim()
                          ? { hostedZoneId: rrAliasZoneId.trim() || selectedZone.id, dnsName: rrAliasDNS.trim() }
                          : undefined,
                      routingPolicy: rrPolicy,
                      setIdentifier: rrSetId.trim() || undefined,
                      weight: rrPolicy === "weighted" ? Number(rrWeight) || 0 : undefined,
                      failover: rrPolicy === "failover" ? rrFailover : undefined,
                      healthCheckId: rrHealthCheckId.trim() || undefined,
                    });
                    await awsRest(
                      "route53",
                      "ChangeResourceRecordSets",
                      "POST",
                      `/2013-04-01/hostedzone/${encodeURIComponent(selectedZone.id)}/rrset`,
                      {
                        region: "us-east-1",
                        headers: { "Content-Type": "application/xml" },
                        body,
                      },
                    );
                    setRecordModalOpen(false);
                  })
                }
              >
                Save record
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Record name">
            <Input value={rrName} onChange={({ detail }) => setRrName(detail.value)} placeholder="api.arena.internal" />
          </FormField>
          <FormField label="Record type">
            <Select
              selectedOption={RECORD_TYPES.find((o) => o.value === rrType) ?? RECORD_TYPES[0]}
              onChange={({ detail }) => setRrType(detail.selectedOption.value || "A")}
              options={RECORD_TYPES}
            />
          </FormField>
          <FormField label="Routing policy">
            <Select
              selectedOption={{
                value: rrPolicy,
                label: rrPolicy.charAt(0).toUpperCase() + rrPolicy.slice(1),
              }}
              onChange={({ detail }) => setRrPolicy(detail.selectedOption.value || "simple")}
              options={[
                { value: "simple", label: "Simple" },
                { value: "weighted", label: "Weighted" },
                { value: "failover", label: "Failover" },
                { value: "latency", label: "Latency" },
                { value: "geolocation", label: "Geolocation" },
              ]}
            />
          </FormField>
          {rrPolicy !== "simple" && (
            <SpaceBetween size="s">
              <FormField label="Record ID (SetIdentifier)">
                <Input value={rrSetId} onChange={({ detail }) => setRrSetId(detail.value)} placeholder={`${rrPolicy}-1`} />
              </FormField>
              {rrPolicy === "weighted" && (
                <FormField label="Weight (0–255)">
                  <Input type="number" value={rrWeight} onChange={({ detail }) => setRrWeight(detail.value)} />
                </FormField>
              )}
              {rrPolicy === "failover" && (
                <FormField label="Failover record type">
                  <Select
                    selectedOption={{ value: rrFailover, label: rrFailover }}
                    onChange={({ detail }) => setRrFailover(detail.selectedOption.value || "PRIMARY")}
                    options={[
                      { value: "PRIMARY", label: "PRIMARY" },
                      { value: "SECONDARY", label: "SECONDARY" },
                    ]}
                  />
                </FormField>
              )}
              <FormField label="Health check ID (optional)">
                <Input value={rrHealthCheckId} onChange={({ detail }) => setRrHealthCheckId(detail.value)} placeholder="hc-..." />
              </FormField>
            </SpaceBetween>
          )}
          <Checkbox checked={rrIsAlias} onChange={({ detail }) => setRrIsAlias(detail.checked)}>
            Alias record
          </Checkbox>
          {rrIsAlias ? (
            <>
              <FormField label="Target hosted zone ID">
                <Input value={rrAliasZoneId} onChange={({ detail }) => setRrAliasZoneId(detail.value)} />
              </FormField>
              <FormField label="Target DNS name">
                <Input value={rrAliasDNS} onChange={({ detail }) => setRrAliasDNS(detail.value)} placeholder="alb.us-east-1.elb.amazonaws.com" />
              </FormField>
            </>
          ) : (
            <>
              <FormField label="TTL (seconds)">
                <Input type="number" value={rrTTL} onChange={({ detail }) => setRrTTL(detail.value)} />
              </FormField>
              <FormField label="Value" description="One value per line (IPv4, IPv6, hostname, or quoted TXT).">
                <Textarea rows={4} value={rrValues} onChange={({ detail }) => setRrValues(detail.value)} placeholder="10.70.1.55" />
              </FormField>
            </>
          )}
        </SpaceBetween>
      </Modal>

      <Modal
        visible={assocVpcOpen}
        onDismiss={() => setAssocVpcOpen(false)}
        header="Associate VPC with hosted zone"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setAssocVpcOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!selectedZone || !assocVpcId}
                onClick={() =>
                  selectedZone &&
                  run(`Associated VPC ${assocVpcId}`, async () => {
                    const body = `<AssociateVPCWithHostedZoneRequest xmlns="https://route53.amazonaws.com/doc/2013-04-01/"><VPC><VPCRegion>${escapeXml(activeRegion)}</VPCRegion><VPCId>${escapeXml(assocVpcId)}</VPCId></VPC></AssociateVPCWithHostedZoneRequest>`;
                    await awsRest(
                      "route53",
                      "AssociateVPCWithHostedZone",
                      "POST",
                      `/2013-04-01/hostedzone/${encodeURIComponent(selectedZone.id)}/associatevpc`,
                      {
                        region: "us-east-1",
                        headers: { "Content-Type": "application/xml" },
                        body,
                      },
                    );
                    setAssocVpcOpen(false);
                  })
                }
              >
                Associate
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <FormField label={`VPC (${activeRegion})`}>
          <Select
            selectedOption={assocVpcId ? { value: assocVpcId, label: assocVpcId } : null}
            onChange={({ detail }) => setAssocVpcId(detail.selectedOption.value || "")}
            options={vpcs.map((v) => ({ value: v.id, label: `${v.id} (${v.cidr_block})` }))}
          />
        </FormField>
      </Modal>

      <AwsConfirmDeleteModal
        visible={deleteZonesModal !== null}
        title={`Delete hosted zone${(deleteZonesModal?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="hosted zone"
        resourceNames={(deleteZonesModal ?? []).map((z) => z.name)}
        confirmWord="delete"
        loading={busy}
        onDismiss={() => setDeleteZonesModal(null)}
        onConfirm={() => {
          const items = deleteZonesModal ?? [];
          if (items.length === 0) return;
          void run(`Deleted ${items.length} hosted zone(s)`, async () => {
            for (const z of items) {
              await awsRest(
                "route53",
                "DeleteHostedZone",
                "DELETE",
                `/2013-04-01/hostedzone/${encodeURIComponent(z.id)}`,
                { region: "us-east-1" },
              );
            }
            zoneCol.setSelectedItems([]);
            setDeleteZonesModal(null);
          });
        }}
      />
    </SpaceBetween>
  );
}
