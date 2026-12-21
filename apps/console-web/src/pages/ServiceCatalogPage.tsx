import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { AwsCopyableValue, AwsCreatePage, AwsInfoLink, useAwsCollection, type AwsColumnDef } from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface Portfolio { Id?: string; ARN?: string; DisplayName?: string; ProviderName?: string; }
interface ProductView { ProductViewSummary?: { ProductId?: string; Name?: string; Owner?: string; Type?: string }; }
interface ProvisionedProduct { Id?: string; Name?: string; Status?: string; ProductId?: string; }

export function ServiceCatalogPage() {
  useLayoutContentType("table");
  const { route, activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "products" ? "products" : route.view === "provisioned" ? "provisioned" : "portfolios";

  const portQ = useQuery({
    queryKey: ["sc", "portfolios", activeRegion],
    queryFn: () => awsJson<{ PortfolioDetails?: Portfolio[] }>("servicecatalog", "AWS242ServiceCatalogService", "ListPortfolios", {}, "1.1", activeRegion),
    enabled: view === "portfolios",
  });
  const prodQ = useQuery({
    queryKey: ["sc", "products", activeRegion],
    queryFn: () => awsJson<{ ProductViewDetails?: ProductView[] }>("servicecatalog", "AWS242ServiceCatalogService", "SearchProductsAsAdmin", {}, "1.1", activeRegion),
    enabled: view === "products",
  });
  const provQ = useQuery({
    queryKey: ["sc", "provisioned", activeRegion],
    queryFn: () => awsJson<{ ProvisionedProducts?: ProvisionedProduct[] }>("servicecatalog", "AWS242ServiceCatalogService", "SearchProvisionedProducts", {}, "1.1", activeRegion),
    enabled: view === "provisioned",
  });

  const portfolios = useMemo(() => portQ.data?.PortfolioDetails ?? [], [portQ.data?.PortfolioDetails]);
  const products = useMemo(() => prodQ.data?.ProductViewDetails ?? [], [prodQ.data?.ProductViewDetails]);
  const provisioned = useMemo(() => provQ.data?.ProvisionedProducts ?? [], [provQ.data?.ProvisionedProducts]);

  const pfCols = useMemo<AwsColumnDef<Portfolio>[]>(() => [
    { id: "name", header: "Display name", alwaysVisible: true, cell: (r) => r.DisplayName || "—" },
    { id: "id", header: "Portfolio ID", cell: (r) => <AwsCopyableValue value={r.Id} copyLabel="ID" /> },
    { id: "owner", header: "Owner", cell: (r) => r.ProviderName || "—" },
    { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.ARN} copyLabel="ARN" /> },
  ], []);
  const prCols = useMemo<AwsColumnDef<ProductView>[]>(() => [
    { id: "name", header: "Product name", alwaysVisible: true, cell: (r) => r.ProductViewSummary?.Name || "—" },
    { id: "id", header: "Product ID", cell: (r) => <AwsCopyableValue value={r.ProductViewSummary?.ProductId} copyLabel="ID" /> },
    { id: "owner", header: "Owner", cell: (r) => r.ProductViewSummary?.Owner || "—" },
    { id: "type", header: "Type", cell: (r) => r.ProductViewSummary?.Type || "CLOUD_FORMATION_TEMPLATE" },
  ], []);
  const ppCols = useMemo<AwsColumnDef<ProvisionedProduct>[]>(() => [
    { id: "name", header: "Name", alwaysVisible: true, cell: (r) => r.Name || "—" },
    { id: "status", header: "Status", cell: (r) => <StatusIndicator type="success">{r.Status || "AVAILABLE"}</StatusIndicator> },
    { id: "id", header: "ID", cell: (r) => <AwsCopyableValue value={r.Id} copyLabel="ID" /> },
  ], []);

  const pfCol = useAwsCollection({ items: portfolios, columnDefinitions: pfCols, trackBy: (r) => r.Id || "", storageKey: "sc.portfolios", selectionType: "single", emptyTitle: "No portfolios" });
  const prCol = useAwsCollection({ items: products, columnDefinitions: prCols, trackBy: (r) => r.ProductViewSummary?.ProductId || "", storageKey: "sc.products", selectionType: "single", emptyTitle: "No products" });
  const ppCol = useAwsCollection({ items: provisioned, columnDefinitions: ppCols, trackBy: (r) => r.Id || "", storageKey: "sc.provisioned", selectionType: "single", emptyTitle: "No provisioned products" });

  const [createOpen, setCreateOpen] = useState(false);
  const [nameInput, setNameInput] = useState("");
  const [ownerInput, setOwnerInput] = useState("Platform Team");
  const [busy, setBusy] = useState(false);
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const handleCreate = async () => {
    if (!nameInput.trim()) return;
    setBusy(true);
    try {
      if (view === "portfolios") {
        await awsJson("servicecatalog", "AWS242ServiceCatalogService", "CreatePortfolio", { DisplayName: nameInput.trim(), ProviderName: ownerInput.trim() || "Platform", IdempotencyToken: `pf-${Date.now()}` }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["sc", "portfolios"] });
      } else if (view === "products") {
        await awsJson("servicecatalog", "AWS242ServiceCatalogService", "CreateProduct", { Name: nameInput.trim(), Owner: ownerInput.trim() || "Platform", ProductType: "CLOUD_FORMATION_TEMPLATE", IdempotencyToken: `pr-${Date.now()}` }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["sc", "products"] });
      }
      notifySuccess(`Created ${nameInput.trim()}`);
      setCreateOpen(false);
      setNameInput("");
    } catch (e) {
      notifyError("Create failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async () => {
    try {
      if (view === "portfolios" && pfCol.selectedItems[0]?.Id) {
        await awsJson("servicecatalog", "AWS242ServiceCatalogService", "DeletePortfolio", { Id: pfCol.selectedItems[0].Id }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["sc", "portfolios"] });
      } else if (view === "products" && prCol.selectedItems[0]?.ProductViewSummary?.ProductId) {
        await awsJson("servicecatalog", "AWS242ServiceCatalogService", "DeleteProduct", { Id: prCol.selectedItems[0].ProductViewSummary.ProductId }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["sc", "products"] });
      } else if (view === "provisioned" && ppCol.selectedItems[0]?.Id) {
        await awsJson("servicecatalog", "AWS242ServiceCatalogService", "TerminateProvisionedProduct", { ProvisionedProductId: ppCol.selectedItems[0].Id, TerminateToken: `term-${Date.now()}` }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["sc", "provisioned"] });
      }
      notifySuccess("Removed");
    } catch (e) {
      notifyError("Delete failed", errMsg(e));
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title={`Create ${view === "portfolios" ? "portfolio" : "product"}`}
        description="Managed by Floci AWS Service Catalog."
        breadcrumbs={[{ text: "Service Catalog", href: "#servicecatalog/portfolios" }, { text: view, href: `#servicecatalog/${view}` }, { text: "Create", href: `#servicecatalog/${view}` }]}
        submitText="Create"
        submitting={busy}
        disableSubmit={!nameInput.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={handleCreate}
      >
        <Container header={<Header variant="h2">Details</Header>}>
          <SpaceBetween size="m">
            <FormField label="Name"><Input value={nameInput} onChange={({ detail }) => setNameInput(detail.value)} /></FormField>
            <FormField label="Owner / Provider"><Input value={ownerInput} onChange={({ detail }) => setOwnerInput(detail.value)} /></FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        info={<AwsInfoLink service="servicecatalog" view={view} />}
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            <Button disabled={(view === "portfolios" ? pfCol : view === "products" ? prCol : ppCol).selectedItems.length === 0} onClick={handleDelete}>
              {view === "provisioned" ? "Terminate" : "Delete"}
            </Button>
            {view !== "provisioned" && <Button variant="primary" onClick={() => setCreateOpen(true)}>Create</Button>}
          </SpaceBetween>
        }
      >
        <SpaceBetween direction="horizontal" size="xs" alignItems="center">
          <ServiceIcon id="servicecatalog" size="md" />
          <span>AWS Service Catalog</span>
        </SpaceBetween>
      </Header>
      {portQ.error && view === "portfolios" && <AccessDeniedAlert error={portQ.error} />}
      {prodQ.error && view === "products" && <AccessDeniedAlert error={prodQ.error} />}
      {provQ.error && view === "provisioned" && <AccessDeniedAlert error={provQ.error} />}
      {view === "portfolios" && <Table {...pfCol.tableProps} header={<Header variant="h2" counter={`(${portfolios.length})`}>Portfolios</Header>} loading={portQ.isLoading} />}
      {view === "products" && <Table {...prCol.tableProps} header={<Header variant="h2" counter={`(${products.length})`}>Products</Header>} loading={prodQ.isLoading} />}
      {view === "provisioned" && <Table {...ppCol.tableProps} header={<Header variant="h2" counter={`(${provisioned.length})`}>Provisioned products</Header>} loading={provQ.isLoading} />}
    </SpaceBetween>
  );
}
