import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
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
import {
  apiGet,
  fetchCodeBuildOverview,
  fetchCodePipelineOverview,
  type CodePipelineEntry,
} from "../api";
import { awsJson, extractXmlAll } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

function pipeStatusType(s?: string): "success" | "error" | "in-progress" | "pending" {
  if (s === "Succeeded") return "success";
  if (s === "Failed" || s === "Stopped" || s === "Abandoned") return "error";
  if (s === "InProgress") return "in-progress";
  return "pending";
}

export function CodePipelinePage() {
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

  const col = useResourceCollection({
    items: pipelines,
    filterText: (p) => p.summary.name,
    resetKey: activeRegion,
  });

  const [selectedName, setSelectedName] = useState<string | null>(null);
  const [panelOpenNonce, setPanelOpenNonce] = useState(0);
  const splitOpenRef = useRef(splitPanelOpen);
  splitOpenRef.current = splitPanelOpen;

  const [createOpen, setCreateOpen] = useState(false);
  const [pipeName, setPipeName] = useState("");
  const [roleArn, setRoleArn] = useState("");
  const [artifactBucket, setArtifactBucket] = useState("");
  const [sourceKey, setSourceKey] = useState("app.zip");
  const [buildProj, setBuildProj] = useState("");
  const [busy, setBusy] = useState(false);

  const refresh = () => qc.invalidateQueries({ queryKey: ["codepipeline-overview"] });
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
                        { label: "Role ARN", value: selected.definition?.roleArn || "—" },
                        { label: "Artifact bucket", value: selected.definition?.artifactStore?.location || "—" },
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
                                  return (
                                    <div key={act.name}>
                                      <Box fontWeight="bold">{act.name}</Box>
                                      <Box fontSize="body-s" color="text-body-secondary">
                                        {act.actionTypeId?.provider || act.actionTypeId?.category || "Action"}
                                      </Box>
                                      <StatusIndicator type={pipeStatusType(status)}>
                                        {status || "Pending"}
                                      </StatusIndicator>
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

  const handleDelete = async (name: string) => {
    setBusy(true);
    try {
      await awsJson("codepipeline", "CodePipeline_20150709", "DeletePipeline", { name }, "1.1", activeRegion);
      notifySuccess(`Deleted pipeline ${name}`);
      if (selectedName === name) setSelectedName(null);
      await refresh();
    } catch (e) {
      notifyError("DeletePipeline failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const errors = Object.entries(q.data?.errors ?? {});

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="Continuous delivery pipelines with stages, actions, and executions"
        actions={<Button iconName="refresh" onClick={() => refresh()}>Refresh</Button>}
      >
        <span style={{ display: "inline-flex", alignItems: "center", gap: 10 }}>
          <ServiceIcon id="codepipeline" size="md" />
          AWS CodePipeline
        </span>
      </Header>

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
        loading={q.isLoading}
        items={col.pageItems}
        filter={col.filterControl()} pagination={col.paginationControl()} preferences={col.preferencesControl()}
        selectionType="single"
        selectedItems={selected ? [selected] : []}
        onSelectionChange={({ detail }) => {
          const p = detail.selectedItems[0];
          setSelectedName(p?.summary.name ?? null);
          if (p) setPanelOpenNonce((n) => n + 1);
        }}
        header={
          <Header
            counter={`(${pipelines.length})`}
            actions={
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
            }
          >
            Pipelines
          </Header>
        }
        columnDefinitions={[
          {
            id: "name",
            header: "Pipeline name",
            cell: (p) => (
              <Link
                href={`#codepipeline/pipelines/${encodeURIComponent(p.summary.name)}`}
                onFollow={(e) => {
                  e.preventDefault();
                  setSelectedName(p.summary.name);
                  setPanelOpenNonce((n) => n + 1);
                }}
              >
                <ResourceLabel type="pipeline" name={p.summary.name} />
              </Link>
            ),
          },
          { id: "stages", header: "Stages", cell: (p) => p.definition?.stages?.length ?? 0 },
          {
            id: "latest",
            header: "Latest execution",
            cell: (p) => {
              const ex = p.executions?.[0];
              if (!ex) return "Never run";
              return <StatusIndicator type={pipeStatusType(ex.status)}>{ex.status || "Unknown"}</StatusIndicator>;
            },
          },
          { id: "version", header: "Version", cell: (p) => p.summary.version ?? 1 },
          {
            id: "actions",
            header: "Actions",
            cell: (p) => (
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="inline-link" disabled={busy} onClick={() => handleRelease(p.summary.name)}>
                  Release change
                </Button>
                <Button variant="inline-link" disabled={busy} onClick={() => handleDelete(p.summary.name)}>
                  Delete
                </Button>
              </SpaceBetween>
            ),
          },
        ]}
        empty={<Box color="text-body-secondary">No pipelines found.</Box>}
      />

      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header="Create pipeline"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setCreateOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!pipeName.trim() || !roleArn || !artifactBucket}
                onClick={handleCreate}
              >
                Create pipeline
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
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
          <FormField label="Source S3 object key">
            <Input value={sourceKey} onChange={({ detail }) => setSourceKey(detail.value)} />
          </FormField>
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
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
