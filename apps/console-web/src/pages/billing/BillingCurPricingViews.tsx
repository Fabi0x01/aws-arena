import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import { awsJson } from "../../awsClient";
import { AccessDeniedAlert } from "../../components/AccessDeniedAlert";
import { useAwsCollection, type AwsColumnDef } from "../../components/aws";
import { useFlash } from "../../context/ConsoleContext";

interface ReportDef {
  ReportName?: string;
  TimeUnit?: string;
  Format?: string;
  S3Bucket?: string;
  S3Prefix?: string;
  S3Region?: string;
}

interface PricingService {
  ServiceCode?: string;
  AttributeNames?: string[];
}

export function BillingCurView() {
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const curQ = useQuery({
    queryKey: ["billing", "cur"],
    queryFn: () =>
      awsJson<{ ReportDefinitions?: ReportDef[] }>(
        "cur", "AWSOrigamiServiceGatewayService", "DescribeReportDefinitions", {}, "1.1", "us-east-1",
      ),
  });
  const reports = useMemo(() => curQ.data?.ReportDefinitions ?? [], [curQ.data?.ReportDefinitions]);

  const cols = useMemo<AwsColumnDef<ReportDef>[]>(() => [
    { id: "name", header: "Report name", alwaysVisible: true, cell: (r) => r.ReportName || "—" },
    { id: "time", header: "Time unit", cell: (r) => r.TimeUnit || "HOURLY" },
    { id: "fmt", header: "Format", cell: (r) => r.Format || "Parquet" },
    { id: "bucket", header: "S3 bucket", cell: (r) => r.S3Bucket ? `s3://${r.S3Bucket}/${r.S3Prefix || ""}` : "—" },
  ], []);
  const col = useAwsCollection({ items: reports, columnDefinitions: cols, trackBy: (r) => r.ReportName || "", storageKey: "billing.cur", selectionType: "single", emptyTitle: "No Cost & Usage Reports" });

  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [bucket, setBucket] = useState("");
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const createReport = async () => {
    if (!name.trim() || !bucket.trim()) return;
    try {
      await awsJson("cur", "AWSOrigamiServiceGatewayService", "PutReportDefinition", {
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
      }, "1.1", "us-east-1");
      notifySuccess(`Created CUR report ${name.trim()}`);
      setOpen(false);
      setName("");
      setBucket("");
      await qc.invalidateQueries({ queryKey: ["billing", "cur"] });
    } catch (e) {
      notifyError("PutReportDefinition failed", errMsg(e));
    }
  };

  const deleteReport = async () => {
    const rn = col.selectedItems[0]?.ReportName;
    if (!rn) return;
    try {
      await awsJson("cur", "AWSOrigamiServiceGatewayService", "DeleteReportDefinition", { ReportName: rn }, "1.1", "us-east-1");
      notifySuccess(`Deleted ${rn}`);
      await qc.invalidateQueries({ queryKey: ["billing", "cur"] });
    } catch (e) {
      notifyError("DeleteReportDefinition failed", errMsg(e));
    }
  };

  return (
    <SpaceBetween size="l">
      {curQ.error && <AccessDeniedAlert error={curQ.error} />}
      <Table
        {...col.tableProps}
        header={
          <Header
            variant="h1"
            counter={`(${reports.length})`}
            description="CUR 2.0 / FOCUS 1.2 Parquet emission powered by Floci + floci-duck sidecar."
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button disabled={col.selectedItems.length === 0} onClick={deleteReport}>Delete</Button>
                <Button variant="primary" onClick={() => setOpen(true)}>Create report</Button>
              </SpaceBetween>
            }
          >
            Cost &amp; Usage Reports (CUR)
          </Header>
        }
        loading={curQ.isLoading}
      />
      <Modal visible={open} onDismiss={() => setOpen(false)} header="Create Cost & Usage Report" footer={<SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setOpen(false)}>Cancel</Button><Button variant="primary" onClick={createReport}>Create</Button></SpaceBetween>}>
        <SpaceBetween size="m">
          <FormField label="Report name"><Input value={name} onChange={({ detail }) => setName(detail.value)} placeholder="org-cur-hourly" /></FormField>
          <FormField label="Destination S3 bucket"><Input value={bucket} onChange={({ detail }) => setBucket(detail.value)} placeholder="billing-cur-bucket" /></FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}

export function BillingPricingView() {
  const { notifyError } = useFlash();
  const svcQ = useQuery({
    queryKey: ["billing", "pricing-services"],
    queryFn: () =>
      awsJson<{ Services?: PricingService[] }>(
        "pricing", "AWSPriceListService", "DescribeServices", { MaxResults: 50 }, "1.1", "us-east-1",
      ),
  });
  const services = useMemo(() => svcQ.data?.Services ?? [], [svcQ.data?.Services]);
  const [selectedCode, setSelectedCode] = useState("AmazonEC2");
  const [products, setProducts] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);

  const cols = useMemo<AwsColumnDef<PricingService>[]>(() => [
    { id: "code", header: "Service code", alwaysVisible: true, cell: (r) => r.ServiceCode || "—" },
    { id: "attrs", header: "Attributes", cell: (r) => (r.AttributeNames ?? []).slice(0, 6).join(", ") || "—" },
  ], []);
  const col = useAwsCollection({ items: services, columnDefinitions: cols, trackBy: (r) => r.ServiceCode || "", storageKey: "billing.pricing", emptyTitle: "No pricing services" });

  const loadProducts = async () => {
    if (!selectedCode.trim()) return;
    setBusy(true);
    try {
      const res = await awsJson<{ PriceList?: string[] }>(
        "pricing", "AWSPriceListService", "GetProducts", { ServiceCode: selectedCode.trim(), MaxResults: 5 }, "1.1", "us-east-1",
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
        header={<Header variant="h1" counter={`(${services.length})`} description="Query the static AWS Pricing catalog snapshot in Floci.">AWS Pricing Explorer</Header>}
        loading={svcQ.isLoading}
      />
      <Container header={<Header variant="h2">Product lookup (GetProducts)</Header>}>
        <SpaceBetween size="m">
          <FormField label="Service code"><Input value={selectedCode} onChange={({ detail }) => setSelectedCode(detail.value)} placeholder="AmazonEC2" /></FormField>
          <Button variant="primary" loading={busy} onClick={loadProducts}>Fetch sample products</Button>
          {products.length > 0 && <Box variant="code">{products.slice(0, 2).join("\n---\n")}</Box>}
        </SpaceBetween>
      </Container>
    </SpaceBetween>
  );
}
