import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import Tiles from "@cloudscape-design/components/tiles";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { useAwsCollection, type AwsColumnDef } from "../components/AwsCollection";
import { AwsConfirmDeleteModal } from "../components/aws/AwsConfirmDeleteModal";
import { AwsCopyableValue } from "../components/aws/AwsCopyableValue";
import { AwsCreatePage } from "../components/aws/AwsCreatePage";
import { AwsInfoLink } from "../components/aws/AwsInfoLink";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface CodeDeployApp {
  applicationId?: string;
  applicationName?: string;
  computePlatform?: string;
  createTime?: number;
}

interface CodeDeployGroup {
  deploymentGroupId?: string;
  deploymentGroupName?: string;
  applicationName?: string;
  computePlatform?: string;
  deploymentConfigName?: string;
  serviceRoleArn?: string;
}

interface LifecycleEvent {
  lifecycleEventName?: string;
  status?: string;
  diagnostics?: { errorCode?: string; message?: string; scriptName?: string; logTail?: string };
}

interface CodeDeployDep {
  deploymentId?: string;
  applicationName?: string;
  deploymentGroupName?: string;
  deploymentConfigName?: string;
  description?: string;
  status?: string;
  createTime?: number;
  completeTime?: number;
  deploymentOverview?: Record<string, number>;
  errorInformation?: { code?: string; message?: string };
  lifecycleEvents?: LifecycleEvent[];
}

function depStatusIndicator(status?: string) {
  const s = status || "Created";
  if (s === "Succeeded") return <StatusIndicator type="success">{s}</StatusIndicator>;
  if (s === "Failed") return <StatusIndicator type="error">{s}</StatusIndicator>;
  if (s === "Stopped") return <StatusIndicator type="stopped">{s}</StatusIndicator>;
  return <StatusIndicator type="in-progress">{s}</StatusIndicator>;
}

const DEFAULT_APPSPEC: Record<string, string> = {
  Server: `version: 0.0\nos: linux\nhooks:\n  ApplicationStart:\n    - location: echo deployed-successfully\n`,
  Lambda: `version: 0.0\nResources:\n  - myLambdaFunction:\n      Type: AWS::Lambda::Function\n      Properties:\n        Name: "my-func"\n        Alias: "live"\n        CurrentVersion: "1"\n        TargetVersion: "2"\n`,
  ECS: `version: 0.0\nResources:\n  - TargetService:\n      Type: AWS::ECS::Service\n      Properties:\n        TaskDefinition: "arn:aws:ecs:us-east-1:111111111111:task-definition/web:1"\n`,
};

export function CodeDeployPage() {
  useLayoutContentType("table");
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "deployments" ? "deployments" : "applications";

  const appsQ = useQuery({
    queryKey: ["codedeploy", "apps", activeRegion],
    queryFn: async () => {
      const list = await awsJson<{ applications?: string[] }>("codedeploy", "CodeDeploy_20141006", "ListApplications", {}, "1.1", activeRegion);
      const names = list.applications ?? [];
      const details = await Promise.all(
        names.map((n) =>
          awsJson<{ application?: CodeDeployApp }>("codedeploy", "CodeDeploy_20141006", "GetApplication", { applicationName: n }, "1.1", activeRegion)
            .then((r) => r.application ?? { applicationName: n })
            .catch(() => ({ applicationName: n })),
        ),
      );
      return details;
    },
  });

  const depsQ = useQuery({
    queryKey: ["codedeploy", "deployments", activeRegion],
    queryFn: async () => {
      const list = await awsJson<{ deployments?: string[] }>("codedeploy", "CodeDeploy_20141006", "ListDeployments", {}, "1.1", activeRegion);
      const ids = list.deployments ?? [];
      const details = await Promise.all(
        ids.map((id) =>
          awsJson<{ deploymentInfo?: CodeDeployDep }>("codedeploy", "CodeDeploy_20141006", "GetDeployment", { deploymentId: id }, "1.1", activeRegion)
            .then((r) => r.deploymentInfo ?? { deploymentId: id })
            .catch(() => ({ deploymentId: id })),
        ),
      );
      return details;
    },
    enabled: view === "deployments",
  });

  const configsQ = useQuery({
    queryKey: ["codedeploy", "configs", activeRegion],
    queryFn: () => awsJson<{ deploymentConfigsList?: string[] }>("codedeploy", "CodeDeploy_20141006", "ListDeploymentConfigs", {}, "1.1", activeRegion),
  });

  const apps = appsQ.data ?? [];
  const deployments = depsQ.data ?? [];
  const depConfigs = configsQ.data?.deploymentConfigsList ?? ["CodeDeployDefault.AllAtOnce"];

  const [createMode, setCreateMode] = useState<"none" | "app" | "dg" | "dep">("none");
  const [appName, setAppName] = useState("");
  const [platform, setPlatform] = useState("Server");
  const [dgApp, setDgApp] = useState("");
  const [dgName, setDgName] = useState("");
  const [dgRole, setDgRole] = useState("arn:aws:iam::111111111111:role/CodeDeployRole");
  const [dgConfig, setDgConfig] = useState("CodeDeployDefault.AllAtOnce");
  const [dgTagKey, setDgTagKey] = useState("env");
  const [dgTagVal, setDgTagVal] = useState("prod");
  const [dgEcsCluster, setDgEcsCluster] = useState("");
  const [dgEcsService, setDgEcsService] = useState("");

  const [depApp, setDepApp] = useState("");
  const [depGroup, setDepGroup] = useState("");
  const [depCfg, setDepCfg] = useState("");
  const [depDesc, setDepDesc] = useState("");
  const [depAppSpec, setDepAppSpec] = useState(DEFAULT_APPSPEC.Server);

  const [deleteModal, setDeleteModal] = useState<CodeDeployApp[] | null>(null);
  const [busy, setBusy] = useState(false);

  const appColumns = useMemo<AwsColumnDef<CodeDeployApp>[]>(
    () => [
      { id: "name", header: "Application name", alwaysVisible: true, sortValue: (a) => a.applicationName || "", cell: (a) => <Link onFollow={() => appCol.setSelectedItems([a])}>{a.applicationName || "—"}</Link> },
      { id: "platform", header: "Compute platform", sortValue: (a) => a.computePlatform || "", cell: (a) => a.computePlatform || "Server" },
      { id: "id", header: "Application ID", cell: (a) => <AwsCopyableValue value={a.applicationId} copyLabel="Application ID" /> },
      { id: "created", header: "Created", cell: (a) => a.createTime ? new Date(a.createTime * 1000).toLocaleString() : "—" },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [],
  );

  const depColumns = useMemo<AwsColumnDef<CodeDeployDep>[]>(
    () => [
      { id: "id", header: "Deployment ID", alwaysVisible: true, sortValue: (d) => d.deploymentId || "", cell: (d) => <Link onFollow={() => depCol.setSelectedItems([d])}>{d.deploymentId || "—"}</Link> },
      { id: "app", header: "Application", cell: (d) => d.applicationName || "—" },
      { id: "group", header: "Deployment group", cell: (d) => d.deploymentGroupName || "—" },
      { id: "status", header: "Status", sortValue: (d) => d.status || "", cell: (d) => depStatusIndicator(d.status) },
      { id: "cfg", header: "Config", cell: (d) => d.deploymentConfigName || "—" },
      { id: "created", header: "Created", cell: (d) => d.createTime ? new Date(d.createTime * 1000).toLocaleString() : "—" },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [],
  );

  const appCol = useAwsCollection<CodeDeployApp>({
    items: apps,
    columnDefinitions: appColumns,
    trackBy: (a) => a.applicationName || "",
    storageKey: "codedeploy.apps",
    selectionType: "multi",
    filterMode: "property",
    stickyHeader: false,
    filteringPlaceholder: "Filter applications",
    filteringProperties: [
      { key: "name", propertyLabel: "Application name", getValue: (a) => a.applicationName },
      { key: "platform", propertyLabel: "Compute platform", getValue: (a) => a.computePlatform },
    ],
    emptyTitle: "No applications",
    emptySubtitle: "Create an application for EC2/Server, Lambda, or ECS deployments.",
    emptyAction: <Button variant="primary" onClick={() => setCreateMode("app")}>Create application</Button>,
    resetKey: `${activeRegion}-${view}`,
    loading: appsQ.isLoading,
    tableLabel: "CodeDeploy applications",
  });

  const depCol = useAwsCollection<CodeDeployDep>({
    items: deployments,
    columnDefinitions: depColumns,
    trackBy: (d) => d.deploymentId || "",
    storageKey: "codedeploy.deployments",
    selectionType: "single",
    filterMode: "property",
    stickyHeader: false,
    filteringPlaceholder: "Filter deployments",
    filteringProperties: [
      { key: "id", propertyLabel: "Deployment ID", getValue: (d) => d.deploymentId },
      { key: "status", propertyLabel: "Status", getValue: (d) => d.status },
      { key: "app", propertyLabel: "Application", getValue: (d) => d.applicationName },
    ],
    emptyTitle: "No deployments",
    emptySubtitle: "Create a deployment to run AppSpec lifecycle hooks or traffic shifting.",
    emptyAction: <Button variant="primary" onClick={() => setCreateMode("dep")}>Create deployment</Button>,
    resetKey: `${activeRegion}-${view}`,
    loading: depsQ.isLoading,
    tableLabel: "CodeDeploy deployments",
  });

  const selectedApp = view === "applications" && appCol.selectedItems.length === 1 ? appCol.selectedItems[0] : undefined;
  const selectedDep = view === "deployments" && depCol.selectedItems.length === 1 ? depCol.selectedItems[0] : undefined;

  const dgQ = useQuery({
    queryKey: ["codedeploy", "dgs", activeRegion, selectedApp?.applicationName || depApp],
    queryFn: async () => {
      const targetApp = selectedApp?.applicationName || depApp;
      if (!targetApp) return [];
      const res = await awsJson<{ deploymentGroups?: string[] }>("codedeploy", "CodeDeploy_20141006", "ListDeploymentGroups", { applicationName: targetApp }, "1.1", activeRegion);
      const names = res.deploymentGroups ?? [];
      return Promise.all(
        names.map((n) =>
          awsJson<{ deploymentGroupInfo?: CodeDeployGroup }>("codedeploy", "CodeDeploy_20141006", "GetDeploymentGroup", { applicationName: targetApp, deploymentGroupName: n }, "1.1", activeRegion)
            .then((r) => r.deploymentGroupInfo ?? { deploymentGroupName: n, applicationName: targetApp })
            .catch(() => ({ deploymentGroupName: n, applicationName: targetApp })),
        ),
      );
    },
    enabled: !!(selectedApp?.applicationName || depApp),
  });

  useEffect(() => {
    if (selectedApp) {
      const groups = dgQ.data ?? [];
      setSplitPanel({
        header: `Application: ${selectedApp.applicationName}`,
        open: true,
        content: (
          <Tabs
            tabs={[
              {
                id: "groups",
                label: `Deployment groups (${groups.length})`,
                content: (
                  <SpaceBetween size="m">
                    <SpaceBetween direction="horizontal" size="xs">
                      <Button
                        variant="primary"
                        onClick={() => {
                          setDgApp(selectedApp.applicationName || "");
                          setCreateMode("dg");
                        }}
                      >
                        Create deployment group
                      </Button>
                      <Button
                        onClick={() => {
                          setDepApp(selectedApp.applicationName || "");
                          setDepGroup(groups[0]?.deploymentGroupName || "");
                          setDepAppSpec(DEFAULT_APPSPEC[selectedApp.computePlatform || "Server"] || DEFAULT_APPSPEC.Server);
                          setCreateMode("dep");
                        }}
                        disabled={groups.length === 0}
                      >
                        Create deployment
                      </Button>
                    </SpaceBetween>
                    {groups.length === 0 ? (
                      <Box color="text-body-secondary">No deployment groups yet.</Box>
                    ) : (
                      <SpaceBetween size="xs">
                        {groups.map((g) => (
                          <Container key={g.deploymentGroupName} header={<Header variant="h3" actions={<Button onClick={async () => {
                            await awsJson("codedeploy", "CodeDeploy_20141006", "DeleteDeploymentGroup", { applicationName: selectedApp.applicationName, deploymentGroupName: g.deploymentGroupName }, "1.1", activeRegion);
                            notifySuccess(`Deleted deployment group ${g.deploymentGroupName}`);
                            await qc.invalidateQueries({ queryKey: ["codedeploy", "dgs"] });
                          }}>Delete</Button>}>{g.deploymentGroupName}</Header>}>
                            <KeyValuePairs columns={2} items={[
                              { label: "Config", value: g.deploymentConfigName || "—" },
                              { label: "Platform", value: g.computePlatform || selectedApp.computePlatform || "Server" },
                              { label: "Service role", value: g.serviceRoleArn || "—" },
                            ]} />
                          </Container>
                        ))}
                      </SpaceBetween>
                    )}
                  </SpaceBetween>
                ),
              },
              {
                id: "details",
                label: "Details",
                content: (
                  <KeyValuePairs columns={2} items={[
                    { label: "Application name", value: <AwsCopyableValue value={selectedApp.applicationName} copyLabel="Application name" monospace={false} /> },
                    { label: "Application ID", value: <AwsCopyableValue value={selectedApp.applicationId} copyLabel="Application ID" /> },
                    { label: "Compute platform", value: selectedApp.computePlatform || "Server" },
                    { label: "Region", value: activeRegion },
                  ]} />
                ),
              },
            ]}
          />
        ),
      });
    } else if (selectedDep) {
      setSplitPanel({
        header: `Deployment: ${selectedDep.deploymentId}`,
        open: true,
        content: (
          <SpaceBetween size="m">
            <KeyValuePairs columns={3} items={[
              { label: "Status", value: depStatusIndicator(selectedDep.status) },
              { label: "Application", value: selectedDep.applicationName || "—" },
              { label: "Deployment group", value: selectedDep.deploymentGroupName || "—" },
              { label: "Deployment config", value: selectedDep.deploymentConfigName || "—" },
              { label: "Overview", value: selectedDep.deploymentOverview ? JSON.stringify(selectedDep.deploymentOverview) : "—" },
              { label: "Error", value: selectedDep.errorInformation?.message || "None" },
            ]} />
            <Container header={<Header variant="h3">Deployment lifecycle events</Header>}>
              {(selectedDep.lifecycleEvents ?? []).length === 0 ? (
                <Box color="text-body-secondary">No lifecycle events recorded.</Box>
              ) : (
                <SpaceBetween size="xs">
                  {(selectedDep.lifecycleEvents ?? []).map((ev, i) => (
                    <Box key={i}>
                      <SpaceBetween direction="horizontal" size="s">
                        {depStatusIndicator(ev.status)}
                        <strong>{ev.lifecycleEventName}</strong>
                        {ev.diagnostics?.message && <span>— {ev.diagnostics.message}</span>}
                        {ev.diagnostics?.logTail && <Box variant="code">{ev.diagnostics.logTail}</Box>}
                      </SpaceBetween>
                    </Box>
                  ))}
                </SpaceBetween>
              )}
            </Container>
          </SpaceBetween>
        ),
      });
    } else {
      clearSplitPanel();
    }
    return () => clearSplitPanel();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedApp, selectedDep, dgQ.data, activeRegion]);

  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const handleCreateApp = async () => {
    setBusy(true);
    try {
      await awsJson("codedeploy", "CodeDeploy_20141006", "CreateApplication", { applicationName: appName.trim(), computePlatform: platform }, "1.1", activeRegion);
      notifySuccess(`Created CodeDeploy application ${appName.trim()}`);
      setCreateMode("none");
      setAppName("");
      await qc.invalidateQueries({ queryKey: ["codedeploy"] });
    } catch (e) {
      notifyError("Create application failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleCreateDG = async () => {
    setBusy(true);
    try {
      const targetApp = apps.find((a) => a.applicationName === dgApp);
      const body: Record<string, unknown> = {
        applicationName: dgApp,
        deploymentGroupName: dgName.trim(),
        serviceRoleArn: dgRole.trim(),
        deploymentConfigName: dgConfig,
      };
      if (targetApp?.computePlatform === "ECS" && dgEcsCluster && dgEcsService) {
        body.ecsServices = [{ clusterName: dgEcsCluster.trim(), serviceName: dgEcsService.trim() }];
      } else if ((!targetApp || targetApp.computePlatform === "Server") && dgTagKey.trim()) {
        body.ec2TagFilters = [{ Key: dgTagKey.trim(), Value: dgTagVal.trim(), Type: "KEY_AND_VALUE" }];
      }
      await awsJson("codedeploy", "CodeDeploy_20141006", "CreateDeploymentGroup", body, "1.1", activeRegion);
      notifySuccess(`Created deployment group ${dgName.trim()}`);
      setCreateMode("none");
      setDgName("");
      await qc.invalidateQueries({ queryKey: ["codedeploy", "dgs"] });
    } catch (e) {
      notifyError("Create deployment group failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleCreateDep = async () => {
    setBusy(true);
    try {
      const res = await awsJson<{ deploymentId?: string }>("codedeploy", "CodeDeploy_20141006", "CreateDeployment", {
        applicationName: depApp,
        deploymentGroupName: depGroup,
        ...(depCfg ? { deploymentConfigName: depCfg } : {}),
        description: depDesc.trim(),
        revision: {
          revisionType: "AppSpecContent",
          appSpecContent: { content: depAppSpec },
        },
      }, "1.1", activeRegion);
      notifySuccess(`Created deployment ${res.deploymentId}`);
      setCreateMode("none");
      await qc.invalidateQueries({ queryKey: ["codedeploy", "deployments"] });
    } catch (e) {
      notifyError("Create deployment failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleStopDep = async (id: string) => {
    try {
      await awsJson("codedeploy", "CodeDeploy_20141006", "StopDeployment", { deploymentId: id }, "1.1", activeRegion);
      notifySuccess(`Stopped deployment ${id}`);
      await qc.invalidateQueries({ queryKey: ["codedeploy", "deployments"] });
    } catch (e) {
      notifyError("Stop deployment failed", errMsg(e));
    }
  };

  if (createMode === "app") {
    return (
      <AwsCreatePage
        title="Create application"
        description="Configure an AWS CodeDeploy application and target compute platform."
        service="codedeploy"
        view="applications"
        iconId="codedeploy"
        submitLabel="Create application"
        loading={busy}
        submitDisabled={!appName.trim()}
        onCancel={() => setCreateMode("none")}
        onSubmit={() => void handleCreateApp()}
      >
        <Container header={<Header variant="h2">Application configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="Application name"><Input value={appName} onChange={({ detail }) => setAppName(detail.value)} placeholder="web-app" /></FormField>
            <FormField label="Compute platform">
              <Tiles
                value={platform}
                onChange={({ detail }) => setPlatform(detail.value || "Server")}
                columns={3}
                items={[
                  { value: "Server", label: "EC2 / On-premises", description: "Executes AppSpec hooks via Docker Exec." },
                  { value: "Lambda", label: "AWS Lambda", description: "Alias traffic shifting & hook rollback." },
                  { value: "ECS", label: "Amazon ECS", description: "Updates ECS service task definition." },
                ]}
              />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  if (createMode === "dg") {
    const appObj = apps.find((a) => a.applicationName === dgApp);
    const plat = appObj?.computePlatform || "Server";
    return (
      <AwsCreatePage
        title={`Create deployment group (${dgApp})`}
        service="codedeploy"
        iconId="codedeploy"
        submitLabel="Create deployment group"
        loading={busy}
        submitDisabled={!dgName.trim()}
        onCancel={() => setCreateMode("none")}
        onSubmit={() => void handleCreateDG()}
      >
        <Container header={<Header variant="h2">Deployment group settings</Header>}>
          <SpaceBetween size="m">
            <FormField label="Deployment group name"><Input value={dgName} onChange={({ detail }) => setDgName(detail.value)} placeholder="prod-dg" /></FormField>
            <FormField label="Service role ARN"><Input value={dgRole} onChange={({ detail }) => setDgRole(detail.value)} /></FormField>
            <FormField label="Deployment configuration">
              <Select
                selectedOption={{ label: dgConfig, value: dgConfig }}
                onChange={({ detail }) => setDgConfig(detail.selectedOption.value || "CodeDeployDefault.AllAtOnce")}
                options={depConfigs.map((c) => ({ label: c, value: c }))}
              />
            </FormField>
            {plat === "Server" && (
              <ColumnLayout columns={2}>
                <FormField label="EC2 tag key"><Input value={dgTagKey} onChange={({ detail }) => setDgTagKey(detail.value)} /></FormField>
                <FormField label="EC2 tag value"><Input value={dgTagVal} onChange={({ detail }) => setDgTagVal(detail.value)} /></FormField>
              </ColumnLayout>
            )}
            {plat === "ECS" && (
              <ColumnLayout columns={2}>
                <FormField label="ECS cluster name"><Input value={dgEcsCluster} onChange={({ detail }) => setDgEcsCluster(detail.value)} /></FormField>
                <FormField label="ECS service name"><Input value={dgEcsService} onChange={({ detail }) => setDgEcsService(detail.value)} /></FormField>
              </ColumnLayout>
            )}
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  if (createMode === "dep") {
    const appOptions = apps.map((a) => ({ label: `${a.applicationName} (${a.computePlatform || "Server"})`, value: a.applicationName || "" }));
    const dgOptions = (dgQ.data ?? []).map((g) => ({ label: g.deploymentGroupName || "", value: g.deploymentGroupName || "" }));
    return (
      <AwsCreatePage
        title="Create deployment"
        service="codedeploy"
        view="deployments"
        iconId="codedeploy"
        submitLabel="Create deployment"
        loading={busy}
        submitDisabled={!depApp || !depGroup}
        onCancel={() => setCreateMode("none")}
        onSubmit={() => void handleCreateDep()}
      >
        <Container header={<Header variant="h2">Deployment settings</Header>}>
          <SpaceBetween size="m">
            <ColumnLayout columns={2}>
              <FormField label="Application">
                <Select selectedOption={appOptions.find((o) => o.value === depApp) ?? null} onChange={({ detail }) => {
                  const val = detail.selectedOption.value || "";
                  setDepApp(val);
                  const found = apps.find((a) => a.applicationName === val);
                  setDepAppSpec(DEFAULT_APPSPEC[found?.computePlatform || "Server"] || DEFAULT_APPSPEC.Server);
                }} options={appOptions} placeholder="Select application" />
              </FormField>
              <FormField label="Deployment group">
                <Select selectedOption={dgOptions.find((o) => o.value === depGroup) ?? null} onChange={({ detail }) => setDepGroup(detail.selectedOption.value || "")} options={dgOptions} placeholder="Select group" />
              </FormField>
            </ColumnLayout>
            <FormField label="Deployment config override (optional)">
              <Select selectedOption={depCfg ? { label: depCfg, value: depCfg } : null} onChange={({ detail }) => setDepCfg(detail.selectedOption.value || "")} options={[{ label: "Use group default", value: "" }, ...depConfigs.map((c) => ({ label: c, value: c }))]} />
            </FormField>
            <FormField label="Description"><Input value={depDesc} onChange={({ detail }) => setDepDesc(detail.value)} /></FormField>
            <FormField label="AppSpec content (YAML / JSON)">
              <Textarea rows={10} value={depAppSpec} onChange={({ detail }) => setDepAppSpec(detail.value)} />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  const activeErr = view === "applications" ? appsQ.error : depsQ.error;

  return (
    <SpaceBetween size="l">
      {activeErr && <AccessDeniedAlert error={activeErr} />}
      {view === "applications" ? (
        <Table
          {...appCol.tableProps}
          header={
            <Header
              variant="awsui-h1-sticky"
              counter={appCol.headerCounter}
              info={<AwsInfoLink service="codedeploy" view="applications" ariaLabel="CodeDeploy info" />}
              description="Automate real application deployments to EC2, Lambda, and ECS using AppSpec."
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh" onClick={() => void appsQ.refetch()} />
                  <ButtonDropdown
                    disabled={appCol.selectedItems.length === 0 || busy}
                    items={[{ id: "delete", text: appCol.selectedItems.length > 1 ? `Delete (${appCol.selectedItems.length})` : "Delete" }]}
                    onItemClick={({ detail }) => { if (detail.id === "delete") setDeleteModal(appCol.selectedItems); }}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => setCreateMode("app")}>Create application</Button>
                </SpaceBetween>
              }
            >
              <SpaceBetween direction="horizontal" size="xs"><ServiceIcon id="codedeploy" size="sm" /><span>CodeDeploy Applications</span></SpaceBetween>
            </Header>
          }
        />
      ) : (
        <Table
          {...depCol.tableProps}
          header={
            <Header
              variant="awsui-h1-sticky"
              counter={depCol.headerCounter}
              info={<AwsInfoLink service="codedeploy" view="deployments" ariaLabel="CodeDeploy deployments info" />}
              description="Monitor AppSpec lifecycle events, diagnostics, and deployment rollbacks."
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh" onClick={() => void depsQ.refetch()} />
                  <Button disabled={!selectedDep?.deploymentId} onClick={() => selectedDep?.deploymentId && void handleStopDep(selectedDep.deploymentId)}>Stop deployment</Button>
                  <Button variant="primary" onClick={() => { setDepApp(apps[0]?.applicationName || ""); setCreateMode("dep"); }}>Create deployment</Button>
                </SpaceBetween>
              }
            >
              <SpaceBetween direction="horizontal" size="xs"><ServiceIcon id="codedeploy" size="sm" /><span>CodeDeploy Deployments</span></SpaceBetween>
            </Header>
          }
        />
      )}

      {deleteModal !== null && (
        <AwsConfirmDeleteModal
          visible
          title={deleteModal.length === 1 ? "Delete CodeDeploy application" : "Delete CodeDeploy applications"}
          resourceType="application"
          resourceNames={deleteModal.map((a) => a.applicationName || "")}
          loading={busy}
          onDismiss={() => setDeleteModal(null)}
          onConfirm={async () => {
            setBusy(true);
            try {
              for (const r of deleteModal) {
                await awsJson("codedeploy", "CodeDeploy_20141006", "DeleteApplication", { applicationName: r.applicationName }, "1.1", activeRegion);
              }
              notifySuccess(`Deleted ${deleteModal.length} CodeDeploy application(s)`);
              appCol.setSelectedItems([]);
              setDeleteModal(null);
              await qc.invalidateQueries({ queryKey: ["codedeploy"] });
            } catch (e) {
              notifyError("Delete application failed", errMsg(e));
            } finally {
              setBusy(false);
            }
          }}
        />
      )}
    </SpaceBetween>
  );
}
