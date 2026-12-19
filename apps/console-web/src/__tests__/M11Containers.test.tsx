import { describe, expect, it, vi, beforeEach } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ConsoleProvider } from "../context/ConsoleContext";
import { ECRPage } from "../pages/ECRPage";
import { ECSPage } from "../pages/ECSPage";
import { EKSPage } from "../pages/EKSPage";

function wrap(ui: React.ReactElement, hash: string) {
  window.location.hash = hash;
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ConsoleProvider regions={["us-east-1"]}>
        {ui}
      </ConsoleProvider>
    </QueryClientProvider>,
  );
}

describe("M11 Containers & Kubernetes parity", () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    vi.stubGlobal("fetch", vi.fn(async (url: string) => {
      const json = (data: unknown) => ({
        ok: true,
        status: 200,
        headers: new Headers({ "Content-Type": "application/json" }),
        json: async () => data,
        text: async () => JSON.stringify(data),
      });
      if (url.includes("/api/console/ecr/overview")) {
        return json({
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
          ],
          images: {
            "app/web": [
              {
                registryId: "111111111111",
                repositoryName: "app/web",
                imageDigest: "sha256:abcdef1234567890abcdef1234567890",
                imageTags: ["vuln-1"],
                imageSizeInBytes: 2048,
                imagePushedAt: 1700000000,
                imageScanStatus: { status: "COMPLETE" },
                imageScanFindingsSummary: { imageScanCompletedAt: 1700000000, findingSeverityCounts: { MEDIUM: 1 } },
              },
            ],
          },
          policies: {},
          lifecycle_policies: { "app/web": '{"rules":[{"rulePriority":1}]}' },
          tags: { "app/web": { env: "m11" } },
        });
      }
      if (url.includes("/api/console/ecs/overview")) {
        return json({
          clusters: [{ clusterArn: "arn:aws:ecs:us-east-1:111111111111:cluster/c1", clusterName: "c1", status: "ACTIVE", runningTasksCount: 1, pendingTasksCount: 0, activeServicesCount: 1, tags: [{ key: "team", value: "platform" }] }],
          services: [{ serviceArn: "arn:aws:ecs:us-east-1:111111111111:service/c1/api", serviceName: "api", clusterArn: "arn:aws:ecs:us-east-1:111111111111:cluster/c1", taskDefinition: "arn:aws:ecs:us-east-1:111111111111:task-definition/web:1", desiredCount: 1, runningCount: 1, pendingCount: 0, launchType: "FARGATE", status: "ACTIVE", enableExecuteCommand: true, events: [{ id: "e1", createdAt: 1700000000, message: "(service api) created with desiredCount=1." }] }],
          tasks: [{ taskArn: "arn:aws:ecs:us-east-1:111111111111:task/c1/task1234567890", clusterArn: "arn:aws:ecs:us-east-1:111111111111:cluster/c1", taskDefinitionArn: "arn:aws:ecs:us-east-1:111111111111:task-definition/web:1", lastStatus: "RUNNING", desiredStatus: "RUNNING", enableExecuteCommand: true, createdAt: 1700000000 }],
          task_definitions: [{ taskDefinitionArn: "arn:aws:ecs:us-east-1:111111111111:task-definition/web:1", family: "web", revision: 1, status: "ACTIVE", networkMode: "awsvpc", cpu: "256", memory: "512", containerDefinitions: [{ name: "app", image: "nginx:1.25-alpine" }] }],
          families: ["web"],
        });
      }
      if (url.includes("/api/console/eks/overview")) {
        return json({
          clusters: [{
            name: "k1", arn: "arn:aws:eks:us-east-1:111111111111:cluster/k1", version: "1.32",
            endpoint: "https://127.0.0.1:64431", roleArn: "arn:aws:iam::111111111111:role/EksRole", status: "ACTIVE",
            identity: { oidc: { issuer: "https://oidc.eks.us-east-1.amazonaws.com/id/ABCDEF123456" } },
            resourcesVpcConfig: { endpointPublicAccess: true, endpointPrivateAccess: false },
            tags: { env: "k8s" },
          }],
          nodegroups: [{ nodegroupName: "ng1", nodegroupArn: "arn:aws:eks:us-east-1:111111111111:nodegroup/k1/ng1/1", clusterName: "k1", version: "1.32", status: "ACTIVE", nodeRole: "r", scalingConfig: { minSize: 1, desiredSize: 1, maxSize: 2 } }],
          access_entries: [{ clusterName: "k1", principalArn: "arn:aws:iam::111111111111:role/Dev", accessEntryArn: "ae1", username: "dev" }],
          policies: [{ policyArn: "arn:aws:eks::aws:cluster-access-policy/AmazonEKSViewPolicy", accessScope: { type: "cluster" }, clusterName: "k1", principalArn: "arn:aws:iam::111111111111:role/Dev" }],
          addons: [{ addonName: "coredns", clusterName: "k1", addonVersion: "v1.11.3-eksbuild.1", status: "ACTIVE", addonArn: "ad1", createdAt: 1700000000, modifiedAt: 1700000000 }],
        });
      }
      if (url.includes("/workloads")) {
        return json({
          nodes: [{ name: "node-1", status: "Ready", roles: "control-plane", version: "v1.32.2" }],
          pods: [{ namespace: "kube-system", name: "coredns-1", status: "Running", ready: "1/1", node: "node-1" }],
          services: [],
        });
      }
      if (url.includes("/logs")) {
        return json({ logs: "coredns ready", tail: 200 });
      }
      return json({});
    }));
  });

  it("renders ECR repo settings, lifecycle policy, scan status, and tags", async () => {
    wrap(<ECRPage />, "#ecr/repositories");
    await waitFor(() => expect(screen.getByText("app/web")).toBeTruthy());
    fireEvent.click(screen.getByText("app/web"));
    await waitFor(() => expect(screen.getByText("Lifecycle policy")).toBeTruthy());
    expect(screen.getByText("Settings")).toBeTruthy();
    expect(screen.getByText("Tags (1)")).toBeTruthy();
    expect(screen.getByText("vuln-1")).toBeTruthy();
  });

  it("renders ECS clusters with service events and triggers Exec shell callback", async () => {
    const onOpenShell = vi.fn();
    wrap(<ECSPage onOpenShell={onOpenShell} />, "#ecs/clusters");
    await waitFor(() => expect(screen.getByText("c1")).toBeTruthy());
    fireEvent.click(screen.getByText("c1"));
    await waitFor(() => expect(screen.getByText("api")).toBeTruthy());
    fireEvent.click(screen.getByText("Tasks (1)"));
    await waitFor(() => expect(screen.getByText("Exec shell")).toBeTruthy());
    fireEvent.click(screen.getByText("Exec shell"));
    expect(onOpenShell).toHaveBeenCalledWith(expect.objectContaining({ path: "/ws/terminal/ecs/task1234567890" }));
  });

  it("renders EKS OIDC URL, Add-ons tab, Disassociate policy button, and Tags tab", async () => {
    wrap(<EKSPage />, "#eks/clusters");
    await waitFor(() => expect(screen.getByText("k1")).toBeTruthy());
    fireEvent.click(screen.getByText("k1"));
    await waitFor(() => expect(screen.getByText("OIDC provider URL")).toBeTruthy());
    expect(screen.getByText("Add-ons (1)")).toBeTruthy();
    expect(screen.getByText("Tags (1)")).toBeTruthy();
    fireEvent.click(screen.getByText("Access (1)"));
    await waitFor(() => expect(screen.getByText("Disassociate AmazonEKSViewPolicy")).toBeTruthy());
  });
});
