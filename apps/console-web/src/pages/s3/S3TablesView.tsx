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
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import { awsRest } from "../../awsClient";
import { AccessDeniedAlert } from "../../components/AccessDeniedAlert";
import { CodeEditorPanel } from "../../components/CodeEditorPanel";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../../components/aws";
import { useConsole, useFlash } from "../../context/ConsoleContext";

interface TableBucket {
  arn?: string;
  name?: string;
  createdAt?: string;
}
interface TableSummary {
  name?: string;
  tableARN?: string;
  namespace?: string[];
  type?: string;
}

export function S3TablesView() {
  const { activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();

  const bucketsQ = useQuery({
    queryKey: ["s3tables", "buckets", activeRegion],
    queryFn: () =>
      awsRest<{ tableBuckets?: TableBucket[] }>("s3tables", "ListTableBuckets", "GET", "/buckets", {
        region: activeRegion,
        parseJson: true,
      }),
  });
  const buckets = useMemo(() => bucketsQ.data?.tableBuckets ?? [], [bucketsQ.data?.tableBuckets]);
  const [selectedArn, setSelectedArn] = useState("");
  const effArn = selectedArn || buckets[0]?.arn || "";

  const tablesQ = useQuery({
    queryKey: ["s3tables", "tables", activeRegion, effArn],
    queryFn: () =>
      awsRest<{ tables?: TableSummary[] }>("s3tables", "ListTables", "GET", `/tables/${encodeURIComponent(effArn)}`, {
        region: activeRegion,
        parseJson: true,
      }),
    enabled: !!effArn,
  });
  const tables = useMemo(() => tablesQ.data?.tables ?? [], [tablesQ.data?.tables]);

  const bucketCols = useMemo<AwsColumnDef<TableBucket>[]>(
    () => [
      { id: "name", header: "Table bucket name", alwaysVisible: true, sortValue: (r) => r.name || "", cell: (r) => r.name || "—" },
      { id: "created", header: "Created", sortValue: (r) => r.createdAt || "", cell: (r) => r.createdAt || "—" },
      { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.arn} copyLabel="ARN" /> },
    ],
    [],
  );
  const tblCols = useMemo<AwsColumnDef<TableSummary>[]>(
    () => [
      { id: "name", header: "Table name", alwaysVisible: true, sortValue: (r) => r.name || "", cell: (r) => r.name || "—" },
      { id: "ns", header: "Namespace", sortValue: (r) => (r.namespace ?? []).join("."), cell: (r) => (r.namespace ?? []).join(".") || "—" },
      { id: "type", header: "Format", cell: (r) => r.type || "ICEBERG" },
      { id: "arn", header: "Table ARN", cell: (r) => <AwsCopyableValue value={r.tableARN} copyLabel="ARN" /> },
    ],
    [],
  );

  const bCol = useAwsCollection({
    items: buckets,
    columnDefinitions: bucketCols,
    trackBy: (r) => r.arn || r.name || "",
    storageKey: "s3tables.buckets",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter table buckets",
    filteringProperties: [{ key: "name", propertyLabel: "Bucket name", getValue: (r) => r.name }],
    emptyTitle: "No S3 table buckets",
    emptySubtitle: "Create an S3 table bucket to store Apache Iceberg tables.",
  });
  const tCol = useAwsCollection({
    items: tables,
    columnDefinitions: tblCols,
    trackBy: (r) => r.tableARN || r.name || "",
    storageKey: "s3tables.tables",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter Iceberg tables",
    filteringProperties: [
      { key: "name", propertyLabel: "Table name", getValue: (r) => r.name },
      { key: "namespace", propertyLabel: "Namespace", getValue: (r) => (r.namespace ?? []).join(".") },
    ],
    emptyTitle: "No Iceberg tables",
    emptySubtitle: "Create a namespace and Apache Iceberg table in the selected table bucket.",
  });

  const selBucket = bCol.selectedItems[0];
  const selTable = tCol.selectedItems[0];

  useEffect(() => {
    if (selTable) {
      setSplitPanel({
        header: `Table: ${selTable.name || ""}`,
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
                      { label: "Table name", value: selTable.name || "—" },
                      { label: "Namespace", value: (selTable.namespace ?? []).join(".") || "—" },
                      { label: "Format", value: selTable.type || "ICEBERG" },
                      { label: "Table ARN", value: <AwsCopyableValue value={selTable.tableARN} copyLabel="ARN" /> },
                    ]}
                  />
                ),
              },
              {
                id: "metadata",
                label: "Metadata JSON",
                content: <CodeEditorPanel readOnly language="json" value={JSON.stringify(selTable, null, 2)} rows={8} />,
              },
            ]}
          />
        ),
      });
    } else if (selBucket) {
      setSplitPanel({
        header: `Table bucket: ${selBucket.name || ""}`,
        open: true,
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Bucket name", value: selBucket.name || "—" },
              { label: "Created", value: selBucket.createdAt || "—" },
              { label: "ARN", value: <AwsCopyableValue value={selBucket.arn} copyLabel="ARN" /> },
            ]}
          />
        ),
      });
    } else {
      clearSplitPanel();
    }
  }, [selBucket, selTable, setSplitPanel, clearSplitPanel]);

  useEffect(() => () => clearSplitPanel(), [clearSplitPanel]);

  const [createBucketOpen, setCreateBucketOpen] = useState(false);
  const [bucketName, setBucketName] = useState("");
  const [createTableOpen, setCreateTableOpen] = useState(false);
  const [nsName, setNsName] = useState("analytics");
  const [tblName, setTblName] = useState("");
  const [deleteBucketOpen, setDeleteBucketOpen] = useState(false);
  const [deleteTableOpen, setDeleteTableOpen] = useState(false);
  const [busy, setBusy] = useState(false);

  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const createBucket = async () => {
    if (!bucketName.trim()) return;
    setBusy(true);
    try {
      const res = await awsRest<{ arn?: string }>("s3tables", "CreateTableBucket", "PUT", "/buckets", {
        region: activeRegion,
        body: { name: bucketName.trim() },
        parseJson: true,
      });
      if (res.arn) setSelectedArn(res.arn);
      notifySuccess(`Created table bucket ${bucketName.trim()}`);
      setCreateBucketOpen(false);
      setBucketName("");
      await qc.invalidateQueries({ queryKey: ["s3tables", "buckets"] });
    } catch (e) {
      notifyError("CreateTableBucket failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const deleteBucket = async () => {
    if (!selBucket?.arn) return;
    setBusy(true);
    try {
      await awsRest("s3tables", "DeleteTableBucket", "DELETE", `/buckets/${encodeURIComponent(selBucket.arn)}`, {
        region: activeRegion,
      });
      notifySuccess("Deleted table bucket");
      setDeleteBucketOpen(false);
      clearSplitPanel();
      await qc.invalidateQueries({ queryKey: ["s3tables", "buckets"] });
    } catch (e) {
      notifyError("DeleteTableBucket failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const createTable = async () => {
    if (!effArn || !nsName.trim() || !tblName.trim()) return;
    setBusy(true);
    try {
      await awsRest("s3tables", "CreateNamespace", "PUT", `/namespaces/${encodeURIComponent(effArn)}`, {
        region: activeRegion,
        body: { namespace: [nsName.trim()] },
        parseJson: true,
      }).catch(() => undefined);
      await awsRest("s3tables", "CreateTable", "PUT", `/tables/${encodeURIComponent(effArn)}/${encodeURIComponent(nsName.trim())}`, {
        region: activeRegion,
        body: { name: tblName.trim(), format: "ICEBERG" },
        parseJson: true,
      });
      notifySuccess(`Created Iceberg table ${nsName.trim()}.${tblName.trim()}`);
      setCreateTableOpen(false);
      setTblName("");
      await qc.invalidateQueries({ queryKey: ["s3tables", "tables"] });
    } catch (e) {
      notifyError("CreateTable failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const deleteTable = async () => {
    if (!effArn || !selTable?.name) return;
    const ns = (selTable.namespace ?? [])[0] || "analytics";
    setBusy(true);
    try {
      await awsRest("s3tables", "DeleteTable", "DELETE", `/tables/${encodeURIComponent(effArn)}/${encodeURIComponent(ns)}/${encodeURIComponent(selTable.name)}`, {
        region: activeRegion,
      });
      notifySuccess(`Deleted table ${ns}.${selTable.name}`);
      setDeleteTableOpen(false);
      clearSplitPanel();
      await qc.invalidateQueries({ queryKey: ["s3tables", "tables"] });
    } catch (e) {
      notifyError("DeleteTable failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const bucketOpts = buckets.map((b) => ({ label: b.name || b.arn || "", value: b.arn || "" }));

  return (
    <SpaceBetween size="l">
      {bucketsQ.error && <AccessDeniedAlert error={bucketsQ.error} />}
      <Table
        {...bCol.tableProps}
        variant="full-page"
        stickyHeader
        loading={bucketsQ.isLoading}
        header={
          <Header
            variant="awsui-h1-sticky"
            counter={`(${buckets.length})`}
            info={<AwsInfoLink service="s3" view="table-buckets" />}
            description="Organize and manage Apache Iceberg table buckets, namespaces, and tables."
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" ariaLabel="Refresh" onClick={() => void qc.invalidateQueries({ queryKey: ["s3tables"] })} />
                <ButtonDropdown
                  disabled={!selBucket}
                  items={[{ id: "delete", text: "Delete bucket" }]}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteBucketOpen(true);
                  }}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => setCreateBucketOpen(true)}>
                  Create table bucket
                </Button>
              </SpaceBetween>
            }
          >
            S3 Table buckets
          </Header>
        }
      />

      <Container
        header={
          <Header
            variant="h2"
            counter={`(${tables.length})`}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button disabled={!selTable} onClick={() => setDeleteTableOpen(true)}>
                  Delete table
                </Button>
                <Button variant="primary" onClick={() => setCreateTableOpen(true)} disabled={!effArn}>
                  Create table
                </Button>
              </SpaceBetween>
            }
          >
            Iceberg tables
          </Header>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Table bucket">
            <Select
              selectedOption={bucketOpts.find((o) => o.value === effArn) ?? null}
              onChange={({ detail }) => setSelectedArn(detail.selectedOption.value || "")}
              options={bucketOpts}
              placeholder="Select a table bucket"
            />
          </FormField>
          <Table {...tCol.tableProps} variant="embedded" loading={tablesQ.isLoading} />
        </SpaceBetween>
      </Container>

      <AwsConfirmDeleteModal
        visible={deleteBucketOpen}
        title="Delete table bucket"
        resourceType="table bucket"
        resourceNames={selBucket?.name ? [selBucket.name] : []}
        loading={busy}
        onDismiss={() => setDeleteBucketOpen(false)}
        onConfirm={() => void deleteBucket()}
      />
      <AwsConfirmDeleteModal
        visible={deleteTableOpen}
        title="Delete Iceberg table"
        resourceType="table"
        resourceNames={selTable?.name ? [selTable.name] : []}
        loading={busy}
        onDismiss={() => setDeleteTableOpen(false)}
        onConfirm={() => void deleteTable()}
      />
      <Modal
        visible={createBucketOpen}
        onDismiss={() => setCreateBucketOpen(false)}
        header="Create table bucket"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setCreateBucketOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} disabled={!bucketName.trim()} onClick={() => void createBucket()}>
                Create
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <FormField label="Bucket name">
          <Input value={bucketName} onChange={({ detail }) => setBucketName(detail.value)} placeholder="analytics-tables" />
        </FormField>
      </Modal>
      <Modal
        visible={createTableOpen}
        onDismiss={() => setCreateTableOpen(false)}
        header="Create Iceberg table"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setCreateTableOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} disabled={!nsName.trim() || !tblName.trim()} onClick={() => void createTable()}>
                Create
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Namespace">
            <Input value={nsName} onChange={({ detail }) => setNsName(detail.value)} />
          </FormField>
          <FormField label="Table name">
            <Input value={tblName} onChange={({ detail }) => setTblName(detail.value)} placeholder="events" />
          </FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
