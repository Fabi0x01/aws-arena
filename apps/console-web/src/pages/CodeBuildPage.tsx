import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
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
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import {
  apiGet,
  fetchCodeBuildOverview,
  type CodeBuildBuild,
  type CodeBuildProject,
} from "../api";
import { awsJson } from "../awsClient";
import { useAwsCollection, type AwsColumnDef } from "../components/AwsCollection";
import { ResourceLabel } from "../components/ResourceTable";
import { AwsConfirmDeleteModal } from "../components/aws/AwsConfirmDeleteModal";
import { AwsCopyableValue } from "../components/aws/AwsCopyableValue";
import { AwsCreatePage } from "../components/aws/AwsCreatePage";
import { AwsInfoLink } from "../components/aws/AwsInfoLink";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

function buildStatusType(status?: string): "success" | "error" | "in-progress" | "pending" {
  if (status === "SUCCEEDED") return "success";
  if (status === "FAILED" || status === "FAULT" || status === "STOPPED" || status === "TIMED_OUT") return "error";
  if (status === "IN_PROGRESS") return "in-progress";
  return "pending";
}

export function CodeBuildPage() {
  useLayoutContentType("table");
  const { route, activeRegion, setSplitPanel, clearSplitPanel, splitPanelOpen } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "builds" ? "builds" : "projects";

  const q = useQuery({
    queryKey: ["codebuild-overview", activeRegion],
    queryFn: () => fetchCodeBuildOverview(activeRegion),
  });
  const iamQ = useQuery({
    queryKey: ["iam-roles"],
    queryFn: () => apiGet<{ roles?: Array<{ arn: string; name: string }> }>("/api/console/iam/overview"),
  });

  const projects = q.data?.projects ?? [];
  const builds = q.data?.builds ?? [];
  const roles = iamQ.data?.roles ?? [];

  const [selectedProjName, setSelectedProjName] = useState<string | null>(null);
  const [selectedBuildId, setSelectedBuildId] = useState<string | null>(null);
  const [panelOpenNonce, setPanelOpenNonce] = useState(0);
  const [deleteModal, setDeleteModal] = useState<CodeBuildProject[] | null>(null);
  const splitOpenRef = useRef(splitPanelOpen);
  splitOpenRef.current = splitPanelOpen;

  const [createOpen, setCreateOpen] = useState(false);
  const [projName, setProjName] = useState("");
  const [sourceType, setSourceType] = useState("NO_SOURCE");
  const [sourceLoc, setSourceLoc] = useState("");
  const [buildspec, setBuildspec] = useState("version: 0.2\nphases:\n  build:\n    commands:\n      - echo Hello AWS Arena\n");
  const [image, setImage] = useState("aws/codebuild/standard:7.0");
  const [compute, setCompute] = useState("BUILD_GENERAL1_SMALL");
  const [roleArn, setRoleArn] = useState("");
  const [busy, setBusy] = useState(false);

  const refresh = () => qc.invalidateQueries({ queryKey: ["codebuild-overview"] });

  const projColumns = useMemo<AwsColumnDef<CodeBuildProject>[]>(
    () => [
      {
        id: "name",
        header: "Name",
        alwaysVisible: true,
        sortValue: (p) => p.name,
        cell: (p) => (
          <Link
            href={`#codebuild/projects/${encodeURIComponent(p.name)}`}
            onFollow={(e) => {
              e.preventDefault();
              setSelectedProjName(p.name);
              projCol.setSelectedItems([p]);
              setPanelOpenNonce((n) => n + 1);
            }}
          >
            <ResourceLabel type="build-project" name={p.name} />
          </Link>
        ),
      },
      {
        id: "source",
        header: "Source",
        sortValue: (p) => p.source?.type || "",
        cell: (p) => p.source?.type || "—",
      },
      {
        id: "env",
        header: "Environment",
        sortValue: (p) => p.environment?.image || "",
        cell: (p) => p.environment?.image || "—",
      },
      {
        id: "role",
        header: "Service role",
        sortValue: (p) => p.serviceRole || "",
        cell: (p) =>
          p.serviceRole ? <AwsCopyableValue value={p.serviceRole} copyLabel="Service role ARN" /> : "—",
      },
      {
        id: "actions",
        header: "Actions",
        cell: (p) => (
          <Button variant="inline-link" disabled={busy} onClick={() => handleStartBuild(p.name)}>
            Start build
          </Button>
        ),
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [busy],
  );

  const bldColumns = useMemo<AwsColumnDef<CodeBuildBuild>[]>(
    () => [
      {
        id: "id",
        header: "Build ID",
        alwaysVisible: true,
        sortValue: (b) => b.id,
        cell: (b) => (
          <AwsCopyableValue
            value={b.id}
            copyLabel="Build ID"
            href={`#codebuild/builds/${encodeURIComponent(b.id)}`}
            onFollow={() => {
              setSelectedBuildId(b.id);
              bldCol.setSelectedItems([b]);
              setPanelOpenNonce((n) => n + 1);
            }}
          >
            <ResourceLabel type="build-project" name={b.id} />
          </AwsCopyableValue>
        ),
      },
      {
        id: "project",
        header: "Project",
        sortValue: (b) => b.projectName || "",
        cell: (b) => b.projectName || "—",
      },
      {
        id: "status",
        header: "Status",
        sortValue: (b) => b.buildStatus || "",
        cell: (b) => (
          <StatusIndicator type={buildStatusType(b.buildStatus)}>
            {b.buildStatus || "IN_PROGRESS"}
          </StatusIndicator>
        ),
      },
      {
        id: "phase",
        header: "Phase",
        sortValue: (b) => b.currentPhase || "",
        cell: (b) => b.currentPhase || "—",
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [],
  );

  const projCol = useAwsCollection<CodeBuildProject>({
    items: projects,
    columnDefinitions: projColumns,
    trackBy: "name",
    storageKey: "codebuild.projects",
    selectionType: "multi",
    filterMode: "property",
    stickyHeader: false,
    filteringPlaceholder: "Filter build projects",
    defaultSortingColumnId: "name",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (p) => p.name },
      { key: "source", propertyLabel: "Source", getValue: (p) => p.source?.type },
      { key: "env", propertyLabel: "Environment", getValue: (p) => p.environment?.image },
      { key: "role", propertyLabel: "Service role", getValue: (p) => p.serviceRole },
    ],
    emptyTitle: "No build projects",
    emptySubtitle: "No CodeBuild projects found.",
    resetKey: `${activeRegion}-${view}`,
    loading: q.isLoading,
    tableLabel: "CodeBuild projects",
  });

  const bldCol = useAwsCollection<CodeBuildBuild>({
    items: builds,
    columnDefinitions: bldColumns,
    trackBy: "id",
    storageKey: "codebuild.builds",
    selectionType: "single",
    filterMode: "property",
    stickyHeader: false,
    filteringPlaceholder: "Filter builds",
    defaultSortingColumnId: "id",
    filteringProperties: [
      { key: "id", propertyLabel: "Build ID", getValue: (b) => b.id },
      { key: "project", propertyLabel: "Project", getValue: (b) => b.projectName },
      { key: "status", propertyLabel: "Status", getValue: (b) => b.buildStatus },
      { key: "phase", propertyLabel: "Phase", getValue: (b) => b.currentPhase },
    ],
    emptyTitle: "No builds",
    emptySubtitle: "No builds recorded yet.",
    resetKey: `${activeRegion}-${view}`,
    loading: q.isLoading,
    tableLabel: "CodeBuild history",
  });
  const selectedProject: CodeBuildProject | undefined =
    view === "projects" && selectedProjName ? projects.find((p) => p.name === selectedProjName) : undefined;
  const selectedBuild: CodeBuildBuild | undefined =
    view === "builds" && selectedBuildId ? builds.find((b) => b.id === selectedBuildId) : undefined;
  const logGroup = selectedBuild?.logs?.groupName;
  const logStream = selectedBuild?.logs?.streamName;
  const logsQ = useQuery({
    queryKey: ["codebuild-logs", activeRegion, logGroup, logStream],
    queryFn: () =>
      awsJson<{ events?: Array<{ timestamp?: number; message?: string }> }>(
        "logs",
        "Logs_20140328",
        "GetLogEvents",
        { logGroupName: logGroup, logStreamName: logStream, startFromHead: true, limit: 200 },
        "1.1",
        activeRegion,
      ),
    enabled: Boolean(selectedBuild && logGroup && logStream),
    refetchInterval: selectedBuild?.buildStatus === "IN_PROGRESS" ? 3000 : false,
  });

  const handleStopBuild = async (id: string) => {
    setBusy(true);
    try {
      await awsJson("codebuild", "CodeBuild_20161006", "StopBuild", { id }, "1.1", activeRegion);
      notifySuccess(`Stopped build ${id}`);
      await refresh();
    } catch (e) {
      notifyError("Stop build failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (selectedProject) {
      setSplitPanel({
        header: selectedProject.name,
        open: splitOpenRef.current || panelOpenNonce > 0,
        content: (
          <SpaceBetween size="m">
            <KeyValuePairs
              columns={2}
              items={[
                { label: "ARN", value: selectedProject.arn ? <AwsCopyableValue value={selectedProject.arn} copyLabel="ARN" /> : "—" },
                { label: "Service role", value: selectedProject.serviceRole ? <AwsCopyableValue value={selectedProject.serviceRole} copyLabel="Service role ARN" /> : "—" },
                { label: "Source", value: `${selectedProject.source?.type || "—"} ${selectedProject.source?.location || ""}` },
                { label: "Environment", value: `${selectedProject.environment?.image || "—"} (${selectedProject.environment?.computeType || "—"})` },
              ]}
            />
            {selectedProject.source?.buildspec && (
              <Box variant="code">
                <pre style={{ margin: 0, whiteSpace: "pre-wrap" }}>{selectedProject.source.buildspec}</pre>
              </Box>
            )}
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="primary" disabled={busy} onClick={() => handleStartBuild(selectedProject.name)}>
                Start build
              </Button>
              <Button disabled={busy} onClick={() => handleDeleteProject(selectedProject.name)}>
                Delete project
              </Button>
            </SpaceBetween>
          </SpaceBetween>
        ),
      });
    } else if (selectedBuild) {
      const phases = selectedBuild.phases ?? [];
      setSplitPanel({
        header: selectedBuild.id,
        open: splitOpenRef.current || panelOpenNonce > 0,
        content: (
          <SpaceBetween size="m">
            <KeyValuePairs
              columns={3}
              items={[
                { label: "Project", value: selectedBuild.projectName || "—" },
                {
                  label: "Status",
                  value: (
                    <StatusIndicator type={buildStatusType(selectedBuild.buildStatus)}>
                      {selectedBuild.buildStatus || "IN_PROGRESS"}
                    </StatusIndicator>
                  ),
                },
                { label: "Current phase", value: selectedBuild.currentPhase || "—" },
              ]}
            />
            {selectedBuild.buildStatus === "IN_PROGRESS" && (
              <Button disabled={busy} onClick={() => void handleStopBuild(selectedBuild.id)}>
                Stop build
              </Button>
            )}
            <Table
              variant="embedded"
              header={<Header counter={`(${phases.length})`}>Build phases</Header>}
              items={phases}
              columnDefinitions={[
                { id: "phase", header: "Phase", cell: (p) => p.phaseType || "—" },
                {
                  id: "status",
                  header: "Status",
                  cell: (p) => (
                    <StatusIndicator type={buildStatusType(p.phaseStatus)}>
                      {p.phaseStatus || "PENDING"}
                    </StatusIndicator>
                  ),
                },
                { id: "dur", header: "Duration (s)", cell: (p) => p.durationInSeconds ?? 0 },
              ]}
              empty={<Box color="text-body-secondary">No phases reported yet.</Box>}
            />
            <Container header={<Header variant="h3" actions={<Button iconName="refresh" onClick={() => void logsQ.refetch()} ariaLabel="Refresh logs" />}>Build logs</Header>}>
              {(logsQ.data?.events ?? []).length > 0 ? (
                <Box variant="code">
                  <pre style={{ margin: 0, maxHeight: 260, overflow: "auto", whiteSpace: "pre-wrap" }}>
                    {(logsQ.data?.events ?? []).map((ev) => ev.message || "").join("\n")}
                  </pre>
                </Box>
              ) : (
                <Box color="text-body-secondary">{logsQ.isLoading ? "Loading logs..." : "No CloudWatch log events recorded for this build yet."}</Box>
              )}
            </Container>
          </SpaceBetween>
        ),
      });
    } else {
      clearSplitPanel();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedProjName, selectedBuildId, projects, builds, panelOpenNonce, busy, activeRegion, view, logsQ.data, logsQ.isLoading]);

  const handleCreate = async () => {
    setBusy(true);
    try {
      const source: Record<string, string> = { type: sourceType };
      if (sourceType === "NO_SOURCE") source.buildspec = buildspec;
      else if (sourceLoc.trim()) source.location = sourceLoc.trim();
      await awsJson("codebuild", "CodeBuild_20161006", "CreateProject", {
        name: projName.trim(),
        source,
        artifacts: { type: "NO_ARTIFACTS" },
        environment: { type: "LINUX_CONTAINER", image, computeType: compute },
        serviceRole: roleArn,
      }, "1.1", activeRegion);
      notifySuccess(`Created build project ${projName.trim()}`);
      setCreateOpen(false);
      await refresh();
    } catch (e) {
      notifyError("CreateProject failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleStartBuild = async (name: string) => {
    setBusy(true);
    try {
      const res = await awsJson<{ build?: { id?: string } }>("codebuild", "CodeBuild_20161006", "StartBuild", {
        projectName: name,
      }, "1.1", activeRegion);
      notifySuccess(`Started build ${res.build?.id || ""}`);
      await refresh();
    } catch (e) {
      notifyError("StartBuild failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleDeleteProjects = async (targets: CodeBuildProject[]) => {
    setBusy(true);
    try {
      for (const p of targets) {
        await awsJson("codebuild", "CodeBuild_20161006", "DeleteProject", { name: p.name }, "1.1", activeRegion);
        if (selectedProjName === p.name) setSelectedProjName(null);
      }
      notifySuccess(`Deleted ${targets.length} build project(s)`);
      projCol.setSelectedItems([]);
      setDeleteModal(null);
      await refresh();
    } catch (e) {
      notifyError("DeleteProject failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleDeleteProject = async (name: string) => {
    const target = projects.find((p) => p.name === name);
    setDeleteModal(target ? [target] : [{ name }]);
  };

  const errors = Object.entries(q.data?.errors ?? {});

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create build project"
        description="Configure source, build environment, and service role for AWS CodeBuild."
        service="codebuild"
        view="projects"
        iconId="codebuild"
        submitLabel="Create build project"
        loading={busy}
        submitDisabled={!projName.trim() || !roleArn}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreate()}
      >
        <Container header={<Header variant="h2">Project configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="Project name">
              <Input value={projName} onChange={({ detail }) => setProjName(detail.value)} placeholder="app-build" />
            </FormField>
            <FormField label="Service role">
              <Select
                selectedOption={roleArn ? { value: roleArn, label: roleArn } : null}
                onChange={({ detail }) => setRoleArn(detail.selectedOption.value || "")}
                options={roles.map((r) => ({ value: r.arn, label: `${r.name} (${r.arn})` }))}
                placeholder="Select IAM role"
              />
            </FormField>
          </SpaceBetween>
        </Container>
        <Container header={<Header variant="h2">Source &amp; buildspec</Header>}>
          <SpaceBetween size="m">
            <FormField label="Source provider">
              <Select
                selectedOption={{ value: sourceType, label: sourceType }}
                onChange={({ detail }) => setSourceType(detail.selectedOption.value || "NO_SOURCE")}
                options={[
                  { value: "NO_SOURCE", label: "NO_SOURCE (inline buildspec)" },
                  { value: "CODECOMMIT", label: "CODECOMMIT" },
                  { value: "S3", label: "S3" },
                ]}
              />
            </FormField>
            {sourceType === "NO_SOURCE" ? (
              <FormField label="Buildspec YAML">
                <Textarea value={buildspec} onChange={({ detail }) => setBuildspec(detail.value)} rows={8} className="aws-code-editor" />
              </FormField>
            ) : (
              <FormField label="Source location">
                <Input value={sourceLoc} onChange={({ detail }) => setSourceLoc(detail.value)} placeholder="https://git-codecommit.us-east-1.amazonaws.com/v1/repos/app-repo" />
              </FormField>
            )}
          </SpaceBetween>
        </Container>
        <Container header={<Header variant="h2">Environment</Header>}>
          <ColumnLayout columns={2}>
            <FormField label="Environment image">
              <Input value={image} onChange={({ detail }) => setImage(detail.value)} />
            </FormField>
            <FormField label="Compute type">
              <Select
                selectedOption={{ value: compute, label: compute }}
                onChange={({ detail }) => setCompute(detail.selectedOption.value || "BUILD_GENERAL1_SMALL")}
                options={[
                  { value: "BUILD_GENERAL1_SMALL", label: "BUILD_GENERAL1_SMALL" },
                  { value: "BUILD_GENERAL1_MEDIUM", label: "BUILD_GENERAL1_MEDIUM" },
                  { value: "BUILD_GENERAL1_LARGE", label: "BUILD_GENERAL1_LARGE" },
                ]}
              />
            </FormField>
          </ColumnLayout>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {q.data?.truncated && <Alert type="warning">Results were truncated (max 25 projects/builds).</Alert>}
      {errors.length > 0 && (
        <Alert type="warning" header="Some CodeBuild API calls returned errors">
          {errors.map(([k, v]) => (
            <div key={k}>
              <strong>{k}:</strong> {v}
            </div>
          ))}
        </Alert>
      )}

      {view === "projects" && (
        <Table
          {...projCol.tableProps}
          onSelectionChange={(e) => {
            projCol.tableProps.onSelectionChange?.(e);
            const sel = e.detail.selectedItems;
            if (sel.length === 1) {
              setSelectedProjName(sel[0].name);
              setPanelOpenNonce((n) => n + 1);
            } else {
              setSelectedProjName(null);
            }
          }}
          header={
            <Header
              variant="awsui-h1-sticky"
              counter={projCol.headerCounter}
              info={<AwsInfoLink service="codebuild" view="projects" ariaLabel="CodeBuild projects info" />}
              description="Build projects, buildspecs, and execution history"
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh" onClick={() => refresh()} />
                  <ButtonDropdown
                    disabled={projCol.selectedItems.length === 0 || busy}
                    items={[
                      { id: "start", text: "Start build", disabled: projCol.selectedItems.length !== 1 },
                      {
                        id: "delete",
                        text: projCol.selectedItems.length > 1 ? `Delete (${projCol.selectedItems.length})` : "Delete",
                      },
                    ]}
                    onItemClick={({ detail }) => {
                      if (detail.id === "start" && projCol.selectedItems[0]) void handleStartBuild(projCol.selectedItems[0].name);
                      if (detail.id === "delete") setDeleteModal(projCol.selectedItems);
                    }}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button
                    variant="primary"
                    onClick={() => {
                      setProjName("");
                      setSourceType("NO_SOURCE");
                      setSourceLoc("");
                      setBuildspec("version: 0.2\nphases:\n  build:\n    commands:\n      - echo Hello AWS Arena\n");
                      setImage("aws/codebuild/standard:7.0");
                      setCompute("BUILD_GENERAL1_SMALL");
                      setRoleArn(roles[0]?.arn ?? "");
                      setCreateOpen(true);
                    }}
                  >
                    Create build project
                  </Button>
                </SpaceBetween>
              }
            >
              <span style={{ display: "inline-flex", alignItems: "center", gap: 10 }}>
                <ServiceIcon id="codebuild" size="md" />
                AWS CodeBuild
              </span>
            </Header>
          }
        />
      )}

      {view === "builds" && (
        <Table
          {...bldCol.tableProps}
          onSelectionChange={(e) => {
            bldCol.tableProps.onSelectionChange?.(e);
            const b = e.detail.selectedItems[0];
            setSelectedBuildId(b?.id ?? null);
            if (b) setPanelOpenNonce((n) => n + 1);
          }}
          header={
            <Header
              variant="awsui-h1-sticky"
              counter={bldCol.headerCounter}
              info={<AwsInfoLink service="codebuild" view="builds" ariaLabel="CodeBuild builds info" />}
              description="Build projects, buildspecs, and execution history"
              actions={<Button iconName="refresh" ariaLabel="Refresh" onClick={() => refresh()} />}
            >
              <span style={{ display: "inline-flex", alignItems: "center", gap: 10 }}>
                <ServiceIcon id="codebuild" size="md" />
                AWS CodeBuild — Build history
              </span>
            </Header>
          }
        />
      )}

      {deleteModal !== null && (
        <AwsConfirmDeleteModal
          visible
          title={deleteModal.length === 1 ? "Delete build project" : "Delete build projects"}
          resourceType="build project"
          resourceNames={deleteModal.map((p) => p.name)}
          loading={busy}
          onDismiss={() => setDeleteModal(null)}
          onConfirm={() => void handleDeleteProjects(deleteModal)}
        />
      )}

    </SpaceBetween>
  );
}
