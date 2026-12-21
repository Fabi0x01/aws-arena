import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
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
import Wizard from "@cloudscape-design/components/wizard";
import {
  apiGet,
  fetchCodeBuildOverview,
  fetchCodePipelineOverview,
  type CodePipelineEntry,
} from "../api";
import { awsJson, extractXmlAll } from "../awsClient";
import { useAwsCollection, type AwsColumnDef } from "../components/AwsCollection";
import { ResourceLabel } from "../components/ResourceTable";
import { AwsConfirmDeleteModal } from "../components/aws/AwsConfirmDeleteModal";
import { AwsCopyableValue } from "../components/aws/AwsCopyableValue";
import { AwsInfoLink } from "../components/aws/AwsInfoLink";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

function pipeStatusType(s?: string): "success" | "error" | "in-progress" | "pending" {
  if (s === "Succeeded") return "success";
  if (s === "Failed" || s === "Stopped" || s === "Abandoned") return "error";
  if (s === "InProgress") return "in-progress";
  return "pending";
}

export function CodePipelinePage() {
  useLayoutContentType("table");
  const { activeRegion, setSplitPanel, clearSplitPanel, splitPanelOpen } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();

  const q = useQuery({
    queryKey: ["codepipeline-overview", activeRegion],
    queryFn: () => fetchCodePipelineOverview(activeRegion),
  });
  const iamQ = useQuery({
    queryKey: ["iam-roles"],
    queryFn: () => apiGet<{ roles?: Array<{ arn: string; name: string }> }>("/api/console/iam/overview"),
  });
  const s3Q = useQuery({
    queryKey: ["s3-buckets"],
    queryFn: () => apiGet<{ xml: string }>("/api/console/s3/buckets"),
  });
  const cbQ = useQuery({
    queryKey: ["codebuild-overview", activeRegion],
    queryFn: () => fetchCodeBuildOverview(activeRegion),
  });

  const pipelines = q.data?.pipelines ?? [];
  const roles = iamQ.data?.roles ?? [];
  const buckets = s3Q.data?.xml ? extractXmlAll(s3Q.data.xml, "Name") : [];
  const buildProjects = cbQ.data?.projects ?? [];

  const [selectedName, setSelectedName] = useState<string | null>(null);
  const [panelOpenNonce, setPanelOpenNonce] = useState(0);
  const [deleteModal, setDeleteModal] = useState<CodePipelineEntry[] | null>(null);
  const splitOpenRef = useRef(splitPanelOpen);
  splitOpenRef.current = splitPanelOpen;

  const [createOpen, setCreateOpen] = useState(false);
  const [pipeName, setPipeName] = useState("");
  const [roleArn, setRoleArn] = useState("");
  const [artifactBucket, setArtifactBucket] = useState("");
  const [sourceKey, setSourceKey] = useState("app.zip");
  const [buildProj, setBuildProj] = useState("");
  const [busy, setBusy] = useState(false);
  const [createStep, setCreateStep] = useState(0);

  const refresh = () => qc.invalidateQueries({ queryKey: ["codepipeline-overview"] });

  const pipelineColumns = useMemo<AwsColumnDef<CodePipelineEntry>[]>(
    () => [
      {
        id: "name",
        header: "Pipeline name",
        alwaysVisible: true,
        sortValue: (p) => p.summary.name,
        cell: (p) => (
          <Link
            href={`#codepipeline/pipelines/${encodeURIComponent(p.summary.name)}`}
            onFollow={(e) => {
              e.preventDefault();
              setSelectedName(p.summary.name);
              col.setSelectedItems([p]);
              setPanelOpenNonce((n) => n + 1);
            }}
          >
            <ResourceLabel type="pipeline" name={p.summary.name} />
          </Link>
        ),
      },
      {
        id: "stages",
        header: "Stages",
        sortValue: (p) => p.definition?.stages?.length ?? 0,
        cell: (p) => p.definition?.stages?.length ?? 0,
      },
      {
        id: "latest",
        header: "Latest execution",
        sortValue: (p) => p.executions?.[0]?.status || "",
        cell: (p) => {
          const ex = p.executions?.[0];
          if (!ex) return "Never run";
          return <StatusIndicator type={pipeStatusType(ex.status)}>{ex.status || "Unknown"}</StatusIndicator>;
        },
      },
      {
        id: "version",
        header: "Version",
        sortValue: (p) => p.summary.version ?? 1,
        cell: (p) => p.summary.version ?? 1,
      },
      {
        id: "actions",
        header: "Actions",
        cell: (p) => (
          <Button variant="inline-link" disabled={busy} onClick={() => handleRelease(p.summary.name)}>
            Release change
          </Button>
        ),
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [busy],
  );

  const col = useAwsCollection<CodePipelineEntry>({
    items: pipelines,
    columnDefinitions: pipelineColumns,
    trackBy: (p) => p.summary.name,
    storageKey: "codepipeline.pipelines",
    selectionType: "multi",
    filterMode: "property",
    stickyHeader: false,
    filteringPlaceholder: "Filter pipelines",
    defaultSortingColumnId: "name",
    filteringProperties: [
      { key: "name", propertyLabel: "Pipeline name", getValue: (p) => p.summary.name },
      { key: "latest", propertyLabel: "Latest execution", getValue: (p) => p.executions?.[0]?.status || "Never run" },
      { key: "stages", propertyLabel: "Stages", getValue: (p) => p.definition?.stages?.length ?? 0 },
      { key: "version", propertyLabel: "Version", getValue: (p) => p.summary.version ?? 1 },
    ],
    emptyTitle: "No pipelines",
    emptySubtitle: "No pipelines found.",
    resetKey: activeRegion,
    loading: q.isLoading,
    tableLabel: "CodePipeline pipelines",
  });
  const selected: CodePipelineEntry | undefined = selectedName
    ? pipelines.find((p) => p.summary.name === selectedName)
    : undefined;

  useEffect(() => {
    if (!selected) {
      clearSplitPanel();
      return;
    }
    const stageDefs = selected.definition?.stages ?? [];
    const stageStates = selected.state?.stageStates ?? [];
    const executions = selected.executions ?? [];

    setSplitPanel({
      header: selected.summary.name,
      open: splitOpenRef.current || panelOpenNonce > 0,
      content: (
        <SpaceBetween size="m">
          <SpaceBetween direction="horizontal" size="xs">
            <Button variant="primary" disabled={busy} onClick={() => handleRelease(selected.summary.name)}>
              Release change
            </Button>
            <Button disabled={busy} onClick={() => handleDelete(selected.summary.name)}>
              Delete pipeline
            </Button>
          </SpaceBetween>
          <Tabs
            tabs={[
              {
                id: "stages",
                label: "Stages",
                content: (
                  <SpaceBetween size="m">
                    <KeyValuePairs
                      columns={3}
                      items={[
                        { label: "Role ARN", value: selected.definition?.roleArn ? <AwsCopyableValue value={selected.definition.roleArn} copyLabel="Role ARN" /> : "—" },
                        { label: "Artifact bucket", value: selected.definition?.artifactStore?.location ? <AwsCopyableValue value={selected.definition.artifactStore.location} copyLabel="Artifact bucket" monospace={false} /> : "—" },
                        { label: "Version", value: String(selected.summary.version ?? 1) },
                      ]}
                    />
                    <div style={{ display: "flex", gap: 12, flexWrap: "wrap", alignItems: "stretch" }}>
                      {stageDefs.map((stg, idx) => {
                        const stState = stageStates.find((s) => s.stageName === stg.name);
                        return (
                          <div key={stg.name} style={{ display: "flex", alignItems: "center", gap: 12 }}>
                            <Container header={<Header variant="h3">{stg.name}</Header>}>
                              <SpaceBetween size="xs">
                                {(stg.actions ?? []).map((act) => {
                                  const aState = stState?.actionStates?.find((a) => a.actionName === act.name);
                                  const status = aState?.latestExecution?.status;
                                  const token = (aState?.latestExecution as { token?: string } | undefined)?.token;
                                  const isPendingApproval = act.actionTypeId?.category === "Approval" && status === "InProgress";
                                  const submitApproval = async (decision: "Approved" | "Rejected") => {
                                    setBusy(true);
                                    try {
                                      await awsJson("codepipeline", "CodePipeline_20150709", "PutApprovalResult", {
                                        pipelineName: selected.summary.name,
                                        stageName: stg.name,
                                        actionName: act.name,
                                        token: token || "",
                                        result: { status: decision, summary: `${decision} from AWS Arena console` },
                                      }, "1.1", activeRegion);
                                      notifySuccess(`${decision} ${stg.name}/${act.name}`);
                                      await refresh();
                                    } catch (e) {
                                      notifyError("Approval action failed", e instanceof Error ? e.message : String(e));
                                    } finally {
                                      setBusy(false);
                                    }
                                  };
                                  return (
                                    <div key={act.name}>
                                      <Box fontWeight="bold">{act.name}</Box>
                                      <Box fontSize="body-s" color="text-body-secondary">
                                        {act.actionTypeId?.provider || act.actionTypeId?.category || "Action"}
                                      </Box>
                                      <StatusIndicator type={pipeStatusType(status)}>
                                        {status || "Pending"}
                                      </StatusIndicator>
                                      {isPendingApproval && (
                                        <Box margin={{ top: "xs" }}>
                                          <SpaceBetween direction="horizontal" size="xs">
                                            <Button variant="primary" disabled={busy} onClick={() => void submitApproval("Approved")}>Approve</Button>
                                            <Button disabled={busy} onClick={() => void submitApproval("Rejected")}>Reject</Button>
                                          </SpaceBetween>
                                        </Box>
                                      )}
                                    </div>
                                  );
                                })}
                              </SpaceBetween>
                            </Container>
                            {idx < stageDefs.length - 1 && (
                              <span style={{ fontSize: 18, color: "#687078" }} aria-hidden="true">→</span>
                            )}
                          </div>
                        );
                      })}
                    </div>
                  </SpaceBetween>
                ),
              },
              {
                id: "executions",
                label: `Executions (${executions.length})`,
                content: (
                  <Table
                    variant="embedded"
                    items={executions}
                    columnDefinitions={[
                      { id: "id", header: "Execution ID", cell: (e) => e.pipelineExecutionId },
                      {
                        id: "status",
                        header: "Status",
                        cell: (e) => (
                          <StatusIndicator type={pipeStatusType(e.status)}>
                            {e.status || "Unknown"}
                          </StatusIndicator>
                        ),
                      },
                      { id: "start", header: "Started", cell: (e) => String(e.startTime ?? "—") },
                    ]}
                    empty={<Box color="text-body-secondary">No executions yet.</Box>}
                  />
                ),
              },
              {
                id: "definition",
                label: "Definition JSON",
                content: (
                  <Box variant="code">
                    <pre style={{ margin: 0, maxHeight: 300, overflow: "auto", whiteSpace: "pre-wrap" }}>
                      {JSON.stringify(selected.definition, null, 2)}
                    </pre>
                  </Box>
                ),
              },
            ]}
          />
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedName, pipelines, panelOpenNonce, busy, activeRegion]);

  const handleCreate = async () => {
    setBusy(true);
    try {
      const stages: Array<Record<string, unknown>> = [
        {
          name: "Source",
          actions: [
            {
              name: "S3Source",
              actionTypeId: { category: "Source", owner: "AWS", provider: "S3", version: "1" },
              outputArtifacts: [{ name: "SourceOutput" }],
              configuration: { S3Bucket: artifactBucket, S3ObjectKey: sourceKey.trim() || "app.zip" },
            },
          ],
        },
      ];
      if (buildProj) {
        stages.push({
          name: "Build",
          actions: [
            {
              name: "CodeBuildAction",
              actionTypeId: { category: "Build", owner: "AWS", provider: "CodeBuild", version: "1" },
              inputArtifacts: [{ name: "SourceOutput" }],
              configuration: { ProjectName: buildProj },
            },
          ],
        });
      }
      await awsJson("codepipeline", "CodePipeline_20150709", "CreatePipeline", {
        pipeline: {
          name: pipeName.trim(),
          roleArn,
          artifactStore: { type: "S3", location: artifactBucket },
          stages,
        },
      }, "1.1", activeRegion);
      notifySuccess(`Created pipeline ${pipeName.trim()}`);
      setCreateOpen(false);
      await refresh();
    } catch (e) {
      notifyError("CreatePipeline failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleRelease = async (name: string) => {
    setBusy(true);
    try {
      const res = await awsJson<{ pipelineExecutionId?: string }>(
        "codepipeline",
        "CodePipeline_20150709",
        "StartPipelineExecution",
        { name },
        "1.1",
        activeRegion,
      );
      notifySuccess(`Started execution ${res.pipelineExecutionId || ""}`);
      await refresh();
    } catch (e) {
      notifyError("StartPipelineExecution failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleDeletePipelines = async (targets: CodePipelineEntry[]) => {
    setBusy(true);
    try {
      for (const p of targets) {
        await awsJson("codepipeline", "CodePipeline_20150709", "DeletePipeline", { name: p.summary.name }, "1.1", activeRegion);
        if (selectedName === p.summary.name) setSelectedName(null);
      }
      notifySuccess(`Deleted ${targets.length} pipeline(s)`);
      col.setSelectedItems([]);
      setDeleteModal(null);
      await refresh();
    } catch (e) {
      notifyError("DeletePipeline failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = (name: string) => {
    const found = pipelines.find((p) => p.summary.name === name);
    if (found) setDeleteModal([found]);
  };

  const errors = Object.entries(q.data?.errors ?? {});

  if (createOpen) {
    return (
      <Wizard
        activeStepIndex={createStep}
        onNavigate={({ detail }) => setCreateStep(detail.requestedStepIndex)}
        onCancel={() => { setCreateOpen(false); setCreateStep(0); }}
        onSubmit={() => { setCreateStep(0); void handleCreate(); }}
        isLoadingNextStep={busy}
        submitButtonText="Create pipeline"
        i18nStrings={{
          stepNumberLabel: (n) => `Step ${n}`,
          collapsedStepsLabel: (n, total) => `Step ${n} of ${total}`,
          cancelButton: "Cancel",
          previousButton: "Previous",
          nextButton: "Next",
          submitButton: "Create pipeline",
          optional: "optional",
        }}
        steps={[
          {
            title: "Choose pipeline settings",
            description: "Configure pipeline name, IAM service role, and artifact store.",
            content: (
              <Container header={<Header variant="h2">Pipeline settings</Header>}>
                <SpaceBetween size="m">
                  <FormField label="Pipeline name">
                    <Input value={pipeName} onChange={({ detail }) => setPipeName(detail.value)} placeholder="app-pipe" />
                  </FormField>
                  <FormField label="Service role">
                    <Select
                      selectedOption={roleArn ? { value: roleArn, label: roleArn } : null}
                      onChange={({ detail }) => setRoleArn(detail.selectedOption.value || "")}
                      options={roles.map((r) => ({ value: r.arn, label: `${r.name} (${r.arn})` }))}
                      placeholder="Select IAM role"
                    />
                  </FormField>
                  <FormField label="Artifact store S3 bucket">
                    <Select
                      selectedOption={artifactBucket ? { value: artifactBucket, label: artifactBucket } : null}
                      onChange={({ detail }) => setArtifactBucket(detail.selectedOption.value || "")}
                      options={buckets.map((b) => ({ value: b, label: b }))}
                      placeholder="Select S3 bucket"
                    />
                  </FormField>
                </SpaceBetween>
              </Container>
            ),
          },
          {
            title: "Add source stage",
            description: "Select the S3 object key that triggers this pipeline.",
            content: (
              <Container header={<Header variant="h2">Source stage</Header>}>
                <FormField label="Source S3 object key">
                  <Input value={sourceKey} onChange={({ detail }) => setSourceKey(detail.value)} />
                </FormField>
              </Container>
            ),
          },
          {
            title: "Add build stage",
            isOptional: true,
            description: "Optionally connect an AWS CodeBuild project.",
            content: (
              <Container header={<Header variant="h2">Build stage</Header>}>
                <FormField label="Build stage CodeBuild project (optional)">
                  <Select
                    selectedOption={buildProj ? { value: buildProj, label: buildProj } : { value: "", label: "(none)" }}
                    onChange={({ detail }) => setBuildProj(detail.selectedOption.value || "")}
                    options={[
                      { value: "", label: "(none)" },
                      ...buildProjects.map((bp) => ({ value: bp.name, label: bp.name })),
                    ]}
                  />
                </FormField>
              </Container>
            ),
          },
          {
            title: "Review and create",
            description: "Verify your pipeline stages before creating.",
            content: (
              <Container header={<Header variant="h2">Pipeline review</Header>}>
                <KeyValuePairs
                  columns={2}
                  items={[
                    { label: "Pipeline name", value: pipeName.trim() || "—" },
                    { label: "Service role", value: roleArn || "—" },
                    { label: "Artifact bucket", value: artifactBucket || "—" },
                    { label: "Source key", value: sourceKey || "app.zip" },
                    { label: "Build project", value: buildProj || "(none)" },
                  ]}
                />
              </Container>
            ),
          },
        ]}
      />
    );
  }

  return (
    <SpaceBetween size="l">
      {q.data?.truncated && <Alert type="warning">Results were truncated (max 15 pipelines).</Alert>}
      {errors.length > 0 && (
        <Alert type="warning" header="Some CodePipeline API calls returned errors">
          {errors.map(([k, v]) => (
            <div key={k}>
              <strong>{k}:</strong> {v}
            </div>
          ))}
        </Alert>
      )}

      <Table
        {...col.tableProps}
        onSelectionChange={(e) => {
          col.tableProps.onSelectionChange?.(e);
          const sel = e.detail.selectedItems;
          if (sel.length === 1) {
            setSelectedName(sel[0].summary.name);
            setPanelOpenNonce((n) => n + 1);
          } else {
            setSelectedName(null);
          }
        }}
        header={
          <Header
            variant="awsui-h1-sticky"
            counter={col.headerCounter}
            info={<AwsInfoLink service="codepipeline" view="pipelines" ariaLabel="CodePipeline info" />}
            description="Continuous delivery pipelines with stages, actions, and executions"
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" ariaLabel="Refresh" onClick={() => refresh()} />
                <ButtonDropdown
                  disabled={col.selectedItems.length === 0 || busy}
                  items={[
                    { id: "release", text: "Release change", disabled: col.selectedItems.length !== 1 },
                    {
                      id: "delete",
                      text: col.selectedItems.length > 1 ? `Delete (${col.selectedItems.length})` : "Delete",
                    },
                  ]}
                  onItemClick={({ detail }) => {
                    if (detail.id === "release" && col.selectedItems[0]) void handleRelease(col.selectedItems[0].summary.name);
                    if (detail.id === "delete") setDeleteModal(col.selectedItems);
                  }}
                >
                  Actions
                </ButtonDropdown>
                <Button
                  variant="primary"
                  onClick={() => {
                    setPipeName("");
                    setRoleArn(roles[0]?.arn ?? "");
                    setArtifactBucket(buckets[0] ?? "");
                    setSourceKey("app.zip");
                    setBuildProj(buildProjects[0]?.name ?? "");
                    setCreateOpen(true);
                  }}
                >
                  Create pipeline
                </Button>
              </SpaceBetween>
            }
          >
            <span style={{ display: "inline-flex", alignItems: "center", gap: 10 }}>
              <ServiceIcon id="codepipeline" size="md" />
              AWS CodePipeline
            </span>
          </Header>
        }
      />

      {deleteModal !== null && (
        <AwsConfirmDeleteModal
          visible
          title={deleteModal.length === 1 ? "Delete pipeline" : "Delete pipelines"}
          resourceType="pipeline"
          resourceNames={deleteModal.map((p) => p.summary.name)}
          loading={busy}
          onDismiss={() => setDeleteModal(null)}
          onConfirm={() => void handleDeletePipelines(deleteModal)}
        />
      )}

    </SpaceBetween>
  );
}
