import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

const COMPUTE_PLATFORMS = [
  { label: "Server (EC2 / On-premises)", value: "Server" },
  { label: "AWS Lambda", value: "Lambda" },
  { label: "Amazon ECS", value: "ECS" },
];

export function CodeDeployPage() {
  const { route, activeRegion } = useConsole();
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

  const apps = (appsQ.data?.applications ?? []).map((name) => ({ name }));
  const deployments = (depsQ.data?.deployments ?? []).map((id) => ({ id }));
  const appCol = useResourceCollection({ items: apps, filterText: (a) => a.name, resetKey: activeRegion });
  const depCol = useResourceCollection({ items: deployments, filterText: (d) => d.id, resetKey: activeRegion });

  const [createOpen, setCreateOpen] = useState(false);
  const [appName, setAppName] = useState("");
  const [platform, setPlatform] = useState("Server");
  const [busy, setBusy] = useState(false);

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

  const handleDelete = async (name: string) => {
    setBusy(true);
    try {
      await awsJson("codedeploy", "CodeDeploy_20141006", "DeleteApplication", { applicationName: name }, "1.1", activeRegion);
      notifySuccess(`Deleted CodeDeploy application ${name}`);
      qc.invalidateQueries({ queryKey: ["codedeploy"] });
    } catch (e) {
      notifyError("Delete application failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const activeErr = view === "applications" ? appsQ.error : depsQ.error;

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="Automate application deployments to EC2, Lambda, and ECS."
        actions={
          view === "applications" ? (
            <Button variant="primary" onClick={() => setCreateOpen(true)}>Create application</Button>
          ) : (
            <Button iconName="refresh" onClick={() => void depsQ.refetch()}>Refresh</Button>
          )
        }
      >
        <SpaceBetween direction="horizontal" size="xs">
          <ServiceIcon id="codedeploy" size="sm" />
          <span>{view === "applications" ? "CodeDeploy Applications" : "CodeDeploy Deployments"}</span>
        </SpaceBetween>
      </Header>

      {activeErr && <AccessDeniedAlert error={activeErr} />}

      {view === "applications" ? (
        <Table
          loading={appsQ.isLoading}
          items={appCol.pageItems}
          trackBy="name"
          filter={appCol.filterControl("Filter applications")}
          pagination={appCol.paginationControl()}
          preferences={appCol.preferencesControl()}
          empty={<Box textAlign="center" color="text-body-secondary">No CodeDeploy applications found.</Box>}
          columnDefinitions={[
            { id: "name", header: "Application name", cell: (a) => a.name },
            {
              id: "actions",
              header: "Actions",
              cell: (a) => (
                <Button disabled={busy} onClick={() => void handleDelete(a.name)}>Delete</Button>
              ),
            },
          ]}
        />
      ) : (
        <Table
          loading={depsQ.isLoading}
          items={depCol.pageItems}
          trackBy="id"
          filter={depCol.filterControl("Filter deployments")}
          pagination={depCol.paginationControl()}
          preferences={depCol.preferencesControl()}
          empty={<Box textAlign="center" color="text-body-secondary">No deployments found.</Box>}
          columnDefinitions={[{ id: "id", header: "Deployment ID", cell: (d) => d.id }]}
        />
      )}

      {createOpen && (
        <Modal
          visible
          onDismiss={() => setCreateOpen(false)}
          header="Create CodeDeploy application"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="link" onClick={() => setCreateOpen(false)}>Cancel</Button>
                <Button variant="primary" loading={busy} disabled={!appName.trim()} onClick={() => void handleCreate()}>Create</Button>
              </SpaceBetween>
            </Box>
          }
        >
          <SpaceBetween size="m">
            <FormField label="Application name">
              <Input value={appName} onChange={({ detail }) => setAppName(detail.value)} placeholder="web-app" />
            </FormField>
            <FormField label="Compute platform">
              <Select
                selectedOption={COMPUTE_PLATFORMS.find((p) => p.value === platform) ?? COMPUTE_PLATFORMS[0]}
                onChange={({ detail }) => setPlatform(detail.selectedOption.value || "Server")}
                options={COMPUTE_PLATFORMS}
              />
            </FormField>
          </SpaceBetween>
        </Modal>
      )}
    </SpaceBetween>
  );
}
