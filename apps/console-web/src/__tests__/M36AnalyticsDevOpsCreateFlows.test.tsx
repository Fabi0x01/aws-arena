import { fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ConsoleProvider } from "../context/ConsoleContext";
import { CloudFormationPage } from "../pages/CloudFormationPage";
import { CodePipelinePage } from "../pages/CodePipelinePage";
import { CloudWatchPage } from "../pages/CloudWatchPage";
import { SSMPage } from "../pages/SSMPage";
import { GluePage } from "../pages/GluePage";
import { OpenSearchPage } from "../pages/OpenSearchPage";
import { CodeCommitPage } from "../pages/CodeCommitPage";
import { CodeBuildPage } from "../pages/CodeBuildPage";
import { BillingPage } from "../pages/BillingPage";

function wrap(ui: React.ReactElement, hash: string) {
  window.location.hash = hash;
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ConsoleProvider regions={["us-east-1"]}>{ui}</ConsoleProvider>
    </QueryClientProvider>,
  );
}

function jsonResp(data: unknown, status = 200) {
  return new Response(JSON.stringify(data), { status, headers: { "Content-Type": "application/json" } });
}

describe("M36 Analytics, DevTools, Observability, and Management full-page create flows", () => {
  beforeEach(() => {
    window.localStorage.clear();
    vi.restoreAllMocks();
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.includes("/api/console/preferences")) return jsonResp({});
        if (url.includes("/api/console/cloudformation/overview")) return jsonResp({ stacks: [], errors: {} });
        if (url.includes("/api/console/codepipeline/overview")) return jsonResp({ pipelines: [], errors: {} });
        if (url.includes("/api/console/codebuild/overview")) return jsonResp({ projects: [], builds: [], errors: {} });
        if (url.includes("/api/console/codecommit/overview")) return jsonResp({ repositories: [], errors: {} });
        if (url.includes("/api/console/cloudwatch/overview")) return jsonResp({ log_groups: [], metrics: [], alarms: [], dashboards: [], errors: {} });
        if (url.includes("/api/console/ops/overview")) return jsonResp({ instances: [], parameters: [] });
        if (url.includes("/api/console/glue/overview")) return jsonResp({ databases: [], tables: [], crawlers: [], jobs: [], errors: {} });
        if (url.includes("/api/console/opensearch/overview")) return jsonResp({ domains: [], errors: {} });
        if (url.includes("/api/console/iam/overview")) return jsonResp({ roles: [{ name: "role1", arn: "arn:aws:iam::111111111111:role/role1" }] });
        if (url.includes("/api/console/s3/buckets")) return jsonResp({ xml: "<ListAllMyBucketsResult/>" });
        if (url.includes("/api/console/proxy")) return jsonResp({ Budgets: [] });
        return jsonResp({});
      }),
    );
  });

  it("CloudFormationPage opens 4-step Create stack Wizard", async () => {
    wrap(<CloudFormationPage />, "#cloudformation/stacks");
    fireEvent.click((await screen.findAllByRole("button", { name: "Create stack" }))[0]);
    expect((await screen.findAllByText("Specify template")).length).toBeGreaterThanOrEqual(1);
    expect(screen.getAllByText("Specify stack details").length).toBeGreaterThanOrEqual(1);
    expect(screen.getAllByText("Configure stack options").length).toBeGreaterThanOrEqual(1);
    expect(screen.getAllByText("Review and submit").length).toBeGreaterThanOrEqual(1);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("CodePipelinePage opens 4-step Create pipeline Wizard", async () => {
    wrap(<CodePipelinePage />, "#codepipeline/pipelines");
    fireEvent.click((await screen.findAllByRole("button", { name: "Create pipeline" }))[0]);
    expect((await screen.findAllByText("Choose pipeline settings")).length).toBeGreaterThanOrEqual(1);
    expect(screen.getAllByText("Add source stage").length).toBeGreaterThanOrEqual(1);
    expect(screen.getAllByText("Add build stage").length).toBeGreaterThanOrEqual(1);
    expect(screen.getAllByText("Review and create").length).toBeGreaterThanOrEqual(1);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("CloudWatchPage, SSMPage, and BillingPage open full-page create forms", async () => {
    const r1 = wrap(<CloudWatchPage />, "#cloudwatch/alarms");
    fireEvent.click((await screen.findAllByRole("button", { name: "Create alarm" }))[0]);
    expect(await screen.findByText("Create metric alarm")).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    r1.unmount();

    const r2 = wrap(<SSMPage onOpenShell={() => {}} />, "#ssm/parameter-store");
    fireEvent.click((await screen.findAllByRole("button", { name: "Create parameter" }))[0]);
    expect(await screen.findByRole("radio", { name: /SecureString/i })).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    r2.unmount();

    wrap(<BillingPage />, "#billing/budgets");
    fireEvent.click((await screen.findAllByRole("button", { name: "Create budget" }))[0]);
    expect(await screen.findByText("Create cost budget")).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("GluePage, OpenSearchPage, CodeCommitPage, and CodeBuildPage open full-page create forms", async () => {
    const r1 = wrap(<GluePage />, "#glue/databases");
    fireEvent.click((await screen.findAllByRole("button", { name: "Add database" }))[0]);
    expect(await screen.findByText("Database details")).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    r1.unmount();

    const r2 = wrap(<OpenSearchPage />, "#opensearch/domains");
    fireEvent.click((await screen.findAllByRole("button", { name: "Create domain" }))[0]);
    expect(await screen.findByText("Domain summary")).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    r2.unmount();

    const r3 = wrap(<CodeCommitPage />, "#codecommit/repositories");
    fireEvent.click((await screen.findAllByRole("button", { name: "Create repository" }))[0]);
    expect(await screen.findByText("Repository settings")).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    r3.unmount();

    wrap(<CodeBuildPage />, "#codebuild/projects");
    fireEvent.click((await screen.findAllByRole("button", { name: "Create build project" }))[0]);
    expect(await screen.findByText("Project configuration")).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });
});
