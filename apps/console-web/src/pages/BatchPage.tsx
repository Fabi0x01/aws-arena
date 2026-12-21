import { useEffect, useMemo, useRef, useState } from "react";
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
import { awsRest } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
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
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";
import { useVPCOverview } from "./VPCPage";

interface ComputeEnv {
  computeEnvironmentName?: string;
  computeEnvironmentArn?: string;
  type?: string;
  state?: string;
  status?: string;
  serviceRole?: string;
  computeResources?: { type?: string; maxvCpus?: number; subnets?: string[]; securityGroupIds?: string[] };
}

interface JobQueue {
  jobQueueName?: string;
  jobQueueArn?: string;
  state?: string;
  status?: string;
  priority?: number;
  computeEnvironmentOrder?: Array<{ order?: number; computeEnvironment?: string }>;
}

interface JobDef {
  jobDefinitionName?: string;
  jobDefinitionArn?: string;
  revision?: number;
  type?: string;
  status?: string;
  containerProperties?: {
    image?: string;
    command?: string[];
    vcpus?: number;
    memory?: number;
    jobRoleArn?: string;
  };
}

interface BatchJob {
  jobId?: string;
  jobName?: string;
  jobArn?: string;
  jobQueue?: string;
  jobDefinition?: string;
  status?: string;
  statusReason?: string;
  createdAt?: number;
  startedAt?: number;
  stoppedAt?: number;
  container?: { image?: string; command?: string[]; exitCode?: number; logStreamName?: string; reason?: string };
  arrayProperties?: { size?: number; statusSummary?: Record<string, number> };
  _logOutput?: string;
}

function jobStatusIndicator(status?: string) {
  const s = (status || "SUBMITTED").toUpperCase();
  if (s === "SUCCEEDED") return <StatusIndicator type="success">{s}</StatusIndicator>;
  if (s === "FAILED") return <StatusIndicator type="error">{s}</StatusIndicator>;
  if (s === "RUNNING" || s === "STARTING") return <StatusIndicator type="in-progress">{s}</StatusIndicator>;
  return <StatusIndicator type="pending">{s}</StatusIndicator>;
}

export function BatchPage() {
  const { route, navigate, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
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

  const vpcQ = useVPCOverview();
  const vpcs = vpcQ.data?.vpcs ?? [];
  const subnets = vpcQ.data?.subnets ?? [];
  const securityGroups = vpcQ.data?.securityGroups ?? [];

  const ceQ = useQuery({
    queryKey: ["batch", "ce", activeRegion],
    queryFn: () => awsRest<{ computeEnvironments?: ComputeEnv[] }>("batch", "DescribeComputeEnvironments", "POST", "/v1/describecomputeenvironments", { body: {}, region: activeRegion, parseJson: true }),
  });
  const jqQ = useQuery({
    queryKey: ["batch", "jq", activeRegion],
    queryFn: () => awsRest<{ jobQueues?: JobQueue[] }>("batch", "DescribeJobQueues", "POST", "/v1/describejobqueues", { body: {}, region: activeRegion, parseJson: true }),
  });
  const jdQ = useQuery({
    queryKey: ["batch", "jd", activeRegion],
    queryFn: () => awsRest<{ jobDefinitions?: JobDef[] }>("batch", "DescribeJobDefinitions", "POST", "/v1/describejobdefinitions", { body: {}, region: activeRegion, parseJson: true }),
  });
  const jobsQ = useQuery({
    queryKey: ["batch", "jobs", activeRegion],
    queryFn: () => awsRest<{ jobSummaryList?: BatchJob[] }>("batch", "ListJobs", "POST", "/v1/listjobs", { body: { jobQueue: "" }, region: activeRegion, parseJson: true }),
    enabled: view === "jobs",
    refetchInterval: (q) => {
      const list = q.state.data?.jobSummaryList ?? [];
      return list.some((j) => j.status === "SUBMITTED" || j.status === "RUNNABLE" || j.status === "STARTING" || j.status === "RUNNING") ? 3000 : false;
    },
  });

  const ceList = ceQ.data?.computeEnvironments ?? [];
  const jqList = jqQ.data?.jobQueues ?? [];
  const jdList = jdQ.data?.jobDefinitions ?? [];
  const jobList = jobsQ.data?.jobSummaryList ?? [];

  const selectRef = useRef<{
    ce?: (items: readonly ComputeEnv[]) => void;
    jq?: (items: readonly JobQueue[]) => void;
    jd?: (items: readonly JobDef[]) => void;
    job?: (items: readonly BatchJob[]) => void;
  }>({});

  const ceColumns = useMemo<AwsColumnDef<ComputeEnv>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, sortValue: (c) => c.computeEnvironmentName || "", cell: (c) => <Link onFollow={() => selectRef.current.ce?.([c])}>{c.computeEnvironmentName || "—"}</Link> },
      { id: "type", header: "Type", sortValue: (c) => c.type || "", cell: (c) => c.type || "MANAGED" },
      { id: "model", header: "Compute", cell: (c) => c.computeResources?.type || "—" },
      { id: "vcpus", header: "Max vCPUs", cell: (c) => c.computeResources?.maxvCpus ?? "—" },
      { id: "state", header: "State", sortValue: (c) => c.state || "ENABLED", cell: (c) => <StatusIndicator type={c.state === "DISABLED" ? "stopped" : "success"}>{c.state || "ENABLED"}</StatusIndicator> },
      { id: "status", header: "Status", sortValue: (c) => c.status || "VALID", cell: (c) => c.status || "VALID" },
      { id: "arn", header: "ARN", defaultVisible: false, cell: (c) => <AwsCopyableValue value={c.computeEnvironmentArn} copyLabel="ARN" /> },
    ],
    [],
  );

  const jqColumns = useMemo<AwsColumnDef<JobQueue>[]>(
    () => [
      { id: "name", header: "Queue name", alwaysVisible: true, sortValue: (q) => q.jobQueueName || "", cell: (q) => <Link onFollow={() => selectRef.current.jq?.([q])}>{q.jobQueueName || "—"}</Link> },
      { id: "priority", header: "Priority", sortValue: (q) => q.priority ?? 0, cell: (q) => q.priority ?? "—" },
      { id: "state", header: "State", sortValue: (q) => q.state || "ENABLED", cell: (q) => <StatusIndicator type={q.state === "DISABLED" ? "stopped" : "success"}>{q.state || "ENABLED"}</StatusIndicator> },
      { id: "ces", header: "Compute environments", cell: (q) => (q.computeEnvironmentOrder ?? []).map((e) => e.computeEnvironment).join(", ") || "—" },
      { id: "arn", header: "ARN", defaultVisible: false, cell: (q) => <AwsCopyableValue value={q.jobQueueArn} copyLabel="ARN" /> },
    ],
    [],
  );

  const jdColumns = useMemo<AwsColumnDef<JobDef>[]>(
    () => [
      { id: "name", header: "Definition name", alwaysVisible: true, sortValue: (d) => d.jobDefinitionName || "", cell: (d) => <Link onFollow={() => selectRef.current.jd?.([d])}>{d.jobDefinitionName || "—"}</Link> },
      { id: "rev", header: "Revision", sortValue: (d) => d.revision ?? 0, cell: (d) => d.revision ?? "—" },
      { id: "image", header: "Image", cell: (d) => d.containerProperties?.image || "—" },
      { id: "res", header: "Resources", cell: (d) => `${d.containerProperties?.vcpus ?? 1} vCPU / ${d.containerProperties?.memory ?? 256} MiB` },
      { id: "status", header: "Status", sortValue: (d) => d.status || "ACTIVE", cell: (d) => <StatusIndicator type={d.status === "INACTIVE" ? "stopped" : "success"}>{d.status || "ACTIVE"}</StatusIndicator> },
    ],
    [],
  );

  const jobColumns = useMemo<AwsColumnDef<BatchJob>[]>(
    () => [
      { id: "name", header: "Job name", alwaysVisible: true, sortValue: (j) => j.jobName || "", cell: (j) => <Link onFollow={() => selectRef.current.job?.([j])}>{j.jobName || j.jobId || "—"}</Link> },
      { id: "id", header: "Job ID", sortValue: (j) => j.jobId || "", cell: (j) => <AwsCopyableValue value={j.jobId} copyLabel="Job ID" /> },
      { id: "status", header: "Status", sortValue: (j) => j.status || "", cell: (j) => jobStatusIndicator(j.status) },
      { id: "queue", header: "Job queue", cell: (j) => j.jobQueue || "—" },
      { id: "def", header: "Job definition", cell: (j) => j.jobDefinition || "—" },
      { id: "reason", header: "Reason", cell: (j) => j.statusReason || "—" },
    ],
    [],
  );

  const [createMode, setCreateMode] = useState<"none" | "ce" | "jq" | "jd" | "job">("none");
  const [deleteModal, setDeleteModal] = useState<
    | { kind: "ce"; items: ComputeEnv[] }
    | { kind: "jq"; items: JobQueue[] }
    | { kind: "jd"; items: JobDef[] }
    | { kind: "jobs"; items: BatchJob[] }
    | null
  >(null);

  const ceCol = useAwsCollection<ComputeEnv>({
    items: ceList,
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
    ],
    resetKey: `${activeRegion}:${view}`,
    stickyHeader: false,
    loading: ceQ.isLoading,
    emptyTitle: "No compute environments",
    emptySubtitle: "Create a managed or unmanaged compute environment to run Batch jobs.",
    emptyAction: <Button variant="primary" onClick={() => setCreateMode("ce")}>Create compute environment</Button>,
    tableLabel: "Compute environments",
  });

  const jqCol = useAwsCollection<JobQueue>({
    items: jqList,
    columnDefinitions: jqColumns,
    trackBy: (x) => x.jobQueueName || x.jobQueueArn || "",
    storageKey: "batch.queues",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter job queues",
    filteringProperties: [
      { key: "name", propertyLabel: "Queue name", getValue: (x) => x.jobQueueName },
      { key: "state", propertyLabel: "State", getValue: (x) => x.state || "ENABLED" },
    ],
    resetKey: `${activeRegion}:${view}`,
    stickyHeader: false,
    loading: jqQ.isLoading,
    emptyTitle: "No job queues",
    emptySubtitle: "Create a job queue mapped to a compute environment.",
    emptyAction: <Button variant="primary" onClick={() => setCreateMode("jq")}>Create job queue</Button>,
    tableLabel: "Job queues",
  });

  const jdCol = useAwsCollection<JobDef>({
    items: jdList,
    columnDefinitions: jdColumns,
    trackBy: (x) => x.jobDefinitionArn || `${x.jobDefinitionName}:${x.revision}`,
    storageKey: "batch.definitions",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter job definitions",
    filteringProperties: [
      { key: "name", propertyLabel: "Definition name", getValue: (x) => x.jobDefinitionName },
      { key: "status", propertyLabel: "Status", getValue: (x) => x.status || "ACTIVE" },
    ],
    resetKey: `${activeRegion}:${view}`,
    stickyHeader: false,
    loading: jdQ.isLoading,
    emptyTitle: "No job definitions",
    emptySubtitle: "Register a container job definition to submit jobs.",
    emptyAction: <Button variant="primary" onClick={() => setCreateMode("jd")}>Create job definition</Button>,
    tableLabel: "Job definitions",
  });

  const jobsCol = useAwsCollection<BatchJob>({
    items: jobList,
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
      { key: "queue", propertyLabel: "Queue", getValue: (x) => x.jobQueue },
    ],
    resetKey: `${activeRegion}:${view}`,
    stickyHeader: false,
    loading: jobsQ.isLoading,
    emptyTitle: "No batch jobs",
    emptySubtitle: "Submit a job to execute its Docker container.",
    emptyAction: <Button variant="primary" onClick={() => setCreateMode("job")}>Submit new job</Button>,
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
              { label: "Type", value: c.type || "MANAGED" },
              { label: "Compute model", value: c.computeResources?.type || "—" },
              { label: "Max vCPUs", value: String(c.computeResources?.maxvCpus ?? "—") },
              { label: "Subnets", value: (c.computeResources?.subnets ?? []).join(", ") || "Default" },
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
              { label: "Compute environments", value: (q.computeEnvironmentOrder ?? []).map((e) => `#${e.order ?? 1} ${e.computeEnvironment}`).join(", ") || "—" },
            ]}
          />
        ),
      });
    } else if (view === "definitions") {
      if (jdCol.selectedItems.length !== 1) { clearSplitPanel(); return; }
      const d = jdCol.selectedItems[0];
      setSplitPanel({
        header: `Job definition: ${d.jobDefinitionName}:${d.revision}`,
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Name", value: d.jobDefinitionName || "—" },
              { label: "Revision", value: String(d.revision ?? "—") },
              { label: "ARN", value: <AwsCopyableValue value={d.jobDefinitionArn} copyLabel="ARN" /> },
              { label: "Status", value: d.status || "ACTIVE" },
              { label: "Image", value: d.containerProperties?.image || "—" },
              { label: "Command", value: (d.containerProperties?.command ?? []).join(" ") || "Default" },
              { label: "vCPUs / Memory", value: `${d.containerProperties?.vcpus ?? 1} vCPU / ${d.containerProperties?.memory ?? 256} MiB` },
              { label: "Job Role ARN", value: d.containerProperties?.jobRoleArn || "None" },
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
          <Tabs
            tabs={[
              {
                id: "details",
                label: "Details",
                content: (
                  <KeyValuePairs
                    columns={2}
                    items={[
                      { label: "Job ID", value: <AwsCopyableValue value={j.jobId} copyLabel="Job ID" /> },
                      { label: "Job ARN", value: <AwsCopyableValue value={j.jobArn} copyLabel="Job ARN" /> },
                      { label: "Status", value: jobStatusIndicator(j.status) },
                      { label: "Reason", value: j.statusReason || "—" },
                      { label: "Queue", value: j.jobQueue || "—" },
                      { label: "Definition", value: j.jobDefinition || "—" },
                      { label: "Exit code", value: j.container?.exitCode !== undefined ? String(j.container.exitCode) : "—" },
                      { label: "Log stream", value: j.container?.logStreamName ? <Link onFollow={() => navigate("cloudwatch", "log-groups")}>{j.container.logStreamName}</Link> : "—" },
                    ]}
                  />
                ),
              },
              {
                id: "logs",
                label: "Container & Logs",
                content: (
                  <SpaceBetween size="s">
                    {j.arrayProperties?.statusSummary && (
                      <Box variant="small">Array summary: {JSON.stringify(j.arrayProperties.statusSummary)}</Box>
                    )}
                    <Box variant="code">
                      <pre style={{ margin: 0, whiteSpace: "pre-wrap", maxHeight: 280, overflow: "auto" }}>
                        {j._logOutput || "No container output captured yet."}
                      </pre>
                    </Box>
                  </SpaceBetween>
                ),
              },
            ]}
          />
        ),
      });
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, ceCol.selectedItems, jqCol.selectedItems, jdCol.selectedItems, jobsCol.selectedItems]);

  // Create form state
  const [busy, setBusy] = useState(false);
  const [ceName, setCEName] = useState("");
  const [ceType, setCEType] = useState<"MANAGED" | "UNMANAGED">("MANAGED");
  const [ceModel, setCEModel] = useState("FARGATE");
  const [ceMaxVcpus, setCEMaxVcpus] = useState("16");
  const [ceVpcId, setCEVpcId] = useState("");
  const [ceSubnets, setCESubnets] = useState<string[]>([]);
  const [ceSgs, setCESgs] = useState<string[]>([]);
  const [serviceRole, setServiceRole] = useState("");

  const [jqName, setJQName] = useState("");
  const [jqPriority, setJQPriority] = useState("1");
  const [jqCE, setJQCE] = useState("");

  const [jdName, setJDName] = useState("");
  const [jdImage, setJDImage] = useState("alpine:3.19");
  const [jdCmd, setJDCmd] = useState("echo hello from aws batch");
  const [jdVcpus, setJDVcpus] = useState("1");
  const [jdMemory, setJDMemory] = useState("256");
  const [jdRole, setJDRole] = useState("");
  const [jdEnv, setJDEnv] = useState("");

  const [jobName, setJobName] = useState("");
  const [jobQueue, setJobQueue] = useState("");
  const [jobDef, setJobDef] = useState("");
  const [jobCmdOverride, setJobCmdOverride] = useState("");
  const [jobArraySize, setJobArraySize] = useState("1");
  const [jobDependsOn, setJobDependsOn] = useState("");

  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const handleCreateCE = async () => {
    setBusy(true);
    try {
      const payload: Record<string, unknown> = {
        computeEnvironmentName: ceName.trim(),
        type: ceType,
        state: "ENABLED",
      };
      if (ceType === "MANAGED") {
        payload.computeResources = {
          type: ceModel,
          maxvCpus: Math.max(1, Number(ceMaxVcpus) || 16),
          subnets: ceSubnets,
          securityGroupIds: ceSgs,
        };
      }
      if (serviceRole.trim()) payload.serviceRole = serviceRole.trim();
      await awsRest("batch", "CreateComputeEnvironment", "POST", "/v1/createcomputeenvironment", { body: payload, region: activeRegion, parseJson: true });
      notifySuccess(`Created compute environment ${ceName.trim()}`);
      setCreateMode("none");
      setCEName("");
      await qc.invalidateQueries({ queryKey: ["batch"] });
    } catch (e) {
      notifyError("Create compute environment failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleCreateJQ = async () => {
    setBusy(true);
    try {
      const ceRef = jqCE || ceList[0]?.computeEnvironmentName || "";
      await awsRest("batch", "CreateJobQueue", "POST", "/v1/createjobqueue", {
        body: {
          jobQueueName: jqName.trim(),
          priority: Math.max(1, Number(jqPriority) || 1),
          state: "ENABLED",
          computeEnvironmentOrder: ceRef ? [{ order: 1, computeEnvironment: ceRef }] : [],
        },
        region: activeRegion,
        parseJson: true,
      });
      notifySuccess(`Created job queue ${jqName.trim()}`);
      setCreateMode("none");
      setJQName("");
      await qc.invalidateQueries({ queryKey: ["batch"] });
    } catch (e) {
      notifyError("Create job queue failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleRegisterJD = async () => {
    setBusy(true);
    try {
      const cmdParts = jdCmd.trim().startsWith("[")
        ? (JSON.parse(jdCmd) as string[])
        : jdCmd.trim() ? ["sh", "-c", jdCmd.trim()] : [];
      const env = jdEnv.split("\n").map((l) => l.trim()).filter((l) => l.includes("=")).map((l) => {
        const idx = l.indexOf("=");
        return { name: l.slice(0, idx).trim(), value: l.slice(idx + 1).trim() };
      });
      await awsRest("batch", "RegisterJobDefinition", "POST", "/v1/registerjobdefinition", {
        body: {
          jobDefinitionName: jdName.trim(),
          type: "container",
          containerProperties: {
            image: jdImage.trim() || "alpine:3.19",
            command: cmdParts,
            vcpus: Math.max(1, Number(jdVcpus) || 1),
            memory: Math.max(64, Number(jdMemory) || 256),
            ...(jdRole.trim() ? { jobRoleArn: jdRole.trim() } : {}),
            ...(env.length > 0 ? { environment: env } : {}),
          },
        },
        region: activeRegion,
        parseJson: true,
      });
      notifySuccess(`Registered job definition ${jdName.trim()}`);
      setCreateMode("none");
      setJDName("");
      await qc.invalidateQueries({ queryKey: ["batch"] });
    } catch (e) {
      notifyError("Register job definition failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleSubmitJob = async () => {
    setBusy(true);
    try {
      const qRef = jobQueue || jqList[0]?.jobQueueName || "";
      const jdRef = jobDef || (jdList[0] ? `${jdList[0].jobDefinitionName}:${jdList[0].revision}` : "");
      const body: Record<string, unknown> = {
        jobName: jobName.trim(),
        jobQueue: qRef,
        jobDefinition: jdRef,
      };
      if (jobCmdOverride.trim()) {
        body.containerOverrides = { command: ["sh", "-c", jobCmdOverride.trim()] };
      }
      const arrSz = Math.max(1, Number(jobArraySize) || 1);
      if (arrSz > 1) {
        body.arrayProperties = { size: arrSz };
      }
      if (jobDependsOn.trim()) {
        body.dependsOn = jobDependsOn.split(",").map((id) => id.trim()).filter(Boolean).map((jobId) => ({ jobId }));
      }
      const res = await awsRest<{ jobId?: string }>("batch", "SubmitJob", "POST", "/v1/submitjob", { body, region: activeRegion, parseJson: true });
      notifySuccess(`Submitted job ${jobName.trim()} (${res.jobId})`);
      setCreateMode("none");
      setJobName("");
      setJobCmdOverride("");
      setJobDependsOn("");
      await qc.invalidateQueries({ queryKey: ["batch", "jobs"] });
    } catch (e) {
      notifyError("Submit job failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const toggleCEState = async (ce: ComputeEnv) => {
    const next = ce.state === "DISABLED" ? "ENABLED" : "DISABLED";
    try {
      await awsRest("batch", "UpdateComputeEnvironment", "POST", "/v1/updatecomputeenvironment", {
        body: { computeEnvironment: ce.computeEnvironmentName, state: next },
        region: activeRegion,
        parseJson: true,
      });
      notifySuccess(`Compute environment ${ce.computeEnvironmentName} set to ${next}`);
      await qc.invalidateQueries({ queryKey: ["batch", "ce"] });
    } catch (e) {
      notifyError("Update compute environment failed", errMsg(e));
    }
  };

  const handleConfirmDelete = async () => {
    if (!deleteModal) return;
    setBusy(true);
    try {
      if (deleteModal.kind === "ce") {
        for (const c of deleteModal.items) await awsRest("batch", "DeleteComputeEnvironment", "POST", "/v1/deletecomputeenvironment", { body: { computeEnvironment: c.computeEnvironmentName }, region: activeRegion, parseJson: true });
        ceCol.setSelectedItems([]);
      } else if (deleteModal.kind === "jq") {
        for (const q of deleteModal.items) await awsRest("batch", "DeleteJobQueue", "POST", "/v1/deletejobqueue", { body: { jobQueue: q.jobQueueName }, region: activeRegion, parseJson: true });
        jqCol.setSelectedItems([]);
      } else if (deleteModal.kind === "jd") {
        for (const d of deleteModal.items) await awsRest("batch", "DeregisterJobDefinition", "POST", "/v1/deregisterjobdefinition", { body: { jobDefinition: `${d.jobDefinitionName}:${d.revision}` }, region: activeRegion, parseJson: true });
        jdCol.setSelectedItems([]);
      } else {
        for (const j of deleteModal.items) await awsRest("batch", "TerminateJob", "POST", "/v1/terminatejob", { body: { jobId: j.jobId, reason: "Terminated from AWS Arena console" }, region: activeRegion, parseJson: true });
        jobsCol.setSelectedItems([]);
      }
      notifySuccess(`Updated ${deleteModal.items.length} Batch resource(s)`);
      setDeleteModal(null);
      await qc.invalidateQueries({ queryKey: ["batch"] });
    } catch (e) {
      notifyError("Batch action failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const activeErr = view === "compute-environments" ? ceQ.error : view === "queues" ? jqQ.error : view === "definitions" ? jdQ.error : jobsQ.error;

  if (createMode === "ce") {
    return (
      <AwsCreatePage
        title="Create compute environment"
        iconId="batch"
        service="batch"
        view="compute-environments"
        description="Define real VPC-backed Docker compute resources for AWS Batch jobs."
        submitLabel="Create compute environment"
        loading={busy}
        submitDisabled={!ceName.trim()}
        onCancel={() => setCreateMode("none")}
        onSubmit={() => void handleCreateCE()}
        summary={
          <Container header={<Header variant="h2">Summary</Header>}>
            <KeyValuePairs columns={1} items={[
              { label: "Name", value: ceName.trim() || "—" },
              { label: "Type", value: ceType },
              { label: "Model", value: ceType === "MANAGED" ? ceModel : "—" },
              { label: "Max vCPUs", value: ceType === "MANAGED" ? ceMaxVcpus : "—" },
              { label: "Subnets", value: ceSubnets.length > 0 ? ceSubnets.join(", ") : "Default" },
            ]} />
          </Container>
        }
      >
        <Container header={<Header variant="h2">Compute environment configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="Provisioning model">
              <Tiles
                value={ceType}
                onChange={({ detail }) => setCEType((detail.value as "MANAGED" | "UNMANAGED") || "MANAGED")}
                columns={2}
                items={[
                  { value: "MANAGED", label: "Managed (Fargate / EC2)", description: "Executes job containers with VPC networking and resource limits." },
                  { value: "UNMANAGED", label: "Unmanaged", description: "Self-managed compute capacity." },
                ]}
              />
            </FormField>
            <FormField label="Compute environment name">
              <Input value={ceName} onChange={({ detail }) => setCEName(detail.value)} placeholder="batch-ce-prod" />
            </FormField>
            {ceType === "MANAGED" && (
              <>
                <ColumnLayout columns={2}>
                  <FormField label="Compute type">
                    <Select selectedOption={{ label: ceModel, value: ceModel }} onChange={({ detail }) => setCEModel(detail.selectedOption.value || "FARGATE")} options={[{ label: "FARGATE", value: "FARGATE" }, { label: "EC2", value: "EC2" }]} />
                  </FormField>
                  <FormField label="Max vCPUs">
                    <Input type="number" value={ceMaxVcpus} onChange={({ detail }) => setCEMaxVcpus(detail.value)} />
                  </FormField>
                </ColumnLayout>
                <FormField label="VPC">
                  <AwsVpcSelect vpcs={vpcs} value={ceVpcId} onChange={(v) => { setCEVpcId(v); setCESubnets([]); }} loading={vpcQ.isLoading} allowAll />
                </FormField>
                <FormField label="Subnets">
                  <AwsSubnetMultiselect subnets={subnets} values={ceSubnets} onChange={setCESubnets} vpcId={ceVpcId || undefined} loading={vpcQ.isLoading} />
                </FormField>
                <FormField label="Security groups">
                  <AwsSecurityGroupMultiselect securityGroups={securityGroups} values={ceSgs} onChange={setCESgs} vpcId={ceVpcId || undefined} loading={vpcQ.isLoading} />
                </FormField>
              </>
            )}
            <FormField label="Service role ARN (optional)">
              <Input value={serviceRole} onChange={({ detail }) => setServiceRole(detail.value)} placeholder="arn:aws:iam::111111111111:role/AWSBatchServiceRole" />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  if (createMode === "jq") {
    const ceOptions = ceList.map((c) => ({ label: c.computeEnvironmentName || "", value: c.computeEnvironmentName || "" }));
    return (
      <AwsCreatePage
        title="Create job queue"
        iconId="batch"
        service="batch"
        view="queues"
        submitLabel="Create job queue"
        loading={busy}
        submitDisabled={!jqName.trim()}
        onCancel={() => setCreateMode("none")}
        onSubmit={() => void handleCreateJQ()}
      >
        <Container header={<Header variant="h2">Job queue settings</Header>}>
          <SpaceBetween size="m">
            <FormField label="Queue name">
              <Input value={jqName} onChange={({ detail }) => setJQName(detail.value)} placeholder="default-queue" />
            </FormField>
            <FormField label="Priority">
              <Input type="number" value={jqPriority} onChange={({ detail }) => setJQPriority(detail.value)} />
            </FormField>
            <FormField label="Compute environment">
              <Select
                selectedOption={ceOptions.find((o) => o.value === (jqCE || ceOptions[0]?.value)) ?? null}
                onChange={({ detail }) => setJQCE(detail.selectedOption.value || "")}
                options={ceOptions}
                placeholder="Select compute environment"
              />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  if (createMode === "jd") {
    return (
      <AwsCreatePage
        title="Create job definition"
        iconId="batch"
        service="batch"
        view="definitions"
        submitLabel="Create job definition"
        loading={busy}
        submitDisabled={!jdName.trim() || !jdImage.trim()}
        onCancel={() => setCreateMode("none")}
        onSubmit={() => void handleRegisterJD()}
      >
        <Container header={<Header variant="h2">Container configuration</Header>}>
          <SpaceBetween size="m">
            <FormField label="Job definition name">
              <Input value={jdName} onChange={({ detail }) => setJDName(detail.value)} placeholder="data-processor" />
            </FormField>
            <FormField label="Image" description="Public Docker image or local ECR image (127.0.0.1:5000/...).">
              <Input value={jdImage} onChange={({ detail }) => setJDImage(detail.value)} placeholder="alpine:3.19" />
            </FormField>
            <FormField label="Command" description="Shell command or JSON string array.">
              <Input value={jdCmd} onChange={({ detail }) => setJDCmd(detail.value)} placeholder='echo "hello from batch"' />
            </FormField>
            <ColumnLayout columns={2}>
              <FormField label="vCPUs">
                <Input type="number" value={jdVcpus} onChange={({ detail }) => setJDVcpus(detail.value)} />
              </FormField>
              <FormField label="Memory (MiB)">
                <Input type="number" value={jdMemory} onChange={({ detail }) => setJDMemory(detail.value)} />
              </FormField>
            </ColumnLayout>
            <FormField label="Job Role ARN (optional)" description="Temporary STS credentials injected into the container.">
              <Input value={jdRole} onChange={({ detail }) => setJDRole(detail.value)} placeholder="arn:aws:iam::111111111111:role/BatchJobRole" />
            </FormField>
            <FormField label="Environment variables (KEY=VALUE, one per line)">
              <Textarea rows={3} value={jdEnv} onChange={({ detail }) => setJDEnv(detail.value)} placeholder="ENV=prod&#10;BUCKET=my-bucket" />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  if (createMode === "job") {
    const qOptions = jqList.map((q) => ({ label: q.jobQueueName || "", value: q.jobQueueName || "" }));
    const jdOptions = jdList.filter((d) => d.status === "ACTIVE").map((d) => ({ label: `${d.jobDefinitionName}:${d.revision}`, value: `${d.jobDefinitionName}:${d.revision}` }));
    return (
      <AwsCreatePage
        title="Submit new job"
        iconId="batch"
        service="batch"
        view="jobs"
        submitLabel="Submit job"
        loading={busy}
        submitDisabled={!jobName.trim() || (!jobQueue && qOptions.length === 0) || (!jobDef && jdOptions.length === 0)}
        onCancel={() => setCreateMode("none")}
        onSubmit={() => void handleSubmitJob()}
      >
        <Container header={<Header variant="h2">Job settings</Header>}>
          <SpaceBetween size="m">
            <FormField label="Job name">
              <Input value={jobName} onChange={({ detail }) => setJobName(detail.value)} placeholder="run-etl-01" />
            </FormField>
            <ColumnLayout columns={2}>
              <FormField label="Job queue">
                <Select selectedOption={qOptions.find((o) => o.value === (jobQueue || qOptions[0]?.value)) ?? null} onChange={({ detail }) => setJobQueue(detail.selectedOption.value || "")} options={qOptions} placeholder="Select queue" />
              </FormField>
              <FormField label="Job definition">
                <Select selectedOption={jdOptions.find((o) => o.value === (jobDef || jdOptions[0]?.value)) ?? null} onChange={({ detail }) => setJobDef(detail.selectedOption.value || "")} options={jdOptions} placeholder="Select definition" />
              </FormField>
            </ColumnLayout>
            <FormField label="Command override (optional)">
              <Input value={jobCmdOverride} onChange={({ detail }) => setJobCmdOverride(detail.value)} placeholder="echo override-command" />
            </FormField>
            <ColumnLayout columns={2}>
              <FormField label="Array size" description="> 1 runs parallel child jobs with AWS_BATCH_JOB_ARRAY_INDEX.">
                <Input type="number" value={jobArraySize} onChange={({ detail }) => setJobArraySize(detail.value)} />
              </FormField>
              <FormField label="Depends on Job IDs (comma-separated)">
                <Input value={jobDependsOn} onChange={({ detail }) => setJobDependsOn(detail.value)} placeholder="job-id-1, job-id-2" />
              </FormField>
            </ColumnLayout>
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
              description="AWS Batch compute environments, job queues, definitions, and Docker-backed job execution."
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh compute environments" onClick={() => void ceQ.refetch()} />
                  <ButtonDropdown
                    disabled={ceCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "toggle" && ceCol.selectedItems[0]) void toggleCEState(ceCol.selectedItems[0]);
                      if (detail.id === "delete") setDeleteModal({ kind: "ce", items: [...ceCol.selectedItems] });
                    }}
                    items={[
                      { id: "toggle", text: ceCol.selectedItems[0]?.state === "DISABLED" ? "Enable" : "Disable", disabled: ceCol.selectedItems.length !== 1 },
                      { id: "delete", text: ceCol.selectedItems.length > 1 ? `Delete (${ceCol.selectedItems.length})` : "Delete" },
                    ]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => setCreateMode("ce")}>Create compute environment</Button>
                </SpaceBetween>
              }
            >
              <SpaceBetween direction="horizontal" size="xs"><ServiceIcon id="batch" size="sm" /><span>AWS Batch</span></SpaceBetween>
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
                  <Button iconName="refresh" ariaLabel="Refresh job queues" onClick={() => void jqQ.refetch()} />
                  <ButtonDropdown
                    disabled={jqCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => { if (detail.id === "delete") setDeleteModal({ kind: "jq", items: [...jqCol.selectedItems] }); }}
                    items={[{ id: "delete", text: jqCol.selectedItems.length > 1 ? `Delete (${jqCol.selectedItems.length})` : "Delete" }]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => setCreateMode("jq")}>Create job queue</Button>
                </SpaceBetween>
              }
            >
              <SpaceBetween direction="horizontal" size="xs"><ServiceIcon id="batch" size="sm" /><span>Job queues</span></SpaceBetween>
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
                  <Button iconName="refresh" ariaLabel="Refresh job definitions" onClick={() => void jdQ.refetch()} />
                  <ButtonDropdown
                    disabled={jdCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => { if (detail.id === "deregister") setDeleteModal({ kind: "jd", items: [...jdCol.selectedItems] }); }}
                    items={[{ id: "deregister", text: jdCol.selectedItems.length > 1 ? `Deregister (${jdCol.selectedItems.length})` : "Deregister" }]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => setCreateMode("jd")}>Create job definition</Button>
                </SpaceBetween>
              }
            >
              <SpaceBetween direction="horizontal" size="xs"><ServiceIcon id="batch" size="sm" /><span>Job definitions</span></SpaceBetween>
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
                  <Button iconName="refresh" ariaLabel="Refresh jobs" onClick={() => void jobsQ.refetch()} />
                  <ButtonDropdown
                    disabled={jobsCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => { if (detail.id === "terminate") setDeleteModal({ kind: "jobs", items: [...jobsCol.selectedItems] }); }}
                    items={[{ id: "terminate", text: jobsCol.selectedItems.length > 1 ? `Terminate (${jobsCol.selectedItems.length})` : "Terminate" }]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => setCreateMode("job")}>Submit new job</Button>
                </SpaceBetween>
              }
            >
              <SpaceBetween direction="horizontal" size="xs"><ServiceIcon id="batch" size="sm" /><span>Jobs</span></SpaceBetween>
            </Header>
          }
        />
      )}

      <AwsConfirmDeleteModal
        visible={deleteModal !== null}
        title={deleteModal?.kind === "jobs" ? "Terminate job" : deleteModal?.kind === "jd" ? "Deregister job definition" : deleteModal?.kind === "jq" ? "Delete job queue" : "Delete compute environment"}
        resourceType={deleteModal?.kind === "jobs" ? "job" : deleteModal?.kind === "jd" ? "job definition" : deleteModal?.kind === "jq" ? "job queue" : "compute environment"}
        resourceNames={
          deleteModal?.kind === "ce" ? deleteModal.items.map((x) => x.computeEnvironmentName || "")
            : deleteModal?.kind === "jq" ? deleteModal.items.map((x) => x.jobQueueName || "")
              : deleteModal?.kind === "jd" ? deleteModal.items.map((x) => `${x.jobDefinitionName}:${x.revision}`)
                : deleteModal?.kind === "jobs" ? deleteModal.items.map((x) => x.jobId || x.jobName || "") : []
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
