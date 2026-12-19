import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import TextFilter from "@cloudscape-design/components/text-filter";
import Textarea from "@cloudscape-design/components/textarea";
import { apiGet } from "../api";
import { awsRest, escapeS3KeyPath, prettyJson, utf8ToBase64 } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface S3ObjectItem {
  Key: string;
  LastModified?: string;
  ETag?: string;
  Size?: string;
}

const DEFAULT_BUCKET_POLICY = prettyJson({
  Version: "2012-10-17",
  Statement: [
    {
      Sid: "AllowRead",
      Effect: "Allow",
      Principal: "*",
      Action: "s3:GetObject",
      Resource: "arn:aws:s3:::BUCKET_NAME/*",
    },
  ],
});

function parseBuckets(xml: string): string[] {
  return [...xml.matchAll(/<Name>([^<]+)<\/Name>/g)].map((m) => m[1]);
}

export function S3Page() {
  const { route, navigate, activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const activeBucket = route.resourceId;

  const [filter, setFilter] = useState("");
  const [selectedBucket, setSelectedBucket] = useState<string | null>(null);
  const [selectedObject, setSelectedObject] = useState<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [bucketName, setBucketName] = useState("");

  // Upload state
  const [uploadOpen, setUploadOpen] = useState(false);
  const [objKey, setObjKey] = useState("");
  const [objText, setObjText] = useState("");
  const [objFileB64, setObjFileB64] = useState<string | null>(null);
  const [objContentType, setObjContentType] = useState("text/plain");
  const [policyDraft, setPolicyDraft] = useState("");
  const [busy, setBusy] = useState(false);

  const bucketsQ = useQuery({
    queryKey: ["s3-buckets", activeRegion],
    queryFn: () => apiGet<{ xml: string }>(`/api/console/s3/buckets?region=${encodeURIComponent(activeRegion)}`),
  });
  const buckets = useMemo(() => parseBuckets(bucketsQ.data?.xml || ""), [bucketsQ.data]);
  const bucketCol = useResourceCollection({
    items: buckets.map((name) => ({ name })),
    filterText: (b) => b.name,
  });

  const objectsQ = useQuery({
    queryKey: ["s3-objects", activeBucket],
    queryFn: () =>
      apiGet<{ objects: S3ObjectItem[] }>(`/api/console/s3/buckets/${encodeURIComponent(activeBucket!)}/objects`),
    enabled: Boolean(activeBucket),
  });
  const policyQ = useQuery({
    queryKey: ["s3-policy", activeBucket],
    queryFn: () =>
      apiGet<{ policy: string | null }>(`/api/console/s3/buckets/${encodeURIComponent(activeBucket!)}/policy`),
    enabled: Boolean(activeBucket),
  });

  useEffect(() => {
    if (policyQ.data?.policy) {
      setPolicyDraft(prettyJson(policyQ.data.policy));
    } else if (activeBucket) {
      setPolicyDraft("");
    }
  }, [policyQ.data, activeBucket]);

  const refreshBuckets = () => {
    qc.invalidateQueries({ queryKey: ["s3-buckets"] });
    qc.invalidateQueries({ queryKey: ["home-counts"] });
  };

  const handleCreateBucket = async () => {
    const name = bucketName.trim();
    if (!name) return;
    setBusy(true);
    try {
      await awsRest("s3", "CreateBucket", "PUT", `/${encodeURIComponent(name)}`, { region: activeRegion });
      notifySuccess(`Created bucket ${name}`);
      setCreateOpen(false);
      setBucketName("");
      refreshBuckets();
    } catch (e) {
      notifyError("Create bucket failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDeleteBucket = async (name: string) => {
    setBusy(true);
    try {
      await awsRest("s3", "DeleteBucket", "DELETE", `/${encodeURIComponent(name)}`, { region: activeRegion });
      notifySuccess(`Deleted bucket ${name}`);
      setSelectedBucket(null);
      refreshBuckets();
    } catch (e) {
      notifyError("Delete bucket failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleUpload = async () => {
    if (!activeBucket || !objKey.trim()) return;
    setBusy(true);
    try {
      const path = `/${encodeURIComponent(activeBucket)}/${escapeS3KeyPath(objKey.trim())}`;
      await awsRest("s3", "PutObject", "PUT", path, {
        region: activeRegion,
        headers: { "Content-Type": objContentType || "application/octet-stream" },
        bodyBase64: objFileB64 || utf8ToBase64(objText),
      });
      notifySuccess(`Uploaded ${objKey.trim()}`);
      setUploadOpen(false);
      setObjKey("");
      setObjText("");
      setObjFileB64(null);
      qc.invalidateQueries({ queryKey: ["s3-objects", activeBucket] });
    } catch (e) {
      notifyError("Upload failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDeleteObject = async (key: string) => {
    if (!activeBucket) return;
    setBusy(true);
    try {
      await awsRest("s3", "DeleteObject", "DELETE", `/${encodeURIComponent(activeBucket)}/${escapeS3KeyPath(key)}`, {
        region: activeRegion,
      });
      notifySuccess(`Deleted ${key}`);
      setSelectedObject(null);
      qc.invalidateQueries({ queryKey: ["s3-objects", activeBucket] });
    } catch (e) {
      notifyError("Delete object failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleSavePolicy = async () => {
    if (!activeBucket) return;
    setBusy(true);
    try {
      JSON.parse(policyDraft);
      await awsRest("s3", "PutBucketPolicy", "PUT", `/${encodeURIComponent(activeBucket)}?policy`, {
        region: activeRegion,
        body: policyDraft,
        headers: { "Content-Type": "application/json" },
      });
      notifySuccess(`Saved bucket policy for ${activeBucket}`);
      qc.invalidateQueries({ queryKey: ["s3-policy", activeBucket] });
    } catch (e) {
      notifyError("Save bucket policy failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDeletePolicy = async () => {
    if (!activeBucket) return;
    setBusy(true);
    try {
      await awsRest("s3", "DeleteBucketPolicy", "DELETE", `/${encodeURIComponent(activeBucket)}?policy`, {
        region: activeRegion,
      });
      notifySuccess(`Deleted bucket policy for ${activeBucket}`);
      setPolicyDraft("");
      qc.invalidateQueries({ queryKey: ["s3-policy", activeBucket] });
    } catch (e) {
      notifyError("Delete bucket policy failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  if (activeBucket) {
    const objects = objectsQ.data?.objects ?? [];
    return (
      <SpaceBetween size="l">
        <Header
          variant="h1"
          actions={
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => navigate("s3", "buckets")}>Back to buckets</Button>
              <Button iconName="refresh" onClick={() => { objectsQ.refetch(); policyQ.refetch(); }} />
            </SpaceBetween>
          }
        >
          <span className="aws-page-title-wrap"><ServiceIcon id="s3" size="md" /><span>{activeBucket}</span></span>
        </Header>
        <Tabs
          tabs={[
            {
              id: "objects",
              label: `Objects (${objects.length})`,
              content: (
                <Table
                  loading={objectsQ.isLoading}
                  selectionType="single"
                  selectedItems={objects.filter((o) => o.Key === selectedObject)}
                  onSelectionChange={({ detail }) => setSelectedObject(detail.selectedItems[0]?.Key || null)}
                  trackBy="Key"
                  filter={<TextFilter filteringText={filter} onChange={({ detail }) => setFilter(detail.filteringText)} filteringPlaceholder="Find objects by prefix" />}
                  header={
                    <Header
                      variant="h2"
                      actions={
                        <SpaceBetween direction="horizontal" size="xs">
                          <Button
                            disabled={!selectedObject}
                            onClick={() => {
                              if (!selectedObject) return;
                              window.open(
                                `/api/console/s3/buckets/${encodeURIComponent(activeBucket)}/object?key=${encodeURIComponent(selectedObject)}&download=1`,
                                "_blank",
                              );
                            }}
                          >
                            Download
                          </Button>
                          <Button
                            disabled={!selectedObject}
                            onClick={() => selectedObject && handleDeleteObject(selectedObject)}
                          >
                            Delete
                          </Button>
                          <Button variant="primary" onClick={() => setUploadOpen(true)}>
                            Upload
                          </Button>
                        </SpaceBetween>
                      }
                    >
                      Objects
                    </Header>
                  }
                  items={objects.filter((o) => o.Key.toLowerCase().includes(filter.trim().toLowerCase()))}
                  columnDefinitions={[
                    { id: "key", header: "Name", cell: (o) => <span className="aws-mono">{o.Key}</span> },
                    { id: "size", header: "Size (bytes)", cell: (o) => o.Size || "0" },
                    { id: "mod", header: "Last modified", cell: (o) => o.LastModified || "—" },
                    { id: "etag", header: "ETag", cell: (o) => <span className="aws-mono">{o.ETag || "—"}</span> },
                  ]}
                  empty={<Box textAlign="center">No objects in this bucket.</Box>}
                />
              ),
            },
            {
              id: "properties",
              label: "Properties",
              content: (
                <Container header={<Header variant="h2">Bucket overview</Header>}>
                  <KeyValuePairs
                    columns={3}
                    items={[
                      { label: "Bucket name", value: activeBucket },
                      { label: "AWS Region", value: activeRegion },
                      { label: "ARN", value: <span className="aws-mono">arn:aws:s3:::{activeBucket}</span> },
                    ]}
                  />
                </Container>
              ),
            },
            {
              id: "permissions",
              label: "Permissions",
              content: (
                <Container
                  header={
                    <Header
                      variant="h2"
                      actions={
                        <SpaceBetween direction="horizontal" size="xs">
                          <Button onClick={() => setPolicyDraft(DEFAULT_BUCKET_POLICY.replace("BUCKET_NAME", activeBucket))}>
                            Insert template
                          </Button>
                          <Button disabled={!policyQ.data?.policy} onClick={handleDeletePolicy}>
                            Delete policy
                          </Button>
                          <Button variant="primary" loading={busy} onClick={handleSavePolicy}>
                            Save changes
                          </Button>
                        </SpaceBetween>
                      }
                    >
                      Bucket policy
                    </Header>
                  }
                >
                  <FormField label="JSON Policy Document">
                    <Textarea
                      rows={14}
                      className="aws-code-editor"
                      value={policyDraft}
                      onChange={({ detail }) => setPolicyDraft(detail.value)}
                      placeholder="No bucket policy attached. Paste JSON or insert a template."
                    />
                  </FormField>
                </Container>
              ),
            },
          ]}
        />

        <Modal
          visible={uploadOpen}
          onDismiss={() => setUploadOpen(false)}
          header={`Upload object to ${activeBucket}`}
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button onClick={() => setUploadOpen(false)}>Cancel</Button>
                <Button variant="primary" loading={busy} onClick={handleUpload}>
                  Upload
                </Button>
              </SpaceBetween>
            </Box>
          }
        >
          <SpaceBetween size="m">
            <FormField label="Object key (e.g. config/app.json)">
              <Input value={objKey} onChange={({ detail }) => setObjKey(detail.value)} />
            </FormField>
            <FormField label="Choose a local file (optional)">
              <input
                type="file"
                onChange={(e) => {
                  const file = e.target.files?.[0];
                  if (!file) return;
                  if (!objKey) setObjKey(file.name);
                  setObjContentType(file.type || "application/octet-stream");
                  const reader = new FileReader();
                  reader.onload = () => {
                    const res = String(reader.result || "");
                    const idx = res.indexOf(",");
                    setObjFileB64(idx >= 0 ? res.slice(idx + 1) : res);
                  };
                  reader.readAsDataURL(file);
                }}
              />
            </FormField>
            {!objFileB64 && (
              <FormField label="Inline text content">
                <Textarea rows={6} className="aws-code-editor" value={objText} onChange={({ detail }) => setObjText(detail.value)} />
              </FormField>
            )}
            <FormField label="Content-Type">
              <Input value={objContentType} onChange={({ detail }) => setObjContentType(detail.value)} />
            </FormField>
          </SpaceBetween>
        </Modal>
      </SpaceBetween>
    );
  }

  return (
    <SpaceBetween size="l">
      <Table
        loading={bucketsQ.isLoading}
        selectionType="single"
        selectedItems={buckets.filter((b) => b === selectedBucket).map((name) => ({ name }))}
        onSelectionChange={({ detail }) => setSelectedBucket(detail.selectedItems[0]?.name || null)}
        trackBy="name"
        filter={<TextFilter filteringText={filter} onChange={({ detail }) => setFilter(detail.filteringText)} filteringPlaceholder="Find buckets by name" />}
        header={
          <Header
            variant="h1"
            counter={`(${buckets.length})`}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => bucketsQ.refetch()} />
                <Button disabled={!selectedBucket} loading={busy} onClick={() => selectedBucket && handleDeleteBucket(selectedBucket)}>
                  Delete
                </Button>
                <Button variant="primary" onClick={() => setCreateOpen(true)}>
                  Create bucket
                </Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="s3" size="md" /><span>General purpose buckets</span></span>
          </Header>
        }
        pagination={bucketCol.paginationControl()}
        preferences={bucketCol.preferencesControl()}
        items={buckets.filter((b) => b.toLowerCase().includes(filter.trim().toLowerCase())).map((name) => ({ name })).slice((bucketCol.currentPageIndex - 1) * bucketCol.pageSize, bucketCol.currentPageIndex * bucketCol.pageSize)}
        columnDefinitions={[
          {
            id: "name",
            header: "Name",
            cell: (b) => (
              <ResourceLabel type="bucket">
                <Link
                  href={`#s3/buckets/${encodeURIComponent(b.name)}`}
                  onFollow={(e) => {
                    e.preventDefault();
                    navigate("s3", "buckets", b.name);
                  }}
                >
                  {b.name}
                </Link>
              </ResourceLabel>
            ),
          },
          { id: "region", header: "AWS Region", cell: () => activeRegion },
          { id: "arn", header: "ARN", cell: (b) => <span className="aws-mono">arn:aws:s3:::{b.name}</span> },
        ]}
        empty={<Box textAlign="center">No S3 buckets yet.</Box>}
      />

      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header="Create bucket"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setCreateOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} onClick={handleCreateBucket}>
                Create bucket
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <FormField label="Bucket name" description="Must be lowercase, DNS-compliant.">
          <Input value={bucketName} onChange={({ detail }) => setBucketName(detail.value)} placeholder="my-arena-bucket" />
        </FormField>
      </Modal>
    </SpaceBetween>
  );
}
