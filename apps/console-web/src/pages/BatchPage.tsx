import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import { awsRest } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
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
  revision?: number;
  type?: string;
  status?: string;
}

interface BatchJob {
  jobId?: string;
  jobName?: string;
  status?: string;
}

export function BatchPage() {
  const { route, activeRegion } = useConsole();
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

  const ceCol = useResourceCollection({ items: ceQ.data?.computeEnvironments ?? [], filterText: (x) => `${x.computeEnvironmentName || ""} ${x.state || ""}`, resetKey: activeRegion });
  const jqCol = useResourceCollection({ items: jqQ.data?.jobQueues ?? [], filterText: (x) => `${x.jobQueueName || ""} ${x.state || ""}`, resetKey: activeRegion });
  const jdCol = useResourceCollection({ items: jdQ.data?.jobDefinitions ?? [], filterText: (x) => `${x.jobDefinitionName || ""} ${x.type || ""}`, resetKey: activeRegion });
  const jobsCol = useResourceCollection({ items: jobsQ.data?.jobSummaryList ?? [], filterText: (x) => `${x.jobName || ""} ${x.jobId || ""} ${x.status || ""}`, resetKey: activeRegion });

  const [createOpen, setCreateOpen] = useState(false);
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

  const activeErr = view === "compute-environments" ? ceQ.error : view === "queues" ? jqQ.error : view === "definitions" ? jdQ.error : jobsQ.error;

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="AWS Batch compute environments, job queues, definitions, and jobs."
        actions={
          view === "compute-environments" ? (
            <Button variant="primary" onClick={() => setCreateOpen(true)}>Create compute environment</Button>
          ) : (
            <Button iconName="refresh" onClick={() => qc.invalidateQueries({ queryKey: ["batch"] })}>Refresh</Button>
          )
        }
      >
        <SpaceBetween direction="horizontal" size="xs">
          <ServiceIcon id="batch" size="sm" />
          <span>AWS Batch</span>
        </SpaceBetween>
      </Header>

      {activeErr && <AccessDeniedAlert error={activeErr} />}

      {view === "compute-environments" && (
        <Table
          loading={ceQ.isLoading}
          items={ceCol.pageItems}
          trackBy="computeEnvironmentName"
          filter={ceCol.filterControl("Filter compute environments")}
          pagination={ceCol.paginationControl()}
          preferences={ceCol.preferencesControl()}
          empty={<Box textAlign="center" color="text-body-secondary">No compute environments found.</Box>}
          columnDefinitions={[
            { id: "name", header: "Name", cell: (c) => c.computeEnvironmentName || "—" },
            { id: "type", header: "Type", cell: (c) => c.type || "—" },
            { id: "state", header: "State", cell: (c) => <StatusIndicator type="success">{c.state || "ENABLED"}</StatusIndicator> },
            { id: "status", header: "Status", cell: (c) => c.status || "VALID" },
          ]}
        />
      )}
      {view === "queues" && (
        <Table
          loading={jqQ.isLoading}
          items={jqCol.pageItems}
          trackBy="jobQueueName"
          filter={jqCol.filterControl("Filter job queues")}
          pagination={jqCol.paginationControl()}
          preferences={jqCol.preferencesControl()}
          empty={<Box textAlign="center" color="text-body-secondary">No job queues found.</Box>}
          columnDefinitions={[
            { id: "name", header: "Queue name", cell: (q) => q.jobQueueName || "—" },
            { id: "priority", header: "Priority", cell: (q) => q.priority ?? "—" },
            { id: "state", header: "State", cell: (q) => q.state || "ENABLED" },
          ]}
        />
      )}
      {view === "definitions" && (
        <Table
          loading={jdQ.isLoading}
          items={jdCol.pageItems}
          trackBy="jobDefinitionName"
          filter={jdCol.filterControl("Filter job definitions")}
          pagination={jdCol.paginationControl()}
          preferences={jdCol.preferencesControl()}
          empty={<Box textAlign="center" color="text-body-secondary">No job definitions found.</Box>}
          columnDefinitions={[
            { id: "name", header: "Definition name", cell: (d) => d.jobDefinitionName || "—" },
            { id: "rev", header: "Revision", cell: (d) => d.revision ?? "—" },
            { id: "type", header: "Type", cell: (d) => d.type || "container" },
            { id: "status", header: "Status", cell: (d) => d.status || "ACTIVE" },
          ]}
        />
      )}
      {view === "jobs" && (
        <Table
          loading={jobsQ.isLoading}
          items={jobsCol.pageItems}
          trackBy="jobId"
          filter={jobsCol.filterControl("Filter batch jobs")}
          pagination={jobsCol.paginationControl()}
          preferences={jobsCol.preferencesControl()}
          empty={<Box textAlign="center" color="text-body-secondary">No batch jobs found.</Box>}
          columnDefinitions={[
            { id: "id", header: "Job ID", cell: (j) => j.jobId || "—" },
            { id: "name", header: "Name", cell: (j) => j.jobName || "—" },
            { id: "status", header: "Status", cell: (j) => j.status || "—" },
          ]}
        />
      )}

      {createOpen && (
        <Modal
          visible
          onDismiss={() => setCreateOpen(false)}
          header="Create compute environment"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="link" onClick={() => setCreateOpen(false)}>Cancel</Button>
                <Button variant="primary" loading={busy} disabled={!ceName.trim()} onClick={() => void handleCreateCE()}>Create</Button>
              </SpaceBetween>
            </Box>
          }
        >
          <SpaceBetween size="m">
            <FormField label="Compute environment name">
              <Input value={ceName} onChange={({ detail }) => setCEName(detail.value)} placeholder="batch-ce-1" />
            </FormField>
            <FormField label="Service role ARN">
              <Input value={serviceRole} onChange={({ detail }) => setServiceRole(detail.value)} placeholder="arn:aws:iam::111111111111:role/AWSBatchServiceRole" />
            </FormField>
          </SpaceBetween>
        </Modal>
      )}
    </SpaceBetween>
  );
}
