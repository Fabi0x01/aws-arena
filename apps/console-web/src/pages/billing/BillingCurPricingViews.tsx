import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Modal from "@cloudscape-design/components/modal";
import Multiselect, { type MultiselectProps } from "@cloudscape-design/components/multiselect";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import { awsJson } from "../../awsClient";
import { AccessDeniedAlert } from "../../components/AccessDeniedAlert";
import { CodeEditorPanel } from "../../components/CodeEditorPanel";
import {
  AwsConfirmDeleteModal,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../../components/aws";
import { useConsole, useFlash } from "../../context/ConsoleContext";

interface ReportDef {
  ReportName?: string;
  TimeUnit?: string;
  Format?: string;
  Compression?: string;
  S3Bucket?: string;
  S3Prefix?: string;
  S3Region?: string;
  AdditionalSchemaElements?: string[];
}

interface PricingService {
  ServiceCode?: string;
  AttributeNames?: string[];
}

interface ParsedSkuRow {
  sku: string;
  serviceCode: string;
  productFamily: string;
  usageType: string;
  location: string;
  pricePerUnit: string;
  unit: string;
  description: string;
  rawJson: string;
}

const TIME_UNIT_OPTIONS = [
  { label: "HOURLY", value: "HOURLY" },
  { label: "DAILY", value: "DAILY" },
  { label: "MONTHLY", value: "MONTHLY" },
];

const FORMAT_OPTIONS = [
  { label: "Parquet", value: "Parquet" },
  { label: "textORcsv", value: "textORcsv" },
];

const COMPRESSION_OPTIONS = [
  { label: "Parquet", value: "Parquet" },
  { label: "GZIP", value: "GZIP" },
  { label: "ZIP", value: "ZIP" },
];

const SCHEMA_OPTIONS: MultiselectProps.Option[] = [
  { label: "RESOURCES", value: "RESOURCES" },
  { label: "SPLIT_COST_ALLOCATION_DATA", value: "SPLIT_COST_ALLOCATION_DATA" },
  { label: "MANUAL_DISCOUNT_COMPATIBILITY", value: "MANUAL_DISCOUNT_COMPATIBILITY" },
];

function parsePricingProduct(raw: string, fallbackService: string, idx: number): ParsedSkuRow {
  try {
    const obj = JSON.parse(raw) as {
      product?: {
        sku?: string;
        productFamily?: string;
        attributes?: Record<string, string>;
      };
      terms?: {
        OnDemand?: Record<
          string,
          {
            priceDimensions?: Record<
              string,
              {
                description?: string;
                unit?: string;
                pricePerUnit?: Record<string, string>;
              }
            >;
          }
        >;
      };
    };
    const attrs = obj.product?.attributes ?? {};
    let pricePerUnit = "—";
    let unit = "—";
    let description = "";
    const od = obj.terms?.OnDemand;
    if (od) {
      const firstOffer = Object.values(od)[0];
      const firstDim = firstOffer?.priceDimensions ? Object.values(firstOffer.priceDimensions)[0] : undefined;
      if (firstDim) {
        const usd = firstDim.pricePerUnit?.USD;
        pricePerUnit = usd !== undefined ? `$${usd}` : "—";
        unit = firstDim.unit || "—";
        description = firstDim.description || "";
      }
    }
    return {
      sku: obj.product?.sku || `${fallbackService}-${idx}`,
      serviceCode: attrs.servicecode || fallbackService,
      productFamily: obj.product?.productFamily || "—",
      usageType: attrs.usagetype || attrs.instanceType || "—",
      location: attrs.location || attrs.regionCode || "—",
      pricePerUnit,
      unit,
      description,
      rawJson: JSON.stringify(obj, null, 2),
    };
  } catch {
    return {
      sku: `${fallbackService}-${idx}`,
      serviceCode: fallbackService,
      productFamily: "—",
      usageType: "—",
      location: "—",
      pricePerUnit: "—",
      unit: "—",
      description: raw.slice(0, 80),
      rawJson: raw,
    };
  }
}

export function BillingCurView() {
  const { setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const curQ = useQuery({
    queryKey: ["billing", "cur"],
    queryFn: () =>
      awsJson<{ ReportDefinitions?: ReportDef[] }>(
        "cur",
        "AWSOrigamiServiceGatewayService",
        "DescribeReportDefinitions",
        {},
        "1.1",
        "us-east-1",
      ),
  });
  const reports = useMemo(() => curQ.data?.ReportDefinitions ?? [], [curQ.data?.ReportDefinitions]);

  const cols = useMemo<AwsColumnDef<ReportDef>[]>(
    () => [
      { id: "name", header: "Report name", alwaysVisible: true, sortValue: (r) => r.ReportName || "", cell: (r) => r.ReportName || "—" },
      { id: "time", header: "Time unit", sortValue: (r) => r.TimeUnit || "", cell: (r) => r.TimeUnit || "HOURLY" },
      { id: "fmt", header: "Format", cell: (r) => r.Format || "Parquet" },
      { id: "comp", header: "Compression", cell: (r) => r.Compression || "Parquet" },
      { id: "bucket", header: "S3 destination", cell: (r) => (r.S3Bucket ? `s3://${r.S3Bucket}/${r.S3Prefix || ""}` : "—") },
      { id: "region", header: "S3 region", cell: (r) => r.S3Region || "us-east-1" },
    ],
    [],
  );
  const col = useAwsCollection({
    items: reports,
    columnDefinitions: cols,
    trackBy: (r) => r.ReportName || "",
    storageKey: "billing.cur",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter reports",
    filteringProperties: [
      { key: "name", propertyLabel: "Report name", getValue: (r) => r.ReportName },
      { key: "bucket", propertyLabel: "S3 bucket", getValue: (r) => r.S3Bucket },
      { key: "format", propertyLabel: "Format", getValue: (r) => r.Format },
    ],
    emptyTitle: "No Cost & Usage Reports",
    emptySubtitle: "Create a Cost & Usage Report definition to deliver billing exports to Amazon S3.",
  });

  const selReport = col.selectedItems[0];

  useEffect(() => {
    if (!selReport) {
      clearSplitPanel();
      return;
    }
    setSplitPanel({
      header: `Report: ${selReport.ReportName || ""}`,
      open: true,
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
                    { label: "Report name", value: selReport.ReportName || "—" },
                    { label: "Time unit", value: selReport.TimeUnit || "HOURLY" },
                    { label: "Format", value: selReport.Format || "Parquet" },
                    { label: "Compression", value: selReport.Compression || "Parquet" },
                    { label: "S3 bucket", value: selReport.S3Bucket || "—" },
                    { label: "S3 prefix", value: selReport.S3Prefix || "—" },
                    { label: "S3 region", value: selReport.S3Region || "us-east-1" },
                    { label: "Schema elements", value: (selReport.AdditionalSchemaElements ?? []).join(", ") || "RESOURCES" },
                  ]}
                />
              ),
            },
            {
              id: "json",
              label: "JSON",
              content: <CodeEditorPanel readOnly language="json" value={JSON.stringify(selReport, null, 2)} rows={8} />,
            },
          ]}
        />
      ),
    });
  }, [selReport, setSplitPanel, clearSplitPanel]);

  useEffect(() => () => clearSplitPanel(), [clearSplitPanel]);

  const [open, setOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [name, setName] = useState("");
  const [bucket, setBucket] = useState("");
  const [prefix, setPrefix] = useState("cur");
  const [s3Region, setS3Region] = useState("us-east-1");
  const [timeUnit, setTimeUnit] = useState("HOURLY");
  const [format, setFormat] = useState("Parquet");
  const [compression, setCompression] = useState("Parquet");
  const [schemaElements, setSchemaElements] = useState<readonly MultiselectProps.Option[]>([SCHEMA_OPTIONS[0]]);
  const [busy, setBusy] = useState(false);
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const createReport = async () => {
    if (!name.trim() || !bucket.trim()) return;
    setBusy(true);
    try {
      await awsJson(
        "cur",
        "AWSOrigamiServiceGatewayService",
        "PutReportDefinition",
        {
          ReportDefinition: {
            ReportName: name.trim(),
            TimeUnit: timeUnit,
            Format: format,
            Compression: compression,
            AdditionalSchemaElements: schemaElements.map((o) => o.value || "").filter(Boolean),
            S3Bucket: bucket.trim(),
            S3Prefix: prefix.trim(),
            S3Region: s3Region.trim() || "us-east-1",
          },
        },
        "1.1",
        "us-east-1",
      );
      notifySuccess(`Created CUR report ${name.trim()}`);
      setOpen(false);
      setName("");
      setBucket("");
      await qc.invalidateQueries({ queryKey: ["billing", "cur"] });
    } catch (e) {
      notifyError("PutReportDefinition failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const deleteReport = async () => {
    if (!selReport?.ReportName) return;
    setBusy(true);
    try {
      await awsJson(
        "cur",
        "AWSOrigamiServiceGatewayService",
        "DeleteReportDefinition",
        { ReportName: selReport.ReportName },
        "1.1",
        "us-east-1",
      );
      notifySuccess(`Deleted ${selReport.ReportName}`);
      setDeleteOpen(false);
      clearSplitPanel();
      await qc.invalidateQueries({ queryKey: ["billing", "cur"] });
    } catch (e) {
      notifyError("DeleteReportDefinition failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      {curQ.error && (
        <Box padding={{ bottom: "s" }}>
          <AccessDeniedAlert error={curQ.error} />
        </Box>
      )}
      <Table
        {...col.tableProps}
        variant="full-page"
        stickyHeader
        loading={curQ.isLoading}
        header={
          <Header
            variant="awsui-h1-sticky"
            counter={`(${reports.length})`}
            info={<AwsInfoLink service="billing" view="cur" />}
            description="Cost and Usage Reports (CUR 2.0 / Data Exports) delivered to Amazon S3."
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" ariaLabel="Refresh" onClick={() => void qc.invalidateQueries({ queryKey: ["billing", "cur"] })} />
                <ButtonDropdown
                  disabled={!selReport}
                  items={[{ id: "delete", text: "Delete" }]}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteOpen(true);
                  }}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => setOpen(true)}>
                  Create report
                </Button>
              </SpaceBetween>
            }
          >
            Cost &amp; Usage Reports (CUR)
          </Header>
        }
      />
      <AwsConfirmDeleteModal
        visible={deleteOpen}
        title="Delete report definition"
        resourceType="report definition"
        resourceNames={selReport?.ReportName ? [selReport.ReportName] : []}
        loading={busy}
        onDismiss={() => setDeleteOpen(false)}
        onConfirm={() => void deleteReport()}
      />
      <Modal
        visible={open}
        onDismiss={() => setOpen(false)}
        header="Create Cost & Usage Report (Data Export)"
        size="large"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} disabled={!name.trim() || !bucket.trim()} onClick={() => void createReport()}>
                Create
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Report name">
            <Input value={name} onChange={({ detail }) => setName(detail.value)} placeholder="org-cur-hourly" />
          </FormField>
          <ColumnLayout columns={3}>
            <FormField label="Time unit">
              <Select
                selectedOption={TIME_UNIT_OPTIONS.find((o) => o.value === timeUnit) ?? TIME_UNIT_OPTIONS[0]}
                onChange={({ detail }) => setTimeUnit(detail.selectedOption.value || "HOURLY")}
                options={TIME_UNIT_OPTIONS}
              />
            </FormField>
            <FormField label="File format">
              <Select
                selectedOption={FORMAT_OPTIONS.find((o) => o.value === format) ?? FORMAT_OPTIONS[0]}
                onChange={({ detail }) => {
                  const next = detail.selectedOption.value || "Parquet";
                  setFormat(next);
                  setCompression(next === "Parquet" ? "Parquet" : "GZIP");
                }}
                options={FORMAT_OPTIONS}
              />
            </FormField>
            <FormField label="Compression">
              <Select
                selectedOption={COMPRESSION_OPTIONS.find((o) => o.value === compression) ?? COMPRESSION_OPTIONS[0]}
                onChange={({ detail }) => setCompression(detail.selectedOption.value || "Parquet")}
                options={COMPRESSION_OPTIONS}
              />
            </FormField>
          </ColumnLayout>
          <FormField label="Additional schema elements">
            <Multiselect
              selectedOptions={schemaElements}
              onChange={({ detail }) => setSchemaElements(detail.selectedOptions)}
              options={SCHEMA_OPTIONS}
              placeholder="Choose schema elements"
            />
          </FormField>
          <ColumnLayout columns={3}>
            <FormField label="Destination S3 bucket">
              <Input value={bucket} onChange={({ detail }) => setBucket(detail.value)} placeholder="billing-cur-bucket" />
            </FormField>
            <FormField label="S3 prefix">
              <Input value={prefix} onChange={({ detail }) => setPrefix(detail.value)} placeholder="cur" />
            </FormField>
            <FormField label="S3 region">
              <Input value={s3Region} onChange={({ detail }) => setS3Region(detail.value)} placeholder="us-east-1" />
            </FormField>
          </ColumnLayout>
        </SpaceBetween>
      </Modal>
    </>
  );
}

export function BillingPricingView() {
  const { setSplitPanel, clearSplitPanel } = useConsole();
  const { notifyError } = useFlash();
  const svcQ = useQuery({
    queryKey: ["billing", "pricing-services"],
    queryFn: () =>
      awsJson<{ Services?: PricingService[] }>(
        "pricing",
        "AWSPriceListService",
        "DescribeServices",
        { MaxResults: 50 },
        "1.1",
        "us-east-1",
      ),
  });
  const services = useMemo(() => svcQ.data?.Services ?? [], [svcQ.data?.Services]);
  const [selectedCode, setSelectedCode] = useState("AmazonEC2");
  const [products, setProducts] = useState<ParsedSkuRow[]>([]);
  const [busy, setBusy] = useState(false);

  const loadProducts = async (codeOverride?: string) => {
    const code = (codeOverride ?? selectedCode).trim();
    if (!code) return;
    setBusy(true);
    try {
      const res = await awsJson<{ PriceList?: string[] }>(
        "pricing",
        "AWSPriceListService",
        "GetProducts",
        { ServiceCode: code, MaxResults: 50 },
        "1.1",
        "us-east-1",
      );
      setProducts((res.PriceList ?? []).map((raw, i) => parsePricingProduct(raw, code, i)));
    } catch (e) {
      notifyError("GetProducts failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const cols = useMemo<AwsColumnDef<PricingService>[]>(
    () => [
      { id: "code", header: "Service code", alwaysVisible: true, sortValue: (r) => r.ServiceCode || "", cell: (r) => r.ServiceCode || "—" },
      { id: "attrs", header: "Attributes", cell: (r) => (r.AttributeNames ?? []).slice(0, 6).join(", ") || "—" },
      {
        id: "load",
        header: "Actions",
        cell: (r) => (
          <Button
            onClick={() => {
              const code = r.ServiceCode || "";
              setSelectedCode(code);
              void loadProducts(code);
            }}
          >
            Load SKUs
          </Button>
        ),
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [],
  );
  const col = useAwsCollection({
    items: services,
    columnDefinitions: cols,
    trackBy: (r) => r.ServiceCode || "",
    storageKey: "billing.pricing",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter services",
    filteringProperties: [{ key: "code", propertyLabel: "Service code", getValue: (r) => r.ServiceCode }],
    emptyTitle: "No pricing services",
    emptySubtitle: "No AWS Price List service definitions are available.",
  });

  const skuCols = useMemo<AwsColumnDef<ParsedSkuRow>[]>(
    () => [
      { id: "sku", header: "SKU", alwaysVisible: true, sortValue: (r) => r.sku, cell: (r) => <span className="aws-mono">{r.sku}</span> },
      { id: "family", header: "Product family", sortValue: (r) => r.productFamily, cell: (r) => r.productFamily },
      { id: "usage", header: "Usage / Instance type", sortValue: (r) => r.usageType, cell: (r) => <span className="aws-mono">{r.usageType}</span> },
      { id: "location", header: "Location", sortValue: (r) => r.location, cell: (r) => r.location },
      { id: "price", header: "On-Demand price", sortValue: (r) => r.pricePerUnit, cell: (r) => r.pricePerUnit },
      { id: "unit", header: "Unit", sortValue: (r) => r.unit, cell: (r) => r.unit },
    ],
    [],
  );
  const skuCol = useAwsCollection({
    items: products,
    columnDefinitions: skuCols,
    trackBy: (r) => r.sku,
    storageKey: "billing.pricing.skus",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter SKUs",
    filteringProperties: [
      { key: "sku", propertyLabel: "SKU", getValue: (r) => r.sku },
      { key: "usage", propertyLabel: "Usage type", getValue: (r) => r.usageType },
      { key: "location", propertyLabel: "Location", getValue: (r) => r.location },
    ],
    emptyTitle: "No SKUs loaded",
    emptySubtitle: "Select a service code and choose Explore SKUs to inspect On-Demand pricing.",
  });

  const selSvc = col.selectedItems[0];
  const selSku = skuCol.selectedItems[0];

  useEffect(() => {
    if (selSku) {
      setSplitPanel({
        header: `SKU: ${selSku.sku}`,
        open: true,
        content: (
          <Tabs
            tabs={[
              {
                id: "summary",
                label: "Summary",
                content: (
                  <KeyValuePairs
                    columns={2}
                    items={[
                      { label: "SKU", value: selSku.sku },
                      { label: "Service", value: selSku.serviceCode },
                      { label: "Product family", value: selSku.productFamily },
                      { label: "Usage type", value: selSku.usageType },
                      { label: "On-Demand price", value: `${selSku.pricePerUnit} / ${selSku.unit}` },
                      { label: "Description", value: selSku.description || "—" },
                    ]}
                  />
                ),
              },
              {
                id: "json",
                label: "Offer JSON",
                content: <CodeEditorPanel readOnly language="json" value={selSku.rawJson} rows={14} />,
              },
            ]}
          />
        ),
      });
      return;
    }
    if (selSvc) {
      setSplitPanel({
        header: `Service: ${selSvc.ServiceCode || ""}`,
        open: true,
        content: (
          <KeyValuePairs
            columns={1}
            items={[
              { label: "Service code", value: selSvc.ServiceCode || "—" },
              { label: "Attributes", value: (selSvc.AttributeNames ?? []).join(", ") || "—" },
            ]}
          />
        ),
      });
      return;
    }
    clearSplitPanel();
  }, [selSku, selSvc, setSplitPanel, clearSplitPanel]);

  useEffect(() => () => clearSplitPanel(), [clearSplitPanel]);

  return (
    <SpaceBetween size="l">
      {svcQ.error && <AccessDeniedAlert error={svcQ.error} />}
      <Table
        {...col.tableProps}
        variant="full-page"
        stickyHeader
        loading={svcQ.isLoading}
        header={
          <Header
            variant="awsui-h1-sticky"
            counter={`(${services.length})`}
            info={<AwsInfoLink service="billing" view="pricing" />}
            description="Browse AWS service pricing offers and SKU attributes."
            actions={<Button iconName="refresh" ariaLabel="Refresh" onClick={() => void svcQ.refetch()} />}
          >
            AWS Pricing Explorer
          </Header>
        }
      />
      <Container
        header={
          <Header
            variant="h2"
            counter={products.length > 0 ? `(${products.length})` : undefined}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Input
                  value={selectedCode}
                  onChange={({ detail }) => setSelectedCode(detail.value)}
                  placeholder="AmazonEC2"
                />
                <Button variant="primary" loading={busy} onClick={() => void loadProducts()}>
                  Explore SKUs
                </Button>
              </SpaceBetween>
            }
          >
            SKU Price List ({selectedCode})
          </Header>
        }
      >
        <Table {...skuCol.tableProps} stickyHeader={false} loading={busy} />
      </Container>
    </SpaceBetween>
  );
}
