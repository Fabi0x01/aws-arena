import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import Checkbox from "@cloudscape-design/components/checkbox";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import ExpandableSection from "@cloudscape-design/components/expandable-section";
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
import Tiles from "@cloudscape-design/components/tiles";
import {
  fetchECSOverview,
  fetchECSTaskLogs,
  type ECSCluster,
  type ECSServiceDef,
  type ECSTask,
  type ECSTaskDef,
} from "../api";
import {
  colorBackgroundCellShaded,
  colorBorderDividerDefault,
  colorTextBodyDefault,
} from "@cloudscape-design/design-tokens";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { ResourceLabel } from "../components/ResourceTable";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  AwsSecurityGroupMultiselect,
  AwsSubnetMultiselect,
  AwsVpcSelect,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useLayoutContentType } from "../context/ConsoleContext";
import { useConsoleEvents } from "../hooks/useConsoleEvents";
import { ServiceIcon } from "../icons/ServiceIcons";
import { useVPCOverview } from "./VPCPage";

const TARGET = "AmazonEC2ContainerServiceV20141113";

function statusType(st: string): "success" | "pending" | "stopped" | "info" {
  if (st === "ACTIVE" || st === "RUNNING") return "success";
  if (st === "PENDING" || st === "PROVISIONING") return "pending";
  if (st === "STOPPED" || st === "INACTIVE") return "stopped";
  return "info";
}

export function ECSPage({
  onOpenShell,
}: {
  onOpenShell?: (target: { path: string; title: string }) => void;
} = {}) {
  const qc = useQueryClient();
  const { route, activeRegion, notifySuccess, notifyError } = useConsole();
  const { status: sseStatus } = useConsoleEvents();
  const view = route.view || "clusters";
  useLayoutContentType("table");

  const { data, isLoading, error, refetch } = useQuery({
    queryKey: ["ecs-overview", activeRegion],
    queryFn: () => fetchECSOverview(activeRegion),
    refetchInterval: sseStatus === "connected" ? false : 8000,
  });
  const vpcQ = useVPCOverview();
  const vpcs = vpcQ.data?.vpcs ?? [];
  const subnets = vpcQ.data?.subnets ?? [];
  const securityGroups = vpcQ.data?.security_groups ?? [];

  const [familyFilter, setFamilyFilter] = useState("ALL");
  const allTaskDefs = data?.task_definitions ?? [];
  const filteredByFam = familyFilter === "ALL" ? allTaskDefs : allTaskDefs.filter((td) => td.family === familyFilter);
  const families = data?.families ?? Array.from(new Set(allTaskDefs.map((td) => td.family))).sort();

  const [deleteClustersModal, setDeleteClustersModal] = useState<ECSCluster[] | null>(null);
  const [deregisterTdsModal, setDeregisterTdsModal] = useState<ECSTaskDef[] | null>(null);
  const clusterSelectRef = useRef<((items: readonly ECSCluster[]) => void) | null>(null);

  const clusterColumns = useMemo<AwsColumnDef<ECSCluster>[]>(
    () => [
      {
        id: "name",
        header: "Cluster name",
        alwaysVisible: true,
        sortValue: (c) => c.clusterName,
        cell: (c) => (
          <ResourceLabel type="cluster">
            <Link onFollow={() => { clusterSelectRef.current?.([c]); setSelServiceArn(null); }}>{c.clusterName}</Link>
          </ResourceLabel>
        ),
      },
      { id: "status", header: "Status", sortValue: (c) => c.status, cell: (c) => <StatusIndicator type={statusType(c.status)}>{c.status}</StatusIndicator> },
      { id: "svcs", header: "Services", sortValue: (c) => c.activeServicesCount || 0, cell: (c) => c.activeServicesCount },
      { id: "run", header: "Running tasks", sortValue: (c) => c.runningTasksCount || 0, cell: (c) => c.runningTasksCount },
      { id: "pend", header: "Pending tasks", sortValue: (c) => c.pendingTasksCount || 0, cell: (c) => c.pendingTasksCount },
    ],
    [],
  );

  const tdColumns = useMemo<AwsColumnDef<ECSTaskDef>[]>(
    () => [
      { id: "family", header: "Family:Revision", alwaysVisible: true, sortValue: (td) => `${td.family}:${td.revision}`, cell: (td) => <ResourceLabel type="task" name={`${td.family}:${td.revision}`} /> },
      { id: "status", header: "Status", sortValue: (td) => td.status, cell: (td) => <StatusIndicator type={statusType(td.status)}>{td.status}</StatusIndicator> },
      { id: "cpu", header: "CPU / Mem", sortValue: (td) => Number(td.cpu || 0), cell: (td) => `${td.cpu || "—"} / ${td.memory || "—"}` },
      { id: "image", header: "Primary image", sortValue: (td) => td.containerDefinitions?.[0]?.image ?? "", cell: (td) => td.containerDefinitions?.[0]?.image ?? "-" },
      { id: "exec", header: "Execution role", sortValue: (td) => td.executionRoleArn?.split("/").pop() || "", cell: (td) => td.executionRoleArn?.split("/").pop() || "-" },
      { id: "task", header: "Task role", sortValue: (td) => td.taskRoleArn?.split("/").pop() || "", cell: (td) => td.taskRoleArn?.split("/").pop() || "-" },
    ],
    [],
  );

  const clusterCol = useAwsCollection<ECSCluster>({
    items: data?.clusters ?? [],
    columnDefinitions: clusterColumns,
    trackBy: (c) => c.clusterArn,
    storageKey: "ecs.clusters",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter clusters",
    filteringProperties: [
      { key: "name", propertyLabel: "Cluster name", getValue: (c) => c.clusterName },
      { key: "status", propertyLabel: "Status", getValue: (c) => c.status },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: isLoading,
    emptyTitle: "No clusters",
    emptySubtitle: "No ECS clusters created yet.",
    emptyAction: <Button variant="primary" onClick={() => setCreateClusterOpen(true)}>Create cluster</Button>,
    tableLabel: "ECS clusters",
  });
  clusterSelectRef.current = clusterCol.setSelectedItems;

  const tdCol = useAwsCollection<ECSTaskDef>({
    items: filteredByFam,
    columnDefinitions: tdColumns,
    trackBy: (td) => td.taskDefinitionArn,
    storageKey: "ecs.task-definitions",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter task definitions",
    filteringProperties: [
      { key: "family", propertyLabel: "Family", getValue: (td) => td.family },
      { key: "status", propertyLabel: "Status", getValue: (td) => td.status },
      { key: "image", propertyLabel: "Primary image", getValue: (td) => td.containerDefinitions?.[0]?.image },
    ],
    resetKey: `${activeRegion}:${familyFilter}`,
    stickyHeader: false,
    loading: isLoading,
    emptyTitle: "No task definitions",
    emptySubtitle: "No task definitions registered yet.",
    emptyAction: <Button variant="primary" onClick={() => { resetTdModal(); setRegTdOpen(true); }}>Register task definition</Button>,
    tableLabel: "Task definitions",
  });

  const [selServiceArn, setSelServiceArn] = useState<string | null>(null);
  const lastDeepLinkRef = useRef<string | null>(null);
  useEffect(() => {
    clusterCol.setSelectedItems([]);
    tdCol.setSelectedItems([]);
    setSelServiceArn(null);
    setFamilyFilter("ALL");
    setCreateSvcOpen(false);
    setRunTaskOpen(false);
    setRegTdOpen(false);
    setSvcTd("");
    setTaskTd("");
    setTagKey("");
    setTagVal("");
    logsReqRef.current += 1;
    setLogsModal({ open: false, title: "", logs: "", loading: false });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeRegion]);

  const [createClusterOpen, setCreateClusterOpen] = useState(false);
  const [clusterName, setClusterName] = useState("");

  // Visual Task Definition Builder state
  const [regTdOpen, setRegTdOpen] = useState(false);
  const [tdFamily, setTdFamily] = useState("");
  const [tdCpu, setTdCpu] = useState("256");
  const [tdMemory, setTdMemory] = useState("512");
  const [tdContainerName, setTdContainerName] = useState("app");
  const [tdImage, setTdImage] = useState("nginx:1.27-alpine");
  const [tdPort, setTdPort] = useState("80");
  const [tdEnvRows, setTdEnvRows] = useState<Array<{ name: string; value: string }>>([]);
  const [tdSecretRows, setTdSecretRows] = useState<Array<{ name: string; valueFrom: string }>>([]);
  const [tdExecRole, setTdExecRole] = useState("");
  const [tdTaskRole, setTdTaskRole] = useState("");
  const [tdLogGroup, setTdLogGroup] = useState("");

  const [createSvcOpen, setCreateSvcOpen] = useState(false);
  const [svcName, setSvcName] = useState("");
  const [svcTd, setSvcTd] = useState("");
  const [svcDesired, setSvcDesired] = useState("1");
  const [svcVpcId, setSvcVpcId] = useState("");
  const [svcSubnets, setSvcSubnets] = useState<string[]>([]);
  const [svcSGs, setSvcSGs] = useState<string[]>([]);
  const [svcTgArn, setSvcTgArn] = useState("");
  const [svcPort, setSvcPort] = useState("80");
  const [svcExecEnabled, setSvcExecEnabled] = useState(false);

  const [runTaskOpen, setRunTaskOpen] = useState(false);
  const [taskTd, setTaskTd] = useState("");
  const [taskVpcId, setTaskVpcId] = useState("");
  const [taskSubnets, setTaskSubnets] = useState<string[]>([]);
  const [taskSGs, setTaskSGs] = useState<string[]>([]);
  const [taskExecEnabled, setTaskExecEnabled] = useState(false);
  const [tagKey, setTagKey] = useState("");
  const [tagVal, setTagVal] = useState("");
  const logsReqRef = useRef(0);
  const [logsModal, setLogsModal] = useState<{ open: boolean; title: string; logs: string; loading: boolean }>({
    open: false,
    title: "",
    logs: "",
    loading: false,
  });
  const [busy, setBusy] = useState(false);
  const [cpExpanded, setCpExpanded] = useState(false);
  const [cpName, setCpName] = useState("");

  const cpQ = useQuery({
    queryKey: ["ecs-capacity-providers", activeRegion],
    queryFn: async () => {
      const res = await awsJson<{ capacityProviders?: Array<{ name: string; status: string; capacityProviderArn: string }> }>(
        "ecs", TARGET, "DescribeCapacityProviders", {}, "1.1", activeRegion,
      );
      return res.capacityProviders ?? [];
    },
    enabled: cpExpanded,
  });

  const handleForceNewDeployment = async (sv: ECSServiceDef) => {
    setBusy(true);
    try {
      await awsJson("ecs", TARGET, "UpdateService", {
        cluster: sv.clusterArn,
        service: sv.serviceName,
        forceNewDeployment: true,
      }, "1.1", activeRegion);
      notifySuccess(`Triggered new deployment for ${sv.serviceName}`);
      await refresh();
    } catch (e) {
      notifyError("Force new deployment failed", String(e));
    } finally {
      setBusy(false);
    }
  };

  const resetTdModal = () => {
    setTdFamily("");
    setTdCpu("256");
    setTdMemory("512");
    setTdContainerName("app");
    setTdImage("nginx:1.27-alpine");
    setTdPort("80");
    setTdEnvRows([]);
    setTdSecretRows([]);
    setTdExecRole("");
    setTdTaskRole("");
    setTdLogGroup("");
  };

  const resetSvcModal = () => {
    setSvcName("");
    setSvcTd("");
    setSvcDesired("1");
    setSvcVpcId("");
    setSvcSubnets([]);
    setSvcSGs([]);
    setSvcTgArn("");
    setSvcPort("80");
    setSvcExecEnabled(false);
  };

  const resetRunTaskModal = () => {
    setTaskTd("");
    setTaskVpcId("");
    setTaskSubnets([]);
    setTaskSGs([]);
    setTaskExecEnabled(false);
  };

  const tdOption = (arn: string) => {
    if (!arn) return null;
    const td = activeTaskDefs.find((x) => x.taskDefinitionArn === arn);
    return td ? { label: `${td.family}:${td.revision}`, value: td.taskDefinitionArn } : null;
  };

  const clusters = data?.clusters ?? [];
  const activeTaskDefs = allTaskDefs.filter((td) => td.status === "ACTIVE");
  const activeCluster: ECSCluster | null = clusterCol.selectedItems.length === 1 ? clusterCol.selectedItems[0] : null;
  const clusterServices = (data?.services ?? []).filter((s) => !activeCluster || s.clusterArn === activeCluster.clusterArn);
  const activeService: ECSServiceDef | null = selServiceArn ? clusterServices.find((s) => s.serviceArn === selServiceArn) ?? null : null;
  const clusterTasks = (data?.tasks ?? []).filter((t) => !activeCluster || t.clusterArn === activeCluster.clusterArn);

  useEffect(() => {
    const rid = route.resourceId;
    if (!rid) {
      lastDeepLinkRef.current = null;
      return;
    }
    const key = `${activeRegion}:${view}:${rid}`;
    if (lastDeepLinkRef.current === key) return;
    if (view === "clusters" || !view) {
      const matchedCluster = clusters.find((c) => c.clusterArn === rid || c.clusterName === rid);
      if (matchedCluster) {
        lastDeepLinkRef.current = key;
        clusterCol.setSelectedItems([matchedCluster]);
        return;
      }
      const matchedService = (data?.services ?? []).find((s) => s.serviceArn === rid || s.serviceName === rid);
      if (matchedService) {
        const parent = clusters.find((c) => c.clusterArn === matchedService.clusterArn);
        if (parent) clusterCol.setSelectedItems([parent]);
        lastDeepLinkRef.current = key;
        setSelServiceArn(matchedService.serviceArn);
      }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [route.resourceId, view, activeRegion, clusters, data?.services]);

  const refresh = () => qc.invalidateQueries({ queryKey: ["ecs-overview"] });

  const handleCreateCluster = async () => {
    setBusy(true);
    try {
      await awsJson("ecs", TARGET, "CreateCluster", { clusterName: clusterName.trim() || "default" }, "1.1", activeRegion);
      notifySuccess(`Created ECS cluster ${clusterName.trim() || "default"}`);
      setClusterName("");
      setCreateClusterOpen(false);
      await refresh();
    } catch (e) {
      notifyError("CreateCluster failed", String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleRegisterTaskDef = async () => {
    setBusy(true);
    try {
      const cd: Record<string, unknown> = {
        name: tdContainerName.trim() || "app",
        image: tdImage.trim(),
        portMappings: tdPort ? [{ containerPort: Number(tdPort) || 80 }] : [],
      };
      const envClean = tdEnvRows.filter((r) => r.name.trim());
      if (envClean.length > 0) cd.environment = envClean;
      const secClean = tdSecretRows.filter((r) => r.name.trim() && r.valueFrom.trim());
      if (secClean.length > 0) cd.secrets = secClean;
      if (tdLogGroup.trim()) {
        cd.logConfiguration = {
          logDriver: "awslogs",
          options: { "awslogs-group": tdLogGroup.trim(), "awslogs-stream-prefix": "ecs" },
        };
      }
      await awsJson(
        "ecs",
        TARGET,
        "RegisterTaskDefinition",
        {
          family: tdFamily.trim(),
          networkMode: "awsvpc",
          requiresCompatibilities: ["FARGATE"],
          cpu: tdCpu,
          memory: tdMemory,
          executionRoleArn: tdExecRole.trim() || undefined,
          taskRoleArn: tdTaskRole.trim() || undefined,
          containerDefinitions: [cd],
        },
        "1.1",
        activeRegion,
      );
      notifySuccess(`Registered task definition ${tdFamily.trim()}`);
      resetTdModal();
      setRegTdOpen(false);
      await refresh();
    } catch (e) {
      notifyError("RegisterTaskDefinition failed", String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleCreateService = async () => {
    if (!activeCluster) return;
    const desiredTrim = svcDesired.trim();
    const desiredNum = desiredTrim === "" ? NaN : Number(desiredTrim);
    if (!Number.isInteger(desiredNum) || desiredNum < 0 || desiredNum > 10) {
      notifyError("Invalid desired count", "Desired count must be an integer between 0 and 10.");
      return;
    }
    setBusy(true);
    try {
      const netCfg = svcSubnets.length > 0
        ? {
            awsvpcConfiguration: {
              subnets: svcSubnets,
              securityGroups: svcSGs,
            },
          }
        : undefined;
      const chosenTdArn = svcTd || activeTaskDefs[0]?.taskDefinitionArn;
      const chosenTd = activeTaskDefs.find((td) => td.taskDefinitionArn === chosenTdArn);
      const containerName = chosenTd?.containerDefinitions?.[0]?.name || "app";
      const loadBalancers = svcTgArn.trim()
        ? [{ targetGroupArn: svcTgArn.trim(), containerName, containerPort: Number(svcPort) || 80 }]
        : undefined;
      await awsJson(
        "ecs",
        TARGET,
        "CreateService",
        {
          cluster: activeCluster.clusterName,
          serviceName: svcName.trim(),
          taskDefinition: chosenTdArn,
          desiredCount: desiredNum,
          enableExecuteCommand: svcExecEnabled,
          networkConfiguration: netCfg,
          loadBalancers,
        },
        "1.1",
        activeRegion,
      );
      notifySuccess(`Created service ${svcName.trim()}`);
      resetSvcModal();
      setCreateSvcOpen(false);
      await refresh();
    } catch (e) {
      notifyError("CreateService failed", String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleUpdateService = async (sv: ECSServiceDef, desiredCount: number) => {
    if (!activeCluster) return;
    try {
      await awsJson(
        "ecs",
        TARGET,
        "UpdateService",
        { cluster: activeCluster.clusterName, service: sv.serviceName, desiredCount },
        "1.1",
        activeRegion,
      );
      notifySuccess(`Scaled ${sv.serviceName} to ${desiredCount}`);
      await refresh();
    } catch (e) {
      notifyError("UpdateService failed", String(e));
    }
  };

  const handleDeleteService = async (sv: ECSServiceDef) => {
    if (!activeCluster) return;
    try {
      await awsJson(
        "ecs",
        TARGET,
        "DeleteService",
        { cluster: activeCluster.clusterName, service: sv.serviceName, force: true },
        "1.1",
        activeRegion,
      );
      if (selServiceArn === sv.serviceArn) setSelServiceArn(null);
      notifySuccess(`Deleted service ${sv.serviceName}`);
      await refresh();
    } catch (e) {
      notifyError("DeleteService failed", String(e));
    }
  };

  const handleRunTask = async () => {
    if (!activeCluster) return;
    setBusy(true);
    try {
      const netCfg = taskSubnets.length > 0
        ? {
            awsvpcConfiguration: {
              subnets: taskSubnets,
              securityGroups: taskSGs,
            },
          }
        : undefined;
      await awsJson(
        "ecs",
        TARGET,
        "RunTask",
        {
          cluster: activeCluster.clusterName,
          taskDefinition: taskTd || activeTaskDefs[0]?.taskDefinitionArn,
          count: 1,
          enableExecuteCommand: taskExecEnabled,
          networkConfiguration: netCfg,
        },
        "1.1",
        activeRegion,
      );
      notifySuccess("Launched ECS task");
      resetRunTaskModal();
      setRunTaskOpen(false);
      await refresh();
    } catch (e) {
      notifyError("RunTask failed", String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleStopTask = async (t: ECSTask) => {
    if (!activeCluster) return;
    try {
      await awsJson("ecs", TARGET, "StopTask", { cluster: activeCluster.clusterName, task: t.taskArn }, "1.1", activeRegion);
      notifySuccess("Stopped task");
      await refresh();
    } catch (e) {
      notifyError("StopTask failed", String(e));
    }
  };

  const openLogs = async (t: ECSTask) => {
    const shortId = t.taskArn.split("/").pop() || t.taskArn;
    const reqId = ++logsReqRef.current;
    setLogsModal({ open: true, title: `Logs: ${shortId}`, logs: "", loading: true });
    try {
      const res = await fetchECSTaskLogs(shortId, activeRegion);
      if (logsReqRef.current !== reqId) return;
      setLogsModal({ open: true, title: `Logs: ${shortId}`, logs: res.logs || "(no log output yet)", loading: false });
    } catch (e) {
      if (logsReqRef.current !== reqId) return;
      setLogsModal({ open: true, title: `Logs: ${shortId}`, logs: String(e), loading: false });
    }
  };

  if (view === "task-definitions") {
    const activeSelectedTds = tdCol.selectedItems.filter((td) => td.status === "ACTIVE");
    if (regTdOpen) {
      return (
        <AwsCreatePage
          title="Task definition builder"
          iconId="ecs"
          service="ecs"
          view="task-definitions"
          description="Define container images, CPU/memory, environment variables, secrets, and IAM roles."
          submitLabel="Register"
          loading={busy}
          submitDisabled={!tdFamily.trim() || !tdImage.trim()}
          onCancel={() => { resetTdModal(); setRegTdOpen(false); }}
          onSubmit={handleRegisterTaskDef}
          summary={
            <Container header={<Header variant="h2">Summary</Header>}>
              <KeyValuePairs
                columns={1}
                items={[
                  { label: "Family", value: tdFamily.trim() || "—" },
                  { label: "Compute", value: `${tdCpu} CPU · ${tdMemory} MiB` },
                  { label: "Container", value: tdContainerName || "—" },
                  { label: "Image", value: tdImage || "—" },
                  { label: "Port", value: tdPort || "—" },
                  { label: "Env vars / Secrets", value: `${tdEnvRows.length} / ${tdSecretRows.length}` },
                ]}
              />
            </Container>
          }
        >
          <Container header={<Header variant="h2">Task definition configuration</Header>}>
            <ColumnLayout columns={3}>
              <FormField label="Family">
                <Input value={tdFamily} onChange={({ detail }) => setTdFamily(detail.value)} placeholder="web-app" />
              </FormField>
              <FormField label="CPU units">
                <Select
                  selectedOption={{ value: tdCpu, label: tdCpu }}
                  onChange={({ detail }) => setTdCpu(detail.selectedOption.value || "256")}
                  options={["256", "512", "1024", "2048"].map((v) => ({ value: v, label: v }))}
                />
              </FormField>
              <FormField label="Memory (MiB)">
                <Select
                  selectedOption={{ value: tdMemory, label: tdMemory }}
                  onChange={({ detail }) => setTdMemory(detail.selectedOption.value || "512")}
                  options={["512", "1024", "2048", "4096"].map((v) => ({ value: v, label: v }))}
                />
              </FormField>
            </ColumnLayout>
          </Container>
          <Container header={<Header variant="h2">Container - 1</Header>}>
            <SpaceBetween size="m">
              <ColumnLayout columns={3}>
                <FormField label="Container name">
                  <Input value={tdContainerName} onChange={({ detail }) => setTdContainerName(detail.value)} />
                </FormField>
                <FormField label="Image URI">
                  <Input value={tdImage} onChange={({ detail }) => setTdImage(detail.value)} />
                </FormField>
                <FormField label="Container port">
                  <Input value={tdPort} onChange={({ detail }) => setTdPort(detail.value)} />
                </FormField>
              </ColumnLayout>
              <FormField label="Environment variables">
                <SpaceBetween size="xs">
                  {tdEnvRows.map((row, idx) => (
                    <ColumnLayout key={idx} columns={3}>
                      <Input ariaLabel={`Environment variable name ${idx + 1}`} value={row.name} placeholder="KEY" onChange={({ detail }) => setTdEnvRows((prev) => prev.map((r, i) => (i === idx ? { ...r, name: detail.value } : r)))} />
                      <Input ariaLabel={`Environment variable value ${idx + 1}`} value={row.value} placeholder="value" onChange={({ detail }) => setTdEnvRows((prev) => prev.map((r, i) => (i === idx ? { ...r, value: detail.value } : r)))} />
                      <Button onClick={() => setTdEnvRows((prev) => prev.filter((_, i) => i !== idx))}>Remove</Button>
                    </ColumnLayout>
                  ))}
                  <Button onClick={() => setTdEnvRows((prev) => [...prev, { name: "", value: "" }])}>Add env var</Button>
                </SpaceBetween>
              </FormField>
              <FormField label="Secrets (Secrets Manager / SSM ARN)">
                <SpaceBetween size="xs">
                  {tdSecretRows.map((row, idx) => (
                    <ColumnLayout key={idx} columns={3}>
                      <Input ariaLabel={`Secret name ${idx + 1}`} value={row.name} placeholder="DB_PASS" onChange={({ detail }) => setTdSecretRows((prev) => prev.map((r, i) => (i === idx ? { ...r, name: detail.value } : r)))} />
                      <Input ariaLabel={`Secret valueFrom ${idx + 1}`} value={row.valueFrom} placeholder="arn:aws:secretsmanager:..." onChange={({ detail }) => setTdSecretRows((prev) => prev.map((r, i) => (i === idx ? { ...r, valueFrom: detail.value } : r)))} />
                      <Button onClick={() => setTdSecretRows((prev) => prev.filter((_, i) => i !== idx))}>Remove</Button>
                    </ColumnLayout>
                  ))}
                  <Button onClick={() => setTdSecretRows((prev) => [...prev, { name: "", valueFrom: "" }])}>Add secret</Button>
                </SpaceBetween>
              </FormField>
            </SpaceBetween>
          </Container>
          <Container header={<Header variant="h2">Roles & logging</Header>}>
            <SpaceBetween size="m">
              <ColumnLayout columns={2}>
                <FormField label="Execution role ARN (optional)">
                  <Input value={tdExecRole} onChange={({ detail }) => setTdExecRole(detail.value)} />
                </FormField>
                <FormField label="Task role ARN (optional)">
                  <Input value={tdTaskRole} onChange={({ detail }) => setTdTaskRole(detail.value)} />
                </FormField>
              </ColumnLayout>
              <FormField label="CloudWatch Logs group (optional)">
                <Input value={tdLogGroup} onChange={({ detail }) => setTdLogGroup(detail.value)} placeholder="/ecs/web-app" />
              </FormField>
            </SpaceBetween>
          </Container>
        </AwsCreatePage>
      );
    }
    return (
      <SpaceBetween size="l">
        <Table<ECSTaskDef>
          {...tdCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={tdCol.headerCounter}
              info={<AwsInfoLink service="ecs" view="task-definitions" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Select
                    ariaLabel="Filter by task definition family"
                    selectedOption={{ value: familyFilter, label: familyFilter === "ALL" ? "All families" : `Family: ${familyFilter}` }}
                    onChange={({ detail }) => setFamilyFilter(detail.selectedOption.value || "ALL")}
                    options={[{ value: "ALL", label: "All families" }, ...families.map((f) => ({ value: f, label: f }))]}
                  />
                  <Button iconName="refresh" ariaLabel="Refresh task definitions" onClick={() => refetch()} />
                  <ButtonDropdown
                    disabled={activeSelectedTds.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "deregister") setDeregisterTdsModal(activeSelectedTds);
                    }}
                    items={[{ id: "deregister", text: activeSelectedTds.length > 1 ? `Deregister (${activeSelectedTds.length})` : "Deregister" }]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => { resetTdModal(); setRegTdOpen(true); }}>
                    Register task definition
                  </Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="ecs" size="md" /><span>Task definitions</span></span>
            </Header>
          }
        />

        <AwsConfirmDeleteModal
          visible={deregisterTdsModal !== null}
          title={`Deregister task definition${(deregisterTdsModal?.length ?? 0) === 1 ? "" : "s"}`}
          resourceType="task definition"
          resourceNames={(deregisterTdsModal ?? []).map((td) => `${td.family}:${td.revision}`)}
          confirmWord="delete"
          confirmLabel="Deregister"
          loading={busy}
          onDismiss={() => setDeregisterTdsModal(null)}
          onConfirm={async () => {
            const items = deregisterTdsModal ?? [];
            if (items.length === 0) return;
            setBusy(true);
            try {
              for (const td of items) {
                await awsJson("ecs", TARGET, "DeregisterTaskDefinition", { taskDefinition: td.taskDefinitionArn }, "1.1", activeRegion);
              }
              notifySuccess(`Deregistered ${items.length} task definition(s)`);
              tdCol.setSelectedItems([]);
              setDeregisterTdsModal(null);
              await refresh();
            } catch (e) {
              notifyError("DeregisterTaskDefinition failed", String(e));
            } finally {
              setBusy(false);
            }
          }}
        />
      </SpaceBetween>
    );
  }

  if (createClusterOpen) {
    return (
      <AwsCreatePage
        title="Create cluster"
        iconId="ecs"
        service="ecs"
        view="clusters"
        description="A cluster groups tasks or services and provides compute infrastructure."
        submitLabel="Create"
        loading={busy}
        submitDisabled={!clusterName.trim()}
        onCancel={() => setCreateClusterOpen(false)}
        onSubmit={handleCreateCluster}
        summary={
          <Container header={<Header variant="h2">Summary</Header>}>
            <KeyValuePairs
              columns={1}
              items={[
                { label: "Cluster name", value: clusterName.trim() || "—" },
                { label: "Infrastructure", value: "AWS Fargate (serverless)" },
              ]}
            />
          </Container>
        }
      >
        <Container header={<Header variant="h2">Cluster configuration</Header>}>
          <FormField label="Cluster name">
            <Input value={clusterName} onChange={({ detail }) => setClusterName(detail.value)} placeholder="web-cluster" />
          </FormField>
        </Container>
        <Container header={<Header variant="h2">Infrastructure</Header>}>
          <Tiles
            value="fargate"
            onChange={() => {}}
            columns={2}
            items={[
              { value: "fargate", label: "AWS Fargate (serverless)", description: "Default serverless container infrastructure for AWS Arena." },
              { value: "ec2", label: "Amazon EC2 instances", description: "Self-managed container instances (simulated locally as Fargate)." },
            ]}
          />
        </Container>
      </AwsCreatePage>
    );
  }

  if (createSvcOpen) {
    return (
      <AwsCreatePage
        title="Create service"
        iconId="ecs"
        service="ecs"
        view="clusters"
        description="Run and maintain a desired count of tasks from a task definition."
        submitLabel="Create service"
        loading={busy}
        submitDisabled={!svcName.trim() || activeTaskDefs.length === 0}
        onCancel={() => { resetSvcModal(); setCreateSvcOpen(false); }}
        onSubmit={handleCreateService}
        summary={
          <Container header={<Header variant="h2">Summary</Header>}>
            <KeyValuePairs
              columns={1}
              items={[
                { label: "Service name", value: svcName.trim() || "—" },
                { label: "Task definition", value: tdOption(svcTd || activeTaskDefs[0]?.taskDefinitionArn || "")?.label || "—" },
                { label: "Desired tasks", value: svcDesired || "1" },
                { label: "ECS Exec", value: svcExecEnabled ? "Enabled" : "Disabled" },
              ]}
            />
          </Container>
        }
      >
        <Container header={<Header variant="h2">Environment</Header>}>
          <Tiles
            value="fargate"
            onChange={() => {}}
            columns={2}
            items={[
              { value: "fargate", label: "FARGATE", description: "Launch type serverless tasks." },
              { value: "ec2", label: "EC2", description: "Managed cluster instances." },
            ]}
          />
        </Container>
        <Container header={<Header variant="h2">Deployment configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="Service name">
              <Input value={svcName} onChange={({ detail }) => setSvcName(detail.value)} placeholder="web-svc" />
            </FormField>
            <ColumnLayout columns={2}>
              <FormField label="Task definition">
                <Select
                  selectedOption={tdOption(svcTd || activeTaskDefs[0]?.taskDefinitionArn || "")}
                  onChange={({ detail }) => setSvcTd(detail.selectedOption.value || "")}
                  options={activeTaskDefs.map((td) => ({ label: `${td.family}:${td.revision}`, value: td.taskDefinitionArn }))}
                />
              </FormField>
              <FormField label="Desired count">
                <Input value={svcDesired} onChange={({ detail }) => setSvcDesired(detail.value)} />
              </FormField>
            </ColumnLayout>
            <Checkbox checked={svcExecEnabled} onChange={({ detail }) => setSvcExecEnabled(detail.checked)}>
              Enable execute command (ECS Exec browser shell)
            </Checkbox>
          </SpaceBetween>
        </Container>
        <Container header={<Header variant="h2">Networking & load balancing</Header>}>
          <SpaceBetween size="m">
            <FormField label="VPC">
              <AwsVpcSelect
                vpcs={vpcs}
                value={svcVpcId}
                onChange={(nextVpc) => {
                  setSvcVpcId(nextVpc);
                  setSvcSubnets([]);
                  setSvcSGs([]);
                }}
                loading={vpcQ.isLoading}
                allowAll
              />
            </FormField>
            <FormField label="Subnets">
              <AwsSubnetMultiselect
                subnets={subnets}
                values={svcSubnets}
                onChange={setSvcSubnets}
                vpcId={svcVpcId || undefined}
                loading={vpcQ.isLoading}
              />
            </FormField>
            <FormField label="Security groups">
              <AwsSecurityGroupMultiselect
                securityGroups={securityGroups}
                values={svcSGs}
                onChange={setSvcSGs}
                vpcId={svcVpcId || undefined}
                loading={vpcQ.isLoading}
              />
            </FormField>
            <ColumnLayout columns={2}>
              <FormField label="ELBv2 IP Target Group ARN (optional)">
                <Input value={svcTgArn} onChange={({ detail }) => setSvcTgArn(detail.value)} />
              </FormField>
              <FormField label="Container port">
                <Input value={svcPort} onChange={({ detail }) => setSvcPort(detail.value)} />
              </FormField>
            </ColumnLayout>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      <AccessDeniedAlert error={error} errors={data?.errors} />
      <Table<ECSCluster>
        {...clusterCol.tableProps}
        stickyHeader={false}
        onSelectionChange={({ detail }) => {
          clusterCol.setSelectedItems(detail.selectedItems);
          setSelServiceArn(null);
        }}
        header={
          <Header
            variant="h1"
            counter={clusterCol.headerCounter}
            info={<AwsInfoLink service="ecs" view="clusters" />}
            description="Container clusters running real Docker tasks inside your VPC subnets"
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" ariaLabel="Refresh clusters" onClick={() => refetch()} />
                <ButtonDropdown
                  disabled={clusterCol.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteClustersModal([...clusterCol.selectedItems]);
                  }}
                  items={[{ id: "delete", text: clusterCol.selectedItems.length > 1 ? `Delete clusters (${clusterCol.selectedItems.length})` : "Delete cluster" }]}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => setCreateClusterOpen(true)}>
                  Create cluster
                </Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="ecs" size="md" /><span>Clusters</span></span>
          </Header>
        }
      />

      {activeCluster && (
        <Container header={<Header variant="h2">{activeCluster.clusterName}</Header>}>
          <Tabs
            tabs={[
              {
                id: "services",
                label: `Services (${clusterServices.length})`,
                content: (
                  <SpaceBetween size="m">
                    <Table<ECSServiceDef>
                      selectionType="single"
                      selectedItems={activeService ? [activeService] : []}
                      onSelectionChange={({ detail }) => setSelServiceArn(detail.selectedItems[0]?.serviceArn || null)}
                      trackBy="serviceArn"
                      header={
                        <Header
                          actions={
                            <Button variant="primary" onClick={() => setCreateSvcOpen(true)}>
                              Create service
                            </Button>
                          }
                        >
                          Services
                        </Header>
                      }
                      items={clusterServices}
                      columnDefinitions={[
                        { id: "name", header: "Service", cell: (s) => <Link onFollow={() => setSelServiceArn(s.serviceArn)}>{s.serviceName}</Link> },
                        { id: "status", header: "Status", cell: (s) => <StatusIndicator type={statusType(s.status)}>{s.status}</StatusIndicator> },
                        { id: "tasks", header: "Tasks (run/desired)", cell: (s) => `${s.runningCount} / ${s.desiredCount}` },
                        { id: "exec", header: "ECS Exec", cell: (s) => s.enableExecuteCommand ? "Enabled" : "Disabled" },
                        { id: "td", header: "Task definition", cell: (s) => s.taskDefinition.split("/").pop() },
                        {
                          id: "act",
                          header: "Actions",
                          cell: (s) => (
                            <SpaceBetween direction="horizontal" size="xs">
                              <Button onClick={() => handleUpdateService(s, s.desiredCount + 1)}>+1</Button>
                              <Button disabled={s.desiredCount <= 0} onClick={() => handleUpdateService(s, Math.max(0, s.desiredCount - 1))}>
                                -1
                              </Button>
                              <Button onClick={() => handleForceNewDeployment(s)}>Force new deployment</Button>
                              <Button onClick={() => handleDeleteService(s)}>Delete</Button>
                            </SpaceBetween>
                          ),
                        },
                      ]}
                      empty={<Box color="text-body-secondary">No services in this cluster.</Box>}
                    />
                    {activeService && (
                      <Table
                        variant="embedded"
                        header={<Header variant="h3">Events for {activeService.serviceName}</Header>}
                        items={activeService.events ?? []}
                        columnDefinitions={[
                          { id: "ts", header: "Timestamp", cell: (ev) => ev.createdAt ? new Date(ev.createdAt * 1000).toLocaleString() : "—" },
                          { id: "msg", header: "Message", cell: (ev) => ev.message },
                        ]}
                        empty={<Box color="text-body-secondary">No service events yet.</Box>}
                      />
                    )}
                  </SpaceBetween>
                ),
              },
              {
                id: "tasks",
                label: `Tasks (${clusterTasks.length})`,
                content: (
                  <Table<ECSTask>
                    header={
                      <Header
                        actions={
                          <Button variant="primary" onClick={() => setRunTaskOpen(true)}>
                            Run task
                          </Button>
                        }
                      >
                        Tasks
                      </Header>
                    }
                    items={clusterTasks}
                    columnDefinitions={[
                      { id: "id", header: "Task ID", cell: (t) => <AwsCopyableValue value={t.taskArn.split("/").pop()?.slice(0, 12)} copyLabel="Task ID" /> },
                      { id: "status", header: "Last status", cell: (t) => <StatusIndicator type={statusType(t.lastStatus)}>{t.lastStatus}</StatusIndicator> },
                      { id: "exec", header: "Exec", cell: (t) => t.enableExecuteCommand ? "Enabled" : "Off" },
                      { id: "ip", header: "Private IP", cell: (t) => t.privateIp || "-" },
                      { id: "reason", header: "Stopped reason", cell: (t) => t.stoppedReason || "-" },
                      {
                        id: "act",
                        header: "Actions",
                        cell: (t) => {
                          const shortId = t.taskArn.split("/").pop() || t.taskArn;
                          return (
                            <SpaceBetween direction="horizontal" size="xs">
                              <Button onClick={() => openLogs(t)}>Logs</Button>
                              {onOpenShell && t.lastStatus === "RUNNING" && (
                                <Button
                                  disabled={!t.enableExecuteCommand}
                                  onClick={() => onOpenShell({ path: `/ws/terminal/ecs/${shortId}`, title: `ECS Exec: ${shortId.slice(0, 12)}` })}
                                >
                                  Exec shell
                                </Button>
                              )}
                              {t.lastStatus !== "STOPPED" && <Button onClick={() => handleStopTask(t)}>Stop</Button>}
                            </SpaceBetween>
                          );
                        },
                      },
                    ]}
                    empty={<Box color="text-body-secondary">No tasks in this cluster.</Box>}
                  />
                ),
              },
              {
                id: "tags",
                label: `Tags (${activeCluster.tags?.length ?? 0})`,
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
                            await awsJson("ecs", TARGET, "TagResource", { resourceArn: activeCluster.clusterArn, tags: [{ key: tagKey.trim(), value: tagVal }] }, "1.1", activeRegion);
                            setTagKey("");
                            setTagVal("");
                            notifySuccess("Added cluster tag");
                            await refresh();
                          } catch (e) {
                            notifyError("TagResource failed", String(e));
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
                      items={activeCluster.tags ?? []}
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
                                  await awsJson("ecs", TARGET, "UntagResource", { resourceArn: activeCluster.clusterArn, tagKeys: [t.key] }, "1.1", activeRegion);
                                  notifySuccess("Removed tag");
                                  await refresh();
                                } catch (e) {
                                  notifyError("UntagResource failed", String(e));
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
        visible={runTaskOpen}
        onDismiss={() => { resetRunTaskModal(); setRunTaskOpen(false); }}
        header="Run task"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => { resetRunTaskModal(); setRunTaskOpen(false); }}>Cancel</Button>
              <Button variant="primary" loading={busy} disabled={activeTaskDefs.length === 0} onClick={handleRunTask}>
                Run task
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Task definition">
            <Select
              selectedOption={tdOption(taskTd || activeTaskDefs[0]?.taskDefinitionArn || "")}
              onChange={({ detail }) => setTaskTd(detail.selectedOption.value || "")}
              options={activeTaskDefs.map((td) => ({ label: `${td.family}:${td.revision}`, value: td.taskDefinitionArn }))}
            />
          </FormField>
          <Checkbox checked={taskExecEnabled} onChange={({ detail }) => setTaskExecEnabled(detail.checked)}>
            Enable execute command (ECS Exec browser shell)
          </Checkbox>
          <FormField label="VPC">
            <AwsVpcSelect
              vpcs={vpcs}
              value={taskVpcId}
              onChange={(nextVpc) => {
                setTaskVpcId(nextVpc);
                setTaskSubnets([]);
                setTaskSGs([]);
              }}
              loading={vpcQ.isLoading}
              allowAll
            />
          </FormField>
          <FormField label="Subnets">
            <AwsSubnetMultiselect
              subnets={subnets}
              values={taskSubnets}
              onChange={setTaskSubnets}
              vpcId={taskVpcId || undefined}
              loading={vpcQ.isLoading}
            />
          </FormField>
          <FormField label="Security groups">
            <AwsSecurityGroupMultiselect
              securityGroups={securityGroups}
              values={taskSGs}
              onChange={setTaskSGs}
              vpcId={taskVpcId || undefined}
              loading={vpcQ.isLoading}
            />
          </FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={logsModal.open}
        onDismiss={() => { logsReqRef.current += 1; setLogsModal({ open: false, title: "", logs: "", loading: false }); }}
        header={logsModal.title}
        size="large"
      >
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
          {logsModal.loading ? "Loading logs..." : logsModal.logs}
        </pre>
      </Modal>

      <AwsConfirmDeleteModal
        visible={deleteClustersModal !== null}
        title={`Delete cluster${(deleteClustersModal?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="cluster"
        resourceNames={(deleteClustersModal ?? []).map((c) => c.clusterName)}
        confirmWord={(deleteClustersModal?.length ?? 0) === 1 ? deleteClustersModal![0].clusterName : "delete"}
        loading={busy}
        onDismiss={() => setDeleteClustersModal(null)}
        onConfirm={async () => {
          const items = deleteClustersModal ?? [];
          if (items.length === 0) return;
          setBusy(true);
          try {
            for (const c of items) {
              await awsJson("ecs", TARGET, "DeleteCluster", { cluster: c.clusterName }, "1.1", activeRegion);
            }
            notifySuccess(`Deleted ${items.length} cluster(s)`);
            clusterCol.setSelectedItems([]);
            setDeleteClustersModal(null);
            await refresh();
          } catch (e) {
            notifyError("DeleteCluster failed", String(e));
          } finally {
            setBusy(false);
          }
        }}
      />

      {activeCluster && (
        <ExpandableSection
          headerText={`Capacity providers (${cpQ.data?.length ?? 0})`}
          variant="container"
          expanded={cpExpanded}
          onChange={({ detail }) => setCpExpanded(detail.expanded)}
        >
          <SpaceBetween size="m">
            <SpaceBetween direction="horizontal" size="xs">
              <Input value={cpName} onChange={({ detail }) => setCpName(detail.value)} placeholder="custom-asg-cp" />
              <Button
                variant="primary"
                disabled={!cpName.trim()}
                onClick={async () => {
                  try {
                    await awsJson("ecs", TARGET, "CreateCapacityProvider", { name: cpName.trim() }, "1.1", activeRegion);
                    setCpName("");
                    notifySuccess("Created capacity provider");
                    await cpQ.refetch();
                  } catch (e) {
                    notifyError("CreateCapacityProvider failed", String(e));
                  }
                }}
              >
                Create capacity provider
              </Button>
            </SpaceBetween>
            <Table
              variant="embedded"
              loading={cpQ.isFetching}
              items={cpQ.data ?? []}
              trackBy="name"
              columnDefinitions={[
                { id: "name", header: "Name", cell: (c) => c.name },
                { id: "status", header: "Status", cell: (c) => <StatusIndicator type={statusType(c.status)}>{c.status}</StatusIndicator> },
                {
                  id: "attached",
                  header: "Cluster",
                  cell: (c) => (
                    <Button
                      onClick={async () => {
                        try {
                          const existing = (activeCluster as ECSCluster & { capacityProviders?: string[] }).capacityProviders ?? [];
                          const next = existing.includes(c.name) ? existing : [...existing, c.name];
                          await awsJson("ecs", TARGET, "PutClusterCapacityProviders", {
                            cluster: activeCluster.clusterName,
                            capacityProviders: next,
                            defaultCapacityProviderStrategy: next.map((n) => ({ capacityProvider: n, weight: 1 })),
                          }, "1.1", activeRegion);
                          notifySuccess(`Attached ${c.name} to ${activeCluster.clusterName}`);
                          await refresh();
                        } catch (e) {
                          notifyError("PutClusterCapacityProviders failed", String(e));
                        }
                      }}
                    >
                      Attach to cluster
                    </Button>
                  ),
                },
                {
                  id: "del",
                  header: "Delete",
                  cell: (c) =>
                    c.name === "FARGATE" || c.name === "FARGATE_SPOT" ? (
                      <Box color="text-body-secondary">Built-in</Box>
                    ) : (
                      <Button
                        onClick={async () => {
                          try {
                            await awsJson("ecs", TARGET, "DeleteCapacityProvider", { capacityProvider: c.name }, "1.1", activeRegion);
                            notifySuccess(`Deleted capacity provider ${c.name}`);
                            await cpQ.refetch();
                          } catch (e) {
                            notifyError("DeleteCapacityProvider failed", String(e));
                          }
                        }}
                      >
                        Delete
                      </Button>
                    ),
                },
              ]}
              empty={<Box textAlign="center">No capacity providers found.</Box>}
            />
          </SpaceBetween>
        </ExpandableSection>
      )}
    </SpaceBetween>
  );
}
