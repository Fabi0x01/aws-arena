import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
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

interface CMNamespace { Id?: string; Arn?: string; Name?: string; Type?: string; Vpc?: string; ServiceCount?: number; }
interface CMService { Id?: string; Arn?: string; Name?: string; NamespaceId?: string; Type?: string; InstanceCount?: number; }
interface CMInstance { Id?: string; Attributes?: Record<string, string>; HealthStatus?: string; }

const NS_TYPES = [
  { label: "Private DNS (VPC)", value: "DNS_PRIVATE" },
  { label: "Public DNS", value: "DNS_PUBLIC" },
  { label: "HTTP", value: "HTTP" },
];
const HEALTH_FILTERS = [
  { label: "HEALTHY", value: "HEALTHY" },
  { label: "UNHEALTHY", value: "UNHEALTHY" },
  { label: "ALL", value: "ALL" },
  { label: "HEALTHY_OR_ELSE_ALL", value: "HEALTHY_OR_ELSE_ALL" },
];

function ServiceDetailsPanel({
  svc,
  nsName,
  activeRegion,
  onRegisterClick,
}: {
  svc: CMService;
  nsName: string;
  activeRegion: string;
  onRegisterClick: () => void;
}) {
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const [healthFilter, setHealthFilter] = useState("HEALTHY");
  const [discovered, setDiscovered] = useState<Array<{ InstanceId?: string; HealthStatus?: string; Attributes?: Record<string, string> }> | null>(null);

  const instQ = useQuery({
    queryKey: ["cloudmap", "instances", activeRegion, svc.Id],
    queryFn: () => awsJson<{ Instances?: CMInstance[] }>("servicediscovery", "Route53AutoNaming_v20170314", "ListInstances", { ServiceId: svc.Id }, "1.1", activeRegion),
    enabled: !!svc.Id,
  });
  const instances = instQ.data?.Instances ?? [];
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const setHealth = async (instId: string, status: "HEALTHY" | "UNHEALTHY") => {
    try {
      await awsJson("servicediscovery", "Route53AutoNaming_v20170314", "UpdateInstanceCustomHealthStatus", { ServiceId: svc.Id, InstanceId: instId, Status: status }, "1.1", activeRegion);
      notifySuccess(`Marked ${instId} as ${status}`);
      await qc.invalidateQueries({ queryKey: ["cloudmap", "instances", activeRegion, svc.Id] });
    } catch (e) { notifyError("Health update failed", errMsg(e)); }
  };

  const deregister = async (instId: string) => {
    try {
      await awsJson("servicediscovery", "Route53AutoNaming_v20170314", "DeregisterInstance", { ServiceId: svc.Id, InstanceId: instId }, "1.1", activeRegion);
      notifySuccess(`Deregistered ${instId}`);
      await qc.invalidateQueries({ queryKey: ["cloudmap"] });
    } catch (e) { notifyError("Deregister failed", errMsg(e)); }
  };

  const runDiscover = async () => {
    try {
      const res = await awsJson<{ Instances?: Array<{ InstanceId?: string; HealthStatus?: string; Attributes?: Record<string, string> }> }>(
        "servicediscovery", "Route53AutoNaming_v20170314", "DiscoverInstances",
        { NamespaceName: nsName, ServiceName: svc.Name, HealthStatus: healthFilter },
        "1.1", activeRegion,
      );
      setDiscovered(res.Instances ?? []);
    } catch (e) { notifyError("DiscoverInstances failed", errMsg(e)); }
  };

  return (
    <Tabs
      tabs={[
        {
          id: "details",
          label: "Details",
          content: (
            <KeyValuePairs
              columns={2}
              items={[
                { label: "Service ID", value: <AwsCopyableValue value={svc.Id} copyLabel="Service ID" /> },
                { label: "Namespace ID", value: svc.NamespaceId || "—" },
                { label: "Instances", value: String(svc.InstanceCount ?? instances.length) },
                { label: "ARN", value: <AwsCopyableValue value={svc.Arn} copyLabel="ARN" /> },
              ]}
            />
          ),
        },
        {
          id: "instances",
          label: `Instances (${instances.length})`,
          content: (
            <SpaceBetween size="s">
              <Button onClick={onRegisterClick}>Register instance</Button>
              <Table
                variant="embedded"
                items={instances}
                columnDefinitions={[
                  { id: "id", header: "Instance ID", cell: (i) => i.Id || "—" },
                  { id: "ip", header: "IPv4:Port", cell: (i) => `${i.Attributes?.AWS_INSTANCE_IPV4 || "—"}:${i.Attributes?.AWS_INSTANCE_PORT || "—"}` },
                  { id: "health", header: "Health", cell: (i) => <StatusIndicator type={i.HealthStatus === "UNHEALTHY" ? "error" : "success"}>{i.HealthStatus || "HEALTHY"}</StatusIndicator> },
                  {
                    id: "act",
                    header: "Actions",
                    cell: (i) => i.Id ? (
                      <SpaceBetween direction="horizontal" size="xs">
                        <Button variant="inline-link" onClick={() => void setHealth(i.Id!, i.HealthStatus === "UNHEALTHY" ? "HEALTHY" : "UNHEALTHY")}>
                          Mark {i.HealthStatus === "UNHEALTHY" ? "Healthy" : "Unhealthy"}
                        </Button>
                        <Button variant="inline-link" onClick={() => void deregister(i.Id!)}>Deregister</Button>
                      </SpaceBetween>
                    ) : null,
                  },
                ]}
                empty={<Box>No registered instances</Box>}
              />
            </SpaceBetween>
          ),
        },
        {
          id: "discover",
          label: "Discover",
          content: (
            <SpaceBetween size="s">
              <SpaceBetween direction="horizontal" size="xs">
                <Select
                  selectedOption={HEALTH_FILTERS.find((o) => o.value === healthFilter) ?? HEALTH_FILTERS[0]}
                  onChange={({ detail }) => setHealthFilter(detail.selectedOption.value || "HEALTHY")}
                  options={HEALTH_FILTERS}
                />
                <Button variant="primary" disabled={!nsName} onClick={() => void runDiscover()}>DiscoverInstances</Button>
              </SpaceBetween>
              {discovered !== null && (
                <Box variant="code">{JSON.stringify(discovered, null, 2)}</Box>
              )}
            </SpaceBetween>
          ),
        },
      ]}
    />
  );
}

export function CloudMapPage() {
  useLayoutContentType("table");
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "services" ? "services" : "namespaces";
  const vpcQ = useVPCOverview();
  const vpcs = vpcQ.data?.vpcs ?? [];

  const nsQ = useQuery({
    queryKey: ["cloudmap", "namespaces", activeRegion],
    queryFn: () =>
      awsJson<{ Namespaces?: CMNamespace[] }>(
        "servicediscovery",
        "Route53AutoNaming_v20170314",
        "ListNamespaces",
        {},
        "1.1",
        activeRegion,
      ),
  });
  const svcQ = useQuery({
    queryKey: ["cloudmap", "services", activeRegion],
    queryFn: () =>
      awsJson<{ Services?: CMService[] }>(
        "servicediscovery",
        "Route53AutoNaming_v20170314",
        "ListServices",
        {},
        "1.1",
        activeRegion,
      ),
    enabled: view === "services",
  });

  const namespaces = useMemo(() => nsQ.data?.Namespaces ?? [], [nsQ.data?.Namespaces]);
  const services = useMemo(() => svcQ.data?.Services ?? [], [svcQ.data?.Services]);

  const selectNsRef = useRef<((items: readonly CMNamespace[]) => void) | null>(null);
  const selectSvcRef = useRef<((items: readonly CMService[]) => void) | null>(null);

  const nsColumns = useMemo<AwsColumnDef<CMNamespace>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, sortValue: (n) => n.Name || "", cell: (n) => <Link onFollow={() => selectNsRef.current?.([n])}>{n.Name || n.Id || "—"}</Link> },
      { id: "id", header: "Namespace ID", sortValue: (n) => n.Id || "", cell: (n) => <AwsCopyableValue value={n.Id} copyLabel="Namespace ID" /> },
      { id: "type", header: "Type", sortValue: (n) => n.Type || "", cell: (n) => n.Type || "—" },
      { id: "vpc", header: "VPC", sortValue: (n) => n.Vpc || "", cell: (n) => n.Vpc || "—" },
      { id: "count", header: "Services", sortValue: (n) => n.ServiceCount ?? 0, cell: (n) => String(n.ServiceCount ?? 0) },
    ],
    [],
  );

  const svcColumns = useMemo<AwsColumnDef<CMService>[]>(
    () => [
      { id: "name", header: "Service name", alwaysVisible: true, sortValue: (s) => s.Name || "", cell: (s) => <Link onFollow={() => selectSvcRef.current?.([s])}>{s.Name || s.Id || "—"}</Link> },
      { id: "id", header: "Service ID", sortValue: (s) => s.Id || "", cell: (s) => <AwsCopyableValue value={s.Id} copyLabel="Service ID" /> },
      { id: "ns", header: "Namespace ID", sortValue: (s) => s.NamespaceId || "", cell: (s) => s.NamespaceId || "—" },
      { id: "instances", header: "Instances", sortValue: (s) => s.InstanceCount ?? 0, cell: (s) => String(s.InstanceCount ?? 0) },
    ],
    [],
  );

  const nsCol = useAwsCollection<CMNamespace>({
    items: namespaces,
    columnDefinitions: nsColumns,
    trackBy: (n) => n.Id || n.Name || "",
    storageKey: "cloudmap.namespaces",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter namespaces",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (n) => n.Name },
      { key: "type", propertyLabel: "Type", getValue: (n) => n.Type },
      { key: "vpc", propertyLabel: "VPC", getValue: (n) => n.Vpc },
    ],
    emptyTitle: "No Cloud Map namespaces",
  });
  selectNsRef.current = nsCol.setSelectedItems;

  const svcCol = useAwsCollection<CMService>({
    items: services,
    columnDefinitions: svcColumns,
    trackBy: (s) => s.Id || s.Name || "",
    storageKey: "cloudmap.services",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter services",
    filteringProperties: [
      { key: "name", propertyLabel: "Service name", getValue: (s) => s.Name },
      { key: "ns", propertyLabel: "Namespace ID", getValue: (s) => s.NamespaceId },
    ],
    emptyTitle: "No Cloud Map services",
  });
  selectSvcRef.current = svcCol.setSelectedItems;

  const selNs = nsCol.selectedItems[0];
  const selSvc = svcCol.selectedItems[0];

  const [createNsOpen, setCreateNsOpen] = useState(false);
  const [nsName, setNsName] = useState("");
  const [nsType, setNsType] = useState("DNS_PRIVATE");
  const [nsVpc, setNsVpc] = useState("");
  const [createSvcOpen, setCreateSvcOpen] = useState(false);
  const [svcName, setSvcName] = useState("");
  const [svcNsId, setSvcNsId] = useState("");
  const [regOpen, setRegOpen] = useState(false);
  const [instId, setInstId] = useState("i-1");
  const [instIp, setInstIp] = useState("10.0.1.10");
  const [instPort, setInstPort] = useState("8080");
  const [deleteTarget, setDeleteTarget] = useState<{ kind: "ns" | "svc"; id: string; name: string } | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (view === "namespaces" && selNs) {
      setSplitPanel({
        header: selNs.Name || selNs.Id || "Namespace",
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Namespace ID", value: <AwsCopyableValue value={selNs.Id} copyLabel="Namespace ID" /> },
              { label: "Type", value: <StatusIndicator type="success">{selNs.Type || "—"}</StatusIndicator> },
              { label: "VPC", value: selNs.Vpc || "—" },
              { label: "ARN", value: <AwsCopyableValue value={selNs.Arn} copyLabel="ARN" /> },
            ]}
          />
        ),
      });
      return;
    }
    if (view === "services" && selSvc) {
      const nsName = namespaces.find((n) => n.Id === selSvc.NamespaceId)?.Name || "";
      setSplitPanel({
        header: selSvc.Name || selSvc.Id || "Service",
        content: <ServiceDetailsPanel svc={selSvc} nsName={nsName} activeRegion={activeRegion} onRegisterClick={() => setRegOpen(true)} />,
      });
      return;
    }
    clearSplitPanel();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, selNs, selSvc, namespaces, activeRegion]);

  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const handleCreateNs = async () => {
    if (!nsName.trim()) return;
    setBusy(true);
    try {
      const op =
        nsType === "DNS_PRIVATE"
          ? "CreatePrivateDnsNamespace"
          : nsType === "DNS_PUBLIC"
            ? "CreatePublicDnsNamespace"
            : "CreateHttpNamespace";
      await awsJson("servicediscovery", "Route53AutoNaming_v20170314", op, {
        Name: nsName.trim(),
        ...(nsType === "DNS_PRIVATE" ? { Vpc: nsVpc.trim() } : {}),
      }, "1.1", activeRegion);
      notifySuccess(`Created namespace ${nsName.trim()}`);
      setCreateNsOpen(false);
      setNsName("");
      setNsVpc("");
      await qc.invalidateQueries({ queryKey: ["cloudmap"] });
    } catch (e) {
      notifyError("Create namespace failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleCreateSvc = async () => {
    if (!svcName.trim() || !svcNsId.trim()) return;
    setBusy(true);
    try {
      await awsJson("servicediscovery", "Route53AutoNaming_v20170314", "CreateService", {
        Name: svcName.trim(),
        NamespaceId: svcNsId.trim(),
      }, "1.1", activeRegion);
      notifySuccess(`Created service ${svcName.trim()}`);
      setCreateSvcOpen(false);
      setSvcName("");
      await qc.invalidateQueries({ queryKey: ["cloudmap"] });
    } catch (e) {
      notifyError("Create service failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleRegister = async () => {
    if (!selSvc?.Id || !instId.trim()) return;
    setBusy(true);
    try {
      await awsJson("servicediscovery", "Route53AutoNaming_v20170314", "RegisterInstance", {
        ServiceId: selSvc.Id,
        InstanceId: instId.trim(),
        Attributes: { AWS_INSTANCE_IPV4: instIp.trim(), AWS_INSTANCE_PORT: instPort.trim() },
      }, "1.1", activeRegion);
      notifySuccess(`Registered instance ${instId.trim()}`);
      setRegOpen(false);
      await qc.invalidateQueries({ queryKey: ["cloudmap"] });
    } catch (e) {
      notifyError("Register instance failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async () => {
    if (!deleteTarget) return;
    setBusy(true);
    try {
      const op = deleteTarget.kind === "ns" ? "DeleteNamespace" : "DeleteService";
      await awsJson("servicediscovery", "Route53AutoNaming_v20170314", op, { Id: deleteTarget.id }, "1.1", activeRegion);
      notifySuccess(`Deleted ${deleteTarget.name}`);
      setDeleteTarget(null);
      await qc.invalidateQueries({ queryKey: ["cloudmap"] });
    } catch (e) {
      notifyError("Delete failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  if (createNsOpen) {
    return (
      <AwsCreatePage
        title="Create namespace"
        description="Register a Cloud Map private DNS, public DNS, or HTTP service discovery namespace."
        service="cloudmap"
        view="namespaces"
        iconId="cloudmap"
        submitLabel="Create namespace"
        loading={busy}
        submitDisabled={!nsName.trim() || (nsType === "DNS_PRIVATE" && !nsVpc.trim())}
        onCancel={() => setCreateNsOpen(false)}
        onSubmit={() => void handleCreateNs()}
      >
        <Container header={<Header variant="h2">Namespace configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="Namespace name"><Input value={nsName} onChange={(e) => setNsName(e.detail.value)} placeholder="local.internal" /></FormField>
            <FormField label="Type">
              <Select
                selectedOption={NS_TYPES.find((o) => o.value === nsType) ?? NS_TYPES[0]}
                onChange={(e) => setNsType(e.detail.selectedOption.value || "DNS_PRIVATE")}
                options={NS_TYPES}
              />
            </FormField>
            {nsType === "DNS_PRIVATE" && (
              <FormField label="VPC">
                <AwsVpcSelect vpcs={vpcs} value={nsVpc} onChange={setNsVpc} loading={vpcQ.isLoading} />
              </FormField>
            )}
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {(nsQ.isError || svcQ.isError) && <AccessDeniedAlert error={nsQ.error || svcQ.error} />}
      {view === "namespaces" ? (
        <Table
          {...nsCol.tableProps}
          header={
            <Header
              counter={`(${namespaces.length})`}
              info={<AwsInfoLink service="cloudmap" view="namespaces" ariaLabel="Cloud Map namespaces info" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button onClick={() => void nsQ.refetch()} iconName="refresh" ariaLabel="Refresh" />
                  <Button disabled={!selNs?.Id} onClick={() => selNs?.Id && setDeleteTarget({ kind: "ns", id: selNs.Id, name: selNs.Name || selNs.Id })}>Delete</Button>
                  <Button variant="primary" onClick={() => setCreateNsOpen(true)}>Create namespace</Button>
                </SpaceBetween>
              }
            >
              <SpaceBetween direction="horizontal" size="xs" alignItems="center">
                <ServiceIcon id="cloudmap" size="sm" />
                <span>Cloud Map namespaces</span>
              </SpaceBetween>
            </Header>
          }
        />
      ) : (
        <Table
          {...svcCol.tableProps}
          header={
            <Header
              counter={`(${services.length})`}
              info={<AwsInfoLink service="cloudmap" view="services" ariaLabel="Cloud Map services info" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button onClick={() => void svcQ.refetch()} iconName="refresh" ariaLabel="Refresh" />
                  <Button disabled={!selSvc?.Id} onClick={() => setRegOpen(true)}>Register instance</Button>
                  <Button disabled={!selSvc?.Id} onClick={() => selSvc?.Id && setDeleteTarget({ kind: "svc", id: selSvc.Id, name: selSvc.Name || selSvc.Id })}>Delete</Button>
                  <Button variant="primary" onClick={() => { setSvcNsId(namespaces[0]?.Id || ""); setCreateSvcOpen(true); }}>Create service</Button>
                </SpaceBetween>
              }
            >
              <SpaceBetween direction="horizontal" size="xs" alignItems="center">
                <ServiceIcon id="cloudmap" size="sm" />
                <span>Cloud Map services</span>
              </SpaceBetween>
            </Header>
          }
        />
      )}

      <Modal
        visible={createSvcOpen}
        onDismiss={() => setCreateSvcOpen(false)}
        header="Create Cloud Map service"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setCreateSvcOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} onClick={() => void handleCreateSvc()}>Create</Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Service name"><Input value={svcName} onChange={(e) => setSvcName(e.detail.value)} placeholder="api" /></FormField>
          <FormField label="Namespace ID"><Input value={svcNsId} onChange={(e) => setSvcNsId(e.detail.value)} placeholder="ns-..." /></FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={regOpen}
        onDismiss={() => setRegOpen(false)}
        header={`Register instance in ${selSvc?.Name || ""}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setRegOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} onClick={() => void handleRegister()}>Register</Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Instance ID"><Input value={instId} onChange={(e) => setInstId(e.detail.value)} /></FormField>
          <FormField label="IPv4 address"><Input value={instIp} onChange={(e) => setInstIp(e.detail.value)} /></FormField>
          <FormField label="Port"><Input value={instPort} onChange={(e) => setInstPort(e.detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>

      <AwsConfirmDeleteModal
        visible={deleteTarget !== null}
        title={`Delete ${deleteTarget?.kind === "ns" ? "namespace" : "service"}`}
        resourceType={deleteTarget?.kind === "ns" ? "namespace" : "service"}
        resourceNames={deleteTarget ? [deleteTarget.name] : []}
        loading={busy}
        onDismiss={() => setDeleteTarget(null)}
        onConfirm={() => void handleDelete()}
      />
    </SpaceBetween>
  );
}
