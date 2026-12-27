import { describe, expect, it, vi, beforeEach, afterEach } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ConsoleProvider, useConsole } from "../context/ConsoleContext";
import { GluePage } from "../pages/GluePage";
import { AthenaPage } from "../pages/AthenaPage";
import { OpenSearchPage } from "../pages/OpenSearchPage";
import { CodeCommitPage } from "../pages/CodeCommitPage";
import { CodeBuildPage } from "../pages/CodeBuildPage";
import { CodePipelinePage } from "../pages/CodePipelinePage";
import { BackupPage } from "../pages/BackupPage";
import { EFSPage } from "../pages/EFSPage";
import { CloudFormationPage } from "../pages/CloudFormationPage";

function SplitPanelHost() {
  const { splitPanel } = useConsole();
  return <div data-testid="split-panel">{splitPanel?.content}</div>;
}

function wrap(ui: React.ReactElement, hash: string) {
  window.location.hash = hash;
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ConsoleProvider regions={["us-east-1", "us-west-2"]}>
        {ui}
        <SplitPanelHost />
      </ConsoleProvider>
    </QueryClientProvider>,
  );
}

describe("M14 Analytics, DevOps & IaC", () => {
  let fetchMock: ReturnType<typeof vi.fn<(url: string, init?: RequestInit) => Promise<any>>>;

  afterEach(() => cleanup());
  beforeEach(() => {
    vi.restoreAllMocks();
    fetchMock = vi.fn(async (url: string, init?: RequestInit) => {
      const json = (data: unknown) => ({
        ok: true,
        status: 200,
        headers: new Headers({ "Content-Type": "application/json" }),
        json: async () => data,
        text: async () => JSON.stringify(data),
      });
      if (url.includes("/api/console/iam/overview")) {
        return json({ roles: [{ arn: "arn:aws:iam::111111111111:role/m14-role", name: "m14-role" }] });
      }
      if (url.includes("/api/console/s3/buckets")) {
        return json({ xml: "<Buckets><Bucket><Name>m14-artifacts</Name></Bucket></Buckets>" });
      }
      if (url.includes("/api/console/vpc/overview")) {
        return json({
          vpcs: [{ id: "vpc-1", cidr_block: "10.80.0.0/16", state: "available" }],
          subnets: [{ id: "subnet-1", vpc_id: "vpc-1", cidr_block: "10.80.1.0/24", availability_zone: "us-east-1a" }],
          route_tables: [],
          internet_gateways: [],
          nat_gateways: [],
          elastic_ips: [],
          vpc_peerings: [],
          security_groups: [{ id: "sg-1", vpc_id: "vpc-1", name: "default", description: "default" }],
          network_acls: [],
          vpc_endpoints: [],
        });
      }
      if (url.includes("/api/console/glue/overview")) {
        return json({
          databases: [{ Name: "analytics_db", Description: "M14 catalog" }],
          tables: [
            {
              Name: "events",
              DatabaseName: "analytics_db",
              StorageDescriptor: {
                Location: "s3://m14-artifacts/events/",
                Columns: [{ Name: "id", Type: "string" }, { Name: "ts", Type: "bigint" }],
              },
            },
          ],
          crawlers: [{ Name: "events-crawler", DatabaseName: "analytics_db", State: "READY", Role: "m14-role" }],
          jobs: [{ Name: "etl-job", Role: "arn:aws:iam::111111111111:role/m14-role", Command: { ScriptLocation: "s3://m14-artifacts/job.py" } }],
          errors: {},
        });
      }
      if (url.includes("/api/console/athena/overview")) {
        return json({
          work_groups: [{ Name: "primary", State: "ENABLED", EngineVersion: { EffectiveEngineVersion: "Athena engine version 3" } }],
          named_queries: [{ NamedQueryId: "nq-1", Name: "top-events", Database: "analytics_db", QueryString: "SELECT 1 AS answer", WorkGroup: "primary" }],
          query_executions: [{ QueryExecutionId: "qe-1", Query: "SELECT 1 AS answer", Status: { State: "SUCCEEDED" }, WorkGroup: "primary" }],
          errors: {},
        });
      }
      if (url.includes("/api/console/athena/results")) {
        return json({
          execution: {
            QueryExecutionId: "qe-1",
            Status: { State: "SUCCEEDED" },
            Statistics: { DataScannedInBytes: 12, EngineExecutionTimeInMillis: 45 },
            ResultConfiguration: { OutputLocation: "s3://m14-artifacts/athena-results/qe-1.csv" },
          },
          columns: ["answer"],
          rows: [["42"]],
          errors: {},
        });
      }
      if (url.includes("/api/console/opensearch/overview")) {
        return json({
          domains: [
            {
              DomainName: "logs-search",
              ARN: "arn:aws:es:us-east-1:111111111111:domain/logs-search",
              EngineVersion: "OpenSearch_2.11",
              Processing: false,
              Endpoint: "logs-search.us-east-1.es.amazonaws.com",
              ClusterConfig: { InstanceType: "t3.small.search", InstanceCount: 1 },
              EBSOptions: { EBSEnabled: true, VolumeType: "gp3", VolumeSize: 10 },
            },
          ],
          errors: {},
        });
      }
      if (url.includes("/api/console/codecommit/overview")) {
        return json({
          repositories: [
            {
              repositoryName: "app-repo",
              repositoryDescription: "M14 repo",
              defaultBranch: "main",
              cloneUrlHttp: "https://git-codecommit.us-east-1.amazonaws.com/v1/repos/app-repo",
            },
          ],
          errors: {},
        });
      }
      if (url.includes("/api/console/codecommit/repo")) {
        return json({
          repository: { repositoryName: "app-repo", defaultBranch: "main" },
          branches: ["main"],
          active_branch: "main",
          commit: { commitId: "abcdef123456", message: "init" },
          folder: {
            folderPath: "/",
            subFolders: [],
            files: [{ absolutePath: "README.md", relativePath: "README.md" }],
          },
          errors: {},
        });
      }
      if (url.includes("/api/console/codecommit/file")) {
        return json({
          file: { filePath: "README.md", fileSize: 12 },
          text: "# M14 README",
          is_binary: false,
          errors: {},
        });
      }
      if (url.includes("/api/console/codebuild/overview")) {
        return json({
          projects: [
            {
              name: "app-build",
              source: { type: "CODECOMMIT", location: "https://git-codecommit.us-east-1.amazonaws.com/v1/repos/app-repo" },
              environment: { image: "aws/codebuild/standard:7.0", computeType: "BUILD_GENERAL1_SMALL" },
              serviceRole: "arn:aws:iam::111111111111:role/m14-role",
            },
          ],
          builds: [
            {
              id: "app-build:1111",
              projectName: "app-build",
              buildStatus: "SUCCEEDED",
              currentPhase: "COMPLETED",
              phases: [{ phaseType: "BUILD", phaseStatus: "SUCCEEDED", durationInSeconds: 3 }],
            },
          ],
          errors: {},
        });
      }
      if (url.includes("/api/console/codepipeline/overview")) {
        return json({
          pipelines: [
            {
              summary: { name: "app-pipe", version: 1 },
              definition: {
                name: "app-pipe",
                roleArn: "arn:aws:iam::111111111111:role/m14-role",
                artifactStore: { type: "S3", location: "m14-artifacts" },
                stages: [
                  { name: "Source", actions: [{ name: "Src", actionTypeId: { provider: "S3" } }] },
                  { name: "Build", actions: [{ name: "Bld", actionTypeId: { provider: "CodeBuild" } }] },
                ],
              },
              state: {
                pipelineName: "app-pipe",
                stageStates: [
                  { stageName: "Source", actionStates: [{ actionName: "Src", latestExecution: { status: "Succeeded" } }] },
                  { stageName: "Build", actionStates: [{ actionName: "Bld", latestExecution: { status: "InProgress" } }] },
                ],
              },
              executions: [{ pipelineExecutionId: "exec-1", status: "InProgress" }],
            },
          ],
          errors: {},
        });
      }
      if (url.includes("/api/console/backup/overview")) {
        return json({
          vaults: [{ BackupVaultName: "primary-vault", BackupVaultArn: "arn:aws:backup:us-east-1:111111111111:backup-vault:primary-vault" }],
          plans: [
            {
              summary: { BackupPlanId: "bp-1", BackupPlanName: "daily-plan" },
              detail: { BackupPlan: { Rules: [{ RuleName: "daily-rule", TargetBackupVaultName: "primary-vault", ScheduleExpression: "cron(0 5 ? * * *)" }] } },
              selections: [{ SelectionId: "sel-1", SelectionName: "s3-sel", IamRoleArn: "arn:aws:iam::111111111111:role/m14-role" }],
            },
          ],
          jobs: [{ BackupJobId: "job-1", BackupVaultName: "primary-vault", ResourceArn: "arn:aws:s3:::m14-artifacts", State: "COMPLETED" }],
          recovery_points: [{ RecoveryPointArn: "arn:aws:backup:rp-1", BackupVaultName: "primary-vault", ResourceArn: "arn:aws:s3:::m14-artifacts", Status: "COMPLETED" }],
          errors: {},
        });
      }
      if (url.includes("/api/console/efs/overview")) {
        return json({
          file_systems: [{ FileSystemId: "fs-1234abcd", Name: "shared-efs", LifeCycleState: "available", PerformanceMode: "generalPurpose", Encrypted: true, NumberOfMountTargets: 1 }],
          mount_targets: [{ MountTargetId: "fsmt-1111aaaa", FileSystemId: "fs-1234abcd", SubnetId: "subnet-1", VpcId: "vpc-1", AvailabilityZoneName: "us-east-1a", IpAddress: "10.80.1.10", LifeCycleState: "available", SecurityGroups: ["sg-1"] }],
          access_points: [{ AccessPointId: "fsap-2222bbbb", FileSystemId: "fs-1234abcd", RootDirectory: { Path: "/app" }, PosixUser: { Uid: 1000, Gid: 1000 } }],
          errors: {},
        });
      }
      if (url.includes("/api/console/cloudformation/overview")) {
        return json({
          stacks: [{ StackId: "arn:aws:cloudformation:us-east-1:111111111111:stack/m14-stack/1", StackName: "m14-stack", StackStatus: "CREATE_COMPLETE", Description: "Demo stack" }],
          errors: {},
        });
      }
      if (url.includes("/api/console/cloudformation/stack")) {
        return json({
          stack: {
            StackId: "arn:aws:cloudformation:us-east-1:111111111111:stack/m14-stack/1",
            StackName: "m14-stack",
            StackStatus: "CREATE_COMPLETE",
            Description: "Demo stack",
            Outputs: [{ OutputKey: "BucketName", OutputValue: "bkt-1" }],
            Parameters: [],
          },
          resources: [{ LogicalResourceId: "B1", PhysicalResourceId: "bkt-1", ResourceType: "AWS::S3::Bucket", ResourceStatus: "CREATE_COMPLETE" }],
          events: [{ EventId: "ev-1", LogicalResourceId: "B1", ResourceType: "AWS::S3::Bucket", ResourceStatus: "CREATE_COMPLETE" }],
          template_body: "AWSTemplateFormatVersion: '2010-09-09'",
          change_sets: [
            {
              ChangeSetId: "cs-id-1",
              ChangeSetName: "cs-add-b2",
              Status: "CREATE_COMPLETE",
              Changes: [{ Action: "Add", LogicalResourceId: "B2", ResourceType: "AWS::S3::Bucket", Replacement: "False" }],
            },
          ],
          errors: {},
        });
      }
      if (url.includes("/api/console/proxy")) {
        const body = init?.body ? JSON.parse(String(init.body)) : {};
        if (body.action === "StartQueryExecution") return json({ QueryExecutionId: "qe-1" });
        if (body.action === "GetQueryExecution") return json({ QueryExecution: { Status: { State: "SUCCEEDED" } } });
        return json({});
      }
      return json({});
    });
    vi.stubGlobal("fetch", fetchMock);
  });

  it("renders Glue databases, tables split panel, crawlers, and jobs", async () => {
    wrap(<GluePage />, "#glue/databases");
    await waitFor(() => expect(screen.getByText("analytics_db")).toBeTruthy());
    cleanup();
    wrap(<GluePage />, "#glue/tables");
    const link = await screen.findByText("events");
    fireEvent.click(link);
    await waitFor(() => expect(screen.getByTestId("split-panel").textContent).toContain("bigint"));
    cleanup();
    wrap(<GluePage />, "#glue/crawlers");
    await waitFor(() => expect(screen.getByText("events-crawler")).toBeTruthy());
    cleanup();
    wrap(<GluePage />, "#glue/jobs");
    await waitFor(() => expect(screen.getByText("etl-job")).toBeTruthy());
  });

  it("runs SQL query in Athena editor and renders results", async () => {
    wrap(<AthenaPage />, "#athena/editor");
    await waitFor(() => expect(screen.getByText("Query editor")).toBeTruthy());
    fireEvent.click(screen.getByRole("button", { name: "Run" }));
    await waitFor(() => expect(screen.getByText("42")).toBeTruthy());
    expect(screen.getByText("answer")).toBeTruthy();
  });

  it("renders OpenSearch domain and opens detail split panel", async () => {
    wrap(<OpenSearchPage />, "#opensearch/domains");
    const link = await screen.findByText("logs-search");
    fireEvent.click(link);
    await waitFor(() =>
      expect(screen.getByTestId("split-panel").textContent).toContain("OpenSearch_2.11"),
    );
  });

  it("renders CodeCommit repo, file browser, and README preview", async () => {
    wrap(<CodeCommitPage />, "#codecommit/repositories");
    const repoLink = await screen.findByText("app-repo");
    fireEvent.click(repoLink);
    await waitFor(() =>
      expect(screen.getByTestId("split-panel").textContent).toContain("README.md"),
    );
    fireEvent.click(screen.getByRole("button", { name: "README.md" }));
    await waitFor(() =>
      expect(screen.getByTestId("split-panel").textContent).toContain("# M14 README"),
    );
  });

  it("renders CodeBuild projects and CodePipeline stages", async () => {
    wrap(<CodeBuildPage />, "#codebuild/projects");
    await waitFor(() => expect(screen.getByText("app-build")).toBeTruthy());
    cleanup();
    wrap(<CodePipelinePage />, "#codepipeline/pipelines");
    const pipeLink = await screen.findByText("app-pipe");
    fireEvent.click(pipeLink);
    await waitFor(() => {
      const text = screen.getByTestId("split-panel").textContent || "";
      expect(text).toContain("Source");
      expect(text).toContain("Build");
    });
  });

  it("renders Backup vaults, plans, and jobs", async () => {
    wrap(<BackupPage />, "#backup/vaults");
    const vLink = await screen.findByText("primary-vault");
    fireEvent.click(vLink);
    await waitFor(() =>
      expect(screen.getByTestId("split-panel").textContent).toContain("arn:aws:backup:rp-1"),
    );
    cleanup();
    wrap(<BackupPage />, "#backup/plans");
    await waitFor(() => expect(screen.getByText("daily-plan")).toBeTruthy());
    cleanup();
    wrap(<BackupPage />, "#backup/jobs");
    await waitFor(() => expect(screen.getByText("job-1")).toBeTruthy());
  });

  it("renders EFS file system with mount targets and access points tabs", async () => {
    wrap(<EFSPage />, "#efs/file-systems");
    const fsLink = await screen.findByText("fs-1234abcd");
    fireEvent.click(fsLink);
    await waitFor(() => {
      const text = screen.getByTestId("split-panel").textContent || "";
      expect(text).toContain("fsmt-1111aaaa");
      expect(text).toContain("10.80.1.10");
    });
    fireEvent.click(screen.getByRole("tab", { name: /Access points/i }));
    await waitFor(() =>
      expect(screen.getByTestId("split-panel").textContent).toContain("fsap-2222bbbb"),
    );
  });

  it("renders CloudFormation stack and inspects events, resources, template, and change sets", async () => {
    wrap(<CloudFormationPage />, "#cloudformation/stacks");
    const stLink = await screen.findByText("m14-stack");
    fireEvent.click(stLink);
    await waitFor(() =>
      expect(screen.getByTestId("split-panel").textContent).toContain("BucketName"),
    );
    fireEvent.click(screen.getByRole("tab", { name: /Resources/i }));
    await waitFor(() =>
      expect(screen.getByTestId("split-panel").textContent).toContain("AWS::S3::Bucket"),
    );
    fireEvent.click(screen.getByRole("tab", { name: /Change sets/i }));
    await waitFor(() => {
      const text = screen.getByTestId("split-panel").textContent || "";
      expect(text).toContain("cs-add-b2");
      expect(text).toContain("B2");
    });
  });

  it("renders CodePipeline safely when a stage omits actions", async () => {
    fetchMock.mockImplementationOnce(async () => ({
      ok: true,
      status: 200,
      headers: new Headers({ "Content-Type": "application/json" }),
      json: async () => ({
        pipelines: [
          {
            summary: { name: "empty-stage-pipe", version: 1 },
            definition: { name: "empty-stage-pipe", stages: [{ name: "Placeholder" }] },
            state: null,
            executions: [],
          },
        ],
        errors: {},
      }),
      text: async () => "{}",
    }));
    wrap(<CodePipelinePage />, "#codepipeline/pipelines");
    const link = await screen.findByText("empty-stage-pipe");
    fireEvent.click(link);
    await waitFor(() =>
      expect(screen.getByTestId("split-panel").textContent).toContain("Placeholder"),
    );
  });

  it("shows error alerts in CodeCommit and CloudFormation SplitPanels when detail APIs return errors", async () => {
    const orig = fetchMock.getMockImplementation()!;
    fetchMock.mockImplementation(async (url: string, init?: RequestInit) => {
      if (url.includes("/api/console/codecommit/repo")) {
        return {
          ok: true,
          status: 200,
          headers: new Headers({ "Content-Type": "application/json" }),
          json: async () => ({ repository: { repositoryName: "app-repo" }, branches: [], active_branch: "", commit: null, folder: null, errors: { folder: "AccessDenied" } }),
          text: async () => "{}",
        };
      }
      if (url.includes("/api/console/cloudformation/stack")) {
        return {
          ok: true,
          status: 200,
          headers: new Headers({ "Content-Type": "application/json" }),
          json: async () => ({ stack: null, resources: [], events: [], template_body: "", change_sets: [], errors: { template: "AccessDenied" } }),
          text: async () => "{}",
        };
      }
      return orig(url, init);
    });
    wrap(<CodeCommitPage />, "#codecommit/repositories");
    fireEvent.click(await screen.findByText("app-repo"));
    await waitFor(() => expect(screen.getByTestId("split-panel").textContent).toContain("AccessDenied"));
    cleanup();
    wrap(<CloudFormationPage />, "#cloudformation/stacks");
    fireEvent.click(await screen.findByText("m14-stack"));
    await waitFor(() => expect(screen.getByTestId("split-panel").textContent).toContain("AccessDenied"));
  });

  it("renders Athena result errors banner instead of silently succeeding", async () => {
    const orig = fetchMock.getMockImplementation()!;
    fetchMock.mockImplementation(async (url: string, init?: RequestInit) => {
      if (url.includes("/api/console/athena/results")) {
        return {
          ok: true,
          status: 200,
          headers: new Headers({ "Content-Type": "application/json" }),
          json: async () => ({ execution: { QueryExecutionId: "qe-1", Status: { State: "SUCCEEDED" } }, columns: [], rows: [], errors: { results: "AccessDeniedException" } }),
          text: async () => "{}",
        };
      }
      return orig(url, init);
    });
    wrap(<AthenaPage />, "#athena/editor");
    await waitFor(() => expect(screen.getByText("Query editor")).toBeTruthy());
    fireEvent.click(screen.getByRole("button", { name: "Run" }));
    await waitFor(() => expect(screen.getByText(/AccessDeniedException/)).toBeTruthy());
  });
});
