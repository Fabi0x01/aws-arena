import { describe, expect, it, vi, beforeEach } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { ConsoleProvider } from "../context/ConsoleContext";
import { SERVICE_CATALOG } from "../serviceCatalog";
import { BedrockPage } from "../pages/BedrockPage";
import { IoTCorePage } from "../pages/IoTCorePage";
import { CodeArtifactPage } from "../pages/CodeArtifactPage";
import { VerifiedPermissionsPage } from "../pages/VerifiedPermissionsPage";
import { LakeFormationPage } from "../pages/LakeFormationPage";
import { GlobalAcceleratorPage } from "../pages/GlobalAcceleratorPage";
import { DataSyncPage } from "../pages/DataSyncPage";
import { TransferFamilyPage } from "../pages/TransferFamilyPage";
import { ServiceCatalogPage } from "../pages/ServiceCatalogPage";
import { ElasticBeanstalkPage } from "../pages/ElasticBeanstalkPage";
import { CloudHSMPage } from "../pages/CloudHSMPage";
import { DocumentDBPage } from "../pages/DocumentDBPage";
import { MemoryDBPage } from "../pages/MemoryDBPage";
import { S3TablesView } from "../pages/s3/S3TablesView";
import { S3VectorsView } from "../pages/s3/S3VectorsView";
import { BillingCurView, BillingPricingView } from "../pages/billing/BillingCurPricingViews";
import { RDSQueryEditorView } from "../pages/rds/RDSQueryEditorView";

function renderWithConsole(ui: ReactNode, hash: string) {
  window.location.hash = hash;
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ConsoleProvider accountId="111111111111" regions={["us-east-1", "us-west-2"]}>
        {ui}
      </ConsoleProvider>
    </QueryClientProvider>,
  );
}

describe("Floci Services Expansion (Packages 1, 2 & 3)", () => {
  beforeEach(() => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () =>
        new Response(JSON.stringify({}), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      ),
    );
  });

  it("registers all 13 new services in SERVICE_CATALOG", () => {
    const ids = new Set(SERVICE_CATALOG.map((s) => s.id));
    for (const expected of [
      "bedrock",
      "iot",
      "codeartifact",
      "verifiedpermissions",
      "lakeformation",
      "globalaccelerator",
      "datasync",
      "transfer",
      "servicecatalog",
      "elasticbeanstalk",
      "cloudhsmv2",
      "docdb",
      "memorydb",
    ]) {
      expect(ids.has(expected), `missing ${expected} in SERVICE_CATALOG`).toBe(true);
    }
  });

  it("renders all new pages and subviews without crashing", async () => {
    const views: Array<[string, ReactNode, string]> = [
      ["#bedrock/models", <BedrockPage />, "Amazon Bedrock"],
      ["#iot/things", <IoTCorePage />, "AWS IoT Core"],
      ["#codeartifact/domains", <CodeArtifactPage />, "AWS CodeArtifact"],
      ["#verifiedpermissions/policy-stores", <VerifiedPermissionsPage />, "Amazon Verified Permissions"],
      ["#lakeformation/settings", <LakeFormationPage />, "AWS Lake Formation"],
      ["#globalaccelerator/accelerators", <GlobalAcceleratorPage />, "AWS Global Accelerator"],
      ["#datasync/tasks", <DataSyncPage />, "AWS DataSync"],
      ["#transfer/servers", <TransferFamilyPage />, "AWS Transfer Family"],
      ["#servicecatalog/portfolios", <ServiceCatalogPage />, "AWS Service Catalog"],
      ["#elasticbeanstalk/applications", <ElasticBeanstalkPage />, "AWS Elastic Beanstalk"],
      ["#cloudhsmv2/clusters", <CloudHSMPage />, "AWS CloudHSM"],
      ["#docdb/clusters", <DocumentDBPage />, "Amazon DocumentDB"],
      ["#memorydb/clusters", <MemoryDBPage />, "Amazon MemoryDB"],
      ["#s3/table-buckets", <S3TablesView />, "S3 Table buckets"],
      ["#s3/vector-buckets", <S3VectorsView />, "S3 Vector buckets"],
      ["#billing/cur", <BillingCurView />, "Cost & Usage Reports (CUR)"],
      ["#billing/pricing", <BillingPricingView />, "AWS Pricing Explorer"],
      ["#rds/query-editor", <RDSQueryEditorView />, "RDS Query Editor (Data API)"],
    ];

    for (const [hash, el, text] of views) {
      const { unmount } = renderWithConsole(el, hash);
      await waitFor(() => {
        expect(screen.getByText(text)).toBeInTheDocument();
      });
      unmount();
    }
  });
});
