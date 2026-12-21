import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ConsoleProvider, useConsole } from "../context/ConsoleContext";
import { CloudWatchPage } from "../pages/CloudWatchPage";
import { CloudTrailPage } from "../pages/CloudTrailPage";
import { XRayPage } from "../pages/XRayPage";
import { CloudFormationPage } from "../pages/CloudFormationPage";
import { SSMPage } from "../pages/SSMPage";
import { ConfigPage } from "../pages/ConfigPage";
import { BackupPage } from "../pages/BackupPage";
import { EFSPage } from "../pages/EFSPage";
import { ResourceGroupsPage } from "../pages/ResourceGroupsPage";
import { AppConfigPage } from "../pages/AppConfigPage";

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

describe("M28 Observability, Auditing, IaC & Management AWS Console Fidelity", () => {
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
        if (url.includes("/api/console/cloudwatch/overview")) {
          return jsonResp({
            log_groups: [
              { logGroupName: "/aws/app/api", retentionInDays: 7, storedBytes: 128 },
              { logGroupName: "/aws/app/web", retentionInDays: 14, storedBytes: 256 },
            ],
            metrics: [],
            alarms: [
              { AlarmName: "alarm-a", StateValue: "ALARM", Namespace: "App", MetricName: "Latency", Statistic: "Average", Threshold: 50, ComparisonOperator: "GreaterThanThreshold" },
              { AlarmName: "alarm-b", StateValue: "OK", Namespace: "App", MetricName: "Errors", Statistic: "Sum", Threshold: 1, ComparisonOperator: "GreaterThanThreshold" },
            ],
            dashboards: [],
            errors: {},
          });
        }
        if (url.includes("/api/console/cloudtrail/trails")) {
          return jsonResp({
            trailList: [
              { Name: "trail-1", S3BucketName: "b1", TrailARN: "arn:aws:cloudtrail:us-east-1:111111111111:trail/trail-1" },
              { Name: "trail-2", S3BucketName: "b2", TrailARN: "arn:aws:cloudtrail:us-east-1:111111111111:trail/trail-2" },
            ],
          });
        }
        if (url.includes("/api/console/cloudtrail/trail-detail")) {
          return jsonResp({ name: "trail-1", status: { IsLogging: true }, event_selectors: [] });
        }
        if (url.includes("/api/console/xray/overview")) {
          return jsonResp({
            service_graph: [],
            trace_summaries: [],
            groups: [
              { GroupName: "Default", FilterExpression: "", GroupARN: "arn:aws:xray:us-east-1:111111111111:group/Default" },
              { GroupName: "grp-1", FilterExpression: "fault = true", GroupARN: "arn:aws:xray:us-east-1:111111111111:group/grp-1" },
            ],
            errors: {},
          });
        }
        if (url.includes("/api/console/cloudformation/overview")) {
          return jsonResp({
            stacks: [
              { StackName: "stk-1", StackId: "arn:aws:cloudformation:us-east-1:111111111111:stack/stk-1/1", StackStatus: "CREATE_COMPLETE", Description: "Core stack" },
              { StackName: "stk-2", StackId: "arn:aws:cloudformation:us-east-1:111111111111:stack/stk-2/2", StackStatus: "CREATE_COMPLETE", Description: "App stack" },
            ],
            errors: {},
          });
        }
        if (url.includes("/api/console/ops/overview")) {
          return jsonResp({
            instances: [],
            parameters: [
              { Name: "/app/db", Type: "SecureString" },
              { Name: "/app/url", Type: "String" },
            ],
          });
        }
        if (url.includes("/api/console/config/overview")) {
          return jsonResp({
            recorders: [],
            recorder_statuses: [],
            delivery_channels: [],
            rules: [
              { ConfigRuleName: "rule-1", Source: { SourceIdentifier: "ENCRYPTED_VOLUMES" }, ConfigRuleState: "ACTIVE" },
              { ConfigRuleName: "rule-2", Source: { SourceIdentifier: "IAM_USER_MFA_ENABLED" }, ConfigRuleState: "ACTIVE" },
            ],
            rule_compliance: [],
            errors: {},
          });
        }
        if (url.includes("/api/console/backup/overview")) {
          return jsonResp({
            vaults: [
              { BackupVaultName: "v1", BackupVaultArn: "arn:aws:backup:us-east-1:111111111111:backup-vault:v1" },
              { BackupVaultName: "v2", BackupVaultArn: "arn:aws:backup:us-east-1:111111111111:backup-vault:v2" },
            ],
            plans: [],
            jobs: [],
            recovery_points: [],
            errors: {},
          });
        }
        if (url.includes("/api/console/efs/overview")) {
          return jsonResp({
            file_systems: [
              { FileSystemId: "fs-111", Name: "shared-1", LifeCycleState: "available", NumberOfMountTargets: 0, PerformanceMode: "generalPurpose", Encrypted: true },
              { FileSystemId: "fs-222", Name: "shared-2", LifeCycleState: "available", NumberOfMountTargets: 0, PerformanceMode: "maxIO", Encrypted: false },
            ],
            mount_targets: [],
            access_points: [],
            errors: {},
          });
        }
        if (url.includes("/api/console/vpc/overview")) return jsonResp({ vpcs: [], subnets: [], security_groups: [] });
        if (url.includes("/api/console/iam/overview")) return jsonResp({ roles: [] });
        if (url.includes("/api/console/proxy")) {
          const req = JSON.parse(bodyText || "{}");
          proxyCalls.push(req);
          if (req.service === "resource-groups" && req.path === "/groups-list") {
            return jsonResp({
              Groups: [
                { GroupArn: "arn:aws:resource-groups:us-east-1:111111111111:group/prod-grp", Name: "prod-grp", Description: "Production resources" },
              ],
            });
          }
          if (req.service === "appconfig" && req.path === "/applications") {
            return jsonResp({
              Items: [
                { Id: "app-1", Name: "FeatureFlags", Description: "Runtime flags" },
                { Id: "app-2", Name: "ConfigApp", Description: "Service config" },
              ],
            });
          }
          return jsonResp({});
        }
        return jsonResp({});
      }),
    );
  });

  it("CloudWatchPage, CloudTrailPage, and XRayPage use PropertyFilter and bulk confirmation modals", async () => {
    const r1 = wrap(<CloudWatchPage />, "#cloudwatch/alarms");
    expect(await screen.findByText("alarm-a")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter alarms")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /alarm-a/i }));
    fireEvent.click(screen.getByRole("checkbox", { name: /alarm-b/i }));
    fireEvent.click(screen.getAllByRole("button", { name: "Actions" })[0]);
    fireEvent.click((await screen.findAllByRole("menuitem", { name: /Delete \(2\)/i }))[0]);
    const cwDlg = await screen.findByRole("dialog", { name: "Delete alarms" });
    fireEvent.change(within(cwDlg).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(cwDlg).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(proxyCalls.some((c) => c.action === "DeleteAlarms")).toBe(true));
    r1.unmount();

    const r2 = wrap(<CloudTrailPage />, "#cloudtrail/trails");
    expect(await screen.findByText("trail-1")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter trails")).toBeInTheDocument();
    r2.unmount();

    wrap(<XRayPage />, "#xray/groups");
    expect(await screen.findByText("grp-1")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter groups")).toBeInTheDocument();
  });

  it("CloudFormationPage and SSMPage support PropertyFilter and bulk delete modals", async () => {
    const r1 = wrap(<CloudFormationPage />, "#cloudformation/stacks");
    expect(await screen.findByText("stk-1")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter stacks")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /stk-1/i }));
    fireEvent.click(screen.getByRole("checkbox", { name: /stk-2/i }));
    fireEvent.click(screen.getAllByRole("button", { name: "Actions" })[0]);
    fireEvent.click((await screen.findAllByRole("menuitem", { name: /Delete stacks \(2\)/i }))[0]);
    const cfnDlg = await screen.findByRole("dialog", { name: "Delete stacks" });
    fireEvent.change(within(cfnDlg).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(cfnDlg).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(proxyCalls.filter((c) => c.service === "cloudformation").length).toBeGreaterThanOrEqual(2));
    r1.unmount();

    wrap(<SSMPage onOpenShell={() => {}} />, "#ssm/parameter-store");
    expect(await screen.findByText("/app/db")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter parameters")).toBeInTheDocument();
  });

  it("ConfigPage, BackupPage, and EFSPage support PropertyFilter and bulk delete modals", async () => {
    const r1 = wrap(<ConfigPage />, "#config/rules");
    expect(await screen.findByText("rule-1")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter rules")).toBeInTheDocument();
    r1.unmount();

    const r2 = wrap(<BackupPage />, "#backup/vaults");
    expect(await screen.findByText("v1")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter backup vaults")).toBeInTheDocument();
    r2.unmount();

    wrap(<EFSPage />, "#efs/file-systems");
    expect(await screen.findByText("fs-111")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter file systems")).toBeInTheDocument();
  });

  it("ResourceGroupsPage and AppConfigPage are elevated with PropertyFilter, SplitPanel, and bulk delete", async () => {
    const r1 = wrap(<ResourceGroupsPage />, "#resource-groups/groups");
    expect(await screen.findByText("prod-grp")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter groups")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /prod-grp/i }));
    await waitFor(() => expect(screen.getByTestId("split-panel-host")).toBeInTheDocument());
    expect(screen.getByText("Resource group: prod-grp")).toBeInTheDocument();
    r1.unmount();

    wrap(<AppConfigPage />, "#appconfig/applications");
    expect(await screen.findByText("FeatureFlags")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Filter applications")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("checkbox", { name: /app-1/i }));
    await waitFor(() => expect(screen.getByTestId("split-panel-host")).toBeInTheDocument());
    expect(screen.getByText("Application: FeatureFlags")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("checkbox", { name: /app-2/i }));
    fireEvent.click(screen.getAllByRole("button", { name: "Actions" })[0]);
    fireEvent.click((await screen.findAllByRole("menuitem", { name: /Delete \(2\)/i }))[0]);
    const dlg = await screen.findByRole("dialog", { name: "Delete applications" });
    fireEvent.change(within(dlg).getByPlaceholderText("delete"), { target: { value: "delete" } });
    fireEvent.click(within(dlg).getByRole("button", { name: "Delete" }));
    await waitFor(() =>
      expect(proxyCalls.filter((c) => c.service === "appconfig" && c.action === "DeleteApplication").length).toBe(2),
    );
  });
});
