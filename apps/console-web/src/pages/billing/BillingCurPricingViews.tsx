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
}

interface PricingService {
  ServiceCode?: string;
  AttributeNames?: string[];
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
      { id: "bucket", header: "S3 destination", cell: (r) => (r.S3Bucket ? `s3://${r.S3Bucket}/${r.S3Prefix || ""}` : "—") },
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
                    { label: "S3 region", value: selReport.S3Region || "us-east-1" },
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
            TimeUnit: "HOURLY",
            Format: "Parquet",
            Compression: "Parquet",
            AdditionalSchemaElements: ["RESOURCES"],
            S3Bucket: bucket.trim(),
            S3Prefix: "cur",
            S3Region: "us-east-1",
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
            description="Cost and Usage Reports (CUR 2.0 / FOCUS 1.2) delivered to Amazon S3."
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
        header="Create Cost & Usage Report"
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
          <FormField label="Destination S3 bucket">
            <Input value={bucket} onChange={({ detail }) => setBucket(detail.value)} placeholder="billing-cur-bucket" />
          </FormField>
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
  const [products, setProducts] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);

  const cols = useMemo<AwsColumnDef<PricingService>[]>(
    () => [
      { id: "code", header: "Service code", alwaysVisible: true, sortValue: (r) => r.ServiceCode || "", cell: (r) => r.ServiceCode || "—" },
      { id: "attrs", header: "Attributes", cell: (r) => (r.AttributeNames ?? []).slice(0, 6).join(", ") || "—" },
    ],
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

  const selSvc = col.selectedItems[0];

  useEffect(() => {
    if (!selSvc) {
      clearSplitPanel();
      return;
    }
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
  }, [selSvc, setSplitPanel, clearSplitPanel]);

  useEffect(() => () => clearSplitPanel(), [clearSplitPanel]);

  const loadProducts = async () => {
    if (!selectedCode.trim()) return;
    setBusy(true);
    try {
      const res = await awsJson<{ PriceList?: string[] }>(
        "pricing",
        "AWSPriceListService",
        "GetProducts",
        { ServiceCode: selectedCode.trim(), MaxResults: 5 },
        "1.1",
        "us-east-1",
      );
      setProducts(res.PriceList ?? []);
    } catch (e) {
      notifyError("GetProducts failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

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
      <Container header={<Header variant="h2">Product lookup (GetProducts)</Header>}>
        <SpaceBetween size="m">
          <FormField label="Service code">
            <Input value={selectedCode} onChange={({ detail }) => setSelectedCode(detail.value)} placeholder="AmazonEC2" />
          </FormField>
          <Button variant="primary" loading={busy} onClick={() => void loadProducts()}>
            Fetch sample products
          </Button>
          {products.length > 0 && (
            <CodeEditorPanel readOnly language="json" value={products.slice(0, 2).join("\n")} rows={12} />
          )}
        </SpaceBetween>
      </Container>
    </SpaceBetween>
  );
}
