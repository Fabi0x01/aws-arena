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
import { awsRest } from "../../awsClient";
import { AccessDeniedAlert } from "../../components/AccessDeniedAlert";
import { AwsCopyableValue, useAwsCollection, type AwsColumnDef } from "../../components/aws";
import { useConsole, useFlash } from "../../context/ConsoleContext";

interface VectorBucket { vectorBucketName?: string; vectorBucketArn?: string; }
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

  const cols = useMemo<AwsColumnDef<VectorBucket>[]>(() => [
    { id: "name", header: "Vector bucket", alwaysVisible: true, cell: (r) => r.vectorBucketName || "—" },
    { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.vectorBucketArn} copyLabel="ARN" /> },
  ], []);
  const col = useAwsCollection({ items: buckets, columnDefinitions: cols, trackBy: (r) => r.vectorBucketName || "", storageKey: "s3vectors.buckets", selectionType: "single", emptyTitle: "No vector buckets" });

  const [createOpen, setCreateOpen] = useState(false);
  const [newBucket, setNewBucket] = useState("");
  const [indexName, setIndexName] = useState("embeddings");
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
      await qc.invalidateQueries({ queryKey: ["s3vectors", "buckets"] });
    } catch (e) {
      notifyError("CreateVectorBucket failed", errMsg(e));
    }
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

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="Vector buckets, indexes, and real cosine similarity queries backed by Floci S3 Vectors."
        actions={<Button variant="primary" onClick={() => setCreateOpen(true)}>Create vector bucket</Button>}
      >
        S3 Vector buckets
      </Header>
      {bucketsQ.error && <AccessDeniedAlert error={bucketsQ.error} />}
      <Table {...col.tableProps} header={<Header variant="h2" counter={`(${buckets.length})`}>Vector buckets</Header>} loading={bucketsQ.isLoading} />
      <Container header={<Header variant="h2">Similarity search (QueryVectors)</Header>}>
        <SpaceBetween size="m">
          <FormField label="Vector bucket"><Input value={effBucket} onChange={({ detail }) => setBucketName(detail.value)} /></FormField>
          <FormField label="Index name"><Input value={indexName} onChange={({ detail }) => setIndexName(detail.value)} /></FormField>
          <FormField label="Query vector (comma-separated floats)"><Input value={queryVec} onChange={({ detail }) => setQueryVec(detail.value)} /></FormField>
          <Button variant="primary" disabled={!effBucket} onClick={runQuery}>Query vectors</Button>
          {hits.length > 0 && <Box variant="code">{JSON.stringify(hits, null, 2)}</Box>}
        </SpaceBetween>
      </Container>
      <Modal visible={createOpen} onDismiss={() => setCreateOpen(false)} header="Create vector bucket" footer={<SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setCreateOpen(false)}>Cancel</Button><Button variant="primary" onClick={createBucket}>Create</Button></SpaceBetween>}>
        <FormField label="Vector bucket name"><Input value={newBucket} onChange={({ detail }) => setNewBucket(detail.value)} placeholder="rag-vectors" /></FormField>
      </Modal>
    </SpaceBetween>
  );
}
