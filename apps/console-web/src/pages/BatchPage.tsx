import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tiles from "@cloudscape-design/components/tiles";
import { awsRest } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface ComputeEnv {
  computeEnvironmentName?: string;
  computeEnvironmentArn?: string;
  type?: string;
  state?: string;
  status?: string;
}

interface JobQueue {
  jobQueueName?: string;
  jobQueueArn?: string;
  state?: string;
  priority?: number;
}

interface JobDef {
  jobDefinitionName?: string;
  jobDefinitionArn?: string;
  revision?: number;
  type?: string;
  status?: string;
}

interface BatchJob {
  jobId?: string;
  jobName?: string;
  jobArn?: string;
  status?: string;
}

export function BatchPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view =
    route.view === "queues"
      ? "queues"
      : route.view === "definitions"
        ? "definitions"
        : route.view === "jobs"
          ? "jobs"
          : "compute-environments";

  useLayoutContentType("table");

  const ceQ = useQuery({
    queryKey: ["batch", "ce", activeRegion],
    queryFn: () => awsRest<{ computeEnvironments?: ComputeEnv[] }>("batch", "DescribeComputeEnvironments", "POST", "/v1/describecomputeenvironments", { body: {}, region: activeRegion, parseJson: true }),
    enabled: view === "compute-environments",
  });
  const jqQ = useQuery({
    queryKey: ["batch", "jq", activeRegion],
    queryFn: () => awsRest<{ jobQueues?: JobQueue[] }>("batch", "DescribeJobQueues", "POST", "/v1/describejobqueues", { body: {}, region: activeRegion, parseJson: true }),
    enabled: view === "queues",
  });
  const jdQ = useQuery({
    queryKey: ["batch", "jd", activeRegion],
    queryFn: () => awsRest<{ jobDefinitions?: JobDef[] }>("batch", "DescribeJobDefinitions", "POST", "/v1/describejobdefinitions", { body: {}, region: activeRegion, parseJson: true }),
    enabled: view === "definitions",
  });
  const jobsQ = useQuery({
    queryKey: ["batch", "jobs", activeRegion],
    queryFn: () => awsRest<{ jobSummaryList?: BatchJob[] }>("batch", "ListJobs", "POST", "/v1/listjobs", { body: { jobQueue: "" }, region: activeRegion, parseJson: true }),
    enabled: view === "jobs",
  });

  const selectRef = useRef<{
    ce?: (items: readonly ComputeEnv[]) => void;
    jq?: (items: readonly JobQueue[]) => void;
    jd?: (items: readonly JobDef[]) => void;
    job?: (items: readonly BatchJob[]) => void;
  }>({});

  const ceColumns = useMemo<AwsColumnDef<ComputeEnv>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, sortValue: (c) => c.computeEnvironmentName || "", cell: (c) => <Link onFollow={() => selectRef.current.ce?.([c])}>{c.computeEnvironmentName || "—"}</Link> },
      { id: "type", header: "Type", sortValue: (c) => c.type || "", cell: (c) => c.type || "—" },
      { id: "state", header: "State", sortValue: (c) => c.state || "ENABLED", cell: (c) => <StatusIndicator type="success">{c.state || "ENABLED"}</StatusIndicator> },
      { id: "status", header: "Status", sortValue: (c) => c.status || "VALID", cell: (c) => c.status || "VALID" },
      { id: "arn", header: "ARN", defaultVisible: false, sortValue: (c) => c.computeEnvironmentArn || "", cell: (c) => <AwsCopyableValue value={c.computeEnvironmentArn} copyLabel="ARN" /> },
    ],
    [],
  );

  const jqColumns = useMemo<AwsColumnDef<JobQueue>[]>(
    () => [
      { id: "name", header: "Queue name", alwaysVisible: true, sortValue: (q) => q.jobQueueName || "", cell: (q) => <Link onFollow={() => selectRef.current.jq?.([q])}>{q.jobQueueName || "—"}</Link> },
      { id: "priority", header: "Priority", sortValue: (q) => q.priority ?? 0, cell: (q) => q.priority ?? "—" },
      { id: "state", header: "State", sortValue: (q) => q.state || "ENABLED", cell: (q) => q.state || "ENABLED" },
      { id: "arn", header: "ARN", defaultVisible: false, sortValue: (q) => q.jobQueueArn || "", cell: (q) => <AwsCopyableValue value={q.jobQueueArn} copyLabel="ARN" /> },
    ],
    [],
  );

  const jdColumns = useMemo<AwsColumnDef<JobDef>[]>(
    () => [
      { id: "name", header: "Definition name", alwaysVisible: true, sortValue: (d) => d.jobDefinitionName || "", cell: (d) => <Link onFollow={() => selectRef.current.jd?.([d])}>{d.jobDefinitionName || "—"}</Link> },
      { id: "rev", header: "Revision", sortValue: (d) => d.revision ?? 0, cell: (d) => d.revision ?? "—" },
      { id: "type", header: "Type", sortValue: (d) => d.type || "container", cell: (d) => d.type || "container" },
      { id: "status", header: "Status", sortValue: (d) => d.status || "ACTIVE", cell: (d) => d.status || "ACTIVE" },
    ],
    [],
  );

  const jobColumns = useMemo<AwsColumnDef<BatchJob>[]>(
    () => [
      { id: "id", header: "Job ID", alwaysVisible: true, sortValue: (j) => j.jobId || "", cell: (j) => <AwsCopyableValue value={j.jobId} copyLabel="Job ID" onFollow={() => selectRef.current.job?.([j])} /> },
      { id: "name", header: "Name", sortValue: (j) => j.jobName || "", cell: (j) => j.jobName || "—" },
      { id: "status", header: "Status", sortValue: (j) => j.status || "", cell: (j) => j.status || "—" },
    ],
    [],
  );

  const ceCol = useAwsCollection<ComputeEnv>({
    items: ceQ.data?.computeEnvironments ?? [],
    columnDefinitions: ceColumns,
    trackBy: (x) => x.computeEnvironmentName || x.computeEnvironmentArn || "",
    storageKey: "batch.ce",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter compute environments",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (x) => x.computeEnvironmentName },
      { key: "type", propertyLabel: "Type", getValue: (x) => x.type },
      { key: "state", propertyLabel: "State", getValue: (x) => x.state || "ENABLED" },
      { key: "status", propertyLabel: "Status", getValue: (x) => x.status || "VALID" },
    ],
    resetKey: `${activeRegion}:${view}`,
    stickyHeader: false,
    loading: ceQ.isLoading,
    emptyTitle: "No compute environments",
    emptySubtitle: "No compute environments found.",
    emptyAction: <Button variant="primary" onClick={() => setCreateOpen(true)}>Create compute environment</Button>,
    tableLabel: "Compute environments",
  });

  const jqCol = useAwsCollection<JobQueue>({
    items: jqQ.data?.jobQueues ?? [],
    columnDefinitions: jqColumns,
    trackBy: (x) => x.jobQueueName || x.jobQueueArn || "",
    storageKey: "batch.queues",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter job queues",
    filteringProperties: [
      { key: "name", propertyLabel: "Queue name", getValue: (x) => x.jobQueueName },
      { key: "state", propertyLabel: "State", getValue: (x) => x.state || "ENABLED" },
      { key: "priority", propertyLabel: "Priority", getValue: (x) => x.priority },
    ],
    resetKey: `${activeRegion}:${view}`,
    stickyHeader: false,
    loading: jqQ.isLoading,
    emptyTitle: "No job queues",
    emptySubtitle: "No job queues found.",
    tableLabel: "Job queues",
  });

  const jdCol = useAwsCollection<JobDef>({
    items: jdQ.data?.jobDefinitions ?? [],
    columnDefinitions: jdColumns,
    trackBy: (x) => x.jobDefinitionArn || `${x.jobDefinitionName}:${x.revision}`,
    storageKey: "batch.definitions",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter job definitions",
    filteringProperties: [
      { key: "name", propertyLabel: "Definition name", getValue: (x) => x.jobDefinitionName },
      { key: "type", propertyLabel: "Type", getValue: (x) => x.type || "container" },
      { key: "status", propertyLabel: "Status", getValue: (x) => x.status || "ACTIVE" },
    ],
    resetKey: `${activeRegion}:${view}`,
    stickyHeader: false,
    loading: jdQ.isLoading,
    emptyTitle: "No job definitions",
    emptySubtitle: "No job definitions found.",
    tableLabel: "Job definitions",
  });

  const jobsCol = useAwsCollection<BatchJob>({
    items: jobsQ.data?.jobSummaryList ?? [],
    columnDefinitions: jobColumns,
    trackBy: (x) => x.jobId || x.jobName || "",
    storageKey: "batch.jobs",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter batch jobs",
    filteringProperties: [
      { key: "jobId", propertyLabel: "Job ID", getValue: (x) => x.jobId },
      { key: "name", propertyLabel: "Job name", getValue: (x) => x.jobName },
      { key: "status", propertyLabel: "Status", getValue: (x) => x.status },
    ],
    resetKey: `${activeRegion}:${view}`,
    stickyHeader: false,
    loading: jobsQ.isLoading,
    emptyTitle: "No batch jobs",
    emptySubtitle: "No batch jobs found.",
    tableLabel: "Batch jobs",
  });

  selectRef.current = {
    ce: ceCol.setSelectedItems,
    jq: jqCol.setSelectedItems,
    jd: jdCol.setSelectedItems,
    job: jobsCol.setSelectedItems,
  };

  useEffect(() => {
    if (view === "compute-environments") {
      if (ceCol.selectedItems.length !== 1) { clearSplitPanel(); return; }
      const c = ceCol.selectedItems[0];
      setSplitPanel({
        header: `Compute environment: ${c.computeEnvironmentName || ""}`,
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Name", value: c.computeEnvironmentName || "—" },
              { label: "ARN", value: <AwsCopyableValue value={c.computeEnvironmentArn} copyLabel="ARN" /> },
              { label: "Type", value: c.type || "—" },
              { label: "State", value: c.state || "ENABLED" },
              { label: "Status", value: c.status || "VALID" },
            ]}
          />
        ),
      });
    } else if (view === "queues") {
      if (jqCol.selectedItems.length !== 1) { clearSplitPanel(); return; }
      const q = jqCol.selectedItems[0];
      setSplitPanel({
        header: `Job queue: ${q.jobQueueName || ""}`,
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Queue name", value: q.jobQueueName || "—" },
              { label: "ARN", value: <AwsCopyableValue value={q.jobQueueArn} copyLabel="ARN" /> },
              { label: "Priority", value: String(q.priority ?? "—") },
              { label: "State", value: q.state || "ENABLED" },
            ]}
          />
        ),
      });
    } else if (view === "definitions") {
      if (jdCol.selectedItems.length !== 1) { clearSplitPanel(); return; }
      const d = jdCol.selectedItems[0];
      setSplitPanel({
        header: `Job definition: ${d.jobDefinitionName || ""}`,
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Name", value: d.jobDefinitionName || "—" },
              { label: "ARN", value: <AwsCopyableValue value={d.jobDefinitionArn} copyLabel="ARN" /> },
              { label: "Revision", value: String(d.revision ?? "—") },
              { label: "Type", value: d.type || "container" },
              { label: "Status", value: d.status || "ACTIVE" },
            ]}
          />
        ),
      });
    } else {
      if (jobsCol.selectedItems.length !== 1) { clearSplitPanel(); return; }
      const j = jobsCol.selectedItems[0];
      setSplitPanel({
        header: `Job: ${j.jobName || j.jobId || ""}`,
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Job ID", value: <AwsCopyableValue value={j.jobId} copyLabel="Job ID" /> },
              { label: "Job ARN", value: <AwsCopyableValue value={j.jobArn} copyLabel="Job ARN" /> },
              { label: "Job name", value: j.jobName || "—" },
              { label: "Status", value: j.status || "—" },
            ]}
          />
        ),
      });
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, ceCol.selectedItems, jqCol.selectedItems, jdCol.selectedItems, jobsCol.selectedItems]);

  const [createOpen, setCreateOpen] = useState(false);
  const [deleteModal, setDeleteModal] = useState<
    | { kind: "ce"; items: ComputeEnv[] }
    | { kind: "jq"; items: JobQueue[] }
    | { kind: "jd"; items: JobDef[] }
    | { kind: "jobs"; items: BatchJob[] }
    | null
  >(null);
  const [ceName, setCEName] = useState("");
  const [serviceRole, setServiceRole] = useState("");
  const [busy, setBusy] = useState(false);

  const handleCreateCE = async () => {
    setBusy(true);
    try {
      const payload: Record<string, unknown> = {
        computeEnvironmentName: ceName.trim(),
        type: "UNMANAGED",
        state: "ENABLED",
      };
      if (serviceRole.trim()) {
        payload.serviceRole = serviceRole.trim();
      }
      await awsRest("batch", "CreateComputeEnvironment", "POST", "/v1/createcomputeenvironment", {
        body: payload,
        region: activeRegion,
        parseJson: true,
      });
      notifySuccess(`Created compute environment ${ceName.trim()}`);
      setCreateOpen(false);
      setCEName("");
      setServiceRole("");
      qc.invalidateQueries({ queryKey: ["batch"] });
    } catch (e) {
      notifyError("Create compute environment failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleConfirmDelete = async () => {
    if (!deleteModal) return;
    setBusy(true);
    try {
      if (deleteModal.kind === "ce") {
        for (const c of deleteModal.items) {
          await awsRest("batch", "DeleteComputeEnvironment", "POST", "/v1/deletecomputeenvironment", {
            body: { computeEnvironment: c.computeEnvironmentArn || c.computeEnvironmentName },
            region: activeRegion,
            parseJson: true,
          });
        }
        ceCol.setSelectedItems([]);
      } else if (deleteModal.kind === "jq") {
        for (const q of deleteModal.items) {
          await awsRest("batch", "DeleteJobQueue", "POST", "/v1/deletejobqueue", {
            body: { jobQueue: q.jobQueueArn || q.jobQueueName },
            region: activeRegion,
            parseJson: true,
          });
        }
        jqCol.setSelectedItems([]);
      } else if (deleteModal.kind === "jd") {
        for (const d of deleteModal.items) {
          await awsRest("batch", "DeregisterJobDefinition", "POST", "/v1/deregisterjobdefinition", {
            body: { jobDefinition: d.jobDefinitionArn || `${d.jobDefinitionName}:${d.revision}` },
            region: activeRegion,
            parseJson: true,
          });
        }
        jdCol.setSelectedItems([]);
      } else {
        for (const j of deleteModal.items) {
          await awsRest("batch", "TerminateJob", "POST", "/v1/terminatejob", {
            body: { jobId: j.jobId, reason: "Terminated from AWS Arena console" },
            region: activeRegion,
            parseJson: true,
          });
        }
        jobsCol.setSelectedItems([]);
      }
      notifySuccess(`Updated ${deleteModal.items.length} Batch resource(s)`);
      setDeleteModal(null);
      qc.invalidateQueries({ queryKey: ["batch"] });
    } catch (e) {
      notifyError("Batch action failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const activeErr = view === "compute-environments" ? ceQ.error : view === "queues" ? jqQ.error : view === "definitions" ? jdQ.error : jobsQ.error;

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create compute environment"
        iconId="batch"
        service="batch"
        view="compute-environments"
        description="Define compute resources used to run AWS Batch jobs."
        submitLabel="Create"
        loading={busy}
        submitDisabled={!ceName.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreateCE()}
        summary={
          <Container header={<Header variant="h2">Summary</Header>}>
            <KeyValuePairs
              columns={1}
              items={[
                { label: "Name", value: ceName.trim() || "—" },
                { label: "Provisioning", value: "UNMANAGED" },
                { label: "Service role", value: serviceRole || "Default" },
              ]}
            />
          </Container>
        }
      >
        <Container header={<Header variant="h2">Compute environment configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="Provisioning model">
              <Tiles
                value="unmanaged"
                onChange={() => {}}
                columns={2}
                items={[
                  { value: "unmanaged", label: "Unmanaged", description: "Default AWS Arena Batch environment." },
                  { value: "managed", label: "Managed (Fargate / EC2)", description: "Simulated locally via AWS Batch emulator." },
                ]}
              />
            </FormField>
            <FormField label="Compute environment name">
              <Input value={ceName} onChange={({ detail }) => setCEName(detail.value)} placeholder="batch-ce-1" />
            </FormField>
            <FormField label="Service role ARN">
              <Input value={serviceRole} onChange={({ detail }) => setServiceRole(detail.value)} placeholder="arn:aws:iam::111111111111:role/AWSBatchServiceRole" />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {activeErr && <AccessDeniedAlert error={activeErr} />}

      {view === "compute-environments" && (
        <Table
          {...ceCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={ceCol.headerCounter}
              info={<AwsInfoLink service="batch" view="compute-environments" />}
              description="AWS Batch compute environments, job queues, definitions, and jobs."
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh compute environments" onClick={() => ceQ.refetch()} />
                  <ButtonDropdown
                    disabled={ceCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") setDeleteModal({ kind: "ce", items: [...ceCol.selectedItems] });
                    }}
                    items={[{ id: "delete", text: ceCol.selectedItems.length > 1 ? `Delete (${ceCol.selectedItems.length})` : "Delete" }]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => setCreateOpen(true)}>Create compute environment</Button>
                </SpaceBetween>
              }
            >
              <SpaceBetween direction="horizontal" size="xs">
                <ServiceIcon id="batch" size="sm" />
                <span>AWS Batch</span>
              </SpaceBetween>
            </Header>
          }
        />
      )}
      {view === "queues" && (
        <Table
          {...jqCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={jqCol.headerCounter}
              info={<AwsInfoLink service="batch" view="queues" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh job queues" onClick={() => jqQ.refetch()} />
                  <ButtonDropdown
                    disabled={jqCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") setDeleteModal({ kind: "jq", items: [...jqCol.selectedItems] });
                    }}
                    items={[{ id: "delete", text: jqCol.selectedItems.length > 1 ? `Delete (${jqCol.selectedItems.length})` : "Delete" }]}
                  >
                    Actions
                  </ButtonDropdown>
                </SpaceBetween>
              }
            >
              <SpaceBetween direction="horizontal" size="xs">
                <ServiceIcon id="batch" size="sm" />
                <span>Job queues</span>
              </SpaceBetween>
            </Header>
          }
        />
      )}
      {view === "definitions" && (
        <Table
          {...jdCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={jdCol.headerCounter}
              info={<AwsInfoLink service="batch" view="definitions" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh job definitions" onClick={() => jdQ.refetch()} />
                  <ButtonDropdown
                    disabled={jdCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "deregister") setDeleteModal({ kind: "jd", items: [...jdCol.selectedItems] });
                    }}
                    items={[{ id: "deregister", text: jdCol.selectedItems.length > 1 ? `Deregister (${jdCol.selectedItems.length})` : "Deregister" }]}
                  >
                    Actions
                  </ButtonDropdown>
                </SpaceBetween>
              }
            >
              <SpaceBetween direction="horizontal" size="xs">
                <ServiceIcon id="batch" size="sm" />
                <span>Job definitions</span>
              </SpaceBetween>
            </Header>
          }
        />
      )}
      {view === "jobs" && (
        <Table
          {...jobsCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={jobsCol.headerCounter}
              info={<AwsInfoLink service="batch" view="jobs" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh jobs" onClick={() => jobsQ.refetch()} />
                  <ButtonDropdown
                    disabled={jobsCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "terminate") setDeleteModal({ kind: "jobs", items: [...jobsCol.selectedItems] });
                    }}
                    items={[{ id: "terminate", text: jobsCol.selectedItems.length > 1 ? `Terminate (${jobsCol.selectedItems.length})` : "Terminate" }]}
                  >
                    Actions
                  </ButtonDropdown>
                </SpaceBetween>
              }
            >
              <SpaceBetween direction="horizontal" size="xs">
                <ServiceIcon id="batch" size="sm" />
                <span>Jobs</span>
              </SpaceBetween>
            </Header>
          }
        />
      )}

      <AwsConfirmDeleteModal
        visible={deleteModal !== null}
        title={
          deleteModal?.kind === "jobs"
            ? "Terminate job"
            : deleteModal?.kind === "jd"
              ? "Deregister job definition"
              : deleteModal?.kind === "jq"
                ? "Delete job queue"
                : "Delete compute environment"
        }
        resourceType={
          deleteModal?.kind === "jobs"
            ? "job"
            : deleteModal?.kind === "jd"
              ? "job definition"
              : deleteModal?.kind === "jq"
                ? "job queue"
                : "compute environment"
        }
        resourceNames={
          deleteModal?.kind === "ce"
            ? deleteModal.items.map((x) => x.computeEnvironmentName || "")
            : deleteModal?.kind === "jq"
              ? deleteModal.items.map((x) => x.jobQueueName || "")
              : deleteModal?.kind === "jd"
                ? deleteModal.items.map((x) => `${x.jobDefinitionName}:${x.revision}`)
                : deleteModal?.kind === "jobs"
                  ? deleteModal.items.map((x) => x.jobId || x.jobName || "")
                  : []
        }
        confirmWord="delete"
        confirmLabel={deleteModal?.kind === "jobs" ? "Terminate" : deleteModal?.kind === "jd" ? "Deregister" : "Delete"}
        loading={busy}
        onDismiss={() => setDeleteModal(null)}
        onConfirm={() => void handleConfirmDelete()}
      />
    </SpaceBetween>
  );
}
