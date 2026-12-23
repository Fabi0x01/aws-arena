import { describe, expect, it, vi, beforeEach } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { ConsoleProvider } from "../context/ConsoleContext";
import { SERVICE_CATALOG } from "../serviceCatalog";
import { ApplicationAutoScalingPage } from "../pages/ApplicationAutoScalingPage";
import { NeptunePage } from "../pages/NeptunePage";
import { SWFPage } from "../pages/SWFPage";
import { FlinkPage } from "../pages/FlinkPage";
import { AccountManagementPage } from "../pages/AccountManagementPage";
import { BillingCurView, BillingPricingView } from "../pages/billing/BillingCurPricingViews";
import { SecurityHubPage } from "../pages/SecurityHubPage";
import { GuardDutyPage } from "../pages/GuardDutyPage";
import { ConfigPage } from "../pages/ConfigPage";

function renderWithConsole(ui: ReactNode, hash: string) {
  window.location.hash = hash;
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ConsoleProvider regions={["us-east-1", "us-west-2"]}>
        {ui}
      </ConsoleProvider>
    </QueryClientProvider>,
  );
}

describe("Milestone B11 — Wave P3 Services & Phase 4 Console UI", () => {
  beforeEach(() => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = typeof input === "string" ? input : input.toString();
        if (url.includes("/aws/neptune")) {
          return new Response("<DescribeDBClustersResponse><DescribeDBClustersResult><DBClusters/></DescribeDBClustersResult></DescribeDBClustersResponse>", {
            status: 200,
            headers: { "Content-Type": "text/xml" },
          });
        }
        return new Response(
          JSON.stringify({
            Standards: [],
            StandardsSubscriptions: [],
            Controls: [],
            Findings: [],
            Insights: [],
            ReportDefinitions: [],
            Services: [],
            ScalableTargets: [],
            ApplicationSummaries: [],
            domainInfos: [],
            Regions: [],
            configurationItems: [],
          }),
          {
            status: 200,
            headers: { "Content-Type": "application/json" },
          },
        );
      }),
    );
  });

  it("registers all 5 new B11 services in SERVICE_CATALOG", () => {
    const ids = new Set(SERVICE_CATALOG.map((s) => s.id));
    for (const expected of [
      "application-autoscaling",
      "neptune",
      "swf",
      "kinesisanalyticsv2",
      "account",
    ]) {
      expect(ids.has(expected), `missing ${expected} in SERVICE_CATALOG`).toBe(true);
    }
  });

  it("renders all 5 new service pages and upgraded Phase 4 views without crashing", async () => {
    const views: Array<[string, ReactNode, string]> = [
      ["#application-autoscaling/targets", <ApplicationAutoScalingPage />, "Scalable targets"],
      ["#neptune/clusters", <NeptunePage />, "Neptune clusters"],
      ["#swf/domains", <SWFPage />, "SWF domains"],
      ["#kinesisanalyticsv2/applications", <FlinkPage />, "Streaming applications"],
      ["#account/contact", <AccountManagementPage />, "Account settings"],
      ["#account/regions", <AccountManagementPage />, "AWS Regions"],
      ["#billing/cur", <BillingCurView />, "Cost & Usage Reports (CUR)"],
      ["#billing/pricing", <BillingPricingView />, "AWS Pricing Explorer"],
      ["#securityhub/standards", <SecurityHubPage />, "Security standards"],
      ["#securityhub/insights", <SecurityHubPage />, "Security Hub insights"],
      ["#guardduty/filters", <GuardDutyPage />, "Filter rules"],
      ["#guardduty/ip-sets", <GuardDutyPage />, "Trusted IP lists"],
      ["#config/timeline", <ConfigPage />, "Resource timeline"],
    ];

    for (const [hash, element, heading] of views) {
      const { unmount } = renderWithConsole(element, hash);
      await waitFor(() => {
        expect(screen.getByRole("heading", { name: new RegExp(heading.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")) })).toBeTruthy();
      });
      unmount();
    }
  });
});
