import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import {
  fetchECSOverview,
  fetchECSTaskLogs,
  type ECSCluster,
  type ECSServiceDef,
  type ECSTask,
  type ECSTaskDef,
} from "../api";
import { awsJson } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

const TARGET = "AmazonEC2ContainerServiceV20141113";

function statusType(st: string): "success" | "pending" | "stopped" | "info" {
  if (st === "ACTIVE" || st === "RUNNING") return "success";
  if (st === "PENDING" || st === "PROVISIONING") return "pending";
  if (st === "STOPPED" || st === "INACTIVE") return "stopped";
  return "info";
}

export function ECSPage() {
  const qc = useQueryClient();
  const { route, activeRegion, notifySuccess, notifyError } = useConsole();
  const view = route.view || "clusters";

  const { data, isLoading, refetch } = useQuery({
    queryKey: ["ecs-overview", activeRegion],
    queryFn: () => fetchECSOverview(activeRegion),
    refetchInterval: 4000,
  });
  const tdCol = useResourceCollection({
    items: data?.task_definitions ?? [],
    filterText: (td) => `${td.family}:${td.revision} ${td.status} ${td.containerDefinitions?.[0]?.image ?? ""}`,
  });
  const clusterCol = useResourceCollection({
    items: data?.clusters ?? [],
    filterText: (c) => `${c.clusterName} ${c.status}`,
  });

  const [selCluster, setSelCluster] = useState<ECSCluster[]>([]);
  useEffect(() => {
    setSelCluster([]);
  }, [activeRegion]);
  const [createClusterOpen, setCreateClusterOpen] = useState(false);
  const [clusterName, setClusterName] = useState("");

  const [regTdOpen, setRegTdOpen] = useState(false);
  const [tdFamily, setTdFamily] = useState("");
  const [tdContainerName, setTdContainerName] = useState("app");
  const [tdImage, setTdImage] = useState("nginx:1.25-alpine");
  const [tdPort, setTdPort] = useState("80");
  const [tdExecRole, setTdExecRole] = useState("");
  const [tdTaskRole, setTdTaskRole] = useState("");
  const [tdLogGroup, setTdLogGroup] = useState("");

  const [createSvcOpen, setCreateSvcOpen] = useState(false);
  const [svcName, setSvcName] = useState("");
  const [svcTd, setSvcTd] = useState("");
  const [svcDesired, setSvcDesired] = useState("1");
  const [svcSubnets, setSvcSubnets] = useState("");
  const [svcSGs, setSvcSGs] = useState("");
  const [svcTgArn, setSvcTgArn] = useState("");
  const [svcPort, setSvcPort] = useState("80");

  const [runTaskOpen, setRunTaskOpen] = useState(false);
  const [logsModal, setLogsModal] = useState<{ open: boolean; title: string; logs: string }>({
    open: false,
    title: "",
    logs: "",
  });
  const [busy, setBusy] = useState(false);

  const clusters = data?.clusters ?? [];
  const taskDefs = data?.task_definitions ?? [];
  const activeTaskDefs = taskDefs.filter((td) => td.status === "ACTIVE");
  const activeCluster = selCluster[0] ?? null;
  const clusterServices = (data?.services ?? []).filter((s) => !activeCluster || s.clusterArn === activeCluster.clusterArn);
  const clusterTasks = (data?.tasks ?? []).filter((t) => !activeCluster || t.clusterArn === activeCluster.clusterArn);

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

  const handleDeleteCluster = async () => {
    if (!activeCluster) return;
    try {
      await awsJson("ecs", TARGET, "DeleteCluster", { cluster: activeCluster.clusterName }, "1.1", activeRegion);
      notifySuccess(`Deleted cluster ${activeCluster.clusterName}`);
      setSelCluster([]);
      await refresh();
    } catch (e) {
      notifyError("DeleteCluster failed", String(e));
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
          executionRoleArn: tdExecRole.trim() || undefined,
          taskRoleArn: tdTaskRole.trim() || undefined,
          containerDefinitions: [cd],
        },
        "1.1",
        activeRegion,
      );
      notifySuccess(`Registered task definition ${tdFamily.trim()}`);
      setTdFamily("");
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
    setBusy(true);
    try {
      const netCfg = svcSubnets.trim()
        ? {
            awsvpcConfiguration: {
              subnets: svcSubnets.split(",").map((s) => s.trim()).filter(Boolean),
              securityGroups: svcSGs.split(",").map((s) => s.trim()).filter(Boolean),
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
          desiredCount: Number(svcDesired) || 0,
          networkConfiguration: netCfg,
          loadBalancers,
        },
        "1.1",
        activeRegion,
      );
      notifySuccess(`Created service ${svcName.trim()}`);
      setSvcName("");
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
      const netCfg = svcSubnets.trim()
        ? {
            awsvpcConfiguration: {
              subnets: svcSubnets.split(",").map((s) => s.trim()).filter(Boolean),
              securityGroups: svcSGs.split(",").map((s) => s.trim()).filter(Boolean),
            },
          }
        : undefined;
      await awsJson(
        "ecs",
        TARGET,
        "RunTask",
        {
          cluster: activeCluster.clusterName,
          taskDefinition: svcTd || activeTaskDefs[0]?.taskDefinitionArn,
          count: 1,
          networkConfiguration: netCfg,
        },
        "1.1",
        activeRegion,
      );
      notifySuccess("Launched ECS task");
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
    try {
      const res = await fetchECSTaskLogs(shortId);
      setLogsModal({ open: true, title: `Logs: ${shortId}`, logs: res.logs || "(no log output yet)" });
    } catch (e) {
      setLogsModal({ open: true, title: `Logs: ${shortId}`, logs: String(e) });
    }
  };

  if (view === "task-definitions") {
    return (
      <SpaceBetween size="l">
        <Table<ECSTaskDef>
          header={
            <Header
              variant="h1"
              counter={`(${tdCol.filteredItems.length}/${taskDefs.length})`}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => refetch()} />
                  <Button variant="primary" onClick={() => setRegTdOpen(true)}>
                    Register task definition
                  </Button>
                </SpaceBetween>
              }
            >
              <span className="aws-page-title-wrap"><ServiceIcon id="ecs" size="md" /><span>Task definitions</span></span>
            </Header>
          }
          loading={isLoading}
          filter={tdCol.filterControl("Filter task definitions")}
          pagination={tdCol.paginationControl()}
          preferences={tdCol.preferencesControl()}
          items={tdCol.pageItems}
          columnDefinitions={[
            { id: "family", header: "Family:Revision", cell: (td) => <ResourceLabel type="task" name={`${td.family}:${td.revision}`} /> },
            { id: "status", header: "Status", cell: (td) => <StatusIndicator type={statusType(td.status)}>{td.status}</StatusIndicator> },
            { id: "image", header: "Primary image", cell: (td) => td.containerDefinitions?.[0]?.image ?? "-" },
            { id: "exec", header: "Execution role", cell: (td) => td.executionRoleArn?.split("/").pop() || "-" },
            { id: "task", header: "Task role", cell: (td) => td.taskRoleArn?.split("/").pop() || "-" },
            {
              id: "act",
              header: "Action",
              minWidth: 160,
              cell: (td) =>
                td.status === "ACTIVE" ? (
                  <Button
                    onClick={async () => {
                      try {
                        await awsJson("ecs", TARGET, "DeregisterTaskDefinition", { taskDefinition: td.taskDefinitionArn }, "1.1", activeRegion);
                        notifySuccess(`Deregistered ${td.family}:${td.revision}`);
                        await refresh();
                      } catch (e) {
                        notifyError("DeregisterTaskDefinition failed", String(e));
                      }
                    }}
                  >
                    Deregister
                  </Button>
                ) : null,
            },
          ]}
          empty={<Box color="text-body-secondary">No task definitions registered yet.</Box>}
        />

        <Modal
          visible={regTdOpen}
          onDismiss={() => setRegTdOpen(false)}
          header="Register task definition"
          size="large"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button onClick={() => setRegTdOpen(false)}>Cancel</Button>
                <Button variant="primary" loading={busy} disabled={!tdFamily.trim() || !tdImage.trim()} onClick={handleRegisterTaskDef}>
                  Register
                </Button>
              </SpaceBetween>
            </Box>
          }
        >
          <SpaceBetween size="m">
            <FormField label="Family">
              <Input value={tdFamily} onChange={({ detail }) => setTdFamily(detail.value)} placeholder="web-app" />
            </FormField>
            <FormField label="Container name">
              <Input value={tdContainerName} onChange={({ detail }) => setTdContainerName(detail.value)} />
            </FormField>
            <FormField label="Image URI">
              <Input value={tdImage} onChange={({ detail }) => setTdImage(detail.value)} />
            </FormField>
            <FormField label="Container port">
              <Input value={tdPort} onChange={({ detail }) => setTdPort(detail.value)} />
            </FormField>
            <FormField label="Execution role ARN (optional, required for private ECR)">
              <Input value={tdExecRole} onChange={({ detail }) => setTdExecRole(detail.value)} />
            </FormField>
            <FormField label="Task role ARN (optional)">
              <Input value={tdTaskRole} onChange={({ detail }) => setTdTaskRole(detail.value)} />
            </FormField>
            <FormField label="CloudWatch Logs group (optional)">
              <Input value={tdLogGroup} onChange={({ detail }) => setTdLogGroup(detail.value)} placeholder="/ecs/web-app" />
            </FormField>
          </SpaceBetween>
        </Modal>
      </SpaceBetween>
    );
  }

  return (
    <SpaceBetween size="l">
      <Table<ECSCluster>
        header={
          <Header
            variant="h1"
            counter={`(${clusterCol.filteredItems.length}/${clusters.length})`}
            description="Container clusters running real Docker tasks inside your VPC subnets"
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => refetch()} />
                <Button disabled={!activeCluster} onClick={handleDeleteCluster}>
                  Delete cluster
                </Button>
                <Button variant="primary" onClick={() => setCreateClusterOpen(true)}>
                  Create cluster
                </Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="ecs" size="md" /><span>Clusters</span></span>
          </Header>
        }
        loading={isLoading}
        filter={clusterCol.filterControl("Filter clusters")}
        pagination={clusterCol.paginationControl()}
        preferences={clusterCol.preferencesControl()}
        items={clusterCol.pageItems}
        selectionType="single"
        selectedItems={selCluster}
        onSelectionChange={({ detail }) => setSelCluster(detail.selectedItems)}
        columnDefinitions={[
          { id: "name", header: "Cluster name", cell: (c) => <ResourceLabel type="cluster" name={c.clusterName} /> },
          { id: "status", header: "Status", cell: (c) => <StatusIndicator type={statusType(c.status)}>{c.status}</StatusIndicator> },
          { id: "svcs", header: "Services", cell: (c) => c.activeServicesCount },
          { id: "run", header: "Running tasks", cell: (c) => c.runningTasksCount },
          { id: "pend", header: "Pending tasks", cell: (c) => c.pendingTasksCount },
        ]}
        empty={<Box color="text-body-secondary">No ECS clusters created yet.</Box>}
      />

      {activeCluster && (
        <Container header={<Header variant="h2">{activeCluster.clusterName}</Header>}>
          <Tabs
            tabs={[
              {
                id: "services",
                label: `Services (${clusterServices.length})`,
                content: (
                  <Table<ECSServiceDef>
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
                      { id: "name", header: "Service", cell: (s) => s.serviceName },
                      { id: "status", header: "Status", cell: (s) => <StatusIndicator type={statusType(s.status)}>{s.status}</StatusIndicator> },
                      { id: "tasks", header: "Tasks (run/desired)", cell: (s) => `${s.runningCount} / ${s.desiredCount}` },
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
                            <Button onClick={() => handleDeleteService(s)}>Delete</Button>
                          </SpaceBetween>
                        ),
                      },
                    ]}
                    empty={<Box color="text-body-secondary">No services in this cluster.</Box>}
                  />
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
                      { id: "id", header: "Task ID", cell: (t) => <span className="aws-mono">{t.taskArn.split("/").pop()?.slice(0, 12)}</span> },
                      { id: "status", header: "Last status", cell: (t) => <StatusIndicator type={statusType(t.lastStatus)}>{t.lastStatus}</StatusIndicator> },
                      { id: "ip", header: "Private IP", cell: (t) => t.privateIp || "-" },
                      { id: "reason", header: "Stopped reason", cell: (t) => t.stoppedReason || "-" },
                      {
                        id: "act",
                        header: "Actions",
                        cell: (t) => (
                          <SpaceBetween direction="horizontal" size="xs">
                            <Button onClick={() => openLogs(t)}>Logs</Button>
                            {t.lastStatus !== "STOPPED" && <Button onClick={() => handleStopTask(t)}>Stop</Button>}
                          </SpaceBetween>
                        ),
                      },
                    ]}
                    empty={<Box color="text-body-secondary">No tasks in this cluster.</Box>}
                  />
                ),
              },
            ]}
          />
        </Container>
      )}

      <Modal
        visible={createClusterOpen}
        onDismiss={() => setCreateClusterOpen(false)}
        header="Create cluster"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setCreateClusterOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} onClick={handleCreateCluster}>
                Create
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <FormField label="Cluster name">
          <Input value={clusterName} onChange={({ detail }) => setClusterName(detail.value)} placeholder="web-cluster" />
        </FormField>
      </Modal>

      <Modal
        visible={createSvcOpen}
        onDismiss={() => setCreateSvcOpen(false)}
        header="Create service"
        size="large"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setCreateSvcOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} disabled={!svcName.trim()} onClick={handleCreateService}>
                Create service
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Service name">
            <Input value={svcName} onChange={({ detail }) => setSvcName(detail.value)} placeholder="web-svc" />
          </FormField>
          <FormField label="Task definition">
            <Select
              selectedOption={svcTd ? { label: svcTd, value: svcTd } : null}
              onChange={({ detail }) => setSvcTd(detail.selectedOption.value || "")}
              options={activeTaskDefs.map((td) => ({ label: `${td.family}:${td.revision}`, value: td.taskDefinitionArn }))}
            />
          </FormField>
          <FormField label="Desired count">
            <Input value={svcDesired} onChange={({ detail }) => setSvcDesired(detail.value)} />
          </FormField>
          <FormField label="Subnet IDs (comma-separated)">
            <Input value={svcSubnets} onChange={({ detail }) => setSvcSubnets(detail.value)} placeholder="subnet-..." />
          </FormField>
          <FormField label="Security Group IDs (comma-separated)">
            <Input value={svcSGs} onChange={({ detail }) => setSvcSGs(detail.value)} placeholder="sg-..." />
          </FormField>
          <FormField label="ELBv2 IP Target Group ARN (optional)">
            <Input value={svcTgArn} onChange={({ detail }) => setSvcTgArn(detail.value)} />
          </FormField>
          <FormField label="Container port">
            <Input value={svcPort} onChange={({ detail }) => setSvcPort(detail.value)} />
          </FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={runTaskOpen}
        onDismiss={() => setRunTaskOpen(false)}
        header="Run task"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setRunTaskOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} onClick={handleRunTask}>
                Run task
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Task definition">
            <Select
              selectedOption={svcTd ? { label: svcTd, value: svcTd } : null}
              onChange={({ detail }) => setSvcTd(detail.selectedOption.value || "")}
              options={activeTaskDefs.map((td) => ({ label: `${td.family}:${td.revision}`, value: td.taskDefinitionArn }))}
            />
          </FormField>
          <FormField label="Subnet IDs (comma-separated)">
            <Input value={svcSubnets} onChange={({ detail }) => setSvcSubnets(detail.value)} placeholder="subnet-..." />
          </FormField>
          <FormField label="Security Group IDs (comma-separated)">
            <Input value={svcSGs} onChange={({ detail }) => setSvcSGs(detail.value)} placeholder="sg-..." />
          </FormField>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={logsModal.open}
        onDismiss={() => setLogsModal({ open: false, title: "", logs: "" })}
        header={logsModal.title}
        size="large"
      >
        <pre
          className="aws-mono"
          style={{ margin: 0, padding: 12, maxHeight: 420, overflow: "auto", background: "rgba(15,20,26,0.06)", borderRadius: 6, whiteSpace: "pre-wrap" }}
        >
          {logsModal.logs}
        </pre>
      </Modal>
    </SpaceBetween>
  );
}
