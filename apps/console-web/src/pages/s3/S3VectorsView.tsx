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

interface VectorBucket {
  vectorBucketName?: string;
  vectorBucketArn?: string;
}
interface VectorIndex {
  indexName?: string;
  dimension?: number;
  distanceMetric?: string;
  dataType?: string;
}
interface QueryHit {
  key?: string;
  distance?: number;
  metadata?: Record<string, unknown>;
}

const METRIC_OPTIONS = [
  { label: "cosine", value: "cosine" },
  { label: "euclidean", value: "euclidean" },
];

export function S3VectorsView() {
  const { activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();

  const bucketsQ = useQuery({
    queryKey: ["s3vectors", "buckets", activeRegion],
    queryFn: () =>
      awsRest<{ vectorBuckets?: VectorBucket[] }>("s3vectors", "ListVectorBuckets", "POST", "/ListVectorBuckets", {
        region: activeRegion,
        body: {},
        parseJson: true,
      }),
  });
  const buckets = useMemo(() => bucketsQ.data?.vectorBuckets ?? [], [bucketsQ.data?.vectorBuckets]);
  const [bucketName, setBucketName] = useState("");
  const effBucket = bucketName || buckets[0]?.vectorBucketName || "";

  const indexesQ = useQuery({
    queryKey: ["s3vectors", "indexes", activeRegion, effBucket],
    queryFn: () =>
      awsRest<{ indexes?: VectorIndex[] }>("s3vectors", "ListIndexes", "POST", "/ListIndexes", {
        region: activeRegion,
        body: { vectorBucketName: effBucket },
        parseJson: true,
      }),
    enabled: !!effBucket,
  });
  const indexes = useMemo(() => indexesQ.data?.indexes ?? [], [indexesQ.data?.indexes]);

  const cols = useMemo<AwsColumnDef<VectorBucket>[]>(
    () => [
      { id: "name", header: "Vector bucket", alwaysVisible: true, sortValue: (r) => r.vectorBucketName || "", cell: (r) => r.vectorBucketName || "—" },
      { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.vectorBucketArn} copyLabel="ARN" /> },
    ],
    [],
  );
  const idxCols = useMemo<AwsColumnDef<VectorIndex>[]>(
    () => [
      { id: "name", header: "Index name", alwaysVisible: true, sortValue: (r) => r.indexName || "", cell: (r) => r.indexName || "—" },
      { id: "dim", header: "Dimension", sortValue: (r) => r.dimension ?? 0, cell: (r) => String(r.dimension ?? "—") },
      { id: "metric", header: "Distance metric", cell: (r) => r.distanceMetric || "cosine" },
      { id: "dtype", header: "Data type", cell: (r) => r.dataType || "float32" },
    ],
    [],
  );

  const col = useAwsCollection({
    items: buckets,
    columnDefinitions: cols,
    trackBy: (r) => r.vectorBucketName || "",
    storageKey: "s3vectors.buckets",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter vector buckets",
    filteringProperties: [{ key: "name", propertyLabel: "Vector bucket", getValue: (r) => r.vectorBucketName }],
    emptyTitle: "No vector buckets",
    emptySubtitle: "Create an S3 vector bucket to store and query vector embeddings.",
  });
  const idxCol = useAwsCollection({
    items: indexes,
    columnDefinitions: idxCols,
    trackBy: (r) => r.indexName || "",
    storageKey: "s3vectors.indexes",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter vector indexes",
    filteringProperties: [{ key: "name", propertyLabel: "Index name", getValue: (r) => r.indexName }],
    emptyTitle: "No vector indexes",
    emptySubtitle: "Create a vector index in the selected vector bucket.",
  });

  const selBucket = col.selectedItems[0];
  const selIndex = idxCol.selectedItems[0];

  useEffect(() => {
    if (selIndex) {
      setSplitPanel({
        header: `Index: ${selIndex.indexName || ""}`,
        open: true,
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Index name", value: selIndex.indexName || "—" },
              { label: "Dimension", value: String(selIndex.dimension ?? "—") },
              { label: "Distance metric", value: selIndex.distanceMetric || "cosine" },
              { label: "Data type", value: selIndex.dataType || "float32" },
            ]}
          />
        ),
      });
    } else if (selBucket) {
      setSplitPanel({
        header: `Vector bucket: ${selBucket.vectorBucketName || ""}`,
        open: true,
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Bucket name", value: selBucket.vectorBucketName || "—" },
              { label: "ARN", value: <AwsCopyableValue value={selBucket.vectorBucketArn} copyLabel="ARN" /> },
            ]}
          />
        ),
      });
    } else {
      clearSplitPanel();
    }
  }, [selBucket, selIndex, setSplitPanel, clearSplitPanel]);

  useEffect(() => () => clearSplitPanel(), [clearSplitPanel]);

  const [createOpen, setCreateOpen] = useState(false);
  const [deleteBucketOpen, setDeleteBucketOpen] = useState(false);
  const [deleteIndexOpen, setDeleteIndexOpen] = useState(false);
  const [newBucket, setNewBucket] = useState("");
  const [indexName, setIndexName] = useState("embeddings");
  const [newIndexName, setNewIndexName] = useState("");
  const [newIndexDim, setNewIndexDim] = useState("4");
  const [newIndexMetric, setNewIndexMetric] = useState("cosine");
  const [putKey, setPutKey] = useState("doc-1");
  const [putVec, setPutVec] = useState("0.1, 0.2, 0.3, 0.4");
  const [putMeta, setPutMeta] = useState('{"source":"documents"}');
  const [queryVec, setQueryVec] = useState("0.1, 0.2, 0.3, 0.4");
  const [hits, setHits] = useState<QueryHit[]>([]);
  const [busy, setBusy] = useState(false);

  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const createBucket = async () => {
    if (!newBucket.trim()) return;
    setBusy(true);
    try {
      await awsRest("s3vectors", "CreateVectorBucket", "POST", "/CreateVectorBucket", {
        region: activeRegion,
        body: { vectorBucketName: newBucket.trim() },
        parseJson: true,
      });
      await awsRest("s3vectors", "CreateIndex", "POST", "/CreateIndex", {
        region: activeRegion,
        body: {
          vectorBucketName: newBucket.trim(),
          indexName: "embeddings",
          dataType: "float32",
          dimension: 4,
          distanceMetric: "cosine",
        },
        parseJson: true,
      }).catch(() => undefined);
      setBucketName(newBucket.trim());
      notifySuccess(`Created vector bucket ${newBucket.trim()}`);
      setCreateOpen(false);
      setNewBucket("");
      await qc.invalidateQueries({ queryKey: ["s3vectors"] });
    } catch (e) {
      notifyError("CreateVectorBucket failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const deleteBucket = async () => {
    if (!selBucket?.vectorBucketName) return;
    setBusy(true);
    try {
      await awsRest("s3vectors", "DeleteVectorBucket", "POST", "/DeleteVectorBucket", {
        region: activeRegion,
        body: { vectorBucketName: selBucket.vectorBucketName },
        parseJson: true,
      });
      notifySuccess(`Deleted vector bucket ${selBucket.vectorBucketName}`);
      setDeleteBucketOpen(false);
      clearSplitPanel();
      await qc.invalidateQueries({ queryKey: ["s3vectors"] });
    } catch (e) {
      notifyError("DeleteVectorBucket failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const createIndex = async () => {
    if (!effBucket || !newIndexName.trim()) return;
    setBusy(true);
    try {
      await awsRest("s3vectors", "CreateIndex", "POST", "/CreateIndex", {
        region: activeRegion,
        body: {
          vectorBucketName: effBucket,
          indexName: newIndexName.trim(),
          dataType: "float32",
          dimension: Math.max(1, parseInt(newIndexDim || "4", 10) || 4),
          distanceMetric: newIndexMetric,
        },
        parseJson: true,
      });
      setIndexName(newIndexName.trim());
      setNewIndexName("");
      notifySuccess("Created vector index");
      await qc.invalidateQueries({ queryKey: ["s3vectors", "indexes"] });
    } catch (e) {
      notifyError("CreateIndex failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const deleteIndex = async () => {
    if (!effBucket || !selIndex?.indexName) return;
    setBusy(true);
    try {
      await awsRest("s3vectors", "DeleteIndex", "POST", "/DeleteIndex", {
        region: activeRegion,
        body: { vectorBucketName: effBucket, indexName: selIndex.indexName },
        parseJson: true,
      });
      notifySuccess(`Deleted index ${selIndex.indexName}`);
      setDeleteIndexOpen(false);
      clearSplitPanel();
      await qc.invalidateQueries({ queryKey: ["s3vectors", "indexes"] });
    } catch (e) {
      notifyError("DeleteIndex failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const putVector = async () => {
    if (!effBucket || !indexName.trim() || !putKey.trim()) return;
    setBusy(true);
    try {
      const float32 = putVec.split(",").map((v) => Number(v.trim())).filter((n) => !Number.isNaN(n));
      const metadata = putMeta.trim() ? JSON.parse(putMeta) : undefined;
      await awsRest("s3vectors", "PutVectors", "POST", "/PutVectors", {
        region: activeRegion,
        body: {
          vectorBucketName: effBucket,
          indexName: indexName.trim(),
          vectors: [{ key: putKey.trim(), data: { float32 }, ...(metadata ? { metadata } : {}) }],
        },
        parseJson: true,
      });
      notifySuccess(`Upserted vector ${putKey.trim()}`);
    } catch (e) {
      notifyError("PutVectors failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const runQuery = async () => {
    if (!effBucket || !indexName.trim()) return;
    setBusy(true);
    try {
      const float32 = queryVec.split(",").map((v) => Number(v.trim())).filter((n) => !Number.isNaN(n));
      const res = await awsRest<{ vectors?: QueryHit[] }>("s3vectors", "QueryVectors", "POST", "/QueryVectors", {
        region: activeRegion,
        body: {
          vectorBucketName: effBucket,
          indexName: indexName.trim(),
          topK: 5,
          queryVector: { float32 },
          returnDistance: true,
          returnMetadata: true,
        },
        parseJson: true,
      });
      setHits(res.vectors ?? []);
      notifySuccess(`Returned ${(res.vectors ?? []).length} matches`);
    } catch (e) {
      notifyError("QueryVectors failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const bucketOpts = buckets.map((b) => ({ label: b.vectorBucketName || "", value: b.vectorBucketName || "" }));

  return (
    <SpaceBetween size="l">
      {bucketsQ.error && <AccessDeniedAlert error={bucketsQ.error} />}
      <Table
        {...col.tableProps}
        variant="full-page"
        stickyHeader
        loading={bucketsQ.isLoading}
        header={
          <Header
            variant="awsui-h1-sticky"
            counter={`(${buckets.length})`}
            info={<AwsInfoLink service="s3" view="vector-buckets" />}
            description="Store and query vector embeddings with cosine and euclidean similarity indexes."
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" ariaLabel="Refresh" onClick={() => void qc.invalidateQueries({ queryKey: ["s3vectors"] })} />
                <ButtonDropdown
                  disabled={!selBucket}
                  items={[{ id: "delete", text: "Delete bucket" }]}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteBucketOpen(true);
                  }}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => setCreateOpen(true)}>
                  Create vector bucket
                </Button>
              </SpaceBetween>
            }
          >
            S3 Vector buckets
          </Header>
        }
      />
      <Container
        header={
          <Header
            variant="h2"
            counter={`(${indexes.length})`}
            actions={
              <Button disabled={!selIndex} onClick={() => setDeleteIndexOpen(true)}>
                Delete index
              </Button>
            }
          >
            Indexes
          </Header>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Vector bucket">
            <Select
              selectedOption={bucketOpts.find((o) => o.value === effBucket) ?? null}
              onChange={({ detail }) => setBucketName(detail.selectedOption.value || "")}
              options={bucketOpts}
              placeholder="Select vector bucket"
            />
          </FormField>
          <SpaceBetween direction="horizontal" size="xs">
            <Input value={newIndexName} onChange={({ detail }) => setNewIndexName(detail.value)} placeholder="new-index" />
            <Input type="number" value={newIndexDim} onChange={({ detail }) => setNewIndexDim(detail.value)} placeholder="dim" />
            <Select
              selectedOption={METRIC_OPTIONS.find((m) => m.value === newIndexMetric) ?? METRIC_OPTIONS[0]}
              onChange={({ detail }) => setNewIndexMetric(detail.selectedOption.value || "cosine")}
              options={METRIC_OPTIONS}
            />
            <Button disabled={!effBucket || !newIndexName.trim()} loading={busy} onClick={() => void createIndex()}>
              Create index
            </Button>
          </SpaceBetween>
          <Table {...idxCol.tableProps} variant="embedded" loading={indexesQ.isLoading} />
        </SpaceBetween>
      </Container>
      <Container header={<Header variant="h2">Put &amp; Query vectors</Header>}>
        <SpaceBetween size="m">
          <FormField label="Index name">
            <Input value={indexName} onChange={({ detail }) => setIndexName(detail.value)} />
          </FormField>
          <FormField label="Put vector key">
            <Input value={putKey} onChange={({ detail }) => setPutKey(detail.value)} />
          </FormField>
          <FormField label="Vector values (comma-separated floats)">
            <Input value={putVec} onChange={({ detail }) => setPutVec(detail.value)} />
          </FormField>
          <FormField label="Metadata (JSON)">
            <CodeEditorPanel value={putMeta} language="json" onChange={setPutMeta} rows={3} ariaLabel="Vector metadata JSON" />
          </FormField>
          <Button disabled={!effBucket} loading={busy} onClick={() => void putVector()}>
            Put vector
          </Button>
          <FormField label="Query vector (comma-separated floats)">
            <Input value={queryVec} onChange={({ detail }) => setQueryVec(detail.value)} />
          </FormField>
          <Button variant="primary" disabled={!effBucket} loading={busy} onClick={() => void runQuery()}>
            Query vectors
          </Button>
          {hits.length > 0 && <CodeEditorPanel readOnly language="json" value={JSON.stringify(hits, null, 2)} rows={8} />}
        </SpaceBetween>
      </Container>
      <AwsConfirmDeleteModal
        visible={deleteBucketOpen}
        title="Delete vector bucket"
        resourceType="vector bucket"
        resourceNames={selBucket?.vectorBucketName ? [selBucket.vectorBucketName] : []}
        loading={busy}
        onDismiss={() => setDeleteBucketOpen(false)}
        onConfirm={() => void deleteBucket()}
      />
      <AwsConfirmDeleteModal
        visible={deleteIndexOpen}
        title="Delete vector index"
        resourceType="vector index"
        resourceNames={selIndex?.indexName ? [selIndex.indexName] : []}
        loading={busy}
        onDismiss={() => setDeleteIndexOpen(false)}
        onConfirm={() => void deleteIndex()}
      />
      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header="Create vector bucket"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setCreateOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} disabled={!newBucket.trim()} onClick={() => void createBucket()}>
                Create
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <FormField label="Vector bucket name">
          <Input value={newBucket} onChange={({ detail }) => setNewBucket(detail.value)} placeholder="rag-vectors" />
        </FormField>
      </Modal>
    </SpaceBetween>
  );
}
