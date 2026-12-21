import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import { awsRest } from "../../awsClient";
import { AccessDeniedAlert } from "../../components/AccessDeniedAlert";
import { AwsCopyableValue, useAwsCollection, type AwsColumnDef } from "../../components/aws";
import { useConsole, useFlash } from "../../context/ConsoleContext";

interface VectorBucket { vectorBucketName?: string; vectorBucketArn?: string; }
interface VectorIndex { indexName?: string; dimension?: number; distanceMetric?: string; dataType?: string; }
interface QueryHit { key?: string; distance?: number; metadata?: Record<string, unknown>; }

export function S3VectorsView() {
  const { activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();

  const bucketsQ = useQuery({
    queryKey: ["s3vectors", "buckets", activeRegion],
    queryFn: () => awsRest<{ vectorBuckets?: VectorBucket[] }>("s3vectors", "ListVectorBuckets", "POST", "/ListVectorBuckets", { region: activeRegion, body: {}, parseJson: true }),
  });
  const buckets = useMemo(() => bucketsQ.data?.vectorBuckets ?? [], [bucketsQ.data?.vectorBuckets]);
  const [bucketName, setBucketName] = useState("");
  const effBucket = bucketName || buckets[0]?.vectorBucketName || "";

  const indexesQ = useQuery({
    queryKey: ["s3vectors", "indexes", activeRegion, effBucket],
    queryFn: () => awsRest<{ indexes?: VectorIndex[] }>("s3vectors", "ListIndexes", "POST", "/ListIndexes", { region: activeRegion, body: { vectorBucketName: effBucket }, parseJson: true }),
    enabled: !!effBucket,
  });
  const indexes = useMemo(() => indexesQ.data?.indexes ?? [], [indexesQ.data?.indexes]);

  const cols = useMemo<AwsColumnDef<VectorBucket>[]>(() => [
    { id: "name", header: "Vector bucket", alwaysVisible: true, cell: (r) => r.vectorBucketName || "—" },
    { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.vectorBucketArn} copyLabel="ARN" /> },
  ], []);
  const col = useAwsCollection({ items: buckets, columnDefinitions: cols, trackBy: (r) => r.vectorBucketName || "", storageKey: "s3vectors.buckets", selectionType: "single", emptyTitle: "No vector buckets" });

  const [createOpen, setCreateOpen] = useState(false);
  const [newBucket, setNewBucket] = useState("");
  const [indexName, setIndexName] = useState("embeddings");
  const [newIndexName, setNewIndexName] = useState("");
  const [newIndexDim, setNewIndexDim] = useState("4");
  const [putKey, setPutKey] = useState("doc-1");
  const [putVec, setPutVec] = useState("0.1, 0.2, 0.3, 0.4");
  const [putMeta, setPutMeta] = useState('{"source":"arena"}');
  const [queryVec, setQueryVec] = useState("0.1, 0.2, 0.3, 0.4");
  const [hits, setHits] = useState<QueryHit[]>([]);

  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const createBucket = async () => {
    if (!newBucket.trim()) return;
    try {
      await awsRest("s3vectors", "CreateVectorBucket", "POST", "/CreateVectorBucket", { region: activeRegion, body: { vectorBucketName: newBucket.trim() }, parseJson: true });
      await awsRest("s3vectors", "CreateIndex", "POST", "/CreateIndex", {
        region: activeRegion,
        body: { vectorBucketName: newBucket.trim(), indexName: "embeddings", dataType: "float32", dimension: 4, distanceMetric: "cosine" },
        parseJson: true,
      }).catch(() => undefined);
      setBucketName(newBucket.trim());
      notifySuccess(`Created vector bucket ${newBucket.trim()}`);
      setCreateOpen(false);
      setNewBucket("");
      await qc.invalidateQueries({ queryKey: ["s3vectors"] });
    } catch (e) {
      notifyError("CreateVectorBucket failed", errMsg(e));
    }
  };

  const deleteBucket = async () => {
    const b = col.selectedItems[0]?.vectorBucketName;
    if (!b) return;
    try {
      await awsRest("s3vectors", "DeleteVectorBucket", "POST", "/DeleteVectorBucket", { region: activeRegion, body: { vectorBucketName: b }, parseJson: true });
      notifySuccess(`Deleted vector bucket ${b}`);
      await qc.invalidateQueries({ queryKey: ["s3vectors"] });
    } catch (e) { notifyError("DeleteVectorBucket failed", errMsg(e)); }
  };

  const createIndex = async () => {
    if (!effBucket || !newIndexName.trim()) return;
    try {
      await awsRest("s3vectors", "CreateIndex", "POST", "/CreateIndex", {
        region: activeRegion,
        body: { vectorBucketName: effBucket, indexName: newIndexName.trim(), dataType: "float32", dimension: Math.max(1, parseInt(newIndexDim || "4", 10) || 4), distanceMetric: "cosine" },
        parseJson: true,
      });
      setIndexName(newIndexName.trim());
      setNewIndexName("");
      notifySuccess("Created vector index");
      await qc.invalidateQueries({ queryKey: ["s3vectors", "indexes"] });
    } catch (e) { notifyError("CreateIndex failed", errMsg(e)); }
  };

  const deleteIndex = async (name: string) => {
    if (!effBucket) return;
    try {
      await awsRest("s3vectors", "DeleteIndex", "POST", "/DeleteIndex", { region: activeRegion, body: { vectorBucketName: effBucket, indexName: name }, parseJson: true });
      notifySuccess(`Deleted index ${name}`);
      await qc.invalidateQueries({ queryKey: ["s3vectors", "indexes"] });
    } catch (e) { notifyError("DeleteIndex failed", errMsg(e)); }
  };

  const putVector = async () => {
    if (!effBucket || !indexName.trim() || !putKey.trim()) return;
    try {
      const float32 = putVec.split(",").map((v) => Number(v.trim())).filter((n) => !Number.isNaN(n));
      const metadata = putMeta.trim() ? JSON.parse(putMeta) : undefined;
      await awsRest("s3vectors", "PutVectors", "POST", "/PutVectors", {
        region: activeRegion,
        body: { vectorBucketName: effBucket, indexName: indexName.trim(), vectors: [{ key: putKey.trim(), data: { float32 }, ...(metadata ? { metadata } : {}) }] },
        parseJson: true,
      });
      notifySuccess(`Upserted vector ${putKey.trim()}`);
    } catch (e) { notifyError("PutVectors failed", errMsg(e)); }
  };

  const runQuery = async () => {
    if (!effBucket || !indexName.trim()) return;
    try {
      const float32 = queryVec.split(",").map((v) => Number(v.trim())).filter((n) => !Number.isNaN(n));
      const res = await awsRest<{ vectors?: QueryHit[] }>("s3vectors", "QueryVectors", "POST", "/QueryVectors", {
        region: activeRegion,
        body: { vectorBucketName: effBucket, indexName: indexName.trim(), topK: 5, queryVector: { float32 }, returnDistance: true, returnMetadata: true },
        parseJson: true,
      });
      setHits(res.vectors ?? []);
      notifySuccess(`Returned ${(res.vectors ?? []).length} matches`);
    } catch (e) {
      notifyError("QueryVectors failed", errMsg(e));
    }
  };

  const bucketOpts = buckets.map((b) => ({ label: b.vectorBucketName || "", value: b.vectorBucketName || "" }));

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="Vector buckets, indexes, and real cosine similarity queries backed by Floci S3 Vectors."
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            <Button disabled={col.selectedItems.length === 0} onClick={() => void deleteBucket()}>Delete bucket</Button>
            <Button variant="primary" onClick={() => setCreateOpen(true)}>Create vector bucket</Button>
          </SpaceBetween>
        }
      >
        S3 Vector buckets
      </Header>
      {bucketsQ.error && <AccessDeniedAlert error={bucketsQ.error} />}
      <Table {...col.tableProps} header={<Header variant="h2" counter={`(${buckets.length})`}>Vector buckets</Header>} loading={bucketsQ.isLoading} />
      <Container header={<Header variant="h2">Indexes</Header>}>
        <SpaceBetween size="m">
          <FormField label="Vector bucket">
            <Select selectedOption={bucketOpts.find((o) => o.value === effBucket) ?? null} onChange={({ detail }) => setBucketName(detail.selectedOption.value || "")} options={bucketOpts} placeholder="Select vector bucket" />
          </FormField>
          <SpaceBetween direction="horizontal" size="xs">
            <Input value={newIndexName} onChange={({ detail }) => setNewIndexName(detail.value)} placeholder="new-index" />
            <Input type="number" value={newIndexDim} onChange={({ detail }) => setNewIndexDim(detail.value)} placeholder="dim" />
            <Button disabled={!effBucket || !newIndexName.trim()} onClick={() => void createIndex()}>Create index</Button>
          </SpaceBetween>
          <Table
            variant="embedded"
            items={indexes}
            columnDefinitions={[
              { id: "name", header: "Index name", cell: (i) => i.indexName || "—" },
              { id: "dim", header: "Dimension", cell: (i) => String(i.dimension ?? "—") },
              { id: "metric", header: "Metric", cell: (i) => i.distanceMetric || "cosine" },
              { id: "act", header: "", cell: (i) => i.indexName ? <Button variant="inline-link" onClick={() => void deleteIndex(i.indexName!)}>Delete</Button> : null },
            ]}
            empty={<Box>No indexes</Box>}
          />
        </SpaceBetween>
      </Container>
      <Container header={<Header variant="h2">Put & Query vectors</Header>}>
        <SpaceBetween size="m">
          <FormField label="Index name"><Input value={indexName} onChange={({ detail }) => setIndexName(detail.value)} /></FormField>
          <FormField label="Put vector key"><Input value={putKey} onChange={({ detail }) => setPutKey(detail.value)} /></FormField>
          <FormField label="Vector values (comma-separated floats)"><Input value={putVec} onChange={({ detail }) => setPutVec(detail.value)} /></FormField>
          <FormField label="Metadata (JSON)"><Textarea rows={2} value={putMeta} onChange={({ detail }) => setPutMeta(detail.value)} /></FormField>
          <Button disabled={!effBucket} onClick={() => void putVector()}>Put vector</Button>
          <FormField label="Query vector (comma-separated floats)"><Input value={queryVec} onChange={({ detail }) => setQueryVec(detail.value)} /></FormField>
          <Button variant="primary" disabled={!effBucket} onClick={() => void runQuery()}>Query vectors</Button>
          {hits.length > 0 && <Box variant="code">{JSON.stringify(hits, null, 2)}</Box>}
        </SpaceBetween>
      </Container>
      <Modal visible={createOpen} onDismiss={() => setCreateOpen(false)} header="Create vector bucket" footer={<SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setCreateOpen(false)}>Cancel</Button><Button variant="primary" onClick={() => void createBucket()}>Create</Button></SpaceBetween>}>
        <FormField label="Vector bucket name"><Input value={newBucket} onChange={({ detail }) => setNewBucket(detail.value)} placeholder="rag-vectors" /></FormField>
      </Modal>
    </SpaceBetween>
  );
}
