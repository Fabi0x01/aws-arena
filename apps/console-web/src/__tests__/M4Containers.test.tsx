import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ConsoleProvider } from "../context/ConsoleContext";
import { SERVICE_CATEGORIES, SERVICE_CATALOG } from "../serviceCatalog";
import { ECRPage } from "../pages/ECRPage";
import { ECSPage } from "../pages/ECSPage";
import { EKSPage } from "../pages/EKSPage";

function wrap(node: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ConsoleProvider regions={["us-east-1"]}>{node}</ConsoleProvider>
    </QueryClientProvider>,
  );
}

describe("Milestone 4 Containers Console UI", () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });

  it("registers Containers category with ECR, ECS, and EKS in serviceCatalog", () => {
    expect(SERVICE_CATEGORIES).toContain("Containers");
    for (const id of ["ecr", "ecs", "eks"]) {
      const svc = SERVICE_CATALOG.find((s) => s.id === id);
      expect(svc).toBeDefined();
      expect(svc?.category).toBe("Containers");
    }
  });

  it("renders ECRPage cleanly with repositories", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response(
        JSON.stringify({
          registry_endpoint: "127.0.0.1:5000",
          repositories: [
            {
              repositoryArn: "arn:aws:ecr:us-east-1:111111111111:repository/demo/web",
              registryId: "111111111111",
              repositoryName: "demo/web",
              repositoryUri: "127.0.0.1:5000/111111111111/demo/web",
              createdAt: 1700000000,
              imageTagMutability: "MUTABLE",
            },
          ],
          images: { "demo/web": [] },
          policies: {},
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      ),
    );
    wrap(<ECRPage />);
    await waitFor(() => expect(screen.getByText("demo/web")).toBeInTheDocument());
  });

  it("renders ECSPage cleanly with clusters", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response(
        JSON.stringify({
          clusters: [
            {
              clusterArn: "arn:aws:ecs:us-east-1:111111111111:cluster/web",
              clusterName: "web",
              status: "ACTIVE",
              runningTasksCount: 1,
              pendingTasksCount: 0,
              activeServicesCount: 1,
            },
          ],
          services: [],
          tasks: [],
          task_definitions: [],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      ),
    );
    wrap(<ECSPage />);
    await waitFor(() => expect(screen.getByText("web")).toBeInTheDocument());
  });

  it("renders EKSPage cleanly with clusters", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response(
        JSON.stringify({
          clusters: [
            {
              name: "demo-eks",
              arn: "arn:aws:eks:us-east-1:111111111111:cluster/demo-eks",
              version: "1.32",
              endpoint: "https://127.0.0.1:64431",
              roleArn: "arn:aws:iam::111111111111:role/ArenaAdmin",
              status: "ACTIVE",
            },
          ],
          nodegroups: [],
          access_entries: [],
          policies: [],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      ),
    );
    wrap(<EKSPage />);
    await waitFor(() => expect(screen.getByText("demo-eks")).toBeInTheDocument());
  });
});
