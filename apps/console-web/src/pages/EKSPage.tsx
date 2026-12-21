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
import {
  colorBackgroundCellShaded,
  colorBorderDividerDefault,
  colorTextBodyDefault,
} from "@cloudscape-design/design-tokens";
import {
  fetchEKSKubeconfig,
  fetchEKSOverview,
  fetchEKSPodLogs,
  fetchEKSWorkloads,
  type EKSAddon,
  type EKSAccessEntry,
  type EKSCluster,
  type EKSNodegroup,
} from "../api";
import { awsRest } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { ResourceLabel } from "../components/ResourceTable";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";
import { EksCreateClusterWizard } from "./eks/EksCreateClusterWizard";

const EKS_POLICIES = [
  { label: "AmazonEKSClusterAdminPolicy", value: "arn:aws:eks::aws:cluster-access-policy/AmazonEKSClusterAdminPolicy" },
  { label: "AmazonEKSAdminPolicy", value: "arn:aws:eks::aws:cluster-access-policy/AmazonEKSAdminPolicy" },
  { label: "AmazonEKSEditPolicy", value: "arn:aws:eks::aws:cluster-access-policy/AmazonEKSEditPolicy" },
  { label: "AmazonEKSViewPolicy", value: "arn:aws:eks::aws:cluster-access-policy/AmazonEKSViewPolicy" },
];

const MANAGED_ADDONS = [
  { label: "vpc-cni", value: "vpc-cni" },
  { label: "coredns", value: "coredns" },
  { label: "kube-proxy", value: "kube-proxy" },
  { label: "aws-ebs-csi-driver", value: "aws-ebs-csi-driver" },
];

export function EKSPage() {
  const qc = useQueryClient();
  const { route, navigate, activeRegion, notifySuccess, notifyError } = useConsole();
  const view = route.view || "clusters";
  useLayoutContentType(view === "overview" ? "default" : "table");
  const { data, isLoading, error, refetch } = useQuery({
    queryKey: ["eks-overview", activeRegion],
    queryFn: () => fetchEKSOverview(activeRegion),
  });
  const [deleteTargets, setDeleteTargets] = useState<EKSCluster[] | null>(null);
  const clusterSelectRef = useRef<((items: readonly EKSCluster[]) => void) | null>(null);

  const clusterColumns = useMemo<AwsColumnDef<EKSCluster>[]>(
    () => [
      {
        id: "name",
        header: "Cluster name",
        alwaysVisible: true,
        sortValue: (c) => c.name,
        cell: (c) => (
          <ResourceLabel type="nodegroup">
            <Link onFollow={() => clusterSelectRef.current?.([c])}>{c.name}</Link>
          </ResourceLabel>
        ),
      },
      { id: "ver", header: "Kubernetes version", sortValue: (c) => c.version || "", cell: (c) => c.version },
      {
        id: "status",
        header: "Status",
        sortValue: (c) => c.status || "",
        cell: (c) => <StatusIndicator type={c.status === "ACTIVE" ? "success" : "pending"}>{c.status}</StatusIndicator>,
      },
      {
        id: "ep",
        header: "API server endpoint",
        sortValue: (c) => c.endpoint || "",
        cell: (c) => <AwsCopyableValue value={c.endpoint} copyLabel="API server endpoint" />,
      },
      {
        id: "mode",
        header: "Auth mode",
        sortValue: (c) => c.accessConfig?.authenticationMode || "API_AND_CONFIG_MAP",
        cell: (c) => c.accessConfig?.authenticationMode || "API_AND_CONFIG_MAP",
      },
    ],
    [],
  );

  const clusterCol = useAwsCollection<EKSCluster>({
    items: data?.clusters ?? [],
    columnDefinitions: clusterColumns,
    trackBy: (c) => c.name,
    storageKey: "eks.clusters",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter clusters",
    filteringProperties: [
      { key: "name", propertyLabel: "Cluster name", getValue: (c) => c.name },
      { key: "version", propertyLabel: "Kubernetes version", getValue: (c) => c.version },
      { key: "status", propertyLabel: "Status", getValue: (c) => c.status },
      { key: "authMode", propertyLabel: "Auth mode", getValue: (c) => c.accessConfig?.authenticationMode || "API_AND_CONFIG_MAP" },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: isLoading,
    emptyTitle: "No clusters",
    emptySubtitle: "No EKS clusters created yet.",
    emptyAction: <Button variant="primary" onClick={() => setCreateOpen(true)}>Create cluster</Button>,
    tableLabel: "EKS clusters",
  });
  clusterSelectRef.current = clusterCol.setSelectedItems;

  const lastDeepLinkRef = useRef<string | null>(null);
  const podLogsReqRef = useRef(0);
  useEffect(() => {
    clusterCol.setSelectedItems([]);
    setCreateOpen(false);
    setUpdClusterOpen(false);
    setNgOpen(false);
    setEditNg(null);
    setAddonOpen(false);
    setAeOpen(false);
    setPolOpen(false);
    setTagKey("");
    setTagVal("");
    podLogsReqRef.current += 1;
    setPodLogsModal({ open: false, ns: "", pod: "", tail: "200", logs: "", loading: false });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeRegion]);
  const clusters = data?.clusters ?? [];
  const activeCluster: EKSCluster | null = clusterCol.selectedItems.length === 1 ? clusterCol.selectedItems[0] : null;

  useEffect(() => {
    const rid = route.resourceId;
    if (!rid) {
      lastDeepLinkRef.current = null;
      return;
    }
    const key = `${activeRegion}:${rid}`;
    if (lastDeepLinkRef.current === key) return;
    const match = clusters.find((c) => c.name === rid || c.arn === rid);
    if (match) {
      lastDeepLinkRef.current = key;
      clusterCol.setSelectedItems([match]);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [route.resourceId, activeRegion, clusters]);

  const workloadsQ = useQuery({
    queryKey: ["eks-workloads", activeRegion, activeCluster?.name],
    queryFn: () => fetchEKSWorkloads(activeCluster!.name, activeRegion),
    enabled: Boolean(activeCluster),
  });

  const [createOpen, setCreateOpen] = useState(false);

  const [updClusterOpen, setUpdClusterOpen] = useState(false);
  const [updVersion, setUpdVersion] = useState("1.35");
  const [updPubAccess, setUpdPubAccess] = useState(true);
  const [updPrivAccess, setUpdPrivAccess] = useState(false);

  const [ngOpen, setNgOpen] = useState(false);
  const [ngName, setNgName] = useState("ng-1");
  const [ngRole, setNgRole] = useState("");

  const [editNg, setEditNg] = useState<EKSNodegroup | null>(null);
  const [ngMin, setNgMin] = useState("1");
  const [ngDes, setNgDes] = useState("1");
  const [ngMax, setNgMax] = useState("2");
  const [ngVer, setNgVer] = useState("1.35");

  const [addonOpen, setAddonOpen] = useState(false);
  const [addonName, setAddonName] = useState("coredns");
  const [addonVersion, setAddonVersion] = useState("");

  const [aeOpen, setAeOpen] = useState(false);
  const [aePrincipal, setAePrincipal] = useState("");
  const [aeGroups, setAeGroups] = useState("");

  const [polOpen, setPolOpen] = useState(false);
  const [polPrincipal, setPolPrincipal] = useState("");
  const [polArn, setPolArn] = useState(EKS_POLICIES[0].value);

  const [tagKey, setTagKey] = useState("");
  const [tagVal, setTagVal] = useState("");

  const [podLogsModal, setPodLogsModal] = useState<{ open: boolean; ns: string; pod: string; tail: string; logs: string; loading: boolean }>({
    open: false,
    ns: "",
    pod: "",
    tail: "200",
    logs: "",
    loading: false,
  });
  // Fargate profiles & Pod Identity state (T62)
  const [fpOpen, setFpOpen] = useState(false);
  const [fpName, setFpName] = useState("");
  const [fpRoleArn, setFpRoleArn] = useState("");
  const [fpNamespace, setFpNamespace] = useState("default");
  const [piNs, setPiNs] = useState("default");
  const [piSa, setPiSa] = useState("app-sa");
  const [piRoleArn, setPiRoleArn] = useState("");

  const activeClusterNameForExtras = clusters.find((c) => c.name === route.resourceId)?.name ?? (clusters.length > 0 ? clusters[0].name : "");
  const fargateQ = useQuery({
    queryKey: ["eks-fargate", activeRegion, activeClusterNameForExtras],
    queryFn: () =>
      awsRest<{ fargateProfileNames?: string[] }>(
        "eks",
        "ListFargateProfiles",
        "GET",
        `/clusters/${encodeURIComponent(activeClusterNameForExtras)}/fargate-profiles`,
        { region: activeRegion, parseJson: true },
      ),
    enabled: Boolean(activeClusterNameForExtras) && view === "clusters",
  });
  const podIdentityQ = useQuery({
    queryKey: ["eks-pod-identity", activeRegion, activeClusterNameForExtras],
    queryFn: () =>
      awsRest<{ associations?: Array<{ associationId: string; namespace: string; serviceAccount: string; roleArn: string }> }>(
        "eks",
        "ListPodIdentityAssociations",
        "GET",
        `/clusters/${encodeURIComponent(activeClusterNameForExtras)}/pod-identity-associations`,
        { region: activeRegion, parseJson: true },
      ),
    enabled: Boolean(activeClusterNameForExtras) && view === "clusters",
  });

  const [busy, setBusy] = useState(false);

  const nodegroups = (data?.nodegroups ?? []).filter((n) => !activeCluster || n.clusterName === activeCluster.name);
  const addons = (data?.addons ?? []).filter((a) => !activeCluster || a.clusterName === activeCluster.name);
  const entries = (data?.access_entries ?? []).filter((e) => !activeCluster || e.clusterName === activeCluster.name);
  const policies = (data?.policies ?? []).filter((p) => !activeCluster || p.clusterName === activeCluster.name);
  const clusterTags = Object.entries(activeCluster?.tags ?? {});

  const refresh = () => qc.invalidateQueries({ queryKey: ["eks-overview"] });

  const allNodegroups = data?.nodegroups ?? [];
  const allAddons = data?.addons ?? [];
  const allEntries = data?.access_entries ?? [];

  const ngCols = useMemo<AwsColumnDef<EKSNodegroup>[]>(
    () => [
      { id: "name", header: "Node group name", alwaysVisible: true, sortValue: (n) => n.nodegroupName, cell: (n) => n.nodegroupName },
      { id: "cluster", header: "Cluster", sortValue: (n) => n.clusterName, cell: (n) => <Link onFollow={() => { const match = clusters.find((c) => c.name === n.clusterName); if (match) clusterCol.setSelectedItems([match]); navigate("eks", "clusters", n.clusterName); }}>{n.clusterName}</Link> },
      { id: "ver", header: "Version", sortValue: (n) => n.version || "", cell: (n) => n.version || "—" },
      { id: "status", header: "Status", sortValue: (n) => n.status || "", cell: (n) => <StatusIndicator type="success">{n.status}</StatusIndicator> },
      { id: "scale", header: "Desired / Min / Max", cell: (n) => `${n.scalingConfig?.desiredSize ?? 1} / ${n.scalingConfig?.minSize ?? 1} / ${n.scalingConfig?.maxSize ?? 2}` },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [clusters, navigate],
  );
  const globalNgCol = useAwsCollection<EKSNodegroup>({
    items: allNodegroups,
    columnDefinitions: ngCols,
    trackBy: (n) => `${n.clusterName}:${n.nodegroupName}`,
    storageKey: "eks.all-nodegroups",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter node groups",
    filteringProperties: [
      { key: "name", propertyLabel: "Node group name", getValue: (n) => n.nodegroupName },
      { key: "cluster", propertyLabel: "Cluster", getValue: (n) => n.clusterName },
      { key: "status", propertyLabel: "Status", getValue: (n) => n.status },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: isLoading,
    emptyTitle: "No node groups",
    emptySubtitle: "No managed node groups created yet.",
    tableLabel: "All EKS node groups",
  });

  const addonCols = useMemo<AwsColumnDef<EKSAddon>[]>(
    () => [
      { id: "name", header: "Add-on", alwaysVisible: true, sortValue: (a) => a.addonName, cell: (a) => a.addonName },
      { id: "cluster", header: "Cluster", sortValue: (a) => a.clusterName, cell: (a) => <Link onFollow={() => { const match = clusters.find((c) => c.name === a.clusterName); if (match) clusterCol.setSelectedItems([match]); navigate("eks", "clusters", a.clusterName); }}>{a.clusterName}</Link> },
      { id: "ver", header: "Version", sortValue: (a) => a.addonVersion || "", cell: (a) => a.addonVersion || "—" },
      { id: "status", header: "Status", sortValue: (a) => a.status || "", cell: (a) => <StatusIndicator type="success">{a.status}</StatusIndicator> },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [clusters, navigate],
  );
  const globalAddonCol = useAwsCollection<EKSAddon>({
    items: allAddons,
    columnDefinitions: addonCols,
    trackBy: (a) => `${a.clusterName}:${a.addonName}`,
    storageKey: "eks.all-addons",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter add-ons",
    filteringProperties: [
      { key: "name", propertyLabel: "Add-on", getValue: (a) => a.addonName },
      { key: "cluster", propertyLabel: "Cluster", getValue: (a) => a.clusterName },
      { key: "status", propertyLabel: "Status", getValue: (a) => a.status },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: isLoading,
    emptyTitle: "No add-ons",
    emptySubtitle: "No managed add-ons installed yet.",
    tableLabel: "All EKS add-ons",
  });

  const accessCols = useMemo<AwsColumnDef<EKSAccessEntry>[]>(
    () => [
      { id: "principal", header: "Principal ARN", alwaysVisible: true, sortValue: (e) => e.principalArn, cell: (e) => <AwsCopyableValue value={e.principalArn} copyLabel="Principal ARN" /> },
      { id: "cluster", header: "Cluster", sortValue: (e) => e.clusterName, cell: (e) => <Link onFollow={() => { const match = clusters.find((c) => c.name === e.clusterName); if (match) clusterCol.setSelectedItems([match]); navigate("eks", "clusters", e.clusterName); }}>{e.clusterName}</Link> },
      { id: "user", header: "Username", sortValue: (e) => e.username || "", cell: (e) => e.username || "—" },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [clusters, navigate],
  );
  const globalAccessCol = useAwsCollection<EKSAccessEntry>({
    items: allEntries,
    columnDefinitions: accessCols,
    trackBy: (e) => `${e.clusterName}:${e.principalArn}`,
    storageKey: "eks.all-access",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter access entries",
    filteringProperties: [
      { key: "principal", propertyLabel: "Principal ARN", getValue: (e) => e.principalArn },
      { key: "cluster", propertyLabel: "Cluster", getValue: (e) => e.clusterName },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: isLoading,
    emptyTitle: "No access entries",
    emptySubtitle: "No IAM access entries configured yet.",
    tableLabel: "All EKS access entries",
  });

  const loadPodLogs = async (ns: string, pod: string, tailStr: string) => {
    if (!activeCluster) return;
    const reqId = ++podLogsReqRef.current;
    const clusterName = activeCluster.name;
    const region = activeRegion;
    setPodLogsModal({ open: true, ns, pod, tail: tailStr, logs: "", loading: true });
    try {
      const res = await fetchEKSPodLogs(clusterName, ns, pod, Number(tailStr) || 200, region);
      if (podLogsReqRef.current !== reqId) return;
      setPodLogsModal({ open: true, ns, pod, tail: tailStr, logs: res.logs || "(no logs yet)", loading: false });
    } catch (e) {
      if (podLogsReqRef.current !== reqId) return;
      setPodLogsModal({ open: true, ns, pod, tail: tailStr, logs: String(e), loading: false });
    }
  };

  const handleAddNodegroup = async () => {
    if (!activeCluster) return;
    setBusy(true);
    try {
      await awsRest("eks", "CreateNodegroup", "POST", `/clusters/${encodeURIComponent(activeCluster.name)}/node-groups`, {
        body: {
          nodegroupName: ngName.trim(),
          nodeRole: ngRole.trim() || activeCluster.roleArn,
          subnets: activeCluster.resourcesVpcConfig?.subnetIds ?? [],
          scalingConfig: { minSize: 1, maxSize: 2, desiredSize: 1 },
        },
        region: activeRegion,
      });
      notifySuccess(`Added node group ${ngName.trim()}`);
      setNgOpen(false);
      await refresh();
    } catch (e) {
      notifyError("CreateNodegroup failed", String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleCreateAccessEntry = async () => {
    if (!activeCluster) return;
    setBusy(true);
    try {
      await awsRest("eks", "CreateAccessEntry", "POST", `/clusters/${encodeURIComponent(activeCluster.name)}/access-entries`, {
        body: {
          principalArn: aePrincipal.trim(),
          kubernetesGroups: aeGroups.split(",").map((s) => s.trim()).filter(Boolean),
        },
        region: activeRegion,
      });
      notifySuccess("Created access entry");
      setAePrincipal("");
      setAeOpen(false);
      await refresh();
    } catch (e) {
      notifyError("CreateAccessEntry failed", String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleAssociatePolicy = async () => {
    if (!activeCluster) return;
    setBusy(true);
    try {
      await awsRest(
        "eks",
        "AssociateAccessPolicy",
        "POST",
        `/clusters/${encodeURIComponent(activeCluster.name)}/access-entries/${encodeURIComponent(polPrincipal)}/access-policies`,
        { body: { policyArn: polArn, accessScope: { type: "cluster" } }, region: activeRegion },
      );
      notifySuccess("Associated access policy");
      setPolOpen(false);
      await refresh();
    } catch (e) {
      notifyError("AssociateAccessPolicy failed", String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDownloadKubeconfig = async () => {
    if (!activeCluster) return;
    try {
      const res = await fetchEKSKubeconfig(activeCluster.name, activeRegion);
      const blob = new Blob([res.kubeconfig_yaml], { type: "text/yaml" });
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = `${activeCluster.name}-kubeconfig.yaml`;
      a.click();
      URL.revokeObjectURL(url);
    } catch (e) {
      notifyError("Download kubeconfig failed", String(e));
    }
  };

  const updateCmd = activeCluster
    ? `aws --endpoint-url http://127.0.0.1:4566 eks update-kubeconfig --name ${activeCluster.name} --region ${activeRegion}`
    : "";

  if (createOpen || view === "create") {
    return (
      <EksCreateClusterWizard
        onCancel={() => {
          setCreateOpen(false);
          if (view === "create") navigate("eks", "clusters");
        }}
        onCreated={async () => {
          setCreateOpen(false);
          await refresh();
          navigate("eks", "clusters");
        }}
      />
    );
  }

  if (view === "overview") {
    return (
      <SpaceBetween size="l">
        <AccessDeniedAlert error={error} errors={data?.errors} />
        <Header
          variant="h1"
          info={<AwsInfoLink service="eks" view="overview" />}
          description="Monitor Kubernetes clusters, managed node groups, add-ons, and IAM access entries."
          actions={
            <SpaceBetween direction="horizontal" size="xs">
              <Button iconName="refresh" ariaLabel="Refresh overview" onClick={() => refetch()} />
              <Button variant="primary" onClick={() => setCreateOpen(true)}>
                Create cluster
              </Button>
            </SpaceBetween>
          }
        >
          <span className="aws-page-title-wrap"><ServiceIcon id="eks" size="md" /><span>Amazon EKS Overview</span></span>
        </Header>

        <Container header={<Header variant="h2">Resource summary</Header>}>
          <ColumnLayout columns={4} variant="text-grid">
            <div><Box variant="awsui-key-label">Clusters</Box><Link fontSize="heading-xl" onFollow={() => navigate("eks", "clusters")}>{clusters.length}</Link></div>
            <div><Box variant="awsui-key-label">Node groups</Box><Link fontSize="heading-xl" onFollow={() => navigate("eks", "nodegroups")}>{allNodegroups.length}</Link></div>
            <div><Box variant="awsui-key-label">Managed add-ons</Box><Link fontSize="heading-xl" onFollow={() => navigate("eks", "addons")}>{allAddons.length}</Link></div>
            <div><Box variant="awsui-key-label">Access entries</Box><Link fontSize="heading-xl" onFollow={() => navigate("eks", "access")}>{allEntries.length}</Link></div>
          </ColumnLayout>
        </Container>

        <Table<EKSCluster>
          {...clusterCol.tableProps}
          stickyHeader={false}
          header={<Header variant="h2" counter={`(${clusters.length})`}>Clusters</Header>}
        />
      </SpaceBetween>
    );
  }

  if (view === "nodegroups") {
    return (
      <SpaceBetween size="l">
        <AccessDeniedAlert error={error} errors={data?.errors} />
        <Table<EKSNodegroup>
          {...globalNgCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={globalNgCol.headerCounter}
              info={<AwsInfoLink service="eks" view="nodegroups" />}
              actions={<Button iconName="refresh" ariaLabel="Refresh node groups" onClick={() => refetch()} />}
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="eks" size="md" /><span>Node groups</span></span>
            </Header>
          }
        />
      </SpaceBetween>
    );
  }

  if (view === "addons") {
    return (
      <SpaceBetween size="l">
        <AccessDeniedAlert error={error} errors={data?.errors} />
        <Table<EKSAddon>
          {...globalAddonCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={globalAddonCol.headerCounter}
              info={<AwsInfoLink service="eks" view="addons" />}
              actions={<Button iconName="refresh" ariaLabel="Refresh add-ons" onClick={() => refetch()} />}
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="eks" size="md" /><span>Add-ons</span></span>
            </Header>
          }
        />
      </SpaceBetween>
    );
  }

  if (view === "access") {
    return (
      <SpaceBetween size="l">
        <AccessDeniedAlert error={error} errors={data?.errors} />
        <Table<EKSAccessEntry>
          {...globalAccessCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={globalAccessCol.headerCounter}
              info={<AwsInfoLink service="eks" view="access" />}
              actions={<Button iconName="refresh" ariaLabel="Refresh access entries" onClick={() => refetch()} />}
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="eks" size="md" /><span>Access entries</span></span>
            </Header>
          }
        />
      </SpaceBetween>
    );
  }

  return (
    <SpaceBetween size="l">
      <AccessDeniedAlert error={error} errors={data?.errors} />
      <Table<EKSCluster>
        {...clusterCol.tableProps}
        stickyHeader={false}
        header={
          <Header
            variant="h1"
            counter={clusterCol.headerCounter}
            info={<AwsInfoLink service="eks" view="clusters" />}
            description="Kubernetes clusters powered by real kind nodes with IAM TokenReview authentication"
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" ariaLabel="Refresh clusters" onClick={() => refetch()} />
                <ButtonDropdown
                  disabled={clusterCol.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "update" && activeCluster) {
                      setUpdVersion(activeCluster.version || "1.35");
                      setUpdPubAccess(activeCluster.resourcesVpcConfig?.endpointPublicAccess !== false);
                      setUpdPrivAccess(Boolean(activeCluster.resourcesVpcConfig?.endpointPrivateAccess));
                      setUpdClusterOpen(true);
                    } else if (detail.id === "kubeconfig" && activeCluster) {
                      void handleDownloadKubeconfig();
                    } else if (detail.id === "delete") {
                      setDeleteTargets([...clusterCol.selectedItems]);
                    }
                  }}
                  items={[
                    { id: "update", text: "Update cluster", disabled: !activeCluster },
                    { id: "kubeconfig", text: "Download kubeconfig", disabled: !activeCluster },
                    { id: "delete", text: clusterCol.selectedItems.length > 1 ? `Delete clusters (${clusterCol.selectedItems.length})` : "Delete" },
                  ]}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => setCreateOpen(true)}>
                  Create cluster
                </Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="eks" size="md" /><span>Clusters</span></span>
          </Header>
        }
      />

      {activeCluster && (
        <Container header={<Header variant="h2">{activeCluster.name}</Header>}>
          <Tabs
            tabs={[
              {
                id: "overview",
                label: "Overview",
                content: (
                  <SpaceBetween size="m">
                    <KeyValuePairs
                      columns={2}
                      items={[
                        { label: "ARN", value: <AwsCopyableValue value={activeCluster.arn} copyLabel="Cluster ARN" /> },
                        { label: "Endpoint", value: <AwsCopyableValue value={activeCluster.endpoint} copyLabel="Endpoint" /> },
                        { label: "IAM Role", value: <AwsCopyableValue value={activeCluster.roleArn} copyLabel="IAM Role ARN" /> },
                        { label: "Subnets", value: activeCluster.resourcesVpcConfig?.subnetIds?.join(", ") || "-" },
                        {
                          label: "OIDC provider URL",
                          value: activeCluster.identity?.oidc?.issuer ? (
                            <span style={{ overflowWrap: "anywhere" }}>
                              <CopyToClipboard textToCopy={activeCluster.identity.oidc.issuer} copyButtonText={activeCluster.identity.oidc.issuer} copySuccessText="Copied OIDC URL" copyErrorText="Failed" variant="inline" />
                            </span>
                          ) : "—",
                        },
                        {
                          label: "Endpoint access",
                          value: `Public: ${activeCluster.resourcesVpcConfig?.endpointPublicAccess !== false ? "Yes" : "No"} / Private: ${activeCluster.resourcesVpcConfig?.endpointPrivateAccess ? "Yes" : "No"}`,
                        },
                      ]}
                    />
                    <SpaceBetween direction="horizontal" size="xs">
                      <CopyToClipboard textToCopy={updateCmd} copyButtonText="Copy update-kubeconfig" copySuccessText="Copied" copyErrorText="Failed" />
                      <Button onClick={handleDownloadKubeconfig}>Download kubeconfig</Button>
                      <Button
                        onClick={() => {
                          setUpdVersion(activeCluster.version || "1.35");
                          setUpdPubAccess(activeCluster.resourcesVpcConfig?.endpointPublicAccess !== false);
                          setUpdPrivAccess(Boolean(activeCluster.resourcesVpcConfig?.endpointPrivateAccess));
                          setUpdClusterOpen(true);
                        }}
                      >
                        Update cluster
                      </Button>
                    </SpaceBetween>
                  </SpaceBetween>
                ),
              },
              {
                id: "compute",
                label: `Compute (${nodegroups.length})`,
                content: (
                  <Table<EKSNodegroup>
                    header={<Header actions={<Button onClick={() => setNgOpen(true)}>Add node group</Button>}>Node groups</Header>}
                    items={nodegroups}
                    columnDefinitions={[
                      { id: "name", header: "Name", cell: (n) => n.nodegroupName },
                      { id: "ver", header: "Version", cell: (n) => n.version || activeCluster.version },
                      { id: "status", header: "Status", cell: (n) => <StatusIndicator type="success">{n.status}</StatusIndicator> },
                      { id: "scale", header: "Desired / Min / Max", cell: (n) => `${n.scalingConfig?.desiredSize ?? 1} / ${n.scalingConfig?.minSize ?? 1} / ${n.scalingConfig?.maxSize ?? 2}` },
                      {
                        id: "act",
                        header: "Actions",
                        cell: (n) => (
                          <SpaceBetween direction="horizontal" size="xs">
                            <Button
                              onClick={() => {
                                setEditNg(n);
                                setNgMin(String(n.scalingConfig?.minSize ?? 1));
                                setNgDes(String(n.scalingConfig?.desiredSize ?? 1));
                                setNgMax(String(n.scalingConfig?.maxSize ?? 2));
                                setNgVer(n.version || activeCluster.version || "1.35");
                              }}
                            >
                              Edit
                            </Button>
                            <Button
                              disabled={busy}
                              onClick={async () => {
                                setBusy(true);
                                try {
                                  await awsRest("eks", "DeleteNodegroup", "DELETE", `/clusters/${encodeURIComponent(activeCluster.name)}/node-groups/${encodeURIComponent(n.nodegroupName)}`, { region: activeRegion });
                                  notifySuccess(`Deleted node group ${n.nodegroupName}`);
                                  await refresh();
                                } catch (err) {
                                  notifyError("DeleteNodegroup failed", String(err));
                                } finally {
                                  setBusy(false);
                                }
                              }}
                            >
                              Delete
                            </Button>
                          </SpaceBetween>
                        ),
                      },
                    ]}
                    empty={<Box color="text-body-secondary">No node groups attached.</Box>}
                  />
                ),
              },
              {
                id: "networking",
                label: "Networking",
                content: (
                  <KeyValuePairs
                    columns={2}
                    items={[
                      { label: "API server endpoint", value: <AwsCopyableValue value={activeCluster.endpoint} copyLabel="Endpoint" /> },
                      { label: "Public access", value: activeCluster.resourcesVpcConfig?.endpointPublicAccess !== false ? "Enabled" : "Disabled" },
                      { label: "Private access", value: activeCluster.resourcesVpcConfig?.endpointPrivateAccess ? "Enabled" : "Disabled" },
                      { label: "Subnets", value: activeCluster.resourcesVpcConfig?.subnetIds?.join(", ") || "—" },
                      { label: "Security groups", value: activeCluster.resourcesVpcConfig?.securityGroupIds?.join(", ") || "—" },
                    ]}
                  />
                ),
              },
              {
                id: "addons",
                label: `Add-ons (${addons.length})`,
                content: (
                  <Table<EKSAddon>
                    header={<Header actions={<Button variant="primary" onClick={() => { setAddonName("coredns"); setAddonVersion(""); setAddonOpen(true); }}>Install add-on</Button>}>Managed add-ons</Header>}
                    items={addons}
                    columnDefinitions={[
                      { id: "name", header: "Add-on", cell: (a) => a.addonName },
                      { id: "ver", header: "Version", cell: (a) => a.addonVersion },
                      { id: "st", header: "Status", cell: (a) => <StatusIndicator type="success">{a.status}</StatusIndicator> },
                      {
                        id: "act",
                        header: "Actions",
                        cell: (a) => (
                          <Button
                            disabled={busy}
                            onClick={async () => {
                              setBusy(true);
                              try {
                                await awsRest("eks", "DeleteAddon", "DELETE", `/clusters/${encodeURIComponent(activeCluster.name)}/addons/${encodeURIComponent(a.addonName)}`, { region: activeRegion });
                                notifySuccess(`Removed add-on ${a.addonName}`);
                                await refresh();
                              } catch (err) {
                                notifyError("DeleteAddon failed", String(err));
                              } finally {
                                setBusy(false);
                              }
                            }}
                          >
                            Remove
                          </Button>
                        ),
                      },
                    ]}
                    empty={<Box color="text-body-secondary">No managed add-ons installed.</Box>}
                  />
                ),
              },
              {
                id: "access",
                label: `Access (${entries.length})`,
                content: (
                  <Table<EKSAccessEntry>
                    header={<Header actions={<Button onClick={() => setAeOpen(true)}>Create access entry</Button>}>IAM Access Entries</Header>}
                    items={entries}
                    columnDefinitions={[
                      { id: "prin", header: "Principal ARN", cell: (e) => <span className="aws-mono">{e.principalArn}</span> },
                      {
                        id: "pols",
                        header: "Policies",
                        cell: (e) => {
                          const assigned = policies.filter((p) => p.principalArn === e.principalArn);
                          if (assigned.length === 0) return "-";
                          return (
                            <SpaceBetween direction="horizontal" size="xs">
                              {assigned.map((p) => (
                                <Button
                                  key={p.policyArn}
                                  variant="inline-link"
                                  disabled={busy}
                                  onClick={async () => {
                                    setBusy(true);
                                    try {
                                      await awsRest(
                                        "eks",
                                        "DisassociateAccessPolicy",
                                        "DELETE",
                                        `/clusters/${encodeURIComponent(activeCluster.name)}/access-entries/${encodeURIComponent(e.principalArn)}/access-policies/${encodeURIComponent(p.policyArn)}`,
                                        { region: activeRegion },
                                      );
                                      notifySuccess(`Disassociated ${p.policyArn.split("/").pop()}`);
                                      await refresh();
                                    } catch (err) {
                                      notifyError("DisassociateAccessPolicy failed", String(err));
                                    } finally {
                                      setBusy(false);
                                    }
                                  }}
                                >
                                  Disassociate {p.policyArn.split("/").pop()}
                                </Button>
                              ))}
                            </SpaceBetween>
                          );
                        },
                      },
                      {
                        id: "act",
                        header: "Actions",
                        cell: (e) => (
                          <SpaceBetween direction="horizontal" size="xs">
                            <Button
                              onClick={() => {
                                setPolPrincipal(e.principalArn);
                                setPolOpen(true);
                              }}
                            >
                              Associate policy
                            </Button>
                            <Button
                              disabled={busy}
                              onClick={async () => {
                                setBusy(true);
                                try {
                                  await awsRest("eks", "DeleteAccessEntry", "DELETE", `/clusters/${encodeURIComponent(activeCluster.name)}/access-entries/${encodeURIComponent(e.principalArn)}`, { region: activeRegion });
                                  notifySuccess(`Deleted access entry ${e.principalArn.split("/").pop() || e.principalArn}`);
                                  await refresh();
                                } catch (err) {
                                  notifyError("DeleteAccessEntry failed", String(err));
                                } finally {
                                  setBusy(false);
                                }
                              }}
                            >
                              Delete
                            </Button>
                          </SpaceBetween>
                        ),
                      },
                    ]}
                    empty={<Box color="text-body-secondary">No access entries configured.</Box>}
                  />
                ),
              },
              {
                id: "fargate",
                label: `Fargate profiles (${fargateQ.data?.fargateProfileNames?.length ?? 0})`,
                content: (
                  <SpaceBetween size="m">
                    <Box>
                      <Button
                        variant="primary"
                        onClick={() => {
                          setFpName("");
                          setFpRoleArn(activeCluster.roleArn || "");
                          setFpNamespace("default");
                          setFpOpen(true);
                        }}
                      >
                        Add Fargate profile
                      </Button>
                    </Box>
                    <Table
                      variant="embedded"
                      items={(fargateQ.data?.fargateProfileNames ?? []).map((name) => ({ name }))}
                      trackBy="name"
                      columnDefinitions={[
                        { id: "name", header: "Profile name", cell: (fp) => fp.name },
                        {
                          id: "act",
                          header: "Action",
                          cell: (fp) => (
                            <Button
                              variant="inline-link"
                              disabled={busy}
                              onClick={async () => {
                                setBusy(true);
                                try {
                                  await awsRest(
                                    "eks",
                                    "DeleteFargateProfile",
                                    "DELETE",
                                    `/clusters/${encodeURIComponent(activeCluster.name)}/fargate-profiles/${encodeURIComponent(fp.name)}`,
                                    { region: activeRegion },
                                  );
                                  notifySuccess(`Deleted Fargate profile ${fp.name}`);
                                  await fargateQ.refetch();
                                } catch (err) {
                                  notifyError("DeleteFargateProfile failed", String(err));
                                } finally {
                                  setBusy(false);
                                }
                              }}
                            >
                              Delete
                            </Button>
                          ),
                        },
                      ]}
                      empty={<Box color="text-body-secondary">No Fargate profiles configured.</Box>}
                    />
                    <Header variant="h3">Pod Identity associations ({podIdentityQ.data?.associations?.length ?? 0})</Header>
                    <ColumnLayout columns={4}>
                      <Input ariaLabel="Pod identity namespace" value={piNs} onChange={({ detail }) => setPiNs(detail.value)} placeholder="namespace" />
                      <Input ariaLabel="Pod identity service account" value={piSa} onChange={({ detail }) => setPiSa(detail.value)} placeholder="service-account" />
                      <Input ariaLabel="Pod identity role ARN" value={piRoleArn} onChange={({ detail }) => setPiRoleArn(detail.value)} placeholder={activeCluster.roleArn || "arn:aws:iam::..."} />
                      <Button
                        disabled={busy || !piNs.trim() || !piSa.trim() || !(piRoleArn.trim() || activeCluster.roleArn)}
                        onClick={async () => {
                          setBusy(true);
                          try {
                            await awsRest(
                              "eks",
                              "CreatePodIdentityAssociation",
                              "POST",
                              `/clusters/${encodeURIComponent(activeCluster.name)}/pod-identity-associations`,
                              {
                                body: {
                                  namespace: piNs.trim(),
                                  serviceAccount: piSa.trim(),
                                  roleArn: piRoleArn.trim() || activeCluster.roleArn,
                                },
                                region: activeRegion,
                                parseJson: true,
                              },
                            );
                            notifySuccess("Created Pod Identity association");
                            await podIdentityQ.refetch();
                          } catch (err) {
                            notifyError("CreatePodIdentityAssociation failed", String(err));
                          } finally {
                            setBusy(false);
                          }
                        }}
                      >
                        Create association
                      </Button>
                    </ColumnLayout>
                    <Table
                      variant="embedded"
                      items={podIdentityQ.data?.associations ?? []}
                      trackBy="associationId"
                      columnDefinitions={[
                        { id: "ns", header: "Namespace", cell: (a) => a.namespace },
                        { id: "sa", header: "Service account", cell: (a) => a.serviceAccount },
                        { id: "role", header: "IAM role ARN", cell: (a) => <AwsCopyableValue value={a.roleArn} copyLabel="Role ARN" /> },
                        {
                          id: "rm",
                          header: "Action",
                          cell: (a) => (
                            <Button
                              variant="inline-link"
                              disabled={busy}
                              onClick={async () => {
                                setBusy(true);
                                try {
                                  await awsRest(
                                    "eks",
                                    "DeletePodIdentityAssociation",
                                    "DELETE",
                                    `/clusters/${encodeURIComponent(activeCluster.name)}/pod-identity-associations/${encodeURIComponent(a.associationId)}`,
                                    { region: activeRegion },
                                  );
                                  notifySuccess("Deleted Pod Identity association");
                                  await podIdentityQ.refetch();
                                } catch (err) {
                                  notifyError("DeletePodIdentityAssociation failed", String(err));
                                } finally {
                                  setBusy(false);
                                }
                              }}
                            >
                              Delete
                            </Button>
                          ),
                        },
                      ]}
                      empty={<Box color="text-body-secondary">No Pod Identity associations configured.</Box>}
                    />
                    <Modal
                      visible={fpOpen}
                      onDismiss={() => setFpOpen(false)}
                      header="Add Fargate profile"
                      footer={
                        <Box float="right">
                          <SpaceBetween direction="horizontal" size="xs">
                            <Button onClick={() => setFpOpen(false)}>Cancel</Button>
                            <Button
                              variant="primary"
                              loading={busy}
                              disabled={!fpName.trim() || !fpRoleArn.trim() || !fpNamespace.trim()}
                              onClick={async () => {
                                setBusy(true);
                                try {
                                  await awsRest(
                                    "eks",
                                    "CreateFargateProfile",
                                    "POST",
                                    `/clusters/${encodeURIComponent(activeCluster.name)}/fargate-profiles`,
                                    {
                                      body: {
                                        fargateProfileName: fpName.trim(),
                                        podExecutionRoleArn: fpRoleArn.trim(),
                                        selectors: [{ namespace: fpNamespace.trim() }],
                                      },
                                      region: activeRegion,
                                      parseJson: true,
                                    },
                                  );
                                  setFpOpen(false);
                                  notifySuccess(`Created Fargate profile ${fpName.trim()}`);
                                  await fargateQ.refetch();
                                } catch (err) {
                                  notifyError("CreateFargateProfile failed", String(err));
                                } finally {
                                  setBusy(false);
                                }
                              }}
                            >
                              Create profile
                            </Button>
                          </SpaceBetween>
                        </Box>
                      }
                    >
                      <SpaceBetween size="m">
                        <FormField label="Fargate profile name">
                          <Input value={fpName} onChange={({ detail }) => setFpName(detail.value)} placeholder="fp-workloads" />
                        </FormField>
                        <FormField label="Pod execution role ARN">
                          <Input value={fpRoleArn} onChange={({ detail }) => setFpRoleArn(detail.value)} />
                        </FormField>
                        <FormField label="Selector namespace">
                          <Input value={fpNamespace} onChange={({ detail }) => setFpNamespace(detail.value)} placeholder="default" />
                        </FormField>
                      </SpaceBetween>
                    </Modal>
                  </SpaceBetween>
                ),
              },
              {
                id: "resources",
                label: "Resources",
                content: (
                  <SpaceBetween size="m">
                    <Button iconName="refresh" loading={workloadsQ.isFetching} onClick={() => workloadsQ.refetch()}>
                      Refresh workloads
                    </Button>
                    {workloadsQ.isError && (
                      <Alert type="error" header="Failed to load Kubernetes workloads">
                        {String(workloadsQ.error)}
                      </Alert>
                    )}
                    <Table
                      header={<Header variant="h3">Nodes</Header>}
                      items={workloadsQ.data?.nodes ?? []}
                      columnDefinitions={[
                        { id: "n", header: "Name", cell: (x) => x.name },
                        { id: "s", header: "Status", cell: (x) => <StatusIndicator type={x.status === "Ready" ? "success" : "warning"}>{x.status}</StatusIndicator> },
                        { id: "r", header: "Roles", cell: (x) => x.roles },
                        { id: "v", header: "Version", cell: (x) => x.version },
                      ]}
                      empty={<Box color="text-body-secondary">No nodes reported.</Box>}
                    />
                    <Table
                      header={<Header variant="h3">Pods</Header>}
                      items={workloadsQ.data?.pods ?? []}
                      columnDefinitions={[
                        { id: "ns", header: "Namespace", cell: (x) => x.namespace },
                        { id: "n", header: "Name", cell: (x) => x.name },
                        { id: "s", header: "Status", cell: (x) => x.status },
                        { id: "r", header: "Ready", cell: (x) => x.ready },
                        {
                          id: "logs",
                          header: "Logs",
                          cell: (x) => (
                            <Button variant="inline-link" onClick={() => loadPodLogs(x.namespace, x.name, "200")}>
                              View logs
                            </Button>
                          ),
                        },
                      ]}
                      empty={<Box color="text-body-secondary">No pods reported.</Box>}
                    />
                    <Table
                      header={<Header variant="h3">Services</Header>}
                      items={workloadsQ.data?.services ?? []}
                      columnDefinitions={[
                        { id: "ns", header: "Namespace", cell: (x) => x.namespace },
                        { id: "n", header: "Name", cell: (x) => x.name },
                        { id: "t", header: "Type", cell: (x) => x.type },
                        { id: "ip", header: "Cluster IP", cell: (x) => x.cluster_ip },
                        { id: "p", header: "Ports", cell: (x) => x.ports },
                      ]}
                      empty={<Box color="text-body-secondary">No services reported.</Box>}
                    />
                  </SpaceBetween>
                ),
              },
              {
                id: "tags",
                label: `Tags (${clusterTags.length})`,
                content: (
                  <SpaceBetween size="m">
                    <ColumnLayout columns={3}>
                      <Input ariaLabel="Tag key" value={tagKey} onChange={({ detail }) => setTagKey(detail.value)} placeholder="Key" />
                      <Input ariaLabel="Tag value" value={tagVal} onChange={({ detail }) => setTagVal(detail.value)} placeholder="Value" />
                      <Button
                        disabled={!tagKey.trim() || busy}
                        loading={busy}
                        onClick={async () => {
                          setBusy(true);
                          try {
                            await awsRest("eks", "TagResource", "POST", `/tags/${encodeURIComponent(activeCluster.arn)}`, {
                              body: { tags: { [tagKey.trim()]: tagVal } },
                              region: activeRegion,
                            });
                            setTagKey("");
                            setTagVal("");
                            notifySuccess("Added cluster tag");
                            await refresh();
                          } catch (err) {
                            notifyError("TagResource failed", String(err));
                          } finally {
                            setBusy(false);
                          }
                        }}
                      >
                        Add tag
                      </Button>
                    </ColumnLayout>
                    <Table
                      variant="embedded"
                      items={clusterTags.map(([k, v]) => ({ key: k, value: v }))}
                      columnDefinitions={[
                        { id: "k", header: "Key", cell: (t) => t.key },
                        { id: "v", header: "Value", cell: (t) => t.value },
                        {
                          id: "rm",
                          header: "Action",
                          cell: (t) => (
                            <Button
                              variant="inline-link"
                              disabled={busy}
                              onClick={async () => {
                                setBusy(true);
                                try {
                                  await awsRest("eks", "UntagResource", "DELETE", `/tags/${encodeURIComponent(activeCluster.arn)}?tagKeys=${encodeURIComponent(t.key)}`, { region: activeRegion });
                                  notifySuccess("Removed tag");
                                  await refresh();
                                } catch (err) {
                                  notifyError("UntagResource failed", String(err));
                                } finally {
                                  setBusy(false);
                                }
                              }}
                            >
                              Remove
                            </Button>
                          ),
                        },
                      ]}
                      empty={<Box color="text-body-secondary">No tags.</Box>}
                    />
                  </SpaceBetween>
                ),
              },
            ]}
          />
        </Container>
      )}

      <Modal
        visible={updClusterOpen}
        onDismiss={() => setUpdClusterOpen(false)}
        header="Update cluster"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setUpdClusterOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={async () => {
                  if (!activeCluster) return;
                  setBusy(true);
                  try {
                    if (updVersion.trim() && updVersion.trim() !== activeCluster.version) {
                      await awsRest("eks", "UpdateClusterVersion", "POST", `/clusters/${encodeURIComponent(activeCluster.name)}/updates`, {
                        body: { version: updVersion.trim() },
                        region: activeRegion,
                      });
                    }
                    await awsRest("eks", "UpdateClusterConfig", "POST", `/clusters/${encodeURIComponent(activeCluster.name)}/update-config`, {
                      body: { resourcesVpcConfig: { endpointPublicAccess: updPubAccess, endpointPrivateAccess: updPrivAccess } },
                      region: activeRegion,
                    });
                    notifySuccess("Updated cluster configuration");
                    setUpdClusterOpen(false);
                  } catch (err) {
                    notifyError("Update cluster failed", String(err));
                  } finally {
                    await refresh();
                    setBusy(false);
                  }
                }}
              >
                Save changes
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Kubernetes version"><Input value={updVersion} onChange={({ detail }) => setUpdVersion(detail.value)} /></FormField>
          <Checkbox checked={updPubAccess} onChange={({ detail }) => setUpdPubAccess(detail.checked)}>Endpoint public access</Checkbox>
          <Checkbox checked={updPrivAccess} onChange={({ detail }) => setUpdPrivAccess(detail.checked)}>Endpoint private access</Checkbox>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={ngOpen}
        onDismiss={() => setNgOpen(false)}
        header="Add node group"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setNgOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} onClick={handleAddNodegroup}>Add</Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Node group name"><Input value={ngName} onChange={({ detail }) => setNgName(detail.value)} /></FormField>
          <FormField label="Node IAM Role ARN (defaults to cluster role)"><Input value={ngRole} onChange={({ detail }) => setNgRole(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={Boolean(editNg)}
        onDismiss={() => setEditNg(null)}
        header={`Edit node group: ${editNg?.nodegroupName ?? ""}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setEditNg(null)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={async () => {
                  if (!activeCluster || !editNg) return;
                  const minN = Number(ngMin.trim());
                  const desN = Number(ngDes.trim());
                  const maxN = Number(ngMax.trim());
                  if (
                    ngMin.trim() === "" || ngDes.trim() === "" || ngMax.trim() === "" ||
                    !Number.isInteger(minN) || !Number.isInteger(desN) || !Number.isInteger(maxN) ||
                    minN < 0 || maxN < minN || desN < minN || desN > maxN
                  ) {
                    notifyError("Invalid scaling config", "Require integers with 0 <= minSize <= desiredSize <= maxSize.");
                    return;
                  }
                  setBusy(true);
                  try {
                    await awsRest("eks", "UpdateNodegroupConfig", "POST", `/clusters/${encodeURIComponent(activeCluster.name)}/node-groups/${encodeURIComponent(editNg.nodegroupName)}/update-config`, {
                      body: { scalingConfig: { minSize: minN, desiredSize: desN, maxSize: maxN } },
                      region: activeRegion,
                    });
                    if (ngVer.trim() && ngVer.trim() !== (editNg.version ?? "")) {
                      await awsRest("eks", "UpdateNodegroupVersion", "POST", `/clusters/${encodeURIComponent(activeCluster.name)}/node-groups/${encodeURIComponent(editNg.nodegroupName)}/update-version`, {
                        body: { version: ngVer.trim() },
                        region: activeRegion,
                      });
                    }
                    notifySuccess(`Updated node group ${editNg.nodegroupName}`);
                    setEditNg(null);
                  } catch (err) {
                    notifyError("Update node group failed", String(err));
                  } finally {
                    await refresh();
                    setBusy(false);
                  }
                }}
              >
                Save
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <ColumnLayout columns={3}>
            <FormField label="Min"><Input value={ngMin} onChange={({ detail }) => setNgMin(detail.value)} /></FormField>
            <FormField label="Desired"><Input value={ngDes} onChange={({ detail }) => setNgDes(detail.value)} /></FormField>
            <FormField label="Max"><Input value={ngMax} onChange={({ detail }) => setNgMax(detail.value)} /></FormField>
          </ColumnLayout>
          <FormField label="Version"><Input value={ngVer} onChange={({ detail }) => setNgVer(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={addonOpen}
        onDismiss={() => setAddonOpen(false)}
        header="Install managed add-on"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setAddonOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={async () => {
                  if (!activeCluster) return;
                  setBusy(true);
                  try {
                    const body: Record<string, string> = { addonName };
                    if (addonVersion.trim()) body.addonVersion = addonVersion.trim();
                    await awsRest("eks", "CreateAddon", "POST", `/clusters/${encodeURIComponent(activeCluster.name)}/addons`, { body, region: activeRegion });
                    notifySuccess(`Installed add-on ${addonName}`);
                    setAddonOpen(false);
                    await refresh();
                  } catch (err) {
                    notifyError("CreateAddon failed", String(err));
                  } finally {
                    setBusy(false);
                  }
                }}
              >
                Install
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Add-on">
            <Select selectedOption={{ value: addonName, label: addonName }} onChange={({ detail }) => setAddonName(detail.selectedOption.value || "coredns")} options={MANAGED_ADDONS} />
          </FormField>
          <FormField label="Version (optional)">
            <Input value={addonVersion} onChange={({ detail }) => setAddonVersion(detail.value)} placeholder="defaults to latest" />
          </FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={aeOpen}
        onDismiss={() => setAeOpen(false)}
        header="Create IAM access entry"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setAeOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} disabled={!aePrincipal.trim()} onClick={handleCreateAccessEntry}>Create</Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Principal ARN"><Input value={aePrincipal} onChange={({ detail }) => setAePrincipal(detail.value)} placeholder="arn:aws:iam::111111111111:role/EksOperator" /></FormField>
          <FormField label="Kubernetes groups (comma-separated, optional)"><Input value={aeGroups} onChange={({ detail }) => setAeGroups(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={polOpen}
        onDismiss={() => setPolOpen(false)}
        header={`Associate access policy (${polPrincipal.split("/").pop()})`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setPolOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} onClick={handleAssociatePolicy}>Associate</Button>
            </SpaceBetween>
          </Box>
        }
      >
        <FormField label="Access policy">
          <Select selectedOption={EKS_POLICIES.find((p) => p.value === polArn) ?? EKS_POLICIES[0]} onChange={({ detail }) => setPolArn(detail.selectedOption.value || EKS_POLICIES[0].value)} options={EKS_POLICIES} />
        </FormField>
      </Modal>

      <Modal
        visible={podLogsModal.open}
        onDismiss={() => { podLogsReqRef.current += 1; setPodLogsModal((prev) => ({ ...prev, open: false })); }}
        header={`Pod logs: ${podLogsModal.ns}/${podLogsModal.pod}`}
        size="large"
      >
        <SpaceBetween size="m">
          <SpaceBetween direction="horizontal" size="xs">
            <Select
              ariaLabel="Pod log tail lines"
              selectedOption={{ value: podLogsModal.tail, label: `Last ${podLogsModal.tail} lines` }}
              onChange={({ detail }) => loadPodLogs(podLogsModal.ns, podLogsModal.pod, detail.selectedOption.value || "200")}
              options={["50", "200", "500", "1000"].map((v) => ({ value: v, label: `Last ${v} lines` }))}
            />
            <Button iconName="refresh" loading={podLogsModal.loading} onClick={() => loadPodLogs(podLogsModal.ns, podLogsModal.pod, podLogsModal.tail)}>
              Refresh
            </Button>
          </SpaceBetween>
          <pre
            className="aws-mono"
            style={{
              margin: 0,
              padding: 12,
              maxHeight: 420,
              overflow: "auto",
              background: colorBackgroundCellShaded,
              color: colorTextBodyDefault,
              border: `1px solid ${colorBorderDividerDefault}`,
              borderRadius: 6,
              whiteSpace: "pre-wrap",
            }}
          >
            {podLogsModal.loading ? "Loading logs..." : podLogsModal.logs}
          </pre>
        </SpaceBetween>
      </Modal>

      <AwsConfirmDeleteModal
        visible={deleteTargets !== null}
        title={`Delete cluster${(deleteTargets?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="EKS cluster"
        resourceNames={(deleteTargets ?? []).map((c) => c.name)}
        confirmWord={(deleteTargets?.length ?? 0) === 1 ? deleteTargets![0].name : "delete"}
        loading={busy}
        onDismiss={() => setDeleteTargets(null)}
        onConfirm={async () => {
          const items = deleteTargets ?? [];
          if (items.length === 0) return;
          setBusy(true);
          try {
            for (const c of items) {
              await awsRest("eks", "DeleteCluster", "DELETE", `/clusters/${encodeURIComponent(c.name)}`, { region: activeRegion });
            }
            notifySuccess(`Deleted ${items.length} EKS cluster(s)`);
            clusterCol.setSelectedItems([]);
            setDeleteTargets(null);
            await refresh();
          } catch (e) {
            notifyError("DeleteCluster failed", String(e));
          } finally {
            setBusy(false);
          }
        }}
      />
    </SpaceBetween>
  );
}
