import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { AwsCopyableValue, AwsCreatePage, AwsInfoLink, useAwsCollection, type AwsColumnDef } from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface Portfolio { Id?: string; ARN?: string; DisplayName?: string; ProviderName?: string; }
interface ProductView { ProductViewSummary?: { ProductId?: string; Name?: string; Owner?: string; Type?: string; ShortDescription?: string }; }
interface ProvisionedProduct { Id?: string; Name?: string; Status?: string; ProductId?: string; ProductName?: string; StatusMessage?: string; }
interface OutputItem { OutputKey?: string; OutputValue?: string; Description?: string; }

const DEFAULT_TEMPLATE = JSON.stringify({
  AWSTemplateFormatVersion: "2010-09-09",
  Description: "Service Catalog product stack",
  Resources: {},
  Outputs: {
    StackStatus: { Value: "Provisioned via Service Catalog" },
  },
}, null, 2);

export function ServiceCatalogPage() {
  useLayoutContentType("table");
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "products" ? "products" : route.view === "provisioned" ? "provisioned" : "portfolios";

  const portQ = useQuery({
    queryKey: ["sc", "portfolios", activeRegion],
    queryFn: () => awsJson<{ PortfolioDetails?: Portfolio[] }>("servicecatalog", "AWS242ServiceCatalogService", "ListPortfolios", {}, "1.1", activeRegion),
  });
  const prodQ = useQuery({
    queryKey: ["sc", "products", activeRegion],
    queryFn: () => awsJson<{ ProductViewDetails?: ProductView[] }>("servicecatalog", "AWS242ServiceCatalogService", "SearchProductsAsAdmin", {}, "1.1", activeRegion),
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
    { id: "status", header: "Status", cell: (r) => <StatusIndicator type={r.Status === "ERROR" ? "error" : "success"}>{r.Status || "AVAILABLE"}</StatusIndicator> },
    { id: "product", header: "Product", cell: (r) => r.ProductName || r.ProductId || "—" },
    { id: "id", header: "ID", cell: (r) => <AwsCopyableValue value={r.Id} copyLabel="ID" /> },
  ], []);

  const pfCol = useAwsCollection({ items: portfolios, columnDefinitions: pfCols, trackBy: (r) => r.Id || "", storageKey: "sc.portfolios", selectionType: "single", emptyTitle: "No portfolios" });
  const prCol = useAwsCollection({ items: products, columnDefinitions: prCols, trackBy: (r) => r.ProductViewSummary?.ProductId || "", storageKey: "sc.products", selectionType: "single", emptyTitle: "No products" });
  const ppCol = useAwsCollection({ items: provisioned, columnDefinitions: ppCols, trackBy: (r) => r.Id || "", storageKey: "sc.provisioned", selectionType: "single", emptyTitle: "No provisioned products" });

  const selectedPP = view === "provisioned" ? ppCol.selectedItems[0] : undefined;
  const outputsQ = useQuery({
    queryKey: ["sc", "outputs", activeRegion, selectedPP?.Id],
    queryFn: () => awsJson<{ Outputs?: OutputItem[] }>("servicecatalog", "AWS242ServiceCatalogService", "GetProvisionedProductOutputs", { ProvisionedProductId: selectedPP!.Id }, "1.1", activeRegion),
    enabled: Boolean(selectedPP?.Id),
  });

  useEffect(() => {
    if (!selectedPP) {
      clearSplitPanel();
      return;
    }
    const outputs = outputsQ.data?.Outputs ?? [];
    setSplitPanel(
      selectedPP.Name || selectedPP.Id || "Provisioned product",
      <SpaceBetween size="m">
        <KeyValuePairs
          columns={3}
          items={[
            { label: "Status", value: <StatusIndicator type={selectedPP.Status === "ERROR" ? "error" : "success"}>{selectedPP.Status || "AVAILABLE"}</StatusIndicator> },
            { label: "Provisioned ID", value: <AwsCopyableValue value={selectedPP.Id} copyLabel="ID" /> },
            { label: "Product", value: selectedPP.ProductName || selectedPP.ProductId || "—" },
          ]}
        />
        {selectedPP.StatusMessage && <Box color="text-status-error">{selectedPP.StatusMessage}</Box>}
        <Box variant="h3">CloudFormation stack outputs ({outputs.length})</Box>
        {outputs.length === 0 ? (
          <Box color="text-body-secondary">No stack outputs reported.</Box>
        ) : (
          <KeyValuePairs columns={2} items={outputs.map((o) => ({ label: o.OutputKey || "output", value: o.OutputValue || "—" }))} />
        )}
      </SpaceBetween>,
    );
  }, [selectedPP, outputsQ.data, setSplitPanel, clearSplitPanel]);

  useEffect(() => () => clearSplitPanel(), [clearSplitPanel]);

  const [createOpen, setCreateOpen] = useState(false);
  const [nameInput, setNameInput] = useState("");
  const [ownerInput, setOwnerInput] = useState("Platform Team");
  const [templateBody, setTemplateBody] = useState(DEFAULT_TEMPLATE);
  const [assocModalOpen, setAssocModalOpen] = useState(false);
  const [assocPortfolioId, setAssocPortfolioId] = useState("");
  const [provModalOpen, setProvModalOpen] = useState(false);
  const [provProductId, setProvProductId] = useState("");
  const [provName, setProvName] = useState("");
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
        await awsJson("servicecatalog", "AWS242ServiceCatalogService", "CreateProduct", {
          Name: nameInput.trim(),
          Owner: ownerInput.trim() || "Platform",
          ProductType: "CLOUD_FORMATION_TEMPLATE",
          IdempotencyToken: `pr-${Date.now()}`,
          ProvisioningArtifactParameters: { Name: "v1.0", Type: "CLOUD_FORMATION_TEMPLATE", Info: { TemplateBody: templateBody } },
        }, "1.1", activeRegion);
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

  const handleAssociate = async () => {
    const prodId = prCol.selectedItems[0]?.ProductViewSummary?.ProductId;
    if (!prodId || !assocPortfolioId) return;
    setBusy(true);
    try {
      await awsJson("servicecatalog", "AWS242ServiceCatalogService", "AssociateProductWithPortfolio", { PortfolioId: assocPortfolioId, ProductId: prodId }, "1.1", activeRegion);
      notifySuccess("Associated product with portfolio");
      setAssocModalOpen(false);
    } catch (e) {
      notifyError("Associate failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleProvision = async () => {
    const pid = provProductId || prCol.selectedItems[0]?.ProductViewSummary?.ProductId || products[0]?.ProductViewSummary?.ProductId;
    if (!pid || !provName.trim()) return;
    setBusy(true);
    try {
      await awsJson("servicecatalog", "AWS242ServiceCatalogService", "ProvisionProduct", {
        ProductId: pid,
        ProvisionedProductName: provName.trim(),
        ProvisionToken: `pp-${Date.now()}`,
      }, "1.1", activeRegion);
      notifySuccess(`Provisioned ${provName.trim()} via CloudFormation`);
      setProvModalOpen(false);
      setProvName("");
      await qc.invalidateQueries({ queryKey: ["sc", "provisioned"] });
    } catch (e) {
      notifyError("Provision failed", errMsg(e));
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
        clearSplitPanel();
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
        description="Products provision real AWS CloudFormation stacks and surface live stack outputs."
        service="servicecatalog"
        view={view}
        iconId="servicecatalog"
        submitLabel={view === "portfolios" ? "Create portfolio" : "Create product"}
        loading={busy}
        submitDisabled={!nameInput.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={handleCreate}
      >
        <Container header={<Header variant="h2">Details</Header>}>
          <SpaceBetween size="m">
            <FormField label="Name"><Input value={nameInput} onChange={({ detail }) => setNameInput(detail.value)} /></FormField>
            <FormField label="Owner / Provider"><Input value={ownerInput} onChange={({ detail }) => setOwnerInput(detail.value)} /></FormField>
            {view === "products" && (
              <FormField label="CloudFormation template (JSON/YAML)">
                <Textarea rows={10} value={templateBody} onChange={({ detail }) => setTemplateBody(detail.value)} />
              </FormField>
            )}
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
            <Button iconName="refresh" onClick={() => void qc.invalidateQueries({ queryKey: ["sc"] })} ariaLabel="Refresh" />
            {view === "products" && (
              <>
                <Button disabled={prCol.selectedItems.length === 0} onClick={() => { setAssocPortfolioId(portfolios[0]?.Id || ""); setAssocModalOpen(true); }}>
                  Add to portfolio
                </Button>
                <Button disabled={prCol.selectedItems.length === 0} onClick={() => { setProvProductId(prCol.selectedItems[0]?.ProductViewSummary?.ProductId || ""); setProvModalOpen(true); }}>
                  Launch product
                </Button>
              </>
            )}
            {view === "provisioned" && (
              <Button variant="primary" disabled={products.length === 0} onClick={() => { setProvProductId(products[0]?.ProductViewSummary?.ProductId || ""); setProvModalOpen(true); }}>
                Provision product
              </Button>
            )}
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

      <Modal
        visible={assocModalOpen}
        onDismiss={() => setAssocModalOpen(false)}
        header="Associate product with portfolio"
        footer={<SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setAssocModalOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} disabled={!assocPortfolioId} onClick={handleAssociate}>Associate</Button></SpaceBetween>}
      >
        <FormField label="Portfolio">
          <Select
            selectedOption={portfolios.find((p) => p.Id === assocPortfolioId) ? { value: assocPortfolioId, label: portfolios.find((p) => p.Id === assocPortfolioId)!.DisplayName || assocPortfolioId } : null}
            onChange={({ detail }) => setAssocPortfolioId(detail.selectedOption.value || "")}
            options={portfolios.map((p) => ({ value: p.Id || "", label: p.DisplayName || p.Id || "" }))}
          />
        </FormField>
      </Modal>

      <Modal
        visible={provModalOpen}
        onDismiss={() => setProvModalOpen(false)}
        header="Provision product"
        footer={<SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setProvModalOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} disabled={!provName.trim()} onClick={handleProvision}>Launch</Button></SpaceBetween>}
      >
        <SpaceBetween size="m">
          <FormField label="Product">
            <Select
              selectedOption={products.find((p) => p.ProductViewSummary?.ProductId === provProductId) ? { value: provProductId, label: products.find((p) => p.ProductViewSummary?.ProductId === provProductId)!.ProductViewSummary?.Name || provProductId } : null}
              onChange={({ detail }) => setProvProductId(detail.selectedOption.value || "")}
              options={products.map((p) => ({ value: p.ProductViewSummary?.ProductId || "", label: p.ProductViewSummary?.Name || p.ProductViewSummary?.ProductId || "" }))}
            />
          </FormField>
          <FormField label="Provisioned product name"><Input value={provName} onChange={({ detail }) => setProvName(detail.value)} placeholder="team-stack-01" /></FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
