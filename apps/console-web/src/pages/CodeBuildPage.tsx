import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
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
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

function buildStatusType(status?: string): "success" | "error" | "in-progress" | "pending" {
  if (status === "SUCCEEDED") return "success";
  if (status === "FAILED" || status === "FAULT" || status === "STOPPED" || status === "TIMED_OUT") return "error";
  if (status === "IN_PROGRESS") return "in-progress";
  return "pending";
}

export function CodeBuildPage() {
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

  const projCol = useResourceCollection({
    items: projects,
    filterText: (p) => `${p.name} ${p.source?.type ?? ""} ${p.environment?.image ?? ""}`,
    resetKey: `${activeRegion}-${view}`,
  });
  const bldCol = useResourceCollection({
    items: builds,
    filterText: (b) => `${b.id} ${b.projectName ?? ""} ${b.buildStatus ?? ""}`,
    resetKey: `${activeRegion}-${view}`,
  });

  const [selectedProjName, setSelectedProjName] = useState<string | null>(null);
  const [selectedBuildId, setSelectedBuildId] = useState<string | null>(null);
  const [panelOpenNonce, setPanelOpenNonce] = useState(0);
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
  const selectedProject: CodeBuildProject | undefined =
    view === "projects" && selectedProjName ? projects.find((p) => p.name === selectedProjName) : undefined;
  const selectedBuild: CodeBuildBuild | undefined =
    view === "builds" && selectedBuildId ? builds.find((b) => b.id === selectedBuildId) : undefined;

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
                { label: "ARN", value: selectedProject.arn || "—" },
                { label: "Service role", value: selectedProject.serviceRole || "—" },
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
          </SpaceBetween>
        ),
      });
    } else {
      clearSplitPanel();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedProjName, selectedBuildId, projects, builds, panelOpenNonce, busy, activeRegion, view]);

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

  const handleDeleteProject = async (name: string) => {
    setBusy(true);
    try {
      await awsJson("codebuild", "CodeBuild_20161006", "DeleteProject", { name }, "1.1", activeRegion);
      notifySuccess(`Deleted build project ${name}`);
      if (selectedProjName === name) setSelectedProjName(null);
      await refresh();
    } catch (e) {
      notifyError("DeleteProject failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const errors = Object.entries(q.data?.errors ?? {});

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="Build projects, buildspecs, and execution history"
        actions={<Button iconName="refresh" onClick={() => refresh()}>Refresh</Button>}
      >
        <span style={{ display: "inline-flex", alignItems: "center", gap: 10 }}>
          <ServiceIcon id="codebuild" size="md" />
          AWS CodeBuild
        </span>
      </Header>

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
          loading={q.isLoading}
          items={projCol.pageItems}
          filter={projCol.filterControl()} pagination={projCol.paginationControl()} preferences={projCol.preferencesControl()}
          selectionType="single"
          selectedItems={selectedProject ? [selectedProject] : []}
          onSelectionChange={({ detail }) => {
            const p = detail.selectedItems[0];
            setSelectedProjName(p?.name ?? null);
            if (p) setPanelOpenNonce((n) => n + 1);
          }}
          header={
            <Header
              counter={`(${projects.length})`}
              actions={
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
              }
            >
              Build projects
            </Header>
          }
          columnDefinitions={[
            {
              id: "name",
              header: "Name",
              cell: (p) => (
                <Link
                  href={`#codebuild/projects/${encodeURIComponent(p.name)}`}
                  onFollow={(e) => {
                    e.preventDefault();
                    setSelectedProjName(p.name);
                    setPanelOpenNonce((n) => n + 1);
                  }}
                >
                  <ResourceLabel type="build-project" name={p.name} />
                </Link>
              ),
            },
            { id: "source", header: "Source", cell: (p) => p.source?.type || "—" },
            { id: "env", header: "Environment", cell: (p) => p.environment?.image || "—" },
            { id: "role", header: "Service role", cell: (p) => p.serviceRole || "—" },
            {
              id: "actions",
              header: "Actions",
              cell: (p) => (
                <SpaceBetween direction="horizontal" size="xs">
                  <Button variant="inline-link" disabled={busy} onClick={() => handleStartBuild(p.name)}>
                    Start build
                  </Button>
                  <Button variant="inline-link" disabled={busy} onClick={() => handleDeleteProject(p.name)}>
                    Delete
                  </Button>
                </SpaceBetween>
              ),
            },
          ]}
          empty={<Box color="text-body-secondary">No CodeBuild projects found.</Box>}
        />
      )}

      {view === "builds" && (
        <Table
          loading={q.isLoading}
          items={bldCol.pageItems}
          filter={bldCol.filterControl()} pagination={bldCol.paginationControl()} preferences={bldCol.preferencesControl()}
          selectionType="single"
          selectedItems={selectedBuild ? [selectedBuild] : []}
          onSelectionChange={({ detail }) => {
            const b = detail.selectedItems[0];
            setSelectedBuildId(b?.id ?? null);
            if (b) setPanelOpenNonce((n) => n + 1);
          }}
          header={<Header counter={`(${builds.length})`}>Build history</Header>}
          columnDefinitions={[
            {
              id: "id",
              header: "Build ID",
              cell: (b) => (
                <Link
                  href={`#codebuild/builds/${encodeURIComponent(b.id)}`}
                  onFollow={(e) => {
                    e.preventDefault();
                    setSelectedBuildId(b.id);
                    setPanelOpenNonce((n) => n + 1);
                  }}
                >
                  <ResourceLabel type="build-project" name={b.id} />
                </Link>
              ),
            },
            { id: "project", header: "Project", cell: (b) => b.projectName || "—" },
            {
              id: "status",
              header: "Status",
              cell: (b) => (
                <StatusIndicator type={buildStatusType(b.buildStatus)}>
                  {b.buildStatus || "IN_PROGRESS"}
                </StatusIndicator>
              ),
            },
            { id: "phase", header: "Phase", cell: (b) => b.currentPhase || "—" },
          ]}
          empty={<Box color="text-body-secondary">No builds recorded yet.</Box>}
        />
      )}

      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header="Create build project"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setCreateOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} disabled={!projName.trim() || !roleArn} onClick={handleCreate}>
                Create build project
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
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
              <Textarea value={buildspec} onChange={({ detail }) => setBuildspec(detail.value)} rows={6} />
            </FormField>
          ) : (
            <FormField label="Source location">
              <Input value={sourceLoc} onChange={({ detail }) => setSourceLoc(detail.value)} placeholder="https://git-codecommit.us-east-1.amazonaws.com/v1/repos/app-repo" />
            </FormField>
          )}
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
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
