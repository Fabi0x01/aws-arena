import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ConsoleProvider, useConsole } from "../context/ConsoleContext";
import { CodeCommitPage } from "../pages/CodeCommitPage";
import { CodeBuildPage } from "../pages/CodeBuildPage";
import { CodePipelinePage } from "../pages/CodePipelinePage";
import { CodeDeployPage } from "../pages/CodeDeployPage";
import { SESPage } from "../pages/SESPage";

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

describe("M31 DevTools & SES AWS Console Fidelity", () => {
  let proxyCalls: Array<{ service?: string; action?: string; path?: string; method?: string }>;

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
        if (url.includes("/api/console/iam/overview")) return jsonResp({ roles: [] });
        if (url.includes("/api/console/s3/buckets")) return jsonResp({ xml: "<ListAllMyBucketsResult/>" });
        if (url.includes("/api/console/codecommit/overview")) {
          return jsonResp({
            repositories: [
              { repositoryName: "repo-1", repositoryDescription: "Primary repo", defaultBranch: "main", cloneUrlHttp: "https://git-codecommit.us-east-1.amazonaws.com/v1/repos/repo-1" },
              { repositoryName: "repo-2", repositoryDescription: "Secondary repo", defaultBranch: "main" },
            ],
            errors: {},
          });
        }
        if (url.includes("/api/console/codecommit/repo")) {
          return jsonResp({ branches: ["main"], active_branch: "main", commit: null, folder: { subFolders: [], files: [] }, errors: {} });
        }
        if (url.includes("/api/console/codebuild/overview")) {
          return jsonResp({
            projects: [
              { name: "build-1", source: { type: "NO_SOURCE" }, environment: { image: "aws/codebuild/standard:7.0" }, serviceRole: "arn:aws:iam::111111111111:role/cb" },
              { name: "build-2", source: { type: "CODECOMMIT" }, environment: { image: "aws/codebuild/standard:7.0" }, serviceRole: "arn:aws:iam::111111111111:role/cb" },
            ],
            builds: [
              { id: "build-1:abc", projectName: "build-1", buildStatus: "SUCCEEDED", currentPhase: "COMPLETED", phases: [] },
            ],
            errors: {},
          });
        }
        if (url.includes("/api/console/codepipeline/overview")) {
          return jsonResp({
            pipelines: [
              { summary: { name: "pipe-1", version: 1 }, definition: { name: "pipe-1", stages: [{ name: "Source", actions: [] }] }, state: { stageStates: [] }, executions: [] },
              { summary: { name: "pipe-2", version: 1 }, definition: { name: "pipe-2", stages: [{ name: "Source", actions: [] }] }, state: { stageStates: [] }, executions: [] },
            ],
            errors: {},
          });
        }
        if (url.includes("/api/console/proxy")) {
          const req = JSON.parse(bodyText || "{}");
          proxyCalls.push(req);
          if (req.service === "codedeploy") {
            if (req.action === "ListApplications") return jsonResp({ applications: ["web-service-app", "api-service-app"] });
            if (req.action === "ListDeployments") return jsonResp({ deployments: ["d-123456"] });
          }
          if (req.service === "ses") {
            if (req.action === "ListEmailIdentities") {
              return jsonResp({
                EmailIdentities: [
                  { IdentityName: "noreply@arena.local", IdentityType: "EMAIL_ADDRESS", SendingEnabled: true },
                  { IdentityName: "alerts@arena.local", IdentityType: "EMAIL_ADDRESS", SendingEnabled: true },
                ],
              });
            }
            if (req.action === "ListConfigurationSets") {
              return jsonResp({ ConfigurationSets: ["transactional"] });
            }
          }
          return jsonResp({});
        }
        return jsonResp({});
      }),
    );
  });

  it("CodeCommitPage supports PropertyFilter and bulk delete confirmation modal", async () => {
    wrap(<CodeCommitPage />, "#codecommit/repositories");
    expect(await screen.findByText("repo-1")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter repositories")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /Select repo-1/i }));
    fireEvent.click(screen.getByRole("checkbox", { name: /Select repo-2/i }));
    fireEvent.click(screen.getAllByRole("button", { name: "Actions" })[0]);
    fireEvent.click((await screen.findAllByRole("menuitem", { name: /Delete \(2\)/i }))[0]);
    const dlg = await screen.findByRole("dialog", { name: "Delete repositories" });
    fireEvent.change(within(dlg).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(dlg).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(proxyCalls.filter((c) => c.service === "codecommit" && c.action === "DeleteRepository").length).toBe(2));
  });

  it("CodeBuildPage and CodePipelinePage support PropertyFilter and bulk delete confirmation modals", async () => {
    const r1 = wrap(<CodeBuildPage />, "#codebuild/projects");
    expect(await screen.findByText("build-1")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter build projects")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /Select build-1/i }));
    fireEvent.click(screen.getByRole("checkbox", { name: /Select build-2/i }));
    fireEvent.click(screen.getAllByRole("button", { name: "Actions" })[0]);
    fireEvent.click((await screen.findAllByRole("menuitem", { name: /Delete \(2\)/i }))[0]);
    const dlg1 = await screen.findByRole("dialog", { name: "Delete build projects" });
    fireEvent.change(within(dlg1).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(dlg1).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(proxyCalls.filter((c) => c.service === "codebuild" && c.action === "DeleteProject").length).toBe(2));
    r1.unmount();

    wrap(<CodePipelinePage />, "#codepipeline/pipelines");
    expect(await screen.findByText("pipe-1")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter pipelines")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /Select pipe-1/i }));
    fireEvent.click(screen.getByRole("checkbox", { name: /Select pipe-2/i }));
    fireEvent.click(screen.getAllByRole("button", { name: "Actions" })[0]);
    fireEvent.click((await screen.findAllByRole("menuitem", { name: /Delete \(2\)/i }))[0]);
    const dlg2 = await screen.findByRole("dialog", { name: "Delete pipelines" });
    fireEvent.change(within(dlg2).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(dlg2).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(proxyCalls.filter((c) => c.service === "codepipeline" && c.action === "DeletePipeline").length).toBe(2));
  });

  it("CodeDeployPage is elevated with PropertyFilter, SplitPanel, and bulk delete modal", async () => {
    wrap(<CodeDeployPage />, "#codedeploy/applications");
    expect(await screen.findByText("web-service-app")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter applications")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /Select web-service-app/i }));
    await waitFor(() => expect(screen.getByTestId("split-panel-host")).toBeInTheDocument());
    expect(screen.getByText("Application: web-service-app")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /Select api-service-app/i }));
    fireEvent.click(screen.getAllByRole("button", { name: "Actions" })[0]);
    fireEvent.click((await screen.findAllByRole("menuitem", { name: /Delete \(2\)/i }))[0]);
    const dlg = await screen.findByRole("dialog", { name: "Delete CodeDeploy applications" });
    fireEvent.change(within(dlg).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(dlg).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(proxyCalls.filter((c) => c.service === "codedeploy" && c.action === "DeleteApplication").length).toBe(2));
  });

  it("SESPage is elevated with PropertyFilter, SplitPanel, and bulk delete modal", async () => {
    wrap(<SESPage />, "#ses/identities");
    expect(await screen.findByText("noreply@arena.local")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter identities")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /Select noreply@arena.local/i }));
    await waitFor(() => expect(screen.getByTestId("split-panel-host")).toBeInTheDocument());
    expect(screen.getByText("Identity: noreply@arena.local")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /Select alerts@arena.local/i }));
    fireEvent.click(screen.getAllByRole("button", { name: "Actions" })[0]);
    fireEvent.click((await screen.findAllByRole("menuitem", { name: /Delete \(2\)/i }))[0]);
    const dlg = await screen.findByRole("dialog", { name: "Delete email identities" });
    fireEvent.change(within(dlg).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(dlg).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(proxyCalls.filter((c) => c.service === "ses" && c.action === "DeleteEmailIdentity").length).toBe(2));
  });
});
