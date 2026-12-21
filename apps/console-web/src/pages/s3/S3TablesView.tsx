import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import { awsRest } from "../../awsClient";
import { AccessDeniedAlert } from "../../components/AccessDeniedAlert";
import { AwsCopyableValue, useAwsCollection, type AwsColumnDef } from "../../components/aws";
import { useConsole, useFlash } from "../../context/ConsoleContext";

interface TableBucket { arn?: string; name?: string; createdAt?: string; }
interface TableSummary { name?: string; tableARN?: string; namespace?: string[]; type?: string; }

export function S3TablesView() {
  const { activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();

  const bucketsQ = useQuery({
    queryKey: ["s3tables", "buckets", activeRegion],
    queryFn: () => awsRest<{ tableBuckets?: TableBucket[] }>("s3tables", "ListTableBuckets", "GET", "/buckets", { region: activeRegion, parseJson: true }),
  });
  const buckets = useMemo(() => bucketsQ.data?.tableBuckets ?? [], [bucketsQ.data?.tableBuckets]);
  const [selectedArn, setSelectedArn] = useState("");
  const effArn = selectedArn || buckets[0]?.arn || "";

  const tablesQ = useQuery({
    queryKey: ["s3tables", "tables", activeRegion, effArn],
    queryFn: () =>
      awsRest<{ tables?: TableSummary[] }>("s3tables", "ListTables", "GET", `/tables/${encodeURIComponent(effArn)}`, { region: activeRegion, parseJson: true }),
    enabled: !!effArn,
  });
  const tables = useMemo(() => tablesQ.data?.tables ?? [], [tablesQ.data?.tables]);

  const bucketCols = useMemo<AwsColumnDef<TableBucket>[]>(() => [
    { id: "name", header: "Table bucket name", alwaysVisible: true, sortValue: (r) => r.name || "", cell: (r) => r.name || "—" },
    { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.arn} copyLabel="ARN" /> },
  ], []);
  const tblCols = useMemo<AwsColumnDef<TableSummary>[]>(() => [
    { id: "name", header: "Table name", alwaysVisible: true, cell: (r) => r.name || "—" },
    { id: "ns", header: "Namespace", cell: (r) => (r.namespace ?? []).join(".") || "—" },
    { id: "arn", header: "Table ARN", cell: (r) => <AwsCopyableValue value={r.tableARN} copyLabel="ARN" /> },
  ], []);

  const bCol = useAwsCollection({ items: buckets, columnDefinitions: bucketCols, trackBy: (r) => r.arn || r.name || "", storageKey: "s3tables.buckets", selectionType: "single", emptyTitle: "No S3 table buckets" });
  const tCol = useAwsCollection({ items: tables, columnDefinitions: tblCols, trackBy: (r) => r.tableARN || r.name || "", storageKey: "s3tables.tables", selectionType: "single", emptyTitle: "No Iceberg tables" });

  const [createBucketOpen, setCreateBucketOpen] = useState(false);
  const [bucketName, setBucketName] = useState("");
  const [createTableOpen, setCreateTableOpen] = useState(false);
  const [nsName, setNsName] = useState("analytics");
  const [tblName, setTblName] = useState("");

  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const createBucket = async () => {
    if (!bucketName.trim()) return;
    try {
      const res = await awsRest<{ arn?: string }>("s3tables", "CreateTableBucket", "PUT", "/buckets", { region: activeRegion, body: { name: bucketName.trim() }, parseJson: true });
      if (res.arn) setSelectedArn(res.arn);
      notifySuccess(`Created table bucket ${bucketName.trim()}`);
      setCreateBucketOpen(false);
      setBucketName("");
      await qc.invalidateQueries({ queryKey: ["s3tables", "buckets"] });
    } catch (e) {
      notifyError("CreateTableBucket failed", errMsg(e));
    }
  };

  const deleteBucket = async () => {
    const arn = bCol.selectedItems[0]?.arn;
    if (!arn) return;
    try {
      await awsRest("s3tables", "DeleteTableBucket", "DELETE", `/buckets/${encodeURIComponent(arn)}`, { region: activeRegion });
      notifySuccess("Deleted table bucket");
      await qc.invalidateQueries({ queryKey: ["s3tables", "buckets"] });
    } catch (e) {
      notifyError("DeleteTableBucket failed", errMsg(e));
    }
  };

  const createTable = async () => {
    if (!effArn || !nsName.trim() || !tblName.trim()) return;
    try {
      await awsRest("s3tables", "CreateNamespace", "PUT", `/namespaces/${encodeURIComponent(effArn)}`, { region: activeRegion, body: { namespace: [nsName.trim()] }, parseJson: true }).catch(() => undefined);
      await awsRest("s3tables", "CreateTable", "PUT", `/tables/${encodeURIComponent(effArn)}/${encodeURIComponent(nsName.trim())}`, { region: activeRegion, body: { name: tblName.trim(), format: "ICEBERG" }, parseJson: true });
      notifySuccess(`Created Iceberg table ${nsName.trim()}.${tblName.trim()}`);
      setCreateTableOpen(false);
      setTblName("");
      await qc.invalidateQueries({ queryKey: ["s3tables", "tables"] });
    } catch (e) {
      notifyError("CreateTable failed", errMsg(e));
    }
  };

  const deleteTable = async () => {
    const tbl = tCol.selectedItems[0];
    if (!effArn || !tbl?.name) return;
    const ns = (tbl.namespace ?? [])[0] || "analytics";
    try {
      await awsRest("s3tables", "DeleteTable", "DELETE", `/tables/${encodeURIComponent(effArn)}/${encodeURIComponent(ns)}/${encodeURIComponent(tbl.name)}`, { region: activeRegion });
      notifySuccess(`Deleted table ${ns}.${tbl.name}`);
      await qc.invalidateQueries({ queryKey: ["s3tables", "tables"] });
    } catch (e) {
      notifyError("DeleteTable failed", errMsg(e));
    }
  };

  const bucketOpts = buckets.map((b) => ({ label: b.name || b.arn || "", value: b.arn || "" }));

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="Apache Iceberg table buckets, namespaces, and tables managed by Floci S3 Tables."
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            <Button disabled={bCol.selectedItems.length === 0} onClick={() => void deleteBucket()}>Delete bucket</Button>
            <Button disabled={tCol.selectedItems.length === 0} onClick={() => void deleteTable()}>Delete table</Button>
            <Button onClick={() => setCreateTableOpen(true)} disabled={!effArn}>Create table</Button>
            <Button variant="primary" onClick={() => setCreateBucketOpen(true)}>Create table bucket</Button>
          </SpaceBetween>
        }
      >
        S3 Table buckets
      </Header>
      {bucketsQ.error && <AccessDeniedAlert error={bucketsQ.error} />}
      <Table {...bCol.tableProps} header={<Header variant="h2" counter={`(${buckets.length})`}>Table buckets</Header>} loading={bucketsQ.isLoading} />
      <Container header={<Header variant="h2">Tables in bucket</Header>}>
        <SpaceBetween size="m">
          <FormField label="Table bucket">
            <Select
              selectedOption={bucketOpts.find((o) => o.value === effArn) ?? null}
              onChange={({ detail }) => setSelectedArn(detail.selectedOption.value || "")}
              options={bucketOpts}
              placeholder="Select a table bucket"
            />
          </FormField>
          <Table {...tCol.tableProps} header={<Header variant="h3" counter={`(${tables.length})`}>Iceberg tables</Header>} loading={tablesQ.isLoading} />
        </SpaceBetween>
      </Container>
      <Modal visible={createBucketOpen} onDismiss={() => setCreateBucketOpen(false)} header="Create table bucket" footer={<SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setCreateBucketOpen(false)}>Cancel</Button><Button variant="primary" onClick={() => void createBucket()}>Create</Button></SpaceBetween>}>
        <FormField label="Bucket name"><Input value={bucketName} onChange={({ detail }) => setBucketName(detail.value)} placeholder="analytics-tables" /></FormField>
      </Modal>
      <Modal visible={createTableOpen} onDismiss={() => setCreateTableOpen(false)} header="Create Iceberg table" footer={<SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setCreateTableOpen(false)}>Cancel</Button><Button variant="primary" onClick={() => void createTable()}>Create</Button></SpaceBetween>}>
        <SpaceBetween size="m">
          <FormField label="Namespace"><Input value={nsName} onChange={({ detail }) => setNsName(detail.value)} /></FormField>
          <FormField label="Table name"><Input value={tblName} onChange={({ detail }) => setTblName(detail.value)} placeholder="events" /></FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
