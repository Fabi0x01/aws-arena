import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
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
import Tabs from "@cloudscape-design/components/tabs";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { CodeEditorPanel } from "../components/CodeEditorPanel";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";

interface Portfolio {
  Id?: string;
  ARN?: string;
  DisplayName?: string;
  ProviderName?: string;
  Description?: string;
}
interface ProductView {
  ProductViewSummary?: {
    ProductId?: string;
    Name?: string;
    Owner?: string;
    Type?: string;
    ShortDescription?: string;
  };
  ProductARN?: string;
}
interface ProvisionedProduct {
  Id?: string;
  Name?: string;
  Status?: string;
  ProductId?: string;
  ProductName?: string;
  StatusMessage?: string;
  Arn?: string;
}
interface OutputItem {
  OutputKey?: string;
  OutputValue?: string;
  Description?: string;
}

const DEFAULT_TEMPLATE = JSON.stringify(
  {
    AWSTemplateFormatVersion: "2010-09-09",
    Description: "Service Catalog product stack",
    Resources: {},
    Outputs: {
      StackStatus: { Value: "Provisioned via Service Catalog" },
    },
  },
  null,
  2,
);

export function ServiceCatalogPage() {
  useLayoutContentType("table");
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view =
    route.view === "products" ? "products" : route.view === "provisioned" ? "provisioned" : "portfolios";

  const portQ = useQuery({
    queryKey: ["sc", "portfolios", activeRegion],
    queryFn: () =>
      awsJson<{ PortfolioDetails?: Portfolio[] }>(
        "servicecatalog",
        "AWS242ServiceCatalogService",
        "ListPortfolios",
        {},
        "1.1",
        activeRegion,
      ),
  });
  const prodQ = useQuery({
    queryKey: ["sc", "products", activeRegion],
    queryFn: () =>
      awsJson<{ ProductViewDetails?: ProductView[] }>(
        "servicecatalog",
        "AWS242ServiceCatalogService",
        "SearchProductsAsAdmin",
        {},
        "1.1",
        activeRegion,
      ),
  });
  const provQ = useQuery({
    queryKey: ["sc", "provisioned", activeRegion],
    queryFn: () =>
      awsJson<{ ProvisionedProducts?: ProvisionedProduct[] }>(
        "servicecatalog",
        "AWS242ServiceCatalogService",
        "SearchProvisionedProducts",
        {},
        "1.1",
        activeRegion,
      ),
    enabled: view === "provisioned",
  });

  const portfolios = useMemo(() => portQ.data?.PortfolioDetails ?? [], [portQ.data?.PortfolioDetails]);
  const products = useMemo(() => prodQ.data?.ProductViewDetails ?? [], [prodQ.data?.ProductViewDetails]);
  const provisioned = useMemo(() => provQ.data?.ProvisionedProducts ?? [], [provQ.data?.ProvisionedProducts]);

  const pfCols = useMemo<AwsColumnDef<Portfolio>[]>(
    () => [
      { id: "name", header: "Display name", alwaysVisible: true, sortValue: (r) => r.DisplayName || "", cell: (r) => r.DisplayName || "—" },
      { id: "id", header: "Portfolio ID", sortValue: (r) => r.Id || "", cell: (r) => <AwsCopyableValue value={r.Id} copyLabel="ID" /> },
      { id: "owner", header: "Owner", sortValue: (r) => r.ProviderName || "", cell: (r) => r.ProviderName || "—" },
      { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.ARN} copyLabel="ARN" /> },
    ],
    [],
  );
  const prCols = useMemo<AwsColumnDef<ProductView>[]>(
    () => [
      { id: "name", header: "Product name", alwaysVisible: true, sortValue: (r) => r.ProductViewSummary?.Name || "", cell: (r) => r.ProductViewSummary?.Name || "—" },
      { id: "id", header: "Product ID", sortValue: (r) => r.ProductViewSummary?.ProductId || "", cell: (r) => <AwsCopyableValue value={r.ProductViewSummary?.ProductId} copyLabel="ID" /> },
      { id: "owner", header: "Owner", sortValue: (r) => r.ProductViewSummary?.Owner || "", cell: (r) => r.ProductViewSummary?.Owner || "—" },
      { id: "type", header: "Type", sortValue: (r) => r.ProductViewSummary?.Type || "", cell: (r) => r.ProductViewSummary?.Type || "CLOUD_FORMATION_TEMPLATE" },
    ],
    [],
  );
  const ppCols = useMemo<AwsColumnDef<ProvisionedProduct>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, sortValue: (r) => r.Name || "", cell: (r) => r.Name || "—" },
      {
        id: "status",
        header: "Status",
        sortValue: (r) => r.Status || "",
        cell: (r) => <StatusIndicator type={r.Status === "ERROR" ? "error" : "success"}>{r.Status || "AVAILABLE"}</StatusIndicator>,
      },
      { id: "product", header: "Product", sortValue: (r) => r.ProductName || r.ProductId || "", cell: (r) => r.ProductName || r.ProductId || "—" },
      { id: "id", header: "ID", cell: (r) => <AwsCopyableValue value={r.Id} copyLabel="ID" /> },
    ],
    [],
  );

  const pfCol = useAwsCollection({
    items: portfolios,
    columnDefinitions: pfCols,
    trackBy: (r) => r.Id || "",
    storageKey: "sc.portfolios",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter portfolios",
    filteringProperties: [
      { key: "name", propertyLabel: "Display name", getValue: (r) => r.DisplayName },
      { key: "owner", propertyLabel: "Owner", getValue: (r) => r.ProviderName },
      { key: "id", propertyLabel: "Portfolio ID", getValue: (r) => r.Id },
    ],
    emptyTitle: "No portfolios",
    emptySubtitle: "Create a portfolio to organize and share Service Catalog products.",
  });
  const prCol = useAwsCollection({
    items: products,
    columnDefinitions: prCols,
    trackBy: (r) => r.ProductViewSummary?.ProductId || "",
    storageKey: "sc.products",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter products",
    filteringProperties: [
      { key: "name", propertyLabel: "Product name", getValue: (r) => r.ProductViewSummary?.Name },
      { key: "owner", propertyLabel: "Owner", getValue: (r) => r.ProductViewSummary?.Owner },
      { key: "type", propertyLabel: "Type", getValue: (r) => r.ProductViewSummary?.Type },
    ],
    emptyTitle: "No products",
    emptySubtitle: "Create a product backed by a CloudFormation template.",
  });
  const ppCol = useAwsCollection({
    items: provisioned,
    columnDefinitions: ppCols,
    trackBy: (r) => r.Id || "",
    storageKey: "sc.provisioned",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter provisioned products",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (r) => r.Name },
      { key: "status", propertyLabel: "Status", getValue: (r) => r.Status },
      { key: "product", propertyLabel: "Product", getValue: (r) => r.ProductName || r.ProductId },
    ],
    emptyTitle: "No provisioned products",
    emptySubtitle: "Launch a product from your catalog to provision a CloudFormation stack.",
  });

  const selPF = view === "portfolios" ? pfCol.selectedItems[0] : undefined;
  const selPR = view === "products" ? prCol.selectedItems[0] : undefined;
  const selectedPP = view === "provisioned" ? ppCol.selectedItems[0] : undefined;

  const outputsQ = useQuery({
    queryKey: ["sc", "outputs", activeRegion, selectedPP?.Id],
    queryFn: () =>
      awsJson<{ Outputs?: OutputItem[] }>(
        "servicecatalog",
        "AWS242ServiceCatalogService",
        "GetProvisionedProductOutputs",
        { ProvisionedProductId: selectedPP!.Id },
        "1.1",
        activeRegion,
      ),
    enabled: Boolean(selectedPP?.Id),
  });

  useEffect(() => {
    if (selPF) {
      setSplitPanel({
        header: selPF.DisplayName || selPF.Id || "Portfolio",
        content: (
          <Tabs
            tabs={[
              {
                id: "details",
                label: "Details",
                content: (
                  <KeyValuePairs
                    columns={2}
                    items={[
                      { label: "Display name", value: selPF.DisplayName || "—" },
                      { label: "Portfolio ID", value: <AwsCopyableValue value={selPF.Id} copyLabel="ID" /> },
                      { label: "Owner", value: selPF.ProviderName || "—" },
                      { label: "ARN", value: <AwsCopyableValue value={selPF.ARN} copyLabel="ARN" /> },
                    ]}
                  />
                ),
              },
              {
                id: "json",
                label: "JSON",
                content: <CodeEditorPanel readOnly language="json" value={JSON.stringify(selPF, null, 2)} rows={8} />,
              },
            ]}
          />
        ),
      });
    } else if (selPR) {
      const s = selPR.ProductViewSummary;
      setSplitPanel({
        header: s?.Name || s?.ProductId || "Product",
        content: (
          <Tabs
            tabs={[
              {
                id: "details",
                label: "Details",
                content: (
                  <KeyValuePairs
                    columns={2}
                    items={[
                      { label: "Product name", value: s?.Name || "—" },
                      { label: "Product ID", value: <AwsCopyableValue value={s?.ProductId} copyLabel="ID" /> },
                      { label: "Owner", value: s?.Owner || "—" },
                      { label: "Type", value: s?.Type || "CLOUD_FORMATION_TEMPLATE" },
                      { label: "ARN", value: <AwsCopyableValue value={selPR.ProductARN} copyLabel="ARN" /> },
                    ]}
                  />
                ),
              },
              {
                id: "json",
                label: "Metadata",
                content: <CodeEditorPanel readOnly language="json" value={JSON.stringify(selPR, null, 2)} rows={10} />,
              },
            ]}
          />
        ),
      });
    } else if (selectedPP) {
      const outputs = outputsQ.data?.Outputs ?? [];
      setSplitPanel({
        header: selectedPP.Name || selectedPP.Id || "Provisioned product",
        content: (
          <Tabs
            tabs={[
              {
                id: "details",
                label: "Details",
                content: (
                  <SpaceBetween size="m">
                    <KeyValuePairs
                      columns={3}
                      items={[
                        {
                          label: "Status",
                          value: (
                            <StatusIndicator type={selectedPP.Status === "ERROR" ? "error" : "success"}>
                              {selectedPP.Status || "AVAILABLE"}
                            </StatusIndicator>
                          ),
                        },
                        { label: "Provisioned ID", value: <AwsCopyableValue value={selectedPP.Id} copyLabel="ID" /> },
                        { label: "Product", value: selectedPP.ProductName || selectedPP.ProductId || "—" },
                      ]}
                    />
                    {selectedPP.StatusMessage && <Box color="text-status-error">{selectedPP.StatusMessage}</Box>}
                  </SpaceBetween>
                ),
              },
              {
                id: "outputs",
                label: `Outputs (${outputs.length})`,
                content:
                  outputs.length === 0 ? (
                    <Box color="text-body-secondary">No stack outputs reported.</Box>
                  ) : (
                    <KeyValuePairs
                      columns={2}
                      items={outputs.map((o) => ({ label: o.OutputKey || "output", value: o.OutputValue || "—" }))}
                    />
                  ),
              },
            ]}
          />
        ),
      });
    } else {
      clearSplitPanel();
    }
  }, [selPF, selPR, selectedPP, outputsQ.data, setSplitPanel, clearSplitPanel]);

  useEffect(() => () => clearSplitPanel(), [clearSplitPanel]);

  const [createOpen, setCreateOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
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
        await awsJson(
          "servicecatalog",
          "AWS242ServiceCatalogService",
          "CreatePortfolio",
          {
            DisplayName: nameInput.trim(),
            ProviderName: ownerInput.trim() || "Platform",
            IdempotencyToken: `pf-${Date.now()}`,
          },
          "1.1",
          activeRegion,
        );
        await qc.invalidateQueries({ queryKey: ["sc", "portfolios"] });
      } else if (view === "products") {
        await awsJson(
          "servicecatalog",
          "AWS242ServiceCatalogService",
          "CreateProduct",
          {
            Name: nameInput.trim(),
            Owner: ownerInput.trim() || "Platform",
            ProductType: "CLOUD_FORMATION_TEMPLATE",
            IdempotencyToken: `pr-${Date.now()}`,
            ProvisioningArtifactParameters: {
              Name: "v1.0",
              Type: "CLOUD_FORMATION_TEMPLATE",
              Info: { TemplateBody: templateBody },
            },
          },
          "1.1",
          activeRegion,
        );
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
    const prodId = selPR?.ProductViewSummary?.ProductId;
    if (!prodId || !assocPortfolioId) return;
    setBusy(true);
    try {
      await awsJson(
        "servicecatalog",
        "AWS242ServiceCatalogService",
        "AssociateProductWithPortfolio",
        { PortfolioId: assocPortfolioId, ProductId: prodId },
        "1.1",
        activeRegion,
      );
      notifySuccess("Associated product with portfolio");
      setAssocModalOpen(false);
    } catch (e) {
      notifyError("Associate failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleProvision = async () => {
    const pid =
      provProductId || selPR?.ProductViewSummary?.ProductId || products[0]?.ProductViewSummary?.ProductId;
    if (!pid || !provName.trim()) return;
    setBusy(true);
    try {
      await awsJson(
        "servicecatalog",
        "AWS242ServiceCatalogService",
        "ProvisionProduct",
        {
          ProductId: pid,
          ProvisionedProductName: provName.trim(),
          ProvisionToken: `pp-${Date.now()}`,
        },
        "1.1",
        activeRegion,
      );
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
    setBusy(true);
    try {
      if (view === "portfolios" && selPF?.Id) {
        await awsJson("servicecatalog", "AWS242ServiceCatalogService", "DeletePortfolio", { Id: selPF.Id }, "1.1", activeRegion);
        await qc.invalidateQueries({ queryKey: ["sc", "portfolios"] });
      } else if (view === "products" && selPR?.ProductViewSummary?.ProductId) {
        await awsJson(
          "servicecatalog",
          "AWS242ServiceCatalogService",
          "DeleteProduct",
          { Id: selPR.ProductViewSummary.ProductId },
          "1.1",
          activeRegion,
        );
        await qc.invalidateQueries({ queryKey: ["sc", "products"] });
      } else if (view === "provisioned" && selectedPP?.Id) {
        await awsJson(
          "servicecatalog",
          "AWS242ServiceCatalogService",
          "TerminateProvisionedProduct",
          { ProvisionedProductId: selectedPP.Id, TerminateToken: `term-${Date.now()}` },
          "1.1",
          activeRegion,
        );
        await qc.invalidateQueries({ queryKey: ["sc", "provisioned"] });
      }
      notifySuccess("Removed");
      setDeleteOpen(false);
      clearSplitPanel();
    } catch (e) {
      notifyError("Delete failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title={`Create ${view === "portfolios" ? "portfolio" : "product"}`}
        description="Products provision AWS CloudFormation stacks and surface live stack outputs."
        service="servicecatalog"
        view={view}
        iconId="servicecatalog"
        submitLabel={view === "portfolios" ? "Create portfolio" : "Create product"}
        loading={busy}
        submitDisabled={!nameInput.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreate()}
      >
        <Container header={<Header variant="h2">Details</Header>}>
          <SpaceBetween size="m">
            <FormField label="Name">
              <Input value={nameInput} onChange={({ detail }) => setNameInput(detail.value)} />
            </FormField>
            <FormField label="Owner / Provider">
              <Input value={ownerInput} onChange={({ detail }) => setOwnerInput(detail.value)} />
            </FormField>
            {view === "products" && (
              <FormField label="CloudFormation template (JSON/YAML)">
                <CodeEditorPanel
                  value={templateBody}
                  language={templateBody.trim().startsWith("{") ? "json" : "yaml"}
                  onChange={setTemplateBody}
                  rows={12}
                  ariaLabel="CloudFormation template"
                />
              </FormField>
            )}
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  const activeCol = view === "portfolios" ? pfCol : view === "products" ? prCol : ppCol;
  const activeCount = view === "portfolios" ? portfolios.length : view === "products" ? products.length : provisioned.length;
  const activeLoading = view === "portfolios" ? portQ.isLoading : view === "products" ? prodQ.isLoading : provQ.isLoading;
  const activeError = view === "portfolios" ? portQ.error : view === "products" ? prodQ.error : provQ.error;
  const deleteTargetName =
    view === "portfolios"
      ? selPF?.DisplayName || selPF?.Id
      : view === "products"
        ? selPR?.ProductViewSummary?.Name || selPR?.ProductViewSummary?.ProductId
        : selectedPP?.Name || selectedPP?.Id;

  const actionItems =
    view === "products"
      ? [
          { id: "associate", text: "Add to portfolio", disabled: !selPR },
          { id: "launch", text: "Launch product", disabled: !selPR },
          { id: "delete", text: "Delete", disabled: !selPR },
        ]
      : [{ id: "delete", text: view === "provisioned" ? "Terminate" : "Delete", disabled: activeCol.selectedItems.length === 0 }];

  return (
    <>
      {activeError && (
        <Box padding={{ bottom: "s" }}>
          <AccessDeniedAlert error={activeError} />
        </Box>
      )}
      <Table
        {...(activeCol.tableProps as Record<string, unknown>)}
        items={activeCol.tableProps.items as never[]}
        columnDefinitions={activeCol.tableProps.columnDefinitions as never[]}
        variant="full-page"
        stickyHeader
        loading={activeLoading}
        header={
          <Header
            variant="awsui-h1-sticky"
            counter={`(${activeCount})`}
            info={<AwsInfoLink service="servicecatalog" view={view} />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => void qc.invalidateQueries({ queryKey: ["sc"] })} ariaLabel="Refresh" />
                <ButtonDropdown
                  disabled={activeCol.selectedItems.length === 0}
                  items={actionItems}
                  onItemClick={({ detail }) => {
                    if (detail.id === "associate") {
                      setAssocPortfolioId(portfolios[0]?.Id || "");
                      setAssocModalOpen(true);
                    } else if (detail.id === "launch") {
                      setProvProductId(selPR?.ProductViewSummary?.ProductId || "");
                      setProvModalOpen(true);
                    } else if (detail.id === "delete") {
                      setDeleteOpen(true);
                    }
                  }}
                >
                  Actions
                </ButtonDropdown>
                {view === "provisioned" ? (
                  <Button
                    variant="primary"
                    disabled={products.length === 0}
                    onClick={() => {
                      setProvProductId(products[0]?.ProductViewSummary?.ProductId || "");
                      setProvModalOpen(true);
                    }}
                  >
                    Provision product
                  </Button>
                ) : (
                  <Button variant="primary" onClick={() => setCreateOpen(true)}>
                    {view === "portfolios" ? "Create portfolio" : "Create product"}
                  </Button>
                )}
              </SpaceBetween>
            }
          >
            AWS Service Catalog
          </Header>
        }
      />

      <AwsConfirmDeleteModal
        visible={deleteOpen}
        title={view === "provisioned" ? "Terminate provisioned product" : view === "portfolios" ? "Delete portfolio" : "Delete product"}
        resourceType={view === "provisioned" ? "provisioned product" : view === "portfolios" ? "portfolio" : "product"}
        resourceNames={deleteTargetName ? [deleteTargetName] : []}
        confirmLabel={view === "provisioned" ? "Terminate" : "Delete"}
        loading={busy}
        onDismiss={() => setDeleteOpen(false)}
        onConfirm={() => void handleDelete()}
      />

      <Modal
        visible={assocModalOpen}
        onDismiss={() => setAssocModalOpen(false)}
        header="Associate product with portfolio"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setAssocModalOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} disabled={!assocPortfolioId} onClick={() => void handleAssociate()}>
                Associate
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <FormField label="Portfolio">
          <Select
            selectedOption={
              portfolios.find((p) => p.Id === assocPortfolioId)
                ? {
                    value: assocPortfolioId,
                    label: portfolios.find((p) => p.Id === assocPortfolioId)!.DisplayName || assocPortfolioId,
                  }
                : null
            }
            onChange={({ detail }) => setAssocPortfolioId(detail.selectedOption.value || "")}
            options={portfolios.map((p) => ({ value: p.Id || "", label: p.DisplayName || p.Id || "" }))}
          />
        </FormField>
      </Modal>

      <Modal
        visible={provModalOpen}
        onDismiss={() => setProvModalOpen(false)}
        header="Provision product"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setProvModalOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} disabled={!provName.trim()} onClick={() => void handleProvision()}>
                Launch
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Product">
            <Select
              selectedOption={
                products.find((p) => p.ProductViewSummary?.ProductId === provProductId)
                  ? {
                      value: provProductId,
                      label:
                        products.find((p) => p.ProductViewSummary?.ProductId === provProductId)!.ProductViewSummary?.Name ||
                        provProductId,
                    }
                  : null
              }
              onChange={({ detail }) => setProvProductId(detail.selectedOption.value || "")}
              options={products.map((p) => ({
                value: p.ProductViewSummary?.ProductId || "",
                label: p.ProductViewSummary?.Name || p.ProductViewSummary?.ProductId || "",
              }))}
            />
          </FormField>
          <FormField label="Provisioned product name">
            <Input value={provName} onChange={({ detail }) => setProvName(detail.value)} placeholder="team-stack-01" />
          </FormField>
        </SpaceBetween>
      </Modal>
    </>
  );
}
