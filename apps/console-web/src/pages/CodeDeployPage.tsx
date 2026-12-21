import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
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

const COMPUTE_PLATFORMS = [
  { label: "Server (EC2 / On-premises)", value: "Server" },
  { label: "AWS Lambda", value: "Lambda" },
  { label: "Amazon ECS", value: "ECS" },
];

interface CodeDeployAppRow {
  name: string;
}

interface CodeDeployDeploymentRow {
  id: string;
}

export function CodeDeployPage() {
  useLayoutContentType("table");
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "deployments" ? "deployments" : "applications";

  const appsQ = useQuery({
    queryKey: ["codedeploy", "apps", activeRegion],
    queryFn: () => awsJson<{ applications?: string[] }>("codedeploy", "CodeDeploy_20141006", "ListApplications", {}, "1.1", activeRegion),
    enabled: view === "applications",
  });
  const depsQ = useQuery({
    queryKey: ["codedeploy", "deployments", activeRegion],
    queryFn: () => awsJson<{ deployments?: string[] }>("codedeploy", "CodeDeploy_20141006", "ListDeployments", {}, "1.1", activeRegion),
    enabled: view === "deployments",
  });

  const apps = useMemo<CodeDeployAppRow[]>(
    () => (appsQ.data?.applications ?? []).map((name) => ({ name })),
    [appsQ.data?.applications],
  );
  const deployments = useMemo<CodeDeployDeploymentRow[]>(
    () => (depsQ.data?.deployments ?? []).map((id) => ({ id })),
    [depsQ.data?.deployments],
  );

  const [createOpen, setCreateOpen] = useState(false);
  const [appName, setAppName] = useState("");
  const [platform, setPlatform] = useState("Server");
  const [deleteModal, setDeleteModal] = useState<CodeDeployAppRow[] | null>(null);
  const [busy, setBusy] = useState(false);

  const appColumns = useMemo<AwsColumnDef<CodeDeployAppRow>[]>(
    () => [
      {
        id: "name",
        header: "Application name",
        alwaysVisible: true,
        sortValue: (a) => a.name,
        cell: (a) => (
          <AwsCopyableValue
            value={a.name}
            copyLabel="Application name"
            monospace={false}
            onFollow={() => appCol.setSelectedItems([a])}
          />
        ),
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [],
  );

  const depColumns = useMemo<AwsColumnDef<CodeDeployDeploymentRow>[]>(
    () => [
      {
        id: "id",
        header: "Deployment ID",
        alwaysVisible: true,
        sortValue: (d) => d.id,
        cell: (d) => (
          <AwsCopyableValue
            value={d.id}
            copyLabel="Deployment ID"
            onFollow={() => depCol.setSelectedItems([d])}
          />
        ),
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [],
  );

  const appCol = useAwsCollection<CodeDeployAppRow>({
    items: apps,
    columnDefinitions: appColumns,
    trackBy: "name",
    storageKey: "codedeploy.apps",
    selectionType: "multi",
    filterMode: "property",
    stickyHeader: false,
    filteringPlaceholder: "Filter applications",
    defaultSortingColumnId: "name",
    filteringProperties: [
      { key: "name", propertyLabel: "Application name", getValue: (a) => a.name },
    ],
    emptyTitle: "No applications",
    emptySubtitle: "No CodeDeploy applications found.",
    resetKey: `${activeRegion}-${view}`,
    loading: appsQ.isLoading,
    tableLabel: "CodeDeploy applications",
  });

  const depCol = useAwsCollection<CodeDeployDeploymentRow>({
    items: deployments,
    columnDefinitions: depColumns,
    trackBy: "id",
    storageKey: "codedeploy.deployments",
    selectionType: "multi",
    filterMode: "property",
    stickyHeader: false,
    filteringPlaceholder: "Filter deployments",
    defaultSortingColumnId: "id",
    filteringProperties: [
      { key: "id", propertyLabel: "Deployment ID", getValue: (d) => d.id },
    ],
    emptyTitle: "No deployments",
    emptySubtitle: "No deployments found.",
    resetKey: `${activeRegion}-${view}`,
    loading: depsQ.isLoading,
    tableLabel: "CodeDeploy deployments",
  });

  const selectedApp = view === "applications" && appCol.selectedItems.length === 1 ? appCol.selectedItems[0] : undefined;
  const selectedDep = view === "deployments" && depCol.selectedItems.length === 1 ? depCol.selectedItems[0] : undefined;

  useEffect(() => {
    if (selectedApp) {
      setSplitPanel({
        header: `Application: ${selectedApp.name}`,
        open: true,
        content: (
          <SpaceBetween size="m">
            <KeyValuePairs
              columns={2}
              items={[
                { label: "Application name", value: <AwsCopyableValue value={selectedApp.name} copyLabel="Application name" monospace={false} /> },
                { label: "Region", value: activeRegion },
              ]}
            />
            <Button disabled={busy} onClick={() => setDeleteModal([selectedApp])}>
              Delete application
            </Button>
          </SpaceBetween>
        ),
      });
    } else if (selectedDep) {
      setSplitPanel({
        header: `Deployment: ${selectedDep.id}`,
        open: true,
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Deployment ID", value: <AwsCopyableValue value={selectedDep.id} copyLabel="Deployment ID" /> },
              { label: "Region", value: activeRegion },
            ]}
          />
        ),
      });
    } else {
      clearSplitPanel();
    }
    return () => clearSplitPanel();
  }, [selectedApp, selectedDep, activeRegion, busy, setSplitPanel, clearSplitPanel]);

  const handleCreate = async () => {
    setBusy(true);
    try {
      await awsJson("codedeploy", "CodeDeploy_20141006", "CreateApplication", {
        applicationName: appName.trim(),
        computePlatform: platform,
      }, "1.1", activeRegion);
      notifySuccess(`Created CodeDeploy application ${appName.trim()}`);
      setCreateOpen(false);
      setAppName("");
      qc.invalidateQueries({ queryKey: ["codedeploy"] });
    } catch (e) {
      notifyError("Create application failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDeleteMany = async (rows: CodeDeployAppRow[]) => {
    setBusy(true);
    try {
      for (const r of rows) {
        await awsJson("codedeploy", "CodeDeploy_20141006", "DeleteApplication", { applicationName: r.name }, "1.1", activeRegion);
      }
      notifySuccess(`Deleted ${rows.length} CodeDeploy application(s)`);
      appCol.setSelectedItems([]);
      setDeleteModal(null);
      qc.invalidateQueries({ queryKey: ["codedeploy"] });
    } catch (e) {
      notifyError("Delete application failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const activeErr = view === "applications" ? appsQ.error : depsQ.error;

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create application"
        description="Configure an AWS CodeDeploy application and target compute platform."
        service="codedeploy"
        view="applications"
        iconId="codedeploy"
        submitLabel="Create"
        loading={busy}
        submitDisabled={!appName.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreate()}
      >
        <Container header={<Header variant="h2">Application configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="Application name">
              <Input value={appName} onChange={({ detail }) => setAppName(detail.value)} placeholder="web-app" />
            </FormField>
            <FormField label="Compute platform">
              <Tiles
                value={platform}
                onChange={({ detail }) => setPlatform(detail.value || "Server")}
                columns={3}
                items={[
                  { value: "Server", label: "EC2 / On-premises", description: "Deploy to server instances." },
                  { value: "Lambda", label: "AWS Lambda", description: "Blue/green or canary Lambda aliases." },
                  { value: "ECS", label: "Amazon ECS", description: "Blue/green ECS service deployments." },
                ]}
              />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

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
              description="Automate application deployments to EC2, Lambda, and ECS."
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh" onClick={() => void appsQ.refetch()} />
                  <ButtonDropdown
                    disabled={appCol.selectedItems.length === 0 || busy}
                    items={[
                      {
                        id: "delete",
                        text: appCol.selectedItems.length > 1 ? `Delete (${appCol.selectedItems.length})` : "Delete",
                      },
                    ]}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") setDeleteModal(appCol.selectedItems);
                    }}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => setCreateOpen(true)}>Create application</Button>
                </SpaceBetween>
              }
            >
              <SpaceBetween direction="horizontal" size="xs">
                <ServiceIcon id="codedeploy" size="sm" />
                <span>CodeDeploy Applications</span>
              </SpaceBetween>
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
              description="Automate application deployments to EC2, Lambda, and ECS."
              actions={
                <Button iconName="refresh" onClick={() => void depsQ.refetch()}>Refresh</Button>
              }
            >
              <SpaceBetween direction="horizontal" size="xs">
                <ServiceIcon id="codedeploy" size="sm" />
                <span>CodeDeploy Deployments</span>
              </SpaceBetween>
            </Header>
          }
        />
      )}

      {deleteModal !== null && (
        <AwsConfirmDeleteModal
          visible
          title={deleteModal.length === 1 ? "Delete CodeDeploy application" : "Delete CodeDeploy applications"}
          resourceType="application"
          resourceNames={deleteModal.map((a) => a.name)}
          loading={busy}
          onDismiss={() => setDeleteModal(null)}
          onConfirm={() => void handleDeleteMany(deleteModal)}
        />
      )}
    </SpaceBetween>
  );
}
