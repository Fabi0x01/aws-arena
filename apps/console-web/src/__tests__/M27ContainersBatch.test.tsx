import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ConsoleProvider, useConsole } from "../context/ConsoleContext";
import { ECRPage } from "../pages/ECRPage";
import { ECSPage } from "../pages/ECSPage";
import { EKSPage } from "../pages/EKSPage";
import { BatchPage } from "../pages/BatchPage";

function SplitPanelHost() {
  const { splitPanel, splitPanelOpen } = useConsole();
  if (!splitPanel || !splitPanelOpen) return null;
  return (
    <section data-testid="split-panel-host">
      <h3>{splitPanel.header}</h3>
      {splitPanel.content}
    </section>
  );
}

function wrap(ui: React.ReactElement, hash: string) {
  window.location.hash = hash;
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ConsoleProvider regions={["us-east-1"]}>
        {ui}
        <SplitPanelHost />
      </ConsoleProvider>
    </QueryClientProvider>,
  );
}

function jsonResp(data: unknown, status = 200) {
  return new Response(JSON.stringify(data), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

describe("M27 Containers & Batch AWS Console Fidelity", () => {
  let proxyCalls: Array<{ service?: string; action?: string; path?: string; method?: string; body?: unknown }>;

  beforeEach(() => {
    window.localStorage.clear();
    proxyCalls = [];
    vi.restoreAllMocks();
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        const bodyText = typeof init?.body === "string" ? init.body : "";
        if (url.includes("/api/console/preferences")) return jsonResp({});
        if (url.includes("/api/console/ecr/overview")) {
          return jsonResp({
            registry_endpoint: "127.0.0.1:5000",
            repositories: [
              {
                repositoryArn: "arn:aws:ecr:us-east-1:111111111111:repository/app/web",
                registryId: "111111111111",
                repositoryName: "app/web",
                repositoryUri: "127.0.0.1:5000/111111111111/app/web",
                createdAt: 1700000000,
                imageTagMutability: "IMMUTABLE",
                imageScanningConfiguration: { scanOnPush: true },
              },
              {
                repositoryArn: "arn:aws:ecr:us-east-1:111111111111:repository/app/api",
                registryId: "111111111111",
                repositoryName: "app/api",
                repositoryUri: "127.0.0.1:5000/111111111111/app/api",
                createdAt: 1700000100,
                imageTagMutability: "MUTABLE",
                imageScanningConfiguration: { scanOnPush: false },
              },
            ],
            images: { "app/web": [], "app/api": [] },
            policies: {},
            lifecycle_policies: {},
            tags: {},
          });
        }
        if (url.includes("/api/console/ecs/overview")) {
          return jsonResp({
            clusters: [
              { clusterArn: "arn:aws:ecs:us-east-1:111111111111:cluster/c1", clusterName: "c1", status: "ACTIVE", runningTasksCount: 1, pendingTasksCount: 0, activeServicesCount: 1 },
              { clusterArn: "arn:aws:ecs:us-east-1:111111111111:cluster/c2", clusterName: "c2", status: "ACTIVE", runningTasksCount: 0, pendingTasksCount: 0, activeServicesCount: 0 },
            ],
            services: [],
            tasks: [],
            task_definitions: [
              { taskDefinitionArn: "arn:aws:ecs:us-east-1:111111111111:task-definition/web:1", family: "web", revision: 1, status: "ACTIVE", cpu: "256", memory: "512", containerDefinitions: [{ name: "app", image: "nginx:1.25" }] },
              { taskDefinitionArn: "arn:aws:ecs:us-east-1:111111111111:task-definition/api:1", family: "api", revision: 1, status: "ACTIVE", cpu: "512", memory: "1024", containerDefinitions: [{ name: "api", image: "node:22" }] },
            ],
            families: ["api", "web"],
          });
        }
        if (url.includes("/api/console/eks/overview")) {
          return jsonResp({
            clusters: [
              {
                name: "k1",
                arn: "arn:aws:eks:us-east-1:111111111111:cluster/k1",
                version: "1.32",
                endpoint: "https://127.0.0.1:64431",
                roleArn: "arn:aws:iam::111111111111:role/EksRole",
                status: "ACTIVE",
                resourcesVpcConfig: { endpointPublicAccess: true, endpointPrivateAccess: false },
              },
              {
                name: "k2",
                arn: "arn:aws:eks:us-east-1:111111111111:cluster/k2",
                version: "1.31",
                endpoint: "https://127.0.0.1:64432",
                roleArn: "arn:aws:iam::111111111111:role/EksRole",
                status: "ACTIVE",
                resourcesVpcConfig: { endpointPublicAccess: true, endpointPrivateAccess: false },
              },
            ],
            nodegroups: [],
            access_entries: [],
            policies: [],
            addons: [],
          });
        }
        if (url.includes("/workloads")) {
          return jsonResp({ nodes: [], pods: [], services: [] });
        }
        if (url.includes("/api/console/proxy")) {
          const req = JSON.parse(bodyText || "{}");
          proxyCalls.push(req);
          if (req.service === "batch" && req.path === "/v1/describecomputeenvironments") {
            return jsonResp({
              computeEnvironments: [
                { computeEnvironmentName: "batch-ce-1", computeEnvironmentArn: "arn:aws:batch:us-east-1:111111111111:compute-environment/batch-ce-1", type: "MANAGED", state: "ENABLED", status: "VALID" },
                { computeEnvironmentName: "batch-ce-2", computeEnvironmentArn: "arn:aws:batch:us-east-1:111111111111:compute-environment/batch-ce-2", type: "UNMANAGED", state: "ENABLED", status: "VALID" },
              ],
            });
          }
          if (req.service === "batch" && req.path === "/v1/listjobs") {
            return jsonResp({
              jobSummaryList: [
                { jobId: "job-111", jobName: "etl-daily", status: "RUNNING" },
                { jobId: "job-222", jobName: "etl-hourly", status: "SUBMITTED" },
              ],
            });
          }
          return jsonResp({});
        }
        return jsonResp({});
      }),
    );
  });

  it("ECRPage supports PropertyFilter, 2-tab View push commands modal, and bulk delete modal", async () => {
    wrap(<ECRPage />, "#ecr/repositories");
    expect(await screen.findByText("app/web")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter repositories")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("checkbox", { name: /Select app\/web/i }));
    fireEvent.click(screen.getByRole("button", { name: "View push commands" }));
    const pushDialog = await screen.findByRole("dialog", { name: /Push commands for app\/web/i });
    expect(within(pushDialog).getByRole("tab", { name: "macOS / Linux" })).toBeInTheDocument();
    expect(within(pushDialog).getByRole("tab", { name: "Windows (PowerShell)" })).toBeInTheDocument();
    fireEvent.click(within(pushDialog).getByRole("button", { name: /Close/i }));

    fireEvent.click(screen.getByRole("checkbox", { name: /Select app\/api/i }));
    fireEvent.click(screen.getAllByRole("button", { name: "Actions" })[0]);
    fireEvent.click((await screen.findAllByRole("menuitem", { name: /Delete \(2\)/i }))[0]);
    const dialog = await screen.findByRole("dialog", { name: "Delete repositories" });
    fireEvent.change(within(dialog).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));
    await waitFor(() =>
      expect(proxyCalls.filter((c) => c.service === "ecr" && c.action === "DeleteRepository").length).toBe(2),
    );
  });

  it("ECSPage supports PropertyFilter and bulk delete/deregister modals", async () => {
    const r1 = wrap(<ECSPage />, "#ecs/clusters");
    expect(await screen.findByText("c1")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter clusters")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /cluster\/c1/i }));
    fireEvent.click(screen.getByRole("checkbox", { name: /cluster\/c2/i }));
    fireEvent.click(screen.getAllByRole("button", { name: "Actions" })[0]);
    fireEvent.click((await screen.findAllByRole("menuitem", { name: /Delete clusters \(2\)/i }))[0]);
    const clusterDlg = await screen.findByRole("dialog", { name: "Delete clusters" });
    fireEvent.change(within(clusterDlg).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(clusterDlg).getByRole("button", { name: "Delete" }));
    await waitFor(() =>
      expect(proxyCalls.filter((c) => c.service === "ecs" && c.action === "DeleteCluster").length).toBe(2),
    );
    r1.unmount();

    wrap(<ECSPage />, "#ecs/task-definitions");
    expect(await screen.findByText("web:1")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter task definitions")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /task-definition\/web:1/i }));
    fireEvent.click(screen.getByRole("checkbox", { name: /task-definition\/api:1/i }));
    fireEvent.click(screen.getAllByRole("button", { name: "Actions" })[0]);
    fireEvent.click((await screen.findAllByRole("menuitem", { name: /Deregister \(2\)/i }))[0]);
    const tdDlg = await screen.findByRole("dialog", { name: "Deregister task definitions" });
    fireEvent.change(within(tdDlg).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(tdDlg).getByRole("button", { name: "Deregister" }));
    await waitFor(() =>
      expect(proxyCalls.filter((c) => c.service === "ecs" && c.action === "DeregisterTaskDefinition").length).toBe(2),
    );
  });

  it("EKSPage supports PropertyFilter, copyable endpoint, Actions menu, and bulk delete modal", async () => {
    wrap(<EKSPage />, "#eks/clusters");
    expect(await screen.findByText("k1")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter clusters")).toBeInTheDocument();
    expect(screen.getByText("https://127.0.0.1:64431")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("checkbox", { name: /Select k1/i }));
    fireEvent.click(screen.getByRole("checkbox", { name: /Select k2/i }));
    fireEvent.click(screen.getAllByRole("button", { name: "Actions" })[0]);
    fireEvent.click((await screen.findAllByRole("menuitem", { name: /Delete clusters \(2\)/i }))[0]);
    const dialog = await screen.findByRole("dialog", { name: "Delete clusters" });
    fireEvent.change(within(dialog).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));
    await waitFor(() =>
      expect(proxyCalls.filter((c) => c.service === "eks" && c.action === "DeleteCluster").length).toBe(2),
    );
  });

  it("BatchPage supports PropertyFilter, SplitPanel detail, and bulk delete/terminate modals", async () => {
    const r1 = wrap(<BatchPage />, "#batch/compute-environments");
    expect(await screen.findByText("batch-ce-1")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter compute environments")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("checkbox", { name: /Select batch-ce-1/i }));
    await waitFor(() => expect(screen.getByTestId("split-panel-host")).toBeInTheDocument());
    expect(screen.getByText("Compute environment: batch-ce-1")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("checkbox", { name: /Select batch-ce-2/i }));
    fireEvent.click(screen.getAllByRole("button", { name: "Actions" })[0]);
    fireEvent.click((await screen.findAllByRole("menuitem", { name: /Delete \(2\)/i }))[0]);
    const ceDlg = await screen.findByRole("dialog", { name: "Delete compute environment" });
    fireEvent.change(within(ceDlg).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(ceDlg).getByRole("button", { name: "Delete" }));
    await waitFor(() =>
      expect(proxyCalls.filter((c) => c.service === "batch" && c.action === "DeleteComputeEnvironment").length).toBe(2),
    );
    r1.unmount();

    wrap(<BatchPage />, "#batch/jobs");
    expect(await screen.findByText("job-111")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter batch jobs")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /Select job-111/i }));
    fireEvent.click(screen.getByRole("checkbox", { name: /Select job-222/i }));
    fireEvent.click(screen.getAllByRole("button", { name: "Actions" })[0]);
    fireEvent.click((await screen.findAllByRole("menuitem", { name: /Terminate \(2\)/i }))[0]);
    const jobDlg = await screen.findByRole("dialog", { name: "Terminate job" });
    fireEvent.change(within(jobDlg).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(jobDlg).getByRole("button", { name: "Terminate" }));
    await waitFor(() =>
      expect(proxyCalls.filter((c) => c.service === "batch" && c.action === "TerminateJob").length).toBe(2),
    );
  });
});
