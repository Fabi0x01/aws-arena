import { describe, expect, it, vi, beforeEach, afterEach } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ConsoleProvider, useConsole } from "../context/ConsoleContext";
import { CloudWatchPage } from "../pages/CloudWatchPage";
import { CloudTrailPage } from "../pages/CloudTrailPage";
import { ConfigPage } from "../pages/ConfigPage";
import { GuardDutyPage } from "../pages/GuardDutyPage";
import { XRayPage } from "../pages/XRayPage";
import { MetricLineChart } from "../components/MetricLineChart";
import { XRayServiceMap } from "../components/XRayServiceMap";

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

describe("M12 Observability, Auditing & Compliance", () => {
  afterEach(() => cleanup());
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
      if (url.includes("/api/console/cloudwatch/overview")) {
        return json({
          log_groups: [{ logGroupName: "/m12/app", retentionInDays: 7, storedBytes: 128 }],
          metrics: [{ Namespace: "M12/App", MetricName: "Latency" }],
          alarms: [{ AlarmName: "high-lat", StateValue: "ALARM", Namespace: "M12/App", MetricName: "Latency", Statistic: "Average", Threshold: 50, ComparisonOperator: "GreaterThanThreshold" }],
          dashboards: [{ DashboardName: "ops-dash", Size: 200 }],
          errors: {},
        });
      }
      if (url.includes("/api/console/cloudwatch/metric-stats")) {
        return json({
          label: "Latency",
          stat: "Average",
          datapoints: [
            { Timestamp: "2026-12-19T22:00:00Z", Average: 25 },
            { Timestamp: "2026-12-19T22:05:00Z", Average: 65 },
          ],
        });
      }
      if (url.includes("/api/console/cloudwatch/dashboard")) {
        return json({ DashboardName: "ops-dash", DashboardBody: '{"widgets":[]}' });
      }
      if (url.includes("/api/console/logs/insights-query")) {
        return json({ status: "Complete", results: [[{ field: "@message", value: "ERROR db timeout" }]] });
      }
      if (url.includes("/api/console/cloudtrail/events")) {
        return json({
          events: [{ id: 1, session_id: "s1", account_id: "111111111111", region: "us-east-1", service: "s3", action: "s3:DeleteBucket", principal_arn: "arn:aws:iam::111111111111:role/Dev", source_ip: "127.0.0.1", source_vpce: "", allowed: false, error_code: "AccessDenied", timestamp: "2026-12-19T22:00:00Z" }],
        });
      }
      if (url.includes("/api/console/cloudtrail/trails")) {
        return json({ trailList: [{ Name: "org-trail", S3BucketName: "audit-bkt", IsMultiRegionTrail: true, TrailARN: "arn:aws:cloudtrail:us-east-1:111111111111:trail/org-trail" }] });
      }
      if (url.includes("/api/console/cloudtrail/trail-detail")) {
        return json({ name: "org-trail", status: { IsLogging: true }, event_selectors: [{ ReadWriteType: "All", IncludeManagementEvents: true }] });
      }
      if (url.includes("/api/console/config/overview")) {
        return json({
          recorders: [{ name: "default", roleARN: "arn:aws:iam::111111111111:role/CfgRole" }],
          recorder_statuses: [{ name: "default", recording: true }],
          delivery_channels: [{ name: "default", s3BucketName: "cfg-bkt" }],
          rules: [{ ConfigRuleName: "s3-public-read", Source: { Owner: "AWS", SourceIdentifier: "S3_BUCKET_PUBLIC_READ_PROHIBITED" }, ConfigRuleState: "ACTIVE" }],
          rule_compliance: [{ ConfigRuleName: "s3-public-read", Compliance: { ComplianceType: "NON_COMPLIANT" } }],
          compliance_summary: { CompliantResourceCount: { CappedCount: 0 }, NonCompliantResourceCount: { CappedCount: 1 } },
          errors: {},
        });
      }
      if (url.includes("/api/console/guardduty/overview")) {
        return json({
          detectors: [{ detectorId: "det-1", status: "ENABLED", findingPublishingFrequency: "FIFTEEN_MINUTES" }],
          findings: [{ id: "f-1", detectorId: "det-1", type: "UnauthorizedAccess:EC2/SSHBruteForce", title: "SSH brute force", severity: 8, service: { archived: false } }],
          errors: {},
        });
      }
      if (url.includes("/api/console/xray/overview")) {
        return json({
          service_graph: [
            { ReferenceId: 0, Name: "frontend", Root: true, Edges: [{ ReferenceId: 1, SummaryStatistics: { TotalCount: 3, TotalResponseTime: 0.6 } }], SummaryStatistics: { TotalCount: 3, OkCount: 3, TotalResponseTime: 0.9 } },
            { ReferenceId: 1, Name: "orders-api", Edges: [], SummaryStatistics: { TotalCount: 3, OkCount: 2, FaultStatistics: { TotalCount: 1 }, TotalResponseTime: 0.6 } },
          ],
          trace_summaries: [{ Id: "1-abc-def", Duration: 0.3, HasFault: false, Http: { HttpMethod: "GET", HttpStatus: 200 } }],
          groups: [{ GroupName: "Default", FilterExpression: "" }, { GroupName: "faults", FilterExpression: "fault = true" }],
          errors: {},
        });
      }
      if (url.includes("/api/console/xray/trace")) {
        return json({ Traces: [{ Id: "1-abc-def", Duration: 0.3, Segments: [{ Id: "s1", Document: '{"name":"frontend"}' }] }] });
      }
      return json({});
    }));
  });

  it("renders MetricLineChart SVG with threshold and empty state", () => {
    const { container, rerender } = render(
      <MetricLineChart datapoints={[{ Timestamp: "2026-12-19T22:00:00Z", Average: 10 }, { Timestamp: "2026-12-19T22:05:00Z", Average: 80 }]} threshold={50} title="CPU" />,
    );
    expect(container.querySelector("svg")).toBeTruthy();
    expect(screen.getByText("Threshold: 50")).toBeTruthy();
    rerender(<MetricLineChart datapoints={[]} title="CPU" />);
    expect(screen.getByText(/No metric datapoints/)).toBeTruthy();
  });

  it("renders XRayServiceMap SVG with nodes and handles node click", () => {
    const onSelect = vi.fn();
    render(
      <XRayServiceMap
        services={[
          { ReferenceId: 0, Name: "web", Root: true, Edges: [{ ReferenceId: 1 }], SummaryStatistics: { TotalCount: 2, OkCount: 2, TotalResponseTime: 0.4 } },
          { ReferenceId: 1, Name: "api", Edges: [], SummaryStatistics: { TotalCount: 2, FaultStatistics: { TotalCount: 1 }, TotalResponseTime: 0.2 } },
        ]}
        onSelect={onSelect}
      />,
    );
    expect(screen.getByText("web")).toBeTruthy();
    fireEvent.click(screen.getByText("api"));
    expect(onSelect).toHaveBeenCalledWith(expect.objectContaining({ Name: "api" }));
  });

  it("renders CloudWatch Alarms SplitPanel chart and runs Logs Insights query", async () => {
    const r1 = wrap(<CloudWatchPage />, "#cloudwatch/alarms");
    await waitFor(() => expect(screen.getByText("high-lat")).toBeTruthy());
    fireEvent.click(screen.getByText("high-lat"));
    await waitFor(() => expect(screen.getByText("Set ALARM")).toBeTruthy());
    expect(screen.getByTestId("split-panel").querySelector("svg")).toBeTruthy();
    r1.unmount();

    wrap(<CloudWatchPage />, "#cloudwatch/insights");
    await waitFor(() => expect(screen.getAllByText("Run query").length).toBeGreaterThan(0));
    fireEvent.click(screen.getAllByText("Run query")[0]);
    await waitFor(() => expect(screen.getByText("ERROR db timeout")).toBeTruthy());
  });

  it("renders CloudTrail filtered events and Trail detail SplitPanel", async () => {
    const r1 = wrap(<CloudTrailPage />, "#cloudtrail/events");
    await waitFor(() => expect(screen.getByText("s3:DeleteBucket")).toBeTruthy());
    expect(screen.getByText("AccessDenied")).toBeTruthy();
    fireEvent.click(screen.getByText("s3:DeleteBucket"));
    await waitFor(() => expect(screen.getByText("Copy JSON")).toBeTruthy());
    r1.unmount();

    wrap(<CloudTrailPage />, "#cloudtrail/trails");
    await waitFor(() => expect(screen.getAllByText("org-trail").length).toBeGreaterThan(0));
    fireEvent.click(screen.getAllByText("org-trail")[0]);
    await waitFor(() => expect(screen.getAllByText("Logging").length).toBeGreaterThan(0));
  });

  it("renders Config dashboard and rules with compliance badges", async () => {
    const r1 = wrap(<ConfigPage />, "#config/dashboard");
    await waitFor(() => expect(screen.getByText("Recording")).toBeTruthy());
    expect(screen.getByText("cfg-bkt", { exact: false })).toBeTruthy();
    r1.unmount();

    wrap(<ConfigPage />, "#config/rules");
    await waitFor(() => expect(screen.getAllByText("s3-public-read").length).toBeGreaterThan(0));
    expect(screen.getByText("NON_COMPLIANT")).toBeTruthy();
  });

  it("renders GuardDuty findings SplitPanel and Archive button", async () => {
    wrap(<GuardDutyPage />, "#guardduty/findings");
    await waitFor(() => expect(screen.getAllByText("UnauthorizedAccess:EC2/SSHBruteForce").length).toBeGreaterThan(0));
    expect(screen.getByText("High (8)")).toBeTruthy();
    fireEvent.click(screen.getAllByText("UnauthorizedAccess:EC2/SSHBruteForce")[0]);
    await waitFor(() => expect(screen.getByText("Archive")).toBeTruthy());
  });

  it("renders X-Ray Service Map, Traces SplitPanel, and Groups", async () => {
    const r1 = wrap(<XRayPage />, "#xray/service-map");
    await waitFor(() => expect(screen.getByText("frontend")).toBeTruthy());
    expect(screen.getByText("orders-api")).toBeTruthy();
    r1.unmount();

    const r2 = wrap(<XRayPage />, "#xray/traces");
    await waitFor(() => expect(screen.getAllByText("1-abc-def").length).toBeGreaterThan(0));
    fireEvent.click(screen.getAllByText("1-abc-def")[0]);
    await waitFor(() => expect(screen.getByText(/Segments/)).toBeTruthy());
    r2.unmount();

    wrap(<XRayPage />, "#xray/groups");
    await waitFor(() => expect(screen.getAllByText("faults").length).toBeGreaterThan(0));
  });

  it("handles negative metric values and invalid timestamps without NaN SVG coords", () => {
    const { container } = render(
      <MetricLineChart
        datapoints={[
          { Timestamp: "not-a-date", Average: 10 },
          { Timestamp: "2026-12-19T22:00:00Z", Average: -5 },
          { Timestamp: "2026-12-19T22:05:00Z", Average: -1 },
        ]}
        title="NegMetric"
      />,
    );
    const paths = Array.from(container.querySelectorAll("path"));
    expect(paths.length).toBeGreaterThan(0);
    for (const p of paths) {
      expect(p.getAttribute("d") || "").not.toContain("NaN");
    }
    const circles = Array.from(container.querySelectorAll("circle"));
    expect(circles.length).toBe(2);
    for (const c of circles) {
      expect(Number.isFinite(Number(c.getAttribute("cy")))).toBe(true);
    }
  });

  it("renders XRayServiceMap safely when node Name is missing", () => {
    const { container } = render(
      <XRayServiceMap
        services={[
          { ReferenceId: 7, Name: undefined as unknown as string, Edges: [], SummaryStatistics: { TotalCount: 1, OkCount: 1, TotalResponseTime: 0.1 } },
        ]}
      />,
    );
    expect(container.querySelector("svg")).toBeTruthy();
    expect(screen.getByText("7")).toBeTruthy();
  });

  it("aligns Logs Insights result cells by field name when rows reorder fields", async () => {
    const origFetch = globalThis.fetch;
    vi.stubGlobal("fetch", vi.fn(async (url: string): Promise<Response> => {
      if (url.includes("/api/console/logs/insights-query")) {
        return {
          ok: true,
          status: 200,
          headers: new Headers({ "Content-Type": "application/json" }),
          json: async () => ({
            status: "Complete",
            results: [
              [{ field: "@timestamp", value: "2026-12-19T00:00:00Z" }, { field: "@message", value: "FIRST" }],
              [{ field: "@message", value: "SECOND" }, { field: "@timestamp", value: "2026-12-19T00:01:00Z" }],
            ],
          }),
          text: async () => "",
        } as Response;
      }
      return (origFetch as typeof fetch)(url);
    }));
    wrap(<CloudWatchPage />, "#cloudwatch/insights");
    await waitFor(() => expect(screen.getAllByText("Run query").length).toBeGreaterThan(0));
    fireEvent.click(screen.getAllByText("Run query")[0]);
    await waitFor(() => expect(screen.getByText("SECOND")).toBeTruthy());
    const secondRow = screen.getByText("SECOND").closest("tr");
    const cells = Array.from(secondRow?.querySelectorAll("td") ?? []).map((td) => td.textContent);
    expect(cells).toEqual(["2026-12-19T00:01:00Z", "SECOND"]);
  });

  it("hydrates CloudTrail event selectors from trail detail instead of overwriting with defaults", async () => {
    const origFetch = globalThis.fetch;
    vi.stubGlobal("fetch", vi.fn(async (url: string): Promise<Response> => {
      if (url.includes("/api/console/cloudtrail/trail-detail")) {
        return {
          ok: true,
          status: 200,
          headers: new Headers({ "Content-Type": "application/json" }),
          json: async () => ({
            name: "org-trail",
            status: { IsLogging: true },
            event_selectors: [{ ReadWriteType: "ReadOnly", IncludeManagementEvents: false }],
          }),
          text: async () => "",
        } as Response;
      }
      return (origFetch as typeof fetch)(url);
    }));
    wrap(<CloudTrailPage />, "#cloudtrail/trails");
    await waitFor(() => expect(screen.getAllByText("org-trail").length).toBeGreaterThan(0));
    fireEvent.click(screen.getAllByText("org-trail")[0]);
    await waitFor(() => expect(screen.getByText("ReadOnly")).toBeTruthy());
    const mgmtCheckbox = screen.getByLabelText("Include management events") as HTMLInputElement;
    expect(mgmtCheckbox.checked).toBe(false);
  });
});
